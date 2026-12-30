package phases

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// --- push, build, deploy — one application at a time -------------------------------------------

// seedDeploy is STEP TWO: A SEED IMAGE PUT LIVE BY THE DEPLOYER, before this host's runner exists
// and before the first build.
//
// The bootstrap goes in four steps, and this phase is the second: build locally everything the
// platform needs; bring the platform up as it runs in steady state; start the runner; and only then
// build. So each model.SeedDeployed application is handed to qits-deployments here exactly as it
// will be for the rest of its life — a released VERSION, whose image the deployer pulls as
// qits/<application>:<version> and whose spec it reads at that tag. The image under that tag is the
// seed build (seed-images-publish put it there); the version is the real one.
//
// THROUGH THE MANUAL DOOR, BECAUSE THERE IS NO BUILD TO ANNOUNCE IT.
// POST /deployments/api/events/software-released is the deployer's own door for a release nobody
// was listening for, and it takes the same (application, version) its bus subscriber does.
//
// RECORDED BEFORE IT IS HANDED OVER, in .qits-bootstrap.env, so a rerun knows the live image is a
// seed build. The train's release request deploys a newer version and clears the record (release).
// An application already live at this version, or at a newer one, is left alone and not recorded.
//
// The bootstrap ingress is not retired here any more: no seed deploy takes its port 80
// (qits-3273). It serves the progress page until it expires.
func (p *pipelinePhases) seedDeploy(name string) engine.Phase {
	repo := model.Repo(name)
	application := model.Application(name)
	return engine.Phase{ID: "seed-deploy-" + name, Title: repo + ": deploy the seed image at its release tag",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			// BEFORE ANYTHING IS HANDED OVER: a row the deployer writes for this hand-over must not
			// be taken for the baseline, or every later poll would call it stale.
			before, found, err := b.Pd.NewestDeployment(ctx, b.Config.EnvName, application)
			if err != nil {
				return err
			}
			baseline := deploymentBaseline{}
			if found {
				baseline = deploymentBaseline{id: api.Text(before, "id"), held: true}
			}
			version, err := p.restoreRelease(ctx, pc, name)
			if err != nil {
				return err
			}
			if strings.TrimSpace(version) == "" {
				return nil
			}
			// A rerun after the train: the release request deployed a newer version, and the seed
			// must not replace it with an older one.
			// Its ACTIVE row, not its newest one, which may be a later attempt that failed.
			active, ok, err := b.Pd.ActiveDeployment(ctx, b.Config.EnvName, application)
			if err != nil {
				return err
			}
			live := ""
			if ok {
				live = api.Text(active, "version")
			}
			if pipelineNewerRelease(live, version) {
				// The row alone is no proof (qits-5129): unwrap keeps the deployer's volume and
				// removes every service, and the deployer never deploys a vanished one again.
				if _, serving := p.platformContainer(ctx, name, live); serving {
					pc.Note("already live at " + live + ", newer than the seed's " + version)
					return nil
				}
				// The seed's version, not live: the manual door takes an older version than the
				// newest row (its tip check is only for a replayed release), and the train hands
				// live over again once its request is found FINALIZED.
				pc.Log("  " + application + " has an ACTIVE row at " + live +
					" but its service is gone — handing over the seed's " + version)
			}
			recorded := platform.NewBootstrapState(filepath.Join(b.State.WrapperDir,
				platform.BootstrapStateFileName))
			if err := recorded.Read(); err != nil {
				return err
			}
			already, err := p.alreadyLive(ctx, pc, name, application, version)
			if err != nil {
				return err
			}
			if already {
				if err := p.seedRecord(ctx, pc, name, application); err != nil {
					return err
				}
				fromSeed := ""
				if seeded, ok := recorded.SeedDeployed(application); ok && seeded == version {
					fromSeed = ", from its seed image"
				}
				pc.Note("already live at " + version + fromSeed)
				return nil
			}
			recorded.PutSeedDeployed(application, version)
			if err := recorded.Write(); err != nil {
				return err
			}
			pc.Status("handing " + application + " " + version + " to the deployer")
			answer, handed, err := p.handOver(ctx, b.StorageID(name), repo, application, version)
			if err != nil {
				return err
			}
			if !answer.OK() {
				return errors.New("the deployer refused " + application + " " + version +
					" at its manual door: " + answer.Describe())
			}
			pc.Log("  " + application + " " + version + " handed to the deployer — the seed " +
				"image, until the train replaces it with its release run's")
			// Not awaitDeployment, which only warns: every phase after this one needs the service,
			// and would stop for a reason of its own that says nothing of this.
			missed, err := p.missedDeployment(ctx, pc, handed, baseline)
			if err != nil {
				return err
			}
			if missed != "" {
				if strings.Contains(missed, pipelineSuccessorRefused) {
					return errors.New("the seed deployment of " + missed + ". The hand-started copy was not " +
						"removed and runs on. Mend that cause first: a rerun before is refused again")
				}
				return errors.New("the seed deployment of " + missed + ". " +
					p.copyGone(ctx, name) + "Start the " +
					"bootstrap again to resume: it passes by what is done and hands this image " +
					"over again. The deployer's own account: docker service logs --tail 100 " +
					platform.DockerStackService(platform.DockerStack,
						model.WireAlias(model.Deployments, b.Config.EnvName)))
			}
			return p.seedRecord(ctx, pc, name, application)
		}}
}

// pipelineSuccessorRefused begins the deployer's reason when nodes-control said, before the hand-started
// copy was removed, that it would not take its successor (qits-5767).
const pipelineSuccessorRefused = "nodes-control would not take the successor of"

// copyGone is what a deployment that broke off between the removal of the hand-started copy and the
// request for its successor left behind: nothing that serves (qits-5767). The deployer goes on by
// itself, but not when it restarted in between and the copy was the idp's. A rerun puts the copy back:
// seed-idp and seed-stack start what neither the deployer nor nodes-control has, with the labels of
// the stack file. It is "" while either is there.
func (p *pipelinePhases) copyGone(ctx context.Context, name string) string {
	b := p.boot
	deployed := model.WireAlias(name, b.Config.EnvName)
	seed := platform.DockerStackService(platform.DockerStack, deployed)
	services := b.Docker.ServiceNames(ctx)
	if !slices.Contains(model.SeedStack, name) || model.SeedDeployOnly[name] || len(services) == 0 || slices.Contains(services, deployed) ||
		slices.Contains(services, seed) {
		return ""
	}
	phase := "seed-stack"
	if name == "idp" {
		phase = "seed-idp"
	}
	return "Neither the hand-started " + seed + " nor its successor " + deployed + " is there now: the copy was " +
		"removed, and the deployer did not get to the successor. If it restarted in between, it cannot go on by " +
		"itself. The way out is to start the copy again and repeat the deployment, which the next run does (" +
		phase + ") when " + deployed + " is still not there. The two must never run together. "
}

// seedRecord is THE PRIVATE NAME OF A SERVICE DEPLOYED BEFORE qits-dns, WRITTEN INTO THE PUBLIC
// ZONE (qits-3261) — platform.SeedRecords*: <host>.qits A with the VIP the deployer just gave it, in
// qits-dns's shape, so qits-dns and the services before it can resolve it, and qits-dns adopts it
// unchanged. Asks the zone, never a resolver, for the reason dnsRecords gives. Any other
// application writes nothing.
//
// Two more are written here and not by seed-names, as nothing private serves them before (qits-5772):
// registry.qits.<domain>, which leaves this host's own address with the registry's seed deploy, and
// nodes.<domain>, from the first seed deploy of all on.
func (p *pipelinePhases) seedRecord(ctx context.Context, pc engine.PhaseContext, name, application string) error {
	if !platform.SeedRecordsWanted(name) && name != model.Artifacts && name != model.NodesControl {
		return nil
	}
	relative := platform.SeedRecordsRelativeName(name)
	services := platform.NewPrivateEdgeResolvers(p.boot.Runner)
	vip := services.VIP(ctx, application)
	if vip.Address == "" && name == model.NodesControl {
		// The hand-started one runs under this name too, and nodes-control replaces it in place.
		vip = services.ServiceVIP(ctx, model.WireAlias(name, p.boot.Config.EnvName))
	}
	if vip.Address == "" {
		domain, err := p.boot.Config.RequiredDomain()
		if err != nil {
			return err
		}
		return errors.New(application + " has no VIP on " + PrivateNetwork + " (" + vip.Why +
			"), so " + relative + "." + domain +
			" cannot be written. Rerun once it is deployed.")
	}
	replaced, written, err := p.writeRecord(ctx, pc, relative, vip.Address)
	if err != nil {
		return err
	}
	if written {
		return p.awaitServedRecords(ctx, pc, []pipelineServedName{
			{Name: relative, Address: vip.Address}}, replaced)
	}
	return nil
}

// pipelineServedName is one entry of the ordered map awaitServedRecords waits for: an address by
// name, relative to the zone.
type pipelineServedName struct {
	Name    string
	Address string
}

// seedNames is EVERY PRIVATE NAME OF platform.SeedRecordsNames EXISTS BEFORE THE FIRST SERVICE
// ASKS FOR ONE (qits-4838). The deployed services ask by name from their start on, the idp first
// and for names of services deployed after it. A resolver keeps "no such name" for up to an hour,
// but an address for a minute. So each name gets the address of the seed service that answers now,
// and the seed deploy of that application corrects it. One with no service yet is left out: on a
// first run that is qits-release, whose seed deploy writes it.
func (p *pipelinePhases) seedNames() engine.Phase {
	return engine.Phase{ID: "seed-names", Title: "write the private names the first deployments ask for",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			services := platform.NewPrivateEdgeResolvers(p.boot.Runner)
			var served []pipelineServedName
			replaced := false
			for _, name := range platform.SeedRecordsNames() {
				vip := services.VIP(ctx, model.Application(name))
				if vip.Address == "" {
					vip = services.ServiceVIP(ctx, "qits_"+model.WireAlias(name, p.boot.Config.EnvName))
				}
				if vip.Address == "" {
					pc.Log("  " + platform.SeedRecordsRelativeName(name) + " waits for its deployment: " +
						vip.Why)
					continue
				}
				written, ok, err := p.writeRecord(ctx, pc, platform.SeedRecordsRelativeName(name), vip.Address)
				if err != nil {
					return err
				}
				if ok {
					served = append(served, pipelineServedName{
						Name: platform.SeedRecordsRelativeName(name), Address: vip.Address})
					replaced = replaced || written
				}
			}
			if err := p.awaitServedRecords(ctx, pc, served, replaced); err != nil {
				return err
			}
			pc.Note(fmt.Sprintf("%d names", len(served)))
			return nil
		}}
}

// PipelineRecordServedWait is how long a written record may take to reach the zone's servers.
const PipelineRecordServedWait = 5 * time.Minute

// awaitServedRecords WAITS UNTIL EVERY SERVER OF THE ZONE ANSWERS THE NAMES WITH THEIR ADDRESSES
// (qits-4838), and after a change for as long again as a resolver keeps the old address. The next
// seed deploy needs it: the deployer reads the certificate from certificates.qits.<domain> once per
// deployment, and its service has just moved. A timeout is a warning, because the zone does hold
// the record. Java: the awaitServed(ctx, names, replaced) overload.
//
// names is the addresses by name, relative to the zone, in order; replaced is whether a resolver
// may still hold an older address.
func (p *pipelinePhases) awaitServedRecords(ctx context.Context, pc engine.PhaseContext,
	names []pipelineServedName, replaced bool) error {
	if len(names) == 0 {
		return nil
	}
	b := p.boot
	domain, err := b.Config.RequiredDomain()
	if err != nil {
		return err
	}
	open := append([]pipelineServedName(nil), names...)
	keys := make([]string, len(names))
	for i, n := range names {
		keys[i] = n.Name
	}
	var served int64
	_, err = engine.Await(ctx, pc, "the zone's name servers to answer "+strings.Join(keys, ", "),
		PipelineRecordServedWait, b.Config.PollInterval, func(ctx context.Context) (engine.Poll[bool], error) {
			for len(open) > 0 {
				next := open[0]
				answers, err := b.zoneServers.Addresses(ctx, domain, next.Name+"."+domain)
				if err != nil {
					return engine.PollPending[bool]("no answer: " + err.Error()), nil
				}
				wrong := len(answers) == 0
				for _, values := range answers {
					if len(values) != 1 || values[0] != next.Address {
						wrong = true
					}
				}
				if wrong {
					return engine.PollPending[bool](next.Name + " is " + pipelineJavaMap(answers) +
						", not " + next.Address), nil
				}
				open = open[1:]
			}
			now := time.Now().UnixMilli()
			if served == 0 {
				served = now
			}
			if !replaced || now-served >= b.recordTTL.Milliseconds() {
				return engine.PollDone(true, "served"), nil
			}
			return engine.PollPending[bool](fmt.Sprintf("served; the old address leaves the resolvers "+
				"%ds after that", int64(b.recordTTL.Seconds()))), nil
		})
	var timeout *engine.TimeoutError
	if errors.As(err, &timeout) {
		pc.Warn(timeout.Error() + ". Going on: the zone holds the records, but a deployment " +
			"that asks for one before it is served may fail")
		return nil
	}
	return err
}

// pipelineJavaMap is a map of lists as Java's toString printed it — {ns1.=[10.0.0.1]} — with the
// keys sorted, since the Java map had no order either.
func pipelineJavaMap(answers map[string][]string) string {
	keys := make([]string, 0, len(answers))
	for key := range answers {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, key := range keys {
		parts[i] = key + "=[" + strings.Join(answers[key], ", ") + "]"
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

// writeRecord makes the zone hold address for a name relative to it.
//
// It answers whether another value stood there before (replaced), and written false where Java
// answered null: a person's record stands there.
func (p *pipelinePhases) writeRecord(ctx context.Context, pc engine.PhaseContext, relative,
	address string) (replaced bool, written bool, err error) {
	b := p.boot
	domain, err := b.Config.RequiredDomain()
	if err != nil {
		return false, false, err
	}
	token := strings.TrimSpace(b.Config.DNSHetznerToken)
	if token == "" {
		return false, false, errors.New("QITS_DNS_HETZNER_TOKEN is unset, so this run cannot " +
			"write " + relative + "." + domain + " into the zone. Set it and rerun.")
	}
	zone := api.NewHetznerZone(b.HTTP, api.HetznerAPI, token, domain)
	var owned []platform.SeedRecordsOwned
	for _, exposure := range []string{api.Private, api.Public} {
		listing := zone.Labelled(ctx, exposure)
		if !listing.OK() {
			return false, false, errors.New("the zone was not read: " + listing.Failure +
				" — rerun to write " + relative + "." + domain)
		}
		for _, rrset := range listing.RrSets {
			owned = append(owned, platform.SeedRecordsOwned{RRSet: platform.ZoneRRSet{Name: rrset.Name,
				Type: rrset.Type, Values: rrset.Values, TTL: rrset.TTL}, Exposure: exposure})
		}
	}
	steps := platform.SeedRecordsPlan(owned, relative, address)
	if len(steps) == 0 {
		pc.Log("  " + relative + " A " + address + " is in the zone already")
		return false, true, nil
	}
	for _, step := range steps {
		var answer api.Response
		switch step.Action {
		case platform.SeedRecordsCreate:
			answer = zone.Create(ctx, relative, step.Type, step.Values, api.Private)
		case platform.SeedRecordsSetRecords:
			answer = zone.SetRecords(ctx, relative, step.Type, step.Values)
		case platform.SeedRecordsSetExposure:
			answer = zone.SetExposure(ctx, relative, step.Type, api.Private)
		case platform.SeedRecordsChangeTTL:
			answer = zone.ChangeTTL(ctx, relative, step.Type)
		case platform.SeedRecordsDelete:
			answer = zone.Delete(ctx, relative, step.Type)
		}
		what := strings.ToLower(step.Action.String()) + " " + relative + " " + step.Type
		if len(step.Values) > 0 {
			what += " " + strings.Join(step.Values, ", ")
		}
		if step.Action == platform.SeedRecordsCreate && answer.Status == 409 {
			// An unlabelled record at the name: a person's, which qits-dns never touches either.
			pc.Warn(what + " answered 409: the zone holds an unlabelled record at " +
				relative + ", which this run leaves alone. qits-dns and the services " +
				"before it resolve that record, not " + address + ".")
			return false, false, nil
		}
		if !answer.OK() {
			return false, false, errors.New(what + " answered " + answer.Describe() + " — rerun to write it")
		}
		pc.Log(fmt.Sprintf("  %s (qits-exposure=private, TTL %d)", what, api.HetznerTTL))
	}
	for _, step := range steps {
		if step.Action == platform.SeedRecordsSetRecords || step.Action == platform.SeedRecordsDelete {
			return true, true, nil
		}
	}
	return false, true, nil
}

// restoreRelease is THE TWO SCM FACTS A RELEASE IS MADE OF, ON THE GIT HOST: MAIN, THEN THE NEWEST
// RELEASE TAG — BOTH QUIETLY. Answers that version, or "" when the repository has none, which has
// been WARNED here and leaves the caller nothing to deploy.
//
// The seed deploy of step two starts this way, for the reasons in the comments below.
func (p *pipelinePhases) restoreRelease(ctx context.Context, pc engine.PhaseContext, name string) (string, error) {
	b := p.boot
	repo := model.Repo(name)
	application := model.Application(name)
	src := b.State.RepoDir(name)
	// THE BRANCH, NOT HEAD. A restoring boot leaves the checkout detached at the release
	// tag, so HEAD:refs/heads/main would push the RELEASE onto main — a rewind of the trunk
	// on the git host, refused as a non-fast-forward and wrong even where it was accepted.
	// The trunk is the local main branch and goes up as itself.
	if err := p.pushMain(ctx, pc, name, src); err != nil {
		return "", err
	}

	// WHICH VERSION DEPLOYS, read after main is up so the commit it names is already in the
	// store. A fact about the checkout, which an earlier phase of this same run refreshed.
	//
	// THE NEWEST RELEASE, NOT THE NEAREST TAG, and the two are different questions: a
	// release cut on an older commit and tagged later is nearer in history while being
	// older. It is asked exactly as the `sources` phase asks it — one function,
	// model.NewestRelease over the version-sorted merged tags — because that phase
	// stood this checkout at a tag and built the seed image from it. A deployment of
	// another version is a successor whose Flyway lineage its own seed has already run
	// past.
	version := model.NewestRelease(b.Git.TagsNewestFirst(ctx, src, "main"))
	if strings.TrimSpace(version) == "" {
		// Not a failed boot: the applications behind this one still deserve their turn, and
		// this is a fact about the repository rather than a contradiction in the platform.
		pc.Warn(repo + " has no release tag reachable from main, so there is no version to" +
			" deploy — a deployment is qits/" + application + ":<version> and nobody" +
			" has minted one. Cut a release through qits-projects and rerun")
		pc.Note("no release to deploy")
		return "", nil
	}
	pc.Log("  " + repo + " restores " + version)

	// ONE TAG, THE NEWEST, and that is a trade: pushing every tag would restore the whole
	// release history in one go, at one bus event and one full candidate sweep per tag
	// across every repository qits-ci knows. The older tags restore nothing this boot needs.
	pc.Status("pushing " + repo + " " + version)
	if _, err := b.Push(ctx, pc, repo+" "+version, src, b.GitURL(name),
		[]string{"qits.token=" + b.Config.PushToken}, "refs/tags/"+version); err != nil {
		return "", err
	}
	return version, nil
}

// alreadyLive: "Is it live at this version?" has ONE answer now: the deployment row under this
// tier.
//
// It had two while there were two planes. A platform service was read from its CONTAINER instead —
// the deployer named it qits-pd-<app>-<id8> with the tier segment dropped rather than filled, and
// that was the stronger evidence precisely because the row was keyed by an absent environment.
// There is no absent environment left, so every application has a row under a real tier and the
// container arm was reading the same fact the long way round.
func (p *pipelinePhases) alreadyLive(ctx context.Context, pc engine.PhaseContext, name, application,
	version string) (bool, error) {
	b := p.boot
	row, ok, err := b.Pd.ActiveDeployment(ctx, b.Config.EnvName, application)
	if err != nil {
		return false, err
	}
	if ok && version == api.Text(row, "version") {
		// The row alone is not proof: an unwrap keeps the deployer's volume, so rows survive
		// containers. Trusting a row whose container is gone skipped the dev plane on a warm
		// boot. The container named on the row must actually be running and not unhealthy.
		// The swarm driver names the SERVICE there, whose tasks are <service>.<slot>.<id>.
		containerName := api.Text(row, "containerName")
		running := false
		if strings.TrimSpace(containerName) != "" {
			for _, line := range b.Docker.Ps(ctx, "{{.Names}}|{{.Status}}") {
				parts := strings.Split(line, "|")
				if len(parts) >= 2 && (parts[0] == containerName ||
					strings.HasPrefix(parts[0], containerName+".")) &&
					!strings.Contains(parts[1], "unhealthy") {
					running = true
					break
				}
			}
		}
		// The hand-started nodes-control has the same name as its deployment (qits-5767), and only a
		// deployment has the deployer's label.
		if running {
			service, _, _ := strings.Cut(containerName, ".")
			deployed, err := b.serviceNames(ctx, "label="+PipelineDeploymentLabel)
			if err != nil {
				return false, err
			}
			if !slices.Contains(deployed, service) {
				pc.Log("  " + application + " has an ACTIVE row at " + version +
					" but runs as it was started by hand — deploying")
				return false, nil
			}
		}
		if running {
			pc.Log("  " + application + " already ACTIVE at " + version)
			return true, nil
		}
		pc.Log("  " + application + " has an ACTIVE row at " + version +
			" but its container is gone — redeploying")
	}
	return false, nil
}

// platformContainer is the container name of a platform service running this version, once docker
// says it is serving. The health check is this port's one addition to the script: a
// running/unhealthy container counted as live once, and the rollback that followed looked like a
// success.
func (p *pipelinePhases) platformContainer(ctx context.Context, name, version string) (string, bool) {
	return p.applicationContainer(ctx, model.Application(name), version)
}

// applicationContainer is platformContainer for an application as its deployments.yml spells it,
// which is what the train knows a deployable by.
func (p *pipelinePhases) applicationContainer(ctx context.Context, application, version string) (string, bool) {
	container, ok := p.applicationContainerAt(ctx, application, version)
	if !ok || !pipelineServing(container[1]) {
		return "", false
	}
	return container[0], true
}

// platformContainerAt is the container of a platform service at this version as {name, docker's
// status text} — serving or not, and preferring one that is.
//
// The status travels with the name because whether the wait is over is one question and what to
// SAY while it is not is another. "no healthy container at this version" never mentioned that the
// container was there and restarting, so the operator could not tell a build that had not finished
// from one that had crash-looped.
func (p *pipelinePhases) platformContainerAt(ctx context.Context, name, version string) ([2]string, bool) {
	return p.applicationContainerAt(ctx, model.Application(name), version)
}

// applicationContainerAt is platformContainerAt for an application as its deployments.yml spells it.
func (p *pipelinePhases) applicationContainerAt(ctx context.Context, application, version string) ([2]string, bool) {
	env := p.boot.Config.EnvName
	prefix := model.ApplicationPdNamePrefix(application, env)
	// The swarm driver deploys a SERVICE under the wire alias, and swarm names its task
	// containers <service>.<slot>.<taskid> — no qits-pd- prefix anywhere. Matching only the
	// docker driver's names left this wait blind while the deployer's log said "Deployed …
	// into the platform": measured on the third flip boot, 44 minutes staring at a healthy
	// healthy task.
	alias := model.ApplicationWireAlias(application, env)
	var notServing [2]string
	found := false
	// A pipe separator, deliberately: the process pipeline strips control characters — tabs
	// become spaces before a line reaches this loop (Ansi.clean), so a tab-separated format
	// parses as one field and no container ever matches. Found by the v3 proving run.
	for _, line := range p.boot.Docker.Ps(ctx, "{{.Names}}|{{.Image}}|{{.Status}}") {
		parts := strings.Split(line, "|")
		// The seed stack owns the very first deployer service, so its swarm tasks carry the
		// stack prefix: qits_<alias>.<slot>.<taskid>. A self-update keeps that name — the
		// driver replaces the service in place — so the platform shape has THREE spellings.
		if len(parts) < 3 || !(strings.HasPrefix(parts[0], prefix) ||
			strings.HasPrefix(parts[0], alias+".") ||
			strings.HasPrefix(parts[0], "qits_"+alias+".")) {
			continue
		}
		// A swarm task's image carries the manifest digest after the tag; the version this wait
		// matches is the TAG.
		image := parts[1]
		if digest := strings.IndexByte(image, '@'); digest >= 0 {
			image = image[:digest]
		}
		if !strings.HasSuffix(image, ":"+version) {
			continue
		}
		container := [2]string{parts[0], parts[2]}
		if pipelineServing(container[1]) {
			return container, true
		}
		// A cutover has two containers at one version for a moment; keep looking past the one
		// that is not serving, and remember it in case none of them is.
		if !found {
			notServing, found = container, true
		}
	}
	return notServing, found
}

// pipelineServing is: does docker's status text say this container is SERVING?
//
// Where there is a healthcheck its verdict is the only one worth reading: (healthy) ends the wait,
// (health: starting) and (unhealthy) are both "not yet". Neither is a failure decided here — the
// phase's own timeout bounds this wait, and a container still starting is precisely what a wait is
// for.
//
// Where there is no healthcheck there is no verdict, so being Up is the whole test. That also
// settles `Restarting (1) 4 seconds ago`, which carries no health suffix and is not Up. A
// crash-looping container used to pass this test: on the first PG-era bootstrap, phase 39 reported
// qits-platform-idp "ACTIVE qits-pd-qits-platform-idp-f325ef80" while the deployer's own gate was
// marking that same deployment FAILED. The boot marched on and stalled two phases later.
func pipelineServing(status string) bool {
	text := strings.ToLower(status)
	if strings.Contains(text, "(healthy)") {
		return true
	}
	if strings.Contains(text, "health: starting") || strings.Contains(text, "unhealthy") {
		return false
	}
	return strings.HasPrefix(text, "up")
}

// pipelineUpToDate is: did this push move NOTHING? Two phases ask it and both act on the answer, so
// it is one function: a deploy push that moved nothing announced no build, and a tag push that
// moved nothing announced no release.
//
// git spells it "Everything up-to-date" — hyphens. Matching only the spaced form meant no event was
// ever posted for an unchanged repo: environment applications were rescued by the stale-row replay,
// and a platform service hung for its whole timeout on an event nobody sent. Found by the tenth
// proving run. Match both spellings, and read the TAIL as well as the captured head: git says it
// last, and a long push fills the capture.
func pipelineUpToDate(push proc.ProcessResult) bool {
	text := strings.ToLower(push.TailText(50) + "\n" + push.Out())
	return strings.Contains(text, "up to date") || strings.Contains(text, "up-to-date")
}

// pipelineDeploymentVerdict is WHAT A DEPLOYMENT ROW AT THE PUSHED SHA SAYS, or "" while it says
// nothing yet and the wait goes on. Kept pure so the deployer's status vocabulary can be read
// without a deployer.
//
// The shape of the answer carries its meaning: the wait notes an outcome that starts with ACTIVE,
// and every other one, `DEPLOY <status>: <detail>`, is a deployment that did not land. What follows
// from that is the caller's: a seed deployment stops the boot, and the last redeployments after the
// train only warn.
func pipelineDeploymentVerdict(status, containerName, detail string) string {
	if status == "ACTIVE" {
		return "ACTIVE " + containerName
	}
	if PipelineTerminalDeploymentStatuses[status] {
		if strings.TrimSpace(detail) == "" {
			detail = "no detail"
		}
		return "DEPLOY " + status + ": " + detail
	}
	return ""
}

// awaitDeployment is missedDeployment where a deployment that does not land is a warning on an
// otherwise finished boot. It answers whether the deployment landed ACTIVE; every other ending has
// been warned here, but for a refusal, which is the caller's *deploymentRefused.
func (p *pipelinePhases) awaitDeployment(ctx context.Context, pc engine.PhaseContext, handed handedOver,
	baseline deploymentBaseline) (bool, error) {
	missed, err := p.missedDeployment(ctx, pc, handed, baseline)
	if err != nil {
		return false, err
	}
	if missed != "" {
		pc.Warn(missed)
	}
	return missed == "", nil
}

// deploymentBaseline is the newest deployment row before a hand-over, by its id — the Java's
// baselineRowId. With no earlier row there is none, the Java's null, and it matches no row at all:
// not even one whose id is blank.
type deploymentBaseline struct {
	id   string
	held bool
}

// is whether a row of this id is the baseline's.
func (b deploymentBaseline) is(id string) bool { return b.held && id == b.id }

// handedOver is a version given to the deployer at its manual door.
type handedOver struct {
	repoID, application, version string
	// before is the newest deployment request of this version before the hand-over, by its id, or ""
	// when there was none. It belongs to an earlier hand-over and says nothing of this one.
	before string
}

// handOver hands a version over at the manual door. The door answers before the deployer has read
// the release, so a 202 is no promise: a refusal comes as a deployment request (refusal).
func (p *pipelinePhases) handOver(ctx context.Context, repoID, repo, application, version string) (
	api.Response, handedOver, error) {
	pd := p.boot.Pd
	handed := handedOver{repoID: repoID, application: application, version: version}
	before, found, err := pd.NewestRequest(ctx, repoID, application, version)
	if err != nil {
		return api.Response{}, handed, err
	}
	if found {
		handed.before = api.Text(before, "id")
	}
	answer, err := pd.SoftwareReleased(ctx, repoID, p.boot.projectSlugOfRepository(repo), repo, application, version)
	return answer, handed, err
}

// deploymentRefused is THE DEPLOYER REFUSING A VERSION AFTER IT TOOK IT (qits-5531). It refuses for
// what it finds in the release or at the git host, such as a deployments.yml it cannot read or a
// missing tag. So the same version is refused again, and no caller may just advise a rerun.
type deploymentRefused struct {
	release, reason string
	// declined is that a person declined it, which the next hand-over does not repeat.
	declined bool
}

// what is the refusal without the way on.
func (r *deploymentRefused) what() string {
	if r.declined {
		return "the deployment of " + r.release + " was " + r.reason
	}
	return "the deployer refused " + r.release + ": " + r.reason
}

func (r *deploymentRefused) Error() string {
	if r.declined {
		return r.what() + "\nStart the bootstrap again to hand it over again."
	}
	return r.what() + "\nA start of the bootstrap hands the same version over and is refused again. So " +
		"correct the cause first. If it is in the release's own files, it takes a newer release of " +
		"the repository."
}

// refusal reads what became of the hand-over: a *deploymentRefused when the deployer refused it, or
// else what its request waits for, "" for nothing. A request that is held is no refusal: a person
// starts or declines it, so the wait goes on and says so.
func (p *pipelinePhases) refusal(ctx context.Context, handed handedOver) (string, error) {
	request, found, err := p.boot.Pd.NewestRequest(ctx, handed.repoID, handed.application, handed.version)
	if api.IllegalState(err) {
		return "", nil // the deployer or the idp restarts; the next poll asks again
	}
	if err != nil || !found || api.Text(request, "id") == handed.before {
		return "", err
	}
	if api.Text(request, "qualityGate") != "UNMET" {
		return "", nil // its deployment row says the rest
	}
	declined := api.Text(request, "declinedBy") != ""
	reason := api.Text(request, "gateDetail")
	switch {
	case strings.TrimSpace(reason) != "":
	case declined:
		reason = "declined by " + api.Text(request, "declinedBy")
	default:
		reason = "it names no reason"
	}
	if api.Text(request, "gateSettledAt") == "" {
		return "its deployment request " + api.Text(request, "id") + " is held: " + reason, nil
	}
	return "", &deploymentRefused{release: handed.application + " " + handed.version, reason: reason,
		declined: declined}
}

// missedDeployment is the wait for the deployer's row of this version: ACTIVE, or another terminal
// word. baseline is the newest row before the hand-over, which belongs to an earlier
// deployment and never ends the wait.
//
// It answers "" once the deployment is ACTIVE, or how it ended otherwise. A version the deployer
// refused has no row, and is a *deploymentRefused.
func (p *pipelinePhases) missedDeployment(ctx context.Context, pc engine.PhaseContext, handed handedOver,
	baseline deploymentBaseline) (string, error) {
	b := p.boot
	application, version := handed.application, handed.version
	env := b.Config.EnvName
	pdLog := newDeployLogStream(b.Docker, pc, application, model.WireAlias(model.Deployments, env),
		model.PdNamePrefix(model.Deployments, env))
	target := "a deployment row for " + application + " at " + version + " in " +
		b.Config.PlatformDeploymentsURL() + "/api/deployments"
	outcome, err := engine.Await(ctx, pc, target, b.Config.DeployTimeout, b.Config.PollInterval,
		func(ctx context.Context) (engine.Poll[string], error) {
			// The deployer's account of this application, before the verdict is read, so
			// "what is it doing" is answered in the same breath as "is it done".
			pdLog.follow(ctx)
			deploymentState := "no row yet"
			verdict := ""
			row, ok, err := b.Pd.NewestDeployment(ctx, env, application)
			// The Java's catch (IllegalStateException): a listing the deployer did not answer, or
			// no bearer to ask it with — the idp refusing a mint across a seed restart.
			if api.IllegalState(err) {
				return engine.PollPending[string](err.Error()), nil
			}
			if err != nil {
				return engine.Poll[string]{}, err
			}
			if ok {
				status := api.Text(row, "status")
				deploymentState = status
				if strings.TrimSpace(status) == "" {
					deploymentState = "PENDING"
				}
				stale := baseline.is(api.Text(row, "id"))
				if version == api.Text(row, "version") && !stale {
					verdict = pipelineDeploymentVerdict(status, api.Text(row, "containerName"),
						api.Text(row, "detail"))
				}
				if status == "ACTIVE" && verdict != "" {
					return engine.PollDone(verdict, status), nil
				}
				if stale {
					// A stale row is told apart by its ID, not its status, so no
					// terminal word of an earlier run ends this wait.
					deploymentState = "stale " + deploymentState + " row from an earlier run"
				} else if detail := api.Text(row, "detail"); detail != "" {
					// What it waits for, such as "[waiting for nodes-control …]" (qits-5767).
					deploymentState += ": " + detail
				}
			}
			// Before a row that failed: a release that waited for its file has a row too, which the
			// refusal ends, and only the refusal says that a rerun does not help.
			held, err := p.refusal(ctx, handed)
			if err != nil {
				return engine.Poll[string]{}, err
			}
			if verdict != "" {
				return engine.PollDone(verdict, deploymentState), nil
			}
			if held != "" {
				deploymentState += ", " + held
			}
			return engine.PollPending[string]("deployment " + deploymentState), nil
		})
	var timeout *engine.TimeoutError
	if errors.As(err, &timeout) {
		return fmt.Sprintf("%s %s did not end in %ds (QITS_DEPLOY_TIMEOUT). %s", application, version,
			int64(b.Config.DeployTimeout.Seconds()), timeout.Error()), nil
	}
	var refused *deploymentRefused
	if errors.As(err, &refused) {
		return "", refused
	}
	if err != nil {
		return "", fmt.Errorf("waiting for %s failed: %w", application, err)
	}
	if strings.HasPrefix(outcome, "ACTIVE") {
		pc.Log("  " + application + " " + outcome)
		pc.Note(outcome)
		return "", nil
	}
	return application + " " + version + " ended: " + outcome, nil
}

// pipelineWarmWhenGuardRefused: only the GUARD's own answers count as warm. 401 and 403 are the
// token being read and refused, which is the thing being waited for; a 400 or a 404 is the request
// never reaching the guard, and treating those as warm is what let a cold auth plane through — the
// release replay's authenticated call was then the first request to touch OIDC, and it 500'd.
func pipelineWarmWhenGuardRefused(response api.Response) api.Response {
	if response.Status == 401 || response.Status == 403 {
		return api.Response{Status: 200, Body: fmt.Sprintf("auth plane warm (%d)", response.Status)}
	}
	return response
}
