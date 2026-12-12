# Module: subfetch

| Field | Value |
|---|---|
| Path | internal/pc/subfetch |
| Kind | child |
| Binary | – |
| Purpose | fetches a subscription (a provider's server list) over HTTPS from the physical uplink, with address, redirect, size and time limits, and reads its metadata |
| Consumers | internal/pc |
| Children | – |
| Uses libs | – |
| Build tags | – |
| Status | implemented (`docs/tasks/09-happ-subscriptions.md` M4, 2026-11-08; contract from `docs/tasks/09-happ-subscriptions.md` M1, 2026-11-08; decisions 45-53 in `api/desktop/API.md`) |

## Responsibility

The only network code of the subscription feature. It takes a subscription URL, downloads the response body over HTTPS from the physical uplink and resolves names through the app's DoH resolver, so the request never enters the TUN or FakeIP (decision 46). It reads the three metadata fields that are in scope and nothing else. It does not parse share links (that is `internal/pc/servers.ParseList`), store anything, or know about servers; `internal/pc` wires it and decides what to do with the result.

Network access goes through two interfaces that `internal/pc` implements: the uplink-following direct dialer (`lazyDirect`, `direct.go`) and the DoH resolver (`analyzer.NewDoHResolver` over that dialer). The module imports no sibling and no lib: standard library only.

**The URL is a secret** (it usually carries the account token). It exists only in the caller's argument and in the request on the wire. No error, log line or returned value contains it or any part of it (scheme, host, path, query). This module never logs.

## Public API

```go
package subfetch

// Limits (decision 47).
const (
    MaxURLBytes       = 2 << 10        // a longer URL is refused by CheckURL
    MaxBodyBytes      = 1 << 20        // after decompression
    MaxHeaderBytes    = 64 << 10       // http.Transport.MaxResponseHeaderBytes
    MaxRedirects      = 3
    DefaultTimeout    = 30 * time.Second // the whole fetch, redirects and body included
    MaxTitleRunes     = 60
)

// Dialer opens a TCP connection from the physical uplink (pc passes lazyDirect).
type Dialer interface {
    DialContext(ctx context.Context, network, addr string) (net.Conn, error)
}

// Resolver resolves a host name through DoH (pc passes the analyzer's DoH resolver).
// The system resolver is never used.
type Resolver interface {
    LookupIP(ctx context.Context, host string) ([]netip.Addr, error)
}

type Options struct {
    Dialer    Dialer         // required
    Resolver  Resolver       // required
    UserAgent string         // required; pc sets "obhod/<version>" (decision 45)
    Timeout   time.Duration  // 0 = DefaultTimeout
    RootCAs   *x509.CertPool // nil = the system roots; tests and the lab pass their test CA
}

type Fetcher struct{ /* an http.Client built once; safe for concurrent use */ }

func New(o Options) (*Fetcher, error) // an error only for a missing Dialer, Resolver or UserAgent

// Fetch downloads rawURL. It calls CheckURL first and returns its error (ErrInvalidURL or
// ErrEncryptedURL) unchanged. Every other failure is an *Error (or ctx.Err()
// unchanged when the caller's context ended), never an *url.Error or a wrapped transport error.
func (f *Fetcher) Fetch(ctx context.Context, rawURL string) (Response, error)

type Response struct {
    Body []byte // decompressed, at most MaxBodyBytes; may be empty (the caller decides)
    Meta Meta   // from the response headers only
}

// CheckURL is the shape check (decision 51): https only, a host, no user info,
// at most MaxURLBytes, and an IP-literal host that is not Blocked. pc also calls it
// when a subscription is added, so a bad URL is refused before anything is stored.
func CheckURL(rawURL string) error // ErrInvalidURL or ErrEncryptedURL; the text never quotes the URL

// Host returns the URL's host name (no port, no user info, no path), for the
// non-secret Subscription.host (decision 17); "" when CheckURL would fail.
func Host(rawURL string) string

// Blocked reports whether a may not be dialed (decision 51): unspecified, loopback,
// private (RFC 1918, fc00::/7), link-local (169.254.0.0/16, fe80::/10), CGNAT shared
// space (100.64.0.0/10), 198.18.0.0/15 (the TUN and FakeIP ranges), multicast,
// broadcast, and the IPv4-mapped and NAT64 (64:ff9b::/96) forms of any of them.
func Blocked(a netip.Addr) bool

// Metadata.
type Meta struct {
    Title          string        // profile-title: control characters removed, cut to MaxTitleRunes; "" when absent
    Usage          *Usage        // subscription-userinfo; nil when absent or malformed
    UpdateInterval time.Duration // profile-update-interval (whole hours); 0 when absent or malformed
}
type Usage struct {
    Upload, Download int64     // bytes
    Total            int64     // bytes; 0 = unlimited
    Expire           time.Time // zero = no expiry (expire=0 or absent)
}

// ParseMeta reads the three in-scope fields from name/value pairs (header names
// or "#name: value" body lines; names compared case-insensitively). Other names are ignored.
func ParseMeta(fields map[string]string) Meta

// Merge returns m with every field that m lacks taken from body: a header wins over a body line.
func (m Meta) Merge(body Meta) Meta

// Errors.
type Error struct{ Code string } // Error() is a fixed sentence per code; it never contains the URL
const (
    CodeNetwork        = "network"         // DNS (DoH) failure, no route, refused, reset, timeout
    CodeTLS            = "tls"             // handshake failure, bad or untrusted certificate, wrong name
    CodeHTTPStatus     = "http_status"     // a status other than 200, or a redirect that breaks the rules
    CodeTooLarge       = "too_large"       // body over MaxBodyBytes after decompression, or headers over MaxHeaderBytes
    CodeBlockedAddress = "blocked_address" // every address of the host (or an IP literal) is Blocked
    CodeEncrypted      = "encrypted"       // the response has an encrypt-tag header (Happ-encrypted body)
)
func CodeOf(err error) string // the Code of an *Error; "" for nil and for context errors, "network" for anything else

var (
    ErrInvalidURL   error // CheckURL: not https, no host, user info, too long, blocked IP literal, not a URL
    ErrEncryptedURL error // CheckURL: a happ://crypt* link (refused with a sentence asking for the plain URL)
)
```

## Behavior / contract

### The request

- One `GET` per fetch. Headers sent: `User-Agent` (from `Options`), `Accept: */*`, `Accept-Encoding: gzip` (added by the transport). No cookies (no jar), no `Referer`, no `X-Hwid`, no `X-Device-*`, no other identifying header (decision 45).
- `http.Transport` built once: `Proxy: nil` (environment proxy variables are ignored), `DisableKeepAlives: true`, `MaxResponseHeaderBytes: MaxHeaderBytes`, `TLSHandshakeTimeout` 10 s, a `TLSClientConfig` with `RootCAs` and **never** `InsecureSkipVerify`. Transparent gzip decompression stays on.
- Dial function: split `host:port`; an IP literal is used as is; a name is resolved with `Resolver.LookupIP` (never the system resolver). Addresses that are `Blocked` are dropped; if none is left the fetch fails with `blocked_address` and nothing is dialed. The rest are dialed in the resolver's order through `Dialer.DialContext` until one connects. The check happens on the address that is actually dialed, so a name that resolves to a private address after a redirect is caught too.
- `http.Client.Timeout` is `Options.Timeout`, and the caller's context bounds it as well. A cancelled context returns `ctx.Err()` (which never contains the URL).

### Redirects

- At most `MaxRedirects` (3). Each hop must be `https` and pass `CheckURL`; its address is checked again by the dial function. No `Referer` is sent on any hop (`CheckRedirect` deletes it).
- A fourth redirect, a redirect to `http`, or a redirect to an invalid URL ends the fetch with `http_status`. A redirect to a blocked address ends it with `blocked_address`, and nothing is dialed there.

### The response

- Only status 200 is accepted; everything else is `http_status` (the status number is not returned).
- An `encrypt-tag` header (any value) on a 200 response is `encrypted`; the body is not read. (A non-200 status is checked first and stays `http_status`.) A body that fails to decompress is `network`.
- The body is read through `io.LimitReader(MaxBodyBytes+1)` **after** decompression, so a gzip bomb hits the limit; more than `MaxBodyBytes` is `too_large`.
- Response headers are read for the three metadata fields only. Other provider headers (`routing`, `new-url`, `fallback-url`, `tun-*`, DNS, `change-user-agent` and so on) are ignored, never followed (the out-of-scope table of `docs/tasks/09-happ-subscriptions.md`).

### Metadata

- `profile-title`: a value starting with `base64:` is decoded (standard or URL alphabet, padding optional); control characters and line breaks are removed, spaces trimmed, cut to `MaxTitleRunes` (60) runes. Happ's own limit is 25; we keep up to 60 to match server names.
- `subscription-userinfo`: `upload=N; download=N; total=N; expire=N` in any order, separators `;` with optional spaces. Each value is a non-negative decimal integer; `total=0` means unlimited and `expire=0` or a missing `expire` means no expiry (`expire` is Unix seconds). A malformed string (a non-number, a negative number, an unknown shape) gives `Usage == nil`; unknown keys are ignored.
- `profile-update-interval`: a positive whole number of hours, else 0. Clamping to the allowed range is `internal/pc`'s job.
- `Merge`: a header wins over a body line, field by field.

### Errors and the URL

`*url.Error` from `http.Client` contains the URL. It is never returned, wrapped or logged: every error is mapped to an `*Error` code inside `Fetch`, and the original error is dropped. The `Error()` sentences are fixed, for example `subfetch: the subscription server could not be reached` (`network`). A leak test (M4) plants a token in the URL's host, path, query and user info and checks that it appears in no returned error for every failure case.

## Config

None of its own. `internal/pc` passes `Options.Timeout` from `subscriptions.fetch_timeout` in `app.yaml` (see `internal/pc/API.md`).

## Errors

See the Public API block: `*Error` with one of six codes, `ErrInvalidURL`, `ErrEncryptedURL`, or the caller's `ctx.Err()`.

## Testing

Implemented in M4 (`fetch_test.go`, `url_test.go`, `meta_test.go`); needs no root and no real network (`httptest.NewTLSServer` with its certificate in `RootCAs`, a fake `Dialer` that dials the test server whatever address it is given, a fake `Resolver` that records every call):

- Base64, plain and gzip bodies; header and body metadata; header priority (`Merge`); malformed `subscription-userinfo`; `base64:` titles; control characters and long titles.
- Each failure maps to its code: status 403, 404, 500; a certificate from another CA; a timeout (short `Timeout`); a body over the limit, including a gzip bomb; `encrypt-tag`.
- Redirect limit (3 pass, 4 fail); HTTPS to HTTP refused; a redirect to a blocked address refused and the fake dialer never called for it; no `Referer` on any hop.
- `Blocked` table: loopback, RFC 1918, link-local, CGNAT, `198.18.0.0/15`, multicast, the IPv6 equivalents, IPv4-mapped and NAT64 forms; public documentation addresses are not blocked.
- Requests carry the configured `User-Agent` and no `X-Hwid`; `HTTPS_PROXY` set in the test environment is ignored.
- The fake resolver is used for every name; no system lookup happens.
- Leak test: the URL token appears in no returned error, including all the failing cases above.
- `CheckURL`: http, user info, too long, no host, `happ://crypt` (`ErrEncryptedURL`), blocked IP literals.

## Out of scope

Parsing share links, storage, scheduling, tunnel fallback (decision 46), Happ-encrypted bodies and links, Happ's limited links (`installid`, `check.happ-proxy.com`), any provider-pushed setting, `new-url` / `fallback-url`.

## Bootstrap

`doc.go` only (package clause and doc comment), M1 of `docs/tasks/09-happ-subscriptions.md`.
