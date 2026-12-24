package graph

import "testing"

// The manifest says what is ALLOWED and the lock says what is INSTALLED — and only the second
// can be compared with a registry's answer. Ported from qits-bootstrap-javalib's NpmParserTest.

const npmManifest = `{"name":"spa",
 "dependencies":{"@angular/core":"^21.0.0","@qits/ui-components":"2026.8.1"},
 "devDependencies":{"typescript":"~5.9.0","unlocked":"^1.0.0"}}
`

const npmLock = `{"lockfileVersion":3,
 "packages":{
   "":{"name":"spa"},
   "node_modules/@angular/core":{"version":"21.0.4"},
   "node_modules/@qits/ui-components":{"version":"2026.8.1"},
   "node_modules/typescript":{"version":"5.9.2"},
   "node_modules/@angular/core/node_modules/tslib":{"version":"2.8.0"}}}
`

const npmPnpmManifest = `{"name":"spa",
 "dependencies":{"@qits/ui-components":"2026.1106.121838","left-over":"workspace:*"},
 "devDependencies":{"@analogjs/vite-plugin-angular":"^2.6.4","unlocked":"^1.0.0"}}
`

const npmPnpmLock = `lockfileVersion: '9.0'

settings:
  autoInstallPeers: true
  excludeLinksFromLockfile: false

importers:

  .:
    dependencies:
      '@qits/ui-components':
        specifier: 2026.1106.121838
        version: 2026.1106.121838
      left-over:
        specifier: workspace:*
        version: link:../left-over
    devDependencies:
      '@analogjs/vite-plugin-angular':
        specifier: ^2.6.4
        version: 2.6.4(6cfc0391fb3c87d9d0956e87c2618858)

packages:
  irrelevant: {}
`

func TestNpmParser(t *testing.T) {
	legacy := `{"lockfileVersion":1,"dependencies":{"@angular/core":{"version":"21.0.9"}}}`
	cases := []struct {
		name     string
		manifest string
		lock     string
		hasLock  bool
		kind     LockKind
		pin      string
		// want is the pin expected; the zero value means no pin of that name.
		want ParsedPin
	}{
		{name: "the version is the lock's and the range is the manifest's",
			manifest: npmManifest, lock: npmLock, hasLock: true, kind: PackageLock, pin: "@angular/core",
			want: ParsedPin{Ecosystem: NPM, ManifestPath: "package.json", Name: "@angular/core",
				Version: "21.0.4", Range: "^21.0.0", Location: "dependencies"}},
		{name: "devDependencies are read and say which block they are in",
			manifest: npmManifest, lock: npmLock, hasLock: true, kind: PackageLock, pin: "typescript",
			want: ParsedPin{Ecosystem: NPM, ManifestPath: "package.json", Name: "typescript",
				Version: "5.9.2", Range: "~5.9.0", Location: "devDependencies"}},
		{name: "a dependency the lock does not resolve is not a pin",
			manifest: npmManifest, lock: npmLock, hasLock: true, kind: PackageLock, pin: "unlocked"},
		{name: "a nested install path is transitive and is not read",
			manifest: npmManifest, lock: npmLock, hasLock: true, kind: PackageLock, pin: "tslib"},
		{name: "a lockfile v1 is read by name",
			manifest: npmManifest, lock: legacy, hasLock: true, kind: PackageLock, pin: "@angular/core",
			want: ParsedPin{Ecosystem: NPM, ManifestPath: "package.json", Name: "@angular/core",
				Version: "21.0.9", Range: "^21.0.0", Location: "dependencies"}},
		{name: "pnpm-lock resolves direct dependencies",
			manifest: npmPnpmManifest, lock: npmPnpmLock, hasLock: true, kind: PnpmLock, pin: "@qits/ui-components",
			want: ParsedPin{Ecosystem: NPM, ManifestPath: "package.json", Name: "@qits/ui-components",
				Version: "2026.1106.121838", Range: "2026.1106.121838", Location: "dependencies"}},
		// the peer suffix starting at '(' is stripped
		{name: "pnpm-lock resolves devDependencies",
			manifest: npmPnpmManifest, lock: npmPnpmLock, hasLock: true, kind: PnpmLock, pin: "@analogjs/vite-plugin-angular",
			want: ParsedPin{Ecosystem: NPM, ManifestPath: "package.json", Name: "@analogjs/vite-plugin-angular",
				Version: "2.6.4", Range: "^2.6.4", Location: "devDependencies"}},
		{name: "a pnpm link dependency is not a pin",
			manifest: npmPnpmManifest, lock: npmPnpmLock, hasLock: true, kind: PnpmLock, pin: "left-over"},
		{name: "a pnpm dependency the lock does not resolve is not a pin",
			manifest: npmPnpmManifest, lock: npmPnpmLock, hasLock: true, kind: PnpmLock, pin: "unlocked"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pin, ok := findPin(ParseNpm("package.json", c.manifest, c.lock, c.hasLock, c.kind), c.pin)
			if (c.want == ParsedPin{}) {
				if ok {
					t.Errorf("want no pin %s, got %+v", c.pin, pin)
				}
				return
			}
			if !ok || pin != c.want {
				t.Errorf("want %+v, got %+v (found %v)", c.want, pin, ok)
			}
		})
	}
}

func TestNpmParserWithNoLockThereIsNothingToPin(t *testing.T) {
	if pins := ParseNpm("package.json", npmManifest, "", false, PackageLock); len(pins) != 0 {
		t.Errorf("got %v", pins)
	}
}

func TestNpmParserAMalformedPnpmLockYieldsNoVersions(t *testing.T) {
	if pins := ParseNpm("package.json", npmPnpmManifest, "not: [valid: yaml", true, PnpmLock); len(pins) != 0 {
		t.Errorf("got %v", pins)
	}
}
