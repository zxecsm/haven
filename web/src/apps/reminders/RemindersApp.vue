<script setup lang="ts">
import { useElementSize, useStorage } from '@vueuse/core';
import IconPlus from '~icons/lucide/plus';
import { NButton, NDatePicker, NForm, NInput, NVirtualList, useMessage } from 'naive-ui';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { useDirtyForm } from '@/composables/useDirtyForm';
import { computed, nextTick, onBeforeUnmount, onMounted, provide, reactive, ref, watch } from 'vue';

import BackToTop from '@/components/BackToTop.vue';
import CatEmpty from '@/components/CatEmpty.vue';
import ListSkeleton from '@/components/ListSkeleton.vue';
import { useBackToTopClearance } from '@/composables/useBackToTopClearance';
import { useVirtualScrollContainer } from '@/composables/useVirtualScrollContainer';
import SelectionBar from '@/components/SelectionBar.vue';
import TopProgress from '@/components/TopProgress.vue';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';

import {
  remindersApi,
  type PendingGroup,
  type ReminderBatchAction,
  type ReminderScope,
} from '@/api/reminders';
import { useClock } from '@/composables/useClock';
import { useAuthStore } from '@/stores/auth';
import { useRealtimeStore } from '@/stores/realtime';
import { useRemindersIntentStore } from '@/stores/remindersIntent';
import { useSettingsStore } from '@/stores/settings';
import type { Reminder } from '@/types/api';
import { resolveLongPressSelectAction } from '@/utils/longPress';
import { BASE_FONT_SIZE } from '@/utils/rem';
import ReminderRow from './ReminderRow.vue';

type ListKey = PendingGroup | 'done';

interface ListState {
  items: Reminder[];
  cursor: string | null;
  hasMore: boolean;
  loading: boolean;
  loadingMore: boolean;
  loaded: boolean;
  stale: boolean;
  error: string;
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
  counts?: {
    pending: number;
    done: number;
    pendingDue: number;
    pendingPlain: number;
    pendingSoon?: number;
  };
}

/** 单次拉取的条数（服务端单页上限 100）；滚动到底时继续按游标加载下一页 */
const PAGE_SIZE = 50;
/** 通知定位时最多向前翻多少页，避免异常情况下把整列拉完 */
const MAX_SCAN_PAGES = 20;
const LIST_KEYS = ['due', 'plain', 'done'] as const;

/** 未完成待办的两个视图：有截止时间 / 没有截止时间 */
const PENDING_GROUPS: Array<{ value: PendingGroup; label: string; title: string }> = [
  { value: 'due', label: '有期限', title: '有截止时间的待办' },
  { value: 'plain', label: '无期限', title: '没有截止时间的待办' },
];

const message = useMessage();
const dialog = useSafeDialog();
const now = useClock();
provide('reminderNow', now);
const auth = useAuthStore();
const realtime = useRealtimeStore();
const intentStore = useRemindersIntentStore();

const appRef = ref<HTMLElement | null>(null);
const listRef = ref<InstanceType<typeof NVirtualList> | null>(null);
const listContainer = useVirtualScrollContainer(listRef);
const { width: appWidth } = useElementSize(appRef);
const compactAdd = computed(() => appWidth.value > 0 && appWidth.value < 420);

const settings = useSettingsStore();
/** 一行待办的高度：卡片 3.75rem + 间距 0.375rem，随界面缩放同步 */
const reminderRowSize = computed(() => 4.125 * BASE_FONT_SIZE * settings.scale);
/** 列表上下留白移入虚拟列表内容内部，滚动条贴面板上下边缘 */
const reminderListInsetY = computed(() => Math.round(0.75 * BASE_FONT_SIZE * settings.scale));
const reminderBackToTopClearance = useBackToTopClearance();

function emptyList(): ListState {
  return {
    items: [],
    cursor: null,
    hasMore: false,
    // 首帧就显示骨架屏，避免列表加载前闪一下空状态
    loading: true,
    loadingMore: false,
    loaded: false,
    stale: false,
    error: '',
    selected: [],
    anchorId: null,
  };
}

const lists = reactive<Record<ListKey, ListState>>({
  due: emptyList(),
  plain: emptyList(),
  done: emptyList(),
});
const activeTab = ref<ReminderScope>('pending');
const counts = reactive({ pending: 0, done: 0, pendingDue: 0, pendingPlain: 0 });
const batchBusy = ref<ReminderBatchAction | ''>('');

const quickText = ref('');
const quickDue = ref<number | null>(null);
const quickBusy = ref(false);

const editOpen = ref(false);
const editing = ref<Reminder | null>(null);
const editTitle = ref('');
const editNote = ref('');
const editDue = ref<number | null>(null);
const savingEdit = ref(false);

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
let focusPending = false;
let savingEditId: string | null = null;
const togglingIds = new Set<string>();
const pinningIds = new Set<string>();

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

/** 用户选过的视图；null 表示还没选过，首次加载摘要时按数据自动选一个 */
const pendingGroup = useStorage<PendingGroup | null>('haven:reminders:group', null);
const autoGroup = ref<PendingGroup>('due');
let autoGroupResolved = false;

function resolveAutoGroup(): void {
  if (pendingGroup.value || autoGroupResolved) return;
  autoGroupResolved = true;
  autoGroup.value = dueCount.value > 0 || plainCount.value === 0 ? 'due' : 'plain';
}

/** 有截止时间（含提醒时间）的待办归入「有期限」 */
function hasDue(item: Reminder): boolean {
  return item.dueAt != null || item.remindAt != null;
}

/** 实际生效时间与后端保持一致：截止时间优先，没有截止时间时使用提醒时间 */
function effectiveAt(item: Reminder): number | null {
  return item.dueAt ?? item.remindAt;
}

const dueCount = computed(() => counts.pendingDue);
const plainCount = computed(() => counts.pendingPlain);

/** 没选过视图时只自动决定一次，避免勾掉最后一条待办时界面突然跳组 */
const activeGroup = computed<PendingGroup>(() => pendingGroup.value ?? autoGroup.value);

const activeKey = computed<ListKey>(() =>
  activeTab.value === 'done' ? 'done' : activeGroup.value,
);
const activeList = computed(() => lists[activeKey.value]);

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
  void nextTick(() => listRef.value?.scrollTo({ position: 'top' }));
}

/** 当前视图匹配时，把指定条目滚动到可见区域（位于未加载的后续页时会追加在末尾） */
function scrollToReminderIfActive(key: ListKey, id: string): void {
  if (activeKey.value !== key) return;
  void nextTick(() => {
    if (activeKey.value !== key) return;
    const index = lists[key].items.findIndex((item) => item.id === id);
    if (index < 0) return;
    const container = listRef.value?.getScrollContainer();
    if (!container) return;
    const rowSize = reminderRowSize.value;
    const top = index * rowSize;
    if (
      top >= container.scrollTop &&
      top + rowSize <= container.scrollTop + container.clientHeight
    ) {
      return;
    }
    container.scrollTop = Math.max(0, top - (container.clientHeight - rowSize) / 2);
  });
}

function setGroup(group: PendingGroup): void {
  if (activeGroup.value === group) return;
  pendingGroup.value = group;
}

function comparePending(a: Reminder, b: Reminder): number {
  if (a.pinned !== b.pinned) return a.pinned ? -1 : 1;
  const dueA = effectiveAt(a) ?? Number.MAX_SAFE_INTEGER;
  const dueB = effectiveAt(b) ?? Number.MAX_SAFE_INTEGER;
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

function compareFor(key: ListKey) {
  return key === 'done' ? compareDone : comparePending;
}

function listKeyOf(item: Reminder): ListKey {
  if (item.doneAt) return 'done';
  return hasDue(item) ? 'due' : 'plain';
}

function sortList(key: ListKey): void {
  lists[key].items.sort(compareFor(key));
}

function insertSorted(key: ListKey, item: Reminder): void {
  const state = lists[key];
  if (!state.loaded) return;
  if (state.items.some((entry) => entry.id === item.id)) return;

  const compare = compareFor(key);
  let low = 0;
  let high = state.items.length;
  while (low < high) {
    const mid = (low + high) >> 1;
    if (compare(state.items[mid]!, item) <= 0) low = mid + 1;
    else high = mid;
  }

  // 落点可能位于尚未加载的后续页：先追加到已加载列表末尾保证可见，
  // 后续页面加载时会通过 sortList 重新整理成正确顺序。
  state.items.splice(low, 0, item);
}

function removeFromList(key: ListKey, id: string): void {
  const state = lists[key];
  const index = state.items.findIndex((item) => item.id === id);
  if (index >= 0) state.items.splice(index, 1);
  if (state.selected.includes(id)) {
    state.selected = state.selected.filter((item) => item !== id);
  }
  if (state.anchorId === id) state.anchorId = null;
}

function removeItems(ids: Set<string>): void {
  for (const key of LIST_KEYS) {
    const state = lists[key];
    state.items = state.items.filter((item) => !ids.has(item.id));
    state.selected = state.selected.filter((id) => !ids.has(id));
    if (state.anchorId && ids.has(state.anchorId)) state.anchorId = null;
  }
}

/* ============================== 多端同步 ============================== */

function closeDeletedEdit(ids: Set<string>): void {
  if (!editOpen.value || !editing.value || !ids.has(editing.value.id)) return;
  editOpen.value = false;
  editing.value = null;
  message.info('正在编辑的待办已在其他设备删除');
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
    editDue.value === effectiveAt(editingItem);

  editing.value = reminder;
  if (untouched) {
    editTitle.value = reminder.title;
    editNote.value = reminder.note;
    editDue.value = effectiveAt(reminder);
    // 用户没改过内容，远端刷新后的表单应视为干净，避免关窗时误弹未保存提示
    editGuard.markClean();
  } else {
    message.info('该待办已在其他设备更新，保存会覆盖远端修改');
  }
}

function removeSelection(ids: Set<string>): void {
  for (const key of LIST_KEYS) {
    const state = lists[key];
    state.selected = state.selected.filter((id) => !ids.has(id));
    if (state.anchorId && ids.has(state.anchorId)) state.anchorId = null;
  }
}

function relocateReminder(reminder: Reminder): void {
  const targetKey = listKeyOf(reminder);
  for (const key of LIST_KEYS) {
    if (key !== targetKey) removeFromList(key, reminder.id);
  }
  const target = lists[targetKey];
  if (target.loaded) {
    const index = target.items.findIndex((entry) => entry.id === reminder.id);
    if (index >= 0) target.items.splice(index, 1);
  }
  insertSorted(targetKey, reminder);
}

function removeReminders(ids: string[]): void {
  const affected = new Set(ids);
  removeSelection(affected);
  removeItems(affected);
  closeDeletedEdit(affected);
}

function applyBulk(
  action: ReminderBatchAction,
  ids: string[],
  doneAt?: number | null,
  pinned?: boolean,
): void {
  const affected = new Set(ids);

  if (action === 'delete') {
    removeReminders(ids);
    return;
  }

  if (action === 'pin' || action === 'unpin') {
    const value = pinned ?? action === 'pin';
    for (const key of LIST_KEYS) {
      lists[key].items = lists[key].items.map((item) =>
        affected.has(item.id) ? { ...item, pinned: value } : item,
      );
    }
    sortList('due');
    sortList('plain');
    if (editing.value && affected.has(editing.value.id)) {
      editing.value = { ...editing.value, pinned: value };
    }
    return;
  }

  const nextDoneAt = action === 'complete' ? (doneAt ?? Date.now()) : null;

  if (action === 'complete') {
    const moved: Reminder[] = [];
    for (const key of ['due', 'plain'] as const) {
      lists[key].items = lists[key].items.filter((item) => {
        if (!affected.has(item.id)) return true;
        moved.push({ ...item, doneAt: nextDoneAt });
        return false;
      });
    }
    removeSelection(affected);
    if (lists.done.loaded) {
      for (const item of moved) insertSorted('done', item);
    }
    if (editing.value && affected.has(editing.value.id)) {
      editing.value = { ...editing.value, doneAt: nextDoneAt };
    }
    // 本地没找到的条目无法确定目标页位置，下次查看已完成时重新拉取
    if (moved.length < ids.length) {
      lists.done.stale = true;
      if (activeKey.value === 'done') void loadList('done', true);
    }
    return;
  }

  const moved: Reminder[] = [];
  lists.done.items = lists.done.items.filter((item) => {
    if (!affected.has(item.id)) return true;
    moved.push({ ...item, doneAt: null });
    return false;
  });
  removeSelection(affected);
  for (const item of moved) {
    const key = hasDue(item) ? 'due' : 'plain';
    if (lists[key].loaded) insertSorted(key, item);
  }
  if (editing.value && affected.has(editing.value.id)) {
    editing.value = { ...editing.value, doneAt: null };
  }
  if (moved.length < ids.length) {
    for (const key of ['due', 'plain'] as const) {
      lists[key].stale = true;
      if (activeKey.value === key) void loadList(key, true);
    }
  }
}

function resetDoneList(): void {
  const state = lists.done;
  state.items = [];
  state.cursor = null;
  state.hasMore = false;
  state.loaded = true;
  state.stale = false;
  state.selected = [];
  state.anchorId = null;
}

function handleRemindersEvent(event: RemindersRealtimeEvent): void {
  if (event.counts) {
    counts.pending = event.counts.pending;
    counts.done = event.counts.done;
    counts.pendingDue = event.counts.pendingDue ?? counts.pendingDue;
    counts.pendingPlain = event.counts.pendingPlain ?? counts.pendingPlain;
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
    resetDoneList();
    if (editing.value?.doneAt) {
      editOpen.value = false;
      editing.value = null;
    }
  }
}

async function resyncEditingAfterReload(): Promise<void> {
  const item = editing.value;
  if (!editOpen.value || !item) return;
  const key = listKeyOf(item);
  const index = await findInList(key, item.id);
  if (!editOpen.value || editing.value?.id !== item.id) return;
  if (index >= 0) {
    const fresh = lists[key].items[index];
    if (fresh) syncEditingFromRemote(fresh);
    return;
  }
  if (lists[key].hasMore) return; // 超出扫描上限，不能确定已删除
  editOpen.value = false;
  editing.value = null;
  message.info('正在编辑的待办已不存在');
}

async function resyncReminders(): Promise<void> {
  await loadSummary();
  const keys = new Set<ListKey>([activeKey.value]);
  if (editOpen.value && editing.value) keys.add(listKeyOf(editing.value));
  for (const key of keys) {
    await loadList(key, true);
  }
  for (const other of LIST_KEYS) {
    if (!keys.has(other)) lists[other].stale = true;
  }
  await resyncEditingAfterReload();
}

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
    // 每次（含首次）建立连接后都重新同步一次，补齐首轮拉取与订阅之间可能漏掉的事件
    void resyncReminders();
  },
);

async function loadSummary(): Promise<void> {
  try {
    const result = await remindersApi.summary();
    counts.pending = result.pending;
    counts.done = result.done;
    counts.pendingDue = result.pendingDue ?? 0;
    counts.pendingPlain = result.pendingPlain ?? 0;
    resolveAutoGroup();
  } catch (error) {
    message.error((error as Error).message);
  }
}

const inflight: Partial<Record<ListKey, Promise<void> | null>> = {};
const queuedReset: Partial<Record<ListKey, Promise<void> | null>> = {};

/** 拉取一页 50 条；reset=true 时从第一页重新开始 */
async function runLoad(key: ListKey, reset: boolean): Promise<void> {
  const state = lists[key];
  state.error = '';
  if (reset || !state.loaded) state.loading = true;
  else state.loadingMore = true;

  try {
    const scope: ReminderScope = key === 'done' ? 'done' : 'pending';
    const page = await remindersApi.page(scope, {
      limit: PAGE_SIZE,
      cursor: reset ? null : state.cursor,
      ...(key === 'done' ? {} : { group: key }),
    });

    if (reset || !state.loaded) {
      state.items = page.items;
      state.loaded = true;
      state.stale = false;
      const ids = new Set(page.items.map((item) => item.id));
      state.selected = state.selected.filter((id) => ids.has(id));
      if (state.anchorId && !ids.has(state.anchorId)) state.anchorId = null;
    } else {
      const seen = new Set(state.items.map((item) => item.id));
      let added = false;
      for (const item of page.items) {
        if (seen.has(item.id)) continue;
        state.items.push(item);
        seen.add(item.id);
        added = true;
      }
      // 本地新增但超出已加载范围的条目也在列表里，加载新一页后重新排序
      if (added) sortList(key);
    }

    state.cursor = page.nextCursor;
    state.hasMore = Boolean(page.nextCursor);
  } catch (error) {
    const text = (error as Error).message;
    state.error = text;
    if (state.items.length > 0) message.error(text);
  } finally {
    state.loading = false;
    state.loadingMore = false;
  }

  await nextTick();
  void fillViewport(key);
}

function loadList(key: ListKey, reset = false): Promise<void> {
  const current = inflight[key];
  if (current) {
    if (!reset) return current;
    const queued = queuedReset[key];
    if (queued) return queued;
    // 正在加载时收到 reset：等当前请求结束再强制从第一页重新拉取
    const task = current.then(() => {
      queuedReset[key] = null;
      return loadList(key, true);
    });
    queuedReset[key] = task;
    return task;
  }

  const state = lists[key];
  if (!reset && state.loaded && !state.hasMore) return Promise.resolve();

  const task = runLoad(key, reset);
  inflight[key] = task;
  const clear = () => {
    if (inflight[key] === task) inflight[key] = null;
  };
  void task.then(clear, clear);
  return task;
}

/** 一屏没填满就继续加载下一页 */
async function fillViewport(key: ListKey): Promise<void> {
  if (activeKey.value !== key) return;
  await nextTick();
  const container = listRef.value?.getScrollContainer();
  const state = lists[key];
  if (!container || !state.hasMore || state.loading || state.loadingMore) return;
  // 窗口隐藏时高度为 0，不能据此一直往下加载
  if (container.clientHeight <= 0) return;
  if (container.scrollHeight <= container.clientHeight + reminderRowSize.value * 2) {
    await loadList(key);
  }
}

function onListScroll(event: Event): void {
  const element = event.target as HTMLElement;
  const key = activeKey.value;
  const state = lists[key];
  if (!state.hasMore || state.loading || state.loadingMore) return;
  if (
    element.scrollTop + element.clientHeight >=
    element.scrollHeight - reminderRowSize.value * 5
  ) {
    void loadList(key);
  }
}

/** 切视图时按需加载，清空选择状态，并把列表回到顶部 */
watch(
  activeKey,
  (key) => {
    const state = lists[key];
    state.selected = [];
    state.anchorId = null;
    if (!state.loaded || state.stale) void loadList(key, true);
    scrollListTop();
  },
  { immediate: true },
);

function retryLoad(): void {
  void loadList(activeKey.value, true);
}

function switchTab(scope: ReminderScope): void {
  if (activeTab.value === scope) return;
  activeTab.value = scope;
}

function isSelected(item: Reminder): boolean {
  return activeList.value.selected.includes(item.id);
}

function selectRange(fromId: string, toId: string): void {
  const state = activeList.value;
  const ids = state.items.map((item) => item.id);
  const from = ids.indexOf(fromId);
  const to = ids.indexOf(toId);
  if (from < 0 || to < 0) return;

  state.selected = ids.slice(Math.min(from, to), Math.max(from, to) + 1);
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

  state.selected = [...state.selected, item.id];
  state.anchorId = item.id;
}

/** 触摸端长按待办：未进入多选时选中并进入多选；已进入多选时做区间选择 */
function onLongPress(item: Reminder): void {
  const state = activeList.value;
  const selected = state.selected.includes(item.id);
  const action = resolveLongPressSelectAction({
    hasSelection: state.selected.length > 0,
    hasAnchor: Boolean(state.anchorId),
    selected,
  });
  if (action === 'enter') {
    if (!selected) state.selected = [...state.selected, item.id];
    state.anchorId = item.id;
    return;
  }
  if (action === 'reanchor') {
    state.anchorId = item.id;
    return;
  }
  selectRange(state.anchorId!, item.id);
  state.anchorId = item.id;
}

function clearSelection(): void {
  const state = activeList.value;
  state.selected = [];
  state.anchorId = null;
}

const allRemindersSelected = computed(() => {
  const state = activeList.value;
  return (
    state.items.length > 0 && state.items.every((item) => state.selected.includes(item.id))
  );
});

const overBulkLimit = computed(() => activeList.value.selected.length > auth.bulkLimit);

function toggleSelectAll(): void {
  const state = activeList.value;
  if (state.items.length === 0) return;
  if (allRemindersSelected.value) {
    clearSelection();
    return;
  }
  state.selected = state.items.map((item) => item.id);
  state.anchorId = state.items[0]?.id ?? null;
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
  const state = activeList.value;
  const ids = [...state.selected];
  if (ids.length === 0 || batchBusy.value) return;
  if (ids.length > auth.bulkLimit) {
    message.warning(`单次最多操作 ${auth.bulkLimit} 项`);
    return;
  }

  batchBusy.value = action;

  if (action === 'delete') removeReminders(ids);
  else if (action === 'pin' || action === 'unpin')
    applyBulk(action, ids, undefined, action === 'pin');
  else applyBulk(action, ids);
  clearSelection();

  try {
    await remindersApi.batch(action, ids);
    void loadSummary();
  } catch (error) {
    message.error((error as Error).message);
    for (const key of LIST_KEYS) lists[key].stale = true;
    await loadList(activeKey.value, true);
  } finally {
    batchBusy.value = '';
  }
}

async function toggle(item: Reminder): Promise<void> {
  if (togglingIds.has(item.id)) return;
  togglingIds.add(item.id);

  const optimistic: Reminder = {
    ...item,
    doneAt: item.doneAt ? null : Date.now(),
    updatedAt: Date.now(),
  };

  relocateReminder(optimistic);

  try {
    const updated = await remindersApi.toggle(item.id);
    relocateReminder(updated);
    void loadSummary();
  } catch (error) {
    relocateReminder(item);
    message.error((error as Error).message);
  } finally {
    togglingIds.delete(item.id);
  }
}

async function togglePin(item: Reminder): Promise<void> {
  if (item.doneAt || pinningIds.has(item.id)) return;
  pinningIds.add(item.id);

  const optimistic: Reminder = { ...item, pinned: !item.pinned, updatedAt: Date.now() };
  relocateReminder(optimistic);

  try {
    const updated = await remindersApi.update(item.id, { pinned: !item.pinned });
    relocateReminder(updated);
  } catch (error) {
    relocateReminder(item);
    message.error((error as Error).message);
  } finally {
    pinningIds.delete(item.id);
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
  if (quickBusy.value) return;
  const content = splitQuickText(quickText.value);
  if (!content) {
    message.warning('请输入内容');
    return;
  }

  const submittedText = quickText.value;
  const submittedDue = quickDue.value;
  quickBusy.value = true;

  try {
    const created = await remindersApi.create({
      title: content.title,
      note: content.note,
      dueAt: submittedDue,
    });

    // 请求期间如果用户继续输入或改了时间，只清掉本次提交的内容
    if (quickText.value === submittedText) quickText.value = '';
    if (quickDue.value === submittedDue) quickDue.value = null;

    // 新待办落在另一个视图时切过去，避免“添加后看不见”
    if (activeTab.value !== 'pending') activeTab.value = 'pending';
    const group: PendingGroup = hasDue(created) ? 'due' : 'plain';
    if (activeGroup.value !== group) pendingGroup.value = group;

    insertSorted(group, created);
    void loadSummary();
    scrollToReminderIfActive(group, created.id);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    quickBusy.value = false;
  }
}

function openEdit(item: Reminder): void {
  editing.value = item;
  editTitle.value = item.title;
  editNote.value = item.note;
  editDue.value = effectiveAt(item);
  editOpen.value = true;
  editGuard.markClean();
}

function closeEditSafe(): void {
  if (savingEdit.value) return;
  closeReminderNow();
}

function maskCloseEdit(): void {
  if (savingEdit.value) return;
  confirmReminderMask();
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
        resetDoneList();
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
  if (!item || savingEdit.value) return;

  const title = editTitle.value.trim();
  if (!title) {
    message.warning('标题不能为空');
    return;
  }

  const note = editNote.value;
  const dueAt = editDue.value;

  savingEdit.value = true;
  savingEditId = item.id;

  try {
    // 编辑弹窗只维护一个实际生效时间：保存时清掉旧的提醒时间，避免清除截止时间后又冒出来
    const updated = await remindersApi.update(item.id, {
      title,
      note,
      dueAt,
      remindAt: null,
    });
    relocateReminder(updated);
    editing.value = updated;

    // 改了时间可能换了视图，成功后再切到新视图避免条目“消失”
    if (!updated.doneAt) {
      if (activeTab.value !== 'pending') activeTab.value = 'pending';
      const group: PendingGroup = hasDue(updated) ? 'due' : 'plain';
      if (activeGroup.value !== group) pendingGroup.value = group;
    }

    closeReminderNow();
    scrollToReminderIfActive(listKeyOf(updated), updated.id);
    void loadSummary();
  } catch (error) {
    // 保存失败时保持弹窗、输入内容和当前视图不变，便于用户重试
    message.error((error as Error).message);
  } finally {
    savingEditId = null;
    savingEdit.value = false;
  }
}

function remove(item: Reminder): void {
  dialog.warning({
    title: '删除待办',
    content: `「${item.title}」将被删除。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      removeReminders([item.id]);
      try {
        await remindersApi.remove(item.id);
        void loadSummary();
      } catch (error) {
        message.error((error as Error).message);
        for (const key of LIST_KEYS) lists[key].stale = true;
        await loadList(activeKey.value, true);
      }
    },
  });
}

function onMenu(item: Reminder, key: string | number): void {
  if (key === 'edit') openEdit(item);
  else if (key === 'delete') remove(item);
  else if (key === 'uncomplete') void toggle(item);
}

/** 在指定列表中按页查找某条待办，返回下标；找不到返回 -1 */
async function findInList(key: ListKey, id: string): Promise<number> {
  let state = lists[key];
  if (!state.loaded || state.stale) await loadList(key, true);
  state = lists[key];
  let index = state.items.findIndex((item) => item.id === id);

  let scanned = 0;
  while (index < 0 && state.hasMore && scanned < MAX_SCAN_PAGES) {
    await loadList(key);
    state = lists[key];
    index = state.items.findIndex((item) => item.id === id);
    scanned += 1;
  }
  return index;
}

/** 在未完成的两个视图里按页查找某条待办，返回所在视图和下标 */
async function locateReminder(id: string): Promise<{ key: PendingGroup; index: number } | null> {
  const order: PendingGroup[] = activeGroup.value === 'due' ? ['due', 'plain'] : ['plain', 'due'];

  for (const key of order) {
    const index = await findInList(key, id);
    if (index >= 0) return { key, index };
  }
  return null;
}

/** 切到目标视图，高亮并滚动到指定条目 */
async function scrollToLocated(key: ListKey, index: number, id: string): Promise<void> {
  if (key === 'done') {
    if (activeTab.value !== 'done') activeTab.value = 'done';
  } else {
    if (activeTab.value !== 'pending') activeTab.value = 'pending';
    if (activeGroup.value !== key) pendingGroup.value = key;
  }

  // 等视图切换触发的回到顶部执行完，再滚到目标位置
  await nextTick();
  await nextTick();

  highlightId.value = id;
  if (highlightTimer) clearTimeout(highlightTimer);
  highlightTimer = setTimeout(() => {
    highlightId.value = null;
    highlightTimer = null;
  }, 2200);

  await nextTick();
  const container = listRef.value?.getScrollContainer();
  if (container) {
    const top = index * reminderRowSize.value;
    container.scrollTop = Math.max(0, top - (container.clientHeight - reminderRowSize.value) / 2);
  }
}

async function focusSingleIntent(id: string): Promise<void> {
  const pending = await locateReminder(id);
  if (pending) {
    await scrollToLocated(pending.key, pending.index, id);
    return;
  }

  const doneIndex = await findInList('done', id);
  if (doneIndex >= 0) {
    message.info('该待办已完成，已在已完成列表定位');
    await scrollToLocated('done', doneIndex, id);
    return;
  }

  message.warning('未找到该待办，可能已被删除');
}

/** 从通知中心点开待办：切到对应视图并滚动到该条目，高亮它 */
async function focusIntent(): Promise<void> {
  if (focusing) {
    focusPending = true;
    return;
  }

  focusing = true;
  try {
    do {
      focusPending = false;
      const intent = intentStore.intent;
      if (!intent?.id) break;

      try {
        await focusSingleIntent(intent.id);
      } catch (error) {
        message.error((error as Error).message);
      } finally {
        intentStore.consume(intent.token);
      }
    } while (focusPending || intentStore.intent?.id);
  } finally {
    focusing = false;
  }
}

watch(
  () => intentStore.intent?.token,
  () => {
    void nextTick(focusIntent);
  },
  { immediate: true },
);

onMounted(() => {
  void loadSummary();
});

onBeforeUnmount(() => {
  if (highlightTimer) clearTimeout(highlightTimer);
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
            :loading="quickBusy"
            :disabled="quickBusy"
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
      :all-selected="allRemindersSelected"
      @toggle-all="toggleSelectAll"
      @clear="clearSelection"
    >
      <NButton
        v-for="action in batchActions"
        :key="action.key"
        size="tiny"
        :type="action.danger ? 'error' : 'default'"
        :ghost="action.danger"
        :loading="batchBusy === action.key"
        :disabled="batchBusy !== '' || overBulkLimit"
        @click="runBatch(action.key)"
      >
        {{ action.label }}
      </NButton>
    </SelectionBar>

    <div class="content">
      <TopProgress
        :active="(activeList.loading || activeList.loadingMore) && activeList.items.length > 0"
      />
      <ListSkeleton
        v-if="activeList.loading && !activeList.items.length"
        variant="list"
        :count="8"
      />
      <div v-else-if="activeList.error && !activeList.items.length" class="load-error">
        <p>加载失败：{{ activeList.error }}</p>
        <NButton size="small" @click="retryLoad">重试</NButton>
      </div>
      <CatEmpty v-else-if="activeList.items.length === 0" :text="emptyText" :hint="emptyHint" />
      <NVirtualList
        v-else
        ref="listRef"
        class="reminder-list h-vl-inset-x"
        data-long-press-always
        :data-long-press-select="activeList.selected.length > 0 ? '' : undefined"
        :items="activeList.items"
        :item-size="reminderRowSize"
        key-field="id"
        ignore-item-resize
        :padding-top="reminderListInsetY"
        :padding-bottom="6 + reminderListInsetY + reminderBackToTopClearance"
        @scroll="onListScroll"
      >
        <template #default="{ item }">
          <ReminderRow
            :item="item"
            :selected="isSelected(item)"
            :highlighted="highlightId === item.id"
            @toggle="toggle"
            @pin="togglePin"
            @select="onSelect"
            @menu="onMenu"
            @long-press="onLongPress"
          />
        </template>
      </NVirtualList>
      <p v-if="activeList.loadingMore" class="load-more">加载中…</p>
      <p
        v-else-if="activeList.error && activeList.items.length"
        class="load-more load-error-inline"
      >
        <span>加载失败：{{ activeList.error }}</span>
        <button type="button" @click="retryLoad">重试</button>
      </p>

      <BackToTop :container="listContainer" />
    </div>

    <FormDialog
      :show="editOpen"
      title="编辑待办"
      width="md"
      @mask-click="maskCloseEdit"
      @esc="closeEditSafe"
      @update:show="(value) => !value && closeEditSafe()"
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
        <FormField label="时间（可选）" hint="待办会按这个时间排序，到点后通知；清除后归入无期限。">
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
        <FormActions
          :loading="savingEdit"
          :disabled="savingEdit"
          @cancel="closeEditSafe"
          @submit="saveEdit"
        />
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
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
  /* 不留白，让虚拟列表滚动条贴到面板边缘；内容留白由列表内边距提供 */
  padding: 0;
  overflow: hidden;
}

.content > :not(.reminder-list):not(.top-progress):not(.h-back-to-top) {
  width: auto;
  margin-right: 0.75rem;
  margin-left: 0.75rem;
}

.reminder-list {
  --h-vl-padding-x: 0.75rem;
  flex: 1;
  min-height: 0;
}

.load-more {
  flex-shrink: 0;
  padding: 0.25rem 0 0.75rem;
  margin: 0;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  text-align: center;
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

.load-error {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.75rem;
  align-items: center;
  justify-content: center;
  padding: 2rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
}

.load-error p {
  margin: 0;
}

.load-error-inline button {
  padding: 0.0625rem 0.375rem;
  margin-left: 0.375rem;
  font-family: inherit;
  font-size: 0.625rem;
  color: var(--h-primary);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-primary-border);
  border-radius: 0.3125rem;
}

.load-error-inline button:hover {
  background: var(--h-primary-soft);
}
</style>
