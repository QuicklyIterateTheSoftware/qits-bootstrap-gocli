package workstation

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// PkceTest.createsRfc7636S256Challenge
func TestPkceCreatesRfc7636S256Challenge(t *testing.T) {
	pkce, err := NewPkce()
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(pkce.Verifier))
	expected := base64.RawURLEncoding.EncodeToString(digest[:])
	if n := len(pkce.Verifier); n < 43 || n > 128 {
		t.Errorf("verifier length %d", n)
	}
	if pkce.Challenge != expected {
		t.Errorf("challenge %q, want %q", pkce.Challenge, expected)
	}
	state, err := State()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(state, "=") {
		t.Errorf("state %q is padded", state)
	}
}

// GitOriginTest: bindsCredentialToNormalizedHttpOrigin and refusesNonHttpOrigins.
func TestGitOrigin(t *testing.T) {
	for _, tc := range []struct {
		name, protocol, raw, want string
		refused                   bool
	}{
		// User Git is pinned to the edge origin, which is where Basic oauth2 is authenticated.
		{name: "normalized", raw: "HTTP://LOCALHOST:8080/git/repo", want: "http://localhost:8080"},
		{name: "from a git request", protocol: "https", raw: "git.example.test", want: "https://git.example.test"},
		{name: "default port dropped", raw: "https://git.example.test:443/x", want: "https://git.example.test"},
		{name: "ssh refused", raw: "ssh://git.example.test/repo", refused: true},
		{name: "git gave no host", protocol: "https", raw: "", refused: true},
	} {
		var got string
		var err error
		if tc.protocol != "" {
			got, err = GitOriginFromRequest(tc.protocol, tc.raw)
		} else {
			got, err = NormalizeGitOrigin(tc.raw)
		}
		if tc.refused {
			if err == nil {
				t.Errorf("%s: %q was not refused", tc.name, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%s: %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}
}

// LoopbackCallbackTest.receivesOnlyThroughEphemeralLoopbackCallback
func TestLoopbackCallbackReceivesOnlyThroughEphemeralLoopbackCallback(t *testing.T) {
	callback, err := OpenLoopbackCallback()
	if err != nil {
		t.Fatal(err)
	}
	defer callback.Close()
	if !strings.HasPrefix(callback.RedirectURI(), "http://127.0.0.1:") {
		t.Errorf("redirect %s", callback.RedirectURI())
	}
	resp, err := http.Get(callback.RedirectURI() + "?code=one%202&state=state")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	result, err := callback.Await(context.Background(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if result.Code != "one 2" || result.State != "state" {
		t.Errorf("%+v", result)
	}
}

// A fake secret-tool: what the store puts on its command line and its stdin, and what it reads back.
func TestSecretToolCredentialStoreKeepsTheTokenOffTheCommandLine(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "secret-tool")
	script := `#!/bin/sh
echo "$@" >> "` + dir + `/argv"
case "$1" in
store) cat > "` + dir + `/stored" ;;
lookup) [ -f "` + dir + `/stored" ] && cat "` + dir + `/stored" || exit 1 ;;
clear) rm -f "` + dir + `/stored" ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	store := SecretToolCredentialStore{Bin: bin}
	ctx := context.Background()
	if _, found, err := store.Find(ctx, "https://githost.qits.example.eu"); found || err != nil {
		t.Fatalf("an empty store found %v, %v", found, err)
	}
	saved := Credential{IdpURL: "https://idp.qits.example.eu/idp", Audience: "qits-platform",
		GitOrigin: "https://githost.qits.example.eu", RefreshToken: "secret-refresh"}
	if err := store.Save(ctx, saved); err != nil {
		t.Fatal(err)
	}
	stored, _ := os.ReadFile(filepath.Join(dir, "stored"))
	if string(stored) != `{"idpUrl":"https://idp.qits.example.eu/idp","audience":"qits-platform",`+
		`"gitOrigin":"https://githost.qits.example.eu","refreshToken":"secret-refresh"}` {
		t.Errorf("stored %s", stored)
	}
	got, found, err := store.Find(ctx, saved.GitOrigin)
	if err != nil || !found || got != saved {
		t.Errorf("found %+v %v %v", got, found, err)
	}
	if err := store.Remove(ctx, saved.GitOrigin); err != nil {
		t.Fatal(err)
	}
	argv, _ := os.ReadFile(filepath.Join(dir, "argv"))
	if strings.Contains(string(argv), "secret-refresh") {
		t.Errorf("the token is on a command line: %s", argv)
	}
	if !strings.Contains(string(argv), "store --label=qits Git workstation credential qits-service qits-git-workstation git-origin https://githost.qits.example.eu") {
		t.Errorf("argv %s", argv)
	}
}

func TestSecretToolMissingIsNamed(t *testing.T) {
	store := SecretToolCredentialStore{Bin: filepath.Join(t.TempDir(), "absent")}
	if _, _, err := store.Find(context.Background(), "https://x.example"); err == nil ||
		!strings.Contains(err.Error(), "install libsecret's secret-tool") {
		t.Errorf("%v", err)
	}
}
