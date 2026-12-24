package ui

import (
	"bytes"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
)

// --- TuiColumnsTest: the lower region's split -------------------------------------------------
//
// A line that wraps breaks the frame arithmetic, so the one thing every case here asserts is that
// a row is exactly as wide as the terminal, whatever is in it.

func runes(s string) int { return utf8.RuneCountInString(s) }

func runeIndex(s string, r rune) int {
	i := strings.IndexRune(s, r)
	if i < 0 {
		return -1
	}
	return utf8.RuneCountInString(s[:i])
}

func TestTheEventColumn(t *testing.T) {
	for _, c := range []struct {
		name  string
		width int
		want  int
	}{
		{"a wide terminal gives the events a third of it", 120, 40},
		// A third of 100 is 33, which shows a clock and half a name.
		{"kept at its lower bound", 100, MinEventColumn},
		// A third of 300 would take a hundred columns from the build output for nothing.
		{"kept at its upper bound", 300, MaxEventColumn},
		// Below the threshold there is no second column at all — half of eighty reads as neither.
		{"just under the split", MinSplitWidth - 1, 0},
		{"a narrow terminal keeps one column", 80, 0},
	} {
		if got := EventColumn(c.width); got != c.want {
			t.Errorf("%s: EventColumn(%d) = %d, want %d", c.name, c.width, got, c.want)
		}
	}
}

func TestANarrowTerminalsRowIsTheLeftLineAlone(t *testing.T) {
	if got := Row("[INFO] building", "14:22:07 SCMRelease qits-stt", 80, 0); got != "[INFO] building" {
		t.Errorf("%q", got)
	}
}

func TestTheLeftIsPaddedToTheSplitSoTheDividerDoesNotMove(t *testing.T) {
	shortLine := Row("a", "14:22:07 One", 120, 40)
	longer := Row("a much longer line of build output", "14:22:09 Two", 120, 40)

	if runeIndex(shortLine, '│') != 78 || runeIndex(longer, '│') != 78 {
		t.Errorf("the divider sits at %d and %d", runeIndex(shortLine, '│'), runeIndex(longer, '│'))
	}
	if !strings.HasPrefix(shortLine, "a ") || !strings.HasSuffix(shortLine, Gutter+"14:22:07 One") {
		t.Errorf("%q", shortLine)
	}
}

// Each side is cut to its own width: an overlong build line must not eat the event column.
func TestEachColumnIsCutToItsOwnWidth(t *testing.T) {
	row := []rune(Row(strings.Repeat("x", 400), strings.Repeat("y", 400), 120, 40))

	if len(row) != 120 {
		t.Fatalf("width %d", len(row))
	}
	if got := string(row[:77]); got != strings.Repeat("x", 76)+"…" {
		t.Errorf("left %q", got)
	}
	if got := string(row[80:]); got != strings.Repeat("y", 39)+"…" {
		t.Errorf("right %q", got)
	}
}

func TestARowWithNothingOnTheRightIsStillTheLeftColumnsWidth(t *testing.T) {
	if got, want := Row("[INFO] building", "", 120, 40), "[INFO] building"+strings.Repeat(" ", 77-15)+Gutter; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestTheDividerCarriesTheColumnsOnlyLabel(t *testing.T) {
	divider := Divider(120, 40)
	if runes(divider) != 120 {
		t.Errorf("width %d", runes(divider))
	}
	if !strings.Contains(divider, "┬─ platform events ") {
		t.Errorf("%q", divider)
	}
	if runeIndex(divider, '┬') != runeIndex(Row("", "", 120, 40), '│') {
		t.Errorf("the ┬ is at %d, the │ at %d", runeIndex(divider, '┬'), runeIndex(Row("", "", 120, 40), '│'))
	}
}

func TestANarrowTerminalsDividerIsAPlainRule(t *testing.T) {
	if got := Divider(80, 0); got != strings.Repeat("─", 80) {
		t.Errorf("%q", got)
	}
}

// --- the frame ----------------------------------------------------------------------------------

type fakeTerminal struct {
	mu            sync.Mutex
	out           bytes.Buffer
	width, height int
	unicode       bool
}

func (f *fakeTerminal) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.out.Write(p)
}
func (f *fakeTerminal) Size() (int, int) { return f.width, f.height }
func (f *fakeTerminal) Unicode() bool    { return f.unicode }
func (f *fakeTerminal) take() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.out.String()
	f.out.Reset()
	return s
}

// screen is the last frame's visible text: escapes out, one entry per row.
func screen(frame string) []string {
	last := strings.LastIndex(frame, "\x1b[H")
	if last >= 0 {
		frame = frame[last+len("\x1b[H"):]
	}
	var rows []string
	for _, row := range strings.Split(frame, "\r\n") {
		rows = append(rows, stripEscapes(row))
	}
	return rows
}

func stripEscapes(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && (s[j] < '@' || s[j] > '~') {
				j++
			}
			i = j
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func clockAt(start time.Time) (func() time.Time, func(time.Duration)) {
	now := start
	return func() time.Time { return now }, func(d time.Duration) { now = now.Add(d) }
}

func TestTheFrameShowsWhereTheBootIs(t *testing.T) {
	term := &fakeTerminal{width: 120, height: 20, unicode: true}
	now, advance := clockAt(time.Date(2026, 8, 10, 14, 0, 0, 0, time.UTC))
	tui := newTuiUi(term, 200, "qits-bootstrap-cli.log", now)
	plan := []engine.Phase{{ID: "a", Title: "publish qits-eventstream 1.0.0"},
		{ID: "b", Title: "build the seed image qits/idp:latest"}, {ID: "c", Title: "deploy"}}
	tui.Started(plan)
	tui.PhaseStarted(0, plan[0])
	advance(41 * time.Second)
	tui.PhaseFinished(engine.PhaseOutcome{Index: 0, Phase: plan[0], State: engine.Done, Took: 41 * time.Second})
	tui.PhaseStarted(1, plan[1])
	tui.Status("waiting for the native build")
	tui.Output("\x1b[32m[INFO] Building qits-platform-idp\x1b[0m")
	tui.Event("14:22:01 SCMRelease qits-stt 1.4.0")
	advance(130 * time.Second)
	tui.tick()

	frame := term.take()
	if !strings.Contains(frame, "\x1b[2J") {
		t.Error("the first frame does not clear the screen")
	}
	rows := screen(frame)
	if len(rows) != 20 {
		t.Fatalf("%d rows, want the terminal's 20: %q", len(rows), rows)
	}
	for i, row := range rows {
		if runes(row) > 120 {
			t.Errorf("row %d is %d wide: %q", i, runes(row), row)
		}
	}
	want := []string{
		"qits-bootstrap · 2m51s elapsed · log qits-bootstrap-cli.log",
		"  ✓ 1/3 publish qits-eventstream 1.0.0 (41s)",
		// The fifth frame: Started, PhaseStarted, PhaseFinished, PhaseStarted, the tick.
		"▸ 2/3 build the seed image qits/idp:latest   ⠴ 2m10s",
		"     waiting for the native build",
		"  1 phase pending — next: deploy",
		Divider(120, 40),
		Row("[INFO] Building qits-platform-idp", "14:22:01 SCMRelease qits-stt 1.4.0", 120, 40),
		"",
	}
	for i, w := range want {
		if rows[i] != w {
			t.Errorf("row %d = %q, want %q", i, rows[i], w)
		}
	}
	// The next frame homes the cursor without clearing: the screen does not flicker.
	tui.tick()
	if strings.Contains(term.take(), "\x1b[2J") {
		t.Error("a frame of the same size clears the screen")
	}
	// A resize clears it once.
	term.width = 80
	tui.tick()
	frame = term.take()
	if !strings.Contains(frame, "\x1b[2J") || !strings.Contains(frame, strings.Repeat("─", 80)) {
		t.Errorf("a resized frame: %q", frame)
	}
}

func TestEarlierPhasesFoldIntoOneLineAndAsciiTerminalsGetAsciiMarks(t *testing.T) {
	term := &fakeTerminal{width: 80, height: 30}
	now, _ := clockAt(time.Date(2026, 8, 10, 14, 0, 0, 0, time.UTC))
	tui := newTuiUi(term, 200, "run.log", now)
	var plan []engine.Phase
	for i := 0; i < 9; i++ {
		plan = append(plan, engine.Phase{ID: string(rune('a' + i)), Title: "phase " + string(rune('a'+i))})
	}
	tui.Started(plan)
	for i := 0; i < 8; i++ {
		state := engine.Done
		note := ""
		if i == 7 {
			state, note = engine.Skipped, "already there"
		}
		tui.PhaseFinished(engine.PhaseOutcome{Index: i, Phase: plan[i], State: state, Took: time.Second, Note: note})
	}
	rows := screen(term.take())
	want := []string{
		"qits-bootstrap · 0s elapsed · log run.log",
		"  … 2 earlier phases done",
		"  ok 3/9 phase c (1s)",
	}
	for i, w := range want {
		if rows[i] != w {
			t.Errorf("row %d = %q, want %q", i, rows[i], w)
		}
	}
	if rows[7] != "  -- 8/9 phase h (1s)  — already there" || rows[8] != "  1 phase pending — next: phase i" {
		t.Errorf("rows %q", rows[7:9])
	}
}

// Close hands the screen back: the last frame as ordinary scrollback, and the failing tail.
func TestClosingRepaintsTheRunAsScrollback(t *testing.T) {
	term := &fakeTerminal{width: 120, height: 20, unicode: true}
	now, _ := clockAt(time.Date(2026, 8, 10, 14, 0, 0, 0, time.UTC))
	tui := newTuiUi(term, 200, "run.log", now)
	plan := []engine.Phase{{ID: "a", Title: "build"}, {ID: "b", Title: "deploy"}}
	tui.Started(plan)
	tui.PhaseStarted(0, plan[0])
	tui.PhaseFinished(engine.PhaseOutcome{Index: 0, Phase: plan[0], State: engine.Done, Took: 2 * time.Second})
	tui.PhaseStarted(1, plan[1])
	tui.Output("ERROR: no such image")
	failed := engine.PhaseOutcome{Index: 1, Phase: plan[1], State: engine.Failed, Took: time.Second,
		Error: errors.New("deploying failed (exit 1)")}
	tui.PhaseFinished(failed)
	tui.Message("built: nothing")
	result := engine.RunResult{ExitCode: 2, Took: 3 * time.Second,
		Outcomes: []engine.PhaseOutcome{{Index: 0, Phase: plan[0], State: engine.Done}, failed}}
	tui.Finished(result)
	term.take()
	tui.Close()
	got := term.take()
	want := "\x1b[H\x1b[2J\x1b[?25h" +
		"✓ 1/2 build (2s)\n" +
		"✗ 2/2 deploy (1s)\n" +
		"built: nothing\n" +
		"\n" + Summary(result) + "\n" +
		"\nFAILED: deploy\n" +
		"  deploying failed (exit 1)\n" +
		"\nthe last lines of that step (full log: run.log):\n" +
		"  ERROR: no such image\n" +
		"  built: nothing\n"
	if got != want {
		t.Errorf("scrollback\n%q\nwant\n%q", got, want)
	}
	// Closed is closed: nothing more is drawn.
	tui.Output("late")
	tui.tick()
	tui.Close()
	if term.take() != "" {
		t.Error("a closed display drew again")
	}
}

func TestTheLiveDisplayRepaintsOnItsOwnAndStopsWhenClosed(t *testing.T) {
	term := &fakeTerminal{width: 120, height: 20}
	tui := NewTuiUi(term, 50, "run.log")
	if !tui.Live() {
		t.Error("the live display says it is not live")
	}
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(term.take(), "qits-bootstrap · ") {
		if time.Now().After(deadline) {
			t.Fatal("no frame was painted without being asked")
		}
		time.Sleep(50 * time.Millisecond)
	}
	tui.Close()
	term.take()
	time.Sleep(600 * time.Millisecond)
	if got := term.take(); got != "" {
		t.Errorf("painted after Close: %q", got)
	}
}

func TestTheLocaleDecidesUnicode(t *testing.T) {
	for _, c := range []struct {
		env  map[string]string
		want bool
	}{
		{map[string]string{"LANG": "en_US.UTF-8"}, true},
		{map[string]string{"LANG": "C.utf8"}, true},
		{map[string]string{"LC_ALL": "C", "LANG": "en_US.UTF-8"}, false},
		{map[string]string{"LC_CTYPE": "de_DE.UTF-8"}, true},
		{map[string]string{}, false},
	} {
		if got := localeIsUTF8(func(k string) string { return c.env[k] }); got != c.want {
			t.Errorf("%v: %v", c.env, got)
		}
	}
}
