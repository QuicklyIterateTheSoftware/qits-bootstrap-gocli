package config

import (
	"errors"
	"strings"
)

// Acme is QITS_ACME_MODE and QITS_ACME_EMAIL, read and checked: WHICH LET'S ENCRYPT DIRECTORY
// THIS RUN ORDERS THE EDGE'S CERTIFICATE FROM, AND WHO THE ACCOUNT BELONGS TO.
//
// The whole reason there is a mode at all is that the two directories fail differently.
// Production counts failed orders per registered domain per week and locks the domain out when
// the count is reached; staging counts almost nothing. The order most likely to fail on a first
// boot is the first one — the domain's records have to have propagated before an HTTP-01
// challenge can be fetched over the delegated name — so the default is the directory a failure
// is free in.
//
// BOTH VALUES ARE CHECKED ON THE HOST HALF, BESIDE THE DOMAIN AND THE ADDRESS, and for the same
// reason: they leave the machine. The mode picks the server an account is created on and the
// email is registered with it.
type AcmeMode int

const (
	// AcmeStaging is the testing directory: generous limits, and an untrusted root, so a browser
	// still refuses what it issues. It proves the records, the challenge and the reload for free.
	AcmeStaging AcmeMode = iota
	// AcmeProduction is the real one, and the one with the weekly failure limit.
	AcmeProduction
	// AcmeOff orders nothing. The edge keeps the self-signed placeholder the edge-cert phase
	// wrote, which is what this program did before issuance was part of it, and the closing
	// report prints the command to do it by hand.
	AcmeOff
)

var acmeModes = []AcmeMode{AcmeStaging, AcmeProduction, AcmeOff}

// Word is the word a person writes, and the word the report prints back.
func (m AcmeMode) Word() string {
	switch m {
	case AcmeStaging:
		return "staging"
	case AcmeProduction:
		return "production"
	case AcmeOff:
		return "off"
	}
	return ""
}

func (m AcmeMode) String() string { return m.Word() }

// Directory is the ACME directory URL, and is refused for AcmeOff.
func (m AcmeMode) Directory() (string, error) {
	switch m {
	case AcmeStaging:
		return "https://acme-staging-v02.api.letsencrypt.org/directory", nil
	case AcmeProduction:
		return "https://acme-v02.api.letsencrypt.org/directory", nil
	}
	return "", errors.New("QITS_ACME_MODE is off: there is no directory")
}

// AcmeModeOf is the configured mode. Refused rather than defaulted on an unknown word: a typo
// that fell back to staging would look exactly like a successful run and leave a browser
// refusing the site, and a typo that fell back to production would spend a real rate limit.
func AcmeModeOf(c BootstrapConfig) (AcmeMode, error) {
	value := strings.ToLower(strings.TrimSpace(c.AcmeMode))
	words := make([]string, 0, len(acmeModes))
	for _, mode := range acmeModes {
		if mode.Word() == value {
			return mode, nil
		}
		words = append(words, mode.Word())
	}
	return 0, errors.New("QITS_ACME_MODE (--acme-mode) is '" + c.AcmeMode + "', which is not one of " +
		strings.Join(words, ", ") +
		". staging is the default and issues from an untrusted root — it proves " +
		"the records and the challenge without spending production's weekly " +
		"failure limit. production issues the certificate a browser accepts. off " +
		"keeps the self-signed placeholder and prints the manual command.")
}

// AcmeEdgeRunnerRefusal says that A BOOTSTRAP NEEDS A CERTIFICATE A MACHINE TRUSTS, and says so
// before it starts.
//
// This host's runner is an EDGE runner — there is no other plane: it dials
// https://ci.qits.<domain>, mints at https://idp.qits.<domain> and pulls from
// registry.qits.<domain>, and every step it starts does the same — through the platform's own
// edge, which the boot waits for before the runner is started (names-ready). The runner has no
// insecure mode and neither has docker for a TLS registry, so the certificate there has to be one
// they trust: a STAGING certificate is issued from an untrusted root and OFF keeps the
// self-signed placeholder. Either would pass the whole local build and then wait out the gate,
// hours in — so the refusal is up front. A missing domain is refused before this is asked
// (DomainMissingRefusal).
//
// It answers the refusal, or "" when there is nothing to refuse.
func AcmeEdgeRunnerRefusal(mode AcmeMode) string {
	if mode == AcmeProduction {
		return ""
	}
	untrusted := "the untrusted staging root"
	if mode == AcmeOff {
		untrusted = "the self-signed placeholder that 'off' keeps"
	}
	return "QITS_ACME_MODE (--acme-mode) is '" + mode.Word() + "', and a bootstrap needs " +
		"'production'. This host's target and every CI slot it starts reach " +
		"the platform by its domain names — https://system.qits.<domain>, " +
		"ci.qits.<domain>, idp.qits.<domain>, registry.qits.<domain>, private hosts " +
		"served by the private edge — and neither the runner nor docker " +
		"accepts a certificate from " + untrusted +
		". Rerun with QITS_ACME_MODE=production once the domain's records resolve to " +
		"this host."
}

// AcmeEmail is the account's contact address: what was configured, or hostmaster@<domain>.
//
// The derivation is not a guess — hostmaster is the convention for the role that answers for a
// domain, so a platform that has a domain has a contact by construction and nobody has to fill a
// second knob in to get a certificate.
func AcmeEmail(c BootstrapConfig, domain string) string {
	if v := strings.TrimSpace(c.AcmeEmail); v != "" {
		return v
	}
	return "hostmaster@" + domain
}
