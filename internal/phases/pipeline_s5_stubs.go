//go:build pipeline_s5 && !port_pipeline

package phases

// STAND-INS FOR THE PipelinePhases NAMES OF OTHER SLICES that slice 5 (the target) calls: each is
// the name and type the naming rule gives, ported faithfully so the target tests run. Dropped by
// any build with port_pipeline, where the owning slice's real code is.

import (
	"context"
	"errors"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// awaitResolverEdge stands in for slice 4's PipelinePhases.awaitResolverEdge.
func (p *pipelinePhases) awaitResolverEdge(ctx context.Context, pc engine.PhaseContext,
	timeout time.Duration, forWhat string) (platform.PrivateEdgeResolverSet, error) {
	resolvers, err := platform.NewPrivateEdgeResolvers(p.boot.Docker).Await(ctx, pc, timeout,
		p.boot.Config.PollInterval, p.boot.resolvConf)
	var gaveUp *engine.TimeoutError
	if errors.As(err, &gaveUp) {
		return platform.PrivateEdgeResolverSet{}, errors.New(gaveUp.Error() + "\n" + forWhat +
			" need qits-dns: a container on this host reaches a private application's " +
			"public name only by resolving through its VIP on " + PrivateNetwork +
			", and nothing is started without it. qits-dns comes up at seed-deploy-dns" +
			" — rerun once it is deployed.")
	}
	if err != nil {
		return platform.PrivateEdgeResolverSet{}, err
	}
	pc.Log("  resolver: qits-dns VIP " + resolvers.VIP + " on " + resolvers.Network +
		", then " + strings.Join(resolvers.Upstreams, ", "))
	return resolvers, nil
}
