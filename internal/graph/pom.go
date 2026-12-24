package graph

import "strings"

// The PomParser reads the direct pins of one pom.xml.
//
// Three places a version is written and all three are read: dependencies, dependencyManagement
// and parent. A repository that pins a version once in dependencyManagement and uses it in three
// modules has ONE line to edit, and that line is what this records.
//
// Expressions are resolved in the groupId and the artifactId too, not only the version. That is
// not a refinement: the platform's first live scan died on ${project.groupId} reaching a URL
// builder verbatim, because only the version was ever expanded. Every reactor pom on the platform
// writes its own modules that way.
//
// Maven's built-in coordinates are known here — project.groupId, project.version,
// project.artifactId, their project.parent.* siblings and the deprecated pom.* and bare
// spellings — resolved from the pom's own coordinates, with a module that declares no groupId or
// version inheriting its parent's, which is maven's own rule.
//
// A property reference is resolved and REMEMBERED, not merely expanded. The pin's location
// becomes property:<name> rather than the dependency element, because that is the line a bump
// has to change — rewriting the dependency's own version element would replace an expression
// with a literal and quietly take the artifact off the shared property. A BUILT-IN is never such
// a location: there is no line anywhere that holds ${project.version}.
//
// Properties are looked up in this pom first, then in the ROOT pom. That is the reactor's own
// rule for a module whose parent is the root, which is the shape every repository here has.
//
// A dependency with no version of its own is NOT a pin. It takes one from a BOM, so there is no
// line here to edit; recording it would put an entry in the inventory that nothing could ever
// bump.

// maxExpansions is how many times a value is re-expanded. A property may name a property; eight
// is far past any real pom and it is what stops a pair that name each other.
const maxExpansions = 8

// ParsePom is the pins of one pom.
//
// manifestPath is the pom's repository-relative path, recorded on every pin. rootProperties is
// the root pom's DECLARED properties, for a module that inherits one; for the root itself pass an
// empty map — its own properties are read here anyway. rootManifestPath is where those inherited
// properties are SET. A pin whose version comes from a root property is recorded against the ROOT
// pom, not against the module that uses it: the line a bump edits is the property, and the
// property is up there. Recording the module would send the step to a file that does not contain
// the value.
func ParsePom(manifestPath, content string, rootProperties map[string]string, rootManifestPath string) []ParsedPin {
	project := XmlRoot(content)
	if project == nil {
		return nil
	}
	ownDeclared := pomPropertiesOf(project)

	// DECLARED first, BUILT-INS last and separate. The split is what keeps `property:` locations
	// honest: a value that came from ${project.version} has no line, so it must not be reported
	// as one, and the editedFile decision must not read a built-in as "the root pom declared it".
	declared := map[string]string{}
	for key, value := range rootProperties {
		declared[key] = value
	}
	for key, value := range ownDeclared {
		declared[key] = value
	}
	builtins := pomBuiltins(project)
	all := map[string]string{}
	for key, value := range declared {
		all[key] = value
	}
	for key, value := range builtins {
		all[key] = value
	}
	context := pomContext{manifestPath, rootManifestPath, ownDeclared, declared, builtins, all}

	var pins []ParsedPin
	if parent := project.Child("parent"); parent != nil {
		if pin, ok := context.pin(parent, "parent"); ok {
			pins = append(pins, pin)
		}
	}
	for _, dependency := range pomDependencies(project) {
		if pin, ok := context.pin(dependency, "dependency"); ok {
			pins = append(pins, pin)
		}
	}
	if management := project.Child("dependencyManagement"); management != nil {
		for _, dependency := range pomDependencies(management) {
			if pin, ok := context.pin(dependency, "dependency"); ok {
				pins = append(pins, pin)
			}
		}
	}
	return dedupePomPins(pins)
}

// PomProperties is the properties block of one pom, as written.
func PomProperties(content string) map[string]string {
	project := XmlRoot(content)
	if project == nil {
		return map[string]string{}
	}
	return pomPropertiesOf(project)
}

func pomPropertiesOf(project *XmlElement) map[string]string {
	properties := map[string]string{}
	block := project.Child("properties")
	if block == nil {
		return properties
	}
	for _, node := range block.Elements() {
		properties[node.Name] = javaTrim(node.Text())
	}
	return properties
}

// pomBuiltins is maven's built-in coordinate expressions, from this pom's own coordinates.
//
// All the spellings, because poms in the wild carry all of them: the current project.*, the
// long-deprecated pom.*, and the bare version / groupId / artifactId that maven still resolves. A
// pom that writes one this does not know leaves its pin UNRESOLVED, which is visible, rather than
// turning into a URL.
func pomBuiltins(project *XmlElement) map[string]string {
	parent := project.Child("parent")
	var parentGroupID, parentArtifactID, parentVersion string
	if parent != nil {
		parentGroupID = trimmedChild(parent, "groupId")
		parentArtifactID = trimmedChild(parent, "artifactId")
		parentVersion = trimmedChild(parent, "version")
	}

	// A module that declares neither inherits both — maven's rule, and the shape of every
	// reactor module on this platform.
	groupID := or(trimmedChild(project, "groupId"), parentGroupID)
	artifactID := trimmedChild(project, "artifactId")
	version := or(trimmedChild(project, "version"), parentVersion)

	builtins := map[string]string{}
	put := func(key, value string) {
		if !isBlank(value) {
			builtins[key] = value
		}
	}
	for _, prefix := range []string{"", "project.", "pom."} {
		put(prefix+"groupId", groupID)
		put(prefix+"artifactId", artifactID)
		put(prefix+"version", version)
		put(prefix+"parent.groupId", parentGroupID)
		put(prefix+"parent.artifactId", parentArtifactID)
		put(prefix+"parent.version", parentVersion)
	}
	return builtins
}

// PomCoordinate is one pom's own groupId:artifactId, with a module's inherited groupId filled in;
// false when it names none.
//
// It is what ReadManifests builds the reactor's membership from: a dependency on a coordinate in
// that set is this repository depending on itself.
func PomCoordinate(content string) (string, bool) {
	project := XmlRoot(content)
	if project == nil {
		return "", false
	}
	builtins := pomBuiltins(project)
	groupID, hasGroup := builtins["project.groupId"]
	artifactID, hasArtifact := builtins["project.artifactId"]
	if !hasGroup || !hasArtifact {
		return "", false
	}
	return groupID + ":" + artifactID, true
}

// PomModules is the module directories a reactor pom names.
func PomModules(content string) []string {
	project := XmlRoot(content)
	if project == nil {
		return nil
	}
	block := project.Child("modules")
	if block == nil {
		return nil
	}
	var modules []string
	for _, module := range block.Children("module") {
		if value := javaTrim(module.Text()); value != "" {
			modules = append(modules, value)
		}
	}
	return modules
}

type pomContext struct {
	manifestPath     string
	rootManifestPath string
	ownDeclared      map[string]string
	declared         map[string]string
	builtins         map[string]string
	all              map[string]string
}

func (c pomContext) pin(element *XmlElement, kind string) (ParsedPin, bool) {
	rawGroupID := trimmedChild(element, "groupId")
	rawArtifactID := trimmedChild(element, "artifactId")
	rawVersion := trimmedChild(element, "version")
	if rawGroupID == "" || rawArtifactID == "" || rawVersion == "" {
		return ParsedPin{}, false
	}
	groupID := expandPom(rawGroupID, c.all)
	artifactID := expandPom(rawArtifactID, c.all)
	version := expandPom(rawVersion, c.all)
	if isBlank(version) {
		return ParsedPin{}, false
	}

	// A version taken from one of maven's own coordinates moves with this repository's release
	// train. It is a real dependency and it is recorded, but there is no line to bump. The other
	// half of that test — is this g:a a module of this reactor — needs the whole reactor, so it
	// is ReadManifests', applied afterwards.
	reactorOwn := false
	for _, name := range referencedNames(rawVersion) {
		_, isDeclared := c.declared[name]
		_, isBuiltin := c.builtins[name]
		if !isDeclared && isBuiltin {
			reactorOwn = true
			break
		}
	}

	property := declaredPropertyName(rawVersion, c.declared)
	location := kind + ":" + groupID + ":" + artifactID
	if property != "" {
		location = "property:" + property
	}
	// Where the LINE is, which is not always where the dependency is: a property this pom does
	// not declare came from the root, and that is the file the step has to edit.
	editedFile := c.manifestPath
	if _, own := c.ownDeclared[property]; property != "" && !own {
		editedFile = c.rootManifestPath
	}
	return ParsedPin{Ecosystem: Maven, ManifestPath: editedFile, Name: groupID + ":" + artifactID,
		Version: version, Location: location, ReactorOwn: reactorOwn}, true
}

// declaredPropertyName is the DECLARED property a whole value names, or empty.
//
// Empty for a literal, and empty for a built-in: property:project.version would send the bump
// step looking for a line that exists in no file.
func declaredPropertyName(value string, declared map[string]string) string {
	name, ok := propertyName(value)
	if !ok {
		return ""
	}
	if _, isDeclared := declared[name]; !isDeclared {
		return ""
	}
	return name
}

// propertyName is a property reference to its name, false when the value is not exactly one
// reference.
func propertyName(value string) (string, bool) {
	trimmed := javaTrim(value)
	if strings.HasPrefix(trimmed, "${") && strings.HasSuffix(trimmed, "}") &&
		strings.IndexByte(trimmed, '}') == len(trimmed)-1 && len(trimmed) > 3 {
		return trimmed[2 : len(trimmed)-1], true
	}
	return "", false
}

// expandPom substitutes every expression a map can answer, leaving the rest as it was written.
//
// Anything left is left VISIBLE. An unresolvable expression is not dropped and not guessed at:
// the pin carries it, MaintenanceConfig reads it as UNRESOLVED, and nothing asks a registry about
// it. That is the whole of the fix for the scan that died building
// .../central/${project/groupId}/... — a value that never became a version must never become a
// URL either.
func expandPom(value string, properties map[string]string) string {
	if !strings.Contains(value, "${") {
		return javaTrim(value)
	}
	current := javaTrim(value)
	for pass := 0; pass < maxExpansions && strings.Contains(current, "${"); pass++ {
		var out strings.Builder
		changed := false
		index := 0
		for index < len(current) {
			start := indexFrom(current, "${", index)
			if start < 0 {
				out.WriteString(current[index:])
				break
			}
			end := indexFrom(current, "}", start+2)
			if end < 0 {
				out.WriteString(current[index:])
				break
			}
			out.WriteString(current[index:start])
			name := current[start+2 : end]
			replacement, ok := properties[name]
			// A property whose value names itself is a pom's own loop, not something to unroll.
			if !ok || strings.Contains(replacement, "${"+name+"}") {
				out.WriteString(current[start : end+1])
			} else {
				out.WriteString(replacement)
				changed = true
			}
			index = end + 1
		}
		current = out.String()
		if !changed {
			break
		}
	}
	return javaTrim(current)
}

// referencedNames is every name a value refers to, in order, whether or not anything can answer
// it.
func referencedNames(value string) []string {
	var names []string
	seen := map[string]bool{}
	index := 0
	for {
		start := indexFrom(value, "${", index)
		if start < 0 {
			return names
		}
		end := indexFrom(value, "}", start+2)
		if end < 0 {
			return names
		}
		if name := value[start+2 : end]; !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
		index = end + 1
	}
}

func pomDependencies(parent *XmlElement) []*XmlElement {
	block := parent.Child("dependencies")
	if block == nil {
		return nil
	}
	return block.Children("dependency")
}

func or(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

// trimmedChild is a direct child's trimmed text, empty when there is none or it is blank.
func trimmedChild(parent *XmlElement, name string) string {
	text, ok := parent.ChildText(name)
	if !ok {
		return ""
	}
	return javaTrim(text)
}

// indexFrom is String.indexOf(needle, from): -1 when absent.
func indexFrom(s, needle string, from int) int {
	if from > len(s) {
		return -1
	}
	at := strings.Index(s[from:], needle)
	if at < 0 {
		return -1
	}
	return from + at
}

// dedupePomPins is one row per (name, location).
//
// A pom that names an artifact in both dependencies and dependencyManagement through the same
// property has one line to edit; two rows would become two identical entries in a bump payload
// and two identical lines in a commit message.
func dedupePomPins(pins []ParsedPin) []ParsedPin {
	seen := map[string]bool{}
	var out []ParsedPin
	for _, pin := range pins {
		key := pin.Name + " " + pin.Location
		if !seen[key] {
			seen[key] = true
			out = append(out, pin)
		}
	}
	return out
}
