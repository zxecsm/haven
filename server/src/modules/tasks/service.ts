import { env } from '../../config/env.js';
import { getConfig } from '../../config/index.js';
import { nowMs } from '../../utils/time.js';
import { isUlid, ulid } from '../../utils/id.js';
import { logger } from '../../utils/logger.js';
import { publishToUser } from '../../realtime/hub.js';
import { taskRepo, type TaskRow, type TaskRowStatus } from '../../db/repos/task.repo.js';
import { notificationService } from '../notifications/service.js';

export type TaskStatus = TaskRowStatus;
export type TaskApp = 'files' | 'library' | 'system' | string;

/** 每个用户最多同时跑几个重任务，其余排队 */
const MAX_CONCURRENT = 3;
/** 搜索 / 文件夹大小等轻任务同样要有上限，避免被当作压垮磁盘的入口 */
const MAX_LIGHT_CONCURRENT = 2;
/** 内存里保留完成任务的时间；持久化任务另有数据库历史 */
const MEMORY_RETENTION_MS = 10 * 60 * 1000;
/** 搜索、文件夹大小这类临时任务完成后保留一小段时间供前端取结果 */
const EPHEMERAL_RETENTION_MS = 60 * 1000;
const PROGRESS_EMIT_MS = 400;
const PROGRESS_PERSIST_MS = 2000;

export interface TaskView {
  id: string;
  app: TaskApp;
  type: string;
  title: string;
  detail: string;
  status: TaskStatus;
  filesDone: number;
  filesTotal: number | null;
  bytesDone: number;
  bytesTotal: number | null;
  itemsDone: number;
  itemsTotal: number | null;
  error: string;
  hasResult: boolean;
  ephemeral: boolean;
  createdAt: number;
  startedAt: number | null;
  finishedAt: number | null;
}

export interface TaskDetailView extends TaskView {
  result?: unknown;
}

export interface TaskProgressUpdate {
  filesDone?: number;
  filesTotal?: number | null;
  bytesDone?: number;
  bytesTotal?: number | null;
  itemsDone?: number;
  itemsTotal?: number | null;
  detail?: string;
}

export interface TaskAddUpdate {
  files?: number;
  bytes?: number;
  items?: number;
  filesTotal?: number | null;
  bytesTotal?: number | null;
  itemsTotal?: number | null;
  detail?: string;
}

export interface TaskContext {
  signal: AbortSignal;
  /** 绝对覆盖计数（解压/离线下载这种已知总数的场景） */
  set(update: TaskProgressUpdate): void;
  /** 累加计数（复制/扫描这种边做边数的场景） */
  add(update: TaskAddUpdate): void;
}

export class TaskCancelled extends Error {
  constructor() {
    super('任务已取消');
    this.name = 'TaskCancelled';
  }
}

export function throwIfAborted(signal: AbortSignal): void {
  if (signal.aborted) throw new TaskCancelled();
}

interface InternalTask {
  id: string;
  userId: string;
  app: TaskApp;
  type: string;
  title: string;
  detail: string;
  status: TaskStatus;
  filesDone: number;
  filesTotal: number | null;
  bytesDone: number;
  bytesTotal: number | null;
  itemsDone: number;
  itemsTotal: number | null;
  error: string;
  result: unknown;
  hasResult: boolean;
  ephemeral: boolean;
  /** 搜索、大小等交互型轻任务，不占用重任务并发名额 */
  lightweight: boolean;
  createdAt: number;
  startedAt: number | null;
  finishedAt: number | null;
  controller: AbortController;
  runner: (context: TaskContext) => Promise<unknown>;
  emitTimer: NodeJS.Timeout | null;
  persistTimer: NodeJS.Timeout | null;
  retentionTimer: NodeJS.Timeout | null;
}

export interface StartTaskOptions {
  app: TaskApp;
  type: string;
  title: string;
  /** 临时任务（搜索/文件夹大小）：不落库，完成后短时间保留 */
  ephemeral?: boolean;
}

const tasks = new Map<string, InternalTask>();
const queues = new Map<string, string[]>();
const running = new Map<string, Set<string>>();

function toWrite(task: InternalTask) {
  return {
    id: task.id,
    userId: task.userId,
    app: task.app,
    type: task.type,
    title: task.title,
    detail: task.detail,
    status: task.status,
    filesDone: task.filesDone,
    filesTotal: task.filesTotal,
    bytesDone: task.bytesDone,
    bytesTotal: task.bytesTotal,
    itemsDone: task.itemsDone,
    itemsTotal: task.itemsTotal,
    error: task.error,
    result: task.hasResult ? JSON.stringify(task.result ?? null) : null,
    createdAt: task.createdAt,
    startedAt: task.startedAt,
    finishedAt: task.finishedAt,
  };
}

function toView(task: InternalTask): TaskView {
  return {
    id: task.id,
    app: task.app,
    type: task.type,
    title: task.title,
    detail: task.detail,
    status: task.status,
    filesDone: task.filesDone,
    filesTotal: task.filesTotal,
    bytesDone: task.bytesDone,
    bytesTotal: task.bytesTotal,
    itemsDone: task.itemsDone,
    itemsTotal: task.itemsTotal,
    error: task.error,
    hasResult: task.hasResult,
    ephemeral: task.ephemeral,
    createdAt: task.createdAt,
    startedAt: task.startedAt,
    finishedAt: task.finishedAt,
  };
}

function parseResult(raw: string | null): unknown {
  if (!raw) return undefined;
  try {
    return JSON.parse(raw) as unknown;
  } catch {
    return undefined;
  }
}

function rowToView(row: TaskRow): TaskView {
  return {
    id: row.id,
    app: row.app,
    type: row.type,
    title: row.title,
    detail: row.detail,
    status: row.status,
    filesDone: row.files_done,
    filesTotal: row.files_total,
    bytesDone: row.bytes_done,
    bytesTotal: row.bytes_total,
    itemsDone: row.items_done,
    itemsTotal: row.items_total,
    error: row.error,
    hasResult: Boolean(row.result),
    ephemeral: false,
    createdAt: row.created_at,
    startedAt: row.started_at,
    finishedAt: row.finished_at,
  };
}

function rowToDetail(row: TaskRow): TaskDetailView {
  const view = rowToView(row);
  const result = parseResult(row.result);
  return result === undefined ? view : { ...view, result };
}

function emit(task: InternalTask): void {
  publishToUser(task.userId, 'tasks', { task: toView(task) });
}

function flushEmit(task: InternalTask): void {
  if (task.emitTimer) {
    clearTimeout(task.emitTimer);
    task.emitTimer = null;
  }
  try {
    emit(task);
  } catch (error) {
    logger.warn({ err: error, taskId: task.id }, '任务进度推送失败');
  }
}

function persist(task: InternalTask): void {
  if (task.ephemeral) return;
  try {
    taskRepo.update(toWrite(task));
  } catch (error) {
    logger.warn({ err: error, taskId: task.id }, '任务状态写入失败');
  }
}

function flushPersist(task: InternalTask): void {
  if (task.persistTimer) {
    clearTimeout(task.persistTimer);
    task.persistTimer = null;
  }
  persist(task);
}

function touch(task: InternalTask, immediate = false): void {
  if (task.status !== 'running') return;

  if (immediate) {
    flushEmit(task);
    flushPersist(task);
    return;
  }

  if (!task.emitTimer) {
    task.emitTimer = setTimeout(() => {
      task.emitTimer = null;
      flushEmit(task);
    }, PROGRESS_EMIT_MS);
    task.emitTimer.unref();
  }
  if (!task.ephemeral && !task.persistTimer) {
    task.persistTimer = setTimeout(() => {
      task.persistTimer = null;
      persist(task);
    }, PROGRESS_PERSIST_MS);
    task.persistTimer.unref();
  }
}

function applyUpdate(task: InternalTask, update: TaskProgressUpdate): void {
  if (update.filesDone !== undefined) task.filesDone = Math.max(0, update.filesDone);
  if (update.filesTotal !== undefined) task.filesTotal = update.filesTotal;
  if (update.bytesDone !== undefined) task.bytesDone = Math.max(0, update.bytesDone);
  if (update.bytesTotal !== undefined) task.bytesTotal = update.bytesTotal;
  if (update.itemsDone !== undefined) task.itemsDone = Math.max(0, update.itemsDone);
  if (update.itemsTotal !== undefined) task.itemsTotal = update.itemsTotal;
  if (update.detail !== undefined && update.detail !== '') {
    task.detail = update.detail.slice(0, 500);
  }
  touch(task);
}

function createContext(task: InternalTask): TaskContext {
  return {
    signal: task.controller.signal,
    set(update) {
      applyUpdate(task, update);
    },
    add(update) {
      applyUpdate(task, {
        filesDone: task.filesDone + (update.files ?? 0),
        bytesDone: task.bytesDone + (update.bytes ?? 0),
        itemsDone: task.itemsDone + (update.items ?? 0),
        ...(update.filesTotal !== undefined ? { filesTotal: update.filesTotal } : {}),
        ...(update.bytesTotal !== undefined ? { bytesTotal: update.bytesTotal } : {}),
        ...(update.itemsTotal !== undefined ? { itemsTotal: update.itemsTotal } : {}),
        detail: update.detail ?? task.detail,
      });
    },
  };
}

function notifyFailure(task: InternalTask): void {
  if (!isUlid(task.userId)) return;
  try {
    notificationService.push({
      userId: task.userId,
      kind: 'task',
      title: '任务失败',
      body: `${task.title}：${task.error || '未知错误'}`,
      app: 'tasks',
      payload: { taskId: task.id, taskType: task.type },
      refType: 'task',
      refId: task.id,
      dedupeKey: `task-failed:${task.id}`,
    });
  } catch (error) {
    logger.debug({ err: error, taskId: task.id }, '任务失败通知发送失败');
  }
}

function schedule(userId: string): void {
  const active = running.get(userId) ?? new Set<string>();
  running.set(userId, active);
  const queue = queues.get(userId) ?? [];

  while (queue.length > 0) {
    const runningTasks = [...active]
      .map((id) => tasks.get(id))
      .filter((task): task is InternalTask => task?.status === 'running');
    const heavyRunning = runningTasks.filter((task) => !task.lightweight).length;
    const lightRunning = runningTasks.filter((task) => task.lightweight).length;

    // 找到第一个当前有空闲名额的任务类型，避免队首轻任务堵住后面可执行的重任务
    const index = queue.findIndex((id) => {
      const task = tasks.get(id);
      if (!task || task.status !== 'queued') return true;
      return task.lightweight ? lightRunning < MAX_LIGHT_CONCURRENT : heavyRunning < MAX_CONCURRENT;
    });
    if (index < 0) break;

    const [id] = queue.splice(index, 1);
    if (!id) break;
    const task = tasks.get(id);
    if (!task || task.status !== 'queued') continue;
    void start(task, active);
  }

  if (queue.length === 0) queues.delete(userId);
}

function finalize(task: InternalTask, active: Set<string>): void {
  active.delete(task.id);
  running.set(task.userId, active);

  if (task.status === 'running') task.status = 'error';
  task.finishedAt = nowMs();
  task.detail = '';

  flushEmit(task);
  flushPersist(task);
  schedule(task.userId);

  if (task.retentionTimer) clearTimeout(task.retentionTimer);
  const wait = task.ephemeral ? EPHEMERAL_RETENTION_MS : MEMORY_RETENTION_MS;
  task.retentionTimer = setTimeout(() => {
    tasks.delete(task.id);
  }, wait);
  task.retentionTimer.unref();
}

async function start(task: InternalTask, active: Set<string>): Promise<void> {
  if (task.status !== 'queued') return;

  task.status = 'running';
  task.startedAt = nowMs();
  active.add(task.id);
  running.set(task.userId, active);
  flushEmit(task);
  flushPersist(task);

  const context = createContext(task);
  try {
    const result = await task.runner(context);
    if (task.controller.signal.aborted) throw new TaskCancelled();
    task.result = result;
    task.hasResult = result !== undefined;
    task.status = 'done';
  } catch (error) {
    if (task.controller.signal.aborted || error instanceof TaskCancelled) {
      task.status = 'cancelled';
    } else {
      task.status = 'error';
      const raw = error instanceof Error ? error.message : String(error);
      // 不把服务器数据目录的绝对路径暴露给前端
      task.error = raw.split(env.dataDir).join('[data]').slice(0, 1000);
      notifyFailure(task);
    }
  } finally {
    finalize(task, active);
  }
}

export function startTask(
  userId: string,
  options: StartTaskOptions,
  runner: (context: TaskContext) => Promise<unknown>,
): TaskView {
  const ephemeral = options.ephemeral === true;
  const lightweight =
    ephemeral &&
    (options.type === 'search' || options.type === 'search-scan' || options.type === 'size');
  const task: InternalTask = {
    id: ulid(),
    userId,
    app: options.app,
    type: options.type,
    title: options.title,
    detail: '',
    status: 'queued',
    filesDone: 0,
    filesTotal: null,
    bytesDone: 0,
    bytesTotal: null,
    itemsDone: 0,
    itemsTotal: null,
    error: '',
    result: undefined,
    hasResult: false,
    ephemeral,
    lightweight,
    createdAt: nowMs(),
    startedAt: null,
    finishedAt: null,
    controller: new AbortController(),
    runner,
    emitTimer: null,
    persistTimer: null,
    retentionTimer: null,
  };

  tasks.set(task.id, task);
  if (!ephemeral) {
    try {
      taskRepo.insert(toWrite(task));
      taskRepo.trim(userId, getConfig().limits.tasks.history);
    } catch (error) {
      logger.warn({ err: error, taskId: task.id }, '任务记录写入失败');
    }
  }

  // 轻任务不占用重任务名额，但同样受轻任务并发上限约束；统一走队列调度
  const queue = queues.get(userId) ?? [];
  queue.push(task.id);
  queues.set(userId, queue);
  schedule(userId);

  flushEmit(task);
  return toView(task);
}

export function listTasks(userId: string): TaskView[] {
  const merged = new Map<string, TaskView>();
  try {
    for (const row of taskRepo.list(userId, getConfig().limits.tasks.history)) {
      merged.set(row.id, rowToView(row));
    }
  } catch (error) {
    logger.warn({ err: error }, '任务历史读取失败');
  }

  for (const task of tasks.values()) {
    if (task.userId === userId) merged.set(task.id, toView(task));
  }

  return [...merged.values()]
    .sort((a, b) => b.createdAt - a.createdAt)
    .slice(0, getConfig().limits.tasks.history);
}

export function getTask(userId: string, id: string): TaskDetailView | null {
  const task = tasks.get(id);
  if (task && task.userId === userId) {
    const view = toView(task);
    return task.hasResult ? { ...view, result: task.result } : view;
  }

  try {
    const row = taskRepo.find(userId, id);
    return row ? rowToDetail(row) : null;
  } catch (error) {
    logger.warn({ err: error, taskId: id }, '任务详情读取失败');
    return null;
  }
}

export function cancelTask(userId: string, id: string): TaskView | null {
  const task = tasks.get(id);
  if (!task || task.userId !== userId) return null;

  if (task.status === 'queued') {
    const queue = queues.get(userId);
    if (queue) {
      const index = queue.indexOf(id);
      if (index >= 0) queue.splice(index, 1);
      if (queue.length === 0) queues.delete(userId);
    }
    task.status = 'cancelled';
    task.finishedAt = nowMs();
    flushEmit(task);
    flushPersist(task);
    if (task.retentionTimer) clearTimeout(task.retentionTimer);
    task.retentionTimer = setTimeout(() => tasks.delete(task.id), MEMORY_RETENTION_MS);
    task.retentionTimer.unref();
    return toView(task);
  }

  if (task.status === 'running') {
    task.detail = '正在取消…';
    task.controller.abort();
    flushEmit(task);
  }

  return toView(task);
}

/** 停用/删除账号时取消该用户所有排队和运行中的任务 */
export function cancelUserTasks(userId: string): void {
  for (const task of [...tasks.values()]) {
    if (task.userId !== userId) continue;
    if (task.status === 'queued' || task.status === 'running') cancelTask(userId, task.id);
  }
}

function hasPendingTask(userId?: string): boolean {
  for (const task of tasks.values()) {
    if (userId !== undefined && task.userId !== userId) continue;
    if (task.status === 'queued' || task.status === 'running') return true;
  }
  return false;
}

/** 等待某用户的任务停止；超时后返回 false，由调用方决定是否继续清理 */
export async function waitForUserTasks(userId: string, timeoutMs = 3000): Promise<boolean> {
  if (!hasPendingTask(userId)) return true;
  const deadline = Date.now() + timeoutMs;
  return new Promise((resolve) => {
    const check = () => {
      if (!hasPendingTask(userId)) return resolve(true);
      if (Date.now() >= deadline) return resolve(false);
      const timer = setTimeout(check, 50);
      timer.unref();
    };
    check();
  });
}

/** 停止所有后台任务（优雅关闭时使用） */
export async function shutdownTasks(timeoutMs = 5000): Promise<boolean> {
  for (const task of [...tasks.values()]) {
    if (task.status === 'queued' || task.status === 'running') cancelTask(task.userId, task.id);
  }
  if (!hasPendingTask()) return true;
  const deadline = Date.now() + timeoutMs;
  return new Promise((resolve) => {
    const check = () => {
      if (!hasPendingTask()) return resolve(true);
      if (Date.now() >= deadline) return resolve(false);
      const timer = setTimeout(check, 50);
      timer.unref();
    };
    check();
  });
}

export function removeTask(userId: string, id: string): boolean {
  let removed = false;
  const task = tasks.get(id);
  if (task && task.userId === userId) {
    if (task.status === 'queued' || task.status === 'running') return false;
    tasks.delete(id);
    removed = true;
    if (task.retentionTimer) clearTimeout(task.retentionTimer);
  }

  try {
    return taskRepo.remove(userId, id) > 0 || removed;
  } catch (error) {
    logger.warn({ err: error, taskId: id }, '任务删除失败');
    return removed;
  }
}

export function clearFinishedTasks(userId: string): number {
  for (const [id, task] of tasks) {
    if (task.userId !== userId) continue;
    if (task.status === 'queued' || task.status === 'running') continue;
    tasks.delete(id);
    if (task.retentionTimer) clearTimeout(task.retentionTimer);
  }
  try {
    return taskRepo.clearFinished(userId);
  } catch (error) {
    logger.warn({ err: error }, '任务历史清理失败');
    return 0;
  }
}

/** 服务启动时把上次未完成的任务标成中断 */
export function markInterruptedTasks(): number {
  try {
    return taskRepo.markInterrupted(nowMs());
  } catch (error) {
    logger.warn({ err: error }, '中断任务标记失败');
    return 0;
  }
}

/** 仅测试用：清空内存任务（模拟服务重启后的内存状态） */
export function resetTaskMemory(): void {
  for (const task of tasks.values()) {
    if (task.emitTimer) clearTimeout(task.emitTimer);
    if (task.persistTimer) clearTimeout(task.persistTimer);
    if (task.retentionTimer) clearTimeout(task.retentionTimer);
  }
  tasks.clear();
  queues.clear();
  running.clear();
}
