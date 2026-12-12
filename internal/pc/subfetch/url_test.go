package subfetch

import (
	"errors"
	"net/netip"
	"strings"
	"testing"
)

func TestBlocked(t *testing.T) {
	blocked := []string{
		// Unspecified and "this network".
		"0.0.0.0", "0.1.2.3", "::",
		// Loopback.
		"127.0.0.1", "127.255.255.254", "::1",
		// RFC 1918 and unique local.
		"10.0.0.1", "10.255.255.255", "172.16.0.1", "172.31.255.254", "192.168.0.1", "192.168.255.255",
		"fc00::1", "fd12:3456::1",
		// Link-local.
		"169.254.0.1", "169.254.169.254", "fe80::1", "fe80::1%eth0",
		// CGNAT shared space.
		"100.64.0.1", "100.127.255.254",
		// The TUN and FakeIP ranges.
		"198.18.0.1", "198.19.255.254",
		// Multicast and broadcast.
		"224.0.0.1", "239.255.255.250", "255.255.255.255", "ff02::1", "ff05::2", "ff01::1",
		// IPv4-mapped forms.
		"::ffff:127.0.0.1", "::ffff:10.0.0.1", "::ffff:192.168.1.1", "::ffff:169.254.1.1",
		"::ffff:100.64.0.1", "::ffff:198.18.0.1", "::ffff:224.0.0.1", "::ffff:0.0.0.0",
		// NAT64 forms.
		"64:ff9b::7f00:1", "64:ff9b::a00:1", "64:ff9b::c0a8:101", "64:ff9b::a9fe:a9fe",
		"64:ff9b::6440:1", "64:ff9b::c612:1",
	}
	allowed := []string{
		"192.0.2.1", "198.51.100.7", "203.0.113.10", "8.8.8.8", "1.1.1.1",
		"172.15.255.255", "172.32.0.1", "100.63.255.255", "100.128.0.1", "198.17.255.255", "198.20.0.1",
		"2001:db8::1", "2606:4700::1111", "::ffff:203.0.113.10", "64:ff9b::cb00:710a",
	}
	for _, s := range blocked {
		if !Blocked(netip.MustParseAddr(s)) {
			t.Errorf("Blocked(%s) = false, want true", s)
		}
	}
	for _, s := range allowed {
		if Blocked(netip.MustParseAddr(s)) {
			t.Errorf("Blocked(%s) = true, want false", s)
		}
	}
	if !Blocked(netip.Addr{}) {
		t.Error("Blocked(zero Addr) = false")
	}
}

func TestCheckURL(t *testing.T) {
	long := "https://example.com/" + strings.Repeat("a", MaxURLBytes)
	atLimit := "https://example.com/" + strings.Repeat("a", MaxURLBytes-len("https://example.com/"))
	cases := []struct {
		url  string
		want error
	}{
		{"https://example.com/sub?token=x", nil},
		{"HTTPS://Example.COM:8443/api/sub/x", nil},
		{"https://203.0.113.10/sub", nil},
		{"https://[2001:db8::1]:443/sub", nil},
		{atLimit, nil},
		{long, ErrInvalidURL},
		{"http://example.com/sub", ErrInvalidURL},
		{"ftp://example.com/sub", ErrInvalidURL},
		{"example.com/sub", ErrInvalidURL},
		{"https:///sub", ErrInvalidURL},
		{"https://", ErrInvalidURL},
		{"https:example.com", ErrInvalidURL},
		{"https://user:pass@example.com/sub", ErrInvalidURL},
		{"https://user@example.com/sub", ErrInvalidURL},
		{"https://127.0.0.1/sub", ErrInvalidURL},
		{"https://[::1]/sub", ErrInvalidURL},
		{"https://10.0.0.1/sub", ErrInvalidURL},
		{"https://198.18.0.1/sub", ErrInvalidURL},
		{"https://[::ffff:192.168.1.1]/sub", ErrInvalidURL},
		{"https://[fe80::1%25eth0]/sub", ErrInvalidURL},
		{"https://example.com:port/sub", ErrInvalidURL},
		{"https://exa mple.com/", ErrInvalidURL},
		{"", ErrInvalidURL},
		{"happ://crypt4/abcdef", ErrEncryptedURL},
		{"happ://crypt/abcdef", ErrEncryptedURL},
		{"HAPP://CRYPT3/abcdef", ErrEncryptedURL},
		{"happ://add/https://example.com", ErrInvalidURL},
	}
	for _, c := range cases {
		err := CheckURL(c.url)
		if !errors.Is(err, c.want) || (c.want == nil && err != nil) {
			t.Errorf("CheckURL(%.60q) = %v, want %v", c.url, err, c.want)
		}
		if err != nil && strings.Contains(err.Error(), "example.com") {
			t.Errorf("CheckURL error quotes the URL: %v", err)
		}
	}
}

func TestHost(t *testing.T) {
	cases := map[string]string{
		"https://sub.example.com:8443/path?token=x": "sub.example.com",
		"https://203.0.113.10/sub":                  "203.0.113.10",
		"https://[2001:db8::1]:443/sub":             "2001:db8::1",
		"http://example.com/sub":                    "",
		"https://user@example.com/":                 "",
		"https://127.0.0.1/":                        "",
		"happ://crypt4/x":                           "",
	}
	for in, want := range cases {
		if got := Host(in); got != want {
			t.Errorf("Host(%q) = %q, want %q", in, got, want)
		}
	}
}
