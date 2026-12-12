// DEV AND TEST ONLY. An in-memory stand-in for the Tauri backend, so `npm run dev` in a plain
// browser and vitest work without Rust or an engine. It follows the real contract
// (api/desktop/API.md): payload shapes, error codes, 202 vs 200 semantics, server rules.
//
// It is only reachable through `import.meta.env.DEV` in src/backend/index.ts and is not part of a
// production build (checked after `npm run build`). All data is fake: documentation addresses and
// example.com. Pasted server text is checked and thrown away; it is never stored or echoed.

import {
  BackendError,
  type Ack, type Activated, type Backend, type Change, type ConnState, type Desync, type DesyncPreset, type DesyncSearch, type DesyncSiteState, type DesyncStarted, type DevControls, type DevFlag, type EngineErrorBody,
  type EngineEvent, type Problem, type EngineState, type LogName, type Logs, type ProcessInfo, type Route, type RouteInfo, type Scenario, type Server,
  type ServerTest, type SiteAction, type SiteRule, type Snapshot, type SubOutcome, type Subscription, type SubscriptionAdd, type SubscriptionCounts, type SubscriptionEdit,
  type TestRequest, type TunnelState, type Version,
} from '../backend/types';

export interface FakeOptions {
  /** Multiplies every simulated delay. 0 = as fast as the event loop allows (tests). */
  speed?: number;
  /** Emit a traffic event every 2 s while connected. Off in tests. */
  traffic?: boolean;
  scenario?: Scenario;
}

/** The catalogue ids and names of the engine (internal/pc/desync/presets.go); the descriptions here are placeholders. */
const FAKE_PRESETS: DesyncPreset[] = [
  ['alt2-multisplit', 'ALT2 (multisplit)'], ['alt3-hostfakesplit', 'ALT3 (host fake split)'], ['alt-fakedsplit', 'ALT (fake and fake split)'],
  ['general-multisplit', 'General (multisplit)'], ['alt4-fake-multisplit', 'ALT4 (fake and multisplit)'], ['alt5-multidisorder', 'ALT5 (disorder)'],
  ['alt6-multisplit-681', 'ALT6 (multisplit, long decoy)'], ['alt7-multisplit-sniext', 'ALT7 (multisplit at SNI)'], ['alt8-fake-badseq', 'ALT8 (fake, shifted sequence)'],
  ['alt9-hostfakesplit-ozon', 'ALT9 (host fake split, ozon.ru)'], ['alt10-fake-ts', 'ALT10 (fake, stale timestamp)'], ['alt11-fake-multisplit', 'ALT11 (fake and multisplit)'],
  ['alt12-fake-multisplit-google', 'ALT12 (fake and multisplit, Google variant)'], ['exp-fake-multisplit', 'EXP (experimental)'], ['faketls-auto', 'Fake TLS auto (disorder)'],
  ['faketls-auto-alt-fakedsplit', 'Fake TLS auto ALT (fake split)'], ['faketls-auto-alt2-multisplit', 'Fake TLS auto ALT2 (multisplit)'],
  ['faketls-auto-alt3-multisplit-ts', 'Fake TLS auto ALT3 (multisplit, timestamp)'], ['simple-fake', 'Simple fake'], ['simple-fake-alt', 'Simple fake ALT (shifted sequence)'],
  ['simple-fake-alt2', 'Simple fake ALT2 (stale timestamp)'],
].map(([id, name]) => ({ id: id!, name: name!, description: `Engine description of ${name}.` }));
const DEFAULT_PRESET = 'alt2-multisplit';

const ZERO_TIME = '0001-01-01T00:00:00Z';
/** A sample of the Details box for the dev-only "engine unreachable" scenario. */
const FAKE_START_DETAILS = [
  'stage: the engine exited before it was ready',
  'exit code: 1',
  'engine: splitter.exe (found)',
  'engine output:',
  'splitter: config: open …/app.yaml: Access is denied.',
  'exit code: 1',
].join('\n');

/** Samples of `Problems[].Detail` as the engine sanitizes it (file names only, no addresses). */
const FAKE_DESYNC_DETAIL = ['Exit: gave up after 5 restarts: exit status 87', 'Output:', 'windivert: error opening filter: The parameter is incorrect.'].join('\n');
const FAKE_TUNNEL_DETAIL = ['Exit: exit status 1', 'Output:', 'FATAL start service: initialize outbound[0]: <host> lookup failed'].join('\n');

const NEEDS_SETUP: EngineErrorBody = {
  error: 'One-time setup is needed on this computer.',
  code: 'needs_setup',
  commands: ['nft add table inet splitter', 'ip rule add fwmark 0x40000000/0x40000000 lookup main priority 8999'],
};

const DOMAINS: Array<[string, Route]> = [
  ['news.example', 'direct'], ['mail.example', 'direct'], ['shop.example', 'direct'], ['maps.example', 'direct'], ['docs.example', 'direct'],
  ['video.example', 'desync'], ['music.example', 'desync'], ['chat.example', 'desync'],
  ['social.example', 'tunnel'], ['wiki.example', 'tunnel'], ['photos.example', 'tunnel'],
];
const EXTRA_DOMAINS: Array<[string, Route]> = [['ads.example', 'block'], ['tracker.example', 'block'], ['office.example', 'proxy']];

const SCHEMES: Record<string, string> = { vless: 'vless', vmess: 'vmess', trojan: 'trojan', ss: 'shadowsocks', hy2: 'hysteria2', hysteria2: 'hysteria2', tuic: 'tuic' };
const MAX_INPUT = 32 * 1024;
const MAX_SITE_RULES = 500;
const SITE_ACTIONS: readonly string[] = ['direct', 'desync', 'tunnel', 'block'];

/** The engine's `route.Normalize` plus the leading `*.` / `.` it accepts; null when it would answer 422. */
function normalizeSite(raw: string): string | null {
  const d = raw.trim().toLowerCase().replace(/\.$/, '').replace(/^\*?\./, '');
  if (!d || /[*:/?#\s]/.test(d) || d.includes('://')) return null;
  if (/^\d{1,3}(\.\d{1,3}){3}$/.test(d)) return null;
  const labels = d.split('.');
  for (const l of labels) {
    if (!l || l.length > 63 || l.startsWith('-') || l.endsWith('-') || !/^[\p{L}\p{N}_-]+$/u.test(l)) return null;
  }
  // The real engine stores non-ASCII names as punycode; the fake keeps them as typed.
  return d.length > 253 ? null : d;
}
const SITE_INVALID = 'That is not a plain site name. Enter only the name, for example example.com.';
const MAX_SERVERS = 20;
const MAX_SUBSCRIPTIONS = 5;
const MAX_SUB_SERVERS = 100;
const MAX_URL = 2048;
const SUB_INVALID = "Use the subscription's https:// address, without a user name or password.";
const SUB_MANAGED = 'This server comes from a subscription. Remove the subscription instead.';
const zeroCounts = (): SubscriptionCounts => ({ servers: 0, skippedUnsupported: 0, skippedInvalid: 0, skippedDuplicate: 0, truncated: 0, ignored: 0 });
const isEncryptedLink = (text: string): boolean => /^happ:\/\/crypt/i.test(text.trim());

/** One fake subscription. `key` only tells duplicates apart (host and path); the pasted URL itself is thrown away. */
interface FakeSub {
  sub: Subscription;
  key: string;
  /** The user typed the name, so the provider's title never replaces it. */
  named: boolean;
  /** How many servers a successful update lists (before the limit of 100). */
  target: number;
}

interface Parsed { protocol: string; host: string; port: number; key: string; name: string }
class InputError extends Error {
  constructor(readonly code: 'invalid_input' | 'unsupported_protocol', message: string) {
    super(message);
  }
}

/** Shape check only (scheme, host, port); the real engine does much more. Sentences are fixed and never quote the input. */
function parseInput(raw: string): Parsed {
  const text = raw.trim();
  if (text.startsWith('{')) {
    let o: unknown;
    try {
      o = JSON.parse(text);
    } catch {
      throw new InputError('invalid_input', 'The JSON is not valid.');
    }
    const r = o as { type?: string; server?: string; server_port?: number; tag?: string };
    if (!r || typeof r !== 'object' || typeof r.type !== 'string') throw new InputError('invalid_input', 'The JSON has no type.');
    if (!(r.type in SCHEMES) && r.type !== 'shadowsocks' && r.type !== 'hysteria2') throw new InputError('unsupported_protocol', 'This protocol is not supported.');
    if (!r.server) throw new InputError('invalid_input', 'The JSON has no server address.');
    if (!r.server_port) throw new InputError('invalid_input', 'The JSON has no port.');
    return { protocol: SCHEMES[r.type] ?? r.type, host: r.server, port: r.server_port, key: `${r.type}|${r.server}|${r.server_port}`, name: '' };
  }
  const m = /^([a-z0-9]+):\/\/(.*)$/i.exec(text);
  if (!m) throw new InputError('invalid_input', 'This is not a server link.');
  const scheme = m[1]!.toLowerCase();
  if (!(scheme in SCHEMES)) throw new InputError('unsupported_protocol', 'This protocol is not supported.');
  if (/[?&]type=(xhttp|splithttp|kcp|quic)\b/i.test(text)) throw new InputError('unsupported_protocol', 'This transport is not supported.');
  const hashAt = m[2]!.indexOf('#');
  const body = hashAt >= 0 ? m[2]!.slice(0, hashAt) : m[2]!;
  const fragment = hashAt >= 0 ? decodeURIComponent(m[2]!.slice(hashAt + 1)) : '';
  const hostPart = body.split('?')[0]!.split('/')[0]!;
  const at = hostPart.lastIndexOf('@');
  if (at < 0) throw new InputError('invalid_input', 'The link has no user or key.');
  const hp = /^(\[[^\]]+\]|[^:]+):(\d+)$/.exec(hostPart.slice(at + 1));
  if (!hp) throw new InputError('invalid_input', 'The link has no port.');
  const port = Number(hp[2]);
  if (port < 1 || port > 65535) throw new InputError('invalid_input', 'The port is not valid.');
  return { protocol: SCHEMES[scheme]!, host: hp[1]!.replace(/^\[|\]$/g, ''), port, key: `${scheme}|${hostPart}`, name: fragment.slice(0, 60) };
}

function idFrom(n: number): string {
  return n.toString(16).padStart(16, '0');
}

export function createFakeBackend(opts: FakeOptions = {}): Backend {
  const speed = opts.speed ?? 1;
  const trafficOn = opts.traffic ?? speed > 0;
  let scenario: Scenario = opts.scenario ?? 'normal';
  const flags: Record<DevFlag, boolean> = { warnings: false, extras: false, learning: false, unidentified: false, reloadFails: false, desyncFailed: false, tunnelFailed: false, staleActive: false };
  let subs: FakeSub[] = [];
  let subSeq = 1;
  let subOutcome: SubOutcome = 'ok';
  /** Updates waiting for `releaseHeld`. */
  const held = new Set<string>();

  let state: ConnState = 'disconnected';
  let error: EngineErrorBody | null = null;
  let checking = false;
  let engineRunning = scenario !== 'engine-unreachable';
  let network = 'Home Wi-Fi (Example ISP)';
  let networks = [
    { label: 'Office network', since: new Date(Date.now() - 3 * 3600000).toISOString() },
    { label: network, since: new Date(Date.now() - 40 * 60000).toISOString() },
  ];
  let routes: RouteInfo[] = [];
  /** What the running sing-box config has (engine: `snapshot.Tunnel` while connected). Set when a connect starts and when a server switch is done. */
  let runningTunnel: TunnelState = 'ready';
  let servers: Server[] = [];
  let sites: SiteRule[] = [];
  let desync: Desync = { mode: 'preset', preset: DEFAULT_PRESET, searching: false, lastSearch: null };
  /** Per-site `desync` states, kept while the mode is `auto`; a missing entry is `pending`. */
  const siteStates = new Map<string, DesyncSiteState>();
  let searchRun = 0;
  /** What a ruled row was before the rule (null: the rule added the row). Restored when the rule is deleted. */
  const before = new Map<string, Pick<RouteInfo, 'route' | 'source' | 'since'> | null>();
  let recent: Change[] = [];
  let seq = 1;
  let sent = { direct: 0, tunnel: 0, desync: 0, proxy: 0 } as Record<string, number>;
  let lastCheck = new Date().toISOString();
  const handlers = new Set<(e: EngineEvent) => void>();
  const timers = new Set<ReturnType<typeof setTimeout>>();
  let ticker: ReturnType<typeof setInterval> | null = null;
  const stamp = (min: number): string => new Date(Date.now() - min * 60000).toISOString().slice(11, 19);
  /** Plausible log lines that follow the scenario. No host names, addresses or secrets. */
  function logLines(name: LogName): string[] {
    const crashed = error?.code === 'crashed';
    switch (name) {
      case 'splitter':
        return [
          `${stamp(9)} info  app: control API ready (fake)`,
          `${stamp(8)} info  checker: network identified`,
          `${stamp(8)} info  checker: first pass finished, ${routes.length} sites`,
          ...(state === 'connected' || crashed ? [`${stamp(6)} info  pc: connected`] : []),
          ...(crashed ? [`${stamp(1)} error pc: sing-box exited unexpectedly`] : []),
          ...(error?.code === 'needs_setup' ? [`${stamp(1)} error pc: nft table inet splitter is missing`] : []),
          ...(error?.code === 'tunnel_missing' ? [`${stamp(1)} error pc: no active detour server`] : []),
        ];
      case 'sing-box':
        return state === 'connected' || crashed
          ? [`${stamp(6)} info  sing-box: started (fake)`, ...(runningTunnel === 'ready' ? [`${stamp(6)} info  outbound/tunnel: ready`] : [`${stamp(6)} info  no detour server: Blocked sites go direct`]), ...(crashed ? [`${stamp(1)} fatal sing-box: stopped (fake)`] : [])]
          : [];
      default:
        return state === 'connected' || crashed ? [`${stamp(6)} info  desync: started (fake)`, `${stamp(6)} info  desync: 3 profiles loaded`] : [];
    }
  }

  function later(fn: () => void, ms: number): void {
    const t = setTimeout(() => {
      timers.delete(t);
      fn();
    }, ms * speed);
    timers.add(t);
  }

  const ago = (min: number): string => new Date(Date.now() - min * 60000).toISOString();

  /** A site that moved before: `since` is when it got its path, `history` how it got there. */
  const MOVED: Record<string, { minutesAgo: number; from: Route; source?: string }> = {
    'video.example': { minutesAgo: 2 * 24 * 60, from: 'direct' },
    'social.example': { minutesAgo: 190, from: 'direct' },
    'music.example': { minutesAgo: 45, from: 'direct' },
    'wiki.example': { minutesAgo: 8, from: 'desync' },
    // Not checked on this network yet: the engine's safe default.
    'chat.example': { minutesAgo: 3, from: 'direct', source: 'default' },
  };

  /** Puts a rule into the table. Returns the change when the route moved (or the row is new). */
  function applyRule(rule: SiteRule, record: boolean): Change | null {
    const at = new Date().toISOString();
    const row = routes.find((r) => r.domain === rule.domain);
    if (!row) {
      before.set(rule.domain, null);
      routes.push({ domain: rule.domain, route: rule.action, source: 'user', since: at, lastCheck: lastCheck, history: [] });
      return record ? { Domain: rule.domain, From: '', To: rule.action, At: at } : null;
    }
    if (!before.has(rule.domain)) before.set(rule.domain, { route: row.route, source: row.source, since: row.since });
    const from = row.route;
    row.source = 'user';
    if (from === rule.action) return null;
    row.route = rule.action;
    row.since = at;
    const ch: Change = { Domain: rule.domain, From: from, To: rule.action, At: at };
    if (record) row.history.push(ch);
    return record ? ch : null;
  }

  function seed(): void {
    const list = [...DOMAINS, ...(flags.extras ? EXTRA_DOMAINS : [])];
    routes = flags.learning
      ? []
      : list.map(([domain, route], i) => {
          const m = MOVED[domain];
          const at = m ? ago(m.minutesAgo) : ago(60 * 24 * (1 + (i % 4)));
          const history: Change[] = m ? [{ Domain: domain, From: m.from, To: route, At: at }] : [];
          const source = m?.source ?? (route === 'block' || route === 'proxy' ? 'static' : 'checked');
          return { domain, route, source, since: at, lastCheck: ago(5), history };
        });
    recent = routes
      .flatMap((r) => r.history)
      .filter((c) => Date.now() - Date.parse(c.At) < 24 * 60 * 60000)
      .sort((a, b) => Date.parse(a.At) - Date.parse(b.At));
    before.clear();
    for (const rule of sites) applyRule(rule, false);
    if (scenario === 'no-server') servers = [];
    else if (!servers.length) {
      servers = [
        { id: idFrom(1), name: 'Server 1', protocol: 'vless', engine: 'singbox', host: '192.0.2.10', port: 443, active: true, addedAt: new Date().toISOString() },
        { id: idFrom(2), name: 'Backup', protocol: 'trojan', engine: 'singbox', host: '198.51.100.7', port: 8443, active: false, addedAt: new Date().toISOString() },
      ];
      seq = 3;
    }
  }
  seed();

  /** Engine contract (decisions 34 to 36): connected, it describes the running config; otherwise whether a server is in use. */
  function tunnelNow(): TunnelState {
    return state === 'disconnected' ? (activeServer() ? 'ready' : 'none') : runningTunnel;
  }

  function emit(e: EngineEvent): void {
    for (const h of [...handlers]) h(e);
  }

  function processes(): ProcessInfo[] {
    const up = state === 'connected';
    const crashed = error?.code === 'crashed';
    return [
      { Name: 'splitter', State: 'running', Restarts: 0 },
      { Name: 'sing-box', State: up ? 'running' : crashed ? 'failed' : 'stopped', Restarts: crashed ? 3 : 0 },
      { Name: 'desync', State: up ? 'running' : 'stopped', Restarts: 0 },
    ];
  }

  /** Engine behaviour (decision 44): problems exist only while connected and clear on disconnect; the flags keep "the program fails" until a restart. */
  function problems(): Problem[] {
    if (state !== 'connected') return [];
    const out: Problem[] = [];
    if (flags.desyncFailed) out.push({ Code: 'desync_failed', Message: 'The desync program could not start. Picky sites may not open.', Detail: FAKE_DESYNC_DETAIL });
    if (flags.tunnelFailed) out.push({ Code: 'tunnel_engine_failed', Message: 'The tunnel program stopped working. Blocked sites may not open.', Detail: FAKE_TUNNEL_DETAIL });
    return out;
  }

  function snapshot(): Snapshot {
    const counts: Partial<Record<Route, number>> = {};
    for (const r of routes) counts[r.route] = (counts[r.route] ?? 0) + 1;
    const total = Object.values(sent).reduce((a, b) => a + b, 0);
    return {
      Version: 'splitter fake',
      State: state,
      Network: flags.learning || flags.unidentified ? 'unknown network' : network,
      LastCheck: flags.learning || flags.unidentified ? ZERO_TIME : lastCheck,
      NextCheck: flags.learning || flags.unidentified ? ZERO_TIME : new Date(Date.now() + 12 * 60000).toISOString(),
      Routes: counts,
      Traffic: { ...sent },
      Savings: total > 0 ? (sent.direct! + sent.desync!) / total : 0,
      Processes: processes(),
      Warnings: flags.warnings ? ['IPv6 is not available on this network', 'The detour server is slower than usual'] : [],
      Recent: recent.slice(-20),
      Tunnel: tunnelNow(),
      Problems: problems(),
    };
  }

  function stateBody(): EngineState {
    return { state, error, checking, snapshot: snapshot(), networks };
  }

  const desyncSites = (): RouteInfo[] => routes.filter((r) => r.route === 'desync');

  /** A search that tries the first three presets and keeps the third. Cancelled by any new choice (`searchRun`). */
  function runSearch(): void {
    const run = ++searchRun;
    const total = 6;
    const names = FAKE_PRESETS.slice(0, 3);
    const sitesNow = desyncSites().length;
    desync = { ...desync, searching: true };
    emit({ kind: 'desync', data: { phase: 'searching', total } });
    const tried: DesyncSearch['tried'] = [];
    names.forEach((p, i) => {
      later(() => {
        if (run !== searchRun) return;
        emit({ kind: 'desync', data: { phase: 'trying', index: i + 1, total, preset: p.id } });
        tried.push({ preset: p.id, fixed: i === names.length - 1 ? sitesNow : 0, total: sitesNow });
      }, 800 * (i + 1));
    });
    later(() => {
      if (run !== searchRun) return;
      const chosen = names[names.length - 1]!.id;
      desync = { ...desync, searching: false, preset: chosen, lastSearch: { at: new Date().toISOString(), tried, chosen, outcome: 'chosen' } };
      for (const r of desyncSites()) siteStates.set(r.domain, 'verified');
      emit({ kind: 'desync', data: { phase: 'done', outcome: 'chosen', chosen, fixed: sitesNow, of: sitesNow } });
    }, 800 * (names.length + 1));
  }

  function emitState(): void {
    emit({ kind: 'state', data: stateBody() });
  }

  function gone(): never {
    throw new BackendError('engine_unreachable', 'The engine is not running.');
  }
  function live(): void {
    if (!engineRunning || scenario === 'engine-unreachable') gone();
  }

  function startTraffic(): void {
    if (!trafficOn || ticker) return;
    ticker = setInterval(() => {
      if (state !== 'connected') return;
      const delta = { direct: 40000 + Math.floor(Math.random() * 90000), tunnel: 8000 + Math.floor(Math.random() * 30000), desync: 20000 + Math.floor(Math.random() * 50000), proxy: 0 };
      for (const k of Object.keys(delta)) sent[k] = (sent[k] ?? 0) + delta[k as keyof typeof delta];
      const total = Object.values(sent).reduce((a, b) => a + b, 0);
      emit({
        kind: 'traffic',
        data: { uploadTotal: total / 8, downloadTotal: total, connections: 14, delta, Traffic: { ...sent }, Savings: (sent.direct! + sent.desync!) / total, At: new Date().toISOString() },
      });
    }, 2000);
  }
  function stopTraffic(): void {
    if (ticker) clearInterval(ticker);
    ticker = null;
  }

  function fail(e: EngineErrorBody): void {
    state = 'disconnected';
    error = e;
    stopTraffic();
    emitState();
  }

  const activeServer = (): Server | undefined => servers.find((s) => s.active);
  const busyNow = (): boolean => state === 'connecting' || state === 'disconnecting';

  function reset(): void {
    for (const t of timers) clearTimeout(t);
    timers.clear();
    stopTraffic();
    state = 'disconnected';
    error = null;
    checking = false;
    sent = { direct: 0, tunnel: 0, desync: 0, proxy: 0 };
    recent = [];
    servers = [];
    subs = [];
    held.clear();
    sites = [];
    seed();
  }

  const dev: DevControls = {
    scenario: () => scenario,
    setScenario(s) {
      const wasDown = scenario === 'engine-unreachable';
      scenario = s;
      engineRunning = s !== 'engine-unreachable';
      if (s === 'no-server') {
        servers = [];
        subs = [];
        held.clear();
      } else if (!servers.length) seed();
      if (s === 'engine-unreachable') {
        for (const t of timers) clearTimeout(t);
        timers.clear();
        stopTraffic();
        state = 'disconnected';
        emit({ kind: 'stream-lost', data: {} });
      } else if (wasDown) {
        emit({ kind: 'stream-open', data: {} });
        emitState();
      }
    },
    setFlag(key, value) {
      flags[key] = value;
      if (key === 'extras' || key === 'learning') {
        seed();
        emitState();
        emit({ kind: 'routes', data: { changes: [] } });
      }
      if (key === 'warnings' || key === 'unidentified' || key === 'desyncFailed' || key === 'tunnelFailed') emitState();
    },
    flags: () => ({ ...flags }),
    subOutcome: () => subOutcome,
    setSubOutcome(o) {
      subOutcome = o;
    },
    releaseHeld() {
      for (const id of [...held]) {
        held.delete(id);
        finishUpdate(id);
      }
    },
    addSampleSubscription(count: number): string {
      const fs = newSub('sub' + subSeq + '.example.com', '/sample', count);
      subs.push(fs);
      syncServers(fs, false);
      completeOk(fs);
      emitSub(fs, '');
      emit({ kind: 'subscription', data: { id: fs.sub.id, state: 'idle', result: 'ok', counts: { ...fs.sub.counts } } });
      return fs.sub.id;
    },
  };

  // ---------- subscriptions ----------

  const PROTOCOLS = ['vless', 'trojan', 'vmess', 'shadowsocks'];
  const ago0 = (): string => new Date().toISOString();

  function newSub(host: string, path: string, target: number): FakeSub {
    const n = subSeq++;
    const now = ago0();
    return {
      key: host + path,
      named: false,
      target,
      sub: {
        id: idFrom(0xa0 + n),
        name: `Subscription ${n}`,
        host,
        addedAt: now,
        state: 'idle',
        autoUpdate: true,
        intervalHours: 24,
        lastAttemptAt: ZERO_TIME,
        lastSuccessAt: ZERO_TIME,
        nextUpdateAt: ZERO_TIME,
        lastError: '',
        usage: null,
        counts: zeroCounts(),
      },
    };
  }

  const subById = (id: string): FakeSub | undefined => subs.find((x) => x.sub.id === id);
  const subServers = (id: string): Server[] => servers.filter((x) => x.subscriptionId === id);

  /** Engine rule (decision 50): the first refresh after a stale server stopped being active removes it; an active one the provider dropped is kept as stale. */
  function syncServers(fs: FakeSub, applyStale: boolean): void {
    const id = fs.sub.id;
    servers = servers.filter((x) => !(x.subscriptionId === id && x.stale && !x.active));
    if (applyStale) for (const x of subServers(id)) if (x.active) x.stale = true;
    const keep = subServers(id).length;
    const want = Math.min(fs.target, MAX_SUB_SERVERS);
    const base = subServers(id).filter((x) => !x.stale).length;
    for (let i = base; i < want; i++) {
      const n = keep + (i - base) + 1;
      const block = ['192.0.2', '198.51.100', '203.0.113'][(Number.parseInt(id, 16) + i) % 3]!;
      servers.push({
        id: idFrom(seq++),
        name: `Node ${n}`,
        protocol: PROTOCOLS[i % PROTOCOLS.length]!,
        engine: 'singbox',
        host: `${block}.${(i % 250) + 1}`,
        port: 10000 + (Number.parseInt(id, 16) % 50) * 100 + i,
        active: false,
        addedAt: ago0(),
        subscriptionId: id,
        stale: false,
      });
    }
    if (fs.target > MAX_SUB_SERVERS) fs.sub.counts.truncated = fs.target - MAX_SUB_SERVERS;
  }

  /** A successful update's bookkeeping (counts, usage, times). */
  function completeOk(fs: FakeSub): void {
    const now = ago0();
    const shown = Math.min(fs.target, MAX_SUB_SERVERS);
    fs.sub.lastAttemptAt = now;
    fs.sub.lastSuccessAt = now;
    fs.sub.lastError = '';
    fs.sub.nextUpdateAt = fs.sub.autoUpdate ? new Date(Date.now() + fs.sub.intervalHours * 3600000).toISOString() : ZERO_TIME;
    fs.sub.usage = { upload: 2_300_000_000, download: 12_400_000_000, total: 107_374_182_400, expire: new Date(Date.now() + 45 * 86400000).toISOString() };
    fs.sub.counts = {
      servers: shown,
      skippedUnsupported: shown > 3 ? 2 : 0,
      skippedInvalid: 0,
      skippedDuplicate: shown > 3 ? 1 : 0,
      truncated: Math.max(0, fs.target - MAX_SUB_SERVERS),
      ignored: 3,
    };
  }

  function emitSub(fs: FakeSub, result: string): void {
    emit({ kind: 'subscription', data: { id: fs.sub.id, state: fs.sub.state, result, counts: fs.sub.state === 'updating' ? zeroCounts() : { ...fs.sub.counts } } });
  }

  function finishUpdate(id: string): void {
    const fs = subById(id);
    if (!fs || fs.sub.state !== 'updating') return;
    const outcome = subOutcome === 'hold' ? 'ok' : subOutcome;
    fs.sub.state = 'idle';
    if (outcome === 'ok') {
      syncServers(fs, flags.staleActive);
      completeOk(fs);
      emitSub(fs, 'ok');
      return;
    }
    // A failed update changes nothing but the attempt time and the error (the servers are kept).
    fs.sub.lastAttemptAt = ago0();
    fs.sub.lastError = outcome === 'unknown' ? 'brand_new_code' : outcome;
    fs.sub.nextUpdateAt = fs.sub.autoUpdate ? new Date(Date.now() + 3600000).toISOString() : ZERO_TIME;
    emitSub(fs, fs.sub.lastError);
  }

  function startUpdate(fs: FakeSub): void {
    fs.sub.state = 'updating';
    emitSub(fs, '');
    if (subOutcome === 'hold') {
      held.add(fs.sub.id);
      return;
    }
    later(() => finishUpdate(fs.sub.id), 900);
  }

  const copySub = (fs: FakeSub): Subscription => structuredClone(fs.sub);

  const backend: Backend = {
    dev,
    async uiVersion() {
      return 'dev';
    },
    async engineStart() {
      if (scenario === 'engine-unreachable') {
        throw new BackendError('engine_unreachable', 'The engine stopped before it was ready.', undefined, FAKE_START_DETAILS);
      }
      engineRunning = true;
      emit({ kind: 'stream-open', data: {} });
      emitState();
    },
    async engineRestart() {
      reset();
      // A restart starts both programs again: the simulated failures are gone.
      flags.desyncFailed = false;
      flags.tunnelFailed = false;
      scenario = 'normal';
      engineRunning = true;
      seed();
      emit({ kind: 'stream-open', data: {} });
      emitState();
    },
    async getState() {
      live();
      return stateBody();
    },
    async getRoutes() {
      live();
      const none = tunnelNow() === 'none';
      const auto = desync.mode === 'auto';
      return routes.map((r) => {
        const row: RouteInfo = { ...r, degraded: none && r.route === 'tunnel' };
        if (auto && (r.route === 'desync' || siteStates.get(r.domain) === 'failed')) row.desync = siteStates.get(r.domain) ?? 'pending';
        return row;
      });
    },
    async getProcesses(): Promise<ProcessInfo[]> {
      live();
      return snapshot().Processes;
    },
    async getLogs(name: LogName): Promise<Logs> {
      live();
      return { name, lines: logLines(name) };
    },
    async getVersion(): Promise<Version> {
      live();
      return { splitter: 'splitter fake', singBox: 'sing-box 1.0.0 (fake)', desync: flags.learning ? '' : 'zapret2 1.0 (fake)', api: 'v1' };
    },
    async connect(): Promise<Ack> {
      live();
      if (state === 'disconnecting') throw new BackendError('busy', 'The engine is busy.');
      if (state !== 'disconnected') return { ok: true, state };
      error = null;
      runningTunnel = activeServer() ? 'ready' : 'none';
      state = 'connecting';
      emitState();
      later(() => {
        if (state !== 'connecting') return;
        if (scenario === 'permission-denied') return fail({ error: 'Permission was not given.', code: 'permission_denied' });
        if (scenario === 'needs-setup') return fail(NEEDS_SETUP);
        // No server at all is not an error since decision 34: the app connects in degraded mode. Only a server that cannot be used fails.
        if (scenario === 'tunnel-missing') return fail({ error: 'The detour server is not set up or cannot be reached.', code: 'tunnel_missing' });
        state = 'connected';
        emitState();
        startTraffic();
        // Searches start by themselves (never inside connect) in automatic mode when a desync site waits.
        if (desync.mode === 'auto' && !desync.searching && desyncSites().some((r) => (siteStates.get(r.domain) ?? 'pending') === 'pending')) later(runSearch, 500);
        if (scenario === 'crash') {
          later(() => {
            if (state === 'connected') fail({ error: 'The connection stopped unexpectedly.', code: 'crashed' });
          }, 3000);
        }
      }, 1500);
      return { ok: true, state: 'connecting' };
    },
    async disconnect(): Promise<Ack> {
      live();
      if (state === 'disconnected' || state === 'disconnecting') return { ok: true, state };
      state = 'disconnecting';
      stopTraffic();
      emitState();
      later(() => {
        state = 'disconnected';
        emitState();
      }, 800);
      return { ok: true, state: 'disconnecting' };
    },
    async checkNow(domains?: string[]): Promise<Ack> {
      live();
      if (domains?.length && !domains.some((d) => routes.some((r) => r.domain === d))) {
        throw new BackendError('unknown_domain', 'None of these sites is known yet.');
      }
      checking = true;
      emit({ kind: 'check', data: { running: true, domains: domains ?? null, changed: 0 } });
      emitState();
      later(() => {
        const movable = routes.filter((r) => r.source !== 'user' && (r.route === 'direct' || r.route === 'desync'));
        const pick = movable.length && !domains ? movable[0]! : undefined;
        const changes: Change[] = [];
        if (pick) {
          const to: Route = pick.route === 'direct' ? 'desync' : 'direct';
          const at = new Date().toISOString();
          const ch = { Domain: pick.domain, From: pick.route, To: to, At: at };
          pick.history.push(ch);
          pick.route = to;
          pick.since = at;
          changes.push(ch);
          recent.push(ch);
        }
        lastCheck = new Date().toISOString();
        checking = false;
        if (changes.length) emit({ kind: 'routes', data: { changes } });
        emit({ kind: 'check', data: { running: false, domains: domains ?? null, changed: changes.length } });
        emitState();
      }, 2000);
      return { ok: true, checking: true };
    },
    async shutdown() {
      reset();
      engineRunning = false;
      emit({ kind: 'shutdown', data: {} });
    },
    async listServers() {
      live();
      return servers.map((s) => ({ ...s }));
    },
    async addServer(input: string, name?: string): Promise<Server> {
      live();
      if (!input.trim()) throw new BackendError('bad_request', 'The request needs an input.');
      if (input.length > MAX_INPUT) throw new BackendError('too_large', 'The link or JSON is too large.');
      if (name !== undefined && name !== '' && (name.length > 60 || /[\u0000-\u001f]/.test(name))) throw new BackendError('bad_request', 'The name must be 1 to 60 characters.');
      if (isEncryptedLink(input)) throw new BackendError('subscription_encrypted', 'This is an encrypted Happ link. Ask your provider for the plain subscription URL.');
      if (busyNow()) throw new BackendError('busy', 'The engine is busy connecting or disconnecting, or the server is in use. Try again in a moment.');
      let p: Parsed;
      try {
        p = parseInput(input);
      } catch (e) {
        if (e instanceof InputError) throw new BackendError(e.code, e.message);
        throw e;
      }
      if (servers.filter((x) => !x.subscriptionId).length >= MAX_SERVERS) throw new BackendError('limit_reached', 'The list is full.');
      if (servers.some((s) => `${s.protocol}|${s.host}|${s.port}` === `${p.protocol}|${p.host}|${p.port}`)) throw new BackendError('duplicate', 'This server is already in the list.');
      const s: Server = {
        id: idFrom(seq++),
        name: name || p.name || `Server ${servers.filter((x) => !x.subscriptionId).length + 1}`,
        protocol: p.protocol,
        engine: 'singbox',
        host: p.host,
        port: p.port,
        active: false,
        addedAt: new Date().toISOString(),
        subscriptionId: '',
        stale: false,
      };
      servers.push(s);
      return { ...s };
    },
    async activateServer(id: string): Promise<Activated> {
      live();
      const s = servers.find((x) => x.id === id);
      if (!s) throw new BackendError('not_found', 'Not found.');
      if (busyNow()) throw new BackendError('busy', 'The engine is busy connecting or disconnecting, or the server is in use. Try again in a moment.');
      if (s.active) return { ok: true, active: id, reloaded: false };
      if (state !== 'connected') {
        for (const x of servers) x.active = x.id === id;
        return { ok: true, active: id, reloaded: false };
      }
      error = null;
      state = 'connecting';
      emitState();
      later(() => {
        if (flags.reloadFails) {
          // The old server stays; the error is the failed switch while the state stays connected.
          state = 'connected';
          error = { error: 'The new server could not be used. The previous server is still in place.', code: 'connect_failed' };
        } else {
          for (const x of servers) x.active = x.id === id;
          runningTunnel = 'ready';
          state = 'connected';
        }
        emitState();
      }, 1200);
      return { ok: true, active: id, reloaded: true };
    },
    async deleteServer(id: string): Promise<Ack> {
      live();
      const s = servers.find((x) => x.id === id);
      if (!s) throw new BackendError('not_found', 'Not found.');
      if (s.subscriptionId) throw new BackendError('subscription_managed', SUB_MANAGED);
      if (busyNow() || (s.active && state === 'connected')) throw new BackendError('busy', 'The engine is busy connecting or disconnecting, or the server is in use. Try again in a moment.');
      servers = servers.filter((x) => x.id !== id);
      return { ok: true };
    },
    async testServer(req: TestRequest): Promise<ServerTest> {
      live();
      if ((req.id === undefined) === (req.input === undefined)) throw new BackendError('bad_request', 'Send either an id or an input.');
      if (req.id !== undefined) {
        const s = servers.find((x) => x.id === req.id);
        if (!s) throw new BackendError('not_found', 'Not found.');
        return { ok: true, protocol: s.protocol, code: '' };
      }
      if (req.input.length > MAX_INPUT) throw new BackendError('too_large', 'The link or JSON is too large.');
      if (isEncryptedLink(req.input)) return { ok: false, protocol: '', code: 'subscription_encrypted' };
      try {
        const p = parseInput(req.input);
        return { ok: true, protocol: p.protocol, code: '' };
      } catch (e) {
        if (e instanceof InputError) return { ok: false, protocol: '', code: e.code };
        throw e;
      }
    },
    async listSubscriptions(): Promise<Subscription[]> {
      live();
      return subs.map(copySub);
    },
    async addSubscription(url: string, opts: SubscriptionAdd = {}): Promise<Subscription> {
      live();
      const text = url.trim();
      if (!text) throw new BackendError('bad_request', 'The engine did not accept this subscription request.');
      if (isEncryptedLink(text)) throw new BackendError('subscription_encrypted', 'This is an encrypted Happ link. Ask your provider for the plain subscription URL.');
      if (text.length > MAX_URL) throw new BackendError('invalid_input', 'The subscription URL is too long.');
      let u: URL;
      try {
        u = new URL(text);
      } catch {
        throw new BackendError('invalid_input', SUB_INVALID);
      }
      if (u.protocol !== 'https:' || u.username || u.password || !u.hostname) throw new BackendError('invalid_input', SUB_INVALID);
      const name = opts.name?.trim() ?? '';
      if (name && (name.length > 60 || /[\u0000-\u001f]/.test(name))) throw new BackendError('bad_request', 'The engine did not accept this subscription request.');
      const key = u.hostname.toLowerCase() + u.pathname + u.search;
      if (subs.some((x) => x.key === key)) throw new BackendError('duplicate', 'This subscription is already in the list.');
      if (subs.length >= MAX_SUBSCRIPTIONS) throw new BackendError('limit_reached', 'You can add up to 5 subscriptions. Remove one first.');
      const fs = newSub(u.hostname.toLowerCase(), u.pathname + u.search, 5);
      if (name) {
        fs.sub.name = name;
        fs.named = true;
      }
      fs.sub.autoUpdate = opts.autoUpdate ?? true;
      fs.sub.nextUpdateAt = fs.sub.autoUpdate ? ago0() : ZERO_TIME;
      subs.push(fs);
      startUpdate(fs);
      return copySub(fs);
    },
    async editSubscription(id: string, edit: SubscriptionEdit): Promise<Subscription> {
      live();
      const fs = subById(id);
      if (!fs) throw new BackendError('not_found', 'This subscription is no longer in the list.');
      if (edit.name === undefined && edit.autoUpdate === undefined) throw new BackendError('bad_request', 'The engine did not accept this subscription request.');
      if (edit.name !== undefined) {
        const n = edit.name.trim();
        if (n.length > 60 || /[\u0000-\u001f]/.test(n)) throw new BackendError('bad_request', 'The engine did not accept this subscription request.');
        fs.named = n !== '';
        fs.sub.name = n || `Subscription ${Number.parseInt(fs.sub.id, 16) - 0xa0}`;
      }
      if (edit.autoUpdate !== undefined) {
        fs.sub.autoUpdate = edit.autoUpdate;
        fs.sub.nextUpdateAt = edit.autoUpdate ? new Date(Date.now() + fs.sub.intervalHours * 3600000).toISOString() : ZERO_TIME;
      }
      return copySub(fs);
    },
    async refreshSubscription(id: string): Promise<Subscription> {
      live();
      const fs = subById(id);
      if (!fs) throw new BackendError('not_found', 'This subscription is no longer in the list.');
      if (fs.sub.state === 'updating') throw new BackendError('busy', 'This subscription cannot be changed now. It may be updating, in use, or the engine is busy.');
      startUpdate(fs);
      return copySub(fs);
    },
    async deleteSubscription(id: string): Promise<Ack> {
      live();
      const fs = subById(id);
      if (!fs) throw new BackendError('not_found', 'This subscription is no longer in the list.');
      if (busyNow() || (state === 'connected' && subServers(id).some((x) => x.active))) {
        throw new BackendError('busy', 'This subscription cannot be changed now. It may be updating, in use, or the engine is busy.');
      }
      servers = servers.filter((x) => x.subscriptionId !== id);
      subs = subs.filter((x) => x !== fs);
      held.delete(id);
      return { ok: true };
    },
    async listSites(): Promise<SiteRule[]> {
      live();
      return sites.map((r) => ({ ...r }));
    },
    async setSite(domain: string, action: SiteAction): Promise<SiteRule> {
      live();
      if (!domain || !action) throw new BackendError('bad_request', 'domain must be a site name such as example.com.');
      const d = normalizeSite(domain);
      if (d === null) throw new BackendError('invalid_input', SITE_INVALID);
      if (!SITE_ACTIONS.includes(action)) throw new BackendError('invalid_input', 'The action must be direct, desync, tunnel or block.');
      const old = sites.find((r) => r.domain === d);
      if (!old && sites.length >= MAX_SITE_RULES) throw new BackendError('limit_reached', 'The list of site rules is full. Remove a rule first.');
      const rule: SiteRule = { domain: d, action, addedAt: old?.addedAt ?? new Date().toISOString() };
      sites = [...sites.filter((r) => r.domain !== d), rule].sort((a, b) => (a.domain < b.domain ? -1 : 1));
      const ch = applyRule(rule, true);
      if (ch) {
        recent.push(ch);
        emit({ kind: 'routes', data: { changes: [ch] } });
      }
      return { ...rule };
    },
    async deleteSite(domain: string): Promise<Ack> {
      live();
      const d = normalizeSite(domain);
      if (d === null) throw new BackendError('invalid_input', SITE_INVALID);
      if (!sites.some((r) => r.domain === d)) throw new BackendError('not_found', 'There is no rule for that site.');
      sites = sites.filter((r) => r.domain !== d);
      const prev = before.get(d);
      before.delete(d);
      const row = routes.find((r) => r.domain === d);
      if (row) {
        const from = row.route;
        if (prev === null || prev === undefined) {
          routes = routes.filter((r) => r.domain !== d);
          emit({ kind: 'routes', data: { changes: [{ Domain: d, From: from, To: '', At: new Date().toISOString() }] } });
        } else {
          row.source = prev.source;
          if (from !== prev.route) {
            const ch: Change = { Domain: d, From: from, To: prev.route, At: new Date().toISOString() };
            row.route = prev.route;
            row.since = ch.At;
            row.history.push(ch);
            recent.push(ch);
            emit({ kind: 'routes', data: { changes: [ch] } });
          }
        }
      }
      return { ok: true };
    },
    async getDesync(): Promise<Desync> {
      live();
      return structuredClone(desync);
    },
    async getDesyncPresets(): Promise<DesyncPreset[]> {
      live();
      return FAKE_PRESETS.map((p) => ({ ...p }));
    },
    async setDesync(preset: string): Promise<Desync> {
      live();
      if (!preset) throw new BackendError('bad_request', 'preset must be auto or the id of a desync preset.');
      if (preset !== 'auto' && !FAKE_PRESETS.some((p) => p.id === preset)) throw new BackendError('invalid_input', 'That is not a desync preset. Use auto or an id from the preset list.');
      searchRun++; // a choice stops a running search
      if (preset === 'auto') {
        desync = { ...desync, mode: 'auto', searching: false };
        if (state === 'connected' && desyncSites().length) runSearch();
      } else {
        desync = { ...desync, mode: 'preset', preset, searching: false };
        siteStates.clear();
      }
      return structuredClone(desync);
    },
    async startDesyncSearch(): Promise<DesyncStarted> {
      live();
      if (desync.searching || state !== 'connected') throw new BackendError('busy', 'A search is already running, or the app is not connected.');
      if (desync.mode !== 'auto') throw new BackendError('not_auto', 'The desync preset is not automatic. Choose auto first.');
      if (!desyncSites().length) throw new BackendError('no_domains', 'No site is routed to desync, so there is nothing to search for.');
      runSearch();
      return { ok: true, searching: true };
    },
    async onEvent(handler) {
      handlers.add(handler);
      return () => {
        handlers.delete(handler);
      };
    },
  };
  return backend;
}
