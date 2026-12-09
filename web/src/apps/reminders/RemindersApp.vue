<script setup lang="ts">
import { useElementSize } from '@vueuse/core';
import IconPlus from '~icons/lucide/plus';
import { NButton, NDatePicker, NForm, NInput, useMessage } from 'naive-ui';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { useDirtyForm } from '@/composables/useDirtyForm';
import { computed, nextTick, onBeforeUnmount, onMounted, provide, reactive, ref, watch } from 'vue';

import CatEmpty from '@/components/CatEmpty.vue';
import ListSkeleton from '@/components/ListSkeleton.vue';
import SelectionBar from '@/components/SelectionBar.vue';
import TopProgress from '@/components/TopProgress.vue';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';

import { remindersApi, type ReminderBatchAction, type ReminderScope } from '@/api/reminders';
import { useClock } from '@/composables/useClock';
import { useRealtimeStore } from '@/stores/realtime';
import { useRemindersIntentStore } from '@/stores/remindersIntent';
import type { Reminder } from '@/types/api';
import ReminderRow from './ReminderRow.vue';

interface ListState {
  items: Reminder[];
  cursor: string | null;
  hasMore: boolean;
  loading: boolean;
  loadingMore: boolean;
  loaded: boolean;
  stale: boolean;
  scrollTop: number;
  viewport: number;
  selected: string[];
  anchorId: string | null;
}

interface ChunkView {
  key: number;
  visible: boolean;
  height: number;
  items: Reminder[];
}

interface RemindersRealtimeEvent {
  kind:
    | 'reminder-created'
    | 'reminder-updated'
    | 'reminder-deleted'
    | 'reminder-bulk'
    | 'reminder-cleared';
  reminder?: Reminder;
  ids?: string[];
  action?: ReminderBatchAction;
  doneAt?: number | null;
  pinned?: boolean;
  removed?: number;
  counts?: { pending: number; done: number };
}

const PAGE_SIZE = 50;
const CHUNK_SIZE = 50;
const ROW_HEIGHT = 66;
const MAX_SELECT = 200;

const message = useMessage();
const dialog = useSafeDialog();
const now = useClock();
provide('reminderNow', now);
const realtime = useRealtimeStore();
const intentStore = useRemindersIntentStore();

const appRef = ref<HTMLElement | null>(null);
const scrollRef = ref<HTMLElement | null>(null);
const { width: appWidth } = useElementSize(appRef);
const { height: scrollHeight } = useElementSize(scrollRef);
const compactAdd = computed(() => appWidth.value > 0 && appWidth.value < 420);

function emptyList(): ListState {
  return {
    items: [],
    cursor: null,
    hasMore: false,
    loading: false,
    loadingMore: false,
    loaded: false,
    stale: false,
    scrollTop: 0,
    viewport: 0,
    selected: [],
    anchorId: null,
  };
}

const lists = reactive<Record<ReminderScope, ListState>>({
  pending: emptyList(),
  done: emptyList(),
});
const activeTab = ref<ReminderScope>('pending');
const activeList = computed(() => lists[activeTab.value]);
const counts = reactive({ pending: 0, done: 0 });
let countsVersion = 0;

const quickText = ref('');
const quickDue = ref<number | null>(null);

const editOpen = ref(false);
const editing = ref<Reminder | null>(null);
const editTitle = ref('');
const editNote = ref('');
const editDue = ref<number | null>(null);

const editGuard = useDirtyForm(
  () => [editTitle.value, editNote.value, editDue.value],
  () => {
    editOpen.value = false;
  },
  '待办内容已经修改，关闭后不会保留。',
);
const { closeNow: closeReminderNow, confirmMaskClose: confirmReminderMask } = editGuard;

const highlightId = ref<string | null>(null);
let highlightTimer: ReturnType<typeof setTimeout> | null = null;
let focusing = false;
let savingEditId: string | null = null;

const batchActions = computed(() => {
  if (activeTab.value === 'done') {
    return [
      { key: 'uncomplete' as const, label: '恢复', danger: false },
      { key: 'delete' as const, label: '删除', danger: true },
    ];
  }
  return [
    { key: 'complete' as const, label: '完成', danger: false },
    { key: 'pin' as const, label: '置顶', danger: false },
    { key: 'unpin' as const, label: '取消置顶', danger: false },
    { key: 'delete' as const, label: '删除', danger: true },
  ];
});

const activeChunks = computed(() => buildChunks(activeList.value));

function sortTime(item: Reminder): number {
  return item.dueAt ?? item.remindAt ?? Number.MAX_SAFE_INTEGER;
}

function comparePending(a: Reminder, b: Reminder): number {
  if (a.pinned !== b.pinned) return a.pinned ? -1 : 1;
  const dueA = sortTime(a);
  const dueB = sortTime(b);
  if (dueA !== dueB) return dueA - dueB;
  if (a.createdAt !== b.createdAt) return b.createdAt - a.createdAt;
  return a.id < b.id ? -1 : a.id > b.id ? 1 : 0;
}

function compareDone(a: Reminder, b: Reminder): number {
  const doneA = a.doneAt ?? 0;
  const doneB = b.doneAt ?? 0;
  if (doneA !== doneB) return doneB - doneA;
  return a.id < b.id ? -1 : a.id > b.id ? 1 : 0;
}

function compareFor(scope: ReminderScope) {
  return scope === 'pending' ? comparePending : compareDone;
}

function sortList(scope: ReminderScope): void {
  lists[scope].items.sort(compareFor(scope));
}

function scrollElement(): HTMLElement | null {
  return scrollRef.value;
}

interface ScrollAnchor {
  scope: ReminderScope;
  id: string | null;
  offset: number;
  scrollTop: number;
}

/** 记录视口第一条待办，更新数据后保持视觉位置 */
function captureAnchor(scope: ReminderScope = activeTab.value): ScrollAnchor | null {
  const element = scrollElement();
  const state = lists[scope];
  if (!element || activeTab.value !== scope) return null;

  const firstIndex = Math.floor(state.scrollTop / ROW_HEIGHT);
  const item = state.items[firstIndex];
  return {
    scope,
    id: item?.id ?? null,
    offset: item ? firstIndex * ROW_HEIGHT - state.scrollTop : 0,
    scrollTop: state.scrollTop,
  };
}

async function restoreAnchor(anchor: ScrollAnchor | null): Promise<void> {
  if (!anchor || activeTab.value !== anchor.scope) return;
  await nextTick();

  const element = scrollElement();
  if (!element) return;
  const state = lists[anchor.scope];
  state.viewport = element.clientHeight;

  let target = anchor.scrollTop;
  if (anchor.id) {
    const index = state.items.findIndex((item) => item.id === anchor.id);
    if (index >= 0) target = index * ROW_HEIGHT - anchor.offset;
  }

  const max = Math.max(0, state.items.length * ROW_HEIGHT - element.clientHeight);
  target = Math.min(Math.max(0, target), max);
  state.scrollTop = target;
  element.scrollTop = target;
}

function buildChunks(state: ListState): ChunkView[] {
  const total = state.items.length;
  if (total === 0) return [];

  const firstIndex = Math.floor(state.scrollTop / ROW_HEIGHT);
  const lastIndex = Math.floor(
    (state.scrollTop + Math.max(state.viewport, ROW_HEIGHT)) / ROW_HEIGHT,
  );
  const firstChunk = Math.max(0, Math.floor(firstIndex / CHUNK_SIZE) - 1);
  const lastChunk = Math.floor(lastIndex / CHUNK_SIZE) + 1;
  const chunkCount = Math.ceil(total / CHUNK_SIZE);
  const chunks: ChunkView[] = [];

  for (let index = 0; index < chunkCount; index += 1) {
    const start = index * CHUNK_SIZE;
    const length = Math.min(CHUNK_SIZE, total - start);
    const visible = index >= firstChunk && index <= lastChunk;
    chunks.push({
      key: index,
      visible,
      height: length * ROW_HEIGHT,
      items: visible ? state.items.slice(start, start + length) : [],
    });
  }
  return chunks;
}

function insertIfInWindow(scope: ReminderScope, item: Reminder): void {
  const state = lists[scope];
  if (!state.loaded) return;
  if (state.items.some((entry) => entry.id === item.id)) return;

  const compare = compareFor(scope);
  let low = 0;
  let high = state.items.length;
  while (low < high) {
    const mid = (low + high) >> 1;
    if (compare(state.items[mid]!, item) <= 0) low = mid + 1;
    else high = mid;
  }

  // 超出已加载窗口时只更新计数，等“加载更多”再出现
  if (low < state.items.length || !state.hasMore) {
    state.items.splice(low, 0, item);
  }
}

function removeFromList(scope: ReminderScope, id: string): void {
  const state = lists[scope];
  const index = state.items.findIndex((item) => item.id === id);
  if (index >= 0) state.items.splice(index, 1);
  if (state.selected.includes(id)) {
    state.selected = state.selected.filter((item) => item !== id);
  }
  if (state.anchorId === id) state.anchorId = null;
}

function replaceInList(scope: ReminderScope, item: Reminder): void {
  const state = lists[scope];
  const index = state.items.findIndex((entry) => entry.id === item.id);
  if (index >= 0) state.items.splice(index, 1, item);
}

/* ============================== 多端同步 ============================== */

const refreshTimers: Partial<Record<ReminderScope, ReturnType<typeof setTimeout>>> = {};

function removeItemOnly(scope: ReminderScope, id: string): void {
  const state = lists[scope];
  const index = state.items.findIndex((item) => item.id === id);
  if (index >= 0) state.items.splice(index, 1);
}

function removeSelection(scope: ReminderScope, ids: Set<string>): void {
  const state = lists[scope];
  state.selected = state.selected.filter((id) => !ids.has(id));
  if (state.anchorId && ids.has(state.anchorId)) state.anchorId = null;
}

function closeDeletedEdit(ids: Set<string>): void {
  if (!editOpen.value || !editing.value || !ids.has(editing.value.id)) return;
  editOpen.value = false;
  editing.value = null;
  message.info('正在编辑的待办已在其他设备删除');
}

function scheduleListRefresh(scope: ReminderScope): void {
  const existing = refreshTimers[scope];
  if (existing) clearTimeout(existing);
  lists[scope].stale = true;
  refreshTimers[scope] = setTimeout(() => {
    refreshTimers[scope] = undefined;
    if (activeTab.value === scope) void loadPage(scope, true);
  }, 250);
}

function syncEditingFromRemote(reminder: Reminder): void {
  const editingItem = editing.value;
  if (!editOpen.value || !editingItem || editingItem.id !== reminder.id) return;

  // 自己保存触发的回声，等保存响应关闭弹窗即可
  if (savingEditId === reminder.id) {
    editing.value = reminder;
    return;
  }

  const untouched =
    editTitle.value === editingItem.title &&
    editNote.value === editingItem.note &&
    editDue.value === editingItem.dueAt;

  editing.value = reminder;
  if (untouched) {
    editTitle.value = reminder.title;
    editNote.value = reminder.note;
    editDue.value = reminder.dueAt;
  } else {
    message.info('该待办已在其他设备更新，保存会覆盖远端修改');
  }
}

function relocateReminder(reminder: Reminder): void {
  const id = reminder.id;
  const wasPending = lists.pending.items.some((item) => item.id === id);
  const wasDone = lists.done.items.some((item) => item.id === id);

  removeItemOnly('pending', id);
  removeItemOnly('done', id);

  const target: ReminderScope = reminder.doneAt ? 'done' : 'pending';
  if (wasPending && target !== 'pending') removeSelection('pending', new Set([id]));
  if (wasDone && target !== 'done') removeSelection('done', new Set([id]));

  if (lists[target].loaded) insertIfInWindow(target, reminder);
}

function removeReminders(ids: string[]): void {
  const affected = new Set(ids);
  removeSelection('pending', affected);
  removeSelection('done', affected);
  for (const id of affected) {
    removeItemOnly('pending', id);
    removeItemOnly('done', id);
  }
  closeDeletedEdit(affected);
}

function applyBulk(
  action: ReminderBatchAction,
  ids: string[],
  doneAt: number | null | undefined,
  pinned: boolean | undefined,
): void {
  const affected = new Set(ids);

  if (action === 'delete') {
    removeReminders(ids);
    return;
  }

  if (action === 'pin' || action === 'unpin') {
    const value = pinned ?? action === 'pin';
    for (const scope of ['pending', 'done'] as const) {
      lists[scope].items = lists[scope].items.map((item) =>
        affected.has(item.id) ? { ...item, pinned: value } : item,
      );
    }
    sortList('pending');
    if (editing.value && affected.has(editing.value.id)) {
      editing.value = { ...editing.value, pinned: value };
    }
    return;
  }

  const from: ReminderScope = action === 'complete' ? 'pending' : 'done';
  const to: ReminderScope = action === 'complete' ? 'done' : 'pending';
  const nextDoneAt = action === 'complete' ? (doneAt ?? Date.now()) : null;

  const moved: Reminder[] = [];
  lists[from].items = lists[from].items.filter((item) => {
    if (!affected.has(item.id)) return true;
    moved.push({ ...item, doneAt: nextDoneAt });
    return false;
  });
  removeSelection(from, affected);

  if (lists[to].loaded) {
    for (const item of moved) insertIfInWindow(to, item);
  }

  if (editing.value && affected.has(editing.value.id)) {
    editing.value = { ...editing.value, doneAt: nextDoneAt };
  }

  // 本地缺少部分条目时无法确定它们在目标列表中的位置，刷新目标列表
  if (moved.length < ids.length && lists[to].loaded) scheduleListRefresh(to);
}

function handleRemindersEvent(event: RemindersRealtimeEvent): void {
  const anchor = captureAnchor();

  if (event.counts) {
    countsVersion += 1;
    counts.pending = event.counts.pending;
    counts.done = event.counts.done;
  }

  if (event.kind === 'reminder-created' || event.kind === 'reminder-updated') {
    if (event.reminder) {
      syncEditingFromRemote(event.reminder);
      relocateReminder(event.reminder);
    }
  } else if (event.kind === 'reminder-deleted') {
    if (event.ids) removeReminders(event.ids);
  } else if (event.kind === 'reminder-bulk' && event.action && event.ids) {
    applyBulk(event.action, event.ids, event.doneAt, event.pinned);
  } else if (event.kind === 'reminder-cleared') {
    lists.done.items = [];
    lists.done.selected = [];
    lists.done.anchorId = null;
    lists.done.stale = false;
    if (editing.value?.doneAt) {
      editOpen.value = false;
      editing.value = null;
    }
  }

  void restoreAnchor(anchor);
}

async function resyncReminders(): Promise<void> {
  await loadSummary();
  const scope = activeTab.value;
  if (lists[scope].loaded) await loadPage(scope, true);
  const other: ReminderScope = scope === 'pending' ? 'done' : 'pending';
  if (lists[other].loaded) lists[other].stale = true;
}

let remindersHadOpened = realtime.status === 'open';

watch(
  () => realtime.lastEvent,
  (event) => {
    if (!event || event.topic !== 'reminders') return;
    const data = event.data as RemindersRealtimeEvent | null;
    if (!data || typeof data.kind !== 'string') return;
    handleRemindersEvent(data);
  },
);

watch(
  () => realtime.status,
  (status) => {
    if (status !== 'open') return;
    if (remindersHadOpened) void resyncReminders();
    remindersHadOpened = true;
  },
);

async function loadSummary(): Promise<void> {
  try {
    const result = await remindersApi.summary();
    counts.pending = result.pending;
    counts.done = result.done;
  } catch (error) {
    message.error((error as Error).message);
  }
}

const inflight: Record<ReminderScope, Promise<void> | null> = {
  pending: null,
  done: null,
};

async function runLoad(scope: ReminderScope, reset: boolean): Promise<void> {
  const state = lists[scope];
  if (reset || !state.loaded) state.loading = true;
  else state.loadingMore = true;

  try {
    const page = await remindersApi.page(scope, {
      limit: PAGE_SIZE,
      cursor: reset ? null : state.cursor,
    });

    if (reset || !state.loaded) {
      state.items = page.items;
      state.loaded = true;
      state.stale = false;
      state.selected = [];
      state.anchorId = null;
      state.scrollTop = 0;
      const element = scrollElement();
      if (element && activeTab.value === scope) element.scrollTop = 0;
    } else {
      const seen = new Set(state.items.map((item) => item.id));
      for (const item of page.items) {
        if (seen.has(item.id)) continue;
        state.items.push(item);
        seen.add(item.id);
      }
    }

    state.cursor = page.nextCursor;
    state.hasMore = Boolean(page.nextCursor);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    state.loading = false;
    state.loadingMore = false;
    inflight[scope] = null;
  }

  await nextTick();
  maybeFill(scope);
}

function loadPage(scope: ReminderScope, reset = false): Promise<void> {
  const current = inflight[scope];
  if (current) return current;

  const state = lists[scope];
  if (!reset && state.loaded && !state.hasMore) return Promise.resolve();

  const task = runLoad(scope, reset);
  inflight[scope] = task;
  return task;
}

function maybeFill(scope: ReminderScope): void {
  const state = lists[scope];
  const element = scrollElement();
  if (!element || activeTab.value !== scope) return;
  state.viewport = element.clientHeight;
  if (!state.hasMore || state.loading || state.loadingMore) return;
  if (element.scrollHeight <= element.clientHeight + ROW_HEIGHT * 2) {
    void loadPage(scope);
  }
}

function onScroll(): void {
  const scope = activeTab.value;
  const state = lists[scope];
  const element = scrollElement();
  if (!element) return;

  state.scrollTop = element.scrollTop;
  state.viewport = element.clientHeight;

  if (
    state.hasMore &&
    !state.loading &&
    !state.loadingMore &&
    element.scrollTop + element.clientHeight >= element.scrollHeight - ROW_HEIGHT * 5
  ) {
    void loadPage(scope);
  }
}

async function switchTab(scope: ReminderScope): Promise<void> {
  if (activeTab.value === scope) return;

  const element = scrollElement();
  if (element) lists[activeTab.value].scrollTop = element.scrollTop;

  activeTab.value = scope;
  const state = lists[scope];

  if (!state.loaded || state.stale) {
    await loadPage(scope, true);
  }

  await nextTick();
  if (element) {
    state.viewport = element.clientHeight;
    element.scrollTop = state.scrollTop;
  }
  maybeFill(scope);
}

function isSelected(item: Reminder): boolean {
  return activeList.value.selected.includes(item.id);
}

function selectRange(state: ListState, fromId: string, toId: string): void {
  const ids = state.items.map((item) => item.id);
  const from = ids.indexOf(fromId);
  const to = ids.indexOf(toId);
  if (from < 0 || to < 0) return;

  const start = Math.min(from, to);
  const end = Math.max(from, to);
  let range = ids.slice(start, end + 1);
  if (range.length > MAX_SELECT) {
    range = range.slice(0, MAX_SELECT);
    message.warning(`一次最多选择 ${MAX_SELECT} 项`);
  }
  state.selected = range;
}

function onSelect(item: Reminder, event: MouseEvent): void {
  const state = activeList.value;

  if (event.shiftKey && state.anchorId) {
    selectRange(state, state.anchorId, item.id);
    return;
  }

  if (state.selected.includes(item.id)) {
    state.selected = state.selected.filter((id) => id !== item.id);
    state.anchorId = item.id;
    return;
  }

  if (state.selected.length >= MAX_SELECT) {
    message.warning(`一次最多选择 ${MAX_SELECT} 项`);
    return;
  }

  state.selected = [...state.selected, item.id];
  state.anchorId = item.id;
}

function clearSelection(): void {
  const state = activeList.value;
  state.selected = [];
  state.anchorId = null;
}

async function runBatch(action: ReminderBatchAction): Promise<void> {
  if (action === 'delete') {
    const count = activeList.value.selected.length;
    if (count === 0) return;
    dialog.warning({
      title: '批量删除',
      content: `选中的 ${count} 项待办将被删除。`,
      positiveText: '删除',
      negativeText: '取消',
      onPositiveClick: () => {
        void performBatch('delete');
      },
    });
    return;
  }
  await performBatch(action);
}

async function performBatch(action: ReminderBatchAction): Promise<void> {
  const scope = activeTab.value;
  const state = lists[scope];
  const ids = [...state.selected];
  if (ids.length === 0) return;

  const anchor = captureAnchor(scope);
  const idSet = new Set(ids);
  const countsAtStart = countsVersion;
  try {
    const result = await remindersApi.batch(action, ids);
    clearSelection();

    if (action === 'delete') {
      state.items = state.items.filter((item) => !idSet.has(item.id));
      if (countsVersion === countsAtStart) {
        if (scope === 'pending') counts.pending = Math.max(0, counts.pending - result.affected);
        else counts.done = Math.max(0, counts.done - result.affected);
      }
      const other = scope === 'pending' ? lists.done : lists.pending;
      other.items = other.items.filter((item) => !idSet.has(item.id));
      other.selected = other.selected.filter((id) => !idSet.has(id));
    } else if (action === 'complete') {
      state.items = state.items.filter((item) => !idSet.has(item.id));
      if (countsVersion === countsAtStart) {
        counts.pending = Math.max(0, counts.pending - result.affected);
        counts.done += result.affected;
      }
      lists.done.stale = true;
      lists.done.selected = lists.done.selected.filter((id) => !idSet.has(id));
    } else if (action === 'uncomplete') {
      state.items = state.items.filter((item) => !idSet.has(item.id));
      if (countsVersion === countsAtStart) {
        counts.done = Math.max(0, counts.done - result.affected);
        counts.pending += result.affected;
      }
      lists.pending.stale = true;
      lists.pending.selected = lists.pending.selected.filter((id) => !idSet.has(id));
    } else {
      const pinned = action === 'pin';
      state.items = state.items.map((item) => (idSet.has(item.id) ? { ...item, pinned } : item));
      sortList(scope);
    }

    void restoreAnchor(anchor);
    await nextTick();
    maybeFill(scope);
  } catch (error) {
    message.error((error as Error).message);
  }
}

async function toggle(item: Reminder): Promise<void> {
  const from: ReminderScope = item.doneAt ? 'done' : 'pending';
  const to: ReminderScope = item.doneAt ? 'pending' : 'done';
  const optimistic: Reminder = {
    ...item,
    doneAt: item.doneAt ? null : Date.now(),
    updatedAt: Date.now(),
  };
  const anchor = captureAnchor();

  removeFromList(from, item.id);
  if (lists[to].loaded) insertIfInWindow(to, optimistic);
  if (from === 'pending') counts.pending = Math.max(0, counts.pending - 1);
  else counts.done = Math.max(0, counts.done - 1);
  if (to === 'pending') counts.pending += 1;
  else counts.done += 1;
  void restoreAnchor(anchor);

  try {
    const updated = await remindersApi.toggle(item.id);
    removeFromList(to, item.id);
    if (lists[to].loaded) insertIfInWindow(to, updated);
  } catch (error) {
    removeFromList(to, item.id);
    if (lists[from].loaded) insertIfInWindow(from, item);
    if (from === 'pending') counts.pending += 1;
    else counts.done += 1;
    if (to === 'pending') counts.pending = Math.max(0, counts.pending - 1);
    else counts.done = Math.max(0, counts.done - 1);
    message.error((error as Error).message);
  }
}

async function togglePin(item: Reminder): Promise<void> {
  const scope: ReminderScope = item.doneAt ? 'done' : 'pending';
  const optimistic: Reminder = { ...item, pinned: !item.pinned, updatedAt: Date.now() };
  const anchor = captureAnchor();

  removeFromList(scope, item.id);
  insertIfInWindow(scope, optimistic);
  void restoreAnchor(anchor);

  try {
    const updated = await remindersApi.update(item.id, { pinned: !item.pinned });
    removeFromList(scope, item.id);
    insertIfInWindow(scope, updated);
  } catch (error) {
    removeFromList(scope, item.id);
    insertIfInWindow(scope, item);
    message.error((error as Error).message);
  }
}

/** 第一行作为标题，其余行作为备注；保留内部换行 */
function splitQuickText(input: string): { title: string; note: string } | null {
  const text = input.replace(/\r\n?/g, '\n').trim();
  if (!text) return null;

  const lines = text.split('\n');
  const index = lines.findIndex((line) => line.trim().length > 0);
  if (index < 0) return null;

  const firstLine = lines[index];
  if (!firstLine) return null;

  const first = firstLine.trim();
  const title = first.slice(0, 200);
  const overflow = first.slice(200);
  const rest = [...lines.slice(0, index), ...lines.slice(index + 1)];
  const note = [overflow, ...rest].join('\n').trim().slice(0, 2000);
  return { title, note };
}

async function quickAdd(): Promise<void> {
  const content = splitQuickText(quickText.value);
  if (!content) {
    message.warning('请输入内容');
    return;
  }

  try {
    const countsAtStart = countsVersion;
    const created = await remindersApi.create({
      title: content.title,
      note: content.note,
      dueAt: quickDue.value,
    });
    const anchor = captureAnchor();
    insertIfInWindow('pending', created);
    if (countsVersion === countsAtStart) counts.pending += 1;
    void restoreAnchor(anchor);
    quickText.value = '';
    quickDue.value = null;
  } catch (error) {
    message.error((error as Error).message);
  }
}

function openEdit(item: Reminder): void {
  editing.value = item;
  editTitle.value = item.title;
  editNote.value = item.note;
  editDue.value = item.dueAt;
  editOpen.value = true;
  editGuard.markClean();
}

function clearCompleted(): void {
  if (counts.done === 0) return;
  dialog.warning({
    title: '清空已完成',
    content: `将删除全部 ${counts.done} 条已完成待办，此操作不可恢复。`,
    positiveText: '清空',
    negativeText: '取消',
    onPositiveClick: async () => {
      const anchor = captureAnchor();
      try {
        const result = await remindersApi.clearCompleted();
        lists.done.items = [];
        lists.done.selected = [];
        lists.done.anchorId = null;
        counts.done = 0;
        void restoreAnchor(anchor);
        message.success(`已清空 ${result.removed} 条已完成待办`);
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}
async function saveEdit(): Promise<void> {
  const item = editing.value;
  if (!item) return;

  const title = editTitle.value.trim();
  if (!title) {
    message.warning('标题不能为空');
    return;
  }

  const note = editNote.value;
  const dueAt = editDue.value;
  const scope: ReminderScope = item.doneAt ? 'done' : 'pending';
  const orderChanged = dueAt !== item.dueAt;
  const optimistic: Reminder = {
    ...item,
    title,
    note,
    dueAt,
    updatedAt: Date.now(),
  };
  const anchor = captureAnchor(scope);

  savingEditId = item.id;
  closeReminderNow();
  if (orderChanged) {
    removeFromList(scope, item.id);
    insertIfInWindow(scope, optimistic);
  } else {
    replaceInList(scope, optimistic);
  }
  editing.value = optimistic;
  void restoreAnchor(anchor);

  try {
    const updated = await remindersApi.update(item.id, { title, note, dueAt });
    if (orderChanged) {
      removeFromList(scope, item.id);
      insertIfInWindow(scope, updated);
    } else {
      replaceInList(scope, updated);
    }
    editing.value = updated;
  } catch (error) {
    removeFromList(scope, item.id);
    if (orderChanged) insertIfInWindow(scope, item);
    else replaceInList(scope, item);
    editing.value = item;
    message.error((error as Error).message);
  } finally {
    savingEditId = null;
  }
}

function remove(item: Reminder): void {
  dialog.warning({
    title: '删除待办',
    content: `「${item.title}」将被删除。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      const countsAtStart = countsVersion;
      try {
        await remindersApi.remove(item.id);
        const anchor = captureAnchor();
        removeFromList('pending', item.id);
        removeFromList('done', item.id);
        if (countsVersion === countsAtStart) {
          if (item.doneAt) counts.done = Math.max(0, counts.done - 1);
          else counts.pending = Math.max(0, counts.pending - 1);
        }
        void restoreAnchor(anchor);
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

function onMenu(item: Reminder, key: string | number): void {
  if (key === 'edit') openEdit(item);
  else if (key === 'delete') remove(item);
  else if (key === 'uncomplete') void toggle(item);
}

async function focusIntent(): Promise<void> {
  const intent = intentStore.intent;
  if (!intent?.id || focusing) return;

  focusing = true;
  try {
    if (activeTab.value !== 'pending') {
      const element = scrollElement();
      if (element) lists[activeTab.value].scrollTop = element.scrollTop;
      activeTab.value = 'pending';
      await nextTick();
    }

    if (!lists.pending.loaded) await loadPage('pending', true);

    let index = lists.pending.items.findIndex((item) => item.id === intent.id);
    let attempts = 0;
    while (index < 0 && lists.pending.hasMore && attempts < 10) {
      await loadPage('pending');
      index = lists.pending.items.findIndex((item) => item.id === intent.id);
      attempts += 1;
    }

    if (index >= 0) {
      const target = Math.max(
        0,
        index * ROW_HEIGHT - (scrollElement()?.clientHeight ?? lists.pending.viewport) / 2,
      );
      lists.pending.scrollTop = target;
      await nextTick();
      const element = scrollElement();
      if (element) element.scrollTop = target;

      await nextTick();
      highlightId.value = intent.id;
      if (highlightTimer) clearTimeout(highlightTimer);
      highlightTimer = setTimeout(() => {
        highlightId.value = null;
        highlightTimer = null;
      }, 2200);
    }

    intentStore.consume(intent.token);
  } finally {
    focusing = false;
  }
}

watch(scrollHeight, (height) => {
  activeList.value.viewport = height;
  if (height > 0) maybeFill(activeTab.value);
});

watch(
  () => [intentStore.intent?.token, lists.pending.items.length, lists.pending.loaded] as const,
  () => {
    void nextTick(focusIntent);
  },
  { immediate: true },
);

onMounted(() => {
  void loadSummary();
  void loadPage('pending', true);
});

onBeforeUnmount(() => {
  if (highlightTimer) clearTimeout(highlightTimer);
  for (const timer of Object.values(refreshTimers)) {
    if (timer) clearTimeout(timer);
  }
});
</script>

<template>
  <div ref="appRef" class="reminders-app">
    <div class="tabs" role="tablist" aria-label="待办筛选">
      <button
        class="tab"
        :class="{ active: activeTab === 'pending' }"
        role="tab"
        :aria-selected="activeTab === 'pending'"
        @click="switchTab('pending')"
      >
        未完成
        <span class="tab-count">{{ counts.pending }}</span>
      </button>
      <button
        class="tab"
        :class="{ active: activeTab === 'done' }"
        role="tab"
        :aria-selected="activeTab === 'done'"
        @click="switchTab('done')"
      >
        已完成
        <span class="tab-count">{{ counts.done }}</span>
      </button>
      <button
        v-if="activeTab === 'done' && counts.done > 0"
        class="tab-action"
        @click="clearCompleted"
      >
        清空已完成
      </button>
    </div>

    <div v-if="activeTab === 'pending'" class="quick">
      <NInput
        v-model:value="quickText"
        type="textarea"
        :autosize="{ minRows: 1, maxRows: 5 }"
        :maxlength="2200"
        class="quick-input"
        placeholder="添加待办，第一行为标题，其余为备注…"
      />
      <div class="quick-foot">
        <NDatePicker
          v-model:value="quickDue"
          type="datetime"
          size="small"
          clearable
          :show-second="false"
          class="date-picker"
          title="截止时间（可选）"
        />
        <div class="quick-foot-actions">
          <span v-if="!compactAdd" class="quick-hint">第一行为标题，其余为备注</span>
          <NButton
            type="primary"
            size="small"
            class="add-btn"
            :class="{ compact: compactAdd }"
            title="添加待办"
            @click="quickAdd"
          >
            <template #icon><IconPlus /></template>
            <span v-if="!compactAdd">添加</span>
          </NButton>
        </div>
      </div>
    </div>

    <SelectionBar
      v-if="activeList.selected.length"
      :count="activeList.selected.length"
      :show-select-all="false"
      class="batch-host"
      @clear="clearSelection"
    >
      <NButton
        v-for="action in batchActions"
        :key="action.key"
        size="tiny"
        :type="action.danger ? 'error' : 'default'"
        :ghost="action.danger"
        @click="runBatch(action.key)"
      >
        {{ action.label }}
      </NButton>
    </SelectionBar>

    <div ref="scrollRef" class="content" @scroll.passive="onScroll">
      <TopProgress :active="activeList.loading && activeList.items.length > 0" />
      <ListSkeleton
        v-if="activeList.loading && !activeList.items.length"
        variant="list"
        :count="8"
      />
      <CatEmpty
        v-else-if="!activeList.items.length"
        :text="activeTab === 'pending' ? '还没有待办，今天想完成什么？' : '还没有已完成的待办'"
        :hint="activeTab === 'pending' ? '猫也在等你的第一件事' : '完成的事情会出现在这里'"
      />
      <template v-else>
        <template v-for="chunk in activeChunks" :key="chunk.key">
          <div v-if="chunk.visible" class="todo-chunk">
            <ReminderRow
              v-for="item in chunk.items"
              :key="item.id"
              :item="item"
              :selected="isSelected(item)"
              :highlighted="highlightId === item.id"
              @toggle="toggle"
              @pin="togglePin"
              @select="onSelect"
              @menu="onMenu"
            />
          </div>
          <div v-else class="todo-spacer" :style="{ height: `${chunk.height}px` }"></div>
        </template>
        <p v-if="activeList.loadingMore" class="hint">加载中…</p>
      </template>
    </div>

    <FormDialog
      :show="editOpen"
      title="编辑待办"
      width="md"
      @mask-click="confirmReminderMask"
      @esc="closeReminderNow"
      @update:show="(value) => !value && closeReminderNow()"
    >
      <NForm label-placement="top" size="small">
        <FormField label="标题">
          <NInput v-model:value="editTitle" :maxlength="200" />
        </FormField>
        <FormField label="备注">
          <NInput
            v-model:value="editNote"
            type="textarea"
            :maxlength="2000"
            :autosize="{ minRows: 3, maxRows: 6 }"
          />
        </FormField>
        <FormField
          label="截止时间（可选）"
          hint="有截止时间的待办会在到点时收到通知；完成或删除后不再提醒。"
        >
          <NDatePicker
            v-model:value="editDue"
            type="datetime"
            clearable
            :show-second="false"
            class="date-picker-wide"
          />
        </FormField>
      </NForm>
      <template #footer>
        <FormActions @cancel="closeReminderNow()" @submit="saveEdit" />
      </template>
    </FormDialog>
  </div>
</template>

<style scoped>
.reminders-app {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  background: var(--h-surface);
}

.summary {
  margin-left: auto;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.done-count {
  opacity: 0.7;
}

.quick {
  display: flex;
  flex-shrink: 0;
  flex-direction: column;
  gap: 0.5rem;
  padding: 0.625rem 0.75rem;
  border-bottom: 1px solid var(--h-border);
}

.quick-input {
  width: 100%;
}

.quick-foot {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem;
  align-items: center;
}

.quick-foot-actions {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  margin-left: auto;
}

.quick-hint {
  font-size: 0.625rem;
  color: var(--h-text-dim);
  white-space: nowrap;
}

.date-picker {
  flex: 0 0 10rem;
  width: 10rem;
  min-width: 0;
}

.date-picker :deep(.n-input),
.date-picker-wide :deep(.n-input) {
  width: 100%;
}

.date-picker-wide {
  width: 100%;
  min-width: 0;
  max-width: 18rem;
}

.content {
  position: relative;
  flex: 1;
  min-height: 0;
  padding: 0.75rem;
  overflow-y: auto;
}

.hint {
  padding: 2rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
}

.todo-list {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
}

.todo {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  min-height: 2.75rem;
  padding: 0.375rem 0.5rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
  transition:
    border-color 0.15s ease,
    background 0.15s ease;
}

.todo.pinned {
  border-color: var(--h-primary-border);
}

.todo.done {
  opacity: 0.55;
}

.todo.done .todo-title {
  text-decoration: line-through;
}

.todo.highlight {
  border-color: var(--h-primary);
  box-shadow: 0 0 0 1px var(--h-primary-border);
  background: var(--h-primary-soft);
}

.check {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.375rem;
  height: 1.375rem;
  color: var(--h-on-primary);
  cursor: pointer;
  background: transparent;
  border: 1.5px solid var(--h-border-strong);
  border-radius: 50%;
}

.check.checked {
  background: var(--h-primary);
  border-color: var(--h-primary);
}

.todo-main {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
}

.todo-title {
  overflow: hidden;
  font-size: 0.8125rem;
  color: var(--h-text);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.todo-note {
  overflow: hidden;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.due-chip {
  flex-shrink: 0;
  padding: 0.0625rem 0.375rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 999rem;
  font-variant-numeric: tabular-nums;
}

.due-chip.soon {
  color: var(--h-warning);
  border-color: color-mix(in oklab, var(--h-warning) 40%, transparent);
}

.due-chip.overdue {
  color: var(--h-danger);
  border-color: color-mix(in oklab, var(--h-danger) 40%, transparent);
}

.due-chip.done {
  color: var(--h-text-dim);
  text-decoration: line-through;
}

.actions {
  display: flex;
  flex-shrink: 0;
  gap: 0.0625rem;
  opacity: 0;
}

.todo:hover .actions {
  opacity: 1;
}

.act {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.375rem;
  height: 1.375rem;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.25rem;
}

.act:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.act.on {
  color: var(--h-warning);
}

.act.danger:hover {
  color: var(--h-danger);
  background: color-mix(in oklab, var(--h-danger) 14%, transparent);
}

.form {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
}

.form label {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.form-tip {
  margin: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.dialog-actions {
  display: flex;
  gap: 0.5rem;
  justify-content: flex-end;
}

@media (max-width: 700px) {
  .due-chip {
    display: none;
  }
}

@media (hover: none) {
  .actions {
    opacity: 1;
  }
}
</style>

<style scoped>
.tabs {
  display: flex;
  flex-shrink: 0;
  gap: 0.25rem;
  align-items: center;
  padding: 0.5rem 0.75rem 0;
  border-bottom: 1px solid var(--h-border);
}

.tab {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  padding: 0.4375rem 0.75rem;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-bottom: 2px solid transparent;
  border-radius: 0.375rem 0.375rem 0 0;
}

.tab:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.tab.active {
  font-weight: 600;
  color: var(--h-primary);
  border-bottom-color: var(--h-primary);
}

.tab-count {
  padding: 0 0.375rem;
  font-size: 0.625rem;
  line-height: 1.125rem;
  color: var(--h-text-dim);
  background: var(--h-surface-2);
  border-radius: 999rem;
  font-variant-numeric: tabular-nums;
}

.tab.active .tab-count {
  color: var(--h-primary);
  background: var(--h-primary-soft);
}

.tab-action {
  margin-left: auto;
  padding: 0.25rem 0.5rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.tab-action:hover {
  color: var(--h-danger);
  border-color: var(--h-danger);
}

.add-btn {
  display: flex;
  flex-shrink: 0;
  gap: 0.25rem;
  align-items: center;
  height: 2rem;
  padding: 0 0.75rem;
  font-size: 0.8125rem;
  color: var(--h-on-primary);
  cursor: pointer;
  background: var(--h-primary);
  border: 0;
  border-radius: 0.5rem;
  transition: background 0.15s ease;
}

.add-btn:hover {
  background: var(--h-primary-hover);
}

.add-btn.compact {
  justify-content: center;
  width: 2rem;
  padding: 0;
}

.batch-host {
  margin: 0 0.75rem 0.5rem;
}

.todo-chunk {
  display: flex;
  flex-direction: column;
}

.todo-spacer {
  flex-shrink: 0;
}
</style>
