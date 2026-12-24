//go:build pipeline_s1 && !port_pipeline

package phases

// STAND-INS FOR WHAT SLICE 1 OF PipelinePhases CALLS AND DOES NOT OWN, so it compiles and tests on
// its own tag (pipeline_s1). Each is named and typed by the cross-class rule. The lead deletes this
// file at the join; with port_pipeline set it is not compiled at all.

import (
	"context"
	"path/filepath"
	"strconv"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// pipelineWarmWhenGuardRefused is slice 3's PipelinePhases.warmWhenGuardRefused, whose whole body
// is this: only the GUARD's own answers count as warm.
func pipelineWarmWhenGuardRefused(response api.Response) api.Response {
	if response.Status == 401 || response.Status == 403 {
		return api.Response{Status: 200, Body: "auth plane warm (" + strconv.Itoa(response.Status) + ")"}
	}
	return response
}

// --- SeedPhases (port_seed) ---------------------------------------------------------------------

// seedPhases stands in for the SeedPhases holder.
type seedPhases struct{ boot *Boot }

func newSeedPhases(b *Boot) *seedPhases { return &seedPhases{boot: b} }

// seedWorkspaceImagesRecord stands in for SeedPhases.WorkspaceImages.
type seedWorkspaceImagesRecord struct {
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
func (s *seedPhases) workspaceImages(context.Context) (seedWorkspaceImagesRecord, error) {
	return seedWorkspaceImagesRecord{}, nil
}

// cliBinary stands in for SeedPhases.cliBinary.
func (s *seedPhases) cliBinary(version string) string {
	return filepath.Join(s.boot.State.SrcDir, ".qits-cli", version, "qits")
}
