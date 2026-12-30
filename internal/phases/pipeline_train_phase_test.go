package phases

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// --- step four: one qits-release request per repository (qits-4061) — PipelinePhasesTest -------

const (
	pipelineTestTrainMainSha     = "5ee5ee5ee5ee5ee5ee5ee5ee5ee5ee5ee5ee5ee5"
	pipelineTestTrainStorageID   = "8b1f0f0e-9a0c-4c3a-9a5b-000000000001"
	pipelineTestTrainReleaseTag  = "2026.930.120000"
	pipelineTestTrainRequests    = "http://prod-qits-release:8080/release/api/repositories/" + pipelineTestTrainStorageID + "/release-requests"
	pipelineTestTrainList        = "GET " + pipelineTestTrainRequests + "?state=all"
	pipelineTestTrainOpen        = "POST " + pipelineTestTrainRequests
	pipelineTestTrainRead        = "GET " + pipelineTestTrainRequests + "/qcs-rr-1"
	pipelineTestTrainRerun       = "POST " + pipelineTestTrainRequests + "/qcs-rr-1/pipeline/"
	pipelineTestTrainMaintenance = "GET http://prod-qits-maintenance-goservice:8080/maintenance/api/repositories/qits-projects-goservice"
	pipelineTestTrainBranch      = "bootstrap/" + pipelineTestTrainMainSha
	pipelineTestTrainCommit      = "c0ffeec0ffeec0ffeec0ffeec0ffeec0ffeec0ff"
	pipelineTestTrainDeployments = "GET http://prod-qits-deployments-goservice:8080/deployments/api/deployments?environmentId=prod"
	pipelineTestTrainDoor        = "POST http://prod-qits-deployments-goservice:8080/deployments/api/events/software-released"
)

// pipelineTestTrainSoon is a wait that a fault in the rerun would make endless, ended soon.
var pipelineTestTrainSoon = map[string]string{"QITS_RELEASE_TIMEOUT": "PT5S"}

// pipelineTestTrainBoot is deployBoot over the estate fixture (trainBoot): a boot past git-repos and
// environment, with a bootstrap client and a fast poll.
func pipelineTestTrainBoot(t *testing.T, runner proc.Runner, http *apitest.Canned, env map[string]string) *Boot {
	t.Helper()
	config := map[string]string{}
	for k, v := range env {
		config[k] = v
	}
	temp := t.TempDir()
	if _, ok := config["QITS_POLL_INTERVAL"]; !ok {
		config["QITS_POLL_INTERVAL"] = "PT0.001S"
	}
	if _, ok := config["QITS_DEPLOY_TIMEOUT"]; !ok {
		config["QITS_DEPLOY_TIMEOUT"] = "PT0.3S"
	}
	config["QITS_DOMAIN"] = "qits-dev.eu"
	config["QITS_SRC"] = filepath.Join(temp, "src")
	http.Answer("FORM http://prod-qits-idp-goservice:8080/idp/token", 200,
		`{"access_token":"bootstrap-bearer","expires_in":3600}`)
	pipelineTestNoRequests(http)
	b := testBoot(t, config, runner, http)
	b.State.SrcDir = filepath.Join(temp, "src")
	b.State.WrapperDir = temp
	b.State.BootstrapClientID = "prod-qits-bootstrap"
	b.State.BootstrapSecret = "boot"
	b.State.ProjectSlug = "qits"
	b.State.RepositoriesRegistered = true
	if b.State.RepositoryIDs == nil {
		b.State.RepositoryIDs = map[string]string{}
	}
	b.State.RepositoryIDs["qits-projects-goservice"] = pipelineTestTrainStorageID
	b.deriveEstateFrom(pipelineFixture())
	return b
}

// pipelineTestTrainGit is deployDocker plus the plumbing the bootstrap commit is written with
// (trainGit): git answers every checkout with the release and main's sha, a push is accepted.
func pipelineTestTrainGit() *proctest.Scripted {
	return proctest.NewScripted(pipelineTestTrainGitAnswer)
}

func pipelineTestTrainGitAnswer(argv []string) proc.ProcessResult {
	line := strings.Join(argv, " ")
	switch {
	case strings.Contains(line, " show -s --format=%ct %cz"):
		return proctest.OK("1765900000 +0100")
	case strings.Contains(line, " hash-object -w --stdin"):
		return proctest.OK("b10bb10bb10bb10bb10bb10bb10bb10bb10bb10b")
	case strings.Contains(line, " write-tree"):
		return proctest.OK("7ree7ree7ree7ree7ree7ree7ree7ree7ree7ree")
	case strings.Contains(line, " commit-tree "):
		return proctest.OK(pipelineTestTrainCommit)
	case strings.HasPrefix(line, "git -C") && strings.Contains(line, " tag --list"):
		return proctest.OK(pipelineTestTrainReleaseTag)
	case strings.HasPrefix(line, "git -C") && strings.Contains(line, " rev-list"):
		return proctest.OK(pipelineTestTrainMainSha)
	}
	return proctest.OK()
}

func pipelineTestTrainRequest(state, extra string) string {
	return `{"qualifiedId":"qcs-rr-1","state":"` + state + `",` +
		`"sources":[{"name":"main"},{"name":"` + pipelineTestTrainBranch + `"}]` + extra + "}"
}

// pipelineTestTrainCounter counts the reads of an answer that changes between them.
type pipelineTestTrainCounter struct {
	mu sync.Mutex
	n  int
}

func (c *pipelineTestTrainCounter) next() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	return c.n
}

func (c *pipelineTestTrainCounter) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

// pipelineTestTrainReleasing is a request that is PENDING on its first read and FINALIZED after.
func pipelineTestTrainReleasing(reads *pipelineTestTrainCounter) *apitest.Canned {
	http := apitest.New()
	http.Answer(pipelineTestTrainList, 200, `{"requests":[]}`)
	http.Answer(pipelineTestTrainOpen, 200, `{"request":`+pipelineTestTrainRequest("QUEUED", "")+
		`,"placement":{"outcome":"CREATED","detail":"opened"}}`)
	http.AnswerWith(pipelineTestTrainRead, func() api.Response {
		if reads.next() > 1 {
			return api.Response{Status: 200, Body: `{"request":` +
				pipelineTestTrainRequest("FINALIZED", `,"version":"2026.1217.90000"`) + "}"}
		}
		return api.Response{Status: 200, Body: `{"request":` + pipelineTestTrainRequest("PENDING", "") + "}"}
	})
	http.Answer(pipelineTestTrainDeployments, 200, `{"deployments":[]}`)
	return http
}

func pipelineTestTrainIndexOf(lines []string, test func(string) bool) int {
	for i, line := range lines {
		if test(line) {
			return i
		}
	}
	return -1
}

func pipelineTestTrainCalls(http *apitest.Canned, prefix string) int {
	n := 0
	for _, call := range http.Calls {
		if strings.HasPrefix(call, prefix) {
			n++
		}
	}
	return n
}

func pipelineTestTrainHas(calls []string, call string) bool {
	return pipelineTestTrainIndexOf(calls, func(c string) bool { return c == call }) >= 0
}

func pipelineTestTrainRun(b *Boot, phase func(p *pipelinePhases) engine.Phase) (*recorder, error) {
	pc := &recorder{}
	return pc, phase(newPipelinePhases(b)).Action(context.Background(), pc)
}

func pipelineTestTrainDeploy(p *pipelinePhases) engine.Phase {
	return p.deploy(model.Projects, "qits-projects-goservice")
}
func pipelineTestTrainRelease(p *pipelinePhases) engine.Phase { return p.release(model.Projects) }

func pipelineTestTrainWant(t *testing.T, err error, wanted ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error, want one containing %q", wanted)
	}
	for _, want := range wanted {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err.Error(), want)
		}
	}
}

func pipelineTestTrainLogged(pc *recorder, text string) bool {
	return pipelineTestTrainIndexOf(pc.logs, func(l string) bool { return strings.Contains(l, text) }) >= 0
}

// MAIN, THEN THE BOOTSTRAP BRANCH, THEN THE REQUEST, THEN FINALIZED. The branch holds one commit on
// main that adds BOOTSTRAP.md, written with a temporary index and main's date. The seed record goes
// once the release is in.
func TestPipelineTheTrainReleasesARepositoryThroughOneRequest(t *testing.T) {
	reads := &pipelineTestTrainCounter{}
	http := pipelineTestTrainReleasing(reads)
	runner := pipelineTestTrainGit()
	b := pipelineTestTrainBoot(t, runner, http, nil)
	state := filepath.Join(b.State.WrapperDir, ".qits-bootstrap.env")
	if err := os.WriteFile(state, []byte("SEED_DEPLOYED_QITS_PROJECTS_GOSERVICE="+pipelineTestTrainReleaseTag+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	pc, err := pipelineTestTrainRun(b, pipelineTestTrainDeploy)
	if err != nil {
		t.Fatal(err)
	}

	lines := runner.Lines()
	main := pipelineTestTrainIndexOf(lines, func(l string) bool { return strings.HasSuffix(l, "main:refs/heads/main") })
	branch := pipelineTestTrainIndexOf(lines, func(l string) bool {
		return strings.HasSuffix(l, pipelineTestTrainCommit+":refs/heads/"+pipelineTestTrainBranch)
	})
	if main < 0 || main >= branch {
		t.Errorf("main pushed at %d, the branch at %d", main, branch)
	}
	at := pipelineTestTrainIndexOf(lines, func(l string) bool { return strings.Contains(l, " commit-tree ") })
	if at < 0 || !strings.Contains(lines[at], "-p "+pipelineTestTrainMainSha) {
		t.Errorf("commit-tree not on main: %v", lines)
	}
	if pipelineTestTrainIndexOf(lines, func(l string) bool {
		return strings.Contains(l, "update-index --add --cacheinfo 100644,b10bb10bb10bb10bb10bb10bb10bb10bb10bb10b,BOOTSTRAP.md")
	}) < 0 {
		t.Error("BOOTSTRAP.md not added")
	}
	var commitTree *proc.Cmd
	for _, cmd := range runner.Cmds {
		if strings.Contains(strings.Join(cmd.Argv(), " "), "commit-tree") {
			commitTree = cmd
			break
		}
	}
	if commitTree == nil {
		t.Fatal("no commit-tree")
	}
	for key, want := range map[string]string{"GIT_AUTHOR_DATE": "1765900000 +0100",
		"GIT_COMMITTER_DATE": "1765900000 +0100", "GIT_AUTHOR_NAME": "qits-bootstrap"} {
		if got := commitTree.Env()[key]; got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if got := http.Bodies[pipelineTestTrainOpen]; got != `{"branch":"`+pipelineTestTrainBranch+`"}` {
		t.Errorf("open body = %s", got)
	}
	if got := http.Headers[pipelineTestTrainOpen]["Authorization"]; got != "Bearer bootstrap-bearer" {
		t.Errorf("open authorization = %q", got)
	}
	if reads.count() != 2 {
		t.Errorf("reads = %d", reads.count())
	}
	if !pipelineTestTrainLogged(pc, "2026.1217.90000 FINALIZED") {
		t.Errorf("logs = %q", pc.logs)
	}
	recorded, _ := os.ReadFile(state)
	if strings.Contains(string(recorded), "SEED_DEPLOYED_QITS_PROJECTS_GOSERVICE="+pipelineTestTrainReleaseTag) {
		t.Errorf("the seed record stayed: %s", recorded)
	}
}

// pipelineTestTrainVersion is what the FINALIZED request of the branch released.
const pipelineTestTrainVersion = "2026.1217.90000"

// pipelineTestTrainFinalized is a list that holds the FINALIZED request of the branch.
func pipelineTestTrainFinalized() *apitest.Canned {
	return apitest.New().Answer(pipelineTestTrainList, 200, `{"requests":[`+
		pipelineTestTrainRequest("FINALIZED", `,"version":"`+pipelineTestTrainVersion+`"`)+"]}")
}

// pipelineTestTrainGitWith is pipelineTestTrainGit over a docker whose ps lists tasks.
func pipelineTestTrainGitWith(tasks ...string) *proctest.Scripted {
	return proctest.NewScripted(func(argv []string) proc.ProcessResult {
		if strings.HasPrefix(strings.Join(argv, " "), "docker ps --format") {
			return proctest.OK(tasks...)
		}
		return pipelineTestTrainGitAnswer(argv)
	})
}

func pipelineTestTrainPushed(runner *proctest.Scripted) bool {
	return pipelineTestTrainIndexOf(runner.Lines(), func(l string) bool { return strings.Contains(l, " push ") }) >= 0
}

// A rerun finds the FINALIZED request of its branch and pushes nothing, while the release serves.
func TestPipelineARerunPassesARequestAlreadyFinalized(t *testing.T) {
	http := pipelineTestTrainFinalized()
	runner := pipelineTestTrainGitWith("prod-qits-projects-goservice.1.abc|qits/qits-projects-goservice:" +
		pipelineTestTrainVersion + "@sha256:abc|Up 3 hours (healthy)")
	_, err := pipelineTestTrainRun(pipelineTestTrainBoot(t, runner, http, nil), pipelineTestTrainDeploy)
	reason, skipped := engine.IsSkip(err)
	if !skipped || !strings.Contains(reason, pipelineTestTrainVersion) {
		t.Errorf("err = %v, want a skip naming the version", err)
	}
	if pipelineTestTrainHas(http.Calls, pipelineTestTrainOpen) {
		t.Error("opened a request")
	}
	if pipelineTestTrainHas(http.Calls, pipelineTestTrainDoor) {
		t.Error("asked the deployer's door")
	}
	if pipelineTestTrainPushed(runner) {
		t.Error("pushed")
	}
}

// A newer release that serves on its ACTIVE row is passed by too.
func TestPipelineARerunPassesAFinalizedRequestWhileANewerReleaseServes(t *testing.T) {
	http := pipelineTestTrainFinalized()
	http.Answer(pipelineTestTrainDeployments, 200, pipelineTestEnvDeploymentsOf(
		pipelineTestEnvRow("d-9", "qits-projects-goservice", "2099.101.1", "ACTIVE", "prod-qits-projects-goservice")).Body)
	runner := pipelineTestTrainGitWith("prod-qits-projects-goservice.1.abc|qits/qits-projects-goservice:2099.101.1|Up 3 hours (healthy)")
	_, err := pipelineTestTrainRun(pipelineTestTrainBoot(t, runner, http, nil), pipelineTestTrainDeploy)
	reason, skipped := engine.IsSkip(err)
	if !skipped || !strings.Contains(reason, "serves the newer 2099.101.1") {
		t.Errorf("err = %v, want a skip naming the newer release", err)
	}
	if pipelineTestTrainHas(http.Calls, pipelineTestTrainDoor) {
		t.Error("asked the deployer's door")
	}
}

// AFTER unwrap (qits-5129): the request is FINALIZED and its row ACTIVE, but nothing runs it, and
// the deployer never deploys a vanished service again by itself. The release is handed to it at
// the manual door and waited for; nothing is pushed and no request opened.
func TestPipelineAfterUnwrapAFinalizedDeployWhoseServiceIsGoneIsHandedToTheDeployerAgain(t *testing.T) {
	http := pipelineTestTrainFinalized()
	http.Answer(pipelineTestTrainDoor, 202, "")
	http.AnswerWith(pipelineTestTrainDeployments, func() api.Response {
		gone := pipelineTestEnvRow("d-0", "qits-projects-goservice", pipelineTestTrainVersion, "ACTIVE", "prod-qits-projects-goservice")
		if pipelineTestTrainHas(http.Calls, pipelineTestTrainDoor) {
			return pipelineTestEnvDeploymentsOf(pipelineTestEnvRow("d-1", "qits-projects-goservice",
				pipelineTestTrainVersion, "ACTIVE", "prod-qits-projects-goservice"), gone)
		}
		return pipelineTestEnvDeploymentsOf(gone)
	})
	runner := pipelineTestTrainGitWith()
	b := pipelineTestTrainBoot(t, runner, http, nil)
	state := filepath.Join(b.State.WrapperDir, ".qits-bootstrap.env")
	if err := os.WriteFile(state, []byte("SEED_DEPLOYED_QITS_PROJECTS_GOSERVICE="+pipelineTestTrainReleaseTag+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	pc, err := pipelineTestTrainRun(b, pipelineTestTrainDeploy)
	if err != nil {
		t.Fatal(err)
	}

	if n := pipelineTestTrainCalls(http, pipelineTestTrainDoor); n != 1 {
		t.Errorf("door posted %d times", n)
	}
	want := `{"repoId":"` + pipelineTestTrainStorageID + `","projectId":"qits","repoName":"qits-projects-goservice",` +
		`"application":"qits-projects-goservice","version":"` + pipelineTestTrainVersion + `"}`
	if got := http.Bodies[pipelineTestTrainDoor]; got != want {
		t.Errorf("door body = %s", got)
	}
	if pipelineTestTrainHas(http.Calls, pipelineTestTrainOpen) {
		t.Error("opened a request")
	}
	if pipelineTestTrainPushed(runner) {
		t.Error("pushed")
	}
	if !pipelineTestTrainLogged(pc, "is released but not running") ||
		!pipelineTestTrainLogged(pc, pipelineTestTrainVersion+" FINALIZED") {
		t.Errorf("logs = %q", pc.logs)
	}
	if len(pc.notes) == 0 || pc.notes[len(pc.notes)-1] != pipelineTestTrainVersion {
		t.Errorf("notes = %q", pc.notes)
	}
	recorded, _ := os.ReadFile(state)
	if strings.Contains(string(recorded), "SEED_DEPLOYED_QITS_PROJECTS_GOSERVICE="+pipelineTestTrainReleaseTag) {
		t.Errorf("the seed record stayed: %s", recorded)
	}
}

// A door that refuses, and a deployment that does not land, fail the phase with the way on.
func TestPipelineAFinalizedDeployHandedOverAgainThatDoesNotLandFails(t *testing.T) {
	refused := pipelineTestTrainFinalized()
	refused.Answer(pipelineTestTrainDoor, 403, "qits:system required")
	refused.Answer(pipelineTestTrainDeployments, 200, pipelineTestEnvDeploymentsOf().Body)
	_, err := pipelineTestTrainRun(pipelineTestTrainBoot(t, pipelineTestTrainGitWith(), refused, nil),
		pipelineTestTrainDeploy)
	pipelineTestTrainWant(t, err, "the deployer refused qits-projects-goservice "+pipelineTestTrainVersion, "403")

	for _, status := range []string{"FAILED", "STARTING"} {
		http := pipelineTestTrainFinalized()
		http.Answer(pipelineTestTrainDoor, 202, "")
		http.AnswerWith(pipelineTestTrainDeployments, func() api.Response {
			if pipelineTestTrainHas(http.Calls, pipelineTestTrainDoor) {
				return pipelineTestEnvDeploymentsOf(pipelineTestEnvRow("d-1", "qits-projects-goservice",
					pipelineTestTrainVersion, status, "prod-qits-projects-goservice"))
			}
			return pipelineTestEnvDeploymentsOf()
		})
		_, err := pipelineTestTrainRun(pipelineTestTrainBoot(t, pipelineTestTrainGitWith(), http,
			map[string]string{"QITS_DEPLOY_TIMEOUT": "PT0.05S"}), pipelineTestTrainDeploy)
		want := "QITS_DEPLOY_TIMEOUT"
		if status == "FAILED" {
			want = "DEPLOY FAILED"
		}
		pipelineTestTrainWant(t, err, "the deployment of qits-projects-goservice "+pipelineTestTrainVersion, want,
			"Rerun the bootstrap")
		if _, skipped := engine.IsSkip(err); skipped {
			t.Errorf("%s: skipped", status)
		}
	}
}

// A repository that deploys nothing passes its FINALIZED request by without asking docker or the
// deployer.
func TestPipelineAFinalizedReleaseAsksNeitherDockerNorTheDeployer(t *testing.T) {
	http := pipelineTestTrainFinalized()
	runner := pipelineTestTrainGitWith()
	_, err := pipelineTestTrainRun(pipelineTestTrainBoot(t, runner, http, nil), pipelineTestTrainRelease)
	if _, skipped := engine.IsSkip(err); !skipped {
		t.Errorf("err = %v, want a skip", err)
	}
	for _, call := range http.Calls {
		if strings.Contains(call, "-qits-deployments-goservice:") {
			t.Errorf("asked the deployer: %s", call)
		}
	}
	if pipelineTestTrainIndexOf(runner.Lines(), func(l string) bool { return strings.HasPrefix(l, "docker ") }) >= 0 {
		t.Errorf("asked docker: %q", runner.Lines())
	}
}

// NO_SHORT_SLUG is waited out; the next answer opens the request.
func TestPipelineARepositoryWithoutAShortSlugIsAskedAgain(t *testing.T) {
	http := pipelineTestTrainReleasing(&pipelineTestTrainCounter{})
	opens := &pipelineTestTrainCounter{}
	http.AnswerWith(pipelineTestTrainOpen, func() api.Response {
		if opens.next() == 1 {
			return api.Response{Status: 409, Body: `{"code":"NO_SHORT_SLUG","message":"no slug"}`}
		}
		return api.Response{Status: 200, Body: `{"request":` + pipelineTestTrainRequest("QUEUED", "") +
			`,"placement":{"outcome":"CREATED"}}`}
	})
	if _, err := pipelineTestTrainRun(pipelineTestTrainBoot(t, pipelineTestTrainGit(), http, nil), pipelineTestTrainDeploy); err != nil {
		t.Fatal(err)
	}
	if opens.count() != 2 {
		t.Errorf("opens = %d", opens.count())
	}
}

// A request that needs a person stops the boot with its own words.
func TestPipelineARejectedRequestStopsTheBootWithItsWords(t *testing.T) {
	http := pipelineTestTrainReleasing(&pipelineTestTrainCounter{})
	rejected := pipelineTestTrainRequest("REJECTED", `,"detail":"Rejected: its build failed."`)
	http.Answer(pipelineTestTrainRead, 200, `{"request":`+rejected+"}")
	http.Answer(pipelineTestTrainOpen, 200, `{"request":`+rejected+`,"placement":{"outcome":"CREATED"}}`)
	_, err := pipelineTestTrainRun(pipelineTestTrainBoot(t, pipelineTestTrainGit(), http, nil), pipelineTestTrainDeploy)
	pipelineTestTrainWant(t, err, pipelineTestTrainRequests+"/qcs-rr-1/steps")
	if err != nil && !strings.HasPrefix(err.Error(), "qits-projects-goservice: qcs-rr-1 is REJECTED: Rejected: its build failed..\n") {
		t.Errorf("err = %q", err)
	}
	// It failed during this run: the next one reruns it.
	if n := pipelineTestTrainCalls(http, pipelineTestTrainRerun); n != 0 {
		t.Errorf("reruns = %d", n)
	}
}

func pipelineTestTrainRejected(at string, step string) string {
	return pipelineTestTrainRequest("REJECTED", `,"detail":"red","updatedAt":"`+at+
		`","buildVerdict":{"state":"RED","stepRunId":`+step+`,"updatedAt":"`+at+`"}`)
}

// pipelineTestTrainFinding is an open that finds found, and reads that go through reads to the last
// one.
func pipelineTestTrainFinding(found string, reads ...string) *apitest.Canned {
	http := pipelineTestTrainReleasing(&pipelineTestTrainCounter{})
	http.Answer(pipelineTestTrainOpen, 200, `{"request":`+found+
		`,"placement":{"outcome":"PRESENT","detail":"already a source"}}`)
	var mu sync.Mutex
	left := append([]string(nil), reads...)
	http.AnswerWith(pipelineTestTrainRead, func() api.Response {
		mu.Lock()
		defer mu.Unlock()
		next := left[0]
		if len(left) > 1 {
			left = left[1:]
		}
		return api.Response{Status: 200, Body: `{"request":` + next + "}"}
	})
	return http
}

// A REJECTION AN EARLIER RUN LEFT IS RERUN, ONCE (qits-4849). The answer to the rerun and the reads
// after it still show the old rejection, which is no answer to the rerun.
func TestPipelineARejectionFoundIsRerunOnceAndWaitedFor(t *testing.T) {
	old := pipelineTestTrainRejected("2026-12-22T00:00:00Z", "104")
	http := pipelineTestTrainFinding(old, old, old, pipelineTestTrainRequest("PENDING", ""),
		pipelineTestTrainRequest("FINALIZED", `,"version":"2026.1217.90000"`))
	http.Answer(pipelineTestTrainRerun+"QA/rerun", 200, `{"request":`+old+"}")

	pc, err := pipelineTestTrainRun(pipelineTestTrainBoot(t, pipelineTestTrainGit(), http, pipelineTestTrainSoon),
		pipelineTestTrainDeploy)
	if err != nil {
		t.Fatal(err)
	}
	if n := pipelineTestTrainCalls(http, pipelineTestTrainRerun); n != 1 {
		t.Errorf("reruns = %d", n)
	}
	if pipelineTestTrainHas(http.Calls, pipelineTestTrainDoor) {
		t.Error("asked the deployer's door")
	}
	if !pipelineTestTrainLogged(pc, "2026.1217.90000 FINALIZED") {
		t.Errorf("logs = %q", pc.logs)
	}
}

// The rerun fails too: the run stops, and does not ask a second time.
func TestPipelineARerunThatFailsAgainStopsTheBoot(t *testing.T) {
	old := pipelineTestTrainRejected("2026-12-22T00:00:00Z", "104")
	http := pipelineTestTrainFinding(old, old, pipelineTestTrainRequest("PENDING", ""),
		pipelineTestTrainRejected("2026-12-23T00:00:00Z", "110"))
	http.Answer(pipelineTestTrainRerun+"QA/rerun", 200, `{"request":`+old+"}")
	_, err := pipelineTestTrainRun(pipelineTestTrainBoot(t, pipelineTestTrainGit(), http, pipelineTestTrainSoon),
		pipelineTestTrainDeploy)
	pipelineTestTrainWant(t, err, "qcs-rr-1 is REJECTED", "/steps/110/log")
	if n := pipelineTestTrainCalls(http, pipelineTestTrainRerun); n != 1 {
		t.Errorf("reruns = %d", n)
	}
}

// A rerun that never begins ends the wait like any request that stands still.
func TestPipelineARerunThatNeverBeginsTimesOut(t *testing.T) {
	old := pipelineTestTrainRejected("2026-12-22T00:00:00Z", "104")
	http := pipelineTestTrainFinding(old, old)
	http.Answer(pipelineTestTrainRerun+"QA/rerun", 200, `{"request":`+old+"}")
	_, err := pipelineTestTrainRun(pipelineTestTrainBoot(t, pipelineTestTrainGit(), http,
		map[string]string{"QITS_RELEASE_TIMEOUT": "PT0.05S"}), pipelineTestTrainDeploy)
	pipelineTestTrainWant(t, err, "was not FINALIZED", "its rerun has not begun yet")
}

// A 409 did nothing: it is asked again, unless the request has moved on meanwhile.
func TestPipelineARerunThatIsRefusedForAMomentIsAskedAgain(t *testing.T) {
	old := pipelineTestTrainRejected("2026-12-22T00:00:00Z", "104")
	done := pipelineTestTrainRequest("FINALIZED", `,"version":"2026.1217.90000"`)

	asked := &pipelineTestTrainCounter{}
	again := pipelineTestTrainFinding(old, old, done)
	again.AnswerWith(pipelineTestTrainRerun+"QA/rerun", func() api.Response {
		if asked.next() == 1 {
			return api.Response{Status: 409, Body: `{"message":"ask again in a moment"}`}
		}
		return api.Response{Status: 200, Body: `{"request":` + old + "}"}
	})
	if _, err := pipelineTestTrainRun(pipelineTestTrainBoot(t, pipelineTestTrainGit(), again, pipelineTestTrainSoon),
		pipelineTestTrainRelease); err != nil {
		t.Fatal(err)
	}
	if asked.count() != 2 {
		t.Errorf("asked = %d", asked.count())
	}

	moved := pipelineTestTrainFinding(old, pipelineTestTrainRequest("PENDING", ""), done)
	moved.Answer(pipelineTestTrainRerun+"QA/rerun", 409, `{"message":"not now"}`)
	if _, err := pipelineTestTrainRun(pipelineTestTrainBoot(t, pipelineTestTrainGit(), moved, pipelineTestTrainSoon),
		pipelineTestTrainRelease); err != nil {
		t.Fatal(err)
	}
	if n := pipelineTestTrainCalls(moved, pipelineTestTrainRerun); n != 1 {
		t.Errorf("moved: reruns = %d", n)
	}

	refused := pipelineTestTrainFinding(old, old)
	refused.Answer(pipelineTestTrainRerun+"QA/rerun", 403, `{"message":"no"}`)
	_, err := pipelineTestTrainRun(pipelineTestTrainBoot(t, pipelineTestTrainGit(), refused, pipelineTestTrainSoon),
		pipelineTestTrainRelease)
	pipelineTestTrainWant(t, err, "refused the QA rerun", "403")
}

// A FAILED DEPLOY AN EARLIER RUN LEFT: the request has its version, so it is taken from the list and
// not opened again, and nothing is pushed. The deployer gets the version first, because the rerun
// alone deploys nothing.
func TestPipelineAFailedDeployFoundIsHandedToTheDeployerAndRerun(t *testing.T) {
	failedRequest := pipelineTestTrainRequest("FAILED", `,"version":"2026.1217.90000","retryable":true,`+
		`"updatedAt":"2026-12-22T00:00:00Z"`)
	http := pipelineTestTrainFinding(failedRequest, pipelineTestTrainRequest("RELEASED", `,"version":"2026.1217.90000"`),
		pipelineTestTrainRequest("FINALIZED", `,"version":"2026.1217.90000"`))
	http.Answer(pipelineTestTrainList, 200, `{"requests":[`+failedRequest+"]}")
	http.Answer(pipelineTestTrainDoor, 202, "").Answer(pipelineTestTrainRerun+"DEPLOY/rerun", 200, "{}")
	runner := pipelineTestTrainGit()

	if _, err := pipelineTestTrainRun(pipelineTestTrainBoot(t, runner, http, pipelineTestTrainSoon),
		pipelineTestTrainDeploy); err != nil {
		t.Fatal(err)
	}

	door := pipelineTestTrainIndexOf(http.Calls, func(c string) bool { return c == pipelineTestTrainDoor })
	rerun := pipelineTestTrainIndexOf(http.Calls, func(c string) bool { return c == pipelineTestTrainRerun+"DEPLOY/rerun" })
	read := -1
	for i := rerun + 1; rerun >= 0 && i < len(http.Calls); i++ {
		if http.Calls[i] == pipelineTestTrainRead {
			read = i
			break
		}
	}
	if door < 0 || rerun < door || read < rerun {
		t.Errorf("calls = %q", http.Calls)
	}
	if pipelineTestTrainHas(http.Calls, pipelineTestTrainOpen) {
		t.Error("opened a request")
	}
	if !strings.Contains(http.Bodies[pipelineTestTrainDoor], `"version":"2026.1217.90000"`) {
		t.Errorf("door body = %s", http.Bodies[pipelineTestTrainDoor])
	}
	if pipelineTestTrainIndexOf(runner.Lines(), func(l string) bool { return strings.Contains(l, " push ") }) >= 0 {
		t.Error("pushed")
	}
}

// What needs a person is not rerun, found or not.
func TestPipelineAConflictFoundIsNotRerun(t *testing.T) {
	conflict := pipelineTestTrainRequest("CONFLICTED", `,"detail":"a.txt"`)
	http := pipelineTestTrainFinding(conflict, conflict)
	_, err := pipelineTestTrainRun(pipelineTestTrainBoot(t, pipelineTestTrainGit(), http, pipelineTestTrainSoon),
		pipelineTestTrainRelease)
	pipelineTestTrainWant(t, err, "is CONFLICTED: a.txt", "/withdraw")
	if n := pipelineTestTrainCalls(http, pipelineTestTrainRerun); n != 0 {
		t.Errorf("reruns = %d", n)
	}
}

// An approval wait stops the boot and names what it waits for.
func TestPipelineAnApprovalWaitStopsTheBootNamingTheRequirement(t *testing.T) {
	http := pipelineTestTrainReleasing(&pipelineTestTrainCounter{})
	http.Answer(pipelineTestTrainRead, 200, `{"request":`+pipelineTestTrainRequest("FOLDED",
		`,"approvalRequired":true,"approvalState":"WAITING","approvalRequirements":[{"id":"pacts",`+
			`"reason":"a pact changed","detail":[],"satisfied":false}]`)+"}")
	_, err := pipelineTestTrainRun(pipelineTestTrainBoot(t, pipelineTestTrainGit(), http, nil), pipelineTestTrainDeploy)
	pipelineTestTrainWant(t, err, "waits for approval", "pacts (a pact changed)")
}

// A request that never gets to FINALIZED times out, saying where it stood.
func TestPipelineARequestThatIsNeverFinalizedTimesOut(t *testing.T) {
	http := pipelineTestTrainReleasing(&pipelineTestTrainCounter{})
	http.Answer(pipelineTestTrainRead, 200, `{"request":`+pipelineTestTrainRequest("PENDING", "")+"}")
	_, err := pipelineTestTrainRun(pipelineTestTrainBoot(t, pipelineTestTrainGit(), http,
		map[string]string{"QITS_RELEASE_TIMEOUT": "PT0.05S"}), pipelineTestTrainDeploy)
	pipelineTestTrainWant(t, err, "was not FINALIZED", "qcs-rr-1 PENDING")
}

// A REQUEST THAT MOVES OUTLIVES THE TIMEOUT (qits-4838): each read shows another step.
func TestPipelineARequestThatMovesIsWaitedForPastTheTimeout(t *testing.T) {
	reads := &pipelineTestTrainCounter{}
	http := pipelineTestTrainReleasing(&pipelineTestTrainCounter{})
	var mu sync.Mutex
	var first time.Time
	http.AnswerWith(pipelineTestTrainRead, func() api.Response {
		mu.Lock()
		if first.IsZero() {
			first = time.Now()
		}
		done := time.Since(first) > time.Second
		mu.Unlock()
		if done {
			return api.Response{Status: 200, Body: `{"request":` +
				pipelineTestTrainRequest("FINALIZED", `,"version":"2026.1217.1"`) + "}"}
		}
		return api.Response{Status: 200, Body: `{"request":` +
			pipelineTestTrainRequest("PENDING", pipelineTestTrainStep(reads.next(), `"MEMORY"`)) + "}"}
	})
	if _, err := pipelineTestTrainRun(pipelineTestTrainBoot(t, pipelineTestTrainGit(), http,
		map[string]string{"QITS_RELEASE_TIMEOUT": "PT0.4S"}), pipelineTestTrainRelease); err != nil {
		t.Fatal(err)
	}
	if reads.count() <= 2 {
		t.Errorf("reads = %d", reads.count())
	}
}

// A CONSUMER'S REQUEST WAITS FOR qits-maintenance: its producer released earlier in the train, and
// the request is opened only once maintenance's latest for that pin has reached the released
// version. A 404 is a repository not scanned yet.
func TestPipelineAConsumerRequestOpensOnlyOnceMaintenanceKnowsTheRelease(t *testing.T) {
	http := pipelineTestTrainReleasing(&pipelineTestTrainCounter{})
	asks := &pipelineTestTrainCounter{}
	http.AnswerWith(pipelineTestTrainMaintenance, func() api.Response {
		switch asks.next() {
		case 1:
			return api.Response{Status: 404, Body: `{"message":"no repository"}`}
		case 2:
			return api.Response{Status: 200, Body: `{"pins":[{"ecosystem":"go",` +
				`"name":"qits-integrations-golib","latest":"2026.1009.100140"}]}`}
		}
		return api.Response{Status: 200, Body: `{"pins":[{"ecosystem":"go",` +
			`"name":"qits-integrations-golib","latest":"2026.1217.50000"}]}`}
	})
	b := pipelineTestTrainBoot(t, pipelineTestTrainGit(), http, nil)
	phases := newPipelinePhases(b)
	if err := phases.recordRelease(context.Background(), "integrations-golib", "2026.1217.50000"); err != nil {
		t.Fatal(err)
	}

	if err := phases.deploy(model.Projects, "qits-projects-goservice").Action(context.Background(), &recorder{}); err != nil {
		t.Fatal(err)
	}

	if asks.count() != 3 {
		t.Errorf("asks = %d", asks.count())
	}
	open := pipelineTestTrainIndexOf(http.Calls, func(c string) bool { return c == pipelineTestTrainOpen })
	last := -1
	for i, call := range http.Calls {
		if call == pipelineTestTrainMaintenance {
			last = i
		}
	}
	if open <= last {
		t.Errorf("opened at %d, maintenance last asked at %d", open, last)
	}
}

// Maintenance that never learns the release stops the boot, naming what is missing.
func TestPipelineAMaintenanceThatNeverLearnsTheReleaseStopsTheBoot(t *testing.T) {
	http := pipelineTestTrainReleasing(&pipelineTestTrainCounter{})
	http.Answer(pipelineTestTrainMaintenance, 200, `{"pins":[]}`)
	b := pipelineTestTrainBoot(t, pipelineTestTrainGit(), http, map[string]string{"QITS_MAINTENANCE_TIMEOUT": "PT0.05S"})
	phases := newPipelinePhases(b)
	if err := phases.recordRelease(context.Background(), "integrations-golib", "2026.1217.50000"); err != nil {
		t.Fatal(err)
	}
	err := phases.deploy(model.Projects, "qits-projects-goservice").Action(context.Background(), &recorder{})
	pipelineTestTrainWant(t, err, "QITS_MAINTENANCE_TIMEOUT", "qits-integrations-golib 2026.1217.50000")
	if pipelineTestTrainHas(http.Calls, pipelineTestTrainOpen) {
		t.Error("opened a request")
	}
}

// A FINALIZED REQUEST WITHOUT A VERSION ENDS THE WAIT AT ONCE. The Java's Json.text answers "" for
// it, never null, so its wait is done on the first read: nothing is recorded for the blank version,
// and the line and the note say it as it is.
func TestPipelineAFinalizedRequestWithoutAVersionEndsTheWait(t *testing.T) {
	reads := &pipelineTestTrainCounter{}
	http := pipelineTestTrainReleasing(reads)
	http.AnswerWith(pipelineTestTrainRead, func() api.Response {
		reads.next()
		return api.Response{Status: 200, Body: `{"request":` + pipelineTestTrainRequest("FINALIZED", "") + "}"}
	})

	pc, err := pipelineTestTrainRun(pipelineTestTrainBoot(t, pipelineTestTrainGit(), http, pipelineTestTrainSoon),
		pipelineTestTrainRelease)
	if err != nil {
		t.Fatal(err)
	}
	if n := reads.count(); n != 1 {
		t.Errorf("read %d times", n)
	}
	if !pipelineTestTrainLogged(pc, "  qits-projects-goservice  FINALIZED") {
		t.Errorf("logs = %q", pc.logs)
	}
	if len(pc.notes) == 0 || pc.notes[len(pc.notes)-1] != "" {
		t.Errorf("notes = %q", pc.notes)
	}
}
