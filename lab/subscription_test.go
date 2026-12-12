//go:build linux && lab

package lab

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nikoejento/obhod/internal/lib/faultserver"
	"github.com/nikoejento/obhod/internal/lib/route"
	"github.com/nikoejento/obhod/lab/fakedpi"
	"github.com/nikoejento/obhod/lab/fakesub"
)

// subAppYAML is merged over the lab defaults for TestSubscription.
//
//   - The checker never changes the seeded table: a 1 h schedule and a confirmation count no run can
//     reach, so a sing-box restart in a scenario is the subscription's doing and nothing else's.
//   - The subscriptions: block is the test's own short timing (scenario 11), never code: a 20 s
//     default interval (the fake providers send no profile-update-interval), a 10 s minimum, a 1-2 s
//     delay of the first scheduled fetch after a start.
//   - singbox.binary is a wrapper that execs the pinned sing-box, except that `run` refuses a config
//     naming breakMarker (scenario 7). `sing-box check` passes such a config: every outbound a share
//     link can describe passes `check` and `run` alike, so this is the only way to reach the
//     product's "sing-box does not start" rollback with a real sing-box.
const subAppYAMLFmt = `
checker:
  schedule: {interval: 1h, jitter: 1m, mingap: 30m}
  decide: {confirmations: 50}
subscriptions:
  default_interval: 20s
  min_interval: 10s
  fetch_timeout: 15s
  startup_delay: [1s, 2s]
singbox:
  binary: %s
`

// breakMarker is the server name of the link the wrapper sing-box refuses to run.
const breakMarker = "labbreak.test"

// sbWrapper is the shell script behind singbox.binary: it execs real, except that `run` of a config
// file that names breakMarker prints a fatal line and exits 1. exec keeps the process id, and
// /proc/<pid>/exe becomes the real binary.
func sbWrapper(real string) string {
	return fmt.Sprintf(`#!/bin/sh
# lab fault injection (TestSubscription scenario 7): refuse to run a config that names %[2]s
if [ "$1" = run ]; then
  shift
  for f in "$@"; do
    if [ -f "$f" ] && grep -q %[2]s "$f" 2>/dev/null; then
      echo "FATAL lab wrapper: refusing to start with this config" >&2
      exit 1
    fi
  done
  exec %[1]q run "$@"
fi
exec %[1]q "$@"
`, real, breakMarker)
}

// The JSON of the control API, reduced to what the scenarios read.
type apiSub struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Host          string    `json:"host"`
	State         string    `json:"state"`
	AutoUpdate    bool      `json:"autoUpdate"`
	LastAttemptAt time.Time `json:"lastAttemptAt"`
	LastSuccessAt time.Time `json:"lastSuccessAt"`
	NextUpdateAt  time.Time `json:"nextUpdateAt"`
	LastError     string    `json:"lastError"`
	Usage         *struct {
		Upload, Download, Total int64
		Expire                  time.Time
	} `json:"usage"`
	Counts struct {
		Servers, SkippedUnsupported, SkippedInvalid, SkippedDuplicate, Truncated, Ignored int
	} `json:"counts"`
}

type apiServer struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Protocol       string `json:"protocol"`
	Host           string `json:"host"`
	Port           int    `json:"port"`
	Active         bool   `json:"active"`
	SubscriptionID string `json:"subscriptionId"`
	Stale          bool   `json:"stale"`
}

type apiState struct {
	State string `json:"state"`
	Error *struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	} `json:"error"`
}

// b64Body is a subscription body: the links, one per line, base64 (standard alphabet, padded).
func b64Body(lines ...string) []byte {
	return []byte(base64.StdEncoding.EncodeToString([]byte(strings.Join(lines, "\n") + "\n")))
}

// TestSubscription is task 09 M8: the subscription feature end to end with the real binaries. One
// `splitter run --ui` (sing-box TUN) in the client namespace is driven through the control API; the
// fake providers (lab/fakesub) log who asked and how, and every proof comes from what the fake
// endpoints saw (provider log, DoH log, fake TSPU log, site log, Clash API, packet captures). The
// subscription URL token and the VPS credentials are looked for in everything the run left behind.
// The scenarios run in order on the same process (and, after scenario 12, its successor).
func TestSubscription(t *testing.T) {
	if err := Preflight(); err != nil {
		t.Skip(err)
	}
	sb, err := thirdParty("sing-box")
	if err != nil {
		t.Skipf("the pinned sing-box is missing (make fetch): %v", err)
	}
	before := rootSnapshot(t)
	var l *Lab
	t.Cleanup(func() { // registered first: runs after the lab's teardown
		diff := before.diff(rootSnapshot(t))
		if l != nil {
			note := "ok: routes, nft ruleset, links and namespaces of the root namespace are as before"
			if diff != "" {
				note = diff
			}
			l.Report("subscription 14: teardown leaves rootSnapshot unchanged", diff == "", note)
		}
		if diff != "" {
			t.Errorf("root namespace changed:\n%s", diff)
		}
	})

	l = Up(t)
	const (
		tunnelSite = "tunnel-sub.test"
		subAName   = "sub-a.test"
		subBName   = "sub-b.test"
		subCName   = "sub-c.test"
	)
	ctx := context.Background()
	isp := "ispa" // the client's uplink now

	// --- sites, rules, providers -------------------------------------------------------------

	okSpec := faultserver.Spec{Behavior: faultserver.OK, Bytes: 1024}
	for _, n := range []string{"control-a.test", "control-b.test", "canary.test", "neutral.test"} {
		l.AddSite(n, okSpec)
	}
	site := l.AddSite(tunnelSite, faultserver.Spec{Behavior: faultserver.OK, Bytes: 64 << 10})
	baseRules := []fakedpi.Rule{
		{Kind: fakedpi.NaiveSNI, Domains: []string{"canary.test"}},
		// The tunnel site is blocked by address, so every probe agrees with the seeded route.
		{Kind: fakedpi.IPBlock, Prefix: netip.PrefixFrom(site.Addr.Addr(), 32)},
	}
	l.SetRules("ispa", baseRules...)
	l.SetRules("ispb", baseRules...)

	subA := l.AddSubscriptionHost(subAName)
	subB := l.AddSubscriptionHost(subBName)
	subC := l.AddSubscriptionHost(subCName)
	p := l.vpsP
	links := l.ShareLinks()
	vless, socks := links[0], links[1]
	vlessFirefox := p.vlessLink("lab-vless", linkOverride{Query: map[string]string{"fp": "firefox"}})
	vlessBreak := p.vlessLink("lab-vless", linkOverride{Query: map[string]string{"fp": "firefox", "sni": breakMarker}})
	const zeroUUID = "00000000-0000-0000-0000-000000000000"
	linkB := p.vlessLink("b-1", linkOverride{UUID: zeroUUID, Host: "192.0.2.10"})
	linkC := p.vlessLink("c-1", linkOverride{UUID: zeroUUID, Host: "192.0.2.20"})
	userinfo := map[string]string{"Subscription-Userinfo": "upload=1; download=2; total=3221225472; expire=0", "Profile-Title": "Lab provider"}
	script := func(h SubHost, sc fakesub.Script) { h.Server.Set(h.path(), sc) }
	script(subA, fakesub.Script{Header: userinfo, Body: b64Body(vless, socks)})
	script(subB, fakesub.Script{Body: b64Body(linkB)})
	script(subC, fakesub.Script{Body: b64Body(linkC)})

	// --- the splitter ---------------------------------------------------------------------------

	wrapDir := filepath.Join(l.tmp, "sbwrap")
	l.must(os.MkdirAll(wrapDir, 0o755))
	wrapper := filepath.Join(wrapDir, "sing-box")
	l.must(os.WriteFile(wrapper, []byte(sbWrapper(sb)), 0o755))

	s := l.RunSplitter(ctx, SplitterOptions{
		Args:           []string{"run", "--ui"},
		AppYAML:        fmt.Sprintf(subAppYAMLFmt, wrapper),
		Decisions:      map[string]route.Route{tunnelSite: route.Tunnel},
		OtherDecisions: map[string]map[string]route.Route{"ispb": {tunnelSite: route.Tunnel}},
	})

	// --- helpers ---------------------------------------------------------------------------------

	var corpus []string // every distinct control API response body, for the leak sweep
	seen := map[string]bool{}
	keep := func(b string) {
		if !seen[b] {
			seen[b] = true
			corpus = append(corpus, b)
		}
	}
	var events []*syncBuffer
	check := func(name string, fn func() error) bool {
		t.Helper()
		err := fn()
		note := "ok"
		if err != nil {
			note = err.Error()
			t.Errorf("%s: %v", name, err)
		}
		l.Report("subscription "+name, err == nil, note)
		return err == nil
	}
	mustPass := func(name string, fn func() error) {
		t.Helper()
		if !check(name, fn) {
			t.FailNow()
		}
	}
	exitedErr := func() error {
		if s.exited() {
			return &stopError{fmt.Errorf("splitter exited (code %d); output:\n%s", s.code, tail([]byte(s.output()), 4096))}
		}
		return nil
	}
	// waitFor polls fn every 100 ms until it reports done, the splitter exits, or within passes.
	waitFor := func(within time.Duration, what string, fn func() (bool, error)) error {
		pctx, cancel := context.WithTimeout(ctx, within)
		defer cancel()
		err := poll(pctx, func() error {
			if err := exitedErr(); err != nil {
				return err
			}
			done, err := fn()
			if err != nil {
				return err
			}
			if !done {
				return errors.New("not yet")
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("%s (waited up to %v): %w\n%s", what, within, err, quietLog(s.Log(), 3000))
		}
		return nil
	}
	api := func(method, path string, body any, want int) ([]byte, error) {
		st, resp, err := s.API(ctx, method, path, body)
		if err != nil {
			return nil, err
		}
		keep(string(resp))
		if st != want {
			return resp, fmt.Errorf("%s %s: status %d, want %d: %s", method, path, st, want, resp)
		}
		return resp, nil
	}
	subsNow := func() ([]apiSub, error) {
		b, err := api("GET", "/api/v1/subscriptions", nil, 200)
		if err != nil {
			return nil, err
		}
		var out []apiSub
		return out, json.Unmarshal(b, &out)
	}
	subByID := func(id string) (apiSub, error) {
		all, err := subsNow()
		if err != nil {
			return apiSub{}, err
		}
		for _, x := range all {
			if x.ID == id {
				return x, nil
			}
		}
		return apiSub{}, fmt.Errorf("subscription %s is not listed", id)
	}
	serversNow := func() ([]apiServer, error) {
		b, err := api("GET", "/api/v1/servers", nil, 200)
		if err != nil {
			return nil, err
		}
		var out []apiServer
		return out, json.Unmarshal(b, &out)
	}
	serversRaw := func() (string, error) {
		b, err := api("GET", "/api/v1/servers", nil, 200)
		return string(b), err
	}
	stateNow := func() (apiState, error) {
		var st apiState
		b, err := api("GET", "/api/v1/state", nil, 200)
		if err != nil {
			return st, err
		}
		return st, json.Unmarshal(b, &st)
	}
	findServer := func(subID, proto string) (apiServer, error) {
		all, err := serversNow()
		if err != nil {
			return apiServer{}, err
		}
		for _, x := range all {
			if x.SubscriptionID == subID && x.Protocol == proto {
				return x, nil
			}
		}
		return apiServer{}, fmt.Errorf("no %s server of subscription %s: %+v", proto, subID, all)
	}
	// waitAttempt waits until subscription id is idle with an attempt on record (after is unused: see below).
	waitAttempt := func(id string, after time.Time, within time.Duration) (apiSub, error) {
		var got apiSub
		err := waitFor(within, "the refresh to end", func() (bool, error) {
			x, err := subByID(id)
			if err != nil {
				return false, err
			}
			got = x
			// lastAttemptAt has one-second resolution, so it cannot order two attempts of the same second:
			// the caller asked for the refresh and was told "updating", so idle means it ended.
			return x.State == "idle" && !x.LastAttemptAt.IsZero(), nil
		})
		return got, err
	}
	// refresh asks for a refresh of id and waits for its end; a 409 busy (a scheduled fetch is
	// running) is retried.
	refresh := func(id string) (apiSub, error) {
		before, err := subByID(id)
		if err != nil {
			return before, err
		}
		for i := 0; ; i++ {
			st, resp, err := s.API(ctx, "POST", "/api/v1/subscriptions/"+id+"/refresh", nil)
			if err != nil {
				return before, err
			}
			keep(string(resp))
			if st == 202 {
				break
			}
			if st != 409 || i > 100 {
				return before, fmt.Errorf("refresh: status %d: %s", st, resp)
			}
			time.Sleep(300 * time.Millisecond)
		}
		return waitAttempt(id, before.LastAttemptAt, 60*time.Second)
	}
	addSub := func(h SubHost, auto bool) (apiSub, error) {
		b, err := api("POST", "/api/v1/subscriptions", map[string]any{"url": h.URL, "autoUpdate": auto}, 202)
		if err != nil {
			return apiSub{}, err
		}
		var x apiSub
		if err := json.Unmarshal(b, &x); err != nil {
			return x, err
		}
		return waitAttempt(x.ID, time.Time{}, 60*time.Second)
	}

	secretsDir := filepath.Join(s.root, "secrets")
	tunnelFile := func() string { b, _ := os.ReadFile(filepath.Join(secretsDir, "tunnel.json")); return string(b) }
	storedFile := func(id string) string {
		b, _ := os.ReadFile(filepath.Join(secretsDir, "servers", id+".json"))
		return string(b)
	}
	logCount := func(sub string) int { return strings.Count(s.Log(), sub) }
	const (
		markRestarted = "sing-box restarted with a new config"
		markNoStart   = "sing-box did not start with the new config"
		markPrevious  = "sing-box runs with the previous config"
	)
	sbPID := func() int {
		if ps := procsOf(sb, s.PID()); len(ps) > 0 {
			return ps[0].pid
		}
		return 0
	}
	connected := func() (bool, error) {
		st, err := stateNow()
		return err == nil && st.State == "connected", err
	}
	// exitsAtVPS fetches the tunnel site (retrying while sing-box comes up) and checks that the
	// site saw only the VPS, with the right SNI.
	exitsAtVPS := func(within time.Duration) error {
		var last error
		err := waitFor(within, "the tunnel site through the VPS", func() (bool, error) {
			n := len(site.Server.Conns())
			if _, err := l.Curl(ctx, "--curves", "X25519", "-o", "/dev/null", "https://"+tunnelSite+"/"); err != nil {
				last = err
				return false, nil
			}
			conns := site.Server.Conns()[n:]
			if len(conns) == 0 {
				last = errors.New("the site saw no connection")
				return false, nil
			}
			for _, c := range conns {
				if c.Remote.Addr() != l.VPSAddr() || c.SNI != tunnelSite {
					return false, &stopError{fmt.Errorf("the site saw %v with SNI %q, want the VPS %v with SNI %q", c.Remote.Addr(), c.SNI, l.VPSAddr(), tunnelSite)}
				}
			}
			return true, nil
		})
		if err != nil && last != nil {
			err = fmt.Errorf("%w (last: %v)", err, last)
		}
		return err
	}
	// snapshot is what a failed or unchanged refresh must leave alone.
	type snapshot struct {
		servers string
		tunnel  string
		files   map[string]string // servers/<id>.json
		pid     int
		starts  int // markRestarted lines
	}
	take := func() (snapshot, error) {
		var sn snapshot
		var err error
		if sn.servers, err = serversRaw(); err != nil {
			return sn, err
		}
		sn.tunnel = tunnelFile()
		sn.files = map[string]string{}
		all, err := serversNow()
		if err != nil {
			return sn, err
		}
		for _, x := range all {
			sn.files[x.ID] = storedFile(x.ID)
		}
		sn.pid, sn.starts = sbPID(), logCount(markRestarted)
		return sn, nil
	}
	same := func(a, b snapshot) error {
		switch {
		case a.servers != b.servers:
			return fmt.Errorf("the servers list changed:\n%s\n--- now\n%s", a.servers, b.servers)
		case a.tunnel != b.tunnel:
			return errors.New("the tunnel file changed")
		case !mapsEq(a.files, b.files):
			return errors.New("a stored server file changed")
		case a.pid != b.pid:
			return fmt.Errorf("the sing-box process changed: pid %d -> %d", a.pid, b.pid)
		case a.starts != b.starts:
			return fmt.Errorf("the app restarted sing-box with a new config %d time(s)", b.starts-a.starts)
		}
		return nil
	}
	// quiet waits out the reload debounce (3 s) and the checker-free idle time, so a restart the
	// refresh wrongly caused would have shown (a negative: there is nothing to poll for).
	quiet := func() { time.Sleep(6 * time.Second) }
	reqCount := func(h SubHost) int { return len(h.Server.Requests()) }
	// lastReq is the newest request of h, or an error when none arrived after n requests.
	newReqs := func(h SubHost, n int) []fakesub.Request { return h.Server.Requests()[n:] }

	// --- 0. start ----------------------------------------------------------------------------------

	mustPass("0: the splitter is up and its control API answers", func() error {
		return waitFor(90*time.Second, "the control API", func() (bool, error) {
			st, _, err := s.API(ctx, "GET", "/api/v1/state", nil)
			return err == nil && st == 200, nil
		})
	})
	var stopFuncs []context.CancelFunc
	stopEvents := func() {
		for _, f := range stopFuncs {
			f()
		}
	}
	evCtx, stop1 := context.WithCancel(ctx)
	stopFuncs = append(stopFuncs, stop1)
	defer stopEvents()
	ev := &syncBuffer{}
	events = append(events, ev)
	go func() { _ = s.apiEvents(evCtx, ev) }()

	// --- 1. add, activate, connect, use ------------------------------------------------------------

	var subID, vlessID string
	mustPass("1: add a base64 subscription, activate its server, connect, a tunnel site exits at the VPS", func() error {
		a, err := addSub(subA, false)
		if err != nil {
			return err
		}
		subID = a.ID
		if a.LastError != "" || a.Counts.Servers != 2 || a.AutoUpdate || a.Usage == nil || a.Usage.Total != 3221225472 || a.Name != "Lab provider" {
			return fmt.Errorf("after the add: lastError %q, counts %+v, autoUpdate %v, usage %+v, name %q", a.LastError, a.Counts, a.AutoUpdate, a.Usage, a.Name)
		}
		reqs := subA.Server.Requests()
		if len(reqs) != 1 {
			return fmt.Errorf("the provider saw %d requests for the first fetch, want 1", len(reqs))
		}
		r := reqs[0]
		if r.Source != l.ClientAddr(isp) || r.SNI != subAName || r.Path != subA.path() || !strings.HasPrefix(r.UserAgent, "obhod/") ||
			slices.ContainsFunc(r.HeaderNames, func(h string) bool { return strings.HasPrefix(strings.ToLower(h), "x-") }) {
			return fmt.Errorf("the provider saw %+v, want the client address %v, SNI %s, an obhod User-Agent and no X- header", r, l.ClientAddr(isp), subAName)
		}
		v, err := findServer(subID, "vless")
		if err != nil {
			return err
		}
		vlessID = v.ID
		if _, err := findServer(subID, "socks"); err != nil {
			return err
		}
		if _, err := api("POST", "/api/v1/servers/"+vlessID+"/activate", nil, 200); err != nil {
			return err
		}
		if _, err := api("POST", "/api/v1/connect", nil, 202); err != nil {
			return err
		}
		if err := waitFor(120*time.Second, "connected", connected); err != nil {
			return err
		}
		if err := exitsAtVPS(90 * time.Second); err != nil {
			return err
		}
		for _, f := range l.DPI(isp).Seen() {
			if f.SNI == tunnelSite {
				return fmt.Errorf("the fake TSPU saw the tunnel site's SNI: %+v", f)
			}
		}
		return nil
	})

	// --- 2. refresh while connected: from the uplink, by DoH, outside the tunnel --------------------

	check("2: a refresh while connected leaves from the client's uplink with a DoH lookup, never through the tunnel", func() error {
		eth, err := l.SniffClient("eth0", "")
		if err != nil {
			return err
		}
		defer eth.Stop()
		tun, err := l.SniffClient("splitter", "")
		if err != nil {
			return err
		}
		defer tun.Stop()
		script(subA, fakesub.Script{Header: userinfo, Body: b64Body(vless, socks), Delay: 4 * time.Second})
		defer script(subA, fakesub.Script{Header: userinfo, Body: b64Body(vless, socks)})
		n, dohN := reqCount(subA), len(l.DoH().Queries())
		before, err := subByID(subID)
		if err != nil {
			return err
		}
		if _, err := api("POST", "/api/v1/subscriptions/"+subID+"/refresh", nil, 202); err != nil {
			return err
		}
		// The request sits at the provider for 4 s: look at the Clash API while it is open.
		if err := waitFor(30*time.Second, "the provider to see the request", func() (bool, error) { return reqCount(subA) > n, nil }); err != nil {
			return err
		}
		polls := 0
		for end := time.Now().Add(2500 * time.Millisecond); time.Now().Before(end); time.Sleep(250 * time.Millisecond) {
			conns, err := s.Clash(ctx)
			if err != nil {
				return err
			}
			polls++
			for _, c := range conns {
				if c.Host == subAName || c.DstIP == subA.Addr.Addr() {
					return fmt.Errorf("the Clash API lists the provider connection: %+v", c)
				}
			}
		}
		if _, err := waitAttempt(subID, before.LastAttemptAt, 60*time.Second); err != nil {
			return err
		}
		reqs := newReqs(subA, n)
		if len(reqs) != 1 || reqs[0].Source != l.ClientAddr(isp) || reqs[0].SNI != subAName {
			return fmt.Errorf("the provider saw %+v, want one request from %v", reqs, l.ClientAddr(isp))
		}
		if reqs[0].Source == l.VPSAddr() {
			return errors.New("the request came from the VPS")
		}
		found := false
		for _, q := range l.DoH().Queries()[dohN:] {
			if q.Name == subAName && q.Via == "doh" && q.From.Addr() == l.ClientAddr(isp) {
				found = true
			}
		}
		if !found {
			return fmt.Errorf("the DoH log has no lookup of %s from %v: %+v", subAName, l.ClientAddr(isp), l.DoH().Queries()[dohN:])
		}
		if !slices.ContainsFunc(l.DPI(isp).Seen(), func(f fakedpi.Flow) bool { return f.SNI == subAName && f.Dst == subA.Addr }) {
			return fmt.Errorf("the fake TSPU of %s never saw the provider flow", isp)
		}
		// The fetch's own connections: the client ports of the SYNs to the provider on eth0.
		ports := map[uint16]bool{}
		for _, f := range eth.Stop() {
			if f.Out && f.Dst == subA.Addr && strings.Contains(f.Flags, "S") && !strings.Contains(f.Flags, "A") {
				ports[f.Src.Port()] = true
			}
		}
		if len(ports) == 0 {
			return errors.New("no SYN to the provider left the physical interface eth0")
		}
		fake := netip.MustParsePrefix("198.18.0.0/15")
		var leaked, stray []string
		var t0 time.Time
		for _, f := range tun.Stop() {
			if fake.Contains(f.Dst.Addr()) && strings.Contains(f.Flags, "S") && !strings.Contains(f.Flags, "A") {
				return fmt.Errorf("a SYN to the FakeIP range %v went into the TUN during the refresh", f.Dst)
			}
			if f.Dst.Addr() != subA.Addr.Addr() && f.Src.Addr() != subA.Addr.Addr() {
				continue
			}
			if t0.IsZero() {
				t0 = f.At
			}
			d := fmt.Sprintf("+%dms out=%v %v -> %v flags %s len %d", f.At.Sub(t0).Milliseconds(), f.Out, f.Src, f.Dst, f.Flags, f.Len)
			// A frame of an older connection to the provider (the kernel answering a late segment of the
			// fetch made before the tunnel came up, with a RST that follows the main routing table) is
			// not this fetch: only the fetch's own ports count.
			if ports[f.Src.Port()] || ports[f.Dst.Port()] {
				leaked = append(leaked, d)
			} else {
				stray = append(stray, d)
			}
		}
		if len(leaked) > 0 {
			return fmt.Errorf("the TUN carried %d frame(s) of the fetch: %s", len(leaked), strings.Join(leaked, "; "))
		}
		if len(stray) > 0 {
			t.Logf("scenario 2: %d TUN frame(s) of an older connection to the provider, not this fetch: %s", len(stray), strings.Join(stray, "; "))
		}
		t.Logf("scenario 2: %d Clash API polls while the fetch was open", polls)
		return nil
	})

	// --- 3. the uplink changes ----------------------------------------------------------------------

	check("3: after UseISP(ispb) a refresh leaves from ispb's address", func() error {
		l.UseISP("ispb")
		isp = "ispb"
		attempts := 0
		err := waitFor(120*time.Second, "a refresh that left from ispb's address", func() (bool, error) {
			n := reqCount(subA)
			if _, err := refresh(subID); err != nil {
				return false, err
			}
			attempts++
			for _, r := range newReqs(subA, n) {
				if r.Source == l.ClientAddr("ispb") {
					return true, nil
				}
				if r.Source != l.ClientAddr("ispa") {
					return false, &stopError{fmt.Errorf("the provider saw a request from %v", r.Source)}
				}
			}
			time.Sleep(2 * time.Second)
			return false, nil
		})
		if err != nil {
			return err
		}
		found := false
		for _, q := range l.DoH().Queries() {
			if q.Name == subAName && q.From.Addr() == l.ClientAddr("ispb") {
				found = true
			}
		}
		if !found {
			return errors.New("the DoH log has no lookup of the provider from ispb's address")
		}
		x, err := subByID(subID)
		if err != nil {
			return err
		}
		if x.LastError != "" {
			return fmt.Errorf("lastError %q after the refresh from ispb", x.LastError)
		}
		t.Logf("scenario 3: ispb's address after %d refresh(es)", attempts)
		return exitsAtVPS(60 * time.Second)
	})

	// --- 4. an identical response ---------------------------------------------------------------------

	check("4: a refresh with an identical response keeps the sing-box process and the traffic", func() error {
		if err := exitsAtVPS(60 * time.Second); err != nil {
			return err
		}
		quiet()
		b0, err := take()
		if err != nil {
			return err
		}
		a0, _ := subByID(subID)
		x, err := refresh(subID)
		if err != nil {
			return err
		}
		if x.LastError != "" || x.Counts != a0.Counts {
			return fmt.Errorf("lastError %q, counts %+v (was %+v)", x.LastError, x.Counts, a0.Counts)
		}
		quiet()
		b1, err := take()
		if err != nil {
			return err
		}
		if err := same(b0, b1); err != nil {
			return err
		}
		return exitsAtVPS(30 * time.Second)
	})

	// --- 5. the active server is gone from the response -----------------------------------------------

	check("5: a refresh without the active server marks it stale and keeps the process and the traffic", func() error {
		b0, err := take()
		if err != nil {
			return err
		}
		script(subA, fakesub.Script{Header: userinfo, Body: b64Body(socks)})
		x, err := refresh(subID)
		if err != nil {
			return err
		}
		if x.LastError != "" || x.Counts.Servers != 2 { // the socks server and the stale vless one
			return fmt.Errorf("lastError %q, counts %+v", x.LastError, x.Counts)
		}
		v, err := findServer(subID, "vless")
		if err != nil {
			return err
		}
		if !v.Active || !v.Stale || v.ID != vlessID {
			return fmt.Errorf("the vless server is %+v, want the same id, active and stale", v)
		}
		quiet()
		b1, err := take()
		if err != nil {
			return err
		}
		if b0.pid != b1.pid || b0.starts != b1.starts || b0.tunnel != b1.tunnel || b0.files[vlessID] != b1.files[vlessID] {
			return fmt.Errorf("pid %d -> %d, restarts %d -> %d, tunnel file same %v, stored file same %v",
				b0.pid, b1.pid, b0.starts, b1.starts, b0.tunnel == b1.tunnel, b0.files[vlessID] == b1.files[vlessID])
		}
		return exitsAtVPS(30 * time.Second)
	})

	// --- 6. the active server's settings change to something the VPS accepts --------------------------

	check("6: a changed active server restarts sing-box once and the traffic resumes", func() error {
		b0, err := take()
		if err != nil {
			return err
		}
		script(subA, fakesub.Script{Header: userinfo, Body: b64Body(vlessFirefox, socks)})
		if _, err := refresh(subID); err != nil {
			return err
		}
		// The restart waits for the 30 s gap since the last start.
		if err := waitFor(120*time.Second, "one restart with the new config", func() (bool, error) {
			return logCount(markRestarted) > b0.starts && sbPID() != 0 && sbPID() != b0.pid, nil
		}); err != nil {
			return err
		}
		quiet()
		b1, err := take()
		if err != nil {
			return err
		}
		if b1.starts != b0.starts+1 {
			return fmt.Errorf("sing-box restarted %d time(s), want 1", b1.starts-b0.starts)
		}
		v, err := findServer(subID, "vless")
		if err != nil {
			return err
		}
		if v.ID != vlessID || !v.Active || v.Stale {
			return fmt.Errorf("the vless server is %+v, want the same id, active, not stale", v)
		}
		if b1.files[vlessID] == b0.files[vlessID] || !strings.Contains(b1.tunnel, "firefox") || strings.Contains(b0.tunnel, "firefox") {
			return errors.New("the stored file and the tunnel file did not take the new settings (fingerprint firefox)")
		}
		return exitsAtVPS(60 * time.Second)
	})

	// --- 7. the new settings cannot start: rollback -----------------------------------------------------

	check("7: settings sing-box cannot start with roll back the tunnel file and the stored file", func() error {
		if _, err := stateNow(); err != nil {
			return err
		}
		b0, err := take()
		if err != nil {
			return err
		}
		script(subA, fakesub.Script{Header: userinfo, Body: b64Body(vlessBreak, socks)})
		x, err := refresh(subID)
		if err != nil {
			return err
		}
		if x.LastError != "" {
			return fmt.Errorf("the refresh itself failed with %q; sing-box check passes this config, so it must be applied", x.LastError)
		}
		if err := waitFor(150*time.Second, "connect_failed after the rejected restart", func() (bool, error) {
			st, err := stateNow()
			if err != nil {
				return false, err
			}
			return st.Error != nil && st.Error.Code == "connect_failed", nil
		}); err != nil {
			return err
		}
		if err := waitFor(60*time.Second, "sing-box back on the previous config", func() (bool, error) {
			return logCount(markPrevious) > 0 && sbPID() != 0, nil
		}); err != nil {
			return err
		}
		b1, err := take()
		if err != nil {
			return err
		}
		if b1.tunnel != b0.tunnel {
			return errors.New("the tunnel file was not restored")
		}
		if b1.files[vlessID] != b0.files[vlessID] || strings.Contains(b1.files[vlessID], breakMarker) {
			return errors.New("the stored server file was not restored")
		}
		if b1.servers != b0.servers {
			return fmt.Errorf("the servers list changed:\n%s\n--- now\n%s", b0.servers, b1.servers)
		}
		if logCount(markNoStart) != 1 {
			return fmt.Errorf("%d line(s) %q in the app log, want 1", logCount(markNoStart), markNoStart)
		}
		if err := exitsAtVPS(90 * time.Second); err != nil {
			return err
		}
		// The rejected settings are remembered: the next refresh with the same response tries nothing.
		if _, err := refresh(subID); err != nil {
			return err
		}
		quiet()
		b2, err := take()
		if err != nil {
			return err
		}
		if b2.pid != b1.pid || b2.tunnel != b1.tunnel || logCount(markNoStart) != 1 {
			return fmt.Errorf("a repeated refresh with the rejected settings touched sing-box: pid %d -> %d, %d start failures", b1.pid, b2.pid, logCount(markNoStart))
		}
		script(subA, fakesub.Script{Header: userinfo, Body: b64Body(vlessFirefox, socks)})
		return nil
	})

	// --- 8. the provider's name is blocked ---------------------------------------------------------------

	// The fetcher is a Go TLS client: its ClientHello carries the post-quantum key share and spans two
	// segments, which fakedpi's NaiveSNI (one segment only, by design) never reads. So the scenario
	// blocks the provider's name twice: with NaiveSNI, whose outcome is recorded as it is, and with
	// Reassemble, which the fetch must not get through.
	var naiveOutcome string
	check("8: a blocked provider name gives network or tls and changes nothing", func() error {
		b0, err := take()
		if err != nil {
			return err
		}
		blockWith := func(kind fakedpi.Kind) (apiSub, int, error) {
			n := reqCount(subA)
			l.SetRules(isp, append(slices.Clone(baseRules), fakedpi.Rule{Kind: kind, Domains: []string{subAName}})...)
			defer l.SetRules(isp, baseRules...)
			x, err := refresh(subID)
			return x, reqCount(subA) - n, err
		}
		hello := ""
		sn, serr := l.SniffClient(l.isp(isp).cliIf, "")
		x, got, err := blockWith(fakedpi.NaiveSNI)
		if serr == nil {
			for _, f := range sn.Stop() {
				if f.Out && f.Dst == subA.Addr && f.Len > 0 && f.TLSLen >= 0 {
					hello = fmt.Sprintf("; the ClientHello record is %d bytes (the client's interface shows one offloaded segment of %d; the 1460-byte MSS of the 1500-byte links cuts it on the wire)", f.TLSLen, f.Len)
					break
				}
			}
		}
		if err != nil {
			return err
		}
		naiveOutcome = fmt.Sprintf("lastError %q, the provider saw %d request(s)%s", x.LastError, got, hello)
		x, got, err = blockWith(fakedpi.Reassemble)
		if err != nil {
			return err
		}
		if x.LastError != "network" && x.LastError != "tls" {
			return fmt.Errorf("with Reassemble on the provider's name lastError is %q, want network or tls", x.LastError)
		}
		if got != 0 {
			return fmt.Errorf("the provider saw %d request(s) although its name is blocked", got)
		}
		if !slices.ContainsFunc(l.DPI(isp).Seen(), func(f fakedpi.Flow) bool {
			return f.SNI == subAName && f.Verdict == fakedpi.Reset && f.Rule == fakedpi.Reassemble
		}) {
			return errors.New("the fake TSPU has no reset flow for the provider's name")
		}
		b1, err := take()
		if err != nil {
			return err
		}
		if err := same(b0, b1); err != nil {
			return err
		}
		if err := exitsAtVPS(30 * time.Second); err != nil {
			return err
		}
		// And it recovers once the block is gone.
		y, err := refresh(subID)
		if err != nil {
			return err
		}
		if y.LastError != "" {
			return fmt.Errorf("after the block was lifted lastError is still %q", y.LastError)
		}
		return nil
	})
	l.Report("subscription 8: NaiveSNI alone on the provider's name (observation)", true,
		"outcome: "+naiveOutcome+". NaiveSNI reads only a hello that fits one segment (by design); Reassemble is what blocks the fetch here")

	// --- 9. failed responses, one at a time ----------------------------------------------------------------

	good := fakesub.Script{Header: userinfo, Body: b64Body(vlessFirefox, socks)}
	cases := []struct {
		name, code string
		set        func()
		undo       func()
	}{
		{"wrong certificate", "tls", func() {
			c, err := l.ca.IssueWrongHost(subAName)
			l.must(err)
			subA.setCert(c)
		}, func() {
			c, err := l.ca.Issue(subAName)
			l.must(err)
			subA.setCert(c)
		}},
		{"HTTP 500", "http_status", func() { script(subA, fakesub.Script{Status: 500, Body: []byte("internal error")}) }, nil},
		{"oversized body", "too_large", func() {
			script(subA, fakesub.Script{Body: bytes.Repeat([]byte("A"), 1<<20+4096)})
		}, nil},
		{"empty list", "empty", func() { script(subA, fakesub.Script{Body: []byte("\n \n")}) }, nil},
		{"HTML", "format", func() {
			script(subA, fakesub.Script{Body: []byte("<!doctype html><html><head><title>Sign in</title></head><body>Sign in</body></html>")})
		}, nil},
	}
	for _, c := range cases {
		c := c
		check("9: "+c.name+" gives "+c.code+" and changes nothing", func() error {
			b0, err := take()
			if err != nil {
				return err
			}
			c.set()
			x, rerr := refresh(subID)
			if c.undo != nil {
				c.undo()
			}
			script(subA, good)
			if rerr != nil {
				return rerr
			}
			if x.LastError != c.code {
				return fmt.Errorf("lastError %q, want %q", x.LastError, c.code)
			}
			b1, err := take()
			if err != nil {
				return err
			}
			if err := same(b0, b1); err != nil {
				return err
			}
			return nil
		})
	}
	check("9: the next good response clears the error", func() error {
		x, err := refresh(subID)
		if err != nil {
			return err
		}
		if x.LastError != "" || x.Counts.Servers != 2 {
			return fmt.Errorf("lastError %q, counts %+v", x.LastError, x.Counts)
		}
		return exitsAtVPS(30 * time.Second)
	})

	// --- 10. a redirect to a blocked address ------------------------------------------------------------------

	check("10: a redirect to a blocked address gives blocked_address and the target sees nothing", func() error {
		const blocked = "10.77.0.1"
		const blockedName = "blocked-redirect.test"
		ba := netip.MustParseAddr(blocked)
		l.must(l.topo.AddAddr(l.inet, "lo", netip.PrefixFrom(ba, 32)))
		var target *faultserver.Server
		l.must(l.inet.Do(func() error {
			var err error
			target, err = faultserver.Run(l.ctx, blocked+":443", faultserver.Spec{Behavior: faultserver.OK, Bytes: 1024, Hosts: []string{blockedName, blocked}}, l.ca)
			return err
		}))
		t.Cleanup(func() { target.Close() })
		l.mu.Lock()
		l.addZoneLocked(ba, blockedName)
		l.mu.Unlock()
		defer script(subA, good)
		for _, loc := range []string{"https://" + blocked + "/x", "https://" + blockedName + "/x"} {
			b0, err := take()
			if err != nil {
				return err
			}
			n := reqCount(subA)
			script(subA, fakesub.Script{Redirect: loc})
			x, err := refresh(subID)
			if err != nil {
				return err
			}
			if x.LastError != "blocked_address" {
				return fmt.Errorf("redirect to %s: lastError %q, want blocked_address", strings.TrimPrefix(loc, "https://"), x.LastError)
			}
			if got := newReqs(subA, n); len(got) != 1 {
				return fmt.Errorf("the provider saw %d request(s), want exactly the redirecting one", len(got))
			}
			if c := target.Conns(); len(c) != 0 {
				return fmt.Errorf("the redirect target saw %d connection(s): %+v", len(c), c)
			}
			b1, err := take()
			if err != nil {
				return err
			}
			if err := same(b0, b1); err != nil {
				return err
			}
		}
		return nil
	})

	// --- 11. scheduled refresh ----------------------------------------------------------------------------------

	check("11: scheduled refreshes follow the short intervals of the test config and autoUpdate false gets none", func() error {
		script(subA, good)
		aN := reqCount(subA)
		b, err := addSub(subB, true)
		if err != nil {
			return err
		}
		c, err := addSub(subC, false)
		if err != nil {
			return err
		}
		if !b.AutoUpdate || c.AutoUpdate || b.Counts.Servers != 1 || c.Counts.Servers != 1 {
			return fmt.Errorf("after the adds: B %+v, C %+v", b, c)
		}
		if b.NextUpdateAt.IsZero() || !c.NextUpdateAt.IsZero() {
			return fmt.Errorf("nextUpdateAt: B %v (want set), C %v (want zero)", b.NextUpdateAt, c.NextUpdateAt)
		}
		// Default 20 s, ±10%: three scheduled fetches after the add, in about a minute.
		if err := waitFor(150*time.Second, "three scheduled fetches of the provider B", func() (bool, error) { return reqCount(subB) >= 4, nil }); err != nil {
			return err
		}
		reqs := subB.Server.Requests()
		var gaps []time.Duration
		for i := 1; i < len(reqs); i++ {
			g := reqs[i].At.Sub(reqs[i-1].At)
			gaps = append(gaps, g.Round(100*time.Millisecond))
			// 18-22 s from the end of one attempt to the start of the next, plus the attempt itself.
			if g < 15*time.Second || g > 30*time.Second {
				return fmt.Errorf("the gap before scheduled fetch %d is %v, want about 20 s (15-30 s); gaps %v", i, g, gaps)
			}
		}
		for _, r := range reqs {
			if r.Source != l.ClientAddr(isp) || r.SNI != subBName {
				return fmt.Errorf("a scheduled fetch came from %v with SNI %q", r.Source, r.SNI)
			}
		}
		if got := reqCount(subC); got != 1 {
			return fmt.Errorf("the provider C (autoUpdate false) saw %d requests, want only the add", got)
		}
		if got := reqCount(subA) - aN; got != 0 {
			return fmt.Errorf("the provider A (autoUpdate false) saw %d scheduled request(s)", got)
		}
		// Turning it off stops the schedule.
		if _, err := api("PATCH", "/api/v1/subscriptions/"+b.ID, map[string]any{"autoUpdate": false}, 200); err != nil {
			return err
		}
		time.Sleep(2 * time.Second) // a fetch already queued may still run
		nb := reqCount(subB)
		time.Sleep(32 * time.Second) // 1.5 intervals: the negative has nothing to poll for
		if got := reqCount(subB) - nb; got != 0 {
			return fmt.Errorf("the provider B saw %d request(s) after autoUpdate was turned off", got)
		}
		t.Logf("scenario 11: gaps between the fetches of B: %v", gaps)
		return nil
	})

	// --- 12. kill -9 and restart on the same root ---------------------------------------------------------------

	check("12: Kill and a restart on the same root keep the subscriptions, the servers and the active mark, and connect works", func() error {
		subs0, err := subsNow()
		if err != nil {
			return err
		}
		srv0, err := serversRaw()
		if err != nil {
			return err
		}
		tun0 := tunnelFile()
		stopEvents()
		s.Kill()
		if _, err := s.Wait(ctx); err != nil {
			return err
		}
		if err := waitFor2(ctx, 30*time.Second, func() bool {
			_, _, err := l.Exec(ctx, "ip", "link", "show", "splitter")
			return err != nil // the TUN disappeared with sing-box (Pdeathsig)
		}); err != nil {
			return fmt.Errorf("the TUN is still there after kill -9: %w", err)
		}
		s = l.RunSplitter(ctx, SplitterOptions{Args: []string{"run", "--ui"}, ReuseRootOf: s})
		if err := waitFor(90*time.Second, "the control API of the new process", func() (bool, error) {
			st, _, err := s.API(ctx, "GET", "/api/v1/state", nil)
			return err == nil && st == 200, nil
		}); err != nil {
			return err
		}
		ev2 := &syncBuffer{}
		events = append(events, ev2)
		evCtx2, stop2 := context.WithCancel(ctx)
		stopFuncs = append(stopFuncs, stop2)
		go func() { _ = s.apiEvents(evCtx2, ev2) }()
		subs1, err := subsNow()
		if err != nil {
			return err
		}
		if len(subs0) != 3 || len(subs1) != 3 {
			return fmt.Errorf("%d subscriptions before, %d after the restart, want 3", len(subs0), len(subs1))
		}
		for i := range subs0 {
			a, b := subs0[i], subs1[i]
			if a.ID != b.ID || a.Name != b.Name || a.Host != b.Host || a.AutoUpdate != b.AutoUpdate || a.Counts != b.Counts ||
				a.LastError != b.LastError || !a.LastSuccessAt.Equal(b.LastSuccessAt) {
				return fmt.Errorf("subscription %d changed over the restart:\n%+v\n%+v", i, a, b)
			}
		}
		srv1, err := serversRaw()
		if err != nil {
			return err
		}
		if srv0 != srv1 {
			return fmt.Errorf("the servers list changed over the restart:\n%s\n--- now\n%s", srv0, srv1)
		}
		if tunnelFile() != tun0 {
			return errors.New("the tunnel file changed over the restart")
		}
		v, err := findServer(subID, "vless")
		if err != nil {
			return err
		}
		if v.ID != vlessID || !v.Active {
			return fmt.Errorf("after the restart the vless server is %+v, want the same id and active", v)
		}
		if _, err := api("POST", "/api/v1/connect", nil, 202); err != nil {
			return err
		}
		if err := waitFor(120*time.Second, "connected after the restart", connected); err != nil {
			return err
		}
		return exitsAtVPS(90 * time.Second)
	})

	// --- 13. leak sweep ---------------------------------------------------------------------------------------------

	check("13: the URL token and the credentials appear in no log, output file, report, index.json, API answer, event or process argument", func() error {
		stopEvents()
		for _, name := range []string{"splitter", "sing-box"} {
			if _, err := api("GET", "/api/v1/logs?name="+name, nil, 200); err != nil {
				return err
			}
		}
		// The sweep must be able to find something: the URL is in subscriptions.json, and nowhere
		// else but the stored credentials.
		subsJSON, err := os.ReadFile(filepath.Join(secretsDir, "servers", "subscriptions.json"))
		if err != nil {
			return err
		}
		for _, h := range []SubHost{subA, subB, subC} {
			if !bytes.Contains(subsJSON, []byte(h.token())) {
				return errors.New("subscriptions.json does not hold a subscription URL: the sweep has nothing to prove")
			}
		}
		needles := map[string]string{
			"subscription URL token A": subA.token(), "subscription URL token B": subB.token(), "subscription URL token C": subC.token(),
			"VPS user id": p.UUID, "SOCKS password": p.SOCKSPass, "Reality public key": p.PublicKey, "Reality short id": p.ShortID,
		}
		var hits []string
		scan := func(what string, data []byte) {
			for name, n := range needles {
				if bytes.Contains(data, []byte(n)) {
					hits = append(hits, fmt.Sprintf("%s in %s", name, what))
				}
			}
		}
		files := 0
		walk := func(dir string, skip func(rel string) bool) {
			_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return nil
				}
				rel, _ := filepath.Rel(dir, path)
				if skip != nil && skip(rel) {
					return nil
				}
				if b, err := os.ReadFile(path); err == nil {
					files++
					scan(path, b)
				}
				return nil
			})
		}
		// The paths root minus the files that hold the credentials by design: secrets/ (tunnel.json,
		// the server files, subscriptions.json) and sing-box's own config in run/. index.json is
		// scanned on its own below, so it is named in the result.
		walk(s.root, func(rel string) bool {
			return strings.HasPrefix(rel, "secrets"+string(filepath.Separator)) || strings.HasPrefix(filepath.Base(rel), "sing-box.json")
		})
		walk(l.logDir, nil)
		idx, err := os.ReadFile(filepath.Join(secretsDir, "servers", "index.json"))
		if err != nil {
			return err
		}
		scan("secrets/servers/index.json", idx)
		scan("the app log", []byte(s.Log()))
		scan("the process output", []byte(s.output()))
		for i, c := range corpus {
			scan("control API answer "+strconv.Itoa(i), []byte(c))
		}
		for i, e := range events {
			scan("event stream "+strconv.Itoa(i), []byte(e.String()))
		}
		labRun.mu.Lock()
		for _, r := range labRun.results {
			scan("the report: "+r.scenario, []byte(r.scenario+"\n"+r.note))
		}
		labRun.mu.Unlock()
		procs := 0
		ents, _ := os.ReadDir("/proc")
		for _, e := range ents {
			if _, err := strconv.Atoi(e.Name()); err != nil {
				continue
			}
			if b, err := os.ReadFile("/proc/" + e.Name() + "/cmdline"); err == nil {
				procs++
				scan("the arguments of process "+e.Name(), b)
			}
		}
		if len(hits) > 0 {
			sort.Strings(hits)
			return fmt.Errorf("found: %s", strings.Join(hits, "; "))
		}
		t.Logf("scenario 13: swept %d files, %d API answers, %d event streams, %d process command lines", files, len(corpus), len(events), procs)
		return nil
	})

	l.Report("subscription: IPv6 provider", true, "NOT EXERCISED: the lab is IPv4-only (lab/PLAN.md); the fetch's blocked-address table covers IPv6 literals in subfetch's unit tests")
	l.Report("subscription: provider-sent profile-update-interval", true, "NOT EXERCISED: its unit is hours and the lab clamps to the 10 s minimum of the test config; the loop's clamping is covered by internal/pc's unit tests")
}

func mapsEq(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// waitFor2 polls fn every 100 ms until it returns true or the deadline passes.
func waitFor2(ctx context.Context, within time.Duration, fn func() bool) error {
	pctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	return poll(pctx, func() error {
		if fn() {
			return nil
		}
		return errors.New("not yet")
	})
}

// diff lists what differs between two snapshots of the root namespace ("" when equal).
func (s rootState) diff(after rootState) string {
	var b strings.Builder
	for _, c := range []struct{ what, a, b string }{
		{"ip route", s.route, after.route},
		{"ip -6 route", s.route6, after.route6},
		{"nft list ruleset", s.nft, after.nft},
	} {
		if c.a != c.b {
			fmt.Fprintf(&b, "root %s changed:\n%s\n---\n%s\n", c.what, c.a, c.b)
		}
	}
	if !slices.Equal(s.links, after.links) {
		fmt.Fprintf(&b, "root links changed: %q -> %q\n", s.links, after.links)
	}
	if !slices.Equal(s.netns, after.netns) {
		fmt.Fprintf(&b, "root namespaces changed: %q -> %q\n", s.netns, after.netns)
	}
	return b.String()
}

// quietLog is the tail of an app log without the control API's request lines (the test polls it
// every 100 ms), at most n bytes.
func quietLog(log string, n int) string {
	var keep []string
	for _, line := range strings.Split(log, "\n") {
		if !strings.Contains(line, "msg=request ") {
			keep = append(keep, line)
		}
	}
	return string(tail([]byte(strings.Join(keep, "\n")), n))
}
