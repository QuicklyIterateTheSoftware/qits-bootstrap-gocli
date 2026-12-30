package phases

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/ingress"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// A NEW RUN OVER A PLATFORM WHOSE REGISTRY THE DEPLOYER RUNS ALREADY (qits-4839), at the points a
// run stops at. The plan's own phases are run in the plan's order, over a docker that lists the
// services that stand there then. The seed registry's 443 and the records in the zone are gone, so
// the canned http answers neither and a phase that asks for one fails the test. Java: RerunTest.

const (
	rerunEnv         = "prod"
	rerunTarget      = "7c1d2f0e-0000-4000-8000-000000000001"
	rerunSeedVersion = "2026.812.153438"
)

var rerunDeployer = "qits_" + model.WireAlias(model.Deployments, rerunEnv)

// rerunTouching are the phases that start a seed service, take a host port or ask for the
// registry.
var rerunTouching = []string{"bootstrap-ingress-prepare", "bootstrap-ingress", "seed-idp",
	"compose-file", "registry-tls-handoff", "seed-stack", "dns-records", "registry-ready"}

// rerunRun is what one rerun did: its docker commands, its http calls and each stack file it
// deployed.
type rerunRun struct {
	boot   *Boot
	runner *proctest.Scripted
	http   *apitest.Canned
	stacks []string
	zone   string // the address that the zone has for the registry in the end
}

func rerun(t *testing.T, services []string, deployerReleased, reached bool, deployments []string,
	phases []string, taken ...string) rerunRun {
	t.Helper()
	temp := t.TempDir()
	var stacks []string
	var mu sync.Mutex
	// Whether the zone has the address of the deployed registry, or still this host's.
	address := "203.0.113.7"
	if reached {
		address = pipelineTestEnvIdpVIP
	}
	tasks := rerunTasks(services, deployments)
	runner := proctest.NewScripted(func(command []string) proc.ProcessResult {
		mu.Lock()
		defer mu.Unlock()
		line := strings.Join(command, " ")
		if strings.HasPrefix(line, "docker ps --format") {
			return proctest.OK(tasks...)
		}
		if strings.HasPrefix(line, "docker service ls -q --filter label="+platform.PrivateEdgeAppNameLabel+"=qits-artifacts-goservice") {
			return proctest.OK("svc-registry")
		}
		if strings.HasPrefix(line, "docker service ls") {
			if strings.Contains(line, "label=qits.platform.deployments.deployment") {
				if deployerReleased {
					return proctest.OK(rerunDeployer)
				}
				return proctest.OK()
			}
			if strings.Contains(line, "label=qits.nodes.id") {
				return proctest.OK(taken...)
			}
			return proctest.OK(services...)
		}
		if strings.HasPrefix(line, "docker stack deploy") {
			for _, argument := range command {
				if strings.HasSuffix(argument, ".yml") {
					raw, err := os.ReadFile(argument)
					if err != nil {
						t.Error(err)
						continue
					}
					stacks = append(stacks, string(raw))
				}
			}
		}
		if strings.HasPrefix(line, "docker network inspect") && strings.HasSuffix(line, " "+PrivateNetwork) && strings.Contains(line, "{{.Id}}") {
			return proctest.OK("ovl0123456789")
		}
		if strings.HasPrefix(line, "docker service inspect") && strings.HasSuffix(line, "svc-registry") {
			return proctest.OK("ovl0123456789 " + pipelineTestEnvIdpVIP + "/20")
		}
		if strings.Contains(line, "curlimages/curl") {
			if address == pipelineTestEnvIdpVIP {
				return proctest.OK("401")
			}
			return proctest.OK("000")
		}
		if strings.HasPrefix(line, "docker info") {
			return proctest.OK("host")
		}
		if strings.HasPrefix(line, "git -C") && strings.Contains(line, " tag --list") {
			return proctest.OK(rerunSeedVersion)
		}
		return proctest.OK()
	})
	http := apitest.New()
	b := testBoot(t, map[string]string{"QITS_DOMAIN": "qits-dev.eu",
		"QITS_PUBLIC_IP": "203.0.113.7", "QITS_ENV_NAME": rerunEnv,
		"QITS_ACME_MODE":         "production",
		"QITS_DNS_HETZNER_TOKEN": "never-sent", "QITS_SRC": filepath.Join(temp, "src"),
		"QITS_POLL_INTERVAL": "PT0.001S", "QITS_EDGE_READY_TIMEOUT": "PT0.2S",
		"QITS_HEALTH_TIMEOUT": "PT0.2S", "QITS_DEPLOY_TIMEOUT": "PT0.2S"}, runner, http)
	b.deriveEstateFrom(pipelineFixture())
	names, err := platform.NewSourceNames("qits.qits-dev.eu")
	if err != nil {
		t.Fatal(err)
	}
	b.nameSources(names)
	b.recordTTL = 0
	b.zoneServers = pipelineTestEnvZoneFunc(func(string, string) map[string][]string {
		return map[string][]string{"ns1.": {pipelineTestEnvIdpVIP}}
	})
	http.AnswerWith(pipelineTestEnvZonePage("private"), func() api.Response { return api.Response{Status: 200, Body: pipelineTestEnvRrsets()} })
	http.AnswerWith(pipelineTestEnvZonePage("public"), func() api.Response {
		return api.Response{Status: 200, Body: pipelineTestEnvRrsets(pipelineTestEnvRrset("registry.qits", "A", address))}
	})
	http.AnswerWith("POST "+pipelineTestEnvZone+"/registry.qits/A/actions/set_records", func() api.Response {
		mu.Lock()
		defer mu.Unlock()
		address = pipelineTestEnvIdpVIP
		return api.Response{Status: 201, Body: "{}"}
	})
	http.Answer("PUT "+pipelineTestEnvZone+"/registry.qits/A", 200, "{}")
	b.State.WrapperDir = temp
	b.State.ComposeFile = filepath.Join(temp, "docker-compose.qits.yml")
	b.State.SrcDir = filepath.Join(temp, "src")
	b.State.BootstrapClientID = "prod-qits-bootstrap"
	b.State.BootstrapSecret = "boot"
	b.State.ProjectSlug = "qits"
	githost := filepath.Join(b.State.RepoDir(model.Githost), platform.GithostDeclarationPath)
	if err := os.MkdirAll(filepath.Dir(githost), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(githost, []byte("volumes: private:data:/data\n"+
		"resources: postgresql:db, postgresql:eventstream:qits_githost_goservice_eventstream, idp:client\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(temp, platform.BootstrapStateFileName),
		[]byte(platform.BootstrapLocalhostTargetIDKey+"="+rerunTarget+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	http.Answer("GET "+b.Config.IdpDialURL()+"/q/health/ready", 200, "{}")
	http.Answer("FORM "+b.Config.IdpDialURL()+"/token", 200,
		`{"access_token":"bearer","expires_in":3600}`)
	http.Answer("GET http://prod-qits-deployments-goservice:8080/deployments/api/deployments"+
		"?environmentId="+rerunEnv, 200, `{"deployments":[`+strings.Join(deployments, ",")+`]}`)

	plan, err := BootstrapPlan(b)
	if err != nil {
		t.Fatal(err)
	}
	var ran []string
	for _, phase := range plan {
		if !slices.Contains(phases, phase.ID) {
			continue
		}
		ran = append(ran, phase.ID)
		if err := phase.Action(context.Background(), &recorder{}); err != nil {
			// A phase that has nothing to do is what a rerun is made of.
			if _, skipped := engine.IsSkip(err); !skipped {
				t.Fatalf("%s: %v", phase.ID, err)
			}
		}
	}
	sortedRan, sortedWanted := slices.Clone(ran), slices.Clone(phases)
	slices.Sort(sortedRan)
	slices.Sort(sortedWanted)
	if !slices.Equal(sortedRan, sortedWanted) {
		t.Fatalf("ran %v, wanted %v", ran, phases)
	}
	return rerunRun{boot: b, runner: runner, http: http, stacks: stacks, zone: address}
}

func rerunDeployed(names []string) []string {
	var services []string
	for _, name := range names {
		services = append(services, model.WireAlias(name, rerunEnv))
	}
	return append(services, rerunDeployer, "qits_"+model.WireAlias(model.PrivatePostgres, rerunEnv))
}

// rerunStandsAside is the common verdict: nothing gone is waited for, nothing deployed is started
// again, and pushes may go.
func rerunStandsAside(t *testing.T, r rerunRun, services []string, zoneCalls int) {
	t.Helper()
	zone := 0
	for _, call := range r.http.Calls {
		if strings.Contains(call, "://registry.qits.") {
			t.Errorf("asked %s", call)
		}
		if strings.Contains(call, "hetzner") {
			zone++
		}
	}
	if zone != zoneCalls || r.zone != pipelineTestEnvIdpVIP {
		t.Errorf("%d calls to the zone, which has %s: %v", zone, r.zone, r.http.Calls)
	}
	if !r.boot.RegistryCertificateProven() {
		t.Error("the registry's certificate is not proven")
	}
	if !slices.ContainsFunc(r.runner.Lines(), func(line string) bool {
		return strings.Contains(line, "curlimages/curl") && strings.Contains(line, "--network host")
	}) {
		t.Error("no probe from the host")
	}
	for _, stack := range r.stacks {
		lines := strings.Split(stack, "\n")
		for _, service := range services {
			if !strings.HasPrefix(service, "qits_") && slices.Contains(lines, "  "+service+":") {
				t.Errorf("the stack starts %s again", service)
			}
		}
	}
	for _, command := range r.runner.Argv {
		if slices.Contains(command, ingress.Container) && slices.Contains(command, "run") {
			t.Errorf("the bootstrap ingress is started: %v", command)
		}
	}
}

func rerunSeedDeployedWithout(excluded ...string) []string {
	var names []string
	for _, name := range model.SeedDeployed {
		if !slices.Contains(excluded, name) {
			names = append(names, name)
		}
	}
	return names
}

// A: the registry just deployed, and the run stopped before it wrote its new address into the zone.
func TestRerunAfterTheRegistrysSeedDeployTheZoneGetsItsAddress(t *testing.T) {
	services := rerunDeployed(rerunSeedDeployedWithout("maintenance", "release"))

	r := rerun(t, services, false, false, nil, rerunTouching)

	rerunStandsAside(t, r, services, 4) // two pages, the address and the label
	// The deployer is still the seed's, so the stack keeps it.
	if len(r.stacks) != 1 || !strings.Contains(r.stacks[0], "\n  "+strings.TrimPrefix(rerunDeployer, "qits_")+":\n") {
		t.Errorf("stacks %d, the deployer kept: %v", len(r.stacks), len(r.stacks) == 1)
	}
}

// B: the stop QITS_ANDROID_SIGNING_KEY=new makes on purpose.
func TestRerunAfterTheStopForTheSigningKeyNoSeedServiceIsStarted(t *testing.T) {
	services := rerunDeployed(model.SeedDeployed)

	r := rerun(t, services, false, true, nil, rerunTouching)

	rerunStandsAside(t, r, services, 0)
}

// C: in the train. Every seed was replaced by a release, and an earlier rerun's attempt to put the
// seed back failed, so the live release is not the newest row. No seed version goes over it.
func TestRerunInTheTrainNoSeedVersionGoesOverARelease(t *testing.T) {
	services := append(rerunDeployed(model.SeedDeployed), "prod-qits-egress-goservice")
	var rows []string
	for _, name := range model.SeedDeployed {
		rows = append(rows, rerunRow(name, rerunSeedVersion, "FAILED"), rerunRow(name, "2099.101.1", "ACTIVE"))
	}
	phases := slices.Clone(rerunTouching)
	for _, name := range model.SeedDeployed {
		phases = append(phases, "seed-deploy-"+name)
	}

	r := rerun(t, services, false, true, rows, phases)

	rerunStandsAside(t, r, services, 0)
	for _, call := range r.http.Calls {
		if strings.HasSuffix(call, "/events/software-released") {
			t.Errorf("handed over: %s", call)
		}
	}
}

// D: after the train the deployer's own release runs under the seed's service name.
func TestRerunAfterTheTrainTheReleasedDeployerIsLeftAlone(t *testing.T) {
	services := rerunDeployed(model.SeedDeployed)

	r := rerun(t, services, true, true, nil, rerunTouching)

	rerunStandsAside(t, r, services, 0)
	if len(r.stacks) != 1 || strings.Contains(r.stacks[0], "\n  "+strings.TrimPrefix(rerunDeployer, "qits_")+":\n") {
		t.Errorf("stacks %d, or the released deployer is in the stack", len(r.stacks))
	}
}

// E: broken off right after nodes-takeover (qits-5767): nodes-control has postgres and the deployer, still under
// the seed's names. A stack file over them would take its label off.
func TestRerunAfterTheTakeoverTheStackLeavesWhatNodesControlRuns(t *testing.T) {
	postgres := "qits_" + model.WireAlias(model.PrivatePostgres, rerunEnv)
	services := []string{model.WireAlias(model.NodesControl, rerunEnv), postgres, rerunDeployer}

	idp := "qits_" + model.WireAlias("idp", rerunEnv)
	services = append(services, idp)
	r := rerun(t, services, false, true, nil, []string{"seed-idp", "compose-file", "seed-stack"},
		services...)

	if len(r.stacks) != 1 {
		t.Fatalf("%d stacks", len(r.stacks))
	}
	for _, name := range model.SeedStack {
		if model.SeedDeployOnly[name] {
			continue
		}
		alias := model.WireAlias(name, rerunEnv)
		in := strings.Contains(r.stacks[0], "\n  "+alias+":\n")
		// The registry's 443 is as in every rerun: nothing says here that the deployer has it.
		if want := !slices.Contains(services, "qits_"+alias); in != want {
			t.Errorf("%s in the stack: %v", alias, in)
		}
	}
	for _, line := range r.runner.Lines() {
		if strings.HasPrefix(line, "docker service rm") {
			t.Errorf("ran %s", line)
		}
	}
}

// rerunTasks is what docker ps lists of the services that stand there: a serving task of each
// ACTIVE row whose service is among them, at the row's version (qits-5129: a row alone is no
// proof).
func rerunTasks(services, deployments []string) []string {
	var tasks []string
	for _, raw := range deployments {
		row := api.Parse(raw)
		service := api.Text(row, "containerName")
		if api.Text(row, "status") != "ACTIVE" || !slices.Contains(services, service) {
			continue
		}
		tasks = append(tasks, service+".1.abc|qits/"+api.Text(row, "applicationName")+":"+
			api.Text(row, "version")+"|Up 3 hours (healthy)")
	}
	return tasks
}

func rerunRow(name, version, status string) string {
	return `{"id":"` + name + version + `","applicationName":"` + model.Application(name) +
		`","version":"` + version + `","status":"` + status +
		`","containerName":"` + model.WireAlias(name, rerunEnv) + `","detail":""}`
}
