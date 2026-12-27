package platform

import (
	"os"
	"slices"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// A cold start cannot pull through the mirror it is starting, so a seed build gets the committed
// Dockerfile with the mirror prefixes rewritten back to the direct upstreams.

func seedTestContains(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in:\n%s", want, text)
		}
	}
}

func seedTestLacks(t *testing.T, text string, absents ...string) {
	t.Helper()
	for _, absent := range absents {
		if strings.Contains(text, absent) {
			t.Errorf("%q in:\n%s", absent, text)
		}
	}
}

func seedTestRefused(t *testing.T, err error, contains ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("no refusal")
	}
	for _, text := range contains {
		if !strings.Contains(err.Error(), text) {
			t.Errorf("%q does not say %q", err, text)
		}
	}
}

func seedTestOK(t *testing.T) func(string, error) string {
	return func(result string, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
}

// The spelling since qits-1402: the mirror's public edge name, with the build-arg left
// unexpanded. The rewrite matches the TEXT of the committed file, so it is ${QITS_DOMAIN} it has
// to find, not whatever domain this run serves.
func TestSeedDockerfileRewritesEveryMirrorPrefixBackToItsUpstream(t *testing.T) {
	rewritten := SeedRewrite(`ARG QITS_DOMAIN=wohlben.eu
FROM mirror.qits.${QITS_DOMAIN}/quay/quarkus/ubi9-quarkus-mandrel-builder-image:jdk-25 AS build
FROM mirror.qits.${QITS_DOMAIN}/redhat/ubi9/ubi-minimal:9.6
COPY --from=mirror.qits.${QITS_DOMAIN}/hub/library/node:24-alpine /usr/local /usr/local
`)

	seedTestContains(t, rewritten, "FROM quay.io/quarkus/ubi9-quarkus-mandrel-builder-image:jdk-25",
		"FROM registry.access.redhat.com/ubi9/ubi-minimal:9.6", "COPY --from=docker.io/library/node:24-alpine")
	seedTestLacks(t, rewritten, "mirror.qits.")
}

// Unified registry pull-through prefixes rewrite back to upstream while hosted paths stay.
func TestSeedDockerfileRewritesUnifiedRegistryPullThroughPrefixesToUpstream(t *testing.T) {
	rewritten := SeedRewrite(`ARG QITS_DOMAIN=wohlben.eu
FROM registry.qits.${QITS_DOMAIN}/quay/quarkus/ubi9-quarkus-mandrel-builder-image:jdk-25 AS build
FROM registry.qits.${QITS_DOMAIN}/redhat/ubi9/ubi-minimal:9.6
COPY --from=registry.qits.${QITS_DOMAIN}/hub/library/node:24-alpine /usr/local /usr/local
FROM registry.qits.${QITS_DOMAIN}/qits/build-images/ci-base:latest
`)

	seedTestContains(t, rewritten, "FROM quay.io/quarkus/ubi9-quarkus-mandrel-builder-image:jdk-25",
		"FROM registry.access.redhat.com/ubi9/ubi-minimal:9.6", "COPY --from=docker.io/library/node:24-alpine",
		"FROM registry.qits.${QITS_DOMAIN}/qits/build-images/ci-base:latest")
}

// The spelling before qits-1402 is still rewritten, because the fleet releases one repository at
// a time and a cold start meets both — possibly in one file, as an ARG default and a FROM line
// that were edited apart.
func TestSeedDockerfileRewritesTheLegacySpellingToo(t *testing.T) {
	rewritten := SeedRewrite(`ARG RUNTIME_BASE=mirror.dev.localhost:8080/redhat/ubi9/ubi-minimal:9.6
FROM mirror.dev.localhost:8080/quay/quarkus/ubi9-quarkus-mandrel-builder-image:jdk-25 AS build
FROM mirror.qits.${QITS_DOMAIN}/hub/library/node:24-alpine AS ui
COPY --from=mirror.dev.localhost:8080/hub/library/node:24-alpine /usr/local /usr/local
FROM ${RUNTIME_BASE}
`)

	seedTestContains(t, rewritten, "ARG RUNTIME_BASE=registry.access.redhat.com/ubi9/ubi-minimal:9.6",
		"FROM quay.io/quarkus/ubi9-quarkus-mandrel-builder-image:jdk-25",
		"FROM docker.io/library/node:24-alpine AS ui", "COPY --from=docker.io/library/node:24-alpine")
	seedTestLacks(t, rewritten, "mirror.dev.localhost", "mirror.qits.")
}

// The two-argument form rewrites exactly the host it is given, and only that.
func TestSeedDockerfileTheExplicitHostFormRewritesOnlyThatHost(t *testing.T) {
	seedTestContains(t, SeedRewriteHost("FROM mirror.example:9000/quay/one\nFROM mirror.dev.localhost:8080/quay/two\n",
		"mirror.example:9000"), "FROM quay.io/one", "FROM mirror.dev.localhost:8080/quay/two")
}

// The seed-only edits are made once even though two hosts are rewritten.
func TestSeedDockerfileBoundsMavenOnceWhateverTheSpelling(t *testing.T) {
	if got := strings.Count(SeedRewrite("FROM mirror.qits.${QITS_DOMAIN}/quay/x\nRUN ./mvnw package\n"),
		"MAVEN_OPTS="); got != 1 {
		t.Errorf("MAVEN_OPTS= %d times", got)
	}
}

func TestSeedDockerfileRewritesEveryOccurrenceNotJustTheFirst(t *testing.T) {
	count := 0
	for _, line := range seedLines(SeedRewrite("FROM mirror.qits.${QITS_DOMAIN}/quay/one\nFROM mirror.qits.${QITS_DOMAIN}/quay/two\n")) {
		if strings.HasPrefix(line, "FROM quay.io/") {
			count++
		}
	}
	if count != 2 {
		t.Errorf("%d rewritten", count)
	}
}

func TestSeedDockerfileLeavesADockerfileWithNoMirrorRefsUntouched(t *testing.T) {
	dockerfile := "FROM docker.io/library/nginx:alpine\nEXPOSE 80\n"
	if got := SeedRewrite(dockerfile); got != dockerfile {
		t.Error(got)
	}
}

func TestSeedDockerfileBoundsMavenAndRaisesTheNativeHeap(t *testing.T) {
	rewritten := SeedRewrite("RUN ./mvnw package -Dquarkus.native.native-image-xmx=4g\n")
	seedTestContains(t, rewritten, "-Dquarkus.native.native-image-xmx=6g", "MAVEN_OPTS=\"-Xmx384m\" ./mvnw")
	seedTestLacks(t, rewritten, "native-image-xmx=4g")
}

func TestSeedDockerfileDoesNotRewriteAnUnrelatedMirrorRef(t *testing.T) {
	// Only the three upstream namespaces are the mirror's; any other path under the same host is
	// left alone.
	dockerfile := "FROM mirror.qits.${QITS_DOMAIN}/qits/build-images/ci-base:latest\n" +
		"FROM mirror.dev.localhost:8080/qits/build-images/ci-base:latest\n"
	if got := SeedRewrite(dockerfile); got != dockerfile {
		t.Error(got)
	}
}

// The hosted registry is not the mirror, and a rewrite that touched it would break the one image
// reference a seed build must keep. The platform's own images come from qits-artifacts — at
// registry.qits.$QITS_DOMAIN since qits-1402, at registry.<env>.localhost through the edge before
// it, and at localhost:8081 on the machines that still spell the old host port — and no cache
// stands in front of them.
func TestSeedDockerfileLeavesTheHostedRegistryAlone(t *testing.T) {
	for _, dockerfile := range []string{
		"FROM localhost:8081/qits/build-images/ci-base:latest\n",
		"FROM registry.dev.localhost:8080/qits/build-images/ci-base:latest\n",
		"FROM registry.qits.${QITS_DOMAIN}/qits/build-images/ci-base:latest\n",
	} {
		if got := SeedRewrite(dockerfile); got != dockerfile {
			t.Error(got)
		}
	}
}

// The spellings older than the legacy one are not rewritten, and that is the cost of the
// constants being LITERALS: a Dockerfile still naming the mirror's retired host port is left as it
// is, and the seed build fails on a port nothing holds rather than pulling from the wrong place.
// The fleet's FROM lines and these constants move together.
func TestSeedDockerfileLeavesARetiredMirrorSpellingAlone(t *testing.T) {
	dockerfile := "FROM localhost:8082/quay/quarkus/ubi9-quarkus-mandrel-builder-image\n"
	if got := SeedRewrite(dockerfile); got != dockerfile {
		t.Error(got)
	}
}

// --- the local stores: jars and toolchain out of the qits-maven-seed volume ---------------

// seedTestFixture is the real Dockerfiles, copied from their repositories at the time of writing.
// A repository that changes the shape of its build RUN makes SeedLocalMaven refuse at boot;
// refresh the copy here together with the rewrite.
func seedTestFixture(t *testing.T, name string) string {
	t.Helper()
	content, err := os.ReadFile("testdata/seed-dockerfiles/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// seedTestEstateGoMod is a repository's go.mod as the estate fixture records it.
func seedTestEstateGoMod(t *testing.T, repository string) []model.GoModule {
	t.Helper()
	content, err := os.ReadFile("../estate/testdata/estate/" + repository + "/files/go.mod.fixture")
	if err != nil {
		t.Fatal(err)
	}
	modules, err := model.GoModules(string(content))
	if err != nil {
		t.Fatal(err)
	}
	return modules
}

// --- the Go seed build (qits-3155) -----------------------------------------------------------

func seedTestGoModules(t *testing.T) []model.GoModule {
	t.Helper()
	modules, err := model.GoModules(`module qits.wohlben.eu/qits-githost-goservice

require (
	github.com/jackc/pgx/v5 v5.13.0
	qits.wohlben.eu/qits-eventstream-golib v0.20261204.201138
	qits.wohlben.eu/qits-integrations-golib v0.20261205.92344
)
`)
	if err != nil {
		t.Fatal(err)
	}
	return modules
}

// seedTestBuildLines is every line a build would execute or fetch from, comments left out.
func seedTestBuildLines(dockerfile string) []string {
	var lines []string
	for _, line := range seedLines(dockerfile) {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			lines = append(lines, line)
		}
	}
	return lines
}

// seedTestNoPlatformHost is that no build line, less those skip passes, names a platform host.
func seedTestNoPlatformHost(t *testing.T, dockerfile string, skip func(string) bool) {
	t.Helper()
	for _, line := range seedTestBuildLines(dockerfile) {
		if skip != nil && skip(line) {
			continue
		}
		if strings.Contains(line, "registry.qits.") || strings.Contains(line, "mirror.qits.") {
			t.Errorf("a build line names a platform host: %s", line)
		}
	}
}

func seedTestCount(text, needle string) int {
	count := 0
	for _, line := range seedLines(text) {
		if strings.Contains(line, needle) {
			count++
		}
	}
	return count
}

func seedTestRepositories(modules []model.GoModule) []string {
	var repositories []string
	for _, module := range modules {
		repositories = append(repositories, module.Repository)
	}
	slices.Sort(repositories)
	return repositories
}

// The Go git host's real Dockerfile: its download RUN is replaced by one that points the
// platform's modules at the volume and asks proxy.golang.org for the rest, and its build RUN gets
// the volume and the same edit, because COPY . . puts the committed go.mod back.
func TestSeedDockerfileTheGoGitHostResolvesThePlatformsModulesFromTheVolume(t *testing.T) {
	origin := "qits-githost-goservice/docker/Dockerfile"
	seed := seedTestOK(t)(SeedLocalGo(SeedRewrite(seedTestFixture(t, "qits-githost-goservice.Dockerfile")),
		origin, seedTestGoModules(t)))
	edit := "go mod edit" +
		" -replace=qits.wohlben.eu/qits-eventstream-golib=" +
		"/qits-m2/go/qits-eventstream-golib@2026.1204.201138" +
		" -replace=qits.wohlben.eu/qits-integrations-golib=" +
		"/qits-m2/go/qits-integrations-golib@2026.1205.92344"

	seedTestNoPlatformHost(t, seed, nil)
	seedTestContains(t, seed, "FROM docker.io/library/golang:", "FROM registry.access.redhat.com/ubi9/ubi-minimal:")
	if got := seedTestCount(seed, "--mount=type=bind,from=qits-m2,target=/qits-m2"); got != 2 {
		t.Errorf("%d mounts", got)
	}
	if got := seedTestCount(seed, edit); got != 2 {
		t.Errorf("%d edits", got)
	}
	seedTestContains(t, seed, "GOPROXY=https://proxy.golang.org,off go mod download",
		edit+" && \\\n    GOPROXY=off go build")
	seedTestLacks(t, seed, "qits-netrc")
	// Everything else of the file is as committed.
	seedTestContains(t, seed, "COPY go.mod go.sum ./", "COPY . .", "microdnf install")
}

// A build with a cache mount (qits-5469): the edit goes behind the RUN's flags, or docker would run
// the flag as a command.
func TestSeedDockerfileTheEditGoesBehindTheFlagsOfAGoBuild(t *testing.T) {
	const cache = "--mount=type=cache,target=/root/.cache/go-build"
	file := func(run string) string {
		return "FROM golang:1 AS build\nCOPY go.mod go.sum ./\nRUN go mod download\nCOPY . .\n" + run + "\n"
	}
	for name, run := range map[string]string{
		"on its own line": "RUN " + cache + " \\\n    GOPROXY=off go build -o /out/x .",
		"on one line":     "RUN " + cache + " GOPROXY=off go build -o /out/x .",
	} {
		seed := seedTestOK(t)(SeedLocalGo(file(run), "x/docker/Dockerfile", seedTestGoModules(t)))
		_, build, _ := strings.Cut(seed, "COPY . .\n")
		if !strings.HasPrefix(build, "RUN --mount=type=bind,from=qits-m2,target=/qits-m2 "+cache+" \\\n    go mod edit -replace=") ||
			!strings.HasSuffix(build, " && \\\n    GOPROXY=off go build -o /out/x .\n") {
			t.Errorf("%s: %s", name, build)
		}
	}
	if _, err := SeedLocalGo(file("RUN "+cache+` ["/bin/sh", "-c", "go build ."]`), "x/docker/Dockerfile", seedTestGoModules(t)); err == nil ||
		!strings.Contains(err.Error(), "exec form") {
		t.Errorf("an exec form behind a flag: %v", err)
	}
}

// One step downloads the modules and builds, with the caches both share (qits-5565): the download
// is replaced, the build and the cache mounts stay, the secrets go.
func TestSeedDockerfileADownloadThatAlsoBuildsKeepsItsBuild(t *testing.T) {
	const file = "FROM golang:1 AS build\nCOPY . .\n" +
		"RUN --mount=type=cache,target=/root/.cache/go-build \\\n    --mount=type=cache,target=/go/pkg/mod \\\n" +
		"    --mount=type=secret,id=qits-client-secret \\\n    set -eu; \\\n" +
		"    GOPROXY=\"${GOPROXY:-https://registry.qits.$QITS_DOMAIN/artifacts/go/go,off}\"; \\\n    status=0; \\\n" +
		"    go mod download || status=$?; \\\n    [ \"$status\" = 0 ] || exit \"$status\"; \\\n" +
		"    GOPROXY=off go build -o /out/x . \\\n && GOPROXY=off go build -o /out/y ./y\n"
	seed := seedTestOK(t)(SeedLocalGo(file, "x/docker/Dockerfile", seedTestGoModules(t)))
	_, step, _ := strings.Cut(seed, "COPY . .\n")
	if !strings.HasPrefix(step, "RUN --mount=type=bind,from=qits-m2,target=/qits-m2 \\\n    --mount=type=cache,target=/root/.cache/go-build \\\n"+
		"    --mount=type=cache,target=/go/pkg/mod \\\n    set -eu; \\\n    go mod edit -replace=") ||
		!strings.HasSuffix(step, "; \\\n    GOPROXY=https://proxy.golang.org,off go mod download; \\\n"+
			"    GOPROXY=off go build -o /out/x . \\\n && GOPROXY=off go build -o /out/y ./y\n") {
		t.Error(step)
	}
	seedTestLacks(t, seed, "secret", "status")
}

// seedTestGoService is the shape every Go service's case asserts: every platform module it pins
// points at the volume, in the download and in the build, and nothing a build runs names a
// platform host.
type seedTestGoService struct {
	name string
	// exactly is every repository the go.mod pins, sorted; nil to check contains instead.
	exactly  []string
	contains []string
	// skip is a build line that may name a host: a global pin no build step reads.
	skip func(string) bool
	// mounts is whether the mount count is asserted, and download whether the download line is.
	mounts, download bool
}

func TestSeedDockerfileTheGoServicesResolveThePlatformsModulesFromTheVolume(t *testing.T) {
	for _, c := range []seedTestGoService{
		// The Go workspaces service's real Dockerfile and go.mod (qits-3354): every platform module
		// it pins — three libraries and seven golden-masters modules. The workspace pin names the
		// registry and is no build input (qits-3931).
		{name: "qits-workspaces-goservice", exactly: []string{
			"qits-certificates-golden-masters", "qits-ci-golden-masters",
			"qits-events-golden-masters", "qits-eventstream-golib",
			"qits-idp-golden-masters", "qits-integrations-golib",
			"qits-projects-golden-masters", "qits-system-golden-masters", "qits-system-golib",
			"qits-workspace-daemon-golden-masters"},
			skip:   func(line string) bool { return strings.HasPrefix(line, "ARG WORKSPACE_IMAGE=") },
			mounts: true, download: true},
		// The Go registry's real Dockerfile and go.mod (qits-3560). Its seed image cannot ask the
		// registry it is about to become.
		{name: "qits-artifacts-goservice", contains: []string{
			"qits-eventstream-golib", "qits-integrations-golib", "qits-workspaces-golden-masters"}},
		// The Go event bus's real Dockerfile and go.mod (qits-3707).
		{name: "qits-events-goservice", exactly: []string{
			"qits-certificates-golden-masters", "qits-idp-golden-masters", "qits-integrations-golib"},
			mounts: true, download: true},
		// The Go network-access service's real Dockerfile and go.mod (qits-4248).
		{name: "qits-network-access-goservice", exactly: []string{
			"qits-certificates-golden-masters", "qits-events-golden-masters",
			"qits-eventstream-golib", "qits-idp-golden-masters",
			"qits-integrations-golib", "qits-system-golden-masters"},
			mounts: true, download: true},
		// The Go deployments service's real Dockerfile and go.mod (qits-4281).
		{name: "qits-deployments-goservice", exactly: []string{
			"qits-certificates-golden-masters", "qits-events-golden-masters",
			"qits-eventstream-golib", "qits-idp-golden-masters", "qits-integrations-golib"},
			mounts: true, download: true},
		// The Go projects service's real Dockerfile and go.mod (qits-3398). Its one registry
		// reference is the agent image pin, a global build argument no build step reads.
		{name: "qits-projects-goservice", contains: []string{
			"qits-eventstream-golib", "qits-idp-golden-masters", "qits-integrations-golib"},
			skip:   func(line string) bool { return strings.HasPrefix(line, "ARG PROJECT_AGENT_IMAGE=") },
			mounts: true, download: true},
		// The Go certificates service's real Dockerfile and go.mod (qits-3708).
		{name: "qits-certificates-goservice", exactly: []string{
			"qits-events-golden-masters", "qits-eventstream-golib", "qits-idp-golden-masters",
			"qits-integrations-golib"},
			mounts: true, download: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			modules := seedTestEstateGoMod(t, c.name)
			seed := seedTestOK(t)(SeedLocalGo(SeedRewrite(seedTestFixture(t, c.name+".Dockerfile")),
				c.name+"/docker/Dockerfile", modules))

			repositories := seedTestRepositories(modules)
			if c.exactly != nil && !slices.Equal(repositories, c.exactly) {
				t.Errorf("modules = %v, want %v", repositories, c.exactly)
			}
			for _, repository := range c.contains {
				if !slices.Contains(repositories, repository) {
					t.Errorf("no %s in %v", repository, repositories)
				}
			}
			seedTestNoPlatformHost(t, seed, c.skip)
			if c.name == "qits-projects-goservice" {
				if got := seedTestOK(t)(SeedRefusePlatformBases(seed, c.name)); got != seed {
					t.Error("refusePlatformBases changed the file")
				}
			}
			if c.mounts {
				if got := seedTestCount(seed, "--mount=type=bind,from=qits-m2,target=/qits-m2"); got != 2 {
					t.Errorf("%d mounts", got)
				}
			}
			for _, module := range modules {
				if got := seedTestCount(seed, "-replace="+module.Path+"="+goseedSeen(module)); got != 2 {
					t.Errorf("%s: %d replaces", module.Path, got)
				}
			}
			if c.download {
				seedTestContains(t, seed, "GOPROXY=https://proxy.golang.org,off go mod download")
			}
			seedTestContains(t, seed, "GOPROXY=off go build")
			seedTestLacks(t, seed, "qits-netrc")
		})
	}
}

// qits-gateway's Dockerfile (qits-3284): a Go build that pins no platform module. Its download
// RUN asks proxy.golang.org alone, with no edit and no volume, and nothing a build executes names
// a platform host.
func TestSeedDockerfileTheGatewayResolvesEveryModuleUpstream(t *testing.T) {
	modules, err := model.GoModules("module qits.wohlben.eu/qits-gateway-service\n")
	if err != nil {
		t.Fatal(err)
	}
	seed := seedTestOK(t)(SeedLocalGo(SeedRewrite(seedTestFixture(t, "qits-gateway-service.Dockerfile")),
		"qits-gateway-service/docker/Dockerfile", modules))

	if len(modules) != 0 {
		t.Errorf("modules = %v", modules)
	}
	seedTestNoPlatformHost(t, seed, nil)
	seedTestContains(t, seed, "GOPROXY=https://proxy.golang.org,off go mod download", "GOPROXY=off go build",
		"FROM docker.io/library/golang:", "FROM registry.access.redhat.com/ubi9/ubi-minimal:")
	seedTestLacks(t, seed, "go mod edit", "qits-netrc")
}

// A Go Dockerfile that downloads nothing is a shape the rewrite does not know.
func TestSeedDockerfileAGoDockerfileWithoutADownloadIsRefused(t *testing.T) {
	_, err := SeedLocalGo("FROM golang:1 AS build\nRUN go build -o /out/x .\n", "x/docker/Dockerfile",
		seedTestGoModules(t))
	seedTestRefused(t, err, "go mod download")
}

// The export form, in qits-network-access-service's Maven RUN. Both derived urls are replaced
// where they stand, the build RUN gets the bind mount as its first flag, and the wrapper's own RUN
// is left alone. (This was qits-ci-service's fixture until qits-ci left the seed, qits-4058.)
func TestSeedDockerfileTheExportFormResolvesFromTheLocalRepositoryAndCentral(t *testing.T) {
	rewritten := seedTestOK(t)(SeedLocalMaven(SeedRewrite(seedTestFixture(t, "qits-network-access-service.Dockerfile")),
		"qits-network-access-service/docker/Dockerfile", nil))

	seedTestContains(t, rewritten,
		"RUN --mount=type=bind,from=qits-m2,target=/qits-m2 \\\n"+
			"    --mount=type=secret,id=qits-client-id \\\n",
		"export QITS_MAVEN_REPOSITORY_URL=\"file:///qits-m2\"; \\",
		"export QITS_MAVEN_CENTRAL_URL=\"https://repo.maven.apache.org/maven2\"; \\",
		"-Dqits.maven.repository.url=\"$QITS_MAVEN_REPOSITORY_URL\"",
		// The wrapper's own RUN resolves nothing of the platform and is left alone.
		"RUN MAVEN_OPTS=\"-Xmx384m\" ./mvnw --version\n")
	if got := seedTestCount(rewritten, seedM2Mount); got != 1 {
		t.Errorf("%d mounts", got)
	}
}

// qits-containers-service: the inline VAR=value ./mvnw form, with the registry also spelled out
// literally on -Dqits.maven.repository.url — the shape qits-edge has too. Both spellings come back
// local.
func TestSeedDockerfileTheContainersServiceInlineFormIsRewrittenToo(t *testing.T) {
	rewritten := seedTestOK(t)(SeedLocalMaven(SeedRewrite(seedTestFixture(t, "qits-containers-service.Dockerfile")),
		"qits-containers-service/docker/Dockerfile", nil))

	seedTestContains(t, rewritten,
		"RUN --mount=type=bind,from=qits-m2,target=/qits-m2 \\\n"+
			"    --mount=type=secret,id=qits-client-id \\\n",
		"    QITS_MAVEN_REPOSITORY_URL=\"file:///qits-m2\" \\\n",
		"    QITS_MAVEN_CENTRAL_URL=\"https://repo.maven.apache.org/maven2\" \\\n",
		"-Dqits.maven.repository.url=\"file:///qits-m2\" \\\n")
	if got := seedTestCount(rewritten, seedM2Mount); got != 1 {
		t.Errorf("%d mounts", got)
	}
	seedTestNoPlatformHost(t, rewritten, nil)
}

// Unified registry Maven Central URLs are also rewritten back to upstream during seed.
func TestSeedDockerfileLocalMavenRewritesUnifiedCentralUrlToo(t *testing.T) {
	rewritten := seedTestOK(t)(SeedLocalMaven(SeedRewrite(`RUN QITS_MAVEN_REPOSITORY_URL="https://registry.qits.${QITS_DOMAIN}/artifacts/maven/maven" \
    QITS_MAVEN_CENTRAL_URL="https://registry.qits.${QITS_DOMAIN}/artifacts/maven/central" \
    ./mvnw package
`), "x/docker/Dockerfile", nil))

	seedTestContains(t, rewritten, "QITS_MAVEN_REPOSITORY_URL=\"file:///qits-m2\"",
		"QITS_MAVEN_CENTRAL_URL=\"https://repo.maven.apache.org/maven2\"")
	seedTestNoPlatformHost(t, rewritten, nil)
}

// qits-network-access-service: a Maven build AND a Go stage (qits-2830). The Maven RUN is
// rewritten as every service's is; the Go stage's download, which fetched through both platform
// hosts with a netrc, becomes one download per module directory from proxy.golang.org. It pins no
// platform Go module, so no build RUN needs the volume.
func TestSeedDockerfileTheNetworkAccessServicesGoStageDownloadsFromUpstream(t *testing.T) {
	rewritten := seedTestOK(t)(SeedLocalMaven(SeedRewrite(seedTestFixture(t, "qits-network-access-service.Dockerfile")),
		"qits-network-access-service/docker/Dockerfile", nil))

	seedTestContains(t, rewritten, "export QITS_MAVEN_REPOSITORY_URL=\"file:///qits-m2\"; \\",
		"RUN set -eu; \\\n    (cd access-client && GOPROXY=https://proxy.golang.org,off"+
			" go mod download) && (cd tools/sbom && GOPROXY=https://proxy.golang.org,off"+
			" go mod download)\n",
		"FROM docker.io/library/golang:", "GOPROXY=off go build -trimpath")
	seedTestLacks(t, rewritten, "qits-netrc")
	if got := seedTestCount(rewritten, seedM2Mount); got != 1 {
		t.Errorf("%d mounts", got)
	}
	seedTestNoPlatformHost(t, rewritten, nil)
}

// Per-directory downloads with platform Go modules are a shape the rewrite cannot place yet.
func TestSeedDockerfilePerDirectoryDownloadsWithPlatformModulesAreRefused(t *testing.T) {
	_, err := SeedLocalGo("FROM golang:1 AS build\nRUN (cd a && go mod download)\n", "x/docker/Dockerfile",
		seedTestGoModules(t))
	seedTestRefused(t, err, "per directory")
}

// Cutting a file into instructions loses nothing: the pieces are the file again.
func TestSeedDockerfileTheInstructionsAreTheWholeFile(t *testing.T) {
	for _, name := range []string{"qits-network-access-service.Dockerfile",
		"qits-containers-service.Dockerfile", "qits-mirror-node-daemon.Dockerfile"} {
		dockerfile := seedTestFixture(t, name)
		if got := strings.Join(seedInstructions(dockerfile), ""); got != dockerfile {
			t.Errorf("%s does not come back whole", name)
		}
	}
}

// A Dockerfile that stopped deriving the registry url is a REFUSAL, not a quiet build. Whatever
// it does instead, the rewrite cannot know it resolves from the volume, and a build that ran
// anyway could be resolving from the live platform.
func TestSeedDockerfileAServiceDockerfileWithNoRegistryUrlStopsTheBuild(t *testing.T) {
	_, err := SeedLocalMaven(`FROM quay.io/quarkus/ubi9-quarkus-mandrel-builder-image:jdk-25 AS build
RUN ./mvnw -B -ntp -s .qits-maven-settings.xml package -Dnative \
      -Dqits.maven.repository.url="$SOMEWHERE_ELSE"
`, "qits-x/docker/Dockerfile", nil)
	seedTestRefused(t, err, "qits-x/docker/Dockerfile", "https://registry.qits.$QITS_DOMAIN/artifacts/maven/maven")
}

// And so is a platform host the rewrite did not account for, in any build step — here a second
// RUN that fetches from the npm registry, and an ADD from the mirror.
func TestSeedDockerfileAPlatformHostLeftInABuildStepStopsTheBuild(t *testing.T) {
	_, err := SeedLocalMaven(`RUN export QITS_MAVEN_REPOSITORY_URL="https://registry.qits.$QITS_DOMAIN/artifacts/maven/maven"; \
    ./mvnw package
RUN curl -fsS https://registry.qits.$QITS_DOMAIN/artifacts/npm/npm/x.tgz
`, "qits-x/docker/Dockerfile", nil)
	seedTestRefused(t, err, "qits-x/docker/Dockerfile", "registry.qits.", "artifacts/npm/npm")

	_, err = SeedLocalMaven(`RUN QITS_MAVEN_REPOSITORY_URL="https://registry.qits.${QITS_DOMAIN}/artifacts/maven/maven" ./mvnw package
ADD https://mirror.qits.${QITS_DOMAIN}/mirror/x.tgz /x.tgz
`, "qits-y/docker/Dockerfile", nil)
	seedTestRefused(t, err, "mirror.qits.")
}

// Only what a build executes or fetches is asked about: a comment, an ARG default and a FROM line
// (the mirror rewrite's business) may name the hosts.
func TestSeedDockerfileCommentsArgsAndFromLinesAreNotBuildSteps(t *testing.T) {
	dockerfile := `# resolves https://registry.qits.$QITS_DOMAIN/artifacts/maven/maven
ARG MUSL_URL=https://registry.qits.${QITS_DOMAIN}/artifacts/maven/maven/x.tgz
FROM mirror.qits.${QITS_DOMAIN}/hub/library/postgres:18.4
RUN echo ok \
    # a comment inside a RUN about mirror.qits.$QITS_DOMAIN
    && true
`
	if got := seedTestOK(t)(SeedRefuseServers(dockerfile, "qits-database-oci/Dockerfile")); got != dockerfile {
		t.Error(got)
	}
}

// A stage a build exports by name has to be there.
func TestSeedDockerfileAMissingExportStageStopsTheBuild(t *testing.T) {
	if got := seedTestOK(t)(SeedRequireStage("FROM a as Binary\n", "f", "binary")); got != "FROM a as Binary\n" {
		t.Error(got)
	}
	_, err := SeedRequireStage("FROM a AS b\n", "x/Dockerfile", "c")
	seedTestRefused(t, err, "x/Dockerfile has no `FROM … AS c` stage")
}

const seedTestToolchainOrigin = "qits-mirror-node-daemon/docker/Dockerfile"

// The toolchain stage of a native build: each ADD $<NAME>_URL becomes a copy out of the volume,
// at the Maven path seed-toolchain deployed the tarball under. The ARG defaults stay and go
// unread.
func TestSeedDockerfileTheNativeBuildCopiesItsTarballsOutOfTheLocalRepository(t *testing.T) {
	committed := seedTestFixture(t, "qits-mirror-node-daemon.Dockerfile")
	tarballs, err := ReadMuslToolchain(committed, seedTestToolchainOrigin)
	if err != nil {
		t.Fatal(err)
	}

	maven := seedTestOK(t)(SeedLocalMaven(SeedRewrite(committed), seedTestToolchainOrigin, nil))
	rewritten := seedTestOK(t)(SeedLocalToolchain(maven, seedTestToolchainOrigin, tarballs))

	seedTestContains(t, rewritten,
		"\nCOPY --from=qits-m2 /eu/wohlben/qits/toolchain/x86_64-linux-musl-native/"+
			"11.2.1/x86_64-linux-musl-native-11.2.1.tgz /musl.tgz\n",
		"\nCOPY --from=qits-m2 /eu/wohlben/qits/toolchain/zlib/1.3.1/"+
			"zlib-1.3.1.tar.gz /zlib.tar.gz\n")
	for _, line := range seedTestBuildLines(rewritten) {
		if strings.HasPrefix(line, "ADD ") {
			t.Errorf("an ADD is left: %s", line)
		}
	}
	// The base is quay.io's, through the ARG the FROM reads.
	seedTestContains(t, rewritten, "\nARG TOOLCHAIN_BASE=quay.io/quarkus/")
	if got := seedTestOK(t)(SeedRefusePlatformBases(rewritten, seedTestToolchainOrigin)); got != rewritten {
		t.Error("refusePlatformBases changed the file")
	}
}

// A tarball whose ADD is gone, or an ADD of a URL the rewrite does not know, is a refusal.
func TestSeedDockerfileAToolchainStageTheRewriteCannotMatchStopsTheBuild(t *testing.T) {
	committed := seedTestFixture(t, "qits-mirror-node-daemon.Dockerfile")
	tarballs, err := ReadMuslToolchain(committed, seedTestToolchainOrigin)
	if err != nil {
		t.Fatal(err)
	}

	noZlibAdd := strings.ReplaceAll(committed, "ADD $ZLIB_URL /zlib.tar.gz\n", "")
	_, err = SeedLocalToolchain(noZlibAdd, seedTestToolchainOrigin, tarballs)
	seedTestRefused(t, err, seedTestToolchainOrigin, "ADD $ZLIB_URL")

	extraAdd := strings.ReplaceAll(committed, "ADD $ZLIB_URL /zlib.tar.gz\n",
		"ADD $ZLIB_URL /zlib.tar.gz\nADD ${LIBFFI_URL} /libffi.tar.gz\n")
	_, err = SeedLocalToolchain(extraAdd, seedTestToolchainOrigin, tarballs)
	seedTestRefused(t, err, "LIBFFI_URL")
}

// --- platform-built bases (qits-889) -------------------------------------------------------

const seedTestWorkspace = `ARG QITS_DOMAIN=wohlben.eu
ARG WORKSPACE_BASE=registry.qits.${QITS_DOMAIN}/qits/workspace-base:2026.1030.75245
FROM mirror.qits.${QITS_DOMAIN}/quay/quarkus/ubi9-quarkus-mandrel-builder-image:jdk-25 AS build
RUN ./mvnw package
FROM ${WORKSPACE_BASE}
COPY --from=build /src/a /usr/local/bin/a
`

// The committed default of a base argument, and the tag the boot builds that base at.
func TestSeedDockerfileTheBaseAFileNamesIsReadFromItsArgument(t *testing.T) {
	if got, ok := SeedArgDefault(seedTestWorkspace, "WORKSPACE_BASE"); !ok ||
		got != "registry.qits.${QITS_DOMAIN}/qits/workspace-base:2026.1030.75245" {
		t.Error(got)
	}
	if _, ok := SeedArgDefault(seedTestWorkspace, "NOPE"); ok {
		t.Error("NOPE has a default")
	}
	if got, ok := SeedTagOf("registry.qits.${QITS_DOMAIN}/qits/workspace-base:1.2"); !ok || got != "1.2" {
		t.Error(got)
	}
	if _, ok := SeedTagOf("localhost:5000/qits/x"); ok {
		t.Error("localhost:5000/qits/x has a tag")
	}
	if _, ok := SeedTagOf(""); ok {
		t.Error("nothing has a tag")
	}
}

// A platform-built base is pointed at this run's build: the argument's default becomes the local
// reference, the FROM reads it, and no stage starts from a platform registry any more. Before the
// rewrite the same file is refused, naming the stage.
func TestSeedDockerfileAPlatformBuiltBaseIsTakenFromThisRunsBuild(t *testing.T) {
	local := seedTestOK(t)(SeedLocalBase(SeedRewrite(seedTestWorkspace), "wd", "WORKSPACE_BASE",
		"qits/workspace-base:2026.1030.75245"))

	seedTestContains(t, local, "ARG WORKSPACE_BASE=qits/workspace-base:2026.1030.75245\n",
		"FROM quay.io/quarkus/ubi9-quarkus-mandrel-builder-image:jdk-25 AS build")
	seedTestLacks(t, local, "registry.qits.")
	if got := seedTestOK(t)(SeedRefusePlatformBases(local, "wd")); got != local {
		t.Error("refusePlatformBases changed the file")
	}
	_, err := SeedRefusePlatformBases(SeedRewrite(seedTestWorkspace), "wd")
	seedTestRefused(t, err, "wd still starts a stage from registry.qits.", "FROM ${WORKSPACE_BASE}")
}

// A base argument with no default gets this run's build as its default (qits-4061:
// release-tools.Dockerfile's ARG CI_SLOT_IMAGE); one with a default is rewritten like
// SeedLocalBase, and one that is not declared is refused.
func TestSeedDockerfileABaseArgumentWithNoDefaultIsGivenThisRunsBuild(t *testing.T) {
	if got := seedTestOK(t)(SeedLocalBaseUnset("ARG CI_SLOT_IMAGE\nFROM ${CI_SLOT_IMAGE}\n", "rt",
		"CI_SLOT_IMAGE", "qits/build-images/ci-slot:latest")); got !=
		"ARG CI_SLOT_IMAGE=qits/build-images/ci-slot:latest\nFROM ${CI_SLOT_IMAGE}\n" {
		t.Error(got)
	}
	if got := seedTestOK(t)(SeedLocalBaseUnset("ARG B=registry.qits.x/b:1\nFROM ${B}\n", "rt", "B",
		"qits/b:latest")); got != "ARG B=qits/b:latest\nFROM ${B}\n" {
		t.Error(got)
	}
	_, err := SeedLocalBaseUnset("FROM x\n", "rt", "B", "qits/b:1")
	seedTestRefused(t, err, "rt declares no `ARG B=<image>`")
}

// A file with no default for the argument changed shape, and the rewrite says so.
func TestSeedDockerfileABaseArgumentThatIsGoneIsRefused(t *testing.T) {
	_, err := SeedLocalBase("FROM ${X}\n", "editor", "WORKSPACE_IMAGE", "qits/workspace:1")
	seedTestRefused(t, err, "editor declares no `ARG WORKSPACE_IMAGE=<image>`")
}

// A stage FROM a mirror the rewrite does not know is refused the same way.
func TestSeedDockerfileAStageFromAnUnknownMirrorIsRefused(t *testing.T) {
	_, err := SeedRefusePlatformBases("FROM mirror.qits.${QITS_DOMAIN}/elsewhere/x:1\n", "f")
	seedTestRefused(t, err, "mirror.qits.")
}

// A name under the reserved domain example is no server; every other one is refused.
func TestSeedDockerfileOnlyAnExampleHostMayStayInABuildStep(t *testing.T) {
	example := "RUN test x = https://registry.qits.t.example/artifacts\n"
	if got := seedTestOK(t)(SeedRefuseServers(example, "f")); got != example {
		t.Error(got)
	}
	for _, host := range []string{"registry.qits.${QITS_DOMAIN}", "mirror.qits.wohlben.eu",
		"registry.qits.example.com", "registry.qits.t.example registry.qits.wohlben.eu"} {
		if _, err := SeedRefuseServers("RUN curl "+host+"\n", "f"); err == nil {
			t.Errorf("%s passed", host)
		}
	}
}

// SeedLocalCli replaces the RUN that downloads the qits binary (qits-4393); a file that neither
// downloads nor copies it is refused. (No Java case of its own: SeedPhasesTest drives it.)
func TestSeedDockerfileTheCliIsCopiedFromTheBuildContext(t *testing.T) {
	got := seedTestOK(t)(SeedLocalCli("FROM x\nRUN curl -fsS https://registry.qits.${QITS_DOMAIN}"+
		"/artifacts/daemons/qits-platform-access-cli/1/qits -o /usr/local/bin/qits\n", "w", "2026.1.2"))
	if want := "FROM x\nCOPY --chmod=0755 qits /usr/local/bin/qits\n" +
		"RUN qits --help >/dev/null && echo \"qits=2026.1.2\" > /etc/qits-cli-version\n"; got != want {
		t.Errorf("got %q", got)
	}
	_, err := SeedLocalCli("FROM x\n", "w", "1")
	seedTestRefused(t, err, "w neither downloads nor copies the qits binary")
}

func goseedSeen(module model.GoModule) string {
	seen, err := module.Seen("/qits-m2")
	if err != nil {
		return "error: " + err.Error()
	}
	return seen
}
