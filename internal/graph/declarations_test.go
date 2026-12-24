package graph

import (
	"reflect"
	"strings"
	"testing"
)

func TestDeploymentParse(t *testing.T) {
	cases := []struct {
		name    string
		content func(t *testing.T) string
		want    Deployment
	}{
		{
			// Colons and commas inside the values, long comment blocks between the keys.
			name:    "the artifacts service deploys as qits-artifacts with a database and a client",
			content: func(t *testing.T) string { return javalibEstate(t, "qits-artifacts-service", "deployments.yml") },
			want:    Deployment{"qits-artifacts", []string{"postgresql:db", "idp:client"}},
		},
		{
			// A three-segment resource keeps its colons.
			name:    "the ci service declares two databases",
			content: func(t *testing.T) string { return javalibEstate(t, "qits-ci-service", "deployments.yml") },
			want: Deployment{"qits-ci", []string{"postgresql:db", "postgresql:eventstream:qits_ci_eventstream",
				"idp:client"}},
		},
		{name: "absent keys are no application and no resources", content: func(*testing.T) string { return "routes: /ci\n" }},
		{name: "an empty file is no application and no resources", content: func(*testing.T) string { return "" }},
		{
			name:    "resources are split on commas and trimmed",
			content: func(*testing.T) string { return "application: qits-x\nresources:  postgresql:db ,idp:client ,\n" },
			want:    Deployment{"qits-x", []string{"postgresql:db", "idp:client"}},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := ParseDeployment(c.content(t))
			if err != nil {
				t.Fatal(err)
			}
			if got.Application != c.want.Application || len(got.Resources) != len(c.want.Resources) ||
				(len(got.Resources) > 0 && !reflect.DeepEqual(got.Resources, c.want.Resources)) {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestDeploymentListWhereAStringBelongsIsRefused(t *testing.T) {
	if _, err := ParseDeployment("resources:\n  - postgresql:db\n"); err == nil {
		t.Fatal("no refusal")
	}
}

func TestReleaseArtifacts(t *testing.T) {
	cases := []struct {
		name    string
		content func(t *testing.T) string
		want    []DeclaredArtifact
	}{
		{
			name:    "a maven library declares one jar",
			content: func(t *testing.T) string { return javalibEstate(t, "qits-containers-javalib", "release.yml") },
			want:    []DeclaredArtifact{{"maven", "eu.wohlben.qits:qits-containers-driver", ""}},
		},
		{
			// The image coordinate is the declared one, not the repository's name.
			name:    "an oci repository declares its image behind a wall of comments",
			content: func(t *testing.T) string { return javalibEstate(t, "qits-database-oci", "release.yml") },
			want:    []DeclaredArtifact{{"docker", "qits/qits-oci-postgresql", ""}},
		},
		{
			// contracts:, userflows: and a release: slot with a block script around the list do
			// not matter.
			name:    "a service declares its image and its docs",
			content: func(t *testing.T) string { return javalibEstate(t, "qits-ci-service", "release.yml") },
			want:    []DeclaredArtifact{{"docker", "qits/qits-ci", ""}, {"docs", "@apidocs/qits-ci", ""}},
		},
		{
			name: "a module path is carried",
			content: func(*testing.T) string {
				return `archetype: maven-library
artifacts:
  - { type: maven, name: "eu.wohlben.qits:qits-commands", path: qits-commands, sbom: qits-commands/target/sbom.json }
  - { type: maven, name: "eu.wohlben.qits:qits-coding-agents", path: qits-coding-agents, link: [qits-commands] }
`
			},
			want: []DeclaredArtifact{
				{"maven", "eu.wohlben.qits:qits-commands", "qits-commands"},
				{"maven", "eu.wohlben.qits:qits-coding-agents", "qits-coding-agents"},
			},
		},
		{name: "no artifacts key is no artifacts", content: func(*testing.T) string { return "archetype: maven-library\n" }},
		{name: "an empty file is no artifacts", content: func(*testing.T) string { return "" }},
		{name: "only a comment is no artifacts", content: func(*testing.T) string { return "# only a comment\n" }},
		{name: "an empty artifacts key is no artifacts", content: func(*testing.T) string { return "artifacts:\n" }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := ReleaseArtifacts(c.content(t))
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 0 || len(c.want) != 0 {
				if !reflect.DeepEqual(got, c.want) {
					t.Fatalf("got %+v, want %+v", got, c.want)
				}
			}
		})
	}
}

func TestReleaseArtifactsRefusals(t *testing.T) {
	cases := []struct {
		name, content string
		contains      []string
	}{
		{"artifacts that are not a list are refused clearly", "artifacts: qits/qits-ci\n",
			[]string{"artifacts must be a list", ReleasePath}},
		{"a mapping where the list belongs is refused", "artifacts:\n  type: maven\n", nil},
		{"an entry without a name is refused", "artifacts:\n  - { type: maven }\n", []string{"artifacts[0] has no name"}},
		{"a file that is not YAML is refused", "artifacts: [\n", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ReleaseArtifacts(c.content)
			if err == nil {
				t.Fatal("no refusal")
			}
			for _, part := range c.contains {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("%q lacks %q", err, part)
				}
			}
		})
	}
}
