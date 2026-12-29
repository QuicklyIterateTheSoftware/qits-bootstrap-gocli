package phases

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// PipelineProjectFile is what a project says about itself, in its wrapper.
const PipelineProjectFile = ".config/qits/project.yml"

// projectFiles gives the wrapper of each project here what its real wrapper says about the names of its
// services (qits-5916), and waits until the deployer knows it. qits-projects makes a wrapper from the git
// host's template, which says that names carry the environment: with that, nodes-control's first
// deployment serves <env>.nodes.<domain>, nobody reaches it at nodes.<domain> any more, and so nothing can
// be deployed.
//
// THE REAL WRAPPER IS THE ONE SOURCE: qits-qits is the wrapper this run reads, and `sources` cloned the
// others. Only the settings that the names depend on are taken, into the file as it is here: the rest of
// it is this platform's own, such as what the desk may do.
//
// The push is all there is to do: qits-projects reads the file whenever a wrapper's main moves, and says
// so in an event that the deployer keeps. No API of either answers it, so the deployer's table is read.
func (p *pipelinePhases) projectFiles() engine.Phase {
	return engine.Phase{ID: "project-files", Title: "give the projects' wrappers their real project.yml",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := p.boot
			real := map[string]string{b.ProjectSlug(): b.State.WrapperDir}
			slugs := []string{b.ProjectSlug()}
			for _, project := range model.FurtherProjects {
				real[project.Slug] = b.furtherWrapperDir(project)
				slugs = append(slugs, project.Slug)
			}
			changed := 0
			for _, slug := range slugs {
				text, ok := b.Git.FileAt(ctx, real[slug], "HEAD", PipelineProjectFile)
				if !ok {
					return errors.New(real[slug] + " has no " + PipelineProjectFile + " at its HEAD, and how the " +
						"names of the project " + slug + " are made is said there")
				}
				pushed, environments, err := p.projectFile(ctx, pc, slug, text)
				if err != nil {
					return fmt.Errorf("the %s of the project %s: %w", PipelineProjectFile, slug, err)
				}
				if pushed {
					changed++
				}
				if err := p.awaitProjectAtTheDeployer(ctx, pc, slug, environments); err != nil {
					return err
				}
			}
			pc.Note(fmt.Sprintf("%d of %d changed", changed, len(slugs)))
			return nil
		}}
}

// furtherWrapperDir is where sources puts the real wrapper of a further project.
func (b *Boot) furtherWrapperDir(project model.FurtherProject) string {
	return filepath.Join(b.State.SrcDir, project.Wrapper())
}

// projectFile is one wrapper: whether its file was changed, and whether the names of the project carry the
// environment.
func (p *pipelinePhases) projectFile(ctx context.Context, pc engine.PhaseContext, slug, real string) (bool, bool, error) {
	b := p.boot
	wrapper := model.WrapperOf(slug)
	url := b.Githost.GitURL(slug, wrapper)
	scratch, err := os.MkdirTemp("", "qits-bootstrap-wrapper-")
	if err != nil {
		return false, false, err
	}
	defer os.RemoveAll(scratch)
	token, err := b.GithostToken(ctx)
	if err != nil {
		return false, false, err
	}
	repo := filepath.Join(scratch, wrapper)
	pc.Status("reading " + wrapper + " at the git host")
	if err := Must(b.Git.CloneWithBearer(ctx, url, repo, token, pc.Log), "reading "+url+" failed"); err != nil {
		return false, false, err
	}
	held, _ := b.Git.FileAt(ctx, repo, "HEAD", PipelineProjectFile) // without the file, it has the defaults
	wanted, environments, err := pipelineProjectFileWith(held, real)
	if err != nil {
		return false, false, err
	}
	if wanted == held {
		pc.Log("  " + wrapper + ": as in the real wrapper")
		return false, environments, nil
	}
	commit, err := b.Git.CommitAddingFile(ctx, repo, "HEAD", PipelineProjectFile, wanted,
		pipelineProjectFileMessage(wrapper))
	if err != nil {
		return false, false, err
	}
	if _, err := b.Push(ctx, pc, PipelineProjectFile+" of "+wrapper, repo, url,
		[]string{"qits.token=" + b.Config.PushToken}, commit+":refs/heads/main"); err != nil {
		return false, false, err
	}
	pc.Log("  " + wrapper + ": supports_environments and names set as in the real wrapper")
	return true, environments, nil
}

// pipelineProjectFileMessage is the message of that commit, after platform.GitCommitSubject.
func pipelineProjectFileMessage(wrapper string) string {
	return "the names of this project are made as in the real " + wrapper
}

// awaitProjectAtTheDeployer waits until qits-deployments has read how the project's names are made.
func (p *pipelinePhases) awaitProjectAtTheDeployer(ctx context.Context, pc engine.PhaseContext, slug string, environments bool) error {
	b := p.boot
	wanted := fmt.Sprint(environments)
	err := p.awaitNodes(ctx, pc, "qits-deployments to know the "+PipelineProjectFile+" of the project "+slug,
		p.nodesWait(PipelineNodesWait), func(ctx context.Context) (string, error) {
			said := "it does not know the project yet"
			err := b.askPostgres(ctx, SeedDeploymentsDatabase, func(deployer platform.PgSession) error {
				rows, err := deployer.PgQuery(ctx, "select supports_environments::text from pd_project"+
					" where slug = $1 and present", slug)
				if platform.PgNothingThere(err) || err == nil && len(rows) == 0 {
					return nil
				}
				if err != nil {
					return err
				}
				if said = ""; rows[0][0] != wanted {
					said = "it still has supports_environments: " + rows[0][0] + ", and the file says " + wanted
				}
				return nil
			})
			if err != nil {
				return err.Error(), nil // postgres is asked again
			}
			return said, nil
		})
	service := func(name string) string {
		return platform.DockerStackService(platform.DockerStack, model.WireAlias(name, b.Config.EnvName))
	}
	return pipelineAdvice(err, "qits-projects reads the file after a push and when it starts, and tells it through "+
		"qits-events. `docker service logs "+service(model.Projects)+"` and `docker service logs "+
		service(model.Deployments)+"` say what is wrong. Then rerun")
}

// pipelineProjectFileWith is the file held with supports_environments of real and with its name sources, and
// whether the names carry the environment. Everything else in held stays, other name sources too. It is
// held itself when it says all that already.
func pipelineProjectFileWith(held, real string) (string, bool, error) {
	from, err := pipelineYamlOf(real)
	if err != nil {
		return "", false, fmt.Errorf("the real one: %w", err)
	}
	to, err := pipelineYamlOf(held)
	if err != nil {
		return "", false, fmt.Errorf("the one at the git host: %w. Mend it there, then rerun", err)
	}
	const key, names = "supports_environments", "names"
	environments, has := true, true // absent is true
	if value := pipelineYamlAt(from, key); value != nil && value.Decode(&environments) != nil {
		return "", false, fmt.Errorf("the real one has no yes or no at %s", key)
	}
	changed := false
	if value := pipelineYamlAt(to, key); value != nil && value.Decode(&has) != nil || has != environments {
		pipelineYamlPut(to, key, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: fmt.Sprint(environments)})
		changed = true
	}
	if sources := pipelineYamlAt(from, names); sources != nil {
		have := pipelineYamlAt(to, names)
		if have == nil || have.Kind != yaml.SequenceNode {
			have = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		}
		for _, source := range sources.Content {
			if !slices.ContainsFunc(have.Content, func(one *yaml.Node) bool { return pipelineSameSource(one, source) }) {
				have.Content = append(have.Content, source)
				pipelineYamlPut(to, names, have)
				changed = true
			}
		}
	}
	if !changed {
		return held, environments, nil
	}
	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	if err := encoder.Encode(to); err != nil {
		return "", false, err
	}
	return out.String(), environments, nil
}

// pipelineSameSource is whether two name sources are the same application and path.
func pipelineSameSource(a, b *yaml.Node) bool {
	var left, right struct{ Application, Path string }
	return a.Decode(&left) == nil && b.Decode(&right) == nil && left == right
}

// pipelineYamlOf is the document of a file, whose content is a mapping, with its comments.
func pipelineYamlOf(text string) (*yaml.Node, error) {
	document := &yaml.Node{}
	if err := yaml.Unmarshal([]byte(text), document); err != nil {
		return nil, err
	}
	if strings.TrimSpace(text) == "" || document.Kind == 0 {
		return &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}, nil
	}
	if document.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("it is not a mapping at the top level")
	}
	return document, nil
}

func pipelineYamlAt(document *yaml.Node, key string) *yaml.Node {
	entries := document.Content[0].Content
	for i := 0; i+1 < len(entries); i += 2 {
		if entries[i].Value == key {
			return entries[i+1]
		}
	}
	return nil
}

func pipelineYamlPut(document *yaml.Node, key string, value *yaml.Node) {
	mapping := document.Content[0]
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			mapping.Content[i+1] = value
			return
		}
	}
	mapping.Content = append(mapping.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, value)
}
