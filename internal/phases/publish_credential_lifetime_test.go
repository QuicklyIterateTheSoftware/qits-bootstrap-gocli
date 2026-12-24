package phases

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
)

// HOW LONG THE BOOTSTRAP'S PUBLISHING IDENTITY LIVES, ON THE TWO PATHS A BOOT TAKES.
//
// Only CI may publish to qits-artifacts (user ruling 2026-09-13). The bootstrap holds the one
// exception, and nothing at the idp bounds it: what bounds it is this program handing the
// credential back. The good path is a phase of its own, straight after the last publish; the other
// path is the one that matters, because a publish that FAILED ends the run before that phase is
// reached, and a credential nobody can see is exactly the failure the ruling exists to prevent.
// Java: PublishCredentialLifetimeTest.

const fakeIdpIssuer = "http://qits-idp:8080/idp"

// fakeIdp is the idp as this test needs it: it commissions, it mints, and it remembers what came
// back.
type fakeIdp struct {
	mu           sync.Mutex
	deleted      []string
	unhealthy    bool
	commission   int
	commissioned int
}

func newFakeIdp() *fakeIdp { return &fakeIdp{commission: 201} }

func (f *fakeIdp) Get(_ context.Context, url string, _ map[string]string) api.Response {
	if strings.HasSuffix(url, "/q/health/ready") && !f.unhealthy {
		return api.Response{Status: 200}
	}
	return api.Response{Status: 503, Body: "down"}
}

func (f *fakeIdp) Head(context.Context, string, map[string]string) api.Response {
	return api.Response{Status: 500, Body: "unexpected HEAD"}
}

func (f *fakeIdp) PostJSON(context.Context, string, string, map[string]string) api.Response {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.commission != 201 {
		return api.Response{Status: f.commission, Body: "refused"}
	}
	f.commissioned++
	return api.Response{Status: 201, Body: `{"clientId":"dyn-bootstrap-publish-prod-qits-boot-abc","secret":"issued"}`}
}

func (f *fakeIdp) PostForm(context.Context, string, string, string, map[string]string) api.Response {
	return api.Response{Status: 200, Body: `{"access_token":"minted","expires_in":3600}`}
}

func (f *fakeIdp) Delete(_ context.Context, url string, _ map[string]string) api.Response {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, url[strings.LastIndex(url, "/")+1:])
	return api.Response{Status: 204}
}

func (f *fakeIdp) PatchJSON(context.Context, string, string, map[string]string) api.Response {
	return api.Response{Status: 500, Body: "unexpected PATCH"}
}

func (f *fakeIdp) PutJSON(context.Context, string, string, map[string]string) api.Response {
	return api.Response{Status: 500, Body: "unexpected PUT"}
}

func (f *fakeIdp) PutFile(context.Context, string, string, time.Duration, map[string]string) api.Response {
	return api.Response{Status: 500, Body: "unexpected PUT"}
}

// holdingBoot is a boot holding a credential that has already minted a bearer — as a publish
// leaves it.
func holdingBoot(t *testing.T, idp *fakeIdp) *Boot {
	t.Helper()
	b := testBoot(t, map[string]string{}, nil, nil)
	credential := api.NewBootstrapPublishCredential(idp, api.NewIdpAPI(idp, fakeIdpIssuer), fakeIdpIssuer,
		"prod-qits-bootstrap", "boot", "prod-qits-bootstrap", PlatformAudience)
	if _, err := credential.Bearer(context.Background()); err != nil {
		t.Fatal(err)
	}
	b.publishCredential = credential
	return b
}

// dialling is a boot whose idp is the fake, dialled for real through PublishAuthorization.
func dialling(t *testing.T, idp *fakeIdp, env map[string]string) *Boot {
	t.Helper()
	b := testBoot(t, env, nil, idp)
	b.State.BootstrapClientID = "prod-qits-bootstrap"
	b.State.BootstrapSecret = "boot"
	return b
}

func run(b *Boot, phases ...engine.Phase) engine.RunResult {
	return b.RunPhases(context.Background(), engine.NewPhaseEngine(silentUi{}), phases)
}

// A run that failed in a publish still hands the credential back on its way out.
func TestPublishCredentialARunThatDiedInAPublishHandsTheCredentialBackAnyway(t *testing.T) {
	idp := newFakeIdp()
	b := holdingBoot(t, idp)
	result := run(b,
		engine.Phase{ID: "publish-something", Title: "publish", Action: func(context.Context, engine.PhaseContext) error {
			return errors.New("the store refused the upload")
		}},
		engine.Phase{ID: "publish-credential-release", Title: "hand it back", Action: func(ctx context.Context, _ engine.PhaseContext) error {
			b.ReleasePublishCredential(ctx)
			return nil
		}})
	// The run ended at the failure — the hand-back phase never ran — and the credential went back
	// anyway.
	if result.ExitCode != 2 || len(result.Outcomes) != 1 {
		t.Fatalf("exit %d, outcomes %d", result.ExitCode, len(result.Outcomes))
	}
	if want := []string{"dyn-bootstrap-publish-prod-qits-boot-abc"}; !reflect.DeepEqual(idp.deleted, want) {
		t.Errorf("deleted %q", idp.deleted)
	}
}

// And on the ordinary path the phase does it, with nothing left for the deferred hand-back to do.
func TestPublishCredentialOnAGoodRunThePhaseHandsItBackAndTheFinallyFindsNothing(t *testing.T) {
	idp := newFakeIdp()
	b := holdingBoot(t, idp)
	result := run(b, engine.Phase{ID: "publish-credential-release", Title: "hand it back",
		Action: func(ctx context.Context, _ engine.PhaseContext) error {
			if b.ReleasePublishCredential(ctx) == "" {
				return errors.New("nothing was handed back")
			}
			return nil
		}})
	if result.ExitCode != 0 {
		t.Fatalf("exit %d: %+v", result.ExitCode, result.Failure())
	}
	if want := []string{"dyn-bootstrap-publish-prod-qits-boot-abc"}; !reflect.DeepEqual(idp.deleted, want) {
		t.Errorf("deleted %q", idp.deleted)
	}
}

// A run that commissioned nothing has nothing to hand back, and says nothing about it.
func TestPublishCredentialARunThatPublishedNothingLeavesNothingBehind(t *testing.T) {
	idp := newFakeIdp()
	b := testBoot(t, map[string]string{}, nil, idp)
	if result := run(b, engine.Phase{ID: "nothing", Title: "nothing"}); result.ExitCode != 0 {
		t.Fatalf("exit %d", result.ExitCode)
	}
	if got := b.ReleasePublishCredential(context.Background()); got != "" {
		t.Errorf("handed back %q", got)
	}
	if len(idp.deleted) != 0 {
		t.Errorf("deleted %q", idp.deleted)
	}
}

// --- never a bare publish (qits-889) ------------------------------------------------------------

// THE MACHINE GATE BEING OFF CHANGES NOTHING: the credential is commissioned and presented all the
// same. The store with its gate off ignores it; the bootstrap does not know how to publish without
// one.
func TestPublishCredentialWithTheGateOffTheCredentialIsStillCommissionedAndPresented(t *testing.T) {
	idp := newFakeIdp()
	b := dialling(t, idp, map[string]string{"QITS_MACHINE_AUTH": "0"})
	var pc recorder
	ctx := context.Background()

	authorization, err := b.PublishAuthorization(ctx, &pc)
	if err != nil || authorization != "Bearer minted" {
		t.Fatalf("authorization %q, err %v", authorization, err)
	}
	pair, err := b.PublishPair(ctx, &pc)
	if err != nil || pair.ClientID != "dyn-bootstrap-publish-prod-qits-boot-abc" {
		t.Fatalf("pair %v, err %v", pair, err)
	}
	if idp.commissioned != 1 {
		t.Errorf("commissioned %d", idp.commissioned)
	}
	said := false
	for _, line := range pc.logs {
		said = said || strings.Contains(line, "machine gate is off") && strings.Contains(line, "presented all the same")
	}
	if !said {
		t.Errorf("logs %q", pc.logs)
	}
	// And it is handed back like any other.
	if got := b.ReleasePublishCredential(ctx); !strings.Contains(got, "handed back") {
		t.Errorf("handed back %q", got)
	}
}

// No recorded bootstrap secret is no credential, and the phase stops saying so.
func TestPublishCredentialNoBootstrapSecretFailsThePublishRatherThanPublishingBare(t *testing.T) {
	for _, gate := range []string{"0", "1"} {
		t.Run(gate, func(t *testing.T) {
			idp := newFakeIdp()
			b := dialling(t, idp, map[string]string{"QITS_MACHINE_AUTH": gate})
			b.State.BootstrapSecret = ""

			_, err := b.PublishAuthorization(context.Background(), &recorder{})
			if err == nil || !strings.Contains(err.Error(), "no publishing credential") ||
				!strings.Contains(err.Error(), "never publishes without one") {
				t.Fatalf("err %v", err)
			}
			if _, err := b.PublishPair(context.Background(), &recorder{}); err == nil {
				t.Fatal("a pair without a secret")
			}
			if idp.commissioned != 0 {
				t.Errorf("commissioned %d", idp.commissioned)
			}
		})
	}
}

// No idp answering is no credential either — whatever the gate says.
func TestPublishCredentialNoIdpFailsThePublishRatherThanPublishingBare(t *testing.T) {
	for _, gate := range []string{"0", "1"} {
		t.Run(gate, func(t *testing.T) {
			idp := newFakeIdp()
			idp.unhealthy = true
			b := dialling(t, idp, map[string]string{"QITS_MACHINE_AUTH": gate})

			_, err := b.PublishAuthorization(context.Background(), &recorder{})
			if err == nil || !strings.Contains(err.Error(), "is not answering") ||
				!strings.Contains(err.Error(), "never publishes without one") {
				t.Fatalf("err %v", err)
			}
			if idp.commissioned != 0 {
				t.Errorf("commissioned %d", idp.commissioned)
			}
		})
	}
}

// A commission the idp refuses stops the phase with the idp's answer.
func TestPublishCredentialARefusedCommissionFailsThePublish(t *testing.T) {
	idp := newFakeIdp()
	idp.commission = 403
	b := dialling(t, idp, map[string]string{})

	_, err := b.PublishAuthorization(context.Background(), &recorder{})
	if err == nil || !strings.Contains(err.Error(), "commissioned no publishing credential") {
		t.Fatalf("err %v", err)
	}
}
