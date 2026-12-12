// Command subinspect fetches one subscription URL and prints a summary that is
// safe to paste into a report: status, redirect count, body size, header names,
// the body format, and counts of link schemes and a few allowlisted link
// parameters. It never prints a host, address, port, credential, path, query
// value, fragment, full header value, body text or URL, on stdout, on stderr or
// in an error.
//
// It is a developer tool, not part of any shipped binary. It sends no device
// identifiers and ignores environment proxy settings.
//
// The URL is read from stdin, never from the arguments, so it stays out of
// shell history:
//
//	go run ./scripts/subinspect
//	go run ./scripts/subinspect -user-agent "some-client/1.0"
//
// Exit codes: 0 for a summary, including a truncated body or an encrypted
// format; 1 for a failed fetch or a non-2xx status (the error code is on
// stderr); 2 for bad flags, arguments or input.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"time"
)

const (
	// maxStdinBytes bounds how much of stdin is read while looking for the URL.
	maxStdinBytes = 64 << 10
	// maxURLBytes is the longest URL accepted.
	maxURLBytes = 8 << 10

	usageText = `usage: subinspect [-user-agent value] [-timeout duration]
The subscription URL is read from stdin. It is never accepted as an argument.
`
)

func main() {
	// net/http can log response bytes through the standard logger.
	log.SetOutput(io.Discard)
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return runWith(args, stdin, stdout, stderr, newTransport(nil))
}

// runWith is run with the HTTP transport injected, so tests can trust a local
// test certificate. Production uses newTransport(nil), which verifies TLS
// against the system roots.
func runWith(args []string, stdin io.Reader, stdout, stderr io.Writer, rt http.RoundTripper) (code int) {
	// A panic message could quote the data being processed.
	defer func() {
		if recover() != nil {
			fmt.Fprintln(stderr, "error: internal")
			code = 1
		}
	}()

	fs := flag.NewFlagSet("subinspect", flag.ContinueOnError)
	// The flag package quotes what it could not parse, and that may be the URL.
	fs.SetOutput(io.Discard)
	userAgent := fs.String("user-agent", "obhod/subinspect", "User-Agent header value")
	timeout := fs.Duration("timeout", 30*time.Second, "overall time limit")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			io.WriteString(stderr, usageText)
			return 2
		}
		fmt.Fprintln(stderr, "error: usage: the flags could not be parsed; use -h for help")
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "error: usage: no arguments are accepted; pipe the URL on stdin")
		return 2
	}
	if *timeout <= 0 {
		fmt.Fprintln(stderr, "error: usage: -timeout must be positive")
		return 2
	}
	if !validHeaderValue(*userAgent) {
		fmt.Fprintln(stderr, "error: usage: -user-agent must be printable ASCII")
		return 2
	}

	input := readInput(stdin)
	switch {
	case input == "":
		fmt.Fprintln(stderr, "error: no_input: no URL was found on stdin")
		return 2
	case isEncryptedLink(input):
		fmt.Fprintln(stdout, "format: encrypted-link")
		return 0
	case !validURL(input):
		fmt.Fprintln(stderr, "error: invalid_url: only https:// subscription URLs are accepted")
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()

	res, failure := fetch(ctx, input, *userAgent, rt)
	if failure != "" {
		fmt.Fprintln(stderr, "error:", failure)
		return 1
	}
	io.WriteString(stdout, summarize(res).String())
	if res.status < 200 || res.status > 299 {
		fmt.Fprintln(stderr, "error:", codeHTTPStatus)
		return 1
	}
	return 0
}

// readInput returns the first non-blank line of stdin, or "".
func readInput(stdin io.Reader) string {
	br := bufio.NewReader(io.LimitReader(stdin, maxStdinBytes))
	for {
		line, err := br.ReadString('\n')
		// Some shells prepend a byte order mark when piping text.
		line = strings.TrimSpace(strings.TrimPrefix(line, bom))
		if line != "" {
			return line
		}
		if err != nil {
			return ""
		}
	}
}

func isEncryptedLink(s string) bool {
	return strings.HasPrefix(strings.ToLower(s), "happ://crypt")
}

func validURL(s string) bool {
	if len(s) > maxURLBytes {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host != ""
}

func validHeaderValue(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}
