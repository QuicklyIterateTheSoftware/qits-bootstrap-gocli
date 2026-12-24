package phases

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// recorder is a phase context that keeps every log line and status, every warning with a "!! "
// prefix, and every follow-up phase. Java: Recorder (and BootPushTest.Recorder).
type recorder struct {
	logs      []string
	statuses  []string
	notes     []string
	followUps []engine.Phase
}

func (r *recorder) Log(line string)             { r.logs = append(r.logs, line) }
func (r *recorder) Status(status string)        { r.statuses = append(r.statuses, status) }
func (r *recorder) Note(note string)            { r.notes = append(r.notes, note) }
func (r *recorder) Warn(message string)         { r.logs = append(r.logs, "!! "+message) }
func (r *recorder) Then(phases ...engine.Phase) { r.followUps = append(r.followUps, phases...) }

// silentUi is a display that is fed and says nothing: the display is not what these tests are
// about.
type silentUi struct{ engine.UiDefaults }

func (silentUi) Started([]engine.Phase)            {}
func (silentUi) PhaseStarted(int, engine.Phase)    {}
func (silentUi) Output(string)                     {}
func (silentUi) Status(string)                     {}
func (silentUi) PhaseFinished(engine.PhaseOutcome) {}
func (silentUi) Finished(engine.RunResult)         {}
func (silentUi) Message(string)                    {}
func (silentUi) Event(string)                      {}
func (silentUi) Close()                            {}

// testConfig is TestConfig.from: these environment names, with every default.
func testConfig(t *testing.T, env map[string]string) config.BootstrapConfig {
	t.Helper()
	cfg, err := config.FromEnv(env)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	return cfg
}

// testRunLog is a run log in the test's own directory, closed when it ends.
func testRunLog(t *testing.T) *proc.RunLog {
	t.Helper()
	log, err := proc.OpenRunLog(filepath.Join(t.TempDir(), "run.log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	return log
}

// testBoot is `new Boot(TestConfig.from(env), log, runner, http)`: a nil runner answers every
// command OK with no output, a nil http is the real one.
func testBoot(t *testing.T, env map[string]string, runner proc.Runner, http api.Requester) *Boot {
	t.Helper()
	if runner == nil {
		runner = proctest.NewScripted(func([]string) proc.ProcessResult { return proctest.OK() })
	}
	if http == nil {
		http = api.NewHTTP()
	}
	b := newBootWith(testConfig(t, env), testRunLog(t), runner, http)
	b.connectPostgres = testPostgres{}.connect
	return b
}

// testPostgres is the platform's postgres as askPostgres sees it: databases by name. One it does
// not hold does not exist, so the zero value is a cold machine's.
type testPostgres map[string]*testDatabase

// testDatabase answers every query with its rows, or fails it. refused fails the connection.
type testDatabase struct {
	rows    [][]string
	err     error
	refused error
	queries []string
	args    []any
}

func (p testPostgres) connect(_ context.Context, jdbcURL, _, _ string) (bootPostgres, error) {
	name := jdbcURL[strings.LastIndex(jdbcURL, "/")+1:]
	database, ok := p[name]
	if !ok {
		return nil, testPgError("3D000", `database "`+name+`" does not exist`)
	}
	if database.refused != nil {
		return nil, database.refused
	}
	return database, nil
}

func (d *testDatabase) PgExec(context.Context, string) error { return errors.New("only read here") }
func (d *testDatabase) Close(context.Context) error          { return nil }
func (d *testDatabase) PgQuery(_ context.Context, sql string, args ...any) ([][]string, error) {
	d.queries, d.args = append(d.queries, sql), args
	return d.rows, d.err
}

func testPgError(state, message string) error {
	return &platform.PgError{Message: message + " (SQLSTATE " + state + ")", SQLState: state}
}

// failed is a command that exited 128 saying output.
func failed(output ...string) proc.ProcessResult {
	return proc.ProcessResult{ExitCode: 128, Captured: output, Tail: output}
}

// fakeClock is the clock and the sleep of a wait that spends its window in no time at all.
type fakeClock struct{ millis int64 }

func (c *fakeClock) now() int64 { return c.millis }

func (c *fakeClock) sleep(_ context.Context, millis int64) error {
	c.millis += millis
	return nil
}
