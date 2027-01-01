package phases

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/graph"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// sharedGoServiceDockerfileFixture is qits-release-service/internal/dsl/goservice/Dockerfile
// (qits-3026, qrels-rr-543).
const sharedGoServiceDockerfileFixture = `# Shared go-service Dockerfile (qits-3026): one static Go binary on UBI minimal.
ARG QITS_DOMAIN=wohlben.eu

# --- build: the static binary -----------------------------------------------------------------
FROM registry.qits.${QITS_DOMAIN}/hub/library/golang:1.27 AS build
ARG QITS_DOMAIN
ARG GOPROXY
ARG GONOSUMDB
ARG QITS_VERSION_VAR=""
ARG QITS_VERSION=dev
ENV CGO_ENABLED=0 GOTOOLCHAIN=local
WORKDIR /src
COPY . .
RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    --mount=type=secret,id=qits-client-id \
    --mount=type=secret,id=qits-client-secret \
    set -eu; \
    GOPROXY="${GOPROXY:-https://registry.qits.$QITS_DOMAIN/artifacts/go/go,https://registry.qits.$QITS_DOMAIN/artifacts/go/golang,off}"; \
    GONOSUMDB="${GONOSUMDB:-qits.$QITS_DOMAIN}"; \
    export GOPROXY GONOSUMDB; \
    id="$(cat /run/secrets/qits-client-id 2>/dev/null || true)"; \
    secret="$(cat /run/secrets/qits-client-secret 2>/dev/null || true)"; \
    if [ -n "$secret" ]; then \
      NETRC=/tmp/qits-netrc; export NETRC; \
      (umask 077; printf 'machine registry.qits.%s login %s password %s\n' \
        "$QITS_DOMAIN" "$id" "$secret" > "$NETRC"); \
    fi; \
    status=0; \
    go mod download || status=$?; \
    rm -f /tmp/qits-netrc; \
    [ "$status" = 0 ] || exit "$status"; \
    GOPROXY=off go build -trimpath -ldflags "-s -w${QITS_VERSION_VAR:+ -X ${QITS_VERSION_VAR}=${QITS_VERSION:-dev}}" -o /out/service .

# --- runtime ------------------------------------------------------------------------------------
FROM registry.qits.${QITS_DOMAIN}/redhat/ubi9/ubi-minimal:9.6
ARG QITS_RUNTIME_PACKAGES=""
ARG QITS_RUNTIME_DIRS=""
WORKDIR /work

RUN set -euf; \
    if [ -n "$QITS_RUNTIME_PACKAGES" ]; then \
      microdnf install -y --nodocs --setopt=install_weak_deps=0 $QITS_RUNTIME_PACKAGES; \
      microdnf clean all; \
    fi; \
    curl --version >/dev/null; \
    for spec in $QITS_RUNTIME_DIRS; do \
      dir="${spec%:*}"; \
      mode="${spec##*:}"; \
      [ -n "$dir" ] && [ -n "$mode" ] && [ "$dir" != "$spec" ]; \
      mkdir -p "$dir"; \
      chown 1001:root "$dir"; \
      chmod "$mode" "$dir"; \
    done

COPY --from=build --chown=1001:root /out/service /work/service

ENV HOME=/tmp
EXPOSE 8080 443
USER 1001
ENTRYPOINT ["/work/service"]
`

const repoGoServiceDockerfileFixture = `ARG QITS_DOMAIN=wohlben.eu
FROM registry.qits.${QITS_DOMAIN}/hub/library/golang:1.27 AS build
WORKDIR /src
COPY . .
RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    set -eu; \
    GOPROXY="https://registry.qits.$QITS_DOMAIN/artifacts/go/go,off"; \
    go mod download; \
    GOPROXY=off go build -trimpath -ldflags '-s -w' -o /out/repo-owned .

FROM registry.qits.${QITS_DOMAIN}/redhat/ubi9/ubi-minimal:9.6
COPY --from=build --chown=1001:root /out/repo-owned /work/repo-owned
ENTRYPOINT ["/work/repo-owned"]
`

func writeSeedRepoFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func seedReleaseRepoFixture(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "qits-release-service")
	writeSeedRepoFiles(t, dir, map[string]string{
		SeedGoServiceDockerfilePath: sharedGoServiceDockerfileFixture,
	})
	return dir
}

const sampleGoModFixture = `module qits.wohlben.eu/qits-events-goservice

go 1.27

require qits.wohlben.eu/qits-integrations-golib v0.20261231.120000
`

// Standard go-service with no docker/Dockerfile uses the shared Dockerfile from
// qits-release-service, rewritten through SeedRewrite + SeedLocalGo + SeedRefuseServers.
func TestSeedImageBuildStandardGoServiceUsesSharedDockerfile(t *testing.T) {
	releaseRepo := seedReleaseRepoFixture(t)
	repo := filepath.Join(t.TempDir(), "qits-events-goservice")
	writeSeedRepoFiles(t, repo, map[string]string{
		"go.mod": sampleGoModFixture,
		graph.ReleasePath: `archetype: go-service
artifacts:
  - { type: docker, name: qits/qits-events-goservice, sbom: .sbom/sbom.json }
`,
	})

	plan, err := seedSeedImageBuild(model.Events, repo, releaseRepo, "example.org", "")
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Shared {
		t.Fatal("expected Shared = true when docker/Dockerfile is absent")
	}
	if len(plan.BuildArgs) != 0 {
		t.Errorf("BuildArgs = %v, want empty", plan.BuildArgs)
	}
	seedWsNoPlatformHost(t, plan.Dockerfile)
	seedWsContains(t, plan.Dockerfile,
		"FROM docker.io/library/golang:1.27 AS build",
		"FROM registry.access.redhat.com/ubi9/ubi-minimal:9.6",
		"go mod edit -replace=qits.wohlben.eu/qits-integrations-golib=/qits-m2/go/qits-integrations-golib@2026.1231.120000",
		"GOPROXY=https://proxy.golang.org,off go mod download",
		`GOPROXY=off go build -trimpath -ldflags "-s -w${QITS_VERSION_VAR:+ -X ${QITS_VERSION_VAR}=${QITS_VERSION:-dev}}" -o /out/service .`,
		`ENTRYPOINT ["/work/service"]`,
	)
	if _, err := platform.SeedRefuseServers(plan.Dockerfile, plan.Origin); err != nil {
		t.Errorf("SeedRefuseServers failed: %v", err)
	}
	if _, err := platform.SeedRefusePlatformBases(plan.Dockerfile, plan.Origin); err != nil {
		t.Errorf("SeedRefusePlatformBases failed: %v", err)
	}
}

// A go-service declaring runtime-packages, runtime-dirs, version-var, and args uses the shared
// Dockerfile (even if a stray docker/Dockerfile sits on disk) and produces the exact --build-arg
// flags expected by internal/dsl/goservice/Dockerfile.
func TestSeedImageBuildGoServiceOptionsAndBuildArgs(t *testing.T) {
	releaseRepo := seedReleaseRepoFixture(t)
	repo := filepath.Join(t.TempDir(), "qits-githost-goservice")
	writeSeedRepoFiles(t, repo, map[string]string{
		"go.mod":            sampleGoModFixture,
		"docker/Dockerfile": repoGoServiceDockerfileFixture,
		graph.ReleasePath: `archetype: go-service
artifacts:
  - type: docker
    name: qits/qits-githost-goservice
    sbom: .sbom/sbom.json
    build:
      runtime-packages:
        - git-core
        - openssh-clients
      runtime-dirs:
        - /data:0770
        - /git-cache:0775
      version-var: main.Version
      args:
        CUSTOM_DOMAIN: "registry.qits.${QITS_DOMAIN}"
        CUSTOM_VER: "rel-${VERSION}"
`,
	})

	// Unstamped cold seed build (:latest): QITS_VERSION is omitted so Dockerfile defaults to dev,
	// while ${VERSION} inside explicit args substitutes to "dev".
	plan, err := seedSeedImageBuild(model.Githost, repo, releaseRepo, "example.org", "")
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Shared {
		t.Fatal("expected Shared = true when go-service options are set")
	}
	wantUnstamped := []string{
		"CUSTOM_DOMAIN=registry.qits.example.org",
		"CUSTOM_VER=rel-dev",
		"QITS_RUNTIME_DIRS=/data:0770 /git-cache:0775",
		"QITS_RUNTIME_PACKAGES=git-core openssh-clients",
		"QITS_VERSION_VAR=main.Version",
	}
	if !reflect.DeepEqual(plan.BuildArgs, wantUnstamped) {
		t.Errorf("unstamped BuildArgs = %v, want %v", plan.BuildArgs, wantUnstamped)
	}
	seedWsNoPlatformHost(t, plan.Dockerfile)
	seedWsContains(t, plan.Dockerfile, `ENTRYPOINT ["/work/service"]`)

	// Stamped release build (e.g., pinnedReleaseImages): QITS_VERSION is populated automatically.
	stamped, err := seedSeedImageBuild(model.Githost, repo, releaseRepo, "example.org", "2026.1231.123456")
	if err != nil {
		t.Fatal(err)
	}
	wantStamped := []string{
		"CUSTOM_DOMAIN=registry.qits.example.org",
		"CUSTOM_VER=rel-2026.1231.123456",
		"QITS_RUNTIME_DIRS=/data:0770 /git-cache:0775",
		"QITS_RUNTIME_PACKAGES=git-core openssh-clients",
		"QITS_VERSION=2026.1231.123456",
		"QITS_VERSION_VAR=main.Version",
	}
	if !reflect.DeepEqual(stamped.BuildArgs, wantStamped) {
		t.Errorf("stamped BuildArgs = %v, want %v", stamped.BuildArgs, wantStamped)
	}

	// Explicit QITS_VERSION in args overrides the default stamped version.
	writeSeedRepoFiles(t, repo, map[string]string{
		graph.ReleasePath: `archetype: go-service
artifacts:
  - type: docker
    name: qits/qits-githost-goservice
    sbom: .sbom/sbom.json
    build:
      version-var: main.Version
      args:
        QITS_VERSION: "custom-override"
`,
	})
	override, err := seedSeedImageBuild(model.Githost, repo, releaseRepo, "example.org", "2026.1231.123456")
	if err != nil {
		t.Fatal(err)
	}
	wantOverride := []string{
		"QITS_VERSION=custom-override",
		"QITS_VERSION_VAR=main.Version",
	}
	if !reflect.DeepEqual(override.BuildArgs, wantOverride) {
		t.Errorf("override BuildArgs = %v, want %v", override.BuildArgs, wantOverride)
	}
}

// Explicit build.dockerfile selects the repository-owned Dockerfile instead of the shared one.
func TestSeedImageBuildExplicitDockerfileUsesRepoFile(t *testing.T) {
	releaseRepo := seedReleaseRepoFixture(t)
	repo := filepath.Join(t.TempDir(), "qits-workspaces-goservice")
	writeSeedRepoFiles(t, repo, map[string]string{
		"go.mod":            sampleGoModFixture,
		"docker/Dockerfile": repoGoServiceDockerfileFixture,
		graph.ReleasePath: `archetype: go-service
artifacts:
  - type: docker
    name: qits/qits-workspaces-goservice
    sbom: .sbom/sbom.json
    build:
      dockerfile: docker/Dockerfile
`,
	})

	plan, err := seedSeedImageBuild(model.Workspaces, repo, releaseRepo, "example.org", "")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Shared {
		t.Fatal("expected Shared = false when build.dockerfile is explicitly set")
	}
	seedWsContains(t, plan.Dockerfile, `ENTRYPOINT ["/work/repo-owned"]`)
	if strings.Contains(plan.Dockerfile, `ENTRYPOINT ["/work/service"]`) {
		t.Errorf("unexpected shared Dockerfile content:\n%s", plan.Dockerfile)
	}

	// Combining build.dockerfile with shared go-service options is refused.
	writeSeedRepoFiles(t, repo, map[string]string{
		graph.ReleasePath: `archetype: go-service
artifacts:
  - type: docker
    name: qits/qits-workspaces-goservice
    build:
      dockerfile: docker/Dockerfile
      runtime-packages: [git-core]
`,
	})
	if _, err := seedSeedImageBuild(model.Workspaces, repo, releaseRepo, "example.org", ""); err == nil ||
		!strings.Contains(err.Error(), "cannot combine dockerfile:") {
		t.Errorf("expected refusal for dockerfile + runtime-packages, got %v", err)
	}
}

// A go-service without build.dockerfile ignores any stray docker/Dockerfile on disk and always
// uses the shared go-service Dockerfile from qits-release-service (matching qits-release-service's
// enforced rule from qits-3026).
func TestSeedImageBuildGoServiceIgnoresStrayRepoDockerfile(t *testing.T) {
	releaseRepo := seedReleaseRepoFixture(t)
	repo := filepath.Join(t.TempDir(), "qits-artifacts-goservice")
	writeSeedRepoFiles(t, repo, map[string]string{
		"go.mod":            sampleGoModFixture,
		"docker/Dockerfile": repoGoServiceDockerfileFixture,
		graph.ReleasePath: `archetype: go-service
artifacts:
  - { type: docker, name: qits/qits-artifacts-goservice, sbom: .sbom/sbom.json }
`,
	})

	plan, err := seedSeedImageBuild(model.Artifacts, repo, releaseRepo, "example.org", "")
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Shared {
		t.Fatal("expected Shared = true even when a stray docker/Dockerfile exists on disk")
	}
	if len(plan.BuildArgs) != 0 {
		t.Errorf("BuildArgs = %v, want empty", plan.BuildArgs)
	}
	seedWsContains(t, plan.Dockerfile, `ENTRYPOINT ["/work/service"]`)
	if strings.Contains(plan.Dockerfile, `ENTRYPOINT ["/work/repo-owned"]`) {
		t.Errorf("unexpected stray docker/Dockerfile content:\n%s", plan.Dockerfile)
	}
}

// Historical pinned release tags (seed-image-release-pinned) still honor a pre-qits-3026
// docker/Dockerfile committed at that tag when no shared go-service options are set, while
// post-qits-3026 tags use the shared Dockerfile.
func TestSeedImageBuildHistoricalPinnedTag(t *testing.T) {
	releaseRepo := seedReleaseRepoFixture(t)

	// Pre-qits-3026 tag of qits-release-service: docker/Dockerfile exists and no version-var.
	preMigration := filepath.Join(t.TempDir(), "qits-release-service@pre")
	writeSeedRepoFiles(t, preMigration, map[string]string{
		"go.mod":            sampleGoModFixture,
		"docker/Dockerfile": repoGoServiceDockerfileFixture,
		graph.ReleasePath: `archetype: go-service
artifacts:
  - type: docker
    name: qits/qits-release
    sbom: .sbom/sbom.json
    build:
      args:
        QITS_VERSION: "${VERSION}"
`,
	})
	prePlan, err := seedHistoricalImageBuild(model.Release, preMigration, releaseRepo, "example.org", "2027.101.113048")
	if err != nil {
		t.Fatal(err)
	}
	if prePlan.Shared {
		t.Fatal("expected Shared = false for pre-qits-3026 historical pinned tag with docker/Dockerfile")
	}
	if !reflect.DeepEqual(prePlan.BuildArgs, []string{"QITS_VERSION=2027.101.113048"}) {
		t.Errorf("prePlan.BuildArgs = %v", prePlan.BuildArgs)
	}
	seedWsContains(t, prePlan.Dockerfile, `ENTRYPOINT ["/work/repo-owned"]`)

	// Post-qits-3026 tag of qits-release-service: docker/Dockerfile deleted, version-var set.
	postMigration := filepath.Join(t.TempDir(), "qits-release-service@post")
	writeSeedRepoFiles(t, postMigration, map[string]string{
		"go.mod":                    sampleGoModFixture,
		SeedGoServiceDockerfilePath: sharedGoServiceDockerfileFixture,
		graph.ReleasePath: `archetype: go-service
artifacts:
  - type: docker
    name: qits/qits-release
    sbom: .sbom/sbom.json
    build:
      version-var: qits.wohlben.eu/qits-release-service/internal/buildinfo.Version
`,
	})
	postPlan, err := seedHistoricalImageBuild(model.Release, postMigration, releaseRepo, "example.org", "2027.101.120000")
	if err != nil {
		t.Fatal(err)
	}
	if !postPlan.Shared {
		t.Fatal("expected Shared = true for post-qits-3026 historical pinned tag")
	}
	wantPostArgs := []string{
		"QITS_VERSION=2027.101.120000",
		"QITS_VERSION_VAR=qits.wohlben.eu/qits-release-service/internal/buildinfo.Version",
	}
	if !reflect.DeepEqual(postPlan.BuildArgs, wantPostArgs) {
		t.Errorf("postPlan.BuildArgs = %v, want %v", postPlan.BuildArgs, wantPostArgs)
	}
	seedWsContains(t, postPlan.Dockerfile, `ENTRYPOINT ["/work/service"]`)
}

// goSeedImage forwards the resolved --build-arg options from .config/qits/release.yml into the
// buildctl command.
func TestSeedGoSeedImagePassesResolvedBuildArgsToBuildctl(t *testing.T) {
	temp := t.TempDir()
	src := filepath.Join(temp, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		return proctest.OK("cid")
	})
	b := testBoot(t, map[string]string{"QITS_DOMAIN": "example.org", "QITS_PUBLIC_IP": "203.0.113.7", "QITS_SRC": src}, runner, nil)
	b.State.WrapperDir = temp
	b.State.SrcDir = src

	writeSeedRepoFiles(t, b.State.RepoDir(model.Release), map[string]string{
		SeedGoServiceDockerfilePath: sharedGoServiceDockerfileFixture,
	})
	eventsRepo := b.State.RepoDir(model.Events)
	writeSeedRepoFiles(t, eventsRepo, map[string]string{
		"go.mod": "module qits.wohlben.eu/qits-events-goservice\n\ngo 1.27\n",
		graph.ReleasePath: `archetype: go-service
artifacts:
  - type: docker
    name: qits/qits-events-goservice
    sbom: .sbom/sbom.json
    build:
      runtime-packages: [git-core, jq]
      runtime-dirs: [/data:0770]
      version-var: main.Version
`,
	})

	if err := newSeedPhases(b).goSeedImage(context.Background(), &recorder{}, model.Events, eventsRepo); err != nil {
		t.Fatal(err)
	}
	var buildLine []string
	for _, argv := range runner.Argv {
		if seedContains(argv, "buildctl") {
			buildLine = argv
			break
		}
	}
	if len(buildLine) == 0 {
		t.Fatalf("no buildctl invocation in %v", runner.Lines())
	}
	for _, want := range []string{
		"build-arg:QITS_RUNTIME_DIRS=/data:0770",
		"build-arg:QITS_RUNTIME_PACKAGES=git-core jq",
		"build-arg:QITS_VERSION_VAR=main.Version",
	} {
		if !seedContains(buildLine, want) {
			t.Errorf("buildctl argv missing %q:\n%v", want, buildLine)
		}
	}
}
