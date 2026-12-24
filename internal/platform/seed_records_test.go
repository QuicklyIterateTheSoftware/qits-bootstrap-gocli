
package platform

import (
	"reflect"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// The private names a cold boot writes before qits-dns answers (qits-3261): which, under what
// name, and what makes the zone hold qits-dns's own shape.

const seedRecordsTestVIP = "10.231.8.206"

func seedRecordsOwnedOf(name, recordType, value, exposure string, ttl int) SeedRecordsOwned {
	return SeedRecordsOwned{RRSet: ZoneRRSet{Name: name, Type: recordType, Values: []string{value}, TTL: ttl},
		Exposure: exposure}
}

// Derived, not listed: every private seed deploy before qits-dns. Today that is the idp and
// qits-events, which qits-dns needs to read the log, and the three deployed between them — and the
// three later ones that qits-projects and qits-workspaces call (qits-4838).
func TestSeedRecordsTheNamesAreThePrivateSeedDeploysBeforeQitsDns(t *testing.T) {
	want := []string{"idp", model.Certificates, model.Projects, model.Workspaces, model.Events,
		model.Githost, "system", model.Release}
	if got := SeedRecordsNames(); !reflect.DeepEqual(got, want) {
		t.Fatalf("names = %v, want %v", got, want)
	}
	resolver := seedRecordsIndex(model.SeedDeployed, SeedRecordsResolver)
	if resolver <= 0 {
		t.Fatalf("resolver index = %d", resolver)
	}
	for _, name := range SeedRecordsNames() {
		if !((seedRecordsIndex(model.SeedDeployed, name) < resolver ||
			seedRecordsIndex(SeedRecordsAskedEarly, name) >= 0) && model.PrivateExposure(name)) {
			t.Errorf("%s is no private seed deploy before qits-dns nor asked early", name)
		}
	}
	if SeedRecordsWanted("dns") || SeedRecordsWanted("mirror") {
		t.Error("dns or mirror is wanted")
	}
}

// Never the registry (qits-3560): dns-records owns registry.qits, so even a seed order that put
// the registry before qits-dns writes no record for it.
func TestSeedRecordsTheRegistryIsNeverWrittenWhateverTheOrder(t *testing.T) {
	var registries []string
	for _, name := range model.Core {
		if SeedRecordsRegistry(name) {
			registries = append(registries, name)
		}
	}
	if len(registries) == 0 {
		t.Fatal("no registry in Core")
	}
	reordered := append(append([]string(nil), registries...), model.SeedDeployed...)
	names := SeedRecordsNamesOf(reordered)
	if !reflect.DeepEqual(names, SeedRecordsNames()) {
		t.Fatalf("reordered names = %v, want %v", names, SeedRecordsNames())
	}
	for _, name := range names {
		if seedRecordsIndex(registries, name) >= 0 {
			t.Errorf("%s is a registry", name)
		}
		if SeedRecordsRelativeName(name) == "registry.qits" {
			t.Errorf("%s writes registry.qits", name)
		}
	}
}

// The name relative to the zone is the host the deployer serves, under the project qits.
func TestSeedRecordsTheNameIsTheServedHostUnderQits(t *testing.T) {
	for name, want := range map[string]string{
		"idp": "idp.qits", "events": "events.qits", model.Workspaces: "workspaces.qits",
	} {
		if got := SeedRecordsRelativeName(name); got != want {
			t.Errorf("relativeName(%s) = %s, want %s", name, got, want)
		}
	}
}

func TestSeedRecordsPlan(t *testing.T) {
	vip := seedRecordsTestVIP
	cases := []struct {
		name  string
		owned []SeedRecordsOwned
		want  []SeedRecordsStep
	}{
		{"an empty zone gets the address created", nil,
			[]SeedRecordsStep{{SeedRecordsCreate, "A", []string{vip}}}},
		{"the right record gets nothing", []SeedRecordsOwned{
			seedRecordsOwnedOf("IDP.qits", "A", vip, "private", 60),
			seedRecordsOwnedOf("events.qits", "A", "10.231.8.214", "private", 60)}, nil},
		{"an owned address is corrected in place", []SeedRecordsOwned{
			seedRecordsOwnedOf("idp.qits", "A", "10.231.1.1", "public", 3600)},
			[]SeedRecordsStep{{SeedRecordsSetExposure, "A", []string{}},
				{SeedRecordsSetRecords, "A", []string{vip}}, {SeedRecordsChangeTTL, "A", []string{}}}},
		{"an owned cname is deleted before the create", []SeedRecordsOwned{
			seedRecordsOwnedOf("idp.qits", "CNAME", "node.qits-dev.eu.", "public", 60)},
			[]SeedRecordsStep{{SeedRecordsDelete, "CNAME", []string{}},
				{SeedRecordsCreate, "A", []string{vip}}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := SeedRecordsPlan(c.owned, "idp.qits", vip); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("plan = %v, want %v", got, c.want)
			}
		})
	}
}
