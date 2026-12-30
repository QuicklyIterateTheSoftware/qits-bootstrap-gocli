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

	"qits.wohlben.eu/qits-integrations-golib/docker"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/host"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// unwrapPhases is UNWRAP: TAKE THE PLATFORM OFF THIS MACHINE AGAIN. Java: phases.UnwrapPhases.
//
// What is "qits-marked" is what the platform actually marks — the deployer's own container labels,
// the seed's stack namespace and the compose project before it, the qits- name prefixes and the
// images published under qits/ or the local registry host. There is no single unified label to
// sweep by, and inventing one here would only be true of the containers this program removed.
//
// SERVICES BEFORE CONTAINERS. The seed is a swarm stack, so removing a container removes nothing:
// swarm starts another one. Every sweep that took a container has a sibling that takes a service,
// and the service goes first.
//
// TWO LABEL NAMESPACES, BOTH FOREVER. qits.deployments.* is what qits-deployments writes; qits.cd.*
// is what the retired qits-cd wrote. Unwrap is how a pre-v3 platform is taken off a machine, and a
// machine that has not been bootstrapped since the merge-back carries only the old labels — so the
// old patterns stay, and dropping them would leave containers running that this command reported
// as removed.
//
// TWO CONTAINER-NAME SHAPES TOO, FOR THE SAME REASON. Every container the platform ever started
// used to begin qits-. Since 2026-08-08 an environment service is named after its wire alias —
// prod-qits-ci, prod-qits-workspaces — which begins with the environment name instead. So the sweep
// asks for qits- at the START or -qits- ANYWHERE, which covers both shapes and every environment
// name, not only the one this run is configured with. A name is added here; none is ever taken
// away.
//
// Volumes are the one guarded decision: they hold the platform's databases, and since the byte
// plane moved into postgres that is every blob on this machine too — the registry's packages, the
// caches and the git host's repositories all live in the postgres volume now. They stay unless
// --with-volumes says otherwise.
//
// NOTHING HERE NAMES A VOLUME, AND THAT IS WHAT MAKES A RETIRED ONE HARMLESS. The sweeps match
// qits-*-data rather than a list, so a volume a service stopped mounting is simply not there to
// remove, and a volumes-kept run counts what stands rather than what it expected.
//
// --with-data-volumes IS THE MIDDLE ANSWER, AND IT EXISTS FOR THE RE-BOOTSTRAP. Moving a service
// onto another database starts that service's data, and only that, from nothing, so the data
// volumes go. There is no config volume to keep any more: qits-deployments-config,
// qits-system-config and the retired container orchestrator's held only the seed pullers' docker
// config.json, and each of those services wrote its own under /tmp/qits-docker from its
// QITS_RESOURCE_IDP_CLIENT_ID/_SECRET pair at boot (qits-2266) — so a leftover one on an old host
// holds nothing and is ordinary removable platform state, taken by --with-data-volumes like any
// other data volume and by --with-volumes like any other platform volume. Keep-patterns are
// therefore checked FIRST and win, and a volume matching neither set is kept — a sweep that guesses
// about a volume it has never heard of is how someone's data goes.
//
// A CACHE IS NOT DATA EITHER. qits-maven-cache holds third-party jars pulled from Maven Central,
// which belong to nobody here and are the same bytes after any reset. It is kept by
// --with-data-volumes and removed by --with-volumes: the middle answer is about this platform's
// state, the full one is about this machine.
type unwrapPhases struct {
	boot            *Boot
	withVolumes     bool
	withDataVolumes bool
	dryRun          bool
	// pause is the wait between two attempts of a removal, and an error when the run was cancelled; a
	// test passes one that does not sleep.
	pause func(ctx context.Context) error
}

// unwrapKeep is KEPT WHATEVER ELSE MATCHES, and checked before anything is deleted.
//
// qits-maven-cache IS HERE BECAUSE IT IS NOT THIS PLATFORM'S DATA. It holds third-party jars the
// bootstrap's own maven containers downloaded from Maven Central, and a database reset is no reason
// to fetch the dependency world again — four cold runs in one evening is what got this host
// throttled and killed a bootstrap on a 502. Naming it rather than letting it fall between the two
// patterns: it is a volume this program creates, so what happens to it is a decision, and it stays
// one if someone widens unwrapData.
var unwrapKeep = []string{"qits-maven-cache"}

// unwrapData is DELETED BY --with-data-volumes. qits-maven-seed is the temporary Maven repository
// the first-boot dependency cycle is broken with — rebuilt by the next bootstrap, so it is data in
// every sense that matters here. qits-npm-seed is its npm twin: the @qits tarballs and client
// bundles phase 1 built (qits-889), and qits-oci-seed its image twin: the platform-built bases
// phase 1 exported as OCI layouts for the builds that start from them. The cache above is their
// opposite: qits bytes that this platform published against third-party bytes that it did not.
// qits-*-config is a fourth, different kind of removable: not rebuilt data but dead weight — the
// three seed pullers' docker config.json volumes this program no longer writes (qits-2266), left
// behind only on a host bootstrapped before the change.
var unwrapData = []string{"qits-*-data", "qits-*-config", "qits-maven-seed", "qits-npm-seed", "qits-oci-seed"}

// unwrapArgv is the library's builders, with the docker CLI first (qits-2212).
var unwrapArgv = docker.Argv{Binary: platform.DockerBin}

// newUnwrapPhases is the unwrap of this machine, with the sweep the flags chose.
func newUnwrapPhases(b *Boot, withVolumes, withDataVolumes, dryRun bool) *unwrapPhases {
	return &unwrapPhases{boot: b, withVolumes: withVolumes, withDataVolumes: withDataVolumes,
		dryRun: dryRun, pause: unwrapPause}
}

// UnwrapPlan is the unwrap's phases, in order: what UnwrapCommand runs. Java: new
// UnwrapPhases(boot, withVolumes, withDataVolumes, dryRun).build().
func UnwrapPlan(b *Boot, withVolumes, withDataVolumes, dryRun bool) []engine.Phase {
	return newUnwrapPhases(b, withVolumes, withDataVolumes, dryRun).build()
}

func (u *unwrapPhases) build() []engine.Phase {
	phases := []engine.Phase{u.nodesAgent(), u.oldVPN(), u.stackDown(), u.composeDown(), u.services(), u.containers()}
	switch {
	case u.withVolumes:
		phases = append(phases, u.volumes())
	case u.withDataVolumes:
		phases = append(phases, u.dataVolumes())
	default:
		phases = append(phases, u.volumesKept())
	}
	return append(phases, u.selfDetach(), u.networks(), u.images())
}

// nodesAgent is nodes-control's AGENT, BEFORE ANY SERVICE (qits-5767): it makes every service again that
// disappears, whether nodes-control answers or not. So an agent that cannot be taken off, or
// looked for, stops the unwrap, and so does one of another platform: the sweeps below take what it
// runs. The temporary way of a bootstrap that broke off goes with it; its container is taken by the
// container sweep's label.
func (u *unwrapPhases) nodesAgent() engine.Phase {
	return engine.Phase{ID: "nodes-agent", Title: "take nodes-control's agent off this host", Action: func(ctx context.Context, pc engine.PhaseContext) error {
		if u.dryRun {
			pc.Log("  would run on this host, where the agent is installed: " + NodeAgentPath + " uninstall")
			pc.Log("  would take this line out of /etc/hosts, where it is: … " + NodeAgentHostsMarker)
			return nil
		}
		installed, err := u.nodeAgentOfThisPlatform(ctx)
		if err != nil {
			return err
		}
		hosts, err := nodeAgentHostsRemove()
		if err != nil {
			return err
		}
		if removed := u.boot.Docker.Run(ctx, proc.CmdOf(hosts).WithTimeout(time.Minute), pc.Log); !removed.OK() {
			pc.Warn("the temporary line in /etc/hosts was not looked for: " + removed.TailText(1))
		}
		if !installed {
			return nil
		}
		uninstall, err := nodeAgentUninstall()
		if err != nil {
			return err
		}
		result := u.boot.Docker.Run(ctx, proc.CmdOf(uninstall).WithTimeout(5*time.Minute), pc.Log)
		if !result.OK() {
			return errors.New("nodes-control's agent was not taken off this host, and would make every service again " +
				"that the unwrap removes. No service was removed. It said: " + result.TailText(3) + "\nRun `sudo " +
				NodeAgentPath + " uninstall`, and then the unwrap again")
		}
		return nil
	}}
}

// unwrapOldVPNMark is the file in which a bootstrap of before qits-5772 kept the target that it joined this
// host to the old VPN as. A host that somebody joined to another platform by hand has none.
const unwrapOldVPNMark = "/etc/qits/node-tunnel/bootstrap-target"

// unwrapOldVPNGone is what the phase old-vpn prints when it took the old VPN's program off.
const unwrapOldVPNGone = "the old VPN is gone from this host"

// unwrapOldVPNRemove takes the program of the old VPN off a host that a bootstrap joined.
func unwrapOldVPNRemove() ([]string, error) {
	return nodeAgentOnHost("set -eu\n" +
		"[ -f " + unwrapOldVPNMark + " ] || exit 0\n" +
		"systemctl disable --now qits-node-tunnel\n" +
		"rm -f /etc/systemd/system/qits-node-tunnel.service /usr/local/bin/qits-node-tunnel\n" +
		"rm -f /etc/qits/node-tunnel/private.key /etc/qits/node-tunnel/tunnel.json " + unwrapOldVPNMark + "\n" +
		"systemctl daemon-reload\n" +
		"echo '" + unwrapOldVPNGone + "'")
}

// oldVPN is THE HOST'S PART OF THE OLD VPN, of a machine bootstrapped before qits-5772. No bootstrap joins
// one any more, and one that stays would go on sending the lookups of the platform's names to a
// resolver that is gone, so a new bootstrap on this machine would not find its own registry.
func (u *unwrapPhases) oldVPN() engine.Phase {
	return engine.Phase{ID: "old-vpn", Title: "take the old VPN off this host", Action: func(ctx context.Context, pc engine.PhaseContext) error {
		if u.dryRun {
			pc.Log("  would remove qits-node-tunnel from this host, where a bootstrap installed it: " + unwrapOldVPNMark)
			return nil
		}
		argv, err := unwrapOldVPNRemove()
		if err != nil {
			return err
		}
		result := u.boot.Docker.Run(ctx, proc.CmdOf(argv).WithTimeout(5*time.Minute), pc.Log)
		if !result.OK() {
			pc.Warn("the old VPN was not taken off this host: " + result.TailText(3) + ". Run `sudo systemctl disable " +
				"--now qits-node-tunnel` before the next bootstrap")
			return nil
		}
		if !slices.Contains(result.Captured, unwrapOldVPNGone) {
			return engine.Skip("no bootstrap joined this host to it")
		}
		return nil
	}}
}

// nodeAgentOfThisPlatform is whether there is an agent to take off. One that joined another platform's
// nodes-control, or that does not say which, is an error.
func (u *unwrapPhases) nodeAgentOfThisPlatform(ctx context.Context) (bool, error) {
	argv, err := nodeAgentInstalledRead()
	if err != nil {
		return false, err
	}
	read := u.boot.Docker.Run(ctx, proc.CmdOf(argv).WithTimeout(5*time.Minute), nil)
	if !read.OK() {
		return false, errors.New("whether nodes-control's agent is on this host is not known, and it would make every " +
			"service again that the unwrap removes. Nothing was removed. Docker said: " + read.TailText(3) +
			"\nThis check needs the image " + HostHelperImage + " and a privileged container. See that `docker pull " +
			HostHelperImage + "` works, and then run the unwrap again. Without a network, bring the image from " +
			"another machine: `docker save " + HostHelperImage + " > image.tar` there, and `docker load < image.tar` here")
	}
	if !slices.Contains(read.Captured, nodeAgentInstalled) {
		return false, nil
	}
	at := nodeAgentURLIn(read.Out())
	byHand := "If it is to go all the same, run `sudo " + NodeAgentPath + " uninstall`, and then the unwrap again"
	if at == "" {
		return false, errors.New("nodes-control's agent is on this host, and " + nodeAgentControlFile + " does not say " +
			"of which platform it is. Nothing was removed. " + byHand)
	}
	domain, err := u.boot.Config.RequiredDomain()
	if err != nil {
		return false, errors.New("nodes-control's agent is on this host and joined " + at + ". Whether that is this " +
			"platform is not known without its domain. Nothing was removed. Set QITS_DOMAIN as for the bootstrap, " +
			"and then run the unwrap again")
	}
	if at != nodeAgentURL(domain) && at != nodeAgentTemporaryURL(domain) {
		return false, errors.New("nodes-control's agent on this host joined " + at + ", and this platform's is " +
			nodeAgentURL(domain) + ". Nothing was removed, as the unwrap would take the services of the other " +
			"platform too. Check QITS_DOMAIN. " + byHand)
	}
	return true, nil
}

// stackDown is the seed stack, through swarm, so its own bookkeeping goes with it.
func (u *unwrapPhases) stackDown() engine.Phase {
	return engine.Phase{ID: "stack-rm", Title: "remove the seed stack", Action: func(ctx context.Context, pc engine.PhaseContext) error {
		if u.dryRun {
			pc.Log("  would run: docker stack rm " + platform.DockerStack)
			return nil
		}
		result := u.boot.Docker.StackRm(ctx, platform.DockerStack, pc.Log)
		// "Nothing found in stack: qits" is the ordinary answer on a machine that never ran
		// one, and it is not a failure — a pre-stack platform is exactly what the phase below
		// is for. Anything else is worth the operator's eyes, and the sweeps after this one
		// still run: what stack rm misses, the label and name sweeps take.
		if !result.OK() {
			pc.Warn("docker stack rm " + platform.DockerStack + ": " + result.TailText(1))
		}
		return nil
	}}
}

// composeDown is the compose-era seed stack, which is what a platform bootstrapped before the swarm
// cutover has. Patterns are added here and never taken away: a machine still carrying that
// platform is the whole reason unwrap exists.
func (u *unwrapPhases) composeDown() engine.Phase {
	return engine.Phase{ID: "compose-down", Title: "stop a pre-swarm compose seed stack", Action: func(ctx context.Context, pc engine.PhaseContext) error {
		from, err := os.Getwd()
		if err != nil {
			return err
		}
		wrapper, err := config.ResolveWrapper(u.boot.Config.WrapperDir, from)
		if err != nil {
			return err
		}
		pc.Log("  wrapper: " + wrapper.Path + "  (" + wrapper.How + ")")
		compose := filepath.Join(wrapper.Path, "docker-compose.qits.yml")
		if info, err := os.Stat(compose); err != nil || !info.Mode().IsRegular() {
			return engine.Skip("no generated compose file at " + compose)
		}
		if u.dryRun {
			pc.Log("  would run: docker compose -p qits -f " + compose + " down")
			return nil
		}
		u.boot.Docker.ComposeDown(ctx, "qits", compose, 10*time.Minute, pc.Log)
		return nil
	}}
}

// services is SWARM SERVICES, AND THE SWEEP BELOW CANNOT REACH THEM. Removing a task's container
// is not removing anything: swarm starts another one, and the container sweep would report a
// platform it left running. So services go first and by their own vocabulary.
//
// The application's label and nodes-control's (qits-5767) are on what nodes-control runs.
//
// Three ways in, for the same reason the container sweep has three: the seed stack's own namespace
// label, the deployer's two label namespaces — which is what a service created by a swarm
// deployment driver carries — and the name shapes this platform uses, qits-… at the start, -qits-
// anywhere and the qits_ a stack prefixes its own with.
func (u *unwrapPhases) services() engine.Phase {
	return engine.Phase{ID: "services", Title: "remove the platform's swarm services", Action: func(ctx context.Context, pc engine.PhaseContext) error {
		names := unwrapOrderedSet{}
		for _, namespace := range []string{"qits.platform.deployments", "qits.cd"} {
			names.add(u.boot.Docker.ServiceNamesFiltered(ctx, "label="+namespace+".environment")...)
			names.add(u.boot.Docker.ServiceNamesFiltered(ctx, "label="+namespace+".app-name")...)
			names.add(u.boot.Docker.ServiceNamesFiltered(ctx, "label="+namespace+".target")...)
		}
		for _, label := range []string{PipelineApplicationLabel, PipelineNodesLabel} {
			names.add(u.boot.Docker.ServiceNamesFiltered(ctx, "label="+label)...)
		}
		names.add(u.boot.Docker.ServiceNamesFiltered(ctx, "label=com.docker.stack.namespace="+platform.DockerStack)...)
		for _, name := range u.boot.Docker.ServiceNames(ctx) {
			if unwrapIsPlatformName(name) {
				names.add(name)
			}
		}
		items := names.nonBlank()
		if len(items) == 0 {
			// Also what a daemon in no swarm answers, which is a machine with no services on it.
			return engine.Skip("no qits services")
		}
		pc.Log("  " + strconv.Itoa(len(items)) + " service(s)")
		swept := u.remove(ctx, pc, items, 1, func(name string) ([]string, error) {
			return unwrapArgv.ServiceRmReferences([]string{name})
		})
		pc.Note(u.done(pc, swept, ""))
		return nil
	}}
}

// containers is everything either deployer deployed, plus anything left of the compose project.
func (u *unwrapPhases) containers() engine.Phase {
	return engine.Phase{ID: "containers", Title: "remove the platform's containers", Action: func(ctx context.Context, pc engine.PhaseContext) error {
		ids := unwrapOrderedSet{}
		for _, namespace := range []string{"qits.platform.deployments", "qits.cd"} {
			ids.add(u.byFilter(ctx, "label="+namespace+".environment")...)
			ids.add(u.byFilter(ctx, "label="+namespace+".app-name")...)
			ids.add(u.byFilter(ctx, "label="+namespace+".target")...)
		}
		ids.add(u.byFilter(ctx, "label="+PipelineNodesLabel)...)
		ids.add(u.byFilter(ctx, "label=com.docker.compose.project=qits")...)
		ids.add(u.byFilter(ctx, "label=qits.bootstrap.temporary=true")...)
		ids.add(u.namedQits(ctx)...)
		// NOT THIS ONE. The CLI runs as a container called qits-bootstrap-cli, which the sweep
		// above matches like any other — and removing it is `docker rm -f` on the process doing
		// the removing. unwrap would die here, leaving the networks, the images and every phase
		// after this one undone, and the failure would read as the daemon going away.
		//
		// Excluded rather than named out of the pattern: the pattern is what a machine's qits
		// containers look like and must keep matching, and the exclusion holds for whatever
		// name this container was started under, including one a person chose.
		if self := u.boot.Docker.SelfContainerName(ctx); self != "" && ids.remove(self) {
			pc.Log("  keeping " + self + ", which is this run")
		}
		if ids.remove(host.Supervisor) {
			pc.Log("  keeping " + host.Supervisor + ", which serves this run's progress")
		}
		items := ids.items()
		if len(items) == 0 {
			return engine.Skip("no qits containers")
		}
		pc.Log("  " + strconv.Itoa(len(items)) + " container(s)")
		swept := u.remove(ctx, pc, items, 1, func(id string) ([]string, error) {
			return unwrapArgv.RmReferences([]string{id})
		})
		pc.Note(u.done(pc, swept, ""))
		return nil
	}}
}

func (u *unwrapPhases) volumes() engine.Phase {
	return engine.Phase{ID: "volumes", Title: "remove the qits-* volumes (ALL local state)", Action: func(ctx context.Context, pc engine.PhaseContext) error {
		names := u.volumeNames(ctx)
		if len(names) == 0 {
			return engine.Skip("no qits-* volumes")
		}
		pc.Log("  " + strings.Join(names, ", "))
		swept := u.remove(ctx, pc, names, 1, unwrapArgv.VolumeRm)
		pc.Note(u.done(pc, swept, ""))
		return nil
	}}
}

// dataVolumes is the re-bootstrap's sweep: a service's data goes, and so does the dead
// qits-*-config weight left by an old host — only qits-maven-cache stays.
//
// Both name lists are printed in full. This is the toggle a person reaches for when they are about
// to lose data on purpose, and the only way to check the sweep agreed with them is to read what it
// kept beside what it removed.
func (u *unwrapPhases) dataVolumes() engine.Phase {
	return engine.Phase{ID: "volumes-data", Title: "remove the qits-*-data and qits-*-config volumes, keep the maven cache",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			var kept, going []string
			for _, name := range u.volumeNames(ctx) {
				if unwrapIsData(name) {
					going = append(going, name)
				} else {
					kept = append(kept, name)
				}
			}
			keptText := "nothing"
			if len(kept) > 0 {
				keptText = strings.Join(kept, ", ")
			}
			pc.Log("  keeping " + strconv.Itoa(len(kept)) + ": " + keptText)
			if len(going) == 0 {
				return engine.Skip("no data volumes; " + strconv.Itoa(len(kept)) + " kept")
			}
			pc.Log("  removing " + strconv.Itoa(len(going)) + ": " + strings.Join(going, ", "))
			swept := u.remove(ctx, pc, going, 1, unwrapArgv.VolumeRm)
			pc.Note(u.done(pc, swept, "") + ", " + strconv.Itoa(len(kept)) + " kept")
			return nil
		}}
}

// unwrapIsData is DATA, AND THEREFORE REMOVABLE — but only after the keep list has had its say. A
// volume that matches neither list is kept: this program did not create it and does not know what
// it is.
func unwrapIsData(name string) bool {
	for _, pattern := range unwrapKeep {
		if unwrapMatches(pattern, name) {
			return false
		}
	}
	for _, pattern := range unwrapData {
		if unwrapMatches(pattern, name) {
			return true
		}
	}
	return false
}

// unwrapMatches is a pattern that is a literal with one optional *, which is all these names need.
func unwrapMatches(pattern, name string) bool {
	star := strings.IndexByte(pattern, '*')
	if star < 0 {
		return name == pattern
	}
	head, tail := pattern[:star], pattern[star+1:]
	return len(name) >= len(head)+len(tail) && strings.HasPrefix(name, head) && strings.HasSuffix(name, tail)
}

func (u *unwrapPhases) volumeNames(ctx context.Context) []string {
	var names []string
	for _, line := range u.boot.Docker.VolumeNames(ctx).Captured {
		if name := strings.TrimSpace(line); unwrapIsPlatformVolume(name) {
			names = append(names, name)
		}
	}
	return names
}

// unwrapIsPlatformVolume is what --with-volumes takes: every volume the platform named, the keep
// list included. The full teardown asks no questions — unwrapIsData is the middle answer's test
// and this one is the total one, so a volume kept by --with-data-volumes still goes here.
func unwrapIsPlatformVolume(name string) bool { return strings.HasPrefix(name, "qits-") }

func (u *unwrapPhases) volumesKept() engine.Phase {
	return engine.Phase{ID: "volumes-kept", Title: "keep the qits-* volumes", Action: func(ctx context.Context, pc engine.PhaseContext) error {
		names := u.volumeNames(ctx)
		pc.Log("  " + strconv.Itoa(len(names)) + " volume(s) kept: databases (every blob included — the" +
			" registry, the caches and the git host), and the maven download cache")
		pc.Log("  add --with-data-volumes to reset the databases and keep the maven cache")
		pc.Log("  add --with-volumes for the full clean slate")
		pc.Note(strconv.Itoa(len(names)) + " kept")
		return nil
	}}
}

// selfDetach: AN ATTACHED CONTAINER IS AN ENDPOINT, AND DOCKER REFUSES TO REMOVE A NETWORK THAT HAS
// ONE. This CLI runs as a container and joins qits-net to reach the platform's addresses at all,
// so without this the phase below would fail on the single endpoint this program put there itself.
// It is qits-deployments' own order when it deletes an environment: disconnect the services, then
// remove the networks.
//
// Every platform network this container is on, by the same name test the removal uses — the two
// cannot drift apart. On none of them it skips, which is what a run started with no --network looks
// like.
func (u *unwrapPhases) selfDetach() engine.Phase {
	return engine.Phase{ID: "self-detach", Title: "leave the platform's networks", Action: func(ctx context.Context, pc engine.PhaseContext) error {
		var occupants []string
		if self := u.boot.Docker.SelfName(); self != "" && u.boot.Docker.ContainerExists(ctx, self) {
			occupants = append(occupants, self)
		}
		if u.boot.Docker.ContainerExists(ctx, host.Supervisor) {
			occupants = append(occupants, host.Supervisor)
		}
		type endpoint struct{ container, network string }
		var attached []endpoint
		for _, container := range occupants {
			for _, network := range u.boot.Docker.NetworksOf(ctx, container) {
				if unwrapIsPlatformNetwork(network) {
					attached = append(attached, endpoint{container, network})
				}
			}
		}
		if len(attached) == 0 {
			return engine.Skip("this run is on none of the platform's networks")
		}
		pc.Log("  " + strconv.Itoa(len(attached)) + " bootstrap endpoint(s) to detach")
		left := 0
		for _, e := range attached {
			if u.dryRun {
				pc.Log("  would disconnect " + e.container + " from " + e.network)
				continue
			}
			args, err := unwrapArgv.NetworkDisconnect(e.network, e.container)
			if err != nil {
				// The Java builder threw out of the phase, failing it.
				return err
			}
			result := u.boot.Docker.Run(ctx, proc.CmdOf(args).WithTimeout(time.Minute), nil)
			if result.OK() {
				left++
				pc.Log("  disconnected " + e.container + " from " + e.network)
			} else {
				pc.Warn(e.container + " is still on " + e.network + ", which cannot be removed: " + result.TailText(1))
			}
		}
		if u.dryRun {
			pc.Note(strconv.Itoa(len(attached)) + " would go")
		} else {
			pc.Note(strconv.Itoa(left) + " left")
		}
		return nil
	}}
}

// unwrapIsPlatformNetwork: qits-net is the shared legacy network; qits-platform is where platform
// services run; qits-env-<env> is an environment's bundle and qits-env-<env>-<app> one service's
// own network; qits_* is what a compose project would have named.
func unwrapIsPlatformNetwork(name string) bool {
	return name == "qits-net" || name == "qits-platform" ||
		strings.HasPrefix(name, "qits-env-") || strings.HasPrefix(name, "qits_")
}

func (u *unwrapPhases) networks() engine.Phase {
	return engine.Phase{ID: "networks", Title: "remove the platform's networks", Action: func(ctx context.Context, pc engine.PhaseContext) error {
		names := unwrapOrderedSet{}
		for _, line := range u.boot.Docker.NetworkNames(ctx, nil).Captured {
			if name := strings.TrimSpace(line); unwrapIsPlatformNetwork(name) {
				names.add(name)
			}
		}
		for _, label := range []string{"qits.platform.deployments.network", "qits.cd.network"} {
			for _, line := range u.boot.Docker.NetworkNames(ctx, []string{"label=" + label}).Captured {
				names.add(strings.TrimSpace(line))
			}
		}
		items := names.nonBlank()
		if len(items) == 0 {
			return engine.Skip("no qits networks")
		}
		pc.Log("  " + strings.Join(items, ", "))
		swept := u.remove(ctx, pc, items, unwrapNetworkAttempts, unwrapArgv.NetworkRm)
		if err := ctx.Err(); err != nil {
			return err
		}
		stayed := strings.Join(swept.stayed, " ")
		pc.Note(u.done(pc, swept, ". `docker network inspect "+stayed+"` shows what holds it, and then `docker "+
			"network rm "+stayed+"` removes it. The next bootstrap reuses a network that stays"))
		return nil
	}}
}

// images is the platform's own images: qits/* and everything published to this platform's
// registry, under every name the registry has ever answered to.
//
// FOUR SPELLINGS, AND A PATTERN IS ADDED HERE RATHER THAN REPLACED — the same rule the container
// and network sweeps follow. A machine carries images from whichever topology it was last
// bootstrapped on: localhost:8081/… and 127.0.0.1:8081/… from the days the store published a host
// port, registry.<env>.localhost:<port>/… from when unify-ingress put it behind the edge under a
// machine name, and registry.qits.<domain>/…, the only name a bootstrap tags under since
// qits-1433. The vhost test is deliberately not tied to THIS run's environment name or port: unwrap
// cleans a machine, and the machine may carry tiers this run has never heard of.
//
// The payload image this run is executing from is qits-bootstrap:<content sha> and matches no
// pattern, which is why it is spelled that way rather than qits/…. Docker refuses to remove an
// image a running container holds, so sweeping it in would end every unwrap with a failure it
// could do nothing about — and keeping it is what makes the unwrap-then-bootstrap cycle start in
// seconds.
func (u *unwrapPhases) images() engine.Phase {
	return engine.Phase{ID: "images", Title: "remove the platform's images", Action: func(ctx context.Context, pc engine.PhaseContext) error {
		var refs []string
		for _, line := range u.boot.Docker.Images(ctx, "{{.Repository}}:{{.Tag}}").Captured {
			ref := strings.TrimSpace(line)
			if strings.HasPrefix(ref, "qits/") || unwrapIsLegacyRegistryPortRef(ref) ||
				unwrapIsRegistryVhostRef(ref) || unwrapIsPublicRegistryRef(ref) {
				refs = append(refs, ref)
			}
		}
		if len(refs) == 0 {
			return engine.Skip("no qits images")
		}
		pc.Log("  " + strconv.Itoa(len(refs)) + " image(s)")
		swept := u.remove(ctx, pc, refs, 1, func(ref string) ([]string, error) {
			return unwrapArgv.RmiForce([]string{ref})
		})
		pc.Note(u.done(pc, swept, ""))
		return nil
	}}
}

// UnwrapLegacyRegistryPort is the registry's old host port, as a literal. Nothing publishes it and
// no knob names it any more, so the sweep matches the number the store published by default: a
// machine carrying images from a run that moved it is rare enough to clean by hand.
const UnwrapLegacyRegistryPort = "8081"

// unwrapIsLegacyRegistryPortRef is localhost:8081/… or 127.0.0.1:8081/…: see images.
func unwrapIsLegacyRegistryPortRef(ref string) bool {
	return strings.HasPrefix(ref, "localhost:"+UnwrapLegacyRegistryPort+"/") ||
		strings.HasPrefix(ref, "127.0.0.1:"+UnwrapLegacyRegistryPort+"/")
}

// unwrapIsPublicRegistryRef is an image tagged under the registry's PUBLIC name,
// registry.qits.<domain>/… — the one name a bootstrap tags and pushes under since qits-1433. Any
// domain, for the same reason the vhost test takes any tier: unwrap cleans a machine.
func unwrapIsPublicRegistryRef(ref string) bool {
	slash := strings.IndexByte(ref, '/')
	return slash > 0 && strings.HasPrefix(ref[:slash], "registry.qits.")
}

// unwrapIsRegistryVhostRef is an image this platform's registry served under its edge name:
// registry.<env>.localhost[:<port>]/….
//
// Any tier and any port, for the reason unwrapIsPlatformName takes any environment: what unwrap
// sweeps is a MACHINE, and the names on it were written by whatever bootstrapped it. Only the
// registry. prefix and the .localhost label are fixed, because they are what the edge routes on.
func unwrapIsRegistryVhostRef(ref string) bool {
	slash := strings.IndexByte(ref, '/')
	if slash < 0 || !strings.HasPrefix(ref, "registry.") {
		return false
	}
	hostPart := ref[:slash]
	if colon := strings.IndexByte(hostPart, ':'); colon >= 0 {
		hostPart = hostPart[:colon]
	}
	return strings.HasSuffix(hostPart, ".localhost")
}

// byFilter is names rather than ids, so the same container found by two filters is one entry.
func (u *unwrapPhases) byFilter(ctx context.Context, filter string) []string {
	var names []string
	for _, line := range u.boot.Docker.PsAll(ctx, []string{filter}, "{{.Names}}").Captured {
		if name := strings.TrimSpace(line); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// namedQits is containers the platform named, in both shapes: qits-… (the seed's platform
// services, every qits-pd-… deployment, the retired qits-cd-… ones, the bootstrap's own scratch
// containers) and <env>-qits-… (a seed environment service, whatever the environment is called).
// The second test is deliberately not tied to the configured environment name: unwrap cleans a
// machine, and the machine may carry tiers this run has never heard of.
func (u *unwrapPhases) namedQits(ctx context.Context) []string {
	var names []string
	for _, name := range u.boot.Docker.AllNames(ctx) {
		if unwrapIsPlatformName(name) {
			names = append(names, name)
		}
	}
	return names
}

// unwrapIsPlatformName is a name this platform gave something. Three shapes, and each is here
// because a machine can still be carrying it: qits-… (the seed's platform services, every qits-pd-…
// deployment, the retired qits-cd-… ones, this program's scratch containers), <env>-qits-… (a seed
// environment service, whatever the environment is called) and qits_… (what a stack or a compose
// project prefixes its own with).
func unwrapIsPlatformName(name string) bool {
	return strings.HasPrefix(name, "qits-") || strings.Contains(name, "-qits-") || strings.HasPrefix(name, "qits_")
}

// unwrapSwept is what one sweep did: how many it removed, or would in a dry run, and what is still there.
type unwrapSwept struct {
	removed int
	stayed  []string
}

// done is the sweep's note. What stayed is a warning with the same count, as a warned phase shows its
// warning and not its note; advice is what to do about it.
func (u *unwrapPhases) done(pc engine.PhaseContext, swept unwrapSwept, advice string) string {
	if u.dryRun {
		return strconv.Itoa(swept.removed) + " would go"
	}
	note := strconv.Itoa(swept.removed) + " removed"
	if len(swept.stayed) > 0 {
		note += ", " + strconv.Itoa(len(swept.stayed)) + " not removed"
		pc.Warn(note + advice)
	}
	return note
}

// AN OVERLAY LETS ITS ENDPOINTS GO A WHILE AFTER THE CONTAINERS DO, and until then `network rm` answers
// "has active endpoints". So the network sweep asks for up to a minute rather than reporting a failure
// that a person would only repeat by hand. The minute is a choice: qits-private was still held after
// 4 s in the trial of qits-5767, and nobody measured how long.
const (
	unwrapNetworkAttempts = 60
	unwrapNetworkPause    = time.Second
)

// unwrapRetrying retries while the answer is a failure, up to attempts times. pause is told the failure,
// and its error ends the attempts.
func unwrapRetrying(attempt func() proc.ProcessResult, attempts int, pause func(proc.ProcessResult) error) proc.ProcessResult {
	result := attempt()
	for left := attempts - 1; left > 0 && !result.OK(); left-- {
		if pause(result) != nil {
			break
		}
		result = attempt()
	}
	return result
}

// remove is best effort per item: one stubborn object must not hide the rest.
//
// command is the library builder for one item's removal (qits-2212). The items are read back off
// docker's own listings, and a name the builder refuses — one that would read as a flag — is kept
// and counted, never handed to docker.
//
// Once the run is cancelled, docker is asked for nothing more. What is left counts as not removed, and
// nothing is said about it: there is no reason of docker's to give.
func (u *unwrapPhases) remove(ctx context.Context, pc engine.PhaseContext, items []string, attempts int,
	command func(string) ([]string, error)) unwrapSwept {
	var swept unwrapSwept
	for _, item := range items {
		if u.dryRun {
			swept.removed++
			pc.Log("  would remove " + item)
			continue
		}
		if ctx.Err() != nil {
			swept.stayed = append(swept.stayed, item)
			continue
		}
		args, err := command(item)
		if err != nil {
			swept.stayed = append(swept.stayed, item)
			pc.Log("  kept " + item + ": " + err.Error())
			continue
		}
		waiting := false
		result := unwrapRetrying(func() proc.ProcessResult {
			return u.boot.Docker.Run(ctx, proc.CmdOf(args).WithTimeout(5*time.Minute), nil)
		}, attempts, func(refused proc.ProcessResult) error {
			if !waiting && ctx.Err() == nil {
				waiting = true
				pc.Log("  " + item + " is not free yet: " + refused.TailText(1))
				pc.Status("waiting for " + item + " to be free, up to " +
					engine.FormatDuration(time.Duration(attempts)*unwrapNetworkPause))
			}
			return u.pause(ctx)
		})
		if waiting {
			pc.Status("")
		}
		if result.OK() {
			swept.removed++
			pc.Log("  removed " + item)
		} else {
			swept.stayed = append(swept.stayed, item)
			if ctx.Err() == nil {
				pc.Log("  kept " + item + ": " + result.TailText(1))
			}
		}
	}
	return swept
}

func unwrapPause(ctx context.Context) error {
	select {
	case <-time.After(unwrapNetworkPause):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// unwrapOrderedSet is the Java LinkedHashSet the sweeps collect into: first-seen order, each name
// once.
type unwrapOrderedSet struct {
	order []string
	seen  map[string]bool
}

func (s *unwrapOrderedSet) add(names ...string) {
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	for _, name := range names {
		if !s.seen[name] {
			s.seen[name] = true
			s.order = append(s.order, name)
		}
	}
}

func (s *unwrapOrderedSet) remove(name string) bool {
	if !s.seen[name] {
		return false
	}
	delete(s.seen, name)
	for i, candidate := range s.order {
		if candidate == name {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
	return true
}

func (s *unwrapOrderedSet) items() []string { return append([]string(nil), s.order...) }

// nonBlank is the set with the blank entries removed: Java's names.removeIf(String::isBlank).
func (s *unwrapOrderedSet) nonBlank() []string {
	var out []string
	for _, name := range s.order {
		if strings.TrimSpace(name) != "" {
			out = append(out, name)
		}
	}
	return out
}
