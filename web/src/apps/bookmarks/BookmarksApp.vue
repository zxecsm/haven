<script setup lang="ts">
import { onKeyStroke, useElementSize } from '@vueuse/core';
import IconBookmarkPlus from '~icons/lucide/bookmark-plus';
import IconDownload from '~icons/lucide/download';
import IconFolderTree from '~icons/lucide/folder-tree';
import IconMoreHorizontal from '~icons/lucide/more-horizontal';
import IconPanelLeft from '~icons/lucide/panel-left';
import IconPlus from '~icons/lucide/plus';
import IconShare2 from '~icons/lucide/share-2';
import IconUpload from '~icons/lucide/upload';
import IconX from '~icons/lucide/x';
import { NButton, NDropdown, NForm, NInput, NSelect, useMessage } from 'naive-ui';
import type { DropdownOption } from 'naive-ui';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { useDirtyForm } from '@/composables/useDirtyForm';
import { computed, nextTick, onMounted, ref, watch } from 'vue';
import { useStorage } from '@vueuse/core';

import { bookmarksApi, hostOf } from '@/api/bookmarks';
import { searchApi } from '@/api/search';
import CatEmpty from '@/components/CatEmpty.vue';
import ListSkeleton from '@/components/ListSkeleton.vue';
import HighlightText from '@/components/HighlightText.vue';
import Pager from '@/components/Pager.vue';
import SearchInput from '@/components/SearchInput.vue';
import SelectionBar from '@/components/SelectionBar.vue';
import ShareDialog from '@/components/ShareDialog.vue';
import TopProgress from '@/components/TopProgress.vue';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';
import MultiSelectButton from '@/components/ui/MultiSelectButton.vue';
import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import TrashIcon from '@/components/ui/TrashIcon.vue';
import { useRealtimeStore } from '@/stores/realtime';
import type { Bookmark, BookmarkCounts, BookmarkGroup, BookmarkListResult } from '@/types/api';
import { dangerOption, dividerOption } from '@/utils/dropdown';
import { APP_COMPACT_WIDTH } from '@/utils/layout';
import BookmarkDialog from './BookmarkDialog.vue';
import BookmarkGroupTree from './BookmarkGroupTree.vue';
import Favicon from './Favicon.vue';
import { buildGroupTree, flattenGroups, type GroupNode } from './tree';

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
const cardDropId = ref<string | null>(null);
const importInput = ref<HTMLInputElement>();
const importing = ref(false);
const exporting = ref(false);

const selectedIds = ref<Set<string>>(new Set());
const selectionAnchor = ref<string | null>(null);
const selecting = ref(false);
const groupSelection = ref<Set<string>>(new Set());
const groupAnchor = ref<string | null>(null);
const batchGroupParent = ref('__root__');
const page = ref(1);
const pageSize = useStorage('haven:bmk:pageSize', 60);
const batchGroupId = ref('__root__');
/** 批量操作进行中的动作名，避免重复点击同一个按钮 */
const batchBusy = ref('');
const contentRef = ref<HTMLElement>();

type DropPosition = 'before' | 'inside' | 'after';

const groupRoots = computed(() => buildGroupTree(groups.value));
const flatGroups = computed(() => flattenGroups(groupRoots.value));
const countsMap = computed(() => new Map(Object.entries(counts.value.byGroup)));

/** 当前展开状态下树的可见顺序，Shift 连选用 */
const flatVisibleGroups = computed(() => {
  const result: Array<{ id: string; name: string; depth: number }> = [];
  const walk = (nodes: GroupNode[], depth = 0): void => {
    for (const node of nodes) {
      result.push({ id: node.id, name: node.name, depth });
      if (expanded.value[node.id] ?? true) walk(node.children, depth + 1);
    }
  };
  walk(groupRoots.value);
  return result;
});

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

const groupMoveOptions = computed(() => [
  { label: '根目录（未分类）', value: '__root__' },
  ...flatGroups.value
    .filter((group) => !blockedGroupIds.value.has(group.id))
    .map((group) => ({
      label: `${'　'.repeat(group.depth)}${group.name}`,
      value: group.id,
    })),
]);

/** 书签批量移动：任何分组都可以作为目标 */
const bookmarkMoveOptions = computed(() => [
  { label: '未分类', value: '__root__' },
  ...flatGroups.value.map((group) => ({
    label: `${'　'.repeat(group.depth)}${group.name}`,
    value: group.id,
  })),
]);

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
const initialLoading = computed(() => loading.value && items.value.length === 0);
const refreshing = computed(() => loading.value && items.value.length > 0);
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

const pageCount = computed(() => Math.max(1, Math.ceil(total.value / Math.max(1, pageSize.value))));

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
let loadedOnce = false;

async function loadList(): Promise<void> {
  const seq = ++listSeq;
  const searching = Boolean(query.value.trim());
  const scope = searching
    ? 'all'
    : selected.value === 'ungrouped'
      ? 'ungrouped'
      : selected.value === 'all'
        ? 'all'
        : 'group';

  try {
    const result = isTrash.value
      ? await bookmarksApi.trashList(page.value, pageSize.value, query.value)
      : await bookmarksApi.list({
          scope,
          groupId:
            searching || selected.value === 'all' || selected.value === 'ungrouped'
              ? null
              : selected.value,
          q: query.value,
          page: page.value,
          pageSize: pageSize.value,
        });

    if (seq !== listSeq) return;

    items.value = result.items;
    total.value = result.total;
    if ('counts' in result) counts.value = (result as BookmarkListResult).counts;
    if (result.page !== page.value) page.value = result.page;

    if (selectedIds.value.size > 0) {
      const visible = new Set(result.items.map((item) => item.id));
      selectedIds.value = new Set([...selectedIds.value].filter((id) => visible.has(id)));
      if (selectionAnchor.value && !visible.has(selectionAnchor.value)) {
        selectionAnchor.value = null;
      }
    }
  } catch (error) {
    if (seq !== listSeq) return;
    message.error((error as Error).message);
    items.value = [];
    total.value = 0;
  }
}

async function load(options: { silent?: boolean } = {}): Promise<void> {
  const silent = options.silent ?? false;
  if (!silent) loading.value = true;
  try {
    await loadTree();
    await loadList();
    loadedOnce = true;
  } catch (error) {
    message.error((error as Error).message);
    items.value = [];
    total.value = 0;
  } finally {
    if (!silent) loading.value = false;
  }
}

function goPage(next: number): void {
  const value = Math.min(pageCount.value, Math.max(1, next));
  if (value !== page.value) page.value = value;
}

function changePageSize(size: number): void {
  page.value = 1;
  pageSize.value = size;
}

function scrollToTop(): void {
  void nextTick(() => contentRef.value?.scrollTo({ top: 0 }));
}

onMounted(() => {
  void load();
});

watch([page, pageSize], () => {
  clearSelection();
  scrollToTop();
  void loadList();
});

watch(selected, () => {
  page.value = 1;
  searchText.value = '';
  query.value = '';
  clearSelection();
  void load();
});

function submitSearch(): void {
  const value = searchText.value.trim();
  const atFirstPage = page.value === 1;
  page.value = 1;
  clearSelection();

  if (value !== query.value) query.value = value;
  if (atFirstPage) void loadList();
}

/* ------------------------------- 实时同步 ------------------------------- */

const realtime = useRealtimeStore();
let refreshTimer: ReturnType<typeof setTimeout> | null = null;

function scheduleRealtimeRefresh(): void {
  if (refreshTimer) return;
  refreshTimer = setTimeout(() => {
    refreshTimer = null;
    void load({ silent: true });
  }, 250);
}

watch(
  () => realtime.lastEvent,
  (event) => {
    if (!event || event.topic !== 'bookmarks') return;
    scheduleRealtimeRefresh();
  },
);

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

function onGroupSelect(id: string): void {
  // 行点击只切换当前查看的分组；Ctrl / Shift 多选只由前面的复选框按钮处理
  void selectGroup(id);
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
    selected.value !== 'all' && selected.value !== 'ungrouped' ? selected.value : null;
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

async function fetchIcon(bookmark: Bookmark): Promise<void> {
  try {
    const updated = await bookmarksApi.fetchIcon(bookmark.id);
    const index = items.value.findIndex((item) => item.id === bookmark.id);
    if (index >= 0) items.value[index] = updated;
    await loadTree();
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
        await bookmarksApi.remove(bookmark.id);
        message.success('已移入回收站');
        await load();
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
  if (!bookmark.icon) options.push({ key: 'icon', label: '重新获取图标' });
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

function clearSelection(): void {
  selectionAnchor.value = null;
  if (selectedIds.value.size > 0) selectedIds.value = new Set();
}

function toggleSelectMode(): void {
  selecting.value = !selecting.value;
  if (!selecting.value) {
    clearSelection();
    clearGroupSelection();
  }
}

function exitSelectMode(): void {
  if (!selecting.value) return;
  clearSelection();
  clearGroupSelection();
  selecting.value = false;
}

onKeyStroke('Escape', () => {
  if (selecting.value) exitSelectMode();
});

function toggleSelectAll(): void {
  selectionAnchor.value = null;
  if (allPageSelected.value) {
    selectedIds.value = new Set();
    return;
  }
  selectedIds.value = new Set(items.value.map((bookmark) => bookmark.id));
}

async function batchMove(): Promise<void> {
  const ids = [...selectedIds.value];
  if (ids.length === 0 || batchBusy.value) return;
  const groupId = batchGroupId.value === '__root__' ? null : batchGroupId.value;

  batchBusy.value = 'move';
  try {
    await bookmarksApi.move(ids, groupId);
    clearSelection();
    await load();
    message.success(`已移动 ${ids.length} 个书签`);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    batchBusy.value = '';
  }
}

function batchTrash(): void {
  const ids = [...selectedIds.value];
  if (ids.length === 0) return;
  dialog.warning({
    title: '批量移入回收站',
    content: `选中的 ${ids.length} 个书签将移入回收站。`,
    positiveText: '移入回收站',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await bookmarksApi.trash(ids);
        clearSelection();
        await load();
        message.success(`已移入回收站 ${ids.length} 个书签`);
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

async function restoreBookmarks(ids: string[]): Promise<void> {
  if (ids.length === 0 || batchBusy.value) return;

  batchBusy.value = 'restore';
  try {
    await bookmarksApi.restore(ids);
    clearSelection();
    await load();
    message.success(`已恢复 ${ids.length} 个书签`);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    batchBusy.value = '';
  }
}

function batchRestore(): void {
  void restoreBookmarks([...selectedIds.value]);
}

function restoreOne(bookmark: Bookmark): void {
  void restoreBookmarks([bookmark.id]);
}

async function purgeBookmarks(ids: string[]): Promise<void> {
  if (ids.length === 0) return;
  try {
    await bookmarksApi.purge(ids);
    clearSelection();
    await load();
    message.success(`已彻底删除 ${ids.length} 个书签`);
  } catch (error) {
    message.error((error as Error).message);
  }
}

function confirmBatchPurge(): void {
  const ids = [...selectedIds.value];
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
  dialog.warning({
    title: '清空回收站',
    content: '回收站里的所有书签都会被永久删除，无法恢复。',
    positiveText: '清空',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        const result = await bookmarksApi.emptyTrash();
        clearSelection();
        await load();
        message.success(`已清空 ${result.purged} 个书签`);
      } catch (error) {
        message.error((error as Error).message);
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
  try {
    const group = await bookmarksApi.createGroup(name, groupParentId.value);
    groupName.value = '';
    closeGroupNow();
    if (groupParentId.value) expanded.value[groupParentId.value] = true;
    await load();
    selectGroup(group.id);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    groupSaving.value = false;
  }
}

async function renameGroup(id: string, name: string): Promise<void> {
  try {
    await bookmarksApi.updateGroup(id, { name });
    await load();
  } catch (error) {
    message.error((error as Error).message);
  }
}

function deleteGroup(id: string): void {
  const group = groups.value.find((item) => item.id === id);
  if (!group) return;

  dialog.warning({
    title: '删除分组',
    content: `「${group.name}」和它的子分组会被删除，里面的书签会移到未分类。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await bookmarksApi.removeGroup(id);
        await load();
        if (selected.value === id) selected.value = 'all';
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

/* ------------------------------- 分组批量操作 ------------------------------- */

async function batchMoveGroups(): Promise<void> {
  const ids = [...groupSelection.value];
  if (ids.length === 0 || batchBusy.value) return;
  const parentId = batchGroupParent.value === '__root__' ? null : batchGroupParent.value;

  batchBusy.value = 'moveGroups';
  try {
    await bookmarksApi.reorderGroups(ids, parentId);
    message.success(`已移动 ${ids.length} 个分组`);
    if (parentId) expanded.value[parentId] = true;
    clearGroupSelection();
    await load();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    batchBusy.value = '';
  }
}

function confirmBatchDeleteGroups(): void {
  const ids = [...groupSelection.value];
  if (ids.length === 0) return;

  dialog.warning({
    title: '批量删除分组',
    content: `将删除 ${ids.length} 个分组及其子分组，书签会移到未分类，相关分享会失效。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        const result = await bookmarksApi.removeGroups(ids);
        message.success(`已删除 ${result.removed} 个分组`);
        clearGroupSelection();
        await load();
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

/* ------------------------------- 拖拽排序 ------------------------------- */

function siblingGroups(parentId: string | null): BookmarkGroup[] {
  return groups.value
    .filter((group) => group.parentId === parentId)
    .sort((a, b) => a.sortOrder - b.sortOrder || a.name.localeCompare(b.name));
}

function startBookmarkDrag(bookmark: Bookmark, event: DragEvent): void {
  const ids = selectedIds.value.has(bookmark.id) ? [...selectedIds.value] : [bookmark.id];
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
  dragging.value = { type: 'group', id };
}

function endDrag(): void {
  dragging.value = null;
  cardDropId.value = null;
}

function onCardDragOver(bookmark: Bookmark, event: DragEvent): void {
  if (dragging.value?.type !== 'bookmark' || isTrash.value) return;
  if (dragging.value.id === bookmark.id) return;
  if (!canReorder.value && !isMultiDrag.value) return;
  event.preventDefault();
  event.stopPropagation();
  cardDropId.value = bookmark.id;
}

function onCardDragLeave(bookmark: Bookmark): void {
  if (cardDropId.value === bookmark.id) cardDropId.value = null;
}

async function onCardDrop(bookmark: Bookmark): Promise<void> {
  const drag = dragging.value;
  const group = currentGroupKey.value;
  cardDropId.value = null;
  dragging.value = null;
  if (drag?.type !== 'bookmark' || isTrash.value) return;
  if (drag.id === bookmark.id) return;

  const ids = drag.ids ?? [drag.id];

  try {
    if (ids.length > 1) {
      const targetGroup = bookmark.groupId ?? null;
      const sameGroup = targetGroup === (group === 'all' || group === 'trash' ? undefined : group);
      if (sameGroup) return;

      await bookmarksApi.move(ids, targetGroup);
      clearSelection();
      await load();
      message.success(`已移动 ${ids.length} 个书签`);
      return;
    }

    if (!canReorder.value || group === 'all' || group === 'trash') return;

    await bookmarksApi.position(drag.id, {
      groupId: group === null ? null : group,
      beforeId: bookmark.id,
    });
    await loadList();
  } catch (error) {
    message.error((error as Error).message);
  }
}

function onGridDragOver(event: DragEvent): void {
  if (dragging.value?.type !== 'bookmark' || isTrash.value) return;
  if (!canReorder.value && !isMultiDrag.value) return;
  if (isMultiDrag.value && currentGroupKey.value === 'all') return;
  event.preventDefault();
}

async function onGridDrop(): Promise<void> {
  const drag = dragging.value;
  const group = currentGroupKey.value;
  dragging.value = null;
  if (drag?.type !== 'bookmark' || isTrash.value) return;

  const ids = drag.ids ?? [drag.id];

  try {
    if (ids.length > 1) {
      if (group === 'all' || group === 'trash') return;
      await bookmarksApi.move(ids, group === null ? null : group);
      clearSelection();
      await load();
      message.success(`已移动 ${ids.length} 个书签`);
      return;
    }

    if (!canReorder.value || group === 'all' || group === 'trash') return;

    const last = items.value.filter((item) => item.id !== drag.id).at(-1);
    await bookmarksApi.position(drag.id, {
      groupId: group === null ? null : group,
      afterId: last?.id ?? null,
    });
    await loadList();
  } catch (error) {
    message.error((error as Error).message);
  }
}

async function dropOnGroup(targetId: string | null, position: DropPosition): Promise<void> {
  const drag = dragging.value;
  dragging.value = null;
  cardDropId.value = null;
  if (!drag) return;

  try {
    if (drag.type === 'bookmark') {
      const ids = drag.ids ?? [drag.id];
      if (ids.length > 1) {
        await bookmarksApi.move(ids, targetId);
        clearSelection();
        await load();
        message.success(`已移动 ${ids.length} 个书签到${targetId ? '目标分组' : '未分类'}`);
        return;
      }

      await bookmarksApi.position(drag.id, { groupId: targetId });
      await load();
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

    await bookmarksApi.reorderGroups(ids, parentId);
    await load();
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
    const result = await bookmarksApi.importHtml(text);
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
    <TopProgress :active="refreshing" />
    <div v-if="treeOpen" class="backdrop" @click="treeOpen = false" />

    <aside class="sidebar" :class="{ open: treeOpen }">
      <div class="side-head">
        <IconFolderTree />
        <span>分组</span>
        <div class="side-head-actions">
          <MultiSelectButton :active="selecting" size="tiny" @toggle="toggleSelectMode" />
          <NButton
            quaternary
            size="tiny"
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
        class="group-selection"
        @toggle-all="toggleAllGroups"
        @clear="exitSelectMode"
      >
        <NSelect
          v-model:value="batchGroupParent"
          size="tiny"
          :options="groupMoveOptions"
          :virtual-scroll="false"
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
        :groups="groups"
        :selected-id="selected"
        :selected-group-ids="groupSelection"
        :expanded="expanded"
        :counts="countsMap"
        :total="counts.all"
        :ungrouped="counts.ungrouped"
        :drag-type="dragging?.type ?? null"
        :dragging-id="dragging?.id ?? null"
        :select-mode="selecting"
        @select="onGroupSelect"
        @pick="pickGroup"
        @toggle="toggleGroup"
        @add-group="openGroupDialog"
        @rename="renameGroup"
        @delete="deleteGroup"
        @drag-start="startGroupDrag"
        @drag-end="endDrag"
        @drop-on-group="dropOnGroup"
      />

      <footer class="side-foot">
        <button
          type="button"
          class="foot-btn"
          :class="{ active: isTrash }"
          title="回收站"
          @click="onGroupSelect('trash')"
        >
          <TrashIcon />
          <span>回收站</span>
          <span v-if="counts.trash > 0" class="foot-count">{{ counts.trash }}</span>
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
            :busy="loading"
            @search="submitSearch"
          />
        </div>

        <NButton
          quaternary
          size="small"
          class="tool only-wide h-icon-btn"
          title="新建分组"
          aria-label="新建分组"
          @click="openGroupDialog(null)"
        >
          <template #icon><IconFolderTree /></template>
        </NButton>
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

      <div ref="contentRef" class="content">
        <SelectionBar
          v-if="selectedCount > 0"
          :count="selectedCount"
          :all-selected="allPageSelected"
          class="batch-host"
          @toggle-all="toggleSelectAll"
          @clear="exitSelectMode"
        >
          <template v-if="!isTrash">
            <NSelect
              v-model:value="batchGroupId"
              size="tiny"
              :options="bookmarkMoveOptions"
              :virtual-scroll="false"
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
          <div class="grid" @dragover="onGridDragOver" @drop.prevent="onGridDrop">
            <article
              v-for="bookmark in items"
              :key="bookmark.id"
              class="card"
              :class="{
                dragging: dragging?.type === 'bookmark' && dragging.id === bookmark.id,
                'drag-source': isMultiDrag && draggingIds.includes(bookmark.id),
                'drop-target': cardDropId === bookmark.id,
                selected: isSelected(bookmark.id),
                'is-trash': isTrash,
              }"
              :title="bookmark.url"
              :draggable="!isTrash"
              @dragstart="startBookmarkDrag(bookmark, $event)"
              @dragend="endDrag"
              @dragover="onCardDragOver(bookmark, $event)"
              @dragleave="onCardDragLeave(bookmark)"
              @drop.stop.prevent="onCardDrop(bookmark)"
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
                  <span class="card-title">
                    <HighlightText :text="bookmark.title" :query="query" />
                  </span>
                  <span class="card-host">
                    <HighlightText :text="hostOf(bookmark.url)" :query="query" />
                  </span>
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

          <Pager
            v-if="total > pageSize"
            :page="page"
            :page-size="pageSize"
            :total="total"
            :sizes="[60, 120, 200]"
            unit="个书签"
            @update:page="goPage"
            @update:page-size="changePageSize"
          />
        </template>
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
          <NInput v-model:value="groupName" placeholder="分组名称" @keydown.enter="submitGroup" />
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
      :groups="flatGroups"
      :default-group-id="defaultGroupId"
      @saved="load"
    />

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

.sidebar {
  display: flex;
  flex-shrink: 0;
  flex-direction: column;
  width: 15rem;
  min-height: 0;
  background: var(--h-surface);
  border-right: 1px solid var(--h-border);
}

.side-head {
  display: flex;
  flex-shrink: 0;
  gap: 0.375rem;
  align-items: center;
  height: 2.5rem;
  padding: 0 0.5rem 0 0.75rem;
  font-size: 0.6875rem;
  font-weight: 600;
  color: var(--h-text-dim);
  letter-spacing: 0.08em;
}

.side-head > svg {
  color: var(--h-primary);
}

.side-head-actions {
  display: flex;
  gap: 0.125rem;
  align-items: center;
  margin-left: auto;
}

.side-foot {
  display: flex;
  flex-shrink: 0;
  padding: 0.375rem;
  background: var(--h-surface);
  border-top: 1px solid var(--h-border);
}

.foot-btn {
  display: flex;
  flex: 1;
  gap: 0.3125rem;
  align-items: center;
  height: 2rem;
  padding: 0 0.5rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.foot-btn:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
  border-color: var(--h-primary-border);
}

.foot-btn.active {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.foot-btn svg {
  flex-shrink: 0;
  font-size: 0.8125rem;
  color: var(--h-primary);
}

.foot-count {
  margin-left: auto;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.side-add {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.5rem;
  height: 1.5rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.3125rem;
}

.side-add:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.group-selection {
  flex-shrink: 0;
  margin: 0 0.375rem 0.25rem;
}

.group-move-select {
  width: 8rem;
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

.batch-host {
  margin-bottom: 0.5rem;
}

.batch-select {
  max-width: 11rem;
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
  flex: 1;
  min-height: 0;
  padding: 0.625rem 1rem 1rem;
  overflow-y: auto;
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
  flex-direction: column;
  gap: 0.5rem;
  align-items: center;
  justify-content: center;
  height: 70%;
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

.grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(16rem, 1fr));
  gap: 0.875rem;
}

.card {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 0.625rem;
  padding: 0.875rem;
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
  overflow: hidden;
  font-size: 0.875rem;
  font-weight: 600;
  color: var(--h-text-strong);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.card-host {
  overflow: hidden;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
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
  width: min(82%, 18rem);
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

.bookmarks-app.compact .only-wide {
  display: none;
}

.bookmarks-app.compact .grid {
  grid-template-columns: repeat(auto-fill, minmax(13rem, 1fr));
}
</style>
