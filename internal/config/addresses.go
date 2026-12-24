package config

import "errors"

// The model names these addresses are derived from, as PlatformModel spells them.
//
// TODO(qits-4295): the platform package owns PlatformModel; once it is ported these move there
// and wireAlias below calls PlatformModel's application(), with its whole SPELLED_APPLICATIONS
// table. Until then this is the part of it the derived addresses need, value for value.
const (
	modelCertificates = "certificates-goservice"
	modelArtifacts    = "artifacts-goservice"
	modelGitHost      = "githost-goservice"
	modelMaintenance  = "maintenance-goservice"
	modelDeployments  = "deployments-goservice"
	modelEvents       = "events-goservice"
	modelProjects     = "projects-goservice"
	modelRelease      = "release"
	modelIdp          = "idp"
	modelSystem       = "system"

	// Project is this platform's own project slug (PlatformModel.PROJECT).
	Project = "qits"

	// ProjectHasEnvironments: the qits project has environments disabled, so its apps are
	// <app>.qits.<domain>. Hardcoded by owner decision 2026-10-01; an edge /.well-known may
	// replace it someday. (PlatformModel.PROJECT_HAS_ENVIRONMENTS)
	ProjectHasEnvironments = false
)

// spelledApplications is PlatformModel.SPELLED_APPLICATIONS for the names this package derives.
var spelledApplications = map[string]string{
	modelIdp:    "qits-idp-goservice",
	modelSystem: "qits-system-go",
}

// wireAlias is PlatformModel.wireAlias: <env>-<application>.
func wireAlias(name, envName string) string {
	app, ok := spelledApplications[name]
	if !ok {
		app = "qits-" + name
	}
	return envName + "-" + app
}

// InnermostDoor is PlatformModel.innermostDoor: THE INNERMOST DOOR OF THIS PLATFORM'S PROJECT —
// the parent of every app host — and the one place the hostname shape is chosen:
// <env>.<projectAuthority> for a project with environments, <projectAuthority> for one without.
// Login and the closing report both compose through it.
func InnermostDoor(environment, projectAuthority string) string {
	if ProjectHasEnvironments {
		return environment + "." + projectAuthority
	}
	return projectAuthority
}

// CertificatesURL is qits-certificates on qits-net (qits-3273), with its path prefix:
// /certificates/q for health and /certificates/api for its API. The seed stack starts it before
// the registry, which serves what it writes.
func (c BootstrapConfig) CertificatesURL() string {
	return "http://" + wireAlias(modelCertificates, c.EnvName) + ":8080/certificates"
}

// IdpDialURL is THE IDP'S ADDRESS — what a consumer dials for discovery and what this program
// dials for every call it makes. Environment-qualified like every other address on qits-net,
// because qits-deployments gives a platform service the <env>-<app> alias beside its bare name
// and the seed stack declares the same pair.
//
// Derived rather than spelled, the way PlatformDeploymentsURL and EventsURL are:
// PlatformModel.dialAlias qualifies every application the same way, now that there is no plane
// left to branch on.
func (c BootstrapConfig) IdpDialURL() string {
	return "http://" + wireAlias(modelIdp, c.EnvName) + ":8080/idp"
}

// ArtifactsURL is qits-artifacts on qits-net: the platform's OWN packages — the hosted Maven
// repository, the hosted npm registry, the hosted OCI registry, the daemon binaries and the docs
// bundles.
//
// EVERY ADDRESS BELOW IS A WIRE ALIAS, BECAUSE THIS CLI RUNS ON qits-net AND qits-private — the
// second for every exposure: private application, which the deployer puts there and nowhere else
// (qits-2811). They were 127.0.0.1:<published port> while it ran on the host. There is no switch
// between the two: the run joins the network before it dials anything, so the in-network address
// is the only one there is and nothing has to decide which shape to use.
//
// IT CARRIES THE ENVIRONMENT NAME SINCE THE BYTE-PLANE SPLIT. This service is an environment
// service again — the caches that made it platform-scoped are the mirror now — so its alias is
// qualified like ci's and the deployer's, and a hard-coded qits-platform-artifacts resolves to
// nothing.
//
// IT IS THE GO REGISTRY SINCE qits-3560 (PlatformModel.ARTIFACTS): the Java qits-artifacts is no
// seed service, and the paths under /artifacts are the same.
func (c BootstrapConfig) ArtifactsURL() string {
	return "http://" + wireAlias(modelArtifacts, c.EnvName) + ":8080/artifacts"
}

// GitHostURL is qits-githost on qits-net, at the segment its routes hard-code: /git.
//
// The git smart-HTTP host is a service of its own since the byte-plane split — it was never an
// artifact, it only shared the storage — and an ENVIRONMENT service, because every one of its
// consumers already was one. A clone url is therefore http://<env>-qits-githost:8080/git/<repoId>,
// and the /artifacts that used to be in front of it is gone with the service that owned it.
//
// The API and health root is a DIFFERENT prefix — see GitHostAPIURL.
func (c BootstrapConfig) GitHostURL() string {
	return "http://" + wireAlias(modelGitHost, c.EnvName) + ":8080/git"
}

// GitHostAPIURL is the git host's own segment: /githost, which carries its view, its API — the
// repository registry git-repos adopts into and resolves names through, at /githost/api — and its
// health at /githost/q/health/ready.
//
// Two prefixes rather than one, because they answer to different owners. /githost is the
// service's non-application root path and moves with a config key; /git is the git wire
// protocol, which treats the base as opaque and no key can move. The two prefixes belong to the
// git host and are dialled at its fixed seed alias.
func (c BootstrapConfig) GitHostAPIURL() string {
	return "http://" + wireAlias(modelGitHost, c.EnvName) + ":8080/githost"
}

// ReleaseURL is qits-release at its own alias, with no path: each call appends its own
// /release/.... It is private, so it stays on its alias for the whole run (qits-4061).
func (c BootstrapConfig) ReleaseURL() string {
	return "http://" + wireAlias(modelRelease, c.EnvName) + ":8080"
}

// MaintenanceURL is qits-maintenance at its own alias, with no path, for the same reason as
// ReleaseURL.
func (c BootstrapConfig) MaintenanceURL() string {
	return "http://" + wireAlias(modelMaintenance, c.EnvName) + ":8080"
}

// SystemURL is qits-system at its own alias: deployment routes are not there until the edge
// projects deployment events, so the bootstrap cannot use a public route. Every call presents
// the bootstrap's own bearer (qits-1333). It is not a seed service, so it answers only once the
// train has deployed it — which is why the target-* phases come after the train.
func (c BootstrapConfig) SystemURL() string {
	return "http://" + wireAlias(modelSystem, c.EnvName) + ":8080/system"
}

// PlatformDeploymentsURL is qits-deployments at its fixed seed alias, for the reason above.
//
// THE ROUTE SEGMENT HAS MOVED NOW, AND THE OLD RULE WAS RIGHT ABOUT WHY IT HAD NOT. It stayed
// /platform-deployments through the repository rename because a route names the component rather
// than the repository, and every route of the service — its API, its health, its client — hangs
// off this one base, so moving it to follow a rename alone would have bought nothing and cost a
// flag day. What changed is the component itself: the platform tier the word named is gone, so
// platform no longer distinguishes anything, and the segment is /deployments. qits-deployments
// does still answer the old spelling — but only as a temporary in-service reroute that rewrites
// the leading segment and logs one WARN naming the caller, so a stale spelling is an entry on an
// inventory to be cleared, not a supported address.
//
// THIS IS THE CALLER THAT COULD NOT AFFORD TO LEAN ON THAT REROUTE. A bootstrap is the only thing
// that dials the deployer before anything else on the estate exists to, and a wrong segment here
// never clears the deployer health wait: the reroute would have been the single thing between a
// stale spelling and a boot that hangs on its timeout, with no running platform anywhere to have
// caught it first. That is not a thing to leave load-bearing.
//
// THE HOSTNAME IS DERIVED, AND THAT IS WHAT THE 2026-08-17 PLANE MOVE COST. This method spelled
// <env>-qits-deployments and therefore did not follow the plane list that existed then: the
// moment the deployer moved plane, every call this program makes to it — the environment
// reconcile, the build-event replay, the auth-plane probe — would have gone to a name nothing
// answers to.
func (c BootstrapConfig) PlatformDeploymentsURL() string {
	return "http://" + wireAlias(modelDeployments, c.EnvName) + ":8080/deployments"
}

// EventsURL is qits-events — the BUS — at its fixed seed alias. This service serves everything it
// has under that one segment, health included.
//
// Dialled for one purpose: the seed health wait. Nothing this program does publishes or reads an
// event over HTTP — the announcements travel ci's outbox and the deployer's subscriber — but a
// bus nobody waited for is a bus the first green build can outrun.
//
// Derived for the same reason the deployer's url is: the bus moved plane on the same day.
func (c BootstrapConfig) EventsURL() string {
	return "http://" + wireAlias(modelEvents, c.EnvName) + ":8080/events"
}

// ProjectsURL is qits-projects at its fixed alias, with NO PATH — the shape the mirror's has:
// each call appends its own /projects/....
//
// ITS OWN ALIAS, FOR THE WHOLE RUN: qits-projects is private, so the latch never moves it onto
// its public name (EdgeAddresses, qits-2811) and the alias answers on qits-private. Every call
// presents the bootstrap's own bearer alone.
//
// It is dialled from seed-health on, because qits-projects is a seed service: the qits project
// has to exist before this run registers the first repository under it, not after that
// service's own deployment fourteen phases later.
//
// The Go service since qits-3398: <env>-qits-projects-goservice.
func (c BootstrapConfig) ProjectsURL() string {
	return "http://" + wireAlias(modelProjects, c.EnvName) + ":8080"
}

// RequiredDomain is THE DOMAIN, AS A PLAIN VALUE — THE ONE POINT WHERE IT STOPS BEING OPTIONAL.
// The bootstrap command refuses a run without one before either half starts, so every phase,
// every generated file and the closing report read it here rather than threading an optional
// that is never empty.
//
// A caller that ever runs ahead of the refusal is answered with the refusal's own words
// (DomainMissingRefusal), or with DomainName's when the value is not a domain.
func (c BootstrapConfig) RequiredDomain() (string, error) {
	domain, present, err := DomainNameOf(c)
	if err != nil {
		return "", err
	}
	if !present {
		return "", errors.New(DomainMissingRefusal(false))
	}
	return domain, nil
}

// DomainAuthority is THE STATED DOMAIN, AS AN AUTHORITY: <domain>, served over TLS on 443, so it
// carries no port.
//
// THE EDGE READS EVERY NAME IT SERVES RIGHT TO LEFT AGAINST THIS VALUE, and it has to be stated
// because it cannot be derived — example.co.uk is two labels of domain. The edge takes it from
// the QITS_DOMAIN the seed stack and the deployer state.
func (c BootstrapConfig) DomainAuthority() (string, error) {
	return c.RequiredDomain()
}

// ProjectAuthority is THIS PLATFORM'S OWN PROJECT DOOR, qits.<domain> — and under the hostname
// grammar the edge now reads, every browser name this platform serves sits inside it.
//
// The grammar is <app> [ .<env> ] .<project> .<domain>, read right to left, each label inside the
// one to its right: the domain holds projects, a project holds its environments, an environment
// holds its apps. THE PROJECT LABEL IS MANDATORY — there is no unqualified application tier and
// no top-level <env>.<domain> tier any more — so the platform is not a special case in the names:
// it is simply the project called qits, and Project is that slug.
func (c BootstrapConfig) ProjectAuthority() (string, error) {
	domain, err := c.DomainAuthority()
	if err != nil {
		return "", err
	}
	return Project + "." + domain, nil
}

// EnvAuthority is THE INNERMOST DOOR OF THIS PLATFORM'S OWN PROJECT: qits.<domain>. An
// application of this platform is exactly one label in front of it — ci.qits.<domain>.
//
// WHICH DOOR IS INNERMOST IS DECIDED BY WHETHER THE PROJECT HAS ENVIRONMENTS AND BY NOTHING ELSE.
// An env-supporting project's innermost door is its environment's (<env>.<project>.<domain>), an
// env-less project's is its own — one rule, because the grammar nests. The qits project has
// environments disabled (ProjectHasEnvironments), so no env label is here, and InnermostDoor is
// the one place that choice is made.
//
// NO SERVICE IS CONFIGURED FROM THIS ANY MORE, AND THAT IS WHAT MAKES A FLIP CHEAP. The allow-list
// and the ceremony's origins used to be derived here and rendered into the idp's and the edge's
// configuration, so a flag that flipped under a running platform left two files naming a depth
// the edge had stopped serving. Each service derives its own names from QITS_DOMAIN now. What is
// left of this here is the CLOSING REPORT: IdpOrigin is where a person logs in, and it is one
// host.
func (c BootstrapConfig) EnvAuthority() (string, error) {
	project, err := c.ProjectAuthority()
	if err != nil {
		return "", err
	}
	return InnermostDoor(c.EnvName, project), nil
}

// PublicOrigin is THE ADDRESS A PERSON'S BROWSER ARRIVES AT, which is the edge's canonical session
// origin: this platform's own PROJECT DOOR over TLS, https://qits.<domain>.
//
// Derived rather than configured, because it is decided twice already: the port is the edge's
// publish and the domain is the certificate's name. A third address told to a browser would be a
// login page nobody can reach.
//
// IT WAS THE BARE APEX ON A DOMAIN PLATFORM, AND THE APEX IS NOT A NAME ANY MORE. Every
// application address carries a project label now, so a canonical origin that carries none leaves
// the edge nothing to compose: the apex answers an honest 404 rather than a redirect to a name
// that 404s one hop later. Naming the project's door is what puts a front door back — the edge
// reads THIS value by the same right-to-left grammar as a request's own Host, and a name that
// names no project falls back to it.
//
// NOTHING IS SERVED ON A DOOR BUT A REDIRECT. It answers GET / with a 302 to the projects host
// and 404s every other path — the login is on the idp's own host, see IdpOrigin.
func (c BootstrapConfig) PublicOrigin() (string, error) {
	domain, err := c.DomainAuthority()
	if err != nil {
		return "", err
	}
	return "https://" + Project + "." + domain, nil
}

// IdpOrigin is WHERE A PERSON LOGS IN, and an application of the qits project like every other,
// which means idp. of EnvAuthority: idp.qits.<domain>. The login page is <idpOrigin>/idp/login.
//
// It is the idp's canonical browser origin and the one origin a WebAuthn ceremony is accepted
// from. A door serves no /idp/... path, so an address built on PublicOrigin would be a 404.
//
// IT NAMES ONE HOST AND CANNOT HOLD TWO, so it follows EnvAuthority — and through it
// ProjectHasEnvironments — rather than spelling a shape.
//
// THIS DOES NOT MOVE WebauthnRpID, AND MOVING IT WOULD BE THE EXPENSIVE MISTAKE. A passkey is
// bound to the rp id; a credential asserts on the rp id AND its children, so idp.qits.<domain>
// is covered by <domain> exactly as idp.<domain> was. Changing the rp id invalidates every
// passkey ever registered against this platform.
func (c BootstrapConfig) IdpOrigin() (string, error) {
	env, err := c.EnvAuthority()
	if err != nil {
		return "", err
	}
	return "https://idp." + env, nil
}

// WebauthnRpID is THE WEBAUTHN RELYING PARTY, WHICH IS A HOST AND NOT A URL. A passkey is bound
// to it and asserts under no other name, so it follows the door's authority rather than standing
// beside it.
//
// MOVING THE LOGIN TO IdpOrigin DOES NOT MOVE THIS. A credential asserts on the rp id AND its
// children, so idp.qits.<domain> is covered by <domain>. Registered passkeys keep working.
//
// The one route without a secure context is a raw IP, where the browser offers no ceremony at all
// and only a password logs in.
func (c BootstrapConfig) WebauthnRpID() (string, error) {
	return c.DomainAuthority()
}

/*
TWO METHODS USED TO SIT HERE AND THEY WERE THE FAN-OUT ITSELF: webauthnOrigins(), the ceremony's
accepted origins, and browserSsoHosts(), the return-host allow-list. Both were derived here and
rendered into the idp's and the edge's configuration as spelled-out values, which is the one thing
this platform no longer does with the domain: it is stated once, qits-deployments propagates it as
QITS_DOMAIN, and each service works its own names out. The allow-list was the value that drifted —
the edge's copy and the idp's stopped agreeing and a person could not sign in — so it is deleted
rather than moved.

The accessors around them survive because the CLOSING REPORT reads them: PublicOrigin, IdpOrigin,
EnvAuthority, ProjectAuthority and WebauthnRpID are what a person is told at the end of a boot,
and BrowserSsoCookieDomain is named in the same report. Telling a person where to go is not
configuring a service.
*/

// BrowserSsoCookieDomain is the parent a session cookie is shared with: the domain —
// Domain=<domain> covers <app>.qits.<domain> and every other project's names with it.
func (c BootstrapConfig) BrowserSsoCookieDomain() (string, error) {
	return c.DomainAuthority()
}
