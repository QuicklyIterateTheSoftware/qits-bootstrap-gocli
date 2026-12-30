package estate

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"sort"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/graph"
)

// CheckoutProjectSource is the platform as the wrapper's checkouts declare it — the
// graph.ProjectSource a ProjectGraph of this estate is built from (qits-3).
//
// The nodes are the wrapper's submodules, keyed by repository name (the url's last segment, see
// graph.ParseGitmodules) and sorted by it, less model.ReadOnlyRepos and model.SupersededRepos: those are read by the boot and
// never hosted, deployed or replayed, so they are no part of the order. The repositories of
// model.FurtherProjects are nodes too (withFurther).
//
// Every fact is read once, when the source is made. A declaration that will not parse is the
// repository's to fix and fails here, naming it — never a node with fewer pins than it holds.
//
//   - consumes: graph.ReadManifests' pins, kept only when they are INTERNAL — see Internal — plus
//     the names of a lockless package.json (Lockless).
//   - produces: artifacts: of .config/qits/release.yml, its maven, npm, docker and go entries.
//     daemon and docs are no ecosystem a manifest can pin.
//   - deployment: .config/qits/deployments.yml, when the repository carries one.
type CheckoutProjectSource struct {
	repositories       []string
	superseded         []string
	consumes           map[string][]graph.Pin
	produces           map[string][]graph.Coordinate
	deployments        map[string]graph.Deployment
	publishedIfChanged map[string][]graph.Coordinate
	archetypes         map[string]string
}

// ResourceProviders is resource kind to the application that provides it — what turns a
// resources: entry into a RUNTIME edge. The database is the seed's and never re-deployed (see
// SeedHeldResources); the edge to it still orders every consumer after it. The one postgres
// server is the private one (qits-4323).
var ResourceProviders = map[string]string{
	"postgresql": "qits-oci-postgresql-private",
	"idp":        "qits-idp-goservice",
}

// INTERNAL VS EXTERNAL IS A NAME RULE. These three restate qits-maintenance-service's
// maintenance/src/main/resources/META-INF/microprofile-config.properties:145-147
// (qits.maintenance.internal.maven-groups / npm-scopes / image-prefixes); change them together.
const (
	// internalMavenGroup: a maven group claims itself and everything under it, never a longer
	// sibling.
	internalMavenGroup = "eu.wohlben.qits"

	// internalNpmScope is the npm scope this platform publishes under.
	internalNpmScope = "@qits/"

	// internalImagePrefix is the image namespace this platform publishes under, registry host
	// already stripped.
	internalImagePrefix = "qits/"

	// IfChanged is the value of publish: that makes an artifact's publish conditional.
	IfChanged = "if-changed"
)

// Checkouts is where each repository's files come from — the one seam between this source and a
// disk. Three forms: the wrapper's working trees (order --wrapper, WorkingTree), the test fixture
// (Fixture), and each checkout at a ref through RefSources (AtRef), which is the form Boot would
// use.
type Checkouts interface {
	// Gitmodules is the wrapper's own .gitmodules.
	Gitmodules() (string, error)

	// Files is one submodule's files.
	Files(submodule graph.Submodule) (graph.RepositoryFiles, error)
}

// WorkingTree is the wrapper checkout on disk, without the further projects, which it does not hold
// (order --wrapper): each submodule's working tree at its .gitmodules
// path, its own gitlinks from git ls-tree HEAD.
func WorkingTree(wrapper string) Checkouts { return workingTree{wrapper} }

type workingTree struct{ wrapper string }

func (w workingTree) Gitmodules() (string, error) {
	return readFile(filepath.Join(w.wrapper, graph.GitmodulesPath))
}

func (w workingTree) Files(submodule graph.Submodule) (graph.RepositoryFiles, error) {
	dir := filepath.Join(w.wrapper, filepath.FromSlash(submodule.Path))
	return NewDirectoryRepositoryFiles(dir, func() (map[string]string, error) { return HeadGitlinks(dir) }, ""), nil
}

// Fixture is the testdata/estate layout refresh.sh writes: the wrapper's .gitmodules at the top,
// and per repository <repo>/files/ plus a <repo>/gitlinks of `<path> <sha>` lines. Every stored
// file carries FixtureSuffix, so no recursive manifest search over this repository mistakes one
// for its own; this form reads them under their real names.
func Fixture(estate string) Checkouts { return fixture{estate} }

type fixture struct{ estate string }

func (f fixture) Gitmodules() (string, error) {
	gitmodules, err := readFile(filepath.Join(f.estate, graph.GitmodulesPath+FixtureSuffix))
	return withFurther(gitmodules), err
}

func (f fixture) Files(submodule graph.Submodule) (graph.RepositoryFiles, error) {
	repo := filepath.Join(f.estate, submodule.Name)
	return NewDirectoryRepositoryFiles(filepath.Join(repo, "files"),
		func() (map[string]string, error) { return GitlinksFile(filepath.Join(repo, "gitlinks")) },
		FixtureSuffix), nil
}

// AtRef is each checkout at ref, read the way the pin closure reads it. A submodule the model has
// no name for cannot be addressed through RefSources and stops here.
func AtRef(wrapperGitmodules string, sources RefSources, ref string) Checkouts {
	return atRef{wrapperGitmodules, sources, ref}
}

type atRef struct {
	gitmodules string
	sources    RefSources
	ref        string
}

func (a atRef) Gitmodules() (string, error) { return withFurther(a.gitmodules), nil }

// withFurther is the wrapper's .gitmodules, and after it the repositories of the platform's further
// projects (qits-5767, model.FurtherProjects). They are no submodules of the wrapper, and hosted,
// released and deployed like one. One that the wrapper declares already counts once (ReadCheckouts).
func withFurther(gitmodules string) string {
	var out strings.Builder
	out.WriteString(strings.TrimRight(gitmodules, "\n") + "\n")
	for _, name := range model.FurtherRepositories() {
		repository := model.Repo(name)
		out.WriteString("[submodule \"" + repository + "\"]\n\tpath = " + repository +
			"\n\turl = ../" + repository + ".git\n")
	}
	return out.String()
}

func (a atRef) Files(submodule graph.Submodule) (graph.RepositoryFiles, error) {
	name, ok := model.SourceNameOf(submodule.Name)
	if !ok {
		return nil, fmt.Errorf("%s is a submodule of the wrapper and no repository of the model", submodule.Name)
	}
	return NewRefRepositoryFiles(a.sources, name, a.ref), nil
}

// ReadCheckouts is the wrapper's submodules, less read-only and archived ones, read through
// checkouts.
func ReadCheckouts(checkouts Checkouts) (*CheckoutProjectSource, error) {
	gitmodules, err := checkouts.Gitmodules()
	if err != nil {
		return nil, err
	}
	files := map[string]graph.RepositoryFiles{}
	declared := map[string]bool{}
	var names []string
	for _, submodule := range graph.ParseGitmodules(gitmodules) {
		declared[submodule.Name] = true
		if model.IsExcludedFromBuild(submodule.Name) ||
			model.IsArchivedSubmodule(submodule.Entry, submodule.Path, submodule.Name) {
			continue
		}
		if _, known := files[submodule.Name]; known {
			continue
		}
		repo, err := checkouts.Files(submodule)
		if err != nil {
			return nil, err
		}
		files[submodule.Name] = repo
		names = append(names, submodule.Name)
	}
	var superseded []string
	for _, name := range model.SupersededRepos {
		if declared[model.Repo(name)] {
			superseded = append(superseded, name)
		}
	}
	sort.Strings(names)
	source := &CheckoutProjectSource{
		repositories:       names,
		superseded:         superseded,
		consumes:           map[string][]graph.Pin{},
		produces:           map[string][]graph.Coordinate{},
		deployments:        map[string]graph.Deployment{},
		publishedIfChanged: map[string][]graph.Coordinate{},
		archetypes:         map[string]string{},
	}
	for _, repository := range names {
		if err := source.read(repository, files[repository]); err != nil {
			return nil, fmt.Errorf("%s: %w", repository, err)
		}
	}
	return source, nil
}

func (s *CheckoutProjectSource) read(repository string, repo graph.RepositoryFiles) error {
	pins, err := checkoutPins(repo)
	if err != nil {
		return err
	}
	s.consumes[repository] = pins
	coordinates, err := releaseCoordinates(repo)
	if err != nil {
		return err
	}
	s.produces[repository] = coordinates
	conditional, err := ifChanged(repo)
	if err != nil {
		return err
	}
	s.publishedIfChanged[repository] = conditional
	archetype, err := releaseArchetype(repo)
	if err != nil {
		return err
	}
	if archetype != "" {
		s.archetypes[repository] = archetype
	}
	deployments, ok, err := repo.Read(graph.DeploymentsPath)
	if err != nil {
		return err
	}
	if ok {
		deployment, err := graph.ParseDeployment(deployments)
		if err != nil {
			return err
		}
		s.deployments[repository] = deployment
	}
	return nil
}

// Repositories is the submodules, sorted by repository name.
func (s *CheckoutProjectSource) Repositories() []string {
	return append([]string(nil), s.repositories...)
}

// Superseded is the model names of model.SupersededRepos that the wrapper still declares.
func (s *CheckoutProjectSource) Superseded() []string { return s.superseded }

// Consumes is the repository's internal pins.
func (s *CheckoutProjectSource) Consumes(repository string) []graph.Pin {
	return s.consumes[repository]
}

// Produces is the coordinates the repository's release declares, in file order.
func (s *CheckoutProjectSource) Produces(repository string) []graph.Coordinate {
	return s.produces[repository]
}

// Deployment is the repository's deployments.yml, false when it carries none.
func (s *CheckoutProjectSource) Deployment(repository string) (graph.Deployment, bool) {
	deployment, ok := s.deployments[repository]
	return deployment, ok
}

// PublishedIfChanged is the coordinates a release publishes only when they changed — publish:
// if-changed on their artifacts: entry. A release that found such a module unchanged publishes
// nothing for it at its own version, so the registry holding no copy at that version is the
// release working as declared, not a run that died half way.
func (s *CheckoutProjectSource) PublishedIfChanged(repository string) []graph.Coordinate {
	return s.publishedIfChanged[repository]
}

// Archetype is the archetype: its .config/qits/release.yml names, false when none. It decides
// nothing about how this program builds the repository (owner ruling 2026-11-03); the one reader
// is the Android signing key's refusal, which asks whether the estate holds an app.
func (s *CheckoutProjectSource) Archetype(repository string) (string, bool) {
	archetype, ok := s.archetypes[repository]
	return archetype, ok
}

// releaseDocument is release.yml loaded whole; nil when the repository carries none. The Java
// loaded it with snakeyaml a second time, outside the library; a document that does not load
// has already been refused by releaseCoordinates, which reads the same file first.
func releaseDocument(files graph.RepositoryFiles) (map[string]any, error) {
	release, ok, err := files.Read(graph.ReleasePath)
	if err != nil || !ok {
		return nil, err
	}
	return graph.YamlMapping(graph.ReleasePath, release)
}

// releaseArchetype is archetype: at the top of release.yml, read the way ifChanged reads it.
func releaseArchetype(files graph.RepositoryFiles) (string, error) {
	top, err := releaseDocument(files)
	if err != nil || top == nil || top["archetype"] == nil {
		return "", err
	}
	return graph.JavaStrip(graph.YamlScalar(top["archetype"])), nil
}

// ifChanged reads publish:, which is the release recipe's key and which ReleaseArtifacts passes
// by: the same file, loaded into a map the way the library loads it, and only the entries
// releaseCoordinates keeps. A file the library already accepted cannot fail here.
func ifChanged(files graph.RepositoryFiles) ([]graph.Coordinate, error) {
	top, err := releaseDocument(files)
	if err != nil || top == nil {
		return nil, err
	}
	entries, ok := top["artifacts"].([]any)
	if !ok {
		return nil, nil
	}
	var conditional []graph.Coordinate
	seen := map[graph.Coordinate]bool{}
	for _, entry := range entries {
		fields, ok := entry.(map[string]any)
		if !ok || graph.YamlScalar(fields["publish"]) != IfChanged {
			continue
		}
		ecosystem, ok := artifactEcosystem(graph.YamlScalar(fields["type"]))
		if ok && fields["name"] != nil {
			coordinate := graph.Coordinate{Ecosystem: ecosystem, Name: graph.YamlScalar(fields["name"])}
			if !seen[coordinate] {
				seen[coordinate] = true
				conditional = append(conditional, coordinate)
			}
		}
	}
	return conditional, nil
}

// artifactEcosystem is the ecosystem a release artifact type pins in, false for one no manifest
// pins.
func artifactEcosystem(artifactType string) (graph.Ecosystem, bool) {
	switch artifactType {
	case "maven":
		return graph.Maven, true
	case "npm":
		return graph.NPM, true
	case "docker":
		return graph.Docker, true
	case "go":
		// A platform Go module (qits-3155): its name is the path below qits.<domain>/.
		return graph.Go, true
	}
	// daemon, docs: released, and pinned by no manifest.
	return 0, false
}

// Internal is whether a pin names something this platform publishes: GITLINK always (a
// submodule is one of the estate's own repositories or nobody's), and the others by
// qits-maintenance's name rule.
func Internal(ecosystem graph.Ecosystem, name string) bool {
	switch ecosystem {
	case graph.Gitlink:
		return true
	case graph.Maven:
		group := name
		if colon := strings.IndexByte(name, ':'); colon >= 0 {
			group = name[:colon]
		}
		return group == internalMavenGroup || strings.HasPrefix(group, internalMavenGroup+".")
	case graph.NPM:
		return strings.HasPrefix(name, internalNpmScope)
	case graph.Docker:
		return strings.HasPrefix(name, internalImagePrefix)
	case graph.Go:
		// A platform module, qits.<domain>/<repository>[/<dir>] (qits-3155). The shape, never
		// this run's domain: the module path spells the domain the platform was booted with.
		return model.PlatformModule(name)
	}
	return false
}

func checkoutPins(files graph.RepositoryFiles) ([]graph.Pin, error) {
	parsed, err := graph.ReadManifests(files)
	if err != nil {
		return nil, err
	}
	var resolved []graph.Pin
	for _, pin := range parsed {
		if !Internal(pin.Ecosystem, pin.Name) {
			continue
		}
		if pin.Ecosystem == graph.Go {
			// As release.yml names the module, and at the release its Go version names, so the
			// pin meets its producer (qits-3155).
			resolved = append(resolved, graph.Pin{
				Coordinate:   graph.Coordinate{Ecosystem: graph.Go, Name: model.DeclaredModuleName(pin.Name)},
				Version:      model.ReleaseOrSelf(pin.Version),
				ManifestPath: pin.ManifestPath, Location: pin.Location})
			continue
		}
		resolved = append(resolved, graph.Pin{
			Coordinate: graph.Coordinate{Ecosystem: pin.Ecosystem, Name: pin.Name},
			Version:    pin.Version, ManifestPath: pin.ManifestPath, Location: pin.Location})
	}
	lockless, err := Lockless(files)
	if err != nil {
		return nil, err
	}
	return MergePins(resolved, lockless), nil
}

// MergePins is resolved plus every lockless pin whose coordinate was not already pinned, at the
// same manifest path, by resolved — kept apart from the pin reading so a test can exercise the
// dedupe without a RepositoryFiles. Before qits-bootstrap-graph read pnpm-lock.yaml itself,
// resolved never carried one of these coordinates and nothing was filtered; from the release
// carrying qits-1914 on, it does, and this is what keeps the one repository's pin from being
// counted twice.
func MergePins(resolved, lockless []graph.Pin) []graph.Pin {
	type pinnedAt struct {
		coordinate   graph.Coordinate
		manifestPath string
	}
	covered := map[pinnedAt]bool{}
	for _, pin := range resolved {
		covered[pinnedAt{pin.Coordinate, pin.ManifestPath}] = true
	}
	pins := append([]graph.Pin(nil), resolved...)
	for _, pin := range lockless {
		key := pinnedAt{pin.Coordinate, pin.ManifestPath}
		if !covered[key] {
			covered[key] = true
			pins = append(pins, pin)
		}
	}
	return pins
}

// locklessBlocks is the two blocks of a root package.json a build installs.
var locklessBlocks = []string{"dependencies", "devDependencies"}

// Lockless is the npm pins of a root package.json with no package-lock.json beside it — jslibs
// which lock with pnpm. The manifest reader takes an npm VERSION from the lock alone, so it pinned
// nothing for them, and a pnpm harness's devDependency on @qits/angular was no edge at all.
//
// Ordering needs the edge, not the version. From the qits-bootstrap-graph release carrying
// qits-1914 on, the manifest reader resolves pnpm-lock.yaml itself, so this now only fills in
// what the library did not pin — a repository whose pnpm lock is unreadable or absent,
// RefRepositoryFiles' twenty-thousand-line capture limit among the reasons. It stays, so this
// source keeps producing the same pins whichever lock it meets; MergePins is what dedupes the
// overlap once the library pins the same coordinate itself. The version is the declared range
// verbatim — for these an exact calver — and the location is the block, as the npm parser writes
// it.
func Lockless(files graph.RepositoryFiles) ([]graph.Pin, error) {
	paths, err := files.Paths()
	if err != nil {
		return nil, err
	}
	if !containsString(paths, "package.json") || containsString(paths, graph.PackageLockFile) {
		return nil, nil
	}
	content, ok, err := files.Read("package.json")
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("package.json is listed and could not be read")
	}
	manifest := graph.ParseJSONObject(content)
	if manifest == nil && !isBlankJSON(content) {
		return nil, fmt.Errorf("package.json is not JSON")
	}
	var pins []graph.Pin
	for _, block := range locklessBlocks {
		dependencies, ok := manifest.Get(block).(*graph.JSONObject)
		if !ok {
			continue
		}
		for _, name := range dependencies.Keys {
			version, ok := dependencies.Values[name].(string)
			if ok && Internal(graph.NPM, name) {
				pins = append(pins, graph.Pin{Coordinate: graph.Coordinate{Ecosystem: graph.NPM, Name: name},
					Version: version, ManifestPath: "package.json", Location: block})
			}
		}
	}
	return pins, nil
}

// isBlankJSON is a document Jackson's readTree answered with no tree rather than a failure: an
// empty one.
func isBlankJSON(content string) bool {
	return strings.TrimSpace(content) == ""
}

// releaseCoordinates is artifacts: of release.yml whose type a manifest can pin, in file order.
func releaseCoordinates(files graph.RepositoryFiles) ([]graph.Coordinate, error) {
	release, ok, err := files.Read(graph.ReleasePath)
	if err != nil || !ok {
		return nil, err
	}
	artifacts, err := graph.ReleaseArtifacts(release)
	if err != nil {
		return nil, err
	}
	var coordinates []graph.Coordinate
	seen := map[graph.Coordinate]bool{}
	for _, artifact := range artifacts {
		if ecosystem, ok := artifactEcosystem(artifact.Type); ok {
			coordinate := graph.Coordinate{Ecosystem: ecosystem, Name: artifact.Name}
			if !seen[coordinate] {
				seen[coordinate] = true
				coordinates = append(coordinates, coordinate)
			}
		}
	}
	return coordinates, nil
}

func readFile(path string) (string, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("cannot read %s: %w", path, err)
	}
	return string(content), nil
}

// GitlinksFile reads `<path> <sha>` lines; a missing file is a repository with no gitlinks.
func GitlinksFile(path string) (map[string]string, error) {
	gitlinks := map[string]string{}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return gitlinks, nil
	}
	content, err := readFile(path)
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(content, "\n") {
		parts := strings.Fields(graph.JavaStrip(line))
		if len(parts) == 2 {
			gitlinks[parts[0]] = parts[1]
		}
	}
	return gitlinks, nil
}

// HeadGitlinks is every gitlink a working tree's HEAD records, for the paths its .gitmodules
// declares: git ls-tree HEAD -- <paths> prints `160000 commit <sha>\t<path>` for each.
func HeadGitlinks(repo string) (map[string]string, error) {
	gitlinks := map[string]string{}
	gitmodules := filepath.Join(repo, graph.GitmodulesPath)
	info, err := os.Stat(gitmodules)
	if err != nil || !info.Mode().IsRegular() {
		return gitlinks, nil
	}
	content, err := readFile(gitmodules)
	if err != nil {
		return nil, err
	}
	args := []string{"-C", repo, "ls-tree", "HEAD", "--"}
	for _, module := range graph.ParseGitmodules(content) {
		args = append(args, module.Path)
	}
	if len(args) == 5 {
		return gitlinks, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "git", args...)
	command.Stdin = nil
	out, err := command.Output()
	if err != nil {
		var exit *exec.ExitError
		if ctx.Err() != nil || asExitError(err, &exit) {
			return nil, fmt.Errorf("git ls-tree HEAD failed in %s", repo)
		}
		return nil, fmt.Errorf("cannot run git in %s: %w", repo, err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		tab := strings.IndexByte(line, '\t')
		head := line
		if tab >= 0 {
			head = line[:tab]
		}
		parts := strings.Fields(head)
		if tab > 0 && len(parts) == 3 && parts[1] == "commit" {
			gitlinks[graph.JavaStrip(line[tab+1:])] = parts[2]
		}
	}
	return gitlinks, nil
}

func asExitError(err error, target **exec.ExitError) bool {
	exit, ok := err.(*exec.ExitError)
	if ok {
		*target = exit
	}
	return ok
}

func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}
