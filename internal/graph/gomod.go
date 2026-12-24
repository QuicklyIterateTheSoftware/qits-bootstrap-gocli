package graph

import (
	"regexp"
	"strings"
)

// The GoModParser reads the pins of one go.mod.
//
// A go.mod is its own lock. Go's minimal version selection builds with exactly the versions the
// require lines name, so a require version is the installed one and needs no second file. go.sum
// holds checksums, not choices, and is not read.
//
// What is read: the module line, require lines (in a block or on their own line) and replace
// lines. go, toolchain, exclude, retract, tool and godebug are skipped: none of them pins a
// module this platform can bump.
//
// Locations. A direct require is GoRequire, one marked // indirect is GoIndirect — the only place
// that flag can go, since ParsedPin has no field for it — and a require a replace moved to
// another version is GoReplace, because that is the line that holds the version now.
//
// Replace, two kinds. replace X => ./path (or ../path, or an absolute path) builds X from this
// repository's own tree: no registry holds the version, so the pin is marked ReactorOwn, the same
// flag a maven reactor module gets. replace X => Y vN changes the pin: the build fetches Y at vN,
// so the pin is named Y at vN. A replace with a version on its left (replace X v1 => ...) applies
// only when X is required at exactly v1, which is Go's own rule. A replace of a module no require
// names pins nothing.
//
// Nothing here fails. A line that will not parse is skipped and what parsed is returned, like the
// gitmodules parser: the Go tool is the authority on whether the file is valid.

const (
	// GoModFile is the file name, at any depth.
	GoModFile = "go.mod"
	// GoRequire is the location of a direct require.
	GoRequire = "require"
	// GoIndirect is the location of a require marked // indirect.
	GoIndirect = "require:indirect"
	// GoReplace is the location of a require a versioned replace moved.
	GoReplace = "replace"
)

type goModLine struct {
	verb     string
	words    []string
	indirect bool
}

type goRequire struct {
	name, version string
	indirect      bool
}

type goReplacement struct {
	from, fromVersion string
	hasFromVersion    bool
	to, toVersion     string
	local             bool
}

// GoModModule is the module path the module line declares; false when there is none.
func GoModModule(goMod string) (string, bool) {
	for _, line := range goModLines(goMod) {
		if line.verb == "module" && len(line.words) == 1 {
			return line.words[0], true
		}
	}
	return "", false
}

// ParseGoMod is the pins of one go.mod; manifestPath is its repository-relative path.
func ParseGoMod(manifestPath, goMod string) []ParsedPin {
	var requires []goRequire
	var replaces []goReplacement
	for _, line := range goModLines(goMod) {
		switch line.verb {
		case "require":
			if len(line.words) == 2 {
				requires = append(requires, goRequire{line.words[0], line.words[1], line.indirect})
			}
		case "replace":
			if replace, ok := parseGoReplace(line.words); ok {
				replaces = append(replaces, replace)
			}
		default:
			// not a pin
		}
	}
	var pins []ParsedPin
	for _, require := range requires {
		replace := applicableReplace(replaces, require)
		location := GoRequire
		if require.indirect {
			location = GoIndirect
		}
		switch {
		case replace == nil:
			pins = append(pins, pinOf(Go, manifestPath, require.name, require.version, "", location))
		case replace.local:
			pins = append(pins, ParsedPin{Ecosystem: Go, ManifestPath: manifestPath, Name: require.name,
				Version: require.version, Location: location, ReactorOwn: true})
		default:
			pins = append(pins, pinOf(Go, manifestPath, replace.to, replace.toVersion, "", GoReplace))
		}
	}
	return pins
}

// applicableReplace is the last replace that matches, as Go itself takes the last one written.
func applicableReplace(replaces []goReplacement, require goRequire) *goReplacement {
	var found *goReplacement
	for i := range replaces {
		replace := &replaces[i]
		if replace.from == require.name && (!replace.hasFromVersion || replace.fromVersion == require.version) {
			found = replace
		}
	}
	return found
}

// parseGoReplace is X [v] => Y [v]; a path on the right has no version, a module on the right has
// one.
func parseGoReplace(words []string) (goReplacement, bool) {
	arrow := -1
	for i, word := range words {
		if word == "=>" {
			arrow = i
			break
		}
	}
	if arrow < 1 || arrow > 2 {
		return goReplacement{}, false
	}
	replace := goReplacement{from: words[0]}
	if arrow == 2 {
		replace.fromVersion, replace.hasFromVersion = words[1], true
	}
	right := words[arrow+1:]
	if len(right) == 1 && isGoPath(right[0]) {
		replace.to, replace.local = right[0], true
		return replace, true
	}
	if len(right) == 2 {
		replace.to, replace.toVersion = right[0], right[1]
		return replace, true
	}
	return goReplacement{}, false
}

var windowsPath = regexp.MustCompile(`^[A-Za-z]:[\\/]`)

// isGoPath is Go's own rule: a replacement is a directory when it starts like one.
func isGoPath(target string) bool {
	return strings.HasPrefix(target, "./") || strings.HasPrefix(target, "../") ||
		target == "." || target == ".." || strings.HasPrefix(target, "/") ||
		windowsPath.MatchString(target)
}

// goModLines is every directive line, with any block opener resolved: a line inside
// require (...) is returned with the verb require, like a single-line require.
func goModLines(goMod string) []goModLine {
	var lines []goModLine
	block := ""
	inBlock := false
	for _, raw := range splitLines(goMod) {
		comment := ""
		code := raw
		if slashes := goCommentStart(raw); slashes >= 0 {
			comment = javaTrim(raw[slashes+2:])
			code = raw[:slashes]
		}
		words := goModWords(code)
		if len(words) == 0 {
			continue
		}
		indirect := comment == "indirect" || strings.HasPrefix(comment, "indirect;")
		if inBlock {
			if len(words) == 1 && words[0] == ")" {
				inBlock = false
			} else {
				lines = append(lines, goModLine{block, words, indirect})
			}
			continue
		}
		if len(words) == 2 && words[1] == "(" {
			block, inBlock = words[0], true
			continue
		}
		lines = append(lines, goModLine{words[0], words[1:], indirect})
	}
	return lines
}

// goCommentStart is where a // comment starts, outside a quoted string; -1 when there is none.
func goCommentStart(line string) int {
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
		} else if c == '"' || c == '`' {
			quote = c
		} else if c == '/' && i+1 < len(line) && line[i+1] == '/' {
			return i
		}
	}
	return -1
}

// goModWords is the whitespace-separated words, with Go's quotes taken off; => and parens are
// words.
func goModWords(code string) []string {
	var words []string
	var word strings.Builder
	flush := func() {
		if word.Len() > 0 {
			words = append(words, word.String())
			word.Reset()
		}
	}
	runes := []rune(code)
	var quote rune
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		switch {
		case quote != 0:
			if c == '\\' && quote == '"' && i+1 < len(runes) {
				i++
				word.WriteRune(runes[i])
			} else if c == quote {
				quote = 0
			} else {
				word.WriteRune(c)
			}
		case c == '"' || c == '`':
			quote = c
		case javaWhitespace(c):
			flush()
		case c == '(' || c == ')':
			flush()
			words = append(words, string(c))
		default:
			word.WriteRune(c)
		}
	}
	flush()
	return words
}
