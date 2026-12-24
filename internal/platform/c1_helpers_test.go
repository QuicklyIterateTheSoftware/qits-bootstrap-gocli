package platform

import (
	"os"
	"strings"
	"sync"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/estate"
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/model"
)

// The helpers of the ComposeTemplate, DeploymentSettings and DomainTokens tests. Every name starts
// with c1 so the tests of the other classes of this package can name theirs freely.

var c1EstateOnce struct {
	sync.Once
	estate *estate.Estate
	err    error
}

// c1Estate is what the platform is made of, as the estate fixture declares it (qits-3): the Java
// tests' EstateFixture.estate().
func c1Estate(t *testing.T) *estate.Estate {
	t.Helper()
	c1EstateOnce.Do(func() {
		c1EstateOnce.estate, c1EstateOnce.err = estate.DeriveEstate(estate.Fixture("../estate/testdata/estate"))
	})
	if c1EstateOnce.err != nil {
		t.Fatal(c1EstateOnce.err)
	}
	return c1EstateOnce.estate
}

func c1ModelTokens(t *testing.T, env string) []model.Token {
	e := c1Estate(t)
	return model.ModelTokens(env, e.Repos(), e.Deploys())
}

func c1Contains(t *testing.T, label, text string, wanted ...string) {
	t.Helper()
	for _, want := range wanted {
		if !strings.Contains(text, want) {
			t.Errorf("%s: missing %q", label, want)
		}
	}
}

func c1NotContains(t *testing.T, label, text string, unwanted ...string) {
	t.Helper()
	for _, bad := range unwanted {
		if strings.Contains(text, bad) {
			t.Errorf("%s: unexpectedly contains %q", label, bad)
		}
	}
}

// c1Lines is Java's String.lines(): split on line terminators, no trailing empty line.
func c1Lines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// c1Settings is the stack file's SETTINGS, without the prose — every line that is not a comment.
func c1Settings(text string) []string {
	var settings []string
	for _, line := range c1Lines(text) {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			settings = append(settings, line)
		}
	}
	return settings
}

func c1Golden(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func c1Index(list []string, value string) int {
	for i, entry := range list {
		if entry == value {
			return i
		}
	}
	return -1
}
