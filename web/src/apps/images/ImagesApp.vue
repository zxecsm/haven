<script setup lang="ts">
import { onKeyStroke, useElementSize } from '@vueuse/core';
import IconCopy from '~icons/lucide/copy';
import IconMoreHorizontal from '~icons/lucide/more-horizontal';
import IconUpload from '~icons/lucide/upload';
import { NButton, NDropdown, useMessage, type DropdownOption } from 'naive-ui';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';

import { imagesApi } from '@/api/images';
import CatEmpty from '@/components/CatEmpty.vue';
import ImageViewer, { type ViewerImage } from '@/components/ImageViewer.vue';
import ListSkeleton from '@/components/ListSkeleton.vue';
import SelectionBar from '@/components/SelectionBar.vue';
import TopProgress from '@/components/TopProgress.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import MarqueeText from '@/components/ui/MarqueeText.vue';
import MultiSelectButton from '@/components/ui/MultiSelectButton.vue';
import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import TrashDialog from '@/components/ui/TrashDialog.vue';
import TrashIcon from '@/components/ui/TrashIcon.vue';
import VirtualList from '@/components/VirtualList.vue';
import type { VirtualListAnchor } from '@/composables/useVirtualListController';
import type { TrashItem, TrashScrollPosition } from '@/components/ui/trash';
import { useRealtimeStore } from '@/stores/realtime';
import { useSettingsStore } from '@/stores/settings';
import type { HostedImage } from '@/types/api';
import { dangerOption, dividerOption } from '@/utils/dropdown';
import { APP_COMPACT_WIDTH } from '@/utils/layout';
import { resolveLongPressSelectAction } from '@/utils/longPress';
import { BASE_FONT_SIZE } from '@/utils/rem';
import { useUploadStore } from '@/uploads/queue';

type UploadResult = HostedImage & { duplicate?: boolean; restored?: boolean };

const message = useMessage();
const dialog = useSafeDialog();
const uploads = useUploadStore();
const realtime = useRealtimeStore();
const settings = useSettingsStore();

const PAGE_SIZE = 60;
const TRASH_PAGE_SIZE = 50;

const items = ref<HostedImage[]>([]);
const total = ref(0);
const loading = ref(false);
const loadingMore = ref(false);
const listError = ref('');
const nextCursor = ref<string | null>(null);
const uploadBusy = ref(false);
const fileInput = ref<HTMLInputElement>();
const resultOpen = ref(false);
const uploadResults = ref<UploadResult[]>([]);
const root = ref<HTMLElement>();
const contentHostRef = ref<HTMLElement>();
const gridRef = ref<{
  capturePosition: () => VirtualListAnchor;
  restorePosition: (anchor: VirtualListAnchor) => Promise<boolean>;
  scrollToTop: () => void;
} | null>(null);
const { width } = useElementSize(root);
const { width: contentWidth } = useElementSize(contentHostRef);
const compact = computed(() => width.value > 0 && width.value < APP_COMPACT_WIDTH);
const selectedIds = ref<Set<string>>(new Set());
const selectionAnchor = ref<string | null>(null);
const selecting = ref(false);
const trashOpen = ref(false);
const trashLoading = ref(false);
const trashItems = ref<TrashItem[]>([]);
/** 回收站里的完整图片数据，恢复时直接插回列表 */
const trashRecords = new Map<string, HostedImage>();
const trashTotal = ref(0);
/** 回收站总条数，用于底部入口徽标，列表未打开时也保持最新 */
const trashCount = ref(0);
const trashHasMore = ref(false);
const trashLoadingMore = ref(false);
const batchBusy = ref(false);
const trashNextCursor = ref<string | null>(null);
const trashDialogRef = ref<{
  capturePosition: () => TrashScrollPosition;
  restorePosition: (position: TrashScrollPosition) => Promise<void>;
} | null>(null);
let trashLoadSeq = 0;
let loadSeq = 0;
let libraryReloadTimer: ReturnType<typeof setTimeout> | null = null;
const previewOpen = ref(false);
const previewStart = ref(0);

/** 网格卡片按 11rem 最小宽度自动分列，虚拟列表按行渲染 */
const GRID_INSET_X_REM = 0.75;
const SCROLLBAR_TRACK_REM = 0.5;
const gridGap = computed(() => Math.round(0.75 * BASE_FONT_SIZE * settings.scale));
/** 上下留白移入虚拟列表内容内部，滚动条贴面板上下边缘 */
const gridInsetY = computed(() => Math.round(0.75 * BASE_FONT_SIZE * settings.scale));
const gridMinWidth = computed(() => Math.round(11 * BASE_FONT_SIZE * settings.scale));
const gridAvailableWidth = computed(() =>
  Math.max(
    0,
    contentWidth.value -
      Math.round(GRID_INSET_X_REM * BASE_FONT_SIZE * settings.scale) * 2 -
      Math.round(SCROLLBAR_TRACK_REM * BASE_FONT_SIZE * settings.scale),
  ),
);
const gridColumns = computed(() => {
  const available = gridAvailableWidth.value;
  if (available <= 0) return 1;
  return Math.max(
    1,
    Math.floor((available + gridGap.value) / (gridMinWidth.value + gridGap.value)),
  );
});
const gridRowSize = computed(() => {
  const columns = gridColumns.value;
  const cell =
    (Math.max(1, gridAvailableWidth.value) - gridGap.value * Math.max(0, columns - 1)) /
    Math.max(1, columns);
  const thumb = (cell * 10) / 16;
  return Math.round(thumb + 4.5 * BASE_FONT_SIZE * settings.scale + gridGap.value);
});
const gridResetKey = computed(
  () => `${gridColumns.value}:${Math.round(gridAvailableWidth.value / 40)}:${settings.scale}`,
);
const gridRows = computed(() => {
  const columns = gridColumns.value;
  const rows: Array<{ key: string; items: HostedImage[] }> = [];
  for (let index = 0; index < items.value.length; index += columns) {
    const rowItems = items.value.slice(index, index + columns);
    rows.push({ key: rowItems.map((item) => item.id).join('|'), items: rowItems });
  }
  return rows;
});

const copyOptions = [
  { label: '复制直链', key: 'url' },
  { label: '复制 Markdown', key: 'markdown' },
  { label: '复制 HTML', key: 'html' },
];

const itemMenuOptions: DropdownOption[] = [
  ...copyOptions,
  dividerOption('divider-delete'),
  dangerOption('删除', 'delete'),
];
const initialLoading = computed(() => loading.value && items.value.length === 0);
/** 底部状态栏的总条数 */
const countText = computed(() => (initialLoading.value ? '加载中…' : `共 ${total.value} 张`));
const refreshing = computed(() => loading.value && items.value.length > 0);
const selectedCount = computed(() => selectedIds.value.size);
const selectedItems = computed(() => items.value.filter((item) => selectedIds.value.has(item.id)));
const allSelected = computed(
  () => items.value.length > 0 && items.value.every((item) => selectedIds.value.has(item.id)),
);
const previewImages = computed<ViewerImage[]>(() =>
  items.value.map((item) => ({
    src: item.url,
    name: item.title,
    downloadUrl: item.url,
  })),
);

function clearSelection(): void {
  selectionAnchor.value = null;
  if (selectedIds.value.size > 0) selectedIds.value = new Set();
}

function toggleSelectMode(): void {
  selecting.value = !selecting.value;
  if (!selecting.value) clearSelection();
}

function exitSelectMode(): void {
  if (!selecting.value) return;
  clearSelection();
  selecting.value = false;
}

onKeyStroke('Escape', () => {
  if (selecting.value) exitSelectMode();
});

function toggleSelected(id: string): void {
  const next = new Set(selectedIds.value);
  if (next.has(id)) {
    next.delete(id);
    selectionAnchor.value = id;
    selectedIds.value = next;
    return;
  }
  next.add(id);
  selectedIds.value = next;
  selectionAnchor.value = id;
}

function selectRange(id: string): void {
  const list = items.value.map((item) => item.id);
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
  const range = list.slice(start, end + 1);
  selectedIds.value = new Set(range);
  selectionAnchor.value = id;
}

function onPick(item: HostedImage, event: MouseEvent): void {
  if (event.shiftKey) {
    event.preventDefault();
    selectRange(item.id);
    return;
  }
  toggleSelected(item.id);
}

function onCardClick(item: HostedImage, event: MouseEvent): void {
  if (!selecting.value) {
    openPreview(item);
    return;
  }
  if (event.shiftKey) {
    event.preventDefault();
    selectRange(item.id);
    return;
  }
  toggleSelected(item.id);
}

/** 触摸端长按图片卡片：未进入多选时选中并进入多选；已进入多选时做区间选择 */
function onCardLongPress(item: HostedImage): void {
  const selected = selectedIds.value.has(item.id);
  const action = resolveLongPressSelectAction({
    hasSelection: selectedIds.value.size > 0,
    hasAnchor: Boolean(selectionAnchor.value),
    selected,
  });
  if (action === 'enter') {
    selecting.value = true;
    if (!selected) toggleSelected(item.id);
    else selectionAnchor.value = item.id;
    return;
  }
  if (action === 'reanchor') {
    selectionAnchor.value = item.id;
    return;
  }
  selectRange(item.id);
}

function toggleSelectAll(): void {
  if (allSelected.value) {
    clearSelection();
    return;
  }
  const ids = items.value.map((item) => item.id);
  selectedIds.value = new Set(ids);
  selectionAnchor.value = ids[0] ?? null;
}

function openPreview(item: HostedImage): void {
  previewStart.value = Math.max(
    0,
    items.value.findIndex((entry) => entry.id === item.id),
  );
  previewOpen.value = true;
}

function scrollContentTop(): void {
  gridRef.value?.scrollToTop();
}

function listPage(cursor: string | null): Promise<Awaited<ReturnType<typeof imagesApi.list>>> {
  return imagesApi.list(1, PAGE_SIZE, cursor ?? undefined);
}

async function loadCounts(): Promise<void> {
  try {
    const counts = await imagesApi.counts();
    trashCount.value = counts.trash;
  } catch {
    // 计数加载失败不影响主列表，后续操作或打开回收站时会刷新
  }
}

async function load(): Promise<void> {
  const seq = ++loadSeq;
  loading.value = true;
  loadingMore.value = false;
  listError.value = '';
  try {
    const result = await listPage(null);
    if (seq !== loadSeq) return;
    items.value = result.items;
    total.value = result.total;
    nextCursor.value = result.nextCursor;
    clearSelection();
    await nextTick();
    scrollContentTop();
  } catch (error) {
    if (seq === loadSeq) {
      listError.value = (error as Error).message;
      message.error((error as Error).message);
    }
  } finally {
    if (seq === loadSeq) loading.value = false;
  }
}

async function loadMore(): Promise<void> {
  const cursor = nextCursor.value;
  if (!cursor || loading.value || loadingMore.value) return;

  const seq = loadSeq;
  loadingMore.value = true;
  listError.value = '';
  try {
    const result = await listPage(cursor);
    if (seq !== loadSeq) return;
    const known = new Set(items.value.map((item) => item.id));
    items.value = [...items.value, ...result.items.filter((item) => !known.has(item.id))];
    total.value = result.total;
    nextCursor.value = result.nextCursor;
  } catch (error) {
    if (seq === loadSeq) listError.value = (error as Error).message;
  } finally {
    if (seq === loadSeq) loadingMore.value = false;
  }
}

/** 刷新到当前已加载深度，并按可见项锚点还原滚动位置 */
async function reloadLoaded(): Promise<void> {
  const depth = Math.max(PAGE_SIZE, items.value.length);
  const anchor = gridRef.value?.capturePosition() ?? null;
  const seq = ++loadSeq;
  loading.value = true;
  loadingMore.value = false;
  listError.value = '';
  try {
    const collected: HostedImage[] = [];
    let cursor: string | null = null;
    let latestTotal = total.value;
    let latestCursor: string | null = null;

    for (let page = 0; page < 20; page += 1) {
      const result = await listPage(cursor);
      if (seq !== loadSeq) return;
      latestTotal = result.total;
      collected.push(...result.items);
      latestCursor = result.nextCursor;
      if (collected.length >= depth || !latestCursor) break;
      cursor = latestCursor;
    }

    items.value = collected;
    total.value = latestTotal;
    nextCursor.value = latestCursor;
    pruneSelection();
    if (anchor) {
      await nextTick();
      await gridRef.value?.restorePosition(anchor);
    }
  } catch (error) {
    if (seq === loadSeq) {
      listError.value = (error as Error).message;
      message.error((error as Error).message);
    }
  } finally {
    if (seq === loadSeq) loading.value = false;
  }
}

function scheduleRealtimeReload(): void {
  if (libraryReloadTimer) clearTimeout(libraryReloadTimer);
  libraryReloadTimer = setTimeout(() => {
    libraryReloadTimer = null;
    void reloadLoaded();
    void loadCounts();
    if (trashOpen.value) void loadTrash();
  }, 300);
}

function mapTrashItem(item: HostedImage): TrashItem {
  const originalUrl = `/api/images/file/${item.id}`;
  return {
    id: item.id,
    title: item.title,
    subtitle: `${item.width}×${item.height} · ${sizeText(item)}`,
    thumbUrl: item.thumbUrl,
    src: originalUrl,
    downloadUrl: originalUrl,
  };
}

function trashPage(cursor: string | null): Promise<Awaited<ReturnType<typeof imagesApi.trash>>> {
  return imagesApi.trash(1, TRASH_PAGE_SIZE, cursor ?? undefined);
}

async function loadTrash(): Promise<void> {
  const seq = ++trashLoadSeq;
  trashLoading.value = true;
  trashLoadingMore.value = false;
  try {
    const result = await trashPage(null);
    if (seq !== trashLoadSeq) return;
    trashRecords.clear();
    for (const item of result.items) trashRecords.set(item.id, item);
    trashItems.value = result.items.map(mapTrashItem);
    trashTotal.value = result.total;
    trashCount.value = result.total;
    trashNextCursor.value = result.nextCursor;
    trashHasMore.value = Boolean(result.nextCursor);
  } catch (error) {
    if (seq === trashLoadSeq) message.error((error as Error).message);
  } finally {
    if (seq === trashLoadSeq) trashLoading.value = false;
  }
}

async function loadMoreTrash(): Promise<void> {
  const cursor = trashNextCursor.value;
  if (trashLoading.value || trashLoadingMore.value || !cursor) return;

  const seq = trashLoadSeq;
  trashLoadingMore.value = true;
  try {
    const result = await trashPage(cursor);
    if (seq !== trashLoadSeq) return;

    for (const item of result.items) trashRecords.set(item.id, item);
    const known = new Set(trashItems.value.map((item) => item.id));
    trashItems.value = [
      ...trashItems.value,
      ...result.items.map(mapTrashItem).filter((item) => !known.has(item.id)),
    ];
    trashTotal.value = result.total;
    trashCount.value = result.total;
    trashNextCursor.value = result.nextCursor;
    trashHasMore.value = Boolean(result.nextCursor);
  } catch (error) {
    if (seq === trashLoadSeq) message.error((error as Error).message);
  } finally {
    if (seq === trashLoadSeq) trashLoadingMore.value = false;
  }
}

/** 恢复/彻底删除后只改本地回收站数据，不改变滚动位置 */
function removeTrashLocal(ids: string[]): void {
  const removed = new Set(ids);
  const before = trashItems.value.length;
  trashItems.value = trashItems.value.filter((item) => !removed.has(item.id));
  const removedCount = before - trashItems.value.length;
  trashTotal.value = Math.max(0, trashTotal.value - removedCount);
  trashCount.value = Math.max(0, trashCount.value - removedCount);
  for (const id of ids) trashRecords.delete(id);
}

/** 恢复的图片按原始创建时间归位，不重拉 */
function insertRestoredImages(records: HostedImage[]): void {
  const known = new Set(items.value.map((item) => item.id));
  const candidates = records.filter((record) => !known.has(record.id));
  if (candidates.length === 0) return;

  const anchor = gridRef.value?.capturePosition() ?? null;
  items.value = [...items.value, ...candidates].sort(
    (a, b) => b.createdAt - a.createdAt || b.id.localeCompare(a.id),
  );
  total.value += candidates.length;
  if (anchor) void nextTick().then(() => gridRef.value?.restorePosition(anchor));
}

function openTrash(): void {
  trashOpen.value = true;
  trashNextCursor.value = null;
  trashHasMore.value = false;
  void loadTrash();
}

async function restoreTrash(ids: string[]): Promise<void> {
  if (ids.length === 0 || batchBusy.value) return;
  batchBusy.value = true;
  const succeeded: string[] = [];
  try {
    const result = await imagesApi.restore(ids);
    succeeded.push(...ids);
    const restored = result.restored;
    message.success(`已恢复 ${restored} 张图片`);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    if (succeeded.length > 0) {
      const records = succeeded
        .map((id) => trashRecords.get(id))
        .filter((record): record is HostedImage => Boolean(record));
      removeTrashLocal(succeeded);
      insertRestoredImages(records);
    }
    batchBusy.value = false;
  }
}

async function purgeTrash(ids: string[]): Promise<void> {
  if (ids.length === 0 || batchBusy.value) return;
  batchBusy.value = true;
  const succeeded: string[] = [];
  try {
    const result = await imagesApi.purge(ids);
    succeeded.push(...ids);
    const purged = result.purged;
    message.success(`已彻底删除 ${purged} 张图片`);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    if (succeeded.length > 0) removeTrashLocal(succeeded);
    batchBusy.value = false;
  }
}

async function emptyTrash(): Promise<void> {
  if (batchBusy.value) return;
  batchBusy.value = true;
  try {
    const result = await imagesApi.emptyTrash();
    message.success(`已清空回收站，共 ${result.purged} 张图片`);
    trashItems.value = [];
    trashRecords.clear();
    trashTotal.value = 0;
    trashCount.value = 0;
    trashNextCursor.value = null;
    trashHasMore.value = false;
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    batchBusy.value = false;
  }
}

onMounted(() => {
  void load();
  void loadCounts();
});

watch(
  () => realtime.lastEvent,
  (event) => {
    if (event?.topic !== 'images') return;
    if ((event.data as { type?: string })?.type !== 'library') return;
    // 多次变更合并成一次刷新，服务端数据为准，避免本地局部更新与真实状态漂移
    scheduleRealtimeReload();
  },
);
// 断线重连后定向推送不会回放，主动补拉列表与回收站状态
watch(
  () => realtime.resyncSeq,
  () => {
    scheduleRealtimeReload();
  },
);

onBeforeUnmount(() => {
  if (libraryReloadTimer) clearTimeout(libraryReloadTimer);
});

/** 上传成功后直接插入列表顶部，不重新拉整页，避免滚动位置被拉回顶部 */
function insertUploadedImage(result: UploadResult): void {
  uploadResults.value = [result, ...uploadResults.value];
  resultOpen.value = true;
  if (result.restored) trashCount.value = Math.max(0, trashCount.value - 1);
  if (items.value.some((item) => item.id === result.id)) return;
  // 活跃记录已存在但不在当前已加载页里时，不应重复插入或虚增总数
  if (result.duplicate && !result.restored) return;

  const anchor = gridRef.value?.capturePosition() ?? null;
  if (result.restored) {
    // 从回收站恢复的旧图片按原始创建时间归位，而不是一律插到顶部
    items.value = [...items.value, result].sort(
      (a, b) => b.createdAt - a.createdAt || b.id.localeCompare(a.id),
    );
  } else {
    items.value = [result, ...items.value];
  }
  total.value += 1;
  if (anchor) {
    void nextTick().then(() => gridRef.value?.restorePosition(anchor));
  }
}

async function upload(files: File[]): Promise<void> {
  if (!files.length) return;

  uploadBusy.value = true;
  try {
    const started = files.map((file) =>
      uploads.enqueue({
        target: 'image',
        file,
        meta: { title: file.name.replace(/\.[^.]+$/, '') },
        onSuccess: (result) => {
          insertUploadedImage(result as UploadResult);
        },
        onError: (error) => {
          message.error(`${file.name}：${error.message}`);
        },
      }),
    );

    await Promise.all(started.map((item) => item.done));
  } finally {
    uploadBusy.value = false;
    if (fileInput.value) fileInput.value.value = '';
  }
}

function onFileChange(event: Event): void {
  const input = event.target as HTMLInputElement;
  void upload(Array.from(input.files ?? []));
}

async function copy(text: string, successText = '已复制'): Promise<void> {
  try {
    await navigator.clipboard.writeText(text);
    message.success(successText);
  } catch {
    message.error('复制失败，请手动复制');
  }
}

function onItemMenu(item: HostedImage, key: string | number): void {
  const value = String(key);
  if (value === 'url') void copy(absoluteUrl(item));
  else if (value === 'markdown') void copy(markdownFor(item));
  else if (value === 'html') void copy(htmlFor(item));
  else if (value === 'delete') remove(item);
}

function absoluteUrl(item: HostedImage): string {
  return new URL(item.url, window.location.origin).href;
}

function escapeHtml(value: string): string {
  return value
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

function markdownFor(item: HostedImage): string {
  const alt = item.title.replace(/([\\\[\]])/g, '\\$1');
  return `![${alt}](${absoluteUrl(item)})`;
}

function htmlFor(item: HostedImage): string {
  return `<img src="${absoluteUrl(item)}" alt="${escapeHtml(item.title)}" />`;
}

function remove(item: HostedImage): void {
  dialog.warning({
    title: '删除图片',
    content: `「${item.title}」会移入回收站，可在回收站中恢复。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await imagesApi.remove(item.id);
        removeLocal([item.id]);
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

async function batchCopy(kind: 'url' | 'markdown' | 'html'): Promise<void> {
  const selected = selectedItems.value;
  if (selected.length === 0) return;
  const text = selected
    .map((item) =>
      kind === 'url' ? absoluteUrl(item) : kind === 'markdown' ? markdownFor(item) : htmlFor(item),
    )
    .join('\n');
  const label = kind === 'url' ? '直链' : kind === 'markdown' ? 'Markdown' : 'HTML';
  await copy(text, `已复制 ${selected.length} 条${label}`);
}

function onBatchCopySelect(key: string | number): void {
  void batchCopy(key as 'url' | 'markdown' | 'html');
}

function batchDelete(): void {
  const ids = [...selectedIds.value];
  if (ids.length === 0 || batchBusy.value) return;
  dialog.warning({
    title: '批量删除图片',
    content: `选中的 ${ids.length} 张图片会移入回收站，可在回收站中恢复。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      batchBusy.value = true;
      const succeeded: string[] = [];
      try {
        const result = await imagesApi.batchRemove(ids);
        succeeded.push(...ids);
        const removed = result.removed;
        message.success(`已删除 ${removed} 张图片`);
        if (removed < ids.length) {
          // 部分条目已在其他端失效，按服务端最新列表校正
          void reloadLoaded();
          void loadCounts();
        }
      } catch (error) {
        message.error((error as Error).message);
      } finally {
        if (succeeded.length > 0) removeLocal(succeeded);
        batchBusy.value = false;
      }
    },
  });
}

function removeLocal(ids: string[]): void {
  const removed = new Set(ids);
  const before = items.value.length;
  items.value = items.value.filter((item) => !removed.has(item.id));
  const removedCount = before - items.value.length;
  total.value = Math.max(0, total.value - removedCount);
  if (removedCount > 0) trashCount.value += removedCount;
  pruneSelection();
}

/** 列表被刷新/替换后，把选中集合与锚点收敛到仍然存在的条目上 */
function pruneSelection(): void {
  const known = new Set(items.value.map((item) => item.id));
  if (selectedIds.value.size > 0) {
    const next = new Set([...selectedIds.value].filter((id) => known.has(id)));
    if (next.size !== selectedIds.value.size) selectedIds.value = next;
  }
  if (selectionAnchor.value && !known.has(selectionAnchor.value)) selectionAnchor.value = null;
}

function sizeText(item: HostedImage): string {
  if (item.size < 1024) return `${item.size} B`;
  if (item.size < 1024 * 1024) return `${(item.size / 1024).toFixed(1)} KB`;
  return `${(item.size / 1024 / 1024).toFixed(1)} MB`;
}
</script>

<template>
  <div ref="root" class="images-app" :class="{ compact }">
    <TopProgress :active="refreshing || loadingMore" />
    <header class="topbar">
      <MultiSelectButton :active="selecting" @toggle="toggleSelectMode" />

      <NButton
        size="small"
        type="primary"
        class="upload-btn"
        title="上传图片"
        aria-label="上传图片"
        :loading="uploadBusy"
        @click="fileInput?.click()"
      >
        <template #icon><IconUpload /></template>
        <span v-if="!compact" class="upload-text">{{ uploadBusy ? '上传中…' : '上传图片' }}</span>
      </NButton>
    </header>

    <SelectionBar
      v-if="selectedCount > 0"
      :count="selectedCount"
      unit="张"
      :all-selected="allSelected"
      @toggle-all="toggleSelectAll"
      @clear="exitSelectMode"
    >
      <NDropdown
        trigger="click"
        :options="copyOptions"
        :disabled="batchBusy"
        @select="onBatchCopySelect"
      >
        <NButton size="tiny" :disabled="batchBusy">复制</NButton>
      </NDropdown>
      <NButton size="tiny" type="error" ghost :disabled="batchBusy" @click="batchDelete">
        删除
      </NButton>
    </SelectionBar>

    <div ref="contentHostRef" class="content">
      <ListSkeleton v-if="initialLoading" variant="grid" :count="8" />

      <VirtualList
        v-else
        ref="gridRef"
        class="image-grid"
        data-long-press-always
        :data-long-press-select="selecting && selectedIds.size > 0 ? '' : undefined"
        :items="gridRows"
        :item-size="gridRowSize"
        item-resizable
        key-field="key"
        :reset-key="gridResetKey"
        :has-more="Boolean(nextCursor)"
        :loading-more="loadingMore"
        :load-error="listError"
        :padding-top="gridInsetY"
        :padding-bottom="gridInsetY + gridGap"
        padding-x="0.75rem"
        @load-more="loadMore"
      >
        <template #default="{ item: row }">
          <div
            class="grid"
            :style="{
              gridTemplateColumns: `repeat(${gridColumns}, minmax(0, 1fr))`,
              columnGap: `${gridGap}px`,
              rowGap: '0px',
              paddingBottom: `${gridGap}px`,
            }"
          >
            <figure
              v-for="item in row.items"
              :key="item.id"
              class="card"
              :class="{ selected: selectedIds.has(item.id) }"
              v-long-press="() => onCardLongPress(item)"
              @click="onCardClick(item, $event)"
            >
              <SelectionCheck
                v-if="selecting"
                class="pick"
                :checked="selectedIds.has(item.id)"
                :label="`选择 ${item.title}`"
                @pick="onPick(item, $event)"
              />
              <div class="thumb">
                <img
                  v-image-fallback="item.url"
                  :src="item.thumbUrl || item.url"
                  :alt="item.title"
                  loading="lazy"
                  decoding="async"
                />
              </div>

              <figcaption>
                <MarqueeText class="title" mode="hover" :speed="30" :text="item.title" />
                <span class="meta">{{ item.width }}×{{ item.height }} · {{ sizeText(item) }}</span>
              </figcaption>

              <div class="actions" @click.stop>
                <NDropdown
                  trigger="click"
                  size="small"
                  placement="bottom-end"
                  :options="itemMenuOptions"
                  @select="(key) => onItemMenu(item, key)"
                >
                  <NButton
                    quaternary
                    size="tiny"
                    class="act h-icon-btn"
                    title="更多"
                    aria-label="更多"
                  >
                    <template #icon><IconMoreHorizontal /></template>
                  </NButton>
                </NDropdown>
              </div>
            </figure>
          </div>
        </template>

        <template #empty>
          <div class="empty">
            <CatEmpty text="相册里还没有鱼" hint="上传第一张图片，猫会帮你看着">
              <NButton size="small" type="primary" @click="fileInput?.click()">
                上传第一张
              </NButton>
            </CatEmpty>
          </div>
        </template>
      </VirtualList>
    </div>

    <footer class="status-foot">
      <button
        type="button"
        class="foot-btn"
        :title="trashCount > 0 ? `回收站（${trashCount} 张）` : '回收站'"
        @click="openTrash"
      >
        <TrashIcon />
        <span>回收站</span>
        <span v-if="trashCount > 0" class="foot-badge" :title="`回收站共 ${trashCount} 张图片`">
          {{ trashCount > 99 ? '99+' : trashCount }}
        </span>
      </button>
      <span class="foot-count">{{ countText }}</span>
    </footer>

    <ImageViewer
      v-if="previewOpen"
      :images="previewImages"
      :start="previewStart"
      @close="previewOpen = false"
    />

    <input ref="fileInput" type="file" accept="image/*" multiple hidden @change="onFileChange" />

    <FormDialog v-model:show="resultOpen" title="上传完成" width="lg">
      <div class="results">
        <article v-for="item in uploadResults" :key="item.id" class="result-item">
          <div class="result-preview">
            <img v-image-fallback="item.url" :src="item.thumbUrl || item.url" :alt="item.title" />
          </div>

          <div class="result-info">
            <div class="result-title">
              {{ item.title }}
              <span v-if="item.restored" class="duplicate-badge">已从回收站恢复</span>
              <span v-else-if="item.duplicate" class="duplicate-badge">已在图库中</span>
            </div>
            <div class="result-meta">
              {{ item.width }} × {{ item.height }} · {{ sizeText(item) }} · {{ item.mime }}
            </div>

            <div class="copy-row">
              <span class="copy-label">链接</span>
              <code>{{ absoluteUrl(item) }}</code>
              <NButton
                class="h-icon-btn"
                quaternary
                size="tiny"
                title="复制链接"
                aria-label="复制链接"
                @click="copy(absoluteUrl(item))"
              >
                <template #icon><IconCopy /></template>
              </NButton>
            </div>
            <div class="copy-row">
              <span class="copy-label">Markdown</span>
              <code>{{ markdownFor(item) }}</code>
              <NButton
                class="h-icon-btn"
                quaternary
                size="tiny"
                title="复制 Markdown"
                aria-label="复制 Markdown"
                @click="copy(markdownFor(item))"
              >
                <template #icon><IconCopy /></template>
              </NButton>
            </div>
            <div class="copy-row">
              <span class="copy-label">HTML</span>
              <code>{{ htmlFor(item) }}</code>
              <NButton
                class="h-icon-btn"
                quaternary
                size="tiny"
                title="复制 HTML"
                aria-label="复制 HTML"
                @click="copy(htmlFor(item))"
              >
                <template #icon><IconCopy /></template>
              </NButton>
            </div>
          </div>
        </article>
      </div>

      <template #footer>
        <div class="result-footer">
          <NButton size="small" type="primary" @click="resultOpen = false">关闭</NButton>
        </div>
      </template>
    </FormDialog>

    <TrashDialog
      ref="trashDialogRef"
      v-model:show="trashOpen"
      title="图床回收站"
      :items="trashItems"
      :loading="trashLoading"
      :loading-more="trashLoadingMore"
      :has-more="trashHasMore"
      :total="trashTotal"
      :busy="batchBusy"
      unit="张"
      empty-text="回收站是空的"
      empty-hint="删除的图片会先来到这里"
      @load-more="loadMoreTrash"
      @restore="restoreTrash"
      @purge="purgeTrash"
      @empty="emptyTrash"
    />
  </div>
</template>

<style scoped>
.images-app {
  position: relative;
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  background: var(--h-surface);
}

.topbar {
  display: flex;
  flex-shrink: 0;
  gap: 0.75rem;
  align-items: center;
  justify-content: flex-end;
  height: 3rem;
  padding: 0 0.75rem;
  border-bottom: 1px solid var(--h-border);
}

.upload-btn {
  display: flex;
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
}

.upload-btn:disabled {
  cursor: wait;
  opacity: 0.7;
}

.content {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
  /* 不留白，让虚拟列表滚动条贴到面板边缘；内容留白由列表内边距提供 */
  padding: 0;
  overflow: hidden;
}

.content > :not(.h-virtual-list) {
  width: auto;
  margin: 0.75rem;
}

.content :deep(.h-virtual-list__empty) {
  padding-right: 0.75rem;
  padding-left: 0.75rem;
}

.image-grid {
  flex: 1;
  min-height: 0;
}

.status-foot {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: space-between;
  padding: 0.375rem 0.75rem;
  background: var(--h-surface);
  border-top: 1px solid var(--h-border);
}

.foot-count {
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.foot-badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 1.125rem;
  height: 1.125rem;
  padding: 0 0.3125rem;
  font-size: 0.625rem;
  font-variant-numeric: tabular-nums;
  line-height: 1;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border: 1px solid var(--h-primary-border);
  border-radius: 999rem;
}

.foot-btn {
  display: flex;
  gap: 0.3125rem;
  align-items: center;
  height: 2rem;
  padding: 0 0.625rem;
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
  flex-shrink: 0;
  font-size: 0.8125rem;
  color: var(--h-primary);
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
  width: 100%;
  height: 100%;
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

.text-btn {
  padding: 0.25rem 0.625rem;
  font-size: 0.75rem;
  color: var(--h-primary);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-primary-border);
  border-radius: 0.375rem;
}

.grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(11rem, 1fr));
  gap: 0.75rem;
}

.card {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
  padding: 0.375rem;
  margin: 0;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.75rem;
  transition: all 0.14s ease;
}

.card:hover {
  z-index: 1;
  border-color: var(--h-primary-border);
}

.card.selected {
  border-color: var(--h-primary);
  box-shadow: 0 0 0 1px var(--h-primary-border);
}

.pick {
  position: absolute;
  top: 0.5rem;
  left: 0.5rem;
  z-index: 2;
  width: 1.75rem;
  height: 1.75rem;
  background: color-mix(in oklab, #000 62%, transparent);
  border: 1px solid color-mix(in oklab, #fff 55%, transparent);
  border-radius: 0.5rem;
  box-shadow: 0 2px 8px rgba(0, 0, 0, 0.35);
}

.pick:hover {
  background: color-mix(in oklab, #000 72%, transparent);
}

.pick :deep(.selection-check__box) {
  border-color: color-mix(in oklab, #fff 85%, transparent);
}

.thumb {
  overflow: hidden;
  cursor: pointer;
  background: var(--h-surface);
  border-radius: 0.5rem;
  aspect-ratio: 16 / 10;
}

.thumb img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

figcaption {
  display: flex;
  flex-direction: column;
  padding: 0 0.25rem;
}

.title {
  min-width: 0;
  font-size: 0.75rem;
  color: var(--h-text);
}

.meta {
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.actions {
  position: absolute;
  top: 0.625rem;
  right: 0.625rem;
  display: flex;
  gap: 0.125rem;
  padding: 0.125rem;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
  opacity: 0;
  transition: opacity 0.12s ease;
}

.card:hover .actions {
  opacity: 1;
}

.act {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.375rem;
  height: 1.375rem;
  font-size: 0.875rem;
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

.results {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
  max-height: min(62vh, 36rem);
  overflow-y: auto;
}

.result-item {
  display: flex;
  gap: 0.75rem;
  padding: 0.625rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.625rem;
}

.result-preview {
  flex-shrink: 0;
  width: 7rem;
  height: 7rem;
  overflow: hidden;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.result-preview img {
  width: 100%;
  height: 100%;
  object-fit: contain;
}

.result-info {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.375rem;
  min-width: 0;
}

.result-title {
  display: flex;
  flex-wrap: wrap;
  gap: 0.375rem;
  align-items: center;
  font-size: 0.8125rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.duplicate-badge {
  padding: 0.0625rem 0.375rem;
  font-size: 0.5625rem;
  font-weight: 400;
  color: #b45309;
  background: color-mix(in oklab, #f59e0b 16%, transparent);
  border-radius: 999rem;
}

.result-meta {
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.copy-row {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  min-width: 0;
}

.copy-label {
  flex-shrink: 0;
  width: 4.25rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.copy-row code {
  flex: 1;
  min-width: 0;
  padding: 0.1875rem 0.375rem;
  overflow: hidden;
  font-size: 0.625rem;
  color: var(--h-text);
  white-space: nowrap;
  text-overflow: ellipsis;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.25rem;
}

.copy-btn {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.5rem;
  height: 1.5rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 0.25rem;
}

.copy-btn:hover {
  color: var(--h-primary);
  border-color: var(--h-primary-border);
  background: var(--h-primary-soft);
}

.result-footer {
  display: flex;
  justify-content: flex-end;
}

@media (max-width: 640px) {
  .result-item {
    flex-direction: column;
  }

  .result-preview {
    width: 100%;
    height: 9rem;
  }
}

.images-app.compact .upload-text {
  display: none;
}

.images-app.compact .upload-btn {
  justify-content: center;
  width: 2rem;
  padding: 0;
}

@media (hover: none) {
  .actions {
    opacity: 1;
  }
}
</style>
