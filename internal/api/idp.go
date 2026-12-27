package api

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// IdpAPI is the idp, at its address. The bootstrap presents the platform's own credentials
// because it IS the platform, before there is anything to go through: the replayed
// build-succeeded event and the environment reconcile are the calls that need a token. The
// release replays needed one too, until they became a tag push — a push authenticates with the git
// host's own token, not with a machine one.
//
// qits-platform-idp publishes no host port and has no unauthenticated public token route on
// purpose: /idp/token exposed unauthenticated is a token vending machine. That is why it used to be
// reached by a throwaway curl container on qits-net and is now dialled like everything else — the
// exposure is unchanged, and the caller moved onto the network instead.
type IdpAPI struct {
	http Requester
	// address is the idp's ADDRESS, not its issuer string: every use below is a base URL to dial.
	// Asked per call — the alias before the edge is ready, https://idp.qits.<domain>/idp after
	// (EdgeAddresses).
	address func() string
}

// NewIdpAPI is the idp at a fixed address.
func NewIdpAPI(http Requester, address string) *IdpAPI {
	return NewIdpAPIRoute(http, func() string { return address })
}

// NewIdpAPIRoute is the idp at an address asked per call — see EdgeAddresses.Route.
func NewIdpAPIRoute(http Requester, address func() string) *IdpAPI {
	return &IdpAPI{http: http, address: address}
}

// Health is the readiness probe.
func (i *IdpAPI) Health(ctx context.Context) Response {
	return i.http.Get(ctx, i.address()+"/q/health/ready", map[string]string{})
}

// Ready is Health answering 2xx.
func (i *IdpAPI) Ready(ctx context.Context) bool { return i.Health(ctx).OK() }

// Token is ONE MINTED TOKEN AND THE LIFETIME THE IDP GAVE IT, for the callers that hold a token
// across a long phase and have to know when it stops being one.
//
// The lifetime is READ rather than assumed. qits.idp.token-ttl-seconds is the idp's setting and
// 3600 is today's value; a copy of that number here would be a deployment's change turning into a
// 401 in the middle of an upload, with nothing to say why. What is hard-coded is only the fallback
// for an answer that states none.
type Token struct {
	Value    string
	Lifetime time.Duration
}

// ExpiryFrom is how long a holder may use it before re-minting — TokenMargin short of its end.
func (t Token) ExpiryFrom(minted time.Time) time.Time {
	return minted.Add(t.Lifetime).Add(-TokenMargin)
}

// TokenMargin is how far before a token's end its holder re-mints. The estate's convention, and
// it is what covers the flight time of the request the token is being minted for.
const TokenMargin = 60 * time.Second

// defaultLifetime is what a token lasts when the idp's answer states no expires_in.
const defaultLifetime = time.Hour

// Token is a client-credentials token for one audience. An error when the idp refuses — a wrong
// or missing client secret is invalid_client, and every hop that follows would 401 with nothing in
// its log to say why.
func (i *IdpAPI) Token(ctx context.Context, clientID, secret, audience string) (string, error) {
	t, err := i.Minted(ctx, clientID, secret, audience)
	return t.Value, err
}

// Minted is Token, with the lifetime the idp gave it.
func (i *IdpAPI) Minted(ctx context.Context, clientID, secret, audience string) (Token, error) {
	response := i.TokenAnswer(ctx, clientID, secret, audience)
	if !response.OK() {
		return Token{}, fmt.Errorf("the idp issued no token for %s (audience %s): %s", clientID, audience, response.Describe())
	}
	body := Parse(response.Body)
	token := Text(body, "access_token")
	if strings.TrimSpace(token) == "" {
		return Token{}, fmt.Errorf("the idp answered without an access_token: %s", response.Describe())
	}
	return Token{Value: token, Lifetime: lifetime(Text(body, "expires_in"))}, nil
}

// TokenAnswer is the token request and the idp's answer AS IT CAME, for a caller that has to tell
// a refusal from no answer at all. Token and Minted fold both into one error, which is right for a
// caller that wants a token and wrong for one deciding whether a secret is stale: a dropped
// connection, a 5xx or a 429 says nothing about the secret (qits-5131). See ClientRefused.
func (i *IdpAPI) TokenAnswer(ctx context.Context, clientID, secret, audience string) Response {
	return i.http.PostForm(ctx, i.address()+"/token", clientID, secret,
		map[string]string{"grant_type": "client_credentials", "audience": audience})
}

// TokenIssued is whether a token answer carries a token: a 2xx with a non-blank access_token.
func TokenIssued(response Response) bool {
	return response.OK() && strings.TrimSpace(Text(Parse(response.Body), "access_token")) != ""
}

// ClientRefused is whether a token answer says the client's secret is wrong or the client unknown:
// a 401 whose error is invalid_client. That is the idp's ONE spelling of "this secret is not the
// one I hold", and the only answer that may send a caller on to rotate. A 401 with any other body,
// or none, is not it.
func ClientRefused(response Response) bool {
	return response.Status == 401 && Text(Parse(response.Body), "error") == "invalid_client"
}

func lifetime(expiresIn string) time.Duration {
	seconds, err := strconv.ParseInt(strings.TrimSpace(expiresIn), 10, 64)
	if err != nil || seconds <= 0 {
		return defaultLifetime
	}
	return time.Duration(seconds) * time.Second
}

// RegisterTokenAsk is the body of every mint of a register token, the closing report's command
// included.
const RegisterTokenAsk = `{"ttl":"168h"}`

// MintRegisterToken mints the ONE-TIME token the first account of this platform registers with.
//
// Basic, with a STATIC client: a commissioned credential belongs to a context and may not make a
// person, so the idp refuses one here. The answer carries the plaintext token under token and
// carries it once — the idp keeps a fingerprint — so a token that is not read out of this response
// is a row nobody can use.
//
// It asks for the longest life the idp gives (qits-5478): the first person may come days after the
// boot. The answer says the end under expiresAt; an idp from before that ignores the wish and names
// none.
//
// A refusal is an ANSWER here, not an error: the caller warns and the boot goes on. Nothing else
// in the platform waits on a person registering.
func (i *IdpAPI) MintRegisterToken(ctx context.Context, clientID, secret string) Response {
	return i.http.PostJSON(ctx, i.address()+"/api/register-tokens", RegisterTokenAsk,
		map[string]string{"Authorization": Basic(clientID, secret)})
}
