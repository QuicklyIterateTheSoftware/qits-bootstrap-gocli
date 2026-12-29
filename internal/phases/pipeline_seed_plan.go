package phases

import (
	"context"
	"slices"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// PipelineDeploymentLabel is on every service the deployer created or updated, and on no service of
// the seed stack. Java: PipelinePhases.DEPLOYMENT_LABEL.
const PipelineDeploymentLabel = "qits.platform.deployments.deployment"

// PipelineApplicationLabel names the application of a service, as <environment name>:<application>
// on one that this program starts: the deployer finds the hand-started copy by it (qits-5767).
const PipelineApplicationLabel = "qits.platform.deployments.application"

// PipelineNodesLabel is on every service that nodes-control runs, one it took over with its name kept
// included (qits-5767). No stack file may write over such a service: docker stack deploy would take
// the label off, and the agent would lose the service.
const PipelineNodesLabel = "qits.nodes.id"

// deployedServices is the services that are no longer the seed's: those the deployer made or
// updated, and those nodes-control runs.
func (b *Boot) deployedServices(ctx context.Context) []string {
	return append(b.Docker.ServiceNamesFiltered(ctx, "label="+PipelineDeploymentLabel),
		b.Docker.ServiceNamesFiltered(ctx, "label="+PipelineNodesLabel)...)
}

// pipelineSeedPlanRecord is what this run deploys, what it leaves alone, and what it takes away — decided
// from the container list and the service list together, because the platform has both shapes on
// it. Java: PipelinePhases.SeedPlan.
type pipelineSeedPlanRecord struct {
	// Deploy is the wire aliases to deploy, which are the stack file's own service keys.
	Deploy []string
	// Managed is the applications a qits-pd-… container is already running.
	Managed []string
	// Stale is seed SERVICES of those same applications, which must go.
	Stale []string
}

// pipelineSeedPlan is NEVER A SEED SERVICE BESIDE A DEPLOYED CONTAINER. That is the rule every
// depends_on was left out of the stack file for, and it is why this program asks what is running
// before it deploys anything.
//
// The question is asked of the CONTAINER list, because a deployment is still a docker run container
// named qits-pd-<env>-<app>-<id8>, and answered into the SERVICE list, because the seed is a stack
// now and a service outlives the container it was asked about. Java: PipelinePhases.seedPlan.
func pipelineSeedPlan(running, services []string, envName string) pipelineSeedPlanRecord {
	deploy := []string{}
	managed := []string{}
	stale := []string{}
	// SEED_STACK, not CORE: the private postgres is a stack service with no repository of its
	// own (qits-3210), and it is deployed, left to the deployer or retired by the same rule.
	for _, name := range model.SeedStack {
		alias := model.WireAlias(name, envName)
		// Deployer-managed shows up two ways: a SERVICE under the bare wire alias (the swarm
		// driver's shape — its task containers carry swarm's own names, so the qits-pd-
		// container test would miss every one of them and this run would stack a seed twin
		// over each), or a qits-pd- container (the docker driver's shape, and what a platform
		// from before the flip still runs).
		if !slices.Contains(services, alias) && !slices.ContainsFunc(running, func(container string) bool {
			return model.PdContainerOf(name, envName, container)
		}) {
			deploy = append(deploy, alias)
			continue
		}
		managed = append(managed, alias)
		// Only the STACK-qualified twin is stale. The bare-alias service is the deployer's
		// own — sweeping it would take down the deployed application this run just decided
		// not to touch.
		qualified := platform.DockerStackService(platform.DockerStack, alias)
		for _, service := range services {
			if service == qualified {
				stale = append(stale, service)
			}
		}
	}
	return pipelineSeedPlanRecord{Deploy: deploy, Managed: managed, Stale: stale}
}
