<script setup lang="ts">
import { useEventListener } from '@vueuse/core';
import { useMessage } from 'naive-ui';

import IconClipboard from '~icons/lucide/clipboard';
import IconX from '~icons/lucide/x';

import { useClipboardStore } from '@/stores/clipboard';
import { writeClipboardText } from '@/utils/clipboard';

const clipboard = useClipboardStore();
const message = useMessage();

function formatTime(ms: number): string {
  return ms ? new Date(ms).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' }) : '';
}

function dismiss(): void {
  clipboard.dismissIncoming();
}

async function copyIncoming(): Promise<void> {
  if (!clipboard.incoming) return;
  try {
    await writeClipboardText(clipboard.incoming.text);
    message.success('已复制到本机剪贴板');
    dismiss();
  } catch (error) {
    message.error((error as Error).message);
  }
}

useEventListener(window, 'keydown', (event: KeyboardEvent) => {
  if (event.key === 'Escape' && clipboard.incoming) dismiss();
});
</script>

<template>
  <Teleport to="body">
    <Transition name="clip-dialog">
      <div v-if="clipboard.incoming" class="clip-dialog-layer">
        <div class="clip-dialog-backdrop" @click="dismiss" />

        <section class="clip-dialog" role="dialog" aria-modal="true" aria-label="收到的剪贴板">
          <header class="clip-dialog-head">
            <div class="clip-dialog-title">
              <IconClipboard />
              <span
                >剪贴板{{
                  clipboard.incoming.source ? `（来自 ${clipboard.incoming.source}）` : ''
                }}</span
              >
            </div>
            <button class="clip-dialog-close" title="关闭" @click="dismiss">
              <IconX />
            </button>
          </header>

          <textarea
            class="clip-dialog-text"
            readonly
            spellcheck="false"
            :value="clipboard.incoming.text"
          />

          <footer class="clip-dialog-foot">
            <span class="clip-dialog-meta">{{ formatTime(clipboard.incoming.updatedAt) }}</span>
            <div class="clip-dialog-actions">
              <button class="clip-dialog-button" @click="dismiss">关闭</button>
              <button class="clip-dialog-primary" @click="copyIncoming">复制</button>
            </div>
          </footer>
        </section>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.clip-dialog-layer {
  position: fixed;
  inset: 0;
  z-index: 9200;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 1rem;
}

.clip-dialog-backdrop {
  position: absolute;
  inset: 0;
  background: rgba(2, 6, 16, 0.42);
  backdrop-filter: blur(2px);
}

.clip-dialog {
  position: relative;
  display: flex;
  flex-direction: column;
  width: min(28rem, calc(100vw - 2rem));
  max-height: min(32rem, calc(100dvh - 4rem));
  padding: 0.875rem;
  overflow: hidden;
  color: var(--h-text);
  background: color-mix(in oklab, var(--h-surface) 97%, transparent);
  border: 1px solid var(--h-border);
  border-radius: 0.875rem;
  box-shadow: 0 1.75rem 5rem rgba(0, 0, 0, 0.45);
}

.clip-dialog-head {
  display: flex;
  flex-shrink: 0;
  gap: 0.5rem;
  align-items: flex-start;
  justify-content: space-between;
  padding-bottom: 0.625rem;
}

.clip-dialog-title {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  min-width: 0;
  font-size: 0.8125rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.clip-dialog-title svg {
  flex: none;
  color: var(--h-primary);
}

.clip-dialog-title span {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.clip-dialog-close {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.clip-dialog-close:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.clip-dialog-text {
  flex: 1;
  width: 100%;
  min-height: 8rem;
  max-height: 20rem;
  padding: 0.5rem 0.625rem;
  font-family: var(--h-font);
  font-size: 0.75rem;
  line-height: 1.55;
  color: var(--h-text);
  resize: none;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
  outline: none;
}

.clip-dialog-foot {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: space-between;
  padding-top: 0.625rem;
}

.clip-dialog-meta {
  font-size: 0.625rem;
  color: var(--h-text-dim);
  font-variant-numeric: tabular-nums;
}

.clip-dialog-actions {
  display: flex;
  gap: 0.375rem;
}

.clip-dialog-button,
.clip-dialog-primary {
  height: 1.875rem;
  padding: 0 0.875rem;
  font-family: inherit;
  font-size: 0.6875rem;
  cursor: pointer;
  border-radius: 0.4375rem;
}

.clip-dialog-button {
  color: var(--h-text);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
}

.clip-dialog-button:hover {
  background: var(--h-hover);
}

.clip-dialog-primary {
  font-weight: 600;
  color: #fff;
  background: var(--h-primary);
  border: 0;
}

.clip-dialog-primary:hover {
  background: var(--h-primary-hover);
}

.clip-dialog-enter-active,
.clip-dialog-leave-active {
  transition: opacity 0.16s ease;
}

.clip-dialog-enter-active .clip-dialog,
.clip-dialog-leave-active .clip-dialog {
  transition: transform 0.16s ease;
}

.clip-dialog-enter-from,
.clip-dialog-leave-to {
  opacity: 0;
}

.clip-dialog-enter-from .clip-dialog,
.clip-dialog-leave-to .clip-dialog {
  transform: translateY(0.5rem) scale(0.97);
}
</style>
