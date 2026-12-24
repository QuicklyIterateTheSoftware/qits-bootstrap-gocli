//go:build port_pipeline || pipeline_s5

package phases

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// hostJoin is THIS HOST, JOINED TO THE PRIVATE NETWORK AS ITS TARGET'S NODE (qits-2830) — the step
// the install line's join_network takes on every other node, which a target this program declares
// never gets, because nobody runs its install line.
//
// Why the boot cannot go on without it. From seed-deploy-artifacts-goservice on, every private name
// — registry.qits.<domain> first — is answered by qits-dns inside the tunnel, with the service's own
// VIP, reached only through it. The host's dockerd pulls every deployment, every runner rollover and
// a warm rerun's runner by that name, so until the host has a qits0 tunnel each of those pulls times
// out. So: after names-ready, once target-localhost has settled the target's id, and before
// target-runner and the train pull anything.
//
// How: HostJoin — a temporary forward to qits-network-access on qits-private, the helper fetched
// through it with this run's own bearer (qits:system, which the join and download doors admit
// without a registration check), qits-node-tunnel join in the host's namespaces, the forward
// removed in a finally. The bearer goes by environment NAME, masked. A refusal — 409 while no
// tunnel holder has reported itself (qits-gateway, seed-deployed before it, reports its key on a
// cold boot), no /dev/net/tun, no systemd — fails the phase with the helper's own words.
//
// The join does not wait for the tunnel, so this does, bounded by QITS_EDGE_READY_TIMEOUT: the unit
// active and a TCP connect from the host's namespace to the tunnel's resolver, 100.96.0.1:53. Then
// the purpose is proved: https://registry.qits.<domain>/v2/, resolved there, answers 401. Neither
// dials an edge.
//
// A rerun on a joined host joins nothing: with the unit active and HostJoinTargetFile naming this
// target, there is no forward and no join — only the wait and the proof.
func (p *pipelinePhases) hostJoin() engine.Phase {
	return engine.Phase{ID: "host-join",
		Title: "join this host to the private network as its target's node",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			id := p.boot.State.TargetID
			if id == "" {
				return engine.Skip("target-localhost declared no target of this installation's, " +
					"so there is no node for this host to join as")
			}
			if err := p.ensureJoined(ctx, pc, id); err != nil {
				return err
			}
			// The registry is proved through the tunnel by registry-tunnel, after its seed deploy:
			// until then the seed registry still answers on this host's 443 (qits-3273).
			pc.Note("qits0 up")
			return nil
		}}
}

// ensureJoined is the join, unless this host holds this target's tunnel already, and the wait for
// it.
func (p *pipelinePhases) ensureJoined(ctx context.Context, pc engine.PhaseContext, id string) error {
	if _, err := hostJoinRequireTargetId(id); err != nil {
		return err
	}
	check, err := hostJoinJoinedCheck(id)
	if err != nil {
		return err
	}
	if p.boot.Docker.Run(ctx, proc.CmdOf(check), nil).OK() {
		pc.Log("  " + HostJoinUnit + " is active and joined as target " + id +
			" — no join, only the wait")
	} else if err := p.joinHost(ctx, pc, id); err != nil {
		return err
	}
	return p.awaitTunnel(ctx, pc)
}

// registryTunnel is THE HOST REACHES THE DEPLOYED REGISTRY THROUGH ITS TUNNEL (qits-3273). Run after
// seed-deploy-artifacts-goservice, which removed the seed registry and with it this host's 443:
// from here on every pull the host's docker daemon makes goes through qits0, resolved by qits-dns
// to the deployed registry, qits-artifacts-goservice. The probe trusts the public roots and the
// platform CA, as the docker daemon does, because the registry may still serve the temporary
// certificate.
func (p *pipelinePhases) registryTunnel() engine.Phase {
	return engine.Phase{ID: "registry-tunnel",
		Title: "prove the registry answers this host through its qits0 tunnel",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			if p.boot.State.TargetID == "" {
				return engine.Skip("this host joined no private network, so there is no tunnel " +
					"to prove")
			}
			domain, err := p.boot.Config.RequiredDomain()
			if err != nil {
				return err
			}
			registryHost := pipelinePublicRegistryHost(domain)
			if err := p.awaitRegistryThroughTunnel(ctx, pc, registryHost); err != nil {
				return err
			}
			pc.Note(registryHost + " answers through qits0")
			return nil
		}}
}

// awaitRegistryThroughTunnel is the registry's 401 through the tunnel, bounded by
// QITS_EDGE_READY_TIMEOUT.
func (p *pipelinePhases) awaitRegistryThroughTunnel(ctx context.Context, pc engine.PhaseContext,
	registryHost string) error {
	b := p.boot
	_, err := engine.Await(ctx, pc, "https://"+registryHost+"/v2/ through "+HostJoinTunnelResolver,
		b.Config.EdgeReadyTimeout, b.Config.PollInterval,
		func(ctx context.Context) (engine.Poll[string], error) {
			status, err := p.registryThroughTunnel(ctx, registryHost)
			if err != nil {
				return engine.Poll[string]{}, err
			}
			if status == "401" {
				return engine.PollDone(status, status), nil
			}
			if strings.TrimSpace(status) == "" {
				return engine.PollPending[string]("no answer"), nil
			}
			return engine.PollPending[string](status), nil
		})
	var gaveUp *engine.TimeoutError
	if errors.As(err, &gaveUp) {
		return errors.New(gaveUp.Error() + "\nThis host does not reach " +
			"the registry through its qits0 tunnel, so every pull of a private image " +
			"would fail. qits-dns answers " + registryHost + " with " +
			model.Application(model.Artifacts) + "'s address only " +
			"while it is `ingress: direct`.")
	}
	if err != nil {
		return err
	}
	pc.Log("  https://" + registryHost + "/v2/, resolved by " + HostJoinTunnelResolver +
		", answers 401")
	return nil
}

// registryThroughTunnel is one probe: the status, or curl's 000 for no answer.
func (p *pipelinePhases) registryThroughTunnel(ctx context.Context, registryHost string) (string, error) {
	argv, err := hostJoinRegistryProbe(registryHost, api.Anchors())
	if err != nil {
		return "", err
	}
	probe := p.boot.Docker.Run(ctx, proc.CmdOf(argv).WithTimeout(time.Minute), nil)
	return probe.Trimmed(), nil
}

// joinHost is the forward, the helper, the join and the record — the forward removed whatever
// happens.
func (p *pipelinePhases) joinHost(ctx context.Context, pc engine.PhaseContext, id string) error {
	b := p.boot
	name := hostJoinShortName(b.Docker.HostName(ctx))
	if strings.TrimSpace(name) == "" {
		return errors.New("the docker daemon named no host, so this host has no " +
			"name to join the private network under")
	}
	token, err := b.BootstrapToken(ctx)
	if err != nil {
		return err
	}
	// A forward a dead run left standing would hold the port.
	b.Docker.RemoveContainer(ctx, HostJoinForwardContainer, nil)
	// The finally: removed even when the run is being cancelled, so it does not hold the port.
	defer b.Docker.RemoveContainer(context.WithoutCancel(ctx), HostJoinForwardContainer, pc.Log)

	pc.Status("forwarding 127.0.0.1:" + strconv.Itoa(HostJoinForwardPort) + " to qits-network-access")
	forward, err := hostJoinForwardCreate(b.Config.EnvName)
	if err != nil {
		return err
	}
	if err := Must(b.Docker.Run(ctx, proc.CmdOf(forward), pc.Log),
		"creating the forward to qits-network-access failed"); err != nil {
		return err
	}
	if err := Must(b.Docker.Start(ctx, HostJoinForwardContainer, pc.Log),
		"starting the forward to qits-network-access failed"); err != nil {
		return err
	}
	pc.Status("installing " + HostJoinHelperPath)
	fetch, err := hostJoinFetchHelper()
	if err != nil {
		return err
	}
	if err := Must(b.Docker.Run(ctx, pipelineWithToken(fetch, token), pc.Log),
		"fetching qits-node-tunnel from "+hostJoinHelperUrl()+" failed"); err != nil {
		return err
	}
	pc.Status("joining as target " + id + " under the name " + name)
	joined, err := p.joinRun(ctx, pc, id, name)
	if err != nil {
		return err
	}
	if err := Must(joined, "qits-node-tunnel join did not join this host — a 409 is no tunnel "+
		"holder (qits-gateway) reported to qits-network-access yet, and the helper "+
		"names a missing /dev/net/tun or systemd itself"); err != nil {
		return err
	}
	record, err := hostJoinRecordTarget(id)
	if err != nil {
		return err
	}
	if err := Must(b.Docker.Run(ctx, proc.CmdOf(record), pc.Log),
		"recording the joined target in "+HostJoinTargetFile+" failed"); err != nil {
		return err
	}
	pc.Log("  joined the private network as target " + id + " (" + name + ")")
	return nil
}

// PipelineJoinWait is the longest a join is repeated: the gateway reports itself a moment after
// its start.
const PipelineJoinWait = 10 * time.Minute

// joinRun is the join, repeated while qits-network-access answers 409 (qits-4849): qits-gateway
// has just been deployed and has not reported its tunnel yet. Every other refusal is final at
// once, and a 409 that lasts is returned as the refusal it is.
func (p *pipelinePhases) joinRun(ctx context.Context, pc engine.PhaseContext, id,
	name string) (proc.ProcessResult, error) {
	b := p.boot
	wait := PipelineJoinWait
	if b.Config.EdgeReadyTimeout < PipelineJoinWait {
		wait = b.Config.EdgeReadyTimeout
	}
	argv, err := hostJoinJoin(id, name)
	if err != nil {
		return proc.ProcessResult{}, err
	}
	var last proc.ProcessResult
	result, err := engine.Await(ctx, pc, "qits-network-access to take this host's join", wait,
		b.Config.PollInterval, func(ctx context.Context) (engine.Poll[proc.ProcessResult], error) {
			token, err := b.BootstrapToken(ctx)
			if err != nil {
				return engine.Poll[proc.ProcessResult]{}, err
			}
			last = b.Docker.Run(ctx, pipelineWithToken(argv, token), pc.Log)
			if hostJoinTooEarly(last) {
				return engine.PollPending[proc.ProcessResult](strings.TrimSpace(last.TailText(1))), nil
			}
			return engine.PollDone(last, "exit "+strconv.Itoa(last.ExitCode)), nil
		})
	var still *engine.TimeoutError
	if errors.As(err, &still) {
		return last, nil
	}
	return result, err
}

// pipelineWithToken is a host command carrying the bearer by NAME, its value in the client's
// environment, masked.
func pipelineWithToken(command []string, token string) *proc.Cmd {
	return proc.CmdOf(command).WithEnv(HostJoinTokenEnv, token).Mask(token).
		WithTimeout(5 * time.Minute)
}

// awaitTunnel is the unit active and the tunnel's resolver reachable from the host's namespace —
// bounded.
func (p *pipelinePhases) awaitTunnel(ctx context.Context, pc engine.PhaseContext) error {
	b := p.boot
	argv, err := hostJoinReachCheck()
	if err != nil {
		return err
	}
	_, err = engine.Await(ctx, pc, "this host's qits0 tunnel to "+HostJoinTunnelResolver,
		b.Config.EdgeReadyTimeout, b.Config.PollInterval,
		func(ctx context.Context) (engine.Poll[string], error) {
			reach := b.Docker.Run(ctx, proc.CmdOf(argv).WithTimeout(time.Minute), nil)
			said := strings.TrimSpace(reach.TailText(1))
			if reach.OK() {
				return engine.PollDone(said, said), nil
			}
			if said == "" {
				return engine.PollPending[string]("exit " + strconv.Itoa(reach.ExitCode)), nil
			}
			return engine.PollPending[string](said), nil
		})
	var gaveUp *engine.TimeoutError
	if errors.As(err, &gaveUp) {
		return errors.New(gaveUp.Error() + "\nThe join answered, and " +
			"the tunnel did not come up: `systemctl status " + HostJoinUnit +
			"` and `journalctl -u " + HostJoinUnit + "` on this host say why.")
	}
	return err
}
