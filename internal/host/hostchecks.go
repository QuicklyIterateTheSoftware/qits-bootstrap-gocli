package host

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-integrations-golib/docker"
)

// What a run needs of its host and would otherwise miss hours in (qits-4837). The launcher asks,
// because it runs on the host: the payload is a container, with a filesystem and a
// /etc/resolv.conf of its own. Every refusal is found before the first one is printed, so a person
// corrects them in one go.

const (
	// AndroidApp is the Android app of the platform's own estate, whose release needs a signing
	// key.
	AndroidApp = "qits-landing-kotlinapp"
	// DiskGB is an estimate and no measurement, so less than this is a warning and never a
	// refusal.
	DiskGB = 200
	// CPUs: qits-buildkitd is created with --cpuset-cpus 0-3, which docker refuses below.
	CPUs = 4

	gb = 1_000_000_000
)

// HostRefusals is why this host cannot finish a bootstrap, one entry per reason. root is /.
func HostRefusals(root string, cpus int) []string {
	var refusals []string
	if cpus < CPUs {
		refusals = append(refusals, fmt.Sprintf("this machine has %d CPUs, and the build container is pinned to "+
			"%d. Use a machine with %d or more; 8 are advised.", cpus, CPUs, CPUs))
	}
	if _, err := os.Stat(filepath.Join(root, "dev/net/tun")); err != nil {
		refusals = append(refusals, "this machine has no /dev/net/tun, and host-join needs it for the "+
			"platform's private network. Try `sudo modprobe tun`. A container such as LXC "+
			"needs the device passed through by its host.")
	}
	if !splitDNS(root) {
		refusals = append(refusals, "this machine does not look names up through systemd-resolved. Docker then cannot "+
			"find the platform's private registry, and the first image pull through the "+
			"tunnel fails. There is no way without it. On Debian or Ubuntu:\n"+
			"  sudo apt-get install -y systemd-resolved\n"+
			"  sudo systemctl enable --now systemd-resolved\n"+
			"  sudo ln -sf /run/systemd/resolve/stub-resolv.conf /etc/resolv.conf\n"+
			"  sudo systemctl restart docker\n"+
			"  resolvectl query github.com\n"+
			"If the last one finds nothing, write `DNS=<your provider's nameserver>` under "+
			"[Resolve] in /etc/systemd/resolved.conf and run "+
			"`sudo systemctl restart systemd-resolved`.")
	}
	return refusals
}

var stubResolver = regexp.MustCompile(`^nameserver\s+127\.0\.0\.5[34]$`)

// splitDNS: do the lookups of the host's docker daemon go through systemd-resolved? It sends the
// platform's names, and only those, into the tunnel (qits-node-tunnel's splitDNS, which asks for
// the same directory). Until the train has deployed qits-egress, qits-dns cannot write the
// registry's private address into the public zone, so no other resolver knows it. A resolved that
// runs beside an /etc/resolv.conf naming other servers is not asked.
func splitDNS(root string) bool {
	if info, err := os.Stat(filepath.Join(root, "run/systemd/resolve")); err != nil || !info.IsDir() {
		return false
	}
	data, err := os.ReadFile(filepath.Join(root, "etc/resolv.conf"))
	if err != nil {
		return false
	}
	for _, line := range regexp.MustCompile(`\r\n|\r|\n`).Split(string(data), -1) {
		if stubResolver.MatchString(strings.TrimSpace(line)) {
			return true
		}
	}
	return false
}

// KeystoreCheck opens an imported Android signing key as qits-release opens it hours later — its
// password, one key, one certificate — and answers the refusal, or "" when it is usable. Java:
// HostChecks.unusable, on java.security.KeyStore("PKCS12"). A variable so a test can answer
// instead of a daemon.
//
// IT IS THE JDK'S OWN KEYSTORE THAT OPENS IT, IN A CONTAINER ON THE HOST'S DAEMON. Go's standard
// library has no PKCS#12 reader and this CLI requires no module that has one, so the check runs
// `keytool -list -v` — the same java.security.KeyStore("PKCS12") the Java check loaded in-process —
// in KeystoreImage. On the host, because that is where the Java check ran: before the payload image
// is built, so a key that does not open costs no build. In a container rather than a host keytool
// or openssl because the host is only promised docker and git; and keytool rather than `openssl
// pkcs12` because OpenSSL 3 refuses the legacy-encrypted stores older JDKs wrote, which the Java
// check opened, and it has no notion of an alias or an entry's kind to count.
//
// The keystore is mounted read-only and the container has no network. The password never reaches
// an argv: it is in the docker client's environment, passed on by name (-e KEY) and read with
// -storepass:env, and masked in anything the runner logs.
var KeystoreCheck = func(ctx context.Context, d Docker, key config.AndroidSigningKey) string {
	notOpened := func(reason string) string {
		return "the Android signing key " + key.Keystore + " does not open with the password in " +
			key.PasswordFile + ": " + reason
	}
	text, err := os.ReadFile(key.PasswordFile)
	if err != nil {
		return notOpened(err.Error())
	}
	if _, err := os.Stat(key.Keystore); err != nil {
		return notOpened(err.Error())
	}
	keystore, err := filepath.Abs(key.Keystore)
	if err != nil {
		return notOpened(err.Error())
	}
	password := keystorePasswordEnd.ReplaceAllString(string(text), "")
	argv, err := KeystoreListArgv(keystore)
	if err != nil {
		return notOpened(err.Error())
	}
	cmd := proc.CmdOf(argv).WithEnv(KeystorePasswordEnv, password).WithTimeout(10 * time.Minute)
	if password != "" {
		cmd.Mask(password)
	}
	listed := d.Run(ctx, cmd, nil)
	usable, reason := KeystoreVerdict(listed)
	switch {
	case reason != "":
		return notOpened(reason)
	case !usable:
		return "the Android signing key " + key.Keystore + " must hold exactly one private key and its one certificate."
	}
	return ""
}

// KeystoreImage is the image keytool runs in: a JRE, whose keytool is the JDK's PKCS#12 KeyStore.
const KeystoreImage = "eclipse-temurin:21-jre-alpine"

// KeystorePasswordEnv carries the keystore's password into the container, by name.
const KeystorePasswordEnv = "QITS_ANDROID_SIGNING_KEY_PASSWORD"

// keystoreMounted is where the keystore is, inside the container.
const keystoreMounted = "/qits/keystore.p12"

// keystorePasswordEnd is the Java's replaceAll("[\\r\\n]+$", ""): the line end a password file
// was saved with is not part of the password.
var keystorePasswordEnd = regexp.MustCompile(`[\r\n]+$`)

// KeystoreListArgv is `docker run --rm --network none -e <KeystorePasswordEnv> -v
// <keystore>:/qits/keystore.p12:ro --entrypoint keytool <KeystoreImage> -list -v -storetype PKCS12
// -keystore /qits/keystore.p12 -storepass:env <KeystorePasswordEnv>`.
func KeystoreListArgv(keystore string) ([]string, error) {
	return platform.DockerHostRunArgv(docker.HostRunRemovedSpec(KeystoreImage).
		Network("none").
		EnvName(KeystorePasswordEnv).
		Volume(keystore+":"+keystoreMounted+":ro").
		Entrypoint("keytool").
		Args("-list", "-v", "-storetype", "PKCS12", "-keystore", keystoreMounted,
			"-storepass:env", KeystorePasswordEnv).
		Build())
}

var (
	keystoreEntries   = regexp.MustCompile(`^Your keystore contains (\d+) entr(y|ies)$`)
	keystoreEntryType = regexp.MustCompile(`^Entry type: (\S+)$`)
	keystoreChain     = regexp.MustCompile(`^Certificate chain length: (\d+)$`)
	keystoreError     = regexp.MustCompile(`^keytool error: (?:[\w.$]+Exception|[\w.$]+Error)(?:: (.*))?$`)
)

// KeystoreVerdict reads what `keytool -list -v` said: usable is the Java check's "one alias, a key
// entry, a chain of one certificate"; reason is why the store did not open — keytool's own message,
// which is the Java exception's — or "" when it did. A run that never got to keytool (the image did
// not pull, the daemon refused) did not open the store either, and says so in its last words.
func KeystoreVerdict(listed proc.ProcessResult) (usable bool, reason string) {
	entries, keyEntries, chainOfOne := -1, 0, 0
	for _, line := range listed.Captured {
		line = strings.TrimSpace(line)
		if m := keystoreError.FindStringSubmatch(line); m != nil {
			if strings.TrimSpace(m[1]) != "" {
				return false, strings.TrimSpace(m[1])
			}
			// An exception with no message: the Java getMessage() was null. Its kind says more.
			return false, strings.TrimPrefix(line, "keytool error: ")
		}
		if m := keystoreEntries.FindStringSubmatch(line); m != nil {
			fmt.Sscan(m[1], &entries)
		}
		if m := keystoreEntryType.FindStringSubmatch(line); m != nil && m[1] == "PrivateKeyEntry" {
			keyEntries++
		}
		if m := keystoreChain.FindStringSubmatch(line); m != nil && m[1] == "1" {
			chainOfOne++
		}
	}
	if !listed.OK() || entries < 0 {
		words := strings.TrimSpace(listed.TailText(1))
		if words == "" {
			words = fmt.Sprintf("keytool did not run (exit %d)", listed.ExitCode)
		}
		return false, words
	}
	return entries == 1 && keyEntries == 1 && chainOfOne == 1, ""
}

// KeyRefusal is why the Android signing key would stop this run, or "". Whether an estate holds an
// app is read off its checkouts by android-signing-key-check; before there are any, this knows the
// platform's own app by name, in the wrapper's .gitmodules or, on a cold start, in the default
// org. Any other estate is left to that phase.
func KeyRefusal(ctx context.Context, cfg config.BootstrapConfig, wrapper string, d Docker) (string, error) {
	recorded := platform.NewBootstrapState(filepath.Join(wrapper, platform.BootstrapStateFileName))
	if err := recorded.Read(); err != nil {
		return "", err
	}
	key, err := config.AskedAndroidSigningKey(cfg, recorded)
	if err != nil {
		return err.Error(), nil
	}
	switch key.Mode {
	case config.SigningKeyNew:
		return "", nil
	case config.SigningKeyImport:
		return KeystoreCheck(ctx, d, key), nil
	}
	var app bool
	if info, err := os.Stat(filepath.Join(wrapper, config.GitModulesFile)); err == nil && info.Mode().IsRegular() {
		app = config.DeclaresAny(wrapper, []string{AndroidApp})
	} else {
		app = cfg.OrgURL == config.ORGURL
	}
	if app {
		return config.SigningKeyRefusal(AndroidApp) + " The README's Trial section has the commands that make one.", nil
	}
	return "", nil
}

// LostStateRefusal is why the databases on this host would refuse this run, or "" (qits-5130): the
// postgres volume is there, and its superuser password is neither recorded nor given. A run would
// make a new password, record it and stop at seed-postgres, and from then on the state file would
// look whole. The line is asked for and not the file, because seed-postgres writes the line before
// it makes the volume: a run that stopped early is never refused.
//
// It only reads. unwrap does not ask it, because unwrap is one of the ways out.
func LostStateRefusal(ctx context.Context, cfg config.BootstrapConfig, wrapper string, d Docker) (string, error) {
	if _, given := cfg.Lookup(platform.PgSuperuserPasswordProperty); given {
		return "", nil
	}
	recorded := platform.NewBootstrapState(filepath.Join(absolute(wrapper), platform.BootstrapStateFileName))
	if err := recorded.Read(); err != nil {
		return "", err
	}
	if _, kept := recorded.Value(platform.PgSuperuserPasswordKey); kept {
		return "", nil
	}
	volume := model.DataVolume(model.PrivatePostgres)
	if !d.VolumeExists(ctx, volume) {
		return "", nil
	}
	return "the volume " + volume + " holds the databases of an earlier bootstrap, and " +
		recorded.File() + " does not hold their password (" + platform.PgSuperuserPasswordKey +
		"). The databases do not accept a new one. " +
		platform.LostStateWaysOut(recorded.File(), cfg.EnvName, volume), nil
}

// Warnings is what a person should know before the run starts and may decide to go on with.
func Warnings(cfg config.BootstrapConfig, wrapper string, freeBytes int64) []string {
	var warnings []string
	// On a rerun the platform itself fills the disk, and the key was made or is about to be.
	if _, err := os.Stat(filepath.Join(wrapper, platform.BootstrapStateFileName)); err == nil {
		return warnings
	}
	if freeBytes < DiskGB*gb {
		warnings = append(warnings, fmt.Sprintf("docker has %d GB of free disk. A bootstrap is "+
			"estimated to need about %d GB; that figure is not measured.", freeBytes/gb, DiskGB))
	}
	if key, err := config.AndroidSigningKeyOf(cfg); err == nil && key.Mode == config.SigningKeyNew {
		warnings = append(warnings, "QITS_ANDROID_SIGNING_KEY=new stops this run after seed-deploy-release, "+
			"hours in, until you run again with the key it made. A key you make "+
			"yourself beforehand avoids that stop: see the README's Trial section.")
	}
	return warnings
}

// FreeBytes is the free bytes where docker keeps its data, or of the nearest directory above it.
func FreeBytes(dockerRoot string) (int64, error) {
	dir := dockerRoot
	if strings.TrimSpace(dir) == "" {
		dir = "/"
	}
	dir = absolute(dir)
	for {
		if _, err := os.Stat(dir); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return usableBytes(dir)
}
