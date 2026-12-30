package phases

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// WHICH NODE MIRROR THE BOOT BUILDS IS WHAT THE MIRROR_NODE LINE OF qits-system NAMES (qits-5049): a
// release of the Go one, and nothing else.

const seedMirrorOld = SeedMirrorNodeImage + ":" + seedWsOld

func TestSeedMirrorNodeTheLineNamesTheVersion(t *testing.T) {
	version, err := seedMirrorNodePin("ARG MIRROR_NODE="+seedWsRegistry+"qits/qits-mirror-node-go:"+seedWsOld+"\n", "qits-system")
	if err != nil || version != seedWsOld {
		t.Errorf("%q, %v", version, err)
	}
	if version, err := seedMirrorNodePin("ARG SYSTEM_RUNNER=x/y:1\n", "qits-system"); version != "" || err != nil {
		t.Errorf("a file without the line: %q, %v", version, err)
	}
}

// The Java mirror is one of them: an older qits-system still names it.
func TestSeedMirrorNodeAnyOtherImageIsRefusedWithTheKnownName(t *testing.T) {
	for _, image := range []string{"qits/qits-mirror-node:" + seedWsOld, "qits/qits-mirror-node-rust:" + seedWsOld,
		"qits/qits-mirror-node-go:latest", "qits/qits-mirror-node-go", "other-qits/qits-mirror-node-go:" + seedWsOld} {
		_, err := seedMirrorNodePin("ARG MIRROR_NODE="+seedWsRegistry+image+"\n", "qits-system")
		seedWsRefused(t, err, image+"`", "qits/qits-mirror-node-go from qits-mirror-node-godaemon",
			"the Java mirror qits/qits-mirror-node is retired",
			"Release a qits-system that pins qits/qits-mirror-node-go and rerun")
	}
}

// The mirror is built as the runner is: from its tag, its platform modules out of the volume, the
// version as a build argument, and no Maven container. A rerun that has the image builds nothing.
func TestSeedMirrorNodeIsBuiltAsTheRunnerIs(t *testing.T) {
	w := seedWsAnEstateWhoseMainsPinOlderImages(t)
	// A module is copied only from a repository the wrapper declares.
	if err := os.WriteFile(filepath.Join(w.boot.State.WrapperDir, ".gitmodules"), []byte(
		"[submodule \"qits-integrations-golib\"]\n\tpath = qits-integrations-golib\n\turl = ../qits-integrations-golib.git\n"),
		0o644); err != nil {
		t.Fatal(err)
	}
	seed := newSeedPhases(w.boot)
	ctx := context.Background()

	if err := seed.mirrorNodeImages().Action(ctx, w.pc); err != nil {
		t.Fatal(err)
	}
	w.builtFromItsTag(t, "qits-mirror-node-godaemon", seedMirrorOld)
	lines := w.runner.Lines()
	if !seedWsAnyLine(lines, func(line string) bool {
		return strings.Contains(line, "buildctl") && strings.Contains(line, "build-arg:QITS_VERSION="+seedWsOld)
	}) {
		t.Errorf("no build with the version: %s", strings.Join(lines, "\n"))
	}
	if !seedWsAnyLine(lines, func(line string) bool {
		return strings.Contains(line, "/qits-integrations-golib ") && strings.Contains(line, " worktree add ")
	}) {
		t.Errorf("the platform module is not copied: %s", strings.Join(lines, "\n"))
	}
	if seedWsAnyLine(lines, func(line string) bool { return strings.Contains(line, "maven:3.9") }) {
		t.Errorf("a Maven container ran: %s", strings.Join(lines, "\n"))
	}

	w.imagesHeld = true
	w.runner.Argv = nil
	reason, skipped := engine.IsSkip(seed.mirrorNodeImages().Action(ctx, w.pc))
	if !skipped || !strings.Contains(reason, "held: "+seedMirrorOld) {
		t.Errorf("a held mirror: %v %q", skipped, reason)
	}
	w.buildsNothing(t)
}

// images-publish pushes the mirror the line names, and it counts as provided.
func TestSeedMirrorNodeThePinnedMirrorIsPushed(t *testing.T) {
	seed := newSeedPhases(seedWsAnEstateWhoseMainsPinOlderImages(t).boot)
	images, err := seed.workspaceStoreImages(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var mirrors []string
	for _, image := range images {
		if strings.Contains(image.Repository, "mirror-node") {
			mirrors = append(mirrors, image.Repository+":"+image.Tag)
		}
	}
	if strings.Join(mirrors, " ") != seedMirrorOld {
		t.Errorf("pushed %v", mirrors)
	}
	unprovided, err := seed.unprovidedImages(context.Background())
	if err != nil || len(unprovided) != 0 {
		t.Errorf("unprovided %v, %v", unprovided, err)
	}
}

// The seed runs the checkout's release of qits-system and the train releases its main: while they
// pin different releases of the mirror, both are built.
func TestSeedMirrorNodeAMainAheadOfTheReleaseNeedsBoth(t *testing.T) {
	w := seedWsAnEstateWhoseMainsPinOlderImages(t)
	w.pinMirror(t, seedWsNew, SeedMirrorNodeImage+":"+seedWsNew)
	if result := w.boot.Git.CheckoutDetached(context.Background(), w.boot.State.RepoDir(model.NodesControl), seedWsOld, nil); !result.OK() {
		t.Fatal(result.TailText(3))
	}
	pins, err := newSeedPhases(w.boot).mirrorNodePins(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := seedWsOld + " " + seedWsNew; strings.Join(pins, " ") != want {
		t.Errorf("pins %v, want %s", pins, want)
	}
}

// sources asks before anything is built: a mirror nobody builds, and one whose repository the wrapper
// does not declare. The retired Java mirror's repository is not cloned, whether the wrapper still
// declares it (a release from before the archive) or not.
func TestSourcesTheNodeMirrorIsCheckedBeforeAnythingIsBuilt(t *testing.T) {
	const line = "ARG MIRROR_NODE=registry.qits.${QITS_DOMAIN}/"
	for _, test := range []struct {
		name, image string
		declared    []string
		has         []string
	}{
		{"the wrapper of today", "qits/qits-mirror-node-go", []string{"qits-mirror-node-godaemon"}, nil},
		{"a wrapper that still declares the Java mirror", "qits/qits-mirror-node-go",
			[]string{"qits-mirror-node-daemon", "qits-mirror-node-godaemon"}, nil},
		{"a wrapper without the mirror", "qits/qits-mirror-node-go", nil,
			[]string{"qits/qits-mirror-node-go:" + seedPreRelease, "qits-mirror-node-godaemon", "declares no such submodule"}},
		{"a nodes-control that pins the Java mirror", "qits/qits-mirror-node",
			[]string{"qits-mirror-node-daemon", "qits-mirror-node-godaemon"},
			[]string{"qits/qits-mirror-node:" + seedPreRelease, "the Java mirror qits/qits-mirror-node is retired"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			b := seedPreWrapper(t, false)
			for _, repository := range test.declared {
				seedPreSubmodule(t, b, repository, map[string]string{"a": "a"})
			}
			nodes := filepath.Join(b.State.WrapperDir, "services", "nodes-control-goservice")
			pins := filepath.Join(nodes, SeedSystemPinsFile)
			if err := os.MkdirAll(filepath.Dir(pins), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(pins, []byte(line+test.image+":"+seedPreRelease+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			seedPreGit(t, nodes, "add", ".")
			seedPreGit(t, nodes, "-c", "user.name=t", "-c", "user.email=t@example.org", "commit", "-qm", "y")
			seedPreGit(t, nodes, "tag", "-f", seedPreRelease)

			recorded := &recorder{}
			err := newSeedPhases(b).sources().Action(context.Background(), recorded)
			if test.has == nil {
				if err != nil {
					t.Fatal(err)
				}
				if !b.Git.IsCheckout(filepath.Join(b.State.SrcDir, "qits-mirror-node-godaemon")) {
					t.Error("the mirror's repository is not cloned")
				}
				if _, err := os.Stat(filepath.Join(b.State.SrcDir, "qits-mirror-node-daemon")); !os.IsNotExist(err) {
					t.Errorf("the retired mirror's repository is cloned: %v", err)
				}
				return
			}
			seedWsRefused(t, err, test.has...)
		})
	}
}
