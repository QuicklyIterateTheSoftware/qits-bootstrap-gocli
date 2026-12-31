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

// --- the node mirror at the release nodes-control pins (qits-5049, qits-5922) -------------------

// SeedSystemPinsFile is the file of nodes-control that pins the node mirror image.
const SeedSystemPinsFile = "internal/config/Dockerfile.pins"

// SeedMirrorNodeArg is the ARG of SeedSystemPinsFile that names the mirror nodes-control's agent
// starts on its node, by image and version.
const SeedMirrorNodeArg = "MIRROR_NODE"

// SeedMirrorNodeImage is the node mirror's image, and SeedMirrorNodeRepo the model name of the
// repository it is built from.
const (
	SeedMirrorNodeImage = "qits/qits-mirror-node-go"
	SeedMirrorNodeRepo  = "mirror-node-godaemon"
)

var seedSystemRunnerRelease = regexp.MustCompile(`^[0-9][0-9.]*$`)

// seedMirrorNodePin is the release of SeedMirrorNodeImage that the text of a SeedSystemPinsFile pins,
// which belongs to pinnedBy, and "" when it has no SeedMirrorNodeArg. A pin of anything else is refused:
// no node of the platform would have a mirror, and no release step starts without one.
func seedMirrorNodePin(pins, pinnedBy string) (string, error) {
	reference, declared := platform.SeedArgDefault(pins, SeedMirrorNodeArg)
	if !declared {
		return "", nil
	}
	version, tagged := platform.SeedTagOf(reference)
	if tagged && seedSystemRunnerRelease.MatchString(version) &&
		strings.HasSuffix(reference, "/"+seedImage(SeedMirrorNodeImage, version)) {
		return version, nil
	}
	return "", errors.New(pinnedBy + "'s " + SeedSystemPinsFile + " says `ARG " + SeedMirrorNodeArg + "=" +
		reference + "`, and this boot builds a released " + SeedMirrorNodeImage + " from " +
		model.Repo(SeedMirrorNodeRepo) + " and no other node mirror: the Java mirror " +
		"qits/qits-mirror-node is retired. Release a " + pinnedBy + " that pins " + SeedMirrorNodeImage +
		" and rerun")
}

// mirrorNodePins is WHICH RELEASES OF THE NODE MIRROR THIS BOOT BUILDS AND PUTS INTO THE STORE: the
// one the checkout of nodes-control pins, which is the release the seed runs, and the one its main
// pins, which is what the train releases. They are the same one unless main is ahead of the release.
// None when nodes-control pins none.
func (s *seedPhases) mirrorNodePins(ctx context.Context) ([]string, error) {
	b := s.boot
	nodes := b.State.RepoDir(model.NodesControl)
	nodesCheckout, err := os.ReadFile(filepath.Join(nodes, SeedSystemPinsFile))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	nodesMain, _ := b.Git.FileAt(ctx, nodes, "main", SeedSystemPinsFile)
	var pins []string
	for _, text := range []string{string(nodesCheckout), nodesMain} {
		pin, err := seedMirrorNodePin(text, "nodes-control")
		if err != nil {
			return nil, err
		}
		if pin != "" {
			pins = seedAddOnce(pins, pin)
		}
	}
	return pins, nil
}

// checkMirrorNodePins is mirrorNodePins, asked by sources before anything is built: an image nobody
// builds, or one whose repository this boot does not clone, would otherwise stop it an hour later.
func (s *seedPhases) checkMirrorNodePins(ctx context.Context, pc engine.PhaseContext, sourceRepos []string) error {
	pins, err := s.mirrorNodePins(ctx)
	if err != nil {
		return err
	}
	for _, version := range pins {
		image := seedImage(SeedMirrorNodeImage, version)
		if !seedContains(sourceRepos, SeedMirrorNodeRepo) {
			return errors.New("the platform pins the node mirror " + image +
				", which is built from " + model.Repo(SeedMirrorNodeRepo) + ", and the wrapper declares no " +
				"such submodule. Use a wrapper that declares it and rerun")
		}
		pc.Log("  the platform pins the node mirror " + image)
	}
	return nil
}

// mirrorNodeImages is THE NODE MIRROR'S IMAGE AT THE VERSION nodes-control PINS (qits-4827,
// qits-5922), built from that release's tag. This host's agent pulls it from the new store once its
// mirror is switched to agent, and no release step starts before the mirror serves. images-publish
// pushes it.
func (s *seedPhases) mirrorNodeImages() engine.Phase {
	return engine.Phase{ID: "seed-image-mirror-node", Title: "build the node mirror nodes-control pins",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			pins, err := s.mirrorNodePins(ctx)
			if err != nil {
				return err
			}
			var built, held []string
			for _, version := range pins {
				image := seedImage(SeedMirrorNodeImage, version)
				if s.boot.Docker.ImageExists(ctx, image) {
					pc.Log("  " + image + ": held")
					held = append(held, image)
				} else {
					if err := s.inTree(ctx, pc, SeedMirrorNodeRepo, version, func(tree string) error {
						dockerfile, err := os.ReadFile(filepath.Join(tree, model.DockerfilePath(SeedMirrorNodeRepo)))
						if err != nil {
							return err
						}
						return s.buildGoDaemon(ctx, pc, SeedMirrorNodeRepo, SeedMirrorNodeImage, version,
							string(dockerfile), tree)
					}); err != nil {
						return err
					}
					built = append(built, image)
				}
				if err := s.tagPublic(ctx, pc, SeedMirrorNodeImage, version); err != nil {
					return err
				}
			}
			if len(pins) == 0 {
				return engine.Skip("nodes-control pins no node mirror")
			}
			if len(built) == 0 {
				return engine.Skip("held: " + strings.Join(held, ", "))
			}
			pc.Note(strings.Join(built, ", "))
			return nil
		}}
}

// buildGoDaemon is one release of a Go daemon — the node mirror — built from the tree of its tag:
// its platform Go modules from the qits-maven-seed volume, the version as a build argument.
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
	built["oci"] = "the step images, qits/build-images/node-browser-base and qits/build-images/backup-runner"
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
