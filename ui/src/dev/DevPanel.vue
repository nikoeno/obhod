<script setup lang="ts">
// DEV ONLY (Ctrl+Shift+D): scenario and data switches for the fake backend. Not in production builds.
import { onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue';
import type { DevFlag, Scenario, SubOutcome } from '../backend/types';
import { useStore } from '../store';
import css from './devpanel.css?inline';

const store = useStore();
const dev = store.backend.dev;
const open = ref(false);

const SCENARIOS: Array<[Scenario, string]> = [
  ['normal', 'Normal'],
  ['no-server', 'No detour server (list is empty, Start works without it)'],
  ['tunnel-missing', 'Detour server cannot be used (Start fails)'],
  ['permission-denied', 'Permission denied on Start'],
  ['needs-setup', 'Linux: one-time setup needed'],
  ['crash', 'Connection drops after a few seconds'],
  ['engine-unreachable', 'Engine not running'],
];
const FLAGS: Array<[DevFlag, string]> = [
  ['warnings', 'Warnings'],
  ['extras', 'Proxy and blocked-by-you sites'],
  ['learning', 'Still learning (no network yet, empty list)'],
  ['unidentified', 'First run: network not identified, sites listed'],
  ['reloadFails', 'Switching server while On fails'],
  ['desyncFailed', 'Problem: the quiet fix could not start (cleared by Restart engine)'],
  ['tunnelFailed', 'Problem: the detour program stopped (cleared by Restart engine)'],
  ['staleActive', 'Subscription update: the provider drops the active server (it becomes stale)'],
];
const OUTCOMES: Array<[SubOutcome, string]> = [
  ['ok', 'Succeeds'],
  ['hold', 'Stays Updating until released'],
  ['network', 'Fails: network'],
  ['tls', 'Fails: tls'],
  ['http_status', 'Fails: http_status'],
  ['too_large', 'Fails: too_large'],
  ['blocked_address', 'Fails: blocked_address'],
  ['encrypted', 'Fails: encrypted'],
  ['format', 'Fails: format'],
  ['empty', 'Fails: empty'],
  ['no_usable', 'Fails: no_usable'],
  ['unknown', 'Fails: a code this version does not know'],
];

const scenario = ref<Scenario>(dev?.scenario() ?? 'normal');
const flags = reactive<Record<DevFlag, boolean>>(dev?.flags() ?? { warnings: false, extras: false, learning: false, unidentified: false, reloadFails: false, desyncFailed: false, tunnelFailed: false, staleActive: false });
const outcome = ref<SubOutcome>(dev?.subOutcome() ?? 'ok');

// A simulated restart clears the problem switches: follow the backend.
watch(
  () => store.S.snapshot,
  () => {
    if (dev) Object.assign(flags, dev.flags());
  },
);

function pick(s: Scenario): void {
  scenario.value = s;
  dev?.setScenario(s);
  if (s === 'engine-unreachable') return;
  void store.refresh();
}
function pickOutcome(o: SubOutcome): void {
  outcome.value = o;
  dev?.setSubOutcome(o);
}
async function sample(n: number): Promise<void> {
  dev?.addSampleSubscription(n);
  await store.refreshSubscriptions();
  await store.refreshServers();
}
function release(): void {
  dev?.releaseHeld();
}
function flag(k: DevFlag, v: boolean): void {
  flags[k] = v;
  dev?.setFlag(k, v);
}

function onKey(e: KeyboardEvent): void {
  if ((e.ctrlKey || e.metaKey) && e.shiftKey && e.key.toLowerCase() === 'd') {
    e.preventDefault();
    open.value = !open.value;
  } else if (e.key === 'Escape' && open.value && !document.querySelector('dialog[open]')) {
    open.value = false;
  }
}
// Constructable stylesheet: the CSS stays inside this dev-only module (it is not in the production CSS bundle).
const sheet = new CSSStyleSheet();
sheet.replaceSync(css);
onMounted(() => {
  document.adoptedStyleSheets = [...document.adoptedStyleSheets, sheet];
  document.addEventListener('keydown', onKey);
});
onBeforeUnmount(() => {
  document.removeEventListener('keydown', onKey);
  document.adoptedStyleSheets = document.adoptedStyleSheets.filter((x) => x !== sheet);
});
</script>

<template>
  <aside v-if="dev && open" class="devpanel" aria-label="Fake backend controls">
    <div class="row"><strong class="grow">Fake backend (dev only)</strong>
      <button class="icon-btn" type="button" aria-label="Close controls" @click="open = false">×</button>
    </div>
    <fieldset>
      <legend>Scenario</legend>
      <label v-for="[id, label] in SCENARIOS" :key="id" class="dev-opt">
        <input type="radio" name="dev-scenario" :value="id" :checked="scenario === id" @change="pick(id)" />{{ label }}
      </label>
    </fieldset>
    <fieldset>
      <legend>Data</legend>
      <label v-for="[k, label] in FLAGS" :key="k" class="dev-opt">
        <input type="checkbox" :checked="flags[k]" @change="flag(k, ($event.target as HTMLInputElement).checked)" />{{ label }}
      </label>
    </fieldset>
    <fieldset>
      <legend>Next subscription update</legend>
      <label v-for="[id, label] in OUTCOMES" :key="id" class="dev-opt">
        <input type="radio" name="dev-outcome" :value="id" :checked="outcome === id" @change="pickOutcome(id)" />{{ label }}
      </label>
      <div class="row">
        <button class="btn small" type="button" @click="release">Finish held updates</button>
        <button class="btn small" type="button" @click="sample(8)">Add sample (8 servers)</button>
        <button class="btn small" type="button" @click="sample(120)">Add sample (120 servers)</button>
      </div>
    </fieldset>
    <p class="muted small">Ctrl+Shift+D toggles this panel.</p>
  </aside>
</template>
