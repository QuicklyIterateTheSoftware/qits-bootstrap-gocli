package main

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/workstation"
)

func lookupOf(values map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) { v, ok := values[name]; return v, ok }
}

// LoginCommandTest: THE LOGIN DEFAULTS NAME SERVICE HOSTS, NEVER THE DOOR.
func TestLoginTheDefaultsAreTheIdpsAndTheGitHostsOwnNames(t *testing.T) {
	// EVERY PUBLIC NAME CARRIES ITS PROJECT, and the qits project has environments disabled.
	for app, want := range map[string]string{"idp": "https://idp.qits.qits-dev.eu",
		"githost": "https://githost.qits.qits-dev.eu"} {
		if got := serviceHost(app, "qits-dev.eu", "dev"); got != want {
			t.Errorf("%s: %s", app, got)
		}
	}
}

func TestLoginTheHostnameShapeFollowsWhetherTheProjectHasEnvironments(t *testing.T) {
	if got := model.InnermostDoorOf(true, "dev", "qits.wohlben.eu"); got != "dev.qits.wohlben.eu" {
		t.Error(got)
	}
	if got := model.InnermostDoorOf(false, "dev", "qits.wohlben.eu"); got != "qits.wohlben.eu" {
		t.Error(got)
	}
	if model.ProjectHasEnvironments {
		t.Error("the qits project has environments")
	}
	if got := model.InnermostDoor("dev", "qits.wohlben.eu"); got != "qits.wohlben.eu" {
		t.Error(got)
	}
}

func TestLoginAMissingDomainIsRefusedRatherThanFallingBackToLocalhost(t *testing.T) {
	for _, values := range []map[string]string{{}, {"qits.domain": "  "}} {
		if got := resolveLoginSettings(lookupOf(values)).domain; got != "" {
			t.Errorf("%v: domain %q", values, got)
		}
	}
	if !strings.Contains(domainRefusal, "QITS_DOMAIN") || strings.Contains(domainRefusal, "localhost") {
		t.Error(domainRefusal)
	}
	loginLookup = lookupOf(map[string]string{})
	defer func() { loginLookup = nil }()
	code, _, stderr := runArgs("login", "--timeout", "10")
	if code != 2 || !strings.Contains(stderr, domainRefusal) {
		t.Errorf("exit %d: %s", code, stderr)
	}
}

func TestLoginAnUnconfiguredEnvironmentNameIsSimplyAbsent(t *testing.T) {
	for in, want := range map[string]string{"": "", "  ": "", "dev": "dev", " dev ": "dev"} {
		if got := environmentName(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestLoginTheSeamResolvesFromTheSuppliedLookup(t *testing.T) {
	settings := resolveLoginSettings(lookupOf(map[string]string{"qits.domain": "qits-dev.eu", "qits.env-name": "dev"}))
	if settings.domain != "qits-dev.eu" || settings.environment != "dev" {
		t.Errorf("%+v", settings)
	}
	if got := serviceHost("idp", settings.domain, environmentName(settings.environment)); got != "https://idp.qits.qits-dev.eu" {
		t.Error(got)
	}
	settings = resolveLoginSettings(lookupOf(map[string]string{"qits.idp-url": " https://idp.example/idp ", "qits.git-host-url": ""}))
	if settings.idpURL != "https://idp.example/idp" || settings.gitHostURL != "" {
		t.Errorf("%+v", settings)
	}
}

// A mapping default is not a configured value: only QITS_DOMAIN set leaves the environment absent,
// and the environment's spellings come through.
func TestLoginAMappingDefaultDoesNotCountAsAConfiguredEnvironment(t *testing.T) {
	settings := resolveLoginSettings(lookupIn(map[string]string{"QITS_DOMAIN": "wohlben.eu"}))
	if settings != (loginSettings{domain: "wohlben.eu"}) {
		t.Errorf("%+v", settings)
	}
	settings = resolveLoginSettings(lookupIn(map[string]string{"QITS_DOMAIN": "wohlben.eu",
		"QITS_ENV_NAME": "dev", "QITS_IDP_URL": "https://idp.example/idp"}))
	if settings.environment != "dev" || settings.idpURL != "https://idp.example/idp" {
		t.Errorf("%+v", settings)
	}
}

type memoryStore struct {
	records map[string]workstation.Credential
}

func (m *memoryStore) Find(_ context.Context, origin string) (workstation.Credential, bool, error) {
	c, ok := m.records[origin]
	return c, ok, nil
}
func (m *memoryStore) Save(_ context.Context, c workstation.Credential) error {
	m.records[c.GitOrigin] = c
	return nil
}
func (m *memoryStore) Remove(_ context.Context, origin string) error {
	delete(m.records, origin)
	return nil
}

type fakeTokens struct{ exchanged, refreshed []string }

func (f *fakeTokens) Exchange(_ context.Context, idp, code, _, _ string) (api.OAuthToken, error) {
	f.exchanged = append(f.exchanged, idp+" "+code)
	return api.OAuthToken{AccessToken: "access-1", RefreshToken: "refresh-1"}, nil
}
func (f *fakeTokens) Refresh(_ context.Context, c api.WorkstationCredential) (api.OAuthToken, error) {
	f.refreshed = append(f.refreshed, c.RefreshToken)
	return api.OAuthToken{AccessToken: "access-2", RefreshToken: "refresh-2"}, nil
}

func withFakes(t *testing.T) (*memoryStore, *fakeTokens) {
	store := &memoryStore{records: map[string]workstation.Credential{}}
	tokens := &fakeTokens{}
	oldStore, oldTokens, oldBrowser, oldStdin := newLoginStore, newLoginTokens, openBrowser, loginStdin
	newLoginStore = func() workstation.CredentialStore { return store }
	newLoginTokens = func() loginTokens { return tokens }
	t.Cleanup(func() {
		newLoginStore, newLoginTokens, openBrowser, loginStdin = oldStore, oldTokens, oldBrowser, oldStdin
		loginLookup = nil
	})
	return store, tokens
}

// The whole login: the browser is sent to the idp's authorize door, comes back to the loopback
// callback, and the refresh token lands in the store for the git host's origin.
func TestLoginStoresTheRefreshTokenForTheGitOrigin(t *testing.T) {
	store, tokens := withFakes(t)
	loginLookup = lookupOf(map[string]string{"qits.domain": "qits-dev.eu"})
	openBrowser = func(authorize string) error {
		u, err := url.Parse(authorize)
		if err != nil {
			return err
		}
		q := u.Query()
		if u.Host != "idp.qits.qits-dev.eu" || u.Path != "/idp/authorize" || q.Get("audience") != "qits-platform" ||
			q.Get("client_id") != "qits-git-workstation" || q.Get("code_challenge_method") != "S256" {
			t.Errorf("authorize %s", authorize)
		}
		go func() {
			resp, err := http.Get(q.Get("redirect_uri") + "?code=the-code&state=" + url.QueryEscape(q.Get("state")))
			if err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}
	var stdout, stderr bytes.Buffer
	code, err := login(context.Background(), nil, nil, nil, 5*time.Second, &stdout, &stderr)
	if err != nil || code != 0 {
		t.Fatalf("exit %d, %v: %s", code, err, stderr.String())
	}
	if len(tokens.exchanged) != 1 || tokens.exchanged[0] != "https://idp.qits.qits-dev.eu/idp the-code" {
		t.Errorf("%v", tokens.exchanged)
	}
	saved := store.records["https://githost.qits.qits-dev.eu"]
	if saved.RefreshToken != "refresh-1" || saved.IdpURL != "https://idp.qits.qits-dev.eu/idp" || saved.Audience != "qits-platform" {
		t.Errorf("%+v", saved)
	}
	if !strings.Contains(stdout.String(), "This workstation is ready for Git pushes to https://githost.qits.qits-dev.eu.") {
		t.Error(stdout.String())
	}
}

func TestGitCredential(t *testing.T) {
	const origin = "https://githost.qits.qits-dev.eu"
	request := "protocol=https\nhost=githost.qits.qits-dev.eu\n\n"
	for _, tc := range []struct {
		name, action, stdin, stdout string
		stored                      bool
		refreshAfter                string
	}{
		// The access token comes back, and the rotated refresh token is kept before it does.
		{name: "get rotates", action: "get", stdin: request, stored: true,
			stdout: "username=oauth2\npassword=access-2\n\n", refreshAfter: "refresh-2"},
		{name: "get with nothing stored says nothing", action: "get", stdin: request},
		// Git's later `store` is ignored: only login writes a refresh token.
		{name: "store is ignored", action: "store", stdin: request, stored: true, refreshAfter: "refresh-0"},
		{name: "erase removes", action: "erase", stdin: request, stored: true},
		{name: "no http host is not ours", action: "get", stdin: "protocol=ssh\n\n", stored: true, refreshAfter: "refresh-0"},
	} {
		store, _ := withFakes(t)
		if tc.stored {
			store.records[origin] = workstation.Credential{IdpURL: "https://idp.qits.qits-dev.eu/idp",
				Audience: "qits-platform", GitOrigin: origin, RefreshToken: "refresh-0"}
		}
		loginStdin = strings.NewReader(tc.stdin)
		code, stdout, stderr := runArgs("git-credential", tc.action)
		if code != 0 || stdout != tc.stdout {
			t.Errorf("%s: exit %d stdout %q stderr %q", tc.name, code, stdout, stderr)
		}
		if got := store.records[origin].RefreshToken; got != tc.refreshAfter {
			t.Errorf("%s: stored refresh %q, want %q", tc.name, got, tc.refreshAfter)
		}
	}
}
