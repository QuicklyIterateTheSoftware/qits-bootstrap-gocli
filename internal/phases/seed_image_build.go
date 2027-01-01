package phases

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/graph"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

const (
	// SeedGoServiceArchetype is the release.yml archetype whose shared Dockerfile lives in
	// qits-release-service (qits-3026).
	SeedGoServiceArchetype = "go-service"

	// SeedGoServiceDockerfilePath is the shared go-service Dockerfile inside qits-release-service
	// (qits-3026).
	SeedGoServiceDockerfilePath = "internal/dsl/goservice/Dockerfile"

	// Build args read by the shared go-service Dockerfile, populated from .config/qits/release.yml
	// (qits-3026).
	SeedGoServiceRuntimePackagesArg = "QITS_RUNTIME_PACKAGES"
	SeedGoServiceRuntimeDirsArg     = "QITS_RUNTIME_DIRS"
	SeedGoServiceVersionVarArg      = "QITS_VERSION_VAR"
	SeedGoServiceVersionArg         = "QITS_VERSION"
)

type seedReleaseBuildConfig struct {
	Archetype string
	Build     *seedImageBuildDecl
}

type seedImageBuildDecl struct {
	Dockerfile      string            `yaml:"dockerfile"`
	RuntimePackages []string          `yaml:"runtime-packages"`
	RuntimeDirs     []string          `yaml:"runtime-dirs"`
	VersionVar      string            `yaml:"version-var"`
	Args            map[string]string `yaml:"args"`
}

func (b *seedImageBuildDecl) hasGoServiceOptions() bool {
	return b != nil && (len(b.RuntimePackages) > 0 || len(b.RuntimeDirs) > 0 || strings.TrimSpace(b.VersionVar) != "")
}

// seedImageBuildPlan is the cold-bootstrap Dockerfile text (rewritten to avoid platform servers)
// and sorted KEY=VALUE --build-arg entries for one seed image build.
type seedImageBuildPlan struct {
	Dockerfile string
	BuildArgs  []string
	Origin     string
	Shared     bool
}

// seedImageBuildPlan resolves the Dockerfile and build args for a seed image from the boot's
// checkouts. version is the release tag being built, or "" for a cold seed :latest build.
func (s *seedPhases) seedImageBuildPlan(name, repo, version string) (seedImageBuildPlan, error) {
	domain, _, _ := config.DomainNameOf(s.boot.Config)
	return seedSeedImageBuild(name, repo, s.boot.State.RepoDir(model.Release), domain, version)
}

// seedPinnedImageBuildPlan resolves the Dockerfile and build args for a historical pinned release
// tag (seed-image-release-pinned). Unlike seedImageBuildPlan, it honors a pre-qits-3026
// docker/Dockerfile committed at that historical tag when no shared go-service build options are
// declared.
func (s *seedPhases) seedPinnedImageBuildPlan(name, repo, version string) (seedImageBuildPlan, error) {
	domain, _, _ := config.DomainNameOf(s.boot.Config)
	return seedHistoricalImageBuild(name, repo, s.boot.State.RepoDir(model.Release), domain, version)
}

// readSeedReleaseBuildConfig parses archetype and the docker artifact's build: block from
// <repo>/.config/qits/release.yml. A missing release.yml returns an empty config without error so
// legacy fixtures and pre-DSL tags fall back to model.DockerfilePath(name).
func readSeedReleaseBuildConfig(name, repo string) (seedReleaseBuildConfig, error) {
	releasePath := filepath.Join(repo, graph.ReleasePath)
	content, err := os.ReadFile(releasePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return seedReleaseBuildConfig{}, nil
		}
		return seedReleaseBuildConfig{}, err
	}
	var doc struct {
		Archetype string `yaml:"archetype"`
		Artifacts []struct {
			Type  string              `yaml:"type"`
			Name  string              `yaml:"name"`
			Build *seedImageBuildDecl `yaml:"build"`
		} `yaml:"artifacts"`
	}
	if err := yaml.Unmarshal(content, &doc); err != nil {
		return seedReleaseBuildConfig{}, fmt.Errorf("%s/%s: %w", model.Repo(name), graph.ReleasePath, err)
	}
	archetype := strings.TrimSpace(doc.Archetype)
	type dockerArt struct {
		name  string
		build *seedImageBuildDecl
	}
	var dockers []dockerArt
	for _, a := range doc.Artifacts {
		if strings.TrimSpace(a.Type) == "docker" {
			dockers = append(dockers, dockerArt{name: strings.TrimSpace(a.Name), build: a.Build})
		}
	}
	var chosen *seedImageBuildDecl
	switch len(dockers) {
	case 0:
	case 1:
		chosen = dockers[0].build
	default:
		app := model.Application(name)
		chosen = dockers[0].build
		for _, d := range dockers {
			if d.name == "qits/"+app || strings.HasSuffix(d.name, "/"+app) {
				chosen = d.build
				break
			}
		}
	}
	if chosen != nil {
		chosen.Dockerfile = strings.TrimSpace(chosen.Dockerfile)
		chosen.VersionVar = strings.TrimSpace(chosen.VersionVar)
		if chosen.Dockerfile != "" {
			if why := seedRepoRelativePathProblem(chosen.Dockerfile); why != "" {
				return seedReleaseBuildConfig{}, fmt.Errorf("%s/%s: build.dockerfile %q is %s",
					model.Repo(name), graph.ReleasePath, chosen.Dockerfile, why)
			}
			if chosen.hasGoServiceOptions() {
				return seedReleaseBuildConfig{}, fmt.Errorf("%s/%s: build: cannot combine dockerfile: with runtime-packages:, runtime-dirs:, or version-var:",
					model.Repo(name), graph.ReleasePath)
			}
		}
	}
	return seedReleaseBuildConfig{Archetype: archetype, Build: chosen}, nil
}

func seedRepoRelativePathProblem(p string) string {
	parts := strings.Split(p, "/")
	switch {
	case path.IsAbs(p) || filepath.IsAbs(p):
		return "an absolute path; write it relative to the repository"
	case path.Clean(p) != p || slices.Contains(parts, "..") || slices.Contains(parts, "."):
		return "not a clean path inside the repository"
	case parts[0] == ".git":
		return "a path inside .git"
	}
	return ""
}

// seedImageBuildArgs computes sorted KEY=VALUE build args from a docker artifact's build: block.
// Substitutes ${QITS_DOMAIN} with domain and ${VERSION} with version (defaulting to "dev" when
// version is empty). When version-var is set and version is non-empty, QITS_VERSION defaults to
// version unless args sets QITS_VERSION explicitly.
func seedImageBuildArgs(b *seedImageBuildDecl, domain, version string) ([]string, error) {
	if b == nil {
		return nil, nil
	}
	resolved := map[string]string{}
	keys := make([]string, 0, len(b.Args))
	for k := range b.Args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v, err := seedSubstituteBuildArg(k, b.Args[k], domain, version)
		if err != nil {
			return nil, err
		}
		resolved[k] = v
	}
	if len(b.RuntimePackages) > 0 {
		resolved[SeedGoServiceRuntimePackagesArg] = strings.Join(b.RuntimePackages, " ")
	}
	if len(b.RuntimeDirs) > 0 {
		resolved[SeedGoServiceRuntimeDirsArg] = strings.Join(b.RuntimeDirs, " ")
	}
	if b.VersionVar != "" {
		resolved[SeedGoServiceVersionVarArg] = b.VersionVar
		if version != "" {
			if _, explicit := b.Args[SeedGoServiceVersionArg]; !explicit {
				resolved[SeedGoServiceVersionArg] = version
			}
		}
	}
	if len(resolved) == 0 {
		return nil, nil
	}
	outKeys := make([]string, 0, len(resolved))
	for k := range resolved {
		outKeys = append(outKeys, k)
	}
	sort.Strings(outKeys)
	out := make([]string, 0, len(outKeys))
	for _, k := range outKeys {
		out = append(out, k+"="+resolved[k])
	}
	return out, nil
}

func seedSubstituteBuildArg(key, value, domain, version string) (string, error) {
	if strings.Contains(value, "${QITS_DOMAIN}") {
		if strings.TrimSpace(domain) == "" {
			return "", fmt.Errorf("build arg %s references ${QITS_DOMAIN}, but no domain is configured", key)
		}
		value = strings.ReplaceAll(value, "${QITS_DOMAIN}", domain)
	}
	if strings.Contains(value, "${VERSION}") {
		ver := version
		if ver == "" {
			ver = "dev"
		}
		value = strings.ReplaceAll(value, "${VERSION}", ver)
	}
	return value, nil
}

// seedSeedImageBuild resolves the Dockerfile and build args for seed-image-<name> (qits-3026):
//   - If .config/qits/release.yml sets build.dockerfile, that repo-relative Dockerfile is used.
//   - Otherwise, for archetype: go-service, the shared Dockerfile at
//     qits-release-service/internal/dsl/goservice/Dockerfile is always used (any stray
//     docker/Dockerfile on disk is ignored, matching qits-release-service).
//   - Otherwise, model.DockerfilePath(name) in repo is used (non-go-service repositories).
//
// The selected Dockerfile is rewritten with SeedRewrite and SeedLocalGo (for Go seed images),
// SeedRefuseServers (for image repositories), or SeedLocalMaven (for Quarkus services).
func seedSeedImageBuild(name, repo, releaseRepo, domain, version string) (seedImageBuildPlan, error) {
	return seedImageBuild(name, repo, releaseRepo, domain, version, false)
}

// seedHistoricalImageBuild resolves the Dockerfile and build args for a historical pinned release
// tag (e.g. a pre-qits-3026 qits-release-service tag pinned by release-tools.Dockerfile): when
// archetype is go-service without explicit build.dockerfile or shared go-service options, a
// docker/Dockerfile committed at that historical tag is used so the built image matches the tag.
func seedHistoricalImageBuild(name, repo, releaseRepo, domain, version string) (seedImageBuildPlan, error) {
	return seedImageBuild(name, repo, releaseRepo, domain, version, true)
}

func seedImageBuild(name, repo, releaseRepo, domain, version string, allowHistoricalDiskDockerfile bool) (seedImageBuildPlan, error) {
	cfg, err := readSeedReleaseBuildConfig(name, repo)
	if err != nil {
		return seedImageBuildPlan{}, err
	}
	defaultPath := model.DockerfilePath(name)
	var filePath, origin string
	shared := false
	switch {
	case cfg.Build != nil && cfg.Build.Dockerfile != "":
		filePath = filepath.Join(repo, filepath.FromSlash(cfg.Build.Dockerfile))
		origin = model.Repo(name) + "/" + cfg.Build.Dockerfile
	case cfg.Archetype == SeedGoServiceArchetype:
		if allowHistoricalDiskDockerfile && !cfg.Build.hasGoServiceOptions() && seedRegularFile(filepath.Join(repo, defaultPath)) {
			filePath = filepath.Join(repo, filepath.FromSlash(defaultPath))
			origin = model.Repo(name) + "/" + defaultPath
		} else {
			shared = true
			if name == model.Release && seedRegularFile(filepath.Join(repo, SeedGoServiceDockerfilePath)) {
				filePath = filepath.Join(repo, filepath.FromSlash(SeedGoServiceDockerfilePath))
			} else if releaseRepo != "" {
				filePath = filepath.Join(releaseRepo, filepath.FromSlash(SeedGoServiceDockerfilePath))
			} else {
				return seedImageBuildPlan{}, fmt.Errorf("%s uses the shared go-service Dockerfile (%s/%s), but no %s checkout was provided",
					model.Repo(name), model.Repo(model.Release), SeedGoServiceDockerfilePath, model.Repo(model.Release))
			}
			origin = model.Repo(name) + " (" + model.Repo(model.Release) + "/" + SeedGoServiceDockerfilePath + ")"
		}
	default:
		filePath = filepath.Join(repo, filepath.FromSlash(defaultPath))
		origin = model.Repo(name) + "/" + defaultPath
	}

	dockerfile, err := platform.SeedRead(filePath)
	if err != nil {
		return seedImageBuildPlan{}, err
	}
	switch {
	case model.GoSeedImage(name) || cfg.Archetype == SeedGoServiceArchetype:
		modules, err := seedGoSeedModules(repo)
		if err != nil {
			return seedImageBuildPlan{}, err
		}
		dockerfile, err = platform.SeedLocalGo(dockerfile, origin, modules)
		if err != nil {
			return seedImageBuildPlan{}, err
		}
		if shared {
			dockerfile, err = platform.SeedRefusePlatformBases(dockerfile, origin)
			if err != nil {
				return seedImageBuildPlan{}, err
			}
		}
	case defaultPath == "Dockerfile" && (cfg.Build == nil || cfg.Build.Dockerfile == "" || cfg.Build.Dockerfile == "Dockerfile"):
		dockerfile, err = platform.SeedRefuseServers(dockerfile, origin)
		if err != nil {
			return seedImageBuildPlan{}, err
		}
	default:
		dockerfile, err = platform.SeedLocalMaven(dockerfile, origin)
		if err != nil {
			return seedImageBuildPlan{}, err
		}
	}

	buildArgs, err := seedImageBuildArgs(cfg.Build, domain, version)
	if err != nil {
		return seedImageBuildPlan{}, err
	}
	return seedImageBuildPlan{
		Dockerfile: dockerfile,
		BuildArgs:  buildArgs,
		Origin:     origin,
		Shared:     shared,
	}, nil
}
