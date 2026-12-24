package phases

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// THE WHOLE seed-postgres PHASE over a cluster that remembers what it is told (qits-5130). What
// every case ends with is the same: the password that is recorded, the one the seed stack gets and
// the one the role has are one.

// pgCluster is a data volume with a server on it: initdb takes the first POSTGRES_PASSWORD, and
// every later one is ignored.
type pgCluster struct {
	superuser string
	roles     map[string]string
	databases map[string]bool
	// rows is pd_resource, by role name. It is there once the deployer's database is.
	rows       map[string]string
	statements []string
	// failAt is the statement that fails, counted from 1; 0 fails none.
	failAt int
	// registryDown fails every connection to the deployer's database.
	registryDown bool
}

func newPgCluster() *pgCluster {
	return &pgCluster{roles: map[string]string{}, databases: map[string]bool{}, rows: map[string]string{}}
}

func (c *pgCluster) docker(command []string) proc.ProcessResult {
	for _, word := range command {
		if password, ok := strings.CutPrefix(word, "POSTGRES_PASSWORD="); ok && c.superuser == "" {
			c.superuser = password
		}
	}
	return proctest.OK()
}

func (c *pgCluster) await(_ context.Context, _, _, password string, _ time.Duration, _ engine.PhaseContext) error {
	if password != c.superuser {
		return testPgError("28P01", "password authentication failed")
	}
	return nil
}

func (c *pgCluster) connect(ctx context.Context, jdbcURL, user, password string) (bootPostgres, error) {
	if err := c.await(ctx, jdbcURL, user, password, 0, nil); err != nil {
		return nil, err
	}
	name := jdbcURL[strings.LastIndex(jdbcURL, "/")+1:]
	if name == SeedDeploymentsDatabase {
		if c.registryDown {
			return nil, errors.New("connection reset")
		}
		if !c.databases[name] {
			return nil, testPgError("3D000", "no such database")
		}
	}
	return pgClusterSession{c}, nil
}

type pgClusterSession struct{ *pgCluster }

func (pgClusterSession) Close(context.Context) error { return nil }

var pgClusterRole = regexp.MustCompile(`^(create|alter) role (\w+) (?:login )?password '(\w+)'$`)

func (c *pgCluster) PgExec(_ context.Context, sql string) error {
	if c.failAt--; c.failAt == 0 {
		return errors.New("the server went away at: " + sql)
	}
	c.statements = append(c.statements, sql)
	if m := pgClusterRole.FindStringSubmatch(sql); m != nil {
		if _, exists := c.roles[m[2]]; exists != (m[1] == "alter") {
			return fmt.Errorf("%s role %s: exists %v", m[1], m[2], exists)
		}
		c.roles[m[2]] = m[3]
	} else if name, ok := strings.CutPrefix(sql, "create database "); ok {
		c.databases[strings.Fields(name)[0]] = true
	}
	return nil
}

func (c *pgCluster) PgQuery(_ context.Context, sql string, args ...any) ([][]string, error) {
	switch {
	case strings.Contains(sql, "pg_roles"):
		if _, ok := c.roles[args[0].(string)]; ok {
			return [][]string{{"1"}}, nil
		}
	case strings.Contains(sql, "pg_database"):
		if c.databases[args[0].(string)] {
			return [][]string{{"1"}}, nil
		}
	case strings.Contains(sql, "pd_resource"):
		var rows [][]string
		for role, password := range c.rows {
			rows = append(rows, []string{role, password})
		}
		return rows, nil
	default:
		return nil, errors.New("not asked for in this phase: " + sql)
	}
	return nil, nil
}

// altered is the roles that were given another password.
func (c *pgCluster) altered() []string {
	var roles []string
	for _, sql := range c.statements {
		if m := pgClusterRole.FindStringSubmatch(sql); m != nil && m[1] == "alter" {
			roles = append(roles, m[2])
		}
	}
	slices.Sort(roles)
	return roles
}

// pgHost is a machine: a cluster and a wrapper, over which runs come and go.
type pgHost struct {
	t       *testing.T
	cluster *pgCluster
	wrapper string
	boot    *Boot
	printed []string
	secrets map[string]bool
}

func newPgHost(t *testing.T) *pgHost {
	return &pgHost{t: t, cluster: newPgCluster(), wrapper: t.TempDir(), secrets: map[string]bool{}}
}

func (h *pgHost) stateFile() string { return filepath.Join(h.wrapper, platform.BootstrapStateFileName) }

func (h *pgHost) state() *platform.BootstrapState {
	h.t.Helper()
	state := platform.NewBootstrapState(h.stateFile())
	if err := state.Read(); err != nil {
		h.t.Fatal(err)
	}
	return state
}

// run is one bootstrap's seed-postgres, in a process of its own.
func (h *pgHost) run(env map[string]string) error {
	h.t.Helper()
	h.cluster.statements = nil
	runner := proctest.NewScripted(h.cluster.docker)
	settings := map[string]string{"QITS_SRC": filepath.Join(h.wrapper, "src")}
	maps.Copy(settings, env)
	b := testBoot(h.t, settings, runner, nil)
	b.State.WrapperDir, b.State.SrcDir = h.wrapper, filepath.Join(h.wrapper, "src")
	b.connectPostgres, b.awaitPostgres = h.cluster.connect, h.cluster.await
	declaration := filepath.Join(b.State.RepoDir(model.Githost), platform.GithostDeclarationPath)
	if err := os.MkdirAll(filepath.Dir(declaration), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(declaration, []byte("volumes: private:data:/data\nresources: postgresql:db, "+
		"postgresql:eventstream:qits_githost_goservice_eventstream, idp:client\n"), 0o644); err != nil {
		h.t.Fatal(err)
	}
	h.boot = b
	rec := &recorder{}
	err := newSeedPhases(b).seedPostgres().Action(context.Background(), rec)

	h.printed = append(h.printed, rec.logs...)
	h.printed = append(append(h.printed, rec.statuses...), rec.notes...)
	for _, cmd := range runner.Cmds {
		// What the real runner echoes to the screen and the run log.
		h.printed = append(h.printed, cmd.Display())
	}
	if err != nil {
		h.printed = append(h.printed, err.Error())
	}
	log, readErr := os.ReadFile(b.Log.Path())
	if readErr != nil {
		h.t.Fatal(readErr)
	}
	h.printed = append(h.printed, string(log))
	for _, value := range env {
		h.secrets[value] = true
	}
	h.secrets[h.cluster.superuser] = true
	for _, passwords := range []map[string]string{h.cluster.roles, h.cluster.rows} {
		for _, password := range passwords {
			h.secrets[password] = true
		}
	}
	for _, credential := range newSeedPhases(b).seedPgCredentials() {
		h.secrets[*credential.field] = true
	}
	return err
}

func (h *pgHost) mustRun(env map[string]string) {
	h.t.Helper()
	if err := h.run(env); err != nil {
		h.t.Fatal(err)
	}
}

func (h *pgHost) roleOf(credential seedPgCredential) string {
	if credential.registry == nil {
		return seedDeployerRoles[credential.key]
	}
	return credential.registry(platform.GithostDeclaration{Database: "qits_githost_goservice",
		EventstreamDatabase: "qits_githost_goservice_eventstream"})
}

// agrees is that the state file, the seed stack and the cluster say the same of every password, and
// that none was printed.
func (h *pgHost) agrees() {
	h.t.Helper()
	state := h.state()
	for _, credential := range newSeedPhases(h.boot).seedPgCredentials() {
		has := h.cluster.superuser
		if credential.key != platform.PgSuperuserPasswordKey {
			has = h.cluster.roles[h.roleOf(credential)]
		}
		recorded, _ := state.Value(credential.key)
		if has == "" || recorded != has || *credential.field != has {
			h.t.Errorf("%s: recorded %q, handed out %q, the role has %q", credential.key, recorded,
				*credential.field, has)
		}
	}
	if len(h.cluster.roles) != len(SeedSeedDatabases) || len(h.cluster.databases) != len(SeedSeedDatabases) {
		h.t.Errorf("%d roles and %d databases", len(h.cluster.roles), len(h.cluster.databases))
	}
	h.silent()
}

func (h *pgHost) silent() {
	h.t.Helper()
	text := strings.Join(h.printed, "\n")
	for secret := range h.secrets {
		if secret != "" && strings.Contains(text, secret) {
			h.t.Errorf("printed a password:\n%s", text)
			return
		}
	}
}

// loseState removes the state file, and answers the superuser password as a person kept it.
func (h *pgHost) loseState() map[string]string {
	h.t.Helper()
	if err := os.Remove(h.stateFile()); err != nil {
		h.t.Fatal(err)
	}
	return map[string]string{platform.PgSuperuserPasswordVariable: h.cluster.superuser}
}

// roleKeysRecorded is the role passwords the state file holds.
func (h *pgHost) roleKeysRecorded() []string {
	var keys []string
	for _, key := range h.state().Keys() {
		if strings.HasPrefix(key, "PG_") && key != platform.PgSuperuserPasswordKey {
			keys = append(keys, key)
		}
	}
	return keys
}

const pgWrongPassword = "ffffffffffffffffffffffffffffffff"

func TestSeedPostgresAColdBootMakesEveryRoleAndRecordsEveryPassword(t *testing.T) {
	h := newPgHost(t)
	h.mustRun(nil)
	h.agrees()
	if altered := h.cluster.altered(); len(altered) != 0 {
		t.Errorf("altered %v", altered)
	}
}

func TestSeedPostgresARerunWithItsStateFileOnlyConvergesTheDeployer(t *testing.T) {
	h := newPgHost(t)
	h.mustRun(nil)
	before := maps.Clone(h.cluster.roles)
	// An ordinary rerun does not need the registry, as before.
	for _, down := range []bool{false, true} {
		h.cluster.registryDown = down
		h.mustRun(nil)
		h.agrees()
		if altered := h.cluster.altered(); !slices.Equal(altered, []string{SeedDeploymentsDatabase}) {
			t.Errorf("altered %v", altered)
		}
		if !maps.Equal(before, h.cluster.roles) {
			t.Error("a password changed")
		}
	}
	if n := strings.Count(strings.Join(h.printed, "\n"), " generated"); n != len(SeedSeedDatabases)+1 {
		t.Errorf("%d generated, want the first run's alone", n)
	}
}

// lostPgHost is a kept cluster whose deployer recorded some roles, and the state file is gone. It
// answers the environment that gives the superuser password.
func lostPgHost(t *testing.T, rows ...string) (*pgHost, map[string]string) {
	h := newPgHost(t)
	h.mustRun(nil)
	for i, role := range rows {
		// A deployment rotates the role and records what it set.
		h.cluster.roles[role] = fmt.Sprintf("%032x", i+1)
		h.cluster.rows[role] = h.cluster.roles[role]
	}
	return h, h.loseState()
}

func (h *pgHost) rowsKept() {
	h.t.Helper()
	for role, password := range h.cluster.rows {
		if h.cluster.roles[role] != password {
			h.t.Errorf("%s lost the password its row holds", role)
		}
	}
}

// rowsKeptOthersAltered is what a lost state file ends with.
func (h *pgHost) rowsKeptOthersAltered() {
	h.t.Helper()
	h.rowsKept()
	var want []string
	for role := range h.cluster.roles {
		if _, row := h.cluster.rows[role]; !row {
			want = append(want, role)
		}
	}
	slices.Sort(want)
	if altered := h.cluster.altered(); !slices.Equal(altered, want) {
		h.t.Errorf("altered %v, want %v", altered, want)
	}
	h.agrees()
}

var pgRowCases = map[string][]string{
	"the deployer ran":       {SeedDeploymentsDatabase, SeedDeploymentsEventstreamDatabase, SeedEventsDatabase},
	"the deployer never did": nil,
}

func TestSeedPostgresALostStateFileTakesTheRowsAndSetsTheRest(t *testing.T) {
	for name, rows := range pgRowCases {
		t.Run(name, func(t *testing.T) {
			h, given := lostPgHost(t, rows...)
			h.mustRun(given)
			h.rowsKeptOthersAltered()
			// And the next run is an ordinary one.
			h.mustRun(nil)
			h.agrees()
		})
	}
}

func TestSeedPostgresAWrongGivenPasswordSpoilsNothingForTheNextRun(t *testing.T) {
	h, given := lostPgHost(t, pgRowCases["the deployer ran"]...)
	err := h.run(map[string]string{platform.PgSuperuserPasswordVariable: pgWrongPassword})
	if err == nil || !strings.Contains(err.Error(), "three ways out") {
		t.Fatalf("error %v", err)
	}
	if keys := h.roleKeysRecorded(); len(keys) != 0 {
		t.Errorf("recorded %v", keys)
	}
	h.mustRun(given)
	h.rowsKeptOthersAltered()
}

func TestSeedPostgresAWrongGivenPasswordKeepsTheRecordedOne(t *testing.T) {
	h := newPgHost(t)
	h.mustRun(nil)
	before, err := os.ReadFile(h.stateFile())
	if err != nil {
		t.Fatal(err)
	}
	if err := h.run(map[string]string{platform.PgSuperuserPasswordVariable: pgWrongPassword}); err == nil {
		t.Fatal("no error")
	}
	if after, err := os.ReadFile(h.stateFile()); err != nil || string(after) != string(before) {
		t.Errorf("the state file changed: %v", err)
	}
	// The other way round: the recorded one is wrong, and the given one is accepted and recorded.
	state := h.state()
	state.Put(platform.PgSuperuserPasswordKey, pgWrongPassword)
	if err := state.Write(); err != nil {
		t.Fatal(err)
	}
	h.mustRun(map[string]string{platform.PgSuperuserPasswordVariable: h.cluster.superuser})
	h.agrees()
}

// A run that dies between two roles, over a new cluster and over a kept one, heals in the next.
func TestSeedPostgresAFailureBetweenTheRolesHealsInTheNextRun(t *testing.T) {
	for _, failAt := range []int{1, 5, 9} {
		cold := newPgHost(t)
		cold.cluster.failAt = failAt
		if err := cold.run(nil); err == nil {
			t.Fatal("no error")
		}
		if keys := cold.roleKeysRecorded(); len(keys) != 0 {
			t.Errorf("recorded %v", keys)
		}
		cold.mustRun(nil)
		cold.agrees()

		lost, given := lostPgHost(t, pgRowCases["the deployer ran"]...)
		lost.cluster.failAt = failAt
		if err := lost.run(given); err == nil {
			t.Fatal("no error")
		}
		lost.mustRun(nil)
		// The rows' passwords were recorded by the first run, so this one converges the deployer's
		// role on its row, as any rerun does.
		lost.rowsKept()
		lost.agrees()
	}
}

func TestSeedPostgresARegistryThatCannotBeReadChangesNoRole(t *testing.T) {
	h, given := lostPgHost(t, SeedEventsDatabase)
	h.cluster.registryDown = true
	if err := h.run(given); err == nil || !strings.Contains(err.Error(), "No role was changed") {
		t.Fatalf("error %v", err)
	}
	if len(h.cluster.statements) != 0 || len(h.roleKeysRecorded()) != 0 {
		t.Errorf("statements %d, recorded %v", len(h.cluster.statements), h.roleKeysRecorded())
	}
	h.cluster.registryDown = false
	h.mustRun(nil)
	h.rowsKeptOthersAltered()
}

// A row that holds no usable password: an application's role is left alone and nothing is recorded
// for it, and one of the deployer's own two stops the phase.
func TestSeedPostgresARowWithNoUsablePasswordIsNeverGuessedOver(t *testing.T) {
	h, given := lostPgHost(t)
	h.cluster.rows[SeedEventsDatabase] = "not hex"
	before := h.cluster.roles[SeedEventsDatabase]
	h.mustRun(given)
	if _, recorded := h.state().Value("PG_EVENTS_PASSWORD"); recorded || h.cluster.roles[SeedEventsDatabase] != before {
		t.Errorf("recorded %v, or the role changed", recorded)
	}
	h.silent()

	for _, role := range seedDeployerRoles {
		h, given := lostPgHost(t)
		h.cluster.rows[role] = "not hex"
		if err := h.run(given); err == nil || !strings.Contains(err.Error(), "its own role "+role) {
			t.Errorf("%s: %v", role, err)
		}
		if len(h.cluster.statements) != 0 {
			t.Errorf("%s: %d statements", role, len(h.cluster.statements))
		}
		h.silent()
	}
}
