package platform

import (
	"fmt"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// What this installation tells the deployer that no image can ship (qits-765): qits-bootstrap-cli's
// DeploymentSettings. The per-application environment variables the bootstrap writes into
// qits-deployments' settings store, PUT /deployments/api/settings/{application}/{environment}/{key}.
//
// The deployer reads nothing else. Every deployment takes its environment from the pd_setting rows
// of its (application, environment), and its shape — volumes, binds, publishes, aliases — from the
// repository's own .config/qits/deployments.yml. What used to be the generated extras file,
// imported into qits-configuration, is gone with both: the values that are the same on every
// platform became each image's code defaults, and what is left here is what only this run knows —
// a domain, a password it generated, the port it was told, the ACME account.
//
// Only what applies is stated. QITS_PORT names only when the port is not the images' default of
// 8080, the DNS token (qits-egress's route secret) and qits-dns's node address beside it only when
// there is a token, the additional certificate names only when there are any, and the names the
// sources carry (SourceNames) only on another domain than theirs. A key a run has nothing to say
// about is left unwritten rather than written empty.
//
// Values are never printed. Setting.String names the place and the key alone, because a setting
// is the one object here that holds a password in clear.

const (
	// JavaOriginKey is the Go registry's setting for the Java registry it copies from (qits-3560).
	JavaOriginKey = "QITS_ARTIFACTS_JAVA_ORIGIN"
	// JavaOriginOff is its value that turns the copy off.
	JavaOriginOff = "off"
	// EventPrefixKey is the Go qits-projects' event name prefix (qits-3398).
	EventPrefixKey = "QITS_EVENTSTREAM_NAME_PREFIX"
	// NoEventPrefix is its value for no prefix: one space, which the service trims to nothing.
	NoEventPrefix = " "
	// DeploymentsDefaultPort is the deployer's own default for QITS_PORT, which a setting need not
	// repeat (DeploymentSettings.DEFAULT_PORT).
	DeploymentsDefaultPort = 8080
)

// Setting is one row of the settings store.
type Setting struct {
	// Application is the APPLICATION name (qits-edge), never the repository's.
	Application string
	// Key is an environment variable name.
	Key string
	// Value is the value, in clear — never logged.
	Value string
	// Secret is whether the deployer masks it on every read.
	Secret bool
}

// String names the place and the key alone, never the value.
func (s Setting) String() string {
	if s.Secret {
		return s.Application + " " + s.Key + " (secret)"
	}
	return s.Application + " " + s.Key
}

// DeploymentInputs is what this run knows that the settings are made of
// (DeploymentSettings.Inputs). An empty string, and a nil ExtraSans, is Java's null.
type DeploymentInputs struct {
	EnvName           string
	Domain            string
	Port              int
	AcmeEnabled       bool
	AcmeMode          string
	AcmeEmail         string
	HetznerToken      string
	NodeAddress       string
	ExtraSans         []string
	PostgresPassword  string
	PushToken         string
	ReleaseSealingKey string
	SourceNames       SourceNames
}

// DeploymentSettingsOf is every setting this installation states, in the order they are written
// (DeploymentSettings.of): the deployer first, because its self-update is what reads its own rows,
// then each application in the order the seed deploys meet them. It is an error when a value the
// rows owe is blank.
func DeploymentSettingsOf(in DeploymentInputs) ([]Setting, error) {
	rows := &deploymentRows{}
	deployments := model.Application(model.Deployments)
	// NOTHING PROPAGATES TO THE PROPAGATOR. The deployer writes QITS_DOMAIN into every container
	// it deploys, so this is the one application whose own rows must carry it: its successor is
	// started from them.
	rows.plain(deployments, "QITS_DOMAIN", in.Domain)
	// The credential it provisions every other application's database with. The seed stack spells
	// the same value, and the deployer starts its postgres server with it.
	rows.secret(deployments,
		"QITS_PLATFORM_DEPLOYMENTS_POSTGRES_ADMIN_PASSWORD", in.PostgresPassword)
	// Every pull carries a bearer since the registry flip; false is a deployer that can pull
	// nothing.
	rows.plain(deployments, "QITS_PLATFORM_DEPLOYMENTS_REGISTRY_AUTH", "true")
	// The host side of the edge's `${QITS_PORT}:8080` publish, resolved by the deployer from its
	// own QITS_PORT. Stated only when it is not the default the deployer already has. NO
	// registry-host row beside it any more: the deployer DERIVES the registry host from QITS_DOMAIN
	// above (registry.qits.<domain>) rather than reading one stated here.
	if in.Port != DeploymentsDefaultPort {
		rows.plain(deployments, "QITS_PORT", strconv.Itoa(in.Port))
	}

	certificates := model.Application(model.Certificates)
	// qits-certificates ORDERS THE PUBLIC CERTIFICATE, FROM ITS FIRST START (qits-3273): the seed
	// stack starts it as the writer, and its seed deploy keeps it the writer. No edge is deployed,
	// so no edge row is written.
	rows.plain(certificates, "QITS_CERTIFICATES_ACME_WRITER", "true")
	// The mode it orders from, always: its own default is staging.
	mode := "off"
	if in.AcmeEnabled {
		mode = in.AcmeMode
	}
	rows.plain(certificates, "QITS_CERTIFICATES_ACME_MODE", mode)
	rows.plain(certificates, "QITS_CERTIFICATES_ACME_EMAIL", in.AcmeEmail)
	if in.AcmeEnabled {
		// THE TOKEN IS qits-egress'S (qits-2523, qits-2618). The DEPLOYED qits-certificates
		// (DNS-01 TXT records) and qits-dns (the zone) send their Hetzner calls to qits-egress's
		// `hetzner` route with their own qits bearer, and qits-egress injects the token held in its
		// route secret QITS_EGRESS_SECRET_<NAME>. A VALUE, because the deployer mounts no swarm
		// secrets. (The SEED qits-certificates alone calls Hetzner directly, from the swarm secret
		// the stack file mounts — see DomainTokens.)
		if deploymentPresent(in.HetznerToken) {
			rows.secret(model.Application(model.Egress),
				"QITS_EGRESS_SECRET_HETZNER_DNS", in.HetznerToken)
			// The address qits-dns writes node.<domain> with, as the zone's writer (qits-3256).
			rows.plain(model.Application("dns"),
				"QITS_EDGE_DNS_NODE_ADDRESS", in.NodeAddress)
		}
		// Names the derived wildcards cannot reach; usually none, and then no key.
		if len(in.ExtraSans) > 0 {
			rows.plain(certificates,
				"QITS_CERTIFICATES_ACME_ADDITIONAL_NAMES", strings.Join(in.ExtraSans, ","))
		}
	}
	// qits-dns WRITES THE ZONE (qits-3256, D6), from its first deployment on. Before qits-dns is
	// up, the bootstrap creates node.<domain> and registry.qits.<domain> itself (dns-records,
	// qits-3273). qits-dns writes through qits-egress once the train deploys it, and until then the
	// zone keeps those two.
	rows.plain(model.Application("dns"), "QITS_DNS_ZONE_MODE", "write")

	// No qits-ci row (qits-4058): its QITS_CI_DAEMON_VERSION_OVERRIDE went with it.
	// THE REGISTRY COPIES NOTHING FROM THE JAVA ONE (qits-3560). Unset, the Go registry asks the
	// Java qits-artifacts for every miss and before every release publish, and fails a publish it
	// cannot check. On a fresh platform the Java store is empty or not deployed, so there is
	// nothing to copy: the seed container and every deployment of the registry get `off`.
	rows.plain(model.Application(model.Artifacts),
		JavaOriginKey, JavaOriginOff)
	// THE PUSH TOKEN: the git host checks it. The Java qits-projects presented it too; the Go
	// service (qits-3398) pushes nothing.
	rows.secret(model.Application(model.Githost),
		"QITS_REPOSITORIES_GIT_PUSH_TOKEN", in.PushToken)
	// THE GO qits-projects OWNS ITS WORK (qits-3398). Each switch below is off by default, because
	// the Go service started beside the Java one. With the Java service retired, a fresh platform
	// states what the live one has: it owns the desks and the dispatch, and its events carry no
	// name prefix (unset, every name starts with "shadow.", which no consumer reads). The service
	// trims the prefix, so one space is the empty prefix, as on the live platform.
	projects := model.Application(model.Projects)
	rows.plain(projects, "QITS_PROJECTS_DESKS_OWNED", "true")
	rows.plain(projects, "QITS_PROJECTS_DISPATCH_OWNED", "true")
	rows.settings = append(rows.settings, Setting{projects, EventPrefixKey, NoEventPrefix, false})

	// qits-release (qits-4061): a step start budget long enough for a cold image pull on a fresh
	// platform.
	release := model.Application(model.Release)
	rows.plain(release, "QITS_RELEASE_STEP_START_TIMEOUT", "1800s")
	// The deployer by its alias, not at https://deployments.qits.<domain> (qits-4841): the seed
	// deployer serves plain http and holds no public name until the train's last deployment, and
	// the host check of every release before that asks it. The deployed one keeps the alias and
	// serves http on 8080 beside its TLS, so the row stays right afterwards.
	rows.plain(release, "QITS_RELEASE_DEPLOYMENTS_URL",
		"http://"+model.WireAlias(model.Deployments, in.EnvName)+":8080")
	// The key qits-release seals the Android signing key with (qits-2397). A setting of the
	// deployer, so it lives in another database on another volume than the sealed key: a dump of
	// qits-release's database alone opens nothing. Kept in .qits-bootstrap.env, because a different
	// one leaves the stored key unreadable.
	rows.secret(release, "QITS_RELEASE_SEALING_KEY", in.ReleaseSealingKey)
	// On another domain than the sources': what they call the platform (qits-4823).
	rows.settings = append(rows.settings, in.SourceNames.Settings(in.Domain)...)
	if rows.err != nil {
		return nil, rows.err
	}
	return rows.settings, nil
}

// deploymentRows collects the rows, and the first value that was owed and blank.
type deploymentRows struct {
	settings []Setting
	err      error
}

func (r *deploymentRows) plain(application, key, value string) {
	r.add(application, key, value, false)
}

func (r *deploymentRows) secret(application, key, value string) {
	r.add(application, key, value, true)
}

// add refuses a blank where a value is owed: it is a bug in the run, not something to write — an
// empty password row would deploy a database nobody can log in to.
func (r *deploymentRows) add(application, key, value string, secret bool) {
	if !deploymentPresent(value) {
		if r.err == nil {
			r.err = fmt.Errorf("no value for %s %s — the phase that resolves it has not run",
				application, key)
		}
		return
	}
	r.settings = append(r.settings, Setting{application, key, value, secret})
}

func deploymentPresent(value string) bool {
	return strings.TrimSpace(value) != ""
}
