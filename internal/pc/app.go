package pc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/nikoejento/obhod/internal/lib/paths"
	"github.com/nikoejento/obhod/internal/lib/route"
	"github.com/nikoejento/obhod/internal/pc/autodesync"
	"github.com/nikoejento/obhod/internal/pc/desync"
	"github.com/nikoejento/obhod/internal/pc/lib/clashapi"
	"github.com/nikoejento/obhod/internal/pc/procman"
	"github.com/nikoejento/obhod/internal/pc/servers"
	"github.com/nikoejento/obhod/internal/pc/singbox"
	"github.com/nikoejento/obhod/internal/pc/sites"
	"github.com/nikoejento/obhod/internal/pc/status"
)

// Exit codes of the splitter command.
const (
	ExitOK      = 0
	ExitConfig  = 1 // config or usage error
	ExitManual  = 2 // needs admin rights or a manual setup step (the message says which)
	ExitRuntime = 3 // runtime failure
)

// exitError carries the exit code of a failed Run.
type exitError struct {
	code     int
	err      error
	commands []string // the manual setup commands of an exit-2 error (Classify: needs_setup)
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

func fail(code int, format string, a ...any) error {
	return &exitError{code: code, err: fmt.Errorf(format, a...)}
}

// Fail returns an error that ExitCode maps to code.
func Fail(code int, format string, a ...any) error { return fail(code, format, a...) }

// ExitCode maps the error of Run to the process exit code.
func ExitCode(err error) int {
	var ee *exitError
	switch {
	case err == nil:
		return ExitOK
	case errors.As(err, &ee):
		return ee.code
	case errors.Is(err, procman.ErrNeedsAdmin):
		return ExitManual
	}
	return ExitRuntime
}

// State is the connection state of the App.
type State string

// The connection states. In Disconnected the checker and the status server
// run; sing-box, the desync engine and the monitor do not.
const (
	StateDisconnected  State = "disconnected"
	StateConnecting    State = "connecting"
	StateConnected     State = "connected"
	StateDisconnecting State = "disconnecting"
)

const (
	nameSingBox = "sing-box"

	reloadDebounce  = 3 * time.Second
	singBoxMinGap   = 30 * time.Second // G14: a sing-box reload is a restart that drops connections
	startTimeout    = 45 * time.Second
	stepTimeout     = 15 * time.Second
	parentPoll      = 2 * time.Second
	recentChanges   = 20
	singBoxFileName = "sing-box.json"
	procLogTail     = 20 // lines of a failed process copied to the app log
	lookupTimeout   = 5 * time.Second
	defaultTUNName  = "splitter" // singbox's default interface name
)

// Option customizes New.
type Option func(*App)

// WithLogger sets the logger; the default discards everything.
func WithLogger(l *slog.Logger) Option { return func(a *App) { a.log = l } }

// WithUI makes the app start disconnected and wait for Connect.
func WithUI(ui bool) Option { return func(a *App) { a.ui = ui } }

// WithParentPID makes Run end cleanly when the process pid exits.
func WithParentPID(pid int) Option { return func(a *App) { a.parentPID = pid } }
func withDeps(d *deps) Option      { return func(a *App) { a.d = d } }
func withTunnelOutbounds(ob singbox.Outbounds) Option {
	return func(a *App) { a.outbounds, a.haveOutbounds = ob, true }
}

// App is the composition root: it owns the lifecycle of the checker, sing-box,
// the desync engine, the monitor and the status server.
type App struct {
	cfg       Config
	p         paths.Paths
	log       *slog.Logger
	d         *deps
	ui        bool
	parentPID int

	outbounds     singbox.Outbounds
	haveOutbounds bool

	// Server management (servers.go). store is opened on first use; pending
	// is the activation whose reload has not finished; kick asks the reload
	// loop to run at once.
	storeMu sync.Mutex
	store   *servers.Store
	pending *activation
	kick    chan struct{}
	// rejected maps a server id to the hash of settings a reload could not use
	// (a refresh skips them); guarded by mu, cleared by ActivateServer.
	rejected map[string]string

	// Subscriptions (subscriptions.go). subMu guards the schedule and the
	// queue; it is never held while waiting for op or for the network.
	subMu    sync.Mutex
	subSched map[string]*subSchedule
	subQueue []string
	subWake  chan struct{} // wakes the refresh loop

	// Per-site rules (sites.go). siteMu serializes rule changes with the call to the checker.
	siteMu sync.Mutex
	sites  *sites.Store

	// op serializes connect, disconnect and reload.
	op opLock

	// Desync choice and search (desyncauto.go). Under dsMu only mu may be taken (startSearch reads the state);
	// dsMu is never taken while mu or anything else is held, except op.
	auto          autodesync.Config // Config.DesyncAuto with the defaults filled
	dsMu          sync.Mutex
	dsStore       *autodesync.Store // opened on first use
	dsStoreFailed bool
	dsSearch      *searchRun
	dsTrial       *trialState
	dsLast        *DesyncSearch
	dsCool        time.Time // automatic searches wait until then
	dsFails       map[string][]time.Time

	mu         sync.Mutex
	runCtx     context.Context
	cancelRun  context.CancelFunc
	state      State
	secret     string
	table      route.Table // what the app runs on: raw with the desync results applied (effectiveTable)
	raw        route.Table // the checker's table as published
	dsStates   map[string]string
	recent     []status.Change
	uplinkName string
	engine     engineState
	lastSBRun  time.Time
	monitor    monitorRunner
	monCancel  context.CancelFunc
	monDone    chan struct{}
	dialClash  clashapi.Client
	binaries   binaries
	sbTunnel   bool             // the running sing-box config has a tunnel outbound (false: degraded, tunnel routes go direct)
	problems   []status.Problem // things that do not work while connected (problems.go); cleared on Connect and Disconnect

	release     func()        // releases the single-instance lock
	onFatal     func(error)   // ends Run with an error
	tunnelAddrs []netip.Addr  // resolved addresses of a host-name tunnel server
	clashWatch  *watchedClash // the monitor's Clash API client; reports outages

	// Control API state (control.go, events.go). mu guards the fields up to chkMu.
	ready       chan struct{}
	readyOnce   sync.Once
	events      hub
	ring        *LogRing
	lastErr     *OpError
	since       map[string]time.Time       // when each table entry got its current route
	history     map[string][]status.Change // route changes of this run per domain, at most maxHistory
	changeCount int                        // route changes seen so far (the "changed" of a check)
	networks    []NetworkInfo
	netID       string

	chkMu      sync.Mutex // guards the check watcher fields below
	chkActive  bool       // a check start was announced and its end was not
	chkSeen    bool       // the checker showed Running since then
	chkGrace   int
	chkDomains []string
	chkStart   int // changeCount when the check started
}

// opLock is a mutex whose Lock gives up when ctx ends, so a shutdown is not
// held up by a connect in progress.
type opLock struct{ ch chan struct{} }

func newOpLock() opLock { return opLock{ch: make(chan struct{}, 1)} }

// Lock takes the lock or returns ctx's error.
func (l opLock) Lock(ctx context.Context) error {
	select {
	case l.ch <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Unlock releases the lock.
func (l opLock) Unlock() { <-l.ch }

// task is a background goroutine that can be stopped and waited for.
type task struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// stop cancels the task and waits, bounded, for it to finish. A zero task is a no-op.
func (t task) stop() {
	if t.cancel == nil {
		return
	}
	t.cancel()
	select {
	case <-t.done:
	case <-time.After(stepTimeout):
	}
}

// engineState remembers what the desync engine runs with, to tell a change from a no-op.
type engineState struct {
	running bool
	name    string
	args    string // joined; a change restarts the engine
	files   map[string]string
	setup   string // nft commands the engine relies on (Linux); a change needs the rules re-checked
}

type binaries struct{ singBox, desync string }

// New builds the App and every child. Nothing is started and no file is
// changed. With real dependencies it reads the check lists and the decision store.
func New(cfg Config, p paths.Paths, opts ...Option) (*App, error) {
	a := &App{cfg: cfg, p: p, log: slog.New(slog.NewTextHandler(io.Discard, nil)), state: StateDisconnected, op: newOpLock(), ready: make(chan struct{}), kick: make(chan struct{}, 1), subWake: make(chan struct{}, 1)}
	for _, o := range opts {
		o(a)
	}
	if err := a.cfg.Validate(); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	a.auto = a.cfg.DesyncAuto.WithDefaults()
	if a.d == nil {
		d, err := realDeps(a.cfg, p)
		if err != nil {
			return nil, err
		}
		a.d = d
	}
	return a, nil
}

// State returns the current connection state.
func (a *App) State() State {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state
}

func (a *App) setState(s State) {
	a.mu.Lock()
	a.state = s
	a.mu.Unlock()
	a.log.Info("state", "state", string(s))
	a.publish(Event{Kind: EventState})
}

// Run starts the app and blocks until ctx is done or a fatal error happens,
// then shuts everything down in reverse order. In terminal mode it connects at
// once; with the ui option it waits for Connect.
func (a *App) Run(ctx context.Context) (err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer a.releaseInstance()

	// 1. Pre-flight.
	if err := a.preflight(ctx); err != nil {
		return err
	}
	secret, err := a.d.newSecret()
	if err != nil {
		return fail(ExitRuntime, "generate clash api secret: %v", err)
	}
	a.mu.Lock()
	a.runCtx, a.cancelRun, a.secret = ctx, cancel, secret
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.runCtx, a.cancelRun = nil, nil
		a.mu.Unlock()
	}()

	// 2. The checker, and its first table (the store or the defaults). The user's per-site rules go in
	// first, so the first table already has them.
	a.loadSiteRules()
	var wg sync.WaitGroup
	fatal := make(chan error, 4)
	run := func(name string, f func(context.Context) error) task {
		c, cancel := context.WithCancel(context.WithoutCancel(ctx))
		done := make(chan struct{})
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer close(done)
			if err := f(c); err != nil && !errors.Is(err, context.Canceled) {
				fatal <- fmt.Errorf("%s: %w", name, err)
			}
		}()
		return task{cancel: cancel, done: done}
	}
	a.mu.Lock()
	a.onFatal = func(e error) {
		select {
		case fatal <- e:
		default:
		}
	}
	a.mu.Unlock()
	checkerTask := run("checker", a.d.checker.Run)
	// Subscribe before the first Table() and before Connect: a table published
	// while sing-box starts (the stored decisions, once the network is
	// identified) is then waiting in the channel when the reload loop starts.
	// Subscribing first means Table() is at least as new as anything missed.
	tables, unsub := a.d.checker.Subscribe()
	defer unsub()
	a.setTable(a.d.checker.Table())

	var statusTask task
	shutdown := func() {
		a.log.Info("shutting down")
		statusTask.stop()
		dctx, dcancel := context.WithTimeout(context.WithoutCancel(ctx), 3*stepTimeout)
		defer dcancel()
		if derr := a.disconnect(dctx); derr != nil {
			err = errors.Join(err, derr)
		}
		checkerTask.stop()
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(stepTimeout):
			a.log.Warn("a background task did not stop in time")
		}
	}

	// The status port is bound before the tunnel comes up, so a port that is
	// already in use stops the start instead of tearing the tunnel down later.
	srv, serr := a.d.newStatus(a.cfg.Status, &statusSource{a: a}, a.liveClient())
	if serr == nil {
		if lerr := srv.Listen(); lerr != nil {
			serr = fmt.Errorf("%v (is another program using the port? change status.listen)", lerr)
		}
	}
	if serr != nil {
		err = fail(ExitConfig, "status: %v", serr)
		shutdown()
		return err
	}

	a.markReady()

	// Connected state: steps 3-5 of the startup order.
	if !a.ui {
		if cerr := a.Connect(ctx); cerr != nil {
			err = cerr
			shutdown()
			return err
		}
	}
	statusTask = run("status", srv.Run)

	// Background loops.
	reloadCtx, stopReload := context.WithCancel(context.WithoutCancel(ctx))
	wg.Add(1)
	go func() { defer wg.Done(); a.reloadLoop(reloadCtx, tables) }()
	defer stopReload()
	if a.parentPID > 0 {
		wg.Add(1)
		go func() { defer wg.Done(); a.watchParent(reloadCtx, cancel) }()
	}
	wg.Add(1)
	go func() { defer wg.Done(); a.logProcEvents(reloadCtx) }()
	wg.Add(1)
	go func() { defer wg.Done(); a.watch(reloadCtx) }()
	wg.Add(1)
	go func() { defer wg.Done(); a.subscriptionLoop(reloadCtx) }()

	select {
	case <-ctx.Done():
	case ferr := <-fatal:
		err = fail(ExitRuntime, "%v", ferr)
	}
	stopReload()
	shutdown()
	return err
}

func (a *App) preflight(ctx context.Context) error {
	ok, err := a.d.isAdmin()
	if err != nil {
		a.log.Warn("cannot determine admin rights", "err", err)
	} else if !ok {
		return fail(ExitManual, "administrator rights are required (TUN and packet interception): %s", elevationHint)
	}
	if err := a.d.ensure(a.p); err != nil {
		if !errors.Is(err, paths.ErrACL) {
			return fail(ExitRuntime, "create directories: %v", err)
		}
		a.log.Warn("could not restrict directory permissions", "err", err)
	}
	if a.d.lockInstance != nil {
		release, err := a.d.lockInstance(a.p.Run)
		if err != nil {
			return fail(ExitRuntime, "%v", err)
		}
		a.mu.Lock()
		a.release = release
		a.mu.Unlock()
	}
	if !a.haveOutbounds {
		ob, err := loadSecretsFor(a.cfg.Secrets, a.p, a.ui)
		if err != nil {
			return fail(ExitConfig, "%v", err)
		}
		if len(ob.Tunnel) == 0 {
			// UI mode, first run: no server in use yet. Start disconnected;
			// Connect then runs without a tunnel (degraded mode) until a server is activated.
			a.log.Info("no tunnel server file yet; starting disconnected")
		}
		a.outbounds, a.haveOutbounds = ob, true
	}
	if err := a.d.procs.CleanupStale(ctx, nameSingBox, string(desync.WinWS), string(desync.NFQWS)); err != nil {
		a.log.Warn("cleanup of stale processes", "err", err)
	}
	return nil
}

func (a *App) releaseInstance() {
	a.mu.Lock()
	release := a.release
	a.release = nil
	a.mu.Unlock()
	if release != nil {
		release()
	}
}

// setTable takes a table as the checker published it, applies the desync results to it and makes it the table
// the app runs on.
func (a *App) setTable(raw route.Table) {
	t, states := a.effectiveTable(raw)
	a.mu.Lock()
	a.raw, a.dsStates = raw, states
	var changes []status.Change
	now := a.d.clk.Now()
	if a.since == nil {
		a.since, a.history = map[string]time.Time{}, map[string][]status.Change{}
	}
	if a.table.NetworkID != "" || len(a.table.Entries) > 0 {
		for _, c := range route.Diff(a.table, t) {
			ch := status.Change{Domain: c.Domain, From: c.From, To: c.To, At: now}
			changes = append(changes, ch)
			a.recent = append(a.recent, ch)
			switch {
			case c.To == "": // removed
				delete(a.since, c.Domain)
				delete(a.history, c.Domain)
			case c.From == "": // added
				a.since[c.Domain] = now
			default:
				a.since[c.Domain] = now
				h := append(a.history[c.Domain], ch)
				if len(h) > maxHistory {
					h = append([]status.Change(nil), h[len(h)-maxHistory:]...)
				}
				a.history[c.Domain] = h
			}
		}
		if n := len(a.recent); n > recentChanges {
			a.recent = append([]status.Change(nil), a.recent[n-recentChanges:]...)
		}
		a.changeCount += len(changes)
	}
	for _, e := range t.Entries {
		if _, ok := a.since[e.Domain]; !ok {
			a.since[e.Domain] = now
		}
	}
	a.table = t
	a.mu.Unlock()
	if len(changes) > 0 {
		a.publish(Event{Kind: EventRoutes, Changes: changes})
	}
}

func (a *App) currentTable() route.Table {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.table
}

func (a *App) clashAddr() string {
	if a.cfg.SingBox.ClashAPI != "" {
		return a.cfg.SingBox.ClashAPI
	}
	return "127.0.0.1:9090"
}

// liveClient returns the Clash API client for the current run's secret.
func (a *App) liveClient() clashapi.Client {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.dialClash == nil {
		a.dialClash = a.d.newClash("http://"+a.clashAddr(), a.secret)
	}
	return a.dialClash
}

// Connect starts the desync engine, sing-box and the monitor. It is a no-op
// when already connected. On failure everything it started is stopped again.
func (a *App) Connect(ctx context.Context) error {
	a.mu.Lock()
	runCtx := a.runCtx
	a.mu.Unlock()
	if runCtx == nil {
		return errors.New("pc: Connect needs a running App")
	}
	// A connect started by the UI must not outlive Run: shutdown cancels it.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(runCtx, cancel)()
	if err := a.op.Lock(ctx); err != nil {
		return err
	}
	defer a.op.Unlock()
	if a.State() == StateConnected {
		return nil
	}
	a.setLastError(nil, false) // the connecting event that follows carries the cleared error
	a.clearProblems()
	a.setState(StateConnecting)
	if err := a.connectLocked(ctx); err != nil {
		if ctx.Err() == nil { // a connect cancelled by the caller or by shutdown is no error
			oe := Classify(err)
			a.log.Warn("connect failed", "code", oe.Code, "err", err) // the error text (it may name a missing program) stays in the log
			a.setLastError(oe, false)                                 // the disconnected event below carries it
		}
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*stepTimeout)
		defer cancel()
		_ = a.disconnectLocked(stopCtx)
		return err
	}
	a.setState(StateConnected)
	a.logUplink(ctx)
	_ = a.startSearch(searchAuto) // sites that already wait for a desync search; the table may be empty yet
	return nil
}

// Disconnect ends a running desync search, stops the monitor, sing-box and the
// desync engine, in that order, and keeps the checker running.
func (a *App) Disconnect(ctx context.Context) error {
	a.cancelSearch() // a search holds the op lock while it applies a preset: do not wait a whole step for it
	if err := a.op.Lock(ctx); err != nil {
		return err
	}
	defer a.op.Unlock()
	return a.disconnectLocked(ctx)
}

func (a *App) disconnect(ctx context.Context) error { return a.Disconnect(ctx) }

func (a *App) disconnectLocked(ctx context.Context) error {
	if a.State() == StateDisconnected {
		return nil
	}
	a.setState(StateDisconnecting)
	var errs []error
	a.endSearch(ctx) // the state above refuses new searches, so none is running once this returns
	a.dsMu.Lock()
	a.dsTrial = nil
	a.dsMu.Unlock()
	a.stopMonitor()
	for _, name := range []string{nameSingBox, string(desync.WinWS), string(desync.NFQWS)} {
		if err := a.d.procs.Stop(ctx, name); err != nil && !errors.Is(err, procman.ErrNotFound) {
			errs = append(errs, err)
		}
	}
	a.mu.Lock()
	a.engine = engineState{}
	a.pending = nil // a server activated while connected stays; the next connect uses it
	a.problems = nil
	a.mu.Unlock()
	a.setState(StateDisconnected)
	return errors.Join(errs...)
}

// connectLocked is steps 3-5 of the startup order: the desync engine first (it
// must be up before the TUN), then sing-box, then the monitor.
func (a *App) connectLocked(ctx context.Context) error {
	table := a.currentTable()
	bins, err := a.resolveBinaries()
	if err != nil {
		return fail(ExitConfig, "%w", err)
	}
	a.resolveTunnel(ctx)
	r, err := a.render(ctx, bins, table, true)
	if err != nil {
		return err
	}
	if r.planErr != nil {
		return r.planErr
	}

	// Desync engine.
	if r.plan.Path != "" {
		if err := a.checkNFT(ctx, r.plan); err != nil {
			return err
		}
		if err := a.writePlanFiles(r.plan); err != nil {
			return fail(ExitRuntime, "write desync files: %v", err)
		}
		sctx, cancel := context.WithTimeout(ctx, stepTimeout)
		err := a.d.procs.Start(sctx, a.engineSpec(r.plan))
		cancel()
		if err != nil {
			a.logProcOutput(string(r.plan.Engine))
			return a.startError("desync engine", err)
		}
		a.rememberEngine(r.plan)
		a.clearProblem(status.ProblemDesyncFailed)
	}

	// sing-box.
	cfgFile := filepath.Join(a.p.Run, singBoxFileName)
	if err := a.stageSingBox(ctx, bins, r.singBox, cfgFile); err != nil {
		return fail(ExitConfig, "%v", err)
	}
	sctx, cancel := context.WithTimeout(ctx, startTimeout)
	err = a.d.procs.Start(sctx, a.singBoxSpec(bins, cfgFile))
	cancel()
	if err != nil {
		a.logProcOutput(nameSingBox)
		return a.startError("sing-box", err)
	}
	a.mu.Lock()
	a.lastSBRun = a.d.clk.Now()
	a.sbTunnel = r.tunnel
	a.mu.Unlock()
	if !r.tunnel {
		a.log.Warn("no detour server in use: connected without a tunnel; routes that need it go direct")
	}

	a.startMonitor()
	return nil
}

func (a *App) startError(what string, err error) error {
	if errors.Is(err, procman.ErrNeedsAdmin) {
		return fail(ExitManual, "%s: %w: %s", what, err, elevationHint)
	}
	return fail(ExitRuntime, "start %s: %v", what, err)
}

// checkNFT, on Linux, refuses to start when the nftables table that feeds the
// engine is missing or stale, or when the routing exemption for the engine's
// fwmark (an `ip rule` that sends marked packets around the tunnel's policy
// routing) is missing. The app never applies firewall rules or routes; it
// prints the commands. Only the commands that are still needed are printed
// (a second `ip rule add` would create a duplicate); Teardown lists them all.
func (a *App) checkNFT(ctx context.Context, plan desync.Plan) error {
	if len(plan.Setup) == 0 {
		return nil
	}
	listing, ok, err := a.d.nftTable(ctx)
	if err != nil {
		return fail(ExitManual, "cannot check the nftables table (is nft installed?): %v", err)
	}
	var nftCmds, ipCmds []string // all nft commands; the ip rule commands still missing
	hasIP := false
	for _, c := range plan.Setup {
		if strings.HasPrefix(c, "ip ") {
			hasIP = true
		} else {
			nftCmds = append(nftCmds, c)
		}
	}
	var problems []string
	if ok {
		if missing := nftMissing(listing, plan.Setup); len(missing) > 0 {
			problems = append(problems, "the nftables table \"inet splitter\" was written for another plan (it lacks "+strings.Join(missing, ", ")+
				"; the uplink or the tunnel address changed)")
		}
	} else if len(nftCmds) > 0 {
		problems = append(problems, "the nftables table \"inet splitter\" does not exist")
	}
	if len(problems) == 0 {
		nftCmds = nil
	}
	if hasIP && a.d.ipRuleList != nil {
		rules, err := a.d.ipRuleList(ctx)
		switch {
		case errors.Is(err, errors.ErrUnsupported):
		case err != nil:
			return fail(ExitManual, "cannot check the ip rules (is ip installed?): %v", err)
		default:
			if ipCmds = ipRuleMissing(rules, plan.Setup); len(ipCmds) > 0 {
				problems = append(problems, "the ip rule that sends the engine's marked packets through the main table is missing "+
					"(without it the tunnel's policy routing, priority 9000 and above, takes them into the TUN and they never reach the uplink)")
			}
		}
	}
	if len(problems) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString(strings.Join(problems, "; "))
	b.WriteString(". Apply these commands as root")
	if len(nftCmds) > 0 && ok {
		b.WriteString(" (they replace the old rules)")
	}
	b.WriteString(", then start again:\n")
	for _, c := range append(nftCmds, ipCmds...) {
		b.WriteString("  " + c + "\n")
	}
	b.WriteString("Remove the rules later with:\n")
	for _, c := range plan.Teardown {
		b.WriteString("  " + c + "\n")
	}
	return &exitError{code: ExitManual, err: errors.New(strings.TrimRight(b.String(), "\n")),
		commands: append(append([]string(nil), nftCmds...), ipCmds...)}
}

func (a *App) startMonitor() {
	watch := &watchedClash{Client: a.liveClient(), log: a.log}
	m := a.d.newMonitor(a.cfg.Monitor, watch, routeByTag, a.d.clk, a.failureSink())
	mctx, cancel := context.WithCancel(context.WithoutCancel(a.runContext()))
	done := make(chan struct{})
	a.mu.Lock()
	a.monitor, a.monCancel, a.monDone, a.clashWatch = m, cancel, done, watch
	a.mu.Unlock()
	go func() {
		defer close(done)
		_ = m.Run(mctx)
	}()
}

func (a *App) stopMonitor() {
	a.mu.Lock()
	cancel, done := a.monCancel, a.monDone
	a.monCancel, a.monDone = nil, nil
	a.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	select {
	case <-done:
	case <-time.After(stepTimeout):
		a.log.Warn("monitor did not stop in time")
	}
	a.mu.Lock()
	a.monitor, a.clashWatch = nil, nil
	a.mu.Unlock()
}

func (a *App) runContext() context.Context {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.runCtx == nil {
		return context.Background()
	}
	return a.runCtx
}

// watchParent shuts the app down when the UI that started it is gone: an
// elevated process cannot join the UI's job object, so it follows by polling.
func (a *App) watchParent(ctx context.Context, stop context.CancelFunc) {
	tk := a.d.clk.NewTicker(parentPoll)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C():
			if !a.d.parentUp(ctx, a.parentPID) {
				a.log.Info("parent process is gone")
				a.mu.Lock()
				cancel := a.cancelRun
				a.mu.Unlock()
				if cancel != nil {
					cancel()
				}
				stop()
				return
			}
		}
	}
}

func (a *App) logProcEvents(ctx context.Context) {
	ev := a.d.procs.Events()
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-ev:
			if !ok {
				return
			}
			if e.Err != nil {
				a.log.Warn("process", "name", e.Name, "state", string(e.State), "err", e.Err)
			} else {
				a.log.Info("process", "name", e.Name, "state", string(e.State))
			}
			if e.State != procman.StateFailed {
				continue
			}
			a.logProcOutput(e.Name)
			if e.Name == nameSingBox {
				a.singBoxFailed(ctx, e.Err)
			} else {
				// procman gave up on the engine: forget it, so the next reload starts it again.
				a.mu.Lock()
				if a.engine.name == e.Name {
					a.engine = engineState{}
				}
				a.mu.Unlock()
				a.procFailed(e.Name, e.Err) // the user must know; the connection stays up
			}
		}
	}
}

// logProcOutput copies the last lines a process wrote to the app log: the
// reason of a crash is usually only there.
func (a *App) logProcOutput(name string) {
	lines := a.d.procs.Logs(name)
	if len(lines) == 0 {
		return
	}
	if len(lines) > procLogTail {
		lines = lines[len(lines)-procLogTail:]
	}
	a.log.Warn("process output", "name", name, "lines", ansiEscape.ReplaceAllString(strings.Join(lines, "\n"), ""))
}

// ansiEscape matches the colour codes sing-box writes even to a pipe.
var ansiEscape = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

// singBoxFailed reacts to procman giving up on sing-box while connected:
// without it the app would stay "connected" with no tunnel.
func (a *App) singBoxFailed(ctx context.Context, cause error) {
	if err := a.op.Lock(ctx); err != nil {
		return
	}
	defer a.op.Unlock()
	if a.State() != StateConnected {
		return // a connect in progress handles its own failure
	}
	for _, p := range a.d.procs.Status() {
		if p.Name == nameSingBox && (p.State == procman.StateRunning || p.State == procman.StateStarting) {
			return // a reload already brought it back
		}
	}
	a.singBoxLostLocked(ctx, cause)
}

// singBoxLostLocked disconnects after sing-box is gone for good, so the state
// and the status page tell the truth. In terminal mode nothing would ever
// reconnect, so Run ends with an error. a.op must be held.
func (a *App) singBoxLostLocked(ctx context.Context, cause error) {
	a.log.Error("sing-box is not running; disconnecting", "err", cause)
	a.setLastError(crashedError(), false) // the disconnected event below carries it
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*stepTimeout)
	defer cancel()
	if err := a.disconnectLocked(dctx); err != nil {
		a.log.Error("disconnect after the sing-box failure", "err", err)
	}
	// Set after the disconnect, which clears the list: the user sees why the connection ended.
	a.setProblem(status.Problem{Code: status.ProblemTunnelEngineFailed, Message: msgTunnelEngineFailed, Detail: a.problemDetail(nameSingBox, cause)})
	if a.ui {
		return
	}
	a.mu.Lock()
	fatal := a.onFatal
	a.mu.Unlock()
	if fatal != nil {
		fatal(fmt.Errorf("sing-box failed: %v", cause))
	}
}

// resolveTunnel looks up a host-name tunnel server before the TUN is up, so
// the desync engine can exclude its addresses. A failure is only a warning
// here: without desync domains nothing needs the addresses, and with them
// the desync plan refuses to build (errTunnelUnresolved). Once the TUN is up
// the system resolver would answer with FakeIP, so the lookup is not repeated
// until the next connect; a failed lookup keeps the previous addresses. The
// name is not logged (it comes from the secrets).
func (a *App) resolveTunnel(ctx context.Context) {
	host := tunnelHost(a.outbounds.Tunnel)
	if host == "" || a.d.lookupHost == nil {
		return
	}
	lctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	addrs, err := a.d.lookupHost(lctx, host)
	if err != nil || len(addrs) == 0 {
		a.log.Warn("could not resolve the tunnel server; the desync engine will not start until a connect resolves it")
		return
	}
	a.mu.Lock()
	a.tunnelAddrs = addrs
	a.mu.Unlock()
}

// tunnelStatus returns status.TunnelReady or status.TunnelNone. While connected it
// describes the running sing-box config (a server activated during the 30 s gap
// is not in it yet); otherwise whether a server is in use.
func (a *App) tunnelStatus() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.tunnelStatusLocked()
}

func (a *App) tunnelStatusLocked() string {
	have := len(a.outbounds.Tunnel) > 0
	if a.state == StateConnected {
		have = a.sbTunnel
	}
	if have {
		return status.TunnelReady
	}
	return status.TunnelNone
}

// resolveBinaries finds sing-box and, when needed, the desync engine.
func (a *App) resolveBinaries() (binaries, error) {
	a.mu.Lock()
	b := a.binaries
	a.mu.Unlock()
	if b.singBox == "" {
		sb, err := a.d.findBinary("sing-box", a.cfg.SingBox.Binary)
		if err != nil {
			return binaries{}, fmt.Errorf("%w: %v", errProgramMissing, err)
		}
		b.singBox = sb
	}
	if b.desync == "" {
		name := string(desync.DefaultEngine())
		if a.cfg.Desync.Engine != "" {
			name = string(a.cfg.Desync.Engine)
		}
		if name != "" {
			// The engine is only required when some domain needs it; a missing binary is
			// reported when a plan is built.
			if d, err := a.d.findBinary(name, a.cfg.Desync.Binary); err == nil {
				b.desync = d
			}
		}
	}
	a.mu.Lock()
	a.binaries = b
	a.mu.Unlock()
	return b, nil
}

// ownProcesses are the process names sing-box must route direct: ourselves and
// the binaries we start, plus anything the user listed.
func (a *App) ownProcesses(b binaries) []string {
	names := append([]string(nil), a.cfg.SingBox.OwnProcesses...)
	for _, p := range []string{a.d.exePath, b.singBox, b.desync} {
		if p != "" {
			names = append(names, filepath.Base(p))
		}
	}
	return names
}

func (a *App) singBoxSpec(b binaries, cfgFile string) procman.Spec {
	path, args := singbox.Command(singbox.Config{Binary: b.singBox}, cfgFile)
	live := a.liveClient()
	return procman.Spec{
		Name: nameSingBox,
		Path: path,
		Args: args,
		Dir:  a.p.Run,
		Ready: func(ctx context.Context) error {
			_, err := live.Version(ctx)
			return err
		},
	}
}

func (a *App) engineSpec(plan desync.Plan) procman.Spec {
	return procman.Spec{Name: string(plan.Engine), Path: plan.Path, Args: plan.Args, Dir: a.p.Run}
}

func (a *App) rememberEngine(plan desync.Plan) {
	files := make(map[string]string, len(plan.Files))
	for k, v := range plan.Files {
		files[k] = string(v)
	}
	a.mu.Lock()
	a.engine = engineState{running: true, name: string(plan.Engine), args: strings.Join(plan.Args, "\x00"), files: files, setup: strings.Join(plan.Setup, "\n")}
	a.mu.Unlock()
}

// writePlanFiles writes the engine's files (the hostlist) into the Run directory, owner-only.
func (a *App) writePlanFiles(plan desync.Plan) error {
	for name, data := range plan.Files {
		if !plainFileName(name) {
			return fmt.Errorf("unsafe file name %q in plan", name)
		}
		if err := writeAtomic(filepath.Join(a.p.Run, name), data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// writeAtomic writes data to a temporary file in the same directory and renames it over path.
func writeAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Chmod(name, perm); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}
