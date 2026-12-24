package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// from is TestConfig.from: the configuration a test sees, built the way the running program's is.
func from(t *testing.T, env map[string]string) BootstrapConfig {
	t.Helper()
	c, err := FromEnv(env)
	if err != nil {
		t.Fatalf("FromEnv(%v): %v", env, err)
	}
	return c
}

func ptr[T any](v T) *T { return &v }

// QITS_CI_CONCURRENT_BUILDS went with the ci slot type (qits-4010). An old .env that still sets
// it must not stop a boot.
func TestAnOldEnvWithTheRetiredCiConcurrencyStillLoads(t *testing.T) {
	if got, want := from(t, map[string]string{"QITS_CI_CONCURRENT_BUILDS": "2"}).EnvName, from(t, nil).EnvName; got != want {
		t.Fatalf("env name %q, want %q", got, want)
	}
}

func TestDefaultsMatchTheScriptsDefaults(t *testing.T) {
	c := from(t, nil)
	checks := []struct {
		name      string
		got, want any
	}{
		{"port", c.Port, 8080},
		// 8083 is the git host's old door, kept as the number to reopen by hand. The registry's
		// and the mirror's (8081, 8082) are no knobs at all: nothing of a boot publishes them.
		{"git host port", c.GitHostPort, 8083},
		// NO POSTGRES PORT KNOB. The platform's postgres publishes nothing: every consumer dials
		// the wire alias on 5432, this CLI included.
		// qits-certificates on qits-net, with its path prefix (qits-3273): no edge any more.
		{"certificates", c.CertificatesURL(), "http://prod-qits-certificates-goservice:8080/certificates"},
		// No default — and unset is REFUSED before a run starts, so there is nothing to default.
		{"domain", c.Domain, ""},
		// Mandatory beside the domain, so there is nothing to default it to either.
		{"public ip", c.PublicIP, ""},
		// STAGING by default: the first order is the one most likely to meet a delegation the
		// world has not seen yet, and production counts failed orders per domain per week.
		{"acme mode", c.AcmeMode, "staging"},
		// No default value, because the default is DERIVED: hostmaster@<domain>, the same role
		// the zone's SOA already names.
		{"acme email", c.AcmeEmail, ""},
		{"hetzner token", c.DNSHetznerToken, ""},
		{"hetzner secret", c.DNSHetznerSecret, ""},
		{"push token", c.PushToken, "local-dev"},
		{"machine auth", c.MachineAuth, true},
		{"skip build", c.SkipBuild, false},
		// The host settings this program owns are on unless a person says otherwise.
		{"host oom", c.HostOom, true},
		{"host bbr", c.HostBbr, true},
		// RESTORE IS THE DEFAULT: a boot deploys each deployable's newest release tag, and
		// shipping the local mains takes saying --ship-mains.
		{"ship mains", c.ShipMains, false},
		// The platform's own events are followed by default: free when nothing answers, and for
		// most of a bootstrap nothing does.
		{"events feed", c.EventsFeed, true},
		{"deploy timeout", c.DeployTimeout, time.Hour},
		{"env name", c.EnvName, "prod"},
		{"org url", c.OrgURL, "https://github.com/QuicklyIterateTheSoftware"},
		// No default: unset means "find it by walking up from here" (WrapperDir), not ".".
		{"wrapper dir", c.WrapperDir, ""},
		// The rest of the mapping's defaults, which the Java test read through the same mapping.
		{"src", c.Src, ".qits-bootstrap-src"},
		{"maintenance timeout", c.MaintenanceTimeout, 15 * time.Minute},
		{"release timeout", c.ReleaseTimeout, time.Hour},
		{"edge ready timeout", c.EdgeReadyTimeout, 30 * time.Minute},
		{"health timeout", c.HealthTimeout, 2 * time.Minute},
		{"poll interval", c.PollInterval, 10 * time.Second},
		{"log file", c.LogFile, "qits-bootstrap-cli.log"},
		{"tail lines", c.TailLines, 2000},
		{"tui", c.Tui, true},
		{"web", c.Web, true},
		{"web port", c.WebPort, 8480},
		{"web host", c.WebHost, "0.0.0.0"},
		{"web bind", c.WebBind, false},
		{"ingress", c.BootstrapIngress, true},
		{"ingress public", c.BootstrapIngressPublic, true},
		{"ingress port", c.BootstrapIngressPort, 8481},
		{"ingress bind", c.BootstrapIngressBind, "127.0.0.1"},
		{"ingress host", c.BootstrapIngressHost, "localhost"},
		{"ingress ttl", c.BootstrapIngressTTL, 8 * time.Hour},
		{"keep builder", c.KeepBuilder, false},
		{"in container", c.InContainer, false},
	}
	for _, check := range checks {
		if check.got != check.want {
			t.Errorf("%s = %v, want %v", check.name, check.got, check.want)
		}
	}
}

func TestEveryKnobIsSetByItsEnvironmentName(t *testing.T) {
	c := from(t, map[string]string{
		"QITS_PORT":           "9090",
		"QITS_GIT_HOST_PORT":  "9093",
		"QITS_DOMAIN":         "qits-dev.eu",
		"QITS_PUBLIC_IP":      "203.0.113.7",
		"QITS_ACME_MODE":      "production",
		"QITS_ACME_EMAIL":     "ops@qits-dev.eu",
		"QITS_PUSH_TOKEN":     "not-local-dev",
		"QITS_SKIP_BUILD":     "1",
		"QITS_SHIP_MAINS":     "1",
		"QITS_MACHINE_AUTH":   "0",
		"QITS_DEPLOY_TIMEOUT": "600",
		"QITS_WRAPPER_DIR":    "/home/me/code/qits-qits",
		"QITS_SRC":            "/tmp/sources",
		"QITS_ENV_NAME":       "preprod",
		"QITS_EVENTS_FEED":    "0",
		"QITS_HOST_OOM":       "0",
		"QITS_HOST_BBR":       "0",
	})
	checks := []struct {
		name      string
		got, want any
	}{
		{"port", c.Port, 9090},
		{"git host port", c.GitHostPort, 9093},
		{"domain", c.Domain, "qits-dev.eu"},
		{"public ip", c.PublicIP, "203.0.113.7"},
		{"acme mode", c.AcmeMode, "production"},
		{"acme email", c.AcmeEmail, "ops@qits-dev.eu"},
		{"push token", c.PushToken, "not-local-dev"},
		// The script's knobs are 1 and 0, not true and false.
		{"skip build", c.SkipBuild, true},
		{"ship mains", c.ShipMains, true},
		{"machine auth", c.MachineAuth, false},
		{"events feed", c.EventsFeed, false},
		{"host oom", c.HostOom, false},
		{"host bbr", c.HostBbr, false},
		{"deploy timeout", c.DeployTimeout, 10 * time.Minute},
		{"wrapper dir", c.WrapperDir, "/home/me/code/qits-qits"},
		{"src", c.Src, "/tmp/sources"},
		{"env name", c.EnvName, "preprod"},
	}
	for _, check := range checks {
		if check.got != check.want {
			t.Errorf("%s = %v, want %v", check.name, check.got, check.want)
		}
	}
}

// THE DERIVED ADDRESSES ARE WIRE ALIASES AND NO LONGER FOLLOW THE PORTS. This CLI runs as a
// container on qits-net, so it dials what every other member dials; the published ports stay
// configurable because the generated files and a person's browser still use them.
func TestTheDerivedAddressesAreWireAliasesWhateverThePortsAre(t *testing.T) {
	c := from(t, map[string]string{"QITS_PORT": "9090", "QITS_GIT_HOST_PORT": "9093", "QITS_ENV_NAME": "preprod"})
	for _, tc := range []struct{ name, got, want string }{
		// THE BYTE PLANE'S THREE ADDRESSES, and all three carry the environment name now.
		{"artifacts", c.ArtifactsURL(), "http://preprod-qits-artifacts-goservice:8080/artifacts"},
		{"git host", c.GitHostURL(), "http://preprod-qits-githost-goservice:8080/git"},
		// TWO PREFIXES, one service. /git is the wire protocol, which git holds opaque; /githost
		// is the service's own root, and its API and health live there.
		{"git host api", c.GitHostAPIURL(), "http://preprod-qits-githost-goservice:8080/githost"},
		// Seed services are reached at fixed aliases before deployment endpoints are projected.
		{"release", c.ReleaseURL(), "http://preprod-qits-release:8080"},
		{"maintenance", c.MaintenanceURL(), "http://preprod-qits-maintenance-goservice:8080"},
		// AND EVERY ADDRESS CARRIES THE TIER NOW, the platform plane's included. They stay
		// DERIVED: dialAlias is the one place the qualifier is decided.
		{"deployments", c.PlatformDeploymentsURL(), "http://preprod-qits-deployments-goservice:8080/deployments"},
		{"events", c.EventsURL(), "http://preprod-qits-events-goservice:8080/events"},
		// THE IDP'S ADDRESS IS QUALIFIED LIKE EVERY OTHER (qits-730).
		{"idp", c.IdpDialURL(), "http://preprod-qits-idp-goservice:8080/idp"},
		// Not in the Java test, but derived by the same rule.
		{"projects", c.ProjectsURL(), "http://preprod-qits-projects-goservice:8080"},
		{"system", c.SystemURL(), "http://preprod-qits-system-go:8080/system"},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %s, want %s", tc.name, tc.got, tc.want)
		}
	}
}

// must is the value, or the error's text where the value should have been, so a comparison
// with the expected value fails and shows it.
func must(value string, err error) string {
	if err != nil {
		return "error: " + err.Error()
	}
	return value
}

// NAMES ARE READ RIGHT TO LEFT, <app>[.<env>].<project>.<domain>, every label inside the one to
// its right — so the parent of each application host is the INNERMOST DOOR of this platform's own
// project — qits.<domain>, because the qits project has environments disabled.
func TestTheInnermostDoorOfThePlatformProjectIsTheParentOfEveryServiceHost(t *testing.T) {
	c := from(t, map[string]string{"QITS_PORT": "9090", "QITS_ENV_NAME": "dev", "QITS_DOMAIN": "qits-dev.eu"})
	if got := must(c.DomainAuthority()); got != "qits-dev.eu" {
		t.Errorf("domain authority %s", got)
	}
	if got := must(c.ProjectAuthority()); got != "qits.qits-dev.eu" {
		t.Errorf("project authority %s", got)
	}
	if got := must(c.EnvAuthority()); got != "qits.qits-dev.eu" {
		t.Errorf("env authority %s", got)
	}
}

// WHERE A BROWSER ARRIVES. The passkey binding follows it and cannot be told anything else.
func TestTheBrowsersDoorIsTheProjectDoor(t *testing.T) {
	c := from(t, map[string]string{"QITS_PORT": "9090", "QITS_ENV_NAME": "dev", "QITS_DOMAIN": "qits-dev.eu"})
	if got := must(c.PublicOrigin()); got != "https://qits.qits-dev.eu" {
		t.Errorf("public origin %s", got)
	}
	// AND THE RP ID DOES NOT MOVE WITH IT.
	if got := must(c.WebauthnRpID()); got != "qits-dev.eu" {
		t.Errorf("rp id %s", got)
	}
	// THE CEREMONY HAPPENS ON THE IDP'S OWN HOST, not on a door, which serves no /idp path.
	if got := must(c.IdpOrigin()); got != "https://idp.qits.qits-dev.eu" {
		t.Errorf("idp origin %s", got)
	}
}

// THE DOMAIN STOPS BEING OPTIONAL IN EXACTLY ONE PLACE.
func TestTheRequiredDomainIsThePlainValueOrTheRefusal(t *testing.T) {
	if got := must(from(t, map[string]string{"QITS_DOMAIN": "qits-dev.eu"}).RequiredDomain()); got != "qits-dev.eu" {
		t.Errorf("required domain %s", got)
	}
	if _, err := from(t, nil).RequiredDomain(); err == nil || err.Error() != DomainMissingRefusal(false) {
		t.Errorf("required domain without one: %v", err)
	}
	// And no browser name is composed without one: every accessor goes through it.
	if _, err := from(t, nil).PublicOrigin(); err == nil {
		t.Error("a public origin without a domain")
	}
}

// THE PARENT A SESSION COOKIE IS SHARED WITH.
func TestTheSessionCookiesParentIsTheDomain(t *testing.T) {
	c := from(t, map[string]string{"QITS_PORT": "9090", "QITS_ENV_NAME": "dev", "QITS_DOMAIN": "qits-dev.eu"})
	if got := must(c.BrowserSsoCookieDomain()); got != "qits-dev.eu" {
		t.Errorf("cookie domain %s", got)
	}
}

func TestDomainIsAnsweredOnTheCommandLineAndABlankOneIsNotAnAnswer(t *testing.T) {
	base := from(t, map[string]string{"QITS_DOMAIN": "from-env.eu"})
	for _, tc := range []struct {
		base     BootstrapConfig
		override string
		want     string
	}{
		{base, "from-argv.eu", "from-argv.eu"},
		{base, "", "from-env.eu"},
		{base, "  ", "from-env.eu"},
		// Unset stays unset: there is no default domain to fall back on.
		{from(t, nil), "", ""},
	} {
		if got := (Overrides{Domain: tc.override}).Apply(tc.base).Domain; got != tc.want {
			t.Errorf("override %q: %q, want %q", tc.override, got, tc.want)
		}
	}
}

func TestCommandLineAnswersWinOverTheFile(t *testing.T) {
	base := from(t, map[string]string{"QITS_WRAPPER_DIR": "/from/env", "QITS_SKIP_BUILD": "0"})
	effective := Overrides{
		WrapperDir: ptr("/from/the/command/line"),
		SkipBuild:  ptr(true),
		ShipMains:  ptr(true),
		Tui:        ptr(false),
	}.Apply(base)
	if effective.WrapperDir != "/from/the/command/line" || !effective.SkipBuild || !effective.ShipMains || effective.Tui {
		t.Errorf("overrides not applied: %+v", effective)
	}
	// Everything not answered on the command line still comes from the file.
	if effective.Port != 8080 {
		t.Errorf("port %d", effective.Port)
	}
}

func TestAnOverrideThatWasNotGivenChangesNothing(t *testing.T) {
	effective := Overrides{}.Apply(from(t, map[string]string{"QITS_WRAPPER_DIR": "/from/env"}))
	if effective.WrapperDir != "/from/env" || effective.SkipBuild {
		t.Errorf("%+v", effective)
	}
	// Not given on the command line and not in the file: the boot restores.
	if effective.ShipMains || !effective.Tui {
		t.Errorf("ship mains %v, tui %v", effective.ShipMains, effective.Tui)
	}
}

// --platform-env names the standing environment, and with it every address the run dials.
func TestPlatformEnvNamesTheEnvironmentAndEveryAddressDerivedFromIt(t *testing.T) {
	effective := Overrides{PlatformEnv: "staging"}.Apply(from(t, nil))
	if effective.EnvName != "staging" ||
		effective.ReleaseURL() != "http://staging-qits-release:8080" ||
		effective.ArtifactsURL() != "http://staging-qits-artifacts-goservice:8080/artifacts" {
		t.Errorf("%s %s %s", effective.EnvName, effective.ReleaseURL(), effective.ArtifactsURL())
	}
}

func TestPlatformEnvOutranksTheEnvFileAndABlankOneDoesNot(t *testing.T) {
	base := from(t, map[string]string{"QITS_ENV_NAME": "from-env"})
	for override, want := range map[string]string{"from-argv": "from-argv", "": "from-env", "  ": "from-env"} {
		if got := (Overrides{PlatformEnv: override}).Apply(base).EnvName; got != want {
			t.Errorf("override %q: %q, want %q", override, got, want)
		}
	}
}

// The Go loader's own claims: .env is read from the working directory, the real environment
// beats it, and the conversions are SmallRye's and Quarkus'.
func TestLoadReadsDotEnvAndTheEnvironmentWins(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(
		"# a comment\n! another\nQITS_PORT=9090\nQITS_DOMAIN = qits-dev.eu\nQITS_ENV_NAME: dev\n"+
			"QITS_PUSH_TOKEN=\"quoted\"\nqits_web_port=8999\nQITS_SRC=/a\\\n  /b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(dir, []string{"QITS_ENV_NAME=from-shell", "PATH=/usr/bin", "QITS_TUI="})
	if err != nil {
		t.Fatal(err)
	}
	checks := []struct {
		name      string
		got, want any
	}{
		{"port", c.Port, 9090},
		{"domain", c.Domain, "qits-dev.eu"},
		{"env name", c.EnvName, "from-shell"},
		// Properties never took quotes off.
		{"push token", c.PushToken, "\"quoted\""},
		{"lower-case spelling", c.WebPort, 8999},
		{"continuation", c.Src, "/a/b"},
		// An empty value is no value.
		{"empty is the default", c.Tui, true},
	}
	for _, check := range checks {
		if check.got != check.want {
			t.Errorf("%s = %v, want %v", check.name, check.got, check.want)
		}
	}
	if _, err := Load(t.TempDir(), nil); err != nil {
		t.Errorf("no .env is no error: %v", err)
	}
}

func TestConversions(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  time.Duration
	}{
		{"3600", time.Hour}, {"8h", 8 * time.Hour}, {"90s", 90 * time.Second}, {"1h30m", 90 * time.Minute},
		{"500ms", 500 * time.Millisecond}, {"2d", 48 * time.Hour}, {"PT1H", time.Hour},
		{"PT0.5S", 500 * time.Millisecond}, {"P1DT1M", 24*time.Hour + time.Minute}, {" 10 ", 10 * time.Second},
	} {
		got, err := ParseDuration(tc.value)
		if err != nil || got != tc.want {
			t.Errorf("ParseDuration(%q) = %v, %v; want %v", tc.value, got, err, tc.want)
		}
	}
	for _, bad := range []string{"soon", "PT", "1x"} {
		if _, err := ParseDuration(bad); err == nil {
			t.Errorf("ParseDuration(%q) took it", bad)
		}
	}
	for value, want := range map[string]bool{"1": true, "true": true, "YES": true, "y": true, "On": true,
		"0": false, "false": false, "no": false, "2": false} {
		if ParseBool(value) != want {
			t.Errorf("ParseBool(%q) != %v", value, want)
		}
	}
	if _, err := FromEnv(map[string]string{"QITS_PORT": "eighty"}); err == nil || !strings.Contains(err.Error(), "QITS_PORT") {
		t.Errorf("a port that is not a number: %v", err)
	}
}

// The password overrides are read as the Java's ConfigProvider read them: from the .env file as
// well as the environment, under any of SmallRye's three spellings, the environment winning and a
// blank value being none.
func TestLookupReadsTheDotEnvFileAsWellAsTheEnvironment(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(
		"QITS_PG_SUPERUSER_PASSWORD=0123456789abcdef\n"+
			"qits_pg_events_password=1111111111111111\n"+
			"qits.idp.client.prod-qits-bootstrap.secret=s3cr3t\n"+
			"QITS_PG_GITHOST_PASSWORD=from-the-file\n"+
			"QITS_PG_ARTIFACTS_PASSWORD=   \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(dir, []string{"QITS_PG_GITHOST_PASSWORD=from-the-shell",
		"QITS_IDP_CLIENT_PROD_QITS_BOOTSTRAP_SECRET="})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		property, want string
		given          bool
	}{
		{"qits.pg.superuser-password", "0123456789abcdef", true},
		{"qits.pg.events-password", "1111111111111111", true},
		{"qits.idp.client.prod-qits-bootstrap.secret", "s3cr3t", true},
		{"qits.pg.githost-password", "from-the-shell", true},
		{"qits.pg.artifacts-password", "", false},
		{"qits.pg.deployments-password", "", false},
	}
	for _, c2 := range cases {
		got, given := c.Lookup(c2.property)
		if got != c2.want || given != c2.given {
			t.Errorf("%s = %q %v, want %q %v", c2.property, got, given, c2.want, c2.given)
		}
	}
}
