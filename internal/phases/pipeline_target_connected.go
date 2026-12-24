//go:build port_pipeline || pipeline_s5

package phases

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// localhostTargetConnected is THE TARGET, CONNECTED AND IN SERVICE — the one fact that says this
// platform can execute a run. A container that started is not that fact: qits-system is the party a
// CI lease depends on, so this asks it, bounded by QITS_EDGE_READY_TIMEOUT as its neighbours are:
// the runner of a new host has just been pulled, and registers itself first. A new target starts
// quarantined until its first health check passes, and the bootstrap does not wait on that check —
// the first release request is the proof it would have been; it lifts it through the greenlight
// with this run's own bearer (qits:system, which the door admits since qits-1333 — no forwarded
// identity pair), and a target already in service is not greenlit again.
//
// Connected and greenlit is all it needs — never a sign-in. A target's login (and slots) checks are
// reported and never quarantine it, and CI leases are not gated by sign-in at all; so a cold host
// nobody has signed in on yet passes here, runs every release request, and holds its WORKSPACE and
// DESK leases QUEUED until someone runs `qits targets sign-in --target <its name>` — or until the
// shared qits_shared_dot_claude volume already carries a login.
//
// Skipped whenever target-localhost stood aside.
func (p *pipelinePhases) localhostTargetConnected() engine.Phase {
	return engine.Phase{ID: "target-connected",
		Title: "wait for this host's target to connect, and put it in service",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			id := b.State.TargetID
			if id == "" {
				return engine.Skip("target-localhost started no runner, so there is no target of " +
					"this installation's to wait for")
			}
			target, err := engine.Await(ctx, pc, "target "+p.targetLabel(ctx)+
				" connected to qits-system", b.Config.EdgeReadyTimeout, b.Config.PollInterval,
				func(ctx context.Context) (engine.Poll[api.Node], error) {
					listing, err := b.System.Targets(ctx)
					if err != nil {
						return engine.Poll[api.Node]{}, err
					}
					return pipelineTargetConnection(listing, id), nil
				})
			var gaveUp *engine.TimeoutError
			if errors.As(err, &gaveUp) {
				return errors.New(gaveUp.Error() + "\n" + p.targetEvidence(ctx, id))
			}
			if err != nil {
				return err
			}
			pc.Log("  target " + p.targetLabel(ctx) + " (" + id + ") is connected")
			if !target.Path("quarantined").AsBool(false) {
				pc.Note("connected, in service")
				return nil
			}
			pc.Log("  quarantined: " + api.Text(target, "quarantineReason") + " — greenlighting it")
			lifted, err := b.System.Greenlight(ctx, id)
			if err != nil {
				return err
			}
			if !lifted.OK() {
				return errors.New("greenlighting target " + p.targetLabel(ctx) + " answered " +
					lifted.Describe() + "\n" + p.targetEvidence(ctx, id))
			}
			listing, err := b.System.Targets(ctx)
			if err != nil {
				return err
			}
			after, found := api.TargetWithID(listing, id)
			if !found || !after.Has("quarantined") || after.Path("quarantined").AsBool(true) {
				return errors.New("target " + p.targetLabel(ctx) + " is still " +
					"quarantined after the greenlight\n" + p.targetEvidence(ctx, id))
			}
			pc.Note("connected, greenlit")
			return nil
		}}
}

// localhostTargetMirrors is THIS HOST'S NODE MIRROR, SERVING git AND artifacts — before the train
// (qits-4827). The runner starts it once the target offers release memory, and until it has routed
// the node to it no command of a release starts there, so the first request would wait without a
// word. The runner's own nodeMirror check says how far it is: this asks for one health check per
// poll and reads the last result, bounded by QITS_EDGE_READY_TIMEOUT, because the mirror first
// clones every repository of the platform.
//
// A target without release memory is one a person decided about. It is a skip when another target
// offers some, and a stop when none does: the train would wait for ever.
func (p *pipelinePhases) localhostTargetMirrors() engine.Phase {
	return engine.Phase{ID: "target-mirrors",
		Title: "wait for this host's node mirror to serve git and artifacts",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			id := b.State.TargetID
			if id == "" {
				return engine.Skip("target-localhost started no runner, so there is no node of " +
					"this installation's to wait for")
			}
			listing, err := b.System.Targets(ctx)
			if err != nil {
				return err
			}
			targets := api.TargetsIn(listing)
			ours, elsewhere := false, false
			for _, target := range targets {
				if id == api.Text(target, "id") && pipelineOffersReleaseMemory(target) {
					ours = true
				}
				if pipelineOffersReleaseMemory(target) {
					elsewhere = true
				}
			}
			if !ours {
				if elsewhere {
					return engine.Skip("target " + p.targetLabel(ctx) + " offers no release memory " +
						"and another target does: releases run there")
				}
				return errors.New("no target offers release memory, so the train's " +
					"first release would wait for ever. This run changes no setting of a " +
					"registered target: set it with `qits targets update --target " +
					p.targetLabel(ctx) + " --release-memory " +
					strconv.Itoa(platform.ReleaseMemoryFor(b.hostMemory())) + "` and rerun")
			}
			// Only a check this phase asked for counts: the last one may be from before a restart.
			asked := map[string]bool{}
			served, err := engine.Await(ctx, pc, "the node mirror of target "+p.targetLabel(ctx),
				b.Config.EdgeReadyTimeout, b.Config.PollInterval,
				func(ctx context.Context) (engine.Poll[string], error) {
					check, err := b.System.RequestHealthCheck(ctx, id)
					if err != nil {
						return engine.Poll[string]{}, err
					}
					if !check.OK() {
						return engine.PollPending[string]("health check: " + check.Describe()), nil
					}
					asked[api.Text(api.Parse(check.Body), "requestId")] = true
					health, err := b.System.TargetHealth(ctx, id)
					if err != nil {
						return engine.Poll[string]{}, err
					}
					return pipelineNodeMirror(health, asked), nil
				})
			var gaveUp *engine.TimeoutError
			if errors.As(err, &gaveUp) {
				return errors.New(gaveUp.Error() + "\nNo release step starts on " +
					"this host before its mirror serves both. `docker logs` of the container " +
					"qits-system-runner-mirror-<id> says why it is not ready: it needs its " +
					"image from the store, and the idp, the git host, qits-events and " +
					"qits-projects at their public names.\n" + p.targetEvidence(ctx, id))
			}
			if err != nil {
				return err
			}
			pc.Note(served)
			return nil
		}}
}

func pipelineOffersReleaseMemory(target api.Node) bool {
	return target.Path("releaseMemory").Path("total").AsInt(0) > 0
}

// pipelineNodeMirror is one poll of the target's last health check: done once the runner has
// routed git and artifacts to its mirror, which it does only while the mirror is healthy and
// answers for both. asked is the request ids this phase asked for.
func pipelineNodeMirror(health api.Response, asked map[string]bool) engine.Poll[string] {
	if !health.OK() {
		return engine.PollPending[string]("health: " + health.Describe())
	}
	last := api.Parse(health.Body)
	if !asked[api.Text(last, "requestId")] {
		return engine.PollPending[string]("the runner has not answered this phase's health check yet")
	}
	for _, check := range last.Path("checks").Elements() {
		if api.Text(check, "name") == "nodeMirror" {
			detail := api.Text(check, "detail")
			data := check.Path("data")
			if api.Text(data, "routing") == "mirror" &&
				data.Path("artifacts").Path("routed").AsBool(false) {
				return engine.PollDone(detail, detail)
			}
			return engine.PollPending[string](detail)
		}
	}
	return engine.PollPending[string]("the health check reports no node mirror")
}

// pipelineTargetConnection is one poll of the listing: done once OUR target is connected, and not
// before.
func pipelineTargetConnection(listing api.Response, id string) engine.Poll[api.Node] {
	if !listing.OK() {
		return engine.PollPending[api.Node]("targets: " + listing.Describe())
	}
	target, ok := api.TargetWithID(listing, id)
	if !ok {
		return engine.PollPending[api.Node]("qits-system lists no target " + id)
	}
	if target.Path("connected").AsBool(false) {
		return engine.PollDone(target, "connected")
	}
	if target.Path("registered").AsBool(false) {
		return engine.PollPending[api.Node]("registered, not connected")
	}
	return engine.PollPending[api.Node]("not registered yet")
}

// targetEvidence is what a failed wait is told with: the target's own quarantine reason and the
// container's last words. Both are reads that may not answer, and neither may turn one failure into
// two.
func (p *pipelinePhases) targetEvidence(ctx context.Context, id string) string {
	b := p.boot
	var evidence strings.Builder
	if listing, err := b.System.Targets(ctx); err == nil {
		if row, ok := api.TargetWithID(listing, id); ok {
			reason := api.Text(row, "quarantineReason")
			evidence.WriteString("qits-system: registered=" +
				strconv.FormatBool(row.Path("registered").AsBool(false)) +
				", connected=" + strconv.FormatBool(row.Path("connected").AsBool(false)))
			if strings.TrimSpace(reason) != "" {
				evidence.WriteString(", quarantined: " + reason)
			}
			evidence.WriteString("\n")
		}
	}
	if container := b.State.TargetContainer; container != "" {
		logs := b.Docker.LogsTail(ctx, container, 20)
		evidence.WriteString("docker logs --tail 20 " + container + ":\n" + logs.TailText(20))
	}
	return evidence.String()
}
