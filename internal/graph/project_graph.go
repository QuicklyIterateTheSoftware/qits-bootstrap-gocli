package graph

import (
	"container/heap"
	"fmt"
	"sort"
	"strings"
)

// ProjectSource is the facts a ProjectGraph is built from, sourced by the caller.
//
// The library never sources a fact: qits-bootstrap-cli answers this from local checkouts,
// qits-maintenance-service from its inventory and artifact ledger. Every method is asked only
// about names Repositories returned.
type ProjectSource interface {
	// Repositories is the project's repositories, in the order every tie in the graph is broken
	// by.
	Repositories() []string

	// Consumes is every pin the repository holds.
	Consumes(repository string) []Pin

	// Produces is every coordinate the repository publishes, in a stable order. Its own GITLINK
	// coordinate (Coordinate{Gitlink, repository}) is implied and need not be listed.
	Produces(repository string) []Coordinate

	// Deployment is what the repository deploys as; false when it deploys nothing.
	Deployment(repository string) (Deployment, bool)
}

// Unresolved is a resource entry no node provides.
type Unresolved struct {
	Repository string
	Resource   string
	Reason     string
}

// Ambiguity says more than one node claims Subject — a coordinate's Coordinate.Key(), or
// application:<name> — and Repositories[0] was taken.
type Ambiguity struct {
	Subject      string
	Repositories []string
}

// ProjectGraph is which repository of a project goes before which, and why.
//
// Nodes are ProjectSource.Repositories, in that order; that order breaks every tie below. Edges
// run upstream to downstream and only between nodes:
//
//   - ARTIFACT — the downstream pins a coordinate the upstream produces. Every node implicitly
//     produces Coordinate{Gitlink, <its own name>}, so a submodule pin is an edge from the
//     submodule's repository with no artifact involved — and only for GITLINK, so a package
//     merely named like a repository invents nothing. An explicitly produced coordinate wins over
//     the implied one, as qits-maintenance's BumpOrder.producerOf asks the ledger before the
//     name. A pin nobody in the project produces is third-party and makes no edge.
//   - RUNTIME — the downstream's resources: entry <kind>[:...] names a kind whose provider
//     application (resourceProviders) some node deploys as. A kind with no provider, or a
//     provider no node deploys, is Unresolved, not an error.
//
// No edge is a self edge. When two nodes produce one coordinate, or deploy as one application,
// the first in Repositories order is the upstream and the tie is recorded in Ambiguous.
type ProjectGraph struct {
	nodes      []string
	position   map[string]int
	edges      []Edge
	unresolved []Unresolved
	ambiguous  []Ambiguity
}

// Of is the graph of source's facts.
//
// resourceProviders maps a resource kind (postgresql, idp) to the application that provides it
// (qits-oci-postgresql, qits-idp). It is an error when Repositories names one repository twice.
func Of(source ProjectSource, resourceProviders map[string]string) (*ProjectGraph, error) {
	nodes := append([]string(nil), source.Repositories()...)
	seen := map[string]bool{}
	for _, node := range nodes {
		if seen[node] {
			return nil, fmt.Errorf("repositories() names a repository twice: %s", javaList(nodes))
		}
		seen[node] = true
	}
	var ambiguous []Ambiguity

	// Who produces what: explicit claims first, in node order, then each node's implied gitlink.
	var claimOrder []Coordinate
	claims := map[Coordinate][]string{}
	for _, node := range nodes {
		for _, coordinate := range source.Produces(node) {
			claimants, known := claims[coordinate]
			if !known {
				claimOrder = append(claimOrder, coordinate)
			}
			if !contains(claimants, node) {
				claims[coordinate] = append(claimants, node)
			}
		}
	}
	producer := map[Coordinate]string{}
	for _, coordinate := range claimOrder {
		claimants := claims[coordinate]
		producer[coordinate] = claimants[0]
		if len(claimants) > 1 {
			ambiguous = append(ambiguous, Ambiguity{coordinate.Key(), append([]string(nil), claimants...)})
		}
	}
	for _, node := range nodes {
		implied := Coordinate{Gitlink, node}
		if _, known := producer[implied]; !known {
			producer[implied] = node
		}
	}

	// Who deploys as what.
	deployments := map[string]Deployment{}
	var applicationOrder []string
	deployers := map[string][]string{}
	for _, node := range nodes {
		deployment, ok := source.Deployment(node)
		if !ok {
			continue
		}
		deployments[node] = deployment
		if deployment.Application != "" {
			if _, known := deployers[deployment.Application]; !known {
				applicationOrder = append(applicationOrder, deployment.Application)
			}
			deployers[deployment.Application] = append(deployers[deployment.Application], node)
		}
	}
	for _, application := range applicationOrder {
		if claimants := deployers[application]; len(claimants) > 1 {
			ambiguous = append(ambiguous, Ambiguity{"application:" + application, append([]string(nil), claimants...)})
		}
	}

	var edges []Edge
	edgeSet := map[Edge]bool{}
	add := func(edge Edge) {
		if !edgeSet[edge] {
			edgeSet[edge] = true
			edges = append(edges, edge)
		}
	}
	var unresolved []Unresolved
	for _, downstream := range nodes {
		for _, pin := range source.Consumes(downstream) {
			if upstream, ok := producer[pin.Coordinate]; ok && upstream != downstream {
				add(ArtifactEdge(upstream, downstream, pin.Coordinate))
			}
		}
		deployment, ok := deployments[downstream]
		if !ok {
			continue
		}
		for _, resource := range deployment.Resources {
			kind := resource
			if colon := strings.IndexByte(resource, ':'); colon >= 0 {
				kind = resource[:colon]
			}
			application, ok := resourceProviders[kind]
			if !ok {
				unresolved = append(unresolved, Unresolved{downstream, resource,
					"no provider for resource kind '" + kind + "'"})
				continue
			}
			providers, ok := deployers[application]
			if !ok {
				unresolved = append(unresolved, Unresolved{downstream, resource,
					"no repository deploys '" + application + "', the provider of '" + kind + "'"})
				continue
			}
			if upstream := providers[0]; upstream != downstream {
				add(RuntimeEdge(upstream, downstream, resource))
			}
		}
	}
	position := make(map[string]int, len(nodes))
	for i, node := range nodes {
		position[node] = i
	}
	return &ProjectGraph{nodes: nodes, position: position, edges: edges, unresolved: unresolved,
		ambiguous: ambiguous}, nil
}

// Nodes is every repository, in ProjectSource.Repositories order.
func (g *ProjectGraph) Nodes() []string { return append([]string(nil), g.nodes...) }

// Edges is every edge, grouped by downstream in node order, then in discovery order.
func (g *ProjectGraph) Edges() []Edge { return append([]Edge(nil), g.edges...) }

// Unresolved is the resource entries no node provides, in node order.
func (g *ProjectGraph) Unresolved() []Unresolved { return append([]Unresolved(nil), g.unresolved...) }

// Ambiguous is the coordinates and applications claimed by more than one node.
func (g *ProjectGraph) Ambiguous() []Ambiguity { return append([]Ambiguity(nil), g.ambiguous...) }

// Upstreams is the direct upstreams of repository over kinds, in node order. It is an error when
// repository is no node of this graph.
func (g *ProjectGraph) Upstreams(repository string, kinds ...EdgeKind) ([]string, error) {
	if err := g.require(repository); err != nil {
		return nil, err
	}
	return g.neighbours(repository, kinds, true), nil
}

// Downstreams is the direct downstreams of repository over kinds, in node order. It is an error
// when repository is no node of this graph.
func (g *ProjectGraph) Downstreams(repository string, kinds ...EdgeKind) ([]string, error) {
	if err := g.require(repository); err != nil {
		return nil, err
	}
	return g.neighbours(repository, kinds, false), nil
}

func (g *ProjectGraph) neighbours(repository string, kinds []EdgeKind, up bool) []string {
	found := map[string]bool{}
	for _, edge := range g.edges {
		if !hasKind(kinds, edge.Kind) {
			continue
		}
		if up && edge.Downstream == repository {
			found[edge.Upstream] = true
		} else if !up && edge.Upstream == repository {
			found[edge.Downstream] = true
		}
	}
	return g.sorted(found)
}

// Components is the strongly connected components over kinds, upstream components first; among
// components with no order between them, the one whose first node comes first in Nodes goes
// first. Each component is in node order. A component of size one is an ordinary node; a larger
// one is a cycle.
func (g *ProjectGraph) Components(kinds ...EdgeKind) [][]string {
	out := g.adjacency(kinds)
	found := tarjan(g.nodes, out)

	// Order the condensation: Kahn's algorithm, ready components by their first node's position.
	componentOf := map[string]int{}
	var components [][]string
	for _, members := range found {
		sorted := append([]string(nil), members...)
		sort.SliceStable(sorted, func(i, j int) bool { return g.position[sorted[i]] < g.position[sorted[j]] })
		id := len(components)
		for _, member := range sorted {
			componentOf[member] = id
		}
		components = append(components, sorted)
	}
	indegree := make([]int, len(components))
	next := make([][]int, len(components))
	nextSet := make([]map[int]bool, len(components))
	for i := range nextSet {
		nextSet[i] = map[int]bool{}
	}
	for _, from := range g.nodes {
		a := componentOf[from]
		for _, to := range out[from] {
			b := componentOf[to]
			if a != b && !nextSet[a][b] {
				nextSet[a][b] = true
				next[a] = append(next[a], b)
				indegree[b]++
			}
		}
	}
	ready := &intHeap{less: func(x, y int) bool {
		return g.position[components[x][0]] < g.position[components[y][0]]
	}}
	for i := range components {
		if indegree[i] == 0 {
			heap.Push(ready, i)
		}
	}
	var ordered [][]string
	for ready.Len() > 0 {
		at := heap.Pop(ready).(int)
		ordered = append(ordered, components[at])
		for _, b := range next[at] {
			indegree[b]--
			if indegree[b] == 0 {
				heap.Push(ready, b)
			}
		}
	}
	return ordered
}

// Position is the place of repository in Nodes; false for no node.
func (g *ProjectGraph) Position(repository string) (int, bool) {
	at, ok := g.position[repository]
	return at, ok
}

// adjacency is node to its downstreams over kinds, in node order, every node present.
func (g *ProjectGraph) adjacency(kinds []EdgeKind) map[string][]string {
	out := make(map[string][]string, len(g.nodes))
	for _, node := range g.nodes {
		out[node] = g.neighbours(node, kinds, false)
	}
	return out
}

func (g *ProjectGraph) sorted(set map[string]bool) []string {
	list := make([]string, 0, len(set))
	for name := range set {
		list = append(list, name)
	}
	sort.Slice(list, func(i, j int) bool { return g.position[list[i]] < g.position[list[j]] })
	return list
}

func (g *ProjectGraph) require(repository string) error {
	if _, ok := g.position[repository]; !ok {
		return fmt.Errorf("%s is not a node of this graph", repository)
	}
	return nil
}

// tarjan is Tarjan's algorithm with an explicit stack, so depth is bounded by memory, not the
// call stack. Roots are taken in node order.
func tarjan(nodes []string, out map[string][]string) [][]string {
	index := map[string]int{}
	low := map[string]int{}
	var stack []string
	onStack := map[string]bool{}
	var components [][]string
	counter := 0
	type frame struct {
		node   string
		cursor int
	}
	for _, root := range nodes {
		if _, visited := index[root]; visited {
			continue
		}
		// Each frame: the node and how far through its successors it has got.
		index[root], low[root] = counter, counter
		counter++
		stack = append(stack, root)
		onStack[root] = true
		frames := []*frame{{node: root}}
		for len(frames) > 0 {
			top := frames[len(frames)-1]
			successors := out[top.node]
			if top.cursor < len(successors) {
				next := successors[top.cursor]
				top.cursor++
				if _, visited := index[next]; !visited {
					index[next], low[next] = counter, counter
					counter++
					stack = append(stack, next)
					onStack[next] = true
					frames = append(frames, &frame{node: next})
				} else if onStack[next] {
					low[top.node] = min(low[top.node], index[next])
				}
				continue
			}
			frames = frames[:len(frames)-1]
			if len(frames) > 0 {
				parent := frames[len(frames)-1].node
				low[parent] = min(low[parent], low[top.node])
			}
			if low[top.node] == index[top.node] {
				var component []string
				for {
					member := stack[len(stack)-1]
					stack = stack[:len(stack)-1]
					onStack[member] = false
					component = append(component, member)
					if member == top.node {
						break
					}
				}
				components = append(components, component)
			}
		}
	}
	return components
}

type intHeap struct {
	items []int
	less  func(x, y int) bool
}

func (h *intHeap) Len() int           { return len(h.items) }
func (h *intHeap) Less(i, j int) bool { return h.less(h.items[i], h.items[j]) }
func (h *intHeap) Swap(i, j int)      { h.items[i], h.items[j] = h.items[j], h.items[i] }
func (h *intHeap) Push(x any)         { h.items = append(h.items, x.(int)) }
func (h *intHeap) Pop() any {
	last := h.items[len(h.items)-1]
	h.items = h.items[:len(h.items)-1]
	return last
}

func hasKind(kinds []EdgeKind, kind EdgeKind) bool {
	for _, k := range kinds {
		if k == kind {
			return true
		}
	}
	return false
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// javaList is a list as Java's List.toString prints it: [a, b, c].
func javaList(items []string) string {
	return "[" + strings.Join(items, ", ") + "]"
}
