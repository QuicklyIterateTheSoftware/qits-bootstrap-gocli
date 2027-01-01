package platform

import (
	"reflect"
	"strings"
	"sync"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// The pin closure, over poms written here rather than over a platform. What it decides is how many
// versions of each library the seed publishes, and getting it wrong is a boot that dies minutes
// into the maven phase naming a version nothing ever published — which is what happened on
// 2026-09-05.

var pinnedVersionsFixture struct {
	sync.Once
	estate *estate.Estate
	err    error
}

// pinnedVersionsEstate is what the platform is made of, as the estate fixture declares it (qits-3):
// internal/estate's testdata, derived the way the boot derives it.
func pinnedVersionsEstate(t *testing.T) *estate.Estate {
	t.Helper()
	pinnedVersionsFixture.Do(func() {
		pinnedVersionsFixture.estate, pinnedVersionsFixture.err =
			estate.DeriveEstate(estate.Fixture("../estate/testdata/estate"))
	})
	if pinnedVersionsFixture.err != nil {
		t.Fatal(pinnedVersionsFixture.err)
	}
	return pinnedVersionsFixture.estate
}

// pinnedVersionsProducers is which replay publishes each image and npm package, as the estate
// fixture declares it.
func pinnedVersionsProducers(t *testing.T) PinnedProducers {
	return PinnedProducersOf(pinnedVersionsEstate(t))
}

// pinnedVersionsFake is a checkout, as (name, ref, path) to file text; the newest release tag of
// an image or npm producer, which is also its published version; and the commit a submodule path is
// recorded at, by (name, ref, path).
type pinnedVersionsFake struct {
	keys     []string
	files    map[string]string
	releases map[string]string
	gitlinks map[string]string
}

func newPinnedVersionsFake() *pinnedVersionsFake {
	return &pinnedVersionsFake{files: map[string]string{}, releases: map[string]string{},
		gitlinks: map[string]string{}}
}

func (f *pinnedVersionsFake) put(key, text string) {
	if _, ok := f.files[key]; !ok {
		f.keys = append(f.keys, key)
	}
	f.files[key] = text
}

func (f *pinnedVersionsFake) remove(key string) {
	delete(f.files, key)
	for i, k := range f.keys {
		if k == key {
			f.keys = append(f.keys[:i], f.keys[i+1:]...)
			break
		}
	}
}

func (f *pinnedVersionsFake) At(name, ref, path string) (string, bool) {
	text, ok := f.files[name+"@"+ref+":"+path]
	return text, ok
}

func (f *pinnedVersionsFake) Dockerfiles(name, ref string) []string {
	prefix := name + "@" + ref + ":"
	var paths []string
	for _, key := range f.keys {
		if strings.HasPrefix(key, prefix) && strings.Contains(key[len(prefix):], "Dockerfile") {
			paths = append(paths, key[len(prefix):])
		}
	}
	return paths
}

func (f *pinnedVersionsFake) Gitlink(name, ref, path string) (string, bool) {
	sha, ok := f.gitlinks[name+"@"+ref+":"+path]
	return sha, ok
}

func (f *pinnedVersionsFake) ReleaseVersion(name string) (string, bool) {
	version, ok := f.releases[name]
	return version, ok
}

func (f *pinnedVersionsFake) pom(name, ref, text string) { f.put(name+"@"+ref+":pom.xml", text) }

func (f *pinnedVersionsFake) module(name, ref, module, text string) {
	f.put(name+"@"+ref+":"+module+"/pom.xml", text)
}

func (f *pinnedVersionsFake) dockerfile(name, ref, path, text string) {
	f.put(name+"@"+ref+":"+path, text)
}

func pinnedVersionsLibrary(version string, pins ...string) string {
	var pom strings.Builder
	pom.WriteString("<project><artifactId>lib</artifactId><version>" + version + "</version><properties>")
	for i := 0; i < len(pins); i += 2 {
		pom.WriteString("<qits." + pins[i] + ".version>" + pins[i+1] + "</qits." + pins[i] + ".version>")
	}
	pom.WriteString("</properties></project>")
	return pom.String()
}

func pinnedVersionsEqual(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: got %#v, want %#v", what, got, want)
	}
}

func pinnedVersionsEntries(pins pinnedVersionsOrdered) []PinnedEntry { return pins.entries }

// pinnedVersionsOneWarning holds a reader to exactly one warning containing every part.
func pinnedVersionsOneWarning(t *testing.T, warnings []string, parts ...string) {
	t.Helper()
	if len(warnings) != 1 {
		t.Fatalf("want one warning, got %q", warnings)
	}
	for _, part := range parts {
		if !strings.Contains(warnings[0], part) {
			t.Errorf("warning %q does not contain %q", warnings[0], part)
		}
	}
}

// pinnedVersionsLendProducers lends PinnedVersionsProducers entries for a test and removes them on
// cleanup, now that no Java seed library remains in the real map (qits-5673).
func pinnedVersionsLendProducers(t *testing.T, entries map[string]string) {
	t.Helper()
	for k, v := range entries {
		PinnedVersionsProducers[k] = v
	}
	t.Cleanup(func() {
		for k := range entries {
			delete(PinnedVersionsProducers, k)
		}
	})
}

// The defect, in four lines. A consumer pins the driver version it was released against, the
// driver checkout has moved on, and the store on a fresh platform holds only what this boot
// publishes. The pinned version has to be published too.
func TestPinnedVersionsALaggingPinIsAVersionTheSeedHasToPublishAsWell(t *testing.T) {
	pinnedVersionsLendProducers(t, map[string]string{"example-lib": "example-lib"})
	f := newPinnedVersionsFake()
	f.pom("example-lib", PinnedVersionsHead, pinnedVersionsLibrary("2026.905.25646"))
	f.pom("example-lib", "2026.904.82646", pinnedVersionsLibrary("2026.904.82646"))
	f.pom("ci", PinnedVersionsHead, pinnedVersionsLibrary("1.0.0", "example-lib", "2026.904.82646"))

	pins := ReadPinnedVersions([]string{"ci"}, f, pinnedVersionsProducers(t))

	pinnedVersionsEqual(t, "extra", pins.ExtraVersions("example-lib"), []string{"2026.904.82646"})
	pinnedVersionsEqual(t, "warnings", len(pins.Warnings()), 0)
}

// A pin that names what the checkout already is asks for nothing extra.
func TestPinnedVersionsAPinThatIsUpToDateAddsNothing(t *testing.T) {
	pinnedVersionsLendProducers(t, map[string]string{"example-lib": "example-lib"})
	f := newPinnedVersionsFake()
	f.pom("example-lib", PinnedVersionsHead, pinnedVersionsLibrary("2026.905.25646"))
	f.pom("ci", PinnedVersionsHead, pinnedVersionsLibrary("1.0.0", "example-lib", "2026.905.25646"))

	pinnedVersionsEqual(t, "extra", len(ReadPinnedVersions([]string{"ci"}, f,
		pinnedVersionsProducers(t)).ExtraVersions("example-lib")), 0)
}

// A pinned pom is a consumer too. The driver release a consumer still names was itself built
// against an older library release, so publishing it needs that one first. The closure is
// what stops the seed one hop short.
func TestPinnedVersionsThePinsOfAPinnedVersionAreFollowedThrough(t *testing.T) {
	pinnedVersionsLendProducers(t, map[string]string{
		"containers-driver": "containers-driver",
		"db-core":           "example-lib",
	})
	f := newPinnedVersionsFake()
	f.pom("containers-driver", PinnedVersionsHead, pinnedVersionsLibrary("2026.905.25646"))
	f.pom("containers-driver", "2026.904.82646",
		pinnedVersionsLibrary("2026.904.82646", "db-core", "2026.902.53026"))
	f.pom("example-lib", PinnedVersionsHead, pinnedVersionsLibrary("2026.904.82648"))
	f.pom("example-lib", "2026.902.53026", pinnedVersionsLibrary("2026.902.53026"))
	f.pom("ci", PinnedVersionsHead, pinnedVersionsLibrary("1.0.0", "containers-driver", "2026.904.82646"))

	pins := ReadPinnedVersions([]string{"ci"}, f, pinnedVersionsProducers(t))

	pinnedVersionsEqual(t, "driver", pins.ExtraVersions("containers-driver"), []string{"2026.904.82646"})
	// db-core is one of several jars this one repository publishes, so the pin resolves to it.
	pinnedVersionsEqual(t, "library", pins.ExtraVersions("example-lib"), []string{"2026.902.53026"})
}

// Oldest first, which is the order they are built in — and CalVer's last field is a time.
func TestPinnedVersionsVersionsComeBackOldestFirstAndAreComparedAsNumbers(t *testing.T) {
	pinnedVersionsLendProducers(t, map[string]string{"example-lib": "example-lib"})
	f := newPinnedVersionsFake()
	f.pom("example-lib", PinnedVersionsHead, pinnedVersionsLibrary("2026.905.25646"))
	for _, version := range []string{"2026.904.210416", "2026.904.82646", "2026.825.74539"} {
		f.pom("example-lib", version, pinnedVersionsLibrary(version))
	}
	f.pom("a", PinnedVersionsHead, pinnedVersionsLibrary("1.0.0", "example-lib", "2026.904.210416"))
	f.pom("b", PinnedVersionsHead, pinnedVersionsLibrary("1.0.0", "example-lib", "2026.904.82646"))
	f.pom("c", PinnedVersionsHead, pinnedVersionsLibrary("1.0.0", "example-lib", "2026.825.74539"))

	pinnedVersionsEqual(t, "extra", ReadPinnedVersions([]string{"a", "b", "c"}, f,
		pinnedVersionsProducers(t)).ExtraVersions("example-lib"),
		[]string{"2026.825.74539", "2026.904.82646", "2026.904.210416"})
}

// A tag no checkout has is warned about and dropped. It is a coordinate nothing on this machine
// can build, so stopping the boot over it would buy the platform nothing — and the warning is what
// says the pin is still out there.
func TestPinnedVersionsAPinWhoseTagIsNotInTheCheckoutWarnsInsteadOfStoppingTheBoot(t *testing.T) {
	pinnedVersionsLendProducers(t, map[string]string{"example-lib": "example-lib"})
	f := newPinnedVersionsFake()
	f.pom("example-lib", PinnedVersionsHead, pinnedVersionsLibrary("2026.905.25646"))
	f.pom("ci", PinnedVersionsHead, pinnedVersionsLibrary("1.0.0", "example-lib", "2026.101.1"))

	pins := ReadPinnedVersions([]string{"ci"}, f, pinnedVersionsProducers(t))

	pinnedVersionsEqual(t, "extra", len(pins.ExtraVersions("example-lib")), 0)
	pinnedVersionsOneWarning(t, pins.Warnings(), "qits-example-lib", "2026.101.1")
}

// The over-approximation the module filter removes. A root pom pins a qits-blobstore version whose
// tag lives in a repository that has been retired, and the seed builds one module of that tag —
// qits-platform-access-monorepo's platform-access-cli-binary, here depending on
// qits-containers-driver and nothing else. Reading the root pins alone would chase a version no
// checkout has and warn about it on every boot.
func TestPinnedVersionsOnlyThePinsTheBuiltModulesUseCountForARepositoryPublishedByModule(t *testing.T) {
	f := newPinnedVersionsFake()
	root := `<project><artifactId>qits-platform-access</artifactId><version>2026.820.65553</version>
<properties>
  <qits.blobstore.version>2026.814.71936</qits.blobstore.version>
  <qits.containers-driver.version>2026.817.202549</qits.containers-driver.version>
</properties>
<dependencyManagement><dependencies>
  <dependency><groupId>${project.groupId}</groupId>
    <artifactId>qits-blobstore</artifactId>
    <version>${qits.blobstore.version}</version></dependency>
  <dependency><groupId>${project.groupId}</groupId>
    <artifactId>qits-containers-driver</artifactId>
    <version>${qits.containers-driver.version}</version></dependency>
</dependencies></dependencyManagement></project>
`
	f.module("platform-access-monorepo", "2026.820.65553", "platform-access-cli-binary",
		`<project><artifactId>qits-platform-access-cli-binary</artifactId><dependencies>
  <dependency><groupId>${project.groupId}</groupId>
    <artifactId>qits-containers-driver</artifactId></dependency>
</dependencies></project>
`)

	pinnedVersionsEqual(t, "used", pinnedVersionsEntries(pinnedVersionsPinsUsed(
		"platform-access-monorepo", "2026.820.65553", root, f)),
		[]PinnedEntry{{"containers-driver", "2026.817.202549"}})
}

// Every property some pom in the estate spells resolves to a repository this boot clones.
func TestPinnedVersionsEveryPinPropertyNamesARepositoryTheBootHas(t *testing.T) {
	sources := map[string]bool{}
	for _, repo := range pinnedVersionsEstate(t).SourceRepos() {
		sources[repo] = true
	}
	for key, producer := range PinnedVersionsProducers {
		if !sources[producer] {
			t.Errorf("%s: %s is no source repository of the estate", key, producer)
		}
	}
	// qits-githost-events is gone (qits-3182): no consumer pins it. The container orchestrator's
	// client pair left with the service (qits-4264), its driver and the boot-order library with
	// the Java bootstrap (qits-4295), and qits-integrations-quarkus-javalib with qits-5673.
	for _, gone := range []string{"githost-events", "runner", "system-runner-protocol",
		"containers-client", "containers-core", "blobstore", "registries", "coding-agents",
		"containers-driver", "bootstrap-graph",
		"integrations-quarkus", "db-core", "arch-rules", "service-mock",
		"auth-core", "environment-core", "http-core", "pact-consumer"} {
		if _, ok := PinnedVersionsProducers[gone]; ok {
			t.Errorf("%s is still a producer key", gone)
		}
	}
}

// A property nothing publishes is said once rather than chased.
func TestPinnedVersionsAPropertyNoRepositoryPublishesIsWarnedAboutOnce(t *testing.T) {
	f := newPinnedVersionsFake()
	f.pom("ci", PinnedVersionsHead, pinnedVersionsLibrary("1.0.0", "not-a-library", "1.2.3"))
	f.pom("projects", PinnedVersionsHead, pinnedVersionsLibrary("1.0.0", "not-a-library", "1.2.3"))

	pinnedVersionsOneWarning(t, ReadPinnedVersions([]string{"ci", "projects"}, f,
		pinnedVersionsProducers(t)).Warnings(), "qits-not-a-library")
}

// Pins are accepted in both dot and dash spellings (matching open and close tags).
func TestPinnedVersionsTheHarnessIsAPinInBothItsSpellings(t *testing.T) {
	pinnedVersionsEqual(t, "dot", pinnedVersionsEntries(pinnedVersionsPinsIn(
		"<qits.coding-agents.version>2026.909.111643</qits.coding-agents.version>")),
		[]PinnedEntry{{"coding-agents", "2026.909.111643"}})
	pinnedVersionsEqual(t, "dash", pinnedVersionsEntries(pinnedVersionsPinsIn(
		"<qits-coding-agents.version>2026.909.101408</qits-coding-agents.version>")),
		[]PinnedEntry{{"coding-agents", "2026.909.101408"}})
	// Mismatched open and close tags are no pin.
	pinnedVersionsEqual(t, "mismatched", len(pinnedVersionsPinsIn(
		"<qits-coding-agents.version>1</qits.coding-agents.version>").entries), 0)
}

func TestPinnedVersionsAPropertyWhoseValueIsItselfAPlaceholderIsNotAPin(t *testing.T) {
	pinnedVersionsEqual(t, "pins", len(pinnedVersionsPinsIn(
		"<qits.containers-driver.version>${eventstream.version}</qits.containers-driver.version>").entries), 0)
}

func TestPinnedVersionsTheRootVersionIsReadPastTheParentBlock(t *testing.T) {
	version, _ := pinnedVersionsVersionIn("<project><parent><version>3.2.1</version></parent>" +
		"<version>2026.905.1</version></project>")
	pinnedVersionsEqual(t, "version", version, "2026.905.1")
}

// --- the images a Dockerfile pins -------------------------------------------------------------

// The three shapes this estate actually writes, taken from the mains of 2026-09-05: an ARG default
// with the registry host in front of it, the same without, and a FROM that names an ARG above it.
// All three are the coordinate a build pulls, and a boot that publishes only the newest tag leaves
// every one of them unresolvable.
func TestPinnedVersionsAnImagePinIsReadFromAnArgDefaultOrAFromLine(t *testing.T) {
	pinnedVersionsEqual(t, "host", pinnedVersionsEntries(pinnedVersionsImagePinsIn(
		"ARG WORKSPACE_BASE=registry.dev.localhost:8080/qits/workspace-base:2026.904.223651\n"+
			"FROM ${WORKSPACE_BASE}\n")),
		[]PinnedEntry{{"qits/workspace-base", "2026.904.223651"}})
	// The same image without a registry host, which is how qits-projects-daemon spells it.
	pinnedVersionsEqual(t, "bare", pinnedVersionsEntries(pinnedVersionsImagePinsIn(
		"ARG BASE=qits/workspace-base:2026.904.223651\n")),
		[]PinnedEntry{{"qits/workspace-base", "2026.904.223651"}})
	// Only the FROM names it, and the ARG above resolves it.
	pinnedVersionsEqual(t, "from", pinnedVersionsEntries(pinnedVersionsImagePinsIn(
		"ARG WORKSPACE_IMAGE=registry.dev.localhost:8080/qits/workspace:2026.904.223250\n"+
			"FROM ${WORKSPACE_IMAGE}\n")),
		[]PinnedEntry{{"qits/workspace", "2026.904.223250"}})
}

// The qits-1402 spelling: the registry's public edge name, through a global ARG. The domain ARG
// resolves like any other, so the host is a dotted first segment and is stripped; the coordinate
// is the same one the old spelling named.
func TestPinnedVersionsAnImagePinBehindTheDomainArgIsReadToo(t *testing.T) {
	pinnedVersionsEqual(t, "arg", pinnedVersionsEntries(pinnedVersionsImagePinsIn(
		"ARG QITS_DOMAIN=wohlben.eu\n"+
			"ARG WORKSPACE_BASE=registry.qits.${QITS_DOMAIN}/qits/workspace-base:2026.1016.123855\n"+
			"FROM ${WORKSPACE_BASE}\n")),
		[]PinnedEntry{{"qits/workspace-base", "2026.1016.123855"}})
	// A FROM line that names the host itself, and one whose domain ARG was never declared.
	pinnedVersionsEqual(t, "from", pinnedVersionsEntries(pinnedVersionsImagePinsIn(
		"ARG QITS_DOMAIN=wohlben.eu\n"+
			"FROM registry.qits.${QITS_DOMAIN}/qits/workspace:2026.1018.73250\n")),
		[]PinnedEntry{{"qits/workspace", "2026.1018.73250"}})
	pinnedVersionsEqual(t, "undeclared", pinnedVersionsEntries(pinnedVersionsImagePinsIn(
		"ARG BROWSER_BASE=registry.qits.${QITS_DOMAIN}/qits/build-images/node-browser-base:2026.1003.45515\n")),
		[]PinnedEntry{{"qits/build-images/node-browser-base", "2026.1003.45515"}})
}

// An ARG that resolves to something this platform never minted is not a pin.
// qits/projects-daemon:${DAEMON_VERSION} with DAEMON_VERSION=latest is a build that follows the
// newest tag by design, and a replay of "latest" is not a thing.
func TestPinnedVersionsOnlyAVersionThisPlatformMintsCounts(t *testing.T) {
	pinnedVersionsEqual(t, "pins", len(pinnedVersionsImagePinsIn(`ARG DAEMON_VERSION=latest
ARG DAEMON_IMAGE=qits/projects-daemon:${DAEMON_VERSION}
FROM ${DAEMON_IMAGE} AS daemon
FROM qits/workspace:latest
FROM qits/workspace:native
FROM qits/workspace-editor:local
FROM qits/projects-daemon:<version>
FROM ${NEVER_DECLARED}
FROM mirror.dev.localhost:8080/quay/quarkus/ubi9-quarkus-mandrel-builder-image:jdk-25
FROM mirror.qits.${QITS_DOMAIN}/quay/quarkus/ubi9-quarkus-mandrel-builder-image:jdk-25
`).entries), 0)
}

// The image half of the closure follows the same recursion the jars do.
func TestPinnedVersionsAnImagePinnedByAnotherImagesTagIsFollowedThrough(t *testing.T) {
	f := newPinnedVersionsFake()
	f.releases["oci-workspace"] = "2026.905.92439"
	f.releases["workspace-godaemon"] = "2026.905.92112"
	// The daemon's main pins a base four releases back...
	f.dockerfile("workspace-godaemon", PinnedVersionsHead, "docker/Dockerfile",
		"ARG WORKSPACE_BASE=registry.dev.localhost:8080/qits/workspace-base:2026.904.223651\n"+
			"FROM ${WORKSPACE_BASE}\n")
	// ...and the daemon release something else pins names an older base still.
	f.dockerfile("workspace-godaemon", "2026.904.223250", "docker/Dockerfile",
		"ARG WORKSPACE_BASE=qits/workspace-base:2026.902.143920\nFROM ${WORKSPACE_BASE}\n")
	f.dockerfile("oci-workspace", "2026.904.223651", "Dockerfile", "FROM debian:13\n")
	f.dockerfile("oci-workspace", "2026.902.143920", "Dockerfile", "FROM debian:13\n")
	// A repository that pins the older daemon — this is the hop that reaches the older base.
	f.dockerfile("editor", PinnedVersionsHead, "Dockerfile",
		"ARG WORKSPACE_IMAGE=registry.dev.localhost:8080/qits/workspace:2026.904.223250\n"+
			"FROM ${WORKSPACE_IMAGE}\n")

	pins := ReadPinnedVersions([]string{"editor", "workspace-godaemon", "oci-workspace"}, f,
		pinnedVersionsProducers(t))

	pinnedVersionsEqual(t, "daemon", pins.ExtraVersions("workspace-godaemon"), []string{"2026.904.223250"})
	// Oldest first, which is the order they are replayed in.
	pinnedVersionsEqual(t, "base", pins.ExtraVersions("oci-workspace"),
		[]string{"2026.902.143920", "2026.904.223651"})
	pinnedVersionsEqual(t, "warnings", len(pins.Warnings()), 0)
}

// A pin naming the producer's own newest release adds nothing: the replay publishes it anyway.
func TestPinnedVersionsAnImagePinOnTheNewestReleaseIsNotAnExtra(t *testing.T) {
	f := newPinnedVersionsFake()
	f.releases["oci-workspace"] = "2026.905.92439"
	f.dockerfile("workspace-godaemon", PinnedVersionsHead, "docker/Dockerfile",
		"FROM qits/workspace-base:2026.905.92439\n")

	pinnedVersionsEqual(t, "extra", len(ReadPinnedVersions([]string{"workspace-godaemon"}, f,
		pinnedVersionsProducers(t)).ExtraVersions("oci-workspace")), 0)
}

// Every qits image the estate pins resolves to the publisher whose run pushes it.
func TestPinnedVersionsEveryQitsImageNamesItsPublisher(t *testing.T) {
	images := pinnedVersionsProducers(t).Images
	pinnedVersionsEqual(t, "base", images["qits/workspace-base"], "oci-workspace")
	pinnedVersionsEqual(t, "workspace", images["qits/workspace"], "workspace-godaemon")
	for _, gone := range []string{"qits/projects-daemon", "qits/project-agent"} {
		if _, ok := images[gone]; ok {
			t.Errorf("%s still has a publisher", gone)
		}
	}
	// Derived from each replay's release.yml, so a publisher that grows an image says so in one
	// place — and only a replay publishes one: a deploy's image is its own deployment.
	replays := map[string]bool{}
	for _, replay := range pinnedVersionsEstate(t).Order.Replays {
		replays[replay] = true
	}
	for image, producer := range images {
		if !replays[producer] {
			t.Errorf("%s: %s is no replay", image, producer)
		}
	}
	// The step images joined with qits-oci's replay (qits-3).
	pinnedVersionsEqual(t, "node-browser-base", images["qits/build-images/node-browser-base"], "oci")
}

// An image nothing in the plan publishes is said once rather than chased.
func TestPinnedVersionsAnImageNoPublisherPushesIsWarnedAbout(t *testing.T) {
	f := newPinnedVersionsFake()
	f.dockerfile("ci", PinnedVersionsHead, "docker/Dockerfile", "FROM qits/nothing-publishes-this:2026.905.1\n")

	pinnedVersionsOneWarning(t, ReadPinnedVersions([]string{"ci"}, f, pinnedVersionsProducers(t)).Warnings(),
		"qits/nothing-publishes-this")
}

// A pinned image tag no checkout has warns and is dropped, exactly as a jar's would be.
func TestPinnedVersionsAnImageTagThatIsNotInTheCheckoutWarnsInsteadOfStoppingTheBoot(t *testing.T) {
	f := newPinnedVersionsFake()
	f.releases["oci-workspace"] = "2026.905.92439"
	f.dockerfile("workspace-daemon", PinnedVersionsHead, "docker/Dockerfile", "FROM qits/workspace-base:2026.101.1\n")

	pins := ReadPinnedVersions([]string{"workspace-daemon"}, f, pinnedVersionsProducers(t))

	pinnedVersionsEqual(t, "extra", len(pins.ExtraVersions("oci-workspace")), 0)
	pinnedVersionsOneWarning(t, pins.Warnings(), "qits-workspace-oci", "2026.101.1")
}

// --- the Go module versions a go.mod requires (qits-3155) -------------------------------------

// A Go service's go.mod pins a golib at a release behind the newest: that release is replayed too,
// and the golib's own go.mod at that tag is the next hop.
func TestPinnedVersionsAGoPinBehindTheNewestReleaseIsAnExtraAndItsOwnPinsFollow(t *testing.T) {
	f := newPinnedVersionsFake()
	f.releases["integrations-golib"] = "2026.1205.92344"
	f.releases["eventstream-golib"] = "2026.1205.100000"
	f.put(model.Githost+"@"+PinnedVersionsHead+":go.mod", `module qits.example.test/qits-githost-goservice

require (
	qits.example.test/qits-eventstream-golib v0.20261204.201138
	qits.example.test/qits-integrations-golib v0.20261205.92344
)
`)
	f.put("eventstream-golib@2026.1204.201138:go.mod", `module qits.example.test/qits-eventstream-golib

require qits.example.test/qits-integrations-golib v0.20261201.80000
`)
	f.put("integrations-golib@2026.1201.80000:go.mod", "module qits.example.test/qits-integrations-golib\n")

	pins := ReadPinnedVersions([]string{model.Githost}, f, pinnedVersionsProducers(t))

	pinnedVersionsEqual(t, "eventstream", pins.ExtraVersions("eventstream-golib"), []string{"2026.1204.201138"})
	pinnedVersionsEqual(t, "integrations", pins.ExtraVersions("integrations-golib"), []string{"2026.1201.80000"})
	pinnedVersionsEqual(t, "warnings", len(pins.Warnings()), 0)
}

// --- the npm versions a frontend's lockfile pins ----------------------------------------------

func pinnedVersionsLock(version string) string {
	return `{"lockfileVersion":3,"packages":{
  "":{"name":"qits-idp-frontend"},
  "node_modules/@qits/angular":{"version":"` + version + `",
    "resolved":"http://localhost:8081/artifacts/npm/npm/@qits/angular/-/x.tgz"}
}}`
}

func pinnedVersionsFrontendPinning(f *pinnedVersionsFake, version string) {
	f.releases["integrations-angular"] = "2026.905.91746"
	f.put("idp@"+PinnedVersionsHead+":.gitmodules", `[submodule "qits-idp-frontend"]
	path = service/src/main/webui
	url = ../qits-idp-frontend.git
`)
	f.gitlinks["idp@"+PinnedVersionsHead+":service/src/main/webui"] = "052f94e3"
	f.put("spa-idp@052f94e3:package-lock.json", pinnedVersionsLock(version))
	f.put("integrations-angular@"+version+":package.json", "{}")
}

// The pin is in the FRONTEND's lock at the GITLINK, not in the deployable. A restore stands a
// deployable at its release tag; that tag records a frontend commit; that commit's lock pins
// @qits/angular exactly, and npm ci obeys the lock rather than the caret in package.json. So the
// version its release build installs is weeks behind the publisher's newest tag — measured on
// 2026-09-05, where nine deployables wanted 2026.902.204627 and the registry held only
// 2026.905.91746.
func TestPinnedVersionsAnNpmPinIsReadFromTheFrontendLockAtTheGitlink(t *testing.T) {
	f := newPinnedVersionsFake()
	pinnedVersionsFrontendPinning(f, "2026.902.204627")

	pins := ReadPinnedVersions([]string{"idp"}, f, pinnedVersionsProducers(t))

	pinnedVersionsEqual(t, "extra", pins.ExtraVersions("integrations-angular"), []string{"2026.902.204627"})
	pinnedVersionsEqual(t, "warnings", len(pins.Warnings()), 0)
}

// A lock pinning what the publisher's newest tag already is adds nothing to replay.
func TestPinnedVersionsAnNpmPinOnTheNewestReleaseIsNotAnExtra(t *testing.T) {
	f := newPinnedVersionsFake()
	pinnedVersionsFrontendPinning(f, "2026.905.91746")

	pinnedVersionsEqual(t, "extra", len(ReadPinnedVersions([]string{"idp"}, f,
		pinnedVersionsProducers(t)).ExtraVersions("integrations-angular")), 0)
}

// A prerelease pin is warned about and skipped. The registry holds <calver>-main.g<sha> builds,
// and no release tag names one — so there is nothing for a replay to push, and pretending
// otherwise would stop the boot on a tag that does not exist.
func TestPinnedVersionsAPrereleasePinIsSkippedWithAWarning(t *testing.T) {
	f := newPinnedVersionsFake()
	pinnedVersionsFrontendPinning(f, "2026.902.204627-main.geec9f2c")

	pins := ReadPinnedVersions([]string{"idp"}, f, pinnedVersionsProducers(t))

	pinnedVersionsEqual(t, "extra", len(pins.ExtraVersions("integrations-angular")), 0)
	pinnedVersionsOneWarning(t, pins.Warnings(), "@qits/angular", "2026.902.204627-main.geec9f2c")
}

// A gitlink the frontend's own clone does not hold is one WARN and no closure entry — the
// frontend follows main, and an old release tag can name a commit that is no longer on it.
func TestPinnedVersionsAGitlinkTheFrontendCloneLacksWarnsRatherThanStoppingTheBoot(t *testing.T) {
	f := newPinnedVersionsFake()
	pinnedVersionsFrontendPinning(f, "2026.902.204627")
	f.remove("spa-idp@052f94e3:package-lock.json")

	pins := ReadPinnedVersions([]string{"idp"}, f, pinnedVersionsProducers(t))

	pinnedVersionsEqual(t, "extra", len(pins.ExtraVersions("integrations-angular")), 0)
	pinnedVersionsOneWarning(t, pins.Warnings(), "qits-idp-frontend", "052f94e3")
}

// Both lockfile shapes, and only the @qits packages out of them.
func TestPinnedVersionsOnlyTheQitsPackagesOfALockAreRead(t *testing.T) {
	var warnings []string
	packages := pinnedVersionsKeys(pinnedVersionsProducers(t).NPM)

	pinnedVersionsEqual(t, "v3", pinnedVersionsEntries(pinnedVersionsNpmPinsIn(`{"lockfileVersion":3,"packages":{
  "node_modules/@qits/angular":{"version":"2026.902.204627"},
  "node_modules/@angular/core":{"version":"21.0.1"},
  "node_modules/rxjs":{"version":"7.8.1"}}}`, &warnings, packages)),
		[]PinnedEntry{{"@qits/angular", "2026.902.204627"}})
	pinnedVersionsEqual(t, "warnings", len(warnings), 0)
	// The v1 shape, in case a frontend still carries one.
	pinnedVersionsEqual(t, "v1", pinnedVersionsEntries(pinnedVersionsNpmPinsIn(
		`{"dependencies":{"@qits/angular":{"version":"2026.904.202810"}}}`, &warnings, packages)),
		[]PinnedEntry{{"@qits/angular", "2026.904.202810"}})
}

// Every @qits package a lock could pin resolves to the publisher whose run publishes it.
func TestPinnedVersionsEveryQitsPackageNamesItsPublisher(t *testing.T) {
	npm := pinnedVersionsProducers(t).NPM
	if _, ok := npm["@qits/ui-components"]; ok {
		t.Error("@qits/ui-components still has a publisher")
	}
	pinnedVersionsEqual(t, "angular", npm["@qits/angular"], "integrations-angular")
	replays := map[string]bool{}
	for _, replay := range pinnedVersionsEstate(t).Order.Replays {
		replays[replay] = true
	}
	for name, producer := range npm {
		if !replays[producer] {
			t.Errorf("%s: %s is no replay", name, producer)
		}
	}
}

// PlatformModelTest.theRetiredWorkspacesRunnerIsNoPartOfTheBoot. qits-workspaces-runner-daemon was
// a release publisher from 2026-10-05 (qits-626) until the target retired it (qits-1535), and it
// went with its submodule: the derivation follows the wrapper, so nothing hosts, replays or
// deploys it, and no pom pins its protocol any more.
func TestPinnedVersionsTheRetiredWorkspacesRunnerIsNoPartOfTheBoot(t *testing.T) {
	for _, repo := range pinnedVersionsEstate(t).Repos() {
		if repo == "workspaces-runner-daemon" {
			t.Error("workspaces-runner-daemon is still a repository of the estate")
		}
	}
	for key, producer := range PinnedVersionsProducers {
		if producer == "workspaces-runner-daemon" {
			t.Errorf("%s is still published by workspaces-runner-daemon", key)
		}
	}
}

// PlatformModelTest.theRetiredJavaRunnerIsNoPartOfTheBoot. The Java system runner and its library
// are retired (qits-4858): the boot is the same whether the wrapper still declares them or not,
// and no pin leads to either.
func TestPinnedVersionsTheRetiredJavaRunnerIsNoPartOfTheBoot(t *testing.T) {
	e := pinnedVersionsEstate(t)
	for _, repository := range []string{"qits-system-runner-daemon", "qits-runner-javalib"} {
		if !model.IsExcludedFromBuild(repository) {
			t.Errorf("%s is not excluded from the build", repository)
		}
		for _, name := range e.SourceRepos() {
			if model.Repo(name) == repository {
				t.Errorf("%s is a source repository", repository)
			}
		}
		for _, producer := range PinnedVersionsProducers {
			if model.Repo(producer) == repository {
				t.Errorf("%s still produces a pinned jar", repository)
			}
		}
	}
	for _, repository := range []string{"qits-system-goservice", "qits-system-runner-godaemon", "qits-system-golib"} {
		if !model.IsExcludedFromBuild(repository) {
			t.Errorf("%s is not excluded from the build", repository)
		}
		for _, name := range e.SourceRepos() {
			if model.Repo(name) == repository {
				t.Errorf("%s is a source repository", repository)
			}
		}
	}
}

// CalVer is compared field by field, numerically where both sides are numbers.
func TestPinnedVersionsCompare(t *testing.T) {
	for _, c := range []struct {
		left, right string
		want        int
	}{
		{"2026.904.82646", "2026.904.210416", -1},
		{"2026.904.210416", "2026.904.82646", 1},
		{"2026.904.1", "2026.904.1", 0},
		{"2026.904", "2026.904.1", -1},
		{"1.a", "1.b", -1},
	} {
		if got := PinnedVersionsCompare(c.left, c.right); got != c.want {
			t.Errorf("compare(%s, %s) = %d, want %d", c.left, c.right, got, c.want)
		}
	}
}
