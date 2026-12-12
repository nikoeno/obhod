<script setup lang="ts">
// Rename a subscription. An empty name goes back to the provider's title (the engine's PATCH rule).
import { ref, useId } from 'vue';
import { actions, pages } from '../../design/copy';
import type { Subscription } from '../backend/types';
import { subscriptionErrorText } from '../lib/errors';
import { fill } from '../lib/format';
import { toast } from '../lib/toast';
import { useStore } from '../store';
import Dialog from './Dialog.vue';

const props = defineProps<{ sub: Subscription }>();
const emit = defineEmits<{ close: [renamed: boolean] }>();
const store = useStore();
const t = pages.settings.detour.sub;
const uid = useId();

const name = ref(props.sub.name);
const busy = ref(false);
const err = ref('');

async function save(): Promise<void> {
  if (busy.value) return;
  busy.value = true;
  err.value = '';
  try {
    const s = await store.editSubscription(props.sub.id, { name: name.value.trim() });
    toast(fill(t.renamedToast, { name: s.name }));
    emit('close', true);
  } catch (e) {
    err.value = subscriptionErrorText(e as { code?: string; message?: string }, 'edit');
  } finally {
    busy.value = false;
  }
}
</script>

<template>
  <Dialog :title="t.renameTitle" @close="emit('close', false)">
    <form class="form-row" @submit.prevent="save">
      <label :for="`${uid}-name`">{{ t.renameField }}</label>
      <input :id="`${uid}-name`" v-model="name" type="text" class="field" maxlength="60" autocomplete="off" :aria-describedby="`${uid}-help ${uid}-msg`" @input="err = ''" />
      <p :id="`${uid}-help`" class="muted small">{{ t.renameHelp }}</p>
    </form>
    <p :id="`${uid}-msg`" :class="['form-msg', err ? 'err' : '']" role="status" aria-live="polite">{{ err }}</p>
    <template #actions>
      <button class="btn" type="button" @click="emit('close', false)">{{ actions.cancel }}</button>
      <button class="btn primary" type="button" :disabled="busy" @click="save">{{ t.save }}</button>
    </template>
  </Dialog>
</template>
