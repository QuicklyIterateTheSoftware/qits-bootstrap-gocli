package estate

import (
	"fmt"
	"regexp"
	"strconv"
)

// The slice of qits-bootstrap-cli's GoSeed that the derivation reads: what a platform Go module
// looks like, the name its release.yml declares it under, and the calver its Go version names.
// The seed itself (the module zips, the volume) is not ported here.
//
// The module path names the platform's domain (qits.<domain>/<repository>, owner ruling), and the
// boot's own domain may be another one. So a platform module is found by its shape, never by this
// run's domain: qits.<anything>/<repository>[/<dir>].

// platformModulePath is a platform module: qits.<domain>/<repository>[/<dir>].
var platformModulePath = regexp.MustCompile(`^qits\.[A-Za-z0-9.-]+/([A-Za-z0-9._-]+)((?:/[A-Za-z0-9._-]+)*)$`)

// platformGoVersion is the Go version the platform gives a calver release: v0.YYYYMMDD.HHMMSS.
var platformGoVersion = regexp.MustCompile(`^v0\.(\d{4})(\d{4})\.(\d+)$`)

// PlatformModule is whether a module path is a platform module: qits.<domain>/<repository>[/<dir>].
func PlatformModule(path string) bool {
	return platformModulePath.MatchString(path)
}

// DeclaredModuleName is the name a platform module is declared under in its release.yml — the
// path below qits.<domain>/ (qits-integrations-golib, qits-eventstream-golib/outbox).
func DeclaredModuleName(path string) string {
	for i := 0; i < len(path); i++ {
		if path[i] == '/' {
			return path[i+1:]
		}
	}
	return path
}

// ReleaseOrSelf is Calver for a platform Go version, the value unchanged for any other.
func ReleaseOrSelf(version string) string {
	if platformGoVersion.MatchString(version) {
		calver, _ := Calver(version)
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
