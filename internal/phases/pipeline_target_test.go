//go:build port_pipeline || pipeline_s5

package phases

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// The target phases, driven through the two things they talk to: qits-system over a canned http
// and docker over a scripted runner. What is asserted is what went over the wire and onto a
// command line, because that is what a live boot would have done. The CI runner's phases were
// driven the same way until the target replaced them (qits-1547). Java: PipelinePhasesTest's
// "this host's target" and "the target phases' shared fixtures" sections.

// --- qits-dns, as docker answers its lookup (qits-2811) -----------------------------

// pipelineTestTargetResolvConf is docker on a user-defined network: the embedded resolver, and the
// host's upstreams.
const pipelineTestTargetResolvConf = "nameserver 127.0.0.11\noptions ndots:0\n" +
	"# ExtServers: [host(127.0.0.53) 1.1.1.1 9.9.9.9]\n"

const pipelineTestTargetEdgeVIP = "10.231.0.5"

// pipelineTestTargetEdgeDNS is the runner's and the probe helper's --dns list: the VIP, then the
// upstreams.
var pipelineTestTargetEdgeDNS = []string{pipelineTestTargetEdgeVIP, "1.1.1.1", "9.9.9.9"}

// pipelineTestTargetCreatedID is what docker create prints: the id the join and the start are
// addressed by.
const pipelineTestTargetCreatedID = "0f1e2d3c4b5a69788796a5b4c3d2e1f0"

// pipelineTestTargetResolverEdge is the resolver lookup, answered: qits-private and its subnet, one
// qits-dns service and its VIP on the overlay. ok is false for any other command.
func pipelineTestTargetResolverEdge(line string) (proc.ProcessResult, bool) {
	switch {
	case strings.HasPrefix(line, "docker network inspect --format {{.Id}} qits-private"):
		return proctest.OK("ovl0123456789"), true
	case strings.HasPrefix(line, "docker network inspect --format {{range .IPAM.Config}}"):
		return proctest.OK("10.231.0.0/20 "), true
	case strings.HasPrefix(line, "docker service ls -q --filter label="+
		"qits.platform.deployments.app-name=qits-dns"):
		return proctest.OK("svcdns01"), true
	case strings.HasPrefix(line, "docker service inspect"):
		return proctest.OK("ovl0123456789 " + pipelineTestTargetEdgeVIP + "/20"), true
	}
	return proc.ProcessResult{}, false
}

// pipelineTestTargetEdgeAndCreate is the resolver edge, and a docker create that prints the
// created id.
func pipelineTestTargetEdgeAndCreate(line string) (proc.ProcessResult, bool) {
	if strings.HasPrefix(line, "docker create ") {
		return proctest.OK(pipelineTestTargetCreatedID), true
	}
	if line == "docker info --format {{.Name}}" {
		return proctest.OK("Platform-Host.example.org"), true
	}
	return pipelineTestTargetResolverEdge(line)
}

// --- the target phases' shared fixtures -------------------------------------------------------

const (
	pipelineTestTargetRunnerID = "7c1d2f0e-5a8b-4c3d-9e1f-0a2b3c4d5e6f"
	pipelineTestTargetOtherID  = "11111111-2222-4333-8444-555555555555"
	pipelineTestTargetToken    = "qits_tok_abc123DEF456"
	// pipelineTestTargetPin is the runner pin a boot's system checkout holds by default.
	pipelineTestTargetPin         = "2026.930.132340"
	pipelineTestTargetQuarantined = `"quarantined":true,"quarantineReason":"awaiting its first health check"`
	pipelineTestTargetTargets     = "http://prod-qits-system-go:8080/system/api/targets"
	// pipelineTestTargetOffer is the release memory of this host's target (qits-4827).
	pipelineTestTargetOffer     = "PATCH " + pipelineTestTargetTargets + "/" + pipelineTestTargetRunnerID
	pipelineTestTargetTgPin     = "2026.1023.112622"
	pipelineTestTargetContainer = "qits-system-runner-7c1d2f0e-" + pipelineTestTargetTgPin
	pipelineTestTargetImageRef  = "registry.qits.qits-dev.eu/qits/qits-system-runner-go:" +
		pipelineTestTargetTgPin
	pipelineTestTargetManifest = "GET http://prod-qits-artifacts-goservice:8080/v2/" +
		"qits/qits-system-runner-go/manifests/" + pipelineTestTargetTgPin
	// pipelineTestTargetHostName is the short name of the host every test here runs on.
	pipelineTestTargetHostName = "platform-host"
	// pipelineTestTargetBearer is the bootstrap's own bearer, as the boot's idp mints it.
	pipelineTestTargetBearer = "bootstrap-bearer"
)

var pipelineTestTargetShared = []string{
	"-e", "QITS_SYSTEM_RUNNER_CREDENTIAL_VOLUME=qits_shared_dot_claude",
	"-e", "QITS_SYSTEM_RUNNER_M2_VOLUME=qits_shared_m2",
	"-e", "QITS_SYSTEM_RUNNER_PNPM_VOLUME=qits_shared_pnpm"}

// pipelineTestTargetDocker is docker, as the target phase asks it: which containers, images and
// volumes exist.
func pipelineTestTargetDocker(containers []string, image, volume bool) *proctest.Scripted {
	return proctest.NewScripted(func(argv []string) proc.ProcessResult {
		line := strings.Join(argv, " ")
		if edge, ok := pipelineTestTargetEdgeAndCreate(line); ok {
			return edge
		}
		switch {
		case strings.HasPrefix(line, "docker ps -a"):
			return proctest.OK(containers...)
		case strings.HasPrefix(line, "docker image inspect"):
			if image {
				return proctest.OK("sha256:abc")
			}
			return proctest.Failed("no image")
		case strings.HasPrefix(line, "docker volume inspect"):
			if volume {
				return proctest.OK("[]")
			}
			return proctest.Failed("no volume")
		}
		return proctest.OK()
	})
}

// pipelineTestTargetFixture is one test's temporary wrapper: the directory the state file lands in.
type pipelineTestTargetFixture struct {
	t    *testing.T
	temp string
}

func pipelineTestTargetNew(t *testing.T) *pipelineTestTargetFixture {
	return &pipelineTestTargetFixture{t: t, temp: t.TempDir()}
}

func (f *pipelineTestTargetFixture) stateFile() string {
	return filepath.Join(f.temp, platform.BootstrapStateFileName)
}

func (f *pipelineTestTargetFixture) recordTarget() {
	f.t.Helper()
	if err := os.WriteFile(f.stateFile(),
		[]byte("LOCALHOST_TARGET_ID="+pipelineTestTargetRunnerID+"\n"), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *pipelineTestTargetFixture) state() string {
	f.t.Helper()
	text, err := os.ReadFile(f.stateFile())
	if err != nil {
		f.t.Fatal(err)
	}
	return string(text)
}

// writeRunnerPin is the line qits-system pins its runner in.
func (f *pipelineTestTargetFixture) writeRunnerPin(b *Boot, version string) {
	f.t.Helper()
	pins := filepath.Join(b.State.RepoDir("system"), SeedSystemPinsFile)
	if err := os.MkdirAll(filepath.Dir(pins), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(pins, []byte("ARG SYSTEM_RUNNER=registry.qits.${QITS_DOMAIN}/"+
		SeedSystemRunnerImage+":"+version+"\n"), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// runnerBoot is a boot whose system checkout pins the target's runner, with the process runner
// and the http in hand (Java: runnerBoot).
func (f *pipelineTestTargetFixture) runnerBoot(runner proc.Runner, http api.Requester,
	env map[string]string) *Boot {
	f.t.Helper()
	config := map[string]string{"QITS_SRC": filepath.Join(f.temp, "src")}
	for k, v := range env {
		config[k] = v
	}
	b := testBoot(f.t, config, runner, http)
	b.State.SrcDir = filepath.Join(f.temp, "src")
	b.State.WrapperDir = f.temp
	f.writeRunnerPin(b, pipelineTestTargetPin)
	// The bootstrap's own pair, as idp-bootstrap-client records it.
	b.State.BootstrapClientID = "prod-qits-bootstrap"
	b.State.BootstrapSecret = "boot"
	// qits-dns's upstreams come from this text, never the test host's own file.
	b.resolvConf = func() (string, error) { return pipelineTestTargetResolvConf, nil }
	b.probeImage = func(context.Context) string { return "qits-bootstrap:0123abcd" }
	names, err := platform.NewSourceNames("qits.qits-dev.eu")
	if err != nil {
		f.t.Fatal(err)
	}
	b.nameSources(names)
	return b
}

// phaseBoot is the boot a target phase runs in: a bootstrap client, so a machine write has a token,
// and the domain every boot has (Java: runnerPhaseBoot).
func (f *pipelineTestTargetFixture) phaseBoot(runner proc.Runner, http *apitest.Canned,
	env map[string]string) *Boot {
	f.t.Helper()
	config := map[string]string{"QITS_DOMAIN": "qits-dev.eu", "QITS_PUBLIC_IP": "203.0.113.7",
		"QITS_ACME_MODE": "production"}
	for k, v := range env {
		config[k] = v
	}
	http.Answer("FORM http://prod-qits-idp-goservice:8080/idp/token", 200,
		`{"access_token":"bootstrap-bearer","expires_in":3600}`)
	b := f.runnerBoot(runner, http, config)
	// A 16 GB machine, whatever runs this suite.
	b.hostMemory = func() int64 { return 16 << 30 }
	http.Answer(pipelineTestTargetOffer, 200, "{}")
	return b
}

// tgBoot is the boot a target phase runs in, with qits-system's runner pin (Java: tgPhaseBoot).
func (f *pipelineTestTargetFixture) tgBoot(runner proc.Runner, http *apitest.Canned) *Boot {
	f.t.Helper()
	b := f.phaseBoot(runner, http, nil)
	f.writeRunnerPin(b, pipelineTestTargetTgPin)
	return b
}

// pipelineTestTargetRunOf is the runner's docker create — its whole container contract — or nil.
func pipelineTestTargetRunOf(runner *proctest.Scripted) []string {
	for _, argv := range runner.Argv {
		if len(argv) > 1 && argv[1] == "create" {
			return argv
		}
	}
	return nil
}

// pipelineTestTargetRow is one target of qits-system's listing — a bare array of these.
func pipelineTestTargetRow(id, name string, registered, connected bool, lastSeenAt, more string) string {
	seen := "null"
	if lastSeenAt != "" {
		seen = `"` + lastSeenAt + `"`
	}
	row := `{"id":"` + id + `","name":"` + name + `","slotsTotal":0,` +
		`"reservations":{"ci":0,"workspace":1,"desk":1},"registered":` + pipelineTestTargetBool(registered) +
		`,"connected":` + pipelineTestTargetBool(connected) + `,"lastSeenAt":` + seen
	if more != "" {
		row += "," + more
	}
	return row + "}"
}

func pipelineTestTargetBool(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func pipelineTestTargetListing(rows ...string) string { return "[" + strings.Join(rows, ",") + "]" }

func pipelineTestTargetTargetsOf(rows ...string) []api.Node {
	return api.TargetsIn(api.Response{Status: 200, Body: pipelineTestTargetListing(rows...)})
}

// pipelineTestTargetRegistration is what qits-system's create and rotation answer: the target, the
// token, the line.
func pipelineTestTargetRegistration(id, token string) string {
	return `{"target":` + pipelineTestTargetRow(id, "localhost", false, false, "", "") +
		`,"registrationToken":"` + token + `","installLine":` +
		api.Quote("curl -fsSL -H 'Authorization: Bearer "+token+
			"' https://system.qits.qits-dev.eu/system/api/targets/"+
			"install.sh | sudo env QITS_SYSTEM_RUNNER_URL='https://system.qits.qits-dev.eu'"+
			" QITS_SYSTEM_RUNNER_ID='"+id+"' "+
			"QITS_SYSTEM_RUNNER_REGISTRATION_TOKEN='"+token+"' "+
			"QITS_SYSTEM_RUNNER_SLOTS='2' sh") + "}"
}

var pipelineTestTargetExternal = pipelineTestTargetRow(pipelineTestTargetOtherID, "node-2", true,
	true, "2026-10-23T10:00:00Z", "")

func pipelineTestTargetClaim(recorded string, rows ...string) pipelineRunnerClaim {
	return pipelineTargetDecision(pipelineTestTargetTargetsOf(rows...), recorded,
		func() string { return pipelineTestTargetHostName }).Claim
}

// pipelineTestTargetStart is target-localhost then target-runner, on one instance: the
// declaration hands the runner what it settled, in memory, as the plan's single pipelinePhases
// does.
func pipelineTestTargetStart(b *Boot, pc engine.PhaseContext) error {
	phases := newPipelinePhases(b)
	ctx := context.Background()
	if err := phases.localhostTarget().Action(ctx, pc); err != nil {
		return err
	}
	return phases.localhostRunner().Action(ctx, pc)
}

// pipelineTestTargetBeyondTheBearer is every call but the bootstrap's own token mint: qits-system
// is dialled with that bearer alone (qits-1333).
func pipelineTestTargetBeyondTheBearer(http *apitest.Canned) []string {
	var calls []string
	for _, call := range http.Calls {
		if call != "FORM http://prod-qits-idp-goservice:8080/idp/token" {
			calls = append(calls, call)
		}
	}
	return calls
}

func pipelineTestTargetCalls(http *apitest.Canned) []string {
	var calls []string
	for _, call := range http.Calls {
		if strings.Contains(call, "-qits-system-go:") {
			calls = append(calls, call)
		}
	}
	return calls
}

// pipelineTestTargetSubsequence fails unless want appears in lines in this order.
func pipelineTestTargetSubsequence(t *testing.T, lines []string, want ...string) {
	t.Helper()
	at := 0
	for _, line := range lines {
		if at < len(want) && line == want[at] {
			at++
		}
	}
	if at < len(want) {
		t.Errorf("no subsequence: %q missing from\n%s", want[at], strings.Join(lines, "\n"))
	}
}

func pipelineTestTargetEqual(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got %q\nwant %q", what, got, want)
	}
}

func pipelineTestTargetAnyLine(lines []string, test func(string) bool) bool {
	return slices.ContainsFunc(lines, test)
}

func pipelineTestTargetErr(t *testing.T, err error, contains ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error; wanted one containing %q", contains)
	}
	if _, skipped := engine.IsSkip(err); skipped {
		t.Fatalf("a skip, not a failure: %v", err)
	}
	for _, c := range contains {
		if !strings.Contains(err.Error(), c) {
			t.Errorf("error %q does not contain %q", err.Error(), c)
		}
	}
}

func pipelineTestTargetSkip(t *testing.T, err error, contains ...string) {
	t.Helper()
	reason, skipped := engine.IsSkip(err)
	if !skipped {
		t.Fatalf("not a skip: %v", err)
	}
	for _, c := range contains {
		if !strings.Contains(reason, c) {
			t.Errorf("skip %q does not contain %q", reason, c)
		}
	}
}

func pipelineTestTargetNoErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// pipelineTestTargetRunExpected is the runner's create, element for element.
func pipelineTestTargetRunExpected(slots string, withToken bool) []string {
	expected := []string{"docker", "create",
		"--name", pipelineTestTargetContainer,
		"--restart", "unless-stopped",
		"--label", "qits.system.runner.process=" + pipelineTestTargetRunnerID,
		"--label", "qits.system.runner.version=" + pipelineTestTargetTgPin,
		"-v", "/var/run/docker.sock:/var/run/docker.sock",
		"-v", "qits-system-runner-state-7c1d2f0e:/var/lib/qits-system-runner",
		"-e", "QITS_SYSTEM_RUNNER_ID=" + pipelineTestTargetRunnerID,
		"-e", "QITS_SYSTEM_RUNNER_SLOTS=" + slots,
		"-e", "QITS_SYSTEM_RUNNER_URL=https://system.qits.qits-dev.eu"}
	if withToken {
		expected = append(expected, "-e", "QITS_SYSTEM_RUNNER_REGISTRATION_TOKEN")
	}
	expected = append(expected, pipelineTestTargetShared...)
	expected = append(expected, "--dns", pipelineTestTargetEdgeVIP, "--dns", "1.1.1.1",
		"--dns", "9.9.9.9")
	return append(expected, pipelineTestTargetImageRef)
}

// --- this host's target -------------------------------------------------------------------------

// A cold platform: qits-system lists no target, so this installation declares its own.
func TestPipelineAnEmptyTargetListingIsDeclared(t *testing.T) {
	for _, recorded := range []string{"", pipelineTestTargetRunnerID} {
		if got := pipelineTestTargetClaim(recorded); got != pipelineRunnerClaimDeclare {
			t.Errorf("recorded %q: %s", recorded, got)
		}
	}
}

// The recorded id is proof on its own, beside somebody else's targets too.
func TestPipelineTheTargetWithTheRecordedIdIsOursWhateverItsName(t *testing.T) {
	for _, name := range []string{"localhost", pipelineTestTargetHostName, "ubuntu-16gb-fsn1-1"} {
		got := pipelineTestTargetClaim(pipelineTestTargetRunnerID, pipelineTestTargetExternal,
			pipelineTestTargetRow(pipelineTestTargetRunnerID, name, true, true, "2026-10-23T10:00:00Z", ""))
		if got != pipelineRunnerClaimOurs {
			t.Errorf("%s: %s", name, got)
		}
	}
	// Another target took the old name, or has this host's: the id decides, not the name.
	for _, name := range []string{"localhost", pipelineTestTargetHostName} {
		decision := pipelineTargetDecision(pipelineTestTargetTargetsOf(
			pipelineTestTargetRow(pipelineTestTargetOtherID, name, true, true, "2026-10-23T10:00:00Z", ""),
			pipelineTestTargetRow(pipelineTestTargetRunnerID, "renamed", true, true, "2026-10-23T10:00:00Z", "")),
			pipelineTestTargetRunnerID, func() string { return pipelineTestTargetHostName })
		if decision.Claim != pipelineRunnerClaimOurs ||
			decision.Row.Path("id").AsText() != pipelineTestTargetRunnerID {
			t.Errorf("%s: %+v", name, decision)
		}
	}
}

// THE CRASH WINDOW — the only target, never registered, never seen — is adopted: a boot that died
// between the create and the record left it, and nothing ever ran as it.
func TestPipelineALoneNeverUsedTargetOfABootstrapsNameIsAdopted(t *testing.T) {
	// The hostname is this version's name, localhost that of every version before qits-4999.
	for _, name := range []string{pipelineTestTargetHostName, "localhost"} {
		lone := pipelineTargetDecision(pipelineTestTargetTargetsOf(
			pipelineTestTargetRow(pipelineTestTargetRunnerID, name, false, false, "", "")), "",
			func() string { return pipelineTestTargetHostName })
		if lone.Claim != pipelineRunnerClaimOurs || lone.Row.Path("id").AsText() != pipelineTestTargetRunnerID {
			t.Errorf("%s: %+v", name, lone)
		}
	}
	// Declared by a person a minute ago, perhaps: nothing says it is this host's.
	if got := pipelineTestTargetClaim("", pipelineTestTargetRow(pipelineTestTargetRunnerID, "node-2",
		false, false, "", "")); got != pipelineRunnerClaimNotOurs {
		t.Errorf("node-2: %s", got)
	}
	// Used once, or not alone: a name proves nothing.
	for _, name := range []string{pipelineTestTargetHostName, "localhost"} {
		for i, rows := range [][]string{
			{pipelineTestTargetRow(pipelineTestTargetRunnerID, name, true, false, "", "")},
			{pipelineTestTargetRow(pipelineTestTargetRunnerID, name, false, false, "2026-10-23T10:00:00Z", "")},
			{pipelineTestTargetExternal, pipelineTestTargetRow(pipelineTestTargetRunnerID, name, false, false, "", "")},
		} {
			if got := pipelineTestTargetClaim("", rows...); got != pipelineRunnerClaimNotOurs {
				t.Errorf("%s #%d: %s", name, i, got)
			}
		}
	}
}

// The hostname up to its first dot in lower case, or the setting; what is no name is refused.
func TestPipelineANewTargetsNameIsADnsLabelOrRefused(t *testing.T) {
	for _, name := range []string{"ubuntu-16gb-fsn1-1", "a", strings.Repeat("a", 63), "xn--caf-dma"} {
		got, err := pipelineRequireNewTargetName(name)
		if err != nil || got != name {
			t.Errorf("%s: %q %v", name, got, err)
		}
	}
	for _, name := range []string{"", "1host", "my_host", "host-", "-host", "Host", "a.b",
		strings.Repeat("a", 64), "localhost", "capacity", "usage", "warm-images",
		"a1a25641-1c9d-764b-89ef-c5cfb830e3f9", "a1a256411c9d764b89efc5cfb830e3f9"} {
		_, err := pipelineRequireNewTargetName(name)
		if err == nil || !strings.Contains(err.Error(), "Set QITS_TARGET_NAME in .env and rerun") {
			t.Errorf("%q: %v", name, err)
		}
	}
}

// The setting names the target in the hostname's place, and a bad one declares nothing.
func TestPipelineTheSettingNamesTheTargetInTheHostnamesPlace(t *testing.T) {
	f := pipelineTestTargetNew(t)
	http := apitest.New().Answer("GET "+pipelineTestTargetTargets, 200, pipelineTestTargetListing()).
		Answer("POST "+pipelineTestTargetTargets, 201,
			pipelineTestTargetRegistration(pipelineTestTargetRunnerID, pipelineTestTargetToken))
	pipelineTestTargetNoErr(t, pipelineTestTargetStart(f.phaseBoot(pipelineTestTargetDocker(nil, true, true),
		http, map[string]string{"QITS_TARGET_NAME": "build-box"}), &recorder{}))
	if body := http.Bodies["POST "+pipelineTestTargetTargets]; !strings.HasPrefix(body, `{"name":"build-box",`) {
		t.Errorf("body %s", body)
	}

	g := pipelineTestTargetNew(t)
	refused := apitest.New().Answer("GET "+pipelineTestTargetTargets, 200, pipelineTestTargetListing())
	err := pipelineTestTargetStart(g.phaseBoot(pipelineTestTargetDocker(nil, true, true), refused,
		map[string]string{"QITS_TARGET_NAME": "build_box"}), &recorder{})
	pipelineTestTargetErr(t, err, "'build_box' cannot be the name of this host's target")
	pipelineTestTargetEqual(t, "calls", pipelineTestTargetCalls(refused),
		[]string{"GET " + pipelineTestTargetTargets})
}

// A RERUN OVER A RENAMED TARGET keeps it: nothing is declared and nothing renamed, the hostname's
// own validity included, which only a new target needs.
func TestPipelineARerunKeepsARenamedTargetOnAHostWhoseNameIsNoTargetName(t *testing.T) {
	f := pipelineTestTargetNew(t)
	f.recordTarget()
	http := apitest.New().Answer("GET "+pipelineTestTargetTargets, 200,
		pipelineTestTargetListing(pipelineTestTargetExternal,
			pipelineTestTargetRow(pipelineTestTargetRunnerID, "renamed", true, true, "2026-10-23T10:00:00Z",
				`"quarantined":false`)))
	b := f.phaseBoot(pipelineTestTargetDocker([]string{pipelineTestTargetContainer + " running"}, true, true),
		http, map[string]string{"QITS_TARGET_NAME": "1_host"})

	pipelineTestTargetNoErr(t, pipelineTestTargetStart(b, &recorder{}))
	pipelineTestTargetNoErr(t, newPipelinePhases(b).localhostTargetConnected().Action(context.Background(), &recorder{}))

	if b.State.TargetID != pipelineTestTargetRunnerID || b.State.TargetName != "renamed" ||
		b.State.TargetContainer != pipelineTestTargetContainer {
		t.Errorf("state %q %q %q", b.State.TargetID, b.State.TargetName, b.State.TargetContainer)
	}
	for _, call := range pipelineTestTargetBeyondTheBearer(http) {
		if call != "GET "+pipelineTestTargetTargets {
			t.Errorf("call %s", call)
		}
	}
	if !strings.Contains(f.state(), "LOCALHOST_TARGET_ID="+pipelineTestTargetRunnerID+"\n") {
		t.Errorf("state file %q", f.state())
	}
}

// THE LIVE ESTATE: targets a person installed and no localhost, a localhost with another id than
// the recorded one, or one that was used — all somebody else's.
func TestPipelineAForeignLocalhostTargetOrOtherTargetsAreSomebodyElses(t *testing.T) {
	host := func() string { return pipelineTestTargetHostName }
	foreign := pipelineTargetDecision(pipelineTestTargetTargetsOf(pipelineTestTargetRow(
		pipelineTestTargetRunnerID, "localhost", true, true, "2026-10-23T10:00:00Z", "")),
		pipelineTestTargetOtherID, host)
	if foreign.Claim != pipelineRunnerClaimNotOurs || !strings.Contains(foreign.Reason, pipelineTestTargetRunnerID) ||
		!strings.Contains(foreign.Reason, "recorded "+pipelineTestTargetOtherID) {
		t.Errorf("foreign %+v", foreign)
	}
	if got := pipelineTestTargetClaim("", pipelineTestTargetRow(pipelineTestTargetRunnerID, "localhost",
		true, false, "", "")); got != pipelineRunnerClaimNotOurs {
		t.Errorf("used localhost: %s", got)
	}
	others := pipelineTargetDecision(pipelineTestTargetTargetsOf(pipelineTestTargetExternal), "", host)
	if others.Claim != pipelineRunnerClaimNotOurs || !strings.Contains(others.Reason, "1 target") ||
		!strings.Contains(others.Reason, "recorded no target") {
		t.Errorf("others %+v", others)
	}
	if got := pipelineTestTargetClaim("", pipelineTestTargetExternal, pipelineTestTargetRow(
		pipelineTestTargetRunnerID, "localhost", false, false, "", "")); got != pipelineRunnerClaimNotOurs {
		t.Errorf("beside another: %s", got)
	}
}

// THE CONTAINER IS THE INSTALL LINE'S, element for element — the toolkit template's docker run as
// qits-system renders it: the three values in the template's order, the token by NAME, then the
// Targets page's three shared volumes. Made a create with qits-dns's --dns list, the VIP first
// (qits-2811) — qits-2775's successor shape. No --network: the primary network stays the default
// bridge, and qits-private is joined after the create. No builder: nothing else the line does not
// set.
func TestPipelineTheTargetRunnerContainerIsTheInstallLinesOwn(t *testing.T) {
	f := pipelineTestTargetNew(t)
	b := f.phaseBoot(pipelineTestTargetDocker(nil, true, true), apitest.New(), nil)
	ctx := context.Background()
	run, err := newPipelinePhases(b).targetRunCommand(ctx, pipelineTestTargetRunnerID,
		pipelineTestTargetTgPin, pipelineTestTargetImageRef, 3, pipelineTestTargetToken,
		"https://system.qits.qits-dev.eu", pipelineTestTargetEdgeDNS)
	pipelineTestTargetNoErr(t, err)

	pipelineTestTargetEqual(t, "create", run.Argv(), pipelineTestTargetRunExpected("3", true))
	for _, argument := range run.Argv() {
		if argument == "--network" || strings.Contains(argument, "BUILDKIT") ||
			strings.Contains(argument, pipelineTestTargetToken) {
			t.Errorf("argument %q", argument)
		}
	}
	if run.Env()["QITS_SYSTEM_RUNNER_REGISTRATION_TOKEN"] != pipelineTestTargetToken {
		t.Errorf("env %v", run.Env())
	}
	if got := run.MaskText("refused " + pipelineTestTargetToken); got != "refused ***" {
		t.Errorf("masked %q", got)
	}

	registered, err := newPipelinePhases(b).targetRunCommand(ctx, pipelineTestTargetRunnerID,
		pipelineTestTargetTgPin, pipelineTestTargetImageRef, 3, "",
		"https://system.qits.qits-dev.eu", pipelineTestTargetEdgeDNS)
	pipelineTestTargetNoErr(t, err)
	if slices.Contains(registered.Argv(), "QITS_SYSTEM_RUNNER_REGISTRATION_TOKEN") {
		t.Errorf("registered carries the token name: %q", registered.Argv())
	}
	pipelineTestTargetSubsequence(t, registered.Argv(), pipelineTestTargetShared...)
	if len(registered.Env()) != 0 {
		t.Errorf("registered env %v", registered.Env())
	}
}

// A COLD PLATFORM, whole. The store answers for the pinned image, the host pulls it with this run's
// own client, the three shared volumes are made sure of, the target is declared with its
// reservations and recorded before anything else, the stale client goes, and the container starts
// on the line's contract with this host's computed slots and the token from the answer's own field.
func TestPipelineAColdPlatformGetsItsTargetDeclaredRecordedAndStarted(t *testing.T) {
	f := pipelineTestTargetNew(t)
	var configs []string
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		line := strings.Join(argv, " ")
		if edge, ok := pipelineTestTargetEdgeAndCreate(line); ok {
			return edge
		}
		if strings.HasPrefix(line, "docker ps -a") {
			return proctest.OK()
		}
		if strings.HasPrefix(line, "docker image inspect") || strings.HasPrefix(line, "docker volume inspect") {
			return proctest.Failed("absent")
		}
		if slices.Contains(argv, "pull") {
			text, err := os.ReadFile(filepath.Join(argv[2], "config.json"))
			if err != nil {
				configs = append(configs, "unreadable: "+err.Error())
			} else {
				configs = append(configs, string(text))
			}
		}
		return proctest.OK()
	})
	http := apitest.New().
		Answer("GET "+pipelineTestTargetTargets, 200, pipelineTestTargetListing()).
		Answer(pipelineTestTargetManifest, 200, "").
		Answer("POST "+pipelineTestTargetTargets, 201,
			pipelineTestTargetRegistration(pipelineTestTargetRunnerID, pipelineTestTargetToken))
	b := f.tgBoot(runner, http)
	pc := &recorder{}

	pipelineTestTargetNoErr(t, pipelineTestTargetStart(b, pc))

	slots := platform.TargetSlotsFor(16<<30, 2)
	post := "POST " + pipelineTestTargetTargets
	if got := http.Bodies[post]; got != `{"name":"platform-host","description":"this platform's own host,`+
		` declared by qits-bootstrap","reservations":{"workspace":1,"desk":1}}` {
		t.Errorf("create body %s", got)
	}
	if got := http.Headers[post]["Authorization"]; got != "Bearer bootstrap-bearer" {
		t.Errorf("create bearer %q", got)
	}
	if !strings.Contains(f.state(), "LOCALHOST_TARGET_ID="+pipelineTestTargetRunnerID+"\n") {
		t.Errorf("state %q", f.state())
	}

	// Release memory, which the create cannot set, and before the runner's first ack.
	if got := http.Bodies[pipelineTestTargetOffer]; got != `{"releaseMemory":10240}` {
		t.Errorf("offer body %s", got)
	}
	if got := http.Headers[pipelineTestTargetOffer]["Authorization"]; got != "Bearer bootstrap-bearer" {
		t.Errorf("offer bearer %q", got)
	}
	pipelineTestTargetEqual(t, "calls", pipelineTestTargetCalls(http),
		[]string{"GET " + pipelineTestTargetTargets, post, pipelineTestTargetOffer})

	// The pull: by the host's daemon, over the public registry name, with a config of its own.
	lines := runner.Lines()
	if !pipelineTestTargetAnyLine(lines, func(line string) bool {
		return strings.HasPrefix(line, "docker --config ") && strings.HasSuffix(line, " pull "+pipelineTestTargetImageRef)
	}) {
		t.Errorf("no pull in\n%s", strings.Join(lines, "\n"))
	}
	if len(configs) != 1 || !strings.Contains(configs[0], "registry.qits.qits-dev.eu") {
		t.Errorf("configs %q", configs)
	}
	run := pipelineTestTargetRunOf(runner)
	// The external volumes exist before the runner that may only mount them starts.
	pipelineTestTargetSubsequence(t, lines, "docker volume create qits_shared_dot_claude",
		"docker volume create qits_shared_m2", "docker volume create qits_shared_pnpm",
		strings.Join(run, " "))

	pipelineTestTargetEqual(t, "create", run, pipelineTestTargetRunExpected(strconv.Itoa(slots), true))
	// qits-2775's three steps, by the id the create printed: joined to qits-private BEFORE the
	// runner's process ever runs, then started.
	pipelineTestTargetSubsequence(t, lines, strings.Join(run, " "),
		"docker network connect qits-private "+pipelineTestTargetCreatedID,
		"docker start "+pipelineTestTargetCreatedID)
	pipelineTestTargetSubsequence(t, lines,
		"docker run --rm --entrypoint rm -v qits-system-runner-state-7c1d2f0e:"+
			"/var/lib/qits-system-runner "+pipelineTestTargetImageRef+
			" -f /var/lib/qits-system-runner/client.json",
		strings.Join(run, " "))
	for _, cmd := range runner.Cmds {
		if slices.Equal(cmd.Argv(), run) && cmd.Env()["QITS_SYSTEM_RUNNER_REGISTRATION_TOKEN"] != pipelineTestTargetToken {
			t.Errorf("run env %v", cmd.Env())
		}
	}
	for _, line := range append(lines, pc.logs...) {
		if strings.Contains(line, pipelineTestTargetToken) {
			t.Errorf("token in %q", line)
		}
	}
	if b.State.TargetID != pipelineTestTargetRunnerID || b.State.TargetContainer != pipelineTestTargetContainer {
		t.Errorf("state %q %q", b.State.TargetID, b.State.TargetContainer)
	}
}

// THE DECLARATION PULLS NOTHING AND STARTS NOTHING (qits-2830): target-localhost asks the store and
// declares, and the runner's pull — a host pull of the private registry — and its start are
// target-runner's, after host-join.
func TestPipelineTheDeclarationPullsNothingAndTheRunnerPhasePullsAndStarts(t *testing.T) {
	f := pipelineTestTargetNew(t)
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		line := strings.Join(argv, " ")
		if edge, ok := pipelineTestTargetEdgeAndCreate(line); ok {
			return edge
		}
		if strings.HasPrefix(line, "docker image inspect") || strings.HasPrefix(line, "docker volume inspect") {
			return proctest.Failed("absent")
		}
		return proctest.OK()
	})
	http := apitest.New().
		Answer("GET "+pipelineTestTargetTargets, 200, pipelineTestTargetListing()).
		Answer(pipelineTestTargetManifest, 200, "").
		Answer("POST "+pipelineTestTargetTargets, 201,
			pipelineTestTargetRegistration(pipelineTestTargetRunnerID, pipelineTestTargetToken))
	b := f.tgBoot(runner, http)
	phases := newPipelinePhases(b)
	pc := &recorder{}
	ctx := context.Background()

	pipelineTestTargetNoErr(t, phases.localhostTarget().Action(ctx, pc))

	if b.State.TargetID != pipelineTestTargetRunnerID || b.State.TargetContainer != "" {
		t.Errorf("state %q %q", b.State.TargetID, b.State.TargetContainer)
	}
	if pipelineTestTargetAnyLine(runner.Lines(), func(l string) bool { return strings.Contains(l, " pull ") }) {
		t.Error("the declaration pulled")
	}
	if pipelineTestTargetRunOf(runner) != nil {
		t.Error("the declaration created a runner")
	}

	pipelineTestTargetNoErr(t, phases.localhostRunner().Action(ctx, pc))

	if !pipelineTestTargetAnyLine(runner.Lines(), func(l string) bool {
		return strings.HasSuffix(l, " pull "+pipelineTestTargetImageRef)
	}) {
		t.Error("no pull")
	}
	if pipelineTestTargetRunOf(runner) == nil || b.State.TargetContainer != pipelineTestTargetContainer {
		t.Errorf("no runner: %q", b.State.TargetContainer)
	}
	// A second instance knows nothing of what the first declared: it starts no runner.
	pipelineTestTargetSkip(t, newPipelinePhases(b).localhostRunner().Action(ctx, pc))
}

// THE HARD RULE, on the live estate: its targets are somebody's, so nothing is started — no store
// read, no create, no docker — and the wait skips with it.
func TestPipelineAPlatformWhoseTargetsAreSomebodyElsesGetsNoTarget(t *testing.T) {
	f := pipelineTestTargetNew(t)
	runner := pipelineTestTargetDocker(nil, true, true)
	http := apitest.New().Answer("GET "+pipelineTestTargetTargets, 200,
		pipelineTestTargetListing(pipelineTestTargetExternal))
	b := f.tgBoot(runner, http)
	b.State.TargetID = "left-by-an-earlier-phase"

	pipelineTestTargetSkip(t, pipelineTestTargetStart(b, &recorder{}), "somebody's")
	pipelineTestTargetEqual(t, "calls", pipelineTestTargetBeyondTheBearer(http),
		[]string{"GET " + pipelineTestTargetTargets})
	if len(runner.Argv) != 0 {
		t.Errorf("docker ran: %q", runner.Lines())
	}
	if b.State.TargetID != "" {
		t.Errorf("target id %q", b.State.TargetID)
	}
	if _, err := os.Stat(f.stateFile()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("state file written: %v", err)
	}

	pipelineTestTargetSkip(t, newPipelinePhases(b).localhostTargetConnected().Action(context.Background(),
		&recorder{}), "started no runner")
	pipelineTestTargetEqual(t, "calls", pipelineTestTargetBeyondTheBearer(http),
		[]string{"GET " + pipelineTestTargetTargets})
}

// A listing that does not answer starts nothing: not knowing whose targets there are.
func TestPipelineAListingThatDoesNotAnswerStartsNothing(t *testing.T) {
	f := pipelineTestTargetNew(t)
	runner := pipelineTestTargetDocker(nil, true, true)
	http := apitest.New().Answer("GET "+pipelineTestTargetTargets, 503, "down")
	pipelineTestTargetErr(t, pipelineTestTargetStart(f.tgBoot(runner, http), &recorder{}),
		"did not list its targets")
	if len(runner.Argv) != 0 {
		t.Errorf("docker ran: %q", runner.Lines())
	}
}

// The seed's own build, under its bare name, is tagged under the public name and started.
func TestPipelineTheSeedBuiltRunnerImageIsTaggedRatherThanPulled(t *testing.T) {
	f := pipelineTestTargetNew(t)
	tagged := false
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		line := strings.Join(argv, " ")
		if edge, ok := pipelineTestTargetEdgeAndCreate(line); ok {
			return edge
		}
		if strings.HasPrefix(line, "docker tag ") {
			tagged = true
		}
		if strings.HasPrefix(line, "docker image inspect") {
			held := strings.Contains(line, "qits/qits-system-runner-go:"+pipelineTestTargetTgPin)
			if strings.Contains(line, pipelineTestTargetImageRef) {
				held = tagged
			}
			if held {
				return proctest.OK("sha256:abc")
			}
			return proctest.Failed("absent")
		}
		if strings.HasPrefix(line, "docker volume inspect") {
			return proctest.Failed("absent")
		}
		return proctest.OK()
	})
	http := apitest.New().
		Answer("GET "+pipelineTestTargetTargets, 200, pipelineTestTargetListing()).
		Answer("POST "+pipelineTestTargetTargets, 201,
			pipelineTestTargetRegistration(pipelineTestTargetRunnerID, pipelineTestTargetToken))

	pipelineTestTargetNoErr(t, pipelineTestTargetStart(f.tgBoot(runner, http), &recorder{}))

	lines := runner.Lines()
	if !slices.Contains(lines, "docker tag qits/qits-system-runner-go:"+pipelineTestTargetTgPin+" "+
		pipelineTestTargetImageRef) {
		t.Errorf("no tag in\n%s", strings.Join(lines, "\n"))
	}
	if pipelineTestTargetAnyLine(lines, func(l string) bool { return strings.Contains(l, " pull ") }) {
		t.Error("pulled")
	}
	if slices.ContainsFunc(http.Calls, func(c string) bool { return strings.Contains(c, "/manifests/") }) {
		t.Error("asked the store")
	}
	if run := pipelineTestTargetRunOf(runner); len(run) == 0 || run[len(run)-1] != pipelineTestTargetImageRef {
		t.Errorf("run %q", run)
	}
}

// The rerun arms over a target recorded as ours: what docker holds decides.
func TestPipelineOurTargetsRerunArms(t *testing.T) {
	t.Run("ourTargetsStoppedContainerIsStartedAndNothingIsMinted", func(t *testing.T) {
		f := pipelineTestTargetNew(t)
		f.recordTarget()
		runner := pipelineTestTargetDocker([]string{pipelineTestTargetContainer + " exited"}, true, true)
		http := apitest.New().Answer("GET "+pipelineTestTargetTargets, 200,
			pipelineTestTargetListing(pipelineTestTargetExternal, pipelineTestTargetRow(
				pipelineTestTargetRunnerID, "localhost", true, false, "2026-10-23T10:00:00Z", "")))
		b := f.tgBoot(runner, http)

		pipelineTestTargetNoErr(t, pipelineTestTargetStart(b, &recorder{}))

		lines := runner.Lines()
		for _, want := range []string{"docker ps -a --filter label=qits.system.runner.process=" +
			pipelineTestTargetRunnerID + " --format {{.Names}} {{.State}}",
			"docker start " + pipelineTestTargetContainer} {
			if !slices.Contains(lines, want) {
				t.Errorf("missing %q in\n%s", want, strings.Join(lines, "\n"))
			}
		}
		if pipelineTestTargetRunOf(runner) != nil {
			t.Error("created a runner")
		}
		pipelineTestTargetEqual(t, "calls", pipelineTestTargetCalls(http),
			[]string{"GET " + pipelineTestTargetTargets})
		if b.State.TargetContainer != pipelineTestTargetContainer {
			t.Errorf("container %q", b.State.TargetContainer)
		}
	})

	t.Run("ourTargetsRunningContainerIsLeftAlone", func(t *testing.T) {
		f := pipelineTestTargetNew(t)
		f.recordTarget()
		successor := "qits-system-runner-7c1d2f0e-2026.1101.90000"
		runner := pipelineTestTargetDocker([]string{successor + " running",
			pipelineTestTargetContainer + " exited"}, true, true)
		http := apitest.New().Answer("GET "+pipelineTestTargetTargets, 200,
			pipelineTestTargetListing(pipelineTestTargetRow(pipelineTestTargetRunnerID, "localhost",
				true, true, "2026-10-23T10:00:00Z", "")))
		b := f.tgBoot(runner, http)

		pipelineTestTargetNoErr(t, pipelineTestTargetStart(b, &recorder{}))

		if pipelineTestTargetAnyLine(runner.Lines(), func(l string) bool {
			return strings.HasPrefix(l, "docker start") || strings.HasPrefix(l, "docker create")
		}) {
			t.Errorf("touched it:\n%s", strings.Join(runner.Lines(), "\n"))
		}
		if b.State.TargetContainer != successor {
			t.Errorf("container %q", b.State.TargetContainer)
		}
	})

	// Ours, registered, its container gone and its volume kept: started WITHOUT a token, on the
	// client the volume holds — which is not cleared, being the only credential it has.
	t.Run("ourRegisteredTargetIsRestartedOnItsVolumeWithNoToken", func(t *testing.T) {
		f := pipelineTestTargetNew(t)
		f.recordTarget()
		runner := pipelineTestTargetDocker(nil, true, true)
		http := apitest.New().Answer("GET "+pipelineTestTargetTargets, 200,
			pipelineTestTargetListing(pipelineTestTargetRow(pipelineTestTargetRunnerID, "localhost",
				true, false, "2026-10-23T10:00:00Z", "")))

		pipelineTestTargetNoErr(t, pipelineTestTargetStart(f.tgBoot(runner, http), &recorder{}))

		pipelineTestTargetEqual(t, "calls", pipelineTestTargetCalls(http),
			[]string{"GET " + pipelineTestTargetTargets})
		run := pipelineTestTargetRunOf(runner)
		if run == nil || slices.Contains(run, "QITS_SYSTEM_RUNNER_REGISTRATION_TOKEN") ||
			!slices.Contains(run, "QITS_SYSTEM_RUNNER_ID="+pipelineTestTargetRunnerID) ||
			run[len(run)-1] != pipelineTestTargetImageRef {
			t.Errorf("run %q", run)
		}
		if pipelineTestTargetAnyLine(runner.Lines(), func(l string) bool { return strings.Contains(l, "client.json") }) {
			t.Error("cleared the client")
		}
	})

	// A rotation answered 409 registered meanwhile: the registered arm, not a failure.
	t.Run("aTargetThatRegisteredMeanwhileIsStartedWithNoToken", func(t *testing.T) {
		f := pipelineTestTargetNew(t)
		f.recordTarget()
		runner := pipelineTestTargetDocker(nil, true, true)
		http := apitest.New().
			Answer("GET "+pipelineTestTargetTargets, 200, pipelineTestTargetListing(
				pipelineTestTargetRow(pipelineTestTargetRunnerID, "localhost", false, false, "", ""))).
			Answer("POST "+pipelineTestTargetTargets+"/"+pipelineTestTargetRunnerID+"/registration-token", 409, "{}")

		pipelineTestTargetNoErr(t, pipelineTestTargetStart(f.tgBoot(runner, http), &recorder{}))

		if run := pipelineTestTargetRunOf(runner); run == nil ||
			slices.Contains(run, "QITS_SYSTEM_RUNNER_REGISTRATION_TOKEN") {
			t.Errorf("run %q", run)
		}
	})

	// Ours by the recorded id, registered, with no container and a gone volume: the CI runner's
	// arm, naming qits-system's target and its door.
	t.Run("ourRegisteredTargetWithNoVolumeStopsTheBootNamingTheTarget", func(t *testing.T) {
		f := pipelineTestTargetNew(t)
		f.recordTarget()
		runner := pipelineTestTargetDocker(nil, true, false)
		http := apitest.New().Answer("GET "+pipelineTestTargetTargets, 200,
			pipelineTestTargetListing(pipelineTestTargetRow(pipelineTestTargetRunnerID, "localhost",
				true, false, "2026-10-23T10:00:00Z", "")))

		pipelineTestTargetErr(t, pipelineTestTargetStart(f.tgBoot(runner, http), &recorder{}),
			"target localhost ("+pipelineTestTargetRunnerID, "qits-system-runner-state-7c1d2f0e",
			"DELETE /system/api/targets/"+pipelineTestTargetRunnerID)
		if pipelineTestTargetRunOf(runner) != nil {
			t.Error("created a runner")
		}
	})

	// Ours, unregistered, no container: a fresh token from the rotation's own field.
	t.Run("ourUnregisteredTargetIsGivenAFreshTokenAndStarted", func(t *testing.T) {
		f := pipelineTestTargetNew(t)
		f.recordTarget()
		runner := pipelineTestTargetDocker(nil, true, true)
		rotate := "POST " + pipelineTestTargetTargets + "/" + pipelineTestTargetRunnerID + "/registration-token"
		http := apitest.New().
			Answer("GET "+pipelineTestTargetTargets, 200, pipelineTestTargetListing(
				pipelineTestTargetRow(pipelineTestTargetRunnerID, "localhost", false, false, "", ""))).
			Answer(rotate, 200, pipelineTestTargetRegistration(pipelineTestTargetRunnerID, "qits_tok_rotated789"))

		pipelineTestTargetNoErr(t, pipelineTestTargetStart(f.tgBoot(runner, http), &recorder{}))

		pipelineTestTargetEqual(t, "calls", pipelineTestTargetCalls(http),
			[]string{"GET " + pipelineTestTargetTargets, pipelineTestTargetOffer, rotate})
		if got := http.Headers[rotate]["Authorization"]; got != "Bearer bootstrap-bearer" {
			t.Errorf("rotate bearer %q", got)
		}
		run := pipelineTestTargetRunOf(runner)
		for _, cmd := range runner.Cmds {
			if slices.Equal(cmd.Argv(), run) && cmd.Env()["QITS_SYSTEM_RUNNER_REGISTRATION_TOKEN"] != "qits_tok_rotated789" {
				t.Errorf("env %v", cmd.Env())
			}
		}
		if pipelineTestTargetAnyLine(runner.Lines(), func(l string) bool { return strings.Contains(l, "qits_tok_rotated789") }) {
			t.Error("token on a line")
		}
	})
}

// With the machine gate off a runner registers and can never connect: said, not waited out.
func TestPipelineWithTheMachineGateOffTheTargetPhaseStopsTheBoot(t *testing.T) {
	f := pipelineTestTargetNew(t)
	runner := pipelineTestTargetDocker(nil, true, false)
	http := apitest.New().Answer("GET "+pipelineTestTargetTargets, 200, pipelineTestTargetListing())
	b := f.phaseBoot(runner, http, map[string]string{"QITS_MACHINE_AUTH": "0"})

	pipelineTestTargetErr(t, pipelineTestTargetStart(b, &recorder{}), "QITS_MACHINE_AUTH=0")
	pipelineTestTargetEqual(t, "calls", pipelineTestTargetCalls(http), []string{"GET " + pipelineTestTargetTargets})
	if len(runner.Argv) != 0 {
		t.Errorf("docker ran: %q", runner.Lines())
	}
}

// A refused create stops the boot in qits-system's own words, and a create that answered no token
// stops it without printing the answer.
func TestPipelineARefusedOrTokenlessCreateStopsTheBoot(t *testing.T) {
	f := pipelineTestTargetNew(t)
	runner := pipelineTestTargetDocker(nil, true, false)
	refused := apitest.New().Answer("GET "+pipelineTestTargetTargets, 200, pipelineTestTargetListing()).
		Answer("POST "+pipelineTestTargetTargets, 503, "This qits-system commissions no credentials")
	pipelineTestTargetErr(t, pipelineTestTargetStart(f.tgBoot(runner, refused), &recorder{}),
		"503", "commissions no credentials")
	if pipelineTestTargetRunOf(runner) != nil {
		t.Error("created a runner")
	}

	tokenless := apitest.New().Answer("GET "+pipelineTestTargetTargets, 200, pipelineTestTargetListing()).
		Answer("POST "+pipelineTestTargetTargets, 201, `{"target":`+pipelineTestTargetRow(
			pipelineTestTargetRunnerID, "localhost", false, false, "", "")+
			`,"installLine":"secret-looking-body"}`)
	err := pipelineTestTargetStart(f.tgBoot(runner, tokenless), &recorder{})
	pipelineTestTargetErr(t, err, "no registration token")
	if strings.Contains(err.Error(), "secret-looking-body") {
		t.Errorf("printed the answer: %v", err)
	}
	if pipelineTestTargetRunOf(runner) != nil {
		t.Error("created a runner")
	}
}

// No image in the store, no target — and nothing declared for a runner that cannot start.
func TestPipelineATargetRunnerImageTheStoreDoesNotHoldStopsThePhaseNamingIt(t *testing.T) {
	f := pipelineTestTargetNew(t)
	runner := pipelineTestTargetDocker(nil, false, false)
	http := apitest.New().Answer("GET "+pipelineTestTargetTargets, 200, pipelineTestTargetListing()).
		Answer(pipelineTestTargetManifest, 404, "")

	pipelineTestTargetErr(t, pipelineTestTargetStart(f.tgBoot(runner, http), &recorder{}),
		"qits/qits-system-runner-go:"+pipelineTestTargetTgPin, "rerun without QITS_SKIP_BUILD")
	pipelineTestTargetEqual(t, "calls", pipelineTestTargetCalls(http), []string{"GET " + pipelineTestTargetTargets})
	if pipelineTestTargetRunOf(runner) != nil {
		t.Error("created a runner")
	}
}

// Declared, and no install line yet (qits-4784): qits-system answers 503 when it cannot reach
// qits-onboarding for the line's token, and the target is declared all the same. It is recorded as
// ours, and the runner phase asks for a token again. A 503 without a target stays a failure.
func TestPipelineATargetDeclaredWithoutAnInstallLineIsRecordedAndGivenItsTokenLater(t *testing.T) {
	f := pipelineTestTargetNew(t)
	runner := pipelineTestTargetDocker(nil, true, true)
	rotate := "POST " + pipelineTestTargetTargets + "/" + pipelineTestTargetRunnerID + "/registration-token"
	listings := 0
	http := apitest.New().
		AnswerWith("GET "+pipelineTestTargetTargets, func() api.Response {
			listings++
			if listings == 1 {
				return api.Response{Status: 200, Body: pipelineTestTargetListing()}
			}
			return api.Response{Status: 200, Body: pipelineTestTargetListing(pipelineTestTargetRow(
				pipelineTestTargetRunnerID, pipelineTestTargetHostName, false, false, "", ""))}
		}).
		Answer("POST "+pipelineTestTargetTargets, 503, `{"code":"ONBOARDING_UNAVAILABLE",`+
			`"message":"declared, and qits-onboarding did not answer"}`).
		Answer(rotate, 200, pipelineTestTargetRegistration(pipelineTestTargetRunnerID, "qits_tok_rotated789"))

	pipelineTestTargetNoErr(t, pipelineTestTargetStart(f.tgBoot(runner, http), &recorder{}))

	pipelineTestTargetEqual(t, "calls", pipelineTestTargetCalls(http), []string{"GET " + pipelineTestTargetTargets,
		"POST " + pipelineTestTargetTargets, "GET " + pipelineTestTargetTargets, pipelineTestTargetOffer, rotate})
	if !strings.Contains(f.state(), "LOCALHOST_TARGET_ID="+pipelineTestTargetRunnerID+"\n") {
		t.Errorf("state %q", f.state())
	}
	if pipelineTestTargetRunOf(runner) == nil {
		t.Error("no runner")
	}

	if err := os.Remove(f.stateFile()); err != nil {
		t.Fatal(err)
	}
	none := apitest.New().Answer("GET "+pipelineTestTargetTargets, 200, pipelineTestTargetListing()).
		Answer("POST "+pipelineTestTargetTargets, 503, `{"code":"IDP_UNAVAILABLE"}`)
	pipelineTestTargetErr(t, pipelineTestTargetStart(f.tgBoot(pipelineTestTargetDocker(nil, true, true), none),
		&recorder{}), "declaring target platform-host answered")
}

// No qits-dns, no runner — and nothing declared for one (qits-2811): the lookup is awaited,
// bounded, before the target is declared, and its miss is the phase's failure. Never a bridge-only
// runner that could not reach qits-system.
func TestPipelineWithoutAResolverEdgeTheTargetPhaseFailsNamingTheMissAndDeclaresNothing(t *testing.T) {
	f := pipelineTestTargetNew(t)
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		line := strings.Join(argv, " ")
		if strings.HasPrefix(line, "docker image inspect") {
			return proctest.OK("sha256:abc")
		}
		if !strings.HasPrefix(line, "docker service") {
			if edge, ok := pipelineTestTargetEdgeAndCreate(line); ok {
				return edge
			}
		}
		return proctest.OK()
	})
	http := apitest.New().Answer("GET "+pipelineTestTargetTargets, 200, pipelineTestTargetListing()).
		Answer("POST "+pipelineTestTargetTargets, 201,
			pipelineTestTargetRegistration(pipelineTestTargetRunnerID, pipelineTestTargetToken))
	b := f.phaseBoot(runner, http, map[string]string{"QITS_EDGE_READY_TIMEOUT": "PT0.2S",
		"QITS_POLL_INTERVAL": "PT0.001S"})

	pipelineTestTargetErr(t, pipelineTestTargetStart(b, &recorder{}), "no resolver is deployed yet",
		"qits-dns", "This host's target runner and its leases need qits-dns")
	pipelineTestTargetEqual(t, "calls", pipelineTestTargetCalls(http), []string{"GET " + pipelineTestTargetTargets})
	if pipelineTestTargetRunOf(runner) != nil {
		t.Error("created a runner")
	}
	if pipelineTestTargetAnyLine(runner.Lines(), func(l string) bool {
		return strings.HasPrefix(l, "docker run -d") || strings.HasPrefix(l, "docker start") ||
			strings.HasPrefix(l, "docker network connect")
	}) {
		t.Errorf("started something:\n%s", strings.Join(runner.Lines(), "\n"))
	}
	if _, err := os.Stat(f.stateFile()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("state written: %v", err)
	}
}

// A runner a dead run CREATED and never started may never have been joined to qits-private: it is
// removed, never started as it is, and the runner is created, joined and started afresh.
func TestPipelineARunnerCreatedAndNeverStartedIsRemovedAndStartedAfresh(t *testing.T) {
	f := pipelineTestTargetNew(t)
	f.recordTarget()
	runner := pipelineTestTargetDocker([]string{pipelineTestTargetContainer + " created"}, true, true)
	http := apitest.New().Answer("GET "+pipelineTestTargetTargets, 200,
		pipelineTestTargetListing(pipelineTestTargetRow(pipelineTestTargetRunnerID, "localhost",
			true, false, "2026-10-23T10:00:00Z", "")))
	b := f.tgBoot(runner, http)

	pipelineTestTargetNoErr(t, pipelineTestTargetStart(b, &recorder{}))

	lines := runner.Lines()
	removed := slices.IndexFunc(lines, func(l string) bool {
		return strings.HasPrefix(l, "docker rm ") && strings.HasSuffix(l, " "+pipelineTestTargetContainer)
	})
	if removed < 0 {
		t.Fatalf("not removed:\n%s", strings.Join(lines, "\n"))
	}
	pipelineTestTargetSubsequence(t, lines[removed:], strings.Join(pipelineTestTargetRunOf(runner), " "),
		"docker network connect qits-private "+pipelineTestTargetCreatedID,
		"docker start "+pipelineTestTargetCreatedID)
	if slices.Contains(lines, "docker start "+pipelineTestTargetContainer) {
		t.Error("started the leftover")
	}
	if b.State.TargetContainer != pipelineTestTargetContainer {
		t.Errorf("container %q", b.State.TargetContainer)
	}
}

// A join that fails starts nothing: the created container is removed, so its restart policy never
// brings an unjoined runner up behind the boot's back.
func TestPipelineARunnerThatCannotJoinQitsPrivateIsRemovedUnstarted(t *testing.T) {
	f := pipelineTestTargetNew(t)
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		line := strings.Join(argv, " ")
		if strings.HasPrefix(line, "docker network connect") {
			return proctest.Failed("Error response from daemon: network qits-private not found")
		}
		if edge, ok := pipelineTestTargetEdgeAndCreate(line); ok {
			return edge
		}
		if strings.HasPrefix(line, "docker image inspect") {
			return proctest.OK("sha256:abc")
		}
		if strings.HasPrefix(line, "docker volume inspect") {
			return proctest.Failed("absent")
		}
		return proctest.OK()
	})
	http := apitest.New().Answer("GET "+pipelineTestTargetTargets, 200, pipelineTestTargetListing()).
		Answer("POST "+pipelineTestTargetTargets, 201,
			pipelineTestTargetRegistration(pipelineTestTargetRunnerID, pipelineTestTargetToken))

	pipelineTestTargetErr(t, pipelineTestTargetStart(f.tgBoot(runner, http), &recorder{}),
		"joining the target container to qits-private failed")
	lines := runner.Lines()
	if !pipelineTestTargetAnyLine(lines, func(l string) bool {
		return strings.HasPrefix(l, "docker rm ") && strings.HasSuffix(l, " "+pipelineTestTargetCreatedID)
	}) {
		t.Errorf("not removed:\n%s", strings.Join(lines, "\n"))
	}
	if pipelineTestTargetAnyLine(lines, func(l string) bool {
		return strings.HasPrefix(l, "docker start") || strings.Contains(l, pipelineTestTargetToken)
	}) {
		t.Errorf("started, or the token on a line:\n%s", strings.Join(lines, "\n"))
	}
}

// A rerun keeps what a person set (qits-4827): only a target that never registered and offers
// nothing is offered memory. Zero is a setting too, and a registered target without any is a
// person's decision, which target-mirrors names.
func TestPipelineARerunOffersReleaseMemoryOnlyWhereNobodyDecided(t *testing.T) {
	for _, c := range []struct {
		row     string
		offered bool
	}{
		{pipelineTestTargetRow(pipelineTestTargetRunnerID, "localhost", false, false, "", `"releaseMemory":null`), true},
		{pipelineTestTargetRow(pipelineTestTargetRunnerID, "localhost", false, false, "", `"releaseMemory":{"total":0}`), false},
		{pipelineTestTargetRow(pipelineTestTargetRunnerID, "localhost", false, false, "", `"releaseMemory":{"total":13000}`), false},
		{pipelineTestTargetRow(pipelineTestTargetRunnerID, "localhost", true, true, "2026-10-23T10:00:00Z", `"releaseMemory":null`), false},
	} {
		f := pipelineTestTargetNew(t)
		f.recordTarget()
		http := apitest.New().Answer("GET "+pipelineTestTargetTargets, 200, pipelineTestTargetListing(c.row))

		pipelineTestTargetNoErr(t, newPipelinePhases(f.tgBoot(pipelineTestTargetDocker(nil, true, true), http)).
			localhostTarget().Action(context.Background(), &recorder{}))

		if got := slices.Contains(http.Calls, pipelineTestTargetOffer); got != c.offered {
			t.Errorf("%s: offered %v", c.row, got)
		}
	}
}

// qits-system's refusal stops the boot here, not at the train's first release.
func TestPipelineARefusedReleaseMemoryStopsTheBoot(t *testing.T) {
	f := pipelineTestTargetNew(t)
	http := apitest.New().Answer("GET "+pipelineTestTargetTargets, 200, pipelineTestTargetListing()).
		Answer("POST "+pipelineTestTargetTargets, 201,
			pipelineTestTargetRegistration(pipelineTestTargetRunnerID, pipelineTestTargetToken))
	runner := pipelineTestTargetDocker(nil, true, true)
	b := f.tgBoot(runner, http)
	http.Answer(pipelineTestTargetOffer, 403, `{"message":"insufficient roles"}`)

	pipelineTestTargetErr(t, pipelineTestTargetStart(b, &recorder{}),
		"offering 10240 MB of release memory on target platform-host", "insufficient roles")
	if pipelineTestTargetRunOf(runner) != nil {
		t.Error("created a runner")
	}
}

// A machine too small for the train is refused before anything is declared on it.
func TestPipelineAMachineTooSmallForTheTrainDeclaresNoTarget(t *testing.T) {
	f := pipelineTestTargetNew(t)
	http := apitest.New().Answer("GET "+pipelineTestTargetTargets, 200, pipelineTestTargetListing())
	b := f.tgBoot(pipelineTestTargetDocker(nil, true, true), http)
	b.hostMemory = func() int64 { return 8 << 30 }

	pipelineTestTargetErr(t, pipelineTestTargetStart(b, &recorder{}),
		"this machine is too small for a bootstrap: host 8.0 GiB")
	pipelineTestTargetEqual(t, "calls", pipelineTestTargetCalls(http), []string{"GET " + pipelineTestTargetTargets})
}
