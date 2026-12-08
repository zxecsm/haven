import { defineStore } from 'pinia';
import { computed, ref, watch } from 'vue';

import { useAuthStore } from '@/stores/auth';
import { uploadAdapters } from './adapters';
import type { UploadOutcome, UploadTarget, UploadTask } from './types';

const MAX_CONCURRENT = 3;
const AUTO_REMOVE_MS = 6000;
const MAX_FINISHED = 100;

export interface EnqueueInput {
  target: UploadTarget;
  file: File;
  meta?: Record<string, unknown>;
  onSuccess?: (result: unknown) => void;
  onError?: (error: Error) => void;
  /** 成功 / 失败 / 取消都会调用，适合收尾 loading 状态 */
  onSettled?: () => void;
}

export interface EnqueueResult {
  id: string;
  done: Promise<UploadOutcome>;
}

export const useUploadStore = defineStore('uploads', () => {
  const auth = useAuthStore();

  const tasks = ref<UploadTask[]>([]);
  const open = ref(false);

  const activeCount = computed(
    () => tasks.value.filter((task) => task.status === 'uploading').length,
  );
  const waitingCount = computed(
    () => tasks.value.filter((task) => task.status === 'queued').length,
  );
  const finishedCount = computed(
    () =>
      tasks.value.filter(
        (task) =>
          task.status === 'success' || task.status === 'error' || task.status === 'canceled',
      ).length,
  );
  const visible = computed(() => tasks.value.length > 0);
  const summaryProgress = computed(() => {
    const running = tasks.value.filter((task) => task.status === 'uploading');
    if (running.length === 0) return 0;
    return running.reduce((sum, task) => sum + task.progress, 0) / running.length;
  });

  const controllers = new Map<string, AbortController>();
  const resolvers = new Map<string, (outcome: UploadOutcome) => void>();
  const handlers = new Map<
    string,
    {
      onSuccess?: (result: unknown) => void;
      onError?: (error: Error) => void;
      onSettled?: () => void;
    }
  >();
  const removalTimers = new Map<string, ReturnType<typeof setTimeout>>();
  let seq = 0;

  function find(id: string): UploadTask | undefined {
    return tasks.value.find((task) => task.id === id);
  }

  function pump(): void {
    while (tasks.value.filter((task) => task.status === 'uploading').length < MAX_CONCURRENT) {
      const next = tasks.value.find((task) => task.status === 'queued');
      if (!next) return;
      void start(next);
    }
  }

  async function start(task: UploadTask): Promise<void> {
    task.status = 'uploading';
    task.progress = 0;
    task.error = '';

    const controller = new AbortController();
    controllers.set(task.id, controller);

    try {
      const result = await uploadAdapters[task.target](task.file, task.meta, {
        signal: controller.signal,
        onProgress: (percent, phase) => {
          task.progress = Math.min(1, Math.max(0, percent));
          if (phase) task.phase = phase;
        },
      });

      task.status = 'success';
      task.progress = 1;
      settle(task, { ok: true, result });
    } catch (error) {
      if (controller.signal.aborted) {
        task.status = 'canceled';
        settle(task, { ok: false, canceled: true });
      } else {
        const normalized = error instanceof Error ? error : new Error(String(error));
        task.status = 'error';
        task.error = normalized.message;
        settle(task, { ok: false, error: normalized });
      }
    } finally {
      controllers.delete(task.id);
      pump();
    }
  }

  function settle(task: UploadTask, outcome: UploadOutcome): void {
    task.phase = '';

    const handler = handlers.get(task.id);
    if (outcome.ok) handler?.onSuccess?.(outcome.result);
    else if (outcome.error) handler?.onError?.(outcome.error);
    handler?.onSettled?.();

    resolvers.get(task.id)?.(outcome);
    resolvers.delete(task.id);

    if (outcome.ok) {
      const timer = setTimeout(() => remove(task.id), AUTO_REMOVE_MS);
      removalTimers.set(task.id, timer);
    }

    trimFinished();
  }

  /** 已结束的记录最多保留 100 条，正在上传和排队的任务不受影响 */
  function trimFinished(): void {
    const finished = tasks.value.filter(
      (task) => task.status === 'success' || task.status === 'error' || task.status === 'canceled',
    );
    const excess = finished.length - MAX_FINISHED;
    if (excess <= 0) return;

    const drop = new Set(finished.slice(-excess).map((task) => task.id));
    tasks.value = tasks.value.filter((task) => !drop.has(task.id));
    for (const id of drop) {
      const timer = removalTimers.get(id);
      if (timer) clearTimeout(timer);
      removalTimers.delete(id);
      resolvers.delete(id);
      handlers.delete(id);
    }
  }

  /** 加入队列；返回的 done 在该任务成功/失败/取消后 resolve */
  function enqueue(input: EnqueueInput): EnqueueResult {
    const id = `upload-${++seq}`;
    const task: UploadTask = {
      id,
      target: input.target,
      file: input.file,
      name: input.file.name || '未命名文件',
      size: input.file.size,
      status: 'queued',
      progress: 0,
      phase: '',
      error: '',
      meta: input.meta ?? {},
      createdAt: Date.now(),
    };

    tasks.value = [task, ...tasks.value];
    open.value = true;
    handlers.set(id, {
      onSuccess: input.onSuccess,
      onError: input.onError,
      onSettled: input.onSettled,
    });

    const done = new Promise<UploadOutcome>((resolve) => resolvers.set(id, resolve));
    pump();

    return { id, done };
  }

  function retry(id: string): void {
    const task = find(id);
    if (!task || task.status === 'uploading' || task.status === 'queued') return;

    const timer = removalTimers.get(id);
    if (timer) {
      clearTimeout(timer);
      removalTimers.delete(id);
    }

    task.status = 'queued';
    task.progress = 0;
    task.error = '';
    task.phase = '';
    open.value = true;
    pump();
  }

  function cancel(id: string): void {
    const task = find(id);
    if (!task) return;

    if (task.status === 'queued') {
      task.status = 'canceled';
      settle(task, { ok: false, canceled: true });
      pump();
      return;
    }

    if (task.status === 'uploading') {
      controllers.get(id)?.abort();
    }
  }

  function remove(id: string): void {
    const task = find(id);
    if (!task || task.status === 'uploading' || task.status === 'queued') return;

    const timer = removalTimers.get(id);
    if (timer) {
      clearTimeout(timer);
      removalTimers.delete(id);
    }
    resolvers.delete(id);
    handlers.delete(id);
    tasks.value = tasks.value.filter((item) => item.id !== id);
  }

  function cancelAll(): void {
    for (const task of [...tasks.value]) {
      if (task.status === 'queued' || task.status === 'uploading') cancel(task.id);
    }
  }

  function clearFinished(): void {
    for (const task of [...tasks.value]) {
      if (task.status === 'success' || task.status === 'error' || task.status === 'canceled') {
        remove(task.id);
      }
    }
  }

  function setOpen(value: boolean): void {
    open.value = value;
  }

  function toggleOpen(): void {
    open.value = !open.value;
  }

  function reset(): void {
    cancelAll();
    for (const timer of removalTimers.values()) clearTimeout(timer);
    removalTimers.clear();
    controllers.clear();
    resolvers.clear();
    handlers.clear();
    tasks.value = [];
    open.value = false;
  }

  watch(
    () => auth.user?.id,
    (userId) => {
      if (!userId) reset();
    },
  );

  return {
    tasks,
    open,
    activeCount,
    waitingCount,
    finishedCount,
    visible,
    summaryProgress,
    enqueue,
    retry,
    cancel,
    remove,
    cancelAll,
    clearFinished,
    setOpen,
    toggleOpen,
    reset,
  };
});
