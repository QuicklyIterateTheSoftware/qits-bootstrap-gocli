package estate

import (
	"bytes"
	"os"
	"testing"
)

// TestOrderParityOnARealWrapper runs order against a real wrapper checkout, the way
// `qits-bootstrap order --wrapper <dir>` does. It is skipped unless QITS_BOOTSTRAP_PARITY_WRAPPER
// names one (its submodules materialised). With QITS_BOOTSTRAP_PARITY_GOLDEN naming a file that
// holds the Java command's stdout on the same wrapper, the two must be byte-identical; without
// it the output is logged, and written to QITS_BOOTSTRAP_PARITY_OUT when that is set.
func TestOrderParityOnARealWrapper(t *testing.T) {
	wrapper := os.Getenv("QITS_BOOTSTRAP_PARITY_WRAPPER")
	if wrapper == "" {
		t.Skip("QITS_BOOTSTRAP_PARITY_WRAPPER names no wrapper checkout")
	}
	var stdout, stderr bytes.Buffer
	code := RunOrder([]string{"--wrapper", wrapper}, &stdout, &stderr)
	if stderr.Len() > 0 {
		t.Logf("stderr:\n%s", stderr.String())
	}
	t.Logf("exit %d, stdout:\n%s", code, stdout.String())
	if out := os.Getenv("QITS_BOOTSTRAP_PARITY_OUT"); out != "" {
		if err := os.WriteFile(out, stdout.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	golden := os.Getenv("QITS_BOOTSTRAP_PARITY_GOLDEN")
	if golden == "" {
		if code != 0 && code != 2 {
			t.Fatalf("order answered %d", code)
		}
		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got := stdout.String(); got != string(want) {
		t.Fatalf("the Go order differs from the Java one\n--- java\n%s\n--- go\n%s", want, got)
	}
}
