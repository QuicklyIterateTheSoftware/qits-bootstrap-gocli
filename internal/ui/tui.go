package ui

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/term"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// Terminal is what the live display draws on: a writer, its size, and whether it takes UTF-8.
// Java: the JLine Terminal (exec provider) UiFactory built.
type Terminal interface {
	io.Writer
	// Size is the width and height in cells; 0 for one it cannot tell.
	Size() (width, height int)
	// Unicode is whether the terminal's encoding is UTF-8, which decides the marks and the
	// spinner.
	Unicode() bool
}

type stdoutTerminal struct{ file *os.File }

// StdoutTerminal is this process's standard output as a Terminal.
func StdoutTerminal() Terminal { return stdoutTerminal{os.Stdout} }

func (s stdoutTerminal) Write(p []byte) (int, error) { return s.file.Write(p) }

func (s stdoutTerminal) Size() (int, int) {
	width, height, err := term.GetSize(int(s.file.Fd()))
	if err != nil {
		return 0, 0
	}
	return width, height
}

// Unicode reads the locale the way the JVM derived terminal.encoding() from it: the first of
// LC_ALL, LC_CTYPE and LANG that is set, and UTF-8 when it names that.
func (stdoutTerminal) Unicode() bool { return localeIsUTF8(os.Getenv) }

func localeIsUTF8(getenv func(string) string) bool {
	for _, name := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if value := getenv(name); value != "" {
			lowered := strings.ToLower(value)
			return strings.Contains(lowered, "utf-8") || strings.Contains(lowered, "utf8")
		}
	}
	return false
}

var (
	spinnerUnicode = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	spinnerASCII   = []string{"|", "/", "-", "\\"}
)

const maxDoneLines = 6

const (
	// MinSplitWidth: below this the screen is one column and the event pane is dropped.
	MinSplitWidth = 100

	// MinEventColumn and MaxEventColumn are what the event column is kept between: wide enough
	// for a name and a version, never greedy.
	MinEventColumn = 36
	MaxEventColumn = 60

	// Gutter is between the columns. Three cells, so the divider line's ┬ sits under the │.
	Gutter = " │ "
)

// gutterWidth is Gutter in cells.
var gutterWidth = utf8.RuneCountInString(Gutter)

// tuiEventLines is the event lines kept for the right column. A screen holds tens; this holds a
// scroll of them.
const tuiEventLines = 500

// redraw is the repaint period.
const redraw = 250 * time.Millisecond

// The styles, as plain SGR escapes. Java: JLine AttributedStyle.
const (
	styleNone      = ""
	styleTitle     = "\x1b[1;36m" // bold cyan
	styleFaint     = "\x1b[2m"
	styleBold      = "\x1b[1m"
	styleGreen     = "\x1b[32m"
	styleYellow    = "\x1b[33m"
	styleBoldRed   = "\x1b[1;31m"
	styleBoldGreen = "\x1b[1;32m"
	styleReset     = "\x1b[0m"
)

type styledLine struct {
	text  string
	style string
}

// TuiUi is the live display: a header that says where the boot is, and under it the output of
// the step that is running right now.
//
//	qits-bootstrap · 12m30s elapsed · log qits-bootstrap-cli.log
//	  … 6 earlier phases done
//	  ok  7/47 publish qits-eventstream 1.0.0 (41s)
//	  ok  8/47 build the seed image qits/ci:latest (11m02s)
//	▸  9/45 build the seed image qits/idp:latest       ⠹ 2m10s
//	   waiting for the native build — 2m10s elapsed
//	────────────────────────────────────┬─ platform events ──
//	[INFO] Building qits-platform-idp   │ 14:22:01 SCMRelease qits-stt 1.4.0
//	... the last lines of the command   │ 14:22:07 BuildSuccessful qits-stt
//
// The lower region is two columns: on the left what the running step is printing, on the right
// what the PLATFORM is announcing while it does it. The split is fixed for a given terminal width
// so the divider does not move under the reader, and on a narrow terminal there is no right
// column at all — cutting build output to half of eighty columns shows nothing worth reading.
//
// The whole frame is repainted on a 250 ms timer, so a long silence still shows a moving clock —
// which is the difference between "it is working" and "it is stuck".
//
// Java drew it with JLine's Display; this draws it with plain ANSI escapes: home the cursor,
// write each line and erase the rest of it, erase below the last. Every line is cut to the width
// first, because a line that wraps would push the frame down a row and the next repaint would
// land on the wrong rows — the same arithmetic JLine's Display broke on.
type TuiUi struct {
	mu        sync.Mutex
	terminal  Terminal
	tail      *proc.TailBuffer
	eventTail *proc.TailBuffer
	unicode   bool
	logPath   string
	now       func() time.Time
	stop      chan struct{}
	stopped   chan struct{}

	phases       []engine.Phase
	finished     []engine.PhaseOutcome
	messages     []string
	currentIndex int
	current      *engine.Phase
	currentStart time.Time
	runStart     time.Time
	status       string
	result       *engine.RunResult
	rows, cols   int
	frame        int64
	closed       bool
	// tickerStarted is whether NewTuiUi started the repaint goroutine; a test's newTuiUi does not.
	tickerStarted bool
}

// NewTuiUi draws on terminal, keeps tailLines of the running step (never fewer than 50) and
// names logPath in the title. It starts repainting at once.
func NewTuiUi(terminal Terminal, tailLines int, logPath string) *TuiUi {
	t := newTuiUi(terminal, tailLines, logPath, time.Now)
	t.tickerStarted = true
	go t.ticker()
	return t
}

// newTuiUi is the display without its timer, for a test to drive render by hand.
func newTuiUi(terminal Terminal, tailLines int, logPath string, now func() time.Time) *TuiUi {
	return &TuiUi{
		terminal:     terminal,
		tail:         proc.NewTailBuffer(max(50, tailLines)),
		eventTail:    proc.NewTailBuffer(tuiEventLines),
		unicode:      terminal.Unicode(),
		logPath:      logPath,
		now:          now,
		stop:         make(chan struct{}),
		stopped:      make(chan struct{}),
		currentIndex: -1,
		runStart:     now(),
	}
}

func (t *TuiUi) ticker() {
	defer close(t.stopped)
	tick := time.NewTicker(redraw)
	defer tick.Stop()
	for {
		select {
		case <-t.stop:
			return
		case <-tick.C:
			t.tick()
		}
	}
}

func (t *TuiUi) tick() {
	// A redraw that panics must never take the boot down with it.
	defer func() { _ = recover() }()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.render()
}

// Live: this display redraws, and takes the screen back when it closes.
func (t *TuiUi) Live() bool { return true }

func (t *TuiUi) Started(phases []engine.Phase) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.phases = append([]engine.Phase(nil), phases...)
	t.runStart = t.now()
	t.render()
}

func (t *TuiUi) PlanChanged(phases []engine.Phase) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.phases = append([]engine.Phase(nil), phases...)
	t.render()
}

func (t *TuiUi) PhaseStarted(index int, phase engine.Phase) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.currentIndex = index
	t.current = &phase
	t.currentStart = t.now()
	t.status = ""
	t.tail.Clear()
	t.render()
}

// Output is one line of the running step. It is cleaned of escapes again here, although the
// runner already did: a raw escape that reached this display would move the cursor the frame
// arithmetic counts on.
func (t *TuiUi) Output(line string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.tail.Add(proc.Clean(line))
}

func (t *TuiUi) Status(status string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.status = status
}

func (t *TuiUi) PhaseFinished(outcome engine.PhaseOutcome) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.finished = append(t.finished, outcome)
	if outcome.State == engine.Failed {
		// The tail stays: the failing output is the most useful thing on the screen.
		t.status = ""
	}
	t.current = nil
	t.render()
}

func (t *TuiUi) Message(line string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.messages = append(t.messages, line)
	t.tail.Add(proc.Clean(line))
}

// Event is the right column's own tail. It is NOT cleared when a phase starts, the way the left
// one is: the platform's account of itself runs across phases, and that continuity is the point of
// showing it beside them.
func (t *TuiUi) Event(line string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.eventTail.Add(proc.Clean(line))
}

func (t *TuiUi) Finished(result engine.RunResult) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.result = &result
	t.render()
}

// render paints one frame. The caller holds the lock.
func (t *TuiUi) render() {
	if t.closed {
		return
	}
	t.frame++
	w, h := t.terminal.Size()
	if w <= 0 {
		w = 100
	}
	if h <= 0 {
		h = 30
	}
	width, height := max(40, w), max(12, h)
	clear := false
	if width != t.cols || height != t.rows {
		t.cols, t.rows = width, height
		clear = true
	}
	lines := t.frameLines(width)
	t.paint(lines, clear)
}

// frameLines is the frame's text, every line already cut to width.
func (t *TuiUi) frameLines(width int) []styledLine {
	var lines []styledLine
	add := func(text, style string) { lines = append(lines, styledLine{Fit(text, width), style}) }
	add(t.title(width), styleTitle)

	hidden := max(0, len(t.finished)-maxDoneLines)
	if hidden > 0 {
		add("  … "+strconv.Itoa(hidden)+" earlier phase"+plural(hidden)+" done", styleFaint)
	}
	for _, outcome := range t.finished[hidden:] {
		add("  "+t.doneLine(outcome), styleOf(outcome.State))
	}

	if t.current != nil {
		elapsed := Duration(t.now().Sub(t.currentStart))
		add(t.pointer()+" "+t.position(t.currentIndex)+" "+t.current.Title+"   "+t.spinner()+" "+elapsed,
			styleBold)
		if strings.TrimSpace(t.status) != "" {
			add("     "+t.status, styleYellow)
		}
	}

	running := 0
	if t.current != nil {
		running = 1
	}
	pending := len(t.phases) - len(t.finished) - running
	if pending > 0 {
		next := ""
		if nextIndex := len(t.finished) + running; nextIndex < len(t.phases) {
			next = " — next: " + t.phases[nextIndex].Title
		}
		add("  "+strconv.Itoa(pending)+" phase"+plural(pending)+" pending"+next, styleFaint)
	}
	if t.result != nil {
		style := styleBoldRed
		if t.result.ExitCode == 0 {
			style = styleBoldGreen
		}
		add("  "+Summary(*t.result), style)
	}
	events := EventColumn(width)
	add(Divider(width, events), styleFaint)

	body := max(3, t.rows-len(lines))
	tailLines := t.tail.Last(body)
	var eventLines []string
	if events > 0 {
		eventLines = t.eventTail.Last(body)
	}
	for i := 0; i < body; i++ {
		left, right := "", ""
		if i < len(tailLines) {
			left = tailLines[i]
		}
		if i < len(eventLines) {
			right = eventLines[i]
		}
		if left == "" && right == "" {
			lines = append(lines, styledLine{})
		} else {
			add(Row(left, right, width, events), styleNone)
		}
	}
	return lines
}

// paint writes the frame in one write: the cursor home, each line followed by an erase to its
// end, and an erase of everything below. A frame taller than the screen keeps its last rows, as
// JLine's full-screen Display did.
func (t *TuiUi) paint(lines []styledLine, clear bool) {
	if len(lines) > t.rows {
		lines = lines[len(lines)-t.rows:]
	}
	var b strings.Builder
	b.WriteString("\x1b[?25l")
	if clear {
		b.WriteString("\x1b[2J")
	}
	b.WriteString("\x1b[H")
	for i, line := range lines {
		if line.style != "" {
			b.WriteString(line.style)
			b.WriteString(line.text)
			b.WriteString(styleReset)
		} else {
			b.WriteString(line.text)
		}
		b.WriteString("\x1b[K")
		if i < len(lines)-1 {
			b.WriteString("\r\n")
		}
	}
	b.WriteString("\x1b[J")
	_, _ = io.WriteString(t.terminal, b.String())
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// EventColumn is how many columns the event pane gets, or 0 for "this terminal is too narrow to
// split".
//
// A third of the screen, bounded at both ends: less than MinEventColumn shows a timestamp and
// half a name, and more than MaxEventColumn takes room from build output for a column whose lines
// are short by construction. It depends on the width alone, so the divider only ever moves when
// the terminal is resized.
func EventColumn(width int) int {
	if width < MinSplitWidth {
		return 0
	}
	return min(max(width/3, MinEventColumn), MaxEventColumn)
}

// Row is one row of the lower region: the step's line, padded to the split, then the event line.
//
// Each side is cut to its OWN width before they are joined. A line that wraps breaks the frame
// arithmetic, and cutting the pair afterwards would cut the event column away rather than the
// overlong build line that caused it. The padding is what makes the divider a straight vertical:
// without it the gutter would sit wherever the left line happened to end.
func Row(left, right string, width, eventColumn int) string {
	if eventColumn <= 0 {
		return Fit(left, width)
	}
	leftWidth := width - eventColumn - gutterWidth
	cut := Fit(left, leftWidth)
	return cut + strings.Repeat(" ", max(0, leftWidth-utf8.RuneCountInString(cut))) + Gutter +
		Fit(right, eventColumn)
}

// Divider is the rule under the header, carrying the right column's only label.
func Divider(width, eventColumn int) string {
	if eventColumn <= 0 {
		return strings.Repeat("─", width)
	}
	const label = " platform events "
	return strings.Repeat("─", width-eventColumn-gutterWidth) + "─┬─" + label +
		strings.Repeat("─", max(0, eventColumn-utf8.RuneCountInString(label)))
}

func (t *TuiUi) title(width int) string {
	elapsed := Duration(t.now().Sub(t.runStart))
	return Fit("qits-bootstrap · "+elapsed+" elapsed · log "+t.logPath, width)
}

func (t *TuiUi) doneLine(outcome engine.PhaseOutcome) string {
	note := ""
	if strings.TrimSpace(outcome.Note) != "" {
		note = "  — " + outcome.Note
	}
	return t.mark(outcome.State) + " " + t.position(outcome.Index) + " " + outcome.Phase.Title +
		" (" + Duration(outcome.Took) + ")" + note
}

func (t *TuiUi) position(index int) string {
	return strconv.Itoa(index+1) + "/" + strconv.Itoa(len(t.phases))
}

func (t *TuiUi) mark(state engine.PhaseState) string {
	switch state {
	case engine.Done:
		return t.pick("✓", "ok")
	case engine.Skipped:
		return t.pick("·", "--")
	case engine.Warned:
		return "!"
	case engine.Failed:
		return t.pick("✗", "XX")
	}
	return " "
}

func (t *TuiUi) pick(unicode, ascii string) string {
	if t.unicode {
		return unicode
	}
	return ascii
}

func (t *TuiUi) pointer() string { return t.pick("▸", ">") }

func (t *TuiUi) spinner() string {
	frames := spinnerASCII
	if t.unicode {
		frames = spinnerUnicode
	}
	return frames[int(t.frame%int64(len(frames)))]
}

func styleOf(state engine.PhaseState) string {
	switch state {
	case engine.Done:
		return styleGreen
	case engine.Skipped:
		return styleFaint
	case engine.Warned:
		return styleYellow
	case engine.Failed:
		return styleBoldRed
	}
	return styleNone
}

// Close gives the screen back. The last frame is repainted as ordinary scrollback, so what the
// run did survives the program that drew it.
func (t *TuiUi) Close() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	t.mu.Unlock()
	close(t.stop)
	if t.tickerStarted {
		<-t.stopped
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var b strings.Builder
	// The frame goes: home, erase the screen, and the cursor is shown again.
	b.WriteString("\x1b[H\x1b[2J\x1b[?25h")
	writeln := func(line string) { b.WriteString(line + "\n") }
	for _, outcome := range t.finished {
		writeln(t.doneLine(outcome))
	}
	for _, message := range t.messages {
		writeln(message)
	}
	if t.result != nil {
		writeln("")
		writeln(Summary(*t.result))
		if failure := t.result.Failure(); failure != nil {
			writeln("")
			writeln("FAILED: " + failure.Phase.Title)
			if failure.Error != nil {
				writeln("  " + failure.Error.Error())
			}
			writeln("")
			writeln(fmt.Sprintf("the last lines of that step (full log: %s):", t.logPath))
			for _, line := range t.tail.Last(30) {
				writeln("  " + line)
			}
		}
	}
	_, _ = io.WriteString(t.terminal, b.String())
}
