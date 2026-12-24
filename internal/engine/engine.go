package engine

import (
	"context"
	"fmt"
	"time"
)

// PhaseEngine runs an ordered list of phases and reports every transition to the Ui.
//
// The rules are the script's: a phase that fails stops the boot (exit 2); a phase that warns lets
// the boot continue and makes the exit code 1; a phase that skips says why. Nothing here knows
// what a phase does — the engine is the part that can be tested without docker.
type PhaseEngine struct {
	ui        Ui
	nanoClock func() int64
}

// NewPhaseEngine is an engine on the monotonic clock.
func NewPhaseEngine(ui Ui) *PhaseEngine {
	start := time.Now()
	return NewPhaseEngineWithClock(ui, func() int64 { return int64(time.Since(start)) })
}

// NewPhaseEngineWithClock takes the clock as an argument so a test can measure phase timing
// without sleeping.
func NewPhaseEngineWithClock(ui Ui, nanoClock func() int64) *PhaseEngine {
	return &PhaseEngine{ui: ui, nanoClock: nanoClock}
}

// Run runs plan in order. A phase may hand back follow-up phases (PhaseContext.Then); they are
// inserted immediately after it, and the displays are told the plan changed — so the header's
// total grows when they arrive, and is provisional until then.
//
// A panic in a phase fails that phase like an error does — the Java engine caught Throwable —
// so the displays still get their last frame and the run its exit code.
func (e *PhaseEngine) Run(ctx context.Context, plan []Phase) RunResult {
	phases := append([]Phase(nil), plan...)
	e.ui.Started(copyPhases(phases))
	var outcomes []PhaseOutcome
	runStart := e.nanoClock()
	exit := 0

	for i := 0; i < len(phases); i++ {
		phase := phases[i]
		e.ui.PhaseStarted(i, phase)
		start := e.nanoClock()
		recorder := &recorder{ui: e.ui}
		var state PhaseState
		var note string
		var failure error

		err := runAction(ctx, phase, recorder)
		if reason, skipped := IsSkip(err); skipped {
			state, note = Skipped, reason
		} else if err != nil {
			state, failure = Failed, err
		} else {
			state, note = Done, recorder.note
			if recorder.warned {
				state, note = Warned, recorder.warning
			}
			if len(recorder.followUps) > 0 {
				grown, insertErr := insert(phases, i+1, recorder.followUps)
				if insertErr != nil {
					state, note, failure = Failed, "", insertErr
				} else {
					phases = grown
					e.ui.PlanChanged(copyPhases(phases))
				}
			}
		}
		if state == Failed {
			note = failure.Error()
			if note == "" {
				note = javaClassName(failure)
			}
		}
		took := time.Duration(e.nanoClock() - start)
		outcome := PhaseOutcome{Index: i, Phase: phase, State: state, Took: took, Note: note, Error: failure}
		outcomes = append(outcomes, outcome)
		e.ui.PhaseFinished(outcome)

		if state == Failed {
			exit = 2
			break
		}
		if state == Warned {
			exit = max(exit, 1)
		}
	}

	result := RunResult{ExitCode: exit, Outcomes: outcomes, Took: time.Duration(e.nanoClock() - runStart)}
	e.ui.Finished(result)
	return result
}

func runAction(ctx context.Context, phase Phase, pc PhaseContext) (err error) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(error); ok {
				err = e
			} else {
				err = fmt.Errorf("%v", r)
			}
		}
	}()
	if phase.Action == nil {
		return nil
	}
	return phase.Action(ctx, pc)
}

// insert puts follow-ups in at `at`; an id the plan already holds fails the phase that asked.
func insert(phases []Phase, at int, followUps []Phase) ([]Phase, error) {
	ids := map[string]bool{}
	for _, phase := range phases {
		ids[phase.ID] = true
	}
	for _, followUp := range followUps {
		if ids[followUp.ID] {
			return nil, fmt.Errorf("phase id %s is already in the plan; a follow-up phase needs an id of its own", followUp.ID)
		}
		ids[followUp.ID] = true
	}
	grown := make([]Phase, 0, len(phases)+len(followUps))
	grown = append(grown, phases[:at]...)
	grown = append(grown, followUps...)
	return append(grown, phases[at:]...), nil
}

func copyPhases(phases []Phase) []Phase { return append([]Phase(nil), phases...) }

// recorder is the context handed to a phase: everything it says goes straight to the display.
type recorder struct {
	ui        Ui
	note      string
	warning   string
	warned    bool
	followUps []Phase
}

func (r *recorder) Then(phases ...Phase) { r.followUps = append(r.followUps, phases...) }
func (r *recorder) Log(line string)      { r.ui.Output(line) }
func (r *recorder) Status(status string) { r.ui.Status(status) }
func (r *recorder) Note(note string)     { r.note = note }

func (r *recorder) Warn(message string) {
	// First warning wins on the header line; every one of them is in the body and the log.
	if !r.warned {
		r.warned, r.warning = true, message
	}
	r.ui.Output("!! " + message)
}
