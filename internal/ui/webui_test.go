package ui

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/config"
)

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func fetch(t *testing.T, url string) (int, string) {
	t.Helper()
	response, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(body)
}

// WebViewTest.theSnapshotIsServedForCurl: the server Create binds serves the run's own state.
func TestTheFactoryBindsTheBrowserViewAndServesTheRun(t *testing.T) {
	port := freePort(t)
	var out bytes.Buffer
	cfg := config.BootstrapConfig{Web: true, WebBind: true, WebHost: "127.0.0.1", WebPort: port, TailLines: 200}
	display, err := Create(cfg, &out, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	display.Output("[INFO] served")
	status, json := fetch(t, "http://127.0.0.1:"+itoa(port)+"/state.json")
	if status != 200 {
		t.Fatalf("status %d", status)
	}
	containsAll(t, json, `"phases":[`, `"tail":[`, `"events":[`, `"currentIndex":`, `"seq":`, "[INFO] served")
	if status, html := fetch(t, "http://127.0.0.1:"+itoa(port)+"/"); status != 200 ||
		!strings.Contains(html, "<title>qits-bootstrap</title>") {
		t.Errorf("the page: %d", status)
	}

	// A second run on the same port ends before it starts.
	if _, err := Create(cfg, &out, func(string) string { return "" }); err == nil ||
		!strings.Contains(err.Error(), "seems to be in use") {
		t.Errorf("a port in use answered %v", err)
	}

	display.Close()
	if _, err := http.Get("http://127.0.0.1:" + itoa(port) + "/state.json"); err == nil {
		t.Error("the server outlived the display")
	}
}

// QITS_WEB_BIND is what binds, not QITS_WEB: the host half runs with QITS_WEB=1 and must not
// hold the port its payload publishes.
func TestNoBindNoServer(t *testing.T) {
	port := freePort(t)
	var out bytes.Buffer
	display, err := Create(config.BootstrapConfig{Web: true, WebHost: "127.0.0.1", WebPort: port, TailLines: 200},
		&out, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	defer display.Close()
	if _, err := http.Get("http://127.0.0.1:" + itoa(port) + "/"); err == nil {
		t.Error("a process without QITS_WEB_BIND serves the browser view")
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
