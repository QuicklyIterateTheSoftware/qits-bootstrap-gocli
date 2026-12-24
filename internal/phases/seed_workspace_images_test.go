//go:build port_seed

package phases

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// The workspace-side images and the qits CLI's seed Dockerfiles. Java: SeedPhasesTest's cases for
// them.

// seedWsFile is a whole copy of a file of another repository, in testdata/seed-dockerfiles.
// qits-platform-access-monorepo.Dockerfile is release 2026.1222.95213 (main, 79d0df65);
// .one-file.* is c5780d6e of external/qits-4482-one-file, where a Go program carries the Java CLI;
// .go.* is 9b0013f5 of external/qits-4482-java-frozen, which is only Go. qits-workspace-oci's
// .pom-pin.* is release 2026.1222.135321, which downloads the CLI at its pom's version;
// .image-pin.Dockerfile is external/qits-4393-go-cli, which copies the CLI out of an image. A build
// here cannot read those repositories: copy them again when they change them.
func seedWsFile(t *testing.T, name string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("testdata", "seed-dockerfiles", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func seedWsCliFile(t *testing.T, name string) string {
	return seedWsFile(t, "qits-platform-access-monorepo."+name)
}

func seedWsCliBuildLines(dockerfile string) []string {
	var lines []string
	for _, line := range strings.Split(dockerfile, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") && !strings.HasPrefix(line, "ARG ") {
			lines = append(lines, line)
		}
	}
	return lines
}

func seedWsContains(t *testing.T, text string, wanted ...string) {
	t.Helper()
	for _, want := range wanted {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
}

func seedWsNoPlatformHost(t *testing.T, seed string, also ...string) {
	t.Helper()
	for _, line := range seedWsCliBuildLines(seed) {
		for _, host := range append([]string{"registry.qits.", "mirror.qits."}, also...) {
			if strings.Contains(line, host) {
				t.Errorf("a build line still names %s: %s", host, line)
			}
		}
	}
}

func seedWsAssertCliSeedAsksNoPlatformHost(t *testing.T, seed string) {
	t.Helper()
	seedWsContains(t, seed,
		"COPY --from=qits-m2 /eu/wohlben/qits/toolchain/x86_64-linux-musl-native/"+
			"11.2.1/x86_64-linux-musl-native-11.2.1.tgz /musl.tgz\n",
		"COPY --from=qits-m2 /eu/wohlben/qits/toolchain/zlib/1.3.1/zlib-1.3.1.tar.gz /zlib.tar.gz\n",
		"QITS_MAVEN_REPOSITORY_URL:-file:///qits-m2}",
		"ARG TOOLCHAIN_BASE=quay.io/quarkus/")
	seedWsNoPlatformHost(t, seed)
}

// The released CLI: tarball ARGs that name another ARG, and no Go stage.
func TestSeedTheCliOfTodayIsBuiltFromTheVolume(t *testing.T) {
	seed, err := seedQitsCliDockerfile(seedWsCliFile(t, "Dockerfile"), "cli", nil)
	if err != nil {
		t.Fatal(err)
	}
	seedWsAssertCliSeedAsksNoPlatformHost(t, seed)
	if strings.Contains(seed, "go mod") {
		t.Error("the CLI of today has no Go stage")
	}
}

// The CLI of qits-4482: its Go stages take the platform's module from the volume too.
func TestSeedTheOneFileCliTakesItsGoModuleFromTheVolume(t *testing.T) {
	modules, err := model.GoModules(seedWsCliFile(t, "one-file.go.mod.fixture"))
	if err != nil {
		t.Fatal(err)
	}
	seed, err := seedQitsCliDockerfile(seedWsCliFile(t, "one-file.Dockerfile"), "cli", modules)
	if err != nil {
		t.Fatal(err)
	}
	edit := "go mod edit -replace=qits.wohlben.eu/qits-integrations-golib=" +
		"/qits-m2/go/qits-integrations-golib@2026.1222.115353"
	if len(modules) != 1 || modules[0].Repository != "qits-integrations-golib" {
		t.Fatalf("modules = %+v", modules)
	}
	source, known := model.SourceNameOf("qits-integrations-golib")
	if !known || !seedContains(seedWsEstate(t).SourceRepos(), source) {
		t.Errorf("the boot clones the module's repository: %q", source)
	}
	seedWsAssertCliSeedAsksNoPlatformHost(t, seed)
	seedWsContains(t, seed, "FROM docker.io/library/golang:",
		edit+"; \\\n    GOPROXY=https://proxy.golang.org,off go mod download\n",
		edit+" && \\\n    set -eu; \\\n    export GOPROXY=off;")
	if strings.Contains(seed, "qits-netrc") {
		t.Error("the seed still builds a netrc")
	}
}

// The CLI without Java: no Maven and no tarball, only Go and the platform's module.
func TestSeedTheGoCliIsBuiltWithoutMaven(t *testing.T) {
	modules, err := model.GoModules(seedWsCliFile(t, "go.go.mod.fixture"))
	if err != nil {
		t.Fatal(err)
	}
	seed, err := seedQitsGoCliDockerfile(seedWsCliFile(t, "go.Dockerfile"), "cli", modules)
	if err != nil {
		t.Fatal(err)
	}
	edit := "go mod edit -replace=qits.wohlben.eu/qits-integrations-golib=" +
		"/qits-m2/go/qits-integrations-golib@2026.1222.131132"
	seedWsNoPlatformHost(t, seed, "mvnw")
	seedWsContains(t, seed, "FROM docker.io/library/golang:",
		"FROM registry.access.redhat.com/ubi9/ubi-minimal:", "AS service\n", "FROM scratch AS binary\n",
		"ARG QITS_VERSION\n",
		edit+"; \\\n    GOPROXY=https://proxy.golang.org,off go mod download\n",
		edit+" && \\\n    set -eu; \\\n    version=")
}

// --- the qits CLI in the workspace base (qits-4393) ------------------------------------------

// A base whose pom pins the CLI takes the binary out of the build context.
func TestSeedAWorkspaceBaseWithThePomPinIsBuiltWithTheSeedsBinary(t *testing.T) {
	committed := seedWsFile(t, "qits-workspace-oci.pom-pin.Dockerfile")
	pin, err := seedCliPinOf(committed, seedWsFile(t, "qits-workspace-oci.pom-pin.pom.xml.fixture"), "base")
	if err != nil {
		t.Fatal(err)
	}
	seed, err := seedWorkspaceBaseDockerfile(committed, "base", "browser:1", pin)
	if err != nil {
		t.Fatal(err)
	}
	if pin != (seedCliPin{Version: "2026.1222.95213", Image: false}) {
		t.Errorf("pin = %+v", pin)
	}
	seedWsContains(t, seed, "ARG BROWSER_BASE=browser:1\n",
		"COPY --chmod=0755 qits /usr/local/bin/qits\nRUN qits --help >/dev/null "+
			"&& echo \"qits=2026.1222.95213\" > /etc/qits-cli-version\n")
	if strings.Contains(seed, "qits-cli-pin/pom.xml") {
		t.Error("the seed still reads the pin's pom")
	}
}

// A base that pins the CLI's image takes it from this run's own build of that image.
func TestSeedAWorkspaceBaseWithTheImagePinIsBuiltOnTheSeedsImage(t *testing.T) {
	committed := seedWsFile(t, "qits-workspace-oci.image-pin.Dockerfile")
	pin, err := seedCliPinOf(committed, "", "base")
	if err != nil {
		t.Fatal(err)
	}
	seed, err := seedWorkspaceBaseDockerfile(committed, "base", "browser:1", pin)
	if err != nil {
		t.Fatal(err)
	}
	if pin != (seedCliPin{Version: "2026.1222.95213", Image: true}) {
		t.Errorf("pin = %+v", pin)
	}
	seedWsContains(t, seed, "ARG BROWSER_BASE=browser:1\n",
		"ARG QITS_CLI_IMAGE="+SeedCliImage+":2026.1222.95213\n", "COPY --from=qits-cli ")
}

func seedWsRefused(t *testing.T, err error, wanted ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error; wanted one containing %q", wanted)
	}
	for _, want := range wanted {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}

// No pin, another image, no release: the boot stops and names the base.
func TestSeedAWorkspaceBaseWithoutAReadableCliPinStopsTheBoot(t *testing.T) {
	_, err := seedCliPinOf("FROM scratch\n", "", "the base")
	seedWsRefused(t, err, "the base has neither")
	for _, image := range []string{"qits/other:1", SeedCliImage + ":${V}", SeedCliImage} {
		_, err := seedCliPinOf("ARG QITS_CLI_IMAGE=registry.qits.x/"+image+"\n", "<project/>", "the base")
		seedWsRefused(t, err, "the base pins `ARG QITS_CLI_IMAGE=")
	}
	_, err = seedWorkspaceBaseDockerfile("ARG BROWSER_BASE=x:1\nFROM ${BROWSER_BASE}\n", "the base",
		"browser:1", seedCliPin{Version: "1", Image: false})
	seedWsRefused(t, err, "the base neither downloads nor copies")
}

// --- the workspace images ---------------------------------------------------------------------

func seedWsPom(property, version string) string {
	return "<project><properties><" + property + ">" + version + "</" + property + "></properties></project>"
}

// seedWsGoPin is the line a Go service's docker/Dockerfile pins the workspace image in.
func seedWsGoPin(version string) string {
	return "ARG QITS_DOMAIN=wohlben.eu\nARG WORKSPACE_IMAGE=registry.qits.${QITS_DOMAIN}/qits/workspace:" +
		version + "\n"
}

// seedWsReleases is a checkout that answers the release files the closure reads, and nothing else.
func seedWsReleases(files map[string]string) seedReleaseFiles {
	return func(repository, version, path string) (string, bool) {
		text, ok := files[repository+"@"+version+":"+path]
		return text, ok
	}
}

// EVERY VERSION OF EVERY WORKSPACE-SIDE IMAGE, CLOSED OVER ITS BASES: qits/workspace at each
// consumer's pin and at the version qits-projects' Dockerfile pins (qits-4214), the workspace
// bases its Dockerfile names at those tags, and the browser base and qits binary each base names,
// the binary by either pin.
func TestSeedTheWorkspaceImagesAreClosedOverTheirBases(t *testing.T) {
	pins := map[string]string{model.Workspaces: seedWsGoPin("10")}
	projectsPin := "ARG " + SeedWorkspaceImageArg + "=registry.qits.${QITS_DOMAIN}/qits/workspace:11\n"
	browser := "ARG BROWSER_BASE=registry.qits.${QITS_DOMAIN}/qits/build-images/node-browser-base:99\n"
	files := map[string]string{
		"workspace-godaemon@10:docker/Dockerfile": "ARG WORKSPACE_BASE=registry.qits.${QITS_DOMAIN}/qits/workspace-base:1\n",
		"workspace-godaemon@11:docker/Dockerfile": "ARG WORKSPACE_BASE=registry.qits.${QITS_DOMAIN}/qits/workspace-base:2\n",
		"oci-workspace@1:Dockerfile":              browser,
		"oci-workspace@1:pom.xml":                 seedWsPom(SeedCliPin, "7"),
		"oci-workspace@2:Dockerfile": browser + "ARG QITS_CLI_IMAGE=registry.qits.${QITS_DOMAIN}/" +
			SeedCliImage + ":8\n",
	}

	closure, err := seedWorkspaceImagesOf(pins, projectsPin, seedWsReleases(files))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		what      string
		got, want any
	}{
		{"workspaces", closure.Workspaces, map[string]string{"10": "1", "11": "2"}},
		{"bases", closure.Bases, map[string]string{"1": "99", "2": "99"}},
		{"browser bases", closure.BrowserBases, []string{"99"}},
		{"cli", closure.Cli, []string{"7", "8"}},
		{"cli images", closure.CliImages, []string{"8"}},
	} {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("%s = %v, want %v", c.what, c.got, c.want)
		}
	}
}

var seedWsRelease = regexp.MustCompile(`^\d{4}\.\d+\.\d+$`)

// THE GO qits-projects PINS qits/workspace IN ITS DOCKERFILE (qits-4214): the tag of
// ARG WORKSPACE_IMAGE. No file or no argument pins none; a tag that is no release stops the boot.
// The estate's own Dockerfile carries a release.
func TestSeedTheGoProjectsServicePinsTheWorkspaceImageInItsDockerfile(t *testing.T) {
	for _, c := range []struct{ dockerfile, want string }{
		{"ARG WORKSPACE_IMAGE=registry.qits.${QITS_DOMAIN}/qits/workspace:2026.1220.155923\n", "2026.1220.155923"},
		{"", ""},
		{"FROM scratch\n", ""},
	} {
		got, err := seedProjectsWorkspaceImagePin(c.dockerfile)
		if err != nil || got != c.want {
			t.Errorf("pin of %q = %q, %v; want %q", c.dockerfile, got, err, c.want)
		}
	}
	_, err := seedProjectsWorkspaceImagePin("ARG WORKSPACE_IMAGE=registry.qits.${QITS_DOMAIN}/qits/workspace:${V}\n")
	seedWsRefused(t, err, "qits-projects-goservice", SeedGoWorkspaceImageFile)
	estateFile, err := os.ReadFile("../estate/testdata/estate/qits-projects-goservice/files/docker/Dockerfile.fixture")
	if err != nil {
		t.Fatal(err)
	}
	pin, err := seedProjectsWorkspaceImagePin(string(estateFile))
	if err != nil || !seedWsRelease.MatchString(pin) {
		t.Errorf("the estate's own pin = %q, %v", pin, err)
	}
}

// A consumer that pins no workspace image is owed none; a tag that is not there stops the boot.
func TestSeedAMissingReleaseOfAPinnedImageStopsTheBoot(t *testing.T) {
	closure, err := seedWorkspaceImagesOf(map[string]string{}, "", seedWsReleases(map[string]string{}))
	if err != nil || len(closure.Workspaces) != 0 {
		t.Errorf("closure = %+v, %v", closure, err)
	}
	_, err = seedWorkspaceImagesOf(map[string]string{model.Workspaces: seedWsGoPin("10")}, "",
		seedWsReleases(map[string]string{}))
	seedWsRefused(t, err, "qits-workspace-godaemon 10", "git fetch --tags")
	_, err = seedWorkspaceImagesOf(map[string]string{model.Workspaces: seedWsGoPin("10")}, "",
		seedWsReleases(map[string]string{"workspace-godaemon@10:docker/Dockerfile": "ARG WORKSPACE_BASE=${BASE}\n"}))
	seedWsRefused(t, err, "names no versioned base")
}

// THE GO WORKSPACES SERVICE PINS THE WORKSPACE IMAGE IN ITS DOCKERFILE (qits-3931), the line its
// code reads the version from. A pom-style pin under its name means nothing; a file without the
// argument stops the boot rather than build a guess. Read from the estate's own consumers list, so
// the Go service is one of them.
func TestSeedTheGoWorkspacesServicePinsTheWorkspaceImageInItsDockerfile(t *testing.T) {
	if !reflect.DeepEqual(SeedWorkspaceImageConsumers, []string{model.Workspaces}) {
		t.Errorf("consumers = %v", SeedWorkspaceImageConsumers)
	}
	if got, err := seedWorkspaceImagePin(model.Workspaces, seedWsGoPin("2026.1206.233553")); err != nil || got != "2026.1206.233553" {
		t.Errorf("pin = %q, %v", got, err)
	}
	if got, err := seedWorkspaceImagePin(model.Workspaces, ""); err != nil || got != "" {
		t.Errorf("no file pins %q, %v", got, err)
	}
	_, err := seedWorkspaceImagePin(model.Workspaces, seedWsPom("qits.workspace-daemon-protocol.version", "7"))
	seedWsRefused(t, err, "qits-workspaces-goservice", SeedGoWorkspaceImageFile)
}

// A default that names another image, or no release, is refused for both Go services.
func TestSeedAWorkspacePinOfAnotherImageStopsTheBoot(t *testing.T) {
	for _, reference := range []string{"registry.qits.${QITS_DOMAIN}/qits/workspace-base:7",
		"registry.qits.${QITS_DOMAIN}/other/qits/workspace:7",
		"registry.qits.${QITS_DOMAIN}/qits/workspace",
		"registry.qits.${QITS_DOMAIN}/qits/workspace:latest",
		"registry.qits.${QITS_DOMAIN}/qits/workspace:${V}"} {
		dockerfile := "ARG WORKSPACE_IMAGE=" + reference + "\n"
		_, err := seedWorkspaceImagePin(model.Workspaces, dockerfile)
		seedWsRefused(t, err, "qits-workspaces-goservice's docker/Dockerfile", "names no released qits/workspace")
		_, err = seedProjectsWorkspaceImagePin(dockerfile)
		seedWsRefused(t, err, "qits-projects-goservice's docker/Dockerfile")
	}
	if got, err := seedWorkspaceImagePin(model.Workspaces, "ARG WORKSPACE_IMAGE=qits/workspace:7\n"); err != nil || got != "7" {
		t.Errorf("pin = %q, %v", got, err)
	}
}

// A copy of the Go service's own file: the shape seedWorkspaceImagePin reads.
func TestSeedTheGoWorkspacesServicesDockerfileCarriesThePin(t *testing.T) {
	pin, err := seedWorkspaceImagePin(model.Workspaces, seedWsFile(t, "qits-workspaces-goservice.Dockerfile"))
	if err != nil || !regexp.MustCompile(`^[0-9]{4}\.[0-9]+\.[0-9]+$`).MatchString(pin) {
		t.Errorf("pin = %q, %v", pin, err)
	}
}

// A base's layout directory is named after its image, one per version.
func TestSeedTheLayoutOfABaseIsNamedAfterItsImage(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{seedLayout("qits/build-images/node-browser-base", "9"), "node-browser-base@9"},
		{seedLayout("qits/workspace-base", "1"), "workspace-base@1"},
		{seedImage("qits/workspace", "1"), "qits/workspace:1"},
	} {
		if c.got != c.want {
			t.Errorf("%q, want %q", c.got, c.want)
		}
	}
}
