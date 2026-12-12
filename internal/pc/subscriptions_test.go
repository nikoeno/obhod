package pc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nikoejento/obhod/internal/lib/clock"
	"github.com/nikoejento/obhod/internal/lib/route"
	"github.com/nikoejento/obhod/internal/pc/servers"
	"github.com/nikoejento/obhod/internal/pc/subfetch"
)

// Markers that must never reach a log line, an event, an error or a value
// the gateway returns: a token in the subscription URL and a credential in
// every share link.
const (
	subURLMarker  = "URLTOKEN7f3a"
	subCredMarker = "CREDMARK9b2c"
	subHost       = "sub.example.com"
)

var subURL = "https://" + subHost + "/api/" + subURLMarker + "?token=" + subURLMarker

// subLink is a trojan share link for 192.0.2.<i>; extra (for example
// "?sni=example.com") changes its settings without changing its identity.
func subLink(i int, extra string) string {
	n := strconv.Itoa(i)
	return "trojan://" + subCredMarker + n + "@192.0.2." + n + ":443" + extra + "#Sub" + n
}

func subBody(lines ...string) string { return strings.Join(lines, "\n") + "\n" }

// fakeFetcher stands in for subfetch.Fetcher.
type fakeFetcher struct {
	mu        sync.Mutex
	resp      subfetch.Response
	err       error
	gate      chan struct{} // non-nil: Fetch waits for it to be closed (or for ctx)
	calls     int
	inFlight  int
	maxFlight int
	badURL    bool // a URL other than subURL (or the second one) was asked for
	started   chan struct{}
}

func (f *fakeFetcher) set(body string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resp, f.err = subfetch.Response{Body: []byte(body)}, err
}

func (f *fakeFetcher) setResp(r subfetch.Response) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resp, f.err = r, nil
}

func (f *fakeFetcher) block() chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gate = make(chan struct{})
	return f.gate
}

func (f *fakeFetcher) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeFetcher) Fetch(ctx context.Context, rawURL string) (subfetch.Response, error) {
	f.mu.Lock()
	f.calls++
	f.inFlight++
	f.maxFlight = max(f.maxFlight, f.inFlight)
	if !strings.HasPrefix(rawURL, "https://"+subHost+"/") {
		f.badURL = true
	}
	gate, resp, err := f.gate, f.resp, f.err
	f.mu.Unlock()
	defer func() { f.mu.Lock(); f.inFlight--; f.mu.Unlock() }()
	select {
	case f.started <- struct{}{}:
	default:
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return subfetch.Response{}, ctx.Err()
		}
	}
	if err != nil {
		return subfetch.Response{}, err
	}
	return subfetch.Response{Body: append([]byte(nil), resp.Body...), Meta: resp.Meta}, nil
}

// subHarness is a UI-mode harness with a fake fetcher, its own fake clock for
// the refresh loop, a fixed jitter, debug logging captured and every event
// recorded. At cleanup it checks that no marker reached a log line or event.
type subHarness struct {
	*harness
	f    *fakeFetcher
	sc   *clock.Fake
	logs *syncBuffer

	stop func() error // cancels Run and waits for it

	mu  sync.Mutex
	r   float64
	evs []Event
}

func newSubHarness(t *testing.T, prep func(st *servers.Store), mod func(*App)) *subHarness {
	t.Helper()
	logs := &syncBuffer{}
	h := newHarness(t, tbl(t, ent("a.example", route.Tunnel)), WithUI(true), noTunnelOutbounds, withLog(logs))
	s := &subHarness{harness: h, f: &fakeFetcher{started: make(chan struct{}, 64)}, sc: clock.NewFake(time.Unix(2_000_000, 0)), logs: logs, r: 0.5}
	h.d.subFetch = s.f
	h.d.subClk = s.sc
	h.d.rand = func() float64 { s.mu.Lock(); defer s.mu.Unlock(); return s.r }
	if mod != nil {
		mod(h.app)
	}
	if prep != nil {
		st, err := servers.New(filepath.Join(h.p.Secrets, "servers"), servers.OSFS(), nil, nil, servers.WithClock(s.sc.Now))
		if err != nil {
			t.Fatal(err)
		}
		prep(st)
	}
	ev, unsub := h.app.Subscribe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for e := range ev {
			s.mu.Lock()
			s.evs = append(s.evs, e)
			s.mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		unsub()
		<-done
		s.checkNoLeak(t)
	})
	s.stop = h.start()
	h.waitRunning()
	return s
}

func (s *subHarness) setRand(r float64) { s.mu.Lock(); s.r = r; s.mu.Unlock() }

// checkNoLeak: rule 4. Run at the end of every subscription test.
func (s *subHarness) checkNoLeak(t *testing.T) {
	t.Helper()
	s.mu.Lock()
	evs, _ := json.Marshal(s.evs)
	s.mu.Unlock()
	logs := s.logs.String()
	ring, _ := s.app.Logs(LogSplitter)
	for what, text := range map[string]string{"log": logs, "log ring": strings.Join(ring, "\n"), "events": string(evs)} {
		for _, m := range []string{subURLMarker, subCredMarker} {
			if strings.Contains(text, m) {
				t.Errorf("%s carries the marker %s:\n%s", what, m, text)
			}
		}
	}
	if strings.Contains(string(evs), subHost) {
		t.Errorf("an event names the provider's host: %s", evs)
	}
	if !strings.Contains(logs, "level=DEBUG") {
		t.Error("the test did not capture debug log lines")
	}
	s.f.mu.Lock()
	bad := s.f.badURL
	s.f.mu.Unlock()
	if bad {
		t.Error("the fetcher got a URL other than the stored one")
	}
}

// events returns the subscription events of id.
func (s *subHarness) events(id string) []SubscriptionEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []SubscriptionEvent
	for _, e := range s.evs {
		if e.Kind == EventSubscription && e.Subscription.ID == id {
			out = append(out, e.Subscription)
		}
	}
	return out
}

// waitIdle waits for the n-th idle event of id and returns it.
func (s *subHarness) waitIdle(id string, n int) SubscriptionEvent {
	s.t.Helper()
	var got SubscriptionEvent
	waitUntil(s.t, "idle event "+strconv.Itoa(n), func() bool {
		k := 0
		for _, e := range s.events(id) {
			if e.State == SubscriptionIdle {
				if k++; k == n {
					got = e
					return true
				}
			}
		}
		return false
	})
	return got
}

func (s *subHarness) idleCount(id string) int {
	n := 0
	for _, e := range s.events(id) {
		if e.State == SubscriptionIdle {
			n++
		}
	}
	return n
}

// add adds subURL with body and waits for the first refresh to end.
func (s *subHarness) add(body string, autoUpdate bool) Subscription {
	s.t.Helper()
	s.f.set(body, nil)
	sub, err := s.app.AddSubscription(context.Background(), subURL, "", autoUpdate)
	if err != nil {
		s.t.Fatal(err)
	}
	if sub.State != SubscriptionUpdating {
		s.t.Fatalf("AddSubscription state = %q", sub.State)
	}
	s.waitIdle(sub.ID, 1)
	return sub
}

// refresh asks for a refresh with body and waits for it to end.
func (s *subHarness) refresh(id, body string, err error) SubscriptionEvent {
	s.t.Helper()
	n := s.idleCount(id)
	s.f.set(body, err)
	if _, rerr := s.app.RefreshSubscription(id); rerr != nil {
		s.t.Fatal(rerr)
	}
	return s.waitIdle(id, n+1)
}

func (s *subHarness) sub(id string) Subscription {
	s.t.Helper()
	list, err := s.app.Subscriptions()
	if err != nil {
		s.t.Fatal(err)
	}
	for _, x := range list {
		if x.ID == id {
			return x
		}
	}
	s.t.Fatalf("subscription %s not listed", id)
	return Subscription{}
}

func (s *subHarness) serverByHost(host string) Server {
	s.t.Helper()
	list, _ := s.app.Servers()
	for _, x := range list {
		if x.Host == host {
			return x
		}
	}
	s.t.Fatalf("no server %s in %+v", host, list)
	return Server{}
}

func (s *subHarness) storedFile(id string) string {
	s.t.Helper()
	b, err := os.ReadFile(filepath.Join(s.p.Secrets, "servers", id+".json"))
	if err != nil {
		s.t.Fatal(err)
	}
	return string(b)
}

func (s *subHarness) index() string {
	b, _ := os.ReadFile(filepath.Join(s.p.Secrets, "servers", "index.json"))
	return string(b)
}

func (s *subHarness) cachedTunnel() string {
	s.app.mu.Lock()
	defer s.app.mu.Unlock()
	return string(bytes.TrimSpace(s.app.outbounds.Tunnel))
}

func (s *subHarness) tableCalls() int {
	s.chk.mu.Lock()
	defer s.chk.mu.Unlock()
	return s.chk.tableCalls
}

// activeConnected adds a subscription with two servers, activates 192.0.2.1
// and connects.
func (s *subHarness) activeConnected(connect bool) (Subscription, Server) {
	s.t.Helper()
	sub := s.add(subBody(subLink(1, ""), subLink(2, "")), true)
	srv := s.serverByHost("192.0.2.1")
	if _, err := s.app.ActivateServer(context.Background(), srv.ID); err != nil {
		s.t.Fatal(err)
	}
	if connect {
		if err := s.app.Connect(context.Background()); err != nil {
			s.t.Fatal(err)
		}
		s.waitOp("monitor.start") // started by Connect in its own goroutine
	}
	return sub, srv
}

func TestSubscriptionAddFetchesAndStoresWithoutActivating(t *testing.T) {
	s := newSubHarness(t, nil, nil)
	sub := s.add(subBody("#profile-title: Provider", subLink(1, ""), subLink(2, ""), "vless://bad", "happ://routing/onadd/x"), true)
	ev := s.waitIdle(sub.ID, 1)
	if ev.Result != subResultOK || ev.Counts.Servers != 2 || ev.Counts.SkippedInvalid != 1 || ev.Counts.Ignored != 1 {
		t.Fatalf("event = %+v", ev)
	}
	got := s.sub(sub.ID)
	if got.State != SubscriptionIdle || got.Name != "Provider" || got.Host != subHost || got.LastError != "" || got.LastSuccessAt.IsZero() ||
		got.IntervalHours != 24 || got.Counts.Servers != 2 {
		t.Fatalf("Subscription = %+v", got)
	}
	if want := got.LastAttemptAt.Add(24 * time.Hour); !got.NextUpdateAt.Equal(want) { // jitter 0.5 = exactly the interval
		t.Errorf("NextUpdateAt = %v, want %v", got.NextUpdateAt, want)
	}
	list, _ := s.app.Servers()
	if len(list) != 2 {
		t.Fatalf("servers = %+v", list)
	}
	for _, x := range list {
		if x.Subscription != sub.ID || x.Active {
			t.Errorf("server %+v", x)
		}
	}
	// Rule 2: nothing became active, no tunnel file, no process.
	if s.app.serverStoreActive() != "" {
		t.Error("a refresh activated a server")
	}
	if _, err := os.Stat(s.tunnelFile()); err == nil {
		t.Error("a refresh wrote the tunnel file")
	}
	if len(s.procs.started) != 0 {
		t.Errorf("processes started: %s", s.ops())
	}
	// A subscription's server cannot be removed alone (decision 49).
	if err := s.app.DeleteServer(context.Background(), list[0].ID); !errors.Is(err, ErrSubscriptionManaged) {
		t.Errorf("DeleteServer of a subscription server = %v", err)
	}
	// The first dry run happened for both new servers.
	if s.checks < 2 {
		t.Errorf("dry runs = %d", s.checks)
	}
}

// Rule 1: every kind of failure changes nothing but lastAttemptAt and lastError.
func TestSubscriptionFailureChangesNothing(t *testing.T) {
	s := newSubHarness(t, nil, nil)
	sub, _ := s.activeConnected(true)
	before := s.sub(sub.ID)
	idx, tunnel, sbcfg := s.index(), s.readTunnel(), string(s.singBoxFile())
	servers0, _ := s.app.Servers()
	tables, ops := s.tableCalls(), len(s.log.all())

	for _, c := range []struct {
		code string
		body string
		err  error
	}{
		{"network", "", &subfetch.Error{Code: subfetch.CodeNetwork}},
		{"tls", "", &subfetch.Error{Code: subfetch.CodeTLS}},
		{"http_status", "", &subfetch.Error{Code: subfetch.CodeHTTPStatus}},
		{"too_large", "", &subfetch.Error{Code: subfetch.CodeTooLarge}},
		{"blocked_address", "", &subfetch.Error{Code: subfetch.CodeBlockedAddress}},
		{"encrypted", "", &subfetch.Error{Code: subfetch.CodeEncrypted}},
		{"network", "", errors.New("a transport error quoting " + subURL)},
		{"empty", "  \n", nil},
		{"format", "<html><body>" + subCredMarker + "</body></html>", nil},
		{"format", `[{"type":"vless"}]`, nil},
		{"no_usable", subBody("vless://broken-"+subCredMarker, "#profile-title: X"), nil},
	} {
		ev := s.refresh(sub.ID, c.body, c.err)
		if ev.Result != c.code {
			t.Errorf("%s: event result %q", c.code, ev.Result)
		}
		got := s.sub(sub.ID)
		if got.LastError != c.code || !got.LastSuccessAt.Equal(before.LastSuccessAt) || got.Counts != before.Counts || got.Name != before.Name {
			t.Errorf("%s: subscription %+v", c.code, got)
		}
	}
	// Every new server failing the dry run is no_usable too.
	s.check = func(string) error { return errors.New("sing-box said no about " + subCredMarker) }
	if ev := s.refresh(sub.ID, subBody(subLink(7, ""), subLink(8, "")), nil); ev.Result != "no_usable" {
		t.Errorf("dry-run failures: %+v", ev)
	}
	s.check = func(string) error { return nil }

	servers1, _ := s.app.Servers()
	a, _ := json.Marshal(servers0)
	b, _ := json.Marshal(servers1)
	if string(a) != string(b) || s.index() != idx || s.readTunnel() != tunnel || string(s.singBoxFile()) != sbcfg {
		t.Error("a failed refresh changed the servers, the index, the tunnel file or the sing-box config")
	}
	if s.tableCalls() != tables {
		t.Error("a failed refresh ran a reload")
	}
	for _, op := range s.log.all()[ops:] {
		t.Errorf("a failed refresh touched a process: %s", op)
	}
	if s.app.pendingActivation() != nil || s.app.State() != StateConnected {
		t.Error("a failed refresh left an activation pending or changed the state")
	}
}

// Rule 2 and 3: an unchanged refresh, and one that drops the active server,
// change no active mark and kick no reload.
func TestSubscriptionUnchangedRefreshDoesNotReload(t *testing.T) {
	s := newSubHarness(t, nil, nil)
	sub, srv := s.activeConnected(true)
	tunnel := s.readTunnel()
	time.Sleep(50 * time.Millisecond) // let the kicks of the connect settle
	tables, ops, checks := s.tableCalls(), len(s.log.all()), s.checks

	if ev := s.refresh(sub.ID, subBody(subLink(1, ""), subLink(2, "")), nil); ev.Result != subResultOK {
		t.Fatalf("unchanged refresh: %+v", ev)
	}
	if s.checks != checks {
		t.Errorf("an unchanged server went through the dry run again (%d -> %d)", checks, s.checks)
	}
	// Inactive servers added and removed: still no reload.
	if ev := s.refresh(sub.ID, subBody(subLink(1, ""), subLink(3, "")), nil); ev.Result != subResultOK {
		t.Fatalf("refresh with another inactive server: %+v", ev)
	}
	// The active server disappears: kept as stale, still active (decision 50).
	if ev := s.refresh(sub.ID, subBody(subLink(3, "")), nil); ev.Result != subResultOK {
		t.Fatalf("refresh without the active server: %+v", ev)
	}
	time.Sleep(50 * time.Millisecond)
	if s.tableCalls() != tables || len(s.log.all()) != ops {
		t.Errorf("a refresh that did not change the active server reloaded: %v", s.log.all()[ops:])
	}
	if s.app.pendingActivation() != nil || s.readTunnel() != tunnel {
		t.Error("the tunnel file changed or an activation is pending")
	}
	got := s.serverByHost("192.0.2.1")
	if !got.Active || !got.Stale || got.ID != srv.ID || s.app.serverStoreActive() != srv.ID {
		t.Errorf("active server after it left the response: %+v", got)
	}
	// Disconnected, a refresh does not change the active one either.
	if err := s.app.Disconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.refresh(sub.ID, subBody(subLink(3, "")), nil)
	if s.app.serverStoreActive() != srv.ID {
		t.Error("the active mark changed while disconnected")
	}
}

// Rule 6: a.op is free while the fetch waits, so Connect proceeds.
func TestSubscriptionFetchHoldsNoLock(t *testing.T) {
	s := newSubHarness(t, nil, nil)
	sub, _ := s.activeConnected(false)
	gate := s.f.block()
	for len(s.f.started) > 0 {
		<-s.f.started
	}
	s.f.set(subBody(subLink(1, ""), subLink(4, "")), nil)
	if _, err := s.app.RefreshSubscription(sub.ID); err != nil {
		t.Fatal(err)
	}
	<-s.f.started
	if got := s.sub(sub.ID).State; got != SubscriptionUpdating {
		t.Errorf("state while fetching = %q", got)
	}
	if _, err := s.app.RefreshSubscription(sub.ID); !errors.Is(err, ErrSubscriptionBusy) {
		t.Errorf("second refresh = %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.app.Connect(ctx); err != nil {
		t.Fatalf("Connect while a fetch waits: %v", err)
	}
	if err := s.app.Disconnect(ctx); err != nil {
		t.Fatalf("Disconnect while a fetch waits: %v", err)
	}
	if _, err := s.app.AddServer(ctx, linkFor(9, "p9"), ""); err != nil {
		t.Fatalf("AddServer while a fetch waits: %v", err)
	}
	close(gate)
	if ev := s.waitIdle(sub.ID, 2); ev.Result != subResultOK {
		t.Fatalf("refresh after the gate: %+v", ev)
	}
	s.serverByHost("192.0.2.4")
}

// One fetch at a time across all subscriptions, in the order asked.
func TestSubscriptionOneFetchAtATime(t *testing.T) {
	s := newSubHarness(t, nil, nil)
	gate := s.f.block()
	s.f.set(subBody(subLink(1, "")), nil)
	a, err := s.app.AddSubscription(context.Background(), subURL, "A", true)
	if err != nil {
		t.Fatal(err)
	}
	<-s.f.started
	b, err := s.app.AddSubscription(context.Background(), subURL+"2", "B", false)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if s.f.count() != 1 || s.sub(b.ID).State != SubscriptionUpdating {
		t.Fatalf("calls %d, B state %q", s.f.count(), s.sub(b.ID).State)
	}
	close(gate)
	if ev := s.waitIdle(a.ID, 1); ev.Result != subResultOK {
		t.Errorf("A: %+v", ev)
	}
	// B's link has the identity of A's server: the owner keeps it, B counts a duplicate.
	if ev := s.waitIdle(b.ID, 1); ev.Result != subResultOK || ev.Counts.Servers != 0 || ev.Counts.SkippedDuplicate != 1 {
		t.Errorf("B: %+v", ev)
	}
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	if s.f.maxFlight != 1 {
		t.Errorf("%d fetches ran at once", s.f.maxFlight)
	}
}

// The active server's settings change while connected: one reload.
func TestSubscriptionActiveChangedWhileConnectedReloadsOnce(t *testing.T) {
	s := newSubHarness(t, nil, nil)
	sub, srv := s.activeConnected(true)
	s.log.clear()
	if ev := s.refresh(sub.ID, subBody(subLink(1, "?sni=new.example.com"), subLink(2, "")), nil); ev.Result != subResultOK {
		t.Fatalf("refresh: %+v", ev)
	}
	if !strings.Contains(s.readTunnel(), "new.example.com") || !strings.Contains(s.storedFile(srv.ID), "new.example.com") ||
		!strings.Contains(s.cachedTunnel(), "new.example.com") {
		t.Fatal("the new settings are not in the tunnel file, the store and the cache")
	}
	waitUntil(t, "retry timer", func() bool { return s.fc.Waiters() >= 1 })
	if s.log.count("restart sing-box") != 0 || s.app.pendingActivation() == nil {
		t.Fatal("restarted inside the gap, or nothing pending")
	}
	s.fc.Advance(singBoxMinGap)
	s.waitOp("restart sing-box")
	waitUntil(t, "pending cleared", func() bool { return s.app.pendingActivation() == nil })
	if !strings.Contains(string(s.singBoxFile()), "new.example.com") {
		t.Error("sing-box config lacks the new settings")
	}
	time.Sleep(30 * time.Millisecond)
	if n := s.log.count("restart sing-box"); n != 1 {
		t.Errorf("restarts = %d: %s", n, s.ops())
	}
	if s.app.LastError() != nil || s.app.State() != StateConnected || s.app.serverStoreActive() != srv.ID {
		t.Errorf("state %s, error %+v, active %q", s.app.State(), s.app.LastError(), s.app.serverStoreActive())
	}
}

// A failed reload rolls back the tunnel file, the active mark, the cached
// outbound and the stored server file; the same settings are not retried.
func TestSubscriptionActiveChangedRollbackAndNoRetry(t *testing.T) {
	s := newSubHarness(t, nil, nil)
	sub, srv := s.activeConnected(true)
	tunnel, stored, cached := s.readTunnel(), s.storedFile(srv.ID), s.cachedTunnel()
	s.procs.restartErr[nameSingBox] = []error{errors.New("start failed"), nil}
	changed := subBody(subLink(1, "?sni=new.example.com"), subLink(2, ""))
	s.refresh(sub.ID, changed, nil)
	waitUntil(t, "retry timer", func() bool { return s.fc.Waiters() >= 1 })
	s.fc.Advance(singBoxMinGap)
	waitUntil(t, "rollback", func() bool { return s.app.LastError() != nil })
	waitUntil(t, "pending cleared", func() bool { return s.app.pendingActivation() == nil })

	if s.readTunnel() != tunnel {
		t.Errorf("tunnel file not restored:\n%s", s.readTunnel())
	}
	if s.storedFile(srv.ID) != stored {
		t.Errorf("stored server file not restored:\n%s\nwant\n%s", s.storedFile(srv.ID), stored)
	}
	if s.cachedTunnel() != cached {
		t.Errorf("cached outbound not restored: %s", s.cachedTunnel())
	}
	if s.app.serverStoreActive() != srv.ID {
		t.Errorf("active = %q", s.app.serverStoreActive())
	}
	if le := s.app.LastError(); le.Code != CodeConnectFailed || le.Message != "The new server could not be used. The previous server is still in place." {
		t.Errorf("LastError = %+v", le)
	}
	if strings.Contains(string(s.singBoxFile()), "new.example.com") {
		t.Error("sing-box runs the rejected config")
	}

	// The same settings again: skipped, no reload.
	time.Sleep(30 * time.Millisecond)
	tables, restarts := s.tableCalls(), s.log.count("restart sing-box")+s.log.count("restart-failed sing-box")
	if ev := s.refresh(sub.ID, changed, nil); ev.Result != subResultOK {
		t.Fatalf("second refresh: %+v", ev)
	}
	time.Sleep(30 * time.Millisecond)
	s.fc.Advance(2 * singBoxMinGap)
	time.Sleep(30 * time.Millisecond)
	if s.tableCalls() != tables || s.log.count("restart sing-box")+s.log.count("restart-failed sing-box") != restarts || s.app.pendingActivation() != nil {
		t.Errorf("the rejected settings were tried again: %s", s.ops())
	}
	if s.readTunnel() != tunnel || s.storedFile(srv.ID) != stored {
		t.Error("the second refresh replaced the active server's settings")
	}
	if !strings.Contains(s.logs.String(), "rejected before") {
		t.Error("the skip is not logged")
	}
	// Other settings are a new attempt.
	s.refresh(sub.ID, subBody(subLink(1, "?sni=other.example.com"), subLink(2, "")), nil)
	if !strings.Contains(s.readTunnel(), "other.example.com") {
		t.Error("changed settings were not tried")
	}
	// The gap has passed, so the reload restarts sing-box at once.
	waitUntil(t, "restart with the other settings", func() bool {
		return s.log.count("restart sing-box") > restarts-1 && strings.Contains(string(s.singBoxFile()), "other.example.com")
	})
}

// A new activation forgets rejected settings.
func TestSubscriptionActivationClearsRejected(t *testing.T) {
	s := newSubHarness(t, nil, nil)
	_, srv := s.activeConnected(false)
	s.app.mu.Lock()
	s.app.rejected = map[string]string{srv.ID: "x"}
	s.app.mu.Unlock()
	other := s.serverByHost("192.0.2.2")
	if _, err := s.app.ActivateServer(context.Background(), other.ID); err != nil {
		t.Fatal(err)
	}
	s.app.mu.Lock()
	defer s.app.mu.Unlock()
	if len(s.app.rejected) != 0 {
		t.Error("ActivateServer kept the rejected settings")
	}
}

// Changed while disconnected: the tunnel file is updated, no process starts.
func TestSubscriptionActiveChangedWhileDisconnected(t *testing.T) {
	s := newSubHarness(t, nil, nil)
	sub, srv := s.activeConnected(false)
	tables := s.tableCalls()
	s.refresh(sub.ID, subBody(subLink(1, "?sni=new.example.com"), subLink(2, "")), nil)
	if !strings.Contains(s.readTunnel(), "new.example.com") || !strings.Contains(s.cachedTunnel(), "new.example.com") ||
		!strings.Contains(s.storedFile(srv.ID), "new.example.com") {
		t.Error("tunnel file, cache or store not updated")
	}
	time.Sleep(30 * time.Millisecond)
	if len(s.procs.started) != 0 || s.app.pendingActivation() != nil || s.tableCalls() != tables {
		t.Errorf("a process started, an activation is pending or a reload ran: %s", s.ops())
	}
	if s.app.serverStoreActive() != srv.ID || s.app.State() != StateDisconnected {
		t.Error("active mark or state changed")
	}
	// The next connect uses the new settings.
	if err := s.app.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(s.singBoxFile()), "new.example.com") {
		t.Error("connect did not use the updated settings")
	}
}

// A delete during a refresh discards its result.
func TestSubscriptionDeleteDuringRefresh(t *testing.T) {
	s := newSubHarness(t, nil, nil)
	gate := s.f.block()
	s.f.set(subBody(subLink(1, ""), subLink(2, "")), nil)
	sub, err := s.app.AddSubscription(context.Background(), subURL, "", true)
	if err != nil {
		t.Fatal(err)
	}
	<-s.f.started
	if err := s.app.DeleteSubscription(context.Background(), sub.ID); err != nil {
		t.Fatal(err)
	}
	close(gate)
	time.Sleep(50 * time.Millisecond)
	if list, _ := s.app.Subscriptions(); len(list) != 0 {
		t.Errorf("subscriptions = %+v", list)
	}
	if list, _ := s.app.Servers(); len(list) != 0 {
		t.Errorf("the discarded result stored servers: %+v", list)
	}
	if _, err := s.app.RefreshSubscription(sub.ID); !errors.Is(err, ErrSubscriptionNotFound) {
		t.Errorf("refresh of the deleted subscription = %v", err)
	}

	// Deleted behind the App's back while the fetch waits: ApplySubscription
	// finds it gone and the result is discarded.
	gate = s.f.block()
	sub, err = s.app.AddSubscription(context.Background(), subURL, "", true)
	if err != nil {
		t.Fatal(err)
	}
	<-s.f.started
	st, _ := s.app.serverStore()
	if _, err := st.DeleteSubscription(sub.ID); err != nil {
		t.Fatal(err)
	}
	close(gate)
	waitUntil(t, "refresh ended", func() bool {
		s.app.subMu.Lock()
		defer s.app.subMu.Unlock()
		sc := s.app.subSched[sub.ID]
		return sc != nil && !sc.running
	})
	if list, _ := s.app.Servers(); len(list) != 0 {
		t.Errorf("the discarded result stored servers: %+v", list)
	}
}

func TestSubscriptionDeleteRules(t *testing.T) {
	s := newSubHarness(t, nil, nil)
	sub, srv := s.activeConnected(true)
	ctx := context.Background()
	if err := s.app.DeleteSubscription(ctx, sub.ID); !errors.Is(err, ErrBusy) {
		t.Fatalf("delete with the active server while connected = %v", err)
	}
	if err := s.app.DeleteSubscription(ctx, "ffffffffffffffff"); !errors.Is(err, ErrSubscriptionNotFound) {
		t.Errorf("delete unknown = %v", err)
	}
	if err := s.app.Disconnect(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.app.DeleteSubscription(ctx, sub.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.tunnelFile()); err == nil {
		t.Error("the tunnel file of the removed active server is still there")
	}
	if list, _ := s.app.Servers(); len(list) != 0 || s.app.serverStoreActive() != "" || s.cachedTunnel() != "" {
		t.Errorf("servers left: %+v (active %q)", list, s.app.serverStoreActive())
	}
	_ = srv
	if err := s.app.Connect(ctx); err != nil {
		t.Fatalf("Connect after removing the active subscription: %v", err)
	}
}

func TestSubscriptionInputErrors(t *testing.T) {
	s := newSubHarness(t, nil, nil)
	ctx := context.Background()
	var texts []string
	for in, want := range map[string]error{
		"http://" + subHost + "/" + subURLMarker:               ErrInvalidInput,
		"https://user:" + subURLMarker + "@" + subHost + "/x":  ErrInvalidInput,
		"https://127.0.0.1/" + subURLMarker:                    ErrInvalidInput,
		"https://" + subHost + "/" + strings.Repeat("a", 3000): ErrInvalidInput,
		"happ://crypt3/" + subURLMarker:                        ErrSubscriptionEncrypted,
		"not a url " + subURLMarker:                            ErrInvalidInput,
	} {
		_, err := s.app.AddSubscription(ctx, in, "", true)
		if !errors.Is(err, want) {
			t.Errorf("AddSubscription(%.30q) = %v, want %v", in, err, want)
			continue
		}
		var um interface{ UserMessage() string }
		if !errors.As(err, &um) || um.UserMessage() == "" {
			t.Errorf("%v has no user sentence", err)
		}
		texts = append(texts, err.Error())
	}
	if _, err := s.app.AddServer(ctx, "happ://crypt/"+subURLMarker, ""); !errors.Is(err, ErrSubscriptionEncrypted) {
		t.Errorf("AddServer(happ://crypt) = %v", err)
	} else {
		texts = append(texts, err.Error())
	}
	sub := s.add(subBody(subLink(1, "")), true)
	if _, err := s.app.AddSubscription(ctx, subURL, "", true); !errors.Is(err, ErrDuplicate) {
		t.Errorf("same URL again = %v", err)
	}
	for _, id := range []string{"ffffffffffffffff", "../x", ""} {
		if _, err := s.app.RefreshSubscription(id); !errors.Is(err, ErrSubscriptionNotFound) {
			t.Errorf("Refresh(%q) = %v", id, err)
		}
		if _, err := s.app.EditSubscription(id, nil, nil); !errors.Is(err, ErrSubscriptionNotFound) {
			t.Errorf("Edit(%q) = %v", id, err)
		}
	}
	bad := "\x00"
	if _, err := s.app.EditSubscription(sub.ID, &bad, nil); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("Edit with a bad name = %v", err)
	}
	name := "Mine"
	if got, err := s.app.EditSubscription(sub.ID, &name, nil); err != nil || got.Name != "Mine" {
		t.Errorf("Edit = %+v, %v", got, err)
	}
	for _, x := range texts {
		if strings.Contains(x, subURLMarker) || strings.Contains(x, subHost) {
			t.Errorf("an error quotes the URL: %s", x)
		}
	}
	// No value the gateway gets has the URL.
	list, _ := s.app.Subscriptions()
	b, _ := json.Marshal(list)
	if strings.Contains(string(b), subURLMarker) {
		t.Errorf("Subscriptions() carries the URL: %s", b)
	}
	srvs, _ := s.app.Servers()
	b, _ = json.Marshal(srvs)
	if strings.Contains(string(b), subCredMarker) || strings.Contains(string(b), subURLMarker) {
		t.Errorf("Servers() carries a secret: %s", b)
	}
}

func TestSubscriptionIntervalClampAndJitter(t *testing.T) {
	c := DefaultSubscriptionsConfig()
	for _, x := range []struct {
		hours int
		want  time.Duration
	}{{0, 24 * time.Hour}, {1, time.Hour}, {12, 12 * time.Hour}, {168, 168 * time.Hour}, {500, 168 * time.Hour}} {
		if got := c.interval(x.hours); got != x.want {
			t.Errorf("interval(%d) = %v, want %v", x.hours, got, x.want)
		}
	}
	c.MinInterval = 3 * time.Hour
	if got := c.interval(1); got != 3*time.Hour {
		t.Errorf("min clamp: %v", got)
	}
	c = DefaultSubscriptionsConfig()
	for f, want := range map[int]time.Duration{1: time.Hour, 2: 2 * time.Hour, 3: 4 * time.Hour, 5: 16 * time.Hour, 6: 24 * time.Hour, 40: 24 * time.Hour} {
		if got := c.backoff(f); got != want {
			t.Errorf("backoff(%d) = %v, want %v", f, got, want)
		}
	}
	d := 10 * time.Hour
	if lo, hi := jitter(d, 0), jitter(d, 0.999999); lo != 9*time.Hour || hi >= 11*time.Hour || hi < 10*time.Hour+59*time.Minute {
		t.Errorf("jitter range [%v, %v]", lo, hi)
	}

	// In the loop: the provider's interval is clamped and the next fetch has the jitter.
	s := newSubHarness(t, nil, nil)
	s.setRand(0)
	s.f.setResp(subfetch.Response{Body: []byte(subBody(subLink(1, ""))), Meta: subfetch.Meta{UpdateInterval: 500 * time.Hour}})
	sub, err := s.app.AddSubscription(context.Background(), subURL, "", true)
	if err != nil {
		t.Fatal(err)
	}
	s.waitIdle(sub.ID, 1)
	got := s.sub(sub.ID)
	if got.IntervalHours != 168 || !got.NextUpdateAt.Equal(s.sc.Now().Add(jitter(168*time.Hour, 0))) {
		t.Errorf("clamped: %+v", got)
	}
	s.setRand(1)
	s.f.setResp(subfetch.Response{Body: []byte(subBody(subLink(1, ""))), Meta: subfetch.Meta{UpdateInterval: 2 * time.Hour}})
	if _, err := s.app.RefreshSubscription(sub.ID); err != nil {
		t.Fatal(err)
	}
	s.waitIdle(sub.ID, 2)
	got = s.sub(sub.ID)
	if got.IntervalHours != 2 || !got.NextUpdateAt.Equal(s.sc.Now().Add(jitter(2*time.Hour, 1))) {
		t.Errorf("upper jitter: %+v, now %v", got, s.sc.Now())
	}
}

// The loop on a fake clock: backoff from min_interval doubling to
// default_interval, reset by a success; a manual refresh ignores the backoff.
func TestSubscriptionLoopBackoffAndReset(t *testing.T) {
	s := newSubHarness(t, nil, nil)
	s.f.set("", &subfetch.Error{Code: subfetch.CodeNetwork})
	sub, err := s.app.AddSubscription(context.Background(), subURL, "", true)
	if err != nil {
		t.Fatal(err)
	}
	n := 1
	s.waitIdle(sub.ID, n)
	step := func(want time.Duration, result string) {
		t.Helper()
		got := s.sub(sub.ID)
		if d := got.NextUpdateAt.Sub(s.sc.Now()); d != want {
			t.Fatalf("after fetch %d: next in %v, want %v", n, d, want)
		}
		waitUntil(t, "loop timer", func() bool { return s.sc.Waiters() >= 1 })
		s.sc.Advance(want - time.Second)
		time.Sleep(20 * time.Millisecond)
		if s.f.count() != n {
			t.Fatalf("fetched before the time: %d calls", s.f.count())
		}
		s.sc.Advance(time.Second)
		n++
		if ev := s.waitIdle(sub.ID, n); ev.Result != result {
			t.Fatalf("fetch %d: %+v", n, ev)
		}
	}
	for _, d := range []time.Duration{time.Hour, 2 * time.Hour, 4 * time.Hour, 8 * time.Hour, 16 * time.Hour} {
		step(d, "network")
	}
	step(24*time.Hour, "network") // capped at default_interval
	// A manual refresh ignores the backoff and does not reset it when it fails.
	s.refresh(sub.ID, "", &subfetch.Error{Code: subfetch.CodeTLS})
	n++
	if d := s.sub(sub.ID).NextUpdateAt.Sub(s.sc.Now()); d != 24*time.Hour {
		t.Fatalf("after a failed manual refresh: next in %v", d)
	}
	s.f.set(subBody(subLink(1, "")), nil)
	step(24*time.Hour, subResultOK)
	// A success resets it: the next failure starts at min_interval again.
	s.f.set("", &subfetch.Error{Code: subfetch.CodeNetwork})
	step(24*time.Hour, "network")
	step(time.Hour, "network")
}

// The first scheduled fetch waits the startup delay; autoUpdate false is
// never fetched by itself; a fetched one follows its interval.
func TestSubscriptionLoopStartupDelayAndAutoUpdateOff(t *testing.T) {
	var due, recent, off string
	start := time.Unix(2_000_000, 0)
	s := newSubHarness(t, func(st *servers.Store) {
		a, err := st.AddSubscription(subURL, "due", true)
		if err != nil {
			t.Fatal(err)
		}
		b, err := st.AddSubscription(subURL+"2", "recent", true)
		if err != nil {
			t.Fatal(err)
		}
		c, err := st.AddSubscription("https://"+subHost+"/off/"+subURLMarker, "off", false)
		if err != nil {
			t.Fatal(err)
		}
		p, err := servers.Parse(subLink(5, ""))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.ApplySubscription(b.ID, []servers.Parsed{p}, servers.Update{At: start.Add(-time.Hour)}); err != nil {
			t.Fatal(err)
		}
		due, recent, off = a.ID, b.ID, c.ID
	}, nil)
	s.f.set(subBody(subLink(1, "")), nil)
	waitUntil(t, "loop timer", func() bool { return s.sc.Waiters() >= 1 }) // the startup schedule is set
	if got := s.sub(off).NextUpdateAt; !got.IsZero() {
		t.Errorf("autoUpdate false has NextUpdateAt %v", got)
	}
	if got := s.sub(due).NextUpdateAt; !got.Equal(start.Add(3 * time.Minute)) { // [1m, 5m] at 0.5
		t.Errorf("due: NextUpdateAt %v", got)
	}
	if got := s.sub(recent).NextUpdateAt; !got.Equal(start.Add(23 * time.Hour)) {
		t.Errorf("recent: NextUpdateAt %v", got)
	}
	s.sc.Advance(3*time.Minute - time.Second)
	time.Sleep(20 * time.Millisecond)
	if s.f.count() != 0 {
		t.Fatal("fetched before the startup delay")
	}
	s.sc.Advance(time.Second)
	s.waitIdle(due, 1)
	if s.f.count() != 1 {
		t.Fatalf("calls = %d", s.f.count())
	}
	waitUntil(t, "loop timer", func() bool { return s.sc.Waiters() >= 1 })
	s.sc.Set(start.Add(23 * time.Hour))
	s.waitIdle(recent, 1)
	for range 3 {
		waitUntil(t, "loop timer", func() bool { return s.sc.Waiters() >= 1 })
		s.sc.Advance(200 * time.Hour)
		time.Sleep(20 * time.Millisecond)
	}
	if len(s.events(off)) != 0 {
		t.Error("a subscription with autoUpdate false was fetched by itself")
	}
	// Turning it on schedules it; a manual refresh works while it is off.
	s.refresh(off, subBody(subLink(6, "")), nil)
	on := true
	if got, err := s.app.EditSubscription(off, nil, &on); err != nil || got.NextUpdateAt.IsZero() {
		t.Errorf("EditSubscription(autoUpdate on) = %+v, %v", got, err)
	}
	off2 := false
	if got, _ := s.app.EditSubscription(off, nil, &off2); !got.NextUpdateAt.IsZero() {
		t.Errorf("EditSubscription(autoUpdate off) kept NextUpdateAt %v", got.NextUpdateAt)
	}
}

// The loop ends with Run's context, also while a fetch waits, and leaves no goroutine.
func TestSubscriptionLoopStopsOnCancel(t *testing.T) {
	s := newSubHarness(t, nil, nil)
	s.f.block()
	s.f.set(subBody(subLink(1, "")), nil)
	if _, err := s.app.AddSubscription(context.Background(), subURL, "", true); err != nil {
		t.Fatal(err)
	}
	<-s.f.started
	start := time.Now()
	if err := s.stop(); err != nil {
		t.Fatalf("Run = %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("Run took %v to stop: the loop held it up", d)
	}
	buf := make([]byte, 1<<20)
	st := string(buf[:runtime.Stack(buf, true)])
	for _, f := range []string{"subscriptionLoop", "runRefresh", "(*fakeFetcher).Fetch"} {
		if strings.Contains(st, f) {
			t.Errorf("a goroutine in %s is left:\n%s", f, st)
		}
	}
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	if s.f.inFlight != 0 {
		t.Error("a fetch still runs")
	}
}

// Cancelled refreshes record nothing and do not advance the backoff.
func TestSubscriptionCancelledRefreshRecordsNothing(t *testing.T) {
	s := newSubHarness(t, nil, nil)
	sub := s.add(subBody(subLink(1, "")), true)
	before := s.sub(sub.ID)
	s.f.set("", context.Canceled)
	ev := s.refresh(sub.ID, "", context.Canceled)
	if ev.Result != "" {
		t.Errorf("event result %q", ev.Result)
	}
	got := s.sub(sub.ID)
	if got.LastError != "" || !got.LastAttemptAt.Equal(before.LastAttemptAt) {
		t.Errorf("a cancelled refresh was recorded: %+v", got)
	}
	s.app.subMu.Lock()
	f := s.app.subSched[sub.ID].failures
	s.app.subMu.Unlock()
	if f != 0 {
		t.Errorf("failures = %d", f)
	}
}
