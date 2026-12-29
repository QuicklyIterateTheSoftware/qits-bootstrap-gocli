package phases

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// The git host's template (qits-githost-goservice, internal/wrapper/template/project) and the real files,
// each with a part of its comments.
const (
	projectFilesTemplate = `# This project's own declaration.

# Whether this project's services are deployed once per environment.
supports_environments: true

# Where the names under this project's subdomain come from.
names:
  # The deployer: the names of this project's deployed services.
  - application: qits-deployments-goservice
    path: /deployments/api/names
`
	projectFilesNodes = `supports_environments: false
names:
  - application: qits-deployments-goservice
    path: /deployments/api/names
  # The names of the nodes.
  - application: nodes-control
    path: /nodes/api/names
`
	projectFilesQits = `supports_environments: false
front_desk:
  lifecycle: ALWAYS_ON
  delivery: { enabled: true }
names:
  - application: qits-deployments-goservice
    path: /deployments/api/names
`
)

func TestProjectFileTakesWhatTheNamesDependOnAndNothingElse(t *testing.T) {
	const deployer = "names:\n  - application: qits-deployments-goservice\n    path: /deployments/api/names\n"
	for _, test := range []struct{ name, held, real, want string }{
		{"the template, for nodes", projectFilesTemplate, projectFilesNodes,
			strings.Replace(projectFilesTemplate, ": true", ": false", 1) +
				"  # The names of the nodes.\n  - application: nodes-control\n    path: /nodes/api/names\n"},
		{"the template, for qits: no desk", projectFilesTemplate, projectFilesQits,
			strings.Replace(projectFilesTemplate, ": true", ": false", 1)},
		{"the real one", projectFilesNodes, projectFilesNodes, projectFilesNodes},
		{"no file", "", projectFilesQits, "supports_environments: false\n" + deployer},
		{"only comments", "# nothing\n", "supports_environments: true\n", "# nothing\n"},
		{"a person's own settings stay", "front_desk:\n  lifecycle: ON_DEMAND\nnames:\n  - application: mine\n    path: /a\n",
			projectFilesQits, "front_desk:\n  lifecycle: ON_DEMAND\nnames:\n  - application: mine\n    path: /a\n" +
				strings.TrimPrefix(deployer, "names:\n") + "supports_environments: false\n"},
	} {
		got, environments, err := pipelineProjectFileWith(test.held, test.real)
		if err != nil || environments != strings.Contains(test.real, "environments: true") {
			t.Errorf("%s: %v %v", test.name, environments, err)
		}
		// The encoder drops an empty line here and there.
		if strings.ReplaceAll(got, "\n\n", "\n") != strings.ReplaceAll(test.want, "\n\n", "\n") {
			t.Errorf("%s:\n%s\nwanted:\n%s", test.name, got, test.want)
		}
		if again, _, err := pipelineProjectFileWith(got, test.real); err != nil || again != got {
			t.Errorf("%s: a second time changes it: %v\n%s", test.name, err, again)
		}
	}
	for _, broken := range [][2]string{{"a: [", projectFilesNodes}, {"- a", projectFilesNodes},
		{projectFilesTemplate, "supports_environments: perhaps"}} {
		if _, _, err := pipelineProjectFileWith(broken[0], broken[1]); err == nil {
			t.Errorf("%q with %q was taken", broken[0], broken[1])
		}
	}
}

// projectFilesWorld is the git host with the wrappers that qits-projects made, the real wrappers, and the
// deployer's table: what it learned from the wrappers' files.
type projectFilesWorld struct {
	t      *testing.T
	temp   string
	silent bool // no event reaches the deployer
	log    string
}

func newProjectFilesWorld(t *testing.T) *projectFilesWorld {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git on PATH")
	}
	w := &projectFilesWorld{t: t, temp: t.TempDir()}
	seedPreRepository(t, filepath.Join(w.temp, "qits-qits"), map[string]string{PipelineProjectFile: projectFilesQits})
	seedPreRepository(t, filepath.Join(w.temp, "src", "nodes-nodes"), map[string]string{PipelineProjectFile: projectFilesNodes})
	for _, slug := range []string{"qits", "nodes"} {
		seedPreRepository(t, w.wrapper(slug), map[string]string{PipelineProjectFile: projectFilesTemplate, "README.md": "kept"})
		seedPreGit(t, w.wrapper(slug), "config", "receive.advertisePushOptions", "true")
		seedPreGit(t, w.wrapper(slug), "config", "receive.denyCurrentBranch", "ignore")
	}
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url."+filepath.Join(w.temp, "host")+"/.insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", "http://prod-qits-githost-goservice:8080/git/")
	return w
}

func (w *projectFilesWorld) wrapper(slug string) string {
	return filepath.Join(w.temp, "host", slug, model.WrapperOf(slug))
}

func (w *projectFilesWorld) git(slug string, arguments ...string) string {
	w.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", w.wrapper(slug)}, arguments...)...).CombinedOutput()
	if err != nil {
		w.t.Fatalf("git %v: %v\n%s", arguments, err, out)
	}
	return strings.TrimSpace(string(out))
}

// projectFilesTable is the deployer's pd_project.
type projectFilesTable struct{ w *projectFilesWorld }

func (projectFilesTable) PgExec(context.Context, string) error { return nil }
func (projectFilesTable) Close(context.Context) error          { return nil }
func (p projectFilesTable) PgQuery(_ context.Context, sql string, args ...any) ([][]string, error) {
	if !strings.Contains(sql, "select supports_environments::text from pd_project") {
		p.w.t.Errorf("asked %s", sql)
	}
	if p.w.silent || strings.Contains(p.w.git(args[0].(string), "show", "main:"+PipelineProjectFile), "environments: true") {
		return [][]string{{"true"}}, nil
	}
	return [][]string{{"false"}}, nil
}

func (w *projectFilesWorld) run() (*recorder, error) {
	w.t.Helper()
	b := testBoot(w.t, map[string]string{"QITS_DOMAIN": "example.org", "QITS_ENV_NAME": "prod", "QITS_PUSH_TOKEN": "push-secret",
		"QITS_POLL_INTERVAL": "PT0.001S", "QITS_EDGE_READY_TIMEOUT": "PT0.1S"}, nil, pipelineCommissioning(apitest.New()))
	file := filepath.Join(w.t.TempDir(), "git.log")
	log, err := proc.OpenRunLog(file)
	if err != nil {
		w.t.Fatal(err)
	}
	real := newBootWith(b.Config, log, proc.NewProcessRunner(log), pipelineCommissioning(apitest.New()))
	real.State.WrapperDir, real.State.SrcDir = filepath.Join(w.temp, "qits-qits"), filepath.Join(w.temp, "src")
	real.State.BootstrapClientID, real.State.BootstrapSecret = "prod-qits-bootstrap", "boot"
	real.connectPostgres = func(context.Context, string, string, string) (bootPostgres, error) { return projectFilesTable{w}, nil }
	pc := &recorder{}
	err = newPipelinePhases(real).projectFiles().Action(context.Background(), pc)
	_ = log.Close()
	written, _ := os.ReadFile(file)
	w.log = string(written) + strings.Join(pc.logs, "\n")
	return pc, err
}

// A new platform's wrappers, and a second run.
func TestProjectFilesGivesTheNewWrappersTheirRealSettings(t *testing.T) {
	w := newProjectFilesWorld(t)
	for i, note := range []string{"2 of 2 changed", "0 of 2 changed"} {
		pc, err := w.run()
		if err != nil {
			t.Fatal(err)
		}
		if pc.notes[len(pc.notes)-1] != note {
			t.Errorf("run %d: %v", i, pc.notes)
		}
		for _, secret := range []string{"publish-token", "push-secret"} {
			if strings.Contains(w.log, secret) {
				t.Errorf("the log has %s", secret)
			}
		}
	}
	for slug, has := range map[string][]string{"qits": {"environments: false"}, "nodes": {"environments: false", "/nodes/api/names"}} {
		text := w.git(slug, "show", "main:"+PipelineProjectFile)
		for _, part := range has {
			if !strings.Contains(text, part) {
				t.Errorf("%s has no %s:\n%s", slug, part, text)
			}
		}
		if subject := w.git(slug, "log", "-1", "--format=%s", "main"); !strings.HasPrefix(subject, "chore(platform): the names") {
			t.Errorf("%s: %s", slug, subject)
		}
		if strings.Contains(text, "front_desk") || w.git(slug, "rev-list", "--count", "main") != "2" ||
			w.git(slug, "show", "main:README.md") != "kept" {
			t.Errorf("%s:\n%s", slug, text)
		}
	}
}

// The deployer has the old answer until the event reaches it. The run waits, says for what, and a rerun
// goes on without another commit.
func TestProjectFilesWaitsUntilTheDeployerKnows(t *testing.T) {
	w := newProjectFilesWorld(t)
	w.silent = true
	_, err := w.run()
	pipelineTestEdgeContains(t, err, "qits-deployments to know the "+PipelineProjectFile+" of the project qits",
		"it still has supports_environments: true, and the file says false", "docker service logs qits_prod-qits-projects-goservice")
	w.silent = false
	if _, err := w.run(); err != nil {
		t.Fatal(err)
	}
	if got := w.git("qits", "rev-list", "--count", "main"); got != "2" {
		t.Errorf("%s commits", got)
	}
}

// Without the real wrapper, nothing is guessed.
func TestProjectFilesStopsWithoutTheRealWrapper(t *testing.T) {
	w := newProjectFilesWorld(t)
	if err := os.RemoveAll(filepath.Join(w.temp, "src")); err != nil {
		t.Fatal(err)
	}
	_, err := w.run()
	pipelineTestEdgeContains(t, err, "nodes-nodes has no "+PipelineProjectFile)
	if got := w.git("nodes", "rev-list", "--count", "main"); got != "1" {
		t.Errorf("%s commits", got)
	}
}
