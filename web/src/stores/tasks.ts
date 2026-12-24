import { acceptHMRUpdate, defineStore } from 'pinia';
import { computed, ref, watch } from 'vue';

import { tasksApi } from '@/api/tasks';
import type { TaskDetail, TaskStatus, TaskView } from '@/types/api';
import { useAuthStore } from './auth';

const ACTIVE: TaskStatus[] = ['queued', 'running'];
const DETAIL_TYPES = new Set([
  'size',
  'library-cleanup',
  'library-trash-cleanup',
  'thumbnail-cleanup',
  'media-import',
]);
const POLL_MS = 1500;

function isActive(task: TaskView): boolean {
  return ACTIVE.includes(task.status);
}

export const useTaskStore = defineStore('tasks', () => {
  const auth = useAuthStore();
  const items = ref<TaskView[]>([]);
  /** 本地保留的任务历史条数跟随后端 limits.tasks.history */
  const taskHistoryLimit = computed(() => auth.runtimeLimits.tasksHistory);
  const details = ref<Record<string, TaskDetail>>({});
  const loaded = ref(false);

  let pollTimer: ReturnType<typeof setInterval> | null = null;
  let polling = false;

  const activeCount = computed(() => items.value.filter(isActive).length);
  const activeTasks = computed(() => items.value.filter(isActive));
  const finishedTasks = computed(() => items.value.filter((task) => !isActive(task)));

  function stopPolling(): void {
    if (pollTimer) clearInterval(pollTimer);
    pollTimer = null;
  }

  async function pollActive(): Promise<void> {
    if (polling) return;
    const active = items.value.filter(isActive);
    if (active.length === 0) {
      stopPolling();
      return;
    }

    polling = true;
    try {
      await Promise.all(
        active.map(async (task) => {
          try {
            const detail = await tasksApi.get(task.id, { silent: true });
            upsert(detail);
            if (detail.hasResult) details.value[detail.id] = detail;
          } catch (error) {
            // 服务重启后临时任务会消失，避免前端永远停在“运行中”
            if ((error as { status?: number }).status === 404) {
              upsert({
                ...task,
                status: 'interrupted',
                detail: '',
                error: '',
                finishedAt: Date.now(),
              });
            }
          }
        }),
      );
    } finally {
      polling = false;
    }
  }

  function ensurePolling(): void {
    if (pollTimer) return;
    pollTimer = setInterval(() => {
      void pollActive();
    }, POLL_MS);
  }

  function upsert(task: TaskView): void {
    const index = items.value.findIndex((item) => item.id === task.id);
    if (index >= 0) {
      const previous = items.value[index];
      // 完成推送可能比接口响应更早到达，旧的“排队中/进行中”快照不能把已结束的状态覆盖回去
      if (previous && isActive(task) && !isActive(previous)) return;
      items.value.splice(index, 1, task);
    } else {
      items.value = [task, ...items.value].slice(0, taskHistoryLimit.value);
    }

    if (isActive(task)) ensurePolling();

    if (
      !task.ephemeral &&
      task.status === 'done' &&
      task.hasResult &&
      DETAIL_TYPES.has(task.type) &&
      !details.value[task.id]
    ) {
      void loadDetail(task.id);
    }
  }

  function receive(task: TaskView): void {
    upsert(task);
  }

  async function load(): Promise<void> {
    try {
      const result = await tasksApi.list();
      const previousActive = items.value.filter(isActive);
      const present = new Set(result.items.map((task) => task.id));
      items.value = result.items;
      loaded.value = true;

      // 服务重启或任务被清理后，旧页面里的运行中状态不能一直卡住
      for (const task of previousActive) {
        if (!present.has(task.id)) {
          upsert({
            ...task,
            status: 'interrupted',
            detail: '',
            error: '',
            finishedAt: Date.now(),
          });
        }
      }

      if (items.value.some(isActive)) ensurePolling();
      else stopPolling();
    } catch {
      // 任务列表加载失败不阻塞桌面
    }
  }

  async function loadDetail(id: string, force = false): Promise<TaskDetail | null> {
    if (!force && details.value[id]) return details.value[id] ?? null;
    try {
      const detail = await tasksApi.get(id);
      details.value[id] = detail;
      return detail;
    } catch {
      return null;
    }
  }

  async function cancel(id: string): Promise<void> {
    try {
      const task = await tasksApi.cancel(id);
      upsert(task);
    } catch {
      await load();
    }
  }

  async function remove(id: string): Promise<void> {
    try {
      await tasksApi.remove(id);
      items.value = items.value.filter((item) => item.id !== id);
      delete details.value[id];
    } catch {
      await load();
    }
  }

  async function clearFinished(): Promise<void> {
    try {
      await tasksApi.clearFinished();
      items.value = items.value.filter(isActive);
      for (const id of Object.keys(details.value)) {
        if (!items.value.some((item) => item.id === id)) delete details.value[id];
      }
      if (items.value.length === 0) stopPolling();
    } catch {
      await load();
    }
  }

  function reset(): void {
    stopPolling();
    items.value = [];
    details.value = {};
    loaded.value = false;
  }

  // 兼容早于轮询逻辑就存在的任务，或在 HMR 后保留的 store 状态
  watch(
    activeCount,
    (count) => {
      if (count > 0) ensurePolling();
      else stopPolling();
    },
    { immediate: true },
  );

  return {
    items,
    details,
    loaded,
    activeCount,
    activeTasks,
    finishedTasks,
    receive,
    load,
    loadDetail,
    cancel,
    remove,
    clearFinished,
    reset,
  };
});

if (import.meta.hot) {
  import.meta.hot.accept(acceptHMRUpdate(useTaskStore, import.meta.hot));
}
