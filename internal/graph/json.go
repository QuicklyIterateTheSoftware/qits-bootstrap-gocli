package graph

import (
	"encoding/json"
	"errors"
	"strings"
)

// JSONObject is a JSON object that keeps its keys in document order, which encoding/json's maps
// do not: a package.json's dependencies are pinned in the order the file writes them, as
// Jackson's tree kept them. A repeated key keeps its first position and takes its last value, as
// Jackson's ObjectNode does.
type JSONObject struct {
	Keys   []string
	Values map[string]any
}

// Get is the value at key, nil when absent.
func (o *JSONObject) Get(key string) any {
	if o == nil {
		return nil
	}
	return o.Values[key]
}

// ParseJSONObject is the document's top-level object, or nil when it is blank, does not parse, or
// is not an object. Content after the first value is ignored, as Jackson's readTree ignores it.
func ParseJSONObject(content string) *JSONObject {
	if isBlank(content) {
		return nil
	}
	decoder := json.NewDecoder(strings.NewReader(content))
	decoder.UseNumber()
	value, err := decodeJSON(decoder)
	if err != nil {
		return nil
	}
	object, _ := value.(*JSONObject)
	return object
}

// decodeJSON is one value off the decoder: *JSONObject, []any, string, json.Number, bool or nil.
func decodeJSON(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch delim := token.(type) {
	case json.Delim:
		switch delim {
		case '{':
			object := &JSONObject{Values: map[string]any{}}
			for decoder.More() {
				keyToken, err := decoder.Token()
				if err != nil {
					return nil, err
				}
				key, ok := keyToken.(string)
				if !ok {
					return nil, errors.New("an object key that is no string")
				}
				value, err := decodeJSON(decoder)
				if err != nil {
					return nil, err
				}
				if _, seen := object.Values[key]; !seen {
					object.Keys = append(object.Keys, key)
				}
				object.Values[key] = value
			}
			if _, err := decoder.Token(); err != nil {
				return nil, err
			}
			return object, nil
		case '[':
			var list []any
			for decoder.More() {
				value, err := decodeJSON(decoder)
				if err != nil {
					return nil, err
				}
				list = append(list, value)
			}
			if _, err := decoder.Token(); err != nil {
				return nil, err
			}
			return list, nil
		}
		return nil, errors.New("an unexpected delimiter")
	}
	return token, nil
}
