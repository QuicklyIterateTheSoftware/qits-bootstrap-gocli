package graph

import (
	"regexp"
	"strings"
	"unicode"
)

// The parsers were written against Java's String methods, and their lenience is in what those
// methods call whitespace. These helpers keep it.

// javaTrim is String.trim: every char at or below U+0020 off both ends.
func javaTrim(s string) string {
	return strings.TrimFunc(s, func(r rune) bool { return r <= ' ' })
}

// javaStrip is String.strip: Character.isWhitespace off both ends.
func javaStrip(s string) string {
	return strings.TrimFunc(s, javaWhitespace)
}

// JavaStrip is String.strip, for callers outside this package that read the same files.
func JavaStrip(s string) string {
	return javaStrip(s)
}

// isBlank is String.isBlank: empty or Character.isWhitespace only.
func isBlank(s string) bool {
	return javaStrip(s) == ""
}

// javaWhitespace is Character.isWhitespace: Unicode space separators other than the no-break
// ones, plus the ASCII controls \t \n \u000B \f \r and \u001C to \u001F.
func javaWhitespace(r rune) bool {
	switch r {
	case '\u00A0', '\u2007', '\u202F':
		return false
	case '\t', '\n', '\u000B', '\f', '\r', '\u001C', '\u001D', '\u001E', '\u001F':
		return true
	}
	return unicode.In(r, unicode.Zs, unicode.Zl, unicode.Zp)
}

// lineBreak is the \r?\n every parser splits a file on.
var lineBreak = regexp.MustCompile(`\r?\n`)

// splitLines is content.split("\r?\n", -1): every line, a trailing empty one included.
func splitLines(content string) []string {
	return lineBreak.Split(content, -1)
}

var javaSpace = regexp.MustCompile(`[ \t\n\x0B\f\r]+`)

// javaSplitWords is word.split("\\s+") on an already trimmed string: Java's \s is
// [ \t\n\x0B\f\r]. A leading separator would give one empty first word, as Java's does.
func javaSplitWords(s string) []string {
	words := javaSpace.Split(s, -1)
	// Java drops trailing empty strings.
	for len(words) > 1 && words[len(words)-1] == "" {
		words = words[:len(words)-1]
	}
	return words
}
