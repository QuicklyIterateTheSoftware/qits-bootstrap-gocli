package phases

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// The fixtures of slice 3's phase tests: PipelinePhasesTest's runnerBoot, deployBoot,
// deployDocker, the deployment rows and the zone pages.

const (
	pipelineTestEnvPin           = "2026.930.132340"
	pipelineTestEnvRelease       = "2026.930.120000"
	pipelineTestEnvMainSha       = "5ee5ee5ee5ee5ee5ee5ee5ee5ee5ee5ee5ee5ee5"
	pipelineTestEnvStorageID     = "8b1f0f0e-9a0c-4c3a-9a5b-000000000001"
	pipelineTestEnvIdpVIP        = "10.231.8.206"
	pipelineTestEnvHetznerToken  = "hetzner-token-never-printed"
	pipelineTestEnvZone          = "https://api.hetzner.cloud/v1/zones/qits-dev.eu/rrsets"
	pipelineTestEnvDeployments   = "GET http://prod-qits-deployments-goservice:8080/deployments/api/deployments?environmentId=prod"
	pipelineTestEnvDoor          = "POST http://prod-qits-deployments-goservice:8080/deployments/api/events/software-released"
	pipelineTestEnvEnvironments  = "http://prod-qits-deployments-goservice:8080/deployments/api/environments"
	pipelineTestEnvSettings      = "http://prod-qits-deployments-goservice:8080/deployments/api/settings"
	pipelineTestEnvResolvConf    = "nameserver 127.0.0.11\noptions ndots:0\n# ExtServers: [host(127.0.0.53) 1.1.1.1 9.9.9.9]\n"
	pipelineTestEnvPayloadImage  = "qits-bootstrap:0123abcd"
	pipelineTestEnvSystemPinFile = "internal/config/Dockerfile.pins"
)

// pipelineTestEnvDomain is PipelinePhasesTest.DOMAIN.
func pipelineTestEnvDomain() map[string]string {
	return map[string]string{"QITS_DOMAIN": "qits-dev.eu", "QITS_PUBLIC_IP": "203.0.113.7",
		"QITS_ACME_MODE": "production"}
}

// pipelineTestEnvZoneAnswers is name servers that answer answers in order, and the last one for
// good.
type pipelineTestEnvZoneAnswers struct {
	answers [][]string
	next    int
}

func (z *pipelineTestEnvZoneAnswers) Addresses(context.Context, string, string) (map[string][]string, error) {
	answer := z.answers[len(z.answers)-1]
	if z.next < len(z.answers) {
		answer = z.answers[z.next]
		z.next++
	}
	return map[string][]string{"ns1.example.test.": answer}, nil
}

// pipelineTestEnvZoneFunc is a zone answered by a function.
type pipelineTestEnvZoneFunc func(zone, name string) map[string][]string

func (f pipelineTestEnvZoneFunc) Addresses(_ context.Context, zone, name string) (map[string][]string, error) {
	return f(zone, name), nil
}

// pipelineTestEnvRunnerBoot is runnerBoot: a boot whose system checkout pins the target's runner,
// with the process runner and the http in hand. The ci checkout is there too, pinning nothing a
// phase here reads. It answers the boot and its temporary directory, the wrapper.
func pipelineTestEnvRunnerBoot(t *testing.T, runner proc.Runner, http api.Requester,
	env map[string]string) (*Boot, string) {
	t.Helper()
	temp := t.TempDir()
	config := map[string]string{}
	for k, v := range env {
		config[k] = v
	}
	config["QITS_SRC"] = filepath.Join(temp, "src")
	b := testBoot(t, config, runner, http)
	b.State.SrcDir = filepath.Join(temp, "src")
	b.State.WrapperDir = temp
	ci := b.State.RepoDir("ci")
	if err := os.MkdirAll(ci, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ci, "pom.xml"), []byte("<project><properties></properties></project>"), 0o644); err != nil {
		t.Fatal(err)
	}
	pins := filepath.Join(b.State.RepoDir("system"), pipelineTestEnvSystemPinFile)
	if err := os.MkdirAll(filepath.Dir(pins), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pins, []byte("ARG SYSTEM_RUNNER=registry.qits.${QITS_DOMAIN}/qits/qits-system-runner-go:"+
		pipelineTestEnvPin+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The bootstrap's own pair, as idp-bootstrap-client records it: a publish commissions its
	// credential with it, gate on or off.
	b.State.BootstrapClientID = "prod-qits-bootstrap"
	b.State.BootstrapSecret = "boot"
	// qits-dns's upstreams come from this text, never the test host's own file, and the private
	// probes' helper is named rather than read off /etc/hostname.
	b.resolvConf = func() (string, error) { return pipelineTestEnvResolvConf, nil }
	b.probeImage = func(context.Context) string { return pipelineTestEnvPayloadImage }
	// No test asks a real name server.
	b.zoneServers = &pipelineTestEnvZoneAnswers{answers: [][]string{{pipelineTestEnvIdpVIP}}}
	b.recordTTL = 0
	// The checkouts here hold no go.mod.
	names, err := platform.NewSourceNames("qits.qits-dev.eu")
	if err != nil {
		t.Fatal(err)
	}
	b.nameSources(names)
	return b, temp
}

// pipelineTestEnvDeployDocker is deployDocker: git answers every checkout with the release and
// the main sha, a push is accepted, and docker ps lists the given containers.
func pipelineTestEnvDeployDocker(containers []string) *proctest.Scripted {
	return proctest.NewScripted(func(argv []string) proc.ProcessResult {
		line := strings.Join(argv, " ")
		switch {
		case strings.HasPrefix(line, "git -C") && strings.Contains(line, " tag --list"):
			return proctest.OK(pipelineTestEnvRelease)
		case strings.HasPrefix(line, "git -C") && strings.Contains(line, " rev-list"):
			return proctest.OK(pipelineTestEnvMainSha)
		case strings.HasPrefix(line, "docker ps --format"):
			return proctest.OK(containers...)
		case strings.HasPrefix(line, "docker service ls --filter label="+PipelineDeploymentLabel+" "):
			var services []string
			for _, container := range containers {
				service, _, _ := strings.Cut(container, ".")
				services = append(services, service)
			}
			return proctest.OK(services...)
		case strings.HasPrefix(line, "docker network inspect --format {{.Id}} qits-private"):
			return proctest.OK("ovl0123456789")
		case strings.HasPrefix(line, "docker service ls -q --filter label="):
			return proctest.OK("svc01")
		case strings.HasPrefix(line, "docker service inspect") && strings.HasSuffix(line, "svc01"):
			return proctest.OK("ovl0123456789 " + pipelineTestEnvIdpVIP + "/20")
		}
		return proctest.OK()
	})
}

// pipelineTestEnvRow is one deployment row, as the deployer's listing answers it.
func pipelineTestEnvRow(id, application, version, status, container string) string {
	return `{"id":"` + id + `","applicationName":"` + application + `","version":"` + version +
		`","status":"` + status + `","containerName":"` + container + `","detail":""}`
}

func pipelineTestEnvDeploymentsOf(rows ...string) api.Response {
	return api.Response{Status: 200, Body: `{"deployments":[` + strings.Join(rows, ",") + `]}`}
}

func pipelineTestEnvZonePage(exposure string) string {
	return "GET " + pipelineTestEnvZone + "?label_selector=qits-exposure%3D" + exposure + "&per_page=100&page=1"
}

func pipelineTestEnvRrsets(rrsets ...string) string {
	return `{"rrsets":[` + strings.Join(rrsets, ",") + `],"meta":{"pagination":{"next_page":null}}}`
}

func pipelineTestEnvRrset(name, typ, value string) string {
	return pipelineTestEnvOwned(name, typ, value, "public", 60)
}

func pipelineTestEnvOwned(name, typ, value, exposure string, ttl int) string {
	return `{"name":"` + name + `","type":"` + typ + `","ttl":` + strconv.Itoa(ttl) +
		`,"labels":{"qits-exposure":"` + exposure + `"},"records":[{"value":"` + value + `"}]}`
}

// pipelineTestEnvDeployBoot is deployBoot: a boot past git-repos and environment, with a bootstrap
// client and a fast poll.
func pipelineTestEnvDeployBoot(t *testing.T, runner proc.Runner, http *apitest.Canned,
	env map[string]string) (*Boot, string) {
	t.Helper()
	config := map[string]string{}
	for k, v := range env {
		config[k] = v
	}
	if _, ok := config["QITS_POLL_INTERVAL"]; !ok {
		config["QITS_POLL_INTERVAL"] = "PT0.001S"
	}
	if _, ok := config["QITS_DEPLOY_TIMEOUT"]; !ok {
		config["QITS_DEPLOY_TIMEOUT"] = "PT0.3S"
	}
	config["QITS_DOMAIN"] = "qits-dev.eu"
	config["QITS_DNS_HETZNER_TOKEN"] = pipelineTestEnvHetznerToken
	// The zone holds the application's private name already (qits-4838).
	http.Answer(pipelineTestEnvZonePage("private"), 200,
		pipelineTestEnvRrsets(pipelineTestEnvOwned("projects.qits", "A", pipelineTestEnvIdpVIP, "private", 60)))
	http.Answer(pipelineTestEnvZonePage("public"), 200, pipelineTestEnvRrsets())
	http.Answer("FORM http://prod-qits-idp-goservice:8080/idp/token", 200,
		`{"access_token":"bootstrap-bearer","expires_in":3600}`)
	pipelineTestNoRequests(http)
	b, temp := pipelineTestEnvRunnerBoot(t, runner, http, config)
	b.State.ProjectSlug = "qits"
	b.State.RepositoriesRegistered = true
	b.State.RepositoryIDs["qits-projects-goservice"] = pipelineTestEnvStorageID
	return b, temp
}

func pipelineTestEnvRecordedState(t *testing.T, temp string) string {
	t.Helper()
	bytes, err := os.ReadFile(filepath.Join(temp, ".qits-bootstrap.env"))
	if err != nil {
		return ""
	}
	return string(bytes)
}

func pipelineTestEnvCalled(http *apitest.Canned, call string) bool {
	for _, c := range http.Calls {
		if c == call {
			return true
		}
	}
	return false
}

func pipelineTestEnvCount(http *apitest.Canned, call string) int {
	n := 0
	for _, c := range http.Calls {
		if c == call {
			n++
		}
	}
	return n
}

// pipelineTestEnvSubsequence is whether calls holds wanted in that order.
func pipelineTestEnvSubsequence(calls []string, wanted ...string) bool {
	i := 0
	for _, c := range calls {
		if i < len(wanted) && c == wanted[i] {
			i++
		}
	}
	return i == len(wanted)
}

func pipelineTestEnvWarned(r *recorder) bool {
	for _, line := range r.logs {
		if strings.HasPrefix(line, "!! ") {
			return true
		}
	}
	return false
}
