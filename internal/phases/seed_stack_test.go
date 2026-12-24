//go:build port_seed

package phases

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// seedPreGithostCheckout is a boot whose sources hold the Go git host's deployments.yml, which
// tokens reads the seed git host's storage from (qits-3155). Java: withGithostCheckout.
func seedPreGithostCheckout(t *testing.T, b *Boot) *Boot {
	t.Helper()
	b.State.SrcDir = filepath.Join(t.TempDir(), "src")
	file := filepath.Join(b.State.RepoDir(model.Githost), platform.GithostDeclarationPath)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("host: githost\n"+
		"resources: postgresql:db, postgresql:eventstream:qits_githost_go_eventstream,"+
		" idp:client\nvolumes: private:data:/data\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// And no go.mod, which is where a boot reads this one.
	names, err := platform.NewSourceNames("qits.qits-dev.eu")
	if err != nil {
		t.Fatal(err)
	}
	b.nameSources(names)
	return b
}

// seedPreTokens is tokens() of a boot on these settings, over the estate fixture and the git
// host's declaration.
func seedPreTokens(t *testing.T, env map[string]string, prepare func(b *Boot)) *platform.TokenValues {
	t.Helper()
	b := testBoot(t, env, nil, nil)
	b.deriveEstateFrom(seedPreFixture())
	if prepare != nil {
		prepare(b)
	}
	values, err := newSeedPhases(seedPreGithostCheckout(t, b)).tokens(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return values
}

func seedPreEntry(t *testing.T, values *platform.TokenValues, key, want string) {
	t.Helper()
	if got, ok := values.Get(key); !ok || got != want {
		t.Errorf("%s = %q (%v), want %q", key, got, ok, want)
	}
}

func seedPreNoKeys(t *testing.T, values *platform.TokenValues, keys ...string) {
	t.Helper()
	for _, key := range keys {
		if _, ok := values.Get(key); ok {
			t.Errorf("%s is a token", key)
		}
	}
}

// theSeedGitHostTakesItsStorageFromItsDeclaration: the seed git host is started on the storage its
// own deployments.yml names (qits-3155).
func TestSeedPhasesTheSeedGitHostTakesItsStorageFromItsDeclaration(t *testing.T) {
	values := seedPreTokens(t, map[string]string{"QITS_ENV_NAME": "prod", "QITS_DOMAIN": "qits-dev.eu",
		"QITS_PUBLIC_IP": "203.0.113.7"}, nil)
	seedPreEntry(t, values, "GITHOST_DATABASE", "qits_githost_goservice")
	seedPreEntry(t, values, "GITHOST_EVENTSTREAM_DATABASE", "qits_githost_go_eventstream")
	seedPreEntry(t, values, "GITHOST_VOLUME", "qits-githost-goservice-data")
	seedPreEntry(t, values, "GITHOST_DATA_PATH", "/data")
}

// theCertificatesSecretIsRecordedByApplicationAndReadByApplication: ONE VALUE, TWO SPELLINGS, AND
// THE PAIR IS THE WHOLE CREDENTIAL. The idp-clients phase records a secret under the APPLICATION —
// qits-certificates, which is the key qits-deployments' pd_resource registry uses — and the
// generated files read it under the same name, because a placeholder cannot be spelled with an
// environment name the template does not know yet. A pair that drifted apart is an idp holding a
// secret that nothing on this platform presents. qits-certificates holds the seed client the
// retired edge held (qits-3273).
func TestSeedPhasesTheCertificatesSecretIsRecordedByApplicationAndReadByApplication(t *testing.T) {
	values := seedPreTokens(t, map[string]string{"QITS_ENV_NAME": "prod", "QITS_DOMAIN": "qits-dev.eu",
		"QITS_PUBLIC_IP": "203.0.113.7"}, func(b *Boot) {
		b.State.ServiceClientSecrets[model.Application(model.Certificates)] = "s3cr3t"
	})
	seedPreEntry(t, values, "IDP_CLIENT_SECRET_CERTIFICATES_GOSERVICE", "s3cr3t")
	// And the id beside it is the WIRE ALIAS, which the model already answers: there is no
	// second token for it, because a second spelling could not follow a plane change.
	seedPreEntry(t, values, "ALIAS_CERTIFICATES_GOSERVICE", "prod-qits-certificates-goservice")
	// AND NO BROWSER NAME TRAVELS WITH IT ANY MORE. Six tokens did — the door, the login host,
	// the return-host allow-list, the cookie domain, the rp id and the ceremony's origins — and
	// they were the fan-out itself: six readings of the ONE domain this run is told, rendered
	// into two files where each could go stale on its own. Two did, and sign-in broke. The
	// domain is rendered once, for qits-deployments, which propagates it as QITS_DOMAIN.
	seedPreNoKeys(t, values, "WEBAUTHN_RP_ID", "WEBAUTHN_ORIGINS", "PUBLIC_ORIGIN", "IDP_ORIGIN",
		"BROWSER_HOSTS", "SESSION_COOKIE_DOMAIN")
}

// aDomainPlatformStatesItsDomainOnceForTheDeployerToPropagate: A DOMAIN PLATFORM RENDERS ITS DOMAIN
// ONCE, AND AS THE BARE DOMAIN. Every browser name this platform serves is derived from it, and the
// derivation belongs to the service that serves the name, not to this run. This is what the
// sign-in break bought: nothing composed separately can drift when there is only one value.
func TestSeedPhasesADomainPlatformStatesItsDomainOnceForTheDeployerToPropagate(t *testing.T) {
	values := seedPreTokens(t, map[string]string{"QITS_ENV_NAME": "dev", "QITS_DOMAIN": "qits-dev.eu",
		"QITS_PUBLIC_IP": "203.0.113.7"}, nil)
	// The BARE domain. Not a door, not an origin, not an authority with a port: the
	// derivations are the consuming services' and each needs the unqualified value. The
	// deployer's own copy is a settings row now (DeploymentSettings), not a stack token.
	if got, _ := values.Get("SEED_DOMAIN"); !strings.Contains(got, "QITS_DOMAIN: qits-dev.eu") {
		t.Errorf("SEED_DOMAIN = %q", got)
	}
	seedPreNoKeys(t, values, "DEPLOYMENTS_DOMAIN_ARGS")
	// And no composed spelling beside it.
	seedPreNoKeys(t, values, "WEBAUTHN_RP_ID", "WEBAUTHN_ORIGINS", "PUBLIC_ORIGIN", "IDP_ORIGIN",
		"BROWSER_HOSTS", "SESSION_COOKIE_DOMAIN")
}

// aPublicBootstrapEdgeStillGivesTheSeedRegistryItsTlsPort: THE SEED REGISTRY HOLDS 443 WHATEVER
// MODE THE BOOTSTRAP INGRESS IS IN (qits-3273): every push goes to registry.qits.<domain>, which
// arrives on this host's 443, so the seed qits-artifacts answers there from its first start. A
// public ingress gives 443 up in registry-tls-handoff and keeps the progress page on 80.
func TestSeedPhasesAPublicBootstrapEdgeStillGivesTheSeedRegistryItsTlsPort(t *testing.T) {
	values := seedPreTokens(t, map[string]string{"QITS_DOMAIN": "wohlben.eu", "QITS_PUBLIC_IP": "203.0.113.7",
		"QITS_BOOTSTRAP_INGRESS_PUBLIC": "true"}, nil)
	ports, _ := values.Get("REGISTRY_TLS_PORTS")
	for _, has := range []string{"published: 443", "target: 443", "mode: host"} {
		if !strings.Contains(ports, has) {
			t.Errorf("REGISTRY_TLS_PORTS %q lacks %q", ports, has)
		}
	}
	seedPreNoKeys(t, values, "EDGE_SEED_TLS_PORTS", "EDGE_TLS")
}

// --- the docker config.json helper ----------------------------------------------------------------

// The docker CLI's own file: four fixed keys around one base64 of <id>:<secret>, which is the same
// document `docker login` writes. The registry host is the KEY inside it — docker matches the
// credential by the name it is dialling — so a file keyed by anything but the vhost a puller
// actually dials is a credential never offered. seedDockerConfigJSON and seedDockerAuth are shared
// with PipelinePhases' own push and pull config.json writes; there is no seed-only caller of them
// any more since the three seed pullers' own config volumes were retired (qits-2266).
//
// The base system panels pull an image the MIRROR holds, so their file names two hosts. docker
// matches a credential by the host it is dialling and by nothing else, so a file keyed only by the
// registry would be an anonymous glances pull — which the edge has refused since 2026-08-14. One
// client and one secret behind both entries: it is the same identity at the same door.
func TestSeedPhasesDockerConfigJSON(t *testing.T) {
	cases := []struct {
		name, client string
		hosts        []string
	}{
		{"aPullersConfigJsonIsWhatDockerLoginWouldHaveWritten", "qits-deployments",
			[]string{"registry.qits.qits-dev.eu"}},
		{"theSystemConsolesConfigJsonNamesTheRegistryAndTheMirror", "qits-system",
			[]string{"registry.qits.qits-dev.eu", "mirror.qits.qits-dev.eu"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			json := seedDockerConfigJSON(c.hosts, c.client, "s3cr3t")
			auth := base64.StdEncoding.EncodeToString([]byte(c.client + ":s3cr3t"))
			entries := make([]string, len(c.hosts))
			for i, host := range c.hosts {
				entries[i] = `"` + host + `":{"auth":"` + auth + `"}`
			}
			if want := `{"auths":{` + strings.Join(entries, ",") + "}}\n"; json != want {
				t.Errorf("got %q, want %q", json, want)
			}
			// The raw secret is not in the file: what travels is the base64, which is an encoding
			// and not protection — and that is exactly why the write masks both.
			if strings.Contains(json, "s3cr3t") {
				t.Error("the secret is in the file")
			}
		})
	}
}

// theSeedTlsVolumeIsGivenToTheServicesUser: THE SEED TLS VOLUME BELONGS TO THE SERVICES' USER
// (qits-3273): qits-certificates runs as 1001 and writes the served certificate there, and a fresh
// named volume is root's.
func TestSeedPhasesTheSeedTlsVolumeIsGivenToTheServicesUser(t *testing.T) {
	runner := proctest.NewScripted(func([]string) proc.ProcessResult { return proctest.OK() })
	b := testBoot(t, map[string]string{"QITS_DOMAIN": "wohlben.eu"}, runner, nil)
	if err := newSeedPhases(b).seedTlsVolume().Action(context.Background(), &recorder{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(SeedSeedTlsScript, "chown 1001:0 /tls") {
		t.Error(SeedSeedTlsScript)
	}
	found := false
	for _, argv := range runner.Argv {
		if seedContains(argv, "qits-certificates-seed-tls:/tls") && seedContains(argv, SeedSeedTlsScript) {
			found = true
		}
	}
	if !found {
		t.Errorf("no run of the script on the volume in %v", runner.Lines())
	}
}
