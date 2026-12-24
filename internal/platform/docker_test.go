package platform_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/host"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// The launcher's stand-in for this type: the platform Docker is the one the host half runs on.
var _ host.Docker = (*platform.Docker)(nil)

// A Docker runs commands, so it is a runner itself — which is what PrivateEdgeResolvers takes.
var _ proc.Runner = (*platform.Docker)(nil)

const dockerTestImage = "moby/buildkit:v0.33.0"

// --- DockerBuildTest ------------------------------------------------------------------------
//
// WHAT AN IMAGE BUILD OF THIS BOOTSTRAP ACTUALLY RUNS, ASSERTED WHOLE.
//
// The builds go to a buildkitd container rather than to the host daemon, and the client that
// drives it is the same pinned image with its entrypoint replaced — the host has no buildctl
// binary. Nothing about that is provable without a daemon except the command lines, and a flag
// dropped in one of them is a bootstrap that gets minutes in before it breaks.
//
// No build argument and no secret rides along that the caller did not name: a seed build
// resolves the platform's jars out of a docker volume handed in as a named context, which is
// asserted here too.

func dockerTestContains(argv []string, word string) bool { return slices.Contains(argv, word) }

// coldHost is a host with no buildkitd and no legacy builders: the ordinary first build of a cold
// run.
func dockerTestColdHost() *proctest.Scripted {
	return proctest.NewScripted(func(argv []string) proc.ProcessResult {
		if dockerTestContains(argv, "inspect") {
			return proctest.Failed("No such container")
		}
		return proctest.OK("done")
	})
}

// dockerTestScrubbed replaces the random temp directory names by what they ARE before the argv
// is compared. Everything else is asserted literally.
func dockerTestScrubbed(temp string, argv []string) []string {
	root := regexp.QuoteMeta(temp)
	dockerfiles := regexp.MustCompile(root + `/dockerfile-[^:]+`)
	images := regexp.MustCompile(root + `/image-[^:/]+`)
	out := make([]string, len(argv))
	for i, arg := range argv {
		out[i] = images.ReplaceAllString(dockerfiles.ReplaceAllString(arg, "<dockerfiles>"), "<images>")
	}
	return out
}

// dockerTestBuildArgv is the build itself, which is the second-to-last command: the last one is
// the docker load.
func dockerTestBuildArgv(temp string, runner *proctest.Scripted) []string {
	return dockerTestScrubbed(temp, runner.Argv[len(runner.Argv)-2])
}

// containsSubsequence is assertj's: every wanted element, in order, not necessarily adjacent.
func dockerTestSubsequence[T any](have []T, want ...T) bool {
	i := 0
	for _, item := range have {
		if i < len(want) && reflect.DeepEqual(item, want[i]) {
			i++
		}
	}
	return i == len(want)
}

// containsSequence is assertj's: the wanted elements, adjacent and in order.
func dockerTestSequence(have []string, want ...string) bool {
	for i := 0; i+len(want) <= len(have); i++ {
		if slices.Equal(have[i:i+len(want)], want) {
			return true
		}
	}
	return false
}

func dockerTestNone(lines []string, match func(string) bool) bool {
	return !slices.ContainsFunc(lines, match)
}

func dockerTestMirror(t *testing.T, runner *proctest.Scripted) (string, proc.ProcessResult) {
	temp := t.TempDir()
	result := platform.NewDocker(runner).WithBuildScratch(temp).BuildFromStdin(context.Background(),
		"qits/platform-mirror:latest", "FROM quay.io/x\n", "/src/qits-mirror", nil, nil, nil)
	return temp, result
}

// THE BOUNDS THE BUILDX DRIVER-OPTS USED TO CARRY, AS DOCKER RUN FLAGS. There is no driver to hold
// them any more, and a build with no cgroup around it is what takes a machine down rather than a
// boot.
//
// Host network: the buildctl client dials the daemon on the host's loopback, and a build's RUN
// reaches the internet through the host's own network.
func TestDockerBuildTheFirstBuildOfARunCreatesTheBuildkitd(t *testing.T) {
	runner := dockerTestColdHost()
	dockerTestMirror(t, runner)

	if !dockerTestSubsequence(runner.Argv,
		[]string{"docker", "volume", "create", "qits-buildkitd-state"},
		[]string{"docker", "run", "-d", "--name", "qits-buildkitd",
			"--privileged", "--network", "host",
			"--restart", "unless-stopped",
			"--oom-score-adj", "500",
			"--memory", "9g", "--cpu-quota", "400000", "--cpuset-cpus", "0-3",
			"-v", "qits-buildkitd-state:/var/lib/buildkit",
			dockerTestImage,
			"--addr", "unix:///run/buildkit/buildkitd.sock",
			"--addr", "tcp://0.0.0.0:1234", "--oci-worker-net=host"}) {
		t.Fatalf("no buildkitd creation in\n%s", strings.Join(runner.Lines(), "\n"))
	}
}

// RERUN-SAFE, AND THE SECOND RUN IS THE INTERESTING ONE. After a first bootstrap the container is
// still standing (on an older host, re-ensured onto qits-net by the retired container
// orchestrator under the same name) — it answers the same address, and replacing it would throw
// the warm cache away.
func TestDockerBuildARunningBuildkitdIsAdoptedAndNothingIsCreated(t *testing.T) {
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		if dockerTestContains(argv, "{{.Names}}") {
			return proctest.OK("qits-buildkitd")
		}
		return proctest.OK("done")
	})
	dockerTestMirror(t, runner)

	if !dockerTestNone(runner.Lines(), func(l string) bool {
		return strings.HasPrefix(l, "docker run -d") || strings.HasPrefix(l, "docker start")
	}) {
		t.Fatalf("a running buildkitd was not adopted:\n%s", strings.Join(runner.Lines(), "\n"))
	}
}

// A stopped one is started rather than made again: its state volume is the cache.
func TestDockerBuildAStoppedBuildkitdIsStarted(t *testing.T) {
	runner := proctest.NewScripted(func([]string) proc.ProcessResult { return proctest.OK("done") })
	dockerTestMirror(t, runner)

	lines := runner.Lines()
	if !slices.Contains(lines, "docker start qits-buildkitd") ||
		!dockerTestNone(lines, func(l string) bool { return strings.HasPrefix(l, "docker run -d") }) {
		t.Fatalf("a stopped buildkitd was not started:\n%s", strings.Join(lines, "\n"))
	}
}

// THE BUILDX ERA IS SWEPT ON THE FIRST BUILD, AND EVERY NAME OF IT NOW. Nothing creates a
// qits-bootstrap-builder-* any more, so there is no current one to spare — and each one still
// standing holds a multi-gigabyte state volume that `buildx rm` is the only command able to name.
func TestDockerBuildEveryLegacyBuildxBuilderIsSweptOnTheFirstBuild(t *testing.T) {
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		if slices.Equal(argv, []string{"docker", "buildx", "ls"}) {
			return proctest.OK(
				"NAME/NODE                  DRIVER/ENDPOINT",
				"qits-bootstrap-builder-v4  docker-container",
				` \_ qits-bootstrap-builder-v40  \_ unix:///var/run/docker.sock`,
				"qits-bootstrap-builder-v5* docker-container",
				"somebody-elses             docker-container")
		}
		if dockerTestContains(argv, "inspect") {
			return proctest.Failed("No such container")
		}
		return proctest.OK("done")
	})
	dockerTestMirror(t, runner)

	lines := runner.Lines()
	if !slices.Contains(lines, "docker buildx rm qits-bootstrap-builder-v4") ||
		!slices.Contains(lines, "docker buildx rm qits-bootstrap-builder-v5") ||
		!dockerTestNone(lines, func(l string) bool { return strings.Contains(l, "qits-bootstrap-builder-v40") }) ||
		!dockerTestNone(lines, func(l string) bool { return strings.Contains(l, "somebody-elses") }) {
		t.Fatalf("the sweep is wrong:\n%s", strings.Join(lines, "\n"))
	}
}

// THE SEED IMAGES, WHOLE. The Dockerfile was rewritten in memory and is written to a scratch
// directory of its own — buildctl has no -f - — and the image comes back as a tar the host daemon
// is then made to load, which is what replaces buildx's --load.
func TestDockerBuildASeedBuildDrivesBuildctlAndCarriesNothingItWasNotGiven(t *testing.T) {
	runner := dockerTestColdHost()
	temp, _ := dockerTestMirror(t, runner)

	want := []string{"docker", "run", "--rm", "--network", "host",
		"-v", "/src/qits-mirror:/ctx:ro",
		"-v", "<dockerfiles>:/dfdir:ro",
		"-v", "<images>:/out",
		"--entrypoint", "buildctl", dockerTestImage,
		"--addr", "tcp://127.0.0.1:1234",
		"build", "--frontend", "dockerfile.v0",
		"--local", "context=/ctx",
		"--local", "dockerfile=/dfdir",
		"--opt", "filename=Dockerfile",
		"--output", "type=docker,name=qits/platform-mirror:latest,dest=/out/image.tar"}
	if got := dockerTestBuildArgv(temp, runner); !slices.Equal(got, want) {
		t.Fatalf("build argv\n got %q\nwant %q", got, want)
	}
	load := dockerTestScrubbed(temp, runner.Argv[len(runner.Argv)-1])
	if want := []string{"docker", "load", "-i", "<images>/image.tar"}; !slices.Equal(load, want) {
		t.Fatalf("load argv %q, want %q", load, want)
	}
}

// The rewritten text really is on disk where the mount points, under the name buildctl reads.
func TestDockerBuildTheRewrittenDockerfileIsTheFileTheFrontendIsPointedAt(t *testing.T) {
	var written []string
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		if dockerTestContains(argv, "buildctl") {
			written = append(written, dockerTestReadMounted(argv, "/dfdir", "Dockerfile"))
		}
		if dockerTestContains(argv, "inspect") {
			return proctest.Failed("No such container")
		}
		return proctest.OK("done")
	})

	platform.NewDocker(runner).WithBuildScratch(t.TempDir()).BuildFromStdin(context.Background(),
		"qits/platform-edge:latest", "FROM quay.io/rewritten\n", "/src/qits-edge", nil, nil, nil)

	if want := []string{"FROM quay.io/rewritten\n"}; !slices.Equal(written, want) {
		t.Fatalf("written %q, want %q", written, want)
	}
}

// A build's own arguments are passed as they are given.
func TestDockerBuildAnImagesOwnBuildArgsArePassed(t *testing.T) {
	runner := dockerTestColdHost()
	temp := t.TempDir()

	platform.NewDocker(runner).WithBuildScratch(temp).BuildFromStdin(context.Background(),
		"qits/platform-edge:latest", "FROM quay.io/x\n", "/src/qits-edge",
		[]string{"QITS_VARIANT=local"}, nil, nil)

	if !dockerTestSubsequence(dockerTestBuildArgv(temp, runner),
		"--opt", "build-arg:QITS_VARIANT=local",
		"--output", "type=docker,name=qits/platform-edge:latest,dest=/out/image.tar") {
		t.Fatalf("build args missing: %q", dockerTestBuildArgv(temp, runner))
	}
}

// THE STEP IMAGES NAME A DOCKERFILE THAT IS IN THE CHECKOUT, and buildctl takes the directory and
// the file name apart. So the caller hands both over rather than assembling a -f <path> somebody
// would have to parse back.
func TestDockerBuildAStepImageBuildNamesTheDockerfileInsideItsContext(t *testing.T) {
	runner := dockerTestColdHost()
	temp := t.TempDir()

	platform.NewDocker(runner).WithBuildScratch(temp).BuildWithFile(context.Background(),
		"qits/build-images/ci-base:latest", "/src/qits-build-images-oci/ci-base/Dockerfile",
		"/src/qits-build-images-oci", nil, "", "", nil)

	want := []string{"docker", "run", "--rm", "--network", "host",
		"-v", "/src/qits-build-images-oci:/ctx:ro",
		"-v", "/src/qits-build-images-oci/ci-base:/dfdir:ro",
		"-v", "<images>:/out",
		"--entrypoint", "buildctl", dockerTestImage,
		"--addr", "tcp://127.0.0.1:1234",
		"build", "--frontend", "dockerfile.v0",
		"--local", "context=/ctx",
		"--local", "dockerfile=/dfdir",
		"--opt", "filename=Dockerfile",
		"--output",
		"type=docker,name=qits/build-images/ci-base:latest,dest=/out/image.tar"}
	if got := dockerTestBuildArgv(temp, runner); !slices.Equal(got, want) {
		t.Fatalf("build argv\n got %q\nwant %q", got, want)
	}
}

// CI-SLOT IS ALSO EXPORTED AS A LAYOUT (qits-4061): release-tools starts from it, and
// qits-buildkitd cannot read the host daemon's images. The old layout is cleared first.
func TestDockerBuildAStepImageALaterBuildStartsFromIsAlsoALayout(t *testing.T) {
	runner := dockerTestColdHost()
	temp := t.TempDir()

	platform.NewDocker(runner).WithBuildScratch(temp).BuildWithFile(context.Background(),
		"qits/build-images/ci-slot:latest", "/src/qits-build-images-oci/ci-slot/Dockerfile",
		"/src/qits-build-images-oci", nil, "ci-slot", "ci-slot@latest", nil)

	clear := []string{"docker", "run", "--rm", "-v", "qits-oci-seed:/layouts", "--entrypoint", "rm",
		dockerTestImage, "-rf", "/layouts/ci-slot@latest"}
	if !slices.ContainsFunc(runner.Argv, func(a []string) bool { return slices.Equal(a, clear) }) {
		t.Fatalf("no layout clear in\n%s", strings.Join(runner.Lines(), "\n"))
	}
	build := dockerTestBuildArgv(temp, runner)
	if !dockerTestSubsequence(build, "--opt", "target=ci-slot") ||
		!dockerTestSubsequence(build,
			"--output", "type=docker,name=qits/build-images/ci-slot:latest,dest=/out/image.tar",
			"--output", "type=oci,name=qits/build-images/ci-slot:latest,tar=false,dest=/layouts/ci-slot@latest") {
		t.Fatalf("build argv %q", build)
	}
}

// A build that failed leaves nothing to load, and the failure is what the caller gets.
func TestDockerBuildAFailedBuildIsNeverLoaded(t *testing.T) {
	runner := proctest.NewScripted(func(argv []string) proc.ProcessResult {
		if dockerTestContains(argv, "buildctl") {
			return proctest.Failed("failed to solve")
		}
		if dockerTestContains(argv, "inspect") {
			return proctest.Failed("No such container")
		}
		return proctest.OK("done")
	})

	_, result := dockerTestMirror(t, runner)

	if result.OK() {
		t.Fatal("a failed build answered ok")
	}
	if !dockerTestNone(runner.Lines(), func(l string) bool { return strings.HasPrefix(l, "docker load") }) {
		t.Fatalf("a failed build was loaded:\n%s", strings.Join(runner.Lines(), "\n"))
	}
}

// dockerTestReadMounted reads a file the run mounted, out of the host path the -v names.
func dockerTestReadMounted(argv []string, at, name string) string {
	for i := 0; i < len(argv)-1; i++ {
		if argv[i] == "-v" && strings.Contains(argv[i+1], ":"+at) {
			dir := strings.Split(argv[i+1], ":")[0]
			data, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				return "unreadable: " + err.Error()
			}
			return string(data)
		}
	}
	return "no " + at + " mount"
}

// A VOLUME BECOMES A NAMED CONTEXT: mounted read-only into the client at /named/<name>, handed to
// buildctl as a local of that name, and to the frontend as context:<name>=local:<name> — which is
// what a Dockerfile's --mount=type=bind,from=<name> and COPY --from=<name> read.
func TestDockerBuildAVolumeContextIsMountedAndNamed(t *testing.T) {
	runner := dockerTestColdHost()
	temp := t.TempDir()

	platform.NewDocker(runner).WithBuildScratch(temp).BuildFromStdin(context.Background(),
		"qits/ci:latest", "FROM quay.io/x\n", "/src/qits-ci", nil,
		map[string]string{"qits-m2": "qits-maven-seed"}, nil)

	want := []string{"docker", "run", "--rm", "--network", "host",
		"-v", "/src/qits-ci:/ctx:ro",
		"-v", "<dockerfiles>:/dfdir:ro",
		"-v", "<images>:/out",
		"-v", "qits-maven-seed:/named/qits-m2:ro",
		"--entrypoint", "buildctl", dockerTestImage,
		"--addr", "tcp://127.0.0.1:1234",
		"build", "--frontend", "dockerfile.v0",
		"--local", "context=/ctx",
		"--local", "dockerfile=/dfdir",
		"--opt", "filename=Dockerfile",
		"--local", "qits-m2=/named/qits-m2",
		"--opt", "context:qits-m2=local:qits-m2",
		"--output", "type=docker,name=qits/ci:latest,dest=/out/image.tar"}
	if got := dockerTestBuildArgv(temp, runner); !slices.Equal(got, want) {
		t.Fatalf("build argv\n got %q\nwant %q", got, want)
	}
}

// No secret of any kind reaches a build: there is no server left to present one to.
func TestDockerBuildNoBuildCarriesASecret(t *testing.T) {
	runner := dockerTestColdHost()
	temp := t.TempDir()

	platform.NewDocker(runner).WithBuildScratch(temp).BuildFromStdin(context.Background(),
		"qits/ci:latest", "FROM quay.io/x\n", "/src/qits-ci", nil,
		map[string]string{"qits-m2": "qits-maven-seed"}, nil)

	build := dockerTestBuildArgv(temp, runner)
	if slices.Contains(build, "--secret") || !dockerTestNone(build, func(a string) bool {
		return strings.Contains(a, "/secrets") || strings.Contains(a, "QITS_MAVEN_REPOSITORY_URL")
	}) {
		t.Fatalf("a build carried a secret: %q", build)
	}
}

// THE HOST HALF BUILDS THE PAYLOAD IMAGE ON THE HOST DAEMON, AND IT IS THE ONE BUILD THAT DOES. It
// makes the container the phases run in, so it happens before any phase and therefore before any
// buildkitd exists.
func TestDockerBuildThePayloadImageIsBuiltOnTheHostDaemon(t *testing.T) {
	runner := proctest.NewScripted(func([]string) proc.ProcessResult { return proctest.OK("done") })

	platform.NewDocker(runner).BuildOnHostDaemon(context.Background(), "qits-bootstrap:abc",
		"/src/cli/docker/Dockerfile", "/src/cli", nil, nil)
	// A build argument goes right after the verb (port gap #27: QITS_ORG_URL).
	platform.NewDocker(runner).BuildOnHostDaemon(context.Background(), "qits-bootstrap:abc",
		"/src/cli/docker/Dockerfile", "/src/cli", []string{"QITS_ORG_URL=https://git.example.org/org"}, nil)

	want := [][]string{{"docker", "build", "-f", "/src/cli/docker/Dockerfile", "-t",
		"qits-bootstrap:abc", "/src/cli"},
		{"docker", "build", "--build-arg", "QITS_ORG_URL=https://git.example.org/org", "-f",
			"/src/cli/docker/Dockerfile", "-t", "qits-bootstrap:abc", "/src/cli"}}
	if !reflect.DeepEqual(runner.Argv, want) {
		t.Fatalf("argv %q, want %q", runner.Argv, want)
	}
	if runner.Cmds[0].Timeout() != 4*time.Hour {
		t.Fatalf("timeout %v", runner.Cmds[0].Timeout())
	}
}

// A PLATFORM-BUILT BASE IS READ FROM THE RUN'S OCI LAYOUT VOLUME AND FROM NO REGISTRY: the client
// mounts qits-oci-seed, hands each layout over as --oci-layout, and names it for the FROM it
// replaces by digest. An image a later build starts from is exported there too, beside the docker
// output — after its directory is emptied, since a layout is a content store that would otherwise
// be merged into.
func TestDockerBuildALocalBaseIsANamedOciLayoutContextAndAnExportedImageAnotherLayout(t *testing.T) {
	runner := dockerTestColdHost()
	temp := t.TempDir()
	digest := "sha256:" + strings.Repeat("a", 64)

	platform.NewDocker(runner).WithBuildScratch(temp).BuildSeedImage(context.Background(),
		"qits/workspace-base:1", "FROM ${BROWSER_BASE}\n", "/src/oci",
		[]string{"QITS_CLI_VERSION=2"}, map[string]string{},
		[]platform.DockerLocalBase{{Reference: "qits/build-images/node-browser-base:3",
			Layout: "node-browser-base@3", Digest: digest}},
		"workspace-base@1", "", nil)

	clear := []string{"docker", "run", "--rm", "-v", "qits-oci-seed:/layouts", "--entrypoint", "rm",
		dockerTestImage, "-rf", "/layouts/workspace-base@1"}
	if !slices.ContainsFunc(runner.Argv, func(a []string) bool { return slices.Equal(a, clear) }) {
		t.Fatalf("no layout clear in\n%s", strings.Join(runner.Lines(), "\n"))
	}
	build := dockerTestBuildArgv(temp, runner)
	if !dockerTestSubsequence(build, "-v", "qits-oci-seed:/layouts", "--entrypoint", "buildctl", dockerTestImage) ||
		!dockerTestSubsequence(build, "--oci-layout", "base0=/layouts/node-browser-base@3",
			"--opt", "context:qits/build-images/node-browser-base:3=oci-layout://base0@"+digest) ||
		!dockerTestSubsequence(build, "--opt", "build-arg:QITS_CLI_VERSION=2") ||
		!dockerTestSubsequence(build,
			"--output", "type=docker,name=qits/workspace-base:1,dest=/out/image.tar",
			"--output", "type=oci,name=qits/workspace-base:1,tar=false,dest=/layouts/workspace-base@1") {
		t.Fatalf("build argv %q", build)
	}
}

// A build that only READS a layout mounts the volume read-only and exports nothing to it.
func TestDockerBuildABuildThatOnlyReadsALayoutMountsItReadOnly(t *testing.T) {
	runner := dockerTestColdHost()
	temp := t.TempDir()
	digest := "sha256:" + strings.Repeat("b", 64)

	platform.NewDocker(runner).WithBuildScratch(temp).BuildSeedImage(context.Background(),
		"qits/workspace:1", "FROM ${WORKSPACE_BASE}\n", "/src/wd", nil,
		map[string]string{"qits-m2": "qits-maven-seed"},
		[]platform.DockerLocalBase{{Reference: "qits/workspace-base:1", Layout: "workspace-base@1", Digest: digest}},
		"", "", nil)

	build := dockerTestBuildArgv(temp, runner)
	if !slices.Contains(build, "qits-oci-seed:/layouts:ro") ||
		!dockerTestNone(build, func(a string) bool { return strings.HasPrefix(a, "type=oci") }) {
		t.Fatalf("build argv %q", build)
	}
	if slices.ContainsFunc(runner.Argv, func(a []string) bool { return slices.Contains(a, "-rf") }) {
		t.Fatalf("a read-only build cleared a layout:\n%s", strings.Join(runner.Lines(), "\n"))
	}
}

// The digest a dependent build names is the first manifest of the layout's index.
func TestDockerBuildTheLayoutDigestIsTheIndexsFirstManifest(t *testing.T) {
	digest := "sha256:" + strings.Repeat("c", 64)
	cases := []struct{ index, want string }{
		{`{"schemaVersion":2,"manifests":[{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest": "` +
			digest + `","size":1}]}`, digest},
		{"", ""},
	}
	for _, c := range cases {
		if got := platform.DockerIndexDigest(c.index); got != c.want {
			t.Errorf("DockerIndexDigest(%q) = %q, want %q", c.index, got, c.want)
		}
	}

	held := proctest.NewScripted(func([]string) proc.ProcessResult {
		return proctest.OK(`{"manifests":[{"digest":"` + digest + `"}]}`)
	})
	if got := platform.NewDocker(held).LayoutDigest(context.Background(), "workspace-base@1"); got != digest {
		t.Fatalf("LayoutDigest = %q", got)
	}
	want := []string{"docker", "run", "--rm", "-v", "qits-oci-seed:/layouts:ro", "--entrypoint", "cat",
		dockerTestImage, "/layouts/workspace-base@1/index.json"}
	if !slices.Equal(held.Argv[0], want) {
		t.Fatalf("argv %q, want %q", held.Argv[0], want)
	}
	missing := proctest.NewScripted(func([]string) proc.ProcessResult { return proctest.Failed("no such file") })
	if got := platform.NewDocker(missing).LayoutDigest(context.Background(), "workspace-base@1"); got != "" {
		t.Fatalf("a missing layout answered %q", got)
	}
}

// --- DockerNetworkTest ----------------------------------------------------------------------
//
// The one shared network, and the driver it is made with. A swarm service cannot attach a bridge
// — measured — so every network this program creates is an attachable overlay, and a bridge of
// the same name is a platform that would fail at its first service instead of here.

func dockerTestAnswering(driver string, create proc.ProcessResult) *proctest.Scripted {
	return proctest.NewScripted(func(argv []string) proc.ProcessResult {
		if dockerTestContains(argv, "inspect") {
			if driver == "" {
				return proctest.Failed("no such network")
			}
			return proctest.OK(driver)
		}
		return create
	})
}

func TestDockerNetworkEnsureNetwork(t *testing.T) {
	cases := []struct {
		name     string
		driver   string
		create   proc.ProcessResult
		wantLast []string // the last command, when one is asserted
		created  bool     // whether a network create may appear at all
		errHas   []string // nil: no error
	}{
		{name: "an absent network is created as an attachable overlay", create: proctest.OK("f00d"),
			wantLast: []string{"docker", "network", "create", "-d", "overlay", "--attachable", "qits-net"},
			created:  true},
		{name: "an overlay that is already there is adopted", driver: "overlay", create: proctest.OK()},
		// The platform is re-bootstrapped rather than migrated, so the way out is a removal.
		{name: "a bridge of the same name stops the run", driver: "bridge", create: proctest.OK(),
			errHas: []string{"already exists as a bridge network", "docker network rm qits-net"}},
		// ci and the deployer ensure this network too, and whoever won the race made the same one.
		{name: "a second creator in the same moment is not a failure", created: true,
			create: proctest.Failed("Error response from daemon: network with name qits-net already exists")},
		{name: "a create that failed for any other reason stops the run", created: true,
			create: proctest.Failed("Error response from daemon: This node is not a swarm manager"),
			errHas: []string{"not a swarm manager"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			runner := dockerTestAnswering(c.driver, c.create)
			err := platform.NewDocker(runner).EnsureNetwork(context.Background(), "qits-net", nil)
			dockerTestCheckErr(t, err, c.errHas)
			if c.wantLast != nil && !slices.Equal(runner.Argv[len(runner.Argv)-1], c.wantLast) {
				t.Fatalf("last %q, want %q", runner.Argv[len(runner.Argv)-1], c.wantLast)
			}
			if !c.created && !dockerTestNone(runner.Lines(), func(l string) bool { return strings.Contains(l, "network create") }) {
				t.Fatalf("a network was created:\n%s", strings.Join(runner.Lines(), "\n"))
			}
		})
	}
}

func dockerTestCheckErr(t *testing.T, err error, has []string) {
	t.Helper()
	if has == nil {
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return
	}
	if err == nil {
		t.Fatalf("no error, want one containing %q", has)
	}
	for _, h := range has {
		if !strings.Contains(err.Error(), h) {
			t.Fatalf("error %q does not contain %q", err, h)
		}
	}
}

// --- qits-private: the deployer's encrypted overlay (qits-2811) ------------------------------

// Made the way qits-deployments makes it, flag for flag: attachable, encrypted from birth, on the
// subnet the private edge's allow-list names, with the label the deployer finds it by.
func TestDockerNetworkAnAbsentPrivateNetworkIsCreatedAsTheDeployersEncryptedOverlay(t *testing.T) {
	runner := dockerTestAnswering("", proctest.OK("f00d"))

	if err := platform.NewDocker(runner).EnsurePrivateNetwork(context.Background(), "qits-private", nil); err != nil {
		t.Fatal(err)
	}

	want := []string{"docker", "network", "create", "-d", "overlay", "--attachable",
		"--opt", "encrypted", "--subnet", "10.231.0.0/20",
		"--label", "qits.platform.deployments.network=private", "qits-private"}
	if got := runner.Argv[len(runner.Argv)-1]; !slices.Equal(got, want) {
		t.Fatalf("argv %q, want %q", got, want)
	}
}

// It is the estate's network: whatever stands under that name is adopted, never recreated.
func TestDockerNetworkAnExistingPrivateNetworkIsAdoptedWhateverItIs(t *testing.T) {
	for _, driver := range []string{"overlay", "bridge"} {
		runner := dockerTestAnswering(driver, proctest.OK())
		var said []string

		if err := platform.NewDocker(runner).EnsurePrivateNetwork(context.Background(), "qits-private",
			func(line string) { said = append(said, line) }); err != nil {
			t.Fatal(err)
		}

		if !dockerTestNone(runner.Lines(), func(l string) bool {
			return strings.Contains(l, "network create") || strings.Contains(l, "network rm")
		}) {
			t.Fatalf("%s: the network was touched:\n%s", driver, strings.Join(runner.Lines(), "\n"))
		}
		want := 1
		if driver == "overlay" {
			want = 0
		}
		if len(said) != want {
			t.Fatalf("%s: said %q", driver, said)
		}
	}
}

func TestDockerNetworkThePrivateNetworksCreateFailures(t *testing.T) {
	cases := []struct {
		name   string
		create proc.ProcessResult
		errHas []string
	}{
		// The deployer ensures it too, and whoever won the race made the same one.
		{"a second creator of the private network is not a failure",
			proctest.Failed("Error response from daemon: network with name qits-private already exists"), nil},
		{"a private network that cannot be created stops the run",
			proctest.Failed("Error response from daemon: Pool overlaps with other one on this address space"),
			[]string{"encrypted overlay network qits-private", "Pool overlaps"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := platform.NewDocker(dockerTestAnswering("", c.create)).
				EnsurePrivateNetwork(context.Background(), "qits-private", nil)
			dockerTestCheckErr(t, err, c.errHas)
		})
	}
}

// The daemon's two answers, from one docker info.
func TestDockerNetworkTheSwarmStateIsReadWithItsControlPlane(t *testing.T) {
	runner := proctest.NewScripted(func([]string) proc.ProcessResult { return proctest.OK("active true") })

	if got := platform.NewDocker(runner).Swarm(context.Background()); got != (platform.DockerSwarm{State: "active", Manager: true}) {
		t.Fatalf("swarm %+v", got)
	}
	want := []string{"docker", "info", "--format", "{{.Swarm.LocalNodeState}} {{.Swarm.ControlAvailable}}"}
	if !slices.Equal(runner.Argv[0], want) {
		t.Fatalf("argv %q, want %q", runner.Argv[0], want)
	}
}

// --- DockerStackTest ------------------------------------------------------------------------
//
// The stack and service commands, at the only level that can be proven without a daemon: the
// exact argv. A flag dropped here is a bootstrap that gets further than it should before it
// breaks.

func dockerTestOutput(output ...string) *proctest.Scripted {
	return proctest.NewScripted(func([]string) proc.ProcessResult { return proctest.OK(output...) })
}

func TestDockerStack(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		output []string
		call   func(d *platform.Docker) []string // what the call answered, when it is a list
		want   []string                          // the last argv
		answer []string
	}{
		// --resolve-image never, and the spelling matters twice over: the flag is
		// --no-resolve-image on service create and neither works for the other command, and
		// without it docker asks a registry to resolve qits/ci:latest — a local tag no registry
		// has ever heard of. And no --prune: what the file leaves out is the deployer's, not this
		// program's to remove.
		{name: "the stack is deployed without resolving local tags",
			output: []string{"Creating service qits_prod-qits-ci"},
			call: func(d *platform.Docker) []string {
				d.StackDeploy(ctx, "/w/docker-compose.qits.yml", platform.DockerStack, 30*time.Minute, nil)
				return nil
			},
			want: []string{"docker", "stack", "deploy", "--resolve-image", "never", "-c",
				"/w/docker-compose.qits.yml", "qits"}},
		{name: "deploying a subset prunes nothing",
			output: []string{"Updating service qits_prod-qits-ci"},
			call: func(d *platform.Docker) []string {
				d.StackDeploy(ctx, "/w/docker-stack.qits.partial.yml", platform.DockerStack, 30*time.Minute, nil)
				return nil
			},
			want: []string{"docker", "stack", "deploy", "--resolve-image", "never", "-c",
				"/w/docker-stack.qits.partial.yml", "qits"}},
		{name: "the stack is removed by name",
			output: []string{"Removing service qits_prod-qits-ci"},
			call: func(d *platform.Docker) []string {
				d.StackRm(ctx, platform.DockerStack, nil)
				return nil
			},
			want: []string{"docker", "stack", "rm", "qits"}},
		// What docker ps used to answer, now that a task's container carries a made-up name.
		{name: "the service names are listed by name",
			output: []string{"qits_prod-qits-ci", "qits_qits-idp"},
			call:   func(d *platform.Docker) []string { return d.ServiceNames(ctx) },
			want:   []string{"docker", "service", "ls", "--format", "{{.Name}}"},
			answer: []string{"qits_prod-qits-ci", "qits_qits-idp"}},
		{name: "a label filter is passed through",
			output: []string{"qits-pd-prod-qits-ci"},
			call: func(d *platform.Docker) []string {
				return d.ServiceNamesFiltered(ctx, "label=qits.platform.deployments.app-name")
			},
			want: []string{"docker", "service", "ls", "--filter",
				"label=qits.platform.deployments.app-name", "--format", "{{.Name}}"},
			answer: []string{"qits-pd-prod-qits-ci"}},
		// One call, however many names: service rm takes them all.
		{name: "services are removed in one call",
			output: []string{"qits_prod-qits-ci", "qits_prod-qits-events"},
			call: func(d *platform.Docker) []string {
				d.ServiceRm(ctx, []string{"qits_prod-qits-ci", "qits_prod-qits-events"}, nil)
				return nil
			},
			want: []string{"docker", "service", "rm", "qits_prod-qits-ci", "qits_prod-qits-events"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			runner := dockerTestOutput(c.output...)
			answer := c.call(platform.NewDocker(runner))
			if got := runner.Argv[len(runner.Argv)-1]; !slices.Equal(got, c.want) {
				t.Fatalf("argv %q, want %q", got, c.want)
			}
			if slices.Contains(runner.Argv[len(runner.Argv)-1], "--prune") {
				t.Fatal("--prune")
			}
			if c.answer != nil && !slices.Equal(answer, c.answer) {
				t.Fatalf("answer %q, want %q", answer, c.answer)
			}
		})
	}
}

// The qualified name a stack gives a service; the bare alias resolves too, and is the address.
func TestDockerStackAStackQualifiesItsServiceNames(t *testing.T) {
	if got := platform.DockerStackService(platform.DockerStack, "prod-qits-ci"); got != "qits_prod-qits-ci" {
		t.Fatalf("got %q", got)
	}
}
