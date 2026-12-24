package proc

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	"qits.wohlben.eu/qits-integrations-golib/docker"
)

// Runner runs one command, streaming its output to sink. It is the seam a test fakes
// (proctest.Scripted); ProcessRunner is the real one.
type Runner interface {
	Run(ctx context.Context, cmd *Cmd, sink func(string)) ProcessResult
}

// tailLines is how much of a command's end is kept for its error message.
const tailLines = 300

// ProcessRunner shells out, with the output merged and streamed line by line rather than
// collected and dumped at the end. That streaming is the point of this program: a cold native
// build is fifty silent minutes unless someone is reading it out loud.
//
// Memory is bounded whatever the command prints: the first CaptureLimit lines are kept for
// parsing, the last few hundred for the error message, and every line goes to the log and the
// consumer as it arrives.
type ProcessRunner struct {
	log *RunLog
}

// NewProcessRunner writes every command and line to log; nil logs nothing.
func NewProcessRunner(log *RunLog) *ProcessRunner { return &ProcessRunner{log: log} }

// Run runs cmd. The first line the log and the sink get is the command itself, masked, behind
// "$ ", so the run is readable. A cancelled ctx is the Java interrupt: the child is killed and
// reaped and the answer is exit -1, not timed out.
func (r *ProcessRunner) Run(ctx context.Context, cmd *Cmd, sink func(string)) ProcessResult {
	if r.log != nil {
		r.log.Line("$ " + cmd.Display())
	}
	if sink != nil {
		sink("$ " + cmd.Display())
	}

	var mu sync.Mutex
	var captured []string
	truncated := false
	done := false
	tail := NewTailBuffer(tailLines)

	// Spawning, the reader goroutine, stdin, the deadline and the kill-and-reap on cancel are the
	// library's (qits-2212): the one process host the platform's docker callers share, so a fix
	// there (qits-894's reap) lands here too. Masking, cleaning, capture and the tail stay here,
	// because only this side knows which values are secrets.
	result := docker.Stream(ctx, cmd.Dir(), cmd.Argv(), cmd.Env(), cmd.Stdin(), cmd.Timeout(), func(raw string) {
		line := cmd.MaskText(Clean(raw))
		mu.Lock()
		defer mu.Unlock()
		// A cancelled call returns before its reader has drained; what arrives after the answer
		// belongs to nobody.
		if done {
			return
		}
		if len(captured) < cmd.CaptureLimit() {
			captured = append(captured, line)
		} else {
			truncated = true
		}
		r.emit(sink, tail, line)
	})

	mu.Lock()
	defer mu.Unlock()
	done = true
	snapshot := append([]string{}, captured...)
	if result.TimedOut {
		r.emit(sink, tail, "!! killed after "+javaDuration(cmd.Timeout()))
		return ProcessResult{ExitCode: -1, Captured: snapshot, Tail: tail.All(), TimedOut: true, Truncated: truncated}
	}
	// Exit 127 on a start failure: the library has already delivered "cannot start <argv0>:
	// <reason>" as a line, so it sits in the capture and the tail like any other.
	return ProcessResult{ExitCode: result.ExitCode, Captured: snapshot, Tail: tail.All(), Truncated: truncated}
}

func (r *ProcessRunner) emit(sink func(string), tail *TailBuffer, line string) {
	tail.Add(line)
	if r.log != nil {
		r.log.Line(line)
	}
	if sink != nil {
		sink(line)
	}
}

// javaDuration is java.time.Duration.toString — PT6H, PT0.3S, PT1H30M — which is how the Java
// runner spelled the deadline in "!! killed after ...".
func javaDuration(d time.Duration) string {
	if d == 0 {
		return "PT0S"
	}
	var b strings.Builder
	b.WriteString("PT")
	if d < 0 {
		b.WriteString("-")
		d = -d
	}
	if h := d / time.Hour; h > 0 {
		b.WriteString(strconv.FormatInt(int64(h), 10) + "H")
		d -= h * time.Hour
	}
	if m := d / time.Minute; m > 0 {
		b.WriteString(strconv.FormatInt(int64(m), 10) + "M")
		d -= m * time.Minute
	}
	if d > 0 {
		seconds := strconv.FormatInt(int64(d/time.Second), 10)
		if frac := d % time.Second; frac > 0 {
			seconds += "." + strings.TrimRight(strconv.FormatInt(int64(frac)+int64(time.Second), 10)[1:], "0")
		}
		b.WriteString(seconds + "S")
	}
	return b.String()
}
