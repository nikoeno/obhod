package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

var update = flag.Bool("update", false, "rewrite golden files in testdata")

const (
	marker   = "SECRETMARKER7f3a"
	zeroUUID = "00000000-0000-0000-0000-000000000000"
)

// sub is a local TLS server that counts and records requests.
type sub struct {
	*httptest.Server
	hits atomic.Int32
	mu   sync.Mutex
	last []*http.Request
}

func newSub(t *testing.T, h http.HandlerFunc) *sub {
	t.Helper()
	s := &sub{}
	s.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		s.mu.Lock()
		s.last = append(s.last, r.Clone(context.Background()))
		s.mu.Unlock()
		h(w, r)
	}))
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.StartTLS()
	t.Cleanup(s.Close)
	return s
}

func (s *sub) requests() []*http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*http.Request(nil), s.last...)
}

// transport is the production transport trusting only this server's certificate.
func (s *sub) transport() *http.Transport {
	pool := x509.NewCertPool()
	pool.AddCert(s.Certificate())
	return newTransport(&tls.Config{RootCAs: pool})
}

// secretURL plants the marker in every part of the URL that a local server allows.
func (s *sub) secretURL() string {
	u, _ := url.Parse(s.URL)
	return "https://" + marker + ":" + marker + "@" + u.Host + "/" + marker + "/sub?token=" + marker + "#" + marker
}

type result struct {
	code           int
	stdout, stderr string
}

func invoke(rt http.RoundTripper, stdin string, args ...string) result {
	var out, errOut bytes.Buffer
	code := runWith(args, strings.NewReader(stdin), &out, &errOut, rt)
	return result{code, out.String(), errOut.String()}
}

// assertClean fails if anything identifying reached the output.
func assertClean(t *testing.T, r result, s *sub) {
	t.Helper()
	all := strings.ToLower(r.stdout + "\n" + r.stderr)
	if strings.Contains(all, strings.ToLower(marker)) {
		t.Errorf("marker leaked:\nstdout: %s\nstderr: %s", r.stdout, r.stderr)
	}
	for _, forbidden := range []string{"127.0.0.1", "example.com", zeroUUID, "http://", "https://"} {
		if strings.Contains(all, forbidden) {
			t.Errorf("%q leaked:\nstdout: %s\nstderr: %s", forbidden, r.stdout, r.stderr)
		}
	}
	if s != nil {
		u, _ := url.Parse(s.URL)
		if strings.Contains(all, ":"+u.Port()) {
			t.Errorf("port leaked:\nstdout: %s\nstderr: %s", r.stdout, r.stderr)
		}
	}
}

func serveBody(body string, headers map[string]string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		for k, v := range headers {
			w.Header()[http.CanonicalHeaderKey(k)] = []string{v}
		}
		io.WriteString(w, body)
	}
}

func b64Std(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
func b64URL(s string) string { return base64.URLEncoding.EncodeToString([]byte(s)) }

func wrap(s string, n int, eol string) string {
	var b strings.Builder
	for len(s) > n {
		b.WriteString(s[:n] + eol)
		s = s[n:]
	}
	b.WriteString(s)
	return b.String()
}

func gzipped(t *testing.T, s string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	io.WriteString(zw, s)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// serveGzip answers with a gzip body when the client asks for one.
func serveGzip(t *testing.T, body string) http.HandlerFunc {
	t.Helper()
	compressed := gzipped(t, body)
	return func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			t.Error("client did not ask for gzip")
		}
		w.Header().Set("Content-Encoding", "gzip")
		w.Write(compressed)
	}
}

const plainList = "vless://" + zeroUUID + "@example.com:443?type=ws&security=tls&encryption=none#one\n" +
	"trojan://x@example.com:443?type=tcp&security=reality#two\n"

// urlAlphabetBody is a list whose base64 encoding holds URL-alphabet characters.
var urlAlphabetBody = func() string {
	for i := 0; ; i++ {
		s := "vless://x@example.com:443#" + strings.Repeat("~", i) + "\xc3\xbf\xc3\xbe?>\n"
		if strings.ContainsAny(b64URL(s), "-_") {
			return s
		}
	}
}()

func TestFormats(t *testing.T) {
	jsonArray := `[{"remarks":"a"},{"remarks":"b"},{"remarks":"c"}]`
	cases := []struct {
		name    string
		body    string
		headers map[string]string
		want    string
		lines   []string
	}{
		{name: "plain", body: plainList, want: formatPlain, lines: []string{"scheme vless: 1", "scheme trojan: 1", "other lines: 0"}},
		{name: "plain crlf", body: strings.ReplaceAll(plainList, "\n", "\r\n"), want: formatPlain, lines: []string{"scheme vless: 1", "blank lines: 0"}},
		{name: "plain bom", body: bom + plainList, want: formatPlain, lines: []string{"scheme vless: 1", "other lines: 0"}},
		{name: "plain metadata only", body: "#profile-title: x\n", want: formatPlain, lines: []string{"metadata profile-title: 1"}},
		{name: "plain with junk first", body: "junk\n" + plainList, want: formatPlain, lines: []string{"other lines: 1"}},
		{name: "base64 standard", body: b64Std(plainList), want: formatBase64Std, lines: []string{"scheme vless: 1", "type ws: 1"}},
		{name: "base64 standard unpadded", body: strings.TrimRight(b64Std(plainList+"x"), "="), want: formatBase64Std, lines: []string{"scheme vless: 1"}},
		{name: "base64 line wrapped", body: wrap(b64Std(plainList), 20, "\n"), want: formatBase64Std, lines: []string{"scheme trojan: 1"}},
		{name: "base64 crlf wrapped", body: wrap(b64Std(plainList), 20, "\r\n") + "\r\n", want: formatBase64Std, lines: []string{"scheme trojan: 1"}},
		{name: "base64 of crlf text", body: b64Std(strings.ReplaceAll(plainList, "\n", "\r\n")), want: formatBase64Std, lines: []string{"blank lines: 0"}},
		{name: "base64 of bom text", body: b64Std(bom + plainList), want: formatBase64Std, lines: []string{"scheme vless: 1"}},
		{name: "base64 with bom", body: bom + b64Std(plainList), want: formatBase64Std, lines: []string{"scheme vless: 1"}},
		{name: "base64 url", body: b64URL(urlAlphabetBody), want: formatBase64URL, lines: []string{"scheme vless: 1"}},
		{name: "base64 url unpadded", body: strings.TrimRight(b64URL(urlAlphabetBody), "="), want: formatBase64URL, lines: []string{"scheme vless: 1"}},
		{name: "base64 url wrapped", body: wrap(b64URL(urlAlphabetBody), 10, "\n"), want: formatBase64URL, lines: []string{"scheme vless: 1"}},
		{name: "base64 decoding to garbage", body: b64Std("\x00\x01\x02\xff\xfe binary"), want: formatUnknown},
		{name: "base64 decoding to prose", body: b64Std("just some words"), want: formatUnknown},
		{name: "base64 only padding", body: "====", want: formatUnknown},
		{name: "base64 of json", body: b64Std(jsonArray), want: formatJSON, lines: []string{"json kind: array", "json elements: 3"}},
		{name: "json array", body: jsonArray, want: formatJSON, lines: []string{"json kind: array", "json elements: 3"}},
		{name: "json object", body: "{\n\"a\": 1,\n\"b\": {\"c\": 2}\n}\n", want: formatJSON, lines: []string{"json kind: object", "json elements: 2", "other lines: 0"}},
		{name: "json empty array", body: "[]", want: formatJSON, lines: []string{"json elements: 0"}},
		{name: "not json", body: "[this is not json", want: formatUnknown},
		{name: "clash", body: "port: 7890\nproxies:\n  - name: a\n", want: formatClash},
		{name: "html", body: "<!DOCTYPE html><html></html>", want: formatHTML},
		{name: "html lower", body: "\n<html><body>x</body></html>", want: formatHTML},
		{name: "encrypted tag", body: "AAAA", headers: map[string]string{"Encrypt-Tag": "x"}, want: formatEncrypted, lines: []string{"flag encrypt-tag: yes"}},
		{name: "encrypted empty body", body: "", headers: map[string]string{"Encrypt-Tag": "x"}, want: formatEncrypted},
		{name: "encrypted line", body: "happ://crypt4/abc\n", want: formatEncrypted, lines: []string{"happ kind crypt: 1", "scheme happ: 1"}},
		{name: "encrypted line in base64", body: b64Std("happ://crypt/abc\n"), want: formatEncrypted, lines: []string{"happ kind crypt: 1"}},
		{name: "empty", body: "", want: formatEmpty, lines: []string{"body bytes: 0"}},
		{name: "whitespace", body: " \r\n\t\n", want: formatEmpty},
		{name: "bom only", body: bom, want: formatEmpty},
		{name: "unknown", body: "hello there, this is not a list", want: formatUnknown, lines: []string{"other lines: 1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newSub(t, serveBody(c.body, c.headers))
			r := invoke(s.transport(), s.URL+"\n")
			if r.code != 0 {
				t.Fatalf("code %d, stderr %q", r.code, r.stderr)
			}
			if !strings.Contains(r.stdout, "format: "+c.want+"\n") {
				t.Errorf("want format %s, got:\n%s", c.want, r.stdout)
			}
			for _, l := range c.lines {
				if !strings.Contains(r.stdout, l+"\n") {
					t.Errorf("missing line %q in:\n%s", l, r.stdout)
				}
			}
		})
	}
}

func TestGzipBody(t *testing.T) {
	s := newSub(t, serveGzip(t, b64Std(plainList)))
	r := invoke(s.transport(), s.URL)
	if r.code != 0 || !strings.Contains(r.stdout, "format: base64-standard\n") || !strings.Contains(r.stdout, "scheme vless: 1\n") {
		t.Fatalf("code %d\n%s", r.code, r.stdout)
	}
	if !strings.Contains(r.stdout, "body bytes: "+itoa(len(b64Std(plainList)))+"\n") {
		t.Errorf("body bytes should be the decompressed size:\n%s", r.stdout)
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func vmessLink(t *testing.T, fields map[string]any) string {
	t.Helper()
	b, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return "vmess://" + base64.StdEncoding.EncodeToString(b)
}

func sampleBody(t *testing.T) string {
	t.Helper()
	return strings.Join([]string{
		"#profile-title: fixture",
		"#profile-update-interval: 24",
		"#subscription-userinfo: upload=0; download=0; total=0; expire=0",
		"",
		"vless://" + zeroUUID + "@example.com:443?type=ws&security=tls&encryption=none&sni=example.com#one",
		"vless://" + zeroUUID + "@example.com:443?type=xhttp&security=reality&encryption=mlkem768x25519plus.native.0rtt.abc#two",
		"vless://" + zeroUUID + "@example.com:443?type=tcp&security=none&encryption=deadbeefdeadbeef#three",
		vmessLink(t, map[string]any{"v": "2", "add": "example.com", "id": zeroUUID, "net": "grpc", "tls": "tls", "ps": "four"}),
		"vmess://not-base64!",
		"trojan://password@example.com:443?type=tcp&security=tls#five",
		"ss://YWVzLTEyOC1nY206cGFzc3dvcmQ@example.com:8388#six",
		"hysteria2://password@example.com:443?sni=example.com#seven",
		"tuic://" + zeroUUID + ":password@example.com:443#eight",
		"socks://dXNlcjpwYXNz@example.com:1080#nine",
		"socks5://example.com:1080#ten",
		"happ://routing/onadd/abc",
		"happ://routing/off",
		"not a link",
		"# a comment without a name",
		"",
	}, "\n")
}

func TestSampleGolden(t *testing.T) {
	s := newSub(t, serveBody(sampleBody(t), map[string]string{
		"Content-Type":                "text/plain",
		"Subscription-Userinfo":       "base64:dXBsb2FkPTA=",
		"Profile-Title":               "fixture",
		"Profile-Update-Interval":     "24",
		"X-Example-Token-" + zeroUUID: "x",
	}))
	r := invoke(s.transport(), s.URL)
	if r.code != 0 || r.stderr != "" {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
	assertClean(t, r, s)

	golden := filepath.Join("testdata", "sample.golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, []byte(r.stdout), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.ReplaceAll(string(want), "\r\n", "\n"); got != r.stdout {
		t.Errorf("output differs from %s\ngot:\n%s\nwant:\n%s", golden, r.stdout, got)
	}
}

func TestVmessCounts(t *testing.T) {
	cases := []struct {
		name  string
		link  string
		lines []string
	}{
		{"known", vmessLink(t, map[string]any{"net": "ws", "tls": "tls"}), []string{"type ws: 1", "security tls: 1", "vmess-undecodable: 0"}},
		{"unknown values", vmessLink(t, map[string]any{"net": marker, "tls": marker}), []string{"type <other>: 1", "security <other>: 1"}},
		{"wrong types", vmessLink(t, map[string]any{"net": 5, "tls": true}), []string{"type <other>: 1", "security <other>: 1"}},
		{"empty values", vmessLink(t, map[string]any{"net": "", "tls": ""}), []string{"vmess-undecodable: 0"}},
		{"bad base64", "vmess://" + marker + "!", []string{"vmess-undecodable: 1"}},
		{"not json", "vmess://" + base64.StdEncoding.EncodeToString([]byte(marker)), []string{"vmess-undecodable: 1"}},
		{"json array", "vmess://" + base64.StdEncoding.EncodeToString([]byte(`["`+marker+`"]`)), []string{"vmess-undecodable: 1"}},
		{"url alphabet unpadded", "vmess://" + strings.TrimRight(base64.URLEncoding.EncodeToString([]byte(`{"net":"kcp"}`)), "="), []string{"type kcp: 1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newSub(t, serveBody(c.link+"\n", nil))
			r := invoke(s.transport(), s.URL)
			assertClean(t, r, s)
			if !strings.Contains(r.stdout, "scheme vmess: 1\n") {
				t.Errorf("no vmess count:\n%s", r.stdout)
			}
			for _, l := range c.lines {
				if !strings.Contains(r.stdout, l+"\n") {
					t.Errorf("missing %q in:\n%s", l, r.stdout)
				}
			}
		})
	}
}

// leakBody holds the marker in every position of every link kind.
func leakBody(t *testing.T) string {
	t.Helper()
	m := marker
	query := "?type=" + m + "&security=" + m + "&encryption=" + m + "&sni=" + m + "&host=" + m + "&path=/" + m + "&pbk=" + m + "&sid=" + m + "&" + m + "=" + m
	return strings.Join([]string{
		"#" + m + ": " + m,
		"#profile-title: " + m,
		"#subscription-userinfo: upload=" + m,
		"#" + m,
		"vless://" + m + "@" + m + ".example.com:443/" + m + query + "#" + m,
		"trojan://" + m + "@" + m + ".example.com:443" + query + "#" + m,
		"ss://" + base64.RawURLEncoding.EncodeToString([]byte("aes-128-gcm:"+m)) + "@" + m + ".example.com:8388" + query + "#" + m,
		"ss://" + m + ":" + m + "@" + m + ":8388#" + m,
		"hysteria2://" + m + "@" + m + ".example.com:443" + query + "#" + m,
		"tuic://" + m + ":" + m + "@" + m + ".example.com:443" + query + "#" + m,
		"socks://" + base64.RawURLEncoding.EncodeToString([]byte(m+":"+m)) + "@" + m + ".example.com:1080#" + m,
		"socks5://" + m + ":" + m + "@" + m + ":1080" + query + "#" + m,
		vmessLink(t, map[string]any{"v": m, "ps": m, "add": m, "port": m, "id": m, "aid": m, "scy": m, "net": m, "type": m, "host": m, "path": m, "tls": m, "sni": m, "alpn": m, "fp": m}),
		"vmess://" + m,
		m + "://" + m + "@" + m + ":1" + query + "#" + m,
		"happ://" + m + "/" + m,
		"happ://routing/" + m,
		"happ://crypt/" + m,
		m,
		m + " " + m + " junk line",
	}, "\n") + "\n"
}

func leakHeaders() map[string]string {
	h := map[string]string{marker: "v", "X-" + marker: marker}
	for _, name := range []string{
		"Subscription-Userinfo", "Profile-Title", "Profile-Update-Interval", "Encrypt-Tag",
		"Content-Disposition", "Set-Cookie", "Location", "X-Hwid", "Server", "Via",
		"Profile-Web-Page-Url", "Support-Url", "Announce", "Routing", "New-Url", "Fallback-Url",
	} {
		h[name] = marker
	}
	h["Profile-Title"] = "base64:" + marker
	return h
}

func TestNoLeakOnSuccess(t *testing.T) {
	body := leakBody(t)
	noCrypt := strings.ReplaceAll(body, "happ://crypt/"+marker+"\n", "")
	bodies := map[string]string{
		"plain":           body,
		"plain no crypt":  noCrypt,
		"crlf":            strings.ReplaceAll(noCrypt, "\n", "\r\n"),
		"bom":             bom + noCrypt,
		"base64 standard": b64Std(noCrypt),
		"base64 url":      b64URL(noCrypt),
		"base64 unpadded": strings.TrimRight(b64Std(noCrypt), "="),
		"base64 wrapped":  wrap(b64Std(noCrypt), 76, "\n"),
		"json array":      `["` + marker + `",{"` + marker + `":"` + marker + `"}]`,
		"json object":     `{"` + marker + `":"` + marker + `","outbounds":[{"tag":"` + marker + `"}]}`,
		"clash":           "proxies:\n  - name: " + marker + "\n    server: " + marker + "\n",
		"html":            "<html><title>" + marker + "</title></html>",
		"unknown":         marker + " " + marker,
		"binary":          "\x00\x01" + marker + "\xff",
	}
	for name, b := range bodies {
		t.Run(name, func(t *testing.T) {
			s := newSub(t, serveBody(b, leakHeaders()))
			r := invoke(s.transport(), s.secretURL())
			if r.code != 0 {
				t.Fatalf("code %d, stderr %q", r.code, r.stderr)
			}
			assertClean(t, r, s)
			if !strings.Contains(r.stdout, "header <other>: 2\n") {
				t.Errorf("marker header names should be bucketed:\n%s", r.stdout)
			}
		})
	}
	t.Run("gzip", func(t *testing.T) {
		s := newSub(t, serveGzip(t, body))
		r := invoke(s.transport(), s.secretURL())
		assertClean(t, r, s)
		if !strings.Contains(r.stdout, "scheme <other>: 1\n") || !strings.Contains(r.stdout, "metadata <other>: 1\n") {
			t.Errorf("marker labels should be bucketed:\n%s", r.stdout)
		}
		if !strings.Contains(r.stdout, "type <other>:") || !strings.Contains(r.stdout, "security <other>:") || !strings.Contains(r.stdout, "encryption <other>:") {
			t.Errorf("marker values should be bucketed:\n%s", r.stdout)
		}
		if !strings.Contains(r.stdout, "happ kind <other>: 1\n") {
			t.Errorf("marker happ kind should be bucketed:\n%s", r.stdout)
		}
		if !strings.Contains(r.stdout, "vmess-undecodable: 1\n") {
			t.Errorf("undecodable vmess not counted:\n%s", r.stdout)
		}
	})
}

// TestFailures checks the exit code and error code of each failure, with the
// marker planted wherever the server can put it.
func TestFailures(t *testing.T) {
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })

	oversizedHeader := strings.Repeat(marker, (maxHeaderBytes/len(marker))+1)
	plainServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("the plain HTTP target must not be reached")
	}))
	t.Cleanup(plainServer.Close)

	statusHandler := func(status int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			for k, v := range leakHeaders() {
				w.Header()[http.CanonicalHeaderKey(k)] = []string{v}
			}
			w.WriteHeader(status)
			io.WriteString(w, leakBody(t))
		}
	}

	cases := []struct {
		name     string
		h        http.HandlerFunc
		args     []string
		wantCode int
		wantErr  string
		wantOut  []string
	}{
		{name: "403", h: statusHandler(403), wantCode: 1, wantErr: codeHTTPStatus, wantOut: []string{"status: 403\n", "format: encrypted\n"}},
		{name: "404", h: statusHandler(404), wantCode: 1, wantErr: codeHTTPStatus, wantOut: []string{"status: 404\n"}},
		{name: "500", h: statusHandler(500), wantCode: 1, wantErr: codeHTTPStatus, wantOut: []string{"status: 500\n"}},
		{name: "redirect without location", h: func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(302)
		}, wantCode: 1, wantErr: codeHTTPStatus, wantOut: []string{"status: 302\n"}},
		{name: "too many redirects", h: func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/"+marker+"/next?token="+marker, http.StatusFound)
		}, wantCode: 1, wantErr: codeRedirectRefused},
		{name: "https to http", h: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", plainServer.URL+"/"+marker)
			w.WriteHeader(http.StatusFound)
		}, wantCode: 1, wantErr: codeRedirectRefused},
		{name: "redirect to another scheme", h: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "ftp://"+marker+"/"+marker)
			w.WriteHeader(http.StatusFound)
		}, wantCode: 1, wantErr: codeRedirectRefused},
		{name: "unparsable location", h: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "https://"+marker+":bad port/%zz")
			w.WriteHeader(http.StatusFound)
		}, wantCode: 1, wantErr: codeRedirectRefused},
		{name: "timeout before headers", h: func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-block:
			case <-r.Context().Done():
			}
		}, args: []string{"-timeout", "100ms"}, wantCode: 1, wantErr: codeTimeout},
		{name: "timeout in body", h: func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, marker)
			w.(http.Flusher).Flush()
			select {
			case <-block:
			case <-r.Context().Done():
			}
		}, args: []string{"-timeout", "100ms"}, wantCode: 1, wantErr: codeTimeout},
		{name: "connection closed before headers", h: func(w http.ResponseWriter, _ *http.Request) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
		}, wantCode: 1, wantErr: codeNetwork},
		{name: "connection closed in body", h: func(w http.ResponseWriter, _ *http.Request) {
			conn, buf, err := w.(http.Hijacker).Hijack()
			if err != nil {
				return
			}
			buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 1000\r\n\r\n" + marker)
			buf.Flush()
			conn.Close()
		}, wantCode: 1, wantErr: codeNetwork},
		{name: "response headers too large", h: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-Big", oversizedHeader)
		}, wantCode: 1, wantErr: codeTooLarge},
		{name: "corrupt gzip", h: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			io.WriteString(w, marker+marker)
		}, wantCode: 1, wantErr: codeBadEncoding},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newSub(t, c.h)
			r := invoke(s.transport(), s.secretURL(), c.args...)
			if r.code != c.wantCode {
				t.Errorf("code = %d, want %d; stderr %q", r.code, c.wantCode, r.stderr)
			}
			if want := "error: " + c.wantErr + "\n"; r.stderr != want {
				t.Errorf("stderr = %q, want %q", r.stderr, want)
			}
			for _, l := range c.wantOut {
				if !strings.Contains(r.stdout, l) {
					t.Errorf("missing %q in:\n%s", l, r.stdout)
				}
			}
			if len(c.wantOut) == 0 && r.stdout != "" {
				t.Errorf("a failed fetch printed a summary: %q", r.stdout)
			}
			assertClean(t, r, s)
		})
	}
}

func TestBadCertificateProductionClient(t *testing.T) {
	s := newSub(t, serveBody(marker, leakHeaders()))
	var out, errOut bytes.Buffer
	code := run(nil, strings.NewReader(s.secretURL()), &out, &errOut)
	r := result{code, out.String(), errOut.String()}
	if r.code != 1 || r.stderr != "error: tls\n" || r.stdout != "" {
		t.Errorf("got %+v", r)
	}
	if s.hits.Load() != 0 {
		t.Errorf("handler ran %d times over an untrusted connection", s.hits.Load())
	}
	assertClean(t, r, s)
}

func TestPlainHTTPServerIsTLSFailure(t *testing.T) {
	plain := httptest.NewServer(serveBody(marker, nil))
	defer plain.Close()
	u := strings.Replace(plain.URL, "http://", "https://", 1) + "/" + marker
	r := invoke(newTransport(nil), u)
	if r.code != 1 || r.stderr != "error: tls\n" {
		t.Errorf("got %+v", r)
	}
	assertClean(t, r, nil)
}

// TestMarkerInHost puts the marker in the host name. The dial function goes to
// the local server, or fails, so no name is ever resolved.
func TestMarkerInHost(t *testing.T) {
	const host = "https://" + marker + ".example.net:1/" + marker
	s := newSub(t, serveBody("x", nil))
	addr := s.Listener.Addr().String()

	t.Run("dial error", func(t *testing.T) {
		tr := s.transport()
		tr.DialContext = func(_ context.Context, _, a string) (net.Conn, error) {
			return nil, errors.New("dial " + a)
		}
		r := invoke(tr, host)
		if r.code != 1 || r.stderr != "error: network\n" {
			t.Errorf("got %+v", r)
		}
		assertClean(t, r, s)
	})
	t.Run("certificate name mismatch", func(t *testing.T) {
		tr := s.transport()
		tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		}
		r := invoke(tr, host)
		if r.code != 1 || r.stderr != "error: tls\n" {
			t.Errorf("got %+v", r)
		}
		assertClean(t, r, s)
	})
}

func TestOversizedBodyIsTruncated(t *testing.T) {
	line := "vless://" + marker + "@" + marker + ":443?type=ws#" + marker + "\n"
	body := strings.Repeat(line, (2*maxBodyBytes)/len(line))
	s := newSub(t, serveBody(body, leakHeaders()))
	r := invoke(s.transport(), s.secretURL())
	if r.code != 0 {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
	assertClean(t, r, s)
	complete := maxBodyBytes / len(line)
	for _, l := range []string{
		"body: truncated at limit\n",
		"body bytes: " + itoa(maxBodyBytes) + "\n",
		"scheme vless: " + itoa(complete) + "\n",
		"other lines: 0\n",
	} {
		if !strings.Contains(r.stdout, l) {
			t.Errorf("missing %q in:\n%s", l, r.stdout)
		}
	}
}

func TestBodyAtLimitIsNotTruncated(t *testing.T) {
	body := strings.Repeat("\n", maxBodyBytes)
	s := newSub(t, serveBody(body, nil))
	r := invoke(s.transport(), s.URL)
	if strings.Contains(r.stdout, "truncated") || !strings.Contains(r.stdout, "body bytes: "+itoa(maxBodyBytes)+"\n") {
		t.Errorf("got:\n%s", r.stdout)
	}
}

func TestTruncatedFormats(t *testing.T) {
	line := "vless://x@example.com:443?type=ws#" + strings.Repeat("\xc3\xbf", 8) + "\n"
	text := strings.Repeat(line, (2*maxBodyBytes)/len(line))
	cases := []struct {
		name, body, want string
		lines            []string
	}{
		{"base64", b64Std(text), formatBase64Std, []string{"type ws:"}},
		{"base64 wrapped", wrap(b64Std(text), 64, "\n"), formatBase64Std, []string{"type ws:"}},
		{"json", "[" + strings.Repeat(`{"a":1},`, 2*maxBodyBytes/8) + "1]", formatJSON, []string{"json kind: array\n", "json elements: "}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newSub(t, serveBody(c.body, nil))
			r := invoke(s.transport(), s.URL)
			if r.code != 0 || !strings.Contains(r.stdout, "body: truncated at limit\n") || !strings.Contains(r.stdout, "format: "+c.want+"\n") {
				t.Fatalf("code %d:\n%s", r.code, r.stdout)
			}
			for _, l := range c.lines {
				if !strings.Contains(r.stdout, l) {
					t.Errorf("missing %q in:\n%s", l, r.stdout)
				}
			}
			if strings.Contains(r.stdout, "other lines: 1") {
				t.Errorf("a partial last line was counted:\n%s", r.stdout)
			}
		})
	}
}

func TestGzipBombHitsLimit(t *testing.T) {
	bomb := strings.Repeat("#"+marker+": "+marker+"\n", (64<<20)/(len(marker)*2+4))
	s := newSub(t, serveGzip(t, bomb))
	r := invoke(s.transport(), s.secretURL())
	if r.code != 0 {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
	assertClean(t, r, s)
	if !strings.Contains(r.stdout, "body: truncated at limit\n") || !strings.Contains(r.stdout, "body bytes: "+itoa(maxBodyBytes)+"\n") {
		t.Errorf("got:\n%s", r.stdout)
	}
}

func TestRedirects(t *testing.T) {
	s := newSub(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/0":
			http.Redirect(w, r, "/1", http.StatusFound)
		case "/1":
			http.Redirect(w, r, "/2", http.StatusMovedPermanently)
		case "/2":
			http.Redirect(w, r, "/"+marker, http.StatusTemporaryRedirect)
		default:
			io.WriteString(w, plainList)
		}
	})
	r := invoke(s.transport(), s.URL+"/0", "-user-agent", "custom/1")
	if r.code != 0 || !strings.Contains(r.stdout, "redirects: 3\n") {
		t.Fatalf("code %d, stderr %q\n%s", r.code, r.stderr, r.stdout)
	}
	assertClean(t, r, s)
	reqs := s.requests()
	if len(reqs) != 4 {
		t.Fatalf("%d requests, want 4", len(reqs))
	}
	for i, req := range reqs {
		if v := req.Header.Get("Referer"); v != "" {
			t.Errorf("request %d carried a Referer", i)
		}
		if v := req.Header.Get("User-Agent"); v != "custom/1" {
			t.Errorf("request %d User-Agent = %q", i, v)
		}
	}

	// Four hops are one too many, and the fourth target is never fetched.
	s2 := newSub(t, func(w http.ResponseWriter, r *http.Request) {
		next := map[string]string{"/0": "/1", "/1": "/2", "/2": "/3", "/3": "/4"}[r.URL.Path]
		if next == "" {
			t.Errorf("request reached %s", r.URL.Path)
			return
		}
		http.Redirect(w, r, next, http.StatusFound)
	})
	r = invoke(s2.transport(), s2.URL+"/0")
	if r.code != 1 || r.stderr != "error: redirect_refused\n" {
		t.Errorf("got %+v", r)
	}
	if got := s2.hits.Load(); got != 4 {
		t.Errorf("%d requests, want 4", got)
	}
}

func TestEncryptedLinkMakesNoRequest(t *testing.T) {
	s := newSub(t, serveBody("x", nil))
	for _, in := range []string{
		"happ://crypt/" + marker,
		"happ://crypt4/" + marker + "\n",
		"HAPP://CRYPT3/" + marker,
		"\n\n  happ://crypt2/" + marker + "\r\n",
	} {
		r := invoke(s.transport(), in)
		if r.code != 0 || r.stdout != "format: encrypted-link\n" || r.stderr != "" {
			t.Errorf("input %q: %+v", in, r)
		}
	}
	if got := s.hits.Load(); got != 0 {
		t.Errorf("server was hit %d times", got)
	}
}

func TestRefusedInput(t *testing.T) {
	s := newSub(t, serveBody("x", nil))
	host := strings.TrimPrefix(s.URL, "https://")
	for _, in := range []string{
		"http://" + host + "/" + marker,
		"ftp://" + marker,
		"happ://routing/" + marker,
		"vless://" + marker + "@" + marker,
		marker,
		host + "/" + marker,
		"https://",
		"https:///" + marker,
		"https://" + marker + "\x7f/",
		"https://" + host + "/" + strings.Repeat(marker, maxURLBytes/len(marker)),
		"://" + marker,
	} {
		r := invoke(s.transport(), in)
		want := "error: invalid_url: only https:// subscription URLs are accepted\n"
		if r.code != 2 || r.stderr != want || r.stdout != "" {
			t.Errorf("input %q: %+v", in, r)
		}
	}
	for _, in := range []string{"", "\n", "  \r\n\t\n", bom} {
		r := invoke(s.transport(), in)
		if r.code != 2 || r.stderr != "error: no_input: no URL was found on stdin\n" {
			t.Errorf("input %q: %+v", in, r)
		}
	}
	if got := s.hits.Load(); got != 0 {
		t.Errorf("server was hit %d times", got)
	}
}

func TestReadsFirstNonBlankLineOnly(t *testing.T) {
	s := newSub(t, serveBody("x", nil))
	r := invoke(s.transport(), bom+"\r\n  \r\n"+s.URL+"/first\r\nhttps://192.0.2.1/second\n")
	if r.code != 0 {
		t.Fatalf("got %+v", r)
	}
	reqs := s.requests()
	if len(reqs) != 1 || reqs[0].URL.Path != "/first" {
		t.Errorf("wrong requests: %v", reqs)
	}
}

func TestArgvCannotSupplyURL(t *testing.T) {
	s := newSub(t, serveBody("x", nil))
	secret := s.secretURL()
	for _, args := range [][]string{
		{secret},
		{"-url", secret},
		{"-url=" + secret},
		{"-" + secret},
		{"--" + secret},
		{"-timeout", secret},
		{"-timeout=" + secret},
		{"-user-agent", "x", secret},
		{"-user-agent", marker + "\n"},
		{"-timeout", "0s"},
	} {
		// The empty stdin shows the URL is not taken from the arguments, and the
		// second run shows that arguments stop the tool even with a good stdin.
		for _, stdin := range []string{"", s.URL} {
			r := invoke(s.transport(), stdin, args...)
			if r.code != 2 || r.stdout != "" || !strings.HasPrefix(r.stderr, "error: usage:") {
				t.Errorf("args %q: %+v", args, r)
			}
			assertClean(t, r, s)
		}
	}
	if got := s.hits.Load(); got != 0 {
		t.Errorf("server was hit %d times", got)
	}
	if r := invoke(s.transport(), "", "-h"); r.code != 2 || r.stderr != usageText {
		t.Errorf("-h: %+v", r)
	}
}

func TestRequestHeaders(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"default", nil, "obhod/subinspect"},
		{"flag", []string{"-user-agent", "custom/1.2"}, "custom/1.2"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newSub(t, serveBody(plainList, nil))
			if r := invoke(s.transport(), s.URL, c.args...); r.code != 0 {
				t.Fatalf("got %+v", r)
			}
			reqs := s.requests()
			if len(reqs) != 1 {
				t.Fatalf("%d requests", len(reqs))
			}
			req := reqs[0]
			if got := req.Header.Get("User-Agent"); got != c.want {
				t.Errorf("User-Agent = %q, want %q", got, c.want)
			}
			if req.Method != http.MethodGet {
				t.Errorf("method %s", req.Method)
			}
			for name := range req.Header {
				lower := strings.ToLower(name)
				if strings.HasPrefix(lower, "x-") || lower == "referer" || lower == "cookie" || lower == "authorization" {
					t.Errorf("identifying header %s was sent", name)
				}
			}
		})
	}
}

func TestProductionTransport(t *testing.T) {
	tr := newTransport(nil)
	if tr.Proxy != nil {
		t.Error("Proxy must be nil")
	}
	if !tr.DisableKeepAlives {
		t.Error("keep-alives must be off")
	}
	if tr.MaxResponseHeaderBytes != 64<<10 {
		t.Errorf("MaxResponseHeaderBytes = %d", tr.MaxResponseHeaderBytes)
	}
	if tr.TLSClientConfig != nil {
		t.Error("production must use the default, verified TLS configuration")
	}
}

func TestEnvironmentProxyIgnored(t *testing.T) {
	var proxyHits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		proxyHits.Add(1)
	}))
	defer proxy.Close()
	for _, name := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(name, proxy.URL)
	}
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")

	s := newSub(t, serveBody(plainList, nil))
	if r := invoke(s.transport(), s.URL); r.code != 0 {
		t.Fatalf("got %+v", r)
	}
	if s.hits.Load() != 1 || proxyHits.Load() != 0 {
		t.Errorf("server hits %d, proxy hits %d", s.hits.Load(), proxyHits.Load())
	}
}

func TestHeaderFlags(t *testing.T) {
	s := newSub(t, serveBody("x", map[string]string{
		"Subscription-Userinfo": "BASE64:abc",
		"Profile-Title":         "plain",
	}))
	r := invoke(s.transport(), s.URL)
	for _, l := range []string{
		"flag encrypt-tag: no\n",
		"flag subscription-userinfo: yes\n",
		"flag subscription-userinfo base64: yes\n",
		"flag profile-title: yes\n",
		"flag profile-title base64: no\n",
		"flag profile-update-interval: no\n",
		"flag profile-update-interval base64: no\n",
		"header Subscription-Userinfo: 1\n",
	} {
		if !strings.Contains(r.stdout, l) {
			t.Errorf("missing %q in:\n%s", l, r.stdout)
		}
	}
}

func TestSafeLabel(t *testing.T) {
	keep := map[string]string{
		"vless":                   "vless",
		"VLESS":                   "vless",
		"hysteria2":               "hysteria2",
		"socks5":                  "socks5",
		"Content-Type":            "content-type",
		"profile-update-interval": "profile-update-interval",
		"x_y+z":                   "x_y+z",
		"http2-settings":          "http2-settings",
		"x-b3-traceid":            "x-b3-traceid",
		"content-md5":             "content-md5",
		" spaced ":                "spaced",
		"trailing.":               "trailing.",
	}
	for in, want := range keep {
		if got := safeLabel(in); got != want {
			t.Errorf("safeLabel(%q) = %q, want %q", in, got, want)
		}
	}
	bucket := []string{
		"",
		"   ",
		marker,
		strings.ToLower(marker),
		"x-" + marker,
		strings.Repeat("a", 25), // too long
		zeroUUID,                // too long and hex
		"550e8400-e29b-41d4",    // short UUID-looking
		"deadbeefcafe",          // hex run
		"x-0123456789abcdef",    // hex run after a prefix
		"12345678",              // digits only
		"id12345678x",           // eight digits in a row
		"443",                   // number, could be a port
		"192.0.2.1",             // address
		"example.com",           // host
		"a b",                   // space
		"a/b",                   // slash
		"a:b",                   // colon
		"a@b",                   // at sign
		"a=b",                   // equals
		"<other>",               // markup
		"кириллица",             // not ASCII
		"\x00abc",               // control
		"a\nb",                  // newline
		"abc123def456",          // mixed letters and digits
		"\xff\xfe",              // bad UTF-8
	}
	for _, in := range bucket {
		if got := safeLabel(in); got != otherLabel {
			t.Errorf("safeLabel(%q) = %q, want %s", in, got, otherLabel)
		}
	}
}

func TestAllowlists(t *testing.T) {
	cases := []struct {
		name string
		f    func(string) string
		keep []string
		drop []string
	}{
		{"type", typeLabel,
			[]string{"tcp", "ws", "grpc", "http", "h2", "httpupgrade", "quic", "xhttp", "splithttp", "kcp", "mkcp", "raw"},
			[]string{"", "udp", "tls", marker, zeroUUID, "deadbeef", "a", "ws " + marker}},
		{"security", securityLabel,
			[]string{"none", "tls", "reality", "auto"},
			[]string{"", "xtls", "ws", marker, zeroUUID, "deadbeef"}},
		{"encryption", encryptionLabel,
			[]string{"none", "aes-128-gcm", "chacha20-poly1305", "auto", "zero"},
			[]string{"", "aes-256-gcm", marker, zeroUUID, "mlkem768", "x-mlkem768x25519plus"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, v := range c.keep {
				if got := c.f(v); got != v {
					t.Errorf("%q -> %q", v, got)
				}
				if got := c.f(strings.ToUpper(v)); got != v {
					t.Errorf("uppercase %q -> %q", v, got)
				}
			}
			for _, v := range c.drop {
				if got := c.f(v); got != otherLabel {
					t.Errorf("%q -> %q, want %s", v, got, otherLabel)
				}
			}
		})
	}
	for _, v := range []string{"mlkem768x25519plus", "mlkem768x25519plus.native.0rtt." + marker, "MLKEM768X25519PLUS.x"} {
		if got := encryptionLabel(v); got != "mlkem" {
			t.Errorf("%q -> %q", v, got)
		}
	}
}

func TestLineCounts(t *testing.T) {
	body := "#a: 1\n#a: 2\n# b : 3\n#no colon\n\n\r\n" +
		"happ://routing/x\nhappp://y\nHAPP://CRYPT9/z\n" +
		"vless://h?TYPE=ws&Security=TLS&encryption=none&type=%77%73\n" +
		"junk\n1bad://x\n"
	s := summarize(response{status: 200, body: []byte(body)})
	want := map[string]int{"a": 2, "b": 1}
	for k, v := range want {
		if s.metadata[k] != v {
			t.Errorf("metadata[%s] = %d", k, s.metadata[k])
		}
	}
	if s.blank != 2 || s.other != 3 {
		t.Errorf("blank %d, other %d", s.blank, s.other)
	}
	if s.happKinds["routing"] != 1 || s.happKinds["crypt"] != 1 || s.schemes["happ"] != 2 || s.schemes["happp"] != 1 {
		t.Errorf("happ %v, schemes %v", s.happKinds, s.schemes)
	}
	if s.types["ws"] != 2 || s.securities["tls"] != 1 || s.encryptions["none"] != 1 {
		t.Errorf("types %v, securities %v, encryptions %v", s.types, s.securities, s.encryptions)
	}
}

func TestStableOutput(t *testing.T) {
	s := newSub(t, serveBody(sampleBody(t), nil))
	first := invoke(s.transport(), s.URL).stdout
	for range 5 {
		if got := invoke(s.transport(), s.URL).stdout; got != first {
			t.Fatalf("output changed:\n%s\n---\n%s", first, got)
		}
	}
}

func TestPanicPrintsNothingFromInput(t *testing.T) {
	var out, errOut bytes.Buffer
	code := runWith(nil, strings.NewReader("https://example.com/"+marker), &out, &errOut, panicTransport{})
	if code != 1 || errOut.String() != "error: internal\n" || out.Len() != 0 {
		t.Errorf("code %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
}

type panicTransport struct{}

func (panicTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	panic(r.URL.String())
}

func TestFailureCodeNeverCarriesText(t *testing.T) {
	timeoutErr := &url.Error{Op: "Get", URL: marker, Err: context.DeadlineExceeded}
	if got := failureCode(timeoutErr); got != codeTimeout {
		t.Errorf("got %q", got)
	}
	if got := failureCode(&url.Error{Op: "Get", URL: marker, Err: context.Canceled}); got != codeCanceled {
		t.Errorf("got %q", got)
	}
	if got := failureCode(errors.New(marker)); got != codeNetwork {
		t.Errorf("got %q", got)
	}
}
