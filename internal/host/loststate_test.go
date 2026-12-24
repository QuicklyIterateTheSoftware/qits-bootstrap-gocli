package host

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// The volumes of an earlier bootstrap without its state file (qits-5130).

const (
	keptVolume  = "qits-oci-postgresql-private-data"
	oldPassword = "0123456789abcdef0123456789abcdef"
)

func aHostWithKeptVolumes(t *testing.T) *fitHost {
	h := aFitHost(t)
	h.volumes = map[string]bool{keptVolume: true}
	return h
}

func missing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s is there: %v", path, err)
	}
}

func TestKeptDatabasesWithoutTheirPasswordAreRefusedWithTheWaysOut(t *testing.T) {
	h := aHostWithKeptVolumes(t)
	stateFile := filepath.Join(h.wrapper, platform.BootstrapStateFileName)
	if h.fit(anotherEstate(t), 8, plenty) {
		t.Fatal("fit")
	}
	saidAll(t, h.said, "refused: ", "the volume "+keptVolume, stateFile, "three ways out",
		"QITS_WRAPPER_DIR", "QITS_PG_SUPERUSER_PASSWORD", "QITS_IDP_CLIENT_PROD_QITS_BOOTSTRAP_SECRET",
		"LOCALHOST_TARGET_ID=", "docker-compose.qits.yml", "unwrap --with-data-volumes",
		"deletes the platform's data")
	missing(t, h.wrapper)

	// The file alone is no answer: an Android key can be recorded without a password.
	mkdirs(t, h.wrapper)
	write(t, stateFile, "A=b\n")
	if h.fit(anotherEstate(t), 8, plenty) {
		t.Error("a state file without the password is fit")
	}
	if text, err := os.ReadFile(stateFile); err != nil || string(text) != "A=b\n" {
		t.Errorf("the state file changed: %q %v", text, err)
	}
}

func TestTheLostPasswordIsNamedBesideTheOtherReasons(t *testing.T) {
	h := aHostWithKeptVolumes(t)
	if h.fit(anotherEstate(t), 2, plenty) {
		t.Error("fit")
	}
	if n := strings.Count(h.said, "refused: "); n != 2 {
		t.Errorf("%d refusals in %q", n, h.said)
	}
}

func TestARunThatCanOpenTheDatabasesOrHasNoneIsNotRefused(t *testing.T) {
	other := map[string]string{"QITS_ORG_URL": "https://git.example/acme"}
	given := map[string]string{"QITS_ORG_URL": "https://git.example/acme", "QITS_PG_SUPERUSER_PASSWORD": oldPassword}
	for _, c := range []struct {
		name     string
		volumes  map[string]bool
		recorded string
		env      map[string]string
	}{
		{"a first boot", map[string]bool{"qits-maven-seed": true}, "", other},
		{"a rerun that has the password", map[string]bool{keptVolume: true}, "PG_SUPERUSER_PASSWORD=" + oldPassword + "\n", other},
		{"a run that is given it", map[string]bool{keptVolume: true}, "", given},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := aFitHost(t)
			h.volumes = c.volumes
			if c.recorded != "" {
				mkdirs(t, h.wrapper)
				write(t, filepath.Join(h.wrapper, platform.BootstrapStateFileName), c.recorded)
			}
			if !h.fit(cfgOf(t, c.env), 8, plenty) || h.said != "" {
				t.Error(h.said)
			}
		})
	}
}

// The refused bootstrap ends before the payload image is built and leaves nothing; the same host's
// unwrap runs, because it is one of the ways out.
func TestARefusedBootstrapLeavesNothingAndUnwrapStillRuns(t *testing.T) {
	temp := t.TempDir()
	cli := filepath.Join(temp, CLICheckouts[0])
	for _, dir := range []string{"docker", "cmd", "internal"} {
		mkdirs(t, filepath.Join(cli, dir))
	}
	for _, file := range []string{Dockerfile, "docker/cold-build.sh", "go.mod", "go.sum", "cmd/main.go", "internal/x.go"} {
		write(t, filepath.Join(cli, file), file)
	}
	fake := &fakeDocker{reachable: true, volumes: map[string]bool{keptVolume: true}, names: []string{Supervisor}}
	payloads := 0
	l := &Launcher{WorkDir: temp, CPUs: 8, Docker: func(proc.Runner) Docker { return fake },
		Exec:       func(context.Context, []string) (int, error) { payloads++; return 0, nil },
		IsTerminal: func() bool { return false }}
	cfg := cfgOf(t, map[string]string{"QITS_ORG_URL": "https://git.example/acme",
		"QITS_LOG_FILE": filepath.Join(temp, "run.log")})

	var out bytes.Buffer
	exit, err := l.Run(context.Background(), cfg, nil, true, &out)
	if err != nil || exit != 2 {
		t.Fatalf("exit %d, %v", exit, err)
	}
	saidAll(t, out.String(), "refused: the volume "+keptVolume)
	if len(fake.built)+len(fake.runs)+len(fake.removed)+payloads != 0 {
		t.Errorf("built %v, ran %v, removed %v, %d payloads", fake.built, fake.runs, fake.removed, payloads)
	}
	entries, err := os.ReadDir(temp)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		// The CLI's own checkout and the run log, and nothing else.
		if entry.Name() != CLICheckouts[0] && entry.Name() != "run.log" {
			t.Errorf("left behind: %s", entry.Name())
		}
	}

	out.Reset()
	if exit, err := l.Run(context.Background(), cfg, []string{"unwrap"}, false, &out); err != nil || exit != 0 ||
		payloads != 1 || strings.Contains(out.String(), "refused: ") {
		t.Errorf("unwrap: exit %d, %v, %d payloads\n%s", exit, err, payloads, out.String())
	}
}
