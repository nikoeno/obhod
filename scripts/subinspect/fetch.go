package main

import (
	"compress/flate"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	maxBodyBytes   = 1 << 20
	maxHeaderBytes = 64 << 10
	maxRedirects   = 3
)

// Failure codes. These fixed strings are the only thing a failed fetch reports.
const (
	codeNetwork         = "network"
	codeTLS             = "tls"
	codeTimeout         = "timeout"
	codeCanceled        = "canceled"
	codeRedirectRefused = "redirect_refused"
	codeTooLarge        = "too_large"
	codeBadEncoding     = "bad_encoding"
	codeHTTPStatus      = "http_status"
	codeBadRequest      = "bad_request"
)

var errRedirectRefused = errors.New("redirect refused")

// response is what a completed fetch hands to the summary.
type response struct {
	status    int
	redirects int
	header    http.Header
	body      []byte
	truncated bool
}

// newTransport builds the transport every request uses. A nil tlsConfig means
// verified TLS against the system roots. Tests pass only a RootCAs override.
func newTransport(tlsConfig *tls.Config) *http.Transport {
	return &http.Transport{
		Proxy:                  nil,
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: maxHeaderBytes,
		TLSClientConfig:        tlsConfig,
		TLSHandshakeTimeout:    10 * time.Second,
		// A custom TLS config otherwise turns HTTP/2 off, and tests should run
		// the same protocol selection as production.
		ForceAttemptHTTP2: true,
	}
}

// fetch performs the GET. On failure it returns only a fixed code: client errors
// contain the URL (*url.Error) and must not travel any further than this
// function.
func fetch(ctx context.Context, rawURL, userAgent string, rt http.RoundTripper) (response, string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return response{}, codeBadRequest
	}
	req.Header.Set("User-Agent", userAgent)

	redirects := 0
	client := &http.Client{
		Transport: rt,
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			// net/http adds the Referer before calling this function.
			next.Header.Del("Referer")
			if len(via) > maxRedirects || next.URL.Scheme != "https" {
				return errRedirectRefused
			}
			redirects = len(via)
			return nil
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return response{}, failureCode(err)
	}
	defer resp.Body.Close()

	// The transport decompresses gzip, so the limit applies to the decompressed
	// size. One extra byte tells a body at the limit from a longer one.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return response{}, failureCode(err)
	}
	truncated := len(body) > maxBodyBytes
	if truncated {
		body = body[:maxBodyBytes]
	}
	return response{
		status:    resp.StatusCode,
		redirects: redirects,
		header:    resp.Header,
		body:      body,
		truncated: truncated,
	}, ""
}

// failureCode maps an error to a fixed code. The error text is matched where
// net/http offers no typed error, and is never returned.
func failureCode(err error) string {
	text := err.Error()
	// Match only the cause: the wrapper's text holds the URL, which is arbitrary.
	var wrapped *url.Error
	if errors.As(err, &wrapped) {
		text = wrapped.Err.Error()
	}
	var netErr net.Error
	var unknownAuthority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	var verification *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	var alert tls.AlertError
	var corrupt flate.CorruptInputError
	switch {
	case errors.Is(err, errRedirectRefused), strings.Contains(text, "Location header"):
		return codeRedirectRefused
	case errors.Is(err, context.Canceled):
		return codeCanceled
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return codeTimeout
	case strings.Contains(text, "response headers exceeded"), strings.Contains(text, "header list larger"):
		return codeTooLarge
	case errors.As(err, &unknownAuthority), errors.As(err, &hostname), errors.As(err, &invalid),
		errors.As(err, &verification), errors.As(err, &record), errors.As(err, &alert),
		strings.Contains(text, "tls:"), strings.Contains(text, "HTTP response to HTTPS client"):
		return codeTLS
	case errors.Is(err, gzip.ErrHeader), errors.Is(err, gzip.ErrChecksum), errors.As(err, &corrupt):
		return codeBadEncoding
	}
	return codeNetwork
}
