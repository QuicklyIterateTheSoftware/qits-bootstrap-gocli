package api

import "testing"

// Not in the Java tests: where Parse, IsInt and Source read as Jackson and the Java client do.

// The first value is the answer, and what follows it is not read, as readTree does not.
func TestParseReadsTheFirstValueAndLeavesTheRest(t *testing.T) {
	for body, want := range map[string]string{
		`{"a":"x"} trailing`: "x",
		`{"a":"x"}{"a":"y"}`: "x",
		`{"a":"x"}` + "\n":   "x",
	} {
		if got := Text(Parse(body), "a"); got != want {
			t.Errorf("%q: %q", body, got)
		}
	}
	if Parse("not json").IsObject() {
		t.Error("not json is an object")
	}
}

// isInt is 32 bits: a wider number is Jackson's LongNode.
func TestIsIntIsThirtyTwoBits(t *testing.T) {
	for body, want := range map[string]bool{
		`{"n":2147483647}`:  true,
		`{"n":-2147483648}`: true,
		`{"n":2147483648}`:  false,
		`{"n":1.5}`:         false,
		`{"n":"3"}`:         false,
	} {
		if got := Parse(body).Path("n").IsInt(); got != want {
			t.Errorf("%s: %v", body, got)
		}
	}
}

// The source is said as the idp said it; only a blank one is none.
func TestTheSourceIsNotTrimmed(t *testing.T) {
	if got := serviceClients(answering(200, `{"source":" database "}`)).Source(ctx, "prod-qits-ci"); got != " database " {
		t.Errorf("source %q", got)
	}
	if got := serviceClients(answering(200, `{"source":"  "}`)).Source(ctx, "prod-qits-ci"); got != "" {
		t.Errorf("blank %q", got)
	}
}
