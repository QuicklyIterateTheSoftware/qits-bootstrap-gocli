package host

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// What the launcher says of its host before anything is built (qits-4837).

const plenty = 500_000_000_000

type fitHost struct {
	t       *testing.T
	temp    string
	root    string
	wrapper string
	said    string
}

// aFitHost is a host that is fit for a bootstrap; each test takes one thing away.
func aFitHost(t *testing.T) *fitHost {
	temp := t.TempDir()
	h := &fitHost{t: t, temp: temp, root: filepath.Join(temp, "root"), wrapper: filepath.Join(temp, "qits-qits")}
	mkdirs(t, filepath.Join(h.root, "dev/net"))
	write(t, filepath.Join(h.root, "dev/net/tun"), "")
	mkdirs(t, filepath.Join(h.root, "run/systemd/resolve"))
	mkdirs(t, filepath.Join(h.root, "etc"))
	h.resolvConf("# stub\nnameserver 127.0.0.53\noptions edns0 trust-ad\n")
	return h
}

func (h *fitHost) resolvConf(text string) { write(h.t, filepath.Join(h.root, "etc/resolv.conf"), text) }

func (h *fitHost) fit(cfg config.BootstrapConfig, cpus int, free int64) bool {
	h.t.Helper()
	var out bytes.Buffer
	fit, err := HostFit(cfg, h.wrapper, h.root, cpus, free, &out)
	if err != nil {
		h.t.Fatal(err)
	}
	h.said = out.String()
	return fit
}

func anotherEstate(t *testing.T) config.BootstrapConfig {
	return cfgOf(t, map[string]string{"QITS_ORG_URL": "https://git.example/acme"})
}

func saidAll(t *testing.T, said string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(said, part) {
			t.Errorf("%q lacks %q", said, part)
		}
	}
}

func TestAFitHostIsToldNothing(t *testing.T) {
	h := aFitHost(t)
	if !h.fit(anotherEstate(t), 4, plenty) || h.said != "" {
		t.Error(h.said)
	}
}

func TestAHostWithoutTheTunDeviceIsRefused(t *testing.T) {
	h := aFitHost(t)
	_ = os.Remove(filepath.Join(h.root, "dev/net/tun"))
	if h.fit(anotherEstate(t), 8, plenty) {
		t.Error("fit")
	}
	saidAll(t, h.said, "/dev/net/tun", "modprobe tun")
}

func TestAHostWithoutSystemdResolvedIsRefusedWithTheCommandsThatInstallIt(t *testing.T) {
	h := aFitHost(t)
	_ = os.Remove(filepath.Join(h.root, "run/systemd/resolve"))
	h.resolvConf("nameserver 192.0.2.1\n")
	if h.fit(anotherEstate(t), 8, plenty) {
		t.Error("fit")
	}
	saidAll(t, h.said, "apt-get install -y systemd-resolved", "systemctl enable --now systemd-resolved",
		"stub-resolv.conf /etc/resolv.conf")
}

// It runs and nobody asks it: docker reads the servers in /etc/resolv.conf.
func TestAResolvedThatResolvConfPassesByIsRefusedToo(t *testing.T) {
	h := aFitHost(t)
	h.resolvConf("nameserver 192.0.2.1\n# nameserver 127.0.0.53\n")
	if h.fit(anotherEstate(t), 8, plenty) {
		t.Error("fit")
	}
	saidAll(t, h.said, "systemd-resolved")
}

func TestFewerCpusThanTheBuildContainerIsPinnedToAreRefused(t *testing.T) {
	h := aFitHost(t)
	if h.fit(anotherEstate(t), 2, plenty) {
		t.Error("fit")
	}
	saidAll(t, h.said, "has 2 CPUs")
}

func TestEveryReasonIsNamedInOneRun(t *testing.T) {
	h := aFitHost(t)
	_ = os.Remove(filepath.Join(h.root, "dev/net/tun"))
	h.resolvConf("nameserver 192.0.2.1\n")
	if h.fit(cfgOf(t, nil), 2, plenty) {
		t.Error("fit")
	}
	refused := 0
	for _, line := range strings.Split(h.said, "\n") {
		if strings.HasPrefix(line, "refused: ") {
			refused++
		}
	}
	if refused != 4 {
		t.Errorf("%d refusals in %q", refused, h.said)
	}
}

func TestLittleDiskIsAWarningOnAFirstBootOnly(t *testing.T) {
	h := aFitHost(t)
	if !h.fit(anotherEstate(t), 8, 80_000_000_000) {
		t.Error("refused")
	}
	saidAll(t, h.said, "80 GB of free disk", "200 GB")

	mkdirs(t, h.wrapper)
	write(t, filepath.Join(h.wrapper, platform.BootstrapStateFileName), "A=b\n")
	if !h.fit(anotherEstate(t), 8, 80_000_000_000) || h.said != "" {
		t.Error(h.said)
	}
}

func TestTheDiskIsReadAboveADirectoryThatIsNotThere(t *testing.T) {
	free, err := FreeBytes(filepath.Join(t.TempDir(), "no/such/root"))
	if err != nil || free <= 0 {
		t.Error(free, err)
	}
}

// --- the Android signing key ---------------------------------------------------------------------

func TestAColdStartOfThePlatformsOwnEstateNeedsTheKeyNamed(t *testing.T) {
	h := aFitHost(t)
	if h.fit(cfgOf(t, nil), 8, plenty) {
		t.Error("fit")
	}
	saidAll(t, h.said, AndroidApp, "--android-signing-key")
}

func TestAWrapperOnThisHostSaysWhetherItHoldsTheApp(t *testing.T) {
	h := aFitHost(t)
	mkdirs(t, h.wrapper)
	write(t, filepath.Join(h.wrapper, ".gitmodules"), "[submodule \"other\"]\n\tpath = components/other/other\n\turl = ../other.git\n")
	if !h.fit(cfgOf(t, nil), 8, plenty) {
		t.Error(h.said)
	}
	write(t, filepath.Join(h.wrapper, ".gitmodules"), "[submodule \""+AndroidApp+"\"]\n\tpath = components/qits-landing/"+
		AndroidApp+"\n\turl = ../"+AndroidApp+".git\n")
	if h.fit(cfgOf(t, nil), 8, plenty) {
		t.Error("fit")
	}
}

// keyFiles stands in for the README's keytool command, which the Java test ran with the JVM's own
// keytool: the Go check does not open PKCS12 yet (see KeystoreCheck), so any two files do.
func keyFiles(t *testing.T, dir string) (string, string) {
	keystore := filepath.Join(dir, "qits-android-signing.p12")
	password := filepath.Join(dir, "qits-android-signing.password")
	write(t, keystore, "not really a keystore")
	write(t, password, "0123456789abcdef\n")
	return keystore, password
}

func TestARecordedKeyIsAnAnswerAndAMissingFileOfItIsNot(t *testing.T) {
	h := aFitHost(t)
	keystore, password := keyFiles(t, h.temp)
	mkdirs(t, h.wrapper)
	write(t, filepath.Join(h.wrapper, platform.BootstrapStateFileName),
		config.RecordedSigningKey+"="+keystore+"\n"+config.RecordedSigningKeyPasswordFile+"="+password+"\n")
	if !h.fit(cfgOf(t, nil), 8, plenty) {
		t.Error(h.said)
	}
	_ = os.Remove(keystore)
	if h.fit(cfgOf(t, nil), 8, plenty) {
		t.Error("fit")
	}
	saidAll(t, h.said, "which is not a file")
}

func TestAMadeKeyStopsTheRunLateAndIsSaidAtTheStart(t *testing.T) {
	h := aFitHost(t)
	if !h.fit(cfgOf(t, map[string]string{"QITS_ANDROID_SIGNING_KEY": "new", "QITS_ANDROID_SIGNING_KEY_OUT": h.temp}), 8, plenty) {
		t.Error(h.said)
	}
	saidAll(t, h.said, "stops this run after seed-deploy-release")
}

// The Java test's "another password is not taken" half needs a PKCS12 reader; what is ported is
// that the check is asked, and that its refusal stops the run.
func TestAnImportedKeyIsOpenedBeforeTheRun(t *testing.T) {
	h := aFitHost(t)
	keystore, password := keyFiles(t, h.temp)
	importing := cfgOf(t, map[string]string{"QITS_ANDROID_SIGNING_KEY": keystore, "QITS_ANDROID_SIGNING_KEY_PASSWORD_FILE": password})
	if !h.fit(importing, 8, plenty) {
		t.Error(h.said)
	}

	saved := KeystoreCheck
	defer func() { KeystoreCheck = saved }()
	KeystoreCheck = func(key config.AndroidSigningKey) string {
		return "the Android signing key " + key.Keystore + " does not open with the password in " + key.PasswordFile + ": wrong"
	}
	if h.fit(importing, 8, plenty) {
		t.Error("fit")
	}
	saidAll(t, h.said, "does not open")
}
