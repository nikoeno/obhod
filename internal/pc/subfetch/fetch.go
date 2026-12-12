package subfetch

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// Limits (decision 47).
const (
	MaxURLBytes    = 2 << 10          // a longer URL is refused by CheckURL
	MaxBodyBytes   = 1 << 20          // after decompression
	MaxHeaderBytes = 64 << 10         // http.Transport.MaxResponseHeaderBytes
	MaxRedirects   = 3                // redirects followed per fetch
	DefaultTimeout = 30 * time.Second // the whole fetch, redirects and body included
	MaxTitleRunes  = 60               // profile-title is cut to this many runes
)

// tlsHandshakeTimeout bounds one TLS handshake.
const tlsHandshakeTimeout = 10 * time.Second

// Dialer opens a TCP connection from the physical uplink (pc passes lazyDirect).
type Dialer interface {
	DialContext(ctx context.Context, network, addr string) (net.Conn, error)
}

// Resolver resolves a host name through DoH (pc passes the analyzer's DoH
// resolver). The system resolver is never used.
type Resolver interface {
	LookupIP(ctx context.Context, host string) ([]netip.Addr, error)
}

// Options configures a Fetcher.
type Options struct {
	Dialer    Dialer         // required
	Resolver  Resolver       // required
	UserAgent string         // required; pc sets "obhod/<version>" (decision 45)
	Timeout   time.Duration  // 0 = DefaultTimeout
	RootCAs   *x509.CertPool // nil = the system roots; tests and the lab pass their test CA
}

// Response is a fetched subscription.
type Response struct {
	Body []byte // decompressed, at most MaxBodyBytes; may be empty (the caller decides)
	Meta Meta   // from the response headers only
}

// Fetcher downloads subscriptions. It holds an http.Client built once and is
// safe for concurrent use.
type Fetcher struct {
	client    *http.Client
	userAgent string
}

// Internal causes, mapped to codes in Fetch and never returned.
var (
	errBlocked   = errors.New("blocked address")
	errNoAddress = errors.New("no address")
	errRedirect  = errors.New("redirect refused")
)

// New builds a Fetcher. It fails only for a missing Dialer, Resolver or
// UserAgent.
func New(o Options) (*Fetcher, error) {
	switch {
	case o.Dialer == nil:
		return nil, errors.New("subfetch: Options.Dialer is required")
	case o.Resolver == nil:
		return nil, errors.New("subfetch: Options.Resolver is required")
	case o.UserAgent == "":
		return nil, errors.New("subfetch: Options.UserAgent is required")
	}
	timeout := o.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	dialer, resolver := o.Dialer, o.Resolver
	transport := &http.Transport{
		Proxy: nil, // environment proxy variables are ignored
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dial(ctx, dialer, resolver, network, addr)
		},
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: MaxHeaderBytes,
		TLSHandshakeTimeout:    tlsHandshakeTimeout,
		TLSClientConfig: &tls.Config{
			RootCAs:    o.RootCAs,
			MinVersion: tls.VersionTLS12,
		},
		// A custom dialer and TLS config otherwise turn HTTP/2 off.
		ForceAttemptHTTP2: true,
	}
	client := &http.Client{
		Transport:     transport,
		Timeout:       timeout,
		CheckRedirect: checkRedirect,
	}
	return &Fetcher{client: client, userAgent: o.UserAgent}, nil
}

// checkRedirect allows at most MaxRedirects https hops that pass CheckURL and
// removes the Referer that net/http adds.
func checkRedirect(next *http.Request, via []*http.Request) error {
	next.Header.Del("Referer")
	if len(via) > MaxRedirects {
		return errRedirect
	}
	if next.URL == nil {
		return errRedirect
	}
	if a, ok := literalAddr(next.URL.Hostname()); ok && Blocked(a) {
		return errBlocked
	}
	if CheckURL(next.URL.String()) != nil {
		return errRedirect
	}
	return nil
}

// dial resolves addr through the resolver, drops Blocked addresses and dials
// the rest in order. The returned error never contains the host name.
func dial(ctx context.Context, d Dialer, r Resolver, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, errNoAddress
	}
	var addrs []netip.Addr
	if a, ok := literalAddr(host); ok {
		addrs = []netip.Addr{a}
	} else {
		addrs, err = r.LookupIP(ctx, host)
		if err != nil {
			return nil, errNoAddress
		}
	}
	if len(addrs) == 0 {
		return nil, errNoAddress
	}
	allowed := addrs[:0:0]
	for _, a := range addrs {
		if !Blocked(a) {
			allowed = append(allowed, a.Unmap())
		}
	}
	if len(allowed) == 0 {
		return nil, errBlocked
	}
	lastErr := errNoAddress
	for _, a := range allowed {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		conn, err := d.DialContext(ctx, network, net.JoinHostPort(a.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// Fetch downloads rawURL. It calls CheckURL first and returns its error
// (ErrInvalidURL or ErrEncryptedURL) unchanged. Every other failure is an
// *Error, or ctx.Err() unchanged when the caller's context ended; never an
// *url.Error or a wrapped transport error.
func (f *Fetcher) Fetch(ctx context.Context, rawURL string) (Response, error) {
	if err := CheckURL(rawURL); err != nil {
		return Response{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return Response{}, ErrInvalidURL
	}
	req.Header.Set("User-Agent", f.userAgent)
	req.Header.Set("Accept", "*/*")

	resp, err := f.client.Do(req)
	if err != nil {
		return Response{}, mapError(ctx, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return Response{}, newError(CodeHTTPStatus)
	}
	if _, ok := resp.Header[http.CanonicalHeaderKey("encrypt-tag")]; ok {
		return Response{}, newError(CodeEncrypted)
	}
	// The transport decompresses gzip, so the limit applies to the
	// decompressed size. One extra byte tells a body at the limit from a
	// longer one.
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBodyBytes+1))
	if err != nil {
		return Response{}, mapError(ctx, err)
	}
	if len(body) > MaxBodyBytes {
		return Response{}, newError(CodeTooLarge)
	}
	fields := make(map[string]string, 3)
	for _, name := range []string{nameTitle, nameUserinfo, nameInterval} {
		if v := resp.Header.Get(name); v != "" {
			fields[name] = v
		}
	}
	return Response{Body: body, Meta: ParseMeta(fields)}, nil
}

// mapError maps a client or body error to an *Error (or the caller's context
// error). The original error holds the URL and is dropped here.
func mapError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	// Match text only on the cause: the *url.Error wrapper's text holds the URL.
	text := ""
	var wrapped *url.Error
	if errors.As(err, &wrapped) {
		if wrapped.Err != nil {
			text = wrapped.Err.Error()
		}
	} else {
		text = err.Error()
	}
	var netErr net.Error
	var unknownAuthority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	var verification *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	var alert tls.AlertError
	switch {
	case errors.Is(err, errBlocked):
		return newError(CodeBlockedAddress)
	case errors.Is(err, errRedirect), strings.Contains(text, "Location header"):
		return newError(CodeHTTPStatus)
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return newError(CodeNetwork)
	case strings.Contains(text, "response headers exceeded"), strings.Contains(text, "header list larger"):
		return newError(CodeTooLarge)
	case errors.As(err, &unknownAuthority), errors.As(err, &hostname), errors.As(err, &invalid),
		errors.As(err, &verification), errors.As(err, &record), errors.As(err, &alert),
		strings.Contains(text, "tls:"), strings.Contains(text, "x509:"),
		strings.Contains(text, "HTTP response to HTTPS client"):
		return newError(CodeTLS)
	}
	return newError(CodeNetwork)
}
