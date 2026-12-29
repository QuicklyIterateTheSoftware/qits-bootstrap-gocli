package phases

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// The idp-clients phase against a canned idp, a canned docker and a registry in memory: what goes
// over the wire is what a live boot would have sent, and the one call that must never go out on a
// question nobody answered is a /service-clients one (qits-5131).

const (
	seedIdpToken   = "FORM http://prod-qits-idp-goservice:8080/idp/token"
	seedIdpClients = "POST http://prod-qits-idp-goservice:8080/idp/api/service-clients"
	seedIdpIssued  = `{"access_token":"t","expires_in":60}`
	seedIdpRefusal = `{"error":"invalid_client","error_description":"client authentication failed"}`
)

// seedIdpRun is one run of the phase and what it did.
type seedIdpRun struct {
	b       *Boot
	http    *apitest.Canned
	rec     *recorder
	err     error
	written map[string]string
}

// seedIdpDocker is a docker whose service list is services and whose deployer-labelled list is
// released; taken is what nodes-control took over. No container runs.
func seedIdpDocker(services, released []string, taken ...string) proc.Runner {
	return proctest.NewScripted(func(argv []string) proc.ProcessResult {
		line := strings.Join(argv, " ")
		if strings.HasPrefix(line, "docker service ls") {
			if strings.Contains(line, "label="+PipelineDeploymentLabel) {
				return proctest.OK(released...)
			}
			if strings.Contains(line, "label="+PipelineNodesLabel) {
				return proctest.OK(taken...)
			}
			return proctest.OK(services...)
		}
		return proctest.OK()
	})
}

// seedIdpRows is a registry row for every seed client, each with its own secret.
func seedIdpRows() map[string]platform.PgIdpRow {
	rows := map[string]platform.PgIdpRow{}
	for _, app := range model.SeedIdpClientApps {
		application := model.Application(app)
		rows[application] = platform.PgIdpRow{ApplicationName: application,
			ClientID: model.WireAlias(app, "prod"), Secret: "recorded-secret-of-" + application}
	}
	return rows
}

func seedIdpPhase(t *testing.T, http *apitest.Canned, runner proc.Runner,
	rows map[string]platform.PgIdpRow, readErr error) seedIdpRun {
	t.Helper()
	b := testBoot(t, map[string]string{}, runner, http)
	s := newSeedPhases(b)
	s.idpProbePause = 0
	run := seedIdpRun{b: b, http: http, rec: &recorder{}, written: map[string]string{}}
	var mu sync.Mutex
	s.recordedIdpClients = func(_ context.Context, env string) (map[string]platform.PgIdpRow, error) {
		if env != "prod" {
			t.Errorf("rows read for %q", env)
		}
		return rows, readErr
	}
	s.recordIdpClient = func(_ context.Context, application, env, clientID, secret string) (bool, error) {
		mu.Lock()
		defer mu.Unlock()
		if env != "prod" || clientID == "" {
			t.Errorf("recorded %s under %q as %q", application, env, clientID)
		}
		run.written[application] = secret
		return true, nil
	}
	run.err = s.idpClients().Action(context.Background(), run.rec)
	return run
}

// serviceClientCalls is every call to the idp's service-client API.
func (r seedIdpRun) serviceClientCalls() []string {
	var calls []string
	for _, call := range r.http.Sent() {
		if strings.Contains(call, "/service-clients") {
			calls = append(calls, call)
		}
	}
	return calls
}

func (r seedIdpRun) tokenCalls() int {
	n := 0
	for _, call := range r.http.Sent() {
		if call == seedIdpToken {
			n++
		}
	}
	return n
}

// answers is a token door that answers each call with the next of these, and with the last one
// from then on.
func answers(responses ...api.Response) func() api.Response {
	var mu sync.Mutex
	n := 0
	return func() api.Response {
		mu.Lock()
		defer mu.Unlock()
		answer := responses[min(n, len(responses)-1)]
		n++
		return answer
	}
}

// A RECORDED SECRET THE IDP NEVER ANSWERED FOR IS NOT A STALE ONE. A dropped connection and a 503
// say nothing about the secret, so the phase asks again, and when the idp still says nothing it
// stops with nothing changed — the create, 409 and rotate it used to fall through to killed the
// secret a running service holds (qits-5131).
func TestSeedIdpAnUnclearProbeStopsThePhaseAndChangesNoSecret(t *testing.T) {
	http := apitest.New().AnswerWith(seedIdpToken, answers(
		api.Response{Status: 0, Body: "connection reset by peer"},
		api.Response{Status: 503, Body: "the idp is starting"}))
	run := seedIdpPhase(t, http, nil, seedIdpRows(), nil)
	if run.err == nil {
		t.Fatal("the phase went on")
	}
	message := run.err.Error()
	first := model.WireAlias(model.SeedIdpClientApps[0], "prod")
	for _, want := range []string{first, "503", "No secret was changed", "rerun"} {
		if !strings.Contains(strings.ToLower(message), strings.ToLower(want)) {
			t.Errorf("the error does not say %q: %s", want, message)
		}
	}
	if calls := run.serviceClientCalls(); len(calls) != 0 {
		t.Errorf("a secret was touched: %v", calls)
	}
	if run.tokenCalls() != idpProbeTries {
		t.Errorf("%d probes, want %d", run.tokenCalls(), idpProbeTries)
	}
	if len(run.written) != 0 {
		t.Errorf("rows written: %v", run.written)
	}
}

// An unclear answer is asked again, and a token on the retry is a secret that still works.
func TestSeedIdpAProbeThatAnswersOnTheRetryReusesTheRecordedSecret(t *testing.T) {
	http := apitest.New().AnswerWith(seedIdpToken, answers(
		api.Response{Status: 0, Body: "i/o timeout"},
		api.Response{Status: 200, Body: seedIdpIssued}))
	rows := seedIdpRows()
	run := seedIdpPhase(t, http, nil, rows, nil)
	if run.err != nil {
		t.Fatal(run.err)
	}
	if calls := run.serviceClientCalls(); len(calls) != 0 {
		t.Errorf("a secret was touched: %v", calls)
	}
	if want := len(model.SeedIdpClientApps) + 1; run.tokenCalls() != want {
		t.Errorf("%d probes, want %d", run.tokenCalls(), want)
	}
	for application, row := range rows {
		if got := run.b.State.ServiceClientSecrets[application]; got != row.Secret {
			t.Errorf("%s: secret %q, want the recorded one", application, got)
		}
	}
	if !slices.ContainsFunc(run.rec.logs, func(line string) bool { return strings.HasSuffix(line, " reused") }) {
		t.Errorf("no reuse said: %v", run.rec.logs)
	}
}

// THE ONE ANSWER THAT ROTATES: 401 invalid_client. The client is there (409) and its secret is a
// hash, so rotate, and the new secret is recorded and handed to the seed.
func TestSeedIdpARefusedSecretIsCreatedThenRotated(t *testing.T) {
	http := apitest.New().
		Answer(seedIdpToken, 401, seedIdpRefusal).
		Answer(seedIdpClients, 409, `{"error":"conflict"}`)
	for _, app := range model.SeedIdpClientApps {
		http.Answer(seedIdpClients+"/"+model.WireAlias(app, "prod")+"/secret", 200,
			`{"clientId":"`+model.WireAlias(app, "prod")+`","secret":"rotated-secret-of-`+model.Application(app)+`"}`)
	}
	run := seedIdpPhase(t, http, nil, seedIdpRows(), nil)
	if run.err != nil {
		t.Fatal(run.err)
	}
	var want []string
	for _, app := range model.SeedIdpClientApps {
		want = append(want, seedIdpClients, seedIdpClients+"/"+model.WireAlias(app, "prod")+"/secret")
	}
	if got := run.serviceClientCalls(); !slices.Equal(got, want) {
		t.Errorf("calls %v, want %v", got, want)
	}
	if run.tokenCalls() != len(model.SeedIdpClientApps) {
		t.Errorf("%d probes: a refusal is an answer and is not asked again", run.tokenCalls())
	}
	for _, app := range model.SeedIdpClientApps {
		application := model.Application(app)
		secret := "rotated-secret-of-" + application
		if run.written[application] != secret || run.b.State.ServiceClientSecrets[application] != secret {
			t.Errorf("%s: recorded %q, handed %q", application, run.written[application],
				run.b.State.ServiceClientSecrets[application])
		}
	}
}

// A 401 that is not invalid_client is no refusal of the secret, so it does not rotate either.
func TestSeedIdpA401WithoutInvalidClientIsNoRefusal(t *testing.T) {
	http := apitest.New().Answer(seedIdpToken, 401, `{"error":"unauthorized"}`)
	run := seedIdpPhase(t, http, nil, seedIdpRows(), nil)
	if run.err == nil || !strings.Contains(strings.ToLower(run.err.Error()), "rerun") {
		t.Fatalf("err %v", run.err)
	}
	if calls := run.serviceClientCalls(); len(calls) != 0 {
		t.Errorf("a secret was touched: %v", calls)
	}
}

// THE DEPLOYER'S CLIENT IS LEFT ALONE, both ways the deployer shows up: a service under the bare
// alias, and its release under the seed's own service name with its label. Its container holds the
// row's secret and nothing here redeploys it, so it is not probed, not created and not rotated —
// even with no row to take, and even when every other client's probe is refused.
func TestSeedIdpADeployerManagedClientIsNeitherProbedNorTouched(t *testing.T) {
	projects := model.WireAlias(model.Projects, "prod")
	deployments := model.WireAlias(model.Deployments, "prod")
	cases := map[string]struct {
		services, released, taken []string
		alias, application        string
	}{
		"a service under the bare alias": {services: []string{projects}, alias: projects,
			application: model.Application(model.Projects)},
		"a release under the seed's service name": {
			services:    []string{platform.DockerStackService(platform.DockerStack, deployments)},
			released:    []string{platform.DockerStackService(platform.DockerStack, deployments)},
			alias:       deployments,
			application: model.Application(model.Deployments)},
		"a seed service that nodes-control took over": { // qits-5767
			services:    []string{platform.DockerStackService(platform.DockerStack, deployments)},
			taken:       []string{platform.DockerStackService(platform.DockerStack, deployments)},
			alias:       deployments,
			application: model.Application(model.Deployments)},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			for _, withRow := range []bool{true, false} {
				rows := seedIdpRows()
				if !withRow {
					delete(rows, c.application)
				}
				http := apitest.New().Answer(seedIdpToken, 200, seedIdpIssued)
				run := seedIdpPhase(t, http, seedIdpDocker(c.services, c.released, c.taken...), rows, nil)
				if run.err != nil {
					t.Fatal(run.err)
				}
				if calls := run.serviceClientCalls(); len(calls) != 0 {
					t.Errorf("row %v: a secret was touched: %v", withRow, calls)
				}
				if want := len(model.SeedIdpClientApps) - 1; run.tokenCalls() != want {
					t.Errorf("row %v: %d probes, want %d", withRow, run.tokenCalls(), want)
				}
				got, held := run.b.State.ServiceClientSecrets[c.application]
				if withRow && got != rows[c.application].Secret {
					t.Errorf("the row's secret was not taken: %q", got)
				}
				if !withRow && held {
					t.Errorf("a secret from nowhere: %q", got)
				}
				if !slices.ContainsFunc(run.rec.logs, func(line string) bool {
					return strings.Contains(line, c.alias) && strings.Contains(line, "the deployer's")
				}) {
					t.Errorf("not said: %v", run.rec.logs)
				}
			}
		})
	}
}

// The deployer-managed check asks pipelineSeedPlan, which walks the seed stack: a seed client
// outside it would never read as the deployer's by its bare alias.
func TestSeedIdpEverySeedClientIsASeedStackService(t *testing.T) {
	for _, app := range model.SeedIdpClientApps {
		if !slices.Contains(model.SeedStack, app) {
			t.Errorf("%s is no seed stack service", app)
		}
	}
}

// A REGISTRY THAT DID NOT ANSWER IS NO EMPTY REGISTRY. Read as one, every client went create, 409
// and rotate; now the phase stops before it asks the idp anything.
func TestSeedIdpARegistryThatCannotBeReadStopsThePhaseBeforeAnyClientCall(t *testing.T) {
	http := apitest.New().Answer(seedIdpToken, 200, seedIdpIssued)
	cause := errors.New("connection refused")
	run := seedIdpPhase(t, http, nil, nil, cause)
	if run.err == nil || !errors.Is(run.err, cause) {
		t.Fatalf("err %v", run.err)
	}
	if !strings.Contains(strings.ToLower(run.err.Error()), "rerun") {
		t.Errorf("no way on: %v", run.err)
	}
	if sent := run.http.Sent(); len(sent) != 0 {
		t.Errorf("the idp was asked: %v", sent)
	}
}

// A cold machine: no rows, so every client is created and recorded.
func TestSeedIdpNoRowCreatesTheClient(t *testing.T) {
	http := apitest.New().Answer(seedIdpClients, 201, `{"clientId":"c","secret":"created-secret-long"}`)
	run := seedIdpPhase(t, http, nil, map[string]platform.PgIdpRow{}, nil)
	if run.err != nil {
		t.Fatal(run.err)
	}
	if run.tokenCalls() != 0 {
		t.Errorf("%d probes with nothing recorded", run.tokenCalls())
	}
	if got := len(run.serviceClientCalls()); got != len(model.SeedIdpClientApps) {
		t.Errorf("%d creates", got)
	}
	if len(run.written) != len(model.SeedIdpClientApps) {
		t.Errorf("recorded %v", run.written)
	}
}
