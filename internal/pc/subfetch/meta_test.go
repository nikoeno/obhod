package subfetch

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestParseMetaTitle(t *testing.T) {
	b64 := func(s string, enc *base64.Encoding) string { return "base64:" + enc.EncodeToString([]byte(s)) }
	long := strings.Repeat("Я", 80)
	cases := []struct {
		in, want string
	}{
		{"My VPN", "My VPN"},
		{"  padded  ", "padded"},
		{b64("Мой VPN 🚀", base64.StdEncoding), "Мой VPN 🚀"},
		{b64("Мой VPN 🚀??", base64.RawStdEncoding), "Мой VPN 🚀??"},
		{b64("a?b>c", base64.URLEncoding), "a?b>c"},
		{b64("a?b>c", base64.RawURLEncoding), "a?b>c"},
		{"BASE64:" + base64.StdEncoding.EncodeToString([]byte("upper")), "upper"},
		{"base64:!!!not base64!!!", ""},
		{"line\r\nbreak\ttab\x00nul\x1b[31mred sep\u0085", "linebreaktabnul[31mredsep"},
		{b64("evil\nname", base64.StdEncoding), "evilname"},
		{long, strings.Repeat("Я", MaxTitleRunes)},
		{"\xff\xfeinvalid", "invalid"},
	}
	for _, c := range cases {
		m := ParseMeta(map[string]string{"profile-title": c.in})
		if m.Title != c.want {
			t.Errorf("title(%q) = %q, want %q", c.in, m.Title, c.want)
		}
		if utf8.RuneCountInString(m.Title) > MaxTitleRunes {
			t.Errorf("title too long: %d runes", utf8.RuneCountInString(m.Title))
		}
	}
}

func TestParseMetaUsage(t *testing.T) {
	cases := []struct {
		in   string
		want *Usage
	}{
		{"upload=1; download=2; total=3; expire=1700000000",
			&Usage{Upload: 1, Download: 2, Total: 3, Expire: time.Unix(1700000000, 0).UTC()}},
		{"expire=1700000000;total=10737418240;download=5;upload=4",
			&Usage{Upload: 4, Download: 5, Total: 10737418240, Expire: time.Unix(1700000000, 0).UTC()}},
		{"upload=0;download=0;total=0;expire=0", &Usage{}},
		{"upload=1; download=2; total=0", &Usage{Upload: 1, Download: 2}},
		{" upload = 1 ;download=2; ", &Usage{Upload: 1, Download: 2}},
		{"upload=1; plan=gold; download=2", &Usage{Upload: 1, Download: 2}},
		{"UPLOAD=1; Download=2", &Usage{Upload: 1, Download: 2}},
		{"upload=-1; download=2", nil},
		{"upload=+1; download=2", nil},
		{"upload=1.5; download=2", nil},
		{"upload=abc", nil},
		{"upload=; download=2", nil},
		{"upload=99999999999999999999999", nil},
		{"garbage", nil},
		{"plan=gold", nil},
		{";;", nil},
	}
	for _, c := range cases {
		m := ParseMeta(map[string]string{"subscription-userinfo": c.in})
		switch {
		case c.want == nil && m.Usage != nil:
			t.Errorf("usage(%q) = %+v, want nil", c.in, *m.Usage)
		case c.want != nil && m.Usage == nil:
			t.Errorf("usage(%q) = nil, want %+v", c.in, *c.want)
		case c.want != nil && (m.Usage.Upload != c.want.Upload || m.Usage.Download != c.want.Download ||
			m.Usage.Total != c.want.Total || !m.Usage.Expire.Equal(c.want.Expire) || m.Usage.Expire.IsZero() != c.want.Expire.IsZero()):
			t.Errorf("usage(%q) = %+v, want %+v", c.in, *m.Usage, *c.want)
		}
	}
}

func TestParseMetaInterval(t *testing.T) {
	cases := map[string]time.Duration{
		"12":                  12 * time.Hour,
		" 1 ":                 time.Hour,
		"0":                   0,
		"-3":                  0,
		"1.5":                 0,
		"12h":                 0,
		"abc":                 0,
		"99999999999999999":   0,
		"2562047":             2562047 * time.Hour,
		"9223372036854775807": 0,
	}
	for in, want := range cases {
		m := ParseMeta(map[string]string{"profile-update-interval": in})
		if m.UpdateInterval != want {
			t.Errorf("interval(%q) = %v, want %v", in, m.UpdateInterval, want)
		}
	}
}

func TestParseMetaNames(t *testing.T) {
	m := ParseMeta(map[string]string{
		"Profile-Title":           "Header case",
		"SUBSCRIPTION-USERINFO":   "upload=1",
		"profile-update-interval": "6",
		"routing":                 "ignored",
		"new-url":                 "https://example.com/",
	})
	if m.Title != "Header case" || m.Usage == nil || m.Usage.Upload != 1 || m.UpdateInterval != 6*time.Hour {
		t.Errorf("ParseMeta = %+v", m)
	}
	if got := ParseMeta(nil); got.Title != "" || got.Usage != nil || got.UpdateInterval != 0 {
		t.Errorf("ParseMeta(nil) = %+v", got)
	}
	// Empty values count as absent.
	if got := ParseMeta(map[string]string{"profile-title": "  "}); got.Title != "" {
		t.Errorf("empty title = %q", got.Title)
	}
}

func TestMerge(t *testing.T) {
	header := Meta{Title: "Header", Usage: &Usage{Upload: 1}}
	body := Meta{Title: "Body", Usage: &Usage{Upload: 2}, UpdateInterval: 3 * time.Hour}
	got := header.Merge(body)
	if got.Title != "Header" || got.Usage.Upload != 1 || got.UpdateInterval != 3*time.Hour {
		t.Errorf("Merge = %+v", got)
	}
	got = Meta{}.Merge(body)
	if got.Title != "Body" || got.Usage.Upload != 2 || got.UpdateInterval != 3*time.Hour {
		t.Errorf("empty.Merge = %+v", got)
	}
	got = header.Merge(Meta{})
	if got.Title != "Header" || got.Usage.Upload != 1 || got.UpdateInterval != 0 {
		t.Errorf("Merge(empty) = %+v", got)
	}
}
