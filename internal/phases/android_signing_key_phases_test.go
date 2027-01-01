package phases

import (
	"bytes"
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"software.sslmate.com/src/go-pkcs12"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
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

func TestGenerateAndroidSigningKeyMatchesReleaseServiceParameters(t *testing.T) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	ks, err := generateAndroidSigningKey("example.test", 2048, now)
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := base64.RawURLEncoding.DecodeString(ks.Password); err != nil || len(raw) != 32 {
		t.Fatalf("password %q: %d bytes, %v", ks.Password, len(raw), err)
	}
	key, cert, err := pkcs12.Decode(ks.PKCS12, ks.Password)
	if err != nil {
		t.Fatal(err)
	}
	rsaKey, ok := key.(*rsa.PrivateKey)
	if !ok || rsaKey.N.BitLen() != 2048 {
		t.Fatalf("key %T", key)
	}
	if cert.Subject.String() != "CN=qits,O=example.test" || cert.Issuer.String() != cert.Subject.String() ||
		cert.SignatureAlgorithm != x509.SHA256WithRSA || cert.PublicKeyAlgorithm != x509.RSA ||
		cert.KeyUsage != x509.KeyUsageDigitalSignature ||
		!cert.NotBefore.Equal(now) || !cert.NotAfter.Equal(now.AddDate(50, 0, 0)) ||
		cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature) != nil {
		t.Fatalf("certificate: %s %s %v %v..%v", cert.Subject, cert.Issuer, cert.SignatureAlgorithm, cert.NotBefore, cert.NotAfter)
	}
	if ks.Fingerprint != androidCertificateFingerprint(cert.Raw) ||
		!regexp.MustCompile(`^[0-9A-F]{2}(:[0-9A-F]{2}){31}$`).MatchString(ks.Fingerprint) {
		t.Fatalf("fingerprint %q", ks.Fingerprint)
	}
	if got := androidFriendlyNames(t, ks.PKCS12, ks.Password); got != "PRIVATE KEY:"+androidSigningKeyAlias {
		t.Fatalf("friendly names: %q", got)
	}

	noDomain, err := generateAndroidSigningKey("", 2048, now)
	if err != nil {
		t.Fatal(err)
	}
	_, noDomainCert, err := pkcs12.Decode(noDomain.PKCS12, noDomain.Password)
	if err != nil {
		t.Fatal(err)
	}
	if noDomainCert.Subject.String() != "CN=qits" {
		t.Fatalf("subject without domain: %q", noDomainCert.Subject.String())
	}
}

func androidFriendlyNames(t *testing.T, pfx []byte, password string) string {
	t.Helper()
	blocks, err := pkcs12.ToPEM(pfx, password)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, b := range blocks {
		if name, ok := b.Headers["friendlyName"]; ok {
			out = append(out, b.Type+":"+name)
		}
	}
	return strings.Join(out, ",")
}

func TestAndroidSigningKeyNewGeneratesWritesImportsAndStops(t *testing.T) {
	temp := t.TempDir()
	out := filepath.Join(temp, "keys")
	var sentFingerprint string
	var sentKeystore []byte
	var sentPassword string
	http := androidHTTP().
		Answer("GET "+androidKeyURL, 404, `{"code":"no-signing-key","message":"No Android signing key is stored."}`)
	http.AnswerWith("PUT "+androidKeyURL+"/keystore", func() api.Response {
		body := api.Parse(http.Bodies["PUT "+androidKeyURL+"/keystore"])
		raw, err := base64.StdEncoding.DecodeString(api.Text(body, "keystore"))
		if err != nil {
			t.Errorf("sent keystore base64: %v", err)
			return api.Response{Status: 400}
		}
		pw := api.Text(body, "password")
		_, cert, err := pkcs12.Decode(raw, pw)
		if err != nil {
			t.Errorf("sent keystore decode: %v", err)
			return api.Response{Status: 400}
		}
		sentKeystore = raw
		sentPassword = pw
		sentFingerprint = androidCertificateFingerprint(cert.Raw)
		return api.Response{Status: 201, Body: androidDto(sentFingerprint, "imported")}
	})
	pc := &recorder{}
	b := androidBoot(t, temp, http, map[string]string{
		"QITS_DOMAIN":                  "example.test",
		"QITS_ANDROID_SIGNING_KEY":     "new",
		"QITS_ANDROID_SIGNING_KEY_OUT": out,
	})

	err := newAndroidSigningKeyPhases(b).settle().Action(context.Background(), pc)
	if err == nil {
		t.Fatal("a made key stops the run")
	}
	if sentFingerprint == "" {
		t.Fatal("PUT /keystore did not receive a valid PKCS#12 keystore")
	}
	if calls := androidSigningCalls(http.Calls); len(calls) != 2 ||
		calls[0] != "GET "+androidKeyURL || calls[1] != "PUT "+androidKeyURL+"/keystore" {
		t.Fatalf("calls: %v", calls)
	}
	for _, want := range []string{sentFingerprint,
		"copy both files somewhere safe outside this machine, then run again with --android-signing-key=" +
			filepath.Join(out, config.SigningKeystoreFile) + " --android-signing-key-password-file=" +
			filepath.Join(out, config.SigningPasswordFile),
		// Left in .env beside the path, it refuses the rerun this message asks for.
		"delete QITS_ANDROID_SIGNING_KEY_OUT"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in %q", want, err.Error())
		}
	}
	p12 := filepath.Join(out, config.SigningKeystoreFile)
	password := filepath.Join(out, config.SigningPasswordFile)
	diskP12, err := os.ReadFile(p12)
	if err != nil {
		t.Fatal(err)
	}
	diskPW, err := os.ReadFile(password)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(diskP12, sentKeystore) {
		t.Error("written keystore differs from what was imported")
	}
	if string(diskPW) != sentPassword {
		t.Errorf("written password %q differs from imported %q", string(diskPW), sentPassword)
	}
	for _, file := range []string{p12, password} {
		if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", file, info.Mode(), err)
		}
	}
	key, cert, err := pkcs12.Decode(diskP12, string(diskPW))
	if err != nil {
		t.Fatalf("decode written keystore: %v", err)
	}
	rsaKey, ok := key.(*rsa.PrivateKey)
	if !ok || rsaKey.N.BitLen() != androidSigningKeyBits {
		t.Errorf("written key: %T, bits=%d", key, rsaKey.N.BitLen())
	}
	if cert.Subject.String() != "CN=qits,O=example.test" {
		t.Errorf("written cert subject: %q", cert.Subject.String())
	}
	if got := androidFriendlyNames(t, diskP12, string(diskPW)); got != "PRIVATE KEY:"+androidSigningKeyAlias {
		t.Errorf("written friendly names: %q", got)
	}
	if !androidAnyLog(pc, func(line string) bool { return strings.Contains(line, sentFingerprint) }) {
		t.Errorf("logs: %v", pc.logs)
	}
	if strings.Contains(strings.Join(pc.logs, "\n"), sentPassword) {
		t.Error("the password was logged")
	}
	// Nothing is remembered: the rerun names the files, and that is the confirmation.
	if _, ok := androidRecorded(t, temp).Value(config.RecordedSigningKey); ok {
		t.Error("a made key was remembered")
	}
}

func TestAndroidSigningKeyNewHandles409RaceByRemovingLocalFilesAndKeepingStored(t *testing.T) {
	temp := t.TempDir()
	out := filepath.Join(temp, "keys")
	gets := 0
	http := androidHTTP().
		AnswerWith("GET "+androidKeyURL, func() api.Response {
			gets++
			if gets == 1 {
				return api.Response{Status: 404, Body: `{"code":"no-signing-key","message":"No Android signing key is stored."}`}
			}
			return api.Response{Status: 200, Body: androidDto(androidStored, "imported")}
		}).
		Answer("PUT "+androidKeyURL+"/keystore", 409,
			`{"code":"signing-key-differs","message":"Another Android signing key is stored."}`)
	pc := &recorder{}
	b := androidBoot(t, temp, http, map[string]string{
		"QITS_ANDROID_SIGNING_KEY":     "new",
		"QITS_ANDROID_SIGNING_KEY_OUT": out,
	})
	p := newAndroidSigningKeyPhases(b)
	p.generate = func(domain string, now time.Time) (generatedAndroidKeystore, error) {
		return generateAndroidSigningKey(domain, 2048, now)
	}

	if err := p.settle().Action(context.Background(), pc); err != nil {
		t.Fatal(err)
	}
	if calls := androidSigningCalls(http.Calls); len(calls) != 3 ||
		calls[0] != "GET "+androidKeyURL ||
		calls[1] != "PUT "+androidKeyURL+"/keystore" ||
		calls[2] != "GET "+androidKeyURL {
		t.Errorf("calls: %v", calls)
	}
	for _, file := range []string{filepath.Join(out, config.SigningKeystoreFile), filepath.Join(out, config.SigningPasswordFile)} {
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Errorf("%s still exists after 409 race: %v", file, err)
		}
	}
	if !androidAnyLog(pc, func(line string) bool {
		return strings.Contains(line, androidStored) && strings.Contains(line, "made nothing")
	}) {
		t.Errorf("logs: %v", pc.logs)
	}
}

func TestAndroidSigningKeyNewRefusesToOverwriteExistingFiles(t *testing.T) {
	for _, file := range []string{config.SigningKeystoreFile, config.SigningPasswordFile} {
		t.Run(file, func(t *testing.T) {
			temp := t.TempDir()
			out := filepath.Join(temp, "keys")
			if err := os.MkdirAll(out, 0o700); err != nil {
				t.Fatal(err)
			}
			existing := filepath.Join(out, file)
			if err := os.WriteFile(existing, []byte("precious"), 0o600); err != nil {
				t.Fatal(err)
			}
			http := androidHTTP().
				Answer("GET "+androidKeyURL, 404, `{"code":"no-signing-key","message":"No Android signing key is stored."}`)
			b := androidBoot(t, temp, http, map[string]string{
				"QITS_ANDROID_SIGNING_KEY":     "new",
				"QITS_ANDROID_SIGNING_KEY_OUT": out,
			})

			err := newAndroidSigningKeyPhases(b).settle().Action(context.Background(), &recorder{})
			if err == nil || !strings.Contains(err.Error(), "refusing to overwrite") || !strings.Contains(err.Error(), existing) {
				t.Fatalf("got %v", err)
			}
			if calls := androidSigningCalls(http.Calls); len(calls) != 1 || calls[0] != "GET "+androidKeyURL {
				t.Errorf("calls: %v", calls)
			}
			if data, err := os.ReadFile(existing); err != nil || string(data) != "precious" {
				t.Errorf("existing file changed: %q %v", data, err)
			}
		})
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
