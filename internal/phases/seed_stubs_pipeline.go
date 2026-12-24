//go:build port_seed && !port_pipeline

package phases

// STAND-INS FOR PipelinePhases, so the SeedPhases port compiles and tests on its own tag. Each one
// is named and typed as the naming rule gives the Java it stands for; the port_pipeline files
// replace them all, and this file drops out of any build that has that tag.

import "qits.wohlben.eu/qits-bootstrap-gocli/internal/api"

// pipelinePublicRegistryHost stands in for PipelinePhases.publicRegistryHost, whose whole body is
// this.
func pipelinePublicRegistryHost(domain string) string {
	return api.EdgeHost(RegistryLabel, domain)
}
