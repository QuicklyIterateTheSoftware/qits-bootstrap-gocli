package proc

import (
	"regexp"
	"strings"
)

// Subprocess output is written for a terminal this program owns. Colours, cursor moves and
// progress rewrites would fight the display's own arithmetic, so they are stripped before a line
// reaches the body region or the log.

var (
	ansiEscapes = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]" + // CSI: colours, cursor moves, erases
		"|\x1b\\][^\x07]*(?:\x07|\x1b\\\\)" + // OSC: window titles
		"|\x1b[@-Z\\\\-_]") // the two-character escapes
	// controls is Java's \p{Cntrl}: the ASCII control characters and DEL.
	controls = regexp.MustCompile("[\x00-\x1f\x7f]")
)

// Clean is one clean line. A carriage return means the writer redrew the line in place, so only
// what it ended with is kept. Java: Ansi.clean.
func Clean(raw string) string {
	line := raw
	if cr := strings.LastIndexByte(line, '\r'); cr >= 0 {
		line = line[cr+1:]
	}
	line = ansiEscapes.ReplaceAllString(line, "")
	line = strings.ReplaceAll(line, "\t", " ")
	return controls.ReplaceAllString(line, "")
}
