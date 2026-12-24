//go:build port_pipeline || pipeline_s2

package phases

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/graph"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// --- the train's release requests (qits-4061) — PipelinePhasesTest -----------------------------

func pipelineTestTrainRequestIn(state, extra string) api.Node {
	return pipelineJSON(`{"qualifiedId":"r","state":"` + state + `"` + extra + "}")
}

func pipelineTestTrainHelp(request api.Node, url string) string {
	return pipelineRequestHelp(request, url, "prod", "/srv/qits/.qits-bootstrap.env")
}

func pipelineTestTrainContains(t *testing.T, label, text string, wanted ...string) {
	t.Helper()
	for _, want := range wanted {
		if !strings.Contains(text, want) {
			t.Errorf("%s: %q does not contain %q", label, text, want)
		}
	}
}

func pipelineTestTrainLacks(t *testing.T, label, text string, unwanted ...string) {
	t.Helper()
	for _, bad := range unwanted {
		if strings.Contains(text, bad) {
			t.Errorf("%s: %q contains %q", label, text, bad)
		}
	}
}

// FINALIZED is done, and the version is what later consumers wait for.
func TestPipelineAFinalizedRequestIsDoneWithItsVersion(t *testing.T) {
	verdict := pipelineRequestVerdict(pipelineJSON(`{"qualifiedId":"qits-rr-1","state":"FINALIZED",` +
		`"version":"2026.1217.1","approvalRequired":true,"approvalState":"APPROVED"}`))
	if verdict.Version != "2026.1217.1" || verdict.Stop != "" {
		t.Errorf("verdict = %+v", verdict)
	}
}

// Every state that waits for a person stops the boot with the request's own words.
func TestPipelineARequestThatNeedsAPersonStopsWithItsOwnWords(t *testing.T) {
	for _, state := range []string{"REJECTED", "CONFLICTED", "SOURCE_MISSING", "WITHDRAWN", "OBSOLETE"} {
		verdict := pipelineRequestVerdict(pipelineJSON(`{"qualifiedId":"qits-rr-2","state":"` + state +
			`","detail":"the build failed in qa"}`))
		if want := "qits-rr-2 is " + state + ": the build failed in qa."; verdict.Stop != want {
			t.Errorf("%s: stop = %q, want %q", state, verdict.Stop, want)
		}
		if verdict.Version != "" {
			t.Errorf("%s: version = %q", state, verdict.Version)
		}
	}
}

// A RELEASE THAT qits-release REPEATS BY ITSELF IS WAITED FOR (qits-4849), and no other failure is:
// once it has its version, retryable is a failed deploy, which waits for a person's rerun.
func TestPipelineOnlyAReleaseThatIsRepeatedByItselfIsWaitedFor(t *testing.T) {
	repeated := pipelineRequestVerdict(pipelineTestTrainRequestIn("FAILED",
		`,"detail":"tag refused","retryable":true,"version":null`))
	if repeated.Stop != "" {
		t.Errorf("stop = %q", repeated.Stop)
	}
	if !strings.HasPrefix(repeated.Waiting, "r is FAILED: tag refused") ||
		!strings.Contains(repeated.Waiting, "by itself") {
		t.Errorf("waiting = %q", repeated.Waiting)
	}
	for _, extra := range []string{`,"retryable":false`, `,"retryable":true,"version":"2026.1217.1"`} {
		stop := pipelineRequestVerdict(pipelineTestTrainRequestIn("FAILED", extra)).Stop
		if !strings.HasPrefix(stop, "r is FAILED.") || !strings.Contains(stop, "not retried by itself") {
			t.Errorf("%s: stop = %q", extra, stop)
		}
	}
}

// Which phase a failed request goes on with, and who needs a person instead.
func TestPipelineARerunIsThePhaseThatFailedAndNoneWhereAPersonDecides(t *testing.T) {
	version := `,"version":"2026.1217.1"`
	cases := []struct {
		state, extra string
		want         api.Rerun
	}{
		{"REJECTED", "", api.RerunQA},
		{"FAILED", "", api.RerunPublish},
		{"FAILED", version + `,"release":{"publishState":"FAILED","deployState":"PENDING"}`, api.RerunPublish},
		{"FAILED", `,"retryable":true`, ""},
		{"REJECTED", `,"approvalState":"DECLINED"`, ""},
		{"RELEASED", version + `,"retryable":true,"deployHold":true`, ""},
	}
	for _, deploy := range []string{`,"retryable":true`,
		`,"release":{"publishState":"PASSED","deployState":"FAILED"}`} {
		for _, state := range []string{"FAILED", "RELEASED"} {
			cases = append(cases, struct {
				state, extra string
				want         api.Rerun
			}{state, version + deploy, api.RerunDeploy})
		}
	}
	for _, state := range []string{"CONFLICTED", "SOURCE_MISSING", "WITHDRAWN", "OBSOLETE",
		"PENDING", "FOLDED", "READY", "RELEASED", "FINALIZED"} {
		cases = append(cases, struct {
			state, extra string
			want         api.Rerun
		}{state, "", ""})
	}
	for _, c := range cases {
		if got := pipelineRerunPhase(pipelineTestTrainRequestIn(c.state, c.extra)); got != c.want {
			t.Errorf("%s%s: rerun = %q, want %q", c.state, c.extra, got, c.want)
		}
	}
}

// WHAT A STOPPED REQUEST LEAVES A PERSON WITH (qits-4849): commands for this server, each with the
// bootstrap's own client out of the state file, and no secret in any of them.
func TestPipelineAStoppedRequestNamesCommandsThatNeedNoWebApp(t *testing.T) {
	url := "http://prod-qits-release:8080/release/api/repositories/s-1/release-requests/rr-1"
	rejected := pipelineTestTrainHelp(pipelineTestTrainRequestIn("REJECTED", `,"buildVerdict":{"stepRunId":104}`), url)
	pipelineTestTrainContains(t, "rejected", rejected, "sed -n 's/^IDP_SECRET_",
		"  /srv/qits/.qits-bootstrap.env \\",
		"--network qits-private curlimages/curl -sS -K - \\\n                 "+url+"\n",
		url+"/steps/104/log \\\n                 | sed 's/\\\\n/\\n/g'",
		"-X POST "+url+"/pipeline/QA/rerun",
		"start the bootstrap again")
	pipelineTestTrainLacks(t, "rejected", rejected, "/steps\n")
	// No failed step is named: the list of them comes first.
	pipelineTestTrainContains(t, "failed", pipelineTestTrainHelp(pipelineTestTrainRequestIn("FAILED", ""), url),
		url+"/steps\n", url+"/steps/<id>/log", "/pipeline/PUBLISH/rerun")
	// A DEPLOY rerun alone deploys nothing, so only the bootstrap's is offered.
	deploy := pipelineTestTrainHelp(pipelineTestTrainRequestIn("FAILED", `,"retryable":true,"version":"1"`), url)
	pipelineTestTrainContains(t, "deploy", deploy, "reruns the DEPLOY phase")
	pipelineTestTrainLacks(t, "deploy", deploy, "-X POST")
	pipelineTestTrainContains(t, "conflicted", pipelineTestTrainHelp(pipelineTestTrainRequestIn("CONFLICTED", ""), url),
		"-X POST "+url+"/withdraw")
	obsolete := pipelineTestTrainHelp(pipelineTestTrainRequestIn("OBSOLETE", ""), url)
	pipelineTestTrainContains(t, "obsolete", obsolete, "it opens a new request")
	pipelineTestTrainLacks(t, "obsolete", obsolete, "-X POST")
	folded := pipelineTestTrainHelp(pipelineTestTrainRequestIn("FOLDED", `,"approvalRequired":true`), url)
	pipelineTestTrainContains(t, "folded", folded, "qits release-request approve --project=qits --request=r",
		"IDP_REGISTER_TOKEN")
	pipelineTestTrainLacks(t, "folded", folded, "-X POST")
}

// What an earlier run released and did not finish is taken up; a finished one goes first.
func TestPipelineTheRequestThatReleasedABranchIsFound(t *testing.T) {
	sources := `"sources":[{"name":"b"}]`
	rows := `{"id":"1","state":"OBSOLETE","version":"1",` + sources + `},` +
		`{"id":"2","state":"FAILED","version":null,` + sources + `},` +
		`{"id":"3","state":"FAILED","version":"2","sources":[]}`
	if _, ok := pipelineReleasedIn(pipelineJSON("["+rows+"]"), "b"); ok {
		t.Error("found a request among none that released b")
	}
	for _, state := range []string{"FAILED", "RELEASED"} {
		released := rows + `,{"id":"4","state":"` + state + `","version":"3",` + sources + "}"
		if found, ok := pipelineReleasedIn(pipelineJSON("["+released+"]"), "b"); !ok || found.Path("id").AsText() != "4" {
			t.Errorf("%s: found %v %v, want 4", state, found, ok)
		}
		if found, ok := pipelineReleasedIn(pipelineJSON("["+released+`,{"id":"5","state":"FINALIZED",`+sources+"}]"), "b"); !ok ||
			found.Path("id").AsText() != "5" {
			t.Errorf("%s: found %v %v, want 5", state, found, ok)
		}
	}
}

// A failed deploy leaves the request RELEASED and retryable: that is a stop too.
func TestPipelineAReleasedRequestWhoseDeployFailedStops(t *testing.T) {
	stop := pipelineRequestVerdict(pipelineJSON(`{"qualifiedId":"r","state":"RELEASED",` +
		`"detail":"deployment FAILED","retryable":true}`)).Stop
	pipelineTestTrainContains(t, "failed deploy", stop, "deploy failed: deployment FAILED", "not retried by itself")
	held := pipelineRequestVerdict(pipelineJSON(`{"qualifiedId":"r","state":"RELEASED","deployHold":true,` +
		`"deployHoldBy":"ada","deployHoldReason":"qits-12"}`)).Stop
	if held != "r's deploy is held by ada: qits-12" {
		t.Errorf("held = %q", held)
	}
}

// An approval wait stops the boot and names each requirement that is not satisfied.
func TestPipelineAnApprovalWaitStopsNamingTheRequirement(t *testing.T) {
	verdict := pipelineRequestVerdict(pipelineJSON(`
		{"qualifiedId":"qits-rr-3","state":"FOLDED","approvalRequired":true,
		 "approvalState":"WAITING","approvalRequirements":[
		   {"id":"pact-change","reason":"a pact changed","detail":["pacts/a.json"],
		    "satisfied":false},
		   {"id":"owner","reason":"done","detail":[],"satisfied":true}]}`))
	if want := "qits-rr-3 waits for approval (WAITING): pact-change (a pact changed; pacts/a.json). " +
		"A person approves it, then rerun"; verdict.Stop != want {
		t.Errorf("stop = %q, want %q", verdict.Stop, want)
	}
	if stop := pipelineRequestVerdict(pipelineJSON(`{"qualifiedId":"r","state":"READY",` +
		`"approvalRequired":true,"approvalState":"APPROVED"}`)).Stop; stop != "" {
		t.Errorf("approved: stop = %q", stop)
	}
}

// Anything else moves on by itself: the wait goes on, saying where the request stands.
func TestPipelineAMovingRequestIsWaitedFor(t *testing.T) {
	verdict := pipelineRequestVerdict(pipelineJSON(`{"qualifiedId":"qits-rr-4","state":"PENDING",` +
		`"approvalRequired":false,"queue":{"reason":"behind qits-rr-3"}}`))
	if verdict.Stop != "" || verdict.Version != "" || verdict.Waiting != "qits-rr-4 PENDING — behind qits-rr-3" {
		t.Errorf("verdict = %+v", verdict)
	}
}

// The branch is named after main's commit, so a rerun finds its request again.
func TestPipelineTheBootstrapBranchIsNamedAfterMain(t *testing.T) {
	if got := pipelineBootstrapBranch("abc123"); got != "bootstrap/abc123" {
		t.Errorf("branch = %q", got)
	}
	if !pipelineCarries(pipelineJSON(`{"sources":[{"name":"main"},{"name":"bootstrap/abc123"}]}`), "bootstrap/abc123") {
		t.Error("does not carry its branch")
	}
	if pipelineCarries(pipelineJSON(`{"sources":[{"name":"main"}]}`), "bootstrap/abc123") {
		t.Error("carries a branch it lacks")
	}
	// The file it adds is no build input and nothing under .config/qits.
	if PipelineBootstrapFile != "BOOTSTRAP.md" {
		t.Errorf("file = %q", PipelineBootstrapFile)
	}
	note := pipelineBootstrapNote("abc123")
	if !strings.Contains(note, "abc123") || !strings.HasSuffix(note, "\n") {
		t.Errorf("note = %q", note)
	}
}

var (
	pipelineTestTrainEventstream = graph.Coordinate{Ecosystem: graph.Maven, Name: "eu.wohlben.qits:qits-eventstream"}
	pipelineTestTrainGolib       = graph.Coordinate{Ecosystem: graph.Go, Name: "qits-eventstream-golib"}
)

func pipelineTestTrainOwedMap(owed []pipelineOwing) map[graph.Coordinate]string {
	m := map[graph.Coordinate]string{}
	for _, o := range owed {
		m[o.Coordinate] = o.Version
	}
	return m
}

// A consumer owes each release-version pin whose producer released earlier in the train.
func TestPipelineAConsumerOwesThePinsItsProducersReleasedInTheTrain(t *testing.T) {
	angular := graph.Coordinate{Ecosystem: graph.NPM, Name: "@qits/angular"}
	pins := []graph.Pin{
		{Coordinate: pipelineTestTrainEventstream, Version: "2026.811.1", ManifestPath: "pom.xml", Location: "x"},
		{Coordinate: pipelineTestTrainGolib, Version: "2026.1216.123852", ManifestPath: "go.mod", Location: "x"},
		// Not at a release version: nothing bumps it to one.
		{Coordinate: angular, Version: "^1.2.0", ManifestPath: "package.json", Location: "x"},
		// Its producer released nothing in this train.
		{Coordinate: graph.Coordinate{Ecosystem: graph.Maven, Name: "eu.wohlben.qits:other"}, Version: "2026.1.1",
			ManifestPath: "pom.xml", Location: "x"},
	}
	released := map[graph.Coordinate]string{pipelineTestTrainEventstream: "2026.1217.5",
		pipelineTestTrainGolib: "2026.1217.6", angular: "2026.1217.7"}

	got := pipelineTestTrainOwedMap(pipelineOwed(pins, released))
	want := map[graph.Coordinate]string{pipelineTestTrainEventstream: "2026.1217.5", pipelineTestTrainGolib: "2026.1217.6"}
	if len(got) != len(want) || got[pipelineTestTrainEventstream] != want[pipelineTestTrainEventstream] ||
		got[pipelineTestTrainGolib] != want[pipelineTestTrainGolib] {
		t.Errorf("owed = %v, want %v", got, want)
	}
}

// The maintenance wait ends once every owed pin's latest has reached the version the train
// released. A Go pin is named by its module path and versioned v0.… there.
func TestPipelineTheMaintenanceWaitEndsWhenLatestReachesTheReleasedVersion(t *testing.T) {
	owed := []pipelineOwing{{pipelineTestTrainEventstream, "2026.1217.5"}, {pipelineTestTrainGolib, "2026.1217.60000"}}
	behind := `{"pins":[
		  {"ecosystem":"maven","name":"eu.wohlben.qits:qits-eventstream","latest":"2026.1216.9"},
		  {"ecosystem":"go","name":"qits.wohlben.eu/qits-eventstream-golib","latest":null}]}`
	caughtUp := `{"pins":[
		  {"ecosystem":"maven","name":"eu.wohlben.qits:qits-eventstream","latest":"2026.1217.5"},
		  {"ecosystem":"go","name":"qits.wohlben.eu/qits-eventstream-golib",
		   "latest":"v0.20261217.60000"}]}`

	missing := pipelineMaintenanceMissing(pipelineJSON(behind), owed)
	slices.Sort(missing)
	want := []string{"eu.wohlben.qits:qits-eventstream 2026.1217.5 (latest 2026.1216.9)",
		"qits-eventstream-golib 2026.1217.60000"}
	if !slices.Equal(missing, want) {
		t.Errorf("missing = %q, want %q", missing, want)
	}
	if missing := pipelineMaintenanceMissing(pipelineJSON(caughtUp), owed); len(missing) != 0 {
		t.Errorf("caught up: missing = %q", missing)
	}
}

// Release versions compare as numbers, part by part.
func TestPipelineReleaseVersionsCompareAsNumbers(t *testing.T) {
	if pipelineCompareRelease("2026.1217.5", "2026.917.9") <= 0 {
		t.Error("2026.1217.5 is not after 2026.917.9")
	}
	if pipelineCompareRelease("2026.1217.5", "2026.1217.5") != 0 {
		t.Error("a version is not itself")
	}
	if !pipelineNewerRelease("2026.1217.5", "2026.1216.1") {
		t.Error("2026.1217.5 is not newer")
	}
	if pipelineNewerRelease("", "2026.1216.1") || pipelineNewerRelease("2026.1216.1", "2026.1216.1") {
		t.Error("newer where it is not")
	}
}

// A main push refused because the git host is ahead is told apart from any other failure.
func TestPipelineAMainTheGitHostHasMovedOnIsNotPushedOver(t *testing.T) {
	ahead := proc.ProcessResult{ExitCode: 1, Tail: []string{" ! [rejected]        main -> main (fetch first)"}}
	refused := proc.ProcessResult{ExitCode: 1, Tail: []string{"remote: 403 forbidden"}}
	if !pipelineBehind(ahead) {
		t.Error("ahead is not behind")
	}
	if pipelineBehind(refused) {
		t.Error("a refusal is behind")
	}
}

// ONE REQUEST PER REPOSITORY, IN DEPENDENCY ORDER: every publisher another repository pins, then
// every deployable in deploy order. Old pinned versions get no phase of their own.
func TestPipelineTheTrainOpensOneRequestPerRepositoryInDependencyOrder(t *testing.T) {
	e := pipelineEstate(t)
	var ids []string
	for _, name := range e.Order.Replays {
		ids = append(ids, "release-"+name)
	}
	for _, name := range e.Order.Deploys {
		ids = append(ids, "deploy-"+name)
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			t.Errorf("%s twice", id)
		}
		seen[id] = true
	}
	quarkus, idp := slices.Index(ids, "release-integrations-quarkus"), slices.Index(ids, "deploy-idp")
	if quarkus < 0 || idp < 0 || quarkus > idp {
		t.Errorf("release-integrations-quarkus at %d, deploy-idp at %d", quarkus, idp)
	}
	if ids[len(ids)-1] != "deploy-deployments-goservice" {
		t.Errorf("last = %s", ids[len(ids)-1])
	}
}

// --- what a release publishes ------------------------------------------------------------------

// WHAT EACH REPLAY'S RUN LEAVES BEHIND, ADDRESSED BY THE RELEASE VERSION: the maven, npm and docker
// artifacts its release.yml declares. The image publishers tag with the version itself, which is
// what makes the question answerable; the npm pair publishes one version per release tag, so it
// answers like the rest.
func TestPipelineEveryReplaySaysWhatItsRunPublishes(t *testing.T) {
	e := pipelineEstate(t)
	exactly := func(name string, want ...graph.Coordinate) {
		t.Helper()
		if got := e.Publishes(name); !slices.Equal(got, want) {
			t.Errorf("%s publishes %v, want %v", name, got, want)
		}
	}
	exactly("oci-workspace", graph.Coordinate{Ecosystem: graph.Docker, Name: "qits/workspace-base"})
	exactly("workspace-godaemon", graph.Coordinate{Ecosystem: graph.Docker, Name: "qits/workspace"})
	exactly("containers-driver", graph.Coordinate{Ecosystem: graph.Maven, Name: "eu.wohlben.qits:qits-containers-driver"})
	// Every jar of the reactor, not one standing for it: a run that died half way published
	// half of what the replay owes.
	quarkus := e.Publishes("integrations-quarkus")
	for _, want := range []string{"eu.wohlben.qits:qits-auth-core", "eu.wohlben.qits:qits-db-core"} {
		if !slices.Contains(quarkus, graph.Coordinate{Ecosystem: graph.Maven, Name: want}) {
			t.Errorf("integrations-quarkus does not publish %s", want)
		}
	}
	exactly("integrations-angular", graph.Coordinate{Ecosystem: graph.NPM, Name: "@qits/angular"})
	// Every replay the plan makes a phase for publishes something addressable.
	for _, name := range e.Order.Replays {
		if len(e.Publishes(name)) == 0 {
			t.Errorf("%s publishes nothing", name)
		}
	}
}

// A publish: if-changed ARTIFACT IS NEVER "missing" AT A RELEASE VERSION. A release that found a
// module unchanged publishes nothing for it at its own version, and asking the registry for that
// exact version would call the release unpublished and rebuild it on every boot. Its other
// artifacts are still asked about; with nothing left to ask, the tag is the evidence.
func TestPipelineAnIfChangedArtifactIsNotAskedForAtTheReleaseVersion(t *testing.T) {
	e := pipelineEstate(t)
	// No replay declares one conditional since qits-runner-javalib retired (qits-4858).
	for _, name := range e.Order.Replays {
		if got := e.PublishedIfChanged(name); len(got) != 0 {
			t.Errorf("%s: if-changed %v", name, got)
		}
	}
	protocol := graph.Coordinate{Ecosystem: graph.Maven, Name: "eu.wohlben.qits:qits-x-protocol"}
	image := graph.Coordinate{Ecosystem: graph.Docker, Name: "qits/x"}
	if got := pipelineAskable([]graph.Coordinate{image, protocol}, []graph.Coordinate{protocol}); !slices.Equal(got,
		[]graph.Coordinate{image}) {
		t.Errorf("askable = %v", got)
	}
	if got := pipelineAskable([]graph.Coordinate{protocol}, []graph.Coordinate{protocol}); len(got) != 0 {
		t.Errorf("askable = %v", got)
	}
}

// The Distribution API lives at the SERVICE root and not under /artifacts — measured on the live
// store, where the second spelling answers 404 and the first 200.
func TestPipelineTheRegistryIsAskedAtTheDistributionApiRoot(t *testing.T) {
	if got := api.ManifestURL("http://prod-qits-artifacts:8080", "qits/workspace-base", "2026.905.92439"); got !=
		"http://prod-qits-artifacts:8080/v2/qits/workspace-base/manifests/2026.905.92439" {
		t.Errorf("manifest url = %s", got)
	}
	if got := api.NewArtifactsAPI(api.NewHTTP(), api.Fixed("http://prod-qits-artifacts:8080/artifacts"), nil).RegistryBase(); got !=
		"http://prod-qits-artifacts:8080" {
		t.Errorf("registry base = %s", got)
	}
}

// AN npm VERSION IS PROBED AT ITS TARBALL — the path npm ci fetches and the one a failing install's
// 404 names. This registry does not serve <package>/<version> (measured: 404 for a version its own
// packument lists), and the file name drops the scope.
func TestPipelineAnNpmVersionIsAskedForAtTheTarballItsInstallWouldFetch(t *testing.T) {
	if got := api.NpmTarballURL("http://prod-qits-artifacts:8080/artifacts", "@qits/ui-components", "2026.902.204627"); got !=
		"http://prod-qits-artifacts:8080/artifacts/npm/npm/@qits/ui-components/-/ui-components-2026.902.204627.tgz" {
		t.Errorf("tarball url = %s", got)
	}
}

// A RELEASE THAT IS TRIED AGAIN AND AGAIN GETS QITS_RELEASE_TIMEOUT FOR ALL OF IT: its states change
// twice a minute, and none of that is progress.
func TestPipelineAReleaseRepeatedWithoutEndTimesOut(t *testing.T) {
	hour := time.Hour
	progress := newPipelineRequestProgress(hour)
	minutes := func(m int) int64 { return (time.Duration(m) * time.Minute).Milliseconds() }
	for minute := 0; minute <= 61; minute++ {
		request := pipelineTestTrainRequestIn("READY", `,"release":{"stage":"CUTTING"}`)
		if minute%2 == 0 {
			request = pipelineTestTrainRequestIn("FAILED", `,"retryable":true,"release":{"stage":"FAILED"}`)
		}
		progress.read(request, 1+minutes(minute))
		if minute <= 60 {
			if err := progress.check("x", 1+minutes(minute)); err != nil {
				t.Fatalf("minute %d: %v", minute, err)
			}
		}
	}
	err := progress.check("x", 1+minutes(61))
	if err == nil || !strings.Contains(err.Error(), "QITS_RELEASE_TIMEOUT") {
		t.Errorf("err = %v", err)
	}
	// It got through: a new state, and the time begins again.
	progress.read(pipelineTestTrainRequestIn("RELEASED", `,"version":"1"`), minutes(62))
	if err := progress.check("x", minutes(120)); err != nil {
		t.Errorf("after a new state: %v", err)
	}
}

func pipelineTestTrainStep(id int, wait string) string {
	n := strconv.Itoa(id)
	return `,"placement":{"stepRunId":` + n + `,"phase":"publish","step":"build image ` + n +
		`","since":"2026-12-23T00:00:00Z","wait":` + wait + "}"
}

// WHAT STANDING STILL IS: a step that runs has the limit qits-release gives it, one that waits has
// QITS_RELEASE_TIMEOUT, and a new reason for the same wait is no progress.
func TestPipelineARunningStepIsLeftToQitsReleaseAndAWaitIsNot(t *testing.T) {
	minutes := func(m int) int64 { return (time.Duration(m) * time.Minute).Milliseconds() }
	request := func(state, extra string) api.Node { return pipelineJSON(pipelineTestTrainRequest(state, extra)) }
	running := newPipelineRequestProgress(time.Hour)
	running.read(request("PENDING", pipelineTestTrainStep(1, "null")), 1)
	if err := running.check("x", minutes(124)); err != nil {
		t.Fatal(err)
	}
	err := running.check("x", minutes(126))
	var timeout *engine.TimeoutError
	if !errors.As(err, &timeout) || !strings.Contains(err.Error(), "lets a step run") {
		t.Errorf("err = %v", err)
	}
	// The next step begins the time again.
	running.read(request("PENDING", pipelineTestTrainStep(2, "null")), minutes(126))
	if err := running.check("x", minutes(250)); err != nil {
		t.Errorf("next step: %v", err)
	}

	waiting := newPipelineRequestProgress(time.Hour)
	waiting.read(request("PENDING", pipelineTestTrainStep(1, `"MEMORY"`)), 1)
	waiting.read(request("PENDING", pipelineTestTrainStep(1, `"MEMORY"`)+`,"queue":{"reason":"other words"}`), minutes(59))
	if err := waiting.check("x", minutes(59)); err != nil {
		t.Fatal(err)
	}
	if err := waiting.check("x", minutes(61)); err == nil || !strings.Contains(err.Error(), "QITS_RELEASE_TIMEOUT") {
		t.Errorf("err = %v", err)
	}
}
