package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// Every remote wait says what it is polling, what it saw, how long, and when it gives up.

type waitRecorder struct {
	statuses []string
	logs     []string
}

func (r *waitRecorder) Log(line string)      { r.logs = append(r.logs, line) }
func (r *waitRecorder) Status(status string) { r.statuses = append(r.statuses, status) }
func (r *waitRecorder) Note(string)          {}
func (r *waitRecorder) Warn(message string)  { r.logs = append(r.logs, "!! "+message) }
func (r *waitRecorder) Then(...Phase)        {}

// fakeTime is the clock and the sleep of a wait that takes no time at all.
type fakeTime struct{ now int64 }

func (f *fakeTime) clock() int64 { return f.now }
func (f *fakeTime) sleep(_ context.Context, millis int64) error {
	f.now += millis
	return nil
}

func TestReturnsAsSoonAsThePollHasAnAnswer(t *testing.T) {
	ctx := &waitRecorder{}
	clock := &fakeTime{}
	polls := 0

	value, err := AwaitWith(context.Background(), ctx, "a deployment row", 10*time.Minute, 10*time.Second,
		func(context.Context) (Poll[string], error) {
			polls++
			if polls < 3 {
				return PollPending[string]("ci run RUNNING, deployment no row yet"), nil
			}
			return PollDone("ACTIVE", "ACTIVE"), nil
		}, clock.clock, clock.sleep)

	if err != nil || value != "ACTIVE" || polls != 3 || len(ctx.statuses) != 3 {
		t.Fatalf("%q %v polls=%d statuses=%v", value, err, polls, ctx.statuses)
	}
	for _, part := range []string{"waiting for a deployment row", "ci run RUNNING, deployment no row yet", "gives up after 10m00s"} {
		if !strings.Contains(ctx.statuses[0], part) {
			t.Errorf("%q lacks %q", ctx.statuses[0], part)
		}
	}
	// The last thing a finished wait does is take its status off the screen.
	if ctx.statuses[2] != "" {
		t.Errorf("last status %q", ctx.statuses[2])
	}
}

func TestTheStatusCarriesTheElapsedTime(t *testing.T) {
	ctx := &waitRecorder{}
	clock := &fakeTime{}
	polls := 0

	_, err := AwaitWith(context.Background(), ctx, "qits-ci", 10*time.Minute, 30*time.Second,
		func(context.Context) (Poll[string], error) {
			polls++
			if polls < 4 {
				return PollPending[string]("no answer"), nil
			}
			return PollDone("ready", "ready"), nil
		}, clock.clock, clock.sleep)

	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"0s elapsed", "30s elapsed", "1m00s elapsed"} {
		if !strings.Contains(ctx.statuses[i], want) {
			t.Errorf("status %d %q lacks %q", i, ctx.statuses[i], want)
		}
	}
}

func TestGivingUpSaysWhatItLastSaw(t *testing.T) {
	clock := &fakeTime{}
	_, err := AwaitWith(context.Background(), &waitRecorder{}, "a deployment row for qits-stt", time.Minute, 10*time.Second,
		func(context.Context) (Poll[string], error) {
			return PollPending[string]("ci run RUNNING, deployment no row yet"), nil
		}, clock.clock, clock.sleep)

	var timeout *TimeoutError
	if !errors.As(err, &timeout) {
		t.Fatalf("not a timeout: %v", err)
	}
	for _, part := range []string{"gave up waiting for a deployment row for qits-stt", "after 1m00s",
		"last seen: ci run RUNNING, deployment no row yet"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("%q lacks %q", err.Error(), part)
		}
	}
}

func TestNeverSleepsPastItsDeadline(t *testing.T) {
	clock := &fakeTime{}
	polls := 0
	_, err := AwaitWith(context.Background(), &waitRecorder{}, "something", 25*time.Second, 10*time.Second,
		func(context.Context) (Poll[string], error) {
			polls++
			return PollPending[string]("nothing"), nil
		}, clock.clock, clock.sleep)

	var timeout *TimeoutError
	if !errors.As(err, &timeout) {
		t.Fatalf("the wait should have timed out: %v", err)
	}
	if clock.now != 25_000 || polls != 4 {
		t.Errorf("clock %d, polls %d", clock.now, polls)
	}
}

// The Go waiter's own claims: a cancelled run ends the wait with the cancellation, and a probe's
// error ends it with that error.
func TestACancelledRunEndsTheWait(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Await(ctx, &waitRecorder{}, "something", time.Minute, time.Second,
		func(context.Context) (Poll[int], error) { return PollPending[int]("nothing"), nil })
	if !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
	refused := errors.New("401")
	_, err = Await(context.Background(), &waitRecorder{}, "something", time.Minute, time.Second,
		func(context.Context) (Poll[int], error) { return Poll[int]{}, refused })
	if !errors.Is(err, refused) {
		t.Errorf("%v", err)
	}
}
