package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

func containsAll(t *testing.T, what string, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: no refusal", what)
	}
	for _, part := range parts {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("%s: %q does not contain %q", what, err.Error(), part)
		}
	}
}

// --- Acme: which Let's Encrypt directory, and who the account belongs to ---------------------

// STAGING IS THE DEFAULT, AND IT IS A DECISION RATHER THAN CAUTION.
func TestStagingIsTheDefaultDirectory(t *testing.T) {
	mode, err := AcmeModeOf(from(t, nil))
	if err != nil || mode != AcmeStaging {
		t.Fatalf("%v %v", mode, err)
	}
	if dir, _ := AcmeStaging.Directory(); dir != "https://acme-staging-v02.api.letsencrypt.org/directory" {
		t.Error(dir)
	}
}

func TestProductionAndOffAreTheOtherTwoWords(t *testing.T) {
	if mode, _ := AcmeModeOf(from(t, map[string]string{"QITS_ACME_MODE": "production"})); mode != AcmeProduction {
		t.Error(mode)
	}
	if dir, _ := AcmeProduction.Directory(); dir != "https://acme-v02.api.letsencrypt.org/directory" {
		t.Error(dir)
	}
	if mode, _ := AcmeModeOf(from(t, map[string]string{"QITS_ACME_MODE": "off"})); mode != AcmeOff {
		t.Error(mode)
	}
	// Nothing to order, so nothing to order it from.
	if _, err := AcmeOff.Directory(); err == nil {
		t.Error("off has a directory")
	}
}

func TestCaseAndSurroundingSpaceAreNotPartOfTheWord(t *testing.T) {
	if mode, _ := AcmeModeOf(from(t, map[string]string{"QITS_ACME_MODE": " Production "})); mode != AcmeProduction {
		t.Error(mode)
	}
}

// A typo is refused rather than defaulted.
func TestAnyOtherWordIsRefusedAndTheMessageListsTheThree(t *testing.T) {
	_, err := AcmeModeOf(from(t, map[string]string{"QITS_ACME_MODE": "prod"}))
	containsAll(t, "prod", err, "QITS_ACME_MODE", "prod", "staging", "production", "off")
}

// The contact is derived from the domain.
func TestTheContactDefaultsToTheHostmasterOfTheDomain(t *testing.T) {
	if got := AcmeEmail(from(t, nil), "qits-dev.eu"); got != "hostmaster@qits-dev.eu" {
		t.Error(got)
	}
}

func TestAConfiguredContactWinsAndABlankOneIsNotAnAnswer(t *testing.T) {
	if got := AcmeEmail(from(t, map[string]string{"QITS_ACME_EMAIL": "ops@example.com"}), "qits-dev.eu"); got != "ops@example.com" {
		t.Error(got)
	}
	if got := AcmeEmail(from(t, map[string]string{"QITS_ACME_EMAIL": "   "}), "qits-dev.eu"); got != "hostmaster@qits-dev.eu" {
		t.Error(got)
	}
}

// Both knobs are answerable for one run, and a blank answer leaves .env alone.
func TestBothAreAnsweredOnTheCommandLine(t *testing.T) {
	base := from(t, map[string]string{"QITS_ACME_MODE": "off", "QITS_ACME_EMAIL": "from-env@example.com"})
	if mode, _ := AcmeModeOf(Overrides{AcmeMode: "production"}.Apply(base)); mode != AcmeProduction {
		t.Error(mode)
	}
	if mode, _ := AcmeModeOf(Overrides{AcmeMode: "  "}.Apply(base)); mode != AcmeOff {
		t.Error(mode)
	}
	if got := AcmeEmail(Overrides{AcmeEmail: "argv@example.com"}.Apply(base), "qits.eu"); got != "argv@example.com" {
		t.Error(got)
	}
	if got := AcmeEmail(Overrides{}.Apply(base), "qits.eu"); got != "from-env@example.com" {
		t.Error(got)
	}
}

// THE RUNNER NEEDS A CERTIFICATE IT TRUSTS, SO ONLY PRODUCTION PASSES.
func TestABootRefusesEveryModeButProductionUpFront(t *testing.T) {
	if r := AcmeEdgeRunnerRefusal(AcmeProduction); r != "" {
		t.Error(r)
	}
	for mode, parts := range map[AcmeMode][]string{
		AcmeStaging: {"QITS_ACME_MODE", "'staging'", "production", "untrusted staging root"},
		AcmeOff:     {"'off'", "self-signed placeholder"},
	} {
		r := AcmeEdgeRunnerRefusal(mode)
		for _, part := range parts {
			if !strings.Contains(r, part) {
				t.Errorf("%v: %q lacks %q", mode, r, part)
			}
		}
	}
}

// --- DomainName -------------------------------------------------------------------------------

func domainConfig(t *testing.T, domain *string) BootstrapConfig {
	if domain == nil {
		return from(t, nil)
	}
	return from(t, map[string]string{"QITS_DOMAIN": *domain})
}

func TestADomainIsReadAsGiven(t *testing.T) {
	if d, ok, err := DomainNameOf(domainConfig(t, ptr("qits-dev.eu"))); d != "qits-dev.eu" || !ok || err != nil {
		t.Error(d, ok, err)
	}
}

func TestUnsetAndBlankAreBothNoDomain(t *testing.T) {
	if _, ok, err := DomainNameOf(domainConfig(t, nil)); ok || err != nil {
		t.Error(ok, err)
	}
	if _, ok, err := DomainNameOf(domainConfig(t, ptr("   "))); ok || err != nil {
		t.Error(ok, err)
	}
	// Surrounding whitespace in a .env line is not part of the name.
	if d, _, _ := DomainNameOf(domainConfig(t, ptr(" qits.eu "))); d != "qits.eu" {
		t.Error(d)
	}
}

func TestEveryShapeThatIsNotADomainIsRefusedByName(t *testing.T) {
	for _, bad := range []string{
		"QITS.EU",         // uppercase: the zone fqdn is compared as text
		"qits.eu.",        // a trailing dot is a third spelling of one name
		"localhost",       // one label cannot be delegated
		"https://qits.eu", // a URL, not a name
		"qits.eu/path",    // a path
		"-qits.eu",        // a label may not start with a dash
		"qits..eu",        // an empty label
		"qits eu",         // a space
	} {
		_, _, err := DomainNameOf(domainConfig(t, ptr(bad)))
		containsAll(t, bad, err, "QITS_DOMAIN", strings.TrimSpace(bad))
	}
}

func TestALabelLongerThanDnsAllowsIsRefused(t *testing.T) {
	if _, _, err := DomainNameOf(domainConfig(t, ptr(strings.Repeat("a", 64)+".eu"))); err == nil {
		t.Error("a 64-character label was taken")
	}
}

// A BOOT WITHOUT A DOMAIN IS REFUSED UP FRONT.
func TestABootWithoutADomainIsRefusedNamingTheKnobAndWhy(t *testing.T) {
	if r := DomainMissingRefusal(true); r != "" {
		t.Error(r)
	}
	r := DomainMissingRefusal(false)
	for _, part := range []string{"QITS_DOMAIN", "--domain", "subdomain", "https://system.qits.<domain>", "could never pass"} {
		if !strings.Contains(r, part) {
			t.Errorf("%q lacks %q", r, part)
		}
	}
}

// --- PublicIP ---------------------------------------------------------------------------------

func ipConfig(t *testing.T, domain, ip *string) BootstrapConfig {
	env := map[string]string{}
	if domain != nil {
		env["QITS_DOMAIN"] = *domain
	}
	if ip != nil {
		env["QITS_PUBLIC_IP"] = *ip
	}
	return from(t, env)
}

func TestADomainAndAnAddressAreTheOrdinaryPair(t *testing.T) {
	for _, given := range []string{"203.0.113.7", "  203.0.113.7 "} {
		if ip, err := PublicIP(ipConfig(t, ptr("qits-dev.eu"), ptr(given))); ip != "203.0.113.7" || err != nil {
			t.Error(given, ip, err)
		}
	}
}

// THE RULE THE WHOLE CHANGE HANGS OFF.
func TestADomainWithNoAddressIsRefusedAndTheMessageNamesBoth(t *testing.T) {
	_, err := PublicIP(ipConfig(t, ptr("qits-dev.eu"), nil))
	containsAll(t, "no address", err, "QITS_PUBLIC_IP", "QITS_DOMAIN", "qits-dev.eu")
	// A blank value is not an answer either — a .env line left with nothing after the '='.
	_, err = PublicIP(ipConfig(t, ptr("qits-dev.eu"), ptr("   ")))
	containsAll(t, "blank address", err, "QITS_PUBLIC_IP")
}

func TestEveryShapeThatIsNotAnIpv4AddressIsRefusedByName(t *testing.T) {
	for _, bad := range []string{
		"ns1.qits-dev.eu",  // a hostname: refused rather than resolved
		"qits-dev.eu",      // the domain itself
		"203.0.113",        // three octets
		"203.0.113.7.8",    // five
		"256.0.113.7",      // out of range
		"203.0.113.999",    // far out of range
		"203.0.113.007",    // a leading zero is octal to some readers and decimal to others
		"010.0.113.7",      // the same, in the first octet
		"2001:db8::1",      // IPv6: the record this writes is an A record
		"203.0.113.7/32",   // a prefix, not an address
		"203.0.113.7:8080", // an address and a port
		"203 0 113 7",      // spaces
	} {
		_, err := PublicIP(ipConfig(t, ptr("qits-dev.eu"), ptr(bad)))
		containsAll(t, bad, err, "QITS_PUBLIC_IP", strings.TrimSpace(bad))
	}
}

// The edges of the range are addresses, and are taken.
func TestTheEndsOfEachOctetAreStillAddresses(t *testing.T) {
	for _, edge := range []string{"0.0.0.0", "255.255.255.255"} {
		if ip, err := PublicIP(ipConfig(t, ptr("qits-dev.eu"), ptr(edge))); ip != edge || err != nil {
			t.Error(edge, ip, err)
		}
	}
}

// --public-ip beats .env, and a blank one is no answer at all.
func TestTheAddressIsAnsweredOnTheCommandLineAndABlankOneIsNotAnAnswer(t *testing.T) {
	base := ipConfig(t, ptr("qits-dev.eu"), ptr("203.0.113.7"))
	for override, want := range map[string]string{"198.51.100.9": "198.51.100.9", "": "203.0.113.7", "  ": "203.0.113.7"} {
		if got := (Overrides{PublicIP: override}).Apply(base).PublicIP; got != want {
			t.Errorf("%q: %q", override, got)
		}
	}
	// Unset stays unset: there is no default address to fall back on.
	if got := (Overrides{}).Apply(ipConfig(t, nil, nil)).PublicIP; got != "" {
		t.Error(got)
	}
}

// --- ExtraSans --------------------------------------------------------------------------------

const sanDomain = "qits-dev.eu"

func sans(t *testing.T, configured string) []string {
	t.Helper()
	names, err := ParseExtraSans(configured, sanDomain)
	if err != nil {
		t.Fatalf("ParseExtraSans(%q): %v", configured, err)
	}
	return names
}

func sameNames(t *testing.T, got []string, want ...string) {
	t.Helper()
	if len(want) == 0 {
		want = []string{}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// No knob is the ordinary platform, and the derived wildcards are the whole set.
func TestNothingConfiguredIsNoExtraNames(t *testing.T) {
	names, err := ExtraSans(from(t, nil), sanDomain)
	if err != nil {
		t.Fatal(err)
	}
	sameNames(t, names)
	names, _ = ExtraSans(from(t, map[string]string{"QITS_ACME_EXTRA_SANS": "   "}), sanDomain)
	sameNames(t, names)
}

// A NAME MAY BE WRITTEN RELATIVE TO THE DOMAIN, and both spellings collapse.
func TestARelativeNameAndTheWholeOneAreTheSameName(t *testing.T) {
	sameNames(t, sans(t, "status.acme"), "status.acme."+sanDomain)
	sameNames(t, sans(t, "status.acme."+sanDomain), "status.acme."+sanDomain)
	sameNames(t, sans(t, "status.acme, status.acme."+sanDomain), "status.acme."+sanDomain)
}

// Commas, whitespace or both, and order is kept.
func TestNamesAreSeparatedByCommasOrSpaceAndKeepTheirOrder(t *testing.T) {
	sameNames(t, sans(t, "status.acme,status.gizmo  status.qits"),
		"status.acme."+sanDomain, "status.gizmo."+sanDomain, "status.qits."+sanDomain)
}

// Case and a trailing root dot are two spellings of one name, not two names.
func TestCaseAndATrailingDotAreNotPartOfTheName(t *testing.T) {
	sameNames(t, sans(t, " Status.Acme. "), "status.acme."+sanDomain)
}

// EVERY NAME ENDS UP INSIDE THE DOMAIN.
func TestEveryNameEndsUpInsideTheDomain(t *testing.T) {
	sameNames(t, sans(t, "status.acme.example.com"), "status.acme.example.com."+sanDomain)
}

// The apex is refused: the edge already orders it.
func TestTheApexIsRefusedAndTheMessageNamesTheKnob(t *testing.T) {
	_, err := ParseExtraSans(sanDomain, sanDomain)
	containsAll(t, "apex", err, "QITS_ACME_EXTRA_SANS", "--acme-extra-san", "apex")
}

// A wildcard is refused too.
func TestAWildcardIsNotAnExtraName(t *testing.T) {
	_, err := ParseExtraSans("*.acme."+sanDomain, sanDomain)
	containsAll(t, "wildcard", err, "not a DNS label")
}

func TestALabelThatIsNotALabelIsRefused(t *testing.T) {
	for _, bad := range []string{"status..acme", "status.-acme", "status.ac_me"} {
		if _, err := ParseExtraSans(bad, sanDomain); err == nil {
			t.Errorf("%s was taken", bad)
		}
	}
}

// A PROJECT'S HOST IS NOT THIS KNOB'S BUSINESS ANY MORE; the parse is unchanged.
func TestAnAdHocNameIsParsedTheSameWayTheProjectNamesWere(t *testing.T) {
	sameNames(t, sans(t, "status.support"), "status.support."+sanDomain)
}

// Answerable for one run, and a blank answer leaves .env alone.
func TestTheCommandLineAnswersItToo(t *testing.T) {
	base := from(t, map[string]string{"QITS_ACME_EXTRA_SANS": "status.from-env"})
	names, _ := ExtraSans(Overrides{AcmeExtraSans: "status.a,status.b"}.Apply(base), sanDomain)
	sameNames(t, names, "status.a."+sanDomain, "status.b."+sanDomain)
	names, _ = ExtraSans(Overrides{AcmeExtraSans: "  "}.Apply(base), sanDomain)
	sameNames(t, names, "status.from-env."+sanDomain)
}

// --- AndroidSigningKey (qits-2397) ------------------------------------------------------------

func write(t *testing.T, path, text string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestNothingAskedIsNone(t *testing.T) {
	key, err := AndroidSigningKeyOf(from(t, nil))
	if err != nil || key.Mode != SigningKeyNone {
		t.Error(key, err)
	}
}

func TestNewNeedsAnOutDirectoryAndNoPasswordFile(t *testing.T) {
	temp := t.TempDir()
	_, err := ParseAndroidSigningKey("new", "", "")
	containsAll(t, "no out", err, "--android-signing-key-out")
	_, err = ParseAndroidSigningKey("new", "pw", temp)
	containsAll(t, "password", err, "belongs to a keystore path")
	asked, err := ParseAndroidSigningKey("new", "", filepath.Join(temp, "out"))
	if err != nil || asked.Mode != SigningKeyNew {
		t.Fatal(asked, err)
	}
	sameNames(t, asked.Mounts(), filepath.Join(temp, "out"))
}

func TestAPathNeedsItsPasswordFileAndBothMustBeFiles(t *testing.T) {
	temp := t.TempDir()
	ks := write(t, filepath.Join(temp, "k.p12"), "x")
	pw := write(t, filepath.Join(temp, "k.password"), "y")
	_, err := ParseAndroidSigningKey(ks, "", "")
	containsAll(t, "no password", err, "--android-signing-key-password-file")
	_, err = ParseAndroidSigningKey(ks, pw, "out")
	containsAll(t, "out", err, "belongs to --android-signing-key=new")
	_, err = ParseAndroidSigningKey(filepath.Join(temp, "absent.p12"), pw, "")
	containsAll(t, "absent", err, "which is not a file")
	asked, err := AndroidSigningKeyOf(from(t, map[string]string{
		"QITS_ANDROID_SIGNING_KEY": ks, "QITS_ANDROID_SIGNING_KEY_PASSWORD_FILE": pw}))
	if err != nil || asked.Mode != SigningKeyImport {
		t.Fatal(asked, err)
	}
	sameNames(t, asked.Mounts(), ks, pw)
}

func TestTheCompanionsAloneAreRefused(t *testing.T) {
	_, err := ParseAndroidSigningKey("", "pw", "out")
	containsAll(t, "companions", err, "only mean something with --android-signing-key")
}

func TestARunToldNothingImportsWhatAnEarlierRunRecorded(t *testing.T) {
	temp := t.TempDir()
	ks := write(t, filepath.Join(temp, "k.p12"), "x")
	pw := write(t, filepath.Join(temp, "k.password"), "y")
	write(t, filepath.Join(temp, platform.BootstrapStateFileName), RecordedSigningKey+"="+ks+"\n"+RecordedSigningKeyPasswordFile+"=\""+pw+"\"\n")
	recorded := platform.NewBootstrapState(filepath.Join(temp, platform.BootstrapStateFileName))
	if err := recorded.Read(); err != nil {
		t.Fatal(err)
	}

	asked, err := AskedAndroidSigningKey(from(t, nil), recorded)
	if err != nil || asked != (AndroidSigningKey{Mode: SigningKeyImport, Keystore: ks, PasswordFile: pw}) {
		t.Fatal(asked, err)
	}
	// What the run is told wins over what was recorded.
	asked, err = AskedAndroidSigningKey(from(t, map[string]string{
		"QITS_ANDROID_SIGNING_KEY": "new", "QITS_ANDROID_SIGNING_KEY_OUT": temp}), recorded)
	if err != nil || asked.Mode != SigningKeyNew {
		t.Fatal(asked, err)
	}
}
