package host

import (
	"context"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// Docker is what the launcher asks of the host's daemon: the slice of the Java platform.Docker
// the host half calls. An interface because it is the seam a test fakes; the running program
// answers it with *platform.Docker (NewLauncher).
type Docker interface {
	DaemonReachable(ctx context.Context) bool
	// SwarmState is active, inactive, pending, locked, error — or unknown when the daemon did
	// not answer.
	SwarmState(ctx context.Context) string
	// RootDir is where the daemon keeps its data, or "" when it did not say.
	RootDir(ctx context.Context) string
	// ImageExists is whether an image reference is already on this daemon.
	ImageExists(ctx context.Context, reference string) bool
	// VolumeExists is whether a volume of that name exists.
	VolumeExists(ctx context.Context, name string) bool
	// BuildOnHostDaemon is docker build on the host daemon's own builder; buildArgs are NAME=value
	// pairs passed as --build-arg.
	BuildOnHostDaemon(ctx context.Context, tag, dockerfile, buildContext string, buildArgs []string,
		out func(string)) proc.ProcessResult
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
