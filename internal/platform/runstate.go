package platform

import (
	"path/filepath"
	"slices"
	"sort"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// RunState is what one run learns as it goes and later phases need. Make one with NewRunState:
// the maps are filled in place. Java: platform.RunState.
type RunState struct {
	// WrapperDir is the wrapper repository: the source checkouts, the compose file, the recorded
	// state.
	WrapperDir string
	// modules is its .gitmodules, read on demand — see WrapperModules.
	modules     estate.GitModules
	modulesRead bool
	modulesFrom string
	// SrcDir is where sources are cloned to.
	SrcDir string
	// ComposeFile is the generated seed compose file.
	ComposeFile string
	// DockerGID is the docker socket's group id, which the deployer and qits-system join.
	DockerGID string
	// Swarm is the daemon's swarm as preflight left it — active, or `active (initialised by this
	// run)`. Recorded because "this bootstrap made the machine a swarm manager" is a change to the
	// host, and a run that made one has to say so.
	Swarm string
	// BootstrapClientID and BootstrapSecret are THE ONE CREDENTIAL THIS PROGRAM HOLDS OF ITS OWN,
	// resolved by idp-bootstrap-client: given, kept or generated. It is what the run authenticates
	// to qits-idp with to create every other seed client, and what every machine token of this run
	// is minted with.
	BootstrapClientID string
	BootstrapSecret   string
	// ServiceClientSecrets is WHAT THE idp-clients PHASE RESOLVED FOR EACH SEED SERVICE, keyed by
	// the APPLICATION name (qits-projects, …) because that is what qits-deployments' pd_resource
	// registry is keyed by and what the generated files read.
	//
	// Never logged and never written to .qits-bootstrap.env. These secrets belong to the registry:
	// the row is written the moment the idp issues one, and a rerun reads them back from there
	// rather than from anything this run remembered.
	ServiceClientSecrets map[string]string
	// Certificate is WHICH CERTIFICATE THE EDGE IS SERVING WHEN THIS RUN ENDS: staging,
	// production, or "" for the self-signed placeholder.
	//
	// Set by the edge-acme phase, and "" is the honest answer in two different situations —
	// issuance was off, or the order failed — which is why the closing report reads the MODE
	// beside it rather than this word alone.
	Certificate string
	// PgSuperuserPassword is postgres' superuser password: given, kept or generated. It applies at
	// initdb only, so the recorded value is the only way into a cluster that already exists.
	PgSuperuserPassword string
	// PgDeploymentsPassword is the password of the deployer's own role, converged on every rerun.
	PgDeploymentsPassword string
	// PgDeploymentsEventstreamPassword is the deployer's OUTBOX role, beside its own store above.
	// The deployer joined the event bus on 2026-08-10, and the eventstream library keeps its outbox
	// in a second database with its own Flyway lineage — so the seed deployer needs two
	// credentials, exactly as the seed git host does. Not converged: from the first pipeline
	// deployment the deployer's registry owns it.
	PgDeploymentsEventstreamPassword string
	// PgPlatformIdpPassword is one of the passwords of the CORE SEED SERVICES' databases: the
	// idp's and the bus's. qits-ci's two were here until it left the seed (qits-4058).
	//
	// These exist because their containers boot from the seed compose file, before any deployer
	// exists to provision anything — so the CLI creates the roles and the seed carries the
	// credentials. From the first pipeline deployment onwards the deployer's registry owns them,
	// which is why the CLI creates those roles and never alters them again.
	PgPlatformIdpPassword string
	// PgPlatformIdpEventstreamPassword is the idp's OUTBOX role, beside its own store above — it
	// joined the event bus for qits-1977 (`resources: postgresql:db,
	// postgresql:eventstream:qits_idp_goservice_eventstream, idp:client`), the same pair the
	// deployer, the git host and qits-system already carry.
	PgPlatformIdpEventstreamPassword string
	PgEventsPassword                 string
	// PgArtifactsPassword and its neighbours are the byte plane's three stores, on the same terms
	// as the ones above. Every one of them keeps a whole store — catalog rows and blob bytes both —
	// in one database; qits-githost takes a second for the eventstream outbox, because two Flyway
	// lineages cannot share one, which is the same pair the deployer carries.
	//
	// The registry's pair is the Go service's since qits-3560 (qits_artifacts_goservice and its
	// eventstream): its bytes are files on a volume, its database holds metadata. The recorded key
	// PG_ARTIFACTS_PASSWORD kept its name.
	PgArtifactsPassword               string
	PgArtifactsEventstreamPassword    string
	PgGithostPassword                 string
	PgGithostEventstreamPassword      string
	PgCertificatesPassword            string
	PgCertificatesEventstreamPassword string
	// PgSystemPassword and PgSystemEventstreamPassword are qits-system's pair, in the seed since
	// qits-1547: the targets store and its outbox.
	PgSystemPassword            string
	PgSystemEventstreamPassword string
	// PgWorkspacesPassword and PgWorkspacesEventstreamPassword are qits-workspaces' pair, in the
	// seed since qits-889: a domain store and the eventstream outbox, two Flyway lineages. Since
	// qits-3354 the Go service's (qits_workspaces_goservice and its eventstream); the recorded keys
	// kept their names.
	PgWorkspacesPassword            string
	PgWorkspacesEventstreamPassword string
	// PgNodesControlPassword and PgNodesControlEventstreamPassword are nodes-control's pair
	// (qits-5767): the phase nodes-control starts it before any deployment.
	PgNodesControlPassword            string
	PgNodesControlEventstreamPassword string
	// PgProjectsPassword and PgProjectsEventstreamPassword are QITS-PROJECTS' TWO: its domain store
	// and the eventstream outbox, two Flyway lineages. Since qits-3398 the Go service's
	// (qits_projects_goservice and its eventstream); the recorded keys kept their names. The Java
	// service's third, the epics store, is gone with it.
	//
	// They are here since the service joined the seed on 2026-08-21: its container boots from the
	// seed stack, before any deployer exists to provision anything.
	PgProjectsPassword            string
	PgProjectsEventstreamPassword string
	// RepositoryIDs is THE STORAGE ID THE GIT HOST KEYS EACH PLATFORM REPOSITORY BY, by repository
	// name — a minted UUID, see model.SeedStorageID. Filled at recorded-state from what
	// .qits-bootstrap.env already holds and then by the mint itself, so a rerun addresses the
	// bares it created rather than minting a second set.
	RepositoryIDs map[string]string
	// ProjectSlug is the qits project's SLUG, read from qits-projects once that service answers. It
	// is what this run names the project by everywhere: at the git host, in its API and in every
	// clone and push url (/git/<slug>/<repoName>), and at the deployer's manual door. "" on a run
	// that never read the listing, so it is read through Boot.ProjectSlug.
	ProjectSlug string
	// RepositoriesRegistered is WHETHER A NAME-ADDRESSED URL RESOLVES YET, which is the one fact
	// that decides how this run addresses the git host. It turns true when git-repos has put every
	// (storage id, name) pair under the qits project at the git host's registry — which that phase
	// does before it pushes anything. Only the lifecycle PUTs above it are id-addressed.
	RepositoriesRegistered bool
	// ProgressMovedTo is where the progress page moved to when registry-tls-handoff gave 443 to
	// the seed registry — http://<domain> — or "" when this run moved nothing. The closing report
	// says so.
	ProgressMovedTo string
	// BootstrapIngressEnvFile and BootstrapIngressExpiresAt are the bootstrap-only ingress's state
	// file and expiry; never persisted in state.
	BootstrapIngressEnvFile   string
	BootstrapIngressExpiresAt int64
	// TargetID is this host's target, when target-localhost declared or found one that is this
	// installation's — and "" when it stood aside, which is what tells the phases of nodes-control's
	// agent there is no node to join as and target-connected there is nothing of ours to wait for.
	TargetID string
	// TargetName is that target's name, for messages: every read finds it by its id.
	TargetName string
	// TargetContainer is that target's runner container, for the log a failed wait quotes and the
	// closing report.
	TargetContainer string
	// Summary is the closing report, printed after the display is handed back.
	Summary []string
}

// NewRunState is a run that has learnt nothing yet: the socket's group 0 until preflight reads
// it, and empty maps.
func NewRunState() *RunState {
	return &RunState{DockerGID: "0", ServiceClientSecrets: map[string]string{},
		RepositoryIDs: map[string]string{}}
}

// RepoDir is where one repository's sources are cloned to.
func (s *RunState) RepoDir(name string) string { return filepath.Join(s.SrcDir, model.Repo(name)) }

// WrapperModules is WHAT THE WRAPPER SAYS ABOUT ITSELF, RE-READ WHILE IT IS STILL CHANGING. The
// file is the authority on every repository's directory, and on a COLD start it does not exist
// until the wrapper phase has cloned one — so this is read again whenever the last read found
// nothing, and cached once it has an answer. Reading a small file twice costs nothing; caching
// "no wrapper yet" over a wrapper that has since arrived would cost the boot its sources.
func (s *RunState) WrapperModules() estate.GitModules {
	if !s.modulesRead || s.modules.IsEmpty() || s.WrapperDir != s.modulesFrom {
		s.modules = estate.GitModulesOf(s.WrapperDir)
		s.modulesRead = true
		s.modulesFrom = s.WrapperDir
	}
	return s.modules
}

// WrapperPath is where the wrapper puts one repository, relative to its root: what .gitmodules
// declares, else the archetype layout the name implies.
func (s *RunState) WrapperPath(name string) string {
	if path, ok := s.WrapperModules().Path(model.Repo(name)); ok {
		return path
	}
	return model.RepoPath(name)
}

// WrapperCheckout is the same, as a directory on this machine.
func (s *RunState) WrapperCheckout(name string) string {
	return filepath.Join(s.WrapperDir, s.WrapperPath(name))
}

// WrapperDeclares is whether the wrapper declares this repository as a submodule of its own.
func (s *RunState) WrapperDeclares(name string) bool {
	return s.WrapperModules().Declares(model.Repo(name))
}

// PlatformRepos is WHICH REPOSITORIES THE PLATFORM HAS, BEFORE ANYTHING IS DERIVED FROM THEM —
// model names, sorted by repository name the way the derivation's nodes are. The wrapper's own
// .gitmodules is the authority, less model.ReadOnlyRepos and archived (model.ArchivedPrefix) or
// retired repositories: those are never hosted. It is what sources clones and recorded-state reads
// storage ids for, both before the checkouts exist; everything after them reads the same set from
// the derivation (Estate.Repos). After them come the repositories of model.FurtherProjects. Empty
// until the wrapper is there.
func (s *RunState) PlatformRepos() []string {
	repositories := []string{}
	for _, repository := range s.WrapperModules().Repositories() {
		if !model.IsExcludedFromBuild(repository) {
			repositories = append(repositories, repository)
		}
	}
	sort.Strings(repositories)
	names := []string{}
	for _, repository := range repositories {
		if name, ok := model.NameOf(repository); ok {
			names = append(names, name)
		}
	}
	// Only once the wrapper is there, like the rest.
	if len(names) > 0 {
		for _, name := range model.FurtherRepositories() {
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	return names
}

// SourceRepos is PlatformRepos then the read-only ones: every repository sources clones. The
// superseded ones are among them only while the wrapper declares them.
func (s *RunState) SourceRepos() []string {
	repos := append(s.PlatformRepos(), model.ReadOnlyRepos...)
	for _, name := range model.SupersededRepos {
		if s.WrapperDeclares(name) {
			repos = append(repos, name)
		}
	}
	return repos
}

// WrapperInitialised is WHETHER THIS WRAPPER'S SUBMODULES ARE CHECKED OUT AT ALL, which is the line
// between the two things a missing directory can mean. A wrapper cloned without them — the cold
// start, and every rerun on that machine — has an empty directory at every gitlink and hides no
// local work, so the org URL is the right answer for all of them. A wrapper whose siblings ARE
// checked out is a half-initialised one, and a repository missing from it would otherwise deploy
// the org's last push in silence.
func (s *RunState) WrapperInitialised(isCheckout func(dir string) bool) bool {
	for _, name := range s.PlatformRepos() {
		if isCheckout(s.WrapperCheckout(name)) {
			return true
		}
	}
	return false
}
