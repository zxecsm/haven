<script setup lang="ts">
import { onKeyStroke, useElementSize, useEventListener, useStorage } from '@vueuse/core';
import { NButton, NForm, NInput, NVirtualList, useMessage } from 'naive-ui';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { useDirtyForm } from '@/composables/useDirtyForm';
import { APP_COMPACT_WIDTH } from '@/utils/layout';
import { resolveLongPressSelectAction } from '@/utils/longPress';
import IconFolderPlus from '~icons/lucide/folder-plus';
import IconHistory from '~icons/lucide/history';
import IconPanelLeft from '~icons/lucide/panel-left';
import IconPlus from '~icons/lucide/plus';
import IconSave from '~icons/lucide/save';
import IconShare2 from '~icons/lucide/share-2';
import IconTrash2 from '~icons/lucide/trash-2';
import IconUpload from '~icons/lucide/upload';
import IconX from '~icons/lucide/x';
import { computed, h, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';

import { notesApi, type NoteTrashItem } from '@/api/notes';
import { ApiError } from '@/api/http';
import ImageViewer, { type ViewerImage } from '@/components/ImageViewer.vue';
import DiffView from '@/components/DiffView.vue';
import HighlightText from '@/components/HighlightText.vue';
import CatEmpty from '@/components/CatEmpty.vue';
import FolderSelect from '@/components/FolderSelect.vue';
import ListSkeleton from '@/components/ListSkeleton.vue';
import SearchInput from '@/components/SearchInput.vue';
import SelectionBar from '@/components/SelectionBar.vue';
import ShareDialog from '@/components/ShareDialog.vue';
import TopProgress from '@/components/TopProgress.vue';
import VirtualList from '@/components/VirtualList.vue';
import { useCursorList } from '@/composables/useCursorList';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';
import MarqueeText from '@/components/ui/MarqueeText.vue';
import MultiSelectButton from '@/components/ui/MultiSelectButton.vue';
import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import TrashIcon from '@/components/ui/TrashIcon.vue';
import { BASE_FONT_SIZE } from '@/utils/rem';
import { useRealtimeStore } from '@/stores/realtime';
import { useSettingsStore } from '@/stores/settings';
import type {
  NoteDetail,
  NoteRevision,
  NoteRevisionDetail,
  NoteStats,
  NoteSummary,
  NoteTreeChildrenResponse,
  NoteTreeFolder,
  NoteTreeNote,
  NoteTreeResponse,
  Notebook,
} from '@/types/api';
import NoteSnippet from './HighlightText.vue';
import NoteEditor from './NoteEditor.vue';
import NoteTreeItem from './NoteTreeItem.vue';
import TreeAutoLoad from './TreeAutoLoad.vue';
import { setActiveNoteDrag } from './drag';
import {
  buildNoteTree,
  findNoteNode,
  findTreeNode,
  flattenVisibleNoteTree,
  UNCATEGORIZED_GROUP_ID,
  type FlatNoteNodeRow,
  type NoteTreeNode,
  type NoteTreeTarget,
  type TreeNode,
} from './tree';

const message = useMessage();
const dialog = useSafeDialog();
const realtime = useRealtimeStore();
const settings = useSettingsStore();

/* ============================== 状态 ============================== */

const treeData = ref<NoteTreeResponse>({ folders: [], notes: [] });
const treeNodes = computed(() => buildNoteTree(treeData.value));
/**
 * 侧边栏底部总数。树是按需加载的，`treeData` 里只有已经拉进来的节点，
 * 不能拿来当总数，所以单独向服务端要一份统计。
 */
const treeStats = ref<NoteStats | null>(null);
let statsTimer: ReturnType<typeof setTimeout> | null = null;
let statsSeq = 0;
const ROOT_KEY = 'root';
const treeMore = ref<Record<string, string | null>>({});
const treeLoading = ref<Record<string, boolean>>({});
const treeLoaded = ref<Record<string, boolean>>({});

/** 展开状态按节点 id 持久化 */
const expanded = useStorage<Record<string, boolean>>('haven:notes:expanded', {});
const lastNoteId = useStorage<string | null>('haven:notes:last', null);

/** 虚拟列表只渲染可见行，行高按当前界面缩放取整，避免半像素抖动 */
const treeListRef = ref<InstanceType<typeof NVirtualList> | null>(null);
const treeRowSize = computed(() => Math.round(1.875 * BASE_FONT_SIZE * settings.scale));
const sideBottomInset = computed(() => Math.round(0.5 * BASE_FONT_SIZE * settings.scale));
let treeScrollTop = 0;

/** 重命名状态放在这里，避免行被虚拟列表卸载后输入丢失 */
const renamingId = ref<string | null>(null);
const renameDraft = ref('');

const visibleRows = computed(() =>
  flattenVisibleNoteTree(
    treeNodes.value,
    expanded.value,
    treeMore.value,
    treeLoading.value,
    ROOT_KEY,
    { groupRootNotes: true },
  ),
);

/** 当前打开的笔记单独保存在 current 里，始终高亮；treeTarget 决定新建 / 导入的落点 */
const treeTarget = ref<NoteTreeTarget>({ kind: 'root' });
const current = ref<NoteDetail | null>(null);
const shareOpen = ref(false);
const folderShareOpen = ref(false);
const folderShareTarget = ref('');
const folderShareTitle = computed(
  () =>
    treeData.value.folders.find((item) => item.id === folderShareTarget.value)?.name ?? '笔记分类',
);

const title = ref('');
const content = ref('');
/** 当前笔记已保存到服务器的标题/正文基线，用于判断是否真的有未保存修改 */
const savedTitle = ref('');
const savedContent = ref('');

const dirty = ref(false);
const saving = ref(false);
const savedAt = ref<number | null>(null);
/** 编辑器内容所基于的服务器版本，用于乐观锁 */
const baseUpdatedAt = ref<number | null>(null);
const draftSaving = ref(false);
const draftSavedAt = ref<number | null>(null);
const creating = ref(false);
/** 正在打开的笔记 id，用于顶部进度条和避免重复点击 */
const openingNoteId = ref('');
const restoreBusyId = ref('');
let openNoteSeq = 0;
const editorRef = ref<{ focus: () => void } | null>(null);

const searchQuery = ref('');
/** 提交搜索时的关键词快照：翻页和高亮都使用它，避免输入框改动后混入新词结果 */
const submittedQuery = ref('');
const searchActive = ref(false);
const search = useCursorList<NoteSummary>({
  fetch: (cursor) =>
    notesApi.list({
      q: submittedQuery.value.trim(),
      cursor: cursor ?? undefined,
      limit: 50,
    }),
  key: (item) => item.id,
});
const searchResults = search.items;
const searching = search.loading;
const searchHasMore = search.hasMore;
const searchLoadingMore = search.loadingMore;
const searchError = search.error;
/**
 * 搜索结果是不定高列表，item-size 取最小行高（标题 + 单行摘要约 3.3rem），
 * 估大了滚动时底部会少渲染一段空白，真实高度交给 item-resizable 测量。
 */
const searchRowSize = computed(() => Math.round(3 * BASE_FONT_SIZE * settings.scale));
const editorSession = ref(0);
const imagePreviewOpen = ref(false);
const imagePreviewImages = ref<ViewerImage[]>([]);
const imagePreviewStart = ref(0);
const remoteNote = ref<NoteDetail | null>(null);

const batchSelected = ref<string[]>([]);
/** 显式多选模式：只有进入后才显示复选框 */
const selecting = ref(false);
const batchMode = computed(() => selecting.value);
const batchSet = computed(() => new Set(batchSelected.value));
const batchAnchor = ref<string | null>(null);
const batchBusy = ref(false);
const moveOpen = ref(false);
const MOVE_ROOT = '__root__';
const moveTargetId = ref<string>(MOVE_ROOT);
/** 分组下拉：小账号一次性取全量本地过滤，大账号改为服务端搜索 */
const MOVE_FOLDER_REMOTE_THRESHOLD = 2000;
const moveFolderNodes = ref<Notebook[]>([]);
const moveFolderLoading = ref(false);
const moveFolderRemote = ref(false);
const moveFoldersLoaded = ref(false);
let moveFolderSeq = 0;
let moveFolderSearchTimer: ReturnType<typeof setTimeout> | null = null;

const trashOpen = ref(false);
const trashLoading = ref(false);
const trashBusy = ref(false);
const trashItems = ref<NoteTrashItem[]>([]);
const trashTotal = ref(0);
const trashSelected = ref<string[]>([]);
const trashSet = computed(() => new Set(trashSelected.value));
const trashAnchor = ref<string | null>(null);
const trashSelecting = ref(false);
const TRASH_PAGE_SIZE = 50;
const TRASH_MAX_PAGE = 100;
const trashListRef = ref<InstanceType<typeof NVirtualList> | null>(null);
const trashCursor = ref<string | null>(null);
const trashHasMore = ref(false);
const trashLoadingMore = ref(false);

/** 回收站虚拟列表行高：两行文字 + 内边距，按界面缩放取整 */
const trashRowSize = computed(() => Math.round(2.75 * BASE_FONT_SIZE * settings.scale));
const trashListRows = computed(() =>
  trashItems.value.map((item) => ({ ...item, key: `${item.kind}:${item.id}` })),
);
const trashListHeight = computed(
  () => `min(${trashListRows.value.length * trashRowSize.value}px, 52vh, 26rem)`,
);

const sidebarOpen = ref(false);
/** 用窗口自身宽度决定紧凑布局：桌面端把窗口拉窄也应该切换 */
const appRef = ref<HTMLElement>();
const { width: appWidth } = useElementSize(appRef);
const compact = computed(() => appWidth.value > 0 && appWidth.value < APP_COMPACT_WIDTH);

const folderDialog = ref(false);
const folderName = ref('');
const folderSaving = ref(false);
/** 新建文件夹的父级；MOVE_ROOT 表示根目录 */
const folderParentId = ref<string>(MOVE_ROOT);

const folderGuard = useDirtyForm(
  () => [folderName.value],
  () => {
    folderDialog.value = false;
  },
  '文件夹名称已经填写，关闭后不会保留。',
);
const { closeNow: closeFolderNow, confirmMaskClose: confirmFolderMask } = folderGuard;

const importInput = ref<HTMLInputElement>();
const historyOpen = ref(false);
const historyLoading = ref(false);
const historyRevisions = ref<NoteRevision[]>([]);
const revisionDetail = ref<NoteRevisionDetail | null>(null);
const diffLoading = ref(false);

let draftTimer: ReturnType<typeof setTimeout> | null = null;
/** 同一时间只跑一个草稿保存循环，避免并发写把旧内容覆盖到新内容 */
let draftInFlight: Promise<boolean> | null = null;
/** 内容回到已保存值后的草稿清理队列：等旧草稿结束后再删，避免晚到的请求把草稿写回来 */
let draftCleanup: Promise<void> | null = null;
/** 当前在途普通草稿请求的取消器：页面隐藏/关闭时让位给 keepalive 最新快照 */
let draftAbort: AbortController | null = null;
/** 每次编辑 +1，保存返回时用于判断期间有没有新输入 */
let editVersion = 0;
/** 每篇笔记最后一次编辑时的 editVersion：切走笔记后仍能判断在途保存之后是否有新编辑 */
const noteEditVersions = new Map<string, number>();

function cancelDraftTimer(): void {
  if (draftTimer) {
    clearTimeout(draftTimer);
    draftTimer = null;
  }
}

/* ============================== 加载 ============================== */

/** 拉取侧边栏总数；失败时保留旧值，底部回退到已加载数量 */
async function loadStats(): Promise<void> {
  const seq = ++statsSeq;
  try {
    const stats = await notesApi.stats();
    if (seq === statsSeq) treeStats.value = stats;
  } catch {
    // 统计只是辅助信息，失败不打扰用户
  }
}

/** 增删操作常常连续触发多个事件，合并成一次请求 */
function scheduleStatsRefresh(): void {
  if (statsTimer) clearTimeout(statsTimer);
  statsTimer = setTimeout(() => {
    statsTimer = null;
    void loadStats();
  }, 300);
}

/** 懒加载时已加载数量可能小于总数，悬停时说明一下 */
const statsTitle = computed(() => {
  const stats = treeStats.value;
  if (!stats) return '笔记树按需加载，当前显示的是已加载数量';
  const loadedNotes = treeData.value.notes.length;
  const loadedFolders = treeData.value.folders.length;
  if (loadedNotes >= stats.notes && loadedFolders >= stats.folders) return '';
  return `已加载 ${loadedNotes} / ${stats.notes} 篇笔记，${loadedFolders} / ${stats.folders} 个分类`;
});

/** 回收站条数，和文件管理器一致：超过 99 显示 99+ */
const noteTrashCount = computed(() => treeStats.value?.trashed ?? 0);

function nodeKey(node: TreeNode): string {
  return `${node.kind}:${node.id}`;
}

function mergeTreePage(page: NoteTreeChildrenResponse): void {
  const folders = new Map(treeData.value.folders.map((item) => [item.id, item]));
  for (const folder of page.folders) folders.set(folder.id, folder);

  const notes = new Map(treeData.value.notes.map((item) => [item.id, item]));
  for (const note of page.notes) notes.set(note.id, note);

  treeData.value = { folders: [...folders.values()], notes: [...notes.values()] };
}

/** 加载某个节点的直接子节点（已有缓存则跳过） */
async function ensureChildren(node: TreeNode): Promise<void> {
  const key = nodeKey(node);
  if (treeLoaded.value[key] || treeLoading.value[key]) return;

  treeLoading.value = { ...treeLoading.value, [key]: true };
  try {
    const page = await notesApi.treeChildren({
      parentType: node.kind === 'folder' ? 'folder' : 'note',
      parentId: node.id,
      limit: 50,
    });
    mergeTreePage(page);
    treeLoaded.value = { ...treeLoaded.value, [key]: true };
    treeMore.value = { ...treeMore.value, [key]: page.nextCursor };
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    treeLoading.value = { ...treeLoading.value, [key]: false };
  }
}

async function loadMoreTree(parentId: string | null): Promise<void> {
  const key = parentId ? `folder:${parentId}` : ROOT_KEY;
  // 笔记节点和分类节点的 key 不同，先按实际节点判断
  const node = parentId ? findTreeNode(treeNodes.value, parentId) : null;
  const actualKey = node ? nodeKey(node) : key;
  const cursor = treeMore.value[actualKey];
  if (!cursor || treeLoading.value[actualKey]) return;

  treeLoading.value = { ...treeLoading.value, [actualKey]: true };
  try {
    const page = await notesApi.treeChildren({
      parentType: node ? (node.kind === 'folder' ? 'folder' : 'note') : 'root',
      parentId: parentId ?? undefined,
      cursor,
      limit: 50,
    });
    mergeTreePage(page);
    treeMore.value = { ...treeMore.value, [actualKey]: page.nextCursor };
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    treeLoading.value = { ...treeLoading.value, [actualKey]: false };
  }
}

/** 展开某个节点时按需加载 */
async function toggleNode(id: string, open: boolean): Promise<void> {
  expanded.value[id] = open;
  if (!open) return;

  const node = findTreeNode(treeNodes.value, id);
  if (node) await ensureChildren(node);
}

/** 确保从根到某篇笔记的所有祖先都已加载并展开 */
async function revealNote(noteId: string): Promise<void> {
  try {
    const path = await notesApi.treePath(noteId);
    for (const folder of path.folders) {
      const node = findTreeNode(treeNodes.value, folder.id);
      if (node) await ensureChildren(node);
      expanded.value[folder.id] = true;
    }
    for (const note of path.notes) {
      const node = findTreeNode(treeNodes.value, note.id);
      if (node) await ensureChildren(node);
      expanded.value[note.id] = true;
    }
    // 所有笔记都在最上面的「未分类」根目录下面，定位前先展开根目录
    expanded.value[UNCATEGORIZED_GROUP_ID] = true;
  } catch {
    // 笔记被删除或路径失效时不影响打开正文
  }
}

function loadedChildCount(key: string): number {
  if (key === ROOT_KEY) {
    return (
      treeData.value.folders.filter((item) => !item.parentId).length +
      treeData.value.notes.filter((item) => !item.parentNoteId && !item.notebookId).length
    );
  }
  if (key.startsWith('folder:')) {
    const id = key.slice('folder:'.length);
    return (
      treeData.value.folders.filter((item) => item.parentId === id).length +
      treeData.value.notes.filter((item) => !item.parentNoteId && item.notebookId === id).length
    );
  }
  if (key.startsWith('note:')) {
    const id = key.slice('note:'.length);
    return treeData.value.notes.filter((item) => item.parentNoteId === id).length;
  }
  return 0;
}

/**
 * 拉取某父节点的子页；整树刷新时保留之前已滚出来的页数，
 * 避免刷新后只剩第一页，滚到底又从头开始。
 */
async function fetchTreeChildrenPreservingPages(
  parentType: 'root' | 'folder' | 'note',
  parentId: string | undefined,
  key: string,
): Promise<{ folders: NoteTreeFolder[]; notes: NoteTreeNote[]; nextCursor: string | null }> {
  const wasLoaded = Boolean(treeLoaded.value[key]);
  const oldMore = treeMore.value[key];
  const oldCount = loadedChildCount(key);
  const folders: NoteTreeFolder[] = [];
  const notes: NoteTreeNote[] = [];
  let cursor: string | undefined;
  let nextCursor: string | null = null;

  for (let pageIndex = 0; pageIndex < 50; pageIndex += 1) {
    const page = await notesApi.treeChildren({ parentType, parentId, cursor, limit: 50 });
    folders.push(...page.folders);
    notes.push(...page.notes);
    nextCursor = page.nextCursor;
    cursor = nextCursor ?? undefined;
    if (!nextCursor || !wasLoaded) break;
    if (oldMore === null) continue;
    if (oldMore !== undefined && nextCursor === oldMore) break;
    if (oldCount > 0 && folders.length + notes.length >= oldCount) break;
    if (oldMore === undefined) break;
  }

  return { folders, notes, nextCursor };
}

let treeLoadToken = 0;

/**
 * 载入整棵可见的树。
 *
 * root 和所有展开过的分支会并发拉取到临时 Map，最后一次性提交。
 * 这样刷新时旧树会一直显示到数据齐全，不会先清空再逐个目录展开。
 */
async function loadTree(): Promise<void> {
  const token = ++treeLoadToken;
  treeLoading.value = { ...treeLoading.value, [ROOT_KEY]: true };
  try {
    const rootPage = await fetchTreeChildrenPreservingPages('root', undefined, ROOT_KEY);
    const folders = new Map(rootPage.folders.map((item) => [item.id, item]));
    const notes = new Map(rootPage.notes.map((item) => [item.id, item]));
    const loaded: Record<string, boolean> = { [ROOT_KEY]: true };
    const more: Record<string, string | null> = { [ROOT_KEY]: rootPage.nextCursor };
    const fetched = new Set<string>();

    // 逐层并发：父节点的子页面返回后，才知道更深层的展开节点
    for (;;) {
      const requests: Array<{ kind: 'folder' | 'note'; id: string }> = [];
      for (const id of Object.keys(expanded.value)) {
        if (!expanded.value[id] || fetched.has(id)) continue;
        if (folders.has(id)) requests.push({ kind: 'folder', id });
        else if (notes.has(id)) requests.push({ kind: 'note', id });
      }
      if (requests.length === 0) break;
      for (const request of requests) fetched.add(request.id);

      const pages = await Promise.all(
        requests.map(async (request) => ({
          request,
          page: await fetchTreeChildrenPreservingPages(
            request.kind,
            request.id,
            `${request.kind}:${request.id}`,
          ),
        })),
      );

      for (const { request, page } of pages) {
        for (const folder of page.folders) folders.set(folder.id, folder);
        for (const note of page.notes) notes.set(note.id, note);
        loaded[`${request.kind}:${request.id}`] = true;
        more[`${request.kind}:${request.id}`] = page.nextCursor;
      }
    }

    // 期间又触发了更新的刷新时，丢弃这次较旧的结果
    if (token !== treeLoadToken) return;

    treeData.value = { folders: [...folders.values()], notes: [...notes.values()] };
    treeLoaded.value = loaded;
    treeMore.value = more;
    // 整树刷新时顺带更新底部总数，不额外等待
    void loadStats();

    const revealId =
      (treeTarget.value.kind === 'note' ? treeTarget.value.id : null) ??
      lastNoteId.value ??
      current.value?.id ??
      null;
    if (revealId) await revealNote(revealId);
  } catch (error) {
    // 失败时保留旧树，避免刷新把用户正在看的目录清空
    if (token === treeLoadToken) message.error((error as Error).message);
  } finally {
    if (token === treeLoadToken) {
      treeLoading.value = { ...treeLoading.value, [ROOT_KEY]: false };
    }
  }
}

function treeScrollElement(): HTMLElement | null {
  return treeListRef.value?.getScrollContainer() ?? null;
}

function captureTreeScroll(): number {
  const element = treeScrollElement();
  if (element) treeScrollTop = element.scrollTop;
  return treeScrollTop;
}

function restoreTreeScroll(top: number): void {
  treeScrollTop = top;
  const element = treeScrollElement();
  if (element) element.scrollTop = Math.min(top, element.scrollHeight);
}

function onTreeScroll(event: Event): void {
  treeScrollTop = (event.target as HTMLElement).scrollTop;
}

/** 兜底刷新：只在确实无法本地推导时使用，刷新后恢复滚动位置 */
async function reloadTreePreservingScroll(): Promise<void> {
  const top = captureTreeScroll();
  await loadTree();
  await nextTick();
  restoreTreeScroll(top);
}

/** 把指定 key 的树行尽量留在视口内 */
async function scrollToTreeRow(key: string): Promise<void> {
  await nextTick();
  const element = treeScrollElement();
  if (!element) return;

  const index = visibleRows.value.findIndex((row) => row.key === key);
  if (index < 0) return;

  const top = index * treeRowSize.value;
  const bottom = top + treeRowSize.value;
  const viewTop = element.scrollTop;
  const viewBottom = viewTop + element.clientHeight;
  if (top < viewTop) element.scrollTop = top;
  else if (bottom > viewBottom) element.scrollTop = bottom - element.clientHeight;
}

/** 让选中的笔记尽量留在视口内（搜索打开、恢复上次笔记时用） */
async function scrollToTreeNote(id: string): Promise<void> {
  await scrollToTreeRow(`n:note:${id}`);
}

/** 点击树/搜索列表之外的空间时把操作目标切回根目录（当前打开的笔记保持高亮） */
function onSideClick(event: MouseEvent): void {
  const target = event.target as HTMLElement | null;
  if (
    target?.closest(
      '.tree-node, .tree-auto-load, .tree-loading-row, .result, .n-scrollbar-rail, .n-scrollbar-thumb',
    )
  ) {
    return;
  }
  selectRoot();
}

/* -------------------- 拖拽到边缘时自动滚动 -------------------- */

let dragScrollFrame = 0;
let dragScrollDirection = 0;

function dragScrollStep(): void {
  const element = treeScrollElement();
  if (!element || dragScrollDirection === 0) {
    dragScrollFrame = 0;
    return;
  }
  element.scrollTop += dragScrollDirection;
  dragScrollFrame = requestAnimationFrame(dragScrollStep);
}

function setDragScroll(direction: number): void {
  dragScrollDirection = direction;
  if (direction !== 0 && dragScrollFrame === 0) {
    dragScrollFrame = requestAnimationFrame(dragScrollStep);
  }
}

function stopDragScroll(): void {
  dragScrollDirection = 0;
  if (dragScrollFrame) {
    cancelAnimationFrame(dragScrollFrame);
    dragScrollFrame = 0;
  }
}

function onTreeDragOver(event: DragEvent): void {
  if (selecting.value) return;
  const element = treeScrollElement();
  if (!element) return;

  const rect = element.getBoundingClientRect();
  const threshold = 28;
  if (event.clientY < rect.top + threshold) setDragScroll(-10);
  else if (event.clientY > rect.bottom - threshold) setDragScroll(10);
  else setDragScroll(0);
}

function onTreeDragLeave(event: DragEvent): void {
  const related = event.relatedTarget as Node | null;
  if (related && (event.currentTarget as HTMLElement).contains(related)) return;
  stopDragScroll();
}

onMounted(async () => {
  await loadTree();

  // 恢复上次打开的笔记（懒加载时会自动展开祖先路径）
  if (lastNoteId.value) {
    await openNote(lastNoteId.value);
  }
});

/* ============================== 打开 / 新建 ============================== */

async function openNote(id: string): Promise<void> {
  if (current.value?.id === id) {
    // 再点一次当前笔记：恢复操作目标到这篇笔记，但不影响它的常驻高亮
    treeTarget.value = { kind: 'note', id };
    lastNoteId.value = id;
    await scrollToTreeNote(id);
    if (compact.value) sidebarOpen.value = false;
    return;
  }

  const seq = ++openNoteSeq;
  openingNoteId.value = id;

  try {
    if (!(await flushDraft())) return;
    if (seq !== openNoteSeq) return;

    // 树里还没加载到这篇笔记时，先展开它的祖先路径
    await revealNote(id);
    if (seq !== openNoteSeq) return;

    const note = await notesApi.get(id);
    if (seq !== openNoteSeq) return;

    // 等待路径/正文期间用户可能又改了当前笔记，切换前再确保草稿已落盘
    if (!(await flushDraft())) return;
    if (seq !== openNoteSeq) return;

    resetEditorState();
    current.value = note;
    treeTarget.value = { kind: 'note', id: note.id };
    const initialContent = normalizeText(note.content);
    title.value = note.title;
    content.value = initialContent;
    savedTitle.value = note.title;
    savedContent.value = initialContent;
    dirty.value = false;
    savedAt.value = note.updatedAt;
    baseUpdatedAt.value = note.updatedAt;
    lastNoteId.value = note.id;

    // 笔记在分页范围之外时补进当前树；已在树里则更新元信息
    upsertTreeNote(note);

    await scrollToTreeNote(note.id);
    await nextTick();
    await checkNoteDraft(note);

    if (compact.value) sidebarOpen.value = false;
  } catch (error) {
    if (seq === openNoteSeq) {
      if (error instanceof ApiError && error.status === 404 && lastNoteId.value === id) {
        lastNoteId.value = null;
      }
      message.error((error as Error).message);
    }
  } finally {
    if (seq === openNoteSeq) openingNoteId.value = '';
  }
}

/** 切换笔记前重置编辑器相关状态，避免上一条笔记的草稿/远端提示串台 */
function resetEditorState(): void {
  cancelDraftTimer();
  draftSavedAt.value = null;
  remoteNote.value = null;
  editVersion += 1;
}

/** 顶栏“新建”按操作目标落点；树上的 + 才建子笔记 */
function defaultContext(): { notebookId: string | null; parentNoteId: string | null } {
  if (treeTarget.value.kind === 'root') return { notebookId: null, parentNoteId: null };
  return { notebookId: targetFolderId(), parentNoteId: null };
}

async function createNote(
  context: { notebookId: string | null; parentNoteId: string | null } = defaultContext(),
): Promise<void> {
  if (creating.value) return;

  creating.value = true;
  try {
    if (!(await flushDraft())) return;
    const note = await notesApi.create({
      title: '无标题笔记',
      content: '',
      notebookId: context.notebookId,
      parentNoteId: context.parentNoteId,
    });

    // 展开父节点，保证新笔记可见（openNote 会补进树里）
    const parentKey = context.parentNoteId ?? context.notebookId;
    if (parentKey) expanded.value[parentKey] = true;

    await openNote(note.id);
    await nextTick();
    editorRef.value?.focus();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    creating.value = false;
  }
}

/* ============================== 保存 ============================== */

/** CodeMirror 内部统一使用 \n，比较和保存也按同样格式处理 CRLF */
function normalizeText(value: string): string {
  return value.replace(/\r\n?/g, '\n');
}

function normalizedTitle(): string {
  return title.value.trim() || '无标题笔记';
}

/** 标题按保存时的实际值比较，避免只有首尾空白时误判为未保存 */
function isNoteModified(): boolean {
  return (
    normalizedTitle() !== savedTitle.value || normalizeText(content.value) !== savedContent.value
  );
}

/** 内容回到已保存值时清掉服务器草稿，并和后续草稿保存保持顺序 */
function removeDraftWhenClean(noteId: string): void {
  cancelDraftTimer();
  const previous = draftCleanup ?? Promise.resolve();
  const cleanup = previous
    .catch(() => undefined)
    .then(async () => {
      if (draftInFlight) await draftInFlight.catch(() => false);
      if (current.value?.id === noteId && dirty.value) return;
      await notesApi.removeDraft(noteId).catch(() => undefined);
    });
  draftCleanup = cleanup;
  void cleanup.finally(() => {
    if (draftCleanup === cleanup) draftCleanup = null;
  });
}

/** 每次编辑记录版本，并按已保存内容重新判断未保存状态 */
function markEdited(): void {
  editVersion += 1;
  if (current.value) noteEditVersions.set(current.value.id, editVersion);

  if (isNoteModified()) {
    dirty.value = true;
    draftSavedAt.value = null;
    scheduleDraft();
    return;
  }

  // 改回了服务器上的已保存值：取消待发草稿并删除已有草稿，避免下次打开误提示
  const wasDirty = dirty.value;
  dirty.value = false;
  draftSavedAt.value = null;
  cancelDraftTimer();
  if (wasDirty && current.value) removeDraftWhenClean(current.value.id);
}

/** 自动保存只写草稿，不写笔记正文，也不产生历史版本 */
function scheduleDraft(): void {
  cancelDraftTimer();
  draftTimer = setTimeout(() => {
    draftTimer = null;
    // 手动保存期间不并发写草稿（避免旧草稿覆盖刚保存的内容），保存结束后会按 dirty 补写
    if (saving.value) return;
    void saveDraftOnly();
  }, 800);
}

/** 草稿循环：同一时间只发一个请求；期间继续输入则接着把最新内容写上去 */
async function runDraftSave(): Promise<boolean> {
  let ok = true;
  try {
    for (;;) {
      const note = current.value;
      if (!note || !dirty.value) break;
      const version = editVersion;
      const payload = {
        title: normalizedTitle(),
        content: normalizeText(content.value),
        tags: note.tags,
        baseUpdatedAt: baseUpdatedAt.value ?? null,
      };
      draftSaving.value = true;
      const controller = new AbortController();
      draftAbort = controller;
      let saved = false;
      try {
        const result = await notesApi.saveDraft(note.id, payload, {
          signal: controller.signal,
        });
        saved = true;
        if (current.value?.id === note.id && editVersion === version) {
          draftSavedAt.value = result.savedAt;
        }
      } catch {
        if (controller.signal.aborted) {
          // 页面关闭/切后台时被 keepalive 请求接管，不再重试
          ok = false;
          break;
        }
        // 草稿失败不打扰输入，保留 dirty 状态，稍后重试
      } finally {
        if (draftAbort === controller) draftAbort = null;
      }
      if (current.value?.id !== note.id) {
        ok = false;
        break;
      }
      if (editVersion === version) {
        ok = saved;
        if (!saved) scheduleDraft();
        break;
      }
      // 期间有新输入，继续保存最新快照
      ok = saved;
    }
    return ok;
  } finally {
    draftSaving.value = false;
    draftInFlight = null;
  }
}

/** 自动/手动刷草稿都走同一个串行入口，返回是否写入成功 */
async function saveDraftOnly(): Promise<boolean> {
  cancelDraftTimer();
  if (draftCleanup) await draftCleanup.catch(() => undefined);
  if (!draftInFlight) draftInFlight = Promise.resolve().then(runDraftSave);
  return draftInFlight;
}

function draftPayload(note: NoteDetail): {
  title: string;
  content: string;
  tags: string[];
  baseUpdatedAt: number | null;
} {
  return {
    title: normalizedTitle(),
    content: normalizeText(content.value),
    tags: note.tags,
    baseUpdatedAt: baseUpdatedAt.value ?? null,
  };
}

/** 页面关闭/切后台兜底：keepalive 请求不会随页面卸载被取消 */
function sendDraftKeepalive(): void {
  const note = current.value;
  if (!note || !dirty.value) return;
  // 取消仍在途的旧快照草稿，避免它晚到后覆盖本次最新内容
  if (draftAbort) {
    draftAbort.abort();
    draftAbort = null;
  }
  void notesApi.saveDraft(note.id, draftPayload(note), { keepalive: true }).catch(() => undefined);
}

/** 手动保存：写入笔记并记录历史，然后清掉草稿 */
async function openShare(): Promise<void> {
  const note = current.value;
  if (!note) return;
  if (dirty.value) {
    const ok = await save();
    if (!ok) return;
  }
  if (current.value?.id === note.id) shareOpen.value = true;
}

function openFolderShare(id: string): void {
  folderShareTarget.value = id;
  folderShareOpen.value = true;
}

function openNoteImagePreview(payload: { images: ViewerImage[]; start: number }): void {
  imagePreviewImages.value = payload.images;
  imagePreviewStart.value = payload.start;
  imagePreviewOpen.value = true;
}

interface PendingRemoteUpdate {
  note: NoteSummary;
  changed: string[];
}

const pendingRemoteUpdates: PendingRemoteUpdate[] = [];

function flushPendingRemoteUpdates(): void {
  if (saving.value || pendingRemoteUpdates.length === 0) return;
  const pending = pendingRemoteUpdates.splice(0);
  for (const item of pending) void onRemoteNoteUpdated(item.note, item.changed);
}

async function save(force = false): Promise<boolean> {
  const note = current.value;
  if (!note) return false;
  if (saving.value) return false;
  if (!dirty.value) {
    message.info('没有需要保存的修改');
    return true;
  }

  let version = editVersion;
  cancelDraftTimer();
  saving.value = true;

  try {
    // 等在途草稿结束，避免保存成功后旧草稿请求又把草稿写回来
    if (draftInFlight) await draftInFlight;
    if (draftCleanup) await draftCleanup.catch(() => undefined);
    if (current.value?.id !== note.id) return false;
    if (!dirty.value) return true;
    version = editVersion;
    noteEditVersions.set(note.id, version);

    const payload = draftPayload(note);
    const updated = await notesApi.update(note.id, {
      title: payload.title,
      content: payload.content,
      tags: payload.tags,
      ...(force || payload.baseUpdatedAt == null ? {} : { baseUpdatedAt: payload.baseUpdatedAt }),
    });
    const editedSinceSave = (noteEditVersions.get(note.id) ?? version) !== version;

    if (current.value?.id === note.id) {
      baseUpdatedAt.value = updated.updatedAt;
      savedTitle.value = updated.title;
      savedContent.value = normalizeText(updated.content);
      if (!editedSinceSave) {
        current.value = { ...current.value, ...updated };
        dirty.value = false;
        draftSavedAt.value = null;
        savedAt.value = updated.updatedAt;
        await notesApi.removeDraft(note.id).catch(() => undefined);
        applyTreeNote(updated);
        remoteNote.value = null;
        message.success('已保存');
      } else {
        // 保存期间继续编辑：只合并元信息，保留本地更新的标题/正文，并按新基线重新判断脏状态
        current.value = {
          ...current.value,
          ...updated,
          title: title.value,
          content: content.value,
        };
        savedAt.value = updated.updatedAt;
        applyTreeNote(updated);
        draftSavedAt.value = null;
        if (isNoteModified()) {
          dirty.value = true;
          scheduleDraft();
        } else {
          dirty.value = false;
          cancelDraftTimer();
          await notesApi.removeDraft(note.id).catch(() => undefined);
        }
      }
    } else {
      // 已切到别的笔记：保存期间没有新编辑才清掉草稿，有更新编辑时保留切走前写入的草稿
      if (!editedSinceSave) {
        await notesApi.removeDraft(note.id).catch(() => undefined);
      }
      applyTreeNote(updated);
      message.success('已保存');
    }
    return true;
  } catch (error) {
    if (current.value?.id === note.id) {
      if (error instanceof ApiError && error.code === 'NOTE_CONFLICT') {
        const latest = await notesApi.get(note.id).catch(() => null);
        if (current.value?.id === note.id && latest) promptConflict(latest);
        else if (current.value?.id === note.id) message.error((error as Error).message);
      } else {
        message.error((error as Error).message);
      }
      if (dirty.value) scheduleDraft();
    }
    return false;
  } finally {
    saving.value = false;
    flushPendingRemoteUpdates();
  }
}

function applyRemoteNote(detail: NoteDetail): void {
  cancelDraftTimer();
  editVersion += 1;
  noteEditVersions.delete(detail.id);
  current.value = detail;
  const normalizedContent = normalizeText(detail.content);
  title.value = detail.title;
  content.value = normalizedContent;
  savedTitle.value = detail.title;
  savedContent.value = normalizedContent;
  dirty.value = false;
  draftSavedAt.value = null;
  savedAt.value = detail.updatedAt;
  baseUpdatedAt.value = detail.updatedAt;
  remoteNote.value = null;
  editorSession.value += 1;
  applyTreeNote(detail);
  // 应用远端内容后若期间又产生了新编辑，清理队列会跳过删除，保留草稿
  removeDraftWhenClean(detail.id);
}

function promptConflict(latest: NoteDetail): void {
  const noteId = latest.id;
  let instance: ReturnType<typeof dialog.warning> | null = null;
  instance = dialog.warning({
    title: '笔记已在其他设备更新',
    content: () =>
      h('div', { style: 'display:flex;flex-direction:column;gap:0.75rem' }, [
        h(
          'p',
          { style: 'margin:0' },
          '服务器上的这篇笔记已经被修改。要加载最新内容，还是用当前内容覆盖保存？',
        ),
        h(
          NButton,
          {
            size: 'small',
            onClick: () => {
              instance?.destroy();
              if (current.value?.id === noteId) void saveCopy();
            },
          },
          { default: () => '另存为副本' },
        ),
      ]),
    positiveText: '加载最新',
    negativeText: '保留我的',
    onPositiveClick: () => {
      if (current.value?.id === noteId) applyRemoteNote(latest);
    },
    onNegativeClick: () => {
      if (current.value?.id === noteId) void save(true);
    },
  });
}

async function saveCopy(): Promise<void> {
  const note = current.value;
  if (!note) return;
  try {
    const created = await notesApi.create({
      title: `${title.value.trim() || note.title || '无标题笔记'}（副本）`,
      content: content.value,
      notebookId: note.notebookId,
      parentNoteId: note.parentNoteId ?? null,
      tags: note.tags,
    });
    message.success('已另存为副本');
    if (current.value?.id === note.id) await openNote(created.id);
  } catch (error) {
    message.error((error as Error).message);
  }
}

async function flushSave(): Promise<boolean> {
  cancelDraftTimer();
  if (!dirty.value) {
    if (draftInFlight) await draftInFlight.catch(() => false);
    if (draftCleanup) await draftCleanup.catch(() => undefined);
    return true;
  }
  return save();
}

async function flushDraft(): Promise<boolean> {
  cancelDraftTimer();
  if (!dirty.value) {
    if (draftInFlight) await draftInFlight;
    if (draftCleanup) await draftCleanup.catch(() => undefined);
    return true;
  }
  const ok = await saveDraftOnly();
  if (!ok && dirty.value) message.error('草稿保存失败，请检查网络后重试');
  return ok;
}

async function checkNoteDraft(note: NoteDetail): Promise<void> {
  const draft = await notesApi.draft(note.id).catch(() => null);
  if (!draft) return;

  const same =
    draft.title === note.title && normalizeText(draft.content) === normalizeText(note.content);
  if (same) {
    void notesApi.removeDraft(note.id).catch(() => undefined);
    return;
  }

  dialog.warning({
    title: '发现未保存的草稿',
    content: `「${note.title}」有一份 ${new Date(draft.updatedAt).toLocaleString(
      'zh-CN',
    )} 的草稿，是否恢复？恢复后需要手动保存。`,
    positiveText: '恢复草稿',
    negativeText: '忽略',
    onPositiveClick: async () => {
      if (current.value?.id !== note.id) return;
      cancelDraftTimer();
      editVersion += 1;
      noteEditVersions.set(note.id, editVersion);
      title.value = draft.title;
      content.value = normalizeText(draft.content);
      await nextTick();
      const modified = isNoteModified();
      dirty.value = modified;
      remoteNote.value = null;
      // 用草稿保存时的基准版本；若期间服务端又有更新，手动保存时会正常触发冲突提示
      baseUpdatedAt.value = draft.baseUpdatedAt ?? note.updatedAt;
      draftSavedAt.value = modified ? draft.updatedAt : null;
      if (!modified) removeDraftWhenClean(note.id);
      if (draft.tags.length > 0) {
        current.value = { ...current.value, tags: draft.tags };
      }
      const node = treeData.value.notes.find((item) => item.id === note.id);
      if (node) node.title = modified ? draft.title || '无标题笔记' : note.title;
      message.info('草稿已恢复，记得手动保存');
    },
    onNegativeClick: () => {
      void notesApi.removeDraft(note.id).catch(() => undefined);
    },
  });
}

function applyTreeNote(note: NoteDetail): void {
  const node = treeData.value.notes.find((item) => item.id === note.id);
  if (!node) return;
  node.title = note.title;
  node.sortOrder = note.sortOrder;
  node.updatedAt = note.updatedAt;
  node.excerpt = note.excerpt;
}

/* ============================== 多端同步 ============================== */

interface NotesRealtimeEvent {
  kind: string;
  note?: NoteSummary;
  notes?: NoteSummary[];
  changed?: string[];
  ids?: string[];
  rootId?: string;
  notebookId?: string | null;
  parentNoteId?: string | null;
  sortOrder?: number;
  folder?: NoteTreeFolder;
  siblings?: Array<{ id: string; sortOrder: number }>;
  previousParentId?: string | null;
  count?: number;
}

let refreshTimer: ReturnType<typeof setTimeout> | null = null;

type TreeNotePatch = Pick<
  NoteSummary,
  'id' | 'title' | 'parentNoteId' | 'notebookId' | 'sortOrder' | 'updatedAt' | 'excerpt'
>;

/** 合并刷新：一次操作可能同时触发多个事件 */
function scheduleNotesRefresh(): void {
  if (refreshTimer) clearTimeout(refreshTimer);
  refreshTimer = setTimeout(() => {
    refreshTimer = null;
    // 只做树的最小兜底：事件大多只带 ids / 数量，无法本地落位；
    // 搜索分页和回收站列表由各事件/操作本地维护，不在这里整体重置
    void reloadTreePreservingScroll();
  }, 300);
}

/** 实时事件的数据不足以判断是否命中搜索条件：只更新已在结果里的笔记，避免重置分页 */
function patchSearchNote(note: NoteSummary): void {
  if (!searchActive.value) return;
  const hit = searchResults.value.find((item) => item.id === note.id);
  if (hit) Object.assign(hit, note);
}

/** 父节点已在树里才插入，避免新笔记被挂到根节点上 */
function canInsertTreeNote(note: TreeNotePatch): boolean {
  if (note.parentNoteId) {
    return treeData.value.notes.some((item) => item.id === note.parentNoteId);
  }
  if (note.notebookId) {
    return treeData.value.folders.some((item) => item.id === note.notebookId);
  }
  return Boolean(treeLoaded.value[ROOT_KEY]);
}

function upsertTreeNote(note: TreeNotePatch): void {
  const next = {
    id: note.id,
    title: note.title,
    parentNoteId: note.parentNoteId,
    notebookId: note.notebookId,
    sortOrder: note.sortOrder,
    updatedAt: note.updatedAt,
    excerpt: note.excerpt,
  };
  const existing = treeData.value.notes.find((item) => item.id === note.id);
  if (existing) {
    Object.assign(existing, next);
  } else if (canInsertTreeNote(note)) {
    treeData.value = { ...treeData.value, notes: [...treeData.value.notes, next] };
  }

  // 父节点现在有子节点了，让展开箭头出现
  if (note.parentNoteId) {
    const parent = treeData.value.notes.find((item) => item.id === note.parentNoteId);
    if (parent) parent.hasChildren = true;
  } else if (note.notebookId) {
    const folder = treeData.value.folders.find((item) => item.id === note.notebookId);
    if (folder) folder.hasChildren = true;
  }
}

/* -------------------- 本地树结构维护（不整树重载） -------------------- */

function noteTargetLoaded(note: Pick<TreeNotePatch, 'notebookId' | 'parentNoteId'>): boolean {
  if (note.parentNoteId) {
    return treeData.value.notes.some((item) => item.id === note.parentNoteId);
  }
  if (note.notebookId) {
    return treeData.value.folders.some((item) => item.id === note.notebookId);
  }
  return Boolean(treeLoaded.value[ROOT_KEY]);
}

function recountNoteChildren(parentId: string | null | undefined): void {
  if (!parentId) return;
  const parent = treeData.value.notes.find((item) => item.id === parentId);
  if (!parent) return;
  // 子节点可能尚未加载完，只增不减，避免把懒加载箭头误关掉
  if (treeData.value.notes.some((item) => item.parentNoteId === parentId)) {
    parent.hasChildren = true;
  }
}

function recountFolderChildren(folderId: string | null | undefined): void {
  if (!folderId) return;
  const folder = treeData.value.folders.find((item) => item.id === folderId);
  if (!folder) return;
  if (
    treeData.value.folders.some((item) => item.parentId === folderId) ||
    treeData.value.notes.some((item) => !item.parentNoteId && item.notebookId === folderId)
  ) {
    folder.hasChildren = true;
  }
}

/** 子笔记跟随父笔记移动文件夹 */
function setSubtreeNotebooks(rootIds: string[], notebookId: string | null): void {
  const notes = treeData.value.notes;
  const byId = new Map(notes.map((item) => [item.id, item]));
  const children = new Map<string, string[]>();
  for (const note of notes) {
    if (!note.parentNoteId) continue;
    const list = children.get(note.parentNoteId) ?? [];
    list.push(note.id);
    children.set(note.parentNoteId, list);
  }

  const queue = [...rootIds];
  const seen = new Set(rootIds);
  while (queue.length > 0) {
    const id = queue.pop()!;
    for (const childId of children.get(id) ?? []) {
      if (seen.has(childId)) continue;
      seen.add(childId);
      const child = byId.get(childId);
      if (child) child.notebookId = notebookId;
      queue.push(childId);
    }
  }
}

/** 用服务端返回的笔记数据更新位置；目标分支未加载时返回 false */
function relocateTreeNote(note: TreeNotePatch): boolean {
  const existing = treeData.value.notes.find((item) => item.id === note.id);
  if (!existing) {
    if (!noteTargetLoaded(note)) return false;
    upsertTreeNote(note);
    return true;
  }

  if (!noteTargetLoaded(note)) return false;

  const oldParentId = existing.parentNoteId;
  const oldNotebookId = existing.notebookId;

  Object.assign(existing, {
    title: note.title,
    parentNoteId: note.parentNoteId,
    notebookId: note.notebookId,
    sortOrder: note.sortOrder,
    updatedAt: note.updatedAt,
    excerpt: note.excerpt,
  });
  setSubtreeNotebooks([note.id], note.notebookId);

  if (note.parentNoteId) {
    const parent = treeData.value.notes.find((item) => item.id === note.parentNoteId);
    if (parent) parent.hasChildren = true;
  }
  if (oldParentId !== note.parentNoteId) recountNoteChildren(oldParentId);
  if (oldNotebookId !== note.notebookId) recountFolderChildren(oldNotebookId);
  recountFolderChildren(note.notebookId);
  return true;
}

/** 单条笔记拖拽移动 */
function moveTreeNoteLocally(
  id: string,
  notebookId: string | null,
  parentNoteId: string | null,
): boolean {
  const existing = treeData.value.notes.find((item) => item.id === id);
  if (!existing) return false;
  return relocateTreeNote({ ...existing, notebookId, parentNoteId });
}

/** 应用服务端返回的同级分类顺序 */
function applyFolderOrders(orders: Array<{ id: string; sortOrder: number }>): void {
  for (const order of orders) {
    const folder = treeData.value.folders.find((item) => item.id === order.id);
    if (folder) folder.sortOrder = order.sortOrder;
  }
}

/** 分类拖拽移动 */
function moveTreeFolderLocally(
  folderId: string,
  parentId: string | null,
  sortOrder?: number,
): boolean {
  const folder = treeData.value.folders.find((item) => item.id === folderId);
  if (!folder) return false;

  if (parentId) {
    if (parentId === folderId) return false;
    let cursor: string | null = parentId;
    while (cursor) {
      if (cursor === folderId) return false;
      const parent = treeData.value.folders.find((item) => item.id === cursor);
      if (!parent) return false;
      cursor = parent.parentId;
    }
  }

  const oldParentId = folder.parentId;
  folder.parentId = parentId;
  if (sortOrder !== undefined) folder.sortOrder = sortOrder;
  if (oldParentId !== parentId) recountFolderChildren(oldParentId);
  recountFolderChildren(parentId);
  return true;
}

/** 用事件里的位置信息落位；本地树里没有这篇笔记或目标分支未加载时返回 false */
function applyNotePosition(
  id: string,
  notebookId: string | null,
  parentNoteId: string | null,
  sortOrder: number,
): boolean {
  const existing = treeData.value.notes.find((item) => item.id === id);
  if (!existing) return false;
  return relocateTreeNote({ ...existing, notebookId, parentNoteId, sortOrder });
}

/** 批量落位：任一笔记无法在本地推导时返回 false，由调用方兜底刷新 */
function applyMovedNotes(notes: NoteSummary[]): boolean {
  for (const note of notes) {
    if (!relocateTreeNote(note)) return false;
  }
  return true;
}

/** 用服务端摘要刷新当前笔记的元信息，编辑器里的未保存内容不受影响 */
function applyCurrentNoteMeta(note: NoteSummary): void {
  if (!current.value || current.value.id !== note.id) return;
  current.value = { ...current.value, ...note };
  // 脏数据保存前不能悄悄推进基准版本，否则会覆盖期间其他设备的正文更新
  if (!dirty.value && !saving.value) {
    savedAt.value = note.updatedAt;
    baseUpdatedAt.value = note.updatedAt;
  }
}

/** 删除笔记时连同树里已加载的子笔记一起清掉 */
function noteSubtreeIds(ids: string[]): Set<string> {
  const children = new Map<string, string[]>();
  for (const note of treeData.value.notes) {
    if (!note.parentNoteId) continue;
    const list = children.get(note.parentNoteId) ?? [];
    list.push(note.id);
    children.set(note.parentNoteId, list);
  }

  const affected = new Set(ids);
  const queue = [...ids];
  while (queue.length > 0) {
    const id = queue.pop()!;
    for (const child of children.get(id) ?? []) {
      if (affected.has(child)) continue;
      affected.add(child);
      queue.push(child);
    }
  }
  return affected;
}

function closeCurrentNote(): void {
  cancelDraftTimer();
  editVersion += 1;
  current.value = null;
  if (treeTarget.value.kind === 'note') treeTarget.value = { kind: 'root' };
  lastNoteId.value = null;
  title.value = '';
  content.value = '';
  savedTitle.value = '';
  savedContent.value = '';
  dirty.value = false;
  savedAt.value = null;
  baseUpdatedAt.value = null;
  draftSavedAt.value = null;
  remoteNote.value = null;
}

function removeNotesFromTree(ids: string[]): void {
  const affected = noteSubtreeIds(ids);

  treeData.value = {
    folders: treeData.value.folders,
    notes: treeData.value.notes.filter((note) => !affected.has(note.id)),
  };

  const loaded = { ...treeLoaded.value };
  const more = { ...treeMore.value };
  for (const id of affected) {
    delete loaded[`note:${id}`];
    delete more[`note:${id}`];
    delete expanded.value[id];
  }
  treeLoaded.value = loaded;
  treeMore.value = more;

  const hadSearchHits = searchResults.value.some((item) => affected.has(item.id));
  searchResults.value = searchResults.value.filter((item) => !affected.has(item.id));
  // 删除会改变服务端游标偏移，重新拉当前搜索结果，避免后续翻页跳过条目
  if (hadSearchHits) void search.reload();
  if (batchSelected.value.some((id) => affected.has(id))) {
    batchSelected.value = batchSelected.value.filter((id) => !affected.has(id));
  }
  if (treeTarget.value.kind === 'folder' && affected.has(treeTarget.value.id)) {
    treeTarget.value = { kind: 'root' };
  }
  if (treeTarget.value.kind === 'note' && affected.has(treeTarget.value.id)) {
    treeTarget.value = { kind: 'root' };
  }
  if (current.value && affected.has(current.value.id)) {
    closeCurrentNote();
    return;
  }

  // 子树可能没有完整加载到树里，直接确认当前笔记是否还存在
  const openId = current.value?.id;
  if (openId) {
    void notesApi.get(openId).catch((error) => {
      if (error instanceof ApiError && error.status === 404 && current.value?.id === openId) {
        closeCurrentNote();
      }
    });
  }
}

function onFolderCreated(folder: NoteTreeFolder): void {
  const parentKey = folder.parentId ? `folder:${folder.parentId}` : ROOT_KEY;
  if (!treeLoaded.value[parentKey]) {
    const parent = folder.parentId
      ? treeData.value.folders.find((item) => item.id === folder.parentId)
      : null;
    if (parent) parent.hasChildren = true;
    return;
  }

  if (treeData.value.folders.some((item) => item.id === folder.id)) return;
  treeData.value = {
    ...treeData.value,
    folders: [...treeData.value.folders, { ...folder, hasChildren: false }],
  };
}

function onFolderUpdated(
  folder: NoteTreeFolder,
  previousParentId: string | null,
  siblings?: Array<{ id: string; sortOrder: number }>,
): void {
  if (siblings) applyFolderOrders(siblings);

  const existing = treeData.value.folders.find((item) => item.id === folder.id);
  if (!existing) return;

  existing.name = folder.name;
  existing.sortOrder = folder.sortOrder;

  if (
    previousParentId !== folder.parentId &&
    !moveTreeFolderLocally(folder.id, folder.parentId, folder.sortOrder)
  ) {
    scheduleNotesRefresh();
  }
}

function onFoldersRemoved(ids: string[]): void {
  const affected = new Set(ids);
  const removedNotes = treeData.value.notes.filter(
    (note) => note.notebookId && affected.has(note.notebookId),
  );
  const removedNoteIds = new Set(removedNotes.map((note) => note.id));

  treeData.value = {
    folders: treeData.value.folders.filter((folder) => !affected.has(folder.id)),
    notes: treeData.value.notes.filter((note) => !removedNoteIds.has(note.id)),
  };

  const loaded = { ...treeLoaded.value };
  const more = { ...treeMore.value };
  for (const id of affected) {
    delete expanded.value[id];
    delete loaded[`folder:${id}`];
    delete more[`folder:${id}`];
  }
  for (const id of removedNoteIds) {
    delete expanded.value[id];
    delete loaded[`note:${id}`];
    delete more[`note:${id}`];
  }
  treeLoaded.value = loaded;
  treeMore.value = more;

  const beforeSearchCount = searchResults.value.length;
  searchResults.value = searchResults.value.filter(
    (item) => !removedNoteIds.has(item.id) && !(item.notebookId && affected.has(item.notebookId)),
  );
  if (searchResults.value.length !== beforeSearchCount) void search.reload();
  if (batchSelected.value.some((id) => removedNoteIds.has(id))) {
    batchSelected.value = batchSelected.value.filter((id) => !removedNoteIds.has(id));
  }
  if (treeTarget.value.kind === 'folder' && affected.has(treeTarget.value.id)) {
    treeTarget.value = { kind: 'root' };
  }
  if (treeTarget.value.kind === 'note' && removedNoteIds.has(treeTarget.value.id)) {
    treeTarget.value = { kind: 'root' };
  }
  if (renamingId.value && affected.has(renamingId.value)) cancelRename();
  if (current.value?.notebookId && affected.has(current.value.notebookId)) {
    closeCurrentNote();
  }
}

function promptRemoteUpdate(latest: NoteDetail): void {
  const noteId = latest.id;
  dialog.warning({
    title: '笔记已在其他设备更新',
    content: '这篇笔记在你编辑期间被其他设备修改。加载最新内容会放弃当前未保存的修改。',
    positiveText: '加载最新',
    negativeText: '保留我的',
    onPositiveClick: () => {
      if (current.value?.id === noteId) applyRemoteNote(latest);
    },
    onNegativeClick: () => {
      // 保留本地内容，但不悄悄推进 baseUpdatedAt；下次保存仍由冲突确认后再覆盖
      if (current.value?.id !== noteId) return;
    },
  });
}

let remoteUpdateSeq = 0;

async function onRemoteNoteUpdated(note: NoteSummary, changed: string[]): Promise<void> {
  const isCurrent = current.value?.id === note.id;
  const contentChanged = changed.includes('content') || changed.includes('title');

  // 本机正在保存：先暂存事件，保存结束（含冲突处理）后再应用，避免丢更新
  if (isCurrent && saving.value) {
    pendingRemoteUpdates.push({ note, changed });
    return;
  }

  if (changed.includes('tree')) {
    if (!relocateTreeNote(note)) scheduleNotesRefresh();
  } else {
    upsertTreeNote(note);
  }

  if (searchActive.value) {
    const hit = searchResults.value.find((item) => item.id === note.id);
    if (hit) Object.assign(hit, note);
  }

  if (!isCurrent || !current.value) return;

  // 合并元信息（置顶、标签、更新时间、所在分类）
  current.value = {
    ...current.value,
    ...note,
    updatedAt: Math.max(current.value.updatedAt, note.updatedAt),
  };

  if (!contentChanged) {
    if (note.updatedAt > (baseUpdatedAt.value ?? 0)) {
      baseUpdatedAt.value = note.updatedAt;
      if (!dirty.value) savedAt.value = note.updatedAt;
    }
    return;
  }
  if (note.updatedAt <= (baseUpdatedAt.value ?? 0)) return;

  const seq = ++remoteUpdateSeq;
  const targetId = note.id;
  const detail = await notesApi.get(note.id).catch(() => null);
  if (!detail || seq !== remoteUpdateSeq || current.value?.id !== targetId) return;
  if (detail.updatedAt <= (baseUpdatedAt.value ?? 0)) return;
  if (!dirty.value && !saving.value) {
    // 正文没有实际变化（例如只改了标签）时不重置编辑器，避免光标跳动
    if (
      normalizeText(detail.content) === normalizeText(content.value) &&
      detail.title === title.value
    ) {
      current.value = detail;
      savedTitle.value = detail.title;
      savedContent.value = normalizeText(detail.content);
      savedAt.value = detail.updatedAt;
      baseUpdatedAt.value = detail.updatedAt;
      return;
    }
    applyRemoteNote(detail);
    return;
  }

  if (remoteNote.value?.updatedAt === detail.updatedAt) return;
  remoteNote.value = detail;
  promptRemoteUpdate(detail);
}

/** 批量移动事件的载荷不带每篇笔记的新版本，补一次当前笔记的元信息 */
async function syncCurrentMeta(): Promise<void> {
  const note = current.value;
  if (!note) return;
  const detail = await notesApi.get(note.id).catch(() => null);
  if (!detail || current.value?.id !== note.id) return;

  const unchanged =
    normalizeText(detail.content) === normalizeText(current.value.content) &&
    detail.title === current.value.title;
  current.value = {
    ...current.value,
    ...detail,
    ...(unchanged ? {} : { title: current.value.title, content: current.value.content }),
  };
  // 只有服务端正文/标题确实没变（比如只是移动分类）才推进基准版本
  if (unchanged && !saving.value) {
    savedTitle.value = detail.title;
    savedContent.value = normalizeText(detail.content);
    savedAt.value = detail.updatedAt;
    baseUpdatedAt.value = detail.updatedAt;
  }
}

function handleNotesEvent(event: NotesRealtimeEvent): void {
  // 分类结构变化后，批量移动下拉框的缓存需要失效
  if (event.kind.startsWith('folder-')) invalidateMoveFolders();

  switch (event.kind) {
    case 'note-created':
      if (event.note) {
        upsertTreeNote(event.note);
        // 新笔记是否命中当前搜索条件无法本地判断：只更新已有结果，不重置分页
        patchSearchNote(event.note);
      }
      scheduleStatsRefresh();
      break;
    case 'note-updated':
      if (event.note) void onRemoteNoteUpdated(event.note, event.changed ?? []);
      break;
    case 'note-deleted':
      if (event.ids) {
        removeNotesFromTree(event.ids);
        // 删除事件不带回收站行数据（时间、子项数），回收站打开时保留按滚动位置的刷新
        if (trashOpen.value) void reloadTrashPreservingScroll();
      }
      scheduleStatsRefresh();
      break;
    case 'note-purged':
      if (event.ids) {
        removeNotesFromTree(event.ids);
        removeTrashItemsLocally(event.ids);
      }
      scheduleStatsRefresh();
      break;
    case 'note-restored':
      // 事件只带 ids，没有笔记数据，无法本地插入树；树做最小兜底，回收站本地移除
      if (event.ids) removeTrashItemsLocally(event.ids);
      scheduleNotesRefresh();
      scheduleStatsRefresh();
      break;
    case 'notes-imported':
      // 事件只带数量，无法本地插入；树做最小兜底（不再重置搜索和回收站）
      scheduleNotesRefresh();
      scheduleStatsRefresh();
      break;
    case 'note-moved': {
      // 批量移动：服务端带回每篇笔记的最新位置，直接本地落位，避免整树重载
      const notes = event.notes ?? [];
      if (notes.length > 0) {
        if (applyMovedNotes(notes)) {
          for (const note of notes) applyCurrentNoteMeta(note);
        } else {
          scheduleNotesRefresh();
          if (current.value && event.ids?.includes(current.value.id)) {
            void syncCurrentMeta();
          }
        }
        // 事件带每篇笔记的完整摘要：直接更新命中的搜索结果，不重置分页
        for (const note of notes) patchSearchNote(note);
      } else {
        scheduleNotesRefresh();
        if (current.value && event.ids?.includes(current.value.id)) {
          void syncCurrentMeta();
        }
      }
      break;
    }
    case 'notes-reordered': {
      // 单条拖拽定位：事件已带完整位置，本地落位即可；只有目标分支未加载时才兜底刷新
      const ids = event.ids ?? [];
      const { notebookId, parentNoteId, sortOrder } = event;
      const hasPosition =
        notebookId !== undefined && parentNoteId !== undefined && sortOrder !== undefined;
      let applied = hasPosition && ids.length > 0;

      if (hasPosition && ids.length > 0) {
        for (const id of ids) {
          if (!applyNotePosition(id, notebookId, parentNoteId, sortOrder)) {
            applied = false;
            break;
          }
        }
      }

      if (!applied) {
        scheduleNotesRefresh();
        if (current.value && ids.includes(current.value.id)) void syncCurrentMeta();
      } else if (current.value && ids.includes(current.value.id)) {
        const samePosition =
          current.value.notebookId === notebookId &&
          current.value.parentNoteId === parentNoteId &&
          current.value.sortOrder === sortOrder;
        if (!samePosition) void syncCurrentMeta();
      }
      break;
    }
    case 'trash-emptied':
      // 后台清空事件：本地清空即可，不重新拉取第一页
      if (trashOpen.value) clearTrashLocally();
      scheduleStatsRefresh();
      break;
    case 'folder-created':
      if (event.folder) onFolderCreated(event.folder);
      scheduleStatsRefresh();
      break;
    case 'folder-updated':
      if (event.folder) {
        onFolderUpdated(event.folder, event.previousParentId ?? null, event.siblings);
      }
      break;
    case 'folder-deleted':
      if (event.ids) onFoldersRemoved(event.ids);
      // 删除事件不带回收站行数据，回收站打开时保留按滚动位置的刷新
      if (trashOpen.value) void reloadTrashPreservingScroll();
      scheduleStatsRefresh();
      break;
    case 'folder-restored':
      // 事件只带 ids，没有分类数据，无法本地插入树；树做最小兜底，回收站本地移除
      if (event.ids) removeTrashItemsLocally(event.ids);
      scheduleNotesRefresh();
      scheduleStatsRefresh();
      break;
    case 'folder-purged':
      if (event.ids) {
        onFoldersRemoved(event.ids);
        removeTrashItemsLocally(event.ids);
      }
      scheduleStatsRefresh();
      break;
    default:
      break;
  }
}

/** 断线重连后补齐当前笔记和可见的树分支 */
async function resyncAfterReconnect(): Promise<void> {
  scheduleNotesRefresh();
  invalidateMoveFolders();

  const note = current.value;
  if (!note || dirty.value || saving.value) return;

  const latest = await notesApi.get(note.id).catch(() => null);
  if (!latest) return;
  if (current.value?.id !== note.id || dirty.value) return;
  if (latest.updatedAt > (baseUpdatedAt.value ?? 0)) {
    applyRemoteNote(latest);
    message.info('已同步断线期间的更新');
  }
}

let realtimeHadOpened = realtime.status === 'open';

watch(
  () => realtime.lastEvent,
  (event) => {
    if (!event || event.topic !== 'notes') return;
    const data = event.data as NotesRealtimeEvent | null;
    if (!data || typeof data.kind !== 'string') return;
    handleNotesEvent(data);
  },
);

watch(
  () => realtime.status,
  (status) => {
    if (status !== 'open') return;
    // 首次连上时页面自己已经加载过，只需要处理掉线重连
    if (realtimeHadOpened) void resyncAfterReconnect();
    realtimeHadOpened = true;
  },
);

function onTitleInput(): void {
  markEdited();
  // 树里实时跟随标题，不用等保存
  const node = current.value
    ? treeData.value.notes.find((item) => item.id === current.value?.id)
    : null;
  if (node) node.title = normalizedTitle();
}

function onEditorChange(markdown: string): void {
  content.value = markdown;
  markEdited();
}

const saveStatus = computed(() => {
  if (saving.value) return '保存中…';
  if (draftSaving.value) return '草稿保存中…';
  if (dirty.value) return draftSavedAt.value ? '草稿已保存' : '未保存';
  if (savedAt.value) return '已保存';
  return '';
});

const updatedText = computed(() => {
  if (!current.value) return '';
  const date = new Date(current.value.updatedAt);
  return date.toLocaleString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  });
});

onBeforeUnmount(() => {
  cancelDraftTimer();
  if (refreshTimer) {
    clearTimeout(refreshTimer);
    refreshTimer = null;
  }
  if (moveFolderSearchTimer) {
    clearTimeout(moveFolderSearchTimer);
    moveFolderSearchTimer = null;
  }
  stopDragScroll();
  // 作废仍在途的打开请求
  openNoteSeq += 1;
  openingNoteId.value = '';
  // 关窗/卸载时用 keepalive 兜底写草稿，避免请求被直接取消
  sendDraftKeepalive();
});

useEventListener(window, 'pagehide', sendDraftKeepalive);
useEventListener(document, 'visibilitychange', () => {
  if (document.visibilityState === 'hidden' && dirty.value) {
    sendDraftKeepalive();
  }
});

/* ============================== 搜索 ============================== */

function clearSearch(): void {
  searchQuery.value = '';
  submittedQuery.value = '';
  search.reset();
  searchActive.value = false;
}

// 搜索模式会把虚拟列表移出 DOM，切回笔记树时恢复原来的滚动位置
watch(searchActive, async (active) => {
  if (active) return;
  await nextTick();
  restoreTreeScroll(treeScrollTop);
});

/** 只有点搜索按钮或按 Enter 才执行，输入时不自动搜索 */
async function runSearch(): Promise<void> {
  const query = searchQuery.value.trim();
  if (!query) {
    clearSearch();
    return;
  }

  // 提交时定格查询词，后续输入框变化不影响本次结果分页和高亮
  submittedQuery.value = query;
  searchActive.value = true;
  const ok = await search.reload();
  if (!ok && search.error.value) message.error(search.error.value);
}

async function loadMoreSearch(): Promise<void> {
  await search.loadMore();
}

/* ============================== 树操作 ============================== */

function selectRoot(): void {
  treeTarget.value = { kind: 'root' };
}

function selectFolder(id: string): void {
  // 只切换操作目标，不取消当前打开笔记的高亮
  treeTarget.value = { kind: 'folder', id };
}

/** 当前操作目标对应的分类 id（根目录为 null；目标为笔记时取它所在分类） */
function targetFolderId(): string | null {
  if (treeTarget.value.kind === 'folder') return treeTarget.value.id;
  if (treeTarget.value.kind === 'note') {
    const id = treeTarget.value.id;
    if (current.value?.id === id) return current.value.notebookId;
    return treeData.value.notes.find((note) => note.id === id)?.notebookId ?? null;
  }
  return null;
}

async function renameFolder(id: string, name: string): Promise<void> {
  try {
    const updated = await notesApi.updateNotebook(id, { name });
    const folder = treeData.value.folders.find((item) => item.id === id);
    if (folder) {
      folder.name = updated.name;
      folder.sortOrder = updated.sortOrder;
    }
  } catch (error) {
    message.error((error as Error).message);
  }
}

function startRename(id: string): void {
  const node = findTreeNode(treeNodes.value, id);
  if (!node || node.kind !== 'folder') return;
  renamingId.value = id;
  renameDraft.value = node.name;
}

function updateRenameDraft(value: string): void {
  if (renamingId.value) renameDraft.value = value;
}

async function commitRename(id: string): Promise<void> {
  // 回车和失焦可能同时触发，已经提交过就直接忽略
  if (renamingId.value !== id) return;

  const node = findTreeNode(treeNodes.value, id);
  const name = renameDraft.value.trim();
  renamingId.value = null;
  renameDraft.value = '';

  if (!node || node.kind !== 'folder' || !name || name === node.name) return;
  await renameFolder(id, name);
}

function cancelRename(): void {
  renamingId.value = null;
  renameDraft.value = '';
}

/** 分类及其所有子分类的 id */
function folderSubtreeIds(id: string): Set<string> {
  const ids = new Set<string>([id]);
  let changed = true;
  while (changed) {
    changed = false;
    for (const folder of treeData.value.folders) {
      if (folder.parentId && ids.has(folder.parentId) && !ids.has(folder.id)) {
        ids.add(folder.id);
        changed = true;
      }
    }
  }
  return ids;
}

function deleteFolder(id: string): void {
  const folder = treeData.value.folders.find((item) => item.id === id);
  if (!folder) return;
  const subtree = folderSubtreeIds(id);

  dialog.warning({
    title: '删除分类',
    content: `「${folder.name}」及它的子分类、里面的笔记会整个进入回收站，可随时恢复。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await notesApi.removeNotebook(id);
        if (treeTarget.value.kind === 'folder' && subtree.has(treeTarget.value.id)) {
          treeTarget.value = { kind: 'root' };
        }
        if (current.value?.notebookId && subtree.has(current.value.notebookId)) {
          current.value = null;
          if (treeTarget.value.kind === 'note') treeTarget.value = { kind: 'root' };
          lastNoteId.value = null;
        }
        onFoldersRemoved([...subtree]);
        message.success('分类已移入回收站');
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

/** 新建文件夹弹窗的默认父级：跟随当前操作目标（根目录为 null） */
function defaultFolderParent(): string | null {
  return targetFolderId();
}

function openFolderDialog(parentId: string | null = defaultFolderParent()): void {
  folderParentId.value = parentId ?? MOVE_ROOT;
  folderName.value = '';
  folderDialog.value = true;
  folderGuard.markClean();
  // 每次打开都重新拉取分类列表，保证刚建/刚删的分类也能选到
  invalidateMoveFolders();
  void ensureMoveFolders();
}

async function submitFolder(): Promise<void> {
  if (folderSaving.value) return;
  const name = folderName.value.trim();
  if (!name) {
    message.warning('请输入文件夹名称');
    return;
  }

  const parentId = folderParentId.value === MOVE_ROOT ? null : folderParentId.value;
  folderSaving.value = true;
  try {
    const folder = await notesApi.createNotebook(name, parentId);
    closeFolderNow();

    if (parentId) {
      const parentNode = findTreeNode(treeNodes.value, parentId);
      if (parentNode) await ensureChildren(parentNode);
    }
    onFolderCreated(folder);
    expanded.value[folder.id] = true;
    if (parentId) expanded.value[parentId] = true;
    treeTarget.value = { kind: 'folder', id: folder.id };
    await scrollToTreeRow(`n:folder:${folder.id}`);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    folderSaving.value = false;
  }
}

/* ============================== 批量操作 ============================== */

function flattenNotes(nodes: TreeNode[]): NoteTreeNode[] {
  const out: NoteTreeNode[] = [];
  const walk = (list: TreeNode[]): void => {
    for (const node of list) {
      if (node.kind === 'note') out.push(node);
      walk(node.children);
    }
  };
  walk(nodes);
  return out;
}

/** 树按需加载，全选只覆盖已加载的笔记 */
const loadedNoteIds = computed(() => flattenNotes(treeNodes.value).map((node) => node.id));
const allNotesSelected = computed(
  () =>
    loadedNoteIds.value.length > 0 &&
    loadedNoteIds.value.every((id) => batchSet.value.has(id)),
);

/** 包含自己的整棵笔记子树（用于删除确认里的数量） */
function collectSubtreeIds(id: string): string[] {
  const node = findNoteNode(treeNodes.value, id);
  if (!node) return [id];

  const out: string[] = [];
  const walk = (current: NoteTreeNode): void => {
    out.push(current.id);
    for (const child of current.children) {
      if (child.kind === 'note') walk(child);
    }
  };
  walk(node);
  return out;
}

/** 当前树里实际渲染出来的笔记顺序（用于 Shift 连选与按展示顺序提交） */
const visibleNoteIds = computed(() =>
  visibleRows.value
    .filter((row): row is FlatNoteNodeRow => row.type === 'node' && row.node.kind === 'note')
    .map((row) => row.node.id),
);

/** 按当前展示顺序收集选中的笔记 ID，折叠隐藏的残留选中项追加在后面 */
function selectedBatchNoteIds(): string[] {
  const ordered = visibleNoteIds.value.filter((id) => batchSet.value.has(id));
  const seen = new Set(ordered);
  for (const id of batchSelected.value) {
    if (!seen.has(id)) {
      seen.add(id);
      ordered.push(id);
    }
  }
  return ordered;
}

function toggleBatchSelect(id: string, shiftKey = false): void {
  // 只有笔记能进入批量选择，合成的「未分类」分组和文件夹都不算
  if (!treeData.value.notes.some((note) => note.id === id)) return;

  if (shiftKey && batchAnchor.value) {
    const order = visibleNoteIds.value;
    const from = order.indexOf(batchAnchor.value);
    const to = order.indexOf(id);
    if (from >= 0 && to >= 0) {
      const start = Math.min(from, to);
      const end = Math.max(from, to);
      batchSelected.value = order.slice(start, end + 1);
      return;
    }
  }

  if (batchSet.value.has(id)) {
    batchSelected.value = batchSelected.value.filter((item) => item !== id);
    batchAnchor.value = batchSelected.value.length > 0 ? id : null;
    return;
  }
  batchSelected.value = [...batchSelected.value, id];
  batchAnchor.value = id;
}

function toggleAllNotes(): void {
  if (allNotesSelected.value) {
    batchSelected.value = [];
    batchAnchor.value = null;
    return;
  }
  batchSelected.value = loadedNoteIds.value;
  batchAnchor.value = null;
}

function exitBatch(): void {
  batchSelected.value = [];
  batchAnchor.value = null;
  selecting.value = false;
}

function toggleSelectMode(): void {
  selecting.value = !selecting.value;
  if (selecting.value) {
    setActiveNoteDrag(null);
    stopDragScroll();
  } else {
    batchSelected.value = [];
    batchAnchor.value = null;
  }
}

/** 触摸端长按笔记：仅在已进入多选且存在选中项时从锚点做区间选择 */
function onTreeLongPress(id: string): void {
  if (!selecting.value || batchSelected.value.length === 0 || !batchAnchor.value) return;
  if (batchSet.value.has(id)) {
    batchAnchor.value = id;
    return;
  }
  toggleBatchSelect(id, true);
}

onKeyStroke('Escape', () => {
  if (selecting.value) exitBatch();
  if (renamingId.value) cancelRename();
});

function openBatchMove(): void {
  if (batchSelected.value.length === 0) return;
  moveTargetId.value = MOVE_ROOT;
  moveOpen.value = true;
  void ensureMoveFolders();
}

/** 分类结构变化后让下拉缓存失效，下次打开重新探测 */
function invalidateMoveFolders(): void {
  moveFoldersLoaded.value = false;
  moveFolderNodes.value = [];
  moveFolderRemote.value = false;
  moveFolderLoading.value = false;
  moveFolderSeq += 1;
  if (moveFolderSearchTimer) {
    clearTimeout(moveFolderSearchTimer);
    moveFolderSearchTimer = null;
  }
}

async function ensureMoveFolders(): Promise<void> {
  if (moveFoldersLoaded.value) return;

  const seq = ++moveFolderSeq;
  moveFolderLoading.value = true;
  try {
    const { total } = await notesApi.notebooksCount();
    if (seq !== moveFolderSeq) return;

    if (total > MOVE_FOLDER_REMOTE_THRESHOLD) {
      // 分类特别多时不拉全量，改成输入关键字交给服务端搜索
      moveFolderRemote.value = true;
      moveFolderNodes.value = [];
    } else {
      moveFolderRemote.value = false;
      const items = await notesApi.notebooks();
      if (seq !== moveFolderSeq) return;
      moveFolderNodes.value = items;
    }
    moveFoldersLoaded.value = true;
  } catch (error) {
    if (seq === moveFolderSeq) message.error((error as Error).message);
  } finally {
    if (seq === moveFolderSeq) moveFolderLoading.value = false;
  }
}

function onMoveFolderSearch(query: string): void {
  if (!moveFolderRemote.value) return;

  if (moveFolderSearchTimer) clearTimeout(moveFolderSearchTimer);
  const keyword = query.trim();
  if (!keyword) {
    moveFolderNodes.value = [];
    return;
  }

  moveFolderSearchTimer = setTimeout(() => {
    moveFolderSearchTimer = null;
    const seq = ++moveFolderSeq;
    moveFolderLoading.value = true;
    void notesApi
      .searchNotebooks(keyword)
      .then((items) => {
        if (seq === moveFolderSeq) moveFolderNodes.value = items;
      })
      .catch((error) => {
        if (seq === moveFolderSeq) message.error((error as Error).message);
      })
      .finally(() => {
        if (seq === moveFolderSeq) moveFolderLoading.value = false;
      });
  }, 200);
}

async function submitBatchMove(): Promise<void> {
  const ids = selectedBatchNoteIds();
  if (ids.length === 0 || batchBusy.value) return;

  batchBusy.value = true;
  const target = moveTargetId.value === MOVE_ROOT ? null : moveTargetId.value;
  const succeeded: string[] = [];
  const movedNotes: NoteSummary[] = [];
  let moved = 0;
  try {
    if (!(await flushSave())) return;
    const result = await notesApi.moveMany(ids, target);
    moved = result.moved;
    movedNotes.push(...result.notes);
    succeeded.push(...ids);
    message.success(`已移动 ${moved} 篇笔记`);
    moveOpen.value = false;
    exitBatch();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    if (succeeded.length > 0) {
      // 服务端返回了移动后的摘要，直接本地落位；失败时才整树兜底
      if (!applyMovedNotes(movedNotes)) {
        await reloadTreePreservingScroll();
      }
      for (const note of movedNotes) applyCurrentNoteMeta(note);
    }
    batchBusy.value = false;
  }
}

function batchDelete(): void {
  const ids = selectedBatchNoteIds();
  if (ids.length === 0 || batchBusy.value) return;

  const affected = new Set<string>();
  for (const id of ids) {
    for (const item of collectSubtreeIds(id)) affected.add(item);
  }

  dialog.warning({
    title: '批量删除',
    content:
      affected.size > ids.length
        ? `选中的 ${ids.length} 篇笔记及其子笔记共 ${affected.size} 篇会移入回收站，可随时恢复。`
        : `选中的 ${ids.length} 篇笔记会移入回收站，可随时恢复。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      if (batchBusy.value) return;
      batchBusy.value = true;
      const succeeded: string[] = [];
      let removed = 0;
      try {
        // 删除前先保住当前未保存内容，保存失败（如冲突未决）就中止删除
        if (!(await flushSave())) return;
        cancelDraftTimer();
        if (draftInFlight) await draftInFlight.catch(() => false);
        const result = await notesApi.removeMany(ids);
        removed += result.removed;
        succeeded.push(...ids);
        exitBatch();
        message.success(`已移入回收站 ${removed} 篇笔记`);
      } catch (error) {
        message.error((error as Error).message);
      } finally {
        if (succeeded.length > 0) {
          const removedAffected = new Set<string>();
          for (const id of succeeded) {
            for (const item of collectSubtreeIds(id)) removedAffected.add(item);
          }
          if (current.value && removedAffected.has(current.value.id)) closeCurrentNote();
          removeNotesFromTree(succeeded);
        }
        batchBusy.value = false;
      }
    },
  });
}

async function batchDownload(): Promise<void> {
  const ids = selectedBatchNoteIds();
  if (ids.length === 0 || batchBusy.value) return;

  batchBusy.value = true;
  try {
    const blob = await notesApi.exportSelected(ids);
    const date = new Date().toISOString().slice(0, 10);
    const url = URL.createObjectURL(blob);
    const link = document.createElement('a');
    link.href = url;
    link.download = `notes-${date}.zip`;
    link.click();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    batchBusy.value = false;
  }
}

/* ============================== 回收站 ============================== */

let trashLoadSeq = 0;

/** 从第一页开始连续拉取，直到达到 target 条或没有更多 */
async function fetchTrash(target: number): Promise<{
  items: NoteTrashItem[];
  total: number;
  cursor: string | null;
}> {
  const items: NoteTrashItem[] = [];
  const known = new Set<string>();
  let cursor: string | null = null;
  let total = 0;

  // 服务端单页最多 100 条；这里最多连续取 20 页，避免异常情况下死循环
  for (let attempt = 0; attempt < 20; attempt += 1) {
    const limit = Math.min(TRASH_MAX_PAGE, Math.max(TRASH_PAGE_SIZE, target - items.length));
    const result = await notesApi.trash({ cursor: cursor ?? undefined, limit });
    total = result.total;

    for (const item of result.items) {
      const key = `${item.kind}:${item.id}`;
      if (known.has(key)) continue;
      known.add(key);
      items.push(item);
    }

    cursor = result.nextCursor;
    if (!cursor || items.length >= target) break;
  }

  return { items, total, cursor };
}

async function loadTrash(): Promise<void> {
  const seq = ++trashLoadSeq;
  trashLoading.value = true;
  try {
    const page = await fetchTrash(TRASH_PAGE_SIZE);
    if (seq !== trashLoadSeq) return;
    trashItems.value = page.items;
    trashTotal.value = page.total;
    trashCursor.value = page.cursor;
    trashHasMore.value = Boolean(page.cursor);
    trashSelected.value = [];
    trashAnchor.value = null;
  } catch (error) {
    if (seq === trashLoadSeq) message.error((error as Error).message);
  } finally {
    if (seq === trashLoadSeq) trashLoading.value = false;
  }
}

/** 恢复 / 删除后刷新：保持已加载的页数和当前滚动位置 */
async function reloadTrashPreservingScroll(): Promise<void> {
  const element = trashListRef.value?.getScrollContainer() ?? null;
  const rowSize = trashRowSize.value;
  const top = element?.scrollTop ?? 0;
  // 以当前第一条可见项为锚点，删除/恢复后仍停在同一条目附近
  const anchorIndex = rowSize > 0 ? Math.floor(top / rowSize) : 0;
  const anchorOffset = rowSize > 0 ? top - anchorIndex * rowSize : 0;
  const anchorKey = trashListRows.value[anchorIndex]?.key ?? null;
  const depth = Math.max(TRASH_PAGE_SIZE, trashItems.value.length);
  const seq = ++trashLoadSeq;

  trashLoadingMore.value = false;
  trashLoading.value = true;
  try {
    const page = await fetchTrash(depth);
    if (seq !== trashLoadSeq) return;
    trashItems.value = page.items;
    trashTotal.value = page.total;
    trashCursor.value = page.cursor;
    trashHasMore.value = Boolean(page.cursor);
    trashSelected.value = [];
    trashAnchor.value = null;
  } catch (error) {
    if (seq === trashLoadSeq) message.error((error as Error).message);
  } finally {
    if (seq === trashLoadSeq) trashLoading.value = false;
  }

  await nextTick();
  const next = trashListRef.value?.getScrollContainer() ?? null;
  if (!next) return;

  const nextIndex = anchorKey ? trashListRows.value.findIndex((row) => row.key === anchorKey) : -1;
  const target = nextIndex >= 0 ? nextIndex * rowSize + anchorOffset : top;
  next.scrollTop = Math.min(target, next.scrollHeight);
}

/** 回收站游标是服务端编码的 offset；本地删条目后同步回退，避免续页跳过条目 */
function shiftTrashCursor(delta: number): void {
  const raw = trashCursor.value;
  if (!raw || delta === 0) return;
  try {
    const base64 = raw.replace(/-/g, '+').replace(/_/g, '/');
    const text = atob(base64.padEnd(Math.ceil(base64.length / 4) * 4, '='));
    if (!text.startsWith('trash:')) return;
    const offset = Number(text.slice('trash:'.length));
    if (!Number.isInteger(offset)) return;
    const next = Math.max(0, offset + delta);
    trashCursor.value = btoa(`trash:${next}`)
      .replace(/\+/g, '-')
      .replace(/\//g, '_')
      .replace(/=+$/, '');
  } catch {
    // 游标格式变化时保持原值，只影响续页起点
  }
}

/** 恢复 / 彻底删除后本地移除条目，保留已加载的页和滚动位置 */
function removeTrashItemsLocally(ids: string[]): void {
  if (ids.length === 0) return;
  const affected = new Set(ids);
  const removed = trashItems.value.filter((item) => affected.has(item.id)).length;

  trashSelected.value = trashSelected.value.filter((id) => !affected.has(id));
  if (trashAnchor.value && affected.has(trashAnchor.value)) trashAnchor.value = null;
  if (removed === 0) return;

  trashItems.value = trashItems.value.filter((item) => !affected.has(item.id));
  trashTotal.value = Math.max(0, trashTotal.value - removed);
  shiftTrashCursor(-removed);
}

/** 清空回收站后本地清空，不重新拉取第一页 */
function clearTrashLocally(): void {
  // 让在途的翻页请求作废，避免清空后又追加旧数据
  trashLoadSeq += 1;
  trashItems.value = [];
  trashTotal.value = 0;
  trashCursor.value = null;
  trashHasMore.value = false;
  trashLoading.value = false;
  trashLoadingMore.value = false;
  trashSelected.value = [];
  trashAnchor.value = null;
}

/** 滚到回收站列表底部时自动续页 */
async function loadMoreTrash(): Promise<void> {
  const cursor = trashCursor.value;
  if (!cursor || trashLoadingMore.value || trashLoading.value) return;

  const seq = trashLoadSeq;
  trashLoadingMore.value = true;
  try {
    const result = await notesApi.trash({ cursor, limit: TRASH_PAGE_SIZE });
    if (seq !== trashLoadSeq) return;

    const known = new Set(trashItems.value.map((item) => `${item.kind}:${item.id}`));
    trashItems.value = [
      ...trashItems.value,
      ...result.items.filter((item) => !known.has(`${item.kind}:${item.id}`)),
    ];
    trashTotal.value = result.total;
    trashCursor.value = result.nextCursor;
    trashHasMore.value = Boolean(result.nextCursor);
  } catch (error) {
    if (seq === trashLoadSeq) message.error((error as Error).message);
  } finally {
    trashLoadingMore.value = false;
  }
}

function onTrashScroll(event: Event): void {
  const element = event.target as HTMLElement | null;
  if (!element || !trashHasMore.value || trashLoadingMore.value || trashLoading.value) return;
  if (element.scrollTop + element.clientHeight >= element.scrollHeight - trashRowSize.value * 4) {
    void loadMoreTrash();
  }
}

async function openTrash(): Promise<void> {
  trashOpen.value = true;
  exitTrashSelectMode();
  await loadTrash();
}

function toggleTrashSelectMode(): void {
  trashSelecting.value = !trashSelecting.value;
  if (!trashSelecting.value) clearTrashSelection();
}

function exitTrashSelectMode(): void {
  clearTrashSelection();
  trashSelecting.value = false;
}

/** 触摸端长按回收站行：未进入多选时选中并进入多选；已进入多选时做区间选择 */
function onTrashLongPress(id: string): void {
  const selected = trashSet.value.has(id);
  const action = resolveLongPressSelectAction({
    hasSelection: trashSelected.value.length > 0,
    hasAnchor: Boolean(trashAnchor.value),
    selected,
  });
  if (action === 'enter') {
    trashSelecting.value = true;
    if (!selected) trashSelected.value = [...trashSelected.value, id];
    trashAnchor.value = id;
    return;
  }
  if (action === 'reanchor') {
    trashAnchor.value = id;
    return;
  }
  toggleTrashSelect(id, true);
}

function toggleTrashSelect(id: string, shiftKey = false): void {
  if (shiftKey && trashAnchor.value) {
    const order = trashItems.value.map((item) => item.id);
    const from = order.indexOf(trashAnchor.value);
    const to = order.indexOf(id);
    if (from >= 0 && to >= 0) {
      trashSelected.value = order.slice(Math.min(from, to), Math.max(from, to) + 1);
      return;
    }
  }

  if (trashSet.value.has(id)) {
    trashSelected.value = trashSelected.value.filter((item) => item !== id);
    trashAnchor.value = id;
    return;
  }
  trashSelected.value = [...trashSelected.value, id];
  trashAnchor.value = id;
}

/** 回收站分页加载，全选只覆盖已加载的条目 */
const allTrashSelected = computed(
  () => trashItems.value.length > 0 && trashItems.value.every((item) => trashSet.value.has(item.id)),
);

function toggleAllTrash(): void {
  if (allTrashSelected.value) {
    clearTrashSelection();
    return;
  }
  trashSelected.value = trashItems.value.map((item) => item.id);
  trashAnchor.value = null;
}

function clearTrashSelection(): void {
  trashSelected.value = [];
  trashAnchor.value = null;
}

function selectedTrashItems(): NoteTrashItem[] {
  return trashItems.value.filter((item) => trashSet.value.has(item.id));
}

async function restoreTrashSelected(): Promise<void> {
  const items = selectedTrashItems();
  if (items.length === 0 || trashBusy.value) return;

  const noteIds = items.filter((item) => item.kind === 'note').map((item) => item.id);
  const folderIds = items.filter((item) => item.kind === 'folder').map((item) => item.id);
  const restoredIds: string[] = [];

  trashBusy.value = true;
  try {
    let restored = 0;
    if (noteIds.length > 0) {
      restored += (await notesApi.restoreMany(noteIds)).restored;
      restoredIds.push(...noteIds);
    }
    if (folderIds.length > 0) {
      restored += (await notesApi.restoreFolders(folderIds)).restored;
      restoredIds.push(...folderIds);
    }
    message.success(`已恢复 ${restored} 项`);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    trashBusy.value = false;
    // 恢复接口只返回数量，没有笔记/分类数据可落位；回收站本地移除已成功的项，树等实时事件兜底
    if (restoredIds.length > 0) removeTrashItemsLocally(restoredIds);
  }
}

function purgeTrashSelected(): void {
  const items = selectedTrashItems();
  if (items.length === 0 || trashBusy.value) return;

  dialog.warning({
    title: '彻底删除',
    content: `选中的 ${items.length} 项及其子笔记将无法恢复，确定删除吗？`,
    positiveText: '彻底删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      if (trashBusy.value) return;
      const noteIds = items.filter((item) => item.kind === 'note').map((item) => item.id);
      const folderIds = items.filter((item) => item.kind === 'folder').map((item) => item.id);
      const removedIds: string[] = [];

      trashBusy.value = true;
      try {
        if (noteIds.length > 0) {
          await notesApi.purgeMany(noteIds);
          removedIds.push(...noteIds);
        }
        if (folderIds.length > 0) {
          await notesApi.purgeFolders(folderIds);
          removedIds.push(...folderIds);
        }
        message.success('已彻底删除选中项');
      } catch (error) {
        message.error((error as Error).message);
      } finally {
        trashBusy.value = false;
        // 已彻底删除的条目本地移除，不重新拉取回收站列表
        if (removedIds.length > 0) removeTrashItemsLocally(removedIds);
      }
    },
  });
}

async function restoreTrashItem(item: NoteTrashItem): Promise<void> {
  if (restoreBusyId.value || trashBusy.value) return;

  restoreBusyId.value = item.id;
  try {
    if (item.kind === 'folder') await notesApi.restoreFolders([item.id]);
    else await notesApi.restore(item.id);
    message.success(item.kind === 'folder' ? '已恢复分类' : '已恢复笔记');
    // 接口只返回数量，没有节点数据可插入树；回收站本地移除，树等实时事件兜底
    removeTrashItemsLocally([item.id]);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    restoreBusyId.value = '';
  }
}

function purgeTrashItem(item: NoteTrashItem): void {
  if (trashBusy.value) return;
  dialog.warning({
    title: '彻底删除',
    content:
      item.kind === 'folder'
        ? `分类「${item.title}」及其中的笔记将无法恢复，确定删除吗？`
        : `「${item.title}」及其子笔记将无法恢复，确定删除吗？`,
    positiveText: '彻底删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      if (trashBusy.value) return;
      trashBusy.value = true;
      try {
        if (item.kind === 'folder') await notesApi.purgeFolders([item.id]);
        else await notesApi.purge(item.id);
        message.success('已彻底删除');
        // 已彻底删除的条目本地移除，不重新拉取回收站列表
        removeTrashItemsLocally([item.id]);
      } catch (error) {
        message.error((error as Error).message);
      } finally {
        trashBusy.value = false;
      }
    },
  });
}

function emptyNotesTrash(): void {
  if (trashTotal.value === 0 || trashBusy.value) return;

  dialog.warning({
    title: '清空回收站',
    content: `回收站里的 ${trashTotal.value} 项（笔记和分类）将被永久删除。`,
    positiveText: '清空',
    negativeText: '取消',
    onPositiveClick: async () => {
      if (trashBusy.value) return;
      trashBusy.value = true;
      try {
        // 后端原子清空回收站里的笔记和已删除分类
        const result = await notesApi.emptyTrash();
        message.success(`回收站已清空，共删除 ${result.removed} 篇笔记`);
        // 已全部清空：本地清空列表并重置游标/选择，不重新拉取第一页
        clearTrashLocally();
      } catch (error) {
        message.error((error as Error).message);
      } finally {
        trashBusy.value = false;
      }
    },
  });
}

/* ============================== 拖拽移动 ============================== */

interface MovePayload {
  sourceKind: 'folder' | 'note';
  sourceId: string;
  targetKind: 'folder' | 'note' | null;
  targetId: string | null;
  position?: 'before' | 'inside' | 'after';
}

async function moveNode(payload: MovePayload): Promise<void> {
  const { sourceKind, sourceId, targetKind, targetId, position = 'inside' } = payload;
  if (sourceKind === 'folder' && targetKind === 'folder' && sourceId === targetId) return;
  if (sourceKind === 'folder' && targetKind === 'note') return;
  if (sourceKind === 'note' && targetKind === 'note' && sourceId === targetId) return;

  const sideTop = captureTreeScroll();
  let movedSummary: {
    notebookId: string | null;
    parentNoteId: string | null;
    sortOrder: number;
  } | null = null;

  try {
    let moved = true;
    if (sourceKind === 'folder') {
      let parentId: string | null = null;
      let beforeId: string | null = null;
      let afterId: string | null = null;

      if (targetKind === 'folder' && targetId) {
        if (position === 'inside') {
          parentId = targetId;
        } else {
          const targetFolder = treeData.value.folders.find((item) => item.id === targetId);
          parentId = targetFolder?.parentId ?? null;
          if (position === 'before') beforeId = targetId;
          else afterId = targetId;
        }
      }

      const result = await notesApi.positionNotebook(sourceId, { parentId, beforeId, afterId });
      applyFolderOrders(result.siblings);
      moved = moveTreeFolderLocally(sourceId, result.folder.parentId, result.folder.sortOrder);
    } else {
      const target =
        targetKind === 'note' && targetId
          ? treeData.value.notes.find((item) => item.id === targetId)
          : null;

      let notebookId: string | null = null;
      let parentNoteId: string | null = null;
      let beforeId: string | null = null;
      let afterId: string | null = null;

      if (targetKind === 'folder') {
        notebookId = targetId;
      } else if (target) {
        notebookId = target.notebookId;
        if (position === 'inside') {
          parentNoteId = target.id;
        } else {
          parentNoteId = target.parentNoteId;
          if (position === 'before') beforeId = target.id;
          else afterId = target.id;
        }
      }

      const summary = await notesApi.position(sourceId, {
        notebookId,
        parentNoteId,
        beforeId,
        afterId,
      });

      movedSummary = summary;
      moved = moveTreeNoteLocally(sourceId, summary.notebookId, summary.parentNoteId);
      const node = treeData.value.notes.find((item) => item.id === sourceId);
      if (node) node.sortOrder = summary.sortOrder;
    }

    // 只有放进节点内部才需要展开；同级前后排序不展开目标
    const isNewParent = Boolean(targetId) && position === 'inside';
    if (targetId && isNewParent) {
      expanded.value[targetId] = true;
      // 拖进还没加载过子节点的目标时补拉一次，避免展开后是空目录
      const parentNode = findTreeNode(treeNodes.value, targetId);
      if (parentNode) await ensureChildren(parentNode);
    }

    if (!moved) await reloadTreePreservingScroll();

    await nextTick();
    restoreTreeScroll(sideTop);

    if (current.value?.id === sourceId && movedSummary) {
      current.value = {
        ...current.value,
        notebookId: movedSummary.notebookId,
        parentNoteId: movedSummary.parentNoteId,
        sortOrder: movedSummary.sortOrder,
      };
    }
  } catch (error) {
    message.error((error as Error).message);
  }
}

function onRootDrop(event: DragEvent): void {
  setActiveNoteDrag(null);
  stopDragScroll();
  if (selecting.value) return;
  const raw = event.dataTransfer?.getData('application/x-haven-note');
  if (!raw) return;
  try {
    const source = JSON.parse(raw) as { sourceKind: 'folder' | 'note'; sourceId: string };
    void moveNode({
      sourceKind: source.sourceKind,
      sourceId: source.sourceId,
      targetKind: null,
      targetId: null,
    });
  } catch {
    // 忽略无效拖拽数据
  }
}

/* ============================== 导入 / 导出 ============================== */

function triggerImport(): void {
  importInput.value?.click();
}

async function onImportFiles(event: Event): Promise<void> {
  const input = event.target as HTMLInputElement;
  const files = Array.from(input.files ?? []).filter((file) => /\.(md|markdown)$/i.test(file.name));
  input.value = '';
  if (files.length === 0) {
    message.warning('请选择 Markdown 文件（.md / .markdown）');
    return;
  }

  if (!(await flushSave())) return;
  try {
    const payload = await Promise.all(
      files.map(async (file) => ({ name: file.name, content: await file.text() })),
    );
    const result = await notesApi.import(payload, targetFolderId());
    if (result.imported > 0) message.success(`已导入 ${result.imported} 篇笔记`);
    if (result.failed.length > 0) {
      message.error(`${result.failed.length} 个文件导入失败：${result.failed[0]?.error ?? ''}`);
    }
    // 导入接口只返回成功数量，没有新笔记数据，无法本地插入；保留整树兜底
    await reloadTreePreservingScroll();
  } catch (error) {
    message.error((error as Error).message);
  }
}

/* ============================== 笔记历史 ============================== */

function formatDateTime(ms: number): string {
  return new Date(ms).toLocaleString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  });
}

async function openHistory(): Promise<void> {
  const note = current.value;
  if (!note) return;

  if (!(await flushDraft())) return;
  if (current.value?.id !== note.id) return;
  historyOpen.value = true;
  historyLoading.value = true;
  historyRevisions.value = [];
  revisionDetail.value = null;
  try {
    const items = await notesApi.revisions(note.id);
    if (current.value?.id === note.id) historyRevisions.value = items;
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    historyLoading.value = false;
  }
}

async function compareRevision(revision: NoteRevision): Promise<void> {
  diffLoading.value = true;
  try {
    revisionDetail.value = await notesApi.revision(revision.id);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    diffLoading.value = false;
  }
}

function restoreRevision(): void {
  const detail = revisionDetail.value;
  const note = current.value;
  if (!detail || !note) return;

  dialog.warning({
    title: '恢复历史版本',
    content: `将用历史版本「${detail.title}」覆盖当前标题和正文并保存，确定恢复吗？`,
    positiveText: '恢复此版本',
    negativeText: '取消',
    onPositiveClick: async () => {
      if (current.value?.id !== note.id) return;
      title.value = detail.title;
      content.value = normalizeText(detail.content);
      await nextTick();
      markEdited();
      if (dirty.value) {
        const ok = await save();
        if (!ok) return;
      }
      revisionDetail.value = null;
      historyOpen.value = false;
      message.success('已恢复历史版本');
    },
  });
}

function clearNoteHistory(): void {
  const note = current.value;
  if (!note) return;

  dialog.warning({
    title: '清理笔记历史',
    content: '确定清理这篇笔记的全部保存历史吗？当前内容不会改变。',
    positiveText: '清理',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        const result = await notesApi.clearRevisions(note.id);
        historyRevisions.value = [];
        revisionDetail.value = null;
        message.success(`已清理 ${result.removed} 版历史`);
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

/* ============================== 笔记操作 ============================== */

function confirmDeleteNote(): void {
  if (!current.value) return;
  const noteId = current.value.id;
  const noteTitle = title.value.trim() || current.value.title || '无标题笔记';
  const childCount = collectSubtreeIds(noteId).length - 1;

  dialog.warning({
    title: '删除笔记',
    content: `「${noteTitle}」${
      childCount > 0 ? `及其 ${childCount} 篇子笔记` : ''
    }会进入回收站，可随时恢复。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        // 先等在途草稿落完再删，避免删除后草稿请求又把草稿写回来
        cancelDraftTimer();
        if (draftInFlight) await draftInFlight.catch(() => false);
        await notesApi.remove(noteId);
        if (current.value?.id === noteId) closeCurrentNote();
        removeNotesFromTree([noteId]);
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

/* ============================== 快捷键 ============================== */

useEventListener(window, 'keydown', (event: KeyboardEvent) => {
  if (!(event.ctrlKey || event.metaKey)) return;

  if (event.key.toLowerCase() === 's') {
    event.preventDefault();
    void save();
  }
});

// 行被虚拟列表卸载时 dragend 可能不会冒泡回列表，兜底停止自动滚动并清理拖拽状态
useEventListener(window, 'dragend', () => {
  setActiveNoteDrag(null);
  stopDragScroll();
});
useEventListener(window, 'drop', () => {
  setActiveNoteDrag(null);
  stopDragScroll();
});
</script>

<template>
  <div ref="appRef" class="notes-app" :class="{ compact }">
    <div v-if="sidebarOpen" class="backdrop only-mobile" @click="sidebarOpen = false" />

    <aside class="sidebar" :class="{ open: sidebarOpen }">
      <div class="side-search">
        <SearchInput
          v-model="searchQuery"
          placeholder="搜索标题和正文…"
          :busy="searching"
          @search="runSearch"
        />
      </div>

      <div class="side-head">
        <span class="side-title">{{ searchActive ? '搜索结果' : '全部笔记' }}</span>
        <div class="side-actions">
          <MultiSelectButton :active="selecting" @toggle="toggleSelectMode" />
          <NButton
            quaternary
            size="small"
            class="side-btn h-icon-btn"
            title="导入 Markdown"
            aria-label="导入 Markdown"
            @click="triggerImport"
          >
            <template #icon><IconUpload /></template>
          </NButton>
          <NButton
            quaternary
            size="small"
            class="side-btn h-icon-btn"
            title="新建文件夹"
            aria-label="新建文件夹"
            @click="openFolderDialog()"
          >
            <template #icon><IconFolderPlus /></template>
          </NButton>
        </div>
      </div>

      <SelectionBar
        v-if="batchSelected.length > 0"
        :count="batchSelected.length"
        :all-selected="allNotesSelected"
        @toggle-all="toggleAllNotes"
        @clear="exitBatch"
      >
        <NButton size="tiny" :disabled="batchSelected.length === 0" @click="openBatchMove">
          移动
        </NButton>
        <NButton
          size="tiny"
          :disabled="batchSelected.length === 0 || batchBusy"
          @click="batchDownload"
        >
          下载
        </NButton>
        <NButton
          size="tiny"
          type="error"
          ghost
          :disabled="batchSelected.length === 0"
          @click="batchDelete"
        >
          删除
        </NButton>
      </SelectionBar>

      <div
        class="side-scroll"
        :data-long-press-select="
          selecting && batchSelected.length > 0 ? '' : undefined
        "
        @click="onSideClick"
        @dragover.prevent="onTreeDragOver"
        @dragleave="onTreeDragLeave"
        @dragend="stopDragScroll"
        @drop.prevent="onRootDrop"
      >
        <TopProgress :active="Boolean(treeLoading[ROOT_KEY]) && treeNodes.length > 0" />
        <template v-if="searchActive">
          <VirtualList
            class="search-list"
            padding-x="0.375rem"
            :items="searchResults"
            :item-size="searchRowSize"
            item-resizable
            key-field="id"
            :has-more="searchHasMore"
            :loading-more="searchLoadingMore"
            :load-error="searchError"
            :padding-bottom="6 + sideBottomInset"
            @load-more="loadMoreSearch"
          >
            <template #default="{ item }">
              <button class="result" @click="openNote(item.id)">
                <MarqueeText class="result-title" mode="hover" :speed="30">
                  <HighlightText :text="item.title" :query="submittedQuery" />
                </MarqueeText>
                <span class="result-snippet">
                  <NoteSnippet :text="item.snippet || item.excerpt" />
                </span>
              </button>
            </template>

            <template #empty>
              <p v-if="searching" class="side-empty">搜索中…</p>
              <CatEmpty
                v-else
                size="xs"
                text="没有匹配的笔记"
                hint="换个关键词，或检查是否在回收站"
              />
            </template>
          </VirtualList>
        </template>

        <template v-else>
          <NVirtualList
            v-if="visibleRows.length > 0"
            ref="treeListRef"
            class="tree-list h-vl-inset-x"
            :style="{ '--tree-row-height': `${treeRowSize}px` }"
            :items="visibleRows"
            :item-size="treeRowSize"
            key-field="key"
            ignore-item-resize
            :padding-bottom="8 + sideBottomInset"
            @scroll="onTreeScroll"
          >
            <template #default="{ item: row }">
              <NoteTreeItem
                v-if="row.type === 'node'"
                :node="row.node"
                :depth="row.depth"
                :open-note-id="current?.id ?? null"
                :target="treeTarget"
                :expanded="expanded"
                :batch-mode="batchMode"
                :selected-ids="batchSelected"
                :renaming="renamingId === row.node.id"
                :rename-draft="renameDraft"
                @select-note="openNote"
                @select-folder="selectFolder"
                @select-root="selectRoot"
                @toggle="toggleNode"
                @create-note="createNote"
                @create-folder="openFolderDialog"
                @start-rename="startRename"
                @update-rename-draft="updateRenameDraft"
                @commit-rename="commitRename"
                @cancel-rename="cancelRename"
                @delete-folder="deleteFolder"
                @share-folder="openFolderShare"
                @toggle-select="toggleBatchSelect"
                @long-press="onTreeLongPress"
                @move-node="moveNode"
              />
              <TreeAutoLoad
                v-else-if="row.type === 'more'"
                :loading="Boolean(treeLoading[row.parentKey])"
                :style="{ paddingLeft: `${0.5 + row.depth * 0.875}rem` }"
                @load="loadMoreTree(row.parentId)"
              />
              <p
                v-else
                class="tree-loading-row"
                :style="{ paddingLeft: `${0.5 + row.depth * 0.875}rem` }"
              >
                加载中…
              </p>
            </template>
          </NVirtualList>
          <ListSkeleton
            v-if="treeLoading[ROOT_KEY] && treeNodes.length === 0"
            variant="list"
            :count="6"
          />
          <CatEmpty
            v-if="treeNodes.length === 0"
            size="sm"
            text="还没有笔记"
            hint="点击右上角新建，猫在稿纸上等你"
          />
        </template>
      </div>

      <footer class="side-foot">
        <span class="side-stats" :title="statsTitle"
          >共 {{ treeStats?.notes ?? treeData.notes.length }} 篇笔记 ·
          {{ treeStats?.folders ?? treeData.folders.length }} 个分类</span
        >
        <NButton
          text
          size="tiny"
          class="trash-btn"
          :title="noteTrashCount > 0 ? `笔记回收站（${noteTrashCount} 项）` : '笔记回收站'"
          @click="openTrash"
        >
          <template #icon><TrashIcon /></template>
          <span>回收站</span>
          <span
            v-if="noteTrashCount > 0"
            class="trash-badge"
            :title="`回收站共 ${noteTrashCount} 项`"
          >
            {{ noteTrashCount > 99 ? '99+' : noteTrashCount }}
          </span>
        </NButton>
      </footer>
    </aside>

    <main class="workspace">
      <header class="topbar">
        <NButton
          quaternary
          size="small"
          class="icon-btn only-mobile h-icon-btn"
          title="笔记树"
          aria-label="笔记树"
          @click="sidebarOpen = !sidebarOpen"
        >
          <template #icon><IconPanelLeft /></template>
        </NButton>

        <template v-if="current">
          <input
            v-model="title"
            class="title-input"
            placeholder="无标题笔记"
            @input="onTitleInput"
          />
          <div class="doc-actions">
            <span class="save-status" :class="{ saving, dirty }">{{ saveStatus }}</span>
            <NButton
              class="h-icon-btn"
              quaternary
              size="small"
              type="primary"
              title="保存 (Ctrl+S)"
              aria-label="保存"
              :loading="saving"
              :disabled="!dirty || saving"
              @click="save()"
            >
              <template #icon><IconSave /></template>
            </NButton>
            <NButton
              class="h-icon-btn"
              quaternary
              size="small"
              title="保存历史"
              aria-label="保存历史"
              @click="openHistory"
            >
              <template #icon><IconHistory /></template>
            </NButton>
            <NButton
              class="h-icon-btn"
              quaternary
              size="small"
              title="分享笔记"
              aria-label="分享笔记"
              @click="openShare"
            >
              <template #icon><IconShare2 /></template>
            </NButton>
            <NButton
              class="h-icon-btn"
              quaternary
              size="small"
              type="error"
              title="删除笔记"
              aria-label="删除笔记"
              @click="confirmDeleteNote"
            >
              <template #icon><IconTrash2 /></template>
            </NButton>
          </div>
        </template>

        <NButton
          size="small"
          type="primary"
          class="new-btn"
          title="新建笔记"
          aria-label="新建笔记"
          :loading="creating"
          :disabled="creating"
          @click="createNote()"
        >
          <template #icon><IconPlus /></template>
          <span v-if="!compact" class="new-text">新建</span>
        </NButton>
      </header>

      <TopProgress :active="Boolean(openingNoteId)" label="正在打开笔记" />
      <template v-if="current">
        <NoteEditor
          ref="editorRef"
          :key="`${current.id}:${editorSession}`"
          :model-value="content"
          :updated-text="updatedText"
          :compact="compact"
          @change="onEditorChange"
          @preview-images="openNoteImagePreview"
        />
      </template>

      <div v-else class="placeholder">
        <CatEmpty text="还没有选择笔记" hint="从左侧选一篇，或新建一篇；猫在稿纸上等你">
          <NButton size="small" :loading="creating" :disabled="creating" @click="createNote()">
            新建笔记
          </NButton>
        </CatEmpty>
      </div>
    </main>

    <ShareDialog
      v-if="current"
      v-model:show="shareOpen"
      kind="note"
      :target="current.id"
      :title="title.trim() || '无标题笔记'"
    />

    <ShareDialog
      v-if="folderShareTarget"
      v-model:show="folderShareOpen"
      kind="notebook"
      :target="folderShareTarget"
      :title="folderShareTitle"
    />

    <FormDialog v-model:show="moveOpen" title="批量移动" width="sm" mask-closable close-on-esc>
      <NForm label-placement="top" size="small">
        <FormField :label="`移动 ${batchSelected.length} 篇笔记到`">
          <FolderSelect
            v-model="moveTargetId"
            :nodes="moveFolderNodes"
            root-label="未分类（根目录）"
            root-value="__root__"
            :loading="moveFolderLoading"
            :remote="moveFolderRemote"
            :placeholder="moveFolderRemote ? '输入名称搜索分类…' : '选择目标分组'"
            @search="onMoveFolderSearch"
          />
        </FormField>
      </NForm>
      <template #footer>
        <FormActions
          submit-text="移动"
          :loading="batchBusy"
          @cancel="moveOpen = false"
          @submit="submitBatchMove"
        />
      </template>
    </FormDialog>

    <FormDialog v-model:show="trashOpen" title="笔记回收站" width="lg" mask-closable close-on-esc>
      <ListSkeleton v-if="trashLoading && trashItems.length === 0" variant="list" :count="6" />
      <CatEmpty
        v-else-if="trashItems.length === 0"
        size="xs"
        text="回收站空空的"
        hint="删除的笔记会先来这里待着"
      />
      <div
        v-else
        class="trash-body"
        data-long-press-always
        :data-long-press-select="
          trashSelecting && trashSelected.length > 0 ? '' : undefined
        "
      >
        <TopProgress :active="(trashLoading || trashLoadingMore) && trashItems.length > 0" />
        <div class="trash-toolbar">
          <span>共 {{ trashTotal }} 项</span>
          <MultiSelectButton :active="trashSelecting" @toggle="toggleTrashSelectMode" />
        </div>
        <SelectionBar
          v-if="trashSelecting && trashSelected.length > 0"
          inline
          :count="trashSelected.length"
          :all-selected="allTrashSelected"
          @toggle-all="toggleAllTrash"
          @clear="exitTrashSelectMode"
        >
          <NButton
            size="tiny"
            :disabled="trashSelected.length === 0 || trashBusy"
            :loading="trashBusy"
            @click="restoreTrashSelected"
          >
            恢复
          </NButton>
          <NButton
            size="tiny"
            type="error"
            ghost
            :disabled="trashSelected.length === 0 || trashBusy"
            @click="purgeTrashSelected"
          >
            彻底删除
          </NButton>
        </SelectionBar>

        <NVirtualList
          ref="trashListRef"
          class="trash-list h-vl-inset-x"
          :style="{ height: trashListHeight, '--trash-row-height': `${trashRowSize}px` }"
          :items="trashListRows"
          :item-size="trashRowSize"
          key-field="key"
          ignore-item-resize
          :padding-bottom="4"
          @scroll="onTrashScroll"
        >
          <template #default="{ item }">
            <div
              class="trash-row"
              :class="{ picked: trashSet.has(item.id) }"
              v-long-press="() => onTrashLongPress(item.id)"
              @click="trashSelecting && toggleTrashSelect(item.id, $event.shiftKey)"
            >
              <SelectionCheck
                v-if="trashSelecting"
                class="trash-check"
                :checked="trashSet.has(item.id)"
                :label="`选择 ${item.title}`"
                @pick="toggleTrashSelect(item.id, $event.shiftKey)"
              />
              <div class="trash-main">
                <MarqueeText class="trash-title" mode="hover" :speed="30">
                  <span v-if="item.kind === 'folder'" class="trash-kind">分类</span>
                  {{ item.title }}
                </MarqueeText>
                <span class="trash-meta">
                  删除于 {{ formatDateTime(item.deletedAt ?? 0) }}
                  <template v-if="item.childCount > 0">
                    · 含 {{ item.childCount }} 篇{{ item.kind === 'folder' ? '笔记' : '子笔记' }}
                  </template>
                </span>
              </div>
              <div class="trash-row-actions" @click.stop>
                <NButton
                  size="tiny"
                  :loading="restoreBusyId === item.id"
                  :disabled="Boolean(restoreBusyId)"
                  @click="restoreTrashItem(item)"
                >
                  恢复
                </NButton>
                <NButton
                  size="tiny"
                  type="error"
                  ghost
                  :disabled="Boolean(restoreBusyId)"
                  @click="purgeTrashItem(item)"
                >
                  彻底删除
                </NButton>
              </div>
            </div>
          </template>
        </NVirtualList>
      </div>
      <template #footer>
        <div class="dialog-actions">
          <NButton
            size="small"
            :disabled="trashTotal === 0 || trashBusy"
            :loading="trashBusy"
            @click="emptyNotesTrash"
          >
            清空回收站
          </NButton>
          <NButton size="small" @click="trashOpen = false">关闭</NButton>
        </div>
      </template>
    </FormDialog>

    <FormDialog
      :show="folderDialog"
      title="新建文件夹"
      width="sm"
      @mask-click="confirmFolderMask"
      @esc="closeFolderNow"
      @update:show="(value) => !value && closeFolderNow()"
    >
      <NForm label-placement="top" size="small">
        <FormField label="文件夹名称" required>
          <NInput
            v-model:value="folderName"
            placeholder="文件夹名称"
            @keydown.enter="submitFolder"
          />
        </FormField>
        <FormField label="所在位置">
          <FolderSelect
            v-model="folderParentId"
            :nodes="moveFolderNodes"
            :root-value="MOVE_ROOT"
            root-label="根目录（未分类）"
            :loading="moveFolderLoading"
            :remote="moveFolderRemote"
            :placeholder="moveFolderRemote ? '输入名称搜索分类…' : '选择所在位置'"
            @search="onMoveFolderSearch"
          />
        </FormField>
      </NForm>
      <template #footer>
        <FormActions
          submit-text="创建"
          :loading="folderSaving"
          @cancel="closeFolderNow()"
          @submit="submitFolder"
        />
      </template>
    </FormDialog>

    <input
      ref="importInput"
      type="file"
      accept=".md,.markdown,text/markdown"
      multiple
      hidden
      @change="onImportFiles"
    />

    <FormDialog v-model:show="historyOpen" title="笔记历史" width="lg" mask-closable close-on-esc>
      <p v-if="historyLoading || diffLoading" class="history-hint">加载中…</p>
      <template v-else-if="revisionDetail">
        <p class="history-title">历史标题：{{ revisionDetail.title }} · 当前标题：{{ title }}</p>
        <DiffView
          :old-text="revisionDetail.content"
          :new-text="content"
          :old-label="`历史版本 ${formatDateTime(revisionDetail.createdAt)}`"
          new-label="当前内容"
        />
      </template>
      <CatEmpty
        v-else-if="historyRevisions.length === 0"
        size="xs"
        text="还没有保存历史"
        hint="保存后这里会出现可回滚的版本"
      />
      <div v-else class="history-list">
        <div v-for="revision in historyRevisions" :key="revision.id" class="history-row">
          <span class="history-time">{{ formatDateTime(revision.createdAt) }}</span>
          <span class="history-size">{{ revision.size }} 字节</span>
          <NButton size="tiny" @click="compareRevision(revision)">对比</NButton>
        </div>
      </div>
      <template #footer>
        <div class="dialog-actions">
          <template v-if="revisionDetail">
            <NButton size="small" @click="revisionDetail = null">返回列表</NButton>
            <NButton size="small" type="primary" @click="restoreRevision"> 恢复此版本 </NButton>
          </template>
          <template v-else>
            <NButton size="small" @click="clearNoteHistory">清理历史</NButton>
            <NButton size="small" @click="historyOpen = false">关闭</NButton>
          </template>
        </div>
      </template>
    </FormDialog>

    <ImageViewer
      v-if="imagePreviewOpen"
      :images="imagePreviewImages"
      :start="imagePreviewStart"
      @close="imagePreviewOpen = false"
    />
  </div>
</template>

<style scoped>
.notes-app {
  position: relative;
  display: flex;
  height: 100%;
  min-height: 0;
  overflow: hidden;
  background: var(--h-surface);
}

/* ------------------------------- 顶栏 ------------------------------- */
.topbar {
  display: flex;
  flex-shrink: 0;
  gap: 0.5rem;
  align-items: center;
  min-width: 0;
  height: 3rem;
  padding: 0 0.75rem;
  border-bottom: 1px solid var(--h-border);
}

.new-btn {
  display: flex;
  flex-shrink: 0;
  gap: 0.25rem;
  align-items: center;
  height: 2rem;
  padding: 0 0.75rem;
  margin-left: auto;
  font-size: 0.8125rem;
  color: var(--h-on-primary);
  cursor: pointer;
  background: var(--h-primary);
  border: 0;
  border-radius: 0.5rem;
  transition: background 0.15s ease;
}

.new-btn:hover {
  background: var(--h-primary-hover);
}

.icon-btn {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 2rem;
  height: 2rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.icon-btn:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

/* ------------------------------- 布局 ------------------------------- */
.sidebar {
  display: flex;
  flex-shrink: 0;
  flex-direction: column;
  width: 16rem;
  min-height: 0;
  background: var(--h-surface);
  border-right: 1px solid var(--h-border);
}

.side-search {
  flex-shrink: 0;
  padding: 0.5rem 0.5rem 0.25rem;
}

.side-head {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: space-between;
  height: 2.5rem;
  padding: 0 0.5rem 0 0.75rem;
}

.side-title {
  font-size: 0.6875rem;
  font-weight: 600;
  color: var(--h-text-dim);
  letter-spacing: 0.08em;
}

.side-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.625rem;
  height: 1.625rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.side-btn:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.side-btn.active {
  color: var(--h-primary);
  background: var(--h-primary-soft);
}

.side-actions {
  display: flex;
  gap: 0.125rem;
  align-items: center;
}

.trash-body {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  min-height: 0;
}

.trash-toolbar {
  display: flex;
  gap: 0.5rem;
  align-items: center;
}

.trash-toolbar span {
  margin-right: auto;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.trash-list {
  /* 抵消 FormDialog 卡片右内边距，让虚拟列表滚动条贴到弹窗最右侧 */
  --h-vl-padding-right: 1.5rem;
  flex: none;
  width: calc(100% + 1.5rem);
  min-height: 0;
  margin-right: -1.5rem;
}

.trash-row {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  height: var(--trash-row-height, 2.75rem);
  padding: 0 0.5rem;
  cursor: pointer;
  border-bottom: 1px solid var(--h-border);
  border-radius: 0.375rem;
  contain: layout style;
}

.trash-row:hover {
  background: var(--h-hover);
}

.trash-row.picked {
  background: var(--h-primary-soft);
}

.trash-check {
  flex-shrink: 0;
}

.trash-main {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.125rem;
  min-width: 0;
}

.trash-title {
  min-width: 0;
  font-size: 0.75rem;
  color: var(--h-text);
}

.trash-kind {
  display: inline-block;
  padding: 0 0.25rem;
  margin-right: 0.25rem;
  font-size: 0.5625rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-radius: 0.1875rem;
}

.trash-meta {
  font-size: 0.5625rem;
  color: var(--h-text-dim);
}

.trash-row-actions {
  display: flex;
  flex-shrink: 0;
  gap: 0.25rem;
  align-items: center;
}

.history-hint {
  padding: 1.5rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
}

.history-title {
  margin: 0 0 0.5rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  word-break: break-all;
}

.history-list {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
  max-height: min(55vh, 28rem);
  padding-right: 0.25rem;
  overflow-y: auto;
}

.history-row {
  display: flex;
  gap: 0.75rem;
  align-items: center;
  padding: 0.375rem 0.5rem;
  border-bottom: 1px solid var(--h-border);
}

.history-time {
  flex: 1;
  font-size: 0.75rem;
  color: var(--h-text);
}

.history-size {
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.side-scroll {
  position: relative;
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
  /* 横向与底部不留白，让虚拟列表滚动条贴到侧栏右侧和底部；内容留白由列表内边距提供 */
  padding: 0;
  overflow: hidden;
}

.side-scroll > :not(.h-virtual-list):not(.tree-list):not(.top-progress) {
  width: auto;
  margin-right: 0.375rem;
  margin-left: 0.375rem;
}

.tree-list {
  --h-vl-padding-x: 0.375rem;
  flex: 1;
  min-height: 0;
}

.search-list {
  --h-vl-padding-x: 0.375rem;
  flex: 1;
  min-height: 0;
}

.search-list :deep(.h-virtual-list__empty) {
  padding-right: 0.375rem;
  padding-left: 0.375rem;
}

/* “加载中”行必须和树节点一样高，虚拟列表才不会错位 */
.tree-loading-row {
  box-sizing: border-box;
  display: flex;
  align-items: center;
  width: 100%;
  height: var(--tree-row-height, 1.875rem);
  padding: 0 0.375rem;
  margin: 0;
  overflow: hidden;
  font-family: inherit;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
  border: 0;
  border-radius: 0.4375rem;
  pointer-events: none;
}

.side-empty {
  padding: 1rem 0.75rem;
  margin: 0;
  font-size: 0.75rem;
  line-height: 1.6;
  color: var(--h-text-dim);
}

.side-foot {
  display: flex;
  flex-shrink: 0;
  gap: 0.5rem;
  align-items: center;
  justify-content: space-between;
  padding: 0.5rem 0.75rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  border-top: 1px solid var(--h-border);
}

/* 侧栏很窄时优先省略统计文字，回收站按钮保持可点 */
.side-stats {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.trash-btn {
  display: flex;
  flex-shrink: 0;
  gap: 0.3125rem;
  align-items: center;
  justify-content: center;
  height: 2rem;
  padding: 0 0.625rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.trash-btn:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
  border-color: var(--h-primary-border);
}

/* NButton 默认图标带上下外边距和绝对定位，这里拉平后与文字垂直居中 */
.trash-btn :deep(.n-button__icon),
.trash-btn :deep(.n-button__icon .n-icon-slot) {
  position: static;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 0.875rem;
  height: 0.875rem;
  margin: 0;
  line-height: 1;
  transform: none;
}

.trash-btn :deep(svg) {
  display: block;
  font-size: 0.8125rem;
  color: var(--h-primary);
}

.trash-badge {
  min-width: 1rem;
  height: 1rem;
  padding: 0 0.25rem;
  margin-left: 0.0625rem;
  font-size: 0.5625rem;
  line-height: 1rem;
  color: var(--h-primary);
  text-align: center;
  background: var(--h-primary-soft);
  border: 1px solid var(--h-primary-border);
  border-radius: 999px;
}

/* ------------------------------ 搜索结果 ------------------------------ */
.result {
  display: flex;
  flex-direction: column;
  gap: 0.1875rem;
  width: 100%;
  padding: 0.5rem 0.625rem;
  text-align: left;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.4375rem;
}

.result:hover {
  background: var(--h-hover);
}

.result-title {
  min-width: 0;
  font-size: 0.8125rem;
  color: var(--h-text-strong);
}

.result-snippet {
  display: -webkit-box;
  overflow: hidden;
  font-size: 0.6875rem;
  line-height: 1.5;
  color: var(--h-text-dim);
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
}

/* ------------------------------ 工作区 ------------------------------ */
.workspace {
  position: relative;
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
}

.title-input {
  flex: 1;
  min-width: 0;
  height: 2rem;
  padding: 0;
  font-family: inherit;
  font-size: 1.125rem;
  font-weight: 600;
  color: var(--h-text-strong);
  background: transparent;
  border: 0;
  outline: none;
}

.title-input::placeholder {
  color: var(--h-text-dim);
}

.doc-actions {
  display: flex;
  flex-shrink: 0;
  gap: 0.25rem;
  align-items: center;
}

.save-status {
  margin-right: 0.25rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  white-space: nowrap;
}

.save-status.dirty {
  color: var(--h-warning);
}

.save-status.saving {
  color: var(--h-primary);
}

.act {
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

.act:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.act:disabled {
  cursor: not-allowed;
  opacity: 0.4;
}

.act.save {
  color: var(--h-primary);
}

.act.on {
  color: var(--h-warning);
  background: color-mix(in oklab, var(--h-warning) 14%, transparent);
}

.act.danger:hover {
  color: var(--h-danger);
  background: color-mix(in oklab, var(--h-danger) 14%, transparent);
}

/* ------------------------------ 空状态 ------------------------------ */
.placeholder {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.5rem;
  align-items: center;
  justify-content: center;
  padding: 2rem;
  text-align: center;
}

.placeholder-icon {
  font-size: 2.5rem;
  color: var(--h-primary);
  opacity: 0.8;
}

.placeholder-title {
  margin: 0.5rem 0 0;
  font-size: 0.9375rem;
  font-weight: 500;
  color: var(--h-text);
}

.placeholder-hint {
  margin: 0 0 0.75rem;
  font-size: 0.75rem;
  color: var(--h-text-dim);
}

/* ------------------------------- 弹窗 ------------------------------- */
.dialog-actions {
  display: flex;
  gap: 0.5rem;
  justify-content: flex-end;
}

/* ------------------------------ 响应式 ------------------------------ */
.only-mobile {
  display: none;
}

/* 用容器宽度而不是视口宽度：桌面端把窗口拉窄也会变成抽屉布局 */
.notes-app.compact .only-mobile {
  display: flex;
}

.notes-app.compact .new-text {
  display: none;
}

.notes-app.compact .new-btn {
  justify-content: center;
  width: 2rem;
  padding: 0;
}

.notes-app.compact .sidebar {
  position: absolute;
  top: 0;
  bottom: 0;
  left: 0;
  z-index: 20;
  width: min(86%, 20rem);
  transform: translateX(-100%);
  transition: transform 0.2s ease;
}

.notes-app.compact .sidebar.open {
  transform: none;
}

.notes-app.compact .backdrop {
  position: absolute;
  inset: 0;
  z-index: 15;
  background: rgba(0, 0, 0, 0.45);
}

.notes-app.compact .topbar {
  gap: 0.375rem;
  padding: 0 0.5rem;
}

.notes-app.compact .title-input {
  font-size: 1rem;
}
</style>
