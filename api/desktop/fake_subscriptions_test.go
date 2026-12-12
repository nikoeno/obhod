package desktop

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/nikoejento/obhod/internal/pc"
)

// subState is the fake's subscription list. The rules mirror pc: the URL shape
// check (https, a host, no user info, 2 KiB), happ://crypt links refused, the
// same URL twice is a duplicate, 5 subscriptions at most, a refresh while one
// is updating is busy, and a delete is busy while connecting or disconnecting
// or while one of its servers is active and the app is connected. The URL is
// kept only in urls (for the leak tests), as pc keeps it only in its store.
type subState struct {
	list    []pc.Subscription
	urls    map[string]string
	next    int
	lastURL string // the last URL passed to AddSubscription
	err     map[string]error
}

var errFakeEncrypted = &userErr{pc.ErrSubscriptionEncrypted, "This is an encrypted Happ link. Ask your provider for the plain subscription URL."}

func isEncryptedLink(s string) bool {
	s = strings.TrimSpace(s)
	return len(s) >= len("happ://crypt") && strings.EqualFold(s[:len("happ://crypt")], "happ://crypt")
}

func (f *fakeEngine) failSubCall(method string, err error) {
	f.mu.Lock()
	if f.subscr.err == nil {
		f.subscr.err = map[string]error{}
	}
	f.subscr.err[method] = err
	f.mu.Unlock()
}

func (f *fakeEngine) subErr(method string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.subscr.err[method]
}

func (f *fakeEngine) setSubscriptions(list ...pc.Subscription) {
	f.mu.Lock()
	f.subscr.list = list
	f.mu.Unlock()
}

// fakeSubscription is subscription i: idle, filled in, with usage when withUsage.
func fakeSubscription(i int, withUsage bool) pc.Subscription {
	at := t0.Add(time.Duration(i) * time.Hour)
	s := pc.Subscription{
		ID: fmt.Sprintf("%016x", 0xa0+i), Name: fmt.Sprintf("Provider %d", i), Host: fmt.Sprintf("sub%d.example.com", i),
		AddedAt: at, State: pc.SubscriptionIdle, AutoUpdate: true, IntervalHours: 24,
		LastAttemptAt: at.Add(5 * time.Second), LastSuccessAt: at.Add(5 * time.Second), NextUpdateAt: at.Add(23 * time.Hour),
		Counts: pc.SubscriptionCounts{Servers: 12, SkippedUnsupported: 2, SkippedDuplicate: 1, Ignored: 3},
	}
	if withUsage {
		s.Usage = &pc.SubscriptionUsage{Download: 1 << 30, Total: 100 << 30, Expire: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}
	}
	return s
}

func (f *fakeEngine) findSub(id string) int {
	for i, s := range f.subscr.list {
		if s.ID == id {
			return i
		}
	}
	return -1
}

var errFakeSubNotFound = &userErr{pc.ErrSubscriptionNotFound, "There is no such subscription."}

func (f *fakeEngine) Subscriptions() ([]pc.Subscription, error) {
	f.call("Subscriptions")
	if err := f.subErr("Subscriptions"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]pc.Subscription{}, f.subscr.list...), nil
}

func (f *fakeEngine) AddSubscription(_ context.Context, rawURL, name string, autoUpdate bool) (pc.Subscription, error) {
	f.call(fmt.Sprintf("AddSubscription name=%s auto=%v", name, autoUpdate))
	f.mu.Lock()
	f.subscr.lastURL = rawURL
	f.mu.Unlock()
	if err := f.subErr("AddSubscription"); err != nil {
		return pc.Subscription{}, err
	}
	rawURL = strings.TrimSpace(rawURL)
	if isEncryptedLink(rawURL) {
		return pc.Subscription{}, errFakeEncrypted
	}
	u, err := url.Parse(rawURL)
	if err != nil || len(rawURL) > 2<<10 || u.Scheme != "https" || u.User != nil || u.Hostname() == "" {
		return pc.Subscription{}, &userErr{pc.ErrInvalidInput, "The subscription URL must be an https:// address without a user name or password."}
	}
	f.mu.Lock()
	for _, stored := range f.subscr.urls {
		if stored == rawURL {
			f.mu.Unlock()
			return pc.Subscription{}, &userErr{pc.ErrDuplicate, "This subscription is already in the list."}
		}
	}
	if len(f.subscr.list) >= 5 {
		f.mu.Unlock()
		return pc.Subscription{}, &userErr{pc.ErrSubscriptionLimit, "There are already 5 subscriptions. Remove one first."}
	}
	f.subscr.next++
	n := f.subscr.next
	s := pc.Subscription{
		ID: fmt.Sprintf("%016x", 0xb0+n), Name: name, Host: u.Hostname(), AddedAt: t0.Add(time.Duration(n) * time.Minute),
		State: pc.SubscriptionUpdating, AutoUpdate: autoUpdate, IntervalHours: 24,
	}
	if s.Name == "" {
		s.Name = fmt.Sprintf("Subscription %d", len(f.subscr.list)+1)
	}
	if autoUpdate {
		s.NextUpdateAt = s.AddedAt
	}
	if f.subscr.urls == nil {
		f.subscr.urls = map[string]string{}
	}
	f.subscr.urls[s.ID] = rawURL
	f.subscr.list = append(f.subscr.list, s)
	f.mu.Unlock()
	f.publish(pc.Event{Kind: pc.EventSubscription, Subscription: pc.SubscriptionEvent{ID: s.ID, State: pc.SubscriptionUpdating}})
	return s, nil
}

func (f *fakeEngine) EditSubscription(id string, name *string, autoUpdate *bool) (pc.Subscription, error) {
	desc := "EditSubscription " + id
	if name != nil {
		desc += " name=" + *name
	}
	if autoUpdate != nil {
		desc += fmt.Sprintf(" auto=%v", *autoUpdate)
	}
	f.call(desc)
	if err := f.subErr("EditSubscription"); err != nil {
		return pc.Subscription{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	i := f.findSub(id)
	if i < 0 {
		return pc.Subscription{}, errFakeSubNotFound
	}
	s := &f.subscr.list[i]
	if name != nil {
		s.Name = *name
		if s.Name == "" { // back to the provider's title (none in the fake)
			s.Name = fmt.Sprintf("Subscription %d", i+1)
		}
	}
	if autoUpdate != nil {
		s.AutoUpdate = *autoUpdate
		if !s.AutoUpdate {
			s.NextUpdateAt = time.Time{}
		}
	}
	return *s, nil
}

func (f *fakeEngine) RefreshSubscription(id string) (pc.Subscription, error) {
	f.call("RefreshSubscription " + id)
	if err := f.subErr("RefreshSubscription"); err != nil {
		return pc.Subscription{}, err
	}
	f.mu.Lock()
	i := f.findSub(id)
	if i < 0 {
		f.mu.Unlock()
		return pc.Subscription{}, errFakeSubNotFound
	}
	if f.subscr.list[i].State == pc.SubscriptionUpdating {
		f.mu.Unlock()
		return pc.Subscription{}, &userErr{pc.ErrSubscriptionBusy, "This subscription is being updated."}
	}
	f.subscr.list[i].State = pc.SubscriptionUpdating
	s := f.subscr.list[i]
	f.mu.Unlock()
	f.publish(pc.Event{Kind: pc.EventSubscription, Subscription: pc.SubscriptionEvent{ID: id, State: pc.SubscriptionUpdating}})
	return s, nil
}

// finishRefresh ends a refresh like pc does: idle, a result, and the event.
func (f *fakeEngine) finishRefresh(id, result string, counts pc.SubscriptionCounts) {
	f.mu.Lock()
	if i := f.findSub(id); i >= 0 {
		f.subscr.list[i].State = pc.SubscriptionIdle
	}
	f.mu.Unlock()
	f.publish(pc.Event{Kind: pc.EventSubscription, Subscription: pc.SubscriptionEvent{ID: id, State: pc.SubscriptionIdle, Result: result, Counts: counts}})
}

func (f *fakeEngine) DeleteSubscription(_ context.Context, id string) error {
	f.call("DeleteSubscription " + id)
	if err := f.subErr("DeleteSubscription"); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	i := f.findSub(id)
	if i < 0 {
		return errFakeSubNotFound
	}
	if f.state == pc.StateConnecting || f.state == pc.StateDisconnecting {
		return pc.ErrBusy
	}
	if f.state == pc.StateConnected {
		for _, sv := range f.srv.list {
			if sv.Active && sv.Subscription == id {
				return pc.ErrBusy
			}
		}
	}
	f.subscr.list = append(f.subscr.list[:i:i], f.subscr.list[i+1:]...)
	delete(f.subscr.urls, id)
	kept := f.srv.list[:0:0]
	for _, sv := range f.srv.list {
		if sv.Subscription != id {
			kept = append(kept, sv)
		}
	}
	f.srv.list = kept
	return nil
}
