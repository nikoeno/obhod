package servers

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func listFixtures(t testing.TB) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("testdata", "list", "*.txt"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no list fixtures: %v", err)
	}
	return files
}

// renderList is the golden form of a List: counts and meta as JSON, then one
// compact line per server.
func renderList(t *testing.T, l List) []byte {
	t.Helper()
	var buf bytes.Buffer
	c, _ := json.Marshal(l.Counts)
	fmt.Fprintf(&buf, "counts: %s\n", c)
	keys := make([]string, 0, len(l.Meta))
	for k := range l.Meta {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&buf, "meta %s: %s\n", k, l.Meta[k])
	}
	buf.WriteString("servers:\n")
	for _, p := range l.Servers {
		b, err := json.Marshal(goldenParsed{p.Protocol, p.Host, p.Port, p.Engine, p.Name, p.Outbound})
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	return buf.Bytes()
}

func TestGoldenParseList(t *testing.T) {
	for _, in := range listFixtures(t) {
		name := strings.TrimSuffix(filepath.Base(in), ".txt")
		t.Run(name, func(t *testing.T) {
			b, err := os.ReadFile(in)
			if err != nil {
				t.Fatal(err)
			}
			if name == "crlf" && !bytes.Contains(b, []byte("\r\n")) {
				t.Fatal("the crlf fixture lost its CRLF line ends (check testdata/list/.gitattributes)")
			}
			if strings.HasPrefix(name, "bom") && !bytes.HasPrefix(b, []byte(bomMark)) {
				t.Fatal("the bom fixture lost its BOM")
			}
			l, err := ParseList(b)
			if err != nil {
				t.Fatalf("ParseList: %v", err)
			}
			if l.Counts.Servers != len(l.Servers) || len(l.Servers) > MaxSubscriptionServers {
				t.Errorf("counts %+v for %d servers", l.Counts, len(l.Servers))
			}
			got := renderList(t, l)
			golden := filepath.Join("testdata", "list", name+".golden")
			if *update {
				if err := os.WriteFile(golden, got, 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("%v (run with -update to create it)", err)
			}
			if !bytes.Equal(want, got) {
				t.Errorf("differs from %s:\n--- got ---\n%s--- want ---\n%s", golden, got, want)
			}
		})
	}
}

// TestParseListEncodingsAgree: every encoding of the same list gives the same servers.
func TestParseListEncodingsAgree(t *testing.T) {
	var ref []byte
	for _, name := range []string{"plain", "crlf", "bom", "bom_b64", "b64_standard", "b64_urlsafe", "b64_unpadded", "b64_wrapped"} {
		b, err := os.ReadFile(filepath.Join("testdata", "list", name+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		l, err := ParseList(b)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got := renderList(t, l)
		if ref == nil {
			ref = got
			if l.Counts.Servers != 6 {
				t.Fatalf("plain list: %d servers, want 6", l.Counts.Servers)
			}
			continue
		}
		if !bytes.Equal(ref, got) {
			t.Errorf("%s differs from plain:\n%s\nwant\n%s", name, got, ref)
		}
	}
}

func TestParseListCounts(t *testing.T) {
	read := func(name string) List {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("testdata", "list", name+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		l, err := ParseList(b)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	for name, want := range map[string]Counts{
		"mixed":        {Servers: 3, SkippedUnsupported: 5, SkippedInvalid: 3},
		"duplicates":   {Servers: 3, SkippedDuplicate: 3},
		"over_100":     {Servers: 100, SkippedDuplicate: 1, Truncated: 5},
		"happ_routing": {Servers: 2, Ignored: 3},
		"socks_forms":  {Servers: 4, SkippedUnsupported: 1, SkippedInvalid: 1},
		"only_meta":    {},
	} {
		if got := read(name).Counts; got != want {
			t.Errorf("%s: counts %+v, want %+v", name, got, want)
		}
	}
	m := read("metadata").Meta
	if m["profile-title"] != "Example provider" || m["profile-update-interval"] != "12" ||
		m["subscription-userinfo"] != "upload=1; download=2; total=0; expire=0" || len(m) != 3 {
		t.Errorf("meta = %#v", m)
	}
	for _, name := range []string{"meta_before_b64", "meta_before_b64_crlf"} {
		l := read(name)
		m := l.Meta
		// The plain line before the body wins; a name only inside it counts too.
		if m["profile-title"] != "Plain title" || m["profile-update-interval"] != "3" ||
			m["subscription-userinfo"] != "upload=5; download=6; total=0; expire=0" || len(m) != 3 || l.Counts.Servers != 2 {
			t.Errorf("%s: meta = %#v, counts %+v", name, m, l.Counts)
		}
	}
	if m := read("metadata_b64").Meta; m["profile-title"] != "Encoded title" || m["profile-update-interval"] != "6" {
		t.Errorf("meta of the base64 body = %#v", m)
	}
	// Over the limit, the first 100 in body order are kept.
	l := read("over_100")
	if l.Servers[0].Name != "T1" || l.Servers[99].Name != "T100" {
		t.Errorf("kept %q .. %q", l.Servers[0].Name, l.Servers[99].Name)
	}
}

func TestParseListNegative(t *testing.T) {
	enc := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	long := "trojan://" + strings.Repeat("a", MaxInputBytes) + "@192.0.2.1:443"
	cases := []struct {
		name string
		body string
		want error // nil: no error, zero servers
	}{
		{"empty", "", ErrEmpty},
		{"whitespace", " \r\n\t\n  ", ErrEmpty},
		{"bom only", bomMark + "\n", ErrEmpty},
		{"base64 of whitespace", enc("  \n\n"), ErrEmpty},
		{"json array", `[{"type":"trojan","server":"192.0.2.1"}]`, ErrFormat},
		{"json object", `{"outbounds":[]}`, ErrFormat},
		{"json after blank lines", "\n\n  [1,2]", ErrFormat},
		{"clash yaml", "port: 7890\nmode: rule\nproxies:\n  - name: a\n    type: trojan\n", ErrFormat},
		{"html", "<!DOCTYPE html><html><body>Login</body></html>", ErrFormat},
		{"xml", "<?xml version=\"1.0\"?><a/>", ErrFormat},
		{"binary", "\x00\x01\x02\xff\xfetrojan://p@192.0.2.1:443", ErrFormat},
		{"invalid utf-8", "trojan://p@192.0.2.1:443#\xc3\x28", ErrFormat},
		{"base64 of garbage", base64.StdEncoding.EncodeToString([]byte{0xff, 0xfe, 0x00, 0x81, 0x92, 0xa3, 0xb4, 0xc5}), ErrFormat},
		{"base64 of json", enc(`[{"type":"trojan"}]`), ErrFormat},
		{"base64 of html", enc("<html></html>"), ErrFormat},
		{"not base64", "this is not a list", ErrFormat},
		{"bad base64 char", "dHJvamFu*Ly9w", ErrFormat},
		{"meta before invalid base64", "#profile-title: x\n\nthis is !! not base64\n", ErrFormat},
		{"meta before base64 with a # line inside", "#profile-title: x\n" + enc("trojan://p@192.0.2.1:443\n") + "\n#profile-update-interval: 2\n" + enc("trojan://q@192.0.2.2:443\n"), ErrFormat},
		{"meta before base64 of json", "#profile-title: x\n" + enc(`[{"type":"trojan"}]`), ErrFormat},
		{"meta before base64 of whitespace", "#profile-title: x\n" + enc("  \n"), ErrEmpty},
		{"line over 32 KiB", long + "\n", nil},
		{"only bad lines", "trojan://@192.0.2.1:443\nvless://x@y:1\n", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l, err := ParseList([]byte(c.body))
			if c.want == nil {
				if err != nil {
					t.Fatalf("ParseList: %v", err)
				}
				if len(l.Servers) != 0 || l.Counts.SkippedInvalid == 0 {
					t.Fatalf("list %+v", l.Counts)
				}
				return
			}
			if !errors.Is(err, c.want) {
				t.Fatalf("error = %v, want kind %v", err, c.want)
			}
			if _, ok := err.(interface{ UserMessage() string }); !ok {
				t.Errorf("error %T has no UserMessage", err)
			}
		})
	}
	if l, _ := ParseList([]byte(long)); l.Counts.SkippedInvalid != 1 {
		t.Errorf("long line counts = %+v", l.Counts)
	}
	big := bytes.Repeat([]byte("#"), MaxListBytes+1)
	if _, err := ParseList(big); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over MaxListBytes: %v", err)
	}
	// Exactly MaxListBytes is read.
	at := append([]byte("trojan://p@192.0.2.1:443\n"), bytes.Repeat([]byte("#"), MaxListBytes-len("trojan://p@192.0.2.1:443\n"))...)
	if l, err := ParseList(at); err != nil || len(l.Servers) != 1 {
		t.Fatalf("exactly MaxListBytes: %v %+v", err, l.Counts)
	}
}

// TestParseListNoLeak plants a marker in every secret field and on every bad
// line; it may appear in no error and no count. Meta values are provider data
// and are not secret.
func TestParseListNoLeak(t *testing.T) {
	const m = "SECRETMARKER0123"
	lines := []string{
		"vless://" + fakeUUID + "@192.0.2.1:443?security=reality&sni=example.com&pbk=" + m + "&sid=" + m,
		"trojan://" + m + "@192.0.2.2:443",
		"ss://" + b64("aes-256-gcm:"+m) + "@192.0.2.3:8388",
		"hy2://" + m + "@192.0.2.4:443?obfs=salamander&obfs-password=" + m,
		"tuic://" + fakeUUID + ":" + m + "@192.0.2.6:443",
		"socks://" + b64("user:"+m) + "@192.0.2.7:1080",
		"socks5://" + m + ":" + m + "@192.0.2.8:1080",
		// bad lines
		"vless://" + m + "@example.com:443",
		"trojan://" + m + "@example.com",
		"ss://" + m + "@example.com:8388",
		"vmess://" + m,
		"socks://" + m + "@example.com:" + m,
		"socks4://" + m + "@example.com:1080",
		"happ://crypt/" + m,
		"happ://routing/" + m,
		m + "://" + m,
		m,
		"vless://" + fakeUUID + "@example.com:443?type=xhttp&path=" + m,
		"trojan://" + strings.Repeat(m, MaxInputBytes/len(m)+1) + "@192.0.2.9:443",
	}
	body := strings.Join(lines, "\n")
	for _, b := range []string{body, base64.StdEncoding.EncodeToString([]byte(body)), base64.RawURLEncoding.EncodeToString([]byte(body))} {
		l, err := ParseList([]byte(b))
		if err != nil {
			t.Fatal(err)
		}
		if l.Counts.Servers != 7 {
			t.Errorf("counts %+v", l.Counts)
		}
		if s := fmt.Sprintf("%+v", l.Counts); strings.Contains(s, m) {
			t.Errorf("counts carry the marker: %s", s)
		}
		for _, p := range l.Servers {
			if strings.Contains(p.Name+p.Host+p.Protocol, m) {
				t.Errorf("summary carries the marker: %+v", p)
			}
		}
	}
	for _, bad := range []string{
		"[\"" + m + "\"]", "{\"" + m + "\":1}", "proxies:\n- " + m, "<html>" + m, m + "\x00" + m, m + " " + m,
		base64.StdEncoding.EncodeToString([]byte("[\"" + m + "\"]")), strings.Repeat(m, MaxListBytes/len(m)+1),
	} {
		_, err := ParseList([]byte(bad))
		if err == nil {
			t.Errorf("%.40q parsed", bad)
			continue
		}
		if strings.Contains(err.Error(), m) || strings.Contains(err.(interface{ UserMessage() string }).UserMessage(), m) {
			t.Errorf("error carries the marker: %v", err)
		}
	}
}

func FuzzParseList(f *testing.F) {
	for _, in := range listFixtures(f) {
		b, err := os.ReadFile(in)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	for _, s := range []string{
		"", "\n", bomMark, "#profile-title: x", "happ://crypt/AAAA", "happ://routing/x",
		"[]", "{}", "<a>", "proxies:", "dHJvamFuOi8vcEAxOTIuMC4yLjE6NDQz", "socks://a@b:1",
		"socks5://[::1]:1080", "vmess://e30", "ss://YTpi@c:1", "hy2://p@h:1-2,3",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		l, err := ParseList(body)
		if err != nil {
			if !errors.Is(err, ErrTooLarge) && !errors.Is(err, ErrFormat) && !errors.Is(err, ErrEmpty) {
				t.Fatalf("unexpected error kind: %v", err)
			}
			if _, ok := err.(interface{ UserMessage() string }); !ok {
				t.Fatalf("error %T has no UserMessage", err)
			}
			return
		}
		if l.Counts.Servers != len(l.Servers) || len(l.Servers) > MaxSubscriptionServers {
			t.Fatalf("counts %+v for %d servers", l.Counts, len(l.Servers))
		}
		seen := map[string]bool{}
		for _, p := range l.Servers {
			if !supportedTypes[p.Protocol] || p.Port < 1 || p.Port > 65535 || p.Engine != EngineSingBox {
				t.Fatalf("bad server %+v", p)
			}
			id, ok := identity(p.Outbound)
			if !ok || seen[id] {
				t.Fatalf("duplicate or broken outbound %s", p.Outbound)
			}
			seen[id] = true
			// What ParseList accepts, Parse accepts on its own, with the same result.
			again, err := Parse(string(p.Outbound))
			if err != nil || !bytes.Equal(again.Outbound, p.Outbound) {
				t.Fatalf("outbound does not round-trip: %v\n%s\n%s", err, p.Outbound, again.Outbound)
			}
		}
		for k := range l.Meta {
			if !metaNames[k] {
				t.Fatalf("unexpected meta %q", k)
			}
		}
	})
}
