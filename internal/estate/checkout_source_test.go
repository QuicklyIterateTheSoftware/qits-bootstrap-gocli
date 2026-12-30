package estate

import (
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"reflect"
	"slices"
	"sort"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/graph"
)

func npmPin(name, version, manifestPath, location string) graph.Pin {
	return graph.Pin{Coordinate: graph.Coordinate{Ecosystem: graph.NPM, Name: name}, Version: version,
		ManifestPath: manifestPath, Location: location}
}

// MergePins, apart from a RepositoryFiles — the dedupe that makes the pin reading robust to the
// manifest reader resolving pnpm-locked npm coordinates itself: when it does, this is what stops
// Lockless from doubling them.
func TestCheckoutSourceMergePins(t *testing.T) {
	resolvedDev := npmPin("@qits/angular", "2026.1103.125108", "package.json", "devDependencies")
	resolved := npmPin("@qits/angular", "2026.1103.125108", "package.json", "dependencies")
	cases := []struct {
		name     string
		resolved []graph.Pin
		lockless []graph.Pin
		want     []graph.Pin
	}{
		{
			// The library's own resolution wins; the lockless range is not added beside it.
			name:     "a lockless pin already resolved is dropped",
			resolved: []graph.Pin{resolvedDev},
			lockless: []graph.Pin{npmPin("@qits/angular", "^2026.1.0", "package.json", "devDependencies")},
			want:     []graph.Pin{resolvedDev},
		},
		{
			// The whole-repository case: nothing resolved, so lockless covers everything.
			name:     "a lockless pin of an unresolved coordinate is kept",
			resolved: []graph.Pin{resolved},
			lockless: []graph.Pin{npmPin("@qits/qits-ui-components", "^2026.1.0", "package.json", "devDependencies")},
			want: []graph.Pin{resolved,
				npmPin("@qits/qits-ui-components", "^2026.1.0", "package.json", "devDependencies")},
		},
		{
			// The manifest path is part of the key: a pin from another manifest is its own pin.
			name:     "the same coordinate at a different manifest is not a duplicate",
			resolved: []graph.Pin{resolved},
			lockless: []graph.Pin{npmPin("@qits/angular", "^2026.1.0", "harness/package.json", "devDependencies")},
			want: []graph.Pin{resolved,
				npmPin("@qits/angular", "^2026.1.0", "harness/package.json", "devDependencies")},
		},
		{
			name:     "no lockless pins leaves resolved as is",
			resolved: []graph.Pin{resolved},
			want:     []graph.Pin{resolved},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := MergePins(c.resolved, c.lockless); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

type scriptedCheckouts struct {
	t          *testing.T
	gitmodules string
	files      map[string]graph.RepositoryFiles
}

func (s scriptedCheckouts) Gitmodules() (string, error) { return s.gitmodules, nil }

func (s scriptedCheckouts) Files(submodule graph.Submodule) (graph.RepositoryFiles, error) {
	files, ok := s.files[submodule.Name]
	if !ok {
		s.t.Fatalf("archived submodule should never be read: %+v", submodule)
	}
	return files, nil
}

// Defense-in-depth (qits-3743): an archived_ submodule entry still present in .gitmodules is
// skipped before its checkout is read, so CheckoutProjectSource, Estate and BootOrder all exclude
// it while normal repositories stay included.
func TestCheckoutSourceArchivedSubmodulesAreExcludedFromProjectSourceAndEstate(t *testing.T) {
	checkouts := scriptedCheckouts{t: t, gitmodules: `[submodule "qits-toggles-goservice"]
	path = components/qits-toggles/qits-toggles-goservice
	url = ../qits-toggles-goservice.git
[submodule "archived_qits-legacy-service"]
	path = components/qits-legacy/archived_qits-legacy-service
	url = ../archived_qits-legacy-service.git
[submodule "qits-observability-service"]
	path = components/qits-observability/qits-observability-service
	url = ../archived_qits-observability-service.git
[submodule "archived_qits-stt-service"]
	path = components/qits-stt/qits-stt-service
	url = ../qits-stt-service.git
[submodule "qits-coding-agents"]
	path = components/qits-agents/qits-coding-agents
	url = ../qits-coding-agents.git
`, files: map[string]graph.RepositoryFiles{
		"qits-toggles-goservice": memoryFiles{},
		"qits-coding-agents":     memoryFiles{},
	}}

	source, err := ReadCheckouts(checkouts)
	if err != nil {
		t.Fatal(err)
	}
	estate, err := DeriveEstate(checkouts)
	if err != nil {
		t.Fatal(err)
	}

	if got := source.Repositories(); !reflect.DeepEqual(got, []string{"qits-coding-agents", "qits-toggles-goservice"}) {
		t.Errorf("repositories %v", got)
	}
	sorted := func(list []string) []string {
		list = append([]string(nil), list...)
		sort.Strings(list)
		return list
	}
	want := []string{"coding-agents", "toggles-goservice"}
	if got := sorted(estate.Repos()); !reflect.DeepEqual(got, want) {
		t.Errorf("repos %v", got)
	}
	if got := sorted(estate.Order.Pushes); !reflect.DeepEqual(got, want) {
		t.Errorf("pushes %v", got)
	}
	if len(estate.Order.Deploys) != 0 || len(estate.Order.Unnamed) != 0 {
		t.Errorf("deploys %v, unnamed %v", estate.Order.Deploys, estate.Order.Unnamed)
	}
}

// The estate fixture, derived as Estate: the seed's applications agree with the model, and what
// is read off it answers by model name.
func TestEstateOverTheFixture(t *testing.T) {
	estate, err := DeriveEstate(Fixture(estateDir))
	if err != nil {
		t.Fatal(err)
	}
	if got := estate.Application("oci-postgresql"); got != "qits-oci-postgresql-private" {
		t.Errorf("oci-postgresql deploys as %s", got)
	}
	if got := estate.Application("no-such-name"); got != "qits-no-such-name" {
		t.Errorf("an unknown name keeps the model's application, not %s", got)
	}
	if !estate.CarriesVersionIdentity("oci") || !estate.CarriesVersionIdentity(model.Githost) {
		t.Error("a replay and a deploy carry version identity")
	}
	if estate.CarriesVersionIdentity("spa-idp") {
		t.Error("a frontend carries no version identity")
	}
	sources := estate.SourceRepos()
	tail := slices.Concat(model.ReadOnlyRepos, model.SupersededRepos)
	if !slices.Equal(sources[len(sources)-len(tail):], tail) {
		t.Errorf("the read-only repositories come last: %v", sources)
	}
	if producer := estate.Producers(graph.Go)["qits-integrations-golib"]; producer != "integrations-golib" {
		t.Errorf("qits-integrations-golib is published by %q", producer)
	}
}
