package phases

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// THIS HOST'S WAY INTO qits-private (qits-5772), in the world of pipeline_nodes_test.go. The answers have the
// shape of nodes-control's golden masters (listShares, putShare, putShareUse, getDeviceEntrance).

const nodesWorldSubnet = "10.231.0.0/20"

// nodesWorldNetwork is what nodes-control keeps of the network.
type nodesWorldNetwork struct {
	shared       string // the share's network, "" without a share
	subnet       string
	ports        string
	dns          string
	shareState   string
	useSetting   string
	useState     string
	trial        int
	failing      int // so many trials fail
	entrance     string
	entranceLost string // why nodes-control switched the entrance off itself, "" when a person did
	known        bool   // nodes-control has keys of this host
	noRoute      bool   // the agent makes no routes
	silent       bool   // the agent reports nothing
	asked        []string
	later        map[string][]api.Response // refusals before the door takes the change
	oldVPN       bool                      // the tunnel of before brings the host to the registry
	lostProbes   int                       // so many probes of the registry get no answer
	noServices   bool                      // Docker does not list its services
	skipped      []string
}

// home is whether this host reaches nodes-control at its own name.
func (w *nodesWorld) home() bool {
	return w.named && (w.oldVPN || w.useSetting == "on" && w.useState == "on")
}

func (w *nodesWorld) shares() string {
	if w.shared == "" {
		return `{"shares":[]}`
	}
	node, check, uses := `{"id":"`+rerunTarget+`","target":"host"}`, "null", ""
	if w.shareState == "working" {
		check = `"10.231.0.5:443"`
	}
	if w.useSetting != "" {
		problem := "null"
		if w.useState == "failed" {
			problem = `"no connection to 10.231.0.5:443"`
		}
		uses = `{"node":` + node + `,"setting":"` + w.useSetting + `","trial":"trial-` + strconv.Itoa(w.trial) +
			`","seconds":600,"state":"` + w.useState + `","problem":` + problem + `}`
	}
	return `{"shares":[{"node":{"id":"other","target":"other"},"network":"theirs","subnet":"10.9.0.0/24","ports":[443],` +
		`"dns":null,"state":"working","check":"10.9.0.2:443","problem":null,"uses":[],"conflicts":[]},{"node":` + node +
		`,"network":"` + w.shared + `","subnet":"` + w.subnet + `","ports":[` + w.ports + `],"dns":` + w.dns +
		`,"state":"` + w.shareState + `","check":` + check + `,"problem":null,"uses":[` + uses + `],"conflicts":[]}]}`
}

// joinedAnew is what nodes-control does when a machine joins with other keys than the node had (its internal/nodes,
// join and loseEntrance): it deletes the trials with it, an `on` counts for nothing until the agent reports, and an
// entrance at it goes off, with the reason.
func (w *nodesWorld) joinedAnew() {
	if w.known {
		if w.useSetting == "trial" {
			w.useSetting = ""
		}
		w.useState = ""
		if w.shared != "" {
			w.shareState = "waiting"
		}
		if w.entrance == rerunTarget {
			w.entrance = ""
			w.entranceLost = lostEntrance("host", "joined again with new keys")
		}
	}
	w.known = true
}

// lostEntrance is nodes-control's text (whyLost).
func lostEntrance(target, what string) string {
	return "the entrance is off since 2026-12-30T06:00:00Z, because " + target + " " + what +
		". The configs of before do not work any more: set the entrance again, then every device needs a new one"
}

// unwrap is the machine after `unwrap` with its volumes kept: the agent and its keys are gone, and so is every
// service. nodes-control's database, the deployer's and the state file are as they were.
func (w *nodesWorld) unwrap() {
	w.agentURL, w.agentUp, w.hostsLine, w.forward, w.started = "", false, false, false, false
	delete(w.services, nodesWorldAlias)
	for _, application := range nodesWorldTaken {
		w.homes[application], w.stale[application] = "docker", true
		if application != "nodes-control" {
			w.services[nodesWorldService(application)] = map[string]string{}
		}
	}
	w.changes, w.logs, w.skipped = nil, nil, nil
}

func (w *nodesWorld) serveNetwork(nodes func(call, path string, answer func() api.Response)) {
	body := func(call string) api.Node {
		return api.Parse(w.http.Bodies[call+" "+nodesWorldAPI+w.asked[len(w.asked)-1]])
	}
	put := func(path string, answer func(body api.Node) api.Response) {
		nodes("PUT", path, func() api.Response {
			if later := w.later[path]; len(later) > 0 {
				w.later[path] = later[1:]
				return later[0]
			}
			w.asked = append(w.asked, path)
			return answer(body("PUT"))
		})
	}
	ok := func(body string) api.Response { return api.Response{Status: 200, Body: body} }
	nodes("GET", "/api/shares", func() api.Response {
		said := w.shares()
		// The agent reports a moment after it was told.
		if w.agentUp && w.reaches() && !w.silent {
			switch {
			case w.shareState == "waiting":
				w.shareState = "working"
			case w.useSetting == "on" && w.useState == "": // this machine knows no trial that has passed
				w.useState = "expired"
			case w.useSetting == "trial" && w.useState == "waiting":
				w.useState = "passed"
				if w.failing > 0 {
					w.failing--
					w.useState = "failed"
				}
			case w.useSetting == "on" && w.useState == "waiting":
				w.useState = "on"
			}
		}
		return ok(said)
	})
	put("/api/nodes/"+rerunTarget+"/share", func(asked api.Node) api.Response {
		if !w.change("share", func() {
			w.shared, w.subnet = api.Text(asked, "network"), api.Text(asked, "subnet")
			w.dns, w.shareState = `"`+api.Text(asked, "dns")+`"`, "waiting"
			var ports []string
			for _, port := range asked.Path("ports").Elements() {
				if !port.IsInt() {
					w.t.Errorf("a port is no number: %s", port)
				}
				ports = append(ports, port.AsText())
			}
			w.ports = strings.Join(ports, ",")
		}) {
			return api.Response{}
		}
		return ok("{}")
	})
	put("/api/nodes/"+rerunTarget+"/shares/"+rerunTarget, func(asked api.Node) api.Response {
		if w.shareState != "working" {
			w.t.Error("a use of a share that does not work")
		}
		what, do := "try", func() { w.trial++; w.useSetting, w.useState = "trial", "waiting" }
		if api.Text(asked, "state") == "on" {
			if w.useState != "passed" || api.Text(asked, "id") != "trial-"+strconv.Itoa(w.trial) {
				return api.Response{Status: 409, Body: `{"code":"no-passed-trial","message":"no trial has passed"}`}
			}
			what, do = "keep", func() { w.useSetting, w.useState = "on", "waiting" }
		} else if asked.Path("seconds").AsInt(0) != 600 {
			w.t.Errorf("a trial of %s", asked.Path("seconds"))
		}
		if !w.change(what, do) {
			return api.Response{}
		}
		return ok("{}")
	})
	entrance := func() string {
		if w.entrance == "" {
			problem := "null"
			if w.entranceLost != "" {
				problem = `"` + w.entranceLost + `"`
			}
			return `{"node":null,"endpoint":null,"publicKey":null,"problem":` + problem + `}`
		}
		return `{"node":{"id":"` + w.entrance + `","target":"` + w.entrance + `"},"endpoint":"203.0.113.7:51820","publicKey":"key","problem":null}`
	}
	nodes("GET", "/api/device-entrance", func() api.Response { return ok(entrance()) })
	put("/api/device-entrance", func(asked api.Node) api.Response {
		if !w.change("let devices in", func() { w.entrance, w.entranceLost = api.Text(asked, "node"), "" }) {
			return api.Response{}
		}
		return ok(entrance())
	})
}

func refused(code string) api.Response {
	return api.Response{Status: 409, Body: `{"code":"` + code + `","message":"it says ` + code + `"}`}
}

// readyForNetwork is the world right before network-share.
func readyForNetwork(t *testing.T) *nodesWorld {
	w := newNodesWorld(t)
	w.must("nodes-control", "node-agent", "nodes-takeover")
	w.changes = nil
	return w
}

// What the agent reports late is waited for. What a person set stays: more ports, another DNS, and the share of
// another network, which stops the run.
func TestNetworkShareKeepsWhatAPersonSet(t *testing.T) {
	door := "/api/nodes/" + rerunTarget + "/share"
	w := readyForNetwork(t)
	w.later = map[string][]api.Response{door: {{Status: 503, Body: "starting"}, refused("no-manager"), refused("no-such-network")}}
	w.must("network-share", "network-share")
	if !slices.Equal(w.changes, []string{"share"}) || w.shared != PrivateNetwork || w.subnet != nodesWorldSubnet ||
		w.ports != "443" || w.dns != `"prod-qits-dns:5300"` {
		t.Errorf("changes %v, the share %+v", w.changes, w.nodesWorldNetwork)
	}

	w.changes, w.ports, w.dns = nil, "22,443", `"theirs:53"`
	w.must("network-share")
	if len(w.changes) != 0 {
		t.Errorf("changes %v", w.changes)
	}
	w.ports, w.dns = "22", "null"
	w.must("network-share")
	if w.ports != "22,443" || w.dns != `"prod-qits-dns:5300"` {
		t.Errorf("ports %s, dns %s", w.ports, w.dns)
	}
	// The network was made anew.
	w.changes, w.subnet = nil, "10.99.0.0/20"
	w.must("network-share")
	if w.subnet != nodesWorldSubnet {
		t.Errorf("subnet %s", w.subnet)
	}

	w.changes, w.shared = nil, "theirs"
	nodesWorldFails(t, w.run("network-share"), "shares the network theirs already", "qits nodes shares remove --node host")
	if len(w.changes) != 0 {
		t.Errorf("changes %v", w.changes)
	}

	w = readyForNetwork(t)
	w.later = map[string][]api.Response{door: {refused("subnet-conflict")}}
	nodesWorldFails(t, w.run("network-share"), "it says subnet-conflict")
}

// A trial that failed is tried again, a few times, and one that nodes-control began by itself is confirmed.
func TestNetworkUseTriesAgainAndGivesUp(t *testing.T) {
	w := readyForNetwork(t)
	w.failing = 2
	w.must("network-share", "network-use")
	if want := []string{"share", "try", "try", "try", "keep"}; !slices.Equal(w.changes, want) {
		t.Errorf("changes %v", w.changes)
	}

	w = readyForNetwork(t)
	w.failing = 3
	nodesWorldFails(t, w.run("network-share", "network-use"), "3 trials", "no connection to 10.231.0.5:443", "nodes-agent status")
	if w.useSetting == "on" {
		t.Error("it is on")
	}

	w = readyForNetwork(t)
	w.must("network-share")
	w.useSetting, w.useState, w.changes = "trial", "waiting", nil
	w.must("network-use")
	if !slices.Equal(w.changes, []string{"keep"}) {
		t.Errorf("changes %v", w.changes)
	}
}

// The entrance is opened once: what an admin decides after that stays. Without a public address the bootstrap
// goes on and says what to do.
func TestDeviceEntranceIsOpenedOnce(t *testing.T) {
	w := readyForNetwork(t)
	w.must("network-share", "network-use", "device-entrance")
	w.entrance, w.changes = "", nil
	w.must("device-entrance")
	if len(w.changes) != 0 || w.entrance != "" {
		t.Errorf("changes %v", w.changes)
	}

	// Closed since a bootstrap of the first release, which recorded 1 and no id.
	if err := os.WriteFile(filepath.Join(w.temp, platform.BootstrapStateFileName),
		[]byte(platform.BootstrapDeviceEntranceKey+"=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.must("device-entrance")
	if len(w.changes) != 0 || w.entrance != "" {
		t.Errorf("changes %v", w.changes)
	}

	w = readyForNetwork(t)
	w.entrance = "elsewhere"
	w.must("device-entrance")
	if len(w.changes) != 0 || w.entrance != "elsewhere" {
		t.Errorf("changes %v", w.changes)
	}

	w = readyForNetwork(t)
	w.later = map[string][]api.Response{"/api/device-entrance": {{Status: 404, Body: `{"code":"unknown-node","message":"gone"}`}}}
	w.must("device-entrance")
	if !slices.ContainsFunc(w.logs, func(line string) bool {
		return strings.HasPrefix(line, "!! ") && strings.Contains(line, "qits nodes address --node host")
	}) {
		t.Errorf("no warning in %q", w.logs)
	}
	raw, _ := os.ReadFile(filepath.Join(w.temp, platform.BootstrapStateFileName))
	if strings.Contains(string(raw), platform.BootstrapDeviceEntranceKey) {
		t.Error("recorded as opened")
	}
	w.must("device-entrance") // the next run opens it
	if w.entrance != rerunTarget {
		t.Errorf("entrance %q", w.entrance)
	}
}

// UNWRAP AND A NEW BOOTSTRAP OVER THE KEPT VOLUMES: the host joins with new keys, nodes-control switches the
// entrance off, and the run opens it again, also when it was broken off in between.
func TestDeviceEntranceIsOpenedAgainWhenTheHostJoinedAnew(t *testing.T) {
	unwrapped := func(t *testing.T) *nodesWorld {
		w := newNodesWorld(t)
		w.must(nodesWorldPhases...)
		w.unwrap()
		return w
	}
	w := unwrapped(t)
	w.must(nodesWorldPhases...)
	w.finished()
	if !slices.Contains(w.changes, "let devices in") || !strings.Contains(strings.Join(w.logs, "\n"), "every device needs a new config") {
		t.Errorf("changes %v, said %q", w.changes, w.logs)
	}
	w.changes = nil
	w.must(nodesWorldPhases...)
	if len(w.changes) != 0 {
		t.Errorf("a rerun changed %v", w.changes)
	}

	nodesWorldBreaks(t, unwrapped, len(unwrappedChanges))

	// A kill right after reopening still tells the operator on the next run that every device needs a new config,
	// and a subsequent rerun skips cleanly without repeating it.
	reopenAt := slices.Index(unwrappedChanges, "let devices in") + 1
	w = unwrapped(t)
	w.breakAt, w.done = reopenAt, true
	if err := w.run(nodesWorldPhases...); err == nil {
		t.Fatal("expected the run broken right after reopening to fail")
	}
	w.breakAt, w.logs, w.skipped = 0, nil, nil
	w.must(nodesWorldPhases...)
	w.finished()
	if len(w.skipped) != 0 || !strings.Contains(strings.Join(w.logs, "\n"), "every device needs a new config") {
		t.Errorf("skipped %q, said %q", w.skipped, w.logs)
	}
	w.changes, w.logs, w.skipped = nil, nil, nil
	w.must(nodesWorldPhases...)
	if len(w.changes) != 0 || len(w.skipped) != 1 || strings.Contains(strings.Join(w.logs, "\n"), "every device needs a new config") {
		t.Errorf("rerun changes %v, skipped %q, said %q", w.changes, w.skipped, w.logs)
	}

	// If an admin switches the entrance off after such a kill, the next run respects the admin and does not reopen it.
	w = unwrapped(t)
	w.breakAt, w.done = reopenAt, true
	if err := w.run(nodesWorldPhases...); err == nil {
		t.Fatal("expected the run broken right after reopening to fail")
	}
	w.breakAt, w.entrance, w.changes, w.logs, w.skipped = 0, "", nil, nil, nil
	w.must(nodesWorldPhases...)
	if w.entrance != "" || slices.Contains(w.changes, "let devices in") || len(w.skipped) != 1 ||
		!strings.Contains(w.skipped[0], "its admins decide") {
		t.Errorf("entrance %q, changes %v, skipped %q", w.entrance, w.changes, w.skipped)
	}

	// The state file of the first release of this phase.
	w = unwrapped(t)
	recorded := platform.NewBootstrapState(filepath.Join(w.temp, platform.BootstrapStateFileName))
	if err := recorded.Read(); err != nil {
		t.Fatal(err)
	}
	recorded.Put(platform.BootstrapDeviceEntranceKey, "1")
	if err := recorded.Write(); err != nil {
		t.Fatal(err)
	}
	w.must(nodesWorldPhases...)
	w.finished()
}

// unwrappedChanges is what a bootstrap changes on a machine that was unwrapped.
var unwrappedChanges = []string{"create the service", "create the way", "start the way", "write the line",
	"join at https://nodes.qits-dev.eu:18091", "move nodes-control", "move qits-oci-postgresql-private",
	"move qits-deployments-goservice", "try", "keep", "let devices in", "remove the line", "join at https://nodes.qits-dev.eu",
	"remove the way"}

// WHAT AN ADMIN DECIDED STAYS, also over an unwrap: switched off, or moved to another node, whatever became of
// that one. The run says so, with nodes-control's reason.
func TestDeviceEntranceThatAnAdminDecidedStays(t *testing.T) {
	for name, c := range map[string]struct{ entrance, lost, says string }{
		"switched off":                      {"", "", "its admins decide"},
		"at another node":                   {"elsewhere", "", "its admins decide"},
		"at another node that joined anew":  {"", lostEntrance("elsewhere", "joined again with new keys"), "because elsewhere joined again"},
		"at one with the name's beginning":  {"", lostEntrance("host-2", "was removed from the network"), "because host-2 was removed"},
		"for a reason not understood, says": {"", "off for now", "off for now. That is done with `qits devices entrance set --node host`"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newNodesWorld(t)
			w.must(nodesWorldPhases...)
			w.entrance, w.entranceLost = c.entrance, c.lost
			w.unwrap()
			w.must(nodesWorldPhases...)
			if w.entrance != c.entrance || slices.Contains(w.changes, "let devices in") {
				t.Errorf("the entrance is at %q, changes %v", w.entrance, w.changes)
			}
			if len(w.skipped) != 1 || !strings.Contains(w.skipped[0], c.says) {
				t.Errorf("skipped %q", w.skipped)
			}
		})
	}
}

// Another node than the one that a bootstrap opened it for, as after a start over with the data deleted: no
// admin has decided about that one.
func TestDeviceEntranceOfANewNodeIsOpened(t *testing.T) {
	w := readyForNetwork(t)
	if err := os.WriteFile(filepath.Join(w.temp, platform.BootstrapStateFileName),
		[]byte(platform.BootstrapDeviceEntranceKey+"=another-id\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.must("network-share", "network-use", "device-entrance")
	if w.entrance != rerunTarget {
		t.Errorf("entrance %q, skipped %q", w.entrance, w.skipped)
	}
}

// `on` at nodes-control is not enough: the agent has to have reported it, and this host has to have the route.
// nodes-control keeps the last report of an agent that `nodes-agent use off` cut off from it.
func TestNetworkUseIsDoneOnlyWithTheAgentAndTheRoute(t *testing.T) {
	w := readyForNetwork(t)
	w.must("network-share", "network-use")
	w.changes, w.useState, w.silent = nil, "waiting", true
	nodesWorldFails(t, w.run("network-use"), "it is on, and the agent says: waiting", "nodes-agent status")
	w.silent = false
	w.must("network-use")

	w.noRoute = true
	err := w.run("network-use")
	nodesWorldFails(t, err, "this host has no route to 10.231.0.0/20 over nodes0", "dev eth0",
		"nodes-agent use off", "rerun the whole bootstrap")
	if strings.Contains(err.Error(), "over nodes0: cache") {
		t.Errorf("failure text ended in cache: %v", err)
	}
	if len(w.changes) != 0 {
		t.Errorf("changes %v", w.changes)
	}
	w.noRoute = false
	w.must("network-use")
}

// A PLATFORM OF BEFORE: its VPN brings the host to the registry, and a rerun changes nothing of the network.
// Where it does not any more, the new way is made beside it.
func TestTheOldVPNStaysAsItIs(t *testing.T) {
	old := func() *nodesWorld {
		w := readyForNetwork(t)
		w.oldVPN = true
		w.services["prod-qits-network-access-goservice"] = map[string]string{}
		w.services["prod-qits-artifacts-goservice"] = map[string]string{}
		return w
	}
	w := old()
	w.must("network-share", "network-use", "device-entrance", "registry-reached", "node-agent-home")
	if len(w.skipped) != 3 || w.shared != "" || w.entrance != "" {
		t.Errorf("skipped %q, shared %q, entrance %q", w.skipped, w.shared, w.entrance)
	}
	w.finished()

	// One lost answer of the registry, or none from Docker, is not the end of the VPN.
	w = old()
	w.lostProbes = 2
	w.must("network-share", "network-use", "device-entrance")
	if len(w.skipped) != 3 || len(w.changes) != 0 {
		t.Errorf("skipped %q, changes %v", w.skipped, w.changes)
	}
	for _, phase := range []string{"network-share", "network-use", "device-entrance"} {
		w = old()
		w.noServices = true
		nodesWorldFails(t, w.run(phase), "asking Docker for its services failed")
		if len(w.changes) != 0 {
			t.Errorf("changes %v", w.changes)
		}
	}

	w = old()
	w.oldVPN = false
	w.must("network-share", "network-use", "device-entrance", "registry-reached")
	if want := []string{"share", "try", "keep"}; !slices.Equal(w.changes, want) {
		t.Errorf("changes %v", w.changes)
	}
	// The registry answers over the new way now, and nothing credits the VPN with that.
	w.changes, w.skipped = nil, nil
	w.must("network-share", "network-use")
	if len(w.changes) != 0 || len(w.skipped) != 0 {
		t.Errorf("changes %v, skipped %q", w.changes, w.skipped)
	}
	// A run that broke off in the trial: the registry answers over its routes, and they end unless it is confirmed.
	w.oldVPN, w.useSetting, w.useState = true, "trial", "passed"
	w.must("network-share", "network-use")
	if !slices.Equal(w.changes, []string{"keep"}) || len(w.skipped) != 0 {
		t.Errorf("changes %v, skipped %q", w.changes, w.skipped)
	}
	// A use that has ended, or stands back, carries nothing: that is the VPN.
	for _, state := range networkUseEnded {
		w.changes, w.skipped, w.useState = nil, nil, state
		w.must("network-share", "network-use")
		if len(w.changes) != 0 || len(w.skipped) != 2 || !strings.Contains(w.skipped[0], "old VPN") {
			t.Errorf("%s: changes %v, skipped %q", state, w.changes, w.skipped)
		}
	}
}

// Without a target of this installation there is no node, and nothing to do.
func TestTheNetworkPhasesStandAsideWithoutATarget(t *testing.T) {
	b := testBoot(t, map[string]string{"QITS_DOMAIN": "qits-dev.eu"}, proctest.NewScripted(nil), nil)
	p := newPipelinePhases(b)
	for _, phase := range []engine.Phase{p.networkShare(), p.networkUse(), p.deviceEntrance(), p.registryReached()} {
		if _, skipped := engine.IsSkip(phase.Action(t.Context(), &recorder{})); !skipped {
			t.Errorf("%s ran", phase.ID)
		}
	}
}

// A registry that the host does not reach ends the run with where to look.
func TestRegistryReachedSaysWhereToLook(t *testing.T) {
	w := readyForNetwork(t)
	nodesWorldFails(t, w.run("registry-reached"), "registry.qits.qits-dev.eu", "getent hosts", "nodes-agent status")
}

// The probe asks as the host's docker daemon does: the host's resolver, its routes, and the platform's CA beside
// the public roots.
func TestTheRegistryProbeRunsInTheHostsNetwork(t *testing.T) {
	plain, err := networkRegistryProbe("registry.qits.qits-dev.eu", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(plain, " "); got != "docker run --rm --network host curlimages/curl -s -o /dev/null -w "+
		"%{http_code} --connect-timeout 5 --max-time 20 https://registry.qits.qits-dev.eu/v2/" {
		t.Error(got)
	}
	anchored, err := networkRegistryProbe("registry.qits.qits-dev.eu", "PEM")
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"--network host", api.AnchorsEnv + "=PEM", "--entrypoint sh", "--cacert '/tmp/qits-ca.pem'"} {
		if !strings.Contains(strings.ReplaceAll(strings.Join(anchored, " "), "--cacert /tmp/qits-ca.pem", "--cacert '/tmp/qits-ca.pem'"), word) {
			t.Errorf("no %s in %q", word, anchored)
		}
	}
}
