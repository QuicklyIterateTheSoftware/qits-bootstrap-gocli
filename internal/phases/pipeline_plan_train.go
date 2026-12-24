//go:build port_pipeline || pipeline_s3

package phases

import (
	"context"
	"fmt"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// push is ONE REPOSITORY THE BOOT HOSTS AND DOES NOT DEPLOY, PUSHED TO THE GIT HOST — main, by the
// same protected-main bootstrap door every push takes. A deployable pushes in its own release
// phase; everything else the derivation hosts (estate.BootOrder.Pushes) comes through here, before
// the first release request: a deployable's gitlinks to its frontend have to be advertised before
// its request clones it. A push starts no build.
func (p *pipelinePhases) push(name string) engine.Phase {
	repo := model.Repo(name)
	return engine.Phase{ID: "push-" + name, Title: "push " + repo + " to the git host",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			src := p.boot.State.RepoDir(name)
			pc.Status("pushing " + repo)
			// A request of this train merges into main, so on a rerun the git host's main may be
			// ahead of this checkout; pushMain leaves it so.
			if err := p.pushMain(ctx, pc, name, src); err != nil {
				return err
			}
			// The BRANCH's sha: this checkout may stand at a release tag, and what went up is main.
			sha := p.boot.Git.ShortRef(ctx, src, "main")
			pc.Log("  " + repo + " main at " + sha)
			pc.Note("main at " + sha)
			return nil
		}}
}

// planTrain is THE TRAIN, PLANNED FROM WHAT THE CHECKOUTS DECLARE (qits-3, qits-4061): one push
// per repository the boot hosts and does not deploy, then one release per publisher another
// repository pins at a release, in dependency order, then one per deployable in deploy order —
// estate.BootOrder, over the cutover rules — inserted right after this phase. A cycle in the
// declarations fails it, naming every member, before any train phase runs.
//
// Every release is one qits-release request. Old pinned versions are not released again: a
// consumer's request takes the versions this train released, through the bump qits-maintenance
// adds to it.
//
// A rerun plans again from scratch, so its phases are the same ids every time: push-<name> and
// release-<name>.
func (p *pipelinePhases) planTrain() engine.Phase {
	return engine.Phase{ID: "plan-train", Title: "plan the release train from the checkouts",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			e, err := p.boot.Estate(ctx)
			if err != nil {
				return err
			}
			order := e.Order
			var train []engine.Phase
			for _, name := range order.Pushes {
				train = append(train, p.push(name))
			}
			for _, name := range order.Replays {
				train = append(train, p.release(name))
			}
			for _, name := range order.Deploys {
				train = append(train, p.deploy(name, e.Application(name)))
			}
			pc.Log("  pushes:   " + strings.Join(order.Pushes, ", "))
			pc.Log("  releases: " + strings.Join(order.Replays, ", "))
			pc.Log("  deploys:  " + strings.Join(order.Deploys, ", "))
			pc.Then(train...)
			pc.Note(fmt.Sprintf("%d pushes, %d release requests", len(order.Pushes),
				len(order.Replays)+len(order.Deploys)))
			return nil
		}}
}
