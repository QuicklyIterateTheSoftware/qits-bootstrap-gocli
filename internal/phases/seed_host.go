//go:build port_seed

package phases

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// ipv6Loopback is the phase "ipv6-loopback": RESET IPv6 LOOPBACK CONNECTIONS TO THE EDGE PORT.
//
// (The public names go over 443 now, qits-1433 — private hosts the host reaches through its qits0
// tunnel to the private edge, joined by host-join — so this guards the door rather than every
// pull.) The edge publishes its port in swarm INGRESS mode and the routing mesh is IPv4-only: the
// v6 listener accepts the connection and then serves nothing, so curl, docker, git, maven and npm
// all HANG instead of failing over to IPv4. A host-mode publish never showed this — docker-proxy
// bound both families — which is why it arrives with the mode.
//
// IT HANGS WITH NO ERROR, AND THAT IS WHAT MAKES IT EXPENSIVE. On 2026-09-02 a release run's SBOM
// upload — one `curl -X PUT` to the registry's old machine-name vhost from a CI step on the host
// network — sat on [::1]:<port> for over forty minutes and blocked the whole CI queue behind it. On
// 2026-09-05 the same landmine timed out a CI step's docker push on a cold node, an hour into a
// boot. Nothing timed out early and nothing said anything.
//
// The fix is one host rule, and the RESET is the load-bearing half: it makes every client fall
// back at once, where a DROP would leave them hanging exactly as the accept does.
//
// INSTALLED UNCONDITIONALLY RATHER THAN WHEN A PROBE FINDS THE BAD STATE. This runs in the plan's
// first minutes and the swarm ingress does not exist until the seed stack is deployed, forty
// phases later — so nothing is accepting v6 on that port yet and a probe-and-repair would find
// nothing to do and leave the landmine armed for the run that needs it. The rule is idempotent by
// -C rather than by counting, so a rerun adds no duplicate. IT DOES NOT SURVIVE A REBOOT, which is
// why every run installs it rather than trusting a past one's.
//
// THE PAYLOAD IS A CONTAINER, SO IT ACTS ON THE HOST THROUGH THE DAEMON. A throwaway privileged
// helper in the host's PID, mount and network namespaces runs the HOST's own ip6tables —
// `nsenter -t 1 -m -n` — because ::1 inside a container is that container's loopback and its netns
// has no rule table worth writing. The image is alpine:3 for its busybox nsenter and nc, not the
// payload image, which is free to stop being alpine.
//
// A HELPER THAT CANNOT RUN STOPS THE BOOT. No privileged containers, or a host with no ip6tables,
// means the landmine stays armed and the run finds out an hour later inside a CI step. The failure
// names the one command to run by hand.
func (s *seedPhases) ipv6Loopback() engine.Phase {
	return engine.Phase{ID: "ipv6-loopback", Title: "reset IPv6 loopback connections to the edge port",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			port := s.boot.Config.Port
			pc.Status("installing the ip6tables reject for [::1]:" + strconv.Itoa(port))
			argv, err := seedOnHost(seedIpv6LoopbackScript(port))
			if err != nil {
				return err
			}
			result := s.boot.Docker.Run(ctx, proc.CmdOf(argv), pc.Log)
			if !result.OK() {
				return errors.New("the IPv6 loopback reject for port " + strconv.Itoa(port) +
					" could not be installed (exit " + strconv.Itoa(result.ExitCode) + "). Every " +
					"*.localhost name resolves to ::1 first and swarm's ingress mesh serves IPv4 " +
					"only, so a client reaching the edge by name HANGS rather than failing over — " +
					"a CI step measured forty minutes on one upload. Run this on the host and rerun:\n" +
					"  sudo " + strings.Join(seedIp6tablesReject(port), " ") + "\n" + result.TailText(10))
			}
			outcome := ""
			for _, line := range result.Captured {
				if strings.Contains(line, SeedIpv6Marker) {
					outcome = line
				}
			}
			pc.Log("  the rule does not survive a reboot, so every run installs it")
			if strings.Contains(outcome, "rule=present") {
				pc.Note("rule already there")
			} else {
				pc.Note("rule installed")
			}
			return nil
		}}
}

// SeedIpv6Marker is what the helper prints its verdict under, so the note reads the answer and not
// the noise.
const SeedIpv6Marker = "qits-ipv6:"

// seedIp6tablesReject is the rule, in one place: what is installed and what the failure tells a
// person to run.
func seedIp6tablesReject(port int) []string {
	return []string{"ip6tables", "-I", "INPUT", "-i", "lo", "-p", "tcp",
		"--dport", strconv.Itoa(port), "-j", "REJECT", "--reject-with", "tcp-reset"}
}

// seedIpv6LoopbackScript is probe, install-if-absent, probe again. -C is what makes it idempotent
// — a rerun that inserted blindly would stack a duplicate rule per boot — and the two probes are
// for the note rather than for the decision: at this point in the plan nothing listens on that
// port yet.
func seedIpv6LoopbackScript(port int) string {
	p := strconv.Itoa(port)
	rule := "INPUT -i lo -p tcp --dport " + p + " -j REJECT --reject-with tcp-reset"
	return "probe() { nc -w 2 ::1 " + p + " </dev/null >/dev/null 2>&1" +
		" && echo accepts || echo silent; }\n" +
		"before=$(probe)\n" +
		"if ip6tables -C " + rule + " 2>/dev/null; then\n" +
		"  state=present\n" +
		"else\n" +
		"  ip6tables -I " + rule + " || exit 1\n" +
		"  state=installed\n" +
		"fi\n" +
		"after=$(probe)\n" +
		"echo \"" + SeedIpv6Marker + " before=$before rule=$state after=$after\"\n"
}

// hostOom is the phase "host-oom": MEMORY PRESSURE MUST COST A WORKLOAD, NEVER THE HOST.
//
// This platform builds, runs agents and runs workspaces on the same machine it serves from, and a
// fresh host answers a memory squeeze by livelocking: the kernel's OOM killer never fires, because
// with swap the host crawls to a halt before an allocation fails, and with none it thrashes the
// page cache instead. Measured on 2026-09-11 — ping answered, ssh and the provider's console both
// timed out, and the machine needed a hard reset. A failed CI run or a killed agent is always
// better than that.
//
// So the bootstrap owns the host setting that acts first: systemd-oomd, reading pressure stall
// information per cgroup and killing a leaf before the host stops answering, plus the swap its
// documentation asks for. HostOomd is what is written and why each piece is written.
//
// IT APPLIES RATHER THAN REPORTS, THROUGH THE SEAM ipv6Loopback OPENED. The same throwaway
// privileged helper in the host's namespaces, for the same reason: the payload is a container, and
// a host setting that only lands when a person happened to start the run as root is a host setting
// that is missing on the node that needed it. Writing /etc is more than that phase does, and it is
// the same power — the helper is already root in the host's mount namespace.
//
// IT WARNS AND NEVER STOPS THE BOOT, which is where it parts company with the ipv6 rule. That one
// is load-bearing: without it every client of a vhost hangs and the platform does not work. This
// one is a host that survives its own worst hour — everything still comes up without it, so a host
// this program cannot configure (no systemd, no apt-get, an oomd that will not start) gets the gap
// named and the boot goes on. A host with no systemd at all is SKIPPED rather than warned: there is
// nothing there to be missing.
func (s *seedPhases) hostOom() engine.Phase {
	return engine.Phase{ID: "host-oom", Title: "systemd-oomd and swap, so pressure kills a workload",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			if !s.boot.Config.HostOom {
				return engine.Skip("QITS_HOST_OOM=false")
			}
			pc.Status("configuring systemd-oomd and swap on the host")
			argv, err := seedOnHost(hostOomdScript())
			if err != nil {
				return err
			}
			result := s.boot.Docker.Run(ctx, proc.CmdOf(argv), pc.Log)
			if !result.OK() {
				pc.Warn("the host's memory-pressure setup could not be applied (exit " +
					strconv.Itoa(result.ExitCode) + "), so this host still livelocks under pressure " +
					"instead of losing one workload. The ticket's commands are in the closing " +
					"report. " + result.TailText(5))
				return nil
			}
			state := hostOomdRead(result.Captured)
			if state.Systemdless {
				return engine.Skip("no systemd on this host")
			}
			pc.Log("  " + state.Describe())
			if !state.Complete() {
				pc.Warn("this host is not fully covered against memory pressure — " + state.Describe() +
					". Wanted: systemd-oomd active, system.slice at ManagedOOMMemoryPressure=kill, " +
					"the root slice at ManagedOOMSwap=kill, and swap on. The closing report spells " +
					"the host steps; the boot goes on")
				return nil
			}
			pc.Note(state.Swap + ", oomd on")
			return nil
		}}
}

// hostBbr is the phase "host-bbr": A SEND MUST SURVIVE A LOSSY ROUTE, AND THE HOST'S CONGESTION
// CONTROL DECIDES WHETHER IT DOES.
//
// A kernel left at its default runs cubic, and cubic reads every lost packet as congestion: on a
// route dropping 1–2% it measured 0.4 MB/s, where BBR moved the same bytes about twenty times
// faster. Since Linux 4.15 a new network namespace copies the host's value when it is made, so the
// host saying bbr before docker starts is every container saying it. HostBbr is what is written
// and why each piece is written.
//
// IT APPLIES THROUGH THE SAME SEAM hostOom USES — the throwaway privileged helper in the host's
// mount and network namespaces, where modprobe and sysctl are the host's own. A container already
// running keeps the value its namespace was born with until it is recreated; nothing here reaches
// into one.
//
// IT WARNS AND NEVER STOPS THE BOOT, for hostOom's reason: the platform comes up on cubic, it just
// moves bytes slower over a bad route. A kernel with no BBR, a value that would not apply, and
// another sysctl file that spells a different congestion control are each named, and the last is
// never edited — it is a person's decision about this machine.
func (s *seedPhases) hostBbr() engine.Phase {
	return engine.Phase{ID: "host-bbr", Title: "BBR congestion control, so sends survive route loss",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			if !s.boot.Config.HostBbr {
				return engine.Skip("QITS_HOST_BBR=false")
			}
			pc.Status("making BBR the host's TCP congestion control")
			argv, err := seedOnHost(hostBbrScript())
			if err != nil {
				return err
			}
			result := s.boot.Docker.Run(ctx, proc.CmdOf(argv), pc.Log)
			if !result.OK() {
				pc.Warn("the host's congestion control could not be set (exit " +
					strconv.Itoa(result.ExitCode) + "), so sends from this host still collapse on a " +
					"lossy route. The commands are in the closing report. " + result.TailText(5))
				return nil
			}
			state := hostBbrRead(result.Captured)
			pc.Log("  " + state.Describe())
			if !state.Available {
				pc.Warn("this host's kernel offers no BBR — " + state.Describe() + ". Nothing was " +
					"written; the boot goes on")
				return nil
			}
			if len(state.Conflicts) > 0 {
				pc.Warn("another sysctl file sets the congestion control: " +
					strings.Join(state.Conflicts, ", ") + " — left as it is, and it may put that " +
					"value back at the next reboot. The closing report has the commands; the boot " +
					"goes on")
				return nil
			}
			if state.Live != "bbr" {
				pc.Warn("the host still runs " + state.Describe() + " after asking for bbr. The " +
					"closing report has the commands; the boot goes on")
				return nil
			}
			pc.Note("bbr")
			return nil
		}}
}
