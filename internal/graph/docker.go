package graph

import (
	"regexp"
	"strconv"
	"strings"
)

// The DockerParser reads the FROM lines of one Dockerfile — and the ARG defaults a FROM ${…}
// resolves from.
//
// A FROM line's location is a LINE NUMBER, because that is the only address a FROM has. There is
// no key, no element and no property: a file with two stages built from the same image has two
// lines, and each is bumped on its own.
//
// An ARG line's location is arg:<name>, and that is the better address of the two. Three
// repositories on this platform pin their base image in an ARG default rather than on the FROM
// itself — ARG WORKSPACE_IMAGE=…/qits/workspace:2026.902.181302 followed by FROM ${WORKSPACE_IMAGE}
// — because a build argument is what docker build --build-arg can override and a literal FROM is
// not. The build argument's NAME is stable across every edit made above it, where a line number
// goes stale on the first commit that adds a comment.
//
// An image is recorded WITHOUT its registry host, whichever instruction wrote it, and that is
// what lets an ARG pin be the same kind of name a FROM pin is. An ARG default has to be an
// address a docker build can pull on its own — a bare qits/workspace would resolve to Docker Hub
// — so it carries the host by construction, while a FROM inside qits-ci resolves through a
// configured mirror and does not. The two spell one image, and one image is one row:
// qits/workspace, which is the spelling mt_latest is keyed by (qits-ci's SoftwareRelease
// publishes qits/workspace) and the spelling the OCI tag listing is addressed with.
// bus/SoftwareReleaseListener states that contract and names this parser as the side that keeps
// it; see unqualifiedImage.
//
// A digest pin is not read. FROM image@sha256:… names a content address rather than a version,
// and there is no ordering over content addresses — a "newer" one is a decision somebody else
// made.
//
// A tagless FROM is not read either. It means :latest, which is a moving reference; there is
// nothing to compare and nothing to write.
//
// An ARG value is held to MORE than a FROM's word, because an ARG says less. A FROM line declares
// outright that its word is an image; an ARG declares only a default, and the Dockerfiles on this
// platform put ports, download URLs and plain version numbers in them beside the one base image.
// So a value becomes a pin only when nothing else can explain it — see dockerArgument.
//
// Which images survive is not decided here. This parser reports every reference it can read and
// the scanner keeps only the ones the internal image prefixes claim — v1 does not order external
// base tags, because tag order across vendors is a later decision.

// DockerArgLocation is what a location of an ARG pin is spelled with. The applier anchors the
// edit on it.
const DockerArgLocation = "arg:"

// dockerArgName is a build argument's name, which docker holds to the same shape an environment
// variable has. A value under any other name would not build, and the name reaches an awk -v in
// the bump step — so a line this does not recognise is not a pin rather than a pin nothing can
// apply.
var dockerArgName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ParseDockerfile is the image pins of one Dockerfile; manifestPath is its repository-relative
// path.
func ParseDockerfile(manifestPath, dockerfile string) []ParsedPin {
	if isBlank(dockerfile) {
		return nil
	}
	var pins []ParsedPin
	for index, raw := range splitLines(dockerfile) {
		line := javaTrim(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		words := javaSplitWords(line)
		switch strings.ToUpper(words[0]) {
		case "FROM":
			pins = dockerFrom(pins, manifestPath, words, index+1)
		case "ARG":
			pins = dockerArg(pins, manifestPath, words)
		default:
			// Every other instruction. A Dockerfile is mostly RUN and COPY.
		}
	}
	return pins
}

// dockerFrom is one FROM line, addressed by the line it sits on.
func dockerFrom(pins []ParsedPin, manifestPath string, words []string, line int) []ParsedPin {
	reference, ok := dockerReference(words)
	if !ok {
		return pins
	}
	if pin, ok := dockerImage(reference, manifestPath, "line:"+strconv.Itoa(line)); ok {
		pins = append(pins, pin)
	}
	return pins
}

// dockerArg is one ARG line, addressed by the argument's name.
//
// Every <name>=<value> on the line is looked at: buildkit takes several per instruction, and a
// ARG NAME with no value declares an argument rather than defaulting one — there is nothing
// pinned in it to read.
func dockerArg(pins []ParsedPin, manifestPath string, words []string) []ParsedPin {
	for _, word := range words[1:] {
		equals := strings.IndexByte(word, '=')
		if equals <= 0 {
			continue
		}
		name := word[:equals]
		if !dockerArgName.MatchString(name) {
			continue
		}
		if pin, ok := dockerArgument(word[equals+1:], manifestPath, DockerArgLocation+name); ok {
			pins = append(pins, pin)
		}
	}
	return pins
}

// dockerArgument is an ARG default that is an image reference; false for one that is anything
// else.
//
// Two exclusions beyond a FROM's, and each has a live case behind it. A value carrying :// is a
// URL — ARG OPENVSCODE_URL=https://…/openvscode.tar.gz — and a scheme's own colon is not a tag.
// And the reference has to carry a / before its tag, which is what keeps
// ARG OPENVSCODE_VERSION=1.109.5 and ARG PORT=8080:3000 out: every image this platform builds
// against is written [host/]namespace/name, and a single-segment value is a Docker Hub official
// image nobody here pins in an ARG.
func dockerArgument(value, manifestPath, location string) (ParsedPin, bool) {
	if strings.Contains(value, "://") || !strings.Contains(value, "/") {
		return ParsedPin{}, false
	}
	return dockerImage(value, manifestPath, location)
}

// dockerImage is one image reference as a pin; false when it is not a version this service can
// move.
//
// The exclusions are the same whichever instruction the reference was written on, because they
// are facts about the reference rather than about the line.
func dockerImage(reference, manifestPath, location string) (ParsedPin, bool) {
	if strings.Contains(reference, "@") {
		return ParsedPin{}, false
	}
	tagSeparator := dockerTagSeparator(reference)
	if tagSeparator < 0 {
		return ParsedPin{}, false
	}
	image := unqualifiedImage(reference[:tagSeparator])
	tag := reference[tagSeparator+1:]
	// A build-arg reference resolves at build time, not here; there is no version to record. The
	// registry HOST is stripped first, because a host-only build-arg is the platform's domain
	// (${QITS_DOMAIN}), which the record drops anyway — only a $ surviving past the host rejects.
	if strings.Contains(image, "$") || strings.Contains(tag, "$") {
		return ParsedPin{}, false
	}
	if image == "" || tag == "" {
		return ParsedPin{}, false
	}
	return pinOf(Docker, manifestPath, image, tag, "", location), true
}

// dockerReference is the image reference of a FROM line: the first word that is neither the verb
// nor a flag, and the stage alias after AS is dropped.
func dockerReference(words []string) (string, bool) {
	for _, word := range words[1:] {
		if strings.HasPrefix(word, "--") {
			continue
		}
		return word, true
	}
	return "", false
}

// dockerTagSeparator is where the tag starts, or -1 when there is none.
//
// The colon has to be AFTER the last slash: mirror.dev.localhost:8080/quay/image has a colon in
// its registry host, and reading that as a tag would name an image nobody wrote.
func dockerTagSeparator(reference string) int {
	lastSlash := strings.LastIndexByte(reference, '/')
	colon := strings.LastIndexByte(reference, ':')
	if colon > lastSlash {
		return colon
	}
	return -1
}

// unqualifiedImage is an image name without the registry host it was written against.
//
// Docker's own test decides what a host is, and it is a test on the FIRST path segment alone: a
// segment carrying a . or a :, or spelled localhost, is a registry — everything else is a
// namespace. That is exactly why registry.dev.localhost:8080/qits/workspace is one image and
// qits/workspace is the same one, while qits/build-images/maven-base keeps all three of its
// segments.
//
// Only a HOST is dropped, never a namespace, so the name still says who publishes the image —
// which is what the internal/external rule reads.
func unqualifiedImage(image string) string {
	slash := strings.IndexByte(image, '/')
	if slash < 0 {
		return image
	}
	first := image[:slash]
	if strings.ContainsAny(first, ".:") || first == "localhost" {
		return image[slash+1:]
	}
	return image
}
