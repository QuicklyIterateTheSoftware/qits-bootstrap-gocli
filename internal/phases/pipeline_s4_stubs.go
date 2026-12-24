//go:build pipeline_s4 && !port_pipeline

package phases

// STAND-INS FOR THE NAMES SLICE 4 (edge, dns-records, registry-ready, qits-project, summary,
// teardown) CALLS THAT OTHER PipelinePhases SLICES OR OTHER CLASSES OWN, so slice 4 compiles and
// tests on its own tag. Each is named and typed by the naming rule; the lead deletes this file at
// the join, and with port_pipeline set it is not compiled at all.

import (
	"context"
	"slices"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
)

// --- slice 1 (PipelinePhases 96–1403): the report lines and the zone's two records -------------

// pipelineLookupRecord stands in for PipelinePhases.Lookup.
type pipelineLookupRecord struct {
	Name      string
	Addresses []string
	Failure   string
}

// pipelineLookup stands in for PipelinePhases.lookup: no lookup here.
func pipelineLookup(_ context.Context, name string) pipelineLookupRecord {
	return pipelineLookupRecord{Name: name, Failure: "not looked up (slice 4 stand-in)"}
}

func pipelineRegisterLines(registerURL, door, onboarding, publicIP, minted string, recorded bool,
	stateFile string, deviceToken, mint []string) []string {
	return nil
}

func pipelineRegistryLoginLines(idpURL, registry, envName, stateFile string) []string { return nil }

func pipelineMintLines(idpURL, envName, stateFile string) []string { return nil }

func pipelineDeviceTokenLines(idpURL, onboardingURL, envName, stateFile string) []string {
	return nil
}

func pipelineDomainLines(domain, environment string, mode config.AcmeMode, email, certificate string,
	projectSlugs, extraSans, dnsLines []string) []string {
	return nil
}

func pipelineDnsLines(domain, address string, publics, privates *api.Listing,
	lookups []pipelineLookupRecord) []string {
	return nil
}

// pipelineRecordsMissing is PipelinePhases.recordsMissing, faithfully: dns-records' tests need it.
func pipelineRecordsMissing(listing api.Listing, domain, address string) []string {
	if !listing.OK() {
		return []string{"the zone was not read: " + listing.Failure}
	}
	missing := []string{}
	registry := pipelineRelativeName(api.EdgeHost(RegistryLabel, domain), domain)
	target := "node." + domain + "."
	if node, ok := pipelineS4Rrset(listing, "node", "A"); !ok {
		missing = append(missing, "no node A record")
	} else if !slices.Contains(node.Values, address) {
		missing = append(missing, "node A holds ["+strings.Join(node.Values, ", ")+"], not "+address)
	}
	if cname, ok := pipelineS4Rrset(listing, registry, "CNAME"); !ok {
		missing = append(missing, "no "+registry+" CNAME record")
	} else if !slices.ContainsFunc(cname.Values, func(v string) bool {
		if !strings.HasSuffix(v, ".") {
			v += "."
		}
		return strings.EqualFold(v, target)
	}) {
		missing = append(missing, registry+" CNAME holds ["+strings.Join(cname.Values, ", ")+"], not "+target)
	}
	return missing
}

// pipelineRecordsToCreate is PipelinePhases.recordsToCreate, faithfully.
func pipelineRecordsToCreate(listing api.Listing, domain, address string) []api.RrSet {
	create := []api.RrSet{}
	if _, ok := pipelineS4Rrset(listing, "node", "A"); !ok {
		create = append(create, api.RrSet{Name: "node", Type: "A", Values: []string{address}})
	}
	registry := pipelineRelativeName(api.EdgeHost(RegistryLabel, domain), domain)
	if _, ok := pipelineS4Rrset(listing, registry, "CNAME"); !ok {
		create = append(create, api.RrSet{Name: registry, Type: "CNAME",
			Values: []string{"node." + domain + "."}})
	}
	return create
}

func pipelineS4Rrset(listing api.Listing, name, typ string) (api.RrSet, bool) {
	for _, rrset := range listing.RrSets {
		if strings.EqualFold(rrset.Name, name) && strings.EqualFold(rrset.Type, typ) {
			return rrset, true
		}
	}
	return api.RrSet{}, false
}

// pipelineRelativeName is PipelinePhases.relativeName.
func pipelineRelativeName(host, domain string) string { return host[:len(host)-len(domain)-1] }

// --- slice 5 (PipelinePhases 3722–4905): this host's target -------------------------------------

// pipelinePublicRegistryHost is PipelinePhases.publicRegistryHost, whose whole body is this.
func pipelinePublicRegistryHost(domain string) string { return api.EdgeHost(RegistryLabel, domain) }

func (p *pipelinePhases) ensureJoined(ctx context.Context, pc engine.PhaseContext, id string) error {
	pc.Log("  (slice 4 stand-in) ensureJoined " + id)
	return nil
}

func (p *pipelinePhases) awaitRegistryThroughTunnel(ctx context.Context, pc engine.PhaseContext,
	registryHost string) error {
	pc.Log("  (slice 4 stand-in) awaitRegistryThroughTunnel " + registryHost)
	return nil
}

// targetLabel is PipelinePhases.targetLabel, faithfully.
func (p *pipelinePhases) targetLabel(_ context.Context) string {
	if p.boot.State.TargetName == "" {
		return p.boot.State.TargetID
	}
	return p.boot.State.TargetName
}

// --- HostOomd and HostBbr (port_rest): host_oomd.go, host_bbr.go ---------------------------------

const (
	HostOomdPressureLimit = "50%"
	HostOomdDropIn        = "50-qits-oomd.conf"
	HostBbrModulesFile    = "/etc/modules-load.d/qits-bbr.conf"
	HostBbrSysctlFile     = "/etc/sysctl.d/90-qits-bbr.conf"
)

var HostOomdOmitUnits = []string{"docker.service", "containerd.service", "ssh.service",
	"systemd-journald.service"}
