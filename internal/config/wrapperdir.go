package config

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// WrapperDir is where the wrapper repository is. This CLI is a submodule of the wrapper — at
// cli/qits-cli-bootstrap under the archetype layout, at components/qits-bootstrap/<this
// repository> under the component one — so in the ordinary case it can find the wrapper by
// looking up from wherever it was run. The walk asks what a directory IS rather than how deep it
// is, so neither layout is spelled here.
//
// The old default was ".", which is right only when the working directory happens to BE the
// wrapper root — from anywhere else it resolved to a directory with no submodules in it and the
// preflight failed on a path nobody had chosen. An explicit QITS_WRAPPER_DIR still wins; this is
// what happens when nobody set one.
//
// On a machine with no checkout at all there is still an answer: ResolveWrapperOrClone names the
// directory the wrapper will be CLONED into. That is the cold start, and it is supported rather
// than refused.

// WrapperRepo is the wrapper's repository name, which is also the directory a cold start clones
// it into. It is a constant here rather than in PlatformModel because the wrapper is not one of
// the platform's repositories: nothing deploys it, and no phase but the cold clone names it.
const WrapperRepo = "qits-qits"

// markerRepos is the marker. A wrapper checkout has a .gitmodules that declares the qits
// submodules, and a worktree of it has the same file — which is why the file is the marker
// rather than .git, a directory a worktree does not have.
//
// THE QUESTION IS WHICH REPOSITORY THE FILE DECLARES, NOT WHICH DIRECTORY IT SITS IN. That is what
// makes this test survive the wrapper's reorganisation: the archetype layout put the store at
// services/qits-artifacts and the component layout puts it at
// components/qits-artifacts/qits-artifacts, and neither spelling is asked for. The old test
// grepped for services/qits-, so the flip would have turned every checkout on every machine into
// "no wrapper repository at or above …".
//
// The repository is the one the hosted registries live in. EVERY SPELLING IT HAS EVER HAD IS
// ACCEPTED, AND THAT IS THE PATTERN RATHER THAN A TRANSITION: it was qits-artifacts, became
// qits-platform-artifacts in the 2026-08-08 rename, went back to qits-artifacts when the
// byte-plane split moved the caches out, became qits-artifacts-service in the phase-2 renames,
// and is qits-artifacts-goservice since the Java service was retired (qits-3560). A checkout made
// under any of them is a wrapper — an old one on a machine is still that machine's wrapper, and a
// marker that stopped recognising it would report "no wrapper repository at or above …" for a
// checkout sitting right there.
//
// The DIRECTORIES below are the second arm, for a wrapper whose .gitmodules is missing or
// unreadable — a checkout is still a wrapper when its submodules are on disk. That arm has to
// know both layouts as well as every name, so it is the cross product of the two.
var markerRepos = []string{"qits-artifacts", "qits-platform-artifacts", "qits-artifacts-service",
	"qits-artifacts-goservice"}

var markerDirs = func() []string {
	var dirs []string
	seen := map[string]bool{}
	for _, repo := range markerRepos {
		for _, dir := range []string{"services/" + repo, "components/" + repo + "/" + repo,
			"components/qits-artifacts/" + repo} {
			if !seen[dir] {
				seen[dir] = true
				dirs = append(dirs, dir)
			}
		}
	}
	return dirs
}()

// IsWrapper is true when this directory is a wrapper checkout.
func IsWrapper(candidate string) bool {
	if candidate == "" || !isDir(candidate) {
		return false
	}
	for _, dir := range markerDirs {
		if isDir(filepath.Join(candidate, dir)) {
			return true
		}
	}
	return DeclaresAny(candidate, markerRepos)
}

// DetectWrapper is the first wrapper at or above this directory. First hit wins: a wrapper
// nested in another one is still the one the caller is standing in.
func DetectWrapper(from string) (string, bool) {
	if from == "" {
		return "", false
	}
	candidate, err := filepath.Abs(from)
	if err != nil {
		return "", false
	}
	for {
		if IsWrapper(candidate) {
			return candidate, true
		}
		parent := filepath.Dir(candidate)
		if parent == candidate {
			return "", false
		}
		candidate = parent
	}
}

// ResolvedWrapper is a wrapper directory and how it was arrived at, which is what preflight
// prints.
type ResolvedWrapper struct {
	Path string
	How  string
}

// ResolveWrapper is the configured value if there is one, else the walk up from from. A
// configured value is taken as given and not checked for the marker: someone who names a
// directory means it, and preflight's own "no wrapper directory at …" is the better message when
// it is wrong.
func ResolveWrapper(configured, from string) (ResolvedWrapper, error) {
	start := absClean(from)
	if found, ok := foundWrapper(configured, start); ok {
		return found, nil
	}
	return ResolvedWrapper{}, errors.New(WrapperNotFound(start))
}

// ResolveWrapperOrClone is the same answer, plus the one a COLD START needs:
// <working directory>/qits-qits, a path that does not exist yet.
//
// A bare machine has no wrapper checkout to run from, and there is no platform git host to clone
// one from either — the bootstrap is what creates that host. So "nothing found" is an answer
// rather than a failure here: the boot's wrapper phase clones the repository from the org into
// this path, and the operator is left holding a real checkout they can rerun from. The working
// directory is deliberate — it is the directory the person typed the command in, and the one
// place a container's clone reaches the host.
//
// ResolveWrapper still refuses, and unwrap still uses it: a machine with no wrapper has nothing to
// tear down, and nothing to clone one for.
func ResolveWrapperOrClone(configured, from string) ResolvedWrapper {
	start := absClean(from)
	if found, ok := foundWrapper(configured, start); ok {
		return found
	}
	return ResolvedWrapper{Path: filepath.Join(start, WrapperRepo), How: "not on this machine yet"}
}

// foundWrapper is the wrapper someone named, else the one the walk finds, else nothing.
func foundWrapper(configured, start string) (ResolvedWrapper, bool) {
	if given := strings.TrimSpace(configured); given != "" {
		return ResolvedWrapper{Path: absClean(given), How: "configured"}, true
	}
	if path, ok := DetectWrapper(start); ok {
		return ResolvedWrapper{Path: path, How: "detected from " + start}, true
	}
	return ResolvedWrapper{}, false
}

// WrapperNotFound is what to say when neither the configuration nor the walk found one.
func WrapperNotFound(from string) string {
	return "no wrapper repository at or above " + absClean(from) +
		" — run this from inside the qits-qits checkout, or set QITS_WRAPPER_DIR " +
		"(--wrapper-dir) to where it is"
}

func absClean(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	return abs
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// GitModulesFile is the wrapper's own submodule declaration, at the root of a wrapper checkout.
const GitModulesFile = ".gitmodules"

// gitModule is one declared submodule: what it is called, where it sits, and what it points at.
type gitModule struct{ name, path, url string }

var (
	moduleSection = regexp.MustCompile(`^\[submodule\s+"(.*)"]$`)
	modulePath    = regexp.MustCompile(`^path\s*=\s*(.+)$`)
	moduleURL     = regexp.MustCompile(`^url\s*=\s*(.+)$`)
	lineBreaks    = regexp.MustCompile(`\r\n|\r|\n`)
)

// DeclaresAny is whether the wrapper at dir declares any of these repositories — the wrapper's
// own marker test, and the HostChecks app test.
//
// It is GitModules.of(dir).declaresAny(repos) of the platform package, which the platform port
// owns (TODO(qits-4295): call it from there once it is ported). An entry is looked up three ways,
// and each arm is a wrapper somebody really has:
//
//  1. By NAME. Every entry of the wrapper is meant to be named for the bare repository, which is
//     what the platform catalog adopts by.
//  2. By the PATH's last segment. Modern git defaults a submodule's name to its full path, so an
//     entry added without --name reads [submodule "components/qits-ci/qits-ci"].
//  3. By the URL's last segment. A name and the repository it points at can DISAGREE — measured
//     on the wrapper of 2026-08-30, where four entries are named for a rename that has not
//     happened ([submodule "qits-platform-events"] url = ../qits-events.git). The url is the one
//     thing on an entry that cannot be aspirational: it is what a clone resolves.
//
// The parse is deliberately small: git's config syntax allows more than this file uses, and what
// is unreadable answers "nothing declared" rather than failing — the callers all have a better
// message for a wrapper they cannot read. A section with no path declares no submodule, whatever
// else it carries.
func DeclaresAny(dir string, repos []string) bool {
	modules := readGitModules(dir)
	for _, repo := range repos {
		for _, m := range modules {
			if m.name == repo || lastSegment(m.path) == repo || (m.url != "" && repoOfURL(m.url) == repo) {
				return true
			}
		}
	}
	return false
}

func readGitModules(dir string) []gitModule {
	if dir == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(dir, GitModulesFile))
	if err != nil {
		return nil
	}
	var order []string
	paths := map[string]string{}
	urls := map[string]string{}
	section := ""
	inSection := false
	for _, raw := range lineBreaks.Split(string(data), -1) {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if m := moduleSection.FindStringSubmatch(line); m != nil {
			section, inSection = m[1], true
			continue
		}
		if !inSection {
			continue
		}
		if m := modulePath.FindStringSubmatch(line); m != nil {
			if _, ok := paths[section]; !ok {
				order = append(order, section)
			}
			paths[section] = strings.TrimSpace(m[1])
			continue
		}
		if m := moduleURL.FindStringSubmatch(line); m != nil {
			urls[section] = strings.TrimSpace(m[1])
		}
	}
	modules := make([]gitModule, 0, len(order))
	for _, name := range order {
		modules = append(modules, gitModule{name: name, path: paths[name], url: urls[name]})
	}
	return modules
}

// repoOfURL is the repository a submodule url names: its last segment, without .git.
func repoOfURL(url string) string {
	tail := lastSegment(strings.TrimSuffix(url, "/"))
	return strings.TrimSuffix(tail, ".git")
}

func lastSegment(path string) string {
	if i := strings.LastIndex(path, "/"); i >= 0 {
		return path[i+1:]
	}
	return path
}
