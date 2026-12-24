package graph

import "strings"

// The gitmodules parser reads .gitmodules — every submodule a repository declares, as a path and
// a repository name.
//
// It is git's config format, not yaml and not ini-with-opinions. A section header names the
// module's ENTRY name, which is not necessarily the repository's: the wrapper's own convention
// pins them together but nothing in git enforces it, and several repositories on this platform
// carry an entry renamed after the repository it points at. So the name this parser reports is
// read off the URL — the last segment with any .git suffix removed — because a url is what a
// clone actually resolves, and it is the only field that has to be right for the submodule to
// work at all.
//
// Both url spellings on this platform produce the same name. The wrapper writes them relative
// (../qits-ci-service.git, resolved against its own origin) and the service repositories write an
// absolute GitHub url; the basename rule reads either.
//
// Nothing here fails, and a file that will not parse is not a repository's fault. .gitmodules is
// git's file rather than this service's configuration surface — a repository whose grouping
// config is broken is CONFIG_ERROR because it configured this service wrongly, and that argument
// does not reach a file git wrote. So an unreadable line is skipped, an entry missing either half
// is skipped, and what parsed is returned.

// GitmodulesPath is where the file is, always: git reads it from the repository root and nowhere
// else.
const GitmodulesPath = ".gitmodules"

// Submodule is one submodule declaration.
type Submodule struct {
	// Entry is the [submodule "<entry>"] name — carried for a log line, never a pin's.
	Entry string
	// Path is where the gitlink sits, repository-relative.
	Path string
	// URL is what a clone resolves, verbatim.
	URL string
	// Name is the repository the url names: its last segment, without .git.
	Name string
}

// ParseGitmodules is every submodule the file declares, in file order, skipping anything
// incomplete.
//
// An entry with no path, no url or a url whose basename is empty is dropped: the first has no
// gitlink to pin, and the other two have no name to pin it under. A name is what joins a pin to
// mt_latest, so guessing one would join a row to the wrong dependency.
func ParseGitmodules(content string) []Submodule {
	var modules []Submodule
	if isBlank(content) {
		return modules
	}
	entry := ""
	inSection := false
	values := map[string]string{}
	for _, raw := range splitLines(content) {
		line := stripGitConfigComment(raw)
		if line == "" {
			continue
		}
		if line[0] == '[' {
			modules = addSubmodule(modules, entry, inSection, values)
			entry, inSection = gitmodulesSection(line)
			values = map[string]string{}
			continue
		}
		if !inSection {
			// A key outside any section, or inside one this parser is not in — git would refuse
			// the file; here it is one line nobody can act on.
			continue
		}
		equals := strings.IndexByte(line, '=')
		if equals <= 0 {
			continue
		}
		key := strings.ToLower(javaTrim(line[:equals]))
		value := unquoteGitConfig(javaTrim(line[equals+1:]))
		if value != "" {
			if _, known := values[key]; !known {
				values[key] = value
			}
		}
	}
	return addSubmodule(modules, entry, inSection, values)
}

// SubmoduleRepositoryName is the repository a submodule url names.
//
// The last path segment with any .git suffix and any trailing slash removed. Exported because the
// bump step derives a sibling clone url from exactly this name, and a second reading of it would
// be the one that disagreed.
func SubmoduleRepositoryName(url string) string {
	value := javaTrim(url)
	for strings.HasSuffix(value, "/") {
		value = value[:len(value)-1]
	}
	if slash := strings.LastIndexByte(value, '/'); slash >= 0 {
		value = value[slash+1:]
	}
	// A scp-style url — git@host:group/repo.git — has no slash before the repository when the
	// group is absent, and the colon is then the separator.
	if colon := strings.LastIndexByte(value, ':'); colon >= 0 {
		value = value[colon+1:]
	}
	if strings.HasSuffix(strings.ToLower(value), ".git") {
		value = value[:len(value)-len(".git")]
	}
	return javaTrim(value)
}

func addSubmodule(modules []Submodule, entry string, inSection bool, values map[string]string) []Submodule {
	if !inSection {
		return modules
	}
	path := normaliseSubmodulePath(values["path"])
	url, hasURL := values["url"]
	name := SubmoduleRepositoryName(url)
	if path == "" || !hasURL || name == "" {
		return modules
	}
	return append(modules, Submodule{Entry: entry, Path: path, URL: javaTrim(url), Name: name})
}

// normaliseSubmodulePath: a leading ./ and a trailing slash are spellings of the same path; a pin
// needs one.
func normaliseSubmodulePath(value string) string {
	path := javaTrim(value)
	for strings.HasPrefix(path, "./") {
		path = path[2:]
	}
	for strings.HasSuffix(path, "/") {
		path = path[:len(path)-1]
	}
	return path
}

// gitmodulesSection is the subsection name of [submodule "name"]; false for any other section.
func gitmodulesSection(line string) (string, bool) {
	var body string
	if closing := strings.LastIndexByte(line, ']'); closing > 0 {
		body = line[1:closing]
	} else {
		body = line[1:]
	}
	body = javaTrim(body)
	quote := strings.IndexByte(body, '"')
	head := body
	if quote >= 0 {
		head = body[:quote]
	}
	if !strings.EqualFold(javaTrim(head), "submodule") {
		return "", false
	}
	if quote < 0 {
		return "", true
	}
	if end := strings.LastIndexByte(body, '"'); end > quote {
		return body[quote+1 : end], true
	}
	return "", true
}

// stripGitConfigComment is everything before an unquoted # or ;, trimmed.
func stripGitConfigComment(line string) string {
	quoted := false
	for index := 0; index < len(line); index++ {
		switch line[index] {
		case '"':
			quoted = !quoted
		case '#', ';':
			if !quoted {
				return javaTrim(line[:index])
			}
		}
	}
	return javaTrim(line)
}

func unquoteGitConfig(value string) string {
	if len(value) > 1 && value[0] == '"' && value[len(value)-1] == '"' {
		return javaTrim(value[1 : len(value)-1])
	}
	return value
}
