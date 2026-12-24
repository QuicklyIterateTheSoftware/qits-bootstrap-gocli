package graph

import "fmt"

// Verdict is a Visitor's answer about one repository in a Walk.
type Verdict int

const (
	// Done is finished: its downstreams may be offered.
	Done Verdict = iota + 1
	// Held is not finished and not to be offered again; its downstreams wait. The walk goes on.
	Held
	// Failed stops the walk here.
	Failed
	// Recompute stops the walk here: the graph has to be recomputed before anything else is
	// offered.
	Recompute
)

// String is the Java constant's name.
func (v Verdict) String() string {
	switch v {
	case Done:
		return "DONE"
	case Held:
		return "HELD"
	case Failed:
		return "FAILED"
	case Recompute:
		return "RECOMPUTE"
	}
	return fmt.Sprintf("Verdict(%d)", int(v))
}

// Visitor is what a Walk offers each repository to: act on it and answer.
type Visitor func(repository string) Verdict

// Visit is one offer and its answer.
type Visit struct {
	Repository string
	Verdict    Verdict
}

// WalkResult is what one Walk did.
type WalkResult struct {
	// Visited is every offer, in order, with its answer.
	Visited []Visit
	// Cycles is the non-trivial strongly connected components over the walked kinds, in
	// ProjectGraph.Components order — never offered.
	Cycles [][]string
	// Unreached is every repository never offered — a cycle member, downstream of one,
	// downstream of a HELD, or left when the walk stopped — in ProjectGraph.Nodes order.
	Unreached []string
	// Stop is the FAILED or RECOMPUTE answer that ended the walk, nil when it ran out of offers.
	Stop *Visit
}

// Walk offers a graph's repositories to a Visitor, upstream first, one at a time.
//
//   - A repository is offerable when every upstream over the walked kinds has answered DONE. Of
//     the offerable ones the lowest under tieBreak goes next, and the set is re-evaluated after
//     every answer — a DONE may make a lower-sorting repository offerable ahead of one that was
//     already waiting.
//   - HELD leaves the repository unfinished: it is not offered again and its downstreams are
//     never offered in this walk, while everything else goes on.
//   - FAILED and RECOMPUTE stop the walk at once.
//   - A member of a cycle over the walked kinds is never offered, nor is anything downstream of
//     one. The cycles are reported, so a caller that wants to break one decides how itself.
//
// kinds says which edges order the walk; others are ignored. tieBreak is the order among
// offerable repositories (negative when a goes first); ties it leaves are broken by
// ProjectGraph.Nodes order. It is an error when the visitor answers no Verdict.
func Walk(graph *ProjectGraph, kinds []EdgeKind, tieBreak func(a, b string) int, visitor Visitor) (WalkResult, error) {
	order := func(a, b string) int {
		if c := tieBreak(a, b); c != 0 {
			return c
		}
		return graph.position[a] - graph.position[b]
	}

	var cycles [][]string
	blocked := map[string]bool{}
	var frontier []string
	for _, component := range graph.Components(kinds...) {
		if len(component) > 1 {
			cycles = append(cycles, component)
			for _, member := range component {
				if !blocked[member] {
					blocked[member] = true
					frontier = append(frontier, member)
				}
			}
		}
	}
	// Everything downstream of a cycle waits on it, so it is never offered either.
	out := graph.adjacency(kinds)
	for len(frontier) > 0 {
		at := frontier[len(frontier)-1]
		frontier = frontier[:len(frontier)-1]
		for _, downstream := range out[at] {
			if !blocked[downstream] {
				blocked[downstream] = true
				frontier = append(frontier, downstream)
			}
		}
	}

	upstreams := map[string][]string{}
	for _, node := range graph.nodes {
		upstreams[node] = graph.neighbours(node, kinds, true)
	}

	done := map[string]bool{}
	answered := map[string]bool{}
	result := WalkResult{Cycles: cycles}
	for result.Stop == nil {
		next := ""
		found := false
		for _, node := range graph.nodes {
			if answered[node] || blocked[node] {
				continue
			}
			if allDone(done, upstreams[node]) && (!found || order(node, next) < 0) {
				next, found = node, true
			}
		}
		if !found {
			break
		}
		verdict := visitor(next)
		switch verdict {
		case Done, Held, Failed, Recompute:
		default:
			return WalkResult{}, fmt.Errorf("the visitor answered no verdict for %s", next)
		}
		answered[next] = true
		visit := Visit{next, verdict}
		result.Visited = append(result.Visited, visit)
		switch verdict {
		case Done:
			done[next] = true
		case Failed, Recompute:
			stop := visit
			result.Stop = &stop
		}
	}

	for _, node := range graph.nodes {
		if !answered[node] {
			result.Unreached = append(result.Unreached, node)
		}
	}
	return result, nil
}

func allDone(done map[string]bool, upstreams []string) bool {
	for _, upstream := range upstreams {
		if !done[upstream] {
			return false
		}
	}
	return true
}
