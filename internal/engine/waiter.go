package engine

import (
	"context"
	"time"
)

// Every wait on something remote goes through Await, and every wait therefore says the same four
// things: what is being polled, what the last poll saw, how long this has been going on, and when
// it gives up. Visible waiting is the whole point of this program.

// Poll is the answer of one poll: a value once there is one, and always a word about what was
// seen.
type Poll[T any] struct {
	Value    T
	Ready    bool
	Observed string
}

// PollDone is a poll that has its answer.
func PollDone[T any](value T, observed string) Poll[T] {
	return Poll[T]{Value: value, Ready: true, Observed: observed}
}

// PollPending is a poll that has none yet, and what it saw instead.
func PollPending[T any](observed string) Poll[T] { return Poll[T]{Observed: observed} }

// Probe is one poll. An error ends the wait with that error, as a Java probe's exception did.
type Probe[T any] func(ctx context.Context) (Poll[T], error)

// TimeoutError is a wait that gave up, saying what it last saw. Java: TimeoutException.
type TimeoutError struct{ Message string }

func (e *TimeoutError) Error() string { return e.Message }

// Clock is the wall clock in milliseconds; Sleeper sleeps or answers ctx's error. Both are
// arguments of AwaitWith so a test can run a wait in no time at all.
type (
	Clock   func() int64
	Sleeper func(ctx context.Context, millis int64) error
)

// Await polls until the probe has an answer, the timeout passes or ctx is cancelled.
func Await[T any](ctx context.Context, pc PhaseContext, what string, timeout, interval time.Duration, probe Probe[T]) (T, error) {
	return AwaitWith(ctx, pc, what, timeout, interval, probe,
		func() int64 { return time.Now().UnixMilli() }, sleep)
}

func sleep(ctx context.Context, millis int64) error {
	timer := time.NewTimer(time.Duration(millis) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// AwaitWith is Await on a clock and a sleep of the caller's.
func AwaitWith[T any](ctx context.Context, pc PhaseContext, what string, timeout, interval time.Duration,
	probe Probe[T], clock Clock, sleeper Sleeper) (T, error) {
	var zero T
	start := clock()
	deadline := start + timeout.Milliseconds()
	for {
		poll, err := probe(ctx)
		if err != nil {
			return zero, err
		}
		if poll.Ready {
			pc.Status("")
			return poll.Value, nil
		}
		lastObserved := poll.Observed
		now := clock()
		elapsed := time.Duration(now-start) * time.Millisecond
		if now >= deadline {
			return zero, &TimeoutError{Message: "gave up waiting for " + what + " after " +
				FormatDuration(timeout) + " — last seen: " + lastObserved}
		}
		pc.Status(waitStatus(what, lastObserved, elapsed, timeout, deadline))
		if err := sleeper(ctx, min(interval.Milliseconds(), max(1, deadline-now))); err != nil {
			return zero, err
		}
	}
}

// waitStatus is the line a wait shows. The clock time it gives up at is read off the wall clock,
// whatever clock the wait itself runs on, as the Java one was.
func waitStatus(what, observed string, elapsed, timeout time.Duration, deadlineMillis int64) string {
	until := time.Now().Add(time.Duration(deadlineMillis-time.Now().UnixMilli()) * time.Millisecond).Format("15:04:05")
	return "waiting for " + what + " — " + observed +
		" · " + FormatDuration(elapsed) + " elapsed, gives up after " +
		FormatDuration(timeout) + " (at " + until + ")"
}
