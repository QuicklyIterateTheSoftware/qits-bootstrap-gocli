package platform

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// What QITS_DOMAIN adds to the seed stack file, as template values: qits-bootstrap-cli's
// DomainTokens.
//
// Every fragment here is APPENDED to the end of a line the template already has. The fragment
// carries its own newlines, its own indentation and its own comments, so the generated file
// explains itself exactly where the lines appear. The domain is required — a run without one is
// refused before anything renders — so every fragment is always filled; the one that can still
// come out empty is the seed edge's TLS ports, which SeedPhases blanks while the bootstrap ingress
// holds 443.
//
// The indentation is spelled out rather than written as a text block, because here it is data.
// The templates are text blocks whose common indent is stripped before these values are
// substituted, so a fragment has to carry the OUTPUT's indentation: six spaces for a compose
// environment key, four for a service field, two for a volume name.
//
// The one rule the fragments encode is all or none. The edge refuses to start when a keystore
// names files that are not there, so its ports, its env and its volume are written together or
// not at all.

// FixtureAddress is the node address a fixture renders with: TEST-NET-3, which no real host holds.
const FixtureAddress = "203.0.113.7"

const (
	// CAVolume is the CA volume: the deployer's name for qits-certificates' private:ca.
	CAVolume = "qits-certificates-ca"

	// SeedTLSVolume is the volume qits-certificates writes the served certificate to, and the seed
	// registry reads it from. Only the seed stack mounts it; no deployment does.
	SeedTLSVolume = "qits-certificates-seed-tls"

	// domainTokensExportDir is where qits-certificates writes, inside its container (export-dir).
	domainTokensExportDir = "/work/seed-tls"

	// domainTokensRegistryTLSDir is where the seed registry reads, inside its container.
	domainTokensRegistryTLSDir = "/run/qits/seed-tls"
)

// DomainTokens is the token values for this domain, with the defaults a fixture wants: staging,
// hostmaster@<domain>, no token, no existing secret, no extra names and FixtureAddress.
func DomainTokens(domain string) *TokenValues {
	return DomainTokensOf(domain, "staging", "hostmaster@"+domain, "", "", nil, FixtureAddress)
}

// DomainTokensOf is the complete seed TLS contract: qits-certificates as the writer, and the seed
// registry serving what it writes on 443 (qits-3273). The Java overloads are this one function:
// existingSecret "" is Optional.empty() (a blank one is too), nil extraSans is List.of().
//
// extraSans are checked names inside the domain — see ExtraSans. Empty is the ordinary platform
// and spells no key at all.
//
// nodeAddress is QITS_PUBLIC_IP, checked. No seed service reads it any more: the bootstrap writes
// node.<domain> itself (dns-records). Kept in the signature so the callers' checks stay where they
// are.
func DomainTokensOf(domain, mode, email, hetznerToken, existingSecret string, extraSans []string,
	nodeAddress string) *TokenValues {
	values := NewTokenValues()
	additional := strings.Join(extraSans, ",")
	secret := strings.TrimSpace(existingSecret)
	if secret == "" {
		secret = SecretName(hetznerToken)
	}
	values.Put("SEED_TLS_VOLUMES", domainTokensSeedTLSVolumes(secret))
	values.Put("CERTIFICATES_ACME", domainTokensCertificatesAcme(mode, email, secret, additional))
	values.Put("REGISTRY_TLS_PORTS", domainTokensRegistryTLSPorts)
	values.Put("REGISTRY_TLS", domainTokensRegistryTLS(domain))
	values.Put("REGISTRY_TLS_VOLUME", domainTokensRegistryTLSVolume)
	values.Put("SEED_DOMAIN", domainTokensSeedDomain(domain))
	values.Put("CERTIFICATES_HOST", domainTokensEdgeHost(SeedRecordsHostLabel(model.Certificates), domain))
	return values
}

// domainTokensEdgeHost is api.EdgeAddresses.host, restated so this package needs no internal/api:
// the public name of a label, <label>.qits.<domain>.
func domainTokensEdgeHost(label, domain string) string {
	return label + "." + model.Project + "." + domain
}

// domainTokensSeedDomain is THE STATED DOMAIN, ON EVERY SEED SERVICE THE BOOTSTRAP STARTS ITSELF.
//
// QITS_DOMAIN has TWO writers, and that is the same shape QITS_ENVIRONMENT has. qits-deployments
// writes it into every container IT deploys — but the seed stack is the half where
// qits-deployments is not the deployer, this program is, so a seed container is told by whoever
// started it. qits-certificates derives the names it orders from it.
//
// It is pasted on every seed service rather than on the two that read it today, for the reason the
// deployer writes it for every service: a value each consumer DERIVES from is not a per-service
// setting, and a service that starts deriving tomorrow should need no edit here. The one seed
// container that does not get it is the upstream postgres image, which is not a qits application
// at all — the same reason it carries no observability url and no tier.
func domainTokensSeedDomain(domain string) string {
	return "\n" +
		"      # THE PLATFORM'S DOMAIN, STATED ONCE AND DERIVED FROM EVERYWHERE — origins,\n" +
		"      # allow-lists, cookie parent, rp id, ACME domain, each worked out by the\n" +
		"      # service itself. TWO WRITERS, like QITS_ENVIRONMENT: qits-deployments writes\n" +
		"      # it into every container it deploys, and this file writes it for the seed\n" +
		"      # services, which start before any deployer exists.\n" +
		"      QITS_DOMAIN: " + domain
}

func domainTokensSeedTLSVolumes(secretName string) string {
	return "\n" +
		"  # THE PLATFORM CA'S STORE (qits-3273): the deployer's own name for\n" +
		"  # qits-certificates' `private:ca`, so its seed deploy opens the same CA.\n" +
		"  " + CAVolume + ":\n" +
		"    name: " + CAVolume + "\n" +
		"  # WHAT qits-certificates SERVES, as two files the seed registry reads. The\n" +
		"  # `seed-tls` phase creates it owned by 1001, the services' user.\n" +
		"  " + SeedTLSVolume + ":\n" +
		"    name: " + SeedTLSVolume + "\n" +
		"secrets:\n" +
		"  " + secretName + ":\n" +
		"    external: true"
}

// domainTokensRegistryTLSPorts is the seed registry's 443. Host mode: the task holds the port, so
// it is free the moment the seed deploy of the registry removes this twin. DNS-01 needs no port 80.
const domainTokensRegistryTLSPorts = "\n" +
	"    # 443 FOR registry.qits.<domain> (qits-3273): the host's docker daemon pushes\n" +
	"    # here by name before any edge or tunnel exists.\n" +
	"    ports:\n" +
	"      - target: 443\n" +
	"        published: 443\n" +
	"        protocol: tcp\n" +
	"        mode: host"

// domainTokensAcmeAdditionalNames is the extra SANs, as one env line or as nothing. The
// certificate qits-certificates derives is a wildcard set; this key carries a name of some other
// shape, and on an ordinary platform there is none.
//
// names are already checked and joined with commas, or empty for the ordinary platform.
func domainTokensAcmeAdditionalNames(names string) string {
	if names == "" {
		return ""
	}
	return "\n      QITS_CERTIFICATES_ACME_ADDITIONAL_NAMES: " + names
}

func domainTokensCertificatesAcme(mode, email, secretName, additionalNames string) string {
	return "\n" +
		"      # THE WRITER FROM ITS FIRST START (qits-3273): it serves the temporary\n" +
		"      # platform-CA certificate at once and orders the real one over DNS-01.\n" +
		"      QITS_CERTIFICATES_ACME_WRITER: \"true\"\n" +
		"      QITS_CERTIFICATES_ACME_MODE: " + mode + "\n" +
		"      QITS_CERTIFICATES_ACME_EMAIL: " + email + "\n" +
		"      # HETZNER DIRECTLY, with the operator's token: qits-egress is deployed\n" +
		"      # only by the train, which needs this certificate. The deployed service\n" +
		"      # has no token file and calls through qits-egress, its default.\n" +
		"      QITS_CERTIFICATES_ACME_HETZNER_API_URL: https://api.hetzner.cloud/v1/\n" +
		"      QITS_CERTIFICATES_ACME_HETZNER_TOKEN_FILE: /run/secrets/qits-dns-hetzner-token\n" +
		"      # WHAT IT SERVES, written for the seed registry. No deployment sets it.\n" +
		"      QITS_CERTIFICATES_ACME_EXPORT_DIR: " + domainTokensExportDir +
		domainTokensAcmeAdditionalNames(additionalNames) + "\n" +
		"    volumes:\n" +
		"      - " + CAVolume + ":/work/ca\n" +
		"      - " + SeedTLSVolume + ":" + domainTokensExportDir + "\n" +
		"    secrets:\n" +
		"      - source: " + secretName + "\n" +
		"        target: qits-dns-hetzner-token"
}

// domainTokensRegistryTLS is the seed registry's certificate settings. The volume they name is
// mounted by domainTokensRegistryTLSVolume: the registry's block holds a data volume as well
// (qits-3560), so the template owns the volumes: key.
func domainTokensRegistryTLS(domain string) string {
	return "\n" +
		"      # DIRECT INGRESS ON 443 (qits-3273), from what qits-certificates serves:\n" +
		"      # the temporary platform-CA certificate first, the real one later. The\n" +
		"      # registry starts from these files and then fetches each newer\n" +
		"      # certificate from qits-certificates itself.\n" +
		"      QITS_TLS_CERT_FILE: " + domainTokensRegistryTLSDir + "/current/tls.crt\n" +
		"      QITS_TLS_KEY_FILE: " + domainTokensRegistryTLSDir + "/current/tls.key\n" +
		"      QITS_SERVED_HOSTS: registry.qits." + domain
}

// domainTokensRegistryTLSVolume is the seed TLS volume, as one more entry of the seed registry's
// volumes:. Read-only.
const domainTokensRegistryTLSVolume = "\n" +
	"      - " + SeedTLSVolume + ":" + domainTokensRegistryTLSDir + ":ro"

// HetznerTokenRefusal is why a swarm-secret-only configuration is refused, and "" when this run
// can hand the deployed edge a token. QITS_DNS_HETZNER_SECRET names a secret this program can
// create and the SEED edge can mount; nothing deployed can. Since qits-2618 the deployed edge holds
// no token and calls Hetzner through qits-egress, whose route secret QITS_EGRESS_SECRET_HETZNER_DNS
// is a settings row — env, no swarm secrets — so the token has to be a value the CLI can write
// there, and a run that holds only a secret name has nothing to hand over.
//
// Refused at preflight rather than discovered at the cutover. The seed edge serves TLS from the
// mounted secret for the whole boot; the failure arrives an hour later, as a deployed edge on the
// self-signed placeholder logging NoSuchFileException once a minute, which is what happened on
// 2026-09-05. The option stays because the secret is the direction; the deployer's gap is what
// blocks it.
func HetznerTokenRefusal(acmeEnabled bool, token, secret string) string {
	haveToken := strings.TrimSpace(token) != ""
	haveSecret := strings.TrimSpace(secret) != ""
	if !acmeEnabled || haveToken || !haveSecret {
		return ""
	}
	return "QITS_DNS_HETZNER_SECRET names a swarm secret and QITS_DNS_HETZNER_TOKEN is unset, " +
		"so this run cannot write qits-egress's setting QITS_EGRESS_SECRET_HETZNER_DNS, " +
		"which the DEPLOYED edge's DNS-01 goes through: settings carry env and no swarm " +
		"secrets, so the deployed edge would fail every certificate order and record " +
		"write. Set QITS_DNS_HETZNER_TOKEN to the token's value and rerun; the seed edge " +
		"keeps using the secret either way."
}

// SecretName is the swarm secret a Hetzner token is kept in: qits-dns-hetzner-token- and the first
// six bytes of its SHA-256 in hex, or qits-dns-hetzner-token-missing for no token.
func SecretName(token string) string {
	if strings.TrimSpace(token) == "" {
		return "qits-dns-hetzner-token-missing"
	}
	digest := sha256.Sum256([]byte(token))
	return "qits-dns-hetzner-token-" + hex.EncodeToString(digest[:6])
}
