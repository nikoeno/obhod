// The production backend: Tauri commands and one event. This is the only file that imports
// @tauri-apps/api. No credentials appear here: they live in the Rust process.

import { invoke } from '@tauri-apps/api/core';
import { listen } from '@tauri-apps/api/event';
import {
  BackendError,
  type Ack, type Activated, type Backend, type Desync, type DesyncPreset, type DesyncStarted, type EngineEvent, type EngineState, type LogName, type Logs,
  type ProcessInfo, type RouteInfo, type Server, type ServerTest, type SiteAction, type SiteRule, type Subscription, type SubscriptionAdd, type SubscriptionEdit, type TestRequest, type Version,
} from './types';

/** The most characters of `details` kept (the Rust side already caps it; this is a second guard). */
const MAX_DETAILS = 8000;

/** Turns whatever `invoke` rejects with into a `BackendError`. Rust sends `{code, message, commands?, details?}`. */
export function toBackendError(e: unknown): BackendError {
  if (e instanceof BackendError) return e;
  if (e && typeof e === 'object') {
    const o = e as { code?: unknown; message?: unknown; commands?: unknown; details?: unknown };
    if (typeof o.code === 'string') {
      const commands = Array.isArray(o.commands) ? o.commands.filter((c): c is string => typeof c === 'string') : undefined;
      const details = typeof o.details === 'string' && o.details.trim() ? o.details.slice(0, MAX_DETAILS) : undefined;
      return new BackendError(o.code, typeof o.message === 'string' ? o.message : '', commands, details);
    }
  }
  return new BackendError('internal', 'Something went wrong.');
}

export type Run = <T>(cmd: string, args?: Record<string, unknown>) => Promise<T>;

const defaultRun: Run = async <T>(cmd: string, args?: Record<string, unknown>): Promise<T> => {
  try {
    return await invoke<T>(cmd, args);
  } catch (e) {
    throw toBackendError(e);
  }
};

/** `run` and `listenFn` are injectable so tests can use a mocked invoke layer. */
export function createTauriBackend(run: Run = defaultRun, listenFn: typeof listen = listen): Backend {
  return {
    uiVersion: () => run<string>('ui_version'),
    engineStart: () => run<void>('engine_start'),
    engineRestart: () => run<void>('engine_restart'),
    getState: () => run<EngineState>('api_state'),
    getRoutes: () => run<RouteInfo[]>('api_routes'),
    getProcesses: () => run<ProcessInfo[]>('api_processes'),
    getLogs: (name: LogName) => run<Logs>('api_logs', { name }),
    getVersion: () => run<Version>('api_version'),
    connect: () => run<Ack>('api_connect'),
    disconnect: () => run<Ack>('api_disconnect'),
    checkNow: (domains?: string[]) => run<Ack>('api_check_now', { domains: domains && domains.length ? domains : null }),
    shutdown: () => run<void>('api_shutdown'),
    listServers: () => run<Server[]>('servers_list'),
    addServer: (input: string, name?: string) => run<Server>('servers_add', { input, name: name ? name : null }),
    activateServer: (id: string) => run<Activated>('servers_activate', { id }),
    deleteServer: (id: string) => run<Ack>('servers_delete', { id }),
    testServer: (request: TestRequest) => run<ServerTest>('servers_test', { request }),
    listSubscriptions: () => run<Subscription[]>('subscriptions_list'),
    addSubscription: (url: string, opts: SubscriptionAdd = {}) =>
      run<Subscription>('subscriptions_add', { url, name: opts.name ? opts.name : null, autoUpdate: opts.autoUpdate ?? null }),
    editSubscription: (id: string, edit: SubscriptionEdit) =>
      run<Subscription>('subscriptions_edit', { id, name: edit.name ?? null, autoUpdate: edit.autoUpdate ?? null }),
    refreshSubscription: (id: string) => run<Subscription>('subscriptions_refresh', { id }),
    deleteSubscription: (id: string) => run<Ack>('subscriptions_delete', { id }),
    listSites: () => run<SiteRule[]>('sites_list'),
    setSite: (domain: string, action: SiteAction) => run<SiteRule>('site_set', { domain, action }),
    deleteSite: (domain: string) => run<Ack>('site_delete', { domain }),
    getDesync: () => run<Desync>('desync_get'),
    getDesyncPresets: () => run<DesyncPreset[]>('desync_presets'),
    setDesync: (preset: string) => run<Desync>('desync_set', { preset }),
    startDesyncSearch: () => run<DesyncStarted>('desync_search'),
    onEvent: (handler) => listenFn<EngineEvent>('engine-event', (ev) => handler(ev.payload)),
  };
}
