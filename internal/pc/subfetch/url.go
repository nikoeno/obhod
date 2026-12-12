package subfetch

import (
	"net/netip"
	"net/url"
	"strings"
)

// CheckURL is the shape check (decision 51): https only, a host, no user info,
// at most MaxURLBytes, and an IP-literal host that is not Blocked. It returns
// ErrInvalidURL or ErrEncryptedURL; the text never quotes the URL.
func CheckURL(rawURL string) error {
	_, err := checkURL(rawURL)
	return err
}

// Host returns the URL's host name (no port, no user info, no path), for the
// non-secret Subscription.host, or "" when CheckURL would fail.
func Host(rawURL string) string {
	u, err := checkURL(rawURL)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func checkURL(rawURL string) (*url.URL, error) {
	if len(rawURL) > MaxURLBytes {
		return nil, ErrInvalidURL
	}
	if len(rawURL) >= len("happ://crypt") && strings.EqualFold(rawURL[:len("happ://crypt")], "happ://crypt") {
		return nil, ErrEncryptedURL
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, ErrInvalidURL
	}
	if u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Hostname() == "" {
		return nil, ErrInvalidURL
	}
	if a, ok := literalAddr(u.Hostname()); ok && Blocked(a) {
		return nil, ErrInvalidURL
	}
	return u, nil
}

// literalAddr parses an IP-literal host (zone allowed).
func literalAddr(host string) (netip.Addr, bool) {
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return a, true
}

var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),          // "this network", includes unspecified
	netip.MustParsePrefix("100.64.0.0/10"),      // CGNAT shared space
	netip.MustParsePrefix("198.18.0.0/15"),      // the TUN and FakeIP ranges
	netip.MustParsePrefix("255.255.255.255/32"), // limited broadcast
}

var nat64 = netip.MustParsePrefix("64:ff9b::/96")

// Blocked reports whether a may not be dialed (decision 51): unspecified,
// loopback, private (RFC 1918, fc00::/7), link-local (169.254.0.0/16,
// fe80::/10), CGNAT shared space (100.64.0.0/10), 198.18.0.0/15, multicast,
// broadcast, and the IPv4-mapped and NAT64 (64:ff9b::/96) forms of any of
// them. An invalid address is blocked.
func Blocked(a netip.Addr) bool {
	if !a.IsValid() {
		return true
	}
	a = a.WithZone("").Unmap()
	if a.Is6() && nat64.Contains(a) {
		b := a.As16()
		a = netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]})
	}
	if a.IsUnspecified() || a.IsLoopback() || a.IsPrivate() ||
		a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsInterfaceLocalMulticast() || a.IsMulticast() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(a) {
			return true
		}
	}
	return false
}
