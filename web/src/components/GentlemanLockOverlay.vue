<script setup lang="ts">
import { NButton } from 'naive-ui';
import { nextTick, onMounted, ref } from 'vue';

import IconLock from '~icons/lucide/lock';

import { useGentlemanLock } from '@/composables/useGentlemanLock';

const lock = useGentlemanLock();
const password = ref('');
const error = ref('');
const busy = ref(false);
const inputRef = ref<HTMLInputElement>();

async function submit(): Promise<void> {
  if (!password.value || busy.value) return;
  busy.value = true;
  error.value = '';

  try {
    const ok = await lock.unlock(password.value);
    if (!ok) {
      error.value = '密码不正确';
      password.value = '';
      await nextTick();
      inputRef.value?.focus();
      return;
    }
    password.value = '';
  } finally {
    busy.value = false;
  }
}

onMounted(() => {
  void nextTick(() => inputRef.value?.focus());
});
</script>

<template>
  <div class="lock-overlay" @keydown.stop>
    <div class="lock-card">
      <span class="lock-icon"><IconLock /></span>
      <h2>君子锁</h2>
      <p>输入密码后继续使用桌面</p>

      <input
        ref="inputRef"
        v-model="password"
        class="lock-input"
        :class="{ error }"
        type="password"
        placeholder="君子锁密码"
        autocomplete="off"
        spellcheck="false"
        @keydown.enter.prevent="submit"
      />

      <p v-if="error" class="lock-error">{{ error }}</p>

      <NButton type="primary" size="large" block :loading="busy" @click="submit">解锁</NButton>
    </div>
  </div>
</template>

<style scoped>
.lock-overlay {
  position: fixed;
  inset: 0;
  z-index: 60000;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 1rem;
  background: color-mix(in oklab, var(--h-bg) 88%, transparent);
  backdrop-filter: blur(1.5rem);
}

.lock-card {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
  width: min(92vw, 22rem);
  padding: 1.75rem 1.5rem;
  text-align: center;
  background: var(--h-panel);
  border: 1px solid var(--h-border);
  border-radius: var(--h-radius-lg);
  box-shadow: var(--h-shadow);
}

.lock-icon {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 3rem;
  height: 3rem;
  margin: 0 auto;
  font-size: 1.375rem;
  color: var(--h-on-primary);
  background: linear-gradient(140deg, var(--h-primary), #6366f1);
  border-radius: 0.875rem;
}

h2 {
  margin: 0;
  font-size: 1.0625rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

p {
  margin: 0;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.lock-error {
  color: var(--h-danger);
}

.lock-input {
  width: 100%;
  height: 2.5rem;
  padding: 0 0.75rem;
  font: inherit;
  font-size: 0.875rem;
  color: var(--h-text);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
  outline: none;
}

.lock-input::placeholder {
  color: var(--h-text-dim);
}

.lock-input:focus {
  border-color: var(--h-primary);
}

.lock-input.error {
  border-color: var(--h-danger);
}
</style>
