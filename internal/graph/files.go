package graph

import (
	"regexp"
	"strings"
)

// RepositoryFiles is one repository's files at ONE revision, as the caller sourced them.
//
// The library never sources a fact. qits-maintenance-service answers this from the git host's
// tree and blob routes, qits-bootstrap-cli from a local clone; both choose the revision, and every
// method here answers at that same revision, so the pins read from it correspond to a commit that
// existed.
//
// Failure is the caller's to raise. A read that could not be made — a timeout, a refused blob —
// is not an absence: return an error from Read and it propagates out of ReadManifests untouched,
// so no partial set of pins is ever returned for a revision whose reading failed.
type RepositoryFiles interface {
	// Read is the content of the file at path, repository-relative, at the revision the caller
	// chose; false when the revision holds no file there.
	Read(path string) (string, bool, error)

	// Paths is every tracked file path, repository-relative. Gitlinks and directories are not
	// files.
	Paths() ([]string, error)

	// Gitlinks is every gitlink: submodule path, repository-relative, to the commit sha its tree
	// entry records (the mode 160000 entries). A path whose sha the caller cannot report is left
	// out.
	Gitlinks() (map[string]string, error)
}

// Deployment is what .config/qits/deployments.yml says a repository deploys as.
type Deployment struct {
	// Application is the application: value, empty when the file does not name one (the
	// deployer then derives it from the repository).
	Application string
	// Resources is the resources: entries, e.g. postgresql:db or idp:client, in file order;
	// empty when absent.
	Resources []string
}

// DeclaredArtifact is one entry of artifacts: in .config/qits/release.yml: what a release of the
// repository publishes.
type DeclaredArtifact struct {
	// Type is the artifact type, maven, docker, npm, docs, …
	Type string
	// Name is the coordinate in that type's own spelling, e.g. eu.wohlben.qits:qits-ci.
	Name string
	// Path is the module directory it is built from, repository-relative; empty for the root.
	Path string
}

// ParsedPin is one pin as a parser read it, before the inventory decides what can be done with
// it.
type ParsedPin struct {
	// Ecosystem is which parser produced it.
	Ecosystem Ecosystem
	// ManifestPath is the file it was read from, repository-relative.
	ManifestPath string
	// Name is the dependency in its own ecosystem's spelling.
	Name string
	// Version is what is pinned right now — for npm the LOCK's resolved version.
	Version string
	// Range is the npm range from package.json, empty for maven and docker.
	Range string
	// Location is where the version is SET, so the bump step edits the right line.
	Location string
	// ReactorOwn is whether this is the repository's OWN artifact — its version came from one of
	// maven's own coordinates (${project.version} and its spellings), or its groupId:artifactId
	// is a module of this same reactor. Either way no line anywhere holds the version and it
	// moves with this repository's release train.
	ReactorOwn bool
}

// pinOf is an npm or docker pin: no expressions, and no reactor of its own.
func pinOf(ecosystem Ecosystem, manifestPath, name, version, versionRange, location string) ParsedPin {
	return ParsedPin{Ecosystem: ecosystem, ManifestPath: manifestPath, Name: name, Version: version,
		Range: versionRange, Location: location}
}

// Unresolved is whether an expression survived parsing.
//
// The pin is still recorded — a person reading a repository should see what it actually wrote
// — but nothing is asked of a registry about it. The platform's first live scan died turning one
// of these into a URL.
func (p ParsedPin) Unresolved() bool {
	return strings.Contains(p.Name, "${") || strings.Contains(p.Version, "${")
}

// WithReactorOwn is the same pin, told that it is (or is not) one of this reactor's own modules.
func (p ParsedPin) WithReactorOwn(value bool) ParsedPin {
	p.ReactorOwn = value
	return p
}

var plausibleVersion = regexp.MustCompile(`^[0-9A-Za-z._+-]+$`)

// Plausible is false for a version this service will not compare or send.
//
// The same character set the bump step validates against before a version reaches a shell and a
// docker reference. Refused here as well, so an implausible pin never becomes a payload the step
// has to reject.
func (p ParsedPin) Plausible() bool {
	return !isBlank(p.Version) && plausibleVersion.MatchString(p.Version)
}
