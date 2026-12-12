package subfetch

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// token is planted in every test URL; it must never appear in an error.
const token = "tok3nsecret42"

const userAgent = "obhod/1.2.3-test"

// publicAddr is the documentation address the fake resolver returns by default.
var publicAddr = netip.MustParseAddr("203.0.113.10")

// fakeResolver records every name it is asked about.
type fakeResolver struct {
	mu    sync.Mutex
	calls []string
	addrs map[string][]netip.Addr // per host; publicAddr when missing
	fail  bool
}

func (r *fakeResolver) LookupIP(_ context.Context, host string) ([]netip.Addr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, host)
	if r.fail {
		return nil, fmt.Errorf("lookup %s: no such host", host)
	}
	if a, ok := r.addrs[host]; ok {
		return a, nil
	}
	return []netip.Addr{publicAddr}, nil
}

func (r *fakeResolver) hosts() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

// fakeDialer records every address it is given and connects to the test
// server whatever the address is.
type fakeDialer struct {
	mu     sync.Mutex
	target string
	calls  []string
	refuse map[string]bool // addresses that fail to connect
}

func (d *fakeDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	d.mu.Lock()
	d.calls = append(d.calls, addr)
	refuse := d.refuse[addr] || d.target == ""
	target := d.target
	d.mu.Unlock()
	if refuse {
		return nil, fmt.Errorf("dial %s %s: connection refused", network, addr)
	}
	var nd net.Dialer
	return nd.DialContext(ctx, "tcp", target)
}

func (d *fakeDialer) addrs() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.calls...)
}

type env struct {
	srv      *httptest.Server
	dialer   *fakeDialer
	resolver *fakeResolver
	fetcher  *Fetcher
}

// newEnv starts a TLS test server and a Fetcher wired to it through fakes.
func newEnv(t *testing.T, h http.Handler, mod func(*Options)) *env {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	e := &env{
		srv:      srv,
		dialer:   &fakeDialer{target: srv.Listener.Addr().String()},
		resolver: &fakeResolver{},
	}
	o := Options{Dialer: e.dialer, Resolver: e.resolver, UserAgent: userAgent, RootCAs: pool}
	if mod != nil {
		mod(&o)
	}
	f, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	e.fetcher = f
	return e
}

// subURL is a subscription URL on a name the test certificate covers, with
// the token in the host, path and query.
func subURL(path string) string {
	return "https://" + token + ".example.com" + path + "?token=" + token
}

// checkNoLeak fails when err (in any formatting) holds the token or is a
// transport error.
func checkNoLeak(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	for _, s := range []string{err.Error(), fmt.Sprintf("%v", err), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err)} {
		if strings.Contains(strings.ToLower(s), token) {
			t.Errorf("error leaks the URL token: %q", s)
		}
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		t.Errorf("error is or wraps *url.Error: %T", err)
	}
	if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) &&
		!errors.Is(err, ErrInvalidURL) && !errors.Is(err, ErrEncryptedURL) {
		if _, ok := err.(*Error); !ok {
			t.Errorf("error is %T, want *Error", err)
		}
	}
}

func gzipBytes(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

const sampleList = "vless://00000000-0000-0000-0000-000000000000@example.com:443?security=tls#one\n" +
	"trojan://00000000-0000-0000-0000-000000000000@example.com:443#two\n"

func TestFetchBodies(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString([]byte(sampleList))
	cases := []struct {
		name string
		h    http.HandlerFunc
		want string
	}{
		{"plain", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(sampleList)) }, sampleList},
		{"base64", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(b64)) }, b64},
		{"gzip", func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Accept-Encoding") != "gzip" {
				http.Error(w, "no gzip", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Encoding", "gzip")
			w.Write(gzipBytes(t, []byte(sampleList)))
		}, sampleList},
		{"empty", func(w http.ResponseWriter, _ *http.Request) {}, ""},
		{"exactly the limit", func(w http.ResponseWriter, _ *http.Request) {
			w.Write(bytes.Repeat([]byte("a"), MaxBodyBytes))
		}, strings.Repeat("a", MaxBodyBytes)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, c.h, nil)
			resp, err := e.fetcher.Fetch(context.Background(), subURL("/sub"))
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if string(resp.Body) != c.want {
				t.Errorf("body = %d bytes, want %d", len(resp.Body), len(c.want))
			}
		})
	}
}

func TestFetchHeaderMeta(t *testing.T) {
	e := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Profile-Title", "base64:"+base64.StdEncoding.EncodeToString([]byte("My VPN\n")))
		w.Header().Set("Subscription-Userinfo", "upload=10; download=20; total=0; expire=1700000000")
		w.Header().Set("Profile-Update-Interval", "12")
		w.Header().Set("Routing", "happ://routing/should-be-ignored")
		w.Header().Set("New-Url", "https://other.example.com/")
		w.Write([]byte(sampleList))
	}), nil)
	resp, err := e.fetcher.Fetch(context.Background(), subURL("/sub"))
	if err != nil {
		t.Fatal(err)
	}
	m := resp.Meta
	if m.Title != "My VPN" {
		t.Errorf("Title = %q", m.Title)
	}
	if m.Usage == nil || m.Usage.Upload != 10 || m.Usage.Download != 20 || m.Usage.Total != 0 ||
		!m.Usage.Expire.Equal(time.Unix(1700000000, 0)) {
		t.Errorf("Usage = %+v", m.Usage)
	}
	if m.UpdateInterval != 12*time.Hour {
		t.Errorf("UpdateInterval = %v", m.UpdateInterval)
	}
	// Header priority over body lines.
	body := ParseMeta(map[string]string{"profile-title": "Body title", "profile-update-interval": "1"})
	got := m.Merge(body)
	if got.Title != "My VPN" || got.UpdateInterval != 12*time.Hour {
		t.Errorf("Merge = %+v", got)
	}
	// Only one request: new-url is never followed.
	if n := len(e.dialer.addrs()); n != 1 {
		t.Errorf("dials = %d, want 1", n)
	}
}

func TestFetchFailureCodes(t *testing.T) {
	bomb := gzipBytes(t, make([]byte, 4*MaxBodyBytes))
	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
	}
	cases := []struct {
		name string
		h    http.HandlerFunc
		mod  func(*Options)
		env  func(*env)
		url  string
		want string
	}{
		{name: "403", h: status(403), want: CodeHTTPStatus},
		{name: "404", h: status(404), want: CodeHTTPStatus},
		{name: "500", h: status(500), want: CodeHTTPStatus},
		{name: "204", h: status(204), want: CodeHTTPStatus},
		{name: "redirect without location", h: status(302), want: CodeHTTPStatus},
		{name: "encrypt-tag", h: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Encrypt-Tag", "x")
			w.Write([]byte("opaque"))
		}, want: CodeEncrypted},
		{name: "body over the limit", h: func(w http.ResponseWriter, _ *http.Request) {
			w.Write(bytes.Repeat([]byte("a"), MaxBodyBytes+1))
		}, want: CodeTooLarge},
		{name: "gzip bomb", h: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			w.Write(bomb)
		}, want: CodeTooLarge},
		{name: "headers over the limit", h: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-Big", strings.Repeat("a", MaxHeaderBytes+1024))
		}, want: CodeTooLarge},
		{name: "untrusted certificate", h: status(200), mod: func(o *Options) { o.RootCAs = x509.NewCertPool() }, want: CodeTLS},
		{name: "certificate for another name", h: status(200),
			url: "https://" + token + ".example.org/sub?token=" + token, want: CodeTLS},
		{name: "resolver failure", h: status(200), env: func(e *env) { e.resolver.fail = true }, want: CodeNetwork},
		{name: "resolver returns nothing", h: status(200), env: func(e *env) {
			e.resolver.addrs = map[string][]netip.Addr{token + ".example.com": nil}
		}, want: CodeNetwork},
		{name: "connection refused", h: status(200), env: func(e *env) { e.dialer.target = "" }, want: CodeNetwork},
		{name: "host resolves to a private address", h: status(200), env: func(e *env) {
			e.resolver.addrs = map[string][]netip.Addr{token + ".example.com": {netip.MustParseAddr("192.168.1.1"), netip.MustParseAddr("::ffff:127.0.0.1")}}
		}, want: CodeBlockedAddress},
		{name: "corrupt gzip", h: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			w.Write([]byte("not gzip at all"))
		}, want: CodeNetwork},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, c.h, c.mod)
			if c.env != nil {
				c.env(e)
			}
			u := c.url
			if u == "" {
				u = subURL("/sub")
			}
			resp, err := e.fetcher.Fetch(context.Background(), u)
			if got := CodeOf(err); got != c.want {
				t.Fatalf("code = %q (%v), want %q", got, err, c.want)
			}
			if resp.Body != nil {
				t.Errorf("body returned on failure")
			}
			checkNoLeak(t, err)
		})
	}
}

func TestFetchNotTLS(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	t.Cleanup(srv.Close)
	f, err := New(Options{Dialer: &fakeDialer{target: srv.Listener.Addr().String()}, Resolver: &fakeResolver{}, UserAgent: userAgent})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.Fetch(context.Background(), subURL("/sub"))
	if CodeOf(err) != CodeTLS {
		t.Fatalf("code = %q (%v), want tls", CodeOf(err), err)
	}
	checkNoLeak(t, err)
}

func TestFetchTimeout(t *testing.T) {
	release := make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	})
	slowBody := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("partial"))
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-release:
		}
	})
	t.Run("headers", func(t *testing.T) {
		e := newEnv(t, h, func(o *Options) { o.Timeout = 200 * time.Millisecond })
		start := time.Now()
		_, err := e.fetcher.Fetch(context.Background(), subURL("/sub"))
		if CodeOf(err) != CodeNetwork {
			t.Fatalf("code = %q (%v), want network", CodeOf(err), err)
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("timeout took %v", d)
		}
		checkNoLeak(t, err)
	})
	t.Run("body", func(t *testing.T) {
		e := newEnv(t, slowBody, func(o *Options) { o.Timeout = 200 * time.Millisecond })
		_, err := e.fetcher.Fetch(context.Background(), subURL("/sub"))
		if CodeOf(err) != CodeNetwork {
			t.Fatalf("code = %q (%v), want network", CodeOf(err), err)
		}
		checkNoLeak(t, err)
	})
	t.Run("caller deadline", func(t *testing.T) {
		e := newEnv(t, h, nil)
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		_, err := e.fetcher.Fetch(ctx, subURL("/sub"))
		if err != context.DeadlineExceeded {
			t.Fatalf("err = %v, want context.DeadlineExceeded", err)
		}
		if CodeOf(err) != "" {
			t.Errorf("CodeOf(ctx error) = %q", CodeOf(err))
		}
	})
	t.Run("caller cancel", func(t *testing.T) {
		e := newEnv(t, h, nil)
		ctx, cancel := context.WithCancel(context.Background())
		go func() { time.Sleep(50 * time.Millisecond); cancel() }()
		_, err := e.fetcher.Fetch(ctx, subURL("/sub"))
		if err != context.Canceled {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	})
	close(release)
}

// hopHandler serves /r/N by redirecting to /r/N-1 on host hopN.example.com,
// and /r/0 with the list. It records the Referer and User-Agent of each hop.
type hopHandler struct {
	mu       sync.Mutex
	referers []string
	agents   []string
}

func (h *hopHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	h.referers = append(h.referers, r.Header.Get("Referer"))
	h.agents = append(h.agents, r.Header.Get("User-Agent"))
	h.mu.Unlock()
	n, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/r/"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if n == 0 {
		w.Write([]byte(sampleList))
		return
	}
	next := fmt.Sprintf("https://hop%d.example.com/r/%d?token=%s", n-1, n-1, token)
	http.Redirect(w, r, next, http.StatusFound)
}

func TestFetchRedirects(t *testing.T) {
	for _, n := range []int{1, 3, 4} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			h := &hopHandler{}
			e := newEnv(t, h, nil)
			resp, err := e.fetcher.Fetch(context.Background(), subURL("/r/"+strconv.Itoa(n)))
			if n <= MaxRedirects {
				if err != nil {
					t.Fatalf("Fetch: %v", err)
				}
				if string(resp.Body) != sampleList {
					t.Errorf("body = %q", resp.Body)
				}
			} else if CodeOf(err) != CodeHTTPStatus {
				t.Fatalf("code = %q (%v), want http_status", CodeOf(err), err)
			}
			checkNoLeak(t, err)
			h.mu.Lock()
			defer h.mu.Unlock()
			wantHops := n + 1
			if n > MaxRedirects {
				wantHops = MaxRedirects + 1
			}
			if len(h.referers) != wantHops {
				t.Errorf("hops = %d, want %d", len(h.referers), wantHops)
			}
			for i := range h.referers {
				if h.referers[i] != "" {
					t.Errorf("hop %d sent Referer %q", i, h.referers[i])
				}
				if h.agents[i] != userAgent {
					t.Errorf("hop %d User-Agent = %q", i, h.agents[i])
				}
			}
			// Every hop's name went through the fake resolver.
			hosts := e.resolver.hosts()
			if len(hosts) != wantHops {
				t.Errorf("resolver calls = %v, want %d", hosts, wantHops)
			}
			for i := 1; i < len(hosts); i++ {
				if want := fmt.Sprintf("hop%d.example.com", n-i); hosts[i] != want {
					t.Errorf("resolver call %d = %q, want %q", i, hosts[i], want)
				}
			}
		})
	}
}

func TestFetchRedirectRefused(t *testing.T) {
	cases := []struct {
		name     string
		location string
		addrs    map[string][]netip.Addr
		want     string
	}{
		{"to http", "http://example.com/sub?token=" + token, nil, CodeHTTPStatus},
		{"to another scheme", "ftp://example.com/sub?token=" + token, nil, CodeHTTPStatus},
		{"with user info", "https://" + token + ":x@example.com/sub", nil, CodeHTTPStatus},
		{"to a loopback literal", "https://127.0.0.1/sub?token=" + token, nil, CodeBlockedAddress},
		{"to a mapped private literal", "https://[::ffff:10.0.0.1]/sub?token=" + token, nil, CodeBlockedAddress},
		{"to a name on the LAN", "https://lan.example.com/sub?token=" + token,
			map[string][]netip.Addr{"lan.example.com": {netip.MustParseAddr("192.168.1.10")}}, CodeBlockedAddress},
		{"to a FakeIP name", "https://fake.example.com/sub?token=" + token,
			map[string][]netip.Addr{"fake.example.com": {netip.MustParseAddr("198.18.0.5"), netip.MustParseAddr("fd00::1")}}, CodeBlockedAddress},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/start" {
					w.Header().Set("Location", c.location)
					w.WriteHeader(http.StatusFound)
					return
				}
				w.Write([]byte(sampleList))
			}), nil)
			e.resolver.addrs = c.addrs
			_, err := e.fetcher.Fetch(context.Background(), subURL("/start"))
			if CodeOf(err) != c.want {
				t.Fatalf("code = %q (%v), want %q", CodeOf(err), err, c.want)
			}
			checkNoLeak(t, err)
			// Only the first hop was dialed; nothing was dialed for the refused one.
			if got := e.dialer.addrs(); len(got) != 1 || got[0] != "203.0.113.10:443" {
				t.Errorf("dials = %v, want only the first hop", got)
			}
		})
	}
}

func TestFetchRequestHeaders(t *testing.T) {
	var got http.Header
	e := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}), nil)
	if _, err := e.fetcher.Fetch(context.Background(), subURL("/sub")); err != nil {
		t.Fatal(err)
	}
	if got.Get("User-Agent") != userAgent {
		t.Errorf("User-Agent = %q", got.Get("User-Agent"))
	}
	if got.Get("Accept") != "*/*" {
		t.Errorf("Accept = %q", got.Get("Accept"))
	}
	if got.Get("Accept-Encoding") != "gzip" {
		t.Errorf("Accept-Encoding = %q", got.Get("Accept-Encoding"))
	}
	for name := range got {
		switch name {
		case "User-Agent", "Accept", "Accept-Encoding", "Connection":
		default:
			t.Errorf("unexpected request header %s: %q", name, got.Get(name))
		}
	}
	for _, name := range []string{"X-Hwid", "X-Device-Os", "X-Device-Model", "Referer", "Cookie", "Authorization"} {
		if got.Get(name) != "" {
			t.Errorf("%s sent", name)
		}
	}
}

func TestFetchIgnoresProxyEnv(t *testing.T) {
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY"} {
		t.Setenv(k, "http://proxy.example.com:3128")
	}
	t.Setenv("NO_PROXY", "")
	e := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		w.Write([]byte(sampleList))
	}), nil)
	resp, err := e.fetcher.Fetch(context.Background(), subURL("/sub"))
	if err != nil {
		t.Fatal(err)
	}
	if string(resp.Body) != sampleList {
		t.Errorf("body = %q", resp.Body)
	}
	if hosts := e.resolver.hosts(); len(hosts) != 1 || hosts[0] != token+".example.com" {
		t.Errorf("resolver calls = %v", hosts)
	}
	if got := e.dialer.addrs(); len(got) != 1 || got[0] != "203.0.113.10:443" {
		t.Errorf("dials = %v", got)
	}
}

func TestFetchUsesResolver(t *testing.T) {
	e := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(sampleList))
	}), nil)
	host := token + ".example.com"
	e.resolver.addrs = map[string][]netip.Addr{host: {
		netip.MustParseAddr("10.1.2.3"),         // blocked, never dialed
		netip.MustParseAddr("203.0.113.1"),      // refused
		netip.MustParseAddr("::ffff:192.0.2.7"), // dialed as IPv4
		netip.MustParseAddr("2001:db8::9"),      // not reached
	}}
	e.dialer.refuse = map[string]bool{"203.0.113.1:8443": true}
	u := "https://" + host + ":8443/sub?token=" + token
	if _, err := e.fetcher.Fetch(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	if hosts := e.resolver.hosts(); len(hosts) != 1 || hosts[0] != host {
		t.Errorf("resolver calls = %v", hosts)
	}
	want := []string{"203.0.113.1:8443", "192.0.2.7:8443"}
	if got := e.dialer.addrs(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("dials = %v, want %v", got, want)
	}

	// An IP-literal host is dialed as is, without a lookup.
	e2 := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}), nil)
	_, err := e2.fetcher.Fetch(context.Background(), "https://203.0.113.5/sub?token="+token)
	checkNoLeak(t, err)
	if hosts := e2.resolver.hosts(); len(hosts) != 0 {
		t.Errorf("resolver called for an IP literal: %v", hosts)
	}
	if got := e2.dialer.addrs(); len(got) != 1 || got[0] != "203.0.113.5:443" {
		t.Errorf("dials = %v", got)
	}
}

func TestFetchInvalidURL(t *testing.T) {
	e := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}), nil)
	for _, u := range []string{
		"http://example.com/sub?token=" + token,
		"https://" + token + ":pw@example.com/sub",
		"https://127.0.0.1/sub?token=" + token,
		"happ://crypt4/" + token,
		"https://example.com/" + strings.Repeat(token, MaxURLBytes/len(token)+1),
	} {
		_, err := e.fetcher.Fetch(context.Background(), u)
		if !errors.Is(err, ErrInvalidURL) && !errors.Is(err, ErrEncryptedURL) {
			t.Errorf("Fetch err = %v, want a CheckURL error", err)
		}
		checkNoLeak(t, err)
	}
	if n := len(e.dialer.addrs()) + len(e.resolver.hosts()); n != 0 {
		t.Errorf("network used for invalid URLs: %d calls", n)
	}
}

func TestNew(t *testing.T) {
	ok := Options{Dialer: &fakeDialer{}, Resolver: &fakeResolver{}, UserAgent: userAgent}
	if _, err := New(ok); err != nil {
		t.Fatalf("New: %v", err)
	}
	for name, mod := range map[string]func(*Options){
		"no dialer":     func(o *Options) { o.Dialer = nil },
		"no resolver":   func(o *Options) { o.Resolver = nil },
		"no user agent": func(o *Options) { o.UserAgent = "" },
	} {
		o := ok
		mod(&o)
		if _, err := New(o); err == nil {
			t.Errorf("%s: New succeeded", name)
		}
	}
	f, _ := New(ok)
	if f.client.Timeout != DefaultTimeout {
		t.Errorf("default timeout = %v", f.client.Timeout)
	}
	tr := f.client.Transport.(*http.Transport)
	if tr.Proxy != nil || !tr.DisableKeepAlives || tr.MaxResponseHeaderBytes != MaxHeaderBytes ||
		tr.TLSClientConfig.InsecureSkipVerify || f.client.Jar != nil {
		t.Errorf("transport settings wrong: %+v", tr)
	}
}

func TestCodeOf(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{nil, ""},
		{&Error{Code: CodeTLS}, CodeTLS},
		{fmt.Errorf("wrapped: %w", &Error{Code: CodeEncrypted}), CodeEncrypted},
		{context.Canceled, ""},
		{context.DeadlineExceeded, ""},
		{errors.New("other"), CodeNetwork},
	}
	for _, c := range cases {
		if got := CodeOf(c.err); got != c.want {
			t.Errorf("CodeOf(%v) = %q, want %q", c.err, got, c.want)
		}
	}
	for _, code := range []string{CodeNetwork, CodeTLS, CodeHTTPStatus, CodeTooLarge, CodeBlockedAddress, CodeEncrypted, "x"} {
		if s := (&Error{Code: code}).Error(); !strings.HasPrefix(s, "subfetch: ") {
			t.Errorf("Error(%q) = %q", code, s)
		}
	}
}
