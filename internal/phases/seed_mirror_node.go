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

// --- the node mirror at the release qits-system pins (qits-5049) --------------------------------

// SeedMirrorNodeArg is the ARG of SeedSystemPinsFile that names the mirror a target's runner starts
// on its node, by image and version.
const SeedMirrorNodeArg = "MIRROR_NODE"

// SeedMirrorNodeImage is the node mirror's image, and SeedMirrorNodeRepo the model name of the
// repository it is built from.
const (
	SeedMirrorNodeImage = "qits/qits-mirror-node-go"
	SeedMirrorNodeRepo  = "mirror-node-godaemon"
)

// seedMirrorNodePin is the release of SeedMirrorNodeImage that the text of a SeedSystemPinsFile pins,
// which belongs to pinnedBy, and "" when it has no SeedMirrorNodeArg. A pin of anything else is refused: no node of the platform
// would have a mirror, and no release step starts without one. qits-system can still name the Java
// mirror there, which nothing builds any more (qits-5049).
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
// one the checkout of qits-system pins, which is the release the seed runs, and the one its main
// pins, which is what the train releases. They are the same one unless main is ahead of the release.
// After them the same two of nodes-control (qits-5767), whose agents run the mirror on the machines
// switched to them. None when neither pins one.
func (s *seedPhases) mirrorNodePins(ctx context.Context) ([]string, error) {
	b := s.boot
	repo := b.State.RepoDir("system")
	checkout, err := os.ReadFile(filepath.Join(repo, SeedSystemPinsFile))
	if err != nil {
		return nil, err
	}
	main, _ := b.Git.FileAt(ctx, repo, "main", SeedSystemPinsFile)
	nodes := b.State.RepoDir(model.NodesControl)
	nodesCheckout, err := os.ReadFile(filepath.Join(nodes, SeedSystemPinsFile))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	nodesMain, _ := b.Git.FileAt(ctx, nodes, "main", SeedSystemPinsFile)
	var pins []string
	for _, from := range []struct{ pinnedBy, text string }{{"qits-system", string(checkout)}, {"qits-system", main},
		{"nodes-control", string(nodesCheckout)}, {"nodes-control", nodesMain}} {
		pin, err := seedMirrorNodePin(from.text, from.pinnedBy)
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

// mirrorNodeImages is THE NODE MIRROR'S IMAGE AT THE VERSION qits-system PINS (qits-4827), built
// from that release's tag as the target's runner is (systemRunnerImage). This host's runner pulls it
// from the new store as soon as its target offers release memory, and no release step starts before
// the mirror serves. images-publish pushes it.
func (s *seedPhases) mirrorNodeImages() engine.Phase {
	return engine.Phase{ID: "seed-image-mirror-node", Title: "build the node mirror qits-system and nodes-control pin",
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
				return engine.Skip("neither qits-system nor nodes-control pins a node mirror")
			}
			if len(built) == 0 {
				return engine.Skip("held: " + strings.Join(held, ", "))
			}
			pc.Note(strings.Join(built, ", "))
			return nil
		}}
}
