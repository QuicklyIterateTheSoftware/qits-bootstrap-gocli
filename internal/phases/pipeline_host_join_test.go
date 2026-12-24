//go:build port_pipeline || pipeline_s5

package phases

import (
	"context"
	"slices"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// --- this host, joined to its own private network (qits-2830) -------------------------------

// pipelineTestTargetHostDocker is a host as host-join finds it: whether it is already joined as the
// target, what the join answers, what the wait sees and what the registry probe prints. Every other
// docker call answers ok.
func pipelineTestTargetHostDocker(joined bool, join, reach proc.ProcessResult,
	probe string) func(argv []string) proc.ProcessResult {
	return func(argv []string) proc.ProcessResult {
		line := strings.Join(argv, " ")
		switch {
		case strings.HasPrefix(line, "docker info"):
			return proctest.OK("Platform-Host.example.org")
		case strings.Contains(line, "/etc/qits/node-tunnel/bootstrap-target 2>/dev/null"):
			if joined {
				return proctest.OK()
			}
			return proctest.Failed()
		case strings.Contains(line, " join --url "):
			return join
		case strings.Contains(line, "nc -z -w 3 100.96.0.1 53"):
			return reach
		case strings.Contains(line, "curlimages/curl"):
			return proctest.OK(probe)
		}
		return proctest.OK()
	}
}

var pipelineTestTargetReached = proctest.OK("reached 100.96.0.1:53")

func (f *pipelineTestTargetFixture) joinBoot(runner proc.Runner) *Boot {
	f.t.Helper()
	b := f.phaseBoot(runner, apitest.New(), map[string]string{
		"QITS_POLL_INTERVAL": "PT0.001S", "QITS_EDGE_READY_TIMEOUT": "PT0.2S"})
	b.State.TargetID = pipelineTestTargetRunnerID
	return b
}

func pipelineTestTargetHostJoin(b *Boot, pc *recorder) error {
	return newPipelinePhases(b).hostJoin().Action(context.Background(), pc)
}

// A HOST WITH NO TUNNEL IS JOINED: the forward on qits-private to network-access's alias, the
// helper fetched through it and installed, the join in the host's namespaces as the target under
// the host's short name, the target recorded, and the forward removed — then the wait and the 401.
// The bearer is an environment NAME on every command line and a value only in the process's
// environment, masked.
func TestPipelineAHostWithNoTunnelIsJoinedThroughATemporaryForward(t *testing.T) {
	f := pipelineTestTargetNew(t)
	runner := proctest.NewScripted(pipelineTestTargetHostDocker(false,
		proctest.OK("joined the private network as 100.96.0.16"), pipelineTestTargetReached, "401"))
	pc := &recorder{}

	pipelineTestTargetNoErr(t, pipelineTestTargetHostJoin(f.joinBoot(runner), pc))

	lines := runner.Lines()
	create := "docker create --name qits-bootstrap-host-join " +
		"--label qits.bootstrap.temporary=true --network qits-private -p 127.0.0.1:18090:8080 " +
		"alpine/socat TCP-LISTEN:8080,fork,reuseaddr TCP:prod-qits-network-access-goservice:8080"
	if !slices.Contains(lines, create) {
		t.Errorf("no forward create in\n%s", strings.Join(lines, "\n"))
	}
	at := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "wget ") })
	if at < 0 {
		t.Fatalf("no fetch in\n%s", strings.Join(lines, "\n"))
	}
	fetch := lines[at]
	if !strings.HasPrefix(fetch, "docker run --rm --privileged --pid=host --network host "+
		"-e QITS_SYSTEM_RUNNER_REGISTRATION_TOKEN alpine:3 sh -c ") {
		t.Errorf("fetch %q", fetch)
	}
	for _, want := range []string{
		`--header "Authorization: Bearer $QITS_SYSTEM_RUNNER_REGISTRATION_TOKEN"`,
		"'http://127.0.0.1:18090/network-access/api/nodes/qits-node-tunnel'",
		"chmod 0755 /usr/local/bin/qits-node-tunnel.new",
		"mv -f /usr/local/bin/qits-node-tunnel.new /usr/local/bin/qits-node-tunnel"} {
		if !strings.Contains(fetch, want) {
			t.Errorf("fetch lacks %q", want)
		}
	}
	join := "docker run --rm --privileged --pid=host --network host " +
		"-e QITS_SYSTEM_RUNNER_REGISTRATION_TOKEN alpine:3 nsenter -t 1 -m -n -- " +
		"/usr/local/bin/qits-node-tunnel join --url http://127.0.0.1:18090/network-access " +
		"--target " + pipelineTestTargetRunnerID + " --name platform-host"
	if !slices.Contains(lines, join) {
		t.Errorf("no join in\n%s", strings.Join(lines, "\n"))
	}
	at = slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "printf") })
	if at < 0 {
		t.Fatal("no record")
	}
	record := lines[at]
	if !strings.HasSuffix(record, "> /etc/qits/node-tunnel/bootstrap-target sh "+pipelineTestTargetRunnerID) {
		t.Errorf("record %q", record)
	}
	// The order: a leftover forward goes, the forward stands, helper, join, record, the forward
	// goes again — and only then the wait and the proof.
	pipelineTestTargetSubsequence(t, lines, "docker rm -f qits-bootstrap-host-join", create,
		"docker start qits-bootstrap-host-join", fetch, join, record,
		"docker rm -f qits-bootstrap-host-join")
	removed := -1
	for i, l := range lines {
		if l == "docker rm -f qits-bootstrap-host-join" {
			removed = i
		}
	}
	after := lines[removed:]
	if !pipelineTestTargetAnyLine(after, func(l string) bool { return strings.Contains(l, "nc -z -w 3 100.96.0.1 53") }) ||
		pipelineTestTargetAnyLine(after, func(l string) bool { return strings.Contains(l, "curlimages/curl") }) {
		t.Errorf("after the forward:\n%s", strings.Join(after, "\n"))
	}
	// The bearer: a value only in the environment of the two commands that need it.
	for _, line := range append(append([]string{}, lines...), pc.logs...) {
		if strings.Contains(line, pipelineTestTargetBearer) {
			t.Errorf("bearer in %q", line)
		}
	}
	var carrying []*proc.Cmd
	for _, cmd := range runner.Cmds {
		if _, ok := cmd.Env()[HostJoinTokenEnv]; ok {
			carrying = append(carrying, cmd)
		}
	}
	if len(carrying) != 2 {
		t.Fatalf("%d commands carry the bearer", len(carrying))
	}
	for _, cmd := range carrying {
		if cmd.Env()[HostJoinTokenEnv] != pipelineTestTargetBearer ||
			cmd.MaskText("said "+pipelineTestTargetBearer) != "said ***" {
			t.Errorf("carrying %q %v", cmd.Argv(), cmd.Env())
		}
	}
	if strings.Join(carrying[0].Argv(), " ") != fetch || strings.Join(carrying[1].Argv(), " ") != join {
		t.Errorf("carrying %q, %q", carrying[0].Argv(), carrying[1].Argv())
	}
}

// registry-tunnel asks with the name resolved by the tunnel's resolver, and prints the status
// alone (qits-3273: after the registry's seed deploy, not in host-join).
func TestPipelineTheRegistryIsProvedThroughTheTunnelsResolverFromTheHost(t *testing.T) {
	f := pipelineTestTargetNew(t)
	runner := proctest.NewScripted(pipelineTestTargetHostDocker(true, proctest.OK(),
		pipelineTestTargetReached, "401"))
	pc := &recorder{}

	pipelineTestTargetNoErr(t, newPipelinePhases(f.joinBoot(runner)).registryTunnel().Action(
		context.Background(), pc))

	// Resolved by the tunnel's resolver, never pinned to the private edge (qits-3261).
	lines := runner.Lines()
	if !slices.Contains(lines, "docker run --rm --dns 100.96.0.1 curlimages/curl -s -o "+
		"/dev/null -w %{http_code} --connect-timeout 5 --max-time 20 "+
		"https://registry.qits.qits-dev.eu/v2/") {
		t.Errorf("no probe in\n%s", strings.Join(lines, "\n"))
	}
	if pipelineTestTargetAnyLine(lines, func(l string) bool { return strings.Contains(l, "--resolve") }) {
		t.Error("pinned")
	}
	if !slices.Contains(pc.logs, "  https://registry.qits.qits-dev.eu/v2/, resolved by "+
		"100.96.0.1, answers 401") {
		t.Errorf("logs %q", pc.logs)
	}
}

// A RERUN ON A JOINED HOST JOINS NOTHING: the unit is active and the record names this target, so
// there is no forward, no helper and no join — only the wait and the proof.
func TestPipelineAHostAlreadyJoinedAsTheTargetOnlyWaits(t *testing.T) {
	f := pipelineTestTargetNew(t)
	runner := proctest.NewScripted(pipelineTestTargetHostDocker(true, proctest.Failed("must not run"),
		pipelineTestTargetReached, "401"))
	pc := &recorder{}

	pipelineTestTargetNoErr(t, pipelineTestTargetHostJoin(f.joinBoot(runner), pc))

	lines := runner.Lines()
	if pipelineTestTargetAnyLine(lines, func(l string) bool {
		return strings.Contains(l, "qits-bootstrap-host-join") || strings.Contains(l, "wget ") ||
			strings.Contains(l, " join --url ") || strings.Contains(l, "printf")
	}) {
		t.Errorf("joined:\n%s", strings.Join(lines, "\n"))
	}
	if !strings.Contains(lines[0], "systemctl is-active --quiet qits-node-tunnel && [ \"$(cat "+
		"/etc/qits/node-tunnel/bootstrap-target 2>/dev/null)\" = \"$1\" ] sh "+pipelineTestTargetRunnerID) {
		t.Errorf("first %q", lines[0])
	}
	if !pipelineTestTargetAnyLine(lines, func(l string) bool { return strings.Contains(l, "nc -z -w 3 100.96.0.1 53") }) ||
		pipelineTestTargetAnyLine(lines, func(l string) bool { return strings.Contains(l, "curlimages/curl") }) {
		t.Errorf("the wait:\n%s", strings.Join(lines, "\n"))
	}
	for _, cmd := range runner.Cmds {
		if _, ok := cmd.Env()[HostJoinTokenEnv]; ok {
			t.Errorf("carries the bearer: %q", cmd.Argv())
		}
	}
	if !pipelineTestTargetAnyLine(pc.logs, func(l string) bool {
		return strings.Contains(l, "joined as target "+pipelineTestTargetRunnerID+" — no join, only the wait")
	}) {
		t.Errorf("logs %q", pc.logs)
	}
}

// A REFUSED JOIN FAILS THE PHASE WITH THE HELPER'S OWN WORDS — a 409 while no private edge has
// announced itself, a host with no /dev/net/tun — and the forward is removed anyway. Nothing is
// recorded and nothing is waited for.
func TestPipelineARefusedJoinFailsWithTheHelpersOutputAndStillRemovesTheForward(t *testing.T) {
	for _, refusal := range []string{
		"qits-network-access refused the join: 409 no private edge has announced itself",
		"qits-node-tunnel: this host has no usable /dev/net/tun (no such file)",
		"this host does not run systemd, so qits-node-tunnel cannot keep the tunnel up"} {
		f := pipelineTestTargetNew(t)
		runner := proctest.NewScripted(pipelineTestTargetHostDocker(false, proctest.Failed(refusal),
			pipelineTestTargetReached, "401"))

		err := pipelineTestTargetHostJoin(f.joinBoot(runner), &recorder{})
		pipelineTestTargetErr(t, err, "qits-node-tunnel join did not join this host", refusal)
		if strings.Contains(err.Error(), pipelineTestTargetBearer) {
			t.Errorf("bearer in %v", err)
		}

		lines := runner.Lines()
		if lines[len(lines)-1] != "docker rm -f qits-bootstrap-host-join" {
			t.Errorf("last %q", lines[len(lines)-1])
		}
		if pipelineTestTargetAnyLine(lines, func(l string) bool {
			return strings.Contains(l, "printf") || strings.Contains(l, "nc -z") ||
				strings.Contains(l, "curlimages/curl")
		}) {
			t.Errorf("went on:\n%s", strings.Join(lines, "\n"))
		}
	}
}

// A 409 is a gateway that has not reported its tunnel yet, and is asked again (qits-4849). Another
// refusal is final at once.
func TestPipelineAJoinRefusedAsTooEarlyIsRepeatedAndNoOther(t *testing.T) {
	for _, status := range []string{"409", "403"} {
		f := pipelineTestTargetNew(t)
		joins := 0
		base := pipelineTestTargetHostDocker(false, proctest.OK(), pipelineTestTargetReached, "401")
		runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
			if strings.Contains(strings.Join(argv, " "), " join --url ") {
				joins++
				if joins < 3 {
					return proctest.Failed("qits-network-access refused the join: " + status +
						" no edge has reported itself")
				}
			}
			return base(argv)
		})
		err := pipelineTestTargetHostJoin(f.joinBoot(runner), &recorder{})

		if status == "409" {
			pipelineTestTargetNoErr(t, err)
			if !pipelineTestTargetAnyLine(runner.Lines(), func(l string) bool { return strings.Contains(l, "printf") }) {
				t.Error("not recorded")
			}
			if joins != 3 {
				t.Errorf("409: %d joins", joins)
			}
		} else {
			pipelineTestTargetErr(t, err, "refused the join: 403")
			if joins != 1 {
				t.Errorf("403: %d joins", joins)
			}
		}
	}
}

// A helper that cannot be fetched fails the phase too, and the forward goes with it.
func TestPipelineAHelperThatCannotBeFetchedFailsAndRemovesTheForward(t *testing.T) {
	f := pipelineTestTargetNew(t)
	base := pipelineTestTargetHostDocker(false, proctest.OK(), pipelineTestTargetReached, "401")
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		if strings.Contains(strings.Join(argv, " "), "wget ") {
			return proctest.Failed("wget: server returned error: HTTP/1.1 401 Unauthorized")
		}
		return base(argv)
	})

	pipelineTestTargetErr(t, pipelineTestTargetHostJoin(f.joinBoot(runner), &recorder{}),
		"fetching qits-node-tunnel", "401 Unauthorized")
	lines := runner.Lines()
	if lines[len(lines)-1] != "docker rm -f qits-bootstrap-host-join" {
		t.Errorf("last %q", lines[len(lines)-1])
	}
	if pipelineTestTargetAnyLine(lines, func(l string) bool { return strings.Contains(l, " join --url ") }) {
		t.Error("joined")
	}
}

// THE WAIT IS BOUNDED: a tunnel that never comes up ends the phase at QITS_EDGE_READY_TIMEOUT,
// naming what the last poll saw and where to look.
func TestPipelineATunnelThatNeverComesUpTimesOut(t *testing.T) {
	f := pipelineTestTargetNew(t)
	runner := proctest.NewScripted(pipelineTestTargetHostDocker(true, proctest.OK(),
		proctest.Failed("qits-node-tunnel is not active"), "401"))

	pipelineTestTargetErr(t, pipelineTestTargetHostJoin(f.joinBoot(runner), &recorder{}),
		"gave up waiting for this host's qits0 tunnel to 100.96.0.1",
		"last seen: qits-node-tunnel is not active", "journalctl -u qits-node-tunnel")
	if pipelineTestTargetAnyLine(runner.Lines(), func(l string) bool { return strings.Contains(l, "curlimages/curl") }) {
		t.Error("probed")
	}
}

// A tunnel that comes up after a few polls passes, and only then is the registry probed.
func TestPipelineTheWaitPassesOnceTheUnitIsActiveAndThePrivateEdgeAnswers(t *testing.T) {
	f := pipelineTestTargetNew(t)
	polls := 0
	base := pipelineTestTargetHostDocker(true, proctest.OK(), pipelineTestTargetReached, "401")
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		if strings.Contains(strings.Join(argv, " "), "nc -z -w 3 100.96.0.1 53") {
			polls++
			if polls < 3 {
				return proctest.Failed("no TCP connect to 100.96.0.1:53")
			}
		}
		return base(argv)
	})

	pipelineTestTargetNoErr(t, pipelineTestTargetHostJoin(f.joinBoot(runner), &recorder{}))

	if polls != 3 {
		t.Errorf("%d polls", polls)
	}
	// The registry is proved by registry-tunnel, after its seed deploy (qits-3273).
	if pipelineTestTargetAnyLine(runner.Lines(), func(l string) bool { return strings.Contains(l, "curlimages/curl") }) {
		t.Error("probed")
	}
}

// A REGISTRY THAT DOES NOT ANSWER 401 THROUGH THE TUNNEL FAILS THE PHASE, once its wait is over: a
// timeout (000) is a host that would fail every private pull.
func TestPipelineARegistryThatDoesNotAnswerThroughTheTunnelFailsThePhase(t *testing.T) {
	for _, probe := range []string{"000", "421"} {
		f := pipelineTestTargetNew(t)
		runner := proctest.NewScripted(pipelineTestTargetHostDocker(true, proctest.OK(),
			pipelineTestTargetReached, probe))

		pipelineTestTargetErr(t, newPipelinePhases(f.joinBoot(runner)).registryTunnel().Action(
			context.Background(), &recorder{}),
			"https://registry.qits.qits-dev.eu/v2/ through 100.96.0.1", "last seen: "+probe,
			"ingress: direct")
	}
}

// No target of this installation's, no node to join as: skipped, and no docker at all.
func TestPipelineNoTargetMeansNoJoin(t *testing.T) {
	f := pipelineTestTargetNew(t)
	runner := proctest.NewScripted(pipelineTestTargetHostDocker(false, proctest.OK(),
		pipelineTestTargetReached, "401"))
	b := f.joinBoot(runner)
	b.State.TargetID = ""

	pipelineTestTargetSkip(t, pipelineTestTargetHostJoin(b, &recorder{}))
	if len(runner.Argv) != 0 {
		t.Errorf("docker ran: %q", runner.Lines())
	}
}
