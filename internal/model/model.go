// Package model is which repositories the platform is made of, and what each one is to the
// bootstrap: the Go port of qits-bootstrap-cli's platform/PlatformModel and the static half of
// platform/GoSeed. It is a leaf: it imports nothing of this module, so every other package may
// import it.
//
// Ported from the lists at the top of qits-local-up.sh, comments included: they are the reason
// the order is what it is.
//
// A NAME here is the deployer's APPLICATION name without the qits- prefix — platform-idp is the
// application qits-platform-idp. The 2026-08-08 rename moved the plane INTO the repository names,
// so a name now says which plane its service is on and nothing else has to. The byte-plane split
// moved three of them the other way on 2026-08-10: artifacts, docs (retired, qits-4628) and
// githost are environment services and say so by carrying no plane at all.
//
// The repository is a SECOND name now, and repositories is where the two part company. A name
// here used to be both — the wire alias, the seed image tag and the deployer's application key on
// one side, the git-host repository and the wrapper checkout on the other — and the phase-2
// renames break that in one direction only: the repository is renamed into the
// <component>-<role> grammar while the running platform keeps every name it answers to, which is
// what deployments.yml's application: key exists to pin. So Application derives the identity
// from the name unchanged, Repo answers the repository, and the two differ for exactly the
// entries the table lists.
package model

import (
	"regexp"
	"sort"
	"strings"

	"qits.wohlben.eu/qits-integrations-golib/ids"
)

const (
	// Githost is the git host's model name: githost-goservice (qits-3155). The git host is
	// qits-githost-goservice, the Go service, and it deploys as the application its repository
	// derives — qits-githost-goservice, wire alias <env>-qits-githost-goservice — and serves the
	// host githost (qits-3156). Its own deployments.yml names no other application, and
	// GithostDeclaration stops the boot the day it does, so this constant and that file cannot
	// drift apart unnoticed.
	Githost = "githost-goservice"

	// Workspaces is the workspaces service's model name: workspaces-goservice (qits-3354). It is
	// qits-workspaces-goservice, the Go service that replaced the Java qits-workspaces-service, and
	// it deploys as the application its repository derives — qits-workspaces-goservice, wire alias
	// <env>-qits-workspaces-goservice — and serves the host workspaces (qits-3352). Named the way
	// Githost is.
	Workspaces = "workspaces-goservice"

	// Artifacts is the registry's model name: artifacts-goservice (qits-3560). It is
	// qits-artifacts-goservice, the Go service that serves the host registry in place of the Java
	// qits-artifacts. It deploys as the application its repository derives —
	// qits-artifacts-goservice, wire alias <env>-qits-artifacts-goservice. Named the way Githost
	// is.
	//
	// The Java service is retired and left the wrapper, so the model no longer names it. The seed
	// turns the Go service's copy from it off (QITS_ARTIFACTS_JAVA_ORIGIN=off).
	Artifacts = "artifacts-goservice"

	// Events is the event bus's model name: events-goservice (qits-3707). It is
	// qits-events-goservice, the Go service that replaced the retired Java qits-events-service; it
	// deploys as the application its repository derives (qits-events-goservice, wire alias
	// <env>-qits-events-goservice) and serves the host events. Named the way Githost and
	// Workspaces are.
	Events = "events-goservice"

	// Egress is the outbound gateway's model name: egress-goservice (qits-3709). It is
	// qits-egress-goservice, the Go service that replaced the retired Java qits-egress-service; it
	// deploys as the application its repository derives (qits-egress-goservice, wire alias
	// <env>-qits-egress-goservice) and serves the host egress. Named the way Githost, Workspaces
	// and Events are.
	Egress = "egress-goservice"

	// Certificates is the certificates service's model name: certificates-goservice (qits-3708).
	// It is qits-certificates-goservice, the Go service that replaced the retired Java
	// qits-certificates-service; it deploys as qits-certificates-goservice and serves the host
	// certificates.
	Certificates = "certificates-goservice"

	// Maintenance is the dependency-maintenance service's model name: maintenance-goservice
	// (qits-4039). It is qits-maintenance-goservice, the Go service that replaced the retired Java
	// qits-maintenance-service; it deploys as qits-maintenance-goservice (wire alias
	// <env>-qits-maintenance-goservice) and serves the host maintenance.
	Maintenance = "maintenance-goservice"

	// Orchestrator is the technical-processes orchestrator's model name: orchestrator-goservice
	// (qits-4212). It is qits-orchestrator-goservice, the Go service that replaced the retired
	// Java qits-orchestrator-service; it deploys as qits-orchestrator-goservice (wire alias
	// <env>-qits-orchestrator-goservice) and serves the host orchestrator.
	Orchestrator = "orchestrator-goservice"

	// Release is qits-release, the release flow the train opens its requests at (qits-4061).
	Release = "release"

	// Projects is the projects service's model name: projects-goservice (qits-3398). It is
	// qits-projects-goservice, the Go service that replaced the retired Java
	// qits-projects-service; it deploys as the application its repository derives
	// (qits-projects-goservice, wire alias <env>-qits-projects-goservice) and serves the host
	// projects. Named the way Githost and Events are.
	Projects = "projects-goservice"

	// WorkspaceDaemon is the unified workspace and project agent daemon's model name:
	// workspace-godaemon (qits-4214). It is qits-workspace-godaemon, the Go daemon that replaced
	// the retired Java qits-workspace-daemon and qits-projects-daemon; it publishes qits/workspace.
	WorkspaceDaemon = "workspace-godaemon"

	// NetworkAccess is the network-access service's model name: network-access-goservice
	// (qits-4248). It is qits-network-access-goservice, the Go service that replaced the retired
	// Java qits-network-access-service; it deploys as the application its repository derives
	// (qits-network-access-goservice, wire alias <env>-qits-network-access-goservice) and serves
	// the host network-access.
	NetworkAccess = "network-access-goservice"

	// Deployments is the deployments service's model name: deployments-goservice (qits-4273,
	// qits-4281). It is qits-deployments-goservice, the Go service that replaced the retired Java
	// qits-deployments-service; it deploys as the application its repository derives
	// (qits-deployments-goservice, wire alias <env>-qits-deployments-goservice) and serves the host
	// deployments.
	Deployments = "deployments-goservice"

	// NodesControl is nodes-control, the control service of the nodes network (qits-5767). Its
	// repository, nodes-control-goservice, is of the project nodes and no submodule of the
	// wrapper: see FurtherProjects.
	NodesControl = "nodes-control"

	// Toggles is the feature toggles service's model name: toggles-goservice (qits-4662). It is
	// qits-toggles-goservice, the Go service that replaced the retired Java qits-toggles-service;
	// it deploys as qits-toggles-goservice (wire alias <env>-qits-toggles-goservice) and serves the
	// host toggles.
	Toggles = "toggles-goservice"
)

// Core is the seed: hand-built for the FIRST boot only. On later runs any of these already
// replaced by a qits-deployments deployment is skipped at compose-up, and the deploy loop hands
// the rest over.
//
// qits-platform-idp is in here because every service that enforces machine auth is: a seed
// service that cannot reach an issuer refuses this bootstrap's very first authenticated call.
// qits-deployments is in here because it owns the topology AND the docker socket — nothing can
// create the environment or deploy anything until it answers. It is one component: it replaces
// the qits-cd and qits-serviceregistry pair the seed used to carry.
//
// qits-platform-edge joined on 2026-08-08 and is the reason the set grew rather than moved: the
// EDGE binds the host's only published port and projects deployment endpoints. The CLI uses fixed
// service aliases until that projection is authoritative; a browser uses the published edge port.
//
// oci-postgresql is in here because qits-deployments refuses to boot without the database it
// holds. It is the one member that is not a service of this platform's own making — the image
// adds nothing to upstream postgres — and it is hand-built like the rest. Since qits-4323 it names
// the repository and the image only: the one server that runs from them is PrivatePostgres,
// hand-started by the seed. Unlike the rest it STAYS the seed service: the train never re-deploys
// the database, because reading its spec back from qits-githost (whose storage is this database)
// is a circular dependency that crash-loops it. It is no deploy for that reason
// (BootOrder.SEED_HELD_RESOURCES).
//
// qits-events joined on 2026-08-10, because it is the BUS and the bus is now the only road a
// green build takes. The direct build -> deployer announcement is retired; what is left is outbox
// -> qits-events -> the deployer's durable subscriber. Every hop of that chain has to exist before
// the FIRST deploy phase, and the pipeline used to bring the bus up at phase 46 — six deployables
// after the first one announced. A seeded bus is one more seed image and one more database; the
// alternative is a bootstrap whose first six deployments are announced into nothing.
//
// The byte plane split into three on 2026-08-10, and all three are in the seed. qits-artifacts is
// what qits-platform-artifacts was minus the caches and minus git, and it is an environment
// service again. qits-platform-mirror holds the pull-through caches, so it is where every
// third-party byte a build resolves comes from — a seed publish included, which is why it starts
// before the first one. qits-githost is the git host, and the first push of the boot is a push to
// it: nothing can be built from a repository nothing hosts.
//
// qits-projects joined on 2026-08-21, and it is in the seed because a repository has a NAME. It
// owns the projects, and /git/<projectId>/<repoName> — the one clone url there is — names one of
// them; the registry the url resolves through is the git host's since epic qits-3368. Every
// repository of this platform is created minutes into the boot, so a qits-projects deployed sixth
// of seventeen meant every push of the boot's first half was id-addressed, carried no name onto
// its event, and had to be seeded under a storage id shaped like its own name for anything
// downstream to match it. Seeded, it answers before the first push: the storage ids are minted
// UUIDs, each pairing is registered before its bare is pushed to, and every push of the run is
// name-addressed — see SeedStorageID. Since qits-3398 it is the Go service,
// qits-projects-goservice (Projects), with two databases.
//
// qits-system joined on 2026-10-23 (qits-1547), and it is in the seed because a run needs a
// TARGET. Since the CI step of epic qits-1481 every CI run is a lease on a qits-system target, so
// the first release replay of a bootstrap is the localhost target's or nobody's — and the target
// registers with qits-system, which therefore has to be up with its database, its eventstream
// outbox and its idp client before it. No deployer exists yet to provision any of the three, so
// this boot does, as it does for every seed service.
//
// qits-workspaces joined on 2026-10-30 (qits-889), because phase 1 builds everything the platform
// needs. It is not called during the seed window, but the platform runs it in steady state, and
// step two of the boot is bringing it up as it runs in steady state. Built here, a bootstrap's
// first workspace no longer waits on a release build of the train; deployed again in the train,
// from its release run's image, like every other seed service. Since qits-3354 it is the Go
// service, qits-workspaces-goservice (Workspaces). qits-configuration joined beside it and left
// again with its retirement (qits-1396): the deployer reads its settings store and nothing reads
// qits-configuration, so the boot neither builds, clones nor deploys it.
//
// qits-certificates joined on 2026-11-25 (qits-2524, qits-2645), and it is in the seed so that
// the containers the platform creates from then on can be given its trust anchors. It is the
// platform's own certificate authority: a resources: idp:client service with no database, built
// here like every other Core entry and seed-deployed directly after the idp — every
// seed-deployed application that reads its trust bundle comes after it in SeedDeployed. It
// carries no block in the generated seed STACK, and that is deliberate rather than an oversight
// (ComposeTemplateTest and StackFileTest name the exception where they would otherwise walk every
// Core entry): nothing the compose window brings up dials anything over TLS that needs a trust
// anchor from it — every address on qits-net is a plain wire alias, never the public edge — so
// there is no hand-started container for the deployer to adopt. The deployer creates it fresh,
// through the manual door, once the images are in the store, exactly the way it creates any other
// seed-deployed application with nothing running yet.
//
// qits-network-access joined on 2026-12-06 (qits-2830), and it is in the seed so that the
// platform host can join its own private network before anything pulls from a private name. From
// seed-deploy-artifacts-goservice on, registry.qits.<domain> answers only at the deployed
// registry's VIP on qits-private, which the host's dockerd reaches only through a qits0 node
// tunnel — and that tunnel is handed out by qits-network-access's join door. Deployed in the
// train, it would come too late: its own first deploy is a host pull of the private registry. It
// takes qits-certificates' exception and for the same reason: no block in the seed STACK, because
// nothing in the compose window dials it. The deployer creates it fresh at
// seed-deploy-network-access, with its two databases on the private postgres and its idp client,
// the ordinary way resources: are provisioned.
//
// qits-gateway joined on 2026-12-07 (qits-3284, task T7.1 of qits-3259), and it is in the seed so
// that it holds the tunnel host-join joins (UDP 47812). Its own release decides what it does, not
// this program. The private edge that held the tunnel before it is retired (qits-3261). Like
// qits-network-access it has no block in the seed STACK: nothing in the compose window dials it.
//
// qits-dns joined on 2026-12-07 (qits-3256, task D6), and it is in the seed because it is the
// platform's resolver. Every private service the deployer creates after it resolves through its
// VIP, and the WireGuard peers through its tunnel view on 5300. It is also the zone's record
// writer (QITS_DNS_ZONE_MODE=write) and no edge writes any. It too has no block in the seed STACK:
// in the compose window the bootstrap itself creates the two records dns-records waits for
// (qits-3273), and the deployed qits-dns adopts them. It writes through qits-egress, so its own
// writes start once the train has deployed qits-egress.
//
// The registry is the Go service since qits-3560 (Artifacts): it holds the seed's 443 and every
// publish of the boot goes to it. The Java qits-artifacts left the seed.
//
// qits-maintenance and qits-release joined on 2026-12-17 (qits-4061): the train opens one
// qits-release request per repository, and a consumer's request waits until qits-maintenance knows
// what its producers released. Both have no block in the seed STACK.
var Core = []string{
	Artifacts, Githost, Projects,
	Deployments, "idp", Certificates, Events, "system",
	Workspaces, NetworkAccess, "gateway", "dns", Maintenance, Release,
	"oci-postgresql", NodesControl,
}

// SeedDeployOnly is the Core entries with no block in the generated seed STACK: built here and
// seed-deployed, but never hand-started, because nothing in the compose window dials them. The
// deployer creates each fresh at its seed-deploy- phase. qits-certificates was the first
// (qits-2524, qits-2645), qits-network-access the second (qits-2830), qits-gateway the third
// (qits-3284), qits-dns the fourth (qits-3256), qits-maintenance and qits-release the fifth and
// sixth (qits-4061); see Core.
//
// nodes-control (qits-5767) has no block either, for another reason: the stack would start it as
// qits_<alias>, and it has to have its final name, because it replaces every other service and
// cannot replace itself by another one. The phase nodes-control starts it with docker service
// create.
//
// A member with no release yet is passed by: its seed image is not built (SeedPhases.seedImage),
// and its seed deploy has no version to hand over. Nothing else reads its image, and a repository
// that has never released may hold no Dockerfile at all.
var SeedDeployOnly = map[string]bool{
	NetworkAccess: true, "gateway": true, "dns": true, Maintenance: true, Release: true,
	NodesControl: true,
}

// Reason is a model name with the reason it is listed.
type Reason struct {
	Name   string
	Reason string
}

// DeferredToPhase4 is THE REPOSITORIES PHASE 1 DOES NOT BUILD BECAUSE NOTHING THE BOOT BRINGS UP
// CALLS THEM YET, each with the reason (qits-889). Phase 1 builds everything the platform needs to
// run in steady state; these are left to phase 4 — the release replays and the train — and the
// summary prints this list so the gap is stated rather than discovered. Every other repository the
// model clones is built in phase 1 (SeedPhases.phaseOneBuilds) or is in NotBuilt, and a test holds
// the three together. A frontend of a deferred service is deferred with it: its bundle ships in
// that service's image.
//
// Each is a deploy of the train; qits-egress and qits-toggles joined in qits-3320. NotBuilt is the
// other half: repositories the model clones that the train does not release either.
var DeferredToPhase4 = []Reason{
	// Speech-to-text: nothing on the platform calls it at runtime.
	{"stt-goservice", "speech-to-text — nothing calls it at runtime"},
	// The one public host (qits-3262): people download and redeem there, after the boot.
	{"public", "the public host — nothing in the boot itself calls it"},
	// Telemetry's sink: every service runs without it; its address only collects.
	{"observability-goservice", "the telemetry sink — every service runs without it"},
	// Technical processes (the deletion run); a caller of four peers nothing calls (qits-4212).
	{Orchestrator, "technical processes — a scheduled caller nothing waits on"},
	// The outbound gateway (qits-3320, qits-3709): the train deploys it. Until then the bootstrap
	// writes the two records it needs (dns-records) and the seed qits-certificates orders at
	// Hetzner directly.
	{"egress-goservice", "the outbound gateway — the train deploys it; until then the seed calls Hetzner directly"},
	// Feature toggles (qits-3320, qits-4662): of its callers, qits-orchestrator is deferred itself
	// and qits-landing-app is not deployed.
	{Toggles, "feature toggles — no service the boot brings up reads one"},
}

// NotBuilt is THE REPOSITORIES THE MODEL CLONES THAT ARE NOT DEFERRED WORK AT ALL, each with the
// reason (qits-889). DeferredToPhase4 is the satellites phase 1 skips because their turn is later;
// these get no turn: the train releases none of them (qits-4841). The summary prints both, each
// under its own heading.
var NotBuilt = []Reason{
	// The web app at the door (qits-4841): the boot reads the repository for its pacts and does
	// not host it (ReadOnlyRepos), so the train cannot release it.
	{"landing-app", "the web app at the door — read for its pacts only"},
	// qits/workspace-editor: no consumer since qits-1152.
	{"oci-workspace-editor", "qits/workspace-editor — no consumer since qits-1152"},
}

// ReasonOf is the reason a list gives for a name, and false when the list does not name it.
func ReasonOf(list []Reason, name string) (string, bool) {
	for _, entry := range list {
		if entry.Name == name {
			return entry.Reason, true
		}
	}
	return "", false
}

// SeedDeployed is the seed images the deployer puts live BEFORE the first build — at their real
// release tag, through its manual door, so the platform runs as it does in steady state before
// this host's runner is started and before the first release replay is asked for.
//
// It is Core in deploy order (BootOrder), less two, and written out rather than read off the
// derivation because the seed deploys run before the train is planned. The postgres server is
// never deployed at all (see BootOrder.SEED_HELD_RESOURCES). qits-deployments stays where it is,
// LAST of the train: its own deployment is the self-update handoff, and nothing may follow it. No
// edge is among them: the edges are retired (qits-3261), and each service serves its own name.
//
// Each of them is deployed a SECOND time in the train, from the image its release run builds: a
// seed image is the release's code built by this run rather than by the release's own run, and
// the train is where the release image replaces it.
//
// qits-certificates sits directly after the idp (qits-2524, qits-2645): it is the platform's own
// certificate authority, and every application that hands its trust bundle to the containers it
// creates (the deployer, workspaces, agents, projects) finds it already deployed. Unlike the rest
// it has no hand-started container in the seed stack to be adopted from: the deployer creates it
// fresh here, the same way it would for any ordinary application with nothing running yet.
//
// qits-network-access sits before qits-gateway (qits-2830): its image is pulled while the seed
// registry still serves on this host's 443, and host-join, after names-ready, calls its join API
// to give this host its qits0 tunnel. Like qits-certificates it has no hand-started container to
// adopt: the deployer creates it fresh.
//
// qits-gateway sits after qits-network-access (qits-3284): it takes its peers from it, and it
// holds UDP 47812, the tunnel host-join joins.
//
// qits-dns sits directly after qits-events (qits-3256, D6): it reads its routes and projects off
// the bus and holds an idp client. Until it has read the log to the head once, it answers every
// name in the zone SERVFAIL; so moving it earlier would not let the services before it resolve
// sooner.
//
// qits-maintenance and qits-release (qits-4061) are listed here for their seed images and
// records, but deployed apart: see SeedDeployedForTheTrain.
//
// nodes-control is the first of all (qits-5767): every deployment goes through it, its own
// included, so a way that does not work shows here, before any other service was touched.
var SeedDeployed = []string{
	NodesControl,
	"idp", Certificates, Projects, Workspaces, Events, "dns",
	Githost, "system", NetworkAccess, "gateway", Maintenance, Release,
	Artifacts,
}

// SeedDeployedForTheTrain is the seed deploys the train needs, after this host's target is
// connected (qits-4061). The train releases through qits-release, which runs its steps on a
// target, and waits on qits-maintenance, which reads the registry. So both go live after the
// registry's seed deploy and the target, just before the train.
var SeedDeployedForTheTrain = []string{Maintenance, Release}

// SeedDeployedAfterHostJoin is the seed deploy that waits for host-join (qits-3273). The seed
// registry (qits-artifacts-goservice since qits-3560) serves registry.qits.<domain> on the host's
// 443, and its seed deploy removes it. Until the host has joined, that 443 is the only way the
// host's docker daemon reaches the registry; after it, the daemon reaches the deployed registry
// through the qits0 tunnel.
const SeedDeployedAfterHostJoin = Artifacts

// There is no platform plane, and this is where it used to be listed.
//
// A service was once one of two kinds. An ENVIRONMENT service got a copy per tier and answered at
// <env>-<app>; a PLATFORM service was one process for the whole estate and answered at the bare
// <app>, because there was nothing to qualify it against. That second kind is deleted: every
// service is an ordinary service in the one environment, so every address is <env>-<app> and
// WireAlias needs no branch.
//
// What the list cost while it survived the plane it named. Nine entries kept answering "bare"
// after the plane was gone, so this program still named those seed services — and still minted
// their idp clients — at addresses that resolve nowhere. It was invisible because nothing here
// runs against a live platform except a bootstrap, and the last one predated the cutover.
//
// The client ids move with it, and that is the part to sequence. SeedPhases.idpClients uses
// WireAlias as a client id and compares it for equality against the row already in the
// deployer's registry, so these nine are qits-<app> on a live platform and become <env>-qits-<app>
// here. Against a COLD platform there is nothing to collide with, which is the acceptance test
// this change is written for. Against a warm one it mints a second client beside the live row,
// and that is a cutover to run deliberately rather than a consequence to discover.

// MavenGroupPath is the group every qits jar is published under.
const MavenGroupPath = "eu/wohlben/qits"

// ReadOnlyRepos is the repositories this run READS and never hosts, deploys or replays — cloned
// by the sources phase beside the platform's own (RunState.platformRepos) and named nowhere else.
//
// They exist because a seed image build resolves every qits coordinate its poms pin, test scope
// included, out of the run's own file repository (qits-889), and some of those coordinates are
// cut from repositories that are no part of the platform's pipeline:
//
//   - qits-bootstrap-gocli and qits-landing-app are pact CONSUMERS, so their pacts/ at the
//     pinned release is the only source of a <consumer>-pacts-<provider> jar a seed build pins.
//     On 2026-12-24 no pom or go.mod of the wrapper pins one of either (the providers verify
//     the deployed pacts through qits-maintenance instead), so seed-pacts packs nothing from
//     them; they are cloned anyway, so a pin that comes back finds its source.
//
// qits-bootstrap-gocli is this program (qits-4295). It is read only for the same reason the Java
// CLI it replaces, qits-bootstrap-cli, was: a person runs it from a clone of main, nothing deploys
// or pins it, and a platform that hosted it would push it to its git host and replay its release
// for nothing. qits-bootstrap-cli itself is retired (RetiredRepos), so it is never cloned, before
// its archiving and after.
//
// qits-platform-access-monorepo was the third until qits-3494. It is still a pact consumer and
// the producer of the qits binary qits-workspace-oci pins, and phase 1 still seeds both from their
// pinned releases. But it also deploys an application — qits-platform-access-mcp-service, from its
// deployments.yml — and a read-only repository derives no deploy, so a cold boot left the MCP
// service down. A train deploy pushes main and the release tag to the platform git host and
// replays the release there, so the repository is the platform's to host now, like every other
// deployable.
//
// The Java git host (qits-githost-service) was read here for its golden masters until every
// consumer pinned the Go git host's (qits-3299); it is read no more. Kept out of the platform's
// repositories on purpose: those get a git-host repository, a main push and an inventory row, and
// none of these is this platform's to host.
//
//   - public-ingress-golib is a library that nodes-control is built with (qits-5767). It is of the
//     project public, whose service, the public ingress, a new platform does without.
var ReadOnlyRepos = []string{"bootstrap-gocli", "landing-app", "public-ingress-golib"}

// FurtherProject is a project of the platform beside Project, with the repositories of it that a
// platform needs.
type FurtherProject struct {
	// Slug is the project's name and slug.
	Slug string
	// Description is what the bootstrap gives the project it creates.
	Description string
	// Repositories is model names.
	Repositories []string
}

// FurtherProjects is THE ONE LIST OF THE PROJECTS BESIDE qits THAT A PLATFORM DOES NOT WORK WITHOUT
// (qits-5767). Their repositories are no submodules of the wrapper, so nothing derives them:
// sources clones them from the git org, git-repos hosts them under their own project, and the
// train releases them like any other. Another project is added here.
//
// The project's own wrapper (nodes-nodes) is not listed: qits-projects makes it with the project, as it
// makes qits-qits. sources clones the real one too, for its project.yml (qits-5916).
var FurtherProjects = []FurtherProject{
	{Slug: "nodes", Description: "The machines of the platform and the network between them.",
		Repositories: []string{NodesControl}},
}

// WrapperOf is the name of a project's wrapper repository.
func WrapperOf(slug string) string { return slug + "-" + slug }

// Wrapper is the name of the project's wrapper repository.
func (p FurtherProject) Wrapper() string { return WrapperOf(p.Slug) }

// FurtherRepositories is the model names of FurtherProjects' repositories.
func FurtherRepositories() []string {
	var names []string
	for _, project := range FurtherProjects {
		names = append(names, project.Repositories...)
	}
	return names
}

// ProjectOf is the slug of the project that a repository belongs to: its FurtherProject's, else
// Project.
func ProjectOf(name string) string {
	for _, project := range FurtherProjects {
		for _, repository := range project.Repositories {
			if repository == name {
				return project.Slug
			}
		}
	}
	return Project
}

// ArchivedPrefix names an archived repository (qits-3743). Archiving removes a repository from
// the wrapper's .gitmodules, which already drops it from the bootstrap's build list; any entry
// carrying this prefix that still sits in a wrapper checkout is skipped as defense-in-depth so it
// is never cloned, hosted, replayed or deployed.
const ArchivedPrefix = "archived_"

// lastPathSegment is a name, or a submodule path's last segment, with trailing slashes off.
func lastPathSegment(name string) string {
	trimmed := strings.TrimRight(name, "/")
	if slash := strings.LastIndexByte(trimmed, '/'); slash >= 0 {
		return trimmed[slash+1:]
	}
	return trimmed
}

// IsArchivedRepository is whether a repository name (or the last segment of a submodule path)
// starts with ArchivedPrefix (qits-3743).
func IsArchivedRepository(name string) bool {
	return name != "" && strings.HasPrefix(lastPathSegment(name), ArchivedPrefix)
}

// RetiredRepos is the repositories the wrapper still declares that the boot no longer brings up
// (qits-4264). They are skipped exactly like an archived entry: never cloned, hosted, replayed or
// deployed.
//
// qits-toggles-service is replaced by Toggles (qits-4662). While the wrapper declares both, a boot
// would otherwise deploy both.
//
// qits-docs-service is retired (qits-4628): Artifacts serves the docs bundles itself.
//
// qits-system-runner-daemon and qits-runner-javalib, the Java runner and its library, are retired
// (qits-4858): every target runs qits-system-runner-godaemon. No other repository consumes
// either, so a boot is the same with their submodules and without them.
//
// qits-eventstream-javalib and qits-userflows-javalib are retired the same way (qits-4978): every
// service is a Go service, and no pom resolves either library any more.
//
// qits-bootstrap-cli, qits-bootstrap-javalib and qits-containers-javalib are the Java bootstrap,
// its boot-order library and its docker driver, retired by this Go port (qits-4295). Nothing else
// links the two libraries: the only pom that pins qits-containers-driver or qits-bootstrap-graph
// is qits-bootstrap-cli's, and no seed build pins qits-bootstrap-cli-pacts-<provider> any more.
// Listed here they are skipped while the wrapper still declares them; archiving then removes them
// from .gitmodules, or leaves them under ArchivedPrefix, and either is skipped the same way.
//
// qits-mirror-node-daemon, the Java node mirror, is retired the same way (qits-5049): the nodes run
// qits-mirror-node-godaemon, and a qits-system that still pins the Java image stops the boot.
//
// qits-onboarding-goservice is retired (qits-5483): the idp connects people's devices, and no go.mod
// pins its golden masters any more.
//
// qits-integrations-quarkus-javalib is retired (qits-5673): every service is a Go service, and no
// pom resolves any of its jars any more.
var RetiredRepos = map[string]bool{
	"qits-toggles-service": true,
	"qits-docs-service":    true, "qits-system-runner-daemon": true, "qits-runner-javalib": true,
	"qits-eventstream-javalib": true, "qits-userflows-javalib": true,
	"qits-bootstrap-cli": true, "qits-bootstrap-javalib": true, "qits-containers-javalib": true,
	"qits-mirror-node-daemon": true, "qits-onboarding-goservice": true,
	"qits-integrations-quarkus-javalib": true,
}

// IsRetiredRepository is whether a repository name (or the last segment of a submodule path) is
// in RetiredRepos (qits-4264).
func IsRetiredRepository(name string) bool {
	return name != "" && RetiredRepos[lastPathSegment(name)]
}

// IsArchivedSubmodule is whether a wrapper submodule declaration names an archived repository —
// by its resolved repository name, its section name, or its path's last segment (qits-3743) — or
// a retired one (qits-4264).
func IsArchivedSubmodule(entryName, path, repositoryName string) bool {
	return IsArchivedRepository(repositoryName) || IsArchivedRepository(entryName) ||
		IsArchivedRepository(path) || IsRetiredRepository(repositoryName) ||
		IsRetiredRepository(entryName) || IsRetiredRepository(path)
}

// IsExcludedFromBuild is whether a wrapper submodule repository is excluded from the bootstrap's
// hosted build list: ReadOnlyRepos (read, never hosted), archived (defense-in-depth, qits-3743)
// or retired (qits-4264).
func IsExcludedFromBuild(repositoryName string) bool {
	if repositoryName == "" || IsArchivedRepository(repositoryName) || IsRetiredRepository(repositoryName) {
		return true
	}
	for _, readOnly := range ReadOnlyRepos {
		if Repo(readOnly) == repositoryName {
			return true
		}
	}
	return false
}

// SourceNameOf is the model name of a repository, by its repository name — NameOf for the
// pipeline's and the bare name for ReadOnlyRepos — or false for a name that is no qits
// repository. Whether the run clones it is membership's question (Estate.SourceRepos).
func SourceNameOf(repository string) (string, bool) {
	if name, ok := NameOf(repository); ok {
		return name, true
	}
	for _, readOnly := range ReadOnlyRepos {
		if Repo(readOnly) == repository {
			return readOnly, true
		}
	}
	return "", false
}

// RepoPath is the FALLBACK answer to where a repository sits in the wrapper — the archetype
// layout, derived from the name. The wrapper's own .gitmodules is the authority, read by
// GitModules and asked first by RunState.wrapperCheckout.
//
// A name cannot say where a repository sits, and the component layout is where that stops being
// a harmless approximation. components/<component>/<repo> groups by the component a repository
// belongs to, and that is not derivable: qits-spa-ci belongs to qits-ci. So this method answers
// only when the wrapper declares nothing — a wrapper this machine has not cloned yet, or a
// repository that is no submodule of it — and then it names the old shape's role directory
// holding the repository under its CURRENT name. Since the renames no wrapper on disk has that
// pairing, which is the point: only a machine with no wrapper at all may reach this, and the
// wrapper phase clones one before anything is built.
//
// A wrong path here used to be silent. The sources phase fell back to GitHub whenever the wrapper
// path was not a checkout, so a misspelling ignored local commits and cloned last week's platform
// instead — and after the layout flip that would have been EVERY repository. It is loud now,
// twice over: a directory that exists, holds something and is not a checkout stops the boot, and
// so does a module the wrapper DECLARES whose directory holds no checkout while its siblings do.
// An absent directory is still answered by the org URL when the wrapper has no submodules
// initialised at all — git leaves an empty one at every gitlink of a wrapper cloned without them,
// which is exactly what a cold start has.
func RepoPath(name string) string {
	switch name {
	case "workspace-godaemon", "workspaces-runner-daemon", "system-runner-godaemon",
		"mirror-node-godaemon":
		return "daemons/" + Repo(name)
	case "oci", "oci-postgresql", "oci-workspace", "oci-workspace-editor":
		return "images/" + Repo(name)
	// Framework glue is shared code, so the integrations sit in libs/ like any other lib — and so
	// does the byte plane's own, a library by the same test: three services consume it and it is
	// not deployed.
	case "containers-driver", "bootstrap-javalib", "integrations-angular":
		return "libs/" + Repo(name)
	}
	// Anything served at a URL is a frontend, and there is one spelling now. It was two while a
	// client took its service's PLANE as well as its component — qits-spa-artifacts the first way,
	// qits-platform-spa-mirror the second — and the plane is gone, so every client is spa-<x>. The
	// model key is what is tested here; the angular project inside those five repositories is still
	// named the old way and moves on its own.
	if strings.HasPrefix(name, "spa-") {
		return "frontends/" + Repo(name)
	}
	return "services/" + Repo(name)
}

// GoSeedImages is the seed images whose build is a Go build (qits-3155): their Dockerfile
// resolves Go modules, not jars, so the seed points them at GoSeed's sources rather than at the
// Maven file repository, and no pom of theirs is read.
var GoSeedImages = map[string]bool{
	Githost: true, Workspaces: true, Artifacts: true, Events: true, Certificates: true,
	Projects: true, Deployments: true, "idp": true, "system": true, NetworkAccess: true,
	"gateway": true, "dns": true, Maintenance: true, Release: true, NodesControl: true,
}

// GoSeedImage is whether this seed image is built with Go — see GoSeedImages.
func GoSeedImage(name string) bool { return GoSeedImages[name] }

// DockerfilePath is where a repository keeps the Dockerfile its seed image is built from,
// relative to its own root.
//
// A service keeps it in docker/ beside the other build files. An image repository IS the
// Dockerfile, so it keeps it at the root — and its own pipeline config says -f Dockerfile, which
// is the answer this method has to agree with. The path used to be a literal in
// SeedPhases.seedImage, where the first repository that spelled it differently would have failed
// with "no such file" minutes into a run.
func DockerfilePath(name string) string {
	if name == "oci-postgresql" {
		return "Dockerfile"
	}
	return "docker/Dockerfile"
}

// MavenModule is the maven modules of a repository the seed publishes, comma-separated as maven's
// own -pl takes them, or empty when it publishes the repository whole.
//
// A service repository publishes the one module its consumers need. Publishing it whole would
// build the service itself to hand over a data module: minutes of native-image work for bytes
// nobody asked for. qits-githost was the first entry, for its githost-events vocabulary, until
// qits-3182: no consumer pins that module any more, so the seed skips it.
//
// The daemons' protocol jars left with the CI runner (qits-1547), qits-ci (qits-4058) and the
// Java system runner (qits-4858).
//
// SeedPhases turns this into -pl <modules> -am, and -am is not optional: it carries the ROOT POM
// with the modules, and an artifact whose parent the registry does not hold resolves nowhere.
func MavenModule(name string) string {
	if name == "platform-access-monorepo" {
		return "platform-access-cli-binary"
	}
	return ""
}

// repositories is the repositories whose git-host name is not their application name. Every
// entry is a phase-2 rename: the repository moved into the <component>[-<modifier>]-<role>
// grammar and nothing on the running platform moved with it.
//
// Keyed by the application name, because that is the one that never moves. The published
// coordinates the renamed repositories carry — eu.wohlben.qits:qits-containers-driver,
// @qits/angular, qits/build-images/*, qits/workspace-base — are independent of both names and
// stay where they are. qits/qits-oci-postgresql-private follows the application name, because the
// release check requires it (qits-4323).
//
// oci-postgresql is the entry that shows why the two names cannot be one. Its name is in the
// seed image tag qits/oci-postgresql:latest the generated stack names; its repository is
// qits-database-oci; and its application is qits-oci-postgresql-private (see
// spelledApplications).
//
// The plane is gone from both halves. A service's repository once said
// <component>-platform-<role> and its application answered at a bare qits-<app>; the
// repositories were renamed and the applications followed, so a model key is now simply the
// component and nothing decides a plane. The application name is still the wire alias, the
// container name and the client id — it just has one shape.
//
// The daemon keeps one name: it is already in the grammar (qits-workspace-godaemon).
var repositories = map[string]string{
	"oci":                  "qits-build-images-oci",
	"oci-postgresql":       "qits-database-oci",
	"oci-workspace":        "qits-workspace-oci",
	"oci-workspace-editor": "qits-workspace-editor-oci",
	"containers-driver":    "qits-containers-javalib",
	"integrations-angular": "qits-integrations-angular-jslib",

	// The environment tier's services. The registry is the Go service (qits-3560), model
	// Artifacts by the plain derivation.
	// THE CERTIFICATES SERVICE IS THE GO SERVICE (qits-3708): qits-certificates-goservice, model
	// Certificates by the plain derivation. The Java qits-certificates-service is retired and no
	// part of the boot's model any more.
	// THE NETWORK-ACCESS SERVICE IS THE GO SERVICE (qits-4248): qits-network-access-goservice,
	// model NetworkAccess by the plain derivation. The Java qits-network-access-service is retired
	// and no part of the boot's model any more.
	// THE GIT HOST IS THE GO SERVICE (qits-3155): qits-githost-goservice, model Githost by the
	// plain derivation.
	// THE TELEMETRY SINK IS THE GO SERVICE: qits-observability-goservice, model
	// observability-goservice by the plain derivation. So is speech-to-text: qits-stt-goservice,
	// model stt-goservice. The Java ones are retired (qits-4784).
	// THE PROJECTS SERVICE IS THE GO SERVICE (qits-3398): qits-projects-goservice, model Projects
	// by the plain derivation. The Java qits-projects-service is retired and no part of the boot's
	// model any more.
	// THE WORKSPACES SERVICE IS THE GO SERVICE (qits-3354): qits-workspaces-goservice, model
	// Workspaces by the plain derivation. The Java qits-workspaces-service is no part of the
	// boot's model any more.
	// THE DIRECT-ACCESS CHAIN'S THREE (qits-3256, qits-3259, qits-3262). Their deployments.yml
	// names the application without the role, so without an entry here the train would deploy and
	// wait for qits-dns-service, a row the deployer never writes.
	"dns":     "qits-dns-service",
	"gateway": "qits-gateway-service",
	"public":  "qits-public-service",
	// THE OUTBOUND GATEWAY IS THE GO SERVICE (qits-3709): qits-egress-goservice, model
	// egress-goservice by the plain derivation.
	// THE FEATURE TOGGLES ARE THE GO SERVICE (qits-4662): qits-toggles-goservice, model Toggles by
	// the plain derivation. The Java qits-toggles-service is retired.
	// And one more (qits-3493): qits-release-service declares the application qits-release, so
	// without an entry the train waited for qits-release-service.
	"release": "qits-release-service",

	// What used to be the platform tier. Both halves of the plane have moved: these repositories
	// dropped the -platform- modifier and their applications dropped the qits-platform- prefix, so
	// there is nothing left here to distinguish them from the nine above. They are kept as a block
	// only because the history is worth reading.
	// THE IDP IS THE GO SERVICE (qits-4785). Its application is not derived from "idp": see
	// spelledApplications. The Java qits-idp-service is retired and archived.
	"idp": "qits-idp-goservice",
	// THE ORCHESTRATOR IS THE GO SERVICE (qits-4212): qits-orchestrator-goservice, model
	// Orchestrator by the plain derivation. The Java qits-orchestrator-service is retired and no
	// part of the boot's model any more.
	// THE TARGETS' OWNER IS THE GO SERVICE (qits-4784). Its application is spelled in
	// spelledApplications too. The Java qits-system-service is retired and archived.
	"system": "qits-system-goservice",
	// THE DEPLOYER IS THE GO SERVICE (qits-4273, qits-4281): qits-deployments-goservice, model
	// Deployments by the plain derivation. The Java qits-deployments-service is retired and
	// archived, and no part of the boot's model any more.
	// THE EVENT BUS IS THE GO SERVICE (qits-3707): qits-events-goservice, model Events by the
	// plain derivation. The Java qits-events-service is retired and no part of the boot's model
	// any more.

	// The frontends. Both old spellings collapse into one: a client's repository takes its
	// SERVICE's component and plane, whether the model spelled it spa-<x> or platform-spa-<x>.
	// qits-spa-events and qits-spa-deployments are the pair that shows it — their services moved
	// plane on 2026-08-17 and the clients follow them here. The model name each of them is keyed
	// by moved for neither. All but these two retired with epic qits-3038, when their services
	// stopped serving a client, and left this map with the wrapper's .gitmodules.
	// qits-projects-frontend left with the Java qits-projects (qits-3398).
	"spa-workspaces": "qits-workspaces-frontend",
	"spa-idp":        "qits-idp-frontend",

	// The repositories of other projects, which have no qits- prefix (qits-5767): see
	// FurtherProjects and ReadOnlyRepos.
	NodesControl:           "nodes-control-goservice",
	"public-ingress-golib": "public-ingress-golib",
}

// Repo is the repository this name is hosted and checked out as — the git-host repository, the
// name a clone url carries, the wrapper's .gitmodules entry and the directory a source is cloned
// into. It is the application name for everything the renames have not reached, and repositories
// for everything they have.
func Repo(name string) string {
	if repository, ok := repositories[name]; ok {
		return repository
	}
	return "qits-" + name
}

// Application is the APPLICATION name: what the platform answers to — the wire alias peers dial,
// the container the deployer manages, the settings rows, the seed image tag. It is derived from
// the model name and nothing else, so a repository rename cannot move it. A renamed repository
// says the same thing from its own side, with application: in its .config/qits/deployments.yml,
// and the two have to agree.
func Application(name string) string {
	if application, ok := spelledApplications[name]; ok {
		return application
	}
	return "qits-" + name
}

// DataVolume is the deployer's derivation of an application's `volumes: private:data` volume,
// <application>-data: qits-oci-postgresql-private-data for PrivatePostgres. seed-postgres makes that
// one and the check before a run looks for it, so both ask here.
func DataVolume(name string) string { return Application(name) + "-data" }

// spelledApplications is the applications a model name does not spell, because the repository
// releases more than one kind (qits-3494). qits-platform-access-monorepo releases the qits
// binary, its pin jar and the MCP service image, and its deployments.yml spells the one
// application among them: qits-platform-access-mcp-service. Its model name keeps naming the
// repository — phase 1 reads the binary pin and the pacts from it by that name — and the train's
// deploy waits for the row of the application its file spells.
//
// qits-database-oci spells qits-oci-postgresql-private, its one server since the public one went
// (qits-4323): oci-postgresql keeps naming the repository and its image.
//
// The Go idp and the Go qits-system spell qits-idp-goservice (qits-4785) and qits-system-go
// (qits-4784), because each ran beside the Java service it replaced.
//
// nodes-control is of another project, so its application has no qits- prefix (qits-5767).
//
// SeedSiblingsTest compares every application of the model with the deployments.yml that
// declares it (qits-4789).
var spelledApplications = map[string]string{
	"platform-access-monorepo": "qits-platform-access-mcp-service",
	"oci-postgresql":           "qits-oci-postgresql-private",
	"idp":                      "qits-idp-goservice",
	"system":                   "qits-system-go",
	NodesControl:               "nodes-control",
}

// NameOf is the model name a git-host repository belongs to — the inverse of Repo: the
// repositories entry, else the repository without its qits- prefix, and false for a name with
// neither. It is what turns a .gitmodules entry (which names the frontend REPOSITORY) into a
// checkout this run can read. Whether the platform HAS that repository is not this method's
// question any more: membership is the wrapper's (RunState.platformRepos, Estate.Repos).
func NameOf(repository string) (string, bool) {
	for name, repo := range repositories {
		if repo == repository {
			return name, true
		}
	}
	if strings.HasPrefix(repository, "qits-") {
		return strings.TrimPrefix(repository, "qits-"), true
	}
	return "", false
}

// Project is the one project every platform repository belongs to; the bootstrap creates it
// (qits-3398).
const Project = "qits"

// ProjectHasEnvironments is false: the qits project has environments disabled, so its apps are
// <app>.qits.<domain>. Hardcoded by owner decision 2026-10-01; an edge /.well-known may replace it
// someday.
const ProjectHasEnvironments = false

// InnermostDoor is the innermost door of this platform's project — the parent of every app host —
// and the one place the hostname shape is chosen: <env>.<projectAuthority> for a project with
// environments, <projectAuthority> for one without. Login and the closing report both compose
// through it.
func InnermostDoor(environment, projectAuthority string) string {
	return InnermostDoorOf(ProjectHasEnvironments, environment, projectAuthority)
}

// InnermostDoorOf is the same, for either shape; InnermostDoor passes the constant.
func InnermostDoorOf(hasEnvironments bool, environment, projectAuthority string) string {
	if hasEnvironments {
		return environment + "." + projectAuthority
	}
	return projectAuthority
}

// SeedStorageID is A FRESH STORAGE ID for a platform repository's bare — the key PUT /git/<id>
// uses, which is qits-githost's alone and never a clone url.
//
// It is a minted UUID, which is what the ruling of 2026-08-21 says a storage id is: opaque, and
// unrelated to the name the platform addresses the repository by. The public identity is
// (projectId, repoName) and the git host's registry is its only authority, so a storage id shaped
// like a name would be one more place a name is spelled — and a second project holding a
// repository of the same name would collide in the store.
//
// Every call mints, and Boot.storageId is the one place that remembers. The pairing is recorded
// per run (REPO_ID_<NAME> in .qits-bootstrap.env) as each bare is created and read back at
// recorded-state, so a resumed or repeated run addresses the bares it made rather than minting a
// second set beside them. Nothing else may call this method: an id derived twice is two bares.
//
// What made a UUID reachable is qits-projects being in the seed (Core). It answers before the
// first push, so git-repos registers each (uuid, name) pair the moment it creates the bare and
// every push of the run is name-addressed — which is what puts repoName on each push's event, so
// a consumer matches it by name rather than by the id.
//
// It takes no repository name, and the absence is the point: a mint that read one would be a
// derivation someone could repeat.
func SeedStorageID() string {
	return ids.New().String()
}

// WireAlias is the wire alias: the address peers dial, and the name a cutover finds its
// predecessor by. It is the deployer's PdNetworks.alias, restated here because the seed
// containers have to answer to the same names the deployed ones will — a run-arg that injects
// http://prod-qits-system:8080 is wrong for the minutes before qits-system is deployed unless the
// seed qits-system is already reachable under that name.
//
// It is <env>-<app> for every application — prod-qits-system, dev-qits-idp — and the qualifier is
// what lets two tiers hold one application's address on the network they share.
//
// It used to have a second arm and does not need one. A platform service kept the bare
// qits-<app>, because one instance has nothing to qualify it against; deleting that plane left
// one rule. The branch outlived the plane by long enough to matter: it went on naming nine seed
// services at bare addresses after the live estate had stopped answering on any of them.
//
// This is also the idp CLIENT ID, which is why the collapse is a cutover and not a tidy-up.
// SeedPhases.idpClients creates a client under this name and compares it for equality against the
// deployer's registry, so the nine move from qits-<app> to <env>-qits-<app>. Cold, there is
// nothing to collide with. Warm, it mints a second client beside the live row and every deployed
// peer still holds a credential for the first — a 401 whose cause is unreadable from either end.
func WireAlias(name, envName string) string {
	return ApplicationWireAlias(Application(name), envName)
}

// ApplicationWireAlias is WireAlias for an application as its deployments.yml spells it
// (estate.Estate.Application), which is the name the deployer derives the service from. A train
// deployable's file may spell another name than its model name does: qits-landing-app's says
// qits-landing (qits-5129).
func ApplicationWireAlias(application, envName string) string {
	return envName + "-" + application
}

// PrivateNetwork is the encrypted overlay a private application lives on — the deployer's
// qits.deployments.swarm.private-network, shipped as qits-private. Spelled once, here, because
// the stack file, the network phase (Boot.PRIVATE_NETWORK) and the resolver-edge lookup
// (PrivateEdgeResolvers) all have to name the same network.
const PrivateNetwork = "qits-private"

// PrivateExposureApps is the seed applications whose own .config/qits/deployments.yml says
// exposure: private (qits-2811) — model names, so Artifacts is the registry. Read off those files
// at the 2026-12-05 releases: every seed application but two. qits-edge is the public door and
// says no exposure at all (public is the default). And oci-postgresql names the database
// repository, not a server: its one server is PrivatePostgres, which the stack file puts on
// PrivateNetwork itself.
//
// Restated rather than read, and that is a choice with a cost. Nothing in this program parses a
// deployments.yml — the deployer reads it at the release tag, and the boot only hands the tag
// over — and the seed stack is generated before any phase could read one at the right ref. So the
// answer is a table, and a table goes stale the day an application changes its exposure: a seed
// twin of a newly private application would stand on qits-net alone, and its successor on
// qits-private alone, with nothing in between until the train replaces the twin. Move this list
// in the same change that moves an application's exposure. PlatformModelTest holds it to Core so
// that a new seed application is a failing test, not a silent public default.
//
// What the list decides is two things and no more: which seed services join PrivateNetwork as
// well as qits-net (SeedNetworks), and which labels the edge latch may move onto a public name
// (PublicLabel).
var PrivateExposureApps = map[string]bool{
	"idp": true, Certificates: true, Projects: true, Workspaces: true, Events: true,
	Artifacts: true, Githost: true, "system": true, Deployments: true, NetworkAccess: true,
	"gateway": true, "dns": true, Maintenance: true, Release: true, NodesControl: true,
}

// PrivateExposure is whether the application named is exposure: private — see
// PrivateExposureApps.
func PrivateExposure(name string) bool { return PrivateExposureApps[name] }

// PrivatePostgres is the platform's one postgres server (qits-2175, qits-3210, qits-4323),
// qits-oci-postgresql-private: the application qits-database-oci declares, from the image
// qits/qits-oci-postgresql-private, on PrivateNetwork alone, with its own
// qits-oci-postgresql-private-data volume. Every application keeps its data here; the public
// server is gone (owner ruling 2026-12-21).
//
// It is no Core entry, and that is deliberate. Core is what the boot builds and clones, one
// repository each; the repository and image are oci-postgresql's, so nothing is built for this
// name. It is a seed STACK service all the same — see SeedStack — because the deployer finds a
// server through the swarm service under its alias (or the seed stack's qits_<alias>), and a
// private seed deploy that finds none fails before it provisions anything.
const PrivatePostgres = "oci-postgresql-private"

// SeedStack is every service the generated seed stack may carry: Core less oci-postgresql, which
// is a repository and an image and no server (qits-4323), plus PrivatePostgres. It is what
// PipelinePhases.seedPlan walks to decide what the stack deploys, leaves to the deployer, or
// retires.
var SeedStack = func() []string {
	stack := make([]string, 0, len(Core))
	for _, name := range Core {
		if name != "oci-postgresql" {
			stack = append(stack, name)
		}
	}
	return append(stack, PrivatePostgres)
}()

// PublicLabel is whether the edge latch may move this label onto its public name: the label's
// application is known and is not private. A private application's public name resolves to the
// private edge, whose address exists only inside the WireGuard tunnel and behind qits-dns's VIP —
// neither of which this run's own container resolves through — while its wire alias answers on
// PrivateNetwork, which the network phase joins. So a private label stays on its alias for the
// whole run.
//
// A label this model cannot place is answered false too: staying on the alias is the one choice
// that can never strand a call on a name nothing here resolves.
func PublicLabel(label string) bool {
	name, ok := NameOfLabel(label)
	return ok && !PrivateExposure(name)
}

// NameOfLabel is the model name a browser label belongs to — the inverse of BrowserLabel, with
// registry for the registry, Artifacts (EdgeApps) — or false for a label no Core application
// publishes.
func NameOfLabel(label string) (string, bool) {
	if label == "registry" {
		return Artifacts, true
	}
	for _, name := range Core {
		if BrowserLabel(name) == label {
			return name, true
		}
	}
	return "", false
}

// SeedNetworks is a seed service's whole networks: block, in the stack file's own words.
//
// The short form, because a seed service's NAME is already the address every consumer is
// configured with — WireAlias is what both the stack file and the deployer use. It is
// networks: [qits-net] for a public application and networks: [qits-net, qits-private] for a
// private one (qits-2811).
//
// A private seed twin on BOTH networks is transitional, and it is the shape of exposure: both
// (qits-2819). The deployer puts a private service on PrivateNetwork only, never on both: each
// seed-deploy-* replaces one twin with a successor that answers its alias on qits-private alone,
// while the twins not yet replaced — the seed deployer among them, which is never seed-deployed —
// still stand. A twin on qits-net alone would stop resolving that alias at the first seed deploy
// (the idp's), and every later one would strand more of the seed. On both networks, the twins
// still on qits-net and the successors already on qits-private reach each other for the whole
// seed window, and the train retires the twins one by one. The seed edge and the database are
// public and stay on qits-net alone, where every twin and the payload container still find them.
//
// There was a long form, and it existed for the plane. A platform service's seed container was
// named bare while configuration had begun addressing it as <env>-<app>, so it declared that
// second name as a network alias to make both spellings resolve during the seed window. One name
// now, so there is no second one to declare. The method survives because ComposeTemplate
// substitutes a whole networks: block here, and a template that spelled it inline would be a copy
// of this decision rather than a use of it.
//
// The environment and indent parameters are kept for that same reason — a caller passes them
// without having to know that the answer does not vary by either.
func SeedNetworks(name, envName, indent string) string {
	if PrivateExposure(name) {
		return "networks: [qits-net, " + PrivateNetwork + "]"
	}
	return "networks: [qits-net]"
}

// PdNamePrefix is what qits-deployments names the container it manages for this application —
// the twin of its own ContainerNames.of. One shape, because the model has one: every application
// carries its tier's name. There was a second for a service with no tier, which DROPPED the
// segment rather than filling it — and before that a qits-pd-platform-<app>- that said the word
// twice (qits-pd-platform-qits-platform-idp-).
//
// The prefix is qits-pd-; the retired qits-cd's was qits-cd-.
func PdNamePrefix(name, envName string) string {
	return ApplicationPdNamePrefix(Application(name), envName)
}

// ApplicationPdNamePrefix is PdNamePrefix for an application as its deployments.yml spells it,
// for the reason ApplicationWireAlias gives.
func ApplicationPdNamePrefix(application, envName string) string {
	return "qits-pd-" + envName + "-" + application + "-"
}

// PdContainerOf is whether a container is the deployer's container OF THIS application — its
// PdNamePrefix, and not the longer prefix of another SeedStack application that happens to start
// with it: asked by prefix alone, one application's containers would read as another's whose name
// is a prefix of its own.
func PdContainerOf(name, envName, container string) bool {
	prefix := PdNamePrefix(name, envName)
	if !strings.HasPrefix(container, prefix) {
		return false
	}
	for _, other := range SeedStack {
		longer := PdNamePrefix(other, envName)
		if len(longer) > len(prefix) && strings.HasPrefix(longer, prefix) &&
			strings.HasPrefix(container, longer) {
			return false
		}
	}
	return true
}

// BrowserLabel is the label an application publishes itself at — the leftmost label of
// <app>[.<env>].<project>.<domain>, which is how every browser name is read. It is the
// application name with the qits- and platform- prefixes stripped, so platform-idp is reached at
// idp.<env>.<project>.<domain> and system at system.<env>.<project>.<domain>.
//
// The derivation is qits-deployments', restated. DeployService.browserHost builds the host the
// deployer projects for an application and strips exactly these two prefixes; this is the same
// rule asked from the outside, because the bootstrap has to know which labels the platform
// occupies before a single deployment exists. If the deployer's rule ever moves, this one moves
// with it — a label the two disagree on is a name one side publishes and the other side hands out
// as a project slug.
//
// The plane prefix goes because it is a fact about where a service RUNS, not about where it is
// reached: there is one idp for the platform and it answers at idp.<env>.<project>, not at
// platform-idp.<env>.<project>.
func BrowserLabel(name string) string {
	label := strings.TrimPrefix(Application(name), "qits-")
	return strings.TrimPrefix(label, "platform-")
}

// DeclaredHosts is the hosts the Go services declare in their deployments.yml (host:), which
// their application names do not spell: githost (qits-3156) and workspaces (qits-3352), the
// registry's registry (qits-3560), and the MCP service's mcp (qits-3494). The deployer serves the
// declared host, so ReservedSlugs reserves it beside the derived label.
var DeclaredHosts = map[string]string{
	Githost:       "githost",
	Workspaces:    "workspaces",
	Artifacts:     "registry",
	Events:        "events",
	Certificates:  "certificates",
	Egress:        "egress",
	Projects:      "projects",
	Maintenance:   "maintenance",
	Orchestrator:  "orchestrator",
	NetworkAccess: "network-access",
	Deployments:   "deployments",
	Toggles:       "toggles",
	"idp":         "idp",
	"system":      "system",
	// One the train deploys. Its contracts are named after the host as well, and go.mod files of
	// seed images pin their golden masters (qits-4728).
	"observability-goservice": "observability",
	"stt-goservice":           "stt",
	// The MCP service (qits-3494), served at mcp.<env>.<domain>.
	"platform-access-monorepo": "mcp",
}

// ContractProvider is the model name that publishes a contract application's golden masters
// (qits-3560). A contract application may be named after the host its service serves
// (qits-<host>), so workspaces is published by Workspaces. Any other name is its own model name.
func ContractProvider(app string) string {
	if app == "workspace-daemon" || app == "projects-daemon" {
		return WorkspaceDaemon
	}
	for name, host := range DeclaredHosts {
		if host == app {
			return name
		}
	}
	return app
}

// EdgeApps is the labels the EDGE publishes that no application name spells — the three app
// names the edge itself derives its upstream host and audience patterns for, in code, keyed by the
// label rather than by the service behind it. This program renders none of those patterns any
// more (qits.edge.apps.<app>.host-pattern / audience-pattern are gone from the edge's
// configuration); it only needs the three labels for ReservedSlugs.
//
// Two of them are derivable and one is not, which is the whole reason this list exists. mirror
// and githost are BrowserLabels of qits-platform-mirror and qits-githost; registry is the
// registry (qits-artifacts-goservice since qits-3560) under a name a docker client understands.
// Nothing derives that one from any application name, so it is written here once.
//
// All three are in ReservedSlugs for the same reason every other label is: a project may not take
// a name the edge already answers at.
var EdgeApps = []string{"registry", "githost"}

// ReservedSlugs is the slugs no project may take — QITS_PROJECTS_RESERVED_SLUGS, rendered into
// the seed stack, and the reason a project slug is not free-form on this platform.
//
// Two collisions, one list. A project slug is position 1 of <app>.<project>.<env>.<domain>, and
// the edge asks that label whether it names an ENVIRONMENT before it reads it as a project — so a
// project called after a tier is read as that tier, over an apex that is not the apex. That is
// the collision the environment names close, and it is a real misroute. The SERVICE labels close
// a second one at position 0: a project called registry can never claim registry.<env>.<domain>,
// because the edge matches its configured app entry first and the service wins every time.
// Nothing misroutes there — but the project owns a name it can never be reached at, and every link
// anybody builds to it lands on the registry instead. Refusing the slug says so at the one moment
// it can still be changed.
//
// Derived, never copied. The labels are the BrowserLabels of everything this bootstrap deploys
// (the derived deploys, Estate.Deploys) plus the edge's own four (EdgeApps). idp and edge are
// named again below because the platform is not reachable without them — the login host and the
// gateway itself — and a list that lost them to a refactor of the deployables would hand the
// login name to a project. They are already derived; the restatement costs a deduplication and
// buys the guarantee.
//
// The order is the environment first and then the labels sorted, and it is deterministic because
// a bootstrap RERUN has to write the value it wrote last time: a value that reordered itself would
// change the seed stack, and restart qits-projects, for no reason anybody could see.
//
// The environment name is dropped from the label set rather than repeated: a platform whose tier
// is called stt reserves stt once.
func ReservedSlugs(envName string, deploys []string) string {
	return strings.Join(ReservedSlugList(envName, deploys), ",")
}

// ReservedSlugList is the same list unjoined, so a test can name one entry.
func ReservedSlugList(envName string, deploys []string) []string {
	labels := map[string]bool{}
	for _, app := range deploys {
		// A further project's service is served under its own project's name (qits-5767).
		if ProjectOf(app) == Project {
			labels[BrowserLabel(app)] = true
		}
	}
	// A declared host is served too (qits-3354): a project called `workspaces` would own a name it
	// is never reached at.
	for _, app := range deploys {
		if host, ok := DeclaredHosts[app]; ok {
			labels[host] = true
		}
	}
	for _, app := range EdgeApps {
		labels[app] = true
	}
	// The login host and the door. Both are already above; naming them is what stops a refactor of
	// the deployables from quietly handing either one to a project.
	labels[DeclaredHosts["idp"]] = true
	labels[BrowserLabel("edge")] = true
	delete(labels, envName)
	sorted := make([]string, 0, len(labels))
	for label := range labels {
		sorted = append(sorted, label)
	}
	sort.Strings(sorted)
	return append([]string{envName}, sorted...)
}

// SeedUIPath is where a seed build places the service's client bundle, or empty when the service
// has no client. The Dockerfiles consume an already-built SPA, and a clean checkout has no dist
// directory, so the seed builds the gitlinked webui itself — from the @qits tarballs phase 1 built
// and npmjs, never the platform's registries (qits-889, NpmSeed) — and puts
// dist/<project>/browser here. The service has no placeholder to fall back to.
//
// Every seed service that has one is spelled out, because a bundle directory is the Angular
// project key and moves whenever its client is renamed — it does not follow the repository name.
// The path is the one the service's Dockerfile checks with test -f, so a stale spelling fails the
// seed build minutes in rather than at the edit.
//
// Empty is a real answer, not a gap: qits-platform-edge serves no paths of its own at all.
// SeedPhases.seedImage builds no client for it. A seed service added without a line here also
// gets none — and the Dockerfile's own test -f names the exact path it wanted, which is the
// clearest failure available.
func SeedUIPath(name string) string {
	// The Angular PROJECT key names this directory, not the repository; the two move separately,
	// so this path follows the project.
	//
	// qits-artifacts, qits-ci, qits-deployments, qits-events, qits-githost, qits-mirror and
	// qits-system had a line here until epic qits-3038: each dropped Quinoa and its webui gitlink,
	// its Dockerfile stages no bundle, and its client repository was retired — so a seed image of
	// any of them builds no client.
	switch name {
	case "idp":
		// The idp's login/register client: the image STAGES a bundle built before it, and a
		// `test -f` on this path stops the build rather than shipping a service whose own segment
		// 404s — found by the first bare-server boot. The Go service (qits-4785) keeps the webui
		// submodule at its root.
		return "webui/dist/qits-platform-spa-idp/browser"
	}
	// The Java qits-projects had a client here; the Go service (qits-3398) serves none.
	// qits-workspaces serves no client since qits-1245 — the workspace pages are
	// qits-landing-app's — so it has no line here and needs none.
	return ""
}

// SeedWebuiPath is the webui submodule a seed client is built from — SeedUIPath up to its dist/ —
// or empty when the service has no client.
func SeedWebuiPath(name string) string {
	ui := SeedUIPath(name)
	dist := strings.Index(ui, "/dist/")
	if dist < 0 {
		return ""
	}
	return ui[:dist]
}

// SeedBundlePath is the bundle inside that webui, dist/<project>/browser, or empty.
func SeedBundlePath(name string) string {
	webui := SeedWebuiPath(name)
	if webui == "" {
		return ""
	}
	return SeedUIPath(name)[len(webui)+1:]
}

// SeedClients is the seed images that carry a client, in Core's order.
func SeedClients() []string {
	var clients []string
	for _, name := range Core {
		if SeedUIPath(name) != "" {
			clients = append(clients, name)
		}
	}
	return clients
}

// SeedIdpClientApps is the seed services whose idp clients this bootstrap creates against a
// RUNNING idp, in the order it creates them. Five, and the number is not a preference: these are
// the applications that are already up before anything exists that could provision a credential
// for them.
//
// Every other application gets its client the ordinary way — it declares an idp:client resource
// in its own deployments.yml, and qits-deployments creates the client, records the secret in its
// pd_resource registry and injects the triple at deploy. That path needs a deployer, a registry
// and a running idp, which is exactly what these five come up BEFORE. qits-projects and
// qits-deployments boot from the seed stack and speak to each other from their first second;
// qits-platform-edge is the door, and a door with no session client refuses every browser that
// arrives while the train is still running.
//
// A client id here is the WIRE ALIAS (WireAlias) and the registry row is keyed by the APPLICATION
// (Application) — the same two spellings of one identity every other part of this model carries.
//
// qits-workspaces joined on 2026-10-30 (qits-889), with its seed image. Its own deployments.yml
// declares idp:client, and every git-host, qits-projects and qits-system call it makes carries a
// bearer minted from that client — so a seed container started without one answers every
// workspace start with a 401 from a peer.
//
// qits-certificates does NOT join this list, despite declaring idp:client too (qits-2524,
// qits-2645). It is a Core entry with no block in the seed stack (Core): nothing hand-starts it,
// so it never runs before the deployer does, and seed-deploy- creates it fresh through the manual
// door once the images are in the store — by which point qits-deployments, the idp and the
// registry are all already up. That is exactly the ORDINARY path idp:client takes for every
// application the train deploys later, so this list has nothing to do for it. This list is only
// for the applications that speak to a peer, or BECOME the deployer, before any deployer-managed
// creation path could answer for them.
//
// qits-githost joined on 2026-12-05 (qits-3155) with the Go service: it refuses to start without
// its QITS_RESOURCE_IDP_* triple, which it mints the bearer for its events from. The Go workspaces
// service took the Java one's place (qits-3354) and refuses to start without it too. The Go
// registry (qits-3560) refuses to start without it as well: it validates callers and fetches its
// certificate with it. The Java registry it replaced held no client in the seed.
//
// nodes-control (qits-5767) is started by the phase nodes-control, before the deployer has made
// anything, and refuses to start without its client.
var SeedIdpClientApps = []string{
	Projects, Deployments, Certificates, "system",
	Workspaces, Githost, Artifacts, Events, NodesControl,
}

// BootstrapClientID is the one client whose secret this program still records itself, and the
// reason it is the exception: it is the credential the bootstrap creates all the others WITH.
// There is nowhere else to keep it — qits-deployments' registry does not exist on a bootstrap from
// nothing, and the idp issues a secret once and never says it again — so it stays in
// .qits-bootstrap.env under IDP_SECRET_<clientKey>, exactly where every boot before this one
// already wrote it.
//
// It is a wire alias like every other client id, so it carries the environment name:
// <env>-qits-bootstrap.
func BootstrapClientID(envName string) string {
	return WireAlias("bootstrap", envName)
}

// ClientKey is the env-var spelling of a client id: uppercase, dashes as underscores.
func ClientKey(clientID string) string {
	return strings.ReplaceAll(strings.ToUpper(clientID), "-", "_")
}

// Token is one placeholder of the generated files and its value, in the order ModelTokens adds
// them.
type Token struct {
	Key   string
	Value string
}

// ModelTokens is everything the generated files must not decide for themselves. A wire alias, a
// client-id-derived config key and whether an application is told its tier used to change when an
// application moved plane, so the templates carry placeholders and this method answers them.
// Nothing moves plane any more — there is one — but the placeholders stay earned: a wire alias is
// still derived rather than spelled, and a template that pasted one would be a second copy of
// WireAlias that cannot follow it.
//
// repos and deploys are the estate's (Estate.Repos, Estate.Deploys): this package is a leaf and
// takes the two lists rather than the estate.
//
// Two families keyed by the APPLICATION, because that name never moves:
//
//   - ALIAS_<APP> — the seed stack's SERVICE NAME, which is also the client id: an idp client is
//     named after the wire alias, so a template that wants one asks for the other.
//   - DIAL_<APP> — the address peers dial, and what every URL in a generated file must carry. It
//     is the same string as ALIAS_<APP> now, and both survive because they are still two
//     questions: what a service is CALLED and where it is REACHED. They parted company for the
//     nine platform services, whose bare name was a client id long after it had stopped being an
//     address, and they came back together when the plane was deleted. A template asking the
//     wrong one would read correctly today and be wrong the moment they diverge again.
//   - SEED_NETWORKS_<APP> — the seed service's whole networks: block. See SeedNetworks.
//   - TIER_ENV_<APP> — the QITS_ENVIRONMENT line in the stack file's words. See tierEnv.
//   - PG_HOST_<APP> — the wire alias of the postgres server the application's seed databases are
//     on, which every QITS_RESOURCE_*_URL of its seed service dials (qits-3210). Since qits-4323
//     it is PrivatePostgres for every application.
//
// A third family went with the idp's config-file registry: CLIENT_KEY_<APP> was the env-var infix
// of QITS_IDP_CLIENT_<key>_SECRET, and no generated file names a client that way any more — a
// client is a row the idp holds, created against the running service. And one that is keyed by
// nothing because it is a statement about the platform as a whole:
//
//   - RESERVED_SLUGS — the names no project may take, which is this environment plus every label
//     the platform already publishes. See ReservedSlugs. It is here rather than in
//     SeedPhases.tokens for the reason the three above are: it is derived from the deploys, so an
//     application that starts deploying reserves its own label without anybody remembering to.
//
// It replaced a single ENV_KEY token the templates pasted a repository name after —
// ${ENV_KEY}_QITS_DEPLOYMENTS — which was a copy of this derivation that could not follow it. The
// 2026-08-17 flip is what proved that: the deployer's key is QITS_DEPLOYMENTS now, with no tier in
// front of it.
func ModelTokens(envName string, repos, deploys []string) []Token {
	var tokens []Token
	// The seed carries one application no pipeline deploys — the postgres image — so Core is asked
	// as well as the deployables.
	applications := append([]string(nil), repos...)
	seen := map[string]bool{}
	for _, app := range applications {
		seen[app] = true
	}
	for _, app := range Core {
		if !seen[app] {
			applications = append(applications, app)
			seen[app] = true
		}
	}
	for _, app := range applications {
		key := ClientKey(app)
		tokens = append(tokens,
			Token{"ALIAS_" + key, WireAlias(app, envName)},
			Token{"DIAL_" + key, WireAlias(app, envName)},
			Token{"SEED_NETWORKS_" + key, SeedNetworks(app, envName, "    ")},
			Token{"TIER_ENV_" + key, tierEnv(envName, "      ")},
			// The host of the server this application's databases are on: the one server.
			Token{"PG_HOST_" + key, WireAlias(PrivatePostgres, envName)})
	}
	return append(tokens, Token{"RESERVED_SLUGS", ReservedSlugs(envName, deploys)})
}

// ModelTokenMap is ModelTokens as a map, for a caller that only looks values up.
func ModelTokenMap(envName string, repos, deploys []string) map[string]string {
	tokens := map[string]string{}
	for _, token := range ModelTokens(envName, repos, deploys) {
		tokens[token.Key] = token.Value
	}
	return tokens
}

// tierEnv is the line that says QITS_ENVIRONMENT states which tier an application belongs to, and
// every application belongs to one now, so this is the whole line for all of them. The fragment
// carries the OUTPUT's indentation, because a text block's own indent is stripped before a value
// is substituted into it.
//
// It used to be the empty string for a platform service, and the absence was load-bearing.
// qits-deployments records a resource row per application under the environment this variable
// names, orElse(null), and it looked a PLATFORM-target service's rows up by that null key — which
// the unique index treats as one value rather than as many. A platform service handed a tier
// therefore recorded rows nothing would look for again: its first self-deploy found no null-keyed
// row, took the reconcile arm instead, and rotated the deployer's own database passwords in the
// middle of a boot.
//
// The hazard goes with the plane rather than being defused. There is no PLATFORM target left for
// a row to be keyed null under, so every row is keyed by a real environment and every lookup
// finds it. Emitting the line for all of them is what makes that true rather than merely likely —
// an application that got no line would be exactly the null-keyed case again.
//
// It is not how a postgres HOST is resolved, which is what this comment used to claim: the
// deployer reads the TARGET application's environment for that.
func tierEnv(envName, indent string) string {
	return "\n" +
		indent + "# WHICH TIER THIS APPLICATION BELONGS TO. Every application has one:\n" +
		indent + "# the deployer keys each resource row by this value, and a row written\n" +
		indent + "# without it is keyed null — which the unique index treats as ONE row\n" +
		indent + "# however many applications share it. That was the platform plane's\n" +
		indent + "# shape and it is gone; the line is unconditional so it cannot return.\n" +
		indent + "QITS_ENVIRONMENT: " + envName
}

// calverTag is a release version on this platform: CalVer, which is digits and dots.
var calverTag = regexp.MustCompile(`^[0-9][0-9.]*$`)

// NewestRelease is THE NEWEST RELEASE in a list of tags git has already sorted
// newest-version-first — the one fact a restore is built on, asked by the boot in two places:
// which commit a checkout is put at, and which commit the deploy ref is moved to. One answer, so
// the seed and its successor can never disagree about what "the last release" is.
//
// The CalVer filter is what keeps a stray tag out of both. Version sort orders by refname, so a
// latest or a v2 sorts above every 2026.812.101500 — letters beat digits — and a boot would build
// and deploy whatever commit it named.
func NewestRelease(tagsNewestFirst []string) string {
	for _, tag := range tagsNewestFirst {
		if calverTag.MatchString(tag) {
			return tag
		}
	}
	return ""
}

// GoldenMastersApp is qits-<app>-golden-masters → <app>, and false for anything else: the
// platform's coordinate rule for a golden-masters package, the maven coordinate's and the Go
// module's alike (MavenPins.goldenMastersApp, GoSeed.goldenMastersProvider).
func GoldenMastersApp(artifactID string) (string, bool) {
	if strings.HasPrefix(artifactID, "qits-") && strings.HasSuffix(artifactID, "-golden-masters") &&
		len(artifactID) > len("qits--golden-masters") {
		return artifactID[len("qits-") : len(artifactID)-len("-golden-masters")], true
	}
	return "", false
}
