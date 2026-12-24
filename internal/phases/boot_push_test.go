package phases

import (
	"context"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// A push that meets the platform's own postgres mid-cutover fails for seconds and then works. The
// window is bounded, every attempt is on the screen, and what it says when it finally gives up is
// the point: how many attempts, over how long, in git's own words. Java: BootPushTest.

func pushed() proc.ProcessResult {
	line := []string{"To http://dev-qits-githost:8080/git/qits-idp"}
	return proc.ProcessResult{ExitCode: 0, Captured: line, Tail: line}
}

func pushRetrying(pc *recorder, clock *fakeClock, attempt func() proc.ProcessResult) (proc.ProcessResult, error) {
	return bootPushRetrying(context.Background(), pc, "qits-idp to main", 90*time.Second, 5*time.Second,
		func(context.Context) (proc.ProcessResult, error) { return attempt(), nil }, clock.now, clock.sleep)
}

func TestBootPushAPushThatWorksIsPushedOnce(t *testing.T) {
	var pc recorder
	var clock fakeClock
	tries := 0
	result, err := pushRetrying(&pc, &clock, func() proc.ProcessResult { tries++; return pushed() })
	if err != nil || !result.OK() {
		t.Fatalf("result %+v, err %v", result, err)
	}
	if tries != 1 || clock.millis != 0 || len(pc.logs) != 0 {
		t.Fatalf("tries %d, clock %d, logs %q", tries, clock.millis, pc.logs)
	}
}

// The measured incident: the git host misanswers while postgres cuts over, then takes it.
func TestBootPushAPushThatFailsInTheFluxIsRetriedUntilItLands(t *testing.T) {
	var pc recorder
	var clock fakeClock
	tries := 0
	result, err := pushRetrying(&pc, &clock, func() proc.ProcessResult {
		tries++
		if tries < 4 {
			return failed("remote: 500 Internal Server Error", "fatal: unable to access")
		}
		return pushed()
	})
	if err != nil || !result.OK() {
		t.Fatalf("result %+v, err %v", result, err)
	}
	if tries != 4 || clock.millis != 15_000 {
		t.Fatalf("tries %d, clock %d", tries, clock.millis)
	}
	// Every failure is a line of its own, so a stalled push does not look like a slow one.
	if len(pc.logs) != 3 {
		t.Fatalf("logs %q", pc.logs)
	}
	for _, want := range []string{"push of qits-idp to main failed (exit 128)", "fatal: unable to access"} {
		if !strings.Contains(pc.logs[0], want) {
			t.Errorf("%q lacks %q", pc.logs[0], want)
		}
	}
	for _, want := range []string{"waiting for the push of qits-idp to main", "attempt 1 failed", "gives up after 1m30s"} {
		if !strings.Contains(pc.statuses[0], want) {
			t.Errorf("%q lacks %q", pc.statuses[0], want)
		}
	}
}

func TestBootPushGivingUpSaysHowManyAttemptsOverHowLongAndWhatGitSaid(t *testing.T) {
	var pc recorder
	var clock fakeClock
	tries := 0
	_, err := pushRetrying(&pc, &clock, func() proc.ProcessResult {
		tries++
		return failed("remote: repository not found", "error: failed to push some refs")
	})
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"push of qits-idp to main failed 19 times", "over 1m30s", "exit 128",
		"error: failed to push some refs"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q lacks %q", err, want)
		}
	}
	// Bounded: the window is spent, not the boot.
	if tries != 19 || clock.millis != 90_000 {
		t.Errorf("tries %d, clock %d", tries, clock.millis)
	}
}

func TestBootPushACommandThatSaidNothingStillHasAnAttemptLine(t *testing.T) {
	for _, c := range []struct {
		result proc.ProcessResult
		want   string
	}{
		{proc.ProcessResult{ExitCode: 1}, "no output"},
		{failed("fatal: the remote hung up", ""), "fatal: the remote hung up"},
	} {
		if got := bootLastWords(c.result); got != c.want {
			t.Errorf("bootLastWords(%q) = %q, want %q", c.result.Tail, got, c.want)
		}
	}
}
