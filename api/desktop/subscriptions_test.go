package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nikoejento/obhod/internal/pc"
)

const (
	subID1 = "00000000000000a1"
	subID2 = "00000000000000a2"
	// subURLMarker is planted in every subscription URL of these tests: it must
	// reach no response, event or log line.
	subURLMarker = "SUB-URL-TOKEN-7c41"
)

var markedURL = "https://sub.example.com/api/" + subURLMarker + "?token=" + subURLMarker

func fillSubscriptions(e *env) {
	a, b := fakeSubscription(1, true), fakeSubscription(2, false)
	// No auto-update (nothing scheduled), the last attempt failed, and no subscription-userinfo.
	b.AutoUpdate, b.NextUpdateAt, b.LastError = false, time.Time{}, "network"
	b.LastAttemptAt = b.LastSuccessAt.Add(24 * time.Hour)
	e.eng.setSubscriptions(a, b)
}

// subServer is a server of subscription sub.
func subServer(i int, sub string, active, stale bool) pc.Server {
	s := fakeServer(i, active)
	s.Subscription, s.Stale = sub, stale
	return s
}

func TestGetSubscriptionsGolden(t *testing.T) {
	e := newEnv(t)
	r := e.get("/api/v1/subscriptions")
	if r.code != 200 || strings.TrimSpace(string(r.body)) != "[]" {
		t.Fatalf("empty list: %d %s", r.code, r.body)
	}
	golden(t, "subscriptions_empty", r.body)
	fillSubscriptions(e)
	r = e.get("/api/v1/subscriptions")
	if r.code != 200 {
		t.Fatalf("%d %s", r.code, r.body)
	}
	golden(t, "subscriptions_filled", r.body)
	// Exactly the contract's fields, never a URL.
	var list []map[string]any
	r.json(t, &list)
	want := []string{"id", "name", "host", "addedAt", "state", "autoUpdate", "intervalHours", "lastAttemptAt",
		"lastSuccessAt", "nextUpdateAt", "lastError", "usage", "counts"}
	for _, o := range list {
		if len(o) != len(want) {
			t.Errorf("subscription object has %d fields: %v", len(o), o)
		}
		for _, k := range want {
			if _, ok := o[k]; !ok {
				t.Errorf("field %s missing: %v", k, o)
			}
		}
		if _, ok := o["url"]; ok {
			t.Errorf("a subscription carries a url: %v", o)
		}
	}
	if list[1]["usage"] != nil {
		t.Errorf("usage without subscription-userinfo = %v, want null", list[1]["usage"])
	}
	e.eng.failSubCall("Subscriptions", errors.New("read /secret/path: denied"))
	r = e.get("/api/v1/subscriptions")
	if r.code != 500 || r.errCode(t) != "internal" || strings.Contains(string(r.body), "/secret/path") {
		t.Fatalf("list error: %d %s", r.code, r.body)
	}
	if r := e.do("GET", "/api/v1/subscriptions", `{}`); r.code != 400 {
		t.Errorf("GET with a body: %d", r.code)
	}
}

func TestPostSubscription(t *testing.T) {
	e := newEnv(t)
	r := e.do("POST", "/api/v1/subscriptions", `{"url":"https://sub.example.com/a"}`)
	if r.code != http.StatusAccepted {
		t.Fatalf("%d %s", r.code, r.body)
	}
	golden(t, "subscription_created", r.body)
	var sub subscriptionBody
	r.json(t, &sub)
	if sub.State != "updating" || !sub.AutoUpdate || sub.Host != "sub.example.com" {
		t.Fatalf("created = %+v", sub)
	}
	if got := e.eng.called(); got[len(got)-1] != "AddSubscription name= auto=true" {
		t.Errorf("autoUpdate does not default to true: %v", got)
	}
	r = e.do("POST", "/api/v1/subscriptions", `{"url":"https://sub.example.com/b","name":"Мой провайдер","autoUpdate":false}`)
	r.json(t, &sub)
	if r.code != 202 || sub.Name != "Мой провайдер" || sub.AutoUpdate {
		t.Fatalf("named, no auto-update: %d %s", r.code, r.body)
	}
	if got := e.eng.called(); got[len(got)-1] != "AddSubscription name=Мой провайдер auto=false" {
		t.Errorf("engine call: %v", got)
	}
	// A URL of exactly 2 KiB reaches the engine; the gateway ignores surrounding spaces for the limit.
	long := "https://sub.example.com/" + strings.Repeat("a", maxSubscriptionURL-len("https://sub.example.com/"))
	if r := e.do("POST", "/api/v1/subscriptions", `{"url":"  `+long+`  "}`); r.code != 202 {
		t.Errorf("URL of exactly 2 KiB: %d %s", r.code, r.body)
	}
}

func TestPostSubscriptionValidation(t *testing.T) {
	e := newEnv(t)
	over := "https://sub.example.com/" + strings.Repeat("a", maxSubscriptionURL)
	cases := []struct {
		name, body, ctype string
		code              int
		errcode           string
	}{
		{"no body", ``, "", 400, "bad_request"},
		{"empty object", `{}`, "application/json", 400, "bad_request"},
		{"empty url", `{"url":""}`, "application/json", 400, "bad_request"},
		{"blank url", `{"url":"   "}`, "application/json", 400, "bad_request"},
		{"unknown field", `{"url":"https://sub.example.com/","input":"y"}`, "application/json", 400, "bad_request"},
		{"url wrong type", `{"url":5}`, "application/json", 400, "bad_request"},
		{"autoUpdate wrong type", `{"url":"https://sub.example.com/","autoUpdate":"yes"}`, "application/json", 400, "bad_request"},
		{"name wrong type", `{"url":"https://sub.example.com/","name":5}`, "application/json", 400, "bad_request"},
		{"name too long", `{"url":"https://sub.example.com/","name":"` + strings.Repeat("n", 61) + `"}`, "application/json", 400, "bad_request"},
		{"name with newline", `{"url":"https://sub.example.com/","name":"a\nb"}`, "application/json", 400, "bad_request"},
		{"name blank", `{"url":"https://sub.example.com/","name":"  "}`, "application/json", 400, "bad_request"},
		{"trailing data", `{"url":"https://sub.example.com/"} {}`, "application/json", 400, "bad_request"},
		{"not json", `url=x`, "application/x-www-form-urlencoded", 415, "bad_request"},
		{"text/plain", `{"url":"https://sub.example.com/"}`, "text/plain", 415, "bad_request"},
		{"body too big", `{"url":"` + strings.Repeat("a", maxBodyBytes) + `"}`, "application/json", 413, "too_large"},
		{"url over 2 KiB", `{"url":"` + over + `"}`, "application/json", 422, "invalid_input"},
	}
	for _, c := range cases {
		var rd io.Reader
		hdr := []string{}
		if c.body != "" {
			rd = strings.NewReader(c.body)
			hdr = []string{"Content-Type", c.ctype}
		}
		r := e.send(e.request("POST", "/api/v1/subscriptions", rd, hdr...))
		if r.code != c.code {
			t.Errorf("%s: %d %s, want %d", c.name, r.code, r.body, c.code)
		} else if r.errCode(t) != c.errcode {
			t.Errorf("%s: code %s", c.name, r.errCode(t))
		}
	}
	if n := e.eng.callCount("AddSubscription"); n != 0 {
		t.Errorf("a rejected request reached the engine: %d calls", n)
	}
	golden(t, "error_subscription_bad_request", e.do("POST", "/api/v1/subscriptions", `{}`).body)
	golden(t, "error_subscription_url_too_long", e.do("POST", "/api/v1/subscriptions", `{"url":"`+over+`"}`).body)
	golden(t, "error_subscription_name_bad_request", e.do("POST", "/api/v1/subscriptions", `{"url":"https://sub.example.com/","name":"a\nb"}`).body)
	golden(t, "error_subscription_too_large", e.do("POST", "/api/v1/subscriptions", `{"url":"`+strings.Repeat("a", maxBodyBytes)+`"}`).body)
	if r := e.do("PUT", "/api/v1/subscriptions", `{}`); r.code != 405 || !strings.Contains(r.hdr.Get("Allow"), "POST") || !strings.Contains(r.hdr.Get("Allow"), "GET") {
		t.Errorf("PUT subscriptions: %d allow=%q", r.code, r.hdr.Get("Allow"))
	}
}

func TestSubscriptionErrorCodes(t *testing.T) {
	e := newEnv(t)
	// The fake's own rules (as pc's): each kind of refused URL.
	for name, c := range map[string]struct {
		url     string
		code    int
		errcode string
	}{
		"http":       {"http://sub.example.com/", 422, "invalid_input"},
		"user info":  {"https://user:pass@sub.example.com/", 422, "invalid_input"},
		"encrypted":  {"happ://crypt3/AAAA", 422, "subscription_encrypted"},
		"encrypted4": {"HAPP://CRYPT4/AAAA", 422, "subscription_encrypted"},
	} {
		r := e.do("POST", "/api/v1/subscriptions", `{"url":"`+c.url+`"}`)
		if r.code != c.code || r.errCode(t) != c.errcode {
			t.Errorf("%s: %d %s", name, r.code, r.body)
		}
	}
	cases := []struct {
		name    string
		err     error
		code    int
		errcode string
	}{
		{"invalid", &userErr{pc.ErrInvalidInput, "The subscription URL must be an https:// address without a user name or password."}, 422, "invalid_input"},
		{"encrypted", &userErr{pc.ErrSubscriptionEncrypted, "This is an encrypted Happ link. Ask your provider for the plain subscription URL."}, 422, "subscription_encrypted"},
		{"duplicate", &userErr{pc.ErrDuplicate, "This subscription is already in the list."}, 409, "duplicate"},
		{"limit", &userErr{pc.ErrSubscriptionLimit, "There are already 5 subscriptions. Remove one first."}, 409, "limit_reached"},
		{"internal", errors.New("write /secret/path: disk full"), 500, "internal"},
		{"wrapped duplicate", fmt.Errorf("add: %w", &userErr{pc.ErrDuplicate, "This subscription is already in the list."}), 409, "duplicate"},
	}
	for _, c := range cases {
		e.eng.failSubCall("AddSubscription", c.err)
		r := e.do("POST", "/api/v1/subscriptions", `{"url":"https://sub.example.com/"}`)
		if r.code != c.code || r.errCode(t) != c.errcode {
			t.Errorf("%s: %d %s", c.name, r.code, r.body)
			continue
		}
		if !strings.HasPrefix(c.name, "wrapped") {
			golden(t, "error_subscription_"+c.name, r.body)
		}
		if strings.Contains(string(r.body), "/secret/path") {
			t.Errorf("%s: internal text leaked: %s", c.name, r.body)
		}
	}
	// Unmarked engine text is replaced by the default sentence of its code.
	e.eng.failSubCall("AddSubscription", fmt.Errorf("%w: bad %s", pc.ErrInvalidInput, markedURL))
	if r := e.do("POST", "/api/v1/subscriptions", `{"url":"https://sub.example.com/"}`); r.code != 422 || strings.Contains(string(r.body), subURLMarker) {
		t.Errorf("unmarked error text reached the client: %d %s", r.code, r.body)
	}
	// The real limit and duplicate rules of the fake, end to end.
	e.eng.failSubCall("AddSubscription", nil)
	for i := 0; i < 5; i++ {
		if r := e.do("POST", "/api/v1/subscriptions", fmt.Sprintf(`{"url":"https://sub.example.com/%d"}`, i)); r.code != 202 {
			t.Fatalf("add %d: %d %s", i, r.code, r.body)
		}
	}
	if r := e.do("POST", "/api/v1/subscriptions", `{"url":"https://sub.example.com/0"}`); r.code != 409 || r.errCode(t) != "duplicate" {
		t.Errorf("same URL again: %d %s", r.code, r.body)
	}
	if r := e.do("POST", "/api/v1/subscriptions", `{"url":"https://sub.example.com/6"}`); r.code != 409 || r.errCode(t) != "limit_reached" {
		t.Errorf("6th: %d %s", r.code, r.body)
	}
}

func TestPatchSubscription(t *testing.T) {
	e := newEnv(t)
	fillSubscriptions(e)
	r := e.do("PATCH", "/api/v1/subscriptions/"+subID1, `{"name":"Work","autoUpdate":false}`)
	if r.code != 200 {
		t.Fatalf("%d %s", r.code, r.body)
	}
	golden(t, "subscription_updated", r.body)
	if got := e.eng.called(); got[len(got)-1] != "EditSubscription "+subID1+" name=Work auto=false" {
		t.Errorf("engine call: %v", got)
	}
	r = e.do("PATCH", "/api/v1/subscriptions/"+subID1, `{"autoUpdate":true}`)
	if r.code != 200 {
		t.Fatalf("auto only: %d %s", r.code, r.body)
	}
	if got := e.eng.called(); got[len(got)-1] != "EditSubscription "+subID1+" auto=true" {
		t.Errorf("a missing name was not passed as unchanged: %v", got)
	}
	// An empty name goes back to the provider's title.
	if r := e.do("PATCH", "/api/v1/subscriptions/"+subID1, `{"name":""}`); r.code != 200 {
		t.Errorf("empty name: %d %s", r.code, r.body)
	}
	if got := e.eng.called(); got[len(got)-1] != "EditSubscription "+subID1+" name=" {
		t.Errorf("engine call: %v", got)
	}
	calls := e.eng.callCount("EditSubscription")
	for name, body := range map[string]string{
		"empty object": `{}`, "no body": ``, "unknown field": `{"url":"https://x.example/"}`, "wrong type": `{"autoUpdate":1}`,
		"name too long": `{"name":"` + strings.Repeat("n", 61) + `"}`, "name blank": `{"name":"   "}`, "name control": `{"name":"a\tb"}`,
		"null fields": `{"name":null,"autoUpdate":null}`,
	} {
		if r := e.do("PATCH", "/api/v1/subscriptions/"+subID1, body); r.code != 400 || r.errCode(t) != "bad_request" {
			t.Errorf("%s: %d %s", name, r.code, r.body)
		}
	}
	if n := e.eng.callCount("EditSubscription"); n != calls {
		t.Errorf("a rejected PATCH reached the engine")
	}
	golden(t, "error_subscription_patch_empty", e.do("PATCH", "/api/v1/subscriptions/"+subID1, `{}`).body)
	r = e.do("PATCH", "/api/v1/subscriptions/ffffffffffffffff", `{"autoUpdate":true}`)
	if r.code != 404 || r.errCode(t) != "not_found" {
		t.Errorf("unknown id: %d %s", r.code, r.body)
	}
	golden(t, "error_subscription_not_found", r.body)
	for _, id := range []string{"1", "..", "ZZZZZZZZZZZZZZZZ", subID1 + "x", subID1 + "%2f..", "00000000000000A1"} {
		if r := e.do("PATCH", "/api/v1/subscriptions/"+id, `{"autoUpdate":true}`); r.code != 404 {
			t.Errorf("id %q: %d %s", id, r.code, r.body)
		}
	}
	// A name the engine refuses is the contract's 400, with a fixed sentence.
	e.eng.failSubCall("EditSubscription", fmt.Errorf("%w: %s", pc.ErrInvalidInput, subURLMarker))
	if r := e.do("PATCH", "/api/v1/subscriptions/"+subID1, `{"name":"ok"}`); r.code != 400 || strings.Contains(string(r.body), subURLMarker) {
		t.Errorf("engine refused the name: %d %s", r.code, r.body)
	}
	if r := e.get("/api/v1/subscriptions/" + subID1); r.code != 405 || !strings.Contains(r.hdr.Get("Allow"), "PATCH") || !strings.Contains(r.hdr.Get("Allow"), "DELETE") {
		t.Errorf("GET one subscription: %d allow=%q", r.code, r.hdr.Get("Allow"))
	}
	if r := e.do("POST", "/api/v1/subscriptions/"+subID1, `{}`); r.code != 405 {
		t.Errorf("POST one subscription: %d", r.code)
	}
}

func TestRefreshSubscription(t *testing.T) {
	e := newEnv(t)
	fillSubscriptions(e)
	r := e.post("/api/v1/subscriptions/" + subID1 + "/refresh")
	if r.code != http.StatusAccepted {
		t.Fatalf("%d %s", r.code, r.body)
	}
	golden(t, "subscription_refresh", r.body)
	var sub subscriptionBody
	r.json(t, &sub)
	if sub.State != "updating" {
		t.Errorf("state = %q", sub.State)
	}
	r = e.post("/api/v1/subscriptions/" + subID1 + "/refresh")
	if r.code != 409 || r.errCode(t) != "busy" {
		t.Fatalf("already updating: %d %s", r.code, r.body)
	}
	golden(t, "error_subscription_busy", r.body)
	e.eng.finishRefresh(subID1, "ok", pc.SubscriptionCounts{Servers: 1})
	if r := e.do("POST", "/api/v1/subscriptions/"+subID1+"/refresh", `{}`); r.code != 202 {
		t.Errorf("empty object body after the refresh ended: %d %s", r.code, r.body)
	}
	if r := e.post("/api/v1/subscriptions/ffffffffffffffff/refresh"); r.code != 404 || r.errCode(t) != "not_found" {
		t.Errorf("unknown id: %d %s", r.code, r.body)
	}
	if r := e.post("/api/v1/subscriptions/x/refresh"); r.code != 404 {
		t.Errorf("bad id: %d", r.code)
	}
	if r := e.do("POST", "/api/v1/subscriptions/"+subID2+"/refresh", `{"force":true}`); r.code != 400 {
		t.Errorf("body with a field: %d", r.code)
	}
	if r := e.get("/api/v1/subscriptions/" + subID2 + "/refresh"); r.code != 405 || r.hdr.Get("Allow") != "POST" {
		t.Errorf("GET refresh: %d allow=%q", r.code, r.hdr.Get("Allow"))
	}
	if r := e.post("/api/v1/subscriptions/" + subID2 + "/other"); r.code != 404 {
		t.Errorf("unknown suffix: %d", r.code)
	}
}

func TestDeleteSubscription(t *testing.T) {
	e := newEnv(t)
	fillSubscriptions(e)
	e.eng.setServers(fakeServer(1, false), subServer(2, subID1, true, false), subServer(3, subID1, false, false), subServer(4, subID2, false, false))
	e.eng.setState(pc.StateConnected)
	r := e.del("/api/v1/subscriptions/" + subID1) // its server is active while connected
	if r.code != 409 || r.errCode(t) != "busy" {
		t.Fatalf("active while connected: %d %s", r.code, r.body)
	}
	golden(t, "error_subscription_delete_busy", r.body)
	for _, st := range []pc.State{pc.StateConnecting, pc.StateDisconnecting} {
		e.eng.setState(st)
		if r := e.del("/api/v1/subscriptions/" + subID2); r.code != 409 || r.errCode(t) != "busy" {
			t.Errorf("%s: %d %s", st, r.code, r.body)
		}
	}
	e.eng.setState(pc.StateDisconnected)
	r = e.del("/api/v1/subscriptions/" + subID1)
	if r.code != 200 {
		t.Fatalf("disconnected: %d %s", r.code, r.body)
	}
	golden(t, "subscription_deleted", r.body)
	var list []serverBody
	e.get("/api/v1/servers").json(t, &list)
	if len(list) != 2 || list[0].ID != fakeServer(1, false).ID || list[1].SubscriptionID != subID2 {
		t.Errorf("servers after the delete: %+v", list)
	}
	if r := e.del("/api/v1/subscriptions/" + subID1); r.code != 404 || r.errCode(t) != "not_found" {
		t.Errorf("twice: %d %s", r.code, r.body)
	}
	if r := e.del("/api/v1/subscriptions/not-an-id"); r.code != 404 {
		t.Errorf("bad id: %d", r.code)
	}
	if r := e.do("DELETE", "/api/v1/subscriptions/"+subID2, `{}`); r.code != 400 {
		t.Errorf("DELETE with a body: %d", r.code)
	}
	if r := e.do("DELETE", "/api/v1/subscriptions", ``); r.code != 405 {
		t.Errorf("DELETE the collection: %d", r.code)
	}
}

func TestSubscriptionServersInTheServerAPI(t *testing.T) {
	e := newEnv(t)
	fillSubscriptions(e)
	e.eng.setServers(fakeServer(1, false), subServer(2, subID1, true, true), subServer(3, subID1, false, false))
	r := e.get("/api/v1/servers")
	golden(t, "servers_subscription", r.body)
	var list []serverBody
	r.json(t, &list)
	if list[0].SubscriptionID != "" || list[0].Stale || list[1].SubscriptionID != subID1 || !list[1].Stale {
		t.Errorf("subscriptionId and stale: %+v", list)
	}
	// Decision 49: a subscription's server cannot be removed on its own, not even while disconnected.
	r = e.del("/api/v1/servers/" + list[2].ID)
	if r.code != 409 || r.errCode(t) != "subscription_managed" {
		t.Fatalf("delete a subscription's server: %d %s", r.code, r.body)
	}
	golden(t, "error_server_subscription_managed", r.body)
	e.eng.setState(pc.StateConnected)
	if r := e.del("/api/v1/servers/" + list[1].ID); r.code != 409 || r.errCode(t) != "subscription_managed" {
		t.Errorf("the active subscription server while connected: %d %s", r.code, r.body)
	}
	// Activation is unchanged for every server, stale ones included.
	e.eng.setState(pc.StateDisconnected)
	if r := e.post("/api/v1/servers/" + list[2].ID + "/activate"); r.code != 200 {
		t.Errorf("activate a subscription's server: %d %s", r.code, r.body)
	}
	if r := e.post("/api/v1/servers/" + list[1].ID + "/activate"); r.code != 200 {
		t.Errorf("activate a stale server: %d %s", r.code, r.body)
	}
}

// A happ://crypt link is refused with its own code on all three inputs.
func TestEncryptedLinksEverywhere(t *testing.T) {
	e := newEnv(t)
	link := "happ://crypt2/" + subURLMarker
	r := e.do("POST", "/api/v1/servers", `{"input":"`+link+`"}`)
	if r.code != 422 || r.errCode(t) != "subscription_encrypted" {
		t.Fatalf("POST /servers: %d %s", r.code, r.body)
	}
	golden(t, "error_server_subscription_encrypted", r.body)
	r = e.do("POST", "/api/v1/servers/test", `{"input":"`+link+`"}`)
	var tb testServerBody
	r.json(t, &tb)
	if r.code != 200 || tb.OK || tb.Code != "subscription_encrypted" {
		t.Fatalf("POST /servers/test: %d %s", r.code, r.body)
	}
	golden(t, "server_test_subscription_encrypted", r.body)
	r = e.do("POST", "/api/v1/subscriptions", `{"url":"`+link+`"}`)
	if r.code != 422 || r.errCode(t) != "subscription_encrypted" {
		t.Fatalf("POST /subscriptions: %d %s", r.code, r.body)
	}
	for _, b := range [][]byte{r.body, tb.raw(t)} {
		if strings.Contains(string(b), subURLMarker) {
			t.Errorf("the link is echoed: %s", b)
		}
	}
	if list, _ := e.eng.Subscriptions(); len(list) != 0 {
		t.Errorf("an encrypted link was stored: %v", list)
	}
}

func (b testServerBody) raw(t *testing.T) []byte {
	t.Helper()
	data, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestSubscriptionEvent(t *testing.T) {
	e := newEnv(t)
	fillSubscriptions(e)
	s := e.openStream()
	s.until(t, "state")
	e.post("/api/v1/subscriptions/" + subID1 + "/refresh")
	ev := s.until(t, "subscription")
	golden(t, "subscription_event_updating", []byte(ev.Data))
	e.eng.finishRefresh(subID1, "ok", pc.SubscriptionCounts{Servers: 12, SkippedUnsupported: 2, SkippedInvalid: 1, SkippedDuplicate: 1, Truncated: 4, Ignored: 3})
	ev = s.until(t, "subscription")
	golden(t, "subscription_event_ok", []byte(ev.Data))
	e.post("/api/v1/subscriptions/" + subID1 + "/refresh")
	s.until(t, "subscription")
	e.eng.finishRefresh(subID1, "http_status", pc.SubscriptionCounts{})
	ev = s.until(t, "subscription")
	golden(t, "subscription_event_failed", []byte(ev.Data))
	var m map[string]any
	if err := json.Unmarshal([]byte(ev.Data), &m); err != nil {
		t.Fatal(err)
	}
	if len(m) != 4 {
		t.Errorf("event fields: %v", m)
	}
	if strings.Contains(ev.Data, "Provider") || strings.Contains(ev.Data, "example.com") {
		t.Errorf("the event names the subscription: %s", ev.Data)
	}
}

func TestSubscriptionEndpointsRequireTheAuthAndHost(t *testing.T) {
	e := newEnv(t)
	fillSubscriptions(e)
	n := 0
	for _, tg := range allPaths {
		if !strings.Contains(tg.path, "/subscriptions") {
			continue
		}
		n++
		r := e.do(tg.method, tg.path, "", "Authorization", "")
		if r.code != 401 || len(r.body) != 0 {
			t.Errorf("%s %s without a token: %d %q", tg.method, tg.path, r.code, r.body)
		}
		if r := e.do(tg.method, tg.path, "", "Authorization", "Bearer wrong"); r.code != 401 {
			t.Errorf("%s %s with a wrong token: %d", tg.method, tg.path, r.code)
		}
		req := e.request(tg.method, tg.path, nil)
		req.Host = "evil.example"
		if r = e.send(req); r.code != 403 {
			t.Errorf("%s %s with a foreign Host: %d", tg.method, tg.path, r.code)
		}
	}
	if n != 5 {
		t.Fatalf("allPaths lists %d subscription routes, want 5", n)
	}
	// An unknown subscription path without a token is 401 as well (no probing).
	if r := e.do("PATCH", "/api/v1/subscriptions/nope/x", "", "Authorization", ""); r.code != 401 {
		t.Errorf("unknown path without a token: %d", r.code)
	}
	if got := e.eng.called(); len(got) != 0 {
		t.Errorf("unauthenticated requests reached the engine: %v", got)
	}
}

// TestSubscriptionURLStaysOutOfResponsesEventsAndLog plants a marker in the
// URL of every request and in engine errors that echo it: no response, event
// or gateway log line may carry it, and the log shows {id} for the ids.
func TestSubscriptionURLStaysOutOfResponsesEventsAndLog(t *testing.T) {
	e := newEnv(t)
	fillSubscriptions(e)
	e.eng.setServers(subServer(1, subID1, false, false))
	stream := e.openStream()
	stream.until(t, "state")

	var bodies [][]byte
	keep := func(r result) { bodies = append(bodies, r.body) }
	add := func(extra string) result {
		return e.do("POST", "/api/v1/subscriptions", `{"url":"`+markedURL+`"`+extra+`}`)
	}
	created := add(`,"name":"n"`)
	keep(created)
	if created.code != 202 {
		t.Fatalf("add: %d %s", created.code, created.body)
	}
	var sub subscriptionBody
	created.json(t, &sub)
	keep(add("")) // duplicate
	keep(add(`,"extra":"` + subURLMarker + `"`))
	keep(add(`,"name":"` + strings.Repeat("n", 61) + `"`))
	keep(add(`,"autoUpdate":"` + subURLMarker + `"`))
	keep(e.do("POST", "/api/v1/subscriptions", `{"url":"`+markedURL+strings.Repeat("x", maxSubscriptionURL)+`"}`))
	keep(e.do("POST", "/api/v1/subscriptions", `{"url":"http://`+subURLMarker+`.example/"}`))
	keep(e.do("POST", "/api/v1/subscriptions", `{"url":"happ://crypt3/`+subURLMarker+`"}`))
	for _, err := range []error{
		fmt.Errorf("%w: cannot use %s", pc.ErrInvalidInput, markedURL),
		fmt.Errorf("%w: %s", pc.ErrDuplicate, markedURL),
		fmt.Errorf("fetch %q: dial tcp: refused", markedURL), // a *url.Error quotes the URL
		fmt.Errorf("%w %s", pc.ErrSubscriptionEncrypted, markedURL),
	} {
		e.eng.failSubCall("AddSubscription", err)
		keep(add(""))
	}
	e.eng.failSubCall("AddSubscription", nil)
	for _, m := range []string{"Subscriptions", "EditSubscription", "RefreshSubscription", "DeleteSubscription"} {
		e.eng.failSubCall(m, fmt.Errorf("store %s: broken", markedURL))
	}
	keep(e.get("/api/v1/subscriptions"))
	keep(e.do("PATCH", "/api/v1/subscriptions/"+sub.ID, `{"name":"x"}`))
	keep(e.post("/api/v1/subscriptions/" + sub.ID + "/refresh"))
	keep(e.del("/api/v1/subscriptions/" + sub.ID))
	for _, m := range []string{"Subscriptions", "EditSubscription", "RefreshSubscription", "DeleteSubscription"} {
		e.eng.failSubCall(m, nil)
	}
	keep(e.get("/api/v1/subscriptions"))
	keep(e.do("PATCH", "/api/v1/subscriptions/"+sub.ID, `{"name":"x","autoUpdate":false}`))
	e.eng.finishRefresh(sub.ID, "network", pc.SubscriptionCounts{})
	keep(e.post("/api/v1/subscriptions/" + sub.ID + "/refresh"))
	e.eng.finishRefresh(sub.ID, "ok", pc.SubscriptionCounts{Servers: 3})
	keep(e.del("/api/v1/servers/" + fakeServer(1, false).ID))
	keep(e.get("/api/v1/servers"))
	keep(e.get("/api/v1/state"))
	keep(e.del("/api/v1/subscriptions/" + sub.ID))

	for _, b := range bodies {
		if strings.Contains(string(b), subURLMarker) {
			t.Errorf("a response carries the URL marker: %s", b)
		}
	}
	// Every event so far, the subscription ones included.
	e.eng.publish(pc.Event{Kind: pc.EventState})
	stream.until(t, "state")
	drained := false
	for !drained {
		select {
		case ev := <-stream.events:
			if strings.Contains(ev.Data, subURLMarker) {
				t.Errorf("event %s carries the URL marker: %s", ev.Name, ev.Data)
			}
		default:
			drained = true
		}
	}
	if e.eng.subscr.lastURL != markedURL {
		t.Fatalf("the URL did not reach the engine unchanged: %q", e.eng.subscr.lastURL)
	}
	logs := e.log.String()
	if strings.Contains(logs, subURLMarker) || strings.Contains(logs, "sub.example.com") {
		t.Errorf("the log carries the URL:\n%s", logs)
	}
	for _, id := range []string{sub.ID, subID1, subID2} {
		if strings.Contains(logs, id) {
			t.Errorf("the log shows subscription id %s:\n%s", id, logs)
		}
	}
	for _, want := range []string{"path=/api/v1/subscriptions/{id}/refresh", "path=/api/v1/subscriptions/{id} ", "path=/api/v1/subscriptions "} {
		if !strings.Contains(logs, want) {
			t.Errorf("the request log lacks %q:\n%s", want, logs)
		}
	}
	// A failed request, an unknown suffix and a bad id are logged without the typed text either.
	e.do("DELETE", "/api/v1/subscriptions/"+subID1, "", "Authorization", "Bearer wrong")
	e.do("POST", "/api/v1/subscriptions/"+subID1+"/"+subURLMarker, "")
	e.do("PATCH", "/api/v1/subscriptions/"+subURLMarker, `{"name":"x"}`)
	if l := e.log.String(); strings.Contains(l, subID1) || strings.Contains(l, subURLMarker) {
		t.Errorf("the log shows typed path text:\n%s", l)
	}
}

func TestSubscriptionCallsDuringShutdown(t *testing.T) {
	e := newEnv(t)
	fillSubscriptions(e)
	e.eng.failSubCall("RefreshSubscription", errors.New("context canceled"))
	if r := e.post("/api/v1/subscriptions/" + subID1 + "/refresh"); r.code != 500 || r.errCode(t) != "internal" {
		t.Errorf("unexpected error: %d %s", r.code, r.body)
	}
	e.cancel()
	waitFor(t, "shutdown", func() bool { return e.srv.shuttingDown() })
	if r := e.get("/api/v1/subscriptions"); r.code != 503 || r.errCode(t) != "engine_unreachable" {
		t.Errorf("during shutdown: %d %s", r.code, r.body)
	}
}
