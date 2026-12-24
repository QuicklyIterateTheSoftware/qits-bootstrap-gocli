package platform

import (
	"reflect"
	"slices"
	"testing"
)

// What a reactor's poms pin, read the way Maven would resolve it — the list a seed image build
// asks the file repository for (qits-889). The poms here are cut to the shapes this platform's own
// poms are written in: properties in the root, management in the root, the pins in a module.

const mavenPinsTestRoot = `<project>
  <modelVersion>4.0.0</modelVersion>
  <groupId>eu.wohlben</groupId>
  <artifactId>qits</artifactId>
  <version>2026.1030.124126</version>
  <modules><module>ci</module><module>service</module></modules>
  <properties>
    <qits.eventstream.version>2026.1027.101950</qits.eventstream.version>
    <qits.idp-golden-masters.version>2026.1027.165632</qits.idp-golden-masters.version>
    <qits.ci-frontend-pacts-qits-ci-service.version>2026.1021.191659</qits.ci-frontend-pacts-qits-ci-service.version>
    <!-- <qits.commented-golden-masters.version>1</qits.commented-golden-masters.version> -->
  </properties>
  <dependencyManagement>
    <dependencies>
      <dependency>
        <groupId>${project.groupId}.qits</groupId>
        <artifactId>qits-eventstream</artifactId>
        <version>${qits.eventstream.version}</version>
      </dependency>
      <dependency>
        <groupId>eu.wohlben.qits</groupId>
        <artifactId>qits-idp-golden-masters</artifactId>
        <version>${qits.idp-golden-masters.version}</version>
        <scope>test</scope>
      </dependency>
      <dependency>
        <groupId>eu.wohlben.qits</groupId>
        <artifactId>qits-unused-golden-masters</artifactId>
        <version>2026.1001.1</version>
      </dependency>
      <dependency>
        <groupId>eu.wohlben.qits</groupId>
        <artifactId>qits-bom</artifactId>
        <version>2026.1001.2</version>
        <type>pom</type>
        <scope>import</scope>
      </dependency>
      <dependency>
        <groupId>io.quarkus</groupId>
        <artifactId>quarkus-bom</artifactId>
        <version>3.30.0</version>
      </dependency>
    </dependencies>
  </dependencyManagement>
</project>
`

const mavenPinsTestCI = `<project>
  <parent>
    <groupId>eu.wohlben</groupId>
    <artifactId>qits</artifactId>
    <version>2026.1030.124126</version>
  </parent>
  <groupId>eu.wohlben.qits</groupId>
  <artifactId>qits-ci</artifactId>
  <properties>
    <local.version>7</local.version>
  </properties>
  <dependencies>
    <dependency>
      <groupId>${project.groupId}</groupId>
      <artifactId>qits-eventstream</artifactId>
    </dependency>
    <dependency>
      <groupId>eu.wohlben.qits</groupId>
      <artifactId>qits-local</artifactId>
      <version>${local.version}</version>
      <classifier>runner</classifier>
      <exclusions>
        <exclusion>
          <groupId>eu.wohlben.qits</groupId>
          <artifactId>qits-excluded</artifactId>
        </exclusion>
      </exclusions>
    </dependency>
  </dependencies>
</project>
`

const mavenPinsTestService = `<project>
  <parent>
    <groupId>eu.wohlben</groupId>
    <artifactId>qits</artifactId>
    <version>2026.1030.124126</version>
  </parent>
  <groupId>eu.wohlben.qits</groupId>
  <artifactId>qits-ci-service</artifactId>
  <dependencies>
    <dependency>
      <groupId>eu.wohlben.qits</groupId>
      <artifactId>qits-ci</artifactId>
      <version>${project.version}</version>
    </dependency>
    <dependency>
      <groupId>eu.wohlben.qits</groupId>
      <artifactId>qits-idp-golden-masters</artifactId>
    </dependency>
    <dependency>
      <groupId>eu.wohlben.qits</groupId>
      <artifactId>qits-ci-frontend-pacts-qits-ci-service</artifactId>
      <version>${qits.ci-frontend-pacts-qits-ci-service.version}</version>
      <scope>test</scope>
    </dependency>
    <dependency>
      <groupId>eu.wohlben.qits</groupId>
      <artifactId>qits-nobody-knows</artifactId>
      <version>${qits.nobody.version}</version>
    </dependency>
    <dependency>
      <groupId>org.junit.jupiter</groupId>
      <artifactId>junit-jupiter</artifactId>
      <scope>test</scope>
    </dependency>
  </dependencies>
</project>
`

func mavenPinsTestReactor() MavenPins {
	return ReadMavenPins([]MavenPom{
		{"pom.xml", mavenPinsTestRoot},
		{"ci/pom.xml", mavenPinsTestCI},
		{"service/pom.xml", mavenPinsTestService},
	})
}

// Every qits coordinate, every scope, its version resolved — through the module's own
// properties, then the root's, and through the root's management where a module names no
// version; ${project.groupId} is the pom's own group. The reactor's own modules are no pins, an
// exclusion is no dependency, and a third-party coordinate is not this reader's.
func TestMavenPinsEveryQitsCoordinateIsReadWithItsVersionResolved(t *testing.T) {
	pins := mavenPinsTestReactor()

	var gavs, artifacts []string
	for _, c := range pins.Dependencies {
		gavs = append(gavs, c.GAV())
		artifacts = append(artifacts, c.ArtifactID)
	}
	want := []string{
		"qits-eventstream:2026.1027.101950",
		"qits-local:7",
		"qits-idp-golden-masters:2026.1027.165632",
		"qits-ci-frontend-pacts-qits-ci-service:2026.1021.191659",
		// The import-scoped BOM is resolved whether a module names it or not.
		"qits-bom:2026.1001.2",
	}
	if !reflect.DeepEqual(gavs, want) {
		t.Fatalf("dependencies = %v, want %v", gavs, want)
	}
	for _, absent := range []string{"qits-ci", "qits-excluded", "junit-jupiter", "quarkus-bom",
		"qits-unused-golden-masters"} {
		if slices.Contains(artifacts, absent) {
			t.Errorf("%s is no pin", absent)
		}
	}
	// The scope a module leaves out is the managed entry's.
	for _, c := range pins.Dependencies {
		if c.ArtifactID == "qits-idp-golden-masters" && (c.Scope != "test" || c.Pom != "service/pom.xml") {
			t.Errorf("idp golden masters = %+v", c)
		}
	}
	// What nothing resolves is said, not guessed.
	if want := []string{"qits-nobody-knows (service/pom.xml)"}; !reflect.DeepEqual(pins.Unresolved, want) {
		t.Errorf("unresolved = %v, want %v", pins.Unresolved, want)
	}
}

// Where a Maven repository holds each: a classifier in the file name, a BOM as its pom.
func TestMavenPinsACoordinateKnowsItsPathInTheRepository(t *testing.T) {
	var paths []string
	for _, c := range mavenPinsTestReactor().Dependencies {
		paths = append(paths, c.RepositoryPath())
	}
	for _, want := range []string{
		"eu/wohlben/qits/qits-eventstream/2026.1027.101950/qits-eventstream-2026.1027.101950.jar",
		"eu/wohlben/qits/qits-local/7/qits-local-7-runner.jar",
		"eu/wohlben/qits/qits-bom/2026.1001.2/qits-bom-2026.1001.2.pom",
	} {
		if !slices.Contains(paths, want) {
			t.Errorf("no %s in %v", want, paths)
		}
	}
}

// The contract pins, both ways: the qits.<key>.version properties of a pom text — how a root pom
// at a tag is read — and the coordinates of a reactor, managed ones included. A comment is no
// pin, and neither is a version nothing can pack.
func TestMavenPinsContractPinsAreTheGoldenMastersAndThePactsAnyPomNames(t *testing.T) {
	pins := MavenContractPins([]string{
		mavenPinsTestRoot, "",
		"<qits.idp-golden-masters.version>2026.1021.194347</qits.idp-golden-masters.version>" +
			"<qits.ci-golden-masters.version>${revision}</qits.ci-golden-masters.version>" +
			"<qits.eventstream.version>2026.1027.101950</qits.eventstream.version>" +
			"<qits.bootstrap-cli-pacts-qits-ci-service.version>\n 2026.1023.225504\n" +
			"</qits.bootstrap-cli-pacts-qits-ci-service.version>",
	}, []MavenPins{mavenPinsTestReactor()})

	var keys []string
	for _, pin := range pins {
		keys = append(keys, pin.ArtifactID)
	}
	slices.Sort(keys)
	want := []string{"qits-bootstrap-cli-pacts-qits-ci-service", "qits-ci-frontend-pacts-qits-ci-service",
		"qits-idp-golden-masters", "qits-unused-golden-masters"}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("keys = %v, want %v", keys, want)
	}
	if got := MavenContractVersions(pins, "qits-idp-golden-masters"); !reflect.DeepEqual(got,
		[]string{"2026.1027.165632", "2026.1021.194347"}) {
		t.Errorf("idp golden masters = %v", got)
	}
	if got := MavenContractVersions(pins, "qits-bootstrap-cli-pacts-qits-ci-service"); !reflect.DeepEqual(got,
		[]string{"2026.1023.225504"}) {
		t.Errorf("bootstrap-cli pacts = %v", got)
	}
}

// The two coordinate grammars of CiContracts.coordinate, read back.
func TestMavenPinsAContractCoordinateNamesItsSource(t *testing.T) {
	if app, ok := MavenGoldenMastersApp("qits-projects-daemon-golden-masters"); !ok || app != "projects-daemon" {
		t.Errorf("golden masters app = %q %v", app, ok)
	}
	if _, ok := MavenGoldenMastersApp("qits-eventstream"); ok {
		t.Error("qits-eventstream is no golden-masters package")
	}
	for _, c := range []struct{ id, consumer, provider string }{
		{"qits-ci-frontend-pacts-qits-edge-service", "qits-ci-frontend", "qits-edge-service"},
		{"qits-maintenance-service-pacts-qits-mirror-service", "qits-maintenance-service", "qits-mirror-service"},
	} {
		consumer, provider, ok := MavenPactParties(c.id)
		if !ok || consumer != c.consumer || provider != c.provider {
			t.Errorf("%s = %q %q %v", c.id, consumer, provider, ok)
		}
	}
	for _, none := range []string{"qits-idp-golden-masters", "qits-x-pacts-"} {
		if _, _, ok := MavenPactParties(none); ok {
			t.Errorf("%s names no pact parties", none)
		}
	}
}
