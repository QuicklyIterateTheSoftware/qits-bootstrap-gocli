package phases

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// The re-bootstrap's sweep, which is the one place unwrap deletes data on purpose. A config volume
// is no longer special: since qits-2266 none of the three seed pullers' qits-*-config volumes holds
// anything the bootstrap wrote — each puller writes its own config.json under /tmp/qits-docker at
// boot instead — so a leftover one from an old host is ordinary removable platform state, taken by
// --with-data-volumes like any other data volume. Java: UnwrapPhasesTest.

func TestUnwrapClassifiesVolumes(t *testing.T) {
	cases := []struct {
		name           string
		volume         string
		data, platform bool
	}{
		// theDataVolumesGo
		{"a service's data", "qits-deployments-data", true, true},
		{"an old platform service's data", "qits-platform-artifacts-data", true, true},
		{"the idp's data", "qits-idp-data", true, true},
		// The new one, covered by the same pattern rather than by a line of its own.
		{"postgres's data", "qits-oci-postgresql-data", true, true},
		// The first-boot Maven repository: rebuilt by the next bootstrap.
		{"the maven seed", "qits-maven-seed", true, true},
		// Its npm twin, the @qits tarballs and seed client bundles (qits-889): the same.
		{"the npm seed", "qits-npm-seed", true, true},
		{"the oci seed", "qits-oci-seed", true, true},
		// theConfigVolumesGoToo: the three seed pullers' docker credential volumes hold nothing of
		// this program's any more (qits-2266).
		{"the deployer's config", "qits-deployments-config", true, true},
		{"the containers' config", "qits-containers-config", true, true},
		{"the system's config", "qits-system-config", true, true},
		// The edge's certificate still stays: a re-bootstrap starts the DATABASES from nothing; a
		// Let's Encrypt certificate is neither data nor config but it is rate-limited to re-issue,
		// and the "matches neither list" rule is what keeps it. --with-volumes still takes it.
		{"the edge's certificate", "qits-edge-letsencrypt", false, true},
		// theMavenDownloadCacheSurvivesADataReset: third-party jars from Maven Central. The full
		// teardown still takes it — that sweep is about the machine.
		{"the maven download cache", "qits-maven-cache", false, true},
		// aVolumeMatchingNeitherListIsKept: this program did not create it and does not know what
		// it is.
		{"something else", "qits-something-else", false, true},
		{"the seed with a suffix", "qits-maven-seed-extra", false, true},
		{"somebody else's", "postgres-data", false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := unwrapIsData(c.volume); got != c.data {
				t.Errorf("unwrapIsData(%q) = %v, want %v", c.volume, got, c.data)
			}
			if got := unwrapIsPlatformVolume(c.volume); got != c.platform {
				t.Errorf("unwrapIsPlatformVolume(%q) = %v, want %v", c.volume, got, c.platform)
			}
		})
	}
}

// The registry's old host port is matched as the literal it was published at: the knob that could
// move it is gone, and a machine's old images still carry the number.
func TestUnwrapImagesUnderTheOldRegistryPortAreStillSwept(t *testing.T) {
	cases := map[string]bool{
		"localhost:8081/qits/ci:latest":  true,
		"127.0.0.1:8081/qits/ci:latest":  true,
		"localhost:5000/someone/else:1":  false,
		"localhost:80811/qits/ci:latest": false,
	}
	for ref, want := range cases {
		if got := unwrapIsLegacyRegistryPortRef(ref); got != want {
			t.Errorf("unwrapIsLegacyRegistryPortRef(%q) = %v, want %v", ref, got, want)
		}
	}
}

func unwrapRemoved() proc.ProcessResult {
	return proc.ProcessResult{ExitCode: 0, Captured: []string{"qits-net"}, Tail: []string{"qits-net"}}
}

func unwrapFailed(output ...string) proc.ProcessResult {
	return proc.ProcessResult{ExitCode: 1, Captured: output, Tail: output}
}

// An overlay releases its endpoints a moment after the containers go, so the first network rm
// answers "has active endpoints" and the second or third takes it.
func TestUnwrapANetworkThatIsStillReleasingItsEndpointsIsAskedAgain(t *testing.T) {
	tries, pauses := 0, 0
	result := unwrapRetrying(func() proc.ProcessResult {
		tries++
		if tries < 3 {
			return unwrapFailed("Error response from daemon: network qits-net has active endpoints")
		}
		return unwrapRemoved()
	}, unwrapNetworkAttempts, func(proc.ProcessResult) error { pauses++; return nil })

	if !result.OK() || tries != 3 || pauses != 2 {
		t.Fatalf("ok=%v tries=%d pauses=%d, want true 3 2", result.OK(), tries, pauses)
	}
}

// Bounded: an endpoint that never goes costs the window and is then reported, not waited on.
func TestUnwrapARemovalThatKeepsFailingGivesUpAfterTheWindow(t *testing.T) {
	tries := 0
	result := unwrapRetrying(func() proc.ProcessResult {
		tries++
		return unwrapFailed("has active endpoints")
	}, unwrapNetworkAttempts, func(proc.ProcessResult) error { return nil })

	if result.OK() || tries != unwrapNetworkAttempts {
		t.Fatalf("ok=%v tries=%d, want false %d", result.OK(), tries, unwrapNetworkAttempts)
	}
}

// Everything else is removed once: only a network detaches after the thing on it is gone.
func TestUnwrapOneAttemptIsOneCommand(t *testing.T) {
	tries := 0
	unwrapRetrying(func() proc.ProcessResult {
		tries++
		return unwrapFailed("no such volume")
	}, 1, func(proc.ProcessResult) error { return nil })
	if tries != 1 {
		t.Fatalf("tries = %d, want 1", tries)
	}
}

// unwrapNetworks runs the network sweep over qits-net and qits_private. rm answers the removal of one of
// them, by its name and how often it was asked before.
func unwrapNetworks(ctx context.Context, t *testing.T, pause func(context.Context) error, dryRun bool,
	rm func(name string, before int) proc.ProcessResult) (*recorder, map[string]int, error) {
	t.Helper()
	asked := map[string]int{}
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		line := strings.Join(argv, " ")
		switch {
		case strings.HasPrefix(line, "docker network ls"):
			return proctest.OK("qits-net", "qits_private")
		case strings.HasPrefix(line, "docker network rm "):
			name := argv[len(argv)-1]
			asked[name]++
			return rm(name, asked[name]-1)
		}
		t.Errorf("unexpected command %s", line)
		return proctest.Failed()
	})
	u := newUnwrapPhases(testBoot(t, map[string]string{}, runner, nil), false, false, dryRun)
	if pause != nil {
		u.pause = pause
	}
	pc := &recorder{}
	err := u.networks().Action(ctx, pc)
	return pc, asked, err
}

const unwrapHeld = "Error response from daemon: network has active endpoints"

func unwrapCount(lines []string, part string) int {
	count := 0
	for _, line := range lines {
		if strings.Contains(line, part) {
			count++
		}
	}
	return count
}

// A network that is free only at the end of the minute goes, and the wait is one line, in Docker's words.
func TestUnwrapWaitsAMinuteForANetworkToBeFree(t *testing.T) {
	if window := unwrapNetworkAttempts * unwrapNetworkPause; window != time.Minute {
		t.Errorf("the window is %v", window)
	}
	pauses := 0
	pc, asked, err := unwrapNetworks(context.Background(), t, func(context.Context) error { pauses++; return nil }, false,
		func(name string, before int) proc.ProcessResult {
			if name == "qits_private" && before < unwrapNetworkAttempts-1 {
				return proctest.Failed(unwrapHeld)
			}
			return proctest.OK(name)
		})
	if err != nil || asked["qits_private"] != unwrapNetworkAttempts || pauses != unwrapNetworkAttempts-1 || asked["qits-net"] != 1 {
		t.Errorf("%v, asked %v, %d pauses", err, asked, pauses)
	}
	if strings.Join(pc.notes, "|") != "2 removed" || unwrapCount(pc.logs, "!! ") != 0 ||
		unwrapCount(pc.logs, "is not free yet: "+unwrapHeld) != 1 {
		t.Errorf("notes %q, said %q", pc.notes, pc.logs)
	}
}

// One that stays is a warning with the way out, not a failure, and is not counted as removed.
func TestUnwrapANetworkThatStaysIsAWarningWithTheWayOut(t *testing.T) {
	held := func(name string, _ int) proc.ProcessResult {
		if name == "qits_private" {
			return proctest.Failed(unwrapHeld)
		}
		return proctest.OK(name)
	}
	noWait := func(context.Context) error { return nil }
	pc, _, err := unwrapNetworks(context.Background(), t, noWait, false, held)
	if err != nil || strings.Join(pc.notes, "|") != "1 removed, 1 not removed" {
		t.Errorf("%v, notes %q", err, pc.notes)
	}
	for _, want := range []string{"!! 1 removed, 1 not removed", "`docker network inspect qits_private`",
		"`docker network rm qits_private`"} {
		if unwrapCount(pc.logs, want) != 1 {
			t.Errorf("no %q in %q", want, pc.logs)
		}
	}

	pc, asked, err := unwrapNetworks(context.Background(), t, noWait, true, held)
	if err != nil || len(asked) != 0 || strings.Join(pc.notes, "|") != "2 would go" || unwrapCount(pc.logs, "!! ") != 0 {
		t.Errorf("a dry run: %v, asked %v, notes %q, said %q", err, asked, pc.notes, pc.logs)
	}
}

// Cancelled while docker removes, or while it waits, with the real pause: no second attempt, no other
// network, and not a word that docker did not say.
func TestUnwrapThatIsCancelledStopsWaitingForANetwork(t *testing.T) {
	const found = "  qits-net, qits_private"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pc, asked, err := unwrapNetworks(ctx, t, nil, false, func(string, int) proc.ProcessResult {
		cancel()
		return proctest.Failed()
	})
	if !errors.Is(err, context.Canceled) || asked["qits-net"] != 1 || asked["qits_private"] != 0 ||
		strings.Join(pc.logs, "|") != found || len(pc.statuses) != 0 {
		t.Errorf("while it removes: %v, asked %v, said %q, %q", err, asked, pc.logs, pc.statuses)
	}

	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	pc, asked, err = unwrapNetworks(ctx, t, func(ctx context.Context) error {
		cancel()
		return unwrapPause(ctx)
	}, false, func(string, int) proc.ProcessResult { return proctest.Failed(unwrapHeld) })
	if !errors.Is(err, context.Canceled) || asked["qits-net"] != 1 || asked["qits_private"] != 0 ||
		strings.Join(pc.logs, "|") != found+"|  qits-net is not free yet: "+unwrapHeld {
		t.Errorf("while it waits: %v, asked %v, said %q", err, asked, pc.logs)
	}
}

// Every other sweep asks once, and counts only what went.
func TestUnwrapEverySweepCountsOnlyWhatItRemoved(t *testing.T) {
	for id, c := range map[string]struct {
		withVolumes, withDataVolumes bool
		list, remove                 string
		items                        []string
		note                         string
	}{
		"services":     {false, false, "docker service ls", "docker service rm ", []string{"qits-a", "qits-b"}, "1 removed, 1 not removed"},
		"containers":   {false, false, "docker ps", "docker rm -f ", []string{"qits-a", "qits-b"}, "1 removed, 1 not removed"},
		"volumes":      {true, false, "docker volume ls", "docker volume rm ", []string{"qits-a", "qits-b"}, "1 removed, 1 not removed"},
		"volumes-data": {false, true, "docker volume ls", "docker volume rm ", []string{"qits-a-data", "qits-b-data", "qits-maven-cache"}, "1 removed, 1 not removed, 1 kept"},
		"images":       {false, false, "docker images", "docker rmi ", []string{"qits/a:1", "qits/b:1"}, "1 removed, 1 not removed"},
	} {
		removals := 0
		runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
			line := strings.Join(argv, " ")
			switch {
			case strings.HasPrefix(line, c.list):
				return proctest.OK(c.items...)
			case strings.HasPrefix(line, c.remove):
				if removals++; removals == 1 {
					return proctest.Failed("it is in use")
				}
			}
			return proctest.OK()
		})
		pc := &recorder{}
		for _, phase := range newUnwrapPhases(testBoot(t, map[string]string{}, runner, nil), c.withVolumes, c.withDataVolumes, false).build() {
			if phase.ID == id {
				if err := phase.Action(context.Background(), pc); err != nil {
					t.Errorf("%s: %v", id, err)
				}
			}
		}
		if removals != 2 || strings.Join(pc.notes, "|") != c.note || unwrapCount(pc.logs, "!! 1 removed, 1 not removed") != 1 {
			t.Errorf("%s: %d removals, notes %q, said %q", id, removals, pc.notes, pc.logs)
		}
	}
}

// --- the swarm sweep ---------------------------------------------------------------------------

func unwrapRun(t *testing.T, runner proc.Runner, id string, pc engine.PhaseContext) error {
	t.Helper()
	b := testBoot(t, map[string]string{}, runner, nil)
	for _, phase := range newUnwrapPhases(b, false, false, false).build() {
		if phase.ID == id {
			return phase.Action(context.Background(), pc)
		}
	}
	t.Fatalf("no phase %s", id)
	return nil
}

// The seed is a stack, and this is how it goes.
func TestUnwrapTheSeedStackIsRemovedByName(t *testing.T) {
	runner := proctest.NewScripted(func([]string) proc.ProcessResult { return proctest.OK("Removing service") })

	if err := unwrapRun(t, runner, "stack-rm", &recorder{}); err != nil {
		t.Fatal(err)
	}
	if !unwrapContains(runner.Lines(), "docker stack rm qits") {
		t.Fatalf("lines: %v", runner.Lines())
	}
}

// A machine that never ran one answers "Nothing found in stack", and that is not a failure: the
// compose-down phase after it is exactly what such a machine needs.
func TestUnwrapAMachineWithNoStackIsWarnedAboutAndSweptOn(t *testing.T) {
	runner := proctest.NewScripted(func([]string) proc.ProcessResult {
		return proctest.Failed("Nothing found in stack: qits")
	})
	pc := &recorder{}

	if err := unwrapRun(t, runner, "stack-rm", pc); err != nil {
		t.Fatal(err)
	}
	var warnings []string
	for _, line := range pc.logs {
		if strings.HasPrefix(line, "!! ") {
			warnings = append(warnings, line)
		}
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "Nothing found in stack") {
		t.Fatalf("warnings: %v", warnings)
	}
}

// nodes-control's AGENT GOES FIRST (qits-5767), or it makes every service again. One that cannot be taken off
// stops the unwrap before anything is removed; a host nobody can ask does not.
func TestUnwrapTheAgentGoesBeforeAnyServiceAndStopsTheUnwrapWhenItStays(t *testing.T) {
	b := testBoot(t, map[string]string{}, nil, nil)
	if first := UnwrapPlan(b, false, false, false)[0].ID; first != "nodes-agent" {
		t.Errorf("first is %s", first)
	}
	const installed = nodeAgentInstalled
	control := func(url string) string { return `{"version":1,"url":"` + url + `","audience":"a"}` }
	domain := map[string]string{"QITS_DOMAIN": "qits-dev.eu"}
	for name, c := range map[string]struct {
		read      proc.ProcessResult
		uninstall int
		env       map[string]string
		ran       int
		says      []string // nil: it goes on
	}{
		"no agent, and no domain":    {proctest.OK(), 0, nil, 2, nil},
		"no agent, an image pull":    {proctest.OK("Unable to find image 'alpine:3' locally"), 0, nil, 2, nil},
		"ours":                       {proctest.OK("Pulling", installed, control(nodesWorldHome)), 0, domain, 3, nil},
		"ours, on the temporary way": {proctest.OK(installed, control(nodesWorldHome+":18091")), 0, domain, 3, nil},
		"it stays": {proctest.OK(installed, control(nodesWorldHome)), 1, domain, 3,
			[]string{"was not taken off", "its words", "sudo /usr/local/bin/nodes-agent uninstall"}},
		"a removal without an answer": {proctest.OK(installed, control(nodesWorldHome)), -1, domain, 3, []string{"was not taken off"}},
		"docker cannot start the check": {proc.ProcessResult{ExitCode: 125, Tail: []string{"pull access denied"}}, 0, domain, 1,
			[]string{"is not known", "pull access denied", "docker pull alpine:3", "docker save alpine:3", "Nothing was removed"}},
		"the check fails": {proctest.Failed("nsenter: permission denied"), 0, nil, 1, []string{"is not known", "nsenter"}},
		"the check hangs": {proc.ProcessResult{ExitCode: -1, TimedOut: true}, 0, nil, 1, []string{"is not known"}},
		"another platform's": {proctest.OK(installed, control("https://nodes.other.eu")), 0, domain, 1,
			[]string{"joined https://nodes.other.eu", nodesWorldHome, "Nothing was removed", "QITS_DOMAIN"}},
		"one like ours":        {proctest.OK(installed, control(nodesWorldHome+".other.eu")), 0, domain, 1, []string{"Nothing was removed"}},
		"an unknown one":       {proctest.OK(installed), 0, domain, 1, []string{"does not say of which platform"}},
		"no domain to compare": {proctest.OK(installed, control(nodesWorldHome)), 0, nil, 1, []string{"Set QITS_DOMAIN"}},
	} {
		runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
			line := strings.Join(argv, " ")
			switch {
			case strings.Contains(line, nodeAgentInstalled):
				return c.read
			case strings.HasSuffix(line, "nodes-agent uninstall sh"):
				return proc.ProcessResult{ExitCode: c.uninstall, Tail: []string{"its words"}}
			}
			return proctest.OK()
		})
		err := newUnwrapPhases(testBoot(t, c.env, runner, nil), false, false, false).nodesAgent().
			Action(context.Background(), &recorder{})
		if (c.says == nil) != (err == nil) || len(runner.Lines()) != c.ran {
			t.Errorf("%s: %v, ran %q", name, err, runner.Lines())
			continue
		}
		for _, word := range c.says {
			if !strings.Contains(err.Error(), word) {
				t.Errorf("%s: no %q in %v", name, word, err)
			}
		}
	}
	// A dry run touches nothing.
	runner := proctest.NewScripted(func([]string) proc.ProcessResult { return proctest.OK() })
	pc := &recorder{}
	if err := newUnwrapPhases(testBoot(t, map[string]string{}, runner, nil), false, false, true).nodesAgent().
		Action(context.Background(), pc); err != nil || len(runner.Lines()) != 0 || len(pc.logs) != 2 {
		t.Errorf("a dry run: %v, ran %v, said %v", err, runner.Lines(), pc.logs)
	}
}

// A MACHINE BOOTSTRAPPED BEFORE qits-5772 IS CLEANED UP TOO: the services of the old VPN and the container of a
// host-join that broke off go with the sweeps, and the VPN's program goes from the host, where a
// bootstrap put it.
func TestUnwrapTakesTheOldVPNOff(t *testing.T) {
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		line := strings.Join(argv, " ")
		switch {
		case strings.HasPrefix(line, "docker service ls --format"):
			return proctest.OK("prod-qits-network-access-goservice", "prod-qits-gateway", "prod-qits-public")
		case strings.HasPrefix(line, "docker ps") && strings.Contains(line, "label="+SeedTemporaryLabel):
			return proctest.OK("qits-bootstrap-host-join")
		case strings.Contains(line, unwrapOldVPNMark):
			return proctest.OK(unwrapOldVPNGone)
		}
		return proctest.OK()
	})
	for _, phase := range []string{"old-vpn", "services", "containers"} {
		if err := unwrapRun(t, runner, phase, &recorder{}); err != nil {
			t.Fatalf("%s: %v", phase, err)
		}
	}
	for _, want := range []string{"docker service rm prod-qits-network-access-goservice", "docker service rm prod-qits-gateway",
		"docker service rm prod-qits-public", "docker rm -f qits-bootstrap-host-join"} {
		if !unwrapContains(runner.Lines(), want) {
			t.Errorf("no %q in %v", want, runner.Lines())
		}
	}

	// No mark is no VPN of ours, and a removal that fails is a warning.
	if _, skipped := engine.IsSkip(unwrapRun(t, proctest.NewScripted(func([]string) proc.ProcessResult { return proctest.OK() }),
		"old-vpn", &recorder{})); !skipped {
		t.Error("it did not stand aside")
	}
	pc := &recorder{}
	if err := unwrapRun(t, proctest.NewScripted(func([]string) proc.ProcessResult { return proctest.Failed("no systemd") }), "old-vpn", pc); err != nil ||
		len(pc.logs) != 1 || !strings.Contains(pc.logs[0], "no systemd") {
		t.Errorf("%v, said %q", err, pc.logs)
	}
	// A dry run asks for nothing.
	dry := proctest.NewScripted(func([]string) proc.ProcessResult { return proctest.OK() })
	if err := newUnwrapPhases(testBoot(t, map[string]string{}, dry, nil), false, false, true).oldVPN().
		Action(context.Background(), &recorder{}); err != nil || len(dry.Lines()) != 0 {
		t.Errorf("a dry run: %v, ran %v", err, dry.Lines())
	}
}

// THE SCRIPT ITSELF, run for real on a copy of the host's directories with a systemctl that takes notes: without the
// mark, a tunnel that somebody set up by hand stays as it is.
func TestUnwrapLeavesATunnelThatNoBootstrapMade(t *testing.T) {
	for _, marked := range []bool{false, true} {
		root := t.TempDir()
		write := func(path, text string, mode os.FileMode) {
			t.Helper()
			file := filepath.Join(root, path)
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte(text), mode); err != nil {
				t.Fatal(err)
			}
		}
		calls := filepath.Join(root, "calls")
		write("bin/systemctl", "#!/bin/sh\necho \"$*\" >> '"+calls+"'\n", 0o755)
		files := []string{"/etc/systemd/system/qits-node-tunnel.service", "/usr/local/bin/qits-node-tunnel",
			"/etc/qits/node-tunnel/private.key", "/etc/qits/node-tunnel/tunnel.json"}
		if marked {
			files = append(files, unwrapOldVPNMark)
		}
		for _, file := range files {
			write(file, "x", 0o644)
		}
		argv, err := unwrapOldVPNRemove()
		if err != nil {
			t.Fatal(err)
		}
		words := slices.Clone(argv[slices.Index(argv, "sh"):])
		words[2] = strings.NewReplacer("/etc/", root+"/etc/", "/usr/", root+"/usr/").Replace(words[2])
		cmd := exec.Command(words[0], words[1:]...)
		cmd.Env = []string{"PATH=" + filepath.Join(root, "bin") + ":" + os.Getenv("PATH")}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		asked, _ := os.ReadFile(calls)
		for _, file := range files {
			if _, err := os.Stat(filepath.Join(root, file)); (err == nil) == marked {
				t.Errorf("marked %v: %s is there: %v", marked, file, err == nil)
			}
		}
		if (len(asked) > 0) != marked || strings.Contains(string(out), unwrapOldVPNGone) != marked {
			t.Errorf("marked %v: systemctl was asked %q, and it said %q", marked, asked, out)
		}
	}
}

// What nodes-control runs is swept by its label and by the application's, services and containers.
func TestUnwrapSweepsWhatNodesControlRuns(t *testing.T) {
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		line := strings.Join(argv, " ")
		switch {
		case strings.HasPrefix(line, "docker service ls") && strings.Contains(line, "label=qits.platform.deployments.application"):
			return proctest.OK("prod-nodes-control")
		case strings.HasPrefix(line, "docker service ls") && strings.Contains(line, "label=qits.nodes.id"):
			return proctest.OK("theirs")
		case strings.HasPrefix(line, "docker ps") && strings.Contains(line, "label=qits.nodes.id"):
			return proctest.OK("a-container")
		}
		return proctest.OK()
	})
	for _, phase := range []string{"services", "containers"} {
		if err := unwrapRun(t, runner, phase, &recorder{}); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{"docker service rm prod-nodes-control", "docker service rm theirs", "docker rm -f a-container"} {
		if !unwrapContains(runner.Lines(), want) {
			t.Errorf("no %q in %v", want, runner.Lines())
		}
	}
}

// Services before containers, and by their own vocabulary: removing a task's container removes
// nothing, because swarm starts another one.
func TestUnwrapEveryQitsServiceIsSweptByLabelAndByName(t *testing.T) {
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		line := strings.Join(argv, " ")
		switch {
		case strings.Contains(line, "label=qits.platform.deployments.app-name"):
			return proctest.OK("qits-pd-prod-qits-ci-a1b2c3d4")
		case strings.Contains(line, "label=com.docker.stack.namespace=qits"):
			return proctest.OK("qits_prod-qits-events")
		case strings.Contains(line, "service ls --format"):
			// The name sweep sees the label ones again, plus one no label caught.
			return proctest.OK("qits-pd-prod-qits-ci-a1b2c3d4", "qits_prod-qits-events",
				"qits_qits-idp", "somebody-elses-service")
		}
		return proctest.OK()
	})

	if err := unwrapRun(t, runner, "services", &recorder{}); err != nil {
		t.Fatal(err)
	}
	lines := runner.Lines()
	for _, want := range []string{"docker service rm qits-pd-prod-qits-ci-a1b2c3d4",
		"docker service rm qits_prod-qits-events", "docker service rm qits_qits-idp"} {
		if !unwrapContains(lines, want) {
			t.Errorf("no %q in %v", want, lines)
		}
	}
	// Found by two sweeps, removed once — and somebody else's service is not this platform's.
	removals := 0
	for _, line := range lines {
		if strings.HasPrefix(line, "docker service rm") {
			removals++
		}
		if strings.Contains(line, "somebody-elses-service") {
			t.Errorf("somebody else's service was touched: %s", line)
		}
	}
	if removals != 3 {
		t.Errorf("%d removals, want 3: %v", removals, lines)
	}
}

// A daemon in no swarm answers nothing, which is a machine with no services to remove.
func TestUnwrapADaemonWithNoServicesSkipsTheSweep(t *testing.T) {
	runner := proctest.NewScripted(func([]string) proc.ProcessResult {
		return proctest.Failed("This node is not a swarm manager")
	})

	err := unwrapRun(t, runner, "services", &recorder{})
	if _, skipped := engine.IsSkip(err); !skipped {
		t.Fatalf("want a skip, got %v", err)
	}
	for _, line := range runner.Lines() {
		if strings.HasPrefix(line, "docker service rm") {
			t.Errorf("removed: %s", line)
		}
	}
}

// The three name shapes a machine can be carrying, and the stack's own prefix among them.
func TestUnwrapEveryShapeThisPlatformNamesThingsWithIsSwept(t *testing.T) {
	cases := map[string]bool{
		"qits-pd-qits-idp-f325ef80": true,
		"prod-qits-ci":              true,
		"qits_prod-qits-events":     true,
		"postgres":                  false,
	}
	for name, want := range cases {
		if got := unwrapIsPlatformName(name); got != want {
			t.Errorf("unwrapIsPlatformName(%q) = %v, want %v", name, got, want)
		}
	}
}

// The sweep knows the registry's public name too: every image a bootstrap tags is under it.
func TestUnwrapTheImageSweepRecognisesThePublicRegistryName(t *testing.T) {
	cases := map[string]bool{
		"registry.qits.qits-dev.eu/qits/qits-edge:1":                true,
		"registry.qits.wohlben.eu/qits/build-images/ci-slot:latest": true,
		"registry.example.com/qits/x:1":                             false,
		"docker.io/library/alpine:3":                                false,
		"registry.qits.":                                            false,
	}
	for ref, want := range cases {
		if got := unwrapIsPublicRegistryRef(ref); got != want {
			t.Errorf("unwrapIsPublicRegistryRef(%q) = %v, want %v", ref, got, want)
		}
	}
}

func unwrapContains(lines []string, want string) bool {
	for _, line := range lines {
		if line == want {
			return true
		}
	}
	return false
}

// THE PLAN PARITY, for unwrap: the Go plan lists exactly the phase ids, in order, that the Java
// UnwrapPhases.build() lists for the same flags. testdata/plan-unwrap*.golden are the Java plans,
// printed by compiling qits-bootstrap-cli at c5916e0 with javac (see bootstrap_plan_test.go).
func TestUnwrapPlanParityWithTheJavaPlan(t *testing.T) {
	cases := []struct {
		golden                       string
		withVolumes, withDataVolumes bool
	}{
		{"plan-unwrap", false, false},
		{"plan-unwrap-with-volumes", true, false},
		{"plan-unwrap-with-data-volumes", false, true},
	}
	for _, c := range cases {
		t.Run(c.golden, func(t *testing.T) {
			b := testBoot(t, map[string]string{}, nil, nil)
			planGoldenCompare(t, c.golden, UnwrapPlan(b, c.withVolumes, c.withDataVolumes, false))
		})
	}
}

// planGoldenCompare holds a plan's ids to testdata/<golden>.golden, one id per line.
func planGoldenCompare(t *testing.T, golden string, plan []engine.Phase) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", golden+".golden"))
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	got := make([]string, len(plan))
	for i, phase := range plan {
		got[i] = phase.ID
	}
	if os.Getenv("QITS_GOLDEN_UPDATE") != "" {
		if err := os.WriteFile(filepath.Join("testdata", golden+".golden"), []byte(strings.Join(got, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("the Go plan differs from the Java one\n--- java (%d)\n%s\n--- go (%d)\n%s",
			len(want), strings.Join(want, "\n"), len(got), strings.Join(got, "\n"))
	}
}
