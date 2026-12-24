package host

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// The payload image's tag is a digest of what the image build reads. Two properties matter: the
// same checkout names the same image, so a rerun rebuilds nothing, and a changed source names a
// different one, so a stale image cannot be run by mistake.

func checkout(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, dir := range []string{"docker", "cmd/qits-bootstrap", "internal/engine"} {
		mkdirs(t, filepath.Join(root, dir))
	}
	write(t, filepath.Join(root, "docker/Dockerfile.bootstrap"), "FROM scratch\n")
	write(t, filepath.Join(root, "docker/cold-build.sh"), "#!/bin/sh\n")
	write(t, filepath.Join(root, "go.mod"), "module x\n")
	write(t, filepath.Join(root, "go.sum"), "")
	write(t, filepath.Join(root, "cmd/qits-bootstrap/main.go"), "package main\n")
	write(t, filepath.Join(root, "internal/engine/engine.go"), "package engine\n")
	return root
}

func tagOf(t *testing.T, root string) string {
	t.Helper()
	tag, err := PayloadTag(root)
	if err != nil {
		t.Fatal(err)
	}
	return tag
}

func TestTheSameCheckoutIsTheSameImage(t *testing.T) {
	root := checkout(t)
	if a, b := tagOf(t, root), tagOf(t, root); a != b || len(a) != 12 {
		t.Error(a, b)
	}
	if ref, _ := PayloadReference(root); !strings.HasPrefix(ref, "qits-bootstrap:") {
		t.Error(ref)
	}
}

func TestThePayloadIsNotSweptByUnwrap(t *testing.T) {
	// unwrap removes every image under qits/, and this is the image the running unwrap is
	// executing from. The name is what keeps it out of that sweep.
	if strings.HasPrefix(Repository, "qits/") {
		t.Error(Repository)
	}
}

func TestAChangedSourceIsANewImage(t *testing.T) {
	root := checkout(t)
	before := tagOf(t, root)
	write(t, filepath.Join(root, "internal/engine/engine.go"), "package engine // changed\n")
	if tagOf(t, root) == before {
		t.Error("same tag")
	}
}

func TestAChangedDockerfileIsANewImage(t *testing.T) {
	root := checkout(t)
	before := tagOf(t, root)
	write(t, filepath.Join(root, "docker/Dockerfile.bootstrap"), "FROM alpine\n")
	if tagOf(t, root) == before {
		t.Error("same tag")
	}
}

func TestAMovedFileIsANewImage(t *testing.T) {
	root := checkout(t)
	before := tagOf(t, root)
	if err := os.Rename(filepath.Join(root, "internal/engine/engine.go"), filepath.Join(root, "internal/engine/run.go")); err != nil {
		t.Fatal(err)
	}
	if tagOf(t, root) == before {
		t.Error("same tag")
	}
}

func TestWhatTheImageBuildDoesNotReadDoesNotRebuildIt(t *testing.T) {
	root := checkout(t)
	before := tagOf(t, root)
	write(t, filepath.Join(root, "README.md"), "read me\n")
	write(t, filepath.Join(root, "bootstrap.sh"), "#!/bin/sh\n")
	// target/ least of all: the image builds its own binary in the builder stage, so a host
	// build's output is not an input here.
	mkdirs(t, filepath.Join(root, "target/launcher"))
	write(t, filepath.Join(root, "target/launcher/qits-bootstrap"), "not a binary\n")
	if tagOf(t, root) != before {
		t.Error("a file the build does not read changed the tag")
	}
}

func TestEverythingTheDockerfileCopiesIsHashed(t *testing.T) {
	// The two lists drift silently and both directions are wrong: a path copied but not hashed is
	// a source change that reuses a stale image, and a path hashed but not copied is a rebuild
	// that changes nothing. The real Dockerfile is read, so this catches the drift on the commit
	// that causes it.
	data, err := os.ReadFile(filepath.Join("..", "..", Dockerfile))
	if err != nil {
		t.Fatal(err)
	}
	copied := copiedSources(data)
	if len(copied) == 0 {
		t.Fatal("the Dockerfile copies nothing")
	}
	want := append(append([]string(nil), copied...), Dockerfile)
	got := append([]string(nil), Content...)
	sort.Strings(want)
	sort.Strings(got)
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("hashed %v, copied %v", got, want)
	}
}

// The real Dockerfile: the build stage takes QITS_ORG_URL as an argument before the RUN that clones
// the library (port gap #27), and the payload stage installs the zone database the TZ the launcher
// passes is read against (port gap #26).
func TestTheDockerfileTakesTheOrgAndCarriesTheZoneDatabase(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", Dockerfile))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	build := text[strings.Index(text, " AS build"):strings.Index(text, " AS launcher")]
	arg, run := strings.Index(build, "\nARG QITS_ORG_URL\n"), strings.Index(build, "docker/cold-build.sh &&")
	if arg < 0 || run < 0 || arg > run {
		t.Errorf("the build stage does not take ARG QITS_ORG_URL before the cold build:\n%s", build)
	}
	payload := text[strings.Index(text, " AS payload"):]
	if !strings.Contains(payload, "        tzdata\n") {
		t.Errorf("the payload stage installs no tzdata:\n%s", payload)
	}
}

func TestAContextThatIsNotThisCheckoutSaysSo(t *testing.T) {
	_, err := PayloadTag(t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "is not a qits-bootstrap-gocli checkout") {
		t.Error(err)
	}
}
