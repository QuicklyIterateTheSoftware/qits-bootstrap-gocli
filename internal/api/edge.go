package api

import (
	"errors"
	"net/url"
	"strings"
	"sync"
)

// EdgeAddresses is WHERE THIS RUN DIALS A PLATFORM SERVICE, and it changes once per run.
//
// This run dials a platform service at its own alias (<env>-qits-<app>:8080) — on qits-net, or on
// qits-private for a private application. A PUBLIC application may move onto its public name
// https://<label>.qits.<domain> once the edge serves it, and this type is where that is decided.
// Early in a bootstrap there is no edge to go through yet: the seed edge starts with a placeholder
// certificate and the deployed one comes last of the seed deploys. From the moment names-ready has
// proved the edge serves a public application's name, every call to that service goes to the name
// instead, with the bootstrap's own bearer, and stays there for the rest of the run: the switch is
// a LATCH. Nothing here can flip a service back, because nothing here is allowed to. A private
// application never moves — see the last paragraph.
//
// THE SIGNAL IS THE names-ready PHASE PASSING, and only for the names it proved. That phase asks
// the edge over HTTPS with this run's own trust, at each public name, for a path the service
// answers — a private one from a helper resolving through the resolver edge, as the runner does;
// a pass is a certificate this program trusts and a route the edge serves. Anything weaker (the
// edge's own health on its alias) would prove the process is up, not that its certificate is real
// or that it routes a given name — and a name the edge does not route yet would turn every call
// into a 404 or 503 from then on. So a service whose name the phase did not prove stays on its
// alias even after the latch: today that is qits-deployments, which is not seed-deployed and so
// has no public route until its own self-update at the end of the train.
//
// THE DOMAIN IS THE ONE THE RUN ALREADY HAS, QITS_DOMAIN. Without it there is no public name to
// build, so the latch refuses, naming the setting.
//
// PROVEN IS NOT ROUTED: ONLY A PUBLIC APPLICATION MOVES (qits-2811). A private application's
// public name resolves to the private edge, at an address that exists only inside the WireGuard
// tunnel and behind the resolver edge's VIP — neither of which this run's container resolves
// through (names-ready proves it from a helper that does) — while its wire alias keeps answering
// on qits-private, which the network phase joins. So the latch records every name names-ready
// proved (Proven, which is what gates the host daemon's registry pushes), but Base moves a label
// onto its public name only when the predicate it was built with says its application is public
// (PlatformModel.publicLabel). Every latched label — ci, projects, the idp, the registry — is
// private today, so the latch moves nothing until something public needs it; the mechanism is
// kept for that day.
type EdgeAddresses struct {
	domain      func() (string, bool)
	publicLabel func(string) bool

	mu sync.Mutex
	// served is nil until the edge is ready; then the names it proved, and only ever more of them.
	served       map[string]bool
	servedDomain string
}

// EdgeProject is the platform project's label: its applications are <label>.qits.<domain>.
const EdgeProject = "qits"

// NewEdgeAddresses is the latch, unset.
//
// domain is the platform's domain, read when the latch is set and not before. publicLabel says
// whether a label's application is public: only those are ever routed through the edge, a private
// one stays on its alias for the whole run.
func NewEdgeAddresses(domain func() (string, bool), publicLabel func(string) bool) *EdgeAddresses {
	return &EdgeAddresses{domain: domain, publicLabel: publicLabel}
}

// MissingDomain is the message the latch refuses with when there is no domain to build a public
// name from.
func MissingDomain() string {
	return "QITS_DOMAIN (--domain) is not set: once the edge is ready this run dials every " +
		"platform service at https://<label>." + EdgeProject + ".<domain>, and without a " +
		"domain there is no such name. Set QITS_DOMAIN to the domain the edge serves"
}

// Ready says THE EDGE IS READY FOR THESE LABELS. Called by names-ready once it has proved each
// name. Idempotent and only ever widening: a label already served stays served. An error when no
// domain is configured.
func (e *EdgeAddresses) Ready(labels []string) error {
	value, ok := e.domain()
	value = strings.TrimSpace(value)
	if !ok || value == "" {
		return errors.New(MissingDomain())
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.served == nil {
		e.served = map[string]bool{}
		e.servedDomain = value
	}
	for _, l := range labels {
		e.served[l] = true
	}
	return nil
}

// EdgeReady tells whether the latch is set — for any label at all.
func (e *EdgeAddresses) EdgeReady() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.served != nil
}

// Proven tells whether names-ready (or registry-ready) proved the edge serves this label over a
// trusted certificate — whatever the application's exposure, so the answer to "may the host daemon
// push to registry.qits.<domain>" rather than "where does this run dial it".
func (e *EdgeAddresses) Proven(label string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.served != nil && e.served[label]
}

// ThroughEdge tells whether calls to label go through the edge now: it is Proven and its
// application is public.
func (e *EdgeAddresses) ThroughEdge(label string) bool {
	return e.Proven(label) && e.publicLabel(label)
}

// Base is the base to dial a service at: internal before the edge is ready for its label, and the
// same path on https://<label>.qits.<domain> after — for a public application only; a private one
// is internal for the whole run.
//
// label is the name the service publishes itself at (ci, registry, …); internal its wire alias,
// path included (http://dev-qits-ci:8080/ci).
func (e *EdgeAddresses) Base(label, internal string) string {
	if !e.ThroughEdge(label) {
		return internal
	}
	e.mu.Lock()
	domain := e.servedDomain
	e.mu.Unlock()
	return "https://" + EdgeHost(label, domain) + edgePath(internal)
}

// Route is the same, asked per call: what an API client is built with.
func (e *EdgeAddresses) Route(label, internal string) func() string {
	return func() string { return e.Base(label, internal) }
}

// EdgeHost is <label>.qits.<domain>: one application of the platform project, at the edge.
func EdgeHost(label, domain string) string {
	return label + "." + EdgeProject + "." + domain
}

// edgePath is the path of an internal address, which the edge serves unchanged under the public
// name.
func edgePath(internal string) string {
	u, err := url.Parse(internal)
	if err != nil {
		return ""
	}
	p := u.EscapedPath()
	if p == "" || p == "/" {
		return ""
	}
	return strings.TrimSuffix(p, "/")
}
