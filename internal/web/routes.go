// Package web is the browser view's server: the three routes and the one page they serve. It
// draws nothing and keeps nothing; the run's state is the ui package's BootState, reached
// through Source so this package imports nothing of the program. Java: web.WebRoutes, web.WebPage
// and the Quarkus HTTP server application.properties bound.
package web

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Event is one change, ready to send. Java: BootState.Event.
type Event struct {
	Seq  int64
	Type string
	JSON string
}

// State is what the routes read of the run: a snapshot, and the changes after a cursor.
type State interface {
	SnapshotJSON() string
	Seq() int64
	// HasEverythingAfter is whether the ring still holds every change after cursor.
	HasEverythingAfter(cursor int64) bool
	Since(cursor int64) []Event
}

// Source is the state the process publishes. Current may answer a different State over the
// run's life (a new run replaces the published one), and the stream sends a fresh snapshot when
// it does — so two Currents of the same run must compare equal.
type Source interface {
	Current() State
	// ReaderJoined and ReaderLeft count the browsers reading the stream: the closing display
	// waits a moment while one is connected.
	ReaderJoined()
	ReaderLeft()
}

// pollInterval is how often a connection looks for new events. Below what an eye can see.
const pollInterval = 250 * time.Millisecond

// heartbeat is a comment on a quiet connection, so a proxy in the middle does not decide it is
// dead.
const heartbeat = 15 * time.Second

// Handler is the three doors of the browser view:
//
//	GET /            the page, one self-contained file
//	GET /events      the run as it happens, server-sent events
//	GET /state.json  the same state in one answer, for curl
//
// A connection is served by its own ticker rather than by the boot goroutine writing into it: the
// engine only ever appends to the state, and each connection drains what is new every quarter
// second. Nothing the browser does can slow the boot down, and no response is touched from a
// goroutine that does not own it.
func Handler(source Source) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", page)
	mux.HandleFunc("GET /state.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json;charset=UTF-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(source.Current().SnapshotJSON()))
	})
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
		events(w, r, source, pollInterval)
	})
	return mux
}

func page(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html;charset=UTF-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(HTML))
}

func events(w http.ResponseWriter, r *http.Request, source Source, poll time.Duration) {
	flusher, _ := w.(http.Flusher)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream;charset=UTF-8")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("Connection", "keep-alive")
	// A proxy that buffers turns a live view into a page that arrives when the run is over.
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	source.ReaderJoined()
	defer source.ReaderLeft()
	state := source.Current()
	cursor := state.Seq()
	seen := state
	write := func(text string) bool {
		if _, err := w.Write([]byte(text)); err != nil {
			return false
		}
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}
	if !write(frame("snapshot", state.SnapshotJSON())) {
		return
	}
	lastWrite := time.Now()

	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
		}
		// A reader the network cannot keep up with blocks this goroutine's write, not the boot;
		// the state it missed is still in the ring, or it gets a fresh snapshot.
		current := source.Current()
		var out strings.Builder
		if current != seen || !current.HasEverythingAfter(cursor) {
			seen = current
			cursor = current.Seq()
			out.WriteString(frame("snapshot", current.SnapshotJSON()))
		} else {
			for _, event := range current.Since(cursor) {
				out.WriteString(frame(event.Type, event.JSON))
				cursor = event.Seq
			}
		}
		if out.Len() == 0 && time.Since(lastWrite) >= heartbeat {
			out.WriteString(": still here\n\n")
		}
		if out.Len() > 0 {
			if !write(out.String()) {
				return
			}
			lastWrite = time.Now()
		}
	}
}

func frame(kind, json string) string {
	return "event: " + kind + "\ndata: " + json + "\n\n"
}

// Server is the browser view's listener.
type Server struct {
	listener net.Listener
	server   *http.Server
	done     chan struct{}
}

// Listen BINDS THE PORT NOW, before it returns, and serves on a goroutine of its own.
//
// The browser view's port is bound before the boot starts, so a port in use ends the run (the
// Java CLI's Quarkus said "Port 8480 seems to be in use"). QITS_WEB_PORT moves it, QITS_WEB=0
// stops it binding at all. Two runs at once need one of the two.
func Listen(host string, port int, source Source) (*Server, error) {
	address := net.JoinHostPort(host, strconv.Itoa(port))
	listener, err := net.Listen("tcp", address)
	if err != nil {
		if errors.Is(err, syscall.EADDRINUSE) {
			return nil, fmt.Errorf("Port %d seems to be in use by another process. Another "+
				"qits-bootstrap may already be running, or the port is used by another "+
				"application (QITS_WEB_PORT moves it, QITS_WEB=0 turns the browser view off)", port)
		}
		return nil, fmt.Errorf("the browser view cannot listen on %s: %w", address, err)
	}
	s := &Server{
		listener: listener,
		// No write timeout: /events is a stream that lasts the whole run.
		server: &http.Server{Handler: Handler(source), ReadHeaderTimeout: 10 * time.Second},
		done:   make(chan struct{}),
	}
	go func() {
		defer close(s.done)
		_ = s.server.Serve(listener)
	}()
	return s, nil
}

// Addr is where it listens — the real port when it was asked for port 0.
func (s *Server) Addr() net.Addr { return s.listener.Addr() }

// Close stops listening and drops every open stream.
func (s *Server) Close() error {
	err := s.server.Close()
	<-s.done
	return err
}
