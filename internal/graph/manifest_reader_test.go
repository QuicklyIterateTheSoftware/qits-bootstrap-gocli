package graph

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The discovery of ReadManifests: which files are read, and the pins they produce.
//
// Ported from qits-bootstrap-javalib's ManifestReaderTest, itself ported from
// qits-maintenance-service's ManifestScannerTest, every case that proves discovery or pin
// production from file contents alone. Only the harness changed: the git host answering out of
// trees and blobs is an in-memory RepositoryFiles here, and a scan's UNREACHABLE row is the error
// the reader returns instead.

const (
	readerSHA    = "3f1a9c0b7d2e4f5a6b8c9d0e1f2a3b4c5d6e7f80"
	readerPinned = "aa11bb22cc33dd44ee55ff6677889900aabbccdd"
)

const readerGitmodules = `[submodule "qits-artifacts-frontend"]
	path = service/src/main/webui
	url = ../qits-artifacts-frontend.git
	ignore = all
`

// manifestEstateFile is a verbatim copy of a real file under testdata/estate/, copied byte for
// byte from the wrapper's components; refresh by copying again, never by editing.
func manifestEstateFile(t *testing.T, repository, name string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("testdata", "estate", repository, name))
	if err != nil {
		t.Fatalf("no test resource %s/%s: %v", repository, name, err)
	}
	return string(content)
}

// readerFiles is one revision's files: the listed paths, the contents a read answers with, and
// the gitlinks. Every read is recorded, so a case can prove which reads were not made.
type readerFiles struct {
	paths        []string
	contents     map[string]string
	gitlinks     map[string]string
	failing      map[string]error
	read         []string
	gitlinkReads int
}

func newReaderFiles() *readerFiles {
	return &readerFiles{contents: map[string]string{}, gitlinks: map[string]string{}, failing: map[string]error{}}
}

func (f *readerFiles) list(path string) {
	for _, known := range f.paths {
		if known == path {
			return
		}
	}
	f.paths = append(f.paths, path)
}

// file is a file the listing names, with its content.
func (f *readerFiles) file(path, content string) *readerFiles {
	f.list(path)
	f.contents[path] = content
	return f
}

// listedOnly is a file the listing names and a read does not answer for.
func (f *readerFiles) listedOnly(path string) *readerFiles {
	f.list(path)
	return f
}

// unlisted is content readable at a path no listing named — a module pom asked for by path.
func (f *readerFiles) unlisted(path, content string) *readerFiles {
	f.contents[path] = content
	return f
}

func (f *readerFiles) gitlink(path, sha string) *readerFiles {
	f.gitlinks[path] = sha
	return f
}

// fail is a read that fails, whatever the listing says.
func (f *readerFiles) fail(path string, failure error) *readerFiles {
	f.failing[path] = failure
	return f
}

func (f *readerFiles) Read(path string) (string, bool, error) {
	f.read = append(f.read, path)
	if failure, ok := f.failing[path]; ok {
		return "", false, failure
	}
	content, ok := f.contents[path]
	return content, ok, nil
}

func (f *readerFiles) Paths() ([]string, error) {
	return append([]string(nil), f.paths...), nil
}

func (f *readerFiles) Gitlinks() (map[string]string, error) {
	f.gitlinkReads++
	copied := map[string]string{}
	for key, value := range f.gitlinks {
		copied[key] = value
	}
	return copied, nil
}

func (f *readerFiles) wasRead(match func(string) bool) bool {
	for _, path := range f.read {
		if match(path) {
			return true
		}
	}
	return false
}

func mustRead(t *testing.T, files RepositoryFiles, ignored ...Ecosystem) []ParsedPin {
	t.Helper()
	pins, err := ReadManifests(files, ignored...)
	if err != nil {
		t.Fatalf("ReadManifests: %v", err)
	}
	return pins
}

func pinNames(pins []ParsedPin) []string {
	names := []string{}
	for _, pin := range pins {
		names = append(names, pin.Name)
	}
	return names
}

func equalStrings(t *testing.T, want, got []string, what string) {
	t.Helper()
	if !reflect.DeepEqual(want, got) {
		t.Errorf("%s: want %q, got %q", what, want, got)
	}
}

// A gitlink with a sha: the submodule is one pin.
func TestManifestReaderASubmoduleWhoseGitlinkShaIsKnownIsOnePin(t *testing.T) {
	files := newReaderFiles().file(GitmodulesPath, readerGitmodules).gitlink("service/src/main/webui", readerPinned)

	pins := mustRead(t, files)

	if len(pins) != 1 {
		t.Fatalf("want 1 pin, got %v", pins)
	}
	want := ParsedPin{Ecosystem: Gitlink, ManifestPath: "service/src/main/webui",
		// the name is the url's, not the entry's; the version of a gitlink is the commit its
		// tree entry records
		Name: "qits-artifacts-frontend", Version: readerPinned, Location: "gitlink:service/src/main/webui"}
	if pins[0] != want {
		t.Errorf("want %+v, got %+v", want, pins[0])
	}
}

// No sha, no pin: a path that is a plain file rather than a gitlink, or a gitlink whose sha is
// blank, produces nothing rather than a guessed version.
func TestManifestReaderNoGitlinkShaProducesNoGitlinkPinRatherThanAGuessedOne(t *testing.T) {
	cases := map[string]*readerFiles{
		"plain file": newReaderFiles().file(GitmodulesPath, readerGitmodules).file("service/src/main/webui", ""),
		"blank sha":  newReaderFiles().file(GitmodulesPath, readerGitmodules).gitlink("service/src/main/webui", " "),
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			if pins := mustRead(t, files); len(pins) != 0 {
				t.Errorf("want no pins, got %v", pins)
			}
		})
	}
}

// A section left behind by a commit that removed the submodule names nothing in the tree.
func TestManifestReaderADeclarationTheTreeDoesNotHoldIsSkipped(t *testing.T) {
	files := newReaderFiles().file(GitmodulesPath, readerGitmodules).gitlink("service/src/main/something-else", readerPinned)
	if pins := mustRead(t, files); len(pins) != 0 {
		t.Errorf("want no pins, got %v", pins)
	}
}

// No file, no reads: a repository without submodules costs nothing.
func TestManifestReaderARepositoryWithNoGitmodulesIsNotAskedForOne(t *testing.T) {
	files := newReaderFiles().file("README.md", "# hello\n")

	if pins := mustRead(t, files); len(pins) != 0 {
		t.Errorf("want no pins, got %v", pins)
	}
	if files.wasRead(func(path string) bool { return path == GitmodulesPath }) {
		t.Error("the listing already says the file is not there")
	}
	if files.gitlinkReads != 0 {
		t.Errorf("want no gitlinks call, got %d", files.gitlinkReads)
	}
}

// Several submodules under one directory: one pin each, in file order, one gitlinks() call.
func TestManifestReaderSubmodulesSharingADirectoryArePinnedInFileOrder(t *testing.T) {
	files := newReaderFiles().
		file(GitmodulesPath, `[submodule "qits-ci-service"]
	path = components/qits-ci/qits-ci-service
	url = ../qits-ci-service.git
[submodule "qits-ci-frontend"]
	path = components/qits-ci/qits-ci-frontend
	url = ../qits-ci-frontend.git
`).
		gitlink("components/qits-ci/qits-ci-frontend", readerSHA).
		gitlink("components/qits-ci/qits-ci-service", readerPinned)

	pins := mustRead(t, files)

	equalStrings(t, []string{"qits-ci-service", "qits-ci-frontend"}, pinNames(pins), "names")
	if files.gitlinkReads != 1 {
		t.Errorf("one revision, one gitlinks answer; got %d", files.gitlinkReads)
	}
}

// The submodule walk stops at 128 pins.
func TestManifestReaderTheSubmoduleWalkIsCappedAt128Pins(t *testing.T) {
	var gitmodules strings.Builder
	files := newReaderFiles()
	for index := 0; index < 130; index++ {
		fmt.Fprintf(&gitmodules, "[submodule \"m%d\"]\n\tpath = c/m%d\n\turl = ../m%d.git\n", index, index, index)
		files.gitlink(fmt.Sprintf("c/m%d", index), readerPinned)
	}
	files.file(GitmodulesPath, gitmodules.String())

	pins := mustRead(t, files)

	if len(pins) != 128 {
		t.Fatalf("want 128 pins, got %d", len(pins))
	}
	if pins[127].Name != "m127" {
		t.Errorf("want m127 last, got %s", pins[127].Name)
	}
}

// --- docker: the root, and the one directory below it ---------------------------------------

// THE BASE IMAGE OF A DAEMON IS PINNED IN AN ARG, IN A DIRECTORY. qits-workspace-daemon builds
// from docker/Dockerfile and pins its base in an ARG default rather than on the FROM.
func TestManifestReaderADockerfileInTheDockerDirectoryIsFoundAndItsArgDefaultIsThePin(t *testing.T) {
	files := newReaderFiles().file("docker/Dockerfile",
		"ARG WORKSPACE_BASE=registry.dev.localhost:8080/qits/workspace-base:2026.902.143920\nFROM ${WORKSPACE_BASE}\n")

	pins := mustRead(t, files)

	if len(pins) != 1 {
		t.Fatalf("want 1 pin, got %v", pins)
	}
	// the host is an address, not part of the name; the path is the one the bump step edits
	want := ParsedPin{Ecosystem: Docker, ManifestPath: "docker/Dockerfile", Name: "qits/workspace-base",
		Version: "2026.902.143920", Location: "arg:WORKSPACE_BASE"}
	if pins[0] != want {
		t.Errorf("want %+v, got %+v", want, pins[0])
	}
}

// The other spelling of a qualified build file, which qits-projects-daemon uses.
func TestManifestReaderAQualifiedDockerfileIsReadUnderEitherSpelling(t *testing.T) {
	files := newReaderFiles().
		file("docker/Dockerfile.projects", "ARG BASE=qits/workspace-base:2026.902.143920\n").
		file("node.Dockerfile", "FROM qits/build-images/node-base:2026.813.1\n")

	var manifests []string
	for _, pin := range mustRead(t, files) {
		manifests = append(manifests, pin.ManifestPath)
	}
	equalStrings(t, []string{"node.Dockerfile", "docker/Dockerfile.projects"}, manifests, "manifests")
}

// Only the root and docker/ itself: a Dockerfile deeper down, or elsewhere, is not read.
func TestManifestReaderADockerfileOutsideTheRootAndDockerDirectoryIsNotRead(t *testing.T) {
	files := newReaderFiles().
		file("Dockerfile", "FROM qits/build-images/maven-base:2026.813.1\n").
		file("docker/nested/Dockerfile", "FROM qits/nested:1\n").
		file("service/Dockerfile", "FROM qits/service:1\n")

	if pins := mustRead(t, files); len(pins) != 1 {
		t.Errorf("want 1 pin, got %v", pins)
	}
	equalStrings(t, []string{"Dockerfile"}, files.read, "reads")
}

// --- ignore: an ecosystem taken off the reading ------------------------------------------------

// mixedFiles is a repository carrying both a gitlink and a Dockerfile.
func mixedFiles() *readerFiles {
	return newReaderFiles().
		file(GitmodulesPath, readerGitmodules).
		file("Dockerfile", "FROM qits/build-images/maven-base:2026.813.1\n").
		gitlink("service/src/main/webui", readerPinned)
}

// The control: nothing ignored, both ecosystems pin.
func TestManifestReaderWithoutAnIgnoreBothEcosystemsPin(t *testing.T) {
	var ecosystems []Ecosystem
	for _, pin := range mustRead(t, mixedFiles()) {
		ecosystems = append(ecosystems, pin.Ecosystem)
	}
	if !reflect.DeepEqual([]Ecosystem{Docker, Gitlink}, ecosystems) {
		t.Errorf("want [DOCKER GITLINK], got %v", ecosystems)
	}
}

// AN IGNORED ECOSYSTEM'S PINS SIMPLY DO NOT EXIST, and the reads that would find one are not made.
func TestManifestReaderAnIgnoredEcosystemIsNotReadWhileTheOthersStillPin(t *testing.T) {
	files := mixedFiles()

	pins := mustRead(t, files, Gitlink)

	if len(pins) != 1 || pins[0].Ecosystem != Docker {
		t.Fatalf("want one DOCKER pin, got %v", pins)
	}
	if files.wasRead(func(path string) bool { return path == GitmodulesPath }) {
		t.Error("an ignored ecosystem costs no read at all")
	}
}

// Every ecosystem may be named, and a repository that names them all pins nothing.
func TestManifestReaderEveryEcosystemMayBeIgnored(t *testing.T) {
	if pins := mustRead(t, mixedFiles(), Ecosystems...); len(pins) != 0 {
		t.Errorf("want no pins, got %v", pins)
	}
}

// A file git wrote: an unparseable one yields no pins, and no failure.
func TestManifestReaderAnUnparseableGitmodulesYieldsNoPins(t *testing.T) {
	files := newReaderFiles().file(GitmodulesPath, "]]] this is not a config file [[[")
	if pins := mustRead(t, files); len(pins) != 0 {
		t.Errorf("want no pins, got %v", pins)
	}
}

// --- a manifest the listing names and the read does not answer (qits-1172) -----------------

const readerRootPom = `<project>
  <groupId>eu.wohlben.qits</groupId>
  <artifactId>qits-artifacts</artifactId>
  <version>2026.821.1</version>
  <modules>
    <module>service</module>
  </modules>
  <dependencies>
    <dependency>
      <groupId>eu.wohlben.qits</groupId>
      <artifactId>qits-eventstream</artifactId>
      <version>2026.811.1</version>
    </dependency>
  </dependencies>
</project>
`

// No partial set: a listed pom that fails to read fails the whole reading.
func TestManifestReaderAListedPomThatFailsToReadFailsTheReading(t *testing.T) {
	reset := errors.New("connection reset")
	files := newReaderFiles().
		listedOnly("pom.xml").
		fail("pom.xml", reset).
		file("Dockerfile", "FROM qits/build-images/maven-base:2026.813.1\n")

	pins, err := ReadManifests(files)
	if !errors.Is(err, reset) || pins != nil {
		t.Errorf("want the read's own error and no pins, got %v, %v", pins, err)
	}
}

// A listed manifest a read answers empty for is a contradiction, not an absence — and so is a
// listed lock of either kind, a listed Dockerfile and a listed go.mod.
func TestManifestReaderAListedManifestReadAsAbsentFailsTheReading(t *testing.T) {
	cases := []struct {
		name    string
		files   *readerFiles
		message string
	}{
		{"package-lock.json", newReaderFiles().
			file("package.json", `{"dependencies":{"@qits/ui-components":"2026.8.1"}}`).
			listedOnly(PackageLockFile), PackageLockFile},
		{"Dockerfile", newReaderFiles().listedOnly("Dockerfile"), "Dockerfile"},
		{"pnpm-lock.yaml", newReaderFiles().
			file("package.json", `{"dependencies":{"@qits/ui-components":"2026.8.1"}}`).
			listedOnly(PnpmLockFile), PnpmLockFile},
		{"go.mod", newReaderFiles().listedOnly("x/go.mod"), "x/go.mod"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pins, err := ReadManifests(c.files)
			if err == nil || pins != nil {
				t.Fatalf("want an error and no pins, got %v, %v", pins, err)
			}
			if !strings.Contains(err.Error(), c.message) {
				t.Errorf("want the message to name %s, got %q", c.message, err)
			}
		})
	}
}

// A module the pom NAMES and the revision does not carry is genuinely absent, and the root's pins
// stand. A module pom whose read fails fails the reading.
func TestManifestReaderAnAbsentModulePomIsSkippedWhileAFailingOneFailsTheReading(t *testing.T) {
	absent := newReaderFiles().file("pom.xml", readerRootPom)
	equalStrings(t, []string{"eu.wohlben.qits:qits-eventstream"}, pinNames(mustRead(t, absent)), "names")

	unreachable := errors.New("502")
	failing := newReaderFiles().file("pom.xml", readerRootPom).fail("service/pom.xml", unreachable)
	if _, err := ReadManifests(failing); !errors.Is(err, unreachable) {
		t.Errorf("want the module's read error, got %v", err)
	}
}

// --- the reactor -------------------------------------------------------------------------------

// The ROOT pom's properties reach every module, the reactor's own coordinates are reactorOwn, a
// module's parent that is the root is no pin, and one line read by every module is one pin.
func TestManifestReaderTheReactorIsReadWholeBeforeItIsJudged(t *testing.T) {
	files := newReaderFiles().
		file("pom.xml", `<project>
  <groupId>eu.wohlben.qits</groupId>
  <artifactId>qits-ci-parent</artifactId>
  <version>2026.821.1</version>
  <properties><eventstream.version>2026.811.1</eventstream.version></properties>
  <modules><module>domain</module><module>./service/</module></modules>
</project>
`).
		unlisted("domain/pom.xml", `<project>
  <parent>
    <groupId>eu.wohlben.qits</groupId>
    <artifactId>qits-ci-parent</artifactId>
    <version>2026.821.1</version>
  </parent>
  <artifactId>qits-ci-domain</artifactId>
  <dependencies>
    <dependency>
      <groupId>eu.wohlben.qits</groupId>
      <artifactId>qits-eventstream</artifactId>
      <version>${eventstream.version}</version>
    </dependency>
  </dependencies>
</project>
`).
		unlisted("service/pom.xml", `<project>
  <parent>
    <groupId>eu.wohlben.qits</groupId>
    <artifactId>qits-ci-parent</artifactId>
    <version>2026.821.1</version>
  </parent>
  <artifactId>qits-ci</artifactId>
  <modules><module>src/main/webui</module></modules>
  <dependencies>
    <dependency>
      <groupId>eu.wohlben.qits</groupId>
      <artifactId>qits-ci-domain</artifactId>
      <version>${project.version}</version>
    </dependency>
    <dependency>
      <groupId>eu.wohlben.qits</groupId>
      <artifactId>qits-eventstream</artifactId>
      <version>${eventstream.version}</version>
    </dependency>
  </dependencies>
</project>
`)

	pins := mustRead(t, files)

	equalStrings(t, []string{"eu.wohlben.qits:qits-eventstream", "eu.wohlben.qits:qits-ci-domain"},
		pinNames(pins), "no parent pin for the reactor's own root, and one eventstream line")
	if pins[0].Version != "2026.811.1" {
		t.Errorf("the root's property reached the module: got %s", pins[0].Version)
	}
	if pins[0].ManifestPath != "pom.xml" {
		t.Errorf("the line is the root's property: got %s", pins[0].ManifestPath)
	}
	if !pins[1].ReactorOwn {
		t.Error("the reactor's own module is reactorOwn")
	}
	if files.wasRead(func(path string) bool { return strings.Contains(path, "src/main/webui") }) {
		t.Error("an embedded client's pom is never followed")
	}
}

// The root package.json is read through the lock beside it.
func TestManifestReaderTheRootPackageJsonIsReadThroughItsLock(t *testing.T) {
	files := newReaderFiles().
		file("package.json", `{"dependencies":{"@qits/ui-components":"^2026.8.1"}}`).
		file(PackageLockFile, `{"packages":{"node_modules/@qits/ui-components":{"version":"2026.8.3"}}}`).
		file("webui/package.json", `{"dependencies":{"left-pad":"1.0.0"}}`)

	pins := mustRead(t, files)

	want := []ParsedPin{{Ecosystem: NPM, ManifestPath: "package.json", Name: "@qits/ui-components",
		Version: "2026.8.3", Range: "^2026.8.1", Location: "dependencies"}}
	if !reflect.DeepEqual(want, pins) {
		t.Errorf("want %+v, got %+v", want, pins)
	}
}

// --- pnpm-lock.yaml: the two jslibs that carry no package-lock.json at all ------------------

const readerPnpmLockYaml = `lockfileVersion: '9.0'

settings:
  autoInstallPeers: true
  excludeLinksFromLockfile: false

importers:

  .:
    dependencies:
      '@qits/ui-components':
        specifier: 2026.1106.121838
        version: 2026.1106.121838
    devDependencies:
      '@analogjs/vite-plugin-angular':
        specifier: ^2.6.4
        version: 2.6.4(6cfc0391fb3c87d9d0956e87c2618858)
`

func pinNamed(t *testing.T, pins []ParsedPin, name string) ParsedPin {
	t.Helper()
	for _, pin := range pins {
		if pin.Name == name {
			return pin
		}
	}
	t.Fatalf("no pin named %s in %v", name, pins)
	return ParsedPin{}
}

// A repository with no package-lock.json at all — the two jslibs — is still read.
func TestManifestReaderARootPackageJsonWithNoPackageLockIsReadThroughPnpmLock(t *testing.T) {
	files := newReaderFiles().
		file("package.json", `{"dependencies":{"@qits/ui-components":"2026.1106.121838"},
 "devDependencies":{"@analogjs/vite-plugin-angular":"^2.6.4"}}
`).
		file(PnpmLockFile, readerPnpmLockYaml)

	pins := mustRead(t, files)

	if len(pins) != 2 {
		t.Fatalf("want 2 pins, got %v", pins)
	}
	if got := pinNamed(t, pins, "@qits/ui-components").Version; got != "2026.1106.121838" {
		t.Errorf("ui-components: got %s", got)
	}
	if got := pinNamed(t, pins, "@analogjs/vite-plugin-angular").Version; got != "2.6.4" {
		t.Errorf("the peer suffix starting at '(' is stripped: got %s", got)
	}
}

// package-lock.json keeps precedence when a repository carries both.
func TestManifestReaderPackageLockWinsOverPnpmLockWhenBothExist(t *testing.T) {
	files := newReaderFiles().
		file("package.json", `{"dependencies":{"@qits/ui-components":"^2026.8.1"}}`).
		file(PackageLockFile, `{"packages":{"node_modules/@qits/ui-components":{"version":"2026.8.3"}}}`).
		file(PnpmLockFile, readerPnpmLockYaml)

	pins := mustRead(t, files)

	if len(pins) != 1 || pins[0].Version != "2026.8.3" {
		t.Fatalf("package-lock.json answered, so pnpm's was never read: got %v", pins)
	}
	if files.wasRead(func(path string) bool { return path == PnpmLockFile }) {
		t.Error("pnpm-lock.yaml was read")
	}
}

// A pnpm-lock.yaml that will not parse pins nothing rather than failing the whole reading.
func TestManifestReaderAMalformedPnpmLockYieldsNoNpmPinsRatherThanFailing(t *testing.T) {
	files := newReaderFiles().
		file("package.json", `{"dependencies":{"@qits/ui-components":"^2026.8.1"}}`).
		file(PnpmLockFile, "not: [valid: yaml")
	if pins := mustRead(t, files); len(pins) != 0 {
		t.Errorf("want no pins, got %v", pins)
	}
}

// --- go: go.mod at any depth -------------------------------------------------------------------

// The two real go.mod files on the estate, at the depths they really sit at.
func TestManifestReaderGoModIsFoundAtAnyDepth(t *testing.T) {
	files := newReaderFiles().
		file("access-client/go.mod", manifestEstateFile(t, "qits-network-access-service", "access-client/go.mod")).
		file("docker/edge-init/go.mod", manifestEstateFile(t, "qits-edge-service", "docker/edge-init/go.mod")).
		file("access-client/main.go", "package main\n")

	pins := mustRead(t, files)

	if len(pins) != 9 {
		t.Fatalf("want 9 pins, got %d: %v", len(pins), pins)
	}
	found := false
	for _, pin := range pins {
		if pin.Ecosystem != Go {
			t.Errorf("not a GO pin: %+v", pin)
		}
		if pin.ManifestPath == "docker/edge-init/go.mod" && pin.Name == "golang.org/x/sys" && pin.Version == "v0.32.0" {
			found = true
		}
	}
	if !found {
		t.Error("no golang.org/x/sys v0.32.0 pin of docker/edge-init/go.mod")
	}
	equalStrings(t, []string{"access-client/go.mod", "docker/edge-init/go.mod"}, files.read, "reads")
}

// vendor/ and testdata/ hold copies and test inputs, never this repository's modules.
func TestManifestReaderGoModUnderVendorOrTestdataIsNotRead(t *testing.T) {
	files := newReaderFiles().
		file("vendor/golang.org/x/sys/go.mod", "module golang.org/x/sys\nrequire a.b/c v1.0.0\n").
		file("tool/testdata/go.mod", "module example.com/t\nrequire a.b/c v1.0.0\n").
		file("go.mod", "module qits.example/root\nrequire a.b/c v1.0.0\n")

	pins := mustRead(t, files)

	if len(pins) != 1 || pins[0].ManifestPath != "go.mod" {
		t.Fatalf("want one pin of go.mod, got %v", pins)
	}
	equalStrings(t, []string{"go.mod"}, files.read, "reads")
}

// A require of a module another go.mod in this repository declares is the repository's own.
func TestManifestReaderASiblingGoModuleIsTheRepositorysOwn(t *testing.T) {
	files := newReaderFiles().
		file("lib/go.mod", "module qits.example/lib\n").
		file("cmd/go.mod", "module qits.example/cmd\nrequire (\n\tqits.example/lib v0.0.0\n\ta.b/c v1.0.0\n)\n")

	pins := mustRead(t, files)

	if len(pins) != 2 {
		t.Fatalf("want 2 pins, got %v", pins)
	}
	if !pins[0].ReactorOwn || pins[1].ReactorOwn {
		t.Errorf("want the sibling own and the third party not, got %+v", pins)
	}
}

// Ignoring go costs no read of a go.mod.
func TestManifestReaderAnIgnoredGoIsNotRead(t *testing.T) {
	files := newReaderFiles().file("go.mod", "module m\nrequire a.b/c v1.0.0\n")

	if pins := mustRead(t, files, Go); len(pins) != 0 {
		t.Errorf("want no pins, got %v", pins)
	}
	if len(files.read) != 0 {
		t.Errorf("want no reads, got %v", files.read)
	}
}
