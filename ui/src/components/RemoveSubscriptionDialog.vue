<script setup lang="ts">
// Remove a subscription and its servers, with a confirmation. While one of its servers is in use and the app is
// connected the dialog only says to stop first (the engine would answer `busy`).
import { actions, pages } from '../../design/copy';
import type { Subscription } from '../backend/types';
import { subscriptionErrorText } from '../lib/errors';
import { fill } from '../lib/format';
import { removeText } from '../lib/subscriptionModel';
import { toast } from '../lib/toast';
import { useStore } from '../store';
import Dialog from './Dialog.vue';

const props = defineProps<{ sub: Subscription }>();
const emit = defineEmits<{ close: [removed: boolean] }>();
const store = useStore();
const t = pages.settings.detour.sub;

const text = removeText(props.sub, store.S.servers, store.S.state === 'connected');

async function remove(): Promise<void> {
  try {
    await store.removeSubscription(props.sub.id);
    toast(fill(t.removedToast, { name: props.sub.name }));
    emit('close', true);
  } catch (e) {
    toast(subscriptionErrorText(e as { code?: string; message?: string }, 'remove'));
    emit('close', false);
  }
}
</script>

<template>
  <Dialog :title="text.title" @close="emit('close', false)">
    <p>{{ text.body }}</p>
    <template #actions>
      <template v-if="text.mustStop">
        <button class="btn primary" type="button" @click="emit('close', false)">{{ actions.close }}</button>
      </template>
      <template v-else>
        <button class="btn" type="button" @click="emit('close', false)">{{ actions.cancel }}</button>
        <button class="btn danger" type="button" @click="remove">{{ t.remove }}</button>
      </template>
    </template>
  </Dialog>
</template>
