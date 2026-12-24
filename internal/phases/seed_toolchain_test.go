package phases

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api/apitest"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/engine"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/platform"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/proc/proctest"
)

// The ports of SeedPhasesTest's cases for the toolchain, the contract jars, the runner image and
// phase 1's builds.

// seedToolEstate is the estate fixture: EstateFixture.checkouts().
const seedToolEstate = "../estate/testdata/estate"

// seedToolSystemPins is the file the Go qits-system pins its images in, cut to the runner's line.
const seedToolSystemPins = "ARG QITS_DOMAIN=example.org\n" +
	"ARG SYSTEM_RUNNER=registry.qits.${QITS_DOMAIN}/qits/qits-system-runner-go:2026.930.132340\n" +
	"FROM ${SYSTEM_RUNNER} AS system-runner\n"

func seedToolContains(t *testing.T, what, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("%s does not contain %q:\n%s", what, part, text)
		}
	}
}

func seedToolLacks(t *testing.T, what, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if strings.Contains(text, part) {
			t.Errorf("%s contains %q:\n%s", what, part, text)
		}
	}
}

func seedToolAny(lines []string, match func(string) bool) bool {
	for _, line := range lines {
		if match(line) {
			return true
		}
	}
	return false
}

// seedToolSystemBoot is a boot whose sources directory is this test's, holding a system checkout
// that pins the runner. Java: systemBoot.
func seedToolSystemBoot(t *testing.T, temp string, runner proc.Runner) *Boot {
	t.Helper()
	b := testBoot(t, map[string]string{"QITS_MACHINE_AUTH": "0", "QITS_DOMAIN": "qits-dev.eu",
		"QITS_SRC": filepath.Join(temp, "src")}, runner, apitest.New())
	b.deriveEstateFrom(estate.Fixture(seedToolEstate))
	b.State.SrcDir = filepath.Join(temp, "src")
	b.State.WrapperDir = temp
	seedToolPinsFile(t, b, seedToolSystemPins)
	return b
}

func seedToolPinsFile(t *testing.T, b *Boot, text string) {
	t.Helper()
	pins := filepath.Join(b.State.RepoDir("system"), SeedSystemPinsFile)
	if err := os.MkdirAll(filepath.Dir(pins), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pins, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Java: theRunnerIsTheVersionQitsSystemPins.
func TestSeedTheRunnerIsTheVersionQitsSystemPins(t *testing.T) {
	version, err := seedSystemRunnerPin(seedToolSystemPins)
	if err != nil || version != "2026.930.132340" {
		t.Fatalf("pin = %q, %v", version, err)
	}
	for _, pins := range []string{
		strings.Replace(seedToolSystemPins, "qits-system-runner-go:", "qits-system-runner:", 1),
		strings.Replace(seedToolSystemPins, "qits-system-runner-go:", "qits-system-runner-rust:", 1),
		strings.Replace(seedToolSystemPins, "2026.930.132340", "latest", 1),
		"FROM scratch\n",
	} {
		_, err := seedSystemRunnerPin(pins)
		if err == nil {
			t.Fatalf("%s: no refusal", pins)
		}
		seedToolContains(t, pins, err.Error(), SeedSystemPinsFile, "ARG "+SeedSystemRunnerArg,
			"the Java runner qits/qits-system-runner is retired",
			"Release a qits-system that pins qits/qits-system-runner-go and rerun")
	}
}

// Java: aRunnerImageThisHostHoldsIsNotBuiltAgain. An image this host already holds is tagged and
// left alone: a version names one commit.
func TestSeedARunnerImageThisHostHoldsIsNotBuiltAgain(t *testing.T) {
	runner := proctest.NewScripted(func([]string) proc.ProcessResult { return proctest.OK("sha256:abc") })
	b := seedToolSystemBoot(t, t.TempDir(), runner)

	err := newSeedPhases(b).systemRunnerImage().Action(context.Background(), &recorder{})
	reason, skipped := engine.IsSkip(err)
	if !skipped || !strings.Contains(reason, "qits/qits-system-runner-go:2026.930.132340 is already on this host") {
		t.Fatalf("not skipped as held: %v", err)
	}
	lines := runner.Lines()
	if !seedContains(lines, "docker tag qits/qits-system-runner-go:2026.930.132340 "+
		"registry.qits.qits-dev.eu/qits/qits-system-runner-go:2026.930.132340") {
		t.Errorf("no registry tag: %v", lines)
	}
	// One registry name, and no machine-name tag beside it.
	if seedToolAny(lines, func(l string) bool { return strings.Contains(l, ".localhost") }) ||
		seedToolAny(lines, func(l string) bool { return strings.HasPrefix(l, "docker create") }) {
		t.Errorf("unexpected commands: %v", lines)
	}
}

// Java: aRunnerTagMissingFromTheCheckoutStopsTheBoot.
func TestSeedARunnerTagMissingFromTheCheckoutStopsTheBoot(t *testing.T) {
	runner := proctest.NewScripted(func([]string) proc.ProcessResult { return proctest.Failed("no") })
	b := seedToolSystemBoot(t, t.TempDir(), runner)

	err := newSeedPhases(b).systemRunnerImage().Action(context.Background(), &recorder{})
	if err == nil {
		t.Fatal("no refusal")
	}
	if _, skipped := engine.IsSkip(err); skipped {
		t.Fatalf("skipped: %v", err)
	}
	seedToolContains(t, "the refusal", err.Error(), "pins the runner at 2026.930.132340", "no such tag")
	if seedToolAny(runner.Lines(), func(l string) bool { return strings.HasPrefix(l, "docker create") }) {
		t.Errorf("a container was created: %v", runner.Lines())
	}
}

func seedToolRunnerFixture(t *testing.T, file string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(seedToolEstate, "qits-system-runner-godaemon", "files", file+".fixture"))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// Java: theRunnerIsBuiltFromItsOwnDockerfileAtThePinnedTag. The image is the runner's own
// Dockerfile at the pinned tag (qits-4812), built as every Go image of the seed: its platform
// modules from the volume, no platform server, no native build. The build is told the version,
// because the runner says it in its hello.
func TestSeedTheRunnerIsBuiltFromItsOwnDockerfileAtThePinnedTag(t *testing.T) {
	goMod := seedToolRunnerFixture(t, "go.mod")
	committed := seedToolRunnerFixture(t, "docker/Dockerfile")
	var built []string
	var failure error
	runner := proctest.NewScripted(func(command []string) proc.ProcessResult {
		line := strings.Join(command, " ")
		if strings.HasPrefix(line, "docker image inspect") {
			return proctest.Failed("Error: No such image")
		}
		if strings.Contains(line, " show 2026.930.132340:docker/Dockerfile") {
			return proctest.OK(strings.Split(committed, "\n")...)
		}
		if strings.Contains(line, " worktree add ") {
			tree := command[len(command)-2]
			if err := os.MkdirAll(tree, 0o755); err != nil {
				failure = err
			} else if err := os.WriteFile(filepath.Join(tree, "go.mod"), []byte(goMod), 0o644); err != nil {
				failure = err
			}
		}
		if strings.Contains(line, "name=qits/qits-system-runner-go:") {
			for _, arg := range command {
				if strings.Contains(arg, "/dockerfile-") {
					content, err := os.ReadFile(filepath.Join(arg[:strings.Index(arg, ":")], "Dockerfile"))
					if err != nil {
						failure = err
					}
					built = append(built, string(content))
					break
				}
			}
		}
		if strings.HasPrefix(line, "docker create") {
			return proctest.OK("cid-7")
		}
		return proctest.OK("2026.930.132340")
	})
	temp := t.TempDir()
	// The modules' repositories are looked up among the wrapper's submodules.
	gitmodules, err := os.ReadFile(filepath.Join(seedToolEstate, ".gitmodules.fixture"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(temp, ".gitmodules"), gitmodules, 0o644); err != nil {
		t.Fatal(err)
	}
	b := seedToolSystemBoot(t, temp, runner)

	if err := newSeedPhases(b).systemRunnerImage().Action(context.Background(), &recorder{}); err != nil {
		t.Fatal(err)
	}
	if failure != nil {
		t.Fatal(failure)
	}
	lines := runner.Lines()
	if !seedToolAny(lines, func(l string) bool {
		return strings.Contains(l, "/qits-system-runner-godaemon ") && strings.Contains(l, " worktree add ") &&
			strings.HasSuffix(l, " 2026.930.132340")
	}) {
		t.Errorf("no worktree of the tag: %v", lines)
	}
	if !seedToolAny(lines, func(l string) bool {
		return strings.Contains(l, "name=qits/qits-system-runner-go:2026.930.132340") &&
			strings.Contains(l, "build-arg:QITS_VERSION=2026.930.132340") && strings.Contains(l, "-v qits-maven-seed:")
	}) {
		t.Errorf("no build of the runner: %v", lines)
	}
	if !seedContains(lines, "docker tag qits/qits-system-runner-go:2026.930.132340 "+
		"registry.qits.qits-dev.eu/qits/qits-system-runner-go:2026.930.132340") {
		t.Errorf("no registry tag: %v", lines)
	}
	if seedToolAny(lines, func(l string) bool {
		return strings.Contains(l, "graalvmce-musl-builder") || strings.Contains(l, "mvnw")
	}) {
		t.Errorf("a native build: %v", lines)
	}
	if len(built) != 1 {
		t.Fatalf("built %d Dockerfiles", len(built))
	}
	seedToolContains(t, "the runner's Dockerfile", built[0],
		"FROM docker.io/library/golang:1.27 AS build",
		"FROM docker.io/library/docker:29.8.1-cli AS image",
		"GOPROXY=https://proxy.golang.org,off go mod download",
		"-replace=qits.wohlben.eu/qits-system-golib=/qits-m2/go/qits-system-golib@2026.1222.232125")
	seedToolLacks(t, "the runner's Dockerfile", built[0], "RUN --mount=type=secret")
}

// Java: theToolchainIsReadFromTheNodeMirrorsDockerfile. The musl tarballs come from the node
// mirror's Dockerfile (qits-4858), the last native Java image of the platform.
func TestSeedTheToolchainIsReadFromTheNodeMirrorsDockerfile(t *testing.T) {
	runner := proctest.NewScripted(func(command []string) proc.ProcessResult {
		if seedContains(command, "create") {
			return proctest.OK("cid-7")
		}
		return proctest.OK()
	})
	temp := t.TempDir()
	b := seedToolSystemBoot(t, temp, runner)
	seedToolPinsFile(t, b, seedToolSystemPins+
		"ARG MIRROR_NODE=registry.qits.${QITS_DOMAIN}/qits/qits-mirror-node:2026.930.132340\n")
	dockerfile := filepath.Join(temp, "src/qits-mirror-node-daemon/docker/Dockerfile")
	content, err := os.ReadFile("testdata/seed-dockerfiles/qits-mirror-node-daemon.Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dockerfile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dockerfile, content, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := newSeedPhases(b).toolchainSeed().Action(context.Background(), &recorder{}); err != nil {
		t.Fatal(err)
	}

	if !seedToolAny(runner.Lines(), func(l string) bool {
		return strings.HasPrefix(l, "docker create") && strings.Contains(l, "x86_64-linux-musl-native-11.2.1.tgz") &&
			strings.Contains(l, "zlib-1.3.1.tar.gz")
	}) {
		t.Errorf("no toolchain container: %v", runner.Lines())
	}
}

// --- the contract jars: golden masters and pacts (qits-1547, qits-889) ---------------------------

func seedToolGoldenMasters() seedContractJar {
	return seedContractJar{ArtifactID: "qits-idp-golden-masters", Version: "2026.1027.165632", Repository: "idp",
		Ref: "2026.1027.165632", Description: "qits-idp-goservice golden masters (contracts)"}
}

func seedToolEdgePact() seedContractJar {
	return seedContractJar{ArtifactID: "qits-ci-frontend-pacts-qits-edge-service", Version: "2026.1021.191659",
		Repository: "spa-ci", Ref: "2026.1021.191659", Provider: "qits-edge-service",
		Description: "qits-ci pacts with qits-edge-service (contracts)"}
}

// Java: aGoldenMastersJarIsPackedFromItsArchiveIntoTheFileRepository. Into the FILE repository
// with no server and no settings: the phase runs before the mirror exists, so the deploy plugin
// comes from Maven Central direct, and the jar is packed in the platform packager's layout — a
// golden-masters tree whole, under its kind's root.
func TestSeedAGoldenMastersJarIsPackedFromItsArchiveIntoTheFileRepository(t *testing.T) {
	script := seedContractScript([]seedContractJar{seedToolGoldenMasters()})

	if !strings.HasPrefix(script, "set -eu\n") {
		t.Errorf("script starts %q", script)
	}
	seedToolContains(t, "the script", script,
		"mkdir -p /contracts/qits-idp-golden-masters@2026.1027.165632"+
			" && tar -xf /tmp/qits-idp-golden-masters@2026.1027.165632.tar"+
			" -C /contracts/qits-idp-golden-masters@2026.1027.165632",
		"test -d /contracts/qits-idp-golden-masters@2026.1027.165632/golden-masters",
		"jar cf /tmp/qits-idp-golden-masters-2026.1027.165632.jar"+
			" -C /contracts/qits-idp-golden-masters@2026.1027.165632 golden-masters",
		"mvn -B -ntp org.apache.maven.plugins:maven-deploy-plugin:3.1.2:deploy-file"+
			" -Dfile=/tmp/qits-idp-golden-masters-2026.1027.165632.jar"+
			" -DgroupId=eu.wohlben.qits -DartifactId=qits-idp-golden-masters"+
			" -Dversion=2026.1027.165632 -Dpackaging=jar"+
			" '-DgeneratePom.description=qits-idp-goservice golden masters (contracts)'"+
			" -Dmaven.repo.local=/cache/repository -DrepositoryId=seed"+
			" -Durl=file:///repo")
	// No settings file, no mirror, no store: nothing of the platform is up yet.
	seedToolLacks(t, "the script", script, "settings.xml", "qits::", "prod-qits-artifacts")
}

// Java: aPactJarHoldsOneProvidersPactsUnderPacts.
func TestSeedAPactJarHoldsOneProvidersPactsUnderPacts(t *testing.T) {
	script := seedContractScript([]seedContractJar{seedToolEdgePact()})
	pack := "/tmp/pack/qits-ci-frontend-pacts-qits-edge-service@2026.1021.191659"

	seedToolContains(t, "the script", script,
		"find /contracts/qits-ci-frontend-pacts-qits-edge-service@2026.1021.191659"+
			"/pacts -maxdepth 1 -type f -name '?*_qits-edge-service.json'"+
			" -exec cp {} "+pack+"/pacts/ \\;",
		"ls "+pack+"/pacts | grep -q . || { echo "+
			"'qits-ci-frontend-pacts-qits-edge-service 2026.1021.191659: no "+
			"pacts/*_qits-edge-service.json to pack' >&2; exit 1; }",
		"jar cf /tmp/qits-ci-frontend-pacts-qits-edge-service-2026.1021.191659.jar"+
			" -C "+pack+" pacts",
		" -DartifactId=qits-ci-frontend-pacts-qits-edge-service"+
			" -Dversion=2026.1021.191659 -Dpackaging=jar"+
			" '-DgeneratePom.description=qits-ci pacts with qits-edge-service"+
			" (contracts)'",
		"-DrepositoryId=seed -Durl=file:///repo")
	seedToolLacks(t, "the script", script, "golden-masters")
}

// Java: aPactFileIsAProvidersByItsNameAlone. ContractPackager.pacts: a top-level
// <consumer>_<provider>.json, nothing else.
func TestSeedAPactFileIsAProvidersByItsNameAlone(t *testing.T) {
	for _, c := range []struct {
		file, provider string
		want           bool
	}{
		{"qits-ci-frontend_qits-edge-service.json", "qits-edge-service", true},
		{"qits-ci-frontend_qits-ui-components-jslib_qits-ci-service.json", "qits-ci-service", true},
		{"pacts/qits-ci-frontend_qits-ci-service.json", "qits-ci-service", true},
		{"qits-ci-frontend_qits-ci-service.json", "qits-edge-service", false},
		// Nothing before the underscore is no consumer's pact.
		{"_qits-edge-service.json", "qits-edge-service", false},
	} {
		if got := seedPactFor(c.file, c.provider); got != c.want {
			t.Errorf("seedPactFor(%q, %q) = %v", c.file, c.provider, got)
		}
	}
}

// Java: thePactsDescriptionNamesTheConsumersApplication.
func TestSeedThePactsDescriptionNamesTheConsumersApplication(t *testing.T) {
	yml := "# application: is not this one\n" +
		"artifacts:\n" +
		"  - name: x\n" +
		"contracts:\n" +
		"  # the application this SPA belongs to\n" +
		"  application: qits-ci\n" +
		"  pacts:\n" +
		"    qits-ci-service: { packages: [maven] }\n"
	for _, c := range []struct{ yml, repository, want string }{
		{yml, "qits-ci-frontend", "qits-ci"},
		{"artifacts: []\n", "qits-ci-frontend", "qits-ci-frontend"},
		// Java's null: no declaration to read.
		{"", "qits-bootstrap-cli", "qits-bootstrap-cli"},
	} {
		if got := seedContractApplication(c.yml, c.repository); got != c.want {
			t.Errorf("seedContractApplication(%q) = %q, want %q", c.yml, got, c.want)
		}
	}
}

// seedToolContractPom is a root pom, cut to its contract pins and one library's.
const seedToolContractPom = `<project>
  <groupId>eu.wohlben</groupId>
  <artifactId>qits</artifactId>
  <version>2026.1030.40907</version>
  <properties>
    <qits.idp-golden-masters.version>2026.1027.165632</qits.idp-golden-masters.version>
    <qits.idp-frontend-pacts-qits-edge-service.version>2026.1021.191659</qits.idp-frontend-pacts-qits-edge-service.version>
    <qits.deployments-goservice-pacts-qits-edge-service.version>2026.1028.12758</qits.deployments-goservice-pacts-qits-edge-service.version>
    <qits.nowhere-app-pacts-qits-edge-service.version>2026.1001.1</qits.nowhere-app-pacts-qits-edge-service.version>
    <qits.eventstream.version>2026.1018.151251</qits.eventstream.version>
  </properties>
</project>
`

func seedToolContractRunner() *proctest.Scripted {
	return proctest.NewScripted(func(command []string) proc.ProcessResult {
		line := strings.Join(command, " ")
		switch {
		case strings.Contains(line, "rev-parse -q --verify refs/tags/2026.1028.12758"):
			// The tag is gone; the release commit is not.
			return proctest.Failed()
		case strings.Contains(line, "rev-parse -q --verify refs/tags/"):
			return proctest.OK("deadbeef")
		case strings.Contains(line, " log --all "):
			return proctest.OK(
				"0123abcd bump(qits-1): quotes release(2026.1028.12758): in passing",
				"6dbeb40a release(2026.1028.12758): qits-1690: a rolled-back deployment")
		case strings.Contains(line, "ls-tree --name-only 2026.1021.191659:pacts"):
			return proctest.OK("qits-idp-frontend_qits-ci-service.json",
				"qits-idp-frontend_qits-ui-components-jslib_qits-edge-service.json")
		case strings.Contains(line, "ls-tree --name-only 6dbeb40a:pacts"):
			return proctest.OK("qits-deployments-goservice_qits-edge-service.json")
		case strings.Contains(line, "show 2026.1021.191659:.config/qits/release.yml"):
			return proctest.OK("contracts:", "  application: qits-idp")
		case strings.Contains(line, "ls-tree --name-only 2026.1027.165632:golden-masters"):
			return proctest.OK("index.json")
		case strings.HasPrefix(line, "git") && strings.Contains(line, " show "):
			return proctest.Failed("fatal: invalid object name")
		case strings.HasPrefix(line, "docker create"):
			return proctest.OK("cid-7")
		}
		// The file repository holds nothing yet; everything else just works.
		return proctest.OK()
	})
}

func seedToolContractBoot(t *testing.T, runner proc.Runner) *Boot {
	t.Helper()
	temp := t.TempDir()
	b := testBoot(t, map[string]string{"QITS_MACHINE_AUTH": "0", "QITS_DOMAIN": "qits-dev.eu",
		"QITS_SRC": filepath.Join(temp, "src")}, runner, apitest.New())
	b.deriveEstateFrom(estate.Fixture(seedToolEstate))
	b.State.SrcDir = filepath.Join(temp, "src")
	b.State.WrapperDir = temp
	seedToolPinsFile(t, b, seedToolSystemPins)
	// Any Maven build of phase 1 will do: no seed service is one any more (qits-4785).
	library := b.State.RepoDir("integrations-quarkus")
	if err := os.MkdirAll(library, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(library, "pom.xml"), []byte(seedToolContractPom), 0o644); err != nil {
		t.Fatal(err)
	}
	return b
}

func seedToolCreate(t *testing.T, runner *proctest.Scripted) []string {
	t.Helper()
	for _, command := range runner.Argv {
		if len(command) > 1 && command[1] == "create" {
			return command
		}
	}
	t.Fatalf("no docker create: %v", runner.Lines())
	return nil
}

// Java: thePactsTheSeedImagesPinArePackedFromTheConsumersReleases. From the seed images' poms to
// a packed jar, with no server: each pin a seed image's poms carry is found in the consumer's
// checkout — the tag, or the release(<version>): commit when the tag is gone — its pacts/ archived,
// copied in and deployed into the file repository from a container on no network. A consumer this
// boot clones nothing of is said, not guessed; golden masters are the other phase's.
func TestSeedThePactsTheSeedImagesPinArePackedFromTheConsumersReleases(t *testing.T) {
	runner := seedToolContractRunner()
	b := seedToolContractBoot(t, runner)
	ctx := &recorder{}

	if err := newSeedPhases(b).seedPacts().Action(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}

	create := seedToolCreate(t, runner)
	joined := strings.Join(create, " ")
	if seedContains(create, "--network") || !strings.Contains(joined, "-v qits-maven-seed:/repo") {
		t.Errorf("create: %v", create)
	}
	script := create[len(create)-1]
	seedToolContains(t, "the script", script,
		"-DartifactId=qits-idp-frontend-pacts-qits-edge-service -Dversion=2026.1021.191659",
		"'-DgeneratePom.description=qits-idp pacts with qits-edge-service (contracts)'",
		"-DartifactId=qits-deployments-goservice-pacts-qits-edge-service -Dversion=2026.1028.12758",
		// No release.yml read for that one: the description falls back to the repository.
		"'-DgeneratePom.description=qits-deployments-goservice pacts with qits-edge-service (contracts)'")
	seedToolLacks(t, "the script", script, "golden-masters", "nowhere")
	// The bytes are archives of the consumers' checkouts at the release — the commit, where the
	// tag is gone, and never the one that merely quotes it.
	lines := runner.Lines()
	want := "git -C " + b.State.RepoDir("spa-idp") + " archive --format=tar -o " +
		filepath.Join(b.State.SrcDir, ".exports", "qits-idp-frontend-pacts-qits-edge-service@2026.1021.191659.tar") +
		" 2026.1021.191659 -- pacts"
	if !seedContains(lines, want) {
		t.Errorf("no %q: %v", want, lines)
	}
	if !seedToolAny(lines, func(l string) bool {
		return strings.HasPrefix(l, "git -C "+b.State.RepoDir(model.Deployments)+" archive") &&
			strings.Contains(l, " 6dbeb40a -- pacts")
	}) {
		t.Errorf("no archive of the release commit: %v", lines)
	}
	if !seedToolAny(lines, func(l string) bool {
		return strings.HasPrefix(l, "docker cp ") &&
			strings.HasSuffix(l, "cid-7:/tmp/qits-idp-frontend-pacts-qits-edge-service@2026.1021.191659.tar")
	}) {
		t.Errorf("no copy in: %v", lines)
	}
	if !seedContains(lines, "docker start -a cid-7") {
		t.Errorf("not started: %v", lines)
	}
	if !seedToolAny(ctx.logs, func(l string) bool {
		return strings.Contains(l, "qits-nowhere-app-pacts-qits-edge-service") &&
			strings.Contains(l, "no repository this boot clones")
	}) {
		t.Errorf("the unknown consumer is not said: %v", ctx.logs)
	}
}

// Java: theGoldenMastersTheSeedImagesPinArePackedFromTheProvidersTags. The golden masters the same
// poms pin, by the same route, into the same file repository.
func TestSeedTheGoldenMastersTheSeedImagesPinArePackedFromTheProvidersTags(t *testing.T) {
	runner := seedToolContractRunner()
	b := seedToolContractBoot(t, runner)

	if err := newSeedPhases(b).seedGoldenMasters().Action(context.Background(), &recorder{}); err != nil {
		t.Fatal(err)
	}

	create := seedToolCreate(t, runner)
	script := create[len(create)-1]
	seedToolContains(t, "the script", script,
		"-DartifactId=qits-idp-golden-masters -Dversion=2026.1027.165632",
		"'-DgeneratePom.description=qits-idp-goservice golden masters (contracts)'",
		"-Durl=file:///repo")
	seedToolLacks(t, "the script", script, "-pacts-")
	if !seedToolAny(runner.Lines(), func(l string) bool {
		return strings.HasPrefix(l, "git -C "+b.State.RepoDir("idp")+" archive") &&
			strings.HasSuffix(l, " 2026.1027.165632 -- golden-masters")
	}) {
		t.Errorf("no archive of the provider's tag: %v", runner.Lines())
	}
}

// --- the toolchain the node mirror is built with --------------------------------------------------

const seedToolMuslDockerfile = "#   x86_64-linux-musl-native.tgz  89080066 B  sha256 eb1db6f0f3c2bdbdbfb993d7ef7e2eeef82ac1259f6a6e1757c33a97dbcef3ad\n" +
	"#   zlib-1.3.1.tar.gz              1512791 B  sha256 9a93b2b7dfdac77ceba5a558a580e74667dd6fede4585b91eefb60f03b72df23\n" +
	"#   docker build --build-arg MUSL_URL=https://more.musl.cc/11.2.1/x86_64-linux-musl/x86_64-linux-musl-native.tgz \\\n" +
	"#                --build-arg ZLIB_URL=https://github.com/madler/zlib/releases/download/v1.3.1/zlib-1.3.1.tar.gz \\\n" +
	"ARG MUSL_URL=http://registry.dev.localhost:8080/artifacts/maven/maven/eu/wohlben/qits/toolchain/x86_64-linux-musl-native/11.2.1/x86_64-linux-musl-native-11.2.1.tgz\n" +
	"ARG ZLIB_URL=http://registry.dev.localhost:8080/artifacts/maven/maven/eu/wohlben/qits/toolchain/zlib/1.3.1/zlib-1.3.1.tar.gz\n"

func seedToolBothTarballs(t *testing.T) []platform.MuslTarball {
	t.Helper()
	tarballs, err := platform.ReadMuslToolchain(seedToolMuslDockerfile, SeedToolchainOrigin)
	if err != nil {
		t.Fatal(err)
	}
	return tarballs
}

// Java: theToolchainSeedVerifiesEachTarballBeforeItPublishesIt. Downloaded, CHECKED, and only then
// published.
func TestSeedTheToolchainSeedVerifiesEachTarballBeforeItPublishesIt(t *testing.T) {
	script := seedToolchainScript(seedToolBothTarballs(t))

	if !strings.HasPrefix(script, "set -eu\n") {
		t.Errorf("script starts %q", script)
	}
	seedToolContains(t, "the script", script,
		"curl -fsSL --retry 3 --retry-delay 5 -o /tmp/x86_64-linux-musl-native-11.2.1.tgz"+
			" 'https://more.musl.cc/11.2.1/x86_64-linux-musl/x86_64-linux-musl-native.tgz'",
		"echo \"eb1db6f0f3c2bdbdbfb993d7ef7e2eeef82ac1259f6a6e1757c33a97dbcef3ad  "+
			"/tmp/x86_64-linux-musl-native-11.2.1.tgz\" | sha256sum -c -")
	// The check is BEFORE the deploy for every tarball, not once at the end.
	if strings.Index(script, "sha256sum -c -") >= strings.Index(script, "deploy-file") {
		t.Errorf("the check is not before the deploy:\n%s", script)
	}
}

// Java: theToolchainReachesTheFileRegistryAndNothingElse.
func TestSeedTheToolchainReachesTheFileRegistryAndNothingElse(t *testing.T) {
	script := seedToolchainScript(seedToolBothTarballs(t))

	seedToolContains(t, "the script", script, "-DrepositoryId=seed -Durl=file:///repo")
	seedToolLacks(t, "the script", script, "-DrepositoryId=qits", "settings.xml", "prod-qits-artifacts")
	// And the mount that line needs is the one the library seed writes through.
	if SeedSeedRepoVolume != "qits-maven-seed" {
		t.Errorf("the volume is %s", SeedSeedRepoVolume)
	}
	// Nothing missing is an empty script — the phase skips before it gets here.
	seedToolLacks(t, "the empty script", seedToolchainScript(nil), "curl")
}

// Java: theToolchainIsDeployedAtTheCoordinateTheDockerfileReads.
func TestSeedTheToolchainIsDeployedAtTheCoordinateTheDockerfileReads(t *testing.T) {
	script := seedToolchainScript(seedToolBothTarballs(t))

	seedToolContains(t, "the script", script,
		"org.apache.maven.plugins:maven-deploy-plugin:3.1.2:deploy-file",
		"-DgroupId=eu.wohlben.qits.toolchain",
		"-DartifactId=x86_64-linux-musl-native -Dversion=11.2.1 -Dpackaging=tgz",
		"-DartifactId=zlib -Dversion=1.3.1 -Dpackaging=tar.gz",
		"-Dmaven.repo.local=/cache/repository")
}

// --- what phase 1 builds ---------------------------------------------------------------------------

// BootstrapPlanTest.everyRepositoryIsBuiltInPhaseOneOrDeferredOrNotBuilt, the part that holds
// seedPhaseOneBuilds: every repository the model clones is built in phase 1, deferred to phase 4,
// or not built at all, by name and with a reason (qits-889) — a frontend of a deferred or
// not-built service with it, since its bundle ships in that service's image.
func TestSeedEveryRepositoryIsBuiltInPhaseOneOrDeferredOrNotBuilt(t *testing.T) {
	e, err := estate.DeriveEstate(estate.Fixture(seedToolEstate))
	if err != nil {
		t.Fatal(err)
	}
	built := seedPhaseOneBuilds(e)
	listed := func(list []model.Reason, name string) bool {
		_, ok := model.ReasonOf(list, name)
		return ok
	}
	for _, name := range e.SourceRepos() {
		_, isBuilt := built[name]
		covered := isBuilt || listed(model.DeferredToPhase4, name) || listed(model.NotBuilt, name) ||
			strings.HasPrefix(name, "spa-") && (listed(model.DeferredToPhase4, name[4:]) ||
				listed(model.NotBuilt, name[4:]))
		if !covered {
			t.Errorf("%s is neither built in phase 1, deferred to phase 4, nor not built", name)
		}
	}
	// The train needs these two, so the seed builds them (qits-4061).
	for _, name := range []string{"maintenance-goservice", "release"} {
		if _, ok := built[name]; !ok {
			t.Errorf("%s is not built in phase 1", name)
		}
	}
}
