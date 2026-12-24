package api

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

var ctx = context.Background()

// --- HttpTest ------------------------------------------------------------------------------------

func TestAPeerThatAcceptsAndNeverAnswersCannotFreezeTheBootstrap(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			time.Sleep(5 * time.Second)
			c.Close()
		}
	}()
	started := time.Now()
	r := NewHTTPTimeout(100*time.Millisecond).Get(ctx, "http://"+ln.Addr().String()+"/run", map[string]string{})
	if r.Status != 0 {
		t.Fatalf("status %d, want 0", r.Status)
	}
	if time.Since(started) >= 3*time.Second {
		t.Fatalf("took %s", time.Since(started))
	}
}

func TestHTTPSendsWhatEachShapeSays(t *testing.T) {
	type got struct{ method, ctype, body, auth string }
	var seen []got
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := new(strings.Builder)
		_, _ = ioCopy(b, r)
		seen = append(seen, got{r.Method, r.Header.Get("Content-Type"), b.String(), r.Header.Get("Authorization")})
		w.WriteHeader(201)
		_, _ = w.Write([]byte("made"))
	}))
	defer srv.Close()
	h := NewHTTP()
	if r := h.Post(ctx, srv.URL, nil); r.Status != 201 || r.Body != "made" {
		t.Fatalf("%+v", r)
	}
	h.PostJSON(ctx, srv.URL, `{"a":1}`, nil)
	h.PostForm(ctx, srv.URL, "u", "p", map[string]string{"grant_type": "client_credentials", "audience": "a b"})
	want := []got{
		{"POST", "", "", ""},
		{"POST", "application/json", `{"a":1}`, ""},
		{"POST", "application/x-www-form-urlencoded", "audience=a+b&grant_type=client_credentials", Basic("u", "p")},
	}
	if !reflect.DeepEqual(seen, want) {
		t.Fatalf("got %+v", seen)
	}
}

func ioCopy(b *strings.Builder, r *http.Request) (int64, error) {
	buf := make([]byte, 4096)
	var n int64
	for {
		k, err := r.Body.Read(buf)
		b.Write(buf[:k])
		n += int64(k)
		if err != nil {
			return n, nil
		}
	}
}

func TestDescribe(t *testing.T) {
	for _, c := range []struct {
		r    Response
		want string
	}{
		{Response{0, "refused"}, "no answer (refused)"},
		{Response{204, ""}, "204"},
		{Response{404, "gone"}, "404: gone"},
		{Response{500, strings.Repeat("x", 400)}, "500: " + strings.Repeat("x", 300)},
	} {
		if got := c.r.Describe(); got != c.want {
			t.Errorf("%+v: %q", c.r, got)
		}
	}
}

// --- JsonTest ------------------------------------------------------------------------------------

func TestJSONObject(t *testing.T) {
	for _, c := range []struct{ name, got, want string }{
		{"every ordinary value is quoted", Object("name", "prod", "network", "qits-net"), `{"name":"prod","network":"qits-net"}`},
		// platform must reach the deployer as true, not "true". Whether the far side would coerce
		// the string is not the point — the payload is a contract with another repository, and one
		// that only works because the far side is lenient breaks on the day it stops being.
		{"a verbatim value is written as itself", Object("name", "prod", "platform", Verbatim("true")), `{"name":"prod","platform":true}`},
		// A value that merely looks like a boolean is still a string — the reason for the marker.
		{"a string that looks like a boolean stays a string", Object("name", "true"), `{"name":"true"}`},
		{"quoting escapes what would break the document", Object("detail", "a \"quoted\" line\nand a \\ backslash"),
			`{"detail":"a \"quoted\" line\nand a \\ backslash"}`},
	} {
		if c.got != c.want {
			t.Errorf("%s: %s", c.name, c.got)
		}
	}
}

func TestJSONNodeReadsAsJacksonDoes(t *testing.T) {
	n := Parse(`{"a":{"b":[1,"x",true,null]},"n":null}`)
	if n.Path("a").Path("b").At(1).AsText() != "x" || n.Path("a").Path("b").At(0).AsText() != "1" {
		t.Fatal("path")
	}
	if Text(n, "n") != "" || n.Path("n").AsText() != "null" || n.Path("zz").AsText() != "" {
		t.Fatal("null and missing")
	}
	if !Parse("not json").IsMissing() || !Parse("").IsObject() {
		t.Fatal("parse")
	}
}

// --- HttpProbeTest -------------------------------------------------------------------------------

const probeURL = "https://system.qits.qits-dev.eu/system/api/targets/install.sh"

func TestAProbeAnswerIsReadBackAsTheResponseItWas(t *testing.T) {
	line := ProbeLine(probeURL, Response{421, "Misdirected\n  Request"})
	if line != "421 "+probeURL+" Misdirected Request" {
		t.Fatal(line)
	}
	if got := ProbeRead([]string{line}); !reflect.DeepEqual(got, map[string]Response{probeURL: {421, "Misdirected Request"}}) {
		t.Fatal(got)
	}
}

// No answer is status 0 with its reason, and describes itself the way the phase logs it.
func TestNoProbeAnswerKeepsItsReason(t *testing.T) {
	line := ProbeLine(probeURL, Response{0, "x509: certificate signed by unknown authority"})
	read := ProbeRead([]string{line})[probeURL]
	if read.Reached() || read.Describe() != "no answer (x509: certificate signed by unknown authority)" {
		t.Fatal(read)
	}
}

// A long body is cut, an empty one leaves no trailing field, and noise lines are passed over.
func TestProbeBodiesAreCutAndNoiseIsIgnored(t *testing.T) {
	cutLine := ProbeLine(probeURL, Response{200, strings.Repeat("x", ProbeBodyLimit+50)})
	empty := ProbeLine("https://ci.qits.qits-dev.eu/ci/q/health/ready", Response{401, ""})
	read := ProbeRead([]string{"$ docker run --rm …", "OpenJDK 64-Bit Server VM warning: something", cutLine, empty})
	if len(read) != 2 || len(read[probeURL].Body) != ProbeBodyLimit {
		t.Fatal(read)
	}
	if empty != "401 https://ci.qits.qits-dev.eu/ci/q/health/ready" {
		t.Fatal(empty)
	}
	if read["https://ci.qits.qits-dev.eu/ci/q/health/ready"] != (Response{401, ""}) {
		t.Fatal(read)
	}
}

// --- HetznerZoneTest -----------------------------------------------------------------------------

// The one write a cold boot makes into the zone (qits-3273), in qits-dns's shape: its label, its
// TTL and an absolute CNAME value. qits-dns then adopts the record and changes nothing.
func TestACreatedRecordCarriesQitsDnsLabelAndTTLAndAnAbsoluteCNAME(t *testing.T) {
	h := answering(201, "{}")
	answer := NewHetznerZone(h, "https://hetzner.test/v1", "tok", "Qits-Dev.eu").
		Create(ctx, "registry.qits", "CNAME", []string{"node.qits-dev.eu"}, Public)
	if !answer.OK() || !reflect.DeepEqual(h.urls(), []string{"https://hetzner.test/v1/zones/qits-dev.eu/rrsets"}) {
		t.Fatal(answer, h.urls())
	}
	want := Parse(`{"name":"registry.qits","type":"CNAME","ttl":60,"labels":{"qits-exposure":"public"},"records":[{"value":"node.qits-dev.eu."}]}`)
	if !reflect.DeepEqual(Parse(h.calls[0].body).Value(), want.Value()) {
		t.Fatal(h.calls[0].body)
	}
	if h.calls[0].headers["Authorization"] != "Bearer tok" {
		t.Fatal(h.calls[0].headers)
	}
}

func TestAnAddressRecordIsWrittenAsGiven(t *testing.T) {
	h := answering(201, "{}")
	NewHetznerZone(h, "https://hetzner.test/v1", "tok", "qits-dev.eu").Create(ctx, "node", "A", []string{"203.0.113.7"}, Public)
	if v := Parse(h.calls[0].body).Path("records").At(0).Path("value").AsText(); v != "203.0.113.7" {
		t.Fatal(v)
	}
}

func TestTheZoneIsReadEveryPage(t *testing.T) {
	h := &recorder{answer: func(call string) Response {
		if strings.HasSuffix(call, "&page=1") {
			return Response{200, `{"rrsets":[{"name":"node","type":"A","records":[{"value":"1.2.3.4"}],"ttl":300}],"meta":{"pagination":{"next_page":2}}}`}
		}
		return Response{200, `{"rrsets":[{"name":"registry.qits","type":"CNAME","records":[{"value":"node.x."}]}],"meta":{"pagination":{"next_page":null}}}`}
	}}
	l := NewHetznerZone(h, "https://h/v1", "tok", "x").Labelled(ctx, Public)
	if !l.OK() || len(l.RrSets) != 2 || l.RrSets[0].TTL != 300 || l.RrSets[1].TTL != 60 {
		t.Fatal(l)
	}
	if h.calls[0].url != "https://h/v1/zones/x/rrsets?label_selector=qits-exposure%3Dpublic&per_page=100&page=1" {
		t.Fatal(h.calls[0].url)
	}
	if NewHetznerZone(answering(401, "no"), "https://h/v1", "tok", "x").Labelled(ctx, Public).OK() {
		t.Fatal("a refused page is the whole read's failure")
	}
}

// --- EventsApiTest -------------------------------------------------------------------------------

const eventsBase = "http://dev-qits-events:8080/events"

// The event feed's reads present the bootstrap's token (qits-3273): the deployed qits-events checks
// credentials itself (qits-3260) and answers a bare read 401. Health stays bare.
func TestAPageReadPresentsTheTokenItIsGiven(t *testing.T) {
	h := answering(200, `{"events":[]}`)
	NewEventsAPI(h, eventsBase, Fixed("Bearer t")).Page(ctx, "", false, 1)
	if h.calls[0].headers["Authorization"] != "Bearer t" {
		t.Fatal(h.calls[0].headers)
	}
	if h.calls[0].url != eventsBase+"/api/events?order=desc&limit=1" {
		t.Fatal(h.calls[0].url)
	}
	NewEventsAPI(h, eventsBase, nil).Page(ctx, "2026-01-01T00:00:00Z,a", true, 50)
	if h.calls[1].url != eventsBase+"/api/events?order=asc&limit=50&cursor=2026-01-01T00%3A00%3A00Z%2Ca" {
		t.Fatal(h.calls[1].url)
	}
}

func TestNoTokenYetIsABareReadAndHealthIsAlwaysBare(t *testing.T) {
	h := answering(200, `{"events":[]}`)
	NewEventsAPI(h, eventsBase, Fixed("")).Page(ctx, "", false, 1)
	NewEventsAPI(h, eventsBase, Fixed("Bearer t")).Health(ctx)
	for _, c := range h.calls {
		if len(c.headers) != 0 {
			t.Fatal(c.headers)
		}
	}
}

// --- ReleaseApiTest ------------------------------------------------------------------------------

const releaseBase = "http://prod-qits-release:8080"

func TestARequestIsOpenedReadAndListedUnderTheRepository(t *testing.T) {
	h := answering(200, "{}")
	release := NewReleaseAPI(h, Fixed(releaseBase+"/"), FixedCredential("t"))
	release.Open(ctx, "repo-1", "bootstrap/abc")
	release.Request(ctx, "repo-1", "qcs-rr-1")
	release.Requests(ctx, "repo-1")
	var calls []string
	for _, c := range h.calls {
		calls = append(calls, strings.TrimSpace(c.call+" "+c.body))
		if c.headers["Authorization"] != "Bearer t" {
			t.Fatal(c.headers)
		}
	}
	want := []string{
		"POST " + releaseBase + "/release/api/repositories/repo-1/release-requests {\"branch\":\"bootstrap/abc\"}",
		"GET " + releaseBase + "/release/api/repositories/repo-1/release-requests/qcs-rr-1",
		"GET " + releaseBase + "/release/api/repositories/repo-1/release-requests?state=all",
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatal(calls)
	}
}

func TestAPathSegmentIsEncoded(t *testing.T) {
	h := answering(200, "{}")
	NewReleaseAPI(h, Fixed(releaseBase), FixedCredential("t")).Request(ctx, "a b", "x/y")
	if h.calls[0].url != releaseBase+"/release/api/repositories/a%20b/release-requests/x%2Fy" {
		t.Fatal(h.calls[0].url)
	}
}

func TestNoBearerIsNoCall(t *testing.T) {
	h := answering(200, "{}")
	_, err := NewReleaseAPI(h, Fixed(releaseBase), FixedCredential("")).Requests(ctx, "r")
	if err == nil || !strings.Contains(err.Error(), "no bearer") || len(h.calls) != 0 {
		t.Fatal(err, h.calls)
	}
}

func TestMaintenanceIsAskedForOneRepositoryByName(t *testing.T) {
	h := answering(200, "{}")
	NewMaintenanceAPI(h, Fixed("http://prod-qits-maintenance-goservice:8080"), FixedCredential("t")).Repository(ctx, "qits-idp-service")
	if h.calls[0].call != "GET http://prod-qits-maintenance-goservice:8080/maintenance/api/repositories/qits-idp-service" ||
		h.calls[0].headers["Authorization"] != "Bearer t" {
		t.Fatal(h.calls[0])
	}
}

// --- ArtifactsApiTest ----------------------------------------------------------------------------

const artifactsBase = "http://prod-qits-artifacts:8080/artifacts"

// The one publish this type makes. It presents the credential it is given, and not the one the
// reads use — a publishing identity that lives for the publish phase, and a machine token that
// lives for the boot.
func TestTheDaemonPublishCarriesTheCredentialItIsGiven(t *testing.T) {
	h := answering(200, "{}")
	NewArtifactsAPI(h, Fixed(artifactsBase), nil).PublishDaemon(ctx, "qits-ci-daemon", "abc123", "/tmp/qits-ci-daemon", "Bearer publish-token")
	if !reflect.DeepEqual(h.urls(), []string{artifactsBase + "/daemons/qits-ci-daemon/abc123"}) ||
		h.calls[0].headers["Authorization"] != "Bearer publish-token" {
		t.Fatal(h.calls)
	}
}

// Nothing to present is nothing sent — the ungated seed store, as it was.
func TestAPublishWithNoCredentialIsMadeBare(t *testing.T) {
	h := answering(200, "{}")
	NewArtifactsAPI(h, Fixed(artifactsBase), nil).PublishDaemon(ctx, "qits-ci-daemon", "abc123", "/tmp/qits-ci-daemon", "")
	if len(h.calls[0].headers) != 0 {
		t.Fatal(h.calls[0].headers)
	}
}

// The probe is credentialed too, and it has to be. A gated store answers an anonymous HEAD with a
// 401, which is not a 404: the probe would read "already published" out of a refusal and skip the
// publish the boot needs.
func TestEveryProbeCarriesTheRunsOwnReadToken(t *testing.T) {
	h := answering(200, "{}")
	a := NewArtifactsAPI(h, Fixed(artifactsBase), FixedCredential("Bearer read-token"))
	a.DaemonPublished(ctx, "qits-ci-daemon", "abc123")
	a.NpmPublished(ctx, "@qits/ui-components", "0.0.4")
	a.MavenPublished(ctx, "eu/wohlben/qits", "qits-eventstream", "1.2.3", "jar")
	a.ImagePublished(ctx, "qits/ci", "2026.919.1")
	for _, c := range h.calls {
		if c.headers["Authorization"] != "Bearer read-token" {
			t.Fatal(c)
		}
	}
	// The manifest Accept header is still there beside it: a registry answers 404 for a manifest
	// whose media type the caller did not ask for.
	if h.calls[3].headers["Accept"] != ManifestTypes || h.calls[3].url != "http://prod-qits-artifacts:8080/v2/qits/ci/manifests/2026.919.1" {
		t.Fatal(h.calls[3])
	}
	if h.calls[1].url != artifactsBase+"/npm/npm/@qits/ui-components/-/ui-components-0.0.4.tgz" {
		t.Fatal(h.calls[1].url)
	}
}

func TestHealthIsTheOneCallThatPresentsNothing(t *testing.T) {
	h := answering(200, "{}")
	NewArtifactsAPI(h, Fixed(artifactsBase), FixedCredential("Bearer read-token")).Health(ctx)
	if len(h.calls[0].headers) != 0 {
		t.Fatal(h.calls[0].headers)
	}
}

func TestAProbeWithNoTokenYetIsMadeBare(t *testing.T) {
	h := answering(200, "{}")
	NewArtifactsAPI(h, Fixed(artifactsBase), FixedCredential("")).DaemonPublished(ctx, "qits-ci-daemon", "abc123")
	if len(h.calls[0].headers) != 0 {
		t.Fatal(h.calls[0].headers)
	}
}

// A refused probe stops the caller rather than reading "not published" (qits-3273): every private
// service checks credentials itself, so a 401 or 403 says nothing about the store's content. A 404
// is still "not there".
func TestARefusedProbeIsAnErrorAndANotFoundIsFalse(t *testing.T) {
	for _, status := range []int{401, 403} {
		a := NewArtifactsAPI(answering(status, ""), Fixed(artifactsBase), nil)
		_, err := a.MavenPublished(ctx, "eu/wohlben/qits", "qits-x", "1", "jar")
		if err == nil || !strings.Contains(err.Error(), "HTTP "+itoa(status)) || !strings.Contains(err.Error(), "qits-x:1") {
			t.Fatal(err)
		}
		if _, err := a.ImagePublished(ctx, "qits/ci", "2026.919.1"); err == nil {
			t.Fatal("image")
		}
		if _, err := a.NpmPublished(ctx, "@qits/ui-components", "0.0.4"); err == nil {
			t.Fatal("npm")
		}
		if _, err := a.DaemonPublished(ctx, "qits-ci-daemon", "abc123"); err == nil {
			t.Fatal("daemon")
		}
	}
	a := NewArtifactsAPI(answering(404, ""), Fixed(artifactsBase), FixedCredential("Bearer t"))
	for _, f := range []func() (bool, error){
		func() (bool, error) { return a.MavenPublished(ctx, "eu/wohlben/qits", "qits-x", "1", "jar") },
		func() (bool, error) { return a.ImagePublished(ctx, "qits/ci", "2026.919.1") },
		func() (bool, error) { return a.NpmPublished(ctx, "@qits/ui-components", "0.0.4") },
		func() (bool, error) { return a.DaemonPublished(ctx, "qits-ci-daemon", "abc123") },
	} {
		if held, err := f(); held || err != nil {
			t.Fatal(held, err)
		}
	}
}

// --- BootstrapPublishCredentialTest --------------------------------------------------------------

const issuer = "http://qits-idp:8080/idp"
const clients = issuer + "/api/clients"
const issuedID = "dyn-bootstrap-publish-prod-qits-boot-abc"

// idpFake is the idp, as far as the credential can see it: a commission, a token endpoint and a
// DELETE.
type idpFake struct {
	recorder
	minted         int
	lifetime       int
	commission     Response
	decommission   Response
	commissionBody string
}

func newIdpFake() *idpFake {
	f := &idpFake{lifetime: 3600,
		commission:   Response{201, `{"clientId":"` + issuedID + `","secret":"issued-secret","gitRefs":[]}`},
		decommission: Response{204, ""}}
	f.answer = func(call string) Response {
		switch {
		case strings.HasPrefix(call, "POST "):
			return f.commission
		case strings.HasPrefix(call, "FORM "):
			f.minted++
			return Response{200, `{"access_token":"minted-` + itoa(f.minted) + `","expires_in":` + itoa(f.lifetime) + `}`}
		}
		return f.decommission
	}
	return f
}

func credential(h Requester) *BootstrapPublishCredential {
	return NewBootstrapPublishCredential(h, NewIdpAPI(h, issuer), issuer, "prod-qits-bootstrap", "boot-secret", "prod-qits-bootstrap", "qits-platform")
}

// The commission, whole. The kind is what gives the credential qits:ci-run in the idp's own code
// map — publishing is CI's door — and the empty ref list is the other half of the ruling: it may
// publish, and it may push nothing.
func TestTheCommissionAsksForTheKindWhoseRoleIsCiRunAndForNoGitRefsAtAll(t *testing.T) {
	f := newIdpFake()
	if _, err := credential(f).Bearer(ctx); err != nil {
		t.Fatal(err)
	}
	if f.calls[0].url != clients {
		t.Fatal(f.calls[0])
	}
	for _, want := range []string{`"contextKind":"bootstrap-publish"`, `"contextId":"prod-qits-bootstrap"`, `"gitRefs":[]`} {
		if !strings.Contains(f.calls[0].body, want) {
			t.Fatal(f.calls[0].body)
		}
	}
	// A commissioned client may not commission another, so the caller is the static pair this
	// program owns — Basic, as the idp's own rule has it.
	if f.calls[0].headers["Authorization"] != Basic("prod-qits-bootstrap", "boot-secret") {
		t.Fatal(f.calls[0].headers)
	}
}

func TestTheCredentialIsCommissionedOnceAndTheTokenIsHeldUntilItNearsItsEnd(t *testing.T) {
	f := newIdpFake()
	c := credential(f)
	for i := 0; i < 2; i++ {
		if b, _ := c.Bearer(ctx); b != "minted-1" {
			t.Fatal(b)
		}
	}
	if !reflect.DeepEqual(f.urls(), []string{clients, issuer + "/token"}) || c.ClientID() != issuedID {
		t.Fatal(f.urls())
	}
}

// A token shorter than the margin is re-minted every time it is asked for.
func TestATokenInsideTheMarginIsMintedAgain(t *testing.T) {
	f := newIdpFake()
	f.lifetime = 30
	c := credential(f)
	b1, _ := c.Bearer(ctx)
	b2, _ := c.Bearer(ctx)
	if b1 != "minted-1" || b2 != "minted-2" || !reflect.DeepEqual(f.urls(), []string{clients, issuer + "/token", issuer + "/token"}) {
		t.Fatal(b1, b2, f.urls())
	}
}

// Handed back as ITSELF, once.
func TestTheCredentialIsHandedBackAsItselfAndOnlyOnce(t *testing.T) {
	f := newIdpFake()
	c := credential(f)
	c.Bearer(ctx)
	if got := c.Delete(ctx); got != "handed back "+issuedID {
		t.Fatal(got)
	}
	if got := c.Delete(ctx); got != "" {
		t.Fatal(got)
	}
	c.Close(ctx)
	if !reflect.DeepEqual(f.urls(), []string{clients, issuer + "/token", clients + "/" + issuedID}) {
		t.Fatal(f.urls())
	}
	if f.calls[2].headers["Authorization"] != Basic(issuedID, "issued-secret") {
		t.Fatal(f.calls[2].headers)
	}
}

// A publish that FAILED is exactly when a credential would be left standing, so the hand-back runs
// on that path too.
func TestAPublishThatFailedStillHandsTheCredentialBack(t *testing.T) {
	f := newIdpFake()
	c := credential(f)
	func() {
		defer c.Close(ctx)
		c.Bearer(ctx)
	}()
	if f.calls[len(f.calls)-1].url != clients+"/"+issuedID {
		t.Fatal(f.urls())
	}
	// And nothing may publish afterwards.
	if _, err := c.Bearer(ctx); err == nil || !strings.Contains(err.Error(), "handed back") {
		t.Fatal(err)
	}
}

// A docker push takes the pair, not a bearer.
func TestThePairIsTheSameCommissionAndIsRefusedOnceHandedBack(t *testing.T) {
	f := newIdpFake()
	c := credential(f)
	pair, _ := c.Pair(ctx)
	c.Pair(ctx)
	if pair.ClientID != issuedID || pair.Secret == "" || !reflect.DeepEqual(f.urls(), []string{clients}) {
		t.Fatal(pair, f.urls())
	}
	if strings.Contains(pair.String(), pair.Secret) {
		t.Fatal("printing the pair prints the secret")
	}
	c.Delete(ctx)
	if _, err := c.Pair(ctx); err == nil || !strings.Contains(err.Error(), "handed back") {
		t.Fatal(err)
	}
}

func TestARunThatCommissionedNothingSendsNoDelete(t *testing.T) {
	f := newIdpFake()
	if credential(f).Delete(ctx) != "" || len(f.calls) != 0 {
		t.Fatal(f.calls)
	}
}

func TestAnIdpThatRefusesToCommissionStopsThePublish(t *testing.T) {
	f := newIdpFake()
	f.commission = Response{403, "a commissioned client may not commission another"}
	_, err := credential(f).Bearer(ctx)
	if err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "prod-qits-bootstrap") {
		t.Fatal(err)
	}
}

func TestAnIdpThatWillNotTakeItBackIsSaidRatherThanThrown(t *testing.T) {
	f := newIdpFake()
	c := credential(f)
	c.Bearer(ctx)
	f.decommission = Response{0, "connection refused"}
	if got := c.Delete(ctx); !strings.Contains(got, "did not take") || !strings.Contains(got, "no answer") {
		t.Fatal(got)
	}
}

// --- EdgeAddressesTest ---------------------------------------------------------------------------

const releaseAlias = "http://prod-qits-release:8080/release"

func everyLabelPublic() *EdgeAddresses {
	return NewEdgeAddresses(func() (string, bool) { return "qits-dev.eu", true }, func(string) bool { return true })
}

// platformLike is the running program's latch: TODO(qits-4295) use model's PublicLabel once
// internal/model is ported; today every latched label is private, which this predicate says.
func platformLike() *EdgeAddresses {
	return NewEdgeAddresses(func() (string, bool) { return "qits-dev.eu", true }, func(string) bool { return false })
}

func TestBeforeTheEdgeIsReadyEveryServiceIsDialledAtItsAlias(t *testing.T) {
	a := everyLabelPublic()
	if a.EdgeReady() || a.Base("release", releaseAlias) != releaseAlias || a.ThroughEdge("release") {
		t.Fatal("moved early")
	}
}

func TestOnceTheEdgeIsReadyAProvedServiceIsDialledAtItsPublicNameWithTheSamePath(t *testing.T) {
	a := everyLabelPublic()
	a.Ready([]string{"release", "projects", "idp", "registry"})
	for in, want := range map[[2]string]string{
		{"release", releaseAlias}:                                 "https://release.qits.qits-dev.eu/release",
		{"projects", "http://prod-qits-projects:8080"}:            "https://projects.qits.qits-dev.eu",
		{"idp", "http://prod-qits-idp-goservice:8080/idp"}:        "https://idp.qits.qits-dev.eu/idp",
		{"registry", "http://prod-qits-artifacts:8080/artifacts"}: "https://registry.qits.qits-dev.eu/artifacts",
	} {
		if got := a.Base(in[0], in[1]); got != want {
			t.Errorf("%v: %s", in, got)
		}
	}
}

func TestAServiceTheEdgeDidNotProveStaysOnItsAliasAfterTheLatch(t *testing.T) {
	a := everyLabelPublic()
	a.Ready([]string{"release"})
	if !a.EdgeReady() || a.Base("deployments", "http://prod-qits-deployments:8080/deployments") != "http://prod-qits-deployments:8080/deployments" {
		t.Fatal("moved")
	}
}

// A private application stays on its alias for the whole run, proved or not (qits-2811).
func TestAPrivateApplicationStaysOnItsAliasAfterTheLatch(t *testing.T) {
	p := platformLike()
	p.Ready([]string{"release", "projects", "idp", "registry", "system"})
	if !p.EdgeReady() || p.Base("release", releaseAlias) != releaseAlias ||
		p.Base("registry", "http://prod-qits-artifacts:8080/artifacts") != "http://prod-qits-artifacts:8080/artifacts" ||
		p.ThroughEdge("registry") || !p.Proven("registry") || p.Proven("deployments") {
		t.Fatal("a private label moved")
	}
}

func TestTheLatchNeverGoesBackToTheAlias(t *testing.T) {
	a := everyLabelPublic()
	a.Ready([]string{"release", "projects"})
	a.Ready([]string{"idp"})
	a.Ready(nil)
	if a.Base("release", releaseAlias) != "https://release.qits.qits-dev.eu/release" ||
		!strings.HasPrefix(a.Base("projects", "http://prod-qits-projects:8080"), "https://projects.") || !a.ThroughEdge("idp") {
		t.Fatal("went back")
	}
}

func TestARouteBuiltBeforeTheLatchFollowsItOnTheNextCall(t *testing.T) {
	a := everyLabelPublic()
	route := a.Route("release", releaseAlias)
	if route() != releaseAlias {
		t.Fatal(route())
	}
	a.Ready([]string{"release"})
	if route() != "https://release.qits.qits-dev.eu/release" {
		t.Fatal(route())
	}
}

func TestWithoutADomainTheLatchIsRefusedNamingTheSetting(t *testing.T) {
	none := NewEdgeAddresses(func() (string, bool) { return "", false }, func(string) bool { return true })
	if none.Base("release", releaseAlias) != releaseAlias {
		t.Fatal("base")
	}
	if err := none.Ready([]string{"release"}); err == nil || !strings.Contains(err.Error(), "QITS_DOMAIN") || none.EdgeReady() {
		t.Fatal(err)
	}
	blank := NewEdgeAddresses(func() (string, bool) { return "  ", true }, func(string) bool { return true })
	if err := blank.Ready([]string{"release"}); err == nil || err.Error() != MissingDomain() {
		t.Fatal(err)
	}
}

func TestThePathOfAnAliasIsCarriedOverWithoutATrailingSlash(t *testing.T) {
	for in, want := range map[string]string{"http://a:8080": "", "http://a:8080/": "", "http://a:8080/ci/": "/ci", "http://a:8080/deployments": "/deployments"} {
		if got := edgePath(in); got != want {
			t.Errorf("%s: %q", in, got)
		}
	}
	if EdgeHost("registry", "qits-dev.eu") != "registry.qits.qits-dev.eu" {
		t.Fatal("host")
	}
}

func TestARoutedClientDialsThePublicNameAfterTheLatch(t *testing.T) {
	a := everyLabelPublic()
	h := answering(200, "")
	alias := "http://prod-qits-projects-goservice:8080"
	p := NewProjectsAPI(h, a.Route("projects", alias), FixedCredential("t"))
	p.Health(ctx)
	a.Ready([]string{"projects"})
	p.Health(ctx)
	if !reflect.DeepEqual(h.urls(), []string{alias + "/projects/q/health/ready", "https://projects.qits.qits-dev.eu/projects/q/health/ready"}) {
		t.Fatal(h.urls())
	}
	for _, c := range h.calls {
		if !reflect.DeepEqual(c.headers, map[string]string{"Authorization": "Bearer t"}) {
			t.Fatal(c.headers)
		}
	}
}

// --- PlatformTrustTest ---------------------------------------------------------------------------

// The run trusts the platform CA once it is told it, and only then (qits-3273). A server holding a
// certificate signed by a throwaway CA is refused by the system's roots, accepted after AddTrust,
// and still refused under a name the certificate does not carry.
func TestACertificateFromThePlatformCaIsTrustedOnlyAfterTheAnchorIsAdded(t *testing.T) {
	defer ResetTrust()
	caPEM, leaf := issue(t)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{leaf}}
	srv.StartTLS()
	defer srv.Close()
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	byName := "https://localhost:" + itoa(port) + "/"
	h := NewHTTPTimeout(5 * time.Second)

	if Anchors() != "" || h.Get(ctx, byName, nil).Reached() {
		t.Fatal("trusted before the anchor")
	}
	if err := AddTrust(caPEM); err != nil {
		t.Fatal(err)
	}
	if n, _ := ParseCount(caPEM); Anchors() != caPEM || n != 1 {
		t.Fatal("anchors")
	}
	if r := h.Get(ctx, byName, nil); r.Status != 204 {
		t.Fatal(r)
	}
	// The host name is still checked: the certificate names localhost alone.
	if h.Get(ctx, "https://127.0.0.1:"+itoa(port)+"/", nil).Reached() {
		t.Fatal("the name was not checked")
	}
}

func TestABundleWithNoCertificateIsRefusedAndBlankChangesNothing(t *testing.T) {
	defer ResetTrust()
	if AddTrust("") != nil || Anchors() != "" {
		t.Fatal("blank")
	}
	if AddTrust("no certificate here") == nil || Anchors() != "" {
		t.Fatal("refused")
	}
}

// issue is a CA and a localhost certificate it signs; it returns the CA's PEM.
func issue(t *testing.T) (string, tls.Certificate) {
	t.Helper()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "qits test platform CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(48 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "localhost"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(48 * time.Hour),
		DNSNames: []string{"localhost"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		KeyUsage: x509.KeyUsageDigitalSignature}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})),
		tls.Certificate{Certificate: [][]byte{leafDER}, PrivateKey: leafKey}
}

// --- ServiceClientsApiTest -----------------------------------------------------------------------

func serviceClients(h Requester) *ServiceClientsAPI {
	return NewServiceClientsAPI(h, issuer, "prod-qits-bootstrap", "boot")
}

// 409 is a step, not a stop.
func TestAConflictIsSaidAsOneRatherThanAsAFailure(t *testing.T) {
	r := serviceClients(answering(409, `{"error":"conflict"}`)).Create(ctx, "prod-qits-projects")
	if r.OK || !r.Conflict || r.Secret != "" || r.Detail == "" {
		t.Fatal(r)
	}
}

func TestACreateReadsTheSecretOutOfTheAnswerAndPutsItNowhereElse(t *testing.T) {
	h := answering(201, `{"clientId":"prod-qits-projects","secret":"issued-by-the-idp"}`)
	r := serviceClients(h).Create(ctx, "prod-qits-projects")
	// THE ONE FIELD ANYTHING PRINTS, and the reason Describe is not used on a success.
	if !r.OK || r.Conflict || r.Secret != "issued-by-the-idp" || strings.Contains(r.Detail, "issued-by-the-idp") {
		t.Fatal(r)
	}
	if !reflect.DeepEqual(h.urls(), []string{issuer + "/api/service-clients"}) {
		t.Fatal(h.urls())
	}
}

func TestARotateAsksTheClientsOwnSecretRouteAndReadsTheSameField(t *testing.T) {
	h := answering(200, `{"clientId":"prod-qits-ci","secret":"rotated"}`)
	if r := serviceClients(h).Rotate(ctx, "prod-qits-ci"); r.Secret != "rotated" {
		t.Fatal(r)
	}
	if !reflect.DeepEqual(h.urls(), []string{issuer + "/api/service-clients/prod-qits-ci/secret"}) {
		t.Fatal(h.urls())
	}
}

func TestAnythingElseIsAPlainFailureWithTheIdpsOwnWords(t *testing.T) {
	r := serviceClients(answering(401, "unauthorized")).Create(ctx, "prod-qits-ci")
	if r.OK || r.Conflict || !strings.Contains(r.Detail, "401") || !strings.Contains(r.Detail, "unauthorized") {
		t.Fatal(r)
	}
}

func TestACallThatNeverLandedIsAnAnswerRatherThanAnError(t *testing.T) {
	r := serviceClients(answering(0, "connection refused")).Create(ctx, "prod-qits-ci")
	if r.OK || r.Conflict || !strings.Contains(r.Detail, "no answer") {
		t.Fatal(r)
	}
}

func TestAnAnswerWithNoSecretIsNotASuccess(t *testing.T) {
	if serviceClients(answering(201, `{"clientId":"x"}`)).Create(ctx, "prod-qits-ci").OK {
		t.Fatal("ok")
	}
}

func TestAnIDTheIdpWouldRefuseNeverReachesTheWire(t *testing.T) {
	h := answering(201, `{"secret":"s"}`)
	for _, hostile := range []string{"PROD-QITS-CI", "1-qits-ci", "prod_qits_ci", "prod qits ci", ""} {
		if serviceClients(h).Create(ctx, hostile).OK || serviceClients(h).Rotate(ctx, hostile).OK {
			t.Fatal(hostile)
		}
	}
	if len(h.calls) != 0 {
		t.Fatal(h.calls)
	}
}

func TestThePairIsPresentedAsBasic(t *testing.T) {
	h := answering(201, `{"secret":"s"}`)
	serviceClients(h).Create(ctx, "prod-qits-ci")
	if h.calls[0].headers["Authorization"] != "Basic cHJvZC1xaXRzLWJvb3RzdHJhcDpib290" {
		t.Fatal(h.calls[0].headers)
	}
}

func TestTheSourceIsReadAndA404IsSimplyEmpty(t *testing.T) {
	if serviceClients(answering(200, `{"source":"database"}`)).Source(ctx, "prod-qits-ci") != "database" {
		t.Fatal("source")
	}
	if serviceClients(answering(404, "{}")).Source(ctx, "prod-qits-ci") != "" {
		t.Fatal("404")
	}
}

// THE IDP SAYS A SECRET IS WRONG ONE WAY: 401 with invalid_client. Everything else — no answer, a
// 5xx, a 429, another 401 — says nothing about the secret, and must never read as a refusal that
// a caller rotates on (qits-5131).
func TestOnlyInvalidClientIsARefusalAndOnlyATokenIsAnIssue(t *testing.T) {
	cases := []struct {
		name            string
		answer          Response
		issued, refused bool
	}{
		{"a token", Response{Status: 200, Body: `{"access_token":"t"}`}, true, false},
		{"a 200 without one", Response{Status: 200, Body: `{"access_token":"  "}`}, false, false},
		{"invalid_client", Response{Status: 401, Body: `{"error":"invalid_client","error_description":"x"}`}, false, true},
		{"another 401", Response{Status: 401, Body: `{"error":"unauthorized"}`}, false, false},
		{"a bare 401", Response{Status: 401}, false, false},
		{"invalid_client but not a 401", Response{Status: 400, Body: `{"error":"invalid_client"}`}, false, false},
		{"a 503", Response{Status: 503, Body: "starting"}, false, false},
		{"a 429", Response{Status: 429}, false, false},
		{"no answer", Response{Body: "connection reset"}, false, false},
	}
	for _, c := range cases {
		if got := TokenIssued(c.answer); got != c.issued {
			t.Errorf("%s: issued %v", c.name, got)
		}
		if got := ClientRefused(c.answer); got != c.refused {
			t.Errorf("%s: refused %v", c.name, got)
		}
	}
}
