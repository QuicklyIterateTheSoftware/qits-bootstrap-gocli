package model_test

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/graph"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-integrations-golib/ids"
)

// PlatformModelTest. The two cases on PinnedVersions.PRODUCERS are in internal/platform, beside
// PinnedVersions.

// estateDir is the estate fixture internal/estate keeps (qits-3).
const estateDir = "../estate/testdata/estate"

var fixture struct {
	sync.Once
	estate *estate.Estate
	err    error
}

// fixtureEstate is what the platform is made of, as the estate fixture declares it (qits-3).
func fixtureEstate(t *testing.T) *estate.Estate {
	t.Helper()
	fixture.Do(func() { fixture.estate, fixture.err = estate.DeriveEstate(estate.Fixture(estateDir)) })
	if fixture.err != nil {
		t.Fatal(fixture.err)
	}
	return fixture.estate
}

func eq[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func sameSet(t *testing.T, what string, got, want []string) {
	t.Helper()
	g, w := slices.Clone(got), slices.Clone(want)
	sort.Strings(g)
	sort.Strings(w)
	if !slices.Equal(g, w) {
		t.Errorf("%s = %v, want (in any order) %v", what, got, want)
	}
}

func hasAll(t *testing.T, what string, list []string, values ...string) {
	t.Helper()
	for _, value := range values {
		if !slices.Contains(list, value) {
			t.Errorf("%s lacks %s: %v", what, value, list)
		}
	}
}

func hasNone(t *testing.T, what string, list []string, values ...string) {
	t.Helper()
	for _, value := range values {
		if slices.Contains(list, value) {
			t.Errorf("%s contains %s: %v", what, value, list)
		}
	}
}

func keys(set map[string]bool) []string {
	var list []string
	for key := range set {
		list = append(list, key)
	}
	return list
}

func names(reasons []model.Reason) []string {
	var list []string
	for _, reason := range reasons {
		list = append(list, reason.Name)
	}
	return list
}

func nameOf(t *testing.T, repository string) string {
	t.Helper()
	name, ok := model.NameOf(repository)
	if !ok {
		t.Fatalf("%s has no model name", repository)
	}
	return name
}

func tokens(t *testing.T, env string) map[string]string {
	e := fixtureEstate(t)
	return model.ModelTokenMap(env, e.Repos(), e.Deploys())
}

func TestEveryRepositoryKnowsWhereItLivesInTheWrapper(t *testing.T) {
	// The FALLBACK layout, for a wrapper that declares nothing — a machine that has not cloned one
	// yet. What a wrapper on disk says beats every line below it; see RunStateTest. The directory
	// is the ROLE's and the last segment is the repository's CURRENT name, so every line below
	// moved with the phase-2 renames. A wrong path here used to fall back to GitHub in silence; the
	// sources phase fails on it now.
	for name, want := range map[string]string{
		model.Deployments: "services/qits-deployments-goservice",
		"idp":             "services/qits-idp-goservice",
		// The byte plane's own, each in the directory its ROLE puts it in.
		model.Githost: "services/qits-githost-goservice",
		"system":      "services/qits-system-goservice",
		// The unified Go agent daemon (qits-4214). The default arm would clone services/ from
		// GitHub and the sources phase would fail on a directory nobody has.
		"workspace-godaemon": "daemons/qits-workspace-godaemon",
		// The renamed repositories: the DIRECTORY is the repository's name, which is no longer the
		// application name the model is keyed by.
		"oci":           "images/qits-build-images-oci",
		"oci-workspace": "images/qits-workspace-oci",
		// The editor is an image build like the rest, and its model name is the one that does NOT
		// end in -oci — the default arm would put it under services/ and clone the org's copy.
		"oci-workspace-editor": "images/qits-workspace-editor-oci",
		// An image repository, not a service: the default arm would clone services/ from GitHub.
		"oci-postgresql":    "images/qits-database-oci",
		"containers-driver": "libs/qits-containers-javalib",
		// There is ONE frontend spelling now.
		"spa-idp": "frontends/qits-idp-frontend",
		// Framework glue is a lib; the wrapper has no integrations/ directory.
		"integrations-angular": "libs/qits-integrations-angular-jslib",
	} {
		eq(t, "RepoPath("+name+")", model.RepoPath(name), want)
	}
	// A service: services/ and docker/Dockerfile, and its wire alias carries the tier.
	eq(t, "dockerfile", model.DockerfilePath("system"), "docker/Dockerfile")
	eq(t, "alias", model.WireAlias("system", "prod"), "prod-qits-system-go")
	eq(t, "prefix", model.PdNamePrefix("system", "prod"), "qits-pd-prod-qits-system-go-")
}

// The repository and the application are two names now, and this is the whole of the difference.
// A phase-2 rename moves the repository — the git-host name, the clone url, the wrapper entry, the
// checkout directory — and moves nothing the platform answers to. Getting this backwards points
// the boot's own database at a host nothing serves.
func TestARenamedRepositoryKeepsItsApplicationName(t *testing.T) {
	eq(t, "repo", model.Repo("oci-postgresql"), "qits-database-oci")
	// Its one application is the private server since the public one went (qits-4323).
	eq(t, "application", model.Application("oci-postgresql"), "qits-oci-postgresql-private")
	eq(t, "application", model.Application(model.PrivatePostgres), "qits-oci-postgresql-private")
	// The alias every consumer's JDBC url spells, and the container this program starts.
	eq(t, "alias", model.WireAlias("oci-postgresql", "dev"), "dev-qits-oci-postgresql-private")
	eq(t, "prefix", model.PdNamePrefix("oci-postgresql", "dev"), "qits-pd-dev-qits-oci-postgresql-private-")

	eq(t, "repo", model.Repo("oci"), "qits-build-images-oci")
	eq(t, "repo", model.Repo("oci-workspace"), "qits-workspace-oci")
	eq(t, "repo", model.Repo("integrations-angular"), "qits-integrations-angular-jslib")

	// A SERVICE, and the pair that matters most: the repository says the role, the application
	// says what every peer dials, and nothing the platform answers to moved.
	eq(t, "repo", model.Repo(model.Deployments), "qits-deployments-goservice")
	eq(t, "application", model.Application(model.Deployments), "qits-deployments-goservice")
	eq(t, "alias", model.WireAlias(model.Deployments, "dev"), "dev-qits-deployments-goservice")
	eq(t, "prefix", model.PdNamePrefix(model.Deployments, "dev"), "qits-pd-dev-qits-deployments-goservice-")

	// The Go idp (qits-4785): its deployments.yml declares its application, which is the
	// repository's name.
	eq(t, "repo", model.Repo("idp"), "qits-idp-goservice")
	eq(t, "application", model.Application("idp"), "qits-idp-goservice")
	eq(t, "alias", model.WireAlias("idp", "dev"), "dev-qits-idp-goservice")

	// The deployer and the bus say no plane at all on the application side and never will — The
	// application name is the authority, and the repository name now agrees with it.
	eq(t, "repo", model.Repo(model.Events), "qits-events-goservice")
	eq(t, "application", model.Application(model.Events), "qits-events-goservice")
	eq(t, "alias", model.WireAlias(model.Events, "dev"), "dev-qits-events-goservice")
}

// THE ADDRESS AND THE IDENTITY CAME BACK TOGETHER, and this is where that is stated.
//
// They parted company for one epic. dialAlias was what a peer dialled and carried the environment
// for every application; wireAlias was the seed stack's service key and the idp client id, and it
// stayed bare on the platform plane — because qits-deployments gave a platform service the
// <env>-<app> alias BESIDE its bare name, so a reader could be moved while both spellings
// resolved. Qualifying the client id in that same window would not have renamed a client: it would
// have minted a second one beside the live registry row and left every deployed peer holding a
// credential for the first, which fails as a 401 with nothing in it that names the cause.
//
// The plane is deleted, so the bare spelling resolves nowhere and there is one rule again.
// dialAlias is gone and WireAlias answers both questions.
func TestEveryApplicationIsReachedAndIdentifiedByTheSameQualifiedName(t *testing.T) {
	eq(t, "alias", model.WireAlias("ci", "dev"), "dev-qits-ci")
	// The idp, which was the last application anybody would have qualified by hand: it was the
	// bare qits-platform-idp for as long as the plane existed.
	eq(t, "alias", model.WireAlias("idp", "dev"), "dev-qits-idp-goservice")
	// Swept rather than listed, over every deployable there is — which is the point: there is no
	// second list to fall out of step with, because there is no second kind of service.
	for _, app := range fixtureEstate(t).Deploys() {
		eq(t, "the address and identity of "+app, model.WireAlias(app, "preprod"), "preprod-"+model.Application(app))
	}
	// AND THE APPLICATIONS REALLY ARE RENAMED, which is the half the qualifier hides. Those that
	// carried the plane as a PREFIX answer to the bare component now.
	for _, app := range []string{"edge", "mirror", "maintenance", "orchestrator"} {
		eq(t, "the application name of "+app, model.Application(app), "qits-"+app)
		if strings.Contains(model.Application(app), "platform") {
			t.Errorf("%s still says platform", app)
		}
	}
}

// A seed service answers to its own key and nothing else.
//
// It declared a second name once, and only a platform service did: the seed stands before any
// deployer exists, so the dual alias qits-deployments grants was not there yet and the stack file
// had to state it. One name now, so the short form is the whole block — and a stack file cannot
// add an alias to the short form, which is what makes the choice of form the choice of whether a
// second name answers at all.
//
// What the short form varies by now is the NETWORKS (qits-2811): a private application's twin
// joins qits-private beside qits-net, a public one stays on qits-net.
func TestASeedServiceDeclaresNoNameBesideItsOwnKey(t *testing.T) {
	// The two that used to take the long form, asserted by name rather than by the rule, so that
	// reintroducing an alias for either fails here.
	for _, name := range []string{"system", "idp", model.Events} {
		eq(t, name, model.SeedNetworks(name, "dev", "    "), "networks: [qits-net, qits-private]")
	}
}

// Private seed twins are on both networks, the edge and the database on qits-net alone
// (qits-2811). The deployer puts a private successor on qits-private only, so a twin on both is
// what lets the seed's halves reach each other through the seed deploys — the seed deployer
// included, which is never seed-deployed.
func TestPrivateSeedTwinsJoinQitsPrivateAndThePublicOnesDoNot(t *testing.T) {
	for _, name := range model.Core {
		want := "networks: [qits-net, qits-private]"
		if name == "edge" || name == "oci-postgresql" {
			want = "networks: [qits-net]"
		}
		eq(t, name, model.SeedNetworks(name, "dev", "    "), want)
	}
	if !strings.Contains(model.SeedNetworks(model.Deployments, "dev", "    "), model.PrivateNetwork) {
		t.Error("the deployer's twin is on qits-private")
	}
	eq(t, "private network", model.PrivateNetwork, "qits-private")
}

// The exposure table covers every seed application but the two public ones, so a new seed
// application is a failing test here rather than a silent public default — the table is restated
// from each repository's deployments.yml (see PrivateExposureApps).
func TestEverySeedApplicationButTheEdgeAndTheDatabaseIsPrivate(t *testing.T) {
	var expected []string
	for _, name := range model.Core {
		if name != "edge" && name != "oci-postgresql" {
			expected = append(expected, name)
		}
	}
	sameSet(t, "private exposure", keys(model.PrivateExposureApps), expected)
	eq(t, "edge", model.PrivateExposure("edge"), false)
	eq(t, "oci-postgresql", model.PrivateExposure("oci-postgresql"), false)
	eq(t, "deployments", model.PrivateExposure(model.Deployments), true)
}

// Every application's databases are on the one private server (qits-4323), and every PG_HOST
// token says so. No token names the retired public server.
func TestEveryApplicationsDatabasesAreOnThePrivateServer(t *testing.T) {
	eq(t, "alias", model.WireAlias(model.PrivatePostgres, "dev"), "dev-qits-oci-postgresql-private")
	values := tokens(t, "dev")
	for _, key := range []string{"PG_HOST_IDP", "PG_HOST_GITHOST_GOSERVICE", "PG_HOST_STT_GOSERVICE"} {
		eq(t, key, values[key], "dev-qits-oci-postgresql-private")
	}
	for key, value := range values {
		if strings.HasPrefix(key, "PG_HOST_") {
			eq(t, key, value, "dev-qits-oci-postgresql-private")
		}
	}
}

// The seed stack is CORE less the database repository, plus the private postgres (qits-3210,
// qits-4323): oci-postgresql names the repository and the image, and no server runs under that
// name any more.
func TestTheSeedStackIsCoreWithThePrivatePostgresInPlaceOfThePublicOne(t *testing.T) {
	for _, name := range model.Core {
		if name != "oci-postgresql" {
			hasAll(t, "seed stack", model.SeedStack, name)
		}
	}
	hasAll(t, "seed stack", model.SeedStack, model.PrivatePostgres)
	hasNone(t, "seed stack", model.SeedStack, "oci-postgresql")
	eq(t, "size", len(model.SeedStack), len(model.Core))
	hasNone(t, "core", model.Core, model.PrivatePostgres)
}

// A deployed container is its own application's.
func TestADeployedContainerIsItsOwnApplications(t *testing.T) {
	eq(t, "private", model.PdContainerOf("oci-postgresql-private", "dev", "qits-pd-dev-qits-oci-postgresql-private-a1b2c3d4"), true)
	eq(t, "ci", model.PdContainerOf("ci", "dev", "qits-pd-dev-qits-ci-a1b2c3d4"), true)
}

// The latch moves a label only for a public application — and every label the run latches is
// private today, so it moves none of them. A label the model cannot place stays on its alias too.
func TestOnlyAPublicApplicationsLabelMayMoveOntoTheEdge(t *testing.T) {
	for _, label := range []string{"ci", "idp", "projects", "registry", "system", "deployments",
		"githost", "events", "workspaces", "containers", "certificates"} {
		eq(t, label, model.PublicLabel(label), false)
	}
	// The registry is the Go service since qits-3560.
	name, ok := model.NameOfLabel("registry")
	eq(t, "registry", name, model.Artifacts)
	eq(t, "registry placed", ok, true)
	// The edge was the one public label, and it is retired (qits-3273).
	eq(t, "edge", model.PublicLabel("edge"), false)
	eq(t, "no-such-label", model.PublicLabel("no-such-label"), false)
}

// THE WHOLE TABLE, spelled the way the wrapper's .gitmodules declares it. This is the assertion
// that fails on the day a rename lands in the wrapper and not here — or here and not there — and a
// name this model gets wrong is a repository the boot creates, pushes to and waits an hour for a
// build of.
func TestEveryRepositoryIsSpelledTheWayTheWrapperDeclaresIt(t *testing.T) {
	expected := map[string]string{
		// The environment tier's services.
		"certificates-goservice": "qits-certificates-goservice",
		// Seed-deployed since qits-2830; the Go service since qits-4248.
		"network-access-goservice": "qits-network-access-goservice",
		// The direct-access chain's three (qits-3256, qits-3259, qits-3262): their application
		// drops the role, qits-dns, qits-gateway and qits-public.
		"dns":     "qits-dns-service",
		"gateway": "qits-gateway-service",
		"public":  "qits-public-service",
		// The Go service since qits-3155; the Java one is read no more (qits-3299).
		"githost-goservice": "qits-githost-goservice",
		// The Go service since qits-3398; the Java one is retired and no part of the model.
		"projects-goservice": "qits-projects-goservice",
		// The Go service since qits-3354; the Java one is no part of the model.
		"workspaces-goservice": "qits-workspaces-goservice",
		// The Go service since qits-4281; the Java one is retired and no part of the model.
		"deployments-goservice": "qits-deployments-goservice",
		// The Go service since qits-3707; the Java one is retired and no part of the model.
		"events-goservice": "qits-events-goservice",
		"idp":              "qits-idp-goservice",
		// The Go service since qits-4039; the Java one is retired and no part of the model.
		"maintenance-goservice": "qits-maintenance-goservice",
		// The Go service since qits-4212; the Java one is retired and no part of the model.
		"orchestrator-goservice": "qits-orchestrator-goservice",
		"system":                 "qits-system-goservice",
		// The Go services by the plain derivation; the Java ones are retired (qits-4784).
		"observability-goservice": "qits-observability-goservice",
		"stt-goservice":           "qits-stt-goservice",
		// The frontends. Both model spellings collapse into one grammar: a client takes its
		// service's component and plane.
		"spa-idp": "qits-idp-frontend",
		// The libraries and the image builds, renamed on 2026-08-30.
		"integrations-angular": "qits-integrations-angular-jslib",
		// The Go libraries the Go githost builds against (qits-3155).
		"integrations-golib": "qits-integrations-golib",
		"eventstream-golib":  "qits-eventstream-golib",
		// And the one the Go workspaces service builds against (qits-3354).
		"system-golib":         "qits-system-golib",
		"oci":                  "qits-build-images-oci",
		"oci-postgresql":       "qits-database-oci",
		"oci-workspace":        "qits-workspace-oci",
		"oci-workspace-editor": "qits-workspace-editor-oci",
		// The unified Go agent daemon keeps the name it has, already in the grammar (qits-4214).
		"workspace-godaemon": "qits-workspace-godaemon",
		// The target's runner, the same shape (qits-4812).
		"system-runner-godaemon": "qits-system-runner-godaemon",
		// The Go node mirror, the same shape (qits-5049).
		"mirror-node-godaemon": "qits-mirror-node-godaemon",
		// Deployed by the train; egress-goservice (qits-3709) and toggles-goservice (qits-4662)
		// by the plain derivation.
		"egress-goservice":  "qits-egress-goservice",
		"toggles-goservice": "qits-toggles-goservice",
		// The MCP service's repository, hosted and deployed since qits-3494.
		"platform-access-monorepo": "qits-platform-access-monorepo",
		// The Go release flow, named by its application too (qits-3493).
		"release": "qits-release-service",
		// The Go registry (qits-3560), by the plain derivation.
		"artifacts-goservice": "qits-artifacts-goservice",
		// The one repository of another project (qits-5767).
		"nodes-control": "nodes-control-goservice",
	}
	var expectedNames []string
	for name, repo := range expected {
		expectedNames = append(expectedNames, name)
		eq(t, name, model.Repo(name), repo)
	}
	// Every repository of the platform, and nothing that is not one.
	sameSet(t, "repos", fixtureEstate(t).Repos(), expectedNames)
}

// The renames are complete, so every repository says its role in its own name.
func TestNoRepositoryIsLeftAtAStaleName(t *testing.T) {
	role := regexp.MustCompile(`^.*-(service|goservice|frontend|daemon|godaemon|oci|cli|javalib|jslib|golib|monorepo)$`)
	var repos []string
	for _, name := range fixtureEstate(t).Repos() {
		if !role.MatchString(model.Repo(name)) {
			t.Errorf("%s is %s", name, model.Repo(name))
		}
		repos = append(repos, model.Repo(name))
	}
	// And the spellings the renames replaced are gone: a name that resolves to no repository on
	// the git host creates one, pushes to it, and waits an hour for a build nobody asked for.
	hasNone(t, "repositories", repos, "qits-oci", "qits-oci-postgresql", "qits-oci-workspace",
		"qits-eventstream", "qits-blobstore", "qits-registries", "qits-userflows",
		"qits-spa-ui-components", "qits-ui-components-jslib", "qits-integrations-angular",
		"qits-integrations-quarkus", "qits-ci", "qits-artifacts", "qits-githost",
		"qits-docs", "qits-projects", "qits-workspaces", "qits-configuration",
		"qits-containers", "qits-observability", "qits-stt", "qits-events",
		"qits-deployments", "qits-idp", "qits-edge",
		"qits-mirror", "qits-orchestrator",
		"qits-maintenance", "qits-system",
		"qits-platform-events", "qits-platform-deployments",
		"qits-spa-ci", "qits-spa-artifacts", "qits-spa-githost", "qits-spa-docs",
		"qits-spa-projects", "qits-spa-workspaces", "qits-spa-configuration",
		"qits-spa-observability", "qits-spa-events", "qits-spa-deployments",
		"qits-platform-spa-idp", "qits-platform-spa-mirror",
		"qits-platform-spa-orchestrator", "qits-platform-spa-maintenance",
		"qits-platform-spa-system", "qits-platform-spa-events",
		"qits-platform-spa-deployments")
}

func TestNothingCarriesADeployRefOfItsOwn(t *testing.T) {
	// There is no deploy ref at all any more, and that is the assertion: a release deploys and
	// every application enters at the one designated environment. Nothing may reintroduce a
	// per-plane ref without this file saying so — and there is no plane left to hang one on.
	hasNone(t, "repos", fixtureEstate(t).Repos(), "platform-branch")
}

func TestTheDeployerNamesPlatformAndEnvironmentContainersDifferently(t *testing.T) {
	// qits-pd- is the namespace's abbreviation and stays that way: docker's name charset has no
	// dot, and this is what a person greps for on the host. The config keys and the labels spell
	// qits.platform.deployments in full; nothing resolves through the container name.
	//
	// The platform shape DROPS the tier segment rather than filling it — the repository name
	// carries the plane, so qits-pd-platform-qits-idp- would say it twice.
	eq(t, "idp", model.PdNamePrefix("idp", "prod"), "qits-pd-prod-qits-idp-goservice-")
	eq(t, "edge", model.PdNamePrefix("edge", "prod"), "qits-pd-prod-qits-edge-")
	eq(t, "workspaces", model.PdNamePrefix("workspaces", "prod"), "qits-pd-prod-qits-workspaces-")
	// The deployer took the platform shape on 2026-08-17, and its own container name is what this
	// run's deploy wait matches on — DeployLogStream follows the same prefix.
	eq(t, "deployments", model.PdNamePrefix("deployments", "prod"), "qits-pd-prod-qits-deployments-")
	eq(t, "events", model.PdNamePrefix("events", "prod"), "qits-pd-prod-qits-events-")
}

func TestAWireAliasCarriesTheTierOnlyWhenThereIsOneToCarry(t *testing.T) {
	// The address peers dial, and the name a cutover finds its predecessor by. The seed containers
	// are named after it, so a wrong answer here is a seed nothing can reach.
	for _, c := range []struct{ name, env, want string }{
		{"ci", "prod", "prod-qits-ci"},
		{"workspaces", "prod", "prod-qits-workspaces"},
		// The deployer and the bus dropped the tier on 2026-08-17, and neither carries the plane
		// in its name yet: the repository rename comes after the local proof.
		{"deployments", "prod", "prod-qits-deployments"},
		{"events", "prod", "prod-qits-events"},
		{"events", "preprod", "preprod-qits-events"},
		{"edge", "prod", "prod-qits-edge"},
		// The byte plane, split across both shapes: the store and the git host went back to being
		// environment services, the caches stayed platform-scoped because one cache serves every
		// tier on the machine.
		{"artifacts", "prod", "prod-qits-artifacts"},
		{model.Githost, "prod", "prod-qits-githost-goservice"},
		{"mirror", "prod", "prod-qits-mirror"},
		// It follows the environment name, which is the whole reason it is derived and not
		// spelled.
		{"ci", "preprod", "preprod-qits-ci"},
	} {
		eq(t, c.name+" "+c.env, model.WireAlias(c.name, c.env), c.want)
	}
}

// THERE IS NO SECOND KIND OF SERVICE, and this is what used to say there were two.
//
// Nine applications were once "what cannot be per-tier" — one deployer holding a
// cross-environment hierarchy, one bus, one reclaimer of a machine's disk, one inventory of a
// catalog, one node's panels, one configuration store. Each argument was true about the THING and
// was then used to give it a different kind of ADDRESS, which is the step that did not follow. A
// single instance needs no second naming rule; it just needs to be deployed once.
//
// So the list is gone and the arguments survive it: every one of those nine is still one
// instance. What changed is that they are one instance of an ordinary service in the one
// environment, reached at <env>-<app> like everything else.
func TestEveryDeployableIsAnOrdinaryServiceOfTheOneEnvironment(t *testing.T) {
	deploys := fixtureEstate(t).Deploys()
	sameSet(t, "deploys", deploys, []string{
		"nodes-control",
		"observability-goservice", "idp", "stt-goservice", "projects-goservice",
		"workspaces-goservice", "events-goservice", "artifacts-goservice",
		"githost-goservice",
		"orchestrator-goservice", "maintenance-goservice", "system",
		"deployments-goservice", "certificates-goservice", "network-access-goservice",
		"dns", "gateway", "public", "egress-goservice", "toggles-goservice",
		"platform-access-monorepo", "release"})
	// The chain's three deploy as the application their deployments.yml names, never as the
	// repository: the train waits for that row (qits-3256, qits-3259, qits-3262).
	eq(t, "dns", model.Application("dns"), "qits-dns")
	eq(t, "gateway", model.Application("gateway"), "qits-gateway")
	eq(t, "public", model.Application("public"), "qits-public")
	// qits-configuration was a deployable until its retirement (qits-765, qits-1396). postgres is
	// neither here nor a deployable: it is the seed database, a seed-only service the train never
	// deploys, so the derivation pushes it and deploys it not.
	hasNone(t, "deploys", deploys, "configuration", "oci-postgresql")
	// And every one of them is addressed by the one rule. A second rule is what this test exists
	// to catch coming back.
	for _, app := range deploys {
		eq(t, "the address of "+app, model.WireAlias(app, "dev"), "dev-"+model.Application(app))
	}
}

// A golden-masters package named after a served host is the Go service's (qits-3560):
// qits-workspaces-golden-masters comes from qits-workspaces-goservice, whose contracts are named
// after the host it took over. Any other name is its own model name.
func TestAContractNamedAfterAHostIsPublishedByTheServiceThatServesIt(t *testing.T) {
	for app, want := range map[string]string{
		"workspaces":       model.Workspaces,
		"registry":         model.Artifacts,
		"events":           model.Events,
		"observability":    "observability-goservice",
		"workspace-daemon": model.WorkspaceDaemon,
		"projects-daemon":  model.WorkspaceDaemon,
		"ci":               "ci",
		// The Java toggles service is retired (qits-4662): the Go service publishes its golden
		// masters.
		"toggles": model.Toggles,
	} {
		eq(t, app, model.ContractProvider(app), want)
	}
}

func TestTheSeedIsEveryServiceTheRestIsBuiltAndReachedThrough(t *testing.T) {
	// The nameserver is in the seed because the boot itself writes to it: with a domain set, the
	// zone row is created over its API hours before the pipeline could have deployed it.
	//
	// The bus is in it since 2026-08-10, when ci's direct POST to the deployer was retired: a
	// green build is ci -> outbox -> qits-events -> the deployer's subscriber, and every hop has
	// to exist before the FIRST deployment. Deployed at phase 46 it did not. The container
	// orchestrator joined it on 2026-08-11 for qits-ci's step containers, and left it with its
	// retirement (qits-4264). qits-projects is in it since 2026-08-21, because a repository has a
	// NAME: it owns the alias table, /git/<projectId>/<repoName> resolves through it and nowhere
	// else, and every repository of this platform is created minutes into the boot. Deployed sixth
	// of seventeen it answered nothing until half the boot was over. qits-system is in it since
	// 2026-10-23 (qits-1547), because a run is a LEASE: every CI run is one on a qits-system
	// target, so the first release replay of a bootstrap needs the service the localhost target
	// registers with — up, with its database and idp client. qits-workspaces is in it since
	// 2026-10-30 (qits-889), because phase 1 builds everything the platform runs in steady state.
	// qits-configuration joined with it and left with its retirement (qits-1396).
	// qits-certificates is in it since 2026-11-25 (qits-2524, qits-2645): the platform's own
	// certificate authority, built here like everything else but with no block in the generated
	// seed STACK — see model.Core's own doc. qits-network-access is in it since 2026-12-06
	// (qits-2830), on qits-certificates' terms: the door the platform host joins its own private
	// network through, which has to be up before anything pulls from a private name. qits-gateway
	// is in it since 2026-12-07 (qits-3284) on the same terms: the tunnel's holder after the
	// gateway cutover, which host-join has to find up before the edge. qits-dns is in it since
	// 2026-12-07 (qits-3256, D6): both edge resolvers forward to it from their first deployment.
	// qits-edge left it with qits-3273: it is retired, and qits-certificates took its place in the
	// seed stack. The registry is the Go service since qits-3560; the Java one left the seed, and
	// the train deploys it. qits-maintenance and qits-release are in it since 2026-12-17
	// (qits-4061): the train releases every repository through qits-release, and waits on
	// qits-maintenance. nodes-control is in it since 2026-12-29 (qits-5767): every deployment goes
	// through it.
	sameSet(t, "core", model.Core, []string{
		"artifacts-goservice", "githost-goservice", "projects-goservice",
		"deployments-goservice", "idp", "certificates-goservice", "events-goservice", "system",
		"workspaces-goservice", "network-access-goservice", "gateway", "dns", "maintenance-goservice",
		"release", "oci-postgresql", "nodes-control"})
	sameSet(t, "seed deploy only", keys(model.SeedDeployOnly), []string{"network-access-goservice",
		"gateway", "dns", "maintenance-goservice", "release", "nodes-control"})
	// qits-public is a train deploy, never seeded: no service the boot brings up claims a path on
	// it.
	hasNone(t, "core", model.Core, "public")
	hasAll(t, "core", model.Core, keys(model.SeedDeployOnly)...)
	hasAll(t, "seed deployed", model.SeedDeployed, keys(model.SeedDeployOnly)...)
	// Every seed service is also deployed through the pipeline afterwards, with ONE exception:
	// postgres stays the seed service for good, because re-reading its spec from qits-githost
	// (whose storage IS postgres) is a circular dependency that crash-loops it.
	deploys := fixtureEstate(t).Deploys()
	for _, name := range model.Core {
		if name != "oci-postgresql" {
			hasAll(t, "deploys", deploys, name)
		}
	}
	hasNone(t, "deploys", deploys, "oci-postgresql")
}

// The seed images the deployer puts live before the first build, in the train's order: every
// seed service it deploys at all, less the deployer itself, whose self-update stays last of the
// train. The edge is last, because its cutover takes the bootstrap ingress's door away;
// qits-network-access directly before it, so it is running when the edge's deployment brings the
// private edge up (qits-2830); qits-gateway between the two, after the peers' source and before
// the edge whose tunnel it takes over (qits-3284). nodes-control is the first of all: every
// deployment goes through it, its own too (qits-5767).
func TestTheSeedDeployedAreTheCoreLessTheDeployerInTrainOrder(t *testing.T) {
	eq(t, "seed deployed", model.SeedDeployed, []string{
		"nodes-control", "idp", "certificates-goservice", "projects-goservice", "workspaces-goservice", "events-goservice", "dns",
		"githost-goservice", "system", "network-access-goservice",
		"gateway", "maintenance-goservice", "release", "artifacts-goservice"})
	// The registry's seed deploy waits for host-join (qits-3273), and it is the last of this
	// list. qits-maintenance's and qits-release's wait for the target (qits-4061).
	eq(t, "for the train", model.SeedDeployedForTheTrain, []string{"maintenance-goservice", "release"})
	hasAll(t, "seed deployed", model.SeedDeployed, model.SeedDeployedForTheTrain...)
	eq(t, "last", model.SeedDeployed[len(model.SeedDeployed)-1], model.SeedDeployedAfterHostJoin)
	hasNone(t, "seed deployed", model.SeedDeployed, model.Deployments, "oci-postgresql")
}

func TestTheRetiredDeployersAreGone(t *testing.T) {
	repos := fixtureEstate(t).Repos()
	hasNone(t, "repos", repos, "cd", "serviceregistry")
	// And so are the pre-rename spellings: a name that resolves to no repository on the git host
	// creates one, pushes to it, and waits an hour for a build nobody asked for.
	hasNone(t, "repos", repos,
		// The six that carried the plane as a prefix. `idp` is NOT here: that is the model name
		// now, and asserting its absence would assert the idp away.
		"platform-idp", "platform-edge", "platform-mirror", "platform-maintenance",
		"platform-orchestrator", "platform-system",
		"platform-deployments", "platform-spa-deployments",
		// The byte-plane split retired these four on the other side of the same rule: a name
		// nothing hosts is a push into a repository nobody reads.
		"platform-artifacts", "platform-docs", "platform-spa-artifacts",
		"platform-spa-docs",
		// And the home page, removed from the platform on 2026-08-30: the wrapper declares it no
		// more, its row and its bare are deleted, and the org copy is archived. Left here it would
		// be created and pushed on every boot, with nobody maintaining it.
		"spa-home",
		// The blob store went the same way on 2026-08-30, by MERGE rather than by archival: its
		// jar is a module of the qits-registries reactor now, under the same coordinate, so the
		// seed still publishes it — through the registries entry. The repository is retired, and
		// a name here would seed a repository nothing hosts.
		"blobstore")
}

func TestAClientNotNamedAfterItsServiceIsSpelledOutAndOneWithNoneSaysSo(t *testing.T) {
	// A bundle directory is the Angular project key, so it moves when the client is renamed — and
	// the service's Dockerfile checks this exact path with `test -f`. A stale spelling here fails
	// the seed build minutes in, which is how the deployments client's rename was found. The idp's
	// login/register client landed on 2026-08-14, prebuilt-dist shape like the rest.
	eq(t, "idp", model.SeedUIPath("idp"), "webui/dist/qits-platform-spa-idp/browser")
	// The Java qits-projects had its client in the seed; the Go service (qits-3398) has none. No
	// client, and empty is the answer that says so: a seed build must not be made to require a
	// bundle that does not exist. qits-orchestrator is not in the seed. The services whose clients
	// were retired with epic qits-3038 serve none any more either.
	for _, name := range []string{model.Projects, "artifacts", "ci", "deployments", "events", "githost",
		"mirror", "system", model.Orchestrator, "edge", "oci-postgresql"} {
		eq(t, name, model.SeedUIPath(name), "")
	}
	hasNone(t, "core", model.Core, model.Orchestrator)
}

// Where a seed client is built from and what of it is kept (qits-889): the webui submodule is the
// bundle path up to its dist/, and the bundle is the rest — the same dist/<project>/browser
// Angular's application builder writes by default.
func TestASeedClientIsBuiltFromTheWebuiAboveItsBundle(t *testing.T) {
	eq(t, "webui", model.SeedWebuiPath("idp"), "webui")
	eq(t, "bundle", model.SeedBundlePath("idp"), "dist/qits-platform-spa-idp/browser")
	eq(t, "edge webui", model.SeedWebuiPath("edge"), "")
	eq(t, "edge bundle", model.SeedBundlePath("edge"), "")
	// One seed image carries a client: epic qits-3038 retired the rest, and the Java
	// qits-projects' left with it (qits-3398).
	eq(t, "clients", model.SeedClients(), []string{"idp"})
	eq(t, "workspaces", model.SeedUIPath(model.Workspaces), "")
}

func TestAnImageRepositoryKeepsItsDockerfileAtItsRoot(t *testing.T) {
	// A service keeps it in docker/; an image repository IS the Dockerfile. The seed build has to
	// agree with the repository's own pipeline config, which says -f Dockerfile.
	eq(t, "oci-postgresql", model.DockerfilePath("oci-postgresql"), "Dockerfile")
	eq(t, "ci", model.DockerfilePath("ci"), "docker/Dockerfile")
	eq(t, "idp", model.DockerfilePath("idp"), "docker/Dockerfile")
}

// A STORAGE ID IS MINTED, and every call mints another one. That is the whole of the 2026-08-21
// ruling at this seam: the key qits-githost stores a repository under is an opaque uuid with
// nothing in it that anyone above the seam says. The name lives in qits-projects' alias table and
// nowhere else, so nothing here may be derived from one — a second project holding a repository
// of the same name would collide in the store the moment it could be.
//
// The memory is Boot.storageId, which mints once per repository per run and records what it
// minted. This method is asked exactly once per bare.
func TestAStorageIdIsAFreshUuidEveryTimeItIsAskedFor(t *testing.T) {
	first, second := model.SeedStorageID(), model.SeedStorageID()
	if first == second {
		t.Error("two mints are one id")
	}
	parsed, err := ids.Parse(first)
	if err != nil || parsed.String() != first {
		t.Errorf("%s is no uuid: %v", first, err)
	}
	// And it is a value qits-projects' adopt route accepts: [A-Za-z0-9][A-Za-z0-9-]{0,63}.
	if !regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,63}$`).MatchString(first) {
		t.Errorf("%s is no adoptable id", first)
	}
	// Nothing about the repository is in it. The name used to BE it.
	if strings.Contains(first, "qits") {
		t.Errorf("%s names qits", first)
	}
}

// The one repository the seed publishes by module. Its event vocabulary is what qits-ci and
// qits-projects consume; the git host's service is not for anyone to resolve.
func TestTheGitHostIsNotSeededByModuleAndEveryOtherRepositoryWhole(t *testing.T) {
	// qits-3182: no consumer pins qits-githost-events any more, so the seed skips it. The
	// container orchestrator published its client module here until it retired (qits-4264); no
	// service repository is seeded by module any more. qits-containers-driver is a repository of
	// its own now: published whole rather than filtered to one module of a reactor. Whole, and
	// that is how the blob store is seeded: it is a module of this reactor.
	for _, name := range []string{model.Githost, "containers", "containers-driver", "registries",
		"integrations-quarkus", "ci-runner", model.Orchestrator, model.Maintenance, "system"} {
		eq(t, name, model.MavenModule(name), "")
	}
}

// THE CI RUNNER IS GONE (qits-1547). Every CI run is a lease on a qits-system target, so nothing
// clones, builds or starts qits-ci-runner-daemon any more — its repository is no platform
// repository of this boot, and its name resolves to nothing.
func TestTheCiRunnerIsNoRepositoryOfTheBootAnyMore(t *testing.T) {
	e := fixtureEstate(t)
	hasNone(t, "repos", e.Repos(), "ci-runner")
	// NameOf answers any qits- name; membership is the wrapper's, and it has no ci runner.
	hasNone(t, "source repos", e.SourceRepos(), nameOf(t, "qits-ci-runner-daemon"))
}

func TestTheDeployablesAndTheSeededReposAreDisjointAndTogetherAreEveryRepository(t *testing.T) {
	e := fixtureEstate(t)
	hasNone(t, "deploys", e.Deploys(), e.Order.Pushes...)
	eq(t, "size", len(e.Repos()), len(e.Deploys())+len(e.Order.Pushes))
	hasAll(t, "repos", e.Repos(), e.Deploys()...)
	hasAll(t, "repos", e.Repos(), e.Order.Pushes...)
}

// Every publisher whose release is replayed needs a repository on the git host, a checkout and a
// main history — which is what being a push gets it. A replay that were no push would have no
// source directory to read a tag out of, and the replay phase fails on a path nobody cloned.
func TestEveryReleasePublisherIsARepositoryTheBootstrapSeeds(t *testing.T) {
	e := fixtureEstate(t)
	hasAll(t, "pushes", e.Order.Pushes, e.Order.Replays...)
	// Dependency order, and the one pair that is load-bearing: the daemon build pulls
	// qits/workspace-base at a pinned version, and the base's own replay is what publishes it.
	base, daemon := slices.Index(e.Order.Replays, "oci-workspace"), slices.Index(e.Order.Replays, "workspace-godaemon")
	if base < 0 || daemon < 0 || base > daemon {
		t.Errorf("replays = %v", e.Order.Replays)
	}
	hasNone(t, "repos", e.Repos(), "workspace-daemon", "projects-daemon", "coding-agents", "registries")
}

// qits-system-runner-godaemon is a release publisher, never a deployable (qits-4812). The target
// phase starts qits/qits-system-runner-go at the version qits-system pins, which the seed builds
// and pushes to the store. It is pushed and no replay: qits-system pins the image in a file the
// derivation does not read.
func TestTheSystemRunnerIsAPushedImagePublisher(t *testing.T) {
	e := fixtureEstate(t)
	hasAll(t, "pushes", e.Order.Pushes, "system-runner-godaemon")
	hasNone(t, "deploys", e.Deploys(), "system-runner-godaemon")
	hasNone(t, "replays", e.Order.Replays, "system-runner-godaemon")
	eq(t, "publishes", e.Publishes("system-runner-godaemon"),
		[]graph.Coordinate{{Ecosystem: graph.Docker, Name: "qits/qits-system-runner-go"}})
	eq(t, "path", model.RepoPath("system-runner-godaemon"), "daemons/qits-system-runner-godaemon")
}

// So is qits-mirror-node-godaemon, the node mirror. The Java one it replaced is retired (qits-5049):
// the boot skips it while a wrapper still declares it, or keeps it under the archived_ prefix.
func TestTheNodeMirrorIsAPushedImagePublisher(t *testing.T) {
	e := fixtureEstate(t)
	hasAll(t, "pushes", e.Order.Pushes, "mirror-node-godaemon")
	hasAll(t, "cloned", e.SourceRepos(), "mirror-node-godaemon")
	hasNone(t, "deploys", e.Deploys(), "mirror-node-godaemon")
	hasNone(t, "replays", e.Order.Replays, "mirror-node-godaemon")
	eq(t, "publishes", e.Publishes("mirror-node-godaemon"),
		[]graph.Coordinate{{Ecosystem: graph.Docker, Name: "qits/qits-mirror-node-go"}})
	eq(t, "path", model.RepoPath("mirror-node-godaemon"), "daemons/qits-mirror-node-godaemon")

	const java, path = "qits-mirror-node-daemon", "components/qits-mirror/qits-mirror-node-daemon"
	eq(t, "java excluded", model.IsExcludedFromBuild(java), true)
	eq(t, "java declared", model.IsArchivedSubmodule(java, path, java), true)
	archived := model.ArchivedPrefix + java
	eq(t, "java archived", model.IsArchivedSubmodule(archived, "components/qits-mirror/"+archived, archived), true)
	eq(t, "go excluded", model.IsExcludedFromBuild("qits-mirror-node-godaemon"), false)
}

// The Java bootstrap, its boot-order library and its docker driver are retired by the Go port
// (qits-4295): skipped while the wrapper still declares them, and harmless once archiving removes
// them or leaves them under the archived_ prefix. Not cloned, hosted, replayed or deployed; the
// fixture is the Java CLI's own snapshot, so it still declares all three.
func TestTheJavaBootstrapsRepositoriesAreRetired(t *testing.T) {
	e := fixtureEstate(t)
	for name, repository := range map[string]string{"bootstrap-cli": "qits-bootstrap-cli",
		"bootstrap-javalib": "qits-bootstrap-javalib", "containers-driver": "qits-containers-javalib"} {
		eq(t, name+" repo", model.Repo(name), repository)
		eq(t, repository+" retired", model.IsRetiredRepository(repository), true)
		eq(t, repository+" excluded", model.IsExcludedFromBuild(repository), true)
		path := "components/qits-x/" + repository
		eq(t, repository+" declared", model.IsArchivedSubmodule(repository, path, repository), true)
		archived := model.ArchivedPrefix + repository
		eq(t, archived, model.IsArchivedSubmodule(archived, "components/qits-x/"+archived, archived), true)
		hasNone(t, "source repos", e.SourceRepos(), name)
		hasNone(t, "pushes", e.Order.Pushes, name)
	}
	hasNone(t, "read only", model.ReadOnlyRepos, "bootstrap-cli")
	hasNone(t, "not built", names(model.NotBuilt), "bootstrap-javalib")
}

// qits-integrations-quarkus-javalib is retired (qits-5673): every service is a Go service, and
// no pom resolves any of its jars any more. Skipped while the wrapper still declares it.
func TestTheRetiredIntegrationsQuarkusLibraryIsNoPartOfTheBoot(t *testing.T) {
	const repo = "qits-integrations-quarkus-javalib"
	const path = "components/qits-integrations/" + repo
	eq(t, "retired", model.IsRetiredRepository(repo), true)
	eq(t, "excluded", model.IsExcludedFromBuild(repo), true)
	eq(t, "declared", model.IsArchivedSubmodule(repo, path, repo), true)
	archived := model.ArchivedPrefix + repo
	eq(t, "archived", model.IsArchivedSubmodule(archived, "components/qits-integrations/"+archived, archived), true)
	e := fixtureEstate(t)
	hasNone(t, "source repos", e.SourceRepos(), "integrations-quarkus", "integrations-quarkus-javalib")
	hasNone(t, "pushes", e.Order.Pushes, "integrations-quarkus", "integrations-quarkus-javalib")
	hasNone(t, "replays", e.Order.Replays, "integrations-quarkus", "integrations-quarkus-javalib")
}

// The Java toggles service is retired (qits-4662): the boot skips it while the wrapper still
// declares it. The Go service publishes its golden masters.
func TestTheRetiredJavaTogglesServiceIsNoPartOfTheBoot(t *testing.T) {
	eq(t, "java", model.IsExcludedFromBuild("qits-toggles-service"), true)
	eq(t, "go", model.IsExcludedFromBuild("qits-toggles-goservice"), false)
	eq(t, "provider", model.ContractProvider("toggles"), model.Toggles)
}

// qits-docs-service is retired (qits-4628): the boot skips it while the wrapper still declares
// it, and reserves no docs name for it.
func TestTheRetiredDocsServiceIsNoPartOfTheBoot(t *testing.T) {
	eq(t, "excluded", model.IsExcludedFromBuild("qits-docs-service"), true)
	hasNone(t, "repos", fixtureEstate(t).Repos(), "docs", "docs-service")
	hasNone(t, "deferred", names(model.DeferredToPhase4), "docs")
	for _, rule := range estate.Rules {
		if rule.After == "docs" {
			t.Errorf("a rule orders docs: %v", rule)
		}
	}
}

// qits-containers-service is retired (epic qits-3745, qits-4264) and dropped from the wrapper
// (qits-4265, qits-4291). Nothing on the platform calls it any more, and it is no part of the
// estate or the seed.
func TestTheRetiredContainerOrchestratorIsNoPartOfTheBoot(t *testing.T) {
	// The docker driver split out of it went with the Java bootstrap (qits-4295).
	e := fixtureEstate(t)
	hasNone(t, "repos", e.Repos(), "containers", "containers-service")
	for _, name := range e.Repos() {
		if model.Repo(name) == "qits-containers-service" {
			t.Errorf("%s is the retired service", name)
		}
	}
	hasNone(t, "core", model.Core, "containers")
	hasNone(t, "seed deployed", model.SeedDeployed, "containers")
	hasNone(t, "idp clients", model.SeedIdpClientApps, "containers")
	eq(t, "private", model.PrivateExposure("containers"), false)
}

// deploysBefore: before deploys before after, and the reason is a CutoverRules pair or a RUNTIME
// edge the declarations derive — never a position in a list.
func deploysBefore(t *testing.T, before, after, rule string) {
	t.Helper()
	deploys := fixtureEstate(t).Deploys()
	b, a := slices.Index(deploys, before), slices.Index(deploys, after)
	if b < 0 || a < 0 || b >= a {
		t.Errorf("%s before %s: %s; deploys = %v", before, after, rule, deploys)
	}
}

func TestTheDeployerIsLastTheEdgeLastOfTheRestAndTheByteplaneInItsForcedOrder(t *testing.T) {
	deploys := fixtureEstate(t).Deploys()
	// Every other deploy before the deployer: its deployment is the self-update handoff.
	eq(t, "last", deploys[len(deploys)-1], model.Deployments)
	// No edge in the train at all (qits-3273): it is retired. The database is NOT in the train:
	// re-reading its spec from qits-githost (whose storage is postgres) is a circular dependency,
	// so it stays the seed service.
	hasNone(t, "deploys", deploys, "edge", "oci-postgresql")
	// The idp mints every later application's tokens: each declares idp:client, a RUNTIME edge.
	// Observability declares none and is ordered by nothing — "observability first" was a
	// preference for quiet OTLP warnings, dropped with the list (qits-3).
	for _, app := range deploys {
		if app != "idp" && app != "observability-goservice" {
			deploysBefore(t, "idp", app, "idp:client")
		}
	}
	deploysBefore(t, model.Artifacts, model.Githost, "the byte plane's build path")
	// No adjacency is asserted: the byte plane's three are ordered, never required to sit side by
	// side.
}

// The deployer and qits-system hold a credential because each PULLS images, and a docker
// config.json is a client id and a secret. Both are seed services, so this bootstrap creates those
// clients itself — every other application declares an idp:client resource and is handed one by
// the deployer.
func TestThePullersHoldACredentialOfTheirOwnAndTheBootstrapCreatesIt(t *testing.T) {
	hasAll(t, "idp clients", model.SeedIdpClientApps, model.Deployments, "system")
	// The id IS the wire alias, which is why there is one derivation and no second list.
	eq(t, "deployments", model.WireAlias(model.Deployments, "prod"), "prod-qits-deployments-goservice")
	eq(t, "system", model.WireAlias("system", "prod"), "prod-qits-system-go")
}

// The technical processes service is a CALLER, so it is deployed after everything it calls. Its gc
// process drives qits-artifacts and the deployer, and it holds a scheduler — a cutover landing
// while a peer is mid-cutover is a run whose steps fail against a service being replaced. It still
// stays above the deployer, whose cutover is the self-update handoff.
func TestTheOrchestratorIsDeployedAfterEveryPeerItCalls(t *testing.T) {
	deploysBefore(t, model.Artifacts, model.Orchestrator, "it calls them from a scheduler")
	deploysBefore(t, model.Orchestrator, model.Deployments, "the self-update handoff is last")
	// A Go service since qits-4212: deploys as qits-orchestrator-goservice.
	for _, env := range []string{"dev", "prod", "preprod"} {
		eq(t, env, model.WireAlias(model.Orchestrator, env), env+"-qits-orchestrator-goservice")
	}
	eq(t, "prefix", model.PdNamePrefix(model.Orchestrator, "prod"), "qits-pd-prod-qits-orchestrator-goservice-")
	// A service in the directory its ROLE puts it in, and the Dockerfile where every service keeps
	// one. Published whole: it has no module a consumer resolves.
	eq(t, "path", model.RepoPath(model.Orchestrator), "services/qits-orchestrator-goservice")
	eq(t, "dockerfile", model.DockerfilePath(model.Orchestrator), "docker/Dockerfile")
	eq(t, "module", model.MavenModule(model.Orchestrator), "")
}

// It mints against every peer it drives, and its credential arrives with its own deployment.
// Nothing runs it during the seed window, so it is not one of the five clients this bootstrap
// creates: it declares an idp:client resource like every other deployable and qits-deployments
// creates it, records it and injects it.
func TestTheOrchestratorsCredentialArrivesWithItsOwnDeployment(t *testing.T) {
	hasNone(t, "idp clients", model.SeedIdpClientApps, model.Orchestrator)
	hasAll(t, "deploys", fixtureEstate(t).Deploys(), model.Orchestrator)
	// Its client id is its wire alias.
	eq(t, "alias", model.WireAlias(model.Orchestrator, "prod"), "prod-qits-orchestrator-goservice")
}

// The dependency inventory is a READER, so it is deployed after everything it reads. It takes the
// catalog from qits-projects, the manifests from qits-githost, the internal versions from
// qits-artifacts and the external ones from qits-mirror. It holds a scheduler, so a cutover
// landing inside a peer's window is a scan whose reads fail against a service being replaced. It
// stays above the edge and the deployer for the reason everything does.
func TestTheDependencyInventoryIsDeployedAfterEveryPeerItReads(t *testing.T) {
	for _, peer := range []string{model.Projects, model.Artifacts, model.Githost} {
		deploysBefore(t, peer, model.Maintenance, "its scheduler reads those three")
	}
	// A SEED SERVICE since qits-4061: the train waits on it. It is seed-deployed by the deployer,
	// after the registry, with no block in the seed stack.
	hasAll(t, "core", model.Core, model.Maintenance)
	eq(t, "seed deploy only", model.SeedDeployOnly[model.Maintenance], true)
	eq(t, "ui", model.SeedUIPath(model.Maintenance), "")
	// It carries version identity, so a restoring boot stands it at its newest release rather
	// than shipping main.
	e := fixtureEstate(t)
	eq(t, "version identity", e.CarriesVersionIdentity(model.Maintenance), true)
	// A Go service since qits-4039: deploys as qits-maintenance-goservice.
	for _, env := range []string{"dev", "prod", "preprod"} {
		eq(t, env, model.WireAlias(model.Maintenance, env), env+"-qits-maintenance-goservice")
	}
	eq(t, "prefix", model.PdNamePrefix(model.Maintenance, "prod"), "qits-pd-prod-qits-maintenance-goservice-")
	// A service in the directory its ROLE puts it in. Published whole: it has no module a consumer
	// resolves.
	eq(t, "path", model.RepoPath(model.Maintenance), "services/qits-maintenance-goservice")
	eq(t, "dockerfile", model.DockerfilePath(model.Maintenance), "docker/Dockerfile")
	eq(t, "module", model.MavenModule(model.Maintenance), "")
	hasNone(t, "replays", e.Order.Replays, model.Maintenance)
}

// It mints for three guarded peers and needs one CLAIM the others do not. qits-ci's trigger route
// calls requireProject("*"), which passes only for a token granted every project — so a bump
// naming ONE repository is refused without the wildcard. The registries it reads versions from are
// unguarded on qits-net, so it holds no client for them.
func TestTheDependencyInventoryMintsForItsThreeGuardedPeers(t *testing.T) {
	// Not a seed client: nothing runs it during the seed window, so its credential is the
	// idp:client resource it declares and qits-deployments is what creates it.
	hasNone(t, "idp clients", model.SeedIdpClientApps, model.Maintenance)
	hasAll(t, "deploys", fixtureEstate(t).Deploys(), model.Maintenance)
	// The three peers it drives, at the aliases it dials them by — two tiers' and one bare.
	eq(t, "projects", model.WireAlias("projects", "prod"), "prod-qits-projects")
	eq(t, "githost", model.WireAlias(model.Githost, "prod"), "prod-qits-githost-goservice")
	eq(t, "maintenance", model.WireAlias(model.Maintenance, "prod"), "prod-qits-maintenance-goservice")
}

// The base system panels call NO peer, so nothing in the train is a dependency of them. Every
// answer is the local docker daemon's. They are last of the platform-tier applications for a
// different reason: their own cutover drops every terminal an operator has open, so it lands after
// the rest of the train rather than in the middle of it.
func TestTheBaseSystemPanelsAreDeployedLastOfThePlatformTierAndCallNoPeer(t *testing.T) {
	for _, peer := range []string{model.Orchestrator, model.Maintenance} {
		deploysBefore(t, peer, "system", "its cutover drops every open terminal")
	}
	// A SEED SERVICE since qits-1547, and not for its panels: the localhost target registers with
	// its targets module before the first release replay. Its console was retired with epic
	// qits-3038, so its seed image stages no client.
	hasAll(t, "core", model.Core, "system")
	eq(t, "ui", model.SeedUIPath("system"), "")
	// It carries version identity, so a restoring boot stands it at its newest release.
	e := fixtureEstate(t)
	eq(t, "version identity", e.CarriesVersionIdentity("system"), true)
	// A platform service: what it shows is a MACHINE, which has no per-tier half.
	for _, env := range []string{"dev", "prod", "preprod"} {
		eq(t, env, model.WireAlias("system", env), env+"-qits-system-go")
	}
	eq(t, "prefix", model.PdNamePrefix("system", "prod"), "qits-pd-prod-qits-system-go-")
	// A service in the directory its ROLE puts it in. Published whole: it has no module a consumer
	// resolves.
	eq(t, "path", model.RepoPath("system"), "services/qits-system-goservice")
	eq(t, "dockerfile", model.DockerfilePath("system"), "docker/Dockerfile")
	eq(t, "module", model.MavenModule("system"), "")
	hasNone(t, "replays", e.Order.Replays, "system")
}

// Its client exists to be a DOCKER CREDENTIAL, which is the third of its kind. It mints against no
// peer — it has none — but the glances image its Overview terminal runs is pulled through the
// platform mirror, and the edge has granted no anonymous read since 2026-08-14. So it gets a
// client and a secret for the same reason the deployer and the container orchestrator did: the
// pull has to name the service that was refused.
func TestTheBaseSystemPanelsHoldAClientBecauseTheyPullGlancesThroughTheMirror(t *testing.T) {
	// The client is real, a DOCKER credential and — since the targets module — the one every
	// target's credentials are commissioned with. qits-system is a seed service since qits-1547,
	// so this bootstrap creates it against the running idp like the other seed services' rather
	// than waiting for a deployment to.
	hasAll(t, "idp clients", model.SeedIdpClientApps, "system")
	hasAll(t, "deploys", fixtureEstate(t).Deploys(), "system")
	// And the alias the templates spell for its gate, which is also that client's id.
	eq(t, "ALIAS_SYSTEM", tokens(t, "prod")["ALIAS_SYSTEM"], "prod-qits-system-go")
}

func TestAClientIdIsAWireAliasSoItFollowsTheEnvironment(t *testing.T) {
	// The five clients this bootstrap creates, in the order it creates them, spelled the way the
	// idp will know them. Two of the five are on the platform plane and take no tier name from one
	// — which is exactly what makes this a derivation rather than a list, and this string is where
	// a plane move that did not reach the idp would show up as an invalid_client nobody could
	// explain.
	var prod, preprod, applications []string
	for _, app := range model.SeedIdpClientApps {
		prod = append(prod, model.WireAlias(app, "prod"))
		preprod = append(preprod, model.WireAlias(app, "preprod"))
		applications = append(applications, model.Application(app))
	}
	eq(t, "prod", prod, []string{"prod-qits-projects-goservice",
		"prod-qits-deployments-goservice", "prod-qits-certificates-goservice", "prod-qits-system-go",
		"prod-qits-workspaces-goservice", "prod-qits-githost-goservice",
		"prod-qits-artifacts-goservice", "prod-qits-events-goservice", "prod-nodes-control"})
	eq(t, "preprod", preprod, []string{"preprod-qits-projects-goservice",
		"preprod-qits-deployments-goservice",
		"preprod-qits-certificates-goservice", "preprod-qits-system-go",
		"preprod-qits-workspaces-goservice", "preprod-qits-githost-goservice",
		"preprod-qits-artifacts-goservice", "preprod-qits-events-goservice", "preprod-nodes-control"})
	// The registry row and the generated files are keyed by the APPLICATION instead, because a
	// placeholder cannot be spelled with an environment name the template does not know yet.
	eq(t, "applications", applications, []string{"qits-projects-goservice", "qits-deployments-goservice",
		"qits-certificates-goservice", "qits-system-go", "qits-workspaces-goservice",
		"qits-githost-goservice", "qits-artifacts-goservice",
		"qits-events-goservice", "nodes-control"})
	// The mirror holds no client at all: it has no auth surface. The git host does since the Go
	// service (qits-3155), which mints the bearer for its events from it.
	hasNone(t, "idp clients", model.SeedIdpClientApps, "mirror")
}

// The generated files spell no alias for themselves. An alias moves when an application was a
// token the model filled while an application could change plane — which is what made it the one
// place a plane is decided. Before this, the templates pasted a repository name after an ENV_KEY
// token and the deployer's flip landed in neither file.
//
// The alias is also the CLIENT ID, which is why a second family for it would be a copy: a
// CLIENT_KEY_<APP> token existed while the idp's registry was a config file keyed by client id,
// and went with it.
func TestEveryAliasTheTemplatesNeedComesOutOfTheModel(t *testing.T) {
	values := tokens(t, "prod")
	// An environment service carries the tier; a platform one has no tier to carry.
	for key, want := range map[string]string{
		"ALIAS_SYSTEM":                "prod-qits-system-go",
		"ALIAS_DEPLOYMENTS_GOSERVICE": "prod-qits-deployments-goservice",
		"ALIAS_EVENTS_GOSERVICE":      "prod-qits-events-goservice",
		"ALIAS_IDP":                   "prod-qits-idp-goservice",
	} {
		eq(t, key, values[key], want)
	}
	// And not one key of the retired per-client family, which no generated file reads.
	for key := range values {
		if strings.HasPrefix(key, "CLIENT_KEY_") {
			t.Errorf("retired key %s", key)
		}
	}
	// Every application, so a service added to the model needs no second edit here.
	for _, app := range fixtureEstate(t).Repos() {
		if _, ok := values["ALIAS_"+model.ClientKey(app)]; !ok {
			t.Errorf("no ALIAS_ for %s", app)
		}
	}
	// And it follows the environment name, which the templates cannot. Every alias follows the
	// environment now. The bus was the example of one that did NOT — it was the bare qits-events
	// on any tier, because it was on the plane.
	preprod := tokens(t, "preprod")
	eq(t, "preprod ALIAS_SYSTEM", preprod["ALIAS_SYSTEM"], "preprod-qits-system-go")
	eq(t, "preprod ALIAS_EVENTS_GOSERVICE", preprod["ALIAS_EVENTS_GOSERVICE"], "preprod-qits-events-goservice")
}

// The tokens come in the order the Java LinkedHashMap gives them: the estate's repositories, then
// the Core entries they lack, five per application, then RESERVED_SLUGS.
func TestTheModelTokensKeepTheirOrder(t *testing.T) {
	e := fixtureEstate(t)
	list := model.ModelTokens("dev", e.Repos(), e.Deploys())
	first := model.ClientKey(e.Repos()[0])
	eq(t, "first", list[0].Key, "ALIAS_"+first)
	eq(t, "second", list[1].Key, "DIAL_"+first)
	eq(t, "third", list[2].Key, "SEED_NETWORKS_"+first)
	eq(t, "fourth", list[3].Key, "TIER_ENV_"+first)
	eq(t, "fifth", list[4].Key, "PG_HOST_"+first)
	eq(t, "last", list[len(list)-1].Key, "RESERVED_SLUGS")
	eq(t, "tier env", list[3].Value, "\n"+
		"      # WHICH TIER THIS APPLICATION BELONGS TO. Every application has one:\n"+
		"      # the deployer keys each resource row by this value, and a row written\n"+
		"      # without it is keyed null — which the unique index treats as ONE row\n"+
		"      # however many applications share it. That was the platform plane's\n"+
		"      # shape and it is gone; the line is unconditional so it cannot return.\n"+
		"      QITS_ENVIRONMENT: dev")
}

// The edge's client id IS its service's alias now, and that is the change. It used to be the
// session gate's <env>-qits-edge — an environment's credential for the one process that serves
// every environment — which is why both the idp and the edge had to be told the same invented
// pair. The client is an idp:client resource keyed by the APPLICATION today, so it is qits-edge:
// one row, one id, and the service reads it out of QITS_RESOURCE_IDP_CLIENT_ID like every other
// application.
func TestTheCertificatesSeedClientIsTheServicesOwnAlias(t *testing.T) {
	// qits-certificates is in the seed stack (qits-3273), so its idp client is created before it;
	// the retired edge has none.
	hasAll(t, "idp clients", model.SeedIdpClientApps, model.Certificates)
	hasNone(t, "idp clients", model.SeedIdpClientApps, "edge")
	eq(t, "prod", model.WireAlias(model.Certificates, "prod"), "prod-qits-certificates-goservice")
	eq(t, "preprod", model.WireAlias(model.Certificates, "preprod"), "preprod-qits-certificates-goservice")
}

func TestClientKeysAreTheEnvironmentSpelling(t *testing.T) {
	eq(t, "ci", model.ClientKey("prod-qits-ci"), "PROD_QITS_CI")
	eq(t, "artifacts", model.ClientKey("prod-qits-artifacts"), "PROD_QITS_ARTIFACTS")
	eq(t, "bootstrap", model.BootstrapClientID("dev"), "dev-qits-bootstrap")
}

// WHO IS RESTORED, and it is narrower than "who is seeded". A deployable and a release publisher
// each have a last release the platform can state; a step-image source or an SPA seed source is
// rebuilt from source every boot and pinned by nobody, so its tags go stale unnoticed — qits-oci's
// newest one predated the `build` user its step images grew, and the seed built from it could not
// launch a step that declares `user: build`.
func TestOnlyDeployablesAndPublishersCarryVersionIdentity(t *testing.T) {
	e := fixtureEstate(t)
	for name, want := range map[string]bool{
		"system": true, "idp": true, "integrations-angular": true, "oci-workspace": true,
		// Pushed, and neither deployed nor pinned at a release: the SPA seed sources and the
		// editor image.
		"spa-idp": false, "oci-workspace-editor": false,
		// A replay since qits-3, so it stands at its release too: qits-workspace-oci pins the step
		// images' node-browser-base at a calver. A pin is only as good as the registry behind it;
		// being seed-built is no exemption.
		"oci": true,
		// The seed database too: it is not deployed and nobody pins a postgres release, so its
		// seed image builds from main.
		"oci-postgresql": false,
	} {
		eq(t, name, e.CarriesVersionIdentity(name), want)
	}
	// Every entry of both sets, so a new deployable cannot be added without one.
	for _, name := range append(e.Deploys(), e.Order.Replays...) {
		eq(t, name, e.CarriesVersionIdentity(name), true)
	}
}

// The label an application is reached at, which is its name without the two prefixes. The plane
// says where a service RUNS and never where it is answered: there is one idp for the platform and
// it is idp.<env>.<domain>. The same derivation qits-deployments makes in
// DeployService.browserHost, asked from the outside.
func TestABrowserLabelIsTheApplicationNameWithoutItsPrefixes(t *testing.T) {
	for name, want := range map[string]string{
		"ci": "ci", "idp": "idp-goservice", "edge": "edge", "orchestrator": "orchestrator",
		"oci-postgresql": "oci-postgresql-private", "platform-idp": "idp",
	} {
		eq(t, name, model.BrowserLabel(name), want)
	}
}

// THE ACCEPTANCE PIN: the whole value a dev platform renders, spelled out rather than derived a
// second time, because what this list has to match is a live platform's
// QITS_PROJECTS_RESERVED_SLUGS — hand-widened on 2026-09-07 and re-imported by every bootstrap
// since. A derivation asserted against itself would pass while the platform and the template
// disagreed.
//
// The environment and the deployables' browser labels (qits-network-access joined the estate's
// deploys with qits-2830; qits-dns, qits-gateway and qits-public with the direct-access chain;
// qits-egress and qits-toggles with the estate fixture in qits-3320 (qits-agents retired in
// qits-4213); qits-release in qits-3493), workspaces-goservice's derived label beside the host
// workspaces it declares (qits-3354), the MCP service's derived label access-mcp-service beside
// the host mcp it declares (qits-3494), and the edge app labels no application name spells
// (registry is the registry). The Go registry adds its derived label artifacts-goservice
// (qits-3560). ci left with qits-ci (qits-4058). The Go idp, system, observability and stt add
// their derived labels too. idp and edge are in it twice
// over — from the derived deploys and by name — and appear once.
func TestTheReservedSlugsAreTheEnvironmentAndEveryServiceLabel(t *testing.T) {
	eq(t, "slugs", model.ReservedSlugs("dev", fixtureEstate(t).Deploys()), "dev,"+
		"access-mcp-service,artifacts-goservice,certificates,certificates-goservice,deployments,deployments-goservice,dns,edge,egress,egress-goservice,"+
		"events,events-goservice,gateway,githost,githost-goservice,idp,idp-goservice,maintenance,maintenance-goservice,mcp,network-access,network-access-goservice,"+
		"observability,observability-goservice,orchestrator,orchestrator-goservice,projects,projects-goservice,public,registry,release,"+
		"stt,stt-goservice,system,system-go,toggles,toggles-goservice,workspaces,workspaces-goservice")
}

// A tier called after a service reserves that label once, not twice — the environment is always
// first, and the label set drops what it already says. The rerun invariant is the whole reason
// this value has a fixed order at all: a list that reshuffled itself would change the seed stack,
// and restart qits-projects, for nothing.
func TestAnEnvironmentNamedAfterAServiceIsReservedOnce(t *testing.T) {
	deploys := fixtureEstate(t).Deploys()
	slugs := model.ReservedSlugList("stt", deploys)
	eq(t, "first", slugs[0], "stt")
	count := 0
	for _, slug := range slugs {
		if slug == "stt" {
			count++
		}
	}
	eq(t, "stt count", count, 1)
	eq(t, "stable", slugs, model.ReservedSlugList("stt", deploys))
}

// An application this bootstrap gains reserves its own label, with nobody editing a list. That is
// what makes the value derived rather than written: the three the edge configures are a list
// because one of them (registry) is no application's name, and every other label comes off the
// deployables themselves.
func TestEveryDeployableAndEveryEdgeAppReservesItsLabel(t *testing.T) {
	deploys := fixtureEstate(t).Deploys()
	slugs := model.ReservedSlugList("dev", deploys)
	for _, name := range deploys {
		if model.ProjectOf(name) == model.Project {
			hasAll(t, "slugs", slugs, model.BrowserLabel(name))
		}
	}
	// nodes-control is served under the project nodes (qits-5767), so its label is free here.
	hasNone(t, "slugs", slugs, "nodes-control")
	hasAll(t, "slugs", slugs, model.EdgeApps...)
}

// WHICH TAG IS THE RELEASE, asked by the boot twice — the commit each checkout stands at and the
// commit the deploy ref is moved to. git sorted the list newest-version-first; this picks the
// newest that is a version.
//
// A stray tag sorts above every CalVer under --sort=-v:refname — letters beat digits — so without
// this filter a boot would build and deploy whatever commit it named.
func TestTheNewestCalverTagIsTheRelease(t *testing.T) {
	for _, c := range []struct {
		tags []string
		want string
	}{
		{[]string{"2026.812.101500", "2026.811.090000"}, "2026.812.101500"},
		{[]string{"latest", "v2", "2026.812.101500"}, "2026.812.101500"},
		{[]string{"latest", "nightly"}, ""},
		{nil, ""},
	} {
		eq(t, strings.Join(c.tags, ","), model.NewestRelease(c.tags), c.want)
	}
}

// Three repositories the boot reads and never hosts (qits-889): the pact consumers that are no part
// of the pipeline — this Go CLI since it replaced the Java one (qits-4295), and the landing app —
// and the library of the project public that nodes-control is built with (qits-5767).
// Cloned — they are in the source list — and named nowhere a repository gets created, pushed or
// replayed. qits-platform-access-monorepo was the third until it had to deploy
// (qits-3494); phase 1 still reads its binary pin and pacts.
func TestTheReadOnlyRepositoriesAreClonedButNeverHosted(t *testing.T) {
	e := fixtureEstate(t)
	eq(t, "read only", model.ReadOnlyRepos, []string{"bootstrap-gocli", "landing-app", "public-ingress-golib"})
	hasAll(t, "source repos", e.SourceRepos(), e.Repos()...)
	hasAll(t, "source repos", e.SourceRepos(), model.ReadOnlyRepos...)
	hasNone(t, "repos", e.Repos(), model.ReadOnlyRepos...)
	for repository, want := range map[string]string{"qits-landing-app": "landing-app", "qits-idp-frontend": "spa-idp",
		"qits-bootstrap-gocli": "bootstrap-gocli"} {
		got, _ := model.SourceNameOf(repository)
		eq(t, repository, got, want)
	}
	if _, ok := model.SourceNameOf("nowhere-else"); ok {
		t.Error("nowhere-else has a source name")
	}
	nowhere, _ := model.SourceNameOf("qits-nowhere")
	hasNone(t, "source repos", e.SourceRepos(), nowhere)
	eq(t, "repo", model.Repo("platform-access-monorepo"), "qits-platform-access-monorepo")
	eq(t, "module", model.MavenModule("platform-access-monorepo"), "platform-access-cli-binary")
}

// DeferredToPhase4 holds exactly the satellites the train deploys, and NotBuilt what this boot
// never releases (qits-889). The two used to be one list; splitting them keeps "phase 4 still
// wants this" apart from "this boot never does", and neither list may claim an entry of the other.
func TestDeferredToPhaseFourIsExactlyTheSatellitesAndNotBuiltWhatTheTrainNeverReleases(t *testing.T) {
	sameSet(t, "deferred", names(model.DeferredToPhase4), []string{
		"stt-goservice", "observability-goservice", "orchestrator-goservice", "public",
		// qits-3320, qits-3709, qits-4662: deployed by the train, and nothing the boot brings up
		// calls them.
		"egress-goservice", "toggles-goservice"})
	// qits-maintenance and qits-release left it: the seed builds them (qits-4061).
	sameSet(t, "not built", names(model.NotBuilt), []string{"oci-workspace-editor",
		// qits-4841: read, and never released by the train. bootstrap-javalib left with qits-4295.
		"landing-app"})
	hasNone(t, "deferred", names(model.DeferredToPhase4), names(model.NotBuilt)...)
	for _, reason := range append(slices.Clone(model.DeferredToPhase4), model.NotBuilt...) {
		if strings.TrimSpace(reason.Reason) == "" {
			t.Errorf("%s has no reason", reason.Name)
		}
	}
	if reason, ok := model.ReasonOf(model.NotBuilt, "landing-app"); !ok || reason != "the web app at the door — read for its pacts only" {
		t.Errorf("reason = %s, %v", reason, ok)
	}
}

// The application the boot waits for is the one each repository's deployments.yml names
// (qits-3320). The train's deploy-<name> phase waits for the row of
// application(nameOf(repository)); a repository whose file says otherwise is a wait for a row the
// deployer never writes. The retired Java services qits-egress-service and qits-toggles-service
// were two such waits until repositories named them.
func TestEveryDeclaredApplicationIsTheOneTheModelDerives(t *testing.T) {
	// The read-only repositories are cloned for their pacts and never deployed by the boot, so the
	// application they declare is no row it waits for: qits-landing-app declares qits-landing.
	// qits-platform-access-monorepo is held like any deploy since qits-3494.
	var readOnly []string
	for _, name := range model.ReadOnlyRepos {
		readOnly = append(readOnly, model.Repo(name))
	}
	dirs, err := os.ReadDir(estateDir)
	if err != nil {
		t.Fatal(err)
	}
	application := regexp.MustCompile(`^application:\s*(\S+)`)
	declared := map[string]string{}
	for _, dir := range dirs {
		content, err := os.ReadFile(filepath.Join(estateDir, dir.Name(), "files/.config/qits/deployments.yml.fixture"))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(content), "\n") {
			if m := application.FindStringSubmatch(line); m != nil {
				declared[dir.Name()] = m[1]
			}
		}
	}
	for repository, want := range map[string]string{
		"qits-platform-access-monorepo": "qits-platform-access-mcp-service",
		"qits-release-service":          "qits-release",
		"qits-toggles-goservice":        "qits-toggles-goservice",
	} {
		eq(t, "the fixture's declared application of "+repository, declared[repository], want)
	}
	for repository, app := range declared {
		// A retired repository the wrapper still declares is no part of the boot (qits-4264).
		if slices.Contains(readOnly, repository) || model.IsRetiredRepository(repository) {
			continue
		}
		eq(t, "the application "+repository+"'s deployments.yml names",
			model.Application(nameOf(t, repository)), app)
	}
}

// The two Go services deploy as the application their repository derives (qits-3709, qits-4662).
func TestEgressAndTogglesDeployAsTheApplicationTheirFilesName(t *testing.T) {
	eq(t, "egress application", model.Application("egress-goservice"), "qits-egress-goservice")
	eq(t, "egress repo", model.Repo("egress-goservice"), "qits-egress-goservice")
	eq(t, "toggles application", model.Application(model.Toggles), "qits-toggles-goservice")
	eq(t, "toggles repo", model.Repo(model.Toggles), "qits-toggles-goservice")
	deploys := fixtureEstate(t).Deploys()
	hasAll(t, "deploys", deploys, "egress-goservice", "toggles-goservice")
	hasNone(t, "deploys", deploys, "egress", "egress-service", "toggles", "toggles-service",
		"agents", "agents-service", "agents-daemon")
}

// A cold boot deploys the MCP service (qits-3494). qits-platform-access-monorepo was read-only, so
// it derived no deploy and the service stayed down. It is a platform repository now: hosted,
// pushed and deployed by the train, its deploy waiting for the application its deployments.yml
// spells — and its phase-1 seeds still read from it by its model name.
func TestTheMcpServiceIsDeployedByTheTrainAsTheApplicationItsFileSpells(t *testing.T) {
	e := fixtureEstate(t)
	eq(t, "name", nameOf(t, "qits-platform-access-monorepo"), "platform-access-monorepo")
	hasNone(t, "read only", model.ReadOnlyRepos, "platform-access-monorepo")
	hasAll(t, "repos", e.Repos(), "platform-access-monorepo")
	hasAll(t, "deploys", e.Deploys(), "platform-access-monorepo")
	eq(t, "application", model.Application("platform-access-monorepo"), "qits-platform-access-mcp-service")
	eq(t, "alias", model.WireAlias("platform-access-monorepo", "dev"), "dev-qits-platform-access-mcp-service")
	// The door and the deployer stay last: the MCP service deploys before both.
	deploysBefore(t, "platform-access-monorepo", model.Deployments, "the deployer is last")
	// Phase 1 still reads the binary pin from it.
	eq(t, "module", model.MavenModule("platform-access-monorepo"), "platform-access-cli-binary")
}

// The train's deploy of qits-release-service waits for qits-release (qits-3493), the application
// its deployments.yml names: under the plain derivation it was release-service, and the wait was
// for a qits-release-service row the deployer never writes.
func TestReleaseDeploysAsTheApplicationItsFileNames(t *testing.T) {
	eq(t, "name", nameOf(t, "qits-release-service"), "release")
	eq(t, "repo", model.Repo("release"), "qits-release-service")
	eq(t, "application", model.Application("release"), "qits-release")
	eq(t, "alias", model.WireAlias("release", "dev"), "dev-qits-release")
	deploys := fixtureEstate(t).Deploys()
	hasAll(t, "deploys", deploys, "release")
	hasNone(t, "deploys", deploys, "release-service")
}

func TestTheInnermostDoorHasNoEnvironmentForThisProject(t *testing.T) {
	eq(t, "door", model.InnermostDoor("dev", "qits.example.org"), "qits.example.org")
	eq(t, "with environments", model.InnermostDoorOf(true, "dev", "qits.example.org"), "dev.qits.example.org")
	eq(t, "golden masters", func() string { a, _ := model.GoldenMastersApp("qits-events-golden-masters"); return a }(), "events")
	if _, ok := model.GoldenMastersApp("qits--golden-masters"); ok {
		t.Error("an empty app is no golden-masters package")
	}
}

// The repositories of the further projects are hosted like the platform's own, each under its own
// project, and keep their names without qits- (qits-5767).
func TestTheFurtherProjectsRepositoriesAreHostedUnderTheirOwnProject(t *testing.T) {
	e := fixtureEstate(t)
	eq(t, "further repositories", model.FurtherRepositories(), []string{model.NodesControl})
	hasAll(t, "repos", e.Repos(), model.FurtherRepositories()...)
	hasAll(t, "deploys", e.Deploys(), model.FurtherRepositories()...)
	eq(t, "project", model.ProjectOf(model.NodesControl), "nodes")
	eq(t, "project of the others", model.ProjectOf(model.Githost), model.Project)
	eq(t, "repository", model.Repo(model.NodesControl), "nodes-control-goservice")
	eq(t, "application", model.Application(model.NodesControl), "nodes-control")
	eq(t, "alias", model.WireAlias(model.NodesControl, "dev"), "dev-nodes-control")
	eq(t, "application in the estate", e.Application(model.NodesControl), "nodes-control")
}
