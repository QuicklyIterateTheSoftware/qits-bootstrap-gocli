package api

import (
	"context"
	"regexp"
	"strings"
)

// SystemAPI is qits-system: its readiness, and the targets doors the target-* phases use
// (internal/targets of qits-system-goservice). It replaced WorkspacesApi, whose runner doors were
// the same four, door for door, when this host's target replaced its workspaces runner
// (qits-1535).
//
// EVERY CALL PRESENTS THE BOOTSTRAP'S OWN BEARER, AND NOTHING ELSE. Owner ruling (epic qits-543):
// qits:system opens every service door — the greenlight included since qits-1333 — and no service
// sends the forwarded X-Qits-User/X-Qits-Roles pair, so there is no pair here beside the bearer and
// none as a fallback when there is no bearer to present: the call then fails closed, as
// ReleaseAPI's do.
//
// AT THE SERVICE'S OWN ALIAS, FOR THE WHOLE RUN, because qits-system is exposure: private
// (qits-2811): the deployer puts it on qits-private and nowhere else, and the network phase joins
// this run to that network, so the alias keeps answering. Its public name resolves to the PRIVATE
// edge, which this run's container does not resolve through — names-ready proves that name for the
// runner, from a helper on the resolver edge, and the latch never moves this client onto it.
//
// THE SHAPES ARE qits-system's OWN. The listing is a bare JSON array of targets. A create or a
// rotation answers {target, registrationToken, installLine}: the token is a field of its own, so it
// is read from there and never parsed out of the line.
type SystemAPI struct {
	http Requester
	base string
	// bearer is the bootstrap's own machine token (qits:system), minted against the platform-wide
	// audience and asked fresh per call.
	bearer Credential
}

// NewSystemAPI is qits-system at systemURL (…/system).
func NewSystemAPI(http Requester, systemURL string, bearer Credential) *SystemAPI {
	return &SystemAPI{http: http, base: systemURL, bearer: bearer}
}

// headers: an error when there is no bearer — a clear failure beats a silent anonymous call or a
// forwarded-identity pair nothing here sends any more.
func (s *SystemAPI) headers() (map[string]string, error) {
	return bearerHeaders("qits-system", s.bearer)
}

// Health is the readiness probe, with the bearer.
func (s *SystemAPI) Health(ctx context.Context) (Response, error) {
	h, err := s.headers()
	if err != nil {
		return Response{}, err
	}
	return s.http.Get(ctx, s.base+"/q/health/ready", h), nil
}

// CreateTarget is POST /system/api/targets: DECLARE A TARGET. 201 answers the target under target,
// its registrationToken and the installLine carrying it — the only time either value is ever
// answered. 409 is a name already taken; 503 a qits-system that commissions nothing, knows no
// public domain to address a runner by, or pins no runner — and ONBOARDING_UNAVAILABLE: the target
// is declared, and qits-onboarding minted no token.
//
// A MACHINE WRITE, WITH THIS RUN'S OWN TOKEN — the create takes qits:system.
//
// NEVER Describe A SUCCESSFUL ANSWER: its body carries the token.
func (s *SystemAPI) CreateTarget(ctx context.Context, name, description string, workspace, desk int) (Response, error) {
	h, err := s.headers()
	if err != nil {
		return Response{}, err
	}
	reservations := `{"workspace":` + itoa(workspace) + `,"desk":` + itoa(desk) + `}`
	return s.http.PostJSON(ctx, s.base+"/api/targets",
		Object("name", name, "description", description, "reservations", Verbatim(reservations)), h), nil
}

// Targets is GET /system/api/targets: every target, with whether it is registered and connected.
func (s *SystemAPI) Targets(ctx context.Context) (Response, error) {
	h, err := s.headers()
	if err != nil {
		return Response{}, err
	}
	return s.http.Get(ctx, s.base+"/api/targets", h), nil
}

// OfferReleaseMemory is PATCH /system/api/targets/{id}: OFFER RELEASE MEMORY ON A TARGET
// (qits-4827). The create takes none, and qits-system places no release on a target without it.
// The same call turns the node's git and artifacts mirrors on, which every release reads through.
// megabytes is the memory of the target's releases together.
func (s *SystemAPI) OfferReleaseMemory(ctx context.Context, targetID string, megabytes int) (Response, error) {
	h, err := s.headers()
	if err != nil {
		return Response{}, err
	}
	return s.http.PatchJSON(ctx, s.base+"/api/targets/"+targetID, Object("releaseMemory", Verbatim(itoa(megabytes))), h), nil
}

// RequestHealthCheck is POST /system/api/targets/{id}/healthcheck: ask the target's runner for a
// health check now. The result is what a later TargetHealth answers.
func (s *SystemAPI) RequestHealthCheck(ctx context.Context, targetID string) (Response, error) {
	h, err := s.headers()
	if err != nil {
		return Response{}, err
	}
	return Post(ctx, s.http, s.base+"/api/targets/"+targetID+"/healthcheck", h), nil
}

// TargetHealth is GET /system/api/targets/{id}/health: the target's last health check, by check.
func (s *SystemAPI) TargetHealth(ctx context.Context, targetID string) (Response, error) {
	h, err := s.headers()
	if err != nil {
		return Response{}, err
	}
	return s.http.Get(ctx, s.base+"/api/targets/"+targetID+"/health", h), nil
}

// RotateRegistrationToken is POST /system/api/targets/{id}/registration-token: a fresh token for a
// target whose runner has not registered, in the create's shape. A registered one is 409.
func (s *SystemAPI) RotateRegistrationToken(ctx context.Context, targetID string) (Response, error) {
	h, err := s.headers()
	if err != nil {
		return Response{}, err
	}
	return Post(ctx, s.http, s.base+"/api/targets/"+targetID+"/registration-token", h), nil
}

// Greenlight is POST /system/api/targets/{id}/greenlight: LIFT A TARGET'S QUARANTINE. With this
// run's own bearer: the door admits qits:system since qits-1333. A target already in service is
// answered as it is.
func (s *SystemAPI) Greenlight(ctx context.Context, targetID string) (Response, error) {
	h, err := s.headers()
	if err != nil {
		return Response{}, err
	}
	return Post(ctx, s.http, s.base+"/api/targets/"+targetID+"/greenlight", h), nil
}

// TargetsIn is every target of a Targets answer — a bare array — or none when it did not answer.
func TargetsIn(listing Response) []Node {
	if !listing.OK() {
		return nil
	}
	answer := Parse(listing.Body)
	// An object is not a listing — iterating one would read its values as targets.
	if !answer.IsArray() {
		return nil
	}
	return answer.Elements()
}

// TargetNamed is the one target of this name in a Targets answer, if it is there.
func TargetNamed(listing Response, name string) (Node, bool) {
	for _, t := range TargetsIn(listing) {
		if Text(t, "name") == name {
			return t, true
		}
	}
	return Missing, false
}

// TargetWithID is the target with this id in a Targets answer, whatever its name is now.
func TargetWithID(listing Response, id string) (Node, bool) {
	for _, t := range TargetsIn(listing) {
		if Text(t, "id") == id {
			return t, true
		}
	}
	return Missing, false
}

// TargetOf is the target a create or a rotation answered, under target.
func TargetOf(registration Node) Node { return registration.Path("target") }

// RegistrationToken is the answer's registrationToken, its own field. Never logged, never put in
// an error, never parsed out of the install line.
func RegistrationToken(registration Node) (string, bool) {
	token := Text(registration, "registrationToken")
	return token, strings.TrimSpace(token) != ""
}

var runnerURLPattern = regexp.MustCompile(`QITS_SYSTEM_RUNNER_URL='([^']+)'`)

// RunnerURL is the install line's QITS_SYSTEM_RUNNER_URL='…': where qits-system tells this runner
// to dial it, https://system.qits.<domain> — a private application's name, which the runner
// resolves through the resolver edge's VIP to the private edge (qits-2811), never through the
// public one. The address carries no secret, so reading it out of the line is safe where reading
// the token would not be.
func RunnerURL(installLine string) (string, bool) {
	m := runnerURLPattern.FindStringSubmatch(installLine)
	if m == nil {
		return "", false
	}
	return m[1], true
}
