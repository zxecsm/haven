<script setup lang="ts">
import { onKeyStroke, useElementSize, useStorage } from '@vueuse/core';
import IconCheck from '~icons/lucide/check';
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
import Pager from '@/components/Pager.vue';
import SelectionBar from '@/components/SelectionBar.vue';
import TopProgress from '@/components/TopProgress.vue';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';
import MultiSelectButton from '@/components/ui/MultiSelectButton.vue';
import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import TrashDialog from '@/components/ui/TrashDialog.vue';
import TrashIcon from '@/components/ui/TrashIcon.vue';
import type { TrashItem, TrashScrollPosition } from '@/components/ui/trash';
import { useAuthStore } from '@/stores/auth';
import { useRealtimeStore } from '@/stores/realtime';
import { useWallpaperStore, type WallpaperHistoryEntry } from '@/stores/wallpaper';
import type { Wallpaper, WallpaperVisibility } from '@/types/api';
import { dangerOption, dividerOption } from '@/utils/dropdown';
import { APP_COMPACT_WIDTH } from '@/utils/layout';
import { useUploadStore } from '@/uploads/queue';

type WallpaperType = 'desktop' | 'mobile';

const auth = useAuthStore();
const realtime = useRealtimeStore();
const message = useMessage();
const dialog = useSafeDialog();
const wallpaperStore = useWallpaperStore();
const uploads = useUploadStore();
let libraryReloadTimer: ReturnType<typeof setTimeout> | null = null;

const items = ref<Wallpaper[]>([]);
const type = useStorage<WallpaperType>('haven:wallpapers:type', 'desktop');
const scope = useStorage<WallpaperScope | 'history'>('haven:wallpapers:scope', 'mine');
const page = ref(1);
const pageSize = useStorage<number>('haven:wallpapers:pageSize', 60);
const total = ref(0);
const contentRef = ref<HTMLElement>();
const selectedIds = ref<Set<string>>(new Set());
const selectionAnchor = ref<string | null>(null);
const selecting = ref(false);
const trashOpen = ref(false);
const trashLoading = ref(false);
const trashItems = ref<TrashItem[]>([]);
const trashTotal = ref(0);
const trashHasMore = ref(false);
const trashLoadingMore = ref(false);
const trashDialogRef = ref<{
  capturePosition: () => TrashScrollPosition;
  restorePosition: (position: TrashScrollPosition) => Promise<void>;
} | null>(null);
const TRASH_PAGE_SIZE = 50;
let trashPages = 0;
let trashLoadSeq = 0;
const previewOpen = ref(false);
const previewStart = ref(0);
const loadedCovers = ref<Record<string, boolean>>({});
const uploadVisibility = useStorage<WallpaperVisibility>(
  'haven:wallpapers:uploadVisibility',
  'private',
);
const historyEntries = computed(() => {
  const id = auth.user?.id;
  return id ? wallpaperStore.recent(id) : [];
});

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

const historyFavoriteBusy = ref<Set<string>>(new Set());
/** 正在应用 / 随机应用中的壁纸 id，避免重复点击 */
const applyingId = ref('');
const batchFavoriteBusy = ref(false);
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
    }
    wallpaperStore.removeHistory(userId.value, entry);
    historyRemoveOpen.value = false;
    message.success(alsoRemove ? '已删除历史，壁纸移入回收站' : '已删除历史记录');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    historyRemoving.value = false;
  }
}
const loading = ref(false);
const uploadBusy = ref(false);
const fileInput = ref<HTMLInputElement>();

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

const BATCH_LIMIT = 200;
const initialLoading = computed(() => loading.value && items.value.length === 0);
const refreshing = computed(() => loading.value && items.value.length > 0);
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
    await wallpapersApi.update(item.id, { visibility });
    message.success(visibility === 'public' ? '已设为公开' : '已设为私密');
    await load();
  } catch (error) {
    message.error((error as Error).message);
  }
}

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
  if (next.size >= BATCH_LIMIT) {
    message.warning(`一次最多选择 ${BATCH_LIMIT} 张壁纸`);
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
  selectedIds.value = new Set(range.slice(0, BATCH_LIMIT));
  selectionAnchor.value = id;
  if (range.length > BATCH_LIMIT) {
    message.warning(`一次最多选择 ${BATCH_LIMIT} 张壁纸`);
  }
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

function toggleSelectAll(): void {
  if (allSelected.value) {
    clearSelection();
    return;
  }
  const ids = items.value.slice(0, BATCH_LIMIT).map((item) => item.id);
  selectedIds.value = new Set(ids);
  selectionAnchor.value = ids[0] ?? null;
  if (items.value.length > BATCH_LIMIT) {
    message.warning(`一次最多选择 ${BATCH_LIMIT} 张壁纸`);
  }
}

function openPreview(item: Wallpaper): void {
  previewStart.value = Math.max(
    0,
    items.value.findIndex((entry) => entry.id === item.id),
  );
  previewOpen.value = true;
}

async function scrollContentTop(): Promise<void> {
  await nextTick();
  contentRef.value?.scrollTo({ top: 0 });
}

async function load(): Promise<void> {
  if (scope.value === 'history') {
    loading.value = false;
    return;
  }
  if (scope.value === 'all' && !isSuperadmin.value) scope.value = 'mine';
  loading.value = true;
  try {
    const result = await wallpapersApi.list(scope.value, type.value, page.value, pageSize.value);
    items.value = result.items;
    total.value = result.total;
    if (result.items.length === 0 && result.total > 0 && page.value > 1) {
      const lastPage = Math.max(1, Math.ceil(result.total / result.pageSize));
      if (lastPage !== page.value) {
        page.value = lastPage;
        await load();
        return;
      }
    }
    clearSelection();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    loading.value = false;
  }
}

function changePage(next: number): void {
  if (next === page.value) return;
  page.value = next;
  void load().then(scrollContentTop);
}

function changePageSize(size: number): void {
  if (size === pageSize.value) return;
  pageSize.value = size;
  page.value = 1;
  void load().then(scrollContentTop);
}

function mapTrashItem(item: Wallpaper): TrashItem {
  return {
    id: item.id,
    title: item.title,
    subtitle: `${item.width}×${item.height} · ${sizeText(item)}`,
    thumbUrl: item.thumbUrl,
  };
}

/** 从第 1 页开始连续拉取，直到达到 target 条或没有更多 */
async function fetchTrashPages(
  target: number,
): Promise<{ rows: TrashItem[]; total: number; pages: number }> {
  const rows: TrashItem[] = [];
  let total = 0;
  let pages = 0;

  for (let page = 1; page <= 20; page += 1) {
    const result = await wallpapersApi.trash(page, TRASH_PAGE_SIZE);
    total = result.total;
    pages = page;
    for (const item of result.items) rows.push(mapTrashItem(item));
    if (rows.length >= target || result.items.length === 0 || rows.length >= total) break;
  }

  return { rows, total, pages };
}

async function loadTrash(): Promise<void> {
  const seq = ++trashLoadSeq;
  trashLoading.value = true;
  try {
    const result = await fetchTrashPages(TRASH_PAGE_SIZE);
    if (seq !== trashLoadSeq) return;
    trashItems.value = result.rows;
    trashTotal.value = result.total;
    trashPages = result.pages;
    trashHasMore.value = result.rows.length < result.total;
  } catch (error) {
    if (seq === trashLoadSeq) message.error((error as Error).message);
  } finally {
    if (seq === trashLoadSeq) trashLoading.value = false;
  }
}

async function loadMoreTrash(): Promise<void> {
  if (trashLoading.value || trashLoadingMore.value || !trashHasMore.value) return;

  const seq = trashLoadSeq;
  trashLoadingMore.value = true;
  try {
    const next = trashPages + 1;
    const result = await wallpapersApi.trash(next, TRASH_PAGE_SIZE);
    if (seq !== trashLoadSeq) return;

    trashPages = next;
    const known = new Set(trashItems.value.map((item) => item.id));
    trashItems.value = [
      ...trashItems.value,
      ...result.items.map(mapTrashItem).filter((item) => !known.has(item.id)),
    ];
    trashTotal.value = result.total;
    trashHasMore.value = trashItems.value.length < result.total;
  } catch (error) {
    if (seq === trashLoadSeq) message.error((error as Error).message);
  } finally {
    trashLoadingMore.value = false;
  }
}

/** 恢复/彻底删除后保持已加载深度和滚动位置 */
async function reloadTrashPreservingScroll(): Promise<void> {
  const position = trashDialogRef.value?.capturePosition() ?? null;
  const depth = Math.max(TRASH_PAGE_SIZE, trashItems.value.length);
  const seq = ++trashLoadSeq;

  trashLoadingMore.value = false;
  trashLoading.value = true;
  try {
    const result = await fetchTrashPages(depth);
    if (seq !== trashLoadSeq) return;
    trashItems.value = result.rows;
    trashTotal.value = result.total;
    trashPages = result.pages;
    trashHasMore.value = result.rows.length < result.total;
  } catch (error) {
    if (seq === trashLoadSeq) message.error((error as Error).message);
  } finally {
    if (seq === trashLoadSeq) trashLoading.value = false;
  }

  if (position) await trashDialogRef.value?.restorePosition(position);
}

function openTrash(): void {
  trashOpen.value = true;
  trashPages = 0;
  trashHasMore.value = false;
  void loadTrash();
}

async function restoreTrash(ids: string[]): Promise<void> {
  try {
    const result = await wallpapersApi.restore(ids);
    message.success(`已恢复 ${result.restored} 张壁纸`);
    await Promise.all([load(), reloadTrashPreservingScroll()]);
  } catch (error) {
    message.error((error as Error).message);
  }
}

async function purgeTrash(ids: string[]): Promise<void> {
  try {
    const result = await wallpapersApi.purge(ids);
    message.success(`已彻底删除 ${result.purged} 张壁纸`);
    await Promise.all([load(), reloadTrashPreservingScroll()]);
  } catch (error) {
    message.error((error as Error).message);
  }
}

async function emptyTrash(): Promise<void> {
  try {
    const result = await wallpapersApi.emptyTrash();
    message.success(`已清空回收站，共 ${result.purged} 张壁纸`);
    await Promise.all([load(), loadTrash()]);
  } catch (error) {
    message.error((error as Error).message);
  }
}

onMounted(load);
watch([scope, type], () => {
  page.value = 1;
  void load().then(scrollContentTop);
});
watch(
  () => realtime.lastEvent,
  (event) => {
    if (event?.topic === 'wallpapers' && (event.data as { type?: string })?.type === 'library') {
      // 批量导入可能连续触发多次 library，合并成一次列表刷新
      if (libraryReloadTimer) clearTimeout(libraryReloadTimer);
      libraryReloadTimer = setTimeout(() => {
        libraryReloadTimer = null;
        void load();
      }, 400);
    }
  },
);
onBeforeUnmount(() => {
  if (libraryReloadTimer) clearTimeout(libraryReloadTimer);
});
watch(isSuperadmin, (admin) => {
  if (!admin && scope.value === 'all') scope.value = 'mine';
});

async function upload(files: File[]): Promise<void> {
  if (!files.length) return;

  uploadBusy.value = true;
  try {
    const started = files.map((file) =>
      uploads.enqueue({
        target: 'wallpaper',
        file,
        meta: {
          type: type.value,
          title: file.name.replace(/\.[^.]+$/, ''),
          visibility: uploadVisibility.value,
        },
        onSuccess: () => {
          void load();
        },
      }),
    );

    const outcomes = await Promise.all(started.map((item) => item.done));
    let uploaded = 0;
    let duplicates = 0;
    const errors: string[] = [];

    for (const outcome of outcomes) {
      if (!outcome.ok) {
        if (outcome.error) errors.push(outcome.error.message);
        continue;
      }
      const result = outcome.result as Wallpaper & { duplicate?: boolean };
      if (result.duplicate) duplicates += 1;
      else uploaded += 1;
    }

    if (uploaded > 0 || duplicates > 0) {
      message.success(
        duplicates > 0
          ? `新增 ${uploaded} 张，${duplicates} 张已存在，已跳过`
          : `已上传 ${uploaded} 张壁纸`,
      );
    }
    if (errors.length > 0) message.error(errors.slice(0, 2).join('；'));
  } finally {
    uploadBusy.value = false;
    if (fileInput.value) fileInput.value.value = '';
  }
}

function onFileChange(event: Event): void {
  const input = event.target as HTMLInputElement;
  void upload(Array.from(input.files ?? []));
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
        await load();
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
    await load();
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
        await load();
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
  try {
    const result = await wallpapersApi.batchVisibility(ids, visibility);
    message.success(
      `已将 ${result.updated} 张壁纸设为${visibility === 'public' ? '公开' : '私密'}${
        result.skipped > 0 ? `，跳过 ${result.skipped} 张` : ''
      }`,
    );
    await load();
  } catch (error) {
    message.error((error as Error).message);
  }
}

async function batchFavorite(favorite: boolean): Promise<void> {
  const ids = [...selectedIds.value];
  if (ids.length === 0 || batchFavoriteBusy.value) return;

  batchFavoriteBusy.value = true;
  try {
    const result = await wallpapersApi.batchFavorite(ids, favorite);
    message.success(
      favorite
        ? result.copied > 0
          ? `已收藏 ${result.updated} 张，新增 ${result.copied} 张到壁纸库`
          : `已收藏 ${result.updated} 张`
        : `已取消收藏 ${result.updated} 张`,
    );
    await load();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    batchFavoriteBusy.value = false;
  }
}

function batchDelete(): void {
  const ids = [...selectedIds.value];
  if (ids.length === 0) return;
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
      try {
        const result = await wallpapersApi.batchRemove(ids);
        if (userId.value) {
          for (const id of ids) wallpaperStore.clearItem(userId.value, id);
        }
        message.success(`已删除 ${result.removed} 张壁纸`);
        await load();
      } catch (error) {
        message.error((error as Error).message);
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
    await wallpapersApi.update(item.id, {
      title,
      type: editType.value,
      visibility: editVisibility.value,
    });
    closeWallpaperNow();
    if (userId.value) await wallpaperStore.load(userId.value);
    await load();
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
        <MultiSelectButton :active="selecting" @toggle="toggleSelectMode" />
        <NButton
          class="h-icon-btn"
          :class="{ 'is-active': uploadVisibility === 'public' }"
          quaternary
          size="small"
          :type="uploadVisibility === 'public' ? 'primary' : 'default'"
          :title="uploadVisibility === 'public' ? '新上传壁纸：公开' : '新上传壁纸：私密'"
          aria-label="切换上传可见性"
          @click="uploadVisibility = uploadVisibility === 'public' ? 'private' : 'public'"
        >
          <template #icon>
            <IconGlobe v-if="uploadVisibility === 'public'" />
            <IconLock v-else />
          </template>
        </NButton>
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
          :loading="uploadBusy"
          @click="fileInput?.click()"
        >
          <template #icon><IconUpload /></template>
          <span v-if="!compact" class="upload-text">{{ uploadBusy ? '上传中…' : '上传壁纸' }}</span>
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

    <div v-if="scope === 'history'" ref="contentRef" class="content history-view">
      <div class="history-head">
        <span>最近切换的壁纸，最多保留 100 条</span>
        <NButton
          v-if="historyEntries.length > 0 && userId"
          size="tiny"
          quaternary
          @click="wallpaperStore.clearHistory(userId)"
        >
          清空历史
        </NButton>
      </div>
      <CatEmpty
        v-if="historyEntries.length === 0"
        text="还没有切换记录"
        hint="应用过的壁纸会按时间出现在这里"
      />
      <div v-else class="history-list">
        <article
          v-for="entry in historyEntries"
          :key="`${entry.wallpaper.id}-${entry.appliedAt}`"
          class="history-row"
          :class="{ applied: appliedId === entry.wallpaper.id }"
        >
          <span class="history-thumb">
            <img
              v-if="!failedHistory.has(historyKey(entry))"
              :src="historyThumbSrc(entry)"
              alt=""
              @error="onHistoryImageError($event, entry)"
            />
            <IconImage v-else />
          </span>
          <div class="history-main">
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
            @click="apply(entry.wallpaper)"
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
            @click="toggleHistoryFavorite(entry)"
          >
            <template #icon><IconStar /></template>
          </NButton>
          <NButton
            quaternary
            size="tiny"
            class="history-delete h-icon-btn"
            title="删除历史记录"
            aria-label="删除历史记录"
            @click="openHistoryRemove(entry)"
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
      class="batch-host"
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
        @select="batchVisibility"
      >
        <NButton size="tiny">可见性</NButton>
      </NDropdown>
      <NButton v-if="canBatchDelete" size="tiny" type="error" ghost @click="batchDelete">
        删除
      </NButton>
    </SelectionBar>

    <div v-if="scope !== 'history'" ref="contentRef" class="content">
      <ListSkeleton v-if="initialLoading" variant="grid" :count="8" />

      <div v-else-if="items.length === 0" class="empty">
        <CatEmpty :text="emptyText" hint="猫还没找到喜欢的壁纸">
          <NButton v-if="scope === 'mine'" size="small" type="primary" @click="fileInput?.click()">
            上传第一张
          </NButton>
        </CatEmpty>
      </div>

      <div v-else class="grid">
        <figure
          v-for="item in items"
          :key="item.id"
          class="card"
          :class="{
            applied: appliedId === item.id,
            mobile: item.type === 'mobile',
            selected: selectedIds.has(item.id),
          }"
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
              <NButton quaternary size="tiny" class="act h-icon-btn" title="更多" aria-label="更多">
                <template #icon><IconMoreHorizontal /></template>
              </NButton>
            </NDropdown>
          </div>
          <span v-if="appliedId === item.id" class="badge">当前壁纸</span>
        </figure>
      </div>

      <Pager
        v-if="!loading && total > 0"
        :page="page"
        :page-size="pageSize"
        :total="total"
        :sizes="[60, 120, 200]"
        unit="张"
        @update:page="changePage"
        @update:page-size="changePageSize"
      />
    </div>

    <footer class="status-foot">
      <button type="button" class="foot-btn" title="回收站" @click="openTrash">
        <TrashIcon />
        <span>回收站</span>
      </button>
    </footer>

    <ImageViewer
      v-if="previewOpen"
      :images="previewImages"
      :start="previewStart"
      @close="previewOpen = false"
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
        <label
          v-if="historyRemoveTarget && canDelete(historyRemoveTarget.wallpaper)"
          class="history-remove-option"
        >
          <NCheckbox v-model:checked="historyRemoveWallpaper" />
          <span>同时删除壁纸（移入回收站）</span>
        </label>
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

    <TrashDialog
      ref="trashDialogRef"
      v-model:show="trashOpen"
      title="壁纸回收站"
      virtual
      :items="trashItems"
      :loading="trashLoading"
      :loading-more="trashLoadingMore"
      :has-more="trashHasMore"
      :total="trashTotal"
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

.batch-host {
  margin: 0.5rem 0.75rem 0;
}

.history-view {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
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

.history-thumb {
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
}

.history-thumb img {
  width: 100%;
  height: 100%;
  object-fit: cover;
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

.tool,
.upload-visibility {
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
  .tool:hover,
  .upload-visibility:hover:not(.public) {
    color: var(--h-text-strong);
    border-color: var(--h-border-strong);
    background: var(--h-hover);
  }
}

.upload-visibility.public {
  color: var(--h-primary);
  border-color: var(--h-primary-border);
  background: var(--h-primary-soft);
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
  flex: 1;
  min-height: 0;
  padding: 0.75rem;
  overflow-y: auto;
}

.status-foot {
  display: flex;
  flex-shrink: 0;
  padding: 0.375rem 0.75rem;
  background: var(--h-surface);
  border-top: 1px solid var(--h-border);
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
  background: color-mix(in oklab, #000 42%, transparent);
  border: 1px solid color-mix(in oklab, #fff 55%, transparent);
  border-radius: 0.5rem;
  box-shadow: 0 2px 8px rgba(0, 0, 0, 0.35);
  backdrop-filter: blur(6px);
}

.pick:hover {
  background: color-mix(in oklab, #000 55%, transparent);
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
