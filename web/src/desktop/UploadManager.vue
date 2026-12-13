<script setup lang="ts">
import IconAlertCircle from '~icons/lucide/alert-circle';
import IconCheck from '~icons/lucide/check';
import IconChevronDown from '~icons/lucide/chevron-down';
import IconRotateCcw from '~icons/lucide/rotate-ccw';
import IconUpload from '~icons/lucide/upload';
import IconX from '~icons/lucide/x';

import { useUploadStore } from '@/uploads/queue';
import type { UploadTarget, UploadTask } from '@/uploads/types';

const uploads = useUploadStore();

const targetLabels: Record<UploadTarget, string> = {
  file: '文件',
  chat: '聊天',
  music: '音乐',
  'music-video': '歌曲 MV',
  wallpaper: '壁纸',
  image: '图床',
  avatar: '头像',
  'bookmark-icon': '图标',
  sftp: 'SSH',
};

const statusLabels: Record<UploadTask['status'], string> = {
  queued: '排队中',
  uploading: '上传中',
  success: '已完成',
  error: '上传失败',
  canceled: '已取消',
};

function percent(task: UploadTask): number {
  return Math.round(Math.min(1, Math.max(0, task.progress)) * 100);
}

function statusText(task: UploadTask): string {
  if (task.status === 'uploading' && task.phase) return task.phase;
  if (task.status === 'error' && task.error) return task.error;
  return statusLabels[task.status];
}

function formatSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / 1024 / 1024).toFixed(1)} MB`;
  return `${(bytes / 1024 / 1024 / 1024).toFixed(2)} GB`;
}

function runningLabel(): string {
  const running = uploads.activeCount + uploads.waitingCount;
  return running > 0 ? `${running} 个进行中` : `${uploads.tasks.length} 条记录`;
}
</script>

<template>
  <Teleport to="body">
    <Transition name="upload-dock">
      <div v-if="uploads.visible" class="upload-dock">
        <button v-if="!uploads.open" class="upload-pill" @click="uploads.setOpen(true)">
          <span class="pill-icon"><IconUpload /></span>
          <span class="pill-text">
            {{
              uploads.activeCount + uploads.waitingCount > 0
                ? `${uploads.activeCount + uploads.waitingCount} 个上传中`
                : '上传记录'
            }}
          </span>
          <span v-if="uploads.activeCount > 0" class="pill-percent">
            {{ Math.round(uploads.summaryProgress * 100) }}%
          </span>
          <span v-if="uploads.activeCount > 0" class="pill-bar">
            <i :style="{ width: `${Math.round(uploads.summaryProgress * 100)}%` }" />
          </span>
        </button>

        <section v-else class="upload-panel" role="dialog" aria-label="上传队列">
          <header class="upload-head">
            <div class="upload-title">
              <IconUpload />
              <span>上传</span>
              <span class="upload-count">{{ runningLabel() }}</span>
            </div>
            <button class="upload-head-button close" title="收起" @click="uploads.setOpen(false)">
              <IconChevronDown />
            </button>
          </header>

          <div class="upload-list" aria-live="polite">
            <div
              v-for="task in uploads.tasks"
              :key="task.id"
              class="upload-item"
              :data-status="task.status"
            >
              <div class="upload-row">
                <span class="upload-name" :title="task.name">{{ task.name }}</span>

                <span v-if="task.status === 'uploading'" class="upload-percent">
                  {{ percent(task) }}%
                </span>
                <IconCheck v-else-if="task.status === 'success'" class="upload-state success" />
                <IconAlertCircle
                  v-else-if="task.status === 'error'"
                  class="upload-state error"
                  :title="task.error"
                />
                <span v-else-if="task.status === 'canceled'" class="upload-percent muted">
                  已取消
                </span>
                <span v-else class="upload-percent muted">排队</span>

                <button
                  v-if="task.status === 'uploading' || task.status === 'queued'"
                  class="upload-action"
                  title="取消"
                  @click="uploads.cancel(task.id)"
                >
                  <IconX />
                </button>
                <button
                  v-else-if="task.status === 'error' || task.status === 'canceled'"
                  class="upload-action"
                  title="重试"
                  @click="uploads.retry(task.id)"
                >
                  <IconRotateCcw />
                </button>
                <button v-else class="upload-action" title="移除" @click="uploads.remove(task.id)">
                  <IconX />
                </button>
              </div>

              <div class="upload-bar">
                <i
                  :class="{ error: task.status === 'error', success: task.status === 'success' }"
                  :style="{ width: `${task.status === 'queued' ? 0 : percent(task)}%` }"
                />
              </div>

              <div class="upload-meta">
                <span>{{ targetLabels[task.target] }} · {{ formatSize(task.size) }}</span>
                <span class="upload-status" :title="statusText(task)">{{ statusText(task) }}</span>
              </div>
            </div>
          </div>

          <footer class="upload-foot">
            <button
              :disabled="uploads.activeCount + uploads.waitingCount === 0"
              @click="uploads.cancelAll()"
            >
              全部取消
            </button>
            <button :disabled="uploads.finishedCount === 0" @click="uploads.clearFinished()">
              清除已完成
            </button>
          </footer>
        </section>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.upload-dock {
  position: fixed;
  right: 0.75rem;
  bottom: 0.75rem;
  z-index: 8800;
  display: flex;
  justify-content: flex-end;
}

.upload-pill {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  position: relative;
  height: 2.25rem;
  padding: 0 0.625rem;
  overflow: hidden;
  font-family: inherit;
  font-size: 0.6875rem;
  color: var(--h-text);
  cursor: pointer;
  background: color-mix(in oklab, var(--h-surface) 94%, transparent);
  border: 1px solid var(--h-border);
  border-radius: 999rem;
  box-shadow: 0 0.75rem 2rem rgba(0, 0, 0, 0.28);
  backdrop-filter: blur(1rem);
}

.upload-pill:hover {
  border-color: var(--h-primary-border);
}

.pill-icon {
  display: flex;
  color: var(--h-primary);
}

.pill-text {
  white-space: nowrap;
}

.pill-percent {
  color: var(--h-text-dim);
  font-variant-numeric: tabular-nums;
}

.pill-bar {
  position: absolute;
  right: 0;
  bottom: 0;
  left: 0;
  height: 0.125rem;
  background: var(--h-surface-2);
}

.pill-bar i {
  display: block;
  height: 100%;
  background: var(--h-primary);
  transition: width 0.15s ease;
}

.upload-panel {
  display: flex;
  flex-direction: column;
  width: min(24rem, calc(100vw - 1.5rem));
  max-height: min(30rem, calc(100dvh - 4rem));
  overflow: hidden;
  color: var(--h-text);
  background: color-mix(in oklab, var(--h-surface) 96%, transparent);
  border: 1px solid var(--h-border);
  border-radius: 0.875rem;
  box-shadow: 0 1.5rem 4rem rgba(0, 0, 0, 0.35);
  backdrop-filter: blur(1.25rem);
}

.upload-head {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: space-between;
  padding: 0.75rem 0.75rem 0.625rem 0.875rem;
  border-bottom: 1px solid var(--h-border);
}

.upload-title {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  font-size: 0.875rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.upload-title svg {
  color: var(--h-primary);
}

.upload-count {
  font-size: 0.625rem;
  font-weight: 400;
  color: var(--h-text-dim);
}

.upload-head-button {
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

.upload-head-button:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.upload-list {
  flex: 1;
  min-height: 0;
  padding: 0.375rem;
  overflow-y: auto;
}

.upload-item {
  padding: 0.5rem;
  border-radius: 0.5rem;
}

.upload-item:hover {
  background: var(--h-hover);
}

.upload-row {
  display: flex;
  gap: 0.375rem;
  align-items: center;
}

.upload-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  font-size: 0.75rem;
  color: var(--h-text);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.upload-percent {
  flex: none;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  font-variant-numeric: tabular-nums;
}

.upload-percent.muted {
  color: var(--h-text-dim);
}

.upload-state {
  flex: none;
  width: 0.875rem;
  height: 0.875rem;
}

.upload-state.success {
  color: var(--h-success);
}

.upload-state.error {
  color: var(--h-danger);
}

.upload-action {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 1.375rem;
  height: 1.375rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.25rem;
}

.upload-action:hover {
  color: var(--h-text-strong);
  background: var(--h-surface-2);
}

.upload-bar {
  height: 0.25rem;
  margin: 0.375rem 0 0.25rem;
  overflow: hidden;
  background: var(--h-surface-2);
  border-radius: 999rem;
}

.upload-bar i {
  display: block;
  height: 100%;
  background: var(--h-primary);
  transition: width 0.15s ease;
}

.upload-bar i.success {
  background: var(--h-success);
}

.upload-bar i.error {
  background: var(--h-danger);
}

.upload-meta {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  justify-content: space-between;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
}

.upload-status {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.upload-item[data-status='error'] .upload-status {
  color: var(--h-danger);
}

.upload-item[data-status='success'] .upload-status {
  color: var(--h-success);
}

.upload-foot {
  display: flex;
  flex-shrink: 0;
  gap: 0.375rem;
  justify-content: flex-end;
  padding: 0.5rem 0.75rem;
  border-top: 1px solid var(--h-border);
}

.upload-foot button {
  height: 1.625rem;
  padding: 0 0.625rem;
  font-family: inherit;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.upload-foot button:hover:not(:disabled) {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.upload-foot button:disabled {
  cursor: not-allowed;
  opacity: 0.4;
}

.upload-dock-enter-active,
.upload-dock-leave-active {
  transition:
    opacity 0.18s ease,
    transform 0.18s ease;
}

.upload-dock-enter-from,
.upload-dock-leave-to {
  opacity: 0;
  transform: translateY(0.5rem);
}

@media (max-width: 767px) {
  .upload-dock {
    right: 0.5rem;
    bottom: 0.5rem;
    left: 0.5rem;
  }

  .upload-panel {
    width: 100%;
    max-height: 55dvh;
  }
}
</style>
