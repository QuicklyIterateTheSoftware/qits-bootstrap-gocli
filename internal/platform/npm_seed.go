package platform

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha1"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/graph"
)

// The seed's npm half: every @qits package a seed frontend pins, built from source into a volume,
// and each frontend built against those tarballs (qits-889) — qits-bootstrap-cli's NpmSeed. Its
// exported names carry the prefix Npm.
//
// A seed service image carries its real client bundle. The bundle is the service's gitlinked webui
// built with npm ci && npm run build — what each service Dockerfile's header asks for — and its
// committed lockfile names two platform hosts: @qits/* on registry.qits.<domain> and everything
// else through the npmjs cache on mirror.qits.<domain>. Phase 1 reaches neither. So:
//
//   - Every @qits package is produced here. A jslib (@qits/angular) is built at the release whose
//     version the lockfile resolves — pnpm install --frozen-lockfile && pnpm build, then npm pack
//     of the one dist/* that carries a manifest, as the platform's npm-library release does. A
//     @qits/<app>-golden-masters package is the provider's golden-masters/ at its release, laid
//     out as ContractPackager.npm lays it out. The tarballs go into the NpmVolume volume, one per
//     name@version.
//   - The lockfile is retargeted in a SCRATCH copy, never in a checkout. Each @qits entry's
//     resolved becomes the local tarball and its integrity that tarball's digest; each npmjs-cache
//     resolved becomes the same path on NpmUpstreamRegistry, where the integrity the lock already
//     holds still matches. Not npm overrides: npm refuses an override of a DIRECT dependency
//     unless package.json's own spec is changed to match (EOVERRIDE), every @qits pin here is
//     direct, and a changed spec is a lock npm ci no longer accepts. Retargeting the lock leaves
//     package.json alone even in the copy, so npm ci — and for a jslib
//     pnpm install --frozen-lockfile — still holds the build to the committed versions.
//   - The committed .npmrc keeps everything but its registries. The scope is pointed at
//     npmRefusedScopeRegistry, an address nothing answers at: a @qits package this boot did not
//     build must fail the install, not resolve from npmjs, where the scope is not ours.
//     NpmRefuseServers is the last word on what is written.

const (
	// NpmVolume holds the tarballs, one per name@version, and the built bundles under bundles/.
	NpmVolume = "qits-npm-seed"

	// NpmMount is where a container sees NpmVolume.
	NpmMount = "/qits-npm"

	// NpmNodeImage is the image every npm build of the seed runs in. Debian rather than alpine:
	// every frontend and jslib of the estate is built today on qits/build-images/ci-slot, which is
	// Debian with Node 24 (qits-build-images-oci ci-slot/Dockerfile), so the native prebuilds their
	// locks resolve are the glibc ones a release run proves. Upstream, like every phase 1 base.
	//
	// An exact version (qits-4824): Node's zlib and npm decide a tarball's bytes, and store-seed
	// sends only a tarball with the hash the locks name.
	NpmNodeImage = "node:24.24.0-bookworm-slim"

	// NpmUpstreamRegistry is where every unscoped package comes from in phase 1.
	NpmUpstreamRegistry = "https://registry.npmjs.org/"

	// npmRefusedScopeRegistry is what the @qits scope resolves against in a seed build: nothing.
	// The discard port on the loopback refuses the connection at once, so a scoped package missing
	// from the local tarballs fails the install by name instead of being looked up on npmjs.
	npmRefusedScopeRegistry = "http://127.0.0.1:9/"

	// npmLocalDir is inside a scratch tree, where its @qits tarballs are copied — relative in the
	// lock.
	npmLocalDir = ".qits-npm"
)

// npmPlatformHosts is the platform hosts no phase 1 npm configuration may name.
var npmPlatformHosts = []string{".qits."}

var (
	npmName          = regexp.MustCompile(`^@qits/[a-z0-9][a-z0-9._-]*$`)
	npmVersion       = regexp.MustCompile(`^[0-9][0-9A-Za-z.+-]*$`)
	npmGoldenMasters = regexp.MustCompile(`^@qits/([a-z0-9][a-z0-9.-]*)-golden-masters$`)
	// npmPnpmKey is a packages: key of a pnpm lock that names a @qits package: name, version.
	npmPnpmKey = regexp.MustCompile(`^ {2}'?(@qits/[^@'\s]+)@([^'(\s:]+)'?:\s*$`)
	// npmPnpmIntegrity is the integrity of such a package's resolution.
	npmPnpmIntegrity = regexp.MustCompile(`^ {4}resolution: \{(?:.*, )?integrity: ([^,}\s]+)`)
)

// NpmPkg is one @qits package at one version. Both halves are checked: they reach a shell. Make
// one with NewNpmPkg.
type NpmPkg struct {
	Name    string
	Version string
}

// NewNpmPkg is the package, and an error for a name or version of any other shape.
func NewNpmPkg(name, version string) (NpmPkg, error) {
	if !npmName.MatchString(name) || !npmVersion.MatchString(version) {
		return NpmPkg{}, fmt.Errorf("not a @qits package this boot can build: %s@%s", name, version)
	}
	return NpmPkg{Name: name, Version: version}, nil
}

// ID is @qits/angular@2026.1020.213938.
func (p NpmPkg) ID() string { return p.Name + "@" + p.Version }

// File is the tarball's file name — npm pack's own: qits-angular-2026.1020.213938.tgz.
func (p NpmPkg) File() string {
	return strings.ReplaceAll(p.Name[1:], "/", "-") + "-" + p.Version + ".tgz"
}

// npmSortPkgs sorts packages by ID, the Java record's compareTo.
func npmSortPkgs(pkgs []NpmPkg) []NpmPkg {
	sorted := append([]NpmPkg(nil), pkgs...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID() < sorted[j].ID() })
	return sorted
}

// NpmKind is how a package is produced.
type NpmKind int

const (
	// NpmJslib is built from its release with pnpm.
	NpmJslib NpmKind = iota
	// NpmGoldenMastersKind is packed from its provider's golden-masters/.
	NpmGoldenMastersKind
)

// NpmProducer is the model name of the repository whose release a package is built from, or
// false for a @qits name this boot does not know how to make. A jslib's is the replay whose
// release.yml declares it (Estate.Producers); a golden-masters package's is the provider's, by the
// platform's coordinate rule (CiContracts.coordinate: the application with one qits- removed, then
// -golden-masters) — the same model name the maven coordinate qits-<app>-golden-masters names.
func NpmProducer(name string, e *estate.Estate) (string, bool) {
	if jslib, ok := e.Producers(graph.NPM)[name]; ok {
		return jslib, true
	}
	if golden := npmGoldenMasters.FindStringSubmatch(name); golden != nil {
		for _, repo := range e.SourceRepos() {
			if repo == golden[1] {
				return golden[1], true
			}
		}
	}
	return "", false
}

// NpmJslibs is the jslibs a release publishes, by package name, sorted.
func NpmJslibs(e *estate.Estate) []string {
	var names []string
	for name := range e.Producers(graph.NPM) {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// NpmKindOf is the kind: a golden-masters package says so in its name; every other @qits package
// is a jslib.
func NpmKindOf(name string) NpmKind {
	if npmGoldenMasters.MatchString(name) {
		return NpmGoldenMastersKind
	}
	return NpmJslib
}

// NpmPackageLockPins is every @qits package a package-lock.json installs, at any depth: what npm
// ci would fetch from the scope's registry, each once, in the lock's order. A lockfile older than
// v2 has no packages map and is refused — npm ci on npm 7+ reads nothing else.
func NpmPackageLockPins(lock, origin string) ([]NpmPkg, error) {
	pins, err := NpmPackageLockIntegrities(lock, origin)
	if err != nil {
		return nil, err
	}
	pkgs := make([]NpmPkg, len(pins))
	for i, pin := range pins {
		pkgs[i] = pin.Pkg
	}
	return pkgs, nil
}

// NpmPin is one package of a lock and the integrity the lock names, or empty without one.
type NpmPin struct {
	Pkg       NpmPkg
	Integrity string
}

// NpmPackageLockIntegrities is the same packages, each with the integrity the lock names, or
// empty without one. A package the lock installs at two depths is named once, with the integrity
// of its last entry.
func NpmPackageLockIntegrities(lock, origin string) ([]NpmPin, error) {
	root := npmSeedParseJSON(lock)
	if !root.path("packages").isObject() {
		return nil, fmt.Errorf("%s has no `packages` map (lockfileVersion %s), so this boot "+
			"cannot read what it installs", origin, root.path("lockfileVersion").asText("?"))
	}
	var pins []NpmPin
	index := map[NpmPkg]int{}
	packages := root.path("packages")
	for _, key := range packages.properties() {
		entry := packages.path(key)
		name := npmInstalledName(key)
		if !strings.HasPrefix(name, "@qits/") || entry.path("link").asBoolean() {
			continue
		}
		pkg, err := NewNpmPkg(name, entry.path("version").asText(""))
		if err != nil {
			return nil, err
		}
		integrity := entry.path("integrity").asText("")
		if at, ok := index[pkg]; ok {
			pins[at].Integrity = integrity
			continue
		}
		index[pkg] = len(pins)
		pins = append(pins, NpmPin{pkg, integrity})
	}
	return pins, nil
}

// npmInstalledName is node_modules/a/node_modules/@qits/b → @qits/b.
func npmInstalledName(key string) string {
	at := strings.LastIndex(key, "node_modules/")
	if at < 0 {
		return key
	}
	return key[at+len("node_modules/"):]
}

// NpmPnpmLockPins is every @qits package a pnpm-lock.yaml installs — its packages: keys.
func NpmPnpmLockPins(lock string) ([]NpmPkg, error) {
	pins, err := NpmPnpmLockIntegrities(lock)
	if err != nil {
		return nil, err
	}
	var pkgs []NpmPkg
	for _, pin := range pins {
		pkgs = append(pkgs, pin.Pkg)
	}
	return pkgs, nil
}

// NpmPnpmLockIntegrities is the same packages, each with the integrity the lock names, or empty
// without one.
func NpmPnpmLockIntegrities(lock string) ([]NpmPin, error) {
	var pins []NpmPin
	index := map[NpmPkg]int{}
	section, at := "", -1 // at is the package whose lines these are
	for _, line := range strings.Split(lock, "\n") {
		if line != "" && !npmIsJavaWhitespace(line[0]) && strings.Contains(line, ":") {
			section, at = line[:strings.IndexByte(line, ':')], -1
			continue
		}
		if section != "packages" {
			continue
		}
		if key := npmPnpmKey.FindStringSubmatch(line); key != nil {
			pkg, err := NewNpmPkg(key[1], key[2])
			if err != nil {
				return nil, err
			}
			known := false
			if at, known = index[pkg]; !known {
				at = len(pins)
				index[pkg] = at
				pins = append(pins, NpmPin{Pkg: pkg})
			}
		} else if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") {
			at = -1 // another package's key
		} else if found := npmPnpmIntegrity.FindStringSubmatch(line); found != nil && at >= 0 {
			pins[at].Integrity = found[1]
		}
	}
	return pins, nil
}

// npmIsJavaWhitespace is Character.isWhitespace for the one byte a line starts with.
func npmIsJavaWhitespace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v' ||
		(c >= 0x1c && c <= 0x1f)
}

// NpmBuildOrder is the order the packages are built in: golden masters first — they depend on
// nothing — then each jslib after every @qits package its own lock installs. A cycle cannot be
// built from source at all, and says which packages it runs through.
//
// needs is what each package's own lock installs; golden masters map to nothing.
func NpmBuildOrder(needs map[NpmPkg][]NpmPkg) ([]NpmPkg, error) {
	keys := make([]NpmPkg, 0, len(needs))
	for pkg := range needs {
		keys = append(keys, pkg)
	}
	keys = npmSortPkgs(keys)
	var order []NpmPkg
	for _, pkg := range keys {
		if NpmKindOf(pkg.Name) == NpmGoldenMastersKind {
			order = append(order, pkg)
		}
	}
	var visiting []NpmPkg
	for _, pkg := range keys {
		var err error
		if order, visiting, err = npmVisit(pkg, needs, order, visiting); err != nil {
			return nil, err
		}
	}
	return order, nil
}

func npmVisit(pkg NpmPkg, needs map[NpmPkg][]NpmPkg, order, visiting []NpmPkg) ([]NpmPkg, []NpmPkg, error) {
	for _, done := range order {
		if done == pkg {
			return order, visiting, nil
		}
	}
	for _, open := range visiting {
		if open == pkg {
			ids := make([]string, len(visiting))
			for i, v := range visiting {
				ids[i] = v.ID()
			}
			return nil, nil, fmt.Errorf("the @qits packages pin each other in a circle (%s -> %s), "+
				"so none of them can be built from source first", strings.Join(ids, " -> "), pkg.ID())
		}
	}
	visiting = append(visiting, pkg)
	for _, dependency := range npmSortPkgs(needs[pkg]) {
		var err error
		if order, visiting, err = npmVisit(dependency, needs, order, visiting); err != nil {
			return nil, nil, err
		}
	}
	for i, open := range visiting {
		if open == pkg {
			visiting = append(visiting[:i:i], visiting[i+1:]...)
			break
		}
	}
	return append(order, pkg), visiting, nil
}

var npmRegistryLine = regexp.MustCompile(`^(@[^:=\s]+:)?registry\s*=.*$`)

// NpmScratchNpmrc is the .npmrc a scratch build runs with: the committed one without its
// comments, registries and credentials, then the two lines of phase 1. Whatever else a repository
// set (a peer-deps mode, an engine check) stays, because the lock was written under it. committed
// is "" for a repository with no .npmrc of its own.
func NpmScratchNpmrc(committed string) string {
	var out strings.Builder
	if committed != "" {
		for _, line := range strings.Split(committed, "\n") {
			entry := strings.TrimSpace(line)
			if entry == "" || strings.HasPrefix(entry, "#") || strings.HasPrefix(entry, ";") ||
				npmRegistryLine.MatchString(entry) || strings.HasPrefix(entry, "//") ||
				strings.Contains(entry, "_auth") {
				continue
			}
			out.WriteString(entry + "\n")
		}
	}
	out.WriteString("registry=" + NpmUpstreamRegistry + "\n")
	out.WriteString("@qits:registry=" + npmRefusedScopeRegistry + "\n")
	return out.String()
}

// NpmRefuseServers is the last word on a phase 1 npm configuration, SeedDockerfile.refuseServers'
// twin: no line of it names a platform host. A build that may not reach the platform must not be
// handed an address of it to try. It returns the configuration unchanged.
func NpmRefuseServers(npmrc, origin string) (string, error) {
	for _, line := range strings.Split(npmrc, "\n") {
		for _, host := range npmPlatformHosts {
			if strings.Contains(line, host) {
				return "", fmt.Errorf("the npm configuration for %s still names a platform host "+
					"(`%s`). Phase 1 builds from the %s tarballs and %s only; teach "+
					"NpmSeed.scratchNpmrc about this line", origin, strings.TrimSpace(line),
					NpmVolume, NpmUpstreamRegistry)
			}
		}
	}
	return npmrc, nil
}

// NpmGoldenMastersManifest is ContractPackager.npm's manifest: name, version, description,
// UNLICENSED, and files: ["golden-masters/"] — in Jackson's default pretty print, as the Java
// writes it.
func NpmGoldenMastersManifest(pkg NpmPkg, application string) string {
	var out bytes.Buffer
	field := func(key, value string, last bool) {
		out.WriteString("  ")
		npmSeedWriteJSONString(&out, key)
		out.WriteString(" : ")
		npmSeedWriteJSONString(&out, value)
		if !last {
			out.WriteByte(',')
		}
		out.WriteByte('\n')
	}
	out.WriteString("{\n")
	field("name", pkg.Name, false)
	field("version", pkg.Version, false)
	field("description", application+" golden masters (contracts)", false)
	field("license", "UNLICENSED", false)
	out.WriteString(`  "files" : [ "golden-masters/" ]` + "\n}")
	return out.String()
}

// NpmArchive is where one package's source archive is copied into the package container — under
// /tmp, because docker cp creates no missing parent directory.
func NpmArchive(pkg NpmPkg) string {
	return "/tmp/" + strings.TrimSuffix(pkg.File(), ".tgz") + ".tar"
}

// NpmBuild is one package to build: what it is, the @qits packages its own lock installs (built
// before it), its scratch .npmrc, and for golden masters the manifest.
type NpmBuild struct {
	Pkg      NpmPkg
	Needs    []NpmPkg
	Npmrc    string
	Manifest string
}

// npmLocalMap is {"<id>": ".qits-npm/<file>"} — what the lock rewrites read. JSON,
// single-quotable.
func npmLocalMap(pins []NpmPkg) string {
	object := npmSeedJSONObject()
	for _, pkg := range npmSortPkgs(pins) {
		object.put(pkg.ID(), npmSeedJSONString(npmLocalDir+"/"+pkg.File()))
	}
	return object.String()
}

// npmEnvironment is the environment every npm build here runs under: non-interactive, no
// telemetry, no nagging.
const npmEnvironment = "export CI=true NG_CLI_ANALYTICS=false npm_config_update_notifier=false \\\n" +
	"  npm_config_fund=false npm_config_audit=false\n"

// npmWrite is a heredoc that writes one file, with nothing expanded inside it.
func npmWrite(path, content string) (string, error) {
	if strings.Contains(content, "\nQITS_EOF\n") {
		return "", errors.New(path + " holds the heredoc delimiter")
	}
	newline := "\n"
	if strings.HasSuffix(content, "\n") {
		newline = ""
	}
	return "cat > " + path + " <<'QITS_EOF'\n" + content + newline + "QITS_EOF\n", nil
}

// npmCopyLocal is the @qits tarballs a scratch tree installs, copied in beside its lock.
func npmCopyLocal(pins []NpmPkg) string {
	var script strings.Builder
	script.WriteString("mkdir -p " + npmLocalDir + "\n")
	for _, pin := range npmSortPkgs(pins) {
		script.WriteString("cp " + NpmMount + "/" + pin.File() + " " + npmLocalDir + "/\n")
	}
	return script.String()
}

// NpmPackagesScript is the package container's script: one block per package, in NpmBuildOrder,
// each writing its tarball into NpmVolume under a temporary name first and then renaming it, so a
// build that dies leaves nothing a rerun would take for finished.
func NpmPackagesScript(builds []NpmBuild) (string, error) {
	var script strings.Builder
	rewrite, err := npmWrite("/tmp/pnpm-lock-rewrite.mjs", NpmPnpmLockRewrite)
	if err != nil {
		return "", err
	}
	script.WriteString("set -eu\n" + npmEnvironment + rewrite)
	for _, build := range builds {
		pkg := build.Pkg
		script.WriteString("echo '== " + pkg.ID() + "'\n")
		script.WriteString("rm -rf /build /tmp/packed && mkdir -p /build /tmp/packed\n")
		if NpmKindOf(pkg.Name) == NpmGoldenMastersKind {
			manifest, err := npmWrite("/build/package/package.json", build.Manifest)
			if err != nil {
				return "", err
			}
			script.WriteString("mkdir -p /build/package && tar -xf " + NpmArchive(pkg) +
				" -C /build/package\n")
			script.WriteString("test -d /build/package/golden-masters || { echo '" + pkg.ID() +
				": the release has no golden-masters/' >&2; exit 1; }\n")
			script.WriteString(manifest)
			// ContractPackager's entries: package/package.json and the files of the tree under
			// package/golden-masters/, no directory entries.
			script.WriteString("(cd /build && find package -type f | LC_ALL=C sort > /tmp/files" +
				" && tar --owner=0 --group=0 --numeric-owner -czf /tmp/packed/" + pkg.File() +
				" -T /tmp/files)\n")
		} else {
			npmrc, err := npmWrite(".npmrc", build.Npmrc)
			if err != nil {
				return "", err
			}
			script.WriteString("tar -xf " + NpmArchive(pkg) + " -C /build\n")
			script.WriteString("cd /build\n")
			script.WriteString(npmrc)
			script.WriteString(npmCopyLocal(build.Needs))
			script.WriteString("node /tmp/pnpm-lock-rewrite.mjs pnpm-lock.yaml '" +
				npmLocalMap(build.Needs) + "'\n")
			// The version the repository's packageManager field pins, from npmjs.
			script.WriteString("pm=$(node -p \"require('./package.json').packageManager || ''\")\n")
			script.WriteString("case \"$pm\" in pnpm@*) ;; *) echo '" + pkg.ID() +
				": package.json names no pnpm in packageManager' >&2; exit 1;; esac\n")
			script.WriteString("pm=${pm#pnpm@}; pm=${pm%%+*}\n")
			script.WriteString("[ \"$(pnpm --version 2>/dev/null || true)\" = \"$pm\" ]" +
				" || npm install -g \"pnpm@$pm\" --registry=" + NpmUpstreamRegistry + "\n")
			script.WriteString("pnpm install --frozen-lockfile --store-dir /tmp/pnpm-store\n")
			script.WriteString("pnpm build\n")
			// The npm-library release's rule: exactly one dist/* carries a manifest, and it says
			// the name and the version the tag is.
			script.WriteString("manifests=$(find dist -mindepth 2 -maxdepth 2 -name package.json)\n")
			script.WriteString("[ \"$(printf '%s\\n' \"$manifests\" | grep -c .)\" = 1 ] || { echo '" +
				pkg.ID() + ": expected exactly one dist/*/package.json, found:'" +
				" $manifests >&2; exit 1; }\n")
			script.WriteString("dist=${manifests%/package.json}\n")
			script.WriteString("built=$(node -p \"const m = require('./' + process.argv[1] +" +
				" '/package.json'); m.name + '@' + m.version\" \"$dist\")\n")
			script.WriteString("[ \"$built\" = '" + pkg.ID() + "' ] || { echo \"" + pkg.ID() +
				": the release built $built\" >&2; exit 1; }\n")
			script.WriteString("(cd \"$dist\" && npm pack --ignore-scripts --pack-destination" +
				" /tmp/packed)\n")
			script.WriteString("test -f /tmp/packed/" + pkg.File() + "\n")
			script.WriteString("cd /\n")
		}
		script.WriteString("mv /tmp/packed/" + pkg.File() + " " + NpmMount + "/" + pkg.File() +
			".part && mv " + NpmMount + "/" + pkg.File() + ".part " + NpmMount + "/" +
			pkg.File() + "\n")
	}
	return script.String(), nil
}

const (
	// NpmFrontendArchive is where a frontend's committed tree is copied into its build container.
	NpmFrontendArchive = "/tmp/webui.tar"

	// NpmFrontendOut is where the built bundle waits in the container to be copied out.
	NpmFrontendOut = "/out"
)

// NpmBundle is a bundle already built for one webui commit — the inputs are all pinned, so it is
// reused.
func NpmBundle(key string) string {
	return NpmMount + "/bundles/" + key + ".tgz"
}

// NpmFrontendScript is a frontend container's script: unpack the committed tree, put the phase 1
// .npmrc and the local @qits tarballs in, retarget the lock, npm ci, npm run build, and leave
// <dist> in NpmFrontendOut. A bundle built for the same webui commit before is unpacked instead,
// because every input of it is pinned: the commit, the tarballs built from release tags, and the
// npmjs tarballs the lock's integrity holds to.
//
// key is the webui commit's cache key, dist the bundle's path inside the webui,
// dist/<project>/browser, and pins the @qits packages its lock installs.
func NpmFrontendScript(key, dist string, pins []NpmPkg, npmrc string) (string, error) {
	cached := NpmBundle(key)
	writeNpmrc, err := npmWrite(".npmrc", npmrc)
	if err != nil {
		return "", err
	}
	writeRewrite, err := npmWrite("/tmp/lock-rewrite.mjs", NpmLockRewrite)
	if err != nil {
		return "", err
	}
	return "set -eu\n" + npmEnvironment +
		"mkdir -p /work " + NpmFrontendOut + " && tar -xf " + NpmFrontendArchive +
		" -C /work && cd /work\n" +
		"if [ -f " + cached + " ]; then\n" +
		"  echo 'the bundle of " + key + " is already built'\n" +
		"  tar -xzf " + cached + " -C " + NpmFrontendOut + "\n" +
		"  exit 0\n" +
		"fi\n" +
		"test -f package.json && test -f package-lock.json || { echo 'the webui has no" +
		" package.json and package-lock.json to build from' >&2; exit 1; }\n" +
		"node -e \"process.exit((require('./package.json').scripts || {}).build ? 0 : 1)\"" +
		" || { echo 'package.json has no build script' >&2; exit 1; }\n" +
		writeNpmrc +
		npmCopyLocal(pins) +
		writeRewrite +
		"node /tmp/lock-rewrite.mjs package-lock.json '" + npmLocalMap(pins) + "'\n" +
		"npm ci\n" +
		"npm run build\n" +
		"test -f " + dist + "/index.html || { echo 'the build wrote no " + dist +
		"/index.html, which is where the service Dockerfile reads the bundle' >&2;" +
		" exit 1; }\n" +
		"mkdir -p " + NpmMount + "/bundles\n" +
		"tar -czf " + cached + ".part -C " + dist + " . && mv " + cached + ".part " +
		cached + "\n" +
		"cp -a " + dist + "/. " + NpmFrontendOut + "/\n", nil
}

// NpmLockRewrite is package-lock.json, retargeted. Every @qits entry resolves to its local
// tarball with that tarball's digest; every npmjs-cache entry to the same path on npmjs, whose
// bytes the lock's integrity already names. Anything else naming a platform host stops the build
// with the entry named, and so does a @qits pin with no local tarball. v2's legacy dependencies
// mirror is dropped: npm 7+ reads packages.
const NpmLockRewrite = `import { readFileSync, writeFileSync } from 'node:fs';
import { createHash } from 'node:crypto';
const [file, mapJson] = process.argv.slice(2);
const local = JSON.parse(mapJson);
const fail = (message) => { console.error(file + ': ' + message); process.exit(1); };
const digest = (path) => 'sha512-' + createHash('sha512').update(readFileSync(path)).digest('base64');
const lock = JSON.parse(readFileSync(file, 'utf8'));
if (!(lock.lockfileVersion >= 2) || typeof lock.packages !== 'object') {
  fail('lockfileVersion ' + lock.lockfileVersion + ' has no packages map for npm ci to read');
}
delete lock.dependencies;
const upstream = /^https?:\/\/mirror\.qits\.[^/]+\/npm\/npmjs\//;
const platform = /\.qits\./;
for (const [key, entry] of Object.entries(lock.packages)) {
  if (key === '' || entry.link) continue;
  const name = key.slice(key.lastIndexOf('node_modules/') + 'node_modules/'.length);
  if (name.startsWith('@qits/')) {
    const tarball = local[name + '@' + entry.version];
    if (!tarball) fail(key + ' pins ' + name + '@' + entry.version + ', which this boot did not build');
    entry.resolved = 'file:' + tarball;
    entry.integrity = digest(tarball);
    continue;
  }
  if (typeof entry.resolved === 'string' && platform.test(entry.resolved)) {
    const retargeted = entry.resolved.replace(upstream, 'https://registry.npmjs.org/');
    if (retargeted === entry.resolved) fail(key + ' resolves from ' + entry.resolved + ', which is no npmjs cache path');
    entry.resolved = retargeted;
  }
}
for (const [key, entry] of Object.entries(lock.packages)) {
  if (typeof entry.resolved === 'string' && platform.test(entry.resolved)) {
    fail(key + ' still resolves from ' + entry.resolved);
  }
}
writeFileSync(file, JSON.stringify(lock, null, 2) + '\n');
`

// NpmPnpmLockRewrite is pnpm-lock.yaml, retargeted, line by line because the container has no
// YAML library and the lock's shape is pnpm's own: under packages:, each @qits key's
// resolution: {integrity: …} line becomes the local tarball — pnpm fetches a tarball: file:
// resolution from disk, relative to the lock — with its digest. The importers' specifiers are
// untouched, so --frozen-lockfile still holds. An entry that is not in that shape, a pin with no
// tarball, or a platform host anywhere in the result stops the build.
const NpmPnpmLockRewrite = `import { readFileSync, writeFileSync } from 'node:fs';
import { createHash } from 'node:crypto';
const [file, mapJson] = process.argv.slice(2);
const local = JSON.parse(mapJson);
const fail = (message) => { console.error(file + ': ' + message); process.exit(1); };
const digest = (path) => 'sha512-' + createHash('sha512').update(readFileSync(path)).digest('base64');
const lines = readFileSync(file, 'utf8').split('\n');
const key = /^  '?(@qits\/[^@'\s]+)@([^'(\s:]+)'?:\s*$/;
const resolution = /^    resolution: \{integrity: [^,}]+\}\s*$/;
let section = '';
for (let i = 0; i < lines.length; i++) {
  const top = /^([^\s][^:]*):/.exec(lines[i]);
  if (top) { section = top[1]; continue; }
  const match = section === 'packages' ? key.exec(lines[i]) : null;
  if (!match) continue;
  const id = match[1] + '@' + match[2];
  const tarball = local[id];
  if (!tarball) fail(id + ' is installed, and this boot did not build it');
  if (!resolution.test(lines[i + 1] || '')) fail(id + ' has no plain integrity resolution: ' + lines[i + 1]);
  lines[i + 1] = '    resolution: {integrity: ' + digest(tarball) + ', tarball: file:' + tarball + '}';
}
const out = lines.join('\n');
if (/\.qits\./.test(out)) fail('still names a platform host');
writeFileSync(file, out);
`

// NpmIntegrity is npm's integrity of a tarball.
func NpmIntegrity(tarball []byte) string {
	sum := sha512.Sum512(tarball)
	return "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
}

// npmDistTag is the tag the seed's own uploads get. The store moves latest forward only and
// refuses a publish that would move it back; and it reads a publish without a tag as latest. So
// the seed names another, and latest is the release train's alone.
const npmDistTag = "bootstrap"

// NpmStorePath is the store's path of a version's tarball: @qits/angular/-/angular-<version>.tgz.
func NpmStorePath(pkg NpmPkg) string {
	return pkg.Name + "/-/" + strings.TrimPrefix(pkg.Name, "@qits/") + "-" + pkg.Version + ".tgz"
}

// NpmPublishDocument is the document npm publish sends, as qits-release writes it
// (internal/publish), with the integrity too: the store checks the bytes against it. It is an
// error when the tarball is not that package.
func NpmPublishDocument(pkg NpmPkg, tarball []byte) ([]byte, error) {
	packed, err := npmPackedManifest(pkg, tarball)
	if err != nil {
		return nil, err
	}
	manifest := npmSeedParseJSON(packed)
	if !manifest.isObject() || manifest.path("name").asText("") != pkg.Name ||
		manifest.path("version").asText("") != pkg.Version {
		return nil, errors.New(pkg.ID() + ": its tarball holds another package")
	}
	manifest.put("_id", npmSeedJSONString(pkg.ID()))
	sha := sha1.Sum(tarball)
	dist := npmSeedJSONObject()
	dist.put("shasum", npmSeedJSONString(hex.EncodeToString(sha[:])))
	dist.put("integrity", npmSeedJSONString(NpmIntegrity(tarball)))
	manifest.put("dist", dist)

	document := npmSeedJSONObject()
	document.put("_id", npmSeedJSONString(pkg.Name))
	document.put("name", npmSeedJSONString(pkg.Name))
	tags := npmSeedJSONObject()
	tags.put(npmDistTag, npmSeedJSONString(pkg.Version))
	document.put("dist-tags", tags)
	versions := npmSeedJSONObject()
	versions.put(pkg.Version, manifest)
	document.put("versions", versions)
	attachment := npmSeedJSONObject()
	attachment.put("content_type", npmSeedJSONString("application/octet-stream"))
	attachment.put("data", npmSeedJSONString(base64.StdEncoding.EncodeToString(tarball)))
	attachment.put("length", &npmSeedJSON{kind: 'n', text: strconv.Itoa(len(tarball))})
	attachments := npmSeedJSONObject()
	attachments.put(pkg.Name+"-"+pkg.Version+".tgz", attachment)
	document.put("_attachments", attachments)
	return []byte(document.String()), nil
}

// npmPackedManifest is package/package.json out of a tarball.
func npmPackedManifest(pkg NpmPkg, tarball []byte) (string, error) {
	unzipped, err := gzip.NewReader(bytes.NewReader(tarball))
	if err != nil {
		return "", fmt.Errorf("%s: its tarball cannot be read: %v", pkg.ID(), err)
	}
	entries := tar.NewReader(unzipped)
	for {
		header, err := entries.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("%s: its tarball cannot be read: %v", pkg.ID(), err)
		}
		if header.Name == "package/package.json" {
			content, err := io.ReadAll(entries)
			if err != nil {
				return "", fmt.Errorf("%s: its tarball cannot be read: %v", pkg.ID(), err)
			}
			return string(content), nil
		}
	}
	return "", errors.New(pkg.ID() + ": its tarball has no package/package.json")
}

// NpmProbeCommand is ONE throwaway container that answers which tarballs the volume holds: a test
// -f each, the held ones echoed. It is the argv Docker.argv makes of HostRunSpec.removed(
// NpmNodeImage).volume(NpmVolume:NpmMount:ro).entrypoint(sh).args(-c, script).
func NpmProbeCommand(files []string) []string {
	var script strings.Builder
	for _, file := range files {
		script.WriteString("[ -f '" + NpmMount + "/" + file + "' ] && echo '" + file + "'\n")
	}
	script.WriteString("exit 0\n")
	return []string{"docker", "run", "--rm", "-v", NpmVolume + ":" + NpmMount + ":ro",
		"--entrypoint", "sh", NpmNodeImage, "-c", script.String()}
}
