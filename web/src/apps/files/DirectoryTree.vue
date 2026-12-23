<script setup lang="ts">
import IconClock from '~icons/lucide/clock';
import IconFolderTree from '~icons/lucide/folder-tree';
import IconSettings from '~icons/lucide/settings';
import IconStar from '~icons/lucide/star';
import IconX from '~icons/lucide/x';
import { onKeyStroke, useEventListener } from '@vueuse/core';
import { NButton, NVirtualList, useMessage } from 'naive-ui';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';

import { filesApi } from '@/api/files';
import CatEmpty from '@/components/CatEmpty.vue';
import SelectionBar from '@/components/SelectionBar.vue';
import MultiSelectButton from '@/components/ui/MultiSelectButton.vue';
import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import TrashIcon from '@/components/ui/TrashIcon.vue';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { useAuthStore } from '@/stores/auth';
import { useSettingsStore } from '@/stores/settings';
import { useTaskStore } from '@/stores/tasks';
import type { FileFavorite, FileHistoryEntry } from '@/types/api';
import { resolveLongPressSelectAction } from '@/utils/longPress';
import { BASE_FONT_SIZE } from '@/utils/rem';
import DirTreeItem from './DirTreeItem.vue';
import {
  activeFileDrag,
  clearFileDrag,
  isFileDragEvent,
  readFileDrag,
  startFileDrag,
} from './fileDrag';
import {
  isMovablePath,
  normalizeMovePaths,
  parentDirOf,
  pendingMoveFor,
  pendingMoveVersion,
  type FileMoveRequest,
  type PendingFileMove,
} from './fileMove';
import { flattenVisibleDirTree, type DirTreeNode } from './dirTree';
import { refreshTrashCount, trashCount } from './trashCount';

const props = defineProps<{
  activePath: string | null;
  refreshToken: number;
  favoritesToken: number;
  historyToken: number;
}>();

const emit = defineEmits<{
  open: [path: string];
  'open-file': [path: string];
  'open-trash': [];
  'open-config': [];
  'favorites-changed': [];
  'history-changed': [];
  'move-to': [request: FileMoveRequest];
}>();

const root: DirTreeNode = { path: '/', name: '根目录', kind: 'dir' };
const auth = useAuthStore();
const settings = useSettingsStore();
const message = useMessage();
const dialog = useSafeDialog();
const isAdmin = computed(() => auth.user?.role === 'superadmin');

type SideTab = 'tree' | 'favorites' | 'history';
type ExtraKind = 'favorites' | 'history';
interface ExtraItem {
  id: string;
  path: string;
  name: string;
  kind: 'file' | 'dir';
}
const tab = ref<SideTab>('tree');
const favorites = ref<FileFavorite[]>([]);
const history = ref<FileHistoryEntry[]>([]);
const favoritesLoaded = ref(false);
const historyLoaded = ref(false);
const extraSelecting = ref(false);
const selectedExtraIds = ref<Set<string>>(new Set());
const extraSelectionAnchor = ref<string | null>(null);
const selectedExtraCount = computed(() => selectedExtraIds.value.size);
const batchBusy = ref(false);
const extraItems = computed<ExtraItem[]>(() =>
  tab.value === 'favorites' ? favorites.value : history.value,
);
const allExtraSelected = computed(
  () =>
    extraItems.value.length > 0 &&
    extraItems.value.every((item) => selectedExtraIds.value.has(item.id)),
);
const loadingExtras = computed(
  () =>
    (tab.value === 'favorites' && !favoritesLoaded.value) ||
    (tab.value === 'history' && !historyLoaded.value),
);
let favoritesSeq = 0;
let historySeq = 0;
const tasks = useTaskStore();
const TRASH_TASK_TYPES = new Set([
  'trash',
  'delete',
  'trash-restore',
  'trash-purge',
  'trash-empty',
]);
let trashRefreshTimer: ReturnType<typeof setTimeout> | null = null;

/** 目录树数据集中保存在这里：虚拟列表的行会被回收，不能把加载状态放在行组件里 */
const childrenByPath = ref<Record<string, DirTreeNode[] | undefined>>({});
const moreByPath = ref<Record<string, string | null>>({});
const loadingByPath = ref<Record<string, boolean>>({});
const loadingMoreByPath = ref<Record<string, boolean>>({});
const expanded = ref<Record<string, boolean>>({ '/': true });

/** 每个目录一次加载多少项；加载更多沿用同一页大小 */
const TREE_PAGE_SIZE = 100;

/** 虚拟列表行高与当前界面缩放保持一致，避免半像素导致错位 */
const treeListRef = ref<InstanceType<typeof NVirtualList> | null>(null);
const treeRowSize = computed(() => Math.round(1.75 * BASE_FONT_SIZE * settings.scale));
const treeBottomInset = computed(() => Math.round(0.5 * BASE_FONT_SIZE * settings.scale));
let treeScrollTop = 0;

const visibleRows = computed(() =>
  flattenVisibleDirTree(
    root,
    childrenByPath.value,
    expanded.value,
    loadingByPath.value,
    moreByPath.value,
  ),
);

/* ------------------------------- 目录拖拽 ------------------------------- */

const dropTargetPath = ref<string | null>(null);
const draggedPaths = computed(() => activeFileDrag.value?.paths ?? []);

function isDragSource(node: DirTreeNode): boolean {
  return isMovablePath(node.path);
}

/**
 * 目录是否显示箭头 / 可展开：
 * 还没加载过、正在加载、还有下一页时都可能展开；加载完且有子项才可展开；
 * 空目录不可展开，图标也保持闭合。
 */
function isDirExpandable(node: DirTreeNode): boolean {
  if (node.kind !== 'dir') return false;
  const path = node.path;
  if (loadingByPath.value[path] || moreByPath.value[path]) return true;
  const children = childrenByPath.value[path];
  return children === undefined || children.length > 0;
}

function canDropOnDir(targetPath: string): boolean {
  return normalizeMovePaths(draggedPaths.value, targetPath).length > 0;
}

function onTreeDragStart(path: string, event: DragEvent): void {
  if (!isMovablePath(path)) {
    event.preventDefault();
    return;
  }
  dropTargetPath.value = null;
  startFileDrag(event, [path]);
}

function onTreeDragEnd(): void {
  clearFileDrag();
  dropTargetPath.value = null;
}

function onTreeDragOver(path: string, event: DragEvent): void {
  if (!isFileDragEvent(event)) return;
  if (!canDropOnDir(path)) {
    if (dropTargetPath.value === path) dropTargetPath.value = null;
    return;
  }
  event.preventDefault();
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'move';
  dropTargetPath.value = path;
}

function onTreeDragLeave(path: string): void {
  if (dropTargetPath.value === path) dropTargetPath.value = null;
}

function onTreeDrop(node: DirTreeNode, event: DragEvent): void {
  dropTargetPath.value = null;
  if (!isFileDragEvent(event)) return;

  const paths = normalizeMovePaths(readFileDrag(event), node.path);
  if (paths.length === 0) return;

  event.preventDefault();
  event.stopPropagation();
  clearFileDrag();
  emit('move-to', {
    paths,
    targetPath: node.path,
    targetName: node.path === root.path ? root.name : node.name,
  });
}

function treeScrollElement(): HTMLElement | null {
  return treeListRef.value?.getScrollContainer() ?? null;
}

function onTreeScroll(event: Event): void {
  treeScrollTop = (event.target as HTMLElement).scrollTop;
}

function restoreTreeScroll(top: number): void {
  treeScrollTop = top;
  const element = treeScrollElement();
  if (element) element.scrollTop = Math.min(top, element.scrollHeight);
}

/** 合并目录分页结果，按路径去重，避免文件增删时同一项重复出现 */
function mergeChildren(existing: DirTreeNode[], incoming: DirTreeNode[]): DirTreeNode[] {
  if (incoming.length === 0) return existing;
  const known = new Set(existing.map((node) => node.path));
  return [...existing, ...incoming.filter((node) => !known.has(node.path))];
}

async function loadChildren(path: string, force = false): Promise<void> {
  if (loadingByPath.value[path]) return;
  if (!force && childrenByPath.value[path] !== undefined) return;

  loadingByPath.value = { ...loadingByPath.value, [path]: true };
  try {
    // 手动刷新时重载到当前已加载深度，避免侧栏整支缩回第一页
    const depth = force
      ? Math.max(TREE_PAGE_SIZE, childrenByPath.value[path]?.length ?? 0)
      : TREE_PAGE_SIZE;
    const collected: DirTreeNode[] = [];
    let cursor: string | null = null;
    let latestCursor: string | null = null;

    for (let page = 0; page < 50; page += 1) {
      const result = await filesApi.treePage(path, {
        includeFiles: true,
        limit: TREE_PAGE_SIZE,
        cursor: cursor ?? undefined,
      });
      collected.push(...result.items);
      latestCursor = result.nextCursor;
      if (collected.length >= depth || !latestCursor) break;
      cursor = latestCursor;
    }

    childrenByPath.value = { ...childrenByPath.value, [path]: mergeChildren([], collected) };
    moreByPath.value = { ...moreByPath.value, [path]: latestCursor };
  } catch {
    // 刷新失败时保留旧数据；首次加载失败则显示空目录，不打断文件管理
    if (childrenByPath.value[path] === undefined) {
      childrenByPath.value = { ...childrenByPath.value, [path]: [] };
      moreByPath.value = { ...moreByPath.value, [path]: null };
    }
  } finally {
    loadingByPath.value = { ...loadingByPath.value, [path]: false };
  }
}

async function loadMoreChildren(path: string): Promise<void> {
  const cursor = moreByPath.value[path];
  if (!cursor || loadingMoreByPath.value[path]) return;

  loadingMoreByPath.value = { ...loadingMoreByPath.value, [path]: true };
  try {
    const result = await filesApi.treePage(path, {
      includeFiles: true,
      limit: TREE_PAGE_SIZE,
      cursor,
    });
    const existing = childrenByPath.value[path] ?? [];
    childrenByPath.value = {
      ...childrenByPath.value,
      [path]: mergeChildren(existing, result.items),
    };
    moreByPath.value = { ...moreByPath.value, [path]: result.nextCursor };
  } catch {
    // 续页失败保留已加载内容，用户可以再次点击
  } finally {
    loadingMoreByPath.value = { ...loadingMoreByPath.value, [path]: false };
  }
}

function toggleNode(path: string): void {
  const open = !(expanded.value[path] ?? path === root.path);
  expanded.value = { ...expanded.value, [path]: open };
  if (open) void loadChildren(path);
}

/** 文件操作后只刷新当前目录对应的一支，保持其它已加载分支和滚动位置 */
async function refreshBranch(path: string): Promise<void> {
  const before = childrenByPath.value[path];
  if (before === undefined) return;
  await loadChildren(path, true);

  const after = childrenByPath.value[path] ?? [];
  const present = new Set(after.map((node) => node.path));
  for (const child of before) {
    // 被删除 / 改名的子目录连同它已加载的整棵子树一起丢掉
    if (!present.has(child.path)) dropLoadedState(child.path);
  }
}

function dropLoadedState(path: string): void {
  const prefix = `${path}/`;
  const keep = (key: string): boolean => key !== path && !key.startsWith(prefix);
  childrenByPath.value = Object.fromEntries(
    Object.entries(childrenByPath.value).filter(([key]) => keep(key)),
  );
  moreByPath.value = Object.fromEntries(
    Object.entries(moreByPath.value).filter(([key]) => keep(key)),
  );
  loadingByPath.value = Object.fromEntries(
    Object.entries(loadingByPath.value).filter(([key]) => keep(key)),
  );
  loadingMoreByPath.value = Object.fromEntries(
    Object.entries(loadingMoreByPath.value).filter(([key]) => keep(key)),
  );
  expanded.value = Object.fromEntries(Object.entries(expanded.value).filter(([key]) => keep(key)));
}

async function refreshAffectedBranches(): Promise<void> {
  // 文件操作都发生在当前浏览目录里；回收站等场景没有 activePath，退回刷新根目录
  const target = props.activePath ?? root.path;
  if (childrenByPath.value[target] === undefined) return;

  const top = treeScrollTop;
  await refreshBranch(target);
  await nextTick();
  restoreTreeScroll(top);
}

const TERMINAL_MOVE_STATUSES = new Set(['done', 'error', 'cancelled', 'interrupted']);
const handledMoveTasks = new Set<string>();
const MAX_HANDLED_MOVE_TASKS = 200;

function markMoveTaskHandled(taskId: string): void {
  handledMoveTasks.add(taskId);
  while (handledMoveTasks.size > MAX_HANDLED_MOVE_TASKS) {
    const oldest = handledMoveTasks.values().next().value;
    if (oldest === undefined) break;
    handledMoveTasks.delete(oldest);
  }
}

/** 只刷新来源父目录和目标目录；未加载的分支不用管，展开时会按需加载 */
async function refreshAfterMove(move: PendingFileMove): Promise<void> {
  const branches = new Set<string>([move.to]);
  for (const path of move.paths) branches.add(parentDirOf(path));
  const loaded = [...branches].filter((path) => childrenByPath.value[path] !== undefined);
  if (loaded.length === 0) return;

  const top = treeScrollTop;
  await Promise.all(loaded.map((path) => refreshBranch(path)));
  await nextTick();
  restoreTreeScroll(top);
}

async function loadFavorites(): Promise<void> {
  const seq = ++favoritesSeq;
  try {
    const items = await filesApi.favorites();
    if (seq !== favoritesSeq) return;
    favorites.value = items;
    pruneExtraSelection(items.map((item) => item.id));
    if (items.length === 0) exitExtraSelectMode();
  } catch {
    // 侧栏加载失败不打断文件管理
  } finally {
    if (seq === favoritesSeq) favoritesLoaded.value = true;
  }
}

async function loadHistory(): Promise<void> {
  const seq = ++historySeq;
  try {
    const items = await filesApi.history();
    if (seq !== historySeq) return;
    history.value = items;
    pruneExtraSelection(items.map((item) => item.id));
    if (items.length === 0) exitExtraSelectMode();
  } catch {
    // 侧栏加载失败不打断文件管理
  } finally {
    if (seq === historySeq) historyLoaded.value = true;
  }
}

async function loadExtras(): Promise<void> {
  if (tab.value === 'favorites') await loadFavorites();
  else if (tab.value === 'history') await loadHistory();
}

function scheduleTrashRefresh(): void {
  if (trashRefreshTimer) clearTimeout(trashRefreshTimer);
  trashRefreshTimer = setTimeout(() => {
    trashRefreshTimer = null;
    void refreshTrashCount();
  }, 300);
}

function switchTab(next: SideTab): void {
  exitExtraSelectMode();
  tab.value = next;
  if (next === 'tree') {
    // 已加载过就直接复用，只把切回来时的滚动位置还原
    if (childrenByPath.value[root.path] === undefined) void loadChildren(root.path);
    void nextTick(() => restoreTreeScroll(treeScrollTop));
  } else {
    void loadExtras();
  }
}

function clearExtraSelection(): void {
  extraSelectionAnchor.value = null;
  if (selectedExtraIds.value.size > 0) selectedExtraIds.value = new Set();
}

function exitExtraSelectMode(): void {
  if (!extraSelecting.value) return;
  clearExtraSelection();
  extraSelecting.value = false;
}

function toggleExtraSelectMode(): void {
  extraSelecting.value = !extraSelecting.value;
  if (!extraSelecting.value) clearExtraSelection();
}

function pruneExtraSelection(ids: string[]): void {
  if (selectedExtraIds.value.size === 0) return;
  const available = new Set(ids);
  const next = new Set([...selectedExtraIds.value].filter((id) => available.has(id)));
  if (next.size !== selectedExtraIds.value.size) selectedExtraIds.value = next;
  if (selectedExtraIds.value.size === 0) extraSelectionAnchor.value = null;
}

function toggleExtraSelect(id: string): void {
  const next = new Set(selectedExtraIds.value);
  if (next.has(id)) next.delete(id);
  else next.add(id);
  selectedExtraIds.value = next;
  extraSelectionAnchor.value = id;
}

/** Shift 选择：从锚点到当前项之间的所有记录 */
function selectExtraRange(id: string): void {
  const list = extraItems.value.map((item) => item.id);
  const to = list.indexOf(id);
  if (to < 0) return;

  const anchor = extraSelectionAnchor.value;
  const from = anchor ? list.indexOf(anchor) : -1;
  if (from < 0) {
    selectedExtraIds.value = new Set([id]);
    extraSelectionAnchor.value = id;
    return;
  }

  const start = Math.min(from, to);
  const end = Math.max(from, to);
  selectedExtraIds.value = new Set(list.slice(start, end + 1));
  extraSelectionAnchor.value = id;
}

function onExtraPick(id: string, event: MouseEvent): void {
  if (event.shiftKey) {
    event.preventDefault();
    event.stopPropagation();
    selectExtraRange(id);
    return;
  }
  toggleExtraSelect(id);
}

function onExtraRowClick(item: ExtraItem, event: MouseEvent): void {
  if (!extraSelecting.value) {
    openEntry(item.path, item.kind);
    return;
  }
  if (event.shiftKey) {
    event.preventDefault();
    selectExtraRange(item.id);
    return;
  }
  toggleExtraSelect(item.id);
}

/** 触摸端长按：未进入多选时选中并进入多选；已进入多选时做区间选择 */
function onExtraLongPress(id: string): void {
  const selected = selectedExtraIds.value.has(id);
  const action = resolveLongPressSelectAction({
    hasSelection: selectedExtraIds.value.size > 0,
    hasAnchor: Boolean(extraSelectionAnchor.value),
    selected,
  });
  if (action === 'enter') {
    extraSelecting.value = true;
    if (!selected) selectedExtraIds.value = new Set([...selectedExtraIds.value, id]);
    extraSelectionAnchor.value = id;
    return;
  }
  if (action === 'reanchor') {
    extraSelectionAnchor.value = id;
    return;
  }
  selectExtraRange(id);
}

function toggleExtraSelectAll(): void {
  extraSelectionAnchor.value = null;
  if (allExtraSelected.value) {
    selectedExtraIds.value = new Set();
    return;
  }
  selectedExtraIds.value = new Set(extraItems.value.map((item) => item.id));
}

onKeyStroke('Escape', () => {
  if (extraSelecting.value) exitExtraSelectMode();
});

function extraKind(): ExtraKind {
  return tab.value === 'favorites' ? 'favorites' : 'history';
}

function notifyExtraChanged(kind: ExtraKind): void {
  if (kind === 'favorites') emit('favorites-changed');
  else emit('history-changed');
}

async function removeExtras(kind: ExtraKind, ids: string[]): Promise<void> {
  if (ids.length === 0 || batchBusy.value) return;
  batchBusy.value = true;
  const succeeded: string[] = [];
  try {
    if (kind === 'favorites') await filesApi.removeFavorites(ids);
    else await filesApi.removeHistory(ids);
    succeeded.push(...ids);
    message.success(
      ids.length === 1
        ? kind === 'favorites'
          ? '已删除收藏'
          : '已删除访问记录'
        : `已删除 ${ids.length} 条${kind === 'favorites' ? '收藏' : '访问记录'}`,
    );
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    if (succeeded.length > 0) {
      const removed = new Set(succeeded);
      if (kind === 'favorites') {
        favorites.value = favorites.value.filter((row) => !removed.has(row.id));
      } else {
        history.value = history.value.filter((row) => !removed.has(row.id));
      }
      if (kind === extraKind()) {
        pruneExtraSelection(extraItems.value.map((item) => item.id));
        if (extraItems.value.length === 0) exitExtraSelectMode();
      }
      notifyExtraChanged(kind);
    }
    batchBusy.value = false;
  }
}

function confirmRemoveExtra(item: ExtraItem): void {
  const kind = extraKind();
  if (kind === 'history') {
    void removeExtras(kind, [item.id]);
    return;
  }
  dialog.warning({
    title: '删除收藏',
    content: `确定删除「${item.name}」的收藏吗？不会删除磁盘上的文件。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      await removeExtras(kind, [item.id]);
    },
  });
}

function confirmBatchRemoveExtras(): void {
  const ids = [...selectedExtraIds.value];
  if (ids.length === 0) return;
  const kind = extraKind();
  if (kind === 'history') {
    void removeExtras(kind, ids);
    return;
  }
  dialog.warning({
    title: '批量删除收藏',
    content: `确定删除选中的 ${ids.length} 条收藏吗？不会删除磁盘上的文件。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      await removeExtras(kind, ids);
    },
  });
}

async function clearExtras(kind: ExtraKind): Promise<void> {
  if (batchBusy.value) return;
  batchBusy.value = true;
  try {
    if (kind === 'favorites') {
      await filesApi.clearFavorites();
      favorites.value = [];
    } else {
      await filesApi.clearHistory();
      history.value = [];
    }
    if (kind === extraKind()) exitExtraSelectMode();
    notifyExtraChanged(kind);
    message.success(kind === 'favorites' ? '已清空收藏' : '已清空最近访问');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    batchBusy.value = false;
  }
}

function confirmClearExtras(): void {
  if (batchBusy.value) return;
  const kind = extraKind();
  if (kind === 'history') {
    void clearExtras(kind);
    return;
  }
  dialog.warning({
    title: '清空收藏',
    content: '所有收藏都会被移除，不会删除磁盘上的文件。',
    positiveText: '清空',
    negativeText: '取消',
    onPositiveClick: async () => {
      await clearExtras(kind);
    },
  });
}

function openEntry(path: string, kind: 'file' | 'dir'): void {
  if (kind === 'dir') emit('open', path);
  else emit('open-file', path);
}

onMounted(() => {
  void loadChildren(root.path);
  void loadExtras();
  void refreshTrashCount();
});

useEventListener(window, 'focus', () => {
  void refreshTrashCount();
});

watch(
  () => props.refreshToken,
  () => {
    if (tab.value === 'tree') void refreshAffectedBranches();
    else void loadExtras();
  },
);

watch(
  () => props.favoritesToken,
  () => {
    if (tab.value === 'favorites') void loadFavorites();
  },
);

watch(
  () => props.historyToken,
  () => {
    if (tab.value === 'history') void loadHistory();
  },
);

watch(
  () =>
    tasks.items
      .filter((task) => TRASH_TASK_TYPES.has(task.type))
      .map((task) => `${task.id}:${task.status}`)
      .join('|'),
  () => {
    scheduleTrashRefresh();
  },
);

watch(
  () =>
    `${pendingMoveVersion.value}|${tasks.items.map((task) => `${task.id}:${task.status}`).join('|')}`,
  () => {
    for (const task of tasks.items) {
      if (task.app !== 'files' || task.type !== 'move') continue;
      if (!TERMINAL_MOVE_STATUSES.has(task.status) || handledMoveTasks.has(task.id)) continue;
      const move = pendingMoveFor(task.id);
      if (!move) continue;
      markMoveTaskHandled(task.id);
      void refreshAfterMove(move);
    }
  },
);

onBeforeUnmount(() => {
  if (trashRefreshTimer) clearTimeout(trashRefreshTimer);
});
</script>

<template>
  <div
    class="dir-tree"
    data-long-press-always
    :data-long-press-select="extraSelecting && selectedExtraIds.size > 0 ? '' : undefined"
    @dragend="onTreeDragEnd"
  >
    <div class="tree-head">
      <button class="head-tab" :class="{ active: tab === 'tree' }" @click="switchTab('tree')">
        <IconFolderTree />
        目录
      </button>
      <button
        class="head-tab"
        :class="{ active: tab === 'favorites' }"
        @click="switchTab('favorites')"
      >
        <IconStar />
        收藏
      </button>
      <button class="head-tab" :class="{ active: tab === 'history' }" @click="switchTab('history')">
        <IconClock />
        最近
      </button>
    </div>

    <div v-if="tab === 'tree'" class="tree-scroll">
      <NVirtualList
        ref="treeListRef"
        class="tree-list h-vl-inset-x"
        :style="{ '--tree-row-height': `${treeRowSize}px` }"
        :items="visibleRows"
        :item-size="treeRowSize"
        key-field="key"
        ignore-item-resize
        :padding-bottom="8 + treeBottomInset"
        @scroll="onTreeScroll"
      >
        <template #default="{ item: row }">
          <DirTreeItem
            v-if="row.type === 'node'"
            :node="row.node"
            :depth="row.depth"
            :active-path="activePath"
            :expanded="Boolean(expanded[row.node.path])"
            :loading="Boolean(loadingByPath[row.node.path])"
            :expandable="isDirExpandable(row.node)"
            :drag-source="isDragSource(row.node)"
            :drop-target="dropTargetPath === row.node.path"
            :dragging="draggedPaths.includes(row.node.path)"
            @open="emit('open', $event)"
            @open-file="emit('open-file', $event)"
            @toggle="toggleNode"
            @drag-start="onTreeDragStart"
            @drag-over="onTreeDragOver"
            @drag-leave="onTreeDragLeave"
            @drop="onTreeDrop(row.node, $event)"
          />
          <button
            v-else-if="row.type === 'more'"
            type="button"
            class="tree-more"
            :disabled="Boolean(loadingMoreByPath[row.path])"
            :style="{ paddingLeft: `${1.25 + row.depth * 0.875}rem` }"
            @click="loadMoreChildren(row.path)"
          >
            {{ loadingMoreByPath[row.path] ? '加载中…' : '加载更多…' }}
          </button>
          <p
            v-else-if="row.type === 'loading'"
            class="tree-placeholder"
            :style="{ paddingLeft: `${1.25 + row.depth * 0.875}rem` }"
          >
            加载中…
          </p>
          <p
            v-else
            class="tree-placeholder"
            :style="{ paddingLeft: `${1.25 + row.depth * 0.875}rem` }"
          >
            空目录
          </p>
        </template>
      </NVirtualList>
    </div>

    <div v-else class="extra-scroll">
      <p v-if="loadingExtras" class="extra-hint">加载中…</p>

      <template v-else-if="tab === 'favorites'">
        <div v-if="favorites.length" class="extra-head">
          <span class="extra-hint">收藏夹 {{ favorites.length }}</span>
          <div class="extra-actions">
            <NButton
              v-if="!extraSelecting"
              text
              size="tiny"
              class="clear-btn"
              :disabled="batchBusy"
              @click="confirmClearExtras"
            >
              清空
            </NButton>
            <MultiSelectButton
              :active="extraSelecting"
              size="tiny"
              @toggle="toggleExtraSelectMode"
            />
          </div>
        </div>
        <SelectionBar
          v-if="selectedExtraCount > 0"
          :count="selectedExtraCount"
          :all-selected="allExtraSelected"
          @toggle-all="toggleExtraSelectAll"
          @clear="exitExtraSelectMode"
        >
          <NButton
            size="tiny"
            type="error"
            ghost
            :disabled="batchBusy"
            @click="confirmBatchRemoveExtras"
          >
            删除
          </NButton>
        </SelectionBar>
        <CatEmpty
          v-if="favorites.length === 0"
          size="xs"
          text="还没有收藏"
          hint="在目录里点收藏，常用文件会出现在这里"
        />
        <div
          v-for="item in favorites"
          :key="item.id"
          class="extra-item"
          :class="{ selected: selectedExtraIds.has(item.id) }"
        >
          <SelectionCheck
            v-if="extraSelecting"
            :checked="selectedExtraIds.has(item.id)"
            :label="`选择 ${item.name}`"
            @pick="onExtraPick(item.id, $event)"
          />
          <button
            class="extra-row"
            v-long-press="() => onExtraLongPress(item.id)"
            @click="onExtraRowClick(item, $event)"
          >
            <span class="extra-main">
              <span class="extra-name">{{ item.name }}</span>
              <span class="extra-path">{{ item.path }}</span>
            </span>
          </button>
          <NButton
            v-if="!extraSelecting"
            text
            size="tiny"
            class="row-remove"
            :disabled="batchBusy"
            title="删除收藏"
            aria-label="删除收藏"
            @click="confirmRemoveExtra(item)"
          >
            <template #icon><IconX /></template>
          </NButton>
        </div>
      </template>

      <template v-else>
        <div class="extra-head">
          <span class="extra-hint">最近访问</span>
          <div v-if="history.length" class="extra-actions">
            <NButton
              v-if="!extraSelecting"
              text
              size="tiny"
              class="clear-btn"
              :disabled="batchBusy"
              @click="confirmClearExtras"
            >
              清空
            </NButton>
            <MultiSelectButton
              :active="extraSelecting"
              size="tiny"
              @toggle="toggleExtraSelectMode"
            />
          </div>
        </div>
        <SelectionBar
          v-if="selectedExtraCount > 0"
          :count="selectedExtraCount"
          unit="条"
          :all-selected="allExtraSelected"
          @toggle-all="toggleExtraSelectAll"
          @clear="exitExtraSelectMode"
        >
          <NButton
            size="tiny"
            type="error"
            ghost
            :disabled="batchBusy"
            @click="confirmBatchRemoveExtras"
          >
            删除
          </NButton>
        </SelectionBar>
        <CatEmpty
          v-if="history.length === 0"
          size="xs"
          text="还没有访问记录"
          hint="打开过的目录会自动记录下来"
        />
        <div
          v-for="item in history"
          :key="item.id"
          class="extra-item"
          :class="{ selected: selectedExtraIds.has(item.id) }"
        >
          <SelectionCheck
            v-if="extraSelecting"
            :checked="selectedExtraIds.has(item.id)"
            :label="`选择 ${item.name}`"
            @pick="onExtraPick(item.id, $event)"
          />
          <button
            class="extra-row"
            v-long-press="() => onExtraLongPress(item.id)"
            @click="onExtraRowClick(item, $event)"
          >
            <span class="extra-main">
              <span class="extra-name">{{ item.name }}</span>
              <span class="extra-path">{{ item.path }}</span>
            </span>
          </button>
          <NButton
            v-if="!extraSelecting"
            text
            size="tiny"
            class="row-remove"
            :disabled="batchBusy"
            title="删除访问记录"
            aria-label="删除访问记录"
            @click="confirmRemoveExtra(item)"
          >
            <template #icon><IconX /></template>
          </NButton>
        </div>
      </template>
    </div>

    <div class="tree-foot">
      <NButton
        v-if="isAdmin"
        text
        size="tiny"
        class="foot-btn"
        title="系统配置（仅超级管理员）"
        @click="emit('open-config')"
      >
        <template #icon><IconSettings /></template>
        <span>配置</span>
      </NButton>
      <NButton
        text
        size="tiny"
        class="foot-btn"
        :title="trashCount > 0 ? `回收站（${trashCount} 项）` : '回收站'"
        @click="emit('open-trash')"
      >
        <template #icon><TrashIcon /></template>
        <span>回收站</span>
        <span v-if="trashCount > 0" class="foot-badge" :title="`回收站共 ${trashCount} 项`">
          {{ trashCount > 99 ? '99+' : trashCount }}
        </span>
      </NButton>
    </div>
  </div>
</template>

<style scoped>
.dir-tree {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}

.tree-head {
  display: flex;
  flex-shrink: 0;
  gap: 0.125rem;
  align-items: center;
  height: 2.5rem;
  padding: 0 0.375rem;
}

.head-tab {
  display: flex;
  flex: 1;
  gap: 0.25rem;
  align-items: center;
  justify-content: center;
  height: 1.75rem;
  padding: 0 0.25rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid transparent;
  border-radius: 0.375rem;
}

.head-tab:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.head-tab.active {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.head-tab svg {
  color: var(--h-primary);
  font-size: 0.75rem;
}

.tree-scroll {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
  padding: 0;
  overflow: hidden;
}

.tree-list {
  --h-vl-padding-x: 0.375rem;
  flex: 1;
  min-height: 0;
}

/* 加载中 / 空目录行必须和树节点一样高，虚拟列表才不会错位 */
.tree-placeholder {
  box-sizing: border-box;
  display: flex;
  align-items: center;
  height: var(--tree-row-height, 1.75rem);
  padding-right: 0.5rem;
  margin: 0;
  overflow: hidden;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
  opacity: 0.75;
}

.tree-more {
  box-sizing: border-box;
  display: flex;
  align-items: center;
  width: 100%;
  height: var(--tree-row-height, 1.75rem);
  padding-right: 0.5rem;
  overflow: hidden;
  font-family: inherit;
  font-size: 0.6875rem;
  color: var(--h-primary);
  text-align: left;
  white-space: nowrap;
  cursor: pointer;
  background: transparent;
  border: 0;
  opacity: 0.85;
}

.tree-more:hover:not(:disabled) {
  background: var(--h-hover);
}

.tree-more:disabled {
  color: var(--h-text-dim);
  cursor: default;
  opacity: 0.6;
}

.extra-scroll {
  flex: 1;
  min-height: 0;
  padding: 0.25rem 0.375rem 0.5rem;
  overflow-y: auto;
}

.extra-hint {
  padding: 0.5rem;
  margin: 0;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.extra-head {
  display: flex;
  gap: 0.25rem;
  align-items: center;
  justify-content: space-between;
}

.extra-head .extra-hint {
  padding-right: 0;
  padding-left: 0.5rem;
}

.extra-actions {
  display: flex;
  gap: 0.125rem;
  align-items: center;
}

.extra-item {
  display: flex;
  gap: 0.125rem;
  align-items: center;
  border-radius: 0.375rem;
}

.extra-item:hover {
  background: var(--h-hover);
}

.extra-item.selected {
  background: color-mix(in oklab, var(--h-primary) 8%, transparent);
}

.extra-item .extra-row {
  flex: 1;
  width: auto;
  min-width: 0;
}

.extra-item .extra-row:hover {
  background: transparent;
}

.extra-row {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  width: 100%;
  padding: 0.3125rem 0.5rem;
  text-align: left;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.extra-row:hover {
  background: var(--h-hover);
}

.extra-main {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
}

.extra-name {
  overflow: hidden;
  font-size: 0.75rem;
  color: var(--h-text);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.extra-path {
  overflow: hidden;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.row-remove {
  flex-shrink: 0;
  width: 1.375rem;
  height: 1.375rem;
  padding: 0;
  color: var(--h-text-dim);
  opacity: 0.65;
  border-radius: 0.25rem;
}

.row-remove:hover:not(:disabled) {
  color: var(--h-danger);
  background: var(--h-hover);
  opacity: 1;
}

.clear-btn {
  padding: 0.125rem 0.25rem;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
}

.clear-btn:hover {
  color: var(--h-danger);
}

.tree-foot {
  display: flex;
  flex-shrink: 0;
  gap: 0.25rem;
  padding: 0.375rem;
  background: var(--h-surface);
  border-top: 1px solid var(--h-border);
}

.foot-btn {
  display: flex;
  flex: 1;
  gap: 0.3125rem;
  align-items: center;
  justify-content: center;
  height: 2rem;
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

.foot-btn svg {
  font-size: 0.8125rem;
  color: var(--h-primary);
}

.foot-badge {
  min-width: 1rem;
  height: 1rem;
  padding: 0 0.25rem;
  margin-left: 0.125rem;
  font-size: 0.5625rem;
  line-height: 1rem;
  color: var(--h-primary);
  text-align: center;
  background: var(--h-primary-soft);
  border: 1px solid var(--h-primary-border);
  border-radius: 999px;
}
</style>
