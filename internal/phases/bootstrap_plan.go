package phases

import (
	"slices"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// BootstrapPlan is THE BOOT, AS AN ORDERED LIST BUILT FROM CONFIGURATION. The order is the
// script's, and the comments there say why each constraint exists. Everything up to the train is
// built up front; the train itself is planned by its own phase (plan-train) once the checkouts it
// is read from exist, so the header's total is provisional until then and grows when it runs.
// Java: phases.BootstrapPlan.build.
//
// The error is the domain's refusal: there is no plan without one (BootstrapCommand refuses such a
// run before it builds a plan, so a caller that meets it got ahead of that refusal).
func BootstrapPlan(b *Boot) ([]engine.Phase, error) {
	seed := newSeedPhases(b)
	pipeline := newPipelinePhases(b)
	signingKey := newAndroidSigningKeyPhases(b)
	var phases []engine.Phase

	phases = append(phases, seed.preflight())
	// Before the first address is dialled, and after preflight, which is where the daemon is
	// proved reachable at all.
	phases = append(phases, seed.joinNetwork())
	// THE ONE HOST RULE THIS PLATFORM CANNOT RUN WITHOUT, and it is here rather than at the end
	// because everything after it may dial the edge by name. Nothing is listening on that port
	// yet, which is the point: the rule is installed unconditionally so the landmine is
	// disarmed before the swarm ingress arms it.
	phases = append(phases, seed.ipv6Loopback())
	// Beside it, and for the other half of the same reason: what this host does under memory
	// pressure is decided before the boot starts building, because the boot itself is the first
	// heavy workload on it. It warns rather than stops — the platform comes up either way, it
	// just has no early killer — so nothing after it depends on it.
	phases = append(phases, seed.hostOom())
	// Before docker's first build and push for the same reason: every container started after
	// it is born with the host's congestion control. It warns rather than stops too.
	phases = append(phases, seed.hostBbr())
	// The bootstrap edge is the first public component. It owns the normal public door while
	// the seed is built, and it stays there across worker retries until the edge's seed deploy
	// retires it — the end of the local-build step. A rerun over a deployer-managed edge starts
	// none at all.
	phases = append(phases, seed.bootstrapIngressPrepare())
	phases = append(phases, seed.bootstrapIngressStart())
	// Before the sources, because the sources are read out of it — and on a cold machine there
	// is no wrapper to read. Skipped whenever there is one, which is every rerun.
	phases = append(phases, seed.wrapper())
	phases = append(phases, seed.sources())
	phases = append(phases, seed.recordedState())
	// AN ANDROID APP NEEDS ITS SIGNING KEY NAMED (qits-2397), and the run says so here, as soon
	// as the checkouts it is read from exist, rather than hours later at qits-release's deploy.
	phases = append(phases, signingKey.check())

	if b.Config.SkipBuild {
		phases = append(phases, seed.skipBuildGate())
		// Not a build, so a warm rerun still needs it: it resolves the passwords the stack file
		// and the settings carry, and the deployer refuses to boot without the database it
		// names.
		phases = append(phases, seed.seedPostgres())
	} else {
		// THE CONTRACT JARS FIRST, before anything is built (qits-889). Every seed service
		// build resolves its poms' qits coordinates from the qits-maven-seed volume and from
		// nothing else, test scope included, and two kinds of them no build here produces:
		// the providers' golden masters and the consumers' pacts. The edge pins fourteen pacts
		// and qits-idp's golden masters, and it is the first image; maven-seed itself builds
		// two contracts kits that COMPILE against golden masters. Both phases pack from the
		// checkouts' release tags into the file repository and dial no platform server, which is
		// what lets them run before any part of the platform is up. The store's copy of them is
		// store-seed's, once there is a store and an idp.
		phases = append(phases, seed.seedGoldenMasters())
		phases = append(phases, seed.seedPacts())
		phases = append(phases, seed.mavenSeed())
		// THE @qits npm PACKAGES THE SEED CLIENTS PIN, built from their releases into the
		// qits-npm-seed volume (qits-889), before the first image that carries a client — the
		// mirror, two lines down. Every seed client is built from its gitlinked webui against
		// these tarballs and npmjs, in its own seed-image phase, so nothing reaches
		// registry.qits or mirror.qits for a bundle either.
		phases = append(phases, seed.npmSeed())
		// PHASE 1 TALKS TO NO STORE AND NO MIRROR (qits-889). Every build below resolves the
		// platform's own jars from the qits-maven-seed file repository and everything else from
		// upstream — Maven Central, npmjs — so no qits-artifacts and no qits-platform-mirror is
		// started by hand, and nothing is published before there is an idp to commission the
		// publishing credential at. The store is filled once, by store-seed, after the seed
		// stack is up.
		// No edge image (qits-3273): qits-edge is retired, and a cold boot deploys none.
		// THE BYTE PLANE'S THREE. The registry and the git host are Go builds (qits-3560,
		// qits-3155): their platform modules come from their release trees, the rest from
		// proxy.golang.org. The Java registry is no seed image any more: the train deploys it.
		phases = append(phases, seed.seedImage(model.Artifacts))
		phases = append(phases, seed.seedImage(model.Githost))
		// Upstream postgres, built from one FROM line, so it costs seconds.
		phases = append(phases, seed.seedImage("oci-postgresql"))
		// The Go event bus (qits-3707): its platform modules come from the seed volume.
		phases = append(phases, seed.seedImage(model.Events))
		// Before the idp, the first container that refuses to boot without its database.
		phases = append(phases, seed.seedPostgres())
		// No qits-ci image and none of its contracts (qits-4058): qits-ci is retired
		// (qits-3382), and release work runs in qits-release on qits-system leases.
		// The Go deployer (qits-4273, qits-4281): its platform modules come from the seed volume.
		phases = append(phases, seed.seedImage(model.Deployments))
		// The Go idp (qits-4785), built with its login client.
		phases = append(phases, seed.seedImage("idp"))
		// THE PLATFORM'S OWN CERTIFICATE AUTHORITY (qits-2524, qits-2645), right after the idp
		// whose client it holds. No database and no client bundle: its reactor resolves
		// qits-arch-rules, qits-auth-core, qits-http-core and qits-telemetry-core out of the
		// file repository, nothing more.
		phases = append(phases, seed.seedImage(model.Certificates))
		// THE PROJECTS' OWNER, the Go service since qits-3398: a Go build, like the git
		// host's. Its platform libraries come from their release trees, its golden-masters
		// modules from the providers' golden-masters/, the rest from proxy.golang.org. It
		// compiles against no daemon contract jar and serves no client.
		phases = append(phases, seed.seedImage(model.Projects))
		// THE TARGETS' OWNER, a seed service since qits-1547 because every CI run is a lease on
		// one of its targets. The Go service since qits-4784: a Go build like the projects',
		// so it compiles against no runner protocol jar and serves no client.
		phases = append(phases, seed.seedImage("system"))
		// THE SERVICE PHASE 1 GAINED IN qits-889, built like every other seed service. Since
		// qits-3354 it is the Go service, qits-workspaces-goservice: a Go build, like the git
		// host's. Its platform libraries come from their release trees, its golden-masters
		// modules from the providers' golden-masters/, the rest from proxy.golang.org.
		// qits-configuration was built beside it until its retirement (qits-1396): nothing on
		// the platform reads it any more, so nothing here builds or deploys it.
		phases = append(phases, seed.seedImage(model.Workspaces))
		// THE NODE TUNNEL'S DOOR (qits-2830, qits-4248), seed-deployed directly before the edge
		// so the host can join its own private network before anything pulls from a private name.
		// A pure Go build (qits-network-access-goservice): its platform libraries come from their
		// seeded Go module sources and the rest from proxy.golang.org.
		phases = append(phases, seed.seedImage(model.NetworkAccess))
		// THE TUNNEL'S NEXT HOLDER (qits-3284), seed-deployed between qits-network-access and
		// the edge. A Go build with no platform module: its production code imports none, so
		// every module comes from proxy.golang.org. Passed by while it has no release.
		phases = append(phases, seed.seedImage("gateway"))
		// THE PLATFORM'S DNS (qits-3256, D6), seed-deployed after qits-events and before the
		// edges, which forward to it. A Go build: its platform libraries come from their
		// release trees, its golden-masters modules from the providers' golden-masters/.
		phases = append(phases, seed.seedImage("dns"))
		// nodes-control and the program of its agent, from one build (qits-5767).
		phases = append(phases, seed.seedImage(model.NodesControl))
		// THE TWO THE TRAIN NEEDS (qits-4061): qits-maintenance, which a consumer's release
		// request waits on, and qits-release, which every request goes to. Go builds, and
		// seed-deployed only: the deployer creates their databases and idp clients.
		phases = append(phases, seed.seedImage(model.Maintenance))
		phases = append(phases, seed.seedImage(model.Release))
		// And at the older releases a Dockerfile of the train starts from (qits-4828).
		phases = append(phases, seed.pinnedReleaseImages())
		for _, image := range SeedStepImages {
			phases = append(phases, seed.stepImage(image))
		}
		// The image every qits-release step runs in: ci-slot plus the qits-release binary,
		// both from the two builds above (qits-4061).
		phases = append(phases, seed.releaseToolsImage())
		// The target's runner is what executes every step of this boot from the first release
		// request on, so its image has to exist before the seed stack is up — and only a build
		// arm can make it: a warm rerun starts the runner from the image the last one left.
		phases = append(phases, seed.systemRunnerImage())
		// The mirror that runner starts on this host once its target offers release memory:
		// every step of the first release waits for it (qits-4827).
		phases = append(phases, seed.mirrorNodeImages())
		// THE IMAGES THE PLATFORM STARTS WORKSPACES AND AGENTS FROM (qits-889), at the
		// versions qits-workspaces, qits-projects and qits-system pin, each producer before its
		// consumer. The qits binary first, because qits/workspace-base carries it; then the browser
		// base, then the workspace bases on it; then qits/workspace on those
		// (qits-workspace-godaemon, qits-4214). qits-buildkitd cannot see the host's image
		// store, so every platform-built base is exported to the qits-oci-seed volume and read
		// back as a named context: nothing here pulls from a registry. images-publish pushes
		// them after the idp.
		phases = append(phases, seed.qitsCliSeed())
		phases = append(phases, seed.browserBaseSeed())
		phases = append(phases, seed.workspaceBaseSeed())
		phases = append(phases, seed.workspaceImageSeed())
	}

	// seed-postgres is inside BOTH arms above rather than here: the build arm starts it among
	// the image builds, where it costs nothing to wait for, and a warm rerun needs it only for
	// the passwords the stack file and the settings carry. Either way it answers before the
	// idp, the first container that refuses to boot without its database.
	// THE IDENTITY ORDER, AND EVERY GAP IN IT IS LOAD-BEARING. The seed services' idp clients
	// are created against a running idp rather than written into a generated file, so:
	// the bootstrap's own pair first, because the idp seeds its first database service client
	// FROM it; then the idp alone, because a client cannot be created at a service that is not
	// up; then the five clients; and only then the stack file, because the seed
	// services' QITS_RESOURCE_IDP_CLIENT_SECRET values are not known until the idp has issued
	// them.
	phases = append(phases, seed.idpBootstrapClient())
	phases = append(phases, pipeline.seedIdp())
	phases = append(phases, seed.idpClients())
	domain, err := b.Config.RequiredDomain()
	if err != nil {
		return nil, err
	}
	phases = append(phases, seed.dnsHetznerSecret(domain))
	phases = append(phases, seed.composeFile())
	// THE VOLUME qits-certificates WRITES THE SERVED CERTIFICATE TO, owned by its user, before
	// the seed stack starts it (qits-3273). The seed registry reads the same volume.
	phases = append(phases, seed.seedTlsVolume())
	// PORT 443 IS THE SEED REGISTRY'S FROM ITS FIRST START (qits-3273): every image push below
	// goes to registry.qits.<domain>, which arrives on this host's 443, so a bootstrap ingress
	// that held it for the progress page gives it up here and keeps port 80. No cycle: the
	// seed registry starts from its local build and serves what qits-certificates writes.
	phases = append(phases, seed.registryTlsHandoff())
	phases = append(phases, pipeline.seedStackUp())
	phases = append(phases, pipeline.seedHealth())
	// DNS-01 issuance belongs to qits-certificates (qits-3273). It serves the temporary
	// platform-CA certificate from its first start and orders the real one over DNS-01, with
	// the operator's Hetzner token; bootstrap neither runs certbot nor holds a challenge.
	//
	// THE STORE IS FILLED HERE, ONCE, AND NOT A PHASE EARLIER (qits-889). Phase 1 put every
	// eu.wohlben.qits artifact it built or packed into the qits-maven-seed file repository and
	// published nothing; this uploads that subtree whole into the stack's registry —
	// the libraries at every pinned version, golden masters and pacts — for phase 4's release
	// requests to resolve. It is the first publish of the boot, so it is where the
	// bootstrap-publish credential is commissioned: the idp is up and healthy by now, which is the
	// one thing a commission needs.
	phases = append(phases, seed.storeSeed())
	// THE PUBLIC REGISTRY NAME HAS ITS REAL CERTIFICATE BEFORE THE FIRST PUSH, and every push
	// below is held until it does (owner ruling 2026-11-05): names-ready's proof, for the
	// registry label alone — https://registry.qits.<domain>/v2/ answered over the JVM's trust
	// store, so a placeholder or staging certificate is a failed handshake and no pass. There
	// is no loopback vhost to push through instead. Nothing before this needs a pushed image:
	// the first pull is the first seed deploy's, through this same name, further down.
	// AND BEFORE THAT, THE NAME HAS TO EXIST (qits-2293). No edge writes records any more and
	// qits-dns is not up yet, so dns-records writes node.<domain> and registry.qits.<domain>
	// itself (qits-3273) and waits for them in the zone's own API, so the lookup
	// registry-ready makes is the first one and finds the record — a lookup any earlier would
	// cache NXDOMAIN for the zone's negative TTL.
	phases = append(phases, pipeline.dnsRecords())
	// THE HOST'S DOCKER DAEMON TRUSTS THE PLATFORM CA FOR THE REGISTRY HOST (qits-3273), and
	// so does this run: until the Let's Encrypt certificate exists the registry serves the
	// temporary one, which only the platform CA signs. Before the first push by name.
	phases = append(phases, pipeline.dockerAnchor())
	phases = append(phases, pipeline.registryReady())
	//
	// THE IMAGES A RUN IS STARTED FROM, into the store — and the workspace and agent images and
	// their bases beside them (qits-889) — and it has to be a PUSH, through the
	// edge, which is why it waits for the seed stack. A release run pins a step image by asking the
	// store for its digest and refuses the run when the store has no such tag, so an image the
	// host daemon merely holds is an image no run may use. Before the first run there is, and
	// inside the publish half of the boot: it presents the publishing credential, which
	// publish-credential-release hands back three phases down.
	phases = append(phases, pipeline.imagesPublish())
	// THE SEED IMAGES, AT THEIR REAL RELEASE TAG, and for the same reason the two images above
	// go into the store: the deployer pulls what the store answers for and nothing the host
	// merely holds. These are what the seed deploys below put live.
	phases = append(phases, pipeline.seedImagesPublish())
	phases = append(phases, pipeline.daemonPublish())
	// IMMEDIATELY AFTER THE LAST PUBLISH. The bootstrap is the one exception to "only CI may
	// publish": four phases, store-seed to daemon-publish, all after the idp and all under the
	// commissioned credential. The exception is bounded by handing the credential back here
	// rather than by anything the idp enforces. Everything below is a push, a deployment or a
	// read.
	phases = append(phases, pipeline.publishCredentialRelease())
	// THE PROJECT EVERY REPOSITORY BELONGS TO, and it comes before the first bare rather than
	// after the sixth deployment. qits-projects is a seed service now, so the one thing that
	// has to happen before this run creates anything is that the `qits` project exists to
	// register it under: a storage id is a UUID, and a UUID resolves to nothing until the
	// pairing is a row in the git host's registry, under that project.
	//
	// And both before the FIRST DEPLOYMENT, which is a few phases down now: the deployer reads
	// a release's spec name-addressed at its tag, and the edge needs the `qits` project to
	// project <app>.qits.<domain> at all.
	phases = append(phases, pipeline.qitsProject())
	phases = append(phases, pipeline.gitRepositories())
	// HOW THE NAMES OF EACH PROJECT ARE MADE, BEFORE THE CERTIFICATE AND THE FIRST DEPLOYMENT (qits-5916):
	// both follow it, and nodes-control deployed under another name is out of everybody's reach.
	phases = append(phases, pipeline.projectFiles())
	// Before the first deployment too: without a designated platform environment the manual
	// door answers 202 and deploys nothing.
	phases = append(phases, pipeline.environment())
	// THE SETTINGS, BEFORE THE FIRST DEPLOYMENT THE DEPLOYER MAKES, which is the next phase.
	// Every deployment takes its environment from the deployer's settings store and nothing
	// else, so the per-installation values have to be rows before any seed deploy reads them:
	// githost and projects among the seed deploys, the edge's TLS and ACME rows before the
	// edge's (the last of them), and the deployer's own before its self-update at the end of
	// the train. Postgres's row is for a deployer that ever redeploys it; nothing here does.
	// After `environment`, which proves the deployer answers writes.
	// The seed deployer itself needs none of it: it was started from the stack file.
	phases = append(phases, pipeline.deploymentSettings())
	// THE LET'S ENCRYPT CERTIFICATE, BEFORE THE FIRST DEPLOYMENT (qits-4836): the deployer hands
	// it to every service it starts, and the runner and the node mirror trust no other.
	phases = append(phases, pipeline.certificateReady())
	// AND THE PRIVATE NAMES THE DEPLOYED SERVICES ASK FOR, before the first of them asks: a "no
	// such name" stays in a resolver for up to an hour (qits-4838).
	phases = append(phases, pipeline.seedNames())
	// nodes-control AND ITS AGENT, BEFORE THE FIRST DEPLOYMENT (qits-5767): the deployer has every service
	// made by nodes-control, whose agent on this host talks to Docker. The agent joins as this host's
	// target, so the target is declared here already; its runner starts further down. Then
	// nodes-control takes over the three services no deployment works without. See pipeline_nodes.go.
	phases = append(phases, pipeline.localhostTarget())
	phases = append(phases, pipeline.nodesControl())
	phases = append(phases, pipeline.nodeAgent())
	phases = append(phases, pipeline.nodesTakeover())
	// STEP TWO OF FOUR: THE PLATFORM, UP AS IT RUNS IN STEADY STATE, BEFORE ANYTHING IS BUILT.
	// Step one is everything above — the local builds, out of the qits-maven-seed volume, with
	// the bootstrap ingress serving the progress page. Here the deployer puts each seed image
	// live at its real release tag through its manual door, and the edge's deployment, last,
	// retires the ingress. The deployer itself is not among them: its self-update stays last
	// of the train.
	// ALL BUT THE REGISTRY (qits-3273): the seed registry holds this host's 443 until the host
	// has joined its tunnel, below.
	for _, name := range model.SeedDeployed {
		if name != model.SeedDeployedAfterHostJoin && !slices.Contains(model.SeedDeployedForTheTrain, name) {
			phases = append(phases, pipeline.seedDeploy(name))
		}
	}
	// STEP THREE: THE TARGET'S RUNNER, AND IT HAS TO BE CONNECTED BEFORE THE FIRST RUN IS ASKED FOR.
	// Every qits-release step is a lease on a qits-system target, so every release request
	// below is this host's target's or nobody's — a request with no target stays queued until
	// its wait gives up. Separate
	// phases because they fail differently: target-localhost declared the target above, target-runner
	// starts its container, and the last waits for qits-system to say the target is connected
	// and lifts the quarantine a new target starts in. After the seed deploys, because the target registers with the qits-system
	// the platform runs in steady state — qits-system is a seed service for exactly this —
	// and it stays as the platform's own target: nothing below decommissions it. In both
	// arms, because a warm rerun finds the container stopped as often as it finds it running.
	// A platform whose targets are somebody else's is passed by — see
	// PipelinePhases.targetDecision. It replaced this host's CI runner here and its
	// workspaces runner after the train.
	//
	// THE HOST JOINS ITS OWN PRIVATE NETWORK BETWEEN THE DECLARATION AND THE RUNNER
	// (qits-2830). From seed-deploy-artifacts-goservice on, registry.qits.<domain> answers only
	// at the deployed registry inside WireGuard, so every host pull from here on — a warm
	// rerun's runner image, every deploy of the train, every rollback and runner rollover — needs this host's
	// qits0 tunnel. The join needs the target's id, which target-localhost settles; the runner
	// pull is target-runner's, after it. qits-network-access, whose API the join calls, was
	// seed-deployed before it.
	//
	// AFTER THE GATEWAY CUTOVER THE SAME JOIN GOES THROUGH qits-gateway (qits-3284). It holds
	// UDP 47812 and reports itself to qits-network-access, which then hands out its key and
	// endpoint; it was seed-deployed before the edge for that. Before the cutover it is in
	// standby and the join goes to the private edge, as it always did. Nothing here chooses.
	phases = append(phases, pipeline.hostJoin())
	// THE REGISTRY'S SEED DEPLOY, NOW THAT THE HOST HAS ITS TUNNEL (qits-3273). It removes the
	// seed registry and its 443; from here on the host pulls through qits0, and
	// registry-tunnel proves that before the runner's pull needs it.
	phases = append(phases, pipeline.seedDeploy(model.SeedDeployedAfterHostJoin))
	phases = append(phases, pipeline.registryTunnel())
	// The host resolves the platform's names through its tunnel now, nodes-control's among them.
	phases = append(phases, pipeline.nodeAgentHome())
	// THE NAMES THE TARGET DIALS, proved before it dials (qits-3273: no edge). The runner
	// reaches qits-system, the idp and the registry by their names, resolved by qits-dns to
	// the services themselves, over a certificate it trusts — public, or the platform CA's.
	// After the registry's seed deploy, because that name is one of them.
	phases = append(phases, pipeline.namesReady())
	phases = append(phases, pipeline.localhostRunner())
	phases = append(phases, pipeline.localhostTargetConnected())
	// No release step starts on a node whose mirror does not serve (qits-4827).
	phases = append(phases, pipeline.localhostTargetMirrors())
	// qits-maintenance and qits-release, which the train needs (qits-4061): after the registry
	// and the target, see PlatformModel.SEED_DEPLOYED_FOR_THE_TRAIN.
	for _, name := range model.SeedDeployedForTheTrain {
		phases = append(phases, pipeline.seedDeploy(name))
	}
	// THE ANDROID SIGNING KEY, once qits-release answers with its sealing key (qits-2397):
	// imported, kept, or made — and a made key stops the run until a person has its files.
	// Before the train, whose release of an app would need it.
	phases = append(phases, signingKey.settle())
	// STEP FOUR: THE TRAIN, and the one part of the plan that is not known up front. What is
	// pushed, what is released and in which order are what the checkouts DECLARE (qits-3:
	// BootOrder over CutoverRules), and the checkouts do not exist until `sources` has cloned
	// them. So this phase derives the train and hands it back as its follow-up phases: every
	// push first, then one qits-release request per publisher, then one per deployable
	// (qits-4061). A dependency cycle fails it before any of them runs.
	//
	// For a seed-deployed application its request is a REdeployment: the release's own image
	// replaces the seed image. Every repository's public address existed before the first
	// push (`git-repos`, above), so the train needs no registration phase.
	phases = append(phases, pipeline.planTrain())
	// AFTER THE TRAIN'S LAST DEPLOYMENT, qits-maintenance opens bump requests by itself again:
	// deployment-settings held them back, so none took the train's release memory.
	phases = append(phases, pipeline.bumpsOn())
	// Its clean-up too, held back the same way: only now is everything the bootstrap put into
	// the store released again, and named by what runs.
	phases = append(phases, pipeline.cleanupOn())
	// Every service is nodes-control's by now, and none has a second copy (qits-5767).
	phases = append(phases, pipeline.nodesHomes())
	phases = append(phases, pipeline.summary())
	// LAST, AND AFTER THE SUMMARY ON PURPOSE. The summary phase only BUILDS the account —
	// BootstrapCommand prints it once the engine has run everything — so a phase below it still
	// reads before the closing text, and the reclaim is the run's own housekeeping rather than
	// part of what a person is told about the platform. It is also the only order in which the
	// seed caches are provably finished with: nothing above may build after it.
	phases = append(phases, pipeline.teardownBootstrapBuilder())
	return phases, nil
}
