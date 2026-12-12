import { describe, expect, it } from 'vitest';
import type { Server, Subscription } from '../backend/types';
import { countsLine, expiryLine, groupError, groupServers, isExpired, isOpen, nextLine, removeText, serverRow, serversCountText, updatedLine, usageLine } from './subscriptionModel';

const ZERO = '0001-01-01T00:00:00Z';
const NOW = Date.parse('2026-11-08T12:00:00Z');

function sub(over: Partial<Subscription> = {}): Subscription {
  return {
    id: '00000000000000a1',
    name: 'Provider',
    host: 'sub.example.com',
    addedAt: '2026-11-01T12:00:00Z',
    state: 'idle',
    autoUpdate: true,
    intervalHours: 24,
    lastAttemptAt: '2026-11-08T10:00:00Z',
    lastSuccessAt: '2026-11-08T10:00:00Z',
    nextUpdateAt: '2026-11-08T17:00:00Z',
    lastError: '',
    usage: { upload: 0, download: 1073741824, total: 107374182400, expire: '2027-01-01T12:00:00Z' },
    counts: { servers: 12, skippedUnsupported: 0, skippedInvalid: 0, skippedDuplicate: 0, truncated: 0, ignored: 3 },
    ...over,
  };
}

function server(id: number, over: Partial<Server> = {}): Server {
  return { id: id.toString(16).padStart(16, '0'), name: `S${id}`, protocol: 'vless', engine: 'singbox', host: '192.0.2.1', port: 443, active: false, addedAt: '2026-11-08T10:00:00Z', ...over };
}

describe('groupServers', () => {
  it('puts manual servers first and one group per subscription, oldest first', () => {
    const subs = [sub({ id: 'a1' }), sub({ id: 'a2', name: 'Two' })];
    const servers = [server(1), server(2, { subscriptionId: 'a2' }), server(3, { subscriptionId: 'a1' }), server(4, { subscriptionId: '' })];
    const g = groupServers(servers, subs);
    expect(g.manual.map((s) => s.id)).toEqual([servers[0]!.id, servers[3]!.id]);
    expect(g.groups.map((x) => x.key)).toEqual(['a1', 'a2']);
    expect(g.groups[0]!.servers.map((s) => s.name)).toEqual(['S3']);
  });

  it('an older engine without the fields reads every server as manual', () => {
    const g = groupServers([server(1), server(2)], []);
    expect(g.manual).toHaveLength(2);
    expect(g.groups).toEqual([]);
  });

  it('a subscription without servers still has a group; servers of an unknown subscription get a nameless one at the end', () => {
    const g = groupServers([server(1, { subscriptionId: 'zz' })], [sub({ id: 'a1' })]);
    expect(g.groups.map((x) => [x.key, x.sub?.id ?? null, x.servers.length])).toEqual([
      ['a1', 'a1', 0],
      ['?', null, 1],
    ]);
  });

  it('remembers which group holds the active server and opens only that one by default', () => {
    const g = groupServers([server(1, { subscriptionId: 'a1' }), server(2, { subscriptionId: 'a2', active: true })], [sub({ id: 'a1' }), sub({ id: 'a2' })]);
    expect(g.groups.map((x) => isOpen(x, new Map()))).toEqual([false, true]);
    expect(isOpen(g.groups[0]!, new Map([['a1', true]]))).toBe(true);
    expect(isOpen(g.groups[1]!, new Map([['a2', false]]))).toBe(false);
  });

  it('handles 100+ servers in one pass without losing or duplicating any', () => {
    const subs = [sub({ id: 'a1' }), sub({ id: 'a2' }), sub({ id: 'a3' })];
    const servers: Server[] = [];
    for (let i = 0; i < 300; i++) servers.push(server(i, { subscriptionId: subs[i % 3]!.id }));
    for (let i = 300; i < 310; i++) servers.push(server(i));
    const t0 = performance.now();
    const g = groupServers(servers, subs);
    expect(performance.now() - t0).toBeLessThan(50);
    expect(g.manual).toHaveLength(10);
    expect(g.groups.map((x) => x.servers.length)).toEqual([100, 100, 100]);
  });
});

describe('server rows', () => {
  it('blocks Remove for a subscription server and marks a stale one', () => {
    expect(serverRow(server(1))).toMatchObject({ canRemove: true, stale: false });
    expect(serverRow(server(2, { subscriptionId: 'a1' }))).toMatchObject({ canRemove: false, stale: false });
    expect(serverRow(server(3, { subscriptionId: 'a1', stale: true, active: true }))).toMatchObject({ canRemove: false, stale: true });
  });
});

describe('the lines of a group', () => {
  it('usage: used of total, unlimited, or not reported', () => {
    expect(usageLine(sub().usage)).toBe('Used 1.0 GB of 100 GB');
    expect(usageLine({ upload: 1073741824, download: 1073741824, total: 0, expire: ZERO })).toBe('Used 2.0 GB, no limit');
    expect(usageLine(null)).toBe('Usage not reported');
  });

  it('expiry: a date, no expiry for the zero time, expired once past', () => {
    expect(expiryLine(sub().usage, NOW)).toBe('Expires on 1 Jan 2027');
    expect(expiryLine({ upload: 0, download: 0, total: 0, expire: ZERO }, NOW)).toBe('No expiry date');
    const past = { upload: 0, download: 0, total: 0, expire: '2026-10-01T12:00:00Z' };
    expect(expiryLine(past, NOW)).toBe('Expired on 1 Oct 2026');
    expect(isExpired(past, NOW)).toBe(true);
    expect(isExpired(sub().usage, NOW)).toBe(false);
    expect(isExpired({ upload: 0, download: 0, total: 0, expire: ZERO }, NOW)).toBe(false);
    expect(expiryLine(null, NOW)).toBe('');
  });

  it('updated and next', () => {
    expect(updatedLine(sub(), NOW)).toBe('Updated 2 h ago');
    expect(updatedLine(sub({ lastSuccessAt: ZERO }), NOW)).toBe('Not updated yet');
    expect(updatedLine(sub({ state: 'updating' }), NOW)).toBe('Updating…');
    expect(nextLine(sub(), NOW)).toBe('Next update in 5 h');
    expect(nextLine(sub({ autoUpdate: false, nextUpdateAt: ZERO }), NOW)).toBe('Automatic updates off');
    expect(nextLine(sub({ nextUpdateAt: ZERO }), NOW)).toBe('');
    expect(nextLine(sub({ state: 'updating' }), NOW)).toBe('');
  });

  it('skipped counts in plain words; provider settings that were ignored are not a problem', () => {
    const c = { servers: 9, skippedUnsupported: 2, skippedInvalid: 0, skippedDuplicate: 1, truncated: 0, ignored: 5 };
    expect(countsLine(c)).toBe('3 servers were skipped: 2 need a feature this app does not have yet, 1 was already in the list.');
    expect(countsLine({ ...c, skippedUnsupported: 0, skippedDuplicate: 0 })).toBe('');
    expect(countsLine({ ...c, skippedUnsupported: 1, skippedDuplicate: 0 })).toBe('1 server was skipped: 1 needs a feature this app does not have yet.');
    expect(countsLine({ ...c, skippedUnsupported: 0, skippedDuplicate: 0, skippedInvalid: 4, truncated: 20 })).toBe('24 servers were skipped: 4 could not be read, 20 over the limit of 100.');
    expect(countsLine({ ...c, skippedUnsupported: 0, skippedDuplicate: 3 })).toBe('3 servers were skipped: 3 were already in the list.');
    expect(countsLine(null)).toBe('');
  });

  it('the group error is the sentence of lastError, nothing after a success', () => {
    expect(groupError(sub())).toBe('');
    expect(groupError(sub({ lastError: 'tls' }))).toContain('secure connection');
    expect(groupError(sub({ lastError: 'something_new' }))).toBe('The last update failed. Your servers were kept.');
  });

  it('counts servers', () => {
    expect(serversCountText(1)).toBe('1 server');
    expect(serversCountText(12)).toBe('12 servers');
  });
});

describe('remove subscription', () => {
  const s = sub();
  const own = [server(1, { subscriptionId: s.id }), server(2, { subscriptionId: s.id, active: true }), server(3)];
  it('names how many servers go with it', () => {
    const r = removeText(s, own, false);
    expect(r.title).toBe('Remove Provider?');
    expect(r.body).toContain('Remove this subscription and its 2 servers?');
    expect(r.mustStop).toBe(false);
  });
  it('says to stop first while the active server is in it and the app is connected', () => {
    const r = removeText(s, own, true);
    expect(r.mustStop).toBe(true);
    expect(r.body).toContain('Stop the app first');
    expect(removeText(s, [own[0]!, own[2]!], true).mustStop).toBe(false);
  });
  it('an empty subscription has its own sentence', () => {
    expect(removeText(s, [], false).body).toMatch(/^Remove this subscription\? /);
  });
});
