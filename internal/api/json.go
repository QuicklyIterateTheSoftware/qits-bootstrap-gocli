package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Reading the platform's JSON answers, and writing the small bodies it is sent. Java: Json, and
// the Jackson JsonNode its readers handed around.

// Node is one value of a parsed answer, read the way Jackson's JsonNode.path reads: a field or an
// element that is not there is a missing Node, never an error, so a reader walks an answer without
// checking each step.
type Node struct {
	v       any
	present bool
}

// Missing is the node of nothing.
var Missing = Node{}

// Parse reads an answer. A blank body is {}; one that does not start with a JSON value is Missing.
// What follows the first value is not read, as Jackson's readTree does not read it.
func Parse(body string) Node {
	if strings.TrimSpace(body) == "" {
		body = "{}"
	}
	dec := json.NewDecoder(strings.NewReader(body))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return Missing
	}
	return Node{v: v, present: true}
}

// NodeOf wraps a decoded value (as encoding/json with UseNumber decodes one).
func NodeOf(v any) Node { return Node{v: v, present: true} }

// Value is the decoded value: map[string]any, []any, string, json.Number, bool or nil.
func (n Node) Value() any { return n.v }

// Path is the field name of an object, or Missing.
func (n Node) Path(field string) Node {
	m, ok := n.v.(map[string]any)
	if !ok {
		return Missing
	}
	v, ok := m[field]
	if !ok {
		return Missing
	}
	return Node{v: v, present: true}
}

// At is element i of an array, or Missing.
func (n Node) At(i int) Node {
	a, ok := n.v.([]any)
	if !ok || i < 0 || i >= len(a) {
		return Missing
	}
	return Node{v: a[i], present: true}
}

// Has tells whether an object has the field, null or not.
func (n Node) Has(field string) bool { return n.Path(field).present }

// IsMissing is a node that is not there.
func (n Node) IsMissing() bool { return !n.present }

// IsNull is a JSON null.
func (n Node) IsNull() bool { return n.present && n.v == nil }

// IsArray, IsObject, IsText and IsInt are the node's kind.
func (n Node) IsArray() bool  { _, ok := n.v.([]any); return ok }
func (n Node) IsObject() bool { _, ok := n.v.(map[string]any); return ok }
func (n Node) IsText() bool   { _, ok := n.v.(string); return ok }

// IsInt is Jackson's isInt: an integral number that fits in 32 bits. A wider one is Jackson's
// LongNode, and not an int.
func (n Node) IsInt() bool {
	num, ok := n.v.(json.Number)
	if !ok {
		return false
	}
	_, err := strconv.ParseInt(string(num), 10, 32)
	return err == nil
}

// Elements are an array's elements, or none.
func (n Node) Elements() []Node {
	a, ok := n.v.([]any)
	if !ok {
		return nil
	}
	out := make([]Node, len(a))
	for i, v := range a {
		out[i] = Node{v: v, present: true}
	}
	return out
}

// Len is an array's or an object's size.
func (n Node) Len() int {
	switch v := n.v.(type) {
	case []any:
		return len(v)
	case map[string]any:
		return len(v)
	}
	return 0
}

// AsText is Jackson's asText: a string as itself, a number or a boolean as its text, null as
// "null", anything else (missing, an object, an array) as "".
func (n Node) AsText() string {
	if !n.present {
		return ""
	}
	switch v := n.v.(type) {
	case nil:
		return "null"
	case string:
		return v
	case json.Number:
		return string(v)
	case bool:
		return strconv.FormatBool(v)
	}
	return ""
}

// AsInt is the node as an int — a number, or text that is one — else def.
func (n Node) AsInt(def int) int {
	switch v := n.v.(type) {
	case json.Number:
		if i, err := strconv.ParseInt(string(v), 10, 64); err == nil {
			return int(i)
		}
		if f, err := strconv.ParseFloat(string(v), 64); err == nil {
			return int(f)
		}
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return i
		}
	case bool:
		if v {
			return 1
		}
		return 0
	}
	return def
}

// AsBool is a boolean as itself, "true"/"false" text as its value, a number as non-zero, else def.
func (n Node) AsBool(def bool) bool {
	switch v := n.v.(type) {
	case bool:
		return v
	case string:
		switch strings.TrimSpace(v) {
		case "true":
			return true
		case "false":
			return false
		}
	case json.Number:
		return v.String() != "0"
	}
	return def
}

// String is the node as compact JSON, or "" when missing.
func (n Node) String() string {
	if !n.present {
		return ""
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(n.v); err != nil {
		return ""
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// Text is field of node as text: "" when it is absent or null.
func Text(node Node, field string) string {
	v := node.Path(field)
	if v.IsMissing() || v.IsNull() {
		return ""
	}
	return v.AsText()
}

// verbatim marks a value in Object as written verbatim rather than quoted. The marker is a NUL,
// which no name, branch or network this program sends can contain.
const verbatim = '\x00'

// Verbatim marks a value in Object as written verbatim rather than quoted — a boolean, a number,
// a nested object.
//
// A marker rather than "quote it unless it looks like a boolean", because a value that looks like
// one and is not is exactly the bug that guess would ship, and it would ship it silently.
func Verbatim(value string) string { return string(verbatim) + value }

// Object is a JSON object from alternating key and value strings. See Verbatim.
func Object(keysAndValues ...string) string {
	var b strings.Builder
	b.WriteByte('{')
	for i := 0; i+1 < len(keysAndValues); i += 2 {
		if i > 0 {
			b.WriteByte(',')
		}
		value := keysAndValues[i+1]
		b.WriteString(Quote(keysAndValues[i]))
		b.WriteByte(':')
		if value != "" && value[0] == verbatim {
			b.WriteString(value[1:])
		} else {
			b.WriteString(Quote(value))
		}
	}
	b.WriteByte('}')
	return b.String()
}

// Quote is a JSON string: quotes, backslashes, newlines, returns and tabs escaped, any other
// control character as \u00XX.
func Quote(value string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, c := range value {
		switch c {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if c < 0x20 {
				fmt.Fprintf(&b, `\u%04x`, c)
			} else {
				b.WriteRune(c)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
