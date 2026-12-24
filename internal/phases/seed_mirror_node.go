package phases

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
)

// --- the node mirror: which one qits-system pins, and how each is built (qits-5049) ------------

// SeedMirrorNodeArg is the ARG of SeedSystemPinsFile that names the mirror a target's runner starts
// on its node, by image and version.
const SeedMirrorNodeArg = "MIRROR_NODE"

// SeedMirrorNodeImage is the Java node mirror, and SeedMirrorNodeDaemon its repository.
const (
	SeedMirrorNodeImage  = "qits/qits-mirror-node"
	SeedMirrorNodeDaemon = "mirror-node-daemon"
)

// SeedGoMirrorNodeImage is the Go node mirror, and SeedGoMirrorNodeDaemon its repository.
const (
	SeedGoMirrorNodeImage  = "qits/qits-mirror-node-go"
	SeedGoMirrorNodeDaemon = "mirror-node-godaemon"
)

// seedMirrorNode is one node mirror this boot can build. The runner starts either the same way:
// container name, volumes and health check are the same.
type seedMirrorNode struct {
	Image      string
	Repository string
	// Java is a musl native build out of jars and the toolchain tarballs; else it is a Go build.
	Java bool
}

// seedMirrorNodes is every node mirror this boot can build.
var seedMirrorNodes = []seedMirrorNode{
	{Image: SeedMirrorNodeImage, Repository: SeedMirrorNodeDaemon, Java: true},
	{Image: SeedGoMirrorNodeImage, Repository: SeedGoMirrorNodeDaemon},
}

// seedMirrorNodePin is one node mirror at the release qits-system pins.
type seedMirrorNodePin struct {
	seedMirrorNode
	Version string
}

func (p seedMirrorNodePin) storeImage() pipelineStoreImage {
	return pipelineStoreImage{Repository: p.Image, Tag: p.Version}
}

// seedMirrorNodePinOf is the node mirror that the text of a SeedSystemPinsFile pins, and false when
// it has no SeedMirrorNodeArg. A pin of anything but a release of one of seedMirrorNodes is refused:
// no node of the platform would have a mirror, and no release step starts without one.
func seedMirrorNodePinOf(pins string) (seedMirrorNodePin, bool, error) {
	reference, declared := platform.SeedArgDefault(pins, SeedMirrorNodeArg)
	if !declared {
		return seedMirrorNodePin{}, false, nil
	}
	version, tagged := platform.SeedTagOf(reference)
	var known []string
	for _, mirror := range seedMirrorNodes {
		if tagged && seedSystemRunnerRelease.MatchString(version) &&
			strings.HasSuffix(reference, "/"+seedImage(mirror.Image, version)) {
			return seedMirrorNodePin{seedMirrorNode: mirror, Version: version}, true, nil
		}
		known = append(known, mirror.Image+" from "+model.Repo(mirror.Repository))
	}
	return seedMirrorNodePin{}, false, errors.New("qits-system's " + SeedSystemPinsFile + " says `ARG " +
		SeedMirrorNodeArg + "=" + reference + "`, and this boot builds a released " +
		strings.Join(known, " or ") + " and no other node mirror. Release a qits-system that pins one " +
		"of them and rerun")
}

// mirrorNodePins is WHICH NODE MIRRORS THIS BOOT BUILDS AND PUTS INTO THE STORE: the one the
// checkout of qits-system pins, which is the release the seed runs, and the one its main pins, which
// is what the train releases. They are the same one unless main is ahead of the release. None when
// qits-system pins none.
func (s *seedPhases) mirrorNodePins(ctx context.Context) ([]seedMirrorNodePin, error) {
	b := s.boot
	repo := b.State.RepoDir("system")
	checkout, err := os.ReadFile(filepath.Join(repo, SeedSystemPinsFile))
	if err != nil {
		return nil, err
	}
	main, _ := b.Git.FileAt(ctx, repo, "main", SeedSystemPinsFile)
	var pins []seedMirrorNodePin
	for _, text := range []string{string(checkout), main} {
		pin, declared, err := seedMirrorNodePinOf(text)
		if err != nil {
			return nil, err
		}
		if declared && (len(pins) == 0 || pins[0] != pin) {
			pins = append(pins, pin)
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
	for _, pin := range pins {
		if !seedContains(sourceRepos, pin.Repository) {
			return errors.New("qits-system pins the node mirror " + seedImage(pin.Image, pin.Version) +
				", which is built from " + model.Repo(pin.Repository) + ", and the wrapper declares no " +
				"such submodule. Use a wrapper that declares it and rerun")
		}
		pc.Log("  qits-system pins the node mirror " + seedImage(pin.Image, pin.Version))
	}
	return nil
}

// mirrorNodeImages is THE NODE MIRROR'S IMAGE AT THE VERSION qits-system PINS (qits-4827), built
// from that release's tag: the Java one as the Java qits binary is (qitsCliSeed), a static musl
// native build out of the qits-maven-seed volume; the Go one as the target's runner is
// (systemRunnerImage). This host's runner pulls it from the new store as soon as its target offers
// release memory, and no release step starts before the mirror serves. images-publish pushes it.
func (s *seedPhases) mirrorNodeImages() engine.Phase {
	return engine.Phase{ID: "seed-image-mirror-node", Title: "build the node mirror qits-system pins",
		Action: func(ctx context.Context, pc engine.PhaseContext) error {
			pins, err := s.mirrorNodePins(ctx)
			if err != nil {
				return err
			}
			var built, held []string
			for _, pin := range pins {
				image := seedImage(pin.Image, pin.Version)
				if s.boot.Docker.ImageExists(ctx, image) {
					pc.Log("  " + image + ": held")
					held = append(held, image)
				} else {
					build := s.buildGoMirrorNode
					if pin.Java {
						build = s.buildJavaMirrorNode
					}
					if err := s.inTree(ctx, pc, pin.Repository, pin.Version, func(tree string) error {
						return build(ctx, pc, pin, tree)
					}); err != nil {
						return err
					}
					built = append(built, image)
				}
				if err := s.tagPublic(ctx, pc, pin.Image, pin.Version); err != nil {
					return err
				}
			}
			if len(pins) == 0 {
				return engine.Skip("qits-system pins no node mirror")
			}
			if len(built) == 0 {
				return engine.Skip("held: " + strings.Join(held, ", "))
			}
			pc.Note(strings.Join(built, ", "))
			return nil
		}}
}

// buildJavaMirrorNode needs what seed-toolchain, the contract phases and maven-seed put into the
// qits-maven-seed volume.
func (s *seedPhases) buildJavaMirrorNode(ctx context.Context, pc engine.PhaseContext, pin seedMirrorNodePin, tree string) error {
	b := s.boot
	image := seedImage(pin.Image, pin.Version)
	path := model.DockerfilePath(pin.Repository)
	origin := model.Repo(pin.Repository) + "@" + pin.Version + "/" + path
	content, err := os.ReadFile(filepath.Join(tree, path))
	if err != nil {
		return err
	}
	committed := string(content)
	if err := s.requireToolchain(ctx, committed, origin); err != nil {
		return err
	}
	if err := s.mavenPreflight(ctx, pc, pin.Repository+"@"+pin.Version, tree); err != nil {
		return err
	}
	pc.Status("cold musl native build of " + image)
	dockerfile, err := seedQitsCliDockerfile(committed, origin, nil)
	if err != nil {
		return err
	}
	domain, err := b.Config.RequiredDomain()
	if err != nil {
		return err
	}
	return Must(b.Docker.BuildSeedImage(ctx, image, dockerfile, tree,
		[]string{"QITS_DOMAIN=" + domain}, seedVolumeContexts(), nil, "", "", pc.Log),
		"the build of "+image+" failed")
}

func (s *seedPhases) buildGoMirrorNode(ctx context.Context, pc engine.PhaseContext, pin seedMirrorNodePin, tree string) error {
	content, err := os.ReadFile(filepath.Join(tree, model.DockerfilePath(pin.Repository)))
	if err != nil {
		return err
	}
	return s.buildGoDaemon(ctx, pc, pin.Repository, pin.Image, pin.Version, string(content), tree)
}
