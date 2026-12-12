package fakesub

import (
	"bytes"
	"compress/gzip"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"time"
)

// Script is the answer for one path.
type Script struct {
	Status   int               // HTTP status; 0 means 200 (302 when Redirect is set)
	Header   map[string]string // response headers, e.g. subscription-userinfo, profile-title, encrypt-tag
	Body     []byte
	Gzip     bool          // send Body gzip-compressed with Content-Encoding: gzip
	Delay    time.Duration // wait this long before the answer (timeouts, a fetch that stays open)
	Redirect string        // a Location to send; with a 3xx Status
}

// Request is what one request showed the server.
type Request struct {
	Source      netip.Addr // the address the request came from
	SNI, Path   string
	UserAgent   string
	HeaderNames []string // canonical names, sorted, never values
	At          time.Time
}

// Server is a running fake provider.
type Server struct {
	srv  *http.Server
	ln   net.Listener
	done chan struct{}

	mu      sync.Mutex
	scripts map[string]Script
	reqs    []Request
}

// New serves HTTPS on ln with tc until Close. ln is a plain TCP listener (New wraps it in TLS).
func New(ln net.Listener, tc *tls.Config) *Server {
	s := &Server{ln: ln, scripts: map[string]Script{}, done: make(chan struct{})}
	cfg := tc.Clone()
	cfg.NextProtos = []string{"http/1.1"}
	s.srv = &http.Server{
		Handler:           http.HandlerFunc(s.handle),
		ReadHeaderTimeout: 10 * time.Second,
		// Handler delays are the script's; the connection itself gets generous limits.
		WriteTimeout: 2 * time.Minute,
		ErrorLog:     nil,
	}
	go func() {
		defer close(s.done)
		_ = s.srv.Serve(tls.NewListener(ln, cfg))
	}()
	return s
}

// Set replaces the script of path (the request path without the query). Unknown paths are 404.
func (s *Server) Set(path string, sc Script) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sc.Header != nil {
		h := make(map[string]string, len(sc.Header))
		for k, v := range sc.Header {
			h[k] = v
		}
		sc.Header = h
	}
	sc.Body = slices.Clone(sc.Body)
	s.scripts[path] = sc
}

// Requests returns the requests in arrival order (a copy). A request is logged when it arrives,
// before its Delay.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Request, len(s.reqs))
	for i, r := range s.reqs {
		r.HeaderNames = slices.Clone(r.HeaderNames)
		out[i] = r
	}
	return out
}

// Close stops the server and closes the listener. It is safe to call twice.
func (s *Server) Close() error {
	err := s.srv.Close()
	_ = s.ln.Close()
	<-s.done
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	req := Request{Path: r.URL.Path, UserAgent: r.UserAgent(), At: time.Now()}
	if ap, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
		req.Source = ap.Addr().Unmap()
	}
	if r.TLS != nil {
		req.SNI = r.TLS.ServerName
	}
	for name := range r.Header {
		req.HeaderNames = append(req.HeaderNames, name)
	}
	slices.Sort(req.HeaderNames)

	s.mu.Lock()
	s.reqs = append(s.reqs, req)
	sc, ok := s.scripts[r.URL.Path]
	s.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	if sc.Delay > 0 {
		select {
		case <-time.After(sc.Delay):
		case <-r.Context().Done():
			return
		}
	}
	status := sc.Status
	if status == 0 {
		status = http.StatusOK
		if sc.Redirect != "" {
			status = http.StatusFound
		}
	}
	for k, v := range sc.Header {
		w.Header().Set(k, v)
	}
	if sc.Redirect != "" {
		w.Header().Set("Location", sc.Redirect)
	}
	body := sc.Body
	if sc.Gzip {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		_, _ = zw.Write(body)
		_ = zw.Close()
		body = buf.Bytes()
		w.Header().Set("Content-Encoding", "gzip")
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}
