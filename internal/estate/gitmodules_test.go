package estate

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// The wrapper's own account of where its repositories sit. It is the authority the name-derived
// layout used to stand in for, and the reason a reorganised wrapper needs no release of this CLI
// to be followed.

func TestGitModulesLookups(t *testing.T) {
	cases := []struct {
		name     string
		text     string
		paths    map[string]string // repo -> path it is found at
		declared []string
	}{
		{
			name: "an entry is found by its name",
			text: `[submodule "qits-ci"]
	path = services/qits-ci
	url = ../qits-ci.git
	ignore = all
	branch = main
	update = merge
[submodule "qits-spa-ci"]
	path = frontends/qits-spa-ci
	url = ../qits-spa-ci.git
`,
			paths: map[string]string{"qits-ci": "services/qits-ci", "qits-spa-ci": "frontends/qits-spa-ci"},
		},
		{
			// The component layout, which is the whole reason this type exists. A component is
			// not derivable from a repository's name — qits-spa-ci belongs to qits-ci — so nothing
			// but the file can say where a repository sits.
			name: "a component path is read back whole",
			text: `[submodule "qits-ci"]
	path = components/qits-ci/qits-ci
	url = ../qits-ci.git
[submodule "qits-spa-ci"]
	path = components/qits-ci/qits-spa-ci
	url = ../qits-spa-ci.git
`,
			paths:    map[string]string{"qits-ci": "components/qits-ci/qits-ci", "qits-spa-ci": "components/qits-ci/qits-spa-ci"},
			declared: []string{"components/qits-ci/qits-ci", "components/qits-ci/qits-spa-ci"},
		},
		{
			// The entry git leaves when somebody adds a submodule without --name: the name is the
			// whole path. The wrapper's convention is the bare repository name, but a checkout
			// carrying one of these still has to resolve, so the path's last segment answers too.
			name: "a full-path-named entry is still found by its repository",
			text: `[submodule "components/qits-ci/qits-spa-ci"]
	path = components/qits-ci/qits-spa-ci
	url = ../qits-spa-ci.git
`,
			paths: map[string]string{"qits-spa-ci": "components/qits-ci/qits-spa-ci"},
		},
		{
			// The wrapper of 2026-08-30 really carries these. Four entries are named for a rename
			// that has not happened — qits-events is declared as qits-platform-events — so the
			// name and the path both miss and the URL is the only honest answer. The name still
			// answers for itself, so nothing that used it stops working.
			name: "an entry named for a rename that has not happened is found by its url",
			text: `[submodule "qits-platform-events"]
	path = services/qits-platform-events
	url = ../qits-events.git
	ignore = all
`,
			paths: map[string]string{"qits-events": "services/qits-platform-events",
				"qits-platform-events": "services/qits-platform-events"},
		},
		{
			// An absolute url is read the same way, and a trailing slash is not a repository name.
			name: "a url is read down to its repository",
			text: `[submodule "whatever"]
	path = components/qits-ci/qits-ci
	url = https://github.com/QuicklyIterateTheSoftware/qits-ci.git
`,
			paths: map[string]string{"qits-ci": "components/qits-ci/qits-ci"},
		},
		{
			// Comments and blank lines are the file's, not this parser's business.
			name: "comments and strays are ignored",
			text: `# the wrapper's submodules
; another comment syntax git accepts

[submodule "qits-ci"]
	path = services/qits-ci
`,
			paths:    map[string]string{"qits-ci": "services/qits-ci"},
			declared: []string{"services/qits-ci"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			modules := ParseGitModules(c.text)
			if modules.IsEmpty() {
				t.Fatal("nothing declared")
			}
			for repo, want := range c.paths {
				if got, ok := modules.Path(repo); !ok || got != want {
					t.Errorf("%s: got %q %v, want %q", repo, got, ok, want)
				}
				if !modules.Declares(repo) {
					t.Errorf("%s is not declared", repo)
				}
			}
			if c.declared != nil && !reflect.DeepEqual(modules.DeclaredPaths(), c.declared) {
				t.Errorf("declared %v", modules.DeclaredPaths())
			}
			if modules.Declares("qits-nothing") {
				t.Error("qits-nothing is declared")
			}
		})
	}
}

func TestGitModulesDeclareNothing(t *testing.T) {
	cases := map[string]GitModules{
		// A section with no path declares no submodule, whatever else it carries.
		"a section with no path": ParseGitModules("[submodule \"qits-ci\"]\n\turl = ../qits-ci.git\n"),
		// A path before any section belongs to nothing, and is not a declaration.
		"a path with no section":    ParseGitModules("path = services/qits-ci\n"),
		"a missing wrapper":         GitModulesOf(filepath.Join(t.TempDir(), "no-such-wrapper")),
		"a wrapper with no file":    GitModulesOf(t.TempDir()),
		"no wrapper at all":         GitModulesOf(""),
		"nothing declared, by name": NoGitModules(),
	}
	for name, modules := range cases {
		t.Run(name, func(t *testing.T) {
			if !modules.IsEmpty() {
				t.Fatalf("declares %v", modules.DeclaredPaths())
			}
			if _, ok := modules.Path("qits-ci"); ok {
				t.Fatal("qits-ci has a path")
			}
		})
	}
}

func TestGitModulesTheFileIsReadFromTheWrapperRoot(t *testing.T) {
	wrapper := filepath.Join(t.TempDir(), "qits-qits")
	if err := os.MkdirAll(wrapper, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wrapper, GitModulesFile), []byte(`[submodule "qits-artifacts"]
	path = components/qits-artifacts/qits-artifacts
	url = ../qits-artifacts.git
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if !GitModulesOf(wrapper).DeclaresAny([]string{"qits-artifacts"}) {
		t.Error("qits-artifacts is not declared")
	}
	if GitModulesOf(wrapper).DeclaresAny([]string{"qits-elsewhere"}) {
		t.Error("qits-elsewhere is declared")
	}
}

// Defense-in-depth (qits-3743): any submodule carrying the archived_ prefix is skipped even if a
// wrapper checkout still lists it, while normal repositories stay included.
func TestGitModulesArchivedSubmodulesAreExcluded(t *testing.T) {
	modules := ParseGitModules(`[submodule "qits-ci-service"]
	path = components/qits-ci/qits-ci-service
	url = ../qits-ci-service.git
[submodule "archived_qits-legacy-service"]
	path = components/qits-legacy/archived_qits-legacy-service
	url = ../archived_qits-legacy-service.git
[submodule "qits-retired-service"]
	path = components/qits-retired/qits-retired-service
	url = ../archived_qits-retired-service.git
[submodule "archived_qits-stale-url"]
	path = components/qits-stale/qits-stale-url
	url = ../qits-stale-url.git
[submodule "qits-archived-helper"]
	path = components/qits-helper/qits-archived-helper
	url = ../qits-archived-helper.git
`)
	if got := modules.Repositories(); !reflect.DeepEqual(got, []string{"qits-ci-service", "qits-archived-helper"}) {
		t.Errorf("repositories %v", got)
	}
	if got := modules.DeclaredPaths(); !reflect.DeepEqual(got, []string{
		"components/qits-ci/qits-ci-service", "components/qits-helper/qits-archived-helper"}) {
		t.Errorf("paths %v", got)
	}
	for _, repo := range []string{"archived_qits-legacy-service", "qits-retired-service", "qits-stale-url"} {
		if modules.Declares(repo) {
			t.Errorf("%s is declared", repo)
		}
	}
}
