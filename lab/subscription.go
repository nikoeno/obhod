//go:build linux && lab

package lab

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nikoejento/obhod/lab/fakesub"
)

// SubHost is a fake subscription provider in inet: its address (port 443), the server with its
// request log, and the subscription URL.
type SubHost struct {
	Addr   netip.AddrPort
	Server *fakesub.Server // Requests: source address, SNI, path, User-Agent, header names
	URL    string          // https://<name>/<random token>/ ; a secret of the run, never written to the report

	cert *atomic.Pointer[tls.Certificate] // what the server presents now (see setCert)
}

// path is the URL path the server's script is set for ("/<token>/").
func (h SubHost) path() string {
	i := strings.Index(h.URL[len("https://"):], "/")
	return h.URL[len("https://")+i:]
}

// token is the random part of the URL path.
func (h SubHost) token() string { return strings.Trim(h.path(), "/") }

// setCert makes the server present c from the next handshake on (a wrong or expired certificate
// for one scenario, then the right one again).
func (h SubHost) setCert(c tls.Certificate) { h.cert.Store(&c) }

// AddSubscriptionHost starts a fakesub server in inet on its own address (from the sites range),
// with a test-CA certificate for name, and adds name to the DoH zone and the resolvers. The
// subscription URL is https://<name>/<random token>/; the token is a run-local secret the leak
// sweep looks for. The server has no script yet: set one with Server.Set on the URL's path.
func (l *Lab) AddSubscriptionHost(name string) SubHost {
	l.t.Helper()
	cert, err := l.ca.Issue(name)
	l.must(err)
	return l.addSubscriptionHost(name, cert)
}

// addSubscriptionHost is AddSubscriptionHost with the first certificate given.
func (l *Lab) addSubscriptionHost(name string, cert tls.Certificate) SubHost {
	l.t.Helper()
	token, err := randHex(16)
	l.must(err)
	holder := &atomic.Pointer[tls.Certificate]{}
	holder.Store(&cert)
	tc := &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return holder.Load(), nil },
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.nextSite > siteLast {
		l.fatal("no site addresses left")
	}
	a := addr(sitePrefix + strconv.Itoa(l.nextSite))
	l.nextSite++
	l.must(l.topo.AddAddr(l.inet, "lo", netip.PrefixFrom(a, 32)))
	var srv *fakesub.Server
	var bound netip.AddrPort
	l.must(l.inet.Do(func() error {
		ln, err := net.Listen("tcp", net.JoinHostPort(a.String(), "443"))
		if err != nil {
			return err
		}
		bound = ln.Addr().(*net.TCPAddr).AddrPort()
		srv = fakesub.New(ln, tc)
		return nil
	}))
	l.addZoneLocked(a, name)
	h := SubHost{Addr: bound, Server: srv, URL: "https://" + name + "/" + token + "/", cert: holder}
	l.subHosts = append(l.subHosts, h)
	return h
}

// ShareLinks builds share links from the fake VPS's client parameters: a VLESS+Reality link to the
// tunnel inbound (named lab-vless) and a SOCKS5 link to the proxy inbound (lab-socks). Both reach
// the VPS, so a subscription made of them gives servers that really work.
func (l *Lab) ShareLinks() []string { return l.vpsP.shareLinks() }

// API calls the control API of a splitter started with the argument "--ui": RunSplitter wrote a
// token file and passed --token-file and --addr-file, API reads the address file and sends the
// Bearer token from the client namespace (loopback only). path is the request path with its
// prefix, for example /api/v1/subscriptions. body, when not nil, is marshalled as JSON. A non-2xx
// status is returned as a status, not as an error. The token is never written to a log, an error
// or a report.
func (s *Splitter) API(ctx context.Context, method, path string, body any) (status int, resp []byte, err error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, fmt.Errorf("lab: api: %w", err)
		}
		rd = bytes.NewReader(b)
	}
	req, cancel, tr, err := s.apiRequest(ctx, method, path, rd, 15*time.Second)
	if err != nil {
		return 0, nil, err
	}
	defer cancel()
	defer tr.CloseIdleConnections()
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("lab: api %s %s: %w", method, path, scrub(err, s.apiToken))
	}
	defer res.Body.Close()
	out, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return res.StatusCode, out, fmt.Errorf("lab: api %s %s: %w", method, path, err)
	}
	return res.StatusCode, out, nil
}

// apiEvents reads the control API's event stream (GET /api/v1/events) until ctx ends and returns
// everything it received (raw SSE text).
func (s *Splitter) apiEvents(ctx context.Context, into *syncBuffer) error {
	req, cancel, tr, err := s.apiRequest(ctx, http.MethodGet, "/api/v1/events", nil, 0)
	if err != nil {
		return err
	}
	defer cancel()
	defer tr.CloseIdleConnections()
	res, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, err = io.Copy(into, res.Body)
	return err
}

// apiRequest builds a request to the control API with the bearer token and a transport that dials
// from the client namespace. limit 0 means no timeout beyond ctx.
func (s *Splitter) apiRequest(ctx context.Context, method, path string, body io.Reader, limit time.Duration) (*http.Request, context.CancelFunc, *http.Transport, error) {
	if s.addrFile == "" || s.tokenFile == "" {
		return nil, nil, nil, fmt.Errorf("lab: api: the splitter was not started with --ui")
	}
	ab, err := os.ReadFile(s.addrFile)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("lab: api: no address yet: %w", err)
	}
	hostport := strings.TrimSpace(string(ab))
	if ap, err := netip.ParseAddrPort(hostport); err != nil || !ap.Addr().IsLoopback() {
		return nil, nil, nil, fmt.Errorf("lab: api: address %q is not a loopback address", hostport)
	}
	tr := &http.Transport{
		Proxy:             nil,
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			var c net.Conn
			err := s.l.cli.Do(func() error {
				var err error
				c, err = (&net.Dialer{}).DialContext(ctx, network, addr)
				return err
			})
			return c, err
		},
	}
	cancel := context.CancelFunc(func() {})
	if limit > 0 {
		ctx, cancel = context.WithTimeout(ctx, limit)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+hostport+path, body)
	if err != nil {
		cancel()
		return nil, nil, nil, fmt.Errorf("lab: api: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+s.apiToken)
	return req, cancel, tr, nil
}

// scrub removes secret from an error text (a transport error may quote a request line).
func scrub(err error, secret string) error {
	if err == nil || secret == "" || !strings.Contains(err.Error(), secret) {
		return err
	}
	return fmt.Errorf("%s", strings.ReplaceAll(err.Error(), secret, "<redacted>"))
}

// writeAPIFiles creates the token file (owner-only, a random token of 64 hex characters) and
// reserves the address file path of splitter number seq, below the lab's temp dir.
func (l *Lab) writeAPIFiles(seq int) (tokenFile, addrFile, token string) {
	l.t.Helper()
	dir := filepath.Join(l.tmp, "api-"+strconv.Itoa(seq))
	l.must(os.MkdirAll(dir, 0o700))
	token, err := randHex(32)
	l.must(err)
	tokenFile = filepath.Join(dir, "token")
	l.must(os.WriteFile(tokenFile, []byte(token), 0o600))
	return tokenFile, filepath.Join(dir, "addr"), token
}

// syncBuffer is a bytes.Buffer safe for one writer and concurrent readers.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
