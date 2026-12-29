package phases

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// --- the seed stack ---------------------------------------------------------------------------

// seedIdp is THE IDP, UP ALONE AND BEFORE EVERYTHING ELSE.
//
// The seed services' idp clients are created against a RUNNING idp now rather than spelled into
// the generated files, and a client that does not exist yet cannot be handed to a container. So
// the order is: resolve the bootstrap's own pair, start the idp with it, create the five
// clients, and only then render the compose file that carries their secrets.
//
// It is a subset of the same generated stack the whole seed comes up from — one service, cut out
// with platform.ComposeTemplateOnly exactly the way stackFile cuts one for a partly
// deployer-managed platform. Rendered here rather than read from boot.state.composeFile, because
// compose-file has not run yet: it is below idp-clients for the very reason this phase is above
// it.
//
// docker stack deploy of a subset ADDS to the stack rather than replacing it — nothing here
// prunes — so seed-stack later deploys the whole file over this without the idp being restarted
// for it.
//
// postgres is already answering: seed-postgres started it by hand, in both arms of the plan, and
// the idp refuses to boot without its database.
//
// A RERUN OVER A DEPLOYED IDP STARTS NOTHING (qits-4839): the seed one would hold the same alias
// and write the same database beside it. Nor over a seed one that nodes-control has taken over
// (PipelineNodesLabel).
func (p *pipelinePhases) seedIdp() engine.Phase {
	b := p.boot
	return engine.Phase{ID: "seed-idp", Title: "bring the idp up alone", Action: func(ctx context.Context, pc engine.PhaseContext) error {
		if err := b.Docker.EnsureNetwork(ctx, Network, pc.Log); err != nil {
			return err
		}
		alias := model.WireAlias("idp", b.Config.EnvName)
		if slices.Contains(pipelineSeedPlan(b.Docker.RunningNames(ctx), b.Docker.ServiceNames(ctx),
			b.Config.EnvName).Managed, alias) ||
			slices.Contains(b.deployedServices(ctx), platform.DockerStackService(platform.DockerStack, alias)) {
			pc.Log("  " + alias + " is deployer-managed — no seed idp beside it")
			if err := b.AwaitHealth(ctx, pc, "the idp", b.Idp.Health); err != nil {
				return err
			}
			pc.Note(alias + " is the deployer's")
			return nil
		}
		file := filepath.Join(b.State.WrapperDir, "docker-stack.qits.idp.yml")
		if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		tokens, err := newSeedPhases(b).tokens(ctx)
		if err != nil {
			return err
		}
		if err := os.WriteFile(file, []byte(platform.ComposeTemplateOnly(
			platform.ComposeTemplate(tokens), []string{alias})), 0o644); err != nil {
			return err
		}
		pc.Log("  " + filepath.Base(file) + ": " + alias + " alone")
		if err := Must(b.Docker.StackDeploy(ctx, file, platform.DockerStack, 30*time.Minute, pc.Log),
			"docker stack deploy of "+alias+" failed"); err != nil {
			return err
		}
		// Waited for, like every other remote thing this program needs: the phase below asks
		// this service to create five clients, and a silent wait is a bug in this repository.
		if err := b.AwaitHealth(ctx, pc, "the idp", b.Idp.Health); err != nil {
			return err
		}
		pc.Note(alias)
		return nil
	}}
}

// seedStackUp deploys the seed stack. Java: PipelinePhases.seedStackUp.
func (p *pipelinePhases) seedStackUp() engine.Phase {
	b := p.boot
	return engine.Phase{ID: "seed-stack", Title: "deploy the seed stack", Action: func(ctx context.Context, pc engine.PhaseContext) error {
		if err := b.Docker.EnsureNetwork(ctx, Network, pc.Log); err != nil {
			return err
		}
		// No phase starts a store or a mirror by hand since qits-889, but a machine an earlier
		// bootstrap ran on can still carry the hand-started, ungated store it left behind.
		// Replace it so the stack starts the real service with the audience it validates
		// against; otherwise every admin write reaches it unguarded.
		artifacts := model.WireAlias("artifacts", b.Config.EnvName)
		if slices.Contains(b.Docker.AllNames(ctx), artifacts) {
			pc.Log("  replacing the bootstrap artifact registry with the authenticated seed service")
			b.Docker.RemoveContainer(ctx, artifacts, pc.Log)
		}
		// The same hand-off for postgres: seed-postgres started it by hand, and the stack has
		// to own the server it is about to declare or two of them write one cluster. The
		// recreate keeps the data — the volume is the cluster — and it is env-safe, because
		// POSTGRES_PASSWORD applies at initdb only and this cluster is already initialised.
		//
		// Asking for the ALIAS is what makes this leave a deployed postgres alone: the deployer
		// names its own containers qits-pd-…, and a stack names its own <stack>_<service>.<n>.…
		// — so a container answering to the bare alias was started by hand and by this run.
		postgres := model.WireAlias(model.PrivatePostgres, b.Config.EnvName)
		if slices.Contains(b.Docker.AllNames(ctx), postgres) {
			pc.Log("  handing the seed " + postgres + " over to the stack, from the same volume")
			b.Docker.RemoveContainer(ctx, postgres, pc.Log)
		}
		plan := pipelineSeedPlan(b.Docker.RunningNames(ctx), b.Docker.ServiceNames(ctx), b.Config.EnvName)
		for _, alias := range plan.Managed {
			pc.Log("  " + alias + " is deployer-managed — the stack leaves it alone")
		}
		// THE DEPLOYER UPDATES ITSELF IN PLACE, so its release runs under the seed's own service
		// name and no bare alias tells it apart (qits-4839). The label it writes on every
		// service it deploys does; the stack file would roll the seed image back over it. The same
		// goes for a service that nodes-control took over (qits-5767).
		released := b.deployedServices(ctx)
		// A superseded one that nodes-control runs is the deployer's to remove, through
		// nodes-control: removed here, the agent would make it again.
		plan.Stale = slices.DeleteFunc(plan.Stale, func(service string) bool {
			return slices.Contains(released, service)
		})
		if len(plan.Stale) > 0 {
			// AND REMOVING THEM IS THE SWARM-SHAPED HALF OF THAT RULE. A compose sibling stayed
			// down once the deployer's cutover removed its container; a SERVICE's task is
			// restarted by swarm within seconds, so a seed service left standing beside a
			// deployed container is not idle — it is a second holder of the alias, for good.
			pc.Log("  removing " + strings.Join(plan.Stale, ", ") +
				": the deployer manages those applications now")
			if err := Must(b.Docker.ServiceRm(ctx, plan.Stale, pc.Log),
				"removing the superseded seed services failed"); err != nil {
				return err
			}
		}
		deploy := make([]string, 0, len(plan.Deploy))
		removed := false
		for _, alias := range plan.Deploy {
			if slices.Contains(released, platform.DockerStackService(platform.DockerStack, alias)) {
				removed = true
				continue
			}
			deploy = append(deploy, alias)
		}
		if removed {
			pc.Log("  a release runs under its seed service's name — the stack leaves it alone")
		}
		if len(deploy) == 0 {
			pc.Log("  the whole seed is deployer-managed — nothing to deploy")
			pc.Note("nothing to start")
			return nil
		}
		file, err := p.stackFile(ctx, pc, deploy)
		if err != nil {
			return err
		}
		if err := Must(b.Docker.StackDeploy(ctx, file, platform.DockerStack, 30*time.Minute, pc.Log),
			"docker stack deploy failed"); err != nil {
			return err
		}
		pc.Note(strings.Join(deploy, " "))
		return nil
	}}
}

// stackFile is the file this run deploys: the generated one when the whole seed is this run's to
// start, and a subset of it when some of the seed is the deployer's.
//
// docker stack deploy takes no service list, so the choice is made in the file — see
// platform.ComposeTemplateOnly. The whole file stays where it was written, because it is what the
// platform's seed IS; the subset is a working file of this phase and says so in its name.
func (p *pipelinePhases) stackFile(_ context.Context, pc engine.PhaseContext, deploy []string) (string, error) {
	whole := p.boot.State.ComposeFile
	if len(deploy) == len(model.SeedStack) {
		return whole, nil
	}
	subset := filepath.Join(filepath.Dir(whole), "docker-stack.qits.partial.yml")
	if err := os.Remove(subset); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	text, err := os.ReadFile(whole)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(subset, []byte(platform.ComposeTemplateOnly(string(text), deploy)), 0o644); err != nil {
		return "", err
	}
	pc.Log("  " + filepath.Base(subset) + ": " + strconv.Itoa(len(deploy)) + " of " +
		strconv.Itoa(len(model.SeedStack)) + " services, the rest being deployer-managed")
	return subset, nil
}

// seedHealth waits for the seed services.
//
// idp first: with the gate on, every call this run makes by hand needs a token — the release
// announcements, the releases handed to the deployer, and the environment reconcile.
// qits-deployments before anything asks it for an environment operation — it owns the topology
// and the socket both, so nothing else can answer for it.
//
// The edge comes up before any projected deployment route exists. Seed services are therefore
// checked through their fixed qits-net aliases; public routing is only authoritative after
// deployment events have been projected.
func (p *pipelinePhases) seedHealth() engine.Phase {
	b := p.boot
	return engine.Phase{ID: "seed-health", Title: "wait for the seed services", Action: func(ctx context.Context, pc engine.PhaseContext) error {
		env := b.Config.EnvName
		get := func(url string) func(ctx context.Context) api.Response {
			return func(ctx context.Context) api.Response { return b.HTTP.Get(ctx, url, map[string]string{}) }
		}
		steps := []struct {
			what  string
			probe func(ctx context.Context) (api.Response, error)
		}{
			// DERIVED, not spelled: this pair used to be the only two addresses in this file
			// concatenated by hand, and they were bare because a platform service had no tier. Both
			// planes carry the qualifier now, so a literal here would be a name that stops
			// answering the day the bare alias is withdrawn — and nothing would say so but a wait
			// that times out.
			{model.WireAlias("idp", env) + " (no host port, dialled on qits-net)",
				pipelineInfallible(get(b.Config.IdpDialURL() + "/q/health/ready"))},
			// THE PLATFORM CA AND THE CERTIFICATE'S WRITER (qits-3273), before the registry that
			// serves what it writes: its readiness includes its database and its CA.
			{model.WireAlias(model.Certificates, env) + " (the platform CA, on qits-net)",
				pipelineInfallible(get(b.Config.CertificatesURL() + "/q/health/ready"))},
			// THE BYTE PLANE'S THREE, each at its own alias. They are polled together because they
			// fail together in the same way — a store, a cache and a git host are three services
			// now, and "the registry answers" stopped being one question at the split.
			{model.WireAlias(model.Artifacts, env) + " (the store, on qits-net)",
				pipelineInfallible(b.Artifacts.Health)},
			// BEFORE git-repos, which is two phases away and PUTs a repository per platform
			// repository against it. Its readiness includes the database it refuses to boot
			// without, which is exactly what those calls need.
			{model.WireAlias(model.Githost, env) + " (the git host, on qits-net)",
				pipelineInfallible(b.Githost.Health)},
			// THE PROJECTS, waited for beside the git host. Its readiness is its two databases,
			// which is what qits-project needs to find or create the qits project — the project
			// every (storage id, name) pair is then registered under at the git host's registry.
			{model.WireAlias(model.Projects, env) + " (the projects, on qits-net)", b.Projects.Health},
			// No qits-ci: it is retired (qits-3382) and no part of the seed (qits-4058).
			{model.WireAlias(model.Deployments, env) + " (on qits-net)", b.Pd.Health},
			// THE BUS, and it is waited for here rather than trusted to arrive: every green build
			// of this run travels outbox -> this service -> the deployer's subscriber, and
			// the first push is two phases away. Its fixed alias is available before the edge has
			// projected any deployment endpoint.
			//
			// No auth-plane probe below for it: it enforces no machine gate, so there is no tenant
			// to warm.
			{model.WireAlias(model.Events, env) + " (the bus, on qits-net)",
				pipelineInfallible(get(b.Config.EventsURL() + "/q/health/ready"))},
			// THE TARGETS' OWNER, in the seed since qits-1547: the localhost target registers with
			// it before the first release request, and its readiness includes the two databases it
			// refuses to boot without.
			{model.WireAlias("system", env) + " (the targets, on qits-net)", b.System.Health},
			// THE SERVICE PHASE 1 GAINED (qits-889). Nothing in the seed window calls it, but it
			// is seed-deployed below at its release tag, and a seed-deploy waits on the deployment
			// row — a seed service that never came up is a cutover with nothing to hand over,
			// found here in one line rather than there in a timeout.
			// The Go service since qits-3354, at the health path its deployments.yml names.
			{model.WireAlias(model.Workspaces, env) + " (the workspaces, on qits-net)",
				pipelineInfallible(get("http://" + model.WireAlias(model.Workspaces, env) +
					":8080/workspaces/q/health/ready"))},
			// Health is not enough with the machine gate on: a freshly (re)created service
			// initializes its OIDC tenant lazily on the FIRST request, and if that races idp's own
			// restart, every request 500s for a few seconds — reads included. Poll one read per
			// guarded service until it answers non-5xx, so every phase after this one inherits a
			// warm auth plane.
			// WRITE-shaped probes, deliberately: a read does not initialize the OIDC tenant on
			// every service, so a read-probe can pass while the first real write still hits the
			// idp race and 500s.
			//
			// The probe CARRIES A BEARER, and that is the whole point of it. Nothing initializes
			// the tenant until a request actually presents a credential to validate — so an
			// unauthenticated body is rejected at validation (400) by a service whose auth plane is
			// still stone cold, and the probe passes having proved nothing. A junk bearer answers
			// 401 once the tenant is warm and 5xx before it. Measured, not assumed: `{}` with no
			// header answers 400, `{}` with one answers 401. qits-ci had the same probe until it
			// left the seed (qits-4058).
			// THE DOOR THIS RUN ACTUALLY USES, and that is why it is the probe: /events/
			// build-succeeded is gone from the deployer and answers 404, which reads as "not warm"
			// and would spin here for the phase's whole timeout.
			{model.WireAlias(model.Deployments, env) + " auth plane (junk bearer -> 401)",
				pipelineInfallible(func(ctx context.Context) api.Response {
					return pipelineWarmWhenGuardRefused(b.HTTP.PostJSON(ctx,
						b.Config.PlatformDeploymentsURL()+"/api/events/software-released",
						"{}", PipelineProbeBearer))
				})},
		}
		for _, step := range steps {
			if err := p.awaitHealthFallible(ctx, pc, step.what, step.probe); err != nil {
				return err
			}
		}
		return nil
	}}
}

// pipelineInfallible is a health probe that cannot fail, as one that can.
func pipelineInfallible(probe func(ctx context.Context) api.Response) func(ctx context.Context) (api.Response, error) {
	return func(ctx context.Context) (api.Response, error) { return probe(ctx), nil }
}

// awaitHealthFallible is Boot.AwaitHealth over a probe that can fail — the same wait, window,
// interval and lines. The Go clients that present the bootstrap's token answer an error where the
// Java ones threw, and a probe's error ends the wait, as the Java probe's exception did. Not in the
// Java: Boot.awaitHealth took either kind of probe.
func (p *pipelinePhases) awaitHealthFallible(ctx context.Context, pc engine.PhaseContext, what string,
	probe func(ctx context.Context) (api.Response, error)) error {
	_, err := engine.Await(ctx, pc, what, p.boot.Config.HealthTimeout, 5*time.Second,
		func(ctx context.Context) (engine.Poll[api.Response], error) {
			response, err := probe(ctx)
			if err != nil {
				return engine.Poll[api.Response]{}, err
			}
			if response.OK() {
				return engine.PollDone(response, "ready"), nil
			}
			return engine.PollPending[api.Response](response.Describe()), nil
		})
	if err != nil {
		return err
	}
	pc.Log("  " + what + " ready")
	return nil
}
