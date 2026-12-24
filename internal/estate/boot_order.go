package estate

import (
	"container/heap"
	"errors"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"regexp"
	"sort"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/graph"
)

// BootOrder is what the boot pushes, what it replays and the order it deploys in, DERIVED from
// what the repositories declare (qits-3). It replaced three hand-kept lists in PlatformModel; the
// plan-train phase makes one phase per entry, and order prints it.
//
// The pushes are every repository the boot hosts that is no application of the deployer: each
// needs a repository on the platform git host and a main push, so that qits-projects can
// inventory it and the release flow can release it — and nothing more. What that has meant,
// repository by repository, is the history the list kept:
//
//   - qits-ci-daemon shipped no image and no health endpoint, so it was no deployable — but its
//     binary was an ordinary release-train artifact. It left the wrapper with qits-ci
//     (qits-3382).
//   - The image publishers (2026-08-10, qits-4214): qits-workspace-oci and
//     qits-workspace-godaemon publish versioned docker images the platform pins —
//     qits/workspace-base and qits/workspace — and neither is an application of the deployer: an
//     image nothing runs as a container has no deployments.yml and no health endpoint.
//     qits-workspace-editor-oci (2026-09-06) publishes qits/workspace-editor, kept built while its
//     integration is rethought (qits-1150); it runs as nobody's container either, and nothing pins
//     it, so it is pushed and not replayed.
//   - The frontends (qits-githost's and qits-mirror's 2026-08-11, the orchestrator's 2026-08-21,
//     maintenance's 2026-08-22, system's 2026-08-23, and every other): a checkout, a git-host
//     repository and a main history, so qits-projects inventories them and qits-workspaces can
//     release them. None is a deployable: each bundle ships inside its service's own image as a
//     webui submodule. Pushes and deploys are disjoint by construction, so a service and its
//     client are never created or pushed twice.
//   - qits-database-oci (oci-postgresql) is a seed image this run builds and the train never
//     deploys — SeedHeldResources — so it is pushed for its checkout, its git-host repository and
//     its seed-image build, and it carries deployments.yml for the seed stack alone.
//   - qits-containers-javalib (2026-10-04, qits-796) publishes qits-containers-driver, the docker
//     driver this CLI embeds; it has no dependency of its own on this platform.
//   - qits-system-runner-godaemon (qits-4812): the target-localhost phase starts this host's
//     target from qits/qits-system-runner-go at the version qits-system pins, and only that
//     repository's own release run puts a later image in the store. It is not replayed:
//     qits-system pins the runner in a file the derivation does not read, and the seed pushes the
//     pinned image itself.
//   - qits-bootstrap-javalib (qits-3) publishes qits-bootstrap-graph, the manifest readers and
//     project graph qits-maintenance-service pins and this CLI links.
//   - Gone, and why: qits-ci-runner-daemon (2026-09-30, qits-588, to 2026-10-23, qits-1547) built
//     the runner that executed every run of a bootstrap until CI runs became leases on a
//     qits-system target; qits-workspaces-runner-daemon (2026-10-05, qits-626) was a release
//     publisher whose image the retired workspaces-runner-localhost phase started and whose
//     qits-workspaces-runner-protocol jar a qits-workspaces release from before the target
//     cutover resolved; both went with their submodules, and the derivation follows the wrapper.
//     qits-system-runner-daemon (2026-10-23, qits-1535) was the Java runner and
//     qits-runner-javalib (qits-1547) the library it compiled against, both until qits-4858: they
//     are in model.RetiredRepos while a wrapper still declares them.
//
// The replays are the pushes another repository pins at a release version, replayed on a fresh
// platform because a pin is only as good as the registry behind it (decided in qits-3: being
// seed-built is no exemption — qits-integrations-quarkus is a seed library and a replay both).
// Their order is dependency order, and each pair the list used to hold by position is now a
// manifest edge:
//
//   - qits-workspace-oci before qits-workspace-godaemon: the daemon's docker/Dockerfile carries
//     ARG WORKSPACE_BASE=…/qits/workspace-base:<pin> and its build PULLS that image through the
//     registry, which the base's own replay fills. The other order builds against a tag the
//     registry has never seen.
//   - qits-workspace-godaemon before qits-workspace-editor-oci, one link further down the same
//     chain: the editor's Dockerfile is FROM ${WORKSPACE_IMAGE} with a committed default of
//     …/qits/workspace:<pin>. It holds among the pushes; the editor is no replay while nothing
//     pins it.
//   - qits-bootstrap-javalib, qits-containers-javalib and the other replays nothing among the
//     replays depends on go where the name tie-break puts them; every replay precedes every
//     deploy, which is the one order their consumers need — qits-maintenance-service's build in
//     the train resolves qits-bootstrap-graph, qits-deployments-service resolves
//     qits-containers-driver, both from the registry the replays fill.
//
// Phase 1 builds the workspace-side images too since qits-889, at the versions the platform
// PINS, and images-publish pushes them — so a replay of a pinned version finds its images held.
// The replays stay: the newest release is not always a pinned one, and its jars and binaries are
// the replay's to publish.
//
// The deploys are the repositories with a deployments.yml, less the provider of a resource the
// seed holds, in the order CutoverRules explains.
type BootOrder struct {
	// Pushes is every repository the boot hosts and pushes but does not deploy, in walk order.
	Pushes []string
	// Replays is the pushes whose released coordinates another repository pins at a release
	// version, in walk order — a subset of Pushes.
	Replays []string
	// Deploys is the deployables, in deploy order.
	Deploys []string
	// Unnamed is the repositories NameOf has no model name for; they appear in the three lists
	// under their repository name.
	Unnamed []string
}

// ReleaseVersion is a version this platform releases: 2026.1105.103222. Not 1.0.0-SNAPSHOT, not
// latest, not a gitlink's sha.
var ReleaseVersion = regexp.MustCompile(`^\d{4}\.\d{3,4}\.\d+$`)

// SeedHeldResources is the resource kinds the SEED holds and the train never re-deploys. Their
// provider carries a deployments.yml and is still no deploy. qits-oci-postgresql-private is the
// platform's one database server, every service's store and qits_githost's included, and it
// stays the seed-stack postgres that ComposeTemplate renders pg_isready-gated. Re-deploying it
// would make qits-deployments read its spec from qits-githost, whose storage IS this database:
// during postgres's own cutover that read misses, the deployer falls back to its HTTP-probe
// default, and swarm kills a bare postgres that cannot answer it — a crash-loop out of a circular
// dependency. The bootstrapper stands the database up directly, so the train leaves it alone.
//
// There is no public server beside it any more (qits-4323): qits-database-oci declares this one
// application, and holding the repository back holds it.
var SeedHeldResources = []string{"postgresql"}

// replayed is the ecosystems a release replay restores: everything but a gitlink.
var replayed = map[graph.Ecosystem]bool{graph.Maven: true, graph.NPM: true, graph.Docker: true, graph.Go: true}

// DeriveBootOrder is DeriveBootOrderWith over Rules.
func DeriveBootOrder(g *graph.ProjectGraph, source graph.ProjectSource) (BootOrder, error) {
	return DeriveBootOrderWith(g, source, Rules)
}

// DeriveBootOrderWith derives the order; it is an error when the graph has a dependency cycle,
// or the deploy constraints do.
func DeriveBootOrderWith(g *graph.ProjectGraph, source graph.ProjectSource, rules []Rule) (BootOrder, error) {
	walk, err := graph.Walk(g, graph.AllKinds, strings.Compare,
		func(string) graph.Verdict { return graph.Done })
	if err != nil {
		return BootOrder{}, err
	}
	if len(walk.Cycles) > 0 {
		var cycles []string
		for _, cycle := range walk.Cycles {
			members := append([]string(nil), cycle...)
			sort.Strings(members)
			cycles = append(cycles, strings.Join(members, ", "))
		}
		return BootOrder{}, errors.New("dependency cycle: " + strings.Join(cycles, "; "))
	}

	seedHeldProviders := map[string]bool{}
	for _, kind := range SeedHeldResources {
		application := ResourceProviders[kind]
		for _, node := range g.Nodes() {
			if deployment, ok := source.Deployment(node); ok && deployment.Application == application {
				seedHeldProviders[node] = true
			}
		}
	}

	var deploySet, pushes, replays []string
	for _, visit := range walk.Visited {
		node := visit.Repository
		_, deploys := source.Deployment(node)
		if deploys && !seedHeldProviders[node] {
			deploySet = append(deploySet, node)
			continue
		}
		pushes = append(pushes, node)
		if !deploys && pinnedAtARelease(node, g, source) {
			replays = append(replays, node)
		}
	}

	var unnamed []string
	for _, node := range g.Nodes() {
		if _, ok := model.NameOf(node); !ok {
			unnamed = append(unnamed, node)
		}
	}
	deployOrder, err := deployOrder(g, deploySet, rules)
	if err != nil {
		return BootOrder{}, err
	}
	return BootOrder{Pushes: names(pushes), Replays: names(replays), Deploys: names(deployOrder),
		Unnamed: unnamed}, nil
}

// pinnedAtARelease is whether another node pins one of this node's maven, npm, docker or Go
// coordinates at a release. Go since qits-3155: the Go githost's release build resolves
// qits-integrations-golib and qits-eventstream-golib from the store, so a bootstrap replays them
// first.
func pinnedAtARelease(node string, g *graph.ProjectGraph, source graph.ProjectSource) bool {
	published := map[graph.Coordinate]bool{}
	for _, coordinate := range source.Produces(node) {
		if replayed[coordinate.Ecosystem] {
			published[coordinate] = true
		}
	}
	if len(published) == 0 {
		return false
	}
	for _, other := range g.Nodes() {
		if other == node {
			continue
		}
		for _, pin := range source.Consumes(other) {
			if published[pin.Coordinate] && pin.Version != "" && ReleaseVersion.MatchString(pin.Version) {
				return true
			}
		}
	}
	return false
}

// deployOrder is a stable topological sort of the deploys over the RUNTIME edges among them and
// the cutover rules, ties broken by repository name.
func deployOrder(g *graph.ProjectGraph, deploys []string, rules []Rule) ([]string, error) {
	isDeploy := map[string]bool{}
	after := map[string][]string{}
	afterSet := map[string]map[string]bool{}
	for _, deploy := range deploys {
		isDeploy[deploy] = true
		after[deploy] = nil
		afterSet[deploy] = map[string]bool{}
	}
	link := func(before, later string) {
		if !afterSet[before][later] {
			afterSet[before][later] = true
			after[before] = append(after[before], later)
		}
	}
	for _, edge := range g.Edges() {
		if edge.Kind == graph.Runtime && isDeploy[edge.Upstream] && isDeploy[edge.Downstream] {
			link(edge.Upstream, edge.Downstream)
		}
	}
	byName := map[string]string{}
	var deployNames []string
	for _, deploy := range deploys {
		byName[Name(deploy)] = deploy
		deployNames = append(deployNames, Name(deploy))
	}
	for _, rule := range ExpandRules(rules, deployNames) {
		before, okBefore := byName[rule.Before]
		later, okAfter := byName[rule.After]
		if okBefore && okAfter {
			link(before, later)
		}
	}

	waiting := map[string]int{}
	for _, deploy := range deploys {
		if _, ok := waiting[deploy]; !ok {
			waiting[deploy] = 0
		}
		for _, later := range after[deploy] {
			waiting[later]++
		}
	}
	ready := &stringHeap{}
	for _, deploy := range deploys {
		if waiting[deploy] == 0 {
			heap.Push(ready, deploy)
		}
	}
	var order []string
	for ready.Len() > 0 {
		next := heap.Pop(ready).(string)
		order = append(order, next)
		for _, later := range after[next] {
			waiting[later]--
			if waiting[later] == 0 {
				heap.Push(ready, later)
			}
		}
	}
	if len(order) < len(deploys) {
		return nil, errors.New("deploy order cycle: " + strings.Join(cycleMembers(after, deploys), ", "))
	}
	return order, nil
}

// cycleMembers is the deploys that can reach themselves over after: the members of every cycle,
// sorted.
func cycleMembers(after map[string][]string, deploys []string) []string {
	members := map[string]bool{}
	for _, start := range deploys {
		seen := map[string]bool{}
		stack := append([]string(nil), after[start]...)
		for len(stack) > 0 {
			node := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if node == start {
				members[start] = true
				break
			}
			if !seen[node] {
				seen[node] = true
				stack = append(stack, after[node]...)
			}
		}
	}
	sorted := make([]string, 0, len(members))
	for member := range members {
		sorted = append(sorted, member)
	}
	sort.Strings(sorted)
	return sorted
}

func names(repositories []string) []string {
	out := make([]string, 0, len(repositories))
	for _, repository := range repositories {
		out = append(out, Name(repository))
	}
	return out
}

// Name is the model name, or the repository name for one the model does not know.
func Name(repository string) string {
	if name, ok := model.NameOf(repository); ok {
		return name
	}
	return repository
}

type stringHeap []string

func (h stringHeap) Len() int           { return len(h) }
func (h stringHeap) Less(i, j int) bool { return h[i] < h[j] }
func (h stringHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *stringHeap) Push(x any)        { *h = append(*h, x.(string)) }
func (h *stringHeap) Pop() any {
	old := *h
	last := old[len(old)-1]
	*h = old[:len(old)-1]
	return last
}
