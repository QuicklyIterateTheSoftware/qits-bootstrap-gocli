package platform

import (
	"strings"
	"testing"
)

// The seed TLS contract, on the seed stack and in the deployed settings (qits-3273): the SEED
// qits-certificates alone talks to Hetzner directly, with the swarm secret, for the first
// certificate, and writes what it serves for the seed registry; the deployed one holds no token
// and calls through qits-egress, whose route secret is the deployer setting this run writes
// (DomainTokensTest).

const c1HetznerToken = "hetzner-token-value"

func c1DomainTokens() *TokenValues {
	return DomainTokensOf("wohlben.dev", "staging", "hostmaster@wohlben.dev", c1HetznerToken, "", nil,
		"198.51.100.4")
}

func c1Get(t *testing.T, values *TokenValues, key string) string {
	t.Helper()
	value, ok := values.Get(key)
	if !ok {
		t.Fatalf("no %s", key)
	}
	return value
}

func c1MustSettings(t *testing.T, in DeploymentInputs) []Setting {
	t.Helper()
	settings, err := DeploymentSettingsOf(in)
	if err != nil {
		t.Fatal(err)
	}
	return settings
}

// The token is qits-egress's route secret, as a VALUE, and the edge has none (qits-2618). The edge
// sends its Hetzner calls to qits-egress's hetzner route with its own bearer; qits-egress injects
// QITS_EGRESS_SECRET_HETZNER_DNS. The deployer mounts no swarm secrets, so it is the value form,
// and masked.
func TestDomainTokensTheTokenIsQitsEgressesRouteSecretAndTheEdgeHasNone(t *testing.T) {
	settings := c1MustSettings(t, DeploymentInputs{"prod", "wohlben.dev", 8080, true, "staging",
		"hostmaster@wohlben.dev", c1HetznerToken, "198.51.100.4", nil, "pg", "push", "sealing-key-secret",
		SourceNames{"qits.wohlben.dev"}})

	var holding []Setting
	for _, setting := range settings {
		if setting.Value == c1HetznerToken {
			holding = append(holding, setting)
		}
		if strings.HasPrefix(setting.Key, "QITS_EDGE_ACME_HETZNER_TOKEN") {
			t.Errorf("an edge token row: %v", setting)
		}
	}
	if len(holding) != 1 || holding[0].Application != "qits-egress-goservice" ||
		holding[0].Key != "QITS_EGRESS_SECRET_HETZNER_DNS" || !holding[0].Secret {
		t.Errorf("the rows holding the token: %+v", holding)
	}
}

// qits-dns is told the node address (qits-2293, qits-3256): it writes node.<domain> with it. A
// plain row, because an address is no secret. No edge is.
func TestDomainTokensQitsDnsIsToldTheNodeAddress(t *testing.T) {
	settings := c1MustSettings(t, DeploymentInputs{"prod", "wohlben.dev", 8080, true, "production",
		"hostmaster@wohlben.dev", c1HetznerToken, "198.51.100.4", nil, "pg", "push", "sealing-key-secret",
		SourceNames{"qits.wohlben.dev"}})
	var rows []Setting
	for _, setting := range settings {
		if setting.Key == "QITS_EDGE_DNS_NODE_ADDRESS" {
			rows = append(rows, setting)
		}
	}
	if len(rows) != 1 || rows[0].Application != "qits-dns" || rows[0].Value != "198.51.100.4" || rows[0].Secret {
		t.Errorf("the node address rows: %+v", rows)
	}
}

// The seed qits-certificates is the writer and talks to Hetzner directly (qits-3273): the swarm
// secret, the file form, and the API URL pointed at Hetzner rather than at the egress gateway —
// qits-egress is deployed by the train, which needs this certificate. It writes what it serves to
// the seed TLS volume, and keeps its CA on the deployer's own volume name.
func TestDomainTokensTheSeedCertificatesServiceIsTheWriterAndTalksToHetznerDirectly(t *testing.T) {
	tokens := c1DomainTokens()
	c1Contains(t, "CERTIFICATES_ACME", c1Get(t, tokens, "CERTIFICATES_ACME"),
		"\n      QITS_CERTIFICATES_ACME_WRITER: \"true\"\n",
		"\n      QITS_CERTIFICATES_ACME_MODE: staging\n",
		"\n      QITS_CERTIFICATES_ACME_EMAIL: hostmaster@wohlben.dev\n",
		"\n      QITS_CERTIFICATES_ACME_HETZNER_API_URL: https://api.hetzner.cloud/v1/\n",
		"QITS_CERTIFICATES_ACME_HETZNER_TOKEN_FILE: /run/secrets/qits-dns-hetzner-token",
		"QITS_CERTIFICATES_ACME_EXPORT_DIR: /work/seed-tls",
		"target: qits-dns-hetzner-token",
		"- qits-certificates-ca:/work/ca\n",
		"- qits-certificates-seed-tls:/work/seed-tls\n")
	c1Contains(t, "SEED_TLS_VOLUMES", c1Get(t, tokens, "SEED_TLS_VOLUMES"), "qits-certificates-ca:",
		"qits-certificates-seed-tls:", "external: true")
	// And it never carries the value: a stack file is not the place for one.
	c1NotContains(t, "the values", strings.Join(tokens.Values(), "\n"), c1HetznerToken)
}

// The seed registry serves 443 itself, from what qits-certificates writes (qits-3273): read-only,
// on the host's 443, for its one name.
func TestDomainTokensTheSeedRegistryServesTheExportedCertificateOn443(t *testing.T) {
	tokens := c1DomainTokens()
	c1Contains(t, "REGISTRY_TLS", c1Get(t, tokens, "REGISTRY_TLS"),
		"QITS_TLS_CERT_FILE: /run/qits/seed-tls/current/tls.crt",
		"QITS_TLS_KEY_FILE: /run/qits/seed-tls/current/tls.key",
		"QITS_SERVED_HOSTS: registry.qits.wohlben.dev")
	// The mount is one more entry of the registry's own volumes (qits-3560).
	if got := c1Get(t, tokens, "REGISTRY_TLS_VOLUME"); got != "\n      - qits-certificates-seed-tls:/run/qits/seed-tls:ro" {
		t.Errorf("REGISTRY_TLS_VOLUME = %q", got)
	}
	c1Contains(t, "REGISTRY_TLS_PORTS", c1Get(t, tokens, "REGISTRY_TLS_PORTS"), "target: 443",
		"published: 443", "mode: host")
	for _, key := range []string{"EDGE_TLS", "EDGE_SEED_TLS_PORTS", "LETSENCRYPT_VOLUME"} {
		if _, ok := tokens.Get(key); ok {
			t.Errorf("a retired key %s", key)
		}
	}
}

// A secret name alone is refused at preflight, as before qits-2618. The seed edge can mount it,
// but qits-egress's setting — which the deployed edge's DNS-01 goes through — needs the value, and
// a swarm secret's value never leaves the swarm.
func TestDomainTokensASwarmSecretWithNoTokenValueIsRefused(t *testing.T) {
	c1Contains(t, "refusal", HetznerTokenRefusal(true, "", "qits-dns-hetzner-token-abc"),
		"Set QITS_DNS_HETZNER_TOKEN", "QITS_EGRESS_SECRET_HETZNER_DNS", "no swarm secrets")
	if HetznerTokenRefusal(true, "  ", "some-secret") == "" {
		t.Error("a blank token with a secret is not refused")
	}
}

// Everything else is allowed: a token given, or issuance off.
func TestDomainTokensARunThatCanHandOverATokenIsNotRefused(t *testing.T) {
	for _, c := range []struct {
		name          string
		acme          bool
		token, secret string
	}{
		// The ordinary domain platform: a token, with or without a secret name beside it.
		{"a token and a secret", true, c1HetznerToken, "some-secret"},
		{"a token", true, c1HetznerToken, ""},
		// QITS_ACME_MODE=off: the edge keeps the placeholder on purpose.
		{"issuance off", false, "", "some-secret"},
		// Neither configured is a different failure: dns-records names the missing token.
		{"neither", true, "", ""},
	} {
		if refusal := HetznerTokenRefusal(c.acme, c.token, c.secret); refusal != "" {
			t.Errorf("%s: refused: %s", c.name, refusal)
		}
	}
}

// THE DOMAIN IS STATED ONCE, whatever issuance is doing. qits-certificates derives the names it
// orders from QITS_DOMAIN, so no TLS fragment spells a domain of its own.
func TestDomainTokensTheDomainIsStatedOnceEvenWithIssuanceOff(t *testing.T) {
	off := DomainTokensOf("wohlben.dev", "off", "hostmaster@wohlben.dev", c1HetznerToken, "", nil, FixtureAddress)
	c1Contains(t, "SEED_DOMAIN", c1Get(t, off, "SEED_DOMAIN"), "QITS_DOMAIN: wohlben.dev")
	acme := c1Get(t, off, "CERTIFICATES_ACME")
	c1Contains(t, "CERTIFICATES_ACME", acme, "QITS_CERTIFICATES_ACME_MODE: off")
	c1NotContains(t, "CERTIFICATES_ACME", acme, "ACME_DOMAIN")
}

// ONE VARIABLE, TWO WRITERS, and this file is the second one. qits-deployments writes QITS_DOMAIN
// into every container it deploys — but the seed stack is the half where it is not the deployer,
// this program is, so the bootstrap states it to the services it starts itself. The deployer's own
// successor reads it from its settings row, because nothing propagates to the propagator; the
// stack-file tokens carry no deployer fragment any more.
func TestDomainTokensTheDomainIsWrittenForTheSeedServicesAndNoExtrasFragmentRemains(t *testing.T) {
	tokens := c1DomainTokens()
	c1Contains(t, "SEED_DOMAIN", c1Get(t, tokens, "SEED_DOMAIN"), "QITS_DOMAIN: wohlben.dev")
	for _, key := range []string{"DEPLOYMENTS_DOMAIN_ARGS", "EDGE_TLS_ARGS", "EDGE_TLS_NOTE"} {
		if _, ok := tokens.Get(key); ok {
			t.Errorf("a retired key %s", key)
		}
	}
}

// The secret name is the token's digest, so a new token is a new secret and the same token the
// same one; no token is the name that says so. (No Java case; it pins SecretName's two arms.)
func TestDomainTokensTheSecretNameIsTheTokensDigest(t *testing.T) {
	if got := SecretName(""); got != "qits-dns-hetzner-token-missing" {
		t.Errorf("SecretName(\"\") = %s", got)
	}
	// SHA-256("abc") starts ba7816bf8f01.
	if got := SecretName("abc"); got != "qits-dns-hetzner-token-ba7816bf8f01" {
		t.Errorf("SecretName(abc) = %s", got)
	}
	c1Contains(t, "CERTIFICATES_HOST", c1Get(t, c1DomainTokens(), "CERTIFICATES_HOST"), "certificates.qits.wohlben.dev")
}
