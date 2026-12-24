package phases

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// WHICH NODE MIRROR THE BOOT BUILDS IS WHAT THE MIRROR_NODE LINE OF qits-system NAMES (qits-5049):
// the Java one or the Go one, by image and version.

const seedMirrorGoOld = "qits/qits-mirror-node-go:" + seedWsOld

func TestSeedMirrorNodeTheLineNamesTheImageAndItsVersion(t *testing.T) {
	for _, test := range []struct{ image, repository string }{
		{"qits/qits-mirror-node", "qits-mirror-node-daemon"},
		{"qits/qits-mirror-node-go", "qits-mirror-node-godaemon"},
	} {
		pin, declared, err := seedMirrorNodePinOf("ARG MIRROR_NODE=" + seedWsRegistry + test.image + ":" + seedWsOld + "\n")
		if err != nil || !declared {
			t.Fatalf("%s: %v, %v", test.image, declared, err)
		}
		if pin.Image != test.image || pin.Version != seedWsOld || model.Repo(pin.Repository) != test.repository {
			t.Errorf("%s: %+v", test.image, pin)
		}
	}
	if _, declared, err := seedMirrorNodePinOf("ARG SYSTEM_RUNNER=x/y:1\n"); declared || err != nil {
		t.Errorf("a file without the line: %v, %v", declared, err)
	}
}

func TestSeedMirrorNodeAnUnknownImageIsRefusedWithTheKnownNames(t *testing.T) {
	for _, image := range []string{"qits/qits-mirror-node-rust:" + seedWsOld, "qits/qits-mirror-node-go:latest",
		"qits/qits-mirror-node-go", "other-qits/qits-mirror-node:" + seedWsOld} {
		_, _, err := seedMirrorNodePinOf("ARG MIRROR_NODE=" + seedWsRegistry + image + "\n")
		if err == nil {
			t.Fatalf("%s is taken", image)
		}
		for _, has := range []string{image, "qits/qits-mirror-node from qits-mirror-node-daemon",
			"qits/qits-mirror-node-go from qits-mirror-node-godaemon"} {
			if !strings.Contains(err.Error(), has) {
				t.Errorf("%q lacks %q", err, has)
			}
		}
	}
}

// The Go mirror is built as the runner is: from its tag, its platform modules out of the volume,
// the version as a build argument, and no Maven or toolchain container.
func TestSeedMirrorNodeTheGoMirrorIsBuiltAsTheRunnerIs(t *testing.T) {
	w := seedWsAnEstateWhoseMainsPinOlderImages(t)
	w.pinMirror(t, seedWsNew, seedMirrorGoOld)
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
	w.builtFromItsTag(t, "qits-mirror-node-godaemon", seedMirrorGoOld)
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
	if seedWsAnyLine(lines, func(line string) bool {
		return strings.Contains(line, "maven:3.9") || strings.Contains(line, "qits-mirror-node-daemon")
	}) {
		t.Errorf("something of the Java build ran: %s", strings.Join(lines, "\n"))
	}
	poms, err := seed.contractPoms(ctx, w.pc)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(poms, func(pom string) bool { return strings.Contains(pom, "<version>"+seedWsOld) }) {
		t.Error("the contracts of the Java mirror are packed")
	}

	w.imagesHeld = true
	w.runner.Argv = nil
	reason, skipped := engine.IsSkip(seed.mirrorNodeImages().Action(ctx, w.pc))
	if !skipped || !strings.Contains(reason, "held: "+seedMirrorGoOld) {
		t.Errorf("a held mirror: %v %q", skipped, reason)
	}
	w.buildsNothing(t)
}

// images-publish pushes the mirror the line names, and only that one counts as provided.
func TestSeedMirrorNodeThePinnedMirrorIsPushed(t *testing.T) {
	for _, line := range []string{"qits/qits-mirror-node:" + seedWsOld, seedMirrorGoOld} {
		w := seedWsAnEstateWhoseMainsPinOlderImages(t)
		if line == seedMirrorGoOld {
			w.pinMirror(t, seedWsNew, line)
		}
		seed := newSeedPhases(w.boot)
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
		if strings.Join(mirrors, " ") != line {
			t.Errorf("%s: pushed %v", line, mirrors)
		}
		unprovided, err := seed.unprovidedImages(context.Background())
		if err != nil || len(unprovided) != 0 {
			t.Errorf("%s: unprovided %v, %v", line, unprovided, err)
		}
	}
}

// The seed runs the checkout's release of qits-system and the train releases its main: while they
// pin different mirrors, both are built.
func TestSeedMirrorNodeAMainAheadOfTheReleaseNeedsBoth(t *testing.T) {
	w := seedWsAnEstateWhoseMainsPinOlderImages(t)
	w.pinMirror(t, seedWsNew, seedMirrorGoOld)
	if result := w.boot.Git.CheckoutDetached(context.Background(), w.boot.State.RepoDir("system"), seedWsOld, nil); !result.OK() {
		t.Fatal(result.TailText(3))
	}
	pins, err := newSeedPhases(w.boot).mirrorNodePins(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var images []string
	for _, pin := range pins {
		images = append(images, seedImage(pin.Image, pin.Version))
	}
	if want := "qits/qits-mirror-node:" + seedWsOld + " " + seedMirrorGoOld; strings.Join(images, " ") != want {
		t.Errorf("pins %v, want %s", images, want)
	}
}

// With the Go mirror the toolchain is not downloaded, and its Dockerfile is not even read: the
// repository may be gone. An old workspace base with a Java qits still needs it.
func TestSeedMirrorNodeTheToolchainIsForAJavaBuildOnly(t *testing.T) {
	w := seedWsAnEstateWhoseMainsPinOlderImages(t)
	seed := newSeedPhases(w.boot)
	wanted := func() bool {
		t.Helper()
		wanted, err := seed.toolchainWanted(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return wanted
	}
	if !wanted() {
		t.Error("the Java mirror needs the toolchain")
	}

	w.pinMirror(t, seedWsNew, seedMirrorGoOld)
	if err := os.RemoveAll(w.boot.State.RepoDir(SeedMirrorNodeDaemon)); err != nil {
		t.Fatal(err)
	}
	w.runner.Argv = nil
	err := seed.toolchainSeed().Action(context.Background(), w.pc)
	if reason, skipped := engine.IsSkip(err); !skipped || !strings.Contains(reason, "pins no Java node mirror") {
		t.Errorf("not a skip: %v", err)
	}
	if seedWsAnyLine(w.runner.Lines(), func(line string) bool { return strings.HasPrefix(line, "docker") }) {
		t.Errorf("docker was asked: %v", w.runner.Lines())
	}

	// A base release from before qits-4393: no QITS_CLI_IMAGE, the CLI's version in its pom.
	repo := w.boot.State.RepoDir("oci-workspace")
	w.commit(t, "oci-workspace", "2026.1223.103", map[string]string{
		"Dockerfile": "ARG BROWSER_BASE=" + seedWsRegistry + SeedBrowserBaseImage + ":" + seedWsOld + "\n",
		"pom.xml": "<project><properties><" + SeedCliPin + ">2026.1101.1</" + SeedCliPin +
			"></properties></project>\n"})
	w.commit(t, model.WorkspaceDaemon, seedWsNew, map[string]string{"docker/Dockerfile": "ARG WORKSPACE_BASE=" +
		seedWsRegistry + "qits/workspace-base:2026.1223.103\n"})
	w.commit(t, model.Workspaces, seedWsNew, map[string]string{"docker/Dockerfile": "ARG WORKSPACE_IMAGE=" +
		seedWsRegistry + "qits/workspace:" + seedWsNew + "\n"})
	if _, err := os.Stat(filepath.Join(repo, "pom.xml")); err != nil {
		t.Fatal(err)
	}
	if !wanted() {
		t.Error("a workspace base with a Java qits needs the toolchain")
	}
}

// sources asks before anything is built: an image nobody builds, and a mirror whose repository the
// wrapper does not declare. The one the line does not name may be missing.
func TestSourcesTheNodeMirrorIsCheckedBeforeAnythingIsBuilt(t *testing.T) {
	const line = "ARG MIRROR_NODE=registry.qits.${QITS_DOMAIN}/"
	for _, test := range []struct {
		name, image, declared string
		has                   []string
	}{
		{"the Java line without the Go repository", "qits/qits-mirror-node", "qits-mirror-node-daemon", nil},
		{"the Go line without the Java repository", "qits/qits-mirror-node-go", "qits-mirror-node-godaemon", nil},
		{"the Go line without its repository", "qits/qits-mirror-node-go", "qits-mirror-node-daemon",
			[]string{"qits/qits-mirror-node-go:" + seedPreRelease, "qits-mirror-node-godaemon", "declares no such submodule"}},
		{"an unknown image", "qits/qits-mirror", "qits-mirror-node-daemon",
			[]string{"qits/qits-mirror:" + seedPreRelease, "no other node mirror"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			b := seedPreWrapper(t, false, "qits/qits-system-runner-go")
			seedPreSubmodule(t, b, test.declared, map[string]string{"a": "a"})
			system := b.State.WrapperCheckout("system")
			pins := filepath.Join(system, SeedSystemPinsFile)
			content, err := os.ReadFile(pins)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(pins, append(content, (line+test.image+":"+seedPreRelease+"\n")...), 0o644); err != nil {
				t.Fatal(err)
			}
			seedPreGit(t, system, "-c", "user.name=t", "-c", "user.email=t@example.org", "commit", "-qam", "y")
			seedPreGit(t, system, "tag", "-f", seedPreRelease)

			recorded := &recorder{}
			err = newSeedPhases(b).sources().Action(context.Background(), recorded)
			if test.has == nil {
				if err != nil {
					t.Fatal(err)
				}
				if !b.Git.IsCheckout(filepath.Join(b.State.SrcDir, test.declared)) {
					t.Errorf("%s is not cloned", test.declared)
				}
				return
			}
			if err == nil {
				t.Fatal("the boot went on")
			}
			for _, has := range test.has {
				if !strings.Contains(err.Error(), has) {
					t.Errorf("%q lacks %q", err, has)
				}
			}
		})
	}
}
