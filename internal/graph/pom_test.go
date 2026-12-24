package graph

import (
	"reflect"
	"testing"
)

// What a pom is read for: the version, and WHERE it is set.
//
// The location is the half that matters most — the bump step edits by it, so a wrong one is a
// wrong edit in somebody else's repository. Ported from qits-bootstrap-javalib's PomParserTest.

const pomRoot = `<project>
  <groupId>eu.wohlben.qits</groupId>
  <artifactId>example</artifactId>
  <version>2026.821.1</version>
  <properties>
    <qits.eventstream.version>2026.811.1</qits.eventstream.version>
    <quarkus.platform.version>3.34.6</quarkus.platform.version>
  </properties>
  <modules>
    <module>domain</module>
    <module>service</module>
  </modules>
  <dependencyManagement>
    <dependencies>
      <dependency>
        <groupId>io.quarkus.platform</groupId>
        <artifactId>quarkus-bom</artifactId>
        <version>${quarkus.platform.version}</version>
      </dependency>
    </dependencies>
  </dependencyManagement>
  <dependencies>
    <dependency>
      <groupId>eu.wohlben.qits</groupId>
      <artifactId>qits-eventstream</artifactId>
      <version>${qits.eventstream.version}</version>
    </dependency>
    <dependency>
      <groupId>org.apache.maven</groupId>
      <artifactId>maven-artifact</artifactId>
      <version>3.9.12</version>
    </dependency>
    <dependency>
      <groupId>io.quarkus</groupId>
      <artifactId>quarkus-arc</artifactId>
    </dependency>
  </dependencies>
</project>
`

func findPin(pins []ParsedPin, name string) (ParsedPin, bool) {
	for _, pin := range pins {
		if pin.Name == name {
			return pin, true
		}
	}
	return ParsedPin{}, false
}

func TestPomParserFindsWhereEachVersionIsSet(t *testing.T) {
	cases := []struct {
		name         string
		manifestPath string
		pom          string
		inherited    map[string]string
		pin          string
		version      string
		location     string
		editedFile   string
		reactorOwn   bool
		unresolved   bool
	}{
		{name: "a property becomes the pin's location rather than the dependency element",
			manifestPath: "pom.xml", pom: pomRoot, pin: "eu.wohlben.qits:qits-eventstream",
			version: "2026.811.1", location: "property:qits.eventstream.version", editedFile: "pom.xml"},
		{name: "a literal version is located at its dependency",
			manifestPath: "pom.xml", pom: pomRoot, pin: "org.apache.maven:maven-artifact",
			version: "3.9.12", location: "dependency:org.apache.maven:maven-artifact", editedFile: "pom.xml"},
		{name: "dependencyManagement is read too",
			manifestPath: "pom.xml", pom: pomRoot, pin: "io.quarkus.platform:quarkus-bom",
			version: "3.34.6", location: "property:quarkus.platform.version", editedFile: "pom.xml"},
		{name: "the parent is a pin with its own location",
			manifestPath: "service/pom.xml", pom: `<project>
  <parent>
    <groupId>eu.wohlben.qits</groupId>
    <artifactId>example</artifactId>
    <version>2026.821.1</version>
  </parent>
  <artifactId>service</artifactId>
</project>
`, pin: "eu.wohlben.qits:example", version: "2026.821.1",
			location: "parent:eu.wohlben.qits:example", editedFile: "service/pom.xml"},
		// The line the bump step edits is the property, and the property is in the root pom.
		// Recording the module would send the step to a file that does not hold the value.
		{name: "a module resolving a root property is recorded against the root pom",
			manifestPath: "service/pom.xml", inherited: PomProperties(pomRoot), pom: `<project>
  <artifactId>service</artifactId>
  <dependencies>
    <dependency>
      <groupId>eu.wohlben.qits</groupId>
      <artifactId>qits-eventstream</artifactId>
      <version>${qits.eventstream.version}</version>
    </dependency>
  </dependencies>
</project>
`, pin: "eu.wohlben.qits:qits-eventstream", version: "2026.811.1",
			location: "property:qits.eventstream.version", editedFile: "pom.xml"},
		// It is visible on the repository page, and PinKind reads it as UNRESOLVED so that
		// nothing is ever asked of a registry about it. Dropping it would hide what a repository
		// actually wrote.
		{name: "an unresolvable expression is RECORDED rather than dropped or guessed at",
			manifestPath: "service/pom.xml", pom: `<project>
  <artifactId>service</artifactId>
  <dependencies>
    <dependency>
      <groupId>x</groupId><artifactId>y</artifactId><version>${nobody.set.this}</version>
    </dependency>
  </dependencies>
</project>
`, pin: "x:y", version: "${nobody.set.this}", location: "dependency:x:y",
			editedFile: "service/pom.xml", unresolved: true},
		// THE POM THAT KILLED THE FIRST LIVE SCAN. Every reactor on the platform writes its own
		// modules this way, and before the built-ins were resolved the groupId reached a URL
		// builder verbatim: .../central/${project/groupId}/qits-artifacts-artifacts/maven-metadata.xml.
		// The version came from the pom's own coordinates, so there is no line to bump and no
		// `property:` location to send a step to.
		{name: "the reactor's own module resolves from the built-in coordinates and is never bumpable",
			manifestPath: "pom.xml", pom: `<project>
  <groupId>eu.wohlben.qits</groupId>
  <artifactId>qits-artifacts</artifactId>
  <version>2026.821.1</version>
  <dependencies>
    <dependency>
      <groupId>${project.groupId}</groupId>
      <artifactId>qits-artifacts-artifacts</artifactId>
      <version>${project.version}</version>
    </dependency>
  </dependencies>
</project>
`, pin: "eu.wohlben.qits:qits-artifacts-artifacts", version: "2026.821.1",
			location: "dependency:eu.wohlben.qits:qits-artifacts-artifacts", editedFile: "pom.xml", reactorOwn: true},
		{name: "a module with no coordinates of its own inherits the parent's for the built-ins",
			manifestPath: "service/pom.xml", pom: `<project>
  <parent>
    <groupId>eu.wohlben.qits</groupId>
    <artifactId>qits-ci</artifactId>
    <version>2026.821.1</version>
  </parent>
  <artifactId>qits-ci-service</artifactId>
  <dependencies>
    <dependency>
      <groupId>${project.groupId}</groupId>
      <artifactId>qits-ci-domain</artifactId>
      <version>${project.version}</version>
    </dependency>
  </dependencies>
</project>
`, pin: "eu.wohlben.qits:qits-ci-domain", version: "2026.821.1",
			location: "dependency:eu.wohlben.qits:qits-ci-domain", editedFile: "service/pom.xml", reactorOwn: true},
		// io.quarkus.platform:quarkus-bom, written as two properties and a third for the version
		// — the shape every qits pom uses for the BOM import. The version IS a declared property,
		// so it keeps its editable location.
		{name: "an expression in the groupId and the artifactId is resolved from properties too",
			manifestPath: "pom.xml", pom: `<project>
  <groupId>eu.wohlben.qits</groupId>
  <artifactId>example</artifactId>
  <version>1</version>
  <properties>
    <quarkus.platform.group-id>io.quarkus.platform</quarkus.platform.group-id>
    <quarkus.platform.artifact-id>quarkus-bom</quarkus.platform.artifact-id>
    <quarkus.platform.version>3.34.6</quarkus.platform.version>
  </properties>
  <dependencyManagement>
    <dependencies>
      <dependency>
        <groupId>${quarkus.platform.group-id}</groupId>
        <artifactId>${quarkus.platform.artifact-id}</artifactId>
        <version>${quarkus.platform.version}</version>
      </dependency>
    </dependencies>
  </dependencyManagement>
</project>
`, pin: "io.quarkus.platform:quarkus-bom", version: "3.34.6",
			location: "property:quarkus.platform.version", editedFile: "pom.xml"},
		{name: "the deprecated spellings resolve too",
			manifestPath: "pom.xml", pom: `<project>
  <groupId>eu.wohlben.qits</groupId>
  <artifactId>legacy</artifactId>
  <version>9.9.9</version>
  <dependencies>
    <dependency>
      <groupId>${pom.groupId}</groupId><artifactId>a</artifactId><version>${version}</version>
    </dependency>
  </dependencies>
</project>
`, pin: "eu.wohlben.qits:a", version: "9.9.9", location: "dependency:eu.wohlben.qits:a",
			editedFile: "pom.xml", reactorOwn: true},
		{name: "a property that names itself is left alone rather than unrolled",
			manifestPath: "pom.xml", pom: `<project>
  <artifactId>loop</artifactId>
  <properties><a.version>${a.version}</a.version></properties>
  <dependencies>
    <dependency><groupId>g</groupId><artifactId>a</artifactId><version>${a.version}</version></dependency>
  </dependencies>
</project>
`, pin: "g:a", version: "${a.version}", location: "property:a.version", editedFile: "pom.xml",
			unresolved: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			inherited := c.inherited
			if inherited == nil {
				inherited = map[string]string{}
			}
			pin, ok := findPin(ParsePom(c.manifestPath, c.pom, inherited, "pom.xml"), c.pin)
			if !ok {
				t.Fatalf("no pin %s", c.pin)
			}
			want := ParsedPin{Ecosystem: Maven, ManifestPath: c.editedFile, Name: c.pin, Version: c.version,
				Location: c.location, ReactorOwn: c.reactorOwn}
			if pin != want {
				t.Errorf("want %+v, got %+v", want, pin)
			}
			if pin.Unresolved() != c.unresolved {
				t.Errorf("unresolved: want %v", c.unresolved)
			}
		})
	}
}

func TestPomParserADependencyWithNoVersionIsNotAPinBecauseThereIsNoLineToEdit(t *testing.T) {
	if _, ok := findPin(ParsePom("pom.xml", pomRoot, map[string]string{}, "pom.xml"), "io.quarkus:quarkus-arc"); ok {
		t.Error("a versionless dependency became a pin")
	}
}

func TestPomParserTheReactorModulesAreTheOnesTheRootNames(t *testing.T) {
	if got := PomModules(pomRoot); !reflect.DeepEqual([]string{"domain", "service"}, got) {
		t.Errorf("got %v", got)
	}
}

func TestPomParserADocumentThatDoesNotParseYieldsNoPins(t *testing.T) {
	if pins := ParsePom("pom.xml", "<project", map[string]string{}, "pom.xml"); len(pins) != 0 {
		t.Errorf("got %v", pins)
	}
}
