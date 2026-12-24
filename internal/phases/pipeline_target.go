//go:build port_pipeline || pipeline_s5

package phases

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-integrations-golib/docker"
)

// --- the platform host's target: the decision and the rerun arms ------------------------------

// PipelineFormerTargetName is what every bootstrap called this host's target until qits-4999.
// Nothing is declared under it any more; it is read only to recognise a target an older run
// declared and did not record.
const PipelineFormerTargetName = "localhost"

// PipelineTargetNameSetting is the setting that names this host's target in the place of its
// hostname.
const PipelineTargetNameSetting = "QITS_TARGET_NAME"

// pipelineNewTargetName is qits-system's rule for a new name: a DNS label that begins with a
// letter.
var pipelineNewTargetName = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

// pipelineReadsAsID is what qits-system reads as an id, with its hyphens or without.
var pipelineReadsAsID = regexp.MustCompile(
	`^(?:[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}|[0-9a-f]{32})$`)

// pipelineNoTargetNames is the names qits-system's API has paths of, and the one that names no
// host in the network.
var pipelineNoTargetNames = map[string]bool{"capacity": true, "usage": true, "warm-images": true,
	PipelineFormerTargetName: true}

// pipelineWantedTargetName is the name this host's target is to have (qits-4999):
// QITS_TARGET_NAME, or the host's short name as the docker daemon reports it — up to the first
// dot, in lower case. It may be no valid name: pipelineRequireNewTargetName says so when one is
// declared.
func pipelineWantedTargetName(ctx context.Context, b *Boot) string {
	if b.Config.TargetName != "" {
		return strings.TrimSpace(b.Config.TargetName)
	}
	return hostJoinShortName(b.Docker.HostName(ctx))
}

// pipelineRequireNewTargetName is A NAME THAT IS NO DNS LABEL IS REFUSED, NEVER REPAIRED: the node
// carries the name in the private network, and a name this program made up is one nobody looks
// for. Capitals and the domain are gone already (hostJoinShortName); an underscore or a leading
// digit is a person's to decide about.
func pipelineRequireNewTargetName(name string) (string, error) {
	if pipelineNewTargetName.MatchString(name) && !pipelineReadsAsID.MatchString(name) &&
		!pipelineNoTargetNames[name] {
		return name, nil
	}
	var said string
	if strings.TrimSpace(name) == "" {
		said = "the docker daemon named no host, so this host's target has no name"
	} else {
		said = "'" + name + "' cannot be the name of this host's target"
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

// targetLabel is this host's target as a message names it.
func (p *pipelinePhases) targetLabel(_ context.Context) string {
	if p.boot.State.TargetName == "" {
		return p.boot.State.TargetID
	}
	return p.boot.State.TargetName
}

// pipelineRunnerClaim is what the guard decided about the targets qits-system lists.
type pipelineRunnerClaim string

const (
	// pipelineRunnerClaimDeclare is qits-system listing no target at all: this installation
	// declares its own.
	pipelineRunnerClaimDeclare pipelineRunnerClaim = "DECLARE"
	// pipelineRunnerClaimOurs is one of the targets being this installation's.
	pipelineRunnerClaimOurs pipelineRunnerClaim = "OURS"
	// pipelineRunnerClaimNotOurs is anything else. Nothing is started.
	pipelineRunnerClaimNotOurs pipelineRunnerClaim = "NOT_OURS"
)

// pipelineRunnerDecision is the decision, the row it is about, and the sentence a skip is made of.
type pipelineRunnerDecision struct {
	Claim pipelineRunnerClaim
	// Row is this installation's row when there is one, api.Missing otherwise.
	Row api.Node
	// Reason is why nothing is started, when nothing is.
	Reason string
}

// pipelineNeverUsed is a row nothing has ever run as: not registered, not connected, never seen.
func pipelineNeverUsed(runner api.Node) bool {
	lastSeen := runner.Path("lastSeenAt")
	return !runner.Path("registered").AsBool(false) &&
		!runner.Path("connected").AsBool(false) &&
		(lastSeen.IsMissing() || lastSeen.IsNull())
}

// pipelineId8 is the first eight characters of a runner id, as the install line cuts them.
func pipelineId8(runnerID string) string {
	if len(runnerID) > 8 {
		return runnerID[:8]
	}
	return runnerID
}

// pipelineName is `<name> <state>` as docker ps printed it: the name.
func pipelineName(line string) string {
	if space := strings.IndexByte(line, ' '); space >= 0 {
		return line[:space]
	}
	return line
}

// --- the arms both runners share --------------------------------------------------------------

// pipelineIssued is what a create or a rotation handed over: the registration token, or "" for a
// runner that needs none, and the address the answer named, or "" to compose it. The token is a
// value this record carries and nothing prints: never log it, never put it in an error.
type pipelineIssued struct {
	Token string
	URL   string
}

// String names the address alone: the token never reaches a format verb.
func (i pipelineIssued) String() string { return "Issued[url=" + i.URL + "]" }

// GoString is String, so %#v does not print the token either.
func (i pipelineIssued) GoString() string { return i.String() }

// pipelineRotateDoor is a rotation of one runner's registration token, at its own service's door.
type pipelineRotateDoor func(ctx context.Context, runnerID string) (api.Response, error)

// pipelineIssuedReader is what a rotation's 2xx answer hands over, read the way that service
// writes it.
type pipelineIssuedReader func(answer api.Node, what string) (pipelineIssued, error)

// pipelineRunCommand is the container's whole docker create, as that runner's install line starts
// it plus one --dns per entry of dns — qits-dns first (qits-2811).
type pipelineRunCommand func(runnerID, version, image string, slots int, token, url string,
	dns []string) (*proc.Cmd, error)

// pipelineRunnerKind is WHAT A RUNNER IS MADE OF, as the arms below need it. Every runner of this
// platform is one shape — qits-system-runner-godaemon's lifecycle, a <prefix>-<id8>-<version>
// container on a <prefix>-state-<id8> volume, found by its process label, registering with a token
// and rolling itself over afterwards — so the arms that start, restart and re-key one are written
// once, in startOrResume. The CI and workspaces runners were the other two kinds; the target is the
// one left (qits-1547).
type pipelineRunnerKind struct {
	// Noun is what a line calls it: target.
	Noun string
	// ProcessLabel is the label a rollover finds its predecessor by.
	ProcessLabel string
	// StateDir is where its state volume is mounted, and its client.json lives.
	StateDir string
	// StateVolume is the state volume, by runner id.
	StateVolume func(runnerID string) string
	// ContainerName is the container, by runner id and version.
	ContainerName func(runnerID, version string) string
	// DefaultURL is where it dials, by domain, when no answer has just said so.
	DefaultURL func(domain string) string
	// Rotate is a fresh registration token.
	Rotate pipelineRotateDoor
	// Issued is what a rotation's answer hands over.
	Issued pipelineIssuedReader
	// DeleteAdvice is how a person deletes a row whose credential is gone for good.
	DeleteAdvice func(runnerID string) string
	// Run is its docker create.
	Run pipelineRunCommand
}

// startOrResume is THE RERUN ARMS, for a runner this installation owns — every state a real boot
// can be resumed in, once the row is known to be ours:
//   - A container labelled with the runner's id exists — this run's, or a successor the runner
//     started itself: it is started if it is stopped and otherwise left alone. One that was
//     CREATED and never started is removed first and counts as none: a run that died between the
//     create and the start may have left it unjoined to qits-private, and starting it would be the
//     bridge-only runner this phase never starts (qits-2811).
//   - No container, and the row never registered: a fresh token unless this run was just handed
//     one (the first one's value was answered once, to whichever run asked), the volume's stale
//     client removed, and the container started with it.
//   - No container, and the row registered: started WITHOUT a token, on the client its state
//     volume still holds. A registered row with no volume is a runner whose credential is gone for
//     good, which no rerun can mend; it stops the boot and names the row.
//
// Every container this starts is started the way qits-2775 starts the runner's own successor
// (createJoinStart): created with qits-dns's --dns list, joined to qits-private, then started.
//
// name is the runner's name, for messages only; issued is what the create answered, or nothing
// when the row was found rather than made; resolvers are qits-dns's, from target-localhost's own
// lookup. It answers the container the runner runs as.
func (p *pipelinePhases) startOrResume(ctx context.Context, pc engine.PhaseContext,
	kind pipelineRunnerKind, id, name string, registered bool, issued pipelineIssued,
	version, image string, slots int, resolvers platform.PrivateEdgeResolverSet) (string, error) {
	b := p.boot
	token := issued.Token
	url := issued.URL
	found := b.Docker.PsAll(ctx, []string{"label=" + kind.ProcessLabel + "=" + id},
		"{{.Names}} {{.State}}")
	if err := Must(found, "listing the "+kind.Noun+"'s containers failed"); err != nil {
		return "", err
	}
	var containers []string
	for _, raw := range found.Captured {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasSuffix(line, " created") {
			leftover := pipelineName(line)
			pc.Log("  " + leftover + " was created and never started — removed, so the " +
				kind.Noun + " is created again on " + resolvers.Network)
			if err := Must(b.Docker.RemoveContainer(ctx, leftover, pc.Log),
				"removing the never-started "+leftover+" failed"); err != nil {
				return "", err
			}
		} else {
			containers = append(containers, line)
		}
	}
	if len(containers) > 0 {
		// The newest is first. One that runs is the runner; otherwise the newest is
		// what a reboot or a stop left behind.
		running := ""
		for _, line := range containers {
			if strings.HasSuffix(line, " running") || strings.HasSuffix(line, " restarting") {
				running = line
				break
			}
		}
		pick := containers[0]
		if running != "" {
			pick = running
		}
		container := pipelineName(pick)
		if running != "" {
			pc.Log("  " + container + " is already up")
		} else if err := Must(b.Docker.Start(ctx, container, pc.Log),
			"starting "+container+" failed"); err != nil {
			return "", err
		}
		return container, nil
	}
	if !registered && token == "" {
		rotated, err := kind.Rotate(ctx, id)
		if err != nil {
			return "", err
		}
		switch {
		case rotated.Status == 409:
			// Registered between the listing and the rotation: the arm below.
			registered = true
		case !rotated.OK():
			return "", errors.New("a fresh registration token for " + kind.Noun + " " + name +
				" answered " + rotated.Describe())
		default:
			fresh, err := kind.Issued(api.Parse(rotated.Body), "the rotation")
			if err != nil {
				return "", err
			}
			token = fresh.Token
			url = fresh.URL
			pc.Log("  " + kind.Noun + " " + name + " (" + id + ") never " +
				"registered — a fresh registration token was minted")
		}
	}
	volume := kind.StateVolume(id)
	if registered {
		token = ""
		if !b.Docker.VolumeExists(ctx, volume) {
			return "", errors.New(kind.Noun + " " + name + " (" + id +
				") is registered, and neither a container nor the volume " +
				volume + " that held its client is on this host. Its " +
				"credential is gone and a registered runner is given no new " +
				"token — " + kind.DeleteAdvice(id) + " and rerun")
		}
		pc.Log("  no container, and the " + kind.Noun + " is registered — starting it on " +
			"the client " + volume + " holds")
	} else {
		// The volume is KEPT — it is the runner's state — but its client goes: the
		// runner registers with the token on this line, which is a new one.
		clear, err := platform.DockerHostRunArgv(docker.HostRunRemovedSpec(image).
			Entrypoint("rm").
			Volume(volume+":"+kind.StateDir).
			Args("-f", kind.StateDir+"/client.json").
			Build())
		if err != nil {
			return "", err
		}
		if err := Must(b.Docker.Run(ctx, proc.CmdOf(clear), pc.Log),
			"clearing the "+kind.Noun+"'s stale client failed"); err != nil {
			return "", err
		}
	}
	container := kind.ContainerName(id, version)
	if url == "" {
		domain, err := b.Config.RequiredDomain()
		if err != nil {
			return "", err
		}
		url = kind.DefaultURL(domain)
	}
	pc.Log("  " + container + ": dialling " + url + ", resolving through " +
		strings.Join(resolvers.DNS(), ", "))
	create, err := kind.Run(id, version, image, slots, token, url, resolvers.DNS())
	if err != nil {
		return "", err
	}
	if err := p.createJoinStart(ctx, pc, kind, create, resolvers.Network); err != nil {
		return "", err
	}
	return container, nil
}

// pipelineContainerID is a container id as docker create prints one.
var pipelineContainerID = regexp.MustCompile(`^[0-9a-f]{12,64}$`)

// createJoinStart is THE RUNNER'S START, in qits-2775's three steps (qits-system-runner-godaemon
// internal/selfupdate): docker create — the contract plus the resolver edge's --dns list, primary
// network the default bridge — then docker network connect qits-private <id>, then docker start
// <id>, so the runner's process never runs before it can reach the private edge. By the id the
// create printed, as the runner does: a runner's name carries its version's dots, which the
// driver's connect refuses. A join or a start that fails removes what was created, so no restart
// policy brings an unjoined runner up behind the boot's back.
func (p *pipelinePhases) createJoinStart(ctx context.Context, pc engine.PhaseContext,
	kind pipelineRunnerKind, create *proc.Cmd, network string) error {
	b := p.boot
	created := b.Docker.Run(ctx, create, pc.Log)
	if err := Must(created, "the "+kind.Noun+" container could not be created"); err != nil {
		return err
	}
	id := ""
	for _, raw := range created.Captured {
		line := strings.TrimSpace(raw)
		if line != "" && !strings.HasPrefix(line, "$ ") {
			id = line
		}
	}
	if !pipelineContainerID.MatchString(id) {
		printed := id
		if strings.TrimSpace(id) == "" {
			printed = "nothing"
		}
		return errors.New("docker create of the " + kind.Noun +
			" printed no container id (" + printed + ")")
	}
	joined := b.Docker.NetworkConnect(ctx, network, id, pc.Log)
	if !joined.OK() {
		b.Docker.RemoveContainer(ctx, id, pc.Log)
		return Must(joined, "joining the "+kind.Noun+" container to "+network+
			" failed — it was removed unstarted")
	}
	started := b.Docker.Start(ctx, id, pc.Log)
	if !started.OK() {
		b.Docker.RemoveContainer(ctx, id, pc.Log)
		return Must(started, "the "+kind.Noun+" container did not start — it was removed")
	}
	return nil
}

// --- the platform host's target ---------------------------------------------------------------

// PipelineTargetProcessLabel is the target runner's own label — RunnerIdentity.processLabel()
// for its root.
const PipelineTargetProcessLabel = "qits.system.runner.process"

// PipelineTargetVersionLabel is the label the runner's version is on.
const PipelineTargetVersionLabel = "qits.system.runner.version"

// PipelineTargetStateDir is StateDir of qits-system-golib's protocol: where the install line
// mounts its state volume.
const PipelineTargetStateDir = "/var/lib/qits-system-runner"

// PipelineTargetTokenEnv is the one value of the container that is a secret, handed over by NAME.
const PipelineTargetTokenEnv = "QITS_SYSTEM_RUNNER_REGISTRATION_TOKEN"

// PipelineTargetMinWorkspace and PipelineTargetMinDesk are what the target is declared with: a
// workspace and a desk are kept free on this host whatever else it runs. Its total slots come
// from platform.TargetSlotsFor.
const (
	PipelineTargetMinWorkspace = 1
	PipelineTargetMinDesk      = 1
)

// PipelineTargetDescription is the description the target is declared with.
const PipelineTargetDescription = "this platform's own host, declared by qits-bootstrap"

// PipelineTargetSharedVolumes is THE PLATFORM HOST'S THREE SHARED VOLUMES, named on the runner's
// line so the target's agent slots mount what every other container on this host already does:
// the one credential volume the admin workspaces and qits-workspaces' transcript archive read
// (qits_shared_dot_claude), and the two package caches. Every other target gets volumes of its
// own; these three are this host's alone. The runner never creates an external volume and fails
// a lease whose volume is missing, so the phase makes sure all three exist first — docker volume
// create of a name that exists is a no-op. Each entry is the variable, then the volume.
var PipelineTargetSharedVolumes = [][2]string{
	{"QITS_SYSTEM_RUNNER_CREDENTIAL_VOLUME", "qits_shared_dot_claude"},
	{"QITS_SYSTEM_RUNNER_M2_VOLUME", "qits_shared_m2"},
	{"QITS_SYSTEM_RUNNER_PNPM_VOLUME", "qits_shared_pnpm"},
}

// pipelineTargetDecision is WHOSE TARGETS ARE THESE? — the one question that decides whether this
// program starts a container that holds the host's docker socket. It is the rule this host's CI
// runner was given (the retired runnerDecision), applied to the target that replaced it and to
// the id LOCALHOST_TARGET_ID records.
//
// A bootstrap is rerun over live platforms, and a live platform's targets are somebody's: a person
// installed them from the Targets page, they sit on other machines, and another one started beside
// them would take work nobody sized this host for. So this acts in two cases and no others:
//   - qits-system lists no target. That is a cold platform, and a platform with no target executes
//     nothing — so the boot declares its own.
//   - A target carries the id THIS installation recorded (LOCALHOST_TARGET_ID in
//     .qits-bootstrap.env). It is the target an earlier run of this program declared here, and a
//     rerun keeps it running. Its name does not matter (qits-4999): it is localhost on an older
//     installation, the hostname on a newer one, and what a person renamed it to on any.
//
// One more target is read as ours: one that is the ONLY target, has never registered, has never
// been seen, and has a name a bootstrap gives here — the one this run would declare, or localhost,
// which every run declared until qits-4999. That is the crash window — a boot that died between
// qits-system answering the create and the id reaching the state file. Nothing runs as that target
// and nothing ever has, so adopting it takes nobody's; refusing it would leave a cold platform with
// a name it can neither use nor re-declare.
//
// Everything else stands aside, with one sentence: an unrecorded target beside another, a used one
// with a different id, a lone unused one of any other name — a person may have declared it a
// minute ago. A name alone never makes a target ours: another machine's may have this host's name.
//
// The CI claim the workspace step added is gone with the CI runner (qits-1547): there is no second
// runner left whose ownership could vouch for this host.
//
// recordedID is "" when this installation recorded none. wantedName is the name this run would
// declare, valid or not (pipelineWantedTargetName). Asked only about a lone target nothing ever ran
// as: over anybody else's targets this program runs no docker command, not even to read a name.
func pipelineTargetDecision(targets []api.Node, recordedID string,
	wantedName func() string) pipelineRunnerDecision {
	if len(targets) == 0 {
		return pipelineRunnerDecision{Claim: pipelineRunnerClaimDeclare, Row: api.Missing}
	}
	for _, target := range targets {
		if recordedID != "" && recordedID == api.Text(target, "id") {
			return pipelineRunnerDecision{Claim: pipelineRunnerClaimOurs, Row: target}
		}
	}
	if len(targets) == 1 && pipelineNeverUsed(targets[0]) {
		name := api.Text(targets[0], "name")
		if name == PipelineFormerTargetName || name == wantedName() {
			return pipelineRunnerDecision{Claim: pipelineRunnerClaimOurs, Row: targets[0]}
		}
	}
	recorded := "recorded no target of its own"
	if recordedID != "" {
		recorded = "recorded " + recordedID
	}
	listed := make([]string, 0, len(targets))
	for _, target := range targets {
		listed = append(listed, api.Text(target, "name")+" "+api.Text(target, "id"))
	}
	noun := " targets"
	if len(targets) == 1 {
		noun = " target"
	}
	return pipelineRunnerDecision{Claim: pipelineRunnerClaimNotOurs, Row: api.Missing,
		Reason: "qits-system lists " + strconv.Itoa(len(targets)) + noun + " (" +
			strings.Join(listed, ", ") + "), and this installation " + recorded +
			" — they are somebody's, so none is started, re-registered or declared here"}
}

// pipelineTargetContainerName is qits-system-runner-<id8>-<version>: the install line's, as a
// rollover names it.
func pipelineTargetContainerName(targetID, version string) string {
	return "qits-system-runner-" + pipelineId8(targetID) + "-" + version
}

// pipelineTargetStateVolume is the volume the runner's client lives on. It outlives every
// container of the runner.
func pipelineTargetStateVolume(targetID string) string {
	return "qits-system-runner-state-" + pipelineId8(targetID)
}

// pipelineTargetUrl is where the runner dials qits-system when no answer has just said so —
// composed as qits-system composes it (TargetAddresses.serviceBase): https://system.qits.<domain>,
// the only address a runner has. qits-system is private, so that name resolves to its VIP on
// qits-private — through qits-dns's VIP the runner is started with.
func pipelineTargetUrl(domain string) string {
	return "https://system." + model.Project + "." + domain
}

// pipelineTargetRunnerImage is registry.qits.<domain>/<runner image>:<pin> — the reference
// qits-system hands every runner it tells to upgrade, so the container this boot starts is already
// named the way its successor will be. Pulled by the HOST's daemon by that name; the registry is
// private, so the daemon reaches it through this host's qits0 node tunnel, which host-join joins
// before target-runner pulls anything.
func pipelineTargetRunnerImage(domain, version string) string {
	return pipelinePublicRegistryHost(domain) + "/" + seedImage(SeedSystemRunnerImage, version)
}

// pipelinePublicRegistryHost is registry.qits.<domain>: the registry every runner pulls from.
func pipelinePublicRegistryHost(domain string) string {
	return api.EdgeHost(RegistryLabel, domain)
}

// targetRunCommand is THE CONTAINER CONTRACT — the install line's, as qits-system renders it (the
// template internal/runner/runner-install.sh.tmpl of qits-system-goservice, filled for the system
// runner's identity and the Targets page's three pass-through variables). docker's restart policy
// is the supervisor, the socket is how the runner starts its leases and its own successor, the
// volume holds its client, the two labels are what a rollover finds its predecessor by. The three
// values go in the template's order and the token after them, by NAME; then the page's tuning in
// the page's order — the three shared volumes of this host.
//
// A docker create, with qits-dns's --dns list (qits-2811) — qits-2775's successor shape, which
// createJoinStart joins to qits-private and then starts. No --network: the primary network stays
// docker's default bridge, as the install line's. qits-system, the idp and the registry are all
// exposure: private, so https://system.qits.<d> answers only through qits-dns, whose VIP on
// qits-private is the runner's first resolver and answers each name with the service's VIP. The
// upstreams after it answer every other name.
//
// The registration token is an environment NAME here and a value only in the process's own
// environment, masked: never on the command line, never in a log. A registered runner is started
// without the name at all.
//
// token is the registration token, or "" for a runner that needs none; url is where the runner
// dials qits-system — see pipelineTargetUrl; dns is qits-dns's VIP, then the upstreams —
// platform.PrivateEdgeResolverSet.DNS.
func (p *pipelinePhases) targetRunCommand(_ context.Context, targetID, version, image string,
	slots int, token, url string, dns []string) (*proc.Cmd, error) {
	spec := docker.HostRunCreatedSpec(image).
		Name(pipelineTargetContainerName(targetID, version)).
		Restart("unless-stopped").
		Label(PipelineTargetProcessLabel, targetID).
		Label(PipelineTargetVersionLabel, version).
		Volume("/var/run/docker.sock:/var/run/docker.sock").
		Volume(pipelineTargetStateVolume(targetID)+":"+PipelineTargetStateDir).
		Env("QITS_SYSTEM_RUNNER_ID", targetID).
		Env("QITS_SYSTEM_RUNNER_SLOTS", strconv.Itoa(slots)).
		Env("QITS_SYSTEM_RUNNER_URL", url)
	if token != "" {
		spec.EnvName(PipelineTargetTokenEnv)
	}
	for _, shared := range PipelineTargetSharedVolumes {
		spec.Env(shared[0], shared[1])
	}
	for _, server := range dns {
		spec.DNS(server)
	}
	argv, err := platform.DockerHostRunArgv(spec.Build())
	if err != nil {
		return nil, err
	}
	run := proc.CmdOf(argv)
	if token != "" {
		run.WithEnv(PipelineTargetTokenEnv, token).Mask(token)
	}
	return run, nil
}

// targetKind is the target's runner, through the shared rerun arms.
func (p *pipelinePhases) targetKind(ctx context.Context) pipelineRunnerKind {
	return pipelineRunnerKind{
		Noun:          "target",
		ProcessLabel:  PipelineTargetProcessLabel,
		StateDir:      PipelineTargetStateDir,
		StateVolume:   pipelineTargetStateVolume,
		ContainerName: pipelineTargetContainerName,
		DefaultURL:    pipelineTargetUrl,
		Rotate:        p.boot.System.RotateRegistrationToken,
		Issued:        pipelineTargetIssued,
		DeleteAdvice: func(id string) string {
			return "delete the target in qits-system (DELETE /system/api/targets/" + id +
				", or the System UI's Targets page)"
		},
		Run: func(runnerID, version, image string, slots int, token, url string,
			dns []string) (*proc.Cmd, error) {
			return p.targetRunCommand(ctx, runnerID, version, image, slots, token, url, dns)
		},
	}
}

// pipelineTargetIssued is the token from the answer's own registrationToken field — never parsed
// out of the line, never logged, never put in an error — and the address the line names.
func pipelineTargetIssued(answer api.Node, what string) (pipelineIssued, error) {
	token, ok := api.RegistrationToken(answer)
	if !ok {
		return pipelineIssued{}, errors.New(what +
			" of this host's target answered no registration token")
	}
	url, _ := api.RunnerURL(api.Text(answer, "installLine"))
	return pipelineIssued{Token: token, URL: url}, nil
}

// localhostTarget is THIS HOST'S TARGET, its runner started as a plain container — after the
// platform is up and before the first run this boot asks for. It replaced both of this host's
// runners: the workspaces runner (qits-1535) and the CI runner (qits-1547). Every run of this
// platform is a CI lease on a target, the first release request of this boot included, so a cold
// platform with no target executes nothing.
//
// Why a cold start does this at all. Every target elsewhere is a machine a person installs with
// the install line from the Targets page; on a platform that is being made there is no person, so
// this program starts the first — the normal runner image with the install line's own container
// contract, registering at the address qits-system's own answer names with a registration token
// like any other. It stays as the platform's own target: nothing here or after it takes it down
// again.
//
// Not a deployment, and never one. The runner rolls ITSELF over when qits-system tells it a newer
// version, by starting a successor container and leaving; a deployer replacing the same container
// would be two actors racing to remove it. So it is in no stack file, no settings row and no
// deployments.yml, and the train's cutovers pass it by: the target and its client are rows of
// qits-system's database, which every successor of qits-system reads, and the runner simply
// redials.
//
// After the seed deploys, which is where qits-system comes up — with its database, its outbox and
// its idp client, all three provisioned by this boot because no deployer exists yet to do it — and
// after names-ready, because the runner dials https://system.qits.<domain> and the idp through the
// platform's own PRIVATE edge, which it reaches through qits-dns (qits-2811): the runner is created
// with that resolver edge's VIP and upstreams as its --dns, joined to qits-private and only then
// started (createJoinStart). No resolver edge, no runner: the lookup is awaited (bounded by
// QITS_EDGE_READY_TIMEOUT) before anything is declared, and a miss fails the phase naming what is
// missing — never a bridge-only runner that could not reach qits-system.
//
// pipelineTargetDecision is asked first, and a listing that is not ours ends the phase there.
//
// The image is the seed's own build (system-runner-image), tagged under the public registry name
// the runner's successors are pulled by; a warm rerun that holds no such build asks the store and
// pulls it with this run's own client, in a config.json of a 0700 directory of the phase's own —
// the host's docker config is nobody's to write.
//
// The machine gate has to be on: the runner's socket reads its subject off a validated bearer, so
// with QITS_MACHINE_AUTH=0 a runner registers and can never connect.
//
// Two phases with host-join between them (qits-2830): this one decides and declares,
// localhostRunner pulls and starts. The join needs the target's id, and a warm rerun's runner pull
// is a host pull of the private registry, which only the joined host can make — so the id is
// settled here, the host joins, and only then is anything pulled. A runner image neither on the
// host nor in the store still stops the boot HERE, before anything is declared.
func (p *pipelinePhases) localhostTarget() engine.Phase {
	return engine.Phase{ID: "target-localhost", Title: "declare this host's target in qits-system",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			b.State.TargetID = ""
			b.State.TargetName = ""
			b.State.TargetContainer = ""
			p.setPendingTarget(nil)
			recorded := platform.NewBootstrapState(
				filepath.Join(b.State.WrapperDir, platform.BootstrapStateFileName))
			if err := recorded.Read(); err != nil {
				return err
			}
			listing, err := b.System.Targets(ctx)
			if err != nil {
				return err
			}
			if !listing.OK() {
				return errors.New("qits-system did not list its targets: " + listing.Describe() +
					" — no target is started without knowing whose are already there")
			}
			recordedID, _ := recorded.LocalhostTargetID()
			decision := pipelineTargetDecision(api.TargetsIn(listing), recordedID,
				func() string { return pipelineWantedTargetName(ctx, b) })
			if decision.Claim == pipelineRunnerClaimNotOurs {
				return engine.Skip(decision.Reason)
			}
			if !b.Config.MachineAuth {
				return errors.New("QITS_MACHINE_AUTH=0: a target runner connects " +
					"with a bearer qits-system validates, and with the machine gate off it " +
					"validates none — the runner would register and never connect. Rerun " +
					"with the gate on")
			}
			// Only a new target is held to the rule: one that is ours keeps the name it has.
			var name string
			if decision.Claim == pipelineRunnerClaimDeclare {
				if name, err = pipelineRequireNewTargetName(pipelineWantedTargetName(ctx, b)); err != nil {
					return err
				}
			} else {
				name = api.Text(decision.Row, "name")
			}
			domain, err := b.Config.RequiredDomain()
			if err != nil {
				return err
			}
			version, err := seedSystemRunnerVersion(b)
			if err != nil {
				return err
			}
			local := seedImage(SeedSystemRunnerImage, version)
			image := pipelineTargetRunnerImage(domain, version)
			if !b.Docker.ImageExists(ctx, image) && b.Docker.ImageExists(ctx, local) {
				if err := Must(b.Docker.Tag(ctx, local, image, pc.Log),
					"tagging the runner image under the registry host failed"); err != nil {
					return err
				}
			}
			// Asked of the store now, pulled by target-runner: the pull is a host pull of the
			// private registry, so it waits for host-join (qits-2830).
			pull := !b.Docker.ImageExists(ctx, image)
			if pull {
				published, err := b.Artifacts.ImagePublished(ctx, SeedSystemRunnerImage, version)
				if err != nil {
					return err
				}
				if !published {
					return errors.New(local +
						" is neither on this host nor in the registry, and only a " +
						"build makes it: nothing is declared for a runner that cannot be " +
						"started — rerun without QITS_SKIP_BUILD")
				}
			}
			// Before anything is declared: nothing is declared for a runner that cannot reach
			// the private edge.
			resolvers, err := p.awaitResolverEdge(ctx, pc, b.Config.EdgeReadyTimeout,
				"This host's target runner and its leases")
			if err != nil {
				return err
			}
			hostMemory := b.hostMemory()
			slots := platform.TargetSlotsFor(hostMemory,
				PipelineTargetMinWorkspace+PipelineTargetMinDesk)

			var id string
			issued := pipelineIssued{}
			registered := false
			if decision.Claim == pipelineRunnerClaimDeclare {
				if tooSmall := platform.ReleaseRefusal(hostMemory); tooSmall != "" {
					return errors.New(tooSmall)
				}
				created, err := b.System.CreateTarget(ctx, name, PipelineTargetDescription,
					PipelineTargetMinWorkspace, PipelineTargetMinDesk)
				if err != nil {
					return err
				}
				declared, found, err := p.declaredWithoutLine(ctx, created, name)
				if err != nil {
					return err
				}
				switch {
				case found:
					// Declared, and no token yet: target-runner asks for a new one, after
					// names-ready, as it does for a target an earlier run declared.
					if id, err = pipelineRequireTargetId(api.Text(declared, "id")); err != nil {
						return err
					}
					if err := pipelineRecordTarget(recorded, id); err != nil {
						return err
					}
					pc.Log("  declared target " + name + " (" + id + "), and " +
						"qits-onboarding did not answer qits-system yet — recorded in " +
						recorded.File())
				case created.Status != 201:
					// Only a refusal is described: a 2xx body carries the token.
					said := created.Describe()
					if created.OK() {
						said = strconv.Itoa(created.Status)
					}
					return errors.New("declaring target " + name + " answered " + said)
				default:
					answer := api.Parse(created.Body)
					if id, err = pipelineRequireTargetId(api.Text(api.TargetOf(answer), "id")); err != nil {
						return err
					}
					// RECORDED BEFORE ANYTHING ELSE IS DONE WITH IT: from here on a rerun has to know
					// this target is ours, whatever happens to this process.
					if err := pipelineRecordTarget(recorded, id); err != nil {
						return err
					}
					if issued, err = pipelineTargetIssued(answer, "the create"); err != nil {
						return err
					}
					pc.Log("  declared target " + name + " (" + id + "): reservations " +
						"workspace " + strconv.Itoa(PipelineTargetMinWorkspace) + ", desk " +
						strconv.Itoa(PipelineTargetMinDesk) + "; " + strconv.Itoa(slots) +
						" slots — recorded in " + recorded.File())
				}
			} else {
				if id, err = pipelineRequireTargetId(api.Text(decision.Row, "id")); err != nil {
					return err
				}
				registered = decision.Row.Path("registered").AsBool(false)
				if recordedID != id {
					if err := pipelineRecordTarget(recorded, id); err != nil {
						return err
					}
					pc.Log("  target " + name + " (" + id + ") is the only target, " +
						"never registered and never seen — an earlier run declared it and " +
						"did not get to record it. Recorded now in " + recorded.File())
				} else {
					and := ""
					if registered {
						and = ", and registered"
					}
					pc.Log("  target " + name + " (" + id + ") is this installation's" + and)
				}
			}
			// Before the runner starts, so its first ack carries the node's mirrors. A target that
			// registered or offers any keeps what it has: a person may have set it (qits-4827).
			if !registered && (decision.Claim == pipelineRunnerClaimDeclare ||
				!decision.Row.Path("releaseMemory").IsObject()) {
				if err := p.offerReleaseMemory(ctx, pc, id, name, hostMemory); err != nil {
					return err
				}
			}

			b.State.TargetID = id
			b.State.TargetName = name
			p.setPendingTarget(&pipelinePendingTarget{ID: id, Name: name, Registered: registered,
				Issued: issued, Version: version, Image: image, Pull: pull, Slots: slots,
				Resolvers: resolvers})
			pc.Note(name + " " + id)
			return nil
		}}
}

// offerReleaseMemory is release memory on the target, which the create cannot set: without it
// qits-system passes the target over for every release, and the train's first request waits for
// ever.
func (p *pipelinePhases) offerReleaseMemory(ctx context.Context, pc engine.PhaseContext, id,
	name string, hostMemory int64) error {
	megabytes := platform.ReleaseMemoryFor(hostMemory)
	offered, err := p.boot.System.OfferReleaseMemory(ctx, id, megabytes)
	if err != nil {
		return err
	}
	if !offered.OK() {
		return errors.New("offering " + strconv.Itoa(megabytes) + " MB of release memory on " +
			"target " + name + " answered " + offered.Describe() +
			" — without it no release of this platform finds a node")
	}
	pc.Log("  release memory " + strconv.Itoa(megabytes) + " MB (" +
		platform.DescribeHostMemory(hostMemory) +
		"), and with it the node's git and artifacts mirrors")
	return nil
}

// pipelineOnboardingUnavailable is qits-system's 503 code for a target it declared and got no
// install line for.
const pipelineOnboardingUnavailable = "ONBOARDING_UNAVAILABLE"

// declaredWithoutLine is the target a create declared though it answered 503 (qits-4784):
// qits-system stores it before it asks qits-onboarding for the install line's token, so it is there
// to be adopted, and a second create would be a 409. qits-onboarding was deployed moments ago, and
// its name may not have reached qits-dns yet.
func (p *pipelinePhases) declaredWithoutLine(ctx context.Context, created api.Response,
	name string) (api.Node, bool, error) {
	if created.Status != 503 ||
		api.Text(api.Parse(created.Body), "code") != pipelineOnboardingUnavailable {
		return api.Missing, false, nil
	}
	listing, err := p.boot.System.Targets(ctx)
	if err != nil {
		return api.Missing, false, err
	}
	target, ok := api.TargetNamed(listing, name)
	return target, ok, nil
}

// pipelinePendingTarget is what target-localhost settled and target-runner starts. Held in memory
// only: the registration token in it is a value answered once and never written down.
type pipelinePendingTarget struct {
	ID         string
	Name       string
	Registered bool
	Issued     pipelineIssued
	Version    string
	Image      string
	Pull       bool
	Slots      int
	Resolvers  platform.PrivateEdgeResolverSet
}

// pipelinePendingTargets is Java's PipelinePhases.pendingTarget field — set by localhostTarget,
// read by localhostRunner; nil when it stood aside — kept beside the holder, keyed by it, because
// the holder type is not this slice's file. TODO(qits-4295): a field of pipelinePhases at the join.
var pipelinePendingTargets sync.Map

func (p *pipelinePhases) pendingTarget() *pipelinePendingTarget {
	if v, ok := pipelinePendingTargets.Load(p); ok {
		return v.(*pipelinePendingTarget)
	}
	return nil
}

func (p *pipelinePhases) setPendingTarget(target *pipelinePendingTarget) {
	if target == nil {
		pipelinePendingTargets.Delete(p)
		return
	}
	pipelinePendingTargets.Store(p, target)
}

// localhostRunner is THIS HOST'S TARGET RUNNER, pulled if it has to be and started — the second
// half of localhostTarget, after host-join. A warm rerun that holds no runner image pulls it by its
// registry name with the host's daemon, which reaches the private registry only through the qits0
// tunnel host-join has just proved. The three shared volumes exist before the runner that may only
// mount them starts. See startOrResume for every state a rerun finds the container in.
func (p *pipelinePhases) localhostRunner() engine.Phase {
	return engine.Phase{ID: "target-runner", Title: "start this host's target runner as a container",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			b.State.TargetContainer = ""
			target := p.pendingTarget()
			if target == nil {
				return engine.Skip("target-localhost declared no target of this installation's, " +
					"so there is no runner to start")
			}
			if target.Pull {
				domain, err := b.Config.RequiredDomain()
				if err != nil {
					return err
				}
				if err := p.pull(ctx, pc, pipelinePublicRegistryHost(domain), target.Image); err != nil {
					return err
				}
			}
			for _, shared := range PipelineTargetSharedVolumes {
				if err := Must(b.Docker.EnsureVolume(ctx, shared[1], nil),
					"creating the shared volume "+shared[1]+" failed"); err != nil {
					return err
				}
			}
			container, err := p.startOrResume(ctx, pc, p.targetKind(ctx), target.ID, target.Name,
				target.Registered, target.Issued, target.Version, target.Image, target.Slots,
				target.Resolvers)
			if err != nil {
				return err
			}
			b.State.TargetContainer = container
			pc.Note(container)
			return nil
		}}
}

// pipelineRequireTargetId is the id, or the refusal when qits-system named none.
func pipelineRequireTargetId(id string) (string, error) {
	if strings.TrimSpace(id) == "" {
		return "", errors.New("qits-system named no id for this host's target")
	}
	return id, nil
}

// pipelineRecordTarget records id as this installation's target, and writes the file.
func pipelineRecordTarget(state *platform.BootstrapState, id string) error {
	state.Put(platform.BootstrapLocalhostTargetIDKey, id)
	return state.Write()
}

// pull is one pull by the host's daemon with this run's own client as the pair docker's token
// dance needs, in a config.json of a 0700 directory this call makes and removes — push's rules,
// for a read. Masked, against the day docker quotes a config back.
func (p *pipelinePhases) pull(ctx context.Context, pc engine.PhaseContext, registryHost,
	reference string) error {
	b := p.boot
	clientID := b.State.BootstrapClientID
	secret := b.State.BootstrapSecret
	credential := clientID != "" && strings.TrimSpace(secret) != ""
	// MkdirTemp is 0700: the file it holds is a credential.
	config, err := os.MkdirTemp("", "qits-docker-pull-")
	if err != nil {
		return err
	}
	defer func() {
		_ = os.Remove(filepath.Join(config, "config.json"))
		_ = os.Remove(config)
	}()
	if credential {
		if err := os.WriteFile(filepath.Join(config, "config.json"), []byte(seedDockerConfigJSON(
			[]string{registryHost}, clientID, secret)), 0o600); err != nil {
			return err
		}
	}
	pc.Status("pulling " + reference)
	argv, err := docker.Argv{Binary: platform.DockerBin}.PullWithConfig(config, reference)
	if err != nil {
		return err
	}
	cmd := proc.CmdOf(argv).WithTimeout(30 * time.Minute)
	if credential {
		cmd.Mask(secret).Mask(seedDockerAuth(clientID, secret))
	}
	return Must(b.Docker.Run(ctx, cmd, pc.Log), fmt.Sprintf("the pull of %s failed — "+
		"the host's daemon reaches the registry by its public name, %s, which is private: the "+
		"daemon reaches it only through this host's qits0 tunnel, which host-join joins and "+
		"proves", reference, registryHost))
}
