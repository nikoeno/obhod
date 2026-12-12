package subfetch

import (
	"context"
	"errors"
)

// Failure codes of an *Error.
const (
	// CodeNetwork is a DNS (DoH) failure, no route, a refused or reset
	// connection, or a timeout.
	CodeNetwork = "network"
	// CodeTLS is a failed handshake, a bad or untrusted certificate, or a
	// certificate for another name.
	CodeTLS = "tls"
	// CodeHTTPStatus is a status other than 200, or a redirect that breaks the
	// rules.
	CodeHTTPStatus = "http_status"
	// CodeTooLarge is a body over MaxBodyBytes after decompression, or headers
	// over MaxHeaderBytes.
	CodeTooLarge = "too_large"
	// CodeBlockedAddress means every address of the host (or an IP literal) is
	// Blocked.
	CodeBlockedAddress = "blocked_address"
	// CodeEncrypted means the response has an encrypt-tag header (a
	// Happ-encrypted body).
	CodeEncrypted = "encrypted"
)

// Error is a failed fetch. It carries only a fixed code; its text never
// contains the URL or any part of it.
type Error struct {
	Code string
}

// Error returns a fixed sentence for the code.
func (e *Error) Error() string {
	switch e.Code {
	case CodeNetwork:
		return "subfetch: the subscription server could not be reached"
	case CodeTLS:
		return "subfetch: the subscription server's certificate could not be verified"
	case CodeHTTPStatus:
		return "subfetch: the subscription server refused the request"
	case CodeTooLarge:
		return "subfetch: the subscription response is too large"
	case CodeBlockedAddress:
		return "subfetch: the subscription server's address is not allowed"
	case CodeEncrypted:
		return "subfetch: the subscription is encrypted for the Happ app and cannot be read; ask the provider for a plain subscription"
	}
	return "subfetch: the subscription could not be fetched"
}

// CodeOf returns the Code of an *Error, "" for nil and for context errors, and
// CodeNetwork for anything else.
func CodeOf(err error) string {
	if err == nil {
		return ""
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return ""
	}
	return CodeNetwork
}

// Errors of CheckURL. Their text never quotes the URL.
var (
	// ErrInvalidURL: not https, no host, user info, too long, a blocked IP
	// literal, or not a URL.
	ErrInvalidURL = errors.New("subfetch: the subscription URL is not valid; it must be an https:// address without a user name or password")
	// ErrEncryptedURL: a happ://crypt* link.
	ErrEncryptedURL = errors.New("subfetch: encrypted happ://crypt links are not supported; paste the provider's plain https:// subscription URL instead")
)

func newError(code string) *Error { return &Error{Code: code} }
