<script setup lang="ts">
import { useEventListener } from '@vueuse/core';
import { useMessage } from 'naive-ui';
import { ref, watch } from 'vue';

import IconClipboard from '~icons/lucide/clipboard';
import IconRefresh from '~icons/lucide/refresh-cw';
import IconX from '~icons/lucide/x';

import { playNotificationSound } from '@/composables/useNotificationSound';
import { useClipboardStore } from '@/stores/clipboard';
import { useNotificationStore } from '@/stores/notifications';
import { useRealtimeStore } from '@/stores/realtime';
import { readClipboardText, writeClipboardText } from '@/utils/clipboard';
import { pageIsHidden, showBrowserAlert } from '@/utils/desktopAlert';
import { notifyPageIcon } from '@/utils/pageIcon';

const CLIPBOARD_PREVIEW_LENGTH = 300;
const clipboard = useClipboardStore();
const notifications = useNotificationStore();
const realtime = useRealtimeStore();
const message = useMessage();

const draft = ref('');
const hint = ref('');
const reading = ref(false);
const textarea = ref<HTMLTextAreaElement>();

function formatTime(ms: number): string {
  if (!ms) return '';
  const date = new Date(ms);
  const now = new Date();
  const sameDay =
    date.getFullYear() === now.getFullYear() &&
    date.getMonth() === now.getMonth() &&
    date.getDate() === now.getDate();

  return sameDay
    ? date.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' })
    : date.toLocaleString('zh-CN', {
        month: '2-digit',
        day: '2-digit',
        hour: '2-digit',
        minute: '2-digit',
      });
}

watch(
  () => clipboard.open,
  (open) => {
    if (!open) {
      hint.value = '';
      return;
    }
    // 托盘浮层互斥，避免两个面板叠在一起
    notifications.closePanel();
    draft.value = clipboard.text;
  },
);

// 面板打开时又收到别的设备发来的内容，直接同步过来（此时用户基本不在编辑）
watch(
  () => clipboard.updatedAt,
  () => {
    if (clipboard.open) draft.value = clipboard.text;
  },
);

function clipboardPreview(text: string): string {
  const single = text.replace(/\s+/g, ' ').trim();
  return single.length > CLIPBOARD_PREVIEW_LENGTH
    ? `${single.slice(0, CLIPBOARD_PREVIEW_LENGTH)}…`
    : single;
}

function handleIncomingClipboard(content: NonNullable<ReturnType<typeof clipboard.receive>>): void {
  if (!pageIsHidden()) {
    clipboard.showIncoming(content);
    playNotificationSound();
    return;
  }

  notifyPageIcon();
  const shown = showBrowserAlert({
    id: `clipboard:${content.updatedAt}`,
    title: content.source ? `剪贴板（${content.source}）` : '剪贴板',
    body: clipboardPreview(content.text),
    icon: '/icons/icon-192.png',
    onClick: () => clipboard.openPanel(),
  });
  if (!shown) playNotificationSound();
}

watch(
  () => realtime.lastEvent,
  (event) => {
    if (!event || event.topic !== 'clipboard') return;
    const content = clipboard.receive(event.data as Parameters<typeof clipboard.receive>[0]);
    if (content) handleIncomingClipboard(content);
  },
);

useEventListener(window, 'keydown', (event: KeyboardEvent) => {
  if (event.key !== 'Escape') return;
  // 接收弹窗在最上层，Escape 先交给它处理
  if (clipboard.incoming) return;
  if (clipboard.open) clipboard.closePanel();
});

async function copyDraft(): Promise<void> {
  try {
    await writeClipboardText(draft.value);
    message.success('已复制到本机剪贴板');
  } catch (error) {
    message.error((error as Error).message);
  }
}

async function sendDraft(): Promise<void> {
  hint.value = '';
  if (!draft.value) {
    hint.value = '内容为空，先输入或粘贴一段文字';
    textarea.value?.focus();
    return;
  }

  try {
    await clipboard.send({ text: draft.value });
    message.success('已发送剪贴板');
  } catch (error) {
    message.error((error as Error).message);
  }
}

async function sendLocal(): Promise<void> {
  if (reading.value) return;
  hint.value = '';
  reading.value = true;

  let text = '';
  try {
    text = await readClipboardText();
  } catch {
    hint.value = '当前浏览器无法读取系统剪贴板，请把内容粘贴到输入框后发送';
    textarea.value?.focus();
    return;
  } finally {
    reading.value = false;
  }

  if (!text) {
    hint.value = '系统剪贴板是空的，请手动输入后发送';
    textarea.value?.focus();
    return;
  }

  draft.value = text;
  try {
    await clipboard.send({ text });
    message.success('已发送剪贴板');
  } catch (error) {
    message.error((error as Error).message);
  }
}
</script>

<template>
  <Teleport to="body">
    <Transition name="clip-panel">
      <div v-if="clipboard.open" class="clip-layer">
        <div class="clip-backdrop" @click="clipboard.closePanel()" />

        <section class="clip-panel" role="dialog" aria-label="剪贴板">
          <header class="clip-head">
            <div class="clip-title">
              <IconClipboard />
              <span>剪贴板</span>
            </div>

            <div class="clip-actions">
              <button
                class="clip-action"
                title="刷新"
                :disabled="clipboard.loading"
                @click="clipboard.load()"
              >
                <IconRefresh />
              </button>
              <button class="clip-action close" title="关闭" @click="clipboard.closePanel()">
                <IconX />
              </button>
            </div>
          </header>

          <div class="clip-meta">
            <span class="clip-source">{{ clipboard.source || '本机' }}</span>
            <span v-if="clipboard.updatedAt" class="clip-time">
              {{ formatTime(clipboard.updatedAt) }}
            </span>
          </div>

          <textarea
            ref="textarea"
            v-model="draft"
            class="clip-text"
            spellcheck="false"
            placeholder="还没有剪贴板内容，先在本机复制一段文字再点发送"
          />

          <p v-if="hint" class="clip-hint">{{ hint }}</p>

          <div class="clip-buttons">
            <button class="clip-button" :disabled="!draft" @click="copyDraft">复制</button>
            <button class="clip-button" :disabled="!draft || clipboard.sending" @click="sendDraft">
              发送输入框内容
            </button>
          </div>

          <button class="clip-primary" :disabled="clipboard.sending || reading" @click="sendLocal">
            {{ reading ? '读取中…' : clipboard.sending ? '发送中…' : '发送本机剪贴板' }}
          </button>

          <footer class="clip-foot">仅保留最新一条 · 上限 {{ clipboard.maxMb }}MB</footer>
        </section>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.clip-layer {
  position: fixed;
  inset: var(--h-taskbar) 0 0 0;
  z-index: 9100;
}

.clip-backdrop {
  position: absolute;
  inset: 0;
  background: rgba(2, 6, 16, 0.18);
}

.clip-panel {
  position: absolute;
  top: 0.75rem;
  right: 0.75rem;
  display: flex;
  flex-direction: column;
  width: min(24rem, calc(100vw - 1.5rem));
  max-height: min(34rem, calc(100dvh - var(--h-taskbar) - 1.5rem));
  padding: 0.75rem;
  overflow: hidden;
  color: var(--h-text);
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.875rem;
  box-shadow: 0 1.5rem 4rem rgba(0, 0, 0, 0.35);
  transform-origin: top right;
}

.clip-head {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: space-between;
  padding: 0 0 0.5rem;
}

.clip-title {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  font-size: 0.875rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.clip-title svg {
  color: var(--h-primary);
}

.clip-actions {
  display: flex;
  gap: 0.125rem;
  align-items: center;
}

.clip-action {
  display: flex;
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

.clip-action:hover:not(:disabled) {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.clip-action:disabled {
  cursor: not-allowed;
  opacity: 0.35;
}

.clip-meta {
  display: flex;
  flex-shrink: 0;
  gap: 0.5rem;
  align-items: center;
  justify-content: space-between;
  padding: 0 0.125rem 0.5rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.clip-source {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.clip-time {
  flex: none;
  font-variant-numeric: tabular-nums;
}

.clip-text {
  width: 100%;
  min-height: 7.5rem;
  max-height: 16rem;
  padding: 0.5rem 0.625rem;
  font-family: var(--h-font);
  font-size: 0.75rem;
  line-height: 1.55;
  color: var(--h-text);
  resize: vertical;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
  outline: none;
}

.clip-text:focus {
  border-color: var(--h-primary-border);
  box-shadow: 0 0 0 2px var(--h-primary-soft);
}

.clip-hint {
  margin: 0.375rem 0 0;
  font-size: 0.625rem;
  line-height: 1.4;
  color: var(--h-warning);
}

.clip-buttons {
  display: flex;
  flex-shrink: 0;
  gap: 0.375rem;
  margin-top: 0.5rem;
}

.clip-button {
  flex: 1;
  height: 1.875rem;
  font-family: inherit;
  font-size: 0.6875rem;
  color: var(--h-text);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.4375rem;
}

.clip-button:hover:not(:disabled) {
  background: var(--h-hover);
}

.clip-button:disabled {
  cursor: not-allowed;
  opacity: 0.4;
}

.clip-primary {
  flex-shrink: 0;
  height: 2rem;
  margin-top: 0.375rem;
  font-family: inherit;
  font-size: 0.75rem;
  font-weight: 600;
  color: #fff;
  cursor: pointer;
  background: var(--h-primary);
  border: 0;
  border-radius: 0.5rem;
}

.clip-primary:hover:not(:disabled) {
  background: var(--h-primary-hover);
}

.clip-primary:disabled {
  cursor: not-allowed;
  opacity: 0.6;
}

.clip-foot {
  flex-shrink: 0;
  padding-top: 0.5rem;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  text-align: center;
}

.clip-panel-enter-active,
.clip-panel-leave-active {
  transition: opacity 0.18s ease;
}

.clip-panel-enter-active .clip-panel,
.clip-panel-leave-active .clip-panel {
  transition: transform 0.18s ease;
}

.clip-panel-enter-from,
.clip-panel-leave-to {
  opacity: 0;
}

.clip-panel-enter-from .clip-panel,
.clip-panel-leave-to .clip-panel {
  transform: translateY(-0.5rem) scale(0.98);
}

@media (max-width: 767px) {
  .clip-panel {
    top: 0.5rem;
    right: 0.5rem;
    width: calc(100vw - 1rem);
  }
}
</style>
