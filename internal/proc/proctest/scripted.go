// Package proctest is the runner tests answer from a script. Java: proc.ScriptedRunner (test
// code there; a package of its own here so every package's tests can use it).
package proctest

import (
	"context"
	"strings"
	"sync"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// Scripted is a runner that answers from a script and keeps every argv it was given.
//
// IT IS NOT A FAKE DAEMON, AND NOTHING HERE ASKS IT TO BEHAVE LIKE ONE. What it tests is the same
// thing the launcher's docker run argv is tested for: the exact command line, and the decision
// taken on the answer. A flag dropped in either place is a bootstrap that gets further than it
// should before it breaks.
type Scripted struct {
	mu sync.Mutex
	// Argv is every command, in order.
	Argv [][]string
	// Cmds is the same commands whole, so a test can ask what would have been MASKED before it
	// printed.
	Cmds    []*proc.Cmd
	answers func(argv []string) proc.ProcessResult
}

// NewScripted answers each command with answers(argv).
func NewScripted(answers func(argv []string) proc.ProcessResult) *Scripted {
	return &Scripted{answers: answers}
}

// Run records the command and answers it; nothing is spawned and the sink hears nothing.
func (s *Scripted) Run(_ context.Context, cmd *proc.Cmd, _ func(string)) proc.ProcessResult {
	s.mu.Lock()
	s.Argv = append(s.Argv, cmd.Argv())
	s.Cmds = append(s.Cmds, cmd)
	s.mu.Unlock()
	return s.answers(cmd.Argv())
}

// OK is exit 0 with these lines.
func OK(output ...string) proc.ProcessResult {
	return proc.ProcessResult{ExitCode: 0, Captured: output, Tail: output}
}

// Failed is exit 1 with these lines.
func Failed(output ...string) proc.ProcessResult {
	return proc.ProcessResult{ExitCode: 1, Captured: output, Tail: output}
}

// Lines is the commands, one string each, for readable assertions.
func (s *Scripted) Lines() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.Argv))
	for i, argv := range s.Argv {
		out[i] = strings.Join(argv, " ")
	}
	return out
}
