package graph

import (
	"reflect"
	"strings"
	"testing"
)

func alphabet(a, b string) int { return strings.Compare(a, b) }

func walkOrder(result WalkResult) []string {
	var order []string
	for _, visit := range result.Visited {
		order = append(order, visit.Repository)
	}
	return order
}

func runWalk(t *testing.T, graph *ProjectGraph, tieBreak func(a, b string) int, answers map[string]Verdict) WalkResult {
	t.Helper()
	result, err := Walk(graph, AllKinds, tieBreak, func(repository string) Verdict {
		if verdict, ok := answers[repository]; ok {
			return verdict
		}
		return Done
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestWalkUpstreamsGoFirst(t *testing.T) {
	source := newSource().repo("app").repo("svc").repo("lib").edge("lib", "svc").edge("svc", "app")

	result := runWalk(t, source.graph(t), alphabet, nil)

	if got := walkOrder(result); !reflect.DeepEqual(got, []string{"lib", "svc", "app"}) {
		t.Errorf("order %v", got)
	}
	if len(result.Unreached) != 0 || result.Stop != nil || len(result.Cycles) != 0 {
		t.Errorf("got %+v", result)
	}
}

func TestWalkOrders(t *testing.T) {
	reversed := func(a, b string) int { return strings.Compare(b, a) }
	cases := []struct {
		name     string
		source   *testSource
		tieBreak func(a, b string) int
		want     []string
	}{
		{"the tie break orders ready repositories", newSource().repo("b").repo("c").repo("a"), alphabet,
			[]string{"a", "b", "c"}},
		{"the tie break reversed", newSource().repo("b").repo("c").repo("a"), reversed, []string{"c", "b", "a"}},
		// a releases b, which sorts before the already-waiting c.
		{"readiness is re-evaluated after every answer", newSource().repo("a").repo("b").repo("c").edge("a", "b"),
			alphabet, []string{"a", "b", "c"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := walkOrder(runWalk(t, c.source.graph(t), c.tieBreak, nil)); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestWalkHeldBlocksOnlyItsOwnDownstreams(t *testing.T) {
	source := newSource().repo("a").repo("a-consumer").repo("b").repo("b-consumer").
		edge("a", "a-consumer").edge("b", "b-consumer")

	result := runWalk(t, source.graph(t), alphabet, map[string]Verdict{"a": Held})

	want := []Visit{{"a", Held}, {"b", Done}, {"b-consumer", Done}}
	if !reflect.DeepEqual(result.Visited, want) {
		t.Errorf("visited %v", result.Visited)
	}
	if !reflect.DeepEqual(result.Unreached, []string{"a-consumer"}) || result.Stop != nil {
		t.Errorf("got %+v", result)
	}
}

func TestWalkFailedAndRecomputeStopAndNameTheRepository(t *testing.T) {
	source := newSource().repo("a").repo("b").repo("c")
	for _, stop := range []Verdict{Failed, Recompute} {
		t.Run(stop.String(), func(t *testing.T) {
			result := runWalk(t, source.graph(t), alphabet, map[string]Verdict{"b": stop})

			if result.Stop == nil || *result.Stop != (Visit{"b", stop}) {
				t.Errorf("stop %v", result.Stop)
			}
			if got := walkOrder(result); !reflect.DeepEqual(got, []string{"a", "b"}) {
				t.Errorf("order %v", got)
			}
			if !reflect.DeepEqual(result.Unreached, []string{"c"}) {
				t.Errorf("unreached %v", result.Unreached)
			}
		})
	}
}

func TestWalkCyclesAreReportedAndNeverOfferedNorAnythingBelowThem(t *testing.T) {
	source := newSource().repo("p").repo("q").repo("x").repo("y").repo("z").repo("tail").repo("free").
		edge("p", "q").edge("q", "p").edge("x", "y").edge("y", "z").edge("z", "x").edge("z", "tail")

	result := runWalk(t, source.graph(t), alphabet, nil)

	if got := walkOrder(result); !reflect.DeepEqual(got, []string{"free"}) {
		t.Errorf("order %v", got)
	}
	if want := [][]string{{"p", "q"}, {"x", "y", "z"}}; !reflect.DeepEqual(result.Cycles, want) {
		t.Errorf("cycles %v", result.Cycles)
	}
	if want := []string{"p", "q", "x", "y", "z", "tail"}; !reflect.DeepEqual(result.Unreached, want) {
		t.Errorf("unreached %v", result.Unreached)
	}
}

// A RUNTIME edge orders nothing when only ARTIFACT is walked.
func TestWalkOnlyTheWalkedKindsOrder(t *testing.T) {
	source := newSource().deploys("app", "qits-app", "postgresql:db").deploys("db", "qits-oci-postgresql")
	graph, err := Of(source, map[string]string{"postgresql": "qits-oci-postgresql"})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		kinds []EdgeKind
		want  []string
	}{
		{[]EdgeKind{Artifact}, []string{"app", "db"}},
		{AllKinds, []string{"db", "app"}},
	}
	for _, c := range cases {
		var seen []string
		if _, err := Walk(graph, c.kinds, alphabet, func(repository string) Verdict {
			seen = append(seen, repository)
			return Done
		}); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(seen, c.want) {
			t.Errorf("%v: got %v, want %v", c.kinds, seen, c.want)
		}
	}
}

// Java refused a null verdict with a NullPointerException; Go refuses the zero Verdict with an
// error naming the repository.
func TestWalkNoVerdictIsRefusedClearly(t *testing.T) {
	graph := newSource().repo("a").graph(t)

	_, err := Walk(graph, AllKinds, alphabet, func(string) Verdict { return 0 })

	if err == nil || !strings.Contains(err.Error(), "a") {
		t.Fatalf("got %v", err)
	}
}
