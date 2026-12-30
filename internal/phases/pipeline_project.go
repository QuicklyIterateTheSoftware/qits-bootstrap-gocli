package phases

import (
	"context"
	"errors"
	"slices"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// --- the public identity ------------------------------------------------------------------------

// qitsProject is THE PROJECT EVERY PLATFORM REPOSITORY BELONGS TO, before the first one is
// created. Nothing this run seeds has a public address until there is a project to hold it: the
// clone url is /git/<project slug>/<repoName>, and the slug in it is this project's.
//
// THIS PHASE CREATES THE PROJECT WHEN qits-projects HOLDS NONE OF THAT NAME (qits-3398). The Java
// qits-projects created it itself at its first start; the Go service has no such self-seed, so the
// bootstrap asks its API, with its own bearer (qits:system). The service mints the id, creates the
// wrapper repository (qits-qits) at the git host in the same call and announces ProjectCreated. A
// rerun, or a platform whose projects already hold it, finds it in the listing and creates
// nothing.
//
// THE SERVICE REQUIRES A DNS RECORD FOR EVERY NEW PROJECT. This one says that the project's
// domain, qits.<domain>, is a CNAME of node.<domain>. qits-projects keeps it, and nobody reads it: no
// registrar is wired there, so no such record comes into the zone. IT STAYS because a create without a
// domain, a type and a value is refused with a 400, and the value is the one of the recording that this
// call's pact row is held to (qits-5772).
//
// THE WRAPPER IS THE GIT HOST'S GREENFIELD ONE: its main holds the project template, not the
// wrapper checkout this run reads. git-repos registers every other repository.
func (p *pipelinePhases) qitsProject() engine.Phase {
	return engine.Phase{ID: "qits-project", Title: "the '" + model.Project + "' project in qits-projects",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			if err := p.awaitHealthFallible(ctx, pc, "qits-projects at "+b.Projects.Base(),
				b.Projects.Health); err != nil {
				return err
			}
			// A listing that failed is no empty platform: creating on it could make a second
			// project of the name.
			listing, err := b.Projects.Projects(ctx)
			if err != nil {
				return err
			}
			if !listing.OK() {
				return errors.New("listing the projects at " + b.Projects.Base() +
					" answered " + listing.Describe())
			}
			slug, err := p.settleProject(ctx, pc, listing, model.Project, PipelineProjectDescription)
			if err != nil {
				return err
			}
			// THE SLUG IS ALL THIS RUN KEEPS: the git host and the deployer's manual door both take
			// the project by it.
			b.State.ProjectSlug = slug
			pc.Log("  the slug of the '" + model.Project + "' project is " + slug)
			// THE FURTHER PROJECTS (qits-5767), with the same listing and the same create. Their slug is
			// this program's: a service of theirs is addressed by it (nodes.<domain>).
			slugs := []string{slug}
			for _, project := range model.FurtherProjects {
				held, err := p.settleProject(ctx, pc, listing, project.Slug, project.Description)
				if err != nil {
					return err
				}
				if held != project.Slug {
					return errors.New("qits-projects holds the '" + project.Slug + "' project under the slug " +
						held + ", and this platform needs it under " + project.Slug + ": its services are " +
						"addressed by the slug. Rename that project in qits-projects, then run the " +
						"bootstrap again")
				}
				slugs = append(slugs, held)
			}
			pc.Note(strings.Join(slugs, " "))
			return nil
		}}
}

// settleProject is the slug of the project called name: the one that the listing holds, or the one
// this creates.
func (p *pipelinePhases) settleProject(ctx context.Context, pc engine.PhaseContext, listing api.Response,
	name, description string) (string, error) {
	b := p.boot
	slug, found, err := pipelineProjectSlugIn(listing, name)
	if err != nil {
		return "", err
	}
	if found {
		pc.Log("  qits-projects already holds the '" + name + "' project")
		return slug, nil
	}
	domain, err := b.Config.RequiredDomain()
	if err != nil {
		return "", err
	}
	pc.Status("creating the '" + name + "' project")
	created, err := b.Projects.CreateProject(ctx, name, name, description, pipelineProjectDnsDomain(name, domain),
		PipelineProjectDnsType, pipelineProjectDnsValue(domain))
	if err != nil {
		return "", err
	}
	slug, ok, err := pipelineCreatedProjectSlug(created, name)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("creating the '" + name + "' project in " + b.Projects.Base() + " answered " +
			created.Describe())
	}
	pc.Log("  created the '" + name + "' project and its wrapper")
	return slug, nil
}

// PipelineProjectDescription is the description the bootstrap gives the project it creates.
const PipelineProjectDescription = "The qits repositories themselves, created by the bootstrap."

// PipelineProjectDnsType is the type of the project's dns record: an alias of the node's name.
const PipelineProjectDnsType = "CNAME"

// pipelineProjectDnsDomain is a project's domain: qits.<domain> for the project qits.
func pipelineProjectDnsDomain(slug, domain string) string { return slug + "." + domain }

// pipelineProjectDnsValue is what the project's domain is an alias of: node.<domain>, which names
// nothing any more (see qitsProject).
func pipelineProjectDnsValue(domain string) string { return "node." + domain }

// pipelineCreatedProjectSlug is the slug of the project a create answer names, or none when the
// create failed. Kept pure so the shape of qits-projects' answer is provable without one. An error
// when the answer names no slug.
func pipelineCreatedProjectSlug(answer api.Response, name string) (string, bool, error) {
	if !answer.OK() {
		return "", false, nil
	}
	slug, err := pipelineSlugOf(api.Parse(answer.Body).Path("project"), answer, name)
	return slug, err == nil, err
}

// pipelineProjectSlugIn is the slug of the project called name in a listing answer, if that listing
// names the project.
//
// Matched on the SLUG as well as the name, because the two are different fields with the same
// value here and only one of them is what other things are named after. Kept pure so the shape of
// qits-projects' listing is provable without one. An error when the listing holds the project
// without a slug.
func pipelineProjectSlugIn(listing api.Response, name string) (string, bool, error) {
	if !listing.OK() {
		return "", false, nil
	}
	for _, entry := range api.Parse(listing.Body).Path("entries").Elements() {
		project := entry.Path("project")
		if name == api.Text(project, "name") || name == api.Text(project, "slug") {
			slug, err := pipelineSlugOf(project, listing, name)
			return slug, err == nil, err
		}
	}
	return "", false, nil
}

// pipelineSlugOf is the slug of a project in an answer of qits-projects, which gives every project
// one. Without it the run stops: a guessed one could send every repository to an address that does
// not exist.
func pipelineSlugOf(project api.Node, answer api.Response, name string) (string, error) {
	slug := api.Text(project, "slug")
	if strings.TrimSpace(slug) == "" {
		return "", errors.New("qits-projects named the '" + name +
			"' project without its slug, and every push and deployment of this run needs " +
			"it: " + answer.Describe() + ". Run the bootstrap again once qits-projects " +
			"answers with the slug")
	}
	return slug, nil
}

// projectSlugs is every project slug the platform holds, or none.
//
// A COURTESY READ, AND IT MUST NEVER END THE RUN. It exists so the closing report can count the
// projects against the certificate's name budget; a report is not worth failing a boot for, so a
// listing that does not answer prints the shape without the count.
func (p *pipelinePhases) projectSlugs(ctx context.Context) []string {
	listing, err := p.boot.Projects.Projects(ctx)
	if err != nil {
		return []string{}
	}
	return pipelineProjectSlugs(listing)
}

// pipelineProjectSlugs is the slugs in a listing answer, in the order it gave them.
//
// The SLUG and not the name: the slug is the public spelling of a project everywhere a name reaches
// DNS, and <app>.<slug>.<domain> is one of those places. Kept pure so the shape of qits-projects'
// listing is provable without one.
func pipelineProjectSlugs(listing api.Response) []string {
	slugs := []string{}
	if !listing.OK() {
		return slugs
	}
	for _, entry := range api.Parse(listing.Body).Path("entries").Elements() {
		slug := api.Text(entry.Path("project"), "slug")
		if strings.TrimSpace(slug) != "" && !slices.Contains(slugs, slug) {
			slugs = append(slugs, slug)
		}
	}
	return slugs
}
