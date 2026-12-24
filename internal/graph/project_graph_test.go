package graph

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

var testProviders = map[string]string{"postgresql": "qits-oci-postgresql", "idp": "qits-idp"}

func mustNeighbours(t *testing.T, list []string, err error) []string {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func TestCoordinateKeyIsArtifactGraphsProducerKey(t *testing.T) {
	// ArtifactGraph.producerKey(ecosystem, name) is `ecosystem + " " + name` with the wire name.
	cases := []struct {
		coordinate Coordinate
		want       string
	}{
		{Coordinate{Maven, "eu.wohlben.qits:qits-eventstream"}, "maven eu.wohlben.qits:qits-eventstream"},
		{Coordinate{Gitlink, "qits-ci-service"}, "gitlink qits-ci-service"},
	}
	for _, c := range cases {
		if got := c.coordinate.Key(); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}

func TestGraphEveryEcosystemMakesAnArtifactEdgeFromItsProducer(t *testing.T) {
	source := newSource().
		produce("lib", Maven, "eu.wohlben.qits:lib").
		produce("ui", NPM, "@qits/ui").
		produce("base", Docker, "qits/base").
		repo("sub").
		consume("app", Maven, "eu.wohlben.qits:lib").
		consume("app", NPM, "@qits/ui").
		consume("app", Docker, "qits/base").
		consume("app", Gitlink, "sub")

	graph := source.graph(t)

	if got := graph.Nodes(); !reflect.DeepEqual(got, []string{"lib", "ui", "base", "sub", "app"}) {
		t.Errorf("nodes %v", got)
	}
	want := []Edge{
		ArtifactEdge("lib", "app", Coordinate{Maven, "eu.wohlben.qits:lib"}),
		ArtifactEdge("ui", "app", Coordinate{NPM, "@qits/ui"}),
		ArtifactEdge("base", "app", Coordinate{Docker, "qits/base"}),
		ArtifactEdge("sub", "app", Coordinate{Gitlink, "sub"}),
	}
	if got := graph.Edges(); !reflect.DeepEqual(got, want) {
		t.Errorf("edges %v", got)
	}
	up, err := graph.Upstreams("app", AllKinds...)
	if got := mustNeighbours(t, up, err); !reflect.DeepEqual(got, []string{"lib", "ui", "base", "sub"}) {
		t.Errorf("upstreams %v", got)
	}
	down, err := graph.Downstreams("sub", AllKinds...)
	if got := mustNeighbours(t, down, err); !reflect.DeepEqual(got, []string{"app"}) {
		t.Errorf("downstreams %v", got)
	}
}

// The implied gitlink coordinate is GITLINK only: a package named like a repository is nothing.
func TestGraphPackageNamedLikeARepositoryIsNoEdge(t *testing.T) {
	if edges := newSource().repo("sub").consume("app", NPM, "sub").graph(t).Edges(); len(edges) != 0 {
		t.Fatalf("edges %v", edges)
	}
}

func TestGraphRuntimeEdgesComeFromResourcesThroughTheProviderMap(t *testing.T) {
	source := newSource().
		deploys("qits-database-oci", "qits-oci-postgresql").
		deploys("qits-idp-service", "qits-idp", "postgresql:db:qits_platform_idp", "idp:client").
		deploys("qits-ci-service", "qits-ci", "postgresql:db", "idp:client", "smtp:mail")

	graph, err := Of(source, testProviders)
	if err != nil {
		t.Fatal(err)
	}

	// the idp's own idp:client is no self edge
	want := []Edge{
		RuntimeEdge("qits-database-oci", "qits-idp-service", "postgresql:db:qits_platform_idp"),
		RuntimeEdge("qits-database-oci", "qits-ci-service", "postgresql:db"),
		RuntimeEdge("qits-idp-service", "qits-ci-service", "idp:client"),
	}
	if got := graph.Edges(); !reflect.DeepEqual(got, want) {
		t.Errorf("edges %v", got)
	}
	// an unknown kind is listed, not an edge and not an error
	wantUnresolved := []Unresolved{{"qits-ci-service", "smtp:mail", "no provider for resource kind 'smtp'"}}
	if got := graph.Unresolved(); !reflect.DeepEqual(got, wantUnresolved) {
		t.Errorf("unresolved %v", got)
	}
	up, err := graph.Upstreams("qits-ci-service", Artifact)
	if got := mustNeighbours(t, up, err); len(got) != 0 {
		t.Errorf("artifact upstreams %v", got)
	}
}

func TestGraphProviderNoNodeDeploysIsUnresolved(t *testing.T) {
	graph, err := Of(newSource().deploys("qits-ci-service", "qits-ci", "postgresql:db"), testProviders)
	if err != nil {
		t.Fatal(err)
	}
	if len(graph.Edges()) != 0 {
		t.Errorf("edges %v", graph.Edges())
	}
	unresolved := graph.Unresolved()
	if len(unresolved) != 1 || !strings.Contains(unresolved[0].Reason, "qits-oci-postgresql") {
		t.Errorf("unresolved %v", unresolved)
	}
}

func TestGraphNoSelfEdgeAndNoThirdPartyEdge(t *testing.T) {
	cases := []struct {
		name   string
		source *testSource
	}{
		{"a repository consuming what it produces has no self edge", newSource().
			produce("lib", Maven, "eu.wohlben.qits:lib").
			consume("lib", Maven, "eu.wohlben.qits:lib").
			consume("lib", Gitlink, "lib")},
		// Produced outside the project, or by nobody: third-party, no edge.
		{"a coordinate no node produces is no edge", newSource().
			consume("app", Maven, "io.quarkus.platform:quarkus-bom").
			consume("app", Gitlink, "not-a-node")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			graph := c.source.graph(t)
			if len(graph.Edges()) != 0 || len(graph.Unresolved()) != 0 {
				t.Fatalf("edges %v unresolved %v", graph.Edges(), graph.Unresolved())
			}
		})
	}
}

func TestGraphTwoProducersOfOneCoordinateTakeTheFirstAndSaySo(t *testing.T) {
	graph := newSource().
		produce("a", Maven, "g:x").
		produce("b", Maven, "g:x").
		consume("c", Maven, "g:x").graph(t)

	if got, want := graph.Edges(), []Edge{ArtifactEdge("a", "c", Coordinate{Maven, "g:x"})}; !reflect.DeepEqual(got, want) {
		t.Errorf("edges %v", got)
	}
	if got, want := graph.Ambiguous(), []Ambiguity{{"maven g:x", []string{"a", "b"}}}; !reflect.DeepEqual(got, want) {
		t.Errorf("ambiguous %v", got)
	}
}

func TestGraphComponents(t *testing.T) {
	cases := []struct {
		name   string
		source *testSource
		want   [][]string
	}{
		{
			// a -> b -> c -> a, plus c -> d -> e: the cycle first, then the tail in order; node
			// order within.
			name: "a cycle and its tail in dependency order",
			source: newSource().repo("e").repo("d").repo("a").repo("b").repo("c").
				edge("a", "b").edge("b", "c").edge("c", "a").edge("c", "d").edge("d", "e"),
			want: [][]string{{"a", "b", "c"}, {"d"}, {"e"}},
		},
		{
			// y is ready first by position; z waits for x.
			name:   "unrelated components follow node order",
			source: newSource().repo("z").repo("y").repo("x").edge("x", "z"),
			want:   [][]string{{"y"}, {"x"}, {"z"}},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.source.graph(t).Components(AllKinds...); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
	// Java's components are unmodifiable sets; a Go caller gets slices, so the
	// UnsupportedOperationException case has no counterpart.
}

func TestGraphUnknownRepositoryIsRefused(t *testing.T) {
	if _, err := newSource().repo("a").graph(t).Upstreams("b", AllKinds...); err == nil {
		t.Fatal("no refusal")
	}
}

func TestGraphRepositoryNamedTwiceIsRefused(t *testing.T) {
	source := &duplicateSource{testSource: newSource().repo("a")}
	if _, err := Of(source, nil); err == nil || !strings.Contains(err.Error(), "names a repository twice: [a, a]") {
		t.Fatalf("got %v", err)
	}
}

type duplicateSource struct{ *testSource }

func (s *duplicateSource) Repositories() []string { return []string{"a", "a"} }

// The SCC search keeps its own stack: a long chain does not overflow the call stack.
func TestGraphLongChainIsOrderedWithoutRecursion(t *testing.T) {
	source := newSource()
	for i := 0; i < 20_000; i++ {
		source.repo(fmt.Sprintf("r%d", i))
	}
	for i := 0; i+1 < 20_000; i++ {
		source.consume(fmt.Sprintf("r%d", i+1), Gitlink, fmt.Sprintf("r%d", i))
	}

	components := source.graph(t).Components(AllKinds...)

	if len(components) != 20_000 || !reflect.DeepEqual(components[0], []string{"r0"}) ||
		!reflect.DeepEqual(components[19_999], []string{"r19999"}) {
		t.Fatalf("got %d components, first %v, last %v", len(components), components[0], components[len(components)-1])
	}
}
