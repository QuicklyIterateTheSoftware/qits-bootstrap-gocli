package engine

// Ui is where a run shows itself: the live terminal display, plain sequential lines for anything
// that is not a terminal, and the watchers beside them (the browser view, the durable progress
// journal). Java: ui.Ui, declared here because the engine is its caller; package ui re-exports it.
//
// The engine calls it from the goroutine that runs the phases; Event alone arrives from the event
// feed's own goroutine, so an implementation that keeps state guards it.
type Ui interface {
	// Started is the plan, before anything runs. This is where the "of 47" comes from.
	Started(phases []Phase)

	// PlanChanged says the plan grew while the run was going: a phase handed back follow-up
	// phases, and this is the whole plan now, every phase already run unchanged at its index. A
	// display that cannot do better ignores it, and its total stays the one Started announced.
	PlanChanged(phases []Phase)

	PhaseStarted(index int, phase Phase)

	// Output is one line of the running phase's output.
	Output(line string)

	// Status is the running phase's current wait, replacing the previous one.
	Status(status string)

	PhaseFinished(outcome PhaseOutcome)

	// Finished is the last frame: the summary, and the failing tail if there is one.
	Finished(result RunResult)

	// Message is free text outside any phase — the closing summary of what was built.
	Message(line string)

	// Event is one line of what the PLATFORM says, as qits-events published it — a second stream
	// beside the running step's own output, and never mixed into it.
	//
	// It belongs to the run rather than to a phase: the event feed polls on its own goroutine
	// from the moment the boot starts, so these arrive between phases and during a wait. A
	// display shows them wherever it has room, or drops them.
	Event(line string)

	// Live is whether this display redraws. A live one takes the screen back when it closes, so
	// the caller prints the closing report afterwards; a plain one has already printed everything
	// it saw.
	Live() bool

	Close()
}

// UiDefaults is the Java interface's two default methods, for a display to embed: PlanChanged
// ignores the grown plan, and Live answers false.
type UiDefaults struct{}

func (UiDefaults) PlanChanged([]Phase) {}
func (UiDefaults) Live() bool          { return false }
