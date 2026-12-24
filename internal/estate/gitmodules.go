package estate

import (
	"os"
	"path/filepath"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
	"regexp"
	"strings"
)

// GitModules is the wrapper's own .gitmodules, read: which repository sits where.
//
// This is the AUTHORITY on a repository's directory, and it replaces deriving one from the
// repository's name. The name never said where a repository sits — it said where the archetype
// layout USED to put it — and the component layout (components/<component>/<repo>) breaks that
// derivation outright: a component is not derivable from a name, qits-spa-ci belonging to
// qits-ci. The wrapper knows, because the path is written down in the file the bootstrap is
// standing next to.
//
// An entry is looked up three ways, and each arm is a wrapper somebody really has.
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
// message for a wrapper they cannot read.
type GitModules struct {
	entries []GitModulesEntry
}

// GitModulesFile is the file, at the root of a wrapper checkout.
const GitModulesFile = ".gitmodules"

// GitModulesEntry is one declared submodule: what it is called, where it sits, and what it points
// at. URL is empty when the section names none.
type GitModulesEntry struct {
	Name string
	Path string
	URL  string
}

var (
	gitModulesSection = regexp.MustCompile(`^\[submodule\s+"(.*)"]$`)
	gitModulesPath    = regexp.MustCompile(`^path\s*=\s*(.+)$`)
	gitModulesURL     = regexp.MustCompile(`^url\s*=\s*(.+)$`)
	anyLineBreak      = regexp.MustCompile(`\r\n|[\n\x0B\f\r\x{85}\x{2028}\x{2029}]`)
)

// NoGitModules is nothing declared: no file, an unreadable one, or a wrapper this machine has not
// cloned yet.
func NoGitModules() GitModules { return GitModules{} }

// GitModulesOf is the file at the root of this wrapper, or NoGitModules when there is none to
// read.
func GitModulesOf(wrapperDir string) GitModules {
	if wrapperDir == "" {
		return NoGitModules()
	}
	file := filepath.Join(wrapperDir, GitModulesFile)
	info, err := os.Stat(file)
	if err != nil || !info.Mode().IsRegular() {
		return NoGitModules()
	}
	content, err := os.ReadFile(file)
	if err != nil {
		return NoGitModules()
	}
	return ParseGitModules(string(content))
}

// ParseGitModules is the same, from the file's text.
func ParseGitModules(text string) GitModules {
	var order []string
	paths := map[string]string{}
	urls := map[string]string{}
	section := ""
	inSection := false
	for _, raw := range anyLineBreak.Split(text, -1) {
		line := javaTrimLine(raw)
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if header := gitModulesSection.FindStringSubmatch(line); header != nil {
			section, inSection = header[1], true
			continue
		}
		if !inSection {
			continue
		}
		if path := gitModulesPath.FindStringSubmatch(line); path != nil {
			if _, known := paths[section]; !known {
				order = append(order, section)
			}
			paths[section] = javaTrimLine(path[1])
			continue
		}
		if url := gitModulesURL.FindStringSubmatch(line); url != nil {
			urls[section] = javaTrimLine(url[1])
		}
	}
	var entries []GitModulesEntry
	// A section with no `path` declares no submodule, whatever else it carries. Archived
	// submodules (qits-3743) are skipped as defense-in-depth.
	for _, name := range order {
		url, hasURL := urls[name]
		repo := name
		if hasURL {
			repo = gitModulesRepository(url)
		}
		if !model.IsArchivedSubmodule(name, paths[name], repo) {
			entries = append(entries, GitModulesEntry{Name: name, Path: paths[name], URL: url})
		}
	}
	return GitModules{entries: entries}
}

// Repositories is every repository the file declares, by the url's last segment without .git (the
// library's gitmodules rule), falling back to the entry name, in file order.
func (m GitModules) Repositories() []string {
	var repositories []string
	seen := map[string]bool{}
	for _, entry := range m.entries {
		repo := entry.Name
		if entry.URL != "" {
			repo = gitModulesRepository(entry.URL)
		}
		if !seen[repo] {
			seen[repo] = true
			repositories = append(repositories, repo)
		}
	}
	return repositories
}

// IsEmpty is true when the wrapper declared nothing, which is what an absent file answers.
func (m GitModules) IsEmpty() bool { return len(m.entries) == 0 }

// DeclaredPaths is every declared path, in the file's order.
func (m GitModules) DeclaredPaths() []string {
	var paths []string
	for _, entry := range m.entries {
		paths = append(paths, entry.Path)
	}
	return paths
}

// Path is where the wrapper puts one repository, by its bare name (qits-ci). False when the
// wrapper does not declare it — which is a real answer: not every repository this bootstrap
// builds has to be a submodule of this wrapper.
func (m GitModules) Path(repo string) (string, bool) {
	entry, ok := m.Entry(repo)
	return entry.Path, ok
}

// Entry is the whole entry, by the three arms the type comment describes, in that order.
func (m GitModules) Entry(repo string) (GitModulesEntry, bool) {
	arms := []func(GitModulesEntry) bool{
		func(entry GitModulesEntry) bool { return entry.Name == repo },
		func(entry GitModulesEntry) bool { return lastSegment(entry.Path) == repo },
		func(entry GitModulesEntry) bool { return entry.URL != "" && gitModulesRepository(entry.URL) == repo },
	}
	for _, arm := range arms {
		for _, entry := range m.entries {
			if arm(entry) {
				return entry, true
			}
		}
	}
	return GitModulesEntry{}, false
}

// Declares is whether the wrapper declares this repository at all.
func (m GitModules) Declares(repo string) bool {
	_, ok := m.Entry(repo)
	return ok
}

// DeclaresAny is whether the wrapper declares any of these repositories — the wrapper's own
// marker test.
func (m GitModules) DeclaresAny(repos []string) bool {
	for _, repo := range repos {
		if m.Declares(repo) {
			return true
		}
	}
	return false
}

// gitModulesRepository is the repository a submodule url names: its last segment, without .git.
func gitModulesRepository(url string) string {
	tail := lastSegment(strings.TrimSuffix(url, "/"))
	return strings.TrimSuffix(tail, ".git")
}

func lastSegment(path string) string {
	if slash := strings.LastIndexByte(path, '/'); slash >= 0 {
		return path[slash+1:]
	}
	return path
}

// javaTrimLine is String.trim: every char at or below U+0020 off both ends.
func javaTrimLine(s string) string {
	return strings.TrimFunc(s, func(r rune) bool { return r <= ' ' })
}
