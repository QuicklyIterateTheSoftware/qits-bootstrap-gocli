package platform

import (
	"regexp"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// MavenPins is every eu.wohlben.qits coordinate a Maven reactor's poms pin, every scope, with the
// ${property} versions resolved — the list a seed image build will ask the file repository for:
// qits-bootstrap-cli's MavenPins (its Pins record). ReadMavenPins makes one; the class's other
// members are the Maven* names of this file.
//
// Why the boot reads it before a build rather than letting Maven find out. A seed service build
// is a GraalVM native image inside BuildKit, and it resolves the platform's jars from the
// qits-maven-seed volume and nothing else (qits-889). A coordinate the run never put there is a
// build that dies minutes in, deep in a buildkit log, naming one artifact — and the next run names
// the next one. mvn package -DskipTests resolves TEST scope too, so a pact jar a provider's
// verification suite reads is as fatal as a compile dependency. The preflight asks the volume for
// the whole list at once and fails with all of it.
//
// Direct dependencies only. What a pinned jar's own pom pulls in is the seed's business where it
// produces the jar (maven-seed builds every library with its own pins resolved against the same
// volume); this reader is about what the consumer's poms say. Regex, like every other pom reader
// in this program: the poms are this platform's own, written to one shape.
//
//   - ${project.groupId} is the pom's own group (or its parent's), ${x} any property of that pom,
//     then of the root pom, then of any pom in the reactor;
//   - a dependency with no version takes the reactor's <dependencyManagement> entry for that
//     artifactId; an import-scoped BOM there is itself a coordinate;
//   - a coordinate the reactor itself builds — any pom's own artifactId — is no pin;
//   - a version that does not resolve is reported, not guessed.
type MavenPins struct {
	// Dependencies is every direct qits coordinate, once per artifactId:version:type:classifier —
	// the first pom that names it is the one recorded.
	Dependencies []MavenCoordinate
	// Managed is every qits coordinate a <dependencyManagement> section names, used or not.
	Managed []MavenCoordinate
	// Unresolved is `artifactId (pom)` for each dependency whose version names nothing.
	Unresolved []string
}

// MavenQitsGroup is the group every coordinate this platform releases is in.
const MavenQitsGroup = "eu.wohlben.qits"

// MavenRootPom is the reactor root.
const MavenRootPom = "pom.xml"

var (
	mavenPinsComment    = regexp.MustCompile(`(?s)<!--.*?-->`)
	mavenPinsParent     = regexp.MustCompile(`(?s)<parent>(.*?)</parent>`)
	mavenPinsExclusions = regexp.MustCompile(`(?s)<exclusions>.*?</exclusions>`)
	mavenPinsManagement = regexp.MustCompile(`(?s)<dependencyManagement>(.*?)</dependencyManagement>`)
	mavenPinsDependency = regexp.MustCompile(`(?s)<dependency>(.*?)</dependency>`)
	mavenPinsProperties = regexp.MustCompile(`(?s)<properties>(.*?)</properties>`)
	// mavenPinsProperty is <name>value</name>. Java's pattern closes on a backreference, which RE2
	// has not: the closing name is matched as a group of its own and held to the opening one.
	mavenPinsProperty  = regexp.MustCompile(`<([A-Za-z0-9_.\-]+)>\s*([^<]*?)\s*</([A-Za-z0-9_.\-]+)>`)
	mavenPinsReference = regexp.MustCompile(`\$\{([^}]+)\}`)
	// mavenPinsBody is what follows a project's own coordinates: nothing after it can be one of
	// them.
	mavenPinsBody = regexp.MustCompile(`(?s)<(?:dependencies|dependencyManagement|build|modules|properties|profiles` +
		`|repositories|pluginRepositories|reporting)>.*`)
)

// MavenCoordinate is one pinned coordinate.
type MavenCoordinate struct {
	// ArtifactID is the artifact, in MavenQitsGroup.
	ArtifactID string
	// Version is the resolved version.
	Version string
	// Type is jar unless the pom says otherwise.
	Type string
	// Classifier is empty unless the pom names one.
	Classifier string
	// Scope is compile unless the pom (or its managed entry) says otherwise.
	Scope string
	// Pom is the pom that pins it, relative to the reactor root.
	Pom string
}

// RepositoryPath is where a Maven repository holds it, relative to its root.
func (c MavenCoordinate) RepositoryPath() string {
	extension := "jar"
	if c.Type == "pom" {
		extension = "pom"
	}
	classifier := ""
	if c.Classifier != "" {
		classifier = "-" + c.Classifier
	}
	return strings.ReplaceAll(MavenQitsGroup, ".", "/") + "/" + c.ArtifactID + "/" + c.Version + "/" +
		c.ArtifactID + "-" + c.Version + classifier + "." + extension
}

// GAV is artifactId:version, the short form a refusal names.
func (c MavenCoordinate) GAV() string {
	return c.ArtifactID + ":" + c.Version
}

// MavenPom is one pom of a reactor: its text by its path relative to the reactor root, the root's
// being MavenRootPom.
type MavenPom struct {
	Path string
	Text string
}

// mavenPinsOrderedMap is a string map that remembers its insertion order, as Java's
// LinkedHashMap does.
type mavenPinsOrderedMap struct {
	keys   []string
	values map[string]string
}

func newMavenPinsOrderedMap() *mavenPinsOrderedMap {
	return &mavenPinsOrderedMap{values: map[string]string{}}
}

func (m *mavenPinsOrderedMap) putIfAbsent(key, value string) {
	if _, ok := m.values[key]; !ok {
		m.keys = append(m.keys, key)
		m.values[key] = value
	}
}

func (m *mavenPinsOrderedMap) put(key, value string) {
	if _, ok := m.values[key]; !ok {
		m.keys = append(m.keys, key)
	}
	m.values[key] = value
}

// ReadMavenPins reads a reactor. The order of poms is the order coordinates are reported in.
func ReadMavenPins(poms []MavenPom) MavenPins {
	texts := make([]MavenPom, 0, len(poms))
	for _, pom := range poms {
		texts = append(texts, MavenPom{pom.Path, mavenPinsComment.ReplaceAllString(pom.Text, "")})
	}

	reactor := map[string]bool{}
	ownProperties := map[string]map[string]string{}
	anyProperty := newMavenPinsOrderedMap()
	for _, pom := range texts {
		if pom.Path == MavenRootPom {
			for _, property := range mavenPinsPropertiesOf(pom.Text) {
				anyProperty.put(property[0], property[1])
			}
			break
		}
	}
	for _, pom := range texts {
		own := mavenPinsOwn(pom.Text)
		artifactID := mavenPinsField(own, "artifactId")
		if artifactID != "" {
			reactor[artifactID] = true
		}
		props := map[string]string{}
		for _, property := range mavenPinsPropertiesOf(pom.Text) {
			props[property[0]] = property[1]
		}
		groupID := mavenPinsField(own, "groupId")
		version := mavenPinsField(own, "version")
		if parent := mavenPinsParent.FindStringSubmatch(pom.Text); parent != nil {
			if groupID == "" {
				groupID = mavenPinsField(parent[1], "groupId")
			}
			if version == "" {
				version = mavenPinsField(parent[1], "version")
			}
		}
		props["project.groupId"] = groupID
		props["project.version"] = version
		props["project.artifactId"] = artifactID
		ownProperties[pom.Path] = props
		for _, property := range mavenPinsPropertiesOf(pom.Text) {
			anyProperty.putIfAbsent(property[0], property[1])
		}
	}
	anyValues := anyProperty.values

	// Managed entries first, from every pom, because a module's version-less dependency reads
	// whichever section manages it and a reactor puts that section in its root.
	managedByArtifact := map[string]MavenCoordinate{}
	var managed, imports []MavenCoordinate
	for _, pom := range texts {
		for _, management := range mavenPinsManagement.FindAllStringSubmatch(pom.Text, -1) {
			for _, block := range mavenPinsBlocks(management[1]) {
				coordinate, ok := mavenPinsCoordinate(block, pom.Path, ownProperties[pom.Path],
					anyValues, nil)
				if !ok {
					continue
				}
				if _, seen := managedByArtifact[coordinate.ArtifactID]; !seen {
					managedByArtifact[coordinate.ArtifactID] = coordinate
				}
				managed = append(managed, coordinate)
				if coordinate.Scope == "import" {
					imports = append(imports, coordinate)
				}
			}
		}
	}

	var dependencies []MavenCoordinate
	seen := map[string]bool{}
	add := func(coordinate MavenCoordinate) {
		if key := mavenPinsKey(coordinate); !seen[key] {
			seen[key] = true
			dependencies = append(dependencies, coordinate)
		}
	}
	var unresolved []string
	for _, pom := range texts {
		body := mavenPinsManagement.ReplaceAllString(pom.Text, "")
		for _, block := range mavenPinsBlocks(body) {
			coordinate, ok := mavenPinsCoordinate(block, pom.Path, ownProperties[pom.Path],
				anyValues, managedByArtifact)
			if !ok || reactor[coordinate.ArtifactID] {
				continue
			}
			if coordinate.Version == "" || strings.Contains(coordinate.Version, "${") {
				unresolved = append(unresolved, coordinate.ArtifactID+" ("+pom.Path+")")
				continue
			}
			add(coordinate)
		}
	}
	for _, bom := range imports {
		if !reactor[bom.ArtifactID] && !strings.Contains(bom.Version, "${") {
			add(bom)
		}
	}
	return MavenPins{Dependencies: dependencies, Managed: managed, Unresolved: unresolved}
}

func mavenPinsKey(c MavenCoordinate) string {
	return c.ArtifactID + ":" + c.Version + ":" + c.Type + ":" + c.Classifier
}

// mavenPinsCoordinate is one <dependency> block as a qits coordinate, and false for any other
// group.
func mavenPinsCoordinate(block, path string, own, any map[string]string,
	managed map[string]MavenCoordinate) (MavenCoordinate, bool) {
	groupID := mavenPinsResolve(mavenPinsField(block, "groupId"), own, any)
	if groupID != MavenQitsGroup {
		return MavenCoordinate{}, false
	}
	artifactID := mavenPinsResolve(mavenPinsField(block, "artifactId"), own, any)
	version := mavenPinsResolve(mavenPinsField(block, "version"), own, any)
	scope := mavenPinsField(block, "scope")
	typ := mavenPinsField(block, "type")
	classifier := mavenPinsResolve(mavenPinsField(block, "classifier"), own, any)
	entry, managedEntry := managed[artifactID]
	if version == "" && managedEntry {
		version = entry.Version
	}
	if scope == "" {
		scope = "compile"
		if managedEntry {
			scope = entry.Scope
		}
	}
	if typ == "" {
		typ = "jar"
		if managedEntry {
			typ = entry.Type
		}
	}
	return MavenCoordinate{ArtifactID: artifactID, Version: version, Type: typ,
		Classifier: classifier, Scope: scope, Pom: path}, true
}

// mavenPinsBlocks is the <dependency> blocks of a text, each with its exclusions cut out.
func mavenPinsBlocks(text string) []string {
	var blocks []string
	for _, dependency := range mavenPinsDependency.FindAllStringSubmatch(
		mavenPinsExclusions.ReplaceAllString(text, ""), -1) {
		blocks = append(blocks, dependency[1])
	}
	return blocks
}

// mavenPinsOwn is the project's own head: the text before its first section, its parent block
// cut out.
func mavenPinsOwn(pom string) string {
	head := mavenPinsParent.ReplaceAllString(pom, "")
	if at := mavenPinsBody.FindStringIndex(head); at != nil {
		return head[:at[0]]
	}
	return head
}

// mavenPinsPropertiesOf is every property of a pom's <properties> sections, the first of a name
// kept, in order.
func mavenPinsPropertiesOf(pom string) [][2]string {
	var props [][2]string
	seen := map[string]bool{}
	for _, section := range mavenPinsProperties.FindAllStringSubmatch(pom, -1) {
		for _, property := range mavenPinsProperty.FindAllStringSubmatch(section[1], -1) {
			if property[1] != property[3] || seen[property[1]] {
				continue
			}
			seen[property[1]] = true
			props = append(props, [2]string{property[1], property[2]})
		}
	}
	return props
}

// mavenPinsFieldPatterns is the <name> patterns mavenPinsField has compiled.
var mavenPinsFieldPatterns = map[string]*regexp.Regexp{}

func mavenPinsField(block, name string) string {
	pattern, ok := mavenPinsFieldPatterns[name]
	if !ok {
		pattern = regexp.MustCompile("<" + regexp.QuoteMeta(name) + `>\s*([^<]*?)\s*</` +
			regexp.QuoteMeta(name) + ">")
		mavenPinsFieldPatterns[name] = pattern
	}
	if match := pattern.FindStringSubmatch(block); match != nil {
		return match[1]
	}
	return ""
}

func init() {
	// Compiled up front, so that mavenPinsField never writes the map from two goroutines.
	for _, name := range []string{"artifactId", "groupId", "version", "scope", "type", "classifier"} {
		mavenPinsField("", name)
	}
}

// mavenPinsResolve is every ${x} replaced, own properties first, a few levels deep; the rest left
// as is.
func mavenPinsResolve(value string, own, any map[string]string) string {
	current := value
	for depth := 0; depth < 5 && strings.Contains(current, "${"); depth++ {
		resolved := mavenPinsReference.ReplaceAllStringFunc(current, func(reference string) string {
			name := reference[2 : len(reference)-1]
			if replacement, ok := own[name]; ok {
				return replacement
			}
			if replacement, ok := any[name]; ok {
				return replacement
			}
			return reference
		})
		if resolved == current {
			break
		}
		current = resolved
	}
	return current
}

// --- contract pins ---------------------------------------------------------------------------

// mavenContractPin is <qits.<key>.version> where the key names a contract package —
// <app>-golden-masters or <consumer>-pacts-<provider> — the property every consumer pins one by.
// The artifact is qits-<key>: qits.projects-frontend-pacts-qits-ci-service.version pins
// qits-projects-frontend-pacts-qits-ci-service.
var mavenContractPin = regexp.MustCompile(
	`<qits\.([a-z][a-z0-9-]*?(?:-golden-masters|-pacts-[a-z][a-z0-9-]*))\.version>` +
		`\s*([^<\s]+)\s*</`)

// MavenContractPin is one contract package and the versions some poms pin it at, in reading
// order.
type MavenContractPin struct {
	ArtifactID string
	Versions   []string
}

// MavenContractPins is every contract package some poms pin, as artifactId -> versions in reading
// order: the qits.*.version properties of the texts, then the resolved coordinates of the given
// reactors that are contracts. A pin that is no released version is passed by: nothing can pack
// it. An empty text stands for a pom that is not there (Java's null).
func MavenContractPins(poms []string, reactors []MavenPins) []MavenContractPin {
	var pins []MavenContractPin
	index := map[string]int{}
	add := func(artifactID, version string) {
		if version == "" || strings.Contains(version, "$") || strings.HasSuffix(version, "-SNAPSHOT") {
			return
		}
		at, ok := index[artifactID]
		if !ok {
			at = len(pins)
			index[artifactID] = at
			pins = append(pins, MavenContractPin{ArtifactID: artifactID})
		}
		for _, known := range pins[at].Versions {
			if known == version {
				return
			}
		}
		pins[at].Versions = append(pins[at].Versions, version)
	}
	for _, pom := range poms {
		if pom == "" {
			continue
		}
		for _, pin := range mavenContractPin.FindAllStringSubmatch(mavenPinsComment.ReplaceAllString(pom, ""), -1) {
			add("qits-"+pin[1], pin[2])
		}
	}
	for _, reactor := range reactors {
		all := append(append([]MavenCoordinate(nil), reactor.Dependencies...), reactor.Managed...)
		for _, coordinate := range all {
			_, golden := model.GoldenMastersApp(coordinate.ArtifactID)
			_, _, pact := MavenPactParties(coordinate.ArtifactID)
			if golden || pact {
				add(coordinate.ArtifactID, coordinate.Version)
			}
		}
	}
	return pins
}

// MavenContractVersions is the versions MavenContractPins names for one artifact, nil for none.
func MavenContractVersions(pins []MavenContractPin, artifactID string) []string {
	for _, pin := range pins {
		if pin.ArtifactID == artifactID {
			return pin.Versions
		}
	}
	return nil
}

// MavenGoldenMastersApp is qits-<app>-golden-masters → <app>, and false for anything else:
// model.GoldenMastersApp, the rule both coordinate grammars share.
func MavenGoldenMastersApp(artifactID string) (string, bool) {
	return model.GoldenMastersApp(artifactID)
}

// MavenPactParties is <consumer repository>-pacts-<provider repository> → both repository names,
// and false. The consumer half is the repository the pact package's release ran for, so it is
// whatever precedes the FIRST -pacts-.
func MavenPactParties(artifactID string) (consumer, provider string, ok bool) {
	at := strings.Index(artifactID, "-pacts-")
	if at <= 0 || at+len("-pacts-") >= len(artifactID) {
		return "", "", false
	}
	return artifactID[:at], artifactID[at+len("-pacts-"):], true
}
