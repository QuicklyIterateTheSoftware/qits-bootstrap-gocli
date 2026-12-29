package phases

import (
	"context"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// --- dns-records: the registry's record is in the zone before anything looks it up -----------

const pipelineTestEdgeHetznerToken = "hetzner-token-never-printed"

const pipelineTestEdgeZonePost = "POST https://api.hetzner.cloud/v1/zones/qits-dev.eu/rrsets"

func pipelineTestEdgeZonePage(page int) string {
	return "GET https://api.hetzner.cloud/v1/zones/qits-dev.eu/rrsets" +
		"?label_selector=qits-exposure%3Dpublic&per_page=100&page=" + string(rune('0'+page))
}

// pipelineTestEdgeRrsets is one page of Hetzner's RRSet listing, in its own shape: rrsets and the
// pagination. next is "null" for the last page.
func pipelineTestEdgeRrsets(next string, rrsets ...string) string {
	return `{"rrsets":[` + strings.Join(rrsets, ",") + `],"meta":{"pagination":` +
		`{"next_page":` + next + `}}}`
}

func pipelineTestEdgeRrset(name, typ, value string) string {
	return `{"name":"` + name + `","type":"` + typ + `","ttl":60,` +
		`"labels":{"qits-exposure":"public"},"records":[{"value":"` + value + `"}]}`
}

var (
	pipelineTestEdgeNode          = pipelineTestEdgeRrset("node", "A", "203.0.113.7")
	pipelineTestEdgeRegistryCname = pipelineTestEdgeRrset("registry.qits", "CNAME", "node.qits-dev.eu.")
)

func pipelineTestEdgeDNSBoot(t *testing.T, http *apitest.Canned) *Boot {
	t.Helper()
	env := pipelineTestEdgeWith(pipelineTestEdgeDomain, "QITS_DNS_HETZNER_TOKEN", pipelineTestEdgeHetznerToken)
	env["QITS_EDGE_READY_TIMEOUT"] = "PT0.2S"
	b, _ := pipelineTestEdgeBoot(t, http, env, true)
	return b
}

// DNS-RECORDS WRITES THE REGISTRY'S MISSING CNAME, THEN PASSES ONCE THE ZONE LISTS BOTH RECORDS
// (qits-2293, qits-3273): node A with the given address and the registry host as a CNAME to
// node.<domain>.. The token is the bearer and is printed nowhere.
func TestPipelineDnsRecordsWritesTheMissingRegistryNameAndPassesOnceListed(t *testing.T) {
	asked := 0
	http := apitest.New().
		AnswerWith(pipelineTestEdgeZonePage(1), func() api.Response {
			asked++
			if asked < 3 {
				return api.Response{Status: 200, Body: pipelineTestEdgeRrsets("null", pipelineTestEdgeNode)}
			}
			return api.Response{Status: 200, Body: pipelineTestEdgeRrsets("null", pipelineTestEdgeNode,
				pipelineTestEdgeRegistryCname)}
		}).
		Answer(pipelineTestEdgeZonePost, 201, "{}")
	b := pipelineTestEdgeDNSBoot(t, http)
	pc := &recorder{}

	if err := pipelineTestEdgeRun(b, (*pipelinePhases).dnsRecords, pc); err != nil {
		t.Fatal(err)
	}

	if asked != 3 {
		t.Errorf("asked %d", asked)
	}
	posts := 0
	for _, call := range http.Calls {
		switch call {
		case pipelineTestEdgeZonePost:
			posts++
		case pipelineTestEdgeZonePage(1):
		default:
			t.Errorf("called %s", call)
		}
	}
	if posts != 1 {
		t.Errorf("%d writes", posts)
	}
	if name := api.Parse(http.Bodies[pipelineTestEdgeZonePost]).Path("name").AsText(); name != "registry.qits" {
		t.Errorf("wrote %s", name)
	}
	for _, call := range []string{pipelineTestEdgeZonePost, pipelineTestEdgeZonePage(1)} {
		if got := http.Headers[call]["Authorization"]; got != "Bearer "+pipelineTestEdgeHetznerToken {
			t.Errorf("%s: Authorization %q", call, got)
		}
	}
	if !pipelineTestEdgeAnyLine(pc.logs, "wrote registry.qits CNAME") {
		t.Errorf("logs %v", pc.logs)
	}
	if pipelineTestEdgeAnyLine(pc.logs, pipelineTestEdgeHetznerToken) {
		t.Error("the token is printed")
	}
	// Nothing dialled the registry: that is registry-ready's, and it is not latched here.
	if b.RegistryCertificateProven() {
		t.Error("latched")
	}
}

// A zone that already lists both records gets no write at all.
func TestPipelineAZoneThatListsBothRecordsIsNotWritten(t *testing.T) {
	http := apitest.New().Answer(pipelineTestEdgeZonePage(1), 200,
		pipelineTestEdgeRrsets("null", pipelineTestEdgeNode, pipelineTestEdgeRegistryCname))
	b := pipelineTestEdgeDNSBoot(t, http)

	if err := pipelineTestEdgeRun(b, (*pipelinePhases).dnsRecords, &recorder{}); err != nil {
		t.Fatal(err)
	}

	for _, call := range http.Calls {
		if call != pipelineTestEdgeZonePage(1) {
			t.Errorf("called %s", call)
		}
	}
}

// A refused write is a log line, and the wait names what the zone holds: a registry name that
// exists without this label is someone else's, and this run changes nothing.
func TestPipelineARefusedWriteTimesOutNamingTheMissingRecord(t *testing.T) {
	http := apitest.New().
		Answer(pipelineTestEdgeZonePage(1), 200, pipelineTestEdgeRrsets("null", pipelineTestEdgeNode)).
		Answer(pipelineTestEdgeZonePost, 409, `{"error":{"code":"uniqueness_error"}}`)
	b := pipelineTestEdgeDNSBoot(t, http)
	pc := &recorder{}

	err := pipelineTestEdgeRun(b, (*pipelinePhases).dnsRecords, pc)

	pipelineTestEdgeContains(t, err, "no registry.qits CNAME record", "changes none that exists")
	for _, not := range []string{"no node A", pipelineTestEdgeHetznerToken} {
		if strings.Contains(err.Error(), not) {
			t.Errorf("error says %q", not)
		}
	}
	if !slices.ContainsFunc(pc.logs, func(line string) bool {
		return strings.Contains(line, "answered 409") && strings.Contains(line, "left as it is")
	}) {
		t.Errorf("logs %v", pc.logs)
	}
}

// A node record holding another address is not the one the run was given: no pass.
func TestPipelineANodeRecordWithAnotherAddressDoesNotPass(t *testing.T) {
	http := apitest.New().Answer(pipelineTestEdgeZonePage(1), 200, pipelineTestEdgeRrsets("null",
		pipelineTestEdgeRrset("node", "A", "198.51.100.9"), pipelineTestEdgeRegistryCname))
	b := pipelineTestEdgeDNSBoot(t, http)

	err := pipelineTestEdgeRun(b, (*pipelinePhases).dnsRecords, &recorder{})

	pipelineTestEdgeContains(t, err, "node A holds [198.51.100.9], not 203.0.113.7")
	if strings.Contains(err.Error(), "CNAME") {
		t.Errorf("error names the CNAME: %v", err)
	}
}

// Every page is read: the registry's record on page two still counts.
func TestPipelineDnsRecordsReadsEveryPageOfTheZone(t *testing.T) {
	http := apitest.New().
		Answer(pipelineTestEdgeZonePage(1), 200, pipelineTestEdgeRrsets("2", pipelineTestEdgeNode)).
		Answer(pipelineTestEdgeZonePage(2), 200, pipelineTestEdgeRrsets("null", pipelineTestEdgeRegistryCname))
	b := pipelineTestEdgeDNSBoot(t, http)

	if err := pipelineTestEdgeRun(b, (*pipelinePhases).dnsRecords, &recorder{}); err != nil {
		t.Fatal(err)
	}

	// Read once to plan the writes (none: both are on some page), once by the wait.
	want := []string{pipelineTestEdgeZonePage(1), pipelineTestEdgeZonePage(2),
		pipelineTestEdgeZonePage(1), pipelineTestEdgeZonePage(2)}
	if !reflect.DeepEqual(http.Calls, want) {
		t.Errorf("calls %v", http.Calls)
	}
}

// A zone Hetzner refuses to list is a wait that says so, never a pass.
func TestPipelineARefusedReadIsNoPass(t *testing.T) {
	http := apitest.New().Answer(pipelineTestEdgeZonePage(1), 401, `{"error":{"code":"unauthorized"}}`)
	b := pipelineTestEdgeDNSBoot(t, http)

	err := pipelineTestEdgeRun(b, (*pipelinePhases).dnsRecords, &recorder{})

	pipelineTestEdgeContains(t, err, "the zone was not read: zones/qits-dev.eu/rrsets answered 401")
	if strings.Contains(err.Error(), pipelineTestEdgeHetznerToken) {
		t.Error("the token is in the error")
	}
}

// --- the qits project -------------------------------------------------------------------------

// The slug, not the name: the slug is the label that reaches DNS.
func TestPipelineTheProjectSlugsAreReadOutOfTheListingInOrder(t *testing.T) {
	listing := `{"entries":[
	  {"project":{"id":"p-other","name":"Check Out","slug":"checkout"}},
	  {"project":{"id":"p-qits","name":"qits","slug":"qits"}}
	]}`

	if got := pipelineProjectSlugs(api.Response{Status: 200, Body: listing}); !reflect.DeepEqual(got,
		[]string{"checkout", "qits"}) {
		t.Errorf("slugs %v", got)
	}
	// An answer that is not one is not read as an empty platform: the report then prints the
	// shape rather than claiming this platform holds no project.
	if got := pipelineProjectSlugs(api.Response{Status: 503}); len(got) != 0 {
		t.Errorf("slugs of a 503: %v", got)
	}
}

// The project the registration phase looks for, in the listing shape qits-projects answers.
func TestPipelineTheQitsProjectIsFoundByNameOrSlugAndNothingElseIs(t *testing.T) {
	listing := `{"entries":[
	  {"project":{"id":"p-other","name":"Checkout","slug":"checkout"}},
	  {"project":{"id":"p-qits","name":"qits","slug":"qits"}}
	]}`
	ok200 := func(body string) api.Response { return api.Response{Status: 200, Body: body} }

	if slug, ok, err := pipelineProjectSlugIn(ok200(listing), model.Project); err != nil || !ok || slug != "qits" {
		t.Errorf("slug %q %v %v", slug, ok, err)
	}
	// The slug is the answer's own, not the name it was matched by, and no id is needed.
	if slug, ok, err := pipelineProjectSlugIn(ok200(`{"entries":[{"project":{"name":"qits","slug":"qits-1"}}]}`), model.Project); err != nil ||
		!ok || slug != "qits-1" {
		t.Errorf("slug of its own %q %v %v", slug, ok, err)
	}
	// A platform without the project gets no answer: the phase creates it (qits-3398).
	if _, ok, err := pipelineProjectSlugIn(ok200(`{"entries":[]}`), model.Project); ok || err != nil {
		t.Errorf("found in an empty listing: %v", err)
	}
	// And an answer that is not one is not read as an empty platform.
	if _, ok, err := pipelineProjectSlugIn(api.Response{Status: 503}, model.Project); ok || err != nil {
		t.Errorf("found in a 503: %v", err)
	}
}

// QITS-PROJECT CREATES THE qits PROJECT WHEN qits-projects HOLDS NONE (qits-3398): the Go service
// has no startup self-seed. The create names the project qits, gives it a CNAME of qits.<domain>
// to node.<domain>, and its answer names the slug the run keeps.
func TestPipelineQitsProjectCreatesTheProjectWhenThereIsNone(t *testing.T) {
	http := pipelineCommissioning(apitest.New())
	var bodies []string
	b := pipelineTestEdgeRunnerBoot(t, nil, http, map[string]string{"QITS_DOMAIN": "qits-dev.eu"})
	base := b.Config.ProjectsURL()
	if base != "http://prod-qits-projects-goservice:8080" {
		t.Fatalf("projects at %s", base)
	}
	http.Answer("GET "+base+"/projects/q/health/ready", 200, "").
		Answer("GET "+base+"/projects/api/projects", 200, `{"entries":[]}`).
		AnswerWith("POST "+base+"/projects/api/projects", func() api.Response {
			body := http.Bodies["POST "+base+"/projects/api/projects"]
			bodies = append(bodies, body)
			name := api.Text(api.Parse(body), "name")
			return api.Response{Status: 200, Body: `{"project":{"id":"p-new","name":"` + name + `","slug":"` + name + `"}}`}
		})
	pc := &recorder{}

	if err := pipelineTestEdgeRun(b, (*pipelinePhases).qitsProject, pc); err != nil {
		t.Fatal(err)
	}

	// And the further projects behind it, nodes-control's (qits-5767).
	if len(bodies) != 2 || !strings.Contains(bodies[1], `"slug":"nodes"`) ||
		!strings.Contains(bodies[1], `"domain":"nodes.qits-dev.eu"`) {
		t.Fatalf("created %v", bodies)
	}
	sent := api.Parse(bodies[0]).Value()
	want := api.Parse(`{"name":"qits","slug":"qits","description":"` + PipelineProjectDescription +
		`","dns":{"domain":"qits.qits-dev.eu","type":"CNAME","value":"node.qits-dev.eu"}}`).Value()
	if !reflect.DeepEqual(sent, want) {
		t.Errorf("sent %v, want %v", sent, want)
	}
	if b.State.ProjectSlug != "qits" {
		t.Errorf("state %q", b.State.ProjectSlug)
	}
	if len(pc.notes) == 0 || pc.notes[len(pc.notes)-1] != "qits nodes" {
		t.Errorf("notes %v", pc.notes)
	}
}

// A platform that holds the project is asked for nothing more, and a failed listing creates none.
func TestPipelineQitsProjectCreatesNothingWhenTheProjectIsThereOrTheListingFails(t *testing.T) {
	http := pipelineCommissioning(apitest.New())
	b := pipelineTestEdgeRunnerBoot(t, nil, http, map[string]string{"QITS_DOMAIN": "qits-dev.eu"})
	base := b.Config.ProjectsURL()
	http.Answer("GET "+base+"/projects/q/health/ready", 200, "").
		Answer("GET "+base+"/projects/api/projects", 200,
			`{"entries":[{"project":{"id":"p-qits","name":"qits","slug":"qits"}},{"project":{"id":"p-nodes","name":"nodes","slug":"nodes"}}]}`)
	posted := func() bool {
		return slices.ContainsFunc(http.Calls, func(call string) bool { return strings.HasPrefix(call, "POST "+base) })
	}

	if err := pipelineTestEdgeRun(b, (*pipelinePhases).qitsProject, &recorder{}); err != nil {
		t.Fatal(err)
	}

	if b.State.ProjectSlug != "qits" {
		t.Errorf("project %q", b.State.ProjectSlug)
	}
	if posted() {
		t.Error("created a project")
	}

	http.Answer("GET "+base+"/projects/api/projects", 503, "")
	pipelineTestEdgeContains(t, pipelineTestEdgeRun(b, (*pipelinePhases).qitsProject, &recorder{}), "503")
	if posted() {
		t.Error("created a project on a failed listing")
	}
}

// qits-projects gives every project a slug, so an answer without one stops the run: nothing is
// created a second time, and no slug is guessed.
func TestPipelineQitsProjectStopsAtAProjectWithoutASlug(t *testing.T) {
	http := pipelineCommissioning(apitest.New())
	b := pipelineTestEdgeRunnerBoot(t, nil, http, map[string]string{"QITS_DOMAIN": "qits-dev.eu"})
	base := b.Config.ProjectsURL()
	http.Answer("GET "+base+"/projects/q/health/ready", 200, "").
		Answer("GET "+base+"/projects/api/projects", 200, `{"entries":[{"project":{"id":"p-qits","name":"qits"}}]}`)
	posted := func() bool {
		return slices.ContainsFunc(http.Calls, func(call string) bool { return strings.HasPrefix(call, "POST "+base) })
	}

	pipelineTestEdgeContains(t, pipelineTestEdgeRun(b, (*pipelinePhases).qitsProject, &recorder{}), "without its slug")
	if posted() {
		t.Error("created a project")
	}

	http.Answer("GET "+base+"/projects/api/projects", 200, `{"entries":[]}`).
		Answer("POST "+base+"/projects/api/projects", 200, `{"project":{"id":"p-new","name":"qits"}}`)
	pipelineTestEdgeContains(t, pipelineTestEdgeRun(b, (*pipelinePhases).qitsProject, &recorder{}), "without its slug")
	if b.State.ProjectSlug != "" {
		t.Errorf("slug %q", b.State.ProjectSlug)
	}
}

// --- the reclaim, and what it is allowed to touch ----------------------------------------------

// The one buildx table these tests answer `buildx ls` with.
var pipelineTestEdgeBuildxTable = []string{
	"NAME/NODE                     DRIVER/ENDPOINT      STATUS",
	"qits-bootstrap-builder-v5*    docker-container",
	" \\_ qits-bootstrap-builder-v50  \\_ unix:///var/run/docker.sock  running",
	"default                       docker",
}

func pipelineTestEdgeTeardown(t *testing.T, runner proc.Runner, env map[string]string, pc *recorder) error {
	t.Helper()
	return newPipelinePhases(testBoot(t, env, runner, apitest.New())).teardownBootstrapBuilder().
		Action(context.Background(), pc)
}

func pipelineTestEdgeWarnings(pc *recorder) []string {
	var warnings []string
	for _, line := range pc.logs {
		if strings.HasPrefix(line, "!! ") {
			warnings = append(warnings, strings.TrimPrefix(line, "!! "))
		}
	}
	return warnings
}

func pipelineTestEdgeLastNote(pc *recorder) string {
	if len(pc.notes) == 0 {
		return ""
	}
	return pc.notes[len(pc.notes)-1]
}

// THE BUILDX ERA GOES, AND BUILDX IS WHAT REMOVES ITS STATE VOLUMES. Those volumes are the whole
// reason this phase still sweeps them — 13.7 GB on wohlben.eu — and buildx rm is the only command
// that knows the name buildx gave one.
func TestPipelineTheLegacyBuildersAndTheSeedOnlyVolumesAreReclaimed(t *testing.T) {
	runner := proctest.NewScripted(func(command []string) proc.ProcessResult {
		line := strings.Join(command, " ")
		switch {
		case strings.Contains(line, "buildx ls"):
			return proctest.OK(pipelineTestEdgeBuildxTable...)
		case strings.Contains(line, "volume ls"):
			return proctest.OK("qits-maven-seed", "qits-maven-cache", "somebody-elses-volume")
		}
		return proctest.OK()
	})
	pc := &recorder{}

	if err := pipelineTestEdgeTeardown(t, runner, nil, pc); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"docker buildx rm qits-bootstrap-builder-v5",
		"docker volume ls -q -f dangling=true", "docker volume rm qits-maven-seed",
		"docker volume rm qits-maven-cache"} {
		if !slices.Contains(runner.Lines(), want) {
			t.Errorf("not run: %s in %v", want, runner.Lines())
		}
	}
	// A volume this program did not create is not this program's to remove, dangling or not.
	if pipelineTestEdgeAnyLine(runner.Lines(), "somebody-elses-volume") {
		t.Error("touched somebody else's volume")
	}
	note := pipelineTestEdgeLastNote(pc)
	if !strings.Contains(note, "qits-bootstrap-builder-v5") || !strings.Contains(note, "qits-maven-cache") {
		t.Errorf("note %q", note)
	}
	if w := pipelineTestEdgeWarnings(pc); len(w) != 0 {
		t.Errorf("warnings %v", w)
	}
}

// qits-buildkitd SURVIVES ITS OWN MAKER. The bootstrap creates it because it has to build the
// seed images before any platform exists. The retired container orchestrator used to re-ensure
// the same container; nothing does now, and a rerun's seed builds still want its warm cache, so
// this program does not throw it away on its way out.
func TestPipelineTheOwnedBuildkitdAndItsCacheAreLeftStanding(t *testing.T) {
	runner := proctest.NewScripted(func(command []string) proc.ProcessResult {
		if strings.Contains(strings.Join(command, " "), "volume ls") {
			return proctest.OK("qits-maven-seed", platform.DockerBuildkitStateVolume)
		}
		return proctest.OK()
	})
	pc := &recorder{}

	if err := pipelineTestEdgeTeardown(t, runner, nil, pc); err != nil {
		t.Fatal(err)
	}

	for _, line := range runner.Lines() {
		if strings.Contains(line, platform.DockerBuildkitd) {
			t.Errorf("ran %s", line)
		}
		if strings.Contains(line, platform.DockerBuildkitStateVolume) {
			t.Errorf("ran %s", line)
		}
	}
	if !pipelineTestEdgeAnyLine(pc.logs, platform.DockerBuildkitd) {
		t.Errorf("logs %v", pc.logs)
	}
}

// DANGLING IS THE WHOLE PERMISSION. The seed's own containers are gone by the time this runs, so a
// seed volume something still holds is held by something else — and this phase leaves it exactly
// where it is.
func TestPipelineAVolumeSomethingStillHoldsIsLeftAlone(t *testing.T) {
	runner := proctest.NewScripted(func(command []string) proc.ProcessResult {
		if strings.Contains(strings.Join(command, " "), "volume ls") {
			return proctest.OK("qits-maven-seed")
		}
		return proctest.OK()
	})
	pc := &recorder{}

	if err := pipelineTestEdgeTeardown(t, runner, nil, pc); err != nil {
		t.Fatal(err)
	}

	if !slices.Contains(runner.Lines(), "docker volume rm qits-maven-seed") ||
		pipelineTestEdgeAnyLine(runner.Lines(), "volume rm qits-maven-cache") {
		t.Errorf("lines %v", runner.Lines())
	}
	if w := pipelineTestEdgeWarnings(pc); len(w) != 0 {
		t.Errorf("warnings %v", w)
	}
}

// QITS_KEEP_BUILDER=1 IS THE DEV LOOP'S ANSWER, and the phase stays in the plan so the reason lands
// on the header line. A rerun without the warm seed caches re-fetches the dependency world from
// Maven Central, which is minutes the dev loop pays every iteration.
func TestPipelineTheDevLoopKeepsTheWarmCacheAndNothingIsRemoved(t *testing.T) {
	runner := proctest.NewScripted(func([]string) proc.ProcessResult { return proctest.OK() })

	err := pipelineTestEdgeTeardown(t, runner, map[string]string{"QITS_KEEP_BUILDER": "1"}, &recorder{})

	if reason, skipped := engine.IsSkip(err); !skipped || !strings.Contains(reason, "QITS_KEEP_BUILDER") {
		t.Errorf("got %v", err)
	}
	if len(runner.Argv) != 0 {
		t.Errorf("ran %v", runner.Lines())
	}
}

// A host that never ran the buildx era, or a second run of this phase, has no builder to remove.
// That is not a warning; the boot is not worse off for a machine that was already clean.
func TestPipelineAHostWithNoLegacyBuilderIsNotAFailure(t *testing.T) {
	runner := proctest.NewScripted(func([]string) proc.ProcessResult { return proctest.OK() })
	pc := &recorder{}

	if err := pipelineTestEdgeTeardown(t, runner, nil, pc); err != nil {
		t.Fatal(err)
	}

	if pipelineTestEdgeAnyLine(runner.Lines(), "buildx rm") {
		t.Error("removed a builder")
	}
	if w := pipelineTestEdgeWarnings(pc); len(w) != 0 {
		t.Errorf("warnings %v", w)
	}
	if note := pipelineTestEdgeLastNote(pc); note != "nothing to reclaim" {
		t.Errorf("note %q", note)
	}
}

// A removal that failed for any other reason is a warning: that volume is still on the host.
func TestPipelineABuilderThatWillNotGoIsReported(t *testing.T) {
	runner := proctest.NewScripted(func(command []string) proc.ProcessResult {
		line := strings.Join(command, " ")
		switch {
		case strings.Contains(line, "buildx ls"):
			return proctest.OK(pipelineTestEdgeBuildxTable...)
		case strings.Contains(line, "buildx rm"):
			return proctest.Failed("Cannot connect to the Docker daemon")
		}
		return proctest.OK()
	})
	pc := &recorder{}

	if err := pipelineTestEdgeTeardown(t, runner, nil, pc); err != nil {
		t.Fatal(err)
	}

	warnings := pipelineTestEdgeWarnings(pc)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "docker buildx rm qits-bootstrap-builder-v5") {
		t.Errorf("warnings %v", warnings)
	}
}

// The builders of the buildx era as platform.DockerStaleBuilders reads `buildx ls` — the three
// Java cases, which tested the Docker facade from here.
func TestPipelineStaleBuilders(t *testing.T) {
	for _, c := range []struct {
		name    string
		table   []string
		current string
		want    []string
	}{
		{
			// EVERY BUILDER OF THE BUILDX ERA, AND NOT THE NODE ROWS UNDERNEATH THEM. A
			// docker-container builder names its node after itself with an index appended, so
			// qits-bootstrap-builder-v40 in this table is the NODE of -v4 — asking buildx to
			// remove it as a builder is a command that can only fail. The indent is what
			// separates the two, and the last builder in use marked itself with a trailing star.
			//
			// The "current" argument is empty at every caller now: nothing creates one of these
			// any more, so there is none to spare.
			name: "everyStrandedBuilderIsFoundAndTheNodesAreNot",
			table: []string{
				"NAME/NODE                     DRIVER/ENDPOINT      STATUS",
				"qits-bootstrap-builder        docker-container",
				" \\_ qits-bootstrap-builder0    \\_ unix:///var/run/docker.sock   running",
				"qits-bootstrap-builder-v3     docker-container",
				" \\_ qits-bootstrap-builder-v30  \\_ unix:///var/run/docker.sock  running",
				"qits-bootstrap-builder-v4     docker-container",
				" \\_ qits-bootstrap-builder-v40  \\_ unix:///var/run/docker.sock  running",
				"qits-bootstrap-builder-v5*    docker-container",
				" \\_ qits-bootstrap-builder-v50  \\_ unix:///var/run/docker.sock  running",
				"default                       docker",
				" \\_ default                      \\_ default                     running",
			},
			want: []string{"qits-bootstrap-builder", "qits-bootstrap-builder-v3",
				"qits-bootstrap-builder-v4", "qits-bootstrap-builder-v5"},
		},
		{
			// AND THE SAME TABLE WITH THE INDENT GONE. The Docker facade's own lines helper
			// trims every row of every other docker command, so a reader that took that path
			// would see each node at column zero and ask buildx to remove
			// qits-bootstrap-builder-v30 as a builder. The \_ token is what still says node, and
			// it is why the check is doubled.
			name: "aNodeRowIsStillANodeRowWhenSomethingTrimmedIt",
			table: []string{
				"qits-bootstrap-builder-v3     docker-container",
				"\\_ qits-bootstrap-builder-v30  \\_ unix:///var/run/docker.sock  running",
				"qits-bootstrap-builder-v4     docker-container",
				"\\_ qits-bootstrap-builder-v40  \\_ unix:///var/run/docker.sock  running",
			},
			want: []string{"qits-bootstrap-builder-v3", "qits-bootstrap-builder-v4"},
		},
		// Somebody else's builder on a shared host is never ours, whatever it is called.
		{name: "aBuilderOutsideThePrefixIsNeverSwept",
			table: []string{"someone-elses-builder  docker-container", "default*  docker"}},
		// And a named current one is still spared, star or no star.
		{name: "aNamedCurrentOneIsSpared", table: []string{"qits-bootstrap-builder-v5*  docker-container"},
			current: "qits-bootstrap-builder-v5"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := platform.DockerStaleBuilders(c.table, c.current)
			if len(got) != len(c.want) || (len(got) > 0 && !reflect.DeepEqual(got, c.want)) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

// --- the closing report --------------------------------------------------------------------------

// pipelineTestEdgeSummary runs the summary of a dev platform on qits-dev.eu and answers its lines.
func pipelineTestEdgeSummary(t *testing.T, env map[string]string, state func(b *Boot)) []string {
	t.Helper()
	cfg := map[string]string{"QITS_ENV_NAME": "dev", "QITS_PORT": "8080",
		"QITS_DOMAIN": "qits-dev.eu", "QITS_PUBLIC_IP": "203.0.113.7"}
	for k, v := range env {
		cfg[k] = v
	}
	b := testBoot(t, cfg, nil, apitest.New())
	b.State.WrapperDir = t.TempDir()
	if state != nil {
		state(b)
	}
	pc := &recorder{}
	if err := newPipelinePhases(b).summary().Action(context.Background(), pc); err != nil {
		t.Fatal(err)
	}
	return pc.logs
}

func pipelineTestEdgeAnyPrefix(lines []string, prefix string) bool {
	return slices.ContainsFunc(lines, func(line string) bool { return strings.HasPrefix(line, prefix) })
}

// THE CLOSING REPORT PRINTS THE PUBLIC CLONE URL AND NO OTHER, AND IT PRINTS IT BY SLUG.
// qits-projects matches the project segment by id or slug and the git host passes it through
// verbatim, so /git/qits/<repo>.git is the address a person can read and type. /git/<repoId> is
// the storage scheme — the deployed git host serves it to qits-projects' client alone — so
// printing it would be handing a person an address they are refused at.
func TestPipelineTheReportPrintsTheProjectScopedCloneUrl(t *testing.T) {
	lines := pipelineTestEdgeSummary(t, nil, nil)

	if !pipelineTestEdgeAnyPrefix(lines, "git host:  https://githost.qits.qits-dev.eu/git/qits/<repo>.git") ||
		!pipelineTestEdgeAnyLine(lines, "https://githost.qits.qits-dev.eu/git/qits/qits-qits.git") {
		t.Errorf("no public clone url in %v", lines)
	}
	// The address on qits-net is by slug too.
	if !pipelineTestEdgeAnyLine(lines, "http://dev-qits-githost-goservice:8080/git/qits/<repo>") {
		t.Error("no qits-net clone url")
	}
	// And nowhere does it hand a person a storage-scheme address to dial. The line that names
	// /git/<repoId> says what it is; no url printed here is one.
	if pipelineTestEdgeAnyLine(lines, "qits-dev.eu/git/<repoId>") ||
		pipelineTestEdgeAnyLine(lines, "qits-githost:8080/git/<repoId>") {
		t.Error("a storage-scheme url is printed")
	}
}

// THE CLOSING REPORT NAMES ONLY PUBLIC HOSTS FOR THE BYTE PLANE (owner ruling 2026-11-05): the
// registry, the mirror and the git host at <label>.qits.<domain>, reached by this host through the
// qits0 tunnel host-join joins (qits-2830) — with no registry-mirrors advice, no
// insecure-registries entry, and no machine name anywhere.
func TestPipelineTheReportNamesOnlyPublicHostsAndNoInsecureRegistries(t *testing.T) {
	lines := pipelineTestEdgeSummary(t, nil, nil)

	if !pipelineTestEdgeAnyPrefix(lines, "registry:  registry.qits.qits-dev.eu") {
		t.Error("no registry line")
	}
	all := strings.Join(lines, "\n")
	if !strings.Contains(all, "its qits0 node tunnel — joined by the host-join phase as the localhost target's") ||
		strings.Contains(all, "registry-mirrors") || strings.Contains(all, "qits-2830") {
		t.Error("the tunnel lines are wrong")
	}
	machine := regexp.MustCompile(`\b(registry|mirror|githost)\.[a-z0-9-]+\.(localhost|internal)\b`)
	for _, line := range lines {
		if strings.Contains(line, `"insecure-registries"`) || machine.MatchString(line) ||
			strings.Contains(line, "http://mirror.") || strings.Contains(line, "http://registry.") ||
			strings.Contains(line, "http://githost.") {
			t.Errorf("line %q", line)
		}
	}
}

// THE CLOSING REPORT SAYS WHERE THE PROGRESS PAGE WENT when registry-tls-handoff moved it — and
// says nothing about it when this run moved nothing.
func TestPipelineTheReportNamesTheMovedProgressPageOnlyWhenItMoved(t *testing.T) {
	for _, moved := range []string{"http://qits-dev.eu", ""} {
		lines := pipelineTestEdgeSummary(t, nil, func(b *Boot) {
			b.State.ProgressMovedTo = moved
		})
		if moved == "" {
			if pipelineTestEdgeAnyPrefix(lines, "progress:") {
				t.Error("a progress line without a move")
			}
		} else if !pipelineTestEdgeAnyPrefix(lines,
			"progress:  the bootstrap's progress page moved to http://qits-dev.eu") {
			t.Error("no progress line")
		}
	}
}

// A run that never read the project prints the slug, which this program knows beforehand.
func TestPipelineTheReportNamesTheProjectWhenNothingWasRegistered(t *testing.T) {
	lines := pipelineTestEdgeSummary(t, nil, nil)

	if !pipelineTestEdgeAnyLine(lines, ":8080/git/qits/<repo>") ||
		!pipelineTestEdgeAnyLine(lines, "/git/qits/<repo>.git") {
		t.Errorf("lines %v", lines)
	}
}

// A DOMAIN PLATFORM PRINTS THE PROJECT-QUALIFIED APP HOST, FLAT BECAUSE THE qits PROJECT HAS
// ENVIRONMENTS DISABLED, AND NAMES WHAT IT RETIRED. Names are read right to left —
// <app>[.<env>].<project>.<domain> — so ci.<domain> and ci.<env>.<domain> are both gone, and so is
// the bare apex as a door: the front door is this platform's own project door, qits.<domain>, and
// its login host sits inside it. The blocks the retired no-domain mode printed — a resolver check
// for *.localhost browser names and a dead-passkey warning — are gone.
func TestPipelineTheReportPrintsTheProjectQualifiedAppHostOnADomainPlatform(t *testing.T) {
	lines := pipelineTestEdgeSummary(t, nil, nil)

	for _, prefix := range []string{"door:      https://qits.qits-dev.eu/",
		"sign in:   https://idp.qits.qits-dev.eu/idp/login"} {
		if !pipelineTestEdgeAnyPrefix(lines, prefix) {
			t.Errorf("no line starting %q", prefix)
		}
	}
	for _, want := range []string{
		// The session is the point of the move, so the report says what carries it.
		"scoped to qits-dev.eu",
		"https://<app>.qits.qits-dev.eu/",
		// The retired shapes are NAMED rather than left out: a person who knew the old platform
		// will type them, and a report that says nothing about them reads as a broken edge.
		"<app>.qits-dev.eu and <app>.dev.qits-dev.eu are retired",
		"and so is the bare apex qits-dev.eu",
		// Another project's hosts have the same shape with its own slug.
		"<app>.<env>.<project>.qits-dev.eu",
		// Both depths of this project are on the idp's return list whatever its shape: it is an
		// allow-list, not a router.
		"*.qits.qits-dev.eu and *.dev.qits.qits-dev.eu",
	} {
		if !pipelineTestEdgeAnyLine(lines, want) {
			t.Errorf("no line with %q", want)
		}
	}
	for _, line := range lines {
		for _, not := range []string{
			// The edges are retired (qits-3261), and qits-ci with them.
			"edge", " ci,",
			// THE qits PROJECT HAS ENVIRONMENTS DISABLED, so no browser name spells the env:
			// idp.dev.qits.qits-dev.eu 404s on such a platform.
			"idp.dev.qits.qits-dev.eu",
			// THE LOGIN IS ON THE IDP'S OWN HOST, and no door is given an /idp path: it
			// redirects / and 404s everything else.
			"https://qits.qits-dev.eu/idp",
			"https://<app>.dev.qits.qits-dev.eu",
			// No browser name under *.localhost: no hosts-file fallback and no passkey warning.
			"getent hosts", "qits.localhost",
		} {
			if strings.Contains(line, not) {
				t.Errorf("line %q contains %q", line, not)
			}
		}
		if strings.HasPrefix(line, "passkeys:") {
			t.Errorf("line %q", line)
		}
	}
}

// The summary states what phase 1 did not build, every entry with its reason — what the train
// deployed under its own heading, what this boot never releases under another.
func TestPipelineTheSummaryNamesWhatPhaseOneDeferred(t *testing.T) {
	lines := pipelineDeferredLines()

	if !strings.HasPrefix(lines[0], "deferred:") || !strings.Contains(lines[0], "the train") {
		t.Errorf("first line %q", lines[0])
	}
	// The train cannot release what the boot only reads (qits-4841).
	landing, _ := model.ReasonOf(model.NotBuilt, "landing-app")
	heading := slices.Index(lines, "not built: this boot built and deployed none of these:")
	at := slices.Index(lines, "             qits-landing-app — "+landing)
	if heading <= 0 || heading >= at {
		t.Errorf("heading at %d, landing at %d", heading, at)
	}
	if len(lines) != len(model.DeferredToPhase4)+len(model.NotBuilt)+2 {
		t.Errorf("%d lines", len(lines))
	}
	for _, want := range []string{"qits-stt-goservice — speech-to-text", "qits-landing-app — ",
		"qits-orchestrator-goservice — ", "qits-workspace-editor-oci — "} {
		if !pipelineTestEdgeAnyLine(lines, want) {
			t.Errorf("no line with %q", want)
		}
	}
	// The retired runner and client left the wrapper, so the boot clones them no more and the
	// summary has nothing to say about them.
	if pipelineTestEdgeAnyLine(lines, "qits-workspaces-runner-daemon") ||
		pipelineTestEdgeAnyLine(lines, "qits-workspaces-frontend") {
		t.Error("a retired repository is named")
	}
}
