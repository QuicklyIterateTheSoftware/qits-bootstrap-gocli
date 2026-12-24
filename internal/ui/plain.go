package ui

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
)

// EventPrefix marks a line as the platform's rather than the boot's.
const EventPrefix = "  ev| "

// PlainUi is the fallback for anything that is not a terminal: a pipe, a CI job, a dumb TERM.
// Same information, in the order it happened, one line at a time — no cursor moves, no redraw,
// nothing a log file cannot hold.
type PlainUi struct {
	engine.UiDefaults
	mu                 sync.Mutex
	out                io.Writer
	statusRepeatMillis int64
	clock              func() int64
	total              int
	index              int
	lastStatus         string
	lastStatusAt       int64
	statusPrinted      bool
}

// NewPlainUi prints to out, repeating an unchanged wait every 15 seconds.
func NewPlainUi(out io.Writer) *PlainUi {
	return NewPlainUiWithClock(out, 15_000, func() int64 { return time.Now().UnixMilli() })
}

// NewPlainUiWithClock takes a clock so a test does not have to wait for the status throttle.
func NewPlainUiWithClock(out io.Writer, statusRepeatMillis int64, clock func() int64) *PlainUi {
	return &PlainUi{out: out, statusRepeatMillis: statusRepeatMillis, clock: clock}
}

func (p *PlainUi) println(line string) { _, _ = io.WriteString(p.out, line+"\n") }

func (p *PlainUi) Started(phases []engine.Phase) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.total = len(phases)
	p.println(fmt.Sprintf("qits-bootstrap: %d phases", p.total))
}

func (p *PlainUi) PlanChanged(phases []engine.Phase) {
	p.mu.Lock()
	defer p.mu.Unlock()
	grown := len(phases) - p.total
	p.total = len(phases)
	p.println(fmt.Sprintf("qits-bootstrap: %d phases planned, %d in all", grown, p.total))
}

func (p *PlainUi) PhaseStarted(index int, phase engine.Phase) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.index = index + 1
	p.lastStatus = ""
	p.lastStatusAt = 0
	p.statusPrinted = false
	p.println("")
	p.println(fmt.Sprintf("==> %d/%d %s", p.index, p.total, phase.Title))
}

func (p *PlainUi) Output(line string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.println("    " + line)
}

// Status prints a wait's line. A wait polls every ten seconds and its status carries the elapsed
// time, so printing every one of them would bury an hour-long deployment in its own clock. What
// gets a line is a change in WHAT is being waited on, or the repeat interval passing.
func (p *PlainUi) Status(status string) {
	if strings.TrimSpace(status) == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.clock()
	subject := statusSubject(status)
	changed := subject != p.lastStatus
	stale := !p.statusPrinted || now-p.lastStatusAt >= p.statusRepeatMillis
	if changed || stale {
		p.println("  · " + status)
		p.lastStatus = subject
		p.lastStatusAt = now
		p.statusPrinted = true
	}
}

// statusSubject is the part before the clock: what is being polled and what it last answered.
func statusSubject(status string) string {
	if at := strings.Index(status, " · "); at >= 0 {
		return status[:at]
	}
	return status
}

func (p *PlainUi) PhaseFinished(outcome engine.PhaseOutcome) {
	p.mu.Lock()
	defer p.mu.Unlock()
	note := ""
	if strings.TrimSpace(outcome.Note) != "" {
		note = " — " + outcome.Note
	}
	p.println(fmt.Sprintf("%s %d/%d %s (%s)%s", Marker(outcome.State), p.index, p.total,
		outcome.Phase.Title, Duration(outcome.Took), note))
	if outcome.State == engine.Failed {
		p.println("")
		p.println("FAILED: " + outcome.Phase.Title)
		if outcome.Error != nil {
			p.println("  " + outcome.Error.Error())
		}
	}
}

func (p *PlainUi) Message(line string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.println(line)
}

// Event interleaves the platform's events where they arrived, under a prefix of their own: a line
// stream has no second column. The same narrow marking ci| and pd| carry, so a reader can tell at
// a glance whose line this is.
func (p *PlainUi) Event(line string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.println(EventPrefix + line)
}

func (p *PlainUi) Finished(result engine.RunResult) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.println("")
	p.println(Summary(result))
}

// Close flushes a buffered writer; a plain one has already printed everything it saw.
func (p *PlainUi) Close() {
	if f, ok := p.out.(interface{ Flush() error }); ok {
		_ = f.Flush()
	}
}

// Summary is the one-line verdict, shared with the live display and the browser's state.
func Summary(result engine.RunResult) string {
	took := Duration(result.Took)
	switch result.ExitCode {
	case 0:
		return fmt.Sprintf("done: %d phases, %d skipped, in %s", result.Count(engine.Done),
			result.Count(engine.Skipped), took)
	case 1:
		return fmt.Sprintf("finished with warnings: %d phase(s) need a look, in %s",
			result.Count(engine.Warned), took)
	}
	failed := "unknown failure"
	if f := result.Failure(); f != nil {
		failed = f.Phase.Title
	}
	return "stopped after " + took + ": " + failed
}

// Marker is the four characters a phase's header line starts with.
func Marker(state engine.PhaseState) string {
	switch state {
	case engine.Done:
		return "  ok"
	case engine.Skipped:
		return "skip"
	case engine.Warned:
		return "warn"
	case engine.Failed:
		return "FAIL"
	}
	return "  .."
}
