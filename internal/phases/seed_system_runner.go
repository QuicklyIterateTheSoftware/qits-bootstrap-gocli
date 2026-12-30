package phases

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// --- the target's runner image ------------------------------------------------------------------

// SeedSystemRunnerImage is the runner's image, as the release of SeedSystemRunnerRepo publishes
// it.
const SeedSystemRunnerImage = "qits/qits-system-runner-go"

// SeedSystemRunnerRepo is the model name of the repository the runner is built from.
const SeedSystemRunnerRepo = "system-runner-godaemon"

// SeedSystemPinsFile is the file of qits-system that pins the images every target runs. It embeds
// this file.
const SeedSystemPinsFile = "internal/config/Dockerfile.pins"

// SeedSystemRunnerArg is the ARG of that file that says which runner every target is pinned to.
const SeedSystemRunnerArg = "SYSTEM_RUNNER"

// seedSystemRunnerVersion is WHICH RUNNER THIS BOOT BUILDS AND STARTS: THE RELEASE qits-system
// PINS. qits-system tells every connected runner of another version to upgrade to its pin — so a
// runner built at any other version would be told to pull an image no registry of a cold platform
// holds. Read from the system checkout on every ask, so the build arm and a warm rerun cannot
// disagree.
func seedSystemRunnerVersion(b *Boot) (string, error) {
	pins, err := os.ReadFile(filepath.Join(b.State.RepoDir("system"), SeedSystemPinsFile))
	if err != nil {
		return "", err
	}
	return seedSystemRunnerPin(string(pins))
}

var seedSystemRunnerRelease = regexp.MustCompile(`^[0-9][0-9.]*$`)

// seedSystemRunnerPin is the release of SeedSystemRunnerImage that SeedSystemPinsFile pins, or a
// refusal that names what is wrong. qits-system can still name the Java runner's image there, which
// nothing builds any more (qits-4858).
func seedSystemRunnerPin(pins string) (string, error) {
	reference, declared := platform.SeedArgDefault(pins, SeedSystemRunnerArg)
	version, tagged := platform.SeedTagOf(reference)
	if declared && tagged && seedSystemRunnerRelease.MatchString(version) &&
		strings.HasSuffix(reference, "/"+seedImage(SeedSystemRunnerImage, version)) {
		return version, nil
	}
	if !declared {
		// What the Java message printed for a file with no such ARG.
		reference = "null"
	}
	return "", errors.New("qits-system's " + SeedSystemPinsFile + " says `ARG " +
		SeedSystemRunnerArg + "=" + reference + "`, and this boot builds a released " +
		SeedSystemRunnerImage + " from " + model.Repo(SeedSystemRunnerRepo) +
		" and no other runner: the Java runner qits/qits-system-runner is retired. " +
		"Release a qits-system that pins " + SeedSystemRunnerImage + " and rerun")
}

// systemRunnerImage is THE RUNNER IMAGE qits-system PINS, BUILT FROM THE RELEASE TAG IT PINS.
//
// Since the CI step of epic qits-1481 (qits-1547) every CI run is a lease on a qits-system target,
// so the first release replay of a bootstrap runs on this host's target or nowhere — and a cold
// platform has no registry to pull the target's runner from and no CI to build it with. So this
// program builds the first one, from the runner's own Dockerfile and as every other Go image of the
// seed: a Go build out of the qits-maven-seed volume. The version is a build argument, and it is
// what the runner says in its hello.
//
// FROM THE TAG, AND THE TAG IS qits-system's PIN — see seedSystemRunnerVersion. The checkout
// stands on main and is not what is built.
//
// TAGGED TWICE: under the bare name the build loads it as, and under the registry name
// registry.qits.<domain> — how the images-publish phase pushes it, how target-localhost starts it
// and how qits-system names every runner's image — so the container this boot starts is already
// named the way its successor will be, and the host pulls nothing.
//
// AN IMAGE THIS DAEMON ALREADY HOLDS IS NOT BUILT AGAIN: the tag carries the version, and a version
// names one commit. That is every rerun.
func (s *seedPhases) systemRunnerImage() engine.Phase {
	return engine.Phase{ID: "system-runner-image", Title: "build the target runner image qits-system pins",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			b := s.boot
			version, err := seedSystemRunnerVersion(b)
			if err != nil {
				return err
			}
			image := seedImage(SeedSystemRunnerImage, version)
			public, err := s.publicName(SeedSystemRunnerImage, version)
			if err != nil {
				return err
			}
			tags := []string{public}
			if b.Docker.ImageExists(ctx, image) {
				if err := s.tag(ctx, pc, image, tags); err != nil {
					return err
				}
				return engine.Skip(image + " is already on this host")
			}
			repo := b.State.RepoDir(SeedSystemRunnerRepo)
			committed, found := b.Git.FileAt(ctx, repo, version, model.DockerfilePath(SeedSystemRunnerRepo))
			if !found {
				return errors.New("qits-system pins the runner at " + version + " and the " +
					model.Repo(SeedSystemRunnerRepo) + " checkout has no such tag, so there is nothing to " +
					"build " + image + " from. Fetch the tags of " + repo + " (git fetch --tags) and rerun")
			}
			tree, err := s.exportTree(ctx, pc, SeedSystemRunnerRepo, version)
			if err != nil {
				return err
			}
			if err := func() error {
				defer s.removeTree(ctx, SeedSystemRunnerRepo, tree)
				return s.buildGoDaemon(ctx, pc, SeedSystemRunnerRepo, SeedSystemRunnerImage, version, committed, tree)
			}(); err != nil {
				return err
			}
			if err := s.tag(ctx, pc, image, tags); err != nil {
				return err
			}
			pc.Note(version)
			return nil
		}}
}

// buildGoDaemon is one release of a Go daemon the target runs — the runner or the node mirror —
// built from the tree of its tag: its platform Go modules from the qits-maven-seed volume, the
// version as a build argument.
func (s *seedPhases) buildGoDaemon(ctx context.Context, pc engine.PhaseContext,
	name, repository, version, committed, tree string) error {
	image := seedImage(repository, version)
	modules, err := seedGoSeedModules(tree)
	if err != nil {
		return err
	}
	dockerfile, err := seedGoDaemonDockerfile(name, committed, version, modules)
	if err != nil {
		return err
	}
	if len(modules) > 0 {
		pc.Status("copying " + model.Repo(name) + "'s platform Go modules into " + SeedSeedRepoVolume)
		if err := s.goSources(ctx, pc, modules); err != nil {
			return err
		}
	}
	pc.Status("Go build of " + image)
	return Must(s.boot.Docker.BuildSeedImage(ctx, image, dockerfile, tree,
		[]string{"QITS_VERSION=" + version}, seedVolumeContexts(), nil, "", "", pc.Log),
		"build of "+image+" failed")
}

// seedGoDaemonDockerfile is the Dockerfile of a Go daemon's release as buildGoDaemon builds it.
func seedGoDaemonDockerfile(name, committed, version string, modules []model.GoModule) (string, error) {
	origin := model.Repo(name) + "@" + version + "/" + model.DockerfilePath(name)
	local, err := platform.SeedLocalGo(platform.SeedRewrite(committed), origin, modules)
	if err != nil {
		return "", err
	}
	return platform.SeedRefusePlatformBases(local, origin)
}

// --- what phase 1 builds, by repository (qits-889) ----------------------------------------------

// seedPhaseOneBuilds is EVERY REPOSITORY PHASE 1 BUILDS SOMETHING FROM, AND WHAT — derived from the
// same constants the plan's phases are built from, so a repository a phase stops building drops out
// of here with it. Together with model.DeferredToPhase4 and model.NotBuilt it must cover every
// repository the boot clones; a test holds the three against Estate.SourceRepos.
//
// The Java answered a SortedMap; a Go map has no order, so a caller that lists it sorts the keys.
func seedPhaseOneBuilds(e *estate.Estate) map[string]string {
	built := seedNamedBuilds()
	for _, pkg := range platform.NpmJslibs(e) {
		if producer, ok := platform.NpmProducer(pkg, e); ok {
			if _, present := built[producer]; !present {
				built[producer] = "@qits packages into " + platform.NpmVolume
			}
		}
	}
	// The Go libraries' sources, at the releases a Go seed image pins (qits-3155).
	for _, name := range e.Repos() {
		if strings.HasSuffix(name, "-golib") {
			if _, present := built[name]; !present {
				built[name] = "Go module sources into " + SeedSeedRepoVolume
			}
		}
	}
	return built
}

// seedNamedBuilds is the part of seedPhaseOneBuilds this program names itself, whatever the wrapper
// declares. Every one of these has to be a submodule of the wrapper; SeedSiblingsTest checks it
// against the real one.
func seedNamedBuilds() map[string]string {
	built := map[string]string{}
	for _, name := range model.Core {
		built[name] = "seed image qits/" + name + ":latest"
	}
	for _, name := range model.SeedClients() {
		built["spa-"+name] = "the client inside qits/" + name
	}
	for _, library := range SeedSeedLibraries {
		what := "libraries into " + SeedSeedRepoVolume
		if earlier, present := built[library]; present {
			what = earlier + "; " + what
		}
		built[library] = what
	}
	built["oci"] = "the step images and qits/build-images/node-browser-base"
	built[SeedSystemRunnerRepo] = SeedSystemRunnerImage
	built[model.WorkspaceDaemon] = "qits/workspace"
	built["oci-workspace"] = "qits/workspace-base"
	built[SeedMirrorNodeRepo] = SeedMirrorNodeImage
	// Before the read-only repositories below, which it is one of.
	built["public-ingress-golib"] = "a Go module of qits/" + model.NodesControl
	built["platform-access-monorepo"] = "the qits binary, qits/qits-platform-access-mcp-service, pacts"
	// Contract sources only: their pacts and golden masters at the pinned releases.
	for _, readOnly := range slices.Concat(model.ReadOnlyRepos, model.SupersededRepos) {
		if _, present := built[readOnly]; !present {
			built[readOnly] = "pacts and golden masters into " + SeedSeedRepoVolume
		}
	}
	return built
}
