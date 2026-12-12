package servers

import (
	"encoding/base64"
	"errors"
	"strings"
	"unicode/utf8"
)

// Subscription limits (decision 47).
const (
	MaxSubscriptions       = 5       // stored subscriptions
	MaxSubscriptionServers = 100     // servers per subscription, after duplicates are removed
	MaxListBytes           = 1 << 20 // a body for ParseList
	MaxURLBytes            = 2 << 10 // a stored subscription URL
)

// List is a parsed subscription body.
type List struct {
	Servers []Parsed // in body order, duplicates removed by identity, at most MaxSubscriptionServers
	// Meta holds the "#name: value" body lines for profile-title,
	// subscription-userinfo and profile-update-interval only (lowercase
	// names, raw values; the first value of each wins).
	Meta   map[string]string
	Counts Counts
}

// Counts never holds line text, so no error or log line built from it can quote one.
type Counts struct {
	Servers            int `json:"servers"`            // usable servers
	SkippedUnsupported int `json:"skippedUnsupported"` // a known link this version cannot use
	SkippedInvalid     int `json:"skippedInvalid"`     // a malformed link (pc adds dry-run failures)
	SkippedDuplicate   int `json:"skippedDuplicate"`   // same identity earlier in the list or owned elsewhere
	Truncated          int `json:"truncated"`          // usable servers past MaxSubscriptionServers
	Ignored            int `json:"ignored"`            // happ:// provider directives (never applied)
}

// metaNames are the body metadata lines ParseList keeps.
var metaNames = map[string]bool{
	"profile-title": true, "subscription-userinfo": true, "profile-update-interval": true,
}

// ParseList turns a fetched subscription body into its usable servers and
// counts. It is pure: no file, no network, no process. Its errors are fixed
// sentences (ErrTooLarge, ErrFormat, ErrEmpty); zero usable servers with some
// lines is not an error.
func ParseList(body []byte) (List, error) {
	if len(body) > MaxListBytes {
		return List{}, newError(ErrTooLarge, "The subscription is too large.")
	}
	text := strings.TrimPrefix(string(body), bomMark)
	if strings.TrimSpace(text) == "" {
		return List{}, errEmpty()
	}
	if err := checkFormat(text); err != nil {
		return List{}, err
	}
	meta := map[string]string{}
	if !isPlainList(text) {
		// Plain "#name: value" and blank lines may come before a base64
		// body; they are metadata and win over the same name inside it.
		lines := strings.Split(text, "\n")
		i := 0
		for ; i < len(lines); i++ {
			line := strings.TrimSpace(lines[i])
			if line != "" && line[0] != '#' {
				break
			}
			addMeta(meta, line)
		}
		dec, ok := decodeListB64(strings.Join(lines[i:], "\n"))
		if !ok {
			return List{}, errFormat()
		}
		text = strings.TrimPrefix(dec, bomMark)
		if strings.TrimSpace(text) == "" {
			return List{}, errEmpty()
		}
		if err := checkFormat(text); err != nil {
			return List{}, err
		}
	}

	out := List{Servers: []Parsed{}, Meta: meta}
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if len(line) > MaxInputBytes {
			out.Counts.SkippedInvalid++
			continue
		}
		if line[0] == '#' {
			addMeta(out.Meta, line)
			continue
		}
		if hasPrefixFold(line, "happ://") && !hasPrefixFold(line, happCrypt) {
			out.Counts.Ignored++
			continue
		}
		p, err := Parse(line)
		if err != nil {
			if errors.Is(err, ErrUnsupportedProtocol) || errors.Is(err, ErrEncrypted) {
				out.Counts.SkippedUnsupported++
			} else {
				out.Counts.SkippedInvalid++
			}
			continue
		}
		id, ok := identity(p.Outbound)
		if !ok {
			out.Counts.SkippedInvalid++
			continue
		}
		if seen[id] {
			out.Counts.SkippedDuplicate++
			continue
		}
		seen[id] = true
		if len(out.Servers) >= MaxSubscriptionServers {
			out.Counts.Truncated++
			continue
		}
		out.Servers = append(out.Servers, p)
	}
	out.Counts.Servers = len(out.Servers)
	return out, nil
}

// addMeta records a "#name: value" line of one of the metaNames; the first
// value of a name wins. Other lines are ignored.
func addMeta(meta map[string]string, line string) {
	if line == "" || line[0] != '#' {
		return
	}
	name, value, ok := strings.Cut(line[1:], ":")
	name = strings.ToLower(strings.TrimSpace(name))
	if ok && metaNames[name] {
		if _, have := meta[name]; !have {
			meta[name] = strings.TrimSpace(value)
		}
	}
}

func errFormat() error {
	return newError(ErrFormat, "The subscription is not a list of server links (JSON, Clash and web pages are not supported).")
}

func errEmpty() error { return newError(ErrEmpty, "The subscription is empty.") }

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// checkFormat rejects what is clearly not a share-link list: binary data,
// JSON, HTML or XML, and Clash YAML.
func checkFormat(text string) error {
	if !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
		return errFormat()
	}
	switch strings.TrimSpace(text)[0] {
	case '[', '{', '<':
		return errFormat()
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "proxies:") {
			return errFormat()
		}
	}
	return nil
}

// isPlainList reports whether the first non-blank line that is not a "#" line
// is a link. A body with only "#" lines is plain too.
func isPlainList(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		return strings.Contains(line, "://")
	}
	return true
}

// decodeListB64 decodes the whole body as base64 (standard or URL alphabet,
// with or without padding, line breaks and spaces removed).
func decodeListB64(text string) (string, bool) {
	var b strings.Builder
	b.Grow(len(text))
	for i := 0; i < len(text); i++ {
		switch c := text[i]; c {
		case ' ', '\t', '\r', '\n':
		default:
			b.WriteByte(c)
		}
	}
	s := strings.TrimRight(b.String(), "=")
	if s == "" {
		return "", false
	}
	for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		if dec, err := enc.DecodeString(s); err == nil {
			return string(dec), true
		}
	}
	return "", false
}
