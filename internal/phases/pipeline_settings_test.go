//go:build port_pipeline || pipeline_s3

package phases

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

func pipelineTestEnvPuts(http *apitest.Canned) []string {
	var puts []string
	for _, call := range http.Calls {
		if strings.HasPrefix(call, "PUT ") {
			puts = append(puts, call)
		}
	}
	return puts
}

// THE SETTINGS GO TO THE DEPLOYER'S PUT DOOR, ONE ROW EACH, UNDER THE BOOTSTRAP'S OWN BEARER — AND
// NO VALUE REACHES THE SCREEN. The deployer takes every deployment's environment from these rows,
// so a phase that wrote them anywhere else, or printed a secret while doing it, would be the two
// failures this phase exists to avoid.
func TestPipelineTheSettingsArePutOneRowEachAndNoValueIsPrinted(t *testing.T) {
	ctx := context.Background()
	http := pipelineCommissioning(apitest.New())
	b, temp := pipelineTestEnvRunnerBoot(t, nil, http, map[string]string{"QITS_DOMAIN": "qits-dev.eu",
		"QITS_PUBLIC_IP": "203.0.113.7"})
	b.State.PgSuperuserPassword = "pg-superuser-secret"
	base := b.Config.PlatformDeploymentsURL() + "/api/settings/"
	// No QITS_ACME_MODE is set, so this run keeps the config's own default, staging: that is
	// the mode qits-certificates is told. It is the writer from the start, and no edge is
	// deployed, so no edge row is written (qits-3273).
	for _, row := range []string{"qits-deployments-goservice/prod/QITS_DOMAIN",
		"qits-deployments-goservice/prod/QITS_PLATFORM_DEPLOYMENTS_POSTGRES_ADMIN_PASSWORD",
		"qits-deployments-goservice/prod/QITS_PLATFORM_DEPLOYMENTS_REGISTRY_AUTH",
		"qits-certificates-goservice/prod/QITS_CERTIFICATES_ACME_WRITER",
		"qits-certificates-goservice/prod/QITS_CERTIFICATES_ACME_MODE",
		"qits-certificates-goservice/prod/QITS_CERTIFICATES_ACME_EMAIL",
		// The Go registry copies nothing from the Java one (qits-3560).
		"qits-artifacts-goservice/prod/QITS_ARTIFACTS_JAVA_ORIGIN",
		"qits-githost-goservice/prod/QITS_REPOSITORIES_GIT_PUSH_TOKEN",
		// The Go qits-projects owns its work and names its events plainly (qits-3398).
		"qits-projects-goservice/prod/QITS_PROJECTS_DESKS_OWNED",
		"qits-projects-goservice/prod/QITS_PROJECTS_DISPATCH_OWNED",
		"qits-projects-goservice/prod/QITS_EVENTSTREAM_NAME_PREFIX",
		// qits-release waits for a step's start (qits-4061).
		"qits-release/prod/QITS_RELEASE_STEP_START_TIMEOUT",
		"qits-release/prod/QITS_RELEASE_DEPLOYMENTS_URL",
		// The sealing key, made on this first run and recorded (qits-2397).
		"qits-release/prod/QITS_RELEASE_SEALING_KEY",
		// qits-dns writes the zone (qits-3256, D6).
		"qits-dns/prod/QITS_DNS_ZONE_MODE",
		// No bump request of its own during the train (qits-4838).
		"qits-maintenance-goservice/prod/" + PipelineBumpQuietHours,
		// No clean-up during the train (qits-4849).
		"qits-orchestrator-goservice/prod/" + PipelineCleanupEnabled} {
		http.Answer("PUT "+base+row, 200, "{}")
	}
	listing := strings.TrimSuffix(base, "/")
	for _, held := range []string{"qits-maintenance-goservice", "qits-orchestrator-goservice"} {
		http.Answer("GET "+listing+"?application="+held+"&environment=prod", 200, `{"settings":[]}`)
	}
	pc := &recorder{}

	if err := newPipelinePhases(b).deploymentSettings().Action(ctx, pc); err != nil {
		t.Fatal(err)
	}

	puts := pipelineTestEnvPuts(http)
	if len(puts) != 17 {
		t.Fatalf("%d puts: %v", len(puts), puts)
	}
	for _, put := range puts {
		if !strings.HasPrefix(put, "PUT "+base) {
			t.Errorf("put elsewhere: %s", put)
		}
	}
	recorded := platform.NewBootstrapState(filepath.Join(temp, platform.BootstrapStateFileName))
	if err := recorded.Read(); err != nil {
		t.Fatal(err)
	}
	sealingKey, ok := recorded.Value(platform.BootstrapReleaseSealingKey)
	if !ok {
		t.Fatal("no sealing key recorded")
	}
	for row, body := range map[string]string{
		"qits-release/prod/QITS_RELEASE_SEALING_KEY":                                        `{"value":"` + sealingKey + `","secret":true}`,
		"qits-release/prod/QITS_RELEASE_STEP_START_TIMEOUT":                                 `{"value":"1800s","secret":false}`,
		"qits-projects-goservice/prod/QITS_EVENTSTREAM_NAME_PREFIX":                         `{"value":" ","secret":false}`,
		"qits-artifacts-goservice/prod/QITS_ARTIFACTS_JAVA_ORIGIN":                          `{"value":"off","secret":false}`,
		"qits-certificates-goservice/prod/QITS_CERTIFICATES_ACME_WRITER":                    `{"value":"true","secret":false}`,
		"qits-certificates-goservice/prod/QITS_CERTIFICATES_ACME_MODE":                      `{"value":"staging","secret":false}`,
		"qits-dns/prod/QITS_DNS_ZONE_MODE":                                                  `{"value":"write","secret":false}`,
		"qits-deployments-goservice/prod/QITS_PLATFORM_DEPLOYMENTS_POSTGRES_ADMIN_PASSWORD": `{"value":"pg-superuser-secret","secret":true}`,
		"qits-maintenance-goservice/prod/" + PipelineBumpQuietHours:                         `{"value":"00:00-12:00,12:00-00:00","secret":false}`,
		"qits-orchestrator-goservice/prod/" + PipelineCleanupEnabled:                        `{"value":"F","secret":false}`,
		"qits-deployments-goservice/prod/QITS_DOMAIN":                                       `{"value":"qits-dev.eu","secret":false}`,
	} {
		if got := http.Bodies["PUT "+base+row]; got != body {
			t.Errorf("%s: %s, want %s", row, got, body)
		}
	}
	for _, put := range puts {
		// No row for the postgres server itself: the deployer injects its password (qits-4323).
		if strings.Contains(put, "/qits-edge/") || strings.Contains(put, "/qits-oci-postgresql") {
			t.Errorf("unexpected %s", put)
		}
	}
	if got := http.Headers["PUT "+base+"qits-deployments-goservice/prod/QITS_DOMAIN"]["Authorization"]; got != "Bearer publish-token" {
		t.Errorf("authorization %q", got)
	}
	lines := strings.Join(pc.logs, "\n")
	for _, secret := range []string{"pg-superuser-secret", b.Config.PushToken, sealingKey} {
		if strings.Contains(lines, secret) {
			t.Errorf("printed %q", secret)
		}
	}
	if !strings.Contains(lines, "qits-deployments-goservice QITS_PLATFORM_DEPLOYMENTS_POSTGRES_ADMIN_PASSWORD (secret)") {
		t.Errorf("no secret row line:\n%s", lines)
	}
	if note := pc.notes[len(pc.notes)-1]; note != "15 settings" {
		t.Errorf("note %q", note)
	}

	// A rerun writes the same sealing key: a different one would leave the sealed signing
	// key unreadable. What a stopped run held back is held still: its row is there, and it is
	// not written again.
	for _, held := range [][2]string{{"qits-maintenance-goservice", PipelineBumpQuietHours},
		{"qits-orchestrator-goservice", PipelineCleanupEnabled}} {
		http.Answer("GET "+listing+"?application="+held[0]+"&environment=prod", 200,
			`{"settings":[{"key":"`+held[1]+`","value":"x","secret":false}]}`)
	}
	http.Calls = nil
	if err := newPipelinePhases(b).deploymentSettings().Action(ctx, &recorder{}); err != nil {
		t.Fatal(err)
	}
	if puts := pipelineTestEnvPuts(http); len(puts) != 15 {
		t.Errorf("rerun: %d puts", len(puts))
	}
	if !strings.Contains(http.Bodies["PUT "+base+"qits-release/prod/QITS_RELEASE_SEALING_KEY"], sealingKey) {
		t.Error("the rerun wrote another sealing key")
	}

	// Both services deployed: the platform is through its train, and nothing is held.
	http.Calls = nil
	whole, _ := pipelineTestEnvRunnerBoot(t, pipelineTestEnvDeployDocker(nil), http,
		map[string]string{"QITS_DOMAIN": "qits-dev.eu", "QITS_PUBLIC_IP": "203.0.113.7"})
	whole.State.PgSuperuserPassword = "pg-superuser-secret"
	for _, held := range []string{"qits-maintenance-goservice", "qits-orchestrator-goservice"} {
		http.Answer("GET "+listing+"?application="+held+"&environment=prod", 200, `{"settings":[]}`)
	}
	if err := newPipelinePhases(whole).deploymentSettings().Action(ctx, &recorder{}); err != nil {
		t.Fatal(err)
	}
	if puts := pipelineTestEnvPuts(http); len(puts) != 15 {
		t.Errorf("deployed: %d puts", len(puts))
	}
}

func TestPipelineARefusedSettingStopsTheBootWithoutEchoingTheRow(t *testing.T) {
	http := pipelineCommissioning(apitest.New())
	b, _ := pipelineTestEnvRunnerBoot(t, nil, http, map[string]string{"QITS_DOMAIN": "qits-dev.eu",
		"QITS_PUBLIC_IP": "203.0.113.7"})
	b.State.PgSuperuserPassword = "pg-superuser-secret"
	base := b.Config.PlatformDeploymentsURL() + "/api/settings/"
	http.Answer("PUT "+base+"qits-deployments-goservice/prod/QITS_DOMAIN", 403, `{"value":"qits-dev.eu"}`)

	err := newPipelinePhases(b).deploymentSettings().Action(context.Background(), &recorder{})
	if err == nil {
		t.Fatal("no error")
	}
	if !strings.Contains(err.Error(), "qits-deployments-goservice QITS_DOMAIN") ||
		!strings.Contains(err.Error(), "HTTP 403") || strings.Contains(err.Error(), `qits-dev.eu"`) {
		t.Errorf("error %q", err)
	}
}

// --- the environment ----------------------------------------------------------------------------

// The listing has no ids: the environment is found, and named, by its name (qits-4900).
func TestPipelineAnEnvironmentThatStandsIsReconciledByItsName(t *testing.T) {
	http := apitest.New().
		Answer("GET "+pipelineTestEnvEnvironments, 200, `{"environments":[{"name":"prod","platform":true}]}`).
		Answer("PATCH "+pipelineTestEnvEnvironments+"/prod", 200, "{}")
	b, _ := pipelineTestEnvDeployBoot(t, pipelineTestEnvDeployDocker(nil), http, nil)

	if err := newPipelinePhases(b).environment().Action(context.Background(), &recorder{}); err != nil {
		t.Fatal(err)
	}

	if got := http.Bodies["PATCH "+pipelineTestEnvEnvironments+"/prod"]; got != `{"platform":true}` {
		t.Errorf("patch %q", got)
	}
	if pipelineTestEnvCalled(http, "POST "+pipelineTestEnvEnvironments) {
		t.Error("created")
	}
}

// A 409 is an environment made since the listing: listed again, then reconciled.
func TestPipelineAnEnvironmentIsCreatedAndOneMadeMeanwhileIsReconciled(t *testing.T) {
	for _, status := range []int{201, 409} {
		http := apitest.New().
			Answer("POST "+pipelineTestEnvEnvironments, status, "{}").
			Answer("PATCH "+pipelineTestEnvEnvironments+"/prod", 200, "{}")
		http.AnswerWith("GET "+pipelineTestEnvEnvironments, func() api.Response {
			if pipelineTestEnvCalled(http, "POST "+pipelineTestEnvEnvironments) {
				return api.Response{Status: 200, Body: `{"environments":[{"name":"prod","platform":true}]}`}
			}
			return api.Response{Status: 200, Body: `{"environments":[]}`}
		})
		b, _ := pipelineTestEnvDeployBoot(t, pipelineTestEnvDeployDocker(nil), http, nil)

		if err := newPipelinePhases(b).environment().Action(context.Background(), &recorder{}); err != nil {
			t.Fatalf("%d: %v", status, err)
		}

		if got := pipelineTestEnvCalled(http, "PATCH "+pipelineTestEnvEnvironments+"/prod"); got != (status == 409) {
			t.Errorf("%d: patched %v", status, got)
		}
	}
}

// --- the bumps qits-maintenance opens by itself (qits-4838) ---------------------------------

const (
	pipelineTestEnvBumpRows = "GET " + pipelineTestEnvSettings + "?application=qits-maintenance-goservice&environment=prod"
	pipelineTestEnvBumpRow  = pipelineTestEnvSettings + "/qits-maintenance-goservice/prod/" +
		"QITS_MAINTENANCE_BUMP_DISPATCH_QUIET_HOURS"
	pipelineTestEnvCleanupRows = "GET " + pipelineTestEnvSettings + "?application=qits-orchestrator-goservice&environment=prod"
	pipelineTestEnvCleanupRow  = pipelineTestEnvSettings + "/qits-orchestrator-goservice/prod/" + PipelineCleanupEnabled
)

func pipelineTestEnvBumpRowOf(value string) string {
	return `{"settings":[{"key":"QITS_MAINTENANCE_BUMP_DISPATCH_QUIET_HOURS","value":"` + value +
		`","secret":false}]}`
}

// pipelineTestEnvRedeployed answers the deployment listing: app live at the release, and outcome
// once it is handed over again.
func pipelineTestEnvRedeployed(http *apitest.Canned, application, outcome string) {
	http.AnswerWith(pipelineTestEnvDeployments, func() api.Response {
		if pipelineTestEnvCalled(http, pipelineTestEnvDoor) {
			return pipelineTestEnvDeploymentsOf(pipelineTestEnvRow("d-2", application, pipelineTestEnvRelease, outcome, "c.2"))
		}
		return pipelineTestEnvDeploymentsOf(pipelineTestEnvRow("d-1", application, pipelineTestEnvRelease, "ACTIVE", "c.1"))
	})
}

// pipelineTestEnvBumpsBoot is bumpsBoot: qits-maintenance live at the release, and outcome once it
// is handed over again.
func pipelineTestEnvBumpsBoot(t *testing.T, http *apitest.Canned, outcome string) *Boot {
	pipelineTestEnvRedeployed(http, "qits-maintenance-goservice", outcome)
	http.Answer(pipelineTestEnvDoor, 202, "").Answer("PUT "+pipelineTestEnvBumpRow, 200, "{}").
		Answer("DELETE "+pipelineTestEnvBumpRow, 204, "")
	b, _ := pipelineTestEnvDeployBoot(t, pipelineTestEnvDeployDocker(nil), http, nil)
	b.State.RepositoryIDs["qits-maintenance-goservice"] = "s-maintenance"
	return b
}

// AFTER THE TRAIN THE HELD BUMPS BEGIN: the setting is opened, the version that runs is deployed
// again so that it is read, and only then the row goes. The second value is what a run that stopped
// between the two leaves behind.
func TestPipelineTheHeldBumpsBeginWithANewDeploymentOfTheVersionThatRuns(t *testing.T) {
	for _, left := range []string{PipelineBumpsHeld, PipelineBumpsOpen} {
		http := apitest.New().Answer(pipelineTestEnvBumpRows, 200, pipelineTestEnvBumpRowOf(left))

		if err := newPipelinePhases(pipelineTestEnvBumpsBoot(t, http, "ACTIVE")).bumpsOn().
			Action(context.Background(), &recorder{}); err != nil {
			t.Fatal(err)
		}

		if !pipelineTestEnvSubsequence(http.Calls, "PUT "+pipelineTestEnvBumpRow, pipelineTestEnvDoor,
			pipelineTestEnvDeployments, "DELETE "+pipelineTestEnvBumpRow) {
			t.Errorf("%q: calls %v", left, http.Calls)
		}
		if got := http.Bodies["PUT "+pipelineTestEnvBumpRow]; got != `{"value":" ","secret":false}` {
			t.Errorf("put %q", got)
		}
		door := http.Bodies[pipelineTestEnvDoor]
		if !strings.Contains(door, `"application":"qits-maintenance-goservice"`) ||
			!strings.Contains(door, `"version":"`+pipelineTestEnvRelease+`"`) {
			t.Errorf("door %s", door)
		}
	}
}

// A deployment that fails keeps the row, so a rerun does it again.
func TestPipelineAFailedDeploymentKeepsTheBumpsRowForTheNextRun(t *testing.T) {
	http := apitest.New().Answer(pipelineTestEnvBumpRows, 200, pipelineTestEnvBumpRowOf(PipelineBumpsHeld))
	b := pipelineTestEnvBumpsBoot(t, http, "FAILED")
	pc := &recorder{}

	if err := newPipelinePhases(b).bumpsOn().Action(context.Background(), pc); err != nil {
		t.Fatal(err)
	}

	// A warning and no stop: the summary after it holds the way to the first login.
	if !pipelineTestEnvLogged(pc, "!! ", "Rerun to try again") {
		t.Errorf("logs %v", pc.logs)
	}
	if pipelineTestEnvCalled(http, "DELETE "+pipelineTestEnvBumpRow) {
		t.Error("the row went")
	}
}

// Quiet hours a person set, and none at all: nothing is written and nothing is deployed.
func TestPipelineAnInstallationsOwnQuietHoursStay(t *testing.T) {
	for _, rows := range []string{pipelineTestEnvBumpRowOf("22:00-06:00"), `{"settings":[]}`} {
		http := apitest.New().Answer(pipelineTestEnvBumpRows, 200, rows)
		b := pipelineTestEnvBumpsBoot(t, http, "ACTIVE")

		err := newPipelinePhases(b).bumpsOn().Action(context.Background(), &recorder{})
		if _, skipped := engine.IsSkip(err); !skipped {
			t.Errorf("%s: %v", rows, err)
		}
		for _, call := range http.Calls {
			if call != pipelineTestEnvBumpRows && call != "FORM http://prod-qits-idp-goservice:8080/idp/token" {
				t.Errorf("%s: called %s", rows, call)
			}
		}
	}
}

func pipelineTestEnvCleanupBoot(t *testing.T, http *apitest.Canned, value *string, outcome string) *Boot {
	rows := `{"settings":[]}`
	if value != nil {
		rows = `{"settings":[{"key":"` + PipelineCleanupEnabled + `","value":"` + *value + `","secret":false}]}`
	}
	http.Answer(pipelineTestEnvCleanupRows, 200, rows)
	pipelineTestEnvRedeployed(http, "qits-orchestrator-goservice", outcome)
	http.Answer(pipelineTestEnvDoor, 202, "").Answer("PUT "+pipelineTestEnvCleanupRow, 200, "{}").
		Answer("DELETE "+pipelineTestEnvCleanupRow, 204, "")
	b, _ := pipelineTestEnvDeployBoot(t, pipelineTestEnvDeployDocker(nil), http, nil)
	b.State.RepositoryIDs["qits-orchestrator-goservice"] = "s-orchestrator"
	return b
}

// AFTER THE TRAIN THE CLEAN-UP RUNS AGAIN (qits-4849), from the held value and from the one a
// stopped run left. A deployment that fails keeps the row for the next run.
func TestPipelineTheHeldCleanupBeginsWithANewDeploymentOfTheVersionThatRuns(t *testing.T) {
	for _, left := range []string{PipelineCleanupHeld, PipelineCleanupOpen} {
		http := apitest.New()

		if err := newPipelinePhases(pipelineTestEnvCleanupBoot(t, http, &left, "ACTIVE")).cleanupOn().
			Action(context.Background(), &recorder{}); err != nil {
			t.Fatal(err)
		}

		if !pipelineTestEnvSubsequence(http.Calls, "PUT "+pipelineTestEnvCleanupRow, pipelineTestEnvDoor,
			pipelineTestEnvDeployments, "DELETE "+pipelineTestEnvCleanupRow) {
			t.Errorf("%q: calls %v", left, http.Calls)
		}
		if got := http.Bodies["PUT "+pipelineTestEnvCleanupRow]; got != `{"value":"T","secret":false}` {
			t.Errorf("put %q", got)
		}
		door := http.Bodies[pipelineTestEnvDoor]
		if !strings.Contains(door, `"application":"qits-orchestrator-goservice"`) ||
			!strings.Contains(door, `"version":"`+pipelineTestEnvRelease+`"`) {
			t.Errorf("door %s", door)
		}
	}
	http := apitest.New()
	pc := &recorder{}
	held := PipelineCleanupHeld
	if err := newPipelinePhases(pipelineTestEnvCleanupBoot(t, http, &held, "FAILED")).cleanupOn().
		Action(context.Background(), pc); err != nil {
		t.Fatal(err)
	}
	if !pipelineTestEnvLogged(pc, "!! ", "still starts no clean-up") {
		t.Errorf("logs %v", pc.logs)
	}
	if pipelineTestEnvCalled(http, "DELETE "+pipelineTestEnvCleanupRow) {
		t.Error("the row went")
	}
}

// A clean-up a person switched off stays off, and none held back is nothing to do.
func TestPipelineAnInstallationsOwnCleanupSettingStays(t *testing.T) {
	no, yes := "false", "true"
	for _, value := range []*string{&no, &yes, nil} {
		http := apitest.New()
		b := pipelineTestEnvCleanupBoot(t, http, value, "ACTIVE")

		err := newPipelinePhases(b).cleanupOn().Action(context.Background(), &recorder{})
		if _, skipped := engine.IsSkip(err); !skipped {
			t.Errorf("%v: %v", value, err)
		}
		for _, call := range []string{"PUT " + pipelineTestEnvCleanupRow, "DELETE " + pipelineTestEnvCleanupRow,
			pipelineTestEnvDoor} {
			if pipelineTestEnvCalled(http, call) {
				t.Errorf("called %s", call)
			}
		}
	}
}

// pipelineTestEnvLogged is whether a line starts with prefix and contains text.
func pipelineTestEnvLogged(pc *recorder, prefix, text string) bool {
	for _, line := range pc.logs {
		if strings.HasPrefix(line, prefix) && strings.Contains(line, text) {
			return true
		}
	}
	return false
}
