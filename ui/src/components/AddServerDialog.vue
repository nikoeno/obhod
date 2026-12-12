<script setup lang="ts">
// Add a detour server or a subscription: paste field, optional name, Test (offline, servers only) and Add.
// An https:// address switches the dialog to subscription mode (docs/UI.md 5.4). Errors stay inline.
// The pasted text is only in the model while this dialog exists.
import { computed, onBeforeUnmount, useId } from 'vue';
import { actions, pages, subscriptionEncrypted } from '../../design/copy';
import type { Server } from '../backend/types';
import { createAddServerModel } from '../lib/addServerModel';
import { toast } from '../lib/toast';
import { useStore } from '../store';
import Dialog from './Dialog.vue';

const emit = defineEmits<{ close: [server: Server | null] }>();
const store = useStore();
const model = createAddServerModel(store, toast);
const t = pages.settings.detour.add;
const uid = useId();

const isSub = computed(() => model.kind === 'subscription');
// A `happ://crypt` link is refused as soon as it is pasted, with the fixed sentence.
const shown = computed(() => (model.kind === 'encrypted' ? { text: subscriptionEncrypted, kind: 'err' } : model.msg));

async function add(): Promise<void> {
  const done = await model.submit();
  if (done) emit('close', done.server ?? null);
}

onBeforeUnmount(() => model.clear());
</script>

<template>
  <Dialog :title="t.title" @close="emit('close', null)">
    <div class="form-row">
      <label :for="`${uid}-input`">{{ t.inputLabel }}</label>
      <textarea
        :id="`${uid}-input`"
        v-model="model.input"
        class="field mono"
        rows="5"
        autocomplete="off"
        autocapitalize="off"
        spellcheck="false"
        aria-required="true"
        :aria-invalid="shown.kind === 'err' ? 'true' : undefined"
        :aria-describedby="`${uid}-help ${uid}-msg`"
        @input="model.edited()"
      ></textarea>
      <p :id="`${uid}-help`" class="muted small">{{ t.inputHelp }}</p>
    </div>
    <p v-if="isSub" :id="`${uid}-mode`" class="sub-mode" role="status">{{ t.subMode }}</p>
    <div class="form-row">
      <label :for="`${uid}-name`">{{ t.nameLabel }}</label>
      <input :id="`${uid}-name`" v-model="model.name" type="text" class="field" maxlength="60" autocomplete="off" :aria-describedby="`${uid}-name-help`" />
      <p :id="`${uid}-name-help`" class="muted small">{{ isSub ? t.subNameHelp : t.nameHelp }}</p>
    </div>
    <div v-if="isSub" class="form-row">
      <div class="row">
        <input :id="`${uid}-auto`" v-model="model.autoUpdate" type="checkbox" role="switch" class="switch" :aria-describedby="`${uid}-auto-help`" />
        <label :for="`${uid}-auto`" class="grow">{{ t.autoLabel }}</label>
      </div>
      <p :id="`${uid}-auto-help`" class="muted small">{{ t.autoDisclosure }}</p>
    </div>
    <p :id="`${uid}-msg`" :class="['form-msg', shown.kind]" role="status" aria-live="polite">{{ shown.text }}</p>
    <template #actions>
      <button v-if="!isSub" class="btn" type="button" :disabled="model.busy" @click="model.test()">{{ actions.test }}</button>
      <button class="btn primary" type="button" :disabled="model.busy" @click="add">{{ isSub ? actions.addSubscription : actions.addServer }}</button>
      <button class="btn" type="button" @click="emit('close', null)">{{ actions.cancel }}</button>
    </template>
  </Dialog>
</template>
