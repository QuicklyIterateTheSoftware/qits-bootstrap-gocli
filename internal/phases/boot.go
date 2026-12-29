package phases

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/ingress"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// Network is the network every seed service and this run sit on.
const Network = "qits-net"

// PrivateNetwork is THE SECOND NETWORK THIS RUN JOINS, beside Network: the encrypted overlay
// every `exposure: private` application lives on (qits-2811). The deployer puts a private service
// there and nowhere else, so from the first seed deploy on, an alias like <env>-qits-idp answers
// only on this network — the network phase joins it so that every alias call of the run keeps
// resolving. See model.PrivateNetwork.
const PrivateNetwork = model.PrivateNetwork

// The public labels the routed clients are dialled at once the edge is ready —
// <label>.qits.<domain>. qits-artifacts is registry, the name a docker client understands
// (PlatformModel.EDGE_APPS); the others are their applications' own PlatformModel.browserLabel.
const (
	ReleaseLabel     = "release"
	MaintenanceLabel = "maintenance"
	DeploymentsLabel = "deployments"
	ProjectsLabel    = "projects"
	IdpLabel         = "idp"
	RegistryLabel    = "registry"
)

// PlatformAudience is THE ONE AUDIENCE THIS PROGRAM ASKS FOR.
//
// It used to ask for a peer's own wire alias per call — <env>-qits-githost for a push,
// <env>-qits-projects for the project listing — which meant the bootstrap's client had to be
// granted every audience on the platform and each grant had to be remembered by hand. It asks for
// qits-platform instead: the platform-wide audience the idp puts on every token it mints, and
// which a database service client holds beside its qits:system role, both fixed in idp code. It is
// what every guarded service on this platform validates, and the only name any of them does.
//
// One constant, so no call site spells it. A spelling nothing mints is a 401 with nothing in any
// log to say why.
const PlatformAudience = "qits-platform"

// How long a push may keep failing before the boot gives up on it, and how often it retries.
const (
	bootPushWindow = 90 * time.Second
	bootPushRetry  = 5 * time.Second
)

// How often a clone or a refresh is tried, and the pause between two tries.
const (
	bootFetchTries = 4
	bootFetchPause = 15 * time.Second
)

// bootZoneServers is what the zone's own name servers answer (qits-4838): platform.ZoneServers,
// behind the seam a test answers instead.
type bootZoneServers interface {
	Addresses(ctx context.Context, zone, name string) (map[string][]string, error)
}

// bootPostgres is one connection to a database of the platform's postgres.
type bootPostgres interface {
	platform.PgSession
	Close(ctx context.Context) error
}

// Boot is everything the phases share: the tools, the addresses and the run's own state.
// Java: phases.Boot.
//
// Make one with NewBoot; a test makes one with newBootWith, which takes the runner and the http
// it fakes. The lazily-read answers (Estate, PinnedVersions, SourceNames) and the token caches are
// safe for concurrent use: the event feed asks for StoreReadAuthorization from its own goroutine
// (qits-3273).
type Boot struct {
	Config config.BootstrapConfig
	Log    *proc.RunLog
	Runner proc.Runner
	Docker *platform.Docker
	Git    *platform.Git
	// Ingress is the bootstrap-only sidecar; it never enters the deployer's settings. It writes
	// IngressState — the Java BootstrapState's bootstrapIngressEnvFile and
	// bootstrapIngressExpiresAt, which the Go ingress package owns as a type of its own.
	Ingress      *ingress.Lifecycle
	IngressState *ingress.RunState
	State        *platform.RunState

	HTTP api.Requester
	// Addresses is WHERE EVERY PLATFORM API CALL BELOW IS DIALLED: the service's alias until
	// names-ready has proved its public name, https://<label>.qits.<domain> from then on, latched
	// for the rest of the run — but only for a PUBLIC application (model.PublicLabel). A private
	// one stays on its alias for the whole run, resolved over PrivateNetwork. One resolver, so no
	// phase decides it for itself.
	Addresses *api.EdgeAddresses
	Artifacts *api.ArtifactsAPI
	// Githost is the git host, a service of its own since the byte-plane split.
	Githost *api.GitHostAPI
	// Release is qits-release: the train opens one release request per repository (qits-4061).
	Release *api.ReleaseAPI
	// Maintenance is qits-maintenance: what a consumer's request waits on before it opens.
	Maintenance *api.MaintenanceAPI
	// System is qits-system's targets doors, for this host's target.
	System *api.SystemAPI
	Pd     *api.PdAPI
	// Nodes is nodes-control, on its alias: private, like the deployer that dials it there
	// (qits-5767).
	Nodes *api.NodesAPI
	// Certificates is qits-certificates, on its alias: whether the real certificate is held
	// (qits-4836).
	Certificates *api.CertificatesAPI
	Idp          *api.IdpAPI
	// Projects is the projects: where this run reads the qits project's slug.
	Projects *api.ProjectsAPI

	// estateCheckouts is the checkouts the estate is derived from, at a ref; a test hands in a
	// fixture instead (deriveEstateFrom).
	estateCheckouts func(ctx context.Context, ref string) (estate.Checkouts, error)
	// resolvConf is the resolv.conf text the resolver edge's upstreams are read from (qits-2811):
	// this container's own, whose `# ExtServers:` line names the host's real upstreams — the right
	// ones for a container started on this host. A test hands in its own text.
	resolvConf func() (string, error)
	// zoneServers is what the zone's own name servers answer (qits-4838). A test hands in its own.
	zoneServers bootZoneServers
	// recordTTL is how long a resolver keeps the old address of a changed record. A test hands in
	// less.
	recordTTL time.Duration
	// probeImage is the image names-ready's private probes run in (qits-2811): the payload image
	// this run is executing from, the one image the boot holds for certain — see api.ProbeMain.
	// "" outside a container. A test hands in a name.
	probeImage func(ctx context.Context) string
	// hostMemory is this host's memory, which decides what its target offers (qits-4827). A test
	// hands in its own.
	hostMemory func() int64
	// connectPostgres opens a database with the superuser's password. A test hands in its own.
	connectPostgres func(ctx context.Context, jdbcURL, user, password string) (bootPostgres, error)
	// awaitPostgres waits until postgres answers: platform.PgAwaitReady. A test hands in its own.
	awaitPostgres func(ctx context.Context, jdbcURL, user, password string, timeout time.Duration,
		pc engine.PhaseContext) error

	mu sync.Mutex
	// pinned is the pin closure, read once — see PinnedVersions.
	pinned      *platform.PinnedVersions
	estate      *estate.Estate
	sourceNames *platform.SourceNames

	tokenMu sync.Mutex
	// platformTokenValue is the token behind BootstrapToken and GithostToken, and its expiry.
	platformTokenValue  string
	platformTokenExpiry time.Time
	// storeReadToken is the token behind StoreReadAuthorization, and when it stops being one.
	storeReadToken  string
	storeReadExpiry time.Time

	publishMu sync.Mutex
	// publishCredential is the publishing identity, made on first use and handed back by
	// ReleasePublishCredential. A test sets it directly — the seam the hand-back is proved
	// through, since commissioning one takes a running idp.
	publishCredential *api.BootstrapPublishCredential
}

// NewBoot is the run as the running program builds it: the real process runner over log, and the
// real http.
func NewBoot(cfg config.BootstrapConfig, log *proc.RunLog) *Boot {
	return newBootWith(cfg, log, proc.NewProcessRunner(log), api.NewHTTP())
}

// newBootWith is the same run with the process runner and the http given rather than made — the
// seam a test drives the docker-shelling phases through, so what they put on a command line is
// provable without a daemon. A phase that asks the platform a question and then shells docker on
// the answer is only provable with both in a test's hands. Everything else is built exactly as the
// running program builds it.
func newBootWith(cfg config.BootstrapConfig, log *proc.RunLog, runner proc.Runner, http api.Requester) *Boot {
	b := &Boot{
		Config:       cfg,
		Log:          log,
		Runner:       runner,
		HTTP:         http,
		State:        platform.NewRunState(),
		IngressState: &ingress.RunState{},
		resolvConf:   platform.PrivateEdgeOwnResolvConf,
		zoneServers:  platform.ZoneServers{ResolvConf: platform.PrivateEdgeOwnResolvConf},
		recordTTL:    api.HetznerTTL * time.Second,
		hostMemory:   platform.HostMemoryBytes,
		connectPostgres: func(ctx context.Context, jdbcURL, user, password string) (bootPostgres, error) {
			conn, err := platform.PgConnect(ctx, jdbcURL, user, password)
			if err != nil {
				return nil, err
			}
			return conn, nil
		},
		awaitPostgres: platform.PgAwaitReady,
	}
	b.estateCheckouts = b.checkoutsAt
	// The buildctl client is a container, so a build's scratch directories have to sit where the
	// HOST daemon can bind-mount them by the same name. The sources directory is mounted at its own
	// path by the launcher and is this run's own to write in, so it is the one place that is true
	// of.
	src, err := filepath.Abs(cfg.Src)
	if err != nil {
		src = cfg.Src
	}
	b.Docker = platform.NewDocker(runner).WithBuildScratch(filepath.Join(filepath.Clean(src), ".buildkit"))
	b.probeImage = b.Docker.SelfImage
	b.Git = platform.NewGit(runner)
	b.Ingress = ingress.NewLifecycle(cfg, b.Docker, b.IngressState)
	b.Addresses = api.NewEdgeAddresses(func() (string, bool) {
		domain, present, err := config.DomainNameOf(cfg)
		return domain, present && err == nil
	}, model.PublicLabel)
	// EVERY CLIENT BELOW THAT SENDS ONLY THE BOOTSTRAP'S BEARER is routed: the alias before the
	// edge is ready, its public name after — when its application is public. Every one of them is
	// private today (qits-2811), so all of them stay on their aliases, which answer on
	// qits-private. Two are not routed at all: qits-system, private and on its alias for good (see
	// SystemAPI), and the git host, reached by the git transport, whose address Boot.GitURL
	// decides — its alias too, githost being private — and at the same alias for its repository
	// registry (/githost/api), which git-repos adopts into.
	bearer := b.bearerSupplier()
	b.Artifacts = api.NewArtifactsAPI(http, b.Addresses.Route(RegistryLabel, cfg.ArtifactsURL()),
		b.storeReadSupplier())
	b.Githost = api.NewGitHostAPI(http, cfg.GitHostURL(), cfg.GitHostAPIURL(), bearer)
	b.Release = api.NewReleaseAPI(http, b.Addresses.Route(ReleaseLabel, cfg.ReleaseURL()), bearer)
	b.Maintenance = api.NewMaintenanceAPI(http, b.Addresses.Route(MaintenanceLabel, cfg.MaintenanceURL()), bearer)
	b.System = api.NewSystemAPI(http, cfg.SystemURL(), bearer)
	b.Pd = api.NewPdAPI(http, b.Addresses.Route(DeploymentsLabel, cfg.PlatformDeploymentsURL()), bearer)
	b.Nodes = api.NewNodesAPI(http, "http://"+model.WireAlias(model.NodesControl, cfg.EnvName)+":8080/nodes", bearer)
	b.Certificates = api.NewCertificatesAPI(http, cfg.CertificatesURL(), bearer)
	b.Idp = api.NewIdpAPIRoute(http, b.Addresses.Route(IdpLabel, cfg.IdpDialURL()))
	b.Projects = api.NewProjectsAPI(http, b.Addresses.Route(ProjectsLabel, cfg.ProjectsURL()), bearer)
	return b
}

// bearerSupplier is BootstrapToken as the clients ask for it: per call, with no context. A token
// that cannot be minted is the call's error, with the reason the Java's IllegalStateException
// carried — no secret for the bootstrap client, or the idp's refusal — and each client hands it
// back as an *api.NoCredential, which the waits that tolerated it in the Java tolerate here.
func (b *Boot) bearerSupplier() api.Credential {
	return func() (string, error) { return b.BootstrapToken(context.Background()) }
}

// storeReadSupplier is StoreReadAuthorization as ArtifactsAPI asks for it, on the same terms: ""
// reads bare, an error stops the read.
func (b *Boot) storeReadSupplier() api.Credential {
	return func() (string, error) { return b.StoreReadAuthorization(context.Background()) }
}

// postgresURL is a database on the platform's one postgres server, at its alias.
func (b *Boot) postgresURL(database string) string {
	return "jdbc:postgresql://" + model.WireAlias(model.PrivatePostgres, b.Config.EnvName) + ":5432/" + database
}

// askPostgres puts one question to a database, as the superuser. A database that does not exist is
// not asked, and that is no error: the service that owns it has not started on this machine yet.
// Every other failure is an error, because these answers decide whether a credential is made anew
// (qits-5130), and a question nobody answered must not read as "there is none".
func (b *Boot) askPostgres(ctx context.Context, database string, ask func(platform.PgSession) error) error {
	conn, err := b.connectPostgres(ctx, b.postgresURL(database), "postgres", b.State.PgSuperuserPassword)
	if platform.PgNothingThere(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	return ask(conn)
}

func (b *Boot) logLine(line string) {
	if b.Log != nil {
		b.Log.Line(line)
	}
}

// PinnedVersions is EVERY LIBRARY VERSION THIS BOOT HAS TO PUBLISH, NOT JUST THE CHECKED-OUT ONE.
// Read once per run out of the checkouts the sources phase stood, and the warnings are said once
// here rather than by each of the phases that ask.
//
// Lazy because the answer needs every checkout, and the first phase that asks is the first one
// after sources. See platform.PinnedVersions for why one version per library is not enough on a
// platform with an empty store.
func (b *Boot) PinnedVersions(ctx context.Context, pc engine.PhaseContext) (*platform.PinnedVersions, error) {
	e, err := b.Estate(ctx)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pinned == nil {
		b.pinned = platform.ReadPinnedVersions(e.Repos(), b.checkouts(ctx), platform.PinnedProducersOf(e))
		all := b.pinned.All()
		// The Java map kept insertion order; a Go map has none, so the producers are said sorted.
		producers := make([]string, 0, len(all))
		for producer := range all {
			producers = append(producers, producer)
		}
		sort.Strings(producers)
		for _, producer := range producers {
			pc.Log("  " + model.Repo(producer) + " is still pinned at [" +
				strings.Join(all[producer], ", ") + "]")
		}
		for _, warning := range b.pinned.Warnings() {
			pc.Warn(warning)
		}
	}
	return b.pinned, nil
}

// Estate is WHAT THE PLATFORM IS MADE OF, AS ITS CHECKOUTS DECLARE IT (qits-3) — derived once per
// run, at the revision the boot builds (platform.PinnedVersionsHead), the first time a phase asks.
// That is after sources, which is the phase that makes the checkouts; a cycle in the declarations
// fails the asking phase, naming every member.
func (b *Boot) Estate(ctx context.Context) (*estate.Estate, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.estate == nil {
		derived, err := b.EstateAt(ctx, platform.PinnedVersionsHead)
		if err != nil {
			return nil, err
		}
		b.estate = derived
	}
	return b.estate, nil
}

// EstateAt is the same derivation at another ref, not kept: sources asks it at main to decide
// which checkouts carry version identity before it stands any of them at a tag.
func (b *Boot) EstateAt(ctx context.Context, ref string) (*estate.Estate, error) {
	checkouts, err := b.estateCheckouts(ctx, ref)
	if err != nil {
		return nil, err
	}
	return estate.DeriveEstate(checkouts)
}

// deriveEstateFrom derives from checkouts rather than this run's clones — the tests' fixture.
func (b *Boot) deriveEstateFrom(checkouts estate.Checkouts) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.estateCheckouts = func(context.Context, string) (estate.Checkouts, error) { return checkouts, nil }
	b.estate = nil
}

// SourceNames is WHAT THE SOURCES CALL THE PLATFORM THEY WERE WRITTEN ON (qits-4823), read once
// per run from the main of the checkouts. sources asks first, so files that disagree stop the boot
// before anything is built.
func (b *Boot) SourceNames(ctx context.Context) (platform.SourceNames, error) {
	b.mu.Lock()
	known := b.sourceNames
	b.mu.Unlock()
	if known != nil {
		return *known, nil
	}
	names, err := seedReadSourceNames(ctx, b)
	if err != nil {
		return platform.SourceNames{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sourceNames = &names
	return names, nil
}

// nameSources is these names rather than what the checkouts say — for the tests that have no
// checkouts.
func (b *Boot) nameSources(names platform.SourceNames) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sourceNames = &names
}

func (b *Boot) checkoutsAt(ctx context.Context, ref string) (estate.Checkouts, error) {
	gitmodules := filepath.Join(b.State.WrapperDir, estate.GitModulesFile)
	text, err := os.ReadFile(gitmodules)
	if err != nil {
		return nil, fmt.Errorf("cannot read %s — the platform's repositories are the wrapper's submodules: %w",
			gitmodules, err)
	}
	return estate.AtRef(string(text), b.checkouts(ctx), ref), nil
}

// checkouts is THE CHECKOUTS, AS THE PIN CLOSURE READS THEM. Three questions and no more: one file
// at a ref, the Dockerfiles of a ref, and what a repository's newest release tag is — the last
// because an image producer carries no pom version, and its release tag IS its image tag.
//
// The Dockerfile listing is deliberately narrow: the root and docker/, which is where every
// repository of this estate keeps them. A recursive listing would read a whole tree to find two
// files, and past the capture limit it would read a truncated one.
func (b *Boot) checkouts(ctx context.Context) platform.PinnedVersionsSources {
	return bootCheckouts{ctx: ctx, git: b.Git, state: b.State}
}

// bootCheckouts is Boot.checkouts' anonymous Sources. It holds the asking phase's context because
// the interface's methods take none.
type bootCheckouts struct {
	ctx   context.Context
	git   *platform.Git
	state *platform.RunState
}

func (c bootCheckouts) At(name, ref, path string) (string, bool) {
	return c.git.FileAt(c.ctx, c.state.RepoDir(name), ref, path)
}

func (c bootCheckouts) Dockerfiles(name, ref string) []string {
	repo := c.state.RepoDir(name)
	var paths []string
	for _, file := range c.git.NamesAt(c.ctx, repo, ref, "") {
		if strings.HasPrefix(file, "Dockerfile") {
			paths = append(paths, file)
		}
	}
	for _, file := range c.git.NamesAt(c.ctx, repo, ref, "docker") {
		if strings.HasPrefix(file, "Dockerfile") {
			paths = append(paths, "docker/"+file)
		}
	}
	return paths
}

func (c bootCheckouts) Gitlink(name, ref, path string) (string, bool) {
	return c.git.GitlinkAt(c.ctx, c.state.RepoDir(name), ref, path)
}

func (c bootCheckouts) ReleaseVersion(name string) (string, bool) {
	version := model.NewestRelease(c.git.TagsNewestFirst(c.ctx, c.state.RepoDir(name), "main"))
	return version, version != ""
}

// StorageID is THE STORAGE ID THIS RUN SEEDED A REPOSITORY'S BARE UNDER — what an earlier phase of
// this run or of an earlier one recorded, and a fresh mint (model.SeedStorageID) for one nothing
// has recorded yet.
//
// THE MINT HAPPENS HERE, ONCE PER REPOSITORY PER RUN, AND THE ANSWER IS KEPT. A storage id is a
// UUID with nothing to derive it from, so a second call that minted again would address a bare
// this run never created — and git-repos writes what this answers into .qits-bootstrap.env as each
// bare is made, which is what carries the pairing across a resumed or repeated run. Never
// re-derived at a call site.
func (b *Boot) StorageID(name string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	repo := model.Repo(name)
	if id, ok := b.State.RepositoryIDs[repo]; ok {
		return id
	}
	id := model.SeedStorageID()
	b.State.RepositoryIDs[repo] = id
	return id
}

// GitURL is WHERE THIS RUN PUSHES A REPOSITORY, AND IT CHANGES EXACTLY ONCE PER BOOT.
//
// Before git-repos there is no registry row to resolve a name through, so the address is the
// internal /git/<storage id> — which is what that phase's own lifecycle PUTs use and the only
// thing they can use. From that phase onward it is the public /git/<project slug>/<repoName>, and
// every PUSH of the run is on that side of the line: the git host's registry answers from the
// start and qits-projects is a seed service, so the pairing is registered before the first push
// rather than forty phases into the deploy train.
//
// The switch is not a tidiness. The git host's own deployment closes the id-addressed scheme to
// everything but qits-projects' client, so a run still pushing the old address would be 403 for
// the rest of the train. It is also what puts the two name fields on the push's event, which is
// what gives every later build a QITS_CI_PROJECT_ID and a sibling url that resolves.
//
// One method, so no phase decides this for itself.
func (b *Boot) GitURL(name string) string {
	if b.State.RepositoriesRegistered {
		return b.Githost.GitURL(b.ProjectSlugOf(name), model.Repo(name))
	}
	return b.Githost.StorageURL(b.StorageID(name))
}

// ProjectSlug is the slug of the platform's own project, which names it at the git host and at the
// deployer. A run that never read it takes the slug this project has on every platform this program
// seeds.
func (b *Boot) ProjectSlug() string {
	if strings.TrimSpace(b.State.ProjectSlug) == "" {
		return model.Project
	}
	return b.State.ProjectSlug
}

// ProjectSlugOf is the slug of the project that a repository belongs to: a further project's
// (model.FurtherProjects), else the platform's own.
func (b *Boot) ProjectSlugOf(name string) string {
	if slug := model.ProjectOf(name); slug != model.Project {
		return slug
	}
	return b.ProjectSlug()
}

// projectSlugOfRepository is ProjectSlugOf by the repository's name at the git host.
func (b *Boot) projectSlugOfRepository(repository string) string {
	name, _ := model.NameOf(repository)
	return b.ProjectSlugOf(name)
}

// RegistryHost is THE REGISTRY NAME THE HOST'S DAEMON PUSHES AND PULLS THROUGH, AND THERE IS ONE:
// registry.qits.<domain> — the name every puller of the platform uses, and the name the docker
// credential a push writes is for. There is no loopback vhost any more (owner ruling 2026-11-05):
// a bootstrap WAITS until the edge serves this name over a certificate this program trusts —
// registry-ready, see RegistryCertificateProven — and pushes nothing before that. The seed deploys
// that pull these images dial the same name, so they never needed anything earlier.
func (b *Boot) RegistryHost() (string, error) {
	domain, err := b.Config.RequiredDomain()
	if err != nil {
		return "", err
	}
	return api.EdgeHost(RegistryLabel, domain), nil
}

// RegistryCertificateProven is whether registry-ready (or names-ready) has proved
// registry.qits.<domain> over a trusted certificate. The one condition every image push of this
// run is gated on: a placeholder or staging certificate is a failed handshake, which proves
// nothing, so the latch is not set and every push is held.
func (b *Boot) RegistryCertificateProven() bool {
	// PROVEN, not routed: the registry is private, so the run's own store reads stay on its alias,
	// while the host daemon's pushes go to this public name all the same.
	return b.Addresses.Proven(RegistryLabel)
}

// Must fails the phase, with the command's own last words attached: nil when result is OK.
// Java: Boot.must, which threw IllegalStateException.
func Must(result proc.ProcessResult, what string) error {
	if !result.OK() {
		return errors.New(what + " (exit " + strconv.Itoa(result.ExitCode) + ")\n" + result.TailText(20))
	}
	return nil
}

// Push is every push to the platform git host, retried inside a bounded window.
//
// The boot deploys the platform's OWN postgres mid-run, and that cutover severs every service's
// connection pool for a few seconds. Measured on the 2026-08-11 boot: phase 51 deployed
// qits-oci-postgresql, phase 52's push of qits-platform-idp landed in the flux, the git host
// misanswered it, and git exited 128 — a 30-minute boot killed at 52/67 by a transient the boot
// itself caused.
//
// The retry is on ANY failure, not on a matched message: a push is idempotent (an up-to-date one
// is a no-op), so a genuine misconfiguration costs only this window before it fails with git's own
// last words. The token is masked here rather than at the call sites, so no retried or printed
// command can carry it to the screen.
func (b *Boot) Push(ctx context.Context, pc engine.PhaseContext, what, repo, url string,
	options []string, refspec string) (proc.ProcessResult, error) {
	return bootPushRetrying(ctx, pc, what, bootPushWindow, bootPushRetry,
		func(ctx context.Context) (proc.ProcessResult, error) {
			token, err := b.GithostToken(ctx)
			if err != nil {
				return proc.ProcessResult{}, err
			}
			return b.Git.Push(ctx, repo, url, options, refspec, b.Config.PushToken, token, pc.Log)
		},
		func() int64 { return time.Now().UnixMilli() }, bootSleep)
}

// bootSleep is the real Sleeper: millis, or ctx's end.
func bootSleep(ctx context.Context, millis int64) error {
	timer := time.NewTimer(time.Duration(millis) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// bootPushRetrying is Push's loop. The clock and the sleep are arguments so a test can spend the
// window in no time at all. An error from attempt ends it at once: that is not a push that failed
// but one that could not be made.
func bootPushRetrying(ctx context.Context, pc engine.PhaseContext, what string, window, interval time.Duration,
	attempt func(ctx context.Context) (proc.ProcessResult, error), clock engine.Clock, sleeper engine.Sleeper) (proc.ProcessResult, error) {
	start := clock()
	var tries []proc.ProcessResult
	// Await, so a push that keeps failing looks like every other wait in this program: what is
	// being pushed, what the last attempt said, how long, and when it gives up.
	result, err := engine.AwaitWith(ctx, pc, "the push of "+what, window, interval,
		func(ctx context.Context) (engine.Poll[proc.ProcessResult], error) {
			result, err := attempt(ctx)
			if err != nil {
				return engine.Poll[proc.ProcessResult]{}, err
			}
			tries = append(tries, result)
			if result.OK() {
				return engine.PollDone(result, "pushed"), nil
			}
			words := bootLastWords(result)
			pc.Log("  push of " + what + " failed (exit " + strconv.Itoa(result.ExitCode) + "): " + words)
			return engine.PollPending[proc.ProcessResult]("attempt " + strconv.Itoa(len(tries)) + " failed: " + words), nil
		}, clock, sleeper)
	var giveUp *engine.TimeoutError
	if errors.As(err, &giveUp) && len(tries) > 0 {
		last := tries[len(tries)-1]
		times := " times over "
		if len(tries) == 1 {
			times = " time over "
		}
		return proc.ProcessResult{}, errors.New("push of " + what + " failed " + strconv.Itoa(len(tries)) + times +
			engine.FormatDuration(time.Duration(clock()-start)*time.Millisecond) +
			" (exit " + strconv.Itoa(last.ExitCode) + "). Last words:\n" + last.TailText(20))
	}
	return result, err
}

// Fetch is A CLONE OR A REFRESH, TRIED AGAIN WHEN THE NETWORK LOST IT (qits-4838): the sources are
// about fifty of them, and one reset connection stopped the run. A repository that is not there,
// or that asks for a login, is refused on the first try and named.
//
// An error from attempt ends it at once, untried again: that is the Java supplier's
// UncheckedIOException — a clone that worked and could not be put in place — which no retry
// mends.
func (b *Boot) Fetch(ctx context.Context, pc engine.PhaseContext, what, from, hint string,
	attempt func(ctx context.Context) (proc.ProcessResult, error)) error {
	return bootFetchRetrying(ctx, pc, what, from, hint, attempt,
		func() int64 { return time.Now().UnixMilli() }, bootSleep)
}

func bootFetchRetrying(ctx context.Context, pc engine.PhaseContext, what, from, hint string,
	attempt func(ctx context.Context) (proc.ProcessResult, error), clock engine.Clock, sleeper engine.Sleeper) error {
	tries := 0
	// The tries are what ends this, not the time: one try may be a long download.
	_, err := engine.AwaitWith(ctx, pc, "the "+what, 3*time.Hour, bootFetchPause,
		func(ctx context.Context) (engine.Poll[proc.ProcessResult], error) {
			result, err := attempt(ctx)
			if err != nil {
				return engine.Poll[proc.ProcessResult]{}, err
			}
			if result.OK() {
				return engine.PollDone(result, "done"), nil
			}
			if platform.GitRefused(result) {
				return engine.Poll[proc.ProcessResult]{}, Must(result, what+" failed: "+from+
					" does not exist, has no main branch, or may not be read without a login. It may be private")
			}
			if !platform.GitWorthRetrying(result) {
				return engine.Poll[proc.ProcessResult]{}, Must(result, what+" failed — "+hint)
			}
			tries++
			if tries == bootFetchTries {
				return engine.Poll[proc.ProcessResult]{}, Must(result, what+" from "+from+" failed "+
					strconv.Itoa(bootFetchTries)+" times. Rerun to go on: what is cloned already is kept")
			}
			seen := "try " + strconv.Itoa(tries) + " of " + strconv.Itoa(bootFetchTries) + " failed: " + bootLastWords(result)
			pc.Log("  " + what + ", " + seen)
			return engine.PollPending[proc.ProcessResult](seen), nil
		}, clock, sleeper)
	return err
}

// bootLastWords is the last thing a failed command said. Already masked: the runner masks every
// line it reads.
func bootLastWords(result proc.ProcessResult) string {
	for i := len(result.Tail) - 1; i >= 0; i-- {
		if strings.TrimSpace(result.Tail[i]) != "" {
			return result.Tail[i]
		}
	}
	return "no output"
}

// BootstrapToken is THE BOOTSTRAP'S OWN MACHINE TOKEN, for every call this run makes into the
// platform by hand — ReleaseAPI, PdAPI and ProjectsAPI all read it through this reference, and
// present nothing else. Owner ruling 2026-10-18: a service calling another sends ONLY its own
// bearer, never a forwarded-identity pair beside it and never a pair as a fallback when there is
// none to present — so this never answers "" without an error. A caller that cannot be given one
// fails closed, loudly.
//
// It presents THIS program's client rather than borrowing a service's, and that is the change the
// seed-client work made possible: there is no borrowed pair to present any more, because the seed
// services' secrets are the idp's and the deployer registry's rather than this run's. The calls
// stand in for announcements a service never sent, and a token that says "qits-bootstrap" is the
// honest one for them.
//
// CACHED TO ITS EXPIRY, the same reason StoreReadAuthorization is: several of the calls that read
// this are polled every few seconds for the length of a release build or a deployment wait, and
// minting one from the idp per poll would be thousands of them.
func (b *Boot) BootstrapToken(ctx context.Context) (string, error) { return b.platformToken(ctx) }

// GithostToken is the same token: qits-githost is always protected, so a push has no anonymous arm
// to fall back to either.
func (b *Boot) GithostToken(ctx context.Context) (string, error) { return b.platformToken(ctx) }

func (b *Boot) platformToken(ctx context.Context) (string, error) {
	b.tokenMu.Lock()
	defer b.tokenMu.Unlock()
	if b.platformTokenValue != "" && time.Now().Before(b.platformTokenExpiry) {
		return b.platformTokenValue, nil
	}
	if strings.TrimSpace(b.State.BootstrapSecret) == "" {
		return "", errors.New("no secret for the " + model.BootstrapClientID(b.Config.EnvName) +
			" client — .qits-bootstrap.env and the running idp disagree")
	}
	minted := time.Now()
	token, err := b.Idp.Minted(ctx, b.State.BootstrapClientID, b.State.BootstrapSecret, PlatformAudience)
	if err != nil {
		return "", err
	}
	b.platformTokenValue = token.Value
	b.platformTokenExpiry = token.ExpiryFrom(minted)
	return b.platformTokenValue, nil
}

// StoreReadAuthorization is WHAT A READ AT qits-artifacts PRESENTS — this run's own machine token
// — or "" where there is nothing to present yet.
//
// Reads at the store are behind the machine gate like everything else, so the probes that decide
// whether a publish is needed have to carry a credential of their own. It is the BOOTSTRAP's, not
// the publishing credential: the publishing one is commissioned for the publish phase and handed
// back at the end of it, while these probes go on running for the rest of the boot — the release
// replays poll them for hours.
//
// "" IS THE HONEST ANSWER THREE TIMES OVER, AND NONE OF THEM WEAKENS A GATED STORE. The gate is
// off, so nothing is being asked for; no bootstrap pair is recorded yet, which on a bootstrap from
// nothing is every phase before idp-bootstrap-client; or the idp is not up yet, which is every
// phase before seed-idp. No phase before seed-idp reads the store at all since qits-889 — there is
// none to read until the seed stack is up — so the last two are the answer for a caller that asks
// too early, and a gated store answers its uncredentialed read with a 401, loudly, rather than
// quietly serving it.
//
// CACHED TO ITS EXPIRY, because this is called per probe and a release replay probes every few
// seconds for the length of a native build: minting a token per poll would be thousands of them.
//
// Safe for concurrent use: the event feed's goroutine asks for it too (qits-3273).
func (b *Boot) StoreReadAuthorization(ctx context.Context) (string, error) {
	b.tokenMu.Lock()
	defer b.tokenMu.Unlock()
	// Through the edge a read needs a bearer whatever the store's own gate says: the edge gates
	// every method on the registry name, reads included.
	if !b.Config.MachineAuth && !b.Addresses.ThroughEdge(RegistryLabel) {
		return "", nil
	}
	if b.storeReadToken != "" && time.Now().Before(b.storeReadExpiry) {
		return "Bearer " + b.storeReadToken, nil
	}
	if strings.TrimSpace(b.State.BootstrapSecret) == "" || !b.Idp.Ready(ctx) {
		return "", nil
	}
	minted := time.Now()
	token, err := b.Idp.Minted(ctx, b.State.BootstrapClientID, b.State.BootstrapSecret, PlatformAudience)
	if err != nil {
		return "", err
	}
	b.storeReadToken = token.Value
	b.storeReadExpiry = token.ExpiryFrom(minted)
	return "Bearer " + b.storeReadToken, nil
}

// PublishAuthorization is WHAT A PUBLISH INTO qits-artifacts PRESENTS — a credential of kind
// bootstrap-publish, commissioned on first use. NEVER "": THE BOOTSTRAP NEVER PUBLISHES BARE
// (qits-889).
//
// Only CI may publish (user ruling 2026-09-13), so the store's anonymous publishing door is closed
// and qits:ci-run is the only role that opens it. This run publishes before any CI exists, so it
// commissions itself that role for its publish phases and hands it back when the last of them ends
// — see api.BootstrapPublishCredential.
//
// THE MACHINE GATE BEING OFF CHANGES NOTHING HERE. A store with the gate off ignores the
// credential; the bootstrap commissions and presents it all the same, so a publish is the same act
// on every platform and no branch of this program knows how to publish without one. No idp, no
// recorded bootstrap secret, or a refused commission stops the phase with the reason — every
// publish is planned after seed-idp, so meeting one of those is a defect, not a mode.
//
// pc is the phase that is about to publish, so who it publishes as is on the screen. The error is
// there being no credential to present.
func (b *Boot) PublishAuthorization(ctx context.Context, pc engine.PhaseContext) (string, error) {
	credential, err := b.publishCredentialFor(ctx, pc)
	if err != nil {
		return "", err
	}
	authorization, err := credential.Authorization(ctx)
	if err != nil {
		return "", err
	}
	pc.Log("  publishing as " + credential.ClientID() + " (" + api.PublishContextKind + ", may push nothing)")
	return authorization, nil
}

// PublishPair is WHAT A docker push INTO THE STORE PRESENTS: the same publishing credential, as
// the id and secret docker's own token dance needs — never empty, on the terms of
// PublishAuthorization.
func (b *Boot) PublishPair(ctx context.Context, pc engine.PhaseContext) (api.Pair, error) {
	credential, err := b.publishCredentialFor(ctx, pc)
	if err != nil {
		return api.Pair{}, err
	}
	pair, err := credential.Pair(ctx)
	if err != nil {
		return api.Pair{}, err
	}
	pc.Log("  pushing as " + pair.ClientID + " (" + api.PublishContextKind + ", may push no git ref)")
	return pair, nil
}

// publishCredentialFor is the credential both forms present, made on first use — or the phase
// stops, saying why there is none. Whether the machine gate is on is not asked.
func (b *Boot) publishCredentialFor(ctx context.Context, pc engine.PhaseContext) (*api.BootstrapPublishCredential, error) {
	b.publishMu.Lock()
	defer b.publishMu.Unlock()
	if b.publishCredential != nil {
		return b.publishCredential, nil
	}
	if strings.TrimSpace(b.State.BootstrapSecret) == "" {
		return nil, errors.New("no publishing credential: the " + model.BootstrapClientID(b.Config.EnvName) +
			" client has no recorded secret to commission one with (idp-bootstrap-client did not run, or " +
			".qits-bootstrap.env lost it) — the bootstrap never publishes without one")
	}
	if !b.Idp.Ready(ctx) {
		return nil, errors.New("no publishing credential: the idp at " + b.Config.IdpDialURL() +
			" is not answering, so none can be commissioned — the bootstrap never publishes without one")
	}
	if !b.Config.MachineAuth {
		pc.Log("  the machine gate is off — the store will not ask, the credential is presented all the same")
	}
	b.publishCredential = api.NewBootstrapPublishCredential(b.HTTP, b.Idp, b.Config.IdpDialURL(),
		b.State.BootstrapClientID, b.State.BootstrapSecret, model.BootstrapClientID(b.Config.EnvName),
		PlatformAudience)
	return b.publishCredential, nil
}

// ReleasePublishCredential HANDS THE PUBLISHING CREDENTIAL BACK. Idempotent, and called from both
// ends: the phase that closes the publish half of the boot, and RunPhases' own deferred hand-back,
// which is what covers a publish that failed — a leaked publishing identity is the failure the
// ruling exists to prevent, and a failed run is when one would be left.
//
// It answers what happened, for a phase to log, or "" when there was nothing to hand back.
func (b *Boot) ReleasePublishCredential(ctx context.Context) string {
	b.publishMu.Lock()
	credential := b.publishCredential
	b.publishMu.Unlock()
	if credential == nil {
		return ""
	}
	return credential.Delete(ctx)
}

// RunPhases RUNS THE BOOT'S PHASES AND HANDS THE PUBLISHING CREDENTIAL BACK WHATEVER HAPPENS.
//
// A failed phase ENDS the run — the engine breaks out of its loop — so the phase that hands the
// credential back is not reached when a publish fails, which is precisely the case the ruling
// cares about. This is the one place that is reached either way, so it is where the hand-back has
// to sit; the phase above it is what makes the lifetime short and visible on a boot that is going
// well.
func (b *Boot) RunPhases(ctx context.Context, e *engine.PhaseEngine, phases []engine.Phase) engine.RunResult {
	defer func() {
		// The run's ctx may be the Ctrl-C that ended it; the hand-back is made all the same.
		if handedBack := b.ReleasePublishCredential(context.WithoutCancel(ctx)); handedBack != "" {
			b.logLine("publishing credential: " + handedBack)
		}
	}()
	return e.Run(ctx, phases)
}

// AwaitHealth waits for a health endpoint, saying which one and what it last answered.
func (b *Boot) AwaitHealth(ctx context.Context, pc engine.PhaseContext, what string,
	probe func(ctx context.Context) api.Response) error {
	_, err := engine.Await(ctx, pc, what, b.Config.HealthTimeout, 5*time.Second,
		func(ctx context.Context) (engine.Poll[api.Response], error) {
			response := probe(ctx)
			if response.OK() {
				return engine.PollDone(response, "ready"), nil
			}
			return engine.PollPending[api.Response](response.Describe()), nil
		})
	if err != nil {
		return err
	}
	pc.Log("  " + what + " ready")
	return nil
}
