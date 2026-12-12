package pc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/nikoejento/obhod/internal/lib/clock"
	"github.com/nikoejento/obhod/internal/pc/servers"
	"github.com/nikoejento/obhod/internal/pc/subfetch"
)

// Subscriptions (docs/tasks/09-happ-subscriptions.md M5; API.md "Subscriptions").
// The parsing and storage are internal/pc/servers, the fetch is
// internal/pc/subfetch; this file wires them: the refresh pipeline, the
// refresh loop and the exports for api/desktop.
//
// The subscription URL is a secret: it is read from the store only to hand it
// to the fetcher and is never logged, returned, put in an event or an error.
// Log lines name a subscription by its id and counts only.

// The states of a Subscription.
const (
	SubscriptionIdle     = "idle"
	SubscriptionUpdating = "updating"
)

// subResultOK is the Result of a successful refresh in a SubscriptionEvent.
const subResultOK = "ok"

// The lastError codes this module adds to subfetch's.
const (
	subCodeFormat   = "format"
	subCodeEmpty    = "empty"
	subCodeNoUsable = "no_usable"
)

// Subscription is what the gateway returns. It never has the URL.
type Subscription struct {
	ID, Name, Host string // Host: the URL's host name only (decision 17)
	AddedAt        time.Time
	State          string // SubscriptionIdle | SubscriptionUpdating (a fetch runs or is queued)
	AutoUpdate     bool
	IntervalHours  int       // the effective interval after clamping
	LastAttemptAt  time.Time // zero = never
	LastSuccessAt  time.Time // zero = never
	NextUpdateAt   time.Time // zero when AutoUpdate is false
	// LastError is "" or a code: network | tls | http_status | too_large | blocked_address | encrypted | format | empty | no_usable.
	LastError string
	Usage     *SubscriptionUsage // nil when the provider sent none
	Counts    SubscriptionCounts
}

// SubscriptionUsage is the provider's subscription-userinfo.
type SubscriptionUsage struct {
	Upload, Download, Total int64     // bytes; Total 0 = unlimited
	Expire                  time.Time // zero = no expiry
}

// SubscriptionCounts are the counts of the last successful refresh.
type SubscriptionCounts struct {
	Servers, SkippedUnsupported, SkippedInvalid, SkippedDuplicate, Truncated, Ignored int
}

// SubscriptionEvent carries the id, the state, the result code and counts
// only: never a name, host or URL (decision 42's rule).
type SubscriptionEvent struct {
	ID    string
	State string // SubscriptionUpdating | SubscriptionIdle
	// Result, with State idle: "ok" or a LastError code; "" when the refresh
	// was interrupted (the subscription was deleted, the app stopped) or its
	// result could not be stored. "" with State updating.
	Result string
	Counts SubscriptionCounts // with Result "ok"
}

// The subscription errors. Test them with errors.Is. The ones from the input
// carry a fixed sentence (a UserMessage method) and never a value.
var (
	ErrSubscriptionNotFound = errors.New("pc: subscription not found")
	// ErrSubscriptionBusy: RefreshSubscription while that subscription is updating.
	ErrSubscriptionBusy = errors.New("pc: subscription busy")
	// ErrSubscriptionEncrypted: a happ://crypt* link, as a subscription URL or in AddServer.
	ErrSubscriptionEncrypted = servers.ErrEncrypted
	// ErrSubscriptionManaged: DeleteServer on a subscription's server (decision 49).
	ErrSubscriptionManaged = servers.ErrManaged
	// ErrSubscriptionLimit: 5 subscriptions stored (decision 47).
	ErrSubscriptionLimit = servers.ErrSubscriptionLimit
)

// userError is an error of a kind with a fixed sentence for the user.
type userError struct {
	kind error
	msg  string
}

func (e *userError) Error() string        { return e.msg }
func (e *userError) Is(target error) bool { return target == e.kind }

// UserMessage returns the fixed sentence.
func (e *userError) UserMessage() string { return e.msg }

var (
	errSubNotFound  = &userError{kind: ErrSubscriptionNotFound, msg: "There is no such subscription."}
	errSubBusy      = &userError{kind: ErrSubscriptionBusy, msg: "This subscription is being updated."}
	errSubURL       = &userError{kind: ErrInvalidInput, msg: "The subscription URL must be an https:// address without a user name or password."}
	errSubEncrypted = &userError{kind: ErrSubscriptionEncrypted, msg: "This is an encrypted Happ link. Ask your provider for the plain subscription URL."}
)

// subNotFound maps the store's not-found error of a subscription call.
func subNotFound(err error) error {
	if errors.Is(err, servers.ErrNotFound) {
		return errSubNotFound
	}
	return err
}

// subFetcher downloads a subscription; subfetch.Fetcher in production.
type subFetcher interface {
	Fetch(ctx context.Context, rawURL string) (subfetch.Response, error)
}

// subSchedule is the refresh state of one subscription (guarded by subMu).
type subSchedule struct {
	queued   bool               // waiting in subQueue
	running  bool               // its refresh runs
	cancel   context.CancelFunc // of the running refresh
	failures int                // failed refreshes in a row (the backoff)
	next     time.Time          // next automatic fetch; zero = none (autoUpdate false)
}

func (a *App) subClock() clock.Clock {
	if a.d.subClk != nil {
		return a.d.subClk
	}
	return a.d.clk
}

func (a *App) random() float64 {
	if a.d.rand != nil {
		return a.d.rand()
	}
	return rand.Float64()
}

func (a *App) subCfg() SubscriptionsConfig { return a.cfg.Subscriptions.WithDefaults() }

// interval is the refresh interval for the provider's profile-update-interval
// (hours, 0 = not sent), clamped to [min_interval, 168h].
func (c SubscriptionsConfig) interval(hours int) time.Duration {
	d := c.DefaultInterval
	if hours > 0 {
		d = time.Duration(hours) * time.Hour
	}
	return min(max(d, c.MinInterval), maxSubInterval)
}

// backoff is the wait after failures failed refreshes in a row: min_interval,
// doubling, capped at default_interval.
func (c SubscriptionsConfig) backoff(failures int) time.Duration {
	d := c.MinInterval
	for i := 1; i < failures && d < c.DefaultInterval; i++ {
		d *= 2
	}
	return min(d, c.DefaultInterval)
}

// jitter spreads d uniformly over ±10% (r in [0, 1)).
func jitter(d time.Duration, r float64) time.Duration {
	return time.Duration(float64(d) * (0.9 + 0.2*r))
}

// nextFetch is the next automatic fetch after an attempt at from (zero: never
// attempted, due now). Zero when autoUpdate is off.
func (a *App) nextFetch(s servers.Subscription, failures int, from time.Time) time.Time {
	if !s.AutoUpdate {
		return time.Time{}
	}
	if from.IsZero() {
		return a.subClock().Now()
	}
	c := a.subCfg()
	d := c.interval(s.IntervalHours)
	if failures > 0 {
		d = c.backoff(failures)
	}
	return from.Add(jitter(d, a.random()))
}

// schedLocked returns the schedule of s, creating it from the stored times.
// a.subMu must be held.
func (a *App) schedLocked(s servers.Subscription) *subSchedule {
	if a.subSched == nil {
		a.subSched = map[string]*subSchedule{}
	}
	sc := a.subSched[s.ID]
	if sc == nil {
		sc = &subSchedule{}
		if s.LastError != "" {
			sc.failures = 1 // the count of earlier runs is not stored
		}
		sc.next = a.nextFetch(s, sc.failures, s.LastAttemptAt)
		a.subSched[s.ID] = sc
	}
	return sc
}

// subView builds the gateway's Subscription.
func (a *App) subView(s servers.Subscription) Subscription {
	a.subMu.Lock()
	sc := a.schedLocked(s)
	state := SubscriptionIdle
	if sc.queued || sc.running {
		state = SubscriptionUpdating
	}
	next := sc.next
	a.subMu.Unlock()
	hours := int((a.subCfg().interval(s.IntervalHours) + time.Hour - 1) / time.Hour)
	v := Subscription{
		ID: s.ID, Name: s.Name, Host: s.Host, AddedAt: s.AddedAt, State: state, AutoUpdate: s.AutoUpdate,
		IntervalHours: hours, LastAttemptAt: s.LastAttemptAt, LastSuccessAt: s.LastSuccessAt, NextUpdateAt: next,
		LastError: s.LastError, Counts: subCounts(s.Counts),
	}
	if !s.AutoUpdate {
		v.NextUpdateAt = time.Time{}
	}
	if u := s.Usage; u != nil {
		v.Usage = &SubscriptionUsage{Upload: u.Upload, Download: u.Download, Total: u.Total, Expire: u.Expire}
	}
	return v
}

func subCounts(c servers.Counts) SubscriptionCounts {
	return SubscriptionCounts{Servers: c.Servers, SkippedUnsupported: c.SkippedUnsupported, SkippedInvalid: c.SkippedInvalid,
		SkippedDuplicate: c.SkippedDuplicate, Truncated: c.Truncated, Ignored: c.Ignored}
}

// Subscriptions lists the subscriptions, oldest first; never nil. It does not
// wait for any lock of a connect or a refresh.
func (a *App) Subscriptions() ([]Subscription, error) {
	st, err := a.serverStore()
	if err != nil {
		return nil, err
	}
	list, err := st.Subscriptions()
	if err != nil {
		return nil, err
	}
	out := make([]Subscription, 0, len(list))
	for _, s := range list {
		out = append(out, a.subView(s))
	}
	return out, nil
}

// AddSubscription checks the URL (subfetch.CheckURL), stores it with no
// servers and queues the first fetch, whatever autoUpdate says; it returns at
// once with State updating. name "" takes the provider's profile-title later.
// It does not take the op lock.
func (a *App) AddSubscription(_ context.Context, rawURL, name string, autoUpdate bool) (Subscription, error) {
	rawURL = strings.TrimSpace(rawURL)
	switch err := subfetch.CheckURL(rawURL); {
	case errors.Is(err, subfetch.ErrEncryptedURL):
		return Subscription{}, errSubEncrypted
	case err != nil:
		return Subscription{}, errSubURL
	}
	st, err := a.serverStore()
	if err != nil {
		return Subscription{}, err
	}
	s, err := st.AddSubscription(rawURL, name, autoUpdate)
	if err != nil {
		return Subscription{}, err
	}
	a.log.Info("subscription added", "id", s.ID, "autoUpdate", autoUpdate)
	a.enqueue(s)
	return a.subView(s), nil
}

// EditSubscription changes the name and the auto-update flag; nil leaves a
// field unchanged, an empty name goes back to the provider's title.
func (a *App) EditSubscription(id string, name *string, autoUpdate *bool) (Subscription, error) {
	st, err := a.serverStore()
	if err != nil {
		return Subscription{}, err
	}
	before, err := st.GetSubscription(id)
	if err != nil {
		return Subscription{}, subNotFound(err)
	}
	s, err := st.EditSubscription(id, name, autoUpdate)
	if err != nil {
		return Subscription{}, subNotFound(err)
	}
	if s.AutoUpdate != before.AutoUpdate {
		a.subMu.Lock()
		sc := a.schedLocked(s)
		sc.next = time.Time{}
		if s.AutoUpdate {
			sc.next = a.nextFetch(s, sc.failures, s.LastAttemptAt)
			if now := a.subClock().Now(); sc.next.Before(now) {
				sc.next = now
			}
		}
		a.subMu.Unlock()
		a.wakeSubs()
	}
	return a.subView(s), nil
}

// RefreshSubscription queues a fetch now, ignoring the backoff; it returns at
// once with State updating. ErrSubscriptionBusy when it is already updating.
func (a *App) RefreshSubscription(id string) (Subscription, error) {
	st, err := a.serverStore()
	if err != nil {
		return Subscription{}, err
	}
	s, err := st.GetSubscription(id)
	if err != nil {
		return Subscription{}, subNotFound(err)
	}
	a.subMu.Lock()
	sc := a.schedLocked(s)
	busy := sc.queued || sc.running
	a.subMu.Unlock()
	if busy {
		return Subscription{}, errSubBusy
	}
	a.enqueue(s)
	return a.subView(s), nil
}

// DeleteSubscription removes the subscription and all its servers, cancelling
// a refresh in flight (its result is discarded). ErrBusy while connecting or
// disconnecting, or when one of its servers is active while connected;
// disconnected, an active one is removed like DeleteServer does.
func (a *App) DeleteSubscription(ctx context.Context, id string) error {
	st, err := a.serverStore()
	if err != nil {
		return err
	}
	if _, err := st.GetSubscription(id); err != nil {
		return subNotFound(err)
	}
	if a.transitioning() {
		return ErrBusy
	}
	if err := a.op.Lock(ctx); err != nil {
		return err
	}
	defer a.op.Unlock()
	if a.transitioning() {
		return ErrBusy
	}
	if act := st.Active(); act != "" && a.State() == StateConnected {
		if s, err := st.Get(act); err == nil && s.Subscription == id {
			return ErrBusy
		}
	}
	// Forget the schedule first: a refresh waiting for the lock is cancelled,
	// and one that commits later finds the subscription gone (ErrNotFound).
	a.subMu.Lock()
	if sc := a.subSched[id]; sc != nil && sc.cancel != nil {
		sc.cancel()
	}
	delete(a.subSched, id)
	a.subQueue = removeID(a.subQueue, id)
	a.subMu.Unlock()
	activeRemoved, err := st.DeleteSubscription(id)
	if err != nil {
		return subNotFound(err)
	}
	if activeRemoved != "" {
		if err := os.Remove(a.tunnelPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			a.log.Warn("could not remove the tunnel file of the deleted server", "err", err)
		}
		a.mu.Lock()
		a.outbounds.Tunnel = nil
		a.tunnelAddrs = nil
		delete(a.rejected, activeRemoved)
		a.mu.Unlock()
	}
	a.log.Info("subscription deleted", "id", id, "activeRemoved", activeRemoved != "")
	return nil
}

func removeID(ids []string, id string) []string {
	out := ids[:0]
	for _, x := range ids {
		if x != id {
			out = append(out, x)
		}
	}
	return out
}

// enqueue puts s at the end of the refresh queue (unless it is queued or
// running), announces it and wakes the loop.
func (a *App) enqueue(s servers.Subscription) {
	a.subMu.Lock()
	sc := a.schedLocked(s)
	added := !sc.queued && !sc.running
	if added {
		sc.queued = true
		a.subQueue = append(a.subQueue, s.ID)
	}
	a.subMu.Unlock()
	if added {
		a.publish(Event{Kind: EventSubscription, Subscription: SubscriptionEvent{ID: s.ID, State: SubscriptionUpdating}})
		a.wakeSubs()
	}
}

func (a *App) wakeSubs() {
	select {
	case a.subWake <- struct{}{}:
	default:
	}
}

// subscriptionLoop runs the refreshes one at a time, in the order asked, and
// queues the automatic ones when they are due. It ends with ctx and leaves no
// goroutine behind.
func (a *App) subscriptionLoop(ctx context.Context) {
	clk := a.subClock()
	a.subStartup(clk.Now())
	for ctx.Err() == nil {
		if id, rctx, cancel := a.popQueue(ctx); id != "" {
			a.runRefresh(rctx, id)
			cancel()
			continue
		}
		now := clk.Now()
		next, queued := a.queueDue(now)
		if queued {
			continue
		}
		var t clock.Timer
		var tc <-chan time.Time
		if !next.IsZero() {
			t = clk.NewTimer(next.Sub(now))
			tc = t.C()
		}
		select {
		case <-ctx.Done():
		case <-a.subWake:
		case <-tc:
		}
		if t != nil {
			t.Stop()
		}
	}
}

// subStartup builds the schedules from the stored times. Anything already
// due waits a random delay in startup_delay first.
func (a *App) subStartup(now time.Time) {
	st, err := a.serverStore()
	if err != nil {
		a.log.Warn("subscriptions: the server store cannot be opened; no automatic refresh until it can", "err", err)
		return
	}
	list, err := st.Subscriptions()
	if err != nil {
		return
	}
	sd := a.subCfg().StartupDelay
	first := now.Add(sd[0] + time.Duration(a.random()*float64(sd[1]-sd[0])))
	a.subMu.Lock()
	defer a.subMu.Unlock()
	for _, s := range list {
		sc := a.schedLocked(s)
		if sc.queued || sc.running || sc.next.IsZero() {
			continue
		}
		if !sc.next.After(now) {
			sc.next = first
		}
	}
}

// popQueue takes the first queued subscription and marks it running, with a
// context its delete can cancel. id is "" when the queue is empty.
func (a *App) popQueue(ctx context.Context) (string, context.Context, context.CancelFunc) {
	a.subMu.Lock()
	defer a.subMu.Unlock()
	for len(a.subQueue) > 0 {
		id := a.subQueue[0]
		a.subQueue = a.subQueue[1:]
		sc := a.subSched[id]
		if sc == nil {
			continue // deleted while queued
		}
		rctx, cancel := context.WithCancel(ctx)
		sc.queued, sc.running, sc.cancel = false, true, cancel
		return id, rctx, cancel
	}
	return "", nil, nil
}

// queueDue queues the subscriptions whose automatic fetch is due and returns
// the earliest later one (zero: none) and whether anything was queued.
func (a *App) queueDue(now time.Time) (next time.Time, queued bool) {
	st, err := a.serverStore()
	if err != nil {
		return time.Time{}, false
	}
	list, err := st.Subscriptions()
	if err != nil {
		return time.Time{}, false
	}
	type due struct {
		id string
		at time.Time
	}
	var ready []due
	a.subMu.Lock()
	for _, s := range list {
		sc := a.schedLocked(s)
		if sc.queued || sc.running || sc.next.IsZero() || !s.AutoUpdate {
			continue
		}
		if !sc.next.After(now) {
			ready = append(ready, due{s.ID, sc.next})
			continue
		}
		if next.IsZero() || sc.next.Before(next) {
			next = sc.next
		}
	}
	sort.SliceStable(ready, func(i, j int) bool { return ready[i].at.Before(ready[j].at) })
	for _, d := range ready {
		a.subSched[d.id].queued = true
		a.subQueue = append(a.subQueue, d.id)
	}
	a.subMu.Unlock()
	for _, d := range ready {
		a.publish(Event{Kind: EventSubscription, Subscription: SubscriptionEvent{ID: d.id, State: SubscriptionUpdating}})
	}
	return next, len(ready) > 0
}

// refreshResult is the outcome of one refresh.
type refreshResult struct {
	code    string // "" = success; else a lastError code
	discard bool   // nothing is stored: cancelled, deleted meanwhile, or a local storage failure
	counts  servers.Counts
}

// runRefresh runs one refresh of id, records its outcome, schedules the next
// automatic one and announces the result.
func (a *App) runRefresh(ctx context.Context, id string) {
	a.publish(Event{Kind: EventSubscription, Subscription: SubscriptionEvent{ID: id, State: SubscriptionUpdating}})
	at := a.subClock().Now()
	a.log.Debug("subscription refresh started", "id", id)
	res := a.refreshOnce(ctx, id, at)

	st, err := a.serverStore()
	if err != nil {
		return
	}
	if res.code != "" && !res.discard {
		if err := st.RecordAttempt(id, at, res.code); err != nil && !errors.Is(err, servers.ErrNotFound) {
			a.log.Error("subscription refresh: could not store the result", "id", id, "err", err)
		}
	}
	s, gone := st.GetSubscription(id)
	a.subMu.Lock()
	sc := a.subSched[id]
	if sc != nil {
		sc.running, sc.cancel = false, nil
		if gone == nil {
			switch {
			case res.discard:
			case res.code == "":
				sc.failures = 0
			default:
				sc.failures++
			}
			sc.next = a.nextFetch(s, sc.failures, at)
		}
	}
	a.subMu.Unlock()
	if sc == nil || gone != nil {
		return // deleted meanwhile: the delete answered the client already
	}
	ev := SubscriptionEvent{ID: id, State: SubscriptionIdle, Result: res.code}
	switch {
	case res.discard:
		ev.Result = ""
	case res.code == "":
		ev.Result, ev.Counts = subResultOK, subCounts(res.counts)
	}
	a.publish(Event{Kind: EventSubscription, Subscription: ev})
}

// refreshOnce is the pipeline: fetch, ParseList, the dry run of new or changed
// servers (no lock held), then ApplySubscription and, when the active server's
// settings changed, applyActiveUpdate, both under a.op. A failure changes
// nothing (rule 1); the caller records its code.
func (a *App) refreshOnce(ctx context.Context, id string, at time.Time) refreshResult {
	st, err := a.serverStore()
	if err != nil {
		return refreshResult{discard: true}
	}
	rawURL, err := st.SubscriptionURL(id)
	if err != nil {
		return refreshResult{discard: true}
	}
	if a.d.subFetch == nil {
		return refreshResult{code: subfetch.CodeNetwork}
	}
	resp, err := a.d.subFetch.Fetch(ctx, rawURL)
	if ctx.Err() != nil {
		return refreshResult{discard: true}
	}
	if err != nil {
		code := subfetch.CodeOf(err) // never the error text: an http.Client error quotes the URL
		if errors.Is(err, subfetch.ErrEncryptedURL) {
			code = subfetch.CodeEncrypted
		}
		if code == "" {
			return refreshResult{discard: true}
		}
		a.log.Warn("subscription refresh failed", "id", id, "code", code)
		return refreshResult{code: code}
	}
	list, err := servers.ParseList(resp.Body)
	if err != nil {
		code := subCodeFormat
		switch {
		case errors.Is(err, servers.ErrEmpty):
			code = subCodeEmpty
		case errors.Is(err, servers.ErrTooLarge):
			code = subfetch.CodeTooLarge
		}
		a.log.Warn("subscription refresh failed", "id", id, "code", code)
		return refreshResult{code: code}
	}
	meta := resp.Meta.Merge(subfetch.ParseMeta(list.Meta))
	cands := append([]servers.Parsed(nil), list.Servers...)
	a.keepRejected(st, id, cands)

	// The dry run of the new and changed servers, with no lock held (rule 6).
	counts := list.Counts
	changed := st.Changed(id, cands)
	checked := make([]servers.Parsed, 0, len(cands))
	for i, p := range cands {
		if changed[i] {
			if err := a.checkOutbound(ctx, p.Outbound); err != nil {
				if ctx.Err() != nil {
					return refreshResult{discard: true}
				}
				counts.SkippedInvalid++
				continue
			}
		}
		checked = append(checked, p)
	}
	if len(checked) == 0 {
		a.log.Warn("subscription refresh failed", "id", id, "code", subCodeNoUsable,
			"unsupported", counts.SkippedUnsupported, "invalid", counts.SkippedInvalid)
		return refreshResult{code: subCodeNoUsable}
	}
	u := servers.Update{At: at, Title: meta.Title, IntervalHours: int(meta.UpdateInterval / time.Hour), Counts: counts}
	if mu := meta.Usage; mu != nil {
		u.Usage = &servers.Usage{Upload: mu.Upload, Download: mu.Download, Total: mu.Total, Expire: mu.Expire}
	}

	// Commit under the op lock (rule 6: only here).
	if err := a.op.Lock(ctx); err != nil {
		return refreshResult{discard: true}
	}
	defer a.op.Unlock()
	active := st.Active()
	var old json.RawMessage
	if active != "" {
		if s, err := st.Get(active); err == nil && s.Subscription == id {
			old, _ = st.Outbound(active)
		}
	}
	res, err := st.ApplySubscription(id, checked, u)
	switch {
	case errors.Is(err, servers.ErrNotFound):
		a.log.Info("subscription deleted during its refresh; the result is discarded", "id", id)
		return refreshResult{discard: true}
	case err != nil:
		a.log.Error("subscription refresh: could not store the servers; nothing changed", "id", id, "err", err)
		return refreshResult{discard: true}
	}
	a.log.Info("subscription refreshed", "id", id, "added", res.Added, "updated", res.Updated, "removed", res.Removed,
		"unchanged", res.Unchanged, "stale", res.StaleMarked, "activeChanged", res.ActiveChanged, "servers", res.Counts.Servers,
		"unsupported", res.Counts.SkippedUnsupported, "invalid", res.Counts.SkippedInvalid, "duplicate", res.Counts.SkippedDuplicate,
		"truncated", res.Counts.Truncated, "ignored", res.Counts.Ignored)
	if res.ActiveChanged {
		a.applyActiveUpdate(st, active, old)
	}
	return refreshResult{counts: res.Counts}
}

// outboundHash identifies settings the way the store compares them.
func outboundHash(ob []byte) string {
	sum := sha256.Sum256(bytes.TrimSpace(ob))
	return hex.EncodeToString(sum[:])
}

// keepRejected replaces, in list, settings of this subscription's active
// server that a reload already rejected with the stored ones, so the refresh
// sees the server unchanged and does not restart sing-box again.
func (a *App) keepRejected(st *servers.Store, subID string, list []servers.Parsed) {
	active := st.Active()
	if active == "" {
		return
	}
	a.mu.Lock()
	h, ok := a.rejected[active]
	a.mu.Unlock()
	if !ok {
		return
	}
	if s, err := st.Get(active); err != nil || s.Subscription != subID {
		return
	}
	cur, err := st.Outbound(active)
	if err != nil {
		return
	}
	for i := range list {
		if outboundHash(list[i].Outbound) == h {
			list[i].Outbound = append(json.RawMessage(nil), bytes.TrimSpace(cur)...)
			a.log.Info("subscription refresh: the active server's new settings were rejected before; keeping the current ones", "id", subID)
		}
	}
}

// applyActiveUpdate applies the active server's new stored settings after a
// refresh replaced them; a.op must be held. It exports them to the tunnel
// file and the cached outbound. Connected, the reload path restarts sing-box
// once (rollback on failure, which then restores old into the store as well);
// disconnected, nothing else happens. It never changes which server is active.
func (a *App) applyActiveUpdate(st *servers.Store, id string, old json.RawMessage) {
	newOb, err := st.Outbound(id)
	if err != nil {
		a.log.Error("subscription refresh: could not read the active server's new settings", "err", err)
		return
	}
	prevFile, rerr := os.ReadFile(a.tunnelPath())
	hadFile := rerr == nil
	if err := st.ExportTo(id, a.tunnelPath()); err != nil {
		a.log.Error("subscription refresh: could not write the tunnel file; the active server keeps its previous settings", "err", err)
		if old != nil {
			if perr := st.PutOutbound(id, old); perr != nil {
				a.log.Error("could not restore the stored server settings", "err", perr)
			}
		}
		return
	}
	a.mu.Lock()
	delete(a.rejected, id) // a new attempt with new settings
	connected := a.state == StateConnected
	if connected {
		if a.pending == nil {
			a.pending = &activation{prevActive: id, prevFile: prevFile, hadFile: hadFile, prevOutbound: a.outbounds.Tunnel, prevAddrs: a.tunnelAddrs}
		}
		a.pending.saveStored(id, old)
		a.pending.update = &rejectedSettings{id: id, hash: outboundHash(newOb)}
	}
	if tunnelHost(newOb) != tunnelHost(a.outbounds.Tunnel) {
		a.tunnelAddrs = nil // a new host name is looked up again at the next connect
	}
	a.outbounds.Tunnel, a.haveOutbounds = newOb, true
	a.mu.Unlock()
	a.log.Info("the active server's settings were updated by its subscription", "reload", connected)
	if connected {
		select {
		case a.kick <- struct{}{}:
		default:
		}
	}
}
