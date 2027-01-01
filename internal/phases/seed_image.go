package phases

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/graph"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
)

// --- seed images --------------------------------------------------------------------------------

// orgSubmoduleURLs is EVERY SUBMODULE A SOURCE TREE DECLARES, POINTED BACK AT ITS TWIN IN THE ORG —
// BUT ONLY FOR A TREE THE sources PHASE CLONED OUT OF THE WRAPPER (qits-2516). Such a clone's
// origin is a local path, and a relative url (../qits-projects-frontend.git) resolves beside it to
// a directory that does not exist; the org is where it resolved before the url went relative
// (platform.GitSubmodulesShallowCommand). A tree cloned from the org resolves its relative urls
// there already and gets nothing here. Java: orgSubmoduleUrls.
func (s *seedPhases) orgSubmoduleURLs(name, repo string) (map[string]string, error) {
	gitmodules := filepath.Join(repo, graph.GitmodulesPath)
	info, statErr := os.Stat(gitmodules)
	if !s.boot.Git.IsCheckout(s.boot.State.WrapperCheckout(name)) || statErr != nil || !info.Mode().IsRegular() {
		return map[string]string{}, nil
	}
	content, err := os.ReadFile(gitmodules)
	if err != nil {
		return nil, errors.New("cannot read " + gitmodules + ": " + err.Error())
	}
	urls := map[string]string{}
	for _, module := range graph.ParseGitmodules(string(content)) {
		urls[module.Entry] = s.boot.Config.OrgURL + "/" + module.Name + ".git"
	}
	return urls, nil
}

// seedImage is the phase seed-image-<name>: the seed image qits/<name>:latest.
func (s *seedPhases) seedImage(name string) engine.Phase {
	return engine.Phase{ID: "seed-image-" + name, Title: "build the seed image qits/" + name + ":latest",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			repo := b.State.RepoDir(name)
			// A seed-deploy-only image is read by its seed deploy alone, and that deploy hands
			// over a release or nothing (qits-3284). With no release there is nothing to build
			// for, and the checkout may hold no Dockerfile yet.
			if model.SeedDeployOnly[name] && strings.TrimSpace(model.NewestRelease(b.Git.TagsNewestFirst(ctx, repo, "main"))) == "" {
				return engine.Skip(model.Repo(name) + " has no release tag reachable from main, so " +
					"its seed deploy has no version to hand over and nothing reads this image")
			}
			pc.Status("fetching submodules of qits-" + name)
			urls, err := s.orgSubmoduleURLs(name, repo)
			if err != nil {
				return err
			}
			if err := Must(b.Git.SubmodulesShallow(ctx, repo, urls, pc.Log),
				"submodule checkout of qits-"+name+" failed"); err != nil {
				return err
			}

			// THE REAL CLIENT, built from the webui gitlink the checkout just stood (qits-889). Its
			// Dockerfile consumes an already-built SPA, and the bundle it gets is the one the
			// release would ship — never a placeholder: a seed service is deployed and serves
			// browsers until the train replaces it.
			if model.SeedUIPath(name) != "" {
				if err := s.seedClient(ctx, pc, name, repo); err != nil {
					return err
				}
			}

			if model.GoSeedImage(name) {
				return s.goSeedImage(ctx, pc, name, repo)
			}
			// An image repository (qits-oci-postgresql) is its Dockerfile and nothing else; every
			// other seed image is a Quarkus service whose build RUN resolves the platform's jars.
			imageRepository := model.DockerfilePath(name) == "Dockerfile"
			plan, err := s.seedImageBuildPlan(name, repo, "")
			if err != nil {
				return err
			}
			contexts := map[string]string{}
			if !imageRepository {
				contexts[platform.SeedM2Context] = SeedSeedRepoVolume
				// Before the native build, and for every coordinate at once: what the poms pin and
				// the file repository does not hold would otherwise be found one artifact per
				// failed build, minutes into each.
				pc.Status("checking qits-" + name + "'s qits coordinates in " + SeedSeedRepoVolume)
				if err := s.mavenPreflight(ctx, pc, name, repo); err != nil {
					return err
				}
			}
			// The warning about the four-gigabyte native build would be a lie about a thirty-second
			// pull.
			if imageRepository {
				pc.Status("building qits/" + name + " from its Dockerfile")
			} else {
				pc.Status("cold GraalVM native build of qits/" + name + " — ~4 GB RAM, no maven cache")
			}
			result := b.Docker.BuildFromStdin(ctx, "qits/"+name+":latest", plan.Dockerfile, repo, plan.BuildArgs, contexts, pc.Log)
			return Must(result, "build of qits/"+name+" failed")
		}}
}

// goSeedImage is A GO SEED IMAGE (qits-3155): the platform's Go modules out of the qits-maven-seed
// volume, at the releases the service's go.mod pins, and everything else from proxy.golang.org.
// See model.GoModules and platform.SeedLocalGo.
//
// Each module's source is its repository's tree at that release — the tag, or its
// `release(<version>):` commit where the tag is gone, or for golden masters seedNextRelease where
// both are — copied into go/<repository>@<release> of the volume. Any other pin this boot cannot
// find stops the phase, by name, before the build: a build against another version would not be
// the release's binary.
func (s *seedPhases) goSeedImage(ctx context.Context, pc engine.PhaseContext, name, repo string) error {
	b := s.boot
	if name == model.Githost {
		declaration, err := s.githostDeclaration()
		if err != nil {
			return err
		}
		if _, err := declaration.RequireSeedApplication(); err != nil {
			return err
		}
	}
	modules, err := seedGoSeedModules(repo)
	if err != nil {
		return err
	}
	plan, err := s.seedImageBuildPlan(name, repo, "")
	if err != nil {
		return err
	}
	if len(modules) > 0 {
		pc.Status("copying qits-" + name + "'s platform Go modules into " + SeedSeedRepoVolume)
		if err := s.goSources(ctx, pc, modules); err != nil {
			return err
		}
	}
	pc.Status("Go build of qits/" + name)
	contexts := map[string]string{platform.SeedM2Context: SeedSeedRepoVolume}
	// qits-release is also a base: release-tools copies its binary (qits-4061).
	var result proc.ProcessResult
	if name == model.Release {
		result = b.Docker.BuildSeedImage(ctx, SeedReleaseSeedImage, plan.Dockerfile, repo, plan.BuildArgs,
			contexts, nil, seedLayout("qits/"+name, "latest"), "", pc.Log)
	} else {
		result = b.Docker.BuildFromStdin(ctx, "qits/"+name+":latest", plan.Dockerfile, repo, plan.BuildArgs, contexts, pc.Log)
	}
	if err := Must(result, "build of qits/"+name+" failed"); err != nil {
		return err
	}
	if name == model.NodesControl {
		return s.nodesAgent(ctx, pc, repo, plan.Dockerfile)
	}
	return nil
}

// seedAlreadyServing is who already serves this application, when anything does — and the two
// lists are asked in the one order that matters: a container first, then a SERVICE.
//
// THIS IS THE CHECK THE STACK BROKE. A seed service used to be a container answering to the wire
// alias, so `docker ps` could be asked for it by name. A stack ignores container_name and calls
// the container <stack>_<service>.<slot>.<taskid>, so the name test finds nothing and a phase that
// starts a container by hand takes a host port the service already holds — `port is already
// allocated`, exit 125, which is how the same class of bug stopped a boot on 2026-08-08.
//
// A running container matches by the ALIAS (this run's or an earlier run's hand-started one) or by
// the deployer's qits-pd-… prefix; a service matches under either of the two names a stack service
// answers to.
func seedAlreadyServing(alias, pdPrefix string, running, services []string) (string, bool) {
	for _, name := range running {
		if name == alias || strings.HasPrefix(name, pdPrefix) {
			return name, true
		}
	}
	qualified := platform.DockerStackService(platform.DockerStack, alias)
	for _, service := range services {
		if service == qualified || service == alias {
			return service, true
		}
	}
	return "", false
}
