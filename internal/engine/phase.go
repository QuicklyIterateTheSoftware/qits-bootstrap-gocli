// Package engine is the phase state machine: Phase, PhaseEngine, PhaseContext and Waiter, and the
// Ui interface the engine reports every transition to. Nothing here knows what a phase does — the
// engine is the part that can be tested without docker.
//
// Java: eu.wohlben.qits.cli.bootstrap.engine, plus ui.Ui and ui.Format, which live here because
// the engine is what calls them and Go allows no import cycle between the two packages.
package engine

import (
	"context"
	"errors"
)

// Phase is one step of the boot. The list of them is built at startup from configuration, which
// is what makes the "3/47" in the header a real count rather than a guess — until a phase plans
// more of the run (PhaseContext.Then), when the count grows by what it planned.
type Phase struct {
	// ID is stable, machine-readable, unique in a run.
	ID string
	// Title is what the header says while this phase runs.
	Title string
	// Action is the work.
	Action Action
}

// Action is the work of a phase. An error fails the phase and stops the run; Skip ends it as
// SKIPPED instead. ctx is the run's: a cancelled one is Ctrl-C, and every blocking call in a phase
// takes it.
type Action func(ctx context.Context, pc PhaseContext) error

// PhaseContext is what a phase may say while it runs. Everything a phase knows about its own
// progress goes through here, because everything a phase knows is what the screen shows.
type PhaseContext interface {
	// Log is one line of the running step's output. Lands in the body region and in the full log.
	Log(line string)

	// Status is what this phase is waiting on right now — the poll target, the observed state,
	// the elapsed time and the deadline. Replaces the previous status rather than scrolling.
	Status(status string)

	// Note is a short note carried on this phase's line in the header once it is done.
	Note(note string)

	// Warn says something is wrong, but not wrong enough to stop the boot. The phase ends WARNED
	// and the run exits nonzero — the script's `overall=1`.
	Warn(message string)

	// Then is PHASES THIS ONE HAS WORKED OUT, TO RUN IMMEDIATELY AFTER IT, in this order. A plan
	// is built before anything runs, and some steps can only be named once an earlier phase has
	// read what they are — the train is one per repository the checkouts declare, and the
	// checkouts do not exist until sources has cloned them. The phases are inserted only when this
	// one ends DONE or WARNED; a phase that is skipped or fails adds nothing.
	//
	// A context that runs no follow-up phases (a test's, a Waiter's) may ignore it; the Java
	// default threw UnsupportedOperationException there.
	Then(followUps ...Phase)
}

// PhaseSkipped is what Skip returns: nothing to do, and the reason.
type PhaseSkipped struct{ Reason string }

func (s *PhaseSkipped) Error() string { return s.Reason }

// Skip ends the phase as SKIPPED with the reason on its header line: `return engine.Skip("...")`.
// Java: PhaseContext.skip, which threw PhaseSkipped.
func Skip(reason string) error { return &PhaseSkipped{Reason: reason} }

// IsSkip answers the reason when err is (or wraps) a Skip.
func IsSkip(err error) (string, bool) {
	var skipped *PhaseSkipped
	if errors.As(err, &skipped) {
		return skipped.Reason, true
	}
	return "", false
}

// PhaseState is how a phase ended.
type PhaseState int

const (
	// Pending is not reached yet.
	Pending PhaseState = iota
	Running
	Done
	// Skipped ran, decided there was nothing to do, and said why.
	Skipped
	// Warned finished, but something is wrong enough to make the run's exit code nonzero.
	Warned
	// Failed stopped the run.
	Failed
)

// String is the Java enum's name — what the browser's state.json carries.
func (s PhaseState) String() string {
	switch s {
	case Pending:
		return "PENDING"
	case Running:
		return "RUNNING"
	case Done:
		return "DONE"
	case Skipped:
		return "SKIPPED"
	case Warned:
		return "WARNED"
	case Failed:
		return "FAILED"
	}
	return "UNKNOWN"
}
