//go:build port_seed && !port_pipeline

package phases

// STAND-INS FOR PipelinePhases, for the SeedPhases phases of fork A (preflight to the seed stack
// file), so the port compiles and tests on its own tag. Named and typed as the cross-class rule
// gives the Java; the port_pipeline files replace them, and this file drops out of any build that
// has that tag.

import (
	"context"
	"errors"
	"slices"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// pipelineSeedPlanRecord stands in for PipelinePhases.SeedPlan, as the port_pipeline files spell it.
type pipelineSeedPlanRecord struct {
	Deploy  []string
	Managed []string
	Stale   []string
}

// pipelineSeedPlan stands in for PipelinePhases.seedPlan: the same body the port_pipeline files
// carry, so deployerManagedEdge is provable on this tag alone.
func pipelineSeedPlan(running, services []string, envName string) pipelineSeedPlanRecord {
	deploy, managed, stale := []string{}, []string{}, []string{}
	for _, name := range model.SeedStack {
		alias := model.WireAlias(name, envName)
		if !slices.Contains(services, alias) && !slices.ContainsFunc(running, func(container string) bool {
			return model.PdContainerOf(name, envName, container)
		}) {
			deploy = append(deploy, alias)
			continue
		}
		managed = append(managed, alias)
		qualified := platform.DockerStackService(platform.DockerStack, alias)
		for _, service := range services {
			if service == qualified {
				stale = append(stale, service)
			}
		}
	}
	return pipelineSeedPlanRecord{Deploy: deploy, Managed: managed, Stale: stale}
}

// pipelineWantedTargetName stands in for PipelinePhases.wantedTargetName(boot).
func pipelineWantedTargetName(ctx context.Context, b *Boot) string {
	return ""
}

// pipelineRequireNewTargetName stands in for PipelinePhases.requireNewTargetName(name).
func pipelineRequireNewTargetName(name string) (string, error) {
	return "", errors.New("PipelinePhases.requireNewTargetName is ported under port_pipeline")
}
