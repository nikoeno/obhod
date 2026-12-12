package fakesub

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"testing"
	"time"
)

// testCert is a self-signed certificate for name, made with the standard library only (this
// package has no build tag, so it cannot use internal/lib/testca).
func testCert(t *testing.T, name string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "fakesub test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{name},
		IsCA:         true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

// start runs a server for host on loopback and returns it with a client that dials it for any name.
func start(t *testing.T, host string) (*Server, *http.Client, string) {
	t.Helper()
	cert, pool := testCert(t, host)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := New(ln, &tls.Config{Certificates: []tls.Certificate{cert}})
	t.Cleanup(func() { s.Close() })
	tr := &http.Transport{
		Proxy:             nil,
		DisableKeepAlives: true,
		TLSClientConfig:   &tls.Config{RootCAs: pool},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, ln.Addr().String())
		},
	}
	t.Cleanup(tr.CloseIdleConnections)
	// Redirects are the test's to look at.
	c := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return s, c, "https://" + host
}

func get(t *testing.T, c *http.Client, url string, hdr map[string]string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, b
}

func TestScriptedAnswer(t *testing.T) {
	s, c, base := start(t, "sub.example.test")
	s.Set("/tok/", Script{
		Header: map[string]string{"Subscription-Userinfo": "upload=1; download=2; total=3; expire=0", "Profile-Title": "Lab"},
		Body:   []byte("vless://x\n"),
	})
	resp, body := get(t, c, base+"/tok/", nil)
	if resp.StatusCode != 200 || string(body) != "vless://x\n" {
		t.Fatalf("status %d body %q", resp.StatusCode, body)
	}
	if resp.Header.Get("Subscription-Userinfo") == "" || resp.Header.Get("Profile-Title") != "Lab" {
		t.Errorf("headers = %v", resp.Header)
	}
}

func TestUnknownPathIs404AndLogged(t *testing.T) {
	s, c, base := start(t, "sub.example.test")
	resp, _ := get(t, c, base+"/nothing/", nil)
	if resp.StatusCode != 404 {
		t.Fatalf("status %d, want 404", resp.StatusCode)
	}
	if got := s.Requests(); len(got) != 1 || got[0].Path != "/nothing/" {
		t.Errorf("requests = %+v", got)
	}
}

func TestStatusAndRedirect(t *testing.T) {
	s, c, base := start(t, "sub.example.test")
	s.Set("/e/", Script{Status: 500, Body: []byte("boom")})
	s.Set("/r/", Script{Redirect: "https://other.example.test/x"})
	s.Set("/r301/", Script{Status: 301, Redirect: "/e/"})
	if resp, _ := get(t, c, base+"/e/", nil); resp.StatusCode != 500 {
		t.Errorf("/e/ status %d", resp.StatusCode)
	}
	resp, _ := get(t, c, base+"/r/", nil)
	if resp.StatusCode != 302 || resp.Header.Get("Location") != "https://other.example.test/x" {
		t.Errorf("/r/ = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if resp, _ := get(t, c, base+"/r301/", nil); resp.StatusCode != 301 || resp.Header.Get("Location") != "/e/" {
		t.Errorf("/r301/ = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestGzip(t *testing.T) {
	s, c, base := start(t, "sub.example.test")
	s.Set("/z/", Script{Gzip: true, Body: []byte("hello subscription")})
	// Ask for gzip ourselves, so the transport does not decode it.
	resp, raw := get(t, c, base+"/z/", map[string]string{"Accept-Encoding": "gzip"})
	if resp.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("Content-Encoding = %q", resp.Header.Get("Content-Encoding"))
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(zr)
	if err != nil || string(got) != "hello subscription" {
		t.Errorf("decoded %q, %v", got, err)
	}
}

func TestDelayHoldsTheAnswerButLogsAtArrival(t *testing.T) {
	s, c, base := start(t, "sub.example.test")
	s.Set("/d/", Script{Delay: 400 * time.Millisecond, Body: []byte("late")})
	done := make(chan struct{})
	start := time.Now()
	go func() {
		defer close(done)
		get(t, c, base+"/d/", nil)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for len(s.Requests()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the request was not logged")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case <-done:
		t.Fatal("answered before the delay")
	default:
	}
	<-done
	if time.Since(start) < 400*time.Millisecond {
		t.Errorf("answer after %v, want at least the delay", time.Since(start))
	}
}

func TestRequestLogHasNamesNotValues(t *testing.T) {
	s, c, base := start(t, "sub.example.test")
	s.Set("/l/", Script{Body: []byte("x")})
	get(t, c, base+"/l/?q=1", map[string]string{"User-Agent": "obhod/test", "X-Marker": "must-not-be-logged"})
	reqs := s.Requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v", reqs)
	}
	r := reqs[0]
	if r.Path != "/l/" || r.UserAgent != "obhod/test" || r.SNI != "sub.example.test" {
		t.Errorf("request = %+v", r)
	}
	if r.Source != netip.MustParseAddr("127.0.0.1") {
		t.Errorf("source = %v", r.Source)
	}
	if !slices.Contains(r.HeaderNames, "X-Marker") || !slices.Contains(r.HeaderNames, "User-Agent") {
		t.Errorf("header names = %v", r.HeaderNames)
	}
	for _, n := range r.HeaderNames {
		if n == "must-not-be-logged" {
			t.Errorf("a header value is in the log: %v", r.HeaderNames)
		}
	}
	// The returned slice is a copy.
	reqs[0].HeaderNames[0] = "changed"
	if s.Requests()[0].HeaderNames[0] == "changed" {
		t.Error("Requests returned the internal slice")
	}
}

func TestSetReplacesAndCloseTwice(t *testing.T) {
	s, c, base := start(t, "sub.example.test")
	s.Set("/p/", Script{Body: []byte("one")})
	s.Set("/p/", Script{Body: []byte("two")})
	if _, b := get(t, c, base+"/p/", nil); string(b) != "two" {
		t.Errorf("body %q, want the replacing script", b)
	}
	if err := s.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Errorf("second Close: %v", err)
	}
}
