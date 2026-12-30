package phases

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// THE PHASES THAT PUT nodes-control FIRST (qits-5767), run in the plan's order against a small world: a
// docker, a host with an /etc/hosts and an agent, nodes-control and the deployer's homes. The world
// keeps its state between runs, so a run can be broken off anywhere and followed by another.

const (
	nodesWorldAlias  = "prod-nodes-control"
	nodesWorldHome   = "https://nodes.qits-dev.eu"
	nodesWorldAPI    = "http://prod-nodes-control:8080/nodes"
	nodesWorldPd     = "http://prod-qits-deployments-goservice:8080/deployments"
	nodesWorldDB     = "d0d0d0d0d0d0d0d0"
	nodesWorldStream = "e1e1e1e1e1e1e1e1"
	nodesWorldClient = "client-secret-of-nodes"
)

var nodesWorldPhases = []string{"nodes-control", "node-agent", "nodes-takeover", "network-share", "network-use",
	"device-entrance", "registry-reached", "node-agent-home", "nodes-homes"}

var nodesWorldTaken = []string{"nodes-control", "qits-oci-postgresql-private", "qits-deployments-goservice"}

type nodesWorld struct {
	t    *testing.T
	temp string

	// Docker.
	services map[string]map[string]string // by name, its labels
	forward  bool
	started  bool
	oldName  bool   // nodes-control runs with the database name of before (qits-5902)
	joining  string // the address of the join container, "" without one

	// The host.
	hostsLine bool
	agentURL  string
	agentUp   bool

	// What stands around it.
	named      bool // the zone has nodes.<domain>, which this host reaches once it uses its share
	healthy    bool
	homes      map[string]string // by application
	problems   map[string]string
	refusals   []api.Response // of the next moves
	joinSays   []proc.ProcessResult
	lost       map[string]string // id: name, of services that nodes-control wants and Docker lacks
	endingFor  int               // so many polls show them as ending
	ending     bool
	foreignRow string          // one more service row
	noAgent    bool            // the agent never manages the swarm
	connected  bool            // the agent holds its connection, whatever /etc/hosts says
	stale      map[string]bool // the deployer lists the application as nodes-control's from an earlier life, under the name it was deployed with
	gone       bool            // nodes-control has nobody to ask, and removes an entry at once
	forgotten  int             // so many moves are answered with 202 and forgotten
	noRegistry bool            // the deployer's database is not there
	noToken    *api.Response   // what nodes-control answers instead of a join token

	nodesWorldNetwork

	// changes is every command and call that changed something.
	changes []string
	// breakAt breaks the run off at that change, 0 never; done says whether the change still happened.
	breakAt int
	done    bool
	cancel  context.CancelFunc
	dead    bool

	tokens   int
	registry *testDatabase
	runner   *proctest.Scripted
	http     *apitest.Canned
	logs     []string
}

func newNodesWorld(t *testing.T) *nodesWorld {
	w := &nodesWorld{t: t, temp: t.TempDir(), services: map[string]map[string]string{
		"qits_prod-qits-deployments-goservice":  {},
		"qits_prod-qits-oci-postgresql-private": {}},
		homes: map[string]string{}, problems: map[string]string{}, lost: map[string]string{}, stale: map[string]bool{},
		healthy: true, named: true, registry: &testDatabase{}}
	for _, application := range nodesWorldTaken {
		w.homes[application] = "docker"
	}
	program := filepath.Join(w.temp, ".qits-bootstrap", "nodes-agent", rerunSeedVersion, "nodes-agent-linux-"+runtime.GOARCH)
	if err := os.MkdirAll(filepath.Dir(program), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(program, []byte("the agent"), 0o755); err != nil {
		t.Fatal(err)
	}
	return w
}

// newNodesRecovery is a machine that was set up again over kept volumes: the deployer still lists the three
// as nodes-control's, and nodes-control still wants what Docker lacks.
func newNodesRecovery(t *testing.T) *nodesWorld {
	w := newNodesWorld(t)
	for _, application := range nodesWorldTaken {
		w.stale[application] = true
	}
	w.lost = map[string]string{"1111": nodesWorldAlias}
	w.endingFor = 1
	return w
}

// nodesWorldService is Docker's name of the hand-started service of an application.
func nodesWorldService(application string) string {
	if application == "nodes-control" {
		return nodesWorldAlias
	}
	return "qits_prod-" + application
}

// change is one change of the world. It answers false when the run is broken off before it.
func (w *nodesWorld) change(what string, do func()) bool {
	w.changes = append(w.changes, what)
	if w.breakAt != 0 && len(w.changes) == w.breakAt {
		if w.done {
			do()
		}
		w.dead = true
		w.cancel()
		return false
	}
	do()
	return true
}

func (w *nodesWorld) reaches() bool {
	if !w.agentUp || w.noAgent || w.services[nodesWorldAlias] == nil {
		return false
	}
	if w.agentURL == nodesWorldHome {
		return w.connected || w.home() && !w.hostsLine
	}
	return w.forward && w.started && w.hostsLine
}

func (w *nodesWorld) docker(argv []string) proc.ProcessResult {
	if w.dead {
		return proctest.Failed("the run is over")
	}
	line := strings.Join(argv, " ")
	changed := func(what string, do func()) proc.ProcessResult {
		if !w.change(what, do) {
			return proctest.Failed("broken off")
		}
		return proctest.OK("cid")
	}
	switch {
	case strings.HasPrefix(line, "git "):
		return proctest.OK(rerunSeedVersion)
	case strings.HasPrefix(line, "docker network inspect"):
		return proctest.OK(nodesWorldSubnet)
	case strings.HasPrefix(line, "docker run --rm --network host") && strings.Contains(line, "https://registry.qits.qits-dev.eu/v2/"):
		if w.lostProbes > 0 {
			w.lostProbes--
			return proctest.OK("000")
		}
		if w.oldVPN || w.useSetting == "on" && w.useState == "on" {
			return proctest.OK("401")
		}
		return proctest.OK("000")
	case line == "docker run --rm --network host alpine:3 ip route get 10.231.0.1":
		if w.noRoute || w.useSetting == "" {
			return proctest.OK("10.231.0.1 via 192.0.2.1 dev eth0  src 192.0.2.7", "    cache")
		}
		return proctest.OK("10.231.0.1 dev nodes0  src 100.97.0.1", "    cache")
	case strings.HasPrefix(line, "docker service ls") && w.noServices:
		return proctest.Failed("Cannot connect to the Docker daemon")
	case strings.HasPrefix(line, "docker service ls"):
		var names []string
		for name, labels := range w.services {
			if at := strings.Index(line, "label="); at >= 0 {
				label, value, exact := strings.Cut(strings.Fields(line[at+len("label="):])[0], "=")
				if has, ok := labels[label]; !ok || exact && has != value {
					continue
				}
			}
			names = append(names, name)
		}
		slices.Sort(names)
		return proctest.OK(names...)
	case strings.HasPrefix(line, "docker service inspect") && strings.HasSuffix(line, " "+nodesWorldAlias):
		if !strings.Contains(line, `if eq . "QITS_RESOURCE_DB_USERNAME=nodes_control"`) {
			w.t.Errorf("it may print a secret: %s", line)
		}
		if w.oldName {
			return proctest.OK("yes")
		}
		return proctest.OK("")
	case line == "docker service update --detach --no-resolve-image --env-add "+
		"QITS_RESOURCE_DB_URL=jdbc:postgresql://prod-qits-oci-postgresql-private:5432/qits_nodes_control "+
		"--env-add QITS_RESOURCE_DB_USERNAME=qits_nodes_control "+nodesWorldAlias:
		return changed("tell the name", func() { w.oldName = false })
	case strings.HasPrefix(line, "docker service create"):
		if w.services[nodesWorldAlias] != nil {
			return proctest.Failed("name conflicts with an existing object")
		}
		return changed("create the service", func() {
			w.services[nodesWorldAlias] = map[string]string{PipelineApplicationLabel: "prod:nodes-control"}
		})
	case strings.HasPrefix(line, "docker service rm"):
		return changed("remove the service", func() { delete(w.services, nodesWorldAlias) })
	case strings.HasPrefix(line, "docker create --name "+NodeAgentForwardContainer):
		if w.forward {
			return proctest.Failed("the name is in use")
		}
		return changed("create the way", func() { w.forward = true })
	case line == "docker start "+NodeAgentForwardContainer:
		return changed("start the way", func() { w.started = true })
	case line == "docker rm -f "+NodeAgentForwardContainer:
		if !w.forward {
			return proctest.Failed("no such container")
		}
		return changed("remove the way", func() { w.forward, w.started = false, false })
	case line == "docker ps --format {{.Names}}":
		return proctest.OK()
	case strings.HasPrefix(line, "docker ps -a"):
		if w.forward {
			return proctest.OK(NodeAgentForwardContainer)
		}
		return proctest.OK()
	case strings.Contains(line, `"$2 $1"`):
		return changed("write the line", func() { w.hostsLine = true })
	case strings.Contains(line, "grep -qF"):
		if !w.hostsLine {
			return proctest.OK()
		}
		return changed("remove the line", func() { w.hostsLine = false })
	case strings.Contains(line, nodeAgentControlFile):
		state := "inactive"
		if w.agentUp {
			state = "active"
		}
		if w.agentURL == "" {
			return proctest.OK("", state)
		}
		return proctest.OK(`{"version":1,"url":"`+w.agentURL+`","audience":"nodes-control.qits-dev.eu"}`, "", state)
	case strings.HasPrefix(line, "docker create") && strings.Contains(line, " join --url "):
		w.joining = argv[len(argv)-2]
		if argv[len(argv)-1] != "nodes-control.qits-dev.eu" {
			w.t.Errorf("audience %q", argv[len(argv)-1])
		}
		return proctest.OK("cid")
	case strings.HasPrefix(line, "docker cp") && strings.HasSuffix(line, " cid:"+nodeAgentProgram):
		return proctest.OK()
	case line == "docker start -a cid":
		if len(w.joinSays) > 0 {
			says := w.joinSays[0]
			w.joinSays = w.joinSays[1:]
			if !says.OK() {
				return says
			}
		}
		at := w.joining
		if at == nodesWorldHome && (w.hostsLine || !w.home()) || at != nodesWorldHome && !(w.started && w.hostsLine) {
			return proctest.Failed("nodes-agent: the control service does not answer: connection refused", "Nothing was changed")
		}
		return changed("join at "+at, func() {
			if w.agentURL == "" { // new keys
				w.joinedAnew()
			}
			w.agentURL, w.agentUp = at, true
		})
	case line == "docker rm -f cid":
		return proctest.OK()
	}
	w.t.Errorf("unexpected command %s", line)
	return proctest.Failed()
}

func (w *nodesWorld) serve() *apitest.Canned {
	http := apitest.New()
	alive := func(answer func() api.Response) func() api.Response {
		return func() api.Response {
			if w.dead {
				return api.Response{}
			}
			return answer()
		}
	}
	nodes := func(call, path string, answer func() api.Response) {
		http.AnswerWith(call+" "+nodesWorldAPI+path, alive(func() api.Response {
			if w.services[nodesWorldAlias] == nil || !w.healthy {
				return api.Response{Status: 503, Body: "starting"}
			}
			return answer()
		}))
	}
	ok := func(body func() string) func() api.Response {
		return func() api.Response { return api.Response{Status: 200, Body: body()} }
	}
	http.AnswerWith("FORM http://prod-qits-idp-goservice:8080/idp/token", alive(ok(func() string {
		return `{"access_token":"bearer","expires_in":3600}`
	})))
	nodes("GET", "/q/health/ready", ok(func() string { return "{}" }))
	nodes("GET", "/api/nodes", ok(func() string { return `[{"id":"` + rerunTarget + `","target":"host"}]` }))
	nodes("GET", "/api/swarms", ok(func() string {
		if w.agentURL == "" && len(w.lost) == 0 {
			return `[]`
		}
		return `[{"id":"other","actingManager":{"id":"x","target":"x"},"away":false,"nodes":[]},` +
			`{"id":"swarm","actingManager":{"id":"` + rerunTarget + `","target":"host"},"away":` +
			strconv.FormatBool(!w.reaches()) + `,"nodes":[]}]`
	}))
	nodes("GET", "/api/services", ok(func() string {
		var rows []string
		if w.foreignRow != "" {
			rows = append(rows, w.foreignRow)
		}
		for id, name := range w.lost {
			wanted, state := "running", "swarm-away"
			if w.ending {
				wanted, state = "ended", "ending"
			}
			rows = append(rows, `{"id":"`+id+`","swarm":"swarm","name":"`+name+`","wanted":"`+wanted+`","state":"`+state+`"}`)
		}
		// The agent confirms, once it is there.
		if w.ending && w.reaches() {
			if w.endingFor--; w.endingFor < 0 {
				w.lost, w.ending = map[string]string{}, false
			}
		}
		return "[" + strings.Join(rows, ",") + "]"
	}))
	for id, name := range w.lost {
		nodes("DELETE", "/api/services/"+id, func() api.Response {
			if w.agentUp {
				w.t.Errorf("%s was withdrawn after the agent joined", name)
			}
			if !w.change("withdraw "+name, func() {
				if w.ending = !w.gone; w.gone {
					delete(w.lost, id)
				}
			}) {
				return api.Response{}
			}
			if w.gone {
				return api.Response{Status: 204}
			}
			return api.Response{Status: 202}
		})
	}
	nodes("POST", "/api/join-tokens", func() api.Response {
		if w.noToken != nil {
			return *w.noToken
		}
		w.tokens++
		return api.Response{Status: 201, Body: `{"token":"join-secret-` + strconv.Itoa(w.tokens) + `","line":"curl join-secret-` +
			strconv.Itoa(w.tokens) + `"}`}
	})
	w.serveNetwork(nodes)
	http.AnswerWith("GET "+nodesWorldPd+"/api/service-homes", alive(ok(func() string {
		var rows []string
		for _, application := range nodesWorldTaken {
			service := nodesWorldService(application)
			state, problem := w.homes[application], "null"
			if w.stale[application] {
				rows = append(rows, `{"service":"prod-`+application+`","applicationName":"`+application+
					`","environmentName":"prod","home":"nodes","problem":null}`)
				if "prod-"+application == service {
					continue // one name, one row
				}
			}
			if state == "asked" { // the 202 came before anything was done
				state, w.homes[application] = "docker", "taking-over"
			} else if state == "taking-over" {
				w.homes[application] = "nodes"
				w.services[service][PipelineNodesLabel] = "0001"
			}
			if said := w.problems[application]; said != "" {
				problem = `"` + said + `"`
			}
			rows = append(rows, `{"service":"`+service+`","applicationName":"`+application+
				`","environmentName":"prod","home":"`+state+`","problem":`+problem+`}`)
		}
		return `{"services":[` + strings.Join(rows, ",") + `]}`
	})))
	for _, application := range nodesWorldTaken {
		http.AnswerWith("PUT "+nodesWorldPd+"/api/applications/"+application+"/home?environment=prod", alive(func() api.Response {
			if len(w.refusals) > 0 {
				refusal := w.refusals[0]
				w.refusals = w.refusals[1:]
				return refusal
			}
			if !w.reaches() {
				return api.Response{Status: 503, Body: `{"error":"nodes-control does not answer"}`}
			}
			if w.forgotten > 0 {
				w.forgotten--
				return api.Response{Status: 202, Body: "{}"}
			}
			if w.stale[application] && len(w.lost) > 0 {
				return api.Response{Status: 409, Body: `{"error":"nodes-control still has it"}`}
			}
			if !w.change("move "+application, func() { w.homes[application], w.stale[application] = "asked", false }) {
				return api.Response{}
			}
			return api.Response{Status: 202, Body: "{}"}
		}))
	}
	return http
}

// run is one run of the bootstrap's new phases, by a new process.
func (w *nodesWorld) run(phases ...string) error {
	w.t.Helper()
	w.dead = false
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.cancel = cancel
	w.runner, w.http = proctest.NewScripted(w.docker), w.serve()
	b := testBoot(w.t, map[string]string{"QITS_DOMAIN": "qits-dev.eu", "QITS_PUBLIC_IP": "203.0.113.7",
		"QITS_ENV_NAME": "prod", "QITS_ACME_MODE": "production", "QITS_DNS_HETZNER_TOKEN": "never-sent",
		"QITS_SRC": filepath.Join(w.temp, "src"), "QITS_POLL_INTERVAL": "PT0.001S",
		"QITS_EDGE_READY_TIMEOUT": "PT0.1S", "QITS_HEALTH_TIMEOUT": "PT0.1S"}, w.runner, w.http)
	b.deriveEstateFrom(pipelineFixture())
	names, err := platform.NewSourceNames("qits.qits-dev.eu")
	if err != nil {
		w.t.Fatal(err)
	}
	b.nameSources(names)
	b.connectPostgres = testPostgres{SeedDeploymentsDatabase: w.registry}.connect
	if w.noRegistry {
		b.connectPostgres = testPostgres{}.connect
	}
	b.State.WrapperDir, b.State.SrcDir = w.temp, filepath.Join(w.temp, "src")
	b.State.BootstrapClientID, b.State.BootstrapSecret = "prod-qits-bootstrap", "boot"
	b.State.TargetID, b.State.TargetName = rerunTarget, "host"
	b.State.PgNodesControlPassword, b.State.PgNodesControlEventstreamPassword = nodesWorldDB, nodesWorldStream
	b.State.ServiceClientSecrets["nodes-control"] = nodesWorldClient
	plan, err := BootstrapPlan(b)
	if err != nil {
		w.t.Fatal(err)
	}
	pc := &recorder{}
	defer func() { w.logs = append(append(w.logs, pc.logs...), pc.statuses...) }()
	for _, phase := range plan {
		if !slices.Contains(phases, phase.ID) {
			continue
		}
		if err := phase.Action(ctx, pc); err != nil {
			if reason, skipped := engine.IsSkip(err); skipped {
				w.skipped = append(w.skipped, phase.ID+": "+reason)
				continue
			}
			return err
		}
		if w.dead {
			return errors.New("broken off")
		}
	}
	return nil
}

func (w *nodesWorld) finished() {
	w.t.Helper()
	if w.agentURL != nodesWorldHome || !w.agentUp {
		w.t.Errorf("the agent is at %q, up: %v", w.agentURL, w.agentUp)
	}
	if w.forward || w.hostsLine {
		w.t.Errorf("the temporary way is there: container %v, line %v", w.forward, w.hostsLine)
	}
	if !w.oldVPN && (w.useSetting != "on" || w.useState != "on" || w.entrance != rerunTarget) {
		w.t.Errorf("the use is %s, %s, and devices come in at %q", w.useSetting, w.useState, w.entrance)
	}
	for application, home := range w.homes {
		if home != "nodes" {
			w.t.Errorf("%s is at home in %s", application, home)
		}
		if w.services[nodesWorldService(application)][PipelineNodesLabel] == "" {
			w.t.Errorf("%s was not taken over", application)
		}
	}
}

// noSecret holds every command line and every line of the log against the secrets.
func (w *nodesWorld) noSecret() {
	w.t.Helper()
	for _, line := range append(w.runner.Lines(), w.logs...) {
		for _, secret := range []string{"join-secret", nodesWorldDB, nodesWorldStream, nodesWorldClient} {
			if strings.Contains(line, secret) {
				w.t.Errorf("a secret in %q", line)
			}
		}
	}
	// And what a command prints itself is masked.
	for _, cmd := range w.runner.Cmds {
		for name, value := range cmd.Env() {
			if name == NodeAgentTokenEnv || slices.Contains(nodesControlSecretNames, name) {
				if strings.Contains(cmd.MaskText("it said "+value), value) {
					w.t.Errorf("%s is not masked in the output of %v", name, cmd.Argv()[:3])
				}
			}
		}
	}
}

func (w *nodesWorld) must(phases ...string) {
	w.t.Helper()
	if err := w.run(phases...); err != nil {
		w.t.Fatalf("%v\n%s", err, strings.Join(w.logs, "\n"))
	}
}

func nodesWorldFails(t *testing.T, err error, words ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("it went through")
	}
	for _, word := range words {
		if !strings.Contains(err.Error(), word) {
			t.Errorf("no %q in: %v", word, err)
		}
	}
}

// AN EMPTY MACHINE: the order of everything that is changed, and the second run changes nothing.
func TestNodesFirstOnAnEmptyMachineAndASecondRunChangesNothing(t *testing.T) {
	w := newNodesWorld(t)
	w.must(nodesWorldPhases...)
	w.finished()
	w.noSecret()
	want := []string{"create the service", "create the way", "start the way", "write the line",
		"join at https://nodes.qits-dev.eu:18091", "move nodes-control", "move qits-oci-postgresql-private",
		"move qits-deployments-goservice", "share", "try", "keep", "let devices in", "remove the line", "join at https://nodes.qits-dev.eu", "remove the way"}
	if !slices.Equal(w.changes, want) {
		t.Errorf("changes\n%s\nwant\n%s", strings.Join(w.changes, "\n"), strings.Join(want, "\n"))
	}
	// Its credentials are at the deployer, or its own first deployment would change them under it.
	if len(w.registry.queries) != 3 || !strings.Contains(w.registry.queries[0], "do update set") ||
		!strings.Contains(w.registry.queries[1], "do nothing") || !strings.Contains(w.registry.queries[2], "do nothing") {
		t.Errorf("recorded %q", w.registry.queries)
	}
	secrets := 0
	for _, cmd := range w.runner.Cmds {
		if cmd.Env()["QITS_RESOURCE_DB_PASSWORD"] == nodesWorldDB &&
			cmd.Env()["QITS_RESOURCE_EVENTSTREAM_PASSWORD"] == nodesWorldStream &&
			cmd.Env()["QITS_RESOURCE_IDP_CLIENT_SECRET"] == nodesWorldClient {
			secrets++
		}
	}
	if secrets != 1 {
		t.Errorf("%d commands carry nodes-control's secrets", secrets)
	}

	w.changes = nil
	w.must(nodesWorldPhases...)
	w.finished()
	if len(w.changes) != 0 || w.tokens != 2 {
		t.Errorf("the second run changed %v, and there were %d tokens", w.changes, w.tokens)
	}
}

// BROKEN OFF AT EVERY CHANGE, right before it and right after it: the next run ends as an undisturbed one.
func TestNodesFirstARunThatBreaksOffAnywhereIsGoneOnWith(t *testing.T) {
	t.Run("an empty machine", func(t *testing.T) { nodesWorldBreaks(t, newNodesWorld, 15) })
	t.Run("a recovery", func(t *testing.T) { nodesWorldBreaks(t, newNodesRecovery, 16) })
}

func nodesWorldBreaks(t *testing.T, fresh func(*testing.T) *nodesWorld, changes int) {
	for _, done := range []bool{false, true} {
		for at := 1; ; at++ {
			w := fresh(t)
			w.breakAt, w.done = at, done
			err := w.run(nodesWorldPhases...)
			if len(w.changes) < at {
				if err != nil || at != changes+1 {
					t.Fatalf("%d changes and %v", at-1, err)
				}
				break // there are no more
			}
			what := w.changes[at-1]
			if err == nil {
				t.Errorf("a run without %q went through", what)
			}
			w.breakAt = 0
			if err := w.run(nodesWorldPhases...); err != nil {
				t.Errorf("after a break at %q (done: %v): %v", what, done, err)
			}
			w.finished()
			w.noSecret()
			if t.Failed() {
				t.Fatalf("broken off at %q, done: %v\n%s", what, done, strings.Join(w.changes, "\n"))
			}
		}
	}
}

// A copy that the deployer or nodes-control has is never made anew, and one of a broken run is.
func TestNodesControlIsMadeAnewOnlyWhileItIsNobodys(t *testing.T) {
	for label, removed := range map[string]bool{PipelineApplicationLabel: true, PipelineNodesLabel: false,
		PipelineDeploymentLabel: false} {
		w := newNodesWorld(t)
		w.services[nodesWorldAlias] = map[string]string{label: "x"}
		w.must("nodes-control")
		if slices.Contains(w.changes, "remove the service") != removed {
			t.Errorf("%s: %v", label, w.changes)
		}
	}
}

// One that runs since a release before qits-5902 is told the new name of its database, once, and stays
// nodes-control's. Its database has that name already, so it is unhealthy until then.
func TestNodesControlThatRunsIsToldTheNewNameOfItsDatabase(t *testing.T) {
	w := newNodesWorld(t)
	w.must(nodesWorldPhases...)
	w.oldName, w.changes = true, nil
	for range 2 {
		w.must(nodesWorldPhases...)
		w.finished()
	}
	if !slices.Equal(w.changes, []string{"tell the name"}) {
		t.Errorf("changes %v", w.changes)
	}
}

// Without its rows at the deployer it is not started, and an unhealthy one is waited for with a limit.
func TestNodesControlSaysWhyItDoesNotStart(t *testing.T) {
	w := newNodesWorld(t)
	w.registry.err = testPgError("42P01", `relation "pd_resource" does not exist`)
	nodesWorldFails(t, w.run("nodes-control"), "could not be recorded at the deployer", "pd_resource", "Rerun")
	if len(w.changes) != 0 {
		t.Errorf("changed %v", w.changes)
	}

	w = newNodesWorld(t)
	w.noRegistry = true
	nodesWorldFails(t, w.run("nodes-control"), "could not be recorded at the deployer", "postgres has no database")
	if len(w.changes) != 0 {
		t.Errorf("changed %v", w.changes)
	}

	w = newNodesWorld(t)
	w.healthy = false
	nodesWorldFails(t, w.run("nodes-control"), "prod-nodes-control", "503", "docker service logs prod-nodes-control", "rerun")
	w.noSecret()
}

// The agent: every answer that ends the phase names what to do.
func TestNodeAgentSaysWhatItMisses(t *testing.T) {
	// The join failed, and the agent took itself off again.
	w := newNodesWorld(t)
	w.joinSays = []proc.ProcessResult{proctest.Failed("nodes-agent: this machine can make no tunnel device")}
	nodesWorldFails(t, w.run("nodes-control", "node-agent"), "did not join nodes-control", "no tunnel device", "Rerun")

	// nodes-control was not there yet: asked again.
	w = newNodesWorld(t)
	w.joinSays = []proc.ProcessResult{
		proctest.Failed("nodes-agent: the control service does not answer: EOF", "Nothing was changed"),
		proctest.Failed("nodes-agent: the control service is not ready. Nothing was changed.")}
	w.must("nodes-control", "node-agent")
	if w.tokens != 3 {
		t.Errorf("%d tokens", w.tokens)
	}

	// Joined, and it never manages the swarm: a limit, and where to look.
	w = newNodesWorld(t)
	w.noAgent = true
	nodesWorldFails(t, w.run("nodes-control", "node-agent"), "the agent of host to manage this host's swarm",
		"no manager of the swarm of this machine has called", "nodes-agent status", "rerun")

	// The program is of the build.
	w = newNodesWorld(t)
	if err := os.RemoveAll(filepath.Join(w.temp, ".qits-bootstrap")); err != nil {
		t.Fatal(err)
	}
	nodesWorldFails(t, w.run("nodes-control", "node-agent"), "seed-image-nodes-control", "QITS_SKIP_BUILD")
}

// The join exits 1 also when it installed the agent and saw no other node: the agent itself decides.
func TestNodeAgentThatWasInstalledGoesOnAfterItsOwnDoubt(t *testing.T) {
	w := newNodesWorld(t)
	w.must("nodes-control")
	w.agentURL, w.agentUp = nodesWorldHome+":18091", true
	w.noAgent = true
	w.joinSays = []proc.ProcessResult{proctest.Failed("nodes-agent: the node does not work yet")}
	nodesWorldFails(t, w.run("nodes-control", "node-agent"), "The join said: ", "the node does not work yet")
	w.noAgent = false
	w.must("nodes-control", "node-agent")
}

// An agent at the real address that does not reach it now is joined through the way again.
func TestNodeAgentAtHomeThatDoesNotReachItTakesTheWayAgain(t *testing.T) {
	w := newNodesWorld(t)
	w.must(nodesWorldPhases...)
	w.changes, w.named = nil, false
	w.must("nodes-control", "node-agent")
	if !slices.Contains(w.changes, "join at https://nodes.qits-dev.eu:18091") {
		t.Errorf("changes %v", w.changes)
	}
	// And while the name leads nowhere the way stays, whole.
	nodesWorldFails(t, w.run("node-agent-home"), "nodes-control to take this host's join at "+nodesWorldHome,
		"goes on through the temporary way", "its way into qits-private")
	if !w.forward || !w.hostsLine || !w.reaches() {
		t.Errorf("the way: container %v, line %v", w.forward, w.hostsLine)
	}
	w.named = true
	w.must("node-agent-home")
	w.finished()

	// One that works at its real address needs nothing of the way that is still there.
	w.hostsLine, w.forward, w.connected = true, true, true
	w.must("node-agent")
	w.finished()
}

// A JOIN THAT IS GIVEN UP NAMES THE CAUSE FIRST. The agent's text proves that nodes-control gave a token, so
// only a nodes-control that is not ready sends the reader to its service.
func TestNodeAgentJoinThatIsGivenUpNamesTheCauseFirst(t *testing.T) {
	const noAnswer = `nodes-agent: the control service does not answer: Get "https://nodes.qits-dev.eu/q/health/ready": dial tcp`
	const service = "docker service ps prod-nodes-control"
	for name, c := range map[string]struct {
		says     proc.ProcessResult
		noToken  *api.Response
		first    string
		has, not []string
	}{
		"the name does not resolve": {proctest.Failed(noAnswer+": lookup nodes.qits-dev.eu on 127.0.0.53:53: no such host", "Nothing was changed"), nil,
			"This host cannot resolve nodes.qits-dev.eu. nodes-control runs: it gave the join token.",
			[]string{"`docker run --rm alpine:3 nslookup nodes.qits-dev.eu`", "no such host"}, []string{service, "getent"}},
		"no connection": {proctest.Failed(noAnswer+" 10.0.0.1:443: connect: connection refused", "Nothing was changed"), nil,
			"This host does not reach nodes-control at https://nodes.qits-dev.eu. nodes-control runs: it gave the join token.",
			[]string{"connection refused"}, []string{service, "nslookup"}},
		"another name does not resolve": {proctest.Failed(noAnswer + ": lookup proxy.example on 127.0.0.53:53: no such host"), nil,
			"This host does not reach nodes-control at https://nodes.qits-dev.eu. nodes-control runs: it gave the join token.",
			nil, []string{service, "nslookup"}},
		"not ready": {proctest.Failed("nodes-agent: the control service is not ready. Nothing was changed. Run the line again in a minute"), nil,
			"nodes-control is not ready.", []string{service}, []string{"nslookup"}},
		"no token": {proctest.OK(), &api.Response{Status: 503, Body: "starting"}, "nodes-control is not ready.",
			[]string{service, "gave no join token: 503: starting"}, []string{"nslookup"}},
		"no answer to the request for a token": {proctest.OK(), &api.Response{Body: "connection refused"}, "nodes-control is not ready.",
			[]string{service, "gave no join token: no answer (connection refused)"}, []string{"nslookup"}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newNodesWorld(t)
			w.must("nodes-control", "node-agent", "nodes-takeover")
			w.noToken = c.noToken
			for range 10000 {
				w.joinSays = append(w.joinSays, c.says)
			}
			err := w.run("node-agent-home")
			nodesWorldFails(t, err, append(c.has, "gave up waiting", "Nothing on the host was changed by the join")...)
			if first, _, _ := strings.Cut(err.Error(), "\n"); first != c.first {
				t.Errorf("the first line is %q", first)
			}
			for _, word := range c.not {
				if strings.Contains(err.Error(), word) {
					t.Errorf("%q in: %v", word, err)
				}
			}
		})
	}
}

// KEPT VOLUMES ON A MACHINE THAT WAS SET UP AGAIN: what Docker lacks is withdrawn before the agent joins, and
// nothing is taken over before it is gone. The services of another swarm are left alone.
func TestNodeAgentWithdrawsWhatAnEarlierLifeWanted(t *testing.T) {
	w := newNodesWorld(t)
	// By its id: Docker has a service of this name again, the seed stack's.
	w.lost = map[string]string{"1111": "qits_prod-qits-oci-postgresql-private"}
	w.endingFor = 3
	// Another machine's, and one that this Docker has: a DELETE of either is a call nothing answers.
	w.services["prod-kept"] = map[string]string{PipelineNodesLabel: "3333"}
	w.foreignRow = `{"id":"2222","swarm":"other","name":"theirs","wanted":"running","state":"running"},` +
		`{"id":"3333","swarm":"swarm","name":"prod-kept","wanted":"running","state":"running"}`
	w.must(nodesWorldPhases...)
	w.finished()
	if !slices.Contains(w.changes, "withdraw qits_prod-qits-oci-postgresql-private") || len(w.lost) != 0 {
		t.Errorf("changes %v, left %v", w.changes, w.lost)
	}

	w = newNodesWorld(t)
	w.lost = map[string]string{"1111": "prod-qits-idp-goservice"}
	w.endingFor = 1 << 30
	nodesWorldFails(t, w.run(nodesWorldPhases...), "nodes-control to have removed the services that end",
		"prod-qits-idp-goservice", "journalctl")
}

// The deployer's list outlives the services with its volume: `nodes` there is no takeover while Docker's
// service has no label of nodes-control.
func TestNodesTakeoverDoesNotBelieveAListOfAnEarlierLife(t *testing.T) {
	for _, gone := range []bool{false, true} {
		w := newNodesRecovery(t)
		w.gone = gone
		w.must(nodesWorldPhases...)
		w.finished()
		for _, application := range nodesWorldTaken {
			if !slices.Contains(w.changes, "move "+application) {
				t.Errorf("no move of %s in %v", application, w.changes)
			}
		}
	}

	// A move that never comes to its end says what is missing.
	w := newNodesRecovery(t)
	w.lost = nil
	w.must("nodes-control", "node-agent")
	w.forgotten = 1 << 30
	nodesWorldFails(t, w.run("nodes-takeover"), "nodes-control to take over nodes-control", "has no label qits.nodes.id")
	// And the last check believes it no more than the takeover does.
	nodesWorldFails(t, w.run("nodes-homes"), "prod-nodes-control has no label qits.nodes.id")
}

func TestNodesTakeoverSaysWhyAServiceWasNotTakenOver(t *testing.T) {
	ready := func() *nodesWorld {
		w := newNodesWorld(t)
		w.must("nodes-control", "node-agent")
		return w
	}
	// A problem from an earlier run is no answer to this one.
	w := ready()
	w.problems["nodes-control"] = "an old one"
	w.must("nodes-takeover")

	// 503 and 409 pass: asked again.
	w = ready()
	w.refusals = []api.Response{{Status: 503, Body: "nodes-control does not answer"}, {Status: 409, Body: "it is taking-over"}}
	w.must("nodes-takeover")

	// A move that the deployer forgot, as after its restart, is asked for again.
	w = ready()
	w.forgotten = 1
	was := pipelineNodesAskAgain
	pipelineNodesAskAgain = 5 * time.Millisecond
	w.must("nodes-takeover")
	pipelineNodesAskAgain = was

	// Any other refusal is final.
	w = ready()
	w.refusals = []api.Response{{Status: 404, Body: "no such application"}}
	nodesWorldFails(t, w.run("nodes-takeover"), "does not have nodes-control taken over", "404")

	// A 409 that stays ends at the limit, with its words.
	w = ready()
	for range 10000 {
		w.refusals = append(w.refusals, api.Response{Status: 409, Body: "a deployment is QUEUED"})
	}
	nodesWorldFails(t, w.run("nodes-takeover"), "nodes-control to take over nodes-control", "a deployment is QUEUED",
		"docker service logs qits_prod-qits-deployments-goservice")
}

// The move began and did not happen: the deployer's list has the reason.
func TestNodesTakeoverThatFailsNamesTheDeployersReason(t *testing.T) {
	w := newNodesWorld(t)
	w.must("nodes-control", "node-agent")
	w.homes["nodes-control"] = "stuck"
	b := testBoot(t, map[string]string{"QITS_DOMAIN": "qits-dev.eu", "QITS_ENV_NAME": "prod",
		"QITS_POLL_INTERVAL": "PT0.001S", "QITS_EDGE_READY_TIMEOUT": "PT0.1S"}, nil, nil)
	http := apitest.New()
	asked := false
	http.AnswerWith("GET "+nodesWorldPd+"/api/service-homes", func() api.Response {
		problem := ""
		if asked {
			problem = `,"problem":"nodes-control refused it: two services have the label"`
		}
		return api.Response{Status: 200, Body: `{"services":[{"service":"prod-nodes-control","applicationName":"nodes-control",` +
			`"environmentName":"prod","home":"docker"` + problem + `}]}`}
	})
	http.AnswerWith("PUT "+nodesWorldPd+"/api/applications/nodes-control/home?environment=prod", func() api.Response {
		asked = true
		return api.Response{Status: 202, Body: "{}"}
	})
	b.Pd = api.NewPdAPI(http, b.Config.PlatformDeploymentsURL, func() (string, error) { return "bearer", nil })
	nodesWorldFails(t, newPipelinePhases(b).takeOver(context.Background(), &recorder{}, "nodes-control"),
		"was not taken over", "two services have the label", "runs on as it was")
	if body := http.Bodies["PUT "+nodesWorldPd+"/api/applications/nodes-control/home?environment=prod"]; body != `{"home":"nodes"}` {
		t.Errorf("asked with %s", body)
	}
}

// No target here: right only where another machine carries the services out.
func TestNodeAgentWithoutATargetOfThisHost(t *testing.T) {
	for _, c := range []struct {
		swarms string
		skip   bool
	}{
		{`[{"id":"s","actingManager":{"id":"x","target":"other"},"away":false}]`, true},
		{`[{"id":"s","actingManager":{"id":"x","target":"other"},"away":true}]`, false},
		{`[]`, false},
	} {
		http := apitest.New().Answer("GET "+nodesWorldAPI+"/api/swarms", 200, c.swarms)
		b := testBoot(t, map[string]string{"QITS_DOMAIN": "qits-dev.eu", "QITS_ENV_NAME": "prod"}, nil, nil)
		b.Nodes = api.NewNodesAPI(http, nodesWorldAPI, func() (string, error) { return "bearer", nil })
		err := newPipelinePhases(b).nodeAgent().Action(context.Background(), &recorder{})
		if _, skipped := engine.IsSkip(err); skipped != c.skip {
			t.Errorf("%s: %v", c.swarms, err)
		}
		if !c.skip {
			nodesWorldFails(t, err, "no other machine carries out its services", "target-localhost")
		}
	}
}

func TestNodesHomesNamesEachServiceThatIsNotThere(t *testing.T) {
	row := func(service, application, home, problem string) string {
		return `{"service":"` + service + `","applicationName":"` + application + `","environmentName":"prod","home":"` +
			home + `","problem":"` + problem + `"}`
	}
	for rows, want := range map[string]string{
		"": "the deployer lists no service that Docker has",
		row("prod-a", "a", "nodes", "") + "," + row("prod-c", "c", "nodes", ""): "prod-c has no label qits.nodes.id",
		// Of an earlier life, and not to be mended by this run: named beside it.
		row("prod-a", "a", "nodes", "") + "," + row("prod-gone", "gone", "nodes", ""):                      "",
		row("prod-a", "a", "nodes", ""):                                                                    "",
		row("prod-a", "a", "nodes", "") + "," + row("prod-b", "b", "docker", "it would replace the tasks"): "prod-b is docker it would replace the tasks",
		row("prod-a", "a", "nodes", "") + "," + row("qits_prod-a", "a", "nodes", ""):                       "prod:a has 2 services",
	} {
		got, gone := pipelineHomesLeft(api.Parse("["+rows+"]").Elements(),
			[]string{"prod-a", "qits_prod-a", "prod-b", "prod-c"}, []string{"prod-a", "qits_prod-a"})
		if got != want || strings.Contains(rows, "prod-gone") != slices.Equal(gone, []string{"prod-gone"}) {
			t.Errorf("%s: %q, want %q, gone %q", rows, got, want, gone)
		}
	}
	w := newNodesWorld(t)
	nodesWorldFails(t, w.run("nodes-homes"), "every service to be nodes-control's", "prod-nodes-control is docker", "homes move")
}

// The file is the host's: the two edits run for real, on a copy.
func TestNodeAgentTheHostsFileKeepsEveryOtherLine(t *testing.T) {
	file := filepath.Join(t.TempDir(), "hosts")
	const before = "127.0.0.1 localhost\n# a comment\n\n10.0.0.1 other\n"
	if err := os.WriteFile(file, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(argv []string, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		at := slices.Index(argv, "sh")
		words := slices.Clone(argv[at:])
		words[2] = strings.ReplaceAll(words[2], "/etc/hosts", file)
		if out, err := exec.Command(words[0], words[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", words, out)
		}
		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
	line := "127.0.0.1 nodes.qits-dev.eu " + NodeAgentHostsMarker + "\n"
	for range 2 { // the second one adds no second line
		if got := run(nodeAgentHostsAdd("qits-dev.eu")); got != before+line {
			t.Fatalf("with the line:\n%s", got)
		}
	}
	for range 2 {
		if got := run(nodeAgentHostsRemove()); got != before {
			t.Fatalf("without the line:\n%s", got)
		}
	}
}

func TestNodeAgentStateIsWhatTheHostSays(t *testing.T) {
	for _, c := range []struct {
		lines []string
		want  nodeAgentState
	}{
		{[]string{"", "inactive"}, nodeAgentState{}},
		{[]string{"inactive"}, nodeAgentState{}},
		{[]string{`{"version":1,"url":"https://nodes.x/","audience":"a"}`, "", "active"}, nodeAgentState{"https://nodes.x", true}},
		{[]string{"{", `"url": "https://nodes.x:18091"`, "}", "failed"}, nodeAgentState{"https://nodes.x:18091", false}},
		{[]string{"Unable to find image 'alpine:3' locally", "Status: Downloaded", `{"url":"https://nodes.x"}`, "", "active"},
			nodeAgentState{"https://nodes.x", true}},
		{nil, nodeAgentState{}},
	} {
		if got := nodeAgentStateOf(c.lines); got != c.want {
			t.Errorf("%q: %+v", c.lines, got)
		}
	}
}

// The service is what deployments.yml of nodes-control comes to. Its own config reads each of these.
func TestNodesControlTheHandStartedServiceSpellsWhatItNeeds(t *testing.T) {
	line := strings.Join(nodesControlCreate("prod", "qits-dev.eu"), " ")
	for _, want := range []string{"--name prod-nodes-control ", "--label qits.platform.deployments.application=prod:nodes-control ",
		"--network qits-net --network qits-private ", "--no-resolve-image ", "--limit-memory 256m ",
		"source=qits-certificates-seed-tls,target=/run/qits/seed-tls,readonly ",
		"--env QITS_RESOURCE_DB_URL=jdbc:postgresql://prod-qits-oci-postgresql-private:5432/qits_nodes_control ",
		"--env QITS_RESOURCE_EVENTSTREAM_USERNAME=qits_nodes_control_eventstream ",
		"--env QITS_RESOURCE_IDP_CLIENT_ID=prod-nodes-control ", "--env QITS_SERVED_HOSTS=nodes.qits-dev.eu ",
		"--env QITS_NODES_SYSTEM_URL=http://prod-qits-system-go:8080/system ",
		"--env QITS_RESOURCE_DB_PASSWORD "} {
		if !strings.Contains(line, want) {
			t.Errorf("no %q in %s", want, line)
		}
	}
	if strings.Contains(line, PipelineDeploymentLabel) || !strings.HasSuffix(line, " qits/nodes-control:latest") {
		t.Error(line)
	}
	if model.WireAlias(model.NodesControl, "prod") != nodesWorldAlias {
		t.Error("the deployer's name is another one")
	}
}
