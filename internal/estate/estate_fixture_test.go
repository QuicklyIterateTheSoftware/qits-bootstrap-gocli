package estate

import (
	"bytes"
	"os"
	"path/filepath"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"sort"
	"strings"
	"sync"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/graph"
)

// estateDir is the estate as testdata/estate records it — the wrapper's repositories'
// declarations, copied by that directory's refresh.sh (a byte-for-byte copy of the Java CLI's
// src/test/resources/estate). Every test that needs to know what the platform is made of reads it
// here, derived the way the boot derives it, rather than from a list of its own.
const estateDir = "testdata/estate"

var fixtureOnce struct {
	sync.Once
	source *CheckoutProjectSource
	graph  *graph.ProjectGraph
	order  BootOrder
	err    error
}

// fixtureEstate is derived once per test binary: the fixture does not change under a run.
func fixtureEstate(t *testing.T) (*CheckoutProjectSource, *graph.ProjectGraph, BootOrder) {
	t.Helper()
	fixtureOnce.Do(func() {
		fixtureOnce.source, fixtureOnce.err = ReadCheckouts(Fixture(estateDir))
		if fixtureOnce.err != nil {
			return
		}
		fixtureOnce.graph, fixtureOnce.err = graph.Of(fixtureOnce.source, ResourceProviders)
		if fixtureOnce.err != nil {
			return
		}
		fixtureOnce.order, fixtureOnce.err = DeriveBootOrder(fixtureOnce.graph, fixtureOnce.source)
	})
	if fixtureOnce.err != nil {
		t.Fatal(fixtureOnce.err)
	}
	return fixtureOnce.source, fixtureOnce.graph, fixtureOnce.order
}

// TestOrderGoldenOnTheEstateFixture holds the Go order to the Java OrderCommand's own output on
// the same fixture: testdata/order-fixture.golden is the Java report, produced by running
// OrderCommand.report(Checkouts.fixture(...)) of qits-bootstrap-cli at c5916e0, compiled with
// qits-bootstrap-javalib at 2704dab, less what the Go port retired since (qits-4295):
// qits-bootstrap-javalib and qits-containers-javalib are gone from the pushes, and so are both
// from the repository count (36 to 34). qits-mirror-node-godaemon joined with qits-5049 (35), and
// qits-onboarding-goservice left with qits-5482 (34). nodes-control-goservice joined with qits-5767 (35). The Java CLI is archived, so the golden is this program's
// now: refresh it from `qits-bootstrap order` whenever testdata/estate is refreshed.
func TestOrderGoldenOnTheEstateFixture(t *testing.T) {
	want, err := os.ReadFile("testdata/order-fixture.golden")
	if err != nil {
		t.Fatal(err)
	}
	report, err := OrderReport(Fixture(estateDir))
	if err != nil {
		t.Fatal(err)
	}
	if !report.Derived {
		t.Fatal("no order derived")
	}
	if report.Text != string(want) {
		t.Fatalf("the Go order differs from the Java one\n--- java\n%s\n--- go\n%s", want, report.Text)
	}
}

func TestBootOrderEstateTheGraphResolvesAndHasNoCycle(t *testing.T) {
	_, g, _ := fixtureEstate(t)
	if len(g.Unresolved()) != 0 {
		t.Errorf("every resource resolves to a provider: %+v", g.Unresolved())
	}
	if len(g.Ambiguous()) != 0 {
		t.Errorf("no coordinate or application is claimed twice: %+v", g.Ambiguous())
	}
	for _, component := range g.Components(graph.AllKinds...) {
		if len(component) != 1 {
			t.Errorf("a dependency cycle: %v", component)
		}
	}
}

// A deploy is a repository with a deployments.yml, less the database the seed holds.
func TestBootOrderEstateTheDeploysAreTheRepositoriesThatDeclareADeployment(t *testing.T) {
	_, _, order := fixtureEstate(t)
	assertSameMembers(t, "deploys", order.Deploys, []string{
		"nodes-control", "observability-goservice", "idp", "stt-goservice", "projects-goservice", "workspaces-goservice", "events-goservice",
		"artifacts-goservice", "githost-goservice", "orchestrator-goservice", "maintenance-goservice",
		"system", "deployments-goservice", "certificates-goservice", "network-access-goservice",
		// The direct-access chain's three, under their model names (qits-3256, qits-3259,
		// qits-3262).
		"dns", "gateway", "public",
		// Under their model names too (qits-3320, qits-3709, qits-4662).
		"egress-goservice", "toggles-goservice",
		// The MCP service, by the repository that releases it (qits-3494): no longer read-only,
		// so the train deploys it.
		"platform-access-monorepo",
		// As release, the application qits-release, not as release-service (qits-3493).
		"release",
	})
	// The retired container orchestrator left the estate (qits-3745, qits-4265, qits-4291):
	// nothing deploys or pushes it. The Go toggles service replaced the Java one (qits-4662).
	// qits-docs is retired (qits-4628): the registry serves the docs bundles. The retired edge
	// left the estate (qits-3261): nothing deploys or pushes it.
	assertNone(t, "deploys", order.Deploys, "containers", "containers-service", "toggles", "toggles-service",
		"docs", "docs-service", "edge", "onboarding", "onboarding-goservice")
	assertNone(t, "pushes", order.Pushes, "containers", "containers-service", "docs", "docs-service", "edge",
		"onboarding", "onboarding-goservice")
	// postgresql is the seed's: its provider declares a deployment and is no deploy.
	assertNone(t, "deploys", order.Deploys, "oci-postgresql")
}

// A replay produces a maven, npm, docker or go coordinate, deploys nothing, and some OTHER
// repository pins one of its coordinates at a release version — pinned at a calver by another
// repository; a pin is only as good as the registry behind it — being seed-built is no exemption,
// integrations-quarkus is a seed library and a replay both.
func TestBootOrderEstateTheReplaysAreThePushesAnotherRepositoryPinsAtARelease(t *testing.T) {
	_, _, order := fixtureEstate(t)
	assertSameMembers(t, "replays", order.Replays, []string{
		"integrations-angular",
		"integrations-quarkus", "oci-workspace",
		"workspace-godaemon", "oci",
		// The Go githost's go.mod pins both at a release (qits-3155).
		"integrations-golib", "eventstream-golib",
		// The Go workspaces service's go.mod pins it at a release (qits-3354).
		"system-golib",
	})
	// qits/workspace-editor and qits-workspace-editor-image are pinned by nobody (NOT_BUILT: no
	// consumer since qits-1152), so the editor is pushed only.
	assertNone(t, "replays", order.Replays, "oci-workspace-editor")
	// system-runner-godaemon: pinned by the retired Java services alone (qits-4784, qits-4785);
	// the Go qits-system pins its runner in a file the reader passes by, and the seed pushes that
	// image to the store itself.
	// So does it pin its node mirror (qits-5049).
	assertAll(t, "pushes", order.Pushes, "oci-workspace-editor", "system-runner-godaemon", "mirror-node-godaemon")
	// Retired (qits-4858, qits-4978, qits-4295): skipped while the wrapper declares them.
	assertNone(t, "pushes", order.Pushes, "system-runner-daemon", "runner", "runner-javalib",
		"eventstream", "eventstream-javalib", "userflows", "userflows-javalib",
		"containers-driver", "bootstrap-javalib", "bootstrap-cli")
}

// A push is every repository the boot hosts that it does not deploy.
func TestBootOrderEstateThePushesAreEveryHostedRepositoryThatIsNoDeploy(t *testing.T) {
	_, _, order := fixtureEstate(t)
	assertNone(t, "pushes", order.Pushes, order.Deploys...)
	// Replays are a subset of pushes.
	assertAll(t, "pushes", order.Pushes, order.Replays...)
	assertAll(t, "pushes", order.Pushes, "oci", "oci-postgresql", "spa-idp")
	// Retired with their submodules: workspaces-runner-daemon (qits-1535) and spa-workspaces
	// (qits-1245) are no part of the wrapper.
	assertNone(t, "pushes", order.Pushes, "workspaces-runner-daemon", "spa-workspaces")
	// The read-only repositories are read, never hosted.
	assertNone(t, "pushes", order.Pushes, model.ReadOnlyRepos...)
	if len(order.Unnamed) != 0 {
		t.Errorf("repositories NameOf cannot name: %v", order.Unnamed)
	}
}

// deployPairs is every ordering pair the hand-kept deploy list's tests asserted, decomposed into
// pairs, each now a CutoverRules pair or a RUNTIME edge (the idp's idp:client). A subsequence
// assertion made every pair of its members; those it gave no reason for are under
// droppedDeployPairs with the reason they are dropped.
var deployPairs = [][2]string{
	// theDeployerIsLast / every subsequence ending in "deployments-goservice"
	{"orchestrator-goservice", "deployments-goservice"},
	{"maintenance-goservice", "deployments-goservice"}, {"system", "deployments-goservice"},
	// idp second: every later application's tokens are minted by it (the RUNTIME edges)
	{"idp", "stt-goservice"}, {"idp", "projects-goservice"}, {"idp", "workspaces-goservice"},
	{"idp", "events-goservice"}, {"idp", "artifacts-goservice"},
	{"idp", "githost-goservice"},
	{"idp", "orchestrator-goservice"}, {"idp", "maintenance-goservice"},
	{"idp", "system"}, {"idp", "deployments-goservice"},
	{"idp", "certificates-goservice"},
	{"artifacts-goservice", "githost-goservice"},
	// artifacts, orchestrator
	{"artifacts-goservice", "orchestrator-goservice"},
	// projects, artifacts, githost, maintenance — each before maintenance
	{"projects-goservice", "maintenance-goservice"},
	{"artifacts-goservice", "maintenance-goservice"}, {"githost-goservice", "maintenance-goservice"},
	// orchestrator, maintenance, system
	{"orchestrator-goservice", "maintenance-goservice"},
	{"orchestrator-goservice", "system"}, {"maintenance-goservice", "system"},
}

// droppedDeployPairs is pairs the old tests asserted that the derived order does not keep, each
// with why.
var droppedDeployPairs = map[string]string{
	"observability before *": "dropped: observability first quiets OTLP warnings — a" +
		" preference, not a cutover hazard",
	"projects before mirror, artifacts, githost, ci": "dropped: incidental to the maintenance" +
		" subsequence, whose reason is each before maintenance; qits-githost resolves names from" +
		" its own index and calls no qits-projects, so no cutover reason puts projects first",
	"mirror, artifacts, githost side by side; containers next to ci; idp second": "dropped:" +
		" adjacency claims; a topological order guarantees before, never next to",
}

var replayPairs = [][2]string{
	{"integrations-angular", "integrations-quarkus"},
	{"oci-workspace", "workspace-godaemon"},
}

// droppedReplayPairs: spa-ui-components before integrations-angular, integrations-quarkus,
// eventstream — the old list had it the wrong way round: ui-components' package.json pins
// @qits/angular 2026.1103.125108 (devDependencies of the harness its release build installs), so
// angular is replayed FIRST; the other two pairs were incidental to the subsequence.
// workspace-godaemon before oci-workspace-editor — dropped with the editor's replay (nothing pins
// qits/workspace-editor); in the pushes the ARTIFACT edge on qits/workspace keeps it.

func TestBootOrderEstateEveryAssertedPairHoldsExceptTheNamedDrops(t *testing.T) {
	_, _, order := fixtureEstate(t)
	holds := func(list []string, pairs [][2]string, what string) {
		for _, pair := range pairs {
			before, after := indexOf(list, pair[0]), indexOf(list, pair[1])
			if before < 0 || after < 0 {
				t.Errorf("%s %v lacks a member of %v", what, list, pair)
				continue
			}
			if before > after {
				t.Errorf("%s %v: %s before %s is broken; dropped on purpose: %v", what, list, pair[0], pair[1],
					droppedDeployPairs)
			}
		}
	}
	holds(order.Deploys, deployPairs, "deploys")
	if last := order.Deploys[len(order.Deploys)-1]; last != "deployments-goservice" {
		t.Errorf("the deployer is last, not %s", last)
	}
	holds(order.Replays, replayPairs, "replays")
	if indexOf(order.Pushes, "workspace-godaemon") > indexOf(order.Pushes, "oci-workspace-editor") {
		t.Errorf("pushes %v: workspace-godaemon before oci-workspace-editor", order.Pushes)
	}
}

// A dropped pair the derivation keeps after all is no longer a difference: move it back.
func TestBootOrderEstateTheDroppedDeployPairsAreReallyNotKept(t *testing.T) {
	_, _, order := fixtureEstate(t)
	if order.Deploys[0] == "observability-goservice" {
		t.Error(droppedDeployPairs["observability before *"])
	}
	if indexOf(order.Deploys, "githost-goservice") >= indexOf(order.Deploys, "projects-goservice") {
		t.Error(droppedDeployPairs["projects before mirror, artifacts, githost, ci"])
	}
}

// A Go module pin meets its producer (qits-3155): the githost's release build downloads both
// golibs from the store, so a bootstrap replays them before the githost deploys. The Go
// workspaces service (qits-3354) deploys, and the Java one is no part of the estate: its release
// build downloads qits-system-golib beside the other two, so a bootstrap replays that one too.
func TestBootOrderEstateTheGoLibrariesReplayBeforeTheGoServices(t *testing.T) {
	_, _, order := fixtureEstate(t)
	assertAll(t, "replays", order.Replays, "integrations-golib", "eventstream-golib", "system-golib")
	assertAll(t, "deploys", order.Deploys, model.Githost, model.Workspaces)
	assertNone(t, "deploys", order.Deploys, "integrations-golib", "eventstream-golib", "workspaces",
		"workspaces-service")
	assertNone(t, "pushes", order.Pushes, "workspaces", "workspaces-service")
}

// The cutover rules say only what no declaration says, and only about deploys that exist — over
// the estate fixture.
func TestCutoverRulesOverTheEstate(t *testing.T) {
	_, g, order := fixtureEstate(t)
	deploys := order.Deploys
	runtime := map[string][]string{}
	for _, edge := range g.Edges() {
		if edge.Kind == graph.Runtime {
			runtime[Name(edge.Upstream)] = append(runtime[Name(edge.Upstream)], Name(edge.Downstream))
		}
	}
	reaches := func(from, to string) bool {
		stack := append([]string(nil), runtime[from]...)
		seen := map[string]bool{}
		for len(stack) > 0 {
			node := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if node == to {
				return true
			}
			if !seen[node] {
				seen[node] = true
				stack = append(stack, runtime[node]...)
			}
		}
		return false
	}

	t.Run("every rule names deploys that exist", func(t *testing.T) {
		for _, rule := range Rules {
			if rule.Before != EveryOther && indexOf(deploys, rule.Before) < 0 {
				t.Errorf("before of %+v", rule)
			}
			if indexOf(deploys, rule.After) < 0 {
				t.Errorf("after of %+v", rule)
			}
			if strings.TrimSpace(rule.Reason) == "" {
				t.Errorf("reason of %+v", rule)
			}
		}
	})
	// A rule a RUNTIME path already implies is redundant, and a redundant rule is deleted.
	t.Run("no rule is implied by a runtime edge", func(t *testing.T) {
		for _, rule := range ExpandRules(Rules, deploys) {
			wildcard := false
			for _, r := range Rules {
				if r.Before == EveryOther && r.After == rule.After {
					wildcard = true
				}
			}
			if wildcard {
				// An expanded wildcard pair is not a rule of its own; the wildcard is redundant
				// only if every one of its pairs is, which the next case checks.
				continue
			}
			if reaches(rule.Before, rule.After) {
				t.Errorf("%+v is already implied by a RUNTIME edge; delete it", rule)
			}
		}
	})
	t.Run("no wildcard is wholly implied by runtime edges", func(t *testing.T) {
		for _, wildcard := range Rules {
			if wildcard.Before != EveryOther {
				continue
			}
			all := true
			for _, pair := range ExpandRules([]Rule{wildcard}, deploys) {
				all = all && reaches(pair.Before, pair.After)
			}
			if all {
				t.Errorf("%+v is already implied by RUNTIME edges; delete it", wildcard)
			}
		}
	})
	t.Run("the wildcards expand so the deployer is last and no edge rule is left", func(t *testing.T) {
		pairs := ExpandRules(Rules, deploys)
		anyAfterDeployer := false
		for _, rule := range pairs {
			if rule.Before == model.Deployments {
				t.Errorf("%+v puts the deployer before something", rule)
			}
			if rule.After == model.Deployments {
				anyAfterDeployer = true
			}
			if rule.Before == rule.After {
				t.Errorf("%+v is a self rule", rule)
			}
		}
		if !anyAfterDeployer {
			t.Error("no rule puts anything before the deployer")
		}
		// The edge is retired (qits-3273): no rule names it.
		for _, rule := range Rules {
			if rule.Before == "edge" || rule.After == "edge" {
				t.Errorf("%+v names the retired edge", rule)
			}
		}
	})
}

// TestOrderRunsOnAWrapperDirectory drives RunOrder itself over a wrapper laid out on disk from
// two of the fixture's repositories: they carry no .gitmodules of their own, so no git is run.
func TestOrderRunsOnAWrapperDirectory(t *testing.T) {
	wrapper := t.TempDir()
	gitmodules := `[submodule "qits-toggles-goservice"]
	path = components/qits-toggles/qits-toggles-goservice
	url = ../qits-toggles-goservice.git
[submodule "qits-integrations-golib"]
	path = components/qits-integrations/qits-integrations-golib
	url = ../qits-integrations-golib.git
`
	write := func(path, content string) {
		full := filepath.Join(wrapper, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".gitmodules", gitmodules)
	for _, repo := range []string{"qits-toggles-goservice", "qits-integrations-golib"} {
		component := strings.TrimSuffix(strings.TrimSuffix(repo, "-goservice"), "-golib")
		files := filepath.Join(estateDir, repo, "files")
		err := filepath.Walk(files, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return err
			}
			relative, _ := filepath.Rel(files, path)
			content, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			write("components/"+component+"/"+repo+"/"+strings.TrimSuffix(filepath.ToSlash(relative), FixtureSuffix), string(content))
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	var stdout, stderr bytes.Buffer
	if code := RunOrder([]string{"--wrapper=" + wrapper}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	// The same text the Java OrderCommand printed for this wrapper (checked by hand on
	// 2026-12-24). The trailing space after "unresolved:" is Java's.
	want := "repositories: 2\n" +
		"cycles: none\n" +
		"unresolved: \n" +
		"  qits-toggles-goservice postgresql:db: no repository deploys 'qits-oci-postgresql-private', the provider of 'postgresql'\n" +
		"  qits-toggles-goservice idp:client: no repository deploys 'qits-idp-goservice', the provider of 'idp'\n" +
		"ambiguous: none\n" +
		"unnamed (no model name): none\n" +
		"\n" +
		"pushes:  [integrations-golib]\n" +
		"replays: [integrations-golib]\n" +
		"deploys: [toggles-goservice]\n"
	if stdout.String() != want {
		t.Fatalf("got\n%s\nwant\n%s", stdout.String(), want)
	}
}

func TestOrderArguments(t *testing.T) {
	cases := []struct {
		name   string
		args   []string
		code   int
		stdout string
		stderr string
	}{
		{"help", []string{"--help"}, 0, orderUsage, ""},
		{"no wrapper", nil, 2, "", "Missing required option: '--wrapper=<wrapper>'\n" + orderUsage},
		{"an unknown option", []string{"--nope"}, 2, "", "Unknown option: '--nope'\n" + orderUsage},
		{"a wrapper with no .gitmodules", []string{"--wrapper", t.TempDir()}, 1, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := RunOrder(c.args, &stdout, &stderr)
			if code != c.code || stdout.String() != c.stdout {
				t.Fatalf("exit %d, stdout %q", code, stdout.String())
			}
			if c.stderr != "" && stderr.String() != c.stderr {
				t.Fatalf("stderr %q", stderr.String())
			}
			if c.code == 1 && !strings.Contains(stderr.String(), "cannot read") {
				t.Fatalf("stderr %q", stderr.String())
			}
		})
	}
}

func indexOf(list []string, value string) int {
	for i, item := range list {
		if item == value {
			return i
		}
	}
	return -1
}

func assertSameMembers(t *testing.T, what string, got, want []string) {
	t.Helper()
	a, b := append([]string(nil), got...), append([]string(nil), want...)
	sort.Strings(a)
	sort.Strings(b)
	if strings.Join(a, ",") != strings.Join(b, ",") {
		t.Errorf("%s: got %v, want the members %v", what, got, want)
	}
}

func assertAll(t *testing.T, what string, list []string, members ...string) {
	t.Helper()
	for _, member := range members {
		if indexOf(list, member) < 0 {
			t.Errorf("%s %v lacks %s", what, list, member)
		}
	}
}

func assertNone(t *testing.T, what string, list []string, members ...string) {
	t.Helper()
	for _, member := range members {
		if indexOf(list, member) >= 0 {
			t.Errorf("%s %v holds %s", what, list, member)
		}
	}
}
