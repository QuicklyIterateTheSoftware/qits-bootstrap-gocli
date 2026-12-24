package platform_test

import (
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// The launcher and its host checks read the recorded state through config.Recorded.
var _ config.Recorded = (*platform.BootstrapState)(nil)

// A rotated client secret locks every already-deployed service out until it too is redeployed, so
// what a previous run recorded has to survive this one.
//
// ONE IDENTITY KEY IS RECORDED NOW, the bootstrap's own: every other client is created against the
// running idp and its secret kept in qits-deployments' registry. The spelling did not change with
// the count, which is what lets a machine that has bootstrapped before keep the pair it already
// has.

func bootstrapStateTestFile(t *testing.T, content string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), platform.BootstrapStateFileName)
	if content != "" {
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return file
}

func bootstrapStateTestRead(t *testing.T, file string) *platform.BootstrapState {
	t.Helper()
	state := platform.NewBootstrapState(file)
	if err := state.Read(); err != nil {
		t.Fatal(err)
	}
	return state
}

// bootstrapStateTestHas asserts an Optional's contains(value), or isEmpty for "".
func bootstrapStateTestHas(t *testing.T, what string, got string, ok bool, want string) {
	t.Helper()
	if want == "" {
		if ok {
			t.Errorf("%s = %q, want nothing", what, got)
		}
		return
	}
	if !ok || got != want {
		t.Errorf("%s = %q (%v), want %q", what, got, ok, want)
	}
}

func bootstrapStateTestText(t *testing.T, file string) string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func bootstrapStateTestMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// THE STORAGE ID A REPOSITORY'S BARE IS UNDER HAS TO SURVIVE A RERUN — a run that decided it afresh
// would create a second bare and leave every history the platform stands on in the first. The map
// is keyed the way every other line here is: the env-var spelling of the name.
func TestBootstrapStateRepositoryStorageIdsSurviveARerun(t *testing.T) {
	state := bootstrapStateTestRead(t, bootstrapStateTestFile(t,
		"REPO_ID_QITS_CI=qits-ci\nREPO_ID_QITS_SPA_GITHOST=8b1f0f0e-9a0c-4c3a-9a5b-000000000001\n"))

	for _, c := range []struct{ repo, want string }{
		{"qits-ci", "qits-ci"},
		{"qits-spa-githost", "8b1f0f0e-9a0c-4c3a-9a5b-000000000001"},
		{"qits-events", ""},
	} {
		got, ok := state.RepositoryID(c.repo)
		bootstrapStateTestHas(t, "RepositoryID("+c.repo+")", got, ok, c.want)
	}
}

// A write merges, so recording one repository never forgets the rest of the run's memory.
func TestBootstrapStateRecordingAStorageIdKeepsEverythingElseTheFileHolds(t *testing.T) {
	file := bootstrapStateTestFile(t, "DAEMON_SHA=8d0f1a2b3c4d5e6f\nIDP_SECRET_QITS_CI=aaa\nREPO_ID_QITS_CI=qits-ci\n")

	first := bootstrapStateTestRead(t, file)
	first.PutRepositoryID("qits-events", "qits-events")
	bootstrapStateTestMust(t, first.Write())

	reread := bootstrapStateTestRead(t, file)
	// An old file's qits-ci-daemon digest is kept, though nothing reads it (qits-4058).
	got, ok := reread.Value("DAEMON_SHA")
	bootstrapStateTestHas(t, "DAEMON_SHA", got, ok, "8d0f1a2b3c4d5e6f")
	got, ok = reread.BootstrapSecret("qits-ci")
	bootstrapStateTestHas(t, "BootstrapSecret(qits-ci)", got, ok, "aaa")
	got, ok = reread.RepositoryID("qits-ci")
	bootstrapStateTestHas(t, "RepositoryID(qits-ci)", got, ok, "qits-ci")
	got, ok = reread.RepositoryID("qits-events")
	bootstrapStateTestHas(t, "RepositoryID(qits-events)", got, ok, "qits-events")
}

func TestBootstrapStateReadsWhatAPreviousRunRecorded(t *testing.T) {
	state := bootstrapStateTestRead(t, bootstrapStateTestFile(t,
		"DAEMON_SHA=8d0f1a2b3c4d5e6f\nIDP_SECRET_QITS_CI=aaa\nIDP_SECRET_QITS_CD=\"bbb\"\n"))

	for _, c := range []struct{ client, want string }{
		{"qits-ci", "aaa"}, {"qits-cd", "bbb"}, {"qits-gateway", ""},
	} {
		got, ok := state.BootstrapSecret(c.client)
		bootstrapStateTestHas(t, "BootstrapSecret("+c.client+")", got, ok, c.want)
	}
}

func TestBootstrapStateAFirstBootHasNothingToKeep(t *testing.T) {
	state := bootstrapStateTestRead(t, bootstrapStateTestFile(t, ""))

	if state.Exists() {
		t.Fatal("a first boot's file exists")
	}
	got, ok := state.BootstrapSecret("qits-ci")
	bootstrapStateTestHas(t, "BootstrapSecret(qits-ci)", got, ok, "")
}

// ONE KEY, UNDER THE SPELLING IT ALWAYS HAD. A client id is a wire alias, so it follows the
// environment name and only the caller knows it — this type writes the id it was handed, and the
// env-var spelling of it is what a machine that has bootstrapped before already holds.
func TestBootstrapStateWritesTheOneClientSecretTheRunResolved(t *testing.T) {
	file := bootstrapStateTestFile(t, "")

	bootstrapStateTestMust(t, platform.NewBootstrapState(file).WriteSecret("prod-qits-bootstrap", "one"))

	text := bootstrapStateTestText(t, file)
	if strings.Contains(text, "DAEMON_SHA") || !strings.Contains(text, "IDP_SECRET_PROD_QITS_BOOTSTRAP=one") {
		t.Fatalf("file:\n%s", text)
	}
}

// A RETIRED PER-CLIENT SECRET IS LEFT WHERE IT IS rather than swept. It is dead — that client's
// credential is qits-deployments' registry's now — but it costs a line, and the merge keeps unknown
// keys by construction rather than by a rule somebody has to remember.
func TestBootstrapStateAnOldMachinesRetiredClientSecretsAreLeftAlone(t *testing.T) {
	file := bootstrapStateTestFile(t, "IDP_SECRET_PROD_QITS_CI=old-ci\nIDP_SECRET_PROD_QITS_BOOTSTRAP=old-bootstrap\n")

	bootstrapStateTestMust(t, platform.NewBootstrapState(file).WriteSecret("prod-qits-bootstrap", "kept"))

	text := bootstrapStateTestText(t, file)
	if !strings.Contains(text, "IDP_SECRET_PROD_QITS_CI=old-ci") ||
		!strings.Contains(text, "IDP_SECRET_PROD_QITS_BOOTSTRAP=kept") {
		t.Fatalf("file:\n%s", text)
	}
}

func TestBootstrapStateAKeyThisClassKnowsNothingAboutSurvivesARewrite(t *testing.T) {
	// The file is the run's whole memory and several phases write it. A write that rebuilt it from
	// its own caller's keys would delete the others'.
	file := bootstrapStateTestFile(t, "SOMETHING_AN_OLDER_RUN_WROTE=keep-me\n")

	state := bootstrapStateTestRead(t, file)
	state.Put("PG_SUPERUSER_PASSWORD", "0123456789abcdef")
	bootstrapStateTestMust(t, state.Write())

	reread := bootstrapStateTestRead(t, file)
	for _, c := range []struct{ key, want string }{
		{"SOMETHING_AN_OLDER_RUN_WROTE", "keep-me"},
		{"PG_SUPERUSER_PASSWORD", "0123456789abcdef"},
		{"NEVER_WRITTEN", ""},
	} {
		got, ok := reread.Value(c.key)
		bootstrapStateTestHas(t, c.key, got, ok, c.want)
	}
}

func TestBootstrapStateThePostgresPasswordsSurviveTheIdpSecretsWriteAndTheOtherWayRound(t *testing.T) {
	// seed-postgres records its passwords minutes before idp-secrets writes the client secrets,
	// and idp-secrets writes through a state object that never read the file. A password on the
	// data volume but not in this file locks the next rerun out.
	file := bootstrapStateTestFile(t, "")
	postgres := bootstrapStateTestRead(t, file)
	postgres.Put("PG_SUPERUSER_PASSWORD", "aaaa1111bbbb2222")
	postgres.Put("PG_DEPLOYMENTS_PASSWORD", "cccc3333dddd4444")
	bootstrapStateTestMust(t, postgres.Write())

	bootstrapStateTestMust(t, platform.NewBootstrapState(file).WriteSecret("prod-qits-bootstrap", "one"))

	after := bootstrapStateTestRead(t, file)
	got, ok := after.Value("PG_SUPERUSER_PASSWORD")
	bootstrapStateTestHas(t, "PG_SUPERUSER_PASSWORD", got, ok, "aaaa1111bbbb2222")
	got, ok = after.Value("PG_DEPLOYMENTS_PASSWORD")
	bootstrapStateTestHas(t, "PG_DEPLOYMENTS_PASSWORD", got, ok, "cccc3333dddd4444")
	got, ok = after.BootstrapSecret("prod-qits-bootstrap")
	bootstrapStateTestHas(t, "BootstrapSecret", got, ok, "one")

	// And the other way: a later postgres write keeps the secrets.
	again := bootstrapStateTestRead(t, file)
	again.Put("PG_SUPERUSER_PASSWORD", "eeee5555ffff6666")
	bootstrapStateTestMust(t, again.Write())

	last := bootstrapStateTestRead(t, file)
	got, ok = last.BootstrapSecret("prod-qits-bootstrap")
	bootstrapStateTestHas(t, "BootstrapSecret", got, ok, "one")
	got, ok = last.Value("PG_SUPERUSER_PASSWORD")
	bootstrapStateTestHas(t, "PG_SUPERUSER_PASSWORD", got, ok, "eeee5555ffff6666")
}

// THE RECORDED REGISTER TOKEN IS WHAT MAKES MINTING A ONCE-PER-INSTALLATION ACT. Every call to the
// idp mints another key to an admin account, so the run that finds this key mints nothing — and it
// survives the client-secret write beside it, like every other key here.
func TestBootstrapStateTheRegisterTokenIsRememberedSoASecondIsNeverMinted(t *testing.T) {
	file := bootstrapStateTestFile(t, "")
	first := bootstrapStateTestRead(t, file)
	got, ok := first.RegisterToken()
	bootstrapStateTestHas(t, "RegisterToken", got, ok, "")
	first.Put(platform.BootstrapRegisterTokenKey, "rt-0123456789")
	bootstrapStateTestMust(t, first.Write())

	bootstrapStateTestMust(t, platform.NewBootstrapState(file).WriteSecret("prod-qits-bootstrap", "one"))

	rerun := bootstrapStateTestRead(t, file)
	got, ok = rerun.RegisterToken()
	bootstrapStateTestHas(t, "RegisterToken", got, ok, "rt-0123456789")
	got, ok = rerun.BootstrapSecret("prod-qits-bootstrap")
	bootstrapStateTestHas(t, "BootstrapSecret", got, ok, "one")
}

func TestBootstrapStateAWrittenFileReadsBackTheSame(t *testing.T) {
	file := bootstrapStateTestFile(t, "")
	client := model.BootstrapClientID("prod")
	bootstrapStateTestMust(t, platform.NewBootstrapState(file).WriteSecret(client, "secret-"+client))

	got, ok := bootstrapStateTestRead(t, file).BootstrapSecret(client)
	bootstrapStateTestHas(t, "BootstrapSecret", got, ok, "secret-"+client)
}

// THE RELEASE SEALING KEY IS MADE ONCE AND KEPT (qits-2397): a different one leaves the sealed
// signing key unreadable, so it is written the moment it is made, a rerun reads it back, and a
// write of another key keeps it.
func TestBootstrapStateTheReleaseSealingKeyIsMadeOnceAndKept(t *testing.T) {
	file := bootstrapStateTestFile(t, "IDP_SECRET_PROD_QITS_BOOTSTRAP=kept-secret\n")
	first := bootstrapStateTestRead(t, file)

	made, err := first.ReleaseSealingKey(rand.Reader)
	bootstrapStateTestMust(t, err)

	if raw, err := base64.StdEncoding.DecodeString(made); err != nil || len(raw) != 32 {
		t.Fatalf("key %q decodes to %d bytes (%v)", made, len(raw), err)
	}
	text := bootstrapStateTestText(t, file)
	if !strings.Contains(text, platform.BootstrapReleaseSealingKey+"="+made) ||
		!strings.Contains(text, "IDP_SECRET_PROD_QITS_BOOTSTRAP=kept-secret") {
		t.Fatalf("file:\n%s", text)
	}

	rerun := bootstrapStateTestRead(t, file)
	rerun.Put("REPO_ID_QITS_CI", "some-id")
	bootstrapStateTestMust(t, rerun.Write())
	bootstrapStateTestMust(t, rerun.Read())
	again, err := rerun.ReleaseSealingKey(rand.Reader)
	bootstrapStateTestMust(t, err)
	if again != made {
		t.Fatalf("a rerun made %q, want %q", again, made)
	}
	if n := strings.Count(bootstrapStateTestText(t, file), platform.BootstrapReleaseSealingKey+"="); n != 1 {
		t.Fatalf("%d sealing key lines", n)
	}
}
