package graph

import (
	"reflect"
	"testing"
)

// .gitmodules, read for two facts: where a submodule sits and which repository it is.
//
// The name comes off the URL rather than the section header, and both url spellings this platform
// uses have to give the same answer — the wrapper writes them relative and the service
// repositories absolute.

func TestGitmodulesParse(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    []Submodule
	}{
		{
			name: "a service repository's webui submodule is read as a path and a repository name",
			content: "[submodule \"qits-artifacts-frontend\"]\n\tpath = service/src/main/webui\n" +
				"\turl = https://github.com/QuicklyIterateTheSoftware/qits-artifacts-frontend.git\n" +
				"\tignore = all\n\tupdate = merge\n\tbranch = main\n",
			want: []Submodule{{Entry: "qits-artifacts-frontend", Path: "service/src/main/webui",
				URL: "https://github.com/QuicklyIterateTheSoftware/qits-artifacts-frontend.git", Name: "qits-artifacts-frontend"}},
		},
		{
			// The wrapper's own spelling: relative, resolved against its origin, and the same basename.
			name:    "a relative url names the same repository as an absolute one",
			content: "[submodule \"qits-ci-service\"]\n\tpath = components/qits-ci/qits-ci-service\n\turl = ../qits-ci-service.git\n",
			want: []Submodule{{Entry: "qits-ci-service", Path: "components/qits-ci/qits-ci-service",
				URL: "../qits-ci-service.git", Name: "qits-ci-service"}},
		},
		{
			// A wrapper declares dozens, and each one is a pin of its own; a submodule at the
			// repository root has no directory above it.
			name: "every submodule of a multi-entry file is read in file order",
			content: "[submodule \"one\"]\n\tpath = components/a/one\n\turl = ../one.git\n" +
				"[submodule \"two\"]\n\tpath = components/b/two\n\turl = ../two.git\n" +
				"[submodule \"three\"]\n\tpath = three\n\turl = ../three.git\n",
			want: []Submodule{
				{Entry: "one", Path: "components/a/one", URL: "../one.git", Name: "one"},
				{Entry: "two", Path: "components/b/two", URL: "../two.git", Name: "two"},
				{Entry: "three", Path: "three", URL: "../three.git", Name: "three"},
			},
		},
		{
			// THE ENTRY NAME IS NOT THE REPOSITORY. A rename leaves the section behind, and the
			// url is what a clone actually resolves.
			name:    "the name comes off the url and not off the section header",
			content: "[submodule \"qits-spa-artifacts\"]\n\tpath = service/src/main/webui\n\turl = ../qits-artifacts-frontend.git\n",
			want: []Submodule{{Entry: "qits-spa-artifacts", Path: "service/src/main/webui",
				URL: "../qits-artifacts-frontend.git", Name: "qits-artifacts-frontend"}},
		},
		{
			// TOLERANT, and deliberately so: what parses is used and the rest is dropped.
			name: "a broken file yields whatever parsed rather than nothing at all",
			content: "this line belongs to no section\n" +
				"[submodule \"no-url\"]\n\tpath = components/x/no-url\n" +
				"[submodule \"no-path\"]\n\turl = ../no-path.git\n" +
				"[submodule \"empty-url\"]\n\tpath = components/x/empty\n\turl =\n" +
				"[not-a-submodule \"core\"]\n\tpath = whatever\n\turl = ../whatever.git\n" +
				"[submodule \"good\"]\n\tpath = components/good/good   # trailing comment\n\turl = ../good.git\n",
			want: []Submodule{{Entry: "good", Path: "components/good/good", URL: "../good.git", Name: "good"}},
		},
		{name: "an empty file is no submodules", content: "", want: nil},
		{name: "a blank and commented file is no submodules", content: "   \n\n# nothing here\n", want: nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ParseGitmodules(c.content)
			if len(got) == 0 && len(c.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestGitmodulesRepositoryName(t *testing.T) {
	cases := []struct{ url, want string }{
		{"../qits-docs-frontend", "qits-docs-frontend"},
		{"../qits-docs-frontend.git/", "qits-docs-frontend"},
		{"git@githost:qits/qits-docs-frontend.git", "qits-docs-frontend"},
		// Java's null; Go's empty string.
		{"", ""},
	}
	for _, c := range cases {
		if got := SubmoduleRepositoryName(c.url); got != c.want {
			t.Errorf("%q: got %q, want %q", c.url, got, c.want)
		}
	}
}
