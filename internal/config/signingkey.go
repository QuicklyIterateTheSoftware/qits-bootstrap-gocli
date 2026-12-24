package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// SigningKeyMode is what was asked of the Android signing key.
type SigningKeyMode int

const (
	SigningKeyNone SigningKeyMode = iota
	SigningKeyImport
	SigningKeyNew
)

func (m SigningKeyMode) String() string {
	return [...]string{"NONE", "IMPORT", "NEW"}[m]
}

// SigningKeyNewWord is the option's word for "make one".
const SigningKeyNewWord = "new"

// What "new" writes into --android-signing-key-out, mode 0600.
const (
	SigningKeystoreFile = "qits-android-signing.p12"
	SigningPasswordFile = "qits-android-signing.password"
)

// The keys an earlier run records its import under in .qits-bootstrap.env
// (BootstrapState.ANDROID_SIGNING_KEY and BootstrapState.ANDROID_SIGNING_KEY_PASSWORD_FILE).
const (
	RecordedSigningKey             = "ANDROID_SIGNING_KEY"
	RecordedSigningKeyPasswordFile = "ANDROID_SIGNING_KEY_PASSWORD_FILE"
)

const (
	signingKeyOption      = "--android-signing-key (QITS_ANDROID_SIGNING_KEY)"
	signingPasswordOption = "--android-signing-key-password-file " +
		"(QITS_ANDROID_SIGNING_KEY_PASSWORD_FILE)"
	signingOutOption = "--android-signing-key-out (QITS_ANDROID_SIGNING_KEY_OUT)"
)

// AndroidSigningKey is WHAT THIS RUN WAS TOLD ABOUT THE PLATFORM'S ANDROID SIGNING KEY
// (qits-2397): --android-signing-key=<path>|new, --android-signing-key-password-file and
// --android-signing-key-out, each also QITS_*.
//
// ONE KEY FOR THE LIFE OF AN APP. Android accepts an update only when it is signed with the key
// the installed app was signed with, so a platform that loses its key, or makes a second one, can
// never update its app again. That is why a run never makes a key unless "new" was given, why a
// different key stops the run instead of replacing the stored one, and why an estate holding an
// app refuses to deploy qits-release without an answer (SigningKeyRefusal).
//
//   - <path>: import that PKCS#12 keystore, opened with the password in
//     --android-signing-key-password-file. The same key already stored is a no-op.
//   - new: keep the platform's key if it has one; otherwise make one, write it and its password
//     to --android-signing-key-out, and stop until a rerun names the files.
//
// Paths are resolved against the working directory, which is the same directory on both halves:
// the launcher mounts each at its own path (host.AndroidSigningKeyPaths).
type AndroidSigningKey struct {
	Mode SigningKeyMode
	// Keystore is the keystore to import, with SigningKeyImport.
	Keystore string
	// PasswordFile is its password's file, with SigningKeyImport.
	PasswordFile string
	// Out is where a made key is written, with SigningKeyNew.
	Out string
}

// Recorded is what an earlier run wrote down in .qits-bootstrap.env: the value under a key, or
// false when it is absent or blank. The platform's BootstrapState satisfies it.
type Recorded interface {
	Value(key string) (string, bool)
}

// AndroidSigningKeyOf is the configured answer, its syntax checked: which options go together,
// and that a named file is a file. Nothing here reads a key; that is the android-signing-key
// phase's. The error is the whole message for the person.
func AndroidSigningKeyOf(c BootstrapConfig) (AndroidSigningKey, error) {
	return ParseAndroidSigningKey(present(c.AndroidSigningKey), present(c.AndroidSigningKeyPasswordFile),
		present(c.AndroidSigningKeyOut))
}

// ParseAndroidSigningKey is the check on the three values, "" being absent.
func ParseAndroidSigningKey(key, passwordFile, out string) (AndroidSigningKey, error) {
	if key == "" {
		var stray []string
		if passwordFile != "" {
			stray = append(stray, signingPasswordOption)
		}
		if out != "" {
			stray = append(stray, signingOutOption)
		}
		if len(stray) > 0 {
			return AndroidSigningKey{}, errors.New(strings.Join(stray, " and ") +
				" only mean something with " + signingKeyOption + ": pass --android-signing-key=<path> " +
				"to import a keystore, or --android-signing-key=new to make one.")
		}
		return AndroidSigningKey{}, nil
	}
	if key == SigningKeyNewWord {
		if passwordFile != "" {
			return AndroidSigningKey{}, errors.New(signingPasswordOption + " belongs to a keystore path; with " +
				"--android-signing-key=new the platform makes the password and writes it to " +
				signingOutOption + ".")
		}
		if out == "" {
			return AndroidSigningKey{}, errors.New("--android-signing-key=new needs " + signingOutOption +
				": the directory the made key and its password are written to.")
		}
		dir := absClean(out)
		if info, err := os.Stat(dir); err == nil && !info.IsDir() {
			return AndroidSigningKey{}, errors.New(signingOutOption + " is " + dir + ", which is not a " +
				"directory.")
		}
		return AndroidSigningKey{Mode: SigningKeyNew, Out: dir}, nil
	}
	if out != "" {
		return AndroidSigningKey{}, errors.New(signingOutOption + " belongs to --android-signing-key=new; a " +
			"keystore path is imported and nothing is written.")
	}
	if passwordFile == "" {
		return AndroidSigningKey{}, errors.New("--android-signing-key=" + key + " needs " + signingPasswordOption +
			": the file holding the keystore's password.")
	}
	return importedSigningKey(key, passwordFile, signingKeyOption, signingPasswordOption)
}

// AskedAndroidSigningKey is what this run was told, or else the import an earlier run recorded in
// .qits-bootstrap.env — what both halves act on: the launcher mounts it, the phases settle it.
func AskedAndroidSigningKey(c BootstrapConfig, recorded Recorded) (AndroidSigningKey, error) {
	given, err := AndroidSigningKeyOf(c)
	if err != nil {
		return AndroidSigningKey{}, err
	}
	if given.Mode != SigningKeyNone || recorded == nil {
		return given, nil
	}
	keystore, ok1 := recorded.Value(RecordedSigningKey)
	password, ok2 := recorded.Value(RecordedSigningKeyPasswordFile)
	if ok1 && ok2 {
		return RecordedAndroidSigningKey(keystore, password)
	}
	return AndroidSigningKey{}, nil
}

// RecordedAndroidSigningKey is the import an earlier run recorded in .qits-bootstrap.env, used
// when this run was told nothing: a clean rebuild then imports the same key again rather than
// refusing.
func RecordedAndroidSigningKey(keystore, passwordFile string) (AndroidSigningKey, error) {
	return importedSigningKey(keystore, passwordFile,
		"the recorded ANDROID_SIGNING_KEY", "the recorded ANDROID_SIGNING_KEY_PASSWORD_FILE")
}

func importedSigningKey(keystore, passwordFile, keyName, passwordName string) (AndroidSigningKey, error) {
	ks := absClean(keystore)
	pw := absClean(passwordFile)
	if !isFile(ks) {
		return AndroidSigningKey{}, errors.New(keyName + " is " + ks + ", which is not a file. " +
			"Name a PKCS#12 keystore, or pass --android-signing-key=new to make one.")
	}
	if !isFile(pw) {
		return AndroidSigningKey{}, errors.New(passwordName + " is " + pw + ", which is not a " +
			"file.")
	}
	return AndroidSigningKey{Mode: SigningKeyImport, Keystore: ks, PasswordFile: pw}, nil
}

// SigningKeyRefusal is the words a run on an estate holding an Android app stops with when it was
// told nothing — before qits-release deploys, since nothing can be signed without a key.
func SigningKeyRefusal(repository string) string {
	return "the estate holds an Android app (" + repository + "): pass " +
		"--android-signing-key=<path> to reuse its key, or --android-signing-key=new to " +
		"make one. Apps signed with one key can never be updated by another."
}

// StopAfterNew is the words "new" stops with once it has written the made key.
func (k AndroidSigningKey) StopAfterNew() string {
	return "copy both files somewhere safe outside this machine, then run again with " +
		"--android-signing-key=" + filepath.Join(k.Out, SigningKeystoreFile) +
		" --android-signing-key-password-file=" + filepath.Join(k.Out, SigningPasswordFile) +
		". In .env, set QITS_ANDROID_SIGNING_KEY and " +
		"QITS_ANDROID_SIGNING_KEY_PASSWORD_FILE to those two paths instead, and delete " +
		"QITS_ANDROID_SIGNING_KEY_OUT, which is refused beside a path."
}

// Mounts is the files the launcher has to mount for this answer, at their own paths.
func (k AndroidSigningKey) Mounts() []string {
	switch k.Mode {
	case SigningKeyImport:
		return []string{k.Keystore, k.PasswordFile}
	case SigningKeyNew:
		return []string{k.Out}
	}
	return nil
}

func present(value string) string { return strings.TrimSpace(value) }

// StateFile is the run's recorded state, at the root of the wrapper (BootstrapState.FILE_NAME).
const StateFile = ".qits-bootstrap.env"

// RecordedValues is .qits-bootstrap.env as read: KEY=value lines, '#' comments, surrounding
// quotes taken off. It is the reading half of the platform's BootstrapState, which the platform
// port owns (TODO(qits-4295): use BootstrapState once it is ported); the launcher and its host
// checks read nothing else of it.
type RecordedValues map[string]string

// Value is the recorded value, or false when it is absent or blank.
func (r RecordedValues) Value(key string) (string, bool) {
	v, ok := r[key]
	return v, ok && strings.TrimSpace(v) != ""
}

// ReadRecorded reads the state file; an absent one holds nothing.
func ReadRecorded(path string) (RecordedValues, error) {
	values := RecordedValues{}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return values, nil
	}
	if err != nil {
		return nil, err
	}
	for _, line := range lineBreaks.Split(string(data), -1) {
		text := strings.TrimSpace(line)
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		if eq := strings.Index(text, "="); eq > 0 {
			values[strings.TrimSpace(text[:eq])] = unquoteRecorded(strings.TrimSpace(text[eq+1:]))
		}
	}
	return values, nil
}

func unquoteRecorded(value string) string {
	if len(value) >= 2 && (value[0] == '"' && value[len(value)-1] == '"' ||
		value[0] == '\'' && value[len(value)-1] == '\'') {
		return value[1 : len(value)-1]
	}
	return value
}
