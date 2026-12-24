package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/ui"
	"qits.wohlben.eu/qits-integrations-golib/docker"
)

// The host half: the same program, started outside a container, putting itself inside one.
//
// Every phase runs in a container, and this is how it gets there. The phases dial the platform at
// its wire aliases — on qits-net, and for every `exposure: private` application on qits-private,
// the only network the deployer puts one on (qits-2811) — which resolve for members of those
// networks and for nobody else, so there is no host-addressed mode to fall back to — a run that
// stayed on the host would fail on its first poll. The network phase joins the payload container
// to both. This half therefore has exactly three jobs: check what only the host can check, build
// the payload image, and run it.
//
// It grows no configuration of its own. It reads the same BootstrapConfig the phases read, and it
// hands the environment through rather than interpreting it: the working directory inside the
// container is the one the launcher stood in, so .env is the same file, and the paths a QITS_*
// value names are mounted where they already are. One binary, one contract.
//
// The exit code is the payload's, unchanged: 2 a phase failed, 1 a deployment never landed, 0
// clean. `docker run` propagates it, so all this half does is not swallow it.

// Supervisor is the durable progress supervisor's container.
const Supervisor = "qits-bootstrap-progress"

// CLIPaths is where this CLI sits inside the wrapper, and therefore where the image is built from.
// The list is what the failure message names, too.
//
// One path, the Go CLI's own (qits-4295). The Java CLI's checkouts used to be on it, newest first
// with this one — components/qits-bootstrap/qits-bootstrap-cli, the older
// components/qits-bootstrap/qits-cli-bootstrap and the archetype layout's cli/qits-cli-bootstrap —
// because a wrapper that did not hold the Go CLI yet could still build the Java payload. It cannot:
// a Java checkout has a docker/Dockerfile.bootstrap too, so it passed for a checkout here, and the
// Go payload build then failed on it ("not a qits-bootstrap-gocli checkout", payload.go). The Java
// CLI is retired and archived, so a wrapper that holds no Go CLI is answered by the cold-clone
// places of ImageContext or by the failure message, never by the Java tree.
var CLIPaths = []string{"components/qits-bootstrap/qits-bootstrap-gocli"}

// CLICheckouts is this CLI's own repository name, which is what a clone of it is called. A cold
// machine clones the repository beside the working directory, so what the directory is called is
// whatever GitHub served the clone under. Only the Go CLI's name, for the reason CLIPaths gives.
var CLICheckouts = []string{"qits-bootstrap-gocli"}

// submoduleDepth: the walk is DEPTH-BOUNDED rather than depth-fixed, and that is the layout flip's
// doing. It used to look exactly two levels down, which was every submodule of the archetype
// layout (<archetype>/<repo>) and none of the component one (components/<component>/<repo>) — a
// worktree of a reorganised wrapper would have mounted the wrapper's own git directory and no
// submodule's, and every source clone inside the container would have died with "not a git
// repository". Both depths are walked now, and a directory with no pointer file answers nothing
// and costs nothing.
const submoduleDepth = 3

// Launcher is HostLauncher with its outside world as fields, so a test can stand in for the
// daemon and the process table. NewLauncher fills them with the real ones.
type Launcher struct {
	// WorkDir is the directory the launcher stands in.
	WorkDir string
	// Environment is the launcher's own environment.
	Environment map[string]string
	// CPUs is this machine's processor count.
	CPUs int
	// Docker asks the host's daemon through runner.
	Docker func(runner proc.Runner) Docker
	// Exec runs the payload with this process's own terminal and answers its exit code.
	Exec func(ctx context.Context, argv []string) (int, error)
	// IsTerminal is the same test the display factory uses, asked on this side.
	IsTerminal func() bool
}

// NewLauncher is the launcher on this process's working directory, environment and daemon.
func NewLauncher() (*Launcher, error) {
	workDir, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	return &Launcher{
		WorkDir:     filepath.Clean(workDir),
		Environment: environ(),
		CPUs:        runtime.NumCPU(),
		Docker:      func(runner proc.Runner) Docker { return platform.NewDocker(runner) },
		Exec:        execInherited,
		IsTerminal:  ui.IsTerminal,
	}, nil
}

func environ() map[string]string {
	out := map[string]string{}
	for _, kv := range os.Environ() {
		if eq := strings.IndexByte(kv, '='); eq > 0 {
			out[kv[:eq]] = kv[eq+1:]
		}
	}
	return out
}

// execInherited is NOT through ProcessRunner: the payload owns the terminal. Its streams are
// inherited so the live display has a real tty to repaint, and so the exit code arrives
// unaltered.
func execInherited(ctx context.Context, argv []string) (int, error) {
	payload := exec.CommandContext(ctx, argv[0], argv[1:]...)
	payload.Stdin, payload.Stdout, payload.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := payload.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	if err != nil {
		return 0, err
	}
	return 0, nil
}

// Run is preflight, build, run, relay. args is this program's own arguments, passed on
// unchanged; bootstrap is whether the run brings a platform up, so the host has to be fit for
// one. Java: HostLauncher.run.
func (l *Launcher) Run(ctx context.Context, cfg config.BootstrapConfig, args []string, bootstrap bool, out io.Writer) (int, error) {
	say := func(line string) { fmt.Fprintln(out, line) }
	workDir := l.WorkDir
	var argv []string

	// The log is opened and closed here so the payload, which appends to the same file, has it to
	// itself while it runs. It is created by the user who started the launcher, which is also who
	// the container runs as, so the two writers are one owner.
	exit, err := func() (int, error) {
		log, err := proc.OpenRunLog(resolve(workDir, cfg.LogFile))
		if err != nil {
			return 0, err
		}
		defer log.Close()
		log.Section("launch " + strings.Join(args, " "))
		runner := proc.NewProcessRunner(log)
		d := l.Docker(runner)

		// What only the host can answer. The compose plugin, git and stty are not checked here:
		// they are in the image, and the payload's own preflight checks the ones it will use.
		if !d.DaemonReachable(ctx) {
			say("cannot reach a docker daemon — is it running?")
			return 2, nil
		}
		say("docker daemon: reachable")
		// Reported here, repaired inside: the payload's preflight initialises an INACTIVE daemon
		// and refuses every other state that is not an active manager. This line stays because it
		// is the state the run started from, printed before anything changes it.
		say("swarm: " + d.SwarmState(ctx))
		ReportIPv6Loopback(cfg, out)

		// A wrapper that is not here yet is a COLD START, not a failure: the run clones it, inside
		// the container, into the working directory. This half only has to agree with the payload
		// about where that is, and to keep the mount set honest about it.
		wrapper := config.ResolveWrapperOrClone(cfg.WrapperDir, workDir)
		wrapperOnHost := isDir(wrapper.Path)
		say("wrapper: " + wrapper.Path + "  (" + wrapper.How + ")")
		var gitDirs []string
		if wrapperOnHost {
			gitDirs = LinkedGitDirs(wrapper.Path)
		}
		if len(gitDirs) > 0 {
			say(fmt.Sprintf("wrapper is a linked worktree — mounting the git directories it points into (%d)", len(gitDirs)))
		}
		if !wrapperOnHost && !within(wrapper.Path, workDir) {
			// Only the working directory and the paths below it are mounted, so a clone anywhere
			// else would live in the container and die with it — a bootstrap that "worked" and
			// left nothing to rerun from.
			say("the wrapper " + wrapper.Path + " does not exist and is outside " + workDir +
				", which is the only place a run can create it. Clone " + config.WrapperRepo +
				" there by hand, or unset QITS_WRAPPER_DIR (--wrapper-dir) and let the run clone it" +
				" into the working directory")
			return 2, nil
		}

		if bootstrap {
			free, err := FreeBytes(d.RootDir(ctx))
			if err != nil {
				return 0, err
			}
			fit, err := HostFit(ctx, cfg, wrapper.Path, "/", l.CPUs, free, d, out)
			if err != nil {
				return 0, err
			}
			if !fit {
				return 2, nil
			}
		}

		buildContext, found := ImageContext(wrapper.Path, workDir)
		if !found {
			say("no bootstrap CLI checkout to build the payload image from — looked in " +
				strings.Join(joinAll(wrapper.Path, CLIPaths), " and ") + ", at and above " + workDir +
				", and in " + strings.Join(joinAll(workDir, CLICheckouts), " and ") +
				". Run this from inside a checkout of this CLI, or from a wrapper whose submodules are " +
				"initialised (git submodule update --init)")
			return 2, nil
		}
		say("payload built from: " + buildContext)

		image, err := PayloadReference(buildContext)
		if err != nil {
			return 0, err
		}
		if !buildIfMissing(ctx, d, image, buildContext, PayloadBuildArgs(cfg), say) {
			return 2, nil
		}

		// Resolved against the working directory here exactly as the payload will resolve them
		// inside, because the working directory is the same one. Created before the run so docker
		// does not create the mount point itself, which it would do as root.
		sources := resolve(workDir, cfg.Src)
		if err := os.MkdirAll(sources, 0o755); err != nil {
			return 0, err
		}
		logFile := resolve(workDir, cfg.LogFile)
		// The signing key's out directory too, for the same reason: docker would make it as root,
		// and the run could not write the key into it.
		for _, path := range AndroidSigningKeyPaths(cfg, wrapper.Path) {
			if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
				if err := os.MkdirAll(path, 0o755); err != nil {
					return 0, err
				}
			}
		}
		progressFile := resolve(workDir, ".qits-bootstrap-progress.json")
		if err := os.WriteFile(progressFile, []byte(ui.NewBootState(cfg.TailLines).SnapshotJSON()), 0o644); err != nil {
			return 0, err
		}

		user, err := whoami(ctx, runner)
		if err != nil {
			return 0, err
		}
		if cfg.Web && !startSupervisor(ctx, d, image, workDir, progressFile, user, say) {
			return 2, nil
		}

		argv, err = Command(Plan{
			Image: image, Wrapper: wrapper.Path, WrapperOnHost: wrapperOnHost, GitDirs: gitDirs,
			WorkDir: workDir, Sources: sources, LogFile: logFile, ProgressFile: progressFile,
			User: user, DockerGID: d.SocketGroupID(ctx),
			// The same test the display factory uses to pick a display, asked on this side: the
			// two must not disagree about whether there is a terminal.
			TTY:    l.IsTerminal(),
			Config: cfg, Environment: l.Environment, Args: args,
		})
		if err != nil {
			return 0, err
		}
		log.Line("$ " + strings.Join(argv, " "))
		return -1, nil
	}()
	if err != nil || exit != -1 {
		return exit, err
	}

	say("$ " + strings.Join(argv, " "))
	return l.Exec(ctx, argv)
}

func resolve(workDir, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(workDir, path)
}

func joinAll(dir string, names []string) []string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = filepath.Join(dir, name)
	}
	return out
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// HostFit is HostChecks, all of them, before anything is built. False when one refused.
func HostFit(ctx context.Context, cfg config.BootstrapConfig, wrapper, root string, cpus int, freeBytes int64, d Docker,
	out io.Writer) (bool, error) {
	refusals := HostRefusals(root, cpus)
	key, err := KeyRefusal(ctx, cfg, wrapper, d)
	if err != nil {
		return false, err
	}
	if key != "" {
		refusals = append(refusals, key)
	}
	lost, err := LostStateRefusal(ctx, cfg, wrapper, d)
	if err != nil {
		return false, err
	}
	if lost != "" {
		refusals = append(refusals, lost)
	}
	for _, refusal := range refusals {
		fmt.Fprintln(out, "refused: "+refusal)
	}
	if len(refusals) > 0 {
		return false, nil
	}
	for _, warning := range Warnings(cfg, wrapper, freeBytes) {
		fmt.Fprintln(out, "warning: "+warning)
	}
	return true, nil
}

// AndroidSigningKeyPaths is the Android signing key's files, for the payload to read and write at
// their own paths (qits-2397): the keystore and its password file to import — the ones given, or
// the ones an earlier run recorded in .qits-bootstrap.env — or the directory `new` writes to.
// None when nothing was asked, or when the answer does not parse: the command has already refused
// a bad option, and a bad recorded path is the phase's to name.
func AndroidSigningKeyPaths(cfg config.BootstrapConfig, wrapper string) []string {
	recorded := platform.NewBootstrapState(filepath.Join(wrapper, platform.BootstrapStateFileName))
	if err := recorded.Read(); err != nil {
		return nil
	}
	key, err := config.AskedAndroidSigningKey(cfg, recorded)
	if err != nil {
		return nil
	}
	var paths []string
	for _, path := range key.Mounts() {
		if path != "" {
			paths = append(paths, path)
		}
	}
	return paths
}

func startSupervisor(ctx context.Context, d Docker, image, workDir, state, user string, say func(string)) bool {
	for _, name := range d.AllNames(ctx) {
		if name == Supervisor {
			d.RemoveContainer(ctx, Supervisor, say)
			break
		}
	}
	words, err := platform.DockerHostRunArgv(docker.HostRunDetachedSpec(Supervisor, image).
		Restart("unless-stopped").
		User(user).
		Volume(workDir+":"+workDir).
		Workdir(workDir).
		Env("QITS_WEB_BIND", "true").
		Env("QITS_WEB_HOST", "0.0.0.0").
		Args("progress-supervisor", "--state", state).
		Build())
	var result proc.ProcessResult
	if err != nil {
		say("!! " + err.Error())
		result = proc.ProcessResult{ExitCode: 2}
	} else {
		result = d.Run(ctx, proc.CmdOf(words), say)
	}
	if !result.OK() {
		say(fmt.Sprintf("the bootstrap progress supervisor did not start (exit %d)", result.ExitCode))
		return false
	}
	say("browser view: served by the bootstrap edge (durable supervisor)")
	return true
}

// ReportIPv6Loopback: the IPv6 loopback landmine has ONE owner, and it is not this half any more.
//
// The edge's port has to reject a v6 connection on the host's loopback or every client that
// reaches the platform by a *.localhost name hangs; this launcher used to install that rule itself
// and warn when it could not, which meant a plain-user start got a warning and a root start got a
// rule, for the same machine. The ipv6-loopback PHASE installs it now, through the docker daemon
// and in the host's own namespaces, so it lands whoever started the run — see
// SeedPhases.ipv6Loopback for why the reset matters and why it is unconditional. This says so
// once, and the phase says the rest.
func ReportIPv6Loopback(cfg config.BootstrapConfig, out io.Writer) {
	fmt.Fprintf(out, "ipv6 loopback: the ipv6-loopback phase installs the reject for [::1]:%d through the daemon "+
		"(it does not survive a reboot, so every run installs it)\n", cfg.Port)
}

// LinkedGitDirs is the real git directories of a wrapper checked out as a LINKED WORKTREE, which
// live outside it. An ordinary clone keeps .git inside the wrapper and the wrapper's own mount
// covers everything; a worktree keeps pointer FILES instead — one for the wrapper, one per
// submodule — and every git command in the container, the source clones above all, dies with "not
// a git repository" unless the directories they point into are mounted too.
//
// Most submodules point under the primary checkout's own .git (at modules/<name>/worktrees/…), so
// the wrapper's answer covers them and the mount set's dedup collapses the rest. Not all of them:
// a submodule that carries an EMBEDDED .git directory keeps its worktree slice under that, beside
// the primary's — which is why every submodule is asked rather than only the wrapper.
func LinkedGitDirs(wrapper string) []string {
	var dirs []string
	collectLinkedGitDirs(wrapper, submoduleDepth, &dirs)
	return dirs
}

func collectLinkedGitDirs(dir string, depth int, into *[]string) {
	if gitDir, ok := LinkedGitDir(dir); ok {
		*into = append(*into, gitDir)
	}
	if depth <= 0 {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		// preflight's own message is the better one when the wrapper cannot be read
		return
	}
	var children []string
	for _, entry := range entries {
		child := filepath.Join(dir, entry.Name())
		// The git directory itself is bookkeeping, never a checkout, and walking into it would
		// find every submodule's slice a second time.
		if isDir(child) && entry.Name() != ".git" {
			children = append(children, child)
		}
	}
	sort.Strings(children)
	for _, child := range children {
		collectLinkedGitDirs(child, depth-1, into)
	}
}

// LinkedGitDir is where a checkout's .git pointer file leads: the COMMON git directory when the
// bookkeeping names one, else the pointer's target itself. False for an ordinary checkout, whose
// .git is a directory in place.
func LinkedGitDir(checkout string) (string, bool) {
	pointer := filepath.Join(checkout, ".git")
	info, err := os.Stat(pointer)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	data, err := os.ReadFile(pointer)
	if err != nil {
		return "", false
	}
	content := strings.TrimSpace(string(data))
	if !strings.HasPrefix(content, "gitdir:") {
		return "", false
	}
	gitDir := resolve(checkout, strings.TrimSpace(strings.TrimPrefix(content, "gitdir:")))
	// A linked worktree's slice is <common>/worktrees/<name>, and `commondir` inside it points back
	// to the shared .git. Without the file, the pointer's target is all there is to mount.
	commonDir := filepath.Join(gitDir, "commondir")
	if info, err := os.Stat(commonDir); err == nil && info.Mode().IsRegular() {
		if common, err := os.ReadFile(commonDir); err == nil {
			gitDir = resolve(gitDir, strings.TrimSpace(string(common)))
		}
		// unreadable: the slice still covers the wrapper's own refs
	}
	return gitDir, true
}

// ImageContext is the build context for the payload image, which is a checkout of this CLI — the
// one thing the image is made of.
//
// Three places, in order, and each is a machine the bootstrap is actually started on:
//
//  1. the wrapper's own submodule of this CLI, at any of CLIPaths — the ordinary run, from inside
//     the checkout;
//  2. at or above the working directory — a clone of this CLI alone, which is all a COLD machine
//     has: a person clones this repository and runs its bootstrap.sh, and there is no wrapper
//     until the run itself clones one;
//  3. <working directory>/<one of CLICheckouts> — the same cold clone, started from the directory
//     above it so the wrapper lands beside it rather than inside it.
//
// The marker is the Dockerfile, not the directory name: a checkout is what has one, whatever
// anyone called the directory.
func ImageContext(wrapper, from string) (string, bool) {
	start := absolute(from)
	for _, cliPath := range CLIPaths {
		if inWrapper := filepath.Join(wrapper, cliPath); isCLICheckout(inWrapper) {
			return inWrapper, true
		}
	}
	for candidate := start; ; candidate = filepath.Dir(candidate) {
		if isCLICheckout(candidate) {
			return candidate, true
		}
		if filepath.Dir(candidate) == candidate {
			break
		}
	}
	for _, checkout := range CLICheckouts {
		if beside := filepath.Join(start, checkout); isCLICheckout(beside) {
			return beside, true
		}
	}
	return "", false
}

func isCLICheckout(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, Dockerfile))
	return err == nil && info.Mode().IsRegular()
}

// buildIfMissing: the image is addressed by its content, so "already built" is the ordinary answer
// and the whole point — a bootstrap that built its payload every time would spend minutes before
// its first phase.
func buildIfMissing(ctx context.Context, d Docker, image, buildContext string, buildArgs []string,
	say func(string)) bool {
	if d.ImageExists(ctx, image) {
		say("payload image: " + image + " (built already)")
		return true
	}
	say("payload image: " + image + " — building it from " + buildContext)
	// ON THE HOST DAEMON'S OWN BUILDER, deliberately. Every other build of this program goes
	// through the platform's buildkitd — but this one makes the container the phases run in, so it
	// happens before any phase and therefore before any buildkitd exists. Plain `docker build` is
	// enough: the image's build resolves nothing from the platform's servers.
	built := d.BuildOnHostDaemon(ctx, image, filepath.Join(buildContext, Dockerfile), buildContext, buildArgs, say)
	if !built.OK() {
		say(fmt.Sprintf("the payload image did not build (exit %d)", built.ExitCode))
		return false
	}
	return true
}

// PayloadBuildArgs is the --build-arg pairs of the payload build (port gap #27): QITS_ORG_URL, and
// only when it is not the default org. docker/cold-build.sh, inside the build stage, clones
// qits-integrations-golib from that org; a `docker build` hands a RUN no variable of the caller's
// own, so without the argument a non-default org still cloned the library from GitHub. Left out
// for the default, so a default run's argv is what it always was; the script's own default is the
// same org.
//
// The value lands in the build stage's history on this host, never in the payload stage, which
// copies only the binary. It is the org URL, which carries no credential: git asks the host's own
// credential helper, so a token never belongs in QITS_ORG_URL.
func PayloadBuildArgs(cfg config.BootstrapConfig) []string {
	if cfg.OrgURL == "" || cfg.OrgURL == config.ORGURL {
		return nil
	}
	return []string{"QITS_ORG_URL=" + cfg.OrgURL}
}

// whoami is who started this. Shelled, as the Java one was; the alternative — the owner of a file
// it creates — is the directory's group on a setgid directory rather than the process's.
func whoami(ctx context.Context, runner proc.Runner) (string, error) {
	uid := runner.Run(ctx, proc.NewCmd("id", "-u"), nil)
	gid := runner.Run(ctx, proc.NewCmd("id", "-g"), nil)
	if !uid.OK() || !gid.OK() {
		return "", fmt.Errorf("cannot read this user's uid and gid, so the container cannot be run as them: %s %s",
			uid.TailText(1), gid.TailText(1))
	}
	return uid.Trimmed() + ":" + gid.Trimmed(), nil
}
