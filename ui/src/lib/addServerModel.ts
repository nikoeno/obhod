// Logic of the Add server dialog (docs/UI.md 5.4), separate from the component so it can be tested.
// The pasted link, JSON or subscription address lives only in this model's `input` while the dialog is
// open: it is sent once, never stored by the UI, and cleared on success and on close.

import { reactive } from 'vue';
import { pages, subscriptionEncrypted } from '../../design/copy';
import type { Server, Subscription } from '../backend/types';
import type { Store } from '../store';
import { subscriptionErrorText } from './errors';
import { serverErrorText, serverText, testResultText } from './serverText';

const add = pages.settings.detour.add;

export type MsgKind = '' | 'info' | 'ok' | 'err';

/**
 * What the pasted text is:
 * - `subscription`: one `https://` address (the Add button then adds a subscription);
 * - `encrypted`: a `happ://crypt` link, which is refused with a fixed sentence and never sent;
 * - `server`: anything else (a share link or JSON, judged by the engine).
 */
export type InputKind = 'empty' | 'server' | 'subscription' | 'encrypted';

export function detectInput(text: string): InputKind {
  const t = text.trim();
  if (!t) return 'empty';
  if (/^happ:\/\/crypt/i.test(t)) return 'encrypted';
  if (/^https:\/\//i.test(t) && !/\s/.test(t)) return 'subscription';
  return 'server';
}

export interface AddOutcome {
  server?: Server;
  subscription?: Subscription;
}

export interface AddServerModel {
  input: string;
  name: string;
  /** Subscription mode only: update automatically (on by default, decision 48). */
  autoUpdate: boolean;
  busy: boolean;
  msg: { text: string; kind: MsgKind };
  /** What `input` is right now; the dialog switches its text, checkbox and buttons on it. */
  readonly kind: InputKind;
  /** Offline check of a server; never closes the dialog. Not offered for a subscription. */
  test(): Promise<void>;
  /** Adds a server. Resolves with it on success (the dialog then closes), `null` otherwise (errors stay inline). */
  add(): Promise<Server | null>;
  /** Adds a subscription (the first update runs in the engine; its result arrives as an event). */
  addSubscription(): Promise<Subscription | null>;
  /** The Add button: a subscription for an `https://` address, else a server. */
  submit(): Promise<AddOutcome | null>;
  /** Forget the pasted text (dialog closed or cancelled). */
  clear(): void;
  /** Hide an old error once the user edits the field. */
  edited(): void;
}

export function createAddServerModel(store: Pick<Store, 'addServer' | 'testServer' | 'addSubscription'>, toast: (t: string) => void): AddServerModel {
  const m: AddServerModel = reactive<AddServerModel>({
    input: '',
    name: '',
    autoUpdate: true,
    busy: false,
    msg: { text: '', kind: '' },
    get kind(): InputKind {
      return detectInput(m.input);
    },
    async test() {
      if (m.busy) return;
      const kind = detectInput(m.input);
      if (kind === 'empty') return say(add.pasteFirst, 'err');
      if (kind === 'encrypted') return say(subscriptionEncrypted, 'err');
      if (kind === 'subscription') return say(add.subTestHidden, 'info');
      m.busy = true;
      say(add.testing, 'info');
      try {
        const r = await store.testServer({ input: m.input });
        say(testResultText(r), r.ok ? 'ok' : 'err');
      } catch (e) {
        say(serverErrorText(e as { code?: string; message?: string }, 'add'), 'err');
      } finally {
        m.busy = false;
      }
    },
    async add() {
      if (m.busy) return null;
      const kind = detectInput(m.input);
      if (kind === 'empty') {
        say(add.pasteFirst, 'err');
        return null;
      }
      if (kind === 'encrypted') {
        say(subscriptionEncrypted, 'err');
        return null;
      }
      m.busy = true;
      say(add.adding, 'info');
      try {
        const server = await store.addServer(m.input, m.name.trim());
        m.input = '';
        m.name = '';
        say('', '');
        toast(serverText.added(server.name));
        return server;
      } catch (e) {
        say(serverErrorText(e as { code?: string; message?: string }, 'add'), 'err');
        return null;
      } finally {
        m.busy = false;
      }
    },
    async addSubscription() {
      if (m.busy) return null; // a double click sends one request
      const kind = detectInput(m.input);
      if (kind === 'empty') {
        say(add.pasteFirst, 'err');
        return null;
      }
      if (kind === 'encrypted') {
        say(subscriptionEncrypted, 'err');
        return null;
      }
      m.busy = true;
      say(add.subAdding, 'info');
      try {
        const sub = await store.addSubscription(m.input.trim(), { name: m.name.trim() || undefined, autoUpdate: m.autoUpdate });
        m.input = '';
        m.name = '';
        m.autoUpdate = true;
        say('', '');
        toast(pages.settings.detour.sub.addedToast);
        return sub;
      } catch (e) {
        say(subscriptionErrorText(e as { code?: string; message?: string }, 'add'), 'err');
        return null;
      } finally {
        m.busy = false;
      }
    },
    async submit() {
      if (m.busy) return null;
      if (detectInput(m.input) === 'subscription') {
        const subscription = await m.addSubscription();
        return subscription ? { subscription } : null;
      }
      const server = await m.add();
      return server ? { server } : null;
    },
    clear() {
      m.input = '';
      m.name = '';
      m.autoUpdate = true;
      say('', '');
    },
    edited() {
      if (m.msg.kind === 'err') say('', '');
    },
  });

  function say(text: string, kind: MsgKind): void {
    m.msg = { text, kind };
  }
  return m;
}
