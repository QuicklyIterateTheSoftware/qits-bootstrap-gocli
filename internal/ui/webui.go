package ui

import (
	"qits.wohlben.eu/qits-bootstrap-gocli/internal/web"
)

// The browser view of a run is two halves. The state half is StateUi over a BootState (Java:
// WebUi): it draws nothing itself, it keeps the run's state where the HTTP layer can serve it, so
// a page at http://127.0.0.1:8480 shows the same phases, the same wait and the same tail as the
// terminal does. It sits BESIDE the terminal display rather than instead of it — see CompositeUi.
// A boot that nobody watches in a browser costs one bounded ring of lines.
//
// The server half is this file: web.Listen over the PUBLISHED state, whichever run that is — the
// Java CLI's Quarkus served BootState.published() the same way, from the moment the process
// started, whether or not a WebUi was ever made.

// PublishedSource is the published BootState as the web package reads it.
type PublishedSource struct{}

// Current is the published state. Two answers for the same run compare equal (the value holds
// the pointer), which is how the stream tells a new run from the same one.
func (PublishedSource) Current() web.State { return webState{PublishedState()} }

// ReaderJoined counts a browser reading the stream.
func (PublishedSource) ReaderJoined() { ReaderJoined() }

// ReaderLeft counts one leaving.
func (PublishedSource) ReaderLeft() { ReaderLeft() }

type webState struct{ s *BootState }

func (w webState) SnapshotJSON() string                 { return w.s.SnapshotJSON() }
func (w webState) Seq() int64                           { return w.s.Seq() }
func (w webState) HasEverythingAfter(cursor int64) bool { return w.s.HasEverythingAfter(cursor) }
func (w webState) Since(cursor int64) []web.Event {
	events := w.s.Since(cursor)
	out := make([]web.Event, len(events))
	for i, e := range events {
		out[i] = web.Event{Seq: e.Seq, Type: e.Type, JSON: e.JSON}
	}
	return out
}

// ServeWeb binds the browser view's port now and serves the published state on it. Java: the
// Quarkus HTTP server, bound at process start when quarkus.http.host-enabled
// (${qits.web-bind:false}) said so.
func ServeWeb(host string, port int) (*web.Server, error) {
	return web.Listen(host, port, PublishedSource{})
}

// servedUi is a display that also owns the browser view's server: the server stops after the
// display has closed, so WebUi's drain (StateUi.Close) still has a server to drain through.
type servedUi struct {
	Ui
	server *web.Server
}

func (s servedUi) Close() {
	s.Ui.Close()
	_ = s.server.Close()
}
