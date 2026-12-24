package graph

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// YamlMapping is the one way this package loads YAML: into plain maps, lists and scalars, never
// into a type. It answers the document's top-level mapping; empty for a blank or empty document.
//
// It is an error when the document does not parse, or is not a mapping. The Java library loaded
// with snakeyaml's SafeConstructor; the messages of a parse failure are yaml.v3's now.
func YamlMapping(file, content string) (map[string]any, error) {
	if isBlank(content) {
		return map[string]any{}, nil
	}
	var document any
	if err := yaml.Unmarshal([]byte(content), &document); err != nil {
		return nil, fmt.Errorf("%s is not valid YAML: %v", file, err)
	}
	document = normalizeYaml(document)
	if document == nil {
		return map[string]any{}, nil
	}
	mapping, ok := document.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s must be a mapping at the top level, not %s", file, yamlKind(document))
	}
	return mapping, nil
}

// normalizeYaml turns every mapping into a map[string]any, whatever its keys decoded as.
func normalizeYaml(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		for key, inner := range typed {
			typed[key] = normalizeYaml(inner)
		}
		return typed
	case map[any]any:
		out := make(map[string]any, len(typed))
		for key, inner := range typed {
			out[yamlString(key)] = normalizeYaml(inner)
		}
		return out
	case []any:
		for i, inner := range typed {
			typed[i] = normalizeYaml(inner)
		}
		return typed
	}
	return value
}

// yamlKind is how a refusal names what it found instead: a list, a mapping or a scalar.
func yamlKind(value any) string {
	switch value.(type) {
	case []any:
		return "a list"
	case map[string]any:
		return "a mapping"
	}
	return "a scalar"
}

// isYamlCollection is whether a value is a list or a mapping rather than a scalar.
func isYamlCollection(value any) bool {
	switch value.(type) {
	case []any, map[string]any:
		return true
	}
	return false
}

// yamlString is Java's String.valueOf over a loaded scalar: an integer in decimal, a boolean as
// true or false, a float the way Double.toString writes the common cases.
func yamlString(value any) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case string:
		return typed
	case bool:
		return strconv.FormatBool(typed)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case uint64:
		return strconv.FormatUint(typed, 10)
	case float64:
		switch {
		case math.IsNaN(typed):
			return "NaN"
		case math.IsInf(typed, 1):
			return "Infinity"
		case math.IsInf(typed, -1):
			return "-Infinity"
		}
		text := strconv.FormatFloat(typed, 'f', -1, 64)
		if !strings.ContainsAny(text, ".") {
			text += ".0"
		}
		return text
	case time.Time:
		return typed.String()
	}
	return fmt.Sprint(value)
}

// YamlScalar is a loaded scalar as Java's String.valueOf wrote it, for callers that read a
// document YamlMapping loaded.
func YamlScalar(value any) string {
	return yamlString(value)
}
