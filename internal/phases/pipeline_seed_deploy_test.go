package phases

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// --- step two: the seed images, put live by the deployer ------------------------------------
//
// Driven like the runner phases: git and docker over a scripted runner, the deployer and the idp
// over a canned http. The deployment listing is a function, so a test can have it change the moment
// the door is posted — which is what the deployer does.

func pipelineTestEnvAnyLine(lines []string, test func(string) bool) bool {
	for _, line := range lines {
		if test(line) {
			return true
		}
	}
	return false
}

// A COLD PLATFORM: THE SEED IMAGE GOES LIVE THROUGH THE MANUAL DOOR, AT ITS REAL VERSION. Main and
// the tag are pushed quietly first — the deployer reads the spec at that tag, name-addressed — and
// the application is RECORDED as seed-deployed before the door is posted, because from that moment
// its release run's own SoftwareRelease deploys nothing.
func TestPipelineAColdPlatformGetsTheSeedImageDeployedAtItsReleaseTagThroughTheManualDoor(t *testing.T) {
	runner := pipelineTestEnvDeployDocker(nil)
	var recordedAtTheDoor []string
	var mu sync.Mutex
	posted := false
	http := apitest.New()
	http.AnswerWith(pipelineTestEnvDeployments, func() api.Response {
		if posted {
			return pipelineTestEnvDeploymentsOf(pipelineTestEnvRow("d-1", "qits-projects-goservice",
				pipelineTestEnvRelease, "ACTIVE", "prod-qits-projects-goservice.1"))
		}
		return pipelineTestEnvDeploymentsOf()
	})
	var temp string
	http.AnswerWith(pipelineTestEnvDoor, func() api.Response {
		mu.Lock()
		defer mu.Unlock()
		posted = true
		recordedAtTheDoor = append(recordedAtTheDoor, pipelineTestEnvRecordedState(t, temp))
		return api.Response{Status: 202}
	})
	b, dir := pipelineTestEnvDeployBoot(t, runner, http, nil)
	temp = dir
	pc := &recorder{}

	if err := newPipelinePhases(b).seedDeploy(model.Projects).Action(context.Background(), pc); err != nil {
		t.Fatal(err)
	}

	lines := runner.Lines()
	if !pipelineTestEnvAnyLine(lines, func(l string) bool {
		return strings.Contains(l, " push -o qits.token=") && strings.HasSuffix(l, "main:refs/heads/main")
	}) {
		t.Errorf("main not pushed: %v", lines)
	}
	if !pipelineTestEnvAnyLine(lines, func(l string) bool {
		return strings.Contains(l, " push -o qits.token=") && strings.HasSuffix(l, "refs/tags/"+pipelineTestEnvRelease)
	}) {
		t.Errorf("tag not pushed: %v", lines)
	}
	if n := pipelineTestEnvCount(http, pipelineTestEnvDoor); n != 1 {
		t.Errorf("door posted %d times", n)
	}
	want := `{"repoId":"` + pipelineTestEnvStorageID + `","projectId":"qits","repoName":"qits-projects-goservice",` +
		`"application":"qits-projects-goservice","version":"` + pipelineTestEnvRelease + `"}`
	if got := http.Bodies[pipelineTestEnvDoor]; got != want {
		t.Errorf("door body %s", got)
	}
	// qits:system: the bootstrap's own client, on the platform audience.
	if got := http.Headers[pipelineTestEnvDoor]["Authorization"]; got != "Bearer bootstrap-bearer" {
		t.Errorf("authorization %q", got)
	}
	if len(recordedAtTheDoor) != 1 || !strings.Contains(recordedAtTheDoor[0],
		"SEED_DEPLOYED_QITS_PROJECTS_GOSERVICE="+pipelineTestEnvRelease) {
		t.Errorf("recorded at the door: %v", recordedAtTheDoor)
	}
	if pipelineTestEnvWarned(pc) {
		t.Errorf("warned: %v", pc.logs)
	}
	// Nothing is built: step two asks qits-ci for nothing at all.
	for _, call := range http.Calls {
		if strings.Contains(call, "-qits-ci:") {
			t.Errorf("asked qits-ci: %s", call)
		}
	}
}

// An application already live at this version was not put there by a seed deploy — it runs a
// release. Nothing is handed over, and nothing is recorded: the train must not redeploy it.
func TestPipelineAnApplicationAlreadyLiveAtItsReleaseIsNeitherDeployedNorRecorded(t *testing.T) {
	runner := pipelineTestEnvDeployDocker([]string{"prod-qits-projects-goservice.1.abc|Up 3 hours (healthy)"})
	http := apitest.New().Answer(pipelineTestEnvDeployments, 200, pipelineTestEnvDeploymentsOf(
		pipelineTestEnvRow("d-0", "qits-projects-goservice", pipelineTestEnvRelease, "ACTIVE", "prod-qits-projects-goservice.1.abc")).Body)
	b, temp := pipelineTestEnvDeployBoot(t, runner, http, nil)

	if err := newPipelinePhases(b).seedDeploy(model.Projects).Action(context.Background(), &recorder{}); err != nil {
		t.Fatal(err)
	}

	if pipelineTestEnvCalled(http, pipelineTestEnvDoor) {
		t.Error("handed over")
	}
	if strings.Contains(pipelineTestEnvRecordedState(t, temp), "SEED_DEPLOYED_") {
		t.Error("recorded")
	}
}

// A recovery (qits-5767): the row of before is ACTIVE at this version, and what runs under its name is the
// copy that was started by hand. It is deployed.
func TestPipelineAHandStartedServiceIsNotTakenForItsDeployment(t *testing.T) {
	const task = "prod-nodes-control.1.abc"
	for _, c := range []struct {
		labelled proc.ProcessResult
		live     bool
		err      string
	}{
		{proctest.OK("prod-qits-projects-goservice"), false, ""},
		{proctest.OK("prod-qits-projects-goservice", "prod-nodes-control"), true, ""},
		{proctest.Failed("Cannot connect to the Docker daemon"), false, "Cannot connect"},
	} {
		runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
			if strings.HasPrefix(strings.Join(argv, " "), "docker service ls") {
				return c.labelled
			}
			return proctest.OK(task + "|Up 3 minutes (healthy)")
		})
		http := apitest.New().Answer(pipelineTestEnvDeployments, 200, pipelineTestEnvDeploymentsOf(
			pipelineTestEnvRow("d-0", "nodes-control", pipelineTestEnvRelease, "ACTIVE", "prod-nodes-control")).Body)
		b, _ := pipelineTestEnvDeployBoot(t, runner, http, nil)
		live, err := newPipelinePhases(b).alreadyLive(context.Background(), &recorder{}, model.NodesControl, "nodes-control",
			pipelineTestEnvRelease)
		if live != c.live || (err != nil) != (c.err != "") || err != nil && !strings.Contains(err.Error(), c.err) {
			t.Errorf("%v: live %v, %v", c.labelled, live, err)
		}
	}
}

// The swarm driver's row names the service, and docker lists its task (qits-4839).
func TestPipelineAServiceAlreadyLiveAtItsReleaseIsNotDeployedAgain(t *testing.T) {
	for _, task := range []string{"prod-qits-projects-goservice.1.abc|Up 3 hours (healthy)",
		"prod-qits-projects-goservice-other.1.abc|Up 3 hours (healthy)"} {
		http := apitest.New().Answer(pipelineTestEnvDoor, 202, "")
		http.AnswerWith(pipelineTestEnvDeployments, func() api.Response {
			id := "d-0"
			if pipelineTestEnvCalled(http, pipelineTestEnvDoor) {
				id = "d-1"
			}
			return pipelineTestEnvDeploymentsOf(pipelineTestEnvRow(id, "qits-projects-goservice", pipelineTestEnvRelease,
				"ACTIVE", "prod-qits-projects-goservice"))
		})
		b, _ := pipelineTestEnvDeployBoot(t, pipelineTestEnvDeployDocker([]string{task}), http, nil)

		if err := newPipelinePhases(b).seedDeploy(model.Projects).Action(context.Background(), &recorder{}); err != nil {
			t.Fatal(err)
		}

		// Another service's task whose name only starts the same is no proof.
		if got := pipelineTestEnvCalled(http, pipelineTestEnvDoor); got != strings.Contains(task, "-other") {
			t.Errorf("%s: handed over %v", task, got)
		}
	}
}

// A listing the deployer does not give is not "nothing is deployed": nothing is handed over.
func TestPipelineADeployerThatDoesNotListIsHandedNothing(t *testing.T) {
	for _, unsaid := range []api.Response{{Status: 503}, {Status: 200, Body: "{}"}} {
		http := apitest.New().Answer(pipelineTestEnvDeployments, unsaid.Status, unsaid.Body).
			Answer(pipelineTestEnvDoor, 202, "")
		b, _ := pipelineTestEnvDeployBoot(t, pipelineTestEnvDeployDocker(nil), http, nil)

		err := newPipelinePhases(b).seedDeploy(model.Projects).Action(context.Background(), &recorder{})
		if err == nil || !strings.Contains(err.Error(), "did not list its deployments") {
			t.Errorf("%d %q: error %v", unsaid.Status, unsaid.Body, err)
		}
		if pipelineTestEnvCalled(http, pipelineTestEnvDoor) {
			t.Errorf("%d %q: handed over", unsaid.Status, unsaid.Body)
		}
	}
}

// Nor is a listing of environments: read as "none", it would have a second one created.
func TestPipelineEnvironmentsThatAreNotListedAreNotNone(t *testing.T) {
	for _, unsaid := range []api.Response{{Status: 500}, {Status: 200, Body: "{}"},
		{Status: 200, Body: `{"environments":[{"platform":true}]}`}} {
		http := apitest.New().Answer("GET "+pipelineTestEnvEnvironments, unsaid.Status, unsaid.Body)
		b, _ := pipelineTestEnvDeployBoot(t, pipelineTestEnvDeployDocker(nil), http, nil)

		if _, err := b.Pd.HasEnvironment(context.Background(), "prod"); err == nil {
			t.Errorf("%d %q: HasEnvironment read it as an answer", unsaid.Status, unsaid.Body)
		}
		if _, _, err := b.Pd.PlatformEnvironment(context.Background()); err == nil {
			t.Errorf("%d %q: PlatformEnvironment read it as an answer", unsaid.Status, unsaid.Body)
		}
	}
}

// A door that refuses stops the boot: nothing after step two can run on half a platform.
func TestPipelineADoorThatRefusesStopsTheBoot(t *testing.T) {
	http := apitest.New().Answer(pipelineTestEnvDeployments, 200, pipelineTestEnvDeploymentsOf().Body).
		Answer(pipelineTestEnvDoor, 403, "qits:system required")
	b, _ := pipelineTestEnvDeployBoot(t, pipelineTestEnvDeployDocker(nil), http, nil)

	err := newPipelinePhases(b).seedDeploy(model.Projects).Action(context.Background(), &recorder{})
	if err == nil || !strings.Contains(err.Error(), "qits-projects-goservice "+pipelineTestEnvRelease) ||
		!strings.Contains(err.Error(), "403") {
		t.Errorf("error %v", err)
	}
}

// A SEED THAT DOES NOT GO LIVE STOPS THE BOOT THERE (qits-4849), with the deployer's reason and the
// way on. It used to warn, and a later phase then stopped for a reason of its own.
func TestPipelineASeedDeploymentThatDoesNotLandStopsTheBoot(t *testing.T) {
	for _, status := range []string{"FAILED", "DEPLOYING"} {
		http := apitest.New().Answer(pipelineTestEnvDoor, 202, "")
		http.AnswerWith(pipelineTestEnvDeployments, func() api.Response {
			if pipelineTestEnvCalled(http, pipelineTestEnvDoor) {
				return pipelineTestEnvDeploymentsOf(pipelineTestEnvRow("d-1", "qits-projects-goservice",
					pipelineTestEnvRelease, status, "c.1"))
			}
			return pipelineTestEnvDeploymentsOf()
		})
		b, _ := pipelineTestEnvDeployBoot(t, pipelineTestEnvDeployDocker(nil), http,
			map[string]string{"QITS_DEPLOY_TIMEOUT": "PT0.05S"})

		err := newPipelinePhases(b).seedDeploy(model.Projects).Action(context.Background(), &recorder{})
		if err == nil {
			t.Fatalf("%s: no error", status)
		}
		want := "QITS_DEPLOY_TIMEOUT"
		if status == "FAILED" {
			want = "DEPLOY FAILED"
		}
		if !strings.HasPrefix(err.Error(), "the seed deployment of qits-projects-goservice "+pipelineTestEnvRelease) ||
			!strings.Contains(err.Error(), want) ||
			!strings.Contains(err.Error(), "Start the bootstrap again to resume") {
			t.Errorf("%s: %v", status, err)
		}
	}
}

// nodes-control IS ASKED BEFORE THE COPY GOES (qits-5767): a wait for it is a wait that says so, and its no is a
// failure whose cause a rerun does not mend.
func TestPipelineASeedDeploymentSaysWhatNodesControlHoldsAgainstIt(t *testing.T) {
	for _, c := range []struct{ status, detail, want, not string }{
		{"QUEUED", "[waiting for nodes-control: node-away]", "Start the bootstrap again to resume", "Mend that cause"},
		{"FAILED", "nodes-control would not take the successor of qits_prod-qits-projects-goservice, so it was not removed: no-space",
			"runs on. Mend that cause first", "Start the bootstrap again to resume"},
	} {
		http := apitest.New().Answer(pipelineTestEnvDoor, 202, "")
		http.AnswerWith(pipelineTestEnvDeployments, func() api.Response {
			if !pipelineTestEnvCalled(http, pipelineTestEnvDoor) {
				return pipelineTestEnvDeploymentsOf()
			}
			return api.Response{Status: 200, Body: `{"deployments":[{"id":"d-1","applicationName":"qits-projects-goservice","version":"` +
				pipelineTestEnvRelease + `","status":"` + c.status + `","detail":"` + c.detail + `"}]}`}
		})
		b, _ := pipelineTestEnvDeployBoot(t, pipelineTestEnvDeployDocker(nil), http,
			map[string]string{"QITS_DEPLOY_TIMEOUT": "PT0.05S"})
		err := newPipelinePhases(b).seedDeploy(model.Projects).Action(context.Background(), &recorder{})
		if err == nil || !strings.Contains(err.Error(), c.detail) || !strings.Contains(err.Error(), c.want) ||
			strings.Contains(err.Error(), c.not) {
			t.Errorf("%s: %v", c.status, err)
		}
	}
}

// BROKEN OFF BETWEEN THE COPY AND ITS SUCCESSOR (qits-5767): neither is there, and the failure names both and
// the way out. While one of them runs it says nothing of it.
func TestPipelineASeedDeploymentThatLostItsCopyNamesTheWayOut(t *testing.T) {
	for _, c := range []struct {
		name     string
		services []string
		want     string
	}{
		{"idp", []string{"prod-nodes-control"}, "seed-idp"},
		{model.Githost, []string{"prod-nodes-control"}, "seed-stack"},
		{model.Githost, []string{"qits_prod-qits-githost-goservice"}, ""},
		{model.Githost, []string{"prod-qits-githost-goservice"}, ""},
		{"dns", []string{"prod-nodes-control"}, ""}, // it has no copy
		{"idp", nil, ""}, // Docker did not say
	} {
		b := testBoot(t, map[string]string{"QITS_ENV_NAME": "prod"}, proctest.NewScripted(func([]string) proc.ProcessResult {
			return proctest.OK(c.services...)
		}), nil)
		said := newPipelinePhases(b).copyGone(context.Background(), c.name)
		if c.want == "" && said != "" || c.want != "" && (!strings.Contains(said, "("+c.want+")") ||
			!strings.Contains(said, "start the copy again and repeat") || !strings.Contains(said, "never run together") || !strings.Contains(said, "qits_prod-")) {
			t.Errorf("%s with %v: %q", c.name, c.services, said)
		}
	}
	// The next run does start it: neither is there, so the stack has it again.
	if plan := pipelineSeedPlan(nil, []string{"prod-nodes-control"}, "prod"); !slices.Contains(plan.Deploy, "prod-qits-githost-goservice") {
		t.Errorf("the stack starts %v", plan.Deploy)
	}
}

// A rerun after the train: a newer release is live, and the seed does not replace it.
func TestPipelineASeedIsNotHandedOverWhenANewerReleaseIsLive(t *testing.T) {
	http := apitest.New().Answer(pipelineTestEnvDeployments, 200, pipelineTestEnvDeploymentsOf(
		pipelineTestEnvRow("d-9", "qits-projects-goservice", "2099.101.1", "ACTIVE", "prod-qits-projects-goservice")).Body)
	b, temp := pipelineTestEnvDeployBoot(t, pipelineTestEnvDeployDocker([]string{
		"prod-qits-projects-goservice.1.abc|qits/qits-projects-goservice:2099.101.1@sha256:abc|Up 3 hours (healthy)"}), http, nil)
	pc := &recorder{}

	if err := newPipelinePhases(b).seedDeploy(model.Projects).Action(context.Background(), pc); err != nil {
		t.Fatal(err)
	}

	if pipelineTestEnvCalled(http, pipelineTestEnvDoor) {
		t.Error("handed over")
	}
	if strings.Contains(pipelineTestEnvRecordedState(t, temp), "SEED_DEPLOYED_") {
		t.Error("recorded")
	}
	if len(pc.notes) == 0 || pc.notes[len(pc.notes)-1] != "already live at 2099.101.1, newer than the seed's "+
		pipelineTestEnvRelease {
		t.Errorf("notes = %q", pc.notes)
	}
}

// AFTER unwrap (qits-5129): the newer release's row is still ACTIVE, but its service is gone, and
// the deployer never deploys it again by itself. The seed is handed over at its own version.
func TestPipelineAfterUnwrapANewerRowWithoutItsServiceGetsTheSeedHandedOver(t *testing.T) {
	http := apitest.New().Answer(pipelineTestEnvDoor, 202, "")
	http.AnswerWith(pipelineTestEnvDeployments, func() api.Response {
		newer := pipelineTestEnvRow("d-9", "qits-projects-goservice", "2099.101.1", "ACTIVE", "prod-qits-projects-goservice")
		if pipelineTestEnvCalled(http, pipelineTestEnvDoor) {
			return pipelineTestEnvDeploymentsOf(pipelineTestEnvRow("d-10", "qits-projects-goservice",
				pipelineTestEnvRelease, "ACTIVE", "prod-qits-projects-goservice"), newer)
		}
		return pipelineTestEnvDeploymentsOf(newer)
	})
	// Another version's task, and the newer one's name with no serving status, are no proof.
	b, temp := pipelineTestEnvDeployBoot(t, pipelineTestEnvDeployDocker([]string{
		"prod-qits-projects-goservice.1.abc|qits/qits-projects-goservice:2026.1.1|Up 3 hours (healthy)",
		"prod-qits-projects-goservice.1.def|qits/qits-projects-goservice:2099.101.1|Restarting (1) 4 seconds ago"}), http, nil)
	pc := &recorder{}

	if err := newPipelinePhases(b).seedDeploy(model.Projects).Action(context.Background(), pc); err != nil {
		t.Fatal(err)
	}

	if n := pipelineTestEnvCount(http, pipelineTestEnvDoor); n != 1 {
		t.Fatalf("door posted %d times", n)
	}
	if got := http.Bodies[pipelineTestEnvDoor]; !strings.Contains(got, `"version":"`+pipelineTestEnvRelease+`"`) {
		t.Errorf("door body %s", got)
	}
	if !strings.Contains(pipelineTestEnvRecordedState(t, temp), "SEED_DEPLOYED_QITS_PROJECTS_GOSERVICE="+pipelineTestEnvRelease) {
		t.Error("not recorded")
	}
	if !pipelineTestTrainLogged(pc, "ACTIVE row at 2099.101.1 but its service is gone") {
		t.Errorf("logs = %q", pc.logs)
	}
}

// --- the private names before qits-dns (qits-3261) ------------------------------------------

// pipelineTestEnvSeedRecordBoot is seedRecordBoot: a boot whose daemon holds qits-idp with the
// idp's VIP on qits-private.
func pipelineTestEnvSeedRecordBoot(t *testing.T, http *apitest.Canned) *Boot {
	env := pipelineTestEnvDomain()
	env["QITS_DNS_HETZNER_TOKEN"] = pipelineTestEnvHetznerToken
	b, _ := pipelineTestEnvRunnerBoot(t, proctest.NewScripted(func(argv []string) proc.ProcessResult {
		line := strings.Join(argv, " ")
		switch {
		case strings.HasPrefix(line, "docker network inspect --format {{.Id}} qits-private"):
			return proctest.OK("ovl0123456789")
		case strings.HasPrefix(line, "docker service ls -q --filter label="+
			"qits.platform.deployments.app-name=qits-idp"):
			return proctest.OK("svcidp01")
		case strings.HasPrefix(line, "docker service inspect") && strings.HasSuffix(line, "svcidp01"):
			return proctest.OK("ingressid 10.0.0.4/24", "ovl0123456789 "+pipelineTestEnvIdpVIP+"/20")
		}
		return proctest.Failed("unscripted: " + line)
	}), http, env)
	return b
}

// AFTER THE IDP'S SEED DEPLOY, idp.qits IS IN THE ZONE IN qits-dns'S OWN SHAPE: A with the VIP on
// qits-private, qits-exposure=private, TTL 60. qits-dns's full pass wants exactly that and changes
// nothing.
func TestPipelineTheIdpsPrivateNameIsWrittenInQitsDnsShape(t *testing.T) {
	http := apitest.New().
		Answer(pipelineTestEnvZonePage("private"), 200, pipelineTestEnvRrsets()).
		Answer(pipelineTestEnvZonePage("public"), 200, pipelineTestEnvRrsets(
			pipelineTestEnvRrset("node", "A", "203.0.113.7"),
			pipelineTestEnvRrset("registry.qits", "CNAME", "node.qits-dev.eu."))).
		Answer("POST "+pipelineTestEnvZone, 201, "{}")
	pc := &recorder{}

	if err := newPipelinePhases(pipelineTestEnvSeedRecordBoot(t, http)).seedRecord(context.Background(), pc,
		"idp", "qits-idp-goservice"); err != nil {
		t.Fatal(err)
	}

	body := pipelineJSON(http.Bodies["POST "+pipelineTestEnvZone])
	if api.Text(body, "name") != "idp.qits" || api.Text(body, "type") != "A" ||
		body.Path("ttl").AsInt(0) != 60 ||
		api.Text(body.Path("labels"), "qits-exposure") != "private" ||
		api.Text(body.Path("records").At(0), "value") != pipelineTestEnvIdpVIP {
		t.Errorf("body %s", http.Bodies["POST "+pipelineTestEnvZone])
	}
	if got := http.Headers["POST "+pipelineTestEnvZone]["Authorization"]; got != "Bearer "+pipelineTestEnvHetznerToken {
		t.Errorf("authorization %q", got)
	}
	if pipelineTestEnvAnyLine(pc.logs, func(l string) bool { return strings.Contains(l, pipelineTestEnvHetznerToken) }) {
		t.Error("the token was printed")
	}
}

func pipelineTestEnvCallsAre(t *testing.T, http *apitest.Canned, want ...string) {
	t.Helper()
	if strings.Join(http.Calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls\n%s\nwant\n%s", strings.Join(http.Calls, "\n"), strings.Join(want, "\n"))
	}
}

// The record already right: nothing is written, as qits-dns would write nothing.
func TestPipelineARightRecordIsNotWritten(t *testing.T) {
	http := apitest.New().
		Answer(pipelineTestEnvZonePage("private"), 200, pipelineTestEnvRrsets(
			pipelineTestEnvOwned("idp.qits", "A", pipelineTestEnvIdpVIP, "private", 60))).
		Answer(pipelineTestEnvZonePage("public"), 200, pipelineTestEnvRrsets())

	if err := newPipelinePhases(pipelineTestEnvSeedRecordBoot(t, http)).seedRecord(context.Background(),
		&recorder{}, "idp", "qits-idp-goservice"); err != nil {
		t.Fatal(err)
	}

	pipelineTestEnvCallsAre(t, http, pipelineTestEnvZonePage("private"), pipelineTestEnvZonePage("public"))
}

// A rebootstrap's record with the old VIP is set in place, as qits-dns sets it.
func TestPipelineAStaleVipIsSetInPlace(t *testing.T) {
	set := "POST " + pipelineTestEnvZone + "/idp.qits/A/actions/set_records"
	http := apitest.New().
		Answer(pipelineTestEnvZonePage("private"), 200, pipelineTestEnvRrsets(
			pipelineTestEnvOwned("idp.qits", "A", "10.231.1.1", "private", 60))).
		Answer(pipelineTestEnvZonePage("public"), 200, pipelineTestEnvRrsets()).
		Answer(set, 201, "{}")

	if err := newPipelinePhases(pipelineTestEnvSeedRecordBoot(t, http)).seedRecord(context.Background(),
		&recorder{}, "idp", "qits-idp-goservice"); err != nil {
		t.Fatal(err)
	}

	pipelineTestEnvCallsAre(t, http, pipelineTestEnvZonePage("private"), pipelineTestEnvZonePage("public"), set)
	if got := api.Text(pipelineJSON(http.Bodies[set]).Path("records").At(0), "value"); got != pipelineTestEnvIdpVIP {
		t.Errorf("set %q", got)
	}
}

// An owned CNAME at the name is deleted and the A created back to back, as qits-dns does.
func TestPipelineAnOwnedCnameIsSwitchedToTheAddress(t *testing.T) {
	del := "DELETE " + pipelineTestEnvZone + "/idp.qits/CNAME"
	http := apitest.New().
		Answer(pipelineTestEnvZonePage("private"), 200, pipelineTestEnvRrsets()).
		Answer(pipelineTestEnvZonePage("public"), 200, pipelineTestEnvRrsets(
			pipelineTestEnvOwned("idp.qits", "CNAME", "node.qits-dev.eu.", "public", 60))).
		Answer(del, 204, "").
		Answer("POST "+pipelineTestEnvZone, 201, "{}")

	if err := newPipelinePhases(pipelineTestEnvSeedRecordBoot(t, http)).seedRecord(context.Background(),
		&recorder{}, "idp", "qits-idp-goservice"); err != nil {
		t.Fatal(err)
	}

	pipelineTestEnvCallsAre(t, http, pipelineTestEnvZonePage("private"), pipelineTestEnvZonePage("public"),
		del, "POST "+pipelineTestEnvZone)
}

// An unlabelled record at the name is a person's: a warning, and nothing changed.
func TestPipelineAnUnlabelledRecordIsLeftAlone(t *testing.T) {
	http := apitest.New().
		Answer(pipelineTestEnvZonePage("private"), 200, pipelineTestEnvRrsets()).
		Answer(pipelineTestEnvZonePage("public"), 200, pipelineTestEnvRrsets()).
		Answer("POST "+pipelineTestEnvZone, 409, `{"error":{"code":"uniqueness_error"}}`)
	pc := &recorder{}

	if err := newPipelinePhases(pipelineTestEnvSeedRecordBoot(t, http)).seedRecord(context.Background(), pc,
		"idp", "qits-idp-goservice"); err != nil {
		t.Fatal(err)
	}

	if !pipelineTestEnvLogged(pc, "!! ", "unlabelled record at idp.qits") {
		t.Errorf("logs %v", pc.logs)
	}
}

// THE NEXT DEPLOYMENT WAITS FOR THE NEW ADDRESS (qits-4838): until the zone's servers answer it,
// and then for as long as a resolver may keep the old one.
func TestPipelineAMovedNameIsWaitedForUntilTheOldAddressIsGone(t *testing.T) {
	http := apitest.New().
		Answer(pipelineTestEnvZonePage("private"), 200, pipelineTestEnvRrsets(
			pipelineTestEnvOwned("idp.qits", "A", "10.231.1.1", "private", 60))).
		Answer(pipelineTestEnvZonePage("public"), 200, pipelineTestEnvRrsets()).
		Answer("POST "+pipelineTestEnvZone+"/idp.qits/A/actions/set_records", 201, "{}")
	b := pipelineTestEnvSeedRecordBoot(t, http)
	// The Java test waited on the config's default poll; a short one keeps this test fast.
	b.Config.PollInterval = 20 * time.Millisecond
	asked := 0
	var served time.Time
	b.zoneServers = pipelineTestEnvZoneFunc(func(_, name string) map[string][]string {
		if name != "idp.qits.qits-dev.eu" {
			t.Errorf("asked %s", name)
		}
		asked++
		if asked < 3 {
			return map[string][]string{"ns1.": {pipelineTestEnvIdpVIP}, "ns2.": {"10.231.1.1"}}
		}
		served = time.Now()
		return map[string][]string{"ns1.": {pipelineTestEnvIdpVIP}, "ns2.": {pipelineTestEnvIdpVIP}}
	})
	b.recordTTL = 200 * time.Millisecond
	pc := &recorder{}

	if err := newPipelinePhases(b).seedRecord(context.Background(), pc, "idp", "qits-idp-goservice"); err != nil {
		t.Fatal(err)
	}

	if asked != 3 {
		t.Errorf("asked %d times", asked)
	}
	if since := time.Since(served); since < 200*time.Millisecond {
		t.Errorf("passed %s after it was served", since)
	}
	if pipelineTestEnvWarned(pc) {
		t.Errorf("warned: %v", pc.logs)
	}
}

// EVERY NAME IS THERE BEFORE THE FIRST DEPLOYMENT ASKS (qits-4838), with the address of the seed
// service that answers now. qits-release has no seed service, so it is left out.
func TestPipelineTheNamesAreWrittenForTheSeedServicesBeforeTheFirstDeployment(t *testing.T) {
	http := apitest.New().
		Answer(pipelineTestEnvZonePage("private"), 200, pipelineTestEnvRrsets()).
		Answer(pipelineTestEnvZonePage("public"), 200, pipelineTestEnvRrsets()).
		Answer("POST "+pipelineTestEnvZone, 201, "{}")
	env := pipelineTestEnvDomain()
	env["QITS_DNS_HETZNER_TOKEN"] = pipelineTestEnvHetznerToken
	env["QITS_POLL_INTERVAL"] = "PT0.001S"
	b, _ := pipelineTestEnvRunnerBoot(t, proctest.NewScripted(func(argv []string) proc.ProcessResult {
		line := strings.Join(argv, " ")
		switch {
		case strings.HasPrefix(line, "docker network inspect --format {{.Id}} qits-private"):
			return proctest.OK("ovl0123456789")
		case strings.HasPrefix(line, "docker service inspect"):
			if strings.HasSuffix(line, "qits-release") {
				return proctest.Failed("no such service")
			}
			return proctest.OK("ovl0123456789 " + pipelineTestEnvIdpVIP + "/20")
		}
		// No service carries the deployer's label yet.
		return proctest.OK()
	}), http, env)
	var asked []string
	b.zoneServers = pipelineTestEnvZoneFunc(func(_, name string) map[string][]string {
		asked = append(asked, name)
		return map[string][]string{"ns1.": {pipelineTestEnvIdpVIP}}
	})
	pc := &recorder{}

	if err := newPipelinePhases(b).seedNames().Action(context.Background(), pc); err != nil {
		t.Fatal(err)
	}

	want := []string{"idp.qits.qits-dev.eu", "certificates.qits.qits-dev.eu",
		"projects.qits.qits-dev.eu", "workspaces.qits.qits-dev.eu",
		"events.qits.qits-dev.eu", "githost.qits.qits-dev.eu"}
	if strings.Join(asked, ",") != strings.Join(want, ",") {
		t.Errorf("asked %v", asked)
	}
	if n := pipelineTestEnvCount(http, "POST "+pipelineTestEnvZone); n != 6 {
		t.Errorf("%d writes", n)
	}
	if !pipelineTestEnvLogged(pc, "", "release.qits waits for its deployment") {
		t.Errorf("logs %v", pc.logs)
	}
}

// An application deployed after qits-dns writes nothing: qits-dns writes its name.
func TestPipelineAnApplicationAfterQitsDnsWritesNothing(t *testing.T) {
	http := apitest.New()

	if err := newPipelinePhases(pipelineTestEnvSeedRecordBoot(t, http)).seedRecord(context.Background(),
		&recorder{}, "mirror", "qits-mirror"); err != nil {
		t.Fatal(err)
	}

	if len(http.Calls) != 0 {
		t.Errorf("calls %v", http.Calls)
	}
}

// THE REGISTRY LEAVES THIS HOST'S 443 WITH ITS SEED DEPLOY (qits-5772): the record that dns-records wrote, with
// this host's address, gets the one on qits-private and becomes a private name. Only then does the wait end.
func TestPipelineTheRegistrysNameMovesToItsPrivateAddress(t *testing.T) {
	http := apitest.New().
		Answer(pipelineTestEnvZonePage("private"), 200, pipelineTestEnvRrsets()).
		Answer(pipelineTestEnvZonePage("public"), 200, pipelineTestEnvRrsets(
			pipelineTestEnvRrset("registry.qits", "A", "203.0.113.7"))).
		Answer("POST "+pipelineTestEnvZone+"/registry.qits/A/actions/set_records", 201, "{}").
		Answer("PUT "+pipelineTestEnvZone+"/registry.qits/A", 200, "{}")
	b := pipelineTestEnvSeedRecordBoot(t, http)
	b.Runner = pipelineTestPrivateService("qits-artifacts-goservice")
	b.recordTTL = 0
	served := []string{"203.0.113.7", pipelineTestEnvIdpVIP}
	b.zoneServers = pipelineTestEnvZoneFunc(func(_, name string) map[string][]string {
		if name != "registry.qits.qits-dev.eu" {
			t.Errorf("asked for %s", name)
		}
		now := served[0]
		if len(served) > 1 {
			served = served[1:]
		}
		return map[string][]string{"ns1.": {now}}
	})

	if err := newPipelinePhases(b).seedRecord(context.Background(), &recorder{}, model.Artifacts, model.Application(model.Artifacts)); err != nil {
		t.Fatal(err)
	}

	if body := http.Bodies["POST "+pipelineTestEnvZone+"/registry.qits/A/actions/set_records"]; !strings.Contains(body, pipelineTestEnvIdpVIP) {
		t.Errorf("records %s", body)
	}
	if body := http.Bodies["PUT "+pipelineTestEnvZone+"/registry.qits/A"]; !strings.Contains(body, `"private"`) {
		t.Errorf("label %s", body)
	}
	if len(served) != 1 {
		t.Error("it did not wait for the new address")
	}
}

// nodes-control's name is there from its own seed deploy on (qits-5772): the agent joins at it for good.
func TestPipelineNodesControlsNameIsWrittenWithItsSeedDeploy(t *testing.T) {
	http := apitest.New().
		Answer(pipelineTestEnvZonePage("private"), 200, pipelineTestEnvRrsets()).
		Answer(pipelineTestEnvZonePage("public"), 200, pipelineTestEnvRrsets()).
		Answer("POST "+pipelineTestEnvZone, 201, "{}")
	b := pipelineTestEnvSeedRecordBoot(t, http)
	b.Runner = pipelineTestPrivateService(model.Application(model.NodesControl))
	b.recordTTL = 0
	b.zoneServers = pipelineTestEnvZoneFunc(func(string, string) map[string][]string {
		return map[string][]string{"ns1.": {pipelineTestEnvIdpVIP}}
	})

	if err := newPipelinePhases(b).seedRecord(context.Background(), &recorder{}, model.NodesControl, model.Application(model.NodesControl)); err != nil {
		t.Fatal(err)
	}

	body := pipelineJSON(http.Bodies["POST "+pipelineTestEnvZone])
	if api.Text(body, "name") != "nodes" || api.Text(body.Path("records").At(0), "value") != pipelineTestEnvIdpVIP {
		t.Errorf("body %s", http.Bodies["POST "+pipelineTestEnvZone])
	}
}

// pipelineTestPrivateService is a Docker whose one service on qits-private is application.
func pipelineTestPrivateService(application string) proc.Runner {
	return proctest.NewScripted(func(argv []string) proc.ProcessResult {
		line := strings.Join(argv, " ")
		switch {
		case strings.HasPrefix(line, "docker network inspect --format {{.Id}} qits-private"):
			return proctest.OK("ovl0123456789")
		case strings.HasPrefix(line, "docker service ls -q --filter label=qits.platform.deployments.app-name="+application):
			return proctest.OK("svc01")
		case strings.HasPrefix(line, "docker service inspect") && strings.HasSuffix(line, "svc01"):
			return proctest.OK("ovl0123456789 " + pipelineTestEnvIdpVIP + "/20")
		}
		return proctest.Failed("unscripted: " + line)
	})
}
