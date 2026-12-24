//go:build port_pipeline

package phases

// Slice 4's tests that need another slice's real code: run at the join, with -tags port_pipeline.

import (
	"slices"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// A PLACEHOLDER CERTIFICATE THAT NEVER BECOMES REAL HOLDS THE PUSHES: the phase fails naming the
// host and the reason, the latch stays unset, and a push phase run anyway is refused before a
// single docker push. (imagesPublish and seedImagesPublish are slice 1's.)
func TestPipelineAPlaceholderCertificateHoldsEveryPush(t *testing.T) {
	http := pipelineCommissioning(apitest.New()).Answer(pipelineTestEdgeRegistryV2, 0, pipelineTestEdgeUntrusted)
	runner := proctest.NewScripted(func([]string) proc.ProcessResult { return proctest.OK("sha256:abc") })
	env := pipelineTestEdgeWith(pipelineTestEdgeDomain, "QITS_POLL_INTERVAL", "PT0.001S")
	env["QITS_EDGE_READY_TIMEOUT"] = "PT0.2S"
	b := pipelineTestEdgeRunnerBoot(t, runner, http, env)

	err := pipelineTestEdgeRun(b, (*pipelinePhases).registryReady, &recorder{})

	pipelineTestEdgeContains(t, err, "https://registry.qits.qits-dev.eu/v2/: no answer ("+
		pipelineTestEdgeUntrusted, "DNS-01")
	if b.RegistryCertificateProven() {
		t.Error("proven")
	}
	for _, push := range []func(*pipelinePhases) engine.Phase{
		(*pipelinePhases).imagesPublish, (*pipelinePhases).seedImagesPublish} {
		err := pipelineTestEdgeRun(b, push, &recorder{})
		pipelineTestEdgeContains(t, err, "no push before registry.qits.qits-dev.eu serves a "+
			"certificate this host trusts")
	}
	for _, argv := range runner.Argv {
		if slices.Contains(argv, "push") {
			t.Errorf("pushed: %v", argv)
		}
	}
}
