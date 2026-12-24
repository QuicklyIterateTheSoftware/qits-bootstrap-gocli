//go:build port_pipeline || pipeline_s4

package phases

import (
	"context"
	"slices"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// PipelineSeedOnlyVolumes is THE SEED-ONLY VOLUMES THIS RUN CREATED, removed with the legacy
// builders and for the same reason. qits-maven-seed is the temporary Maven repository the
// first-boot dependency cycle is broken with, and the next bootstrap builds another one.
// qits-maven-cache is the third-party download cache every seed build shares.
//
// THE CACHE IS THE CONTESTED ONE, AND BOTH SIDES ARE REAL. UnwrapPhases.KEEP holds it through a
// data reset on purpose: re-fetching the dependency world is what got this host throttled by Maven
// Central and killed a boot on a 502. That argument is about a machine that reruns the boot, which
// is the dev loop — and the dev loop is exactly what QITS_KEEP_BUILDER=1 is for. A server boots
// once and then wants the disk back, so the default takes it. Java: PipelinePhases.SEED_ONLY_VOLUMES.
var PipelineSeedOnlyVolumes = []string{"qits-maven-seed", "qits-maven-cache"}

// teardownBootstrapBuilder is TEARDOWN OF THE BOOTSTRAP'S BUILD PLANE, AND platform.DockerBuildkitd
// IS DELIBERATELY NOT PART OF IT.
//
// That container was the platform's, not this run's. The bootstrap only made it first — it has to
// build the seed images before any platform exists — and the container orchestrator used to own
// the same name, image and state volume from its first deployment on, re-ensuring it onto qits-net
// for the CI builds that dialled tcp://qits-buildkitd:1234. It is retired (epic qits-3745) and
// every release build now runs on a target's own buildkitd, so nothing re-ensures it any more; this
// phase still leaves the container and platform.DockerBuildkitStateVolume standing, because a
// rerun's seed builds want its warm cache. Whether a server should reclaim it after the boot is a
// separate decision.
//
// WHAT IT DOES STILL RECLAIM IS THE BUILDX ERA. The bootstrap used to create a
// qits-bootstrap-builder-v<n> buildx builder and bump its name whenever a driver-opt changed, and
// each bump stranded its predecessor's container and its multi-gigabyte state volume — 13.7 GB
// measured on wohlben.eu. Nothing creates one any more, so every builder under that prefix on this
// host is a leftover and all of them go. buildx rm is what removes the volume: it is the only
// command that knows the name buildx gave it (buildx_buildkit_<builder>0_state), and guessing at
// volume names is how someone's data goes.
//
// The seed-only volumes go with them. THE COST IS A COLDER RE-BOOTSTRAP: the seed's Maven
// containers re-fetch from Maven Central. QITS_KEEP_BUILDER=1 is the dev loop's answer, and this
// phase is skipped whole.
//
// IT REMOVES NO IMAGES, AND THAT ABSENCE IS DELIBERATE. The bootstrap does rebuild images under
// fixed tags — the qits/build-images/*:latest step images — so each rebuild leaves its predecessor
// dangling. But a dangling image carries no record of the tag it used to hold, so nothing here can
// tell one of ours from one of somebody else's on a shared host, and a blanket prune is a sweep
// that guesses. Attributed image deletion is each target's own host cleanup, run by its runner on a
// schedule and driven by qits-orchestrator through qits-system with the platform's pin set in hand
// (epic qits-3745); it is that component's job and not this one's.
func (p *pipelinePhases) teardownBootstrapBuilder() engine.Phase {
	return engine.Phase{ID: "teardown-bootstrap-builder",
		Title: "reclaim the legacy buildx builders and the seed caches",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			if b.Config.KeepBuilder {
				return engine.Skip("QITS_KEEP_BUILDER=1 — the seed caches stay")
			}
			reclaimed := []string{}
			pc.Log("  " + platform.DockerBuildkitd + " stays, and its cache volume with it: a rerun's " +
				"seed builds want it warm")
			// An empty "current": there is no builder of ours in use any more, so everything under
			// the prefix is a leftover.
			for _, stale := range platform.DockerStaleBuilders(b.Docker.BuilderRows(ctx), "") {
				pc.Log("  removing the legacy buildx builder " + stale + " and its state volume")
				removed := b.Docker.RemoveBuilder(ctx, stale, pc.Log)
				switch {
				case removed.OK():
					reclaimed = append(reclaimed, stale)
				case platform.DockerAlreadyGone(removed):
					pc.Log("  " + stale + " was gone by the time this asked")
				default:
					pc.Warn("could not remove the builder " + stale + ": " +
						removed.TailText(3) + ". Its state volume stays on this host — " +
						"`docker buildx rm " + stale + "` by hand is the whole fix")
				}
			}
			// DANGLING IS THE WHOLE PERMISSION. A volume some container still holds is one this
			// run does not understand, whoever named it — the seed's own containers are gone by
			// now, so anything of ours that is still attached is attached to something else.
			dangling := b.Docker.DanglingVolumes(ctx)
			for _, volume := range PipelineSeedOnlyVolumes {
				if !slices.Contains(dangling, volume) {
					pc.Log("  " + volume + " is in use or already gone — left alone")
					continue
				}
				gone := b.Docker.RemoveVolume(ctx, volume, pc.Log)
				if gone.OK() {
					reclaimed = append(reclaimed, volume)
				} else {
					pc.Warn("could not remove " + volume + ": " + gone.TailText(3))
				}
			}
			if len(reclaimed) == 0 {
				pc.Note("nothing to reclaim")
			} else {
				pc.Note("removed " + strings.Join(reclaimed, ", "))
			}
			return nil
		}}
}
