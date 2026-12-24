package host

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// Where the payload image is built from. The rest of the host half needs a daemon; this one
// question does not, and it is the one a COLD machine answers differently: there is no wrapper
// until the run clones one, so the only checkout on the box is this CLI's own.

// cliCheckout is a checkout of this CLI, as the launcher recognises one: it has the Dockerfile.
func cliCheckout(t *testing.T, temp, at string) string {
	t.Helper()
	root := filepath.Join(temp, at)
	mkdirs(t, filepath.Join(root, "docker"))
	write(t, filepath.Join(root, Dockerfile), "FROM scratch\n")
	write(t, filepath.Join(root, "docker/cold-build.sh"), "#!/bin/sh\n")
	return root
}

func context0(t *testing.T, wrapper, from string) string {
	t.Helper()
	got, ok := ImageContext(wrapper, from)
	if !ok {
		return ""
	}
	return got
}

func TestTheWrappersOwnSubmoduleIsTheOrdinaryAnswer(t *testing.T) {
	temp := t.TempDir()
	mkdirs(t, filepath.Join(temp, "qits-qits"))
	cli := cliCheckout(t, temp, "qits-qits/components/qits-bootstrap/qits-bootstrap-gocli")
	if got := context0(t, filepath.Join(temp, "qits-qits"), temp); got != cli {
		t.Error(got)
	}
}

// Only the Go CLI's path and name are asked (port gap #5, qits-4295). A Java checkout also has a
// docker/Dockerfile.bootstrap, so asked, it would pass for a checkout and the Go payload build
// would then fail on it.
func TestOnlyTheGoCLIsPathAndNameAreAsked(t *testing.T) {
	if !reflect.DeepEqual(CLIPaths, []string{"components/qits-bootstrap/qits-bootstrap-gocli"}) {
		t.Error(CLIPaths)
	}
	if !reflect.DeepEqual(CLICheckouts, []string{"qits-bootstrap-gocli"}) {
		t.Error(CLICheckouts)
	}
}

// A wrapper that still holds the Java CLI's checkouts, in any layout it had, and not the Go one:
// none of them is the payload's context.
func TestTheJavaCLIsCheckoutsAreNeverTheContext(t *testing.T) {
	temp := t.TempDir()
	for _, java := range []string{"components/qits-bootstrap/qits-bootstrap-cli",
		"components/qits-bootstrap/qits-cli-bootstrap", "cli/qits-cli-bootstrap"} {
		cliCheckout(t, temp, "qits-qits/"+java)
	}
	if got, ok := ImageContext(filepath.Join(temp, "qits-qits"), temp); ok {
		t.Errorf("a Java checkout answered: %s", got)
	}
	// Beside them, the Go CLI's checkout is the answer.
	gocli := cliCheckout(t, temp, "qits-qits/components/qits-bootstrap/qits-bootstrap-gocli")
	if got := context0(t, filepath.Join(temp, "qits-qits"), temp); got != gocli {
		t.Error(got)
	}
}

func TestACloneOfThisCliAloneAnswersItOnAColdMachine(t *testing.T) {
	// bootstrap.sh: this repository is cloned, built and run, and the wrapper does not exist yet.
	// The wrapper path handed in is where the run WILL clone it.
	temp := t.TempDir()
	cli := cliCheckout(t, temp, "qits-bootstrap-gocli")
	if got := context0(t, filepath.Join(temp, "qits-qits"), cli); got != cli {
		t.Error(got)
	}
	// From a directory inside it, too: the walk goes up.
	deeper := filepath.Join(cli, "target")
	mkdirs(t, deeper)
	if got := context0(t, filepath.Join(temp, "qits-qits"), deeper); got != cli {
		t.Error(got)
	}
}

func TestACloneBesideTheWorkingDirectoryAnswersItToo(t *testing.T) {
	// The same cold clone, from a script that stepped back out of it so the wrapper is cloned
	// beside this CLI rather than inside it.
	temp := t.TempDir()
	cli := cliCheckout(t, temp, "work/qits-bootstrap-gocli")
	workDir := filepath.Join(temp, "work")
	if got := context0(t, filepath.Join(workDir, "qits-qits"), workDir); got != cli {
		t.Errorf("%s", got)
	}
	// A Java clone beside it is not asked.
	for _, name := range []string{"qits-cli-bootstrap", "qits-bootstrap-cli"} {
		other := t.TempDir()
		cliCheckout(t, other, "work/"+name)
		if got, ok := ImageContext(filepath.Join(other, "work", "qits-qits"), filepath.Join(other, "work")); ok {
			t.Errorf("%s answered: %s", name, got)
		}
	}
}

// QITS_ORG_URL reaches the payload build only when it is not the default org (port gap #27).
func TestThePayloadBuildTakesTheOrgOnlyWhenItIsNotTheDefault(t *testing.T) {
	if got := PayloadBuildArgs(cfgOf(t, nil)); got != nil {
		t.Errorf("default: %q", got)
	}
	if got := PayloadBuildArgs(cfgOf(t, map[string]string{"QITS_ORG_URL": config.ORGURL})); got != nil {
		t.Errorf("the default spelled out: %q", got)
	}
	got := PayloadBuildArgs(cfgOf(t, map[string]string{"QITS_ORG_URL": "https://git.example.org/qits"}))
	if !reflect.DeepEqual(got, []string{"QITS_ORG_URL=https://git.example.org/qits"}) {
		t.Errorf("another org: %q", got)
	}
}

func TestAnOrdinaryCheckoutHasNoLinkedGitDirectory(t *testing.T) {
	// .git is a directory inside the wrapper, so the wrapper's own mount covers it.
	wrapper := filepath.Join(t.TempDir(), "qits-qits")
	mkdirs(t, filepath.Join(wrapper, ".git"))
	if got, ok := LinkedGitDir(wrapper); ok {
		t.Error(got)
	}
}

func TestALinkedWorktreeResolvesToTheCommonGitDirectory(t *testing.T) {
	// The layout `git worktree add` leaves behind: a pointer file in the checkout, a slice under
	// <common>/worktrees/<name>, and `commondir` pointing back to the shared .git — which is the
	// answer, because the submodules' git directories live under its modules/.
	temp := t.TempDir()
	common := filepath.Join(temp, "primary/.git")
	slice := filepath.Join(common, "worktrees/qits-qits-swarm")
	mkdirs(t, slice)
	write(t, filepath.Join(slice, "commondir"), "../..\n")
	wrapper := filepath.Join(temp, "qits-qits-swarm")
	mkdirs(t, wrapper)
	write(t, filepath.Join(wrapper, ".git"), "gitdir: "+slice+"\n")

	if got, _ := LinkedGitDir(wrapper); got != common {
		t.Error(got)
	}
}

func TestAPointerWithoutACommondirStillMountsWhatItNames(t *testing.T) {
	// A submodule-style gitfile with no worktree bookkeeping: the target itself is the best
	// available answer rather than nothing.
	temp := t.TempDir()
	gitDir := filepath.Join(temp, "elsewhere/.git/modules/thing")
	mkdirs(t, gitDir)
	checkout := filepath.Join(temp, "thing")
	mkdirs(t, checkout)
	write(t, filepath.Join(checkout, ".git"), "gitdir: "+gitDir+"\n")

	if got, _ := LinkedGitDir(checkout); got != gitDir {
		t.Error(got)
	}
}

func worktreeOf(t *testing.T, temp, embeddedAt, subAt string) (wrapper, common, embedded string) {
	common = filepath.Join(temp, "primary/.git")
	wrapperSlice := filepath.Join(common, "worktrees/w")
	mkdirs(t, wrapperSlice)
	write(t, filepath.Join(wrapperSlice, "commondir"), "../..\n")
	embedded = filepath.Join(temp, "primary", embeddedAt, ".git")
	embeddedSlice := filepath.Join(embedded, "worktrees/w")
	mkdirs(t, embeddedSlice)
	write(t, filepath.Join(embeddedSlice, "commondir"), "../..\n")

	wrapper = filepath.Join(temp, "w")
	mkdirs(t, wrapper)
	write(t, filepath.Join(wrapper, ".git"), "gitdir: "+wrapperSlice+"\n")
	sub := filepath.Join(wrapper, subAt)
	mkdirs(t, sub)
	write(t, filepath.Join(sub, ".git"), "gitdir: "+embeddedSlice+"\n")
	return wrapper, common, embedded
}

func TestEverySubmodulesPointerIsResolvedNotOnlyTheWrappersOwn(t *testing.T) {
	// A worktree of a wrapper whose submodule carries an EMBEDDED .git: that submodule's slice
	// lives under the embedded directory, beside the primary's .git rather than in it.
	temp := t.TempDir()
	wrapper, common, embedded := worktreeOf(t, temp, "services/qits-edge", "services/qits-edge")
	// An ordinary submodule directory without a pointer file answers nothing.
	mkdirs(t, filepath.Join(wrapper, "services/qits-gateway"))

	if got := LinkedGitDirs(wrapper); !reflect.DeepEqual(got, []string{common, embedded}) {
		t.Error(got)
	}
}

func TestAWrapperWithUninitialisedSubmodulesIsNotOneAndSaysSoByFindingNothing(t *testing.T) {
	// The gitlink is there, the checkout is not, so there is no Dockerfile to build from. The
	// launcher's message then names every place it looked.
	temp := t.TempDir()
	mkdirs(t, filepath.Join(temp, "qits-qits/components/qits-bootstrap/qits-bootstrap-gocli"))
	if got, ok := ImageContext(filepath.Join(temp, "qits-qits"), temp); ok {
		t.Error(got)
	}
}

// A worktree of a COMPONENT-layout wrapper: its submodules sit three levels down. The walk used to
// stop at two, so every source clone inside the container would have died with "not a git
// repository" — the git directory the pointer names was never mounted.
func TestAComponentLayoutsSubmodulePointersAreResolvedThreeLevelsDown(t *testing.T) {
	temp := t.TempDir()
	wrapper, common, embedded := worktreeOf(t, temp, "components/qits-ci/qits-ci", "components/qits-ci/qits-ci")
	if got := LinkedGitDirs(wrapper); !reflect.DeepEqual(got, []string{common, embedded}) {
		t.Error(got)
	}
}

// --- the launch itself, on a fake daemon (no Java counterpart: the Java launch needed one) ------

type fakeDocker struct {
	reachable bool
	images    map[string]bool
	volumes   map[string]bool
	names     []string
	runs      [][]string
	built     []string
	buildArgs [][]string
	removed   []string
}

func (f *fakeDocker) DaemonReachable(context.Context) bool { return f.reachable }
func (f *fakeDocker) SwarmState(context.Context) string    { return "active" }
func (f *fakeDocker) RootDir(context.Context) string       { return "" }
func (f *fakeDocker) ImageExists(_ context.Context, ref string) bool {
	return f.images[ref]
}
func (f *fakeDocker) VolumeExists(_ context.Context, name string) bool { return f.volumes[name] }
func (f *fakeDocker) BuildOnHostDaemon(_ context.Context, tag, _, _ string, buildArgs []string,
	_ func(string)) proc.ProcessResult {
	f.built = append(f.built, tag)
	f.buildArgs = append(f.buildArgs, buildArgs)
	return proctest.OK()
}
func (f *fakeDocker) SocketGroupID(context.Context) string { return "988" }
func (f *fakeDocker) AllNames(context.Context) []string    { return f.names }
func (f *fakeDocker) RemoveContainer(_ context.Context, name string, _ func(string)) proc.ProcessResult {
	f.removed = append(f.removed, name)
	return proctest.OK()
}
func (f *fakeDocker) Run(_ context.Context, cmd *proc.Cmd, _ func(string)) proc.ProcessResult {
	f.runs = append(f.runs, cmd.Argv())
	return proctest.OK()
}

func TestTheLauncherBuildsStartsTheSupervisorAndRelaysThePayloadsExitCode(t *testing.T) {
	temp := t.TempDir()
	wrapper := filepath.Join(temp, "qits-qits")
	mkdirs(t, filepath.Join(wrapper, "components/qits-bootstrap"))
	write(t, filepath.Join(wrapper, ".gitmodules"), "")
	cli := filepath.Join(wrapper, "components/qits-bootstrap/qits-bootstrap-gocli")
	for _, dir := range []string{"docker", "cmd", "internal"} {
		mkdirs(t, filepath.Join(cli, dir))
	}
	for _, file := range []string{Dockerfile, "docker/cold-build.sh", "go.mod", "go.sum", "cmd/main.go", "internal/x.go"} {
		write(t, filepath.Join(cli, file), file)
	}
	fake := &fakeDocker{reachable: true, images: map[string]bool{}, names: []string{Supervisor}}
	var payload []string
	l := &Launcher{
		WorkDir: wrapper, Environment: map[string]string{"QITS_PUSH_TOKEN": "x"}, CPUs: 8,
		Docker: func(proc.Runner) Docker { return fake },
		Exec: func(_ context.Context, argv []string) (int, error) {
			payload = argv
			return 1, nil
		},
		IsTerminal: func() bool { return false },
	}
	cfg := cfgOf(t, map[string]string{"QITS_WRAPPER_DIR": wrapper, "QITS_LOG_FILE": filepath.Join(temp, "logs/run.log")})

	var out bytes.Buffer
	exit, err := l.Run(context.Background(), cfg, []string{"unwrap", "--dry-run"}, false, &out)
	if err != nil || exit != 1 {
		t.Fatalf("exit %d, %v\n%s", exit, err, out.String())
	}
	image, _ := PayloadReference(cli)
	if !reflect.DeepEqual(fake.built, []string{image}) || !reflect.DeepEqual(fake.removed, []string{Supervisor}) {
		t.Errorf("built %v, removed %v", fake.built, fake.removed)
	}
	// The default org passes no build argument.
	if len(fake.buildArgs) != 1 || fake.buildArgs[0] != nil {
		t.Errorf("build args %q", fake.buildArgs)
	}
	progress := filepath.Join(wrapper, ".qits-bootstrap-progress.json")
	user := strings.TrimSpace(runOut(t, "id", "-u")) + ":" + strings.TrimSpace(runOut(t, "id", "-g"))
	wantSupervisor := []string{"docker", "run", "-d", "--name", Supervisor, "--restart", "unless-stopped",
		"--user", user, "-v", wrapper + ":" + wrapper, "-w", wrapper,
		"-e", "QITS_WEB_BIND=true", "-e", "QITS_WEB_HOST=0.0.0.0",
		image, "progress-supervisor", "--state", progress}
	if len(fake.runs) != 1 || !reflect.DeepEqual(fake.runs[0], wantSupervisor) {
		t.Errorf("\n got %q\nwant %q", fake.runs, wantSupervisor)
	}
	if !hasSequence(payload, image, "unwrap", "--dry-run") || !has(payload, "QITS_PUSH_TOKEN") ||
		!hasSequence(payload, "-v", filepath.Join(temp, "logs")+":"+filepath.Join(temp, "logs")) {
		t.Error(payload)
	}
	for _, line := range []string{"docker daemon: reachable", "swarm: active", "wrapper: " + wrapper,
		"payload built from: " + cli, "payload image: " + image + " — building it from " + cli,
		"browser view: served by the bootstrap edge (durable supervisor)", "$ docker run --rm --name qits-bootstrap-cli"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("%q lacks %q", out.String(), line)
		}
	}
	if _, err := os.Stat(progress); err != nil {
		t.Error("the progress journal was not seeded")
	}
}

func TestANoDaemonRunStopsAtOnce(t *testing.T) {
	temp := t.TempDir()
	l := &Launcher{WorkDir: temp, Docker: func(proc.Runner) Docker { return &fakeDocker{} },
		Exec: func(context.Context, []string) (int, error) { t.Fatal("the payload ran"); return 0, nil }}
	var out bytes.Buffer
	exit, err := l.Run(context.Background(), cfgOf(t, map[string]string{"QITS_LOG_FILE": filepath.Join(temp, "run.log")}), nil, true, &out)
	if err != nil || exit != 2 || out.String() != "cannot reach a docker daemon — is it running?\n" {
		t.Errorf("exit %d, %v, %q", exit, err, out.String())
	}
}

func runOut(t *testing.T, argv ...string) string {
	t.Helper()
	result := proc.NewProcessRunner(nil).Run(context.Background(), proc.NewCmd(argv...), nil)
	if !result.OK() {
		t.Fatal(result.Out())
	}
	return result.Out()
}
