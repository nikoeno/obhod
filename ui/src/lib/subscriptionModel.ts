// Pure view models for subscriptions in Settings -> Detour server (docs/UI.md 5.4): grouping the server
// list, and the plain-words lines of a group. No Vue here, so it is unit tested directly. All sentences
// come from design/copy.ts. Nothing here ever sees the subscription URL: the engine never returns it.

import { pages } from '../../design/copy';
import type { Server, Subscription, SubscriptionCounts, SubscriptionUsage } from '../backend/types';
import { lastErrorText } from './errors';
import { fill, fmtAgo, fmtBytes, fmtIn, plural } from './format';

const t = pages.settings.detour.sub;

export const MAX_SUBSCRIPTIONS = 5;

/** A server the user added by hand (an older engine has no `subscriptionId`). */
export const isManual = (s: Pick<Server, 'subscriptionId'>): boolean => !s.subscriptionId;

/** One subscription and its servers. `sub` is null for servers whose subscription is not (yet) in the list. */
export interface ServerGroup {
  key: string;
  sub: Subscription | null;
  servers: Server[];
  /** The active server is in this group: the group starts open. */
  hasActive: boolean;
}

export interface GroupedServers {
  manual: Server[];
  groups: ServerGroup[];
}

/**
 * Splits the list in one pass: manual servers first (as before), then one group per subscription in the engine's
 * order (oldest first), then a group for servers whose subscription is unknown (a list read that raced a removal).
 * A subscription without servers still gets a group, so it can be refreshed or removed.
 */
export function groupServers(servers: readonly Server[], subs: readonly Subscription[]): GroupedServers {
  const manual: Server[] = [];
  const byId = new Map<string, ServerGroup>();
  const groups: ServerGroup[] = [];
  for (const sub of subs) {
    const g: ServerGroup = { key: sub.id, sub, servers: [], hasActive: false };
    byId.set(sub.id, g);
    groups.push(g);
  }
  let orphan: ServerGroup | null = null;
  for (const s of servers) {
    if (isManual(s)) {
      manual.push(s);
      continue;
    }
    let g = byId.get(s.subscriptionId!);
    if (!g) {
      orphan ??= { key: '?', sub: null, servers: [], hasActive: false };
      g = orphan;
    }
    g.servers.push(s);
    if (s.active) g.hasActive = true;
  }
  if (orphan) groups.push(orphan);
  return { manual, groups };
}

/** Whether a group is open: the user's choice if they made one, else open when it holds the active server. */
export function isOpen(group: Pick<ServerGroup, 'key' | 'hasActive'>, chosen: ReadonlyMap<string, boolean> | Record<string, boolean | undefined>): boolean {
  const v = chosen instanceof Map ? chosen.get(group.key) : (chosen as Record<string, boolean | undefined>)[group.key];
  return v ?? group.hasActive;
}

/** What one row of a subscription's server may do. A subscription's server is never removed on its own (decision 49). */
export interface ServerRow {
  server: Server;
  canRemove: boolean;
  stale: boolean;
}

export function serverRow(s: Server): ServerRow {
  return { server: s, canRemove: isManual(s), stale: !!s.stale };
}

/** "12 servers" / "1 server". */
export const serversCountText = (n: number): string => plural(t.serversCount, n);

/** "Used 14.7 GB of 100 GB", "Used 14.7 GB, no limit", or a note that the provider sent no figures. */
export function usageLine(u: SubscriptionUsage | null | undefined): string {
  if (!u) return t.usageNone;
  const used = fmtBytes((u.upload || 0) + (u.download || 0));
  return u.total > 0 ? fill(t.usageOf, { used, total: fmtBytes(u.total) }) : fill(t.usageUnlimited, { used });
}

const KNOWN_AFTER = Date.UTC(2000, 0, 1);

/** The expiry date, "No expiry date" for the zero time, or "Expired on ..." once it has passed. */
export function expiryLine(u: SubscriptionUsage | null | undefined, now = Date.now()): string {
  if (!u) return '';
  const at = Date.parse(u.expire);
  if (!Number.isFinite(at) || at < KNOWN_AFTER) return t.noExpiry;
  const date = new Date(at).toLocaleDateString('en-GB', { day: 'numeric', month: 'short', year: 'numeric' });
  return fill(at < now ? t.expired : t.expires, { date });
}

/** True when the provider's expiry date has passed. */
export function isExpired(u: SubscriptionUsage | null | undefined, now = Date.now()): boolean {
  if (!u) return false;
  const at = Date.parse(u.expire);
  return Number.isFinite(at) && at >= KNOWN_AFTER && at < now;
}

/** "Updating...", "Updated 2 h ago" or "Not updated yet". */
export function updatedLine(sub: Pick<Subscription, 'state' | 'lastSuccessAt'>, now = Date.now()): string {
  if (sub.state === 'updating') return t.updating;
  const ago = fmtAgo(sub.lastSuccessAt, now);
  return ago === 'never' ? t.updatedNever : fill(t.updated, { ago });
}

/** "Next update in 5 h", "Automatic updates off", or '' when nothing is scheduled yet. */
export function nextLine(sub: Pick<Subscription, 'autoUpdate' | 'nextUpdateAt' | 'state'>, now = Date.now()): string {
  if (!sub.autoUpdate) return t.autoOff;
  if (sub.state === 'updating') return '';
  const when = fmtIn(sub.nextUpdateAt, now);
  return when === '–' ? '' : fill(t.nextUpdate, { when });
}

/**
 * The skipped counts in plain words, for example "3 servers were skipped: 2 need a feature this app does not have
 * yet, 1 was already in the list.". '' when nothing was skipped (`ignored` provider settings are not a problem).
 */
export function countsLine(c: SubscriptionCounts | null | undefined): string {
  if (!c) return '';
  const parts: string[] = [];
  if (c.skippedUnsupported > 0) parts.push(plural(t.skipUnsupported, c.skippedUnsupported));
  if (c.skippedInvalid > 0) parts.push(plural(t.skipInvalid, c.skippedInvalid));
  if (c.skippedDuplicate > 0) parts.push(plural(t.skipDuplicate, c.skippedDuplicate));
  if (c.truncated > 0) parts.push(plural(t.skipTruncated, c.truncated));
  if (!parts.length) return '';
  const total = c.skippedUnsupported + c.skippedInvalid + c.skippedDuplicate + c.truncated;
  return fill(total === 1 ? t.skipped.one : t.skipped.other, { n: total, parts: parts.join(', ') });
}

/** The sentence under the group header for a failed last update, '' after a success. */
export const groupError = (sub: Pick<Subscription, 'lastError'>): string => lastErrorText(sub.lastError);

/** The confirmation text for removing a subscription: how many servers go with it, or that it must be stopped first. */
export function removeText(sub: Subscription, servers: readonly Server[], connected: boolean): { title: string; body: string; mustStop: boolean } {
  const own = servers.filter((s) => s.subscriptionId === sub.id);
  const mustStop = connected && own.some((s) => s.active);
  if (mustStop) return { title: t.removeActiveTitle, body: t.removeActiveBody, mustStop };
  const body = own.length ? fill(t.removeBody, { servers: serversCountText(own.length) }) : t.removeBodyNone;
  return { title: fill(t.removeTitle, { name: sub.name }), body, mustStop };
}
