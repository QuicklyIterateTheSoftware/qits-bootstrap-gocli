package api

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// What this run trusts over TLS: the system's public roots, and the platform CA once known
// (qits-3273). Java: PlatformTrust.
//
// qits-certificates serves a TEMPORARY certificate signed by the platform CA until the Let's
// Encrypt one exists. Every platform service and the CLI trust that CA, so this run does too: a
// certificate passes when it chains to a public root OR to one of the anchors docker-anchor read
// from qits-certificates. The host name is checked either way.
//
// Process-wide on purpose: one run, one platform, and every HTTP client is built per call. Before
// AddTrust there are no anchors and the system's defaults apply unchanged.

// AnchorsEnv is the environment variable a probe helper reads the anchors from (see HTTPProbe).
const AnchorsEnv = "QITS_PLATFORM_ANCHORS"

var trust struct {
	sync.Mutex
	pem  string
	pool *x509.CertPool
}

// AddTrust trusts every certificate in this PEM bundle besides the system's roots. Blank changes
// nothing; a bundle that holds no certificate is an error.
func AddTrust(bundle string) error {
	trust.Lock()
	defer trust.Unlock()
	if strings.TrimSpace(bundle) == "" || bundle == trust.pem {
		return nil
	}
	anchors, err := parseAnchors(bundle)
	if err != nil {
		return err
	}
	if len(anchors) == 0 {
		return errors.New("the platform CA bundle holds no certificate")
	}
	// Public roots OR the platform CA: one pool holding both is exactly "either", and the host
	// name is checked by crypto/tls whichever root the chain ends in.
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	for _, c := range anchors {
		pool.AddCert(c)
	}
	trust.pool, trust.pem = pool, bundle
	return nil
}

// Anchors is the anchors' PEM, or "" before AddTrust.
func Anchors() string {
	trust.Lock()
	defer trust.Unlock()
	return trust.pem
}

// ResetTrust forgets the anchors. For tests: the trust is process-wide.
func ResetTrust() {
	trust.Lock()
	defer trust.Unlock()
	trust.pem, trust.pool = "", nil
}

// TLSConfig is what every HTTP call trusts: the system's roots until anchors are added. A fresh
// value each call, which a caller may change.
func TLSConfig() *tls.Config {
	trust.Lock()
	defer trust.Unlock()
	if trust.pool == nil {
		return &tls.Config{MinVersion: tls.VersionTLS12}
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: trust.pool}
}

// ParseCount is how many certificates a PEM bundle holds.
func ParseCount(bundle string) (int, error) {
	anchors, err := parseAnchors(bundle)
	return len(anchors), err
}

// parseAnchors reads every CERTIFICATE block of a PEM bundle. Text with no PEM at all, or a block
// that is no certificate, is "not PEM", as Java's CertificateFactory refused it.
func parseAnchors(bundle string) ([]*x509.Certificate, error) {
	var out []*x509.Certificate
	rest := []byte(bundle)
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("the platform CA bundle is not PEM: %v", err)
		}
		out = append(out, c)
	}
	if len(out) == 0 && strings.TrimSpace(bundle) != "" && !strings.Contains(bundle, "-----BEGIN") {
		return nil, errors.New("the platform CA bundle is not PEM: no certificate in it")
	}
	return out, nil
}
