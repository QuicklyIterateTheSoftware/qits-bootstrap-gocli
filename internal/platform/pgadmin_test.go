package platform

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// What can be tested without a server: the belt that stands between a name and a statement, and
// the rule that no message ever carries the password. The statements themselves are proved by a
// real bootstrap, like every other phase that shells out.

const pgTestPassword = "0123456789abcdef"

// pgTestSQL is a statement the test expects to assemble.
func pgTestSQL(sql string, err error) string {
	if err != nil {
		panic(err)
	}
	return sql
}

func TestPgAdminTheStatementsSayWhatTheyAreForAndCarryTheNamesGiven(t *testing.T) {
	cases := []struct {
		got  func() (string, error)
		want string
	}{
		{func() (string, error) { return pgCreateRole("qits_deployments", pgTestPassword) },
			"create role qits_deployments login password '" + pgTestPassword + "'"},
		{func() (string, error) { return pgAlterRolePassword("qits_deployments", pgTestPassword) },
			"alter role qits_deployments password '" + pgTestPassword + "'"},
		{func() (string, error) { return pgCreateDatabase("qits_deployments", "qits_deployments") },
			"create database qits_deployments owner qits_deployments"},
		{func() (string, error) { return pgRevokePublic("qits_deployments") },
			"revoke all on database qits_deployments from public"},
	}
	for _, c := range cases {
		got, err := c.got()
		if err != nil || got != c.want {
			t.Errorf("got %q (%v), want %q", got, err, c.want)
		}
	}
}

func TestPgAdminANameThatIsNotOneNeverReachesAStatement(t *testing.T) {
	// DDL cannot be parametrized, so this check is the only thing between a name and the server.
	// Every one of these is rejected at assembly, not at the server.
	for _, hostile := range []string{
		"qits_deployments; drop database postgres",
		`qits_deployments"`,
		"qits deployments",
		"QITS_DEPLOYMENTS",
		"1deployments",
		"",
	} {
		for what, assemble := range map[string]func() (string, error){
			"database": func() (string, error) { return pgCreateDatabase(hostile, "qits_deployments") },
			"owner":    func() (string, error) { return pgCreateDatabase("qits_deployments", hostile) },
			"role":     func() (string, error) { return pgCreateRole(hostile, pgTestPassword) },
			"revoke":   func() (string, error) { return pgRevokePublic(hostile) },
		} {
			if sql, err := assemble(); err == nil {
				t.Errorf("%s %q was assembled: %q", what, hostile, sql)
			}
		}
	}
	// 63 bytes is postgres' own limit; one more is silently truncated by the server, which is how
	// two names become one.
	if _, err := pgCreateDatabase(strings.Repeat("q", 64), "qits_deployments"); err == nil {
		t.Error("a 64-byte name was assembled")
	}
	if sql, err := pgCreateDatabase(strings.Repeat("q", 63), "qits_deployments"); err != nil || sql == "" {
		t.Errorf("a 63-byte name was refused: %v", err)
	}
}

func TestPgAdminOnlyGeneratedHexIsEverAssembledIntoAStatement(t *testing.T) {
	for _, hostile := range []string{"' or 1=1 --", "short", "not-hex-at-all-really",
		"0123456789ABCDEF", ""} {
		if sql, err := pgCreateRole("qits_deployments", hostile); err == nil {
			t.Errorf("%q was assembled: %q", hostile, sql)
		}
	}
}

func TestPgAdminTheSameCheckIsAvailableWhereAPasswordIsResolved(t *testing.T) {
	// Asked at resolution too, so a given value that cannot be assembled is refused by the phase
	// that can name the key that was set.
	for value, want := range map[string]bool{pgTestPassword: true, "hunter2": false, "": false} {
		if got := PgIsPassword(value); got != want {
			t.Errorf("PgIsPassword(%q) = %v", value, got)
		}
	}
}

func TestPgAdminTheRefusalDoesNotRepeatThePassword(t *testing.T) {
	// The value is what must not reach the screen, and a validation message is a screen line.
	_, err := pgCreateRole("qits_deployments", "' or 1=1 --")
	if err == nil || strings.Contains(err.Error(), "or 1=1") {
		t.Fatalf("refusal %v", err)
	}
}

func TestPgAdminNothingThisFileSaysCarriesThePassword(t *testing.T) {
	// The driver puts what it was given into some of its own messages, and those become this
	// program's errors and status lines.
	cases := []struct{ text, password, want string }{
		{"FATAL: password " + pgTestPassword + " rejected", pgTestPassword, "FATAL: password *** rejected"},
		{"", pgTestPassword, ""},
		{"connection refused", "", "connection refused"},
	}
	for _, c := range cases {
		if got := pgRedact(c.text, c.password); got != c.want {
			t.Errorf("pgRedact(%q) = %q, want %q", c.text, got, c.want)
		}
	}
	// And a failed statement's error has it taken out too.
	failing := &pgTestPostgres{failWith: errors.New("syntax error at " + pgTestPassword)}
	_, err := PgEnsureRole(context.Background(), failing, "qits_ci", pgTestPassword)
	if err == nil || strings.Contains(err.Error(), pgTestPassword) {
		t.Fatalf("error %v", err)
	}
}

// WHICH ARM A ROLE GETS is the one decision in this file that a rerun can get wrong, so it is the
// one thing worth a fake server: an application role that is already there must be left exactly
// as it is.
func TestPgAdminAnApplicationRoleIsCreatedOnceAndThenLeftAlone(t *testing.T) {
	ctx := context.Background()
	empty := &pgTestPostgres{}
	if got, err := PgEnsureRoleIfMissing(ctx, empty, "qits_ci", pgTestPassword); err != nil || got != "created" {
		t.Fatalf("got %q, %v", got, err)
	}
	create := pgTestSQL(pgCreateRole("qits_ci", pgTestPassword))
	if !slices.Equal(empty.statements, []string{create}) {
		t.Fatalf("statements %q", empty.statements)
	}

	standing := &pgTestPostgres{existing: []string{"qits_ci"}}
	got, err := PgEnsureRoleIfMissing(ctx, standing, "qits_ci", pgTestPassword)
	if err != nil || !strings.Contains(got, "left as it is") {
		t.Fatalf("got %q, %v", got, err)
	}
	// NOT an ALTER. From its first deployment the deployer's resource registry holds this role's
	// password, and a rerun that put the recorded one back would take the running application's
	// own database away from it.
	if len(standing.statements) != 0 {
		t.Fatalf("statements %q", standing.statements)
	}
}

func TestPgAdminTheDeployersOwnRoleStillConvergesOnTheRecordedPassword(t *testing.T) {
	// The other arm, and correct for exactly one role: the deployer registers the credential this
	// CLI issued it, so the recorded value and the row say the same thing.
	standing := &pgTestPostgres{existing: []string{"qits_deployments"}}
	got, err := PgEnsureRole(context.Background(), standing, "qits_deployments", pgTestPassword)
	if err != nil || got != "password converged" {
		t.Fatalf("got %q, %v", got, err)
	}
	alter := pgTestSQL(pgAlterRolePassword("qits_deployments", pgTestPassword))
	if !slices.Equal(standing.statements, []string{alter}) {
		t.Fatalf("statements %q", standing.statements)
	}
}

func TestPgAdminTheRegistrysRowsAreReadBackAndTheBeltStillHolds(t *testing.T) {
	// A surviving cluster: the deployer rotated these roles and recorded what it set. The seed
	// must use the rows — and the same belt as everywhere: a row that is not a role name and a
	// generated password never steers what a seed container is started with.
	registry := &pgTestRegistry{rows: [][]string{
		{"qits_ci", "feedfacefeedface"},
		{"qits_platform_mirror", "not-hex-at-all!"},
		{"Robert'); drop", pgTestPassword}}}
	got := PgRecordedPasswords(context.Background(), registry)
	if want := map[string]string{"qits_ci": "feedfacefeedface"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestPgAdminAClusterTheDeployerNeverRanAgainstAnswersNothing(t *testing.T) {
	// No pd_resource table — a fresh volume, or a pre-registry cluster. Then the recorded values
	// are still the truth, and the caller hears "nothing" rather than an error.
	if got := PgRecordedPasswords(context.Background(), &pgTestRegistry{}); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

// THE IDP-CLIENT HALF OF THE SAME REGISTRY, AND THE SAME BELT. A row that is not an application
// name, a client id and a plausible secret must never steer what a seed container is started with
// — the values reach a running service's credentials, not just a log line.
func TestPgAdminTheIdpClientRowsAreReadBackAndTheBeltStillHolds(t *testing.T) {
	registry := &pgTestRegistry{rows: [][]string{
		{"qits-projects", "prod-qits-projects", "s3cr3t-and-long-enough"},
		// No secret worth the name: a truncated or placeholder value would be handed to a
		// container that then cannot authenticate at all.
		{"qits-ci", "prod-qits-ci", "short"},
		// Not a client id, so not a row this program derived.
		{"qits-events", "PROD-QITS-EVENTS", "s3cr3t-and-long-enough"},
		{"Robert'); drop", "prod-qits-x", "s3cr3t-and-long-enough"}}}

	got, err := pgReadRecordedIdpClients(context.Background(), registry, "prod")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]PgIdpRow{"qits-projects": {ApplicationName: "qits-projects",
		ClientID: "prod-qits-projects", Secret: "s3cr3t-and-long-enough"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	if want := []any{"idp-client", "prod"}; !reflect.DeepEqual(registry.args, want) {
		t.Fatalf("bound %v, want %v", registry.args, want)
	}
}

// A BOOTSTRAP FROM NOTHING HAS NO REGISTRY AT ALL — qits-deployments' Flyway has not run, so there
// is no database, no table and no column. That answers the same as "nothing recorded", because it
// is the same answer: the caller creates the clients and records them on the next run.
func TestPgAdminAMachineWithNoDeployerRegistryAnswersNothingRatherThanFailing(t *testing.T) {
	got, err := pgReadRecordedIdpClients(context.Background(), &pgTestRegistry{}, "prod")
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("got %v, err %v", got, err)
	}
}

// A REGISTRY THAT DID NOT ANSWER IS NOT AN EMPTY ONE (qits-5131). Read as "nothing recorded", it
// sent every seed client down create, 409 and rotate, and rotated the secret a running service
// holds. Only the missing table is a stage of a bootstrap; every other failure is the caller's to
// stop on.
func TestPgAdminARegistryThatFailsToAnswerIsAnErrorNotAnEmptyRegistry(t *testing.T) {
	for name, failure := range map[string]error{
		"another server error": &pgconn.PgError{Code: "57P01", Message: "terminating connection"},
		"a dropped connection": errors.New("unexpected EOF"),
	} {
		t.Run(name, func(t *testing.T) {
			got, err := pgReadRecordedIdpClients(context.Background(), &pgTestRegistry{err: failure}, "prod")
			if err == nil || got != nil {
				t.Fatalf("got %v, err %v", got, err)
			}
			if !errors.Is(err, failure) {
				t.Fatalf("the cause is not kept: %v", err)
			}
		})
	}
}

// A registry that cannot be connected to is an error too, not "nothing recorded".
func TestPgAdminARegistryThatCannotBeReachedIsAnError(t *testing.T) {
	got, err := PgRecordedIdpClients(context.Background(), "jdbc:not a url", "postgres", pgTestPassword, "prod")
	if err == nil || got != nil {
		t.Fatalf("got %v, err %v", got, err)
	}
	if strings.Contains(err.Error(), pgTestPassword) {
		t.Fatalf("the error repeats the password: %v", err)
	}
}

func TestPgAdminAQuadrupleThisProgramMayNotRecordIsRefusedAtAssembly(t *testing.T) {
	cases := []struct {
		name                                string
		application, environment, client, s string
	}{
		// The same belt on the WRITE side, and it errors rather than answering false: a false
		// says "there is no table yet", which is a stage of a bootstrap, while a quadruple this
		// program should never have derived is a bug in the caller.
		{"a secret that is no secret", "qits-projects", "prod", "prod-qits-projects", "short"},
		// A ROW'S KEY IS THE TIER AND THERE IS ALWAYS ONE. An empty environment is the retired
		// pre-V8 shape, and it is the one bad value here that would not fail loudly: the unique
		// key is nulls not distinct, so a null and prod are different keys and the insert would
		// SUCCEED beside the deployer's own row rather than update it — leaving the deployer to
		// find nothing at findOne(app, tier, "idp"), provision a second credential and rotate the
		// one the seed containers hold. Refused at assembly instead.
		{"a row with no environment", "qits-deployments", "", "qits-deployments", "s3cr3t-and-long-enough"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			recorded, err := PgRecordIdpClient(context.Background(), "jdbc:postgresql://nowhere.invalid:5432/x",
				"postgres", pgTestPassword, c.application, c.environment, c.client, c.s)
			if err == nil || recorded {
				t.Fatalf("recorded %v, err %v", recorded, err)
			}
			if strings.Contains(err.Error(), c.s) {
				t.Fatalf("the refusal repeats the secret: %v", err)
			}
		})
	}
}

// nodes-control's rows (qits-5767): a database is recorded only where there is no row, as a row is the
// authority on the password, and neither refusal repeats a secret.
func TestPgRecordDatabaseNeverReplacesARow(t *testing.T) {
	session := &pgTestStatements{}
	if err := PgRecordDatabase(context.Background(), session, "nodes-control", "prod", "db", "qits_nodes_control", pgTestPassword); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(session.sql, "on conflict (application_name, environment_name, resource_name) do nothing") {
		t.Errorf("ran %s", session.sql)
	}
	if want := []any{"nodes-control", "prod", "db", "postgresql", "qits_nodes_control", pgTestPassword}; !slices.Equal(session.args[1:], want) {
		t.Errorf("bound %v", session.args[1:])
	}
	for _, bad := range [][5]string{{"nodes-control", "", "db", "qits_nodes_control", pgTestPassword},
		{"nodes-control", "prod", "db", "Nodes; drop", pgTestPassword}, {"nodes-control", "prod", "db", "qits_nodes_control", "not-hex-at-all-now"}} {
		session.sql = ""
		err := PgRecordDatabase(context.Background(), session, bad[0], bad[1], bad[2], bad[3], bad[4])
		if err == nil || session.sql != "" || strings.Contains(err.Error(), bad[4]) {
			t.Errorf("%v: %v", bad[:4], err)
		}
	}
	session.err = errors.New("refused for s3cr3t-and-long-enough")
	err := PgWriteIdpClient(context.Background(), session, "nodes-control", "prod", "prod-nodes-control", "s3cr3t-and-long-enough")
	if err == nil || strings.Contains(err.Error(), "s3cr3t") {
		t.Errorf("the client: %v", err)
	}
}

type pgTestStatements struct {
	sql  string
	args []any
	err  error
}

func (p *pgTestStatements) PgExec(context.Context, string) error { return nil }

func (p *pgTestStatements) PgQuery(_ context.Context, sql string, args ...any) ([][]string, error) {
	p.sql, p.args = sql, args
	return nil, p.err
}

// pgTestPostgres is a postgres that answers the only two things this file asks of one: whether a
// name is in pg_catalog, and here is a statement. A fake rather than a server, because the question
// is which statements are assembled — and these tests run without docker like every other.
type pgTestPostgres struct {
	existing   []string
	statements []string
	failWith   error
}

func (p *pgTestPostgres) PgExec(_ context.Context, sql string) error {
	if p.failWith != nil {
		return p.failWith
	}
	p.statements = append(p.statements, sql)
	return nil
}

func (p *pgTestPostgres) PgQuery(_ context.Context, _ string, args ...any) ([][]string, error) {
	if len(args) == 1 && slices.Contains(p.existing, args[0].(string)) {
		return [][]string{{"1"}}, nil
	}
	return nil, nil
}

// pgTestRegistry is the deployer's registry, as the readers see it: a table of rows — or no table
// at all, which is what nil rows mean here (the server's own 42P01). It holds one table and
// answers every row of it, so what was bound changes nothing. err, when set, is every query's
// failure instead.
type pgTestRegistry struct {
	rows [][]string
	args []any
	err  error
}

func (r *pgTestRegistry) PgExec(context.Context, string) error { return nil }

func (r *pgTestRegistry) PgQuery(_ context.Context, _ string, args ...any) ([][]string, error) {
	r.args = args
	if r.err != nil {
		return nil, r.err
	}
	if r.rows == nil {
		return nil, &pgconn.PgError{Code: "42P01", Message: `relation "pd_resource" does not exist`}
	}
	return r.rows, nil
}
