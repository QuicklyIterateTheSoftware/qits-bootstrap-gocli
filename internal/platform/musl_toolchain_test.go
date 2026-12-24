package platform

import (
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// The two tarballs read out of qits-mirror-node-daemon's Dockerfile. What this decides is what a
// bootstrap uploads into an empty store and what it checks the bytes against, so a parse that
// quietly found nothing would be a boot that dies in an ADD thirty-seven phases in.

const muslTestOrigin = "qits-mirror-node-daemon/docker/Dockerfile"

// muslTestDockerfile is the shape the real file has, trimmed to the lines this reads.
const muslTestDockerfile = `# --- WHERE THE TWO TARBALLS COME FROM ---
#   x86_64-linux-musl-native.tgz  89080066 B  sha256 eb1db6f0f3c2bdbdbfb993d7ef7e2eeef82ac1259f6a6e1757c33a97dbcef3ad
#                                 from https://more.musl.cc/11.2.1/x86_64-linux-musl/
#   zlib-1.3.1.tar.gz              1512791 B  sha256 9a93b2b7dfdac77ceba5a558a580e74667dd6fede4585b91eefb60f03b72df23
#                                 from the GitHub release, not zlib.net
#
# The upstream URLs remain valid overrides:
#
#   docker build --build-arg MUSL_URL=https://more.musl.cc/11.2.1/x86_64-linux-musl/x86_64-linux-musl-native.tgz \
#                --build-arg ZLIB_URL=https://github.com/madler/zlib/releases/download/v1.3.1/zlib-1.3.1.tar.gz \
#                -t qits/graalvmce-musl-builder:jdk-25 -f docker/Dockerfile .
ARG MUSL_URL=http://registry.dev.localhost:8080/artifacts/maven/maven/eu/wohlben/qits/toolchain/x86_64-linux-musl-native/11.2.1/x86_64-linux-musl-native-11.2.1.tgz
ARG ZLIB_URL=http://registry.dev.localhost:8080/artifacts/maven/maven/eu/wohlben/qits/toolchain/zlib/1.3.1/zlib-1.3.1.tar.gz

FROM scratch AS tarballs
ARG MUSL_URL
ARG ZLIB_URL
ADD $MUSL_URL /musl.tgz
ADD $ZLIB_URL /zlib.tar.gz
`

func muslTestRead(t *testing.T, dockerfile string) []MuslTarball {
	t.Helper()
	tarballs, err := ReadMuslToolchain(dockerfile, muslTestOrigin)
	if err != nil {
		t.Fatal(err)
	}
	return tarballs
}

func muslTestStorePaths(tarballs []MuslTarball) []string {
	var paths []string
	for _, tarball := range tarballs {
		paths = append(paths, tarball.StorePath())
	}
	return paths
}

func muslTestRefused(t *testing.T, err error, contains ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("no refusal")
	}
	for _, text := range contains {
		if !strings.Contains(err.Error(), text) {
			t.Errorf("%q does not say %q", err, text)
		}
	}
}

// The coordinate is the ARG default's, which is real Dockerfile syntax. The store path has to be
// the one the ADD would have fetched, character for character: this run uploads to it and then
// hands the build the same path under an address that exists.
func TestMuslToolchainTheStoreCoordinateIsTheOneTheArgDefaultNames(t *testing.T) {
	tarballs := muslTestRead(t, muslTestDockerfile)

	if len(tarballs) != 2 {
		t.Fatalf("tarballs = %v", tarballs)
	}
	musl := tarballs[0]
	for _, c := range [][2]string{
		{musl.Arg, "MUSL_URL"},
		{musl.GroupPath, "eu/wohlben/qits/toolchain"},
		{musl.GroupID(), "eu.wohlben.qits.toolchain"},
		{musl.ArtifactID, "x86_64-linux-musl-native"},
		{musl.Version, "11.2.1"},
		{musl.Extension, "tgz"},
		{musl.StorePath(), "eu/wohlben/qits/toolchain/x86_64-linux-musl-native/11.2.1/x86_64-linux-musl-native-11.2.1.tgz"},
		// A two-part extension, which Maven's packaging carries as it stands.
		{tarballs[1].Extension, "tar.gz"},
		{tarballs[1].StorePath(), "eu/wohlben/qits/toolchain/zlib/1.3.1/zlib-1.3.1.tar.gz"},
	} {
		if c[0] != c[1] {
			t.Errorf("got %q, want %q", c[0], c[1])
		}
	}
}

// The qits-1402 spelling yields the same coordinates. The defaults moved to the public edge name
// with the build-arg unexpanded, over https; the store path is cut at the maven root, so only the
// host changed and nothing this reads did. The old spelling is still met while the fleet
// releases, which is what muslTestDockerfile keeps covering.
func TestMuslToolchainTheEdgeNameSpellingYieldsTheSameCoordinates(t *testing.T) {
	edge := strings.ReplaceAll(strings.ReplaceAll(muslTestDockerfile, "ARG MUSL_URL=",
		"ARG QITS_DOMAIN=wohlben.eu\nARG MUSL_URL="),
		"http://registry.dev.localhost:8080/", "https://registry.qits.${QITS_DOMAIN}/")
	if !strings.Contains(edge, "ARG ZLIB_URL=https://registry.qits.${QITS_DOMAIN}/artifacts/maven/maven/") {
		t.Fatal(edge)
	}

	tarballs := muslTestRead(t, edge)

	if tarballs[0].Arg != "MUSL_URL" || tarballs[1].Arg != "ZLIB_URL" || len(tarballs) != 2 {
		t.Errorf("args = %v", tarballs)
	}
	if got, want := muslTestStorePaths(tarballs), muslTestStorePaths(muslTestRead(t, muslTestDockerfile)); !reflect.DeepEqual(got, want) {
		t.Errorf("store paths = %v, want %v", got, want)
	}
	if tarballs[0].StorePath() != "eu/wohlben/qits/toolchain/x86_64-linux-musl-native/11.2.1/x86_64-linux-musl-native-11.2.1.tgz" {
		t.Error(tarballs[0].StorePath())
	}
	if tarballs[1].GroupID() != "eu.wohlben.qits.toolchain" || tarballs[1].Extension != "tar.gz" {
		t.Error(tarballs[1])
	}
}

// The pins belong to the repository that consumes the bytes, so they are read rather than copied
// into this program. Verified once against three sources on 2026-09-05: the Dockerfile's own
// record, the live platform's store, and a fresh download from upstream — all three agreed on both
// hashes.
func TestMuslToolchainTheSizeAndHashComeFromTheDockerfilesOwnRecord(t *testing.T) {
	tarballs := muslTestRead(t, muslTestDockerfile)

	if tarballs[0].SHA256 != "eb1db6f0f3c2bdbdbfb993d7ef7e2eeef82ac1259f6a6e1757c33a97dbcef3ad" ||
		tarballs[0].Bytes != 89080066 {
		t.Error(tarballs[0])
	}
	if tarballs[1].SHA256 != "9a93b2b7dfdac77ceba5a558a580e74667dd6fede4585b91eefb60f03b72df23" ||
		tarballs[1].Bytes != 1512791 {
		t.Error(tarballs[1])
	}
}

// The comment names the UPSTREAM file and the store names the versioned one, so the pin line is
// found by artifact id rather than by file name — the half both spellings share.
func TestMuslToolchainTheUpstreamAddressIsTheOverrideExampleInTheSameFile(t *testing.T) {
	tarballs := muslTestRead(t, muslTestDockerfile)

	if tarballs[0].Upstream != "https://more.musl.cc/11.2.1/x86_64-linux-musl/x86_64-linux-musl-native.tgz" {
		t.Error(tarballs[0].Upstream)
	}
	if tarballs[1].Upstream != "https://github.com/madler/zlib/releases/download/v1.3.1/zlib-1.3.1.tar.gz" {
		t.Error(tarballs[1].Upstream)
	}
}

// An ARG that points somewhere else is a dev machine's business, not the store's.
func TestMuslToolchainAnArgThatDoesNotPointIntoTheStoreIsNotSeeded(t *testing.T) {
	_, err := ReadMuslToolchain("ARG MUSL_URL=https://more.musl.cc/11.2.1/x86_64-linux-musl-native.tgz\n",
		muslTestOrigin)
	muslTestRefused(t, err, muslTestOrigin+" declares no ARG")
}

// A reformatted comment stops the seed instead of unpinning it. The alternative is uploading
// ninety megabytes from a community host with nothing to check them against, into a store every
// later build of this platform trusts.
func TestMuslToolchainAMissingPinIsLoudRatherThanAnUncheckedUpload(t *testing.T) {
	withoutPins := regexp.MustCompile(`(?m)^#   x86_64.*$`).ReplaceAllString(muslTestDockerfile,
		"#   the musl toolchain")

	_, err := ReadMuslToolchain(withoutPins, muslTestOrigin)
	muslTestRefused(t, err, "x86_64-linux-musl-native", muslTestOrigin+" records no")
}

func TestMuslToolchainAMissingUpstreamAddressIsLoudToo(t *testing.T) {
	withoutUpstream := regexp.MustCompile(`(?m)^#   docker build --build-arg MUSL_URL.*$`).
		ReplaceAllLiteralString(muslTestDockerfile, `#   docker build \`)

	_, err := ReadMuslToolchain(withoutUpstream, muslTestOrigin)
	muslTestRefused(t, err, muslTestOrigin+" records no upstream address for MUSL_URL")
}

// The node mirror's own file (qits-3883): the example's last line has the build context after the
// address, and the URLs start with another ARG. Both tarballs are read whole.
func TestMuslToolchainTheNodeMirrorsOwnFileIsRead(t *testing.T) {
	content, err := os.ReadFile("testdata/seed-dockerfiles/qits-mirror-node-daemon.Dockerfile")
	if err != nil {
		t.Fatal(err)
	}

	if got, want := muslTestRead(t, string(content)), muslTestRead(t, muslTestDockerfile); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// The address ends where the example goes on: a blank, a backslash, or the end of the line.
func TestMuslToolchainTheUpstreamAddressEndsWhereTheExampleGoesOn(t *testing.T) {
	address := "https://github.com/madler/zlib/releases/download/v1.3.1/zlib-1.3.1.tar.gz"
	line := regexp.MustCompile(`(?m)(ZLIB_URL=https://github\S+).*$`)
	for _, rest := range []string{"", " .", " \\", "\\", " -t x ."} {
		dockerfile := line.ReplaceAllString(muslTestDockerfile, "${1}"+strings.ReplaceAll(rest, "$", "$$"))

		if got := muslTestRead(t, dockerfile)[1].Upstream; got != address {
			t.Errorf("%q: %s", rest, got)
		}
	}
}

// A Dockerfile that only CONSUMES the toolchain is read as references (qits-889):
// qits-platform-access-monorepo's binary build ADDs the same two coordinates and records no pin of
// its own, so its store paths are what is asked of the volume and nothing is checked further.
func TestMuslToolchainAConsumerOfTheToolchainIsReadAsReferences(t *testing.T) {
	consumer := `ARG QITS_DOMAIN=wohlben.eu
ARG MUSL_URL=https://registry.qits.${QITS_DOMAIN}/artifacts/maven/maven/eu/wohlben/qits/toolchain/x86_64-linux-musl-native/11.2.1/x86_64-linux-musl-native-11.2.1.tgz
ARG ZLIB_URL=https://registry.qits.${QITS_DOMAIN}/artifacts/maven/maven/eu/wohlben/qits/toolchain/zlib/1.3.1/zlib-1.3.1.tar.gz
FROM scratch AS tarballs
ADD $MUSL_URL /musl.tgz
`

	tarballs, err := MuslToolchainReferences(consumer, muslTestOrigin)
	if err != nil {
		t.Fatal(err)
	}

	if len(tarballs) != 2 || tarballs[0].Arg != "MUSL_URL" || tarballs[1].Arg != "ZLIB_URL" {
		t.Errorf("args = %v", tarballs)
	}
	if got, want := muslTestStorePaths(tarballs), []string{
		"eu/wohlben/qits/toolchain/x86_64-linux-musl-native/11.2.1/x86_64-linux-musl-native-11.2.1.tgz",
		"eu/wohlben/qits/toolchain/zlib/1.3.1/zlib-1.3.1.tar.gz",
	}; !reflect.DeepEqual(got, want) {
		t.Errorf("store paths = %v", got)
	}
	for _, tarball := range tarballs {
		if tarball.SHA256 != "" {
			t.Errorf("%s has a checksum", tarball.Arg)
		}
	}
	// The pinning read refuses the same file: it records no upstream and no checksum.
	if _, err := ReadMuslToolchain(consumer, muslTestOrigin); err == nil {
		t.Error("the pinning read accepted a file with no pins")
	}
}

// A URL that starts with another ARG (qits-3883, qits-4726): the root ARG takes the injected
// address, else the public one, and neither changes the path below it.
func TestMuslToolchainAUrlThatNamesAnotherArgIsRead(t *testing.T) {
	consumer := `ARG QITS_DOMAIN
ARG QITS_MAVEN_REPOSITORY_URL=
ARG TOOLCHAIN_MAVEN_ROOT=${QITS_MAVEN_REPOSITORY_URL:-https://registry.qits.${QITS_DOMAIN}/artifacts/maven/maven}
ARG MUSL_URL=${TOOLCHAIN_MAVEN_ROOT}/eu/wohlben/qits/toolchain/musl/1/musl-1.tgz
ARG ZLIB_URL=$TOOLCHAIN_MAVEN_ROOT/eu/wohlben/qits/toolchain/zlib/2/zlib-2.tar.gz
FROM scratch AS tarballs
`

	tarballs, err := MuslToolchainReferences(consumer, muslTestOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := muslTestStorePaths(tarballs), []string{"eu/wohlben/qits/toolchain/musl/1/musl-1.tgz",
		"eu/wohlben/qits/toolchain/zlib/2/zlib-2.tar.gz"}; !reflect.DeepEqual(got, want) {
		t.Errorf("store paths = %v", got)
	}
}
