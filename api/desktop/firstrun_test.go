package desktop

// First-run regression tests (see "First-run regression tests" in API.md): the real `run --ui` code
// path from an empty machine, with only the engine replaced where it would need admin rights.

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nikoejento/obhod/internal/lib/checker/lists"
	"github.com/nikoejento/obhod/internal/lib/paths"
	"github.com/nikoejento/obhod/internal/pc"
)

// The whole first start from empty config and data directories: the default app.yaml and the starter lists
// appear, the engine is built from a config whose lists load with the real lists package (at least 100
// candidates, or the Sites page is empty), and a real pc.App (real checker, real lists, real store) can be
// built from that very config. The App is not run: that needs administrator rights.
func TestFirstRunEndToEnd(t *testing.T) {
	h, cfgFile := firstStart(t)
	var (
		got  pc.Config
		real *pc.App
	)
	h.cli.newEngine = func(c pc.Config, p paths.Paths, opts ...pc.Option) (engine, error) {
		got = c
		app, err := pc.New(c, p, opts...) // what the production newEngine does
		if err != nil {
			return nil, err
		}
		real = app
		return h.eng, nil
	}
	if _, err := os.Stat(h.p.Config); err == nil {
		t.Fatal("the config directory exists before the first start")
	}
	if code := h.run("run", "--ui", "--token-file", h.tokenArg); code != 0 {
		t.Fatalf("exit %d: %s", code, h.errOut.String())
	}
	if real == nil {
		t.Fatal("the engine was not built")
	}
	if _, err := os.Stat(cfgFile); err != nil {
		t.Fatalf("default app.yaml not created: %v", err)
	}
	for _, list := range [][]string{got.Checker.Lists.Candidates, got.Checker.Lists.Proxy, got.Checker.Lists.Block} {
		if len(list) == 0 {
			t.Fatalf("the default config does not reference the starter lists: %+v", got.Checker.Lists)
		}
		for _, f := range list {
			if !filepath.IsAbs(f) {
				t.Errorf("list path %q is not resolved against the config folder", f)
			}
			if fi, err := os.Stat(f); err != nil || fi.IsDir() {
				t.Errorf("listed file %q was not created: %v", f, err)
			}
		}
	}
	l, err := lists.Load(got.Checker.Lists)
	if err != nil {
		t.Fatalf("the engine's checker lists do not load: %v", err)
	}
	if len(l.Candidates) < 100 {
		t.Fatalf("%d candidates from the default lists, want >= 100", len(l.Candidates))
	}
	if len(l.Warnings) != 0 {
		t.Errorf("list warnings: %v", l.Warnings)
	}
	// Servers are managed from the app: nothing in a fresh install names one.
	if _, err := os.Stat(filepath.Join(h.p.Secrets, got.Secrets.Tunnel)); err == nil {
		t.Error("a tunnel file exists on a first start")
	}
}

// The subscription endpoints against a real pc.App on a first start (real store in an empty secrets folder).
// The App is not run, so its refresh loop never fetches: no network is touched. An empty store lists [] for
// both subscriptions and servers; a URL with a planted marker is stored and answered without ever showing the
// URL in a response, an engine event, the gateway log or the CLI's output; happ://crypt links are refused with
// subscription_encrypted on all three inputs.
func TestFirstRunSubscriptionsAgainstTheRealApp(t *testing.T) {
	h, _ := firstStart(t)
	var real *pc.App
	h.cli.newEngine = func(c pc.Config, p paths.Paths, opts ...pc.Option) (engine, error) {
		app, err := pc.New(c, p, opts...)
		real = app
		return h.eng, err
	}
	if code := h.run("run", "--ui", "--token-file", h.tokenArg); code != 0 || real == nil {
		t.Fatalf("exit %d: %s", code, h.errOut.String())
	}
	e := &env{t: t, log: &lockedBuffer{}}
	e.ctx, e.cancel = context.WithCancel(context.Background())
	logger := slog.New(slog.NewTextHandler(e.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.srv = newServer(real, testToken, "splitter test", logger, e.ctx, e.cancel)
	e.ts = httptest.NewUnstartedServer(e.srv)
	e.ts.Config = e.srv.httpServer()
	e.ts.Start()
	e.srv.setAddr(e.ts.Listener.Addr())
	t.Cleanup(func() { e.cancel(); e.ts.Close() })
	events, unsub := real.Subscribe()
	defer unsub()

	var bodies [][]byte
	keep := func(r result, code int, errcode string) result {
		t.Helper()
		bodies = append(bodies, r.body)
		if r.code != code || (errcode != "" && r.errCode(t) != errcode) {
			t.Fatalf("%d %s, want %d %s", r.code, r.body, code, errcode)
		}
		return r
	}
	for _, p := range []string{"/api/v1/subscriptions", "/api/v1/servers"} {
		if r := keep(e.get(p), 200, ""); strings.TrimSpace(string(r.body)) != "[]" {
			t.Fatalf("%s on an empty store: %s", p, r.body)
		}
	}
	golden(t, "subscriptions_empty", e.get("/api/v1/subscriptions").body)

	r := keep(e.do("POST", "/api/v1/subscriptions", `{"url":"`+markedURL+`"}`), 202, "")
	var sub subscriptionBody
	r.json(t, &sub)
	if sub.State != "updating" || !sub.AutoUpdate || sub.Host != "sub.example.com" || !serverIDShape(sub.ID) || sub.Usage != nil {
		t.Fatalf("created = %+v", sub)
	}
	keep(e.do("POST", "/api/v1/subscriptions", `{"url":"`+markedURL+`"}`), 409, "duplicate")
	keep(e.do("POST", "/api/v1/subscriptions", `{"url":"http://`+subURLMarker+`.example/"}`), 422, "invalid_input")
	keep(e.do("POST", "/api/v1/subscriptions", `{"url":"https://10.0.0.1/`+subURLMarker+`"}`), 422, "invalid_input")
	keep(e.do("POST", "/api/v1/subscriptions", `{"url":"happ://crypt3/`+subURLMarker+`"}`), 422, "subscription_encrypted")
	keep(e.do("POST", "/api/v1/servers", `{"input":"happ://crypt4/`+subURLMarker+`"}`), 422, "subscription_encrypted")
	r = keep(e.do("POST", "/api/v1/servers/test", `{"input":"happ://crypt/`+subURLMarker+`"}`), 200, "")
	var tb testServerBody
	r.json(t, &tb)
	if tb.OK || tb.Code != "subscription_encrypted" {
		t.Errorf("test of an encrypted link: %s", r.body)
	}
	// The first fetch is queued (the loop is not running), so a refresh is busy.
	keep(e.post("/api/v1/subscriptions/"+sub.ID+"/refresh"), 409, "busy")
	r = keep(e.do("PATCH", "/api/v1/subscriptions/"+sub.ID, `{"name":"Mine","autoUpdate":false}`), 200, "")
	r.json(t, &sub)
	if sub.Name != "Mine" || sub.AutoUpdate || !sub.NextUpdateAt.IsZero() {
		t.Errorf("edited = %+v", sub)
	}
	keep(e.do("PATCH", "/api/v1/subscriptions/ffffffffffffffff", `{"autoUpdate":true}`), 404, "not_found")
	r = keep(e.get("/api/v1/subscriptions"), 200, "")
	var list []map[string]any
	r.json(t, &list)
	if len(list) != 1 || len(list[0]) != 13 {
		t.Fatalf("list = %v", list)
	}
	keep(e.del("/api/v1/subscriptions/"+sub.ID), 200, "")
	keep(e.del("/api/v1/subscriptions/"+sub.ID), 404, "not_found")
	if r := keep(e.get("/api/v1/subscriptions"), 200, ""); strings.TrimSpace(string(r.body)) != "[]" {
		t.Fatalf("after the delete: %s", r.body)
	}

	for _, b := range bodies {
		if strings.Contains(string(b), subURLMarker) {
			t.Errorf("a response carries the URL marker: %s", b)
		}
	}
	seen := 0
	for drained := false; !drained; {
		select {
		case ev := <-events:
			if ev.Kind != pc.EventSubscription {
				continue
			}
			seen++
			name, payload := e.srv.eventPayload(ev)
			data, _ := json.Marshal(payload)
			if name != "subscription" || strings.Contains(string(data), subURLMarker) || strings.Contains(fmt.Sprintf("%+v", ev), subURLMarker) {
				t.Errorf("event %s: %s", name, data)
			}
		default:
			drained = true
		}
	}
	if seen == 0 {
		t.Error("the engine announced no subscription event")
	}
	if l := e.log.String(); strings.Contains(l, subURLMarker) || strings.Contains(l, sub.ID) {
		t.Errorf("the gateway log carries the URL or an id:\n%s", l)
	}
	if strings.Contains(h.errOut.String(), subURLMarker) {
		t.Errorf("the CLI output carries the URL:\n%s", h.errOut.String())
	}
}
