package platform

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-integrations-golib/docker"
)

// Docker is the docker CLI, driving the HOST's daemon through the socket mounted into this
// container.
//
// Nearly every path this type puts on a command line is read by the CLIENT — `docker cp` reads
// the source here, and `docker compose -f` parses the file here. So the run's own working
// directory is the only place those paths have to be right, and the script's /out mount and
// gitdir contortions stay retired even though the socket came back.
//
// THE IMAGE BUILDS ARE THE EXCEPTION, AND buildScratch IS WHERE THAT IS PAID FOR. They no longer
// go to the daemon at all: they go to a buildkitd container through a buildctl container, and
// the -v paths of that second container are resolved by the DAEMON. Those are the paths that have
// to mean the same thing on both sides. The others the daemon resolves are the ones this program
// hands it deliberately: named volumes, and /var/run/docker.sock for the services that need it.
//
// EVERY ARGV HERE IS qits-containers-driver's (qits-2212), in Go the golib docker package's: this
// type names WHAT to run and the library's builders (docker.Argv) spell it and belt every name,
// path and reference on it, so a value read back from docker's own output can never smuggle a
// flag in. The process itself runs through proc.Runner, which is the library's Stream plus this
// program's masking and log. Nothing outside this type spells a docker verb; a phase that needs
// one the type does not offer builds it with the library and hands it to Run.
//
// A value a builder's belt refuses is answered as a failed command (exit 2, the refusal as its
// one line, and "!! <refusal>" said to out), which is how every caller already reads a daemon
// that said no; the Java builders threw instead. Where a method returns an error, the refusal is
// that error.
//
// Java: platform.Docker. It satisfies host.Docker.
type Docker struct {
	runner proc.Runner

	mu             sync.Mutex
	buildkitdReady bool

	// buildScratch is where the scratch directories of a build are made, and it cannot be this
	// container's /tmp.
	//
	// The buildctl client runs as a container, so the paths it is given with -v are resolved by
	// the HOST's daemon and not by this process — the one place in this facade where that is
	// true. A temp directory under the payload container's own /tmp names a directory the host
	// has never heard of, and docker would silently create an empty root-owned one in its place.
	// So the scratch root is a path the launcher already bind-mounts at its own name, which makes
	// it the same directory on both sides; Boot sets it to the run's sources directory. The
	// default (os.TempDir) is for the HOST half, which builds nothing through buildkitd.
	buildScratch string

	selfFile string
	socket   string
}

// DockerBin is the docker CLI, as every builder takes it: first, and the only binary named here.
const DockerBin = "docker"

// dockerArgv is every builder, with DockerBin first.
var dockerArgv = docker.Argv{Binary: DockerBin}

const (
	// DockerBuildkitd is THE PLATFORM HOST'S BUILDKIT DAEMON, CREATED HERE. The bootstrap has to
	// build the seed images before any platform exists, so it makes the container itself. The
	// container orchestrator used to re-ensure the same name, image and state volume for the CI
	// builds; it is retired (epic qits-3745), and every release build now runs on a target's own
	// buildkitd. The run's last phase still leaves it standing, so a rerun's seed builds find the
	// warm cache in DockerBuildkitStateVolume.
	DockerBuildkitd = "qits-buildkitd"

	// DockerBuildkitImage is the pin, in the one place this program reads it. During a bootstrap
	// the host daemon resolves it through its own registry-mirrors, which is what makes an
	// unqualified Hub name work before the platform's mirror exists.
	DockerBuildkitImage = "moby/buildkit:v0.33.0"

	// DockerBuildkitStateVolume is where the build cache lives, so it survives the container and
	// the run.
	DockerBuildkitStateVolume = "qits-buildkitd-state"

	// DockerBuildkitAddr is what the client dials. The daemon runs on the HOST's network
	// namespace, so the loopback the buildctl container sees under --network host is the same
	// loopback buildkitd listens on.
	DockerBuildkitAddr = "tcp://127.0.0.1:1234"

	// DockerBuildkitListen is what buildkitd binds. Bind-all rather than loopback: the client
	// reaches it on 127.0.0.1 either way, and 0.0.0.0 kept the SAME container usable once the
	// retired container orchestrator re-ensured it onto qits-net, where its consumers dialled the
	// qits-buildkitd alias instead.
	DockerBuildkitListen = "tcp://0.0.0.0:1234"

	// DockerBuilderPrefix is what every buildx builder this program EVER created is named after,
	// and nothing creates one any more. It is kept as the whole test for "ours" in the legacy
	// sweep: a builder outside this prefix belongs to somebody else on a shared host and is never
	// touched.
	DockerBuilderPrefix = "qits-bootstrap-builder"

	// DockerBuildTimeout is long enough for a cold GraalVM native build, which is what most of
	// these are.
	DockerBuildTimeout = 4 * time.Hour

	// dockerDockerfile is the name the rewritten Dockerfile is written under, and what
	// --opt filename names.
	dockerDockerfile = "Dockerfile"

	// dockerImageTar is where buildctl writes the image, inside its own container.
	dockerImageTar = "image.tar"

	// DockerOverlay is the only driver a network of this platform has: see EnsureNetwork.
	DockerOverlay = "overlay"

	// dockerSelf is where a container learns its own id. Docker sets the hostname to the
	// container's short id unless it is given another one, and both are names the daemon
	// resolves.
	dockerSelf = "/etc/hostname"

	// DockerSocket is the docker socket whose group SocketGroupID reads.
	DockerSocket = "/var/run/docker.sock"
)

// NewDocker drives the daemon through runner.
func NewDocker(runner proc.Runner) *Docker {
	return &Docker{runner: runner, buildScratch: os.TempDir(), selfFile: dockerSelf, socket: DockerSocket}
}

// WithBuildScratch is where a build's scratch directories go: a path the host daemon knows by the
// same name.
func (d *Docker) WithBuildScratch(directory string) *Docker {
	d.buildScratch = directory
	return d
}

// WithSelfFile is where SelfName reads this container's name. Tests point it at their own file.
func (d *Docker) WithSelfFile(file string) *Docker {
	d.selfFile = file
	return d
}

// WithSocket is the socket SocketGroupID reads the group of. Tests point it at their own file.
func (d *Docker) WithSocket(socket string) *Docker {
	d.socket = socket
	return d
}

// Run runs an argv a library builder made, for the shapes that need a mask, stdin, a timeout or
// an environment of their own. It is not a passthrough: a hand-spelled docker argv has no
// business here (qits-2212). With it *Docker is a proc.Runner too.
func (d *Docker) Run(ctx context.Context, cmd *proc.Cmd, out func(string)) proc.ProcessResult {
	return d.runner.Run(ctx, cmd, out)
}

// DockerHostRunArgv is `docker run|create` of a spec, rendered by the library. Java: argv.
func DockerHostRunArgv(spec docker.HostRunSpec) ([]string, error) {
	return dockerArgv.HostRun(spec)
}

// runArgv runs an argv a belted builder answered, or answers its refusal as a failed command.
func (d *Docker) runArgv(ctx context.Context, words []string, err error, timeout time.Duration,
	out func(string)) proc.ProcessResult {
	if err != nil {
		return dockerRefused(err, out)
	}
	cmd := proc.CmdOf(words)
	if timeout > 0 {
		cmd.WithTimeout(timeout)
	}
	return d.runner.Run(ctx, cmd, out)
}

// run is runArgv for an unbelted builder, with the default deadline.
func (d *Docker) run(ctx context.Context, words []string, out func(string)) proc.ProcessResult {
	return d.runner.Run(ctx, proc.CmdOf(words), out)
}

// dockerRefused is a builder's refusal in the shape a failed command has.
func dockerRefused(err error, out func(string)) proc.ProcessResult {
	if out != nil {
		out("!! " + err.Error())
	}
	return proc.ProcessResult{ExitCode: 2, Captured: []string{err.Error()}, Tail: []string{err.Error()}}
}

// DaemonReachable is whether `docker version` answers.
func (d *Docker) DaemonReachable(ctx context.Context) bool {
	return d.run(ctx, dockerArgv.Version(""), nil).OK()
}

// ComposePluginPresent is whether `docker compose version` answers.
func (d *Docker) ComposePluginPresent(ctx context.Context) bool {
	return d.run(ctx, dockerArgv.ComposeVersion(), nil).OK()
}

// DockerSwarm is the daemon's swarm state, and whether this node is a MANAGER. Both halves decide
// something: active alone is a node that may be a worker, and a worker creates no overlay network
// and runs no service — every command this program issues needs the control plane.
//
// State is active, inactive, pending, locked, error or unknown when the daemon did not answer.
// Java: Docker.Swarm.
type DockerSwarm struct {
	State   string
	Manager bool
}

// Inactive is a daemon in no swarm.
func (s DockerSwarm) Inactive() bool { return s.State == "inactive" }

// Ready is active AND a manager: the only state this program can work in.
func (s DockerSwarm) Ready() bool { return s.State == "active" && s.Manager }

// Swarm is one `docker info` for both halves of the answer.
func (d *Docker) Swarm(ctx context.Context) DockerSwarm {
	info := d.run(ctx, dockerArgv.Info("{{.Swarm.LocalNodeState}} {{.Swarm.ControlAvailable}}"), nil)
	var answer []string
	if info.OK() {
		answer = dockerJavaSplit(info.Trimmed())
	}
	state := "unknown"
	if len(answer) > 0 && strings.TrimSpace(answer[0]) != "" {
		state = answer[0]
	}
	return DockerSwarm{State: state, Manager: len(answer) > 1 && answer[1] == "true"}
}

// SwarmState is the state alone, for the host half's one report line.
func (d *Docker) SwarmState(ctx context.Context) string { return d.Swarm(ctx).State }

// RegistryMirrors is THE registry-mirrors THIS DAEMON PULLS DOCKER HUB THROUGH. Asked of the
// DAEMON rather than read out of /etc/docker/daemon.json: the file is on the host and this
// program is a container, the path is not the only place the setting can come from, and a daemon
// that has not been restarted since the file changed would answer differently from it — which is
// exactly the state worth catching. Empty when the daemon does not answer.
func (d *Docker) RegistryMirrors(ctx context.Context) []string {
	info := d.run(ctx, dockerArgv.Info("{{range .RegistryConfig.Mirrors}}{{.}} {{end}}"), nil)
	if !info.OK() {
		return []string{}
	}
	mirrors := []string{}
	for _, name := range dockerJavaSplit(info.Trimmed()) {
		if name = strings.TrimSpace(name); name != "" {
			mirrors = append(mirrors, name)
		}
	}
	return mirrors
}

// HostName is THE HOST'S NAME, AS THE DAEMON KNOWS IT (docker info's Name) — this program runs in
// a container, so its own hostname is that container's id. Empty when the daemon does not
// answer.
func (d *Docker) HostName(ctx context.Context) string {
	info := d.run(ctx, dockerArgv.Info("{{.Name}}"), nil)
	if info.OK() {
		return info.Trimmed()
	}
	return ""
}

// RootDir is where the daemon keeps images, containers and volumes, or blank when it does not
// say.
func (d *Docker) RootDir(ctx context.Context) string {
	info := d.run(ctx, dockerArgv.Info("{{.DockerRootDir}}"), nil)
	if info.OK() {
		return info.Trimmed()
	}
	return ""
}

// SwarmActive is Swarm(ctx).Ready().
func (d *Docker) SwarmActive(ctx context.Context) bool { return d.Swarm(ctx).Ready() }

// InitSwarm puts this single-node machine in a swarm of its own. Called only when the daemon says
// inactive — every other state is somebody else's swarm, and initialising over it is a migration
// rather than a preflight repair.
//
// No --advertise-addr: on a host with one route the daemon picks the address itself, and on a
// host with several this program cannot pick it — see SeedPhases.ensureSwarm.
func (d *Docker) InitSwarm(ctx context.Context, out func(string)) proc.ProcessResult {
	return d.run(ctx, append(dockerArgv.SwarmInit(), "--task-history-limit", TaskHistoryLimit), out)
}

// TaskHistoryLimit is how many tasks the swarm keeps per replica: the running one and one stopped
// one, because the deployer reads the last failed task to explain a failed deploy. Docker's default
// of 5 keeps the images of old service versions in use, so the image GC could not remove them
// (qits-5382).
const TaskHistoryLimit = "2"

// ImageExists is whether an image reference is already on this daemon.
func (d *Docker) ImageExists(ctx context.Context, reference string) bool {
	words, err := dockerArgv.ImageInspect(reference, "{{.Id}}")
	return d.runArgv(ctx, words, err, 0, nil).OK()
}

// SocketGroupID is the docker socket's group. The seed services that hold the socket — the
// deployer and qits-system — join it rather than running as root.
func (d *Docker) SocketGroupID(ctx context.Context) string {
	var stat syscall.Stat_t
	if err := syscall.Stat(d.socket, &stat); err == nil {
		return strconv.FormatUint(uint64(stat.Gid), 10)
	}
	// Fall through to stat, then to 0 — a group that does not exist is better than a crash.
	answer := d.run(ctx, []string{"stat", "-c", "%g", d.socket}, nil)
	if answer.OK() && answer.Trimmed() != "" {
		return answer.Trimmed()
	}
	return "0"
}

// SelfName is the name this process's own container answers to, or "" when the file cannot be
// read. It is not proof of a container — a host's /etc/hostname is a hostname too — so the caller
// asks the daemon whether it knows the name before trusting it.
func (d *Docker) SelfName() string {
	data, err := os.ReadFile(d.selfFile)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// SelfContainerName is the NAME the daemon knows this process's own container by, or "" when
// this is not one.
//
// SelfName answers with the id, and every sweep in this program lists names — so a phase that
// must not touch the container it is running in has to compare like with like. That is unwrap's
// containers phase, which would otherwise `docker rm -f` itself.
func (d *Docker) SelfContainerName(ctx context.Context) string {
	self := d.SelfName()
	if self == "" {
		return ""
	}
	words, err := dockerArgv.InspectTypeContainer(self, "{{.Name}}")
	name := d.runArgv(ctx, words, err, 0, nil)
	if !name.OK() {
		return ""
	}
	// docker reports it with a leading slash; `docker ps --format {{.Names}}` does not.
	return strings.TrimPrefix(name.Trimmed(), "/")
}

// SelfImage is the exact payload image this bootstrap is running from, for a sibling with
// identical code; "" when there is none.
func (d *Docker) SelfImage(ctx context.Context) string {
	self := d.SelfName()
	if self == "" {
		return ""
	}
	words, err := dockerArgv.InspectTypeContainer(self, "{{.Config.Image}}")
	image := d.runArgv(ctx, words, err, 0, nil)
	if image.OK() {
		return image.Trimmed()
	}
	return ""
}

// ContainerExists is whether the daemon knows a container by that name or id.
func (d *Docker) ContainerExists(ctx context.Context, nameOrID string) bool {
	words, err := dockerArgv.InspectTypeContainer(nameOrID, "{{.Id}}")
	return d.runArgv(ctx, words, err, 0, nil).OK()
}

// NetworksOf is the networks a container is an endpoint on.
func (d *Docker) NetworksOf(ctx context.Context, nameOrID string) []string {
	words, err := dockerArgv.Inspect(nameOrID,
		"{{range $net, $_ := .NetworkSettings.Networks}}{{$net}} {{end}}")
	networks := []string{}
	for _, line := range dockerLines(d.runArgv(ctx, words, err, 0, nil)) {
		networks = append(networks, strings.Fields(line)...)
	}
	return networks
}

// NetworkDriver is the driver of a network, or "" when there is no network by that name.
func (d *Docker) NetworkDriver(ctx context.Context, name string) string {
	words, err := dockerArgv.NetworkInspect(name, "{{.Driver}}")
	driver := d.runArgv(ctx, words, err, 0, nil)
	if driver.OK() {
		return driver.Trimmed()
	}
	return ""
}

// EnsureNetwork creates the network unless it is there, as an ATTACHABLE OVERLAY. The deployer
// and compose both adopt an existing one.
//
// Overlay because a swarm service cannot attach a local bridge — measured: `service create
// --network qits-net` answers "network qits-net not found". Attachable because plain `docker run`
// containers live on the same network and must keep doing so: the ci steps, the workspace and
// agent containers, and this run itself. Both directions of DNS were measured to work there,
// which is what makes one network enough.
//
// A BRIDGE OF THE SAME NAME IS REFUSED RATHER THAN ADOPTED. It cannot be converted in place, and
// the platform is re-bootstrapped rather than migrated — so the honest answer is to name the
// network and the way out, not to carry on and fail later at the first service.
func (d *Docker) EnsureNetwork(ctx context.Context, name string, out func(string)) error {
	driver := d.NetworkDriver(ctx, name)
	if driver == DockerOverlay {
		return nil
	}
	if driver != "" {
		return fmt.Errorf("%s already exists as a %s network, and a swarm service cannot attach "+
			"one. It cannot be converted either: remove it and let this run make it again — "+
			"`unwrap` does that, or stop everything on it and run `docker network rm %s`",
			name, driver, name)
	}
	created := d.run(ctx, dockerArgv.OverlayNetworkCreate(name, true, false, "", nil), out)
	// Two creators between the inspect and the create is the ordinary race here — ci and the
	// deployer ensure this network too — and whoever won made the same one.
	if !created.OK() && !strings.Contains(created.Out(), "already exists") {
		return fmt.Errorf("the overlay network %s could not be created: %s", name, created.TailText(3))
	}
	return nil
}

const (
	// DockerPrivateSubnet is the private overlay's subnet — the deployer's
	// qits.deployments.swarm.private-network.subnet, 10.231.0.0/20 shipped. Fixed rather than
	// drawn from docker's pool because the private edge's allow-list names it: an overlay on any
	// other range is one whose members the private edge refuses.
	DockerPrivateSubnet = "10.231.0.0/20"

	// DockerNetworkLabel is the label the deployer finds its networks by
	// (DeploymentDriver.NETWORK_LABEL), and the value it puts on the private overlay. Restated:
	// the deployer's code is not on this program's path.
	DockerNetworkLabel = "qits.platform.deployments.network"
)

// EnsurePrivateNetwork creates the PRIVATE overlay unless a network of that name is there, EXACTLY
// AS qits-deployments CREATES IT (SwarmDeploymentDriver.buildNetworkCreateArgv, qits-2811):
// attachable, so this run and the containers it starts can join it; --opt encrypted from birth,
// because a swarm network cannot be switched to encrypted without detaching everything on it; on
// DockerPrivateSubnet; labelled <DockerNetworkLabel>=private, the label the deployer finds it by.
//
// AN EXISTING NETWORK IS ADOPTED, WHATEVER IT IS, AND NEVER REFUSED OR RECREATED — the deployer's
// own rule. It is the estate's network, not this run's: on a warm rerun every private service
// stands on it, and recreating it would cut every one of them off. Unlike EnsureNetwork, then, a
// non-overlay of that name is named in one line and kept: the run that follows will fail where it
// fails, with the network as the deployer left it.
func (d *Docker) EnsurePrivateNetwork(ctx context.Context, name string, out func(string)) error {
	driver := d.NetworkDriver(ctx, name)
	if driver != "" {
		if driver != DockerOverlay && out != nil {
			out("  " + name + " is a " + driver + " network rather than the deployer's " +
				"encrypted overlay; adopted as it is")
		}
		return nil
	}
	created := d.run(ctx, dockerArgv.OverlayNetworkCreate(name, true, true, DockerPrivateSubnet,
		[]string{DockerNetworkLabel + "=private"}), out)
	// The deployer ensures it too, on the first private deploy, and whoever won made the same
	// one.
	if !created.OK() && !strings.Contains(created.Out(), "already exists") {
		return fmt.Errorf("the encrypted overlay network %s could not be created: %s", name,
			created.TailText(3))
	}
	return nil
}

// EnsureVolume is `volume create <name>`.
func (d *Docker) EnsureVolume(ctx context.Context, name string, out func(string)) proc.ProcessResult {
	words, err := dockerArgv.VolumeCreateNamed(name)
	return d.runArgv(ctx, words, err, 0, out)
}

// VolumeExists is whether a volume of that name exists — volume inspect's exit code.
func (d *Docker) VolumeExists(ctx context.Context, name string) bool {
	words, err := dockerArgv.VolumeInspect(name)
	return d.runArgv(ctx, words, err, 0, nil).OK()
}

// VolumeNames is `volume ls -q`: every volume's name. Raw, as the runner captured it.
func (d *Docker) VolumeNames(ctx context.Context) proc.ProcessResult {
	return d.run(ctx, dockerArgv.VolumeLsByLabels(map[string]string{}), nil)
}

// --- the seed stack -----------------------------------------------------------------------

// DockerStack is the seed's stack name, and the compose project name before it.
const DockerStack = "qits"

// StackDeploy deploys the seed stack.
//
// --resolve-image never IS NOT OPTIONAL HERE. Every image in the file is a local tag this
// bootstrap built — qits/ci:latest and its neighbours — and the default (always) asks a registry
// to resolve each one to a digest, which no registry can do. The flag is spelled
// --resolve-image never on stack deploy; the same idea is --no-resolve-image on service create,
// and neither spelling works for the other command.
//
// No --prune: a service the deployer has taken over is left out of the FILE, and prune would then
// remove it from the stack — which is a removal this program has no business making on a running
// platform. What the file names is updated; everything else is left alone.
func (d *Docker) StackDeploy(ctx context.Context, file, stack string, timeout time.Duration,
	out func(string)) proc.ProcessResult {
	words, err := dockerArgv.StackDeploy(file, stack)
	return d.runArgv(ctx, words, err, timeout, out)
}

// StackRm is `stack rm <stack>`.
func (d *Docker) StackRm(ctx context.Context, stack string, out func(string)) proc.ProcessResult {
	words, err := dockerArgv.StackRm(stack)
	return d.runArgv(ctx, words, err, 0, out)
}

// ComposeDown is `compose -p <project> -f <file> down`: what a pre-swarm platform is taken down
// by.
func (d *Docker) ComposeDown(ctx context.Context, project, file string, timeout time.Duration,
	out func(string)) proc.ProcessResult {
	words, err := dockerArgv.ComposeDown(project, file)
	return d.runArgv(ctx, words, err, timeout, out)
}

// ServiceEnvAdd is `service update --env-add K=V... <service>`: one variable added to a running
// service, which swarm rolls out as a new task.
func (d *Docker) ServiceEnvAdd(ctx context.Context, service string, env []string,
	timeout time.Duration, out func(string)) proc.ProcessResult {
	words, err := dockerArgv.ServiceEnvAdd(service, env)
	return d.runArgv(ctx, words, err, timeout, out)
}

// ServiceLogsTail is `service logs --tail <n> <service>`: every task's lines, a replaced one's
// too.
func (d *Docker) ServiceLogsTail(ctx context.Context, service string, lines int) []string {
	words, err := dockerArgv.ServiceLogsTail(service, lines)
	return dockerLines(d.runArgv(ctx, words, err, 0, nil))
}

// ServiceRestart is `service update --force <service>`: a new task of the same spec, which is a
// restart.
func (d *Docker) ServiceRestart(ctx context.Context, service string, timeout time.Duration,
	out func(string)) proc.ProcessResult {
	return d.runArgv(ctx, dockerArgv.ServiceForceUpdate(service), nil, timeout, out)
}

// SecretInspect is `secret inspect <name>`: whether the swarm holds a secret by that name.
func (d *Docker) SecretInspect(ctx context.Context, name string, out func(string)) proc.ProcessResult {
	words, err := dockerArgv.SecretInspect(name)
	return d.runArgv(ctx, words, err, 0, out)
}

// SecretCreate is `secret create <name> -`, the value fed on stdin and masked: it is never an
// argument, so it never reaches a process listing.
func (d *Docker) SecretCreate(ctx context.Context, name, value string, out func(string)) proc.ProcessResult {
	words, err := dockerArgv.SecretCreateFromStdin(name)
	if err != nil {
		return dockerRefused(err, out)
	}
	return d.runner.Run(ctx, proc.CmdOf(words).WithStdin(value).Mask(value), out)
}

// ServiceNames is the name of every swarm service on this node's swarm.
//
// THIS IS WHAT `docker ps` USED TO ANSWER. A stack ignores container_name and names the container
// <stack>_<service>.<slot>.<taskid>, so every check that asked for a container by the name a
// service answers to now asks here instead.
func (d *Docker) ServiceNames(ctx context.Context) []string {
	return dockerLines(d.run(ctx, dockerArgv.ServiceLs(nil, "{{.Name}}"), nil))
}

// ServiceNamesFiltered is the service names a filter picks — a label, which is how the deployer's
// own services are found. Java: serviceNames(String).
func (d *Docker) ServiceNamesFiltered(ctx context.Context, filter string) []string {
	return dockerLines(d.run(ctx, dockerArgv.ServiceLs([]string{filter}, "{{.Name}}"), nil))
}

// ServiceRm removes services, in one call: service rm takes as many names as it is given. Each
// name is belted as a reference: these are read back off service ls.
func (d *Docker) ServiceRm(ctx context.Context, names []string, out func(string)) proc.ProcessResult {
	words, err := dockerArgv.ServiceRmReferences(names)
	return d.runArgv(ctx, words, err, 0, out)
}

// DockerStackService is the qualified one of the two names a stack service answers to, and both
// are addresses on the network: the qualified <stack>_<service> and the bare short name —
// measured, on an external network too. So a check for "is this alias already a service" has to
// ask for both.
func DockerStackService(stack, service string) string { return stack + "_" + service }

// RunningNames is the names of the running containers.
func (d *Docker) RunningNames(ctx context.Context) []string { return d.Ps(ctx, "{{.Names}}") }

// AllNames is the names of every container, running or not.
func (d *Docker) AllNames(ctx context.Context) []string {
	return dockerLines(d.run(ctx, dockerArgv.Ps(true, false, "{{.Names}}"), nil))
}

// RunningNamesAndImages is "name image" per running container — how a platform service's live
// sha is read.
func (d *Docker) RunningNamesAndImages(ctx context.Context) []string {
	return d.Ps(ctx, "{{.Names}} {{.Image}}")
}

// Ps is `ps --format <format>` of the running containers, as lines.
func (d *Docker) Ps(ctx context.Context, format string) []string {
	return dockerLines(d.run(ctx, dockerArgv.Ps(false, false, format), nil))
}

// PsAll is `ps -a (--filter F)* --format T`, RAW: every container a filter picks, stopped ones
// too. Raw because some callers read the exit code before the lines.
func (d *Docker) PsAll(ctx context.Context, filters []string, format string) proc.ProcessResult {
	words, err := dockerArgv.PsFiltered(true, filters, format)
	return d.runArgv(ctx, words, err, 0, nil)
}

// RemoveContainer is `rm -f <name>`. The name is belted as a REFERENCE — docker's own name
// charset, which a swarm task (qits_x.1.abc) and a versioned runner (…-2026.1023.1) both fit —
// because it is as often read off ps as written here.
func (d *Docker) RemoveContainer(ctx context.Context, name string, out func(string)) proc.ProcessResult {
	words, err := dockerArgv.RmReferences([]string{name})
	return d.runArgv(ctx, words, err, 0, out)
}

// RemoveStopped is `rm <container>`, unforced: a created helper that has already run to its end.
func (d *Docker) RemoveStopped(ctx context.Context, container string, out func(string)) proc.ProcessResult {
	words, err := dockerArgv.RmStopped(container)
	return d.runArgv(ctx, words, err, 0, out)
}

// Start is `start <container>`; the name may be one read off ps, so it is a reference.
func (d *Docker) Start(ctx context.Context, container string, out func(string)) proc.ProcessResult {
	words, err := dockerArgv.StartByReference(container)
	return d.runArgv(ctx, words, err, 0, out)
}

// StartAttached is `start -a <container>`: a created helper run to its end, its output streamed —
// a seed build, so it gets DockerBuildTimeout.
func (d *Docker) StartAttached(ctx context.Context, container string, out func(string)) proc.ProcessResult {
	words, err := dockerArgv.StartAttached(container)
	return d.runArgv(ctx, words, err, DockerBuildTimeout, out)
}

// CopyIn is `cp <host path> <container>:<path>`.
func (d *Docker) CopyIn(ctx context.Context, hostPath, container, containerPath string,
	timeout time.Duration, out func(string)) proc.ProcessResult {
	words, err := dockerArgv.CpIn(hostPath, container, containerPath)
	return d.runArgv(ctx, words, err, timeout, out)
}

// CopyOut is `cp <container>:<path> <host path>`.
func (d *Docker) CopyOut(ctx context.Context, container, containerPath, hostPath string,
	timeout time.Duration, out func(string)) proc.ProcessResult {
	words, err := dockerArgv.CpOut(container, containerPath, hostPath)
	return d.runArgv(ctx, words, err, timeout, out)
}

// Tag is `tag <source> <target>`.
func (d *Docker) Tag(ctx context.Context, source, target string, out func(string)) proc.ProcessResult {
	words, err := dockerArgv.Tag(source, target)
	return d.runArgv(ctx, words, err, 0, out)
}

// NetworkConnect is `network connect <network> <container>`.
func (d *Docker) NetworkConnect(ctx context.Context, network, container string, out func(string)) proc.ProcessResult {
	words, err := dockerArgv.NetworkConnect(network, container)
	return d.runArgv(ctx, words, err, 0, out)
}

// NetworkDisconnect is `network disconnect <network> <container>`.
func (d *Docker) NetworkDisconnect(ctx context.Context, network, container string, out func(string)) proc.ProcessResult {
	words, err := dockerArgv.NetworkDisconnect(network, container)
	return d.runArgv(ctx, words, err, 0, out)
}

// NetworkNames is `network ls (--filter F)* --format {{.Name}}`, RAW.
func (d *Docker) NetworkNames(ctx context.Context, filters []string) proc.ProcessResult {
	return d.run(ctx, dockerArgv.NetworkLs(filters, "{{.Name}}"), nil)
}

// RemoveNetwork is `network rm <name>`, the name belted: it is read back off network ls.
func (d *Docker) RemoveNetwork(ctx context.Context, name string, out func(string)) proc.ProcessResult {
	words, err := dockerArgv.NetworkRm(name)
	return d.runArgv(ctx, words, err, 0, out)
}

// Images is `images --format <template>`, RAW.
func (d *Docker) Images(ctx context.Context, format string) proc.ProcessResult {
	return d.run(ctx, dockerArgv.Images(format), nil)
}

// RemoveImage is `rmi -f <image>`: forced, because unwrap means to win.
func (d *Docker) RemoveImage(ctx context.Context, reference string, out func(string)) proc.ProcessResult {
	words, err := dockerArgv.RmiForce([]string{reference})
	return d.runArgv(ctx, words, err, 0, out)
}

// LogsTail is `logs --tail <n> <container>`.
func (d *Docker) LogsTail(ctx context.Context, container string, lines int) proc.ProcessResult {
	words, err := dockerArgv.LogsTailByReference(container, lines)
	return d.runArgv(ctx, words, err, 0, nil)
}

// LogsSince is a container's log since an RFC3339 moment, each line led by docker's own timestamp
// — which is what lets the caller ask only for what is new. stderr rides along: the runner merges
// the streams, and a container's log arrives on both.
func (d *Docker) LogsSince(ctx context.Context, container, since string) []string {
	words, err := dockerArgv.LogsSince(container, since)
	return dockerLines(d.runArgv(ctx, words, err, 0, nil))
}

// BuildFromStdin builds an image from a Dockerfile this program holds in memory, which is how the
// seed builds get the mirror-free FROM lines without touching the checkout.
//
// IT IS WRITTEN TO A DIRECTORY OF ITS OWN RATHER THAN FED ON STDIN. buildctl has no -f -: the
// dockerfile frontend reads a named file out of a local mount, so the text has to be a file
// somewhere. A scratch directory beside the context keeps the checkout untouched, which was the
// whole point of the stdin form.
//
// volumeContexts are NAMED CONTEXTS READ OUT OF DOCKER VOLUMES — what a seed build resolves its
// local stores through rather than through any server; nil for none. Each entry is name ->
// volume. The buildctl client mounts the volume read-only at /named/<name> and hands it to the
// frontend as --local <name>=… plus --opt context:<name>=local:<name>, so a Dockerfile reads it
// as COPY --from=<name> or RUN --mount=type=bind,from=<name>. A volume is resolved by the DAEMON
// like every other -v of that container, which is why it is named here and not a path: a named
// volume means the same thing on both sides by construction.
//
// Java: both buildFromStdin overloads.
func (d *Docker) BuildFromStdin(ctx context.Context, tag, dockerfile, buildContext string,
	extraBuildArgs []string, volumeContexts map[string]string, out func(string)) proc.ProcessResult {
	return d.BuildSeedImage(ctx, tag, dockerfile, buildContext, extraBuildArgs, volumeContexts,
		nil, "", "", out)
}

// BuildWithFile builds an image from a Dockerfile that IS in the checkout — the step images,
// whose context is the repository and whose Dockerfile is a file inside it.
//
// The two paths are named rather than handed over as a free argv: buildctl takes the directory
// and the file name apart (--local dockerfile=<dir> plus --opt filename=), and a caller that
// assembled -f <path> would have to be parsed back.
//
// target exports one named STAGE rather than the file's last — --opt target=; "" for the last
// one. The ci-slot image needs it: its last stage is the tool check, which nothing exports.
//
// exportLayout, when set, also exports the image as a layout into DockerOCISeedVolume for a later
// build to start from (qits-4061: ci-slot, which release-tools starts from); "" for none.
//
// Java: the three buildWithFile overloads.
func (d *Docker) BuildWithFile(ctx context.Context, tag, dockerfile, buildContext string,
	extraBuildArgs []string, target, exportLayout string, out func(string)) proc.ProcessResult {
	if exportLayout != "" {
		d.EnsureVolume(ctx, DockerOCISeedVolume, out)
		words, err := dockerClearLayoutCommand(exportLayout)
		if cleared := d.runArgv(ctx, words, err, 0, out); !cleared.OK() {
			return cleared
		}
	}
	return d.buildkitBuild(ctx, tag, filepath.Dir(dockerfile), filepath.Base(dockerfile),
		buildContext, extraBuildArgs, nil, nil, exportLayout, target, out)
}

// DockerOCISeedVolume is THE RUN'S STORE OF PLATFORM-BUILT BASE IMAGES (qits-889), one OCI image
// layout per image under /<layout>. qits-buildkitd is a daemon of its own: it cannot read the host
// daemon's image store, so an image this run built and `docker load`ed is invisible to a second
// build's FROM — that would be a pull from Docker Hub, or from the live registry the committed
// default names. A base is therefore exported a second time, as a layout into this volume, and a
// dependent build reads it back through --oci-layout. Run-scoped like qits-maven-seed: what it
// holds is this run's bytes.
const DockerOCISeedVolume = "qits-oci-seed"

// DockerLocalBase is one platform-built base a build takes from DockerOCISeedVolume: the
// reference its Dockerfile's FROM names (after SeedDockerfile.localBase), the layout it was
// exported to, and that layout's manifest digest. Java: Docker.LocalBase.
type DockerLocalBase struct {
	Reference string
	Layout    string
	Digest    string
}

// BuildSeedImage is A SEED IMAGE WHOSE BASES ARE THIS RUN'S OWN BUILDS, AND WHICH MAY BE ONE
// ITSELF. The text is written to a scratch directory like BuildFromStdin; each base is a named
// context context:<reference>=oci-layout://base<i>@<digest> over
// --oci-layout base<i>=/layouts/<layout>, and exportLayout, when set, writes the image as a layout
// there as well as into the host daemon.
//
// bases are the platform-built images the file's FROMs name; exportLayout is the layout to export
// this image to for a later build, or ""; target is the stage to build, or "" for the last one.
func (d *Docker) BuildSeedImage(ctx context.Context, tag, dockerfile, buildContext string,
	extraBuildArgs []string, volumeContexts map[string]string, bases []DockerLocalBase,
	exportLayout, target string, out func(string)) proc.ProcessResult {
	dockerfileDir, err := d.scratchDir("dockerfile-")
	if err == nil {
		defer dockerRemoveTree(dockerfileDir)
		err = os.WriteFile(filepath.Join(dockerfileDir, dockerDockerfile), []byte(dockerfile), 0o644)
	}
	if err != nil {
		return dockerFailed("the Dockerfile for " + tag + " could not be written: " + err.Error())
	}
	if exportLayout != "" {
		d.EnsureVolume(ctx, DockerOCISeedVolume, out)
		// A layout directory is a content store with an index; one left from an earlier run would
		// be merged into rather than replaced.
		words, err := dockerClearLayoutCommand(exportLayout)
		if cleared := d.runArgv(ctx, words, err, 0, out); !cleared.OK() {
			return cleared
		}
	}
	return d.buildkitBuild(ctx, tag, dockerfileDir, dockerDockerfile, buildContext, extraBuildArgs,
		volumeContexts, bases, exportLayout, target, out)
}

// dockerClearLayoutCommand is the throwaway container that empties one layout directory of the
// volume.
func dockerClearLayoutCommand(layout string) ([]string, error) {
	return DockerHostRunArgv(docker.HostRunRemovedSpec(DockerBuildkitImage).
		Volume(DockerOCISeedVolume+":/layouts").
		Entrypoint("rm").
		Args("-rf", "/layouts/"+layout).
		Build())
}

// dockerLayoutIndexCommand is the throwaway container that prints one layout's index.json.
func dockerLayoutIndexCommand(layout string) ([]string, error) {
	return DockerHostRunArgv(docker.HostRunRemovedSpec(DockerBuildkitImage).
		Volume(DockerOCISeedVolume + ":/layouts:ro").
		Entrypoint("cat").
		Args("/layouts/" + layout + "/index.json").
		Build())
}

var dockerIndexDigest = regexp.MustCompile(`"digest"\s*:\s*"(sha256:[0-9a-f]{64})"`)

// DockerIndexDigest is the first manifest digest an OCI index.json names, or "".
func DockerIndexDigest(indexJSON string) string {
	if digest := dockerIndexDigest.FindStringSubmatch(indexJSON); digest != nil {
		return digest[1]
	}
	return ""
}

// LayoutDigest is the manifest digest of one layout in DockerOCISeedVolume, or "" when the volume
// holds no such layout — which is how a phase knows its base was not built by this run or an
// earlier one on this host.
func (d *Docker) LayoutDigest(ctx context.Context, layout string) string {
	words, err := dockerLayoutIndexCommand(layout)
	if err != nil {
		return ""
	}
	result := d.runner.Run(ctx, proc.CmdOf(words).WithCaptureLimit(200), nil)
	if !result.OK() {
		return ""
	}
	return DockerIndexDigest(strings.Join(result.Captured, "\n"))
}

// buildkitBuild is ONE BUILD, THROUGH THE PLATFORM'S BUILDKITD, LANDING IN THE HOST DAEMON'S IMAGE
// STORE.
//
// The host has no buildctl binary and this program will not install one, so the client is the
// same pinned image the daemon runs, with its entrypoint replaced. --network host on the client is
// how it reaches the daemon's loopback address.
//
// NO BUILD ARGUMENT AND NO SECRET RIDES ALONG THAT THE CALLER DID NOT NAME. A seed build resolves
// the platform's own jars and the musl toolchain out of the qits-maven-seed volume, handed in as a
// named context, so there is no server address to pass and no credential to present.
//
// --output type=docker PLUS `docker load` IS WHAT REPLACES BUILDX'S --load. The image lands in the
// host daemon's store under the same tag it always did, so the `docker tag`, `docker create` and
// `stack deploy --resolve-image never` that follow a build need to know nothing about any of this.
func (d *Docker) buildkitBuild(ctx context.Context, tag, dockerfileDir, dockerfileName,
	buildContext string, extraBuildArgs []string, volumeContexts map[string]string,
	bases []DockerLocalBase, exportLayout, target string, out func(string)) proc.ProcessResult {
	if ready := d.ensureBuildkitd(ctx, out); !ready.OK() {
		return ready
	}
	outDir, err := d.scratchDir("image-")
	if err != nil {
		return dockerFailed("the build of " + tag + " could not be set up: " + err.Error())
	}
	defer dockerRemoveTree(outDir)
	// Sorted, so the argv is the same on every run whatever map the caller built.
	named := make([]string, 0, len(volumeContexts))
	for name := range volumeContexts {
		named = append(named, name)
	}
	sort.Strings(named)
	client := docker.HostRunRemovedSpec(DockerBuildkitImage).
		Network("host").
		Volume(buildContext + ":/ctx:ro").
		Volume(dockerfileDir + ":/dfdir:ro").
		Volume(outDir + ":/out")
	for _, name := range named {
		client.Volume(volumeContexts[name] + ":/named/" + name + ":ro")
	}
	// The layouts are read — and one is written — by the CLIENT, which streams them to the daemon
	// over the build's session, so the volume is mounted here and nowhere else.
	if len(bases) > 0 || exportLayout != "" {
		mode := ""
		if exportLayout == "" {
			mode = ":ro"
		}
		client.Volume(DockerOCISeedVolume + ":/layouts" + mode)
	}
	client.Entrypoint("buildctl")
	// buildctl's own arguments, after the image: payload of the client, not docker's.
	buildctl := []string{
		"--addr", DockerBuildkitAddr,
		"build", "--frontend", "dockerfile.v0",
		"--local", "context=/ctx",
		"--local", "dockerfile=/dfdir",
		"--opt", "filename=" + dockerfileName}
	for _, name := range named {
		buildctl = append(buildctl, "--local", name+"=/named/"+name,
			"--opt", "context:"+name+"=local:"+name)
	}
	for i, base := range bases {
		buildctl = append(buildctl, "--oci-layout", "base"+strconv.Itoa(i)+"=/layouts/"+base.Layout,
			"--opt", "context:"+base.Reference+"=oci-layout://base"+strconv.Itoa(i)+"@"+base.Digest)
	}
	if target != "" {
		buildctl = append(buildctl, "--opt", "target="+target)
	}
	for _, arg := range extraBuildArgs {
		buildctl = append(buildctl, "--opt", "build-arg:"+arg)
	}
	buildctl = append(buildctl, "--output", "type=docker,name="+tag+",dest=/out/"+dockerImageTar)
	if exportLayout != "" {
		buildctl = append(buildctl, "--output",
			"type=oci,name="+tag+",tar=false,dest=/layouts/"+exportLayout)
	}
	words, err := DockerHostRunArgv(client.Args(buildctl...).Build())
	built := d.runArgv(ctx, words, err, DockerBuildTimeout, out)
	if !built.OK() {
		return built
	}
	// The tar is read by the CLIENT, so this path is this container's own — the one place the
	// mounts above and this line mean the same directory for two different reasons.
	words, err = dockerArgv.Load(filepath.Join(outDir, dockerImageTar))
	return d.runArgv(ctx, words, err, DockerBuildTimeout, out)
}

// BuildOnHostDaemon builds an image on the host daemon's own default builder, and it is the ONE
// build that does.
//
// This is the launcher's payload image — this CLI itself — built on the HOST half, before any
// phase has run and therefore before any buildkitd exists to build it. It resolves nothing of the
// platform and needs no buildx either: plain `docker build` with whatever builder the daemon has
// is exactly right, and routing it through buildkitd would be a chicken-and-egg.
//
// buildArgs are NAME=value pairs, each passed as --build-arg right after `build`; nil passes none.
// The payload's one is QITS_ORG_URL (port gap #27).
func (d *Docker) BuildOnHostDaemon(ctx context.Context, tag, dockerfile, buildContext string,
	buildArgs []string, out func(string)) proc.ProcessResult {
	words, err := dockerArgv.Build(dockerfile, tag, buildContext)
	if err == nil && len(buildArgs) > 0 {
		// dockerArgv.Build answers [docker build -f …]: the flags go after the verb.
		withArgs := append([]string{}, words[:2]...)
		for _, arg := range buildArgs {
			withArgs = append(withArgs, "--build-arg", arg)
		}
		words = append(withArgs, words[2:]...)
	}
	return d.runArgv(ctx, words, err, DockerBuildTimeout, out)
}

// ensureBuildkitd is THE BUILDKITD CONTAINER, MADE ON THE FIRST BUILD OF A RUN AND LEFT STANDING
// AT THE END OF IT.
//
// It is host-network because the buildctl client above reaches the daemon on the host's loopback,
// and because a build's RUN and ADD reach the internet through the host's own network — upstream
// base layers, Maven Central and nodejs.org. Nothing of this platform is reached over the network
// by a seed build: its own jars and the musl toolchain arrive as named contexts (see
// BuildFromStdin). --privileged is what BuildKit's own container needs to run builds; the memory
// and cpu bounds are the ones the buildx driver-opts carried, spelled as docker run flags now that
// there is no driver to hold them.
//
// RERUN-SAFE LIKE EVERY OTHER PHASE. A container of this name that is already running is adopted
// — on an older host it may be the retired container orchestrator's own, re-ensured onto
// qits-net, and it answers the same address — and a stopped one is started rather than replaced,
// because its state volume is the cache.
func (d *Docker) ensureBuildkitd(ctx context.Context, out func(string)) proc.ProcessResult {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.buildkitdReady {
		return proc.ProcessResult{}
	}
	// EVERY BUILDX BUILDER THIS PROGRAM EVER MADE, on the first build of the run. The builder name
	// was bumped whenever a driver-opt changed — buildx keeps the options a builder was created
	// with and reuses an existing one as it stands — and each bump left its predecessor's
	// container and its multi-gigabyte state volume behind, referenced by nothing and swept by
	// nobody. Nothing creates one any more, so the sweep now takes them all.
	for _, stale := range DockerStaleBuilders(d.BuilderRows(ctx), "") {
		dockerLog(out, "  removing the legacy buildx builder "+stale+
			" — the bootstrap builds through "+DockerBuildkitd+" now")
		d.RemoveBuilder(ctx, stale, out)
	}
	var ready proc.ProcessResult
	if d.ContainerExists(ctx, DockerBuildkitd) {
		if dockerContains(d.RunningNames(ctx), DockerBuildkitd) {
			dockerLog(out, "  "+DockerBuildkitd+" is already running — adopted")
			ready = proc.ProcessResult{}
		} else {
			dockerLog(out, "  starting the existing "+DockerBuildkitd+" and its warm cache")
			words, err := dockerArgv.Start(DockerBuildkitd)
			ready = d.runArgv(ctx, words, err, 0, out)
		}
	} else {
		d.EnsureVolume(ctx, DockerBuildkitStateVolume, out)
		words, err := DockerHostRunArgv(docker.HostRunDetachedSpec(DockerBuildkitd, DockerBuildkitImage).
			Privileged().
			Network("host").
			Restart("unless-stopped").
			// So the kernel takes buildkitd before it takes a platform service.
			OomScoreAdj(500).
			Memory("9g").CPUQuota(400000).CpusetCpus("0-3").
			Volume(DockerBuildkitStateVolume+":/var/lib/buildkit").
			// The image entrypoints to buildkitd, so these ride as its arguments.
			// --oci-worker-net=host puts every RUN in the container's own network namespace — the
			// machine's, since this container is host-net — because the default sandbox namespace
			// has no DNS and no route anywhere: a seed build's RUN that resolves Maven Central
			// would die on name resolution before its first request. Measured on the platform's
			// first converted release run (there against the qits-net namespace; the failure mode
			// is the worker's, not the network's).
			// The default unix socket rides beside the tcp listen: a gc sweep prunes this cache
			// with `docker exec buildctl`, which knows no tcp address — measured missing on the
			// platform builder's first live dry-run.
			Args("--addr", "unix:///run/buildkit/buildkitd.sock",
				"--addr", DockerBuildkitListen, "--oci-worker-net=host").
			Build())
		ready = d.runArgv(ctx, words, err, 0, out)
	}
	d.buildkitdReady = ready.OK()
	return ready
}

// scratchDir is a new directory under the scratch root, the root made first.
func (d *Docker) scratchDir(prefix string) (string, error) {
	if err := os.MkdirAll(d.buildScratch, 0o755); err != nil {
		return "", err
	}
	return os.MkdirTemp(d.buildScratch, prefix)
}

// dockerRemoveTree is best effort: a scratch directory left behind is untidy, never a failed
// build.
func dockerRemoveTree(dir string) {
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}

// dockerFailed is what a failure this program decided itself looks like, in the shape a
// command's would.
func dockerFailed(message string) proc.ProcessResult {
	return proc.ProcessResult{ExitCode: 1, Captured: []string{message}, Tail: []string{message}}
}

func dockerLog(out func(string), line string) {
	if out != nil {
		out(line)
	}
}

func dockerContains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// BuilderRows is `docker buildx ls`, RAW: builder rows and the node rows under them, with the
// leading whitespace kept. It deliberately does not go through dockerLines, which trims — and the
// indent is half of what tells a node from a builder. See DockerStaleBuilders.
func (d *Docker) BuilderRows(ctx context.Context) []string {
	result := d.run(ctx, dockerArgv.BuildxLs(), nil)
	rows := []string{}
	if !result.OK() {
		return rows
	}
	for _, line := range result.Captured {
		if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, "$ ") {
			rows = append(rows, line)
		}
	}
	return rows
}

// DockerStaleBuilders is THE BUILDERS THIS PROGRAM LEFT BEHIND, OUT OF `docker buildx ls`' OWN
// TABLE.
//
// That table interleaves two kinds of row: a BUILDER at column zero, then its nodes indented
// under \_. A docker-container builder names its node after itself with an index appended —
// qits-bootstrap-builder-v5 has the node qits-bootstrap-builder-v50 — so a sweep that read every
// row would ask buildx to remove a node as if it were a builder. A node row is marked twice over,
// and BOTH are checked because either one alone has been wrong here: it is indented, and its
// first token is \_. The indent is the natural test and it does not survive a caller that trimmed
// — which is exactly what this type's own dockerLines helper does to every other command's
// output.
//
// Only names under DockerBuilderPrefix are ours. current is what to leave alone, and it is EMPTY
// at every caller now: nothing creates a buildx builder any more, so every one of ours that is
// still on a host is a leftover of the buildx era.
func DockerStaleBuilders(rows []string, current string) []string {
	stale := []string{}
	for _, row := range rows {
		if strings.TrimSpace(row) == "" || unicode.IsSpace(rune(row[0])) ||
			strings.HasPrefix(strings.TrimSpace(row), `\_`) {
			continue
		}
		name := strings.Fields(row)[0]
		name = strings.TrimSuffix(name, "*")
		if strings.HasPrefix(name, DockerBuilderPrefix) && name != current && !dockerContains(stale, name) {
			stale = append(stale, name)
		}
	}
	return stale
}

// RemoveBuilder removes a builder, ITS CONTAINER AND ITS STATE VOLUME — which is the whole point:
// the volume is where the multi-gigabyte cache lives, and `buildx rm` is the only command that
// knows the name it was given (buildx_buildkit_<builder>0_state).
func (d *Docker) RemoveBuilder(ctx context.Context, name string, out func(string)) proc.ProcessResult {
	words, err := dockerArgv.BuildxRm(name)
	return d.runArgv(ctx, words, err, 0, out)
}

// DockerAlreadyGone is A REMOVAL THAT FOUND NOTHING IS A REMOVAL THAT SUCCEEDED. A run that never
// built, or a second run of this phase, has no builder to remove, and buildx says so on the error
// stream rather than with a status of its own.
func DockerAlreadyGone(result proc.ProcessResult) bool {
	said := strings.ToLower(result.TailText(5))
	return strings.Contains(said, "no builder") || strings.Contains(said, "not found") ||
		strings.Contains(said, "no such")
}

// DanglingVolumes is the volumes no container holds — the only ones this program will consider
// removing.
func (d *Docker) DanglingVolumes(ctx context.Context) []string {
	return dockerLines(d.run(ctx, dockerArgv.VolumeLsDanglingShort(), nil))
}

// RemoveVolume is `volume rm <name>`.
func (d *Docker) RemoveVolume(ctx context.Context, name string, out func(string)) proc.ProcessResult {
	words, err := dockerArgv.VolumeRm(name)
	return d.runArgv(ctx, words, err, 0, out)
}

// dockerLines is a command's output lines, trimmed, without blanks or the runner's `$ ` echo.
func dockerLines(result proc.ProcessResult) []string {
	// A COMMAND THAT FAILED LISTED NOTHING. Docker writes its refusal on the same stream the
	// runner captures, so without this a `service ls` on a daemon in no swarm answers one "name"
	// reading "This node is not a swarm manager" — and a sweep would try to remove it.
	out := []string{}
	if !result.OK() {
		return out
	}
	for _, line := range result.Captured {
		if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, "$ ") {
			out = append(out, strings.TrimSpace(line))
		}
	}
	return out
}

// dockerJavaSplit is Java's text.split("\\s+") on already-trimmed text: "" is one empty field.
func dockerJavaSplit(text string) []string {
	if text == "" {
		return []string{""}
	}
	return strings.Fields(text)
}
