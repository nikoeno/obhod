package subfetch

import (
	"encoding/base64"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The three metadata names in scope.
const (
	nameTitle    = "profile-title"
	nameUserinfo = "subscription-userinfo"
	nameInterval = "profile-update-interval"
)

// Meta is the subscription metadata in scope.
type Meta struct {
	// Title is profile-title: control characters removed, cut to
	// MaxTitleRunes; "" when absent.
	Title string
	// Usage is subscription-userinfo; nil when absent or malformed.
	Usage *Usage
	// UpdateInterval is profile-update-interval (whole hours); 0 when absent
	// or malformed.
	UpdateInterval time.Duration
}

// Usage is the traffic and expiry of the account.
type Usage struct {
	Upload, Download int64     // bytes
	Total            int64     // bytes; 0 = unlimited
	Expire           time.Time // zero = no expiry (expire=0 or absent)
}

// ParseMeta reads the three in-scope fields from name/value pairs (header names
// or "#name: value" body lines; names compared case-insensitively). Other
// names are ignored. When a name appears twice with different case, the
// first non-empty value in byte order of the names wins.
func ParseMeta(fields map[string]string) Meta {
	names := make([]string, 0, len(fields))
	for n := range fields {
		names = append(names, n)
	}
	sort.Strings(names)
	var m Meta
	var seenTitle, seenUsage, seenInterval bool
	for _, n := range names {
		v := strings.TrimSpace(fields[n])
		if v == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(n)) {
		case nameTitle:
			if !seenTitle {
				seenTitle = true
				m.Title = parseTitle(v)
			}
		case nameUserinfo:
			if !seenUsage {
				seenUsage = true
				m.Usage = parseUsage(v)
			}
		case nameInterval:
			if !seenInterval {
				seenInterval = true
				m.UpdateInterval = parseInterval(v)
			}
		}
	}
	return m
}

// Merge returns m with every field that m lacks taken from body: a header wins
// over a body line, field by field.
func (m Meta) Merge(body Meta) Meta {
	if m.Title == "" {
		m.Title = body.Title
	}
	if m.Usage == nil {
		m.Usage = body.Usage
	}
	if m.UpdateInterval == 0 {
		m.UpdateInterval = body.UpdateInterval
	}
	return m
}

func parseTitle(v string) string {
	const prefix = "base64:"
	if len(v) >= len(prefix) && strings.EqualFold(v[:len(prefix)], prefix) {
		dec, ok := decodeBase64(strings.TrimSpace(v[len(prefix):]))
		if !ok {
			return ""
		}
		v = dec
	}
	v = strings.ToValidUTF8(v, "")
	v = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == ' ' || r == ' ' {
			return -1
		}
		return r
	}, v)
	v = strings.TrimSpace(v)
	if utf8.RuneCountInString(v) > MaxTitleRunes {
		v = string([]rune(v)[:MaxTitleRunes])
		v = strings.TrimSpace(v)
	}
	return v
}

// decodeBase64 accepts the standard or URL alphabet, padding optional.
func decodeBase64(s string) (string, bool) {
	s = strings.TrimRight(s, "=")
	for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return string(b), true
		}
	}
	return "", false
}

func parseUsage(v string) *Usage {
	var u Usage
	known := false
	for _, part := range strings.Split(v, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		key, val, ok := strings.Cut(part, "=")
		if !ok {
			return nil
		}
		key = strings.ToLower(strings.TrimSpace(key))
		val = strings.TrimSpace(val)
		var dst *int64
		var expire int64
		switch key {
		case "upload":
			dst = &u.Upload
		case "download":
			dst = &u.Download
		case "total":
			dst = &u.Total
		case "expire":
			dst = &expire
		default:
			continue // unknown keys are ignored
		}
		n, ok := parseUint(val)
		if !ok {
			return nil
		}
		*dst = n
		known = true
		if key == "expire" {
			u.Expire = time.Time{}
			if n > 0 {
				u.Expire = time.Unix(n, 0).UTC()
			}
		}
	}
	if !known {
		return nil
	}
	return &u
}

func parseInterval(v string) time.Duration {
	n, ok := parseUint(v)
	if !ok || n <= 0 || n > math.MaxInt64/int64(time.Hour) {
		return 0
	}
	return time.Duration(n) * time.Hour
}

// parseUint parses a non-negative decimal integer made of ASCII digits only.
func parseUint(s string) (int64, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}
