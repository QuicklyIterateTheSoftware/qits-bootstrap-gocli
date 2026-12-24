//go:build port_pipeline

package phases

import (
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/graph"
)

// PipelineProbeBearer is what the auth-plane probe presents. Deliberately not a real token: a valid
// one would prove the idp can mint, which is a different question. This asks only whether the
// service can reach its issuer well enough to REFUSE something — which is the step that
// initializes the tenant. Java: PipelinePhases.PROBE_BEARER.
var PipelineProbeBearer = map[string]string{"Authorization": "Bearer qits-bootstrap-auth-plane-probe"}

// PipelineTerminalDeploymentStatuses is THE DEPLOYER'S TERMINAL VOCABULARY, minus the one good
// word. A row in any of these states is finished: no later row for this sha is coming, so the wait
// ends and warns.
//
// The list comes from qits-deployments' status refinement, and this CLI has to know a word BEFORE
// the deployer starts writing it: an unknown status reads as "still working", so the wait sits on a
// finished row for its whole timeout — measured cost, one hour per repository.
//   - FAILED — the deploy did not come up.
//   - IMAGE_MISSING — there was nothing to deploy at that sha.
//   - ROLLED_BACK — the swarm manager restored the predecessor. The SERVICE kept serving, which is
//     why this is not a catastrophe, but it is not serving THIS commit and the boot must say so.
//   - SUPERSEDED — an in-flight row overtaken by a newer deployment. Nothing further will happen
//     to it.
//   - GONE — an observer demoting a row that was active and is not any more.
//
// ACTIVE is deliberately absent: it is the wait's success and is answered on its own.
// Java: PipelinePhases.TERMINAL_DEPLOYMENT_STATUSES.
var PipelineTerminalDeploymentStatuses = map[string]bool{
	"FAILED": true, "IMAGE_MISSING": true, "ROLLED_BACK": true, "SUPERSEDED": true, "GONE": true,
}

// pipelinePhases is from "the seed is up" to "the platform deployed itself". Java: PipelinePhases.
type pipelinePhases struct {
	boot *Boot
	// released is each coordinate a request of this train released, at the version it released.
	released map[graph.Coordinate]string
	// pendingTarget is set by localhostTarget, read by localhostRunner; nil when it stood aside.
	pendingTarget *pipelinePendingTarget
}

func newPipelinePhases(b *Boot) *pipelinePhases {
	return &pipelinePhases{boot: b, released: map[graph.Coordinate]string{}}
}
