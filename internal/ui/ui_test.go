package ui

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
)

func phase(id, title string, action engine.Action) engine.Phase {
	return engine.Phase{ID: id, Title: title, Action: action}
}

func nothing(context.Context, engine.PhaseContext) error { return nil }

func run(ui Ui, phases ...engine.Phase) engine.RunResult {
	return engine.NewPhaseEngine(ui).Run(context.Background(), phases)
}

func containsAll(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("%q lacks %q", text, part)
		}
	}
}

func containsNone(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if strings.Contains(text, part) {
			t.Errorf("%q contains %q", text, part)
		}
	}
}

// --- BootState: what the browser is served ----------------------------------------------------

func stateUi() *StateUi { return NewStateUi(200, "") }

func TestTheSnapshotCarriesEveryPhaseWithItsOutcome(t *testing.T) {
	ui := stateUi()
	run(ui,
		phase("a", "build qits-platform-artifacts", func(_ context.Context, pc engine.PhaseContext) error {
			pc.Log("[INFO] building")
			return nil
		}),
		phase("b", "publish qits-eventstream", func(context.Context, engine.PhaseContext) error {
			return engine.Skip("already published")
		}))

	containsAll(t, ui.State().SnapshotJSON(), `"total":2`,
		`"id":"a","title":"build qits-platform-artifacts","state":"DONE"`,
		`"state":"SKIPPED","tookMs":0,"note":"already published"`,
		// Nothing is running any more, and the verdict is on the page.
		`"currentIndex":-1`, `"exitCode":0`, "done: 1 phases, 1 skipped")
}

// A phase that plans more of the run grows the browser's plan; what already ran keeps its outcome.
func TestAPlanThatGrowsMidRunKeepsWhatRanAndCountsWhatWasAdded(t *testing.T) {
	ui := stateUi()
	run(ui,
		phase("a", "first", func(_ context.Context, pc engine.PhaseContext) error { pc.Note("kept"); return nil }),
		phase("plan-train", "plan the train", func(_ context.Context, pc engine.PhaseContext) error {
			pc.Then(phase("push-x", "push x", nothing), phase("deploy-y", "deploy y", nothing))
			return nil
		}),
		phase("summary", "summary", nothing))

	containsAll(t, ui.State().SnapshotJSON(), `"total":5`,
		`"id":"a","title":"first","state":"DONE"`, `"note":"kept"`,
		`"id":"push-x","title":"push x","state":"DONE"`,
		`"id":"summary","title":"summary","state":"DONE"`)
}

func TestAFailureIsNamedInTheStateTheBrowserReads(t *testing.T) {
	ui := stateUi()
	run(ui, phase("boom", "build qits-ci", func(context.Context, engine.PhaseContext) error {
		return errors.New("build of qits/ci failed")
	}))
	containsAll(t, ui.State().SnapshotJSON(), `"state":"FAILED"`, "build of qits/ci failed", `"exitCode":2`)
}

func TestTheTailIsTheRunningStepsOutputAndItIsBounded(t *testing.T) {
	state := NewBootState(50)
	p := phase("a", "build", nothing)
	state.Started([]engine.Phase{p})
	state.PhaseStarted(0, p)
	for i := 0; i < 200; i++ {
		state.Output("line " + strconv.Itoa(i))
	}
	json := state.SnapshotJSON()
	containsAll(t, json, `"line 199"`, `"line 150"`)
	containsNone(t, json, `"line 149"`)
}

func TestTheTailStartsAgainWithEachPhase(t *testing.T) {
	state := NewBootState(200)
	one, two := phase("a", "first", nothing), phase("b", "second", nothing)
	state.Started([]engine.Phase{one, two})
	state.PhaseStarted(0, one)
	state.Output("output of the first phase")
	state.PhaseStarted(1, two)
	containsNone(t, state.SnapshotJSON(), "output of the first phase")
}

// The event column runs across phases: the platform's account of itself does not restart because
// this program moved to the next step.
func TestThePlatformsEventsAreTheirOwnColumnAndSurviveAPhaseChange(t *testing.T) {
	state := NewBootState(200)
	one, two := phase("a", "first", nothing), phase("b", "second", nothing)
	state.Started([]engine.Phase{one, two})
	state.PhaseStarted(0, one)
	state.Output("output of the first phase")
	state.Event("14:22:07 SCMRelease qits-stt 1.4.0")
	state.PhaseStarted(1, two)

	json := state.SnapshotJSON()
	containsNone(t, json, "output of the first phase")
	containsAll(t, json, `"events":["14:22:07 SCMRelease qits-stt 1.4.0"]`)
}

func TestAReaderIsToldWhatChangedSinceItLastLooked(t *testing.T) {
	state := NewBootState(200)
	p := phase("a", "build", nothing)
	state.Started([]engine.Phase{p})
	cursor := state.Seq()

	state.PhaseStarted(0, p)
	state.Output("[INFO] building")
	state.Event("14:22:07 SCMRelease qits-stt 1.4.0")
	state.Status("waiting for qits-ci — no run yet · 10s elapsed")

	events := state.Since(cursor)
	var types []string
	for _, e := range events {
		types = append(types, e.Type)
		// Each event is one SSE frame, so no value in it may carry a raw newline.
		if strings.Contains(e.JSON, "\n") {
			t.Errorf("a raw newline in %q", e.JSON)
		}
	}
	if !reflect.DeepEqual(types, []string{"snapshot", "line", "ev", "status"}) {
		t.Error(types)
	}
	containsAll(t, events[len(events)-1].JSON, "waiting for qits-ci")
	if got := state.Since(state.Seq()); len(got) != 0 {
		t.Error(got)
	}
}

func TestAReaderThatFellTooFarBehindIsToldToTakeAFreshSnapshot(t *testing.T) {
	state := NewBootState(200)
	p := phase("a", "build", nothing)
	state.Started([]engine.Phase{p})
	state.PhaseStarted(0, p)
	cursor := state.Seq()
	for i := 0; i < 1000; i++ {
		state.Output("line " + strconv.Itoa(i))
	}
	if state.HasEverythingAfter(cursor) || !state.HasEverythingAfter(state.Seq()) {
		t.Error("the ring did not roll")
	}
}

func TestQuotesAndNewlinesInOutputSurviveTheJson(t *testing.T) {
	state := NewBootState(200)
	p := phase("a", "build", nothing)
	state.Started([]engine.Phase{p})
	state.PhaseStarted(0, p)
	state.Output("said \"done\"\tand left")
	containsAll(t, state.SnapshotJSON(), `said \"done\"\tand left`)
}

func TestTheRunOfThisProcessIsWhatTheHttpLayerFinds(t *testing.T) {
	ui := stateUi()
	if PublishedState() != ui.State() {
		t.Error("the published state is not this run's")
	}
}

// --- CompositeUi: one run, two displays -------------------------------------------------------

type recorder struct {
	seen   []string
	live   bool
	closed bool
	broken bool
}

func (r *recorder) Started(phases []engine.Phase) {
	r.seen = append(r.seen, "started "+strconv.Itoa(len(phases)))
}
func (r *recorder) PlanChanged([]engine.Phase) {}
func (r *recorder) PhaseStarted(index int, p engine.Phase) {
	r.seen = append(r.seen, "start "+strconv.Itoa(index)+" "+p.ID)
}
func (r *recorder) Output(line string) {
	if r.broken {
		panic("the browser view broke")
	}
	r.seen = append(r.seen, "out "+line)
}
func (r *recorder) Status(status string) { r.seen = append(r.seen, "status "+status) }
func (r *recorder) PhaseFinished(o engine.PhaseOutcome) {
	r.seen = append(r.seen, "end "+strconv.Itoa(o.Index)+" "+o.State.String())
}
func (r *recorder) Message(line string) { r.seen = append(r.seen, "msg "+line) }
func (r *recorder) Event(line string)   { r.seen = append(r.seen, "ev "+line) }
func (r *recorder) Finished(result engine.RunResult) {
	r.seen = append(r.seen, "finished "+strconv.Itoa(result.ExitCode))
}
func (r *recorder) Live() bool { return r.live }
func (r *recorder) Close()     { r.closed = true }

func TestEveryEventReachesEveryDisplay(t *testing.T) {
	terminal, web := &recorder{live: true}, &recorder{}
	ui := NewCompositeUi(terminal, web)

	run(ui, phase("a", "build", func(_ context.Context, pc engine.PhaseContext) error {
		pc.Log("[INFO] building")
		pc.Status("waiting")
		return nil
	}))
	ui.Message("the platform is up")
	ui.Close()

	want := []string{"started 1", "start 0 a", "out [INFO] building", "status waiting", "end 0 DONE",
		"finished 0", "msg the platform is up"}
	if !reflect.DeepEqual(terminal.seen, want) || !reflect.DeepEqual(web.seen, want) {
		t.Errorf("%v\n%v", terminal.seen, web.seen)
	}
	if !terminal.closed || !web.closed {
		t.Error("not every display was closed")
	}
}

func TestTheTerminalDecidesWhetherTheDisplayIsLive(t *testing.T) {
	if !NewCompositeUi(&recorder{live: true}, &recorder{}).Live() || NewCompositeUi(&recorder{}, &recorder{}).Live() {
		t.Error("the terminal did not decide")
	}
}

func TestAWatcherThatThrowsDoesNotStopTheBoot(t *testing.T) {
	terminal := &recorder{live: true}
	ui := NewCompositeUi(terminal, &recorder{broken: true})
	ui.Output("[INFO] building")
	ui.Close()
	if !reflect.DeepEqual(terminal.seen, []string{"out [INFO] building"}) {
		t.Error(terminal.seen)
	}
}

// --- DurableProgress: the journal ------------------------------------------------------------

func TestFailedWorkerStateSurvivesAndAReplacementWorkerResumesIt(t *testing.T) {
	file := filepath.Join(t.TempDir(), "progress.json")
	build := phase("build", "build images", nothing)
	firstWorker, err := NewJournalUi(2000, "", file)
	if err != nil {
		t.Fatal(err)
	}
	firstWorker.Started([]engine.Phase{build})
	firstWorker.PhaseStarted(0, build)
	firstWorker.PhaseFinished(engine.PhaseOutcome{Index: 0, Phase: build, State: engine.Failed,
		Took: 4 * time.Second, Error: errors.New("builder exited")})

	supervisor := NewBootState(200)
	supervisor.ReplaceSnapshot(read(t, file))
	containsAll(t, supervisor.SnapshotJSON(), `"state":"FAILED"`, "builder exited")

	replacementWorker, err := NewJournalUi(2000, "", file)
	if err != nil {
		t.Fatal(err)
	}
	replacementWorker.Started([]engine.Phase{build})
	replacementWorker.PhaseStarted(0, build)
	replacementWorker.Output("replacement worker is building")
	supervisor.ReplaceSnapshot(read(t, file))

	json := supervisor.SnapshotJSON()
	containsAll(t, json, `"state":"RUNNING"`, "replacement worker is building")
	containsNone(t, json, "builder exited")
	if _, err := os.Stat(file + ".new"); !os.IsNotExist(err) {
		t.Error("the temporary file was left behind")
	}
}

func TestElapsedTimeKeepsAdvancingWhileAWorkerIsQuiet(t *testing.T) {
	supervisor := NewBootState(200)
	supervisor.ReplaceSnapshot(`{"now":1000,"currentIndex":0,"runElapsedMs":100,` +
		`"currentElapsedMs":50,"exitCode":null}`)
	time.Sleep(25 * time.Millisecond)
	containsNone(t, supervisor.SnapshotJSON(), `"runElapsedMs":100`, `"currentElapsedMs":50`)
}

func TestAJournalThatCannotBeWrittenRefusesAtOnce(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := NewJournalUi(200, "", filepath.Join(blocker, "progress.json"))
	if err == nil || !strings.Contains(err.Error(), "cannot publish bootstrap progress to") {
		t.Errorf("%v", err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// --- PlainUi: what a CI job or a piped run gets ----------------------------------------------

func TestMarksEveryPhaseWithItsPositionAndOutcome(t *testing.T) {
	var out bytes.Buffer
	var nanos int64
	result := engine.NewPhaseEngineWithClock(NewPlainUi(&out), func() int64 { return nanos }).Run(context.Background(), []engine.Phase{
		phase("a", "build qits-platform-artifacts", func(_ context.Context, pc engine.PhaseContext) error {
			pc.Log("[INFO] building")
			nanos += 130_000_000_000
			return nil
		}),
		phase("b", "publish qits-eventstream", func(context.Context, engine.PhaseContext) error {
			return engine.Skip("already published")
		}),
	})

	containsAll(t, out.String(), "qits-bootstrap: 2 phases", "==> 1/2 build qits-platform-artifacts",
		"    [INFO] building", "  ok 1/2 build qits-platform-artifacts (2m10s)",
		"skip 2/2 publish qits-eventstream (0s) — already published", "done: 1 phases, 1 skipped")
	if result.ExitCode != 0 {
		t.Error(result.ExitCode)
	}
}

func TestPrintsWhatAWaitIsWaitingOnWithoutRepeatingItself(t *testing.T) {
	var out bytes.Buffer
	var millis int64
	ui := NewPlainUiWithClock(&out, 15_000, func() int64 { return millis })
	w := phase("w", "wait", nothing)
	ui.Started([]engine.Phase{w})
	ui.PhaseStarted(0, w)

	ui.Status("waiting for qits-ci — no run yet · 10s elapsed")
	ui.Status("waiting for qits-ci — no run yet · 20s elapsed")
	millis += 20_000
	ui.Status("waiting for qits-ci — no run yet · 30s elapsed")
	ui.Status("waiting for qits-ci — run RUNNING · 40s elapsed")

	text := out.String()
	containsAll(t, text, "  · waiting for qits-ci — no run yet · 10s elapsed")
	// The same wait, one poll later, is not news.
	containsNone(t, text, "20s elapsed")
	// The repeat interval passed, so the clock is shown again; a change in what the poll sees is
	// news whenever it happens.
	containsAll(t, text, "30s elapsed", "run RUNNING · 40s elapsed")
}

func TestAFailureIsSaidTwiceOnItsLineAndAtTheEnd(t *testing.T) {
	var out bytes.Buffer
	result := run(NewPlainUi(&out), phase("boom", "build qits-ci", func(context.Context, engine.PhaseContext) error {
		return errors.New("build of qits/ci failed")
	}))
	containsAll(t, out.String(), "FAIL 1/1 build qits-ci", "FAILED: build qits-ci", "build of qits/ci failed", "stopped after")
	if result.ExitCode != 2 {
		t.Error(result.ExitCode)
	}
}

func TestAWarningIsVisibleInTheSummary(t *testing.T) {
	var out bytes.Buffer
	run(NewPlainUi(&out), phase("d", "qits-stt: push -> ci build -> cd deploy", func(_ context.Context, pc engine.PhaseContext) error {
		pc.Warn("no terminal deployment after 3600s")
		return nil
	}))
	containsAll(t, out.String(), "warn 1/1 qits-stt", "!! no terminal deployment after 3600s", "finished with warnings")
}

// No second column in a line stream: the platform's events are marked and interleaved.
func TestAPlatformEventIsMarkedTheWayACiLineIs(t *testing.T) {
	var out bytes.Buffer
	ui := NewPlainUi(&out)
	ui.Output("[INFO] building")
	ui.Event("14:22:07 SCMRelease qits-stt 1.4.0")
	if got := out.String(); got != "    [INFO] building\n  ev| 14:22:07 SCMRelease qits-stt 1.4.0\n" {
		t.Errorf("%q", got)
	}
}

func TestIsNotALiveDisplaySoTheCallerDoesNotReprintTheReport(t *testing.T) {
	if NewPlainUi(&bytes.Buffer{}).Live() {
		t.Error("live")
	}
}

// --- ProgressRedaction ------------------------------------------------------------------------

func TestRemovesNamedAndAuthorizationCredentialValuesBeforePublication(t *testing.T) {
	value := Redact("token=top-secret password: hunter2 Bearer abc.def.ghi")
	containsAll(t, value, "token=***", "password:***", "Bearer ***")
	containsNone(t, value, "top-secret", "hunter2", "abc.def.ghi")
}

func TestStateSnapshotsNeverContainCredentialLikeOutput(t *testing.T) {
	state := NewBootState(50)
	state.Output("secret=do-not-publish Authorization: bearer-value")
	state.Event("password: another-value")
	json := state.SnapshotJSON()
	containsAll(t, json, "secret=***", "Authorization:***", "password:***")
	containsNone(t, json, "do-not-publish", "bearer-value", "another-value")
}

// --- UiFactory --------------------------------------------------------------------------------

func TestTheFactoryJournalsBesideTheTerminalWhenAskedTo(t *testing.T) {
	file := filepath.Join(t.TempDir(), "progress.json")
	var out bytes.Buffer
	got, err := Create(config.BootstrapConfig{Web: true, TailLines: 200}, &out,
		func(key string) string { return map[string]string{ProgressFileEnv: file}[key] })
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.(*CompositeUi); !ok || out.Len() != 0 {
		t.Errorf("%T %q", got, out.String())
	}
	if _, err := os.Stat(file); err != nil {
		t.Error("the journal was not published at once")
	}
}

func TestTheFactorySaysWhereTheBrowserViewIs(t *testing.T) {
	none := func(string) string { return "" }
	var out bytes.Buffer
	if _, err := Create(config.BootstrapConfig{Web: true, WebHost: "0.0.0.0", WebPort: 8480, TailLines: 200}, &out, none); err != nil {
		t.Fatal(err)
	}
	if out.String() != "browser view: http://127.0.0.1:8480\n" {
		t.Errorf("%q", out.String())
	}
	out.Reset()
	got, _ := Create(config.BootstrapConfig{Web: false}, &out, none)
	if _, ok := got.(*PlainUi); !ok || out.Len() != 0 {
		t.Errorf("%T %q", got, out.String())
	}
}
