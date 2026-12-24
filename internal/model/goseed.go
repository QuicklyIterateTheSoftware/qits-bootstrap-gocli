package model

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// The platform's own Go modules a Go seed image resolves, and where the seed build finds them
// (qits-3155): qits-bootstrap-cli's GoSeed. It lives in this leaf package because the estate
// derivation reads it as well as the seed.
//
// A Go service's committed Dockerfile downloads its modules through the platform: the registry's
// hosted Go modules first, then qits-mirror's cache of proxy.golang.org. During a bootstrap that
// is the live platform, or nothing. Maven seed builds solve the same problem with a file
// repository; Go has no such thing that keeps the go.sum hashes of a published module zip, so a
// seed build does not fetch the platform's modules at all. It points each of them, with a replace
// directive, at the module's source at the release its go.mod pins — a directory in the
// qits-maven-seed volume. A directory replacement is not checksummed, so nothing has to rebuild
// the zip byte for byte. Third-party modules come from proxy.golang.org, the upstream the mirror
// caches, the way third-party jars come from Maven Central in a seed build.
//
// The module path names the platform's domain (qits.<domain>/<repository>, owner ruling), and the
// boot's own domain may be another one. So a platform module is found by its shape, never by this
// run's domain: qits.<anything>/<repository>[/<dir>].

// GoVolumeDir is where the module sources sit in the qits-maven-seed volume.
const GoVolumeDir = "go"

// platformModulePath is a platform module: qits.<domain>/<repository>[/<dir>].
var platformModulePath = regexp.MustCompile(`^qits\.[A-Za-z0-9.-]+/([A-Za-z0-9._-]+)((?:/[A-Za-z0-9._-]+)*)$`)

// platformGoVersion is the Go version the platform gives a calver release: v0.YYYYMMDD.HHMMSS.
var platformGoVersion = regexp.MustCompile(`^v0\.(\d{4})(\d{4})\.(\d+)$`)

// GoModule is one platform module a seed build resolves.
type GoModule struct {
	// Path is the module path as go.mod spells it.
	Path string
	// Version is the Go version go.mod requires.
	Version string
	// Repository is the repository the module is released from.
	Repository string
	// Dir is the module's directory in that repository, empty for its root.
	Dir string
}

// Release is the release the version names: v0.20261204.81632 is 2026.1204.81632. An error for a
// version that is no platform release ("… is no platform release"), as the Java's
// Module.release() throws: no release, no tag, and nothing to pack or copy.
func (m GoModule) Release() (string, error) {
	return Calver(m.Version)
}

// Tree is the volume directory that holds the repository at that release; an error where the
// version is no release.
func (m GoModule) Tree() (string, error) {
	release, err := m.Release()
	if err != nil {
		return "", err
	}
	return GoVolumeDir + "/" + m.Repository + "@" + release, nil
}

// Seen is where a seed build sees the module, under the mounted volume mount; an error where the
// version is no release.
func (m GoModule) Seen(mount string) (string, error) {
	tree, err := m.Tree()
	if err != nil {
		return "", err
	}
	return mount + "/" + tree + m.Dir, nil
}

// GoModules is every platform module a go.mod requires, direct and indirect: a tidy go.mod lists
// every module of the build, so these are all a build resolves. A module the file requires twice
// is named once, and one it replaces with a directory of its own is not downloaded, so it is left
// out.
//
// It is an error for a platform module whose version is no platform release.
func GoModules(goMod string) ([]GoModule, error) {
	modules := requirements(goMod)
	for _, module := range modules {
		if _, err := Calver(module.Version); err != nil {
			return nil, err
		}
	}
	return modules, nil
}

var lineComment = regexp.MustCompile(`//.*`)
var whitespace = regexp.MustCompile(`\s+`)

func requirements(goMod string) []GoModule {
	var modules []GoModule
	seen := locallyReplaced(goMod)
	block := false
	for _, raw := range strings.Split(goMod, "\n") {
		line := strings.TrimSpace(lineComment.ReplaceAllString(raw, ""))
		if line == "" {
			continue
		}
		var requirement string
		switch {
		case block:
			if line == ")" {
				block = false
				continue
			}
			requirement = line
		case line == "require (":
			block = true
			continue
		case strings.HasPrefix(line, "require "):
			requirement = strings.TrimSpace(line[len("require "):])
		default:
			continue
		}
		parts := whitespace.Split(requirement, -1)
		if len(parts) < 2 {
			continue
		}
		if PlatformModule(parts[0]) && !seen[parts[0]] {
			seen[parts[0]] = true
			modules = append(modules, goModule(parts[0], parts[1]))
		}
	}
	return modules
}

// goModule is the module of a path PlatformModule has accepted.
func goModule(path, version string) GoModule {
	match := platformModulePath.FindStringSubmatch(path)
	return GoModule{Path: path, Version: version, Repository: match[1], Dir: match[2]}
}

// localReplace is [replace] <path> [<version>] => ./dir, on a line of its own or in a block.
var localReplace = regexp.MustCompile(`(?m)^\s*(?:replace\s+)?(\S+)(?:\s+v\S+)?\s+=>\s+\.{1,2}/`)

func locallyReplaced(goMod string) map[string]bool {
	paths := map[string]bool{}
	for _, match := range localReplace.FindAllStringSubmatch(goMod, -1) {
		paths[match[1]] = true
	}
	return paths
}

// GoSums is what a go.sum says one module version hashes to.
type GoSums struct {
	// Zip is the sum of its files, or empty when the file has none.
	Zip string
	// GoMod is the sum of its go.mod alone, or empty when the file has none.
	GoMod string
}

// GoPin is one module version and its sums, as GoPins lists them.
type GoPin struct {
	Module GoModule
	Sums   GoSums
}

// goSumLine is <path> <version>[/go.mod] h1:<sum>.
var goSumLine = regexp.MustCompile(`^(\S+) (v[^\s/]+)(/go\.mod)? (h1:\S+)$`)

// GoPins is every platform module version a build of one module downloads (qits-4819): what its
// go.mod requires, and what its go.sum names besides. go also reads the go.mod of versions that
// no requirement names any more, to build its module graph, and every one it reads has its line
// in go.sum. In the order they are first named; goSum is "" when there is none.
func GoPins(goMod, goSum string) []GoPin {
	var pins []GoPin
	index := map[GoModule]int{}
	for _, module := range requirements(goMod) {
		index[module] = len(pins)
		pins = append(pins, GoPin{Module: module})
	}
	if goSum == "" {
		return pins
	}
	for _, line := range strings.Split(goSum, "\n") {
		sum := goSumLine.FindStringSubmatch(strings.TrimSpace(line))
		if sum == nil || !PlatformModule(sum[1]) {
			continue
		}
		module := goModule(sum[1], sum[2])
		at, ok := index[module]
		if !ok {
			at = len(pins)
			index[module] = at
			pins = append(pins, GoPin{Module: module})
		}
		if sum[3] == "" {
			if pins[at].Sums.Zip == "" {
				pins[at].Sums.Zip = sum[4]
			}
		} else if pins[at].Sums.GoMod == "" {
			pins[at].Sums.GoMod = sum[4]
		}
	}
	return pins
}

// GoldenMastersProvider is the provider of a golden-masters module, and false for any other
// module (qits-3256). qits-<app>-golden-masters is no repository: qits-release packs it from the
// provider's golden-masters/ at the provider's release, so its source is the provider's tree at
// GoModule.Release. The model name is the platform's coordinate rule, the same one the maven
// coordinate follows (GoldenMastersApp).
func GoldenMastersProvider(module GoModule) (string, bool) {
	if module.Dir != "" {
		return "", false
	}
	return GoldenMastersApp(module.Repository)
}

// InstallScript is the shell lines that put one module's source at /repo/<tree>, from the release
// tree copied in at staged. An ordinary module is that tree. A golden-masters module is what
// qits-release publishes (GoldenMastersSource): a go.mod, one package goldenmasters that embeds
// the tree as FS, and the provider's golden-masters/. A build replaces the module with this
// directory, so it needs no zip and no checksum; a release without the directory stops the copy by
// name. An error where the version is no release.
func InstallScript(module GoModule, staged string) (string, error) {
	moduleTree, err := module.Tree()
	if err != nil {
		return "", err
	}
	tree := "/repo/" + moduleTree
	var script strings.Builder
	script.WriteString("rm -rf " + tree + "\n")
	if _, golden := GoldenMastersProvider(module); !golden {
		script.WriteString("cp -a " + staged + " " + tree + "\n")
		return script.String(), nil
	}
	script.WriteString("test -d " + staged + "/golden-masters || { echo '" + module.Path + " " +
		module.Version + ": the release of its provider has no golden-masters/' >&2; exit 1; }\n")
	script.WriteString("mkdir -p " + tree + "\n")
	script.WriteString("cp -a " + staged + "/golden-masters " + tree + "/golden-masters\n")
	script.WriteString("cat > " + tree + "/go.mod <<'QITS_GO_EOF'\n")
	script.WriteString(GoldenMastersGoMod(module.Path) + "QITS_GO_EOF\n")
	script.WriteString("cat > " + tree + "/goldenmasters.go <<'QITS_GO_EOF'\n")
	script.WriteString(GoldenMastersSource(module) + "QITS_GO_EOF\n")
	return script.String(), nil
}

// GoldenMastersGoMod is the go.mod of a golden-masters module, as qits-release writes it.
func GoldenMastersGoMod(path string) string {
	return "module " + path + "\n\ngo 1.18\n"
}

// GoldenMastersSource is the one Go file of a golden-masters module, byte for byte as
// qits-release-service writes it (contractGoSource in internal/publish/contracts.go): it is part
// of the zip the consumers' go.sum holds the sum of. SeedSiblingsTest compares the sums.
func GoldenMastersSource(module GoModule) string {
	application := strings.TrimSuffix(module.Repository, "-golden-masters")
	return "// Package goldenmasters embeds " + application +
		" golden masters (contracts) under golden-masters.\n" +
		"package goldenmasters\n\n" +
		"import \"embed\"\n\n" +
		"//go:embed all:golden-masters\n" +
		"var FS embed.FS\n"
}

// PlatformModule is whether a module path is a platform module: qits.<domain>/<repository>[/<dir>].
func PlatformModule(path string) bool {
	return platformModulePath.MatchString(path)
}

// DeclaredModuleName is the name a platform module is declared under in its release.yml — the
// path below qits.<domain>/ (qits-integrations-golib, qits-eventstream-golib/outbox).
func DeclaredModuleName(path string) string {
	if slash := strings.IndexByte(path, '/'); slash >= 0 {
		return path[slash+1:]
	}
	return path
}

// moduleLine is the name a go.mod gives its own module.
var moduleLine = regexp.MustCompile(`(?m)^module\s+"?([^\s"]+)`)

// GoPrefixes is every qits.<domain> that one go.mod spells platform modules with: in its own name
// and in its GoPins. Sorted.
func GoPrefixes(goMod, goSum string) []string {
	paths := map[string]bool{}
	if own := moduleLine.FindStringSubmatch(goMod); own != nil && PlatformModule(own[1]) {
		paths[own[1]] = true
	}
	for _, pin := range GoPins(goMod, goSum) {
		paths[pin.Module.Path] = true
	}
	prefixes := map[string]bool{}
	for path := range paths {
		prefixes[path[:strings.IndexByte(path, '/')]] = true
	}
	sorted := make([]string, 0, len(prefixes))
	for prefix := range prefixes {
		sorted = append(sorted, prefix)
	}
	sort.Strings(sorted)
	return sorted
}

// ReleaseOrSelf is Calver for a platform Go version, the value unchanged for any other.
func ReleaseOrSelf(version string) string {
	if calver, err := Calver(version); err == nil {
		return calver
	}
	return version
}

// Calver is the calver release a platform Go version names — the inverse of the owner ruling's
// mapping (2026.1204.81632 is v0.20261204.81632: month and day padded, the time not). It is an
// error for a version of another shape.
func Calver(goVersion string) (string, error) {
	match := platformGoVersion.FindStringSubmatch(goVersion)
	if match == nil {
		return "", fmt.Errorf("%s is no platform release: a platform Go module is versioned "+
			"v0.YYYYMMDD.HHMMSS, from its calver release", goVersion)
	}
	monthDay, _ := strconv.Atoi(match[2])
	return match[1] + "." + strconv.Itoa(monthDay) + "." + match[3], nil
}
