package platform

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-integrations-golib/ids"
)

// PgAdmin is the platform's postgres, as much of it as the bootstrap owns: wait for it to answer,
// then make sure the roles and databases the seed containers boot against are there. In Go it is
// the Pg* functions of this file. Java: platform.PgAdmin.
//
// TWO ARMS, AND WHICH ONE A ROLE GETS IS A DECISION ABOUT WHO OWNS ITS PASSWORD. PgEnsureRole
// converges an existing role on the recorded value; PgEnsureRoleIfMissing creates and then never
// touches. The second is for every application role, because the deployer's resource registry
// becomes their authority the moment they are first deployed. Until then no row holds the password,
// so a role without one gets PgEnsureRole when this run had to make its password anew (qits-5130).
//
// PLAIN pgx, NO POOL. A handful of idempotent statements run once per bootstrap does not need a
// pool, and a configured datasource would make this CLI refuse to start whenever postgres is down,
// which is every bootstrap from nothing until this phase runs. (Java: plain JDBC, no Quarkus
// wiring.)
//
// AUTOCOMMIT, WHICH IS NOT A DEFAULT THIS FILE MAY LOSE. CREATE DATABASE cannot run inside a
// transaction block, so every statement here runs on its own, outside any transaction — the
// simple query protocol, one statement per call.
//
// NOTHING HERE EVER PRINTS A PASSWORD. The identifiers are CLI-owned constants and the passwords
// are generated hex, so the assertions below are a belt rather than a gate — but DDL cannot be
// parametrized, so the belt is checked immediately before every string is assembled, and every
// message that leaves this file has the password taken out of it first.

var (
	// pgIdentifierPattern is postgres' own unquoted-identifier shape, and the whole charset this
	// CLI ever names.
	pgIdentifierPattern = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

	// pgPasswordPattern is generated hex. Nothing else is ever assembled into a statement.
	pgPasswordPattern = regexp.MustCompile(`^[0-9a-f]{16,64}$`)

	// pgClientIDPattern: a client id and an application name have the same shape, and it is the
	// idp's rather than postgres': [a-z][a-z0-9-]{0,127}. Dashes, so pgIdentifierPattern cannot
	// answer for it.
	pgClientIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,127}$`)

	// pgClientSecretPattern is what may be handed to a container as an idp secret. Printable ASCII
	// with no space and no quote, bounded — the idp's generated form, and nothing that could be a
	// truncated row, a placeholder or a line of yaml somebody pasted.
	pgClientSecretPattern = regexp.MustCompile(`^[!-~]{16,512}$`)
)

const (
	// postgres says "already exists" two ways, and both mean another run got there first.
	pgDuplicateDatabase = "42P04"
	pgDuplicateObject   = "42710"

	// pgInvalidPassword is a server that runs and refuses the password.
	pgInvalidPassword = "28P01"

	// Two ways a server says that nobody has made the thing asked for: no such database, and no
	// such table.
	pgNoSuchDatabase = "3D000"
	pgNoSuchTable    = "42P01"

	// pgIdpClientType is pd_resource.resource_type for an idp client, and the registry's own
	// spelling.
	pgIdpClientType = "idp-client"

	// pgDatabaseType is the same for a database.
	pgDatabaseType = "postgresql"

	// pgIdpResource is pd_resource.resource_name for the one idp resource an application
	// declares.
	pgIdpResource = "idp"

	// pgConnectTimeout bounds one connection attempt: the JDBC driver's own connectTimeout
	// default, which the Java version ran with.
	pgConnectTimeout = 10 * time.Second
)

// PgIsPassword is whether a value may ever be assembled into a statement. Asked where a password
// is RESOLVED as well as where it is used, so the refusal can name the key that was set rather
// than arriving three statements later.
func PgIsPassword(value string) bool { return pgPasswordPattern.MatchString(value) }

// PgSession is what this file asks of a connection: run one statement, and read rows back as
// text (a NULL reads as ""; every belt here refuses an empty value). *PgConn is the real one; a
// test fakes it. Java: java.sql.Connection.
type PgSession interface {
	PgExec(ctx context.Context, sql string) error
	PgQuery(ctx context.Context, sql string, args ...any) ([][]string, error)
}

// PgConn is one connection, autocommit, closed by the caller.
type PgConn struct {
	Conn *pgx.Conn
}

// PgError is a statement's failure with the password taken out: the driver puts the statement it
// was given into some of its own messages, and this program's errors reach the screen and the run
// log. SQLState is postgres' code, "" when the failure was not the server's.
type PgError struct {
	Message  string
	SQLState string
}

func (e *PgError) Error() string { return e.Message }

// PgConnect is one connection to jdbcURL — jdbc:postgresql://host:port/database, the Java
// spelling, or the same without jdbc: — as user with password.
func PgConnect(ctx context.Context, jdbcURL, user, password string) (*PgConn, error) {
	config, err := pgx.ParseConfig(strings.TrimPrefix(jdbcURL, "jdbc:"))
	if err != nil {
		return nil, &PgError{Message: pgRedact(pgShortMessage(err), password)}
	}
	// Set rather than spliced into the url, so a password never needs escaping and never sits in
	// a string that can be printed.
	config.User = user
	config.Password = password
	if config.ConnectTimeout == 0 {
		config.ConnectTimeout = pgConnectTimeout
	}
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return nil, pgWrap(err, password)
	}
	return &PgConn{Conn: conn}, nil
}

// Close closes the connection.
func (c *PgConn) Close(ctx context.Context) error { return c.Conn.Close(ctx) }

// PgExec runs one statement on the simple protocol — no prepared statement, no transaction.
func (c *PgConn) PgExec(ctx context.Context, sql string) error {
	_, err := c.Conn.Exec(ctx, sql, pgx.QueryExecModeSimpleProtocol)
	return err
}

// PgQuery reads every row of a query, each column as text.
func (c *PgConn) PgQuery(ctx context.Context, sql string, args ...any) ([][]string, error) {
	rows, err := c.Conn.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][]string
	for rows.Next() {
		values, err := rows.Values()
		if err != nil {
			return nil, err
		}
		row := make([]string, len(values))
		for i, value := range values {
			switch v := value.(type) {
			case nil:
			case string:
				row[i] = v
			default:
				row[i] = fmt.Sprint(v)
			}
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// PgAwaitReady waits until postgres answers a query, saying what the last attempt saw.
//
// On a bootstrap from nothing the first start is an initdb, so the first several polls are
// refused connections rather than errors — which is exactly what the display shows.
//
// A REFUSED PASSWORD ENDS THE WAIT (qits-5130), with an error PgPasswordRefused knows. It is never a
// server that is still starting: during initdb postgres listens on no TCP port, and once it does,
// the password is the one in the cluster and no poll changes it.
func PgAwaitReady(ctx context.Context, jdbcURL, user, password string, timeout time.Duration,
	pc engine.PhaseContext) error {
	_, err := engine.Await(ctx, pc, "postgres at "+jdbcURL, timeout, 2*time.Second,
		func(ctx context.Context) (engine.Poll[string], error) {
			conn, err := PgConnect(ctx, jdbcURL, user, password)
			if PgPasswordRefused(err) {
				return engine.Poll[string]{}, err
			}
			if err != nil {
				return engine.PollPending[string](pgRedact(pgShortMessage(err), password)), nil
			}
			defer conn.Close(context.WithoutCancel(ctx))
			rows, err := conn.PgQuery(ctx, "select 1")
			if err != nil {
				return engine.PollPending[string](pgRedact(pgShortMessage(err), password)), nil
			}
			if len(rows) == 0 {
				return engine.PollPending[string]("connected, no answer to select 1"), nil
			}
			return engine.PollDone("ready", "ready"), nil
		})
	return err
}

// PgPasswordRefused is whether postgres answered and refused the password (SQLSTATE 28P01).
func PgPasswordRefused(err error) bool { return pgSQLState(err) == pgInvalidPassword }

// PgNothingThere is whether postgres answered that the database or the table does not exist, which
// is a machine where the service that owns it has not started yet. Every other error is a question
// that was not answered.
func PgNothingThere(err error) bool {
	state := pgSQLState(err)
	return state == pgNoSuchDatabase || state == pgNoSuchTable
}

// PgEnsureRole is the role, with the password this run recorded.
//
// An existing role is ALTERed rather than left alone, every time. The recorded password is the
// single authority for a CLI-managed role, so a role that drifted — a hand-typed ALTER, a
// half-finished earlier run — converges on the next bootstrap instead of failing every connection
// with nothing to say why.
//
// It answers what happened, for the phase log. Never contains the password.
func PgEnsureRole(ctx context.Context, admin PgSession, role, password string) (string, error) {
	exists, err := pgExists(ctx, admin, "select 1 from pg_catalog.pg_roles where rolname = $1", role)
	if err != nil {
		return "", err
	}
	var sql string
	if exists {
		sql, err = pgAlterRolePassword(role, password)
	} else {
		sql, err = pgCreateRole(role, password)
	}
	if err != nil {
		return "", err
	}
	if err := pgExecute(ctx, admin, sql, password); err != nil {
		if !exists && pgSQLState(err) == pgDuplicateObject {
			// Another run created it between the check and the statement.
			alter, err := pgAlterRolePassword(role, password)
			if err != nil {
				return "", err
			}
			if err := pgExecute(ctx, admin, alter, password); err != nil {
				return "", err
			}
			return "already there, password converged", nil
		}
		return "", err
	}
	if exists {
		return "password converged", nil
	}
	return "created", nil
}

// PgEnsureRoleIfMissing is the role, created with the password this run recorded — and left ALONE
// if it is already there.
//
// THIS IS THE ARM FOR AN APPLICATION'S ROLE, AND THE DIFFERENCE FROM PgEnsureRole IS THE WHOLE
// POINT. An application's credential belongs to the deployer's pd_resource registry from its
// first deploy onwards: that registry is the single authority, its reconcile arm rotates the
// password and records the new one, and the container is then started with what the row says. A
// CLI rerun that ALTERed the role back to the value in .qits-bootstrap.env would take the running
// application's database away from it, with nothing anywhere to say why. So the CLI only opens the
// door — first, before any deployer exists — and never touches it again.
//
// qits_deployments is the one role that keeps PgEnsureRole: the deployer records its OWN
// credential from the environment the bootstrap handed it, so converging on the recorded value is
// what keeps the two in step rather than what breaks them apart.
//
// One more case takes PgEnsureRole (qits-5130): a role without a pd_resource row whose password was
// lost with the state file, so that this run made a new one. No registry owns that password yet, and
// left alone the role would refuse the seed service.
//
// It answers what happened, for the phase log. Never contains the password.
func PgEnsureRoleIfMissing(ctx context.Context, admin PgSession, role, password string) (string, error) {
	exists, err := pgExists(ctx, admin, "select 1 from pg_catalog.pg_roles where rolname = $1", role)
	if err != nil {
		return "", err
	}
	if exists {
		return "already there, password left as it is", nil
	}
	sql, err := pgCreateRole(role, password)
	if err != nil {
		return "", err
	}
	if err := pgExecute(ctx, admin, sql, password); err != nil {
		if pgSQLState(err) == pgDuplicateObject {
			// Another run created it between the check and the statement. Still not altered.
			return "already there, password left as it is", nil
		}
		return "", err
	}
	return "created", nil
}

// PgRecordedPasswords is what the deployer's registry says the application roles log in with, by
// role name.
//
// FROM AN APPLICATION'S FIRST DEPLOY ON, pd_resource IS THE SINGLE AUTHORITY FOR ITS CREDENTIAL —
// the deployer's reconcile arm rotates the role and records what it set, and the value this CLI
// recorded at creation time is what the role WAS, not what it is. Measured on the first
// volumes-kept re-bootstrap after rotation landed: the seed mirror died on "password
// authentication failed" while the registry held the working value all along. So the seed phase
// asks the registry and starts the seed containers with what the rows say, exactly the way the
// deployer starts every successor.
//
// Empty when there is nothing to ask: a fresh volume has no registry database yet, and a cluster
// the deployer never ran against has no table. Both mean the recorded values are still the truth,
// and both answer the same way.
func PgRecordedPasswords(ctx context.Context, registry PgSession) map[string]string {
	recorded := map[string]string{}
	rows, err := registry.PgQuery(ctx, "select role_name, password from pd_resource")
	if err != nil {
		return map[string]string{}
	}
	for _, row := range rows {
		if len(row) < 2 {
			continue
		}
		role, value := row[0], row[1]
		// The same belt as everywhere in this file: nothing that is not a role name and a
		// generated password may steer what a seed container is started with.
		if pgIdentifierPattern.MatchString(role) && PgIsPassword(value) {
			recorded[role] = value
		}
	}
	return recorded
}

// PgRegisteredPasswords is the same question asked strictly (qits-5130): the passwords this program
// may use, and the roles whose row holds none it may.
//
// A role in neither may have its password changed, so a failed read is an error: read as "no row"
// it would take a running application's database away. A missing table has no rows.
func PgRegisteredPasswords(ctx context.Context, registry PgSession) (usable map[string]string,
	unusable map[string]bool, err error) {
	rows, err := registry.PgQuery(ctx, "select role_name, password from pd_resource where role_name is not null")
	if PgNothingThere(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, pgWrap(err, "")
	}
	usable, unusable = map[string]string{}, map[string]bool{}
	for _, row := range rows {
		if PgIsPassword(row[1]) {
			usable[row[0]] = row[1]
		} else {
			unusable[row[0]] = true
		}
	}
	// Two applications may have a row for one role. One that can be used is enough.
	for role := range usable {
		delete(unusable, role)
	}
	return usable, unusable, nil
}

// PgIdpSeeded is whether the idp has seeded its first client already: its idp_seed row. It seeds
// once per installation and keeps a hash, so after that no new secret of the bootstrap's client is
// ever accepted. No table is an idp that never started.
func PgIdpSeeded(ctx context.Context, idp PgSession) (bool, error) {
	rows, err := idp.PgQuery(ctx, "select 1 from idp_seed")
	if PgNothingThere(err) {
		return false, nil
	}
	if err != nil {
		return false, pgWrap(err, "")
	}
	return len(rows) > 0, nil
}

// ReleaseSealingKeySetting is qits-release's setting that holds its sealing key; see
// BootstrapReleaseSealingKey.
const ReleaseSealingKeySetting = "QITS_RELEASE_SEALING_KEY"

// PgReleaseSealingKey is the sealing key the deployer's settings hold for qits-release in
// environmentName, false when they hold none. A blank one is an error and not "none": the caller
// makes a new key when there is none, and that would overwrite a row somebody has to look at.
//
// Read from the table, because the deployer's own API never shows a secret setting's value.
func PgReleaseSealingKey(ctx context.Context, deployments PgSession, environmentName string) (string, bool, error) {
	rows, err := deployments.PgQuery(ctx, "select value from pd_setting"+
		" where application_name = $1 and environment_name = $2 and setting_key = $3",
		model.Application(model.Release), environmentName, ReleaseSealingKeySetting)
	if PgNothingThere(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, pgWrap(err, "")
	}
	if len(rows) == 0 {
		return "", false, nil
	}
	key := strings.TrimSpace(rows[0][0])
	if key == "" {
		return "", false, errors.New("the deployer's setting " + ReleaseSealingKeySetting + " is blank")
	}
	return key, true, nil
}

// --- the deployer's idp-client rows -----------------------------------------------------------

// PgIdpRow is what the platform is addressed by and what it presents, as one row of the deployer's
// registry: ApplicationName is the plain application name — qits-projects, never the alias;
// ClientID the WIRE ALIAS, which is what the idp knows the client as; Secret the idp-issued
// secret. Never logged, never printed, never recorded in .qits-bootstrap.env. Java: IdpRow.
type PgIdpRow struct {
	ApplicationName string
	ClientID        string
	Secret          string
}

// PgRecordedIdpClients is WHAT qits-deployments' REGISTRY SAYS EACH SEED APPLICATION'S IDP CLIENT
// PRESENTS, by application name.
//
// It is the same posture PgRecordedPasswords takes for the database half, and for the same reason:
// pd_resource is the single authority for an application's credentials from its first deploy on,
// and a value this CLI remembers is what the credential WAS. The idp says a secret once, at the
// call that issued it, so a row is the only place a working one can be read back from at all.
//
// EMPTY WHEN THERE IS NOTHING TO ASK, AND AN ERROR WHEN NOBODY ANSWERED. A bootstrap from nothing
// has no pd_resource table yet — qits-deployments' Flyway has not run — and that table missing
// (SQLSTATE 42P01) reads as "nothing recorded", the same answer as a table with no rows. Every
// other failure, a connection that does not open included, is an ERROR: the caller decides from
// this map whether to create and rotate, and a question nobody answered read as "there is none"
// rotated every seed client a running service was holding (qits-5131).
//
// The same belt as everywhere in this file: a row that is not an application name, a client id
// and a plausible secret never steers what a container is started with.
//
// A ROW'S KEY IS THE TIER, AND THERE IS ALWAYS ONE. Every application is deployed into the
// designated environment — a platform service included, since qits-deployments' V8 rekey — and
// its ResourceProvisioning refuses outright a deployment that names no environment. So this asks
// for the tier, and PgRecordIdpClient always writes it. What IS plane-dependent is the CLIENT ID
// in the row, which is a wire alias and so bare for a platform service (qits-deployments) and
// qualified for an environment one (prod-qits-ci) — model.WireAlias is the one place that decides
// it.
//
// THE NULL ARM FINDS A PRE-V8 ROW AND NOTHING ELSE. Platform-plane rows used to be written with
// environment_name null, and environment_name = 'prod' is false for a null — so a machine
// bootstrapped before the rekey would read as "never recorded" and have two live credentials
// rotated under it. It is a migration courtesy on the READ, never a shape this program writes: a
// row written null would be one the deployer's own findOne(app, tier, "idp") cannot see, and the
// unique key is nulls not distinct, so it would insert a SECOND row beside ours rather than
// conflict with it and then rotate a secret the seed containers are holding.
//
// environmentName is the tier the rows are keyed under.
func PgRecordedIdpClients(ctx context.Context, jdbcURL, user, password, environmentName string) (map[string]PgIdpRow, error) {
	registry, err := PgConnect(ctx, jdbcURL, user, password)
	if err != nil {
		return nil, fmt.Errorf("the deployer's registry could not be read: %w", err)
	}
	defer registry.Close(context.WithoutCancel(ctx))
	return pgReadRecordedIdpClients(ctx, registry, environmentName)
}

func pgReadRecordedIdpClients(ctx context.Context, registry PgSession, environmentName string) (map[string]PgIdpRow, error) {
	recorded := map[string]PgIdpRow{}
	rows, err := registry.PgQuery(ctx,
		"select application_name, client_id, password from pd_resource"+
			" where resource_type = $1"+
			" and (environment_name = $2 or environment_name is null)",
		pgIdpClientType, environmentName)
	if pgSQLState(err) == pgNoSuchTable {
		return recorded, nil
	}
	if err != nil {
		return nil, fmt.Errorf("the deployer's registry could not be read: %w", err)
	}
	for _, row := range rows {
		if len(row) < 3 {
			continue
		}
		application, clientID, secret := row[0], row[1], row[2]
		if pgClientIDPattern.MatchString(application) && pgClientIDPattern.MatchString(clientID) &&
			pgClientSecretPattern.MatchString(secret) {
			recorded[application] = PgIdpRow{ApplicationName: application, ClientID: clientID, Secret: secret}
		}
	}
	return recorded, nil
}

// PgRecordIdpClient records one idp client in the deployer's registry, in the shape the deployer's
// own ResourceProvisioning.storeIdpRow writes.
//
// IT NEVER CREATES THE TABLE, AND THAT IS NOT A CONVENIENCE IT IS MISSING. The table belongs to
// qits-deployments' Flyway lineage — V1 owns it — and a table this program created would be one
// Flyway did not, so the deployer's next migration would fail against a relation that already
// exists. A bootstrap from nothing simply has no registry yet: this answers false, the caller says
// so, and the next run records the row once the deployer has migrated. The credential is not lost
// by that — the create/409/rotate arm re-issues one.
//
// The upsert's conflict target is the registry's own unique key,
// (application_name, environment_name, resource_name).
//
// environmentName IS THE TIER AND IS NEVER EMPTY. A null is the retired pre-V8 shape, and writing
// one would not fail loudly — the key is nulls not distinct, so a null and prod are different keys
// and the insert would SUCCEED beside the deployer's own row rather than update it. The deployer
// would then find nothing at findOne(app, tier, "idp"), provision a second credential and rotate
// the one the seed containers are already holding. Same failure the postgres half of this file
// learned; the caller passes boot.config.envName() for every application, whatever plane it is
// on.
//
// It answers whether the row is there now: false rather than an error for the absent table,
// because a missing registry is a stage of a bootstrap and not a failure of one. The error is a
// quadruple this program may not record (Java: IllegalArgumentException) — a bug in the caller.
func PgRecordIdpClient(ctx context.Context, jdbcURL, user, password, applicationName,
	environmentName, clientID, secret string) (bool, error) {
	// The environment is checked with the rest, and it is the one of the four that is checked for
	// being THERE rather than for being safe: an empty one slips past every other guard in this
	// file and lands as a second row nobody will look at again.
	if !pgClientIDPattern.MatchString(applicationName) || !pgClientIDPattern.MatchString(environmentName) ||
		!pgClientIDPattern.MatchString(clientID) || !pgClientSecretPattern.MatchString(secret) {
		// The value is deliberately not in the message.
		return false, fmt.Errorf("not a (application, environment, client, secret) quadruple this "+
			"program may record: %s / %s / %s", applicationName, environmentName, clientID)
	}
	registry, err := PgConnect(ctx, jdbcURL, user, password)
	if err != nil {
		return false, nil
	}
	defer registry.Close(context.WithoutCancel(ctx))
	return PgWriteIdpClient(ctx, registry, applicationName, environmentName, clientID, secret) == nil, nil
}

// PgWriteIdpClient is the row of PgRecordIdpClient, on a connection that is there. It checks nothing
// but the values.
func PgWriteIdpClient(ctx context.Context, registry PgSession, applicationName, environmentName, clientID,
	secret string) error {
	if !pgClientIDPattern.MatchString(applicationName) || !pgClientIDPattern.MatchString(environmentName) ||
		!pgClientIDPattern.MatchString(clientID) || !pgClientSecretPattern.MatchString(secret) {
		// The value is deliberately not in the message.
		return fmt.Errorf("not a (application, environment, client, secret) quadruple this "+
			"program may record: %s / %s / %s", applicationName, environmentName, clientID)
	}
	// created_at is INSERT-ONLY: the update arm leaves it, so a row keeps saying when the
	// credential first existed rather than when it was last touched.
	_, err := registry.PgQuery(ctx,
		"insert into pd_resource (id, application_name, environment_name,"+
			" resource_name, resource_type, database_name, role_name,"+
			" client_id, password, created_at, last_provisioned_at)"+
			" values ($1, $2, $3, $4, $5, null, null, $6, $7, now(), now())"+
			" on conflict (application_name, environment_name, resource_name)"+
			" do update set resource_type = excluded.resource_type,"+
			" database_name = null, role_name = null,"+
			" client_id = excluded.client_id, password = excluded.password,"+
			" last_provisioned_at = now()",
		ids.New().String(), applicationName, environmentName, pgIdpResource, pgIdpClientType,
		clientID, secret)
	if err != nil {
		return pgWrap(err, secret)
	}
	return nil
}

// PgRecordDatabase records one database of an application in the deployer's registry, in the shape
// the deployer's own ResourceProvisioning writes, and only when there is no row yet: a row is the
// authority on the password (qits-5767).
//
// For nodes-control alone. The first deployment of every other seed service finds the role without
// a row, gives it a fresh password and starts the successor with it. nodes-control carries out its
// own first deployment, so a new password there would stop it in the middle of that.
//
// The error is a tuple this program may not record, or the driver's: the table exists by now, as
// the deployer answers.
func PgRecordDatabase(ctx context.Context, registry PgSession, applicationName, environmentName,
	resourceName, database, password string) error {
	if !pgClientIDPattern.MatchString(applicationName) || !pgClientIDPattern.MatchString(environmentName) ||
		!pgIdentifierPattern.MatchString(resourceName) || !pgIdentifierPattern.MatchString(database) ||
		!pgPasswordPattern.MatchString(password) {
		return fmt.Errorf("not a database this program may record: %s / %s / %s / %s", applicationName,
			environmentName, resourceName, database)
	}
	_, err := registry.PgQuery(ctx,
		"insert into pd_resource (id, application_name, environment_name,"+
			" resource_name, resource_type, database_name, role_name,"+
			" client_id, password, created_at, last_provisioned_at)"+
			" values ($1, $2, $3, $4, $5, $6, $6, null, $7, now(), now())"+
			" on conflict (application_name, environment_name, resource_name) do nothing",
		ids.New().String(), applicationName, environmentName, resourceName, pgDatabaseType, database, password)
	if err != nil {
		return pgWrap(err, password)
	}
	return nil
}

// PgRenameDatabase gives an application's database and its role another name, in the deployer's registry
// too, and keeps the data and the password (qits-5902). It answers whether there was anything to rename.
// A run that broke off in it is gone on with by the next one: the old database is there until the last
// statement.
//
// The role goes before the database: whoever still uses the old name can log in no more, and the server
// renames no database that somebody is connected to.
func PgRenameDatabase(ctx context.Context, admin PgSession, registry func(func(PgSession) error) error,
	applicationName, from, to string) (bool, error) {
	for _, name := range []string{from, to} {
		if _, err := pgIdentifier(name); err != nil {
			return false, err
		}
	}
	old, err := PgHasDatabase(ctx, admin, from)
	if err != nil || !old {
		return false, err
	}
	taken, err := PgHasDatabase(ctx, admin, to)
	if err != nil {
		return false, err
	}
	if taken {
		return false, fmt.Errorf("postgres has the databases %s and %s, and %s can have one. Nothing was changed. "+
			"Look which one has its data, drop the other one, and rerun", from, to, applicationName)
	}
	if err := registry(func(deployer PgSession) error {
		_, err := deployer.PgQuery(ctx, "update pd_resource set database_name = $1, role_name = $1"+
			" where application_name = $2 and database_name = $3", to, applicationName, from)
		if err != nil && !PgNothingThere(err) {
			return pgWrap(err, "")
		}
		return nil
	}); err != nil {
		return false, err
	}
	const roles = "select 1 from pg_catalog.pg_roles where rolname = $1"
	role, err := pgExists(ctx, admin, roles, from)
	if err != nil {
		return false, err
	}
	if role {
		if err := pgExecute(ctx, admin, "alter role "+from+" rename to "+to, ""); err != nil {
			return false, err
		}
	}
	if _, err := admin.PgQuery(ctx, "select pg_terminate_backend(pid) from pg_catalog.pg_stat_activity"+
		" where datname = $1", from); err != nil {
		return false, pgWrap(err, "")
	}
	if err := pgExecute(ctx, admin, "alter database "+from+" rename to "+to, ""); err != nil {
		return false, err
	}
	return true, nil
}

// PgHasDatabase is whether the server behind admin has a database of that name — the question
// seed-postgres asks of both servers before it places an application's databases (qits-3210). A
// bound parameter, so the name needs no identifier check here.
func PgHasDatabase(ctx context.Context, admin PgSession, database string) (bool, error) {
	return pgExists(ctx, admin, "select 1 from pg_catalog.pg_database where datname = $1", database)
}

// PgEnsureDatabase is the database, owned by its own role and closed to everyone else. It answers
// what happened, for the phase log.
func PgEnsureDatabase(ctx context.Context, admin PgSession, database, owner string) (string, error) {
	exists, err := pgExists(ctx, admin, "select 1 from pg_catalog.pg_database where datname = $1", database)
	if err != nil {
		return "", err
	}
	if exists {
		return "already there", nil
	}
	create, err := pgCreateDatabase(database, owner)
	if err != nil {
		return "", err
	}
	if err := pgExecute(ctx, admin, create, ""); err != nil {
		if pgSQLState(err) == pgDuplicateDatabase {
			return "already there", nil
		}
		return "", err
	}
	// The default is that every role may connect. This database holds one application's data and
	// every other application on this instance is a peer, not a guest.
	revoke, err := pgRevokePublic(database)
	if err != nil {
		return "", err
	}
	if err := pgExecute(ctx, admin, revoke, ""); err != nil {
		return "", err
	}
	return "created, owned by " + owner + ", closed to public", nil
}

// --- the statements, assembled after the identifiers are checked ------------------------------

func pgCreateRole(role, password string) (string, error) {
	name, err := pgIdentifier(role)
	if err != nil {
		return "", err
	}
	secret, err := pgSecret(password)
	if err != nil {
		return "", err
	}
	return "create role " + name + " login password '" + secret + "'", nil
}

func pgAlterRolePassword(role, password string) (string, error) {
	name, err := pgIdentifier(role)
	if err != nil {
		return "", err
	}
	secret, err := pgSecret(password)
	if err != nil {
		return "", err
	}
	return "alter role " + name + " password '" + secret + "'", nil
}

func pgCreateDatabase(database, owner string) (string, error) {
	name, err := pgIdentifier(database)
	if err != nil {
		return "", err
	}
	role, err := pgIdentifier(owner)
	if err != nil {
		return "", err
	}
	return "create database " + name + " owner " + role, nil
}

func pgRevokePublic(database string) (string, error) {
	name, err := pgIdentifier(database)
	if err != nil {
		return "", err
	}
	return "revoke all on database " + name + " from public", nil
}

// pgIdentifier is the last check before a name reaches a statement. DDL cannot be parametrized, so
// this is the only thing between a name and the server — which is why it is here, at the
// assembly, rather than only where the name was chosen.
func pgIdentifier(name string) (string, error) {
	if !pgIdentifierPattern.MatchString(name) {
		return "", fmt.Errorf("not a name this program may put in a statement: %s", name)
	}
	return name, nil
}

// pgSecret is the same check for a password, which is a literal in the statement and cannot be
// bound.
func pgSecret(password string) (string, error) {
	if !PgIsPassword(password) {
		// The value is deliberately not in the message.
		return "", errors.New("the postgres password this run resolved is not 16-64 hex " +
			"characters, and nothing else may be assembled into a statement")
	}
	return password, nil
}

// pgRedact is: whatever a message says, the password is not in it.
func pgRedact(text, password string) string {
	if strings.TrimSpace(password) == "" {
		return text
	}
	return strings.ReplaceAll(text, password, "***")
}

// --- small helpers ----------------------------------------------------------------------------

func pgExists(ctx context.Context, admin PgSession, query, value string) (bool, error) {
	rows, err := admin.PgQuery(ctx, query, value)
	if err != nil {
		return false, err
	}
	return len(rows) > 0, nil
}

// pgExecute runs one statement and answers its failure with the password taken out: the driver
// puts the statement it was given into some of its own messages, and this program's errors reach
// the screen and the run log.
func pgExecute(ctx context.Context, admin PgSession, sql, password string) error {
	if err := admin.PgExec(ctx, sql); err != nil {
		return pgWrap(err, password)
	}
	return nil
}

// pgWrap is a driver error as a PgError: redacted, its SQLSTATE kept.
func pgWrap(err error, password string) error {
	return &PgError{Message: pgRedact(pgShortMessage(err), password), SQLState: pgSQLState(err)}
}

// pgSQLState is the SQLSTATE of a server's error, "" for any other failure.
func pgSQLState(err error) string {
	var own *PgError
	if errors.As(err, &own) {
		return own.SQLState
	}
	var server *pgconn.PgError
	if errors.As(err, &server) {
		return server.Code
	}
	return ""
}

func pgShortMessage(err error) string {
	message := strings.TrimSpace(err.Error())
	if message == "" {
		return fmt.Sprintf("%T", err)
	}
	return message
}
