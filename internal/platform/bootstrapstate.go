package platform

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"io/fs"
	"os"
	"regexp"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// BootstrapState is .qits-bootstrap.env: what a previous bootstrap generated and this one must not
// change — the bootstrap's own idp client secret, the postgres passwords. An older file may still
// hold a DAEMON_SHA line, the qits-ci-daemon digest; nothing reads it since qits-ci left the seed
// (qits-4058), and the merge keeps it.
//
// It is read before anything needs it, so a full rerun keeps what it issued last time.
// Regenerating the bootstrap's secret would leave this program unable to authenticate to the idp
// it seeded.
//
// ONE IDENTITY KEY, AND IT IS THE BOOTSTRAP'S. This file used to hold a secret per platform
// client. It does not any more: the seed services' clients are created against a running idp and
// their secrets recorded in qits-deployments' pd_resource registry, which is the authority for
// every application credential on this platform. See BootstrapSecret.
//
// EVERY WRITE MERGES. The file is one run's whole memory and several phases write it at different
// points, so a write that rebuilt the file from the keys its own caller happened to hold would
// delete the ones the other phases recorded. That is not theoretical: seed-postgres records the
// postgres passwords minutes before idp-bootstrap-client writes the bootstrap secret, and a
// postgres password that is on the data volume but not in this file locks the next rerun out of a
// database nothing can reset. The merge is also what leaves an old machine's retired
// IDP_SECRET_* lines alone rather than sweeping them.
//
// It satisfies config.Recorded. Java: platform.BootstrapState.
type BootstrapState struct {
	file   string
	values bootstrapStateValues
}

// bootstrapStateValues is Java's LinkedHashMap: insertion order, a re-put keeping its place.
type bootstrapStateValues struct {
	keys []string
	m    map[string]string
}

func (v *bootstrapStateValues) put(key, value string) {
	if v.m == nil {
		v.m = map[string]string{}
	}
	if _, ok := v.m[key]; !ok {
		v.keys = append(v.keys, key)
	}
	v.m[key] = value
}

const (
	// BootstrapStateFileName is the file, at the root of the wrapper.
	BootstrapStateFileName = ".qits-bootstrap.env"

	// BootstrapRegisterTokenKey is the one-time token the first account registers with.
	//
	// ITS PRESENCE IS WHAT MAKES MINTING A ONCE-PER-INSTALLATION ACT. The idp mints a fresh token
	// on every call and each one creates an admin, so a boot that minted on every rerun would
	// leave a pile of live keys to this platform behind it. Recorded here instead: a rerun finds
	// one and mints nothing.
	//
	// Delete the line to mint a fresh one — which is also the repair when the token was lost
	// before anyone used it.
	BootstrapRegisterTokenKey = "IDP_REGISTER_TOKEN"

	// BootstrapRegisterTokenEndsKey is when that token ends, as the idp said it (qits-5478). Blank or
	// missing: the idp was older and named no end.
	BootstrapRegisterTokenEndsKey = "IDP_REGISTER_TOKEN_ENDS"

	// BootstrapLocalhostTargetIDKey is THE ID OF THE TARGET THIS INSTALLATION DECLARED FOR ITS OWN
	// HOST. It is what makes a target in qits-system ours, whatever its name is (qits-4999; the
	// key keeps the name every target of a bootstrap had before, because installations carry
	// it): the bootstrap starts, restarts or re-registers only the target whose id it wrote here,
	// so a platform whose targets somebody else installed — an operator's, another host's — is
	// never given a second one by a rerun. Written the moment qits-system answers the create,
	// before the container exists. It replaced WORKSPACES_RUNNER_ID (qits-1535) and CI_RUNNER_ID
	// (qits-1547) when the target replaced this host's two runners; a line of either name left in
	// an older file is read by nothing.
	BootstrapLocalhostTargetIDKey = "LOCALHOST_TARGET_ID"

	// BootstrapSeedDeployedPrefix is WHICH APPLICATIONS RUN A SEED IMAGE UNDER A RELEASED TAG, one
	// line per application with the version it was deployed at:
	// SEED_DEPLOYED_QITS_CI=2026.930.120000.
	//
	// Written by a seed-deploy-* phase BEFORE it hands the deployer the release, and emptied by
	// the train's deploy phase once the release run's own image of that version is live. It has
	// to outlive the process, because the fact it records outlives it: once the deployer holds a
	// request for that version, a SoftwareRelease of the same version is not newer and deploys
	// nothing — so the train has to know to hand the version over again, on this run or on a
	// rerun of it.
	BootstrapSeedDeployedPrefix = "SEED_DEPLOYED_"

	// BootstrapRepoIDPrefix is WHICH STORAGE ID THE GIT HOST KEYS EACH PLATFORM REPOSITORY BY, one
	// line per repository: REPO_ID_QITS_CI=8b1f0f0e-9a0c-4c3a-9a5b-000000000001.
	//
	// IT IS RECORDED BECAUSE A RERUN THAT MINTED A DIFFERENT ONE WOULD ORPHAN EVERY BARE THIS
	// PLATFORM STANDS ON. The id is what PUT /git/<id> created and what qits-projects' row is keyed
	// by; the NAME is what everything above the seam says, the seeded histories included — those
	// are pushed to /git/<project slug>/<repoName>. The two have nothing in common
	// (model.SeedStorageID mints a uuid), so this map is the run's only memory of the pairing and
	// never a derivation anyone may repeat.
	//
	// It also survives a resumed run for the same reason the client secrets do: this file is the
	// one thing a boot carries across its own restarts.
	BootstrapRepoIDPrefix = "REPO_ID_"

	// BootstrapReleaseSealingKey is THE KEY qits-release SEALS ITS SIGNING KEY WITH (qits-2397): 32
	// random bytes, base64, written as qits-release's secret setting QITS_RELEASE_SEALING_KEY. Made
	// once, on the first run, whether or not the estate holds an Android app, so a key made later
	// always has a sealing key. A different one would leave the sealed key unreadable —
	// qits-release then refuses to start — so a rerun keeps what this file holds. When this line is
	// lost, deployment-settings reads the key back from the deployer's settings (qits-5130).
	BootstrapReleaseSealingKey = "RELEASE_SEALING_KEY"

	// BootstrapAndroidSigningKey and BootstrapAndroidSigningKeyPasswordFile are the keystore and
	// password file an earlier run imported as the Android signing key, so a run told nothing
	// imports the same key again — a clean rebuild then keeps the key its app was signed with.
	BootstrapAndroidSigningKey             = "ANDROID_SIGNING_KEY"
	BootstrapAndroidSigningKeyPasswordFile = "ANDROID_SIGNING_KEY_PASSWORD_FILE"
)

// NewBootstrapState is the state in file; nothing is read until Read.
func NewBootstrapState(file string) *BootstrapState { return &BootstrapState{file: file} }

// File is where the state lives.
func (s *BootstrapState) File() string { return s.file }

// Exists is whether the file is a regular file.
func (s *BootstrapState) Exists() bool {
	info, err := os.Stat(s.file)
	return err == nil && info.Mode().IsRegular()
}

// Read replaces what this state holds with what the file holds.
func (s *BootstrapState) Read() error {
	disk, err := s.onDisk()
	if err != nil {
		return err
	}
	s.values = disk
	return nil
}

var bootstrapStateLineBreaks = regexp.MustCompile(`\r\n|\r|\n`)

// onDisk is what the file holds right now, in the order it holds it.
func (s *BootstrapState) onDisk() (bootstrapStateValues, error) {
	var parsed bootstrapStateValues
	if !s.Exists() {
		return parsed, nil
	}
	data, err := os.ReadFile(s.file)
	if err != nil {
		return parsed, err
	}
	for _, line := range bootstrapStateLineBreaks.Split(string(data), -1) {
		text := strings.TrimSpace(line)
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		if eq := strings.Index(text, "="); eq > 0 {
			parsed.put(strings.TrimSpace(text[:eq]), bootstrapStateUnquote(strings.TrimSpace(text[eq+1:])))
		}
	}
	return parsed, nil
}

func bootstrapStateUnquote(value string) string {
	if len(value) >= 2 && (value[0] == '"' && value[len(value)-1] == '"' ||
		value[0] == '\'' && value[len(value)-1] == '\'') {
		return value[1 : len(value)-1]
	}
	return value
}

// LocalhostTargetID is the target this installation declared for its own host, if it did.
func (s *BootstrapState) LocalhostTargetID() (string, bool) {
	return s.Value(BootstrapLocalhostTargetIDKey)
}

// SeedDeployed is the version this application's seed image was deployed at, while it still runs
// it.
func (s *BootstrapState) SeedDeployed(application string) (string, bool) {
	return s.Value(BootstrapSeedDeployedPrefix + model.ClientKey(application))
}

// PutSeedDeployed records a seed deployment, or with an empty version, that it has been replaced.
func (s *BootstrapState) PutSeedDeployed(application, version string) {
	s.Put(BootstrapSeedDeployedPrefix+model.ClientKey(application), version)
}

// RepositoryID is what an earlier run seeded this repository under, if it recorded one.
func (s *BootstrapState) RepositoryID(repo string) (string, bool) {
	return s.Value(BootstrapRepoIDPrefix + model.ClientKey(repo))
}

// PutRepositoryID records the storage id of one repository for the next Write.
func (s *BootstrapState) PutRepositoryID(repo, storageID string) {
	s.Put(BootstrapRepoIDPrefix+model.ClientKey(repo), storageID)
}

// ReleaseSealingKey is the recorded sealing key, or a new one made from random (crypto/rand's
// Reader when nil) and written at once — before any setting carries it, so no rerun can make a
// second.
func (s *BootstrapState) ReleaseSealingKey(random io.Reader) (string, error) {
	if kept, ok := s.Value(BootstrapReleaseSealingKey); ok {
		return kept, nil
	}
	if random == nil {
		random = rand.Reader
	}
	bytes := make([]byte, 32)
	if _, err := io.ReadFull(random, bytes); err != nil {
		return "", err
	}
	made := base64.StdEncoding.EncodeToString(bytes)
	s.Put(BootstrapReleaseSealingKey, made)
	if err := s.Write(); err != nil {
		return "", err
	}
	return made, nil
}

// RegisterToken is what a previous run minted, if it minted one.
func (s *BootstrapState) RegisterToken() (string, bool) { return s.Value(BootstrapRegisterTokenKey) }

// RegisterTokenEnds is when the recorded register token ends, "" when that is not known.
func (s *BootstrapState) RegisterTokenEnds() string {
	ends, _ := s.Value(BootstrapRegisterTokenEndsKey)
	return ends
}

// BootstrapSecret is THE ONE CLIENT SECRET THIS FILE STILL HOLDS, under the unchanged
// IDP_SECRET_<clientKey> spelling — IDP_SECRET_PROD_QITS_BOOTSTRAP for a platform called prod.
//
// The spelling is deliberately what it always was. A machine that has run a bootstrap before
// already holds its bootstrap secret under that key, and the idp says a secret once: changing the
// name here would look like a first boot and rotate the one credential this program creates every
// other client with.
//
// Every OTHER IDP_SECRET_* line an old machine's file still carries is left exactly where it is.
// It is dead — those clients' secrets live in qits-deployments' pd_resource registry now — but it
// costs a line, and the merge in Write keeps unknown keys by construction rather than by a rule
// anybody has to remember.
func (s *BootstrapState) BootstrapSecret(clientID string) (string, bool) {
	return s.Value("IDP_SECRET_" + model.ClientKey(clientID))
}

// Put records one key for the next Write.
func (s *BootstrapState) Put(key, value string) { s.values.put(key, value) }

// Value is what this state holds for a key, and false when it holds nothing or a blank.
func (s *BootstrapState) Value(key string) (string, bool) {
	value, ok := s.values.m[key]
	return value, ok && strings.TrimSpace(value) != ""
}

// WriteSecret writes the bootstrap's own client secret, keeping every other key the file holds.
//
// ONE secret, where this used to take a map of them. The seed services' secrets are the idp's to
// issue and qits-deployments' registry's to keep; the only credential that has nowhere else to
// live is the one this program authenticates to the idp with. Java: write(String, String).
func (s *BootstrapState) WriteSecret(bootstrapClientID, bootstrapSecret string) error {
	// The client id is the caller's, not a list this type holds its own copy of: it is a wire
	// alias and so follows the environment name, which only the run knows.
	s.values.put("IDP_SECRET_"+model.ClientKey(bootstrapClientID), bootstrapSecret)
	return s.Write()
}

// Write writes what this state holds over what the file holds.
//
// The file is re-read here rather than trusted from an earlier Read: a phase asks for this type
// when it has something to record, and the run that recorded the other keys is this same run a
// few minutes earlier. Reading at write time is what makes a caller that never read the file
// unable to erase it.
func (s *BootstrapState) Write() error {
	merged, err := s.onDisk()
	if err != nil {
		return err
	}
	for _, key := range s.values.keys {
		merged.put(key, s.values.m[key])
	}

	var text strings.Builder
	text.WriteString("# Written by qits-cli-bootstrap. Keep it: a rotated client secret locks every\n")
	text.WriteString("# already-deployed service out until it too is redeployed, and a postgres\n")
	text.WriteString("# password that lives only on the data volume locks the next rerun out.\n")
	for _, key := range merged.keys {
		text.WriteString(key + "=" + merged.m[key] + "\n")
	}
	if err := os.WriteFile(s.file, []byte(text.String()), 0o666); err != nil {
		if !errors.Is(err, fs.ErrPermission) {
			return err
		}
		// A pre-CLI bootstrap wrote this file as root from inside its container. The directory is
		// the user's, so replace the file instead of failing the run on a migration relic.
		if err := os.Remove(s.file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := os.WriteFile(s.file, []byte(text.String()), 0o666); err != nil {
			return err
		}
	}
	s.values = merged
	return nil
}

// Keys is every key this state holds, in order.
func (s *BootstrapState) Keys() []string { return append([]string{}, s.values.keys...) }
