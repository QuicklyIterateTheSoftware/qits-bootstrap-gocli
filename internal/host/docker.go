package host

import (
	"context"
	"strconv"
	"strings"
	"syscall"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-integrations-golib/docker"
)

// Docker is what the launcher asks of the host's daemon: the slice of the Java platform.Docker
// the host half calls. An interface because it is the seam a test fakes; the platform port owns
// the whole class (TODO(qits-4295): use the platform package's Docker once it is ported).
type Docker interface {
	DaemonReachable(ctx context.Context) bool
	// SwarmState is active, inactive, pending, locked, error — or unknown when the daemon did
	// not answer.
	SwarmState(ctx context.Context) string
	// RootDir is where the daemon keeps its data, or "" when it did not say.
	RootDir(ctx context.Context) string
	// ImageExists is whether an image reference is already on this daemon.
	ImageExists(ctx context.Context, reference string) bool
	BuildOnHostDaemon(ctx context.Context, tag, dockerfile, buildContext string, out func(string)) proc.ProcessResult
	// SocketGroupID is the docker socket's group.
	SocketGroupID(ctx context.Context) string
	// AllNames is every container's name, stopped ones too; a failed listing lists nothing.
	AllNames(ctx context.Context) []string
	// RemoveContainer is rm -f <name>.
	RemoveContainer(ctx context.Context, name string, out func(string)) proc.ProcessResult
	Run(ctx context.Context, cmd *proc.Cmd, out func(string)) proc.ProcessResult
}

// BuildTimeout is a seed build's deadline, the payload image's included.
const BuildTimeout = 4 * time.Hour

var argv = docker.Argv{Binary: "docker"}

// RunnerDocker is Docker over a proc.Runner and the golib's argv builders.
type RunnerDocker struct {
	Runner proc.Runner
	// Socket is the docker socket whose group SocketGroupID reads.
	Socket string
}

// NewRunnerDocker asks the daemon through runner.
func NewRunnerDocker(runner proc.Runner) *RunnerDocker {
	return &RunnerDocker{Runner: runner, Socket: Socket}
}

func (d *RunnerDocker) run(ctx context.Context, words []string, err error, out func(string)) proc.ProcessResult {
	if err != nil {
		// A builder's belt refused the value. Answered as a failed command, which is how every
		// caller here already reads a daemon that said no; the Java builders threw instead.
		if out != nil {
			out("!! " + err.Error())
		}
		return proc.ProcessResult{ExitCode: 2, Captured: []string{err.Error()}, Tail: []string{err.Error()}}
	}
	return d.Runner.Run(ctx, proc.CmdOf(words), out)
}

func (d *RunnerDocker) DaemonReachable(ctx context.Context) bool {
	return d.run(ctx, argv.Version(""), nil, nil).OK()
}

// SwarmState is the state half of one `docker info` — the host half's one report line.
func (d *RunnerDocker) SwarmState(ctx context.Context) string {
	info := d.run(ctx, argv.Info("{{.Swarm.LocalNodeState}} {{.Swarm.ControlAvailable}}"), nil, nil)
	var answer []string
	if info.OK() {
		answer = strings.Fields(info.Trimmed())
	}
	if len(answer) > 0 && strings.TrimSpace(answer[0]) != "" {
		return answer[0]
	}
	return "unknown"
}

func (d *RunnerDocker) RootDir(ctx context.Context) string {
	info := d.run(ctx, argv.Info("{{.DockerRootDir}}"), nil, nil)
	if info.OK() {
		return info.Trimmed()
	}
	return ""
}

func (d *RunnerDocker) ImageExists(ctx context.Context, reference string) bool {
	words, err := argv.ImageInspect(reference, "{{.Id}}")
	return d.run(ctx, words, err, nil).OK()
}

func (d *RunnerDocker) BuildOnHostDaemon(ctx context.Context, tag, dockerfile, buildContext string, out func(string)) proc.ProcessResult {
	words, err := argv.Build(dockerfile, tag, buildContext)
	if err != nil {
		return d.run(ctx, nil, err, out)
	}
	return d.Runner.Run(ctx, proc.CmdOf(words).WithTimeout(BuildTimeout), out)
}

// SocketGroupID: the seed services that hold the socket — the deployer and qits-system — join it
// rather than running as root.
func (d *RunnerDocker) SocketGroupID(ctx context.Context) string {
	var stat syscall.Stat_t
	if err := syscall.Stat(d.Socket, &stat); err == nil {
		return strconv.FormatUint(uint64(stat.Gid), 10)
	}
	// Fall through to stat, then to 0 — a group that does not exist is better than a crash.
	answer := d.run(ctx, []string{"stat", "-c", "%g", d.Socket}, nil, nil)
	if answer.OK() && answer.Trimmed() != "" {
		return answer.Trimmed()
	}
	return "0"
}

func (d *RunnerDocker) AllNames(ctx context.Context) []string {
	return lines(d.run(ctx, argv.Ps(true, false, "{{.Names}}"), nil, nil))
}

func (d *RunnerDocker) RemoveContainer(ctx context.Context, name string, out func(string)) proc.ProcessResult {
	words, err := argv.Rm(name)
	return d.run(ctx, words, err, out)
}

func (d *RunnerDocker) Run(ctx context.Context, cmd *proc.Cmd, out func(string)) proc.ProcessResult {
	return d.Runner.Run(ctx, cmd, out)
}

func lines(result proc.ProcessResult) []string {
	// A COMMAND THAT FAILED LISTED NOTHING. Docker writes its refusal on the same stream the runner
	// captures, so without this a `service ls` on a daemon in no swarm answers one "name" reading
	// "This node is not a swarm manager" — and a sweep would try to remove it.
	if !result.OK() {
		return nil
	}
	var out []string
	for _, line := range result.Captured {
		if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, "$ ") {
			out = append(out, strings.TrimSpace(line))
		}
	}
	return out
}
