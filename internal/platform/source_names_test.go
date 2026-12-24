package platform

import (
	"strings"
	"testing"
)

// SourceNames has no test class of its own in qits-bootstrap-cli (SeedSiblingsTest reads it
// against the real siblings); these pin the rules its javadoc states.

// The prefix is what those services take, and nothing else stops their start later.
func TestSourceNamesTakeOnlyQitsDotDomainInLowercase(t *testing.T) {
	for _, good := range []string{"qits.wohlben.eu", "qits.qits-dev.eu", "qits.example.org"} {
		if _, err := NewSourceNames(good); err != nil {
			t.Errorf("%s refused: %v", good, err)
		}
	}
	for _, bad := range []string{"qits.eu", "Qits.wohlben.eu", "qits.Wohlben.eu", "example.org", "qits.-x.eu"} {
		if _, err := NewSourceNames(bad); err == nil || !strings.Contains(err.Error(), "qits.<domain>, in lowercase") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

// A store holds modules of one prefix: none is unknown, two disagree and the fewest files first.
func TestSourceNamesOfNeedsExactlyOnePrefix(t *testing.T) {
	if _, err := SourceNamesOf(map[string][]string{}); err == nil ||
		!strings.Contains(err.Error(), "the prefix of the platform's Go modules is unknown") {
		t.Errorf("none: %v", err)
	}
	_, err := SourceNamesOf(map[string][]string{
		"qits.wohlben.eu":  {"a/go.mod", "b/go.mod"},
		"qits.example.org": {"c/go.mod"},
	})
	if err == nil || !strings.HasSuffix(err.Error(),
		"its store takes one: qits.example.org in c/go.mod; qits.wohlben.eu in a/go.mod, b/go.mod") {
		t.Errorf("two: %v", err)
	}
	names, err := SourceNamesOf(map[string][]string{"qits.wohlben.eu": {"a/go.mod"}})
	if err != nil || names.GoModulePrefix != "qits.wohlben.eu" {
		t.Errorf("one: %v %v", names, err)
	}
}

// None where the sources name the platform's own domain; six rows on another.
func TestSourceNamesAreStatedOnlyOnAnotherDomain(t *testing.T) {
	names := SourceNames{"qits.wohlben.eu"}
	if got := names.Settings("wohlben.eu"); len(got) != 0 {
		t.Errorf("on its own domain: %v", got)
	}
	if got := names.StackLines("system", "wohlben.eu"); got != "" {
		t.Errorf("stack lines on its own domain: %q", got)
	}
	want := []string{
		"qits-artifacts-goservice QITS_GO_MODULE_PREFIX",
		"qits-release QITS_GO_MODULE_PREFIX",
		"qits-system-go QITS_GO_MODULE_PREFIX",
		"qits-workspaces-goservice QITS_GO_MODULE_PREFIX",
		"qits-projects-goservice QITS_GO_MODULE_PREFIX",
		"qits-maintenance-goservice QITS_MAINTENANCE_INTERNAL_GO_PREFIXES",
	}
	if got := c1Keys(names.Settings("qits-dev.eu")); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("on another domain: %v", got)
	}
	if got := names.StackLines("system", "qits-dev.eu"); got !=
		"\n      # The sources name another domain than this platform's.\n      QITS_GO_MODULE_PREFIX: qits.wohlben.eu" {
		t.Errorf("stack lines: %q", got)
	}
}
