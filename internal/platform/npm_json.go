package platform

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
)

// npmSeedJSON is a JSON value read with its object keys in document order — what Jackson's tree
// model gives the Java PinnedVersions and NpmSeed, which iterate a lockfile's packages map in the
// order the file writes it and re-emit a tarball's manifest with its keys where they were. The
// standard library's map decoding loses that order, so these two classes read through this.
//
// Only what those two classes ask of a node is here: path, asText, asBoolean, isObject, the
// object's properties in order, put, and Jackson's compact toString.
type npmSeedJSON struct {
	// kind is 'o' object, 'a' array, 's' string, 'n' number, 'b' boolean, 'z' null.
	kind   byte
	keys   []string
	fields map[string]*npmSeedJSON
	items  []*npmSeedJSON
	// text is a string's value, a number's literal or a boolean's "true"/"false".
	text string
}

// npmSeedParseJSON is Json.parse: a blank body reads as {}, and a body that is no JSON reads as
// the missing node (nil), which answers every question with nothing.
func npmSeedParseJSON(body string) *npmSeedJSON {
	if strings.TrimSpace(body) == "" {
		body = "{}"
	}
	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.UseNumber()
	value, err := npmSeedReadJSON(decoder)
	if err != nil {
		return nil
	}
	// Jackson's readTree reads the first value; trailing garbage is not its concern either way.
	return value
}

func npmSeedReadJSON(decoder *json.Decoder) (*npmSeedJSON, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch t := token.(type) {
	case json.Delim:
		switch t {
		case '{':
			object := &npmSeedJSON{kind: 'o', fields: map[string]*npmSeedJSON{}}
			for decoder.More() {
				keyToken, err := decoder.Token()
				if err != nil {
					return nil, err
				}
				key, ok := keyToken.(string)
				if !ok {
					return nil, errors.New("an object key that is no string")
				}
				value, err := npmSeedReadJSON(decoder)
				if err != nil {
					return nil, err
				}
				object.put(key, value)
			}
			if _, err := decoder.Token(); err != nil {
				return nil, err
			}
			return object, nil
		case '[':
			array := &npmSeedJSON{kind: 'a'}
			for decoder.More() {
				value, err := npmSeedReadJSON(decoder)
				if err != nil {
					return nil, err
				}
				array.items = append(array.items, value)
			}
			if _, err := decoder.Token(); err != nil {
				return nil, err
			}
			return array, nil
		}
		return nil, errors.New("an unexpected delimiter")
	case string:
		return &npmSeedJSON{kind: 's', text: t}, nil
	case json.Number:
		return &npmSeedJSON{kind: 'n', text: t.String()}, nil
	case bool:
		return &npmSeedJSON{kind: 'b', text: strconv.FormatBool(t)}, nil
	case nil:
		return &npmSeedJSON{kind: 'z'}, nil
	}
	return nil, io.ErrUnexpectedEOF
}

// put sets a field, keeping the position of one already there (LinkedHashMap's put).
func (n *npmSeedJSON) put(key string, value *npmSeedJSON) {
	if _, ok := n.fields[key]; !ok {
		n.keys = append(n.keys, key)
	}
	n.fields[key] = value
}

// path is the field of an object, or nil (the missing node) for anything else.
func (n *npmSeedJSON) path(key string) *npmSeedJSON {
	if n == nil || n.kind != 'o' {
		return nil
	}
	return n.fields[key]
}

func (n *npmSeedJSON) isObject() bool { return n != nil && n.kind == 'o' }

// asText is Jackson's asText(defaultValue): a scalar's text, the default for the missing node and
// null, and "" for a container.
func (n *npmSeedJSON) asText(defaultValue string) string {
	if n == nil || n.kind == 'z' {
		return defaultValue
	}
	if n.kind == 'o' || n.kind == 'a' {
		return ""
	}
	return n.text
}

// asBoolean is Jackson's asBoolean(false): true for true and for the string "true".
func (n *npmSeedJSON) asBoolean() bool {
	if n == nil {
		return false
	}
	return (n.kind == 'b' || n.kind == 's') && strings.TrimSpace(n.text) == "true"
}

// properties is an object's fields in document order, and none for anything else.
func (n *npmSeedJSON) properties() []string {
	if n == nil || n.kind != 'o' {
		return nil
	}
	return n.keys
}

func npmSeedJSONString(value string) *npmSeedJSON { return &npmSeedJSON{kind: 's', text: value} }

func npmSeedJSONObject() *npmSeedJSON {
	return &npmSeedJSON{kind: 'o', fields: map[string]*npmSeedJSON{}}
}

// String is Jackson's compact toString: no whitespace, strings escaped the way Jackson escapes
// them, numbers as the document spelled them.
func (n *npmSeedJSON) String() string {
	var out bytes.Buffer
	n.write(&out)
	return out.String()
}

func (n *npmSeedJSON) write(out *bytes.Buffer) {
	switch n.kind {
	case 'o':
		out.WriteByte('{')
		for i, key := range n.keys {
			if i > 0 {
				out.WriteByte(',')
			}
			npmSeedWriteJSONString(out, key)
			out.WriteByte(':')
			n.fields[key].write(out)
		}
		out.WriteByte('}')
	case 'a':
		out.WriteByte('[')
		for i, item := range n.items {
			if i > 0 {
				out.WriteByte(',')
			}
			item.write(out)
		}
		out.WriteByte(']')
	case 's':
		npmSeedWriteJSONString(out, n.text)
	case 'z':
		out.WriteString("null")
	default:
		out.WriteString(n.text)
	}
}

// npmSeedWriteJSONString quotes a string as Jackson does: the quote and the backslash escaped,
// the five control characters with a short escape, every other one below U+0020 as \u00XX, and
// everything else — '/' and non-ASCII included — verbatim.
func npmSeedWriteJSONString(out *bytes.Buffer, value string) {
	out.WriteByte('"')
	for _, r := range value {
		switch r {
		case '"':
			out.WriteString(`\"`)
		case '\\':
			out.WriteString(`\\`)
		case '\b':
			out.WriteString(`\b`)
		case '\f':
			out.WriteString(`\f`)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		default:
			if r < 0x20 {
				out.WriteString(`\u00`)
				out.WriteByte("0123456789ABCDEF"[r>>4])
				out.WriteByte("0123456789ABCDEF"[r&0xF])
			} else {
				out.WriteRune(r)
			}
		}
	}
	out.WriteByte('"')
}
