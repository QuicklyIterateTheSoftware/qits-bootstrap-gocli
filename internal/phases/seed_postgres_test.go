package phases

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// THE GO SERVICES' SEED STORAGE IS WHAT THEIR deployments.yml DECLARES, read with the deployer's
// rules: the deployer hands its successor the same two databases and the same volume, so a
// cutover finds the data the seed wrote. The application is the model's. Java: SeedPhasesTest's
// theGoWorkspacesServicesSeedStorageIsWhatItDeclares (qits-3354) and
// theGoRegistrysSeedStorageIsWhatItDeclares (qits-3560): nothing of the Java registry's database is
// created.
func TestSeedStoreTheGoServicesSeedStorageIsWhatTheyDeclare(t *testing.T) {
	cases := []struct {
		name                          string
		model                         string
		database, eventstream, volume string
		notCreated                    []string
	}{
		{"theGoWorkspacesServicesSeedStorageIsWhatItDeclares", model.Workspaces,
			SeedWorkspacesDatabase, SeedWorkspacesEventstreamDatabase, SeedWorkspacesVolume,
			[]string{"qits_workspaces", "qits_workspaces_eventstream"}},
		{"theGoRegistrysSeedStorageIsWhatItDeclares", model.Artifacts,
			SeedArtifactsDatabase, SeedArtifactsEventstreamDatabase, SeedArtifactsVolume,
			[]string{"qits_artifacts"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			content, err := os.ReadFile(filepath.Join("../estate/testdata/estate", model.Repo(c.model),
				"files/.config/qits/deployments.yml.fixture"))
			if err != nil {
				t.Fatal(err)
			}
			declared, err := platform.ParseGithostDeclaration(string(content), model.Repo(c.model))
			if err != nil {
				t.Fatal(err)
			}
			if declared.Application != model.Application(c.model) || declared.Database != c.database ||
				declared.EventstreamDatabase != c.eventstream || declared.Volume != c.volume ||
				declared.DataPath != "/data" {
				t.Fatalf("declared %+v", declared)
			}
			if !seedContains(SeedSeedDatabases, c.database) || !seedContains(SeedSeedDatabases, c.eventstream) {
				t.Fatalf("%v lacks %s or %s", SeedSeedDatabases, c.database, c.eventstream)
			}
			for _, old := range c.notCreated {
				if seedContains(SeedSeedDatabases, old) {
					t.Errorf("%s is still created", old)
				}
			}
		})
	}
}

// A postgres password is given > kept > generated, and only hex is accepted, naming the key. Not a
// case of the Java tests: given is what ConfigProvider answered, here the configuration's own
// Lookup over the names the run was configured with.
func TestSeedStorePgPasswordIsGivenKeptOrGenerated(t *testing.T) {
	const hex = "0123456789abcdef0123456789abcdef"
	given := map[string]string{}
	configured := func() config.BootstrapConfig {
		c, err := config.FromEnv(given)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}

	state := platform.NewBootstrapState(filepath.Join(t.TempDir(), platform.BootstrapStateFileName))
	rec := &recorder{}
	generated, origin, err := seedPgPassword(rec, configured(), state, "PG_EVENTS_PASSWORD", "qits.pg.events-password")
	if err != nil || !platform.PgIsPassword(generated) || origin != seedPgGenerated {
		t.Fatalf("generated %q: %v", generated, err)
	}
	state.Put("PG_EVENTS_PASSWORD", hex)
	if kept, _, _ := seedPgPassword(rec, configured(), state, "PG_EVENTS_PASSWORD", "qits.pg.events-password"); kept != hex {
		t.Fatalf("kept %q", kept)
	}
	given["QITS_PG_EVENTS_PASSWORD"] = "fedcba9876543210fedcba9876543210"
	if value, _, _ := seedPgPassword(rec, configured(), state, "PG_EVENTS_PASSWORD", "qits.pg.events-password"); value != "fedcba9876543210fedcba9876543210" {
		t.Fatalf("given %q", value)
	}
	want := []string{"  PG_EVENTS_PASSWORD       generated", "  PG_EVENTS_PASSWORD       kept",
		"  PG_EVENTS_PASSWORD       given (qits.pg.events-password)"}
	if strings.Join(rec.logs, "\n") != strings.Join(want, "\n") {
		t.Fatalf("logs %q", rec.logs)
	}
	for _, line := range rec.logs {
		if strings.Contains(line, hex) || strings.Contains(line, generated) {
			t.Fatal("a value reached the screen")
		}
	}
	given["QITS_PG_EVENTS_PASSWORD"] = "not-hex'; drop"
	if _, _, err := seedPgPassword(rec, configured(), state, "PG_EVENTS_PASSWORD", "qits.pg.events-password"); err == nil ||
		!strings.HasPrefix(err.Error(), "PG_EVENTS_PASSWORD is not 16-64 hex characters.") {
		t.Fatalf("refusal %v", err)
	}
}

// idp-bootstrap-client keeps what a previous run recorded and records what it resolved. Not a case
// of the Java tests.
func TestSeedStoreTheBootstrapClientIsKeptAcrossRuns(t *testing.T) {
	b := testBoot(t, map[string]string{}, nil, nil)
	b.State.WrapperDir = t.TempDir()

	first := &recorder{}
	if err := newSeedPhases(b).idpBootstrapClient().Action(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	secret := b.State.BootstrapSecret
	second := &recorder{}
	b.State.BootstrapSecret = ""
	if err := newSeedPhases(b).idpBootstrapClient().Action(context.Background(), second); err != nil {
		t.Fatal(err)
	}
	if first.notes[0] != "generated" || second.notes[0] != "kept" || b.State.BootstrapSecret != secret ||
		b.State.BootstrapClientID != model.BootstrapClientID(b.Config.EnvName) {
		t.Fatalf("first %v, second %v", first.notes, second.notes)
	}
}
