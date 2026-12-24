//go:build port_pipeline || pipeline_s5

package phases

import (
	"context"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
)

func pipelineTestTargetConnected(b *Boot) error {
	return newPipelinePhases(b).localhostTargetConnected().Action(context.Background(), &recorder{})
}

// pipelineTestTargetSequence answers each of answers once, the last for good.
func pipelineTestTargetSequence(answers ...string) func() api.Response {
	return func() api.Response {
		body := answers[0]
		if len(answers) > 1 {
			answers = answers[1:]
		}
		return api.Response{Status: 200, Body: body}
	}
}

// Connected, quarantined, greenlit with the bootstrap's own bearer — no forwarded identity pair
// (qits-1333) — then proven in service.
func TestPipelineAConnectedQuarantinedTargetIsGreenlit(t *testing.T) {
	f := pipelineTestTargetNew(t)
	greenlight := "POST " + pipelineTestTargetTargets + "/" + pipelineTestTargetRunnerID + "/greenlight"
	http := apitest.New().
		AnswerWith("GET "+pipelineTestTargetTargets, pipelineTestTargetSequence(
			pipelineTestTargetListing(pipelineTestTargetRow(pipelineTestTargetRunnerID, "localhost", true,
				true, "2026-10-23T10:00:00Z", pipelineTestTargetQuarantined)),
			pipelineTestTargetListing(pipelineTestTargetRow(pipelineTestTargetRunnerID, "localhost", true,
				true, "2026-10-23T10:00:00Z", `"quarantined":false`)))).
		Answer(greenlight, 200, "{}")
	b := f.tgBoot(pipelineTestTargetDocker(nil, true, true), http)
	b.State.TargetID = pipelineTestTargetRunnerID

	pipelineTestTargetNoErr(t, pipelineTestTargetConnected(b))

	pipelineTestTargetEqual(t, "calls", pipelineTestTargetBeyondTheBearer(http),
		[]string{"GET " + pipelineTestTargetTargets, greenlight, "GET " + pipelineTestTargetTargets})
	headers := http.Headers[greenlight]
	if headers["Authorization"] != "Bearer bootstrap-bearer" {
		t.Errorf("bearer %q", headers["Authorization"])
	}
	for _, key := range []string{"X-Qits-User", "X-Qits-Roles"} {
		if _, ok := headers[key]; ok {
			t.Errorf("forwarded %s", key)
		}
	}
}

// A slow start is waited out like its neighbours' (qits-4849): not QITS_HEALTH_TIMEOUT.
func TestPipelineATargetHasTheEdgesTimeToConnect(t *testing.T) {
	f := pipelineTestTargetNew(t)
	reads := 0
	http := apitest.New().AnswerWith("GET "+pipelineTestTargetTargets, func() api.Response {
		reads++
		return api.Response{Status: 200, Body: pipelineTestTargetListing(pipelineTestTargetRow(
			pipelineTestTargetRunnerID, "localhost", true, reads > 3, "2026-10-23T10:00:00Z",
			`"quarantined":false`))}
	})
	b := f.phaseBoot(pipelineTestTargetDocker(nil, true, true), http, map[string]string{
		"QITS_HEALTH_TIMEOUT": "PT0S", "QITS_POLL_INTERVAL": "PT0.001S", "QITS_EDGE_READY_TIMEOUT": "PT5S"})
	b.State.TargetID = pipelineTestTargetRunnerID

	pipelineTestTargetNoErr(t, pipelineTestTargetConnected(b))

	if reads != 4 {
		t.Errorf("%d reads", reads)
	}
}

// A target already in service is not greenlit again: its health is qits-system's to keep.
func TestPipelineATargetAlreadyInServiceIsNotGreenlitAgain(t *testing.T) {
	f := pipelineTestTargetNew(t)
	http := apitest.New().Answer("GET "+pipelineTestTargetTargets, 200, pipelineTestTargetListing(
		pipelineTestTargetRow(pipelineTestTargetRunnerID, "localhost", true, true, "2026-10-23T10:00:00Z",
			`"quarantined":false`)))
	b := f.tgBoot(pipelineTestTargetDocker(nil, true, true), http)
	b.State.TargetID = pipelineTestTargetRunnerID

	pipelineTestTargetNoErr(t, pipelineTestTargetConnected(b))

	pipelineTestTargetEqual(t, "calls", pipelineTestTargetBeyondTheBearer(http),
		[]string{"GET " + pipelineTestTargetTargets})
}

// Still quarantined after the greenlight: the boot stops, naming the target's own reason.
func TestPipelineATargetStillQuarantinedAfterTheGreenlightStopsTheBoot(t *testing.T) {
	f := pipelineTestTargetNew(t)
	greenlight := "POST " + pipelineTestTargetTargets + "/" + pipelineTestTargetRunnerID + "/greenlight"
	http := apitest.New().
		Answer("GET "+pipelineTestTargetTargets, 200, pipelineTestTargetListing(pipelineTestTargetRow(
			pipelineTestTargetRunnerID, "localhost", true, true, "2026-10-23T10:00:00Z",
			pipelineTestTargetQuarantined))).
		Answer(greenlight, 200, "{}")
	b := f.tgBoot(pipelineTestTargetDocker(nil, true, true), http)
	b.State.TargetID = pipelineTestTargetRunnerID

	pipelineTestTargetErr(t, pipelineTestTargetConnected(b), "still quarantined",
		"awaiting its first health check")
}

var pipelineTestTargetOffering = pipelineTestTargetRow(pipelineTestTargetRunnerID, "localhost", true,
	true, "2026-10-23T10:00:00Z", `"releaseMemory":{"total":10240}`)

func pipelineTestTargetMirrorHealth(requestID, routing string, artifacts bool, detail string) string {
	return `{"requestId":"` + requestID + `","checks":[{"name":"docker"},` +
		`{"name":"nodeMirror","ok":true,"detail":"` + detail + `","data":` +
		`{"routing":"` + routing + `","artifacts":{"routed":` + pipelineTestTargetBool(artifacts) +
		`}}}]}`
}

// pipelineTestTargetMirrorHTTP is the target's doors with a runner whose health answers are
// health, the last for good.
func pipelineTestTargetMirrorHTTP(listing string, health ...string) *apitest.Canned {
	return apitest.New().Answer("GET "+pipelineTestTargetTargets, 200, listing).
		Answer("POST "+pipelineTestTargetTargets+"/"+pipelineTestTargetRunnerID+"/healthcheck", 202,
			`{"requestId":"mine"}`).
		AnswerWith("GET "+pipelineTestTargetTargets+"/"+pipelineTestTargetRunnerID+"/health",
			pipelineTestTargetSequence(health...))
}

func pipelineTestTargetAwaitMirrors(t *testing.T, http *apitest.Canned) error {
	f := pipelineTestTargetNew(t)
	b := f.phaseBoot(pipelineTestTargetDocker(nil, true, true), http, map[string]string{
		"QITS_POLL_INTERVAL": "PT0.001S", "QITS_EDGE_READY_TIMEOUT": "PT0.2S"})
	b.State.TargetID = pipelineTestTargetRunnerID
	b.State.TargetName = "localhost"
	return newPipelinePhases(b).localhostTargetMirrors().Action(context.Background(), &recorder{})
}

// The train starts once git AND artifacts are routed, by a check this phase asked for.
func TestPipelineTheTrainWaitsForTheNodesMirrors(t *testing.T) {
	http := pipelineTestTargetMirrorHTTP(pipelineTestTargetListing(pipelineTestTargetOffering),
		pipelineTestTargetMirrorHealth("before-the-restart", "mirror", true, "old"),
		pipelineTestTargetMirrorHealth("mine", "githost", false, "starting"),
		pipelineTestTargetMirrorHealth("mine", "mirror", false, "git only"),
		pipelineTestTargetMirrorHealth("mine", "mirror", true, "both"))

	pipelineTestTargetNoErr(t, pipelineTestTargetAwaitMirrors(t, http))

	health := 0
	for _, call := range http.Calls {
		if strings.HasSuffix(call, "/health") {
			health++
		}
	}
	if health != 4 {
		t.Errorf("%d health reads", health)
	}
}

// A mirror that never serves ends the wait, saying what the runner said is missing.
func TestPipelineAMirrorThatNeverServesIsNamed(t *testing.T) {
	pipelineTestTargetErr(t, pipelineTestTargetAwaitMirrors(t, pipelineTestTargetMirrorHTTP(
		pipelineTestTargetListing(pipelineTestTargetOffering), pipelineTestTargetMirrorHealth("mine",
			"unwritten", false, "node mirror on, qits-system-runner-mirror-7c1d2f0e absent"))),
		"gave up waiting for the node mirror of target localhost",
		"qits-system-runner-mirror-7c1d2f0e absent", "No release step starts on this host")
}

// Without release memory anywhere the train would wait for ever; with it elsewhere it runs.
func TestPipelineATargetWithoutReleaseMemoryStopsTheBootUnlessAnotherOffersSome(t *testing.T) {
	none := pipelineTestTargetRow(pipelineTestTargetRunnerID, "localhost", true, true, "", `"releaseMemory":null`)
	pipelineTestTargetErr(t, pipelineTestTargetAwaitMirrors(t, pipelineTestTargetMirrorHTTP(
		pipelineTestTargetListing(none), "{}")),
		"qits targets update --target localhost --release-memory 10240")
	pipelineTestTargetSkip(t, pipelineTestTargetAwaitMirrors(t, pipelineTestTargetMirrorHTTP(
		pipelineTestTargetListing(none, pipelineTestTargetRow(pipelineTestTargetOtherID, "node-2", true,
			true, "", `"releaseMemory":{"total":13000}`)), "{}")))
}

// One poll: only OUR target, and only once connected.
func TestPipelineTheTargetConnectionPollWaitsForOurConnectedTarget(t *testing.T) {
	listing := func(rows ...string) api.Response {
		return api.Response{Status: 200, Body: pipelineTestTargetListing(rows...)}
	}
	for _, c := range []struct {
		listing  api.Response
		observed string
	}{
		{listing(), "qits-system lists no target " + pipelineTestTargetRunnerID},
		{listing(pipelineTestTargetRow(pipelineTestTargetOtherID, "localhost", true, true, "", "")),
			"qits-system lists no target " + pipelineTestTargetRunnerID},
		{listing(pipelineTestTargetRow(pipelineTestTargetRunnerID, "localhost", true, false, "", "")),
			"registered, not connected"},
	} {
		poll := pipelineTargetConnection(c.listing, pipelineTestTargetRunnerID)
		if poll.Ready || poll.Observed != c.observed {
			t.Errorf("%s: %+v", c.observed, poll)
		}
	}
	poll := pipelineTargetConnection(listing(pipelineTestTargetRow(pipelineTestTargetRunnerID,
		"localhost", true, true, "", "")), pipelineTestTargetRunnerID)
	if !poll.Ready || poll.Value.IsMissing() {
		t.Errorf("connected: %+v", poll)
	}
}
