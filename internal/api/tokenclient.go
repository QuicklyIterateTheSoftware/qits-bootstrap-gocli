package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// TokenClient is the small OAuth form client shared by login and Git's credential helper. Java:
// workstation.TokenClient, which speaks to the idp with its own client rather than HTTP: its
// failures are errors, not answers, because a person is waiting on each one.
type TokenClient struct {
	client *http.Client
}

// WorkstationClientID is the workstation's public OAuth client.
const WorkstationClientID = "qits-git-workstation"

// WorkstationCredential is the one secret-record kept in the operating system's credential store.
type WorkstationCredential struct {
	IdpURL       string
	Audience     string
	GitOrigin    string
	RefreshToken string
}

// OAuthToken is what the idp answered: both tokens.
type OAuthToken struct {
	AccessToken  string
	RefreshToken string
}

// NewTokenClient is the client with its own 10 s connect timeout.
func NewTokenClient() *TokenClient {
	return &TokenClient{client: &http.Client{Transport: &http.Transport{
		DialContext:     (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		TLSClientConfig: TLSConfig(),
	}}}
}

// Exchange trades an authorization code (PKCE) for tokens.
func (c *TokenClient) Exchange(ctx context.Context, idpURL, code, redirectURI, verifier string) (OAuthToken, error) {
	return c.post(ctx, idpURL, map[string]string{
		"grant_type": "authorization_code", "client_id": WorkstationClientID, "code": code,
		"redirect_uri": redirectURI, "code_verifier": verifier})
}

// Refresh trades the stored refresh token for fresh tokens.
func (c *TokenClient) Refresh(ctx context.Context, credential WorkstationCredential) (OAuthToken, error) {
	return c.post(ctx, credential.IdpURL, map[string]string{
		"grant_type": "refresh_token", "client_id": WorkstationClientID,
		"refresh_token": credential.RefreshToken, "audience": credential.Audience})
}

func (c *TokenClient) post(ctx context.Context, idpURL string, values map[string]string) (OAuthToken, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, TrimURL(idpURL)+"/token", strings.NewReader(EncodeForm(values)))
	if err != nil {
		return OAuthToken{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.client.Do(req)
	if err != nil {
		return OAuthToken{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return OAuthToken{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return OAuthToken{}, fmt.Errorf("the IdP refused the OAuth token request (HTTP %d)", resp.StatusCode)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		return OAuthToken{}, fmt.Errorf("the IdP token response is not JSON: %w", err)
	}
	access, err := required(body, "access_token")
	if err != nil {
		return OAuthToken{}, err
	}
	refresh, err := required(body, "refresh_token")
	if err != nil {
		return OAuthToken{}, err
	}
	return OAuthToken{AccessToken: access, RefreshToken: refresh}, nil
}

func required(body map[string]any, field string) (string, error) {
	value := NodeOf(body).Path(field).AsText()
	if strings.TrimSpace(value) == "" {
		return "", errors.New("the IdP token response omitted " + field)
	}
	return value, nil
}

// TrimURL drops one trailing slash.
func TrimURL(url string) string { return strings.TrimSuffix(url, "/") }
