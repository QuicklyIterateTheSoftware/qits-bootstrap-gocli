package platform

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// What the bootstrap writes into the deployer's settings store, and what it must never write
// anywhere else (qits-765): DeploymentSettingsGuardTest. It replaced the guard over the generated
// extras file, which is gone with qits-configuration: the deployer takes every deployment's
// environment from its pd_setting rows, and DeploymentSettings is the bootstrap's whole
// contribution to them.
//
// The list is asserted EXACTLY. A key the run stops writing is a deployed service that loses a
// per-installation value at its next deployment — the edge its certificate, postgres its password
// — and a key that creeps in is a value the image should ship as a default instead.

func c1Inputs(port int, extraSans []string, hetznerToken string) DeploymentInputs {
	return DeploymentInputs{"prod", "qits-dev.eu", port, true, "production",
		"hostmaster@qits-dev.eu", hetznerToken, "203.0.113.7", extraSans, "pg-superuser-secret",
		"push-token-secret", "sealing-key-secret", SourceNames{"qits.qits-dev.eu"}}
}

func c1Keys(settings []Setting) []string {
	keys := make([]string, 0, len(settings))
	for _, s := range settings {
		keys = append(keys, s.Application+" "+s.Key)
	}
	return keys
}

func c1Value(t *testing.T, settings []Setting, application, key string) string {
	t.Helper()
	for _, s := range settings {
		if s.Application == application && s.Key == key {
			return s.Value
		}
	}
	t.Fatalf("no %s %s", application, key)
	return ""
}

func TestDeploymentSettingsCoverEveryPerInstallationKeyAndNothingElse(t *testing.T) {
	settings := c1MustSettings(t, c1Inputs(8080, nil, "hetzner-secret"))

	// qits-certificates orders, as the writer from the start, and no edge is deployed at all
	// (qits-3273), so no edge row is written.
	want := []string{
		"qits-deployments-goservice QITS_DOMAIN",
		"qits-deployments-goservice QITS_PLATFORM_DEPLOYMENTS_POSTGRES_ADMIN_PASSWORD",
		"qits-deployments-goservice QITS_PLATFORM_DEPLOYMENTS_REGISTRY_AUTH",
		"qits-certificates-goservice QITS_CERTIFICATES_ACME_WRITER",
		"qits-certificates-goservice QITS_CERTIFICATES_ACME_MODE",
		"qits-certificates-goservice QITS_CERTIFICATES_ACME_EMAIL",
		// The Hetzner token is qits-egress's route secret since qits-2618; the deployed
		// qits-certificates and qits-dns call through it and hold none.
		"qits-egress-goservice QITS_EGRESS_SECRET_HETZNER_DNS",
		// qits-dns's node address (qits-3256): it writes node.<domain>.
		"qits-dns QITS_EDGE_DNS_NODE_ADDRESS",
		// qits-dns writes the zone (qits-3256, D6).
		"qits-dns QITS_DNS_ZONE_MODE",
		// No qits-ci row: qits-ci left the seed (qits-4058).
		// The Go registry copies nothing from the Java one (qits-3560).
		"qits-artifacts-goservice QITS_ARTIFACTS_JAVA_ORIGIN",
		"qits-githost-goservice QITS_REPOSITORIES_GIT_PUSH_TOKEN",
		// The Go qits-projects owns its work and names its events plainly (qits-3398).
		"qits-projects-goservice QITS_PROJECTS_DESKS_OWNED",
		"qits-projects-goservice QITS_PROJECTS_DISPATCH_OWNED",
		"qits-projects-goservice QITS_EVENTSTREAM_NAME_PREFIX",
		// qits-release's step start wait (qits-4061). No event-name prefix.
		"qits-release QITS_RELEASE_STEP_START_TIMEOUT",
		// The deployer by its alias, which the seed one answers too (qits-4841).
		"qits-release QITS_RELEASE_DEPLOYMENTS_URL",
		// The key qits-release seals the Android signing key with (qits-2397).
		"qits-release QITS_RELEASE_SEALING_KEY",
	}
	if got := c1Keys(settings); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("the settings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestDeploymentSettingsTheValuesAreThisRunsAndOneSecretIsOneValue(t *testing.T) {
	settings := c1MustSettings(t, c1Inputs(8080, nil, "hetzner-secret"))

	for _, c := range []struct{ application, key, want string }{
		{"qits-deployments-goservice", "QITS_DOMAIN", "qits-dev.eu"},
		{"qits-deployments-goservice", "QITS_PLATFORM_DEPLOYMENTS_REGISTRY_AUTH", "true"},
		{"qits-certificates-goservice", "QITS_CERTIFICATES_ACME_EMAIL", "hostmaster@qits-dev.eu"},
		// The admin password the deployer provisions with IS the superuser's postgres password.
		{"qits-deployments-goservice", "QITS_PLATFORM_DEPLOYMENTS_POSTGRES_ADMIN_PASSWORD", "pg-superuser-secret"},
		// One push token, checked by the git host. The Go qits-projects presents none.
		{"qits-githost-goservice", "QITS_REPOSITORIES_GIT_PUSH_TOKEN", "push-token-secret"},
		// The Go qits-projects owns the desks and the dispatch, and its events carry no prefix:
		// one space, which it trims to nothing (qits-3398).
		{"qits-projects-goservice", "QITS_PROJECTS_DESKS_OWNED", "true"},
		{"qits-projects-goservice", "QITS_PROJECTS_DISPATCH_OWNED", "true"},
		{"qits-projects-goservice", "QITS_EVENTSTREAM_NAME_PREFIX", " "},
		{"qits-egress-goservice", "QITS_EGRESS_SECRET_HETZNER_DNS", "hetzner-secret"},
		{"qits-release", "QITS_RELEASE_DEPLOYMENTS_URL", "http://prod-qits-deployments-goservice:8080"},
		{"qits-release", "QITS_RELEASE_STEP_START_TIMEOUT", "1800s"},
	} {
		if got := c1Value(t, settings, c.application, c.key); got != c.want {
			t.Errorf("%s %s = %q, want %q", c.application, c.key, got, c.want)
		}
	}
	// No row for the postgres server: the deployer injects its admin password (qits-4323).
	for _, s := range settings {
		if strings.HasPrefix(s.Application, "qits-oci-postgresql") {
			t.Errorf("a postgres row: %v", s)
		}
	}
}

func TestDeploymentSettingsEveryCredentialIsMaskedByTheDeployerAndNeverPrinted(t *testing.T) {
	settings := c1MustSettings(t, c1Inputs(8080, nil, "hetzner-secret"))

	var secrets []string
	for _, s := range settings {
		if s.Secret {
			secrets = append(secrets, s.Application+" "+s.Key)
		}
	}
	sort.Strings(secrets)
	want := []string{
		"qits-deployments-goservice QITS_PLATFORM_DEPLOYMENTS_POSTGRES_ADMIN_PASSWORD",
		"qits-egress-goservice QITS_EGRESS_SECRET_HETZNER_DNS",
		"qits-githost-goservice QITS_REPOSITORIES_GIT_PUSH_TOKEN",
		"qits-release QITS_RELEASE_SEALING_KEY",
	}
	if strings.Join(secrets, ",") != strings.Join(want, ",") {
		t.Errorf("the secrets %v, want %v", secrets, want)
	}
	// A blank value names nothing to hide; the one blank, the event prefix, is no credential.
	for _, s := range settings {
		if strings.TrimSpace(s.Value) != "" && strings.Contains(s.String(), s.Value) {
			t.Errorf("%s prints its value", s.Key)
		}
		if strings.TrimSpace(s.Value) != "" && strings.Contains(fmt.Sprint(s), s.Value) {
			t.Errorf("%s prints its value through fmt", s.Key)
		}
	}
}

// Only what applies. The port is stated only when it differs from the images' default; the DNS
// token and the node address beside it only when there is a token; the extra certificate names
// only when there are any. QITS_ARTIFACTS_REGISTRY_HOST is retired and is never written at all,
// whatever the port: the deployer derives its registry host from QITS_DOMAIN now.
func TestDeploymentSettingsASettingARunHasNothingToSayAboutIsLeftUnwritten(t *testing.T) {
	plain := strings.Join(c1Keys(c1MustSettings(t, c1Inputs(8080, nil, ""))), "\n") + "\n"
	c1NotContains(t, "plain", plain, "qits-deployments-goservice QITS_PORT\n",
		"qits-deployments-goservice QITS_ARTIFACTS_REGISTRY_HOST\n", "qits-ci QITS_ARTIFACTS_REGISTRY_HOST\n",
		"qits-egress-goservice QITS_EGRESS_SECRET_HETZNER_DNS\n", "qits-dns QITS_EDGE_DNS_NODE_ADDRESS\n",
		"qits-certificates-goservice QITS_CERTIFICATES_ACME_ADDITIONAL_NAMES\n")

	moved := c1MustSettings(t, c1Inputs(9090, []string{"status.support.qits-dev.eu"}, "hetzner-secret"))
	if got := c1Value(t, moved, "qits-deployments-goservice", "QITS_PORT"); got != "9090" {
		t.Errorf("QITS_PORT = %s", got)
	}
	c1NotContains(t, "moved", strings.Join(c1Keys(moved), "\n")+"\n",
		"qits-deployments-goservice QITS_ARTIFACTS_REGISTRY_HOST\n", "qits-ci QITS_ARTIFACTS_REGISTRY_HOST\n")
	// qits-certificates gets the extra names (qits-3273), and none when there are none; qits-dns
	// gets the node address only with the token.
	if got := c1Value(t, moved, "qits-certificates-goservice", "QITS_CERTIFICATES_ACME_ADDITIONAL_NAMES"); got != "status.support.qits-dev.eu" {
		t.Errorf("the additional names = %s", got)
	}
	if got := c1Value(t, moved, "qits-dns", "QITS_EDGE_DNS_NODE_ADDRESS"); got != "203.0.113.7" {
		t.Errorf("the node address = %s", got)
	}
}

// qits-dns writes the zone (qits-3256, D6) on every boot, ACME or not, token or not. No edge row is
// written, because no edge is deployed (qits-3273).
func TestDeploymentSettingsQitsDnsWritesTheZoneAndNoEdgeRowIsWritten(t *testing.T) {
	for _, in := range []DeploymentInputs{
		c1Inputs(8080, nil, "hetzner-secret"),
		c1Inputs(8080, nil, ""),
		{"prod", "qits-dev.eu", 8080, false, "off", "hostmaster@qits-dev.eu", "", "203.0.113.7", nil, "pg",
			"push", "sealing-key-secret", SourceNames{"qits.qits-dev.eu"}},
	} {
		settings := c1MustSettings(t, in)
		if got := c1Value(t, settings, "qits-dns", "QITS_DNS_ZONE_MODE"); got != "write" {
			t.Errorf("QITS_DNS_ZONE_MODE = %s", got)
		}
		for _, s := range settings {
			if s.Application == "qits-edge" {
				t.Errorf("an edge row: %v", s)
			}
		}
	}
}

// qits-certificates is told its mode on every boot, because its own default is staging; ACME off is
// mode off. And it is the writer from the first deploy on (qits-3273): the seed stack starts it as
// the writer, so its seed deploy has to keep it one.
func TestDeploymentSettingsQitsCertificatesGetsItsModeAndIsTheWriterFromTheStart(t *testing.T) {
	for _, mode := range []string{"production", "staging", "off"} {
		settings := c1MustSettings(t, DeploymentInputs{"prod", "qits-dev.eu", 8080, mode != "off", mode,
			"hostmaster@qits-dev.eu", "token", "203.0.113.7", nil, "pg", "push", "sealing-key-secret",
			SourceNames{"qits.qits-dev.eu"}})
		if got := c1Value(t, settings, "qits-certificates-goservice", "QITS_CERTIFICATES_ACME_MODE"); got != mode {
			t.Errorf("%s: the mode = %s", mode, got)
		}
		if got := c1Value(t, settings, "qits-certificates-goservice", "QITS_CERTIFICATES_ACME_WRITER"); got != "true" {
			t.Errorf("%s: the writer = %s", mode, got)
		}
		// No edge is deployed, so no edge row is written (qits-3273).
		for _, key := range c1Keys(settings) {
			if strings.HasPrefix(key, "qits-edge ") {
				t.Errorf("%s: an edge row %s", mode, key)
			}
		}
	}
}

// A blank password is a bug in the run, never a row: it would deploy a database nobody opens.
func TestDeploymentSettingsAMissingRequiredValueStopsRatherThanWritingAnEmptyRow(t *testing.T) {
	_, err := DeploymentSettingsOf(DeploymentInputs{"prod", "qits-dev.eu", 8080, true, "production", "a@b", "",
		"203.0.113.7", nil, "", "push", "sealing-key-secret", SourceNames{"qits.qits-dev.eu"}})
	if err == nil {
		t.Fatal("no error")
	}
	c1Contains(t, "the error", err.Error(), "QITS_PLATFORM_DEPLOYMENTS_POSTGRES_ADMIN_PASSWORD")
	c1NotContains(t, "the error", err.Error(), "push")
}

// An application's credential is a resource the deployer injects, never a setting. A row would be
// written after the injected triple, win, and outlive every rotation of it.
func TestDeploymentSettingsNoSettingCarriesAnIdentity(t *testing.T) {
	for _, key := range c1Keys(c1MustSettings(t, c1Inputs(9090, []string{"x.qits-dev.eu"}, "t"))) {
		for _, bad := range []string{" QITS_RESOURCE_", " QITS_IDP_CLIENT", " QITS_OIDC_CLIENT_", " QUARKUS_OIDC_CLIENT_"} {
			if strings.Contains(key, bad) {
				t.Errorf("an identity row: %s", key)
			}
		}
	}
}

// Every row names an application a deployments.yml declares (qits-4836). The deployer stores a row
// for any name and says nothing, so a row for qits-certificates left the deployed
// qits-certificates-goservice on its default, which orders nothing. The names are the estate
// fixture's; SeedSiblingsTest asks the siblings' real files the same.
func TestDeploymentSettingsEveryRowNamesAnApplicationADeploymentsYmlDeclares(t *testing.T) {
	e := c1Estate(t)
	declared := map[string]bool{}
	for _, name := range e.Deploys() {
		declared[e.Application(name)] = true
	}
	// Every optional row too: a port, extra names, a token, sources of another domain.
	settings := c1MustSettings(t, DeploymentInputs{"prod", "qits-dev.eu", 9090, true, "production",
		"a@b", "t", "203.0.113.7", []string{"x.qits-dev.eu"}, "pg", "push", "key",
		SourceNames{"qits.example.org"}})

	keys := map[string]bool{}
	for _, s := range settings {
		keys[s.Key] = true
		if !declared[s.Application] {
			t.Errorf("a row for %s, which no deployments.yml declares", s.Application)
		}
	}
	for _, key := range []string{"QITS_CERTIFICATES_ACME_ADDITIONAL_NAMES", GoModulePrefixKey} {
		if !keys[key] {
			t.Errorf("no %s row", key)
		}
	}
}

// Nothing writes qits-configuration, and nothing points the deployer at it. The service is retired
// (qits-1396): its import door, the flip variable and its wire alias would each be a boot that
// waits on, or writes into, a service that is no longer deployed. The Java test reads
// src/main/java; this reads every non-test Go file of the module.
func TestDeploymentSettingsNothingInTheProgramWritesOrDialsQitsConfiguration(t *testing.T) {
	var offenders []string
	err := filepath.WalkDir("../..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && (entry.Name() == "testdata" || entry.Name() == ".git") {
			return filepath.SkipDir
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, raw := range strings.Split(string(content), "\n") {
			line := strings.TrimSpace(raw)
			if strings.HasPrefix(line, "*") || strings.HasPrefix(line, "//") || strings.HasPrefix(line, "/*") {
				continue
			}
			if strings.Contains(line, "/configuration/api") || strings.Contains(line, "/configuration/q") ||
				strings.Contains(line, "QITS_PLATFORM_DEPLOYMENTS_EXTRAS_URL") ||
				strings.Contains(line, "\"configuration\"") || strings.Contains(line, "qits-configuration") {
				offenders = append(offenders, fmt.Sprintf("%s:%d: %s", path, i+1, line))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(offenders) > 0 {
		t.Errorf("the program names qits-configuration:\n%s", strings.Join(offenders, "\n"))
	}
	if c1Index(model.Core, "configuration") >= 0 {
		t.Error("configuration is in the seed")
	}
	// Retired with its submodules: the derivation has neither, because the wrapper has neither.
	repos := c1Estate(t).Repos()
	if c1Index(repos, "configuration") >= 0 || c1Index(repos, "spa-configuration") >= 0 {
		t.Error("the estate still has qits-configuration")
	}
}
