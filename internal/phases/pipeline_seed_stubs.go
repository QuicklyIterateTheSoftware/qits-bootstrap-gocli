//go:build port_pipeline && !port_seed

package phases

// STAND-INS FOR THE SeedPhases NAMES PipelinePhases CALLS, until the SeedPhases port (build tag
// port_seed) lands: each is the name the cross-class rule gives, ported faithfully from
// SeedPhases.java so the pipeline tests run. The orchestrator deletes this file when it joins the
// tags; with port_seed set it is not compiled at all.

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-integrations-golib/docker"
)

// SeedStepImages is SeedPhases.STEP_IMAGES.
var SeedStepImages = []string{"ci-base", "maven-base", "userflows-base", "node-base",
	"node-docker-base", "ci-slot"}

// SeedReleaseToolsImage is SeedPhases.RELEASE_TOOLS_IMAGE.
const SeedReleaseToolsImage = "qits/build-images/release-tools"

// SeedSystemRunnerImage is SeedPhases.SYSTEM_RUNNER_IMAGE.
const SeedSystemRunnerImage = "qits/qits-system-runner-go"

// SeedCliImage is SeedPhases.CLI_IMAGE.
const SeedCliImage = "qits/qits-platform-access-mcp-service"

// SeedBrowserBaseImage is SeedPhases.BROWSER_BASE_IMAGE.
const SeedBrowserBaseImage = "qits/build-images/node-browser-base"

// SeedSystemRunnerRepo, SeedSystemPinsFile and SeedSystemRunnerArg are SeedPhases'.
const (
	SeedSystemRunnerRepo = "system-runner-godaemon"
	SeedSystemPinsFile   = "internal/config/Dockerfile.pins"
	SeedSystemRunnerArg  = "SYSTEM_RUNNER"
)

// seedSystemRunnerVersion is SeedPhases.systemRunnerVersion(boot).
func seedSystemRunnerVersion(b *Boot) (string, error) {
	pins, err := os.ReadFile(filepath.Join(b.State.RepoDir("system"), SeedSystemPinsFile))
	if err != nil {
		return "", err
	}
	return seedSystemRunnerPin(string(pins))
}

var seedStubVersion = regexp.MustCompile(`^[0-9][0-9.]*$`)

// seedSystemRunnerPin is SeedPhases.systemRunnerPin.
func seedSystemRunnerPin(pins string) (string, error) {
	reference, _ := platform.SeedArgDefault(pins, SeedSystemRunnerArg)
	version, ok := platform.SeedTagOf(reference)
	if ok && seedStubVersion.MatchString(version) &&
		strings.HasSuffix(reference, "/"+seedImage(SeedSystemRunnerImage, version)) {
		return version, nil
	}
	return "", errors.New("qits-system's " + SeedSystemPinsFile + " says `ARG " +
		SeedSystemRunnerArg + "=" + reference + "`, and this boot builds a released " +
		SeedSystemRunnerImage + " from " + model.Repo(SeedSystemRunnerRepo) +
		" and no other runner: the Java runner qits/qits-system-runner is retired. " +
		"Release a qits-system that pins " + SeedSystemRunnerImage + " and rerun")
}

// seedImage is SeedPhases.image: <image>:<version>, the local tag a seed build is loaded under.
func seedImage(repository, version string) string { return repository + ":" + version }

// seedDockerConfigJSON is SeedPhases.dockerConfigJson.
func seedDockerConfigJSON(hosts []string, clientID, secret string) string {
	auth := seedDockerAuth(clientID, secret)
	entries := make([]string, 0, len(hosts))
	for _, host := range hosts {
		quoted := strings.ReplaceAll(strings.ReplaceAll(host, `\`, `\\`), `"`, `\"`)
		entries = append(entries, `"`+quoted+`":{"auth":"`+auth+`"}`)
	}
	return `{"auths":{` + strings.Join(entries, ",") + "}}\n"
}

// seedDockerAuth is SeedPhases.dockerAuth.
func seedDockerAuth(clientID, secret string) string {
	return base64.StdEncoding.EncodeToString([]byte(clientID + ":" + secret))
}

// seedShortSha is SeedPhases.shortSha.
func seedShortSha(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// seedOnHost is SeedPhases.onHost: a one-shot in the host's own namespaces, nsenter into pid 1,
// then the script.
func seedOnHost(script string) ([]string, error) {
	return platform.DockerHostRunArgv(docker.HostRunRemovedSpec("alpine:3").
		Privileged().PidHost().Network("host").
		Args("nsenter", "-t", "1", "-m", "-n", "--", "sh", "-c", script).Build())
}

// seedDeployerManagedEdge is SeedPhases.deployerManagedEdge, which asks pipelineSeedPlan.
func seedDeployerManagedEdge(running, services []string, env string) bool {
	alias := model.WireAlias(model.SeedDeployedAfterHostJoin, env)
	for _, managed := range pipelineSeedPlan(running, services, env).Managed {
		if managed == alias {
			return true
		}
	}
	return false
}

// seedWorkspaceImages stands in for SeedPhases.WorkspaceImages (seed_workspace_images.go).
type seedWorkspaceImages struct {
	Cli          []string
	CliImages    []string
	BrowserBases []string
	Bases        map[string]string
	Workspaces   map[string]string
}

// tokens stands in for SeedPhases.tokens: the compose file's values.
func (s *seedPhases) tokens(context.Context) (*platform.TokenValues, error) {
	return platform.NewTokenValues(), nil
}

// workspaceStoreImages stands in for SeedPhases.workspaceStoreImages: none, as on a checkout that
// pins nothing.
func (s *seedPhases) workspaceStoreImages(context.Context) ([]pipelineStoreImage, error) {
	return nil, nil
}

// unprovidedImages stands in for SeedPhases.unprovidedImages: none.
func (s *seedPhases) unprovidedImages(context.Context) ([]string, error) { return nil, nil }

// workspaceImages stands in for SeedPhases.workspaceImages: no binaries.
func (s *seedPhases) workspaceImages(context.Context) (seedWorkspaceImages, error) {
	return seedWorkspaceImages{}, nil
}

// cliBinary is SeedPhases.cliBinary: where the qits binary of one version is kept between its
// build and its uses.
func (s *seedPhases) cliBinary(version string) string {
	return filepath.Join(s.boot.State.WrapperDir, ".qits-bootstrap", "qits-cli", version, "qits")
}
