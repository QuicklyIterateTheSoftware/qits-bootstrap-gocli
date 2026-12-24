package graph

import "fmt"

// Coordinate is something a repository can publish and another can pin: an ecosystem and a name
// in that ecosystem's own spelling (eu.wohlben.qits:qits-eventstream, qits/qits-ci, or for a
// GITLINK the submodule's repository name). It is comparable, so it keys a map.
type Coordinate struct {
	// Ecosystem is which world the name lives in.
	Ecosystem Ecosystem
	// Name is the name, verbatim.
	Name string
}

// Key is `<wire name> <name>` — byte-identical to qits-maintenance's
// ArtifactGraph.producerKey(ecosystem, name), so either side's keys index the other's maps.
func (c Coordinate) Key() string {
	return c.Ecosystem.WireName() + " " + c.Name
}

// String is the Java record's toString, Coordinate[ecosystem=MAVEN, name=...].
func (c Coordinate) String() string {
	return fmt.Sprintf("Coordinate[ecosystem=%s, name=%s]", c.Ecosystem, c.Name)
}

// Pin is one coordinate a repository consumes, and where.
type Pin struct {
	// Coordinate is what is pinned.
	Coordinate Coordinate
	// Version is the version (or, for a gitlink, the sha) pinned now; may be empty.
	Version string
	// ManifestPath is the file it is set in, repository-relative; may be empty.
	ManifestPath string
	// Location is where in that file, as the parsers spell it; may be empty.
	Location string
}

// EdgeKind is why one repository sits upstream of another.
type EdgeKind int

const (
	// Artifact: the downstream pins a coordinate the upstream publishes: build order.
	Artifact EdgeKind = iota + 1

	// Runtime: the downstream's deployment declares a resource the upstream's application
	// provides.
	Runtime
)

// String is the Java constant's name.
func (k EdgeKind) String() string {
	switch k {
	case Artifact:
		return "ARTIFACT"
	case Runtime:
		return "RUNTIME"
	}
	return "UNKNOWN"
}

// AllKinds is both edge kinds, the set the boot orders by.
var AllKinds = []EdgeKind{Artifact, Runtime}

// Edge is one reason Upstream goes before Downstream.
//
// Exactly one of Via and Resource is set, by kind: an ARTIFACT edge names the coordinate the
// downstream pins, a RUNTIME edge the resources: entry it declares. Two pins of the same
// coordinate are one edge; two coordinates between the same pair are two. Edge is comparable,
// which is what makes those two rules a set.
type Edge struct {
	// Upstream is the repository that publishes or provides.
	Upstream string
	// Downstream is the repository that pins or declares.
	Downstream string
	// Kind is why.
	Kind EdgeKind
	// Via is the coordinate, for ARTIFACT; the zero Coordinate for RUNTIME.
	Via Coordinate
	// Resource is the resource entry verbatim, e.g. postgresql:db, for RUNTIME; empty for
	// ARTIFACT.
	Resource string
}

// ArtifactEdge is an ARTIFACT edge.
func ArtifactEdge(upstream, downstream string, via Coordinate) Edge {
	return Edge{Upstream: upstream, Downstream: downstream, Kind: Artifact, Via: via}
}

// RuntimeEdge is a RUNTIME edge.
func RuntimeEdge(upstream, downstream, resource string) Edge {
	return Edge{Upstream: upstream, Downstream: downstream, Kind: Runtime, Resource: resource}
}
