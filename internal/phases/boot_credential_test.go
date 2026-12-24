package phases

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
)

// Not in the Java tests: a token that cannot be had is the Java's IllegalStateException, carried
// by the clients with its own reason, and tolerated exactly where the Java caught it.

// bootTestMints answers the idp's token door with a token for the first `good` mints and a refusal
// after. expires_in 60 is the token margin, so every call mints again rather than reuse one.
func bootTestMints(http *apitest.Canned, url string, good int) {
	var mu sync.Mutex
	n := 0
	http.AnswerWith("FORM "+url+"/token", func() api.Response {
		mu.Lock()
		defer mu.Unlock()
		n++
		if n <= good {
			return api.Response{Status: 200, Body: `{"access_token":"minted","expires_in":60}`}
		}
		return api.Response{Status: 401, Body: `{"error":"invalid_client"}`}
	})
}

// Every bearer-only client says WHY there is no bearer — Boot.platformToken's own reason — and not
// the generic "none was minted".
func TestBootABearerOnlyClientSaysWhyThereIsNoBearer(t *testing.T) {
	ctx := context.Background()
	http := apitest.New()
	b := testBoot(t, map[string]string{}, nil, http)
	noSecret := "no secret for the prod-qits-bootstrap client — .qits-bootstrap.env and the running idp disagree"
	calls := map[string]func() error{
		"deployments":  func() error { _, err := b.Pd.Health(ctx); return err },
		"release":      func() error { _, err := b.Release.Requests(ctx, "x"); return err },
		"maintenance":  func() error { _, err := b.Maintenance.Repository(ctx, "x"); return err },
		"projects":     func() error { _, err := b.Projects.Projects(ctx); return err },
		"system":       func() error { _, err := b.System.Health(ctx); return err },
		"githost":      func() error { _, err := b.Githost.RepositoryByName(ctx, "qits", "x"); return err },
		"certificates": func() error { _, err := b.Certificates.PublicCertificateStatus(ctx); return err },
	}
	for name, call := range calls {
		err := call()
		var none *api.NoCredential
		if !errors.As(err, &none) || err.Error() != noSecret {
			t.Errorf("%s: %v", name, err)
		}
	}

	b.State.BootstrapClientID, b.State.BootstrapSecret = "prod-qits-bootstrap", "boot"
	bootTestMints(http, b.Config.IdpDialURL(), 0)
	_, err := b.Pd.Health(ctx)
	if !api.IllegalState(err) || !strings.HasPrefix(err.Error(), "the idp issued no token for prod-qits-bootstrap") {
		t.Errorf("refused: %v", err)
	}
	// None of them went out with a blank bearer.
	for _, call := range http.Calls {
		if !strings.HasPrefix(call, "FORM ") {
			t.Errorf("sent %s", call)
		}
	}
}

// A store read whose token the idp refuses is not sent bare: the Java's storeReadAuthorization
// threw.
func TestBootAStoreReadWhoseTokenIsRefusedIsNotSentBare(t *testing.T) {
	http := apitest.New().Answer("GET http://prod-qits-idp-goservice:8080/idp/q/health/ready", 200, "")
	b := testBoot(t, map[string]string{"QITS_MACHINE_AUTH": "1"}, nil, http)
	b.State.BootstrapClientID, b.State.BootstrapSecret = "prod-qits-bootstrap", "boot"
	bootTestMints(http, b.Config.IdpDialURL(), 0)

	_, err := b.Artifacts.DaemonPublished(context.Background(), "qits", "1.0")
	if !api.IllegalState(err) || !strings.HasPrefix(err.Error(), "the idp issued no token for prod-qits-bootstrap") {
		t.Errorf("err %v", err)
	}
	for _, call := range http.Calls {
		if strings.HasPrefix(call, "HEAD ") {
			t.Errorf("read sent bare: %s", call)
		}
	}
}

// The seed deploy's wait keeps waiting through a refused mint, as missedDeployment's catch
// (IllegalStateException) does: the idp blinks across a seed restart.
func TestPipelineTheSeedDeployWaitKeepsWaitingThroughARefusedMint(t *testing.T) {
	http := apitest.New()
	http.Answer(pipelineTestEnvDeployments, 200, pipelineTestEnvDeploymentsOf(
		pipelineTestEnvRow("d-1", "qits-system-go", pipelineTestEnvRelease, "ACTIVE", "prod-qits-system-go.1")).Body)
	b, _ := pipelineTestEnvDeployBoot(t, pipelineTestEnvDeployDocker(nil), http, nil)
	// Refused twice, then minted.
	var mu sync.Mutex
	n := 0
	http.AnswerWith("FORM "+b.Config.IdpDialURL()+"/token", func() api.Response {
		mu.Lock()
		defer mu.Unlock()
		n++
		if n <= 2 {
			return api.Response{Status: 503, Body: "starting"}
		}
		return api.Response{Status: 200, Body: `{"access_token":"minted","expires_in":3600}`}
	})
	pc := &recorder{}

	missed, err := newPipelinePhases(b).missedDeployment(context.Background(), pc, "qits-system-go",
		pipelineTestEnvRelease, deploymentBaseline{})
	if err != nil || missed != "" {
		t.Fatalf("missed %q, err %v", missed, err)
	}
	if n < 3 {
		t.Errorf("minted %d times", n)
	}
}

// With no earlier deployment the baseline matches no row — not even one with a blank id. Java's
// baseline is null there.
func TestPipelineNoEarlierDeploymentIsABaselineThatMatchesNoRow(t *testing.T) {
	http := apitest.New()
	http.Answer(pipelineTestEnvDeployments, 200, pipelineTestEnvDeploymentsOf(
		pipelineTestEnvRow("", "qits-system-go", pipelineTestEnvRelease, "ACTIVE", "prod-qits-system-go.1")).Body)
	b, _ := pipelineTestEnvDeployBoot(t, pipelineTestEnvDeployDocker(nil), http, nil)

	missed, err := newPipelinePhases(b).missedDeployment(context.Background(), &recorder{}, "qits-system-go",
		pipelineTestEnvRelease, deploymentBaseline{})
	if err != nil || missed != "" {
		t.Fatalf("missed %q, err %v", missed, err)
	}
	// An earlier row with that blank id is stale, and the wait runs out on it.
	missed, err = newPipelinePhases(b).missedDeployment(context.Background(), &recorder{}, "qits-system-go",
		pipelineTestEnvRelease, deploymentBaseline{id: "", held: true})
	if err == nil && missed == "" {
		t.Error("a stale row ended the wait")
	}
}

// startAgain warns when the live deployment cannot be read for want of a token, as the Java's
// catch (IllegalStateException unread) does.
func TestPipelineStartAgainWarnsWhenTheIdpRefusesTheMint(t *testing.T) {
	http := apitest.New()
	b, _ := pipelineTestEnvRunnerBoot(t, nil, http, nil)
	listing := b.Config.PlatformDeploymentsURL() + "/api/settings"
	http.Answer("GET "+listing+"?application=qits-maintenance-goservice&environment=prod", 200,
		`{"settings":[{"key":"`+PipelineBumpQuietHours+`","value":"`+PipelineBumpsHeld+`","secret":false}]}`)
	// The setting is read with a token, the live deployment is not.
	bootTestMints(http, b.Config.IdpDialURL(), 1)
	pc := &recorder{}

	if err := newPipelinePhases(b).startAgain(context.Background(), pc, pipelineBumps, ""); err != nil {
		t.Fatal(err)
	}
	want := "!! the idp issued no token for prod-qits-bootstrap"
	suffix := ", so qits-maintenance-goservice still opens no bump request by itself. Rerun to try again"
	if len(pc.logs) != 1 || !strings.HasPrefix(pc.logs[0], want) || !strings.HasSuffix(pc.logs[0], suffix) {
		t.Errorf("logs %q", pc.logs)
	}
}

// A refused registration whose re-read by name has no token says what the registration answered
// first, as PipelinePhases.register's catch (IllegalStateException unreadable) does.
func TestPipelineARefusedRegistrationWhoseReReadHasNoTokenSaysWhatItAnswered(t *testing.T) {
	http := apitest.New()
	b, _ := pipelineTestEnvRunnerBoot(t, nil, http, nil)
	http.Answer("POST "+b.Config.GitHostAPIURL()+"/api/projects/qits/repositories/adopt", 409, `{"error":"taken"}`)
	bootTestMints(http, b.Config.IdpDialURL(), 1)

	err := newPipelinePhases(b).register(context.Background(), &recorder{}, "qits", "qits-idp-goservice", "r-1")
	if err == nil {
		t.Fatal("no error")
	}
	prefix := "registering qits-idp-goservice (/git/r-1) at the git host under project qits answered 409"
	if !strings.HasPrefix(err.Error(), prefix) || !strings.Contains(err.Error(), ". the idp issued no token for prod-qits-bootstrap") {
		t.Errorf("err %v", err)
	}
}
