// The contract between the Vue app and the Rust side (src-tauri/src/commands.rs). The webview only
// ever sees these shapes; the engine's credentials and HTTP details stay in Rust.
// Payload field names follow api/desktop/API.md (the Go names of status.Snapshot are kept as they are).

import type { Route } from '../../design/tokens';
import type { EngineState as ConnState } from '../../design/copy';

export type { Route, ConnState };

export interface Change { Domain: string; From: string; To: string; At: string }
export interface ProcessInfo { Name: string; State: string; Restarts: number }

export interface Snapshot {
  Version: string;
  State: ConnState;
  Network: string;
  LastCheck: string;
  NextCheck: string;
  Routes: Partial<Record<Route, number>>;
  Traffic: Partial<Record<Route, number>>;
  Savings: number;
  Processes: ProcessInfo[];
  Warnings: string[];
  Recent: Change[];
  /**
   * `ready` when a detour server is in use, `none` when there is none (degraded mode: sites on the
   * Blocked path are served directly). Added by the engine 2026-11-01 (decision 34); absent from an
   * older engine, which the UI reads as `ready`.
   */
  Tunnel?: TunnelState;
  /**
   * Things that do not work although the connection stays up (decision 44, added 2026-11-01): `[]` when
   * nothing is wrong, absent from an older engine. `Detail` is sanitized by the engine; the UI cleans it again.
   */
  Problems?: Problem[];
}

/** `Code` is `desync_failed` or `tunnel_engine_failed` today; more may follow (shown with their `Message`). */
export interface Problem { Code: string; Message: string; Detail: string }

export type TunnelState = 'ready' | 'none';

/** `state.error` as the engine sends it. */
export interface EngineErrorBody { error: string; code: string; commands?: string[] }

export interface NetworkSeen { label: string; since: string }

export interface EngineState {
  state: ConnState;
  error: EngineErrorBody | null;
  checking: boolean;
  snapshot: Snapshot;
  networks: NetworkSeen[];
}

export interface RouteInfo {
  domain: string;
  route: Route;
  source: string;
  since: string;
  lastCheck: string;
  history: Change[];
  /** True for a Blocked-path site while there is no detour server: it is served directly. Absent from an older engine. */
  degraded?: boolean;
  /**
   * Added 2026-11-01: only while `desync.preset` is `auto`, for sites the checker routes to desync. `pending`: no search has
   * shown yet that a preset reaches it; `verified`; `failed`: no preset reaches it (its route is then `tunnel`). Absent otherwise.
   */
  desync?: DesyncSiteState;
}

export type DesyncSiteState = 'pending' | 'verified' | 'failed';

/** `GET /desync`. `preset` is the catalogue id in use (`custom` in custom mode). Catalogue ids and counts only. */
export type DesyncMode = 'preset' | 'auto' | 'custom';
export interface DesyncTry { preset: string; fixed: number; total: number }
export type DesyncOutcome = 'chosen' | 'none' | 'inconclusive' | 'error';
export interface DesyncSearch { at: string; tried: DesyncTry[]; chosen: string; outcome: DesyncOutcome | string }
export interface Desync { mode: DesyncMode; preset: string; searching: boolean; lastSearch: DesyncSearch | null }
export interface DesyncPreset { id: string; name: string; description: string }
export interface DesyncStarted { ok: boolean; searching: boolean }

/** The `desync` event: one shape per phase. `done.outcome` may also be `canceled`. */
export type DesyncEvent =
  | { phase: 'searching'; total: number }
  | { phase: 'trying'; index: number; total: number; preset: string }
  | { phase: 'done'; outcome: string; chosen: string; fixed: number; of: number };

export interface Version { splitter: string; singBox: string; desync: string; api: string }
export type LogName = 'splitter' | 'sing-box' | 'desync';
export interface Logs { name: string; lines: string[] }

export interface Server {
  id: string;
  name: string;
  protocol: string;
  engine: string;
  host: string;
  port: number;
  active: boolean;
  addedAt: string;
  /** The owning subscription, '' for a server added by hand. Absent from an older engine (read as manual). */
  subscriptionId?: string;
  /** The provider no longer lists it; it stays while it is the active server. Absent from an older engine. */
  stale?: boolean;
}
export interface ServerTest { ok: boolean; protocol: string; code: '' | 'invalid_input' | 'unsupported_protocol' | 'subscription_encrypted' }

/** `total` 0 is unlimited; the zero time in `expire` is no expiry. Bytes. */
export interface SubscriptionUsage { upload: number; download: number; total: number; expire: string }
export interface SubscriptionCounts {
  servers: number;
  skippedUnsupported: number;
  skippedInvalid: number;
  skippedDuplicate: number;
  truncated: number;
  ignored: number;
}
export type SubscriptionState = 'idle' | 'updating';
/** `GET /subscriptions`. It never has the URL. `host` is hidden behind a reveal like a server's. `lastError` is '' or a code. */
export interface Subscription {
  id: string;
  name: string;
  host: string;
  addedAt: string;
  state: SubscriptionState;
  autoUpdate: boolean;
  intervalHours: number;
  lastAttemptAt: string;
  lastSuccessAt: string;
  nextUpdateAt: string;
  lastError: string;
  usage: SubscriptionUsage | null;
  counts: SubscriptionCounts;
}
/** The `subscription` event: ids, state, result code and counts only (never a name or host). `result` is '' while updating, then 'ok' or a `lastError` code. */
export interface SubscriptionEvent { id: string; state: SubscriptionState; result: string; counts: SubscriptionCounts }
export interface SubscriptionEdit { name?: string; autoUpdate?: boolean }
export interface SubscriptionAdd { name?: string; autoUpdate?: boolean }
export interface Activated { ok: boolean; active: string; reloaded: boolean }
export interface Ack { ok: boolean; state?: ConnState; checking?: boolean }
/** Exactly one of the two. */
export type TestRequest = { id: string; input?: undefined } | { input: string; id?: undefined };

/** The four things a rule can do. "No rule" is made by deleting the rule. */
export type SiteAction = 'direct' | 'desync' | 'tunnel' | 'block';
export interface SiteRule { domain: string; action: SiteAction; addedAt: string }

export interface Traffic {
  uploadTotal: number;
  downloadTotal: number;
  connections: number;
  delta: Partial<Record<Route, number>>;
  Traffic: Partial<Record<Route, number>>;
  Savings: number;
  At: string;
}
export interface CheckEvent { running: boolean; domains: string[] | null; changed: number }

/** What arrives on the `engine-event` Tauri event. `stream-*` are local: the event stream came back or broke. */
export type EngineEvent =
  | { kind: 'state'; data: EngineState }
  | { kind: 'routes'; data: { changes: Change[] } }
  | { kind: 'check'; data: CheckEvent }
  | { kind: 'traffic'; data: Traffic }
  | { kind: 'desync'; data: DesyncEvent }
  | { kind: 'subscription'; data: SubscriptionEvent }
  | { kind: 'shutdown'; data: Record<string, never> }
  | { kind: 'stream-open'; data: Record<string, never> }
  | { kind: 'stream-lost'; data: { code?: string } };

/** A failed call. `code` is a contract code, or one the Rust side adds (`permission_denied`, `engine_unreachable`). */
export class BackendError extends Error {
  readonly code: string;
  readonly commands?: string[];
  /** Only for a failed engine start: sanitized facts and the engine's own error text (shown under "Details"). */
  readonly details?: string;
  constructor(code: string, message: string, commands?: string[], details?: string) {
    super(message);
    this.name = 'BackendError';
    this.code = code;
    this.commands = commands;
    this.details = details;
  }
}

/** Scenarios of the dev-only fake backend. */
export type Scenario = 'normal' | 'no-server' | 'tunnel-missing' | 'permission-denied' | 'needs-setup' | 'crash' | 'engine-unreachable';
export type DevFlag = 'warnings' | 'extras' | 'learning' | 'unidentified' | 'reloadFails' | 'desyncFailed' | 'tunnelFailed' | 'staleActive';
/** What the next subscription update ends with in the fake backend: success, one `lastError` code, or 'hold' (stays `updating` until released). */
export type SubOutcome = 'ok' | 'network' | 'tls' | 'http_status' | 'too_large' | 'blocked_address' | 'encrypted' | 'format' | 'empty' | 'no_usable' | 'unknown' | 'hold';

/** Dev-only controls; only the fake backend provides them. */
export interface DevControls {
  scenario(): Scenario;
  setScenario(s: Scenario): void;
  setFlag(key: DevFlag, value: boolean): void;
  flags(): Record<DevFlag, boolean>;
  subOutcome(): SubOutcome;
  setSubOutcome(o: SubOutcome): void;
  /** Ends a held update with the outcome chosen now. */
  releaseHeld(): void;
  /** Adds a ready subscription with `servers` servers (no fetch). Returns its id. */
  addSampleSubscription(servers: number): string;
}

/**
 * Everything the UI can ask of the engine. The production implementation is Tauri commands; the
 * dev/test implementation is `src/dev/fakeBackend.ts`. Failed calls reject with `BackendError`.
 */
export interface Backend {
  uiVersion(): Promise<string>;
  /** Starts the engine (UAC / pkexec) unless it runs. Rejects with `permission_denied` if refused. */
  engineStart(): Promise<void>;
  engineRestart(): Promise<void>;
  getState(): Promise<EngineState>;
  getRoutes(): Promise<RouteInfo[]>;
  getProcesses(): Promise<ProcessInfo[]>;
  getLogs(name: LogName): Promise<Logs>;
  getVersion(): Promise<Version>;
  connect(): Promise<Ack>;
  disconnect(): Promise<Ack>;
  checkNow(domains?: string[]): Promise<Ack>;
  /** Stops the engine and quits the app. */
  shutdown(): Promise<void>;
  listServers(): Promise<Server[]>;
  addServer(input: string, name?: string): Promise<Server>;
  activateServer(id: string): Promise<Activated>;
  deleteServer(id: string): Promise<Ack>;
  testServer(request: TestRequest): Promise<ServerTest>;
  /** The user's per-site rules, sorted by domain. */
  listSites(): Promise<SiteRule[]>;
  /** Adds or changes a rule. The domain must already be a plain name (the UI cleans pasted input). */
  setSite(domain: string, action: SiteAction): Promise<SiteRule>;
  /** Removes a rule (back to automatic). Rejects with `not_found` when there is none. */
  deleteSite(domain: string): Promise<Ack>;
  getDesync(): Promise<Desync>;
  /** The catalogue in display order. */
  getDesyncPresets(): Promise<DesyncPreset[]>;
  /** `preset` is `auto` or a catalogue id. Rejects with `invalid_input` or `program_missing`. */
  setDesync(preset: string): Promise<Desync>;
  /** Starts a search now. Rejects with `busy`, `not_auto` or `no_domains`. */
  startDesyncSearch(): Promise<DesyncStarted>;
  listSubscriptions(): Promise<Subscription[]>;
  /** Starts a subscription: returns at once with `state: "updating"`; the result arrives as a `subscription` event. The URL is sent once and never kept. */
  addSubscription(url: string, opts?: SubscriptionAdd): Promise<Subscription>;
  /** `name: ''` goes back to the provider's title. At least one field. */
  editSubscription(id: string, edit: SubscriptionEdit): Promise<Subscription>;
  /** Rejects with `busy` when it is already updating. */
  refreshSubscription(id: string): Promise<Subscription>;
  /** Removes it and all its servers. Rejects with `busy` while one of its servers is in use and connected. */
  deleteSubscription(id: string): Promise<Ack>;
  /** Subscribes to engine events; resolves to an unsubscribe function. */
  onEvent(handler: (event: EngineEvent) => void): Promise<() => void>;
  dev?: DevControls;
}
