// Package graph is the Go port of qits-bootstrap-javalib (the jar eu.wohlben.qits:qits-bootstrap-graph):
// what a repository declares, read from its files — the pins its manifests hold, the artifacts its
// release publishes and what it deploys as — and the project graph and walk over those facts.
//
// The Java library had two packages, eu.wohlben.qits.bootstrap.graph and its manifest
// subpackage. They are one Go package here, because ProjectSource names a Deployment and the
// manifest readers name an Ecosystem, and two Go packages cannot import each other.
//
// The library never sources a fact. It does not clone, fetch, dial a git host or read the disk.
// Callers implement RepositoryFiles (one repository at one revision) and ProjectSource; what a
// failed read means is theirs as well.
//
// Discovery is ported, not redesigned. ManifestReader produces what qits-maintenance-service's
// ManifestScanner produced from the same files: the root, the reactor, docker/, .gitmodules +
// gitlinks, every go.mod at any depth, one pin per line.
//
// The graph decides order, never action. ProjectGraph is pure over ProjectSource; Walk offers
// and the visitor acts. A walk never offers a member of a cycle, so how to break one belongs to
// the caller.
//
// Coordinate.Key() must stay byte-identical to ArtifactGraph.producerKey (`<wire name> <name>`),
// because the maintenance side indexes its ledger by it.
//
// A listed file that will not read is an error, never fewer pins (qits-1172): a partial set of
// pins is what the artifact GC would read as "unreferenced".
package graph

import "strings"

// Ecosystem is one of the five worlds a manifest can pin in.
//
// It decides three things at once: which parser reads a manifest, which registry answers "what
// is the latest", and which of the bump pipeline's two steps can edit the line. A new ecosystem
// arrives as a parser, a resolver and a step together.
//
// The wire spelling is lower case — it is a label the UI groups by, not a constant a client
// branches on.
type Ecosystem int

const (
	// Maven is pom.xml, named groupId:artifactId.
	Maven Ecosystem = iota + 1

	// NPM is package.json plus its lock, named @scope/name or name.
	NPM

	// Docker is Dockerfile FROM lines, named by the image without its tag.
	Docker

	// Gitlink is a .gitmodules submodule, named by the repository its url points at.
	//
	// The one ecosystem with no registry. Nothing publishes a gitlink, so no lookup can ask
	// what its newest version is — the fact arrives as a SCMRelease off the bus instead, and
	// the daily scan neither refreshes it nor clears it. It is also the one whose PIN is not a
	// version: a gitlink records a commit sha, which nothing orders, so pending is a difference
	// rather than a comparison. See pending/PendingChanges and latest/GitlinkSha.
	Gitlink

	// Go is a go.mod require, named by its module path (golang.org/x/sys). Read at any depth,
	// since a Go module lives wherever its go.mod is; see GoModParser.
	Go
)

// Ecosystems is every value, in the Java enum's declaration order.
var Ecosystems = []Ecosystem{Maven, NPM, Docker, Gitlink, Go}

// DaemonWireName is "daemon" — a released artifact word that is deliberately NOT a constant
// above, and the one place that is written down.
//
// qits-ci publishes a SoftwareRelease of type daemon for every binary that lands in the
// platform's daemons store, and since the qits CLI's version became a pom pin — qits-ci pins
// eu.wohlben.qits:qits-platform-access-cli-binary, whose version IS the store coordinate of the
// binary the same release published — those releases have to leave an mt_artifact row, or the
// GC's keep-set has the hole control/CarriedDaemons exists to close.
//
// A row, and still not an ecosystem. The enum above prices a new value at "a parser, a
// resolver and a step together" and a daemon binary has none of the three: no manifest declares
// one as a dependency, no registry answers what its newest version is, and no bump step can edit
// a line that does not exist. So EcosystemOf keeps answering nothing for it, and everything that
// branches on an Ecosystem — the latest column and the pending rule — keeps passing it by. What
// a daemon row carries is a fact about a RELEASE, which is exactly the half of this schema that
// is keyed by the stored string rather than by this enum — and that includes the SBOM fetch,
// whose route is keyed by the released artifact's type: SbomClient addresses a daemon row's
// document by this word, and its components join the graph like any other's.
//
// Compared as the stored string wherever it is needed: the listener that writes the row,
// SbomClient.TYPES that addresses its document, ArtifactGraph.daemonsReleasedWith that reads it
// back, and the ecosystem the pin source serves the derived row under — a spelling
// qits-artifacts' MaintenanceHttpDependencyPins matches exactly.
const DaemonWireName = "daemon"

// String is the Java constant's name: MAVEN, NPM, DOCKER, GITLINK, GO.
func (e Ecosystem) String() string {
	switch e {
	case Maven:
		return "MAVEN"
	case NPM:
		return "NPM"
	case Docker:
		return "DOCKER"
	case Gitlink:
		return "GITLINK"
	case Go:
		return "GO"
	}
	return "UNKNOWN"
}

// WireName is the stored and served spelling.
func (e Ecosystem) WireName() string {
	return strings.ToLower(e.String())
}

// EcosystemOf is the ecosystem for a wire name, compared ignoring case, or false.
func EcosystemOf(wireName string) (Ecosystem, bool) {
	for _, value := range Ecosystems {
		if strings.EqualFold(value.WireName(), wireName) {
			return value, true
		}
	}
	return 0, false
}
