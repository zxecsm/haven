<script setup lang="ts">
import IconActivity from '~icons/lucide/activity';
import IconAlertCircle from '~icons/lucide/alert-circle';
import IconCheck from '~icons/lucide/check';
import IconChevronDown from '~icons/lucide/chevron-down';
import IconX from '~icons/lucide/x';
import { computed, onMounted, ref, watch } from 'vue';

import MarqueeText from '@/components/ui/MarqueeText.vue';
import { useAuthStore } from '@/stores/auth';
import { useRealtimeStore } from '@/stores/realtime';
import { useTaskStore } from '@/stores/tasks';
import type { TaskStatus, TaskView } from '@/types/api';

const tasks = useTaskStore();
const realtime = useRealtimeStore();
const auth = useAuthStore();

const open = ref(false);

const statusLabels: Record<TaskStatus, string> = {
  queued: '排队中',
  running: '进行中',
  done: '已完成',
  error: '失败',
  cancelled: '已取消',
  interrupted: '已中断',
};

const visibleItems = computed(() =>
  tasks.items.filter((task) => !(task.ephemeral && !isActive(task))),
);

const activeCount = computed(() => tasks.activeCount);
const showDock = computed(() => visibleItems.value.length > 0);

function isActive(task: TaskView): boolean {
  return task.status === 'queued' || task.status === 'running';
}

/**
 * 任务进度：优先按字节、其次按文件、最后按条目计算。
 *
 * 删除目录时后端会先做一次限时预扫描：扫得完就有 filesTotal / bytesTotal，
 * 这也是百分比；目录太大时后端放弃扫描，这里自动降级成不确定进度条，
 * 只显示已经删掉的数量，不为了一根进度条多付一遍完整遍历。
 */
function progressOf(task: TaskView): { percent: number | null; ratio: number } {
  const candidates: Array<[number | null, number]> = [
    [task.bytesTotal, task.bytesDone],
    [task.filesTotal, task.filesDone],
    [task.itemsTotal, task.itemsDone],
  ];

  for (const [total, done] of candidates) {
    if (total && total > 0) {
      const ratio = Math.min(1, Math.max(0, done / total));
      return { percent: Math.round(ratio * 100), ratio };
    }
  }

  return { percent: null, ratio: 0 };
}

const rows = computed(() =>
  visibleItems.value.map((task) => ({
    task,
    summary: summary(task),
    message: messageText(task),
    progress: progressOf(task),
  })),
);

function formatSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B';
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / 1024 / 1024).toFixed(1)} MB`;
  return `${(bytes / 1024 / 1024 / 1024).toFixed(2)} GB`;
}

function formatCount(value: number): string {
  return value > 9999 ? value.toLocaleString('zh-CN') : String(value);
}

/**
 * 删除类任务的摘要：有文件级计数就说文件（删除目录时才有），
 * 没有才退回条目数；失败项从任务结果里取，也有可能是数组。
 */
function removedText(task: TaskView, verb: string): string {
  const result = tasks.details[task.id]?.result as { failed?: unknown } | undefined;
  const failed = result?.failed;
  const failedCount = Array.isArray(failed) ? failed.length : Number(failed ?? 0) || 0;

  const parts: string[] = [];
  if (task.filesDone > 0) {
    parts.push(`${formatCount(task.filesDone)} 个文件`);
    if (task.bytesDone > 0) parts.push(formatSize(task.bytesDone));
  } else {
    parts.push(`${formatCount(task.itemsDone)} 项`);
  }
  if (failedCount > 0) parts.push(`${formatCount(failedCount)} 个失败`);

  return `${verb} ${parts.join(' · ')}`;
}

function summary(task: TaskView): string {
  const result = tasks.details[task.id]?.result;
  if (task.status === 'done' && result !== undefined) {
    if (task.type === 'size') {
      const size = result as { size?: number; files?: number };
      return `共 ${formatSize(size.size ?? 0)} · ${formatCount(size.files ?? 0)} 个文件`;
    }
    if (task.type === 'search' && Array.isArray(result)) {
      return `找到 ${formatCount(result.length)} 项`;
    }
    if (task.type === 'media-import') {
      const media = result as {
        kind?: 'music' | 'wallpaper';
        imported?: number;
        duplicates?: number;
        skipped?: number;
        failed?: number;
      };
      const unit = media.kind === 'music' ? '首' : '张';
      const parts = [`已导入 ${formatCount(media.imported ?? 0)} ${unit}`];
      if (media.duplicates) parts.push(`重复 ${formatCount(media.duplicates)} ${unit}`);
      if (media.skipped) parts.push(`跳过 ${formatCount(media.skipped)} 个`);
      if (media.failed) parts.push(`失败 ${formatCount(media.failed)} 个`);
      return parts.join(' · ');
    }
    if (task.type === 'library-cleanup') {
      const cleanup = result as {
        removedRefs?: number;
        removedChatRefs?: number;
        removedBlobs?: number;
        orphanFiles?: number;
        removedDirs?: number;
        movedBytes?: number;
        removedDraftFiles?: number;
        removedRevisionFiles?: number;
        freedContentBytes?: number;
      };
      const parts: string[] = [];
      if (cleanup.removedRefs) parts.push(`${formatCount(cleanup.removedRefs)} 条失效记录`);
      if (cleanup.removedChatRefs)
        parts.push(`聊天附件 ${formatCount(cleanup.removedChatRefs)} 个`);
      if (cleanup.removedBlobs) parts.push(`${formatCount(cleanup.removedBlobs)} 个未使用文件`);
      if (cleanup.orphanFiles) parts.push(`${formatCount(cleanup.orphanFiles)} 个残留文件`);
      if (cleanup.removedDirs) parts.push(`${formatCount(cleanup.removedDirs)} 个空文件夹`);
      const contentFiles = (cleanup.removedDraftFiles ?? 0) + (cleanup.removedRevisionFiles ?? 0);
      if (contentFiles > 0) {
        parts.push(
          `${formatCount(contentFiles)} 个草稿/历史正文 · 释放 ${formatSize(cleanup.freedContentBytes ?? 0)}`,
        );
      }
      return `${parts.length > 0 ? parts.join(' · ') : '没有可清理的内容'} · 待清理 ${formatSize(
        cleanup.movedBytes ?? 0,
      )}`;
    }
    if (task.type === 'thumbnail-cleanup') {
      const cleanup = result as { removedFiles?: number; freedBytes?: number };
      return `${formatCount(cleanup.removedFiles ?? 0)} 个缩略图 · 释放 ${formatSize(
        cleanup.freedBytes ?? 0,
      )}`;
    }
    if (task.type === 'library-trash-cleanup') {
      const cleanup = result as {
        removedDirs?: number;
        removedFiles?: number;
        freedBytes?: number;
      };
      return `${formatCount(cleanup.removedDirs ?? 0)} 个目录 · ${formatCount(
        cleanup.removedFiles ?? 0,
      )} 个文件 · 释放 ${formatSize(cleanup.freedBytes ?? 0)}`;
    }
  }

  switch (task.type) {
    case 'copy':
      return `已复制 ${formatCount(task.filesDone)} 个文件 · ${formatSize(task.bytesDone)}`;
    case 'upload':
    case 'upload-complete':
      return `已上传 ${formatCount(task.filesDone)} 个文件 · ${formatSize(task.bytesDone)}`;
    case 'move':
      return `已移动 ${formatCount(task.itemsDone)} 项`;
    case 'zip':
      return `已压缩 ${formatCount(task.filesDone)} 个文件 · ${formatSize(task.bytesDone)}`;
    case 'unzip':
      return `已解压 ${formatCount(task.filesDone)}${
        task.filesTotal ? ` / ${formatCount(task.filesTotal)}` : ''
      } 个文件`;
    case 'offline':
      return `已下载 ${formatSize(task.bytesDone)}${
        task.bytesTotal ? ` / ${formatSize(task.bytesTotal)}` : ''
      }`;
    case 'trash-empty':
      return removedText(task, '已彻底删除');
    case 'trash':
      return `已移入回收站 ${formatCount(task.itemsDone)} 项`;
    case 'delete':
      return removedText(task, '已删除');
    case 'trash-restore':
      return `已恢复 ${formatCount(task.itemsDone)} 项`;
    case 'trash-purge':
      return removedText(task, '已彻底删除');
    case 'size':
      return `已扫描 ${formatCount(task.filesDone)} 个文件 · ${formatSize(task.bytesDone)}`;
    case 'search':
      return `已扫描 ${formatCount(task.filesDone)} 项`;
    case 'media-import':
      return `已处理 ${formatCount(task.itemsDone)}${
        task.itemsTotal ? ` / ${formatCount(task.itemsTotal)}` : ''
      } 个文件`;
    case 'library-cleanup':
      return `已清理 ${formatCount(task.itemsDone)} 项 · ${formatSize(task.bytesDone)}`;
    case 'thumbnail-cleanup':
      return `已清理 ${formatCount(task.filesDone)} 个缩略图 · ${formatSize(task.bytesDone)}`;
    case 'library-trash-cleanup':
      return removedText(task, '已删除');
    case 'mode':
    case 'chown':
      return `已处理 ${formatCount(task.filesDone)} 项`;
    default:
      return `${formatCount(task.filesDone)} 个文件 · ${formatSize(task.bytesDone)}`;
  }
}

function messageText(task: TaskView): string {
  if (task.status === 'error') return task.error || '任务失败';
  if (task.status === 'interrupted') return '服务重启，任务已中断';
  if (task.status === 'queued') return '等待开始';
  return task.detail;
}

async function cancelAll(): Promise<void> {
  const active = tasks.items.filter(isActive);
  await Promise.all(active.map((task) => tasks.cancel(task.id)));
}

watch(
  () => realtime.lastEvent,
  (event) => {
    if (!event || event.topic !== 'tasks') return;
    const data = event.data as { task?: TaskView };
    if (data.task) tasks.receive(data.task);
  },
);

watch(
  () => realtime.status,
  (status) => {
    if (status === 'open' && auth.user?.id) {
      realtime.send({ t: 'sub', topics: ['tasks'] });
      void tasks.load();
    }
  },
);

// 兼容页面早于任务功能打开、WS 已连接但未订阅 tasks 的情况
onMounted(() => {
  realtime.send({ t: 'sub', topics: ['tasks'] });
});

watch(
  () => auth.user?.id,
  (id) => {
    if (id) void tasks.load();
    else tasks.reset();
  },
  { immediate: true },
);

watch(showDock, (visible) => {
  if (!visible) open.value = false;
});
</script>

<template>
  <Teleport to="body">
    <Transition name="task-dock">
      <div v-if="showDock" class="task-dock">
        <button v-if="!open" class="task-pill" @click="open = true">
          <span class="pill-icon"><IconActivity /></span>
          <span class="pill-text">
            {{ activeCount > 0 ? `${activeCount} 个任务进行中` : '任务记录' }}
          </span>
        </button>

        <section v-else class="task-panel" role="dialog" aria-label="任务中心">
          <header class="task-head">
            <div class="task-title">
              <IconActivity />
              <span>任务</span>
              <span class="task-count">
                {{ activeCount > 0 ? `${activeCount} 个进行中` : `${visibleItems.length} 条记录` }}
              </span>
            </div>
            <button class="task-head-button" title="收起" @click="open = false">
              <IconChevronDown />
            </button>
          </header>

          <div class="task-list" aria-live="polite">
            <div
              v-for="row in rows"
              :key="row.task.id"
              class="task-item"
              :data-status="row.task.status"
            >
              <div class="task-row">
                <MarqueeText class="task-name" mode="hover" :speed="30" :text="row.task.title" />

                <IconCheck v-if="row.task.status === 'done'" class="task-state success" />
                <IconAlertCircle
                  v-else-if="row.task.status === 'error'"
                  class="task-state error"
                  :title="row.task.error"
                />
                <button
                  v-if="isActive(row.task)"
                  class="task-action"
                  title="取消任务"
                  @click="tasks.cancel(row.task.id)"
                >
                  <IconX />
                </button>
                <button
                  v-else
                  class="task-action"
                  title="移除记录"
                  @click="tasks.remove(row.task.id)"
                >
                  <IconX />
                </button>
              </div>

              <MarqueeText
                v-if="row.message"
                class="task-message"
                :class="{ error: row.task.status === 'error' }"
                mode="hover"
                :speed="30"
                :text="row.message"
              />

              <div
                v-if="isActive(row.task)"
                class="task-progress"
                :data-indeterminate="row.progress.percent === null"
                role="progressbar"
                :aria-valuenow="row.progress.percent ?? undefined"
                aria-valuemin="0"
                aria-valuemax="100"
              >
                <span
                  class="task-progress-bar"
                  :style="
                    row.progress.percent === null
                      ? undefined
                      : { width: `${row.progress.percent}%` }
                  "
                />
              </div>

              <div class="task-meta">
                <span>
                  {{ statusLabels[row.task.status]
                  }}<template v-if="isActive(row.task) && row.progress.percent !== null">
                    · {{ row.progress.percent }}%</template
                  >
                </span>
                <span v-if="row.task.status !== 'queued'">{{ row.summary }}</span>
              </div>
            </div>
          </div>

          <footer class="task-foot">
            <button :disabled="activeCount === 0" @click="cancelAll">全部取消</button>
            <button
              :disabled="visibleItems.every((task) => isActive(task))"
              @click="tasks.clearFinished()"
            >
              清除已完成
            </button>
          </footer>
        </section>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.task-dock {
  position: fixed;
  right: 0.75rem;
  bottom: 3.5rem;
  z-index: 8790;
  display: flex;
  justify-content: flex-end;
}

.task-pill {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  height: 2.25rem;
  padding: 0 0.625rem;
  font-family: inherit;
  font-size: 0.6875rem;
  color: var(--h-text);
  cursor: pointer;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 999rem;
  box-shadow: 0 0.75rem 2rem rgba(0, 0, 0, 0.28);
}

.task-pill:hover {
  border-color: var(--h-primary-border);
}

.pill-icon {
  display: flex;
  color: var(--h-primary);
}

.pill-text {
  white-space: nowrap;
}

.task-panel {
  display: flex;
  flex-direction: column;
  width: min(24rem, calc(100vw - 1.5rem));
  max-height: min(28rem, calc(100dvh - 6rem));
  overflow: hidden;
  color: var(--h-text);
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.875rem;
  box-shadow: 0 1.5rem 4rem rgba(0, 0, 0, 0.35);
}

.task-head {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: space-between;
  padding: 0.75rem 0.75rem 0.625rem 0.875rem;
  border-bottom: 1px solid var(--h-border);
}

.task-title {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  font-size: 0.875rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.task-title svg {
  color: var(--h-primary);
}

.task-count {
  font-size: 0.625rem;
  font-weight: 400;
  color: var(--h-text-dim);
}

.task-head-button {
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

.task-head-button:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.task-list {
  flex: 1;
  min-height: 0;
  padding: 0.375rem;
  overflow-y: auto;
}

.task-item {
  padding: 0.5rem;
  border-radius: 0.5rem;
}

.task-item:hover {
  background: var(--h-hover);
}

.task-row {
  display: flex;
  gap: 0.375rem;
  align-items: center;
}

.task-name {
  flex: 1;
  min-width: 0;
  font-size: 0.75rem;
  color: var(--h-text);
}

.task-state {
  flex: none;
  width: 0.875rem;
  height: 0.875rem;
}

.task-state.success {
  color: var(--h-success);
}

.task-state.error {
  color: var(--h-danger);
}

.task-action {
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

.task-action:hover {
  color: var(--h-text-strong);
  background: var(--h-surface-2);
}

.task-message {
  min-width: 0;
  margin-top: 0.25rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.task-message.error {
  color: var(--h-danger);
}

.task-progress {
  position: relative;
  height: 0.1875rem;
  margin-top: 0.375rem;
  overflow: hidden;
  background: var(--h-surface-2);
  border-radius: 999rem;
}

.task-progress-bar {
  display: block;
  width: 0;
  height: 100%;
  background: var(--h-primary);
  border-radius: inherit;
  transition: width 0.3s ease;
}

/* 拿不到总数（目录太大、放弃预扫描）时用滑动条表示"仍在进行" */
.task-progress[data-indeterminate='true'] .task-progress-bar {
  width: 40%;
  animation: task-progress-slide 1.1s ease-in-out infinite;
}

@keyframes task-progress-slide {
  from {
    transform: translateX(-100%);
  }

  to {
    transform: translateX(250%);
  }
}

.task-meta {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  justify-content: space-between;
  margin-top: 0.125rem;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
}

.task-item[data-status='done'] .task-meta span:first-child {
  color: var(--h-success);
}

.task-item[data-status='error'] .task-meta span:first-child {
  color: var(--h-danger);
}

.task-foot {
  display: flex;
  flex-shrink: 0;
  gap: 0.375rem;
  justify-content: flex-end;
  padding: 0.5rem 0.75rem;
  border-top: 1px solid var(--h-border);
}

.task-foot button {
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

.task-foot button:hover:not(:disabled) {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.task-foot button:disabled {
  cursor: not-allowed;
  opacity: 0.4;
}

.task-dock-enter-active,
.task-dock-leave-active {
  transition:
    opacity 0.18s ease,
    transform 0.18s ease;
}

.task-dock-enter-from,
.task-dock-leave-to {
  opacity: 0;
  transform: translateY(0.5rem);
}

@media (max-width: 767px) {
  .task-dock {
    right: 0.5rem;
    bottom: 3.75rem;
    left: 0.5rem;
  }

  .task-panel {
    width: 100%;
    max-height: 50dvh;
  }
}
</style>
