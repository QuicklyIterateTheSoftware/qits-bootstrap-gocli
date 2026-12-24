//go:build port_rest

package phases

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// hostShParses is `sh -n` over a script: the cheapest thing that reads it the way the host will.
func hostShParses(t *testing.T, script string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "script.sh")
	if err := os.WriteFile(file, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("/bin/sh", "-n", file).CombinedOutput()
	if err != nil {
		t.Fatalf("sh -n: %v\n%s\n%s", err, out, script)
	}
}

// hostContainsAll fails for every want text is missing.
func hostContainsAll(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q", want)
		}
	}
}

// hostGolden is the Java script()'s own output, byte for byte: testdata/<name> was printed by the
// Java class at c5916e0.
func hostGolden(t *testing.T, name, got string) {
	t.Helper()
	want, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("the script differs from the Java one\n--- java\n%s\n--- go\n%s", want, got)
	}
}

// hostSubsequence is assertj's containsSubsequence: every want, in order, not necessarily adjacent.
func hostSubsequence(t *testing.T, argv []string, wants ...string) {
	t.Helper()
	at := 0
	for _, word := range argv {
		if at < len(wants) && word == wants[at] {
			at++
		}
	}
	if at < len(wants) {
		t.Errorf("%q does not contain the subsequence %q", argv, wants)
	}
}
