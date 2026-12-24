package platform

import (
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// The Go git host's storage, read from its own deployments.yml (qits-3155).

// The deployer's rules: with no application: the application is the repository, the unnamed
// database its convention, the named one as written, and the private volume <application>-<name>.
// The host it serves changes none of it.
func TestGithostDeclarationTheStorageIsWhatTheDeployerWouldHandTheRelease(t *testing.T) {
	declaration, err := ParseGithostDeclaration(`# comment
host: githost
routes: /githost,/git
volumes: private:data:/data
resources: postgresql:db, postgresql:eventstream:qits_githost_goservice_eventstream, idp:client
`, "qits-githost-goservice")
	if err != nil {
		t.Fatal(err)
	}
	want := GithostDeclaration{"qits-githost-goservice", "qits_githost_goservice",
		"qits_githost_goservice_eventstream", "qits-githost-goservice-data", "/data"}
	if declaration != want {
		t.Fatalf("declaration = %+v, want %+v", declaration, want)
	}
	if same, err := declaration.RequireSeedApplication(); err != nil || same != declaration {
		t.Fatalf("RequireSeedApplication = %+v, %v", same, err)
	}
	if declaration.Application != model.Application(model.Githost) {
		t.Fatalf("application = %s", declaration.Application)
	}
}

// Another application is refused: the plan names the git host's phases and the seed names its
// container after model.Githost before any checkout exists, so a release under another name would
// never replace the seed twin.
func TestGithostDeclarationAnotherApplicationIsRefused(t *testing.T) {
	declaration, err := ParseGithostDeclaration(`application: qits-githost
volumes: private:data:/data
resources: postgresql:db, postgresql:eventstream:qits_githost_go_eventstream, idp:client
`, "qits-githost-goservice")
	if err != nil {
		t.Fatal(err)
	}
	if declaration.Database != "qits_githost" || declaration.Volume != "qits-githost-data" {
		t.Fatalf("declaration = %+v", declaration)
	}
	_, err = declaration.RequireSeedApplication()
	if err == nil || !strings.Contains(err.Error(), "deploys as qits-githost,") ||
		!strings.Contains(err.Error(), "PlatformModel.GITHOST") {
		t.Fatalf("err = %v", err)
	}
}

// A declaration the seed cannot start the service from says what is missing.
func TestGithostDeclarationAMissingVolumeIsNamed(t *testing.T) {
	_, err := ParseGithostDeclaration("resources: postgresql:db, postgresql:eventstream:x\n",
		"qits-githost-goservice")
	if err == nil || !strings.Contains(err.Error(), "private volume") {
		t.Fatalf("err = %v", err)
	}
}
