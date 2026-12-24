package host

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// What the launcher says of its host before anything is built (qits-4837).

const plenty = 500_000_000_000

type fitHost struct {
	t       *testing.T
	temp    string
	root    string
	wrapper string
	volumes map[string]bool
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
	d := keytoolDocker(h.t)
	d.volumes = h.volumes
	fit, err := HostFit(context.Background(), cfg, h.wrapper, h.root, cpus, free, d, &out)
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

// keyFiles is the README's own keytool command, run as it is written there (the Java README's
// Trial section), with the host's keytool — as the Java test ran it with its JVM's. A machine
// with no keytool skips the test.
func keyFiles(t *testing.T, dir string) (string, string) {
	t.Helper()
	if _, err := exec.LookPath("keytool"); err != nil {
		t.Skip("no keytool on this machine")
	}
	keystore := filepath.Join(dir, "qits-android-signing.p12")
	password := filepath.Join(dir, "qits-android-signing.password")
	write(t, password, "0123456789abcdef\n")
	readme := exec.Command("sh", "-c", "keytool -genkeypair -storetype PKCS12 -keystore qits-android-signing.p12 \\\n"+
		"  -storepass:file qits-android-signing.password \\\n"+
		"  -alias qits -keyalg RSA -keysize 4096 -validity 18250 -dname \"CN=qits\"")
	readme.Dir = dir
	if output, err := readme.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	return keystore, password
}

// keytoolDocker is a daemon that runs the keystore check's container as the host's keytool would:
// the argv after the image, the mounted keystore at its host path, the password from the
// environment the docker client was given. Every other command answers OK.
func keytoolDocker(t *testing.T) *keytoolDaemon { return &keytoolDaemon{t: t} }

type keytoolDaemon struct {
	fakeDocker
	t *testing.T
}

func (k *keytoolDaemon) Run(ctx context.Context, cmd *proc.Cmd, out func(string)) proc.ProcessResult {
	argv := cmd.Argv()
	image := slices.Index(argv, KeystoreImage)
	if image < 0 {
		return k.fakeDocker.Run(ctx, cmd, out)
	}
	mount := argv[slices.Index(argv, "-v")+1]
	host := strings.TrimSuffix(mount, ":"+keystoreMounted+":ro")
	args := append([]string(nil), argv[image+1:]...)
	for i, arg := range args {
		if arg == keystoreMounted {
			args[i] = host
		}
	}
	keytool := exec.CommandContext(ctx, "keytool", args...)
	keytool.Env = append(os.Environ(), KeystorePasswordEnv+"="+cmd.Env()[KeystorePasswordEnv])
	output, err := keytool.CombinedOutput()
	code := 0
	if err != nil {
		code = 1
	}
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	return proc.ProcessResult{ExitCode: code, Captured: lines, Tail: lines}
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

// An imported key is opened before the run, as qits-release opens it — and another password is not
// taken (Java: anImportedKeyIsOpenedBeforeTheRun).
func TestAnImportedKeyIsOpenedBeforeTheRun(t *testing.T) {
	h := aFitHost(t)
	keystore, password := keyFiles(t, h.temp)
	importing := cfgOf(t, map[string]string{"QITS_ANDROID_SIGNING_KEY": keystore, "QITS_ANDROID_SIGNING_KEY_PASSWORD_FILE": password})
	if !h.fit(importing, 8, plenty) {
		t.Error(h.said)
	}

	write(t, password, "another password\n")
	if h.fit(importing, 8, plenty) {
		t.Error("fit")
	}
	saidAll(t, h.said, "does not open", "keystore password was incorrect")
}

// The check's container: the keystore read-only at a path of its own, no network, and the
// password by name — never on the command line.
func TestTheKeystoreIsListedInAContainerWithThePasswordByName(t *testing.T) {
	argv, err := KeystoreListArgv("/home/someone/qits-android-signing.p12")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"docker", "run", "--rm", "--network", "none", "-e", KeystorePasswordEnv,
		"-v", "/home/someone/qits-android-signing.p12:/qits/keystore.p12:ro", "--entrypoint", "keytool",
		KeystoreImage, "-list", "-v", "-storetype", "PKCS12", "-keystore", "/qits/keystore.p12",
		"-storepass:env", KeystorePasswordEnv}
	if !slices.Equal(argv, want) {
		t.Errorf("got  %q\nwant %q", argv, want)
	}

	var ran *proc.Cmd
	d := &recordingDocker{run: func(cmd *proc.Cmd) proc.ProcessResult {
		ran = cmd
		return proctest.OK("Your keystore contains 1 entry", "Entry type: PrivateKeyEntry", "Certificate chain length: 1")
	}}
	dir := t.TempDir()
	keystore, password := filepath.Join(dir, "k.p12"), filepath.Join(dir, "k.password")
	write(t, keystore, "x")
	write(t, password, "s3cret\r\n")
	if refusal := KeystoreCheck(context.Background(), d, config.AndroidSigningKey{Mode: config.SigningKeyImport,
		Keystore: keystore, PasswordFile: password}); refusal != "" {
		t.Fatal(refusal)
	}
	if got := ran.Env()[KeystorePasswordEnv]; got != "s3cret" {
		t.Errorf("password %q", got)
	}
	if strings.Contains(strings.Join(ran.Argv(), " "), "s3cret") {
		t.Error("the password is on the command line")
	}
}

type recordingDocker struct {
	fakeDocker
	run func(*proc.Cmd) proc.ProcessResult
}

func (r *recordingDocker) Run(_ context.Context, cmd *proc.Cmd, _ func(string)) proc.ProcessResult {
	return r.run(cmd)
}

// What keytool -list -v says, as the host's keytool 25 said it, and the verdict the Java check
// would have reached on the same store.
func TestKeystoreVerdict(t *testing.T) {
	ok := func(lines ...string) proc.ProcessResult { return proctest.OK(lines...) }
	cases := []struct {
		name   string
		listed proc.ProcessResult
		usable bool
		reason string
	}{
		{"one key and its one certificate", ok("Keystore type: PKCS12", "Keystore provider: SUN", "",
			"Your keystore contains 1 entry", "", "Alias name: qits", "Creation date: Dec 24, 2026",
			"Entry type: PrivateKeyEntry", "Certificate chain length: 1", "Certificate[1]:"), true, ""},
		{"two keys", ok("Your keystore contains 2 entries", "Alias name: qits-release",
			"Entry type: PrivateKeyEntry", "Certificate chain length: 1", "Alias name: two",
			"Entry type: PrivateKeyEntry", "Certificate chain length: 1"), false, ""},
		{"a certificate and no key", ok("Your keystore contains 1 entry", "Alias name: tc",
			"Entry type: trustedCertEntry"), false, ""},
		{"a chain of two", ok("Your keystore contains 1 entry", "Entry type: PrivateKeyEntry",
			"Certificate chain length: 2"), false, ""},
		{"the wrong password", proctest.Failed("keytool error: java.io.IOException: keystore password was incorrect",
			"java.io.IOException: keystore password was incorrect",
			"\tat java.base/sun.security.pkcs12.PKCS12KeyStore.engineLoad(PKCS12KeyStore.java:2041)"),
			false, "keystore password was incorrect"},
		{"no keystore at all", proctest.Failed("keytool error: java.io.EOFException", "java.io.EOFException"),
			false, "java.io.EOFException"},
		{"keytool never ran", proctest.Failed("Unable to find image 'eclipse-temurin:21-jre-alpine' locally",
			"docker: Error response from daemon: pull access denied."), false,
			"docker: Error response from daemon: pull access denied."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			usable, reason := KeystoreVerdict(c.listed)
			if usable != c.usable || reason != c.reason {
				t.Errorf("got (%v, %q), want (%v, %q)", usable, reason, c.usable, c.reason)
			}
		})
	}
}
