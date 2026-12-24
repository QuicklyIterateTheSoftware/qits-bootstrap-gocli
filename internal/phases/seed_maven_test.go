package phases

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// The cases of SeedPhasesTest for the maven seed, the seed images, the coordinate preflight, the
// release tools, who already serves, and the foundation's small helpers.

// seedImgCliPin is SeedPhases.CLI_PIN, which the protocolPin cases name.
const seedImgCliPin = "qits.platform-access-cli-binary.version"

// seedImgLinesStarting is the lines of text that start with prefix.
func seedImgLinesStarting(text, prefix string) []string {
	var lines []string
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if strings.HasPrefix(line, prefix) {
			lines = append(lines, line)
		}
	}
	return lines
}

// seedImgSubsequence is whether want appears in got in order, not necessarily adjacent.
func seedImgSubsequence(got, want []string) bool {
	i := 0
	for _, line := range got {
		if i < len(want) && line == want[i] {
			i++
		}
	}
	return i == len(want)
}

// TestSeedTheSeedLibrariesAreEveryJarASeedImageResolves is theSeedLibrariesAreEveryJarASeedImageResolves.
func TestSeedTheSeedLibrariesAreEveryJarASeedImageResolves(t *testing.T) {
	if strings.Join(SeedSeedLibraries, ",") != "integrations-quarkus" {
		t.Fatalf("SeedSeedLibraries = %v", SeedSeedLibraries)
	}
	// qits-4978: no pom resolves either any more, and their repositories are retired.
	// qits-4295: the docker driver went with the Java bootstrap, its only consumer.
	// qits-4264: the container orchestrator's client is not seeded; the service is retired.
	// qits-3182: qits-githost-events is not seeded; no consumer pins it.
	for _, absent := range []string{"eventstream", "userflows", "containers", "containers-driver", "githost",
		"blobstore", "registries", "coding-agents"} {
		if seedContains(SeedSeedLibraries, absent) {
			t.Errorf("%s is seeded", absent)
		}
	}
}

// TestSeedARepositoryWithABinaryPublishesItsModuleAndALibraryPublishesWhole: a repository with a
// binary is seeded by MODULE, and the git host not at all (qits-3182): whole, it would build the
// binary to hand over a library. -am is what carries the root pom with it, without which the jar
// resolves nowhere.
func TestSeedARepositoryWithABinaryPublishesItsModuleAndALibraryPublishesWhole(t *testing.T) {
	for name, want := range map[string]string{
		model.Githost:              "",
		"platform-access-monorepo": " -pl platform-access-cli-binary -am",
		"containers-driver":        "",
		// Whole, and that is what carries the blob store: it is a module of this reactor.
		"registries":           "",
		"integrations-quarkus": "",
	} {
		if got := seedMavenModuleArgs(name); got != want {
			t.Errorf("seedMavenModuleArgs(%s) = %q, want %q", name, got, want)
		}
	}
}

// TestSeedEverySeedBuildResolvesThroughTheSharedCache: THE SEED SCRIPT READS MAVEN CENTRAL THROUGH
// A CACHE THAT OUTLIVES THE RUN. Without it every bootstrap re-downloaded the whole dependency
// world with a cold local repository, and four cold runs in one evening got this host throttled:
// the 2026-08-11 attempt 4 died at the qits-blobstore publish on a 502 from the mirror's central
// proxy.
func TestSeedEverySeedBuildResolvesThroughTheSharedCache(t *testing.T) {
	builds := seedImgLinesStarting(seedSeedScript(nil), "cd /src-")
	if len(builds) != len(SeedSeedLibraries) {
		t.Fatalf("builds = %v", builds)
	}
	for _, line := range builds {
		if !strings.Contains(line, "-Dmaven.repo.local=/cache/repository") {
			t.Errorf("%q resolves around the cache", line)
		}
	}
	if SeedMavenCacheMount != "qits-maven-cache:/cache" {
		t.Errorf("SeedMavenCacheMount = %q", SeedMavenCacheMount)
	}
}

// TestSeedTheQitsGroupIsPurgedBeforeAnythingIsBuilt: THE CACHE KEEPS THIRD-PARTY BYTES AND NEVER
// THIS PLATFORM'S. A seed build stamps a calver that a later checkout reuses, so a remembered qits
// jar could satisfy a resolution that this run's source would answer differently — under the same
// version, silently. Only released artifacts are unique per bytes, and these are not released.
func TestSeedTheQitsGroupIsPurgedBeforeAnythingIsBuilt(t *testing.T) {
	if script := seedSeedScript(nil); !strings.HasPrefix(script, "set -eu\nrm -rf /cache/repository/eu/wohlben/qits\n") {
		t.Errorf("script starts %q", script)
	}
	// Only our group: the third-party half of the cache is the whole point of having one.
	if SeedMavenPurgeQits != "rm -rf /cache/repository/eu/wohlben/qits\n" {
		t.Errorf("SeedMavenPurgeQits = %q", SeedMavenPurgeQits)
	}
}

// seedImgDeploy is the deploy line of one tree.
func seedImgDeploy(tree string) string {
	return "cd " + tree + " && mvn -B -ntp deploy -DskipTests" +
		" -Dmaven.repo.local=/cache/repository" +
		" -Dqits.maven.repository.url=file:///repo" +
		" -DaltDeploymentRepository=seed::default::file:///repo"
}

// TestSeedPinnedVersions is the versions a lagging pin adds: everyPinnedVersionOfALibraryIsSeededBesideTheCheckout,
// pinnedVersionsDoNotDisturbTheLibraryOrder and withNothingLaggingTheSeedIsOneBuildPerLibrary.
func TestSeedPinnedVersions(t *testing.T) {
	cases := []struct {
		name      string
		libraries []string // nil: SeedSeedLibraries
		pinned    map[string][]string
		count     int
		order     []string
	}{
		{
			// THE 2026-09-05 DEFECT, IN THE SCRIPT IT PRODUCES. A consumer pinned a library release
			// four hours behind the checkout, the temporary registry held only what the seed built,
			// and the phase died on a version nobody had published. Each pinned version is now its
			// own tree and its own build, and the checkout's is LAST — everything else prefers it.
			name:   "everyPinnedVersionOfALibraryIsSeededBesideTheCheckout",
			pinned: map[string][]string{"integrations-quarkus": {"2026.904.82646", "2026.905.1"}},
			count:  len(SeedSeedLibraries) + 2,
			order: []string{seedImgDeploy("/src-integrations-quarkus@2026.904.82646"),
				seedImgDeploy("/src-integrations-quarkus@2026.905.1"),
				seedImgDeploy("/src-integrations-quarkus")},
		},
		{
			// The library ORDER is untouched by the extra versions: an older version of one library
			// resolves only libraries above it, whose own pinned versions this container has
			// already deployed. One library is left since the driver retired (qits-4295), so the
			// case lends the list a second one.
			name:      "pinnedVersionsDoNotDisturbTheLibraryOrder",
			libraries: []string{"integrations-quarkus", "containers-driver"},
			pinned: map[string][]string{"containers-driver": {"2026.904.82646"},
				"integrations-quarkus": {"2026.902.53026"}},
			count: 2 + 2,
			order: []string{seedImgDeploy("/src-integrations-quarkus@2026.902.53026"),
				seedImgDeploy("/src-containers-driver@2026.904.82646")},
		},
		{
			// A library nothing lags behind is built once, exactly as it always was — the pin
			// closure adds work only where the estate asks for it.
			name:  "withNothingLaggingTheSeedIsOneBuildPerLibrary",
			count: len(SeedSeedLibraries),
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.libraries != nil {
				saved := SeedSeedLibraries
				SeedSeedLibraries = c.libraries
				defer func() { SeedSeedLibraries = saved }()
			}
			builds := seedImgLinesStarting(seedSeedScript(c.pinned), "cd ")
			if len(builds) != c.count {
				t.Fatalf("builds = %v", builds)
			}
			if !seedImgSubsequence(builds, c.order) {
				t.Errorf("builds = %v, want in order %v", builds, c.order)
			}
		})
	}
	if got := seedSeedTree("integrations-quarkus", ""); got != "/src-integrations-quarkus" {
		t.Errorf("seedSeedTree = %q", got)
	}
}

// TestSeedTheMavenSeedResolvesFromTheFileRepository: maven-seed resolves what it did not build
// from the file repository — the golden masters the contracts kits compile against — never from
// the live registry its poms default to. Every seed library is published whole (qits-4264: the
// container orchestrator's client, the one module-shaped entry, left with the service).
func TestSeedTheMavenSeedResolvesFromTheFileRepository(t *testing.T) {
	script := seedSeedScript(nil)
	for _, line := range seedImgLinesStarting(script, "cd /src-") {
		if !strings.Contains(line, " -Dqits.maven.repository.url=file:///repo") || strings.Contains(line, " -pl ") {
			t.Errorf("%q", line)
		}
	}
	if strings.Contains(script, "/src-containers ") {
		t.Error("the orchestrator's client is seeded")
	}
	if strings.Contains(script, "/src-containers-driver") {
		t.Error("the retired docker driver is seeded")
	}
	if !strings.Contains(script, "cd /src-integrations-quarkus && mvn -B -ntp deploy -DskipTests") {
		t.Errorf("script = %q", script)
	}
}

// TestSeedAPinIsTheVersionThePomNames: the pin is the checkout's own property, whitespace and all.
func TestSeedAPinIsTheVersionThePomNames(t *testing.T) {
	got, err := seedProtocolPin("<qits.platform-access-cli-binary.version>\n"+
		"    2026.930.132340\n</qits.platform-access-cli-binary.version>\n", seedImgCliPin, "qits-workspace-oci")
	if err != nil || got != "2026.930.132340" {
		t.Fatalf("seedProtocolPin = %q, %v", got, err)
	}
}

// TestSeedAPinThatIsNotAReleaseStopsTheBootWithItsName: ANYTHING THAT IS NOT A RELEASED VERSION
// STOPS THE BOOT, AND SAYS WHICH THING IT IS. A bootstrap can only publish what a release tag
// holds: a snapshot has no tag, and a reference to another property is a value this reader cannot
// follow.
func TestSeedAPinThatIsNotAReleaseStopsTheBootWithItsName(t *testing.T) {
	cases := []struct {
		pom  string
		want []string
	}{
		{"<qits.platform-access-cli-binary.version>1.0.0-SNAPSHOT</qits.platform-access-cli-binary.version>",
			[]string{seedImgCliPin, "1.0.0-SNAPSHOT", "not a released version"}},
		{"<qits.platform-access-cli-binary.version>${revision}</qits.platform-access-cli-binary.version>",
			[]string{"not a released version"}},
		{"<project/>", []string{"qits-workspace-oci's root pom",
			"carries no <qits.platform-access-cli-binary.version>"}},
	}
	for _, c := range cases {
		_, err := seedProtocolPin(c.pom, seedImgCliPin, "qits-workspace-oci")
		if err == nil {
			t.Fatalf("%s: no refusal", c.pom)
		}
		for _, want := range c.want {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %q lacks %q", c.pom, err, want)
			}
		}
	}
}

// TestSeedASeedDeployOnlyImageWithNoReleaseIsNotBuilt: A SEED-DEPLOY-ONLY SERVICE WITH NO RELEASE
// IS PASSED BY, NOT BUILT (qits-3284): its seed deploy hands over a release or nothing, so an
// image built from a checkout with no release tag would be read by nobody. qits-gateway is that
// case until its first release.
func TestSeedASeedDeployOnlyImageWithNoReleaseIsNotBuilt(t *testing.T) {
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		if strings.Contains(strings.Join(argv, " "), " tag --list") {
			return proctest.OK("not-a-release")
		}
		return proctest.OK()
	})
	b := testBoot(t, map[string]string{}, runner, nil)
	b.State.SrcDir = t.TempDir()

	err := newSeedPhases(b).seedImage("gateway").Action(context.Background(), &recorder{})
	reason, skipped := engine.IsSkip(err)
	if !skipped || !strings.Contains(reason, "qits-gateway-service has no release tag") {
		t.Fatalf("err = %v", err)
	}
	for _, line := range runner.Lines() {
		if strings.HasPrefix(line, "docker") || strings.Contains(line, "submodule") {
			t.Errorf("ran %q", line)
		}
	}
}

// --- the seed image preflight (qits-889) ---------------------------------------------------------

const seedImgEventstreamJar = "eu/wohlben/qits/qits-eventstream/2026.1018.151251/qits-eventstream-2026.1018.151251.jar"

// seedImgEdgeReactor is a two-module reactor: the root manages, the service module pins.
func seedImgEdgeReactor(t *testing.T) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "src", "qits-edge-service")
	seedImgWrite(t, filepath.Join(repo, "pom.xml"), `<project>
  <groupId>eu.wohlben</groupId>
  <artifactId>qits</artifactId>
  <version>2026.1030.40907</version>
  <properties>
    <qits.eventstream.version>2026.1018.151251</qits.eventstream.version>
    <qits.idp-golden-masters.version>2026.1027.165632</qits.idp-golden-masters.version>
  </properties>
  <dependencyManagement><dependencies>
    <dependency>
      <groupId>eu.wohlben.qits</groupId>
      <artifactId>qits-idp-golden-masters</artifactId>
      <version>${qits.idp-golden-masters.version}</version>
      <scope>test</scope>
    </dependency>
  </dependencies></dependencyManagement>
</project>
`)
	seedImgWrite(t, filepath.Join(repo, "service", "pom.xml"), `<project>
  <parent><groupId>eu.wohlben</groupId><artifactId>qits</artifactId>
    <version>2026.1030.40907</version></parent>
  <groupId>eu.wohlben.qits</groupId>
  <artifactId>qits-edge-service</artifactId>
  <dependencies>
    <dependency>
      <groupId>${project.groupId}</groupId>
      <artifactId>qits-eventstream</artifactId>
      <version>${qits.eventstream.version}</version>
    </dependency>
    <dependency>
      <groupId>eu.wohlben.qits</groupId>
      <artifactId>qits-idp-golden-masters</artifactId>
    </dependency>
  </dependencies>
</project>
`)
	// A fixture pom under src/ is no module, and a build directory is no source.
	seedImgWrite(t, filepath.Join(repo, "service", "src", "test", "resources", "fixture", "pom.xml"),
		`<project><dependencies><dependency><groupId>eu.wohlben.qits</groupId>
<artifactId>qits-fixture</artifactId><version>1</version></dependency>
</dependencies></project>
`)
	return repo
}

func seedImgWrite(t *testing.T, file, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestSeedASeedImageWhoseCoordinatesTheVolumeLacksStopsWithTheWholeList: EVERY COORDINATE THE
// REACTOR PINS, ASKED OF THE VOLUME IN ONE CONTAINER, AND EVERY MISSING ONE NAMED IN THE REFUSAL —
// with its scope and the pom that pins it — before a native build that would have died on the
// first of them.
func TestSeedASeedImageWhoseCoordinatesTheVolumeLacksStopsWithTheWholeList(t *testing.T) {
	runner := proctest.NewScripted(func([]string) proc.ProcessResult { return proctest.OK(seedImgEventstreamJar) })
	b := testBoot(t, map[string]string{}, runner, nil)
	repo := seedImgEdgeReactor(t)

	err := newSeedPhases(b).mavenPreflight(context.Background(), &recorder{}, "edge", repo)
	if err == nil {
		t.Fatal("no refusal")
	}
	for _, want := range []string{"qits/edge cannot be built: 1 of the qits coordinates",
		"qits-idp-golden-masters:2026.1027.165632 (test, service/pom.xml)"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q lacks %q", err, want)
		}
	}
	for _, absent := range []string{"qits-eventstream:", "qits-fixture"} {
		if strings.Contains(err.Error(), absent) {
			t.Errorf("%q names %q", err, absent)
		}
	}
	if len(runner.Argv) != 1 {
		t.Fatalf("commands = %v", runner.Lines())
	}
	command := runner.Argv[0]
	if strings.Join(command[:5], " ") != "docker run --rm -v qits-maven-seed:/repo:ro" {
		t.Errorf("command = %v", command)
	}
	last := command[len(command)-1]
	if !strings.Contains(last, "[ -f '/repo/"+seedImgEventstreamJar+"' ]") ||
		!strings.Contains(last, "qits-idp-golden-masters-2026.1027.165632.jar") {
		t.Errorf("script = %q", last)
	}
}

// TestSeedASeedImageWhoseCoordinatesAreAllThereGoesOn: all there, the phase goes on to its build,
// having said so.
func TestSeedASeedImageWhoseCoordinatesAreAllThereGoesOn(t *testing.T) {
	goldenMasters := "eu/wohlben/qits/qits-idp-golden-masters/2026.1027.165632/" +
		"qits-idp-golden-masters-2026.1027.165632.jar"
	runner := proctest.NewScripted(func([]string) proc.ProcessResult {
		return proctest.OK(seedImgEventstreamJar, goldenMasters)
	})
	b := testBoot(t, map[string]string{}, runner, nil)
	pc := &recorder{}

	if err := newSeedPhases(b).mavenPreflight(context.Background(), pc, "edge", seedImgEdgeReactor(t)); err != nil {
		t.Fatal(err)
	}
	if !seedImgAnyContains(pc.logs, "all 2 qits coordinates") {
		t.Errorf("logs = %v", pc.logs)
	}
}

func seedImgAnyContains(lines []string, want string) bool {
	for _, line := range lines {
		if strings.Contains(line, want) {
			return true
		}
	}
	return false
}

// TestSeedAProbeThatCannotRunIsNotReadAsEveryJarMissing: a probe that could not run is a stop with
// docker's words, never "everything is missing".
func TestSeedAProbeThatCannotRunIsNotReadAsEveryJarMissing(t *testing.T) {
	runner := proctest.NewScripted(func([]string) proc.ProcessResult {
		return proctest.Failed("Cannot connect to the Docker daemon")
	})
	b := testBoot(t, map[string]string{}, runner, nil)

	err := newSeedPhases(b).mavenPreflight(context.Background(), &recorder{}, "edge", seedImgEdgeReactor(t))
	if err == nil || !strings.Contains(err.Error(), "asking the qits-maven-seed volume for 2 coordinates failed") ||
		strings.Contains(err.Error(), "cannot be built") {
		t.Fatalf("err = %v", err)
	}
}

// TestSeedThePreflightRefusalNamesEveryMissingCoordinate: the refusal is absent when nothing is
// missing, and names type and classifier when it is.
func TestSeedThePreflightRefusalNamesEveryMissingCoordinate(t *testing.T) {
	jar := platform.MavenCoordinate{ArtifactID: "qits-eventstream", Version: "1", Type: "jar",
		Scope: "compile", Pom: "pom.xml"}
	bom := platform.MavenCoordinate{ArtifactID: "qits-bom", Version: "2", Type: "pom",
		Scope: "import", Pom: "pom.xml"}

	if refusal, refused := seedPreflightRefusal("ci", []platform.MavenCoordinate{jar},
		[]string{jar.RepositoryPath()}); refused {
		t.Errorf("refused: %s", refusal)
	}
	refusal, refused := seedPreflightRefusal("ci", []platform.MavenCoordinate{jar, bom}, nil)
	if !refused {
		t.Fatal("not refused")
	}
	for _, want := range []string{"2 of the qits coordinates", "  qits-eventstream:1 (compile, pom.xml)",
		"  qits-bom:2:pom (import, pom.xml)"} {
		if !strings.Contains(refusal, want) {
			t.Errorf("%q lacks %q", refusal, want)
		}
	}
}

// seedImgReleaseTools is release-tools.Dockerfile as committed in qits-build-images-oci
// (qits-4061), cut down.
const seedImgReleaseTools = `ARG QITS_DOMAIN
ARG QITS_RELEASE_IMAGE=registry.qits.${QITS_DOMAIN}/qits/qits-release:2026.1211.214314
ARG CI_SLOT_IMAGE
FROM ${QITS_RELEASE_IMAGE} AS qits-release
FROM ${CI_SLOT_IMAGE} AS release-tools
COPY --from=qits-release /work/qits-release-service /usr/local/bin/qits-release-service
FROM release-tools
`

// TestSeedTheReleaseToolsImageIsBuiltFromTheSeedReleaseImageAndCiSlot: THE RELEASE-TOOLS IMAGE
// STARTS FROM THIS RUN'S OWN BUILDS (qits-4061): the seed qits-release image and ci-slot, never a
// registry. A file whose bases changed shape is refused.
func TestSeedTheReleaseToolsImageIsBuiltFromTheSeedReleaseImageAndCiSlot(t *testing.T) {
	local, err := seedReleaseToolsDockerfileOf(seedImgReleaseTools, "rt", SeedReleaseSeedImage,
		"qits/build-images/ci-slot:latest")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(local, "ARG QITS_RELEASE_IMAGE=qits/release:latest\n") ||
		!strings.Contains(local, "ARG CI_SLOT_IMAGE=qits/build-images/ci-slot:latest\n") ||
		strings.Contains(local, "registry.qits.") {
		t.Errorf("local = %q", local)
	}
	_, err = seedReleaseToolsDockerfileOf("FROM registry.qits.x/qits/qits-release:1\n", "rt",
		SeedReleaseSeedImage, "qits/build-images/ci-slot:latest")
	if err == nil || !strings.Contains(err.Error(), "QITS_RELEASE_IMAGE") {
		t.Errorf("err = %v", err)
	}
	if SeedReleaseToolsImage != "qits/build-images/release-tools" {
		t.Errorf("SeedReleaseToolsImage = %q", SeedReleaseToolsImage)
	}
}

// TestSeedTheBearerOfAHeaderIsItsTokenAlone: bearerOf is still what the container masking reads a
// header value through.
func TestSeedTheBearerOfAHeaderIsItsTokenAlone(t *testing.T) {
	for in, want := range map[string]string{"": "", "Bearer t": "t", "t": "t"} {
		if got := seedBearerOf(in); got != want {
			t.Errorf("seedBearerOf(%q) = %q, want %q", in, got, want)
		}
	}
}

// --- who already serves --------------------------------------------------------------------------

// TestSeedAlreadyServing is aContainerUnderTheWireAliasIsServing, aDeployedContainerIsServingToo,
// aSeedStackServiceIsServingAlthoughNoContainerCarriesTheName, theBareServiceNameCountsAsWell and
// anotherApplicationsServiceIsNotThisOne.
func TestSeedAlreadyServing(t *testing.T) {
	const artifacts = "prod-qits-artifacts-goservice"
	const pdArtifacts = "qits-pd-prod-qits-artifacts-goservice-"
	cases := []struct {
		name              string
		alias, pdPrefix   string
		running, services []string
		want              string
	}{
		// This run's own hand-started seed, or an earlier run's: a container under the wire alias.
		{"aContainerUnderTheWireAliasIsServing", artifacts, pdArtifacts, []string{artifacts}, nil, artifacts},
		// A deployed store reads the same database and answers the same API: strictly better.
		{"aDeployedContainerIsServingToo", artifacts, pdArtifacts, []string{pdArtifacts + "a1b2c3d4"}, nil,
			pdArtifacts + "a1b2c3d4"},
		// THE ONE THE STACK ADDED. A seed service's task container is named
		// qits_prod-qits-artifacts.1.<taskid>, so the container list answers nothing — and a phase
		// that then starts a container by hand puts a second store under one wire alias.
		{"aSeedStackServiceIsServingAlthoughNoContainerCarriesTheName", artifacts, pdArtifacts,
			[]string{"qits_prod-qits-artifacts-goservice.1.k3n1x9"}, []string{"qits_" + artifacts}, "qits_" + artifacts},
		// Both names a stack service answers to, because both are addresses on the network.
		{"theBareServiceNameCountsAsWell", "qits-idp", "qits-pd-qits-idp-", nil, []string{"qits-idp"}, "qits-idp"},
		// Nothing of this application anywhere: the phase starts its own.
		{"anotherApplicationsServiceIsNotThisOne", artifacts, pdArtifacts, []string{"prod-qits-ci"},
			[]string{"qits_prod-qits-ci"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, serving := seedAlreadyServing(c.alias, c.pdPrefix, c.running, c.services)
			if got != c.want || serving != (c.want != "") {
				t.Errorf("seedAlreadyServing = %q, %v; want %q", got, serving, c.want)
			}
		})
	}
}

// TestSeedGoldenMastersOfADeletedReleaseComeFromTheOldestLaterOne is
// goldenMastersOfADeletedReleaseComeFromTheOldestLaterOne.
func TestSeedGoldenMastersOfADeletedReleaseComeFromTheOldestLaterOne(t *testing.T) {
	tags := []string{"2026.1222.110540", "2026.1222.53627", "2026.1220.23645",
		"not-a-release", "2026.1210.191756"}
	cases := []struct {
		tags          []string
		release, want string
	}{
		{tags, "2026.1212.95021", "2026.1220.23645"},
		// By number, not by text: 53627 is before 110540.
		{tags, "2026.1222.60000", "2026.1222.110540"},
		{tags, "2026.1222.110540", ""},
		{nil, "2026.1212.95021", ""},
	}
	for _, c := range cases {
		if got := seedNextRelease(c.tags, c.release); got != c.want {
			t.Errorf("seedNextRelease(%s) = %q, want %q", c.release, got, c.want)
		}
	}
}

// Only the seed images that are Maven builds are checked: the database image is a FROM line, and
// the git host, the workspaces service, the registry, the gateway, qits-dns and the projects
// service Go builds (qits-3155, qits-3354, qits-3560, qits-3284, qits-3256, qits-3398). The last
// two, qits-idp and qits-system, are Go builds since qits-4784 and qits-4785.
func TestSeedNoSeedServiceIsAMavenBuildAnyMore(t *testing.T) {
	if images := seedMavenSeedImages(); len(images) != 0 {
		t.Errorf("Maven seed images %v", images)
	}
}
