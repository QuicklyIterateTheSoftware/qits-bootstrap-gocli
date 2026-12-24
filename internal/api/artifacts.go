package api

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// ArtifactsAPI is qits-artifacts: the platform's own packages — the hosted maven repository, the
// hosted npm registry, the hosted OCI registry, the daemon binaries and the docs bundles, all on
// one published port.
//
// TWO THINGS IT NO LONGER IS. The pull-through caches are qits-platform-mirror, so nothing
// third-party is asked of this service; the git host is qits-githost, so GitHostAPI owns the
// repository lifecycle and the clone urls that used to hang off /artifacts/git.
type ArtifactsAPI struct {
	http Requester
	// base is asked per call: the alias, or a PUBLIC application's name once the edge proved it —
	// EdgeAddresses.
	base Supplier
	// readAuthorization is the header value this run's READS present, or "" where there is nothing
	// to present yet; its error — the idp refusing to mint — is the read's, never a bare read. Every method here but Health asks it per call rather than holding one: a
	// boot's first probes happen before any idp exists, and the store they meet is the ungated
	// seed. A PUBLISH takes its credential as an argument instead — it is a different identity,
	// with a different lifetime.
	readAuthorization Credential
}

// NewArtifactsAPI: artifactsURL is where to dial, asked per call — see EdgeAddresses.Route;
// readAuthorization may be nil, a store this run reads without presenting anything.
func NewArtifactsAPI(http Requester, artifactsURL Supplier, readAuthorization Credential) *ArtifactsAPI {
	return &ArtifactsAPI{http: http, base: artifactsURL, readAuthorization: readAuthorization}
}

// readHeaders is what a read carries: the run's own machine token where it has one, and nothing
// where it has not. Never the publishing credential — that one is commissioned for the publish
// phase and handed back at the end of it, while reads go on for the rest of the boot. An error is
// a *NoCredential: the Java's storeReadAuthorization threw it rather than let the read go bare.
func (a *ArtifactsAPI) readHeaders() (map[string]string, error) {
	return optionalCredential(a.readAuthorization)
}

// Base is where the next call goes: asked fresh, so the edge latch takes effect on it.
func (a *ArtifactsAPI) Base() string { return a.base() }

// Health is the readiness probe, asked bare.
//
// HEALTH IS ASKED BARE, AND STAYS THAT WAY. It is the readiness endpoint every wait in this program
// polls — including the ones that run before any idp exists — so credentialing it would put a
// token mint inside a five-second poll for nothing.
func (a *ArtifactsAPI) Health(ctx context.Context) Response {
	return a.http.Get(ctx, a.Base()+"/q/health/ready", map[string]string{})
}

// Ready is Health answering 2xx.
func (a *ArtifactsAPI) Ready(ctx context.Context) bool { return a.Health(ctx).OK() }

// RegistryBase is the Distribution API's own root, which is the SERVICE root and not under
// /artifacts. A docker client demands /v2/ at the host it was given, so the store serves it there
// — measured on the live platform, where /artifacts/v2/ answers 404 and /v2/ answers 200.
func (a *ArtifactsAPI) RegistryBase() string {
	return strings.TrimSuffix(a.Base(), "/artifacts")
}

// ManifestTypes is every manifest media type a qits image could have been pushed as.
const ManifestTypes = "application/vnd.oci.image.index.v1+json," +
	"application/vnd.oci.image.manifest.v1+json," +
	"application/vnd.docker.distribution.manifest.list.v2+json," +
	"application/vnd.docker.distribution.manifest.v2+json"

// ManifestURL is where one image tag's manifest lives, kept pure so the shape is provable without
// a store.
func ManifestURL(registryBase, repository, tag string) string {
	return registryBase + "/v2/" + repository + "/manifests/" + tag
}

// ImagePublished asks DOES THE REGISTRY HOLD THIS IMAGE AT THIS TAG? 200 or 404, and the Accept
// header is not decoration: a registry may answer 404 for a manifest whose media type the caller
// did not ask for. Carries this run's own token where there is one: reads at the store are behind
// the machine gate too.
func (a *ArtifactsAPI) ImagePublished(ctx context.Context, repository, tag string) (bool, error) {
	answer, err := a.Image(ctx, repository, tag)
	if err != nil {
		return false, err
	}
	return held(answer, repository+":"+tag)
}

// held is A PROBE'S ANSWER, WHERE A REFUSAL IS NEVER "NOT THERE" (qits-3273). Every private
// service checks credentials itself since qits-3260, so a store read with no or a stale bearer
// answers 401 or 403 — and read as "not published", it would ask for a publish or a release build
// the store does not need. So a refusal stops the caller, naming it.
func held(answer Response, what string) (bool, error) {
	if answer.Status == 401 || answer.Status == 403 {
		return false, fmt.Errorf("qits-artifacts refused this run's read of %s (HTTP %d): the read had no valid credential, so"+
			" whether it is published is unknown. The bootstrap's token comes from the"+
			" idp — check that it answers, then rerun.", what, answer.Status)
	}
	return answer.OK(), nil
}

// Image is the same question with the whole answer kept, for a caller to whom "not answering" and
// "not there" are different: a push decided on a 503 is a push over whatever the store does hold.
func (a *ArtifactsAPI) Image(ctx context.Context, repository, tag string) (Response, error) {
	headers, err := a.readHeaders()
	if err != nil {
		return Response{}, err
	}
	headers["Accept"] = ManifestTypes
	return a.http.Get(ctx, ManifestURL(a.RegistryBase(), repository, tag), headers), nil
}

// NpmTarballURL is WHERE ONE NPM VERSION'S TARBALL LIVES — which is the path npm ci fetches, and
// the one the 404 in a failing install names. The file name drops the scope: @qits/angular at
// 1.2.3 is @qits/angular/-/angular-1.2.3.tgz.
func NpmTarballURL(base, packageName, version string) string {
	unscoped := packageName[strings.IndexByte(packageName, '/')+1:]
	return base + "/npm/npm/" + packageName + "/-/" + unscoped + "-" + version + ".tgz"
}

// NpmPublished asks whether the registry holds this npm version. Asked at the TARBALL rather than
// at <package>/<version>, which this registry does not serve — measured, 404 for a version its own
// packument lists. HEAD, so a probe moves no bytes.
func (a *ArtifactsAPI) NpmPublished(ctx context.Context, packageName, version string) (bool, error) {
	headers, err := a.readHeaders()
	if err != nil {
		return false, err
	}
	return held(a.http.Head(ctx, NpmTarballURL(a.Base(), packageName, version), headers),
		packageName+"@"+version)
}

// MavenPublished asks whether this maven coordinate is already published.
func (a *ArtifactsAPI) MavenPublished(ctx context.Context, groupPath, artifactID, version, extension string) (bool, error) {
	url := a.Base() + "/maven/maven/" + groupPath + "/" + artifactID + "/" + version + "/" +
		artifactID + "-" + version + "." + extension
	headers, err := a.readHeaders()
	if err != nil {
		return false, err
	}
	return held(a.http.Get(ctx, url, headers), artifactID+":"+version)
}

// DaemonPublished asks whether a daemon version is published. Re-publishing a version is 409 by
// design, so this probe is not optional: a blind re-PUT would kill a rerun. HEAD on the
// version-addressed spelling answers without moving 43 MB.
//
// Credentialed like every other read here, and it has to be: a gated store answers an anonymous
// HEAD with a 401, which is not a 404 — the probe would read "already published" from a refusal
// and skip the publish the boot needs.
func (a *ArtifactsAPI) DaemonPublished(ctx context.Context, name, version string) (bool, error) {
	headers, err := a.readHeaders()
	if err != nil {
		return false, err
	}
	return held(a.http.Head(ctx, a.Base()+"/daemons/"+name+"/"+version, headers), name+" "+version)
}

// daemonUploadTimeout is the budget of one daemon binary's upload.
const daemonUploadTimeout = 15 * time.Minute

// PublishDaemon is THE COLD-START PUBLISH OF THE qits BINARIES, AND THE ONE PUBLISH THIS TYPE
// MAKES. It published the qits-ci-daemon binary too until qits-ci left the seed (qits-4058).
//
// It presents the credential it is GIVEN rather than the one the reads use, and the difference is
// the whole of the "only CI may publish" ruling (2026-09-13): the store's anonymous publishing door
// is closed, qits:ci-run is the only role that opens it, and the bootstrap commissions itself one
// of kind bootstrap-publish for its publish phase and hands it back when that phase ends. See
// BootstrapPublishCredential.
//
// authorization is the header value — the bootstrap always passes one (qits-889); a blank value
// sends no header, which only a test does.
func (a *ArtifactsAPI) PublishDaemon(ctx context.Context, name, version, binary, authorization string) Response {
	headers := map[string]string{}
	if strings.TrimSpace(authorization) != "" {
		headers["Authorization"] = authorization
	}
	return a.http.PutFile(ctx, a.Base()+"/daemons/"+name+"/"+version, binary, daemonUploadTimeout, headers)
}
