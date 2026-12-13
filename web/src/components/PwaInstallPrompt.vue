<script setup lang="ts">
import IconMonitorDown from '~icons/lucide/monitor-down';
import { NButton, NModal } from 'naive-ui';
import { onBeforeUnmount, onMounted, ref, watch } from 'vue';

import {
  canInstall,
  dismissInstallPrompt,
  promptInstall,
  shouldAutoShowInstallPrompt,
} from '@/composables/usePwaInstall';

const show = ref(false);
let accepted = false;
let timer: ReturnType<typeof setTimeout> | null = null;

function scheduleAutoShow(): void {
  if (timer) return;
  timer = setTimeout(() => {
    timer = null;
    if (shouldAutoShowInstallPrompt()) show.value = true;
  }, 1400);
}

onMounted(() => {
  if (shouldAutoShowInstallPrompt()) scheduleAutoShow();
});

watch(canInstall, (value) => {
  if (value && shouldAutoShowInstallPrompt()) scheduleAutoShow();
});

onBeforeUnmount(() => {
  if (timer) clearTimeout(timer);
});

function closeWithDismiss(): void {
  dismissInstallPrompt();
  accepted = false;
  show.value = false;
}

function onShowChange(value: boolean): void {
  if (!value && !accepted) dismissInstallPrompt();
  show.value = value;
  if (!value) accepted = false;
}

async function install(): Promise<void> {
  const result = await promptInstall();
  if (result === 'accepted') {
    accepted = true;
    show.value = false;
    return;
  }
  closeWithDismiss();
}
</script>

<template>
  <NModal
    :show="show"
    preset="card"
    title="把 Haven 装到桌面"
    :bordered="false"
    :closable="false"
    :style="{ width: 'min(94vw, 23rem)' }"
    :mask-closable="true"
    :close-on-esc="true"
    @update:show="onShowChange"
    @mask-click="closeWithDismiss"
  >
    <div class="install-body">
      <span class="install-icon"><IconMonitorDown /></span>
      <p>像普通应用一样从桌面或开始菜单打开，窗口更干净，也不用每次找浏览器标签页。</p>
    </div>
    <template #footer>
      <div class="install-actions">
        <NButton size="small" @click="closeWithDismiss">以后再说</NButton>
        <NButton size="small" type="primary" @click="install">安装到桌面</NButton>
      </div>
    </template>
  </NModal>
</template>

<style scoped>
.install-body {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
  align-items: center;
  text-align: center;
}

.install-icon {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 3rem;
  height: 3rem;
  font-size: 1.5rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border: 1px solid var(--h-primary-border);
  border-radius: 0.75rem;
}

.install-body p {
  margin: 0;
  font-size: 0.75rem;
  line-height: 1.65;
  color: var(--h-text-dim);
}

.install-actions {
  display: flex;
  gap: 0.5rem;
  justify-content: center;
}
</style>
