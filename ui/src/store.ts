// App state mirrored from the engine. The UI never invents connection states: everything here
// comes from backend calls and engine events (docs/UI.md section 4).
//
// `createStore(backend, deps)` is a factory so tests can run it against the fake backend or a
// mocked invoke layer; the app creates one store and provides it with `provideStore`.

import { inject, reactive, type App, type InjectionKey } from 'vue';
import { BackendError, type Activated, type Backend, type CheckEvent, type ConnState, type Desync, type DesyncEvent, type DesyncPreset, type EngineEvent, type EngineErrorBody, type EngineState, type NetworkSeen, type Route, type RouteInfo, type Problem, type Server, type ServerTest, type SiteAction, type SiteRule, type Snapshot, type Subscription, type SubscriptionAdd, type SubscriptionEdit, type SubscriptionEvent, type TestRequest, type Traffic } from './backend/types';
import { mergeChanges } from './lib/activityModel';
import { nextProgress, type DesyncProgress } from './lib/desyncModel';
import { errorInfo, lastErrorText, type ErrorInfo } from './lib/errors';
import { fill } from './lib/format';
import { serversCountText } from './lib/subscriptionModel';
import { createProblemHold, HIDE_DELAY_MS } from './lib/problems';
import { pages, routes as routeCopy } from '../design/copy';

export const SERIES_LEN = 30;
export const SERIES_ROUTES = ['direct', 'tunnel', 'desync', 'proxy'] as const;

export interface StoreState {
  loaded: boolean;
  /** The engine process is not running / not reachable. */
  engineDown: boolean;
  /** Why starting the engine failed (e.g. permission_denied after a cancelled UAC prompt). */
  startError: BackendError | null;
  state: ConnState;
  /** `state.error` from the engine; cleared by the engine on the next Start. */
  error: EngineErrorBody | null;
  checking: boolean;
  checkingDomains: string[] | null;
  snapshot: Snapshot | null;
  /** `snapshot.Problems`, cleaned and ordered; a gone problem stays for a short while so a restart does not flicker. */
  problems: Problem[];
  networks: NetworkSeen[];
  routes: RouteInfo[];
  servers: Server[];
  serversLoaded: boolean;
  /** `GET /subscriptions`, oldest first. The engine never sends the URL. */
  subscriptions: Subscription[];
  subscriptionsLoaded: boolean;
  /** The user's per-site rules (`GET /sites`). */
  sites: SiteRule[];
  /** `GET /desync`; null until read. */
  desync: Desync | null;
  /** The preset catalogue, in the engine's order (empty until read). */
  desyncPresets: DesyncPreset[];
  /** The first read of the choice and the catalogue worked. */
  desyncLoaded: boolean;
  /** Reading them failed (and the engine is up): the Settings tab offers a retry. */
  desyncFailed: boolean;
  /** Where a running search is (from `desync` events); null when none runs. */
  desyncProgress: DesyncProgress | null;
  traffic: { uploadTotal: number; downloadTotal: number; connections: number };
  series: Record<(typeof SERIES_ROUTES)[number], number[]>;
  quit: boolean;
}

export interface StoreDeps {
  /** Shows a confirmation toast. */
  toast: (text: string) => void;
  /** Milliseconds between state reads while a server switch is pending (default 2000). Tests use a small value. */
  pollMs?: number;
  /** Milliseconds a problem stays shown after the engine stops reporting it (default 1500). */
  problemHideMs?: number;
}

export function newState(): StoreState {
  return {
    loaded: false,
    engineDown: false,
    startError: null,
    state: 'disconnected',
    error: null,
    checking: false,
    checkingDomains: null,
    snapshot: null,
    problems: [],
    networks: [],
    routes: [],
    servers: [],
    serversLoaded: false,
    subscriptions: [],
    subscriptionsLoaded: false,
    sites: [],
    desync: null,
    desyncPresets: [],
    desyncLoaded: false,
    desyncFailed: false,
    desyncProgress: null,
    traffic: { uploadTotal: 0, downloadTotal: 0, connections: 0 },
    series: { direct: [], tunnel: [], desync: [], proxy: [] },
    quit: false,
  };
}

const routeWord = (r: string): string => routeCopy[r as Route]?.word ?? r;

export type Store = ReturnType<typeof createStore>;

export function createStore(backend: Backend, deps: StoreDeps) {
  const S = reactive<StoreState>(newState());
  const errorListeners = new Set<(info: ErrorInfo) => void>();
  let unlisten: (() => void) | null = null;
  let ticks = 0;
  /** Subscriptions the user started in this session (add, Refresh): their result gets a toast. Scheduled updates do not. */
  const watching = new Set<string>();
  const hold = createProblemHold((shown) => (S.problems = shown), deps.problemHideMs ?? HIDE_DELAY_MS);

  /** Called when a new error appears in `state.error` (after a failed Start, a crash, a failed switch). */
  function onNewError(fn: (info: ErrorInfo) => void): () => void {
    errorListeners.add(fn);
    return () => errorListeners.delete(fn);
  }

  function applyState(p: EngineState): void {
    const prevState = S.state;
    const prevCode = S.error?.code;
    const prevTunnel = S.snapshot?.Tunnel;
    S.state = p.state;
    S.error = p.error ?? null;
    S.checking = !!p.checking;
    S.snapshot = p.snapshot;
    hold.update(p.snapshot?.Problems ?? []);
    S.networks = p.networks ?? [];
    S.engineDown = false;
    S.loaded = true;
    if (S.error && (S.error.code !== prevCode || prevState !== S.state)) {
      const info = errorInfo(S.error, S.state);
      if (info) for (const fn of errorListeners) fn(info);
    }
    // The `degraded` flags of the table follow `Tunnel` (a server was added or the first one switched on): no `routes` event says so.
    if (S.loaded && prevTunnel !== p.snapshot?.Tunnel) void refreshRoutes();
    // There is no server event: a failed Start (tunnel_missing) or a switch may have changed the list.
    if (prevState !== S.state) {
      void refreshServers();
      void refreshDesync();
    }
  }

  function setEngineDown(): void {
    if (S.engineDown && S.loaded) return;
    S.engineDown = true;
    S.loaded = true;
    S.checking = false;
  }

  /** Reads everything once. False when the engine could not be reached. */
  async function refresh(): Promise<boolean> {
    try {
      const [st, routes, servers, sites, subs] = await Promise.all([
        backend.getState(),
        backend.getRoutes(),
        backend.listServers().catch(() => null),
        backend.listSites().catch(() => null),
        backend.listSubscriptions().catch(() => null),
      ]);
      S.routes = routes;
      void refreshDesync();
      if (sites) S.sites = sites;
      if (subs) {
        S.subscriptions = subs;
        S.subscriptionsLoaded = true;
      }
      if (servers) {
        S.servers = servers;
        S.serversLoaded = true;
      }
      applyState(st);
      return true;
    } catch (e) {
      if (e instanceof BackendError && e.code === 'engine_unreachable') setEngineDown();
      return false;
    }
  }

  /** Refetches the server list. Returns it, or null if the call failed. */
  async function refreshServers(): Promise<Server[] | null> {
    try {
      S.servers = await backend.listServers();
      S.serversLoaded = true;
      return S.servers;
    } catch (e) {
      if (e instanceof BackendError && e.code === 'engine_unreachable') setEngineDown();
      return null;
    }
  }

  /** Refetches the subscriptions. Returns them, or null if the call failed (an older engine answers 404: the list stays empty). */
  async function refreshSubscriptions(): Promise<Subscription[] | null> {
    try {
      S.subscriptions = await backend.listSubscriptions();
      S.subscriptionsLoaded = true;
      return S.subscriptions;
    } catch (e) {
      if (e instanceof BackendError && e.code === 'engine_unreachable') setEngineDown();
      return null;
    }
  }

  /** The toast for a finished update the user started: the server count, or the sentence of the error. */
  function announce(sub: Subscription): void {
    if (!watching.delete(sub.id)) return;
    if (sub.lastError) deps.toast(lastErrorText(sub.lastError));
    else deps.toast(fill(pages.settings.detour.sub.updatedToast, { name: sub.name, servers: serversCountText(sub.counts.servers) }));
  }

  /**
   * A `subscription` event carries only the id, the state and the result. Refetch the list; when the update ended also the
   * servers (and the tunnel: an active server may have changed or gone stale), then tell the user if they started it.
   */
  async function onSubscription(ev: SubscriptionEvent): Promise<void> {
    const known = S.subscriptions.find((x) => x.id === ev.id);
    if (known) known.state = ev.state;
    await refreshSubscriptions();
    if (ev.state !== 'idle') return;
    await refreshServers();
    if (ev.result === 'ok') await refreshTunnel();
    const sub = S.subscriptions.find((x) => x.id === ev.id);
    if (sub) announce(sub);
    else watching.delete(ev.id);
  }

  /** Refetches the rules and the table: a rule that only changes the source of a row sends no `routes` event. */
  async function refreshSites(): Promise<void> {
    const [sites, routes] = await Promise.all([backend.listSites().catch(() => null), backend.getRoutes().catch(() => null)]);
    if (sites) S.sites = sites;
    if (routes) S.routes = routes;
  }

  /** Reads the desync choice, and the catalogue until it is known. A failure only marks the tab for a retry. */
  async function refreshDesync(): Promise<boolean> {
    try {
      const [info, presets] = await Promise.all([backend.getDesync(), S.desyncPresets.length ? Promise.resolve(S.desyncPresets) : backend.getDesyncPresets()]);
      S.desync = info;
      S.desyncPresets = presets;
      if (!info.searching) S.desyncProgress = null;
      S.desyncLoaded = true;
      S.desyncFailed = false;
      return true;
    } catch (e) {
      if (e instanceof BackendError && e.code === 'engine_unreachable') setEngineDown();
      else if (!S.desyncLoaded) S.desyncFailed = true;
      return false;
    }
  }

  function onDesync(ev: DesyncEvent): void {
    S.desyncProgress = nextProgress(S.desyncProgress, ev);
    if (S.desync) S.desync.searching = ev.phase !== 'done';
    if (ev.phase === 'done') {
      // The result is in `GET /desync` (lastSearch) and in the table (`desync` states, moved sites).
      void refreshDesync();
      void refreshRoutes();
    }
  }

  async function refreshRoutes(): Promise<void> {
    try {
      S.routes = await backend.getRoutes();
    } catch {
      /* the next state event fixes it */
    }
  }

  function onTraffic(t: Traffic): void {
    S.traffic = { uploadTotal: t.uploadTotal, downloadTotal: t.downloadTotal, connections: t.connections };
    if (S.snapshot) {
      S.snapshot.Traffic = t.Traffic;
      S.snapshot.Savings = t.Savings;
    }
    for (const r of SERIES_ROUTES) {
      const s = S.series[r];
      s.push(t.delta?.[r] ?? 0);
      if (s.length > SERIES_LEN) s.shift();
    }
    if (++ticks % 3 === 0) void refreshRoutes();
  }

  function onCheck(c: CheckEvent): void {
    S.checking = c.running;
    S.checkingDomains = c.running ? c.domains : null;
    if (c.running) return;
    if (c.domains && c.domains.length === 1) {
      const d = c.domains[0]!;
      if (!c.changed) {
        const r = S.routes.find((x) => x.domain === d);
        deps.toast(`${d} checked: no change${r ? ` (still ${routeWord(r.route)})` : ''}.`);
      }
    } else {
      deps.toast(c.changed ? `Check finished: ${c.changed} site${c.changed > 1 ? 's' : ''} moved.` : 'Check finished: no changes.');
    }
  }

  function onEvent(ev: EngineEvent): void {
    switch (ev.kind) {
      case 'state':
        applyState(ev.data);
        break;
      case 'routes':
        // The table is refetched; the changes themselves join the recent list at once (a state event may follow later).
        if (S.snapshot && ev.data.changes?.length) S.snapshot.Recent = mergeChanges(S.snapshot.Recent ?? [], ev.data.changes);
        void refreshRoutes();
        break;
      case 'traffic':
        onTraffic(ev.data);
        break;
      case 'check':
        onCheck(ev.data);
        break;
      case 'desync':
        onDesync(ev.data);
        break;
      case 'subscription':
        void onSubscription(ev.data);
        break;
      case 'shutdown':
        // The last event before the engine closes the stream.
        if (!S.quit) setEngineDown();
        break;
      case 'stream-open':
        // The engine keeps no replay buffer: the first state event is the truth; the table is refetched.
        void refreshRoutes();
        void refreshDesync();
        void refreshSubscriptions();
        break;
      case 'stream-lost':
        // Find out whether the engine is gone; the Rust side keeps reconnecting by itself.
        void refresh();
        break;
    }
  }

  /** Subscribes to events, starts the engine and reads the first state. False if the engine did not start. */
  async function init(): Promise<boolean> {
    S.quit = false;
    unlisten?.();
    unlisten = await backend.onEvent(onEvent);
    try {
      await backend.engineStart();
    } catch (e) {
      S.startError = e instanceof BackendError ? e : new BackendError('internal', 'Something went wrong.');
      setEngineDown();
      return false;
    }
    S.startError = null;
    return refresh();
  }

  function dispose(): void {
    hold.stop();
    unlisten?.();
    unlisten = null;
  }

  // ---------- actions ----------

  function actionFailed(e: unknown): void {
    if (e instanceof BackendError) {
      if (e.code === 'engine_unreachable') {
        setEngineDown();
        return;
      }
      deps.toast(e.message || 'Something went wrong.');
      return;
    }
    deps.toast('Something went wrong.');
  }

  /** Stops the engine and starts a new one. `quiet` skips the confirmation toast. */
  async function restartEngine(quiet = false): Promise<boolean> {
    try {
      await backend.engineRestart();
      S.startError = null;
      if (!quiet) deps.toast('Engine restarted.');
      return refresh();
    } catch (e) {
      S.startError = e instanceof BackendError ? e : new BackendError('internal', 'Something went wrong.');
      setEngineDown();
      return false;
    }
  }

  /** Start / Stop. With the engine down (e.g. permission was refused), Start launches the engine first. */
  async function toggleConnection(): Promise<void> {
    if (S.quit) return;
    try {
      if (S.engineDown) {
        // Only a refused permission is retried from the button; other failures use "Restart engine".
        if (S.startError?.code !== 'permission_denied') return;
        if (!(await restartEngine(true))) return;
        await backend.connect();
        return;
      }
      if (S.state === 'connected') await backend.disconnect();
      else if (S.state === 'disconnected') await backend.connect();
    } catch (e) {
      actionFailed(e);
    }
  }

  async function checkNow(domains?: string[]): Promise<void> {
    if (S.engineDown) return;
    try {
      S.checking = true;
      S.checkingDomains = domains ?? null;
      await backend.checkNow(domains);
    } catch (e) {
      S.checking = false;
      actionFailed(e);
    }
  }

  async function guarded<T>(p: Promise<T>): Promise<T> {
    try {
      return await p;
    } catch (e) {
      if (e instanceof BackendError && e.code === 'engine_unreachable') setEngineDown();
      throw e;
    }
  }

  // Server calls throw the BackendError; the caller shows serverErrorText(e, ctx) where the user is looking.

  /** Adds a server (the engine never activates it). */
  async function addServer(input: string, name?: string): Promise<Server> {
    const s = await guarded(backend.addServer(input, name));
    await refreshServers();
    return s;
  }

  /** Makes a server the active one. `reloaded` is true while connected (the tunnel restarts once). */
  async function activateServer(id: string): Promise<Pick<Activated, 'reloaded'>> {
    const r = await guarded(backend.activateServer(id));
    await refreshServers();
    if (r.reloaded) void watchTunnel();
    else await refreshTunnel();
    return { reloaded: !!r.reloaded };
  }

  async function removeServer(id: string): Promise<void> {
    await guarded(backend.deleteServer(id));
    await refreshServers();
    await refreshTunnel();
  }

  /** Reads the state and the table again: `Tunnel` and the `degraded` flags change with the server list. */
  async function refreshTunnel(): Promise<void> {
    try {
      const [st, routes] = await Promise.all([backend.getState(), backend.getRoutes()]);
      S.routes = routes;
      applyState(st);
    } catch (e) {
      if (e instanceof BackendError && e.code === 'engine_unreachable') setEngineDown();
    }
  }

  /**
   * After a switch while connected the engine restarts sing-box (up to 30 s) and only then reports
   * `Tunnel: "ready"`. Reads the state now and every `pollMs` until it flips, the app stops, or about 45 s pass.
   */
  async function watchTunnel(): Promise<void> {
    const every = deps.pollMs ?? 2000;
    const deadline = Date.now() + 45000;
    for (;;) {
      await refreshTunnel();
      const switching = S.state === 'connecting' || S.state === 'connected';
      if (S.engineDown || !switching || S.error || S.snapshot?.Tunnel !== 'none' || Date.now() > deadline || S.quit) return;
      await new Promise((r) => setTimeout(r, every));
    }
  }

  // Subscription calls throw the BackendError; the caller shows subscriptionErrorText(e, ctx) where the user is looking.
  // The URL goes to the backend once and is not kept here.

  /** Adds a subscription. The first fetch runs in the engine; its result arrives as a `subscription` event. */
  async function addSubscription(url: string, opts?: SubscriptionAdd): Promise<Subscription> {
    const sub = await guarded(backend.addSubscription(url, opts));
    watching.add(sub.id);
    await refreshSubscriptions();
    // The result may have arrived before this answer was read.
    const now = S.subscriptions.find((x) => x.id === sub.id);
    if (now && now.state === 'idle') {
      await refreshServers();
      announce(now);
    }
    return sub;
  }

  async function editSubscription(id: string, edit: SubscriptionEdit): Promise<Subscription> {
    const sub = await guarded(backend.editSubscription(id, edit));
    await refreshSubscriptions();
    return sub;
  }

  /** Starts an update now. `busy` (it is already updating) refreshes the list so the button follows the truth. */
  async function refreshSubscription(id: string): Promise<void> {
    try {
      await guarded(backend.refreshSubscription(id));
    } catch (e) {
      if (e instanceof BackendError && (e.code === 'busy' || e.code === 'not_found')) await refreshSubscriptions();
      throw e;
    }
    watching.add(id);
    const sub = S.subscriptions.find((x) => x.id === id);
    if (sub) sub.state = 'updating';
    await refreshSubscriptions();
    // The result may have arrived before this answer was read.
    const now = S.subscriptions.find((x) => x.id === id);
    if (now && now.state === 'idle') {
      await refreshServers();
      announce(now);
    }
  }

  async function removeSubscription(id: string): Promise<void> {
    try {
      await guarded(backend.deleteSubscription(id));
    } catch (e) {
      if (e instanceof BackendError && e.code === 'not_found') await Promise.all([refreshSubscriptions(), refreshServers()]);
      throw e;
    }
    watching.delete(id);
    await Promise.all([refreshSubscriptions(), refreshServers()]);
    await refreshTunnel();
  }

  function testServer(req: TestRequest): Promise<ServerTest> {
    return guarded(backend.testServer(req));
  }

  // Site calls throw the BackendError; the dialog shows siteErrorText(e) where the user is looking.

  /** Adds or changes the rule of a site, then reads the rules and the table again. */
  async function setSite(domain: string, action: SiteAction): Promise<SiteRule> {
    const rule = await guarded(backend.setSite(domain, action));
    await refreshSites();
    return rule;
  }

  /** Removes the rule of a site (the app decides again). A rule that is already gone refreshes the lists, then throws `not_found`. */
  async function removeSite(domain: string): Promise<void> {
    try {
      await guarded(backend.deleteSite(domain));
    } catch (e) {
      if (e instanceof BackendError && e.code === 'not_found') await refreshSites();
      throw e;
    }
    await refreshSites();
  }

  // Desync calls throw the BackendError; the Settings tab shows desyncErrorText(e).

  /** Chooses `auto` or a catalogue id. The answer is the new state. */
  async function setDesync(preset: string): Promise<Desync> {
    const d = await guarded(backend.setDesync(preset));
    S.desync = d;
    S.desyncLoaded = true;
    S.desyncFailed = false;
    if (!d.searching) S.desyncProgress = null;
    void refreshRoutes();
    return d;
  }

  /** Starts a search now. Progress follows as `desync` events. */
  async function searchDesync(): Promise<void> {
    await guarded(backend.startDesyncSearch());
    if (S.desync) S.desync.searching = true;
  }

  /** Advanced settings: stop and start again so the engine picks up the change. */
  async function restartConnection(): Promise<boolean> {
    if (S.state !== 'connected') return false;
    await backend.disconnect();
    await waitFor((s) => s === 'disconnected', 5000);
    await backend.connect();
    return true;
  }

  function waitFor(pred: (s: ConnState) => boolean, ms: number): Promise<boolean> {
    return new Promise((resolve) => {
      const started = Date.now();
      const tick = (): void => {
        if (pred(S.state)) resolve(true);
        else if (Date.now() - started > ms) resolve(false);
        else setTimeout(tick, 50);
      };
      tick();
    });
  }

  async function quit(): Promise<void> {
    S.quit = true; // first, so the engine's final shutdown event is not shown as "engine not running"
    try {
      await backend.shutdown();
    } catch {
      /* quitting anyway */
    }
    dispose();
  }

  const routeCount = (r: Route): number => S.snapshot?.Routes?.[r] ?? 0;
  const routeTraffic = (r: Route): number => S.snapshot?.Traffic?.[r] ?? 0;
  const activeServer = (): Server | null => S.servers.find((s) => s.active) ?? null;

  return {
    S,
    backend,
    init,
    dispose,
    refresh,
    refreshServers,
    refreshSites,
    onNewError,
    toggleConnection,
    checkNow,
    restartEngine,
    restartConnection,
    addServer,
    activateServer,
    removeServer,
    refreshSubscriptions,
    addSubscription,
    editSubscription,
    refreshSubscription,
    removeSubscription,
    testServer,
    setSite,
    removeSite,
    refreshDesync,
    setDesync,
    searchDesync,
    quit,
    routeCount,
    routeTraffic,
    activeServer,
    // exposed for tests
    onEvent,
  };
}

const key: InjectionKey<Store> = Symbol('obhod-store');

export function provideStore(app: App, store: Store): void {
  app.provide(key, store);
}

export function useStore(): Store {
  const s = inject(key);
  if (!s) throw new Error('store not provided');
  return s;
}
