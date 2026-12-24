package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The probe is the binary's own: `qits-bootstrap http-probe <url>…` prints one
// "<status> <url> <body>" line per URL and exits 0 whatever the answers were — a refused host is
// an answer (api.ProbeMain).
func TestTheHTTPProbeIsWiredAsTheBinarysOwnSubcommand(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("short\n and  stout"))
	}))
	defer server.Close()
	var stdout, stderr bytes.Buffer

	code := run(context.Background(), []string{"http-probe", server.URL, "http://127.0.0.1:1/"}, &stdout, &stderr)

	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 2 || lines[0] != "418 "+server.URL+" short and stout" ||
		!strings.HasPrefix(lines[1], "0 http://127.0.0.1:1/ ") {
		t.Fatalf("lines: %q", lines)
	}
}
