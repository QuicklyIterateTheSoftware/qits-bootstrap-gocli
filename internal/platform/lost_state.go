package platform

import (
	"path/filepath"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// A state file that is gone while the volumes are still there (qits-5130). The databases keep the
// passwords of the run that made them, so new ones open nothing. Three places find out: the check
// before a run, seed-postgres and idp-bootstrap-client. They all say the same ways out, from here.

const (
	// PgSuperuserPasswordKey is the postgres superuser's password in .qits-bootstrap.env.
	// seed-postgres writes it before it makes the volume, so a volume without this line is one
	// whose state file was lost, never a run that stopped early.
	PgSuperuserPasswordKey = "PG_SUPERUSER_PASSWORD"
	// PgSuperuserPasswordProperty is the property that gives it, and PgSuperuserPasswordVariable
	// the property's environment name.
	PgSuperuserPasswordProperty = "qits.pg.superuser-password"
	PgSuperuserPasswordVariable = "QITS_PG_SUPERUSER_PASSWORD"
)

// BootstrapSecretProperty is the property that gives the secret of the bootstrap's own idp client.
func BootstrapSecretProperty(envName string) string {
	return "qits.idp.client." + model.BootstrapClientID(envName) + ".secret"
}

// BootstrapSecretVariable is that property's environment name.
func BootstrapSecretVariable(envName string) string {
	return "QITS_IDP_CLIENT_" + model.ClientKey(model.BootstrapClientID(envName)) + "_SECRET"
}

// LostStateWaysOut is what a person can do when the platform's data is still in volume and
// stateFile does not hold the passwords that open it. It names variables, never a value.
func LostStateWaysOut(stateFile, envName, volume string) string {
	return "There are three ways out:\n" +
		"  1. Bring the old state file back to " + stateFile + ", or set QITS_WRAPPER_DIR to the " +
		"wrapper that has it.\n" +
		"  2. Give the old values, in the environment or in .env: " + PgSuperuserPasswordVariable +
		" and " + BootstrapSecretVariable(envName) + ". " +
		filepath.Join(filepath.Dir(stateFile), "docker-compose.qits.yml") + " may still hold them, as " +
		"POSTGRES_PASSWORD and QITS_IDP_SEED_CLIENT_SECRET. If this host had a target, also add the " +
		"line " + BootstrapLocalhostTargetIDKey + "=<its id> to the state file.\n" +
		"  3. Run `unwrap --with-data-volumes`, then bootstrap again. This deletes the platform's " +
		"data, the volume " + volume + " included."
}
