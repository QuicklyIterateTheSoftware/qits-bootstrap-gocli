// Package config is the bootstrap's configuration: BootstrapConfig, read from a .env file in the
// working directory and from the real environment, the command-line answers on top of it
// (Overrides), and the checks of the values that leave the machine (Acme, DomainName, PublicIP,
// ExtraSans, AndroidSigningKey) or decide where the run stands (WrapperDir).
//
// Java: eu.wohlben.qits.cli.bootstrap.config. The Java side was a Quarkus @ConfigMapping; this is
// a plain loader with the same keys, the same defaults and the same conversions (see load.go).
package config

import (
	"strings"
	"time"
)

// ORGURL is the org that holds the platform's own estate.
const ORGURL = "https://github.com/QuicklyIterateTheSoftware"

// BootstrapConfig is the bootstrap's knobs, one for one with the ones qits-local-up.sh read from
// the environment.
//
// Quarkus read a .env file in the working directory as an environment source, and Load does the
// same, so every name below is set the way the script's was: QITS_PORT=8080 in .env or in the real
// environment. Both spellings reach the same property — qits.git-host-port is QITS_GIT_HOST_PORT.
//
// An optional value is a string, and "" is its absence: SmallRye treated an empty value as a
// missing one, so a .env line with nothing after the '=' was never an answer there either. A
// value that is only whitespace IS kept as given — the readers that care (DomainName, PublicIP,
// Acme.Email, ExtraSans, AndroidSigningKey) strip it, exactly as the Java readers did.
type BootstrapConfig struct {
	// OrgURL (QITS_ORG_URL): git org used when a repository has no local checkout to clone from.
	OrgURL string

	// WrapperDir (QITS_WRAPPER_DIR): the wrapper repository (qits-qits or a worktree of it) whose
	// submodule checkouts are the sources. This is what replaces the script's /out mount: the
	// checkouts are read where this run sees them, and every path it puts on a docker command
	// line — a build context, a docker cp source, the compose file — is read by the client rather
	// than by the daemon, so nothing has to mean the same thing on both sides.
	//
	// Optional, and the absence is the ordinary case: this CLI is a submodule of the wrapper, so
	// WrapperDir finds it by walking up from the working directory. Set this to run from somewhere
	// else entirely.
	WrapperDir string

	// Src (QITS_SRC): where sources are cloned to. The clone is not ceremony: seed builds copy
	// each built client bundle into the tree and may commit a pipeline config, and neither belongs
	// in the user's own checkout.
	Src string

	// Port (QITS_PORT): THE HOST'S ONE HTTP PORT, BOUND BY qits-platform-edge, AND NOW THE DOOR OF
	// THE WHOLE PLATFORM. The edge publishes it beside 443, where every public name —
	// registry.qits.<domain>, mirror.qits.<domain>, githost.qits.<domain> included — is served
	// over TLS (the private ones by the private edge, qits-2811). Seed calls use their fixed
	// service aliases on qits-net and qits-private; neither those services nor the byte plane
	// publishes another host port.
	Port int

	// GitHostPort (QITS_GIT_HOST_PORT): qits-githost's old host port. NOTHING PUBLISHES IT ANY
	// MORE — neither the seed, which comes up inside the stack, nor the deployment.
	//
	// The url a person clones has moved twice: it was localhost:8081/artifacts/git/<repo> while
	// the git routes lived inside qits-platform-artifacts, then this port after the byte-plane
	// split gave the git host a service of its own, and it is https://githost.qits.<domain>
	// through the edge now — where every method, reads included, needs a bearer.
	//
	// The knob stays because the number is the one to reopen by hand while an edge is being
	// repaired, and because nothing else names it. Nothing in this CLI dials it: every phase that
	// pushes runs INSIDE the payload container, which joins qits-net in its second phase.
	GitHostPort int

	// Domain (QITS_DOMAIN): THE DOMAIN THIS PLATFORM SERVES, and the name the edge's Let's Encrypt
	// certificate is issued for.
	//
	// REQUIRED, THOUGH IT HAS NO DEFAULT: the platform addresses its services by subdomain and CI
	// reaches it only through its public names, so a boot without one could never pass and the
	// bootstrap command refuses it up front (DomainMissingRefusal).
	//
	// The edge gets 80, 443 and a loopback management port with a certificate slot on a volume,
	// and a real Let's Encrypt certificate is ordered for the name. PublicIP is mandatory beside
	// this, because the edge needs an address to write the node record with.
	//
	// THE ZONE IS AT HETZNER, AND THE EDGE KEEPS IT (qits-2292). It writes node.<domain>, the apex
	// and one CNAME per host with QITS_DNS_HETZNER_TOKEN — the seed edge directly, the deployed
	// edge through qits-egress (qits-2618); nothing is typed in by hand, and no wildcard is
	// wanted. The dns-records phase waits for the records the first push needs, and the closing
	// report reads the zone back.
	//
	// Validated by DomainName, on the host half, before the payload image is built: a typo here
	// would otherwise become a certificate request for a name nobody owns.
	//
	// OPTIONAL ONLY AS A PARSE. An absent value is how the refusal finds out there is none; past
	// it, nothing reads this — every reader asks RequiredDomain.
	Domain string

	// PublicIP (QITS_PUBLIC_IP, --public-ip): THIS HOST'S PUBLIC IPv4 ADDRESS, AND MANDATORY
	// BESIDE Domain.
	//
	// It is what the edge writes the node record with: node.<domain> holds it, and every public
	// name is a CNAME to that record. The run cannot learn the address for itself — it is a
	// container behind a NAT — so it is told, and hands it to the seed edge and the deployed one.
	//
	// Checked by PublicIP on the host half, beside the domain and in the same manner: four dotted
	// octets, and a hostname refused rather than resolved.
	PublicIP string

	// TargetName (QITS_TARGET_NAME): THE NAME OF THIS HOST'S TARGET IN qits-system (qits-4999).
	// Unset, it is the hostname the docker daemon reports, up to its first dot and in lower case.
	// Read only when a target is declared: one that exists keeps its name.
	TargetName string

	// AcmeMode (QITS_ACME_MODE): WHETHER THIS RUN ORDERS A REAL CERTIFICATE, AND FROM WHICH LET'S
	// ENCRYPT DIRECTORY. staging (the default), production, or off.
	//
	// Staging by default, deliberately: the production directory rate-limits failed orders per
	// registered domain per week, and the thing most likely to fail on a first boot is the DNS —
	// a zone whose records the world has not seen yet cannot pass DNS-01. The staging directory
	// has generous limits and issues from an untrusted root, so a browser still refuses the
	// certificate; it proves the path and costs nothing when it fails.
	//
	// Flipping to production is one rerun with this set. The edge notices the new mode, orders
	// the production certificate, atomically switches the PEM lineage and its TLS registry
	// reloads it.
	//
	// off keeps the placeholder certificate. Read by AcmeModeOf, which refuses any other word.
	AcmeMode string

	// AcmeEmail (QITS_ACME_EMAIL): THE ACME ACCOUNT'S CONTACT ADDRESS — where Let's Encrypt sends
	// expiry warnings if a renewal ever stops happening.
	//
	// Derived from the domain by default: hostmaster@<domain>, which is the same role name the
	// hostmaster.<domain> convention already carries. One convention, spelled twice by one
	// derivation, so a platform gains a working contact without a second knob to fill in. Set
	// this when the mail for that domain is not read.
	AcmeEmail string

	// AcmeExtraSans (QITS_ACME_EXTRA_SANS): NAMES THE EDGE'S CERTIFICATE MUST CARRY BEYOND THE
	// WILDCARDS IT DERIVES, separated by commas or whitespace and written whole or relative to
	// the domain.
	//
	// The edge derives the apex, *.<domain>, *.<env>.<domain> per environment and
	// *.<project>.<domain> plus *.<project>.<env>.<domain> per project — every depth its Host
	// reading has, the project tier included. A wildcard covers ONE label, so what belongs here
	// is a name at some OTHER shape: QITS_ACME_EXTRA_SANS=status.support,legacy.acme.eu-west.
	//
	// NOT ONE PER PROJECT ANY MORE. That was the debt: the project wildcards are derived live from
	// qits-projects' events now, so a project created after this boot reaches the certificate on
	// its own. The knob is empty on an ordinary platform.
	//
	// Generic on purpose. It says "put these names on the certificate" and knows nothing about
	// projects; ExtraSans is where the shape and the refusals live, and the closing report prints
	// what a run resolved, against the 100-name cap.
	AcmeExtraSans string

	// AndroidSigningKey (QITS_ANDROID_SIGNING_KEY): THE PLATFORM'S ANDROID SIGNING KEY
	// (qits-2397): a path to a PKCS#12 keystore to import, or "new" to have the platform make
	// one. Required when the estate holds an archetype: android-app repository, because an app
	// signed with one key can never be updated by another. AndroidSigningKeyOf checks the shape
	// and the pairing.
	AndroidSigningKey string

	// AndroidSigningKeyPasswordFile (QITS_ANDROID_SIGNING_KEY_PASSWORD_FILE): the keystore's
	// password, in a file of its own; required with a keystore path.
	AndroidSigningKeyPasswordFile string

	// AndroidSigningKeyOut (QITS_ANDROID_SIGNING_KEY_OUT): the directory "new" writes the made key
	// to; required with "new".
	AndroidSigningKeyOut string

	// DNSHetznerToken (QITS_DNS_HETZNER_TOKEN): the Hetzner Cloud token for the domain's zone, and
	// it has two holders (qits-2618). The SEED edge reads it from a swarm secret and calls Hetzner
	// directly, for the first certificate and the first records; the deployer setting
	// qits-egress QITS_EGRESS_SECRET_HETZNER_DNS carries it to qits-egress, which the DEPLOYED
	// edge calls through. This run also reads the zone back with it (dns-records, the closing
	// report) and never logs it.
	DNSHetznerToken string

	// DNSHetznerSecret (QITS_DNS_HETZNER_SECRET): existing Swarm secret containing the Hetzner
	// token, for repeat bootstraps. It reaches the SEED edge only: qits-egress's setting needs the
	// value (DNSHetznerToken).
	DNSHetznerSecret string

	// HostOom (QITS_HOST_OOM): WHETHER THIS RUN CONFIGURES THE HOST AGAINST MEMORY PRESSURE —
	// systemd-oomd's two slice rules, the omit list, and swap. QITS_HOST_OOM=false in .env turns
	// it off, and the host-oom phase then skips.
	//
	// On by default because the host that livelocked was a host nobody had configured, and the
	// boot is the first heavy workload on a fresh one. Off is for a machine whose memory policy
	// somebody else owns — a managed node, or a laptop a person keeps their own swap on.
	HostOom bool

	// HostBbr (QITS_HOST_BBR): WHETHER THIS RUN MAKES BBR THE HOST'S TCP CONGESTION CONTROL — the
	// module, the sysctl file and the running value. QITS_HOST_BBR=false in .env turns it off, and
	// the host-bbr phase then skips.
	//
	// On by default because cubic collapses on a route that drops 1–2% of its packets and BBR does
	// not. Off is for a machine whose network tuning somebody else owns.
	HostBbr bool

	// SkipBuild (QITS_SKIP_BUILD): 1 = the seed images and the daemon binary exist; skip to
	// compose and the pushes.
	SkipBuild bool

	// ShipMains (QITS_SHIP_MAINS, --ship-mains): 1 = DEPLOY LOCAL MAINS INSTEAD OF RESTORING THE
	// LAST RELEASE.
	//
	// A bootstrap RESTORES by default: it points the deploy ref at the commit of each deployable's
	// newest release tag, so the platform comes back as its last released self. This flag is the
	// dev loop's spelling — the deploy ref follows main's head, which is what the boot always did
	// and what shipped an unreleased stack by accident on 2026-08-08. Now it takes saying so.
	//
	// It changes ONE thing: where the deploy ref points. Local mains are pushed either way (the
	// repositories need their history and the catalog needs the shape), the seed phase builds
	// from main either way, and every wait, event and deployer call downstream is identical.
	ShipMains bool

	// KeepBuilder (QITS_KEEP_BUILDER): 1 = KEEP THE BOOTSTRAP'S SEED-ONLY CACHES, AND ANY LEGACY
	// BUILDX BUILDER, WHEN THE RUN ENDS. Off by default.
	//
	// The name is older than what it now guards. It used to keep a qits-bootstrap-builder-v<n>
	// buildx builder alive, whose state volume measured 13.7 GB on wohlben.eu; the bootstrap
	// builds through qits-buildkitd now, and THAT container is never removed by a run at all — it
	// is the platform's from its first deployment on. What this flag decides is the seed's own
	// caches, qits-maven-seed and qits-maven-cache, plus the sweep of whatever buildx era a host
	// still carries.
	//
	// WHAT SAYING YES BUYS, AND WHAT IT COSTS. The dev loop reruns the boot, so it wants the warm
	// caches: a re-bootstrap without them re-fetches the dependency world from Maven Central. A
	// server bootstraps once and then needs the disk, so it does not.
	KeepBuilder bool

	// DeployTimeout (QITS_DEPLOY_TIMEOUT): how long to wait per application deployment.
	DeployTimeout time.Duration

	// MaintenanceTimeout (QITS_MAINTENANCE_TIMEOUT): how long a consumer's release request waits
	// for qits-maintenance to know the versions its producers released earlier in the train
	// (qits-4061).
	MaintenanceTimeout time.Duration

	// ReleaseTimeout (QITS_RELEASE_TIMEOUT): how long one repository's release request may stand
	// still on its way to FINALIZED while none of its steps runs (qits-4061, qits-4838). A request
	// that moves is waited for, and a running step is ended by qits-release.
	ReleaseTimeout time.Duration

	// EdgeReadyTimeout (QITS_EDGE_READY_TIMEOUT): how long the names-ready gate waits for the
	// platform's own edge to serve the names this host's runner dials — over a TRUSTED
	// certificate, which the edge orders itself and which Let's Encrypt usually issues within
	// minutes of the records resolving.
	EdgeReadyTimeout time.Duration

	// HealthTimeout (QITS_HEALTH_TIMEOUT): how long to wait for a seed service to report ready.
	HealthTimeout time.Duration

	// PollInterval (QITS_POLL_INTERVAL): how often the deployment and run polls ask again.
	PollInterval time.Duration

	// PushToken (QITS_PUSH_TOKEN): the git host's push token — what -o qits.token=<value> must
	// equal to push a protected default branch. A fixed default on purpose: the value must be the
	// same across reruns and nameable in the docs that teach the escape hatch.
	PushToken string

	// MachineAuth (QITS_MACHINE_AUTH): 1 = machine-token enforcement ON for ci, deployments,
	// artifacts and the idp.
	MachineAuth bool

	// EnvName (QITS_ENV_NAME, --platform-env): the standing environment's name, and THE PLATFORM
	// ENVIRONMENT: the one tier the platform plane is deployed into.
	//
	// It is not only a label: the wire alias of every environment service is <this>-qits-<app>,
	// so it is inside every address the generated files carry, inside every deployed container's
	// name, and inside every idp client id.
	//
	// prod by default, because the one environment a platform has is the one it serves from. It
	// was dev while the platform ran beside a real one; it does not.
	//
	// CHANGING IT AFTER A BOOTSTRAP IS A NEW PLATFORM, NOT A RENAME, and the environment phase
	// refuses rather than pretending otherwise. Moving the platform plane between tiers on a live
	// platform is a PATCH on the deployer's pd_environment.platform, and nothing here does it.
	EnvName string

	// LogFile (QITS_LOG_FILE): the full log of every command this run shells out to.
	LogFile string

	// InContainer (QITS_IN_CONTAINER): SET BY THE LAUNCHER AND BY NOTHING ELSE: 1 means "you are
	// the payload — run the phases". Unset means "you are on the host — build the payload image
	// and run yourself in it".
	//
	// It is the one knob that is not a person's to answer, and it lives here rather than in a
	// schema of the host half's own, because there is one program and one configuration contract.
	// Setting it by hand runs the phases on the host, where the first address they dial does not
	// resolve.
	InContainer bool

	// TailLines (QITS_TAIL_LINES): lines of the running step's output kept for the body region.
	TailLines int

	// Tui (QITS_TUI): 0 = never draw the live UI, even on a terminal that could take it.
	Tui bool

	// EventsFeed (QITS_EVENTS_FEED): 0 = do not follow the platform's own events beside the boot's
	// output.
	//
	// On by default and free when nothing answers: the feed is one poll every few seconds on a
	// goroutine of its own, and for the first half of a bootstrap qits-events does not exist yet.
	EventsFeed bool

	// Web (QITS_WEB): 0 = no browser view at all: the HTTP server never binds a port.
	//
	// In the Java CLI these three were read twice — by the mapping, and by application.properties,
	// which mapped them onto quarkus.http.* so the server bound what they said. Here they are
	// read once, and WebBind beside them is the fourth that application.properties alone read.
	Web bool

	// WebPort (QITS_WEB_PORT): the browser view's port. Away from 8080, which is the edge and the
	// whole platform's door, and away from 8081 to 8083, which the wrapper's break-glass scripts
	// open by hand.
	WebPort int

	// WebHost (QITS_WEB_HOST): what the browser view binds. 0.0.0.0 by default: on WSL2 the
	// browser lives on the Windows side, and the localhost relay does not reliably forward
	// WSL-loopback binds — a loopback default made the view unreachable for exactly the person it
	// exists for. Set 127.0.0.1 to keep it off the LAN.
	WebHost string

	// WebBind (QITS_WEB_BIND): whether THIS process may hold the browser view's port, false by
	// default. Read by application.properties alone in the Java CLI
	// (quarkus.http.host-enabled=${qits.web-bind:false}), and kept beside the other three here
	// because there is no second reader any more.
	//
	// QITS_WEB_BIND, NOT QITS_WEB, and it defaults to NOT BINDING. The same binary runs twice per
	// bootstrap: once on the host, where it builds the payload image and starts a container, and
	// once inside that container, where the phases run. Only the second one may hold the port —
	// the first would be holding the very port the second publishes, and every run would fail on
	// "port is already allocated". So the launcher answers this for the payload, from QITS_WEB,
	// which stays the knob a person sets: QITS_WEB=0 is still no server, no port, no page.
	WebBind bool

	// BootstrapIngress (QITS_BOOTSTRAP_INGRESS): a separate, short-lived bootstrap ingress. It is
	// deliberately not a deployment extra and never joins the standing platform's routing table:
	// it exists only while this command runs.
	BootstrapIngress bool

	// BootstrapIngressPublic (QITS_BOOTSTRAP_INGRESS_PUBLIC): whether to publish the disposable
	// ingress on the platform domain (:80/:443) so the live progress page is reachable at the
	// same URL the normal edge takes over afterwards, rather than on loopback only. On by default;
	// set to false to keep it on loopback, at BootstrapIngressHost.
	//
	// WHETHER PUBLIC MODE IS TLS IS NOT A CONFIGURATION QUESTION, and there is deliberately no
	// knob for it: it depends on whether the certificate volume holds a pair, which is a fact
	// about the machine. See BootstrapIngressMode.
	BootstrapIngressPublic bool

	// BootstrapIngressPort (QITS_BOOTSTRAP_INGRESS_PORT): the loopback host port of the
	// short-lived bootstrap ingress, kept away from the edge.
	BootstrapIngressPort int

	// BootstrapIngressBind (QITS_BOOTSTRAP_INGRESS_BIND): the host-side bind for that ingress.
	// Loopback is the safe default for a bootstrap UI.
	BootstrapIngressBind string

	// BootstrapIngressHost (QITS_BOOTSTRAP_INGRESS_HOST): the only Host header the LOOPBACK
	// ingress accepts, apart from its optional port — the mode QITS_BOOTSTRAP_INGRESS_PUBLIC=false
	// asks for. Public mode answers the domain instead.
	BootstrapIngressHost string

	// BootstrapIngressTTL (QITS_BOOTSTRAP_INGRESS_TTL): how long a retained ingress counts as this
	// run's; an expired one is swept by the next.
	BootstrapIngressTTL time.Duration

	// THERE IS NO DEPLOY REF ANY MORE, and nothing here may derive one.
	//
	// envBranch() answered "environment/<name>" and every deploy pushed it. Deployment is driven
	// by a RELEASE now: qits-ci announces SoftwareRelease per published artifact, qits-deployments
	// turns the docker one into a deployment request and pulls qits/<app>:<version>. The deployer
	// matches no branch — pd_environment lost its branch column outright — so a ref by that name
	// is a branch nothing listens to, and seeding one would leave a dead ref on every repository
	// of every platform this program touches. main is the trunk, a tag is the release, and there
	// is no third ref.

	// given is every name the run was configured with — the .env file's and the environment's,
	// merged as Load merges them — for the properties no knob above maps (Lookup).
	given map[string]string
}

// Lookup is ConfigProvider.getConfig().getOptionalValue(property) for a property no knob maps —
// qits.pg.<role>-password, qits.idp.client.<id>.secret: given, blank being none. It reads the
// same merged sources as the knobs, the .env file included, which is where the Java's
// ConfigProvider found such a property too (the DotEnvConfigSourceProvider is an environment
// source). SmallRye's environment-source rules: the exact name (qits.pg.superuser-password), then
// with every other character an underscore, then upper case (QITS_PG_SUPERUSER_PASSWORD).
func (c BootstrapConfig) Lookup(property string) (string, bool) {
	underscored := nonAlnum.ReplaceAllString(property, "_")
	for _, name := range []string{property, underscored, strings.ToUpper(underscored)} {
		if value, ok := c.given[name]; ok && strings.TrimSpace(value) != "" {
			return value, true
		}
	}
	return "", false
}
