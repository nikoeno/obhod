package servers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

const subURL = "https://example.com/sub/URLMARKER0123?token=URLMARKER0123"

func mustParse(t *testing.T, link string) Parsed {
	t.Helper()
	p, err := Parse(link)
	if err != nil {
		t.Fatalf("Parse(%q): %v", link, err)
	}
	return p
}

func subLink(i int) string {
	return fmt.Sprintf("trojan://sub-password-%d@198.51.100.%d:443#S%d", i, i, i)
}

func subLinks(t *testing.T, idx ...int) []Parsed {
	t.Helper()
	out := make([]Parsed, 0, len(idx))
	for _, i := range idx {
		out = append(out, mustParse(t, subLink(i)))
	}
	return out
}

var testUpdate = Update{At: testNow, Title: "Provider", IntervalHours: 12, Usage: &Usage{Upload: 1, Download: 2, Total: 3, Expire: testNow.Add(24 * time.Hour)}}

func newSubStore(t *testing.T, fsys FS) (*Store, string, Subscription) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "servers")
	s, err := New(dir, fsys, nil, seqID(), WithClock(func() time.Time { return testNow }))
	if err != nil {
		t.Fatal(err)
	}
	sub, err := s.AddSubscription(subURL, "", true)
	if err != nil {
		t.Fatal(err)
	}
	return s, dir, sub
}

func apply(t *testing.T, s *Store, subID string, list []Parsed) ApplyResult {
	t.Helper()
	res, err := s.ApplySubscription(subID, list, testUpdate)
	if err != nil {
		t.Fatalf("ApplySubscription: %v", err)
	}
	return res
}

// byName maps server names to servers of one subscription.
func byName(t *testing.T, s *Store, subID string) map[string]Server {
	t.Helper()
	list, _ := s.List()
	out := map[string]Server{}
	for _, v := range list {
		if v.Subscription == subID {
			out[v.Name] = v
		}
	}
	return out
}

func fileExists(dir, id string) bool {
	_, err := os.Stat(filepath.Join(dir, id+".json"))
	return err == nil
}

func TestAddSubscriptionAndSummary(t *testing.T) {
	s, dir, sub := newSubStore(t, nil)
	if !validID(sub.ID) || sub.Name != "Subscription 1" || sub.NameSet || sub.Host != "example.com" || !sub.AutoUpdate {
		t.Fatalf("summary = %+v", sub)
	}
	if u, err := s.SubscriptionURL(sub.ID); err != nil || u != subURL {
		t.Fatalf("SubscriptionURL = %q, %v", u, err)
	}
	named, err := s.AddSubscription("https://example.net/x", "Mine", false)
	if err != nil || named.Name != "Mine" || !named.NameSet || named.AutoUpdate {
		t.Fatalf("named = %+v, %v", named, err)
	}
	list, _ := s.Subscriptions()
	if len(list) != 2 || list[0].ID != sub.ID {
		t.Fatalf("Subscriptions = %+v", list)
	}
	// Reopen: the same.
	s2, err := New(dir, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := s2.Subscriptions(); len(got) != 2 || got[1].Name != "Mine" {
		t.Fatalf("reopened = %+v", got)
	}
	empty, _ := newTestStore(t, nil)
	if l, _ := empty.Subscriptions(); l == nil || len(l) != 0 {
		t.Fatalf("empty store lists %#v", l)
	}
	// Edit.
	name, off := "Renamed", false
	e, err := s.EditSubscription(sub.ID, &name, &off)
	if err != nil || e.Name != "Renamed" || !e.NameSet || e.AutoUpdate {
		t.Fatalf("Edit = %+v, %v", e, err)
	}
	bad := "two\nlines"
	if _, err := s.EditSubscription(sub.ID, &bad, nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad name: %v", err)
	}
	if _, err := s.EditSubscription("ffffffffffffffff", nil, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}
	for _, id := range []string{"", "../x", "ffffffffffffffff"} {
		if _, err := s.GetSubscription(id); !errors.Is(err, ErrNotFound) {
			t.Errorf("GetSubscription(%q) = %v", id, err)
		}
		if _, err := s.SubscriptionURL(id); !errors.Is(err, ErrNotFound) {
			t.Errorf("SubscriptionURL(%q) = %v", id, err)
		}
	}
}

func TestAddSubscriptionRules(t *testing.T) {
	s, _, _ := newSubStore(t, nil)
	if _, err := s.AddSubscription("  "+subURL+" ", "", true); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("same URL: %v", err)
	}
	for _, bad := range []string{"", "   ", "https://", "https://example.com/" + strings.Repeat("a", MaxURLBytes)} {
		if _, err := s.AddSubscription(bad, "", true); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%.40q: %v", bad, err)
		}
	}
	if _, err := s.AddSubscription("https://example.org/", strings.Repeat("n", 61), true); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("long name: %v", err)
	}
	// Exactly MaxURLBytes is accepted.
	exact := "https://example.org/" + strings.Repeat("a", MaxURLBytes-len("https://example.org/"))
	if _, err := s.AddSubscription(exact, "", true); err != nil {
		t.Fatalf("URL of exactly %d bytes: %v", MaxURLBytes, err)
	}
	for i := 3; i <= MaxSubscriptions; i++ {
		if _, err := s.AddSubscription(fmt.Sprintf("https://example.org/%d", i), "", true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.AddSubscription("https://example.org/six", "", true); !errors.Is(err, ErrSubscriptionLimit) {
		t.Fatalf("sixth: %v", err)
	}
}

// One test per row of the matching table.
func TestApplyMatchingTable(t *testing.T) {
	t.Run("same identity same settings", func(t *testing.T) {
		s, _, sub := newSubStore(t, nil)
		apply(t, s, sub.ID, subLinks(t, 1, 2))
		before := byName(t, s, sub.ID)
		renamed := mustParse(t, "trojan://sub-password-1@198.51.100.1:443#New%20name")
		res := apply(t, s, sub.ID, []Parsed{renamed, mustParse(t, subLink(2))})
		if res.Unchanged != 2 || res.Added+res.Updated+res.Removed != 0 || res.ActiveChanged {
			t.Fatalf("result %+v", res)
		}
		after := byName(t, s, sub.ID)
		if after["New name"].ID != before["S1"].ID || after["S2"].ID != before["S2"].ID {
			t.Fatalf("ids changed: %+v -> %+v", before, after)
		}
		// No fragment keeps the stored name.
		apply(t, s, sub.ID, []Parsed{mustParse(t, "trojan://sub-password-1@198.51.100.1:443")})
		if _, ok := byName(t, s, sub.ID)["New name"]; !ok {
			t.Fatal("a link without a name replaced the stored name")
		}
	})
	t.Run("same identity changed settings", func(t *testing.T) {
		s, _, sub := newSubStore(t, nil)
		apply(t, s, sub.ID, subLinks(t, 1, 2))
		ids := byName(t, s, sub.ID)
		changed := mustParse(t, "trojan://sub-password-1@198.51.100.1:443?sni=changed.example#S1")
		res := apply(t, s, sub.ID, []Parsed{changed, mustParse(t, subLink(2))})
		if res.Updated != 1 || res.Unchanged != 1 || res.ActiveChanged {
			t.Fatalf("result %+v", res)
		}
		ob, _ := s.Outbound(ids["S1"].ID)
		if !strings.Contains(string(ob), "changed.example") || byName(t, s, sub.ID)["S1"].ID != ids["S1"].ID {
			t.Fatalf("file not replaced or id changed: %s", ob)
		}
		// The same for the active server reports ActiveChanged, and the mark stays.
		_ = s.SetActive(ids["S2"].ID)
		res = apply(t, s, sub.ID, []Parsed{changed, mustParse(t, "trojan://sub-password-2@198.51.100.2:443?sni=x.example#S2")})
		if !res.ActiveChanged || res.Updated != 1 || s.Active() != ids["S2"].ID {
			t.Fatalf("active update: %+v, active %q", res, s.Active())
		}
	})
	t.Run("new identity", func(t *testing.T) {
		s, dir, sub := newSubStore(t, nil)
		res := apply(t, s, sub.ID, subLinks(t, 1, 2))
		if res.Added != 2 || res.Counts.Servers != 2 {
			t.Fatalf("result %+v", res)
		}
		for _, v := range byName(t, s, sub.ID) {
			if !fileExists(dir, v.ID) || v.Subscription != sub.ID || v.Active || v.Stale {
				t.Errorf("server %+v", v)
			}
		}
		if s.Active() != "" {
			t.Fatal("a refresh activated a server")
		}
		// A link without a name gets "Server N".
		apply(t, s, sub.ID, append(subLinks(t, 1, 2), mustParse(t, "trojan://p@198.51.100.50:443")))
		if _, ok := byName(t, s, sub.ID)["Server 3"]; !ok {
			t.Errorf("default name: %+v", byName(t, s, sub.ID))
		}
	})
	t.Run("identity of a manual or another subscription's server", func(t *testing.T) {
		s, _, sub := newSubStore(t, nil)
		other, err := s.AddSubscription("https://example.net/other", "", true)
		if err != nil {
			t.Fatal(err)
		}
		manual, err := s.Add(context.Background(), subLink(1), "Manual")
		if err != nil {
			t.Fatal(err)
		}
		apply(t, s, other.ID, subLinks(t, 2))
		otherBefore := byName(t, s, other.ID)
		res := apply(t, s, sub.ID, subLinks(t, 1, 2, 3))
		if res.Added != 1 || res.Counts.SkippedDuplicate != 2 || res.Counts.Servers != 1 {
			t.Fatalf("result %+v", res)
		}
		if g, _ := s.Get(manual.ID); g.Subscription != "" || g.Name != "Manual" {
			t.Errorf("manual server changed: %+v", g)
		}
		if got := byName(t, s, other.ID); got["S2"] != otherBefore["S2"] {
			t.Errorf("other subscription changed: %+v", got)
		}
		stored, _ := s.GetSubscription(sub.ID)
		if stored.Counts.SkippedDuplicate != 2 {
			t.Errorf("stored counts %+v", stored.Counts)
		}
		// A manual Add of a subscription's server is a duplicate.
		if _, err := s.Add(context.Background(), subLink(3), ""); !errors.Is(err, ErrDuplicate) {
			t.Errorf("manual add of a subscription server: %v", err)
		}
	})
	t.Run("gone not active", func(t *testing.T) {
		s, dir, sub := newSubStore(t, nil)
		apply(t, s, sub.ID, subLinks(t, 1, 2))
		gone := byName(t, s, sub.ID)["S2"]
		res := apply(t, s, sub.ID, subLinks(t, 1))
		if res.Removed != 1 || res.Unchanged != 1 {
			t.Fatalf("result %+v", res)
		}
		if _, err := s.Get(gone.ID); !errors.Is(err, ErrNotFound) || fileExists(dir, gone.ID) {
			t.Fatalf("not removed: %v", err)
		}
	})
	t.Run("gone active", func(t *testing.T) {
		s, dir, sub := newSubStore(t, nil)
		apply(t, s, sub.ID, subLinks(t, 1, 2))
		act := byName(t, s, sub.ID)["S2"]
		_ = s.SetActive(act.ID)
		res := apply(t, s, sub.ID, subLinks(t, 1))
		if res.StaleMarked != 1 || res.Removed != 0 || res.Counts.Servers != 2 {
			t.Fatalf("result %+v", res)
		}
		g, _ := s.Get(act.ID)
		if !g.Stale || !g.Active || s.Active() != act.ID || !fileExists(dir, act.ID) {
			t.Fatalf("active server %+v", g)
		}
	})
	t.Run("stale no longer active", func(t *testing.T) {
		s, dir, sub := newSubStore(t, nil)
		apply(t, s, sub.ID, subLinks(t, 1, 2))
		act := byName(t, s, sub.ID)["S2"]
		_ = s.SetActive(act.ID)
		apply(t, s, sub.ID, subLinks(t, 1))
		_ = s.SetActive(byName(t, s, sub.ID)["S1"].ID)
		res := apply(t, s, sub.ID, subLinks(t, 1))
		if res.Removed != 1 || res.StaleMarked != 0 {
			t.Fatalf("result %+v", res)
		}
		if _, err := s.Get(act.ID); !errors.Is(err, ErrNotFound) || fileExists(dir, act.ID) {
			t.Fatal("stale server not removed")
		}
	})
	t.Run("stale back in the response", func(t *testing.T) {
		s, _, sub := newSubStore(t, nil)
		apply(t, s, sub.ID, subLinks(t, 1, 2))
		act := byName(t, s, sub.ID)["S2"]
		_ = s.SetActive(act.ID)
		apply(t, s, sub.ID, subLinks(t, 1))
		res := apply(t, s, sub.ID, subLinks(t, 1, 2))
		g, _ := s.Get(act.ID)
		if res.Unchanged != 2 || g.Stale || !g.Active {
			t.Fatalf("result %+v, server %+v", res, g)
		}
	})
}

// TestStaleLifecycle: the active server is kept as stale across refreshes
// while active, and removed on the first refresh after the user switched.
func TestStaleLifecycle(t *testing.T) {
	s, dir, sub := newSubStore(t, nil)
	apply(t, s, sub.ID, subLinks(t, 1, 2, 3))
	act := byName(t, s, sub.ID)["S3"]
	if err := s.SetActive(act.ID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		res := apply(t, s, sub.ID, subLinks(t, 1, 2))
		g, err := s.Get(act.ID)
		if err != nil || !g.Stale || s.Active() != act.ID || res.StaleMarked != 1 {
			t.Fatalf("refresh %d: %+v %v %+v", i, g, err, res)
		}
	}
	// Reopen: stale survives in index.json.
	s2, err := New(dir, nil, nil, seqID())
	if err != nil {
		t.Fatal(err)
	}
	if g, _ := s2.Get(act.ID); !g.Stale {
		t.Fatal("stale lost on reopen")
	}
	// Switching alone does not remove it; the next refresh does.
	_ = s2.SetActive(byName(t, s2, sub.ID)["S1"].ID)
	if g, err := s2.Get(act.ID); err != nil || !g.Stale {
		t.Fatalf("removed by SetActive: %v", err)
	}
	res, err := s2.ApplySubscription(sub.ID, subLinks(t, 1, 2), testUpdate)
	if err != nil || res.Removed != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := s2.Get(act.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("stale server kept after the switch")
	}
}

func TestApplyRecordsSubscription(t *testing.T) {
	s, _, sub := newSubStore(t, nil)
	u := testUpdate
	u.Counts = Counts{Servers: 99, SkippedUnsupported: 2, SkippedInvalid: 1, Truncated: 3, Ignored: 4}
	if _, err := s.ApplySubscription(sub.ID, subLinks(t, 1, 1, 2), u); err != nil {
		t.Fatal(err)
	}
	g, _ := s.GetSubscription(sub.ID)
	want := Counts{Servers: 2, SkippedUnsupported: 2, SkippedInvalid: 1, SkippedDuplicate: 1, Truncated: 3, Ignored: 4}
	if g.Counts != want || g.Name != "Provider" || g.IntervalHours != 12 || g.Usage == nil || g.Usage.Total != 3 ||
		!g.LastSuccessAt.Equal(testNow.Truncate(time.Second)) || g.LastError != "" {
		t.Fatalf("subscription %+v (counts %+v)", g, g.Counts)
	}
	// A user's name is never replaced by the title.
	name := "Mine"
	_, _ = s.EditSubscription(sub.ID, &name, nil)
	apply(t, s, sub.ID, subLinks(t, 1, 2))
	g, _ = s.GetSubscription(sub.ID)
	if g.Name != "Mine" {
		t.Fatalf("name %q", g.Name)
	}
	// RecordAttempt changes only the attempt and the error.
	later := testNow.Add(time.Hour)
	if err := s.RecordAttempt(sub.ID, later, "network"); err != nil {
		t.Fatal(err)
	}
	g2, _ := s.GetSubscription(sub.ID)
	if g2.LastError != "network" || !g2.LastAttemptAt.Equal(later.Truncate(time.Second)) || !g2.LastSuccessAt.Equal(g.LastSuccessAt) || g2.Counts != g.Counts {
		t.Fatalf("after RecordAttempt %+v", g2)
	}
	if len(byName(t, s, sub.ID)) != 2 {
		t.Fatal("RecordAttempt touched the servers")
	}
	for _, bad := range []string{"", "Network", "dial tcp: " + subURL, strings.Repeat("a", 33)} {
		if err := s.RecordAttempt(sub.ID, later, bad); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("code %q: %v", bad, err)
		}
	}
	if err := s.RecordAttempt("ffffffffffffffff", later, "network"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
	// A success clears the error.
	apply(t, s, sub.ID, subLinks(t, 1, 2))
	if g, _ := s.GetSubscription(sub.ID); g.LastError != "" {
		t.Fatal("error not cleared")
	}
}

func TestChanged(t *testing.T) {
	s, _, sub := newSubStore(t, nil)
	apply(t, s, sub.ID, subLinks(t, 1, 2))
	list := []Parsed{
		mustParse(t, subLink(1)), // same
		mustParse(t, "trojan://sub-password-2@198.51.100.2:443?sni=x.example#S2"), // changed
		mustParse(t, subLink(3)), // new
	}
	got := s.Changed(sub.ID, list)
	if len(got) != 3 || got[0] || !got[1] || !got[2] {
		t.Fatalf("Changed = %v", got)
	}
	if got := s.Changed("ffffffffffffffff", list); !got[0] || !got[1] || !got[2] {
		t.Fatalf("unknown subscription: %v", got)
	}
}

func TestDeleteManagedAndDeleteSubscription(t *testing.T) {
	s, dir, sub := newSubStore(t, nil)
	other, _ := s.AddSubscription("https://example.net/o", "", true)
	apply(t, s, sub.ID, subLinks(t, 1, 2))
	apply(t, s, other.ID, subLinks(t, 3))
	servers := byName(t, s, sub.ID)
	if err := s.Delete(servers["S1"].ID); !errors.Is(err, ErrManaged) {
		t.Fatalf("Delete of a subscription's server: %v", err)
	}
	if _, err := s.Get(servers["S1"].ID); err != nil || !fileExists(dir, servers["S1"].ID) {
		t.Fatal("Delete changed something")
	}
	_ = s.SetActive(servers["S2"].ID)
	act, err := s.DeleteSubscription(sub.ID)
	if err != nil || act != servers["S2"].ID || s.Active() != "" {
		t.Fatalf("DeleteSubscription = %q, %v, active %q", act, err, s.Active())
	}
	for _, v := range servers {
		if _, err := s.Get(v.ID); !errors.Is(err, ErrNotFound) || fileExists(dir, v.ID) {
			t.Errorf("server %s left", v.Name)
		}
	}
	if len(byName(t, s, other.ID)) != 1 {
		t.Error("the other subscription lost servers")
	}
	if _, err := s.GetSubscription(sub.ID); !errors.Is(err, ErrNotFound) {
		t.Error("subscription left")
	}
	b, _ := os.ReadFile(filepath.Join(dir, "subscriptions.json"))
	if strings.Contains(string(b), "URLMARKER") {
		t.Error("the deleted URL is still in subscriptions.json")
	}
	if _, err := s.DeleteSubscription(sub.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("twice: %v", err)
	}
	if _, err := s.ApplySubscription(sub.ID, subLinks(t, 1), testUpdate); !errors.Is(err, ErrNotFound) {
		t.Errorf("apply to a deleted subscription: %v", err)
	}
	if len(byName(t, s, sub.ID)) != 0 {
		t.Error("apply to a deleted subscription stored servers")
	}
}

func TestPutOutbound(t *testing.T) {
	s, _, sub := newSubStore(t, nil)
	apply(t, s, sub.ID, subLinks(t, 1))
	id := byName(t, s, sub.ID)["S1"].ID
	old, _ := s.Outbound(id)
	if err := s.PutOutbound(id, json.RawMessage(`{"type":"trojan","server":"198.51.100.1","server_port":443,"password":"x"}`)); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Outbound(id); string(got) == string(old) {
		t.Fatal("not replaced")
	}
	if err := s.PutOutbound(id, old); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Outbound(id); string(got) != string(old) {
		t.Fatal("not restored")
	}
	if err := s.PutOutbound(id, json.RawMessage(`[1]`)); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("bad JSON: %v", err)
	}
	if err := s.PutOutbound("ffffffffffffffff", old); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
}

func TestLimits(t *testing.T) {
	s, _, sub := newSubStore(t, nil)
	ctx := context.Background()
	// 100 subscription servers do not count toward the 20 manual ones.
	var many []Parsed
	for i := 1; i <= MaxSubscriptionServers+5; i++ {
		many = append(many, mustParse(t, fmt.Sprintf("trojan://p%d@203.0.113.%d:%d", i, i%250+1, 1000+i)))
	}
	res := apply(t, s, sub.ID, many)
	if res.Added != MaxSubscriptionServers || res.Counts.Truncated != 5 {
		t.Fatalf("result %+v", res)
	}
	for i := 1; i <= MaxServers; i++ {
		if _, err := s.Add(ctx, trojanLink(i), ""); err != nil {
			t.Fatalf("manual %d: %v", i, err)
		}
	}
	if _, err := s.Add(ctx, trojanLink(21), ""); !errors.Is(err, ErrLimit) {
		t.Fatalf("21st manual: %v", err)
	}
	// The active server keeps its place: a response of 100 others while it is
	// gone stores 99 of them plus the stale one.
	all, _ := s.List()
	activeID := ""
	for _, v := range all {
		if v.Subscription == sub.ID {
			activeID = v.ID
			break
		}
	}
	_ = s.SetActive(activeID)
	actOB, _ := s.Outbound(activeID)
	actKey, _ := identity(actOB)
	var others []Parsed
	for i := 200; len(others) < MaxSubscriptionServers; i++ {
		p := mustParse(t, fmt.Sprintf("trojan://q%d@203.0.113.%d:%d", i, i%250+1, 2000+i))
		if k, _ := identity(p.Outbound); k != actKey {
			others = append(others, p)
		}
	}
	res = apply(t, s, sub.ID, others)
	if res.Counts.Servers != MaxSubscriptionServers || res.StaleMarked != 1 || res.Counts.Truncated != 1 {
		t.Fatalf("with a stale active server: %+v", res)
	}
	list, _ := s.List()
	n := 0
	for _, v := range list {
		if v.Subscription == sub.ID {
			n++
		}
	}
	if n != MaxSubscriptionServers {
		t.Fatalf("%d servers stored for the subscription", n)
	}
}

// stepFS fails the first write or remove whose path ends with failOn, after
// skip matching calls.
type stepFS struct {
	FS
	mu     sync.Mutex
	failOn string
	skip   int
	remove bool
}

func (f *stepFS) hit(path string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failOn == "" || !strings.HasSuffix(path, f.failOn) {
		return false
	}
	if f.skip > 0 {
		f.skip--
		return false
	}
	f.failOn = ""
	return true
}

func (f *stepFS) WriteFileAtomic(path string, data []byte, perm fs.FileMode) error {
	if !f.remove && f.hit(path) {
		return errors.New("disk full")
	}
	return f.FS.WriteFileAtomic(path, data, perm)
}

func (f *stepFS) Remove(path string) error {
	if f.remove && f.hit(path) {
		return errors.New("busy")
	}
	return f.FS.Remove(path)
}

// snapshot is everything a reopened store shows.
func snapshot(t *testing.T, dir string) string {
	t.Helper()
	s, err := New(dir, nil, nil, seqID())
	if err != nil {
		t.Fatalf("the store does not load: %v", err)
	}
	var b strings.Builder
	list, _ := s.List()
	for _, v := range list {
		ob, err := s.Outbound(v.ID)
		if err != nil {
			t.Fatalf("server %s has no file: %v", v.ID, err)
		}
		fmt.Fprintf(&b, "%+v %s\n", v, ob)
	}
	subs, _ := s.Subscriptions()
	for _, v := range subs {
		u := v.Usage
		v.Usage = nil
		fmt.Fprintf(&b, "%+v", v)
		if u != nil {
			fmt.Fprintf(&b, " usage %+v", *u)
		}
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "active %s\n", s.Active())
	return b.String()
}

func TestApplyFailingFSAtEachStep(t *testing.T) {
	// Before: S1, S2 (active), S3. The refresh changes S1, drops S3 and S2
	// (active, so stale), adds S4 and S5.
	refresh := []Parsed{
		mustParse(t, "trojan://sub-password-1@198.51.100.1:443?sni=changed.example#S1"),
		mustParse(t, subLink(4)), mustParse(t, subLink(5)),
	}
	steps := []struct {
		name   string
		failOn string
		skip   int
		remove bool
		fails  bool
	}{
		{"first server file", ".json", 0, false, true}, // the first matching write is S1's replacement
		{"second server file", ".json", 1, false, true},
		{"last server file", ".json", 2, false, true},
		{"subscriptions.json", subsName, 0, false, true},
		{"index.json", indexName, 0, false, true},
		{"removal of old files", ".json", 0, true, false},
	}
	for _, st := range steps {
		t.Run(st.name, func(t *testing.T) {
			f := &stepFS{FS: OSFS()}
			s, dir, sub := newSubStore(t, f)
			apply(t, s, sub.ID, subLinks(t, 1, 2, 3))
			act := byName(t, s, sub.ID)["S2"].ID
			dropped := byName(t, s, sub.ID)["S3"].ID
			if err := s.SetActive(act); err != nil {
				t.Fatal(err)
			}
			before := snapshot(t, dir)
			// Server files are written first, so ".json" with skip counts them in order.
			f.mu.Lock()
			f.failOn, f.skip, f.remove = st.failOn, st.skip, st.remove
			f.mu.Unlock()
			_, err := s.ApplySubscription(sub.ID, refresh, testUpdate)
			if st.fails {
				if err == nil {
					t.Fatal("the refresh succeeded")
				}
				if strings.Contains(err.Error(), "URLMARKER") {
					t.Errorf("error carries the URL: %v", err)
				}
				if got := snapshot(t, dir); got != before {
					t.Fatalf("state changed:\n%s\nwant\n%s", got, before)
				}
				// Memory too.
				if s.Active() != act || len(byName(t, s, sub.ID)) != 3 {
					t.Fatal("memory changed")
				}
				return
			}
			if err != nil {
				t.Fatalf("a failed removal failed the refresh: %v", err)
			}
			after := snapshot(t, dir)
			if !strings.Contains(after, "active "+act) {
				t.Fatalf("active mark lost:\n%s", after)
			}
			if !strings.Contains(after, "Stale:true") {
				t.Fatalf("the active server is not stale:\n%s", after)
			}
			// The reopen in snapshot removed the orphan of S3.
			if fileExists(dir, dropped) {
				t.Fatal("orphan of the removed server kept after reopen")
			}
		})
	}
}

// failAll fails every write after armed, so the undo fails as well.
type failAll struct {
	FS
	armed *bool
}

func (f failAll) WriteFileAtomic(path string, data []byte, perm fs.FileMode) error {
	if *f.armed && strings.HasSuffix(path, indexName) {
		return errors.New("disk full")
	}
	if *f.armed && strings.HasSuffix(path, subsName) && !strings.Contains(string(data), "\"Provider\"") {
		return errors.New("disk full") // the undo of subscriptions.json fails
	}
	return f.FS.WriteFileAtomic(path, data, perm)
}

func TestApplyFailedUndoStillLoads(t *testing.T) {
	armed := false
	s, dir, sub := newSubStore(t, failAll{OSFS(), &armed})
	apply(t, s, sub.ID, subLinks(t, 1, 2))
	act := byName(t, s, sub.ID)["S2"].ID
	_ = s.SetActive(act)
	armed = true
	if _, err := s.ApplySubscription(sub.ID, subLinks(t, 3), testUpdate); err == nil {
		t.Fatal("succeeded")
	}
	got := snapshot(t, dir) // loads, every indexed server has its file
	if !strings.Contains(got, "active "+act) {
		t.Fatalf("active mark lost:\n%s", got)
	}
}

func TestOrphanCleanup(t *testing.T) {
	s, dir, sub := newSubStore(t, nil)
	apply(t, s, sub.ID, subLinks(t, 1))
	orphan := filepath.Join(dir, "00000000000000ff.json")
	keep := filepath.Join(dir, "notes.json")
	for _, p := range []string{orphan, keep} {
		if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A corrupt index removes nothing.
	idx := filepath.Join(dir, indexName)
	good, _ := os.ReadFile(idx)
	_ = os.WriteFile(idx, []byte("not json"), 0o600)
	if _, err := New(dir, nil, nil, nil); err == nil {
		t.Fatal("corrupt index accepted")
	}
	if _, err := os.Stat(orphan); err != nil {
		t.Fatal("a corrupt index removed an orphan")
	}
	// A corrupt subscriptions.json removes nothing either.
	_ = os.WriteFile(idx, good, 0o600)
	subs := filepath.Join(dir, subsName)
	goodSubs, _ := os.ReadFile(subs)
	_ = os.WriteFile(subs, []byte(`{"subscriptions":[{"id":"../x"}]}`), 0o600)
	if _, err := New(dir, nil, nil, nil); err == nil {
		t.Fatal("corrupt subscriptions accepted")
	}
	if _, err := os.Stat(orphan); err != nil {
		t.Fatal("a corrupt subscriptions file removed an orphan")
	}
	// A missing index removes nothing.
	_ = os.WriteFile(subs, goodSubs, 0o600)
	_ = os.Remove(idx)
	if _, err := New(dir, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orphan); err != nil {
		t.Fatal("a missing index removed an orphan")
	}
	// A valid index removes the orphan and nothing else.
	_ = os.WriteFile(idx, good, 0o600)
	s2, err := New(dir, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orphan); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("orphan kept")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("a file that is not a server was removed")
	}
	for _, v := range byName(t, s2, sub.ID) {
		if !fileExists(dir, v.ID) {
			t.Fatal("an indexed server file was removed")
		}
	}
}

// TestGoldenIndexOfToday: an index.json written before subscriptions loads
// with every server manual, and is written back without the new fields.
func TestGoldenIndexOfToday(t *testing.T) {
	golden, err := os.ReadFile(filepath.Join("testdata", "index_v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "servers")
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(filepath.Join(dir, indexName), golden, 0o600)
	for _, id := range []string{"0123456789abcdef", "fedcba9876543210"} {
		_ = os.WriteFile(filepath.Join(dir, id+".json"), []byte(`{"type":"trojan","server":"192.0.2.1","server_port":443,"password":"p"}`), 0o600)
	}
	s, err := New(dir, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	list, _ := s.List()
	if len(list) != 2 || s.Active() != "fedcba9876543210" {
		t.Fatalf("list %+v active %q", list, s.Active())
	}
	for _, v := range list {
		if v.Subscription != "" || v.Stale {
			t.Errorf("not manual: %+v", v)
		}
	}
	if err := s.Delete(list[0].ID); err != nil {
		t.Fatalf("Delete of a manual server: %v", err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, indexName))
	if strings.Contains(string(b), "subscription") || strings.Contains(string(b), "stale") {
		t.Errorf("manual servers gained fields:\n%s", b)
	}
	if subs, _ := s.Subscriptions(); len(subs) != 0 {
		t.Error("subscriptions appeared")
	}
}

// TestUnknownSubscriptionLoadsAsManual (M1 rule): a server whose subscription
// id is not in subscriptions.json is a manual server.
func TestUnknownSubscriptionLoadsAsManual(t *testing.T) {
	s, dir, sub := newSubStore(t, nil)
	apply(t, s, sub.ID, subLinks(t, 1, 2))
	act := byName(t, s, sub.ID)["S2"].ID
	_ = s.SetActive(act)
	_ = os.WriteFile(filepath.Join(dir, subsName), []byte(`{"subscriptions":[]}`), 0o600)
	s2, err := New(dir, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	list, _ := s2.List()
	if len(list) != 2 {
		t.Fatalf("list %+v", list)
	}
	for _, v := range list {
		if v.Subscription != "" || v.Stale {
			t.Errorf("not manual: %+v", v)
		}
	}
	if s2.Active() != act {
		t.Error("active mark lost")
	}
	// It can be removed normally now.
	if err := s2.Delete(list[0].ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
}

func TestSubscriptionModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no POSIX modes; the secrets directory gets an ACL from paths.Ensure")
	}
	s, dir, sub := newSubStore(t, nil)
	apply(t, s, sub.ID, subLinks(t, 1))
	id := byName(t, s, sub.ID)["S1"].ID
	for path, want := range map[string]fs.FileMode{
		dir: 0o700, filepath.Join(dir, subsName): 0o600, filepath.Join(dir, indexName): 0o600, filepath.Join(dir, id+".json"): 0o600,
	} {
		fi, err := os.Stat(path)
		if err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: mode %v (%v), want %v", filepath.Base(path), fi.Mode().Perm(), err, want)
		}
	}
}

// TestConcurrentApplyAndDelete runs refreshes, deletes and reads at once (run
// with -race in WSL2). Every outcome must leave a store that loads.
func TestConcurrentApplyAndDelete(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "servers")
	s, err := New(dir, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var subs []Subscription
	for i := 0; i < 3; i++ {
		sub, err := s.AddSubscription(fmt.Sprintf("https://example.com/%d", i), "", true)
		if err != nil {
			t.Fatal(err)
		}
		subs = append(subs, sub)
	}
	var wg sync.WaitGroup
	for i, sub := range subs {
		wg.Add(1)
		go func(i int, sub Subscription) {
			defer wg.Done()
			for r := 0; r < 10; r++ {
				list := []Parsed{
					mustParse(t, fmt.Sprintf("trojan://c%d-%d@198.51.100.%d:443", i, r%3, i+1)),
					mustParse(t, fmt.Sprintf("trojan://c%d@198.51.100.%d:443", i, i+1)),
				}
				_ = s.Changed(sub.ID, list)
				if _, err := s.ApplySubscription(sub.ID, list, testUpdate); err != nil && !errors.Is(err, ErrNotFound) {
					t.Errorf("apply: %v", err)
				}
				_ = s.RecordAttempt(sub.ID, testNow, "network")
			}
		}(i, sub)
	}
	wg.Add(2)
	go func() {
		defer wg.Done()
		for r := 0; r < 20; r++ {
			list, _ := s.List()
			for _, v := range list {
				if v.Subscription != "" {
					_ = s.SetActive(v.ID)
					break
				}
			}
			_, _ = s.Subscriptions()
		}
	}()
	go func() {
		defer wg.Done()
		if _, err := s.DeleteSubscription(subs[1].ID); err != nil {
			t.Errorf("delete: %v", err)
		}
	}()
	wg.Wait()
	if _, err := s.GetSubscription(subs[1].ID); !errors.Is(err, ErrNotFound) {
		t.Error("deleted subscription came back")
	}
	if len(byName(t, s, subs[1].ID)) != 0 {
		t.Error("a deleted subscription's servers came back")
	}
	snapshot(t, dir)
}

// TestURLNeverLeaks: the URL marker is only in subscriptions.json.
func TestURLNeverLeaks(t *testing.T) {
	const m = "URLMARKER0123"
	s, dir, sub := newSubStore(t, nil)
	check := func(what string, err error) {
		t.Helper()
		if err == nil {
			return
		}
		if strings.Contains(err.Error(), m) {
			t.Errorf("%s: error carries the URL: %v", what, err)
		}
		if um, ok := err.(interface{ UserMessage() string }); ok && strings.Contains(um.UserMessage(), m) {
			t.Errorf("%s: UserMessage carries the URL", what)
		}
	}
	_, err := s.AddSubscription(subURL, "", true)
	check("duplicate", err)
	_, err = s.AddSubscription("https://"+m+"/"+strings.Repeat(m, MaxURLBytes/len(m)), "", true)
	check("too long", err)
	_, err = s.AddSubscription("https://exa mple.com/%zz"+m, "", true)
	check("malformed", err)
	_, err = s.AddSubscription("::"+m, "", true)
	check("no host", err)
	check("record", s.RecordAttempt(sub.ID, testNow, "x "+m))
	apply(t, s, sub.ID, subLinks(t, 1, 2))
	_ = s.SetActive(byName(t, s, sub.ID)["S1"].ID)
	apply(t, s, sub.ID, subLinks(t, 2))
	// Failing writes at each step, on stores of their own.
	for _, failOn := range []string{".json", subsName, indexName} {
		f := &stepFS{FS: OSFS()}
		s2, _, sub2 := newSubStore(t, f)
		apply(t, s2, sub2.ID, subLinks(t, 1))
		f.failOn = failOn
		_, err := s2.ApplySubscription(sub2.ID, subLinks(t, 3), testUpdate)
		check("failed apply "+failOn, err)
		f.failOn = failOn
		_, err = s2.DeleteSubscription(sub2.ID)
		check("failed delete "+failOn, err)
		f.failOn = failOn
		check("failed edit "+failOn, func() error { n := "x"; _, err := s2.EditSubscription(sub2.ID, &n, nil); return err }())
		f.failOn = failOn
		check("failed record "+failOn, s2.RecordAttempt(sub2.ID, testNow, "network"))
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		if strings.Contains(string(b), m) != (e.Name() == subsName) {
			t.Errorf("%s: URL present = %v", e.Name(), strings.Contains(string(b), m))
		}
	}
	list, _ := s.Subscriptions()
	servers, _ := s.List()
	b, _ := json.Marshal(struct {
		A []Subscription
		B []Server
	}{list, servers})
	if strings.Contains(string(b), m) {
		t.Errorf("a summary carries the URL: %s", b)
	}
}

// TestEditSubscriptionClearName: an empty name clears the user's name and goes
// back to the provider's title, else to the default name.
func TestEditSubscriptionClearName(t *testing.T) {
	s, dir, sub := newSubStore(t, nil)
	edit := func(name string) Subscription {
		t.Helper()
		got, err := s.EditSubscription(sub.ID, &name, nil)
		if err != nil {
			t.Fatalf("EditSubscription(%q): %v", name, err)
		}
		return got
	}
	if g := edit("Mine"); g.Name != "Mine" || !g.NameSet {
		t.Fatalf("set: %+v", g)
	}
	// No refresh yet, so no title: the default name.
	if g := edit(""); g.Name != "Subscription 1" || g.NameSet {
		t.Fatalf("clear without a title: %+v", g)
	}
	// A refresh with a title names it.
	apply(t, s, sub.ID, subLinks(t, 1))
	if g, _ := s.GetSubscription(sub.ID); g.Name != "Provider" || g.NameSet {
		t.Fatalf("after refresh: %+v", g)
	}
	// The user's name survives a refresh; clearing it goes back to the title.
	edit("Mine")
	apply(t, s, sub.ID, subLinks(t, 1))
	if g, _ := s.GetSubscription(sub.ID); g.Name != "Mine" {
		t.Fatalf("user name replaced: %+v", g)
	}
	if g := edit(""); g.Name != "Provider" || g.NameSet {
		t.Fatalf("clear with a title: %+v", g)
	}
	// The title is kept across a reopen.
	edit("Mine")
	s2, err := New(dir, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	empty := ""
	if g, err := s2.EditSubscription(sub.ID, &empty, nil); err != nil || g.Name != "Provider" {
		t.Fatalf("clear after reopen: %+v %v", g, err)
	}
	// A refresh without a title forgets it; the next clear uses the default.
	u := testUpdate
	u.Title = ""
	if _, err := s.ApplySubscription(sub.ID, subLinks(t, 1), u); err != nil {
		t.Fatal(err)
	}
	if g := edit(""); g.Name != "Subscription 1" {
		t.Fatalf("clear after a refresh without a title: %+v", g)
	}
	// The default skips a name another subscription uses.
	other, _ := s.AddSubscription("https://example.net/o", "Subscription 1", true)
	_ = other
	if g := edit(""); g.Name == "Subscription 1" {
		t.Fatalf("default name collides: %+v", g)
	}
	// Invalid non-empty names are still refused.
	for _, bad := range []string{"   ", "two\nlines", strings.Repeat("x", 61)} {
		if _, err := s.EditSubscription(sub.ID, &bad, nil); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}
