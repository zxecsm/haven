<script setup lang="ts">
import { useElementSize, useStorage } from '@vueuse/core';
import IconPlus from '~icons/lucide/plus';
import { NButton, NDatePicker, NForm, NInput, useMessage } from 'naive-ui';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { useDirtyForm } from '@/composables/useDirtyForm';
import { computed, nextTick, onBeforeUnmount, onMounted, provide, reactive, ref, watch } from 'vue';

import CatEmpty from '@/components/CatEmpty.vue';
import ListSkeleton from '@/components/ListSkeleton.vue';
import Pager from '@/components/Pager.vue';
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

type PendingGroup = 'due' | 'plain';

interface ListState {
  items: Reminder[];
  loading: boolean;
  loaded: boolean;
  stale: boolean;
  selected: string[];
  anchorId: string | null;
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

/** 单次拉取的条数（服务端单页上限 100）；待办总量有上限，一次取全后在前端分页 */
const FETCH_SIZE = 100;
const MAX_SELECT = 200;
const PAGE_SIZES = [20, 50, 100];

/** 未完成待办的两个视图：有截止时间 / 没有截止时间 */
const PENDING_GROUPS: Array<{ value: PendingGroup; label: string; title: string }> = [
  { value: 'due', label: '有期限', title: '有截止时间的待办' },
  { value: 'plain', label: '无期限', title: '没有截止时间的待办' },
];

const message = useMessage();
const dialog = useSafeDialog();
const now = useClock();
provide('reminderNow', now);
const realtime = useRealtimeStore();
const intentStore = useRemindersIntentStore();

const appRef = ref<HTMLElement | null>(null);
const scrollRef = ref<HTMLElement | null>(null);
const { width: appWidth } = useElementSize(appRef);
const compactAdd = computed(() => appWidth.value > 0 && appWidth.value < 420);

function emptyList(): ListState {
  return {
    items: [],
    // 首帧就显示骨架屏，避免列表加载前闪一下空状态
    loading: true,
    loaded: false,
    stale: false,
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
const batchBusy = ref<ReminderBatchAction | ''>('');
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

/** 用户选过的视图；null 表示还没选过，按数据自动选一个 */
const pendingGroup = useStorage<PendingGroup | null>('haven:reminders:group', null);
const pagerPage = ref(1);
const pagerSize = useStorage<number>('haven:reminders:page-size', 20);

/** 有截止时间（含提醒时间）的待办归入「有期限」 */
function hasDue(item: Reminder): boolean {
  return Boolean(item.dueAt ?? item.remindAt);
}

const dueCount = computed(() => lists.pending.items.filter(hasDue).length);
const plainCount = computed(() => lists.pending.items.length - dueCount.value);

/** 没选过视图时优先展示有内容的那个，避免一进来就是空列表 */
const activeGroup = computed<PendingGroup>(() => {
  if (pendingGroup.value) return pendingGroup.value;
  return dueCount.value > 0 || plainCount.value === 0 ? 'due' : 'plain';
});

/** 当前视图下要展示的待办 */
const displayItems = computed<Reminder[]>(() => {
  if (activeTab.value === 'done') return lists.done.items;
  const wantDue = activeGroup.value === 'due';
  return lists.pending.items.filter((item) => hasDue(item) === wantDue);
});

const totalItems = computed(() => displayItems.value.length);
const totalPages = computed(() => Math.max(1, Math.ceil(totalItems.value / pagerSize.value)));
const pagedItems = computed<Reminder[]>(() => {
  const start = (pagerPage.value - 1) * pagerSize.value;
  return displayItems.value.slice(start, start + pagerSize.value);
});

const emptyText = computed(() => {
  if (activeTab.value === 'done') return '还没有已完成的待办';
  return activeGroup.value === 'due' ? '还没有设定期限的待办' : '还没有不设期限的待办';
});

const emptyHint = computed(() => {
  if (activeTab.value === 'done') return '完成的事情会出现在这里';
  return activeGroup.value === 'due'
    ? '给待办加上截止时间，到点就会提醒你'
    : '随手记下、不设截止时间的待办会归到这里';
});

function scrollListTop(): void {
  void nextTick(() => scrollRef.value?.scrollTo({ top: 0 }));
}

function setGroup(group: PendingGroup): void {
  if (activeGroup.value === group) return;
  pendingGroup.value = group;
  pagerPage.value = 1;
  lists.pending.selected = [];
  lists.pending.anchorId = null;
  scrollListTop();
}

function changePage(next: number): void {
  if (next === pagerPage.value) return;
  pagerPage.value = next;
  scrollListTop();
}

function changePageSize(size: number): void {
  if (size === pagerSize.value) return;
  pagerSize.value = size;
  pagerPage.value = 1;
  scrollListTop();
}

// 删除 / 完成 / 切换视图后条目变少，页码超出范围时回到最后一页
watch([totalItems, pagerSize], () => {
  if (pagerPage.value > totalPages.value) pagerPage.value = totalPages.value;
});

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

function insertSorted(scope: ReminderScope, item: Reminder): void {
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

  state.items.splice(low, 0, item);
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

  if (lists[target].loaded) insertSorted(target, reminder);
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
    for (const item of moved) insertSorted(to, item);
  }

  if (editing.value && affected.has(editing.value.id)) {
    editing.value = { ...editing.value, doneAt: nextDoneAt };
  }

  // 本地缺少部分条目时无法确定它们在目标列表中的位置，刷新目标列表
  if (moved.length < ids.length && lists[to].loaded) scheduleListRefresh(to);
}

function handleRemindersEvent(event: RemindersRealtimeEvent): void {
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

/** 游标分页拉取某个列表的全部条目 */
async function fetchAll(scope: ReminderScope): Promise<Reminder[]> {
  const items: Reminder[] = [];
  let cursor: string | null = null;

  // 待办总量有上限，循环拉完即可；guard 只是防止异常情况下死循环
  for (let guard = 0; guard < 100; guard += 1) {
    const page = await remindersApi.page(scope, { limit: FETCH_SIZE, cursor });
    items.push(...page.items);
    if (!page.nextCursor) break;
    cursor = page.nextCursor;
  }
  return items;
}

async function runLoad(scope: ReminderScope, reset: boolean): Promise<void> {
  const state = lists[scope];
  state.loading = true;

  try {
    const items = await fetchAll(scope);
    items.sort(compareFor(scope));
    state.items = items;
    state.loaded = true;
    state.stale = false;
    if (reset) {
      state.selected = [];
      state.anchorId = null;
    }
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    state.loading = false;
    inflight[scope] = null;
  }

  await nextTick();
}

function loadPage(scope: ReminderScope, reset = false): Promise<void> {
  const current = inflight[scope];
  if (current) return current;
  if (!reset && lists[scope].loaded) return Promise.resolve();

  const task = runLoad(scope, reset);
  inflight[scope] = task;
  return task;
}

async function switchTab(scope: ReminderScope): Promise<void> {
  if (activeTab.value === scope) return;

  activeTab.value = scope;
  pagerPage.value = 1;

  const state = lists[scope];
  if (!state.loaded || state.stale) await loadPage(scope, true);

  await nextTick();
  scrollListTop();
}

function isSelected(item: Reminder): boolean {
  return activeList.value.selected.includes(item.id);
}

function selectRange(fromId: string, toId: string): void {
  const state = activeList.value;
  const ids = pagedItems.value.map((item) => item.id);
  const from = ids.indexOf(fromId);
  const to = ids.indexOf(toId);
  if (from < 0 || to < 0) return;

  let range = ids.slice(Math.min(from, to), Math.max(from, to) + 1);
  if (range.length > MAX_SELECT) {
    range = range.slice(0, MAX_SELECT);
    message.warning(`一次最多选择 ${MAX_SELECT} 项`);
  }
  state.selected = range;
}

function onSelect(item: Reminder, event: MouseEvent): void {
  const state = activeList.value;
  const anchor = state.anchorId;

  if (event.shiftKey && anchor) {
    selectRange(anchor, item.id);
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
      // 返回 Promise，Naive UI 会让确认按钮自动进入 loading，避免重复提交
      onPositiveClick: () => performBatch('delete'),
    });
    return;
  }
  await performBatch(action);
}

async function performBatch(action: ReminderBatchAction): Promise<void> {
  const scope = activeTab.value;
  const state = lists[scope];
  const ids = [...state.selected];
  if (ids.length === 0 || batchBusy.value) return;

  const idSet = new Set(ids);
  const countsAtStart = countsVersion;
  batchBusy.value = action;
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
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    batchBusy.value = '';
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

  removeFromList(from, item.id);
  if (lists[to].loaded) insertSorted(to, optimistic);
  if (from === 'pending') counts.pending = Math.max(0, counts.pending - 1);
  else counts.done = Math.max(0, counts.done - 1);
  if (to === 'pending') counts.pending += 1;
  else counts.done += 1;

  try {
    const updated = await remindersApi.toggle(item.id);
    removeFromList(to, item.id);
    if (lists[to].loaded) insertSorted(to, updated);
  } catch (error) {
    removeFromList(to, item.id);
    if (lists[from].loaded) insertSorted(from, item);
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

  removeFromList(scope, item.id);
  insertSorted(scope, optimistic);

  try {
    const updated = await remindersApi.update(item.id, { pinned: !item.pinned });
    removeFromList(scope, item.id);
    insertSorted(scope, updated);
  } catch (error) {
    removeFromList(scope, item.id);
    insertSorted(scope, item);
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
    insertSorted('pending', created);
    if (countsVersion === countsAtStart) counts.pending += 1;

    // 新待办落在另一个视图时切过去，避免“添加后看不见”
    const group: PendingGroup = hasDue(created) ? 'due' : 'plain';
    if (activeGroup.value !== group) {
      pendingGroup.value = group;
      pagerPage.value = 1;
    }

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
      try {
        const result = await remindersApi.clearCompleted();
        lists.done.items = [];
        lists.done.selected = [];
        lists.done.anchorId = null;
        counts.done = 0;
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

  savingEditId = item.id;
  closeReminderNow();
  if (orderChanged) {
    removeFromList(scope, item.id);
    insertSorted(scope, optimistic);
  } else {
    replaceInList(scope, optimistic);
  }
  editing.value = optimistic;

  try {
    const updated = await remindersApi.update(item.id, { title, note, dueAt });
    if (orderChanged) {
      removeFromList(scope, item.id);
      insertSorted(scope, updated);
    } else {
      replaceInList(scope, updated);
    }
    editing.value = updated;
  } catch (error) {
    removeFromList(scope, item.id);
    if (orderChanged) insertSorted(scope, item);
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
        removeFromList('pending', item.id);
        removeFromList('done', item.id);
        if (countsVersion === countsAtStart) {
          if (item.doneAt) counts.done = Math.max(0, counts.done - 1);
          else counts.pending = Math.max(0, counts.pending - 1);
        }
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

/** 从通知中心点开待办：切到对应视图并翻到所在页，高亮该条目 */
async function focusIntent(): Promise<void> {
  const intent = intentStore.intent;
  if (!intent?.id || focusing) return;

  focusing = true;
  try {
    if (activeTab.value !== 'pending') {
      activeTab.value = 'pending';
      pagerPage.value = 1;
      await nextTick();
    }

    if (!lists.pending.loaded) await loadPage('pending', true);
    let item = lists.pending.items.find((entry) => entry.id === intent.id);
    if (!item && lists.pending.loaded) {
      // 通知可能先于实时事件到达，刷新一次再找
      await loadPage('pending', true);
      item = lists.pending.items.find((entry) => entry.id === intent.id);
    }

    if (item) {
      const group: PendingGroup = hasDue(item) ? 'due' : 'plain';
      if (activeGroup.value !== group) {
        pendingGroup.value = group;
        await nextTick();
      }

      const index = displayItems.value.findIndex((entry) => entry.id === item.id);
      if (index >= 0) {
        const target = Math.floor(index / pagerSize.value) + 1;
        if (target !== pagerPage.value) {
          pagerPage.value = target;
          await nextTick();
        }
      }

      highlightId.value = item.id;
      if (highlightTimer) clearTimeout(highlightTimer);
      highlightTimer = setTimeout(() => {
        highlightId.value = null;
        highlightTimer = null;
      }, 2200);

      await nextTick();
      document
        .querySelector(`[data-reminder-id="${item.id}"]`)
        ?.scrollIntoView({ block: 'center', behavior: 'smooth' });
    }

    intentStore.consume(intent.token);
  } finally {
    focusing = false;
  }
}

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

    <div v-if="activeTab === 'pending'" class="group-bar" role="tablist" aria-label="按期限筛选">
      <button
        v-for="group in PENDING_GROUPS"
        :key="group.value"
        class="group-tab"
        :class="{ active: activeGroup === group.value }"
        role="tab"
        :aria-selected="activeGroup === group.value"
        :title="group.title"
        @click="setGroup(group.value)"
      >
        {{ group.label }}
        <span class="group-count">
          {{ group.value === 'due' ? dueCount : plainCount }}
        </span>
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
        :loading="batchBusy === action.key"
        :disabled="batchBusy !== ''"
        @click="runBatch(action.key)"
      >
        {{ action.label }}
      </NButton>
    </SelectionBar>

    <div ref="scrollRef" class="content">
      <TopProgress :active="activeList.loading && activeList.items.length > 0" />
      <ListSkeleton v-if="activeList.loading && !activeList.items.length" variant="list" :count="8" />
      <CatEmpty v-else-if="totalItems === 0" :text="emptyText" :hint="emptyHint" />
      <template v-else>
        <ReminderRow
          v-for="item in pagedItems"
          :key="item.id"
          :item="item"
          :selected="isSelected(item)"
          :highlighted="highlightId === item.id"
          @toggle="toggle"
          @pin="togglePin"
          @select="onSelect"
          @menu="onMenu"
        />
        <Pager
          :page="pagerPage"
          :page-size="pagerSize"
          :total="totalItems"
          :sizes="PAGE_SIZES"
          unit="项"
          @update:page="changePage"
          @update:page-size="changePageSize"
        />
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

/* 未完成下的两个视图：有期限 / 无期限 */
.group-bar {
  display: flex;
  flex-shrink: 0;
  gap: 0.1875rem;
  width: fit-content;
  margin: 0.5rem 0.75rem 0;
  padding: 0.1875rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.group-tab {
  display: flex;
  flex-shrink: 0;
  gap: 0.375rem;
  align-items: center;
  height: 1.625rem;
  padding: 0 0.625rem;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.group-tab:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.group-tab.active {
  font-weight: 600;
  color: var(--h-primary);
  background: var(--h-primary-soft);
}

.group-count {
  padding: 0 0.3125rem;
  font-size: 0.625rem;
  line-height: 1.125rem;
  color: var(--h-text-dim);
  background: var(--h-surface);
  border-radius: 999rem;
  font-variant-numeric: tabular-nums;
}

.group-tab.active .group-count {
  color: var(--h-primary);
  background: var(--h-primary-soft);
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
</style>
