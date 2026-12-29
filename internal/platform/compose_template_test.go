package platform

import (
	"os"
	"sort"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// The seed stack, rendered from a canonical fixture and asked the questions a reader of the file
// would ask: which services start, under which names, with which stores, credentials and addresses
// — and, by rendering twice, what changes with the domain and the environment name
// (ComposeTemplateTest).
//
// There is no second generated file any more. The deployer's per-application extras were a
// properties file this class cross-checked against the stack; the deployer reads its settings
// store now (qits-765), and what the bootstrap writes there is DeploymentSettings, guarded by
// deployment_settings_test.go.

const (
	c1Env    = "prod"
	c1Domain = "qits-dev.eu"
)

// c1Tokens is ComposeTemplateTest.tokens(), in its order.
func c1Tokens(t *testing.T) *TokenValues {
	t.Helper()
	values := NewTokenValues()
	values.Put("ENV_NAME", c1Env)
	// The same derivation SeedPhases.tokens fills these from, and it is asked here rather than
	// restated: an alias or a client-id key spelled twice is a plane move that lands in the
	// generated file and not in the test that guards it.
	values.PutTokens(c1ModelTokens(t, c1Env))
	for _, pair := range [][2]string{
		{"COMPOSE_FILE", "docker-compose.qits.yml"},
		{"PORT", "8080"},
		{"GIT_HOST_PORT", "8083"},
		{"PG_PORT", "5433"},
		{"PG_SUPERUSER_PASSWORD", "0123456789abcdef"},
		{"PG_DEPLOYMENTS_PASSWORD", "fedcba9876543210"},
		{"PG_DEPLOYMENTS_EVENTSTREAM_PASSWORD", "1111222233334444"},
		{"PG_PLATFORM_IDP_PASSWORD", "2222333344445555"},
		{"PG_PLATFORM_IDP_EVENTSTREAM_PASSWORD", "4444555566667777"},
		{"PG_EVENTS_PASSWORD", "bbbbccccddddeeee"},
		{"PG_ARTIFACTS_PASSWORD", "cafecafecafecafe"},
		{"PG_ARTIFACTS_EVENTSTREAM_PASSWORD", "efacefacefacefac"},
		{"PG_GITHOST_PASSWORD", "5678567856785678"},
		{"PG_GITHOST_EVENTSTREAM_PASSWORD", "9abc9abc9abc9abc"},
		{"PG_PROJECTS_PASSWORD", "7777888899990000"},
		{"PG_EPICS_PASSWORD", "3333444455556666"},
		{"PG_PROJECTS_EVENTSTREAM_PASSWORD", "abcdabcdabcdabcd"},
		{"PG_CERTIFICATES_PASSWORD", "c4c4c4c4c4c4c4c4"},
		{"PG_CERTIFICATES_EVENTSTREAM_PASSWORD", "4c4c4c4c4c4c4c4c"},
		{"PG_SYSTEM_PASSWORD", "5a5a5a5a5a5a5a5a"},
		{"PG_SYSTEM_EVENTSTREAM_PASSWORD", "a5a5a5a5a5a5a5a5"},
		{"PG_WORKSPACES_PASSWORD", "c3c3c3c3c3c3c3c3"},
		{"PG_WORKSPACES_EVENTSTREAM_PASSWORD", "3c3c3c3c3c3c3c3c"},
		// The idp derives its own issuer from QITS_DOMAIN now (qits-730); IDP_DIAL is still what
		// every consumer dials.
		{"IDP_DIAL", "http://" + c1Env + "-qits-idp-goservice:8080/idp"},
		// The Go git host's storage, as its deployments.yml names it (qits-3155).
		{"GITHOST_DATABASE", "qits_githost_goservice"},
		{"GITHOST_EVENTSTREAM_DATABASE", "qits_githost_goservice_eventstream"},
		{"GITHOST_VOLUME", "qits-githost-goservice-data"},
		{"GITHOST_DATA_PATH", "/data"},
		// The Go workspaces service's volume (qits-3354).
		{"WORKSPACES_VOLUME", "qits-workspaces-goservice-data"},
		// The Go registry's volume (qits-3560).
		{"ARTIFACTS_VOLUME", "qits-artifacts-goservice-data"},
		{"PUSH_TOKEN", "local-dev"},
		{"MACHINE_REQUIRED", "true"},
		{"DOCKER_GID", "988"},
		// The idp's own seed pair: the one credential this program records itself, and the whole
		// of the identity bootstrap the generated stack still carries.
		{"BOOTSTRAP_CLIENT_ID", model.BootstrapClientID(c1Env)},
		{"BOOTSTRAP_CLIENT_SECRET", "secret-" + model.BootstrapClientID(c1Env)},
	} {
		values.Put(pair[0], pair[1])
	}
	// And the five seed services' own, keyed by the APPLICATION the way the registry is. There is
	// no id beside them: a client id is the wire alias, and ALIAS_<APP> renders it.
	for _, app := range model.SeedIdpClientApps {
		values.Put("IDP_CLIENT_SECRET_"+model.ClientKey(app), "secret-"+model.WireAlias(app, c1Env))
	}
	// NO BROWSER NAME IS A TOKEN. Six of them were — the door, the login host, the return-host
	// allow-list, the cookie domain, the rp id and the ceremony's origins — and they were the
	// fan-out: six spellings of the ONE stated domain, rendered into the idp's and the edge's
	// configuration where each could go stale on its own. Two did. What the generated files carry
	// now is the domain itself, told to qits-deployments alone, which propagates it as QITS_DOMAIN
	// and lets every service derive its own names.
	//
	// The domain is required, so the canonical fixture carries one, and every fragment is filled.
	values.PutAll(DomainTokens(c1Domain))
	values.PutAll(c1SourceNameTokens(SourceNames{GoModulePrefix: "qits." + c1Domain}, c1Domain))
	return values
}

func c1SourceNameTokens(names SourceNames, domain string) *TokenValues {
	values := NewTokenValues()
	values.Put("SOURCE_NAMES_ARTIFACTS_GOSERVICE", names.StackLines(model.Artifacts, domain))
	values.Put("SOURCE_NAMES_SYSTEM", names.StackLines("system", domain))
	values.Put("SOURCE_NAMES_WORKSPACES_GOSERVICE", names.StackLines(model.Workspaces, domain))
	values.Put("SOURCE_NAMES_PROJECTS_GOSERVICE", names.StackLines(model.Projects, domain))
	return values
}

// c1TokensFor is the same values with another domain.
func c1TokensFor(t *testing.T, domain string) *TokenValues {
	values := c1Tokens(t)
	// A domain changes exactly one family of tokens now, and it is the fragment family: there is
	// no second spelling left for it to move.
	values.PutAll(DomainTokens(domain))
	return values
}

// c1TokensWithSans is the same values again, with names the derived wildcards cannot reach.
func c1TokensWithSans(t *testing.T, domain string, extraSans []string) *TokenValues {
	values := c1TokensFor(t, domain)
	values.PutAll(DomainTokensOf(domain, "staging", "hostmaster@"+domain, "hetzner-token", "",
		extraSans, FixtureAddress))
	return values
}

func c1Compose(t *testing.T) string { return ComposeTemplate(c1Tokens(t)) }

// c1IsServiceKey is two spaces, a name, a colon and nothing after it. A comment is not one.
func c1IsServiceKey(line string) bool {
	return strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") &&
		!strings.HasPrefix(line, "  #") && strings.HasSuffix(line, ":")
}

// c1ServiceBlock is one service's own lines, so an assertion about what it does NOT carry means
// that service. Keyed by the service NAME, which is all a stack file has: container_name is gone
// with the move off compose, and the key is the wire alias every peer dials anyway.
func c1ServiceBlock(t *testing.T, stack, service string) string {
	t.Helper()
	var block strings.Builder
	inside := false
	for _, line := range c1Lines(stack) {
		if c1IsServiceKey(line) {
			if inside {
				break
			}
			inside = line == "  "+service+":"
		}
		if inside {
			block.WriteString(line + "\n")
		}
	}
	if block.Len() == 0 {
		t.Fatalf("the block of %s is empty", service)
	}
	return block.String()
}

// c1ServiceKeys is every service the stack file starts, and nothing else. The same two-space
// shape names a network and a volume as well, so the top-level services: key is what is followed
// rather than the indentation alone.
func c1ServiceKeys(stack string) []string {
	var keys []string
	inServices := false
	for _, line := range c1Lines(stack) {
		if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "#") {
			inServices = line == "services:"
		} else if inServices && c1IsServiceKey(line) {
			stripped := strings.TrimSpace(line)
			keys = append(keys, stripped[:len(stripped)-1])
		}
	}
	return keys
}

// c1SeedDatabases is SeedPhases.SEED_DATABASES of qits-bootstrap-cli, restated until the phases
// are ported: every database the seed-postgres phase creates.
var c1SeedDatabases = []string{
	"qits_deployments", "qits_deployments_go_eventstream",
	"qits_idp_goservice", "qits_idp_goservice_eventstream", "qits_events_goservice",
	"qits_artifacts_goservice", "qits_artifacts_goservice_eventstream",
	"qits_githost_goservice", "qits_githost_goservice_eventstream",
	"qits_projects_goservice", "qits_projects_goservice_eventstream",
	"qits_certificates_goservice", "qits_certificates_goservice_eventstream",
	"qits_system", "qits_system_eventstream",
	"qits_workspaces_goservice", "qits_workspaces_goservice_eventstream",
}

// TestComposeTemplateIsTheJavaTemplate holds the template to the one the Java class evaluates:
// testdata/compose-template/template.golden is ComposeTemplate.compose(Map.of()) of
// qits-bootstrap-cli at c5916e0, written by that class compiled on its own.
func TestComposeTemplateIsTheJavaTemplate(t *testing.T) {
	if got, want := ComposeTemplate(NewTokenValues()), c1Golden(t, "testdata/compose-template/template.golden"); got != want {
		t.Fatalf("the template differs from the Java one (%d bytes against %d)", len(got), len(want))
	}
}

// TestComposeTemplateRendersTheJavaStackByteForByte is the canonical fixture's stack file, byte for
// byte as the Java class renders the same values: testdata/compose-template/stack.golden is
// ComposeTemplate.compose of the values testdata/compose-template/tokens.bin holds (key NUL value
// NUL, in order), and stack-only.golden its ComposeTemplate.only of the three services below.
// Write tokens.bin again with QITS_C1_WRITE_TOKENS=1 and render both with the Java class when
// the fixture changes.
func TestComposeTemplateRendersTheJavaStackByteForByte(t *testing.T) {
	values := c1Tokens(t)
	var dump strings.Builder
	for _, key := range values.Keys() {
		value, _ := values.Get(key)
		dump.WriteString(key + "\x00" + value + "\x00")
	}
	if os.Getenv("QITS_C1_WRITE_TOKENS") != "" {
		if err := os.WriteFile("testdata/compose-template/tokens.bin", []byte(dump.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := c1Golden(t, "testdata/compose-template/tokens.bin"); got != dump.String() {
		t.Fatal("the fixture's values moved: write tokens.bin again and render the goldens with the Java class")
	}
	stack := ComposeTemplate(values)
	if want := c1Golden(t, "testdata/compose-template/stack.golden"); stack != want {
		t.Fatalf("the stack differs from the Java one (%d bytes against %d)", len(stack), len(want))
	}
	only := ComposeTemplateOnly(stack, []string{c1Env + "-qits-idp-goservice",
		model.WireAlias("system", c1Env), model.WireAlias(model.PrivatePostgres, c1Env)})
	if want := c1Golden(t, "testdata/compose-template/stack-only.golden"); only != want {
		t.Fatalf("the subset differs from the Java one (%d bytes against %d)", len(only), len(want))
	}
}

func TestComposeTemplateFillsEveryPlaceholderOfTheComposeFile(t *testing.T) {
	compose := c1Compose(t)

	// No seed service publishes the boot's HTTP port any more: it was the edge's (qits-3273).
	c1NotContains(t, "compose", compose, "published: 8080", "ISSUER")
	c1Contains(t, "compose", compose, "QITS_IDP_SEED_CLIENT_ID: \"prod-qits-bootstrap\"",
		"QITS_IDP_SEED_CLIENT_SECRET: \"secret-prod-qits-bootstrap\"", "user: \"1001:988\"")
	// No qits-ci block, and so no daemon override (qits-4058).
	c1NotContains(t, "compose", compose, "QITS_CI_DAEMON_VERSION_OVERRIDE", "\n  "+c1Env+"-qits-ci:\n",
		"${PORT}", "${PG_SUPERUSER_PASSWORD}", "${PG_DEPLOYMENTS_PASSWORD}",
		"${PG_DEPLOYMENTS_EVENTSTREAM_PASSWORD}", "${PG_CI_PASSWORD}", "${PG_CI_EVENTSTREAM_PASSWORD}",
		"${PG_PLATFORM_IDP_PASSWORD}", "${PG_PLATFORM_IDP_EVENTSTREAM_PASSWORD}", "${PG_EVENTS_PASSWORD}",
		"${PG_ARTIFACTS_PASSWORD}", "${PG_ARTIFACTS_EVENTSTREAM_PASSWORD}", "${ARTIFACTS_VOLUME}",
		"${PG_GITHOST_PASSWORD}", "${PG_GITHOST_EVENTSTREAM_PASSWORD}", "${PG_PROJECTS_PASSWORD}",
		"${PG_EPICS_PASSWORD}", "${PG_PROJECTS_EVENTSTREAM_PASSWORD}",
		"${REGISTRY_PORT}", "${MIRROR_PORT}", "${GIT_HOST_PORT}",
		// The domain fragments are filled: a leftover placeholder would reach the file as literal
		// text and compose would refuse it.
		"${SEED_TLS_VOLUMES}", "${CERTIFICATES_ACME}", "${REGISTRY_TLS_PORTS}", "${REGISTRY_TLS}",
		"${REGISTRY_TLS_VOLUME}", "${PG_CERTIFICATES_PASSWORD}", "${PG_CERTIFICATES_EVENTSTREAM_PASSWORD}",
		"${ENV_NAME}",
		// The alias family, which replaced a single ENV_KEY the template pasted a repository name
		// after. One left unfilled is an address rendered as text.
		"${ALIAS_", "${TIER_ENV_",
		// The credentials, and both families are filled from the run rather than the model.
		"${BOOTSTRAP_CLIENT_", "${IDP_CLIENT_SECRET_")
}

// THE IDENTITY THE SEED STACK CARRIES, WHOLE, AND IT IS SIX VALUES. One pair for the idp — the
// client it seeds its first database service client from — and one triple per seed service,
// spelled as the resource contract the deployer will inject the same row through.
//
// The id in each triple is ${ALIAS_<APP>} and never a second spelling: a client id IS the wire
// alias, bare on the platform plane and tier-qualified otherwise, exactly as the deployer's own
// PdNetworks.alias derives it.
//
// The URL in the triple is NOT that family, and this test is where the two are held apart. The id
// stays bare for qits-deployments and qits-edge because it names a row in the idp's registry,
// while the idp's own address is environment-qualified like every other address the platform
// dials. A change that moved the id with the address would pass a sloppier assertion and mint five
// clients nobody holds a credential for.
func TestComposeTemplateEverySeedServiceIsHandedItsOwnIdpClientAndTheIdpItsSeedPair(t *testing.T) {
	compose := c1Compose(t)
	issuer := "http://" + c1Env + "-qits-idp-goservice:8080/idp"

	c1Contains(t, "the idp", c1ServiceBlock(t, compose, c1Env+"-qits-idp-goservice"),
		"QITS_IDP_SEED_CLIENT_ID: \"prod-qits-bootstrap\"",
		"QITS_IDP_SEED_CLIENT_SECRET: \"secret-prod-qits-bootstrap\"")

	byService := []string{
		// The Go qits-projects since qits-3398, under its own application.
		c1Env + "-qits-projects-goservice",
		c1Env + "-qits-deployments-goservice",
		// qits-certificates-goservice joined the seed stack with qits-3708 (replacing Java
		// qits-certificates).
		c1Env + "-qits-certificates-goservice",
		// qits-system joined on 2026-10-23 (qits-1547): its targets module commissions every
		// target's credentials with this client.
		c1Env + "-qits-system-go",
		// qits-workspaces joined on 2026-10-30 (qits-889): its deployments.yml declares
		// idp:client, and every peer call it makes carries a bearer minted from it. The Go service
		// since qits-3354, under its own application.
		c1Env + "-qits-workspaces-goservice",
		// qits-githost joined with the Go service (qits-3155), which refuses to start without it.
		c1Env + "-qits-githost-goservice",
		// The Go registry joined with qits-3560: it refuses to start without it.
		c1Env + "-qits-artifacts-goservice",
		// The Go event bus joined with qits-3707: it refuses to start without it.
		c1Env + "-qits-events-goservice",
	}
	for _, service := range byService {
		c1Contains(t, "the idp client of "+service, c1ServiceBlock(t, compose, service),
			"QITS_RESOURCE_IDP_URL: "+issuer, "QITS_RESOURCE_IDP_CLIENT_ID: "+service,
			"QITS_RESOURCE_IDP_CLIENT_SECRET: \"secret-"+service+"\"")
	}
	// The six are the model's six, so a seventh seed client cannot be added without this list
	// being wrong about it. nodes-control's is the one that is not in the stack: the phase
	// nodes-control starts that service (qits-5767).
	var clients []string
	for _, app := range model.SeedIdpClientApps {
		if app == model.NodesControl {
			continue
		}
		clients = append(clients, model.WireAlias(app, c1Env))
	}
	sort.Strings(clients)
	sorted := append([]string(nil), byService...)
	sort.Strings(sorted)
	if strings.Join(clients, ",") != strings.Join(sorted, ",") {
		t.Errorf("seed clients %v, want %v", clients, sorted)
	}
}

// No identity survives in the stack, under any spelling, and no switch beside one either. A named
// oidc client is five env lines of one identity the resource triple already carries, and a
// per-client idp key is the registry the idp holds in its own store now. qits-ci's client used to
// ship off and read QUARKUS_OIDC_CLIENT_CLIENT_ENABLED alone to turn it on; qits-711 made it
// resource-only and enabled by default, so that line is gone too and no QUARKUS_OIDC_CLIENT_*
// spelling may appear anywhere in the stack any more. Read off the KEYS rather than the text: the
// comments that explain both absences name them.
func TestComposeTemplateTheSeedStackNamesNoOidcClientAndNoIdpClientKey(t *testing.T) {
	for _, line := range c1Settings(c1Compose(t)) {
		if strings.Contains(line, "QUARKUS_OIDC_CLIENT_") || strings.Contains(line, "QITS_IDP_CLIENT_") {
			t.Errorf("a setting names a client: %s", line)
		}
	}
}

func TestComposeTemplateNoGeneratedAddressDialsAnApplicationByItsBareName(t *testing.T) {
	compose := c1Compose(t)
	for _, service := range c1Estate(t).Deploys() {
		bare := model.Application(service)
		for _, line := range c1Settings(compose) {
			if strings.Contains(line, "http://"+bare+":") {
				t.Errorf("a line dials %s by its bare name: %s", bare, line)
			}
		}
	}
}

// And the qualified address is really there — the positive half, one application at a time. The
// sweep above would pass on a file that dialled nobody at all; this names the address each one is
// actually reached at, so a token that silently rendered empty fails here rather than becoming a
// url with a hole in it.
//
// Four are not dialled from these files at all and are absent on purpose: qits-orchestrator and
// qits-system are reached by a person through the edge, qits-edge is the door rather than a peer
// behind it, and the idp's own address is asserted beside its issuer in
// TestComposeTemplateEverySeedServiceIsHandedItsOwnIdpClientAndTheIdpItsSeedPair.
func TestComposeTemplateEveryPlatformServiceIsDialledAtItsQualifiedAddress(t *testing.T) {
	compose := c1Compose(t)
	c1Contains(t, "compose", compose, "QITS_EVENTS_URL: http://"+c1Env+"-qits-events-goservice:8080")
	// The edge derives its own upstream host patterns in code now; this program states none of
	// them any more, in either generated file.
	c1NotContains(t, "compose", compose, "QITS_EDGE_APPS_")
}

// Every platform service in the SEED answers to both of its names, and without this the addresses
// above would resolve to nothing for the first half of a boot.
//
// The seed services are the only thing standing before qits-deployments has deployed anything, so
// the dual alias the deployer grants does not exist yet. A stack file cannot add an alias to the
// short networks: [...] form, so the choice of form IS the choice of whether a second name answers
// — see model.SeedNetworks.
func TestComposeTemplateEverySeedServiceAnswersToExactlyItsOwnName(t *testing.T) {
	compose := c1Compose(t)

	// A seed service's KEY is already the qualified address every consumer is configured with, so
	// none of them declares that name a second time. What a platform service used to declare was
	// exactly that: its key was the bare name while configuration had already moved to the
	// qualified one, so it answered to both through the seed window. One name now.
	for _, name := range model.Core {
		// model.SeedDeployOnly has no block in this file at all (qits-certificates,
		// qits-network-access): there is no alias line to find, and c1ServiceBlock refuses an
		// empty one.
		if model.SeedDeployOnly[name] {
			continue
		}
		// oci-postgresql's application is the private server's (qits-4323).
		alias := model.WireAlias(name, c1Env)
		for _, line := range c1Lines(c1ServiceBlock(t, compose, alias)) {
			if strings.TrimSpace(line) == "- "+alias {
				t.Errorf("%s declares its own name as an alias", name)
			}
		}
	}
	// No seed service is public any more: the edge, the one that was, is retired (qits-3273).
	c1NotContains(t, "compose", compose, "\n  "+c1Env+"-qits-edge:\n")
	c1Contains(t, "system", c1ServiceBlock(t, compose, c1Env+"-qits-system-go"),
		"networks: [qits-net, qits-private]")
}

// Every PRIVATE seed service joins qits-private beside qits-net, and the public two do not
// (qits-2811). The deployer puts a private successor on qits-private alone, so from the first seed
// deploy a twin on qits-net alone would lose it; on both, the twins still standing and the
// successors already deployed reach each other through the seed window — the shape of exposure:
// both (qits-2819). The one postgres server is on qits-private alone.
func TestComposeTemplateEveryPrivateSeedServiceIsOnBothNetworksAndThePublicOnesOnQitsNetAlone(t *testing.T) {
	compose := c1Compose(t)
	networksOf := func(block string) []string {
		var networks []string
		for _, line := range c1Lines(block) {
			if strings.HasPrefix(strings.TrimSpace(line), "networks:") {
				networks = append(networks, strings.TrimSpace(line))
			}
		}
		return networks
	}

	for _, name := range model.Core {
		// qits-certificates and qits-network-access have no block in this file at all
		// (model.SeedDeployOnly), and oci-postgresql names no server (qits-4323).
		if model.SeedDeployOnly[name] || name == "oci-postgresql" {
			continue
		}
		block := c1ServiceBlock(t, compose, model.WireAlias(name, c1Env))
		if name == model.Certificates {
			alias := "        aliases: [\"certificates.qits." + c1Domain + "\"]\n"
			c1Contains(t, name+"'s networks", block, "    networks:\n"+
				"      qits-net:\n"+alias+"      qits-private:\n"+alias)
			continue
		}
		want := "networks: [qits-net]"
		if model.PrivateExposure(name) {
			want = "networks: [qits-net, qits-private]"
		}
		if got := networksOf(block); len(got) != 1 || got[0] != want {
			t.Errorf("%s's networks: %v, want [%s]", name, got, want)
		}
	}
	if c1Index(c1ServiceKeys(compose), c1Env+"-qits-oci-postgresql") >= 0 {
		t.Error("a service is named after the database repository")
	}
	c1Contains(t, "deployments", c1ServiceBlock(t, compose, c1Env+"-qits-deployments-goservice"),
		"networks: [qits-net, qits-private]")
	// The private postgres (qits-3210) is on qits-private ALONE: no private server sits on
	// qits-net (owner ruling 2026-11-13).
	if got := networksOf(c1ServiceBlock(t, compose, c1Env+"-qits-oci-postgresql-private")); len(got) != 1 ||
		got[0] != "networks: [qits-private]" {
		t.Errorf("the private postgres' networks: %v", got)
	}
}

// The private postgres is the seed stack's one postgres (qits-3210, qits-4323): qits-database-oci's
// application, with its own cluster on the volume the deployer derives for it. The deployer finds a
// server through the swarm service under its alias, so without this block the first seed deploy
// has no server to provision on. No public server and no public volume is left.
func TestComposeTemplateThePrivatePostgresIsASeedServiceOnItsOwnVolume(t *testing.T) {
	compose := c1Compose(t)
	block := c1ServiceBlock(t, compose, c1Env+"-qits-oci-postgresql-private")

	c1Contains(t, "postgres", block, "image: qits/oci-postgresql:latest",
		"POSTGRES_PASSWORD: \"0123456789abcdef\"",
		"- qits-oci-postgresql-private-data:/var/lib/postgresql\n", "pg_isready -U postgres")
	c1NotContains(t, "postgres", block, "ports:", "- qits-oci-postgresql-data:")
	c1Contains(t, "compose", compose, "  qits-oci-postgresql-private-data:\n"+
		"    name: qits-oci-postgresql-private-data\n")
	c1NotContains(t, "compose", compose, "qits-oci-postgresql-data")
}

// c1JdbcLines is the QITS_RESOURCE_*_URL: jdbc: settings of a text, stripped.
func c1JdbcLines(text string) []string {
	var lines []string
	for _, line := range c1Lines(text) {
		stripped := strings.TrimSpace(line)
		if strings.HasPrefix(stripped, "QITS_RESOURCE_") && strings.Contains(stripped, "_URL: jdbc:") {
			lines = append(lines, stripped)
		}
	}
	return lines
}

// Every seed service dials its databases on the private server (qits-4323): there is no other.
func TestComposeTemplateEverySeedDatabaseIsDialledOnThePrivateServer(t *testing.T) {
	compose := c1Compose(t)
	for _, name := range model.Core {
		if model.SeedDeployOnly[name] || name == "oci-postgresql" {
			continue
		}
		hosts := map[string]bool{}
		for _, line := range c1JdbcLines(c1ServiceBlock(t, compose, model.WireAlias(name, c1Env))) {
			hosts[line[strings.Index(line, "//")+2:strings.LastIndex(line, ":")]] = true
		}
		for host := range hosts {
			if host != c1Env+"-qits-oci-postgresql-private" || len(hosts) != 1 {
				t.Errorf("the postgres %s dials: %v", name, hosts)
				break
			}
		}
	}
	c1NotContains(t, "compose", compose, "-qits-oci-postgresql:5432")
}

func TestComposeTemplateEverySeedServiceIsInTheStackUnderTheNameItsPeersDial(t *testing.T) {
	compose := c1Compose(t)

	// The service KEY is the name now: a stack ignores container_name, and what a peer resolves is
	// the service — under qits_<alias> and under the bare alias both. model.SeedDeployOnly are
	// Core's exceptions (qits-certificates, qits-2645; qits-network-access, qits-2830): neither has
	// a hand-started container for the deployer to adopt, so there is nothing here to look for.
	var want []string
	for _, name := range model.SeedStack {
		if model.SeedDeployOnly[name] {
			continue
		}
		c1Contains(t, "compose", compose, "\n  "+model.WireAlias(name, c1Env)+":\n")
		want = append(want, model.WireAlias(name, c1Env))
	}
	// THE SEED IS EXACTLY CORE LESS SEED_DEPLOY_ONLY, and the negative half is the rule rather than
	// a list of names. qits-orchestrator, qits-maintenance and qits-system are deployed through the
	// pipeline like every other ordinary application: nothing calls them during the seed window, so
	// nothing waits on them — and a seed block for one of them would be a service standing beside
	// its own deployed container, which no `depends_on` and no rerun ever recovers from. The
	// private postgres (qits-3210) is SEED_STACK's one addition to CORE.
	got := c1ServiceKeys(compose)
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("the services %v, want %v", got, want)
	}
	// One component replaced both: neither ancestor is in the seed any more. And no seed carries a
	// pre-rename name, which nothing would resolve.
	c1NotContains(t, "compose", compose, "\n  qits-cd:\n", "\n  qits-serviceregistry:\n",
		"\n  qits-idp:\n", "\n  qits-platform-deployments:\n",
		// The byte-plane split retired this one: the store is an environment service, so a seed
		// under the bare name is a service nothing on this platform dials.
		"\n  qits-platform-artifacts:\n")
}

// A project slug sits where the edge reads a tier AND where it reads an app, so both are reserved.
// Position 1 of <app>.<project>.<env>.<domain> is the label <app>.<env>.<domain> spells its
// environment at, and the edge asks "is this an environment" before it asks "is this a project" —
// a project called after this platform's environment would be read as that environment, over an
// apex that is not the apex. Position 0 is the app label, matched before any project is read, so a
// project called registry simply never reaches its own name.
func TestComposeTemplateQitsProjectsIsToldWhichSlugsAreReserved(t *testing.T) {
	reserved := model.ReservedSlugs(c1Env, c1Estate(t).Deploys())
	projects := c1ServiceBlock(t, c1Compose(t), c1Env+"-qits-projects-goservice")

	if !strings.HasPrefix(reserved, c1Env+",") {
		t.Errorf("reserved slugs %q do not start with the environment", reserved)
	}
	c1Contains(t, "reserved", reserved, ",registry,", ",githost,")
	c1Contains(t, "projects", projects, "QITS_PROJECTS_RESERVED_SLUGS: "+reserved)
}

// The extra SANs reach the seed qits-certificates as one generic key (qits-3273) — and the deployed
// one as the same key in the deployer's settings (see DeploymentSettings). It derives the wildcards
// itself, so this key is for a name at some other shape.
func TestComposeTemplateTheExtraSansReachQitsCertificatesAsAdditionalCertificateNames(t *testing.T) {
	values := c1TokensWithSans(t, c1Domain, []string{"status.support." + c1Domain, "legacy.acme." + c1Domain})
	certificates := c1ServiceBlock(t, ComposeTemplate(values), c1Env+"-qits-certificates-goservice")
	c1Contains(t, "certificates", certificates, "QITS_CERTIFICATES_ACME_ADDITIONAL_NAMES: status.support."+
		c1Domain+",legacy.acme."+c1Domain)
}

// No extra names spells no key at all. An empty list and an absent one are the same answer, and a
// key holding nothing is a line for the next reader to wonder about.
func TestComposeTemplateNoExtraSansSpellsNoKey(t *testing.T) {
	c1NotContains(t, "compose", ComposeTemplate(c1TokensFor(t, c1Domain)), "ADDITIONAL_NAMES")
}

// The seed deployer reads the certificate over TLS, at the name it covers (qits-4836).
// qits-certificates answers its key routes 404 without TLS, and the deployer then deployed every
// service without a certificate and said so only in its log. It derives the public name itself, so
// this file spells no address, and the seed service answers that name on both networks.
func TestComposeTemplateTheSeedDeployerReadsTheCertificateAtItsPublicNameOverTls(t *testing.T) {
	compose := c1Compose(t)
	c1NotContains(t, "compose", compose, "QITS_DEPLOYMENTS_CERTIFICATES_URL:",
		"/certificates/api/public-certificate")
	c1Contains(t, "deployments", c1ServiceBlock(t, compose, c1Env+"-qits-deployments-goservice"),
		"QITS_DOMAIN: "+c1Domain)
	c1Contains(t, "certificates", c1ServiceBlock(t, compose, c1Env+"-qits-certificates-goservice"),
		"aliases: [\"certificates.qits."+c1Domain+"\"]")
}

// qits-certificates is the seed stack's writer and the registry serves what it writes (qits-3273):
// the CA on the deployer's own volume name, the export on the seed TLS volume (read-write for the
// writer, read-only for the registry), and the gate's idp by its alias.
func TestComposeTemplateTheSeedRegistryServesWhatQitsCertificatesWrites(t *testing.T) {
	compose := c1Compose(t)
	certificates := c1ServiceBlock(t, compose, c1Env+"-qits-certificates-goservice")
	artifacts := c1ServiceBlock(t, compose, c1Env+"-qits-artifacts-goservice")

	c1Contains(t, "certificates", certificates, "image: qits/certificates-goservice:latest",
		"QITS_CERTIFICATES_ACME_WRITER: \"true\"", "QITS_CERTIFICATES_ACME_EXPORT_DIR: /work/seed-tls",
		"- qits-certificates-seed-tls:/work/seed-tls\n",
		"QITS_RESOURCE_DB_URL: jdbc:postgresql://prod-qits-oci-postgresql-private:5432/qits_certificates_goservice",
		"QITS_RESOURCE_IDP_URL: ")
	// The Go registry (qits-3560) finds its idp through the resource triple, by its alias.
	c1Contains(t, "artifacts", artifacts, "- qits-certificates-seed-tls:/run/qits/seed-tls:ro",
		"QITS_TLS_CERT_FILE: /run/qits/seed-tls/current/tls.crt", "QITS_SERVED_HOSTS: registry.qits.",
		"QITS_RESOURCE_IDP_URL: http://"+c1Env+"-qits-idp-goservice:8080/idp")
	c1Contains(t, "compose", compose, "\n  qits-certificates-ca:\n    name: qits-certificates-ca\n",
		"\n  qits-certificates-seed-tls:\n    name: qits-certificates-seed-tls\n")
}

// The byte plane publishes nothing but the registry's 443. Three host ports went with
// unify-ingress. Since qits-3273 the seed registry serves registry.qits.<domain> on 443 itself,
// with direct ingress (every method gated), until its seed deploy removes it; nothing else of the
// byte plane publishes, and no plain port does.
func TestComposeTemplateTheByteplanePublishesNoHostPortAnywhere(t *testing.T) {
	compose := c1Compose(t)
	for _, service := range []string{c1Env + "-qits-githost-goservice"} {
		c1NotContains(t, "ports of "+service, c1ServiceBlock(t, compose, service), "ports:")
	}
	artifacts := c1ServiceBlock(t, compose, c1Env+"-qits-artifacts-goservice")
	c1Contains(t, "artifacts", artifacts, "ports:", "published: 443", "QITS_TLS_CERT_FILE: ")
	c1NotContains(t, "artifacts", artifacts, "published: 8080")
	c1NotContains(t, "compose", compose, "published: 8081", "published: 8082", "published: 8083")
}

// The deployer and the bus carry a tier in their IDENTITY as well as their ADDRESS now, and this is
// where the halves that used to be held apart came back together.
//
// Both moved to the platform plane on 2026-08-17, and the retirement ran from the address side
// first: a platform service was given the <env>-<app> alias BESIDE its bare name, so both
// spellings resolved and a dialer could move without an estate-wide flag day. What stayed bare
// through that window was the pair of things compared rather than resolved — the seed stack's
// service key and the idp client id, which name a row every deployed peer already holds a
// credential for. Qualifying those mid-window would not have renamed a client, it would have minted
// a second one beside the live row: the silent-401 class.
//
// The window is closed. The bare alias resolves nowhere, so keeping an identity on it bought
// nothing and cost a seed service that answered to a name no consumer was configured with.
func TestComposeTemplateTheDeployerAndTheBusCarryTheTierInIdentityAndAddressAlike(t *testing.T) {
	compose := c1Compose(t)

	// The seed service key IS the qualified address, and it is also the client id.
	c1Contains(t, "compose", compose, "\n  "+c1Env+"-qits-deployments-goservice:\n",
		"\n  "+c1Env+"-qits-events-goservice:\n")
	c1NotContains(t, "compose", compose, "\n  qits-deployments:\n", "\n  "+c1Env+"-qits-deployments:\n",
		"\n  qits-events:\n", "\n  "+c1Env+"-qits-events:\n")
	// So neither declares an alias beside it. The long networks: form existed to make the
	// qualified name resolve during the seed window, before any deployer could grant it.
	c1Contains(t, "deployments", c1ServiceBlock(t, compose, c1Env+"-qits-deployments-goservice"),
		"networks: [qits-net, qits-private]",
		// And its idp client id is the same alias, on the seed stack where the credential is
		// spelled at all. The deployer's settings spell no identity for anybody.
		"QITS_RESOURCE_IDP_CLIENT_ID: "+c1Env+"-qits-deployments-goservice")
	c1Contains(t, "events", c1ServiceBlock(t, compose, c1Env+"-qits-events-goservice"),
		"networks: [qits-net, qits-private]")
}

// THE DEPLOYER IS TOLD WHICH TIER IT BELONGS TO, and it is the one that was not.
//
// This is the inverse of the assertion it replaces, and the inversion is the fix. The deployer
// records a resource row per application under the environment this variable names,
// orElse(null). While there was a platform plane its own rows were keyed by that null — which the
// unique index treats as ONE value however many applications share it — so handing it a tier
// recorded rows its own first self-deploy would not find: it took the reconcile arm and rotated the
// database passwords this bootstrap had issued, mid-boot. Withholding the line was the guard.
//
// There is no platform target left for a row to be keyed null under, so the guard has nothing to
// protect and withholding the line is now the dangerous half: an application with no tier IS the
// null-keyed case.
//
// Scoped to the seed deployer on purpose. Every deployed application learns its tier from the
// deployer at deploy time rather than from a line in this file.
func TestComposeTemplateTheDeployerIsToldWhichTierItBelongsTo(t *testing.T) {
	compose := c1Compose(t)
	c1Contains(t, "deployments", c1ServiceBlock(t, compose, c1Env+"-qits-deployments-goservice"),
		"QITS_ENVIRONMENT: "+c1Env)
	// THE FRAGMENT IS NEVER EMPTY NOW, and the deployer is the proof: it was the one application
	// whose TIER_ENV rendered "" — the guard against a null-keyed resource row — and there is no
	// plane left for such a row to hang off.
	e := c1Estate(t)
	tokens := model.ModelTokenMap(c1Env, e.Repos(), e.Deploys())
	for _, key := range []string{"TIER_ENV_DEPLOYMENTS_GOSERVICE", "TIER_ENV_SYSTEM"} {
		if !strings.HasSuffix(tokens[key], "      QITS_ENVIRONMENT: prod") {
			t.Errorf("%s = %q", key, tokens[key])
		}
	}
	// No fragment leaves a blank line or an orphan comment where it renders.
	c1NotContains(t, "compose", compose, "\n\n\n")
}

func TestComposeTemplateTheDeployerCarriesItsDatabaseItsConfigVolumeAndTheSocket(t *testing.T) {
	compose := c1Compose(t)
	block := c1ServiceBlock(t, compose, c1Env+"-qits-deployments-goservice")

	c1Contains(t, "compose", compose, "image: qits/deployments-goservice:latest")
	c1NotContains(t, "compose", compose, "image: qits/deployments:latest")
	c1Contains(t, "deployments", block,
		// Adopter #1 of the generic resource contract: its own store arrives as the same triple
		// it hands every application that declares one.
		"QITS_RESOURCE_DB_URL: jdbc:postgresql://prod-qits-oci-postgresql-private:5432/qits_deployments",
		"QITS_RESOURCE_DB_USERNAME: qits_deployments",
		"QITS_RESOURCE_DB_PASSWORD: \"fedcba9876543210\"",
		// Two stores: its own, and the outbox of the Go eventstream library.
		"QITS_RESOURCE_EVENTSTREAM_URL: jdbc:postgresql://prod-qits-oci-postgresql-private:5432/qits_deployments_go_eventstream",
		"QITS_RESOURCE_EVENTSTREAM_USERNAME: qits_deployments_go_eventstream",
		"QITS_RESOURCE_EVENTSTREAM_PASSWORD: \"1111222233334444\"",
		// The bus, at its wire alias — bare since the bus moved plane, and stated anyway because
		// this service SUBSCRIBES: a BuildSuccessful never received deploys nothing.
		"QITS_EVENTS_URL: http://prod-qits-events-goservice:8080",
		// AND ITS TIER, which this block deliberately withheld while the deployer was on the
		// platform plane: its resource rows were keyed by the absence of it. See
		// TestComposeTemplateTheDeployerIsToldWhichTierItBelongsTo for why the absence stopped
		// being a guard.
		"QITS_ENVIRONMENT: "+c1Env,
		// What makes it a provisioner rather than only a consumer.
		"QITS_PLATFORM_DEPLOYMENTS_POSTGRES_ADMIN_PASSWORD: \"0123456789abcdef\"",
		"- /var/run/docker.sock:/var/run/docker.sock")
	// The H2 file store and the volume that held it are gone together. The config volume and its
	// DOCKER_CONFIG mount are gone (qits-2266): the deployer writes its own docker config.json
	// under /tmp/qits-docker from its idp client at boot. Go service: no Quarkus OIDC variables;
	// uses the IDP resource triple instead.
	c1NotContains(t, "deployments", block, "QUARKUS_DATASOURCE_PLATFORMDEPLOYMENTS_JDBC_URL",
		"- qits-deployments-data:/data", "qits-deployments-config", "/work/config", "DOCKER_CONFIG",
		"QITS_AUTH_MACHINE_", "QUARKUS_OIDC_")
	c1NotContains(t, "compose", compose, "qits-deployments-data:\n")
}

// NO SERVICE IS TOLD WHICH AUDIENCE TO VALIDATE ANY MORE, and that is one line per service removed
// rather than a gate weakened. Every image ships quarkus.oidc.token.audience=qits-platform as one
// literal name, and the idp puts that name on every token it mints, so a bearer is accepted without
// the stack file naming an audience. There is no per-service name left for an env line to say.
//
// What stays is the GATE — whether a bearer is demanded at all — and the ISSUER, which is one
// address per platform rather than one per service.
func TestComposeTemplateNoServiceIsToldAnAudience(t *testing.T) {
	compose := c1Compose(t)
	// The KEYS rather than the text: the comments that explain the absence name the variable, and
	// a comment is not a setting.
	for _, line := range c1Settings(compose) {
		if strings.Contains(line, "QITS_AUTH_MACHINE_AUDIENCE") {
			t.Errorf("a setting names an audience: %s", line)
		}
	}
	c1Contains(t, "system", c1ServiceBlock(t, compose, c1Env+"-qits-system-go"),
		"QITS_AUTH_MACHINE_REQUIRED: \"true\"")
}

// What the Go qits-system reads, and nothing of the Java one (qits-4784): the issuer is where its
// idp triple points, the glances image is its own pin, and it samples every service container's
// memory from the host's cgroup tree.
func TestComposeTemplateTheSeedSystemIsTheGoServiceWithWhatItReads(t *testing.T) {
	block := c1ServiceBlock(t, c1Compose(t), c1Env+"-qits-system-go")
	for _, line := range c1Settings(block) {
		if strings.Contains(line, "QUARKUS_") || strings.Contains(line, "QITS_SYSTEM_GLANCES_IMAGE_VERSION") {
			t.Errorf("the Go qits-system is told a Java setting: %s", line)
		}
	}
	c1Contains(t, "system", block, "QITS_RESOURCE_IDP_URL: http://prod-qits-idp-goservice:8080/idp",
		"QITS_RESOURCE_IDP_CLIENT_ID: prod-qits-system-go", "QITS_ENVIRONMENT: prod",
		"QITS_DOMAIN: "+c1Domain, "- /var/run/docker.sock:/var/run/docker.sock",
		"- /sys/fs/cgroup:/qits/host-cgroup:ro")
}

// What the Go idp needs while no platform name resolves (qits-4785): the bus and its own endpoints
// at their aliases, for its discovery document sends every seed service to the signing keys, and
// its tier, which names the clients it lets exchange and mint.
func TestComposeTemplateTheSeedIdpIsTheGoServiceReachedAtItsAlias(t *testing.T) {
	block := c1ServiceBlock(t, c1Compose(t), c1Env+"-qits-idp-goservice")
	c1Contains(t, "idp", block, "QITS_IDP_ENDPOINT_BASE: http://prod-qits-idp-goservice:8080/idp",
		"QITS_EVENTS_URL: http://prod-qits-events-goservice:8080", "QITS_ENVIRONMENT: prod",
		"QITS_DOMAIN: "+c1Domain)
	c1NotContains(t, "idp", block, "QITS_RESOURCE_IDP_CLIENT")
}

// The seed deployer is pointed at no configuration service: qits-configuration is retired
// (qits-1396), and the deployer reads its own settings store. A seed deployer holding the old url
// would refuse every deployment it could not resolve through a service nobody deploys.
func TestComposeTemplateTheSeedDeployerIsPointedAtNoConfigurationService(t *testing.T) {
	c1NotContains(t, "deployments", c1ServiceBlock(t, c1Compose(t), c1Env+"-qits-deployments-goservice"),
		"QITS_PLATFORM_DEPLOYMENTS_EXTRAS_URL", "QUARKUS_OIDC_CLIENT_CONFIGURATION_")
}

// THE BYTE PLANE, in the seed stack. Three services where there was one, each with its own store
// and none with a door of its own — the edge is the door for all three — and the split runs through
// every client's configuration, which is what the rest of this file checks one consumer at a time.
//
// All three stores are a DATABASE now, so all three services are pinned to the same shape: no
// volumes: key and no blobs directory anywhere. The negative is asserted per service rather than
// once over the file, because a mount that came back would come back under one name.
func TestComposeTemplateTheByteplaneIsThreeServicesWithThreeStoresAndThreeDoors(t *testing.T) {
	compose := c1Compose(t)
	artifacts := c1ServiceBlock(t, compose, c1Env+"-qits-artifacts-goservice")
	githost := c1ServiceBlock(t, compose, c1Env+"-qits-githost-goservice")

	// The hosted store: the Go registry since qits-3560. Its seed twin serves 443 itself
	// (qits-3273). Its database holds metadata, the eventstream library has its own, and the
	// bytes are files on the volume its successor mounts too, beside the seed TLS volume.
	c1Contains(t, "compose", compose, "image: qits/artifacts-goservice:latest")
	c1NotContains(t, "compose", compose, "image: qits/artifacts:latest")
	c1Contains(t, "artifacts", artifacts, "published: 443",
		"QITS_RESOURCE_DB_URL: jdbc:postgresql://prod-qits-oci-postgresql-private:5432/qits_artifacts_goservice",
		"QITS_RESOURCE_DB_USERNAME: qits_artifacts_goservice",
		"QITS_RESOURCE_DB_PASSWORD: \"cafecafecafecafe\"",
		"QITS_RESOURCE_EVENTSTREAM_URL: jdbc:postgresql://prod-qits-oci-postgresql-private:5432/qits_artifacts_goservice_eventstream",
		"QITS_RESOURCE_EVENTSTREAM_PASSWORD: \"efacefacefacefac\"",
		// Nothing to copy from on a fresh platform.
		"QITS_ARTIFACTS_JAVA_ORIGIN: \"off\"",
		"QITS_EVENTS_URL: http://prod-qits-events-goservice:8080",
		"QITS_ENVIRONMENT: prod",
		"volumes:\n      - qits-artifacts-goservice-data:/data\n"+
			"      - qits-certificates-seed-tls:/run/qits/seed-tls:ro\n")
	// The git host left, and every knob it owned left with it.
	c1NotContains(t, "artifacts", artifacts, "QUARKUS_DATASOURCE_ARTIFACTS_JDBC_URL",
		"QITS_ARTIFACTS_BLOBS_DIR", "QITS_REPOSITORIES_GIT_", "QITS_CI_INTAKE_URL")

	// The git host: two databases, because the outbox is a lineage of its own, and the
	// repositories on a volume — the Go service keeps them as bare repositories on disk
	// (qits-3155), on the volume its successor mounts too.
	c1Contains(t, "compose", compose, "image: qits/githost-goservice:latest")
	c1Contains(t, "githost", githost,
		"QITS_RESOURCE_DB_URL: jdbc:postgresql://prod-qits-oci-postgresql-private:5432/qits_githost_goservice",
		"QITS_RESOURCE_EVENTSTREAM_URL: jdbc:postgresql://prod-qits-oci-postgresql-private:5432/qits_githost_goservice_eventstream",
		"QITS_GITHOST_DATA_DIR: /data", "- qits-githost-goservice-data:/data",
		// A push is a durable event now, not an HTTP call to two consumers.
		"QITS_EVENTS_URL: http://prod-qits-events-goservice:8080",
		"QITS_REPOSITORIES_GIT_PUSH_TOKEN: \"local-dev\"",
		"QITS_REPOSITORIES_GIT_PROTECT_DEFAULT_BRANCH: \"true\"")
	// The git host keeps the name table itself now; no variable spells a resolver.
	c1NotContains(t, "githost", githost, "ports:", "QITS_ARTIFACTS_BLOBS_DIR", "QITS_CI_INTAKE_URL",
		"QITS_PROJECTS_")
}

// THE PULLERS HOLD A CREDENTIAL, and each holds its OWN. The deployer and qits-system both shell
// docker pull, and since the flip a pull is authenticated with a client id and a secret out of a
// config.json. A borrowed identity would make a refused pull unattributable, so each is handed its
// own — as the resource triple, on its own seed block, and nowhere in the deployer's settings: the
// deployer injects the same registry row into every successor.
func TestComposeTemplateThePullersAreHandedTheirOwnCredentialOnTheSeed(t *testing.T) {
	compose := c1Compose(t)
	c1Contains(t, "deployments", c1ServiceBlock(t, compose, c1Env+"-qits-deployments-goservice"),
		"QITS_RESOURCE_IDP_CLIENT_ID: "+c1Env+"-qits-deployments-goservice",
		"QITS_RESOURCE_IDP_CLIENT_SECRET: \"secret-"+c1Env+"-qits-deployments-goservice\"")
	c1Contains(t, "system", c1ServiceBlock(t, compose, c1Env+"-qits-system-go"),
		"QITS_RESOURCE_IDP_CLIENT_ID: prod-qits-system-go",
		"QITS_RESOURCE_IDP_CLIENT_SECRET: \"secret-prod-qits-system-go\"")
}

// NOT ONE COMPOSED HOSTNAME IS HANDED TO A SERVICE, and this is the assertion that says so. These
// seven keys were the fan-out: the edge's canonical origin and return-host list, the idp's
// canonical origin, return-host list and cookie domain, its rp id and its ceremony origins — seven
// spellings of the ONE stated domain, composed here and written into two generated files where each
// could go stale on its own. The edge's list and the idp's did exactly that, and sign-in broke on
// the live platform.
//
// The comments are excluded rather than the keys quoted loosely: this file still EXPLAINS the
// retirement at each site, and a test that could not tell a paragraph from a setting would go red
// on the explanation.
func TestComposeTemplateNoServiceIsHandedAHostnameComposedFromTheDomain(t *testing.T) {
	retired := []string{
		"QITS_EDGE_SESSIONS_CANONICAL_ORIGIN", "QITS_EDGE_SESSIONS_BROWSER_HOSTS",
		"QITS_IDP_BROWSER_SSO_CANONICAL_ORIGIN", "QITS_IDP_BROWSER_SSO_BROWSER_HOSTS",
		"QITS_IDP_BROWSER_SSO_COOKIE_DOMAIN",
		"QITS_IDP_WEBAUTHN_RP_ID", "QITS_IDP_WEBAUTHN_ORIGINS",
		// The edge's ACME domain went with them: it is the stated domain a second time, and the
		// edge reads the one QITS_DOMAIN the deployer injects.
		"QITS_EDGE_ACME_DOMAIN",
	}
	for _, line := range c1Settings(c1Compose(t)) {
		for _, key := range retired {
			if strings.Contains(line, key) {
				t.Errorf("a setting names %s: %s", key, line)
			}
		}
	}
}

// ONE VARIABLE, TWO WRITERS — and the seed stack is the half this file owns. qits-deployments
// writes QITS_DOMAIN into every container IT deploys. The seed stack is where qits-deployments is
// not the deployer, this program is, so every seed service the bootstrap starts is told by the
// bootstrap.
//
// The seed edge is the provable break and the reason this is a sweep rather than a line.
// qits.edge.domain defaults to localhost, so a seed edge told nothing does not fail loudly — it
// believes the domain is localhost, reads every name it serves one tier out and orders a
// certificate for nothing. The seed idp has the same default. Asserting the SWEEP rather than those
// two is the point: a service that starts deriving from the domain tomorrow must need no edit here,
// which is exactly why the deployer writes it for every container too.
//
// The upstream postgres is the one exclusion, and it is not a special case — it is not a qits
// application, which is the same reason it carries no observability url and no tier.
func TestComposeTemplateEverySeedServiceIsToldTheDomainTheBootstrapStartsItWith(t *testing.T) {
	domain := ComposeTemplate(c1TokensFor(t, c1Domain))

	// THE SWEEP: every seed service the file starts, discovered rather than listed, minus the
	// upstream postgres. A hand-picked pair would still pass while the next reader of the domain
	// silently got nothing.
	var qitsServices []string
	for _, service := range c1ServiceKeys(domain) {
		if !strings.HasSuffix(service, "-qits-oci-postgresql-private") {
			qitsServices = append(qitsServices, service)
		}
	}
	if len(qitsServices) == 0 {
		t.Fatal("no seed service")
	}
	for _, service := range qitsServices {
		c1Contains(t, "seed service "+service, c1ServiceBlock(t, domain, service), "QITS_DOMAIN: "+c1Domain)
	}
	// Exactly one line per service and not one more, so a stray second copy is a failure.
	count := 0
	for _, line := range c1Settings(domain) {
		if strings.Contains(line, "QITS_DOMAIN: ") {
			count++
		}
	}
	if count != len(qitsServices) {
		t.Errorf("%d QITS_DOMAIN settings for %d services", count, len(qitsServices))
	}
	// qits-certificates and the idp by name as well: both derive names from it, and a sweep that
	// silently covered neither would still pass the count above.
	c1Contains(t, "certificates", c1ServiceBlock(t, domain, c1Env+"-qits-certificates-goservice"), "QITS_DOMAIN: "+c1Domain)
	c1Contains(t, "idp", c1ServiceBlock(t, domain, c1Env+"-qits-idp-goservice"), "QITS_DOMAIN: "+c1Domain)
	// And NOT the upstream postgres image, which is no qits application.
	c1NotContains(t, "postgres", c1ServiceBlock(t, domain, c1Env+"-qits-oci-postgresql-private"), "QITS_DOMAIN")
}

// NO PULLER IS GIVEN A DOCKER CONFIG VOLUME ANY MORE (qits-2266). Each of the pullers — the
// deployer and qits-system — writes its own config.json under /tmp/qits-docker at boot, from the
// QITS_RESOURCE_IDP_CLIENT_ID/_SECRET pair the seed stack already hands it, so there is no
// DOCKER_CONFIG line, no qits-*-config mount and no such volume declared at all.
func TestComposeTemplateNoPullerIsGivenADockerConfigVolume(t *testing.T) {
	compose := c1Compose(t)
	deployer := c1ServiceBlock(t, compose, c1Env+"-qits-deployments-goservice")
	system := c1ServiceBlock(t, compose, c1Env+"-qits-system-go")

	c1NotContains(t, "deployments", deployer, "DOCKER_CONFIG", "qits-deployments-config")
	// The socket stays.
	c1NotContains(t, "system", system, "DOCKER_CONFIG", "qits-system-config")
	c1Contains(t, "system", system, "- /var/run/docker.sock:/var/run/docker.sock")
	// No volume declaration for any of them, anywhere in the file.
	c1NotContains(t, "compose", compose, "qits-deployments-config:", "qits-containers-config:",
		"qits-system-config:", "/work/config")
}

// THE LANDING PAGE STAYS BEHIND THE LOGIN WALL, by the owner's decision on ticket qits-374. An
// earlier change carved out an anonymous-read exemption for it; that decision was reversed, so
// QITS_EDGE_AUTH_ANONYMOUS_READ_APPS is gone from the seed stack, and the deployer's settings carry
// it nowhere. No key means no list means every name this edge serves needs a bearer on every
// method, reads included — the byte plane stays closed exactly as before, and now so does the
// landing page.
//
// This test is what stops either being reopened by an edit to the template. It asserts the key is
// ABSENT from the stack file — not merely that its value is not landing, registry or mirror, but
// that the key does not appear at all — asked of the KEY lines rather than of the file whole, so a
// comment mentioning the key does not trip it. Beside it stands the flip of 2026-08-14's other
// surviving value, kept exactly as it was: the deployer told to authenticate its pulls. ci's own
// half of that flip, the docker-auth-hosts list a step logged in with, is retired with the internal
// step-address plane (qits-515) — a step now logs in with its per-run commissioned credential
// instead.
func TestComposeTemplateNothingIsAnonymousAndTheBytePlaneStaysClosed(t *testing.T) {
	compose := c1Compose(t)
	key := "QITS_EDGE_AUTH_ANONYMOUS_READ_APPS"

	// No declaration, and in particular no KEY LINE — never a comment — names the key with any of
	// the three labels the flip and the landing exemption ever touched.
	for _, line := range c1Lines(compose) {
		if strings.HasPrefix(strings.TrimSpace(line), key+":") {
			t.Errorf("a seed edge anonymous-read declaration: %s", line)
		}
	}
	// The deployer authenticates its own pull AND serialises the credential into every service spec
	// it creates. Spelled in the seed too: that deployer pulls before any setting exists.
	c1Contains(t, "deployments", c1ServiceBlock(t, compose, c1Env+"-qits-deployments-goservice"),
		"QITS_PLATFORM_DEPLOYMENTS_REGISTRY_AUTH: \"true\"")
	c1NotContains(t, "compose", compose, "QITS_CI_DOCKER_AUTH_HOSTS")
}

// Every git address is qits-githost's, and none of them carries /artifacts. The git host is a
// service of its own since the byte-plane split, so a value still pointing at the store is a clone
// of nothing.
func TestComposeTemplateEveryGitAddressIsTheGitHostsOwn(t *testing.T) {
	compose := c1Compose(t)
	host := "http://prod-qits-githost-goservice:8080"

	// qits-ci's QITS_CI_GIT_HOST_URL left with its block (qits-4058).
	c1NotContains(t, "compose", compose, "QITS_CI_GIT_HOST_URL", "QITS_CI_CONTAINER_GIT_URL")
	workspaces := c1ServiceBlock(t, compose, c1Env+"-qits-workspaces-goservice")
	c1Contains(t, "workspaces", workspaces, "QITS_GITHOST_URL: "+host)
	c1NotContains(t, "workspaces", workspaces, "QITS_GITHOST_AUDIENCE")
	c1Contains(t, "compose", compose, "QITS_PLATFORM_DEPLOYMENTS_GIT_HOST_URL: "+host)
}

// The deployer's own settings are env on the seed service. What its successor needs beyond its
// image's defaults is in its settings store rows (see DeploymentSettings).
func TestComposeTemplateTheDeployersOwnSettingsAreEnvOnTheSeedService(t *testing.T) {
	deployer := c1ServiceBlock(t, c1Compose(t), c1Env+"-qits-deployments-goservice")
	c1Contains(t, "deployments", deployer,
		"QITS_PLATFORM_DEPLOYMENTS_GIT_HOST_URL: http://prod-qits-githost-goservice:8080",
		"QITS_PLATFORM_DEPLOYMENTS_REGISTRY_AUTH: \"true\"")
	// The retired flip's two stay off it: qits-configuration is deployed by nobody.
	c1NotContains(t, "deployments", deployer, "QITS_PLATFORM_DEPLOYMENTS_EXTRAS_URL",
		"QUARKUS_OIDC_CLIENT_CONFIGURATION_")
}

func TestComposeTemplateTheGeneratedSeedContainsNoGatewayRouteTable(t *testing.T) {
	c1NotContains(t, "compose", c1Compose(t), "\n  "+c1Env+"-qits-gateway:\n", "QITS_GATEWAY_PROXY_HOSTS")
}

// The bus is a seed service. Every green build of a bootstrap travels it, so it has to answer
// before the first deployment rather than at its own place in the deploy train — which is six
// deployables later. Its container name is its wire alias, which is both what ci and the deployer
// dial and what the deployer searches for when it adopts this container's successor.
func TestComposeTemplateTheBusIsInTheSeedAndIsHandedItsDatabase(t *testing.T) {
	compose := c1Compose(t)
	block := c1ServiceBlock(t, compose, c1Env+"-qits-events-goservice")

	c1Contains(t, "compose", compose, "image: qits/events-goservice:latest")
	c1NotContains(t, "compose", compose, "image: qits/events:latest")
	// The deployer's own default derivation of the database name, so the row it registers on the
	// first pipeline deployment is the row the bootstrap created.
	c1Contains(t, "events", block,
		"QITS_RESOURCE_DB_URL: jdbc:postgresql://prod-qits-oci-postgresql-private:5432/qits_events_goservice",
		"QITS_RESOURCE_DB_USERNAME: qits_events_goservice",
		"QITS_RESOURCE_DB_PASSWORD: \"bbbbccccddddeeee\"",
		"QITS_RESOURCE_IDP_CLIENT_ID: prod-qits-events-goservice",
		"QITS_ENVIRONMENT: prod")
	c1NotContains(t, "events", block, "volumes:", "QITS_AUTH_MACHINE_", "QUARKUS_OIDC_")
}

// The container orchestrator is no seed service any more (qits-4264): nothing calls it, so the
// stack neither starts it nor provisions its stores or its client.
func TestComposeTemplateTheRetiredContainerOrchestratorHasNoBlockInTheSeed(t *testing.T) {
	c1NotContains(t, "compose", c1Compose(t), "-qits-containers:", "qits/containers:latest",
		"qits_containers", "CONTAINERS_PASSWORD", "ALIAS_CONTAINERS", "IDP_CLIENT_SECRET_CONTAINERS")
}

// Nothing is told where a release lands any more, because a release lands on no branch.
// qits-workspaces used to be handed QITS_WORKSPACES_RELEASE_ENTRY_BRANCH so its release door could
// fast-forward this environment's deploy ref after writing the release commit. The door left that
// service, the ref is retired, and the key is unread by the image — so spelling it would configure
// nothing while surviving every self-deploy, which is exactly how a dead key outlives the thing it
// configured.
func TestComposeTemplateNoApplicationIsToldAnEntryBranch(t *testing.T) {
	for _, line := range c1Settings(c1Compose(t)) {
		if strings.Contains(line, "environment/") {
			t.Errorf("a setting names an entry branch: %s", line)
		}
	}
}

// NOTHING RELEASES DURING THE SEED WINDOW, so the seed drives no release. The release executor's
// four addresses and its three named clients are the DEPLOYED qits-projects' — the pair that lets
// it tag through the git host and cancel the ci runs it supersedes, and two more that switch
// nothing on: the maintenance url enriches an announcement with the repositories downstream of the
// one being released, and the workspaces url resolves the workspace that stood on the branch a
// release consumed. Both are best-effort by construction — unset, unreachable, refused or 404 and
// the release lands anyway, saying so in a WARN — so a platform without either releases exactly as
// well.
//
// The seed carries none of it.
//
// The workspaces url is the one address here that ships LOOKING set — the image's own default is
// http://qits-workspaces:8080, a bare name no tiered estate answers to — so its bare form is an
// absence worth stating beside the seed's. The pair above ship unset instead and say so by refusing
// to release.
func TestComposeTemplateTheSeedProjectsServiceDrivesNoRelease(t *testing.T) {
	seeded := c1ServiceBlock(t, c1Compose(t), c1Env+"-qits-projects-goservice")
	// The Go service (qits-3398) is not told where qits-release is: the seed has none.
	c1NotContains(t, "projects", seeded, "QITS_PROJECTS_RELEASE_URL", "RELEASE_REQUESTS_GITHOST_URL",
		"RELEASE_REQUESTS_CI_URL", "RELEASE_REQUESTS_MAINTENANCE_URL", "RELEASE_REQUESTS_WORKSPACES_URL",
		"QUARKUS_OIDC_CLIENT_CI_", "QUARKUS_OIDC_CLIENT_MAINTENANCE_", "QUARKUS_OIDC_CLIENT_WORKSPACES_")
}

// WHAT IS PUBLISHED, AND IT IS ONE THING: the edge's HTTP port. Everything else on this platform is
// reached through it or dialled at a wire alias. A service publish has no ip field in either mode,
// so a port that must not reach the network cannot be published at all.
func TestComposeTemplateOnlyTheEdgePublishesAHostPort(t *testing.T) {
	c1NotContains(t, "compose", c1Compose(t), "5433")
}

// QITS_ARTIFACTS_REGISTRY_HOST is retired, in both the seed stack and the deployer's settings.
// Neither ci nor the deployer is told a registry host any more: each derives
// registry.qits.<domain> itself, from QITS_DOMAIN, which every seed service already carries and
// which DeploymentSettings states once for the deployer's own rows.
func TestComposeTemplateNoServiceIsToldARegistryHost(t *testing.T) {
	compose := c1Compose(t)
	c1NotContains(t, "deployments", c1ServiceBlock(t, compose, c1Env+"-qits-deployments-goservice"),
		"QITS_ARTIFACTS_REGISTRY_HOST")
	c1NotContains(t, "compose", compose, "QITS_ARTIFACTS_REGISTRY_HOST")
}

// The two qits-projects dials that used to live on the GIT HOST are both gone. The name resolver
// used to turn a name-addressed clone into a repo id by asking qits-projects per request; the git
// host keeps that table itself now, filled by qits-projects' own pushes to PUT /git/{repoId}/names.
// The backup intake is gone entirely too, because a push is a durable event both consumers read off
// the bus.
func TestComposeTemplateTheGitHostNoLongerDialsProjectsAndNobodyPostsAPushAnyMore(t *testing.T) {
	for _, line := range c1Lines(c1Compose(t)) {
		if strings.HasPrefix(strings.TrimSpace(line), "QITS_") && strings.Contains(line, "QITS_CI_INTAKE_URL") {
			t.Errorf("a setting posts a push: %s", line)
		}
	}
}

// The database the deployer boots from, in both generated files. The mount path is the whole risk:
// postgres 18 keeps PGDATA at /var/lib/postgresql/18/docker, so a volume mounted at the pre-18
// /var/lib/postgresql/data sits BESIDE the cluster — everything works and every byte is written
// into the container layer, until the next recreate.
func TestComposeTemplatePostgresIsSeededAndDeployedWithItsVolumeAtTheOnePathThatKeepsTheData(t *testing.T) {
	compose := c1Compose(t)
	block := c1ServiceBlock(t, compose, c1Env+"-qits-oci-postgresql-private")

	c1Contains(t, "compose", compose, "image: qits/oci-postgresql:latest")
	// The mount, not the comment beside it, which names the wrong path on purpose.
	c1Contains(t, "postgres", block, "- qits-oci-postgresql-private-data:/var/lib/postgresql\n",
		"POSTGRES_PASSWORD: \"0123456789abcdef\"", "restart_policy:")
	// It publishes nothing: every consumer dials the alias on 5432, this CLI included.
	c1NotContains(t, "postgres", block, "- qits-oci-postgresql-private-data:/var/lib/postgresql/data", "ports:")
	// No depends_on anywhere: a dependency would resurrect a compose sibling beside its deployed
	// replacement. The deployer's refuse-to-boot and restart policy are the retry. The comments
	// that say so are not one.
	for _, line := range c1Lines(compose) {
		if strings.HasPrefix(strings.TrimSpace(line), "depends_on") {
			t.Errorf("a depends_on: %s", line)
		}
	}
}

// ci's and the idp's stores — the bus has a test of its own above. Every one of these containers
// is started by compose before any deployer exists, so the seed file is the only place their
// credentials can come from, and the bootstrap created the roles and the databases over JDBC
// minutes earlier.
func TestComposeTemplateTheSeedsDatabaseConsumersAreHandedTheirTriples(t *testing.T) {
	compose := c1Compose(t)
	idp := c1ServiceBlock(t, compose, c1Env+"-qits-idp-goservice")

	// qits-ci's two stores left the seed with it (qits-4058).
	c1NotContains(t, "compose", compose, "qits_ci")

	// Two stores, two Flyway lineages for the idp too, since qits-1977: its own store and the
	// eventstream outbox it joined the bus with.
	c1Contains(t, "idp", idp,
		"QITS_RESOURCE_DB_URL: jdbc:postgresql://prod-qits-oci-postgresql-private:5432/qits_idp_goservice",
		"QITS_RESOURCE_DB_USERNAME: qits_idp_goservice",
		"QITS_RESOURCE_DB_PASSWORD: \"2222333344445555\"",
		"QITS_RESOURCE_EVENTSTREAM_URL: jdbc:postgresql://prod-qits-oci-postgresql-private:5432/qits_idp_goservice_eventstream",
		"QITS_RESOURCE_EVENTSTREAM_USERNAME: qits_idp_goservice_eventstream",
		"QITS_RESOURCE_EVENTSTREAM_PASSWORD: \"4444555566667777\"")
	c1NotContains(t, "idp", idp, "QUARKUS_DATASOURCE_IDP_JDBC_URL",
		"QUARKUS_DATASOURCE_EVENTSTREAM_JDBC_URL", "- qits-idp-data:/data")

	// A volume declaration with no mount is a volume nothing ever fills, and the next reader has to
	// work out which. Every service that lost its only mount lost its declaration too.
	c1NotContains(t, "compose", compose, "qits-ci-data:", "qits-idp-data:", "qits-events-data:",
		"qits-deployments-data:",
		// ONE OF THE BYTE PLANE'S THREE. The mirror's store is a database, so it declares and
		// mounts nothing. The Go git host keeps bare repositories on a volume (qits-3155), the Go
		// registry its files (qits-3560); the Java registry's volume name is not used.
		"qits-artifacts-data:", "qits-mirror-data",
		// The Java qits-projects' mirrors went with it (qits-3398): the Go service mounts nothing.
		// The Go workspaces service's own (qits-3354); the Java service's is not mounted.
		"qits-projects-data", "qits-workspaces-data")
	// What is left is FILES that no database replaced, plus the postgres those databases are in —
	// which is what proves the sweep took the byte plane and not every volume in the file.
	c1Contains(t, "compose", compose, "name: qits-githost-goservice-data", "name: qits-artifacts-goservice-data",
		"name: qits-workspaces-goservice-data", "qits-stt-data:", "qits-oci-postgresql-private-data:")
}

// THE SEED CANNOT DIAL A DATABASE NOBODY CREATED. Every service in this file is started before any
// deployer exists, so its credential is spelled here and its role and database are created by the
// seed-postgres phase. A store missing from that phase's list is not a misconfiguration a person
// sees — it is a container that dies at Flyway's first connect, tens of phases into a boot.
//
// The two lists are the same SET, in both directions: a database nothing dials would be provisioned
// forever after the service that wanted it left.
func TestComposeTemplateEveryDatabaseTheSeedDialsIsOneTheSeedCreates(t *testing.T) {
	// The jdbc ones only: QITS_RESOURCE_IDP_URL is the same contract for a credential rather than a
	// store, and the issuer it names is not a database anybody creates.
	seen := map[string]bool{}
	var dialled []string
	for _, line := range c1JdbcLines(c1Compose(t)) {
		database := line[strings.LastIndex(line, "/")+1:]
		if !seen[database] {
			seen[database] = true
			dialled = append(dialled, database)
		}
	}
	if !seen["qits_artifacts_goservice"] || !seen["qits_artifacts_goservice_eventstream"] {
		t.Errorf("the registry's databases are not dialled: %v", dialled)
	}
	want := append([]string(nil), c1SeedDatabases...)
	sort.Strings(want)
	sort.Strings(dialled)
	if strings.Join(dialled, ",") != strings.Join(want, ",") {
		t.Errorf("dialled %v, the seed creates %v", dialled, want)
	}
}

// THE PROJECTS ARE IN THE SEED, and this is everything the Go service needs there (qits-3398). A
// repository's public address is /git/<projectId>/<repoName>, and the project in it is created here
// before the first push.
func TestComposeTemplateTheSeedProjectsServiceIsTheGoServiceWithItsTwoStores(t *testing.T) {
	compose := c1Compose(t)
	block := c1ServiceBlock(t, compose, c1Env+"-qits-projects-goservice")

	// TWO STORES, TWO TRIPLES — its own rows and the eventstream outbox, as its deployments.yml
	// declares them. Its own names: nothing of the Java service's three is reused.
	c1Contains(t, "projects", block, "image: qits/projects-goservice:latest",
		"QITS_RESOURCE_DB_URL: jdbc:postgresql://"+c1Env+"-qits-oci-postgresql-private:5432/qits_projects_goservice",
		"QITS_RESOURCE_DB_USERNAME: qits_projects_goservice",
		"QITS_RESOURCE_DB_PASSWORD: \"7777888899990000\"",
		"QITS_RESOURCE_EVENTSTREAM_URL: jdbc:postgresql://"+c1Env+"-qits-oci-postgresql-private:5432/qits_projects_goservice_eventstream",
		"QITS_RESOURCE_EVENTSTREAM_USERNAME: qits_projects_goservice_eventstream",
		"QITS_RESOURCE_EVENTSTREAM_PASSWORD: \"abcdabcdabcdabcd\"",
		// Its own idp client, and its peers at their aliases: the names it derives from the domain
		// are the edge's, which this seed container does not resolve.
		"QITS_RESOURCE_IDP_URL: http://prod-qits-idp-goservice:8080/idp",
		"QITS_RESOURCE_IDP_CLIENT_ID: "+c1Env+"-qits-projects-goservice",
		"QITS_RESOURCE_IDP_CLIENT_SECRET: \"secret-"+c1Env+"-qits-projects-goservice\"",
		"QITS_PROJECTS_GITHOST_URL: http://"+c1Env+"-qits-githost-goservice:8080",
		"QITS_PROJECTS_WORKSPACES_URL: http://"+c1Env+"-qits-workspaces-goservice:8080",
		"QITS_PROJECTS_SYSTEM_URL: http://"+c1Env+"-qits-system-go:8080",
		"QITS_EVENTS_URL: http://"+c1Env+"-qits-events-goservice:8080",
		"networks: [qits-net, qits-private]",
		// Event names with no prefix, as the deployment settings say.
		"QITS_EVENTSTREAM_NAME_PREFIX: \"\"")
	// No self-seed to hold, no mirrors to keep, no push token to present.
	c1NotContains(t, "projects", block, "EPICS", "QITS_STARTUP_SEED", "QITS_PROJECTS_DATA_DIR", "volumes:",
		"QITS_REPOSITORIES_GIT_PUSH_TOKEN")
	// The Java service has no block.
	c1NotContains(t, "compose", compose, "qits/projects:latest", "  "+c1Env+"-qits-projects:\n")
}

func TestComposeTemplateEverythingGeneratedIsToldWhereTelemetryGoes(t *testing.T) {
	// The images ship the bare qits-observability, and the 2026-08-08 rename killed that name. An
	// exporter dialling a name that does not resolve drops every trace and every log AND retries,
	// so a missing line here is a dark platform and a container log full of attempts.
	url := "http://prod-qits-observability:8080"
	compose := c1Compose(t)

	// The postgres server is one exception, and it is not an omission: it is upstream postgres,
	// which has no exporter to point anywhere.
	c1NotContains(t, "postgres", c1ServiceBlock(t, compose, c1Env+"-qits-oci-postgresql-private"),
		"QITS_OBSERVABILITY_URL")
	for _, name := range model.Core {
		// model.SeedDeployOnly are the others: no block in this file at all (qits-certificates,
		// qits-network-access), so there is no service to look for either. idp and system derive
		// the address from QITS_DOMAIN and read no such name (qits-4784).
		if name == "oci-postgresql" || model.SeedDeployOnly[name] || name == "idp" || name == "system" {
			continue
		}
		c1Contains(t, "seed service "+name, c1ServiceBlock(t, compose, model.WireAlias(name, c1Env)),
			"QITS_OBSERVABILITY_URL: "+url)
	}
}

// THE NAMESERVER IS GONE, from the stack file and from the seed's databases. The zone is at
// Hetzner, and the edge writes its records there.
func TestComposeTemplateTheStackCarriesNoRetiredNameserver(t *testing.T) {
	c1NotContains(t, "compose", c1Compose(t), "qits-platform-dns", "qits/platform-dns", "qits_platform_dns", "8053")
}

// THE INVARIANT OF THE WHOLE DOMAIN FEATURE. Every fragment a domain adds is appended to a line the
// template already had, so taking the fragments back out of the rendered files leaves the same file
// whichever domain was rendered — the domain reaches nothing else.
//
// It is now the WHOLE of what a domain does, and that is the change worth reading. The test used to
// have to put six values back by hand before it could compare: the rp id, the ceremony origins, the
// two canonical origins, the allow-list and the cookie domain were composed from the domain and
// REPLACED into lines the template already had, so a domain both added fragments and moved values.
// Those six are gone — every service derives its own names from the one QITS_DOMAIN the deployer
// propagates — so two domains' files, each with its own fragments removed, are the same file, with
// nothing to restore.
func TestComposeTemplateADomainAddsItsFragmentsAndChangesNothingElse(t *testing.T) {
	withoutFragments := func(rendered, domain string) string {
		for _, fragment := range DomainTokens(domain).Values() {
			if fragment == "" {
				t.Fatal("an empty fragment")
			}
			rendered = strings.ReplaceAll(rendered, fragment, "")
		}
		return rendered
	}
	other := "other.example"
	if withoutFragments(ComposeTemplate(c1TokensFor(t, c1Domain)), c1Domain) !=
		withoutFragments(ComposeTemplate(c1TokensFor(t, other)), other) {
		t.Error("a domain changes more than its fragments")
	}
}

func TestComposeTemplateADomainCanReuseAnExistingDnsSecret(t *testing.T) {
	existing := "qits-dns-hetzner-token-v1"
	values := c1TokensFor(t, c1Domain)
	values.PutAll(DomainTokensOf(c1Domain, "staging", "hostmaster@"+c1Domain, "", existing, nil, FixtureAddress))

	compose := ComposeTemplate(values)
	c1Contains(t, "compose", compose, "secrets:\n  "+existing+":\n    external: true", "- source: "+existing)
	c1NotContains(t, "compose", compose, "qits-dns-hetzner-token-e3b0c44298fc")
}

func TestComposeTemplateTheEnvironmentNameReachesEveryGeneratedAddress(t *testing.T) {
	other := c1Tokens(t)
	other.Put("ENV_NAME", "preprod")
	other.PutTokens(c1ModelTokens(t, "preprod"))

	// A seed service's own client id follows the tier. The deployer is told no registry vhost any
	// more — it derives registry.qits.<domain> itself, from QITS_DOMAIN, which carries no tier.
	compose := ComposeTemplate(other)
	c1Contains(t, "compose", compose, "\n  preprod-qits-system-go:\n",
		"\n  preprod-qits-certificates-goservice:\n", "QITS_RESOURCE_IDP_CLIENT_ID: preprod-qits-system-go")
	c1NotContains(t, "compose", compose, "QITS_ARTIFACTS_REGISTRY_HOST")
}

// --- the identity seam: which side of the cutover each key is delivered on ---

// THE GUARD IS ON FROM THE SEED. QITS_GITHOST_STORAGE_CLIENT closes /git/<repoId> to the Go
// qits-projects' client (qits-3398). The Java git host's seed left it open, because the boot
// creates every repository over that scheme with its own credential. The Go service has no open arm
// and admits qits:system to every API, which the bootstrap's token holds, so the seed names the
// same client the deployment does.
func TestComposeTemplateTheStorageClientGuardIsOnTheSeed(t *testing.T) {
	// The Go git host has no open arm (qits-3155): it refuses to start without a storage client,
	// and the bootstrap's qits:system token opens the scheme all the same.
	c1Contains(t, "githost", c1ServiceBlock(t, c1Compose(t), c1Env+"-qits-githost-goservice"),
		"QITS_GITHOST_STORAGE_CLIENT: "+c1Env+"-qits-projects-goservice")
	// And it names the projects service's own client id, which is the only one qits-idp ever
	// stamps clients/<that> into. Naming anything else would close the scheme to everybody. That
	// id is the wire alias, which is also what the seed block hands the service as its
	// QITS_RESOURCE_IDP_CLIENT_ID.
	if got := model.WireAlias(model.Projects, c1Env); got != c1Env+"-qits-projects-goservice" {
		t.Errorf("the projects client id is %s", got)
	}
}

// The resolver is gone from BOTH sides. The git host keeps (projectId, repoName) -> repository in
// its own database now, filled by qits-projects' own pushes to PUT /git/{repoId}/names after every
// name change and a five-minute reconcile — neither the seed stack nor the deployment hands it a
// url to ask.
func TestComposeTemplateTheNameResolverIsGoneFromTheSeedAndFromTheDeployment(t *testing.T) {
	c1NotContains(t, "githost", c1ServiceBlock(t, c1Compose(t), c1Env+"-qits-githost-goservice"), "QITS_PROJECTS_")
}

// The workspaces seed service is the Go one (qits-3354): its image, its own two databases on the
// private server, its volume, and every peer at its wire alias, because the names it derives from
// the domain are the private edge's. No socket: every workspace is a qits-system lease. The Java
// service has no block.
func TestComposeTemplateTheWorkspacesSeedServiceIsTheGoService(t *testing.T) {
	compose := c1Compose(t)
	workspaces := c1ServiceBlock(t, compose, c1Env+"-qits-workspaces-goservice")

	c1Contains(t, "workspaces", workspaces, "image: qits/workspaces-goservice:latest",
		"QITS_RESOURCE_DB_URL: jdbc:postgresql://prod-qits-oci-postgresql-private:5432/qits_workspaces_goservice",
		"QITS_RESOURCE_DB_USERNAME: qits_workspaces_goservice",
		"QITS_RESOURCE_DB_PASSWORD: \"c3c3c3c3c3c3c3c3\"",
		"QITS_RESOURCE_EVENTSTREAM_URL: jdbc:postgresql://prod-qits-oci-postgresql-private:5432/qits_workspaces_goservice_eventstream",
		"QITS_RESOURCE_EVENTSTREAM_USERNAME: qits_workspaces_goservice_eventstream",
		"QITS_RESOURCE_EVENTSTREAM_PASSWORD: \"3c3c3c3c3c3c3c3c\"",
		"QITS_SYSTEM_URL: http://prod-qits-system-go:8080",
		"QITS_PROJECTS_URL: http://prod-qits-projects-goservice:8080",
		"QITS_GITHOST_URL: http://prod-qits-githost-goservice:8080",
		"QITS_EVENTS_URL: http://prod-qits-events-goservice:8080",
		"QITS_ENVIRONMENT: prod", "- qits-workspaces-goservice-data:/data",
		"networks: [qits-net, qits-private]")
	c1NotContains(t, "workspaces", workspaces, "QITS_CONTAINERS_URL", "docker.sock", "QITS_WORKSPACES_DAEMON_HOST:",
		// qits-ci is retired (qits-3382): the service's derived default is as good.
		"QITS_CI_URL:")
	c1NotContains(t, "compose", compose, "qits/workspaces:latest", "  "+c1Env+"-qits-workspaces:\n",
		"qits_workspaces\n", "/qits_workspaces_eventstream")
}

// TestComposeTemplateEveryServiceSaysWhichApplicationItIs: the deployer finds a hand-started copy by
// this label and by nothing else, each value stands once, and no service of the stack claims to be a
// deployment (qits-5767).
func TestComposeTemplateEveryServiceSaysWhichApplicationItIs(t *testing.T) {
	stack := c1Compose(t)
	seen := map[string]string{}
	for _, service := range c1ServiceKeys(stack) {
		application := strings.TrimPrefix(service, c1Env+"-")
		label := "qits.platform.deployments.application: \"" + c1Env + ":" + application + "\""
		block := c1ServiceBlock(t, stack, service)
		if strings.Count(block, "\n    deploy:\n      labels:\n        "+label+"\n") != 1 {
			t.Errorf("%s does not carry %s among the labels of the service", service, label)
		}
		if other, twice := seen[label]; twice {
			t.Errorf("%s and %s carry the same label", service, other)
		}
		seen[label] = service
		if strings.Contains(block, "qits.platform.deployments.deployment:") {
			t.Errorf("%s says that a deployment made it", service)
		}
	}
	if len(seen) != 10 {
		t.Errorf("%d services carry the label, want 10", len(seen))
	}
}

// TestComposeTemplateTheDeployerHasNodesControlMakeNewServices, and keeps Docker's socket until
// qits-5768.
func TestComposeTemplateTheDeployerHasNodesControlMakeNewServices(t *testing.T) {
	block := c1ServiceBlock(t, c1Compose(t), c1Env+"-qits-deployments-goservice")
	c1Contains(t, "the deployer", block, "QITS_DEPLOYMENTS_NEW_SERVICE_HOME: nodes",
		"/var/run/docker.sock:/var/run/docker.sock", "qits-5768")
}
