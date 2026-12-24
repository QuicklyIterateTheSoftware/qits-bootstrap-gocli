package graph

import (
	"strings"
	"unicode"
)

// The NpmParser reads the direct pins of one package.json, resolved through its lock.
//
// The manifest says what is ALLOWED and the lock says what is INSTALLED. A range like ^21.0.0 is
// not a version and cannot be compared with a registry's latest — three different installs of it
// are three different trees. So the version on a pin is the lock's resolved one, and the range
// travels beside it as Range, which is what a reader needs to judge whether a bump is inside what
// the author allowed.
//
// A dependency the lock does not resolve is not a pin. It means the lock is out of step with the
// manifest, and inventing a version from the range would be this service guessing at somebody
// else's tree.
//
// Two lock FORMATS, the same rule. Most repositories lock with npm's own package-lock.json; a
// couple lock with pnpm's pnpm-lock.yaml instead and carry no package-lock.json at all. LockKind
// says which shape a lock argument is, because nothing about the text alone says it — one is
// JSON, the other YAML, and nothing here guesses.
//
// The nested webui/ package.json is not read here and never reaches this parser — it is a gitlink
// to its own repository, which the catalog lists separately. See ReadManifests, which is where
// the discovery stops.

// npmBlocks is the two blocks that hold direct dependencies, and the location a pin records.
var npmBlocks = []string{"dependencies", "devDependencies"}

// pnpmBlocks is the three blocks a pnpm importers entry may hold. optionalDependencies is a third
// block npm itself also has, but no root manifest on this platform uses it for a
// package-lock.json repository yet, so npmBlocks stays the two it does.
var pnpmBlocks = []string{"dependencies", "devDependencies", "optionalDependencies"}

// LockKind is which shape a lock argument to ParseNpm is.
type LockKind int

const (
	// PackageLock is npm's own package-lock.json: JSON, keyed by install path or by name.
	PackageLock LockKind = iota + 1
	// PnpmLock is pnpm's pnpm-lock.yaml: YAML, keyed by importer.
	PnpmLock
)

// ParseNpm is the pins of one package.json, resolved through whichever lock the repository
// carries.
//
// manifestPath is the manifest's repository-relative path; lock is the lock's text, and hasLock
// false when the repository carries none; lockKind says which shape lock is, and is ignored
// without one.
func ParseNpm(manifestPath, packageJSON string, lock string, hasLock bool, lockKind LockKind) []ParsedPin {
	manifest := ParseJSONObject(packageJSON)
	if manifest == nil {
		return nil
	}
	locked := map[string]string{}
	if hasLock {
		if lockKind == PnpmLock {
			locked = lockedVersionsPnpm(lock)
		} else {
			locked = lockedVersions(lock)
		}
	}
	var pins []ParsedPin
	for _, block := range npmBlocks {
		dependencies, ok := manifest.Get(block).(*JSONObject)
		if !ok {
			continue
		}
		for _, name := range dependencies.Keys {
			versionRange, ok := dependencies.Values[name].(string)
			if !ok {
				continue
			}
			version := locked[name]
			if isBlank(version) {
				continue
			}
			pins = append(pins, pinOf(NPM, manifestPath, name, version, versionRange, block))
		}
	}
	return pins
}

// lockedVersions is the lock's resolved version per package name.
//
// Two lock shapes. Lockfile v2 and v3 key packages by an install PATH, so a top-level dependency
// is node_modules/<name> — a nested one is node_modules/a/node_modules/b and is deliberately not
// read: it is transitive. Lockfile v1 keys dependencies by name directly, and is read as the
// fallback.
func lockedVersions(packageLockJSON string) map[string]string {
	lock := ParseJSONObject(packageLockJSON)
	versions := map[string]string{}
	if lock == nil {
		return versions
	}
	if packages, ok := lock.Get("packages").(*JSONObject); ok {
		for _, path := range packages.Keys {
			if !strings.HasPrefix(path, "node_modules/") {
				continue
			}
			name := strings.TrimPrefix(path, "node_modules/")
			if strings.Contains(name, "/node_modules/") {
				continue
			}
			if entry, ok := packages.Values[path].(*JSONObject); ok {
				if version, ok := entry.Get("version").(string); ok {
					versions[name] = version
				}
			}
		}
	}
	if legacy, ok := lock.Get("dependencies").(*JSONObject); ok && len(versions) == 0 {
		for _, name := range legacy.Keys {
			if entry, ok := legacy.Values[name].(*JSONObject); ok {
				if version, ok := entry.Get("version").(string); ok {
					versions[name] = version
				}
			}
		}
	}
	return versions
}

// lockedVersionsPnpm is the pnpm lock's resolved version per package name, read from its
// importers['.'] entry.
//
// pnpm resolves the ROOT project as an importer, not a packages map keyed like npm's.
// importers['.'].<block>.<name> carries both a specifier (the manifest's own range, already
// available from the manifest itself) and a version — the installed one, with a peer-dependency
// suffix tacked on in parentheses, for example 2.6.4(6cfc0391fb3c87d9d0956e87c2618858). Only what
// comes before the first ( is a version.
//
// Not every version is a version. A workspace sibling resolves to link:../other-package and a
// tarball dependency to file:../thing.tgz; neither is a registry release, and nothing else that
// does not start with a digit is either, so both are skipped the same way a lock entry npm never
// resolved is.
//
// Malformed YAML yields no versions, the same treatment a malformed package-lock.json gets from
// lockedVersions: a lock that will not parse pins nothing rather than guessing.
func lockedVersionsPnpm(pnpmLockYaml string) map[string]string {
	versions := map[string]string{}
	top, err := YamlMapping("pnpm-lock.yaml", pnpmLockYaml)
	if err != nil {
		return versions
	}
	importers, ok := top["importers"].(map[string]any)
	if !ok {
		return versions
	}
	rootImporter, ok := importers["."].(map[string]any)
	if !ok {
		return versions
	}
	for _, block := range pnpmBlocks {
		dependencies, ok := rootImporter[block].(map[string]any)
		if !ok {
			continue
		}
		for name, entry := range dependencies {
			fields, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			versionValue := fields["version"]
			if versionValue == nil {
				continue
			}
			version := yamlString(versionValue)
			if peer := strings.IndexByte(version, '('); peer >= 0 {
				version = version[:peer]
			}
			if version == "" || !unicode.IsDigit([]rune(version)[0]) {
				// link:, file:, or anything else a registry never published — not a pin.
				continue
			}
			if _, known := versions[name]; !known {
				versions[name] = version
			}
		}
	}
	return versions
}
