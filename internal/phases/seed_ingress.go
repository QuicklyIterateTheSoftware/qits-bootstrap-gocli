//go:build port_seed

package phases

import (
	"context"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// seedDeployerManagedEdge: IS THE REGISTRY ALREADY THE DEPLOYER'S? The same question seed-stack
// asks of every seed service — see pipelineSeedPlan: a service under the bare wire alias, or a
// qits-pd- container — asked of the registry, the last seed deploy (qits-3273). Past it the boot
// is a rerun near its end, and needs no progress door.
func seedDeployerManagedEdge(running, services []string, env string) bool {
	return seedContains(pipelineSeedPlan(running, services, env).Managed,
		model.WireAlias(model.SeedDeployedAfterHostJoin, env))
}

// standAsideForADeployedEdge: A RERUN OVER A DEPLOYED EDGE STARTS NO BOOTSTRAP INGRESS — NEITHER
// ITS STATE FILE NOR ITS CONTAINER. The ingress exists for the local-build step of a bootstrap,
// and the edge's seed deploy retires it; on a rerun past that point the deployer's edge holds the
// public door, and a second one would bind 80/443 against it. The edge's seed deploy has moved to
// the middle of the boot, so a rerun that finds it live is the common rerun, not the rare one.
//
// The skip is its error: nil when the phase goes on.
func (s *seedPhases) standAsideForADeployedEdge(ctx context.Context, pc engine.PhaseContext) error {
	b := s.boot
	if !b.Config.BootstrapIngress {
		return nil
	}
	env := b.Config.EnvName
	if seedDeployerManagedEdge(b.Docker.RunningNames(ctx), b.Docker.ServiceNames(ctx), env) {
		return engine.Skip("the deployer's " + model.WireAlias(model.SeedDeployedAfterHostJoin, env) +
			" is live, so every seed deploy is done — no bootstrap ingress")
	}
	return nil
}

// bootstrapIngressPrepare is the phase "bootstrap-ingress-prepare": decide the ingress's mode and
// expiry before the compose file names its address.
func (s *seedPhases) bootstrapIngressPrepare() engine.Phase {
	return engine.Phase{ID: "bootstrap-ingress-prepare", Title: "prepare the bootstrap-only ingress",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			if err := s.standAsideForADeployedEdge(ctx, pc); err != nil {
				return err
			}
			if err := s.boot.Ingress.Prepare(ctx, pc.Log); err != nil {
				return err
			}
			if !s.boot.Config.BootstrapIngress {
				return engine.Skip("QITS_BOOTSTRAP_INGRESS=0")
			}
			return nil
		}}
}

// bootstrapIngressStart is the phase "bootstrap-ingress": it starts before the seed stack and
// never waits for or routes through the normal edge.
func (s *seedPhases) bootstrapIngressStart() engine.Phase {
	return engine.Phase{ID: "bootstrap-ingress", Title: "start the temporary bootstrap ingress",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			if err := s.standAsideForADeployedEdge(ctx, pc); err != nil {
				return err
			}
			if err := s.boot.Ingress.Start(ctx, pc.Log); err != nil {
				return err
			}
			if !s.boot.Config.BootstrapIngress {
				return engine.Skip("QITS_BOOTSTRAP_INGRESS=0")
			}
			return nil
		}}
}

// registryTlsHandoff is the phase "registry-tls-handoff": PORT 443 GOES TO THE SEED REGISTRY,
// before the seed stack starts it (qits-3273).
//
// The bootstrap pushes every image to registry.qits.<domain> and nothing else, and only once that
// name answers over a certificate the host trusts (registry-ready). The name resolves to this
// host, and the seed registry publishes 443 itself, serving what qits-certificates writes. A
// bootstrap ingress in PUBLIC_TLS mode holds 443 for the progress page, so it gives that port up
// here and keeps serving the page on 80 in plain HTTP; in the other modes it never held 443 and
// this phase has nothing to do.
func (s *seedPhases) registryTlsHandoff() engine.Phase {
	return engine.Phase{ID: "registry-tls-handoff",
		Title: "hand port 443 from the bootstrap ingress to the seed registry",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			if !b.Config.BootstrapIngress {
				return engine.Skip("QITS_BOOTSTRAP_INGRESS=0")
			}
			// Its two phases stood aside too: there is no ingress to move, and moving one
			// would start it.
			if err := s.standAsideForADeployedEdge(ctx, pc); err != nil {
				return err
			}
			if !b.Ingress.HoldsTLS() {
				return engine.Skip("the bootstrap ingress holds no 443 (" + b.Ingress.Mode().String() + ")")
			}
			before, err := b.Ingress.ProgressAddress()
			if err != nil {
				return err
			}
			domain, err := b.Config.RequiredDomain()
			if err != nil {
				return err
			}
			after := "http://" + domain
			// TOLD BEFORE THE DOOR MOVES, and as STATUS: a status line is what an open
			// progress page receives live (its `status` event) and what every console UI
			// prints, so a page open on https://<domain> shows where to go before its
			// connection drops. The pause gives that page a poll or two to receive it.
			pc.Status(seedProgressMoveNotice(before, after))
			if err := seedHandoffNoticePause(ctx); err != nil {
				return err
			}
			if _, err := b.Ingress.ReleaseTLS(ctx, pc.Log); err != nil {
				return err
			}
			moved, err := b.Ingress.ProgressAddress()
			if err != nil {
				return err
			}
			b.State.ProgressMovedTo = moved
			// The note is what stays: on the phase's line in the console, in the page's
			// phase list and in state.json, for a page opened after the move.
			pc.Note("443 is the seed registry's; the progress page is now " + b.State.ProgressMovedTo +
				" (" + before + " is the registry's)")
			return nil
		}}
}

// seedHandoffNotice is how long the handoff waits after telling an open page where it is going. A
// test sets it to zero.
var seedHandoffNotice = 3 * time.Second

// seedHandoffNoticePause waits seedHandoffNotice, or until ctx ends.
func seedHandoffNoticePause(ctx context.Context) error {
	if seedHandoffNotice == 0 {
		return nil
	}
	return bootSleep(ctx, seedHandoffNotice.Milliseconds())
}

// seedProgressMoveNotice is the line an open progress page and the console get just before 443
// changes hands.
func seedProgressMoveNotice(before, after string) string {
	return "THE PROGRESS PAGE MOVES to " + after + " — " + before + " goes to the platform's " +
		"registry now (registry.qits.<domain>); reopen the page at " + after
}
