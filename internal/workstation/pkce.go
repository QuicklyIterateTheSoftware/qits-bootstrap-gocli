package workstation

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
)

// Pkce is a PKCE verifier and its S256 challenge. PKCE values are deliberately generated per login
// and never persisted. Java: workstation.Pkce.
type Pkce struct {
	Verifier  string
	Challenge string
}

// NewPkce is a fresh pair: 48 random bytes as the verifier, its SHA-256 as the challenge, both
// base64url without padding (RFC 7636).
func NewPkce() (Pkce, error) {
	bytes := make([]byte, 48)
	if _, err := rand.Read(bytes); err != nil {
		return Pkce{}, err
	}
	verifier := base64.RawURLEncoding.EncodeToString(bytes)
	digest := sha256.Sum256([]byte(verifier))
	return Pkce{Verifier: verifier, Challenge: base64.RawURLEncoding.EncodeToString(digest[:])}, nil
}

// State is a fresh OAuth state value: 32 random bytes, base64url without padding.
func State() (string, error) {
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(bytes), nil
}
