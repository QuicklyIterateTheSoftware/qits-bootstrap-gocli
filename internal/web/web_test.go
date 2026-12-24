package web

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeState is a run whose changes the test appends.
type fakeState struct {
	mu       sync.Mutex
	snapshot string
	events   []Event
	oldest   int64
}

func (f *fakeState) SnapshotJSON() string { f.mu.Lock(); defer f.mu.Unlock(); return f.snapshot }
func (f *fakeState) Seq() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.events) == 0 {
		return 0
	}
	return f.events[len(f.events)-1].Seq
}
func (f *fakeState) HasEverythingAfter(cursor int64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return cursor >= f.oldest
}
func (f *fakeState) Since(cursor int64) []Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Event
	for _, e := range f.events {
		if e.Seq > cursor {
			out = append(out, e)
		}
	}
	return out
}
func (f *fakeState) add(e Event) { f.mu.Lock(); defer f.mu.Unlock(); f.events = append(f.events, e) }

type fakeSource struct {
	state   atomic.Pointer[fakeState]
	readers atomic.Int64
}

func (s *fakeSource) Current() State { return s.state.Load() }
func (s *fakeSource) ReaderJoined()  { s.readers.Add(1) }
func (s *fakeSource) ReaderLeft()    { s.readers.Add(-1) }

func newSource(snapshot string) *fakeSource {
	s := &fakeSource{}
	s.state.Store(&fakeState{snapshot: snapshot})
	return s
}

// The page is the Java constant, byte for byte: testdata/page.html is WebPage.HTML as javac
// compiled it.
func TestThePageIsTheJavaPageByteForByte(t *testing.T) {
	want, err := os.ReadFile("testdata/page.html")
	if err != nil {
		t.Fatal(err)
	}
	if HTML != string(want) {
		t.Fatalf("the page differs from testdata/page.html (%d bytes against %d)", len(HTML), len(want))
	}
}

func get(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	response, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	return response, string(body)
}

// WebViewTest.thePageIsOneSelfContainedFile.
func TestThePageIsOneSelfContainedFile(t *testing.T) {
	server := httptest.NewServer(Handler(newSource("{}")))
	defer server.Close()
	response, html := get(t, server.URL+"/")
	if response.StatusCode != 200 {
		t.Fatalf("status %d", response.StatusCode)
	}
	if ct := response.Header.Get("Content-Type"); ct != "text/html;charset=UTF-8" {
		t.Errorf("content type %q", ct)
	}
	for _, want := range []string{"<title>qits-bootstrap</title>", `id="phases"`, `id="tail"`,
		// The lower half is two columns: the step's output and what the platform announced.
		`id="events"`, "es.addEventListener('ev'", "new EventSource('events')"} {
		if !strings.Contains(html, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	// Nothing to fetch: no page of a bootstrap may depend on a network it is bootstrapping.
	for _, banned := range []string{"//cdn", `src="http`, `href="http`} {
		if strings.Contains(html, banned) {
			t.Errorf("the page holds %q", banned)
		}
	}
}

// WebViewTest.theSnapshotIsServedForCurl, over a fake state: the snapshot's own fields are
// BootState's, and the ui package's test reads them through this server.
func TestTheSnapshotIsServedForCurl(t *testing.T) {
	server := httptest.NewServer(Handler(newSource(`{"seq":3}`)))
	defer server.Close()
	response, body := get(t, server.URL+"/state.json")
	if response.StatusCode != 200 || body != `{"seq":3}` {
		t.Fatalf("status %d, body %q", response.StatusCode, body)
	}
	if ct := response.Header.Get("Content-Type"); ct != "application/json;charset=UTF-8" {
		t.Errorf("content type %q", ct)
	}
	if cc := response.Header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("cache control %q", cc)
	}
}

func TestOnlyTheThreeDoorsAnswer(t *testing.T) {
	server := httptest.NewServer(Handler(newSource("{}")))
	defer server.Close()
	for _, path := range []string{"/idp/token", "/index.html", "/state.json/x"} {
		if response, _ := get(t, server.URL+path); response.StatusCode != 404 {
			t.Errorf("%s answered %d", path, response.StatusCode)
		}
	}
	response, err := http.Post(server.URL+"/", "text/plain", strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST / answered %d", response.StatusCode)
	}
}

// readFrames reads n SSE frames (blank-line separated) from the stream.
func readFrames(t *testing.T, r *bufio.Reader, n int) []string {
	t.Helper()
	var frames []string
	var current strings.Builder
	for len(frames) < n {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("after %v: %v", frames, err)
		}
		if line == "\n" {
			frames = append(frames, current.String())
			current.Reset()
			continue
		}
		current.WriteString(line)
	}
	return frames
}

// The stream: one snapshot, then only the changes; a fresh snapshot when the published run
// changes; and a reader is counted while it is connected.
func TestTheStreamIsASnapshotThenTheChanges(t *testing.T) {
	source := newSource(`{"n":1}`)
	server := httptest.NewServer(Handler(source))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, "GET", server.URL+"/events", nil)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	for header, want := range map[string]string{
		"Content-Type":      "text/event-stream;charset=UTF-8",
		"Cache-Control":     "no-cache, no-transform",
		"X-Accel-Buffering": "no",
	} {
		if got := response.Header.Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	reader := bufio.NewReader(response.Body)
	if got := readFrames(t, reader, 1); got[0] != "event: snapshot\ndata: {\"n\":1}\n" {
		t.Fatalf("first frame %q", got[0])
	}
	if source.readers.Load() != 1 {
		t.Errorf("readers %d", source.readers.Load())
	}
	source.state.Load().add(Event{Seq: 1, Type: "out", JSON: `{"line":"a"}`})
	source.state.Load().add(Event{Seq: 2, Type: "ev", JSON: `{"line":"b"}`})
	got := readFrames(t, reader, 2)
	if got[0] != "event: out\ndata: {\"line\":\"a\"}\n" || got[1] != "event: ev\ndata: {\"line\":\"b\"}\n" {
		t.Fatalf("changes %q", got)
	}
	source.state.Store(&fakeState{snapshot: `{"n":2}`})
	if got := readFrames(t, reader, 1); got[0] != "event: snapshot\ndata: {\"n\":2}\n" {
		t.Fatalf("a new run's frame %q", got[0])
	}
	cancel()
	deadline := time.Now().Add(5 * time.Second)
	for source.readers.Load() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if source.readers.Load() != 0 {
		t.Errorf("a reader that left is still counted")
	}
}

// A reader that fell behind the ring gets a snapshot rather than a hole.
func TestAReaderBehindTheRingGetsASnapshot(t *testing.T) {
	source := newSource(`{"n":1}`)
	server := httptest.NewServer(Handler(source))
	defer server.Close()
	response, err := http.Get(server.URL + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	reader := bufio.NewReader(response.Body)
	readFrames(t, reader, 1)
	state := source.state.Load()
	state.mu.Lock()
	state.snapshot = `{"n":9}`
	state.oldest = 5
	state.mu.Unlock()
	if got := readFrames(t, reader, 1); got[0] != "event: snapshot\ndata: {\"n\":9}\n" {
		t.Fatalf("frame %q", got[0])
	}
}

// The port is bound before Listen returns, and a port in use is an error the run ends on.
func TestListenBindsNowAndAPortInUseIsRefused(t *testing.T) {
	server, err := Listen("127.0.0.1", 0, newSource("{}"))
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	port := server.Addr().(*net.TCPAddr).Port
	if _, err := Listen("127.0.0.1", port, newSource("{}")); err == nil ||
		!strings.Contains(err.Error(), "seems to be in use") {
		t.Fatalf("a second bind answered %v", err)
	}
	response, body := get(t, "http://"+server.Addr().String()+"/state.json")
	if response.StatusCode != 200 || body != "{}" {
		t.Fatalf("status %d body %q", response.StatusCode, body)
	}
}
