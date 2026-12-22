<script setup lang="ts">
import { onKeyStroke, useElementSize, useStorage } from '@vueuse/core';
import IconCheck from '~icons/lucide/check';
import IconEye from '~icons/lucide/eye';
import IconGlobe from '~icons/lucide/globe';
import IconImage from '~icons/lucide/image';
import IconLock from '~icons/lucide/lock';
import IconMoreHorizontal from '~icons/lucide/more-horizontal';
import IconRefresh from '~icons/lucide/refresh-cw';
import IconStar from '~icons/lucide/star';
import IconTrash2 from '~icons/lucide/trash-2';
import IconUpload from '~icons/lucide/upload';
import {
  NButton,
  NCheckbox,
  NDropdown,
  NForm,
  NInput,
  NSelect,
  useMessage,
  type DropdownOption,
} from 'naive-ui';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { useDirtyForm } from '@/composables/useDirtyForm';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';

import { wallpapersApi, type WallpaperScope } from '@/api/wallpapers';
import CatEmpty from '@/components/CatEmpty.vue';
import ImageViewer, { type ViewerImage } from '@/components/ImageViewer.vue';
import ListSkeleton from '@/components/ListSkeleton.vue';
import SelectionBar from '@/components/SelectionBar.vue';
import TopProgress from '@/components/TopProgress.vue';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';
import MultiSelectButton from '@/components/ui/MultiSelectButton.vue';
import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import TrashDialog from '@/components/ui/TrashDialog.vue';
import TrashIcon from '@/components/ui/TrashIcon.vue';
import VirtualList from '@/components/VirtualList.vue';
import type { TrashItem, TrashScrollPosition } from '@/components/ui/trash';
import type { VirtualListAnchor } from '@/composables/useVirtualListController';
import { useAuthStore } from '@/stores/auth';
import { useRealtimeStore } from '@/stores/realtime';
import { useSettingsStore } from '@/stores/settings';
import { useWallpaperStore, type WallpaperHistoryEntry } from '@/stores/wallpaper';
import type { Wallpaper, WallpaperVisibility } from '@/types/api';
import { runBatched } from '@/utils/batch';
import { dangerOption, dividerOption } from '@/utils/dropdown';
import { APP_COMPACT_WIDTH } from '@/utils/layout';
import { resolveLongPressSelectAction } from '@/utils/longPress';
import { BASE_FONT_SIZE } from '@/utils/rem';
import { useUploadStore } from '@/uploads/queue';

type WallpaperType = 'desktop' | 'mobile';

const auth = useAuthStore();
const realtime = useRealtimeStore();
const message = useMessage();
const dialog = useSafeDialog();
const wallpaperStore = useWallpaperStore();
const settings = useSettingsStore();
const uploads = useUploadStore();

const PAGE_SIZE = 60;
const TRASH_PAGE_SIZE = 50;

const items = ref<Wallpaper[]>([]);
const type = useStorage<WallpaperType>('haven:wallpapers:type', 'desktop');
const scope = useStorage<WallpaperScope | 'history'>('haven:wallpapers:scope', 'mine');
const total = ref(0);
const loading = ref(false);
const loadingMore = ref(false);
const listError = ref('');
const nextCursor = ref<string | null>(null);
const contentHostRef = ref<HTMLElement>();
const contentRef = ref<HTMLElement>();
const gridRef = ref<{
  capturePosition: () => VirtualListAnchor;
  restorePosition: (anchor: VirtualListAnchor) => Promise<boolean>;
  scrollToTop: () => void;
} | null>(null);
const { width: contentWidth } = useElementSize(contentHostRef);
const selectedIds = ref<Set<string>>(new Set());
const selectionAnchor = ref<string | null>(null);
const selecting = ref(false);
const trashOpen = ref(false);
const trashLoading = ref(false);
const trashItems = ref<TrashItem[]>([]);
/** 回收站里的完整壁纸数据，恢复时可以直接插回列表，不用重拉 */
const trashRecords = new Map<string, Wallpaper>();
const trashTotal = ref(0);
/** 回收站总条数，用于底部入口徽标，列表未打开时也保持最新 */
const trashCount = ref(0);
const trashHasMore = ref(false);
const trashLoadingMore = ref(false);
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
const loadedCovers = ref<Record<string, boolean>>({});
const uploadVisibility = useStorage<WallpaperVisibility>(
  'haven:wallpapers:uploadVisibility',
  'private',
);

/** 壁纸网格按 12rem 最小宽度分列，虚拟列表按行渲染 */
const GRID_INSET_X_REM = 0.75;
const SCROLLBAR_TRACK_REM = 0.5;
const gridGap = computed(() => Math.round(0.75 * BASE_FONT_SIZE * settings.scale));
/** 上下留白移入虚拟列表内容内部，滚动条贴面板上下边缘 */
const gridInsetY = computed(() => Math.round(0.75 * BASE_FONT_SIZE * settings.scale));
const gridMinWidth = computed(() => Math.round(12 * BASE_FONT_SIZE * settings.scale));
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
  const rows: Array<{ key: string; items: Wallpaper[] }> = [];
  for (let index = 0; index < items.value.length; index += columns) {
    const rowItems = items.value.slice(index, index + columns);
    rows.push({ key: rowItems.map((item) => item.id).join('|'), items: rowItems });
  }
  return rows;
});
const historyEntries = computed(() => {
  const id = auth.user?.id;
  return id ? wallpaperStore.recent(id) : [];
});

const historySelectedEntries = computed(() =>
  historyEntries.value.filter((entry) => historySelected.value.has(historyKey(entry))),
);
const historySelectedCount = computed(() => historySelectedEntries.value.length);
const historyAllSelected = computed(
  () =>
    historyEntries.value.length > 0 &&
    historyEntries.value.every((entry) => historySelected.value.has(historyKey(entry))),
);
const historySelectedFavorite = computed(
  () =>
    historySelectedEntries.value.length > 0 &&
    historySelectedEntries.value.every((entry) => entry.wallpaper.favorite),
);
const historySelectedWallpaperIds = computed(() => [
  ...new Set(historySelectedEntries.value.map((entry) => entry.wallpaper.id).filter(Boolean)),
]);
const canBatchHistoryRemoveWallpaper = computed(
  () =>
    historySelectedEntries.value.length > 0 &&
    historySelectedEntries.value.every((entry) => canDelete(entry.wallpaper)),
);

function historyTime(ms: number): string {
  return new Date(ms).toLocaleString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  });
}

function historyKey(entry: WallpaperHistoryEntry): string {
  return `${entry.wallpaper.id}-${entry.appliedAt}`;
}

function historyThumbSrc(entry: WallpaperHistoryEntry): string {
  const id = entry.wallpaper.id;
  if (id) return `/api/wallpapers/thumb/${id}?v=3`;
  return entry.wallpaper.thumbUrl || entry.wallpaper.url;
}

function historyOriginalSrc(entry: WallpaperHistoryEntry): string {
  const id = entry.wallpaper.id;
  if (id) return `/api/wallpapers/file/${id}`;
  return entry.wallpaper.url;
}

/** 切换历史原图预览 */
const historyPreviewOpen = ref(false);
const historyPreviewStart = ref(0);
const historyPreviewImages = computed<ViewerImage[]>(() =>
  historyEntries.value.map((entry) => ({
    src: historyOriginalSrc(entry),
    name: entry.wallpaper.title,
    downloadUrl: historyOriginalSrc(entry),
  })),
);

function openHistoryPreview(entry: WallpaperHistoryEntry): void {
  const index = historyEntries.value.findIndex((item) => historyKey(item) === historyKey(entry));
  historyPreviewStart.value = Math.max(0, index);
  historyPreviewOpen.value = true;
}

const failedHistory = ref<Set<string>>(new Set());
function onHistoryImageError(event: Event, entry: WallpaperHistoryEntry): void {
  const img = event.target as HTMLImageElement;
  if (img.dataset.fallback !== '1') {
    img.dataset.fallback = '1';
    img.src = historyOriginalSrc(entry);
    return;
  }
  const next = new Set(failedHistory.value);
  next.add(historyKey(entry));
  failedHistory.value = next;
}

const historyRemoveOpen = ref(false);
const historyRemoveTarget = ref<WallpaperHistoryEntry | null>(null);
const historyRemoveWallpaper = ref(false);
const historyRemoving = ref(false);

/** 历史列表的多选状态，键为 wallpaper.id + appliedAt */
const historySelecting = ref(false);
const historySelected = ref<Set<string>>(new Set());
const historyAnchor = ref<string | null>(null);
const historyBatchBusy = ref(false);
const historyBatchRemoveOpen = ref(false);
const historyBatchRemoveWallpaper = ref(false);
const historyBatchRemoving = ref(false);

const historyFavoriteBusy = ref<Set<string>>(new Set());
/** 正在应用 / 随机应用中的壁纸 id，避免重复点击 */
const applyingId = ref('');
const batchFavoriteBusy = ref(false);
const batchBusy = ref(false);
const trashBusy = ref(false);
const randomBusy = ref(false);

/** 收藏 / 取消收藏历史记录里的壁纸，并把最新状态同步回本地历史快照 */
async function toggleHistoryFavorite(entry: WallpaperHistoryEntry): Promise<void> {
  const key = historyKey(entry);
  historyFavoriteBusy.value = new Set(historyFavoriteBusy.value).add(key);
  try {
    const result = await wallpapersApi.favorite(entry.wallpaper.id, !entry.wallpaper.favorite);
    if (userId.value) {
      wallpaperStore.updateHistoryWallpaper(userId.value, entry.wallpaper.id, result.wallpaper);
    }
    if (result.copied) {
      message.success('已收藏并添加到你的壁纸库');
    } else {
      message.success(result.wallpaper.favorite ? '已收藏' : '已取消收藏');
    }
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    const next = new Set(historyFavoriteBusy.value);
    next.delete(key);
    historyFavoriteBusy.value = next;
  }
}

function openHistoryRemove(entry: WallpaperHistoryEntry): void {
  historyRemoveTarget.value = entry;
  historyRemoveWallpaper.value = false;
  historyRemoveOpen.value = true;
}

async function confirmHistoryRemove(): Promise<void> {
  const entry = historyRemoveTarget.value;
  if (!entry || !userId.value) return;
  const alsoRemove = historyRemoveWallpaper.value && canDelete(entry.wallpaper);
  historyRemoving.value = true;
  try {
    if (alsoRemove) {
      await wallpapersApi.remove(entry.wallpaper.id);
      wallpaperStore.clearItem(userId.value, entry.wallpaper.id);
      trashCount.value += 1;
    }
    wallpaperStore.removeHistory(userId.value, entry);
    const next = new Set(historySelected.value);
    next.delete(historyKey(entry));
    historySelected.value = next;
    historyRemoveOpen.value = false;
    message.success(alsoRemove ? '已删除历史，壁纸移入回收站' : '已删除历史记录');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    historyRemoving.value = false;
  }
}

/** 清空历史前先退出多选，避免残留选中的记录 */
function clearHistory(): void {
  if (!userId.value) return;
  clearHistorySelection();
  historySelecting.value = false;
  wallpaperStore.clearHistory(userId.value);
}

async function batchHistoryFavorite(favorite: boolean): Promise<void> {
  const ids = historySelectedWallpaperIds.value;
  if (ids.length === 0 || historyBatchBusy.value) return;

  historyBatchBusy.value = true;
  const succeeded: string[] = [];
  try {
    const results = await runBatched(ids, async (batch) => {
      const result = await wallpapersApi.batchFavorite(batch, favorite);
      succeeded.push(...batch);
      return result;
    });
    const updated = results.reduce((sum, result) => sum + result.updated, 0);
    const copied = results.reduce((sum, result) => sum + result.copied, 0);
    message.success(
      favorite
        ? copied > 0
          ? `已收藏 ${updated} 张，新增 ${copied} 张到壁纸库`
          : `已收藏 ${updated} 张`
        : `已取消收藏 ${updated} 张`,
    );
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    if (succeeded.length > 0 && userId.value) {
      wallpaperStore.setHistoryFavorite(userId.value, succeeded, favorite);
    }
    historyBatchBusy.value = false;
  }
}

function openBatchHistoryRemove(): void {
  if (historySelectedCount.value === 0) return;
  historyBatchRemoveWallpaper.value = false;
  historyBatchRemoveOpen.value = true;
}

async function confirmBatchHistoryRemove(): Promise<void> {
  const entries = historySelectedEntries.value;
  if (entries.length === 0 || !userId.value) return;

  const alsoRemove = historyBatchRemoveWallpaper.value && canBatchHistoryRemoveWallpaper.value;
  const removableIds = alsoRemove
    ? [
        ...new Set(
          entries
            .filter((entry) => canDelete(entry.wallpaper))
            .map((entry) => entry.wallpaper.id)
            .filter(Boolean),
        ),
      ]
    : [];

  historyBatchRemoving.value = true;
  const removedIds: string[] = [];
  try {
    if (removableIds.length > 0) {
      await runBatched(removableIds, async (batch) => {
        await wallpapersApi.batchRemove(batch);
        removedIds.push(...batch);
      });
    }
    wallpaperStore.removeHistoryMany(userId.value, entries);
    clearHistorySelection();
    historyBatchRemoveOpen.value = false;
    message.success(
      alsoRemove
        ? `已删除 ${entries.length} 条历史，壁纸移入回收站`
        : `已删除 ${entries.length} 条历史记录`,
    );
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    if (removedIds.length > 0) {
      for (const id of removedIds) wallpaperStore.clearItem(userId.value, id);
      trashCount.value += removedIds.length;
    }
    historyBatchRemoving.value = false;
  }
}
const uploadDialog = ref(false);
const uploadFiles = ref<File[]>([]);
const uploadType = ref<WallpaperType>('desktop');
const fileInput = ref<HTMLInputElement>();
const uploadFileSummary = computed(() => {
  const files = uploadFiles.value;
  if (files.length === 0) return '未选择文件';
  if (files.length === 1) return files[0]?.name ?? '已选择 1 个文件';
  return `已选择 ${files.length} 个文件`;
});

const editOpen = ref(false);
const editItem = ref<Wallpaper | null>(null);
const editTitle = ref('');
const editType = ref<WallpaperType>('desktop');
const editVisibility = ref<WallpaperVisibility>('private');
const savingEdit = ref(false);

const editGuard = useDirtyForm(
  () => [editTitle.value, editType.value, editVisibility.value],
  () => {
    editOpen.value = false;
  },
  '壁纸信息已经修改，关闭后不会保留。',
);
const { closeNow: closeWallpaperNow, confirmMaskClose: confirmWallpaperMask } = editGuard;

const root = ref<HTMLElement>();
const { width } = useElementSize(root);
const compact = computed(() => width.value > 0 && width.value < APP_COMPACT_WIDTH);
const isSuperadmin = computed(() => auth.user?.role === 'superadmin');
const userId = computed(() => auth.user?.id ?? '');
const appliedId = computed(() =>
  userId.value ? wallpaperStore.get(userId.value, type.value)?.id : '',
);

const scopeOptions = computed(() => {
  const options: Array<{ value: WallpaperScope | 'history'; label: string }> = [
    { value: 'mine', label: '我的' },
    { value: 'public', label: '公开' },
    { value: 'favorites', label: '收藏' },
  ];
  if (isSuperadmin.value) options.push({ value: 'all', label: '全部' });
  options.push({ value: 'history', label: '历史' });
  return options;
});

const typeOptions = [
  { label: '桌面', value: 'desktop' },
  { label: '手机', value: 'mobile' },
];
const visibilityOptions = [
  { label: '公开', value: 'public' },
  { label: '私密', value: 'private' },
];

const typeLabel = computed(() => (type.value === 'desktop' ? '桌面' : '手机'));
const emptyText = computed(() => {
  if (scope.value === 'history') return '还没有切换记录';
  if (scope.value === 'public') return '还没有公开壁纸';
  if (scope.value === 'favorites') return '还没有收藏壁纸';
  if (scope.value === 'all') return '暂时没有壁纸';
  return `还没有自己的${typeLabel.value}壁纸`;
});

const initialLoading = computed(() => loading.value && items.value.length === 0);
const refreshing = computed(() => loading.value && items.value.length > 0);
/** 底部状态栏的总条数：历史范围用本地记录数，其它范围用服务端总数 */
const countText = computed(() => {
  if (scope.value === 'history') return `共 ${historyEntries.value.length} 条`;
  if (initialLoading.value) return '加载中…';
  return `共 ${total.value} 张`;
});
const selectedCount = computed(() => selectedIds.value.size);
const selectedItems = computed(() => items.value.filter((item) => selectedIds.value.has(item.id)));
const allSelected = computed(
  () => items.value.length > 0 && items.value.every((item) => selectedIds.value.has(item.id)),
);
const allSelectedFavorite = computed(
  () => selectedItems.value.length > 0 && selectedItems.value.every((item) => item.favorite),
);
const canBatchDelete = computed(
  () => selectedItems.value.length > 0 && selectedItems.value.every(canDelete),
);
const canBatchVisibility = computed(
  () => selectedItems.value.length > 0 && selectedItems.value.every(isOwn),
);
const batchVisibilityOptions: DropdownOption[] = [
  { label: '设为公开', key: 'public' },
  { label: '设为私密', key: 'private' },
];
const previewImages = computed<ViewerImage[]>(() =>
  items.value.map((item) => ({
    src: item.url,
    name: item.title,
    downloadUrl: item.url,
  })),
);

function isOwn(item: Wallpaper): boolean {
  return item.ownerId === userId.value;
}

function canDelete(item: Wallpaper): boolean {
  return isOwn(item) || isSuperadmin.value;
}

function wallpaperMenuOptions(item: Wallpaper): DropdownOption[] {
  const options: DropdownOption[] = [
    { label: item.favorite ? '取消收藏' : '收藏', key: 'favorite' },
  ];
  if (isOwn(item)) {
    options.push({
      label: item.visibility === 'private' ? '设为公开' : '设为私密',
      key: 'visibility',
    });
    options.push({ label: '编辑壁纸', key: 'edit' });
  }
  if (canDelete(item)) {
    options.push(dividerOption('divider-delete'), dangerOption('删除壁纸', 'delete'));
  }
  return options;
}

function onWallpaperMenu(item: Wallpaper, key: string | number): void {
  const value = String(key);
  if (value === 'favorite') void toggleFavorite(item);
  else if (value === 'visibility') {
    void setWallpaperVisibility(item, item.visibility === 'private' ? 'public' : 'private');
  } else if (value === 'edit') openEdit(item);
  else if (value === 'delete') remove(item);
}

async function setWallpaperVisibility(
  item: Wallpaper,
  visibility: WallpaperVisibility,
): Promise<void> {
  try {
    const updated = await wallpapersApi.update(item.id, { visibility });
    item.visibility = updated.visibility;
    if (scope.value === 'public' && visibility === 'private') removeLocal([item.id]);
    message.success(visibility === 'public' ? '已设为公开' : '已设为私密');
  } catch (error) {
    message.error((error as Error).message);
  }
}

function clearSelection(): void {
  selectionAnchor.value = null;
  if (selectedIds.value.size > 0) selectedIds.value = new Set();
}

function toggleSelectMode(): void {
  if (scope.value === 'history') {
    historySelecting.value = !historySelecting.value;
    if (!historySelecting.value) clearHistorySelection();
    return;
  }
  selecting.value = !selecting.value;
  if (!selecting.value) clearSelection();
}

function exitSelectMode(): void {
  if (scope.value === 'history') {
    if (!historySelecting.value) return;
    clearHistorySelection();
    historySelecting.value = false;
    return;
  }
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

function onPick(item: Wallpaper, event: MouseEvent): void {
  if (event.shiftKey) {
    event.preventDefault();
    selectRange(item.id);
    return;
  }
  toggleSelected(item.id);
}

function onCardClick(item: Wallpaper, event: MouseEvent): void {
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

/** 触摸端长按壁纸卡片：未进入多选时选中并进入多选；已进入多选时做区间选择 */
function onCardLongPress(item: Wallpaper): void {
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

function clearHistorySelection(): void {
  historyAnchor.value = null;
  if (historySelected.value.size > 0) historySelected.value = new Set();
}

function toggleHistorySelected(entry: WallpaperHistoryEntry): void {
  const key = historyKey(entry);
  const next = new Set(historySelected.value);
  if (next.has(key)) {
    next.delete(key);
    historyAnchor.value = key;
    historySelected.value = next;
    return;
  }
  next.add(key);
  historySelected.value = next;
  historyAnchor.value = key;
}

function selectHistoryRange(entry: WallpaperHistoryEntry): void {
  const keys = historyEntries.value.map(historyKey);
  const key = historyKey(entry);
  const to = keys.indexOf(key);
  if (to < 0) return;
  const anchor = historyAnchor.value;
  const from = anchor ? keys.indexOf(anchor) : -1;
  if (from < 0) {
    historySelected.value = new Set([key]);
    historyAnchor.value = key;
    return;
  }
  const start = Math.min(from, to);
  const end = Math.max(from, to);
  historySelected.value = new Set(keys.slice(start, end + 1));
  historyAnchor.value = key;
}

function toggleHistorySelectAll(): void {
  if (historyAllSelected.value) {
    clearHistorySelection();
    return;
  }
  const keys = historyEntries.value.map(historyKey);
  historySelected.value = new Set(keys);
  historyAnchor.value = keys[0] ?? null;
}

function onHistoryPick(entry: WallpaperHistoryEntry, event: MouseEvent): void {
  if (event.shiftKey) {
    event.preventDefault();
    selectHistoryRange(entry);
    return;
  }
  toggleHistorySelected(entry);
}

function onHistoryEntryClick(entry: WallpaperHistoryEntry, event: MouseEvent): void {
  if (!historySelecting.value) {
    openHistoryPreview(entry);
    return;
  }
  onHistoryPick(entry, event);
}

/** 触摸端长按历史记录：未进入多选时选中并进入多选；已进入多选时做区间选择 */
function onHistoryLongPress(entry: WallpaperHistoryEntry): void {
  const key = historyKey(entry);
  const selected = historySelected.value.has(key);
  const action = resolveLongPressSelectAction({
    hasSelection: historySelected.value.size > 0,
    hasAnchor: Boolean(historyAnchor.value),
    selected,
  });
  if (action === 'enter') {
    historySelecting.value = true;
    if (!selected) toggleHistorySelected(entry);
    else historyAnchor.value = key;
    return;
  }
  if (action === 'reanchor') {
    historyAnchor.value = key;
    return;
  }
  selectHistoryRange(entry);
}

function openPreview(item: Wallpaper): void {
  previewStart.value = Math.max(
    0,
    items.value.findIndex((entry) => entry.id === item.id),
  );
  previewOpen.value = true;
}

function scrollContentTop(): void {
  gridRef.value?.scrollToTop();
}

function listPage(cursor: string | null): Promise<Awaited<ReturnType<typeof wallpapersApi.list>>> {
  if (scope.value === 'history') {
    return Promise.resolve({ items: [], total: 0, page: 1, pageSize: PAGE_SIZE, nextCursor: null });
  }
  return wallpapersApi.list(scope.value, type.value, 1, PAGE_SIZE, cursor ?? undefined);
}

async function loadCounts(): Promise<void> {
  try {
    const counts = await wallpapersApi.counts();
    trashCount.value = counts.trash;
  } catch {
    // 计数加载失败不影响主列表，后续操作或打开回收站时会刷新
  }
}

async function load(): Promise<void> {
  if (scope.value === 'history') {
    loading.value = false;
    return;
  }
  if (scope.value === 'all' && !isSuperadmin.value) scope.value = 'mine';

  const seq = ++loadSeq;
  loading.value = true;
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
  if (scope.value === 'history') return;
  const depth = Math.max(PAGE_SIZE, items.value.length);
  const anchor = gridRef.value?.capturePosition() ?? null;
  const seq = ++loadSeq;
  loading.value = true;
  listError.value = '';
  try {
    const collected: Wallpaper[] = [];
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

function removeLocal(ids: string[]): void {
  const removed = new Set(ids);
  const before = items.value.length;
  items.value = items.value.filter((item) => !removed.has(item.id));
  total.value = Math.max(0, total.value - (before - items.value.length));
  selectedIds.value = new Set([...selectedIds.value].filter((id) => !removed.has(id)));
  if (selectionAnchor.value && removed.has(selectionAnchor.value)) selectionAnchor.value = null;
}

function mapTrashItem(item: Wallpaper): TrashItem {
  return {
    id: item.id,
    title: item.title,
    subtitle: `${item.width}×${item.height} · ${sizeText(item)}`,
    thumbUrl: item.thumbUrl,
    src: item.url,
    downloadUrl: item.url,
  };
}

function trashPage(
  cursor: string | null,
): Promise<Awaited<ReturnType<typeof wallpapersApi.trash>>> {
  return wallpapersApi.trash(1, TRASH_PAGE_SIZE, cursor ?? undefined);
}

async function loadTrash(): Promise<void> {
  const seq = ++trashLoadSeq;
  trashLoading.value = true;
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

/** 恢复的壁纸按原始创建时间归位，不重拉 */
function insertRestoredWallpapers(records: Wallpaper[]): void {
  if (scope.value !== 'mine' && scope.value !== 'all') return;
  const known = new Set(items.value.map((item) => item.id));
  const candidates = records.filter(
    (record) => record.type === type.value && !known.has(record.id),
  );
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
  if (ids.length === 0 || trashBusy.value) return;
  trashBusy.value = true;
  const succeeded: string[] = [];
  try {
    const results = await runBatched(ids, async (batch) => {
      const result = await wallpapersApi.restore(batch);
      succeeded.push(...batch);
      return result;
    });
    const restored = results.reduce((sum, result) => sum + result.restored, 0);
    message.success(`已恢复 ${restored} 张壁纸`);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    if (succeeded.length > 0) {
      const records = succeeded
        .map((id) => trashRecords.get(id))
        .filter((record): record is Wallpaper => Boolean(record));
      removeTrashLocal(succeeded);
      insertRestoredWallpapers(records);
    }
    trashBusy.value = false;
  }
}

async function purgeTrash(ids: string[]): Promise<void> {
  if (ids.length === 0 || trashBusy.value) return;
  trashBusy.value = true;
  const succeeded: string[] = [];
  try {
    const results = await runBatched(ids, async (batch) => {
      const result = await wallpapersApi.purge(batch);
      succeeded.push(...batch);
      return result;
    });
    const purged = results.reduce((sum, result) => sum + result.purged, 0);
    message.success(`已彻底删除 ${purged} 张壁纸`);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    if (succeeded.length > 0) removeTrashLocal(succeeded);
    trashBusy.value = false;
  }
}

async function emptyTrash(): Promise<void> {
  if (trashBusy.value) return;
  trashBusy.value = true;
  try {
    const result = await wallpapersApi.emptyTrash();
    message.success(`已清空回收站，共 ${result.purged} 张壁纸`);
    trashItems.value = [];
    trashRecords.clear();
    trashTotal.value = 0;
    trashCount.value = 0;
    trashNextCursor.value = null;
    trashHasMore.value = false;
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    trashBusy.value = false;
  }
}

onMounted(() => {
  void load();
  void loadCounts();
});
watch([scope, type], () => {
  // 切换范围/分类时先清空旧数据，加载失败也不会把上一个范围的列表留在新范围下
  historySelecting.value = false;
  clearHistorySelection();
  items.value = [];
  total.value = 0;
  nextCursor.value = null;
  listError.value = '';
  void load();
});
// 历史重新应用或删除后，清掉已不存在的选中项
watch(historyEntries, (entries) => {
  if (historySelected.value.size === 0) return;
  const keys = new Set(entries.map(historyKey));
  const next = new Set([...historySelected.value].filter((key) => keys.has(key)));
  if (next.size !== historySelected.value.size) historySelected.value = next;
  if (historyAnchor.value && !keys.has(historyAnchor.value)) historyAnchor.value = null;
});
watch(
  () => realtime.lastEvent,
  (event) => {
    if (event?.topic !== 'wallpapers' || (event.data as { type?: string })?.type !== 'library') {
      return;
    }
    // 批量导入可能连续触发多次 library，合并成一次列表刷新
    if (libraryReloadTimer) clearTimeout(libraryReloadTimer);
    libraryReloadTimer = setTimeout(() => {
      libraryReloadTimer = null;
      void reloadLoaded();
      void loadCounts();
    }, 400);
  },
);
onBeforeUnmount(() => {
  if (libraryReloadTimer) clearTimeout(libraryReloadTimer);
});
watch(isSuperadmin, (admin) => {
  if (!admin && scope.value === 'all') scope.value = 'mine';
});

/** 上传/恢复成功后插入列表，避免滚动位置被拉回顶部 */
function insertUploadedWallpaper(
  result: Wallpaper & { duplicate?: boolean; restored?: boolean },
): void {
  if (result.restored) trashCount.value = Math.max(0, trashCount.value - 1);
  if (result.type !== type.value) return;
  if (scope.value !== 'mine' && scope.value !== 'all') return;
  if (items.value.some((item) => item.id === result.id)) return;
  // 活跃记录已存在但不在当前已加载页里时，不应重复插入或虚增总数
  if (result.duplicate && !result.restored) return;

  const anchor = gridRef.value?.capturePosition() ?? null;
  if (result.restored) {
    // 从回收站恢复的旧壁纸按原始创建时间归位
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

function openUploadDialog(): void {
  uploadType.value = type.value;
  uploadFiles.value = [];
  uploadDialog.value = true;
}

function closeUploadDialog(): void {
  uploadDialog.value = false;
  uploadFiles.value = [];
}

function pickFiles(): void {
  fileInput.value?.click();
}

async function upload(
  files: File[],
  targetType: WallpaperType,
  visibility: WallpaperVisibility,
): Promise<void> {
  if (!files.length) return;

  try {
    const started = files.map((file) =>
      uploads.enqueue({
        target: 'wallpaper',
        file,
        meta: {
          type: targetType,
          title: file.name.replace(/\.[^.]+$/, ''),
          visibility,
        },
        onSuccess: (result) => {
          insertUploadedWallpaper(
            result as Wallpaper & { duplicate?: boolean; restored?: boolean },
          );
        },
      }),
    );

    const outcomes = await Promise.all(started.map((item) => item.done));
    let uploaded = 0;
    let restored = 0;
    let duplicates = 0;
    const errors: string[] = [];

    for (const outcome of outcomes) {
      if (!outcome.ok) {
        if (outcome.error) errors.push(outcome.error.message);
        continue;
      }
      const result = outcome.result as Wallpaper & { duplicate?: boolean; restored?: boolean };
      if (result.restored) restored += 1;
      else if (result.duplicate) duplicates += 1;
      else uploaded += 1;
    }

    if (uploaded > 0 || restored > 0 || duplicates > 0) {
      const parts: string[] = [];
      if (uploaded > 0) parts.push(`新增 ${uploaded} 张`);
      if (restored > 0) parts.push(`从回收站恢复 ${restored} 张`);
      if (duplicates > 0) parts.push(`${duplicates} 张已存在，已跳过`);
      message.success(parts.join('，'));
    }
    if (errors.length > 0) message.error(errors.slice(0, 2).join('；'));
  } finally {
    if (fileInput.value) fileInput.value.value = '';
  }
}

function onFileChange(event: Event): void {
  const input = event.target as HTMLInputElement;
  uploadFiles.value = Array.from(input.files ?? []);
  input.value = '';
}

function confirmUpload(): void {
  const files = uploadFiles.value;
  if (!files.length) return;
  const targetType = uploadType.value;
  const visibility = uploadVisibility.value;
  uploadDialog.value = false;
  uploadFiles.value = [];
  void upload(files, targetType, visibility);
}

async function applyWallpaper(item: Wallpaper): Promise<void> {
  if (!userId.value || applyingId.value) return;

  applyingId.value = item.id;
  try {
    await wallpaperStore.apply(userId.value, item);
    message.success('已应用壁纸');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    applyingId.value = '';
  }
}

function apply(item: Wallpaper): void {
  if (isOwn(item)) {
    void applyWallpaper(item);
    return;
  }

  dialog.info({
    title: '应用公开壁纸',
    content: '是否先复制到你的壁纸库？复制后，原作者删除或设为私密也不会影响你。',
    positiveText: '复制并应用',
    negativeText: '仅应用',
    onPositiveClick: async () => {
      try {
        const result = await wallpapersApi.copy(item.id);
        await applyWallpaper(result.wallpaper);
        // 复制出来的壁纸直接插到列表顶部，不重拉
        insertUploadedWallpaper({
          ...result.wallpaper,
          duplicate: result.duplicate,
          restored: result.restored,
        });
      } catch (error) {
        message.error((error as Error).message);
      }
    },
    onNegativeClick: async () => {
      await applyWallpaper(item);
    },
  });
}

async function toggleFavorite(item: Wallpaper): Promise<void> {
  try {
    const result = await wallpapersApi.favorite(item.id, !item.favorite);
    if (result.copied) {
      message.success('已收藏并添加到你的壁纸库');
    } else {
      message.success(result.wallpaper.favorite ? '已收藏' : '已取消收藏');
    }
    // 原地更新收藏状态；收藏列表里取消收藏则移除该行
    items.value = items.value.map((entry) =>
      entry.id === item.id ? { ...entry, ...result.wallpaper } : entry,
    );
    if (scope.value === 'favorites' && !result.wallpaper.favorite) removeLocal([item.id]);
  } catch (error) {
    message.error((error as Error).message);
  }
}

async function random(): Promise<void> {
  if (randomBusy.value) return;

  randomBusy.value = true;
  try {
    const item = await wallpapersApi.random(type.value);
    if (!item) {
      message.warning(`你的${typeLabel.value}壁纸库还是空的`);
      return;
    }
    await applyWallpaper(item);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    randomBusy.value = false;
  }
}

function remove(item: Wallpaper): void {
  dialog.warning({
    title: '删除壁纸',
    content: `「${item.title}」会移入回收站，可在回收站中恢复。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await wallpapersApi.remove(item.id);
        if (userId.value) wallpaperStore.clearItem(userId.value, item.id);
        trashCount.value += 1;
        removeLocal([item.id]);
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

async function batchVisibility(value: string | number): Promise<void> {
  const ids = [...selectedIds.value];
  if (ids.length === 0) return;
  if (!canBatchVisibility.value) {
    message.warning('只能修改自己的壁纸');
    return;
  }
  const visibility = value === 'public' ? 'public' : 'private';
  if (batchBusy.value) return;
  batchBusy.value = true;
  const succeeded: string[] = [];
  try {
    const results = await runBatched(ids, async (batch) => {
      const result = await wallpapersApi.batchVisibility(batch, visibility);
      succeeded.push(...batch);
      return result;
    });
    const updated = results.reduce((sum, result) => sum + result.updated, 0);
    const skipped = results.reduce((sum, result) => sum + result.skipped, 0);
    message.success(
      `已将 ${updated} 张壁纸设为${visibility === 'public' ? '公开' : '私密'}${
        skipped > 0 ? `，跳过 ${skipped} 张` : ''
      }`,
    );
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    if (succeeded.length > 0) {
      const changed = new Set(succeeded);
      items.value = items.value.map((item) =>
        changed.has(item.id) ? { ...item, visibility } : item,
      );
      if (scope.value === 'public' && visibility === 'private') removeLocal(succeeded);
    }
    batchBusy.value = false;
  }
}

async function batchFavorite(favorite: boolean): Promise<void> {
  const ids = [...selectedIds.value];
  if (ids.length === 0 || batchFavoriteBusy.value || batchBusy.value) return;

  batchFavoriteBusy.value = true;
  const succeeded: string[] = [];
  try {
    const results = await runBatched(ids, async (batch) => {
      const result = await wallpapersApi.batchFavorite(batch, favorite);
      succeeded.push(...batch);
      return result;
    });
    const updated = results.reduce((sum, result) => sum + result.updated, 0);
    const copied = results.reduce((sum, result) => sum + result.copied, 0);
    message.success(
      favorite
        ? copied > 0
          ? `已收藏 ${updated} 张，新增 ${copied} 张到壁纸库`
          : `已收藏 ${updated} 张`
        : `已取消收藏 ${updated} 张`,
    );
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    if (succeeded.length > 0) {
      const affected = new Set(succeeded);
      items.value = items.value.map((item) =>
        affected.has(item.id) ? { ...item, favorite } : item,
      );
      if (scope.value === 'favorites' && !favorite) removeLocal(succeeded);
    }
    batchFavoriteBusy.value = false;
  }
}

function batchDelete(): void {
  const ids = [...selectedIds.value];
  if (ids.length === 0 || batchBusy.value) return;
  if (!canBatchDelete.value) {
    message.warning('选中的壁纸里有不能删除的壁纸');
    return;
  }
  dialog.warning({
    title: '批量删除壁纸',
    content: `选中的 ${ids.length} 张壁纸会移入回收站，可在回收站中恢复。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      batchBusy.value = true;
      const succeeded: string[] = [];
      try {
        const results = await runBatched(ids, async (batch) => {
          const result = await wallpapersApi.batchRemove(batch);
          succeeded.push(...batch);
          return result;
        });
        const removed = results.reduce((sum, result) => sum + result.removed, 0);
        message.success(`已删除 ${removed} 张壁纸`);
      } catch (error) {
        message.error((error as Error).message);
      } finally {
        if (succeeded.length > 0) {
          if (userId.value) {
            for (const id of succeeded) wallpaperStore.clearItem(userId.value, id);
          }
          trashCount.value += succeeded.length;
          removeLocal(succeeded);
        }
        batchBusy.value = false;
      }
    },
  });
}

function openEdit(item: Wallpaper): void {
  if (!isOwn(item)) return;
  editItem.value = item;
  editTitle.value = item.title;
  editType.value = item.type;
  editVisibility.value = item.visibility;
  editOpen.value = true;
  editGuard.markClean();
}

async function saveEdit(): Promise<void> {
  const item = editItem.value;
  if (!item) return;
  const title = editTitle.value.trim();
  if (!title) {
    message.warning('标题不能为空');
    return;
  }

  savingEdit.value = true;
  try {
    const updated = await wallpapersApi.update(item.id, {
      title,
      type: editType.value,
      visibility: editVisibility.value,
    });
    closeWallpaperNow();
    if (userId.value) await wallpaperStore.load(userId.value);
    if (updated.type !== type.value) {
      removeLocal([item.id]);
    } else {
      const index = items.value.findIndex((entry) => entry.id === item.id);
      if (index >= 0) items.value.splice(index, 1, updated);
    }
    message.success('壁纸信息已更新');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    savingEdit.value = false;
  }
}

function sizeText(item: Wallpaper): string {
  return `${item.width} × ${item.height}`;
}

function onCoverLoad(id: string): void {
  if (loadedCovers.value[id]) return;
  loadedCovers.value = { ...loadedCovers.value, [id]: true };
}
</script>

<template>
  <div ref="root" class="wallpapers-app" :class="{ compact }">
    <TopProgress :active="refreshing" />
    <header class="topbar">
      <div class="tabs">
        <button :class="{ active: type === 'desktop' }" @click="type = 'desktop'">桌面</button>
        <button :class="{ active: type === 'mobile' }" @click="type = 'mobile'">手机</button>
      </div>

      <div class="actions">
        <MultiSelectButton
          :active="scope === 'history' ? historySelecting : selecting"
          @toggle="toggleSelectMode"
        />
        <NButton
          quaternary
          size="small"
          class="tool h-icon-btn"
          title="随机应用一张"
          aria-label="随机应用一张"
          :loading="randomBusy"
          :disabled="randomBusy"
          @click="random"
        >
          <template #icon><IconRefresh /></template>
        </NButton>
        <NButton
          size="small"
          type="primary"
          class="upload-btn"
          title="上传壁纸"
          aria-label="上传壁纸"
          @click="openUploadDialog"
        >
          <template #icon><IconUpload /></template>
          <span v-if="!compact" class="upload-text">上传壁纸</span>
        </NButton>
      </div>
    </header>

    <div class="scope-bar">
      <button
        v-for="option in scopeOptions"
        :key="option.value"
        class="scope-tab"
        :class="{ active: scope === option.value }"
        @click="scope = option.value"
      >
        {{ option.label }}
      </button>
    </div>

    <SelectionBar
      v-if="scope === 'history' && historySelectedCount > 0"
      :count="historySelectedCount"
      unit="条"
      :all-selected="historyAllSelected"
      @toggle-all="toggleHistorySelectAll"
      @clear="exitSelectMode"
    >
      <NButton
        size="tiny"
        :loading="historyBatchBusy"
        :disabled="historyBatchBusy"
        @click="batchHistoryFavorite(!historySelectedFavorite)"
      >
        {{ historySelectedFavorite ? '取消收藏' : '收藏' }}
      </NButton>
      <NButton
        size="tiny"
        type="error"
        ghost
        :disabled="historyBatchBusy"
        @click="openBatchHistoryRemove"
      >
        删除记录
      </NButton>
    </SelectionBar>

    <div v-if="scope === 'history'" ref="contentRef" class="content history-view">
      <div class="history-head">
        <span>最近切换的壁纸，最多保留 100 条</span>
        <NButton
          v-if="historyEntries.length > 0 && userId"
          size="tiny"
          quaternary
          @click="clearHistory"
        >
          清空历史
        </NButton>
      </div>
      <CatEmpty
        v-if="historyEntries.length === 0"
        text="还没有切换记录"
        hint="应用过的壁纸会按时间出现在这里"
      />
      <div
        v-else
        class="history-list"
        data-long-press-always
        :data-long-press-select="
          historySelecting && historySelected.size > 0 ? '' : undefined
        "
      >
        <article
          v-for="entry in historyEntries"
          :key="`${entry.wallpaper.id}-${entry.appliedAt}`"
          class="history-row"
          :class="{
            applied: appliedId === entry.wallpaper.id,
            selected: historySelected.has(historyKey(entry)),
            selecting: historySelecting,
          }"
          v-long-press="() => onHistoryLongPress(entry)"
          @click="onHistoryEntryClick(entry, $event)"
        >
          <SelectionCheck
            v-if="historySelecting"
            :checked="historySelected.has(historyKey(entry))"
            :label="`选择记录 ${entry.wallpaper.title}`"
            @pick="onHistoryPick(entry, $event)"
          />
          <span class="history-thumb" title="预览壁纸">
            <img
              v-if="!failedHistory.has(historyKey(entry))"
              :src="historyThumbSrc(entry)"
              alt=""
              @error="onHistoryImageError($event, entry)"
            />
            <IconImage v-else />
            <span class="history-thumb-overlay"><IconEye /></span>
          </span>
          <div class="history-main" title="预览壁纸">
            <strong :title="entry.wallpaper.title">{{ entry.wallpaper.title }}</strong>
            <span>
              {{ entry.wallpaper.type === 'desktop' ? '桌面' : '手机' }} ·
              {{ historyTime(entry.appliedAt) }}
            </span>
          </div>
          <span v-if="appliedId === entry.wallpaper.id" class="history-current">当前</span>
          <NButton
            size="tiny"
            :loading="applyingId === entry.wallpaper.id"
            :disabled="Boolean(applyingId)"
            @click.stop="apply(entry.wallpaper)"
          >
            使用
          </NButton>
          <NButton
            quaternary
            size="tiny"
            class="history-fav h-icon-btn"
            :class="{ fav: entry.wallpaper.favorite }"
            :title="entry.wallpaper.favorite ? '取消收藏' : '收藏'"
            :aria-label="entry.wallpaper.favorite ? '取消收藏' : '收藏'"
            :loading="historyFavoriteBusy.has(historyKey(entry))"
            @click.stop="toggleHistoryFavorite(entry)"
          >
            <template #icon><IconStar /></template>
          </NButton>
          <NButton
            quaternary
            size="tiny"
            class="history-delete h-icon-btn"
            title="删除历史记录"
            aria-label="删除历史记录"
            @click.stop="openHistoryRemove(entry)"
          >
            <template #icon><IconTrash2 /></template>
          </NButton>
        </article>
      </div>
    </div>

    <SelectionBar
      v-if="scope !== 'history' && selectedCount > 0"
      :count="selectedCount"
      unit="张"
      :all-selected="allSelected"
      @toggle-all="toggleSelectAll"
      @clear="exitSelectMode"
    >
      <NButton
        size="tiny"
        :loading="batchFavoriteBusy"
        :disabled="batchFavoriteBusy"
        @click="batchFavorite(!allSelectedFavorite)"
      >
        {{ allSelectedFavorite ? '取消收藏' : '收藏' }}
      </NButton>
      <NDropdown
        v-if="canBatchVisibility"
        trigger="click"
        size="small"
        :options="batchVisibilityOptions"
        :disabled="batchBusy"
        @select="batchVisibility"
      >
        <NButton size="tiny" :disabled="batchBusy">可见性</NButton>
      </NDropdown>
      <NButton
        v-if="canBatchDelete"
        size="tiny"
        type="error"
        ghost
        :disabled="batchBusy"
        @click="batchDelete"
      >
        删除
      </NButton>
    </SelectionBar>

    <div v-if="scope !== 'history'" ref="contentHostRef" class="content">
      <ListSkeleton v-if="initialLoading" variant="grid" :count="8" />

      <VirtualList
        v-else
        ref="gridRef"
        class="wallpaper-grid"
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
              :class="{
                applied: appliedId === item.id,
                mobile: item.type === 'mobile',
                selected: selectedIds.has(item.id),
              }"
              v-long-press="() => onCardLongPress(item)"
              @click="onCardClick(item, $event)"
            >
              <SelectionCheck
                v-if="selecting"
                class="pick"
                :checked="selectedIds.has(item.id)"
                :label="`选择壁纸 ${item.title}`"
                @pick="onPick(item, $event)"
              />
              <img
                v-image-fallback="item.url"
                :src="item.thumbUrl || item.url"
                :alt="item.title"
                :class="{ loaded: loadedCovers[item.id] }"
                loading="lazy"
                decoding="async"
                @load="onCoverLoad(item.id)"
              />
              <span v-if="item.visibility === 'private'" class="visibility-badge">
                <IconLock />
                私密
              </span>
              <figcaption>
                <span class="title" :title="item.title">{{ item.title }}</span>
                <span class="meta">
                  {{ sizeText(item) }}
                  <template v-if="!isOwn(item)"> · {{ item.ownerName || '未知用户' }}</template>
                  <template v-if="item.favoriteCount > 0"> · ♥ {{ item.favoriteCount }}</template>
                </span>
              </figcaption>
              <div class="card-actions" @click.stop>
                <NButton
                  quaternary
                  size="tiny"
                  class="act h-icon-btn"
                  :class="{ 'is-active': appliedId === item.id }"
                  title="应用壁纸"
                  aria-label="应用壁纸"
                  :loading="applyingId === item.id"
                  :disabled="Boolean(applyingId)"
                  @click="apply(item)"
                >
                  <template #icon>
                    <IconCheck v-if="appliedId === item.id" />
                    <IconImage v-else />
                  </template>
                </NButton>
                <NDropdown
                  trigger="click"
                  size="small"
                  placement="bottom-end"
                  :options="wallpaperMenuOptions(item)"
                  @select="(key) => onWallpaperMenu(item, key)"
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
              <span v-if="appliedId === item.id" class="badge">当前壁纸</span>
            </figure>
          </div>
        </template>

        <template #empty>
          <div class="empty">
            <CatEmpty :text="emptyText" hint="猫还没找到喜欢的壁纸">
              <NButton
                v-if="scope === 'mine'"
                size="small"
                type="primary"
                @click="openUploadDialog"
              >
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
        <span v-if="trashCount > 0" class="foot-badge" :title="`回收站共 ${trashCount} 张壁纸`">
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

    <ImageViewer
      v-if="historyPreviewOpen"
      :images="historyPreviewImages"
      :start="historyPreviewStart"
      @close="historyPreviewOpen = false"
    />

    <input ref="fileInput" type="file" accept="image/*" multiple hidden @change="onFileChange" />

    <FormDialog
      :show="editOpen"
      title="编辑壁纸"
      width="sm"
      @mask-click="confirmWallpaperMask"
      @esc="closeWallpaperNow"
      @update:show="(value) => !value && closeWallpaperNow()"
    >
      <NForm label-placement="top" size="small">
        <FormField label="标题">
          <NInput v-model:value="editTitle" />
        </FormField>
        <FormField label="分类">
          <NSelect :virtual-scroll="false" v-model:value="editType" :options="typeOptions" />
        </FormField>
        <FormField label="可见性">
          <NSelect
            :virtual-scroll="false"
            v-model:value="editVisibility"
            :options="visibilityOptions"
          />
        </FormField>
      </NForm>
      <template #footer>
        <FormActions :loading="savingEdit" @cancel="closeWallpaperNow()" @submit="saveEdit" />
      </template>
    </FormDialog>

    <FormDialog
      v-model:show="historyRemoveOpen"
      title="删除历史记录"
      width="sm"
      mask-closable
      close-on-esc
    >
      <div class="history-remove">
        <p>确定删除「{{ historyRemoveTarget?.wallpaper.title }}」这条切换记录吗？</p>
        <div
          v-if="historyRemoveTarget && canDelete(historyRemoveTarget.wallpaper)"
          class="history-remove-option"
          @click="historyRemoveWallpaper = !historyRemoveWallpaper"
        >
          <NCheckbox v-model:checked="historyRemoveWallpaper" @click.stop />
          <span>同时删除壁纸（移入回收站）</span>
        </div>
      </div>
      <template #footer>
        <FormActions
          submit-text="删除"
          :loading="historyRemoving"
          @cancel="historyRemoveOpen = false"
          @submit="confirmHistoryRemove"
        />
      </template>
    </FormDialog>

    <FormDialog
      v-model:show="historyBatchRemoveOpen"
      title="删除历史记录"
      width="sm"
      mask-closable
      close-on-esc
    >
      <div class="history-remove">
        <p>确定删除选中的 {{ historySelectedCount }} 条切换记录吗？</p>
        <div
          v-if="canBatchHistoryRemoveWallpaper"
          class="history-remove-option"
          @click="historyBatchRemoveWallpaper = !historyBatchRemoveWallpaper"
        >
          <NCheckbox v-model:checked="historyBatchRemoveWallpaper" @click.stop />
          <span>同时删除这些壁纸（移入回收站）</span>
        </div>
      </div>
      <template #footer>
        <FormActions
          submit-text="删除"
          :loading="historyBatchRemoving"
          @cancel="historyBatchRemoveOpen = false"
          @submit="confirmBatchHistoryRemove"
        />
      </template>
    </FormDialog>

    <FormDialog
      :show="uploadDialog"
      title="上传壁纸"
      width="sm"
      mask-closable
      close-on-esc
      @update:show="(value) => !value && closeUploadDialog()"
    >
      <NForm label-placement="top" size="small" @submit.prevent="confirmUpload">
        <FormField label="分类">
          <div class="upload-type-picker">
            <button
              type="button"
              :class="{ active: uploadType === 'desktop' }"
              @click="uploadType = 'desktop'"
            >
              <span>桌面端</span>
            </button>
            <button
              type="button"
              :class="{ active: uploadType === 'mobile' }"
              @click="uploadType = 'mobile'"
            >
              <span>手机端</span>
            </button>
          </div>
        </FormField>
        <FormField label="可见性">
          <div class="upload-visibility-picker">
            <button
              type="button"
              :class="{ active: uploadVisibility === 'private' }"
              @click="uploadVisibility = 'private'"
            >
              <IconLock />
              <span>私密</span>
            </button>
            <button
              type="button"
              :class="{ active: uploadVisibility === 'public' }"
              @click="uploadVisibility = 'public'"
            >
              <IconGlobe />
              <span>公开</span>
            </button>
          </div>
        </FormField>
        <FormField label="图片文件">
          <div class="upload-file-field">
            <NButton size="small" @click="pickFiles">选择文件</NButton>
            <span
              class="upload-file-summary"
              :title="uploadFiles.map((file) => file.name).join('\n')"
            >
              {{ uploadFileSummary }}
            </span>
          </div>
        </FormField>
      </NForm>
      <template #footer>
        <FormActions
          cancel-text="取消"
          submit-text="开始上传"
          :disabled="uploadFiles.length === 0"
          @cancel="closeUploadDialog"
          @submit="confirmUpload"
        />
      </template>
    </FormDialog>

    <TrashDialog
      ref="trashDialogRef"
      v-model:show="trashOpen"
      title="壁纸回收站"
      :items="trashItems"
      :loading="trashLoading"
      :loading-more="trashLoadingMore"
      :has-more="trashHasMore"
      :total="trashTotal"
      :busy="trashBusy"
      unit="张"
      empty-text="回收站是空的"
      empty-hint="删除的壁纸会先来到这里"
      @load-more="loadMoreTrash"
      @restore="restoreTrash"
      @purge="purgeTrash"
      @empty="emptyTrash"
    />
  </div>
</template>

<style scoped>
.wallpapers-app {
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
  height: 3rem;
  padding: 0 0.75rem;
  border-bottom: 1px solid var(--h-border);
}

.tabs,
.scope-bar {
  display: flex;
  gap: 0.1875rem;
  padding: 0.1875rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.scope-bar {
  flex-shrink: 0;
  margin: 0.5rem 0.75rem 0;
}

.history-view {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  overflow-y: auto;
}

.history-head {
  display: flex;
  flex-shrink: 0;
  gap: 0.75rem;
  align-items: center;
  justify-content: space-between;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.history-list {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
}

.history-row {
  display: flex;
  gap: 0.625rem;
  align-items: center;
  padding: 0.375rem 0.5rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.history-row.applied {
  border-color: var(--h-primary);
  background: var(--h-primary-soft);
}

.history-row.selected {
  border-color: var(--h-primary);
  box-shadow: 0 0 0 1px var(--h-primary-border);
}

.history-row.selecting {
  cursor: pointer;
}

.history-row.selecting .history-thumb,
.history-row.selecting .history-main {
  cursor: pointer;
}

.history-thumb {
  position: relative;
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 4.5rem;
  height: 2.75rem;
  overflow: hidden;
  color: var(--h-text-dim);
  background: var(--h-surface);
  border-radius: 0.375rem;
  cursor: zoom-in;
}

.history-thumb img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.history-thumb-overlay {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  color: #fff;
  font-size: 0.875rem;
  background: rgba(3, 7, 14, 0.45);
  opacity: 0;
  transition: opacity 0.12s ease;
}

@media (hover: hover) {
  .history-thumb:hover .history-thumb-overlay {
    opacity: 1;
  }
}

@media (hover: none) {
  .history-thumb-overlay {
    opacity: 1;
    background: rgba(3, 7, 14, 0.3);
  }
}

.history-delete {
  flex-shrink: 0;
  color: var(--h-text-dim);
}

.history-delete:hover {
  color: var(--h-danger);
}

/* 历史记录的收藏按钮：已收藏显示填充星标 */
.history-fav {
  flex-shrink: 0;
  color: var(--h-text-dim);
}

.history-fav:hover {
  color: var(--h-warning);
}

.history-fav.fav {
  color: var(--h-warning);
}

.history-fav.fav svg {
  fill: currentColor;
}

.history-remove {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
}

.history-remove p {
  margin: 0;
  font-size: 0.8125rem;
  color: var(--h-text);
}

.history-remove-option {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
}

.history-main {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.1875rem;
  min-width: 0;
  cursor: zoom-in;
}

.history-main strong {
  overflow: hidden;
  font-size: 0.8125rem;
  color: var(--h-text-strong);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.history-main span {
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.history-current {
  flex-shrink: 0;
  padding: 0.0625rem 0.375rem;
  font-size: 0.625rem;
  color: var(--h-on-primary);
  background: var(--h-primary);
  border-radius: 999rem;
}

.tabs button,
.scope-tab {
  height: 1.5rem;
  padding: 0 0.625rem;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.tabs button.active,
.scope-tab.active {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
}

.actions {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  margin-left: auto;
}

.tool {
  display: flex;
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

@media (hover: hover) {
  .tool:hover {
    color: var(--h-text-strong);
    border-color: var(--h-border-strong);
    background: var(--h-hover);
  }
}

.upload-type-picker,
.upload-visibility-picker {
  display: flex;
  gap: 0.375rem;
}

.upload-type-picker button,
.upload-visibility-picker button {
  display: inline-flex;
  flex: 1;
  gap: 0.3125rem;
  align-items: center;
  justify-content: center;
  height: 1.75rem;
  padding: 0 0.625rem;
  font-family: inherit;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.upload-type-picker button:hover:not(:disabled):not(.active),
.upload-visibility-picker button:hover:not(:disabled):not(.active) {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.upload-type-picker button.active,
.upload-visibility-picker button.active {
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.upload-type-picker button:disabled,
.upload-visibility-picker button:disabled {
  cursor: wait;
  opacity: 0.7;
}

.upload-visibility-picker button svg {
  font-size: 0.875rem;
}

.upload-file-field {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  min-width: 0;
}

.upload-file-summary {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-overflow: ellipsis;
  white-space: nowrap;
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

.content:not(.history-view) > :not(.h-virtual-list) {
  width: auto;
  margin: 0.75rem;
}

.content :deep(.h-virtual-list__empty) {
  padding-right: 0.75rem;
  padding-left: 0.75rem;
}

/* 历史列表要能滚动：这里必须覆盖 .content 的 overflow: hidden */
.content.history-view {
  padding: 0.75rem;
  overflow-y: auto;
}

.wallpaper-grid {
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
  grid-template-columns: repeat(auto-fill, minmax(12rem, 1fr));
  gap: 0.75rem;
}

.card {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
  padding: 0.375rem;
  margin: 0;
  overflow: hidden;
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

.card.applied {
  border-color: var(--h-primary);
  box-shadow: 0 0 0 1px var(--h-primary-border);
}

.card img {
  width: 100%;
  aspect-ratio: 16 / 10;
  object-fit: cover;
  cursor: pointer;
  background: var(--h-surface-2);
  border-radius: 0.5rem;
  opacity: 0;
  transform: scale(1.025);
  transition:
    opacity 0.34s ease,
    transform 0.42s ease;
}

.card img.loaded {
  background: var(--h-surface);
  opacity: 1;
  transform: scale(1);
}

@media (prefers-reduced-motion: reduce) {
  .card img {
    transition: none;
  }
}

.card.mobile img {
  aspect-ratio: 9 / 16;
}

figcaption {
  display: flex;
  flex-direction: column;
  padding: 0 0.25rem 0.125rem;
}

.title {
  overflow: hidden;
  font-size: 0.75rem;
  color: var(--h-text);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.meta {
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.visibility-badge {
  position: absolute;
  bottom: 2.75rem;
  left: 0.625rem;
  display: flex;
  gap: 0.1875rem;
  align-items: center;
  padding: 0.0625rem 0.375rem;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 999rem;
}

.visibility-badge svg {
  width: 0.625rem;
  height: 0.625rem;
}

.card-actions {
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

.card:hover .card-actions {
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

.badge {
  position: absolute;
  right: 0.625rem;
  bottom: 2.75rem;
  padding: 0.0625rem 0.375rem;
  font-size: 0.5625rem;
  color: var(--h-on-primary);
  background: var(--h-primary);
  border-radius: 999rem;
}

@media (max-width: 720px) {
  .topbar {
    gap: 0.375rem;
  }

  .scope-bar {
    margin: 0.5rem 0.5rem 0;
    overflow-x: auto;
  }

  .grid {
    grid-template-columns: repeat(auto-fill, minmax(9rem, 1fr));
  }
}

.wallpapers-app.compact .upload-text {
  display: none;
}

.wallpapers-app.compact .upload-btn {
  justify-content: center;
  width: 2rem;
  padding: 0;
}

@media (hover: none) {
  .card-actions {
    opacity: 1;
  }
}
</style>
