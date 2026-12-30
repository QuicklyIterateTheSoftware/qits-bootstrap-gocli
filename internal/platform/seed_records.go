package platform

import (
	"sort"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// The private names a cold boot writes into the public zone itself (qits-3261): the port of
// qits-bootstrap-cli's SeedRecords. Exported names carry the SeedRecords prefix (SeedRecordsNames,
// SeedRecordsPlan, …) so the one package can hold every platform class.
//
// Why. qits-dns is a resolver, so the deployer never hands it --dns: it looks up every name
// through the host's public resolvers, its own idp (idp.qits.<domain>) and qits-events
// (events.qits.<domain>) included. It reads the event log only with an idp bearer, from
// qits-events, and it writes the zone only after it has read the log to the head once. The
// services seed-deployed before it have no --dns either. So on a fresh zone, nothing could resolve
// those names, and nothing would ever write them.
//
// The rule. Every exposure: private application in model.SeedDeployed before qits-dns, and the
// three deployed after it that those services call (SeedRecordsAskedEarly, qits-4838). They have
// no --dns until the train deploys them again, and qits-dns writes nothing before the train
// deploys qits-egress, which its calls to Hetzner go through. Every service created after qits-dns
// resolves through it.
//
// The shape is qits-dns's own (zone.MakePlan and pass.write in qits-dns-service): <host>.qits A
// with the service's VIP on qits-private, qits-exposure=private, TTL 60. qits-dns's full pass then
// finds the record it wants and changes nothing. Its seed pass never switches a type, so it leaves
// the A alone too.
//
// An existing record is treated the way qits-dns treats it: an owned A with another value, label
// or TTL is corrected in place; an owned CNAME at the name (an old public name) is deleted and the
// A created back to back; an unlabelled record is someone else's, and Hetzner refuses the create
// with 409, which is reported and left alone.

const (
	// SeedRecordsResolver is the application that answers private names once it is up.
	SeedRecordsResolver = "dns"

	// SeedRecordsRegistryHost is the registry's host, never one of SeedRecordsNames (qits-3560):
	// dns-records writes registry.qits with this host's address for the seed registry on its 443,
	// and seed-names would write over it. Its own seed deploy moves the record (qits-5772). Excluded
	// by its host, whatever the order of model.SeedDeployed.
	SeedRecordsRegistryHost = "registry"
)

// The narrow slice of api.HetznerZone this file reads. internal/api is ported apart; these are
// its values, restated so that this package does not import it.
const (
	// ZonePrivate is the edge's ownership label value for a private record (HetznerZone.PRIVATE).
	ZonePrivate = "private"
	// ZoneTTL is qits-dns's TTL for every record it writes (zone.TTL, HetznerZone.TTL).
	ZoneTTL = 60
)

// ZoneRRSet is one RRSet: its name relative to the zone (@ for the apex), its type, its values
// and its TTL — HetznerZone.RrSet.
type ZoneRRSet struct {
	Name   string
	Type   string
	Values []string
	TTL    int
}

// SeedRecordsAskedEarly is what qits-projects and qits-workspaces call by name of the services
// deployed after qits-dns.
var SeedRecordsAskedEarly = []string{model.Githost, "system", model.Release}

// SeedRecordsNames is the model names whose record a seed deploy writes: every private entry of
// model.SeedDeployed before SeedRecordsResolver, and SeedRecordsAskedEarly.
func SeedRecordsNames() []string {
	return SeedRecordsNamesOf(model.SeedDeployed)
}

// SeedRecordsNamesOf is SeedRecordsNames for a given seed order, less the registry
// (SeedRecordsRegistryHost) and the services of further projects: their names are not
// <host>.qits. nodes-control, the one there is, has its record from its own seed deploy, the first of
// all (qits-5772).
func SeedRecordsNamesOf(seed []string) []string {
	resolver := seedRecordsIndex(seed, SeedRecordsResolver)
	var names []string
	for _, name := range seed {
		if !(resolver < 0 || seedRecordsIndex(seed, name) < resolver ||
			seedRecordsIndex(SeedRecordsAskedEarly, name) >= 0) {
			continue
		}
		if !model.PrivateExposure(name) || SeedRecordsRegistry(name) || model.ProjectOf(name) != model.Project {
			continue
		}
		names = append(names, name)
	}
	return names
}

func seedRecordsIndex(list []string, value string) int {
	for i, entry := range list {
		if entry == value {
			return i
		}
	}
	return -1
}

// SeedRecordsRegistry is whether name serves the registry's host, declared or by its label.
func SeedRecordsRegistry(name string) bool {
	if SeedRecordsHostLabel(name) == SeedRecordsRegistryHost {
		return true
	}
	registry, ok := model.NameOfLabel(SeedRecordsRegistryHost)
	return ok && name == registry
}

// SeedRecordsWanted is whether a seed deploy of name writes its record.
func SeedRecordsWanted(name string) bool {
	return seedRecordsIndex(SeedRecordsNames(), name) >= 0
}

// SeedRecordsHostLabel is the host label the deployer serves name at: the declared host, else the
// derived one.
func SeedRecordsHostLabel(name string) string {
	if host, ok := model.DeclaredHosts[name]; ok {
		return host
	}
	return model.BrowserLabel(name)
}

// SeedRecordsRelativeName is the record's name relative to the zone, as qits-dns writes it:
// <host>.qits.
//
// nodes-control's is its project's own host (qits-5772): nodes.
func SeedRecordsRelativeName(name string) string {
	if name == model.NodesControl {
		return model.ProjectOf(name)
	}
	return SeedRecordsHostLabel(name) + "." + model.Project
}

// SeedRecordsOwned is one owned RRSet at the name, with its ownership label's value.
type SeedRecordsOwned struct {
	RRSet    ZoneRRSet
	Exposure string
}

// SeedRecordsAction is one write, in order.
type SeedRecordsAction int

const (
	SeedRecordsCreate SeedRecordsAction = iota
	SeedRecordsSetRecords
	SeedRecordsSetExposure
	SeedRecordsChangeTTL
	SeedRecordsDelete
)

// String is the Java enum constant's name.
func (a SeedRecordsAction) String() string {
	return [...]string{"CREATE", "SET_RECORDS", "SET_EXPOSURE", "CHANGE_TTL", "DELETE"}[a]
}

// SeedRecordsStep is one step: the action, the type it acts on, and the values a create or set
// writes.
type SeedRecordsStep struct {
	Action SeedRecordsAction
	Type   string
	Values []string
}

// SeedRecordsPlan is what makes relative hold A <vip> in qits-dns's shape, from the owned RRSets
// the zone lists: nothing when it does already.
func SeedRecordsPlan(owned []SeedRecordsOwned, relative, vip string) []SeedRecordsStep {
	var steps []SeedRecordsStep
	var address *SeedRecordsOwned
	var cnames []SeedRecordsOwned
	for i := range owned {
		candidate := owned[i]
		if !strings.EqualFold(candidate.RRSet.Name, relative) {
			continue
		}
		if strings.EqualFold(candidate.RRSet.Type, "A") {
			address = &owned[i]
		} else if strings.EqualFold(candidate.RRSet.Type, "CNAME") {
			cnames = append(cnames, candidate)
		}
	}
	if address != nil {
		if address.Exposure != ZonePrivate {
			steps = append(steps, SeedRecordsStep{SeedRecordsSetExposure, "A", []string{}})
		}
		if !seedRecordsSame(address.RRSet.Values, []string{vip}) {
			steps = append(steps, SeedRecordsStep{SeedRecordsSetRecords, "A", []string{vip}})
		}
		if address.RRSet.TTL != ZoneTTL {
			steps = append(steps, SeedRecordsStep{SeedRecordsChangeTTL, "A", []string{}})
		}
		return steps
	}
	// A CNAME cannot stand beside an A: qits-dns switches the type with a delete and a create back
	// to back, and so does this.
	for range cnames {
		steps = append(steps, SeedRecordsStep{SeedRecordsDelete, "CNAME", []string{}})
	}
	return append(steps, SeedRecordsStep{SeedRecordsCreate, "A", []string{vip}})
}

func seedRecordsSame(a, b []string) bool {
	return strings.Join(seedRecordsNormalised(a), "\x00") == strings.Join(seedRecordsNormalised(b), "\x00")
}

func seedRecordsNormalised(values []string) []string {
	set := map[string]bool{}
	for _, value := range values {
		set[strings.ToLower(strings.TrimSpace(value))] = true
	}
	out := make([]string, 0, len(set))
	for value := range set {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}
