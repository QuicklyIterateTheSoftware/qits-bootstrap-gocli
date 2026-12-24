// Package proc is ProcessRunner and friends: one command to shell out to (Cmd), streaming with
// the `$ ` echo, masking and bounded memory (ProcessRunner), the bounded tail (TailBuffer), the
// full log (RunLog), and the ANSI cleaning (Ansi). Spawning itself is the golib docker package's
// Stream, the one process host the platform's docker callers share.
//
// Java: eu.wohlben.qits.cli.bootstrap.proc.
package proc

import (
	"strings"
	"time"
)

// DefaultTimeout is a command's deadline unless it says otherwise.
const DefaultTimeout = 6 * time.Hour

// DefaultCaptureLimit is how many lines of a command's output are kept for parsing unless it says
// otherwise.
const DefaultCaptureLimit = 2000

// Cmd is one command to shell out to. Built with NewCmd and the chainable setters; the zero value
// is not a command.
type Cmd struct {
	argv         []string
	dir          string
	env          map[string]string
	stdin        *string
	timeout      time.Duration
	captureLimit int
	// masked is arguments not to print — a secret on a command line is still a secret in the
	// log.
	masked []string
}

// NewCmd is the command argv, with the default deadline and capture limit. Java: Cmd.of.
func NewCmd(argv ...string) *Cmd {
	return &Cmd{argv: append([]string(nil), argv...), env: map[string]string{},
		timeout: DefaultTimeout, captureLimit: DefaultCaptureLimit}
}

// CmdOf is NewCmd over an argv a builder rendered.
func CmdOf(argv []string) *Cmd { return NewCmd(argv...) }

// In runs the command in this directory.
func (c *Cmd) In(dir string) *Cmd { c.dir = dir; return c }

// WithEnv adds one variable to this process's environment for the command.
func (c *Cmd) WithEnv(key, value string) *Cmd { c.env[key] = value; return c }

// WithStdin hands the command this text on its standard input.
func (c *Cmd) WithStdin(text string) *Cmd { c.stdin = &text; return c }

// WithTimeout is the command's deadline.
func (c *Cmd) WithTimeout(timeout time.Duration) *Cmd { c.timeout = timeout; return c }

// WithCaptureLimit is how many lines are kept for parsing.
func (c *Cmd) WithCaptureLimit(lines int) *Cmd { c.captureLimit = lines; return c }

// Mask hides this value wherever the command or its output is shown. A blank one is ignored.
func (c *Cmd) Mask(secret string) *Cmd {
	if strings.TrimSpace(secret) != "" {
		c.masked = append(c.masked, secret)
	}
	return c
}

// Argv is the command. Java: Cmd.command.
func (c *Cmd) Argv() []string { return c.argv }

// Dir is where it runs; "" is this process's own working directory.
func (c *Cmd) Dir() string { return c.dir }

// Env is what it adds to the environment.
func (c *Cmd) Env() map[string]string { return c.env }

// Stdin is its standard input, or nil for none.
func (c *Cmd) Stdin() *string { return c.stdin }

// Timeout is its deadline.
func (c *Cmd) Timeout() time.Duration { return c.timeout }

// CaptureLimit is how many lines of it are kept for parsing.
func (c *Cmd) CaptureLimit() int { return c.captureLimit }

// Display is the command as it may be shown: every masked secret replaced.
func (c *Cmd) Display() string { return c.MaskText(strings.Join(c.argv, " ")) }

// MaskText hides the secrets of this command in any text.
func (c *Cmd) MaskText(text string) string {
	for _, secret := range c.masked {
		text = strings.ReplaceAll(text, secret, "***")
	}
	return text
}

// ProcessResult is what a command did.
type ProcessResult struct {
	// ExitCode: 127 is this program's "could not start it"; -1 means it was killed on timeout
	// or cancelled.
	ExitCode int
	// Captured is the first CaptureLimit lines, for parsing.
	Captured []string
	// Tail is the last lines, for saying what went wrong.
	Tail []string
	// TimedOut is whether the timeout killed it.
	TimedOut bool
	// Truncated is whether output ran past the capture limit.
	Truncated bool
}

// OK is exit 0.
func (r ProcessResult) OK() bool { return r.ExitCode == 0 }

// Out is the captured output as one string.
func (r ProcessResult) Out() string { return strings.Join(r.Captured, "\n") }

// Trimmed is the captured output with no surrounding whitespace — the shape a `git rev-parse`
// wants.
func (r ProcessResult) Trimmed() string { return strings.TrimSpace(r.Out()) }

// TailText is the last lines of the tail, joined.
func (r ProcessResult) TailText(lines int) string {
	from := max(0, len(r.Tail)-lines)
	return strings.Join(r.Tail[from:], "\n")
}
