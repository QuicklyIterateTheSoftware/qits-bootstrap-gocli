package phases

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// The plan is built before anything runs, which is what makes "9 of 47" a fact — and the train is
// planned by its own phase once the checkouts exist. planIDs builds the plan and runs that phase
// against the estate fixture, so every assertion here sees the whole run. Java: BootstrapPlanTest.

// planEstateDir is the estate fixture: the Java CLI's src/test/resources/estate, byte for byte.
const planEstateDir = "../estate/testdata/estate"

// planWithDomain is every plan's environment: a run without a domain is refused before the plan is
// built, so the domain and its address are the fixture's, under whatever the test adds.
func planWithDomain(env map[string]string) map[string]string {
	withDomain := map[string]string{"QITS_DOMAIN": "qits-dev.eu", "QITS_PUBLIC_IP": "203.0.113.7"}
	for k, v := range env {
		withDomain[k] = v
	}
	return withDomain
}

func planBoot(t *testing.T, env map[string]string, checkouts estate.Checkouts) *Boot {
	t.Helper()
	b := testBoot(t, env, nil, nil)
	b.deriveEstateFrom(checkouts)
	return b
}

func planPhases(t *testing.T, env map[string]string) []engine.Phase {
	t.Helper()
	plan, err := BootstrapPlan(planBoot(t, planWithDomain(env), estate.Fixture(planEstateDir)))
	if err != nil {
		t.Fatal(err)
	}
	return planExpandTrain(t, plan)
}

// planExpandTrain is plan-train, run the way the engine runs it: its follow-ups go in right after
// it.
func planExpandTrain(t *testing.T, phases []engine.Phase) []engine.Phase {
	t.Helper()
	at := slices.Index(planIDsOf(phases), "plan-train")
	if at < 0 {
		t.Fatal("the plan has no plan-train phase")
	}
	pc := &recorder{}
	if err := phases[at].Action(context.Background(), pc); err != nil {
		t.Fatal(err)
	}
	expanded := append([]engine.Phase(nil), phases[:at+1]...)
	expanded = append(expanded, pc.followUps...)
	return append(expanded, phases[at+1:]...)
}

func planIDsOf(phases []engine.Phase) []string {
	ids := make([]string, len(phases))
	for i, p := range phases {
		ids[i] = p.ID
	}
	return ids
}

func planIDs(t *testing.T, env map[string]string) []string {
	t.Helper()
	return planIDsOf(planPhases(t, env))
}

var planWarm = map[string]string{"QITS_SKIP_BUILD": "1"}

// planArms is the two arms every "in both arms" test runs: a bootstrap from nothing, and
// --skip-build.
var planArms = []struct {
	name string
	env  map[string]string
}{{"cold", nil}, {"warm", planWarm}}

// planSubsequence fails unless want appears in ids in this order, gaps allowed.
func planSubsequence(t *testing.T, ids []string, want ...string) {
	t.Helper()
	i := 0
	for _, id := range ids {
		if i < len(want) && id == want[i] {
			i++
		}
	}
	if i < len(want) {
		t.Errorf("no subsequence %v: stopped at %q\n%v", want, want[i], ids)
	}
}

func planContains(t *testing.T, ids []string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !slices.Contains(ids, w) {
			t.Errorf("the plan has no %s", w)
		}
	}
}

func planLacks(t *testing.T, ids []string, unwanted ...string) {
	t.Helper()
	for _, u := range unwanted {
		if slices.Contains(ids, u) {
			t.Errorf("the plan has %s", u)
		}
	}
}

func planExactly(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
}

func planCount(ids []string, match func(string) bool) int {
	n := 0
	for _, id := range ids {
		if match(id) {
			n++
		}
	}
	return n
}

func planFiltered(ids []string, match func(string) bool) []string {
	var out []string
	for _, id := range ids {
		if match(id) {
			out = append(out, id)
		}
	}
	return out
}

func planIs(id string) func(string) bool { return func(s string) bool { return s == id } }

func planPrefix(prefix string) func(string) bool {
	return func(s string) bool { return strings.HasPrefix(s, prefix) }
}

// THE PLAN PARITY: for a fixed config and estate, the Go plan lists exactly the phase ids, in
// order, that the Java plan lists. testdata/plan-full.golden and plan-skip-build.golden are the
// Java BootstrapPlan.build of qits-bootstrap-cli at c5916e0 with plan-train's follow-ups put in
// right after it — the same input as planPhases: QITS_DOMAIN=qits-dev.eu,
// QITS_PUBLIC_IP=203.0.113.7 (plus QITS_SKIP_BUILD=1), Boot.deriveEstateFrom(EstateFixture). They
// were printed by testdata/javaplan/PlanRun.java, compiled with javac against the Java CLI's main
// and test sources (run.sh). Since then two ids left both: push-bootstrap-javalib and
// push-containers-driver, because the Go port retired those repositories with the Java CLI
// (qits-4295, model.RetiredRepos) and a retired repository is not hosted. The Java CLI is
// archived, so the goldens are this program's now: refresh them from planPhases whenever the
// estate fixture is refreshed.
func TestBootstrapPlanParityWithTheJavaPlan(t *testing.T) {
	cases := []struct {
		golden string
		env    map[string]string
	}{{"plan-full", nil}, {"plan-skip-build", planWarm}}
	for _, c := range cases {
		t.Run(c.golden, func(t *testing.T) {
			planGoldenCompare(t, c.golden, planPhases(t, c.env))
		})
	}
}

func TestBootstrapPlanABootstrapFromNothingHasEveryPhaseAndEachOneOnlyOnce(t *testing.T) {
	phases := planPhases(t, nil)
	ids := planIDsOf(phases)

	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			t.Errorf("%s twice", id)
		}
		seen[id] = true
	}
	// The network is joined second, right after the daemon is proved reachable and before the
	// first address is dialled: every address this CLI uses is a wire alias on qits-net.
	// The wrapper comes before the sources because the sources are read out of it, and a cold
	// machine has none: that phase clones it from the org.
	// THE HOST RULE IS THIRD, before anything can dial a platform name: every *.localhost
	// name resolves to ::1 and the swarm ingress mesh serves IPv4 only, so a client that meets
	// the landmine hangs rather than failing over.
	start := []string{"preflight", "network", "ipv6-loopback", "host-oom",
		"host-bbr", "bootstrap-ingress-prepare", "bootstrap-ingress", "wrapper", "sources",
		"recorded-state", "android-signing-key-check", "seed-golden-masters", "seed-pacts",
		"maven-seed"}
	planExactly(t, ids[:len(start)], start...)
	// The repositories are created before the train is planned, and every push it plans comes
	// before every replay and every deploy.
	planSubsequence(t, ids, "git-repos", "target-connected", "plan-train", "push-oci", "push-spa-idp",
		"release-integrations-quarkus", "deploy-idp")
	// qits-network-access is built and seed-deployed, and the host joins its private network
	// once, between the target's declaration and its runner (qits-2830). The registry's seed
	// deploy and the two proofs follow the join (qits-3273).
	planSubsequence(t, ids, "seed-image-network-access-goservice",
		"seed-deploy-network-access-goservice", "target-localhost", "host-join",
		"seed-deploy-artifacts-goservice", "registry-tunnel", "names-ready", "target-runner",
		"target-connected")
	// qits-gateway is built after qits-network-access and seed-deployed right after it, so
	// host-join finds the tunnel's holder up whichever of the two holds it (qits-3284).
	planSubsequence(t, ids, "seed-image-network-access-goservice",
		"seed-image-gateway", "seed-deploy-network-access-goservice", "seed-deploy-gateway",
		"host-join")
	// No edge is built or deployed (qits-3273).
	planLacks(t, ids, "seed-image-edge", "seed-deploy-edge", "deploy-edge", "edge-cert", "certificates-writer")
	end := []string{"deploy-deployments-goservice", "bumps-on", "cleanup-on", "summary",
		"teardown-bootstrap-builder"}
	planExactly(t, ids[len(ids)-len(end):], end...)
	for _, phase := range phases {
		if strings.TrimSpace(phase.Title) == "" {
			t.Errorf("%s has no title", phase.ID)
		}
	}
}

// The node mirror's image is in the store before the host's runner pulls it (qits-4827), and built
// after the toolchain and the contract jars its build takes from the seed volume.
func TestBootstrapPlanTheNodeMirrorIsBuiltAndPushedBeforeTheTargetNeedsIt(t *testing.T) {
	planSubsequence(t, planIDs(t, nil), "seed-golden-masters", "maven-seed",
		"seed-toolchain", "seed-image-mirror-node", "images-publish", "target-localhost",
		"target-mirrors", "plan-train")
}

// THE CONTRACT JARS ARE IN THE FILE REPOSITORY BEFORE ANYTHING IS BUILT (qits-889): the seed
// images pin pacts and qits-idp's golden masters, and maven-seed builds two contracts kits that
// compile against golden masters. Neither phase needs a server, so both precede everything of the
// platform; the store gets them from store-seed.
func TestBootstrapPlanTheContractJarsAreInTheFileRepositoryBeforeTheFirstBuild(t *testing.T) {
	ids := planIDs(t, nil)
	planSubsequence(t, ids, "sources", "seed-golden-masters", "seed-pacts",
		"maven-seed", "seed-image-artifacts-goservice")
	planLacks(t, ids, "publish-golden-masters", "publish-pacts")
	planLacks(t, planIDs(t, planWarm), "seed-pacts", "seed-golden-masters")
}

// THE @qits npm PACKAGES ARE BUILT BEFORE THE FIRST IMAGE THAT CARRIES A CLIENT (qits-889): the
// mirror is the first, and every one of the nine builds its client against the qits-npm-seed
// tarballs in its own seed-image phase. A warm rerun builds no client and so no package.
func TestBootstrapPlanTheNpmPackagesAreBuiltBeforeTheFirstSeedClient(t *testing.T) {
	ids := planIDs(t, nil)
	planSubsequence(t, ids, "sources", "maven-seed", "seed-npm-packages", "seed-image-artifacts-goservice")
	for _, client := range model.SeedClients() {
		if slices.Index(ids, "seed-npm-packages") >= slices.Index(ids, "seed-image-"+client) {
			t.Errorf("seed-npm-packages is not before seed-image-%s", client)
		}
	}
	planLacks(t, planIDs(t, planWarm), "seed-npm-packages")
}

// EVERY COMPILE-SCOPED COORDINATE A SEED IMAGE TAKES FROM ANOTHER REPOSITORY'S RELEASE LANDS BEFORE
// THAT IMAGE (qits-889): none is left. The Go qits-projects (qits-3398) and the Go qits-system
// (qits-4784) compile against no daemon contract. qits-ci's pin of the qits binary and its daemon
// contract went with it (qits-4058).
func TestBootstrapPlanTheDaemonContractsTheSeedImagesCompileAgainstLandBeforeThem(t *testing.T) {
	ids := planIDs(t, nil)
	planLacks(t, ids, "seed-qits-platform-access-cli-binary", "seed-qits-ci-daemon-protocol", "seed-image-ci",
		"seed-qits-workspace-daemon-protocol", "seed-qits-projects-daemon-protocol", "seed-image-projects")
	planSubsequence(t, ids, "seed-image-projects-goservice", "seed-image-system")
	planLacks(t, planIDs(t, planWarm), "seed-qits-workspace-daemon-protocol",
		"seed-qits-platform-access-cli-binary", "seed-image-projects-goservice")
}

// NO PHASE BEFORE seed-idp TALKS TO A STORE OR A MIRROR (qits-889). Nothing in phase 1 publishes,
// and no store or mirror is started by hand: the seed builds resolve from the qits-maven-seed file
// repository and upstream. The two fixed-commit npm publishes are gone with it — no lockfile at any
// pin resolves 0.0.x of either package.
func TestBootstrapPlanNoPhaseBeforeTheIdpPublishesOrStartsAStore(t *testing.T) {
	retired := regexp.MustCompile(`^publish-qits-(userflows|coding-agents|auth-core|registries-oci|` +
		`eventstream|githost-events|containers-driver|containers-client|runner)$`)
	for _, arm := range planArms {
		t.Run(arm.name, func(t *testing.T) {
			ids := planIDs(t, arm.env)
			beforeIdp := ids[:slices.Index(ids, "seed-idp")]
			if n := planCount(beforeIdp, planPrefix("publish-")); n != 0 {
				t.Errorf("%d publish phases before seed-idp", n)
			}
			planLacks(t, beforeIdp, "seed-artifacts", "seed-mirror", "store-seed",
				"images-publish", "seed-images-publish", "daemon-publish")
			planLacks(t, ids, "seed-artifacts", "seed-mirror", "publish-ui-components",
				"publish-angular", "publish-golden-masters")
			if n := planCount(ids, retired.MatchString); n != 0 {
				t.Errorf("%d retired publishes", n)
			}
		})
	}
}

// STORE-SEED FILLS THE STORE ONCE, AFTER THE IDP AND THE STACK, AND IS THE FIRST PUBLISH OF THE
// BOOT: after register-token — the seed stack is healthy and the idp answers, so the publishing
// credential can be commissioned — and before images-publish, inside the publish half that
// publish-credential-release closes. In both arms: a warm rerun uploads what the volume still holds
// that the store lacks.
func TestBootstrapPlanTheStoreIsSeededAfterTheIdpAndBeforeTheImagesArePublished(t *testing.T) {
	for _, arm := range planArms {
		t.Run(arm.name, func(t *testing.T) {
			ids := planIDs(t, arm.env)
			planSubsequence(t, ids, "seed-idp", "seed-stack", "seed-health",
				"register-token", "store-seed", "registry-ready", "images-publish",
				"seed-images-publish", "daemon-publish", "publish-credential-release")
			planBefore(t, ids, "images-publish", "registry-ready")
			planBefore(t, ids, "registry-ready", "docker-anchor")
			planBefore(t, ids, "docker-anchor", "dns-records")
			planBefore(t, ids, "dns-records", "store-seed")
		})
	}
}

// planBefore fails unless the phase right before id is want.
func planBefore(t *testing.T, ids []string, id, want string) {
	t.Helper()
	at := slices.Index(ids, id)
	if at < 1 || ids[at-1] != want {
		t.Errorf("the phase before %s is not %s", id, want)
	}
}

// NO IMAGE IS PUSHED BEFORE THE REGISTRY NAME ANSWERS OVER A CERTIFICATE THIS HOST TRUSTS — in both
// arms (owner ruling 2026-11-05; since qits-3273 that may be the temporary certificate, signed by
// the platform CA that docker-anchor gave the docker daemon). Both pushing phases sit after
// registry-ready; so does every seed deploy, whose pull goes through the same name. The seed
// registry holds 443 from its first start: the handoff is the phase straight before the seed stack.
func TestBootstrapPlanNoPushPhaseRunsBeforeTheRegistryCertificateIsProven(t *testing.T) {
	for _, arm := range planArms {
		t.Run(arm.name, func(t *testing.T) {
			ids := planIDs(t, arm.env)
			if n := planCount(ids, planIs("registry-ready")); n != 1 {
				t.Errorf("registry-ready %d times", n)
			}
			proven := slices.Index(ids, "registry-ready")
			for _, push := range []string{"images-publish", "seed-images-publish"} {
				if slices.Index(ids, push) <= proven {
					t.Errorf("%s before registry-ready", push)
				}
			}
			for i, id := range ids {
				if strings.HasPrefix(id, "seed-deploy-") && i <= proven {
					t.Errorf("%s before registry-ready", id)
				}
			}
			planSubsequence(t, ids, "seed-tls", "registry-tls-handoff", "seed-stack",
				"seed-health", "docker-anchor", "registry-ready", "images-publish",
				"seed-images-publish", "seed-deploy-idp", "seed-deploy-artifacts-goservice",
				"registry-tunnel", "names-ready")
			planBefore(t, ids, "seed-stack", "registry-tls-handoff")
			// The registry's proof is names-ready's, narrowed: it comes before every push, and the
			// full gate stays where the target needs it.
			if proven >= slices.Index(ids, "names-ready") {
				t.Error("registry-ready is not before names-ready")
			}
		})
	}
}

// THE REGISTRY'S RECORD IS LISTED IN THE ZONE BEFORE ANYTHING LOOKS THE NAME UP (qits-2293), in both
// arms: dns-records reads the Hetzner zone and resolves nothing, and registry-ready — the first
// phase to dial registry.qits.<domain> — follows it with only docker-anchor between them, which
// dials qits-certificates by its alias. So the first lookup finds the record instead of caching
// NXDOMAIN.
func TestBootstrapPlanTheRegistryRecordIsListedBeforeTheRegistryNameIsDialled(t *testing.T) {
	for _, arm := range planArms {
		t.Run(arm.name, func(t *testing.T) {
			ids := planIDs(t, arm.env)
			if n := planCount(ids, planIs("dns-records")); n != 1 {
				t.Errorf("dns-records %d times", n)
			}
			at := slices.Index(ids, "dns-records")
			planExactly(t, ids[at:at+3], "dns-records", "docker-anchor", "registry-ready")
			planSubsequence(t, ids, "seed-stack", "seed-health", "dns-records",
				"registry-ready", "images-publish", "names-ready")
		})
	}
}

// The target's runner image is built before the seed stack, so it exists by the time it is
// started. The ci-slot image every run executes in is a step image built before both. No
// qits-ci-daemon is built (qits-4058), and nothing the Java runner needed (qits-4858).
func TestBootstrapPlanTheRunnerImageIsBuiltBeforeTheStack(t *testing.T) {
	ids := planIDs(t, nil)
	planSubsequence(t, ids, "step-image-ci-slot", "system-runner-image", "seed-stack")
	planLacks(t, ids, "runner-image", "ci-daemon", "seed-qits-runner", "musl-builder")
	planLacks(t, planIDs(t, planWarm), "system-runner-image", "step-image-ci-slot")
}

// QITS-MAINTENANCE AND QITS-RELEASE ARE SEEDED, AND THE IMAGE EVERY QITS-RELEASE STEP RUNS IN IS
// BUILT FROM TWO OF THE SEED'S OWN BUILDS (qits-4061): the seed qits-release image and ci-slot,
// before it. It is pushed with the step images, so after the stack is healthy.
func TestBootstrapPlanTheReleaseServiceAndItsToolsImageAreSeeded(t *testing.T) {
	ids := planIDs(t, nil)
	planSubsequence(t, ids, "seed-image-maintenance-goservice", "seed-image-release",
		"seed-image-release-pinned", "step-image-ci-slot", "step-image-release-tools", "seed-stack", "images-publish")
	planSubsequence(t, ids, "target-connected", "target-mirrors", "seed-deploy-maintenance-goservice",
		"seed-deploy-release", "plan-train")
	warm := planIDs(t, planWarm)
	planLacks(t, warm, "step-image-release-tools", "seed-image-release")
	planContains(t, warm, "seed-deploy-release")
}

// THE IMAGES GO INTO THE STORE AFTER THE SEED STACK IS HEALTHY AND BEFORE THE PUBLISHING CREDENTIAL
// IS HANDED BACK — IN BOTH ARMS. The push goes through the edge, it presents that credential, and
// qits-ci refuses a run whose step image the store cannot pin.
func TestBootstrapPlanTheImagesArePushedBetweenTheStackAndTheCredentialsReturn(t *testing.T) {
	for _, arm := range planArms {
		t.Run(arm.name, func(t *testing.T) {
			ids := planIDs(t, arm.env)
			planSubsequence(t, ids, "seed-stack", "seed-health", "register-token",
				"registry-ready", "images-publish", "seed-images-publish", "daemon-publish",
				"publish-credential-release", "qits-project")
			at := slices.Index(ids, "images-publish")
			planExactly(t, ids[at:at+3], "images-publish", "seed-images-publish", "daemon-publish")
		})
	}
}

// THE TARGET IS STARTED AND CONNECTED BEFORE THE FIRST RUN IS ASKED FOR — IN BOTH ARMS. Every CI
// run is a lease on a qits-system target (qits-1547), so a release replay with no target queues
// until its wait gives up. After the seed deploys, qits-system's among them, because the target
// registers with the qits-system the platform runs in steady state; and it is a container, never a
// deployment, so nothing in the plan deploys one — or takes it down again. The CI runner's pair and
// the workspaces runner's are both gone.
func TestBootstrapPlanTheTargetIsStartedAndConnectedBeforeTheFirstRun(t *testing.T) {
	for _, arm := range planArms {
		t.Run(arm.name, func(t *testing.T) {
			ids := planIDs(t, arm.env)
			planSubsequence(t, ids, "seed-health", "images-publish",
				"publish-credential-release", "qits-project", "git-repos",
				"seed-deploy-system", "target-localhost", "host-join", "seed-deploy-artifacts-goservice",
				"registry-tunnel", "names-ready", "target-runner", "target-connected", "plan-train")
			// The host joins the private network between the declaration and the runner's start
			// (qits-2830); the registry's seed deploy frees 443 and the platform's names are proved
			// through the tunnel right before the runner dials them (qits-3273).
			target := slices.Index(ids, "target-localhost")
			planExactly(t, ids[target-1:target+12],
				"seed-deploy-gateway", "target-localhost", "host-join", "seed-deploy-artifacts-goservice",
				"registry-tunnel", "names-ready", "target-runner", "target-connected",
				// No release step starts before the node's mirror serves (qits-4827).
				"target-mirrors",
				// What the train needs, after the registry and the target (qits-4061).
				"seed-deploy-maintenance-goservice", "seed-deploy-release",
				// The Android signing key, once qits-release answers (qits-2397).
				"android-signing-key", "plan-train")
			if n := planCount(ids, planPrefix("target-")); n != 4 {
				t.Errorf("%d target- phases, want 4", n)
			}
			planLacks(t, ids, "runner-localhost", "runner-connected",
				"workspaces-runner-localhost", "workspaces-runner-connected")
			if n := planCount(ids, func(id string) bool { return strings.Contains(id, "decommission") }); n != 0 {
				t.Errorf("%d decommissions", n)
			}
		})
	}
}

// THE HOST JOINS ITS OWN PRIVATE NETWORK BEFORE ANYTHING PULLS FROM A PRIVATE NAME (qits-2830), in
// both arms:
//   - qits-network-access and qits-gateway are seed-deployed while the seed registry still serves
//     its name publicly;
//   - host-join is after target-localhost, which settles the target id it joins as, and before the
//     registry's own seed deploy, whose twin held 443 until then (qits-3273);
//   - and before target-runner — whose warm-rerun pull is a host pull of the private registry — and
//     before plan-train, whose deploys all are.
func TestBootstrapPlanTheHostJoinsAfterTheTargetAndBeforeAnyPrivatePull(t *testing.T) {
	for _, arm := range planArms {
		t.Run(arm.name, func(t *testing.T) {
			ids := planIDs(t, arm.env)
			networkAccess := slices.Index(ids, "seed-deploy-network-access-goservice")
			if networkAccess < 0 {
				t.Fatal("no seed-deploy-network-access-goservice")
			}
			// qits-onboarding before the target it mints for (qits-4784), and the gateway after the
			// peers' source (qits-3284).
			planExactly(t, ids[networkAccess+1:networkAccess+4],
				"seed-deploy-onboarding", "seed-deploy-gateway", "target-localhost")
			join := slices.Index(ids, "host-join")
			if join <= slices.Index(ids, "target-localhost") {
				t.Error("host-join is not after target-localhost")
			}
			for _, later := range []string{"seed-deploy-artifacts-goservice", "registry-tunnel", "names-ready",
				"target-runner", "target-connected", "plan-train"} {
				if join >= slices.Index(ids, later) {
					t.Errorf("host-join is not before %s", later)
				}
			}
			if n := planCount(ids, planIs("host-join")); n != 1 {
				t.Errorf("host-join %d times", n)
			}
		})
	}
	// The train's every deploy pulls from the private registry: all of them after the join.
	trained := planIDs(t, nil)
	join := slices.Index(trained, "host-join")
	deploys := 0
	for i, id := range trained {
		if strings.HasPrefix(id, "deploy-") {
			deploys++
			if i <= join {
				t.Errorf("%s before host-join", id)
			}
		}
	}
	if deploys == 0 {
		t.Error("the train deploys nothing")
	}
}

// THE OWNER'S FOUR STEPS, IN BOTH ARMS. Everything the platform needs is built locally first; then
// the platform comes up as it runs in steady state — the seed images put live by the deployer at
// their release tag, the registry last of them, after the host has joined; then this host's target;
// and only then the first build, the release replays and the train.
//   - The project, the repositories and the platform environment are all before the first seed
//     deploy: the spec is read name-addressed at the tag, and the manual door deploys nothing
//     without a designated environment.
//   - The seed images are in the store before the publishing credential goes back — and so before
//     the first deploy that pulls one.
//   - The deployer is not seed-deployed: its self-update stays last of the train.
func TestBootstrapPlanTheSeedImagesAreDeployedAfterTheRepositoriesAndBeforeTheTargetAndTheFirstBuild(t *testing.T) {
	for _, arm := range planArms {
		t.Run(arm.name, func(t *testing.T) {
			ids := planIDs(t, arm.env)
			seedDeploys := planFiltered(ids, planPrefix("seed-deploy-"))
			planExactly(t, seedDeploys, "seed-deploy-idp", "seed-deploy-certificates-goservice",
				"seed-deploy-projects-goservice", "seed-deploy-workspaces-goservice", "seed-deploy-events-goservice",
				"seed-deploy-dns", "seed-deploy-githost-goservice",
				"seed-deploy-system",
				"seed-deploy-network-access-goservice", "seed-deploy-onboarding", "seed-deploy-gateway",
				"seed-deploy-artifacts-goservice",
				"seed-deploy-maintenance-goservice", "seed-deploy-release")
			// Contiguous but the last three: nothing builds, publishes or pushes in the middle of
			// step two. The registry's waits for the host's join (qits-3273); qits-maintenance's
			// and qits-release's for the target (qits-4061).
			first := slices.Index(ids, "seed-deploy-idp")
			planExactly(t, ids[first:first+len(seedDeploys)-3], seedDeploys[:len(seedDeploys)-3]...)
			planSubsequence(t, ids, "seed-deploy-gateway", "target-localhost", "host-join",
				"seed-deploy-artifacts-goservice")
			planSubsequence(t, ids, "seed-images-publish", "publish-credential-release", "qits-project",
				"git-repos", "environment", "deployment-settings", "certificate-ready", "seed-names",
				"seed-deploy-idp")
			// THE CERTIFICATE IS THE LAST THING BEFORE THE FIRST DEPLOYMENT (qits-4836): the
			// deployer hands it to every service, from the first on. THE SETTINGS ARE RIGHT BEFORE
			// IT: every seed deploy — the certificates writer's ACME rows above all — reads its
			// environment from them, and the environment reconcile before them is what proves the
			// deployer answers writes. Between the two, the names the deployed services ask for
			// (qits-4838).
			planExactly(t, ids[first-4:first], "environment", "deployment-settings", "certificate-ready", "seed-names")
			if n := planCount(ids, planIs("deployment-settings")); n != 1 {
				t.Errorf("deployment-settings %d times", n)
			}
			planSubsequence(t, ids, "target-localhost", "seed-deploy-artifacts-goservice",
				"names-ready", "target-connected", "plan-train", "push-integrations-angular",
				"release-integrations-angular", "deploy-idp", "deploy-certificates-goservice",
				"deploy-deployments-goservice", "summary")
			planLacks(t, ids, "deploy-edge", "seed-deploy-deployments-goservice", "seed-deploy-oci-postgresql")
			// The environment is reconciled once, before the first deployment of either kind.
			if n := planCount(ids, planIs("environment")); n != 1 {
				t.Errorf("environment %d times", n)
			}
		})
	}
}

func TestBootstrapPlanTheSeedOrderIsTheOneTheDependenciesForce(t *testing.T) {
	ids := planIDs(t, nil)

	// maven-seed fills the file repository every seed image resolves from, so every image is
	// after it — in the order the libraries' consumers force, not one a store would.
	planSubsequence(t, ids, "maven-seed",
		"seed-image-artifacts-goservice", "seed-image-githost-goservice", "seed-image-oci-postgresql",
		"seed-image-events-goservice", "seed-postgres",
		"seed-image-deployments-goservice", "seed-image-idp",
		"seed-image-projects-goservice",
		"seed-image-system", "seed-image-onboarding", "step-image-ci-base",
		"step-image-ci-slot", "system-runner-image")
	// The system image consumes the jars maven-seed builds, and the store holds them by then,
	// from store-seed. No qits-ci image (qits-4058).
	planSubsequence(t, ids, "maven-seed", "seed-image-system", "store-seed", "deploy-projects-goservice")
	planLacks(t, ids, "seed-image-ci", "ci-daemon", "seed-deploy-ci")
	planSubsequence(t, ids, "store-seed", "deploy-githost-goservice")
	// No edge image: the edge is retired (qits-3273).
	planLacks(t, ids, "seed-image-edge")
	// AND THE IDENTITY ORDER INSIDE IT. The seed services' clients are created against a
	// running idp, so the idp comes up alone between the bootstrap's own pair and the five it
	// makes — and compose-file is BELOW all three, because the secrets it renders do not exist
	// until the idp has issued them.
	planSubsequence(t, ids, "system-runner-image", "idp-bootstrap-client", "seed-idp",
		"idp-clients", "compose-file", "seed-stack", "seed-health", "register-token")
	// The deployer's extras file and the two phases that moved it into qits-configuration are
	// gone with that service (qits-765): the settings go to the deployer's own store.
	planLacks(t, ids, "pd-extras", "configuration-import", "configuration-flip",
		"seed-image-configuration", "seed-deploy-configuration", "deploy-configuration")
	planSubsequence(t, ids, "system-runner-image", "seed-health", "deployment-settings")
	// The phase that wrote a secret per client into the generated files is gone outright.
	planLacks(t, ids, "idp-secrets")
	// postgres before every file that addresses it: the deployer refuses to boot without the
	// database, and seed-stack is what starts the deployer.
	// postgres before seed-idp too, and for two reasons at once: the idp refuses to boot
	// without its database, and idp-clients records every issued secret in the deployer's
	// registry on that same server.
	planSubsequence(t, ids, "seed-image-oci-postgresql", "seed-postgres",
		"idp-bootstrap-client", "seed-idp", "idp-clients", "compose-file", "seed-stack")
	// The git host is in the seed stack rather than started by hand: nothing needs it before
	// compose brings it up, and git-repos — the first phase that PUTs against it — is after
	// the health wait.
	planSubsequence(t, ids, "seed-image-githost-goservice", "seed-stack", "seed-health", "git-repos")
	// The retired pair is built by nothing: one component replaced both.
	planLacks(t, ids, "seed-image-cd", "seed-image-serviceregistry")
}

// EVERY DEPLOY IS ITS OWN PHASE, AFTER EVERY REPLAY, IN AN ORDER EVERY CUTOVER RULE HOLDS. The order
// itself is BootOrderEstateTest's and CutoverRulesTest's; this is the plan carrying it out: each
// cutover pair and each RUNTIME edge among the deploys (the idp's idp:client) puts its two phases
// in that order.
func TestBootstrapPlanEveryDeployableIsItsOwnPhaseInTheOrderTheTrainRunsIn(t *testing.T) {
	ids := planIDs(t, nil)
	fixture, err := estate.DeriveEstate(estate.Fixture(planEstateDir))
	if err != nil {
		t.Fatal(err)
	}
	deploys := fixture.Deploys()

	var wantDeploys []string
	for _, name := range deploys {
		wantDeploys = append(wantDeploys, "deploy-"+name)
	}
	planExactly(t, planFiltered(ids, planPrefix("deploy-")), wantDeploys...)
	for _, rule := range estate.ExpandRules(estate.Rules, deploys) {
		if slices.Index(ids, "deploy-"+rule.Before) >= slices.Index(ids, "deploy-"+rule.After) {
			t.Errorf("%s before %s: %s", rule.Before, rule.After, rule.Reason)
		}
	}
	for _, name := range deploys {
		if name != "idp" && name != "observability-goservice" &&
			slices.Index(ids, "deploy-idp") >= slices.Index(ids, "deploy-"+name) {
			t.Errorf("%s declares idp:client", name)
		}
	}
	// Every replay before the first deploy: a deployable's build pins what they publish.
	lastReplay := -1
	for i, id := range ids {
		if strings.HasPrefix(id, "release-") {
			lastReplay = i
		}
	}
	if lastReplay >= slices.Index(ids, "deploy-"+deploys[0]) {
		t.Error("a replay after the first deploy")
	}
	planLacks(t, ids, "deploy-cd", "deploy-serviceregistry")
	// qits-network-access is seed-deployed (qits-2830) and, like every seed service, deployed
	// again in the train from its release run's image — after the idp, whose client it holds.
	planSubsequence(t, ids, "seed-deploy-network-access-goservice", "host-join", "deploy-idp",
		"deploy-network-access-goservice")
	// The same for qits-gateway (qits-3284) and qits-dns (qits-3256, D6). qits-public is a train
	// deploy only: no service the boot brings up claims a path on it.
	planSubsequence(t, ids, "seed-deploy-gateway", "host-join", "deploy-idp", "deploy-gateway")
	planSubsequence(t, ids, "seed-image-dns", "seed-deploy-events-goservice", "seed-deploy-dns",
		"deploy-idp", "deploy-dns")
	planContains(t, ids, "deploy-public")
	planLacks(t, ids, "seed-deploy-public", "seed-image-public")
	// qits-dns answers the tunnel view before the host joins, and the rows that configure it
	// are written before any seed deploy reads them.
	dns := slices.Index(ids, "seed-deploy-dns")
	if dns >= slices.Index(ids, "host-join") || dns <= slices.Index(ids, "deployment-settings") {
		t.Error("seed-deploy-dns is not between deployment-settings and host-join")
	}
	// postgres is the seed database, never a train phase: re-reading its spec from qits-githost
	// (whose storage is postgres) is a circular dependency that crash-loops it.
	planLacks(t, ids, "deploy-oci-postgresql")
	// Pre-rename spellings deploy nothing and would push to repositories nobody reads.
	planLacks(t, ids, "deploy-platform-idp", "deploy-platform-deployments",
		"deploy-platform-artifacts", "deploy-platform-docs")
}

// A DEPENDENCY CYCLE FAILS plan-train, NAMING BOTH MEMBERS, BEFORE ANY TRAIN PHASE RUNS. Two
// repositories that pin each other's gitlinks cannot be ordered, and breaking the cycle is a
// person's decision, not the boot's.
func TestBootstrapPlanAGitlinkCycleFailsTheTrainPlanNamingBoth(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "estate")
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, ".gitmodules.fixture"), "[submodule \"qits-a-javalib\"]\n"+
		"\tpath = components/a/qits-a-javalib\n\turl = ../qits-a-javalib.git\n"+
		"[submodule \"qits-b-javalib\"]\n\tpath = components/b/qits-b-javalib\n\turl = ../qits-b-javalib.git\n")
	for _, pair := range [][2]string{{"qits-a-javalib", "qits-b-javalib"}, {"qits-b-javalib", "qits-a-javalib"}} {
		write(filepath.Join(dir, pair[0], "files", ".gitmodules.fixture"),
			"[submodule \""+pair[1]+"\"]\n\tpath = "+pair[1]+"\n\turl = ../"+pair[1]+".git\n")
		write(filepath.Join(dir, pair[0], "gitlinks"), pair[1]+" 0123456789abcdef0123456789abcdef01234567\n")
	}
	phases, err := BootstrapPlan(planBoot(t, planWithDomain(nil), estate.Fixture(dir)))
	if err != nil {
		t.Fatal(err)
	}
	at := slices.Index(planIDsOf(phases), "plan-train")
	pc := &recorder{}
	err = phases[at].Action(context.Background(), pc)
	if err == nil || err.Error() != "dependency cycle: qits-a-javalib, qits-b-javalib" {
		t.Fatalf("got %v", err)
	}
	if len(pc.followUps) != 0 {
		t.Errorf("a cycle plans no train phase: %d", len(pc.followUps))
	}
}

// WHERE THE PUBLIC CLONE URL COMES INTO EXISTENCE, AND IT IS BEFORE THE FIRST PUSH RATHER THAN FORTY
// PHASES INTO THE DEPLOY TRAIN. qits-projects is a seed service, so the project is read and every
// (storage id, name) pair is registered while the bares are being made — and every push of the run
// is then name-addressed.
//   - qits-project before git-repos: a repository is registered under a project, so the project
//     has to be there before the first one is created.
//   - Both before every push, which is what puts projectId and repoName on each push's event.
//   - Both long before qits-githost's own deployment, which closes the id-addressed scheme to
//     qits-projects' client alone. The lifecycle PUTs are the only thing this run addresses that
//     way, and they are all above that cutover.
func TestBootstrapPlanTheRepositoriesAreRegisteredBeforeTheyArePushedTo(t *testing.T) {
	ids := planIDs(t, nil)
	planSubsequence(t, ids, "qits-project", "git-repos", "plan-train")
	// And the whole train that follows pushes through the address it created: every push,
	// replay and deploy is planned after git-repos.
	gitRepos := slices.Index(ids, "git-repos")
	train := 0
	for i, id := range ids {
		if strings.HasPrefix(id, "push-") || strings.HasPrefix(id, "release-") || strings.HasPrefix(id, "deploy-") {
			train++
			if i <= gitRepos {
				t.Errorf("%s before git-repos", id)
			}
		}
	}
	if train == 0 {
		t.Error("no train")
	}
	// The phase that used to hang off qits-projects' deployment is gone with the wait it was: the
	// alias table answers from the seed on.
	planLacks(t, ids, "register-repos")
}

// A warm rerun registers too: the alias table is asserted on every boot, never assumed. And it
// writes the settings too: a PUT is an upsert, and a rerun asserts them.
func TestBootstrapPlanAWarmRerunStillRegistersTheRepositoriesAndWritesTheSettings(t *testing.T) {
	warm := planIDs(t, planWarm)
	planSubsequence(t, warm, "qits-project", "git-repos", "deploy-projects-goservice")
	planSubsequence(t, warm, "environment", "deployment-settings", "seed-deploy-idp")
}

func TestBootstrapPlanTheReleasesTheWrapperBuildsInstallAreReplayedBeforeTheTrainDeploysAnything(t *testing.T) {
	ids := planIDs(t, nil)
	// Every replay follows every push and precedes every deploy.
	planSubsequence(t, ids, "push-integrations-angular", "release-integrations-angular", "deploy-idp")
	planSubsequence(t, ids, "release-integrations-quarkus", "deploy-idp")
}

// The image publishers, and the one order among them that is not a preference: the workspace base's
// replay is what puts qits/workspace-base in the registry, and both daemon builds PULL it at a
// pinned version. Replaying a daemon first builds against a tag nothing has pushed.
//
// The editor is one link further down the same chain — its Dockerfile is FROM ${WORKSPACE_IMAGE}
// with a committed qits/workspace pin — but nothing pins the editor's own image, so it is pushed and
// never replayed.
func TestBootstrapPlanTheWorkspaceBaseIsReplayedBeforeEverythingThatLayersOnIt(t *testing.T) {
	ids := planIDs(t, nil)
	planSubsequence(t, ids, "release-oci-workspace", "release-workspace-godaemon")
	planLacks(t, ids, "release-oci-workspace-editor")
	planContains(t, ids, "push-oci-workspace-editor")
	// Still before the deployables: the workspaces service and qits-projects pin this image, and a
	// pin with nothing behind it fails at the first workspace launch rather than at deploy.
	planSubsequence(t, ids, "release-workspace-godaemon", "deploy-workspaces-goservice")
}

// The register token is minted at the first point the idp answers, and on every path. The row it
// writes is in postgres, so it outlives the redeploys that follow — there is nothing to be gained by
// waiting for them, and a warm rerun deserves the same first account as a bootstrap from nothing.
func TestBootstrapPlanTheRegisterTokenIsMintedAsSoonAsTheIdpAnswers(t *testing.T) {
	planSubsequence(t, planIDs(t, nil), "seed-health", "register-token", "git-repos")
	planContains(t, planIDs(t, planWarm), "register-token")
}

// THE PUBLISHING IDENTITY GOES BACK IMMEDIATELY AFTER THE LAST PUBLISH. Only CI may publish to
// qits-artifacts (user ruling 2026-09-13); the bootstrap holds the one exception and holds it for
// minutes. The daemon binary is the last thing this program publishes, so the hand-back sits
// directly behind it — everything below is a push, a deployment or a read. On both paths, because
// --skip-build still publishes the daemon.
func TestBootstrapPlanThePublishingCredentialIsHandedBackTheMomentTheLastPublishIsDone(t *testing.T) {
	ids := planIDs(t, nil)
	planSubsequence(t, ids, "daemon-publish", "publish-credential-release", "git-repos")
	planSubsequence(t, planIDs(t, planWarm), "daemon-publish", "publish-credential-release")
	// Directly behind it: a phase in between would be one more phase that can fail and leave a
	// publishing credential standing.
	planBefore(t, ids, "publish-credential-release", "daemon-publish")
}

// WHAT THE DOMAIN BRINGS, AND WHERE IT HAS TO SIT (qits-3273). The DNS-01 secret goes before the
// stack file that mounts it: the seed qits-certificates alone calls Hetzner directly; the deployed
// one goes through qits-egress, whose token is a deployer setting. The seed TLS volume is given to
// the services' user before the stack starts. There is no placeholder certificate and no ACME
// phase: qits-certificates serves its temporary certificate at once and orders the real one over
// DNS-01, so no listener, and no port 80, has to reach this host for it.
func TestBootstrapPlanTheDomainAddsTheSecretAndQitsCertificatesOwnsIssuance(t *testing.T) {
	ids := planIDs(t, nil)
	planSubsequence(t, ids, "idp-clients", "acme-dns-secret", "compose-file",
		"seed-tls", "registry-tls-handoff", "seed-stack", "seed-health")
	planBefore(t, ids, "compose-file", "acme-dns-secret")
	planLacks(t, ids, "dns-zone", "edge-acme", "edge-cert", "edge-dns-secret", "edge-tls-handoff")
}

// THERE IS NO PLAN WITHOUT A DOMAIN. The command refuses such a run before it builds one; a caller
// that got ahead of the refusal is told the refusal's own words rather than handed a plan with the
// domain's phases quietly missing.
func TestBootstrapPlanThereIsNoPlanWithoutADomain(t *testing.T) {
	_, err := BootstrapPlan(planBoot(t, map[string]string{}, estate.Fixture(planEstateDir)))
	if err == nil || !strings.Contains(err.Error(), "QITS_DOMAIN") {
		t.Fatalf("got %v", err)
	}
	// The nameserver is retired outright: no seed image and no deployment.
	planLacks(t, planIDs(t, nil), "seed-image-platform-dns", "deploy-platform-dns")
}

func TestBootstrapPlanSkipBuildDropsTheSeedBuildsAndSaysSo(t *testing.T) {
	cold := planIDs(t, nil)
	warm := planIDs(t, planWarm)

	planContains(t, warm, "seed-skipped")
	planLacks(t, warm, "seed-image-edge", "seed-image-oci-postgresql", "seed-image-events",
		"seed-image-containers", "seed-toolchain", "maven-seed")
	if len(warm) >= len(cold) {
		t.Errorf("warm %d phases, cold %d", len(warm), len(cold))
	}
	// The pipeline half is untouched: a warm rerun still pushes and still waits.
	planContains(t, warm, "deploy-deployments-goservice", "plan-train", "push-oci", "summary")
	// postgres is NOT a build, so a warm rerun still runs it: it resolves the passwords both
	// generated files carry, and the server has to answer before the deployer starts.
	planContains(t, warm, "seed-postgres")
	// And the identity order is in BOTH arms: a warm rerun's seed containers need the same five
	// clients, and a rerun is exactly where the recorded-row and the 409/rotate arms earn their
	// keep.
	planSubsequence(t, warm, "seed-postgres", "idp-bootstrap-client", "seed-idp",
		"idp-clients", "compose-file", "seed-stack")
	// The wrapper phase is in every plan. An existing checkout is skipped when it RUNS, which is
	// what keeps the skip visible on the header line instead of silent in the plan.
	planContains(t, warm, "wrapper")
}

// THE RECLAIM IS THE RUN'S LAST ACT, AND IT IS IN EVERY PLAN. The builder is bootstrap-time only —
// after this run every build runs on a target's own builder — so what it leaves is a container and
// a multi-gigabyte state volume that nothing will ask for again.
//
// It is last for two reasons: nothing above it may build after it, and the summary phase only
// BUILDS the closing account (BootstrapCommand prints it once the engine has finished), so a phase
// below it still reads before the text a person is left with.
func TestBootstrapPlanTheBuilderIsTornDownLastAndInEveryPlan(t *testing.T) {
	cold := planIDs(t, nil)
	if cold[len(cold)-1] != "teardown-bootstrap-builder" {
		t.Errorf("the last phase is %s", cold[len(cold)-1])
	}
	// A warm rerun built nothing, and it still carries the phase: a machine that reran the boot
	// is exactly the one holding last run's builder.
	planContains(t, planIDs(t, planWarm), "teardown-bootstrap-builder")
	// KEPT IN THE PLAN when the flag says keep, and skipped where every other conditional absence
	// in this program is: at RUN time, so the reason lands on the header line rather than the
	// phase vanishing without a word. Same rule as the wrapper phase above.
	keep := planIDs(t, map[string]string{"QITS_KEEP_BUILDER": "1"})
	planContains(t, keep, "teardown-bootstrap-builder")
	if len(keep) != len(cold) {
		t.Errorf("keep %d phases, cold %d", len(keep), len(cold))
	}
}

// THE WORKSPACES SERVICE IS BUILT IN PHASE 1 LIKE EVERY SEED SERVICE (qits-889), and it is the Go
// service since qits-3354: after qits-system, before the identity order. The Java
// qits-workspaces-service is built by nothing. A warm rerun does not build it. qits-configuration,
// built beside it until its retirement (qits-1396), is built by nothing.
func TestBootstrapPlanWorkspacesIsASeedImageAndConfigurationIsNone(t *testing.T) {
	ids := planIDs(t, nil)
	planSubsequence(t, ids, "seed-npm-packages", "seed-image-projects-goservice", "seed-image-system",
		"seed-image-workspaces-goservice", "idp-bootstrap-client")
	planLacks(t, ids, "seed-image-configuration", "seed-image-workspaces", "seed-image-workspaces-service")
	planLacks(t, planIDs(t, planWarm), "seed-image-workspaces-goservice")
}

// THE IMAGES THE PLATFORM STARTS WORKSPACES AND AGENTS FROM ARE BUILT IN PHASE 1, EACH PRODUCER
// BEFORE ITS CONSUMER (qits-889): the qits binary after the toolchain it compiles on, the browser
// base before the workspace bases, those before the workspace and agent images — and all of it
// before the idp, so nothing is published before there is a credential to publish with.
// images-publish pushes them after the idp.
func TestBootstrapPlanTheWorkspaceImagesAreBuiltProducersFirstBeforeTheIdp(t *testing.T) {
	ids := planIDs(t, nil)
	planSubsequence(t, ids, "seed-toolchain", "seed-qits-cli", "seed-node-browser-base", "seed-workspace-base",
		"seed-workspace", "idp-bootstrap-client", "seed-idp", "store-seed",
		"images-publish", "daemon-publish", "publish-credential-release")
	planLacks(t, ids, "seed-project-agent")
	planLacks(t, planIDs(t, planWarm), "seed-qits-cli", "seed-node-browser-base", "seed-workspace-base", "seed-workspace")
}

// QITS-CERTIFICATES IS THE WRITER FROM THE SEED STACK ON (qits-3273): no phase hands the role over,
// and no phase starts or waits for a seed edge. Its seed deploy comes right after the idp's, before
// every other service's, so the deployed writer takes over the CA volume the seed one made. In both
// arms.
func TestBootstrapPlanQitsCertificatesIsTheWriterFromTheSeedStackOn(t *testing.T) {
	for _, arm := range planArms {
		t.Run(arm.name, func(t *testing.T) {
			ids := planIDs(t, arm.env)
			planLacks(t, ids, "certificates-writer", "seed-deploy-edge", "seed-image-edge", "edge-cert")
			planSubsequence(t, ids, "deployment-settings", "seed-deploy-idp",
				"seed-deploy-certificates-goservice", "seed-deploy-projects-goservice")
		})
	}
}

func TestBootstrapPlanEveryRepositoryIsBuiltInPhaseOneOrDeferredOrNotBuilt(t *testing.T) {
	fixture, err := estate.DeriveEstate(estate.Fixture(planEstateDir))
	if err != nil {
		t.Fatal(err)
	}
	built := seedPhaseOneBuilds(fixture)
	reasons := func(list []model.Reason) map[string]string {
		m := map[string]string{}
		for _, r := range list {
			m[r.Name] = r.Reason
		}
		return m
	}
	deferred, notBuilt := reasons(model.DeferredToPhase4), reasons(model.NotBuilt)
	has := func(m map[string]string, name string) bool { _, ok := m[name]; return ok }

	for _, name := range fixture.SourceRepos() {
		bare, spa := strings.CutPrefix(name, "spa-")
		covered := has(built, name) || has(deferred, name) || has(notBuilt, name) ||
			(spa && (has(deferred, bare) || has(notBuilt, bare)))
		if !covered {
			t.Errorf("%s is neither built in phase 1, deferred to phase 4, nor not built", name)
		}
	}
	// The brief's, each with its one-line reason.
	for _, name := range []string{"stt-goservice", "observability-goservice", "orchestrator-goservice"} {
		if !has(deferred, name) {
			t.Errorf("%s is not deferred", name)
		}
	}
	// The train needs these two, so the seed builds them (qits-4061).
	for _, name := range []string{"maintenance-goservice", "release"} {
		if !has(built, name) {
			t.Errorf("%s is not built in phase 1", name)
		}
	}
	for name, reason := range deferred {
		if strings.TrimSpace(reason) == "" {
			t.Errorf("%s is deferred with no reason", name)
		}
	}
	// What the train never releases, each with its one-line reason (qits-4841).
	// The retired edge left the estate (qits-3261), so the boot clones it no more.
	var notBuiltNames []string
	for name := range notBuilt {
		notBuiltNames = append(notBuiltNames, name)
	}
	slices.Sort(notBuiltNames)
	// The boot-order library is retired with the Java bootstrap (qits-4295), so it is not cloned.
	if want := []string{"landing-app", "oci-workspace-editor"}; !slices.Equal(notBuiltNames, want) {
		t.Errorf("not built %v, want %v", notBuiltNames, want)
	}
	// Each heading of the summary is true: the train deploys the first list, and none of the other.
	deploys := fixture.Deploys()
	for name := range deferred {
		if !slices.Contains(deploys, name) {
			t.Errorf("the train does not deploy the deferred %s", name)
		}
	}
	for name, reason := range notBuilt {
		if slices.Contains(deploys, name) {
			t.Errorf("the train deploys the not-built %s", name)
		}
		if slices.Contains(fixture.Order.Replays, name) {
			t.Errorf("the not-built %s is replayed", name)
		}
		if !slices.Contains(fixture.SourceRepos(), name) {
			t.Errorf("%s is not a repository the boot clones", name)
		}
		if strings.TrimSpace(reason) == "" {
			t.Errorf("%s is not built with no reason", name)
		}
	}
}
