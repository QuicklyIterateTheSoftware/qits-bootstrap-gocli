package workstation

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Callback is what the idp's redirect carried.
type Callback struct {
	Code  string
	State string
	Error string
}

// LoopbackCallback is a one-use loopback callback. OAuth codes never pass through a file or a
// command line. Java: workstation.LoopbackCallback.
type LoopbackCallback struct {
	listener net.Listener
	server   *http.Server
	once     sync.Once
	done     chan Callback
}

// OpenLoopbackCallback listens on an ephemeral port of the loopback address and serves /callback.
func OpenLoopbackCallback() (*LoopbackCallback, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	c := &LoopbackCallback{listener: listener, done: make(chan Callback, 1)}
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", c.handle)
	c.server = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = c.server.Serve(listener) }()
	return c, nil
}

// RedirectURI is http://<loopback>:<port>/callback.
func (c *LoopbackCallback) RedirectURI() string {
	addr := c.listener.Addr().(*net.TCPAddr)
	host := addr.IP.String()
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return "http://" + host + ":" + strconv.Itoa(addr.Port) + "/callback"
}

// ErrCallbackTimeout is the browser not coming back in time.
var ErrCallbackTimeout = errors.New("the browser login did not come back in time")

// Await waits for the first callback, the timeout, or ctx's end.
func (c *LoopbackCallback) Await(ctx context.Context, timeout time.Duration) (Callback, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case callback := <-c.done:
		return callback, nil
	case <-timer.C:
		return Callback{}, ErrCallbackTimeout
	case <-ctx.Done():
		return Callback{}, ctx.Err()
	}
}

func (c *LoopbackCallback) handle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	query := r.URL.Query()
	// The first answer is the one that counts, as the Java CompletableFuture's first complete.
	c.once.Do(func() {
		c.done <- Callback{Code: query.Get("code"), State: query.Get("state"), Error: query.Get("error")}
	})
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("qits-bootstrap login is complete. You can close this page."))
}

// Close stops the server.
func (c *LoopbackCallback) Close() error {
	return c.server.Close()
}
