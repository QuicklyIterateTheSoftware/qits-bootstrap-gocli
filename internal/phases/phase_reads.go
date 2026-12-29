package phases

import (
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/graph"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// What the phases make of a provider's answer, exported for the consumer pacts in
// internal/contracts (Java: the test class PhaseReads, which sat in this package to reach the
// package-private readers). A row asserts through these what the phase itself would make of an
// answer, so each is the phase's own reader and never a copy of that logic.
//
// They are ordinary exported functions rather than a test file, because a _test.go file of this
// package is compiled only into this package's own test binary: internal/contracts could not
// import it. Nothing else calls them, and internal/phases does not import internal/contracts, so
// there is no cycle to break.

// ProbeBearer is the header seed-health's auth-plane probes present: a bearer no idp issued.
func ProbeBearer() map[string]string { return PipelineProbeBearer }

// RequestVerdict is release-*: what the train makes of one read of a release request — its
// version, its stop and what it is waiting on.
func RequestVerdict(answer api.Response) (version, stop, waiting string) {
	verdict := pipelineRequestVerdict(api.Parse(answer.Body).Path("request"))
	return verdict.Version, verdict.Stop, verdict.Waiting
}

// RerunPhase is release-*: the phase the train reruns of a request found failed, or "".
func RerunPhase(answer api.Response) api.Rerun {
	return pipelineRerunPhase(api.Parse(answer.Body).Path("request"))
}

// Carries is release-*: whether a listed request carries the branch.
func Carries(request api.Node, branch string) bool { return pipelineCarries(request, branch) }

// MaintenanceLatest is release-*: the latest qits-maintenance lists for a pin, as a calver, or
// false. ecosystem is the wire name.
func MaintenanceLatest(answer api.Response, ecosystem, name string) (string, bool) {
	e, ok := graph.EcosystemOf(ecosystem)
	if !ok {
		return "", false
	}
	return pipelineLatestOf(api.Parse(answer.Body), graph.Coordinate{Ecosystem: e, Name: name})
}

// RegisteredStorageID is git-repos: the storage id of the repository a by-name answer holds, if it
// holds one.
func RegisteredStorageID(answer api.Response, projectSlug, repo string) (string, bool, error) {
	return pipelineRegisteredStorageID(answer, projectSlug, repo)
}

// QitsProjectSlug is qits-project: the qits project's slug in a listing.
func QitsProjectSlug(listing api.Response) (string, bool, error) {
	return pipelineProjectSlugIn(listing, model.Project)
}

// CreatedProjectSlug is the slug of the project a create answer names (qits-3398).
func CreatedProjectSlug(answer api.Response) (string, bool, error) {
	return pipelineCreatedProjectSlug(answer, model.Project)
}

// ProjectCreate is the project the bootstrap creates: description, dns type, domain and value for
// a domain.
func ProjectCreate(domain string) [4]string {
	return [4]string{PipelineProjectDescription, PipelineProjectDnsType,
		pipelineProjectDnsDomain(model.Project, domain), pipelineProjectDnsValue(domain)}
}

// ProjectSlugs is environment and summary: every project slug in a listing.
func ProjectSlugs(listing api.Response) []string { return pipelineProjectSlugs(listing) }

// TargetConnected is target-connected: the target the listing answers once it is connected, or
// false while it is not.
func TargetConnected(listing api.Response, id string) (api.Node, bool) {
	poll := pipelineTargetConnection(listing, id)
	return poll.Value, poll.Ready
}

// CertificateLacks is certificate-ready: what the certificate held lacks, or ""; a recording's
// never ends, so it is read at the epoch.
func CertificateLacks(status api.Node, names []string) (string, error) {
	return pipelineCertificateLacks(status, names, time.Unix(0, 0).UTC())
}

// NodeMirror is target-mirrors: what a target's last health check says of its node mirror.
func NodeMirror(health api.Response) string {
	return pipelineNodeMirror(health, map[string]bool{}).Observed
}

// TargetClaim is target-localhost: the decision a listing makes, with nothing recorded.
func TargetClaim(listing api.Response) string {
	return string(pipelineTargetDecision(api.TargetsIn(listing), "",
		func() string { return "platform-host" }).Claim)
}
