package phases

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// What the sources phase clones out of a wrapper that still declares the retired Java runner and
// out of one that does not any more (qits-4858), from real git repositories. Java: SourcesTest.

const seedPreRelease = "2026.1223.101"

var seedPreJavaRunner = []string{"qits-system-runner-daemon", "qits-runner-javalib"}

// seedPreWrapper is a wrapper checkout with every submodule checked out, and a boot on the real
// runner that has cloned nothing.
func seedPreWrapper(t *testing.T, javaRunner bool) *Boot {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git on PATH")
	}
	temp := t.TempDir()
	log := testRunLog(t)
	b := newBootWith(testConfig(t, map[string]string{"QITS_DOMAIN": "example.org",
		"QITS_PUBLIC_IP": "203.0.113.7"}), log, proc.NewProcessRunner(log), api.NewHTTP())
	b.State.WrapperDir = filepath.Join(temp, "wrapper")
	b.State.SrcDir = filepath.Join(temp, "src")
	for _, dir := range []string{b.State.WrapperDir, b.State.SrcDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	seedPreSubmodule(t, b, "qits-bootstrap-cli", map[string]string{"a": "a"})
	seedPreSubmodule(t, b, "qits-landing-app", map[string]string{"a": "a"})
	seedPreSubmodule(t, b, "qits-projects-goservice", map[string]string{
		"go.mod": "module qits.example.com/qits-projects-goservice\n"})
	// Those of other projects, which no .gitmodules declares (qits-5767).
	for _, repository := range []string{"nodes-control-goservice", "public-ingress-golib", "nodes-nodes"} {
		seedPreRepository(t, filepath.Join(b.State.WrapperDir, "services", repository), map[string]string{"a": "a"})
	}
	if javaRunner {
		seedPreSubmodule(t, b, seedPreJavaRunner[0], map[string]string{"pom.xml": "<project><properties>" +
			"<qits.runner.version>" + seedPreRelease + "</qits.runner.version></properties></project>\n"})
		seedPreSubmodule(t, b, seedPreJavaRunner[1], map[string]string{".config/qits/release.yml": "archetype: javalib\n" +
			"artifacts:\n  - { type: maven, name: \"eu.wohlben.qits:qits-runner-protocol\" }\n"})
		seedPreSubmodule(t, b, "qits-system-goservice", map[string]string{"a": "a"})
		seedPreSubmodule(t, b, "qits-system-runner-godaemon", map[string]string{"a": "a"})
		seedPreSubmodule(t, b, "qits-system-golib", map[string]string{"a": "a"})
	}
	return b
}

func seedPreSubmodule(t *testing.T, b *Boot, repository string, files map[string]string) {
	t.Helper()
	path := "components/" + repository + "/" + repository
	modules := filepath.Join(b.State.WrapperDir, ".gitmodules")
	existing, _ := os.ReadFile(modules)
	if err := os.WriteFile(modules, append(existing, []byte("[submodule \""+repository+"\"]\n\tpath = "+path+
		"\n\turl = ../"+repository+".git\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	seedPreRepository(t, filepath.Join(b.State.WrapperDir, path), files)
}

func seedPreRepository(t *testing.T, repo string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		file := filepath.Join(repo, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, arguments := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."},
		{"-c", "user.name=t", "-c", "user.email=t@example.org", "commit", "-qm", "x"}, {"tag", seedPreRelease}} {
		seedPreGit(t, repo, arguments...)
	}
}

func seedPreGit(t *testing.T, repo string, arguments ...string) {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", repo}, arguments...)...)
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", arguments, err, out)
	}
}

// theRetiredJavaRunnerIsNotClonedWhetherTheWrapperDeclaresItOrNot: the same platform before the
// archive and after it. Before, the two are declared, checked out and pin releases of each other,
// which is what made a repository a replay of the train.
func TestSourcesTheRetiredJavaRunnerIsNotClonedWhetherTheWrapperDeclaresItOrNot(t *testing.T) {
	for _, declared := range []bool{true, false} {
		b := seedPreWrapper(t, declared)
		if err := newSeedPhases(b).sources().Action(context.Background(), &recorder{}); err != nil {
			t.Fatalf("declared=%v: %v", declared, err)
		}
		entries, err := os.ReadDir(b.State.SrcDir)
		if err != nil {
			t.Fatal(err)
		}
		var cloned []string
		for _, entry := range entries {
			cloned = append(cloned, entry.Name())
		}
		sort.Strings(cloned)
		if want := "nodes-control-goservice nodes-nodes public-ingress-golib qits-bootstrap-gocli qits-landing-app qits-projects-goservice"; strings.Join(cloned, " ") != want {
			t.Errorf("declared=%v: cloned %v", declared, cloned)
		}
		e, err := b.Estate(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		repos := e.Repos()
		sort.Strings(repos)
		if strings.Join(repos, " ") != "nodes-control projects-goservice" {
			t.Errorf("declared=%v: repos %v", declared, repos)
		}
	}
}

// A workspace image whose base is from before qits-4393 carries the Java qits, which nothing builds
// any more (qits-5049). sources refuses it, not the build of the base an hour later.
func TestSourcesAWorkspaceBaseWithTheJavaQitsStopsTheBootBeforeAnythingIsBuilt(t *testing.T) {
	const browser = "ARG BROWSER_BASE=registry.qits.${QITS_DOMAIN}/" + SeedBrowserBaseImage + ":" + seedPreRelease + "\n"
	for _, test := range []struct {
		name, base string
		refused    bool
	}{
		{"the Java qits", browser, true},
		{"the qits of an image", browser + "ARG QITS_CLI_IMAGE=registry.qits.${QITS_DOMAIN}/" + SeedCliImage +
			":" + seedPreRelease + "\n", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			b := seedPreWrapper(t, false)
			seedPreSubmodule(t, b, "qits-workspaces-goservice", map[string]string{SeedGoWorkspaceImageFile: "ARG WORKSPACE_IMAGE=registry.qits.${QITS_DOMAIN}/qits/workspace:" + seedPreRelease + "\n"})
			seedPreSubmodule(t, b, "qits-workspace-godaemon", map[string]string{SeedWorkspaceDockerfile: "ARG WORKSPACE_BASE=registry.qits.${QITS_DOMAIN}/qits/workspace-base:" + seedPreRelease + "\n"})
			seedPreSubmodule(t, b, "qits-workspace-oci", map[string]string{"Dockerfile": test.base})

			err := newSeedPhases(b).sources().Action(context.Background(), &recorder{})
			if !test.refused {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			seedWsRefused(t, err, "qits-workspace-oci@"+seedPreRelease+" has no `ARG QITS_CLI_IMAGE`",
				"retired Java qits")
		})
	}
}
