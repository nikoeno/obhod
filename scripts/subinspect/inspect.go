package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	bom = string(rune(0xFEFF))

	// otherLabel is the bucket for every label that may not be printed.
	otherLabel = "<other>"

	maxLabelLen     = 24
	maxDigitRun     = 8  // this many digits in a row looks like an identifier
	minHexRun       = 12 // this many hex characters in a row looks like a token
	minMixedSegment = 12 // a long segment of letters and digits looks like a token
)

// Detected formats.
const (
	formatPlain     = "plain"
	formatBase64Std = "base64-standard"
	formatBase64URL = "base64-url"
	formatJSON      = "json"
	formatClash     = "clash-yaml"
	formatHTML      = "html"
	formatEncrypted = "encrypted"
	formatEmpty     = "empty"
	formatUnknown   = "unknown"
)

var (
	knownTypes = map[string]bool{
		"tcp": true, "ws": true, "grpc": true, "http": true, "h2": true, "httpupgrade": true,
		"quic": true, "xhttp": true, "splithttp": true, "kcp": true, "mkcp": true, "raw": true,
	}
	knownSecurities = map[string]bool{"none": true, "tls": true, "reality": true, "auto": true}
	knownEncryption = map[string]bool{
		"none": true, "aes-128-gcm": true, "chacha20-poly1305": true, "auto": true, "zero": true,
	}
)

// safeLabel is the single filter for every free-form label taken from a
// response. It returns the lowercased label if it may be printed and otherLabel
// if not. A provider could put a secret in any of these labels.
func safeLabel(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" || len(s) > maxLabelLen {
		return otherLabel
	}
	hasLetter := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z':
			hasLetter = true
		case c >= '0' && c <= '9', c == '.', c == '_', c == '+', c == '-':
		default:
			return otherLabel
		}
	}
	if !hasLetter || looksLikeHost(s) || looksLikeToken(s) {
		return otherLabel
	}
	return s
}

// looksLikeHost reports a dot between two non-empty parts, as in a domain name
// or a dotted address. The label's characters alone would let those through.
func looksLikeHost(s string) bool {
	i := strings.IndexByte(s, '.')
	return i > 0 && i < len(s)-1
}

// looksLikeToken reports a run of digits, a long hex string or UUID, or a long
// segment mixing letters and digits. s is lowercase.
func looksLikeToken(s string) bool {
	digits, hex := 0, 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		isDigit := c >= '0' && c <= '9'
		if isDigit {
			digits++
		} else {
			digits = 0
		}
		switch {
		case isDigit || (c >= 'a' && c <= 'f'):
			hex++
		case c != '-': // a UUID's hyphens do not end its hex run
			hex = 0
		}
		if digits >= maxDigitRun || hex >= minHexRun {
			return true
		}
	}
	for _, seg := range strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune("-._+", r) }) {
		if len(seg) >= minMixedSegment && strings.ContainsAny(seg, "0123456789") && strings.ContainsAny(seg, "abcdefghijklmnopqrstuvwxyz") {
			return true
		}
	}
	return false
}

// typeLabel, securityLabel and encryptionLabel use allowlists, because a hex or
// UUID-looking value passes the character filter.
func typeLabel(v string) string { return allowed(v, knownTypes) }

func securityLabel(v string) string { return allowed(v, knownSecurities) }

func encryptionLabel(v string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(v)), "mlkem768x25519plus") {
		return "mlkem"
	}
	return allowed(v, knownEncryption)
}

func allowed(v string, known map[string]bool) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if known[v] {
		return v
	}
	return otherLabel
}

// headerFlag records one watched response header.
type headerFlag struct {
	present bool
	base64  bool
}

// summary holds only numbers and labels that have passed a filter. It keeps no
// reference to the body or the header values.
type summary struct {
	status      int
	redirects   int
	bodyBytes   int
	truncated   bool
	format      string
	headerNames map[string]int
	encryptTag  bool
	userinfo    headerFlag
	title       headerFlag
	interval    headerFlag

	schemes     map[string]int
	types       map[string]int
	securities  map[string]int
	encryptions map[string]int
	metadata    map[string]int
	happKinds   map[string]int
	undecodable int
	blank       int
	other       int

	jsonKind  string
	jsonCount int
}

// summarize reduces a response to a summary.
func summarize(r response) summary {
	s := summary{
		status:      r.status,
		redirects:   r.redirects,
		bodyBytes:   len(r.body),
		truncated:   r.truncated,
		headerNames: map[string]int{},
		schemes:     map[string]int{},
		types:       map[string]int{},
		securities:  map[string]int{},
		encryptions: map[string]int{},
		metadata:    map[string]int{},
		happKinds:   map[string]int{},
	}
	for name := range r.header {
		label := safeLabel(name)
		if label != otherLabel {
			label = http.CanonicalHeaderKey(label)
		}
		s.headerNames[label]++
	}
	_, s.encryptTag = r.header["Encrypt-Tag"]
	s.userinfo = watch(r.header, "Subscription-Userinfo")
	s.title = watch(r.header, "Profile-Title")
	s.interval = watch(r.header, "Profile-Update-Interval")

	format, text := detectFormat(string(r.body), r.truncated, &s)
	if format != formatJSON && format != formatEmpty {
		s.countLines(text, r.truncated)
	}
	s.format = format
	if s.encryptTag || s.happKinds["crypt"] > 0 {
		s.format = formatEncrypted
	}
	return s
}

func watch(h http.Header, name string) headerFlag {
	values, ok := h[name]
	f := headerFlag{present: ok}
	for _, v := range values {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(v)), "base64:") {
			f.base64 = true
		}
	}
	return f
}

// detectFormat returns the body's format and the text whose lines should be
// counted, which for base64 is the decoded text. Base64 around JSON or YAML is
// reported as the inner format.
func detectFormat(body string, truncated bool, s *summary) (format, text string) {
	text = strings.TrimPrefix(body, bom)
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return formatEmpty, ""
	}
	if f := structuredFormat(trimmed, truncated, s); f != "" {
		return f, text
	}
	if looksPlain(trimmed) {
		return formatPlain, text
	}
	decoded, alphabet, ok := decodeBase64(trimmed, truncated)
	if !ok {
		return formatUnknown, text
	}
	decoded = strings.TrimPrefix(decoded, bom)
	if truncated {
		decoded = trimPartialRune(decoded)
	}
	inner := strings.TrimSpace(decoded)
	if inner == "" || !utf8.ValidString(inner) || strings.ContainsFunc(inner, isBinaryRune) {
		return formatUnknown, text
	}
	if f := structuredFormat(inner, truncated, s); f != "" {
		if f == formatHTML {
			return formatUnknown, text
		}
		return f, decoded
	}
	if looksPlain(inner) {
		return alphabet, decoded
	}
	return formatUnknown, text
}

func isBinaryRune(r rune) bool {
	return r < 0x20 && r != '\t' && r != '\n' && r != '\r'
}

// trimPartialRune drops an incomplete character left at the end by a cut.
func trimPartialRune(s string) string {
	for i := 0; i < utf8.UTFMax-1 && s != ""; i++ {
		r, size := utf8.DecodeLastRuneInString(s)
		if r != utf8.RuneError || size != 1 {
			break
		}
		s = s[:len(s)-1]
	}
	return s
}

// structuredFormat recognises JSON, HTML and Clash YAML, or returns "".
func structuredFormat(trimmed string, truncated bool, s *summary) string {
	if trimmed[0] == '[' || trimmed[0] == '{' {
		if kind, count, ok := jsonShape(trimmed, truncated); ok {
			s.jsonKind, s.jsonCount = kind, count
			return formatJSON
		}
	}
	lower := strings.ToLower(trimmed[:min(len(trimmed), 32)])
	for _, p := range []string{"<!doctype html", "<html", "<head", "<body", "<title", "<meta", "<script"} {
		if strings.HasPrefix(lower, p) {
			return formatHTML
		}
	}
	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimRight(line, " \t\r")
		if line == "proxies:" || line == "proxy-groups:" || line == "proxy-providers:" {
			return formatClash
		}
	}
	return ""
}

// jsonShape returns the top-level kind and element count and nothing else. A
// truncated document reports the elements read before the cut.
func jsonShape(s string, truncated bool) (kind string, count int, ok bool) {
	dec := json.NewDecoder(strings.NewReader(s))
	tok, err := dec.Token()
	if err != nil {
		return "", 0, false
	}
	delim, isDelim := tok.(json.Delim)
	if !isDelim {
		return "", 0, false
	}
	kind = "array"
	if delim == '{' {
		kind = "object"
	}
	for dec.More() {
		if kind == "object" {
			if _, err := dec.Token(); err != nil {
				return kind, count, truncated
			}
		}
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return kind, count, truncated
		}
		count++
	}
	if _, err := dec.Token(); err != nil {
		return kind, count, truncated
	}
	if _, err := dec.Token(); err != io.EOF {
		return kind, count, truncated
	}
	return kind, count, true
}

// looksPlain reports a text holding a link, or holding only # lines.
func looksPlain(text string) bool {
	onlyComments := true
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if _, _, ok := splitLink(line); ok {
			return true
		}
		if line[0] != '#' {
			onlyComments = false
		}
	}
	return onlyComments
}

// decodeBase64 decodes whole-body base64 in either alphabet, with or without
// padding and line wraps. A truncated body loses its incomplete last group.
func decodeBase64(s string, truncated bool) (decoded, format string, ok bool) {
	s = strings.NewReplacer("\r", "", "\n", "", "\t", "", " ", "").Replace(s)
	if truncated {
		s = s[:len(s)-len(s)%4]
	}
	raw, ok := decodeRaw(s)
	if !ok {
		return "", "", false
	}
	if strings.ContainsAny(s, "-_") {
		return raw, formatBase64URL, true
	}
	return raw, formatBase64Std, true
}

func decodeRaw(s string) (string, bool) {
	s = strings.TrimRight(s, "=")
	enc := base64.RawStdEncoding
	if strings.ContainsAny(s, "-_") {
		enc = base64.RawURLEncoding
	}
	b, err := enc.DecodeString(s)
	if err != nil {
		return "", false
	}
	return string(b), true
}

// splitLink returns a line's lowercased scheme and the rest after "://".
func splitLink(line string) (scheme, rest string, ok bool) {
	i := strings.Index(line, "://")
	if i <= 0 {
		return "", "", false
	}
	for j := 0; j < i; j++ {
		c := line[j] | 0x20 // lowercases letters; other bytes fail the checks below
		isLetter := c >= 'a' && c <= 'z'
		isOther := line[j] >= '0' && line[j] <= '9' || line[j] == '+' || line[j] == '-' || line[j] == '.'
		if !isLetter && (j == 0 || !isOther) {
			return "", "", false
		}
	}
	return strings.ToLower(line[:i]), line[i+3:], true
}

// countLines fills in the line and link counts. A truncated text loses its
// incomplete last line.
func (s *summary) countLines(text string, truncated bool) {
	if truncated {
		i := strings.LastIndexByte(text, '\n')
		text = text[:i+1]
	}
	lines := strings.Split(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1] // the final newline ends a line; it does not start one
	}
	for _, line := range lines {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
			s.blank++
		case line[0] == '#':
			s.countComment(line)
		default:
			scheme, rest, ok := splitLink(line)
			if !ok {
				s.other++
				continue
			}
			s.schemes[safeLabel(scheme)]++
			s.countLink(scheme, rest)
		}
	}
}

// countComment counts a "#name: value" line by name. The value is not read.
func (s *summary) countComment(line string) {
	i := strings.IndexByte(line, ':')
	if i < 0 {
		s.other++
		return
	}
	s.metadata[safeLabel(line[1:i])]++
}

func (s *summary) countLink(scheme, rest string) {
	switch scheme {
	case "happ":
		s.countHapp(rest)
	case "vmess":
		s.countVmess(rest)
	default:
		s.countQuery(rest)
	}
}

func (s *summary) countHapp(rest string) {
	kind := rest
	if i := strings.IndexAny(kind, "/?#"); i >= 0 {
		kind = kind[:i]
	}
	if strings.HasPrefix(strings.ToLower(kind), "crypt") {
		kind = "crypt"
	}
	s.happKinds[safeLabel(kind)]++
}

// countVmess decodes the payload in memory and keeps only its net and tls
// fields, as allowlisted labels.
func (s *summary) countVmess(rest string) {
	if i := strings.IndexAny(rest, "?#"); i >= 0 {
		rest = rest[:i]
	}
	raw, ok := decodeRaw(rest)
	if !ok {
		s.undecodable++
		return
	}
	var payload struct {
		Net any `json:"net"`
		TLS any `json:"tls"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		s.undecodable++
		return
	}
	if payload.Net != nil && payload.Net != "" {
		v, _ := payload.Net.(string)
		s.types[typeLabel(v)]++
	}
	if payload.TLS != nil && payload.TLS != "" {
		v, _ := payload.TLS.(string)
		s.securities[securityLabel(v)]++
	}
}

func (s *summary) countQuery(rest string) {
	if i := strings.IndexByte(rest, '#'); i >= 0 {
		rest = rest[:i]
	}
	i := strings.IndexByte(rest, '?')
	if i < 0 {
		return
	}
	for _, pair := range strings.Split(rest[i+1:], "&") {
		key, value, _ := strings.Cut(pair, "=")
		if v, err := url.QueryUnescape(value); err == nil {
			value = v
		}
		switch strings.ToLower(key) {
		case "type":
			s.types[typeLabel(value)]++
		case "security":
			s.securities[securityLabel(value)]++
		case "encryption":
			s.encryptions[encryptionLabel(value)]++
		}
	}
}

// String renders the summary as stable, sorted lines with fixed labels.
func (s summary) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "status: %d\n", s.status)
	fmt.Fprintf(&b, "redirects: %d\n", s.redirects)
	fmt.Fprintf(&b, "body bytes: %d\n", s.bodyBytes)
	if s.truncated {
		b.WriteString("body: truncated at limit\n")
	}
	fmt.Fprintf(&b, "format: %s\n", s.format)
	writeCounts(&b, "header", s.headerNames)
	fmt.Fprintf(&b, "flag encrypt-tag: %s\n", yesNo(s.encryptTag))
	writeFlag(&b, "subscription-userinfo", s.userinfo)
	writeFlag(&b, "profile-title", s.title)
	writeFlag(&b, "profile-update-interval", s.interval)
	if s.jsonKind != "" {
		fmt.Fprintf(&b, "json kind: %s\n", s.jsonKind)
		fmt.Fprintf(&b, "json elements: %d\n", s.jsonCount)
	}
	writeCounts(&b, "scheme", s.schemes)
	writeCounts(&b, "type", s.types)
	writeCounts(&b, "security", s.securities)
	writeCounts(&b, "encryption", s.encryptions)
	fmt.Fprintf(&b, "vmess-undecodable: %d\n", s.undecodable)
	writeCounts(&b, "metadata", s.metadata)
	writeCounts(&b, "happ kind", s.happKinds)
	fmt.Fprintf(&b, "blank lines: %d\n", s.blank)
	fmt.Fprintf(&b, "other lines: %d\n", s.other)
	return b.String()
}

func writeCounts(b *strings.Builder, label string, counts map[string]int) {
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(b, "%s %s: %d\n", label, k, counts[k])
	}
}

func writeFlag(b *strings.Builder, name string, f headerFlag) {
	fmt.Fprintf(b, "flag %s: %s\n", name, yesNo(f.present))
	fmt.Fprintf(b, "flag %s base64: %s\n", name, yesNo(f.base64))
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}
