//go:build port_rest

package phases

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/graph"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// The Android signing key's two phases (qits-2397): the refusal on an estate holding an app, and
// each branch of settling the key against qits-release's doors. Nothing here reaches a platform:
// the doors are canned, and no real key is made. Java: AndroidSigningKeyPhasesTest.

const (
	androidKeyURL = "http://prod-qits-release:8080/release/api/signing-keys/android"
	androidStored = "02:FE:EF:64:91:37:29:1D:6A:12:4C:FD:8D:1A:0E:D9:FC:00:0D:B8" +
		":C6:13:61:04:07:A3:20:37:F3:77:59:18"
	androidOther = "AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD" +
		":EE:FF:00:11:22:33:44:55:66:77:88:99"
)

// androidBoot is the test's Boot: its wrapper the test's directory, the bootstrap's pair recorded.
func androidBoot(t *testing.T, temp string, http *apitest.Canned, env map[string]string) *Boot {
	t.Helper()
	cfg := map[string]string{"QITS_SRC": filepath.Join(temp, "src")}
	for k, v := range env {
		cfg[k] = v
	}
	b := testBoot(t, cfg, nil, http)
	b.State.WrapperDir = temp
	b.State.BootstrapClientID = "qits-bootstrap"
	b.State.BootstrapSecret = "bootstrap-secret"
	return b
}

// androidCommissioning is PipelinePhasesTest.commissioning: an idp that answers and mints.
func androidCommissioning(http *apitest.Canned) *apitest.Canned {
	return http.Answer("GET http://prod-qits-idp-goservice:8080/idp/q/health/ready", 200, "").
		Answer("FORM http://prod-qits-idp-goservice:8080/idp/token", 200,
			`{"access_token":"publish-token","expires_in":3600}`).
		Answer("POST http://prod-qits-idp-goservice:8080/idp/api/clients", 201,
			`{"clientId":"dyn-bootstrap-publish-1","secret":"s3cr3t-pair"}`)
}

func androidHTTP() *apitest.Canned { return androidCommissioning(apitest.New()) }

// androidEstate is one repository, qits-demo-app, whose release.yml names archetype.
type androidEstate struct{ archetype string }

func (e androidEstate) Gitmodules() (string, error) {
	return "[submodule \"qits-demo-app\"]\n\tpath = components/qits-demo/qits-demo-app\n\turl = ../qits-demo-app.git\n", nil
}

func (e androidEstate) Files(graph.Submodule) (graph.RepositoryFiles, error) {
	return androidFiles{e.archetype}, nil
}

type androidFiles struct{ archetype string }

func (f androidFiles) Read(path string) (string, bool, error) {
	if path == ".config/qits/release.yml" {
		return "archetype: " + f.archetype + "\n", true, nil
	}
	return "", false, nil
}
func (f androidFiles) Paths() ([]string, error)             { return []string{".config/qits/release.yml"}, nil }
func (f androidFiles) Gitlinks() (map[string]string, error) { return map[string]string{}, nil }

var _ estate.Checkouts = androidEstate{}

func androidKeystore(t *testing.T, temp string) (string, string) {
	t.Helper()
	ks := filepath.Join(temp, "release.p12")
	pw := filepath.Join(temp, "release.password")
	if err := os.WriteFile(ks, []byte("not-really-a-keystore"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pw, []byte("hunter2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return ks, pw
}

func androidImporting(ks, pw string) map[string]string {
	return map[string]string{"QITS_ANDROID_SIGNING_KEY": ks, "QITS_ANDROID_SIGNING_KEY_PASSWORD_FILE": pw}
}

func androidDto(fingerprint, source string) string {
	return `{"kind":"android","certificateSha256":"` + fingerprint + `","source":"` + source +
		`","createdAt":"2026-01-01T00:00:00Z","createdBy":"a-person"}`
}

func androidRecorded(t *testing.T, temp string) *platform.BootstrapState {
	t.Helper()
	state := platform.NewBootstrapState(filepath.Join(temp, platform.BootstrapStateFileName))
	if err := state.Read(); err != nil {
		t.Fatal(err)
	}
	return state
}

func androidSigningCalls(calls []string) []string {
	var out []string
	for _, call := range calls {
		if strings.Contains(call, "/signing-keys/") {
			out = append(out, call)
		}
	}
	return out
}

// --- the refusal -------------------------------------------------------------------------------

func TestAndroidSigningKeyAnEstateHoldingAnAndroidAppRefusesWithoutTheOption(t *testing.T) {
	b := androidBoot(t, t.TempDir(), androidHTTP(), nil)
	b.deriveEstateFrom(androidEstate{"android-app"})

	err := newAndroidSigningKeyPhases(b).check().Action(context.Background(), &recorder{})
	want := "the estate holds an Android app (qits-demo-app): pass " +
		"--android-signing-key=<path> to reuse its key, or " +
		"--android-signing-key=new to make one. Apps signed with one key can " +
		"never be updated by another."
	if err == nil || err.Error() != want {
		t.Fatalf("got %v\nwant %s", err, want)
	}
}

func TestAndroidSigningKeyAnEstateHoldingAnAndroidAppPasses(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, temp string) map[string]string
	}{
		{"with the option", func(t *testing.T, temp string) map[string]string {
			return map[string]string{"QITS_ANDROID_SIGNING_KEY": "new",
				"QITS_ANDROID_SIGNING_KEY_OUT": filepath.Join(temp, "out")}
		}},
		{"with a recorded import", func(t *testing.T, temp string) map[string]string {
			ks, pw := androidKeystore(t, temp)
			state := androidRecorded(t, temp)
			state.Put(config.RecordedSigningKey, ks)
			state.Put(config.RecordedSigningKeyPasswordFile, pw)
			if err := state.Write(); err != nil {
				t.Fatal(err)
			}
			return nil
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			temp := t.TempDir()
			b := androidBoot(t, temp, androidHTTP(), c.setup(t, temp))
			b.deriveEstateFrom(androidEstate{"android-app"})
			if err := newAndroidSigningKeyPhases(b).check().Action(context.Background(), &recorder{}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAndroidSigningKeyAnEstateWithoutAnAndroidAppNeedsNoKeyAndMakesNone(t *testing.T) {
	http := androidHTTP()
	b := androidBoot(t, t.TempDir(), http, nil)
	b.deriveEstateFrom(androidEstate{"java-service"})

	if err := newAndroidSigningKeyPhases(b).check().Action(context.Background(), &recorder{}); err != nil {
		t.Fatal(err)
	}
	if err := newAndroidSigningKeyPhases(b).settle().Action(context.Background(), &recorder{}); err != nil {
		t.Fatal(err)
	}
	if calls := androidSigningCalls(http.Calls); len(calls) != 0 {
		t.Fatalf("signing-key calls: %v", calls)
	}
}

// --- <path>: import ----------------------------------------------------------------------------

func TestAndroidSigningKeyAKeystorePathIsImportedAndRemembered(t *testing.T) {
	temp := t.TempDir()
	ks, pw := androidKeystore(t, temp)
	http := androidHTTP().Answer("PUT "+androidKeyURL+"/keystore", 201, androidDto(androidStored, "imported"))
	pc := &recorder{}

	if err := newAndroidSigningKeyPhases(androidBoot(t, temp, http, androidImporting(ks, pw))).settle().
		Action(context.Background(), pc); err != nil {
		t.Fatal(err)
	}

	wantBody := `{"keystore":"` + base64.StdEncoding.EncodeToString([]byte("not-really-a-keystore")) +
		`","password":"hunter2"}`
	if got := http.Bodies["PUT "+androidKeyURL+"/keystore"]; got != wantBody {
		t.Errorf("body %s, want %s", got, wantBody)
	}
	if got := http.Headers["PUT "+androidKeyURL+"/keystore"]["Authorization"]; got != "Bearer publish-token" {
		t.Errorf("Authorization %q", got)
	}
	if !androidAnyLog(pc, func(line string) bool {
		return strings.Contains(line, "imported") && strings.Contains(line, androidStored)
	}) {
		t.Errorf("logs: %v", pc.logs)
	}
	state := androidRecorded(t, temp)
	if v, _ := state.Value(config.RecordedSigningKey); v != ks {
		t.Errorf("recorded key %q", v)
	}
	if v, _ := state.Value(config.RecordedSigningKeyPasswordFile); v != pw {
		t.Errorf("recorded password file %q", v)
	}
	if strings.Contains(strings.Join(pc.logs, "\n"), "hunter2") {
		t.Error("the password was logged")
	}
}

func TestAndroidSigningKeyTheSameKeyAlreadyStoredIsANoOp(t *testing.T) {
	temp := t.TempDir()
	ks, pw := androidKeystore(t, temp)
	http := androidHTTP().Answer("PUT "+androidKeyURL+"/keystore", 200, androidDto(androidStored, "generated"))
	pc := &recorder{}

	if err := newAndroidSigningKeyPhases(androidBoot(t, temp, http, androidImporting(ks, pw))).settle().
		Action(context.Background(), pc); err != nil {
		t.Fatal(err)
	}

	if calls := androidSigningCalls(http.Calls); len(calls) != 1 || calls[0] != "PUT "+androidKeyURL+"/keystore" {
		t.Errorf("calls: %v", calls)
	}
	if !androidAnyLog(pc, func(line string) bool {
		return strings.Contains(line, "holds this key already") && strings.Contains(line, androidStored)
	}) {
		t.Errorf("logs: %v", pc.logs)
	}
	if v, _ := androidRecorded(t, temp).Value(config.RecordedSigningKey); v != ks {
		t.Errorf("recorded key %q", v)
	}
}

func TestAndroidSigningKeyADifferentKeyStopsTheRunNamingBothFingerprints(t *testing.T) {
	temp := t.TempDir()
	ks, pw := androidKeystore(t, temp)
	http := androidHTTP().Answer("PUT "+androidKeyURL+"/keystore", 409,
		`{"code":"signing-key-differs","message":"Another Android signing key is stored (`+
			androidStored+`); this keystore holds `+androidOther+`."}`)

	err := newAndroidSigningKeyPhases(androidBoot(t, temp, http, androidImporting(ks, pw))).settle().
		Action(context.Background(), &recorder{})
	if err == nil || !strings.Contains(err.Error(), androidStored) || !strings.Contains(err.Error(), androidOther) ||
		!strings.Contains(err.Error(), "never replaced") {
		t.Fatalf("got %v", err)
	}
	if _, ok := androidRecorded(t, temp).Value(config.RecordedSigningKey); ok {
		t.Error("a refused key was remembered")
	}
}

// --- new ---------------------------------------------------------------------------------------

func TestAndroidSigningKeyNewMakesExportsWritesTheFilesAndStops(t *testing.T) {
	temp := t.TempDir()
	out := filepath.Join(temp, "keys")
	keystore := base64.StdEncoding.EncodeToString([]byte{1, 2, 3})
	http := androidHTTP().
		Answer("GET "+androidKeyURL, 404, `{"code":"no-signing-key","message":"No Android signing key is stored."}`).
		Answer("POST "+androidKeyURL, 201, androidDto(androidStored, "generated")).
		Answer("POST "+androidKeyURL+"/export", 200, `{"keystore":"`+keystore+
			`","password":"made-password","alias":"qits-release","certificateSha256":"`+androidStored+`"}`)
	pc := &recorder{}
	b := androidBoot(t, temp, http, map[string]string{"QITS_ANDROID_SIGNING_KEY": "new",
		"QITS_ANDROID_SIGNING_KEY_OUT": out})

	err := newAndroidSigningKeyPhases(b).settle().Action(context.Background(), pc)
	if err == nil {
		t.Fatal("a made key stops the run")
	}
	for _, want := range []string{androidStored,
		"copy both files somewhere safe outside this machine, then run again with --android-signing-key=" +
			filepath.Join(out, config.SigningKeystoreFile) + " --android-signing-key-password-file=" +
			filepath.Join(out, config.SigningPasswordFile),
		// Left in .env beside the path, it refuses the rerun this message asks for.
		"delete QITS_ANDROID_SIGNING_KEY_OUT"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in %q", want, err.Error())
		}
	}
	if body, ok := http.Bodies["POST "+androidKeyURL]; ok && body != "" {
		t.Errorf("the create sent a body: %q", body)
	}
	if got := http.Bodies["POST "+androidKeyURL+"/export"]; got != `{"confirm":"`+androidStored+`"}` {
		t.Errorf("export body %s", got)
	}
	p12 := filepath.Join(out, config.SigningKeystoreFile)
	password := filepath.Join(out, config.SigningPasswordFile)
	if data, _ := os.ReadFile(p12); !bytes.Equal(data, []byte{1, 2, 3}) {
		t.Errorf("keystore %v", data)
	}
	if data, _ := os.ReadFile(password); string(data) != "made-password" {
		t.Errorf("password %q", data)
	}
	for _, file := range []string{p12, password} {
		if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", file, info.Mode(), err)
		}
	}
	if !androidAnyLog(pc, func(line string) bool { return strings.Contains(line, androidStored) }) {
		t.Errorf("logs: %v", pc.logs)
	}
	if strings.Contains(strings.Join(pc.logs, "\n"), "made-password") {
		t.Error("the password was logged")
	}
	// Nothing is remembered: the rerun names the files, and that is the confirmation.
	if _, ok := androidRecorded(t, temp).Value(config.RecordedSigningKey); ok {
		t.Error("a made key was remembered")
	}
}

func TestAndroidSigningKeyNewKeepsAKeyThePlatformAlreadyHolds(t *testing.T) {
	temp := t.TempDir()
	out := filepath.Join(temp, "keys")
	http := androidHTTP().Answer("GET "+androidKeyURL, 200, androidDto(androidStored, "generated"))
	pc := &recorder{}

	if err := newAndroidSigningKeyPhases(androidBoot(t, temp, http, map[string]string{
		"QITS_ANDROID_SIGNING_KEY": "new", "QITS_ANDROID_SIGNING_KEY_OUT": out})).settle().
		Action(context.Background(), pc); err != nil {
		t.Fatal(err)
	}

	if calls := androidSigningCalls(http.Calls); len(calls) != 1 || calls[0] != "GET "+androidKeyURL {
		t.Errorf("calls: %v", calls)
	}
	if !androidAnyLog(pc, func(line string) bool {
		return strings.Contains(line, androidStored) && strings.Contains(line, "made nothing")
	}) {
		t.Errorf("logs: %v", pc.logs)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Errorf("%s exists: %v", out, err)
	}
}

func androidAnyLog(pc *recorder, match func(string) bool) bool {
	for _, line := range pc.logs {
		if match(line) {
			return true
		}
	}
	return false
}
