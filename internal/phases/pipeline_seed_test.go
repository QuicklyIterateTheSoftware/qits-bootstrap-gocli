package phases

import (
	"context"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// Slice 1 of PipelinePhasesTest: the seed plan, the first account and the domain in the closing
// report, the two coordinates, and the cold-start image publishes.

const pipelineTestSeedEnv = "prod"

func pipelineTestSeedAlias(app string) string { return model.WireAlias(app, pipelineTestSeedEnv) }

func pipelineTestSeedContainsAll(t *testing.T, label, text string, wanted ...string) {
	t.Helper()
	for _, want := range wanted {
		if !strings.Contains(text, want) {
			t.Errorf("%s: missing %q in\n%s", label, want, text)
		}
	}
}

func pipelineTestSeedContainsNone(t *testing.T, label, text string, unwanted ...string) {
	t.Helper()
	for _, bad := range unwanted {
		if strings.Contains(text, bad) {
			t.Errorf("%s: unexpectedly contains %q", label, bad)
		}
	}
}

func pipelineTestSeedEqual(t *testing.T, label string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got  %q\n want %q", label, got, want)
	}
}

// --- what a rerun deploys ----------------------------------------------------------------------

// A cold machine: nothing is running, so the whole seed is this run's to deploy.
func TestPipelineWithNothingDeployedTheWholeSeedIsDeployed(t *testing.T) {
	plan := pipelineSeedPlan(nil, nil, pipelineTestSeedEnv)
	want := []string{}
	for _, name := range model.SeedStack {
		want = append(want, pipelineTestSeedAlias(name))
	}
	pipelineTestSeedEqual(t, "deploy", plan.Deploy, want)
	// The private postgres included (qits-3210): the first private seed deploy provisions on
	// it, and the deployer finds it through this stack service.
	if !slices.Contains(plan.Deploy, pipelineTestSeedEnv+"-qits-oci-postgresql-private") {
		t.Errorf("no private postgres in %q", plan.Deploy)
	}
	if len(plan.Managed) != 0 || len(plan.Stale) != 0 {
		t.Errorf("managed %q, stale %q", plan.Managed, plan.Stale)
	}
}

// The seed plan's cases with one shape: what runs and what is a service, and what the plan makes
// of it.
func TestPipelineSeedPlan(t *testing.T) {
	env := pipelineTestSeedEnv
	cases := []struct {
		name              string
		running, services []string
		managed, stale    []string // exact, or nil for "not asserted"
		managedContains   string
		deployLacks       []string
		deployHas         string
	}{
		{
			// THE PRIVATE POSTGRES FOLLOWS EVERY SEED SERVICE'S RULE (qits-3210): once the
			// deployer runs it as a service under its alias, the stack leaves it alone and its seed
			// twin goes. No public server is in the plan at all (qits-4323).
			name: "aDeployedPrivatePostgresIsLeftToTheDeployerAndItsSeedTwinRemoved",
			services: []string{env + "-qits-oci-postgresql-private",
				"qits_" + env + "-qits-oci-postgresql-private", "qits_" + env + "-qits-oci-postgresql"},
			managed:     []string{env + "-qits-oci-postgresql-private"},
			stale:       []string{"qits_" + env + "-qits-oci-postgresql-private"},
			deployLacks: []string{pipelineTestSeedAlias("oci-postgresql"), env + "-qits-oci-postgresql-private"},
		},
		{
			// A deployed private postgres container is the deployer's, and the stack leaves it alone.
			name:        "aDeployedPrivatePostgresContainerIsLeftToTheDeployer",
			running:     []string{"qits-pd-" + env + "-qits-oci-postgresql-private-a1b2c3d4"},
			managed:     []string{env + "-qits-oci-postgresql-private"},
			deployLacks: []string{pipelineTestSeedAlias("oci-postgresql")},
		},
		{
			// The rule the stack file has no depends_on for: never a seed service beside a
			// deployment.
			name:        "anApplicationWithADeployedContainerIsLeftAlone",
			running:     []string{"qits-pd-prod-qits-system-go-a1b2c3d4"},
			managed:     []string{pipelineTestSeedAlias("system")},
			deployLacks: []string{pipelineTestSeedAlias("system")},
			deployHas:   pipelineTestSeedAlias(model.Events),
		},
		{
			// And the seed SERVICE of that application goes, which is the half swarm added: a
			// compose sibling stayed down once the deployer removed its container, while a
			// service's task is restarted within seconds.
			name:     "thePredecessorServiceOfADeployedApplicationIsRemoved",
			running:  []string{"qits-pd-prod-qits-system-go-a1b2c3d4"},
			services: []string{"qits_prod-qits-system-go", "qits_qits-events"},
			stale:    []string{"qits_prod-qits-system-go"},
		},
		{
			// THE DEPLOYER IS A PLATFORM SERVICE SINCE 2026-08-17, AND EVERY NAME THIS RULE
			// MATCHES ON MOVED WITH IT. Its seed service is the bare qits-deployments and its
			// deployed container carries no tier segment — so a copy of either spelling left
			// behind would have this run start a seed deployer beside the one that already
			// manages the application.
			name:            "theDeployerIsRecognisedUnderItsDeployedName",
			running:         []string{"qits-pd-" + env + "-qits-deployments-goservice-a1b2c3d4"},
			services:        []string{"qits_" + env + "-qits-deployments-goservice"},
			managedContains: env + "-qits-deployments-goservice",
			deployLacks:     []string{env + "-qits-deployments-goservice"},
			stale:           []string{"qits_" + env + "-qits-deployments-goservice"},
		},
		{
			// Every container carries the tier segment, and the prefix has to match that.
			//
			// One did not, once: a platform service DROPPED the segment rather than filling it,
			// so qits-pd-qits-idp- was the prefix and the sweep had to know which kind it was
			// looking at. The plane is gone and so is the second prefix shape.
			name:     "aDeployedContainerIsRecognisedByItsTierQualifiedPrefix",
			running:  []string{"qits-pd-" + env + "-qits-idp-f325ef80"},
			services: []string{env + "-qits-idp-goservice"},
			managed:  []string{env + "-qits-idp-goservice"},
			// The bare-alias service is the DEPLOYER'S OWN — the swarm driver deploys under the
			// wire alias — so it is never swept. Only the qits_-qualified twin is a seed leftover.
			stale:       []string{},
			deployLacks: []string{"qits-idp-goservice"},
		},
		{
			// The swarm driver's shape: the deployed application is a SERVICE under the bare wire
			// alias, and its task containers carry swarm's own names — no qits-pd- container
			// anywhere. The container test alone would call this application undeployed and stack
			// a seed twin over it, which then holds the alias and the host ports against the next
			// deployment.
			name:            "aSwarmDeployedApplicationIsManagedByItsServiceName",
			running:         []string{"prod-qits-system-go.1.x8x1yz"},
			services:        []string{"prod-qits-system-go", "qits_prod-qits-system-go"},
			managedContains: pipelineTestSeedAlias("system"),
			deployLacks:     []string{pipelineTestSeedAlias("system")},
			// And the seed twin left beside it from an interrupted boot is still reaped.
			stale: []string{"qits_prod-qits-system-go"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			plan := pipelineSeedPlan(c.running, c.services, env)
			if c.managed != nil {
				pipelineTestSeedEqual(t, "managed", plan.Managed, c.managed)
			}
			if c.stale != nil {
				pipelineTestSeedEqual(t, "stale", plan.Stale, c.stale)
			}
			if c.managedContains != "" && !slices.Contains(plan.Managed, c.managedContains) {
				t.Errorf("managed %q lacks %q", plan.Managed, c.managedContains)
			}
			for _, lack := range c.deployLacks {
				if slices.Contains(plan.Deploy, lack) {
					t.Errorf("deploy %q holds %q", plan.Deploy, lack)
				}
			}
			if c.deployHas != "" && !slices.Contains(plan.Deploy, c.deployHas) {
				t.Errorf("deploy %q lacks %q", plan.Deploy, c.deployHas)
			}
		})
	}
}

// Everything deployed: there is nothing left for this phase to start.
func TestPipelineAFullyDeployedPlatformDeploysNothing(t *testing.T) {
	running := []string{}
	for _, app := range model.SeedStack {
		running = append(running, model.PdNamePrefix(app, pipelineTestSeedEnv)+"abcd1234")
	}
	if deploy := pipelineSeedPlan(running, nil, pipelineTestSeedEnv).Deploy; len(deploy) != 0 {
		t.Errorf("deploys %q", deploy)
	}
}

// --- the register token in the closing report --------------------------------------------------

const pipelineTestSeedState = "/home/me/code/qits-qits/.qits-bootstrap.env"

func pipelineTestSeedRegister(minted string, recorded bool, ends string) string {
	return strings.Join(pipelineRegisterLines(
		"https://idp.qits.qits-dev.eu/idp/register", "https://qits.qits-dev.eu",
		"https://public.qits.qits-dev.eu/onboarding", "203.0.113.7", minted, recorded,
		ends, pipelineTestSeedState, pipelineDeviceTokenLines("http://prod-qits-idp-goservice:8080/idp",
			"http://prod-qits-onboarding:8080/onboarding", "prod", pipelineTestSeedState),
		pipelineMintLines("http://prod-qits-idp-goservice:8080/idp", "prod", pipelineTestSeedState)), "\n")
}

// EVERY RUN ENDS WITH THE WHOLE WAY IN (qits-4837): the login page is private, so the address and
// a token alone lead nowhere. A run that minted nothing says so and how to mint.
func TestPipelineEveryReportSaysHowTheFirstPersonReachesTheLoginPage(t *testing.T) {
	for i, report := range []string{pipelineTestSeedRegister("rt-0123456789", false, ""),
		pipelineTestSeedRegister("", true, ""), pipelineTestSeedRegister("", false, "")} {
		label := "report " + strconv.Itoa(i)
		pipelineTestSeedContainsAll(t, label, report, "ssh -N -D 1080 <user>@203.0.113.7",
			"--proxy-server=socks5://127.0.0.1:1080",
			"https://idp.qits.qits-dev.eu/idp/register",
			"http://prod-qits-idp-goservice:8080/idp/api/user-subjects",
			"http://prod-qits-onboarding:8080/onboarding/api/tokens",
			"curl -fsSL https://public.qits.qits-dev.eu/onboarding | sh",
			"http://prod-qits-idp-goservice:8080/idp/api/register-tokens")
		// The landing app's page is not deployed (qits-4841): the token comes from a command and
		// is redeemed on the public host.
		pipelineTestSeedContainsNone(t, label, report, "https://qits.qits-dev.eu/onboarding")
	}
	pipelineTestSeedContainsAll(t, "none minted", pipelineTestSeedRegister("", false, ""), "NO token")
}

func TestPipelineTheRunThatMintedTheTokenPrintsIt(t *testing.T) {
	pipelineTestSeedContainsAll(t, "minted", pipelineTestSeedRegister("rt-0123456789", false, ""),
		"rt-0123456789", "ONE-TIME", pipelineTestSeedState)
}

// A RERUN POINTS AT THE FILE INSTEAD OF REPRINTING THE CREDENTIAL. A token on every screen and in
// every run log for the life of the platform is worse than one line saying where it is — and the
// run that made it already printed it once.
func TestPipelineARerunPointsAtTheStateFileRatherThanReprintingTheToken(t *testing.T) {
	pipelineTestSeedContainsAll(t, "rerun", pipelineTestSeedRegister("", true, ""),
		"IDP_REGISTER_TOKEN in "+pipelineTestSeedState)
}

// The first person may come days after the boot, and a rerun mints no other token (qits-5478).
func TestPipelineTheReportSaysWhenTheRegisterTokenEnds(t *testing.T) {
	const ends = "2027-01-03T09:00:00Z"
	pipelineTestSeedContainsAll(t, "minted", pipelineTestSeedRegister("rt-0123456789", false, ends), "ends at "+ends)
	pipelineTestSeedContainsAll(t, "rerun", pipelineTestSeedRegister("", true, ends), "ends at "+ends, "mint another")
	pipelineTestSeedContainsNone(t, "minted by an older idp", pipelineTestSeedRegister("rt-0123456789", false, ""), "ends at")
	pipelineTestSeedContainsAll(t, "rerun, no end recorded", pipelineTestSeedRegister("", true, ""), "may have ended", "mint another")
}

// The mint asks for 7 days, and what the idp says of the end is recorded. An idp from before qits-5478
// ignores the wish and says nothing, which is no failure.
func TestPipelineTheRegisterTokenIsAskedForSevenDaysAndItsEndIsRecorded(t *testing.T) {
	for name, c := range map[string]struct{ answer, ends string }{
		"an idp that ends its tokens": {`{"id":"1","token":"rt-1","createdAt":"2026-12-27T09:00:00Z","expiresAt":"2027-01-03T09:00:00Z"}`, "2027-01-03T09:00:00Z"},
		"an older idp":                {`{"id":"1","token":"rt-1","createdAt":"2026-12-27T09:00:00Z"}`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			http := apitest.New()
			b, _ := pipelineTestEnvRunnerBoot(t, nil, http, nil)
			b.State.WrapperDir = t.TempDir()
			mint := "POST " + b.Config.IdpDialURL() + "/api/register-tokens"
			http.Answer(mint, 201, c.answer)
			file := filepath.Join(b.State.WrapperDir, platform.BootstrapStateFileName)
			// The end of a token that a person deleted from the file.
			if err := os.WriteFile(file, []byte("IDP_REGISTER_TOKEN_ENDS=2020-01-01T00:00:00Z\n"), 0o600); err != nil {
				t.Fatal(err)
			}

			if err := newPipelinePhases(b).registerToken().Action(context.Background(), &recorder{}); err != nil {
				t.Fatal(err)
			}

			if asked := http.Bodies[mint]; asked != `{"ttl":"168h"}` {
				t.Errorf("asked %q, want a ttl of 168h", asked)
			}
			state := platform.NewBootstrapState(file)
			if err := state.Read(); err != nil {
				t.Fatal(err)
			}
			if token, _ := state.RegisterToken(); token != "rt-1" || state.RegisterTokenEnds() != c.ends || b.State.RegisterTokenEnds != c.ends {
				t.Errorf("recorded %q until %q, in the run until %q; want until %q", token, state.RegisterTokenEnds(), b.State.RegisterTokenEnds, c.ends)
			}
		})
	}
}

func pipelineTestSeedShell(t *testing.T, script string) string {
	t.Helper()
	out, err := exec.Command("sh", "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("sh: %v\n%s", err, out)
	}
	return string(out)
}

func pipelineTestSeedStateFile(t *testing.T) string {
	t.Helper()
	state := platform.NewBootstrapState(filepath.Join(t.TempDir(), platform.BootstrapStateFileName))
	if err := state.WriteSecret("prod-qits-bootstrap", "0123abcd"); err != nil {
		t.Fatal(err)
	}
	return state.File()
}

// The printed command, run by a real shell: it reads the secret the state file really holds.
func TestPipelineTheMintCommandHandsCurlTheBootstrapsOwnClient(t *testing.T) {
	command := strings.Join(pipelineMintLines("http://idp/idp", "prod", pipelineTestSeedStateFile(t)), "\n")

	got := pipelineTestSeedShell(t, "docker() { cat; }\n"+command)

	if got != "user = \"prod-qits-bootstrap:0123abcd\"\n" {
		t.Errorf("got %q", got)
	}
}

// The two printed commands of step 4, run by a real shell: what docker's curl is handed.
func TestPipelineTheDeviceTokenCommandsAskAsTheBootstrapAndNameTheUser(t *testing.T) {
	// The one line between the commands is for the person, so the shell skips it.
	commands := strings.ReplaceAll(strings.Join(pipelineDeviceTokenLines("http://idp/idp",
		"http://onboarding/onboarding", "prod", pipelineTestSeedStateFile(t)), "\n"),
		"Then, with", "# Then, with")

	got := pipelineTestSeedShell(t, "docker() { cat; printf '%s\\n' \"$@\"; }\n"+commands)

	curl := "user = \"prod-qits-bootstrap:0123abcd\"\nrun\n-i\n--rm\n--network\nqits-private\n" +
		"curlimages/curl\n-sS\n-K\n-\n"
	want := curl + "http://idp/idp/api/user-subjects\n" + curl +
		"-H\nContent-Type: application/json\n-d\n" +
		`{"kind":"DEVICE","label":"first","ownerUserId":"<subject>"}` + "\n" +
		"http://onboarding/onboarding/api/tokens\n"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// --- the domain in the closing report ---------------------------------------------------------

var pipelineTestSeedZonePublic = api.Listing{RrSets: []api.RrSet{
	{Name: "node", Type: "A", Values: []string{"203.0.113.7"}},
	{Name: "@", Type: "A", Values: []string{"203.0.113.7"}},
	{Name: "registry.qits", Type: "CNAME", Values: []string{"node.qits-dev.eu."}},
}}

var pipelineTestSeedZonePrivate = api.Listing{RrSets: []api.RrSet{
	{Name: "ci.qits", Type: "A", Values: []string{"100.96.0.1"}},
}}

var pipelineTestSeedAcmeModes = []config.AcmeMode{config.AcmeStaging, config.AcmeProduction, config.AcmeOff}

func pipelineTestSeedDnsReport(publics, privates *api.Listing, lookups []pipelineLookupRecord) []string {
	return pipelineDnsLines("qits-dev.eu", "203.0.113.7", publics, privates, lookups)
}

func pipelineTestSeedDomainReport(mode config.AcmeMode, certificate string, projectSlugs, extraSans []string) string {
	public, private := pipelineTestSeedZonePublic, pipelineTestSeedZonePrivate
	return strings.Join(pipelineDomainLines("qits-dev.eu", pipelineTestSeedEnv, mode,
		"hostmaster@qits-dev.eu", certificate, projectSlugs, extraSans,
		pipelineTestSeedDnsReport(&public, &private, []pipelineLookupRecord{
			{Name: "node.qits-dev.eu", Addresses: []string{"203.0.113.7"}},
			{Name: "idp.qits.qits-dev.eu", Addresses: []string{"203.0.113.7"}},
		})), "\n")
}

// THE dns: LINES READ THE ZONE BACK, ONE LINE PER EXPOSURE (qits-2293): the RRSets the edge
// labelled public and private, counted and named, and the two lookups beside them, each held
// against the given address.
func TestPipelineTheDnsLinesCountAndNameEachExposureAndCheckTheTwoNames(t *testing.T) {
	report := pipelineTestSeedDomainReport(config.AcmeProduction, "production", nil, nil)

	pipelineTestSeedContainsAll(t, "report", report,
		"dns:       qits-dns writes node.qits-dev.eu (A 203.0.113.7), the apex and a "+
			"CNAME per host; no wildcard.",
		"public  3 RRSets labelled qits-exposure=public:",
		"@ A, node A, registry.qits CNAME",
		"private 1 RRSets labelled qits-exposure=private:",
		"ci.qits A")
	for _, pattern := range []string{`node\.qits-dev\.eu +resolves to 203\.0\.113\.7 — the given address`,
		`idp\.qits\.qits-dev\.eu +resolves to 203\.0\.113\.7 — the given address`} {
		if !regexp.MustCompile(pattern).MatchString(report) {
			t.Errorf("no %s in\n%s", pattern, report)
		}
	}
}

// NOTHING IN THE REPORT ASKS FOR A WILDCARD OR A RECORD TYPED IN BY HAND. The edge writes exact
// records only, and a wildcard beside them is the mixed zone behind the qits-2273 and qits-2280
// outages.
func TestPipelineTheReportAsksForNoWildcardAndNoRecordByHand(t *testing.T) {
	for _, mode := range pipelineTestSeedAcmeModes {
		report := pipelineTestSeedDomainReport(mode, "", nil, nil)
		pipelineTestSeedContainsNone(t, mode.Word(), report, "*.*", "provider", "RIGHT TO LEFT")
		pipelineTestSeedContainsAll(t, mode.Word(), report, "no wildcard")
	}
}

// A FAILED READ, A FAILED LOOKUP OR A FOREIGN ADDRESS IS A LINE, NOT A FAILED BOOT. The platform
// is up by the time the report prints; this is evidence for the reader.
func TestPipelineAFailedReadOrLookupOrAForeignAddressIsALine(t *testing.T) {
	report := strings.Join(pipelineTestSeedDnsReport(
		&api.Listing{Failure: "zones/qits-dev.eu/rrsets answered 401"}, nil, []pipelineLookupRecord{
			{Name: "node.qits-dev.eu", Addresses: []string{"198.51.100.9"}},
			{Name: "idp.qits.qits-dev.eu", Addresses: []string{},
				Failure: "java.net.UnknownHostException: idp.qits.qits-dev.eu"},
		}), "\n")

	pipelineTestSeedContainsAll(t, "report", report,
		"public  not read: zones/qits-dev.eu/rrsets answered 401",
		"private not read: no QITS_DNS_HETZNER_TOKEN in this run",
		"resolves to 198.51.100.9 — NOT the given address 203.0.113.7",
		"does NOT resolve here: java.net.UnknownHostException")
}

// A lookup that fails is a record with the reason, not an error. Not in the Java tests: the Go
// resolver seam.
func TestPipelineLookupAnswersTheFailure(t *testing.T) {
	got := pipelineLookup(context.Background(), "no-such-host.invalid")
	if got.Failure == "" || len(got.Addresses) != 0 || got.Name != "no-such-host.invalid" {
		t.Errorf("got %+v", got)
	}
}

// DNS-RECORDS WRITES WHAT NO ONE ELSE WRITES BEFORE QITS-DNS RUNS (qits-3273): on an empty zone,
// node A first and then the registry's CNAME to it.
func TestPipelineAnEmptyZoneGetsTheNodeRecordAndThenTheRegistryName(t *testing.T) {
	create := pipelineRecordsToCreate(api.Listing{}, "qits-dev.eu", "203.0.113.7")

	want := []api.RrSet{{Name: "node", Type: "A", Values: []string{"203.0.113.7"}},
		{Name: "registry.qits", Type: "CNAME", Values: []string{"node.qits-dev.eu."}}}
	if len(create) != 2 || create[0].Name != want[0].Name || create[0].Type != want[0].Type ||
		!slices.Equal(create[0].Values, want[0].Values) || create[1].Name != want[1].Name ||
		create[1].Type != want[1].Type || !slices.Equal(create[1].Values, want[1].Values) {
		t.Errorf("got %+v", create)
	}
}

// A RECORD THAT EXISTS IS NEVER WRITTEN OVER, whatever it holds: a node record with another
// address is someone's, and the wait names it rather than this run changing it.
func TestPipelineAListedRecordIsNotWrittenAgainEvenWithAnotherValue(t *testing.T) {
	foreign := api.Listing{RrSets: []api.RrSet{
		{Name: "node", Type: "A", Values: []string{"198.51.100.9"}},
		{Name: "registry.qits", Type: "CNAME", Values: []string{"elsewhere.example."}},
	}}

	if got := pipelineRecordsToCreate(foreign, "qits-dev.eu", "203.0.113.7"); len(got) != 0 {
		t.Errorf("foreign: %+v", got)
	}
	if got := pipelineRecordsToCreate(pipelineTestSeedZonePublic, "qits-dev.eu", "203.0.113.7"); len(got) != 0 {
		t.Errorf("public: %+v", got)
	}
	pipelineTestSeedEqual(t, "missing", pipelineRecordsMissing(foreign, "qits-dev.eu", "203.0.113.7"),
		[]string{"node A holds [198.51.100.9], not 203.0.113.7",
			"registry.qits CNAME holds [elsewhere.example.], not node.qits-dev.eu."})
}

// A long zone wraps its names rather than printing one line of hundreds of characters.
func TestPipelineALongZoneWrapsItsNames(t *testing.T) {
	many := api.Listing{}
	for i := 0; i < 40; i++ {
		many.RrSets = append(many.RrSets, api.RrSet{Name: "app" + strconv.Itoa(i) + ".qits", Type: "CNAME",
			Values: []string{"node.qits-dev.eu."}})
	}
	private := pipelineTestSeedZonePrivate
	lines := pipelineTestSeedDnsReport(&many, &private, nil)

	wrapped := 0
	for _, line := range lines {
		if strings.HasPrefix(line, "               ") {
			wrapped++
			if len(line) > 100 {
				t.Errorf("a line of %d: %q", len(line), line)
			}
		}
	}
	if wrapped <= 1 {
		t.Errorf("%d wrapped lines", wrapped)
	}
	pipelineTestSeedContainsAll(t, "lines", strings.Join(lines, "\n"), "40 RRSets", "app39.qits CNAME")
}

// NOTHING HERE CLAIMS THIS RUN WROTE A RECORD, OR THAT A DELEGATION IS WANTED. There is no
// nameserver to delegate to any more, and an instruction to point one at this host would send the
// reader to set up something that does not exist.
func TestPipelineTheRetiredNameserverIsNotMentioned(t *testing.T) {
	for _, mode := range pipelineTestSeedAcmeModes {
		pipelineTestSeedContainsNone(t, mode.Word(), pipelineTestSeedDomainReport(mode, "", nil, nil),
			"ns1", "GLUE", "registrar", "cannot know")
	}
}

// The certificate states: each mode and certificate, what the block must and must not say.
func TestPipelineTheCertificateStates(t *testing.T) {
	cases := []struct {
		name        string
		mode        config.AcmeMode
		certificate string
		has, lacks  []string
	}{
		// A staging certificate is a success that a browser still refuses, so the line says both
		// — and says the flip is a rerun rather than a redeploy, because that is the thing worth
		// knowing. Nothing to retry: the order went through.
		{"aStagingCertificateIsStatedAsIssuedAndAsNotYetTrusted", config.AcmeStaging, "staging",
			[]string{"ISSUED", "STAGING", "QITS_ACME_MODE=production", "NO redeploy by hand"},
			[]string{"NOT ISSUED"}},
		{"aProductionCertificateIsStatedAsTheLiveOne", config.AcmeProduction, "production",
			[]string{"ISSUED", "qits-dev.eu", "Browsers accept it"}, []string{"NOT ISSUED", "TEMPORARY"}},
		// A FAILED ORDER IS A REPORT LINE, NOT A FAILED BOOT. qits-certificates retries by itself
		// (qits-3273), so the line names where to look, with the mode and the contact filled in,
		// and the likeliest cause — the records, which nothing here can hurry. DNS-01: no HTTP-01
		// and no port that must reach the host.
		{"anOrderThatDidNotGoThroughPrintsTheRetryWithEverythingFilledIn", config.AcmeStaging, "",
			[]string{"NOT ISSUED", "TEMPORARY", "dns: lines", "DNS-01", "QITS_DNS_HETZNER_TOKEN",
				"docker service logs " + pipelineTestSeedEnv + "-qits-certificates",
				"hostmaster@qits-dev.eu, staging"},
			[]string{"HTTP-01", "Port 80 has to", "management-url", "qits-edge"}},
		// Issuance off is a choice, so it reads as one rather than as a failure.
		{"issuanceOffSaysSoAndDoesNotReadAsAFailure", config.AcmeOff, "",
			[]string{"ISSUANCE OFF", "QITS_ACME_MODE", "TEMPORARY"}, []string{"NOT ISSUED"}},
		// A production order that failed offers the production retry, not a staging one.
		{"theRetryCommandFollowsTheModeThatWasAskedFor", config.AcmeProduction, "",
			[]string{"hostmaster@qits-dev.eu, production"}, []string{"staging"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			report := pipelineTestSeedDomainReport(c.mode, c.certificate, nil, nil)
			pipelineTestSeedContainsAll(t, c.name, report, c.has...)
			pipelineTestSeedContainsNone(t, c.name, report, c.lacks...)
		})
	}
}

// --- the project tier, beside the records ------------------------------------------------------

// The project tier's lines: what a report with these projects and extras must and must not say.
func TestPipelineTheProjectTier(t *testing.T) {
	cases := []struct {
		name             string
		projects, extras []string
		has, lacks       []string
	}{
		// BOTH HALVES OF A PROJECT'S NAMES ARE ANSWERED WITHOUT AN OPERATOR. The edge writes a
		// project's records itself, and it derives the per-project wildcard certificate names
		// from qits-projects' events, so the certificate needs no step either. The report says
		// so, and no longer lists a host per project.
		{"theReportSaysProjectsAreCoveredByTheirEvents", []string{"qits", "acme"}, nil,
			[]string{"ProjectCreated"}, []string{"editor"}},
		// THE COVERED / NOT-COVERED COLUMN IS GONE, AND ITS INSTRUCTION WITH IT. Every project is
		// covered by construction now, so a per-project verdict would be a column that always
		// says one thing — and the old advice, "add QITS_ACME_EXTRA_SANS=<app>.<slug> and rerun",
		// would send a person to spend a SAN on a name that is derived already.
		{"noProjectIsPrintedAsMissingFromTheCertificateAnyMore", []string{"qits", "acme"}, nil,
			nil, []string{"NOT on the certificate", "on the certificate", "and rerun"}},
		// A PROJECT CREATED LATER NEEDS NOTHING DONE TO IT, AND THE REPORT SAYS WHICH ACT COVERS
		// IT: the creation event triggers the next order. It is not a rerun of this boot and not
		// a restart, which is exactly what the retired advice used to ask for.
		{"theReportSaysANewProjectIsCoveredByItsOwnCreationEvent", []string{"acme"}, nil,
			[]string{"COVERED TOO", "triggers the next order"},
			[]string{"renewal or a restart, not a deploy", "browser refuses"}},
		// The listing is a courtesy read and may not answer. The block then says so and says that
		// nothing turns on it — the certificate follows the events, not this report — and no boot
		// fails over a report.
		{"withNoProjectListTheReportSaysNothingTurnsOnIt", nil, nil,
			[]string{"No project list was read", "follows the events"}, nil},
		// THE 100-NAME CAP IS THE LIVE SET'S COST, AND THE REPORT IS WHERE AN OPERATOR MEETS IT.
		// The derived set grows with the projects — 2 + E + P + P*E + extras — so the arithmetic
		// is printed beside the count, because the arithmetic is what says which term moves. The
		// apex and *.<domain>, 2 projects, 2 project-environments, 1 extra — and "at most",
		// because a project that supports no environments pays none of the P*E term and which
		// ones do is a live read this report does not make.
		{"theSanBudgetIsPrintedWithTheArithmeticAndTheCount", []string{"qits", "acme"},
			[]string{"status.support.qits-dev.eu"},
			[]string{"2 + P + P*E + extras", "100", "E=1 and P=2 with 1 extra, so at most 7 of 100",
				"status.support.qits-dev.eu"}, nil},
		// No extras is the ordinary platform, and the knob says what it is FOR rather than nothing.
		{"theExtraSansKnobIsPrintedAsAdHocNamesOnly", []string{"qits"}, nil,
			[]string{"AD-HOC NAMES ONLY", "This run resolved: nothing"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			report := pipelineTestSeedDomainReport(config.AcmeProduction, "production", c.projects, c.extras)
			pipelineTestSeedContainsAll(t, c.name, report, c.has...)
			pipelineTestSeedContainsNone(t, c.name, report, c.lacks...)
		})
	}
}

// --- the two coordinates ----------------------------------------------------------------------

const pipelineTestSeedStorageID = "8b1f0f0e-9a0c-4c3a-9a5b-000000000001"

func pipelineTestSeedCoordinates(t *testing.T) *Boot {
	return testBoot(t, map[string]string{"QITS_ENV_NAME": "dev"}, nil, apitest.New())
}

// WHERE THIS RUN PUSHES, BEFORE AND AFTER THE ALIASES EXIST. The switch is the one thing that
// decides whether a push carries the repository's name onto its event and whether it is still
// accepted once the git host's own deployment closes the storage scheme.
//
// Both states are still reachable, but only one of them is ever pushed in: the id-addressed form is
// what git-repos PUTs the bare at, and that phase registers the pair before it returns — so every
// push of the run is on the far side of this flip.
func TestPipelineAPushIsIdAddressedUntilTheAliasesAreRegisteredAndNameAddressedAfter(t *testing.T) {
	b := pipelineTestSeedCoordinates(t)
	b.State.RepositoryIDs["qits-system-goservice"] = pipelineTestSeedStorageID

	// Before the pair is registered there is nothing to resolve a name through, so the storage
	// scheme is the only address the git host can answer.
	if got := b.GitURL("system"); got != "http://dev-qits-githost-goservice:8080/git/"+pipelineTestSeedStorageID {
		t.Errorf("before: %q", got)
	}
	b.State.ProjectSlug = "qits"
	b.State.RepositoriesRegistered = true
	if got := b.GitURL("system"); got != "http://dev-qits-githost-goservice:8080/git/qits/qits-system-goservice" {
		t.Errorf("after: %q", got)
	}
}

// A project with no registration behind it changes nothing.
func TestPipelineAProjectAloneDoesNotMoveThePushes(t *testing.T) {
	b := pipelineTestSeedCoordinates(t)
	b.State.RepositoryIDs["qits-system-goservice"] = pipelineTestSeedStorageID
	b.State.ProjectSlug = "qits"

	if got := b.GitURL("system"); got != "http://dev-qits-githost-goservice:8080/git/"+pipelineTestSeedStorageID {
		t.Errorf("got %q", got)
	}
}

// The storage id is READ, never re-derived: a rerun addresses the bare it created, whatever an
// earlier run minted for it.
func TestPipelineARecordedStorageIdWinsOverTheDefault(t *testing.T) {
	b := pipelineTestSeedCoordinates(t)
	b.State.RepositoryIDs["qits-system-goservice"] = pipelineTestSeedStorageID

	if got := b.StorageID("system"); got != pipelineTestSeedStorageID {
		t.Errorf("storage id %q", got)
	}
	if got := b.GitURL("system"); got != "http://dev-qits-githost-goservice:8080/git/"+pipelineTestSeedStorageID {
		t.Errorf("git url %q", got)
	}
}

// A REPOSITORY NOTHING HAS RECORDED IS MINTED ONCE, AND THE ANSWER IS KEPT. A storage id is a uuid
// with nothing to derive it from, so a second call that minted again would address a bare this run
// never created — and git-repos writes what this answers into .qits-bootstrap.env before it makes
// the bare, which is what carries the pairing across a resumed run.
func TestPipelineAnUnrecordedRepositoryIsMintedOnceAndRemembered(t *testing.T) {
	b := pipelineTestSeedCoordinates(t)

	minted := b.StorageID(model.Events)

	if !regexp.MustCompile(`^[0-9a-f-]{36}$`).MatchString(minted) || minted == "qits-events-goservice" {
		t.Errorf("minted %q", minted)
	}
	if again := b.StorageID(model.Events); again != minted {
		t.Errorf("again %q", again)
	}
	if b.State.RepositoryIDs["qits-events-goservice"] != minted {
		t.Errorf("recorded %q", b.State.RepositoryIDs)
	}
	// And two repositories never share one, which a name-shaped id could not have got wrong.
	if b.StorageID("system") == minted {
		t.Error("two repositories share one id")
	}
}

// The registry login names the one client the state file holds (qits-4849): the seed services'
// secrets are in qits-deployments' registry alone, and no secret is on a command line.
func TestPipelineTheRegistryLoginNamesTheOneClientTheStateFileHolds(t *testing.T) {
	lines := strings.Join(pipelineRegistryLoginLines("http://prod-qits-idp-goservice:8080/idp",
		"registry.qits.qits-dev.eu", "prod", "/srv/qits/.qits-bootstrap.env"), "\n")

	pipelineTestSeedContainsAll(t, "login", lines, "prod-qits-bootstrap", "/srv/qits/.qits-bootstrap.env",
		"sed -n 's/^IDP_SECRET_", "curlimages/curl -sS -K - \\",
		"http://prod-qits-idp-goservice:8080/idp/api/clients",
		"docker login registry.qits.qits-dev.eu -u <clientId>\n")
	pipelineTestSeedContainsNone(t, "login", lines, "artifacts", "<secret>", " -p ")
}

// --- the images a run is started from --------------------------------------------------------

const pipelineTestSeedPin = "2026.930.132340"

// Where the store's manifests are READ: its alias, for the whole run — qits-artifacts is
// exposure: private, so the latch never moves it (qits-2811). The pushes still go to
// registry.qits.<domain>, the host daemon's name, once registry-ready proves it.
const pipelineTestSeedManifests = "GET http://prod-qits-artifacts-goservice:8080/v2/"

var pipelineTestSeedStoreImages = []string{
	"qits/build-images/ci-base/manifests/latest",
	"qits/build-images/maven-base/manifests/latest",
	"qits/build-images/userflows-base/manifests/latest",
	"qits/build-images/node-base/manifests/latest",
	"qits/build-images/node-docker-base/manifests/latest",
	"qits/build-images/ci-slot/manifests/latest",
	"qits/build-images/release-tools/manifests/latest",
	"qits/qits-system-runner-go/manifests/" + pipelineTestSeedPin,
}

// pipelineTestSeedPushBoot is PipelinePhasesTest.pushBoot over runnerBoot: a boot whose system
// checkout pins the target's runner, that has passed registry-ready — the domain is set and the
// registry label is proven, so a push to registry.qits.<domain> is allowed, which is the only
// state a push phase ever runs in. The store is still READ at its alias: it is private
// (qits-2811).
func pipelineTestSeedPushBoot(t *testing.T, runner proc.Runner, http api.Requester, env map[string]string) *Boot {
	t.Helper()
	temp := t.TempDir()
	cfg := map[string]string{"QITS_SRC": filepath.Join(temp, "src"), "QITS_DOMAIN": "qits-dev.eu",
		"QITS_PUBLIC_IP": "203.0.113.7", "QITS_ACME_MODE": "production"}
	for k, v := range env {
		cfg[k] = v
	}
	b := testBoot(t, cfg, runner, http)
	b.State.SrcDir = filepath.Join(temp, "src")
	b.State.WrapperDir = temp
	ci := b.State.RepoDir("ci")
	if err := os.MkdirAll(ci, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ci, "pom.xml"), []byte("<project><properties></properties></project>"), 0o644); err != nil {
		t.Fatal(err)
	}
	pipelineTestSeedWriteRunnerPin(t, b, pipelineTestSeedPin)
	// The bootstrap's own pair, as idp-bootstrap-client records it: a publish commissions its
	// credential with it, gate on or off.
	b.State.BootstrapClientID = "prod-qits-bootstrap"
	b.State.BootstrapSecret = "boot"
	// The checkouts here hold no go.mod.
	names, err := platform.NewSourceNames("qits.qits-dev.eu")
	if err != nil {
		t.Fatal(err)
	}
	b.nameSources(names)
	b.deriveEstateFrom(pipelineFixture())
	if err := b.Addresses.Ready([]string{RegistryLabel}); err != nil {
		t.Fatal(err)
	}
	return b
}

// pipelineTestSeedWriteRunnerPin is the line qits-system pins its runner in.
func pipelineTestSeedWriteRunnerPin(t *testing.T, b *Boot, version string) {
	t.Helper()
	pins := filepath.Join(b.State.RepoDir("system"), SeedSystemPinsFile)
	if err := os.MkdirAll(filepath.Dir(pins), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pins, []byte("ARG SYSTEM_RUNNER=registry.qits.${QITS_DOMAIN}/"+
		SeedSystemRunnerImage+":"+version+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// pipelineTestSeedStore is a store that answers 200 for the listed manifests and 404 for the rest.
func pipelineTestSeedStore(held []string) *apitest.Canned {
	http := pipelineCommissioning(apitest.New())
	for _, image := range pipelineTestSeedStoreImages {
		status := 404
		if slices.Contains(held, image) {
			status = 200
		}
		http.Answer(pipelineTestSeedManifests+image, status, "")
	}
	return http
}

func pipelineTestSeedPushes(runner *proctest.Scripted) [][]string {
	pushes := [][]string{}
	for _, argv := range runner.Argv {
		if slices.Contains(argv, "push") {
			pushes = append(pushes, argv)
		}
	}
	return pushes
}

func pipelineTestSeedPushed(runner *proctest.Scripted) []string {
	pushed := []string{}
	for _, argv := range pipelineTestSeedPushes(runner) {
		pushed = append(pushed, argv[len(argv)-1])
	}
	return pushed
}

func pipelineTestSeedSkipped(t *testing.T, err error, reason string) {
	t.Helper()
	got, ok := engine.IsSkip(err)
	if !ok || !strings.Contains(got, reason) {
		t.Fatalf("want a skip with %q, got %v", reason, err)
	}
}

func pipelineTestSeedFailed(t *testing.T, err error, wanted ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("the phase passed")
	}
	if _, skipped := engine.IsSkip(err); skipped {
		t.Fatalf("skipped: %v", err)
	}
	pipelineTestSeedContainsAll(t, "error", err.Error(), wanted...)
}

// A COLD STORE: ALL EIGHT ARE PUSHED, UNDER THE REGISTRY HOST, WITH THE PUBLISHING PAIR IN A
// CONFIG OF THE PHASE'S OWN. The credential is a file the command names — never an argument — it
// is the pair docker's token dance needs, and the directory is gone when the phase ends.
func TestPipelineAColdStoreIsPushedEveryStepImageAndTheTargetsRunnerImage(t *testing.T) {
	configs := []string{}
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		if slices.Contains(argv, "push") {
			config, err := os.ReadFile(filepath.Join(argv[2], "config.json"))
			if err != nil {
				configs = append(configs, "unreadable: "+err.Error())
			} else {
				configs = append(configs, string(config))
			}
		}
		return proctest.OK()
	})
	http := pipelineTestSeedStore(nil).
		Answer("FORM http://prod-qits-idp-goservice:8080/idp/token", 200,
			`{"access_token":"read-token","expires_in":3600}`)
	b := pipelineTestSeedPushBoot(t, runner, http, nil)
	pc := &recorder{}

	if err := newPipelinePhases(b).imagesPublish().Action(context.Background(), pc); err != nil {
		t.Fatal(err)
	}

	pushes := pipelineTestSeedPushes(runner)
	if len(pushes) != 8 {
		t.Fatalf("%d pushes: %q", len(pushes), pushes)
	}
	for _, command := range pushes {
		if len(command) != 5 || command[0] != "docker" || command[1] != "--config" || command[3] != "push" {
			t.Errorf("push %q", command)
		}
	}
	pipelineTestSeedEqual(t, "pushed", pipelineTestSeedPushed(runner), []string{
		"registry.qits.qits-dev.eu/qits/build-images/ci-base:latest",
		"registry.qits.qits-dev.eu/qits/build-images/maven-base:latest",
		"registry.qits.qits-dev.eu/qits/build-images/userflows-base:latest",
		"registry.qits.qits-dev.eu/qits/build-images/node-base:latest",
		"registry.qits.qits-dev.eu/qits/build-images/node-docker-base:latest",
		"registry.qits.qits-dev.eu/qits/build-images/ci-slot:latest",
		"registry.qits.qits-dev.eu/qits/build-images/release-tools:latest",
		"registry.qits.qits-dev.eu/qits/qits-system-runner-go:" + pipelineTestSeedPin})
	// The config names the registry host and carries the pair as docker login would.
	auth := base64.StdEncoding.EncodeToString([]byte("dyn-bootstrap-publish-1:s3cr3t-pair"))
	if len(configs) != 8 {
		t.Fatalf("%d configs", len(configs))
	}
	for _, config := range configs {
		pipelineTestSeedContainsAll(t, "config", config, `"registry.qits.qits-dev.eu"`, auth)
	}
	// Neither the secret nor its base64 is on a command line or in the log.
	for _, line := range append(runner.Lines(), pc.logs...) {
		pipelineTestSeedContainsNone(t, "line", line, "s3cr3t-pair", auth)
	}
	// And a line docker echoed either back on would be masked.
	var push *proc.Cmd
	for _, cmd := range runner.Cmds {
		if slices.Contains(cmd.Argv(), "push") {
			push = cmd
			break
		}
	}
	if got := push.MaskText("denied for s3cr3t-pair / " + auth); got != "denied for *** / ***" {
		t.Errorf("masked %q", got)
	}
	// The directory is the phase's own and is gone with it.
	if _, err := os.Stat(pushes[0][2]); !os.IsNotExist(err) {
		t.Errorf("%s is still there: %v", pushes[0][2], err)
	}
}

// What the store holds is left alone — every rerun, and every live platform.
func TestPipelineAStoreThatHoldsEveryImageIsPushedNothing(t *testing.T) {
	runner := proctest.NewScripted(func([]string) proc.ProcessResult { return proctest.OK() })
	b := pipelineTestSeedPushBoot(t, runner, pipelineTestSeedStore(pipelineTestSeedStoreImages), nil)

	err := newPipelinePhases(b).imagesPublish().Action(context.Background(), &recorder{})

	pipelineTestSeedSkipped(t, err, "the registry holds all 8 images")
	for _, argv := range runner.Argv {
		if argv[0] != "git" {
			t.Errorf("ran %q", argv)
		}
	}
}

// Only the missing ones are pushed: a released :latest is never written over.
func TestPipelineOnlyTheImagesTheStoreLacksArePushed(t *testing.T) {
	runner := proctest.NewScripted(func([]string) proc.ProcessResult { return proctest.OK() })
	b := pipelineTestSeedPushBoot(t, runner, pipelineTestSeedStore(pipelineTestSeedStoreImages[:7]),
		map[string]string{"QITS_MACHINE_AUTH": "0"})

	if err := newPipelinePhases(b).imagesPublish().Action(context.Background(), &recorder{}); err != nil {
		t.Fatal(err)
	}

	pipelineTestSeedEqual(t, "pushed", pipelineTestSeedPushed(runner),
		[]string{"registry.qits.qits-dev.eu/qits/qits-system-runner-go:" + pipelineTestSeedPin})
}

// An image that is nowhere stops the boot and says which flag hid its build.
func TestPipelineAnImageThatIsNeitherStoredNorBuiltStopsTheBoot(t *testing.T) {
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		if slices.Contains(argv, "inspect") {
			return proctest.Failed("No such image")
		}
		return proctest.OK()
	})
	b := pipelineTestSeedPushBoot(t, runner, pipelineTestSeedStore(nil), map[string]string{"QITS_MACHINE_AUTH": "0"})

	err := newPipelinePhases(b).imagesPublish().Action(context.Background(), &recorder{})

	pipelineTestSeedFailed(t, err, "registry.qits.qits-dev.eu/qits/build-images/ci-base:latest",
		"rerun without QITS_SKIP_BUILD")
	if pushed := pipelineTestSeedPushed(runner); len(pushed) != 0 {
		t.Errorf("pushed %q", pushed)
	}
}

// --- the seed images, at their release tag ---------------------------------------------------

const pipelineTestSeedRelease = "2026.930.120000"

// pipelineTestSeedImagesDocker is git answering every seed-deployed checkout with one release tag,
// and docker answering everything.
func pipelineTestSeedImagesDocker(localImages bool) *proctest.Scripted {
	return proctest.NewScripted(func(argv []string) proc.ProcessResult {
		line := strings.Join(argv, " ")
		if strings.HasPrefix(line, "git -C") && strings.Contains(line, " tag --list") {
			return proctest.OK(pipelineTestSeedRelease, "not-a-release")
		}
		if strings.HasPrefix(line, "docker image inspect") {
			if localImages {
				return proctest.OK("sha256:abc")
			}
			return proctest.Failed("No such image")
		}
		return proctest.OK()
	})
}

// pipelineTestSeedSeedStore is a store that answers 404 for every seed-deployed image except the
// listed applications.
func pipelineTestSeedSeedStore(answers map[string]int) *apitest.Canned {
	http := pipelineCommissioning(apitest.New())
	for _, name := range model.SeedDeployed {
		status, ok := answers[name]
		if !ok {
			status = 404
		}
		http.Answer(pipelineTestSeedManifests+"qits/"+model.Application(name)+"/manifests/"+
			pipelineTestSeedRelease, status, "")
	}
	return http
}

// A COLD STORE: EVERY SEED-DEPLOYED APPLICATION'S SEED BUILD GOES IN UNDER THE NAME THE DEPLOYER
// PULLS — qits/<application>:<release>, tagged from qits/<name>:latest and pushed with the
// publishing credential. The version is the checkout's newest RELEASE tag, never a stand-in: the
// deployer reads the spec at that tag.
func TestPipelineAColdStoreIsPushedEverySeedDeployedImageAtItsReleaseTag(t *testing.T) {
	runner := pipelineTestSeedImagesDocker(true)
	b := pipelineTestSeedPushBoot(t, runner, pipelineTestSeedSeedStore(nil), map[string]string{"QITS_MACHINE_AUTH": "0"})

	if err := newPipelinePhases(b).seedImagesPublish().Action(context.Background(), &recorder{}); err != nil {
		t.Fatal(err)
	}

	lines := runner.Lines()
	for _, want := range []string{
		"docker tag qits/idp:latest registry.qits.qits-dev.eu/qits/qits-idp-goservice:" + pipelineTestSeedRelease,
		"docker tag qits/artifacts-goservice:latest registry.qits.qits-dev.eu/qits/qits-artifacts-goservice:" +
			pipelineTestSeedRelease} {
		if !slices.Contains(lines, want) {
			t.Errorf("no %q in %q", want, lines)
		}
	}
	// No edge image: the edge is retired (qits-3273).
	// The deployer's own image is not among them: its deployment stays last of the train.
	for _, line := range lines {
		pipelineTestSeedContainsNone(t, "line", line, "qits/edge", "qits-deployments:")
	}
	want := []string{}
	for _, app := range []string{"qits-idp-goservice", "qits-certificates-goservice", "qits-projects-goservice",
		"qits-workspaces-goservice", "qits-events-goservice", "qits-dns", "qits-githost-goservice",
		"qits-system-go", "qits-network-access-goservice", "qits-onboarding", "qits-gateway",
		"qits-maintenance-goservice", "qits-release", "qits-artifacts-goservice"} {
		want = append(want, "registry.qits.qits-dev.eu/qits/"+app+":"+pipelineTestSeedRelease)
	}
	pipelineTestSeedEqual(t, "pushed", pipelineTestSeedPushed(runner), want)
}

// WHAT THE STORE HOLDS IS NEVER WRITTEN OVER — on a live platform that tag holds what a release
// run published, and a seed build over it would be a placeholder over a release.
func TestPipelineASeedImageTheStoreHoldsIsLeftAlone(t *testing.T) {
	runner := pipelineTestSeedImagesDocker(true)
	held := map[string]int{}
	for _, name := range model.SeedDeployed {
		if name != "system" {
			held[name] = 200
		}
	}
	b := pipelineTestSeedPushBoot(t, runner, pipelineTestSeedSeedStore(held), map[string]string{"QITS_MACHINE_AUTH": "0"})

	if err := newPipelinePhases(b).seedImagesPublish().Action(context.Background(), &recorder{}); err != nil {
		t.Fatal(err)
	}
	pipelineTestSeedEqual(t, "pushed", pipelineTestSeedPushed(runner),
		[]string{"registry.qits.qits-dev.eu/qits/qits-system-go:" + pipelineTestSeedRelease})

	again := pipelineTestSeedImagesDocker(true)
	for _, name := range model.SeedDeployed {
		held[name] = 200
	}
	rerun := pipelineTestSeedPushBoot(t, again, pipelineTestSeedSeedStore(held), map[string]string{"QITS_MACHINE_AUTH": "0"})
	err := newPipelinePhases(rerun).seedImagesPublish().Action(context.Background(), &recorder{})
	pipelineTestSeedSkipped(t, err, "the registry holds all 14 seed-deployed images")
	for _, line := range again.Lines() {
		if strings.HasPrefix(line, "docker tag") || strings.Contains(line, " push ") {
			t.Errorf("ran %q", line)
		}
	}
}

// A STORE THAT DOES NOT SAY IS NOT A STORE THAT LACKS THE IMAGE. Only a 404 is "not there";
// anything else stops the phase before one push, because the tag may hold a release.
func TestPipelineAStoreThatDoesNotAnswerIsPushedNothing(t *testing.T) {
	runner := pipelineTestSeedImagesDocker(true)
	b := pipelineTestSeedPushBoot(t, runner, pipelineTestSeedSeedStore(map[string]int{model.Projects: 503}),
		map[string]string{"QITS_MACHINE_AUTH": "0"})

	err := newPipelinePhases(b).seedImagesPublish().Action(context.Background(), &recorder{})

	pipelineTestSeedFailed(t, err, "qits/qits-projects-goservice:"+pipelineTestSeedRelease, "503")
	for _, line := range runner.Lines() {
		if strings.HasPrefix(line, "docker tag") || strings.Contains(line, " push ") {
			t.Errorf("ran %q", line)
		}
	}
}

// A seed build that is on neither side stops the boot and names the flag that hid it.
func TestPipelineASeedImageThatIsNeitherStoredNorBuiltStopsTheBoot(t *testing.T) {
	runner := pipelineTestSeedImagesDocker(false)
	b := pipelineTestSeedPushBoot(t, runner, pipelineTestSeedSeedStore(nil), map[string]string{"QITS_MACHINE_AUTH": "0"})

	err := newPipelinePhases(b).seedImagesPublish().Action(context.Background(), &recorder{})

	pipelineTestSeedFailed(t, err, "qits/idp:latest", "rerun without QITS_SKIP_BUILD")
	for _, line := range runner.Lines() {
		pipelineTestSeedContainsNone(t, "line", line, " push ")
	}
}

// --- the workspace-side images (qits-889) -------------------------------------------------------

// The workspace-side images are pushed after the step and runner images, in the order given.
func TestPipelineTheWorkspaceImagesArePushedAfterTheStepAndRunnerImages(t *testing.T) {
	const pin = "2026.812.120000"
	images := pipelineStoreImagesWith(pin, []pipelineStoreImage{
		{"qits/workspace-base", "1"}, {"qits/workspace", "10"}})

	got := []string{}
	for _, image := range images {
		got = append(got, image.Repository+":"+image.Tag)
	}
	pipelineTestSeedEqual(t, "tail", got[len(got)-3:],
		[]string{"qits/qits-system-runner-go:" + pin, "qits/workspace-base:1", "qits/workspace:10"})
	// The step images, then release-tools (qits-4061), then the runner.
	if n := len(pipelineStoreImages(pin)); n != len(SeedStepImages)+2 {
		t.Errorf("%d images", n)
	}
}
