package graph

import (
	"fmt"
	"strings"
)

// The ManifestReader reads every pin one repository's manifests declare, from its files at one
// revision.
//
// The discovery qits-maintenance-service's ManifestScanner ran over the git host, with the git
// host taken out: the caller hands in a RepositoryFiles and keeps everything that is about where
// the files came from and what a failure to read one means for a stored row.
//
// Discovery is the repository ROOT plus the reactor, plus one named directory. The manifests in
// the root are taken, and a root pom's declared modules are followed for their poms —
// transitively, because a module may name modules of its own. The one addition is docker/, which
// is where several repositories keep the build file the root does not hold. Nothing else is
// walked: a recursive search would read every vendored file in a repository for a handful of
// pins. The one exception is go.mod, found at any depth from the listing alone; see goPins.
//
// service/src/main/webui is NOT read, and the shape of the discovery is what keeps it out. It is
// a gitlink to the SPA's own repository, which is read in its own right; reading it here would
// double every pin it holds and attribute the copy to the wrong repository. The module walk
// refuses such a path outright, so a pom that ever named one still cannot pull it in.
//
// The gitlink ITSELF is a pin, and that is a different fact from what it contains. .gitmodules
// plus the gitlink's sha say which repository is embedded and at which commit — one line this
// repository owns and can move. Its contents belong to the submodule.
//
// A file RepositoryFiles.Paths lists and RepositoryFiles.Read does not answer is a
// contradiction, not an absence, and is an error: a partial set of pins is exactly what must
// never stand for a revision (qits-1172). A module pom or a gitlink path that no listing named is
// genuinely absent and is skipped.

const (
	// PackageLockFile is the lock beside a root package.json. Without it a manifest has ranges and no
	// versions.
	PackageLockFile = "package-lock.json"

	// PnpmLockFile is pnpm's own lock, read when a repository carries no package-lock.json at
	// all. A couple of platform repositories lock with pnpm instead of npm and so have no
	// package-lock.json to resolve through; without this, npmPins silently pinned zero npm
	// dependencies for them, and qits-maintenance never bumped one.
	PnpmLockFile = "pnpm-lock.yaml"

	// GitlinkLocation is what a gitlink pin's location says: the path the 160000 entry sits at.
	GitlinkLocation = "gitlink:"

	// maxPoms caps the reactor walk. A pom that names itself, or a cycle through two modules,
	// would otherwise be an unbounded read.
	maxPoms = 128

	// maxGitlinks caps the submodule walk. A wrapper repository declares dozens and nothing
	// declares this many; the bound is what keeps one malformed file from being an unbounded
	// read.
	maxGitlinks = 128

	// embeddedClient is the path fragment a gitlink to an embedded SPA sits at on this platform.
	embeddedClient = "src/main/webui"

	// dockerDirectory is the one directory below the root that a Dockerfile is looked for in.
	dockerDirectory = "docker"

	// maxGoMods caps the go.mod search, for the same reason as maxPoms.
	maxGoMods = 128

	// parentLocation is what ParsePom writes as the location of a <parent> pin.
	parentLocation = "parent:"
)

// goSkippedDirectories are directories whose go.mod files are not this repository's modules:
// copies and test inputs.
var goSkippedDirectories = map[string]bool{"vendor": true, "testdata": true}

// ReadManifests is every pin of every ecosystem not in ignored, in discovery order: maven, npm,
// docker, gitlink, go — one per (manifest, name, line).
//
// An ignored ecosystem is not filtered afterwards: its files are never read, so a repository
// that takes an ecosystem off its own reading costs no read for it either.
func ReadManifests(files RepositoryFiles, ignored ...Ecosystem) ([]ParsedPin, error) {
	skip := map[Ecosystem]bool{}
	for _, ecosystem := range ignored {
		skip[ecosystem] = true
	}
	paths, err := files.Paths()
	if err != nil {
		return nil, err
	}
	root := map[string]bool{}
	for _, path := range paths {
		if !strings.Contains(path, "/") {
			root[path] = true
		}
	}
	var pins []ParsedPin
	readers := []struct {
		ecosystem Ecosystem
		read      func() ([]ParsedPin, error)
	}{
		{Maven, func() ([]ParsedPin, error) { return mavenPins(files, root) }},
		{NPM, func() ([]ParsedPin, error) { return npmPins(files, root) }},
		{Docker, func() ([]ParsedPin, error) { return dockerPins(files, paths) }},
		{Gitlink, func() ([]ParsedPin, error) { return gitlinkPins(files, root) }},
		{Go, func() ([]ParsedPin, error) { return goPins(files, paths) }},
	}
	for _, reader := range readers {
		if skip[reader.ecosystem] {
			continue
		}
		found, err := reader.read()
		if err != nil {
			return nil, err
		}
		pins = append(pins, found...)
	}
	// ONE ROW PER LINE. Every module of a reactor names the same root property, and each one
	// produced a pin against the root pom above. They are one line and one change.
	return dedupeLines(pins), nil
}

// mavenPins is the root pom and every pom the reactor reaches from it.
//
// The ROOT pom's properties are carried into every module, because a module's version expression
// is nearly always defined up there. The whole reactor is read BEFORE any of it is parsed: "is
// this dependency one of our own modules" cannot be answered from a single pom.
func mavenPins(files RepositoryFiles, root map[string]bool) ([]ParsedPin, error) {
	if !root["pom.xml"] {
		return nil, nil
	}
	rootPom, err := listed(files, "pom.xml")
	if err != nil {
		return nil, err
	}

	// --- pass one: read the reactor ---------------------------------------------------------
	pomOrder := []string{"pom.xml"}
	poms := map[string]string{"pom.xml": rootPom}
	var pending []string
	for _, module := range PomModules(rootPom) {
		pending = append(pending, modulePom("", module))
	}
	for len(pending) > 0 && len(poms) < maxPoms {
		path := pending[0]
		pending = pending[1:]
		if _, seen := poms[path]; seen {
			continue
		}
		if strings.Contains(path, embeddedClient) {
			continue
		}
		pom, ok, err := files.Read(path)
		if err != nil {
			return nil, err
		}
		if !ok {
			// A module the pom NAMES and the revision does not carry: nothing at it to pin.
			// Maven would refuse to build such a reactor; that is the repository's to fix.
			continue
		}
		poms[path] = pom
		pomOrder = append(pomOrder, path)
		directory := path[:len(path)-len("pom.xml")]
		for _, module := range PomModules(pom) {
			pending = append(pending, modulePom(directory, module))
		}
	}

	// Every coordinate this repository builds. A dependency on one of these is the repository
	// depending on itself, and a PARENT that is one of these is not a dependency at all.
	reactor := map[string]bool{}
	for _, path := range pomOrder {
		if coordinate, ok := PomCoordinate(poms[path]); ok {
			reactor[coordinate] = true
		}
	}

	// --- pass two: parse, and judge each pin against the reactor ----------------------------
	rootProperties := PomProperties(rootPom)
	var pins []ParsedPin
	for _, path := range pomOrder {
		inherited := rootProperties
		if path == "pom.xml" {
			inherited = map[string]string{}
		}
		for _, pin := range ParsePom(path, poms[path], inherited, "pom.xml") {
			ownArtifact := reactor[pin.Name]
			if ownArtifact && strings.HasPrefix(pin.Location, parentLocation) {
				// A module inheriting this repository's own root pom is the reactor's shape. A
				// parent from OUTSIDE the reactor is not in this set and stays a pin.
				continue
			}
			pins = append(pins, pin.WithReactorOwn(pin.ReactorOwn || ownArtifact))
		}
	}
	return pins, nil
}

// modulePom: a module entry may name a directory or a pom outright, which is maven's own rule.
func modulePom(directory, module string) string {
	value := javaTrim(module)
	for strings.HasPrefix(value, "./") {
		value = value[2:]
	}
	path := value
	if !strings.HasSuffix(value, ".xml") {
		path = strings.TrimSuffix(value, "/") + "/pom.xml"
	}
	if directory == "" {
		return path
	}
	return directory + path
}

// npmPins is the root package.json, resolved through the lock beside it.
//
// package-lock.json wins when both exist. PackageLockFile is checked first, and PnpmLockFile is
// read only when the repository carries no package-lock.json at all — which is also when pnpm
// would actually be the one installing from it.
func npmPins(files RepositoryFiles, root map[string]bool) ([]ParsedPin, error) {
	if !root["package.json"] {
		return nil, nil
	}
	manifest, err := listed(files, "package.json")
	if err != nil {
		return nil, err
	}
	if root[PackageLockFile] {
		// The lock is where every npm VERSION comes from: a manifest read without it pins
		// nothing, so an unreadable lock is as unreadable as an unreadable manifest.
		lock, err := listed(files, PackageLockFile)
		if err != nil {
			return nil, err
		}
		return ParseNpm("package.json", manifest, lock, true, PackageLock), nil
	}
	if root[PnpmLockFile] {
		// Same treatment as package-lock.json above: the lock is where the npm VERSION comes
		// from, so an unreadable pnpm-lock.yaml is as unreadable as an unreadable manifest.
		lock, err := listed(files, PnpmLockFile)
		if err != nil {
			return nil, err
		}
		return ParseNpm("package.json", manifest, lock, true, PnpmLock), nil
	}
	return ParseNpm("package.json", manifest, "", false, PackageLock), nil
}

// dockerPins is every Dockerfile in the repository root, then every one directly in docker/, each
// in the order RepositoryFiles.Paths lists them.
func dockerPins(files RepositoryFiles, paths []string) ([]ParsedPin, error) {
	var rootFiles, dockerFiles []string
	prefix := dockerDirectory + "/"
	for _, path := range paths {
		if !strings.Contains(path, "/") {
			if IsDockerfile(path) {
				rootFiles = append(rootFiles, path)
			}
		} else if strings.HasPrefix(path, prefix) {
			name := path[len(prefix):]
			if !strings.Contains(name, "/") && IsDockerfile(name) {
				dockerFiles = append(dockerFiles, path)
			}
		}
	}
	var pins []ParsedPin
	for _, path := range append(rootFiles, dockerFiles...) {
		content, err := listed(files, path)
		if err != nil {
			return nil, err
		}
		pins = append(pins, ParseDockerfile(path, content)...)
	}
	return pins, nil
}

// gitlinkPins is every submodule .gitmodules declares, pinned at the sha its gitlink records.
//
// The file names the submodule; the TREE holds the version. A declaration with no gitlink sha at
// its path — a section a removal left behind, a path that is a plain file, or a gitlink the
// caller cannot report a sha for — produces no pin rather than a guessed one. A .gitmodules that
// will not parse is git's file, not a configuration error: what parsed is used.
func gitlinkPins(files RepositoryFiles, root map[string]bool) ([]ParsedPin, error) {
	if !root[GitmodulesPath] {
		return nil, nil
	}
	content, err := listed(files, GitmodulesPath)
	if err != nil {
		return nil, err
	}
	modules := ParseGitmodules(content)
	if len(modules) == 0 {
		return nil, nil
	}
	gitlinks, err := files.Gitlinks()
	if err != nil {
		return nil, err
	}
	var pins []ParsedPin
	for _, module := range modules {
		if len(pins) >= maxGitlinks {
			break
		}
		pinned := gitlinks[module.Path]
		if isBlank(pinned) {
			continue
		}
		pins = append(pins, ParsedPin{Ecosystem: Gitlink, ManifestPath: module.Path, Name: module.Name,
			Version: javaTrim(pinned), Location: GitlinkLocation + module.Path})
	}
	return pins, nil
}

// goPins is every go.mod at any depth, outside vendor/ and testdata/.
//
// Go is the one ecosystem read at any depth, because a Go module lives wherever its go.mod is —
// access-client/, docker/edge-init/ — and no root file names it the way a root pom names its
// modules. The search costs no reads: it filters the listing, and only the go.mod files it finds
// are read.
//
// Like the maven reactor, every go.mod is read BEFORE any is parsed: a require of a module
// another go.mod in this repository declares is the repository depending on itself, and is marked
// ReactorOwn exactly like a replace => ./path.
func goPins(files RepositoryFiles, paths []string) ([]ParsedPin, error) {
	var order []string
	goMods := map[string]string{}
	for _, path := range paths {
		if len(goMods) >= maxGoMods {
			break
		}
		if !IsGoMod(path) {
			continue
		}
		content, err := listed(files, path)
		if err != nil {
			return nil, err
		}
		if _, seen := goMods[path]; !seen {
			order = append(order, path)
		}
		goMods[path] = content
	}
	modules := map[string]bool{}
	for _, path := range order {
		if module, ok := GoModModule(goMods[path]); ok {
			modules[module] = true
		}
	}
	var pins []ParsedPin
	for _, path := range order {
		for _, pin := range ParseGoMod(path, goMods[path]) {
			pins = append(pins, pin.WithReactorOwn(pin.ReactorOwn || modules[pin.Name]))
		}
	}
	return pins, nil
}

// IsGoMod is a go.mod at any depth, none of whose directories is vendor/ or testdata/.
func IsGoMod(path string) bool {
	segments := strings.Split(path, "/")
	if segments[len(segments)-1] != GoModFile {
		return false
	}
	for _, segment := range segments[:len(segments)-1] {
		if goSkippedDirectories[segment] {
			return false
		}
	}
	return true
}

// dedupeLines is one pin per (manifest, name, location) — see the call site for why there are
// duplicates.
func dedupeLines(pins []ParsedPin) []ParsedPin {
	seen := map[string]bool{}
	var out []ParsedPin
	for _, pin := range pins {
		key := pin.ManifestPath + " " + pin.Name + " " + pin.Location
		if !seen[key] {
			seen[key] = true
			out = append(out, pin)
		}
	}
	return out
}

// IsDockerfile is both spellings of a qualified build file, because this platform writes both:
// node.Dockerfile beside Dockerfile.projects.
func IsDockerfile(name string) bool {
	return name == "Dockerfile" || strings.HasSuffix(name, ".Dockerfile") || strings.HasPrefix(name, "Dockerfile.")
}

// listed is a file the listing named, read — and no answer is a contradiction, not an absence.
func listed(files RepositoryFiles, path string) (string, error) {
	content, ok, err := files.Read(path)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("%s is listed and could not be read; the pins it holds are unknown", path)
	}
	return content, nil
}
