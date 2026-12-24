package phases

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// THE PLATFORM IMAGES THE TRAIN'S DOCKERFILES PIN ARE IN THE NEW STORE BEFORE THE TRAIN
// (qits-4828), from real git repositories shaped like the estate of 2026-12-23. Java:
// TrainImagesTest.

const (
	seedWsRegistry = "registry.qits.${QITS_DOMAIN}/"
	seedWsOld      = "2026.1223.101"
	seedWsNew      = "2026.1223.102"
)

var seedWsEstateOnce struct {
	sync.Once
	estate *estate.Estate
	err    error
}

// seedWsFixture is the estate fixture's checkouts: EstateFixture.checkouts().
func seedWsFixture() estate.Checkouts { return estate.Fixture("../estate/testdata/estate") }

// seedWsEstate is what the platform is made of, as the estate fixture declares it.
func seedWsEstate(t *testing.T) *estate.Estate {
	t.Helper()
	seedWsEstateOnce.Do(func() {
		seedWsEstateOnce.estate, seedWsEstateOnce.err = estate.DeriveEstate(seedWsFixture())
	})
	if seedWsEstateOnce.err != nil {
		t.Fatal(seedWsEstateOnce.err)
	}
	return seedWsEstateOnce.estate
}

// seedWsTrain is the test's estate: its boot, its runner, and whether every image is held.
type seedWsTrain struct {
	boot       *Boot
	runner     *proctest.Scripted
	imagesHeld bool
	pc         *recorder
}

// seedWsAnEstateWhoseMainsPinOlderImages is the @BeforeEach.
func seedWsAnEstateWhoseMainsPinOlderImages(t *testing.T) *seedWsTrain {
	t.Helper()
	temp := t.TempDir()
	train := &seedWsTrain{pc: &recorder{}}
	git := proc.NewProcessRunner(nil)
	held := regexp.MustCompile(`echo '([^']+)'`)
	train.runner = proctest.NewScripted(func(command []string) proc.ProcessResult {
		if command[0] == "git" {
			// A repository this test has not made has no files.
			if info, err := os.Stat(command[2]); err == nil && info.IsDir() {
				return git.Run(context.Background(), proc.CmdOf(command), nil)
			}
			return proctest.OK()
		}
		if strings.HasPrefix(command[len(command)-1], "[ -f '/repo/") {
			// The seed volume holds everything it is asked for.
			var lines []string
			for _, match := range held.FindAllStringSubmatch(command[len(command)-1], -1) {
				lines = append(lines, match[1])
			}
			return proctest.OK(lines...)
		}
		if seedContains(command, "inspect") && !train.imagesHeld {
			return proctest.Failed()
		}
		return proctest.OK("cid")
	})
	src := filepath.Join(temp, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	train.boot = testBoot(t, map[string]string{"QITS_DOMAIN": "example.org", "QITS_PUBLIC_IP": "203.0.113.7",
		"QITS_SRC": src}, train.runner, nil)
	train.boot.State.WrapperDir = temp
	train.boot.State.SrcDir = src
	train.boot.deriveEstateFrom(seedWsFixture())

	release := "FROM " + seedWsRegistry + "hub/library/golang:1.27 AS build\n" +
		"ARG GOPROXY\nCOPY go.mod go.sum ./\nRUN go mod download\nCOPY . .\n" +
		"RUN GOPROXY=off go build -o /out/r .\n"
	train.commit(t, model.Release, seedWsOld, map[string]string{"go.mod": "module x\n", "go.sum": "",
		"docker/Dockerfile": release})
	train.commit(t, model.Release, seedWsNew, map[string]string{"main.go": "package main\n"})
	train.commit(t, "oci", seedWsOld, map[string]string{"node-browser-base/Dockerfile": "FROM scratch\n"})
	train.commit(t, "oci", seedWsNew, map[string]string{"release-tools.Dockerfile": "# FROM " + seedWsRegistry +
		"qits/qits-release:2026.1223.1\nARG QITS_RELEASE_IMAGE=" + seedWsRegistry + "qits/qits-release:" +
		seedWsOld + "\n", "testdata/Dockerfile": "FROM qits/none:" + seedWsOld + "\n"})
	train.commit(t, "platform-access-monorepo", seedWsOld, map[string]string{"a": "a"})
	train.commit(t, "platform-access-monorepo", seedWsNew, map[string]string{"a": "b"})
	// The release the consumers lead to pins the old images, and main the new ones.
	train.commit(t, "oci-workspace", seedWsOld, map[string]string{"Dockerfile": seedWsWorkspaceBase(seedWsOld)})
	train.commit(t, "oci-workspace", seedWsNew, map[string]string{"Dockerfile": seedWsWorkspaceBase(seedWsNew)})
	train.commit(t, model.WorkspaceDaemon, seedWsOld, map[string]string{"docker/Dockerfile": "ARG WORKSPACE_BASE=" +
		seedWsRegistry + "qits/workspace-base:" + seedWsOld + "\n"})
	consumer := "ARG WORKSPACE_IMAGE=" + seedWsRegistry + "qits/workspace:" + seedWsOld + "\n"
	train.commit(t, model.Workspaces, seedWsOld, map[string]string{"docker/Dockerfile": consumer})
	train.commit(t, model.Projects, seedWsOld, map[string]string{"docker/Dockerfile": consumer})
	train.commit(t, "system-runner-godaemon", seedWsOld, map[string]string{"a": "a"})
	train.commit(t, "mirror-node-daemon", seedWsOld, map[string]string{"pom.xml": "<project><version>" + seedWsOld +
		"</version></project>\n", "docker/Dockerfile": seedWsMirrorDockerfile()})
	train.commit(t, "mirror-node-godaemon", seedWsOld, map[string]string{"go.mod": "module " +
		"qits.example.com/qits-mirror-node-godaemon\n\nrequire qits.example.com/qits-integrations-golib v0.20261223.101\n",
		"docker/Dockerfile": seedWsGoMirrorDockerfile()})
	train.commit(t, "integrations-golib", seedWsOld, map[string]string{"go.mod": "module qits.example.com/qits-integrations-golib\n"})
	train.pinMirror(t, seedWsOld, "qits/qits-mirror-node:"+seedWsOld)
	return train
}

// pinMirror is a release of qits-system whose MIRROR_NODE names image.
func (w *seedWsTrain) pinMirror(t *testing.T, release, image string) {
	t.Helper()
	w.commit(t, "system", release, map[string]string{SeedSystemPinsFile: "ARG SYSTEM_RUNNER=" + seedWsRegistry +
		"qits/qits-system-runner-go:" + seedWsOld + "\nARG MIRROR_NODE=" + seedWsRegistry + image + "\n"})
}

// seedWsGoMirrorDockerfile is what the Go mirror's Dockerfile takes from the platform: the modules.
func seedWsGoMirrorDockerfile() string {
	return "FROM " + seedWsRegistry + "hub/library/golang:1.27 AS build\nARG QITS_VERSION=dev\n" +
		"COPY go.mod go.sum ./\nRUN GOPROXY=https://registry.qits.$QITS_DOMAIN/artifacts/go/go go mod download\n" +
		"COPY . .\nRUN GOPROXY=off go build -o /out/m .\nFROM alpine:3.22 AS image\nCOPY --from=build /out/m /m\n"
}

// seedWsMirrorDockerfile is what the mirror's Dockerfile takes from the platform: the two
// tarballs, the jars, a base.
func seedWsMirrorDockerfile() string {
	toolchain := "https://registry.qits.${QITS_DOMAIN}/artifacts/maven/maven/eu/wohlben/qits/toolchain/"
	return "ARG QITS_DOMAIN=example.org\nARG MUSL_URL=" + toolchain +
		"x86_64-linux-musl-native/11.2.1/x86_64-linux-musl-native-11.2.1.tgz\n" +
		"FROM scratch AS tarballs\nADD $MUSL_URL /musl.tgz\n" +
		"FROM " + seedWsRegistry + "quay/quarkus/builder:jdk-25 AS build\nCOPY . .\n" +
		"RUN export QITS_MAVEN_REPOSITORY_URL=\"${QITS_MAVEN_REPOSITORY_URL:-https://" +
		"registry.qits.$QITS_DOMAIN/artifacts/maven/maven}\"; ./mvnw package\n" +
		"FROM alpine:3.22 AS image\nCOPY --from=build /b /b\n"
}

func seedWsWorkspaceBase(version string) string {
	return "ARG BROWSER_BASE=" + seedWsRegistry + SeedBrowserBaseImage + ":" + version +
		"\nARG QITS_CLI_IMAGE=" + seedWsRegistry + SeedCliImage + ":" + version + "\n"
}

// commit is one released commit on main.
func (w *seedWsTrain) commit(t *testing.T, name, release string, files map[string]string) {
	t.Helper()
	repo := w.boot.State.RepoDir(name)
	for file, content := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(repo, file)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, file), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, arguments := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."},
		{"-c", "user.name=t", "-c", "user.email=t@example.org", "commit", "-qm", "x"}, {"tag", release}} {
		out, err := exec.Command("git", append([]string{"-C", repo}, arguments...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", arguments, err, out)
		}
	}
}

func seedWsAnyLine(lines []string, match func(string) bool) bool {
	for _, line := range lines {
		if match(line) {
			return true
		}
	}
	return false
}

// What images-publish pushes holds every pin: main's, and not only what the consumers lead to.
func TestSeedTrainEveryPinnedImageIsPushed(t *testing.T) {
	w := seedWsAnEstateWhoseMainsPinOlderImages(t)
	seed := newSeedPhases(w.boot)
	ctx := context.Background()

	runner, err := seedSystemRunnerVersion(w.boot)
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := seed.workspaceStoreImages(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pushed := pipelineStoreImagesWith(runner, workspace)
	contains := func(image pipelineStoreImage) bool {
		for _, p := range pushed {
			if p == image {
				return true
			}
		}
		return false
	}
	for _, want := range []pipelineStoreImage{{"qits/qits-release", seedWsOld}, {SeedCliImage, seedWsOld},
		{SeedCliImage, seedWsNew}, {SeedBrowserBaseImage, seedWsOld}, {SeedBrowserBaseImage, seedWsNew}} {
		if !contains(want) {
			t.Errorf("%v is not pushed: %v", want, pushed)
		}
	}
	pins, err := seed.trainImagePins(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(pins) != 7 {
		t.Errorf("pins = %v, want 7", pins)
	}
	for _, pin := range pins {
		if !contains(pin.Image) {
			t.Errorf("pinned %v is not pushed", pin.Image)
		}
	}
	unprovided, err := seed.unprovidedImages(ctx)
	if err != nil || len(unprovided) != 0 {
		t.Errorf("unprovided = %v, %v", unprovided, err)
	}
}

// An image nobody builds, and a release that is not there, are named with the file.
func TestSeedTrainAPinNobodyProvidesIsNamedWithItsFile(t *testing.T) {
	w := seedWsAnEstateWhoseMainsPinOlderImages(t)
	w.commit(t, "idp", seedWsOld, map[string]string{"docker/Dockerfile": "FROM " + seedWsRegistry + "qits/new-base:" +
		seedWsOld + "\nCOPY --from=" + seedWsRegistry + "qits/qits-release:2026.1223.999 /a /b\n"})

	unprovided, err := newSeedPhases(w.boot).unprovidedImages(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"qits/new-base:" + seedWsOld + " (pinned by qits-idp-goservice/docker/Dockerfile)",
		"qits/qits-release:2026.1223.999 (pinned by qits-idp-goservice/docker/Dockerfile)"}
	if strings.Join(unprovided, "\n") != strings.Join(want, "\n") {
		t.Errorf("unprovided = %q, want %q", unprovided, want)
	}
}

// builtFromItsTag is the assertions both builds share: exported at the tag, built from the
// tree, tagged under the registry, and the tree gone.
func (w *seedWsTrain) builtFromItsTag(t *testing.T, repository, name string) {
	t.Helper()
	tree := filepath.Join(w.boot.State.SrcDir, ".exports", repository+"@"+seedWsOld)
	lines := w.runner.Lines()
	if !seedWsAnyLine(lines, func(line string) bool {
		return strings.Contains(line, "worktree add") && strings.Contains(line, tree) && strings.HasSuffix(line, seedWsOld)
	}) {
		t.Errorf("no worktree add of %s at %s:\n%s", tree, seedWsOld, strings.Join(lines, "\n"))
	}
	if !seedWsAnyLine(lines, func(line string) bool {
		return strings.Contains(line, "buildctl") && strings.Contains(line, tree) && strings.Contains(line, "name="+name)
	}) {
		t.Errorf("no buildctl build of %s from %s", name, tree)
	}
	if !seedWsAnyLine(lines, func(line string) bool {
		return strings.HasSuffix(line, "tag "+name+" registry.qits.example.org/"+name)
	}) {
		t.Errorf("%s is not tagged under the registry", name)
	}
	if _, err := os.Stat(tree); !os.IsNotExist(err) {
		t.Errorf("%s is still there", tree)
	}
}

func (w *seedWsTrain) buildsNothing(t *testing.T) {
	t.Helper()
	if seedWsAnyLine(w.runner.Lines(), func(line string) bool { return strings.Contains(line, "buildctl") }) {
		t.Error("a held image was built again")
	}
}

// The older release is built from its own tag, and a rerun that has the image builds nothing.
func TestSeedTrainTheOlderReleaseIsBuiltFromItsTag(t *testing.T) {
	w := seedWsAnEstateWhoseMainsPinOlderImages(t)
	phase := newSeedPhases(w.boot).pinnedReleaseImages()

	if err := phase.Action(context.Background(), w.pc); err != nil {
		t.Fatal(err)
	}
	w.builtFromItsTag(t, "qits-release-service", "qits/qits-release:"+seedWsOld)

	w.imagesHeld = true
	w.runner.Argv = nil
	err := phase.Action(context.Background(), w.pc)
	if _, skipped := engine.IsSkip(err); !skipped {
		t.Fatalf("a held release is a skip, not %v", err)
	}
	w.buildsNothing(t)
}

// The node mirror's image comes from the tag qits-system pins, with every platform input out of
// the seed volume (qits-4827), and its pinned contracts are packed before.
func TestSeedTrainTheNodeMirrorIsBuiltFromItsTag(t *testing.T) {
	w := seedWsAnEstateWhoseMainsPinOlderImages(t)
	seed := newSeedPhases(w.boot)

	if err := seed.mirrorNodeImages().Action(context.Background(), w.pc); err != nil {
		t.Fatal(err)
	}
	w.builtFromItsTag(t, "qits-mirror-node-daemon", "qits/qits-mirror-node:"+seedWsOld)
	poms, err := seed.contractPoms(context.Background(), w.pc)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(poms, func(pom string) bool { return strings.Contains(pom, "<version>"+seedWsOld) }) {
		t.Errorf("no contract pom at the mirror's release %s: %v", seedWsOld, poms)
	}

	w.imagesHeld = true
	w.runner.Argv = nil
	err = seed.mirrorNodeImages().Action(context.Background(), w.pc)
	reason, skipped := engine.IsSkip(err)
	if !skipped || !strings.Contains(reason, "held: qits/qits-mirror-node:"+seedWsOld) {
		t.Fatalf("a held mirror is a skip naming it, not %v", err)
	}
	w.buildsNothing(t)
}

// A pinned mirror release that is not there is named like any other pin.
func TestSeedTrainAPinnedNodeMirrorWithoutItsReleaseIsNamed(t *testing.T) {
	w := seedWsAnEstateWhoseMainsPinOlderImages(t)
	w.pinMirror(t, seedWsNew, "qits/qits-mirror-node:2026.1223.999")

	unprovided, err := newSeedPhases(w.boot).unprovidedImages(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"qits/qits-mirror-node:2026.1223.999 (pinned by qits-system-goservice/" + SeedSystemPinsFile + ")"}
	if strings.Join(unprovided, "\n") != strings.Join(want, "\n") {
		t.Errorf("unprovided = %q, want %q", unprovided, want)
	}
}
