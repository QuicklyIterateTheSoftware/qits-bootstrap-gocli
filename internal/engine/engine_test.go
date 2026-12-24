package engine

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The engine is the part of the boot that can be proven without a docker daemon.

// recordingUi records what the display was told, in order.
type recordingUi struct {
	UiDefaults
	events   []string
	outcomes []PhaseOutcome
	result   *RunResult
}

func (u *recordingUi) Started(phases []Phase) {
	u.events = append(u.events, fmt.Sprintf("started:%d", len(phases)))
}
func (u *recordingUi) PlanChanged(phases []Phase) {
	ids := make([]string, len(phases))
	for i, p := range phases {
		ids[i] = p.ID
	}
	u.events = append(u.events, "plan:["+strings.Join(ids, ", ")+"]")
}
func (u *recordingUi) PhaseStarted(_ int, phase Phase) {
	u.events = append(u.events, "start:"+phase.ID)
}
func (u *recordingUi) Output(line string)   { u.events = append(u.events, "out:"+line) }
func (u *recordingUi) Status(status string) { u.events = append(u.events, "status:"+status) }
func (u *recordingUi) PhaseFinished(o PhaseOutcome) {
	u.outcomes = append(u.outcomes, o)
	u.events = append(u.events, "end:"+o.Phase.ID+":"+o.State.String())
}
func (u *recordingUi) Finished(r RunResult) { u.result = &r }
func (u *recordingUi) Message(line string)  { u.events = append(u.events, "message:"+line) }
func (u *recordingUi) Event(line string)    { u.events = append(u.events, "ev:"+line) }
func (u *recordingUi) Close()               {}

func phase(id string, action Action) Phase {
	return Phase{ID: id, Title: "title of " + id, Action: action}
}

func ok(id string) Phase {
	return Phase{ID: id, Title: id, Action: func(context.Context, PhaseContext) error { return nil }}
}

func run(ui Ui, phases ...Phase) RunResult {
	return NewPhaseEngine(ui).Run(context.Background(), phases)
}

// containsSubsequence is AssertJ's containsSubsequence: want appears in got in order, gaps
// allowed.
func containsSubsequence(t *testing.T, got []string, want ...string) {
	t.Helper()
	i := 0
	for _, g := range got {
		if i < len(want) && g == want[i] {
			i++
		}
	}
	if i < len(want) {
		t.Errorf("%v does not contain the subsequence %v (stopped at %q)", got, want, want[i])
	}
}

func ids(outcomes []PhaseOutcome) []string {
	out := make([]string, len(outcomes))
	for i, o := range outcomes {
		out[i] = o.Phase.ID
	}
	return out
}

func TestRunsEveryPhaseInOrder(t *testing.T) {
	ui := &recordingUi{}
	result := run(ui,
		phase("one", func(_ context.Context, pc PhaseContext) error { pc.Log("hello"); return nil }),
		phase("two", nil),
		phase("three", nil))

	if result.ExitCode != 0 {
		t.Errorf("exit %d", result.ExitCode)
	}
	containsSubsequence(t, ui.events, "started:3", "start:one", "out:hello",
		"end:one:DONE", "start:two", "end:two:DONE", "start:three", "end:three:DONE")
	if result.Count(Done) != 3 {
		t.Errorf("done %d", result.Count(Done))
	}
}

func TestAFailingPhaseStopsTheRun(t *testing.T) {
	ui := &recordingUi{}
	var ran []string
	result := run(ui,
		phase("first", func(context.Context, PhaseContext) error { ran = append(ran, "first"); return nil }),
		phase("boom", func(context.Context, PhaseContext) error { return errors.New("the daemon said no") }),
		phase("never", func(context.Context, PhaseContext) error { ran = append(ran, "never"); return nil }))

	if !reflect.DeepEqual(ran, []string{"first"}) {
		t.Errorf("ran %v", ran)
	}
	if result.ExitCode != 2 {
		t.Errorf("exit %d", result.ExitCode)
	}
	failure := result.Failure()
	if failure == nil || failure.Phase.ID != "boom" || failure.Note != "the daemon said no" {
		t.Fatalf("failure %+v", failure)
	}
	if ui.result == nil || !reflect.DeepEqual(*ui.result, result) {
		t.Error("the display was not given the result")
	}
}

func TestAWarningKeepsGoingAndMakesTheExitCodeNonzero(t *testing.T) {
	ui := &recordingUi{}
	result := run(ui,
		phase("deploy", func(_ context.Context, pc PhaseContext) error { pc.Warn("no deployment row after an hour"); return nil }),
		phase("after", nil))

	if result.ExitCode != 1 || result.Count(Warned) != 1 || result.Count(Done) != 1 {
		t.Errorf("%+v", result)
	}
	if ui.outcomes[0].Note != "no deployment row after an hour" {
		t.Error(ui.outcomes[0].Note)
	}
}

func TestASkippedPhaseSaysWhy(t *testing.T) {
	ui := &recordingUi{}
	result := run(ui,
		phase("publish", func(context.Context, PhaseContext) error { return Skip("already published") }),
		phase("after", nil))

	if result.ExitCode != 0 || ui.outcomes[0].State != Skipped || ui.outcomes[0].Note != "already published" {
		t.Errorf("%+v", ui.outcomes[0])
	}
}

func TestEveryPhaseIsTimed(t *testing.T) {
	var nanos int64
	ui := &recordingUi{}
	result := NewPhaseEngineWithClock(ui, func() int64 { return nanos }).Run(context.Background(), []Phase{
		phase("slow", func(context.Context, PhaseContext) error { nanos += int64(2 * time.Minute); return nil }),
		phase("quick", func(context.Context, PhaseContext) error { nanos += int64(3 * time.Second); return nil }),
	})

	if ui.outcomes[0].Took != 2*time.Minute || ui.outcomes[1].Took != 3*time.Second || result.Took != 123*time.Second {
		t.Errorf("%v %v %v", ui.outcomes[0].Took, ui.outcomes[1].Took, result.Took)
	}
}

func TestAPhaseHandsBackFollowUpsThatRunImmediatelyAfterIt(t *testing.T) {
	ui := &recordingUi{}
	plan := Phase{ID: "plan", Title: "plan", Action: func(_ context.Context, pc PhaseContext) error {
		pc.Then(ok("a"), ok("b"))
		return nil
	}}

	result := run(ui, ok("first"), plan, ok("last"))

	if result.ExitCode != 0 {
		t.Errorf("exit %d", result.ExitCode)
	}
	containsSubsequence(t, ui.events, "started:3", "start:first", "start:plan",
		"plan:[first, plan, a, b, last]", "end:plan:DONE", "start:a", "start:b", "start:last")
	if got := ids(result.Outcomes); !reflect.DeepEqual(got, []string{"first", "plan", "a", "b", "last"}) {
		t.Error(got)
	}
	for i, o := range result.Outcomes {
		if o.Index != i {
			t.Errorf("outcome %d has index %d", i, o.Index)
		}
	}
}

func TestAFailingOrSkippedPhaseAddsNothing(t *testing.T) {
	ui := &recordingUi{}
	failing := Phase{ID: "plan", Title: "plan", Action: func(_ context.Context, pc PhaseContext) error {
		pc.Then(ok("a"))
		return errors.New("dependency cycle: x, y")
	}}
	skipping := Phase{ID: "skip", Title: "skip", Action: func(_ context.Context, pc PhaseContext) error {
		pc.Then(ok("b"))
		return Skip("nothing to plan")
	}}

	if got := ids(run(ui, skipping, ok("c")).Outcomes); !reflect.DeepEqual(got, []string{"skip", "c"}) {
		t.Error(got)
	}
	result := run(ui, failing, ok("c"))
	if result.ExitCode != 2 || len(result.Outcomes) != 1 || result.Outcomes[0].Note != "dependency cycle: x, y" {
		t.Errorf("%+v", result)
	}
	for _, event := range ui.events {
		if strings.HasPrefix(event, "plan:") {
			t.Errorf("the plan changed: %s", event)
		}
	}
}

func TestAFollowUpWhoseIdIsAlreadyPlannedFailsThePhaseThatAskedForIt(t *testing.T) {
	ui := &recordingUi{}
	plan := Phase{ID: "plan", Title: "plan", Action: func(_ context.Context, pc PhaseContext) error {
		pc.Then(ok("last"))
		return nil
	}}

	result := run(ui, plan, ok("last"))

	if result.ExitCode != 2 || len(result.Outcomes) != 1 ||
		!strings.Contains(result.Outcomes[0].Note, "phase id last is already in the plan") {
		t.Errorf("%+v", result)
	}
}

// The Go engine's own claim: a panic is a failure, not a crash that leaves the display unclosed.
func TestAPanickingPhaseFailsLikeAnError(t *testing.T) {
	ui := &recordingUi{}
	result := run(ui, phase("boom", func(context.Context, PhaseContext) error { panic("nil map") }), ok("never"))
	if result.ExitCode != 2 || result.Outcomes[0].Note != "nil map" || ui.result == nil {
		t.Errorf("%+v", result)
	}
}

func TestFormatDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		9 * time.Second: "9s", 130 * time.Second: "2m10s", 64 * time.Minute: "1h04m",
		10 * time.Minute: "10m00s", -time.Second: "0s", 0: "0s",
	} {
		if got := FormatDuration(d); got != want {
			t.Errorf("FormatDuration(%v) = %s, want %s", d, got, want)
		}
	}
	if got := Fit("abcdef", 4); got != "abc…" {
		t.Error(got)
	}
	if got := Fit("abc", 4); got != "abc" {
		t.Error(got)
	}
	if got := Fit("abc", 1); got != "" {
		t.Error(got)
	}
}
