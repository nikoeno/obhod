# Module: fakesub

| Field | Value |
|---|---|
| Path | lab/fakesub |
| Kind | lab |
| Binary | – |
| Purpose | serves a scripted subscription endpoint (status, headers, body, delay, redirect) with a request log |
| Consumers | lab |
| Children | – |
| Uses libs | – |
| Build tags | – |
| Status | implemented (task 09 M8) |

## Responsibility

The fake provider of the subscription scenarios. It answers HTTPS requests with a script per path and logs what each request showed, so a scenario proves which address, which name (SNI) and which headers the app used instead of guessing. It takes a listener and a `*tls.Config` from the caller (the `lab` root creates the listener inside a namespace and issues the certificate from the test CA), so it has no build tag and its tests run on any OS without root. The log is in memory only; nothing is written to a file or sent anywhere.

## Public API

```go
package fakesub

type Script struct {
    Status   int               // default 200 (302 when Redirect is set)
    Header   map[string]string // e.g. subscription-userinfo, profile-title, encrypt-tag
    Body     []byte
    Gzip     bool              // Body gzip-compressed, Content-Encoding: gzip
    Delay    time.Duration     // before the answer (timeouts, a fetch that stays open)
    Redirect string            // a Location to send with a 3xx Status
}

type Request struct {
    Source      netip.Addr // the address the request came from (ClientAddr(isp) or the VPS)
    SNI, Path   string
    UserAgent   string
    HeaderNames []string   // names only, never values; canonical, sorted
    At          time.Time
}

type Server struct{ /* ... */ }

func New(ln net.Listener, tc *tls.Config) *Server // serves HTTPS (HTTP/1.1) on ln until Close
func (s *Server) Set(path string, sc Script)      // replace the script of a path; unknown paths are 404
func (s *Server) Requests() []Request             // in arrival order, a copy
func (s *Server) Close() error                    // idempotent
```

## Behavior / contract

- Paths match exactly, without the query string (`/<token>/`). Every request is logged, 404s included, when it arrives (before `Delay`), so a test can see a fetch that is still open.
- `Set` copies the script. A script can be replaced between requests.
- `Close` stops accepting, drops open connections and closes the listener.
- The server never contacts anything: it only answers.

## Config

None. The caller owns the listener and the TLS configuration (a `GetCertificate` callback lets the lab swap the certificate while the server runs).

## Errors

`New` cannot fail. Serve errors after `Close` are ignored.

## Testing

Unit tests on loopback with a self-signed certificate: scripted headers and body, 404 and its log entry, status and redirect, gzip, delay (logged at arrival, answered late), the request log (names only, source, SNI, path, User-Agent), `Set` replacing a script and `Close` twice.

## Out of scope

Anything on the real network; the `lab` root wires it into a namespace and the DoH zone (`Lab.AddSubscriptionHost`).
