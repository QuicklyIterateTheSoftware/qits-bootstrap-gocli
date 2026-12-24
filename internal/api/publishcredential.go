package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// BootstrapPublishCredential is THE BOOTSTRAP'S OWN PUBLISHING IDENTITY, for its publish phase and
// no longer.
//
// Publishing to qits-artifacts is CI's door alone (user ruling 2026-09-13, "only CI may publish"),
// so the store's anonymous publishing door is closed and qits:ci-run is the only role that opens
// it. This run still has to publish once — the file repository's qits artifacts (store-seed), the
// step, runner and seed images, the qits binaries — before there is any CI to do it for it. So it
// commissions ITSELF a credential of kind bootstrap-publish, which the idp's own code map gives
// qits:ci-run and which is commissioned with gitRefs: []: it may publish, and it may push nothing.
//
// THE IDENTITY IS SHORT-LIVED BY CONSTRUCTION AND NOTHING BUT THIS TYPE MAKES IT SO. The idp
// enforces no lifetime; Delete is what keeps the ruling's promise that no permanent publishing
// identity is left behind, and it is called when the publish phase ends AND from the run's own
// deferred cleanup — a publish that failed is exactly when a leaked credential would otherwise be
// left standing.
//
// BASIC TO COMMISSION, THE CREDENTIAL'S OWN PAIR TO HAND IT BACK. A commissioned client may not
// commission another, so the caller here is the STATIC pair this program owns — the same one
// ServiceClientsAPI presents. The DELETE is made as the credential ITSELF: the idp lets any
// credential hand its own back with no platform role at all, so the cleanup needs nothing the
// commissioning call did not already have and works even where the static pair has since been
// rotated out from under this run.
//
// NOTHING HERE PUTS A SECRET IN A MESSAGE. The issued pair leaves by Bearer and Pair only, and
// every failure carries Response.Describe of a refusal, which has no secret in it.
type BootstrapPublishCredential struct {
	http               Requester
	idp                *IdpAPI
	clientsURL         string
	ownerAuthorization string
	contextID          string
	audience           string
	now                func() time.Time

	mu sync.Mutex
	// What the idp issued, and "" until the first Bearer commissions it.
	clientID, secret string
	token            string
	expiry           time.Time
	deleted          bool
}

// PublishContextKind is the commission kind whose fixed role is qits:ci-run — the idp's
// CommissionRoles.
const PublishContextKind = "bootstrap-publish"

var errHandedBack = errors.New("the bootstrap's publishing credential was handed back" +
	" when the publish phase ended — nothing may publish after that")

// NewBootstrapPublishCredential is the credential, not commissioned yet.
//
// address is the idp's ADDRESS, http://<env>-qits-idp:8080/idp — the API sits directly under it.
// NOT ITS ISSUER STRING, which is a claim compared for equality rather than resolved, and is still
// spelled bare. ownerID and ownerSecret are the STATIC client this program owns, which is what may
// commission. contextID is what this credential is for, as the idp records it: this run's own
// bootstrap client id — it says which platform's bootstrap is publishing, and the idp puts a slug
// of it in the generated client id.
func NewBootstrapPublishCredential(http Requester, idp *IdpAPI, address, ownerID, ownerSecret, contextID, audience string) *BootstrapPublishCredential {
	return &BootstrapPublishCredential{
		http: http, idp: idp, clientsURL: address + "/api/clients",
		ownerAuthorization: Basic(ownerID, ownerSecret), contextID: contextID, audience: audience,
		now: time.Now,
	}
}

// Bearer is the token a publish presents, commissioning the credential on first use and
// re-minting it as it nears its end.
//
// COMMISSIONED LAZILY, because a boot that publishes nothing — --skip-build on a platform whose
// store is already full — should leave no credential at the idp at all, not even for the minutes
// it would take to delete it again.
//
// An error when the idp refuses. A publish with no token is a 401 at the store with nothing in any
// log to say why, so a refusal stops the phase where it happened.
func (c *BootstrapPublishCredential) Bearer(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.deleted {
		return "", errHandedBack
	}
	if c.clientID == "" {
		if err := c.commission(ctx); err != nil {
			return "", err
		}
	}
	if c.token == "" || c.now().After(c.expiry) {
		minted := c.now()
		issued, err := c.idp.Minted(ctx, c.clientID, c.secret, c.audience)
		if err != nil {
			return "", err
		}
		c.token = issued.Value
		c.expiry = issued.ExpiryFrom(minted)
	}
	return c.token, nil
}

// Authorization is the same, as the header value a caller puts on a request.
func (c *BootstrapPublishCredential) Authorization(ctx context.Context) (string, error) {
	b, err := c.Bearer(ctx)
	if err != nil {
		return "", err
	}
	return "Bearer " + b, nil
}

// ClientID is the commissioned client's id, or "" while nothing has been commissioned.
func (c *BootstrapPublishCredential) ClientID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.clientID
}

// Pair is the credential as a client id and its secret — what a docker config.json is made of.
type Pair struct {
	ClientID string
	Secret   string
}

// String never prints the secret.
func (p Pair) String() string { return "Pair[clientId=" + p.ClientID + "]" }

// GoString never prints the secret either (%#v).
func (p Pair) GoString() string { return p.String() }

// Pair is THE PAIR ITSELF, FOR THE ONE PUBLISH THAT CANNOT PRESENT A BEARER: A docker push. docker
// does the Distribution spec's token dance — a 401 naming a realm, HTTP Basic to it, a bearer back
// — so what it needs on disk is the id and the secret, not a token this type minted. Commissioned
// on first use like Bearer, and refused once the credential has been handed back, for the same
// reason.
func (c *BootstrapPublishCredential) Pair(ctx context.Context) (Pair, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.deleted {
		return Pair{}, errHandedBack
	}
	if c.clientID == "" {
		if err := c.commission(ctx); err != nil {
			return Pair{}, err
		}
	}
	return Pair{ClientID: c.clientID, Secret: c.secret}, nil
}

func (c *BootstrapPublishCredential) commission(ctx context.Context) error {
	// gitRefs is sent as a LIST and not left out: absent means "no scope stated", which is a
	// credential that may push whatever its role allows, while [] is the ruling's "may push
	// nothing". The two are one character apart on the wire and opposite in effect.
	response := c.http.PostJSON(ctx, c.clientsURL,
		Object("contextKind", PublishContextKind, "contextId", c.contextID, "gitRefs", Verbatim("[]")),
		map[string]string{"Authorization": c.ownerAuthorization})
	if !response.OK() {
		return fmt.Errorf("the idp commissioned no publishing credential for %s: %s", c.contextID, response.Describe())
	}
	body := Parse(response.Body)
	issuedID, issuedSecret := Text(body, "clientId"), Text(body, "secret")
	if strings.TrimSpace(issuedID) == "" || strings.TrimSpace(issuedSecret) == "" {
		// Describe would carry the secret when there is one, so the answer is not quoted.
		return fmt.Errorf("the idp answered %d without a clientId and secret pair", response.Status)
	}
	c.clientID, c.secret = issuedID, issuedSecret
	return nil
}

// Delete HANDS THE CREDENTIAL BACK — ONCE, AND SAFE TO CALL AGAIN.
//
// Idempotent because it is called from two places on purpose: the phase that ends the publish half
// of the boot, and the run's own deferred cleanup, which is what covers a publish that failed.
// Nothing was commissioned is the same answer as it is already gone.
//
// A REFUSAL IS AN ANSWER, NOT AN ERROR. This is cleanup: a run must not fail at the end because
// the idp was mid-cutover, and what a caller does with the message is print it. It returns what
// happened, for a phase to log; "" when there was nothing to hand back.
func (c *BootstrapPublishCredential) Delete(ctx context.Context) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.deleted || c.clientID == "" {
		c.deleted = true
		return ""
	}
	// As ITSELF rather than as the owner: a credential may always hand its own back, so this needs
	// no platform role and no static pair that is still current.
	response := c.http.Delete(ctx, c.clientsURL+"/"+c.clientID,
		map[string]string{"Authorization": Basic(c.clientID, c.secret)})
	outcome := "handed back " + c.clientID
	if !response.OK() && response.Status != 404 {
		outcome = "the idp did not take " + c.clientID + " back: " + response.Describe()
	}
	c.deleted = true
	c.clientID, c.secret, c.token = "", "", ""
	return outcome
}

// Close is Delete, with its message dropped (Java: AutoCloseable).
func (c *BootstrapPublishCredential) Close(ctx context.Context) { c.Delete(ctx) }
