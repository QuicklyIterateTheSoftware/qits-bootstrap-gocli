package ingress

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// --- BootstrapIngressPolicyTest ---------------------------------------------------------------
//
// The ingress serves the progress page and nothing else: no maven route (a seed build reads the
// qits-maven-seed volume as a named context) and no git route (every push dials the git host's
// wire alias from inside qits-net).

func TestTheProgressPolicy(t *testing.T) {
	policy := Policy{}
	for _, c := range []struct {
		name         string
		method, path string
		status       int
	}{
		// Public progress needs no credential but has exactly three GET doors.
		{"the page", "GET", "/", 0},
		{"the snapshot", "GET", "/state.json", 0},
		{"the stream", "GET", "/events", 0},
		{"HEAD is not GET", "HEAD", "/", 403},
		{"POST", "POST", "/", 403},
		{"the idp", "GET", "/idp/token", 403},
		// The two retired routes are gone, not merely gated: no credential opens them.
		{"maven", "GET", "/artifacts/maven/maven/eu/wohlben/qits/example/1/example.pom", 403},
		{"git refs", "GET", "/git/qits-bootstrap/info/refs", 403},
		{"git push", "POST", "/git/qits-bootstrap/git-receive-pack", 403},
		// Every other door.
		{"the git host's api", "GET", "/githost/api/repositories", 403},
		{"CONNECT", "CONNECT", "/", 405},
		{"a dot-dot", "GET", "/../idp/token", 403},
		{"an encoded dot-dot", "GET", "/%2e%2e/idp/token", 403},
		{"a double slash", "GET", "//state.json", 403},
	} {
		decision := policy.AuthorizeProgress(c.method, c.path)
		if decision.Status != c.status {
			t.Errorf("%s: %s %s answered %d, want %d", c.name, c.method, c.path, decision.Status, c.status)
		}
		if c.status == 0 && (decision.Target != UI || decision.Path != c.path || !decision.Permitted()) {
			t.Errorf("%s: %+v", c.name, decision)
		}
	}
}

func TestTheClearTextListenerRedirectsOnlyTheThreeDoors(t *testing.T) {
	policy := Policy{}
	for _, c := range []struct {
		method, path string
		want         bool
	}{
		{"GET", "/", true}, {"GET", "/state.json", true}, {"GET", "/events", true},
		{"GET", "/idp/token", false}, {"POST", "/", false},
		{"GET", "/artifacts/maven/maven", false}, {"GET", "/git/qits-bootstrap/info/refs", false},
	} {
		if got := policy.AllowedRoute(c.method, c.path); got != c.want {
			t.Errorf("%s %s: %v", c.method, c.path, got)
		}
	}
}

// --- BootstrapIngressLifecycleTest ------------------------------------------------------------

func ingressOf(t *testing.T, env map[string]string, mode Mode) *Lifecycle {
	t.Helper()
	cfg, err := config.FromEnv(env)
	if err != nil {
		t.Fatal(err)
	}
	l := NewLifecycle(cfg, &fakeDocker{}, &RunState{})
	l.SetMode(mode)
	return l
}

var domain = map[string]string{"QITS_DOMAIN": "wohlben.eu", "QITS_BOOTSTRAP_INGRESS_PUBLIC": "true"}

// The pair is the seed qits-certificates' export (qits-3261): the volume it writes for exactly
// this, in its current/tls.* layout — never the retired edges' volume, and never the CA volume,
// which holds the CA key.
func TestTheCertificateComesFromTheSeedExport(t *testing.T) {
	if CertificateVolume != platform.SeedTLSVolume || CertificateVolume == platform.CAVolume ||
		CertificateVolume == "qits-edge-letsencrypt" {
		t.Errorf("volume %q", CertificateVolume)
	}
	if Certificate != "/cert/current/tls.crt" || CertificateKey != "/cert/current/tls.key" {
		t.Errorf("%q %q", Certificate, CertificateKey)
	}
}

func TestTheAddressOfEachMode(t *testing.T) {
	for _, c := range []struct {
		name string
		env  map[string]string
		mode Mode
		want string
	}{
		{"the public TLS mode is the domain over https", domain, PublicTLS, "https://wohlben.eu"},
		// The cold-host mode. A fresh machine's certificate volume is empty, so the ingress serves
		// the domain over plain HTTP; pointing the operator at 443 on a box where nothing listens
		// would be a progress page nobody can open.
		{"a host with no certificate serves the same domain over plain HTTP", domain, PublicHTTP, "http://wohlben.eu"},
		{"local mode keeps the loopback-only door", map[string]string{}, Loopback, "http://localhost:8481"},
	} {
		got, err := ingressOf(t, c.env, c.mode).ProgressAddress()
		if err != nil || got != c.want {
			t.Errorf("%s: %q %v, want %q", c.name, got, err, c.want)
		}
	}
}

// The mode is the certificate volume's answer, not a knob's. Public mode was written for a
// re-bootstrap that keeps the pair its last run wrote; the same configuration on a machine that
// has never run this platform has to mean something else, because the container would die at
// startup on a key that is not there.
func TestTheCertificatePairOnTheVolumeDecidesWhichPublicModeItIs(t *testing.T) {
	for _, c := range []struct {
		public, present bool
		want            Mode
	}{
		{true, true, PublicTLS},
		{true, false, PublicHTTP},
		// A node told to stay private: the volume is not even asked.
		{false, true, Loopback},
		{false, false, Loopback},
	} {
		if got := Decide(c.public, c.present); got != c.want {
			t.Errorf("Decide(%v, %v) = %v, want %v", c.public, c.present, got, c.want)
		}
	}
}

// Both public modes answer to the domain's Host header; only one of them binds 443.
func TestBothPublicModesArePublicAndOnlyOneIsTLS(t *testing.T) {
	if !PublicTLS.IsPublic() || !PublicHTTP.IsPublic() || Loopback.IsPublic() {
		t.Error("public")
	}
	if PublicTLS.Scheme() != "https" || PublicHTTP.Scheme() != "http" {
		t.Error("scheme")
	}
}

// A retry reads the mode back out of the state file, so the operator is not told a different
// address from the one the retained container listens on. A file written before there were three
// modes records none, and the caller decides afresh.
func TestARecordedModeSurvivesAWorkerRetry(t *testing.T) {
	for recorded, want := range map[string]Mode{"PUBLIC_HTTP": PublicHTTP, "": 0, "PUBLIC_QUIC": 0,
		" PUBLIC_TLS ": PublicTLS, "LOOPBACK": Loopback} {
		if got := ModeOf(recorded, 0); got != want {
			t.Errorf("ModeOf(%q) = %v, want %v", recorded, got, want)
		}
	}
}

func TestTheStateFileLivesBesideTheDurableProgressJournal(t *testing.T) {
	got, err := StateFile("/root/qits/.qits-bootstrap-progress.json")
	if err != nil || got != "/root/qits/.qits-bootstrap-edge.env" {
		t.Errorf("%q %v", got, err)
	}
}

// --- the lifecycle against a fake daemon ------------------------------------------------------

type fakeDocker struct {
	mu        sync.Mutex
	names     []string
	services  []string
	image     string
	networks  []string
	certified bool
	ps        []string
	ran       [][]string
	removed   []string
	connected []string
}

func (f *fakeDocker) AllNames(context.Context) []string     { return f.names }
func (f *fakeDocker) ServiceNames(context.Context) []string { return f.services }
func (f *fakeDocker) SelfImage(context.Context) string      { return f.image }
func (f *fakeDocker) NetworksOf(context.Context, string) []string {
	return f.networks
}
func (f *fakeDocker) NetworkConnect(_ context.Context, network, container string, _ func(string)) proc.ProcessResult {
	f.connected = append(f.connected, network+" "+container)
	return proc.ProcessResult{}
}
func (f *fakeDocker) PsAll(context.Context, []string, string) proc.ProcessResult {
	return proc.ProcessResult{Captured: f.ps}
}
func (f *fakeDocker) RemoveContainer(_ context.Context, name string, _ func(string)) proc.ProcessResult {
	f.removed = append(f.removed, name)
	return proc.ProcessResult{}
}
func (f *fakeDocker) Run(_ context.Context, cmd *proc.Cmd, _ func(string)) proc.ProcessResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ran = append(f.ran, cmd.Argv())
	if strings.Contains(strings.Join(cmd.Argv(), " "), "test -f") && !f.certified {
		return proc.ProcessResult{ExitCode: 1}
	}
	return proc.ProcessResult{}
}

func lifecycle(t *testing.T, env map[string]string, d *fakeDocker) (*Lifecycle, *RunState, string) {
	t.Helper()
	cfg, err := config.FromEnv(env)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	state := &RunState{}
	l := NewLifecycle(cfg, d, state)
	progress := filepath.Join(dir, ".qits-bootstrap-progress.json")
	l.getenv = func(k string) string { return map[string]string{"QITS_PROGRESS_FILE": progress}[k] }
	l.now = func() time.Time { return time.Unix(1_800_000_000, 0) }
	return l, state, dir
}

func collect() (*[]string, func(string)) {
	var lines []string
	return &lines, func(line string) { lines = append(lines, line) }
}

// A cold host: the volume holds no pair, so the edge is the domain on port 80 alone, its
// environment carries no TLS half, and a retry restores the same mode from the state file.
func TestAColdHostStartsThePlainPublicDoorAndARetryKeepsIt(t *testing.T) {
	d := &fakeDocker{image: "qits-bootstrap:abc", names: []string{supervisor}}
	l, state, dir := lifecycle(t, domain, d)
	lines, out := collect()
	if err := l.Prepare(context.Background(), out); err != nil {
		t.Fatal(err)
	}
	if state.EnvFile != filepath.Join(dir, stateFile) || state.ExpiresAt != 1_800_000_000+8*3600 {
		t.Fatalf("state %+v", state)
	}
	if l.Mode() != PublicHTTP {
		t.Fatalf("mode %v", l.Mode())
	}
	if err := l.Start(context.Background(), out); err != nil {
		t.Fatal(err)
	}
	env, _ := os.ReadFile(state.EnvFile)
	want := "QITS_WEB_BIND=false\nQITS_BOOTSTRAP_INGRESS_INTERNAL_PORT=8080\n" +
		"QITS_BOOTSTRAP_INGRESS_HOST=wohlben.eu\nQITS_BOOTSTRAP_INGRESS_EXPIRES_AT=1800028800\n" +
		"QITS_BOOTSTRAP_INGRESS_UI_UPSTREAM=http://qits-bootstrap-progress:8480\n" +
		"QITS_BOOTSTRAP_INGRESS_MODE=PUBLIC_HTTP\n"
	if string(env) != want {
		t.Errorf("environment\n%q\nwant\n%q", env, want)
	}
	if info, _ := os.Stat(state.EnvFile); info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", info.Mode().Perm())
	}
	if len(d.connected) != 1 || d.connected[0] != "qits-net qits-bootstrap-progress" {
		t.Errorf("connected %q", d.connected)
	}
	run := strings.Join(d.ran[len(d.ran)-1], " ")
	for _, part := range []string{"--name qits-bootstrap-edge", "-p 80:8080", "--env-file " + state.EnvFile,
		"qits-bootstrap:abc bootstrap-edge", "--cap-drop ALL", "no-new-privileges"} {
		if !strings.Contains(run, part) {
			t.Errorf("%q lacks %q", run, part)
		}
	}
	if strings.Contains(run, "443") || strings.Contains(run, "/cert") {
		t.Errorf("the plain door binds TLS: %q", run)
	}
	joined := strings.Join(*lines, "\n")
	for _, part := range []string{"qits-certificates-seed-tls holds no certificate pair yet",
		"  bootstrap edge prepared (PUBLIC_HTTP, expires 2027-01-15T16:00:00Z)",
		"  bootstrap ingress: http://wohlben.eu (plain HTTP on the domain, no certificate on the volume yet, expires 2027-01-15T16:00:00Z)"} {
		if !strings.Contains(joined, part) {
			t.Errorf("%q lacks %q", joined, part)
		}
	}

	// The worker retry: the state file says PUBLIC_HTTP even though the volume now holds a pair.
	d.certified = true
	again, state2, _ := lifecycle(t, domain, d)
	again.getenv = l.getenv
	if err := again.Prepare(context.Background(), out); err != nil {
		t.Fatal(err)
	}
	if again.Mode() != PublicHTTP || state2.ExpiresAt != 1_800_028_800 || state2.EnvFile != state.EnvFile {
		t.Errorf("restored %v %+v", again.Mode(), state2)
	}

	l.Stop(context.Background(), out)
	if _, err := os.Stat(state.EnvFile); !os.IsNotExist(err) {
		t.Error("the env file outlived the run")
	}
}

// A re-bootstrap with a pair holds 443 until it gives it to the seed registry.
func TestTheTLSDoorGivesItsPortToTheSeedRegistry(t *testing.T) {
	d := &fakeDocker{image: "qits-bootstrap:abc", certified: true}
	l, state, _ := lifecycle(t, domain, d)
	_, out := collect()
	if err := l.Prepare(context.Background(), out); err != nil {
		t.Fatal(err)
	}
	if err := l.Start(context.Background(), out); err != nil {
		t.Fatal(err)
	}
	run := strings.Join(d.ran[len(d.ran)-1], " ")
	if !strings.Contains(run, "-p 443:8443") || !strings.Contains(run, "qits-certificates-seed-tls:/cert:ro") {
		t.Errorf("%q", run)
	}
	env, _ := os.ReadFile(state.EnvFile)
	if !strings.Contains(string(env), "QITS_BOOTSTRAP_INGRESS_TLS_KEY=/cert/current/tls.key\n") {
		t.Errorf("%q", env)
	}
	if !l.HoldsTLS() {
		t.Fatal("does not hold TLS")
	}
	d.names = []string{Container}
	released, err := l.ReleaseTLS(context.Background(), out)
	if err != nil || !released {
		t.Fatalf("%v %v", released, err)
	}
	if len(d.removed) != 1 || d.removed[0] != Container {
		t.Errorf("removed %q", d.removed)
	}
	if address, _ := l.ProgressAddress(); address != "http://wohlben.eu" || l.HoldsTLS() {
		t.Errorf("after the release %q", address)
	}
	if released, _ := l.ReleaseTLS(context.Background(), out); released {
		t.Error("released twice")
	}
}

// A rerun over a seed stack that already runs the registry starts on port 80 alone.
func TestARerunOverTheSeedRegistryTakesPort80Alone(t *testing.T) {
	d := &fakeDocker{image: "qits-bootstrap:abc", certified: true, services: []string{"qits_prod-qits-artifacts-goservice"}}
	l, _, _ := lifecycle(t, domain, d)
	_, out := collect()
	if err := l.Prepare(context.Background(), out); err != nil {
		t.Fatal(err)
	}
	if err := l.Start(context.Background(), out); err != nil {
		t.Fatal(err)
	}
	if l.Mode() != PublicHTTP {
		t.Errorf("mode %v", l.Mode())
	}
}

// Only expired containers with our exact label are taken.
func TestReconcileTakesOnlyExpiredIngresses(t *testing.T) {
	d := &fakeDocker{image: "qits-bootstrap:abc", ps: []string{"old|1", "live|9999999999", "odd|", "bare"}}
	l, _, _ := lifecycle(t, map[string]string{}, d)
	_, out := collect()
	l.reconcile(context.Background(), out)
	if strings.Join(d.removed, ",") != "old,odd" {
		t.Errorf("removed %q", d.removed)
	}
}

func TestIngressRequiresTheWebView(t *testing.T) {
	l, _, _ := lifecycle(t, map[string]string{"QITS_WEB": "0"}, &fakeDocker{})
	err := l.Prepare(context.Background(), func(string) {})
	if err == nil || err.Error() != "QITS_BOOTSTRAP_INGRESS requires QITS_WEB=1: its fixed UI upstream is qits-bootstrap-cli:8480" {
		t.Errorf("%v", err)
	}
}

// --- BootstrapIngressServerTest: real HTTP proxy checks ---------------------------------------

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func send(t *testing.T, client *http.Client, method, address, authorization string) (*http.Response, string) {
	t.Helper()
	request, _ := http.NewRequest(method, address, nil)
	if authorization != "" {
		request.Header.Set("Authorization", authorization)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	return response, string(body)
}

var plainClient = &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func TestStreamsTheUiWithoutForwardingAnAuthorizationHeader(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	ui := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Path+" "+r.Header.Get("Authorization")+"|"+r.Header.Get("X-Forwarded-For"))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: live\ndata: one\n\n")
	})}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = ui.Serve(listener) }()
	defer ui.Close()

	edgePort := freePort(t)
	upstream, _ := url.Parse("http://" + listener.Addr().String())
	server, err := NewServer(Settings{Port: edgePort, Host: "127.0.0.1", UIUpstream: upstream})
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	edge := "http://127.0.0.1:" + itoa(edgePort)

	response, body := send(t, plainClient, "GET", edge+"/events", "Basic anything")
	if response.StatusCode != 200 || response.Header.Get("Content-Type") != "text/event-stream" ||
		!strings.Contains(body, "event: live") {
		t.Errorf("%d %q %q", response.StatusCode, response.Header.Get("Content-Type"), body)
	}
	if response, _ := send(t, plainClient, "GET", edge+"/state.json", ""); response.StatusCode != 200 {
		t.Errorf("state %d", response.StatusCode)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(seen, ",") != "/events |,/state.json |" {
		t.Errorf("the upstream saw %q", seen)
	}
}

// The retired maven and git routes answer 403 and reach no upstream at all.
func TestRejectsEveryOtherRouteBeforeAnyUpstreamIsContacted(t *testing.T) {
	edgePort := freePort(t)
	upstream, _ := url.Parse("http://127.0.0.1:9")
	server, err := NewServer(Settings{Port: edgePort, Host: "127.0.0.1", UIUpstream: upstream})
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	edge := "http://127.0.0.1:" + itoa(edgePort)
	for path, want := range map[string]int{
		"/":          503, // bad fixed upstream
		"/idp/token": 403,
		"/artifacts/maven/maven/eu/wohlben/qits/example/1/example-1.pom": 403,
		"/git/qits-bootstrap/info/refs":                                  403,
		"/%2e%2e/idp/token":                                              403,
	} {
		if response, _ := send(t, plainClient, "GET", edge+path, ""); response.StatusCode != want {
			t.Errorf("%s answered %d, want %d", path, response.StatusCode, want)
		}
	}
}

// With a pair: the plain port redirects the three doors to https on the host, and refuses the
// rest; the TLS port proxies.
func TestTheTLSModeRedirectsThePlainPortAndProxiesOnTLS(t *testing.T) {
	dir := t.TempDir()
	certificate, key := selfSigned(t, dir)
	ui := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "page")
	})}
	listener, _ := net.Listen("tcp", "127.0.0.1:0")
	go func() { _ = ui.Serve(listener) }()
	defer ui.Close()
	upstream, _ := url.Parse("http://" + listener.Addr().String())
	plain, secure := freePort(t), freePort(t)
	for secure == plain {
		secure = freePort(t)
	}
	server, err := NewServer(Settings{Port: plain, Host: "wohlben.eu", UIUpstream: upstream,
		TLS: &TLS{Port: secure, Certificate: certificate, Key: key}})
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	response, _ := send(t, plainClient, "GET", "http://127.0.0.1:"+itoa(plain)+"/state.json?x=1", "")
	if response.StatusCode != 308 || response.Header.Get("Location") != "https://wohlben.eu/state.json?x=1" {
		t.Errorf("%d %q", response.StatusCode, response.Header.Get("Location"))
	}
	if response, _ := send(t, plainClient, "GET", "http://127.0.0.1:"+itoa(plain)+"/idp/token", ""); response.StatusCode != 403 {
		t.Errorf("redirected %d", response.StatusCode)
	}
	insecure := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil,
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	if response, body := send(t, insecure, "GET", "https://127.0.0.1:"+itoa(secure)+"/", ""); response.StatusCode != 200 || body != "page" {
		t.Errorf("%d %q", response.StatusCode, body)
	}
}

func TestAMissingCertificateFailsTheStart(t *testing.T) {
	upstream, _ := url.Parse("http://127.0.0.1:9")
	server, err := NewServer(Settings{Port: freePort(t), Host: "h", UIUpstream: upstream,
		TLS: &TLS{Port: freePort(t), Certificate: "/nonexistent/tls.crt", Key: "/nonexistent/tls.key"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Start(); err == nil {
		server.Close()
		t.Error("started without a certificate")
	}
}

func TestTheSettingsComeFromTheEnvironmentFile(t *testing.T) {
	env := map[string]string{
		"QITS_BOOTSTRAP_INGRESS_INTERNAL_PORT": "8080",
		"QITS_BOOTSTRAP_INGRESS_HOST":          "wohlben.eu",
		"QITS_BOOTSTRAP_INGRESS_UI_UPSTREAM":   "http://qits-bootstrap-progress:8480",
	}
	getenv := func(k string) string { return env[k] }
	settings, err := SettingsFromEnvironment(getenv)
	if err != nil || settings.Port != 8080 || settings.Host != "wohlben.eu" || settings.TLS != nil ||
		settings.UIUpstream.Host != "qits-bootstrap-progress:8480" {
		t.Fatalf("%+v %v", settings, err)
	}
	env["QITS_BOOTSTRAP_INGRESS_TLS_KEY"] = Certificate
	if _, err := SettingsFromEnvironment(getenv); err == nil || err.Error() != "QITS_BOOTSTRAP_INGRESS_TLS_PORT is required" {
		t.Errorf("%v", err)
	}
	env["QITS_BOOTSTRAP_INGRESS_TLS_PORT"] = "8443"
	env["QITS_BOOTSTRAP_INGRESS_TLS_CERTIFICATE"] = Certificate
	if settings, err := SettingsFromEnvironment(getenv); err != nil || settings.TLS.Port != 8443 {
		t.Errorf("%+v %v", settings, err)
	}
	env["QITS_BOOTSTRAP_INGRESS_INTERNAL_PORT"] = "eighty"
	if _, err := SettingsFromEnvironment(getenv); err == nil || err.Error() != "QITS_BOOTSTRAP_INGRESS_INTERNAL_PORT must be an integer" {
		t.Errorf("%v", err)
	}
	delete(env, "QITS_BOOTSTRAP_INGRESS_HOST")
	env["QITS_BOOTSTRAP_INGRESS_INTERNAL_PORT"] = "0"
	if _, err := SettingsFromEnvironment(getenv); err == nil || err.Error() != "QITS_BOOTSTRAP_INGRESS_HOST is required" {
		t.Errorf("%v", err)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func selfSigned(t *testing.T, dir string) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "wohlben.eu"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDer, _ := x509.MarshalECPrivateKey(key)
	certificate, keyFile := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	_ = os.WriteFile(certificate, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	_ = os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDer}), 0o600)
	return certificate, keyFile
}
