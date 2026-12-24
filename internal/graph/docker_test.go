package graph

import (
	"strings"
	"testing"
)

// A FROM line's only address is its line number; an ARG's is the argument's name.

const testDockerfile = `# a comment
FROM mirror.dev.localhost:8080/quay/quarkus/ubi9-quarkus-mandrel-builder-image:jdk-25 AS build
FROM --platform=linux/amd64 qits/build-images/maven-base:2026.813.1
FROM qits/build-images/node-base@sha256:0123456789abcdef
FROM qits/build-images/ci-base
FROM qits/build-images/${TAGGED}:latest
from qits/build-images/lower:1.2.3
FROM registry.qits.${QITS_DOMAIN}/qits/workspace-base:2026.1016.123855
FROM registry.qits.${QITS_DOMAIN}/quay/quarkus/ubi9-quarkus-mandrel-builder-image:jdk-25
FROM registry.example/qits/${NAME}:1
`

// The shape the three ARG-pinned repositories are written in: a default that a docker build
// --build-arg can override, and a FROM that resolves it. Everything else on this file is what a
// real one carries beside the base image — a download url, a plain version, a port, and the bare
// re-declaration that brings the argument into the second stage.
const testArgDockerfile = `ARG OPENVSCODE_VERSION=1.109.5
ARG OPENVSCODE_URL=https://github.com/gitpod-io/openvscode-server/releases/download/x.tar.gz
ARG PORT=8080:3000
ARG WORKSPACE_IMAGE=registry.dev.localhost:8080/qits/workspace:2026.902.181302
FROM ${WORKSPACE_IMAGE}
ARG BASE=qits/workspace-base:2026.902.143920
ARG DIGESTED=qits/workspace-base@sha256:0123456789abcdef
ARG TAGLESS=qits/workspace-base
ARG DERIVED=${WORKSPACE_IMAGE}
ARG WORKSPACE_IMAGE
ARG WORKSPACE_BASE=registry.qits.${QITS_DOMAIN}/qits/workspace-base:2026.1016.123855
ARG MANDREL_BUILDER=registry.qits.${QITS_DOMAIN}/quay/quarkus/ubi9-quarkus-mandrel-builder-image:jdk-25
ARG DOMAIN_STILL_NULL=registry.example/qits/${NAME}:1
`

func dockerPinNamed(pins []ParsedPin, name string) (ParsedPin, bool) {
	for _, pin := range pins {
		if pin.Name == name {
			return pin, true
		}
	}
	return ParsedPin{}, false
}

// dockerPinAt: an ARG pin is addressed by its argument's name, so that is what the assertions look it
// up by.
func dockerPinAt(pins []ParsedPin, location string) (ParsedPin, bool) {
	for _, pin := range pins {
		if pin.Location == location {
			return pin, true
		}
	}
	return ParsedPin{}, false
}

func mustDockerPin(t *testing.T, pin ParsedPin, ok bool, what string) ParsedPin {
	t.Helper()
	if !ok {
		t.Fatalf("no pin %s", what)
	}
	return pin
}

func TestDockerFromLineIsLocatedByItsLineNumber(t *testing.T) {
	pin, ok := dockerPinNamed(ParseDockerfile("Dockerfile", testDockerfile), "qits/build-images/maven-base")
	maven := mustDockerPin(t, pin, ok, "maven-base")
	if maven.Version != "2026.813.1" || maven.Location != "line:3" || maven.ManifestPath != "Dockerfile" {
		t.Fatalf("got %+v", maven)
	}
}

// mirror.dev.localhost:8080/... — reading that colon as a tag would name an image nobody wrote.
// The host is then dropped from the NAME, which is a different rule and the next test's.
func TestDockerColonInTheRegistryHostIsNotATag(t *testing.T) {
	pin, ok := dockerPinAt(ParseDockerfile("Dockerfile", testDockerfile), "line:2")
	builder := mustDockerPin(t, pin, ok, "line:2")
	if builder.Version != "jdk-25" || builder.Name != "quay/quarkus/ubi9-quarkus-mandrel-builder-image" {
		t.Fatalf("got %+v", builder)
	}
}

// ONE IMAGE IS ONE ROW, whether the reference that named it carried a registry or not.
func TestDockerRegistryHostIsAnAddressAndNotPartOfTheName(t *testing.T) {
	pins := ParseDockerfile("Dockerfile", testArgDockerfile)
	for _, c := range []struct{ location, name string }{
		{"arg:WORKSPACE_IMAGE", "qits/workspace"},
		// A namespace is not a host, so a two-segment name keeps both of its segments.
		{"arg:BASE", "qits/workspace-base"},
	} {
		pin, ok := dockerPinAt(pins, c.location)
		if got := mustDockerPin(t, pin, ok, c.location); got.Name != c.name {
			t.Errorf("%s: got %q, want %q", c.location, got.Name, c.name)
		}
	}
}

func TestDockerExclusions(t *testing.T) {
	pins := ParseDockerfile("Dockerfile", testDockerfile)
	cases := []struct{ what, name string }{
		{"a digest is a content address and has no order", "qits/build-images/node-base"},
		{"a tagless FROM means latest and there is nothing to compare", "qits/build-images/ci-base"},
	}
	for _, c := range cases {
		if _, ok := dockerPinNamed(pins, c.name); ok {
			t.Errorf("%s: %s is a pin", c.what, c.name)
		}
	}
	// A build arg resolves at build time and not here.
	for _, pin := range pins {
		if strings.Contains(pin.Name, "$") {
			t.Errorf("a build arg is a pin: %+v", pin)
		}
	}
}

// A build-arg HOST — registry.qits.${QITS_DOMAIN} — is the platform's public domain, which
// unqualifiedImage drops before the $ rejection ever sees it.
func TestDockerDollarConfinedToTheHostIsStrippedBeforeTheDollarCheck(t *testing.T) {
	from := ParseDockerfile("Dockerfile", testDockerfile)
	args := ParseDockerfile("Dockerfile", testArgDockerfile)
	cases := []struct {
		pins          []ParsedPin
		location      string
		name, version string
	}{
		{from, "line:8", "qits/workspace-base", "2026.1016.123855"},
		{from, "line:9", "quay/quarkus/ubi9-quarkus-mandrel-builder-image", "jdk-25"},
		{args, "arg:WORKSPACE_BASE", "qits/workspace-base", "2026.1016.123855"},
		{args, "arg:MANDREL_BUILDER", "quay/quarkus/ubi9-quarkus-mandrel-builder-image", "jdk-25"},
	}
	for _, c := range cases {
		pin, ok := dockerPinAt(c.pins, c.location)
		got := mustDockerPin(t, pin, ok, c.location)
		if got.Name != c.name || got.Version != c.version {
			t.Errorf("%s: got %s:%s", c.location, got.Name, got.Version)
		}
	}
}

// A $ that survives past the host still resolves at build time and is still not a pin.
func TestDockerDollarPastTheHostStillRejects(t *testing.T) {
	if _, ok := dockerPinAt(ParseDockerfile("Dockerfile", testDockerfile), "line:10"); ok {
		t.Error("line:10 is a pin")
	}
	if _, ok := dockerPinAt(ParseDockerfile("Dockerfile", testArgDockerfile), "arg:DOMAIN_STILL_NULL"); ok {
		t.Error("arg:DOMAIN_STILL_NULL is a pin")
	}
}

func TestDockerVerbIsCaseInsensitive(t *testing.T) {
	pin, ok := dockerPinNamed(ParseDockerfile("Dockerfile", testDockerfile), "qits/build-images/lower")
	if got := mustDockerPin(t, pin, ok, "lower"); got.Version != "1.2.3" {
		t.Fatalf("got %+v", got)
	}
}

// THE ARGUMENT'S NAME IS THE ADDRESS.
func TestDockerArgDefaultIsPinnedAndLocatedByItsArgumentName(t *testing.T) {
	pins := ParseDockerfile("Dockerfile", testArgDockerfile)
	pin, ok := dockerPinAt(pins, "arg:WORKSPACE_IMAGE")
	workspace := mustDockerPin(t, pin, ok, "arg:WORKSPACE_IMAGE")
	if workspace.Name != "qits/workspace" || workspace.Version != "2026.902.181302" || workspace.ManifestPath != "Dockerfile" {
		t.Errorf("got %+v", workspace)
	}
	pin, ok = dockerPinAt(pins, "arg:BASE")
	base := mustDockerPin(t, pin, ok, "arg:BASE")
	if base.Name != "qits/workspace-base" || base.Version != "2026.902.143920" {
		t.Errorf("got %+v", base)
	}
}

// An ARG is held to everything a FROM is, and to two more, because a Dockerfile's arguments are
// not all images.
func TestDockerArgThatIsNoImageReferenceIsNotAPin(t *testing.T) {
	pins := ParseDockerfile("Dockerfile", testArgDockerfile)
	for _, c := range []struct{ location, why string }{
		{"arg:DIGESTED", "a digest is a content address"},
		{"arg:TAGLESS", "a tagless reference is a moving one"},
		{"arg:DERIVED", "an expression resolves at build time"},
		{"arg:OPENVSCODE_URL", "a download url is not an image"},
		{"arg:OPENVSCODE_VERSION", "a plain version names no image"},
		{"arg:PORT", "8080:3000 is not an image and a tag"},
	} {
		if _, ok := dockerPinAt(pins, c.location); ok {
			t.Errorf("%s: %s", c.location, c.why)
		}
	}
}

// An ARG NAME with no default declares an argument; there is nothing pinned to read.
func TestDockerRedeclaredArgumentCarriesNoDefaultAndIsNotASecondPin(t *testing.T) {
	count := 0
	for _, pin := range ParseDockerfile("Dockerfile", testArgDockerfile) {
		if pin.Location == "arg:WORKSPACE_IMAGE" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("got %d", count)
	}
}
