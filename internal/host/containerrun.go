package host

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-integrations-golib/docker"
)

// The `docker run` that starts the payload — as a value, so what the launcher is about to do can
// be read, logged and tested without a daemon.
//
// Every flag on it is load-bearing; the function below says which and why. Two rules shape the
// whole thing:
//
//   - Host paths are mounted at THEIR OWN PATH. A run's state — the wrapper's checkouts,
//     .qits-bootstrap.env, the clones, the generated compose file, the log — has to survive the
//     container, and every one of those places is named by a QITS_* value or derived from one.
//     Mounting each at the same absolute path inside means those values need no translation: the
//     host half passes them through and they mean the same file on both sides. There is one
//     configuration contract, and this is what keeps it one.
//   - No secret is ever a command-line argument. Environment variables are passed by NAME
//     (-e QITS_PG_SUPERUSER_PASSWORD), which tells docker to copy the value from the launcher's own
//     environment. The generated postgres passwords and client secrets therefore never reach this
//     argv, the screen or the log.

// Socket is the docker socket, mounted so the payload drives the HOST's daemon. Everything the
// bootstrap does is a docker command; without it the container is an empty process.
const Socket = "/var/run/docker.sock"

// ContainerName: one bootstrap at a time, and it is nameable — `docker logs qits-bootstrap-cli`
// works while it runs. A second run is already refused by the browser view's port, so a fixed name
// costs nothing and --rm takes it away again.
//
// The name is inside unwrap's own qits-* sweep on purpose — that phase excludes the container it
// is running in rather than relying on a name outside the pattern, so a person who starts this
// image by hand under any name is protected too.
const ContainerName = "qits-bootstrap-cli"

// Plan is what the launcher runs. Java: ContainerRun.Plan.
type Plan struct {
	// Image is the content-tagged payload image.
	Image string
	// Wrapper is the wrapper repository, resolved on the host — a path that may not exist yet.
	Wrapper string
	// WrapperOnHost is whether that path is already there. A cold start's wrapper is cloned by the
	// run itself, inside the container, and an absent path is NOT mounted: see Mounts.
	WrapperOnHost bool
	// GitDirs is the real git directories a wrapper checked out as a linked worktree points into —
	// places OUTSIDE the wrapper that every git command in the container reads through — and empty
	// for an ordinary checkout, whose .git the wrapper mount already covers.
	GitDirs []string
	// WorkDir is the directory the launcher was started in, which is where .env is and what every
	// relative QITS_* path resolves against.
	WorkDir string
	// Sources is QITS_SRC, resolved against WorkDir the way the payload will resolve it.
	Sources string
	// LogFile is QITS_LOG_FILE, resolved the same way.
	LogFile string
	// ProgressFile is the durable progress journal the worker writes and the supervisor serves.
	ProgressFile string
	// User is <uid>:<gid> of whoever started the launcher.
	User string
	// DockerGID is the docker socket's group.
	DockerGID string
	// TTY is whether the launcher has a terminal to hand on.
	TTY    bool
	Config config.BootstrapConfig
	// Environment is the launcher's own environment.
	Environment map[string]string
	// Args is this program's own arguments, relayed verbatim.
	Args []string
}

// Command is the docker run argv. Java: ContainerRun.command.
func Command(plan Plan) ([]string, error) {
	// The container is the run: `run --rm`. Nothing is left behind to inspect afterwards that the
	// log and the browser view do not already hold. Rendered by the golib's docker package
	// (qits-2212); the options below render in the order they are added.
	run := docker.HostRunRemovedSpec(plan.Image).Name(ContainerName)

	// A terminal, only when there is one to hand on. `-it` against a pipe is docker's "the input
	// device is not a TTY" and a stopped run, and without it the display factory finds no console
	// and draws plain lines — which is what a CI job wanted anyway. Detected, never assumed.
	//
	// TERM is left to docker, which sets `xterm`. Forwarding an exotic host TERM would only add a
	// way for the display to come out wrong.
	if plan.TTY {
		run.InteractiveTTY()
	}

	run.Volume(Socket + ":" + Socket)

	// AS THE PERSON WHO STARTED IT, not as root. Two things follow from it, and both are the
	// reason: the clones and the generated files under the wrapper stay the user's own rather than
	// arriving root-owned in their checkout, and git reads those checkouts without "detected
	// dubious ownership", which is what it says when the repository belongs to somebody else. The
	// socket's group is then not optional — a plain uid is in no groups inside the container, and
	// the socket is srw-rw---- root:docker.
	run.User(plan.User)
	run.GroupAdd(plan.DockerGID)

	for _, mount := range Mounts(plan) {
		run.Volume(mount + ":" + mount)
	}
	if login := DockerLoginFile(plan.Environment); login != "" {
		run.Volume(login + ":" + DockerLoginMounted + ":ro")
	}

	// The directory the launcher stood in, so .env is the same file, and so a relative QITS_SRC or
	// QITS_LOG_FILE resolves to the same place it would have on the host.
	run.Workdir(plan.WorkDir)

	for _, kv := range Environment(plan) {
		run.Env(kv[0], kv[1])
	}
	for _, name := range PassThrough(plan) {
		// By NAME: docker copies the value across, so a secret in the environment stays out of
		// this command line.
		run.EnvName(name)
	}

	// The worker publishes no port: see Publish.

	// NOT --network qits-net. The network may not exist yet on a cold machine, and the run's second
	// phase both creates it and attaches this container to it. Naming it here would fail the run
	// before that phase could.
	return docker.Argv{Binary: "docker"}.HostRun(run.Args(plan.Args...).Build())
}

// Mounts is the host paths that must mean the same thing inside, smallest set that covers them
// all.
//
// Bind-mounting host paths is right here and nowhere else in this program: the launcher runs on
// the host, so its paths are the daemon's. The payload's own `docker build` contexts and `docker
// cp` sources are read by the CLIENT and therefore resolve INSIDE the container — which is exactly
// why the ones below have to be mounted rather than assumed.
//
// Every path here exists before the run starts, and that is a rule rather than a coincidence.
// Docker creates a missing bind source itself, as a ROOT-owned directory — and this run is
// --user <uid>:<gid>, so what it would get is a mount it cannot write.
func Mounts(plan Plan) []string {
	var mounts []string
	// The checkouts the platform is built from, .qits-bootstrap.env — the generated secrets and the
	// postgres passwords, without which a re-bootstrap is locked out of its own platform — and
	// docker-compose.qits.yml, which the run WRITES here and unwrap reads back.
	//
	// ONLY WHEN IT IS ALREADY THERE. A cold start has no wrapper: the run clones it, in the
	// container, into the working directory — which is mounted just below, so the checkout lands on
	// the host and belongs to the user the run is. Mounting the absent path instead would have
	// docker create it as root, and the clone would fail on its own mount point.
	if plan.WrapperOnHost {
		mounts = addMount(mounts, plan.Wrapper)
	}
	// A linked worktree's real git directories. The wrapper's .git is then a pointer FILE, as is
	// every submodule's, and phase 4's clones read the sources through them — outside these mounts
	// they die with "not a git repository". Usually one directory after the dedup below; a
	// submodule with an embedded .git adds its own.
	for _, gitDir := range plan.GitDirs {
		mounts = addMount(mounts, gitDir)
	}
	// .env, and whatever a relative QITS_* path hangs off.
	mounts = addMount(mounts, plan.WorkDir)
	// The clones. A platform's worth of source: re-cloning it every run is not an option.
	mounts = addMount(mounts, plan.Sources)
	// The run log, by its directory — the file itself may not exist yet.
	if plan.LogFile != "" {
		mounts = addMount(mounts, filepath.Dir(plan.LogFile))
	}
	// The Android signing key's keystore and password file, or the directory a made key is written
	// to (qits-2397) — wherever the person keeps them, which is often outside all of the above.
	for _, path := range AndroidSigningKeyPaths(plan.Config, plan.Wrapper) {
		mounts = addMount(mounts, path)
	}
	sort.Strings(mounts)
	return mounts
}

// addMount keeps the set minimal: a path already inside another mount is not a second mount.
func addMount(mounts []string, candidate string) []string {
	if candidate == "" {
		return mounts
	}
	path := absolute(candidate)
	for _, existing := range mounts {
		if within(path, existing) {
			return mounts
		}
	}
	kept := mounts[:0]
	for _, existing := range mounts {
		if !within(existing, path) {
			kept = append(kept, existing)
		}
	}
	return append(kept, path)
}

// within is java.nio.file.Path.startsWith: by whole name elements, not by characters.
func within(path, parent string) bool {
	if path == parent || parent == "/" {
		return true
	}
	return strings.HasPrefix(path, parent+"/")
}

func absolute(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	return abs
}

// Environment is the values the launcher decides, as opposed to the ones it hands through, in
// the order they go on the command line. Each is a boundary that moved when the phases moved
// into a container.
func Environment(plan Plan) [][2]string {
	explicit := [][2]string{
		// A writable home. The docker CLI and buildx both keep state under it, and a uid with no
		// /etc/passwd entry has none.
		{"HOME", "/tmp"},
		// The host's clock, told to a container that has no /etc/localtime. Without it the log's
		// timestamps jump between the launcher's local time and the payload's UTC, and a wait line
		// says it gives up at a time that is not on the reader's clock. The zone's name is enough:
		// the Go binary carries no zone database of its own, so it reads the name against what the
		// image has (alpine's tzdata, when installed; UTC otherwise).
		{"TZ", ZoneID()},
		// "You are the payload": run the phases instead of launching a container to run them in.
		{"QITS_IN_CONTAINER", "1"},
		// WrapperDir walks up from the working directory when nothing says otherwise, and that walk
		// must not be what decides this inside a container. The launcher already resolved it on
		// the host; this is that answer, told rather than re-derived. On a cold start it is where
		// the wrapper WILL be — the run clones it there, and both halves have to mean the same path.
		{"QITS_WRAPPER_DIR", plan.Wrapper},
		// The durable supervisor owns the browser port. This worker only publishes its real state
		// through the shared file, so its failure cannot take the public view down with it.
		{"QITS_WEB_BIND", "false"},
		{"QITS_WEB_HOST", "0.0.0.0"},
	}
	if plan.Config.Web {
		explicit = append(explicit, [2]string{"QITS_PROGRESS_FILE", plan.ProgressFile})
	}
	return explicit
}

// PassThrough is every QITS_* the launcher was given, by name. The host half reads no QITS_*
// meaning of its own and re-interprets none of them: whatever configures a run on the host
// configures the same run in the container, and the values that live in .env rather than in the
// environment arrive by the working directory being the same directory.
func PassThrough(plan Plan) []string {
	decided := map[string]bool{}
	for _, kv := range Environment(plan) {
		decided[kv[0]] = true
	}
	var names []string
	for name := range plan.Environment {
		if strings.HasPrefix(name, "QITS_") && !decided[name] {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// Publish is the port the worker publishes: none. The independently restarted supervisor owns
// it.
func Publish(Plan) (string, bool) { return "", false }

// ZoneID is the host's zone name, which is what Java's ZoneId.systemDefault().getId() answered:
// $TZ when it is set, else what /etc/localtime links to under zoneinfo/, else UTC.
func ZoneID() string {
	if tz := strings.TrimPrefix(os.Getenv("TZ"), ":"); strings.TrimSpace(tz) != "" {
		return tz
	}
	if target, err := os.Readlink("/etc/localtime"); err == nil {
		if at := strings.LastIndex(target, "zoneinfo/"); at >= 0 {
			return target[at+len("zoneinfo/"):]
		}
	}
	return "UTC"
}
