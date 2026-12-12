import { describe, expect, it } from 'vitest';
import { BackendError } from '../backend/types';
import { flush, makeStore } from '../test/helpers';
import { createAddServerModel, detectInput } from './addServerModel';

const LINK = 'trojan://secret-pass@198.51.100.20:443#Mine';
const SUB = 'https://sub.example.com/MARKER-TOKEN-7';

async function setup() {
  const { store, toasts } = makeStore();
  await store.init();
  const model = createAddServerModel(store, (t) => toasts.push(t));
  return { store, toasts, model };
}

describe('detecting what was pasted', () => {
  it('tells empty, server, subscription and encrypted apart', () => {
    expect(detectInput('')).toBe('empty');
    expect(detectInput('  \n ')).toBe('empty');
    expect(detectInput('https://sub.example.com/path?token=abc')).toBe('subscription');
    expect(detectInput('  HTTPS://sub.example.com/x \n')).toBe('subscription');
    expect(detectInput('happ://crypt3/abcdef')).toBe('encrypted');
    expect(detectInput('HAPP://CRYPT/abc')).toBe('encrypted');
    for (const link of [LINK, 'vless://u@198.51.100.1:443', '{"type":"vless"}', 'http://sub.example.com/x', 'socks://u@198.51.100.1:1080', 'happ://routing/x']) {
      expect(detectInput(link)).toBe('server');
    }
    // Two lines are not one address.
    expect(detectInput('https://a.example.com/x\nhttps://b.example.com/y')).toBe('server');
    expect(detectInput('https://a.example.com/x and more')).toBe('server');
  });
});

describe('subscription mode of the Add dialog', () => {
  it('switches by what is pasted and starts with automatic updates on', async () => {
    const { model } = await setup();
    expect(model.autoUpdate).toBe(true);
    expect(model.kind).toBe('empty');
    model.input = SUB;
    expect(model.kind).toBe('subscription');
    model.input = LINK;
    expect(model.kind).toBe('server');
  });

  it('adds a subscription, clears the address, toasts, and the update starts', async () => {
    const { model, store, toasts } = await setup();
    model.input = SUB;
    model.name = '  Work ';
    const done = await model.submit();
    expect(done?.subscription).toMatchObject({ name: 'Work', state: 'updating', autoUpdate: true });
    expect(done?.server).toBeUndefined();
    expect(model.input).toBe('');
    expect(model.name).toBe('');
    expect(model.msg).toEqual({ text: '', kind: '' });
    expect(toasts).toContain('Adding the subscription…');
    expect(store.S.subscriptions).toHaveLength(1);
    expect(JSON.stringify(model)).not.toContain('MARKER-TOKEN');
  });

  it('sends the automatic-updates choice and resets it for the next one', async () => {
    const { model, store } = await setup();
    model.input = SUB;
    model.autoUpdate = false;
    await model.submit();
    expect(store.S.subscriptions[0]!.autoUpdate).toBe(false);
    expect(model.autoUpdate).toBe(true);
  });

  it('a double click sends one request', async () => {
    const { model, store } = await setup();
    model.input = SUB;
    const results = await Promise.all([model.submit(), model.submit(), model.addSubscription()]);
    expect(results[0]?.subscription).toBeDefined();
    expect(results[1]).toBeNull();
    expect(results[2]).toBeNull();
    await flush();
    expect(store.S.subscriptions).toHaveLength(1);
  });

  it("keeps the address on an error and shows the app's own sentence", async () => {
    const { model } = await setup();
    model.input = 'https://user:pw@sub.example.com/x';
    expect(await model.submit()).toBeNull();
    expect(model.msg).toEqual({ text: "Use the subscription's https:// address, without a user name or password.", kind: 'err' });
    expect(model.input).toBe('https://user:pw@sub.example.com/x');
    model.input = SUB;
    await model.submit();
    model.input = SUB;
    expect(await model.submit()).toBeNull();
    expect(model.msg.text).toBe('This subscription is already in the list.');
  });

  it('maps the limit and a too long address', async () => {
    const { model } = await setup();
    for (let i = 1; i <= 5; i++) {
      model.input = `https://sub${i}.example.com/t`;
      await model.submit();
    }
    model.input = SUB;
    await model.submit();
    expect(model.msg.text).toBe('You can add up to 5 subscriptions. Remove one first.');
    model.input = 'https://sub.example.com/' + 'a'.repeat(2100);
    await model.submit();
    expect(model.msg.text).toBe('The subscription URL is too long.');
  });

  it('a happ://crypt link is refused with the plain-URL message and nothing is sent', async () => {
    const { model, store } = await setup();
    model.input = 'happ://crypt3/abcdef';
    expect(await model.submit()).toBeNull();
    expect(model.msg).toEqual({ text: 'This is an encrypted Happ link. Ask your provider for the plain subscription URL.', kind: 'err' });
    await model.test();
    expect(model.msg.kind).toBe('err');
    expect(store.S.subscriptions).toEqual([]);
    expect(store.S.servers).toHaveLength(2);
  });

  it('Test says a subscription has no offline check and sends nothing', async () => {
    const { model, store } = await setup();
    let sent = 0;
    const orig = store.testServer;
    store.testServer = async (r) => {
      sent++;
      return orig(r);
    };
    model.input = SUB;
    await model.test();
    expect(model.msg).toEqual({ text: 'A subscription cannot be checked before it is added.', kind: 'info' });
    expect(sent).toBe(0);
  });

  it('clear() forgets the address, the name and the choice (dialog closed)', async () => {
    const { model } = await setup();
    model.input = SUB;
    model.name = 'x';
    model.autoUpdate = false;
    model.clear();
    expect(model.input).toBe('');
    expect(model.name).toBe('');
    expect(model.autoUpdate).toBe(true);
    expect(JSON.stringify(model)).not.toContain('MARKER-TOKEN');
  });

  it('a server link still goes through submit() as a server', async () => {
    const { model, store } = await setup();
    model.input = LINK;
    const done = await model.submit();
    expect(done?.server?.name).toBe('Mine');
    expect(store.S.subscriptions).toEqual([]);
  });

  it('an empty submit asks to paste first', async () => {
    const { model } = await setup();
    expect(await model.submit()).toBeNull();
    expect(model.msg.text).toBe('Paste the link or JSON from your provider first.');
  });

  it('an error with a code the app does not know falls back to a generic sentence and never quotes the engine', async () => {
    const { store, toasts } = makeStore();
    await store.init();
    store.addSubscription = async () => {
      throw new BackendError('odd_code', 'A text that quotes https://sub.example.com/MARKER-TOKEN-7');
    };
    const model = createAddServerModel(store, (t) => toasts.push(t));
    model.input = SUB;
    await model.submit();
    expect(model.msg).toEqual({ text: 'Something went wrong.', kind: 'err' });
    expect(JSON.stringify(model.msg)).not.toContain('MARKER-TOKEN');
  });
});
