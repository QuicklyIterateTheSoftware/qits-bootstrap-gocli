package phases

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// git-repos against the git host's by-name answers (qits-4954; Java: PipelinePhasesTest's
// GITHOST, repositoryRow, githost, reposBoot and the four cases after them).

const (
	pipelineTestReposGithost          = "http://prod-qits-githost-goservice:8080"
	pipelineTestReposNoSuchRepository = `{"error":"no-such-repository"}`
	pipelineTestReposAdopt            = "POST " + pipelineTestReposGithost + "/githost/api/projects/qits/repositories/adopt"
)

// pipelineTestReposRow is the git host's by-name answer: the row alone, without the id beside it
// that is to go.
func pipelineTestReposRow(id, name, projectSlug string) string {
	return `{"repository":{"id":"` + id + `","name":"` + name + `","projectSlug":"` + projectSlug + `"}}`
}

func pipelineTestReposByName(repo string) string {
	return "GET " + pipelineTestReposGithost + "/githost/api/projects/" + pipelineTestReposProject(repo) + "/repositories/" + repo
}

// pipelineTestReposProject is the project that the git host holds a repository under (qits-5767).
func pipelineTestReposProject(repo string) string {
	if repo == "nodes-control-goservice" {
		return "nodes"
	}
	return "qits"
}

func pipelineTestReposRegistered(status int, body string) (string, bool, error) {
	return pipelineRegisteredStorageID(api.Response{Status: status, Body: body}, "qits", "qits-ci-service")
}

// WHAT A PROJECT AND A NAME RESOLVE TO AT THE GIT HOST — the read git-repos makes before it decides
// not to create a repository. Only the git host's own word is a no: any other answer read as one
// would make a repository a second time.
func TestPipelineOnlyTheGitHostsOwnWordSaysARepositoryIsNotThere(t *testing.T) {
	if id, ok, err := pipelineTestReposRegistered(200, pipelineTestReposRow("s-1", "qits-ci-service", "qits")); err != nil || !ok || id != "s-1" {
		t.Errorf("the row: %q %v %v", id, ok, err)
	}
	if id, ok, err := pipelineTestReposRegistered(404, pipelineTestReposNoSuchRepository); err != nil || ok || id != "" {
		t.Errorf("no such repository: %q %v %v", id, ok, err)
	}
	for _, status := range []int{0, 401, 403, 404, 500, 503} {
		_, _, err := pipelineTestReposRegistered(status, "no route")
		if err == nil || !strings.Contains(err.Error(), "whether the project qits has a repository qits-ci-service") {
			t.Errorf("%d: %v", status, err)
		}
	}
	if _, _, err := pipelineTestReposRegistered(404, `{"error":"no-such-project"}`); err == nil ||
		!strings.Contains(err.Error(), "no-such-project") {
		t.Errorf("no such project: %v", err)
	}
	for _, unreadable := range []string{"", "{}", "<html>", `{"repositoryId":"s-1"}`,
		`{"repository":{"id":"s-1","name":null,"projectSlug":"qits"}}`,
		`{"repository":{"id":"s-1","name":"qits-ci-service"}}`,
		pipelineTestReposRow("", "qits-ci-service", "qits"),
		pipelineTestReposRow("s-1", "qits-ci-service", "another")} {
		_, _, err := pipelineTestReposRegistered(200, unreadable)
		if err == nil || !strings.Contains(err.Error(), "does not name one of that project") {
			t.Errorf("%s: %v", unreadable, err)
		}
	}
}

// pipelineTestReposGithostOf is a git host that holds every repository of the estate,
// qits-projects-goservice apart, which answers system.
func pipelineTestReposGithostOf(t *testing.T, system api.Response) *apitest.Canned {
	http := apitest.New().Answer("GET "+pipelineTestReposGithost+"/githost/q/health/ready", 200, "")
	for _, name := range pipelineEstate(t).Repos() {
		repo := model.Repo(name)
		http.Answer(pipelineTestReposByName(repo), 200, pipelineTestReposRow("s-"+repo, repo, pipelineTestReposProject(repo)))
	}
	http.Answer(pipelineTestReposByName("qits-projects-goservice"), system.Status, system.Body)
	return http
}

// pipelineTestReposBoot is a boot at git-repos, over the state file an earlier run left.
func pipelineTestReposBoot(t *testing.T, http *apitest.Canned, stateFile string) (*Boot, string) {
	t.Helper()
	b, temp := pipelineTestEnvDeployBoot(t, pipelineTestEnvDeployDocker(nil), http, nil)
	file := filepath.Join(temp, platform.BootstrapStateFileName)
	if err := os.WriteFile(file, []byte(stateFile), 0o600); err != nil {
		t.Fatal(err)
	}
	b.deriveEstateFrom(pipelineFixture())
	b.State.RepositoriesRegistered = false
	clear(b.State.RepositoryIDs)
	recorded := platform.NewBootstrapState(file)
	if err := recorded.Read(); err != nil {
		t.Fatal(err)
	}
	if id, ok := recorded.RepositoryID("qits-projects-goservice"); ok {
		b.State.RepositoryIDs["qits-projects-goservice"] = id
	}
	return b, temp
}

func pipelineTestReposWrites(http *apitest.Canned) []string {
	var writes []string
	for _, call := range http.Calls {
		if !strings.HasPrefix(call, "GET ") && !strings.HasPrefix(call, "FORM ") {
			writes = append(writes, call)
		}
	}
	return writes
}

// A RUN THAT STOPPED BETWEEN RECORDING AN ID AND REGISTERING IT GOES ON WITH THAT ID, out of the
// file it left: the bare is asked for at the recorded id and registered under the project's slug.
// What the git host holds already is not created again.
func TestPipelineAnInterruptedRunGoesOnWithTheStorageIdItRecorded(t *testing.T) {
	put := "PUT " + pipelineTestReposGithost + "/git/" + pipelineTestEnvStorageID
	http := pipelineTestReposGithostOf(t, api.Response{Status: 404, Body: pipelineTestReposNoSuchRepository}).
		Answer(put, 200, "{}").Answer(pipelineTestReposAdopt, 200, "{}")
	b, temp := pipelineTestReposBoot(t, http, "REPO_ID_QITS_PROJECTS_GOSERVICE="+pipelineTestEnvStorageID+"\n")

	if err := newPipelinePhases(b).gitRepositories().Action(context.Background(), &recorder{}); err != nil {
		t.Fatal(err)
	}

	if got := pipelineTestReposWrites(http); !slices.Equal(got, []string{put, pipelineTestReposAdopt}) {
		t.Errorf("writes %v", got)
	}
	if got := http.Bodies[pipelineTestReposAdopt]; got != `{"repositoryId":"`+pipelineTestEnvStorageID+
		`","name":"qits-projects-goservice"}` {
		t.Errorf("adopt body %s", got)
	}
	if got := b.GitURL(model.NodesControl); got != pipelineTestReposGithost+"/git/nodes/nodes-control-goservice" {
		t.Errorf("git url %s", got)
	}
	if got := b.GitURL(model.Projects); got != pipelineTestReposGithost+"/git/qits/qits-projects-goservice" {
		t.Errorf("git url %s", got)
	}
	state := pipelineTestEnvRecordedState(t, temp)
	if !strings.Contains(state, "REPO_ID_QITS_PROJECTS_GOSERVICE="+pipelineTestEnvStorageID) ||
		!strings.Contains(state, "REPO_ID_QITS_EVENTS_GOSERVICE=s-qits-events-goservice") {
		t.Errorf("recorded %s", state)
	}
}

// The git host's row wins over an older file, and nothing is created.
func TestPipelineARerunTakesOverWhatTheGitHostHolds(t *testing.T) {
	http := pipelineTestReposGithostOf(t, api.Response{Status: 200,
		Body: pipelineTestReposRow("s-held", "qits-projects-goservice", "qits")})
	b, temp := pipelineTestReposBoot(t, http, "REPO_ID_QITS_PROJECTS_GOSERVICE="+pipelineTestEnvStorageID+"\n")

	if err := newPipelinePhases(b).gitRepositories().Action(context.Background(), &recorder{}); err != nil {
		t.Fatal(err)
	}

	for _, call := range http.Calls {
		if strings.HasPrefix(call, "PUT ") || strings.HasPrefix(call, "POST ") {
			t.Errorf("wrote %s", call)
		}
	}
	if got := b.StorageID(model.Projects); got != "s-held" {
		t.Errorf("storage id %s", got)
	}
	if state := pipelineTestEnvRecordedState(t, temp); !strings.Contains(state, "REPO_ID_QITS_PROJECTS_GOSERVICE=s-held") {
		t.Errorf("recorded %s", state)
	}
}

// A git host that does not say is asked again by the next run; nothing is created or recorded.
func TestPipelineAGitHostThatDoesNotSayStopsTheBootBeforeAnythingIsCreated(t *testing.T) {
	for _, unsaid := range []api.Response{{Status: 503}, {Status: 200, Body: "{}"}} {
		http := pipelineTestReposGithostOf(t, unsaid)
		b, temp := pipelineTestReposBoot(t, http, "")

		err := newPipelinePhases(b).gitRepositories().Action(context.Background(), &recorder{})
		if err == nil || !strings.Contains(err.Error(), "qits-projects-goservice") {
			t.Errorf("%d %q: error %v", unsaid.Status, unsaid.Body, err)
		}
		for _, call := range http.Calls {
			if strings.HasPrefix(call, "PUT ") || strings.HasPrefix(call, "POST ") {
				t.Errorf("%d %q: wrote %s", unsaid.Status, unsaid.Body, call)
			}
		}
		if state := pipelineTestEnvRecordedState(t, temp); strings.Contains(state, "REPO_ID_QITS_PROJECTS_GOSERVICE") {
			t.Errorf("%d %q: recorded %s", unsaid.Status, unsaid.Body, state)
		}
	}
}

// A name another bare got meanwhile stops the run: the recorded id is not the one behind it.
func TestPipelineANameThatBelongsToAnotherBareStopsTheBoot(t *testing.T) {
	http := pipelineTestReposGithostOf(t, api.Response{Status: 500}).
		Answer("PUT "+pipelineTestReposGithost+"/git/"+pipelineTestEnvStorageID, 201, "{}").
		Answer(pipelineTestReposAdopt, 409, `{"error":"name-taken"}`)
	http.AnswerWith(pipelineTestReposByName("qits-projects-goservice"), func() api.Response {
		if slices.Contains(http.Calls, pipelineTestReposAdopt) {
			return api.Response{Status: 200, Body: pipelineTestReposRow("s-other", "qits-projects-goservice", "qits")}
		}
		return api.Response{Status: 404, Body: pipelineTestReposNoSuchRepository}
	})
	b, _ := pipelineTestReposBoot(t, http, "REPO_ID_QITS_PROJECTS_GOSERVICE="+pipelineTestEnvStorageID+"\n")

	err := newPipelinePhases(b).gitRepositories().Action(context.Background(), &recorder{})
	if err == nil || !strings.Contains(err.Error(), "name-taken") || !strings.Contains(err.Error(), "/git/s-other") {
		t.Errorf("error %v", err)
	}
	if b.State.RepositoriesRegistered {
		t.Error("registered")
	}
}

// Without the slug git-repos asks the git host for nothing: every address holds it.
func TestPipelineGitRepositoriesStopsWithoutTheProjectsSlug(t *testing.T) {
	http := pipelineTestReposGithostOf(t, api.Response{Status: 404, Body: pipelineTestReposNoSuchRepository})
	b, _ := pipelineTestReposBoot(t, http, "")
	b.State.ProjectSlug = ""

	err := newPipelinePhases(b).gitRepositories().Action(context.Background(), &recorder{})
	if err == nil || !strings.Contains(err.Error(), "has no slug on this run") {
		t.Errorf("error %v", err)
	}
	for _, call := range http.Calls {
		if strings.HasPrefix(call, "PUT ") {
			t.Errorf("wrote %s", call)
		}
	}
}
