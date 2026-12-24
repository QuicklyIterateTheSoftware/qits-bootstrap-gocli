package phases

import "qits.wohlben.eu/qits-bootstrap-gocli/internal/api"

// What the phases make of a provider's answer, exported for the contract rows (Java: the test
// class PhaseReads, which sat in this package to reach the package-private readers). A row in
// internal/contracts asserts through these that the answer a provider recorded is one the phase
// reads the way it means to, so each is the phase's own reader and never a copy of it.

// RegisteredStorageID is git-repos: the storage id of the repository a by-name answer holds, if it
// holds one.
func RegisteredStorageID(answer api.Response, projectSlug, repo string) (string, bool, error) {
	return pipelineRegisteredStorageID(answer, projectSlug, repo)
}

// QitsProjectSlug is qits-project: the qits project's slug in a listing.
func QitsProjectSlug(listing api.Response) (string, bool, error) {
	return pipelineQitsProjectSlug(listing)
}

// CreatedProjectSlug is the slug of the project a create answer names (qits-3398).
func CreatedProjectSlug(answer api.Response) (string, bool, error) {
	return pipelineCreatedProjectSlug(answer)
}

// ProjectCreate is the project the bootstrap creates: description, dns type, domain and value for
// a domain.
func ProjectCreate(domain string) [4]string {
	return [4]string{PipelineProjectDescription, PipelineProjectDnsType,
		pipelineProjectDnsDomain(domain), pipelineProjectDnsValue(domain)}
}

// ProjectSlugs is environment and summary: every project slug in a listing.
func ProjectSlugs(listing api.Response) []string { return pipelineProjectSlugs(listing) }
