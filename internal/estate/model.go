package estate

import "strings"

// The slice of qits-bootstrap-cli's PlatformModel that the derivation reads: the model names, the
// repository and application each one maps to, and which wrapper submodules are no part of the
// order. The rest of PlatformModel (the seed stack, exposure, wire aliases, …) is not ported
// here; when it is, these move to its package and this file goes. Comments are PlatformModel's.
//
// A NAME here is the deployer's APPLICATION name without the qits- prefix — platform-idp is the
// application qits-platform-idp. The repository is a SECOND name now, and repositories is where
// the two part company: the phase-2 renames break that in one direction only: the repository is
// renamed into the <component>-<role> grammar while the running platform keeps every name it
// answers to, which is what deployments.yml's application: key exists to pin. So Application
// derives the identity from the name unchanged, Repo answers the repository, and the two differ
// for exactly the entries the table lists.

const (
	// Githost is the git host's model name: githost-goservice (qits-3155). The git host is
	// qits-githost-goservice, the Go service, and it deploys as the application its repository
	// derives — qits-githost-goservice, wire alias <env>-qits-githost-goservice — and serves the
	// host githost (qits-3156).
	Githost = "githost-goservice"

	// Workspaces is the workspaces service's model name: workspaces-goservice (qits-3354).
	Workspaces = "workspaces-goservice"

	// Artifacts is the registry's model name: artifacts-goservice (qits-3560). It is
	// qits-artifacts-goservice, the Go service that serves the host registry in place of the Java
	// qits-artifacts. The Java service is retired and left the wrapper, so the model no longer
	// names it.
	Artifacts = "artifacts-goservice"

	// Events is the event bus's model name: events-goservice (qits-3707).
	Events = "events-goservice"

	// Egress is the outbound gateway's model name: egress-goservice (qits-3709).
	Egress = "egress-goservice"

	// Certificates is the certificates service's model name: certificates-goservice
	// (qits-3708).
	Certificates = "certificates-goservice"

	// Maintenance is the dependency-maintenance service's model name: maintenance-goservice
	// (qits-4039).
	Maintenance = "maintenance-goservice"

	// Orchestrator is the technical-processes orchestrator's model name: orchestrator-goservice
	// (qits-4212).
	Orchestrator = "orchestrator-goservice"

	// Release is qits-release, the release flow the train opens its requests at (qits-4061).
	Release = "release"

	// Projects is the projects service's model name: projects-goservice (qits-3398).
	Projects = "projects-goservice"

	// WorkspaceDaemon is the unified workspace and project agent daemon's model name:
	// workspace-godaemon (qits-4214). It publishes qits/workspace.
	WorkspaceDaemon = "workspace-godaemon"

	// NetworkAccess is the network-access service's model name: network-access-goservice
	// (qits-4248).
	NetworkAccess = "network-access-goservice"

	// Deployments is the deployments service's model name: deployments-goservice (qits-4273,
	// qits-4281).
	Deployments = "deployments-goservice"

	// Toggles is the feature toggles service's model name: toggles-goservice (qits-4662).
	Toggles = "toggles-goservice"

	// ArchivedPrefix names an archived repository (qits-3743). Archiving removes a repository
	// from the wrapper's .gitmodules, which already drops it from the bootstrap's build list; any
	// entry carrying this prefix that still sits in a wrapper checkout is skipped as
	// defense-in-depth so it is never cloned, hosted, replayed or deployed.
	ArchivedPrefix = "archived_"
)

// Core is the seed: hand-built for the FIRST boot only. PlatformModel.CORE says why each member
// is in it; Estate derivation holds each one's declared application to the model's.
var Core = []string{
	Artifacts, Githost, Projects,
	Deployments, "idp", Certificates, Events, "system",
	Workspaces, NetworkAccess, "onboarding", "gateway", "dns", Maintenance, Release,
	"oci-postgresql",
}

// ReadOnlyRepos is the repositories this run READS and never hosts, deploys or replays — cloned
// by the sources phase beside the platform's own and named nowhere else.
//
// They exist because a seed image build resolves every qits coordinate its poms pin, test scope
// included, out of the run's own file repository (qits-889), and some of those coordinates are
// cut from repositories that are no part of the platform's pipeline: qits-bootstrap-cli and
// qits-landing-app are pact CONSUMERS — nine seed services pin qits-bootstrap-cli-pacts-<provider>,
// qits-projects and qits-system pin qits-landing-app-pacts-<provider> — so their pacts/ at the
// pinned release is the only source of those jars.
//
// qits-platform-access-monorepo was the third until qits-3494. It also deploys an application —
// qits-platform-access-mcp-service, from its deployments.yml — and a read-only repository derives
// no deploy, so a cold boot left the MCP service down. Kept out of the platform's repositories on
// purpose: those get a git-host repository, a main push and an inventory row, and none of these is
// this platform's to host.
var ReadOnlyRepos = []string{"bootstrap-cli", "landing-app"}

// RetiredRepos is the repositories the wrapper still declares that the boot no longer brings up
// (qits-4264). They are skipped exactly like an archived entry: never cloned, hosted, replayed or
// deployed.
//
// qits-containers-service is retired with epic qits-3745. Nothing on the platform calls it any
// more: qits-orchestrator's gc asks every target through qits-system (qits-4263), and this
// program neither seeds nor probes it. The wrapper drops its submodule when the service is
// decommissioned (qits-4265); until then a boot of that wrapper would otherwise derive it as a
// deploy of the train. Remove the entry once the wrapper no longer declares it.
// qits-containers-javalib, the docker driver this program embeds, is not retired.
//
// qits-toggles-service is replaced by Toggles (qits-4662). While the wrapper declares both, a boot
// would otherwise deploy both.
//
// qits-docs-service is retired (qits-4628): Artifacts serves the docs bundles itself.
//
// qits-system-runner-daemon and qits-runner-javalib, the Java runner and its library, are retired
// (qits-4858): every target runs qits-system-runner-godaemon. No other repository consumes
// either, so a boot is the same with their submodules and without them.
//
// qits-eventstream-javalib and qits-userflows-javalib are retired the same way (qits-4978): every
// service is a Go service, and no pom resolves either library any more.
var RetiredRepos = map[string]bool{
	"qits-containers-service": true, "qits-toggles-service": true,
	"qits-docs-service": true, "qits-system-runner-daemon": true, "qits-runner-javalib": true,
	"qits-eventstream-javalib": true, "qits-userflows-javalib": true,
}

// repositories is the repository each model name is hosted and checked out as, where it is not
// qits-<name>. See PlatformModel.REPOSITORIES for the history of every entry.
var repositories = map[string]string{
	"oci":                  "qits-build-images-oci",
	"oci-postgresql":       "qits-database-oci",
	"oci-workspace":        "qits-workspace-oci",
	"oci-workspace-editor": "qits-workspace-editor-oci",
	"containers-driver":    "qits-containers-javalib",
	"integrations-angular": "qits-integrations-angular-jslib",
	"integrations-quarkus": "qits-integrations-quarkus-javalib",

	// THE DIRECT-ACCESS CHAIN'S THREE (qits-3256, qits-3259, qits-3262). Their deployments.yml
	// names the application without the role, so without an entry here the train would deploy and
	// wait for qits-dns-service, a row the deployer never writes.
	"dns":     "qits-dns-service",
	"gateway": "qits-gateway-service",
	"public":  "qits-public-service",
	// And one more (qits-3493): qits-release-service declares the application qits-release, so
	// without an entry the train waited for qits-release-service.
	"release": "qits-release-service",
	// So does qits-onboarding-goservice, with qits-onboarding (qits-4789).
	"onboarding": "qits-onboarding-goservice",

	// THE IDP IS THE GO SERVICE (qits-4785). Its application is not derived from "idp": see
	// spelledApplications. The Java qits-idp-service is retired and archived.
	"idp": "qits-idp-goservice",
	// THE TARGETS' OWNER IS THE GO SERVICE (qits-4784). Its application is spelled in
	// spelledApplications too. The Java qits-system-service is retired and archived.
	"system": "qits-system-goservice",

	// The frontends. All but these two retired with epic qits-3038, when their services stopped
	// serving a client, and left this map with the wrapper's .gitmodules.
	"spa-workspaces": "qits-workspaces-frontend",
	"spa-idp":        "qits-idp-frontend",
}

// spelledApplications is the applications a model name does not spell, because the repository
// releases more than one kind (qits-3494): qits-platform-access-monorepo's deployments.yml
// spells qits-platform-access-mcp-service. qits-database-oci spells qits-oci-postgresql-private,
// its one server since the public one went (qits-4323). The Go idp and the Go qits-system spell
// qits-idp-goservice (qits-4785) and qits-system-go (qits-4784), because each ran beside the Java
// service it replaced.
var spelledApplications = map[string]string{
	"platform-access-monorepo": "qits-platform-access-mcp-service",
	"oci-postgresql":           "qits-oci-postgresql-private",
	"idp":                      "qits-idp-goservice",
	"system":                   "qits-system-go",
}

// Repo is the repository this name is hosted and checked out as — the git-host repository, the
// name a clone url carries, the wrapper's .gitmodules entry and the directory a source is cloned
// into.
func Repo(name string) string {
	if repository, ok := repositories[name]; ok {
		return repository
	}
	return "qits-" + name
}

// Application is the APPLICATION name: what the platform answers to — the wire alias peers dial,
// the container the deployer manages, the settings rows, the seed image tag. It is derived from
// the model name and nothing else, so a repository rename cannot move it.
func Application(name string) string {
	if application, ok := spelledApplications[name]; ok {
		return application
	}
	return "qits-" + name
}

// NameOf is the model name a git-host repository belongs to — the inverse of Repo: the
// repositories entry, else the repository without its qits- prefix, and false for a name with
// neither.
func NameOf(repository string) (string, bool) {
	for name, repo := range repositories {
		if repo == repository {
			return name, true
		}
	}
	if strings.HasPrefix(repository, "qits-") {
		return strings.TrimPrefix(repository, "qits-"), true
	}
	return "", false
}

// SourceNameOf is the model name of a repository, by its repository name — NameOf for the
// pipeline's and the bare name for ReadOnlyRepos — or false for a name that is no qits
// repository.
func SourceNameOf(repository string) (string, bool) {
	if name, ok := NameOf(repository); ok {
		return name, true
	}
	for _, readOnly := range ReadOnlyRepos {
		if Repo(readOnly) == repository {
			return readOnly, true
		}
	}
	return "", false
}

// lastPathSegment is a name, or a submodule path's last segment, with trailing slashes off.
func lastPathSegment(name string) string {
	trimmed := strings.TrimRight(name, "/")
	if slash := strings.LastIndexByte(trimmed, '/'); slash >= 0 {
		return trimmed[slash+1:]
	}
	return trimmed
}

// IsArchivedRepository is whether a repository name (or the last segment of a submodule path)
// starts with ArchivedPrefix (qits-3743).
func IsArchivedRepository(name string) bool {
	return name != "" && strings.HasPrefix(lastPathSegment(name), ArchivedPrefix)
}

// IsRetiredRepository is whether a repository name (or the last segment of a submodule path) is
// in RetiredRepos (qits-4264).
func IsRetiredRepository(name string) bool {
	return name != "" && RetiredRepos[lastPathSegment(name)]
}

// IsArchivedSubmodule is whether a wrapper submodule declaration names an archived repository —
// by its resolved repository name, its section name, or its path's last segment (qits-3743) — or
// a retired one (qits-4264).
func IsArchivedSubmodule(entryName, path, repositoryName string) bool {
	return IsArchivedRepository(repositoryName) || IsArchivedRepository(entryName) ||
		IsArchivedRepository(path) || IsRetiredRepository(repositoryName) ||
		IsRetiredRepository(entryName) || IsRetiredRepository(path)
}

// IsExcludedFromBuild is whether a wrapper submodule repository is excluded from the bootstrap's
// hosted build list: ReadOnlyRepos (read, never hosted), archived (defense-in-depth, qits-3743)
// or retired (qits-4264).
func IsExcludedFromBuild(repositoryName string) bool {
	if repositoryName == "" || IsArchivedRepository(repositoryName) || IsRetiredRepository(repositoryName) {
		return true
	}
	for _, readOnly := range ReadOnlyRepos {
		if Repo(readOnly) == repositoryName {
			return true
		}
	}
	return false
}
