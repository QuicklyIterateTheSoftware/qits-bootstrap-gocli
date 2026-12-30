package phases

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform/pgtest"
)

// A run over kept volumes whose state file is lost (qits-5130): each lost value has its own answer,
// and none of them is a new value over one that is in use.

const (
	lostStatePassword = "0123456789abcdef0123456789abcdef"
	lostStateKey      = "c2VhbGluZy1rZXktb2YtdGhlLWtlcHQtcGxhdGZvcm0="
)

func lostStateBoot(t *testing.T, env map[string]string, postgres testPostgres) (*Boot, string) {
	t.Helper()
	b := testBoot(t, env, nil, nil)
	b.State.WrapperDir = t.TempDir()
	b.connectPostgres = postgres.connect
	return b, filepath.Join(b.State.WrapperDir, platform.BootstrapStateFileName)
}

func lostStateWaysOut(t *testing.T, text, stateFile string) {
	t.Helper()
	for _, part := range []string{stateFile, "QITS_WRAPPER_DIR", "QITS_PG_SUPERUSER_PASSWORD",
		"QITS_IDP_CLIENT_PROD_QITS_BOOTSTRAP_SECRET", "unwrap --with-data-volumes", "deletes the platform's data"} {
		if !strings.Contains(text, part) {
			t.Errorf("%q lacks %q", text, part)
		}
	}
}

func lostStateNoFile(t *testing.T, stateFile string) {
	t.Helper()
	if _, err := os.Stat(stateFile); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a state file was written: %v", err)
	}
}

// --- seed-postgres ------------------------------------------------------------------------------

func TestLostStateARefusedSuperuserPasswordStopsSeedPostgresWithTheWaysOut(t *testing.T) {
	server := pgtest.NewRefusing(t, "28P01", func(password string) string { return "refused " + password })
	b, stateFile := lostStateBoot(t, nil, nil)
	rec := &recorder{}
	start := time.Now()

	err := newSeedPhases(b).awaitPostgres(context.Background(), rec, server.URL, lostStatePassword, "kept", stateFile)

	if err == nil || time.Since(start) > 10*time.Second {
		t.Fatalf("%v after %s", err, time.Since(start))
	}
	lostStateWaysOut(t, err.Error(), stateFile)
	if !strings.Contains(err.Error(), "(kept)") || !strings.Contains(err.Error(), "qits-oci-postgresql-private-data") {
		t.Errorf("error %v", err)
	}
	if strings.Contains(err.Error()+strings.Join(append(rec.logs, rec.statuses...), "\n"), lostStatePassword) {
		t.Error("the password was printed")
	}
}

func TestLostStateOnlyAStrictReadOfTheRegistryFails(t *testing.T) {
	ctx := context.Background()
	b, _ := lostStateBoot(t, nil, testPostgres{SeedDeploymentsDatabase: {err: errors.New("conn closed")}})
	if _, _, err := newSeedPhases(b).registryPasswords(ctx, true); err == nil {
		t.Error("a failed read was taken for no row")
	}
	b, _ = lostStateBoot(t, nil, testPostgres{SeedDeploymentsDatabase: {refused: errors.New("refused")}})
	if usable, _, err := newSeedPhases(b).registryPasswords(ctx, false); err != nil || len(usable) != 0 {
		t.Errorf("an ordinary rerun: %v, %v", usable, err)
	}
}

// --- idp-bootstrap-client -----------------------------------------------------------------------

func TestLostStateASeededIdpGetsNoNewBootstrapSecret(t *testing.T) {
	b, stateFile := lostStateBoot(t, nil, testPostgres{SeedIdpDatabase: {rows: [][]string{{"1"}}}})

	err := newSeedPhases(b).idpBootstrapClient().Action(context.Background(), &recorder{})

	if err == nil {
		t.Fatal("no error")
	}
	lostStateWaysOut(t, err.Error(), stateFile)
	lostStateNoFile(t, stateFile)
	if b.State.BootstrapSecret != "" {
		t.Error("a secret was made")
	}
}

func TestLostStateAnIdpThatCannotBeAskedStopsThePhase(t *testing.T) {
	for _, idp := range []*testDatabase{{refused: errors.New("connection refused")},
		{err: testPgError("42501", "permission denied")}} {
		b, stateFile := lostStateBoot(t, nil, testPostgres{SeedIdpDatabase: idp})
		err := newSeedPhases(b).idpBootstrapClient().Action(context.Background(), &recorder{})
		if err == nil || !strings.Contains(err.Error(), "could not be read") {
			t.Errorf("error %v", err)
		}
		lostStateNoFile(t, stateFile)
	}
}

// No database, no table and no row are each a first boot.
func TestLostStateAnIdpThatNeverSeededGetsANewSecret(t *testing.T) {
	for _, postgres := range []testPostgres{{}, {SeedIdpDatabase: {err: testPgError("42P01", "no table")}},
		{SeedIdpDatabase: {}}} {
		b, _ := lostStateBoot(t, nil, postgres)
		rec := &recorder{}
		if err := newSeedPhases(b).idpBootstrapClient().Action(context.Background(), rec); err != nil {
			t.Fatal(err)
		}
		if rec.notes[0] != "generated" || b.State.BootstrapSecret == "" {
			t.Errorf("notes %v", rec.notes)
		}
	}
}

func TestLostStateAKnownBootstrapSecretAsksTheIdpNothing(t *testing.T) {
	const variable = "QITS_IDP_CLIENT_PROD_QITS_BOOTSTRAP_SECRET"
	for origin, env := range map[string]map[string]string{"given": {variable: "s3cr3t"}, "kept": nil} {
		idp := &testDatabase{rows: [][]string{{"1"}}}
		b, stateFile := lostStateBoot(t, env, testPostgres{SeedIdpDatabase: idp})
		if origin == "kept" {
			if err := os.WriteFile(stateFile, []byte("IDP_SECRET_PROD_QITS_BOOTSTRAP=s3cr3t\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		rec := &recorder{}
		if err := newSeedPhases(b).idpBootstrapClient().Action(context.Background(), rec); err != nil {
			t.Fatalf("%s: %v", origin, err)
		}
		if rec.notes[0] != origin || b.State.BootstrapSecret != "s3cr3t" || len(idp.queries) != 0 {
			t.Errorf("%s: notes %v, asked %v", origin, rec.notes, idp.queries)
		}
		if strings.Contains(strings.Join(rec.logs, "\n"), "s3cr3t") {
			t.Errorf("%s: the secret was printed", origin)
		}
	}
}

// --- deployment-settings ------------------------------------------------------------------------

const lostStateKeyRow = "qits-release/prod/QITS_RELEASE_SEALING_KEY"

// lostStateSettings runs the whole phase over a deployer whose database is deployments, and answers
// what was put into the sealing key's row.
func lostStateSettings(t *testing.T, recorded string, deployments *testDatabase) (put string, puts int, stateFile string,
	rec *recorder, err error) {
	t.Helper()
	r := seedStoreBoot(t)
	r.boot.State.PgSuperuserPassword = "pg"
	r.boot.connectPostgres = testPostgres{SeedDeploymentsDatabase: deployments}.connect
	stateFile = filepath.Join(r.boot.State.WrapperDir, platform.BootstrapStateFileName)
	if recorded != "" {
		if err := os.WriteFile(stateFile, []byte(recorded), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	err = newPipelinePhases(r.boot).deploymentSettings().Action(context.Background(), r.rec)
	return r.http.settings[lostStateKeyRow], len(r.http.settings), stateFile, r.rec, err
}

func TestLostStateTheDeployersSealingKeyIsReadBackAndRecorded(t *testing.T) {
	put, _, stateFile, rec, err := lostStateSettings(t, "", &testDatabase{rows: [][]string{{lostStateKey}}})
	if err != nil {
		t.Fatal(err)
	}
	if put != `{"value":"`+lostStateKey+`","secret":true}` {
		t.Errorf("put %s", put)
	}
	text, err := os.ReadFile(stateFile)
	if err != nil || !strings.Contains(string(text), platform.BootstrapReleaseSealingKey+"="+lostStateKey+"\n") {
		t.Errorf("recorded %q, %v", text, err)
	}
	lines := strings.Join(rec.logs, "\n")
	if !strings.Contains(lines, "release sealing key: read back from the deployer's settings") ||
		strings.Contains(lines, lostStateKey) {
		t.Errorf("logs %s", lines)
	}
}

func TestLostStateARecordedSealingKeyAsksNothing(t *testing.T) {
	deployments := &testDatabase{rows: [][]string{{"another"}}}
	put, _, _, _, err := lostStateSettings(t, platform.BootstrapReleaseSealingKey+"="+lostStateKey+"\n", deployments)
	if err != nil || !strings.Contains(put, lostStateKey) || len(deployments.queries) != 0 {
		t.Errorf("%v, put %s, asked %v", err, put, deployments.queries)
	}
}

func TestLostStateASealingKeyThatCannotBeReadIsNotReplaced(t *testing.T) {
	for what, deployments := range map[string]*testDatabase{
		"no connection": {refused: errors.New("connection refused")},
		"no answer":     {err: errors.New("conn closed")},
		"a blank row":   {rows: [][]string{{""}}},
	} {
		_, puts, stateFile, _, err := lostStateSettings(t, "", deployments)
		if err == nil || !strings.Contains(err.Error(), "No new key was made") {
			t.Errorf("%s: %v", what, err)
		}
		if puts != 0 {
			t.Errorf("%s: %d settings were written", what, puts)
		}
		lostStateNoFile(t, stateFile)
	}
}

// --- node-localhost -----------------------------------------------------------------------------

func TestLostStateTheTargetSkipNamesTheLineOnlyWhenNoneIsRecorded(t *testing.T) {
	for _, recorded := range []string{"", platform.BootstrapLocalhostTargetIDKey + "=" + rerunTarget + "\n"} {
		temp := t.TempDir()
		stateFile := filepath.Join(temp, platform.BootstrapStateFileName)
		http := apitest.New().Answer("GET http://prod-nodes-control:8080/nodes/api/nodes", 200,
			`[{"id":"ext-1","target":"other","name":"other","joinedAt":"2026-01-01T00:00:00Z","lastContactAt":"2026-01-01T00:00:00Z"}]`)
		b := testBoot(t, map[string]string{"QITS_DOMAIN": "qits-dev.eu"}, nil, http)
		b.State.WrapperDir = temp
		b.State.BootstrapClientID, b.State.BootstrapSecret = "prod-qits-bootstrap", "boot"
		bootTestMints(http, b.Config.IdpDialURL(), 5)
		if recorded != "" {
			if err := os.WriteFile(stateFile, []byte(recorded), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		reason, skipped := engine.IsSkip(newPipelinePhases(b).localhostNode().Action(context.Background(), &recorder{}))
		if !skipped || !strings.Contains(reason, "somebody's") {
			t.Fatalf("%q %v", reason, skipped)
		}
		if named := strings.Contains(reason, "LOCALHOST_TARGET_ID=<its id> to "+stateFile); named != (recorded == "") {
			t.Errorf("recorded %q: %s", recorded, reason)
		}
	}
}

// --- recorded-state -----------------------------------------------------------------------------

func TestLostStateAGivenPostgresPasswordIsNoFirstBoot(t *testing.T) {
	for _, given := range []bool{false, true} {
		env := map[string]string{"QITS_TARGET_NAME": "node-1"}
		if given {
			env[platform.PgSuperuserPasswordVariable] = lostStatePassword
		}
		b, _ := lostStateBoot(t, env, nil)
		b.hostMemory = func() int64 { return 16 << 30 }
		rec := &recorder{}
		if err := newSeedPhases(b).recordedState().Action(context.Background(), rec); err != nil {
			t.Fatal(err)
		}
		said := strings.Join(append(rec.logs, rec.notes...), "\n")
		if strings.Contains(said, "first boot") == given ||
			strings.Contains(said, "the postgres password is given") != given ||
			!strings.Contains(said, "will be named node-1") || strings.Contains(said, lostStatePassword) {
			t.Errorf("given %v: %s", given, said)
		}
	}
}
