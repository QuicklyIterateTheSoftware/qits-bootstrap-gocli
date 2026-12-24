package estate

import (
	"reflect"
	"sort"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/graph"
)

// gitlinkSource is repositories pinning each other's gitlinks, deploying as given — BootOrderTest's
// Source.
type gitlinkSource struct {
	gitlinks    map[string][]string
	deployments map[string]graph.Deployment
	produces    map[string][]graph.Coordinate
	pins        map[string][]graph.Pin
}

func (s gitlinkSource) Repositories() []string {
	var names []string
	for name := range s.gitlinks {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (s gitlinkSource) Consumes(repository string) []graph.Pin {
	all := append([]graph.Pin(nil), s.pins[repository]...)
	for _, upstream := range s.gitlinks[repository] {
		all = append(all, graph.Pin{Coordinate: graph.Coordinate{Ecosystem: graph.Gitlink, Name: upstream},
			Version: "abc123", ManifestPath: ".gitmodules", Location: "gitlink:" + upstream})
	}
	return all
}

func (s gitlinkSource) Produces(repository string) []graph.Coordinate { return s.produces[repository] }

func (s gitlinkSource) Deployment(repository string) (graph.Deployment, bool) {
	deployment, ok := s.deployments[repository]
	return deployment, ok
}

func mustGraph(t *testing.T, source graph.ProjectSource) *graph.ProjectGraph {
	t.Helper()
	g, err := graph.Of(source, ResourceProviders)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestBootOrderRefusals(t *testing.T) {
	cases := []struct {
		name   string
		source gitlinkSource
		rules  []Rule
		want   string
	}{
		{
			name:   "a gitlink cycle is refused naming both members",
			source: gitlinkSource{gitlinks: map[string][]string{"qits-a": {"qits-b"}, "qits-b": {"qits-a"}}},
			rules:  Rules,
			want:   "dependency cycle: qits-a, qits-b",
		},
		{
			name: "a cycle among the cutover rules is refused naming it",
			source: gitlinkSource{
				gitlinks: map[string][]string{"qits-a": nil, "qits-b": nil},
				deployments: map[string]graph.Deployment{
					"qits-a": {Application: "qits-a"}, "qits-b": {Application: "qits-b"}},
			},
			rules: []Rule{{"a", "b", "one"}, {"b", "a", "two"}},
			want:  "deploy order cycle: qits-a, qits-b",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := DeriveBootOrderWith(mustGraph(t, c.source), c.source, c.rules)
			if err == nil || err.Error() != c.want {
				t.Fatalf("got %v, want %q", err, c.want)
			}
		})
	}
}

func TestBootOrderAReplayNeedsAReleasePinFromAnotherRepository(t *testing.T) {
	lib := graph.Coordinate{Ecosystem: graph.Maven, Name: "eu.wohlben.qits:qits-lib"}
	snap := graph.Coordinate{Ecosystem: graph.Maven, Name: "eu.wohlben.qits:qits-snap"}
	source := gitlinkSource{
		gitlinks:    map[string][]string{"qits-lib-javalib": nil, "qits-snap-javalib": nil, "qits-x-service": nil},
		deployments: map[string]graph.Deployment{"qits-x-service": {Application: "qits-x"}},
		produces:    map[string][]graph.Coordinate{"qits-lib-javalib": {lib}, "qits-snap-javalib": {snap}},
		pins: map[string][]graph.Pin{"qits-x-service": {
			{Coordinate: lib, Version: "2026.1105.103222", ManifestPath: "pom.xml", Location: "x"},
			{Coordinate: snap, Version: "1.0.0-SNAPSHOT", ManifestPath: "pom.xml", Location: "y"},
		}},
	}
	order, err := DeriveBootOrder(mustGraph(t, source), source)
	if err != nil {
		t.Fatal(err)
	}
	// Model names: a qits- repository with no repositories entry is its bare name.
	want := BootOrder{Pushes: []string{"lib-javalib", "snap-javalib"}, Replays: []string{"lib-javalib"},
		Deploys: []string{"x-service"}}
	assertOrder(t, order, want)
}

// Only a name outside the qits- grammar has no model name, and it keeps its own.
func TestBootOrderARepositoryWithNoModelNameIsListedUnderItsOwn(t *testing.T) {
	source := gitlinkSource{gitlinks: map[string][]string{"vendored-lib": nil}}
	order, err := DeriveBootOrder(mustGraph(t, source), source)
	if err != nil {
		t.Fatal(err)
	}
	assertOrder(t, order, BootOrder{Pushes: []string{"vendored-lib"}, Unnamed: []string{"vendored-lib"}})
}

func TestBootOrderReleaseVersionsAreCalver(t *testing.T) {
	for version, want := range map[string]bool{
		"2026.1105.103222": true, "2026.905.92439": true, "1.0.0-SNAPSHOT": false, "latest": false,
	} {
		if got := ReleaseVersion.MatchString(version); got != want {
			t.Errorf("%s: got %v, want %v", version, got, want)
		}
	}
}

func TestBootOrderInternalIsMaintenancesNameRule(t *testing.T) {
	cases := []struct {
		ecosystem graph.Ecosystem
		name      string
		want      bool
	}{
		{graph.Maven, "eu.wohlben.qits:qits-ci", true},
		{graph.Maven, "eu.wohlben.qits.x:y", true},
		{graph.Maven, "eu.wohlben.qitsy:y", false},
		{graph.NPM, "@qits/angular", true},
		{graph.NPM, "@angular/core", false},
		{graph.Docker, "qits/workspace", true},
		{graph.Docker, "library/postgres", false},
		{graph.Gitlink, "anything", true},
	}
	for _, c := range cases {
		if got := Internal(c.ecosystem, c.name); got != c.want {
			t.Errorf("%s %s: got %v, want %v", c.ecosystem, c.name, got, c.want)
		}
	}
}

func TestBootOrderAPackageJSONWithNoLockIsPinnedByNameAndRange(t *testing.T) {
	tree := map[string]string{"package.json": `{"dependencies": {"@qits/angular": "2026.1103.125108", "rxjs": "^7"},
 "devDependencies": {"@qits/ci-golden-masters": "2026.1018.180637"},
 "peerDependencies": {"@qits/peer": "1"}}`}
	pins, err := Lockless(memoryFiles(tree))
	if err != nil {
		t.Fatal(err)
	}
	want := []graph.Pin{
		{Coordinate: graph.Coordinate{Ecosystem: graph.NPM, Name: "@qits/angular"}, Version: "2026.1103.125108",
			ManifestPath: "package.json", Location: "dependencies"},
		{Coordinate: graph.Coordinate{Ecosystem: graph.NPM, Name: "@qits/ci-golden-masters"},
			Version: "2026.1018.180637", ManifestPath: "package.json", Location: "devDependencies"},
	}
	if !reflect.DeepEqual(pins, want) {
		t.Fatalf("got %+v, want %+v", pins, want)
	}

	tree["package-lock.json"] = "{}"
	pins, err = Lockless(memoryFiles(tree))
	if err != nil || len(pins) != 0 {
		t.Fatalf("a lock is the manifest reader's: got %+v, %v", pins, err)
	}
}

// memoryFiles is a tree in memory, its paths sorted, with no gitlinks.
type memoryFiles map[string]string

func (m memoryFiles) Read(path string) (string, bool, error) {
	content, ok := m[path]
	return content, ok, nil
}

func (m memoryFiles) Paths() ([]string, error) {
	var paths []string
	for path := range m {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths, nil
}

func (m memoryFiles) Gitlinks() (map[string]string, error) { return map[string]string{}, nil }

func assertOrder(t *testing.T, got, want BootOrder) {
	t.Helper()
	check := func(what string, got, want []string) {
		if len(got) == 0 && len(want) == 0 {
			return
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v, want %v", what, got, want)
		}
	}
	check("pushes", got.Pushes, want.Pushes)
	check("replays", got.Replays, want.Replays)
	check("deploys", got.Deploys, want.Deploys)
	check("unnamed", got.Unnamed, want.Unnamed)
}
