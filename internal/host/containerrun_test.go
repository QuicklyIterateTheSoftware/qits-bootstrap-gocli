package host

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
)

// The docker run the host half composes. Every flag on it is there for a reason the boot fails
// without, so the argv is asserted whole: a flag dropped in a refactor is a bootstrap that gets
// further than it should before it breaks.

const (
	wrapperDir = "/home/dev/qits-qits"
	image      = "qits-bootstrap:0123456789ab"
)

func cfgOf(t *testing.T, env map[string]string) config.BootstrapConfig {
	t.Helper()
	c, err := config.FromEnv(env)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func planOf(c config.BootstrapConfig, environment map[string]string, wrapper string, wrapperOnHost bool,
	workDir, sources string, tty bool, args ...string) Plan {
	return Plan{Image: image, Wrapper: wrapper, WrapperOnHost: wrapperOnHost, WorkDir: workDir, Sources: sources,
		LogFile: filepath.Join(workDir, "qits-bootstrap-cli.log"), ProgressFile: filepath.Join(workDir, ".qits-bootstrap-progress.json"),
		User: "1000:1000", DockerGID: "988", TTY: tty, Config: c, Environment: environment, Args: args}
}

func plan(c config.BootstrapConfig, environment map[string]string, workDir, sources string, tty bool, args ...string) Plan {
	return planOf(c, environment, wrapperDir, true, workDir, sources, tty, args...)
}

func standard(t *testing.T) Plan {
	return plan(cfgOf(t, nil), nil, wrapperDir, wrapperDir+"/cli/qits-cli-bootstrap/.qits-bootstrap-src", true, "bootstrap")
}

func command(t *testing.T, p Plan) []string {
	t.Helper()
	argv, err := Command(p)
	if err != nil {
		t.Fatal(err)
	}
	return argv
}

func has(argv []string, word string) bool {
	for _, w := range argv {
		if w == word {
			return true
		}
	}
	return false
}

func hasSequence(argv []string, seq ...string) bool {
	for i := 0; i+len(seq) <= len(argv); i++ {
		if reflect.DeepEqual(argv[i:i+len(seq)], seq) {
			return true
		}
	}
	return false
}

func TestTheWholeCommand(t *testing.T) {
	want := []string{
		"docker", "run", "--rm", "--name", "qits-bootstrap-cli",
		"-it",
		"-v", "/var/run/docker.sock:/var/run/docker.sock",
		"--user", "1000:1000",
		"--group-add", "988",
		"-v", "/home/dev/qits-qits:/home/dev/qits-qits",
		"-w", "/home/dev/qits-qits",
		"-e", "HOME=/tmp",
		"-e", "TZ=" + ZoneID(),
		"-e", "QITS_IN_CONTAINER=1",
		"-e", "QITS_WRAPPER_DIR=/home/dev/qits-qits",
		"-e", "QITS_WEB_BIND=false",
		"-e", "QITS_WEB_HOST=0.0.0.0",
		"-e", "QITS_PROGRESS_FILE=/home/dev/qits-qits/.qits-bootstrap-progress.json",
		image, "bootstrap",
	}
	if got := command(t, standard(t)); !reflect.DeepEqual(got, want) {
		t.Errorf("\n got %q\nwant %q", got, want)
	}
}

// The host's docker login goes in read-only; without one there is no such mount (qits-4849).
func TestTheHostsDockerLoginIsMountedReadOnly(t *testing.T) {
	home := t.TempDir()
	login := filepath.Join(home, ".docker/config.json")
	mkdirs(t, filepath.Dir(login))
	write(t, login, "{}")

	argv := command(t, plan(cfgOf(t, nil), map[string]string{"HOME": home}, wrapperDir, wrapperDir+"/src", true, "bootstrap"))
	if !hasSequence(argv, "-v", login+":/run/qits/docker-config.json:ro") {
		t.Error(argv)
	}
}

func TestTheArgumentsAreRelayedVerbatim(t *testing.T) {
	argv := command(t, plan(cfgOf(t, nil), nil, wrapperDir, wrapperDir+"/.qits-bootstrap-src", true,
		"unwrap", "--with-data-volumes", "--dry-run"))
	at := len(argv) - 4
	if !reflect.DeepEqual(argv[at:], []string{image, "unwrap", "--with-data-volumes", "--dry-run"}) {
		t.Error(argv)
	}
}

func TestNoTerminalMeansNoTty(t *testing.T) {
	// A pipe or a CI job. `-it` there is docker's "the input device is not a TTY", and the display
	// falls back to plain lines by itself.
	if argv := command(t, plan(cfgOf(t, nil), nil, wrapperDir, wrapperDir+"/.qits-bootstrap-src", false, "bootstrap")); has(argv, "-it") {
		t.Error(argv)
	}
}

func TestSecretsAreHandedOverByNameAndNeverAsValues(t *testing.T) {
	environment := map[string]string{
		"QITS_PG_SUPERUSER_PASSWORD": "0123456789abcdef",
		// The other value a person gives after losing the state file (qits-5130).
		"QITS_IDP_CLIENT_PROD_QITS_BOOTSTRAP_SECRET": "fedcba9876543210",
		"QITS_PUSH_TOKEN": "local-dev",
		"PATH":            "/usr/bin",
	}
	argv := command(t, plan(cfgOf(t, nil), environment, wrapperDir, wrapperDir+"/.qits-bootstrap-src", true, "bootstrap"))
	if !hasSequence(argv, "-e", "QITS_PG_SUPERUSER_PASSWORD") || !has(argv, "QITS_PUSH_TOKEN") ||
		!hasSequence(argv, "-e", "QITS_IDP_CLIENT_PROD_QITS_BOOTSTRAP_SECRET") {
		t.Error(argv)
	}
	if line := strings.Join(argv, " "); strings.Contains(line, "0123456789abcdef") ||
		strings.Contains(line, "fedcba9876543210") {
		t.Error("a secret is on the command line")
	}
	// Only QITS_* travels; the container's own PATH is the image's.
	if has(argv, "PATH") {
		t.Error(argv)
	}
}

func TestWhatTheLauncherDecidesIsNotHandedThroughTwice(t *testing.T) {
	environment := map[string]string{"QITS_WRAPPER_DIR": "/somewhere/else", "QITS_WEB_HOST": "127.0.0.1"}
	argv := command(t, plan(cfgOf(t, nil), environment, wrapperDir, wrapperDir+"/.qits-bootstrap-src", true, "bootstrap"))
	// The wrapper was resolved on the host and is told, not re-derived: the walk up from the
	// working directory must not be what decides it inside a container.
	if !has(argv, "QITS_WRAPPER_DIR=/home/dev/qits-qits") || has(argv, "QITS_WRAPPER_DIR") || has(argv, "QITS_WEB_HOST") {
		t.Error(argv)
	}
}

func TestKeepItOffTheLanMovesToThePublish(t *testing.T) {
	// QITS_WEB_HOST answers who can reach the view. Inside a container that boundary is the
	// publish: the server binds every interface it has, and the host side is where 127.0.0.1 still
	// means loopback only.
	argv := command(t, plan(cfgOf(t, map[string]string{"QITS_WEB_HOST": "127.0.0.1"}), nil, wrapperDir,
		wrapperDir+"/.qits-bootstrap-src", true, "bootstrap"))
	if has(argv, "-p") || !has(argv, "QITS_WEB_HOST=0.0.0.0") {
		t.Error(argv)
	}
}

func TestWebOffPublishesNothing(t *testing.T) {
	argv := command(t, plan(cfgOf(t, map[string]string{"QITS_WEB": "false"}), nil, wrapperDir,
		wrapperDir+"/.qits-bootstrap-src", true, "bootstrap"))
	if has(argv, "-p") || !has(argv, "QITS_WEB_HOST=0.0.0.0") {
		t.Error(argv)
	}
	// The payload is told not to bind either: only the launcher knows which half may.
	if !has(argv, "QITS_WEB_BIND=false") || has(argv, "QITS_PROGRESS_FILE=/home/dev/qits-qits/.qits-bootstrap-progress.json") {
		t.Error(argv)
	}
}

func TestAMovedPortIsPublishedByTheSupervisorNotTheWorker(t *testing.T) {
	argv := command(t, plan(cfgOf(t, map[string]string{"QITS_WEB_PORT": "8481"}), nil, wrapperDir,
		wrapperDir+"/.qits-bootstrap-src", true, "bootstrap"))
	if has(argv, "-p") || has(argv, "8481:8481") {
		t.Error(argv)
	}
}

func TestWhatIsAlreadyInsideAMountIsNotASecondMount(t *testing.T) {
	// The ordinary shape: the working directory, the clones and the log all sit under the
	// wrapper, so one bind covers the lot.
	if got := Mounts(standard(t)); !reflect.DeepEqual(got, []string{wrapperDir}) {
		t.Error(got)
	}
}

func TestALinkedWorktreesGitDirectoriesAreMountedToo(t *testing.T) {
	// The wrapper checked out as a `git worktree`: its .git is a pointer file into the primary
	// checkout, as is every submodule's, and phase 4 clones the sources through them. Most point
	// under the primary's .git; a submodule with an embedded .git points beside it, and the
	// duplicates collapse.
	common := "/home/dev/primary/.git"
	embedded := "/home/dev/primary/services/qits-edge/.git"
	p := Plan{Image: image, Wrapper: wrapperDir, WrapperOnHost: true, GitDirs: []string{common, common, embedded},
		WorkDir: wrapperDir, Sources: wrapperDir + "/.qits-bootstrap-src", LogFile: wrapperDir + "/qits-bootstrap-cli.log",
		ProgressFile: wrapperDir + "/.qits-bootstrap-progress.json", User: "1000:1000", DockerGID: "988", TTY: true,
		Config: cfgOf(t, nil), Args: []string{"bootstrap"}}
	if got := Mounts(p); !reflect.DeepEqual(got, []string{common, embedded, wrapperDir}) {
		t.Error(got)
	}
}

func TestStateThatLivesOutsideTheWrapperIsMountedToo(t *testing.T) {
	// The clones on another disk. They have to mean the same path inside: the payload's build
	// contexts and `docker cp` sources are read by the CLIENT, in the container.
	got := Mounts(plan(cfgOf(t, nil), nil, wrapperDir, "/data/qits-src", true, "bootstrap"))
	if !reflect.DeepEqual(got, []string{"/data/qits-src", wrapperDir}) {
		t.Error(got)
	}
}

// cold is the cold start: a bare machine, a working directory, and no checkout anywhere.
func cold(t *testing.T) Plan {
	return planOf(cfgOf(t, nil), nil, "/home/dev/qits-qits", false, "/home/dev", "/home/dev/.qits-bootstrap-src", true, "bootstrap")
}

func TestAWrapperThatIsNotThereYetIsNotMounted(t *testing.T) {
	// Docker creates a missing bind source as a ROOT-owned directory, and the run is --user
	// <uid>:<gid> — so mounting it would hand the clone a mount point it cannot write. The working
	// directory covers it: the wrapper is cloned inside it, in the container, and the checkout
	// lands on the host as the user who typed the command.
	if got := Mounts(cold(t)); !reflect.DeepEqual(got, []string{"/home/dev"}) {
		t.Error(got)
	}
	if has(command(t, cold(t)), "/home/dev/qits-qits:/home/dev/qits-qits") {
		t.Error("the absent wrapper is mounted")
	}
}

func TestAColdStartIsStillToldWhereTheWrapperGoes(t *testing.T) {
	// The path is not mounted, but it is still the agreed one: the payload clones it there and the
	// walk up from the working directory must not be what decides it.
	argv := command(t, cold(t))
	if !has(argv, "QITS_WRAPPER_DIR=/home/dev/qits-qits") || !hasSequence(argv, "-w", "/home/dev") {
		t.Error(argv)
	}
}

func TestAWorkingDirectoryAboveTheWrapperSwallowsIt(t *testing.T) {
	// Running from outside the checkout with QITS_WRAPPER_DIR set. The working directory has to be
	// mounted whatever it is — it is where .env is read from, and a missing one would silently
	// configure the two halves differently — so the wrapper's own bind is redundant.
	got := Mounts(plan(cfgOf(t, nil), nil, "/home/dev", wrapperDir+"/.qits-bootstrap-src", true, "bootstrap"))
	if !reflect.DeepEqual(got, []string{"/home/dev"}) {
		t.Error(got)
	}
}

// The Android signing key's files are mounted where they are (qits-2397): the keystore and its
// password file to import, which a person keeps anywhere, or the directory a made key is written
// to.
func TestTheAndroidSigningKeyFilesAreMountedAtTheirOwnPaths(t *testing.T) {
	keys := t.TempDir()
	ks, pw := filepath.Join(keys, "release.p12"), filepath.Join(keys, "release.password")
	write(t, ks, "x")
	write(t, pw, "y")
	got := Mounts(plan(cfgOf(t, map[string]string{"QITS_ANDROID_SIGNING_KEY": ks, "QITS_ANDROID_SIGNING_KEY_PASSWORD_FILE": pw}),
		nil, wrapperDir, wrapperDir+"/.qits-bootstrap-src", true, "bootstrap"))
	sameSet(t, got, wrapperDir, ks, pw)

	out := filepath.Join(keys, "out")
	got = Mounts(plan(cfgOf(t, map[string]string{"QITS_ANDROID_SIGNING_KEY": "new", "QITS_ANDROID_SIGNING_KEY_OUT": out}),
		nil, wrapperDir, wrapperDir+"/.qits-bootstrap-src", true, "bootstrap"))
	sameSet(t, got, wrapperDir, out)
}

// A run told nothing mounts the keystore an earlier run imported, so it can import it again.
func TestTheRecordedSigningKeyIsMountedWhenNothingIsGiven(t *testing.T) {
	dir := t.TempDir()
	wrapper, keys := filepath.Join(dir, "qits-qits"), filepath.Join(dir, "keys")
	mkdirs(t, wrapper)
	mkdirs(t, keys)
	ks, pw := filepath.Join(keys, "release.p12"), filepath.Join(keys, "release.password")
	write(t, ks, "x")
	write(t, pw, "y")
	write(t, filepath.Join(wrapper, ".qits-bootstrap.env"), "ANDROID_SIGNING_KEY="+ks+"\nANDROID_SIGNING_KEY_PASSWORD_FILE="+pw+"\n")

	got := Mounts(planOf(cfgOf(t, nil), nil, wrapper, true, wrapper, wrapper+"/.qits-bootstrap-src", true, "bootstrap"))
	sameSet(t, got, wrapper, ks, pw)
}

func sameSet(t *testing.T, got []string, want ...string) {
	t.Helper()
	g := append([]string(nil), got...)
	w := append([]string(nil), want...)
	sort.Strings(g)
	sort.Strings(w)
	if !reflect.DeepEqual(g, w) {
		t.Errorf("got %v, want %v in any order", got, want)
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mkdirs(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}
