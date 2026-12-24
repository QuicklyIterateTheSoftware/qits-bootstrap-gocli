//go:build port_pipeline || pipeline_s4

package phases

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// --- the public identity ------------------------------------------------------------------------

// qitsProject is THE PROJECT EVERY PLATFORM REPOSITORY BELONGS TO, before the first one is
// created. Nothing this run seeds has a public address until there is a project to hold it: the
// clone url is /git/<projectId>/<repoName> and the id in it is this project's.
//
// THIS PHASE CREATES THE PROJECT WHEN qits-projects HOLDS NONE OF THAT NAME (qits-3398). The Java
// qits-projects created it itself at its first start; the Go service has no such self-seed, so the
// bootstrap asks its API, with its own bearer (qits:system). The service mints the id, creates the
// wrapper repository (qits-qits) at the git host in the same call and announces ProjectCreated. A
// rerun, or a platform whose projects already hold it, finds it in the listing and creates
// nothing.
//
// THE SERVICE REQUIRES A DNS RECORD FOR EVERY NEW PROJECT. This one says that the project's
// domain, qits.<domain>, is a CNAME of node.<domain>: every public name of this platform resolves
// to the node (config.PublicIP).
//
// THE WRAPPER IS THE GIT HOST'S GREENFIELD ONE: its main holds the project template, not the
// wrapper checkout this run reads. git-repos registers every other repository.
func (p *pipelinePhases) qitsProject() engine.Phase {
	return engine.Phase{ID: "qits-project", Title: "the '" + model.Project + "' project in qits-projects",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			if err := pipelineAwaitHealthErr(ctx, pc, b, "qits-projects at "+b.Projects.Base(),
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
			project, found := pipelineQitsProject(listing)
			if found {
				pc.Log("  qits-projects already holds the '" + model.Project + "' project")
			} else {
				domain, err := b.Config.RequiredDomain()
				if err != nil {
					return err
				}
				pc.Status("creating the '" + model.Project + "' project")
				created, err := b.Projects.CreateProject(ctx, model.Project, model.Project,
					PipelineProjectDescription, pipelineProjectDnsDomain(domain),
					PipelineProjectDnsType, pipelineProjectDnsValue(domain))
				if err != nil {
					return err
				}
				var ok bool
				if project, ok = pipelineCreatedProject(created); !ok {
					return errors.New("creating the '" + model.Project + "' project in " +
						b.Projects.Base() + " answered " + created.Describe())
				}
				pc.Log("  created the '" + model.Project + "' project and its wrapper")
			}
			// THE SLUG BESIDE THE ID: the git host's registry resolves a name under the slug
			// (git-repos), while every clone url and event this run writes keeps the id.
			b.State.ProjectID = project.ID
			b.State.ProjectSlug = project.Slug
			pc.Log("  project " + model.Project + " is " + project.ID + " (slug " + project.Slug + ")")
			pc.Note(project.ID)
			return nil
		}}
}

// pipelineAwaitHealthErr is Boot.AwaitHealth over a probe that can fail before it asks (no bearer
// to present): that failure ends the wait and the phase, as the Java probe's exception did. The
// window, the interval and the words are AwaitHealth's.
func pipelineAwaitHealthErr(ctx context.Context, pc engine.PhaseContext, b *Boot, what string,
	probe func(ctx context.Context) (api.Response, error)) error {
	_, err := engine.Await(ctx, pc, what, b.Config.HealthTimeout, 5*time.Second,
		func(ctx context.Context) (engine.Poll[api.Response], error) {
			response, err := probe(ctx)
			if err != nil {
				return engine.Poll[api.Response]{}, err
			}
			if response.OK() {
				return engine.PollDone(response, "ready"), nil
			}
			return engine.PollPending[api.Response](response.Describe()), nil
		})
	if err != nil {
		return err
	}
	pc.Log("  " + what + " ready")
	return nil
}

// PipelineProjectDescription is the description the bootstrap gives the project it creates.
const PipelineProjectDescription = "The qits repositories themselves, created by the bootstrap."

// PipelineProjectDnsType is the type of the project's dns record: an alias of the node's name.
const PipelineProjectDnsType = "CNAME"

// pipelineProjectDnsDomain is the project's domain: qits.<domain>.
func pipelineProjectDnsDomain(domain string) string { return model.Project + "." + domain }

// pipelineProjectDnsValue is what the project's domain is an alias of: node.<domain>, the node's
// own name.
func pipelineProjectDnsValue(domain string) string { return "node." + domain }

// pipelineCreatedProject is the project a create answer names, or none when the create failed.
// Kept pure so the shape of qits-projects' answer is provable without one.
func pipelineCreatedProject(answer api.Response) (pipelineQitsProjectRecord, bool) {
	if !answer.OK() {
		return pipelineQitsProjectRecord{}, false
	}
	project := api.Parse(answer.Body).Path("project")
	id := api.Text(project, "id")
	if strings.TrimSpace(id) == "" {
		return pipelineQitsProjectRecord{}, false
	}
	slug := api.Text(project, "slug")
	if strings.TrimSpace(slug) == "" {
		slug = model.Project
	}
	return pipelineQitsProjectRecord{ID: id, Slug: slug}, true
}

// pipelineQitsProjectID is the qits project's id in a listing answer, if that listing names one.
//
// Matched on the SLUG as well as the name, because the two are different fields with the same
// value here and only one of them is what other things are named after. Kept pure so the shape of
// qits-projects' listing is provable without one.
func pipelineQitsProjectID(listing api.Response) (string, bool) {
	project, ok := pipelineQitsProject(listing)
	return project.ID, ok
}

// pipelineQitsProjectRecord is the qits project as qits-project keeps it: its id and its slug.
// Java: PipelinePhases.QitsProject.
type pipelineQitsProjectRecord struct {
	ID   string
	Slug string
}

// pipelineQitsProject is the qits project in a listing answer — its id, and its slug, which is the
// name itself when the entry carries none (a slug is what the git host's by-name route resolves
// under, so an entry without one is read as the name it was matched by).
func pipelineQitsProject(listing api.Response) (pipelineQitsProjectRecord, bool) {
	if !listing.OK() {
		return pipelineQitsProjectRecord{}, false
	}
	for _, entry := range api.Parse(listing.Body).Path("entries").Elements() {
		project := entry.Path("project")
		if model.Project == api.Text(project, "name") || model.Project == api.Text(project, "slug") {
			id := api.Text(project, "id")
			if strings.TrimSpace(id) == "" {
				return pipelineQitsProjectRecord{}, false
			}
			slug := api.Text(project, "slug")
			if strings.TrimSpace(slug) == "" {
				slug = model.Project
			}
			return pipelineQitsProjectRecord{ID: id, Slug: slug}, true
		}
	}
	return pipelineQitsProjectRecord{}, false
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
