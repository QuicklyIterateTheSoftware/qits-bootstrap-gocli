package platform

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// GithostDeclaration is what the Go git host's own .config/qits/deployments.yml says about its
// storage (qits-3155): its application name, its two databases and its repositories volume. The
// port of qits-bootstrap-cli's GithostDeclaration.
//
// The seed container has to use the storage the deployer will hand its successor, or the cutover
// starts the release on an empty database and an empty volume. The Java git host's names were
// written into this program; the Go service's are read from the checkout the seed image is built
// from, with the deployer's own rules, so they follow the file:
//
//   - the application is application:, else the repository name;
//   - postgresql:<name> with no database is qits_ plus the application without qits-, dashes as
//     underscores (ResourceProvisioning.conventionDatabase);
//   - a private:<name>:<path> volume is <application>-<name>.
//
// The application has to be model.Githost's, and RequireSeedApplication stops the boot otherwise.
// The seed runs the git host under that name — every seed service, the bootstrap's pushes and the
// train's cutover address its wire alias — and the plan names its phases after it before any
// checkout exists, so a release that deploys as another application would start beside the seed
// twin instead of replacing it.
type GithostDeclaration struct {
	Application         string
	Database            string
	EventstreamDatabase string
	Volume              string
	DataPath            string
}

// GithostDeclarationPath is where the declaration is in the repository.
const GithostDeclarationPath = ".config/qits/deployments.yml"

var githostDeclarationComment = regexp.MustCompile(`\s#.*`)

// ParseGithostDeclaration reads deploymentsYml, the file's content; repository is the repository
// name, the application when the file names none. It is an error when the file declares no
// database or no repositories volume.
func ParseGithostDeclaration(deploymentsYml, repository string) (GithostDeclaration, error) {
	keys := map[string]string{}
	for _, raw := range strings.Split(deploymentsYml, "\n") {
		if raw == "" || unicode.IsSpace(rune(raw[0])) || strings.HasPrefix(raw, "#") {
			continue
		}
		if colon := strings.IndexByte(raw, ':'); colon > 0 {
			keys[strings.TrimSpace(raw[:colon])] =
				strings.TrimSpace(githostDeclarationComment.ReplaceAllString(raw[colon+1:], ""))
		}
	}
	application := keys["application"]
	if application == "" {
		application = repository
	}
	var database, eventstream, volume, dataPath string
	for _, resource := range strings.Split(keys["resources"], ",") {
		parts := strings.Split(strings.TrimSpace(resource), ":")
		if len(parts) < 2 || parts[0] != "postgresql" {
			continue
		}
		name := githostDeclarationConvention(application)
		if len(parts) > 2 {
			name = parts[2]
		}
		switch parts[1] {
		case "db":
			database = name
		case "eventstream":
			eventstream = name
		}
	}
	for _, entry := range strings.Split(keys["volumes"], ",") {
		parts := strings.Split(strings.TrimSpace(entry), ":")
		if len(parts) == 3 && parts[0] == "private" {
			volume = application + "-" + parts[1]
			dataPath = parts[2]
		}
	}
	if database == "" || eventstream == "" || volume == "" {
		missing := "private volume"
		if database == "" {
			missing = "postgresql:db"
		} else if eventstream == "" {
			missing = "postgresql:eventstream"
		}
		return GithostDeclaration{}, fmt.Errorf("%s/%s declares no %s, which the seed git host is "+
			"started with", repository, GithostDeclarationPath, missing)
	}
	return GithostDeclaration{application, database, eventstream, volume, dataPath}, nil
}

// githostDeclarationConvention is the deployer's database for an unnamed resource: qits-githost is
// qits_githost.
func githostDeclarationConvention(application string) string {
	segment := strings.TrimPrefix(application, "qits-")
	return "qits_" + strings.ToLower(strings.ReplaceAll(segment, "-", "_"))
}

// RequireSeedApplication is this declaration, when its application is the one the seed runs the
// git host as, and an error otherwise.
func (d GithostDeclaration) RequireSeedApplication() (GithostDeclaration, error) {
	expected := model.Application(model.Githost)
	if d.Application != expected {
		return GithostDeclaration{}, fmt.Errorf("%s deploys as %s, and a bootstrap runs the git host "+
			"as %s: the seed twin would never be replaced. Move PlatformModel.GITHOST with the "+
			"application", model.Repo(model.Githost), d.Application, expected)
	}
	return d, nil
}
