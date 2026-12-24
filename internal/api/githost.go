package api

import (
	"context"
	"errors"
	"strings"
)

// GitHostAPI is qits-githost: the platform's git smart-HTTP host, and since the byte-plane split a
// service of its own rather than a set of routes inside the artifacts store. It was never an
// artifact — it only shared the blob storage — and every one of its consumers is an environment
// service, so it is one too.
//
// THE LIFECYCLE SURFACE IS UNCHANGED AND THAT IS DELIBERATE: the same idempotent PUT /git/<repoId>
// with {"defaultBranch": "main"}, answering 201 when the call created the repository and 200 when
// one was already there. Only the host and the prefix moved — <env>-qits-githost:8080/git where it
// was qits-platform-artifacts:8080/artifacts/git.
//
// The lifecycle endpoints are machine-only. Callers supply a short-lived bearer addressed to this
// git host; this small HTTP facade deliberately does not mint or cache it.
//
// THE REPOSITORY REGISTRY IS THE GIT HOST'S TOO NOW (epic qits-3368): the (projectId, repoName) ->
// storage id table that makes /git/<projectId>/<repoName> resolve used to be qits-projects' alias
// table, pushed here as a copy. The deployed qits-projects no longer serves its adopt and by-name
// routes, and the git host serves both under its own API segment, /githost/api. So
// AdoptRepository and RepositoryByName go there, with the bootstrap's own platform bearer read per
// call — the qits:system it carries is what the adopt route asks for.
type GitHostAPI struct {
	http Requester
	base string
	// apiBase is /githost: the service's own segment, which carries its API and its health.
	apiBase string
	// bearer is the bootstrap's platform bearer for the registry routes, read per call.
	bearer Credential
}

// NewGitHostAPI: gitHostURL is the wire protocol's base, …/git; gitHostAPIURL the service's own
// segment, …/githost; bearer the bootstrap's platform token, asked per call because it is
// refreshed.
func NewGitHostAPI(http Requester, gitHostURL, gitHostAPIURL string, bearer Credential) *GitHostAPI {
	return &GitHostAPI{http: http, base: gitHostURL, apiBase: gitHostAPIURL, bearer: bearer}
}

// Base is the wire protocol's base.
func (g *GitHostAPI) Base() string { return g.base }

// Health is readiness at the service's own non-application root path, which is /githost and not
// the /git the wire protocol answers on. Both prefixes are served directly by the git host, so a
// caller reaches both; only this program has to know they are two.
func (g *GitHostAPI) Health(ctx context.Context) Response {
	return g.http.Get(ctx, g.apiBase+"/q/health/ready", map[string]string{})
}

// CreateRepository creates a repository. Idempotent by design: 201 when this call created it, 200
// when one was already there — which is what makes the phase rerun-safe.
func (g *GitHostAPI) CreateRepository(ctx context.Context, repoID, bearer string) (Response, error) {
	h, err := gitHostAuthorization(bearer)
	if err != nil {
		return Response{}, err
	}
	return g.http.PutJSON(ctx, g.base+"/"+repoID, Object("defaultBranch", "main"), h), nil
}

// StorageURL is THE INTERNAL, ID-ADDRESSED URL — /git/<storage id>, the address of the store and
// not of a repository anyone may hold (Java: gitUrl(repoId)).
//
// It stays because ONE caller legitimately has nothing else: the lifecycle PUT above, which
// creates the bare a name is then registered as an alias for. That is the bootstrap's own window
// and it is a few seconds wide — the pairing is handed over immediately, and every PUSH this run
// makes addresses GitURL instead. The deployed git host closes this scheme to everything but
// qits-projects' own client (qits.githost.storage-client).
func (g *GitHostAPI) StorageURL(repoID string) string { return g.base + "/" + repoID }

// GitURL is THE PUBLIC CLONE AND PUSH URL — /git/<project slug>/<repoName>, as reached from
// qits-net. The one address CI, the daemons, a deploy push and a person ever hold.
//
// The git host keeps (project, repoName) -> repository in its own registry, so this url answers
// as soon as AdoptRepository has registered the repository.
func (g *GitHostAPI) GitURL(projectSlug, repoName string) string {
	return g.base + "/" + projectSlug + "/" + repoName
}

// AdoptRepository registers a bare this run created as a repository of projectSlug, under name.
// Idempotent on the storage id: an id the git host already holds answers 200 with the row it
// found, so a rerun costs one request per repository and changes nothing.
//
// NO BACKUP URL IS SENT, ON PURPOSE. The git host refuses an absolute backup url while it holds no
// wrapper row with a backup url of its own to check it against (400 backup-url-refused), and on a
// fresh seed it holds none. Its own wrapper reconcile derives each repository's backup target from
// ../<name>.git later and says so with SYNC_TARGET_UPDATED, which is the same value this run would
// have written.
//
// projectSlug is the project's slug (the route takes the project's id too); repositoryID the
// storage id — what PUT /git/<id> created. The bare has no name until this call gives it one, so
// nothing readable can stand here; name the public coordinate, the <repoName> half of the clone
// url.
func (g *GitHostAPI) AdoptRepository(ctx context.Context, projectSlug, repositoryID, name string) (Response, error) {
	h, err := g.registryAuthorization()
	if err != nil {
		return Response{}, err
	}
	return g.http.PostJSON(ctx, g.apiBase+"/api/projects/"+projectSlug+"/repositories/adopt",
		Object("repositoryId", repositoryID, "name", name), h), nil
}

// RepositoryByName is what a name resolves to, asked of the git host's own registry — the table
// every /git/<project>/<repoName> is resolved through — so a 200 here is proof that the public url
// serves, rather than an inference from a row this run wrote. Answers the repository's row under
// repository, or 404 no-such-repository for a name nothing holds.
func (g *GitHostAPI) RepositoryByName(ctx context.Context, projectSlug, name string) (Response, error) {
	h, err := g.registryAuthorization()
	if err != nil {
		return Response{}, err
	}
	return g.http.Get(ctx, g.apiBase+"/api/projects/"+projectSlug+"/repositories/"+name, h), nil
}

// registryAuthorization is the registry routes' bearer, asked per call. A supplier that has none
// to give is a *NoCredential with its reason — the Java's IllegalStateException out of
// bearer.get() — and a blank one the "bearer is required" refusal, as for a lifecycle call.
func (g *GitHostAPI) registryAuthorization() (map[string]string, error) {
	token, err := g.bearer()
	if err != nil {
		return nil, asNoCredential(err)
	}
	return gitHostAuthorization(token)
}

func gitHostAuthorization(bearer string) (map[string]string, error) {
	if strings.TrimSpace(bearer) == "" || strings.ContainsAny(bearer, "\r\n") {
		return nil, errors.New("A qits-githost bearer is required")
	}
	return map[string]string{"Authorization": "Bearer " + bearer}, nil
}
