import { describe, expect, it } from 'vitest';
import { BackendError } from './backend/types';
import { makeStore, until } from './test/helpers';

const URL1 = 'https://sub1.example.com/MARKER-TOKEN-1';
const URL2 = 'https://sub2.example.com/MARKER-TOKEN-2';

async function setup() {
  const h = makeStore();
  await h.store.init();
  await until(() => h.store.S.serversLoaded);
  return { ...h, dev: h.backend.dev! };
}

/** Adds a subscription and waits for its first update to end. */
async function addAndSettle(h: Awaited<ReturnType<typeof setup>>, url = URL1, name?: string) {
  const sub = await h.store.addSubscription(url, { name });
  await until(() => h.store.S.subscriptions.find((x) => x.id === sub.id)?.state === 'idle');
  await until(() => h.toasts.length > 0);
  return sub;
}

describe('subscriptions in the store', () => {
  it('starts with an empty list, loaded with the first read', async () => {
    const { store } = await setup();
    expect(store.S.subscriptions).toEqual([]);
    expect(store.S.subscriptionsLoaded).toBe(true);
  });

  it('add returns at once as updating; the event then fills the list and the servers', async () => {
    const h = await setup();
    const sub = await h.store.addSubscription(URL1, { autoUpdate: true });
    expect(sub.state).toBe('updating');
    expect(h.store.S.subscriptions[0]!.state).toBe('updating');
    await until(() => h.store.S.subscriptions[0]!.state === 'idle');
    await until(() => h.store.S.servers.some((s) => s.subscriptionId === sub.id));
    const done = h.store.S.subscriptions[0]!;
    expect(done.lastError).toBe('');
    expect(done.counts.servers).toBe(5);
    expect(h.store.S.servers.filter((s) => s.subscriptionId === sub.id)).toHaveLength(5);
    expect(h.store.S.servers.filter((s) => !s.subscriptionId)).toHaveLength(2);
    await until(() => h.toasts.some((t) => t.includes('updated: 5 servers')));
  });

  it('never keeps or returns the URL', async () => {
    const h = await setup();
    await addAndSettle(h);
    const everything = JSON.stringify([h.store.S.subscriptions, h.store.S.servers, h.toasts]);
    expect(everything).not.toContain('MARKER-TOKEN');
    expect(everything).not.toContain('https://');
    expect(await h.backend.listSubscriptions()).not.toContainEqual(expect.objectContaining({ url: expect.anything() }));
  });

  it('a failed update keeps the servers and shows the error sentence once', async () => {
    const h = await setup();
    const sub = await addAndSettle(h);
    h.toasts.length = 0;
    h.dev.setSubOutcome('network');
    await h.store.refreshSubscription(sub.id);
    await until(() => h.store.S.subscriptions[0]!.lastError === 'network');
    await until(() => h.toasts.length === 1);
    expect(h.toasts[0]).toBe('Could not reach your provider. Your servers were kept.');
    expect(h.store.S.servers.filter((s) => s.subscriptionId === sub.id)).toHaveLength(5);
    expect(h.store.S.subscriptions[0]!.counts.servers).toBe(5);
    h.dev.setSubOutcome('ok');
    await h.store.refreshSubscription(sub.id);
    await until(() => h.store.S.subscriptions[0]!.lastError === '' && h.store.S.subscriptions[0]!.state === 'idle');
  });

  it('every failure code ends the update with its code', async () => {
    const h = await setup();
    const sub = await addAndSettle(h);
    for (const code of ['network', 'tls', 'http_status', 'too_large', 'blocked_address', 'encrypted', 'format', 'empty', 'no_usable'] as const) {
      h.dev.setSubOutcome(code);
      await h.store.refreshSubscription(sub.id);
      await until(() => h.store.S.subscriptions[0]!.state === 'idle' && h.store.S.subscriptions[0]!.lastError === code);
    }
  });

  it('refresh while updating is refused as busy and the list follows the engine', async () => {
    const h = await setup();
    const sub = await addAndSettle(h);
    h.dev.setSubOutcome('hold');
    await h.store.refreshSubscription(sub.id);
    expect(h.store.S.subscriptions[0]!.state).toBe('updating');
    await expect(h.store.refreshSubscription(sub.id)).rejects.toMatchObject({ code: 'busy' });
    h.dev.setSubOutcome('ok');
    h.dev.releaseHeld();
    await until(() => h.store.S.subscriptions[0]!.state === 'idle');
  });

  it('scheduled updates the user did not start get no toast', async () => {
    const h = await setup();
    const sub = await addAndSettle(h);
    h.toasts.length = 0;
    // An update that starts in the engine (not from this window) only sends events.
    await h.backend.refreshSubscription(sub.id);
    await until(() => h.store.S.subscriptions[0]!.state === 'idle');
    await new Promise((r) => setTimeout(r, 30));
    expect(h.toasts).toEqual([]);
  });

  it('events: updating then idle refetch the list; an unknown id is fine', async () => {
    const h = await setup();
    const id = h.dev.addSampleSubscription(3);
    h.store.onEvent({ kind: 'subscription', data: { id, state: 'updating', result: '', counts: { servers: 0, skippedUnsupported: 0, skippedInvalid: 0, skippedDuplicate: 0, truncated: 0, ignored: 0 } } });
    await until(() => h.store.S.subscriptions.some((x) => x.id === id));
    h.store.onEvent({ kind: 'subscription', data: { id: '00000000000000ff', state: 'idle', result: 'ok', counts: { servers: 1, skippedUnsupported: 0, skippedInvalid: 0, skippedDuplicate: 0, truncated: 0, ignored: 0 } } });
    await new Promise((r) => setTimeout(r, 20));
    expect(h.store.S.subscriptions).toHaveLength(1);
    expect(h.toasts).toEqual([]);
  });

  it('a subscription server cannot be removed one by one; the subscription takes them all', async () => {
    const h = await setup();
    const sub = await addAndSettle(h);
    const own = h.store.S.servers.find((s) => s.subscriptionId === sub.id)!;
    await expect(h.store.removeServer(own.id)).rejects.toMatchObject({ code: 'subscription_managed' });
    await h.store.removeSubscription(sub.id);
    expect(h.store.S.subscriptions).toEqual([]);
    expect(h.store.S.servers.some((s) => s.subscriptionId)).toBe(false);
    expect(h.store.S.servers).toHaveLength(2);
  });

  it('removing a subscription with the active server is busy while connected, fine after stopping', async () => {
    const h = await setup();
    const sub = await addAndSettle(h);
    const own = h.store.S.servers.find((s) => s.subscriptionId === sub.id)!;
    await h.store.activateServer(own.id);
    await h.store.toggleConnection();
    await until(() => h.store.S.state === 'connected');
    await expect(h.store.removeSubscription(sub.id)).rejects.toMatchObject({ code: 'busy' });
    expect(h.store.S.subscriptions).toHaveLength(1);
    await h.store.toggleConnection();
    await until(() => h.store.S.state === 'disconnected');
    await h.store.removeSubscription(sub.id);
    expect(h.store.S.subscriptions).toEqual([]);
    expect(h.store.activeServer()).toBeNull();
  });

  it('the active server the provider dropped is kept as stale, then goes at the next update after a switch', async () => {
    const h = await setup();
    const sub = await addAndSettle(h);
    const own = h.store.S.servers.filter((s) => s.subscriptionId === sub.id);
    await h.store.activateServer(own[0]!.id);
    h.dev.setFlag('staleActive', true);
    await h.store.refreshSubscription(sub.id);
    await until(() => h.store.S.servers.some((s) => s.stale));
    expect(h.store.S.servers.find((s) => s.stale)).toMatchObject({ id: own[0]!.id, active: true });
    h.dev.setFlag('staleActive', false);
    await h.store.activateServer(own[1]!.id);
    await h.store.refreshSubscription(sub.id);
    await until(() => !h.store.S.servers.some((s) => s.id === own[0]!.id));
    expect(h.store.S.servers.some((s) => s.stale)).toBe(false);
  });

  it('rename and the automatic switch change the list; an empty name restores the title', async () => {
    const h = await setup();
    const sub = await addAndSettle(h);
    await h.store.editSubscription(sub.id, { name: 'Work' });
    expect(h.store.S.subscriptions[0]!.name).toBe('Work');
    await h.store.editSubscription(sub.id, { autoUpdate: false });
    expect(h.store.S.subscriptions[0]).toMatchObject({ autoUpdate: false, nextUpdateAt: '0001-01-01T00:00:00Z' });
    await h.store.editSubscription(sub.id, { name: '' });
    expect(h.store.S.subscriptions[0]!.name).toMatch(/^Subscription \d+$/);
    await expect(h.store.editSubscription(sub.id, {})).rejects.toMatchObject({ code: 'bad_request' });
    await expect(h.store.editSubscription(sub.id, { name: 'x'.repeat(61) })).rejects.toMatchObject({ code: 'bad_request' });
  });

  it('add errors keep their codes: invalid, encrypted, duplicate, limit', async () => {
    const h = await setup();
    await expect(h.store.addSubscription('http://sub.example.com/t')).rejects.toMatchObject({ code: 'invalid_input' });
    await expect(h.store.addSubscription('https://user:pw@sub.example.com/t')).rejects.toMatchObject({ code: 'invalid_input' });
    await expect(h.store.addSubscription('https://sub.example.com/' + 'a'.repeat(2100))).rejects.toMatchObject({ code: 'invalid_input' });
    await expect(h.store.addSubscription('happ://crypt3/abcdef')).rejects.toMatchObject({ code: 'subscription_encrypted' });
    await h.store.addSubscription(URL1);
    await expect(h.store.addSubscription(URL1)).rejects.toMatchObject({ code: 'duplicate' });
    for (let i = 2; i <= 5; i++) await h.store.addSubscription(`https://sub${i}.example.com/t`);
    await expect(h.store.addSubscription(URL2)).rejects.toMatchObject({ code: 'limit_reached' });
    expect(h.store.S.subscriptions).toHaveLength(5);
  });

  it('a manual server cannot use a happ://crypt link either', async () => {
    const h = await setup();
    await expect(h.store.addServer('happ://crypt3/abcdef')).rejects.toMatchObject({ code: 'subscription_encrypted' });
    expect(await h.backend.testServer({ input: 'happ://crypt3/abcdef' })).toEqual({ ok: false, protocol: '', code: 'subscription_encrypted' });
  });

  it('a list of 100+ servers loads and stays one array of plain rows', async () => {
    const h = await setup();
    const id = h.dev.addSampleSubscription(120);
    await h.store.refreshSubscriptions();
    await h.store.refreshServers();
    const sub = h.store.S.subscriptions.find((x) => x.id === id)!;
    expect(sub.counts).toMatchObject({ servers: 100, truncated: 20 });
    expect(h.store.S.servers.filter((s) => s.subscriptionId === id)).toHaveLength(100);
    expect(JSON.stringify(h.store.S.servers).length).toBeLessThan(60000);
  });

  it('engine errors surface as BackendError, and a lost engine marks the store down', async () => {
    const h = await setup();
    h.backend.dev!.setScenario('engine-unreachable');
    await expect(h.store.addSubscription(URL1)).rejects.toBeInstanceOf(BackendError);
    expect(h.store.S.engineDown).toBe(true);
  });
});
