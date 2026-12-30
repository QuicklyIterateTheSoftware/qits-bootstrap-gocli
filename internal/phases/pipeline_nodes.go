package phases

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-integrations-golib/docker"
)

// nodes-control FIRST (qits-5767): every service of the platform is made by nodes-control, whose agent
// on the host talks to Docker. So nodes-control and the agent are there before the first deployment,
// and the three services that a deployment needs are nodes-control's before it too:
//
//	nodes-control      its service, by hand, and healthy
//	node-agent         the agent on this host, through a temporary way
//	nodes-takeover     nodes-control, postgres and the deployer: taken over as they run
//	(the seed deploys, nodes-control's own first)
//	(this host's way into qits-private: pipeline_network.go)
//	node-agent-home    the agent at nodes-control's real address, and the temporary way gone
//	nodes-homes        at the end: every service is nodes-control's
//
// EVERY CALL OF THE DEPLOYER'S HOMES IS IN THIS FILE: ServiceHomes and MoveHome. qits-deployments'
// README, "On a new platform", is what they follow.
//
// Each phase asks what is there before it changes anything, so that a run that broke off anywhere goes
// on, and a run on a finished platform changes nothing.

// pipelineNodesTakenOver is the services that nodes-control takes over before the first deployment, in
// this order. Without them no deployment works: each goes through nodes-control, is carried out by the
// deployer, and has its databases made in postgres.
var pipelineNodesTakenOver = []string{model.NodesControl, model.PrivatePostgres, model.Deployments}

const (
	// PipelineNodesWait bounds each wait for the agent and for a takeover, QITS_EDGE_READY_TIMEOUT
	// permitting.
	PipelineNodesWait = 10 * time.Minute
	// PipelineNodesGrace is how long an agent that has joined at its real address may take to be seen
	// before it is joined again: nodes-control may have just started.
	PipelineNodesGrace = 2 * time.Minute
	// nodeAgentTokenMinutes is how long a join token works. It is used at once.
	nodeAgentTokenMinutes = 15
)

// pipelineNodesAskAgain is after how long without any news a takeover is asked for again. A test
// shortens it.
var pipelineNodesAskAgain = time.Minute

// nodesControlImage is the repository of the seed image of nodes-control.
const nodesControlImage = "qits/" + model.NodesControl

// nodesWait is wait, or QITS_EDGE_READY_TIMEOUT when that is shorter.
func (p *pipelinePhases) nodesWait(wait time.Duration) time.Duration {
	return min(wait, p.boot.Config.EdgeReadyTimeout)
}

// --- nodes-control ----------------------------------------------------------------------------

// nodesControl starts nodes-control by hand, before anything can deploy it.
//
// A SERVICE OF ITS OWN AND NOT ONE OF THE STACK: it runs under the name that the deployer gives it, so
// that its first deployment updates it in place. It is the one service that cannot be replaced by a
// second one beside it, because it is what carries the replacement out.
//
// ITS CREDENTIALS ARE THE DEPLOYER'S FROM THE START. The first deployment of any other seed service
// finds no row in the deployer's registry and makes new passwords, which the running copy never
// hears of. nodes-control would lose its database in the middle of its own deployment. So the rows are
// written first, and without them nothing is started.
func (p *pipelinePhases) nodesControl() engine.Phase {
	return engine.Phase{ID: "nodes-control", Title: "start nodes-control, which makes every service from here on",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			alias := model.WireAlias(model.NodesControl, b.Config.EnvName)
			switch {
			case slices.Contains(b.deployedServices(ctx), alias):
				pc.Log("  " + alias + " is the deployer's or nodes-control's own already — it stays as it is")
				if err := p.renameNodesControlDatabase(ctx, pc, alias); err != nil {
					return err
				}
			default:
				if err := p.startNodesControl(ctx, pc, alias); err != nil {
					return err
				}
			}
			if err := p.awaitHealthFallible(ctx, pc, alias+" (on "+Network+")", b.Nodes.Health); err != nil {
				return pipelineAdvice(err, "nodes-control does not become healthy, and nothing can be "+
					"deployed without it: `docker service ps --no-trunc "+alias+"` and `docker service logs "+
					alias+"` say why. Then rerun: a copy that nobody deployed yet is made anew")
			}
			if b.State.TargetID == "" {
				pc.Note(alias)
				return nil
			}
			// It reads the targets of qits-system, and gives a join token only for one it knows.
			if err := p.awaitNodes(ctx, pc, "nodes-control to know target "+p.targetLabel(ctx),
				p.nodesWait(PipelineNodesWait), func(ctx context.Context) (string, error) {
					nodes, said, err := nodesListed(b.Nodes.Nodes(ctx))
					if err != nil || said != "" {
						return said, err
					}
					if !slices.ContainsFunc(nodes, func(node api.Node) bool {
						return api.Text(node, "id") == b.State.TargetID
					}) {
						return "it lists " + strconv.Itoa(len(nodes)) + " nodes, and not this one", nil
					}
					return "", nil
				}); err != nil {
				return pipelineAdvice(err, "nodes-control reads the targets from qits-system. `docker service logs "+
					alias+"` says whether it gets them. Then rerun")
			}
			pc.Note(alias)
			return nil
		}}
}

// renameNodesControlDatabase tells a nodes-control that an earlier bootstrap started, and that no
// deployment has replaced yet, the new name of its database (qits-5902). Without it, it could not carry out
// its own first deployment. It is an update of the service: the labels stay, and with them the
// service stays nodes-control's.
func (p *pipelinePhases) renameNodesControlDatabase(ctx context.Context, pc engine.PhaseContext, alias string) error {
	// Its environment has secrets, so only a yes is asked for.
	asked := p.boot.Docker.Run(ctx, proc.CmdOf(docker.Argv{Binary: platform.DockerBin}.ServiceInspect(alias,
		"{{range .Spec.TaskTemplate.ContainerSpec.Env}}{{if eq . \"QITS_RESOURCE_DB_USERNAME="+
			SeedNodesControlDatabaseBefore+"\"}}yes{{end}}{{end}}")).WithTimeout(time.Minute), nil)
	if err := Must(asked, "asking Docker for the database of "+alias+" failed"); err != nil {
		return err
	}
	if asked.Trimmed() != "yes" {
		return nil
	}
	pc.Log("  " + alias + " is told the new name of its database, " + SeedNodesControlDatabase)
	return Must(p.boot.Docker.Run(ctx, proc.CmdOf([]string{platform.DockerBin, "service", "update", "--detach",
		"--no-resolve-image",
		"--env-add", "QITS_RESOURCE_DB_URL=" + nodesControlDatabaseURL(p.boot.Config.EnvName, SeedNodesControlDatabase),
		"--env-add", "QITS_RESOURCE_DB_USERNAME=" + SeedNodesControlDatabase, alias}).WithTimeout(5*time.Minute), pc.Log),
		"telling "+alias+" the name of its database failed")
}

// startNodesControl records the credentials and creates the service, in the place of a copy that a
// broken run left: nobody else has touched one without a label of the deployer or of nodes-control.
func (p *pipelinePhases) startNodesControl(ctx context.Context, pc engine.PhaseContext, alias string) error {
	b := p.boot
	application := model.Application(model.NodesControl)
	secrets := map[string]string{
		"QITS_RESOURCE_DB_PASSWORD":          b.State.PgNodesControlPassword,
		"QITS_RESOURCE_EVENTSTREAM_PASSWORD": b.State.PgNodesControlEventstreamPassword,
		"QITS_RESOURCE_IDP_CLIENT_SECRET":    b.State.ServiceClientSecrets[application],
	}
	for _, name := range nodesControlSecretNames {
		if secrets[name] == "" {
			return errors.New("nodes-control has no " + name + ": seed-postgres and idp-clients make them, " +
				"and one of them did not run. Rerun the whole bootstrap")
		}
	}
	domain, err := b.Config.RequiredDomain()
	if err != nil {
		return err
	}
	wrote := false
	err = b.askPostgres(ctx, SeedDeploymentsDatabase, func(registry platform.PgSession) error {
		env := b.Config.EnvName
		if err := platform.PgWriteIdpClient(ctx, registry, application, env, alias,
			secrets["QITS_RESOURCE_IDP_CLIENT_SECRET"]); err != nil {
			return err
		}
		if err := platform.PgRecordDatabase(ctx, registry, application, env, "db",
			SeedNodesControlDatabase, secrets["QITS_RESOURCE_DB_PASSWORD"]); err != nil {
			return err
		}
		if err := platform.PgRecordDatabase(ctx, registry, application, env, "eventstream",
			SeedNodesControlEventstreamDatabase, secrets["QITS_RESOURCE_EVENTSTREAM_PASSWORD"]); err != nil {
			return err
		}
		wrote = true
		return nil
	})
	if err == nil && !wrote {
		err = errors.New("postgres has no database " + SeedDeploymentsDatabase)
	}
	if err != nil {
		return fmt.Errorf("the credentials of nodes-control could not be recorded at the deployer: %w. It was "+
			"not started: its first deployment would give it others while it runs. Rerun once postgres and "+
			"qits-deployments answer", err)
	}
	pc.Log("  recorded at the deployer: its idp client and its two databases")
	if slices.Contains(b.Docker.ServiceNames(ctx), alias) {
		pc.Log("  " + alias + " is of a run that broke off — made anew")
		if err := Must(b.Docker.ServiceRm(ctx, []string{alias}, pc.Log), "removing "+alias+" failed"); err != nil {
			return err
		}
	}
	create := proc.CmdOf(nodesControlCreate(b.Config.EnvName, domain)).WithTimeout(5 * time.Minute)
	for _, name := range nodesControlSecretNames {
		create.WithEnv(name, secrets[name]).Mask(secrets[name])
	}
	return Must(b.Docker.Run(ctx, create, pc.Log), "creating the service "+alias+" failed")
}

// --- the agent --------------------------------------------------------------------------------

// nodeAgent installs the agent on this host, and waits until it carries out what nodes-control wants in the
// swarm of this host.
//
// The host reaches nodes-control through the temporary way (node_agent.go) until node-agent-home. An
// agent that has joined at the real address and works needs none, and one that a broken run joined
// through the way gets the way back.
func (p *pipelinePhases) nodeAgent() engine.Phase {
	return engine.Phase{ID: "node-agent", Title: "install nodes-control's agent on this host",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			domain, err := b.Config.RequiredDomain()
			if err != nil {
				return err
			}
			if b.State.TargetID == "" {
				return p.nodeAgentElsewhere(ctx)
			}
			state, err := p.nodeAgentState(ctx)
			if err != nil {
				return err
			}
			if state.URL == nodeAgentURL(domain) && state.Active {
				err := p.awaitNodeAgent(ctx, pc, min(PipelineNodesGrace, p.nodesWait(PipelineNodesWait)))
				var still *engine.TimeoutError
				if err != nil && !errors.As(err, &still) {
					return err
				}
				if err == nil {
					pc.Log("  the agent has joined at " + state.URL + " and works")
					if err := p.closeNodeAgentWay(ctx, pc); err != nil {
						return err
					}
					return p.awaitNothingEnding(ctx, pc)
				}
				pc.Log("  the agent has joined at " + state.URL + " and does not reach it now — it is joined again " +
					"through the temporary way")
			}
			if err := p.openNodeAgentWay(ctx, pc, domain); err != nil {
				return err
			}
			said := ""
			if state.URL != nodeAgentTemporaryURL(domain) || !state.Active || !p.nodeAgentWorksNow(ctx) {
				if err := p.withdrawLostServices(ctx, pc); err != nil {
					return err
				}
				if said, err = p.joinNodeAgent(ctx, pc, nodeAgentTemporaryURL(domain), domain); err != nil {
					return err
				}
			}
			if err := p.awaitNodeAgent(ctx, pc, p.nodesWait(PipelineNodesWait)); err != nil {
				if said != "" {
					said = "\nThe join said: " + said
				}
				return pipelineAdvice(err, "The agent was installed. On this host, `sudo nodes-agent status` and "+
					"`journalctl -u nodes-agent -u nodes-agent-docker` say what it misses. Then rerun"+said)
			}
			if err := p.awaitNothingEnding(ctx, pc); err != nil {
				return err
			}
			pc.Note("joined as " + p.targetLabel(ctx))
			return nil
		}}
}

// nodeAgentElsewhere is a platform whose targets are other machines': this host joins as none of them,
// and that is right only where nodes-control has a manager already.
func (p *pipelinePhases) nodeAgentElsewhere(ctx context.Context) error {
	swarms, said, err := nodesListed(p.boot.Nodes.Swarms(ctx))
	if err != nil {
		return err
	}
	for _, swarm := range swarms {
		if api.Text(swarm.Path("actingManager"), "id") != "" && !swarm.Path("away").AsBool(true) {
			return engine.Skip("target-localhost declared no target of this installation's, and " +
				api.Text(swarm.Path("actingManager"), "target") + " carries out nodes-control's services already")
		}
	}
	if said != "" {
		said = " (" + said + ")"
	}
	return errors.New("target-localhost declared no target of this installation's, so this host cannot join " +
		"nodes-control, and no other machine carries out its services" + said + ". Nothing can be deployed. The " +
		"line of target-localhost says what is missing")
}

// nodeAgentState reads the agent on this host.
func (p *pipelinePhases) nodeAgentState(ctx context.Context) (nodeAgentState, error) {
	argv, err := nodeAgentStateRead()
	if err != nil {
		return nodeAgentState{}, err
	}
	read := p.boot.Docker.Run(ctx, proc.CmdOf(argv).WithTimeout(time.Minute), nil)
	if err := Must(read, "reading the agent's state on this host failed"); err != nil {
		return nodeAgentState{}, err
	}
	return nodeAgentStateOf(read.Captured), nil
}

// openNodeAgentWay puts the temporary way up, whatever a broken run left of it.
func (p *pipelinePhases) openNodeAgentWay(ctx context.Context, pc engine.PhaseContext, domain string) error {
	b := p.boot
	pc.Status("opening a temporary way from this host to nodes-control")
	b.Docker.RemoveContainer(ctx, NodeAgentForwardContainer, nil)
	forward, err := nodeAgentForwardCreate(b.Config.EnvName)
	if err != nil {
		return err
	}
	if err := Must(b.Docker.Run(ctx, proc.CmdOf(forward), pc.Log),
		"creating the temporary way to nodes-control failed"); err != nil {
		return err
	}
	if err := Must(b.Docker.Start(ctx, NodeAgentForwardContainer, pc.Log),
		"starting the temporary way to nodes-control failed"); err != nil {
		return err
	}
	return p.nodeAgentHostsLine(ctx, pc, domain)
}

func (p *pipelinePhases) nodeAgentHostsLine(ctx context.Context, pc engine.PhaseContext, domain string) error {
	hosts, err := nodeAgentHostsAdd(domain)
	if err != nil {
		return err
	}
	return Must(p.boot.Docker.Run(ctx, proc.CmdOf(hosts).WithTimeout(time.Minute), pc.Log),
		"writing "+nodeAgentHost(domain)+" to this host's /etc/hosts failed")
}

// closeNodeAgentWay takes the temporary way away, and what a broken run left of it.
func (p *pipelinePhases) closeNodeAgentWay(ctx context.Context, pc engine.PhaseContext) error {
	if err := p.removeNodeAgentHostsLine(ctx, pc); err != nil {
		return err
	}
	return p.removeNodeAgentForward(ctx, pc)
}

func (p *pipelinePhases) removeNodeAgentHostsLine(ctx context.Context, pc engine.PhaseContext) error {
	hosts, err := nodeAgentHostsRemove()
	if err != nil {
		return err
	}
	return Must(p.boot.Docker.Run(ctx, proc.CmdOf(hosts).WithTimeout(time.Minute), pc.Log),
		"taking the temporary line out of this host's /etc/hosts failed")
}

func (p *pipelinePhases) removeNodeAgentForward(ctx context.Context, pc engine.PhaseContext) error {
	b := p.boot
	if !slices.Contains(b.Docker.AllNames(ctx), NodeAgentForwardContainer) {
		return nil
	}
	return Must(b.Docker.RemoveContainer(ctx, NodeAgentForwardContainer, pc.Log),
		"removing "+NodeAgentForwardContainer+" failed")
}

// The two answers of the agent's join that say that nodes-control was not there yet. Nothing was changed
// then, and the token was not used (its cmd/nodes-agent/around.go).
var nodeAgentTooEarly = []string{nodeAgentNoAnswer, "the control service is not ready"}

const nodeAgentNoAnswer = "the control service does not answer"

// errNodesNotReady is a nodes-control that did not answer the request for a join token, or with a 5xx. It is
// asked again.
var errNodesNotReady = errors.New("nodes-control gave no join token")

// joinNodeAgent installs the program of this run's build and joins at url with a new token. It answers
// the join's last words when the agent was installed and its own check still found something missing:
// on a platform with other machines that are not there now it says so, and works for this one.
func (p *pipelinePhases) joinNodeAgent(ctx context.Context, pc engine.PhaseContext, url, domain string) (string, error) {
	s := newSeedPhases(p.boot)
	version := s.nodesControlVersion(ctx)
	program := s.agentFile(version, "nodes-agent-linux-"+runtime.GOARCH)
	if !seedRegularFile(program) {
		return "", errors.New("the agent " + version + " is not at " + program + ": the phase seed-image-" +
			model.NodesControl + " makes it. Rerun without QITS_SKIP_BUILD")
	}
	pc.Status("joining this host at " + url)
	var last proc.ProcessResult
	result, err := engine.Await(ctx, pc, "nodes-control to take this host's join at "+url,
		p.nodesWait(PipelineNodesWait), p.boot.Config.PollInterval,
		func(ctx context.Context) (engine.Poll[proc.ProcessResult], error) {
			var err error
			if last, err = p.runNodeAgentJoin(ctx, pc, url, domain, program); api.IllegalState(err) || errors.Is(err, errNodesNotReady) {
				return engine.PollPending[proc.ProcessResult](err.Error()), nil
			} else if err != nil {
				return engine.Poll[proc.ProcessResult]{}, err
			}
			tail := last.TailText(20)
			if !last.OK() && slices.ContainsFunc(nodeAgentTooEarly, func(early string) bool {
				return strings.Contains(tail, early)
			}) {
				return engine.PollPending[proc.ProcessResult](strings.TrimSpace(last.TailText(2))), nil
			}
			return engine.PollDone(last, "exit "+strconv.Itoa(last.ExitCode)), nil
		})
	if err != nil {
		var gaveUp *engine.TimeoutError
		if !errors.As(err, &gaveUp) {
			return "", err
		}
		cause, advice := nodeAgentJoinAdvice(last.TailText(20), url, domain, p.boot.Config.EnvName)
		return "", errors.New(cause + "\n" + gaveUp.Error() + "\nNothing on the host was changed by the join. " + advice)
	}
	if result.OK() {
		return "", nil
	}
	state, err := p.nodeAgentState(ctx)
	if err != nil {
		return "", err
	}
	if state.URL != url || !state.Active {
		return "", Must(result, "this host did not join nodes-control. The lines above are the agent's own, and "+
			"say what it changed. Rerun once that is mended: each run takes a new token")
	}
	return strings.TrimSpace(result.TailText(3)), nil
}

// nodeAgentJoinAdvice is why a join was given up, and what to do, by what the agent said at the last
// attempt: "" when there was no join token. Go names the host in every error of its resolver.
//
// THE CHECK LEAVES /etc/hosts OUT: node-agent-home has put its own line for the host back by the time a
// person reads this, and `getent` as well as resolved's stub would answer from it. A container on Docker's
// default network asks the DNS servers of the host itself, and of a host only docker and git are promised.
func nodeAgentJoinAdvice(said, url, domain, env string) (cause, advice string) {
	const runs = " nodes-control runs: it gave the join token."
	host := nodeAgentHost(domain)
	switch {
	case strings.Contains(said, "lookup "+host):
		return "This host cannot resolve " + host + "." + runs, "`docker run --rm " + HostHelperImage + " nslookup " +
			host + "` on this host has to print the address of " + host + ". It asks DNS and leaves /etc/hosts out. Then rerun"
	case strings.Contains(said, nodeAgentNoAnswer):
		return "This host does not reach nodes-control at " + url + "." + runs,
			"The agent's words above say what the connection met. Rerun once that is mended"
	}
	return "nodes-control is not ready.", "Rerun once `docker service ps " + model.WireAlias(model.NodesControl, env) +
		"` shows it running"
}

// runNodeAgentJoin is one join, with a token of its own. The token is a value that nothing prints.
func (p *pipelinePhases) runNodeAgentJoin(ctx context.Context, pc engine.PhaseContext, url, domain,
	program string) (proc.ProcessResult, error) {
	b := p.boot
	var none proc.ProcessResult
	answer, err := b.Nodes.CreateJoinToken(ctx, b.State.TargetID, nodeAgentTokenMinutes)
	if err != nil {
		return none, err
	}
	if !answer.Reached() || answer.Status >= 500 {
		return none, fmt.Errorf("%w: %s", errNodesNotReady, answer.Describe())
	}
	if !answer.OK() {
		return none, errors.New("nodes-control gave no join token for target " + p.targetLabel(ctx) + ": " +
			answer.Describe())
	}
	token := api.Text(api.Parse(answer.Body), "token")
	if token == "" {
		return none, errors.New("nodes-control answered " + strconv.Itoa(answer.Status) + " and no join token")
	}
	argv, err := nodeAgentJoinCreate(url, domain)
	if err != nil {
		return none, err
	}
	created := b.Docker.Run(ctx, proc.CmdOf(argv).WithEnv(NodeAgentTokenEnv, token).Mask(token), pc.Log)
	if err := Must(created, "creating the container that installs the agent failed"); err != nil {
		return none, err
	}
	if len(created.Captured) == 0 {
		return none, errors.New("creating the container that installs the agent printed no container id")
	}
	cid := strings.TrimSpace(created.Captured[len(created.Captured)-1])
	// It holds the token.
	defer b.Docker.RemoveContainer(context.WithoutCancel(ctx), cid, nil)
	if err := Must(b.Docker.CopyIn(ctx, program, cid, nodeAgentProgram, 5*time.Minute, pc.Log),
		"copying the agent into its container failed"); err != nil {
		return none, err
	}
	return b.Docker.StartAttached(ctx, cid, pc.Log), nil
}

// nodeAgentMissing asks nodes-control once: "" when an agent carries out services in this host's swarm.
func (p *pipelinePhases) nodeAgentMissing(ctx context.Context) (string, error) {
	swarms, said, err := nodesListed(p.boot.Nodes.Swarms(ctx))
	if err != nil || said != "" {
		return said, err
	}
	return nodeAgentWorks(swarms, p.boot.State.TargetID), nil
}

func (p *pipelinePhases) nodeAgentWorksNow(ctx context.Context) bool {
	said, err := p.nodeAgentMissing(ctx)
	return err == nil && said == ""
}

func (p *pipelinePhases) awaitNodeAgent(ctx context.Context, pc engine.PhaseContext, wait time.Duration) error {
	return p.awaitNodes(ctx, pc, "the agent of "+p.targetLabel(ctx)+" to manage this host's swarm for nodes-control",
		wait, p.nodeAgentMissing)
}

// withdrawLostServices is A MACHINE SET UP AGAIN OVER ITS KEPT VOLUMES. nodes-control's database still
// wants every service of before, and the agent would start them the moment it joins, beside the
// seed's and from a registry that is not there. So they are withdrawn before it joins, and the
// deployments of this run make them again. The volumes stay.
//
// WHICH ARE LOST IS ASKED BY ID AND NOT BY NAME: the seed stack brought nodes-control, postgres and the
// deployer back under the names of before, and an old entry of such a name would refuse the takeover of
// the new service. An entry whose id no Docker service has as its label is of before.
func (p *pipelinePhases) withdrawLostServices(ctx context.Context, pc engine.PhaseContext) error {
	b := p.boot
	swarms, said, err := nodesListed(b.Nodes.Swarms(ctx))
	if err != nil {
		return err
	}
	services := []api.Node{}
	if said == "" {
		if services, said, err = nodesListed(b.Nodes.Services(ctx)); err != nil {
			return err
		}
	}
	if said != "" {
		return errors.New("nodes-control did not say which services it wants on this host: " + said + ". The agent " +
			"was not installed, as it would start those of an earlier life of the platform. Rerun")
	}
	for _, service := range nodeAgentEntries(swarms, services, b.State.TargetID) {
		name, id := api.Text(service, "name"), api.Text(service, "id")
		has := b.Docker.Run(ctx, proc.CmdOf(docker.Argv{Binary: platform.DockerBin}.ServiceLs(
			[]string{"label=" + PipelineNodesLabel + "=" + id}, "{{.Name}}")).WithTimeout(time.Minute), nil)
		// A question Docker did not answer is no "it has none".
		if err := Must(has, "asking Docker for the service "+name+" of nodes-control failed"); err != nil {
			return err
		}
		if has.Trimmed() != "" {
			continue
		}
		answer, err := b.Nodes.WithdrawService(ctx, id)
		if err != nil {
			return err
		}
		if !answer.OK() && answer.Status != 404 {
			return errors.New("nodes-control did not withdraw " + name + ", which this host has no more: " +
				answer.Describe() + ". The agent was not installed, as it would start it again. Rerun")
		}
		pc.Log("  " + name + " is of an earlier life of this host — withdrawn, and deployed anew below")
	}
	return nil
}

// awaitNothingEnding waits until nodes-control has let go of every service that is being removed: their
// names are free then.
func (p *pipelinePhases) awaitNothingEnding(ctx context.Context, pc engine.PhaseContext) error {
	err := p.awaitNodes(ctx, pc, "nodes-control to have removed the services that end", p.nodesWait(PipelineNodesWait),
		func(ctx context.Context) (string, error) {
			services, said, err := nodesListed(p.boot.Nodes.Services(ctx))
			if err != nil || said != "" {
				return said, err
			}
			ending := []string{}
			for _, service := range services {
				if api.Text(service, "state") == "ending" {
					ending = append(ending, api.Text(service, "name")+" "+api.Text(service, "problem"))
				}
			}
			return strings.TrimSpace(strings.Join(ending, ", ")), nil
		})
	return pipelineAdvice(err, "The agent removes them: `journalctl -u nodes-agent-docker` on this host says what "+
		"holds it up. Then rerun")
}

// nodeAgentHome is THE TEMPORARY WAY, GONE. This host has its way into qits-private now (network-use), the zone has
// nodes.<domain> since nodes-control's seed deploy, and the agent joins there. The line in /etc/hosts goes first, or the join would not prove
// the real way. When it fails the line comes back, so that the agent goes on as it was.
func (p *pipelinePhases) nodeAgentHome() engine.Phase {
	return engine.Phase{ID: "node-agent-home",
		Title: "join the agent at nodes-control's real address, and remove the temporary way",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			domain, err := p.boot.Config.RequiredDomain()
			if err != nil {
				return err
			}
			if p.boot.State.TargetID == "" {
				return engine.Skip("this host joined nodes-control as no target")
			}
			state, err := p.nodeAgentState(ctx)
			if err != nil {
				return err
			}
			home := nodeAgentURL(domain)
			if state.URL != home || !state.Active {
				if err := p.removeNodeAgentHostsLine(ctx, pc); err != nil {
					return err
				}
				if _, err := p.joinNodeAgent(ctx, pc, home, domain); err != nil {
					if back := p.nodeAgentHostsLine(context.WithoutCancel(ctx), pc, domain); back != nil {
						return errors.Join(err, back)
					}
					return fmt.Errorf("%w\nThe agent goes on through the temporary way until then. The zone names "+
						"%s, and this host reaches it over its way into %s", err, nodeAgentHost(domain), PrivateNetwork)
				}
				if err := p.awaitNodeAgent(ctx, pc, p.nodesWait(PipelineNodesWait)); err != nil {
					return pipelineAdvice(err, "The agent has joined at "+home+". On this host, `sudo nodes-agent "+
						"status` says what it misses. Then rerun")
				}
			}
			if err := p.closeNodeAgentWay(ctx, pc); err != nil {
				return err
			}
			pc.Note(home)
			return nil
		}}
}

// --- the homes, at the deployer ---------------------------------------------------------------

// nodesTakeover has nodes-control take over the three services that every deployment needs, one after the
// other. They keep running: a takeover writes labels.
func (p *pipelinePhases) nodesTakeover() engine.Phase {
	return engine.Phase{ID: "nodes-takeover",
		Title: "have nodes-control take over itself, postgres and the deployer",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			for _, name := range pipelineNodesTakenOver {
				if err := p.takeOver(ctx, pc, model.Application(name)); err != nil {
					return err
				}
			}
			pc.Note(strconv.Itoa(len(pipelineNodesTakenOver)) + " services")
			return nil
		}}
}

// takeOver is one of them. The deployer answers before anything is done, so its list is what says how it
// went: `nodes` is done, and a problem that was not there before is why it did not happen. The list outlives
// the services with the deployer's volume, so `nodes` counts only with nodes-control's label at Docker.
func (p *pipelinePhases) takeOver(ctx context.Context, pc engine.PhaseContext, application string) error {
	b := p.boot
	env := b.Config.EnvName
	asked := time.Time{}
	refused := "" // what the deployer answered to the last request
	before := ""  // the problem of an earlier move
	err := p.awaitNodes(ctx, pc, "nodes-control to take over "+application, p.nodesWait(PipelineNodesWait),
		func(ctx context.Context) (string, error) {
			homes, err := b.Pd.ServiceHomes(ctx)
			if err != nil {
				return "", err
			}
			home, stale := api.Missing, false
			for _, row := range pipelineHomesOf(homes, env, application) {
				if api.Text(row, "home") != api.HomeNodes {
					home = row
					continue
				}
				labelled, err := b.serviceNames(ctx, "label="+PipelineNodesLabel)
				if err != nil {
					return err.Error(), nil // Docker is asked again
				}
				if slices.Contains(labelled, api.Text(row, "service")) {
					return "", nil
				}
				stale = true
			}
			state, problem := api.Text(home, "home"), pipelineHomeProblem(home)
			if state == "docker" && problem != "" && refused == "" && !asked.IsZero() && problem != before {
				return "", errors.New(application + " was not taken over by nodes-control: " + problem +
					". It runs on as it was. Rerun once that is mended")
			}
			if (state == "docker" || state == "") && (asked.IsZero() || refused != "" ||
				time.Since(asked) >= pipelineNodesAskAgain) {
				before = problem
				answer, err := b.Pd.MoveHome(ctx, application, env, api.HomeNodes)
				if err != nil {
					return "", err
				}
				asked, refused = time.Now(), ""
				switch {
				case answer.OK():
				case answer.Status == 409 || answer.Status == 0 || answer.Status >= 500:
					// Something else is going on with it, or nodes-control or Docker did not answer.
					refused = "the deployer answered " + answer.Describe()
				default:
					return "", errors.New("the deployer does not have " + application + " taken over: " + answer.Describe())
				}
			}
			if refused != "" {
				return refused, nil
			}
			if state == "" && stale {
				return "at home in nodes by the deployer's list, but Docker's service has no label " + PipelineNodesLabel, nil
			}
			if state == "" {
				return "the deployer does not list it yet", nil
			}
			return "at home in " + state, nil
		})
	if err != nil {
		return pipelineAdvice(err, "`docker service logs "+platform.DockerStackService(platform.DockerStack,
			model.WireAlias(model.Deployments, env))+"` says what the deployer does. Then rerun")
	}
	pc.Log("  " + application + " is nodes-control's")
	return nil
}

// pipelineHomesOf is the rows of an application. After a recovery it has two: the service of before, and
// the hand-started one.
func pipelineHomesOf(homes []api.Node, env, application string) []api.Node {
	var rows []api.Node
	for _, home := range homes {
		if api.Text(home, "applicationName") == application && api.Text(home, "environmentName") == env {
			rows = append(rows, home)
		}
	}
	return rows
}

// pipelineHomeProblem is why the last move of a service did not happen, with when: the same reason a
// second time is news.
func pipelineHomeProblem(home api.Node) string {
	problem := api.Text(home, "problem")
	if at := api.Text(home, "changedAt"); problem != "" && at != "" {
		return problem + " (" + at + ")"
	}
	return problem
}

// nodesHomes is THE LAST CHECK: every service of the platform is nodes-control's, and none has a second
// copy.
func (p *pipelinePhases) nodesHomes() engine.Phase {
	return engine.Phase{ID: "nodes-homes", Title: "check that nodes-control has every service",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			count := 0
			var gone []string
			err := p.awaitNodes(ctx, pc, "every service to be nodes-control's", p.nodesWait(PipelineNodesWait),
				func(ctx context.Context) (string, error) {
					homes, err := p.boot.Pd.ServiceHomes(ctx)
					if err != nil {
						return "", err
					}
					services, err := p.boot.serviceNames(ctx, "")
					if err != nil {
						return err.Error(), nil
					}
					labelled, err := p.boot.serviceNames(ctx, "label="+PipelineNodesLabel)
					if err != nil {
						return err.Error(), nil
					}
					var left string
					left, gone = pipelineHomesLeft(homes, services, labelled)
					count = len(homes) - len(gone)
					return left, nil
				})
			if err != nil {
				return pipelineAdvice(err, "`qits deployments homes compare` says what stands against a move, and "+
					"`qits deployments homes move` makes it. The platform runs")
			}
			if len(gone) > 0 {
				pc.Warn("the deployer lists services that Docker does not have, of an earlier life of the platform: " +
					strings.Join(gone, ", ") + ". Deploy them again or retire them")
			}
			pc.Note(strconv.Itoa(count) + " services")
			return nil
		}}
}

// pipelineHomesLeft is what is not as it is to be at the end, "" when everything is, by the names of
// Docker's services and of those with nodes-control's label. Beside it, what the deployer still lists at
// nodes-control and Docker has no more: this run deployed none of these, and it cannot mend them.
func pipelineHomesLeft(homes []api.Node, services, labelled []string) (string, []string) {
	var gone []string
	homes = slices.DeleteFunc(slices.Clone(homes), func(home api.Node) bool {
		service := api.Text(home, "service")
		lost := api.Text(home, "home") == api.HomeNodes && !slices.Contains(services, service)
		if lost {
			gone = append(gone, service)
		}
		return lost
	})
	if len(homes) == 0 {
		return "the deployer lists no service that Docker has", gone
	}
	left := []string{}
	copies := map[string]int{}
	for _, home := range homes {
		application := api.Text(home, "applicationName")
		copies[api.Text(home, "environmentName")+":"+application]++
		if state := api.Text(home, "home"); state != api.HomeNodes {
			left = append(left, strings.TrimSpace(api.Text(home, "service")+" is "+state+" "+api.Text(home, "problem")))
		} else if service := api.Text(home, "service"); !slices.Contains(labelled, service) {
			left = append(left, service+" has no label "+PipelineNodesLabel)
		}
	}
	for application, n := range copies {
		if n > 1 {
			left = append(left, application+" has "+strconv.Itoa(n)+" services")
		}
	}
	slices.Sort(left)
	return strings.Join(left, "; "), gone
}

// --- shared -----------------------------------------------------------------------------------

// serviceNames is the names of Docker's services that a filter picks, all of them without one. An answer
// that did not come is an error, and no "there is none".
func (b *Boot) serviceNames(ctx context.Context, filter string) ([]string, error) {
	var filters []string
	if filter != "" {
		filters = []string{filter}
	}
	has := b.Docker.Run(ctx, proc.CmdOf(docker.Argv{Binary: platform.DockerBin}.ServiceLs(filters, "{{.Name}}")).
		WithTimeout(time.Minute), nil)
	if err := Must(has, "asking Docker for its services failed"); err != nil {
		return nil, err
	}
	return strings.Fields(has.Trimmed()), nil
}

// awaitNodes is a wait for a state: missing answers what is still missing, "" when nothing is. A listing
// that was not answered, or an idp that gave no bearer while it was replaced, is asked again.
func (p *pipelinePhases) awaitNodes(ctx context.Context, pc engine.PhaseContext, what string, wait time.Duration,
	missing func(ctx context.Context) (string, error)) error {
	_, err := engine.Await(ctx, pc, what, wait, p.boot.Config.PollInterval,
		func(ctx context.Context) (engine.Poll[string], error) {
			said, err := missing(ctx)
			if api.IllegalState(err) {
				return engine.PollPending[string](err.Error()), nil
			}
			if err != nil {
				return engine.Poll[string]{}, err
			}
			if said == "" {
				return engine.PollDone("done", "done"), nil
			}
			return engine.PollPending[string](said), nil
		})
	return err
}

// pipelineAdvice adds what to do to a wait that ran out. Every other error says it itself.
func pipelineAdvice(err error, advice string) error {
	var gaveUp *engine.TimeoutError
	if errors.As(err, &gaveUp) {
		return errors.New(gaveUp.Error() + "\n" + advice)
	}
	return err
}

// nodesListed is an array that nodes-control answered, or why there is none yet.
func nodesListed(answer api.Response, err error) ([]api.Node, string, error) {
	if err != nil {
		return nil, "", err
	}
	rows := api.Parse(answer.Body)
	if !answer.OK() || !rows.IsArray() {
		return nil, "nodes-control: " + answer.Describe(), nil
	}
	return rows.Elements(), "", nil
}
