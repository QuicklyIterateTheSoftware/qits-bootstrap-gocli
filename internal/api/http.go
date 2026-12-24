// Package api is the bootstrap's REST clients: one type per qits service it calls, the HTTP they
// all speak (HTTP, Requester), the JSON they read and write, where a call is dialled
// (EdgeAddresses), what it trusts over TLS (platform trust), the private-host probe (HTTPProbe),
// the Hetzner zone and the bootstrap's own publishing credential.
//
// Java: eu.wohlben.qits.cli.bootstrap.api, plus workstation.TokenClient (the login's and the git
// credential helper's OAuth form client), which is an HTTP client like the others.
package api

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Response is one answer. A Status of 0 means the call never got an answer; Body is then its
// reason.
type Response struct {
	Status int
	Body   string
}

// OK is a 2xx.
func (r Response) OK() bool { return r.Status >= 200 && r.Status < 300 }

// Reached is any answer at all.
func (r Response) Reached() bool { return r.Status > 0 }

// Describe is the answer as a phase logs it: "no answer (<reason>)", or the status and the first
// 300 characters of the body.
func (r Response) Describe() string {
	if !r.Reached() {
		return "no answer (" + r.Body + ")"
	}
	if strings.TrimSpace(r.Body) == "" {
		return fmt.Sprint(r.Status)
	}
	return fmt.Sprintf("%d: %s", r.Status, cut(r.Body, 300))
}

// cut is the first n characters of s, never splitting one.
func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

// NoBody is the JSON body of a POST that sends none: no body and no Content-Type (see Post).
const NoBody = ""

// Requester is the platform's HTTP as the clients use it: the seam a test answers instead of the
// network (Java: the Http class, which the tests subclassed). Every method answers; none fails —
// see HTTP.
//
// There is no Post here: a body-less POST is PostJSON with NoBody, so a fake that answers PostJSON
// sees both, as the Java test doubles that answered postJson did.
type Requester interface {
	Get(ctx context.Context, url string, headers map[string]string) Response
	Head(ctx context.Context, url string, headers map[string]string) Response
	// Delete is a body-less DELETE, which is the shape of the idp's decommission route: the id is
	// the whole of what it takes, and a 204 says the row is gone.
	Delete(ctx context.Context, url string, headers map[string]string) Response
	// PostForm is a form POST with basic auth — the shape of an OAuth2 client-credentials token
	// request, and the one call that carries a secret.
	PostForm(ctx context.Context, url, user, password string, form map[string]string) Response
	// PostJSON is a JSON POST; NoBody is a POST with NO body and no Content-Type, which is Post.
	PostJSON(ctx context.Context, url, json string, headers map[string]string) Response
	PatchJSON(ctx context.Context, url, json string, headers map[string]string) Response
	PutJSON(ctx context.Context, url, json string, headers map[string]string) Response
	// PutFile uploads a file as application/octet-stream within uploadTimeout.
	PutFile(ctx context.Context, url, file string, uploadTimeout time.Duration, headers map[string]string) Response
}

// Post is a body-less POST, the shape of every door that takes its whole input from the path: a
// runner's token rotation and greenlight, a register-token mint, a secret rotation. Each used to
// be sent {}, which none of them declares — the providers record these calls without a body
// (qits-1149), and a pact sends exactly what was recorded.
func Post(ctx context.Context, h Requester, url string, headers map[string]string) Response {
	return h.PostJSON(ctx, url, NoBody, headers)
}

// HTTP is the platform's HTTP, spoken directly with net/http. EVERYTHING THE BOOTSTRAP CALLS IS A
// WIRE ALIAS — on qits-net, or on qits-private for every exposure: private application (qits-2811)
// — and the run joins both before it dials anything: qits-artifacts (the registry and the
// artifacts API), qits-githost, qits-ci, qits-deployments and the idp, which publishes no host port
// at all. The one public-name exception is a PUBLIC application the edge has proved
// (EdgeAddresses); a private host's public name is probed only from a helper that resolves through
// the resolver edge (HTTPProbe).
//
// That last one is why this type is now the only HTTP there is. The idp used to be reached by
// running a throwaway curl container on qits-net — a network position borrowed per call, because
// the CLI was on the host. The CLI holds that position itself now, so the borrowing is gone and
// with it InNetworkHttp.
//
// Failures are answers, not errors: a call made while the edge or the artifacts service is mid
// cutover is expected, and a poll that treats it as fatal would fail a boot that is working.
type HTTP struct {
	timeout time.Duration
}

// DefaultTimeout is a call's own budget when NewHTTP is given none.
const DefaultTimeout = 30 * time.Second

// connectTimeout bounds the dial of every call.
const connectTimeout = 10 * time.Second

// NewHTTP is an HTTP whose calls each have DefaultTimeout.
func NewHTTP() *HTTP { return &HTTP{timeout: DefaultTimeout} }

// NewHTTPTimeout is an HTTP whose calls each have timeout.
func NewHTTPTimeout(timeout time.Duration) *HTTP { return &HTTP{timeout: timeout} }

var _ Requester = (*HTTP)(nil)

func (h *HTTP) Get(ctx context.Context, url string, headers map[string]string) Response {
	return h.send(ctx, outgoing{method: http.MethodGet, url: url, headers: headers})
}

func (h *HTTP) Head(ctx context.Context, url string, headers map[string]string) Response {
	return h.send(ctx, outgoing{method: http.MethodHead, url: url, headers: headers})
}

func (h *HTTP) Delete(ctx context.Context, url string, headers map[string]string) Response {
	return h.send(ctx, outgoing{method: http.MethodDelete, url: url, headers: headers})
}

// PostForm is a form POST with basic auth.
//
// THE SECRET NEEDS NO Cmd.mask HERE, and that is the difference from the curl container this
// replaced. A shelled curl put the client secret on a command line that the run log and the
// screen both show, so it had to be masked out of them. This request is made in-process: neither
// the header nor the body is ever printed.
//
// The form is written in key order; a form's pairs have no order a provider may judge.
func (h *HTTP) PostForm(ctx context.Context, url, user, password string, form map[string]string) Response {
	return h.send(ctx, outgoing{method: http.MethodPost, url: url,
		headers:     map[string]string{"Authorization": Basic(user, password)},
		contentType: "application/x-www-form-urlencoded", body: EncodeForm(form), hasBody: true})
}

func (h *HTTP) PostJSON(ctx context.Context, url, json string, headers map[string]string) Response {
	if json == NoBody {
		return h.send(ctx, outgoing{method: http.MethodPost, url: url, headers: headers})
	}
	return h.send(ctx, outgoing{method: http.MethodPost, url: url, headers: headers,
		contentType: "application/json", body: json, hasBody: true})
}

// Post is the body-less POST (see the package function Post).
func (h *HTTP) Post(ctx context.Context, url string, headers map[string]string) Response {
	return h.PostJSON(ctx, url, NoBody, headers)
}

func (h *HTTP) PatchJSON(ctx context.Context, url, json string, headers map[string]string) Response {
	return h.send(ctx, outgoing{method: http.MethodPatch, url: url, headers: headers,
		contentType: "application/json", body: json, hasBody: true})
}

func (h *HTTP) PutJSON(ctx context.Context, url, json string, headers map[string]string) Response {
	return h.send(ctx, outgoing{method: http.MethodPut, url: url, headers: headers,
		contentType: "application/json", body: json, hasBody: true})
}

func (h *HTTP) PutFile(ctx context.Context, url, file string, uploadTimeout time.Duration, headers map[string]string) Response {
	f, err := os.Open(file)
	if err != nil {
		return Response{Status: 0, Body: err.Error()}
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Response{Status: 0, Body: err.Error()}
	}
	return h.send(ctx, outgoing{method: http.MethodPut, url: url, headers: headers,
		contentType: "application/octet-stream", reader: f, length: info.Size(), hasBody: true,
		timeout: uploadTimeout})
}

// Basic is the Authorization value for a Basic pair, for the calls that carry one as a header
// rather than as a form post's credentials — the idp's own APIs are guarded that way.
func Basic(user, password string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))
}

// EncodeForm is a form body, its pairs in key order, each part encoded as Java's URLEncoder does.
func EncodeForm(form map[string]string) string {
	keys := make([]string, 0, len(form))
	for k := range form {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		if b.Len() > 0 {
			b.WriteByte('&')
		}
		b.WriteString(FormEncode(k))
		b.WriteByte('=')
		b.WriteString(FormEncode(form[k]))
	}
	return b.String()
}

// FormEncode is java.net.URLEncoder.encode(value, UTF-8): letters, digits and ".-*_" as they are,
// a space as "+", every other byte of the UTF-8 as %XX.
func FormEncode(value string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			c == '.', c == '-', c == '*', c == '_':
			b.WriteByte(c)
		case c == ' ':
			b.WriteByte('+')
		default:
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&15])
		}
	}
	return b.String()
}

// PathEncode is a path segment as the Java clients encoded one: URLEncoder with "+" as "%20".
func PathEncode(segment string) string {
	return strings.ReplaceAll(FormEncode(segment), "+", "%20")
}

// outgoing is one request, before it is built.
type outgoing struct {
	method, url string
	headers     map[string]string
	contentType string
	body        string
	reader      io.Reader
	length      int64
	hasBody     bool
	// timeout replaces the HTTP's own, for an upload.
	timeout time.Duration
}

// send makes one call.
//
// A FRESH CLIENT — a fresh connection and a fresh name lookup — PER REQUEST, DELIBERATELY.
//
// A pooled connection is a cached answer to "who is this name", and on qits-net that answer
// changes mid-run: every peer this program dials is a container it restarts or replaces. The
// third proving run measured what the cache costs. qits-platform-idp crashed its first boot
// (fresh postgres still in initdb — the compose-resurrection design, restart-until-ready) and
// came back healthy at 16s; one poll connected during the restart's DNS flux, landed on a WRONG
// peer, and the shared client then reused that connection for every later poll — ninety seconds
// of steady 404 from a service that was up the whole time, and a failed boot. Polls are seconds
// apart; the pool saves nothing this program can feel and caches the one thing it must never
// cache.
func (h *HTTP) send(ctx context.Context, o outgoing) Response {
	timeout := h.timeout
	if o.timeout > 0 {
		timeout = o.timeout
	}
	// The transport's timeout is not a wall-clock bound on its own: in Java a connection that
	// disappeared while the synchronous send was settling could leave its future parked
	// indefinitely, and the bootstrap's one phase thread then froze forever although the polled CI
	// run and deployment both completed. So the call is bounded from outside as well, two seconds
	// past its own budget, and cancelled there.
	deadline := timeout + 2*time.Second
	bounded, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()

	var body io.Reader
	if o.reader != nil {
		body = o.reader
	} else if o.hasBody {
		body = strings.NewReader(o.body)
	}
	req, err := http.NewRequestWithContext(bounded, o.method, o.url, body)
	if err != nil {
		return Response{Status: 0, Body: err.Error()}
	}
	if o.reader != nil {
		req.ContentLength = o.length
	}
	for k, v := range o.headers {
		req.Header.Set(k, v)
	}
	if o.contentType != "" {
		req.Header.Set("Content-Type", o.contentType)
	}

	transport := &http.Transport{
		// The system's roots, and the platform CA once docker-anchor has read it (qits-3273).
		TLSClientConfig:       TLSConfig(),
		DialContext:           (&net.Dialer{Timeout: connectTimeout}).DialContext,
		TLSHandshakeTimeout:   connectTimeout,
		ResponseHeaderTimeout: timeout,
		DisableKeepAlives:     true,
		ForceAttemptHTTP2:     true,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: timeout, CheckRedirect: followNormal}

	resp, err := client.Do(req)
	if err != nil {
		return failure(ctx, bounded, deadline, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return failure(ctx, bounded, deadline, err)
	}
	return Response{Status: resp.StatusCode, Body: string(raw)}
}

// failure is a call that got no answer, and why.
func failure(parent, bounded context.Context, deadline time.Duration, err error) Response {
	switch {
	case parent.Err() != nil:
		return Response{Status: 0, Body: "interrupted"}
	case errors.Is(bounded.Err(), context.DeadlineExceeded):
		return Response{Status: 0, Body: "timed out after " + deadline.String()}
	}
	return Response{Status: 0, Body: err.Error()}
}

// followNormal is java.net.http's Redirect.NORMAL: follow, but never from https to http.
func followNormal(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if len(via) > 0 && via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme != "https" {
		return http.ErrUseLastResponse
	}
	return nil
}
