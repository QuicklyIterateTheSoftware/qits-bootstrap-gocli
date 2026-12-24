package graph

import (
	"reflect"
	"sort"
	"strings"
	"testing"
)

// qits-maintenance's BumpOrder.nextUpTo READY picks, reproduced through Walk the way its next
// caller will: the candidates are the nodes in listing order, the producers ledger answers
// ProjectSource.Produces, a change is a Pin; the visitor answers HELD for a held candidate,
// records a free one as a pick and answers HELD for it too (a pick's consumers wait on its
// release), and RECOMPUTE once the room is used up. Scenarios from BumpOrderTest.
//
// The cycle BREAK (nextUpTo's one extra pick, qits-1696) is not the walk's: a knot is reported in
// WalkResult.Cycles and its members are never offered, so choosing which one to break stays with
// the caller.

const (
	bumpLib     = "qits-eventstream-javalib"
	bumpService = "qits-ci-service"
	bumpWrapper = "qits-qits"
)

// bumpProducers is ArtifactGraph.producerKey to the publishing repository, as BumpOrderTest has
// it.
var bumpProducers = map[string]string{
	"maven eu.wohlben.qits:qits-eventstream": bumpLib,
	"docker qits/qits-ci":                    bumpService,
}

type bumpChange struct{ ecosystem, name string }

type bumpCandidate struct {
	repository string
	held       bool
	changes    []bumpChange
}

func bumpFree(repository string, changes ...bumpChange) bumpCandidate {
	return bumpCandidate{repository, false, changes}
}

func heldCandidate(repository string, changes ...bumpChange) bumpCandidate {
	return bumpCandidate{repository, true, changes}
}

func bumpOn(ecosystem, name string) bumpChange { return bumpChange{ecosystem, name} }

// bumpSource is the candidates as a project: only they are nodes, so a producer that is not owed
// is no edge.
type bumpSource struct {
	candidates []bumpCandidate
	producers  map[string]string
}

func (s bumpSource) Repositories() []string {
	var names []string
	for _, c := range s.candidates {
		names = append(names, c.repository)
	}
	return names
}

func (s bumpSource) Consumes(repository string) []Pin {
	var pins []Pin
	for _, c := range s.candidates {
		if c.repository != repository {
			continue
		}
		for _, change := range c.changes {
			if ecosystem, ok := EcosystemOf(change.ecosystem); ok {
				pins = append(pins, Pin{Coordinate{ecosystem, change.name}, "2", "pom.xml", "property"})
			}
		}
	}
	return pins
}

func (s bumpSource) Produces(repository string) []Coordinate {
	keys := make([]string, 0, len(s.producers))
	for key := range s.producers {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var produced []Coordinate
	for _, key := range keys {
		space := strings.IndexByte(key, ' ')
		if ecosystem, ok := EcosystemOf(key[:space]); ok && s.producers[key] == repository {
			produced = append(produced, Coordinate{ecosystem, key[space+1:]})
		}
	}
	return produced
}

func (s bumpSource) Deployment(string) (Deployment, bool) { return Deployment{}, false }

func bumpPicks(t *testing.T, candidates []bumpCandidate, n int) ([]string, WalkResult) {
	t.Helper()
	listing := map[string]int{}
	held := map[string]bool{}
	for i, c := range candidates {
		listing[c.repository] = i
		held[c.repository] = c.held
	}
	graph, err := Of(bumpSource{candidates, bumpProducers}, map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	var picks []string
	result, err := Walk(graph, []EdgeKind{Artifact},
		func(a, b string) int { return listing[a] - listing[b] },
		func(repository string) Verdict {
			if held[repository] {
				return Held
			}
			picks = append(picks, repository)
			if len(picks) == n {
				return Recompute
			}
			return Held
		})
	if err != nil {
		t.Fatal(err)
	}
	return picks, result
}

func TestBumpOrderPicks(t *testing.T) {
	five := func() []bumpCandidate {
		var list []bumpCandidate
		for _, name := range []string{"qits-c", "qits-a", "qits-b", "qits-d", "qits-e"} {
			list = append(list, bumpFree(name, bumpOn("maven", "io.quarkus.platform:quarkus-bom")))
		}
		return list
	}()
	cases := []struct {
		name       string
		candidates []bumpCandidate
		n          int
		want       []string
	}{
		// theDeepestUpstreamGoesFirstWhateverTheListingOrderIs / theConsumerOfAReadyRepositoryIsNotABreak
		{"the deepest upstream goes first (room 1)", []bumpCandidate{
			bumpFree(bumpService, bumpOn("maven", "eu.wohlben.qits:qits-eventstream")),
			bumpFree(bumpLib, bumpOn("maven", "io.quarkus.platform:quarkus-bom"))}, 1, []string{bumpLib}},
		{"the deepest upstream goes first and its consumer waits (room 8)", []bumpCandidate{
			bumpFree(bumpService, bumpOn("maven", "eu.wohlben.qits:qits-eventstream")),
			bumpFree(bumpLib, bumpOn("maven", "io.quarkus.platform:quarkus-bom"))}, 8, []string{bumpLib}},
		// anUpstreamThatIsNotOwedABumpBlocksNothing
		{"an upstream that is not owed blocks nothing", []bumpCandidate{
			bumpFree(bumpService, bumpOn("maven", "eu.wohlben.qits:qits-eventstream"))}, 1, []string{bumpService}},
		// aSubmoduleEdgeIsMatchedByName… and aPackageNamedLikeARepositoryIsNotASubmodule
		{"a submodule is matched by name", []bumpCandidate{
			bumpFree(bumpWrapper, bumpOn("gitlink", bumpService)),
			bumpFree(bumpService, bumpOn("maven", "io.quarkus.platform:quarkus-bom"))}, 8, []string{bumpService}},
		{"and only as a gitlink", []bumpCandidate{
			bumpFree(bumpWrapper, bumpOn("npm", bumpService)),
			bumpFree(bumpService, bumpOn("maven", "io.quarkus.platform:quarkus-bom"))}, 8, []string{bumpWrapper, bumpService}},
		// aHeldCandidateIsNeverThePick… / aCandidateWhoseUpstreamIsHeldStillWaits / everythingHeld…
		{"held is never picked", []bumpCandidate{
			heldCandidate(bumpLib, bumpOn("maven", "io.quarkus.platform:quarkus-bom")),
			bumpFree(bumpWrapper, bumpOn("npm", "@angular/core"))}, 1, []string{bumpWrapper}},
		{"held still blocks", []bumpCandidate{
			bumpFree(bumpService, bumpOn("maven", "eu.wohlben.qits:qits-eventstream")),
			heldCandidate(bumpLib, bumpOn("maven", "io.quarkus.platform:quarkus-bom"))}, 1, nil},
		// freeSlotsDoNotLetAConsumerGoBesideItsOwedUpstream
		{"room does not let a consumer go beside its owed upstream", []bumpCandidate{
			bumpFree(bumpService, bumpOn("maven", "eu.wohlben.qits:qits-eventstream")),
			bumpFree(bumpLib, bumpOn("maven", "io.quarkus.platform:quarkus-bom")),
			heldCandidate(bumpWrapper, bumpOn("npm", "left-pad"))}, 5, []string{bumpLib}},
		// everyReadyCandidateGoesUpToTheFreeSlotsInListingOrder
		{"every ready candidate goes up to the room in listing order", five, 3, []string{"qits-c", "qits-a", "qits-b"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, _ := bumpPicks(t, c.candidates, c.n)
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}

	_, result := bumpPicks(t, five, 3)
	if result.Stop == nil || *result.Stop != (Visit{"qits-b", Recompute}) {
		t.Errorf("stop %v", result.Stop)
	}
	if picked, _ := bumpPicks(t, five, 7); len(picked) != 5 {
		t.Errorf("never more than are READY: %v", picked)
	}
}

// aCycleStillDispatchesSomething: nextUpTo breaks this knot; the walk picks nothing and reports
// the knot for the caller to break.
//
// aCycleThroughAHeldCandidateIsNotBroken — THE ONE PLACE A CALLER MUST ADD A RULE. BumpOrder's
// knot is judged among FREE candidates only, so a ring through a held one is no knot and is never
// broken. The walk's Cycles are over the whole graph and do report it: a caller that breaks cycles
// must first drop every cycle with a held member (and a member waiting on a held one).
func TestBumpOrderKnots(t *testing.T) {
	cases := []struct {
		name       string
		candidates []bumpCandidate
	}{
		{"a knot is reported for the caller to break", []bumpCandidate{
			bumpFree(bumpService, bumpOn("maven", "eu.wohlben.qits:qits-eventstream")),
			bumpFree(bumpLib, bumpOn("docker", "qits/qits-ci"))}},
		{"a ring through a held candidate is still a cycle to the walk", []bumpCandidate{
			bumpFree(bumpService, bumpOn("maven", "eu.wohlben.qits:qits-eventstream")),
			heldCandidate(bumpLib, bumpOn("docker", "qits/qits-ci"))}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			picked, result := bumpPicks(t, c.candidates, 8)
			if len(picked) != 0 {
				t.Errorf("picked %v", picked)
			}
			if want := [][]string{{bumpService, bumpLib}}; !reflect.DeepEqual(result.Cycles, want) {
				t.Errorf("cycles %v", result.Cycles)
			}
		})
	}
}
