package host

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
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
// HostChecks.unusable, on java.security.KeyStore("PKCS12").
//
// TODO(qits-4295): no PKCS12 reader in the standard library or the modules this CLI may require
// (golang.org/x/crypto/pkcs12 is not one of them), so the default checks only that both files
// read. The Java refusals were "the Android signing key <keystore> must hold exactly one private
// key and its one certificate." and "the Android signing key <keystore> does not open with the
// password in <password file>: <reason>".
var KeystoreCheck = func(key config.AndroidSigningKey) string {
	if _, err := os.ReadFile(key.PasswordFile); err != nil {
		return "the Android signing key " + key.Keystore + " does not open with the password in " +
			key.PasswordFile + ": " + err.Error()
	}
	if _, err := os.ReadFile(key.Keystore); err != nil {
		return "the Android signing key " + key.Keystore + " does not open with the password in " +
			key.PasswordFile + ": " + err.Error()
	}
	return ""
}

// KeyRefusal is why the Android signing key would stop this run, or "". Whether an estate holds an
// app is read off its checkouts by android-signing-key-check; before there are any, this knows the
// platform's own app by name, in the wrapper's .gitmodules or, on a cold start, in the default
// org. Any other estate is left to that phase.
func KeyRefusal(cfg config.BootstrapConfig, wrapper string) (string, error) {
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
		return KeystoreCheck(key), nil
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
