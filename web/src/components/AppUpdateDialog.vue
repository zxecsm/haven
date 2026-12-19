<script setup lang="ts">
import IconRefreshCw from '~icons/lucide/refresh-cw';
import { NButton, NModal } from 'naive-ui';
import { computed, ref } from 'vue';

import { useRealtimeStore } from '@/stores/realtime';

const realtime = useRealtimeStore();
/** 用户点过「稍后」的构建 ID；出现更新的构建时会再次弹出 */
const dismissedFor = ref<string | null>(null);

const show = computed(
  () => realtime.updateAvailable && dismissedFor.value !== realtime.updateBuildId,
);

function later(): void {
  dismissedFor.value = realtime.updateBuildId;
}

function refresh(): void {
  window.location.reload();
}
</script>

<template>
  <NModal
    :show="show"
    preset="card"
    title="Haven 有新版本"
    :bordered="false"
    :closable="false"
    :style="{ width: 'min(94vw, 25rem)' }"
    :mask-closable="false"
    :close-on-esc="true"
    @update:show="(value) => !value && later()"
  >
    <div class="update-body">
      <span class="update-icon"><IconRefreshCw /></span>
      <div class="update-text">
        <p>Haven 已经收拾好了新版本，刷新页面就能用上。</p>
        <p class="update-hint">如果正在编辑内容，请先保存再刷新。</p>
      </div>
    </div>
    <template #footer>
      <div class="update-actions">
        <NButton size="small" @click="later">稍后</NButton>
        <NButton size="small" type="primary" @click="refresh">立即刷新</NButton>
      </div>
    </template>
  </NModal>
</template>

<style scoped>
.update-body {
  display: flex;
  gap: 0.875rem;
  align-items: flex-start;
}

.update-icon {
  display: flex;
  flex: 0 0 auto;
  align-items: center;
  justify-content: center;
  width: 2.75rem;
  height: 2.75rem;
  font-size: 1.375rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border: 1px solid var(--h-primary-border);
  border-radius: 0.75rem;
}

.update-text {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
  min-width: 0;
}

.update-text p {
  margin: 0;
  font-size: 0.8125rem;
  line-height: 1.6;
  color: var(--h-text);
}

.update-text .update-hint {
  font-size: 0.75rem;
  color: var(--h-text-dim);
}

.update-actions {
  display: flex;
  gap: 0.5rem;
  justify-content: flex-end;
}
</style>
