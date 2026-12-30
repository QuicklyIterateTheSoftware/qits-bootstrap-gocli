package phases

import (
	"context"
	"errors"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// --- a version the deployer refuses after it took it (qits-5531) ----------------------------
//
// The door answers 202, no deployment row comes, and the reason is on a deployment request.

const pipelineTestTagGone = "[not deployed: the git host has no tag of the repository]"

// pipelineTestRequestsOf is the read of the deployment requests of a version.
func pipelineTestRequestsOf(repoID, version string) string {
	return "GET http://prod-qits-deployments-goservice:8080/deployments/api/deployment-requests?repoId=" +
		repoID + "&version=" + version
}

// pipelineTestNoRequests is a deployer without a deployment request of what the tests hand over.
func pipelineTestNoRequests(http *apitest.Canned) {
	for _, call := range []string{
		pipelineTestRequestsOf(pipelineTestEnvStorageID, pipelineTestEnvRelease),
		pipelineTestRequestsOf(pipelineTestEnvStorageID, pipelineTestTrainVersion),
		pipelineTestRequestsOf("s-maintenance", pipelineTestEnvRelease),
		pipelineTestRequestsOf("s-orchestrator", pipelineTestEnvRelease),
	} {
		http.Answer(call, 200, pipelineTestRequests())
	}
}

func pipelineTestRequests(requests ...string) string {
	return `{"deploymentRequests":[` + strings.Join(requests, ",") + `]}`
}

// pipelineTestRequest is one request as the deployer answers it. settled and declinedBy are "" for null.
func pipelineTestRequest(id, application, gate, settled, reason, declinedBy string) string {
	text := func(s string) string {
		if s == "" {
			return "null"
		}
		return `"` + s + `"`
	}
	return `{"id":"` + id + `","applicationName":"` + application + `","qualityGate":"` + gate +
		`","gateSettledAt":` + text(settled) + `,"gateDetail":` + text(reason) + `,"declinedBy":` + text(declinedBy) + `}`
}

func pipelineTestRefusal(id, application string) string {
	return pipelineTestRequest(id, application, "UNMET", "2026-12-27T15:00:00Z", pipelineTestTagGone, "")
}

func pipelineTestHanded(before string) handedOver {
	return handedOver{repoID: pipelineTestEnvStorageID, application: "qits-projects-goservice",
		version: pipelineTestEnvRelease, before: before}
}

// pipelineTestAfterDoor answers call with before, and with after once a version was handed over.
func pipelineTestAfterDoor(http *apitest.Canned, call, before, after string) {
	http.AnswerWith(call, func() api.Response {
		if pipelineTestEnvCalled(http, pipelineTestEnvDoor) {
			return api.Response{Status: 200, Body: after}
		}
		return api.Response{Status: 200, Body: before}
	})
}

// pipelineTestSeedDeploy runs the seed deploy of qits-system with a deploy timeout that a wait not
// ended by an answer runs into.
func pipelineTestSeedDeploy(t *testing.T, answers func(http *apitest.Canned)) (*recorder, error) {
	t.Helper()
	http := apitest.New().Answer(pipelineTestEnvDoor, 202, "").
		Answer(pipelineTestEnvDeployments, 200, `{"deployments":[]}`)
	b, _ := pipelineTestEnvDeployBoot(t, pipelineTestEnvDeployDocker(nil), http, nil)
	answers(http)
	pc := &recorder{}
	return pc, newPipelinePhases(b).seedDeploy(model.Projects).Action(context.Background(), pc)
}

func pipelineTestIsRefusal(t *testing.T, err error) {
	t.Helper()
	pipelineTestTrainWant(t, err, "the deployer refused qits-projects-goservice ", pipelineTestTagGone, "correct the cause first")
	if strings.Contains(err.Error(), "QITS_DEPLOY_TIMEOUT") || strings.Contains(err.Error(), "to resume") ||
		strings.Contains(err.Error(), "Rerun") {
		t.Errorf("advises a rerun, or timed out: %v", err)
	}
}

var pipelineTestSystemRequests = pipelineTestRequestsOf(pipelineTestEnvStorageID, pipelineTestEnvRelease)

func TestPipelineARefusedSeedStopsTheBootAtOnceWithTheReason(t *testing.T) {
	for name, rows := range map[string]string{
		"no row": `{"deployments":[]}`,
		// It waited for its file first, and the refusal ended that row.
		"a row that waited": pipelineTestEnvDeploymentsOf(pipelineTestEnvRow("d-1", "qits-projects-goservice",
			pipelineTestEnvRelease, "FAILED", "")).Body,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := pipelineTestSeedDeploy(t, func(http *apitest.Canned) {
				pipelineTestAfterDoor(http, pipelineTestEnvDeployments, `{"deployments":[]}`, rows)
				pipelineTestAfterDoor(http, pipelineTestSystemRequests, pipelineTestRequests(),
					pipelineTestRequests(pipelineTestRefusal("r-other", "qits-other"), pipelineTestRefusal("r-1", "qits-projects-goservice")))
			})
			pipelineTestIsRefusal(t, err)
		})
	}
}

// A refusal of an earlier run says nothing of this hand-over: neither while the new one has no
// request yet, nor once it is accepted.
func TestPipelineARefusalOfAnEarlierRunDoesNotEndTheWait(t *testing.T) {
	old := pipelineTestRefusal("r-0", "qits-projects-goservice")
	_, err := pipelineTestSeedDeploy(t, func(http *apitest.Canned) {
		reads := &pipelineTestTrainCounter{}
		http.AnswerWith(pipelineTestEnvDeployments, func() api.Response {
			if pipelineTestEnvCalled(http, pipelineTestEnvDoor) && reads.next() > 3 {
				return pipelineTestEnvDeploymentsOf(pipelineTestEnvRow("d-1", "qits-projects-goservice",
					pipelineTestEnvRelease, "ACTIVE", "c.1"))
			}
			return pipelineTestEnvDeploymentsOf()
		})
		http.AnswerWith(pipelineTestSystemRequests, func() api.Response {
			if reads.count() > 1 {
				return api.Response{Status: 200, Body: pipelineTestRequests(pipelineTestRequest("r-1", "qits-projects-goservice",
					"MET", "2026-12-27T16:00:00Z", "", ""), old)}
			}
			return api.Response{Status: 200, Body: pipelineTestRequests(old)}
		})
	})
	if err != nil {
		t.Fatal(err)
	}

	// Refused again: the new refusal does.
	_, err = pipelineTestSeedDeploy(t, func(http *apitest.Canned) {
		pipelineTestAfterDoor(http, pipelineTestSystemRequests, pipelineTestRequests(old),
			pipelineTestRequests(pipelineTestRefusal("r-1", "qits-projects-goservice"), old))
	})
	pipelineTestIsRefusal(t, err)
}

// A held request is no refusal: the wait goes on, and names what it waits for when it runs out.
func TestPipelineAHeldRequestIsWaitedForAndADeclinedOneIsNot(t *testing.T) {
	_, err := pipelineTestSeedDeploy(t, func(http *apitest.Canned) {
		pipelineTestAfterDoor(http, pipelineTestSystemRequests, pipelineTestRequests(), pipelineTestRequests(
			pipelineTestRequest("r-1", "qits-projects-goservice", "UNMET", "", "held for manual deployment", "")))
	})
	pipelineTestTrainWant(t, err, "QITS_DEPLOY_TIMEOUT", "its deployment request r-1 is held: held for manual deployment")

	_, err = pipelineTestSeedDeploy(t, func(http *apitest.Canned) {
		pipelineTestAfterDoor(http, pipelineTestSystemRequests, pipelineTestRequests(), pipelineTestRequests(
			pipelineTestRequest("r-1", "qits-projects-goservice", "UNMET", "2026-12-27T15:00:00Z", "declined by ops: not now", "ops")))
	})
	pipelineTestTrainWant(t, err, "was declined by ops: not now", "Start the bootstrap again")
}

// The deployer restarts during the wait and lists nothing for a while.
func TestPipelineAnUnreadListOfRequestsIsWaitedPast(t *testing.T) {
	for _, unread := range []api.Response{{Status: 503}, {Status: 200, Body: "{}"}, {Status: 0}} {
		_, err := pipelineTestSeedDeploy(t, func(http *apitest.Canned) {
			reads := &pipelineTestTrainCounter{}
			http.AnswerWith(pipelineTestSystemRequests, func() api.Response {
				if !pipelineTestEnvCalled(http, pipelineTestEnvDoor) {
					return api.Response{Status: 200, Body: pipelineTestRequests()}
				}
				if reads.next() <= 3 {
					return unread
				}
				return api.Response{Status: 200, Body: pipelineTestRequests(pipelineTestRefusal("r-1", "qits-projects-goservice"))}
			})
		})
		pipelineTestIsRefusal(t, err)
	}
}

// Before anything is handed over, a list that is not given stops the phase, like the rows'.
func TestPipelineNothingIsHandedOverWithoutTheEarlierRequests(t *testing.T) {
	var asked *apitest.Canned
	_, err := pipelineTestSeedDeploy(t, func(http *apitest.Canned) {
		http.Answer(pipelineTestSystemRequests, 503, "")
		asked = http
	})
	pipelineTestTrainWant(t, err, "did not list its deploymentRequests")
	if pipelineTestEnvCalled(asked, pipelineTestEnvDoor) {
		t.Error("handed over")
	}
}

// An answer that lacks a field is never read as a refusal, but for a refusal without its reason.
func TestPipelineAnOlderDeployersAnswerIsNoRefusal(t *testing.T) {
	for name, tc := range map[string]struct{ request, want string }{
		"no id": {`{"applicationName":"qits-projects-goservice","qualityGate":"UNMET","gateSettledAt":"x"}`, "QITS_DEPLOY_TIMEOUT"},
		"no gate": {`{"id":"r-1","applicationName":"qits-projects-goservice","gateSettledAt":"x"}`,
			"QITS_DEPLOY_TIMEOUT"},
		"no settled time": {`{"id":"r-1","applicationName":"qits-projects-goservice","qualityGate":"UNMET"}`, "QITS_DEPLOY_TIMEOUT"},
		"no reason": {`{"id":"r-1","applicationName":"qits-projects-goservice","qualityGate":"UNMET","gateSettledAt":"x"}`,
			"it names no reason"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := pipelineTestSeedDeploy(t, func(http *apitest.Canned) {
				pipelineTestAfterDoor(http, pipelineTestSystemRequests, pipelineTestRequests(), pipelineTestRequests(tc.request))
			})
			pipelineTestTrainWant(t, err, tc.want)
		})
	}
}

// The train: a FINALIZED release that does not run, handed over again and refused.
func TestPipelineARefusedReleaseHandedOverAgainStopsTheBootAtOnce(t *testing.T) {
	http := pipelineTestTrainFinalized().Answer(pipelineTestTrainDoor, 202, "").
		Answer(pipelineTestTrainDeployments, 200, `{"deployments":[]}`)
	b := pipelineTestTrainBoot(t, pipelineTestTrainGitWith(), http, nil)
	pipelineTestAfterDoor(http, pipelineTestRequestsOf(pipelineTestTrainStorageID, pipelineTestTrainVersion),
		pipelineTestRequests(), pipelineTestRequests(pipelineTestRefusal("r-1", "qits-projects-goservice")))
	_, err := pipelineTestTrainRun(b, pipelineTestTrainDeploy)
	pipelineTestIsRefusal(t, err)
}

// The rerun of a failed deploy: qits-release may wait for a verdict that came before the rerun.
func TestPipelineARefusedRerunOfAFailedDeployStopsTheBootAtOnce(t *testing.T) {
	failed := pipelineTestTrainRequest("FAILED", `,"version":"`+pipelineTestTrainVersion+`","retryable":true,`+
		`"updatedAt":"2026-12-22T00:00:00Z"`)
	http := pipelineTestTrainFinding(failed, pipelineTestTrainRequest("RELEASED", `,"version":"`+pipelineTestTrainVersion+`"`))
	http.Answer(pipelineTestTrainList, 200, `{"requests":[`+failed+"]}")
	http.Answer(pipelineTestTrainDoor, 202, "").Answer(pipelineTestTrainRerun+"DEPLOY/rerun", 200, "{}")
	b := pipelineTestTrainBoot(t, pipelineTestTrainGit(), http, pipelineTestTrainSoon)
	old := pipelineTestRefusal("r-0", "qits-projects-goservice")
	pipelineTestAfterDoor(http, pipelineTestRequestsOf(pipelineTestTrainStorageID, pipelineTestTrainVersion),
		pipelineTestRequests(old), pipelineTestRequests(pipelineTestRefusal("r-1", "qits-projects-goservice"), old))
	_, err := pipelineTestTrainRun(b, pipelineTestTrainDeploy)
	pipelineTestIsRefusal(t, err)
}

// After the train a refusal only warns, keeps the row, and advises no rerun.
func TestPipelineARefusedRedeploymentAfterTheTrainOnlyWarns(t *testing.T) {
	http := apitest.New().Answer(pipelineTestEnvBumpRows, 200, pipelineTestEnvBumpRowOf(PipelineBumpsHeld))
	b := pipelineTestEnvBumpsBoot(t, http, "ACTIVE")
	http.Answer(pipelineTestEnvDeployments, 200, pipelineTestEnvDeploymentsOf(pipelineTestEnvRow("d-1",
		"qits-maintenance-goservice", pipelineTestEnvRelease, "ACTIVE", "c.1")).Body)
	pipelineTestAfterDoor(http, pipelineTestRequestsOf("s-maintenance", pipelineTestEnvRelease),
		pipelineTestRequests(), pipelineTestRequests(pipelineTestRefusal("r-1", "qits-maintenance-goservice")))
	pc := &recorder{}
	if err := newPipelinePhases(b).bumpsOn().Action(context.Background(), pc); err != nil {
		t.Fatal(err)
	}
	if !pipelineTestEnvLogged(pc, "!! ", pipelineTestTagGone) || !pipelineTestEnvLogged(pc, "!! ", "until its next release") ||
		pipelineTestTrainLogged(pc, "Rerun") {
		t.Errorf("logs %q", pc.logs)
	}
	if pipelineTestEnvCalled(http, "DELETE "+pipelineTestEnvBumpRow) {
		t.Error("the row went")
	}
}

// The refusal reaches the caller as itself, not as a failed wait.
func TestPipelineARefusalIsItsOwnError(t *testing.T) {
	http := apitest.New().Answer(pipelineTestEnvDeployments, 200, `{"deployments":[]}`)
	b, _ := pipelineTestEnvDeployBoot(t, pipelineTestEnvDeployDocker(nil), http, nil)
	http.Answer(pipelineTestSystemRequests, 200, pipelineTestRequests(pipelineTestRefusal("r-1", "qits-projects-goservice")))
	_, err := newPipelinePhases(b).missedDeployment(context.Background(), &recorder{}, pipelineTestHanded("r-0"),
		deploymentBaseline{})
	var refused *deploymentRefused
	var timeout *engine.TimeoutError
	if !errors.As(err, &refused) || errors.As(err, &timeout) {
		t.Errorf("error %v", err)
	}
}
