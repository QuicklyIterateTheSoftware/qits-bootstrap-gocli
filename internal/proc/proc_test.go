package proc

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// --- Ansi -------------------------------------------------------------------------------------

func TestAnsi(t *testing.T) {
	const esc = "\x1b"
	for _, tc := range []struct{ name, raw, want string }{
		{"strips colours", esc + "[1;31mFATAL" + esc + "[0m: no daemon", "FATAL: no daemon"},
		{"keeps only what a line was redrawn as", "Downloading 40%\rDownloading 100%", "Downloading 100%"},
		{"strips cursor moves", esc + "[2K" + esc + "[1Abuilding", "building"},
		{"leaves ordinary output alone", "[INFO] Building qits-cd 2026.802.191319", "[INFO] Building qits-cd 2026.802.191319"},
		// Not in the Java test: the OSC title, the tab and a stray control character.
		{"strips a window title", esc + "]0;title\x07done", "done"},
		{"a tab is a space", "a\tb", "a b"},
		{"drops control characters", "a\x00b\x7f", "ab"},
	} {
		if got := Clean(tc.raw); got != tc.want {
			t.Errorf("%s: Clean(%q) = %q, want %q", tc.name, tc.raw, got, tc.want)
		}
	}
}

// --- TailBuffer -------------------------------------------------------------------------------

func TestKeepsOnlyTheLastLines(t *testing.T) {
	tail := NewTailBuffer(3)
	for i := 1; i <= 10; i++ {
		tail.Add("line" + strconv.Itoa(i))
	}
	if got := tail.All(); !reflect.DeepEqual(got, []string{"line8", "line9", "line10"}) {
		t.Error(got)
	}
	if tail.Size() != 3 || tail.Dropped() != 7 {
		t.Error(tail.Size(), tail.Dropped())
	}
}

func TestLastAsksForNoMoreThanItHas(t *testing.T) {
	tail := NewTailBuffer(100)
	tail.Add("only")
	for _, n := range []int{20, 1} {
		if got := tail.Last(n); !reflect.DeepEqual(got, []string{"only"}) {
			t.Error(n, got)
		}
	}
}

func TestTakesTheEndWhenAskedForFewerThanItHolds(t *testing.T) {
	tail := NewTailBuffer(100)
	for i := 0; i < 10; i++ {
		tail.Add("l" + strconv.Itoa(i))
	}
	if got := tail.Last(3); !reflect.DeepEqual(got, []string{"l7", "l8", "l9"}) {
		t.Error(got)
	}
}

func TestRefusesAnEmptyTail(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("a tail of zero lines was made")
		}
	}()
	NewTailBuffer(0)
}

// --- ProcessRunner ----------------------------------------------------------------------------

func runner(t *testing.T) (*ProcessRunner, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "run.log")
	log, err := OpenRunLog(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	return NewProcessRunner(log), path
}

type seen struct {
	mu    sync.Mutex
	lines []string
}

func (s *seen) add(line string) { s.mu.Lock(); s.lines = append(s.lines, line); s.mu.Unlock() }

func contains(lines []string, want string) bool {
	for _, line := range lines {
		if line == want {
			return true
		}
	}
	return false
}

func TestStreamsEveryLineAsItArrivesAndMergesStderr(t *testing.T) {
	r, _ := runner(t)
	s := &seen{}
	result := r.Run(context.Background(), NewCmd("sh", "-c", "echo one; echo two >&2; echo three"), s.add)

	if !result.OK() {
		t.Fatalf("exit %d", result.ExitCode)
	}
	// The first line the display gets is the command itself, so the run is readable.
	if !strings.HasPrefix(s.lines[0], "$ sh -c") {
		t.Error(s.lines[0])
	}
	for _, want := range []string{"one", "two", "three"} {
		if !contains(s.lines, want) {
			t.Errorf("%v lacks %s", s.lines, want)
		}
	}
	if !reflect.DeepEqual(result.Captured, []string{"one", "two", "three"}) {
		t.Error(result.Captured)
	}
}

func TestReportsTheExitCode(t *testing.T) {
	r, _ := runner(t)
	result := r.Run(context.Background(), NewCmd("sh", "-c", "echo nope >&2; exit 3"), nil)
	if result.OK() || result.ExitCode != 3 || !strings.Contains(result.TailText(5), "nope") {
		t.Errorf("%+v", result)
	}
}

func TestWritesStdinWithoutDeadlockingOnLargeInput(t *testing.T) {
	r, _ := runner(t)
	dockerfile := strings.Repeat("FROM quay.io/example\n", 20_000)
	result := r.Run(context.Background(), NewCmd("sh", "-c", "wc -l").WithStdin(dockerfile), nil)
	if !result.OK() || !strings.Contains(result.Trimmed(), "20000") {
		t.Errorf("%+v", result)
	}
}

func TestBoundsWhatItKeepsWhateverTheCommandPrints(t *testing.T) {
	r, _ := runner(t)
	result := r.Run(context.Background(),
		NewCmd("sh", "-c", "i=0; while [ $i -lt 5000 ]; do echo line$i; i=$((i+1)); done").WithCaptureLimit(10), nil)
	if len(result.Captured) != 10 || !result.Truncated {
		t.Errorf("captured %d, truncated %v", len(result.Captured), result.Truncated)
	}
	// The tail is the end of the output, which is what an error message needs.
	if result.Tail[len(result.Tail)-1] != "line4999" || len(result.Tail) > 300 {
		t.Errorf("tail ends %q, holds %d", result.Tail[len(result.Tail)-1], len(result.Tail))
	}
}

func TestKillsACommandThatOutlivesItsTimeout(t *testing.T) {
	r, _ := runner(t)
	s := &seen{}
	result := r.Run(context.Background(), NewCmd("sh", "-c", "sleep 30").WithTimeout(300*time.Millisecond), s.add)
	if !result.TimedOut || result.OK() {
		t.Errorf("%+v", result)
	}
	if !contains(s.lines, "!! killed after PT0.3S") {
		t.Errorf("%v", s.lines)
	}
}

// A cancelled ctx is the Java interrupt: the call returns promptly, answers exit -1 without
// claiming a timeout, and the child is reaped rather than merely signalled (qits-2212: the
// library's qits-894 kill-and-reap). `exec` so the pid the shell prints is the sleeping child.
func TestAnInterruptKillsAndReapsTheChild(t *testing.T) {
	r, _ := runner(t)
	ctx, cancel := context.WithCancel(context.Background())
	pid := make(chan int, 1)
	answer := make(chan ProcessResult, 1)
	go func() {
		answer <- r.Run(ctx, NewCmd("sh", "-c", "echo pid=$$; exec sleep 30").WithTimeout(time.Minute), func(line string) {
			if rest, ok := strings.CutPrefix(line, "pid="); ok {
				n, _ := strconv.Atoi(rest)
				pid <- n
			}
		})
	}()
	var child int
	select {
	case child = <-pid:
	case <-time.After(10 * time.Second):
		t.Fatal("the child never said its pid")
	}

	started := time.Now()
	cancel()
	var result ProcessResult
	select {
	case result = <-answer:
	case <-time.After(10 * time.Second):
		t.Fatal("the call did not return promptly")
	}
	if time.Since(started) > 10*time.Second || result.ExitCode != -1 || result.TimedOut {
		t.Errorf("%+v after %v", result, time.Since(started))
	}
	// Reaped, not merely signalled: by the time Run returns the child is gone.
	if err := syscall.Kill(child, 0); err == nil {
		t.Errorf("child %d is still alive", child)
	}
}

func TestAnswersRatherThanThrowsWhenTheCommandDoesNotExist(t *testing.T) {
	r, _ := runner(t)
	result := r.Run(context.Background(), NewCmd("qits-no-such-binary"), nil)
	if result.ExitCode != 127 || !strings.Contains(result.Out(), "cannot start qits-no-such-binary") {
		t.Errorf("%+v", result)
	}
}

func TestHidesMaskedSecretsFromTheDisplayAndTheLog(t *testing.T) {
	r, path := runner(t)
	s := &seen{}
	r.Run(context.Background(), NewCmd("sh", "-c", "echo token=s3cret").Mask("s3cret"), s.add)
	if !contains(s.lines, "token=***") {
		t.Error(s.lines)
	}
	log, _ := os.ReadFile(path)
	if strings.Contains(string(log), "s3cret") {
		t.Error("the secret is in the log")
	}
}

// --- RunLog and the rest ----------------------------------------------------------------------

func TestTheLogReadsAsThePhasesAndDropsLinesAfterClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "deep", "run.log")
	log, err := OpenRunLog(path)
	if err != nil {
		t.Fatal(err)
	}
	log.now = func() time.Time { return time.Date(2026, 12, 24, 9, 8, 7, 6_000_000, time.Local) }
	log.Section("bootstrap")
	log.Line("$ docker version")
	_ = log.Close()
	log.Line("after the close")
	data, _ := os.ReadFile(path)
	if got, want := string(data), "\n=== 09:08:07.006 bootstrap ===\n09:08:07.006 $ docker version\n"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestDisplayAndTheJavaDuration(t *testing.T) {
	if got := NewCmd("git", "push", "https://x:tok@host").Mask("tok").Mask("  ").Display(); got != "git push https://x:***@host" {
		t.Error(got)
	}
	for d, want := range map[time.Duration]string{
		6 * time.Hour: "PT6H", 300 * time.Millisecond: "PT0.3S", 90 * time.Minute: "PT1H30M",
		0: "PT0S", 61*time.Second + 500*time.Millisecond: "PT1M1.5S",
	} {
		if got := javaDuration(d); got != want {
			t.Errorf("javaDuration(%v) = %s, want %s", d, got, want)
		}
	}
	if got := (ProcessResult{Tail: []string{"a", "b", "c"}}).TailText(2); got != "b\nc" {
		t.Error(got)
	}
}
