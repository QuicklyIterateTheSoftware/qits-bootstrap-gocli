package platform

import (
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// TokenValues is the values of the generated files' ${NAME} placeholders, in the order they were
// put — the Java side's LinkedHashMap. Putting a key again replaces its value and keeps its place,
// the way LinkedHashMap.put does, so a later family overrides an earlier one without reordering
// the file's substitutions.
type TokenValues struct {
	keys   []string
	values map[string]string
}

// NewTokenValues is an empty set of values.
func NewTokenValues() *TokenValues {
	return &TokenValues{values: map[string]string{}}
}

// Put sets one value.
func (t *TokenValues) Put(key, value string) {
	if _, ok := t.values[key]; !ok {
		t.keys = append(t.keys, key)
	}
	t.values[key] = value
}

// PutAll sets every value of other, in other's order.
func (t *TokenValues) PutAll(other *TokenValues) {
	for _, key := range other.keys {
		t.Put(key, other.values[key])
	}
}

// PutTokens sets every token of model.ModelTokens, in its order.
func (t *TokenValues) PutTokens(tokens []model.Token) {
	for _, token := range tokens {
		t.Put(token.Key, token.Value)
	}
}

// Get is one value, and false when the key has none.
func (t *TokenValues) Get(key string) (string, bool) {
	value, ok := t.values[key]
	return value, ok
}

// Keys is the keys, in order.
func (t *TokenValues) Keys() []string { return append([]string(nil), t.keys...) }

// Values is the values, in the keys' order.
func (t *TokenValues) Values() []string {
	values := make([]string, 0, len(t.keys))
	for _, key := range t.keys {
		values = append(values, t.values[key])
	}
	return values
}

// Copy is an independent copy.
func (t *TokenValues) Copy() *TokenValues {
	copied := NewTokenValues()
	copied.PutAll(t)
	return copied
}

// TokensApply is qits-bootstrap-cli's Tokens.apply. It fills ${NAME} placeholders in the generated
// compose file, and only those: anything the templates spell that is not a known key stays as it
// is — which is what keeps the comments about ${user.home} readable in the file they warn about.
//
// The values are substituted one after the other in their order, each over the text the previous
// ones left, exactly as the Java loop does.
func TokensApply(template string, values *TokenValues) string {
	text := template
	if values == nil {
		return text
	}
	for _, key := range values.keys {
		text = strings.ReplaceAll(text, "${"+key+"}", values.values[key])
	}
	return text
}
