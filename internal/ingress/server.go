package ingress

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// hopByHop are the headers never relayed, either way. Authorization is among them: the ingress
// holds no credential and passes none on.
var hopByHop = map[string]bool{"authorization": true, "host": true, "connection": true,
	"keep-alive": true, "proxy-authenticate": true, "proxy-authorization": true, "te": true,
	"trailer": true, "transfer-encoding": true, "upgrade": true, "forwarded": true,
	"x-forwarded-for": true, "x-forwarded-host": true, "x-forwarded-proto": true}

// Settings is what a bootstrap ingress serves.
type Settings struct {
	// Port is the plain listener's.
	Port int
	// Host is the name the TLS redirect sends a browser to.
	Host string
	// UIUpstream is the progress page this ingress fronts.
	UIUpstream *url.URL
	// TLS is the certificate pair, or nil for plain HTTP on Port.
	TLS *TLS
}

// TLS is fixed certificate paths, from the seed qits-certificates export volume.
type TLS struct {
	Port        int
	Certificate string
	Key         string
}

// Validate is the Java records' compact constructors.
func (s Settings) Validate() error {
	if s.Port < 1 || s.Port > 65535 {
		return fmt.Errorf("invalid bootstrap ingress port %d", s.Port)
	}
	if strings.TrimSpace(s.Host) == "" {
		return errors.New("a bootstrap ingress host is required")
	}
	if s.UIUpstream == nil {
		return errors.New("a bootstrap ingress UI upstream is required")
	}
	if s.TLS != nil {
		if s.TLS.Port < 1 || s.TLS.Port > 65535 || strings.TrimSpace(s.TLS.Certificate) == "" ||
			strings.TrimSpace(s.TLS.Key) == "" {
			return errors.New("a TLS bootstrap ingress needs port, certificate and key")
		}
	}
	return nil
}

// Server is a deliberately tiny streaming reverse proxy for the bootstrap window only: the
// progress page, on the public door, while the boot runs. Java: BootstrapIngressServer.
type Server struct {
	settings Settings
	policy   Policy
	client   *http.Client
	servers  []*http.Server
	wg       sync.WaitGroup
}

// NewServer checks the settings; Start binds.
func NewServer(settings Settings) (*Server, error) {
	if err := settings.Validate(); err != nil {
		return nil, err
	}
	return &Server{
		settings: settings,
		client: &http.Client{
			// The upstream is a fixed container on qits-net: no proxy from the environment, no
			// redirect followed, no decompression, and no deadline — /events lasts the whole run.
			Transport: &http.Transport{
				Proxy:              nil,
				DisableCompression: true,
				DialContext:        (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// Start binds every listener before it returns, and serves on goroutines of its own. Plain:
// the proxy on Port. TLS: a redirect on Port and the proxy on the TLS port.
func (s *Server) Start() error {
	if s.settings.TLS == nil {
		return s.listen(s.settings.Port, http.HandlerFunc(s.handle), nil)
	}
	pair, err := tls.LoadX509KeyPair(s.settings.TLS.Certificate, s.settings.TLS.Key)
	if err != nil {
		return err
	}
	if err := s.listen(s.settings.Port, http.HandlerFunc(s.redirectToTLS), nil); err != nil {
		return err
	}
	if err := s.listen(s.settings.TLS.Port, http.HandlerFunc(s.handle),
		&tls.Config{Certificates: []tls.Certificate{pair}}); err != nil {
		s.Close()
		return err
	}
	return nil
}

func (s *Server) listen(port int, handler http.Handler, config *tls.Config) error {
	listener, err := net.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		return err
	}
	if config != nil {
		listener = tls.NewListener(listener, config)
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	s.servers = append(s.servers, server)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		_ = server.Serve(listener)
	}()
	return nil
}

// rawPath is the path as the client sent it: the policy reads it undecoded, so an encoded dot
// or slash is seen for what it is.
func rawPath(r *http.Request) string {
	uri := r.RequestURI
	if !strings.HasPrefix(uri, "/") {
		return r.URL.EscapedPath()
	}
	if at := strings.IndexByte(uri, '?'); at >= 0 {
		return uri[:at]
	}
	return uri
}

func (s *Server) redirectToTLS(w http.ResponseWriter, r *http.Request) {
	if !s.policy.AllowedRoute(r.Method, rawPath(r)) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	w.Header().Set("Location", "https://"+s.settings.Host+r.RequestURI)
	w.WriteHeader(http.StatusPermanentRedirect)
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	decision := s.policy.AuthorizeProgress(r.Method, rawPath(r))
	if !decision.Permitted() {
		w.WriteHeader(decision.Status)
		return
	}
	upstream := s.settings.UIUpstream
	target := upstream.Scheme + "://" + upstream.Host + decision.Path
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	outgoing, err := http.NewRequestWithContext(r.Context(), r.Method, target, r.Body)
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	for name, values := range r.Header {
		if !hopByHop[strings.ToLower(name)] {
			outgoing.Header[name] = append([]string(nil), values...)
		}
	}
	response, err := s.client.Do(outgoing)
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	defer response.Body.Close()
	relay(w, response)
}

// relay streams the upstream's answer as it arrives: the stream is server-sent events, and a
// relay that buffered would deliver the run when it was over.
func relay(w http.ResponseWriter, upstream *http.Response) {
	for name, values := range upstream.Header {
		if !hopByHop[strings.ToLower(name)] {
			w.Header()[name] = append([]string(nil), values...)
		}
	}
	w.WriteHeader(upstream.StatusCode)
	flusher, _ := w.(http.Flusher)
	buffer := make([]byte, 32*1024)
	for {
		n, err := upstream.Body.Read(buffer)
		if n > 0 {
			if _, werr := w.Write(buffer[:n]); werr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				// The upstream broke mid-answer: drop the connection rather than end it cleanly,
				// so the browser knows it has half an answer.
				panic(http.ErrAbortHandler)
			}
			return
		}
	}
}

// Close stops every listener and drops every open stream.
func (s *Server) Close() {
	for _, server := range s.servers {
		_ = server.Close()
	}
	s.wg.Wait()
	s.client.CloseIdleConnections()
}

// Serve runs the ingress until ctx ends. Java: BootstrapIngressCommand — the process is the
// ingress, and a signal closes the server.
func Serve(ctx context.Context, settings Settings) error {
	server, err := NewServer(settings)
	if err != nil {
		return err
	}
	if err := server.Start(); err != nil {
		return err
	}
	<-ctx.Done()
	server.Close()
	return nil
}

// SettingsFromEnvironment is the ingress container's settings, from the environment file the
// lifecycle wrote. Java: BootstrapIngressCommand.call's reads.
func SettingsFromEnvironment(getenv func(string) string) (Settings, error) {
	port, err := requiredInt(getenv, "QITS_BOOTSTRAP_INGRESS_INTERNAL_PORT")
	if err != nil {
		return Settings{}, err
	}
	host, err := required(getenv, "QITS_BOOTSTRAP_INGRESS_HOST")
	if err != nil {
		return Settings{}, err
	}
	upstreamText, err := required(getenv, "QITS_BOOTSTRAP_INGRESS_UI_UPSTREAM")
	if err != nil {
		return Settings{}, err
	}
	upstream, err := url.Parse(upstreamText)
	if err != nil {
		return Settings{}, err
	}
	settings := Settings{Port: port, Host: host, UIUpstream: upstream}
	certificate := getenv("QITS_BOOTSTRAP_INGRESS_TLS_CERTIFICATE")
	key := getenv("QITS_BOOTSTRAP_INGRESS_TLS_KEY")
	if strings.TrimSpace(certificate) == "" && strings.TrimSpace(key) == "" {
		return settings, settings.Validate()
	}
	tlsPort, err := requiredInt(getenv, "QITS_BOOTSTRAP_INGRESS_TLS_PORT")
	if err != nil {
		return Settings{}, err
	}
	if certificate, err = required(getenv, "QITS_BOOTSTRAP_INGRESS_TLS_CERTIFICATE"); err != nil {
		return Settings{}, err
	}
	if key, err = required(getenv, "QITS_BOOTSTRAP_INGRESS_TLS_KEY"); err != nil {
		return Settings{}, err
	}
	settings.TLS = &TLS{Port: tlsPort, Certificate: certificate, Key: key}
	return settings, settings.Validate()
}

func required(getenv func(string) string, name string) (string, error) {
	value := getenv(name)
	if strings.TrimSpace(value) == "" {
		return "", errors.New(name + " is required")
	}
	return value, nil
}

func requiredInt(getenv func(string) string, name string) (int, error) {
	value, err := required(getenv, name)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		return 0, errors.New(name + " must be an integer")
	}
	return n, nil
}
