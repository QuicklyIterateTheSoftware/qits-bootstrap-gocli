//go:build port_pipeline || pipeline_s4

package phases

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// --- the shared fixtures of slice 4: PipelinePhasesTest's runnerBoot, resolverEdge, edgeBoot -----

var pipelineTestEdgeDomain = map[string]string{"QITS_DOMAIN": "qits-dev.eu",
	"QITS_PUBLIC_IP": "203.0.113.7", "QITS_ACME_MODE": "production"}

var pipelineTestEdgePublicNames = []string{
	"GET https://system.qits.qits-dev.eu/system/api/targets/install.sh",
	"GET https://idp.qits.qits-dev.eu/idp/token",
	"GET https://registry.qits.qits-dev.eu/v2/",
	"GET https://projects.qits.qits-dev.eu/projects/q/health/ready",
}

const pipelineTestEdgeUntrusted = "javax.net.ssl.SSLHandshakeException: PKIX path building failed"

// docker on a user-defined network: the embedded resolver, and the host's upstreams.
const pipelineTestEdgeResolvConf = "nameserver 127.0.0.11\noptions ndots:0\n" +
	"# ExtServers: [host(127.0.0.53) 1.1.1.1 9.9.9.9]\n"

const (
	pipelineTestEdgeVIP          = "10.231.0.5"
	pipelineTestEdgePayloadImage = "qits-bootstrap:0123abcd"
	pipelineTestEdgeIdpVIP       = "10.231.8.206"
	pipelineTestEdgePin          = "2026.930.132340"
)

// pipelineTestEdgeZoneServers are name servers that always answer the idp's VIP: no test asks a
// real one.
type pipelineTestEdgeZoneServers struct{}

func (pipelineTestEdgeZoneServers) Addresses(context.Context, string, string) (map[string][]string, error) {
	return map[string][]string{"ns1.example.test.": {pipelineTestEdgeIdpVIP}}, nil
}

// pipelineTestEdgeRunnerBoot is PipelinePhasesTest.runnerBoot: a boot over this runner and http in
// the test's own directory, with the bootstrap's own pair, qits-system's runner pin, qits-dns's
// upstreams from a fixed text and the probe helper's image named.
func pipelineTestEdgeRunnerBoot(t *testing.T, runner proc.Runner, http api.Requester,
	env map[string]string) *Boot {
	t.Helper()
	temp := t.TempDir()
	cfg := map[string]string{}
	for k, v := range env {
		cfg[k] = v
	}
	cfg["QITS_SRC"] = filepath.Join(temp, "src")
	b := testBoot(t, cfg, runner, http)
	b.State.SrcDir = filepath.Join(temp, "src")
	b.State.WrapperDir = temp
	ci := b.State.RepoDir("ci")
	if err := os.MkdirAll(ci, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ci, "pom.xml"),
		[]byte("<project><properties></properties></project>"), 0o644); err != nil {
		t.Fatal(err)
	}
	pins := filepath.Join(b.State.RepoDir("system"), "internal/config/Dockerfile.pins")
	if err := os.MkdirAll(filepath.Dir(pins), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pins, []byte("ARG SYSTEM_RUNNER=registry.qits.${QITS_DOMAIN}/"+
		"qits/qits-system-runner-go:"+pipelineTestEdgePin+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The bootstrap's own pair, as idp-bootstrap-client records it.
	b.State.BootstrapClientID = "prod-qits-bootstrap"
	b.State.BootstrapSecret = "boot"
	// qits-dns's upstreams come from this text, never the test host's own file, and the private
	// probes' helper is named rather than read off /etc/hostname.
	b.resolvConf = func() (string, error) { return pipelineTestEdgeResolvConf, nil }
	b.probeImage = func(context.Context) string { return pipelineTestEdgePayloadImage }
	b.zoneServers = pipelineTestEdgeZoneServers{}
	b.recordTTL = 0
	// The checkouts here hold no go.mod.
	names, err := platform.NewSourceNames("qits.qits-dev.eu")
	if err != nil {
		t.Fatal(err)
	}
	b.nameSources(names)
	return b
}

// pipelineTestEdgeResolverEdge is the resolver lookup, answered: qits-private and its subnet, one
// qits-dns service and its VIP on the overlay. ok is false for any other command.
func pipelineTestEdgeResolverEdge(line string) (proc.ProcessResult, bool) {
	switch {
	case strings.HasPrefix(line, "docker network inspect --format {{.Id}} qits-private"):
		return proctest.OK("ovl0123456789"), true
	case strings.HasPrefix(line, "docker network inspect --format {{range .IPAM.Config}}"):
		return proctest.OK("10.231.0.0/20 "), true
	case strings.HasPrefix(line, "docker service ls -q --filter label="+
		"qits.platform.deployments.app-name=qits-dns"):
		return proctest.OK("svcdns01"), true
	case strings.HasPrefix(line, "docker service inspect"):
		return proctest.OK("ovl0123456789 " + pipelineTestEdgeVIP + "/20"), true
	}
	return proc.ProcessResult{}, false
}

// pipelineTestEdgeBoot is the names-ready boot: qits-dns deployed or not, and the private probes'
// helper answered by asking each of its URLs of the canned http — so a test names the answer a
// private host gives exactly as it names a public one, and http.Calls lists both.
func pipelineTestEdgeBoot(t *testing.T, http *apitest.Canned, env map[string]string,
	resolverEdgeUp bool) (*Boot, *proctest.Scripted) {
	t.Helper()
	cfg := map[string]string{}
	for k, v := range env {
		cfg[k] = v
	}
	cfg["QITS_POLL_INTERVAL"] = "PT0.001S"
	if _, ok := cfg["QITS_EDGE_READY_TIMEOUT"]; !ok {
		cfg["QITS_EDGE_READY_TIMEOUT"] = "PT0.3S"
	}
	runner := proctest.NewScripted(func(command []string) proc.ProcessResult {
		line := strings.Join(command, " ")
		// Without qits-dns, qits-private is there and no qits-dns service is.
		if edge, ok := pipelineTestEdgeResolverEdge(line); ok &&
			(resolverEdgeUp || strings.HasPrefix(line, "docker network")) {
			return edge
		}
		probe := slices.Index(command, api.ProbeSubcommand)
		if strings.HasPrefix(line, "docker run --rm") && probe > 0 {
			lines := []string{}
			for _, url := range command[probe+1:] {
				lines = append(lines, api.ProbeLine(url, http.Get(context.Background(), url, map[string]string{})))
			}
			return proctest.OK(lines...)
		}
		return proctest.OK()
	})
	return pipelineTestEdgeRunnerBoot(t, runner, http, cfg), runner
}

func pipelineTestEdgeWith(env map[string]string, key, value string) map[string]string {
	out := map[string]string{}
	for k, v := range env {
		out[k] = v
	}
	out[key] = value
	return out
}

func pipelineTestEdgeRun(b *Boot, phase func(*pipelinePhases) engine.Phase, pc *recorder) error {
	return phase(newPipelinePhases(b)).Action(context.Background(), pc)
}

func pipelineTestEdgeContains(t *testing.T, err error, wanted ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error; wanted one containing %q", wanted)
	}
	for _, want := range wanted {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err.Error(), want)
		}
	}
}

func pipelineTestEdgeAnyLine(lines []string, part string) bool {
	return slices.ContainsFunc(lines, func(line string) bool { return strings.Contains(line, part) })
}

// --- names-ready -------------------------------------------------------------------------------

// WITH A DOMAIN: the public names the target and its CI slots dial, and qits-projects', over a
// certificate this program trusts. A failed handshake is no answer and the wait goes on; any
// answer of the service's own — the 401 of a guarded door, the 405 of a POST-only one — ends it.
func TestPipelineWithADomainTheGateWaitsForThePublicNamesOverATrustedCertificate(t *testing.T) {
	asked := 0
	http := apitest.New().
		AnswerWith(pipelineTestEdgePublicNames[0], func() api.Response {
			asked++
			if asked < 3 {
				return api.Response{Status: 0, Body: pipelineTestEdgeUntrusted}
			}
			return api.Response{Status: 401}
		}).
		Answer(pipelineTestEdgePublicNames[1], 200, "").
		Answer(pipelineTestEdgePublicNames[2], 405, "").
		Answer(pipelineTestEdgePublicNames[3], 401, "")
	b, _ := pipelineTestEdgeBoot(t, http, pipelineTestEdgeDomain, true)

	if err := pipelineTestEdgeRun(b, (*pipelinePhases).namesReady, &recorder{}); err != nil {
		t.Fatal(err)
	}

	if asked != 3 {
		t.Errorf("asked %d times, want 3", asked)
	}
	for _, name := range pipelineTestEdgePublicNames {
		if !slices.Contains(http.Calls, name) {
			t.Errorf("not asked: %s", name)
		}
	}
}

// A certificate that never becomes trusted stops the boot, naming the host and the reason.
func TestPipelineAnEdgeThatNeverServesATrustedCertificateStopsTheBoot(t *testing.T) {
	http := apitest.New().
		Answer(pipelineTestEdgePublicNames[0], 0, pipelineTestEdgeUntrusted).
		Answer(pipelineTestEdgePublicNames[1], 405, "").
		Answer(pipelineTestEdgePublicNames[2], 404, "").
		Answer(pipelineTestEdgePublicNames[3], 200, "")
	b, _ := pipelineTestEdgeBoot(t, http, pipelineTestEdgeDomain, true)

	err := pipelineTestEdgeRun(b, (*pipelinePhases).namesReady, &recorder{})

	pipelineTestEdgeContains(t, err,
		"https://system.qits.qits-dev.eu/system/api/targets/install.sh: no answer ("+pipelineTestEdgeUntrusted,
		// A 404 is a name the edge does not route yet.
		"https://registry.qits.qits-dev.eu/v2/: 404",
		"DNS-01")
}

// A domain on staging or with issuance off can never pass, so it is refused before a poll — by
// names-ready and by registry-ready alike.
func TestPipelineADomainWithoutAProductionCertificateIsRefusedBeforeAnythingIsAsked(t *testing.T) {
	for _, phase := range []struct {
		name string
		of   func(*pipelinePhases) engine.Phase
	}{{"names-ready", (*pipelinePhases).namesReady}, {"registry-ready", (*pipelinePhases).registryReady}} {
		for _, mode := range []string{"staging", "off"} {
			t.Run(phase.name+"/"+mode, func(t *testing.T) {
				http := apitest.New()
				b, _ := pipelineTestEdgeBoot(t, http,
					pipelineTestEdgeWith(pipelineTestEdgeDomain, "QITS_ACME_MODE", mode), true)

				err := pipelineTestEdgeRun(b, phase.of, &recorder{})

				pipelineTestEdgeContains(t, err, "'"+mode+"'", "production")
				if len(http.Calls) != 0 {
					t.Errorf("asked %v", http.Calls)
				}
				if b.RegistryCertificateProven() {
					t.Error("the registry is proven")
				}
			})
		}
	}
}

// WITHOUT A DOMAIN THE GATE CAN NEVER PASS: the runner reaches the platform only through its public
// names. Refused before a poll, in the same words as the command's own refusal.
func TestPipelineWithoutADomainTheGateIsRefusedBeforeAnythingIsAsked(t *testing.T) {
	http := apitest.New()
	b, _ := pipelineTestEdgeBoot(t, http, map[string]string{}, true)

	err := pipelineTestEdgeRun(b, (*pipelinePhases).namesReady, &recorder{})

	if err == nil || err.Error() != config.DomainMissingRefusal(false) {
		t.Errorf("got %v, want the missing-domain refusal", err)
	}
	if len(http.Calls) != 0 {
		t.Errorf("asked %v", http.Calls)
	}
}

// A PASS IS THE RUN'S names-ready SIGNAL, AND IT IS A LATCH (qits-1430) — BUT ONLY A PUBLIC
// APPLICATION MOVES (qits-2811). Before it, every bearer call goes to its alias and no push is
// allowed. After it, the registry's name is PROVEN, so the host daemon's pushes are allowed; and
// qits-projects, the idp and the store, every one of them exposure: private, stay on their
// aliases — their public names resolve to the private edge, which this run's container cannot
// reach, while the aliases answer on qits-private. A later failing pass takes the proof back no
// more than it did before.
func TestPipelineAPassingEdgeReadyProvesTheNamesAndLeavesThePrivateCallsOnTheirAliases(t *testing.T) {
	ctx := context.Background()
	http := apitest.New()
	for _, name := range pipelineTestEdgePublicNames {
		http.Answer(name, 401, "")
	}
	// Off, so the store read below proves that nothing but routing could add a bearer to it.
	b, _ := pipelineTestEdgeBoot(t, http,
		pipelineTestEdgeWith(pipelineTestEdgeDomain, "QITS_MACHINE_AUTH", "0"), true)
	b.State.BootstrapClientID = "prod-qits-bootstrap"
	b.State.BootstrapSecret = "s3cr3t"
	http.Answer("FORM "+b.Config.IdpDialURL()+"/token", 200,
		`{"access_token":"alias-token","expires_in":3600}`)

	_, _ = b.Release.Requests(ctx, "r")
	_, _ = b.Pd.Health(ctx)
	requests := "GET " + b.Config.ReleaseURL() + "/release/api/repositories/r/release-requests?state=all"
	for _, want := range []string{"FORM " + b.Config.IdpDialURL() + "/token", requests} {
		if !slices.Contains(http.Calls, want) {
			t.Errorf("not called: %s in %v", want, http.Calls)
		}
	}
	pipelineTestEdgeAliases(t, b)
	// The push host is the public name before the latch too — there is no other — and it is
	// simply not proven yet.
	if b.RegistryCertificateProven() {
		t.Error("proven before names-ready")
	}

	pc := &recorder{}
	if err := pipelineTestEdgeRun(b, (*pipelinePhases).namesReady, pc); err != nil {
		t.Fatal(err)
	}

	http.Calls = nil
	_, _ = b.Release.Requests(ctx, "r")
	_, _ = b.Projects.Health(ctx)
	_, _ = b.Pd.Health(ctx)
	want := []string{requests,
		"GET " + b.Config.ProjectsURL() + "/projects/q/health/ready",
		"GET " + b.Config.PlatformDeploymentsURL() + "/q/health/ready"}
	if !reflect.DeepEqual(http.Calls, want) {
		t.Errorf("calls %v, want %v", http.Calls, want)
	}
	pipelineTestEdgeAliases(t, b)
	if !b.RegistryCertificateProven() || !b.Addresses.EdgeReady() {
		t.Error("the latch is not set")
	}
	if b.Addresses.ThroughEdge(ProjectsLabel) {
		t.Error("qits-projects moved onto its public name")
	}
	// qits-release's name is not probed, so the train's calls to it stay on the alias.
	if b.Addresses.Proven(ReleaseLabel) {
		t.Error("qits-release is proven")
	}
	if !pipelineTestEdgeAnyLine(pc.logs, "stays on their aliases over qits-private") {
		t.Errorf("logs %v", pc.logs)
	}

	// The proof holds through a later pass that fails.
	for _, name := range pipelineTestEdgePublicNames {
		http.Answer(name, 503, "")
	}
	if err := pipelineTestEdgeRun(b, (*pipelinePhases).namesReady, &recorder{}); err == nil {
		t.Fatal("a failing pass passed")
	}
	if b.Projects.Base() != b.Config.ProjectsURL() || !b.Addresses.Proven(ProjectsLabel) ||
		!b.RegistryCertificateProven() {
		t.Error("a failing pass took the proof back")
	}
}

// pipelineTestEdgeAliases is every private call on its alias, and the push host the public name.
func pipelineTestEdgeAliases(t *testing.T, b *Boot) {
	t.Helper()
	if b.Projects.Base() != b.Config.ProjectsURL() {
		t.Errorf("projects at %s", b.Projects.Base())
	}
	if b.Artifacts.Base() != b.Config.ArtifactsURL() {
		t.Errorf("artifacts at %s", b.Artifacts.Base())
	}
	if host, err := b.RegistryHost(); host != "registry.qits.qits-dev.eu" || err != nil {
		t.Errorf("registry host %q, %v", host, err)
	}
	if got, err := b.StoreReadAuthorization(context.Background()); got != "" || err != nil {
		t.Errorf("store read authorization %q, %v", got, err)
	}
}

// A gate that never passes moves nothing: the run stays on its aliases.
func TestPipelineAFailedEdgeReadyLeavesEveryCallOnItsAlias(t *testing.T) {
	http := apitest.New()
	for _, name := range pipelineTestEdgePublicNames {
		http.Answer(name, 503, "")
	}
	b, _ := pipelineTestEdgeBoot(t, http, pipelineTestEdgeDomain, true)

	if err := pipelineTestEdgeRun(b, (*pipelinePhases).namesReady, &recorder{}); err == nil {
		t.Fatal("passed")
	}

	if b.Addresses.EdgeReady() || b.RegistryCertificateProven() {
		t.Error("latched")
	}
	if b.Projects.Base() != b.Config.ProjectsURL() {
		t.Errorf("projects at %s", b.Projects.Base())
	}
	if host, _ := b.RegistryHost(); host != "registry.qits.qits-dev.eu" {
		t.Errorf("registry host %s", host)
	}
}

// A PRIVATE HOST IS ASKED WHERE ITS REAL DIALLER STANDS (qits-2811): every one of the four names is
// a private application's, so none is asked from this process. One helper per poll asks them all,
// on qits-private, resolving through qits-dns's VIP and then the upstreams — the runner's own
// --dns list — in the payload image, whose binary and trust answered these probes before. The
// lookup comes first.
func TestPipelineThePrivateHostsAreProbedFromAHelperResolvingThroughTheResolverEdge(t *testing.T) {
	http := apitest.New()
	for _, name := range pipelineTestEdgePublicNames {
		http.Answer(name, 401, "")
	}
	b, runner := pipelineTestEdgeBoot(t, http, pipelineTestEdgeDomain, true)
	pc := &recorder{}

	if err := pipelineTestEdgeRun(b, (*pipelinePhases).namesReady, pc); err != nil {
		t.Fatal(err)
	}

	helper := []string{"docker", "run", "--rm", "--network", "qits-private",
		"--dns", pipelineTestEdgeVIP, "--dns", "1.1.1.1", "--dns", "9.9.9.9",
		"--entrypoint", PipelineProbeHelperEntrypoint, pipelineTestEdgePayloadImage, api.ProbeSubcommand}
	for _, name := range pipelineTestEdgePublicNames {
		helper = append(helper, strings.TrimPrefix(name, "GET "))
	}
	var helpers [][]string
	for _, argv := range runner.Argv {
		if slices.Contains(argv, "--rm") {
			helpers = append(helpers, argv)
		}
	}
	if len(helpers) != 1 || !reflect.DeepEqual(helpers[0], helper) {
		t.Errorf("helpers %v, want one %v", helpers, helper)
	}
	if first := runner.Lines()[0]; first != "docker network inspect --format {{.Id}} qits-private" {
		t.Errorf("first command %q", first)
	}
	if !reflect.DeepEqual(http.Calls, pipelineTestEdgePublicNames) {
		t.Errorf("calls %v", http.Calls)
	}
	for _, want := range []string{
		"resolver: qits-dns VIP 10.231.0.5 on qits-private, then 1.1.1.1, 9.9.9.9",
		"https://system.qits.qits-dev.eu/system/api/targets/install.sh  (through qits-dns)",
	} {
		if !pipelineTestEdgeAnyLine(pc.logs, want) {
			t.Errorf("no log line %q in %v", want, pc.logs)
		}
	}
}

// A 421 IS NEVER SERVED (qits-2811): it is a service refusing a host it does not serve, which
// proves nothing a dialler can use.
func TestPipelineA421IsNeverServed(t *testing.T) {
	if pipelineEdgeServes(api.Response{Status: 421, Body: "Misdirected Request"}) {
		t.Error("a 421 serves")
	}
	if !pipelineEdgeServes(api.Response{Status: 401}) {
		t.Error("a 401 does not serve")
	}
	http := apitest.New()
	for _, name := range pipelineTestEdgePublicNames {
		http.Answer(name, 401, "")
	}
	http.Answer(pipelineTestEdgePublicNames[0], 421, "Misdirected Request")
	b, _ := pipelineTestEdgeBoot(t, http, pipelineTestEdgeDomain, true)

	err := pipelineTestEdgeRun(b, (*pipelinePhases).namesReady, &recorder{})

	pipelineTestEdgeContains(t, err,
		"https://system.qits.qits-dev.eu/system/api/targets/install.sh: 421: Misdirected Request")
	if b.Addresses.EdgeReady() {
		t.Error("latched")
	}
}

// NO qits-dns, NO PROBE (qits-2811): the wait for it is bounded by the same timeout, and its end
// names the lookup's last miss — no private host is asked, and no address is latched.
func TestPipelineWithoutQitsDnsNamesReadyFailsNamingTheMiss(t *testing.T) {
	http := apitest.New()
	for _, name := range pipelineTestEdgePublicNames {
		http.Answer(name, 401, "")
	}
	b, runner := pipelineTestEdgeBoot(t, http, pipelineTestEdgeDomain, false)

	err := pipelineTestEdgeRun(b, (*pipelinePhases).namesReady, &recorder{})

	pipelineTestEdgeContains(t, err, "no resolver is deployed yet", "qits-dns", "seed-deploy-dns",
		"The private hosts' probes need qits-dns")
	if len(http.Calls) != 0 {
		t.Errorf("asked %v", http.Calls)
	}
	for _, line := range runner.Lines() {
		if strings.HasPrefix(line, "docker run") {
			t.Errorf("ran %s", line)
		}
	}
	if b.Addresses.EdgeReady() {
		t.Error("latched")
	}
}

func TestPipelineTheEdgeServesANameWhenTheServiceItselfAnswers(t *testing.T) {
	for _, c := range []struct {
		answer api.Response
		serves bool
	}{
		{api.Response{Status: 401}, true}, {api.Response{Status: 200}, true},
		{api.Response{Status: 405}, true}, {api.Response{Status: 404}, false},
		{api.Response{Status: 503}, false}, {api.Response{Status: 0, Body: pipelineTestEdgeUntrusted}, false},
	} {
		if got := pipelineEdgeServes(c.answer); got != c.serves {
			t.Errorf("edgeServes(%v) = %v", c.answer, got)
		}
	}
}

// --- registry-ready ------------------------------------------------------------------------------

const pipelineTestEdgeRegistryV2 = "GET https://registry.qits.qits-dev.eu/v2/"

// REGISTRY-READY WAITS FOR registry.qits.<domain> OVER A TRUSTED CERTIFICATE AND LATCHES THAT LABEL
// ALONE. A failed handshake — the placeholder — is no answer and the wait goes on; the 401 of the
// token dance is the door. Only the registry is asked, and only the registry is proven. Its reads
// stay on the alias all the same — it is private (qits-2811) — and ci, projects and the idp wait
// for names-ready.
func TestPipelineRegistryReadyWaitsForATrustedCertificateAndLatchesTheRegistryAlone(t *testing.T) {
	asked := 0
	http := apitest.New().AnswerWith(pipelineTestEdgeRegistryV2, func() api.Response {
		asked++
		if asked < 3 {
			return api.Response{Status: 0, Body: pipelineTestEdgeUntrusted}
		}
		return api.Response{Status: 401}
	})
	b, _ := pipelineTestEdgeBoot(t, http, pipelineTestEdgeDomain, true)
	if b.RegistryCertificateProven() {
		t.Fatal("proven before the phase")
	}

	if err := pipelineTestEdgeRun(b, (*pipelinePhases).registryReady, &recorder{}); err != nil {
		t.Fatal(err)
	}

	if asked != 3 {
		t.Errorf("asked %d", asked)
	}
	for _, call := range http.Calls {
		if call != pipelineTestEdgeRegistryV2 {
			t.Errorf("asked %s", call)
		}
	}
	if !b.RegistryCertificateProven() {
		t.Error("not proven")
	}
	if host, _ := b.RegistryHost(); host != "registry.qits.qits-dev.eu" {
		t.Errorf("registry host %s", host)
	}
	if b.Artifacts.Base() != b.Config.ArtifactsURL() || b.Projects.Base() != b.Config.ProjectsURL() {
		t.Error("a private call moved")
	}
	if b.Addresses.ThroughEdge(RegistryLabel) || b.Addresses.ThroughEdge(ReleaseLabel) {
		t.Error("a label moved through the edge")
	}
}

// A registry names-ready already proved is not asked again.
func TestPipelineRegistryReadyIsSkippedOnceTheRegistryIsProven(t *testing.T) {
	http := apitest.New()
	b, _ := pipelineTestEdgeBoot(t, http, pipelineTestEdgeDomain, true)
	if err := b.Addresses.Ready([]string{RegistryLabel}); err != nil {
		t.Fatal(err)
	}

	err := pipelineTestEdgeRun(b, (*pipelinePhases).registryReady, &recorder{})

	reason, skipped := engine.IsSkip(err)
	if !skipped || !strings.Contains(reason, "registry.qits.qits-dev.eu is already proven") {
		t.Errorf("got %v", err)
	}
	if len(http.Calls) != 0 {
		t.Errorf("asked %v", http.Calls)
	}
}

// THE PUSH HOST IS ALWAYS registry.qits.<domain> — before and after either gate, in every
// environment: there is no machine-name branch left to take.
func TestPipelineThePushHostIsAlwaysThePublicRegistryName(t *testing.T) {
	for _, env := range []string{"prod", "dev", "staging"} {
		b, _ := pipelineTestEdgeBoot(t, apitest.New(),
			pipelineTestEdgeWith(pipelineTestEdgeDomain, "QITS_ENV_NAME", env), true)
		if host, _ := b.RegistryHost(); host != "registry.qits.qits-dev.eu" {
			t.Errorf("%s: %s", env, host)
		}
		if err := b.Addresses.Ready([]string{RegistryLabel}); err != nil {
			t.Fatal(err)
		}
		if host, _ := b.RegistryHost(); host != "registry.qits.qits-dev.eu" {
			t.Errorf("%s after the latch: %s", env, host)
		}
	}
}

// --- docker-anchor -------------------------------------------------------------------------------

// THE PLATFORM CA IS WRITTEN FOR THE DOCKER DAEMON UNDER THE REGISTRY HOST (qits-3273): through a
// file beside it and a move, and with the PEM as a quoted here-document, so nothing in it expands.
func TestPipelineTheDockerAnchorIsWrittenForTheRegistryHostAlone(t *testing.T) {
	pem := "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"

	command, err := pipelineDockerAnchorCommand("registry.qits.wohlben.eu", pem)
	if err != nil {
		t.Fatal(err)
	}

	if got := pipelineDockerAnchorPath("registry.qits.wohlben.eu"); got !=
		"/etc/docker/certs.d/registry.qits.wohlben.eu/ca.crt" {
		t.Errorf("path %s", got)
	}
	if !slices.Contains(command, "nsenter") {
		t.Errorf("command %v", command)
	}
	script := command[len(command)-1]
	for _, want := range []string{
		"<<'QITS_PLATFORM_CA'\n" + strings.TrimSpace(pem) + "\nQITS_PLATFORM_CA\n",
		"mv '/etc/docker/certs.d/registry.qits.wohlben.eu/ca.crt.new' " +
			"'/etc/docker/certs.d/registry.qits.wohlben.eu/ca.crt'",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("script lacks %q:\n%s", want, script)
		}
	}
	if strings.Index(script, "cat >") >= strings.Index(script, "mv ") {
		t.Error("the move comes before the write")
	}
}

// DOCKER-ANCHOR WAITS FOR qits-certificates' CA BUNDLE, WRITES IT FOR THE DOCKER DAEMON AND TRUSTS
// IT FOR THE REST OF THE RUN (qits-3273). An answer with no certificate yet is a wait, not a
// failure.
func TestPipelineTheDockerAnchorPhaseReadsTheBundleWritesItAndTrustsIt(t *testing.T) {
	raw, err := os.ReadFile("testdata/pipeline-platform-ca.pem")
	if err != nil {
		t.Fatal(err)
	}
	pem := string(raw)
	asked := 0
	http := apitest.New()
	runner := proctest.NewScripted(func([]string) proc.ProcessResult { return proctest.OK() })
	b := pipelineTestEdgeRunnerBoot(t, runner, http, map[string]string{"QITS_DOMAIN": "qits-dev.eu",
		"QITS_PUBLIC_IP": "203.0.113.7", "QITS_POLL_INTERVAL": "PT0.001S"})
	url := b.Config.CertificatesURL() + "/api/anchors"
	http.AnswerWith("GET "+url, func() api.Response {
		asked++
		if asked < 2 {
			return api.Response{Status: 503}
		}
		return api.Response{Status: 200, Body: pem}
	})
	pc := &recorder{}
	defer api.ResetTrust()

	if err := pipelineTestEdgeRun(b, (*pipelinePhases).dockerAnchor, pc); err != nil {
		t.Fatal(err)
	}

	if asked != 2 {
		t.Errorf("asked %d", asked)
	}
	if got := http.Headers["GET "+url]["Accept"]; got != "text/plain" {
		t.Errorf("Accept %q", got)
	}
	if !pipelineTestEdgeAnyLine(runner.Lines(), "/etc/docker/certs.d/registry.qits.qits-dev.eu/ca.crt") {
		t.Errorf("lines %v", runner.Lines())
	}
	if api.Anchors() != pem {
		t.Error("the bundle is not trusted")
	}
	if len(pc.notes) == 0 || pc.notes[len(pc.notes)-1] != "1 anchor(s) for registry.qits.qits-dev.eu" {
		t.Errorf("notes %v", pc.notes)
	}
}
