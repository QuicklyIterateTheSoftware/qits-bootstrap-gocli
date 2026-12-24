package api

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// ServiceClientsAPI is qits-idp's service-client API: the door this program creates the seed
// services' credentials at.
//
// EVERY SEED CLIENT IS MADE HERE RATHER THAN SPELLED INTO A GENERATED FILE. A client id and a
// secret written into the seed stack are two copies of one credential that nothing keeps in step:
// the file says what the platform was handed, the idp says what it accepted, and the moment one of
// them is edited the other is a 401 with nothing in any log to say why. Created against the
// running service there is one copy, the idp's, and the bootstrap is a caller like any other.
//
// BASIC, NOT A BEARER, AND THE CALLER MUST BE A STATIC CLIENT HOLDING qits:system. That is the
// idp's own rule and not a choice made here: a commissioned credential belongs to a context and
// may not make a client, exactly as it may not make a person. The bootstrap's pair is the one this
// program has — see PlatformModel.bootstrapClientId — and the idp seeds it from
// QITS_IDP_SEED_CLIENT_ID / _SECRET at its first start.
//
// A FAILED CALL IS AN ANSWER, NOT AN ERROR — HTTP's rule, and it matters more here than anywhere:
// this runs while the idp is still coming up, and a poll that failed would fail a boot that is
// working.
//
// NOTHING HERE EVER PUTS A SECRET IN A MESSAGE. ClientResult.Detail is built from
// Response.Describe and is only ever read on a FAILURE, where there is no secret to leak; the
// secret itself leaves by one field and is never logged.
type ServiceClientsAPI struct {
	http          Requester
	base          string
	authorization string
}

// clientIDPattern is what the idp accepts as a client id, restated: [a-z][a-z0-9-]{0,127}. Asked
// before a call rather than after, so a name this program derived wrongly is named by the phase
// that derived it rather than by a 400 three hops away.
var clientIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,127}$`)

// NewServiceClientsAPI is the API presenting the static pair clientID:secret.
//
// address is the idp's ADDRESS, e.g. http://<env>-qits-idp-goservice:8080/idp — the API sits
// directly under it, like every other of the idp's own routes. NOT ITS ISSUER STRING, which the
// idp now derives itself from the domain (qits-730) and this program never spells: see
// BootstrapConfig.IdpDialURL.
func NewServiceClientsAPI(http Requester, address, clientID, secret string) *ServiceClientsAPI {
	return &ServiceClientsAPI{http: http, base: address + "/api/service-clients", authorization: Basic(clientID, secret)}
}

// ClientResult is what one create or rotate ended as.
type ClientResult struct {
	// OK: the idp issued a secret.
	OK bool
	// Conflict: the idp refused because a row for this client id already exists — the ONE refusal
	// that has a repair, and Rotate is it. A recorded secret that no longer works and a client the
	// registry never knew about both land here.
	Conflict bool
	// Secret is the issued value, and "" on everything but success. Never printed, never logged,
	// never written to .qits-bootstrap.env.
	Secret string
	// Detail is what the idp said, for a message a person reads. Carries no secret.
	Detail string
}

// Source is where the idp knows this client from — environment, database or both — and "" when
// it does not know it at all.
//
// IT NEVER ANSWERS WITH A SECRET, by the idp's design: a secret is said once, at the call that
// issued it. So this is a question about EXISTENCE and nothing else, which is exactly what a rerun
// wants to ask before it decides between creating and rotating.
func (s *ServiceClientsAPI) Source(ctx context.Context, clientID string) string {
	response := s.http.Get(ctx, s.base+"/"+clientID, map[string]string{"Authorization": s.authorization})
	if !response.OK() {
		return ""
	}
	// Blank is "", and anything else is said as the idp said it: the Java trims nothing.
	source := Text(Parse(response.Body), "source")
	if strings.TrimSpace(source) == "" {
		return ""
	}
	return source
}

// Create creates the client and reads its secret out of the answer.
//
// 409 IS NOT A FAILURE HERE AND THE CALLER MUST NOT TREAT IT AS ONE. It says a database row
// already exists — an earlier boot made this client, or the deployer did — and the whole point of
// ClientResult.Conflict is that the caller then rotates rather than stopping. A bootstrap that
// failed on it would be a platform that can never be re-bootstrapped.
func (s *ServiceClientsAPI) Create(ctx context.Context, clientID string) ClientResult {
	if refusal := refuseBadID(clientID); refusal != "" {
		return ClientResult{Detail: refusal}
	}
	response := s.http.PostJSON(ctx, s.base, Object("clientId", clientID),
		map[string]string{"Authorization": s.authorization})
	return readClient(response, "created")
}

// Rotate issues a fresh secret for a client that is already there.
//
// It is the ONLY way back to a usable credential once the idp holds a row: the stored form is a
// hash, so a secret nobody recorded is a secret nobody can recover. A 404 here means the row is not
// there after all, which is a create's job and not this one's.
func (s *ServiceClientsAPI) Rotate(ctx context.Context, clientID string) ClientResult {
	if refusal := refuseBadID(clientID); refusal != "" {
		return ClientResult{Detail: refusal}
	}
	response := Post(ctx, s.http, s.base+"/"+clientID+"/secret",
		map[string]string{"Authorization": s.authorization})
	return readClient(response, "rotated")
}

// refuseBadID is whether this id is one the idp would accept at all, as a message or "".
func refuseBadID(clientID string) string {
	if clientIDPattern.MatchString(clientID) {
		return ""
	}
	return "not a client id the idp accepts ([a-z][a-z0-9-]{0,127}): " + clientID
}

// readClient is one answer, as a result. The secret is taken out of the body and nothing else of
// the body is kept on success — a Describe of a 201 would put the secret in ClientResult.Detail,
// which is the one field this type prints.
func readClient(response Response, what string) ClientResult {
	if response.Status == 409 {
		return ClientResult{Conflict: true, Detail: "the idp already holds a row for this client"}
	}
	if !response.OK() {
		if response.Status == 404 {
			return ClientResult{Detail: "no such client at the idp"}
		}
		return ClientResult{Detail: response.Describe()}
	}
	secret := Text(Parse(response.Body), "secret")
	if strings.TrimSpace(secret) == "" {
		return ClientResult{Detail: fmt.Sprintf("the idp answered %d with no 'secret' field", response.Status)}
	}
	return ClientResult{OK: true, Secret: secret, Detail: what}
}
