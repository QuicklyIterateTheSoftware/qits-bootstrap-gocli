//go:build port_pipeline || pipeline_s3

package phases

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// --- the environment --------------------------------------------------------------------------

// pipelineRefusal is a refusal the environment phase does not retry: Java's
// IllegalArgumentException, which the attempt loop let through where it caught every
// IllegalStateException.
type pipelineRefusal struct{ message string }

func (r *pipelineRefusal) Error() string { return r.message }

// environment is ONE STANDING ENVIRONMENT — the one --platform-env names: the shared network and
// the PLATFORM flag. NO applications array; registration is derived from the repository's
// deployments.yml when a release enters.
//
// AND NO BRANCH, BECAUSE THERE IS NO SUCH COLUMN ANY MORE. An environment used to listen to
// environment/<name> and a green build of that ref deployed into it. The entry is a released
// VERSION now, so the deployer's entry tier is simply the row carrying the flag — the branch is
// gone from the table, from the create body and from the update body, and an older sender's is
// ignored rather than refused. Sending one would therefore be silent and mean nothing.
//
// The flag is not decoration; it is the whole of what makes this environment deploy anything.
// There is exactly one, every release enters at it, and the platform plane is deployed into it
// too — a platform service has a tier now, and only its wire alias stays bare.
//
// RECONCILE, NEVER RECREATE. A DELETE tears down every container of the environment, which here
// is the whole platform, the deployer included.
func (p *pipelinePhases) environment() engine.Phase {
	return engine.Phase{ID: "environment", Title: "reconcile the '" + p.boot.Config.EnvName +
		"' environment in qits-deployments", Action: func(ctx context.Context, pc engine.PhaseContext) error {
		// The seed restart can recreate the deployer moments before this call, and its OIDC
		// tenant needs a not-yet-recovered idp — a seconds-wide window where even reads 500.
		// Cutovers blip; callers retry. Bounded and visible, like every other wait here.
		var last error
		for attempt := 1; attempt <= 12; attempt++ {
			err := p.reconcileEnvironmentOnce(ctx, pc)
			if err == nil {
				return nil
			}
			var refusal *pipelineRefusal
			if errors.As(err, &refusal) || ctx.Err() != nil {
				return err
			}
			last = err
			pc.Status(fmt.Sprintf("the deployer is not answering yet (attempt %d/12) — %s",
				attempt, err.Error()))
			if err := bootSleep(ctx, 5_000); err != nil {
				return err
			}
		}
		return last
	}}
}

func (p *pipelinePhases) reconcileEnvironmentOnce(ctx context.Context, pc engine.PhaseContext) error {
	b := p.boot
	name := b.Config.EnvName
	has, err := b.Pd.HasEnvironment(ctx, name)
	if err != nil {
		return err
	}
	if has {
		// Re-asserts the platform flag, which is what carries a platform bootstrapped
		// before the flag existed onto it. Designating is a move on the deployer's side, so
		// asserting it on the row that already holds it changes nothing.
		if err := p.patch(ctx, name, api.Object("platform", api.Verbatim("true"))); err != nil {
			return err
		}
		pc.Log("  reconciled the existing '" + name + "' environment")
	} else {
		if err := p.refuseIfAnotherEnvironmentIsThePlatformOne(ctx, name); err != nil {
			return err
		}
		if err := p.refuseIfAProjectAlreadyHasThisName(ctx, pc, name); err != nil {
			return err
		}
		created, err := b.Pd.CreateEnvironment(ctx, name, Network)
		if err != nil {
			return err
		}
		if created.Status == 409 {
			// Created between the listing above and this POST. Take the row and
			// reconcile it.
			listed, err := b.Pd.HasEnvironment(ctx, name)
			if err != nil {
				return err
			}
			if !listed {
				return errors.New("environment create answered 409 but '" + name + "' is not listed")
			}
			if err := p.patch(ctx, name, api.Object("platform", api.Verbatim("true"))); err != nil {
				return err
			}
		} else if created.Status != 201 {
			return errors.New("environment create answered " + created.Describe())
		}
	}
	pc.Log("  environment " + name + " — network " + Network +
		", the platform environment: every release enters here")
	pc.Note(name)
	return nil
}

// refuseIfAnotherEnvironmentIsThePlatformOne is A PLATFORM ALREADY STANDS HERE UNDER ANOTHER NAME:
// STOP.
//
// This used to rename. A row called qits or dev — the names environments had before they were
// named after tiers — was PATCHed onto the wanted name, which kept its applications, its
// deployments and its containers rather than stranding them behind a second row nothing deploys.
// That was right for a migration with two known names and one destination. It is wrong for a knob:
// --platform-env makes any name reachable, so the rename would fire on a re-bootstrap that simply
// mistyped, or on one deliberately naming a second tier.
//
// And a rename is not what it looks like. The name is inside every wire alias, every deployed
// container's name and every idp client id, so PATCHing the row leaves the platform running as
// <old>-qits-* while every generated file addresses <new>-qits-*; the recorded secrets are keyed
// by the old name too, so the idp would be handed clients nothing holds credentials for. Not one of
// those is repaired by this phase, and half of them are only repaired by redeploying everything.
//
// So the boot stops with the two facts a person needs: what is standing here, and that unwrap is
// the way out. Moving the plane on a LIVE platform is a different operation — a PATCH on the
// deployer designating another tier, with the undeploy and redeploy that implies — and it is
// deliberately not this.
func (p *pipelinePhases) refuseIfAnotherEnvironmentIsThePlatformOne(ctx context.Context, wanted string) error {
	environment, ok, err := p.boot.Pd.PlatformEnvironment(ctx)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	standing := api.Text(environment, "name")
	return &pipelineRefusal{"The platform environment here is '" + standing +
		"', and this boot asks for '" +
		wanted + "'. Renaming it would leave every running container on " +
		standing + "-qits-* aliases and orphan the recorded IDP_SECRET_" +
		model.ClientKey(standing) +
		"_* entries in .qits-bootstrap.env. Run `qits-bootstrap unwrap` first, or " +
		"bootstrap with --platform-env " + standing + "."}
}

// refuseIfAProjectAlreadyHasThisName is A PROJECT ALREADY ANSWERS TO THIS NAME: STOP.
//
// An environment name and a project slug are read at the same place. The edge takes at most the
// first three labels of a Host header, and it asks position 1 whether it is an ENVIRONMENT before
// it reads it as a PROJECT — so <app>.<project>.<env>.<domain>, an application of a project, is
// decided at the same label <app>.<env>.<domain> spells its tier at. Bootstrapping an environment
// called after an existing project makes every one of that project's own names read as that
// tier's: the project label wins as an environment, the rest of the name is taken for an apex, and
// its applications are served out of the wrong tier at a domain that is not the domain.
//
// THE OTHER DIRECTION IS CLOSED AT THE SOURCE. qits-projects is handed
// QITS_PROJECTS_RESERVED_SLUGS and refuses every name on it, so a project cannot be created into
// this collision. That list is wider than this phase's question: it carries the environment names
// AND every label the platform publishes (registry, idp and the rest — see model.ReservedSlugs),
// because a project slug shadows a SERVICE label at position 0 as readily as it collides with a
// tier at position 1. This phase closes the one direction that service cannot see: an environment
// named after a project that is already there. Nothing here reserves a service label, and nothing
// needs to — an environment is not read at position 0.
//
// IT REFUSES RATHER THAN RENAMES, for the same reason the platform-environment check beside it
// does — the name is inside every wire alias, every container name and every recorded idp secret
// key, and none of that is repaired here.
//
// ON THE CREATE ARM ONLY, AND THAT IS THE SAME LINE RERUN-SAFETY IS ALWAYS DRAWN ON. An
// environment row that already stands is a platform that is already running under that name;
// refusing its rerun would strand it rather than repair anything. What this stops is a NEW
// environment being made into the collision, which is the only moment the choice is still open.
//
// A LISTING THAT DOES NOT ANSWER BLOCKS NOTHING. The read is one line of evidence, not a gate the
// boot has to pass through: qits-projects has answered several phases earlier for this run to have
// got here at all, and refusing a boot because a report-grade read timed out would be a worse
// failure than the one being prevented.
func (p *pipelinePhases) refuseIfAProjectAlreadyHasThisName(ctx context.Context, pc engine.PhaseContext,
	wanted string) error {
	slugs := p.projectSlugs(ctx)
	if len(slugs) == 0 {
		pc.Log("  no project list was read, so the slug collision check is skipped")
		return nil
	}
	if refusal, ok := pipelineEnvironmentNameRefusal(wanted, slugs); ok {
		return &pipelineRefusal{refusal}
	}
	return nil
}

// pipelineEnvironmentNameRefusal is the refusal an environment name earns from the project slugs,
// or none. Pure so the rule is provable without a platform.
func pipelineEnvironmentNameRefusal(wanted string, projectSlugs []string) (string, bool) {
	name := strings.ToLower(strings.TrimSpace(wanted))
	for _, slug := range projectSlugs {
		if strings.ToLower(strings.TrimSpace(slug)) == name {
			return "A project on this platform is already called '" + slug + "', and " +
				"this boot asks for an environment of the same name. The edge reads a " +
				"host positionally now — <app>[.<env>].<project>.<domain> — so neither " +
				"name takes the other's place and nothing misroutes; what is left is a " +
				"pair of names no person can tell apart, ci." + name + "." + slug +
				".<domain> being that project's own ci in an environment called " +
				"after it. This is the only moment either name can still be changed: " +
				"bootstrap with --platform-env under another name, or rename the project " +
				"first.", true
		}
	}
	return "", false
}

func (p *pipelinePhases) patch(ctx context.Context, environment, json string) error {
	response, err := p.boot.Pd.PatchEnvironment(ctx, environment, json)
	if err != nil {
		return err
	}
	if !response.OK() {
		return errors.New("environment " + environment + " reconcile failed: " + response.Describe())
	}
	return nil
}
