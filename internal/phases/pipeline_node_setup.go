package phases

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// --- this host's node in nodes-control (qits-5922) --------------------------------------------

// PipelineFormerTargetName is what every bootstrap called this host's target until qits-4999.
// Nothing is declared under it any more; it is read only to recognise a node an older run
// declared and did not record.
const PipelineFormerTargetName = "localhost"

// PipelineTargetNameSetting is the setting that names this host's node in the place of its
// hostname.
const PipelineTargetNameSetting = "QITS_TARGET_NAME"

// pipelineNewTargetName is the rule for a new node name: a DNS label that begins with a letter.
var pipelineNewTargetName = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

// pipelineReadsAsID is what the API reads as an id, with its hyphens or without.
var pipelineReadsAsID = regexp.MustCompile(
	`^(?:[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}|[0-9a-f]{32})$`)

// pipelineNoTargetNames is the reserved names that cannot be a node name.
var pipelineNoTargetNames = map[string]bool{"capacity": true, "usage": true, "warm-images": true,
	PipelineFormerTargetName: true}

// pipelineWantedTargetName is the name this host's node is to have (qits-4999):
// QITS_TARGET_NAME, or the host's short name as the docker daemon reports it — up to the first
// dot, in lower case.
func pipelineWantedTargetName(ctx context.Context, b *Boot) string {
	if b.Config.TargetName != "" {
		return strings.TrimSpace(b.Config.TargetName)
	}
	return hostShortName(b.Docker.HostName(ctx))
}

// pipelineRequireNewTargetName refuses a name that is no DNS label, never repairing it.
func pipelineRequireNewTargetName(name string) (string, error) {
	if pipelineNewTargetName.MatchString(name) && !pipelineReadsAsID.MatchString(name) &&
		!pipelineNoTargetNames[name] {
		return name, nil
	}
	var said string
	if strings.TrimSpace(name) == "" {
		said = "the docker daemon named no host, so this host's node has no name"
	} else {
		said = "'" + name + "' cannot be the name of this host's node"
	}
	names := make([]string, 0, len(pipelineNoTargetNames))
	for n := range pipelineNoTargetNames {
		names = append(names, n)
	}
	sort.Strings(names)
	return "", errors.New(said + ". The name is " + PipelineTargetNameSetting + ", or else the " +
		"hostname up to its first dot in lower case. It is a lower-case letter, then lower-case " +
		"letters, digits and hyphens, at most 63 in all, with no hyphen at the end; not in the " +
		"form of an id, and not one of " + strings.Join(names, ", ") + ". Set " +
		PipelineTargetNameSetting + " in .env and rerun. Nothing was declared")
}

// targetLabel is this host's node as a message names it.
func (p *pipelinePhases) targetLabel(_ context.Context) string {
	if p.boot.State.TargetName == "" {
		return p.boot.State.TargetID
	}
	return p.boot.State.TargetName
}

// pipelinePublicRegistryHost is registry.qits.<domain>.
func pipelinePublicRegistryHost(domain string) string {
	return api.EdgeHost(RegistryLabel, domain)
}

// pipelineNodeClaim is what the guard decided about the nodes nodes-control lists.
type pipelineNodeClaim string

const (
	pipelineNodeClaimDeclare pipelineNodeClaim = "DECLARE"
	pipelineNodeClaimOurs    pipelineNodeClaim = "OURS"
	pipelineNodeClaimNotOurs pipelineNodeClaim = "NOT_OURS"
)

type pipelineNodeDecisionResult struct {
	Claim  pipelineNodeClaim
	Row    api.Node
	Reason string
}

// nodeNeverUsed is a node row nothing has ever joined as: no joinedAt and no lastContactAt.
func nodeNeverUsed(node api.Node) bool {
	joined := node.Path("joinedAt")
	contact := node.Path("lastContactAt")
	return (joined.IsMissing() || joined.IsNull()) &&
		(contact.IsMissing() || contact.IsNull())
}

// nodeDisplayName is the node's name from a nodes-control node object.
func nodeDisplayName(node api.Node) string {
	if t := api.Text(node, "target"); t != "" {
		return t
	}
	return api.Text(node, "name")
}

// pipelineNodeDecision decides whether this bootstrap creates, adopts, or stands aside from the
// nodes nodes-control lists (same ownership guard as the former target-localhost phase):
//   - No nodes listed: DECLARE this host.
//   - A node matches recordedID (LOCALHOST_TARGET_ID in .qits-bootstrap.env): OURS.
//   - Exactly one node, never joined and never contacted, whose name is wantedName() or
//     "localhost" (crash window between CreateNode and recording LOCALHOST_TARGET_ID): OURS.
//   - Anything else: NOT_OURS (stand aside so reruns over foreign nodes never touch them).
func pipelineNodeDecision(nodes []api.Node, recordedID string,
	wantedName func() string) pipelineNodeDecisionResult {
	if len(nodes) == 0 {
		return pipelineNodeDecisionResult{Claim: pipelineNodeClaimDeclare, Row: api.Missing}
	}
	for _, node := range nodes {
		if recordedID != "" && recordedID == api.Text(node, "id") {
			return pipelineNodeDecisionResult{Claim: pipelineNodeClaimOurs, Row: node}
		}
	}
	if len(nodes) == 1 && nodeNeverUsed(nodes[0]) {
		name := nodeDisplayName(nodes[0])
		if name == PipelineFormerTargetName || name == wantedName() {
			return pipelineNodeDecisionResult{Claim: pipelineNodeClaimOurs, Row: nodes[0]}
		}
	}
	recorded := "recorded no node of its own"
	if recordedID != "" {
		recorded = "recorded " + recordedID
	}
	listed := make([]string, 0, len(nodes))
	for _, node := range nodes {
		listed = append(listed, nodeDisplayName(node)+" "+api.Text(node, "id"))
	}
	noun := " nodes"
	if len(nodes) == 1 {
		noun = " node"
	}
	return pipelineNodeDecisionResult{Claim: pipelineNodeClaimNotOurs, Row: api.Missing,
		Reason: "nodes-control lists " + strconv.Itoa(len(nodes)) + noun + " (" +
			strings.Join(listed, ", ") + "), and this installation " + recorded +
			" — they are somebody's, so none is created here"}
}

func pipelineRequireNodeID(id string) (string, error) {
	if strings.TrimSpace(id) == "" {
		return "", errors.New("nodes-control answered no id for this host's node")
	}
	return id, nil
}

func pipelineRecordNode(recorded *platform.BootstrapState, id string) error {
	recorded.Put(platform.BootstrapLocalhostTargetIDKey, id)
	return recorded.Write()
}

// localhostNode creates or adopts this host's node directly in nodes-control (nodes-143,
// qits-5922), replacing target-localhost. Keeps LOCALHOST_TARGET_ID in .qits-bootstrap.env for
// warm-rerun compatibility.
func (p *pipelinePhases) localhostNode() engine.Phase {
	return engine.Phase{ID: "node-localhost", Title: "create or adopt this host's node in nodes-control",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			b.State.TargetID = ""
			b.State.TargetName = ""
			recorded := platform.NewBootstrapState(
				filepath.Join(b.State.WrapperDir, platform.BootstrapStateFileName))
			if err := recorded.Read(); err != nil {
				return err
			}
			listing, err := b.Nodes.Nodes(ctx)
			if err != nil {
				return err
			}
			nodes, said, err := nodesListed(listing, nil)
			if err != nil {
				return err
			}
			if said != "" {
				return errors.New("nodes-control did not list its nodes: " + said +
					" — no node is created without knowing whose are already there")
			}
			recordedID, _ := recorded.LocalhostTargetID()
			decision := pipelineNodeDecision(nodes, recordedID,
				func() string { return pipelineWantedTargetName(ctx, b) })
			if decision.Claim == pipelineNodeClaimNotOurs {
				if recordedID == "" {
					decision.Reason += ". If one of them is this host's, add the line " +
						platform.BootstrapLocalhostTargetIDKey + "=<its id> to " + recorded.File() +
						" and rerun"
				}
				return engine.Skip(decision.Reason)
			}
			var id, name string
			if decision.Claim == pipelineNodeClaimDeclare {
				if tooSmall := platform.ReleaseRefusal(b.hostMemory()); tooSmall != "" {
					return errors.New(tooSmall)
				}
				if name, err = pipelineRequireNewTargetName(pipelineWantedTargetName(ctx, b)); err != nil {
					return err
				}
				created, err := b.Nodes.CreateNode(ctx, name)
				if err != nil {
					return err
				}
				if created.Status != 201 {
					return errors.New("creating node " + name + " in nodes-control answered " +
						created.Describe())
				}
				answer := api.Parse(created.Body)
				if id, err = pipelineRequireNodeID(api.Text(answer, "id")); err != nil {
					return err
				}
				if err := pipelineRecordNode(recorded, id); err != nil {
					return err
				}
				pc.Log("  created node " + name + " (" + id + ") — recorded in " + recorded.File())
			} else {
				if id, err = pipelineRequireNodeID(api.Text(decision.Row, "id")); err != nil {
					return err
				}
				name = nodeDisplayName(decision.Row)
				if recordedID != id {
					if err := pipelineRecordNode(recorded, id); err != nil {
						return err
					}
					pc.Log("  node " + name + " (" + id + ") is the only node, never joined — " +
						"recorded now in " + recorded.File())
				} else {
					pc.Log("  node " + name + " (" + id + ") is this installation's")
				}
			}
			b.State.TargetID = id
			b.State.TargetName = name
			pc.Note(name)
			return nil
		}}
}

// --- node mirror via nodes-control (nodes-18, qits-5922) --------------------------------------

// nodeMirror switches this host's node mirror to nodes-control's agent and waits until the agent
// reports that it serves git, packages and images.
func (p *pipelinePhases) nodeMirror() engine.Phase {
	return engine.Phase{ID: "node-mirror",
		Title: "switch this host's node mirror to nodes-control's agent and wait for it",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			id := b.State.TargetID
			if id == "" {
				return engine.Skip("node-localhost created no node of this installation's, so there is " +
					"no node mirror to wait for")
			}
			current, err := b.Nodes.NodeMirror(ctx, id)
			if err != nil {
				return err
			}
			if !current.OK() {
				return errors.New("reading node mirror of " + p.targetLabel(ctx) + " answered " +
					current.Describe())
			}
			if api.Text(api.Parse(current.Body), "manager") != "agent" {
				pc.Log("  switching node mirror of " + p.targetLabel(ctx) + " to agent")
				switched, err := b.Nodes.SwitchMirror(ctx, id, "agent")
				if err != nil {
					return err
				}
				if !switched.OK() {
					return errors.New("switching node mirror of " + p.targetLabel(ctx) +
						" to agent answered " + switched.Describe())
				}
			}
			served, err := engine.Await(ctx, pc, "the agent node mirror of "+p.targetLabel(ctx),
				b.Config.EdgeReadyTimeout, b.Config.PollInterval,
				func(ctx context.Context) (engine.Poll[string], error) {
					answer, err := b.Nodes.NodeMirror(ctx, id)
					if api.IllegalState(err) {
						return engine.PollPending[string](err.Error()), nil
					}
					if err != nil {
						return engine.Poll[string]{}, err
					}
					return pipelineNodeMirrorReady(answer), nil
				})
			if err != nil {
				return pipelineAdvice(err, "No release step starts on this host before its node mirror "+
					"serves git, packages and images. `qits nodes mirrors show --node "+p.targetLabel(ctx)+
					"` and `journalctl -u nodes-agent-docker` say why it is not ready. Then rerun")
			}
			pc.Note(served)
			return nil
		}}
}

// pipelineNodeMirrorReady is one poll of GET /nodes/api/nodes/{node}/mirror: ready once
// reported.manager == "agent", reported.state == "serves", and reported.serves.{git,packages,images}
// are all true.
func pipelineNodeMirrorReady(answer api.Response) engine.Poll[string] {
	if !answer.OK() {
		return engine.PollPending[string]("mirror: " + answer.Describe())
	}
	reported := api.Parse(answer.Body).Path("reported")
	if reported.IsMissing() || reported.IsNull() {
		return engine.PollPending[string]("the agent has not reported its mirror yet")
	}
	manager := api.Text(reported, "manager")
	state := api.Text(reported, "state")
	serves := reported.Path("serves")
	git := serves.Path("git").AsBool(false)
	packages := serves.Path("packages").AsBool(false)
	images := serves.Path("images").AsBool(false)
	if manager == "agent" && state == "serves" && git && packages && images {
		return engine.PollDone("agent serves git, packages, images", "agent serves git, packages, images")
	}
	parts := []string{}
	if manager != "agent" {
		parts = append(parts, "manager="+manager)
	}
	if state != "serves" {
		parts = append(parts, "state="+state)
	}
	if !git {
		parts = append(parts, "git=false")
	}
	if !packages {
		parts = append(parts, "packages=false")
	}
	if !images {
		parts = append(parts, "images=false")
	}
	if problem := api.Text(reported, "problem"); problem != "" {
		parts = append(parts, problem)
	}
	return engine.PollPending[string](strings.Join(parts, ", "))
}

// --- memory allotments in nodes-control (nodes-65, qits-5922) ---------------------------------

// pipelineDefaultAllotment is one service's default memory allotment percentage on a bootstrapped
// host. Percentages on a node may sum to more than 100 in nodes-control; permanent containers
// (workspaces) stay within theirs while jobs (release) may burst into free memory.
type pipelineDefaultAllotment struct {
	modelName string
	percent   int
}

var pipelineDefaultAllotments = []pipelineDefaultAllotment{
	{model.Release, 50},
	{model.Deployments, 50},
	{model.Workspaces, 40},
}

// nodeAllotments ensures this host has memory allotment rows in nodes-control for release,
// deployments and workspaces when missing, leaving any existing user-configured allotments
// untouched on warm reruns.
func (p *pipelinePhases) nodeAllotments() engine.Phase {
	return engine.Phase{ID: "node-allotments",
		Title: "configure default memory allotments for this host in nodes-control",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			id := b.State.TargetID
			if id == "" {
				return engine.Skip("node-localhost created no node of this installation's")
			}
			listing, err := b.Nodes.Allotments(ctx, id)
			if err != nil {
				return err
			}
			rows, said, err := nodesListed(listing, nil)
			if err != nil {
				return err
			}
			if said != "" {
				return errors.New("reading allotments of " + p.targetLabel(ctx) + " failed: " + said)
			}
			existing := map[string]bool{}
			for _, row := range rows {
				if svc := api.Text(row, "service"); svc != "" {
					existing[svc] = true
				}
			}
			env := b.Config.EnvName
			set := []string{}
			for _, want := range pipelineDefaultAllotments {
				service := model.WireAlias(want.modelName, env)
				if existing[service] {
					pc.Log("  " + service + ": kept existing allotment")
					continue
				}
				answer, err := b.Nodes.PutAllotment(ctx, id, service, want.percent)
				if err != nil {
					return err
				}
				if !answer.OK() {
					return errors.New("setting allotment " + service + "=" + strconv.Itoa(want.percent) +
						"% on " + p.targetLabel(ctx) + " answered " + answer.Describe())
				}
				pc.Log("  " + service + ": " + strconv.Itoa(want.percent) + "%")
				set = append(set, service)
			}
			if len(set) == 0 {
				return engine.Skip("allotments already configured")
			}
			pc.Note(strconv.Itoa(len(set)) + " configured")
			return nil
		}}
}

// --- placement nodes in qits-release and qits-workspaces (qits-6002, qits-5922) ---------------

// placementNodes ensures qits-release lists this host in its placement nodes when empty, leaving
// any non-empty user-configured list untouched on warm reruns. Without this, post-qits-6002
// qits-release waits until at least one node is listed.
func (p *pipelinePhases) placementNodes() engine.Phase {
	return engine.Phase{ID: "placement-nodes",
		Title: "ensure this host is listed in qits-release placement nodes",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			if b.State.TargetID == "" {
				return engine.Skip("node-localhost created no node of this installation's")
			}
			nodeName := p.targetLabel(ctx)
			changed, err := p.ensurePlacementNode(ctx, pc, "qits-release", nodeName,
				b.Release.PlacementNodes, b.Release.PutPlacementNodes)
			if err != nil {
				return err
			}
			if !changed {
				return engine.Skip("placement nodes already configured")
			}
			pc.Note("qits-release: " + nodeName)
			return nil
		}}
}

func (p *pipelinePhases) ensurePlacementNode(ctx context.Context, pc engine.PhaseContext,
	service, nodeName string,
	list func(context.Context) (api.Response, error),
	put func(context.Context, []string) (api.Response, error)) (bool, error) {
	changed := false
	err := p.awaitNodes(ctx, pc, service+" placement nodes", p.nodesWait(PipelineNodesWait),
		func(ctx context.Context) (string, error) {
			current, err := list(ctx)
			if err != nil {
				return "", err
			}
			if !current.Reached() || current.Status >= 500 {
				return service + " placement-nodes: " + current.Describe(), nil
			}
			if !current.OK() {
				return "", errors.New("reading " + service + " placement nodes answered " + current.Describe())
			}
			listed := api.Parse(current.Body).Path("nodes").Elements()
			if len(listed) > 0 {
				names := make([]string, 0, len(listed))
				for _, entry := range listed {
					names = append(names, api.Text(entry, "name"))
				}
				pc.Log("  " + service + ": kept existing placement nodes (" + strings.Join(names, ", ") + ")")
				return "", nil
			}
			answer, err := put(ctx, []string{nodeName})
			if err != nil {
				return "", err
			}
			if !answer.Reached() || answer.Status >= 500 {
				return "setting " + service + " placement nodes: " + answer.Describe(), nil
			}
			if !answer.OK() {
				return "", errors.New("setting " + service + " placement nodes to [" + nodeName +
					"] answered " + answer.Describe())
			}
			pc.Log("  " + service + ": set placement nodes to [" + nodeName + "]")
			changed = true
			return "", nil
		})
	return changed, err
}
