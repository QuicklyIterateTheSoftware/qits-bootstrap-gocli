package api

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// Shared by the clients below.

// Supplier is a value asked per call: a base the edge latch may move, a bearer that is refreshed.
type Supplier func() string

// Fixed is a Supplier of one value.
func Fixed(value string) Supplier { return func() string { return value } }

// bearerHeaders is what every call of a bearer-only client presents: the bootstrap's own bearer.
// Owner ruling 2026-10-18 (and epic qits-543): no forwarded X-Qits-User/X-Qits-Roles pair beside
// it, and no pair as a fallback when there is no bearer to present — the call fails closed.
func bearerHeaders(service string, bearer Supplier) (map[string]string, error) {
	token := ""
	if bearer != nil {
		token = bearer()
	}
	if strings.TrimSpace(token) == "" {
		return nil, fmt.Errorf("no bearer to present to %s — every call here needs the bootstrap's own machine token, and none was minted", service)
	}
	return map[string]string{"Authorization": "Bearer " + token}, nil
}

// optionalAuthorization is a header value presented where there is one, and nothing where not.
func optionalAuthorization(authorization Supplier) map[string]string {
	if authorization == nil {
		return map[string]string{}
	}
	a := authorization()
	if strings.TrimSpace(a) == "" {
		return map[string]string{}
	}
	return map[string]string{"Authorization": a}
}

func trimSlash(url string) string { return strings.TrimSuffix(url, "/") }

func itoa(i int) string { return strconv.Itoa(i) }

// --- qits-certificates ---------------------------------------------------------------------------

// CertificatesAPI is qits-certificates: the service that orders the platform's public certificate.
// The bootstrap asks it one question, what it holds, before the first seed deploy (qits-4836).
type CertificatesAPI struct {
	http   Requester
	base   string
	bearer Supplier
}

// NewCertificatesAPI: certificatesURL with the /certificates prefix, on the internal address.
func NewCertificatesAPI(http Requester, certificatesURL string, bearer Supplier) *CertificatesAPI {
	return &CertificatesAPI{http: http, base: certificatesURL, bearer: bearer}
}

// PublicCertificateStatus is the certificate served: its names, its end, and whether it is the
// temporary one or staging's. It names no key, so unlike the certificate itself it is answered
// without TLS.
func (c *CertificatesAPI) PublicCertificateStatus(ctx context.Context) Response {
	return c.http.Get(ctx, c.base+"/api/public-certificate/status",
		map[string]string{"Authorization": "Bearer " + c.bearer()})
}

// --- qits-events ---------------------------------------------------------------------------------

// EventsAPI is qits-events: the platform's own account of what it is doing, read one page at a
// time.
//
// POLLING, BECAUSE THE BUS'S PUSH DOOR IS NOT THIS PROGRAM'S TO TAKE. The service does serve a
// websocket, and a subscriber on it would be a durable consumer with a name and a subscription — a
// peer of the platform's services. This run is a spectator that comes and goes, and the query API
// answers every read a spectator has with no state on the far side at all.
//
// THE CURSOR IS COMPOSITE AND THE ASCENDING ORDER IS WHAT MAKES IT A FEED. ?cursor=<occurredAt>,<id>
// resumes after one exact row — occurredAt ties by construction, so a scalar cursor would drop or
// repeat a release fork's siblings — and ?order=asc reads forward from it, which is the one
// direction a catch-up consumer can express.
//
// Failures are answers here as everywhere in HTTP: for most of a bootstrap neither the edge nor
// this service exists, and an empty answer is the ordinary state of the first half hour.
type EventsAPI struct {
	http Requester
	base string
	// authorization is what a read presents, asked per call; "" presents nothing. qits-events
	// checks credentials itself once it is deployed with tls: wildcard (qits-3260), so a bare read
	// of the log is a 401 from then on.
	authorization Supplier
}

// NewEventsAPI: authorization may be nil, for a read that presents nothing.
func NewEventsAPI(http Requester, eventsURL string, authorization Supplier) *EventsAPI {
	return &EventsAPI{http: http, base: eventsURL, authorization: authorization}
}

// Health is the readiness probe, asked bare.
func (e *EventsAPI) Health(ctx context.Context) Response {
	return e.http.Get(ctx, e.base+"/q/health/ready", map[string]string{})
}

// Page is one page of the log: {"events":[…],"nextCursor":…}, and false when the read did not
// answer. cursor "" is "from the end this order starts at" — the head of the log when descending,
// the very beginning when ascending.
func (e *EventsAPI) Page(ctx context.Context, cursor string, ascending bool, limit int) (Node, bool) {
	order := "desc"
	if ascending {
		order = "asc"
	}
	url := e.base + "/api/events?order=" + order + "&limit=" + itoa(limit)
	if strings.TrimSpace(cursor) != "" {
		// The cursor holds an ISO instant's colons and the comma that splits the pair. Both are
		// legal in a query string and both are encoded anyway, because the far side reads the
		// parameter after decoding and a proxy in between may not agree about what is legal.
		url += "&cursor=" + FormEncode(cursor)
	}
	response := e.http.Get(ctx, url, optionalAuthorization(e.authorization))
	if !response.OK() {
		return Missing, false
	}
	return Parse(response.Body), true
}

// --- qits-maintenance ----------------------------------------------------------------------------

// MaintenanceAPI is qits-maintenance: the service that tracks every repository's pins and the
// newest version of what each pin names. The bootstrap reads one repository's pins from it, to
// wait until it has taken in what the train released (qits-4061).
type MaintenanceAPI struct {
	http   Requester
	base   Supplier
	bearer Supplier
}

// NewMaintenanceAPI: maintenanceURL is scheme, host and port with no path, asked per call — see
// EdgeAddresses.Route.
func NewMaintenanceAPI(http Requester, maintenanceURL, bearer Supplier) *MaintenanceAPI {
	return &MaintenanceAPI{http: http, base: maintenanceURL, bearer: bearer}
}

// Base is where the next call goes.
func (m *MaintenanceAPI) Base() string { return trimSlash(m.base()) }

// Repository is one repository's pins, each with the newest version maintenance knows (latest). A
// 404 means maintenance has not scanned the repository yet.
func (m *MaintenanceAPI) Repository(ctx context.Context, name string) (Response, error) {
	headers, err := bearerHeaders("qits-maintenance", m.bearer)
	if err != nil {
		return Response{}, err
	}
	return m.http.Get(ctx, m.Base()+"/maintenance/api/repositories/"+PathEncode(name), headers), nil
}

// --- qits-projects -------------------------------------------------------------------------------

// ProjectsAPI is qits-projects: the service that holds the platform's projects.
//
// THIS RUN ASKS IT THREE THINGS: whether it is ready, which projects it holds (Projects) — the qits
// project's id and slug, which every platform repository is registered under — and, on a fresh
// platform, to create that project (CreateProject). The repositories themselves are no longer this
// service's: the registry that makes /git/<projectId>/<repoName> resolve is the git host's (epic
// qits-3368), and the adopt and by-name calls go there (GitHostAPI).
//
// THE IDENTITY IS THE BOOTSTRAP'S OWN BEARER and nothing else — the way this program talks to the
// deployer's and ci's own authorized APIs. Owner ruling 2026-10-18: no forwarded
// X-Qits-User/X-Qits-Roles pair beside it, and no pair as a fallback when there is no bearer to
// present — the call fails closed instead. Because it carries nothing the edge strips, it goes
// where every other bearer call goes: the service's alias during a bootstrap, and
// https://projects.qits.<domain> once the edge is ready (EdgeAddresses).
type ProjectsAPI struct {
	http   Requester
	base   Supplier
	bearer Supplier
}

// NewProjectsAPI: projectsURL is scheme, host and port with no path, asked per call; bearer is the
// bootstrap's own machine token, minted against the platform-wide audience.
func NewProjectsAPI(http Requester, projectsURL, bearer Supplier) *ProjectsAPI {
	return &ProjectsAPI{http: http, base: projectsURL, bearer: bearer}
}

// Base is where the next call goes: asked fresh, so the edge latch takes effect on it.
func (p *ProjectsAPI) Base() string { return trimSlash(p.base()) }

// Health is readiness at this service's own non-application root path — /projects/q, not the bare
// /q a prefix-routing edge could never reach.
func (p *ProjectsAPI) Health(ctx context.Context) (Response, error) {
	headers, err := bearerHeaders("qits-projects", p.bearer)
	if err != nil {
		return Response{}, err
	}
	return p.http.Get(ctx, p.Base()+"/projects/q/health/ready", headers), nil
}

// Projects is every project this service holds. The bootstrap wants exactly one of them, by name.
func (p *ProjectsAPI) Projects(ctx context.Context) (Response, error) {
	headers, err := bearerHeaders("qits-projects", p.bearer)
	if err != nil {
		return Response{}, err
	}
	return p.http.Get(ctx, p.Base()+"/projects/api/projects", headers), nil
}

// CreateProject creates a project, POST /projects/api/projects. The service creates the project's
// wrapper repository (<slug>-<slug>) at the git host in the same call and announces
// ProjectCreated. It answers {"project": {…}, "wrapper": {…}}.
//
// The service requires a dns record for every new project: the domain the project resolves
// through, its type (A, AAAA or CNAME) and its value.
func (p *ProjectsAPI) CreateProject(ctx context.Context, name, slug, description, dnsDomain, dnsType, dnsValue string) (Response, error) {
	headers, err := bearerHeaders("qits-projects", p.bearer)
	if err != nil {
		return Response{}, err
	}
	dns := Object("domain", dnsDomain, "type", dnsType, "value", dnsValue)
	return p.http.PostJSON(ctx, p.Base()+"/projects/api/projects",
		Object("name", name, "slug", slug, "description", description, "dns", Verbatim(dns)), headers), nil
}

// --- qits-release --------------------------------------------------------------------------------

// ReleaseAPI is qits-release: the service that turns a branch into a release request, builds it,
// tags it, deploys it and merges it to main (qits-4061).
//
// The bootstrap asks it to open a request for one branch, to show one request, to rerun a failed
// phase of one, and to list a repository's requests; and it settles the platform's Android signing
// key through the four signing-key doors (qits-2397). It presents its own bearer, which holds
// qits:system.
type ReleaseAPI struct {
	http   Requester
	base   Supplier
	bearer Supplier
}

// NewReleaseAPI: releaseURL is scheme, host and port with no path, asked per call.
func NewReleaseAPI(http Requester, releaseURL, bearer Supplier) *ReleaseAPI {
	return &ReleaseAPI{http: http, base: releaseURL, bearer: bearer}
}

// Base is where the next call goes.
func (r *ReleaseAPI) Base() string { return trimSlash(r.base()) }

func (r *ReleaseAPI) headers() (map[string]string, error) {
	return bearerHeaders("qits-release", r.bearer)
}

func (r *ReleaseAPI) repository(repoID string) string {
	return r.Base() + "/release/api/repositories/" + PathEncode(repoID) + "/release-requests"
}

// Open opens a request for branch: POST …/release-requests. The answer is {"request": {…},
// "placement": {"outcome": …}}. A branch already in an open request answers that request with the
// outcome PRESENT. A 409 with the code NO_SHORT_SLUG means the git host has not given the
// repository a short slug yet.
func (r *ReleaseAPI) Open(ctx context.Context, repoID, branch string) (Response, error) {
	h, err := r.headers()
	if err != nil {
		return Response{}, err
	}
	return r.http.PostJSON(ctx, r.repository(repoID), Object("branch", branch), h), nil
}

// Request is one request, by its id or its qualified id.
func (r *ReleaseAPI) Request(ctx context.Context, repoID, requestID string) (Response, error) {
	h, err := r.headers()
	if err != nil {
		return Response{}, err
	}
	return r.http.Get(ctx, r.repository(repoID)+"/"+PathEncode(requestID), h), nil
}

// Rerun is a phase of a request that can run again, as qits-release names it.
type Rerun string

const (
	// RerunQA is the build and the tests of its fold.
	RerunQA Rerun = "QA"
	// RerunPublish is the release: the version, the tag and what it publishes.
	RerunPublish Rerun = "PUBLISH"
	// RerunDeploy is the wait for its deployment.
	RerunDeploy Rerun = "DEPLOY"
)

// Rerun is rerunReleasePipelinePhase: one phase of a request again. 200 with the request, which
// may still show its old state; a 409 is a phase that cannot run again right now, with the reason.
func (r *ReleaseAPI) Rerun(ctx context.Context, repoID, requestID string, phase Rerun) (Response, error) {
	h, err := r.headers()
	if err != nil {
		return Response{}, err
	}
	return Post(ctx, r.http, r.repository(repoID)+"/"+PathEncode(requestID)+"/pipeline/"+string(phase)+"/rerun", h), nil
}

// Requests is every request of one repository, open and closed: {"requests": [...]}.
func (r *ReleaseAPI) Requests(ctx context.Context, repoID string) (Response, error) {
	h, err := r.headers()
	if err != nil {
		return Response{}, err
	}
	return r.http.Get(ctx, r.repository(repoID)+"?state=all", h), nil
}

func (r *ReleaseAPI) androidKey() string { return r.Base() + "/release/api/signing-keys/android" }

// SigningKey is getSigningKey: the stored key's fingerprint and source; 404 when none is stored.
func (r *ReleaseAPI) SigningKey(ctx context.Context) (Response, error) {
	h, err := r.headers()
	if err != nil {
		return Response{}, err
	}
	return r.http.Get(ctx, r.androidKey(), h), nil
}

// CreateSigningKey is createSigningKey: make the key; 201, or 409 signing-key-exists.
func (r *ReleaseAPI) CreateSigningKey(ctx context.Context) (Response, error) {
	h, err := r.headers()
	if err != nil {
		return Response{}, err
	}
	return Post(ctx, r.http, r.androidKey(), h), nil
}

// ImportSigningKey is importSigningKey: store this PKCS#12 keystore, given in base64. 201 when
// none was stored, 200 when the same key is, 409 signing-key-differs naming both fingerprints
// otherwise.
func (r *ReleaseAPI) ImportSigningKey(ctx context.Context, keystoreBase64, password string) (Response, error) {
	h, err := r.headers()
	if err != nil {
		return Response{}, err
	}
	return r.http.PutJSON(ctx, r.androidKey()+"/keystore", Object("keystore", keystoreBase64, "password", password), h), nil
}

// ExportSigningKey is exportSigningKey: the keystore (base64), its password, alias and
// fingerprint. confirm is the stored fingerprint; that is the confirmation.
func (r *ReleaseAPI) ExportSigningKey(ctx context.Context, confirm string) (Response, error) {
	h, err := r.headers()
	if err != nil {
		return Response{}, err
	}
	return r.http.PostJSON(ctx, r.androidKey()+"/export", Object("confirm", confirm), h), nil
}
