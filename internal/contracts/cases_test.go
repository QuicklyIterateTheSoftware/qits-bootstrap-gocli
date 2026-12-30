package contracts_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/pact-foundation/pact-go/v2/matchers"
	"qits.wohlben.eu/qits-integrations-golib/contracts"

	artifactsgm "qits.wohlben.eu/qits-artifacts-goservice-golden-masters"
	certificatesgm "qits.wohlben.eu/qits-certificates-golden-masters"
	deploymentsgm "qits.wohlben.eu/qits-deployments-goservice-golden-masters"
	eventsgm "qits.wohlben.eu/qits-events-golden-masters"
	githostgm "qits.wohlben.eu/qits-githost-golden-masters"
	idpgm "qits.wohlben.eu/qits-idp-golden-masters"
	maintenancegm "qits.wohlben.eu/qits-maintenance-golden-masters"
	projectsgm "qits.wohlben.eu/qits-projects-goservice-golden-masters"
	releasegm "qits.wohlben.eu/qits-release-golden-masters"
	systemgm "qits.wohlben.eu/qits-system-golden-masters"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	nodescontrolgm "qits.wohlben.eu/qits-bootstrap-gocli/internal/contracts/foreign/nodescontrol"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/phases"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/ui"
)

// Every REST call the bootstrap makes to a qits service, and what it reads from each answer
// (qits-1149; Java: BootstrapContract). One row per (trigger, call). A row names the provider
// state its answer comes from and the JSON paths its code reads; the request, the status and the
// matchers come from the provider's recording of that state, so the request the bootstrap sends
// must be the one the provider recorded — the mock server and the kit's sent-request check fail a
// row whose client sends anything else. A row that reads nothing is status-only.
//
// THE ONE HEADER BOUND IS Authorization. A door that judges its caller (qits-idp's, all of them)
// is recorded with the state's caller credential as {authorization}; a row against it sends that
// header as a provider-state expression, so the provider's verification presents the credential its
// state honours, and the row's own call is configured with the pair the state's header encodes —
// what the bootstrap puts on the wire is then exactly what the state answers. A literal is the
// bootstrap's own fixed value — the auth-plane probes' junk bearer — and is sent as itself.
//
// The rows assert, besides the clients' own reads, what the PHASES make of an answer, through the
// phases' and the event feed's own readers (phases.RequestVerdict and the rest in
// internal/phases/phase_reads.go, ui.EventLine and ui.LastEventCursor; Java: PhaseReads,
// EventFeedReads).

// consumerName is the repository: the platform names a consumer by the repository that publishes
// its pacts (eu.wohlben.qits:<repository>-pacts-<provider>), whatever the files say.
const consumerName = "qits-bootstrap-gocli"

// The call sites the rows cover, as contracts.Guard names them. Every client in internal/api
// speaks through HTTP.send, so the per-method check is TestEveryClientMethodHasARow's.
const (
	viaHTTP        = "internal/api.HTTP.send"
	viaTokenClient = "internal/api.TokenClient.post"
)

// probeBearer is what the auth-plane probes in seed-health present: a bearer no idp issued.
var probeBearer = phases.ProbeBearer()["Authorization"]

// signingKeySHA256 is the fingerprint qits-release's signing-key states record (qits-2397).
const signingKeySHA256 = "02:FE:EF:64:91:37:29:1D:6A:12:4C:FD:8D:1A:0E:D9:FC:00" +
	":0D:B8:C6:13:61:04:07:A3:20:37:F3:77:59:18"

// provider is one provider: its repository (what a pact is named by) and its golden masters.
type provider struct {
	repository string
	fsys       fs.FS
}

var (
	projects     = provider{"qits-projects-goservice", projectsgm.FS}
	events       = provider{"qits-events-service", eventsgm.FS}
	release      = provider{"qits-release-service", releasegm.FS}
	maintenance  = provider{"qits-maintenance-service", maintenancegm.FS}
	deployments  = provider{"qits-deployments-goservice", deploymentsgm.FS}
	idp          = provider{"qits-idp-service", idpgm.FS}
	githost      = provider{"qits-githost-goservice", githostgm.FS}
	artifacts    = provider{"qits-artifacts-goservice", artifactsgm.FS}
	system       = provider{"qits-system-goservice", systemgm.FS}
	certificates = provider{"qits-certificates-service", certificatesgm.FS}
	nodesControl = provider{"nodes-control-goservice", nodescontrolgm.FS}
)

// providers are every provider the bootstrap calls, in the Java table's order, and nodes-control.
var providers = []provider{projects, events, release, maintenance, deployments, idp, githost, artifacts, system, certificates, nodesControl}

// phase is the qits-trigger of a phase of the bootstrap command.
func phase(name string) contracts.Trigger { return command("qits-bootstrap bootstrap: " + name) }

func command(c string) contracts.Trigger {
	return contracts.Trigger{Kind: "command", Key: "command", Value: c}
}

// caller is the header a row against a door that judges its caller sends.
var caller = map[string]string{"Authorization": "{authorization}"}

// call is a row's call: the bootstrap's real client at base, given the recording and its answer.
type call func(ctx context.Context, base string, op contracts.Operation, recorded api.Node) error

// row is one row of the table.
type row struct {
	provider provider
	contracts.GoldenRow
	do call
}

// recordedAnswer is a recording's answer, as the clients read it.
func recordedAnswer(p provider, op contracts.Operation) (api.Node, error) {
	if op.File == "" {
		return api.Missing, nil
	}
	raw, err := fs.ReadFile(p.fsys, "golden-masters/"+op.File)
	if err != nil {
		return api.Missing, err
	}
	return api.Parse(string(raw)), nil
}

func want(ok bool, format string, args ...any) error {
	if ok {
		return nil
	}
	return fmt.Errorf(format, args...)
}

func status(r api.Response, err error, code int) error {
	if err != nil {
		return err
	}
	return want(r.Status == code, "want %d, got %s", code, r.Describe())
}

// --- the clients, at the paths the rows spell ----------------------------------------------------
// One address per client, relative to a mock server's root, shared with the method guard so that
// what it records is in the rows' own coordinates.

var bearer = api.FixedCredential("pact")

func releaseAPI(base string) *api.ReleaseAPI {
	return api.NewReleaseAPI(api.NewHTTP(), api.Fixed(base), bearer)
}
func maintenanceAPI(base string) *api.MaintenanceAPI {
	return api.NewMaintenanceAPI(api.NewHTTP(), api.Fixed(base), bearer)
}
func certificatesAPI(base string, b api.Credential) *api.CertificatesAPI {
	return api.NewCertificatesAPI(api.NewHTTP(), base+"/certificates", b)
}
func pdAPI(base string) *api.PdAPI {
	return api.NewPdAPI(api.NewHTTP(), api.Fixed(base+"/deployments"), bearer)
}
func projectsAPI(base string) *api.ProjectsAPI {
	return api.NewProjectsAPI(api.NewHTTP(), api.Fixed(base), bearer)
}
func githostAPI(base string) *api.GitHostAPI {
	return api.NewGitHostAPI(api.NewHTTP(), base+"/git", base+"/githost", api.FixedCredential("pact-bearer"))
}
func artifactsAPI(base string) *api.ArtifactsAPI {
	return api.NewArtifactsAPI(api.NewHTTP(), api.Fixed(base+"/artifacts"), api.FixedCredential("Bearer pact"))
}
func systemAPI(base string) *api.SystemAPI {
	return api.NewSystemAPI(api.NewHTTP(), base+"/system", bearer)
}
func eventsAPI(base string) *api.EventsAPI {
	return api.NewEventsAPI(api.NewHTTP(), base+"/events", nil)
}
func idpAPI(base string) *api.IdpAPI { return api.NewIdpAPI(api.NewHTTP(), base+"/idp") }

// callerPair is the client id and secret the state's Basic authorization param encodes.
func callerPair(op contracts.Operation) (string, string, error) {
	header := op.Params["authorization"]
	if !strings.HasPrefix(header, "Basic ") {
		return "", "", fmt.Errorf("the state's authorization param is not Basic: %q", header)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(header, "Basic "))
	if err != nil {
		return "", "", err
	}
	id, secret, _ := strings.Cut(string(raw), ":")
	return id, secret, nil
}

// callerIs: the state's caller is the pair the row's call presents, so the header sent is the one
// bound.
func callerIs(op contracts.Operation, clientID, secret string) error {
	return want(api.Basic(clientID, secret) == op.Params["authorization"],
		"the pair the call presents is not the state's authorization")
}

// softwareReleasedAsk is the body the seed-deploy row states for itself. The recording's
// idempotencyKey (qits-5297) is optional, and the bootstrap sends none on purpose: it hands the same
// version over twice and each handover must deploy.
func softwareReleasedAsk() []byte {
	masters, err := contracts.ReadGoldenMasters(deployments.fsys, deployments.repository)
	if err != nil {
		panic(err)
	}
	op, err := masters.Operation("a released version of a deployable repository", "softwareReleased")
	if err != nil {
		panic(err)
	}
	ask := map[string]any{}
	for _, k := range []string{"repoId", "projectId", "repoName", "application", "version"} {
		ask[k] = matchers.FromProviderState(op.Expression("{"+k+"}"), op.Params[k])
	}
	body, err := json.Marshal(ask)
	if err != nil {
		panic(err)
	}
	return body
}

// --- the rows ------------------------------------------------------------------------------------

func rows() []row {
	var out []row
	add := func(p provider, trigger contracts.Trigger, state, operationID string, consumes []string, headers map[string]string, client string, do call) {
		out = append(out, row{provider: p, do: do, GoldenRow: contracts.GoldenRow{
			Trigger: trigger, State: state, OperationID: operationID, Consumes: consumes,
			RequestHeaders: headers, Client: client,
		}})
	}

	// qits-projects -------------------------------------------------------------------------------
	add(projects, phase("qits-project"), "a project exists", "listProjects",
		[]string{"$.entries[*].project.name", "$.entries[*].project.slug"}, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, recorded api.Node) error {
			listing, err := projectsAPI(base).Projects(ctx)
			if err != nil || !listing.OK() {
				return fmt.Errorf("%v %s", err, listing.Describe())
			}
			project := recorded.Path("entries").At(0).Path("project")
			qits := project.Path("name").AsText() == "qits" || project.Path("slug").AsText() == "qits"
			slug, found, err := phases.QitsProjectSlug(listing)
			if err != nil {
				return err
			}
			if qits {
				return want(found && slug == project.Path("slug").AsText(), "the listing names no qits slug: %s", listing.Body)
			}
			return want(!found, "the listing names a qits project the recording does not: %s", listing.Body)
		})
	// THE GO SERVICE HAS NO SELF-SEED (qits-3398): on a fresh platform qits-project creates the qits
	// project, its dns record a CNAME of the project's domain to the node.
	add(projects, phase("qits-project"), "no qits project exists", "createProject",
		[]string{"$.project.slug"}, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, recorded api.Node) error {
			create := phases.ProjectCreate("example.test")
			if create[2] != op.Params["dnsDomain"] || create[3] != op.Params["dnsValue"] {
				return fmt.Errorf("the state's dns is not the bootstrap's for example.test: %v", op.Params)
			}
			created, err := projectsAPI(base).CreateProject(ctx, "qits", "qits", create[0],
				op.Params["dnsDomain"], create[1], op.Params["dnsValue"])
			if err := status(created, err, 200); err != nil {
				return err
			}
			slug, ok, err := phases.CreatedProjectSlug(created)
			if err != nil {
				return err
			}
			return want(ok && slug == recorded.Path("project").Path("slug").AsText(), "created %s", created.Body)
		})
	slugs := func(ctx context.Context, base string, op contracts.Operation, recorded api.Node) error {
		listing, err := projectsAPI(base).Projects(ctx)
		if err != nil {
			return err
		}
		got := phases.ProjectSlugs(listing)
		var expected []string
		for _, e := range recorded.Path("entries").Elements() {
			expected = append(expected, e.Path("project").Path("slug").AsText())
		}
		// The mock answers one entry merged from the recorded ones.
		return want(len(got) > 0 && slices.Contains(expected, got[0]), "slugs %v, recorded %v", got, expected)
	}
	add(projects, phase("environment"), "a project exists", "listProjects", []string{"$.entries[*].project.slug"}, nil, viaHTTP, slugs)
	add(projects, phase("summary"), "a project exists", "listProjects", []string{"$.entries[*].project.slug"}, nil, viaHTTP, slugs)

	// qits-events ---------------------------------------------------------------------------------
	add(events, phase("event feed, the head"), "the newest event", "listEvents",
		[]string{"$.events[*].id", "$.events[*].occurredAt"}, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, recorded api.Node) error {
			page, ok := eventsAPI(base).Page(ctx, "", false, 1)
			return want(ok && strings.Contains(ui.LastEventCursor(page, ""), ","), "no cursor in %s", page)
		})
	add(events, phase("event feed"), "events to catch up on, fifty at a time", "listEvents",
		[]string{"$.events[*].id", "$.events[*].occurredAt", "$.events[*].name", "$.events[*].payload", "$.events[*].description"}, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, recorded api.Node) error {
			page, ok := eventsAPI(base).Page(ctx, op.Params["cursor"], true, 50)
			if !ok || page.Path("events").Len() == 0 {
				return fmt.Errorf("no events in %s", page)
			}
			for _, e := range page.Path("events").Elements() {
				if line := ui.EventLine(e, time.UTC); !strings.Contains(line, e.Path("name").AsText()) {
					return fmt.Errorf("the line %q does not name the event %s", line, e)
				}
			}
			return want(strings.Contains(ui.LastEventCursor(page, ""), ","), "no cursor in %s", page)
		})

	// qits-release (qits-4061) ----------------------------------------------------------------------
	add(release, phase("release-<repository>, deploy-<application>"), "a repository with a branch to release", "createReleaseRequest",
		[]string{"$.request.qualifiedId", "$.request.state", "$.placement.outcome", "$.placement.detail"}, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, recorded api.Node) error {
			answer, err := releaseAPI(base).Open(ctx, op.Params["repoId"], "ticket/qits-12")
			if err := status(answer, err, 200); err != nil {
				return err
			}
			body := api.Parse(answer.Body)
			return want(body.Path("request").Path("qualifiedId").AsText() != "" &&
				body.Path("placement").Path("outcome").AsText() == recorded.Path("placement").Path("outcome").AsText(), "opened %s", answer.Body)
		})
	add(release, phase("release-<repository>, deploy-<application> (no short slug yet)"), "a repository without a short slug", "createReleaseRequest",
		[]string{"$.code"}, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, recorded api.Node) error {
			answer, err := releaseAPI(base).Open(ctx, op.Params["repoId"], "ticket/qits-12")
			if err := status(answer, err, 409); err != nil {
				return err
			}
			return want(api.Text(api.Parse(answer.Body), "code") == "NO_SHORT_SLUG", "code %s", answer.Body)
		})
	add(release, phase("release-<repository>, deploy-<application> (a rerun)"), "a project with a finalized release request", "listRepositoryReleaseRequests",
		[]string{"$.requests[*].state", "$.requests[*].sources[*].name"}, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, recorded api.Node) error {
			answer, err := releaseAPI(base).Requests(ctx, op.Params["repoId"])
			if err != nil {
				return err
			}
			requests := api.Parse(answer.Body).Path("requests").Elements()
			// The mock answers one request merged from the recorded ones.
			for _, r := range requests {
				if r.Path("state").AsText() == "" || !phases.Carries(r, "main") {
					return fmt.Errorf("a request without a state or main: %s", r)
				}
			}
			return want(len(requests) > 0, "no requests")
		})
	add(release, phase("release-<repository>, deploy-<application> (the wait)"), "a released request whose deploy is held for a ticket", "getReleaseRequest",
		[]string{"$.request.state", "$.request.qualifiedId", "$.request.retryable", "$.request.deployHold", "$.request.deployHoldBy", "$.request.deployHoldReason"}, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, recorded api.Node) error {
			answer, err := releaseAPI(base).Request(ctx, op.Params["repoId"], op.Params["requestId"])
			if err != nil {
				return err
			}
			version, stop, _ := phases.RequestVerdict(answer)
			return want(version == "" && strings.Contains(stop, "deploy is held by"), "not a held deploy: %s", answer.Body)
		})
	add(release, phase("release-<repository>, deploy-<application> (the wait, a stop)"), "a mirrored release request whose build failed", "getReleaseRequest",
		[]string{"$.request.state", "$.request.qualifiedId", "$.request.detail"}, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, recorded api.Node) error {
			answer, err := releaseAPI(base).Request(ctx, op.Params["repoId"], op.Params["requestId"])
			if err != nil {
				return err
			}
			_, stop, _ := phases.RequestVerdict(answer)
			return want(strings.Contains(stop, " is REJECTED: "), "not a rejection: %s", answer.Body)
		})
	// Rerun once when an earlier run left the request failed (qits-4849).
	add(release, phase("release-<repository>, deploy-<application> (a failed request found)"), "a mirrored release request whose build failed", "rerunReleasePipelinePhase",
		[]string{"$.request.state", "$.request.updatedAt", "$.request.buildVerdict.updatedAt", "$.request.buildVerdict.stepRunId"}, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, recorded api.Node) error {
			answer, err := releaseAPI(base).Rerun(ctx, op.Params["repoId"], op.Params["requestId"], api.RerunQA)
			if err := status(answer, err, 200); err != nil {
				return err
			}
			// The old rejection still stands in the answer: the phase waits it out.
			return want(phases.RerunPhase(answer) == api.RerunQA, "rerun answered %s", answer.Body)
		})
	add(release, phase("release-<repository>, deploy-<application> (a rerun refused)"), "a folded release request with two branches", "rerunReleasePipelinePhase",
		nil, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, recorded api.Node) error {
			answer, err := releaseAPI(base).Rerun(ctx, op.Params["repoId"], op.Params["requestId"], api.RerunPublish)
			return status(answer, err, 409)
		})

	// qits-release, the Android signing key (qits-2397) ------------------------------------------
	fingerprinted := func(answer api.Response, err error, code int) error {
		if err := status(answer, err, code); err != nil {
			return err
		}
		return want(strings.Contains(api.Text(api.Parse(answer.Body), "certificateSha256"), ":"), "no fingerprint in %s", answer.Body)
	}
	add(release, phase("android-signing-key (new, a key is stored)"), "a generated android signing key", "getSigningKey",
		[]string{"$.certificateSha256"}, nil, viaHTTP,
		func(ctx context.Context, base string, _ contracts.Operation, _ api.Node) error {
			a, err := releaseAPI(base).SigningKey(ctx)
			return fingerprinted(a, err, 200)
		})
	add(release, phase("android-signing-key (new, none stored)"), "no signing key", "getSigningKey", nil, nil, viaHTTP,
		func(ctx context.Context, base string, _ contracts.Operation, _ api.Node) error {
			a, err := releaseAPI(base).SigningKey(ctx)
			return status(a, err, 404)
		})
	add(release, phase("android-signing-key (new, none stored)"), "no signing key", "createSigningKey",
		[]string{"$.certificateSha256"}, nil, viaHTTP,
		func(ctx context.Context, base string, _ contracts.Operation, _ api.Node) error {
			a, err := releaseAPI(base).CreateSigningKey(ctx)
			return fingerprinted(a, err, 201)
		})
	add(release, phase("android-signing-key (new, made meanwhile)"), "a generated android signing key", "createSigningKey", nil, nil, viaHTTP,
		func(ctx context.Context, base string, _ contracts.Operation, _ api.Node) error {
			a, err := releaseAPI(base).CreateSigningKey(ctx)
			return status(a, err, 409)
		})
	add(release, phase("android-signing-key (new, the export)"), "a generated android signing key", "exportSigningKey",
		[]string{"$.keystore", "$.password"}, nil, viaHTTP,
		func(ctx context.Context, base string, _ contracts.Operation, _ api.Node) error {
			a, err := releaseAPI(base).ExportSigningKey(ctx, signingKeySHA256)
			if err := status(a, err, 200); err != nil {
				return err
			}
			body := api.Parse(a.Body)
			keystore, err := base64.StdEncoding.DecodeString(api.Text(body, "keystore"))
			return want(err == nil && len(keystore) > 0 && api.Text(body, "password") != "", "export %s", a.Body)
		})
	// The keystore is data the bootstrap reads from a file, so the row sends the recording's.
	add(release, phase("android-signing-key (a keystore path)"), "no signing key", "importSigningKey",
		[]string{"$.certificateSha256"}, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			sent := api.Parse(string(op.Body))
			a, err := releaseAPI(base).ImportSigningKey(ctx, api.Text(sent, "keystore"), api.Text(sent, "password"))
			return fingerprinted(a, err, 201)
		})

	// qits-maintenance (qits-4061) ----------------------------------------------------------------
	add(maintenance, phase("release-<repository>, deploy-<application> (the maintenance wait)"), "a repository with pins and bumps", "getRepository",
		// $.pins[*].latest is read too, but the recording holds it null in some pins and the Go kit
		// cannot yet express type-or-null (the Java pact bound it as that); until the golib kit can,
		// the pact binds the coordinate alone. TODO(qits-4295): bind latest once the kit allows.
		[]string{"$.pins[*].ecosystem", "$.pins[*].name"}, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			// The mock answers one pin, valued from the first recorded one.
			answer, err := maintenanceAPI(base).Repository(ctx, op.Params["repoName"])
			if err != nil {
				return err
			}
			pin := api.Parse(answer.Body).Path("pins").At(0)
			latest := strings.TrimSpace(api.Text(pin, "latest"))
			got, found := phases.MaintenanceLatest(answer, api.Text(pin, "ecosystem"), api.Text(pin, "name"))
			if got != latest || found != (latest != "") {
				return fmt.Errorf("latest of %s read as %q (%v)", pin, got, found)
			}
			_, found = phases.MaintenanceLatest(answer, "maven", "eu.wohlben.qits:not-pinned")
			return want(!found, "a latest for a coordinate nothing pins")
		})
	add(maintenance, phase("release-<repository>, deploy-<application> (the maintenance wait, not scanned yet)"), "no such repository", "getRepository",
		nil, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			a, err := maintenanceAPI(base).Repository(ctx, op.Params["repoName"])
			return status(a, err, 404)
		})

	// qits-certificates ---------------------------------------------------------------------------
	add(certificates, phase("certificate-ready"), "a public certificate is held", "getPublicCertificateStatus",
		[]string{"$.serial", "$.names[*]", "$.notAfter", "$.staging", "$.temporary"}, caller, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			token := strings.TrimPrefix(op.Params["authorization"], "Bearer ")
			answer, err := certificatesAPI(base, api.FixedCredential(token)).PublicCertificateStatus(ctx)
			if err != nil {
				return err
			}
			if !answer.OK() {
				return fmt.Errorf("held %s", answer.Describe())
			}
			held := api.Parse(answer.Body)
			lacks, err := phases.CertificateLacks(held, []string{held.Path("names").At(0).AsText()})
			if err != nil || lacks != "" {
				return fmt.Errorf("the certificate held lacks %q (%v): %s", lacks, err, answer.Body)
			}
			lacks, err = phases.CertificateLacks(held, []string{"x.other.test"})
			return want(err == nil && strings.Contains(lacks, "x.other.test"), "x.other.test lacked as %q (%v)", lacks, err)
		})

	// qits-deployments ----------------------------------------------------------------------------
	add(deployments, phase("seed-health"), "the machine gate is on", "softwareReleased", nil,
		map[string]string{"Authorization": probeBearer}, viaHTTP,
		func(ctx context.Context, base string, _ contracts.Operation, _ api.Node) error {
			// A direct call of the phase's (Java: DIRECT_SITES "/api/events/software-released").
			a := api.NewHTTP().PostJSON(ctx, base+"/deployments/api/events/software-released", "{}",
				map[string]string{"Authorization": probeBearer})
			return status(a, nil, 401)
		})
	add(deployments, phase("environment"), "the platform environment exists", "listEnvironments",
		[]string{"$.environments[*].name", "$.environments[*].platform"}, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			pd := pdAPI(base)
			has, err := pd.HasEnvironment(ctx, op.Params["environmentName"])
			if err != nil {
				return err
			}
			_, platform, err := pd.PlatformEnvironment(ctx)
			if err != nil {
				return err
			}
			return want(has && platform, "has %v, platform %v", has, platform)
		})
	add(deployments, phase("environment"), "no environment of the name", "createEnvironment", nil, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			a, err := pdAPI(base).CreateEnvironment(ctx, op.Params["environmentName"], op.Params["network"])
			return status(a, err, 201)
		})
	add(deployments, phase("environment"), "an environment asked for by its name", "updateEnvironment", nil, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			a, err := pdAPI(base).PatchEnvironment(ctx, op.Params["environmentName"], `{"platform":true}`)
			return status(a, err, 200)
		})
	add(deployments, phase("seed-deploy-<application>"), "a released version of a deployable repository", "softwareReleased", nil, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			p := op.Params
			a, err := pdAPI(base).SoftwareReleased(ctx, p["repoId"], p["projectId"], p["repoName"], p["application"], p["version"])
			return status(a, err, 202)
		})
	out[len(out)-1].Body, out[len(out)-1].BodyType = softwareReleasedAsk(), "application/json"
	// The door is an upsert, so the recorded overwrite of an existing key is the same request the
	// bootstrap sends for a new one. The value is the provider's example.
	add(deployments, phase("deployment-settings"), "an application with settings in an environment", "putSetting", nil, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			p := op.Params
			a, err := pdAPI(base).PutSetting(ctx, p["application"], p["environment"], p["key"], "debug", false)
			return status(a, err, 200)
		})
	add(deployments, phase("deployment-settings, bumps-on"), "an application with settings in an environment", "listSettings",
		// $.settings[*].value is read too, but it is null for a secret row and the Go kit cannot
		// yet express type-or-null (the Java pact bound it as that). TODO(qits-4295): bind it once
		// the kit allows.
		[]string{"$.settings[*].key"}, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			_, found, err := pdAPI(base).Setting(ctx, op.Params["application"], op.Params["environment"], "API_TOKEN")
			if err != nil {
				return err
			}
			return want(found, "no API_TOKEN row")
		})
	add(deployments, phase("bumps-on"), "an application with settings in an environment", "deleteSetting", nil, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			p := op.Params
			a, err := pdAPI(base).DeleteSetting(ctx, p["application"], p["environment"], p["key"])
			return status(a, err, 204)
		})
	add(deployments, phase("deploy-<application>, seed-deploy-<application>"), "the deployments of an environment asked for by its name", "listDeployments",
		[]string{"$.deployments[*].id", "$.deployments[*].applicationName", "$.deployments[*].status", "$.deployments[*].version",
			"$.deployments[*].containerName", "$.deployments[*].detail"}, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			_, found, err := pdAPI(base).NewestDeployment(ctx, op.Params["environmentName"], op.Params["applicationName"])
			if err != nil {
				return err
			}
			return want(found, "no deployment of %s", op.Params["applicationName"])
		})
	// $.services[*].problem and changedAt are read too, but they are null for a service nobody moved.
	add(deployments, phase("nodes-takeover, nodes-homes"), "services at home in Docker and at nodes-control", "listServiceHomes",
		[]string{"$.services[*].service", "$.services[*].applicationName", "$.services[*].environmentName", "$.services[*].home"}, nil, viaHTTP,
		func(ctx context.Context, base string, _ contracts.Operation, _ api.Node) error {
			homes, err := pdAPI(base).ServiceHomes(ctx)
			if err != nil {
				return err
			}
			return want(len(homes) > 0 && api.Text(homes[0], "home") != "", "no home in %v", homes)
		})
	// A refused version's request (qits-5531). gateDetail and declinedBy are read too, but the recording
	// holds them null: its request is one that deployed.
	add(deployments, phase("deploy-<application>, seed-deploy-<application>, bumps-on"), "an application deployed in an environment", "listDeploymentRequests",
		[]string{"$.deploymentRequests[*].id", "$.deploymentRequests[*].applicationName", "$.deploymentRequests[*].qualityGate",
			"$.deploymentRequests[*].gateSettledAt"}, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			p := op.Params
			_, found, err := pdAPI(base).NewestRequest(ctx, p["repoId"], p["applicationName"], p["version"])
			if err != nil {
				return err
			}
			return want(found, "no deployment request of %s", p["applicationName"])
		})

	// qits-idp ------------------------------------------------------------------------------------
	add(idp, phase("every phase that presents a machine token"), "a service client calling its peers", "issueToken",
		[]string{"$.access_token", "$.expires_in"}, caller, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			id, secret, err := callerPair(op)
			if err != nil {
				return err
			}
			token, err := idpAPI(base).Minted(ctx, id, secret, op.Params["audience"])
			if err != nil {
				return err
			}
			return want(token.Value != "", "no token")
		})
	serviceClients := func(base string, op contracts.Operation) (*api.ServiceClientsAPI, error) {
		id, secret, err := callerPair(op)
		return api.NewServiceClientsAPI(api.NewHTTP(), base+"/idp", id, secret), err
	}
	add(idp, phase("idp-clients"), "no service client with the given id", "createServiceClient",
		[]string{"$.secret"}, caller, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			s, err := serviceClients(base, op)
			if err != nil {
				return err
			}
			r := s.Create(ctx, op.Params["clientId"])
			return want(r.OK, "create: %s", r.Detail)
		})
	add(idp, phase("idp-clients"), "a database service client", "createServiceClient", nil, caller, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			s, err := serviceClients(base, op)
			if err != nil {
				return err
			}
			r := s.Create(ctx, op.Params["clientId"])
			return want(r.Conflict, "create: %s", r.Detail)
		})
	add(idp, phase("idp-clients"), "a database service client", "rotateServiceClientSecret",
		[]string{"$.secret"}, caller, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			s, err := serviceClients(base, op)
			if err != nil {
				return err
			}
			r := s.Rotate(ctx, op.Params["clientId"])
			return want(r.OK, "rotate: %s", r.Detail)
		})
	add(idp, phase("images-publish, daemon-publish (the publishing credential)"), "a service client with the system role", "commissionClient",
		[]string{"$.clientId", "$.secret"}, caller, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			if err := callerIs(op, op.Params["callerClientId"], op.Params["clientSecret"]); err != nil {
				return err
			}
			h := api.NewHTTP()
			c := api.NewBootstrapPublishCredential(h, api.NewIdpAPI(h, base+"/idp"), base+"/idp",
				op.Params["callerClientId"], op.Params["clientSecret"], "dev", "qits-platform")
			pair, err := c.Pair(ctx)
			if err != nil {
				return err
			}
			return want(pair.ClientID != "", "no client id")
		})
	// The DELETE is made as the commissioned credential ITSELF (BootstrapPublishCredential.Delete),
	// so the state's caller must be that client's own pair — not the system-role caller 'a
	// commissioned client' is recorded under.
	add(idp, phase("publish-credential-release"), "a commissioned client handing itself back", "decommissionClient", nil, caller, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			id, secret := op.Params["clientId"], op.Params["clientSecret"]
			if err := callerIs(op, id, secret); err != nil {
				return err
			}
			a := api.NewHTTP().Delete(ctx, base+"/idp/api/clients/"+id, map[string]string{"Authorization": api.Basic(id, secret)})
			return want(a.OK(), "delete: %s", a.Describe())
		})
	add(idp, command("qits-bootstrap login"), "an authorization code issued to the git client", "issueToken",
		[]string{"$.access_token", "$.refresh_token"}, nil, viaTokenClient,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			if op.Params["clientId"] != api.WorkstationClientID {
				return fmt.Errorf("the state's client is %s", op.Params["clientId"])
			}
			t, err := api.NewTokenClient().Exchange(ctx, base+"/idp", op.Params["code"], op.Params["redirectUri"], op.Params["codeVerifier"])
			if err != nil {
				return err
			}
			return want(t.AccessToken != "", "no access token")
		})
	add(idp, command("qits-bootstrap git-credential"), "a git session to refresh", "issueToken",
		[]string{"$.access_token", "$.refresh_token"}, nil, viaTokenClient,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			if op.Params["clientId"] != api.WorkstationClientID {
				return fmt.Errorf("the state's client is %s", op.Params["clientId"])
			}
			t, err := api.NewTokenClient().Refresh(ctx, api.WorkstationCredential{IdpURL: base + "/idp",
				Audience: op.Params["audience"], RefreshToken: op.Params["refreshToken"]})
			if err != nil {
				return err
			}
			return want(t.AccessToken != "", "no access token")
		})

	// qits-githost --------------------------------------------------------------------------------
	add(githost, phase("git-repos"), "no repository with the given id", "createRepository", nil, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			a, err := githostAPI(base).CreateRepository(ctx, op.Params["repositoryId"], "pact-bearer")
			return status(a, err, 201)
		})
	add(githost, phase("git-repos"), "a repository exists", "createRepository", nil, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			a, err := githostAPI(base).CreateRepository(ctx, op.Params["repositoryId"], "pact-bearer")
			return status(a, err, 200)
		})
	// The registry is the git host's (epic qits-3368): the adopt carries no backup url — the git
	// host refuses an absolute one on a fresh seed and derives it in its own wrapper reconcile. The
	// bootstrap names the project by its slug in both.
	add(githost, phase("git-repos"), "a project with a wrapper repository, asked for by its slug", "adoptProjectRepository", nil, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			a, err := githostAPI(base).AdoptRepository(ctx, op.Params["projectSlug"], op.Params["adoptRepositoryId"], "contract-adopted")
			return status(a, err, 200)
		})
	add(githost, phase("git-repos"), "a project with repository rows", "resolveRepositoryRecordName",
		[]string{"$.repository.id", "$.repository.name", "$.repository.projectSlug"}, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, recorded api.Node) error {
			slug, repo := op.Params["projectSlug"], op.Params["repoName"]
			a, err := githostAPI(base).RepositoryByName(ctx, slug, repo)
			if err != nil {
				return err
			}
			id, ok, err := phases.RegisteredStorageID(a, slug, repo)
			if err != nil {
				return err
			}
			return want(ok && id == api.Text(recorded.Path("repository"), "id"), "resolved %s", a.Body)
		})

	// A new installation creates the repository on this very code, and on no other 404.
	add(githost, phase("git-repos"), "no repository with the given name", "resolveRepositoryRecordName",
		[]string{"$.error"}, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			slug, repo := op.Params["projectSlug"], op.Params["repoName"]
			a, err := githostAPI(base).RepositoryByName(ctx, slug, repo)
			if err != nil {
				return err
			}
			id, ok, err := phases.RegisteredStorageID(a, slug, repo)
			return errorOr(err, want(!ok, "resolved %s", id))
		})
	out[len(out)-1].Exact = []string{"$.error"}

	// qits-artifacts ------------------------------------------------------------------------------
	add(artifacts, phase("daemon-publish"), "a daemon nothing has published", "headDaemon", nil, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			held, err := artifactsAPI(base).DaemonPublished(ctx, op.Params["daemon"], op.Params["version"])
			return errorOr(err, want(!held, "held"))
		})
	add(artifacts, phase("daemon-publish"), "a daemon nothing has published", "putDaemon", nil, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			binary := filepath.Join(os.TempDir(), "qits-contract-daemon-"+op.Params["version"])
			body := op.BinaryBody
			if body == nil {
				var text string
				_ = jsonString(op.Body, &text)
				body = []byte(text)
			}
			if err := os.WriteFile(binary, body, 0o600); err != nil {
				return err
			}
			defer os.Remove(binary)
			a := artifactsAPI(base).PublishDaemon(ctx, op.Params["daemon"], op.Params["version"], binary, "Bearer pact")
			return status(a, nil, 201)
		})
	imageHeld := func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
		held, err := artifactsAPI(base).ImagePublished(ctx, op.Params["name"], op.Params["tag"])
		return errorOr(err, want(held, "not held"))
	}
	add(artifacts, phase("images-publish"), "an image pushed under a tag", "getImageManifest", nil, nil, viaHTTP, imageHeld)
	add(artifacts, phase("seed-images-publish"), "no image with the given name", "getImageManifest", nil, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			answer, err := artifactsAPI(base).Image(ctx, op.Params["name"], op.Params["tag"])
			return status(answer, err, 404)
		})
	add(artifacts, phase("target-localhost"), "an image pushed under a tag", "getImageManifest", nil, nil, viaHTTP, imageHeld)
	add(artifacts, phase("release-<repository> (the packages held)"), "an image pushed under a tag", "getImageManifest", nil, nil, viaHTTP, imageHeld)
	add(artifacts, phase("release-<repository> (the packages held)"), "an npm package published at a version", "headNpmTarball", nil, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			held, err := artifactsAPI(base).NpmPublished(ctx, op.Params["package"], op.Params["version"])
			return errorOr(err, want(held, "not held"))
		})
	add(artifacts, phase("release-<repository> (the packages held)"), "a maven jar published at a version", "getMavenFile", nil, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			held, err := artifactsAPI(base).MavenPublished(ctx, op.Params["groupPath"], op.Params["artifact"], op.Params["version"], "jar")
			return errorOr(err, want(held, "not held"))
		})
	add(artifacts, phase("publish-<artifact>"), "no maven jar published at the version", "getMavenFile", nil, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			held, err := artifactsAPI(base).MavenPublished(ctx, op.Params["groupPath"], op.Params["artifact"], op.Params["version"], "jar")
			return errorOr(err, want(!held, "held"))
		})

	// qits-system ---------------------------------------------------------------------------------
	// The targets doors (qits-1535), which replaced qits-workspaces' runner doors. The create sends
	// the provider's recorded example values: the request's shape is the contract, and the phase
	// picks its own name, description and reservations.
	add(system, phase("target-localhost"), "no target", "createTarget",
		[]string{"$.target.id", "$.registrationToken", "$.installLine"}, nil, viaHTTP,
		func(ctx context.Context, base string, _ contracts.Operation, _ api.Node) error {
			a, err := systemAPI(base).CreateTarget(ctx, "lab", "the lab box", 2, 1)
			if err != nil {
				return err
			}
			answer := api.Parse(a.Body)
			_, token := api.RegistrationToken(answer)
			_, url := api.RunnerURL(api.Text(answer, "installLine"))
			return want(api.TargetOf(answer).Path("id").AsText() != "" && token && url, "created %d", a.Status)
		})
	add(system, phase("target-localhost"), "a declared target", "listTargets",
		[]string{"$[*].id", "$[*].name", "$[*].registered", "$[*].connected", "$[*].lastSeenAt"}, nil, viaHTTP,
		func(ctx context.Context, base string, _ contracts.Operation, recorded api.Node) error {
			listing, err := systemAPI(base).Targets(ctx)
			if err != nil {
				return err
			}
			var ids, expected []string
			for _, t := range api.TargetsIn(listing) {
				ids = append(ids, api.Text(t, "id"))
			}
			for _, t := range recorded.Elements() {
				expected = append(expected, api.Text(t, "id"))
			}
			if !slices.Equal(ids, expected) {
				return fmt.Errorf("ids %v, recorded %v", ids, expected)
			}
			return want(strings.TrimSpace(phases.TargetClaim(listing)) != "", "no claim")
		})
	add(system, phase("target-localhost"), "an unregistered runner", "rotateTargetRegistrationToken",
		[]string{"$.registrationToken", "$.installLine"}, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			a, err := systemAPI(base).RotateRegistrationToken(ctx, op.Params["runnerId"])
			if err != nil {
				return err
			}
			_, ok := api.RegistrationToken(api.Parse(a.Body))
			return want(ok, "no token")
		})
	// The provider records this patch on a target that offers some already; the phase sends its
	// own figure to one that offers none.
	add(system, phase("target-localhost"), "a target with a release lease", "patchTarget",
		[]string{"$.releaseMemory.total"}, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			a, err := systemAPI(base).OfferReleaseMemory(ctx, op.Params["targetId"], 9000)
			return status(a, err, 200)
		})
	add(system, phase("target-mirrors"), "a connected target", "requestTargetHealthCheck",
		[]string{"$.requestId"}, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			a, err := systemAPI(base).RequestHealthCheck(ctx, op.Params["targetId"])
			if err != nil {
				return err
			}
			return want(strings.Contains(a.Body, "requestId"), "answered %s", a.Describe())
		})
	add(system, phase("target-mirrors"), "a declared target", "getTargetHealth",
		[]string{"$.checks[*].name"}, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			a, err := systemAPI(base).TargetHealth(ctx, op.Params["targetId"])
			if err != nil {
				return err
			}
			return want(strings.TrimSpace(phases.NodeMirror(a)) != "", "nothing observed of %s", a.Body)
		})
	// The recorded listing of a connected target; its leases do not matter to this read.
	add(system, phase("target-connected"), "a connected target with leases", "listTargets",
		[]string{"$[*].id", "$[*].name", "$[*].registered", "$[*].connected", "$[*].quarantined", "$[*].quarantineReason"}, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			// The provider's example target is named "lab", not the phase's localhost, so the row
			// reads the fields the phase reads, by id.
			listing, err := systemAPI(base).Targets(ctx)
			if err != nil {
				return err
			}
			t, ok := phases.TargetConnected(listing, op.Params["targetId"])
			return want(ok && t.Path("registered").AsBool(false) && t.Has("quarantined"), "target %s", t)
		})
	add(system, phase("target-connected"), "a declared target", "greenlightTarget", nil, nil, viaHTTP,
		func(ctx context.Context, base string, op contracts.Operation, _ api.Node) error {
			a, err := systemAPI(base).Greenlight(ctx, op.Params["targetId"])
			return status(a, err, 200)
		})
	return append(out, nodesControlRows()...)
}

func errorOr(err, otherwise error) error {
	if err != nil {
		return err
	}
	return otherwise
}

func jsonString(raw []byte, into *string) error {
	n := api.Parse(string(raw))
	if !n.IsText() {
		return errors.New("not a JSON string")
	}
	*into = n.AsText()
	return nil
}
