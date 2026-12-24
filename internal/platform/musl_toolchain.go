package platform

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// The two tarballs a musl native build is made with, read out of the Dockerfile that consumes
// them — qits-mirror-node-daemon's docker/Dockerfile, the last one on the platform since the Java
// runner is retired (qits-4858): qits-bootstrap-cli's MuslToolchain.
//
// qits-ci-daemon's builder Dockerfile, which that one came from, stopped fetching its GraalVM musl
// toolchain and its zlib source from the internet on 2026-09-05: a community host that is slow on
// a good day was down on a bad one, and a QA run reddened on it the first time the docker layer
// cache had been collected out from under the repository. Both tarballs are uploaded once,
// unmodified, under eu.wohlben.qits.toolchain in the platform's own Maven store, and the
// Dockerfile's two ARG defaults name them there.
//
// Which is a coordinate a cold platform's store does not hold. Nothing in the estate seeds them —
// they were uploaded by hand on the live platform — so the first bootstrap of a fresh host reaches
// phase 37 and dies in the ADD, and the default ARG host makes the failure read as a network fault
// rather than a missing artifact: registry.dev.localhost:8080 is an edge vhost, and no edge exists
// that early in a boot. Measured on 2026-09-05: dial tcp [::1]:8080: connection refused.
//
// The host in front of the coordinate is not read. Since qits-1402 the defaults spell the public
// edge name, https://registry.qits.${QITS_DOMAIN}/artifacts/maven/maven/…, and the older
// http://registry.dev.localhost:8080/… is still met while the fleet releases; both are cut at
// muslMavenRoot, so the scheme, the host and an unexpanded build-arg in it make no difference to
// the coordinate. The seed build overrides the ARG either way.
//
// The pins are the consuming repository's, and they are read rather than copied. The Dockerfile
// records each tarball's size and sha256 beside its upstream address, because those facts belong
// to the image that is built from them — a CLI holding its own copy would be a second place to
// update and a silent way to disagree. So this reads them, and a Dockerfile whose comment block
// has been reformatted past recognition fails loudly here rather than seeding unverified bytes.

// muslMavenRoot is where the store's Maven repository begins in an artifact URL.
const muslMavenRoot = "/artifacts/maven/maven/"

var (
	// muslArg is ARG <name>=<default>: real Dockerfile syntax, and the coordinate's home.
	muslArg = regexp.MustCompile(`(?m)^ARG[ \t]+([A-Za-z0-9_]+)=(\S*)[ \t]*$`)
	// muslReference is $NAME, ${NAME} or ${NAME:-default}, the innermost first.
	muslReference = regexp.MustCompile(`\$\{([A-Za-z0-9_]+)(?::-([^{}]*))?\}|\$([A-Za-z0-9_]+)`)
	// muslPin is <n> B  sha256 <hex> on the line that names the tarball.
	muslPin = regexp.MustCompile(`(\d+)\s*B\s+sha256\s+([0-9a-f]{64})`)
)

// muslUpstreamOf is the override example in the comment, which is where the upstream address is
// written. The address ends at the first blank or backslash: more of the example may follow it on
// the line, as the build context . does since qits-3883.
func muslUpstreamOf(arg string) *regexp.Regexp {
	return regexp.MustCompile(`--build-arg\s+` + regexp.QuoteMeta(arg) + `=(https://[^\s\\]+)`)
}

// MuslTarball is one tarball: where the store keeps it, where it came from, and what it has to
// hash to.
type MuslTarball struct {
	// Arg is the Dockerfile ARG whose value points at it — the seed build overrides this.
	Arg string
	// GroupPath is the Maven group as a path, eu/wohlben/qits/toolchain.
	GroupPath  string
	ArtifactID string
	Version    string
	FileName   string
	// Extension is the packaging, which is also the file's extension: tgz, tar.gz.
	Extension string
	// Upstream is the address the bytes are fetched from when the store has none.
	Upstream string
	SHA256   string
	Bytes    int64
}

// StorePath is the path under the store's Maven repository, which is also the ARG default's tail.
func (t MuslTarball) StorePath() string {
	return t.GroupPath + "/" + t.ArtifactID + "/" + t.Version + "/" + t.FileName
}

// GroupID is the Maven group id the deploy is made under.
func (t MuslTarball) GroupID() string {
	return strings.ReplaceAll(t.GroupPath, "/", ".")
}

// ReadMuslToolchain is every store-hosted tarball the Dockerfile declares. An ARG *_URL whose
// default does not point into the store is ignored — a dev machine's override lives in a comment,
// not in a default — and one that does but carries no pin stops the caller. origin is what to name
// in a refusal — the Dockerfile's repository and path.
func ReadMuslToolchain(dockerfile, origin string) ([]MuslTarball, error) {
	return muslRead(dockerfile, origin, true)
}

// MuslToolchainReferences is the same tarballs as references only — the argument and the store
// path, with no upstream, size or checksum — for a Dockerfile that CONSUMES the toolchain without
// being the one that pins it. qits-platform-access-monorepo's binary Dockerfile ADDs the two
// tarballs the seed holds and records no pin of its own (qits-889), so the seed copies what
// seed-toolchain downloaded and verified against qits-mirror-node-daemon's file, and asks the
// volume whether it holds them.
func MuslToolchainReferences(dockerfile, origin string) ([]MuslTarball, error) {
	return muslRead(dockerfile, origin, false)
}

func muslRead(dockerfile, origin string, pinned bool) ([]MuslTarball, error) {
	var tarballs []MuslTarball
	args := map[string]string{}
	for _, arg := range muslArg.FindAllStringSubmatch(dockerfile, -1) {
		name := arg[1]
		url := muslExpand(arg[2], args)
		if _, ok := args[name]; !ok {
			args[name] = url
		}
		root := strings.Index(url, muslMavenRoot)
		if root < 0 || !strings.HasSuffix(name, "_URL") {
			continue
		}
		segments := muslSplit(url[root+len(muslMavenRoot):])
		if len(segments) < 4 {
			return nil, fmt.Errorf("the %s default in %s is not a maven coordinate: %s", name, origin, url)
		}
		fileName := segments[len(segments)-1]
		version := segments[len(segments)-2]
		artifactID := segments[len(segments)-3]
		groupPath := strings.Join(segments[:len(segments)-3], "/")
		prefix := artifactID + "-" + version + "."
		if !strings.HasPrefix(fileName, prefix) {
			return nil, fmt.Errorf("the %s default in %s names %s, which is not %s<extension>",
				name, origin, fileName, prefix)
		}
		tarball := MuslTarball{Arg: name, GroupPath: groupPath, ArtifactID: artifactID,
			Version: version, FileName: fileName, Extension: fileName[len(prefix):]}
		if pinned {
			var err error
			if tarball.Upstream, err = muslUpstream(dockerfile, origin, name); err != nil {
				return nil, err
			}
			pin, err := muslPinLine(dockerfile, origin, name, artifactID)
			if err != nil {
				return nil, err
			}
			tarball.SHA256 = pin[2]
			tarball.Bytes, _ = strconv.ParseInt(pin[1], 10, 64)
		}
		tarballs = append(tarballs, tarball)
	}
	if len(tarballs) == 0 {
		return nil, fmt.Errorf("%s declares no ARG pointing into %s — the toolchain seed has "+
			"nothing to seed, and the builder image would fetch from wherever the ARG now points",
			origin, muslMavenRoot)
	}
	return tarballs, nil
}

// muslSplit is Java's String.split("/"): trailing empty segments dropped.
func muslSplit(path string) []string {
	segments := strings.Split(path, "/")
	for len(segments) > 0 && segments[len(segments)-1] == "" {
		segments = segments[:len(segments)-1]
	}
	return segments
}

// muslExpand is a default with the ARGs declared above it filled in, as the builder does. The
// CLI's Dockerfile writes ${TOOLCHAIN_MAVEN_ROOT}/eu/wohlben/... (qits-3883, qits-4726). An ARG
// without a value is empty: only the path below the Maven root is read here.
func muslExpand(value string, args map[string]string) string {
	result := value
	for {
		found := muslReference.FindStringSubmatchIndex(result)
		if found == nil {
			return result
		}
		var name string
		if found[2] >= 0 {
			name = result[found[2]:found[3]]
		} else {
			name = result[found[6]:found[7]]
		}
		set := args[name]
		if set == "" && found[4] >= 0 {
			set = result[found[4]:found[5]]
		}
		result = result[:found[0]] + set + result[found[1]:]
	}
}

func muslUpstream(dockerfile, origin, arg string) (string, error) {
	match := muslUpstreamOf(arg).FindStringSubmatch(dockerfile)
	if match == nil {
		return "", fmt.Errorf("%s records no upstream address for %s. It is the `--build-arg %s="+
			"https://…` in that file's own override example, and the seed needs it to fill an empty "+
			"store", origin, arg, arg)
	}
	return match[1], nil
}

// muslPinLine is the comment line that carries this artifact's size and hash. Matched by ARTIFACT
// ID rather than by file name: the comment names the upstream tarball
// (x86_64-linux-musl-native.tgz) and the store names the versioned one
// (x86_64-linux-musl-native-11.2.1.tgz), and the artifact id is the half both spell.
func muslPinLine(dockerfile, origin, arg, artifactID string) ([]string, error) {
	for _, line := range strings.Split(dockerfile, "\n") {
		if !strings.HasPrefix(line, "#") || !strings.Contains(line, artifactID) {
			continue
		}
		if pin := muslPin.FindStringSubmatch(line); pin != nil {
			return pin, nil
		}
	}
	return nil, fmt.Errorf("%s records no `<size> B sha256 <hash>` for %s (%s). The pin belongs "+
		"to that repository, and the seed refuses to upload bytes it cannot check",
		origin, artifactID, arg)
}
