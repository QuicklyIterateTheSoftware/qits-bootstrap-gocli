package platform

import (
	"regexp"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/graph"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// PinnedVersions is every version of a qits library some pom still pins, closed over the pins
// those versions pin in turn — qits-bootstrap-cli's PinnedVersions. Its other exported names carry
// the prefix PinnedVersions (or Pinned).
//
// Why the seed cannot publish one version per library. A consumer names the library version it
// builds against in a root-pom property — <qits.eventstream.version> and its siblings — and those
// properties LAG. On the live platform that is the normal state: the store holds every version
// ever released, so a pom a week behind resolves fine. A bootstrap from nothing has no store. Its
// temporary file repository and the store that replaces it hold exactly what the seed publishes,
// so one lagging pin anywhere in the estate ends the boot minutes into the maven phase, naming a
// version nothing ever published. That is how the 2026-09-05 bootstrap of a fresh host died:
// qits-githost-events pinned qits-eventstream 2026.904.82646 while the eventstream checkout stood
// at 2026.905.25646.
//
// So the seed publishes a SET per library: the checkout's own version plus every version anything
// still pins, and every version those pinned poms pin in turn — a pinned pom is a consumer too.
//
// An image pin is the same defect in another file. A Dockerfile pins the image it is built FROM —
// ARG WORKSPACE_BASE=…/qits/workspace-base:2026.904.223651 — and those pins lag for the same
// reason poms do. A boot that replayed only each publisher's newest tag left
// qits-workspace-daemon's release run failing at its first line with
// qits/workspace-base:2026.904.223651: not found, measured on 2026-09-05. So the closure reads
// Dockerfile* at each checkout's root and under docker/ as well, resolves the ARG references a FROM
// names, and follows a pinned image tag into the producer's own Dockerfiles at that tag.
//
// An npm pin is the same defect in a lockfile. A restore stands a deployable at its release tag,
// and that tag's FRONTEND gitlink carries a package-lock.json pinning @qits/angular exactly — npm
// ci obeys the lock, not the caret beside it — so a release build installs whatever the frontend
// was pinned to when the release was cut. Nine deployables wanted 2026.902.204627 on 2026-09-05
// while the registry held only the publisher's newest tag, and every one of their release builds
// died in npm ci with a 404. So the closure reads those locks too, at the gitlink each ref
// records.
//
// Read from the checkouts, never from the network. Each version is a release tag in the
// producer's own clone (git show <version>:pom.xml), which the sources phase has already fetched:
// clones are --branch main --single-branch, which brings the tags reachable from main, and the
// refresh pulls --tags. A pin whose tag is not there is WARNED and dropped rather than stopping
// the boot — it is a coordinate the estate cannot build either way, and the boot has better things
// to fail on.
type PinnedVersions struct {
	extra    map[string][]string
	warnings []string
}

const (
	// PinnedVersionsHead is the ref a checkout's own version is read at. A restoring boot is
	// detached at its tag.
	PinnedVersionsHead = "HEAD"

	// PinnedVersionsRootPom is the root pom, relative to a checkout.
	PinnedVersionsRootPom = "pom.xml"

	// pinnedVersionsLockFile is the lockfile npm ci obeys — the caret in package.json loses to it.
	pinnedVersionsLockFile = "package-lock.json"

	// pinnedVersionsGoMod is the module file a Go build obeys.
	pinnedVersionsGoMod = "go.mod"
)

// PinnedVersionsProducers is which repository publishes the jar behind each <qits.*.version>
// property. Keyed by the property, valued by the model name model.Repo resolves — so a repository
// rename moves nothing here.
//
// Several properties share a producer, and that is the reactor's doing rather than an accident:
// qits-integrations-quarkus publishes six jars a consumer pins one at a time. Of a repository the
// seed publishes by module, model.MavenModule says which modules, and this reader uses that answer
// to decide which of a tag's own pins are really needed.
//
// qits-containers-driver and qits-bootstrap-graph left with the Java bootstrap (qits-4295): their
// repositories are retired, and the only pom that pinned either was that bootstrap's. A pin of
// either that comes back is reported as published by no repository, and ignored.
var PinnedVersionsProducers = map[string]string{
	"integrations-quarkus": "integrations-quarkus",
	"db-core":              "integrations-quarkus",
	"arch-rules":           "integrations-quarkus",
	"service-mock":         "integrations-quarkus",
	"auth-core":            "integrations-quarkus",
	"environment-core":     "integrations-quarkus",
	// Two more of that reactor's jars.
	"http-core":     "integrations-quarkus",
	"pact-consumer": "integrations-quarkus",
}

// PinnedVersionsSources is what the closure reads: the checkouts, by (repository, ref). It is
// PinnedVersions.Sources; estate.RefSources is the part of it RefRepositoryFiles reads, so every
// implementation of this one is a RefSources.
type PinnedVersionsSources interface {
	// At is one file out of one ref; false when the ref or the file is not there.
	// Dockerfiles is the Dockerfiles of one ref — the root's and docker/'s — as paths.
	// Gitlink is the commit one submodule path is recorded at in a ref; false when there is none.
	estate.RefSources

	// ReleaseVersion is the newest release tag reachable from main, or false. It is what an IMAGE
	// or NPM producer's checkout publishes: those repositories carry no pom version to read, and
	// the tag IS the published version.
	ReleaseVersion(name string) (string, bool)
}

var _ estate.RefSources = PinnedVersionsSources(nil)

var (
	// pinnedVersionsPin is <qits.<key>.version>, and <qits-<key>.version> too: qits-projects-daemon
	// pins the agent harness with a dash, and a pin the reader cannot see is a version the seed
	// never publishes. The Java pattern holds the closing tag to the opening one with
	// backreferences, which RE2 has not: the closing tag is captured on its own and compared.
	pinnedVersionsPin = regexp.MustCompile(
		`<qits([.-])([A-Za-z0-9-]+)\.version>\s*([^<$\s][^<]*?)\s*</qits([.-])([A-Za-z0-9-]+)\.version>`)

	// pinnedVersionsManaged is a managed dependency whose version IS one of those properties: the
	// artifact it versions.
	pinnedVersionsManaged = regexp.MustCompile(`<artifactId>\s*([^<\s]+)\s*</artifactId>\s*` +
		`<version>\s*\$\{qits[.-]([A-Za-z0-9-]+)\.version\}\s*</version>`)

	pinnedVersionsArtifact = regexp.MustCompile(`<artifactId>\s*([^<\s]+)\s*</artifactId>`)

	// pinnedVersionsDockerArg is ARG NAME=value and ARG NAME, in Dockerfile syntax.
	pinnedVersionsDockerArg = regexp.MustCompile(`^\s*ARG\s+([A-Za-z_][A-Za-z0-9_]*)(?:=(.*))?$`)

	// pinnedVersionsDockerFrom is FROM <ref> with whatever follows it — a stage name, a platform
	// flag.
	pinnedVersionsDockerFrom = regexp.MustCompile(`^\s*FROM\s+(?:--\S+\s+)*(\S+)`)

	// pinnedVersionsDockerReference is ${NAME} or $NAME, which a Dockerfile resolves from the ARGs
	// above it.
	pinnedVersionsDockerReference = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}|\$([A-Za-z_][A-Za-z0-9_]*)`)

	// pinnedVersionsCalver is a version this platform mints: CalVer, and never latest, native or a
	// stage.
	pinnedVersionsCalver = regexp.MustCompile(`^\d{4}\.\d{1,4}\.\d+$`)

	pinnedVersionsSubmoduleSection = regexp.MustCompile(`^\s*\[submodule\s+"([^"]+)"\]`)
	pinnedVersionsSubmodulePath    = regexp.MustCompile(`^\s*path\s*=\s*(\S+)\s*$`)

	pinnedVersionsParent      = regexp.MustCompile(`(?s)<parent>.*?</parent>`)
	pinnedVersionsRootVersion = regexp.MustCompile(`<version>([^<$]+)</version>`)
	pinnedVersionsQuotes      = regexp.MustCompile(`^["']|["']$`)
	pinnedVersionsDigits      = regexp.MustCompile(`^\d+$`)
)

// PinnedEntry is one key and its value, in the order a Java LinkedHashMap would list it.
type PinnedEntry struct {
	Key   string
	Value string
}

// pinnedVersionsOrdered is a LinkedHashMap<String, String>: put keeps a key's first position.
type pinnedVersionsOrdered struct {
	entries []PinnedEntry
	index   map[string]int
}

func (o *pinnedVersionsOrdered) put(key, value string) {
	if o.index == nil {
		o.index = map[string]int{}
	}
	if at, ok := o.index[key]; ok {
		o.entries[at].Value = value
		return
	}
	o.index[key] = len(o.entries)
	o.entries = append(o.entries, PinnedEntry{key, value})
}

func (o *pinnedVersionsOrdered) putAll(other pinnedVersionsOrdered) {
	for _, entry := range other.entries {
		o.put(entry.Key, entry.Value)
	}
}

func (o *pinnedVersionsOrdered) get(key string) (string, bool) {
	if at, ok := o.index[key]; ok {
		return o.entries[at].Value, true
	}
	return "", false
}

// pinnedVersionsSet is a TreeSet<String> ordered by VERSION_ORDER: two versions it compares equal
// are one.
type pinnedVersionsSet []string

func (s pinnedVersionsSet) contains(version string) bool {
	for _, held := range s {
		if PinnedVersionsCompare(held, version) == 0 {
			return true
		}
	}
	return false
}

func (s pinnedVersionsSet) add(version string) pinnedVersionsSet {
	at := len(s)
	for i, held := range s {
		if PinnedVersionsCompare(version, held) < 0 {
			at = i
			break
		}
	}
	s = append(s, "")
	copy(s[at+1:], s[at:])
	s[at] = version
	return s
}

// PinnedProducers is which repository publishes each qits IMAGE and each @qits npm package,
// coordinate to model name — PinnedVersions.Producers. Derived rather than written: it is each
// replay's own release.yml (Estate.Producers), so a publisher that grows an image gets an entry by
// saying so once, in the place that already says what its release publishes.
type PinnedProducers struct {
	Images map[string]string
	NPM    map[string]string
	Go     map[string]string
}

// PinnedProducersOf is the estate's docker, npm and Go replays (Go since qits-3155).
func PinnedProducersOf(e *estate.Estate) PinnedProducers {
	return PinnedProducers{
		Images: e.Producers(graph.Docker),
		NPM:    e.Producers(graph.NPM),
		Go:     e.Producers(graph.Go),
	}
}

// pinnedVersionsWalk is the state of one closure: what is found, the warnings, the names nothing
// publishes, and the (producer, ref) pairs whose files are still to read.
type pinnedVersionsWalk struct {
	sources   PinnedVersionsSources
	producers PinnedProducers
	head      map[string]string
	imageHead map[string]string
	found     map[string]pinnedVersionsSet
	order     []string
	warnings  []string
	unknown   []string
	unknownIn map[string]bool
	pending   [][2]string
}

func (w *pinnedVersionsWalk) versions(producer string) pinnedVersionsSet {
	if _, ok := w.found[producer]; !ok {
		w.found[producer] = nil
		w.order = append(w.order, producer)
	}
	return w.found[producer]
}

func (w *pinnedVersionsWalk) addUnknown(name string) {
	if !w.unknownIn[name] {
		w.unknownIn[name] = true
		w.unknown = append(w.unknown, name)
	}
}

func (w *pinnedVersionsWalk) at(name, ref, path string) (string, bool) {
	return w.sources.At(name, ref, path)
}

// ReadPinnedVersions is the closure over every repository the boot has checked out.
//
// repositories is the model names whose HEAD poms are the consumers to start from, sources the
// checkouts, read by (name, ref, path), and producers which replay publishes each qits image and
// npm package.
func ReadPinnedVersions(repositories []string, sources PinnedVersionsSources, producers PinnedProducers) *PinnedVersions {
	w := &pinnedVersionsWalk{sources: sources, producers: producers, head: map[string]string{},
		imageHead: map[string]string{}, found: map[string]pinnedVersionsSet{},
		unknownIn: map[string]bool{}}
	for _, producer := range PinnedVersionsProducers {
		if pom, ok := w.at(producer, PinnedVersionsHead, PinnedVersionsRootPom); ok {
			if version, ok := pinnedVersionsVersionIn(pom); ok {
				w.head[producer] = version
			}
		}
	}

	// AN IMAGE PRODUCER HAS NO POM VERSION TO READ. Its checkout publishes whatever its newest
	// release tag says, and that tag IS the image tag — the docker artifacts its release.yml
	// declares (Producers).
	for _, publishers := range []map[string]string{producers.Images, producers.NPM, producers.Go} {
		for _, producer := range publishers {
			if version, ok := sources.ReleaseVersion(producer); ok && strings.TrimSpace(version) != "" {
				w.imageHead[producer] = version
			}
		}
	}

	// Breadth first, so a pin's own pins are read once each however many poms reach them.
	for _, repository := range repositories {
		if pom, ok := w.at(repository, PinnedVersionsHead, PinnedVersionsRootPom); ok {
			// A CONSUMER AT HEAD IS BUILT WHOLE — that is what ci does with it — so every pin its
			// root pom carries is a coordinate some module of it resolves.
			w.queue(pinnedVersionsPinsIn(pom))
		}
		w.queueImages(pinnedVersionsImagePins(repository, PinnedVersionsHead, sources))
		w.queueNpm(pinnedVersionsNpmPins(repository, PinnedVersionsHead, sources, &w.warnings,
			pinnedVersionsKeys(producers.NPM)))
		w.queueGo(pinnedVersionsGoPins(repository, PinnedVersionsHead, sources, &w.warnings))
	}
	for len(w.pending) > 0 {
		at := w.pending[0]
		w.pending = w.pending[1:]
		if pom, ok := w.at(at[0], at[1], PinnedVersionsRootPom); ok {
			w.queue(pinnedVersionsPinsUsed(at[0], at[1], pom, sources))
		}
		// A pinned image build reads its OWN Dockerfiles at that tag, so what they pin is the next
		// hop: qits/workspace at 2026.904.223250 is FROM qits/workspace-base 2026.902.143920, which
		// nothing newer names any more.
		w.queueImages(pinnedVersionsImagePins(at[0], at[1], sources))
		w.queueNpm(pinnedVersionsNpmPins(at[0], at[1], sources, &w.warnings,
			pinnedVersionsKeys(producers.NPM)))
	}

	extra := map[string][]string{}
	for _, producer := range w.order {
		extra[producer] = append([]string{}, w.found[producer]...)
	}
	for _, name := range w.unknown {
		if strings.HasPrefix(name, "qits/") || strings.HasPrefix(name, "@qits/") ||
			strings.HasPrefix(name, "qits-") {
			w.warnings = append(w.warnings, "no release publisher publishes "+name+" — pins of it are ignored")
		} else {
			w.warnings = append(w.warnings, "no repository publishes qits-"+name+" — pins of it are ignored")
		}
	}
	return &PinnedVersions{extra: extra, warnings: w.warnings}
}

func pinnedVersionsKeys(m map[string]string) map[string]bool {
	keys := map[string]bool{}
	for key := range m {
		keys[key] = true
	}
	return keys
}

func (w *pinnedVersionsWalk) queue(pins pinnedVersionsOrdered) {
	for _, pin := range pins.entries {
		key, version := pin.Key, pin.Value
		producer, ok := PinnedVersionsProducers[key]
		if !ok {
			w.addUnknown(key)
			continue
		}
		if head, ok := w.head[producer]; ok && version == head {
			continue
		}
		versions := w.versions(producer)
		if versions.contains(version) {
			continue
		}
		if _, ok := w.at(producer, version, PinnedVersionsRootPom); !ok {
			// The over-approximation this reader is allowed to make. qits-githost's root pom
			// carries <qits.blobstore.version>2026.814.71936 at tag 2026.820.65553, and that tag
			// lives in the retired standalone blobstore repository — it is in no checkout and never
			// will be. The module filter drops that one before it gets here; a pin that survives
			// the filter and still has no tag is a real hole, and saying so beats stopping a boot
			// over a coordinate nothing can build.
			w.warnings = append(w.warnings, model.Repo(producer)+" has no "+version+
				" in its checkout — the pin is skipped, and a build that resolves it will fail")
			continue
		}
		w.found[producer] = versions.add(version)
		w.pending = append(w.pending, [2]string{producer, version})
	}
}

// pinnedVersionsPinsUsed is the pins of a producer at a pinned version that the seed's own build
// of it really resolves.
//
// A repository the seed publishes WHOLE is built whole, so every root-pom pin counts. A repository
// published by module (model.MavenModule) is a different question: qits-githost's root pom
// managed qits-blobstore, qits-db-core and qits-arch-rules, and its githost-events module — the
// only one the seed built, until qits-3182 — depended on qits-eventstream and nothing else.
// Publishing the root pins of that tag would chase a blob store version that exists in no
// repository any more.
//
// So a pin survives when a built module names its property outright, or when the root's
// dependency management maps the property to an artifact a built module depends on.
func pinnedVersionsPinsUsed(producer, version, rootPom string, sources PinnedVersionsSources) pinnedVersionsOrdered {
	pins := pinnedVersionsPinsIn(rootPom)
	modules := model.MavenModule(producer)
	if modules == "" {
		return pins
	}
	managed := pinnedVersionsManagedByProperty(rootPom)
	declared := map[string]bool{}
	var texts strings.Builder
	for _, module := range strings.Split(modules, ",") {
		pom, ok := sources.At(producer, version, strings.TrimSpace(module)+"/"+PinnedVersionsRootPom)
		if !ok {
			// A module the seed names and the tag does not have: nothing to filter on, so keep
			// every pin rather than silently publishing too little.
			return pins
		}
		texts.WriteString(pom)
		for _, artifact := range pinnedVersionsArtifact.FindAllStringSubmatch(pom, -1) {
			declared[artifact[1]] = true
		}
	}
	all := texts.String()
	var used pinnedVersionsOrdered
	for _, pin := range pins.entries {
		key := pin.Key
		if strings.Contains(all, "${qits."+key+".version}") ||
			strings.Contains(all, "${qits-"+key+".version}") {
			used.put(key, pin.Value)
			continue
		}
		for _, m := range managed.entries {
			if m.Value == key && declared[m.Key] {
				used.put(key, pin.Value)
			}
		}
	}
	return used
}

// pinnedVersionsGoPins is every platform Go module version one ref's go.mod requires
// (qits-3155), by the name its release.yml declares and at the release its Go version names. A
// tidy go.mod lists every module of the build, indirect ones included, so this is the whole set a
// release build downloads from the store.
func pinnedVersionsGoPins(repository, ref string, sources PinnedVersionsSources, warnings *[]string) pinnedVersionsOrdered {
	var pins pinnedVersionsOrdered
	goMod, ok := sources.At(repository, ref, pinnedVersionsGoMod)
	if !ok {
		return pins
	}
	modules, err := model.GoModules(goMod)
	if err != nil {
		*warnings = append(*warnings, model.Repo(repository)+" "+ref+": "+err.Error())
		return pins
	}
	for _, module := range modules {
		// GoModules refused every version that is no release, so this cannot fail; the Java
		// caught the same IllegalStateException around both.
		release, err := module.Release()
		if err != nil {
			*warnings = append(*warnings, model.Repo(repository)+" "+ref+": "+err.Error())
			return pinnedVersionsOrdered{}
		}
		pins.put(model.DeclaredModuleName(module.Path), release)
	}
	return pins
}

// queueGo is queueNpm's Go arm: a pinned version of a Go library is replayed when it is not the
// producer's newest release, and its own go.mod at that tag is the next hop.
func (w *pinnedVersionsWalk) queueGo(pins pinnedVersionsOrdered) {
	for _, pin := range pins.entries {
		module, version := pin.Key, pin.Value
		producer, ok := w.producers.Go[module]
		if !ok {
			w.addUnknown(module)
			continue
		}
		if head, ok := w.imageHead[producer]; ok && version == head {
			continue
		}
		versions := w.versions(producer)
		if versions.contains(version) {
			continue
		}
		if _, ok := w.at(producer, version, pinnedVersionsGoMod); !ok {
			w.warnings = append(w.warnings, model.Repo(producer)+" has no "+version+" in its "+
				"checkout — the "+module+" pin is skipped, and a build that downloads it will fail")
			continue
		}
		w.found[producer] = versions.add(version)
		w.queueGo(pinnedVersionsGoPins(producer, version, w.sources, &w.warnings))
	}
}

// pinnedVersionsNpmPins is every @qits version one ref's lockfiles pin — the checkout's own, and
// each frontend submodule's lock AT THE GITLINK the ref records.
//
// The gitlink is the point. A restore stands a deployable at its release tag, and that tag's
// frontend commit carries a lock that pins @qits/angular EXACTLY — npm ci reads the lock, not the
// caret in package.json — so the version its release build installs is whatever the frontend was
// pinned to when the release was cut, which is weeks behind the publisher's newest tag.
func pinnedVersionsNpmPins(repository, ref string, sources PinnedVersionsSources, warnings *[]string,
	packages map[string]bool) pinnedVersionsOrdered {
	lock, _ := sources.At(repository, ref, pinnedVersionsLockFile)
	pins := pinnedVersionsNpmPinsIn(lock, warnings, packages)
	gitmodules, ok := sources.At(repository, ref, ".gitmodules")
	if !ok {
		return pins
	}
	for _, submodule := range PinnedVersionsSubmodulesIn(gitmodules) {
		producer, ok := model.NameOf(submodule.Key)
		if !ok {
			continue
		}
		commit, ok := sources.Gitlink(repository, ref, submodule.Value)
		if !ok || strings.TrimSpace(commit) == "" {
			continue
		}
		lock, ok := sources.At(producer, commit, pinnedVersionsLockFile)
		if !ok {
			// The frontend clone is shallow-ish and follows main; a gitlink an old release tag
			// records can be a commit it does not hold. Said once, and the boot goes on: the
			// release build that needs it will fail with the version in the message.
			*warnings = append(*warnings, model.Repo(producer)+" has no "+commit[:min(8, len(commit))]+
				" in its checkout — the npm versions "+model.Repo(repository)+" "+ref+
				" pins through it are not in the closure")
			continue
		}
		pins.putAll(pinnedVersionsNpmPinsIn(lock, warnings, packages))
	}
	return pins
}

// PinnedVersionsSubmodulesIn is path by submodule name, out of a .gitmodules, in its order: each
// entry's Key is the name and its Value the path.
func PinnedVersionsSubmodulesIn(gitmodules string) []PinnedEntry {
	var paths pinnedVersionsOrdered
	name, named := "", false
	for _, line := range strings.Split(gitmodules, "\n") {
		if section := pinnedVersionsSubmoduleSection.FindStringSubmatch(line); section != nil {
			name, named = section[1], true
			continue
		}
		if path := pinnedVersionsSubmodulePath.FindStringSubmatch(line); named && path != nil {
			paths.put(name, strings.TrimSpace(path[1]))
		}
	}
	return paths.entries
}

// pinnedVersionsNpmPinsIn is the @qits versions one lockfile pins. A version that is not a plain
// CalVer — the <calver>-main.g<sha> prereleases the registry also holds — is WARNED and skipped:
// no release tag names one, so there is nothing to replay.
func pinnedVersionsNpmPinsIn(lock string, warnings *[]string, packages map[string]bool) pinnedVersionsOrdered {
	var pins pinnedVersionsOrdered
	if strings.TrimSpace(lock) == "" {
		return pins
	}
	root := npmSeedParseJSON(lock)
	for _, section := range []string{"packages", "dependencies"} {
		entries := root.path(section)
		for _, key := range entries.properties() {
			name := strings.TrimPrefix(key, "node_modules/")
			if !packages[name] {
				continue
			}
			version := entries.path(key).path("version").asText("")
			if strings.TrimSpace(version) == "" {
				continue
			}
			if !pinnedVersionsCalver.MatchString(version) {
				*warnings = append(*warnings, name+" is pinned at "+version+", which no release tag "+
					"names — it is skipped, and a build that installs it needs the registry to hold "+
					"it already")
				continue
			}
			pins.put(name, version)
		}
	}
	return pins
}

// pinnedVersionsImagePins is every qits image pinned at a CalVer by one ref's Dockerfiles: image
// repository to version.
func pinnedVersionsImagePins(repository, ref string, sources PinnedVersionsSources) pinnedVersionsOrdered {
	var pins pinnedVersionsOrdered
	for _, path := range sources.Dockerfiles(repository, ref) {
		if dockerfile, ok := sources.At(repository, ref, path); ok {
			pins.putAll(pinnedVersionsImagePinsIn(dockerfile))
		}
	}
	return pins
}

// pinnedVersionsImagePinsIn is the qits images one Dockerfile pins at a version this platform
// mints.
//
// Two places name one: an ARG default, which is the override seam every image build of this
// estate uses, and a FROM line, which is usually a reference to such an ARG. So the ARGs are
// resolved as the file goes — FROM ${WORKSPACE_BASE} means whatever the ARG above it said — and
// every value either place produces is tested for a coordinate.
//
// Only CalVer counts. qits/workspace:latest, :native, :local, :<version> and an unresolved ${…}
// are not versions this boot can replay, and a pin whose ARG resolves to latest is a build that
// follows the newest tag by design. A registry host in front of the repository is stripped:
// registry.qits.${QITS_DOMAIN}/ (and before qits-1402 registry.dev.localhost:8080/) is where a
// running platform serves the same image, and this run's own address is a different string for
// the same coordinate. The global ARG QITS_DOMAIN above it resolves like any other ARG, and an
// unresolved one still leaves a dotted first segment, so the host goes either way.
func pinnedVersionsImagePinsIn(dockerfile string) pinnedVersionsOrdered {
	var pins pinnedVersionsOrdered
	args := map[string]string{}
	for _, line := range strings.Split(dockerfile, "\n") {
		if arg := pinnedVersionsDockerArg.FindStringSubmatchIndex(line); arg != nil {
			value := ""
			if arg[4] >= 0 {
				value = pinnedVersionsResolve(strings.TrimSpace(line[arg[4]:arg[5]]), args)
			}
			args[line[arg[2]:arg[3]]] = value
			pinnedVersionsPinOne(value, &pins)
			continue
		}
		if from := pinnedVersionsDockerFrom.FindStringSubmatch(line); from != nil {
			pinnedVersionsPinOne(pinnedVersionsResolve(strings.TrimSpace(from[1]), args), &pins)
		}
	}
	return pins
}

// pinnedVersionsResolve is ${NAME} and $NAME from the ARGs declared above this line, once.
func pinnedVersionsResolve(value string, args map[string]string) string {
	return pinnedVersionsDockerReference.ReplaceAllStringFunc(value, func(reference string) string {
		match := pinnedVersionsDockerReference.FindStringSubmatch(reference)
		name := match[1]
		if name == "" {
			name = match[2]
		}
		if resolved, ok := args[name]; ok {
			return resolved
		}
		return reference
	})
}

// pinnedVersionsPinOne is one image reference, kept only when it is a qits image at a CalVer.
func pinnedVersionsPinOne(reference string, pins *pinnedVersionsOrdered) {
	value := pinnedVersionsQuotes.ReplaceAllString(reference, "")
	slash := strings.LastIndexByte(value, '/')
	colon := strings.IndexByte(value[slash+1:], ':')
	if colon < 0 {
		return
	}
	colon += slash + 1
	repository, version := value[:colon], value[colon+1:]
	if host := strings.IndexByte(repository, '/'); host > 0 {
		first := repository[:host]
		// Docker's own rule for "is this first segment a registry": it has a dot or a port.
		if strings.ContainsAny(first, ".:") {
			repository = repository[host+1:]
		}
	}
	if strings.HasPrefix(repository, "qits/") && pinnedVersionsCalver.MatchString(version) {
		pins.put(repository, version)
	}
}

func (w *pinnedVersionsWalk) queueImages(pins pinnedVersionsOrdered) {
	for _, pin := range pins.entries {
		image, version := pin.Key, pin.Value
		producer, ok := w.producers.Images[image]
		if !ok {
			w.addUnknown(image)
			continue
		}
		if head, ok := w.imageHead[producer]; ok && version == head {
			continue
		}
		versions := w.versions(producer)
		if versions.contains(version) {
			continue
		}
		// The producer's own checkout has to hold the tag, exactly as for a jar: the replay
		// pushes that tag, and a tag nothing has is a version nobody can build.
		if _, ok := w.at(producer, version, PinnedVersionsRootPom); !ok &&
			len(w.sources.Dockerfiles(producer, version)) == 0 {
			w.warnings = append(w.warnings, model.Repo(producer)+" has no "+version+" in its "+
				"checkout — the "+image+" pin is skipped, and a build that pulls it will fail")
			continue
		}
		w.found[producer] = versions.add(version)
		w.pending = append(w.pending, [2]string{producer, version})
	}
}

// queueNpm is the npm half. An npm pin needs no recursion. A published package version is a
// tarball, not a build: nothing inside it names another @qits version this boot would have to
// publish first, so a pinned version is added and the walk ends there.
func (w *pinnedVersionsWalk) queueNpm(pins pinnedVersionsOrdered) {
	for _, pin := range pins.entries {
		packageName, version := pin.Key, pin.Value
		producer, ok := w.producers.NPM[packageName]
		if !ok {
			w.addUnknown(packageName)
			continue
		}
		if head, ok := w.imageHead[producer]; ok && version == head {
			continue
		}
		versions := w.versions(producer)
		if versions.contains(version) {
			continue
		}
		// The tag has to be in the producer's checkout: the replay pushes it, and a tag nothing
		// has is a version nobody can build.
		if _, ok := w.at(producer, version, "package.json"); !ok {
			w.warnings = append(w.warnings, model.Repo(producer)+" has no "+version+" in its "+
				"checkout — the "+packageName+" pin is skipped, and a build that installs it will fail")
			continue
		}
		w.found[producer] = versions.add(version)
	}
}

// pinnedVersionsPinsIn is the <qits.<key>.version> properties with a literal value, by key.
func pinnedVersionsPinsIn(pom string) pinnedVersionsOrdered {
	var pins pinnedVersionsOrdered
	for _, match := range pinnedVersionsPin.FindAllStringSubmatch(pom, -1) {
		if match[4] == match[1] && match[5] == match[2] {
			pins.put(match[2], match[3])
		}
	}
	return pins
}

// pinnedVersionsManagedByProperty is the managed artifacts whose version is one of those
// properties: artifactId to property key.
func pinnedVersionsManagedByProperty(pom string) pinnedVersionsOrdered {
	var managed pinnedVersionsOrdered
	for _, match := range pinnedVersionsManaged.FindAllStringSubmatch(pom, -1) {
		managed.put(match[1], match[2])
	}
	return managed
}

// pinnedVersionsVersionIn is the version a root pom would publish: its first version element
// outside <parent>.
func pinnedVersionsVersionIn(pom string) (string, bool) {
	match := pinnedVersionsRootVersion.FindStringSubmatch(pinnedVersionsParent.ReplaceAllString(pom, ""))
	if match == nil {
		return "", false
	}
	return strings.TrimSpace(match[1]), true
}

// PinnedVersionsCompare is VERSION_ORDER: CalVer, compared field by field and numerically where
// both sides are numbers. 2026.904.82646 is 08:26:46 and 2026.904.210416 is 21:04:16, so a plain
// string compare would call the earlier one newer.
func PinnedVersionsCompare(left, right string) int {
	a, b := pinnedVersionsFields(left), pinnedVersionsFields(right)
	for i := 0; i < min(len(a), len(b)); i++ {
		var order int
		if pinnedVersionsDigits.MatchString(a[i]) && pinnedVersionsDigits.MatchString(b[i]) {
			x, _ := strconv.ParseInt(a[i], 10, 64)
			y, _ := strconv.ParseInt(b[i], 10, 64)
			switch {
			case x < y:
				order = -1
			case x > y:
				order = 1
			}
		} else {
			order = strings.Compare(a[i], b[i])
		}
		if order != 0 {
			return order
		}
	}
	switch {
	case len(a) < len(b):
		return -1
	case len(a) > len(b):
		return 1
	}
	return 0
}

// pinnedVersionsFields is Java's split("\\."): trailing empty fields dropped.
func pinnedVersionsFields(version string) []string {
	fields := strings.Split(version, ".")
	for len(fields) > 1 && fields[len(fields)-1] == "" {
		fields = fields[:len(fields)-1]
	}
	if len(fields) == 1 && fields[0] == "" && version != "" {
		return nil
	}
	return fields
}

// ExtraVersions is the versions of one producer the boot has to publish BESIDE the checkout's own
// — oldest first, which is the order they are built in. Empty for a producer nothing lags behind.
func (p *PinnedVersions) ExtraVersions(producer string) []string {
	return append([]string(nil), p.extra[producer]...)
}

// All is the same, for the whole set, so a caller can log the closure in one place.
func (p *PinnedVersions) All() map[string][]string {
	all := make(map[string][]string, len(p.extra))
	for producer, versions := range p.extra {
		all[producer] = append([]string(nil), versions...)
	}
	return all
}

// Warnings is the pins this reader could not honour. Each one is a build that will fail if
// anything needs it.
func (p *PinnedVersions) Warnings() []string {
	return append([]string(nil), p.warnings...)
}
