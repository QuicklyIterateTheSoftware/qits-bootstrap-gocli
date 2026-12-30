package phases

import (
	"context"
	"errors"
	"net/netip"
	"path/filepath"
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

// THIS HOST'S WAY INTO qits-private (qits-5772). The services answer at their addresses on that overlay,
// which the host itself has no route to. nodes-control's agent on the host makes one, in two steps that
// nodes-control keeps apart:
//
//	network-share      the agent shares qits-private: a relay on the overlay passes packets on
//	network-use        this host uses its own share: a trial first, and for good once that has passed
//	device-entrance    people's devices come in through this host, and use the same share
//	(the registry's seed deploy: this host's 443 is gone)
//	registry-reached   the registry answers this host over the new way
//
// THE AGENT MAKES ROUTES AND NO NAMES. This host finds the services by the zone's records, like
// everybody else. qits-dns writes them once the train has deployed qits-egress, and until then the seed
// deploys do (seedRecord): registry.qits.<domain> and nodes.<domain> are among them.
//
// The use comes while the agent still talks to nodes-control over the temporary way (node_agent.go), and has
// to: node-agent-home needs the routes.
//
// A PLATFORM OF BEFORE KEEPS ITS OLD VPN (qits-network-access, qits0). Nothing here takes it away, which is
// qits-4989's, and while it brings this host to the registry nothing here is changed either (oldVPNCarries).

const (
	// networkTrialSeconds is how long a trial of the share runs unless it is confirmed: nodes-control's
	// default.
	networkTrialSeconds = 600
	// networkTrials is how many trials one run begins before it gives up.
	networkTrials = 3
	// networkPort is where every service serves its own name.
	networkPort = "443"
	// networkDNSPort is where qits-dns answers those who come from outside the overlay.
	networkDNSPort = "5300"
	// networkOldVPN is the application that handed out the old VPN.
	networkOldVPN = "qits-network-access-goservice"
	// networkOldVPNProbes is how often the registry is asked before the old VPN counts as gone, and
	// networkOldVPNWait is longer than that takes.
	networkOldVPNProbes = 5
	networkOldVPNWait   = 10 * time.Minute
	// networkEntranceWait is how long the agent may take to report this host's public address.
	networkEntranceWait = 2 * time.Minute
)

// networkSkip is why a host that is no node of nodes-control has no part in this.
const networkSkip = "target-localhost declared no target of this installation's, so this host is no node of nodes-control"

const networkOldVPNSkip = "the old VPN brings this host to the registry, and a rerun does not change that"

// oldVPNRuns is whether this is a platform of before qits-5772. Docker's silence is an error, and no "there
// is none": the phases would then change a network that works.
func (p *pipelinePhases) oldVPNRuns(ctx context.Context) (bool, error) {
	services, err := p.boot.serviceNames(ctx, "")
	return slices.Contains(services, model.ApplicationWireAlias(networkOldVPN, p.boot.Config.EnvName)), err
}

// networkUseEnded is the states of a use without routes: a trial that is over, a use that somebody at the
// machine ended, and one that is on while another way, the old VPN's, does its work.
var networkUseEnded = []string{"failed", "expired", "stopped", "withdrawn"}

// networkUsesOwnShare is whether this host uses its own share, or tries it: the registry then answers over that,
// whatever else is there. The text is why nodes-control did not say.
func (p *pipelinePhases) networkUsesOwnShare(ctx context.Context) (bool, string) {
	answer, err := p.boot.Nodes.Shares(ctx)
	if err != nil {
		return false, err.Error()
	}
	share, said := networkShareOf(answer, p.boot.State.TargetID)
	use := networkUseOf(share, p.boot.State.TargetID)
	return slices.Contains([]string{"trial", "on"}, api.Text(use, "setting")) &&
		!slices.Contains(networkUseEnded, api.Text(use, "state")), said
}

// oldVPNCarries is whether the old VPN does all that these phases are for. A bootstrap of before that broke
// off before the registry's seed deploy goes on in the new way, and so does a host that uses its share already:
// a trial that a broken run left would otherwise end with nobody to confirm it. The registry and nodes-control
// are asked a few times, because one lost answer says nothing about the VPN.
func (p *pipelinePhases) oldVPNCarries(ctx context.Context, pc engine.PhaseContext) (bool, error) {
	runs, err := p.oldVPNRuns(ctx)
	if err != nil || !runs || !p.registryDeployed(ctx) {
		return false, err
	}
	domain, err := p.boot.Config.RequiredDomain()
	if err != nil {
		return false, err
	}
	probes := 0
	return engine.Await(ctx, pc, "the registry to answer over the old VPN", networkOldVPNWait, p.boot.Config.PollInterval,
		func(ctx context.Context) (engine.Poll[bool], error) {
			status, err := p.registryFromHost(ctx, pipelinePublicRegistryHost(domain))
			if err != nil {
				return engine.Poll[bool]{}, err
			}
			probes++
			last := probes == networkOldVPNProbes
			if status != "401" {
				if last {
					return engine.PollDone(false, status), nil
				}
				return engine.PollPending[bool](status), nil
			}
			own, said := p.networkUsesOwnShare(ctx)
			if said != "" && !last {
				return engine.PollPending[bool](said), nil
			}
			return engine.PollDone(!own, status), nil
		})
}

// networkShareOf is the network that node shares, api.Missing without one.
func networkShareOf(answer api.Response, node string) (api.Node, string) {
	shares := api.Parse(answer.Body).Path("shares")
	if !answer.OK() || !shares.IsArray() {
		return api.Missing, "nodes-control: " + answer.Describe()
	}
	for _, share := range shares.Elements() {
		if api.Text(share.Path("node"), "id") == node {
			return share, ""
		}
	}
	return api.Missing, ""
}

// networkUseOf is node's own use of share, api.Missing without one.
func networkUseOf(share api.Node, node string) api.Node {
	for _, use := range share.Path("uses").Elements() {
		if api.Text(use.Path("node"), "id") == node {
			return use
		}
	}
	return api.Missing
}

// networkShareWanted is the ports and the DNS that this host is to share subnet with, and whether the
// share it has is that already. What a person added to it stays.
func networkShareWanted(share api.Node, subnet, dns string) (ports []string, name string, held bool) {
	if api.Text(share, "network") != PrivateNetwork || api.Text(share, "subnet") != subnet {
		return []string{networkPort}, dns, false
	}
	for _, port := range share.Path("ports").Elements() {
		ports = append(ports, port.AsText())
	}
	held = slices.Contains(ports, networkPort)
	if !held {
		ports = append(ports, networkPort)
	}
	if name = api.Text(share, "dns"); name == "" {
		name, held = dns, false
	}
	return ports, name, held
}

// networkRefusal reads nodes-control's answer to a change: "" and nil when it took it, what to wait for when
// it may take it a moment later, and an error for good. later is the refusals that pass by themselves.
func networkRefusal(answer api.Response, what string, later ...string) (string, error) {
	if answer.OK() {
		return "", nil
	}
	code := api.Text(api.Parse(answer.Body), "code")
	said := "nodes-control did not " + what + ": " + answer.Describe()
	if answer.Status == 0 || answer.Status >= 500 || answer.Status == 409 && slices.Contains(later, code) {
		return said, nil
	}
	return "", errors.New(said)
}

// networkShare has the agent share qits-private, and waits until its relay reaches a service in it.
//
// After seed-deploy-dns, because the share answers DNS through qits-dns: that is what the nodes, their
// containers and the devices look the platform's names up at.
func (p *pipelinePhases) networkShare() engine.Phase {
	return engine.Phase{ID: "network-share", Title: "share " + PrivateNetwork + " through nodes-control's agent",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			id := b.State.TargetID
			if id == "" {
				return engine.Skip(networkSkip)
			}
			if carries, err := p.oldVPNCarries(ctx, pc); err != nil {
				return err
			} else if carries {
				return engine.Skip(networkOldVPNSkip)
			}
			subnets := platform.NewPrivateEdgeResolvers(b.Runner).Subnets(ctx)
			if len(subnets) != 1 {
				return errors.New("Docker names " + strconv.Itoa(len(subnets)) + " subnets of " + PrivateNetwork +
					", and nodes-control shares exactly one. `docker network inspect " + PrivateNetwork + "` shows them")
			}
			subnet, dns := subnets[0], model.WireAlias("dns", b.Config.EnvName)+":"+networkDNSPort
			err := p.awaitNodes(ctx, pc, "the agent to share "+PrivateNetwork, p.nodesWait(PipelineNodesWait),
				func(ctx context.Context) (string, error) {
					answer, err := b.Nodes.Shares(ctx)
					if err != nil {
						return "", err
					}
					share, said := networkShareOf(answer, id)
					if said != "" {
						return said, nil
					}
					if other := api.Text(share, "network"); other != "" && other != PrivateNetwork {
						return "", errors.New("this host shares the network " + other + " already, and a node shares " +
							"one. It is not replaced, because a person set it. End it with `qits nodes shares remove " +
							"--node " + b.State.TargetName + "`, then rerun")
					}
					ports, name, held := networkShareWanted(share, subnet, dns)
					if !held {
						pc.Log("  sharing " + PrivateNetwork + " " + subnet + ", ports " + strings.Join(ports, ", ") +
							", DNS from " + name)
						put, err := b.Nodes.PutShare(ctx, id, PrivateNetwork, subnet, ports, name)
						if err != nil {
							return "", err
						}
						// The agent reports its swarm and the networks a moment after it joined.
						said, err := networkRefusal(put, "share "+PrivateNetwork, "no-manager", "no-such-network")
						if err != nil || said != "" {
							return said, err
						}
						return "asked", nil
					}
					if state := api.Text(share, "state"); state != "working" || api.Text(share, "check") == "" {
						return strings.TrimSpace("the share is " + state + " " + api.Text(share, "problem")), nil
					}
					return "", nil
				})
			if err != nil {
				return pipelineAdvice(err, "`qits nodes shares list` and, on this host, `sudo nodes-agent status` and "+
					"`journalctl -u nodes-agent -u nodes-agent-docker` say what is missing. The registry is still served "+
					"on this host's 443. Then rerun")
			}
			pc.Note(PrivateNetwork + " " + subnet)
			return nil
		}}
}

// networkUse has this host use its own share. nodes-control gives routes for good only after a trial: the agent
// makes them for ten minutes, proves a connection, and whoever asked confirms it. A trial that nobody
// confirms ends by itself, so a run that breaks off here leaves nothing behind, and the next one begins
// another. nodes-control may have begun one itself.
func (p *pipelinePhases) networkUse() engine.Phase {
	return engine.Phase{ID: "network-use", Title: "give this host its way into " + PrivateNetwork,
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			id := b.State.TargetID
			if id == "" {
				return engine.Skip(networkSkip)
			}
			if carries, err := p.oldVPNCarries(ctx, pc); err != nil {
				return err
			} else if carries {
				return engine.Skip(networkOldVPNSkip)
			}
			trials := 0
			err := p.awaitNodes(ctx, pc, "this host to use "+PrivateNetwork, p.nodesWait(PipelineNodesWait),
				func(ctx context.Context) (string, error) {
					answer, err := b.Nodes.Shares(ctx)
					if err != nil {
						return "", err
					}
					share, said := networkShareOf(answer, id)
					if said != "" {
						return said, nil
					}
					use := networkUseOf(share, id)
					setting, state := api.Text(use, "setting"), api.Text(use, "state")
					says := strings.TrimSpace(state + " " + api.Text(use, "problem"))
					switch {
					case setting == "on" && state == "on":
						return p.networkRouteMissing(ctx, api.Text(share, "subnet"))
					case setting == "on" && !slices.Contains([]string{"failed", "expired", "stopped"}, state):
						return "it is on, and the agent says: " + says, nil
					case setting == "trial" && state == "passed":
						pc.Log("  the trial has passed — confirmed")
						put, err := b.Nodes.ConfirmShare(ctx, id, id, api.Text(use, "trial"))
						if err != nil {
							return "", err
						}
						said, err := networkRefusal(put, "keep the way", "no-passed-trial", "already-on")
						if err != nil || said != "" {
							return said, err
						}
						return "confirmed", nil
					case setting == "trial" && slices.Contains([]string{"", "waiting", "testing"}, state):
						return "the trial is " + says, nil
					}
					if trials == networkTrials {
						return "", errors.New(strconv.Itoa(trials) + " trials of this host's way into " + PrivateNetwork +
							" failed, the last one: " + says + ". Nothing was changed on this host, and the registry is " +
							"still served on its 443. `sudo nodes-agent status` and `ip route` on this host say what " +
							"stands in the way. Then rerun")
					}
					put, err := b.Nodes.TryShare(ctx, id, id, networkTrialSeconds)
					if err != nil {
						return "", err
					}
					said, err = networkRefusal(put, "try the way", "not-joined", "already-on")
					if err != nil || said != "" {
						return said, err
					}
					trials++
					pc.Log("  trial " + strconv.Itoa(trials) + " has begun")
					return "a trial has begun", nil
				})
			if err != nil {
				return pipelineAdvice(err, "`qits nodes shares list` and `sudo nodes-agent status` on this host say what "+
					"the agent misses. A person at this host may have ended the use with `nodes-agent use off`: the phase "+
					"node-agent then brings the agent back to nodes-control, so rerun the whole bootstrap")
			}
			pc.Note("over the agent of " + p.targetLabel(ctx))
			return nil
		}}
}

// networkRouteMissing is why packets of this host to subnet do not go to the agent, "" when they do.
// nodes-control keeps the last report of an agent that does not reach it any more, and one that lost its routes
// does not: so `on` there is no proof, and the host is asked.
func (p *pipelinePhases) networkRouteMissing(ctx context.Context, subnet string) (string, error) {
	prefix, err := netip.ParsePrefix(subnet)
	if err != nil {
		return "", errors.New("nodes-control names no subnet of " + PrivateNetwork + ": " + err.Error())
	}
	argv, err := nodeAgentRouteRead(prefix.Addr().Next().String())
	if err != nil {
		return "", err
	}
	read := p.boot.Docker.Run(ctx, proc.CmdOf(argv).WithTimeout(time.Minute), nil)
	if read.OK() && strings.Contains(read.Trimmed()+" ", " dev "+NodeAgentDevice+" ") {
		return "", nil
	}
	said := strings.TrimSpace(read.TailText(1))
	if read.OK() {
		if first, _, _ := strings.Cut(read.Trimmed(), "\n"); strings.TrimSpace(first) != "" {
			said = strings.TrimSpace(first)
		}
	}
	return "nodes-control says that it is on, and this host has no route to " + subnet + " over " + NodeAgentDevice +
		": " + said, nil
}

// entranceLostWith is whether nodes-control switched the entrance off by itself because of node: the machine
// joined with new keys, as after an unwrap, or left. That is nobody's decision. nodes-control keeps the reason
// until somebody sets the entrance or switches it off, so it outlives a run that broke off, and gives it only as
// text (its internal/nodes/devices.go, whyLost). One that a person moved to another node names that node. A text
// that is not understood is no such sign: the phase then leaves the entrance off and shows it.
func entranceLostWith(problem, node string) bool {
	return node != "" && strings.Contains(problem, ", because "+node+" ")
}

// deviceEntrance lets people's devices in through this host. The first account needs it: the link of
// `connect-device` connects a device to the network, and without an entrance none can (the idp's README).
//
// ONCE FOR EACH NODE: an admin may close it, or give it to another node. So the state file has the id of the
// node that a bootstrap opened it for. A platform whose data was deleted has a new node, and so an entrance to
// open. It is opened AGAIN only when nodes-control itself switched it off because of this host
// (entranceLostWith), which unwrap and a new bootstrap bring about. A platform that still has the old VPN is
// left to its admins too (qits-4989).
//
// A failure is a warning: the platform runs without it, and the summary says how a device connects.
func (p *pipelinePhases) deviceEntrance() engine.Phase {
	return engine.Phase{ID: "device-entrance", Title: "let people's devices in through this host",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			id := b.State.TargetID
			if id == "" {
				return engine.Skip(networkSkip)
			}
			if runs, err := p.oldVPNRuns(ctx); err != nil {
				return err
			} else if runs {
				return engine.Skip("the old VPN runs, and devices connect as its admins decided")
			}
			recorded := platform.NewBootstrapState(filepath.Join(b.State.WrapperDir, platform.BootstrapStateFileName))
			if err := recorded.Read(); err != nil {
				return err
			}
			// The first release of this phase wrote 1 for the id.
			openedFor, _ := recorded.Value(platform.BootstrapDeviceEntranceKey)
			reopening := openedFor == "reopening:"+id
			opened := openedFor == id || openedFor == "1" || reopening
			endpoint, elsewhere, left, again := "", "", "", false
			err := p.awaitNodes(ctx, pc, "nodes-control to let devices in through "+p.targetLabel(ctx),
				p.nodesWait(networkEntranceWait), func(ctx context.Context) (string, error) {
					now, err := b.Nodes.DeviceEntrance(ctx)
					if err != nil {
						return "", err
					}
					if said, err := networkRefusal(now, "say where devices connect"); err != nil || said != "" {
						return said, err
					}
					entrance := api.Parse(now.Body)
					at, problem := api.Text(entrance.Path("node"), "id"), api.Text(entrance, "problem")
					lost := at == "" && entranceLostWith(problem, b.State.TargetName)
					if reopening && at == id {
						again = true
						endpoint = api.Text(entrance, "endpoint")
						return "", nil
					}
					if opened && !again && !lost {
						left = "a bootstrap opened it before, and its admins decide since then"
						if at == "" && problem != "" {
							left += ". nodes-control says: " + problem + ". That is done with `qits devices entrance set --node " + b.State.TargetName + "`"
						}
						return "", nil
					}
					if at != "" {
						if at != id {
							elsewhere = api.Text(entrance.Path("node"), "target")
						}
						endpoint = api.Text(entrance, "endpoint")
						return "", nil
					}
					if lost && !reopening {
						recorded.Put(platform.BootstrapDeviceEntranceKey, "reopening:"+id)
						if err := recorded.Write(); err != nil {
							return "", err
						}
						reopening = true
					}
					put, err := b.Nodes.OpenDeviceEntrance(ctx, id)
					if err != nil {
						return "", err
					}
					again = again || lost
					said, err := networkRefusal(put, "let devices in", "not-joined", "no-public-address", "no-shared-dns", "entrance-elsewhere")
					if err != nil || said != "" {
						return said, err
					}
					return "asked", nil
				})
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				pc.Warn("no device can connect to the platform yet: " + err.Error() + ". Going on: nothing else needs it. " +
					"A host behind a NAT reports no public address: forward a UDP port to it, set the address with " +
					"`qits nodes address --node " + b.State.TargetName + "`, and rerun")
				return nil
			}
			if left != "" {
				if reopening {
					recorded.Put(platform.BootstrapDeviceEntranceKey, id)
					if err := recorded.Write(); err != nil {
						return err
					}
				}
				return engine.Skip(left)
			}
			if elsewhere != "" {
				recorded.Put(platform.BootstrapDeviceEntranceKey, id)
				if err := recorded.Write(); err != nil {
					return err
				}
				pc.Note("through " + elsewhere + " already")
				return nil
			}
			if again {
				pc.Log("  nodes-control had switched it off, as this host joined anew — it is open again, and every " +
					"device needs a new config")
			}
			pc.Log("  devices call " + endpoint + " with UDP — a firewall in front of this host has to let it in")
			recorded.Put(platform.BootstrapDeviceEntranceKey, id)
			if err := recorded.Write(); err != nil {
				return err
			}
			pc.Note(endpoint)
			return nil
		}}
}

// registryReached is THIS HOST'S DOCKER DAEMON REACHES THE DEPLOYED REGISTRY. After the registry's seed
// deploy, which removed the seed registry and with it this host's 443: every pull of the host from here
// on goes to the registry's own address on qits-private.
func (p *pipelinePhases) registryReached() engine.Phase {
	return engine.Phase{ID: "registry-reached", Title: "prove the registry answers this host in " + PrivateNetwork,
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			if p.boot.State.TargetID == "" {
				return engine.Skip(networkSkip)
			}
			domain, err := p.boot.Config.RequiredDomain()
			if err != nil {
				return err
			}
			registryHost := pipelinePublicRegistryHost(domain)
			if err := p.awaitRegistryFromHost(ctx, pc, registryHost); err != nil {
				return err
			}
			pc.Note(registryHost + " answers")
			return nil
		}}
}

// awaitRegistryFromHost is the registry's 401 to this host, bounded by QITS_EDGE_READY_TIMEOUT.
func (p *pipelinePhases) awaitRegistryFromHost(ctx context.Context, pc engine.PhaseContext, registryHost string) error {
	b := p.boot
	_, err := engine.Await(ctx, pc, "https://"+registryHost+"/v2/ to answer this host",
		b.Config.EdgeReadyTimeout, b.Config.PollInterval,
		func(ctx context.Context) (engine.Poll[string], error) {
			status, err := p.registryFromHost(ctx, registryHost)
			if err != nil {
				return engine.Poll[string]{}, err
			}
			switch status {
			case "401":
				return engine.PollDone(status, status), nil
			case "":
				return engine.PollPending[string]("no answer"), nil
			}
			return engine.PollPending[string](status), nil
		})
	if err != nil {
		return pipelineAdvice(err, "This host does not reach the registry, so every pull of a private image would fail. "+
			"`getent hosts "+registryHost+"` has to name its address on "+PrivateNetwork+", which the zone holds, and "+
			"`sudo nodes-agent status` that this host uses that network. A platform of before qits-5772 has its way over "+
			"the unit qits-node-tunnel instead. Then rerun")
	}
	pc.Log("  https://" + registryHost + "/v2/ answers this host 401")
	return nil
}

// registryFromHost is one probe: the status, or curl's 000 for no answer.
func (p *pipelinePhases) registryFromHost(ctx context.Context, registryHost string) (string, error) {
	argv, err := networkRegistryProbe(registryHost, api.Anchors())
	if err != nil {
		return "", err
	}
	return p.boot.Docker.Run(ctx, proc.CmdOf(argv).WithTimeout(time.Minute), nil).Trimmed(), nil
}

// registryBackInReach is for a rerun past the registry's seed deploy: this host's 443 no longer holds the
// registry. When it does not answer, the earlier run may have stopped before it wrote the new address
// into the zone, so that is done here; the routes are the agent's, which runs without this program.
func (p *pipelinePhases) registryBackInReach(ctx context.Context, pc engine.PhaseContext, registryHost string) error {
	status, err := p.registryFromHost(ctx, registryHost)
	if err != nil {
		return err
	}
	if status != "401" {
		if err := p.seedRecord(ctx, pc, model.Artifacts, model.Application(model.Artifacts)); err != nil {
			return err
		}
	}
	return p.awaitRegistryFromHost(ctx, pc, registryHost)
}

// networkProbeImage is the registry probe's image: curl.
const networkProbeImage = "curlimages/curl"

// networkProbeBundle is where the probe's CA bundle is written inside its container: the public roots
// and the CA.
const networkProbeBundle = "/tmp/qits-ca.pem"

// networkRegistryProbe is https://registry.qits.<domain>/v2/, printing the status alone. 401 is the registry
// asking for the credential every pull presents; 000 is no answer at all.
//
// IN THE HOST'S OWN NETWORK, so that the name goes to the host's resolver and the connection over the
// host's routes, as the pulls of its docker daemon do.
//
// With anchorsPem it trusts the platform CA besides the public roots (qits-3273), as the docker daemon does
// once docker-anchor has written it: the registry serves the temporary platform-CA certificate until the
// Let's Encrypt one exists. The anchors travel by environment, so nothing is written on the host.
func networkRegistryProbe(registryHost, anchorsPem string) ([]string, error) {
	curl := []string{"curl", "-s", "-o", "/dev/null", "-w", "%{http_code}",
		"--connect-timeout", "5", "--max-time", "20"}
	url := "https://" + registryHost + "/v2/"
	probe := docker.HostRunRemovedSpec(networkProbeImage).Network("host")
	if strings.TrimSpace(anchorsPem) == "" {
		return platform.DockerHostRunArgv(probe.Args(append(curl[1:], url)...).Build())
	}
	quoted := make([]string, len(curl))
	for i, word := range curl {
		quoted[i] = shellQuoted(word)
	}
	// The variable the probe reads the anchors from is the one HttpProbe reads too.
	script := "cat /etc/ssl/certs/ca-certificates.crt > " + networkProbeBundle +
		" && printf '%s\\n' \"$" + api.AnchorsEnv + "\" >> " + networkProbeBundle +
		" && exec " + strings.Join(quoted, " ") +
		" --cacert " + networkProbeBundle + " " + shellQuoted(url)
	return platform.DockerHostRunArgv(probe.Env(api.AnchorsEnv, anchorsPem).Entrypoint("sh").
		Args("-c", script).Build())
}

func shellQuoted(word string) string {
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}
