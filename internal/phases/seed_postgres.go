package phases

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-integrations-golib/docker"
)

// --- postgres -----------------------------------------------------------------------------------

// The Go workspaces service's databases (qits-3354): the deployer's derivation from its
// application, qits-workspaces-goservice, and the eventstream name its deployments.yml declares. A
// test holds both to that file.
const (
	SeedWorkspacesDatabase            = "qits_workspaces_goservice"
	SeedWorkspacesEventstreamDatabase = "qits_workspaces_goservice_eventstream"
)

// SeedWorkspacesVolume is the Go workspaces service's volume (qits-3354): <application>-data from
// its `volumes: private:data:/data`, the volume the deployer hands its successor.
const SeedWorkspacesVolume = "qits-workspaces-goservice-data"

// The Go registry's databases (qits-3560): the deployer's derivation from its application,
// qits-artifacts-goservice, and the eventstream name its deployments.yml declares. A test holds
// both to that file. Nothing of the Java registry's database is used.
const (
	SeedArtifactsDatabase            = "qits_artifacts_goservice"
	SeedArtifactsEventstreamDatabase = "qits_artifacts_goservice_eventstream"
)

// SeedArtifactsVolume is the Go registry's volume (qits-3560): <application>-data from its
// `volumes: private:data:/data`. The artifact bytes are files on it, so the seed registry and its
// deployed successor use the same one.
const SeedArtifactsVolume = "qits-artifacts-goservice-data"

// SeedEventsDatabase is the Go event bus's database (qits-3707): the deployer's derivation from
// its application, qits-events-goservice. Nothing of the retired Java service's database is
// reused.
const SeedEventsDatabase = "qits_events_goservice"

// The Go certificates service's two databases (qits-3708): the deployer's derivation from
// qits-certificates-goservice.
const (
	SeedCertificatesDatabase            = "qits_certificates_goservice"
	SeedCertificatesEventstreamDatabase = "qits_certificates_goservice_eventstream"
)

// The Go projects service's two databases (qits-3398): the deployer's derivation from
// qits-projects-goservice, as its deployments.yml names them. Nothing of the Java service's three
// (qits_projects, qits_epics, qits_projects_eventstream) is reused.
const (
	SeedProjectsDatabase            = "qits_projects_goservice"
	SeedProjectsEventstreamDatabase = "qits_projects_goservice_eventstream"
)

// The Go deployments service's two databases (qits-4273, qits-4281): it kept the deployer's
// qits_deployments database and added its own eventstream outbox
// (qits_deployments_go_eventstream), as its deployments.yml declares.
const (
	SeedDeploymentsDatabase            = "qits_deployments"
	SeedDeploymentsEventstreamDatabase = "qits_deployments_go_eventstream"
)

// The Go idp's two databases (qits-4785): the deployer's derivation from qits-idp-goservice, as
// its deployments.yml names them. Nothing of the Java service's two (qits_platform_idp,
// qits_idp_eventstream) is reused.
const (
	SeedIdpDatabase            = "qits_idp_goservice"
	SeedIdpEventstreamDatabase = "qits_idp_goservice_eventstream"
)

// nodes-control's two databases (qits-5767): the deployer's derivation from nodes-control, as its
// deployments.yml names them. SeedNodesControlDatabaseBefore is what the first releases with it called the
// one (qits-5902), and the deployer refuses to deploy over that name: seed-postgres renames it.
const (
	SeedNodesControlDatabase            = "qits_nodes_control"
	SeedNodesControlDatabaseBefore      = "nodes_control"
	SeedNodesControlEventstreamDatabase = "qits_nodes_control_eventstream"
)

// SeedSeedDatabases is every database seedPostgres creates, in the order it creates them.
//
// IT IS HERE SO A TEST CAN HOLD IT AGAINST THE GENERATED SEED STACK. A seed container is handed its
// credential by the file that starts it, and a database nobody created is not a misconfiguration a
// person sees — it is a container that dies at Flyway's first connect, tens of phases into a boot.
// So the list is declared once and checked against every QITS_RESOURCE_*_URL the seed spells.
var SeedSeedDatabases = []string{
	SeedDeploymentsDatabase, SeedDeploymentsEventstreamDatabase,
	SeedIdpDatabase, SeedIdpEventstreamDatabase, SeedEventsDatabase,
	// The Go registry's two (qits-3560), as its deployments.yml names them.
	SeedArtifactsDatabase, SeedArtifactsEventstreamDatabase,
	// The Go git host's two, as its deployments.yml names them today; the seed reads the names
	// from that file (githostDeclaration), so this line is the test's copy (qits-3155).
	"qits_githost_goservice", "qits_githost_goservice_eventstream",
	SeedProjectsDatabase, SeedProjectsEventstreamDatabase,
	SeedCertificatesDatabase, SeedCertificatesEventstreamDatabase,
	"qits_system", "qits_system_eventstream",
	// The Go workspaces service's two (qits-3354), as its deployments.yml names them: nothing of
	// the Java service's databases is reused.
	SeedWorkspacesDatabase, SeedWorkspacesEventstreamDatabase,
	// nodes-control's two (qits-5767). It is not in the stack: the phase nodes-control starts it.
	SeedNodesControlDatabase, SeedNodesControlEventstreamDatabase,
}

// seedPgCredential is one of the passwords seedPostgres resolves: the key it is recorded under,
// the property that gives it, the run-state field it fills, and — for an application role — the
// database whose deployer registry row is the authority once the application has been deployed
// (registry: "" for the superuser and the deployer's own two, whose values stay the recorded
// ones). The Java spelled the eighteen out one statement each; the order here is theirs.
type seedPgCredential struct {
	key       string
	configKey string
	field     *string
	registry  func(githost platform.GithostDeclaration) string
}

func (s *seedPhases) seedPgCredentials() []seedPgCredential {
	st := s.boot.State
	db := func(name string) func(platform.GithostDeclaration) string {
		return func(platform.GithostDeclaration) string { return name }
	}
	return []seedPgCredential{
		{platform.PgSuperuserPasswordKey, platform.PgSuperuserPasswordProperty, &st.PgSuperuserPassword, nil},
		{"PG_DEPLOYMENTS_PASSWORD", "qits.pg.deployments-password", &st.PgDeploymentsPassword, nil},
		{"PG_DEPLOYMENTS_EVENTSTREAM_PASSWORD", "qits.pg.deployments-eventstream-password",
			&st.PgDeploymentsEventstreamPassword, nil},
		{"PG_PLATFORM_IDP_PASSWORD", "qits.pg.platform-idp-password", &st.PgPlatformIdpPassword, db(SeedIdpDatabase)},
		{"PG_PLATFORM_IDP_EVENTSTREAM_PASSWORD", "qits.pg.platform-idp-eventstream-password",
			&st.PgPlatformIdpEventstreamPassword, db(SeedIdpEventstreamDatabase)},
		{"PG_EVENTS_PASSWORD", "qits.pg.events-password", &st.PgEventsPassword, db(SeedEventsDatabase)},
		{"PG_ARTIFACTS_PASSWORD", "qits.pg.artifacts-password", &st.PgArtifactsPassword, db(SeedArtifactsDatabase)},
		{"PG_ARTIFACTS_EVENTSTREAM_PASSWORD", "qits.pg.artifacts-eventstream-password",
			&st.PgArtifactsEventstreamPassword, db(SeedArtifactsEventstreamDatabase)},
		{"PG_GITHOST_PASSWORD", "qits.pg.githost-password", &st.PgGithostPassword,
			func(g platform.GithostDeclaration) string { return g.Database }},
		{"PG_GITHOST_EVENTSTREAM_PASSWORD", "qits.pg.githost-eventstream-password", &st.PgGithostEventstreamPassword,
			func(g platform.GithostDeclaration) string { return g.EventstreamDatabase }},
		{"PG_PROJECTS_PASSWORD", "qits.pg.projects-password", &st.PgProjectsPassword, db(SeedProjectsDatabase)},
		{"PG_PROJECTS_EVENTSTREAM_PASSWORD", "qits.pg.projects-eventstream-password",
			&st.PgProjectsEventstreamPassword, db(SeedProjectsEventstreamDatabase)},
		{"PG_CERTIFICATES_PASSWORD", "qits.pg.certificates-password", &st.PgCertificatesPassword,
			db(SeedCertificatesDatabase)},
		{"PG_CERTIFICATES_EVENTSTREAM_PASSWORD", "qits.pg.certificates-eventstream-password",
			&st.PgCertificatesEventstreamPassword, db(SeedCertificatesEventstreamDatabase)},
		{"PG_SYSTEM_PASSWORD", "qits.pg.system-password", &st.PgSystemPassword, db("qits_system")},
		{"PG_SYSTEM_EVENTSTREAM_PASSWORD", "qits.pg.system-eventstream-password", &st.PgSystemEventstreamPassword,
			db("qits_system_eventstream")},
		{"PG_WORKSPACES_PASSWORD", "qits.pg.workspaces-password", &st.PgWorkspacesPassword,
			db(SeedWorkspacesDatabase)},
		{"PG_WORKSPACES_EVENTSTREAM_PASSWORD", "qits.pg.workspaces-eventstream-password",
			&st.PgWorkspacesEventstreamPassword, db(SeedWorkspacesEventstreamDatabase)},
		{"PG_NODES_CONTROL_PASSWORD", "qits.pg.nodes-control-password", &st.PgNodesControlPassword,
			db(SeedNodesControlDatabase)},
		{"PG_NODES_CONTROL_EVENTSTREAM_PASSWORD", "qits.pg.nodes-control-eventstream-password",
			&st.PgNodesControlEventstreamPassword, db(SeedNodesControlEventstreamDatabase)},
	}
}

// seedPostgres is the platform's postgres, running with a password of this bootstrap's choosing
// from its very first boot, and every database a seed container boots against.
//
// BEFORE THE FIRST CONTAINER THAT REFUSES TO BOOT WITHOUT A DATABASE, WHICHEVER ONE THAT IS. That
// is the idp, which seed-idp brings up alone before the compose file is written. The build arm runs
// this among its image builds; on QITS_SKIP_BUILD there is no image build, and it runs where it
// always did — the passwords it resolves fill the stack file and the settings either way. That is
// why BootstrapPlan places it in each arm rather than once after both: one run, one placement, and
// the right one for each.
//
// THE IMAGE'S OWN POSTGRES_PASSWORD=qits-poc NEVER LIVES ON THIS PLATFORM. The value below is
// generated on the first boot and recorded, and initdb takes it instead.
//
// WHICH DATABASES ARE HERE, AND WHICH ARE DELIBERATELY NOT. This phase provisions what the SEED
// STACK needs: the deployer's own store AND ITS OUTBOX, and the stores of the core services that
// come up beside it — qits-platform-idp (its database and, since qits-1977, its outbox),
// qits-events, qits-artifacts, qits-platform-mirror, qits-githost (its database and its outbox),
// qits-projects (its own and its outbox, the Go service's since qits-3398). The outboxes are there
// because the eventstream library keeps its own Flyway lineage and cannot share a database with
// its host. qits-ci's pair was here until it left the seed (qits-4058), and the container
// orchestrator's until it retired (qits-4264). Every one of them runs Flyway at boot against a
// database that has to exist already, and at that point in a bootstrap no deployer exists to make
// one. qits-workspaces joined on 2026-10-30 (qits-889) with a pair, on the same terms; so did
// qits-configuration, until its retirement (qits-1396) took it out of the seed again. Everything
// else — observability, stt and the rest — is pipeline-deployed only, so the deployer creates
// their roles and databases during their own deployments from the resources: line in each
// repository's deployments.yml. Adding them here would put a second authority on a credential that
// has exactly one.
func (s *seedPhases) seedPostgres() engine.Phase {
	return engine.Phase{ID: "seed-postgres", Title: "start postgres and provision the seed's databases",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			state := platform.NewBootstrapState(filepath.Join(b.State.WrapperDir, platform.BootstrapStateFileName))
			if err := state.Read(); err != nil {
				return err
			}
			credentials := s.seedPgCredentials()
			values := make([]string, len(credentials))
			origins := make([]string, len(credentials))
			for i, credential := range credentials {
				value, origin, err := seedPgPassword(pc, b.Config, state, credential.key, credential.configKey)
				if err != nil {
					return err
				}
				values[i], origins[i] = value, origin
			}
			for i, credential := range credentials {
				*credential.field = values[i]
			}
			superuser := values[0]

			// THE SUPERUSER'S PASSWORD IS RECORDED BEFORE THE SERVER IS STARTED, and the order is the
			// whole point. POSTGRES_PASSWORD applies at initdb only: once the data volume holds a
			// cluster, the value in the container's env is ignored and the password inside the
			// cluster is the only one that works. A run that started the server and then died before
			// writing this file would leave a database nothing on this machine can open.
			//
			// One exception: a given password that differs from the recorded one waits until postgres
			// has accepted it. The recorded one may be the only good copy, and the given one a typo.
			//
			// A role's password that this run made is the other way round: it is recorded once its
			// role has it (qits-5130). Recorded now, it would read as "kept" on the next run, and a
			// role that never got it would be left refusing it. A run that dies in between loses
			// nothing: the next one makes a new password and sets that.
			recordedSuperuser, superuserKept := state.Value(platform.PgSuperuserPasswordKey)
			superuserWaits := superuserKept && recordedSuperuser != superuser
			for i, credential := range credentials {
				if (i == 0 && superuserWaits) || (i > 0 && origins[i] == seedPgGenerated) {
					continue
				}
				state.Put(credential.key, values[i])
			}
			if err := state.Write(); err != nil {
				return err
			}
			if superuserWaits {
				pc.Log("  " + state.File() + " holds another superuser password, and keeps it until " +
					"postgres accepts the given one")
			} else {
				pc.Log("  superuser password recorded in " + state.File() + " before the server starts")
			}

			// The `network` phase already created both networks and put this run on them; the
			// calls stay so the phase says what it needs, and each is a no-op on an existing
			// network.
			if err := b.Docker.EnsureNetwork(ctx, Network, pc.Log); err != nil {
				return err
			}
			if err := b.Docker.EnsurePrivateNetwork(ctx, PrivateNetwork, pc.Log); err != nil {
				return err
			}
			// ONE SERVER (qits-4323): the private one on qits-private, which every application
			// keeps its data on. There is no public server any more.
			pg, err := s.startSeedPostgres(ctx, pc, model.PrivatePostgres, PrivateNetwork, superuser)
			if err != nil {
				return err
			}

			// Always waited for, whoever is behind it: the statements below need a server, and a
			// first boot spends its first seconds in initdb rather than listening.
			//
			// The WIRE ALIAS on 5432, which is the only address this server has: nothing publishes
			// it any more. It is also the address that survives the deployer's own cutover of the
			// server, because the alias is what the successor answers to. It resolves on
			// qits-private, which this run joined in `network`.
			url := "jdbc:postgresql://" + pg + ":5432/postgres"
			if err := s.awaitPostgres(ctx, pc, url, superuser, origins[0], state.File()); err != nil {
				return err
			}
			pc.Log("  postgres answering on " + pg + ":5432")
			if superuserWaits {
				state.Put(platform.PgSuperuserPasswordKey, superuser)
				if err := state.Write(); err != nil {
					return err
				}
				pc.Log("  given superuser password accepted, and recorded in " + state.File())
			}

			// All on the one server.
			admin, err := b.connectPostgres(ctx, url, "postgres", superuser)
			if err != nil {
				return err
			}
			defer admin.Close(context.WithoutCancel(ctx))
			// Before anything asks for the roles by name, and before an empty database gets the new one.
			renamed, err := platform.PgRenameDatabase(ctx, admin, func(ask func(platform.PgSession) error) error {
				return b.askPostgres(ctx, SeedDeploymentsDatabase, ask)
			}, model.Application(model.NodesControl), SeedNodesControlDatabaseBefore, SeedNodesControlDatabase)
			if err != nil {
				return fmt.Errorf("giving nodes-control's database the name %s failed: %w", SeedNodesControlDatabase, err)
			}
			if renamed {
				pc.Log("  database " + SeedNodesControlDatabaseBefore + ": renamed to " + SeedNodesControlDatabase +
					", with its data and password. A nodes-control that runs is told in the phase nodes-control")
			}

			// The Go git host's two databases are named by its own deployments.yml (qits-3155).
			githostStorage, err := s.githostDeclaration()
			if err != nil {
				return err
			}

			// A SURVIVING cluster's application roles are not on the recorded passwords any more:
			// from an application's first deploy on, the deployer's pd_resource registry is the
			// authority — its reconcile arm rotates each role to a fresh password and records what
			// it set, while this file's value is what the role was CREATED with. Measured on the
			// first volumes-kept re-bootstrap after rotation landed: the seed mirror died on
			// "password authentication failed" while the registry knew the working value all
			// along. So the seed containers are started with what the rows say, exactly the way
			// the deployer starts every successor. The deployer's own two roles stay on the
			// recorded values: its role is CONVERGED on them below, and its boot registration
			// rewrites their rows from the environment this phase hands it. Only when this run had
			// to make one of the two anew (qits-5130) does its row count: a deployer that runs
			// already keeps the password it holds.
			roles := make([]string, len(credentials))
			// generated is which roles' passwords this run made.
			generated := map[string]bool{}
			for i, credential := range credentials {
				if credential.registry != nil {
					roles[i] = credential.registry(githostStorage)
				} else if i > 0 {
					roles[i] = seedDeployerRoles[credential.key]
				}
				if i > 0 && origins[i] == seedPgGenerated {
					generated[credential.key] = true
				}
			}
			registry, unusable, err := s.registryPasswords(ctx, len(generated) > 0)
			if err != nil {
				return err
			}
			// unset is which of them no role has yet, because no row stands in their place.
			unset := map[string]bool{}
			for i, credential := range credentials {
				if i == 0 {
					continue
				}
				if recorded, ok := registry[roles[i]]; ok && (credential.registry != nil || generated[credential.key]) {
					values[i] = recorded
					continue
				}
				if !generated[credential.key] {
					continue
				}
				if credential.registry == nil && unusable[roles[i]] {
					return errors.New("the deployer's registry has a row for its own role " + roles[i] +
						", and the password in it is not 16-64 hex characters. A running deployer may use " +
						"it, so it was not changed. Give the password as " + credential.configKey)
				}
				unset[credential.key] = true
			}
			if len(registry) > 0 {
				for i, credential := range credentials {
					*credential.field = values[i]
					if i > 0 && !unset[credential.key] {
						state.Put(credential.key, values[i])
					}
				}
				if err := state.Write(); err != nil {
					return err
				}
				pc.Log("  " + strconv.Itoa(len(registry)) + " credentials read back from the deployer's " +
					"registry — the seed uses what the rows say")
			}
			password := func(key string) string {
				for i, credential := range credentials {
					if credential.key == key {
						return values[i]
					}
				}
				return ""
			}

			// Role, database and username are one name throughout, and every database is owned by
			// its own role and closed to public.
			provisions := []struct {
				name, key string
				converge  bool
			}{
				// The deployer's own identity, and the ONE role whose given or kept password
				// converges on every rerun: the deployer records the credential this CLI hands it,
				// so a role that drifted is repaired rather than left refusing connections.
				{SeedDeploymentsDatabase, "PG_DEPLOYMENTS_PASSWORD", true},
				// The deployer's OUTBOX, a second database with its own Flyway lineage. The Go
				// deployer (qits-4273, qits-4281) declares
				// `postgresql:eventstream:qits_deployments_go_eventstream`, so a RUNNING deployer
				// provisions this for its own successor — but the FIRST one comes up from the seed
				// compose file, before any deployer exists, and refuses to boot without it. Not
				// converged, like every other role below: the deployer's registry owns the password
				// from that first pipeline deployment on.
				{SeedDeploymentsEventstreamDatabase, "PG_DEPLOYMENTS_EVENTSTREAM_PASSWORD", false},
				// The core seed services. Created once and then left alone — from their first
				// pipeline deployment the deployer's resource registry owns these passwords, and it
				// rotates them when it has to. See platform.PgEnsureRoleIfMissing. The exception,
				// here and for the outbox above, is a password this run had to make anew for a role
				// the registry has no row for: seedConverges.
				{SeedIdpDatabase, "PG_PLATFORM_IDP_PASSWORD", false},
				// THE IDP'S OWN OUTBOX, since qits-1977: the idp joined the event bus and its
				// deployments.yml declares `resources: postgresql:db,
				// postgresql:eventstream:qits_idp_goservice_eventstream, idp:client`, the same pair
				// the deployer, the git host and qits-system already carry. Created once here,
				// never altered again — from the first pipeline deployment the deployer's registry
				// owns it.
				{SeedIdpEventstreamDatabase, "PG_PLATFORM_IDP_EVENTSTREAM_PASSWORD", false},
				// The BUS, on the same terms and for the same reason: it joined the seed on
				// 2026-08-10, so it boots from the compose file before any deployer could have
				// created it a database, and its datasource is an expression over the triple with
				// no fallback URL — unset, it dies at Flyway's first connect.
				//
				// WHY HANDING THIS CREDENTIAL OVER IS SAFE, checked in the deployer rather than
				// assumed (PgResourceProvisioner.ensureRole): on the first pipeline deployment of
				// an application the role EXISTS and the deployer's pd_resource registry has no
				// row for it, and that pair is its reconcile arm — it rotates the role to a fresh
				// password, records it, and starts the successor with what it recorded. The seed
				// container is stopped by the same cutover, so nothing is left holding the old
				// value. Every redeploy after that finds a row and touches nothing. This is exactly
				// what the idp already goes through; the CLI only opens the door and never alters
				// the role once that row is there.
				{SeedEventsDatabase, "PG_EVENTS_PASSWORD", false},
				// THE BYTE PLANE'S THREE SERVICES, FOUR DATABASES, on the same terms as everything
				// above: every one of these containers boots before any deployer exists, and each
				// dies at Flyway's first connect without its database.
				//
				// The mirror and the hosted store come up with the seed stack, and store-seed fills
				// the store straight after it is healthy. The git host takes two, because the
				// eventstream library keeps its outbox in a lineage of its own and a push that
				// publishes no event is a push no consumer ever learns about.
				//
				// CREATE-IF-MISSING, NEVER ALTER A ROLE THE REGISTRY OWNS. That is the `false` arm
				// every line below is on, and the registry's is the newest to need it said: from the
				// first pipeline deploy of the registry on, its `resources:` line runs and the
				// deployer's pd_resource row is the AUTHORITY on this password. A rerun of this CLI
				// that ALTERed the role would rotate a credential the registry owns and lock out the running deployment.
				// Nothing is repaired here either: a mismatch self-heals on the next registry
				// deploy, where the deployer's reconcile arm rotates the role and records what it
				// set. The CLI opens the door once and does not touch it after that.
				//
				// The Go registry's two since qits-3560: its metadata and its eventstream library's
				// own lineage. Nothing of the Java registry's database is reused.
				{SeedArtifactsDatabase, "PG_ARTIFACTS_PASSWORD", false},
				{SeedArtifactsEventstreamDatabase, "PG_ARTIFACTS_EVENTSTREAM_PASSWORD", false},
				{githostStorage.Database, "PG_GITHOST_PASSWORD", false},
				{githostStorage.EventstreamDatabase, "PG_GITHOST_EVENTSTREAM_PASSWORD", false},
				// THE PROJECTS, a seed service since 2026-08-21: the qits project every repository
				// is registered under is created in it before the first push. The Go service
				// (qits-3398) has two Flyway lineages, its own store and the eventstream outbox,
				// and its deployments.yml declares both (`postgresql:db,
				// postgresql:eventstream:qits_projects_goservice_eventstream`).
				{SeedProjectsDatabase, "PG_PROJECTS_PASSWORD", false},
				{SeedProjectsEventstreamDatabase, "PG_PROJECTS_EVENTSTREAM_PASSWORD", false},
				{SeedCertificatesDatabase, "PG_CERTIFICATES_PASSWORD", false},
				{SeedCertificatesEventstreamDatabase, "PG_CERTIFICATES_EVENTSTREAM_PASSWORD", false},
				// THE TARGETS' STORE AND ITS OUTBOX, in the seed since qits-1547: every CI run is a
				// lease on a qits-system target now, so qits-system boots from the seed stack
				// before the first release replay and refuses to boot without either. The names are
				// the ones its deployments.yml spells, `resources: postgresql:db:qits_system,
				// postgresql:eventstream:qits_system_eventstream`, so the rows it registers on the
				// first pipeline deployment are the rows this creates.
				{"qits_system", "PG_SYSTEM_PASSWORD", false},
				{"qits_system_eventstream", "PG_SYSTEM_EVENTSTREAM_PASSWORD", false},
				// THE SERVICE PHASE 1 GAINED IN qits-889, on the same terms: it boots from the seed
				// stack before any deployer exists, and declares a domain store and the eventstream
				// outbox (`postgresql:db, postgresql:eventstream:<app>_eventstream`) — so the rows
				// the deployer registers at its first deployment are the rows this creates. The Go
				// service's since qits-3354, under its own names.
				{SeedWorkspacesDatabase, "PG_WORKSPACES_PASSWORD", false},
				{SeedWorkspacesEventstreamDatabase, "PG_WORKSPACES_EVENTSTREAM_PASSWORD", false},
				// NODES-CONTROL'S TWO (qits-5767): every deployment goes through it, so it runs
				// before the first one, its own.
				{SeedNodesControlDatabase, "PG_NODES_CONTROL_PASSWORD", false},
				{SeedNodesControlEventstreamDatabase, "PG_NODES_CONTROL_EVENTSTREAM_PASSWORD", false},
			}
			for _, p := range provisions {
				if err := seedProvision(ctx, pc, admin, p.name, password(p.key),
					seedConverges(p.converge, generated[p.key], registry[p.name] != "" || unusable[p.name])); err != nil {
					return err
				}
			}
			// Every role has its password now, so every one is recorded. Not the one of a role that was
			// left alone because its row cannot be read: nobody logs in with that.
			for i, credential := range credentials {
				if !(unset[credential.key] && unusable[roles[i]]) {
					state.Put(credential.key, values[i])
				}
			}
			if err := state.Write(); err != nil {
				return err
			}
			pc.Log("  passwords recorded in " + state.File() + ", now that the roles have them")
			pc.Note(strconv.Itoa(len(SeedSeedDatabases)) + " databases ready on " + pg)
			return nil
		}}
}

// startSeedPostgres is one seed postgres server, hand-started unless something already serves its
// alias, and its alias returned. seed-stack hands the container over to the stack's service of the
// same name, from the same volume.
//
// WHOEVER ALREADY SERVES, SERVES — the same posture as the seed artifacts store. A deployed
// postgres, or the seed stack's own service, answers the same alias from this very volume, and a
// second server on it is two writers on one cluster.
//
// THE VOLUME IS THE DEPLOYER'S DERIVATION, <application>-data: qits-database-oci declares
// private:data, so qits-oci-postgresql-private-data. The server the deployer starts later opens
// the cluster this one initialised.
//
// THE SAME SUPERUSER: the deployer starts the server with its own admin password, which the seed
// sets to this value (qits-2175).
func (s *seedPhases) startSeedPostgres(ctx context.Context, pc engine.PhaseContext, server, network,
	superuser string) (string, error) {
	b := s.boot
	env := b.Config.EnvName
	volume := model.DataVolume(server)
	b.Docker.EnsureVolume(ctx, volume, pc.Log)
	alias := model.WireAlias(server, env)
	// A container is asked by PdContainerOf rather than by prefix alone (qits-3210).
	var running []string
	for _, name := range b.Docker.RunningNames(ctx) {
		if !strings.HasPrefix(name, "qits-pd-") || model.PdContainerOf(server, env, name) {
			running = append(running, name)
		}
	}
	if serving, ok := seedAlreadyServing(alias, model.PdNamePrefix(server, env), running,
		b.Docker.ServiceNames(ctx)); ok {
		pc.Log("  " + serving + " already serves " + alias + " from the same volume — no seed server to start")
		return alias, nil
	}
	b.Docker.RemoveContainer(ctx, alias, nil)
	argv, err := platform.DockerHostRunArgv(docker.HostRunDetachedSpec(alias, "qits/oci-postgresql:latest").
		// ONE network: qits-private (owner ruling 2026-11-13: no private server on qits-net).
		// NO PUBLISHED PORT. Every consumer dials the alias on 5432 over its network, this CLI
		// included — it runs in a container on both.
		Network(network).
		// /var/lib/postgresql, NOT /var/lib/postgresql/data: postgres 18 keeps PGDATA at
		// /var/lib/postgresql/18/docker, so the pre-18 path mounts the volume BESIDE the cluster —
		// every byte then goes into the container layer and is lost on the next recreate.
		Volume(volume+":/var/lib/postgresql").
		Env("POSTGRES_PASSWORD", superuser).
		Build())
	if err != nil {
		return "", err
	}
	if err := Must(b.Docker.Run(ctx, proc.CmdOf(argv).Mask(superuser), pc.Log),
		"the seed "+alias+" did not start"); err != nil {
		return "", err
	}
	return alias, nil
}

// awaitPostgres waits for the server, and says the ways out when it refuses the superuser's
// password (qits-5130). That is a cluster from before this state file: a wrong given value, or a
// file an earlier run wrote a new password into.
func (s *seedPhases) awaitPostgres(ctx context.Context, pc engine.PhaseContext, url, superuser, origin,
	stateFile string) error {
	c := s.boot.Config
	err := s.boot.awaitPostgres(ctx, url, "postgres", superuser, c.HealthTimeout, pc)
	if !platform.PgPasswordRefused(err) {
		return err
	}
	volume := model.DataVolume(model.PrivatePostgres)
	return fmt.Errorf("postgres refused the superuser password of this run (%s): %w\n"+
		"The volume %s holds databases that were made with another password. A password given as %s "+
		"counts before the one in the state file. %s", origin, err, volume,
		platform.PgSuperuserPasswordVariable, platform.LostStateWaysOut(stateFile, c.EnvName, volume))
}

// registryPasswords is what the deployer's registry says the roles log in with, and the roles whose
// row holds a password this program may not use.
//
// strict is a run that made passwords anew, and would set one on every role the registry does not
// name (qits-5130). A failed read is an error then: taken for "no row" it would lock a running
// application out of its database. An ordinary rerun sets none, so it reads what it can.
func (s *seedPhases) registryPasswords(ctx context.Context, strict bool) (usable map[string]string,
	unusable map[string]bool, err error) {
	b := s.boot
	if !strict {
		registry, err := b.connectPostgres(ctx, b.postgresURL(SeedDeploymentsDatabase), "postgres",
			b.State.PgSuperuserPassword)
		if err != nil {
			return nil, nil, nil
		}
		defer registry.Close(context.WithoutCancel(ctx))
		return platform.PgRecordedPasswords(ctx, registry), nil, nil
	}
	if err := b.askPostgres(ctx, SeedDeploymentsDatabase, func(registry platform.PgSession) (err error) {
		usable, unusable, err = platform.PgRegisteredPasswords(ctx, registry)
		return err
	}); err != nil {
		return nil, nil, fmt.Errorf("which roles the deployer's registry owns could not be read: %w. No "+
			"role was changed", err)
	}
	return usable, unusable, nil
}

// seedDeployerRoles is the deployer's own two roles, by the key of their password. The deployer
// records both in its registry when it starts, under these names (BootRegister).
var seedDeployerRoles = map[string]string{
	"PG_DEPLOYMENTS_PASSWORD":             SeedDeploymentsDatabase,
	"PG_DEPLOYMENTS_EVENTSTREAM_PASSWORD": SeedDeploymentsEventstreamDatabase,
}

// seedConverges is whether a role that exists already is given this run's password. always is the
// deployer's own main role. generated is a password this run had to make (qits-5130): nobody knows
// the one the role has, so the new one is set, unless the registry has a row for the role. A row
// means a deployed application logs in with it, and a new password would take its database away.
func seedConverges(always, generated, inRegistry bool) bool {
	if generated {
		return !inRegistry
	}
	return always
}

// seedProvision is one role and its database, logged by name. Which arm the role gets is the
// caller's call.
func seedProvision(ctx context.Context, pc engine.PhaseContext, admin platform.PgSession, name, password string,
	converge bool) error {
	var role string
	var err error
	if converge {
		role, err = platform.PgEnsureRole(ctx, admin, name, password)
	} else {
		role, err = platform.PgEnsureRoleIfMissing(ctx, admin, name, password)
	}
	if err != nil {
		return err
	}
	pc.Log("  role " + name + ": " + role)
	database, err := platform.PgEnsureDatabase(ctx, admin, name, name)
	if err != nil {
		return err
	}
	pc.Log("  database " + name + ": " + database)
	return nil
}

// seedPgPassword is a postgres password, given > kept > generated, like every other credential
// this bootstrap resolves. Given is ConfigProvider.getConfig().getOptionalValue(configKey): the
// .env file or the environment (config.BootstrapConfig.Lookup). The ORIGIN reaches the screen; the value never does.
//
// A given one has to be hex too. It is assembled into DDL, which cannot be parametrized, so the
// charset is checked here — where the failure can name the key that was set — rather than three
// statements later.
//
// It answers the origin too: seedPgGenerated is a password no role that already exists can have.
func seedPgPassword(pc engine.PhaseContext, c config.BootstrapConfig, state *platform.BootstrapState,
	key, configKey string) (value, origin string, err error) {
	if given, ok := c.Lookup(configKey); ok {
		value, origin = given, "given ("+configKey+")"
	} else if kept, ok := state.Value(key); ok {
		value, origin = kept, "kept"
	} else {
		generated, err := seedRandomSecret()
		if err != nil {
			return "", "", err
		}
		value, origin = generated, seedPgGenerated
	}
	if !platform.PgIsPassword(value) {
		return "", "", errors.New(key + " is not 16-64 hex characters. It is assembled into SQL that cannot be " +
			"parametrized, so nothing else is accepted — change " + configKey + " or the recorded value in " +
			platform.BootstrapStateFileName)
	}
	pc.Log(fmt.Sprintf("  %-24s %s", key, origin))
	return value, origin, nil
}

// seedPgGenerated is the origin of a password made in this run.
const seedPgGenerated = "generated"
