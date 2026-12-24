// Package ingress is the disposable bootstrap ingress: the progress page on the host's public
// door (ports 80/443) while the boot runs, and nothing else. Java: eu.wohlben.qits.cli.bootstrap.ingress.
package ingress

import "strings"

// Mode is WHERE THE DISPOSABLE INGRESS LISTENS, DECIDED ONCE PER RUN AND READ EVERYWHERE.
//
// Three answers, and the third one exists because a cold host has no certificate. Public mode was
// written for a RE-bootstrap: the machine keeps qits-certificates-seed-tls, the pair the last seed
// qits-certificates exported is on it, and the ingress serves the domain over TLS. On a machine
// that has never run this platform that volume is empty, and a TLS listener would die at startup
// on NoSuchFileException: /cert/current/tls.key, nothing holds the host's ports — and every seed
// image build, which resolves the qits jars through the address below, fails with "Connection
// refused" seconds later. That is where the 2026-09-05 bootstrap of a fresh Debian host died, at
// the first seed image.
//
// SO THE MODE IS DECIDED BY WHAT IS ON THE VOLUME RATHER THAN BY CONFIGURATION. A certificate pair
// present means TLS, exactly as before; an empty volume means the same public door on port 80
// with no TLS at all. Nothing else changes: the Host header a port-80 request carries is the
// domain, which is what Policy checks, and every repository's .qits-maven-settings.xml mirrors the
// qits-maven id to ${env.QITS_MAVEN_REPOSITORY_URL} by exact id, which beats Maven's
// external:http:* blocker — so plain HTTP on the domain resolves. The placeholder self-signed
// certificate is written forty phases later and would not help Maven anyway.
//
// Java: BootstrapIngressMode.
type Mode int

const (
	// Loopback is published on loopback only: a node told to stay private.
	Loopback Mode = iota + 1
	// PublicHTTP is the domain on port 80, no TLS — a machine whose certificate volume is empty.
	PublicHTTP
	// PublicTLS is the domain on 80 and 443, serving the certificate pair the last run left
	// behind.
	PublicTLS
)

var modeNames = map[Mode]string{Loopback: "LOOPBACK", PublicHTTP: "PUBLIC_HTTP", PublicTLS: "PUBLIC_TLS"}

// String is the Java enum's name, which is how the state file and the log spell a mode.
func (m Mode) String() string {
	if name, ok := modeNames[m]; ok {
		return name
	}
	return "NONE"
}

// IsPublic is whether this mode binds the host's port 80 and answers to the domain's Host header.
func (m Mode) IsPublic() bool { return m != Loopback }

// Scheme is the scheme every address of this mode carries.
func (m Mode) Scheme() string {
	if m == PublicTLS {
		return "https"
	}
	return "http"
}

// ModeOf is what a recorded mode means, tolerating a state file written by an older run: fallback
// for a blank or unknown one. Java: BootstrapIngressMode.of.
func ModeOf(recorded string, fallback Mode) Mode {
	recorded = strings.TrimSpace(recorded)
	for mode, name := range modeNames {
		if name == recorded {
			return mode
		}
	}
	return fallback
}
