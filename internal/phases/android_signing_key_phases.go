package phases

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// androidSigningKeyPhases is THE PLATFORM'S ANDROID SIGNING KEY (qits-2397): two phases, one early
// and one once qits-release answers. Java: phases.AndroidSigningKeyPhases.
//
// AN APP SIGNED WITH ONE KEY CAN NEVER BE UPDATED BY ANOTHER, so a run never makes a key unless it
// was given "new", never replaces a stored one, and refuses up front when the estate holds an
// Android app and nobody said which key it is signed with. See config.AndroidSigningKey for the
// options.
type androidSigningKeyPhases struct {
	boot     *Boot
	generate func(domain string, now time.Time) (generatedAndroidKeystore, error)
}

func newAndroidSigningKeyPhases(b *Boot) *androidSigningKeyPhases {
	return &androidSigningKeyPhases{boot: b}
}

// check is THE REFUSAL, AT THE EARLIEST POINT IT CAN BE KNOWN: right after the checkouts exist,
// because whether the estate holds an app is read off them. Hours before qits-release deploys,
// which is the last point it must be known by — nothing can be signed without a key.
func (a *androidSigningKeyPhases) check() engine.Phase {
	return engine.Phase{ID: "android-signing-key-check", Title: "an Android app needs its signing key named",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			e, err := a.boot.Estate(ctx)
			if err != nil {
				return err
			}
			apps := e.AndroidApps()
			recorded, err := a.recorded()
			if err != nil {
				return err
			}
			asked, err := a.asked(recorded)
			if err != nil {
				return err
			}
			if len(apps) == 0 {
				note := "no Android app"
				if asked.Mode != config.SigningKeyNone {
					note += "; the key is settled anyway"
				}
				pc.Note(note)
				return nil
			}
			pc.Log("  Android apps: " + strings.Join(apps, ", "))
			if asked.Mode == config.SigningKeyNone {
				return errors.New(config.SigningKeyRefusal(strings.Join(apps, ", ")))
			}
			if asked.Mode == config.SigningKeyNew {
				pc.Note("new")
			} else {
				pc.Note("import " + filepath.Base(asked.Keystore))
			}
			return nil
		}}
}

// settle is SETTLE THE KEY, ONCE qits-release ANSWERS: after its seed deploy, whose settings carry
// the sealing key every signing-key door needs.
func (a *androidSigningKeyPhases) settle() engine.Phase {
	return engine.Phase{ID: "android-signing-key", Title: "qits-release: the Android signing key",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			recorded, err := a.recorded()
			if err != nil {
				return err
			}
			asked, err := a.asked(recorded)
			if err != nil {
				return err
			}
			switch asked.Mode {
			case config.SigningKeyImport:
				return a.importKey(ctx, pc, asked, recorded)
			case config.SigningKeyNew:
				return a.newKey(ctx, pc, asked)
			default:
				pc.Note("none asked for")
				return nil
			}
		}}
}

func (a *androidSigningKeyPhases) asked(recorded *platform.BootstrapState) (config.AndroidSigningKey, error) {
	return config.AskedAndroidSigningKey(a.boot.Config, recorded)
}

func (a *androidSigningKeyPhases) recorded() (*platform.BootstrapState, error) {
	recorded := platform.NewBootstrapState(filepath.Join(a.boot.State.WrapperDir, platform.BootstrapStateFileName))
	if err := recorded.Read(); err != nil {
		return nil, err
	}
	return recorded, nil
}

func (a *androidSigningKeyPhases) importKey(ctx context.Context, pc engine.PhaseContext,
	asked config.AndroidSigningKey, recorded *platform.BootstrapState) error {
	keystore, err := os.ReadFile(asked.Keystore)
	if err != nil {
		return err
	}
	passwordText, err := os.ReadFile(asked.PasswordFile)
	if err != nil {
		return err
	}
	password := strings.TrimRight(string(passwordText), "\r\n")
	pc.Status("importing " + asked.Keystore)
	answer, err := a.boot.Release.ImportSigningKey(ctx, base64.StdEncoding.EncodeToString(keystore), password)
	if err != nil {
		return err
	}
	fingerprint := androidSigningKeyFingerprint(answer)
	switch answer.Status {
	case 201:
		pc.Log("  imported " + asked.Keystore + ": " + fingerprint)
	case 200:
		pc.Log("  the platform holds this key already: " + fingerprint)
	case 409:
		return errors.New("the platform holds a different Android signing key than " + asked.Keystore +
			": " + androidSigningKeyMessage(answer) + " A key is never replaced. Pass the keystore the " +
			"platform's key came from, or none to keep it.")
	default:
		return errors.New("qits-release refused the Android signing key " + asked.Keystore + ": " +
			androidSigningKeyProblem(answer))
	}
	// Remembered so a run told nothing — a clean rebuild — imports the same key again.
	recorded.Put(config.RecordedSigningKey, asked.Keystore)
	recorded.Put(config.RecordedSigningKeyPasswordFile, asked.PasswordFile)
	if err := recorded.Write(); err != nil {
		return err
	}
	pc.Note(fingerprint)
	return nil
}

func (a *androidSigningKeyPhases) newKey(ctx context.Context, pc engine.PhaseContext, asked config.AndroidSigningKey) error {
	stored, err := a.boot.Release.SigningKey(ctx)
	if err != nil {
		return err
	}
	if stored.Status == 200 {
		androidSigningKeyKeep(pc, androidSigningKeyFingerprint(stored))
		return nil
	}
	if stored.Status != 404 {
		return errors.New("qits-release did not say whether it holds an Android signing key: " +
			androidSigningKeyProblem(stored))
	}
	out := asked.Out
	keystoreFile := filepath.Join(out, config.SigningKeystoreFile)
	passwordFile := filepath.Join(out, config.SigningPasswordFile)
	for _, existing := range []string{keystoreFile, passwordFile} {
		if _, err := os.Stat(existing); err == nil {
			return errors.New("refusing to overwrite existing " + existing +
				": move it aside before running with --android-signing-key=new, or pass --android-signing-key=" +
				keystoreFile + " --android-signing-key-password-file=" + passwordFile + " to import it")
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	pc.Status("making the Android signing key")
	generate := a.generate
	if generate == nil {
		generate = func(domain string, now time.Time) (generatedAndroidKeystore, error) {
			return generateAndroidSigningKey(domain, androidSigningKeyBits, now)
		}
	}
	ks, err := generate(strings.TrimSpace(a.boot.Config.Domain), time.Now())
	if err != nil {
		return fmt.Errorf("making the Android signing key: %w", err)
	}
	if err := os.MkdirAll(out, 0o777); err != nil {
		return err
	}
	if err := androidSigningKeyWritePrivate(keystoreFile, ks.PKCS12); err != nil {
		return err
	}
	if err := androidSigningKeyWritePrivate(passwordFile, []byte(ks.Password)); err != nil {
		_ = os.Remove(keystoreFile)
		return err
	}
	pc.Status("importing the made Android signing key")
	imported, err := a.boot.Release.ImportSigningKey(ctx, base64.StdEncoding.EncodeToString(ks.PKCS12), ks.Password)
	if err != nil {
		return err
	}
	if imported.Status == 409 {
		// Made by somebody else since the read above: remove the files we just wrote and keep theirs.
		_ = os.Remove(keystoreFile)
		_ = os.Remove(passwordFile)
		theirs, err := a.boot.Release.SigningKey(ctx)
		if err != nil {
			return err
		}
		if theirs.Status != 200 {
			return errors.New("qits-release holds an Android signing key already but did not describe it: " +
				androidSigningKeyProblem(theirs))
		}
		androidSigningKeyKeep(pc, androidSigningKeyFingerprint(theirs))
		return nil
	}
	if imported.Status != 201 {
		if imported.Status == 400 || imported.Status == 503 {
			_ = os.Remove(keystoreFile)
			_ = os.Remove(passwordFile)
		}
		return errors.New("qits-release did not store the Android signing key: " + androidSigningKeyProblem(imported))
	}
	fingerprint := androidSigningKeyFingerprint(imported)
	if fingerprint == "" {
		fingerprint = ks.Fingerprint
	}
	pc.Log("  made the Android signing key: " + fingerprint)
	pc.Log("  wrote " + keystoreFile + " and " + passwordFile + " (mode 0600)")
	// THE RERUN IS THE CONFIRMATION: the run goes no further until a person has the files.
	return errors.New("made the Android signing key " + fingerprint + " and wrote it to " + out + ". " +
		asked.StopAfterNew())
}

func androidSigningKeyKeep(pc engine.PhaseContext, fingerprint string) {
	pc.Log("  the platform holds an Android signing key already: " + fingerprint + " — made nothing")
	pc.Note("kept " + fingerprint)
}

// androidSigningKeyWritePrivate is owner read and write only, from the moment the file exists,
// and refuses to overwrite an existing file.
func androidSigningKeyWritePrivate(file string, content []byte) error {
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(content); err != nil {
		_ = f.Close()
		_ = os.Remove(file)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(file)
		return err
	}
	return nil
}

func androidSigningKeyFingerprint(answer api.Response) string {
	if !answer.OK() || strings.TrimSpace(answer.Body) == "" {
		return ""
	}
	return api.Text(api.Parse(answer.Body), "certificateSha256")
}

func androidSigningKeyMessage(answer api.Response) string {
	body := api.Parse(answer.Body)
	if body.IsMissing() {
		return fmt.Sprintf("HTTP %d", answer.Status)
	}
	message := api.Text(body, "message")
	if strings.TrimSpace(message) == "" {
		return fmt.Sprintf("HTTP %d", answer.Status)
	}
	return message
}

// androidSigningKeyProblem is the status and the problem's code and message — never a key, which
// no failure carries.
func androidSigningKeyProblem(answer api.Response) string {
	body := api.Parse(answer.Body)
	text := fmt.Sprintf("HTTP %d", answer.Status)
	if body.IsMissing() {
		return text
	}
	if code := api.Text(body, "code"); strings.TrimSpace(code) != "" {
		text += " " + code
	}
	if message := api.Text(body, "message"); strings.TrimSpace(message) != "" {
		text += ": " + message
	}
	return text
}
