package phases

import (
	"context"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
)

// Not in the Java tests: the wiring the phase tests rely on.

// A storage id is minted once per repository and kept; the push address moves to the registry's
// name once git-repos has registered the repositories.
func TestBootStorageIDAndGitURL(t *testing.T) {
	b := testBoot(t, map[string]string{}, nil, apitest.New())
	first := b.StorageID("qits-idp")
	if first == "" || b.StorageID("qits-idp") != first {
		t.Fatalf("storage id %q, then %q", first, b.StorageID("qits-idp"))
	}
	if got := b.GitURL("qits-idp"); !strings.HasSuffix(got, "/git/"+first) {
		t.Errorf("before git-repos: %q", got)
	}
	b.State.RepositoriesRegistered = true
	b.State.ProjectSlug = "p-1"
	if got := b.GitURL("qits-idp"); !strings.Contains(got, "/git/p-1/") || strings.Contains(got, first) {
		t.Errorf("after git-repos: %q", got)
	}
}

// The machine token is minted once and kept to its expiry; with no secret there is none, and the
// clients fail closed.
func TestBootBootstrapTokenIsCachedAndFailsClosed(t *testing.T) {
	http := apitest.New()
	b := testBoot(t, map[string]string{}, nil, http)
	if _, err := b.BootstrapToken(context.Background()); err == nil || !strings.Contains(err.Error(), "no secret for the") {
		t.Fatalf("err %v", err)
	}
	if _, err := b.Release.Requests(context.Background(), "x"); err == nil {
		t.Error("a client presented no bearer and went on")
	}

	b.State.BootstrapClientID, b.State.BootstrapSecret = "prod-qits-bootstrap", "boot"
	http.Answer("FORM "+b.Config.IdpDialURL()+"/token", 200, `{"access_token":"minted","expires_in":3600}`)
	for range 3 {
		if token, err := b.GithostToken(context.Background()); err != nil || token != "minted" {
			t.Fatalf("token %q, err %v", token, err)
		}
	}
	forms := 0
	for _, call := range http.Calls {
		if strings.HasPrefix(call, "FORM ") {
			forms++
		}
	}
	if forms != 1 {
		t.Errorf("minted %d times: %q", forms, http.Calls)
	}
}

// With the gate off and the registry on its alias, a store read presents nothing.
func TestBootStoreReadAuthorizationWithTheGateOff(t *testing.T) {
	b := testBoot(t, map[string]string{"QITS_MACHINE_AUTH": "0"}, nil, apitest.New())
	if got, err := b.StoreReadAuthorization(context.Background()); got != "" || err != nil {
		t.Errorf("got %q, err %v", got, err)
	}
}
