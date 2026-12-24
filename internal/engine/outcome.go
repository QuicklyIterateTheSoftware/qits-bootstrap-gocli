package engine

import (
	"fmt"
	"strings"
	"time"
)

// PhaseOutcome is what became of one phase.
type PhaseOutcome struct {
	// Index is the zero-based position in the plan.
	Index int
	// Phase is the phase itself.
	Phase Phase
	// State is how it ended.
	State PhaseState
	// Took is wall time.
	Took time.Duration
	// Note is the skip reason, the warning, or whatever the phase wanted on its header line.
	Note string
	// Error is the failure, if it failed.
	Error error
}

// Failed is whether this phase stopped the run.
func (o PhaseOutcome) Failed() bool { return o.State == Failed }

// RunResult is the whole run.
type RunResult struct {
	// ExitCode is 0 all good, 1 something warned, 2 a phase failed and stopped the boot.
	ExitCode int
	Outcomes []PhaseOutcome
	Took     time.Duration
}

// Failure is the phase that stopped the run, or nil.
func (r RunResult) Failure() *PhaseOutcome {
	for i := range r.Outcomes {
		if r.Outcomes[i].Failed() {
			return &r.Outcomes[i]
		}
	}
	return nil
}

// Count is how many phases ended in this state.
func (r RunResult) Count(state PhaseState) int {
	n := 0
	for _, o := range r.Outcomes {
		if o.State == state {
			n++
		}
	}
	return n
}

// FormatDuration is "9s", "2m10s", "1h04m". Short enough to sit at the end of a header line.
// Java: ui.Format.duration.
func FormatDuration(d time.Duration) string {
	seconds := int64(d / time.Second)
	if seconds < 0 {
		seconds = 0
	}
	if seconds < 60 {
		return fmt.Sprintf("%ds", seconds)
	}
	if seconds < 3600 {
		return fmt.Sprintf("%dm%02ds", seconds/60, seconds%60)
	}
	return fmt.Sprintf("%dh%02dm", seconds/3600, (seconds%3600)/60)
}

// Fit cuts a line to the width of the terminal so nothing wraps into the next region. Java:
// ui.Format.fit. The width is in characters (runes), as Java's String.length was for the Basic
// Multilingual Plane.
func Fit(line string, width int) string {
	if width <= 1 {
		return ""
	}
	runes := []rune(line)
	if len(runes) <= width {
		return line
	}
	return string(runes[:width-1]) + "…"
}

// javaClassName is the short type name of an error, which is what the Java engine put on a failed
// phase's line when the exception carried no message (getClass().getSimpleName()).
func javaClassName(err error) string {
	name := fmt.Sprintf("%T", err)
	name = strings.TrimPrefix(name, "*")
	if i := strings.LastIndex(name, "."); i >= 0 {
		name = name[i+1:]
	}
	return name
}
