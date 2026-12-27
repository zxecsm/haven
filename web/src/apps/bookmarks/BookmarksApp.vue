<script setup lang="ts">
import { onKeyStroke, useElementSize } from '@vueuse/core';
import IconBookmarkPlus from '~icons/lucide/bookmark-plus';
import IconDownload from '~icons/lucide/download';
import IconMoreHorizontal from '~icons/lucide/more-horizontal';
import IconPanelLeft from '~icons/lucide/panel-left';
import IconPlus from '~icons/lucide/plus';
import IconShare2 from '~icons/lucide/share-2';
import IconUpload from '~icons/lucide/upload';
import IconX from '~icons/lucide/x';
import { NButton, NDropdown, NForm, NInput, NVirtualList, useMessage } from 'naive-ui';
import type { DropdownOption } from 'naive-ui';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { useDirtyForm } from '@/composables/useDirtyForm';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { useStorage } from '@vueuse/core';

import { bookmarksApi, hostOf } from '@/api/bookmarks';
import { searchApi } from '@/api/search';
import BackToTop from '@/components/BackToTop.vue';
import CatEmpty from '@/components/CatEmpty.vue';
import FolderSelect from '@/components/FolderSelect.vue';
import { useBackToTopClearance } from '@/composables/useBackToTopClearance';
import { useVirtualScrollContainer } from '@/composables/useVirtualScrollContainer';
import ListSkeleton from '@/components/ListSkeleton.vue';
import HighlightText from '@/components/HighlightText.vue';
import SearchInput from '@/components/SearchInput.vue';
import SelectionBar from '@/components/SelectionBar.vue';
import ShareDialog from '@/components/ShareDialog.vue';
import TopProgress from '@/components/TopProgress.vue';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';
import MarqueeText from '@/components/ui/MarqueeText.vue';
import MultiSelectButton from '@/components/ui/MultiSelectButton.vue';
import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import TrashIcon from '@/components/ui/TrashIcon.vue';
import { useRealtimeStore, type RealtimeEvent } from '@/stores/realtime';
import { useSettingsStore } from '@/stores/settings';
import type {
  Bookmark,
  BookmarkCounts,
  BookmarkGroup,
  BookmarkListResult,
  BookmarkTrashListResult,
} from '@/types/api';
import { dangerOption, dividerOption } from '@/utils/dropdown';
import { APP_COMPACT_WIDTH } from '@/utils/layout';
import { BASE_FONT_SIZE } from '@/utils/rem';
import BookmarkDialog from './BookmarkDialog.vue';
import BookmarkGroupTree from './BookmarkGroupTree.vue';
import Favicon from './Favicon.vue';
import { buildGroupTree, flattenVisibleGroups } from './tree';

const settings = useSettingsStore();
const message = useMessage();
const dialog = useSafeDialog();

const groups = ref<BookmarkGroup[]>([]);
const counts = ref<BookmarkCounts>({
  all: 0,
  ungrouped: 0,
  trash: 0,
  missingIcons: 0,
  byGroup: {},
});
const items = ref<Bookmark[]>([]);
const total = ref(0);
const expanded = useStorage<Record<string, boolean>>('haven:bmk:expanded', {});
const selected = useStorage<string>('haven:bmk:selected', 'all');
const query = ref('');
const searchText = ref('');
const loading = ref(false);
/** 搜索 / 筛选等只刷新列表时单独的加载态，避免整页 loading 挡住侧栏 */
const listLoading = ref(false);

const root = ref<HTMLElement>();
const { width } = useElementSize(root);
const compact = computed(() => width.value > 0 && width.value < APP_COMPACT_WIDTH);
const treeOpen = ref(false);

const groupDialog = ref(false);
const groupName = ref('');
const groupSaving = ref(false);
const groupParentId = ref<string | null>(null);

const groupGuard = useDirtyForm(
  () => [groupName.value],
  () => {
    groupDialog.value = false;
  },
  '分组名称已经填写，关闭后不会保留。',
);
const { closeNow: closeGroupNow, confirmMaskClose: confirmGroupMask } = groupGuard;

const bookmarkDialog = ref(false);
const editing = ref<Bookmark | null>(null);
const defaultGroupId = ref<string | null>(null);

const dragging = ref<{ type: 'bookmark' | 'group'; id: string; ids?: string[] } | null>(null);
/** 卡片拖拽落点：position 为 null 表示多选拖动时的“移入分组”目标，否则为单条排序的前后位置 */
const cardDropTarget = ref<{
  id: string;
  position: 'before' | 'after' | null;
} | null>(null);
const importInput = ref<HTMLInputElement>();
const importing = ref(false);
const exporting = ref(false);

const selectedIds = ref<Set<string>>(new Set());
const selectionAnchor = ref<string | null>(null);
/** 书签多选（内容栏顶部按钮控制） */
const selecting = ref(false);
/** 分组多选（侧栏顶部按钮控制），与书签多选分开 */
const groupSelecting = ref(false);
const groupSelection = ref<Set<string>>(new Set());
const groupAnchor = ref<string | null>(null);
const batchGroupParent = ref('__root__');
const batchGroupId = ref('__root__');
const batchRestoreGroupId = ref('__root__');
const restoreDialogOpen = ref(false);
const restoreDialogGroup = ref('__root__');
const restoreDialogIds = ref<string[]>([]);
/** 批量操作进行中的动作名，避免重复点击同一个按钮 */
const batchBusy = ref('');
const contentRef = ref<HTMLElement>();
const { width: contentWidth } = useElementSize(contentRef);

type DropPosition = 'before' | 'inside' | 'after';

/* ------------------------------ 内容虚拟列表 ------------------------------ */

/** 卡片网格按行虚拟化：行高由内容自适应，列数随窗口宽度变化 */
const GRID_GAP_REM = 0.875;
/**
 * 不定高行只能传「最小行高」：卡片没有描述和标签时约 4rem
 * （上下 padding 1.75rem + 图标行 2.25rem），加上行间距后就是每行的最小高度。
 * 实际行高由 ResizeObserver 测量；估大了虚拟列表按 itemSize 计算渲染行数，
 * 滚动时底部会少渲染一段空白。
 */
const CARD_MIN_HEIGHT_REM = 4;
const GRID_MIN_WIDTH_REM = 16;
const GRID_MIN_WIDTH_COMPACT_REM = 13;
/** 每次向服务端请求的条数，滚动到底部继续加载 */
const PAGE_SIZE = 60;

const contentListRef = ref<InstanceType<typeof NVirtualList> | null>(null);
const contentListContainer = useVirtualScrollContainer(contentListRef);
const treeRef = ref<{
  capturePosition: () => { top: number; seq: number };
  restorePosition: (position: { top: number; seq: number }) => Promise<void>;
} | null>(null);
let contentScrollTop = 0;
/** 用户滚动序号：异步刷新回来时如果用户已经滚动过，就不再强行还原 */
let contentScrollSeq = 0;
/** 已加载的游标，滚动到底部继续续页 */
const nextCursor = ref<string | null>(null);
const loadingMore = ref(false);

const gridGap = computed(() => Math.round(GRID_GAP_REM * BASE_FONT_SIZE * settings.scale));
/** 列表上下留白移入滚动内容内部，滚动条贴面板上下边缘 */
const contentListInsetTop = computed(() => Math.round(0.625 * BASE_FONT_SIZE * settings.scale));
const contentListInsetBottom = computed(() => Math.round(1 * BASE_FONT_SIZE * settings.scale));
const contentBackToTopClearance = useBackToTopClearance();
const contentRowSize = computed(
  () => Math.round(CARD_MIN_HEIGHT_REM * BASE_FONT_SIZE * settings.scale) + gridGap.value,
);
const gridMinWidth = computed(() =>
  Math.round(
    (compact.value ? GRID_MIN_WIDTH_COMPACT_REM : GRID_MIN_WIDTH_REM) *
      BASE_FONT_SIZE *
      settings.scale,
  ),
);
const CONTENT_INSET_X_REM = 1;
const SCROLLBAR_TRACK_REM = 0.5;
const gridAvailableWidth = computed(() =>
  Math.max(
    0,
    contentWidth.value -
      Math.round(CONTENT_INSET_X_REM * BASE_FONT_SIZE * settings.scale) * 2 -
      Math.round(SCROLLBAR_TRACK_REM * BASE_FONT_SIZE * settings.scale),
  ),
);
const gridColumns = computed(() => {
  const width = gridAvailableWidth.value;
  if (width <= 0) return 1;
  return Math.max(1, Math.floor((width + gridGap.value) / (gridMinWidth.value + gridGap.value)));
});

const cardRows = computed(() => {
  const columns = gridColumns.value;
  const rows: Array<{ key: string; items: Bookmark[] }> = [];
  for (let index = 0; index < items.value.length; index += columns) {
    const rowItems = items.value.slice(index, index + columns);
    rows.push({ key: rowItems.map((item) => item.id).join('|'), items: rowItems });
  }
  return rows;
});

const hasMore = computed(() => Boolean(nextCursor.value));

function contentScrollElement(): HTMLElement | null {
  return contentListRef.value?.getScrollContainer() ?? null;
}

function onContentScroll(event: Event): void {
  const element = event.target as HTMLElement;
  contentScrollTop = element.scrollTop;
  contentScrollSeq += 1;
  maybeLoadMore();
}

/** 接近底部时自动续页，不依赖分页器 */
function maybeLoadMore(): void {
  const element = contentScrollElement();
  if (!element || loading.value || loadingMore.value || !hasMore.value) return;
  if (element.scrollTop + element.clientHeight >= element.scrollHeight - contentRowSize.value * 3) {
    void loadMoreList();
  }
}

/** 记录当前滚动位置，刷新 / 删除 / 编辑后仍停在同一位置 */
function captureContentPosition(): { top: number; seq: number } {
  const element = contentScrollElement();
  return { top: element?.scrollTop ?? contentScrollTop, seq: contentScrollSeq };
}

async function restoreContentPosition(position: { top: number; seq: number }): Promise<void> {
  await nextTick();
  const element = contentScrollElement();
  if (!element) return;

  // 请求期间用户自己滚过，就把控制权留给用户
  if (contentScrollSeq !== position.seq) return;

  element.scrollTop = Math.min(Math.max(0, position.top), element.scrollHeight);
  contentScrollTop = element.scrollTop;
}

function resetContentScroll(): void {
  contentScrollTop = 0;
  contentScrollSeq += 1;
  const element = contentScrollElement();
  if (element) element.scrollTop = 0;
  void nextTick(() => {
    const next = contentScrollElement();
    if (next) next.scrollTop = 0;
  });
}

/** 列数变化时保持原来的滚动像素位置；行高本身由虚拟列表测量 */
watch(gridColumns, async (columns, previous) => {
  if (columns === previous) return;
  const top = contentScrollTop;
  await nextTick();
  const element = contentScrollElement();
  if (element) element.scrollTop = Math.min(top, element.scrollHeight);
});

const groupRoots = computed(() => buildGroupTree(groups.value));
const countsMap = computed(() => new Map(Object.entries(counts.value.byGroup)));

/** 当前展开状态下树的可见顺序，Shift 连选用 */
const flatVisibleGroups = computed(() =>
  flattenVisibleGroups(groupRoots.value, expanded.value).map((row) => ({
    id: row.node.id,
    name: row.node.name,
    depth: row.depth,
  })),
);

const selectedGroupCount = computed(() => groupSelection.value.size);
const allGroupsSelected = computed(
  () =>
    flatVisibleGroups.value.length > 0 &&
    flatVisibleGroups.value.every((group) => groupSelection.value.has(group.id)),
);

/** 选中分组及其全部后代，批量移动时不能选它们作为目标 */
const blockedGroupIds = computed(() => {
  const ids = new Set<string>();
  const walk = (id: string): void => {
    if (ids.has(id)) return;
    ids.add(id);
    for (const group of groups.value) {
      if (group.parentId === id) walk(group.id);
    }
  };
  for (const id of groupSelection.value) walk(id);
  return ids;
});

const isTrash = computed(() => selected.value === 'trash');

const currentName = computed(() => {
  if (selected.value === 'all') return '全部书签';
  if (selected.value === 'ungrouped') return '未分类';
  if (selected.value === 'trash') return '回收站';
  return groups.value.find((group) => group.id === selected.value)?.name ?? '全部书签';
});

const shareGroup = computed(() =>
  ['all', 'ungrouped', 'trash'].includes(selected.value)
    ? null
    : (groups.value.find((group) => group.id === selected.value) ?? null),
);
const shareOpen = ref(false);

const selectedCount = computed(() => selectedIds.value.size);
const listBusy = computed(() => loading.value || listLoading.value);
const initialLoading = computed(() => listBusy.value && items.value.length === 0);
const refreshing = computed(() => listBusy.value && items.value.length > 0);
const allPageSelected = computed(
  () =>
    items.value.length > 0 && items.value.every((bookmark) => selectedIds.value.has(bookmark.id)),
);

/** 当前分组：all / null（未分类）/ 具体分组 id */
const currentGroupKey = computed<string | null | 'all'>(() => {
  if (selected.value === 'all') return 'all';
  if (selected.value === 'ungrouped') return null;
  if (selected.value === 'trash') return 'trash';
  return selected.value;
});

/** 搜索、全部、回收站视图下不启用卡片排序，避免语义不清 */
const canReorder = computed(
  () => !query.value.trim() && currentGroupKey.value !== 'all' && !isTrash.value,
);

const draggingIds = computed(() =>
  dragging.value?.type === 'bookmark' ? (dragging.value.ids ?? [dragging.value.id]) : [],
);
const isMultiDrag = computed(() => draggingIds.value.length > 1);
/** 多选拖到卡片的行为只在具体分组 / 未分类视图里启用，全部 / 搜索视图语义不清晰 */
const canDropMultiOnCard = computed(() => {
  if (!isMultiDrag.value || query.value.trim()) return false;
  const key = currentGroupKey.value;
  return key !== 'all' && key !== 'trash';
});

async function loadTree(): Promise<void> {
  const result = await bookmarksApi.tree();
  groups.value = result.groups;
  counts.value = result.counts;

  // 选中的分组被其他端删掉时回到全部
  if (
    !['all', 'ungrouped', 'trash'].includes(selected.value) &&
    !result.groups.some((group) => group.id === selected.value)
  ) {
    selected.value = 'all';
  }

  if (groupSelection.value.size > 0) {
    const ids = new Set(result.groups.map((group) => group.id));
    const next = new Set([...groupSelection.value].filter((id) => ids.has(id)));
    if (next.size !== groupSelection.value.size) {
      groupSelection.value = next;
      if (groupAnchor.value && !ids.has(groupAnchor.value)) groupAnchor.value = null;
    }
  }
}

let listSeq = 0;
/** 非静默列表请求计数：静默刷新穿插进来时也能正确收起进度条 */
let listLoadingCount = 0;
let loadedOnce = false;

function requestListPage(
  cursor: string | null,
): Promise<BookmarkListResult | BookmarkTrashListResult> {
  const searching = Boolean(query.value.trim());
  const scope = searching
    ? 'all'
    : selected.value === 'ungrouped'
      ? 'ungrouped'
      : selected.value === 'all'
        ? 'all'
        : 'group';

  if (isTrash.value) {
    return bookmarksApi.trashList(1, PAGE_SIZE, query.value, cursor ?? undefined);
  }

  return bookmarksApi.list({
    scope,
    groupId:
      searching || selected.value === 'all' || selected.value === 'ungrouped'
        ? null
        : selected.value,
    q: query.value,
    page: 1,
    pageSize: PAGE_SIZE,
    cursor: cursor ?? undefined,
  });
}

function pruneSelection(list: Bookmark[]): void {
  if (selectedIds.value.size === 0) return;
  const visible = new Set(list.map((item) => item.id));
  selectedIds.value = new Set([...selectedIds.value].filter((id) => visible.has(id)));
  if (selectionAnchor.value && !visible.has(selectionAnchor.value)) {
    selectionAnchor.value = null;
  }
}

/* --------------------------- 本地增量更新（CRUD） --------------------------- */

/**
 * CRUD 只改本地数组：初次加载、分页、搜索和显式切换分组才允许重新请求。
 * 下面这些工具负责在本地维护计数 / 列表顺序，避免刷新虚拟列表导致滚动位置丢失。
 */

/** 本地调整分组 / 回收站计数 */
function adjustCounts(delta: {
  all?: number;
  ungrouped?: number;
  trash?: number;
  missingIcons?: number;
  byGroup?: Record<string, number>;
}): void {
  const next: BookmarkCounts = { ...counts.value, byGroup: { ...counts.value.byGroup } };
  next.all = Math.max(0, next.all + (delta.all ?? 0));
  next.ungrouped = Math.max(0, next.ungrouped + (delta.ungrouped ?? 0));
  next.trash = Math.max(0, next.trash + (delta.trash ?? 0));
  next.missingIcons = Math.max(0, next.missingIcons + (delta.missingIcons ?? 0));
  for (const [id, diff] of Object.entries(delta.byGroup ?? {})) {
    const count = Math.max(0, (next.byGroup[id] ?? 0) + diff);
    if (count > 0) next.byGroup[id] = count;
    else delete next.byGroup[id];
  }
  counts.value = next;
}

/** 某个分组的书签整体迁移（from / to 为 null 表示未分类） */
function shiftGroupCounts(from: string | null, to: string | null, count: number): void {
  if (count === 0 || from === to) return;
  const byGroup: Record<string, number> = {};
  let ungrouped = 0;
  if (from) byGroup[from] = (byGroup[from] ?? 0) - count;
  else ungrouped -= count;
  if (to) byGroup[to] = (byGroup[to] ?? 0) + count;
  else ungrouped += count;
  adjustCounts({ byGroup, ungrouped });
}

/** 从当前列表移除书签（不重置滚动位置），返回被移除的条目 */
function removeLocalItems(ids: Iterable<string>): Bookmark[] {
  const wanted = new Set(ids);
  const removed = items.value.filter((item) => wanted.has(item.id));
  if (removed.length === 0) return [];
  items.value = items.value.filter((item) => !wanted.has(item.id));
  total.value = Math.max(0, total.value - removed.length);
  pruneSelection(items.value);
  return removed;
}

/** 移入回收站后的本地计数 */
function applyTrashedCounts(removed: Bookmark[]): void {
  if (removed.length === 0) return;
  const byGroup: Record<string, number> = {};
  let ungrouped = 0;
  let missing = 0;
  for (const item of removed) {
    if (item.groupId) byGroup[item.groupId] = (byGroup[item.groupId] ?? 0) - 1;
    else ungrouped -= 1;
    if (!item.icon) missing -= 1;
  }
  adjustCounts({
    all: -removed.length,
    ungrouped,
    trash: removed.length,
    missingIcons: missing,
    byGroup,
  });
}

/** 从回收站恢复后的本地计数 */
function applyRestoredCounts(restored: Bookmark[], groupId: string | null): void {
  if (restored.length === 0) return;
  const byGroup: Record<string, number> = {};
  let missing = 0;
  for (const item of restored) {
    if (!item.icon) missing += 1;
  }
  if (groupId) byGroup[groupId] = restored.length;
  adjustCounts({
    all: restored.length,
    ungrouped: groupId ? 0 : restored.length,
    trash: -restored.length,
    missingIcons: missing,
    byGroup,
  });
}

/** 当前视图是否应该展示这条书签（搜索视图交给用户主动搜索刷新） */
function bookmarkBelongsHere(bookmark: Bookmark): boolean {
  if (isTrash.value) return false;
  if (query.value.trim()) return true;
  const key = currentGroupKey.value;
  if (key === 'all') return true;
  if (key === null) return bookmark.groupId === null;
  return bookmark.groupId === key;
}

/** 在已加载的列表内把书签挪到目标位置（before / after / end） */
function reorderLocally(
  id: string,
  targetId: string | null,
  position: 'before' | 'after' | 'end',
): void {
  const from = items.value.findIndex((item) => item.id === id);
  const moved = items.value[from];
  if (from < 0 || !moved) return;
  const next = items.value.filter((item) => item.id !== id);
  let index = next.length;
  if (position !== 'end' && targetId) {
    const target = next.findIndex((item) => item.id === targetId);
    if (target >= 0) index = position === 'before' ? target : target + 1;
  }
  next.splice(index, 0, moved);
  items.value = next;
}

/** 批量移动成功后本地更新分组计数，并调整当前视图里的条目 */
function applyMoveLocally(ids: string[], targetGroupId: string | null): void {
  const idSet = new Set(ids);
  for (const item of items.value) {
    if (idSet.has(item.id) && item.groupId !== targetGroupId) {
      shiftGroupCounts(item.groupId, targetGroupId, 1);
    }
  }
  if (isTrash.value) return;

  const updated = new Map<string, Bookmark>();
  for (const item of items.value) {
    if (idSet.has(item.id)) updated.set(item.id, { ...item, groupId: targetGroupId });
  }
  if (updated.size === 0) return;

  const key = currentGroupKey.value;
  if (query.value.trim() || key === 'all') {
    // 全部 / 搜索按新增时间倒序：移动不会改变 createdAt，保持原位置只更新分组
    items.value = items.value.map((item) => updated.get(item.id) ?? item);
    return;
  }

  const stays = key === null ? targetGroupId === null : targetGroupId === key;
  if (!stays) {
    removeLocalItems(ids);
    return;
  }
  // 手动排序视图与服务端 move 一致：按传入顺序追加到目标分组末尾
  const moved = ids.map((id) => updated.get(id)).filter((item): item is Bookmark => Boolean(item));
  items.value = [...items.value.filter((item) => !idSet.has(item.id)), ...moved];
}

/** 单条移动（拖到分组 / 分组内排序）：更新计数，必要时从当前视图移除或挪到末尾 */
function applySingleMoveLocally(id: string, targetGroupId: string | null): void {
  const item = items.value.find((entry) => entry.id === id);
  if (!item) return;
  if (item.groupId !== targetGroupId) shiftGroupCounts(item.groupId, targetGroupId, 1);
  if (isTrash.value) return;

  const updated: Bookmark = { ...item, groupId: targetGroupId };
  const key = currentGroupKey.value;
  if (query.value.trim() || key === 'all') {
    // 全部 / 搜索按新增时间倒序：移动不改变原位置
    items.value = items.value.map((entry) => (entry.id === id ? updated : entry));
    return;
  }

  const stays = key === null ? targetGroupId === null : targetGroupId === key;
  if (!stays) {
    removeLocalItems([id]);
    return;
  }
  // 无锚点 position 在服务端是追加到分组末尾
  items.value = [...items.value.filter((entry) => entry.id !== id), updated];
}

/** 收集分组及其全部后代 id */
function collectGroupIds(ids: Iterable<string>): Set<string> {
  const result = new Set<string>();
  const walk = (id: string): void => {
    if (result.has(id)) return;
    result.add(id);
    for (const group of groups.value) if (group.parentId === id) walk(group.id);
  };
  for (const id of ids) walk(id);
  return result;
}

/** 删除分组后的本地更新：移除节点，组内活跃书签进入回收站（不再移入未分类） */
function removeLocalGroups(ids: Set<string>): void {
  if (ids.size === 0) return;
  // 只统计本地仍存在的分组，重复调用时不会重复扣减计数
  const targetIds = new Set([...ids].filter((id) => groups.value.some((group) => group.id === id)));
  if (targetIds.size === 0) return;

  const byGroup: Record<string, number> = {};
  let trashed = 0;
  for (const id of targetIds) {
    const count = counts.value.byGroup[id] ?? 0;
    if (count > 0) {
      trashed += count;
      byGroup[id] = -count;
    }
  }

  // 当前列表中属于被删分组的活跃书签一并移除；回收站视图本身不受影响
  const removedItems = isTrash.value
    ? []
    : items.value.filter((item) => item.groupId && targetIds.has(item.groupId));
  if (removedItems.length > 0) {
    const removed = new Set(removedItems.map((item) => item.id));
    items.value = items.value.filter((item) => !removed.has(item.id));
    pruneSelection(items.value);
  }
  let missingRemoved = 0;
  for (const item of removedItems) {
    if (!item.icon) missingRemoved += 1;
  }

  adjustCounts({
    all: -trashed,
    trash: trashed,
    missingIcons: -missingRemoved,
    byGroup,
  });
  if (!isTrash.value && (currentGroupKey.value === 'all' || query.value.trim())) {
    total.value = Math.max(0, total.value - trashed);
  }
  groups.value = groups.value.filter((group) => !targetIds.has(group.id));

  if (groupSelection.value.size > 0) {
    groupSelection.value = new Set([...groupSelection.value].filter((id) => !targetIds.has(id)));
    if (groupAnchor.value && targetIds.has(groupAnchor.value)) groupAnchor.value = null;
  }
  if (batchGroupParent.value !== '__root__' && targetIds.has(batchGroupParent.value)) {
    batchGroupParent.value = '__root__';
  }
  if (batchRestoreGroupId.value !== '__root__' && targetIds.has(batchRestoreGroupId.value)) {
    batchRestoreGroupId.value = '__root__';
  }
  if (restoreDialogGroup.value !== '__root__' && targetIds.has(restoreDialogGroup.value)) {
    restoreDialogGroup.value = '__root__';
  }

  // 正在查看的分组不存在了，回到全部（属于显式视图变化的重新加载）
  if (targetIds.has(selected.value)) selected.value = 'all';
}

/**
 * 分组拖拽 / 批量移动后的本地顺序，与服务端一致：
 * - ids 是目标父级下完整顺序时按传入顺序写 0..n-1；
 * - 部分移动时保留目标父级已有分组顺序，把 ids 追加到末尾。
 */
function applyGroupOrder(ids: string[], parentId: string | null): void {
  const unique = [...new Set(ids)];
  const passed = new Set(unique);
  const remaining = groups.value
    .filter((group) => group.parentId === parentId && !passed.has(group.id))
    .sort(
      (a, b) =>
        a.sortOrder - b.sortOrder || a.name.localeCompare(b.name) || a.id.localeCompare(b.id),
    );
  const base = remaining.reduce((max, group) => Math.max(max, group.sortOrder), 0);
  const order = new Map<string, number>();
  unique.forEach((id, index) => {
    order.set(id, remaining.length === 0 ? index : base + (index + 1) * 1024);
  });
  groups.value = groups.value.map((group) =>
    order.has(group.id)
      ? { ...group, parentId, sortOrder: order.get(group.id) ?? group.sortOrder }
      : group,
  );
}

/**
 * 加载列表。
 *
 * - reset：从第一页重新开始（切换分组 / 搜索）。
 * - 普通刷新：保持当前已经滚动加载出来的页数，删除 / 编辑后不会只剩第一页。
 */
async function loadList(options: { reset?: boolean; silent?: boolean } = {}): Promise<void> {
  const seq = ++listSeq;
  const reset = options.reset ?? false;
  const silent = options.silent ?? false;
  const depth = reset ? PAGE_SIZE : Math.max(PAGE_SIZE, items.value.length);

  if (!silent) {
    listLoadingCount += 1;
    listLoading.value = true;
  }

  try {
    const merged: Bookmark[] = [];
    let totalCount = 0;
    let cursor: string | null = null;
    let latestCursor: string | null = null;

    for (let page = 0; page < 30; page += 1) {
      const result = await requestListPage(cursor);
      if (seq !== listSeq) return;

      if (page === 0) {
        totalCount = result.total;
        if ('counts' in result) counts.value = (result as BookmarkListResult).counts;
      }

      if (result.items.length === 0) {
        latestCursor = result.nextCursor;
        break;
      }
      merged.push(...result.items);
      latestCursor = result.nextCursor;
      if (merged.length >= depth || !latestCursor) break;
      cursor = latestCursor;
    }

    if (seq !== listSeq) return;

    items.value = merged;
    total.value = totalCount;
    nextCursor.value = latestCursor;

    if (merged.length === 0) {
      // 成功拿到空列表时重置滚动状态，避免下次有内容时还停在上一次的位置
      contentScrollTop = 0;
      contentScrollSeq += 1;
    }
    pruneSelection(merged);
  } catch (error) {
    if (seq !== listSeq) return;
    message.error((error as Error).message);
    // 静默刷新失败时保留现有列表，避免网络抖动把正在浏览的内容清空
    if (!silent) {
      items.value = [];
      total.value = 0;
      nextCursor.value = null;
    }
  } finally {
    if (!silent) {
      listLoadingCount = Math.max(0, listLoadingCount - 1);
      if (listLoadingCount === 0) listLoading.value = false;
    }
  }
}

/** 滚动到底部时继续追加下一页 */
async function loadMoreList(): Promise<void> {
  const cursor = nextCursor.value;
  if (loading.value || loadingMore.value || !cursor) return;

  const seq = listSeq;
  loadingMore.value = true;
  let appended = false;
  try {
    const result = await requestListPage(cursor);
    if (seq !== listSeq) return;

    const known = new Set(items.value.map((item) => item.id));
    const next = result.items.filter((item) => !known.has(item.id));
    if (next.length === 0) {
      // 服务端返回空页时停止继续请求，避免滚动到底部反复触发
      nextCursor.value = null;
      total.value = items.value.length;
      return;
    }

    items.value = [...items.value, ...next];
    total.value = result.total;
    nextCursor.value = result.nextCursor;
    if ('counts' in result) counts.value = (result as BookmarkListResult).counts;
    appended = true;
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    loadingMore.value = false;
  }

  // 视口和底部都还贴着，继续补下一页，避免用户每次都要再滚一下
  if (appended) {
    await nextTick();
    maybeLoadMore();
  }
}

async function load(options: { silent?: boolean; resetList?: boolean } = {}): Promise<void> {
  const silent = options.silent ?? false;
  const resetList = options.resetList ?? false;
  const treePosition = treeRef.value?.capturePosition() ?? null;
  const contentPosition = resetList ? null : captureContentPosition();

  if (!silent) loading.value = true;
  try {
    await loadTree();
    await loadList({ reset: resetList, silent });
    loadedOnce = true;
  } catch (error) {
    message.error((error as Error).message);
    items.value = [];
    total.value = 0;
    nextCursor.value = null;
  } finally {
    if (!silent) loading.value = false;
  }

  // 删除 / 编辑 / 实时刷新后留在原来的位置；切换分组或搜索时才回到顶部
  await nextTick();
  if (treePosition) await treeRef.value?.restorePosition(treePosition);
  if (contentPosition) await restoreContentPosition(contentPosition);
  else if (resetList) resetContentScroll();
}

onMounted(() => {
  void load();
});

watch(selected, () => {
  searchText.value = '';
  query.value = '';
  clearSelection();
  resetContentScroll();
  void load({ resetList: true });
});

function submitSearch(): void {
  const value = searchText.value.trim();
  clearSelection();
  resetContentScroll();

  if (value !== query.value) query.value = value;
  void loadList({ reset: true });
}

/* ------------------------------- 实时同步 ------------------------------- */

const realtime = useRealtimeStore();
let refreshTimer: ReturnType<typeof setTimeout> | null = null;
/** 本地写入产生的事件按 id / kind 短暂抑制，只忽略自己刚做的操作，不吞掉其他端事件 */
const selfWriteExpiries = new Map<string, number>();
const SELF_WRITE_TTL = 3000;

interface BookmarkRealtimeEvent {
  kind?: string;
  id?: string;
  icon?: string;
  bookmark?: Bookmark;
  ids?: string[];
  group?: { id?: string };
}

function markSelfWrite(keys?: string | Iterable<string>): void {
  if (!keys) return;
  const expiresAt = Date.now() + SELF_WRITE_TTL;
  const list = typeof keys === 'string' ? [keys] : keys;
  for (const key of list) {
    if (key) selfWriteExpiries.set(key, expiresAt);
  }
}

function realtimeEventKeys(data: BookmarkRealtimeEvent): string[] {
  // 新建分组 / 新建书签的事件在请求发起前还不知道新 ID，按 kind 抑制自己的事件
  if (data.kind === 'bookmark-created') return ['kind:bookmark-created'];
  if (data.kind === 'group-created') return ['kind:group-created'];
  if (data.bookmark?.id) return [data.bookmark.id];
  if (Array.isArray(data.ids) && data.ids.length > 0) {
    return data.ids.filter((id): id is string => typeof id === 'string');
  }
  if (typeof data.id === 'string') return [data.id];
  if (typeof data.group?.id === 'string') return [data.group.id];
  if (data.kind) return [`kind:${data.kind}`];
  return [];
}

function isSelfWriteEvent(data: BookmarkRealtimeEvent): boolean {
  const keys = realtimeEventKeys(data);
  if (keys.length === 0) return false;
  const now = Date.now();
  let matched = true;
  for (const key of keys) {
    const expiresAt = selfWriteExpiries.get(key) ?? 0;
    if (expiresAt <= now) {
      selfWriteExpiries.delete(key);
      matched = false;
    }
  }
  return matched;
}

function applyRealtimeIcon(id: string, icon: string): boolean {
  const index = items.value.findIndex((item) => item.id === id);
  if (index < 0) return false;
  const current = items.value[index]!;
  if (current.icon === icon) return true;
  items.value = items.value.map((item, itemIndex) =>
    itemIndex === index ? { ...item, icon } : item,
  );
  if (!isTrash.value && (current.icon === '') !== (icon === '')) {
    adjustCounts({ missingIcons: current.icon === '' ? -1 : 1 });
  }
  return true;
}

function scheduleRealtimeRefresh(): void {
  if (refreshTimer) return;
  refreshTimer = setTimeout(() => {
    refreshTimer = null;
    void load({ silent: true });
  }, 250);
}

function onRealtimeEvent(event: RealtimeEvent): void {
  if (!event || event.topic !== 'bookmarks') return;
  const data = (event.data ?? {}) as BookmarkRealtimeEvent;
  if (
    data.kind === 'bookmark-icon' &&
    typeof data.id === 'string' &&
    typeof data.icon === 'string' &&
    applyRealtimeIcon(data.id, data.icon)
  ) {
    return;
  }
  if (data.kind === 'bookmark-updated' && data.bookmark) {
    const updated = data.bookmark;
    const index = items.value.findIndex((item) => item.id === updated.id);
    if (index >= 0) {
      applyRealtimeIcon(updated.id, updated.icon);
    }
  }
  if (isSelfWriteEvent(data)) return;
  scheduleRealtimeRefresh();
}

const unsubscribeRealtime = realtime.subscribe(onRealtimeEvent);
onBeforeUnmount(() => {
  unsubscribeRealtime();
  if (refreshTimer) {
    clearTimeout(refreshTimer);
    refreshTimer = null;
  }
});

watch(
  () => realtime.status,
  (status, previous) => {
    if (status === 'open' && previous && previous !== 'open' && loadedOnce) {
      scheduleRealtimeRefresh();
    }
  },
);

const SPECIAL_GROUP_IDS = new Set(['all', 'ungrouped', 'trash']);

async function selectGroup(id: string): Promise<void> {
  selected.value = id;
  searchText.value = '';
  query.value = '';
  // 切换查看的分组不参与多选；多选只通过分组前的复选框按钮触发
  if (SPECIAL_GROUP_IDS.has(id)) {
    groupSelection.value = new Set();
    groupAnchor.value = null;
  }
  if (compact.value) treeOpen.value = false;
}

function toggleGroupSelection(id: string): void {
  const next = new Set(groupSelection.value);
  if (next.has(id)) next.delete(id);
  else next.add(id);
  groupSelection.value = next;
  groupAnchor.value = id;
}

function rangeGroupSelection(id: string): void {
  const list = flatVisibleGroups.value.map((group) => group.id);
  const to = list.indexOf(id);
  if (to < 0) return;

  const anchor = groupAnchor.value;
  const from = anchor ? list.indexOf(anchor) : -1;
  if (from < 0) {
    groupSelection.value = new Set([id]);
    groupAnchor.value = id;
    return;
  }

  const start = Math.min(from, to);
  const end = Math.max(from, to);
  groupSelection.value = new Set(list.slice(start, end + 1));
  groupAnchor.value = id;
}

/** 点击分组前的复选框：平时切换，Shift 连选 */
function pickGroup(id: string, event: MouseEvent): void {
  if (event.shiftKey) {
    rangeGroupSelection(id);
    return;
  }
  toggleGroupSelection(id);
}

function onGroupSelect(id: string, event?: MouseEvent): void {
  // 分组多选状态下点击行切换选中，不切换右侧内容
  if (groupSelecting.value && !SPECIAL_GROUP_IDS.has(id)) {
    if (event?.shiftKey) {
      event.preventDefault();
      rangeGroupSelection(id);
      return;
    }
    toggleGroupSelection(id);
    return;
  }
  void selectGroup(id);
}

/** 触摸端长按分组：仅在已进入多选且存在选中项时从锚点做区间选择 */
function onGroupLongPress(id: string): void {
  if (SPECIAL_GROUP_IDS.has(id)) return;
  if (!groupSelecting.value || groupSelection.value.size === 0 || !groupAnchor.value) return;
  if (groupSelection.value.has(id)) {
    groupAnchor.value = id;
    return;
  }
  rangeGroupSelection(id);
}

function clearGroupSelection(): void {
  groupSelection.value = new Set();
  groupAnchor.value = null;
  batchGroupParent.value = '__root__';
}

function toggleAllGroups(): void {
  if (allGroupsSelected.value) {
    clearGroupSelection();
    return;
  }
  groupSelection.value = new Set(flatVisibleGroups.value.map((group) => group.id));
  groupAnchor.value = null;
}

watch(groupSelection, () => {
  if (batchGroupParent.value !== '__root__' && blockedGroupIds.value.has(batchGroupParent.value)) {
    batchGroupParent.value = '__root__';
  }
});

function toggleGroup(id: string, open: boolean): void {
  expanded.value[id] = open;
}

/* ------------------------------- 书签操作 ------------------------------- */

function addBookmark(): void {
  editing.value = null;
  defaultGroupId.value =
    selected.value !== 'all' && selected.value !== 'ungrouped' && selected.value !== 'trash'
      ? selected.value
      : null;
  bookmarkDialog.value = true;
}

function editBookmark(bookmark: Bookmark): void {
  editing.value = bookmark;
  defaultGroupId.value = null;
  bookmarkDialog.value = true;
}

function openBookmark(bookmark: Bookmark): void {
  void searchApi.recordBookmarkOpen(bookmark.id).catch(() => undefined);
  window.open(bookmark.url, '_blank', 'noopener,noreferrer');
}

/** 新建书签后按接口返回的条目更新本地状态，避免依赖“最新一条”排序误判 */
function applyCreatedBookmark(fresh: Bookmark): void {
  markSelfWrite([fresh.id]);
  adjustCounts({
    all: 1,
    ungrouped: fresh.groupId ? 0 : 1,
    missingIcons: fresh.icon ? 0 : 1,
    byGroup: fresh.groupId ? { [fresh.groupId]: 1 } : undefined,
  });
  if (isTrash.value) return;
  if (items.value.some((item) => item.id === fresh.id)) return;
  // 搜索结果只在用户主动搜索时刷新，避免把不匹配的条目插进来
  if (query.value.trim()) return;
  if (!bookmarkBelongsHere(fresh)) return;

  items.value =
    currentGroupKey.value === 'all' ? [fresh, ...items.value] : [...items.value, fresh];
  total.value += 1;
}

/** 保存开始前标记自写事件，避免接口返回前的实时刷新与本地合并相互干扰 */
function onBookmarkSaving(id: string | null): void {
  if (id) markSelfWrite([id]);
  else markSelfWrite('kind:bookmark-created');
}

/** 书签保存后的本地更新：直接使用接口返回的书签，不重载列表 */
function onBookmarkSaved(saved: Bookmark): void {
  const edited = editing.value;
  markSelfWrite([saved.id]);
  if (!edited) {
    applyCreatedBookmark(saved);
    return;
  }
  if (saved.groupId !== edited.groupId) {
    shiftGroupCounts(edited.groupId, saved.groupId, 1);
  }
  if ((edited.icon === '') !== (saved.icon === '')) {
    adjustCounts({ missingIcons: edited.icon === '' ? -1 : 1 });
  }
  const index = items.value.findIndex((item) => item.id === saved.id);
  if (index < 0) return;

  if (!bookmarkBelongsHere(saved)) {
    removeLocalItems([saved.id]);
    return;
  }
  // 编辑不改变新增顺序，本地保持原位置
  items.value = items.value.map((item, itemIndex) => (itemIndex === index ? saved : item));
}

async function fetchIcon(bookmark: Bookmark): Promise<void> {
  markSelfWrite([bookmark.id]);
  try {
    const updated = await bookmarksApi.fetchIcon(bookmark.id);
    const index = items.value.findIndex((item) => item.id === bookmark.id);
    if (index >= 0) {
      const current = items.value[index]!;
      // 实时事件可能已经先更新过图标，这里按当前本地状态比较避免重复调整计数
      if (!isTrash.value && (current.icon === '') !== (updated.icon === '')) {
        adjustCounts({ missingIcons: current.icon === '' ? -1 : 1 });
      }
      items.value = items.value.map((item, itemIndex) => (itemIndex === index ? updated : item));
    }
    message.success('图标已更新');
  } catch (error) {
    message.error((error as Error).message);
  }
}

function deleteBookmark(bookmark: Bookmark): void {
  dialog.warning({
    title: '移入回收站',
    content: `「${bookmark.title}」将被移入回收站。`,
    positiveText: '移入回收站',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        markSelfWrite([bookmark.id]);
        await bookmarksApi.remove(bookmark.id);
        const removed = removeLocalItems([bookmark.id]);
        applyTrashedCounts(removed);
        message.success('已移入回收站');
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

function cardMenuOptions(bookmark: Bookmark): DropdownOption[] {
  if (isTrash.value) {
    return [
      { key: 'restore', label: '恢复' },
      dividerOption('card-divider'),
      dangerOption('彻底删除', 'purge'),
    ];
  }

  const options: DropdownOption[] = [];
  options.push({ key: 'icon', label: bookmark.icon ? '重新获取图标' : '获取图标' });
  options.push({ key: 'edit', label: '编辑' });
  options.push(dividerOption('card-divider'), dangerOption('移入回收站', 'trash'));
  return options;
}

function onCardMenu(bookmark: Bookmark, key: string | number): void {
  switch (String(key)) {
    case 'restore':
      restoreOne(bookmark);
      break;
    case 'purge':
      confirmPurgeOne(bookmark);
      break;
    case 'icon':
      void fetchIcon(bookmark);
      break;
    case 'edit':
      editBookmark(bookmark);
      break;
    case 'trash':
      deleteBookmark(bookmark);
      break;
    default:
      break;
  }
}

/* ------------------------------- 批量 / 回收站 ------------------------------- */

function isSelected(id: string): boolean {
  return selectedIds.value.has(id);
}

function toggleSelect(id: string): void {
  const next = new Set(selectedIds.value);
  if (next.has(id)) next.delete(id);
  else next.add(id);
  selectedIds.value = next;
  selectionAnchor.value = id;
}

function selectRange(id: string): void {
  const list = items.value.map((bookmark) => bookmark.id);
  const to = list.indexOf(id);
  if (to < 0) return;

  const anchor = selectionAnchor.value;
  const from = anchor ? list.indexOf(anchor) : -1;
  if (from < 0) {
    selectedIds.value = new Set([id]);
    selectionAnchor.value = id;
    return;
  }

  const start = Math.min(from, to);
  const end = Math.max(from, to);
  selectedIds.value = new Set(list.slice(start, end + 1));
  selectionAnchor.value = id;
}

/** 点击复选框：Shift 连续选择，否则交给 change 正常切换 */
function onPickClick(bookmark: Bookmark, event: MouseEvent): void {
  if (event.shiftKey) {
    event.preventDefault();
    event.stopPropagation();
    selectRange(bookmark.id);
    return;
  }
  toggleSelect(bookmark.id);
}

function onCardClick(bookmark: Bookmark, event: MouseEvent): void {
  if (!selecting.value) {
    if (!isTrash.value) openBookmark(bookmark);
    return;
  }
  if (event.shiftKey) {
    event.preventDefault();
    selectRange(bookmark.id);
    return;
  }
  toggleSelect(bookmark.id);
}

/** 触摸端长按书签卡片：仅在已进入多选且存在选中项时从锚点做区间选择 */
function onCardLongPress(bookmark: Bookmark): void {
  if (!selecting.value || selectedIds.value.size === 0 || !selectionAnchor.value) return;
  if (selectedIds.value.has(bookmark.id)) {
    selectionAnchor.value = bookmark.id;
    return;
  }
  selectRange(bookmark.id);
}

function clearSelection(): void {
  selectionAnchor.value = null;
  if (selectedIds.value.size > 0) selectedIds.value = new Set();
}

function toggleSelectMode(): void {
  selecting.value = !selecting.value;
  if (selecting.value) {
    endDrag();
    exitGroupSelectMode();
  } else clearSelection();
}

function exitSelectMode(): void {
  if (!selecting.value) return;
  clearSelection();
  selecting.value = false;
}

function toggleGroupSelectMode(): void {
  groupSelecting.value = !groupSelecting.value;
  if (groupSelecting.value) {
    endDrag();
    exitSelectMode();
  } else clearGroupSelection();
}

function exitGroupSelectMode(): void {
  if (!groupSelecting.value) return;
  clearGroupSelection();
  groupSelecting.value = false;
}

onKeyStroke('Escape', () => {
  if (selecting.value) exitSelectMode();
  if (groupSelecting.value) exitGroupSelectMode();
});

function toggleSelectAll(): void {
  selectionAnchor.value = null;
  if (allPageSelected.value) {
    selectedIds.value = new Set();
    return;
  }
  selectedIds.value = new Set(items.value.map((bookmark) => bookmark.id));
}

/** 按当前展示顺序收集选中的书签 ID，隐藏的残留选中项追加在后面 */
function selectedBookmarkIds(): string[] {
  const ordered = items.value
    .filter((bookmark) => selectedIds.value.has(bookmark.id))
    .map((bookmark) => bookmark.id);
  const seen = new Set(ordered);
  for (const id of selectedIds.value) {
    if (!seen.has(id)) {
      seen.add(id);
      ordered.push(id);
    }
  }
  return ordered;
}

/** 按当前分组树展示顺序收集选中的分组 ID */
function selectedGroupIds(): string[] {
  const ordered = flatVisibleGroups.value
    .map((row) => row.id)
    .filter((id) => groupSelection.value.has(id));
  const seen = new Set(ordered);
  for (const id of groupSelection.value) {
    if (!seen.has(id)) {
      seen.add(id);
      ordered.push(id);
    }
  }
  return ordered;
}

async function moveBookmarks(ids: string[], groupId: string | null): Promise<string[]> {
  await bookmarksApi.move(ids, groupId);
  applyMoveLocally(ids, groupId);
  return ids;
}

async function batchMove(): Promise<void> {
  const ids = selectedBookmarkIds();
  if (ids.length === 0 || batchBusy.value) return;
  const groupId = batchGroupId.value === '__root__' ? null : batchGroupId.value;

  batchBusy.value = 'move';
  markSelfWrite(ids);
  try {
    const moved = await moveBookmarks(ids, groupId);
    clearSelection();
    message.success(`已移动 ${moved.length} 个书签`);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    batchBusy.value = '';
  }
}

function batchTrash(): void {
  const ids = selectedBookmarkIds();
  if (ids.length === 0 || batchBusy.value) return;
  dialog.warning({
    title: '批量移入回收站',
    content: `选中的 ${ids.length} 个书签将移入回收站。`,
    positiveText: '移入回收站',
    negativeText: '取消',
    onPositiveClick: async () => {
      batchBusy.value = 'trash';
      markSelfWrite(ids);
      const succeeded: string[] = [];
      try {
        await bookmarksApi.trash(ids);
        succeeded.push(...ids);
        clearSelection();
        message.success(`已移入回收站 ${succeeded.length} 个书签`);
      } catch (error) {
        message.error((error as Error).message);
      } finally {
        if (succeeded.length > 0) {
          const removed = removeLocalItems(succeeded);
          applyTrashedCounts(removed);
        }
        batchBusy.value = '';
      }
    },
  });
}

async function restoreBookmarks(ids: string[], groupId: string | null = null): Promise<void> {
  if (ids.length === 0 || batchBusy.value) return;

  batchBusy.value = 'restore';
  markSelfWrite(ids);
  const succeeded: string[] = [];
  try {
    await bookmarksApi.restore(ids, groupId);
    succeeded.push(...ids);
    clearSelection();
    message.success(`已恢复 ${succeeded.length} 个书签`);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    if (succeeded.length > 0) {
      // 恢复后书签离开回收站列表；计数记到用户选择的目标分组下
      const removed = removeLocalItems(succeeded);
      applyRestoredCounts(removed, groupId);
    }
    batchBusy.value = '';
  }
}

function batchRestore(): void {
  const groupId = batchRestoreGroupId.value === '__root__' ? null : batchRestoreGroupId.value;
  void restoreBookmarks(selectedBookmarkIds(), groupId);
}

function restoreOne(bookmark: Bookmark): void {
  restoreDialogIds.value = [bookmark.id];
  restoreDialogGroup.value = '__root__';
  restoreDialogOpen.value = true;
}

function closeRestoreDialog(): void {
  restoreDialogOpen.value = false;
  restoreDialogIds.value = [];
}

async function submitRestoreDialog(): Promise<void> {
  const ids = [...restoreDialogIds.value];
  if (ids.length === 0 || batchBusy.value) return;
  const groupId = restoreDialogGroup.value === '__root__' ? null : restoreDialogGroup.value;
  restoreDialogOpen.value = false;
  restoreDialogIds.value = [];
  await restoreBookmarks(ids, groupId);
}

async function purgeBookmarks(ids: string[]): Promise<void> {
  if (ids.length === 0 || batchBusy.value) return;
  batchBusy.value = 'purge';
  markSelfWrite(ids);
  const succeeded: string[] = [];
  try {
    await bookmarksApi.purge(ids);
    succeeded.push(...ids);
    clearSelection();
    message.success(`已彻底删除 ${succeeded.length} 个书签`);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    if (succeeded.length > 0) {
      const removed = removeLocalItems(succeeded);
      if (removed.length > 0) adjustCounts({ trash: -removed.length });
    }
    batchBusy.value = '';
  }
}

function confirmBatchPurge(): void {
  const ids = selectedBookmarkIds();
  if (ids.length === 0) return;
  dialog.warning({
    title: '彻底删除',
    content: `选中的 ${ids.length} 个书签将被永久删除，无法恢复。`,
    positiveText: '彻底删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      await purgeBookmarks(ids);
    },
  });
}

function confirmPurgeOne(bookmark: Bookmark): void {
  dialog.warning({
    title: '彻底删除',
    content: `「${bookmark.title}」将被永久删除，无法恢复。`,
    positiveText: '彻底删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      await purgeBookmarks([bookmark.id]);
    },
  });
}

function confirmEmptyTrash(): void {
  if (batchBusy.value) return;
  dialog.warning({
    title: '清空回收站',
    content: '回收站里的所有书签都会被永久删除，无法恢复。',
    positiveText: '清空',
    negativeText: '取消',
    onPositiveClick: async () => {
      batchBusy.value = 'empty';
      markSelfWrite(items.value.map((item) => item.id));
      try {
        const result = await bookmarksApi.emptyTrash();
        clearSelection();
        items.value = [];
        total.value = 0;
        nextCursor.value = null;
        adjustCounts({ trash: -counts.value.trash });
        message.success(`已清空 ${result.purged} 个书签`);
      } catch (error) {
        message.error((error as Error).message);
      } finally {
        batchBusy.value = '';
      }
    },
  });
}

/* ------------------------------- 分组操作 ------------------------------- */

function openGroupDialog(parentId: string | null = null): void {
  groupParentId.value = parentId;
  groupName.value = '';
  groupDialog.value = true;
  groupGuard.markClean();
}

async function submitGroup(): Promise<void> {
  if (groupSaving.value) return;
  const name = groupName.value.trim();
  if (!name) {
    message.warning('请输入分组名称');
    return;
  }

  groupSaving.value = true;
  markSelfWrite('kind:group-created');
  try {
    const group = await bookmarksApi.createGroup(name, groupParentId.value);
    groupName.value = '';
    closeGroupNow();
    if (groupParentId.value) expanded.value[groupParentId.value] = true;
    groups.value = [...groups.value, group];
    selectGroup(group.id);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    groupSaving.value = false;
  }
}

async function renameGroup(id: string, name: string): Promise<void> {
  markSelfWrite([id]);
  try {
    const updated = await bookmarksApi.updateGroup(id, { name });
    groups.value = groups.value.map((group) => (group.id === id ? updated : group));
  } catch (error) {
    message.error((error as Error).message);
  }
}

function deleteGroup(id: string): void {
  const group = groups.value.find((item) => item.id === id);
  if (!group) return;

  dialog.warning({
    title: '删除分组',
    content: `「${group.name}」和它的子分组会被删除，里面的书签会移入回收站。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        const ids = collectGroupIds([id]);
        markSelfWrite(ids);
        await bookmarksApi.removeGroup(id);
        removeLocalGroups(ids);
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

/* ------------------------------- 分组批量操作 ------------------------------- */

async function reorderGroups(ids: string[], parentId: string | null): Promise<string[]> {
  await bookmarksApi.reorderGroups(ids, parentId);
  applyGroupOrder(ids, parentId);
  return ids;
}

async function batchMoveGroups(): Promise<void> {
  const ids = selectedGroupIds();
  if (ids.length === 0 || batchBusy.value) return;
  const parentId = batchGroupParent.value === '__root__' ? null : batchGroupParent.value;

  batchBusy.value = 'moveGroups';
  markSelfWrite(ids);
  try {
    const moved = await reorderGroups(ids, parentId);
    message.success(`已移动 ${moved.length} 个分组`);
    if (parentId) expanded.value[parentId] = true;
    clearGroupSelection();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    batchBusy.value = '';
  }
}

function confirmBatchDeleteGroups(): void {
  const ids = selectedGroupIds();
  if (ids.length === 0 || batchBusy.value) return;

  dialog.warning({
    title: '批量删除分组',
    content: `将删除 ${ids.length} 个分组及其子分组，书签会移入回收站，相关分享会失效。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      batchBusy.value = 'deleteGroups';
      const selected = new Set(ids);
      const groupById = new Map(groups.value.map((group) => [group.id, group]));
      const topmost = ids.filter((id) => {
        let parent = groupById.get(id)?.parentId ?? null;
        while (parent) {
          if (selected.has(parent)) return false;
          parent = groupById.get(parent)?.parentId ?? null;
        }
        return true;
      });
      const removedIds = collectGroupIds(topmost);
      let removed = 0;
      markSelfWrite(collectGroupIds(ids));
      try {
        const result = await bookmarksApi.removeGroups(topmost);
        removed = result.removed;
        message.success(`已删除 ${removed} 个分组`);
        clearGroupSelection();
      } catch (error) {
        message.error((error as Error).message);
      } finally {
        if (removedIds.size > 0) removeLocalGroups(removedIds);
        batchBusy.value = '';
      }
    },
  });
}

/* ------------------------------- 拖拽排序 ------------------------------- */

/** 回收站、多选或分组多选时禁止拖拽排序 */
const canDragBookmark = computed(() => !isTrash.value && !selecting.value);
const canDragGroup = computed(() => !groupSelecting.value);

function siblingGroups(parentId: string | null): BookmarkGroup[] {
  return groups.value
    .filter((group) => group.parentId === parentId)
    .sort((a, b) => a.sortOrder - b.sortOrder || a.name.localeCompare(b.name));
}

function startBookmarkDrag(bookmark: Bookmark, event: DragEvent): void {
  if (!canDragBookmark.value) return;
  const ids = selectedIds.value.has(bookmark.id) ? selectedBookmarkIds() : [bookmark.id];
  dragging.value = { type: 'bookmark', id: bookmark.id, ids };
  if (event.dataTransfer) {
    event.dataTransfer.effectAllowed = 'move';
    event.dataTransfer.setData(
      'text/plain',
      ids.length > 1 ? `${ids.length} 个书签` : bookmark.url,
    );
    event.dataTransfer.setData('application/x-haven-bookmarks', ids.join(','));
  }
}

function startGroupDrag(id: string): void {
  if (!canDragGroup.value) return;
  dragging.value = { type: 'group', id };
}

function endDrag(): void {
  dragging.value = null;
  cardDropTarget.value = null;
}

function clearCardDropTarget(): void {
  cardDropTarget.value = null;
}

function cardDropPosition(target: HTMLElement, event: DragEvent): 'before' | 'after' {
  const rect = target.getBoundingClientRect();
  return event.clientX - rect.left < rect.width / 2 ? 'before' : 'after';
}

function onCardDragOver(bookmark: Bookmark, event: DragEvent): void {
  if (!canDragBookmark.value || dragging.value?.type !== 'bookmark') return;
  if (dragging.value.id === bookmark.id || dragging.value.ids?.includes(bookmark.id)) {
    clearCardDropTarget();
    return;
  }
  if (isMultiDrag.value ? !canDropMultiOnCard.value : !canReorder.value) return;
  event.preventDefault();
  event.stopPropagation();

  const position = isMultiDrag.value
    ? null
    : cardDropPosition(event.currentTarget as HTMLElement, event);
  const current = cardDropTarget.value;
  if (current?.id === bookmark.id && current.position === position) return;
  cardDropTarget.value = { id: bookmark.id, position };
}

function onCardDragLeave(bookmark: Bookmark, event: DragEvent): void {
  if (cardDropTarget.value?.id !== bookmark.id) return;
  // 指针移到卡片子元素上时不要清除落点，避免标记闪烁
  const related = event.relatedTarget as Node | null;
  if (related && (event.currentTarget as HTMLElement).contains(related)) return;
  cardDropTarget.value = null;
}

async function onCardDrop(bookmark: Bookmark, event?: DragEvent): Promise<void> {
  const drag = dragging.value;
  const group = currentGroupKey.value;
  const multiAllowed = canDropMultiOnCard.value;
  const target = cardDropTarget.value;
  cardDropTarget.value = null;
  dragging.value = null;
  if (drag?.type !== 'bookmark' || !canDragBookmark.value) return;
  if (drag.id === bookmark.id || drag.ids?.includes(bookmark.id)) return;

  const ids = drag.ids ?? [drag.id];

  try {
    if (ids.length > 1) {
      // 多选拖到卡片只在具体分组里移动，全部 / 搜索 / 未分类视图不启用
      if (!multiAllowed) return;
      const targetGroup = bookmark.groupId ?? null;
      const sameGroup = targetGroup === (group === 'all' || group === 'trash' ? undefined : group);
      if (sameGroup) return;

      markSelfWrite(ids);
      const moved = await moveBookmarks(ids, targetGroup);
      clearSelection();
      message.success(`已移动 ${moved.length} 个书签`);
      return;
    }

    if (!canReorder.value || group === 'all' || group === 'trash') return;

    const position =
      target?.id === bookmark.id && target.position
        ? target.position
        : event
          ? cardDropPosition(event.currentTarget as HTMLElement, event)
          : 'before';
    markSelfWrite([drag.id]);
    await bookmarksApi.position(drag.id, {
      groupId: group === null ? null : group,
      beforeId: position === 'before' ? bookmark.id : null,
      afterId: position === 'after' ? bookmark.id : null,
    });
    reorderLocally(drag.id, bookmark.id, position);
  } catch (error) {
    message.error((error as Error).message);
  }
}

function onGridDragOver(event: DragEvent): void {
  if (!canDragBookmark.value || dragging.value?.type !== 'bookmark') return;
  if (isMultiDrag.value) {
    if (!canDropMultiOnCard.value) return;
  } else if (!canReorder.value) {
    return;
  }
  clearCardDropTarget();
  event.preventDefault();
}

async function onGridDrop(): Promise<void> {
  const drag = dragging.value;
  const group = currentGroupKey.value;
  dragging.value = null;
  cardDropTarget.value = null;
  if (drag?.type !== 'bookmark' || !canDragBookmark.value) return;

  const ids = drag.ids ?? [drag.id];

  try {
    if (ids.length > 1) {
      if (query.value.trim() || group === 'all' || group === 'trash') return;
      markSelfWrite(ids);
      const moved = await moveBookmarks(ids, group === null ? null : group);
      clearSelection();
      message.success(`已移动 ${moved.length} 个书签`);
      return;
    }

    if (!canReorder.value || group === 'all' || group === 'trash') return;

    markSelfWrite([drag.id]);
    const last = items.value.filter((item) => item.id !== drag.id).at(-1);
    // 还有未加载分页时最后一张卡片不是真正末尾，发送无锚点让服务端追加到分组末尾
    const afterId = nextCursor.value ? null : (last?.id ?? null);
    await bookmarksApi.position(drag.id, {
      groupId: group === null ? null : group,
      afterId,
    });
    reorderLocally(drag.id, null, 'end');
  } catch (error) {
    message.error((error as Error).message);
  }
}

async function dropOnGroup(targetId: string | null, position: DropPosition): Promise<void> {
  const drag = dragging.value;
  dragging.value = null;
  cardDropTarget.value = null;
  if (!drag || groupSelecting.value || (drag.type === 'bookmark' && !canDragBookmark.value)) return;

  try {
    if (drag.type === 'bookmark') {
      const ids = drag.ids ?? [drag.id];
      if (ids.length > 1) {
        markSelfWrite(ids);
        const moved = await moveBookmarks(ids, targetId);
        clearSelection();
        message.success(`已移动 ${moved.length} 个书签到${targetId ? '目标分组' : '未分类'}`);
        return;
      }

      markSelfWrite([drag.id]);
      await bookmarksApi.position(drag.id, { groupId: targetId });
      applySingleMoveLocally(drag.id, targetId);
      return;
    }

    if (drag.id === targetId) return;

    let parentId: string | null;
    let ids: string[];

    if (position === 'inside') {
      parentId = targetId;
      ids = siblingGroups(parentId)
        .map((group) => group.id)
        .filter((id) => id !== drag.id);
      ids.push(drag.id);
    } else {
      const target = targetId ? groups.value.find((group) => group.id === targetId) : null;
      parentId = target?.parentId ?? null;
      ids = siblingGroups(parentId)
        .map((group) => group.id)
        .filter((id) => id !== drag.id);
      const index = target ? ids.indexOf(target.id) : ids.length;
      ids.splice(position === 'before' ? index : index + 1, 0, drag.id);
    }

    markSelfWrite(ids);
    await reorderGroups(ids, parentId);
  } catch (error) {
    message.error((error as Error).message);
  }
}

/* ------------------------------ 导入 / 导出 ------------------------------ */

function triggerImport(): void {
  importInput.value?.click();
}

async function onImportChange(event: Event): Promise<void> {
  const input = event.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = '';
  if (!file) return;

  importing.value = true;
  try {
    const text = await file.text();
    markSelfWrite('kind:bookmarks-imported');
    const result = await bookmarksApi.importHtml(text);
    // 导入接口只返回数量、不回传条目，无法本地补数据，这里保留一次刷新（静默刷新也会保留树/列表滚动位置）
    await load();
    if (result.bookmarks === 0 && result.groups === 0) {
      message.warning(
        result.skipped > 0
          ? `没有新增书签，${result.skipped} 个已存在或链接无效`
          : '没有找到可导入的书签',
      );
    } else {
      message.success(
        `已导入 ${result.bookmarks} 个书签、${result.groups} 个分组` +
          (result.skipped > 0 ? `，跳过 ${result.skipped} 个重复项` : ''),
      );
    }
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    importing.value = false;
  }
}

async function exportBookmarksFile(): Promise<void> {
  exporting.value = true;
  try {
    const blob = await bookmarksApi.exportHtml();
    const url = URL.createObjectURL(blob);
    const anchor = document.createElement('a');
    anchor.href = url;
    anchor.download = `bookmarks-${new Date().toISOString().slice(0, 10)}.html`;
    document.body.appendChild(anchor);
    anchor.click();
    anchor.remove();
    URL.revokeObjectURL(url);
    message.success('已导出浏览器书签文件');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    exporting.value = false;
  }
}
</script>

<template>
  <div ref="root" class="bookmarks-app" :class="{ compact }">
    <TopProgress :active="refreshing || loadingMore" />
    <div v-if="treeOpen" class="backdrop" @click="treeOpen = false" />

    <aside class="sidebar h-sidebar" :class="{ open: treeOpen }">
      <div class="side-head h-sidebar-head">
        <div class="side-head-actions h-sidebar-actions">
          <MultiSelectButton :active="groupSelecting" @toggle="toggleGroupSelectMode" />
          <NButton
            quaternary
            size="small"
            class="side-add h-icon-btn"
            title="新建分组"
            aria-label="新建分组"
            @click="openGroupDialog(null)"
          >
            <template #icon><IconPlus /></template>
          </NButton>
        </div>
      </div>

      <SelectionBar
        v-if="selectedGroupCount > 0"
        :count="selectedGroupCount"
        unit="个分组"
        :all-selected="allGroupsSelected"
        @toggle-all="toggleAllGroups"
        @clear="exitGroupSelectMode"
      >
        <FolderSelect
          v-model="batchGroupParent"
          size="tiny"
          :nodes="groups"
          root-label="根目录（未分类）"
          root-value="__root__"
          :exclude-ids="blockedGroupIds"
          placeholder="移动到"
          class="group-move-select"
        />
        <NButton
          size="tiny"
          :loading="batchBusy === 'moveGroups'"
          :disabled="Boolean(batchBusy)"
          @click="batchMoveGroups"
        >
          移动
        </NButton>
        <NButton
          size="tiny"
          type="error"
          ghost
          :disabled="Boolean(batchBusy)"
          @click="confirmBatchDeleteGroups"
        >
          删除
        </NButton>
      </SelectionBar>

      <BookmarkGroupTree
        ref="treeRef"
        :data-long-press-select="groupSelecting && groupSelection.size > 0 ? '' : undefined"
        :groups="groups"
        :selected-id="selected"
        :selected-group-ids="groupSelection"
        :expanded="expanded"
        :counts="countsMap"
        :total="counts.all"
        :ungrouped="counts.ungrouped"
        :drag-type="dragging?.type ?? null"
        :dragging-id="dragging?.id ?? null"
        :select-mode="groupSelecting"
        @select="onGroupSelect"
        @pick="pickGroup"
        @toggle="toggleGroup"
        @add-group="openGroupDialog"
        @rename="renameGroup"
        @delete="deleteGroup"
        @drag-start="startGroupDrag"
        @drag-end="endDrag"
        @drop-on-group="dropOnGroup"
        @long-press="onGroupLongPress"
      />

      <footer class="side-foot h-sidebar-foot">
        <button
          type="button"
          class="foot-btn h-sidebar-foot-btn"
          :class="{ 'is-active': isTrash }"
          :title="counts.trash > 0 ? `回收站（${counts.trash} 个书签）` : '回收站'"
          @click="onGroupSelect('trash')"
        >
          <TrashIcon />
          <span>回收站</span>
          <span
            v-if="counts.trash > 0"
            class="h-sidebar-count"
            :title="`回收站共 ${counts.trash} 个书签`"
          >
            {{ counts.trash > 99 ? '99+' : counts.trash }}
          </span>
        </button>
      </footer>
    </aside>

    <main class="main">
      <header class="topbar">
        <NButton
          quaternary
          size="small"
          class="tool only-compact h-icon-btn"
          title="分组"
          aria-label="分组"
          @click="treeOpen = !treeOpen"
        >
          <template #icon><IconPanelLeft /></template>
        </NButton>

        <div class="search-wrap">
          <SearchInput
            v-model="searchText"
            placeholder="搜索标题、网址、标签…"
            :busy="listBusy"
            @search="submitSearch"
          />
        </div>

        <MultiSelectButton :active="selecting" @toggle="toggleSelectMode" />
        <NButton
          quaternary
          size="small"
          class="tool h-icon-btn"
          title="导入浏览器书签 HTML"
          aria-label="导入书签"
          :disabled="importing"
          :loading="importing"
          @click="triggerImport"
        >
          <template #icon><IconUpload /></template>
        </NButton>
        <NButton
          quaternary
          size="small"
          class="tool h-icon-btn"
          title="导出浏览器书签 HTML"
          aria-label="导出书签"
          :disabled="exporting"
          :loading="exporting"
          @click="exportBookmarksFile"
        >
          <template #icon><IconDownload /></template>
        </NButton>
        <NButton
          size="small"
          type="primary"
          class="add-btn"
          title="添加书签"
          aria-label="添加书签"
          @click="addBookmark"
        >
          <template #icon><IconBookmarkPlus /></template>
          <span v-if="!compact" class="add-text">添加书签</span>
        </NButton>
      </header>

      <input
        ref="importInput"
        type="file"
        accept=".html,.htm,text/html"
        hidden
        @change="onImportChange"
      />

      <div class="content-head">
        <h2>{{ query ? `搜索「${query}」` : currentName }}</h2>
        <div class="head-actions">
          <span>{{ total }} 个{{ isTrash ? '已删除' : '' }}书签</span>
          <NButton
            v-if="shareGroup"
            text
            size="tiny"
            class="head-btn"
            title="分享当前分组"
            @click="shareOpen = true"
          >
            <template #icon><IconShare2 /></template>
            分享
          </NButton>
          <NButton
            v-if="isTrash && total"
            text
            size="tiny"
            type="error"
            class="head-btn"
            @click="confirmEmptyTrash"
          >
            清空回收站
          </NButton>
        </div>
      </div>

      <div
        ref="contentRef"
        class="content"
        :data-long-press-select="selecting && selectedIds.size > 0 ? '' : undefined"
        @dragend="endDrag"
      >
        <SelectionBar
          v-if="selectedCount > 0"
          :count="selectedCount"
          :all-selected="allPageSelected"
          @toggle-all="toggleSelectAll"
          @clear="exitSelectMode"
        >
          <template v-if="!isTrash">
            <FolderSelect
              v-model="batchGroupId"
              size="tiny"
              :nodes="groups"
              root-label="未分类"
              root-value="__root__"
              class="batch-select"
            />
            <NButton
              size="tiny"
              :loading="batchBusy === 'move'"
              :disabled="Boolean(batchBusy)"
              @click="batchMove"
            >
              移动
            </NButton>
            <NButton
              size="tiny"
              type="error"
              ghost
              :disabled="Boolean(batchBusy)"
              @click="batchTrash"
            >
              删除
            </NButton>
          </template>
          <template v-else>
            <FolderSelect
              v-model="batchRestoreGroupId"
              size="tiny"
              :nodes="groups"
              root-label="未分类"
              root-value="__root__"
              placeholder="恢复到"
              class="batch-select"
            />
            <NButton
              size="tiny"
              :loading="batchBusy === 'restore'"
              :disabled="Boolean(batchBusy)"
              @click="batchRestore"
            >
              恢复
            </NButton>
            <NButton
              size="tiny"
              type="error"
              ghost
              :disabled="Boolean(batchBusy)"
              @click="confirmBatchPurge"
            >
              彻底删除
            </NButton>
          </template>
        </SelectionBar>

        <ListSkeleton v-if="initialLoading" variant="grid" :count="8" />

        <div v-else-if="total === 0" class="empty">
          <CatEmpty
            :text="
              query ? '没有匹配的书签' : isTrash ? '回收站是空的，猫也找不到东西' : '这里还没有书签'
            "
            :hint="
              query
                ? '换个关键词，猫再翻翻书签'
                : isTrash
                  ? '删除的书签会先来这里待着'
                  : '收藏喜欢的网页，下次一点就到'
            "
          >
            <NButton v-if="!query && !isTrash" size="small" @click="addBookmark">
              添加第一个书签
            </NButton>
          </CatEmpty>
        </div>

        <template v-else>
          <NVirtualList
            ref="contentListRef"
            class="card-list h-vl-inset-x"
            :items="cardRows"
            :item-size="contentRowSize"
            item-resizable
            key-field="key"
            :padding-top="contentListInsetTop"
            :padding-bottom="8 + contentListInsetBottom + contentBackToTopClearance"
            @scroll="onContentScroll"
            @dragover="onGridDragOver"
            @drop.prevent="onGridDrop"
          >
            <template #default="{ item: row }">
              <div
                class="grid-row"
                :style="{
                  gridTemplateColumns: `repeat(${gridColumns}, minmax(0, 1fr))`,
                  gap: `${gridGap}px`,
                  paddingBottom: `${gridGap}px`,
                }"
              >
                <article
                  v-for="bookmark in row.items"
                  :key="bookmark.id"
                  class="card"
                  :class="{
                    dragging: dragging?.type === 'bookmark' && dragging.id === bookmark.id,
                    'drag-source': isMultiDrag && draggingIds.includes(bookmark.id),
                    'drop-target':
                      cardDropTarget?.id === bookmark.id && cardDropTarget?.position === null,
                    'drop-before':
                      cardDropTarget?.id === bookmark.id && cardDropTarget?.position === 'before',
                    'drop-after':
                      cardDropTarget?.id === bookmark.id && cardDropTarget?.position === 'after',
                    selected: isSelected(bookmark.id),
                    'is-trash': isTrash,
                  }"
                  :title="bookmark.url"
                  :draggable="canDragBookmark"
                  v-long-press="() => onCardLongPress(bookmark)"
                  @dragstart="startBookmarkDrag(bookmark, $event)"
                  @dragover="onCardDragOver(bookmark, $event)"
                  @dragleave="onCardDragLeave(bookmark, $event)"
                  @drop.stop.prevent="onCardDrop(bookmark, $event)"
                  @click="onCardClick(bookmark, $event)"
                >
                  <div class="card-top">
                    <SelectionCheck
                      v-if="selecting"
                      class="pick"
                      :checked="isSelected(bookmark.id)"
                      :label="`选择 ${bookmark.title}`"
                      @pick="onPickClick(bookmark, $event)"
                    />

                    <Favicon
                      :bookmark-id="bookmark.id"
                      :icon="bookmark.icon"
                      :title="bookmark.title"
                      :url="bookmark.url"
                    />

                    <div class="card-meta">
                      <MarqueeText class="card-title" mode="hover" :speed="30">
                        <HighlightText :text="bookmark.title" :query="query" />
                      </MarqueeText>
                      <MarqueeText class="card-host" mode="hover" :speed="30">
                        <HighlightText :text="hostOf(bookmark.url)" :query="query" />
                      </MarqueeText>
                    </div>

                    <NDropdown
                      trigger="click"
                      :options="cardMenuOptions(bookmark)"
                      @select="(key) => onCardMenu(bookmark, key)"
                    >
                      <NButton
                        quaternary
                        size="tiny"
                        class="act more h-icon-btn"
                        title="更多"
                        aria-label="更多"
                        @click.stop
                        @mousedown.stop
                      >
                        <template #icon><IconMoreHorizontal /></template>
                      </NButton>
                    </NDropdown>
                  </div>

                  <p v-if="bookmark.description" class="card-desc">
                    <HighlightText :text="bookmark.description" :query="query" />
                  </p>

                  <div v-if="bookmark.tags.length > 0" class="tags">
                    <span v-for="tag in bookmark.tags" :key="tag" class="tag"
                      >#<HighlightText :text="tag" :query="query"
                    /></span>
                  </div>
                </article>
              </div>
            </template>
          </NVirtualList>
        </template>

        <BackToTop :container="contentListContainer" />
      </div>
    </main>

    <FormDialog
      :show="groupDialog"
      title="新建分组"
      width="sm"
      @mask-click="confirmGroupMask"
      @esc="closeGroupNow"
      @update:show="(value) => !value && closeGroupNow()"
    >
      <NForm label-placement="top" size="small">
        <FormField label="分组名称" required>
          <NInput v-model:value="groupName" placeholder="分组名称" />
        </FormField>
      </NForm>
      <template #footer>
        <FormActions
          :loading="groupSaving"
          submit-text="创建"
          @cancel="closeGroupNow()"
          @submit="submitGroup"
        />
      </template>
    </FormDialog>

    <BookmarkDialog
      v-model:show="bookmarkDialog"
      :bookmark="editing"
      :groups="groups"
      :default-group-id="defaultGroupId"
      @saving="onBookmarkSaving"
      @saved="onBookmarkSaved"
    />

    <FormDialog
      :show="restoreDialogOpen"
      title="恢复书签"
      width="sm"
      @mask-click="closeRestoreDialog"
      @esc="closeRestoreDialog"
      @update:show="(value) => !value && closeRestoreDialog()"
    >
      <NForm label-placement="top" size="small">
        <FormField label="恢复到分组">
          <FolderSelect
            v-model="restoreDialogGroup"
            size="small"
            :nodes="groups"
            root-label="未分类"
            root-value="__root__"
            placeholder="未分类"
          />
        </FormField>
      </NForm>
      <template #footer>
        <FormActions
          :loading="batchBusy === 'restore'"
          submit-text="恢复"
          @cancel="closeRestoreDialog"
          @submit="submitRestoreDialog"
        />
      </template>
    </FormDialog>

    <ShareDialog
      v-if="shareGroup"
      v-model:show="shareOpen"
      kind="bookmark_group"
      :target="shareGroup.id"
      :title="shareGroup.name"
    />
  </div>
</template>

<style scoped>
.bookmarks-app {
  position: relative;
  display: flex;
  height: 100%;
  min-height: 0;
  background: var(--h-surface);
}

.group-move-select {
  width: 9rem;
  max-width: 100%;
}

.main {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
}

/* ------------------------------- 顶栏 ------------------------------- */
.topbar {
  display: flex;
  flex-shrink: 0;
  gap: 0.5rem;
  align-items: center;
  height: 3.25rem;
  padding: 0 0.875rem;
  border-bottom: 1px solid var(--h-border);
}

.search-wrap {
  flex: 1;
  min-width: 0;
}

.search {
  display: flex;
  flex: 1;
  gap: 0.375rem;
  align-items: center;
  min-width: 0;
  height: 2.25rem;
  padding: 0 0.375rem 0 0.625rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.625rem;
  transition:
    border-color 0.15s ease,
    box-shadow 0.15s ease;
}

.search:focus-within {
  border-color: var(--h-primary-border);
  box-shadow: 0 0 0 3px color-mix(in oklab, var(--h-primary) 12%, transparent);
}

.search-icon {
  flex-shrink: 0;
  font-size: 0.875rem;
  color: var(--h-text-dim);
}

.search input {
  flex: 1;
  width: 100%;
  min-width: 0;
  font-size: 0.8125rem;
  color: var(--h-text);
  background: transparent;
  border: 0;
  outline: none;
}

.search input::placeholder {
  color: var(--h-text-dim);
}

.search input::-webkit-search-cancel-button {
  display: none;
}

.clear {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.5rem;
  height: 1.5rem;
  padding: 0;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.clear:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.search-go {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
  padding: 0;
  color: var(--h-on-primary);
  cursor: pointer;
  background: var(--h-primary);
  border: 0;
  border-radius: 0.4375rem;
  transition: background 0.15s ease;
}

.search-go:hover {
  background: var(--h-primary-hover);
}

.tool {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 2.125rem;
  height: 2.125rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 0.5625rem;
}

.tool:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.tool:disabled {
  cursor: not-allowed;
  opacity: 0.4;
}

.add-btn {
  display: flex;
  flex-shrink: 0;
  gap: 0.25rem;
  align-items: center;
  height: 2.125rem;
  padding: 0 0.75rem;
  font-size: 0.8125rem;
  color: var(--h-on-primary);
  cursor: pointer;
  background: var(--h-primary);
  border: 0;
  border-radius: 0.5625rem;
}

.add-btn:hover {
  background: var(--h-primary-hover);
}

/* ------------------------------- 内容 ------------------------------- */
.content-head {
  display: flex;
  flex-shrink: 0;
  flex-wrap: wrap;
  gap: 0.5rem 0.75rem;
  align-items: center;
  justify-content: space-between;
  padding: 0.875rem 1rem 0.625rem;
}

.content-head h2 {
  min-width: 0;
  margin: 0;
  overflow: hidden;
  font-size: 1rem;
  font-weight: 600;
  color: var(--h-text-strong);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.content-head span {
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.head-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 0.375rem;
  align-items: center;
}

.head-btn {
  display: inline-flex;
  gap: 0.25rem;
  align-items: center;
  height: 1.75rem;
  padding: 0 0.625rem;
  font-size: 0.6875rem;
  color: var(--h-text);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 999rem;
}

.head-btn:hover {
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.head-btn.danger {
  color: var(--h-danger);
}

.head-btn.danger:hover {
  color: var(--h-danger);
  background: color-mix(in oklab, var(--h-danger) 12%, transparent);
  border-color: color-mix(in oklab, var(--h-danger) 35%, transparent);
}

.batch-select {
  max-width: min(11rem, 100%);
}

.pick {
  position: relative;
  flex-shrink: 0;
  margin-left: -0.4375rem;
}

.card.selected {
  background: color-mix(in oklab, var(--h-primary-soft) 78%, var(--h-surface) 22%);
  border-color: var(--h-primary-border);
  box-shadow: inset 0 0 0 1px var(--h-primary-border);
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

.content > :not(.card-list):not(.h-back-to-top) {
  width: auto;
  margin-right: 1rem;
  margin-left: 1rem;
}

.card-list {
  --h-vl-padding-x: 1rem;
  flex: 1;
  min-height: 0;
}

.grid-row {
  display: grid;
  box-sizing: border-box;
}

.hint {
  padding: 2rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
}

.empty {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.5rem;
  align-items: center;
  justify-content: center;
  color: var(--h-text-dim);
}

.empty-icon {
  font-size: 2.5rem;
  color: var(--h-primary);
  opacity: 0.7;
}

.empty p {
  margin: 0 0 0.5rem;
  font-size: 0.8125rem;
}

.card {
  position: relative;
  display: flex;
  flex-direction: column;
  box-sizing: border-box;
  gap: 0.625rem;
  padding: 0.875rem;
  overflow: hidden;
  cursor: pointer;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.875rem;
  box-shadow: 0 0.0625rem 0.125rem rgba(0, 0, 0, 0.04);
  transition:
    border-color 0.15s ease,
    background 0.15s ease,
    box-shadow 0.15s ease;
}

.card:hover {
  background: color-mix(in oklab, var(--h-surface) 92%, var(--h-primary) 3%);
  border-color: var(--h-primary-border);
  box-shadow: 0 0.625rem 1.5rem rgba(0, 0, 0, 0.12);
  z-index: 2;
}

.card.dragging,
.card.drag-source {
  opacity: 0.38;
}

.card.drop-target {
  background: var(--h-primary-soft);
  outline: 2px dashed var(--h-primary-border);
  outline-offset: 0.125rem;
}

.card.drop-before::before,
.card.drop-after::after {
  position: absolute;
  top: 0.375rem;
  bottom: 0.375rem;
  z-index: 3;
  width: 2px;
  background: var(--h-primary);
  border-radius: 999rem;
  content: '';
  pointer-events: none;
}

.card.drop-before::before {
  left: 0.25rem;
}

.card.drop-after::after {
  right: 0.25rem;
}

.card-top {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  min-width: 0;
}

.card-meta {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
}

.card-title {
  min-width: 0;
  font-size: 0.875rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.card-host {
  min-width: 0;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.card-desc {
  display: -webkit-box;
  margin: 0;
  overflow: hidden;
  font-size: 0.75rem;
  line-height: 1.55;
  color: var(--h-text-dim);
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
}

.tags {
  display: flex;
  flex-wrap: wrap;
  gap: 0.25rem;
}

.tag {
  padding: 0.0625rem 0.4375rem;
  font-size: 0.625rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border: 1px solid color-mix(in oklab, var(--h-primary) 18%, transparent);
  border-radius: 999rem;
}

.act {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
  font-size: 0.8125rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.act.more {
  flex-shrink: 0;
  opacity: 0.55;
}

.card:hover .act.more,
.card:focus-within .act.more,
.card.selected .act.more {
  opacity: 1;
}

.act:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

/* ------------------------------- 紧凑布局 ------------------------------- */
.only-compact {
  display: none;
}

.bookmarks-app.compact .only-compact {
  display: flex;
}

.bookmarks-app.compact .add-text {
  display: none;
}

.bookmarks-app.compact .add-btn {
  justify-content: center;
  width: 2rem;
  padding: 0;
}

.bookmarks-app.compact .sidebar {
  position: absolute;
  top: 0;
  bottom: 0;
  left: 0;
  z-index: 20;
  width: var(--h-sidebar-compact-width);
  transform: translateX(-100%);
  transition: transform 0.2s ease;
}

.bookmarks-app.compact .sidebar.open {
  transform: none;
}

.bookmarks-app.compact .backdrop {
  position: absolute;
  inset: 0;
  z-index: 15;
  background: rgba(0, 0, 0, 0.45);
}
</style>
