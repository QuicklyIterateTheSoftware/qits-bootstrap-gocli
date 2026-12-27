package platform

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// The seed's npm half (qits-889): which @qits packages a seed client pins, where each is built
// from, in which order, and the scripts that build them and the clients — with nothing of them
// reaching a platform host.

func npmSeedPkg(t *testing.T, name, version string) NpmPkg {
	t.Helper()
	pkg, err := NewNpmPkg(name, version)
	if err != nil {
		t.Fatal(err)
	}
	return pkg
}

var (
	npmSeedAngular = NpmPkg{"@qits/angular", "2026.1020.200308"}
	npmSeedUI      = NpmPkg{"@qits/ui-components", "2026.1021.185351"}
	npmSeedCiGM    = NpmPkg{"@qits/ci-golden-masters", "2026.1026.163551"}
	npmSeedEdgeGM  = NpmPkg{"@qits/edge-golden-masters", "2026.1010.182320"}
)

// npmSeedPackageLock is a frontend lock's shape, trimmed: the platform's two hosts in every
// resolved.
const npmSeedPackageLock = `{
  "name": "qits-spa-ci",
  "lockfileVersion": 3,
  "packages": {
    "": {"name": "qits-spa-ci", "dependencies": {"@qits/ui-components": "^2026.1021.185351"}},
    "node_modules/@qits/ui-components": {
      "version": "2026.1021.185351",
      "resolved": "https://registry.qits.wohlben.eu/artifacts/npm/npm/@qits/ui-components/-/ui-components-2026.1021.185351.tgz",
      "integrity": "sha512-svx6"
    },
    "node_modules/@qits/ci-golden-masters": {
      "version": "2026.1026.163551",
      "resolved": "https://registry.qits.wohlben.eu/artifacts/npm/npm/@qits/ci-golden-masters/-/ci-golden-masters-2026.1026.163551.tgz"
    },
    "node_modules/vitest/node_modules/@qits/edge-golden-masters": {
      "version": "2026.1010.182320"
    },
    "node_modules/@qits/linked": {"version": "0.0.0", "link": true},
    "node_modules/tslib": {
      "version": "2.8.1",
      "resolved": "https://mirror.qits.wohlben.eu/npm/npmjs/tslib/-/tslib-2.8.1.tgz"
    }
  }
}
`

// npmSeedPnpmLock is a jslib lock's shape: importers, packages and snapshots all name the package.
const npmSeedPnpmLock = `lockfileVersion: '9.0'

importers:

  .:
    devDependencies:
      '@qits/angular':
        specifier: 2026.1020.200308
        version: 2026.1020.200308(@angular/common@21.2.19)
      '@qits/ci-golden-masters':
        specifier: 2026.1018.180637
        version: 2026.1018.180637

packages:

  '@angular/core@21.2.19':
    resolution: {integrity: sha512-aaa}

  '@qits/angular@2026.1020.200308':
    resolution: {integrity: sha512-ja1h}
    hasBin: true

  '@qits/ci-golden-masters@2026.1018.180637':
    resolution: {integrity: sha512-8MT+}

snapshots:

  '@qits/angular@2026.1020.200308(@angular/common@21.2.19)':
    dependencies:
      tslib: 2.8.1

  '@qits/projects-golden-masters@2026.1019.190811': {}
`

func npmSeedContains(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("does not contain %q", part)
		}
	}
}

func npmSeedLacks(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if strings.Contains(text, part) {
			t.Errorf("contains %q", part)
		}
	}
}

func npmSeedSameSet(t *testing.T, got, want []NpmPkg) {
	t.Helper()
	if !reflect.DeepEqual(npmSortPkgs(got), npmSortPkgs(want)) {
		t.Errorf("got %v, want %v in any order", got, want)
	}
}

func TestNpmSeedAPackageIsNamedAndFiledAsNpmPackItOnlyInTheQitsScope(t *testing.T) {
	ui := npmSeedPkg(t, "@qits/ui-components", "2026.1021.185351")
	if ui.ID() != "@qits/ui-components@2026.1021.185351" {
		t.Error(ui.ID())
	}
	if ui.File() != "qits-ui-components-2026.1021.185351.tgz" {
		t.Error(ui.File())
	}
	if NpmArchive(ui) != "/tmp/qits-ui-components-2026.1021.185351.tar" {
		t.Error(NpmArchive(ui))
	}
	// Both halves reach a shell, so a name or version of any other shape is refused outright.
	if _, err := NewNpmPkg("left-pad", "1.0.0"); err == nil {
		t.Error("left-pad is accepted")
	}
	if _, err := NewNpmPkg("@qits/x", "1.0.0'; rm -rf /"); err == nil {
		t.Error("a shell injection is accepted")
	}
}

// Each package is built from the repository whose release publishes it: a jslib from its release
// publisher, a golden-masters package from the provider the coordinate rule names — the same model
// name the maven qits-<app>-golden-masters names.
func TestNpmSeedEachPackageIsBuiltFromTheRepositoryThatPublishesIt(t *testing.T) {
	e := pinnedVersionsEstate(t)
	for _, c := range []struct{ name, producer string }{
		{"@qits/ui-components", ""},
		{"@qits/angular", "integrations-angular"},
		{"@qits/idp-golden-masters", "idp"},
		{"@qits/system-golden-masters", "system"},
		// Nothing this boot clones publishes these.
		{"@qits/nowhere-golden-masters", ""},
		// qits-ci is retired and the wrapper no longer declares it (qits-3382).
		{"@qits/ci-golden-masters", ""},
		{"@qits/something", ""},
	} {
		producer, ok := NpmProducer(c.name, e)
		if producer != c.producer || ok != (c.producer != "") {
			t.Errorf("producer(%s) = %q %v, want %q", c.name, producer, ok, c.producer)
		}
	}
	if NpmKindOf("@qits/angular") != NpmJslib || NpmKindOf("@qits/ci-golden-masters") != NpmGoldenMastersKind {
		t.Error("kinds")
	}
	if got := NpmJslibs(e); !reflect.DeepEqual(got, []string{"@qits/angular"}) {
		t.Errorf("jslibs %v", got)
	}
}

// Every @qits entry npm ci installs, at any depth; links install nothing.
func TestNpmSeedAPackageLockPinsEveryScopedEntryAtAnyDepth(t *testing.T) {
	pins, err := NpmPackageLockPins(npmSeedPackageLock, "qits-ci-service/service/src/main/webui")
	if err != nil {
		t.Fatal(err)
	}
	npmSeedSameSet(t, pins, []NpmPkg{npmSeedUI, npmSeedCiGM, npmSeedEdgeGM})
	integrities, _ := NpmPackageLockIntegrities(npmSeedPackageLock, "x")
	if integrities[0].Integrity != "sha512-svx6" || integrities[1].Integrity != "" {
		t.Errorf("integrities %v", integrities)
	}
	// npm ci on npm 7+ reads the packages map and nothing else.
	_, err = NpmPackageLockPins(`{"lockfileVersion": 1, "dependencies": {}}`, "old/package-lock.json")
	if err == nil {
		t.Fatal("a v1 lock is read")
	}
	npmSeedContains(t, err.Error(), "old/package-lock.json", "lockfileVersion 1")
}

// The packages: keys are what a pnpm lock installs; snapshots repeat them with peers.
func TestNpmSeedAPnpmLockPinsItsPackagesKeys(t *testing.T) {
	pins, err := NpmPnpmLockPins(npmSeedPnpmLock)
	if err != nil {
		t.Fatal(err)
	}
	npmSeedSameSet(t, pins, []NpmPkg{npmSeedAngular, {"@qits/ci-golden-masters", "2026.1018.180637"}})
	integrities, err := NpmPnpmLockIntegrities(npmSeedPnpmLock)
	if err != nil || len(integrities) != 2 || integrities[0].Integrity != "sha512-ja1h" || integrities[1].Integrity != "sha512-8MT+" {
		t.Errorf("integrities %v %v", integrities, err)
	}
}

// Golden masters first, then each jslib after what its own lock installs: ui-components builds
// against @qits/angular, which therefore has to be in the volume first.
func TestNpmSeedTheBuildOrderPutsWhatAPackageInstallsBeforeIt(t *testing.T) {
	needs := map[NpmPkg][]NpmPkg{
		npmSeedUI:      {npmSeedAngular, npmSeedCiGM},
		npmSeedAngular: nil,
		npmSeedEdgeGM:  nil,
		npmSeedCiGM:    nil,
	}
	order, err := NpmBuildOrder(needs)
	if err != nil {
		t.Fatal(err)
	}
	if want := []NpmPkg{npmSeedCiGM, npmSeedEdgeGM, npmSeedAngular, npmSeedUI}; !reflect.DeepEqual(order, want) {
		t.Errorf("order %v, want %v", order, want)
	}
}

func TestNpmSeedPackagesThatPinEachOtherCannotBeBuiltAndSaySo(t *testing.T) {
	_, err := NpmBuildOrder(map[NpmPkg][]NpmPkg{
		npmSeedUI:      {npmSeedAngular},
		npmSeedAngular: {npmSeedUI},
	})
	if err == nil {
		t.Fatal("a circle is built")
	}
	npmSeedContains(t, err.Error(), "circle", "@qits/angular@2026.1020.200308",
		"@qits/ui-components@2026.1021.185351")
}

// The committed .npmrc keeps everything but its registries: the scope is refused rather than left
// to resolve on npmjs, everything else comes from npmjs, and what is left passes the refusal. The
// input is a frontend's committed file, comments and all.
func TestNpmSeedTheScratchNpmrcPointsAtNpmjsAndRefusesTheScope(t *testing.T) {
	committed := `# Both hosts answer 401 without a credential.
#   //mirror.qits.wohlben.eu/npm/npmjs/:_authToken=...
registry=https://mirror.qits.wohlben.eu/npm/npmjs/
@qits:registry=https://registry.qits.wohlben.eu/artifacts/npm/npm/
//registry.qits.wohlben.eu/artifacts/npm/npm/:_authToken=secret
legacy-peer-deps=true
`
	npmrc := NpmScratchNpmrc(committed)

	if want := "legacy-peer-deps=true\n" + "registry=https://registry.npmjs.org/\n" +
		"@qits:registry=http://127.0.0.1:9/\n"; npmrc != want {
		t.Errorf("npmrc %q", npmrc)
	}
	if refused, err := NpmRefuseServers(npmrc, "qits-ci-service/service/src/main/webui"); err != nil || refused != npmrc {
		t.Errorf("refused %q %v", refused, err)
	}
	// A repository with no .npmrc of its own gets the two lines alone.
	if got := NpmScratchNpmrc(""); got != "registry=https://registry.npmjs.org/\n@qits:registry=http://127.0.0.1:9/\n" {
		t.Errorf("bare %q", got)
	}
}

// The refusal names the file and the line, so a new spelling cannot slip through silently.
func TestNpmSeedAnNpmConfigurationNamingAPlatformHostIsRefused(t *testing.T) {
	_, err := NpmRefuseServers("registry=https://registry.npmjs.org/\ncafile-url=https://mirror.qits.example/x\n",
		"qits-ci-service/service/src/main/webui")
	if err == nil {
		t.Fatal("a platform host is let through")
	}
	npmSeedContains(t, err.Error(), "qits-ci-service/service/src/main/webui",
		"cafile-url=https://mirror.qits.example/x", "NpmSeed.scratchNpmrc")
}

// ContractPackager.npm's manifest, field for field — and byte for byte Jackson's pretty print.
func TestNpmSeedAGoldenMastersManifestIsThePlatformPackagers(t *testing.T) {
	text := NpmGoldenMastersManifest(npmSeedCiGM, "qits-ci")
	var manifest struct {
		Name, Version, Description, License string
		Files                               []string
	}
	if err := json.Unmarshal([]byte(text), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Name != "@qits/ci-golden-masters" || manifest.Version != "2026.1026.163551" ||
		manifest.Description != "qits-ci golden masters (contracts)" || manifest.License != "UNLICENSED" ||
		!reflect.DeepEqual(manifest.Files, []string{"golden-masters/"}) {
		t.Errorf("manifest %+v", manifest)
	}
	if want := "{\n  \"name\" : \"@qits/ci-golden-masters\",\n  \"version\" : \"2026.1026.163551\",\n" +
		"  \"description\" : \"qits-ci golden masters (contracts)\",\n  \"license\" : \"UNLICENSED\",\n" +
		"  \"files\" : [ \"golden-masters/\" ]\n}"; text != want {
		t.Errorf("manifest text %q", text)
	}
}

// A golden-masters package is packed, not built: the provider's golden-masters/ under package/
// beside the manifest, files only, into the volume under a temporary name first.
func TestNpmSeedAGoldenMastersPackageIsPackedFromItsArchiveIntoTheVolume(t *testing.T) {
	script, err := NpmPackagesScript([]NpmBuild{{Pkg: npmSeedCiGM,
		Manifest: NpmGoldenMastersManifest(npmSeedCiGM, "qits-ci")}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(script, "set -eu\n") {
		t.Error("no set -eu")
	}
	npmSeedContains(t, script,
		"mkdir -p /build/package && tar -xf /tmp/qits-ci-golden-masters-2026.1026.163551.tar -C /build/package\n",
		"test -d /build/package/golden-masters || { echo "+
			"'@qits/ci-golden-masters@2026.1026.163551: the release has no "+
			"golden-masters/' >&2; exit 1; }",
		"cat > /build/package/package.json <<'QITS_EOF'\n{\n",
		"\"description\" : \"qits-ci golden masters (contracts)\"",
		"(cd /build && find package -type f | LC_ALL=C sort > /tmp/files && tar"+
			" --owner=0 --group=0 --numeric-owner -czf"+
			" /tmp/packed/qits-ci-golden-masters-2026.1026.163551.tgz -T /tmp/files)",
		"mv /tmp/packed/qits-ci-golden-masters-2026.1026.163551.tgz"+
			" /qits-npm/qits-ci-golden-masters-2026.1026.163551.tgz.part && mv"+
			" /qits-npm/qits-ci-golden-masters-2026.1026.163551.tgz.part"+
			" /qits-npm/qits-ci-golden-masters-2026.1026.163551.tgz\n")
	npmSeedLacks(t, script, "pnpm install", ".qits.")
}

// A jslib is built the way its release builds it — pnpm install --frozen-lockfile && pnpm build,
// the pnpm its packageManager pins, from npmjs — with its own @qits pins retargeted at the
// tarballs built before it, and the manifest its one dist/* carries checked against the version
// the tag names.
func TestNpmSeedAJslibIsBuiltFromItsReleaseAgainstTheTarballsBuiltBeforeIt(t *testing.T) {
	script, err := NpmPackagesScript([]NpmBuild{{Pkg: npmSeedUI,
		Needs: []NpmPkg{npmSeedAngular, npmSeedCiGM}, Npmrc: NpmScratchNpmrc("")}})
	if err != nil {
		t.Fatal(err)
	}
	npmSeedContains(t, script,
		"cat > /tmp/pnpm-lock-rewrite.mjs <<'QITS_EOF'\n",
		"tar -xf /tmp/qits-ui-components-2026.1021.185351.tar -C /build\ncd /build\n",
		"cat > .npmrc <<'QITS_EOF'\nregistry=https://registry.npmjs.org/\n"+
			"@qits:registry=http://127.0.0.1:9/\nQITS_EOF\n",
		"mkdir -p .qits-npm\n"+
			"cp /qits-npm/qits-angular-2026.1020.200308.tgz .qits-npm/\n"+
			"cp /qits-npm/qits-ci-golden-masters-2026.1026.163551.tgz .qits-npm/\n",
		"node /tmp/pnpm-lock-rewrite.mjs pnpm-lock.yaml '{"+
			"\"@qits/angular@2026.1020.200308\":\".qits-npm/qits-angular-2026.1020.200308.tgz\","+
			"\"@qits/ci-golden-masters@2026.1026.163551\":"+
			"\".qits-npm/qits-ci-golden-masters-2026.1026.163551.tgz\"}'\n",
		"|| npm install -g \"pnpm@$pm\" --registry=https://registry.npmjs.org/\n",
		"pnpm install --frozen-lockfile --store-dir /tmp/pnpm-store\npnpm build\n",
		"[ \"$built\" = '@qits/ui-components@2026.1021.185351' ]",
		"(cd \"$dist\" && npm pack --ignore-scripts --pack-destination /tmp/packed)\n",
		"mv /qits-npm/qits-ui-components-2026.1021.185351.tgz.part"+
			" /qits-npm/qits-ui-components-2026.1021.185351.tgz\n")
	// The pnpm lock is retargeted, never package.json: --frozen-lockfile still holds.
	npmSeedLacks(t, script, "overrides", ".qits.", "--no-frozen-lockfile")
}

// A seed client is npm ci && npm run build of its committed tree, against the local tarballs and
// npmjs, its bundle checked where the Dockerfile reads it and kept for the next run of the same
// commit.
func TestNpmSeedAClientIsBuiltFromItsCommittedTreeAgainstTheLocalTarballs(t *testing.T) {
	script, err := NpmFrontendScript("qits-ci-service@0123abcd", "dist/qits-spa-ci/browser",
		[]NpmPkg{npmSeedUI, npmSeedCiGM}, NpmScratchNpmrc(""))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(script, "set -eu\n") {
		t.Error("no set -eu")
	}
	npmSeedContains(t, script,
		"mkdir -p /work /out && tar -xf /tmp/webui.tar -C /work && cd /work\n",
		"if [ -f /qits-npm/bundles/qits-ci-service@0123abcd.tgz ]; then\n"+
			"  echo 'the bundle of qits-ci-service@0123abcd is already built'\n"+
			"  tar -xzf /qits-npm/bundles/qits-ci-service@0123abcd.tgz -C /out\n"+
			"  exit 0\nfi\n",
		"cat > .npmrc <<'QITS_EOF'\nregistry=https://registry.npmjs.org/\n",
		"cp /qits-npm/qits-ui-components-2026.1021.185351.tgz .qits-npm/\n",
		"cat > /tmp/lock-rewrite.mjs <<'QITS_EOF'\n",
		"node /tmp/lock-rewrite.mjs package-lock.json '{"+
			"\"@qits/ci-golden-masters@2026.1026.163551\":"+
			"\".qits-npm/qits-ci-golden-masters-2026.1026.163551.tgz\","+
			"\"@qits/ui-components@2026.1021.185351\":"+
			"\".qits-npm/qits-ui-components-2026.1021.185351.tgz\"}'\n"+
			"npm ci\nnpm run build\n",
		"test -f dist/qits-spa-ci/browser/index.html || {",
		"tar -czf /qits-npm/bundles/qits-ci-service@0123abcd.tgz.part"+
			" -C dist/qits-spa-ci/browser . && mv",
		"cp -a dist/qits-spa-ci/browser/. /out/\n")
	npmSeedLacks(t, script, ".qits.", "npm install")
}

// The lock rewrite keeps the build honest: @qits to the local tarball with its own digest, the
// npmjs cache to npmjs, and anything else naming a platform host stops it.
func TestNpmSeedTheLockRewritesRetargetOnlyWhatTheyKnowAndRefuseTheRest(t *testing.T) {
	npmSeedContains(t, NpmLockRewrite,
		"entry.resolved = 'file:' + tarball;",
		"entry.integrity = digest(tarball);",
		"const upstream = /^https?:\\/\\/mirror\\.qits\\.[^/]+\\/npm\\/npmjs\\//;",
		"entry.resolved.replace(upstream, 'https://registry.npmjs.org/')",
		"which is no npmjs cache path",
		"which this boot did not build",
		"const platform = /\\.qits\\./;",
		"still resolves from")
	npmSeedContains(t, NpmPnpmLockRewrite,
		"', tarball: file:' + tarball + '}'",
		"is installed, and this boot did not build it",
		"if (/\\.qits\\./.test(out)) fail('still names a platform host');")
}

// ONE container answers for every tarball, read-only, on the image the builds use anyway.
func TestNpmSeedTheVolumeIsAskedForEveryTarballInOneContainer(t *testing.T) {
	got := NpmProbeCommand([]string{npmSeedUI.File(), npmSeedCiGM.File()})
	want := []string{"docker", "run", "--rm", "-v", "qits-npm-seed:/qits-npm:ro",
		"--entrypoint", "sh", "node:24.24.0-bookworm-slim", "-c",
		"[ -f '/qits-npm/qits-ui-components-2026.1021.185351.tgz' ] && echo" +
			" 'qits-ui-components-2026.1021.185351.tgz'\n" +
			"[ -f '/qits-npm/qits-ci-golden-masters-2026.1026.163551.tgz' ] && echo" +
			" 'qits-ci-golden-masters-2026.1026.163551.tgz'\n" +
			"exit 0\n"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("argv %q", got)
	}
}

// Not in the Java suite: the publish document keeps the tarball manifest's own key order, adds
// _id and dist, and refuses a tarball of another package.
func TestNpmSeedThePublishDocumentIsTheManifestWithItsDist(t *testing.T) {
	var buffer bytes.Buffer
	zipped := gzip.NewWriter(&buffer)
	archive := tar.NewWriter(zipped)
	manifest := `{"version":"2026.1020.200308","name":"@qits/angular","peer":{"z":1,"a":"<b>"}}`
	_ = archive.WriteHeader(&tar.Header{Name: "package/package.json", Mode: 0o644, Size: int64(len(manifest))})
	_, _ = archive.Write([]byte(manifest))
	_ = archive.Close()
	_ = zipped.Close()
	tarball := buffer.Bytes()

	document, err := NpmPublishDocument(npmSeedAngular, tarball)
	if err != nil {
		t.Fatal(err)
	}
	npmSeedContains(t, string(document),
		`{"_id":"@qits/angular","name":"@qits/angular","dist-tags":{"bootstrap":"2026.1020.200308"},`+
			`"versions":{"2026.1020.200308":{"version":"2026.1020.200308","name":"@qits/angular",`+
			`"peer":{"z":1,"a":"<b>"},"_id":"@qits/angular@2026.1020.200308","dist":{"shasum":"`,
		`"integrity":"`+NpmIntegrity(tarball)+`"}}},"_attachments":{"@qits/angular-2026.1020.200308.tgz":`+
			`{"content_type":"application/octet-stream","data":"`)
	if _, err := NpmPublishDocument(npmSeedUI, tarball); err == nil ||
		!strings.Contains(err.Error(), "its tarball holds another package") {
		t.Errorf("another package: %v", err)
	}
	if NpmStorePath(npmSeedAngular) != "@qits/angular/-/angular-2026.1020.200308.tgz" {
		t.Error(NpmStorePath(npmSeedAngular))
	}
}
