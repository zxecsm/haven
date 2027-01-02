<script setup lang="ts">
import IconArrowLeft from '~icons/lucide/arrow-left';
import IconArrowRight from '~icons/lucide/arrow-right';
import IconArrowUp from '~icons/lucide/arrow-up';
import IconChevronRight from '~icons/lucide/chevron-right';
import IconClipboardPaste from '~icons/lucide/clipboard-paste';
import IconCloudDownload from '~icons/lucide/cloud-download';
import IconDownload from '~icons/lucide/download';
import IconEllipsis from '~icons/lucide/ellipsis';
import IconEye from '~icons/lucide/eye';
import IconEyeOff from '~icons/lucide/eye-off';
import IconFileArchive from '~icons/lucide/file-archive';
import IconFilePlus from '~icons/lucide/file-plus';
import IconFolder from '~icons/lucide/folder';
import IconFolderPlus from '~icons/lucide/folder-plus';
import IconLayoutGrid from '~icons/lucide/layout-grid';
import IconLink from '~icons/lucide/link';
import IconList from '~icons/lucide/list';
import IconPencil from '~icons/lucide/pencil';
import IconRefresh from '~icons/lucide/refresh-cw';
import IconSearch from '~icons/lucide/search';
import IconStar from '~icons/lucide/star';
import IconTrash2 from '~icons/lucide/trash-2';
import IconTriangleAlert from '~icons/lucide/triangle-alert';
import IconUpload from '~icons/lucide/upload';
import IconX from '~icons/lucide/x';
import {
  NButton,
  NCheckbox,
  NDropdown,
  NForm,
  NInput,
  NInputNumber,
  NVirtualList,
  useMessage,
  type DropdownOption,
} from 'naive-ui';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { useFileConflict } from '@/composables/useFileConflict';
import { useDirtyForm } from '@/composables/useDirtyForm';
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, toRefs, watch } from 'vue';
import { useElementSize, useStorage } from '@vueuse/core';

import { filesApi, type FileConflict } from '@/api/files';
import { musicApi } from '@/api/music';
import type { UploadConflict } from '@/api/uploads';
import BackToTop from '@/components/BackToTop.vue';
import HighlightText from '@/components/HighlightText.vue';
import CatEmpty from '@/components/CatEmpty.vue';
import { useVirtualScrollContainer } from '@/composables/useVirtualScrollContainer';
import ListSkeleton from '@/components/ListSkeleton.vue';
import SelectionBar from '@/components/SelectionBar.vue';
import SearchInput from '@/components/SearchInput.vue';
import ShareDialog from '@/components/ShareDialog.vue';
import TopProgress from '@/components/TopProgress.vue';
import VirtualList from '@/components/VirtualList.vue';
import type { VirtualListAnchor } from '@/composables/useVirtualListController';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';
import MarqueeText from '@/components/ui/MarqueeText.vue';
import PermissionEditor from '@/components/ui/PermissionEditor.vue';
import { isTouchPointer } from '@/composables/useTouchDrag';
import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import Select from '@/components/ui/Select.vue';
import { useAuthStore } from '@/stores/auth';
import { useRealtimeStore, type RealtimeEvent } from '@/stores/realtime';
import { useSettingsStore } from '@/stores/settings';
import { useTaskStore } from '@/stores/tasks';
import type {
  DirSizeResult,
  FileEntry,
  MusicPlaylist,
  SearchSnapshotInfo,
  TaskStatus,
  TaskView,
} from '@/types/api';
import { writeClipboardText } from '@/utils/clipboard';
import { dangerOption, dividerOption } from '@/utils/dropdown';
import { BASE_FONT_SIZE } from '@/utils/rem';
import { formatFullTime, formatRelativeTime } from '@/utils/relativeTime';
import { useUploadStore } from '@/uploads/queue';
import FileConflictDialog from './FileConflictDialog.vue';
import { fileIcon, formatDate, formatSize } from './icons';
import {
  activeFileDrag,
  clearFileDrag,
  isFileDragEvent,
  readFileDrag,
  startFileDrag,
} from './fileDrag';
import {
  baseNameOfPath,
  joinFilePath,
  normalizeCopyPaths,
  normalizeFilePath,
  normalizeMovePaths,
  normalizeSelectionPaths,
  parentDirOf,
  pendingMoveFor,
  pendingMoveVersion,
  rememberPendingMove,
  targetContainsSource,
  type FileMoveRequest,
} from './fileMove';
import { dirSnapshots, type DirSnapshot } from './listCache';
import { getTabSearchSession, resetTabSearchSession, type FileSortKey } from './searchSession';
import { recallDirScroll, rememberDirScroll } from './tabMemory';

const IMAGE_EXT = new Set(['png', 'jpg', 'jpeg', 'gif', 'webp', 'avif', 'bmp', 'ico', 'svg']);

function isImage(entry: FileEntry): boolean {
  return entry.kind === 'file' && (entry.mime.startsWith('image/') || IMAGE_EXT.has(entry.ext));
}

function linkTypeName(entry: FileEntry): string {
  if (entry.linkExternal) return '未知';
  if (entry.linkTargetType === 'dir') return '文件夹';
  if (entry.linkTargetType === 'file') return '文件';
  return '未知';
}

function typeLabel(entry: FileEntry): string {
  if (entry.isSymlink) {
    return `符号链接${entry.linkExternal ? '（外部/失效）' : ''}`;
  }
  if (entry.kind === 'dir') return '文件夹';
  return entry.hardLink ? '文件（硬链接）' : '文件';
}

const props = defineProps<{
  /** 所属标签页，切走再切回来时用它找回浏览位置 */
  tabId: string;
  path: string;
  clipboard: { mode: 'copy' | 'cut'; paths: string[] } | null;
  /** 正在打开的文件路径，用于在对应行显示加载状态 */
  openingPath?: string;
  canGoBack?: boolean;
  canGoForward?: boolean;
  /** 只有前进/后退时才递增，用于决定是否恢复目录滚动位置 */
  scrollRestoreToken?: number;
  /** 收藏列表变化时递增，用于同步列表里的收藏星标 */
  favoritesToken?: number;
}>();

/** 小于 100KB 的图片直接显示原图，不值得再生成缩略图 */
const THUMB_MIN_BYTES = 100 * 1024;

const inThumbnailDir = computed(
  () =>
    props.path === '/.haven/cache/thumbnails' ||
    props.path.startsWith('/.haven/cache/thumbnails/'),
);

const isConfigDir = computed(
  () => props.path === '/.haven' || props.path.startsWith('/.haven/'),
);

function imagePreviewUrl(entry: FileEntry): string {
  // 浏览缩略图目录本身时也用原图，避免“缩略图的缩略图”
  if (inThumbnailDir.value || entry.size < THUMB_MIN_BYTES) {
    return filesApi.rawUrl(entry.path);
  }
  return filesApi.thumbUrl(entry.path, entry.mtime);
}

const emit = defineEmits<{
  'open-dir': [path: string];
  'open-file': [entry: FileEntry];
  'open-in-new-tab': [entry: FileEntry];
  'set-clipboard': [value: { mode: 'copy' | 'cut'; paths: string[] } | null];
  trashed: [paths: string[]];
  'move-to': [request: FileMoveRequest];
  'refresh-tree': [];
  'favorite-changed': [];
  back: [];
  forward: [];
  up: [];
}>();

function isOpening(entry: FileEntry): boolean {
  return Boolean(props.openingPath) && props.openingPath === entry.path;
}

const message = useMessage();
const dialog = useSafeDialog();
const settings = useSettingsStore();

const entries = ref<FileEntry[]>([]);
const totalEntries = ref(0);
/** 服务端按当前过滤条件（隐藏文件）统计的文件夹 / 文件数，用于分页时展示完整计数 */
const serverCounts = ref<{ dirs: number; files: number }>({ dirs: 0, files: 0 });
const loading = ref(false);
/** 手动刷新当前目录（silent 加载不会动 loading，单独用一个状态给按钮转圈） */
const refreshBusy = ref(false);
const favoriteBusy = ref(false);
const favoritePaths = ref<Set<string>>(new Set());

function isFavorite(path: string): boolean {
  return favoritePaths.value.has(path);
}

async function loadFavoritePaths(): Promise<void> {
  try {
    const items = await filesApi.favorites();
    favoritePaths.value = new Set(items.map((item) => item.path));
  } catch {
    // 收藏状态加载失败不影响文件浏览
  }
}
const error = ref('');
const selected = ref<string[]>([]);
/** 选中路径的 Set，避免全选上万项时每行 includes 扫描整个数组 */
const selectedSet = computed(() => new Set(selected.value));
const selectionAnchor = ref<string | null>(null);
const viewMode = useStorage<'list' | 'grid'>('haven:files:view', 'list');
/** 列表视图虚拟列表行高：与原来的 2.25rem 行高一致，按界面缩放取整 */
const listRowSize = computed(() => Math.round(2.25 * BASE_FONT_SIZE * settings.scale));
const contentTopInset = computed(() => Math.round(0.5 * BASE_FONT_SIZE * settings.scale));
const listRef = ref<InstanceType<typeof NVirtualList> | null>(null);
const listContainer = useVirtualScrollContainer(listRef);
const gridRef = ref<{
  capturePosition: () => VirtualListAnchor;
  restorePosition: (anchor: VirtualListAnchor) => Promise<boolean>;
  scrollToTop: () => void;
  getScrollContainer: () => HTMLElement | null | undefined;
} | null>(null);
const nextCursor = ref<string | null>(null);
const loadingMore = ref(false);
const listError = ref('');
const showHidden = useStorage('haven:files:hidden', false);

/** 搜索、搜索结果和排序都按标签保存在会话里，切走再切回来不会丢 */
const searchSession = getTabSearchSession(props.tabId);
if (searchSession.boundPath && searchSession.boundPath !== props.path) {
  resetTabSearchSession(searchSession);
}
searchSession.boundPath = props.path;

const {
  query,
  results: searchResults,
  searching,
  cancelled: searchCancelled,
  scanTaskId: searchScanTaskId,
  snapshotId: searchSnapshotId,
  total: searchTotal,
  loadedRows: searchLoadedRows,
  hasMore: searchHasMore,
  stale: searchStale,
  truncated: searchTruncated,
  builtAt: searchBuiltAt,
  root: searchRoot,
  searchScrollTop,
  sortKey,
  sortDir,
} = toRefs(searchSession);

/** 列表统一按状态变更时间（ctime）显示，缺失时退回修改时间 */
function entryTime(entry: FileEntry): number {
  return entry.ctime || entry.mtime;
}

function relativeTime(ms: number): string {
  // 列表时间列较窄，用紧凑写法（如「3 分钟前」）避免撑宽列或出现省略号
  return formatRelativeTime(ms, Date.now(), true);
}

const deepSearch = useStorage('haven:files:deep', true);

/** 搜索栏是否展开：默认收起，点工具栏的搜索按钮才显示 */
const searchOpen = ref(false);
const searchInputRef = ref<{ focus: () => void }>();

const fileInput = ref<HTMLInputElement>();
const folderInput = ref<HTMLInputElement>();
const contentRef = ref<HTMLElement>();
const renderedPath = ref('');
const rootRef = ref<HTMLElement>();
const { width: contentWidth } = useElementSize(contentRef);
/** 网格按 7.5rem 最小宽度分列，虚拟列表按行渲染 */
const GRID_INSET_X_REM = 0.75;
const SCROLLBAR_TRACK_REM = 0.5;
const gridGap = computed(() => Math.round(0.625 * BASE_FONT_SIZE * settings.scale));
const gridMinWidth = computed(() => Math.round(7.5 * BASE_FONT_SIZE * settings.scale));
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
  return Math.round((cell * 3) / 4 + 4.6 * BASE_FONT_SIZE * settings.scale + gridGap.value);
});
const gridResetKey = computed(
  () => `${gridColumns.value}:${Math.round(gridAvailableWidth.value / 40)}:${settings.scale}`,
);
const dragging = ref(false);
let dragDepth = 0;
const uploadConflict = useStorage<UploadConflict>('haven:files:uploadConflict', 'rename');
const uploadConflictOptions: Array<{ label: string; value: UploadConflict }> = [
  { label: '略过', value: 'skip' },
  { label: '重命名', value: 'rename' },
  { label: '覆盖', value: 'overwrite' },
];
const uploadMenuOpen = ref(false);
const auth = useAuthStore();
const uploads = useUploadStore();
const isAdmin = computed(() => auth.user?.role === 'superadmin');
const configDirBlocked = ref(false);

const dirSizes = reactive(new Map<string, DirSizeResult>());
const sizeLoading = reactive(new Set<string>());

const permOpen = ref(false);
const permMode = ref('644');
const permUid = ref(0);
const permGid = ref(0);
const permRecursive = ref(false);
const permTargets = ref<FileEntry[]>([]);

const {
  conflictOpen,
  conflictNames,
  conflictDangerousNames,
  askConflict,
  chooseConflict,
  onConflictShow,
} = useFileConflict();

const propsOpen = ref(false);
const propsEntry = ref<FileEntry | null>(null);
const propsSize = computed(() =>
  propsEntry.value ? dirSizes.get(propsEntry.value.path) : undefined,
);
const propsSizeLoading = computed(() =>
  propsEntry.value ? sizeLoading.has(propsEntry.value.path) : false,
);

const dialogMode = ref<'dir' | 'file' | 'rename' | null>(null);
const dialogName = ref('');
const renameTarget = ref<FileEntry | null>(null);

/* --------------------------- 后台任务 / 分享 / 离线 --------------------------- */

const tasks = useTaskStore();
const mountedAt = Date.now();
const handledTasks = new Set<string>();
/** 已经按"开始运行"处理过的删除任务（条目在改名隔离时就该从列表消失） */
const startedTasks = new Set<string>();
const sizeTaskPaths = new Map<string, string>();
const SEARCH_PAGE_SIZE = 100;

/** 任务详情只带结果路径，提交时先记下来源 / 目标目录，完成后直接改本地列表 */
interface PendingTaskMutation {
  /** 受影响的原路径（移动 / 回收站 / 删除 / 权限） */
  paths?: string[];
  /** 目标目录（移动 / 复制 / 压缩 / 离线下载） */
  to?: string;
  mode?: string;
  uid?: number;
  gid?: number;
  /** 权限 / 所属用户是否递归应用到子项（搜索视图里可能有子项） */
  recursive?: boolean;
}

const pendingTaskMutations = new Map<string, PendingTaskMutation>();

function isFinishedTask(status: TaskStatus): boolean {
  return (
    status === 'done' || status === 'error' || status === 'cancelled' || status === 'interrupted'
  );
}

async function submitTask(
  request: Promise<{ task: TaskView }>,
  mutation?: PendingTaskMutation,
): Promise<boolean> {
  try {
    const { task } = await request;
    if (mutation) pendingTaskMutations.set(task.id, mutation);
    if (task.type === 'move' && mutation?.paths && mutation.to) {
      rememberPendingMove(task.id, mutation.paths, mutation.to);
    }
    tasks.receive(task);
    return true;
  } catch (error) {
    message.error((error as Error).message);
    return false;
  }
}

/** 批量操作一次性提交完整列表，由后端任务内部拆分处理 */
async function submitPathBatches(
  paths: string[],
  request: (batch: string[]) => Promise<{ task: TaskView }>,
  mutation?: (batch: string[]) => PendingTaskMutation,
): Promise<{ ok: boolean; succeeded: string[] }> {
  if (paths.length === 0) return { ok: true, succeeded: [] };
  const ok = await submitTask(request(paths), mutation?.(paths));
  return ok ? { ok: true, succeeded: paths } : { ok: false, succeeded: [] };
}

async function handleFinishedTask(task: TaskView): Promise<void> {
  const mutation = pendingTaskMutations.get(task.id);
  if (isFinishedTask(task.status)) pendingTaskMutations.delete(task.id);

  if (task.type === 'size') {
    const path = sizeTaskPaths.get(task.id);
    if (path) {
      sizeTaskPaths.delete(task.id);
      sizeLoading.delete(path);
      if (task.status === 'done') {
        const detail = await tasks.loadDetail(task.id);
        const result = detail?.result as DirSizeResult | undefined;
        if (result) dirSizes.set(path, result);
      } else if (task.status === 'error') {
        message.error(task.error || '计算文件夹大小失败');
      }
    }
    return;
  }

  if (task.type === 'search-scan') {
    if (searchScanTaskId.value !== task.id) return;
    searchScanTaskId.value = null;

    const token = searchSession.scanToken;
    if (token !== searchSession.pageToken) return;

    if (task.status === 'done') {
      const detail = await tasks.loadDetail(task.id, true);
      if (token !== searchSession.pageToken) return;
      const result = detail?.result as
        { snapshotId?: string; total?: number; truncated?: boolean; builtAt?: number } | undefined;
      if (result?.snapshotId) {
        await loadFirstSearchPage(
          {
            id: result.snapshotId,
            builtAt: Number(result.builtAt ?? Date.now()),
            total: Number(result.total ?? 0),
            truncated: Boolean(result.truncated),
            stale: false,
          },
          query.value.trim(),
          token,
        );
      } else {
        searching.value = false;
      }
    } else if (task.status === 'error') {
      searching.value = false;
      searchResults.value = [];
      message.error(task.error || '搜索失败');
    } else if (task.status === 'cancelled') {
      searching.value = false;
      searchResults.value = [];
      searchCancelled.value = true;
    } else {
      searching.value = false;
    }
    return;
  }

  if (task.app !== 'files') return;
  if (!task.finishedAt || task.finishedAt < mountedAt) return;
  if (task.status !== 'done') {
    // 删除类任务的条目在"开始运行"时就已本地移除（后端先改名隔离），
    // 失败/取消时要以服务端为准回滚
    if (task.type === 'delete' || task.type === 'trash') {
      void reloadPreserving(true);
      emit('refresh-tree');
    } else if (task.type === 'move') {
      // 移动可能已部分成功，来源 / 目标目录都按服务端状态重新加载
      const move = pendingMoveFor(task.id);
      if (
        move &&
        (move.to === props.path || move.paths.some((path) => parentDirOf(path) === props.path))
      ) {
        void reloadPreserving(true);
        emit('refresh-tree');
      }
    }
    return;
  }

  // 删除/移入回收站会改变当前目录内容，选中项也不再有效
  if (task.type === 'trash' || task.type === 'delete') {
    selected.value = [];
    selectionAnchor.value = null;

    const paths = mutation?.paths ?? [];
    if (paths.length > 0) {
      removeEntriesLocally(paths);
    } else {
      // 没有提交上下文（例如任务来自其它页面）时只能兜底刷新当前目录
      void reloadPreserving();
    }
    emit('refresh-tree');
    return;
  }

  // 回收站操作不影响当前目录列表，只有恢复可能把条目放回某个目录
  if (task.type === 'trash-empty' || task.type === 'trash-purge') {
    return;
  }

  if (task.type === 'trash-restore') {
    const detail = task.hasResult ? await tasks.loadDetail(task.id) : null;
    const restored = (detail?.result as { restored?: string[] } | undefined)?.restored;
    if (restored?.length) await insertPathsLocally(restored);
    else void reloadPreserving(true);
    emit('refresh-tree');
    return;
  }

  if (task.type === 'mode' || task.type === 'chown') {
    const paths = mutation?.paths ?? [];
    const { mode, uid, gid, recursive } = mutation ?? {};
    if (paths.length > 0 && (mode || uid !== undefined)) {
      updateEntriesLocally(
        paths,
        (entry) => {
          const next: FileEntry = { ...entry };
          if (mode) {
            next.mode = mode;
            next.modeText = permissionText(mode);
          }
          if (uid !== undefined && gid !== undefined) {
            next.uid = uid;
            next.gid = gid;
          }
          return next;
        },
        recursive,
      );
    } else {
      void reloadPreserving(true);
    }
    // 目录树不展示权限 / 所属用户，无需刷新
    return;
  }

  if (task.type === 'copy' || task.type === 'move') {
    const move = task.type === 'move' ? pendingMoveFor(task.id) : undefined;
    if (task.type === 'move' && !move && !mutation) {
      // 来自其他终端的移动任务没有本端来源/目标上下文，直接按服务端状态刷新当前目录
      void reloadPreserving(true);
      emit('refresh-tree');
      return;
    }
    const detail = task.hasResult ? await tasks.loadDetail(task.id) : null;
    const result = detail?.result as { copied?: string[]; moved?: string[] } | undefined;
    const targets = (task.type === 'copy' ? result?.copied : result?.moved) ?? [];
    const movedFrom = move?.paths ?? mutation?.paths ?? [];
    const targetDir = move?.to ?? mutation?.to;
    if (task.type === 'move') removeEntriesLocally(movedFrom);
    if (targets.length) {
      await insertPathsLocally(targets);
    } else if (targetDir && targetDir === props.path) {
      // 结果里没有目标路径时，只刷新受影响的目标目录
      void reloadPreserving(true);
    }
    emit('refresh-tree');
    return;
  }

  if (task.type === 'zip' || task.type === 'unzip' || task.type === 'offline') {
    const detail = task.hasResult ? await tasks.loadDetail(task.id) : null;
    const created = (detail?.result as { path?: string } | undefined)?.path;
    if (created) await insertPathsLocally([created]);
    else if (!mutation?.to || mutation.to === props.path) void reloadPreserving(true);
    emit('refresh-tree');
  }
}

watch(
  () =>
    `${pendingMoveVersion.value}|${tasks.items.map((task) => `${task.id}:${task.status}`).join('|')}`,
  () => {
    for (const task of tasks.items) {
      // 删除会先把目录改名进隔离区：条目此刻已经从原位置消失，
      // 磁盘回收可能还要跑几分钟，列表不能一直挂着它
      if (
        task.status === 'running' &&
        (task.type === 'delete' || task.type === 'trash') &&
        !startedTasks.has(task.id)
      ) {
        startedTasks.add(task.id);
        removeEntriesLocally(pendingTaskMutations.get(task.id)?.paths ?? []);
      }

      if (!isFinishedTask(task.status) || handledTasks.has(task.id)) continue;
      // 大小任务的结果要按路径回填：完成推送若先于接口响应到达，这里还不知道路径，
      // 先跳过，等 loadDirSize 登记映射后再处理，否则会永远停在“计算中”
      if (task.type === 'size' && !sizeTaskPaths.has(task.id)) continue;
      handledTasks.add(task.id);
      void handleFinishedTask(task);
    }
  },
);

const zipOpen = ref(false);
const zipName = ref('');
const zipEntries = ref<FileEntry[]>([]);

const offlineOpen = ref(false);
const offlineUrl = ref('');
const offlineName = ref('');

const shareOpen = ref(false);
const sharePath = ref('');
const shareName = ref('');
const shareIsDir = ref(false);

const mediaOpen = ref(false);
const mediaKind = ref<'music' | 'wallpaper'>('music');
const mediaEntry = ref<FileEntry | null>(null);
const mediaRecursive = ref(true);
const mediaKeepOriginal = ref(true);
const mediaVisibility = ref<'private' | 'public'>('private');
const mediaWallpaperType = ref<'auto' | 'desktop' | 'mobile'>('auto');
const mediaPlaylistId = ref<string | null>(null);
const mediaPlaylists = ref<MusicPlaylist[]>([]);
const mediaBusy = ref(false);
const dialogBusy = ref(false);
const zipBusy = ref(false);

const dialogGuard = useDirtyForm(
  // 只把用户可编辑的名称当作表单内容；dialogMode 是弹窗开关状态，
  // 混进快照会让“关闭弹窗”本身看起来像一次修改。
  () => dialogName.value,
  () => {
    dialogMode.value = null;
  },
  '文件名已经修改，关闭后不会保留。',
);
const { closeNow: closeDialogNow, confirmMaskClose: confirmDialogMask } = dialogGuard;

const permGuard = useDirtyForm(
  () => [permMode.value, permUid.value, permGid.value, permRecursive.value],
  () => {
    permOpen.value = false;
  },
  '权限设置已经修改，关闭后不会保留。',
);
const { closeNow: closePermNow, confirmMaskClose: confirmPermMask } = permGuard;

const zipGuard = useDirtyForm(
  () => [zipName.value],
  () => {
    zipOpen.value = false;
  },
  '压缩包名称已经修改，关闭后不会保留。',
);
const { closeNow: closeZipNow, confirmMaskClose: confirmZipMask } = zipGuard;

const offlineGuard = useDirtyForm(
  () => [offlineUrl.value, offlineName.value],
  () => {
    offlineOpen.value = false;
  },
  '离线下载地址已经填写，关闭后不会保留。',
);
const { closeNow: closeOfflineNow, confirmMaskClose: confirmOfflineMask } = offlineGuard;

const mediaGuard = useDirtyForm(
  () => [
    mediaKind.value,
    mediaRecursive.value,
    mediaKeepOriginal.value,
    mediaVisibility.value,
    mediaWallpaperType.value,
    mediaPlaylistId.value,
  ],
  () => {
    mediaOpen.value = false;
  },
  '导入选项已经修改，关闭后不会保留。',
);
const { closeNow: closeMediaNow, confirmMaskClose: confirmMediaMask } = mediaGuard;

const mediaVisibilityOptions = [
  { label: '私密', value: 'private' },
  { label: '公开', value: 'public' },
];

const mediaWallpaperOptions = [
  { label: '自动识别', value: 'auto' },
  { label: '桌面', value: 'desktop' },
  { label: '手机', value: 'mobile' },
];

function selectedEntries(): FileEntry[] {
  return visibleEntries.value.filter((entry) => selectedSet.value.has(entry.path));
}

const selectionMoreOptions = computed<DropdownOption[]>(() => {
  const entries = selectedEntries();
  const single = entries.length === 1 ? entries[0] : null;
  const options: DropdownOption[] = [];
  const addDivider = (key: string) => {
    if (options.length > 0) options.push(dividerOption(key));
  };

  if (single) options.push({ key: 'rename', label: '重命名' });

  addDivider('divider-archive');
  options.push({ key: 'zip', label: '压缩' });
  if (single && single.name.toLowerCase().endsWith('.zip')) {
    options.push({ key: 'unzip', label: '解压' });
  }

  if (single) {
    addDivider('divider-share');
    options.push(
      { key: 'share', label: '分享' },
      { key: 'favorite', label: isFavorite(single.path) ? '取消收藏' : '收藏' },
    );
  }

  if (isAdmin.value) {
    addDivider('divider-permission');
    options.push({ key: 'permission', label: '权限 / 所属' });
  }

  return options;
});

function onSelectionMore(key: string | number): void {
  const entries = selectedEntries();
  const single = entries.length === 1 ? entries[0] : null;
  switch (String(key)) {
    case 'rename':
      renameSelected();
      break;
    case 'zip':
      openZipDialog(entries);
      break;
    case 'unzip':
      if (single) void unzipEntry(single);
      break;
    case 'share':
      if (single) openShareDialog(single);
      break;
    case 'favorite':
      if (single) void toggleFavorite(single.path);
      break;
    case 'permission':
      openPermission(entries);
      break;
    default:
      break;
  }
}

function entryMenuOptions(entry: FileEntry): DropdownOption[] {
  const options: DropdownOption[] = [
    { key: 'open', label: entry.kind === 'dir' ? '打开' : '打开 / 预览' },
    { key: 'open-new-tab', label: '在新标签页打开' },
    { key: 'rename', label: '重命名' },
    { key: 'copy', label: '复制' },
    { key: 'cut', label: '剪切' },
    { key: 'copy-path', label: '复制路径' },
  ];

  if (entry.kind === 'file') options.push({ key: 'download', label: '下载' });

  options.push(dividerOption('divider-archive'), { key: 'zip', label: '压缩' });
  if (entry.kind === 'file' && entry.name.toLowerCase().endsWith('.zip')) {
    options.push({ key: 'unzip', label: '解压' });
  }

  options.push(
    dividerOption('divider-share'),
    { key: 'share', label: '分享' },
    { key: 'favorite', label: isFavorite(entry.path) ? '取消收藏' : '收藏' },
  );
  if (entry.kind === 'dir') {
    options.push(
      { key: 'scan-music', label: '扫描音乐到音乐库' },
      { key: 'scan-wallpaper', label: '扫描图片到壁纸库' },
    );
  }

  if (isAdmin.value) {
    options.push(dividerOption('divider-permission'), {
      key: 'permission',
      label: '权限 / 所属',
    });
  }

  options.push(dividerOption('divider-delete'), dangerOption('删除', 'delete'));
  return options;
}

function onEntryMenu(entry: FileEntry, key: string | number): void {
  switch (String(key)) {
    case 'open':
      open(entry);
      break;
    case 'open-new-tab':
      emit('open-in-new-tab', entry);
      break;
    case 'rename':
      openDialog('rename', entry);
      break;
    case 'copy':
    case 'cut': {
      const paths = normalizeSelectionPaths([entry.path]);
      if (paths.length === 0) break;
      emit('set-clipboard', {
        mode: String(key) as 'copy' | 'cut',
        paths,
      });
      message.success(String(key) === 'copy' ? '已复制到剪贴板' : '已剪切到剪贴板');
      break;
    }
    case 'copy-path':
      void copyEntryPath(entry);
      break;
    case 'download':
      download(entry);
      break;
    case 'zip':
      openZipDialog([entry]);
      break;
    case 'unzip':
      void unzipEntry(entry);
      break;
    case 'share':
      openShareDialog(entry);
      break;
    case 'favorite':
      void toggleFavorite(entry.path);
      break;
    case 'permission':
      openPermission([entry]);
      break;
    case 'delete':
      confirmTrash([entry]);
      break;
    case 'scan-music':
      openMediaDialog(entry, 'music');
      break;
    case 'scan-wallpaper':
      openMediaDialog(entry, 'wallpaper');
      break;
    default:
      break;
  }
}

/** 把条目的完整路径写入系统剪贴板 */
async function copyEntryPath(entry: FileEntry): Promise<void> {
  try {
    await writeClipboardText(entry.path);
    message.success('路径已复制');
  } catch (error) {
    message.error((error as Error).message || '复制路径失败');
  }
}

const crumbs = computed(() => {
  const parts = props.path.split('/').filter(Boolean);
  const result = [{ name: '根目录', path: '/' }];
  let acc = '';
  for (const part of parts) {
    acc += `/${part}`;
    result.push({ name: part, path: acc });
  }
  return result;
});

const crumbsRef = ref<HTMLElement>();
const { width: crumbsWidth } = useElementSize(crumbsRef);
const HIDDEN_CRUMB = '__hidden_crumb__';

const crumbBudget = computed(() => {
  const width = crumbsWidth.value;
  if (width < 240) return 2;
  if (width < 380) return 3;
  if (width < 560) return 4;
  return 6;
});

const visibleCrumbs = computed(() => {
  const all = crumbs.value;
  const budget = Math.max(2, Math.min(all.length, crumbBudget.value));
  if (all.length <= budget) return all;
  return [all[0]!, { name: '…', path: HIDDEN_CRUMB }, ...all.slice(-(budget - 1))];
});

const hiddenCrumbs = computed(() => {
  const visible = new Set(visibleCrumbs.value.map((crumb) => crumb.path));
  return crumbs.value.filter((crumb) => !visible.has(crumb.path));
});

const hiddenCrumbOptions = computed(() =>
  hiddenCrumbs.value.map((crumb) => ({
    key: crumb.path,
    label: crumb.name,
  })),
);

/* --------------------------- 地址栏 / Tab 补全 --------------------------- */

interface PathSuggestion {
  name: string;
  path: string;
  kind: 'dir' | 'file';
}

const pathEditing = ref(false);
const pathDraft = ref('');
const suggestions = ref<PathSuggestion[]>([]);
const suggestionIndex = ref(0);
const pathInput = ref<HTMLInputElement>();
let completionTimer: ReturnType<typeof setTimeout> | null = null;

function startPathEdit(): void {
  pathDraft.value = props.path;
  pathEditing.value = true;
  suggestions.value = [];
  suggestionIndex.value = 0;
  void nextTick(() => {
    pathInput.value?.focus();
    pathInput.value?.select();
  });
}

function cancelPathEdit(): void {
  pathEditing.value = false;
  suggestions.value = [];
  if (completionTimer) clearTimeout(completionTimer);
}

async function refreshSuggestions(): Promise<void> {
  try {
    suggestions.value = await filesApi.complete(pathDraft.value || '/');
    suggestionIndex.value = 0;
  } catch {
    suggestions.value = [];
  }
}

function onPathInput(): void {
  if (completionTimer) clearTimeout(completionTimer);
  completionTimer = setTimeout(() => void refreshSuggestions(), 140);
}

async function pickSuggestion(item: PathSuggestion): Promise<void> {
  if (item.kind === 'dir') {
    pathDraft.value = `${item.path}/`;
    await refreshSuggestions();
    pathInput.value?.focus();
    return;
  }
  pathDraft.value = item.path;
  await goPath();
}

async function goPath(): Promise<void> {
  let value = pathDraft.value.trim();
  if (!value) return;
  if (!value.startsWith('/')) value = `/${value}`;
  value = value.replace(/\/+$/, '') || '/';

  try {
    const entry = await filesApi.stat(value);
    pathEditing.value = false;
    suggestions.value = [];
    if (entry.kind === 'dir') emit('open-dir', entry.path);
    else emit('open-file', entry);
  } catch (err) {
    message.error((err as Error).message);
  }
}

async function onPathKeydown(event: KeyboardEvent): Promise<void> {
  if (event.key === 'Escape') {
    event.preventDefault();
    cancelPathEdit();
    return;
  }

  if (event.key === 'Enter') {
    event.preventDefault();
    await goPath();
    return;
  }

  if (event.key !== 'Tab') return;
  event.preventDefault();

  if (suggestions.value.length === 0) await refreshSuggestions();
  if (suggestions.value.length === 0) return;

  const index = suggestionIndex.value % suggestions.value.length;
  const item = suggestions.value[index];
  if (!item) return;
  suggestionIndex.value = index + 1;

  if (item.kind === 'dir') {
    pathDraft.value = `${item.path}/`;
    await refreshSuggestions();
  } else {
    pathDraft.value = item.path;
  }
}

const visibleEntries = computed(() => {
  if (!query.value) return entries.value;
  // 搜索快照结果已经由服务端按关键词、隐藏文件和排序处理好，直接展示
  return searchResults.value;
});

const totalCount = computed(() => (query.value ? searchTotal.value : totalEntries.value));
const initialLoading = computed(() => loading.value && totalCount.value === 0);
const refreshing = computed(() => loading.value && totalCount.value > 0);

/** 已全部加载时直接按当前条目统计，保证本地增删改后计数立刻准确 */
const displayedCounts = computed(() => {
  if (!nextCursor.value && !loadingMore.value && entries.value.length >= totalEntries.value) {
    const dirs = entries.value.filter((entry) => entry.kind === 'dir').length;
    return { dirs, files: entries.value.length - dirs };
  }
  return serverCounts.value;
});

const statusText = computed(() => {
  if (query.value || totalEntries.value === 0) return '';
  const counts = displayedCounts.value;
  const base = `共 ${totalEntries.value} 项 · ${counts.dirs} 个文件夹 · ${counts.files} 个文件`;
  return nextCursor.value ? `${base} · 已加载 ${entries.value.length} 项` : base;
});
const gridRows = computed(() => {
  const columns = gridColumns.value;
  const rows: Array<{ key: string; entries: FileEntry[] }> = [];
  for (let index = 0; index < visibleEntries.value.length; index += columns) {
    const rowEntries = visibleEntries.value.slice(index, index + columns);
    rows.push({ key: rowEntries.map((entry) => entry.path).join('|'), entries: rowEntries });
  }
  return rows;
});
const allSelected = computed(
  () =>
    visibleEntries.value.length > 0 &&
    visibleEntries.value.every((entry) => selectedSet.value.has(entry.path)),
);

// 列表分页单次拉取条数；批量操作单次提交完整列表，由后端按 limits.bulk 校验
const pageSize = useStorage('haven:files:pageSize', 100);

function snapshotKey(path: string): string {
  return `${path}|${pageSize.value}|${showHidden.value ? 'h' : 'v'}`;
}

/** 列表视图滚动在 NVirtualList 内部，网格视图在 VirtualList 内部 */
function scrollElement(): HTMLElement | null {
  if (viewMode.value === 'list') {
    return listRef.value?.getScrollContainer() ?? contentRef.value ?? null;
  }
  return gridRef.value?.getScrollContainer() ?? contentRef.value ?? null;
}

function saveDirSnapshot(path: string, scrollTop?: number): void {
  if (!path) return;
  const key = snapshotKey(path);
  if (!dirSnapshots.has(key) && dirSnapshots.size >= 30) {
    const oldest = dirSnapshots.keys().next().value;
    if (oldest) dirSnapshots.delete(oldest);
  }
  const existing = dirSnapshots.get(key);
  const resolvedScroll =
    scrollTop !== undefined
      ? scrollTop
      : query.value
        ? (existing?.scrollTop ?? recallDirScroll(props.tabId, path) ?? 0)
        : (scrollElement()?.scrollTop ?? 0);
  dirSnapshots.set(key, {
    entries: entries.value,
    total: totalEntries.value,
    counts: { ...serverCounts.value },
    nextCursor: nextCursor.value,
    scrollTop: resolvedScroll,
  });
}

function hydrateDirSnapshot(path: string): DirSnapshot | null {
  if (query.value.trim()) return null;
  const snapshot = dirSnapshots.get(snapshotKey(path));
  if (!snapshot) return null;
  entries.value = snapshot.entries;
  totalEntries.value = snapshot.total;
  serverCounts.value = { ...snapshot.counts };
  nextCursor.value = snapshot.nextCursor;
  return snapshot;
}

function restoreScroll(top: number): void {
  const el = scrollElement();
  if (!el) return;
  const max = Math.max(0, el.scrollHeight - el.clientHeight);
  el.scrollTop = Math.min(Math.max(0, top), max);
}

/** 记住当前目录的滚动位置，切换标签页或前进/后退后用它还原 */
function captureScroll(path: string): number {
  const top = scrollElement()?.scrollTop ?? 0;
  if (path && !query.value) rememberDirScroll(props.tabId, path, top);
  return top;
}

/** 离开当前视图前保存滚动：搜索视图单独记，普通目录仍写入原来的滚动记忆 */
function saveCurrentViewScroll(path: string): void {
  if (!path) return;
  if (query.value) {
    searchScrollTop.value = scrollElement()?.scrollTop ?? 0;
    saveDirSnapshot(path);
    return;
  }
  saveDirSnapshot(path, captureScroll(path));
}

function toggleSort(key: FileSortKey): void {
  if (sortKey.value === key) {
    sortDir.value = sortDir.value === 1 ? -1 : 1;
    return;
  }
  sortKey.value = key;
  sortDir.value = 1;
}

watch([sortKey, sortDir, showHidden], () => {
  if (query.value) return;
  void load({ silent: true });
});

/** 目录列表滚到底部时继续拉取下一页 */
function onListScroll(event: Event): void {
  const el = event.target as HTMLElement | null;
  if (!el) return;
  maybeLoadMore(el);
}

function maybeLoadMore(el: HTMLElement): void {
  if (loading.value || loadingMore.value) return;
  if (el.scrollTop + el.clientHeight < el.scrollHeight - listRowSize.value * 3) return;
  if (query.value.trim()) {
    if (searchHasMore.value) void loadMoreSearch();
    return;
  }
  if (!nextCursor.value) return;
  void loadMoreEntries();
}

async function loadMoreEntries(): Promise<void> {
  const cursor = nextCursor.value;
  if (!cursor || loadingMore.value || loading.value) return;

  const seq = scrollLoadSeq;
  loadingMore.value = true;
  listError.value = '';
  try {
    const result = await filesApi.list(props.path, {
      pageSize: pageSize.value,
      cursor,
      sort: sortKey.value,
      dir: sortDir.value === 1 ? 'asc' : 'desc',
      showHidden: showHidden.value,
    });
    if (seq !== scrollLoadSeq) return;
    const known = new Set(entries.value.map((entry) => entry.path));
    entries.value = [...entries.value, ...result.entries.filter((entry) => !known.has(entry.path))];
    totalEntries.value = result.total;
    serverCounts.value = { ...result.counts };
    nextCursor.value = result.nextCursor;
    saveDirSnapshot(props.path, scrollElement()?.scrollTop ?? 0);
  } catch (err) {
    if (seq === scrollLoadSeq) listError.value = (err as Error).message;
  } finally {
    if (seq === scrollLoadSeq) loadingMore.value = false;
  }
}

let scrollLoadSeq = 0;

/* ------------------------- 本地增删改（不重载列表） ------------------------- */

function parentOf(path: string): string {
  const index = path.lastIndexOf('/');
  return index <= 0 ? '/' : path.slice(0, index);
}

/** 与 visibleEntries 的排序规则保持一致，插入后不用重新请求列表 */
function compareEntries(a: FileEntry, b: FileEntry): number {
  if (a.kind !== b.kind) {
    return (a.kind === 'dir' ? -1 : 1) * sortDir.value;
  }

  let result = 0;
  if (sortKey.value === 'name') result = a.name.localeCompare(b.name, 'zh-CN');
  if (sortKey.value === 'size') result = a.size - b.size;
  if (sortKey.value === 'ctime') result = a.ctime - b.ctime;
  if (sortKey.value === 'mtime') result = a.mtime - b.mtime;
  return result * sortDir.value;
}

/** 返回 true 表示新增了一行（用于同步 total） */
function insertInto(list: FileEntry[], entry: FileEntry): boolean {
  const index = list.findIndex((item) => item.path === entry.path);
  if (index >= 0) {
    list.splice(index, 1, entry);
    return false;
  }

  const at = list.findIndex((item) => compareEntries(item, entry) > 0);
  if (at < 0) list.push(entry);
  else list.splice(at, 0, entry);
  return true;
}

function permissionText(mode: string): string {
  const bits = [
    [0o400, 'r'],
    [0o200, 'w'],
    [0o100, 'x'],
    [0o040, 'r'],
    [0o020, 'w'],
    [0o010, 'x'],
    [0o004, 'r'],
    [0o002, 'w'],
    [0o001, 'x'],
  ] as const;
  const value = Number.parseInt(mode, 8);
  return bits.map(([bit, char]) => (value & bit ? char : '-')).join('');
}

/** 新增条目只改本地数组；搜索状态下同步插入匹配的结果 */
function addEntryLocally(entry: FileEntry): void {
  if (parentOf(entry.path) !== props.path) return;

  const needle = query.value.trim().toLowerCase();
  if (
    needle &&
    entry.name.toLowerCase().includes(needle) &&
    (showHidden.value || !entry.name.startsWith('.'))
  ) {
    if (insertInto(searchResults.value, entry)) {
      searchTotal.value += 1;
      searchStale.value = true;
    }
  }

  if (!showHidden.value && entry.name.startsWith('.')) return;
  if (insertInto(entries.value, entry)) {
    totalEntries.value += 1;
    const key = entry.kind === 'dir' ? 'dirs' : 'files';
    serverCounts.value = { ...serverCounts.value, [key]: serverCounts.value[key] + 1 };
  }
  saveDirSnapshot(props.path);
}

/** 任务结果只返回路径时，补一次单条 stat（不是列表重载）再插入 */
async function insertPathsLocally(paths: string[]): Promise<void> {
  const targets = paths.filter((path) => parentOf(path) === props.path);
  if (targets.length === 0) return;

  const resolved = await Promise.all(targets.map((path) => filesApi.stat(path).catch(() => null)));
  for (const entry of resolved) if (entry) addEntryLocally(entry);
}

function removeEntriesLocally(paths: string[]): void {
  const removed = new Set(paths);
  let removedFromEntries = 0;
  let removedFromSearch = 0;
  let removedDirs = 0;
  let removedFiles = 0;
  for (const list of [entries.value, searchResults.value]) {
    for (let index = list.length - 1; index >= 0; index -= 1) {
      const entry = list[index]!;
      if (!removed.has(entry.path)) continue;
      list.splice(index, 1);
      if (list === entries.value) {
        removedFromEntries += 1;
        if (entry.kind === 'dir') removedDirs += 1;
        else removedFiles += 1;
      } else removedFromSearch += 1;
    }
  }

  totalEntries.value = Math.max(0, totalEntries.value - removedFromEntries);
  serverCounts.value = {
    dirs: Math.max(0, serverCounts.value.dirs - removedDirs),
    files: Math.max(0, serverCounts.value.files - removedFiles),
  };
  if (query.value.trim()) {
    searchTotal.value = Math.max(0, searchTotal.value - removedFromSearch);
    if (removedFromSearch > 0) searchStale.value = true;
  }
  if (selected.value.some((path) => removed.has(path))) {
    selected.value = selected.value.filter((path) => !removed.has(path));
  }
  if (selectionAnchor.value && removed.has(selectionAnchor.value)) selectionAnchor.value = null;
  saveDirSnapshot(props.path);
}

function updateEntriesLocally(
  paths: string[],
  patch: (entry: FileEntry) => FileEntry,
  recursive = false,
): void {
  const targets = new Set(paths);
  const matches = (path: string): boolean =>
    targets.has(path) || (recursive && paths.some((target) => path.startsWith(`${target}/`)));
  for (const list of [entries.value, searchResults.value]) {
    for (let index = 0; index < list.length; index += 1) {
      const entry = list[index];
      if (entry && matches(entry.path)) list.splice(index, 1, patch(entry));
    }
  }
  if (propsEntry.value && matches(propsEntry.value.path)) {
    propsEntry.value = patch(propsEntry.value);
  }
  saveDirSnapshot(props.path);
}

/** 重载到当前已加载深度，并按滚动位置还原（手动刷新/本地数据不足时使用） */
async function reloadPreserving(keepSelection = false): Promise<void> {
  const top = scrollElement()?.scrollTop ?? 0;
  const anchor = viewMode.value === 'grid' ? (gridRef.value?.capturePosition() ?? null) : null;
  const depth = Math.max(pageSize.value, entries.value.length);
  const seq = ++scrollLoadSeq;

  listError.value = '';
  try {
    const collected: FileEntry[] = [];
    let cursor: string | null = null;
    let latestTotal = totalEntries.value;
    let latestCounts = { ...serverCounts.value };
    let latestCursor: string | null = null;

    for (let page = 0; page < 30; page += 1) {
      const result = await filesApi.list(props.path, {
        pageSize: pageSize.value,
        cursor: cursor ?? undefined,
        sort: sortKey.value,
        dir: sortDir.value === 1 ? 'asc' : 'desc',
        showHidden: showHidden.value,
      });
      if (seq !== scrollLoadSeq) return;
      latestTotal = result.total;
      latestCounts = { ...result.counts };
      collected.push(...result.entries);
      latestCursor = result.nextCursor;
      if (collected.length >= depth || !latestCursor) break;
      cursor = latestCursor;
    }

    entries.value = collected;
    totalEntries.value = latestTotal;
    serverCounts.value = latestCounts;
    nextCursor.value = latestCursor;
    if (!keepSelection) {
      selected.value = [];
      selectionAnchor.value = null;
    }
    saveDirSnapshot(props.path, query.value ? undefined : top);
    // 搜索结果是独立视图：CRUD 已按路径在本地更新，这里不再重跑搜索以免清空结果
    await nextTick();
    if (anchor && viewMode.value === 'grid') {
      await gridRef.value?.restorePosition(anchor);
    } else {
      restoreScroll(top);
    }
  } catch (err) {
    listError.value = (err as Error).message;
    message.error((err as Error).message);
  }
}

async function load(
  options: {
    silent?: boolean;
    keepScroll?: boolean;
    keepSelection?: boolean;
    scrollTop?: number;
    /** 恢复已保存的搜索时只更新底层目录，不重新触发搜索 */
    skipSearch?: boolean;
    /** 恢复搜索时滚动位置由搜索结果会话负责 */
    skipScrollRestore?: boolean;
  } = {},
): Promise<void> {
  const hydrated = options.silent ? null : hydrateDirSnapshot(props.path);
  const savedTop =
    options.scrollTop ??
    (options.keepScroll ? (scrollElement()?.scrollTop ?? 0) : (hydrated?.scrollTop ?? 0));
  if (!options.silent && !hydrated) loading.value = true;
  // 先用快照把列表渲染出来并恢复位置，避免等接口返回时先停在顶部
  if (hydrated && !options.skipScrollRestore) {
    void nextTick(() => restoreScroll(savedTop));
  }
  error.value = '';
  configDirBlocked.value = false;
  if (!options.keepSelection) {
    selected.value = [];
    selectionAnchor.value = null;
  }
  dirSizes.clear();
  const seq = ++scrollLoadSeq;
  try {
    const result = await filesApi.list(props.path, {
      pageSize: pageSize.value,
      sort: sortKey.value,
      dir: sortDir.value === 1 ? 'asc' : 'desc',
      showHidden: showHidden.value,
    });
    if (seq !== scrollLoadSeq) return;
    entries.value = result.entries;
    totalEntries.value = result.total;
    serverCounts.value = { ...result.counts };
    nextCursor.value = result.nextCursor;
    listError.value = '';
    saveDirSnapshot(props.path, savedTop);
    // 搜索状态下 entries 不是当前视图的数据源，需要重新跑一次搜索
    if (!options.skipSearch && query.value.trim()) void runSearch();
  } catch (err) {
    if (seq !== scrollLoadSeq) return;
    error.value = (err as Error).message;
    if ((err as { code?: string }).code === 'CONFIG_DIR_DISABLED') {
      configDirBlocked.value = true;
    }
    entries.value = [];
    totalEntries.value = 0;
    serverCounts.value = { dirs: 0, files: 0 };
    nextCursor.value = null;
  } finally {
    if (seq === scrollLoadSeq) {
      if (!options.silent) loading.value = false;
      if (!options.skipScrollRestore) {
        await nextTick();
        restoreScroll(savedTop);
      }
    }
  }
}

/** 工具栏刷新：保留当前列表和滚动位置，只在按钮上显示进行中 */
async function refresh(): Promise<void> {
  if (refreshBusy.value) return;

  refreshBusy.value = true;
  try {
    if (query.value.trim()) {
      await forceSearch();
      return;
    }
    await reloadPreserving(true);
  } finally {
    refreshBusy.value = false;
  }
}

watch(
  [() => props.path, () => props.scrollRestoreToken ?? 0],
  ([path], previous) => {
    const previousPath = previous?.[0];
    const previousToken = previous?.[1];
    const initialMount = previousPath === undefined;
    if (renderedPath.value) {
      saveCurrentViewScroll(renderedPath.value);
    }
    // 首次挂载（切回该标签页）同样还原位置；同一标签内换目录则回到顶部
    const restorePosition = initialMount || (props.scrollRestoreToken ?? 0) !== previousToken;
    const restoringSearch = initialMount && Boolean(query.value);
    renderedPath.value = path;
    searchSession.boundPath = path;
    cancelPathEdit();
    if (restoringSearch) {
      // 后台刷新底层目录，界面保持搜索会话，滚动由搜索会话恢复
      void load({
        silent: true,
        skipSearch: true,
        skipScrollRestore: true,
        scrollTop: recallDirScroll(props.tabId, path) ?? 0,
      });
      void nextTick(() => restoreScroll(searchScrollTop.value));
      return;
    }
    void load({ scrollTop: restorePosition ? (recallDirScroll(props.tabId, path) ?? 0) : 0 });
  },
  { immediate: true },
);

function toggleSelect(path: string): void {
  selected.value = selectedSet.value.has(path)
    ? selected.value.filter((item) => item !== path)
    : [...selected.value, path];
  selectionAnchor.value = path;
}

/** Shift 选择：从上次锚点到当前项之间的所有行（限于当前页） */
function selectRange(path: string): void {
  const list = visibleEntries.value.map((entry) => entry.path);
  const to = list.indexOf(path);
  if (to < 0) return;

  const anchor = selectionAnchor.value;
  const from = anchor ? list.indexOf(anchor) : -1;
  if (from < 0) {
    selected.value = [path];
    selectionAnchor.value = path;
    return;
  }

  const start = Math.min(from, to);
  const end = Math.max(from, to);
  selected.value = list.slice(start, end + 1);
}

function selectAllEntries(): void {
  const list = visibleEntries.value.map((entry) => entry.path);
  selected.value = list;
  selectionAnchor.value = list[0] ?? null;
}

function toggleSelectAll(): void {
  if (allSelected.value) {
    selected.value = [];
    selectionAnchor.value = null;
  } else {
    selectAllEntries();
  }
}

/**
 * 勾选热区由外层单元格处理：
 * - Shift 点击做区间选择；
 * - 其余点击切换当前项。
 * 这样即使点偏一点，也只会改变选中状态，不会误打开文件。
 */
function onCheckboxClick(path: string, event: MouseEvent): void {
  event.stopPropagation();
  if (event.shiftKey) {
    selectRange(path);
    return;
  }
  toggleSelect(path);
}

function onRowClick(entry: FileEntry, event: MouseEvent): void {
  if (event.shiftKey) {
    selectRange(entry.path);
    return;
  }
  // Ctrl/Cmd 点击：逐项切换选中，不改变区间锚点
  if (event.ctrlKey || event.metaKey) {
    toggleSelect(entry.path);
    return;
  }
  // 触摸端进入多选后，单击切换选中状态；桌面端仍保持单击打开
  if (selected.value.length > 0 && isTouchPointer()) {
    toggleSelect(entry.path);
    return;
  }
  open(entry);
}

/** 触摸端长按：仅在已进入多选且存在选中项时从锚点做区间选择 */
function onRowLongPress(entry: FileEntry): void {
  if (selected.value.length === 0 || !selectionAnchor.value) return;
  if (selectedSet.value.has(entry.path)) {
    selectionAnchor.value = entry.path;
    return;
  }
  selectRange(entry.path);
}

function isEditableTarget(target: EventTarget | null): boolean {
  const element = target as HTMLElement | null;
  if (!element) return false;
  const tag = element.tagName;
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || element.isContentEditable;
}

function onKeyboard(event: KeyboardEvent): void {
  if (isEditableTarget(event.target)) return;

  const root = rootRef.value;
  if (!root) return;
  const frame = root.closest('.window-frame');
  if (frame && !frame.classList.contains('is-active')) return;
  if (document.querySelector('.n-modal') || document.querySelector('.viewer')) return;

  const ctrl = event.ctrlKey || event.metaKey;
  const key = event.key.toLowerCase();

  if (ctrl && key === 'a') {
    event.preventDefault();
    selectAllEntries();
    return;
  }

  if (ctrl && key === 'c') {
    if (selected.value.length > 0) {
      event.preventDefault();
      copySelected('copy');
    }
    return;
  }

  if (ctrl && key === 'x') {
    if (selected.value.length > 0) {
      event.preventDefault();
      copySelected('cut');
    }
    return;
  }

  if (ctrl && key === 'v') {
    if (props.clipboard) {
      event.preventDefault();
      void paste();
    }
    return;
  }

  if (key === 'delete') {
    if (selected.value.length > 0) {
      event.preventDefault();
      trashSelected();
    }
    return;
  }

  if (key === 'escape' && selected.value.length > 0) {
    selected.value = [];
    selectionAnchor.value = null;
  }

  if (ctrl && key === 'f') {
    event.preventDefault();
    openSearch();
  }
}

/** 展开搜索栏并聚焦输入框；已展开时再次触发只聚焦 */
function openSearch(): void {
  searchOpen.value = true;
  void nextTick(() => searchInputRef.value?.focus());
}

/** 收起搜索栏：清空关键词并恢复完整目录列表 */
function collapseSearch(): void {
  closeSearch();
  searchOpen.value = false;
}

function toggleSearch(): void {
  if (searchOpen.value) collapseSearch();
  else openSearch();
}

function onSearchKeydown(event: KeyboardEvent): void {
  if (event.key === 'Escape') {
    event.preventDefault();
    collapseSearch();
  }
}

function onPaste(event: ClipboardEvent): void {
  if (props.clipboard) return;
  if (isEditableTarget(event.target)) return;

  const root = rootRef.value;
  if (!root) return;
  const frame = root.closest('.window-frame');
  if (frame && !frame.classList.contains('is-active')) return;
  if (document.querySelector('.n-modal') || document.querySelector('.viewer')) return;

  const files: File[] = [];
  for (const item of Array.from(event.clipboardData?.items ?? [])) {
    const file = item.getAsFile();
    if (file) files.push(file);
  }
  if (files.length === 0) return;

  event.preventDefault();
  void uploadPending(files.map((file) => ({ file, parts: [] })));
}

onMounted(() => {
  window.addEventListener('keydown', onKeyboard);
  window.addEventListener('paste', onPaste);
  document.addEventListener('visibilitychange', onVisibilityForSync);
  void loadFavoritePaths();
  if (query.value) {
    // 搜索结果已经随会话恢复，等虚拟列表挂载后再还原搜索滚动位置
    void nextTick(() => restoreScroll(searchScrollTop.value));
  }
  resumePendingSearch();
});

watch(
  () => props.favoritesToken,
  () => {
    void loadFavoritePaths();
  },
);

function open(entry: FileEntry): void {
  if (isOpening(entry)) return;
  if (entry.isSymlink && entry.linkExternal) {
    message.warning('该符号链接指向可访问目录之外或已失效，无法打开');
    return;
  }
  if (entry.kind === 'dir') emit('open-dir', entry.path);
  else emit('open-file', entry);
}

async function loadDirSize(entry: FileEntry): Promise<void> {
  if (entry.kind !== 'dir' || sizeLoading.has(entry.path)) return;
  sizeLoading.add(entry.path);
  try {
    const { task } = await filesApi.directorySizeTask(entry.path);
    // 先登记任务与路径的映射：完成推送有可能比这个响应更早到达
    sizeTaskPaths.set(task.id, entry.path);
    tasks.receive(task);
    const current = tasks.items.find((item) => item.id === task.id) ?? task;
    // 已经结束时（推送早于响应）不会再有状态变化，需要在这里补处理；
    // 若之前已被处理过，sizeLoading 已经清掉，避免重复处理
    if (isFinishedTask(current.status) && sizeLoading.has(entry.path)) {
      handledTasks.add(current.id);
      await handleFinishedTask(current);
    }
  } catch (error) {
    sizeLoading.delete(entry.path);
    message.error((error as Error).message);
  }
}

function openProperties(entry: FileEntry): void {
  propsEntry.value = entry;
  propsOpen.value = true;
}

async function calcPropsSize(): Promise<void> {
  if (propsEntry.value) await loadDirSize(propsEntry.value);
}

function editPropsPermission(): void {
  const entry = propsEntry.value;
  if (!entry) return;
  propsOpen.value = false;
  openPermission([entry]);
}

function openPermission(entries: FileEntry[] = selectedEntries()): void {
  if (!isAdmin.value) {
    message.warning('只有管理员可以修改权限和所属用户');
    return;
  }
  if (entries.length === 0) {
    message.warning('请先选择文件或文件夹');
    return;
  }

  permTargets.value = entries;
  permMode.value = entries[0]?.mode ?? '644';
  permUid.value = entries[0]?.uid ?? 0;
  permGid.value = entries[0]?.gid ?? 0;
  permRecursive.value = false;
  permOpen.value = true;
  permGuard.markClean();
}

async function applyMode(): Promise<void> {
  if (!/^[0-7]{3}$/.test(permMode.value)) {
    message.warning('权限必须是三位八进制数字，例如 644');
    return;
  }
  const paths = permTargets.value.map((entry) => entry.path);
  const mode = permMode.value;
  const recursive = permRecursive.value;
  closePermNow();
  await submitPathBatches(
    paths,
    (batch) => filesApi.setMode(batch, mode, recursive),
    (batch) => ({ paths: batch, mode, recursive }),
  );
}

async function applyOwner(): Promise<void> {
  if (!Number.isInteger(permUid.value) || !Number.isInteger(permGid.value)) {
    message.warning('UID 和 GID 必须是整数');
    return;
  }
  const paths = permTargets.value.map((entry) => entry.path);
  const uid = permUid.value;
  const gid = permGid.value;
  const recursive = permRecursive.value;
  closePermNow();
  await submitPathBatches(
    paths,
    (batch) => filesApi.setOwner(batch, uid, gid, recursive),
    (batch) => ({ paths: batch, uid, gid, recursive }),
  );
}

/* ------------------------------- 上传 ------------------------------- */

interface PendingUpload {
  file: File;
  /** 相对当前目录的子目录 */
  parts: string[];
}

function joinPosix(base: string, name: string): string {
  const parent = base === '/' ? '' : base.replace(/\/+$/, '');
  return `${parent}/${name}`;
}

function pickFiles(): void {
  fileInput.value?.click();
}

function pickFolder(): void {
  folderInput.value?.click();
}

function chooseUpload(kind: 'file' | 'folder'): void {
  uploadMenuOpen.value = false;
  if (kind === 'file') pickFiles();
  else pickFolder();
}

function chooseCreate(kind: 'dir' | 'file'): void {
  openDialog(kind);
}

function resetUploadInputs(): void {
  if (fileInput.value) fileInput.value.value = '';
  if (folderInput.value) folderInput.value.value = '';
}

async function ensureDirectories(base: string, dirs: string[][]): Promise<FileEntry[]> {
  const created = new Set<string>();
  for (const parts of dirs) {
    let current = base;
    for (const part of parts) {
      current = joinPosix(current, part);
      created.add(current);
    }
  }

  const createdEntries: FileEntry[] = [];
  const ordered = [...created].sort((a, b) => a.split('/').length - b.split('/').length);
  for (const dir of ordered) {
    const index = dir.lastIndexOf('/');
    const parent = index <= 0 ? '/' : dir.slice(0, index);
    const name = dir.slice(index + 1);
    try {
      createdEntries.push(await filesApi.createDir(parent, name));
    } catch (error) {
      // 目录已存在是正常情况（多个文件共用同一层目录）
      if ((error as { status?: number }).status !== 409) throw error;
    }
  }
  return createdEntries;
}

let uploadRefreshTimer: ReturnType<typeof setTimeout> | null = null;
/** 上传成功后拿到的是完整 FileEntry，攒一拍统一插到本地列表 */
const pendingUploadEntries = new Map<string, FileEntry>();

/** 秒传大文件在后台复制时，服务端先返回一个 pending 占位结果 */
function isPendingCopy(result: unknown): result is { pending: true; name: string; path: string } {
  return Boolean(result && (result as { pending?: unknown }).pending === true);
}

function isFileEntryResult(result: unknown): result is FileEntry {
  return Boolean(result && typeof (result as FileEntry).path === 'string');
}

/** 上传任务成功（包括从上传面板重试成功）后合并到当前目录，不重载列表 */
function scheduleUploadRefresh(entry?: FileEntry): void {
  if (entry) pendingUploadEntries.set(entry.path, entry);
  if (uploadRefreshTimer) clearTimeout(uploadRefreshTimer);
  uploadRefreshTimer = setTimeout(() => {
    uploadRefreshTimer = null;
    const created = [...pendingUploadEntries.values()];
    pendingUploadEntries.clear();
    if (created.length === 0) {
      // 拿不到上传结果时兜底刷新一次当前目录
      void reloadPreserving(true);
    } else {
      // 同名被跳过的文件本来就在服务端目录里，不能重复增加 total
      for (const item of created) if (!item.wasSkipped) addEntryLocally(item);
    }
    emit('refresh-tree');
  }, 500);
}

const realtime = useRealtimeStore();

interface FilesRealtimeData {
  type?: string;
  path?: string;
  name?: string;
  message?: string;
  entry?: unknown;
  paths?: string[];
  dirs?: string[];
  full?: boolean;
  truncated?: boolean;
}

let filesRefreshTimer: ReturnType<typeof setTimeout> | null = null;

function currentDirAffected(data: FilesRealtimeData): boolean {
  if (data.full || data.truncated) return true;
  const current = props.path;
  const dirs = data.dirs ?? [];
  if (dirs.includes(current)) return true;
  const paths = data.paths ?? [];
  return paths.some((path) => path === current || current.startsWith(`${path}/`));
}

function scheduleRemoteFileRefresh(): void {
  if (filesRefreshTimer) clearTimeout(filesRefreshTimer);
  filesRefreshTimer = setTimeout(() => {
    filesRefreshTimer = null;
    if (query.value.trim()) {
      void forceSearch();
    } else {
      void reloadPreserving(true);
    }
  }, 250);
}

function onRealtimeEvent(event: RealtimeEvent): void {
  if (event.topic !== 'files') return;
  const data = (event.data ?? {}) as FilesRealtimeData;

  if (data.type === 'files-changed') {
    if (currentDirAffected(data)) {
      scheduleRemoteFileRefresh();
    }
    return;
  }

  if (data.type === 'file-ready') {
    if (data.path === props.path) {
      if (isFileEntryResult(data.entry)) {
        scheduleUploadRefresh(data.entry);
      } else {
        scheduleRemoteFileRefresh();
      }
    }
  } else if (data.type === 'file-copy-failed') {
    const detail = data.message ? `：${data.message}` : '';
    message.error(`「${data.name ?? '文件'}」上传失败${detail}`);
  }
}

const unsubscribeRealtime = realtime.subscribe(onRealtimeEvent);

// 断线重连后可能漏收 files 事件，补一次当前目录刷新
watch(
  () => realtime.resyncSeq,
  () => {
    scheduleRemoteFileRefresh();
  },
);

function onVisibilityForSync(): void {
  if (document.visibilityState === 'visible') scheduleRemoteFileRefresh();
}

async function uploadPending(inputItems: PendingUpload[]): Promise<void> {
  if (inputItems.length === 0) return;

  let items = inputItems;
  let skipped = 0;
  // 略过同名文件和目录：顶层同名文件夹整组跳过，同名文件直接不传
  if (uploadConflict.value === 'skip') {
    const names = inputItems.map((item) => item.parts[0] ?? item.file.name);
    const existing = new Set(await filesApi.exists(props.path, names).catch(() => []));

    items = inputItems.filter((item) => {
      if (item.parts.length === 0) {
        if (existing.has(item.file.name)) {
          skipped += 1;
          return false;
        }
        return true;
      }

      const top = item.parts[0] as string;
      if (existing.has(top)) {
        skipped += 1;
        return false;
      }
      return true;
    });

    if (items.length === 0) {
      resetUploadInputs();
      message.info(`已跳过 ${skipped} 个同名文件和目录`);
      return;
    }
  }

  try {
    const createdDirs = await ensureDirectories(
      props.path,
      items.map((item) => item.parts),
    );
    for (const dir of createdDirs) addEntryLocally(dir);

    const targets = items.map((item) => {
      let dir = props.path;
      for (const part of item.parts) dir = joinPosix(dir, part);
      return { file: item.file, path: dir, name: item.file.name };
    });

    // 每个文件一个队列任务，进度、取消、重试都交给全局上传面板
    const started = targets.map((target) =>
      uploads.enqueue({
        target: 'file',
        file: target.file,
        meta: { path: target.path, name: target.name, conflict: uploadConflict.value },
        onSuccess: (result) => {
          // 大文件秒传在后台复制，复制完成后服务端会推 WS 通知再刷新
          if (!isPendingCopy(result)) {
            scheduleUploadRefresh(isFileEntryResult(result) ? result : undefined);
          }
        },
      }),
    );

    const outcomes = await Promise.all(started.map((item) => item.done));
    const uploaded = outcomes.filter((outcome) => outcome.ok).length;
    const serverSkipped = outcomes.filter(
      (outcome) => outcome.ok && (outcome.result as FileEntry | undefined)?.wasSkipped,
    ).length;
    const canceled = outcomes.filter((outcome) => outcome.canceled).length;
    const errors = outcomes
      .map((outcome) => outcome.error?.message)
      .filter((text): text is string => Boolean(text));

    const skippedTotal = skipped + serverSkipped;
    const uploadedNow = uploaded - serverSkipped;
    if (uploadedNow > 0 || skippedTotal > 0) {
      message.success(
        skippedTotal > 0
          ? `已上传 ${uploadedNow} 个文件，跳过 ${skippedTotal} 个同名项`
          : `已上传 ${uploadedNow} 个文件`,
      );
    }
    if (canceled > 0) message.info(`已取消 ${canceled} 个上传`);
    if (errors.length > 0) message.error(errors.slice(0, 3).join('；'));
  } catch (err) {
    message.error((err as Error).message);
  } finally {
    resetUploadInputs();
  }
}

function onFileChange(event: Event): void {
  const input = event.target as HTMLInputElement;
  void uploadPending(Array.from(input.files ?? []).map((file) => ({ file, parts: [] })));
}

function onFolderChange(event: Event): void {
  const input = event.target as HTMLInputElement;
  const items = Array.from(input.files ?? []).map((file) => {
    const relative = (file as File & { webkitRelativePath?: string }).webkitRelativePath ?? '';
    const segments = relative.split('/').filter(Boolean);
    segments.pop();
    return { file, parts: segments };
  });
  void uploadPending(items);
}

function entryToFile(entry: FileSystemFileEntry): Promise<File> {
  return new Promise((resolve, reject) => entry.file(resolve, reject));
}

function readAllEntries(reader: FileSystemDirectoryReader): Promise<FileSystemEntry[]> {
  return new Promise((resolve, reject) => {
    const all: FileSystemEntry[] = [];
    const read = (): void => {
      reader.readEntries((batch) => {
        if (batch.length === 0) {
          resolve(all);
          return;
        }
        all.push(...batch);
        read();
      }, reject);
    };
    read();
  });
}

async function collectEntry(
  entry: FileSystemEntry,
  parts: string[],
  out: PendingUpload[],
): Promise<void> {
  if (entry.isFile) {
    out.push({ file: await entryToFile(entry as FileSystemFileEntry), parts });
    return;
  }
  if (!entry.isDirectory) return;

  const dir = entry as FileSystemDirectoryEntry;
  const children = await readAllEntries(dir.createReader());
  for (const child of children) {
    await collectEntry(child, [...parts, entry.name], out);
  }
}

const dropTargetPath = ref<string | null>(null);

/** 拖拽行/卡片：如果拖的是选中项，就带上整个选区 */
function onEntryDragStart(entry: FileEntry, event: DragEvent): void {
  const rawPaths =
    selectedSet.value.has(entry.path) && selected.value.length > 0
      ? [...selected.value]
      : [entry.path];
  const paths = normalizeSelectionPaths(rawPaths);
  if (paths.length === 0) {
    event.preventDefault();
    return;
  }

  dropTargetPath.value = null;
  startFileDrag(event, paths);
}

function onEntryDragEnd(): void {
  clearFileDrag();
  dropTargetPath.value = null;
  dragDepth = 0;
  dragging.value = false;
}

/** 只有把文件拖到目录上才允许移动，且不能拖到自己、自己的子目录或当前父目录里 */
function canDropOn(entry: FileEntry): boolean {
  if (entry.kind !== 'dir') return false;
  return normalizeMovePaths(activeFileDrag.value?.paths ?? [], entry.path).length > 0;
}

function onDirDragOver(entry: FileEntry, event: DragEvent): void {
  if (!isFileDragEvent(event)) return;
  if (!canDropOn(entry)) {
    if (dropTargetPath.value === entry.path) dropTargetPath.value = null;
    return;
  }

  event.preventDefault();
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'move';
  dropTargetPath.value = entry.path;
}

function onDirDragLeave(entry: FileEntry, event: DragEvent): void {
  const related = event.relatedTarget as Node | null;
  const current = event.currentTarget as HTMLElement | null;
  if (current && related && current.contains(related)) return;
  if (dropTargetPath.value === entry.path) dropTargetPath.value = null;
}

function onDirDrop(entry: FileEntry, event: DragEvent): void {
  dropTargetPath.value = null;
  if (!isFileDragEvent(event)) return;

  const paths = normalizeMovePaths(readFileDrag(event), entry.path);
  if (paths.length === 0) return;

  event.preventDefault();
  event.stopPropagation();
  emit('move-to', { paths, targetPath: entry.path, targetName: entry.name });
}

function isExternalFileDrag(event: DragEvent): boolean {
  const transfer = event.dataTransfer;
  if (!transfer || isFileDragEvent(event)) return false;
  return transfer.types.includes('Files');
}

function onRootDragEnter(event: DragEvent): void {
  if (!isExternalFileDrag(event)) return;
  dragDepth += 1;
  dragging.value = true;
}

function onRootDragLeave(): void {
  if (dragDepth === 0) return;
  dragDepth = Math.max(0, dragDepth - 1);
  if (dragDepth === 0) dragging.value = false;
}

function onRootDragOver(event: DragEvent): void {
  // 内部拖拽移动不显示“松开上传”遮罩，只有真的拖文件/文件夹进来才显示
  if (isExternalFileDrag(event)) dragging.value = true;
}

function onDrop(event: DragEvent): void {
  dragDepth = 0;
  dragging.value = false;
  const transfer = event.dataTransfer;
  if (transfer && isFileDragEvent(event)) return;
  const entries: FileSystemEntry[] = [];

  for (const item of Array.from(transfer?.items ?? [])) {
    const entry = item.webkitGetAsEntry?.();
    if (entry) entries.push(entry);
  }

  if (entries.length > 0) {
    void (async () => {
      const items: PendingUpload[] = [];
      for (const entry of entries) await collectEntry(entry, [], items);
      await uploadPending(items);
    })();
    return;
  }

  const files = Array.from(transfer?.files ?? []);
  if (files.length) void uploadPending(files.map((file) => ({ file, parts: [] })));
}

/* ------------------------------- 新建 / 改名 ------------------------------- */

function openDialog(mode: 'dir' | 'file' | 'rename', entry?: FileEntry): void {
  dialogMode.value = mode;
  renameTarget.value = entry ?? null;
  dialogName.value = mode === 'rename' ? (entry?.name ?? '') : '';
  dialogGuard.markClean();
}

async function submitDialog(): Promise<void> {
  if (dialogBusy.value) return;
  const name = dialogName.value.trim();
  if (!name || !dialogMode.value) {
    message.warning('请输入名称');
    return;
  }

  dialogBusy.value = true;
  try {
    if (dialogMode.value === 'rename' && renameTarget.value) {
      const oldPath = renameTarget.value.path;
      const next = await filesApi.rename(oldPath, name);
      closeDialogNow();
      applyRename(oldPath, next);
      message.success(`已重命名为 ${next.name}`);
      emit('refresh-tree');
      return;
    }

    let created: FileEntry | null = null;
    if (dialogMode.value === 'dir') {
      created = await filesApi.createDir(props.path, name);
    } else if (dialogMode.value === 'file') {
      created = await filesApi.createFile(props.path, name);
    }

    closeDialogNow();
    if (created) addEntryLocally(created);
    emit('refresh-tree');
  } catch (err) {
    message.error((err as Error).message);
  } finally {
    dialogBusy.value = false;
  }
}

/** 重命名后直接替换列表里的那一行，不重新加载、不清空列表 */
function applyRename(oldPath: string, next: FileEntry): void {
  const top = scrollElement()?.scrollTop ?? 0;
  const replace = (list: FileEntry[]): void => {
    const index = list.findIndex((entry) => entry.path === oldPath);
    if (index >= 0) list[index] = next;
  };

  replace(entries.value);
  replace(searchResults.value);
  selected.value = selected.value.map((path) => (path === oldPath ? next.path : path));
  if (selectionAnchor.value === oldPath) selectionAnchor.value = next.path;
  if (renameTarget.value?.path === oldPath) renameTarget.value = next;

  void nextTick(() => {
    const el = scrollElement();
    if (el) el.scrollTop = top;
  });
}

function renameSelected(): void {
  const chosen = selectedEntries();
  if (chosen.length !== 1) {
    message.warning('请选择一个文件或文件夹');
    return;
  }
  openDialog('rename', chosen[0]);
}

/* ------------------------------- 剪贴板 ------------------------------- */

function copySelected(mode: 'copy' | 'cut'): void {
  if (selected.value.length === 0) return;
  const paths = normalizeSelectionPaths(selected.value);
  if (paths.length === 0) return;
  emit('set-clipboard', { mode, paths });
  message.success(mode === 'copy' ? '已复制到剪贴板' : '已剪切到剪贴板');
}

async function paste(): Promise<void> {
  const clip = props.clipboard;
  if (!clip) return;
  const targetDir = normalizeFilePath(props.path);
  if (!targetDir) return;
  const paths =
    clip.mode === 'copy'
      ? normalizeCopyPaths(clip.paths, targetDir)
      : normalizeMovePaths(clip.paths, targetDir);
  if (paths.length === 0) {
    message.warning(
      clip.mode === 'copy'
        ? '没有可粘贴的项目（不能复制到自身或其子目录）'
        : '没有可移动的项目（所选项目可能已在当前目录）',
    );
    return;
  }

  const confirmed = await new Promise<boolean>((resolve) => {
    let settled = false;
    const done = (value: boolean): void => {
      if (settled) return;
      settled = true;
      resolve(value);
    };

    dialog.warning({
      title: clip.mode === 'copy' ? '粘贴副本' : '粘贴移动',
      content: `将 ${paths.length} 项${
        clip.mode === 'copy' ? '复制' : '移动'
      }到「${targetDir}」？`,
      positiveText: '粘贴',
      negativeText: '取消',
      onPositiveClick: () => done(true),
      onNegativeClick: () => done(false),
      onClose: () => done(false),
      onMaskClick: () => done(false),
    });
  });
  if (!confirmed) return;

  const names = [...new Set(paths.map((path) => baseNameOfPath(path)))];
  let existing: Set<string>;
  try {
    existing = new Set(await filesApi.exists(targetDir, names));
  } catch (error) {
    // 冲突预检失败时不要静默按重命名提交，避免用户以为会覆盖
    message.error(`检查同名项失败：${(error as Error).message}`);
    return;
  }
  const conflicts = names.filter((name) => existing.has(name));
  const dangerousNames = conflicts.filter((name) => {
    const target = joinFilePath(targetDir, name);
    return paths.some(
      (path) => baseNameOfPath(path) === name && targetContainsSource(target, path),
    );
  });

  let conflict: FileConflict = 'rename';
  if (conflicts.length > 0) {
    const choice = await askConflict(conflicts, { dangerousNames });
    if (!choice) return;
    conflict = choice;
  }

  if (clip.mode === 'copy') {
    await submitPathBatches(
      paths,
      (batch) => filesApi.copy(batch, targetDir, conflict),
      () => ({ to: targetDir }),
    );
  } else {
    const result = await submitPathBatches(
      paths,
      (batch) => filesApi.move(batch, targetDir, conflict),
      (batch) => ({ paths: batch, to: targetDir }),
    );
    // 全部提交成功才清空剪贴板；部分成功时只保留尚未移动的路径，方便重试
    if (result.ok) {
      emit('set-clipboard', null);
    } else if (result.succeeded.length > 0) {
      const moved = new Set(result.succeeded);
      const remaining = paths.filter((path) => !moved.has(path));
      emit(
        'set-clipboard',
        remaining.length > 0
          ? { mode: 'cut', paths: remaining.map((path) => normalizeFilePath(path)) }
          : null,
      );
    }
  }
}

/* --------------------------- 压缩 / 解压 / 离线 --------------------------- */

function openZipDialog(entries: FileEntry[] = selectedEntries()): void {
  if (entries.length === 0) {
    message.warning('请先选择要压缩的文件或文件夹');
    return;
  }
  zipEntries.value = entries;
  zipName.value =
    entries.length === 1 ? `${entries[0]!.name.replace(/\.[^.]+$/, '')}.zip` : 'archive.zip';
  zipOpen.value = true;
  zipGuard.markClean();
}

async function createZip(): Promise<void> {
  if (zipBusy.value) return;
  if (!zipName.value.trim()) {
    message.warning('请输入压缩包名称');
    return;
  }
  const paths = normalizeSelectionPaths(zipEntries.value.map((entry) => entry.path));
  if (paths.length === 0) {
    message.warning('没有可压缩的项目');
    return;
  }
  zipBusy.value = true;
  const name = zipName.value.trim();
  closeZipNow();
  try {
    await submitTask(filesApi.zip(paths, props.path, name), { to: props.path });
  } finally {
    zipBusy.value = false;
  }
}

async function unzipEntry(entry: FileEntry): Promise<void> {
  if (entry.kind !== 'file' || !entry.name.toLowerCase().endsWith('.zip')) {
    message.warning('请选择 .zip 压缩包');
    return;
  }
  await submitTask(filesApi.unzip(entry.path));
}

function openOfflineDialog(): void {
  offlineUrl.value = '';
  offlineName.value = '';
  offlineOpen.value = true;
  offlineGuard.markClean();
}

async function startOffline(): Promise<void> {
  if (!offlineUrl.value.trim()) {
    message.warning('请输入下载地址');
    return;
  }
  closeOfflineNow();
  await submitTask(
    filesApi.offline(offlineUrl.value.trim(), props.path, offlineName.value.trim() || undefined),
    { to: props.path },
  );
}

/* ------------------------------- 分享 / 收藏 ------------------------------- */

async function toggleFavorite(path = props.path): Promise<void> {
  if (favoriteBusy.value) return;

  favoriteBusy.value = true;
  try {
    const result = await filesApi.toggleFavorite(path);
    const next = new Set(favoritePaths.value);
    if (result.favorited) next.add(path);
    else next.delete(path);
    favoritePaths.value = next;
    message.success(result.favorited ? '已收藏' : '已取消收藏');
    emit('favorite-changed');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    favoriteBusy.value = false;
  }
}

function openShareDialog(entry: FileEntry): void {
  sharePath.value = entry.path;
  shareName.value = entry.name;
  shareIsDir.value = entry.kind === 'dir';
  shareOpen.value = true;
}

const mediaPlaylistOptions = computed(() =>
  mediaPlaylists.value.map((playlist) => ({ label: playlist.name, value: playlist.id })),
);

async function openMediaDialog(entry: FileEntry, kind: 'music' | 'wallpaper'): Promise<void> {
  if (entry.kind !== 'dir') return;
  mediaKind.value = kind;
  mediaEntry.value = entry;
  mediaRecursive.value = true;
  mediaKeepOriginal.value = true;
  mediaVisibility.value = 'private';
  mediaWallpaperType.value = 'auto';
  mediaPlaylistId.value = null;
  mediaPlaylists.value = [];
  mediaOpen.value = true;
  mediaGuard.markClean();

  if (kind === 'music') {
    try {
      mediaPlaylists.value = await musicApi.playlists();
    } catch {
      // 歌单加载失败不影响扫描
    }
  }
}

async function submitMediaImport(): Promise<void> {
  const entry = mediaEntry.value;
  if (!entry) return;
  mediaBusy.value = true;
  try {
    const { task } = await filesApi.importMedia({
      path: entry.path,
      kind: mediaKind.value,
      recursive: mediaRecursive.value,
      visibility: mediaVisibility.value,
      wallpaperType: mediaWallpaperType.value,
      playlistId: mediaPlaylistId.value ?? undefined,
      keepOriginal: mediaKeepOriginal.value,
    });
    tasks.receive(task);
    closeMediaNow();
    message.success(`已开始扫描「${entry.name}」`);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    mediaBusy.value = false;
  }
}

/* ------------------------------- 下载 / 删除 ------------------------------- */

function download(entry: FileEntry): void {
  if (entry.kind !== 'file') {
    message.warning('暂不支持打包下载文件夹');
    return;
  }
  const link = document.createElement('a');
  link.href = filesApi.downloadUrl(entry.path);
  link.download = entry.name;
  link.click();
}

function downloadSelected(): void {
  const chosen = visibleEntries.value.filter((entry) => selectedSet.value.has(entry.path));
  if (chosen.length === 0) return;
  for (const entry of chosen) {
    if (entry.kind === 'file') download(entry);
  }
}

function confirmTrash(entriesToDelete: FileEntry[]): void {
  if (entriesToDelete.length === 0) return;

  const target = entriesToDelete[0];
  dialog.info({
    title: '删除项目',
    content:
      entriesToDelete.length === 1
        ? `要删除「${target?.name}」吗？可以移入回收站，也可以直接删除。`
        : `要删除选中的 ${entriesToDelete.length} 个项目吗？可以移入回收站，也可以直接删除。`,
    positiveText: '移入回收站',
    negativeText: '直接删除',
    positiveButtonProps: { type: 'primary' },
    negativeButtonProps: { type: 'error', ghost: true },
    onPositiveClick: () => startDelete(entriesToDelete, 'trash'),
    onNegativeClick: () => startDelete(entriesToDelete, 'delete'),
  });
}

async function startDelete(entriesToDelete: FileEntry[], mode: 'trash' | 'delete'): Promise<void> {
  const paths = entriesToDelete.map((entry) => entry.path);
  const succeeded: string[] = [];

  try {
    const { task } =
      mode === 'trash' ? await filesApi.trash(paths) : await filesApi.remove(paths);
    pendingTaskMutations.set(task.id, { paths });
    // WS 推送通常早于接口响应：任务已经在跑时这里补一次本地移除，
    // 别让一个已经改名进隔离区的文件夹继续挂在列表里
    if (task.status !== 'queued') {
      startedTasks.add(task.id);
      removeEntriesLocally(paths);
    }
    tasks.receive(task);
    succeeded.push(...paths);
    message.success(mode === 'trash' ? '已开始移入回收站' : '已开始删除');
  } catch (err) {
    message.error((err as Error).message);
  } finally {
    // 相关标签页先关掉，任务完成后按记录的路径从本地列表移除
    if (succeeded.length > 0) emit('trashed', succeeded);
  }
}

function trashSelected(): void {
  confirmTrash(visibleEntries.value.filter((entry) => selectedSet.value.has(entry.path)));
}

/* ------------------------------- 搜索 ------------------------------- */

function resetSearchState(): void {
  searchSnapshotId.value = null;
  searchTotal.value = 0;
  searchLoadedRows.value = 0;
  searchHasMore.value = false;
  searchStale.value = false;
  searchTruncated.value = false;
  searchBuiltAt.value = 0;
  searchRoot.value = '';
  searchResults.value = [];
  searchScrollTop.value = 0;
}

function stopSearch(cancelled = false): void {
  const current = searchScanTaskId.value;
  searchScanTaskId.value = null;
  searchSession.pageToken += 1;
  if (current) void tasks.cancel(current);
  searching.value = false;
  resetSearchState();
  searchCancelled.value = cancelled;
}

function closeSearch(): void {
  stopSearch(false);
  if (query.value) query.value = '';
}

// 输入变化只作废旧结果，不自动搜索；必须点“搜索”或按 Enter
watch([query, deepSearch], () => {
  stopSearch(false);
});

// 切换到其他目录时退出搜索，避免旧关键词留在搜索框并触发新目录搜索
watch(
  () => props.path,
  (path) => {
    searchSession.boundPath = path;
    collapseSearch();
  },
);

// 标签页恢复出上次的搜索关键词时自动展开搜索栏，让关键词和结果可见
watch(
  query,
  (value) => {
    if (value) searchOpen.value = true;
  },
  { immediate: true },
);

// 搜索结果的排序和隐藏文件由服务端处理，切换时重新拉第一页
watch([sortKey, sortDir, showHidden], () => {
  if (!query.value.trim() || !searchSnapshotId.value) return;
  void reloadSearchFirstPage();
});

async function loadFirstSearchPage(
  snapshot: SearchSnapshotInfo,
  q: string,
  token: number,
): Promise<void> {
  if (token !== searchSession.pageToken) return;
  if (!q) {
    searching.value = false;
    return;
  }

  try {
    const page = await filesApi.searchPage(snapshot.id, {
      q,
      offset: 0,
      limit: SEARCH_PAGE_SIZE,
      sort: sortKey.value,
      dir: sortDir.value === 1 ? 'asc' : 'desc',
      showHidden: showHidden.value,
    });
    if (token !== searchSession.pageToken) return;

    searchSnapshotId.value = snapshot.id;
    searchBuiltAt.value = snapshot.builtAt;
    searchStale.value = snapshot.stale;
    searchTruncated.value = snapshot.truncated;
    searchRoot.value = props.path;
    searchResults.value = page.items;
    searchTotal.value = page.total;
    searchLoadedRows.value = page.offset + Math.min(page.limit, page.total);
    searchHasMore.value = page.hasMore;
    searchStale.value = page.snapshot.stale;
    searchTruncated.value = page.snapshot.truncated;
    searchBuiltAt.value = page.snapshot.builtAt;
  } catch (err) {
    if (token !== searchSession.pageToken) return;
    if ([404, 410].includes((err as { status?: number }).status ?? 0)) {
      void runSearch();
      return;
    }
    searchResults.value = [];
    searchTotal.value = 0;
    searchLoadedRows.value = 0;
    searchHasMore.value = false;
    message.error((err as Error).message);
  } finally {
    if (token === searchSession.pageToken) searching.value = false;
  }
}

async function reloadSearchFirstPage(): Promise<void> {
  const snapshotId = searchSnapshotId.value;
  const q = query.value.trim();
  if (!snapshotId || !q) return;

  const token = ++searchSession.pageToken;
  try {
    const page = await filesApi.searchPage(snapshotId, {
      q,
      offset: 0,
      limit: SEARCH_PAGE_SIZE,
      sort: sortKey.value,
      dir: sortDir.value === 1 ? 'asc' : 'desc',
      showHidden: showHidden.value,
    });
    if (token !== searchSession.pageToken) return;

    searchResults.value = page.items;
    searchTotal.value = page.total;
    searchLoadedRows.value = page.offset + Math.min(page.limit, page.total);
    searchHasMore.value = page.hasMore;
    searchStale.value = page.snapshot.stale;
    searchTruncated.value = page.snapshot.truncated;
    searchBuiltAt.value = page.snapshot.builtAt;
  } catch (err) {
    if (token !== searchSession.pageToken) return;
    if ([404, 410].includes((err as { status?: number }).status ?? 0)) {
      void runSearch();
      return;
    }
    message.error((err as Error).message);
  }
}

async function loadMoreSearch(): Promise<void> {
  const snapshotId = searchSnapshotId.value;
  const q = query.value.trim();
  if (!snapshotId || !q || loadingMore.value || !searchHasMore.value) return;

  const token = searchSession.pageToken;
  loadingMore.value = true;
  try {
    const page = await filesApi.searchPage(snapshotId, {
      q,
      offset: searchLoadedRows.value,
      limit: SEARCH_PAGE_SIZE,
      sort: sortKey.value,
      dir: sortDir.value === 1 ? 'asc' : 'desc',
      showHidden: showHidden.value,
    });
    if (token !== searchSession.pageToken) return;

    const known = new Set(searchResults.value.map((entry) => entry.path));
    searchResults.value = [
      ...searchResults.value,
      ...page.items.filter((entry) => !known.has(entry.path)),
    ];
    searchTotal.value = page.total;
    searchLoadedRows.value = page.offset + Math.min(page.limit, page.total);
    searchHasMore.value = page.hasMore;
    searchStale.value = page.snapshot.stale;
    searchTruncated.value = page.snapshot.truncated;
    searchBuiltAt.value = page.snapshot.builtAt;
  } catch (err) {
    if (token !== searchSession.pageToken) return;
    if ([404, 410].includes((err as { status?: number }).status ?? 0)) {
      void runSearch();
      return;
    }
    message.error((err as Error).message);
  } finally {
    if (token === searchSession.pageToken) loadingMore.value = false;
  }
}

function loadMoreCurrent(): void {
  if (query.value.trim()) void loadMoreSearch();
  else void loadMoreEntries();
}

async function runSearch(): Promise<void> {
  await runSearchInternal(false);
}

async function forceSearch(): Promise<void> {
  await runSearchInternal(true);
}

async function runSearchInternal(force: boolean): Promise<void> {
  const q = query.value.trim();
  if (!q) return;

  const previous = searchScanTaskId.value;
  searchScanTaskId.value = null;
  if (previous) void tasks.cancel(previous);

  const token = ++searchSession.pageToken;
  searchSession.scanToken = token;
  searching.value = true;
  searchCancelled.value = false;
  resetSearchState();
  searchRoot.value = props.path;

  try {
    const response = await filesApi.startSearchScan(props.path, {
      deep: deepSearch.value,
      force,
    });
    if (token !== searchSession.pageToken) {
      if (response.task) void tasks.cancel(response.task.id);
      return;
    }

    if (response.snapshot) {
      await loadFirstSearchPage(response.snapshot, q, token);
      return;
    }

    const task = response.task;
    if (!task) {
      searching.value = false;
      return;
    }

    searchScanTaskId.value = task.id;
    tasks.receive(task);
    const current = tasks.items.find((item) => item.id === task.id) ?? task;
    if (isFinishedTask(current.status)) {
      handledTasks.add(current.id);
      await handleFinishedTask(current);
    }
  } catch (err) {
    if (token !== searchSession.pageToken) return;
    searching.value = false;
    message.error((err as Error).message);
  }
}

/**
 * 切回一个仍在等待搜索扫描的标签页时，重新接上任务。
 * 任务在后台完成期间组件不在场，所以这里要主动补处理一次。
 */
function resumePendingSearch(): void {
  if (!query.value.trim() || !searching.value) return;
  const taskId = searchScanTaskId.value;
  if (!taskId) return;

  const task = tasks.items.find((item) => item.id === taskId);
  if (!task) {
    // 任务列表被裁剪/重置时按非 force 方式重新请求：服务端会返回运行中的任务或已缓存快照
    searchScanTaskId.value = null;
    void runSearchInternal(false);
    return;
  }
  if (isFinishedTask(task.status)) {
    handledTasks.add(task.id);
    void handleFinishedTask(task);
  }
}

function cancelSearch(): void {
  stopSearch(true);
}

onBeforeUnmount(() => {
  if (renderedPath.value) {
    saveCurrentViewScroll(renderedPath.value);
  }
  if (completionTimer) clearTimeout(completionTimer);
  if (uploadRefreshTimer) clearTimeout(uploadRefreshTimer);
  if (filesRefreshTimer) clearTimeout(filesRefreshTimer);
  unsubscribeRealtime();
  // 正在等待的搜索任务保留在标签会话里；切回来时 resumePendingSearch 会重新接上
  window.removeEventListener('keydown', onKeyboard);
  window.removeEventListener('paste', onPaste);
  document.removeEventListener('visibilitychange', onVisibilityForSync);
});
</script>

<template>
  <div
    ref="rootRef"
    class="browser"
    :data-long-press-select="selected.length > 0 ? '' : undefined"
    @dragenter.prevent="onRootDragEnter"
    @dragover.prevent="onRootDragOver"
    @dragleave="onRootDragLeave"
    @dragend="onEntryDragEnd"
    @drop.prevent="onDrop"
  >
    <TopProgress :active="refreshing || refreshBusy || loadingMore || Boolean(openingPath)" />
    <!-- 路径 + 操作 -->
    <header class="bar">
      <div class="path-area">
        <NButton
          class="h-icon-btn"
          quaternary
          size="small"
          title="后退"
          aria-label="后退"
          :disabled="!canGoBack"
          @click="emit('back')"
        >
          <template #icon><IconArrowLeft /></template>
        </NButton>
        <NButton
          class="h-icon-btn"
          quaternary
          size="small"
          title="前进"
          aria-label="前进"
          :disabled="!canGoForward"
          @click="emit('forward')"
        >
          <template #icon><IconArrowRight /></template>
        </NButton>
        <NButton
          class="h-icon-btn"
          quaternary
          size="small"
          title="上一级"
          aria-label="上一级"
          @click="emit('up')"
        >
          <template #icon><IconArrowUp /></template>
        </NButton>

        <div v-if="pathEditing" class="path-box">
          <input
            ref="pathInput"
            v-model="pathDraft"
            class="path-input"
            spellcheck="false"
            placeholder="/路径，Tab 补全"
            @input="onPathInput"
            @keydown="onPathKeydown"
            @blur="cancelPathEdit"
          />
          <div v-if="suggestions.length > 0" class="path-suggest">
            <button
              v-for="item in suggestions"
              :key="item.path"
              class="suggest-row"
              @mousedown.prevent
              @click="pickSuggestion(item)"
            >
              <component :is="fileIcon(item.name, item.kind)" class="suggest-icon" />
              <span class="suggest-name">{{ item.name }}</span>
              <span class="suggest-kind">{{ item.kind === 'dir' ? '文件夹' : '文件' }}</span>
            </button>
          </div>
        </div>

        <nav v-else ref="crumbsRef" class="crumbs" @dblclick="startPathEdit">
          <template v-for="(crumb, index) in visibleCrumbs" :key="crumb.path">
            <IconChevronRight v-if="index > 0" class="crumb-sep" />
            <NDropdown
              v-if="crumb.path === HIDDEN_CRUMB"
              trigger="click"
              size="small"
              :options="hiddenCrumbOptions"
              @select="(key: string) => emit('open-dir', String(key))"
            >
              <button class="crumb crumb-more" :title="`显示 ${hiddenCrumbs.length} 个上级目录`">
                …
              </button>
            </NDropdown>
            <button
              v-else
              class="crumb"
              :class="{ current: crumb.path === props.path }"
              :title="crumb.path"
              @click="emit('open-dir', crumb.path)"
            >
              {{ crumb.name }}
            </button>
          </template>
          <NButton
            quaternary
            size="tiny"
            class="crumb-edit h-icon-btn"
            title="编辑路径（Tab 补全）"
            aria-label="编辑路径"
            @click.stop="startPathEdit"
          >
            <template #icon><IconPencil /></template>
          </NButton>
        </nav>

        <NButton
          class="h-icon-btn"
          quaternary
          size="small"
          title="刷新当前目录"
          aria-label="刷新"
          :loading="refreshBusy"
          :disabled="refreshBusy"
          @click="refresh"
        >
          <template #icon><IconRefresh /></template>
        </NButton>
      </div>

      <div class="actions">
        <NButton
          class="h-icon-btn"
          :class="{ 'is-active': searchOpen || Boolean(query) }"
          quaternary
          size="small"
          :title="searchOpen ? '收起搜索' : '搜索'"
          :aria-label="searchOpen ? '收起搜索' : '搜索'"
          :aria-expanded="searchOpen"
          @click="toggleSearch"
        >
          <template #icon><IconSearch /></template>
        </NButton>
        <NButton
          class="h-icon-btn"
          quaternary
          size="small"
          title="上传"
          aria-label="上传"
          @click="uploadMenuOpen = true"
        >
          <template #icon><IconUpload /></template>
        </NButton>
        <NButton
          class="h-icon-btn"
          quaternary
          size="small"
          title="离线下载"
          aria-label="离线下载"
          @click="openOfflineDialog"
        >
          <template #icon><IconCloudDownload /></template>
        </NButton>
        <NButton
          class="h-icon-btn"
          quaternary
          size="small"
          title="新建文件"
          aria-label="新建文件"
          @click="chooseCreate('file')"
        >
          <template #icon><IconFilePlus /></template>
        </NButton>
        <NButton
          class="h-icon-btn"
          quaternary
          size="small"
          title="新建文件夹"
          aria-label="新建文件夹"
          @click="chooseCreate('dir')"
        >
          <template #icon><IconFolderPlus /></template>
        </NButton>
        <NButton
          class="h-icon-btn"
          quaternary
          size="small"
          title="粘贴"
          aria-label="粘贴"
          :disabled="!clipboard"
          @click="paste"
        >
          <template #icon><IconClipboardPaste /></template>
        </NButton>
        <NButton
          class="h-icon-btn"
          :class="{ 'is-active': showHidden }"
          quaternary
          size="small"
          :type="showHidden ? 'primary' : 'default'"
          :title="showHidden ? '隐藏以点开头的文件' : '显示隐藏文件'"
          aria-label="切换隐藏文件"
          @click="showHidden = !showHidden"
        >
          <template #icon>
            <IconEyeOff v-if="showHidden" />
            <IconEye v-else />
          </template>
        </NButton>
        <NButton
          class="h-icon-btn"
          :class="{ 'is-active': viewMode === 'grid' }"
          quaternary
          size="small"
          :type="viewMode === 'grid' ? 'primary' : 'default'"
          :title="viewMode === 'list' ? '网格视图' : '列表视图'"
          aria-label="切换视图"
          @click="viewMode = viewMode === 'list' ? 'grid' : 'list'"
        >
          <template #icon>
            <IconLayoutGrid v-if="viewMode === 'list'" />
            <IconList v-else />
          </template>
        </NButton>
      </div>
    </header>

    <div v-if="isConfigDir" class="config-banner">
      <IconTriangleAlert />
      <span v-if="configDirBlocked">
        配置目录访问已关闭，请到「设置 → 系统配置」中开启“允许访问配置目录”后再试。
      </span>
      <span v-else>
        系统配置目录：这里的配置、数据和缓存会直接影响应用运行，修改或删除前请先备份。仅超级管理员可以管理此目录。
      </span>
    </div>

    <!-- 搜索栏：默认收起，点工具栏搜索按钮展开；收起时清空关键词 -->
    <div v-if="searchOpen" class="subbar">
      <div class="search-wrap">
        <SearchInput
          ref="searchInputRef"
          v-model="query"
          :placeholder="deepSearch ? '搜索当前目录及所有子目录…' : '仅在当前目录搜索…'"
          :busy="searching"
          @search="runSearch"
          @keydown.esc="onSearchKeydown"
        >
          <template #suffix>
            <NButton
              text
              size="tiny"
              class="deep-toggle"
              :class="{ 'is-active': deepSearch }"
              :aria-pressed="deepSearch"
              :title="deepSearch ? '深度搜索已开启：包含所有子目录' : '仅搜索当前目录'"
              @click.prevent.stop="deepSearch = !deepSearch"
            >
              深度
            </NButton>
          </template>
        </SearchInput>
      </div>
      <NButton
        class="h-icon-btn"
        quaternary
        size="small"
        title="收起搜索"
        aria-label="收起搜索"
        @click="collapseSearch"
      >
        <template #icon><IconX /></template>
      </NButton>
    </div>

    <div v-if="query && searchSnapshotId && !searching" class="search-meta">
      <span>已加载 {{ searchResults.length }} / 共 {{ searchTotal }} 条</span>
      <span class="scope"
        >范围：{{ searchRoot || props.path }}{{ deepSearch ? '（含子目录）' : '' }}</span
      >
      <span v-if="searchStale" class="warn">目录已变化</span>
      <span v-if="searchTruncated" class="warn">已达到扫描上限，结果可能不完整</span>
      <span v-if="searchBuiltAt" class="muted">结果生成于 {{ relativeTime(searchBuiltAt) }}</span>
      <NButton text size="tiny" @click="forceSearch">刷新</NButton>
    </div>

    <SelectionBar
      v-if="selected.length > 0"
      :count="selected.length"
      :all-selected="allSelected"
      @toggle-all="toggleSelectAll"
      @clear="selected = []"
    >
      <NButton size="tiny" @click="copySelected('copy')">复制</NButton>
      <NButton size="tiny" @click="copySelected('cut')">剪切</NButton>
      <NButton
        v-if="!selectedEntries().some((entry) => entry.kind === 'dir')"
        size="tiny"
        @click="downloadSelected"
      >
        下载
      </NButton>
      <NButton size="tiny" type="error" ghost @click="trashSelected">删除</NButton>
      <NDropdown
        trigger="click"
        size="small"
        :options="selectionMoreOptions"
        @select="onSelectionMore"
      >
        <NButton size="tiny">更多 ▾</NButton>
      </NDropdown>
    </SelectionBar>

    <!-- 内容 -->
    <div class="content">
      <div v-if="searching" class="hint-row">
        <span class="hint">正在{{ deepSearch ? '深度' : '' }}搜索…</span>
        <NButton text size="tiny" @click="cancelSearch">取消搜索</NButton>
      </div>
      <ListSkeleton
        v-else-if="loading && totalCount === 0"
        :variant="viewMode === 'grid' ? 'grid' : 'list'"
        :count="8"
      />
      <p v-else-if="error && !configDirBlocked" class="hint error">{{ error }}</p>
      <CatEmpty
        v-else-if="totalCount === 0 && !configDirBlocked"
        :text="
          query ? (searchCancelled ? '搜索已取消' : '没有匹配的文件') : '空目录，拖拽文件到这里上传'
        "
        :hint="query ? '换个关键词试试' : '也可以点上方按钮新建文件或文件夹'"
      />

      <div v-else ref="contentRef" class="list-scroll" :class="{ 'is-list': viewMode === 'list' }">
        <VirtualList
          v-if="viewMode === 'grid'"
          ref="gridRef"
          class="file-grid"
          :items="gridRows"
          :item-size="gridRowSize"
          item-resizable
          key-field="key"
          :reset-key="gridResetKey"
          :has-more="query ? searchHasMore : Boolean(nextCursor)"
          :loading-more="loadingMore"
          :load-error="listError"
          :padding-top="contentTopInset"
          :padding-bottom="gridGap"
          padding-x="0.75rem"
          @load-more="loadMoreCurrent"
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
              <div
                v-for="entry in row.entries"
                :key="entry.path"
                class="card"
                :class="{
                  selected: selectedSet.has(entry.path),
                  'drop-target': dropTargetPath === entry.path,
                  'is-opening': isOpening(entry),
                }"
                :aria-busy="isOpening(entry) || undefined"
                draggable="true"
                @click="onRowClick(entry, $event)"
                v-long-press="() => onRowLongPress(entry)"
                @dragstart="onEntryDragStart(entry, $event)"
                @dragover="onDirDragOver(entry, $event)"
                @dragleave="onDirDragLeave(entry, $event)"
                @drop="onDirDrop(entry, $event)"
              >
                <SelectionCheck
                  class="card-check"
                  :checked="selectedSet.has(entry.path)"
                  :label="`选择 ${entry.name}`"
                  @pick="onCheckboxClick(entry.path, $event)"
                />
                <span class="card-more" @click.stop @pointerdown.stop>
                  <NDropdown
                    trigger="click"
                    size="small"
                    :options="entryMenuOptions(entry)"
                    @select="(key: string | number) => onEntryMenu(entry, key)"
                  >
                    <NButton
                      class="h-icon-btn"
                      quaternary
                      size="tiny"
                      title="更多操作"
                      aria-label="更多操作"
                    >
                      <template #icon><IconEllipsis /></template>
                    </NButton>
                  </NDropdown>
                </span>
                <div class="card-media">
                  <span
                    v-if="isOpening(entry)"
                    class="entry-spin card-spin"
                    role="status"
                    aria-label="正在打开"
                  />
                  <img
                    v-else-if="isImage(entry)"
                    v-image-fallback="filesApi.rawUrl(entry.path)"
                    class="card-thumb"
                    :src="imagePreviewUrl(entry)"
                    :alt="entry.name"
                    loading="lazy"
                  />
                  <component
                    v-else
                    :is="fileIcon(entry.name, entry.kind, entry.ext)"
                    class="card-icon"
                  />
                </div>
                <span class="card-name">
                  <IconStar
                    v-if="isFavorite(entry.path)"
                    class="fav-star"
                    title="已收藏"
                    aria-label="已收藏"
                  />
                  <MarqueeText class="card-name-text" mode="hover" :speed="30">
                    <HighlightText :text="entry.name" :query="query" />
                  </MarqueeText>
                </span>
                <span
                  class="card-meta"
                  :title="entry.kind === 'dir' ? '点击计算文件夹大小' : undefined"
                  @click.stop="entry.kind === 'dir' && loadDirSize(entry)"
                >
                  <template v-if="entry.isSymlink">
                    <IconLink class="meta-icon" />
                    {{ entry.linkExternal ? '外部链接' : '链接' }}
                  </template>
                  <template v-else-if="entry.hardLink">
                    <IconLink class="meta-icon" />
                    硬链接
                  </template>
                  <template v-else-if="entry.kind === 'dir'">
                    <span
                      v-if="sizeLoading.has(entry.path)"
                      class="size-spin"
                      title="计算中…"
                      aria-label="计算中"
                    />
                    <template v-else>
                      {{
                        dirSizes.has(entry.path)
                          ? formatSize(dirSizes.get(entry.path)!.size)
                          : '文件夹'
                      }}
                    </template>
                  </template>
                  <template v-else>{{ formatSize(entry.size) }}</template>
                </span>
              </div>
            </div>
          </template>
        </VirtualList>

        <div v-else class="list">
          <div class="list-head">
            <div class="check-col">
              <SelectionCheck
                :checked="allSelected"
                :indeterminate="selected.length > 0 && !allSelected"
                label="全选已加载"
                @pick="toggleSelectAll"
              />
            </div>
            <div class="name-col" @click="toggleSort('name')">
              名称
              <span v-if="sortKey === 'name'" class="sort">{{ sortDir === 1 ? '↑' : '↓' }}</span>
            </div>
            <div class="size-col" @click="toggleSort('size')">
              大小
              <span v-if="sortKey === 'size'" class="sort">{{ sortDir === 1 ? '↑' : '↓' }}</span>
            </div>
            <div class="perm-col">权限 / 所属</div>
            <div class="time-col" title="更新时间" @click="toggleSort('ctime')">
              时间
              <span v-if="sortKey === 'ctime'" class="sort">{{ sortDir === 1 ? '↑' : '↓' }}</span>
            </div>
            <div class="more-col"></div>
          </div>

          <NVirtualList
            ref="listRef"
            class="list-virtual h-vl-inset-x"
            :style="{ '--files-row-height': `${listRowSize}px` }"
            :items="visibleEntries"
            :item-size="listRowSize"
            key-field="path"
            ignore-item-resize
            :padding-bottom="4"
            @scroll="onListScroll"
          >
            <template #default="{ item: entry }">
              <div
                class="list-row"
                :class="{
                  selected: selectedSet.has(entry.path),
                  'drop-target': dropTargetPath === entry.path,
                  'is-opening': isOpening(entry),
                }"
                :aria-busy="isOpening(entry) || undefined"
                draggable="true"
                @click="onRowClick(entry, $event)"
                v-long-press="() => onRowLongPress(entry)"
                @dragstart="onEntryDragStart(entry, $event)"
                @dragover="onDirDragOver(entry, $event)"
                @dragleave="onDirDragLeave(entry, $event)"
                @drop="onDirDrop(entry, $event)"
              >
                <div class="check-col">
                  <SelectionCheck
                    :checked="selectedSet.has(entry.path)"
                    :label="`选择 ${entry.name}`"
                    @pick="onCheckboxClick(entry.path, $event)"
                  />
                </div>
                <div class="name-col">
                  <div class="name-inner">
                    <span
                      v-if="isOpening(entry)"
                      class="entry-spin row-spin"
                      role="status"
                      aria-label="正在打开"
                    />
                    <img
                      v-else-if="isImage(entry)"
                      v-image-fallback="filesApi.rawUrl(entry.path)"
                      class="row-thumb"
                      :src="imagePreviewUrl(entry)"
                      :alt="entry.name"
                      loading="lazy"
                    />
                    <component
                      v-else
                      :is="fileIcon(entry.name, entry.kind, entry.ext)"
                      class="row-icon"
                    />
                    <span
                      class="row-name"
                      :title="
                        entry.isSymlink
                          ? `${entry.name} → ${entry.linkTarget ?? '未知'}`
                          : entry.name
                      "
                    >
                      <MarqueeText class="row-name-text" mode="hover" :speed="30">
                        <HighlightText :text="entry.name" :query="query" />
                      </MarqueeText>
                      <span
                        v-if="entry.isSymlink"
                        class="link-target"
                        :class="{ danger: entry.linkExternal }"
                        >=&gt; {{ entry.linkTarget || '未知' }}({{ linkTypeName(entry) }})</span
                      >
                    </span>
                    <span v-if="entry.hardLink" class="tag" title="硬链接">硬链</span>
                    <IconStar
                      v-if="isFavorite(entry.path)"
                      class="fav-star"
                      title="已收藏"
                      aria-label="已收藏"
                    />
                  </div>
                </div>
                <div class="size-col" @click.stop>
                  <span
                    v-if="entry.kind === 'dir' && sizeLoading.has(entry.path)"
                    class="size-spin"
                    title="计算中…"
                    aria-label="计算中"
                  />
                  <NButton
                    v-else-if="entry.kind === 'dir'"
                    text
                    size="tiny"
                    :title="dirSizes.has(entry.path) ? '重新计算文件夹大小' : '计算文件夹大小'"
                    @click="loadDirSize(entry)"
                  >
                    {{
                      dirSizes.has(entry.path) ? formatSize(dirSizes.get(entry.path)!.size) : '计算'
                    }}
                  </NButton>
                  <template v-else>{{ formatSize(entry.size) }}</template>
                </div>
                <div
                  class="perm-col clickable"
                  :title="`${entry.modeText} · UID ${entry.uid} · GID ${entry.gid}（点击查看属性）`"
                  @click.stop="openProperties(entry)"
                >
                  <div class="perm-inner">
                    <span class="perm-mode">{{ entry.mode }}</span>
                    <span class="perm-owner">{{ entry.uid }}:{{ entry.gid }}</span>
                  </div>
                </div>
                <div
                  class="time-col clickable"
                  :title="`${formatFullTime(entryTime(entry))}（点击查看属性）`"
                  @click.stop="openProperties(entry)"
                >
                  {{ relativeTime(entryTime(entry)) }}
                </div>
                <div class="more-col" @click.stop @pointerdown.stop>
                  <NDropdown
                    trigger="click"
                    size="small"
                    :options="entryMenuOptions(entry)"
                    @select="(key: string | number) => onEntryMenu(entry, key)"
                  >
                    <NButton
                      class="h-icon-btn"
                      quaternary
                      size="tiny"
                      title="更多操作"
                      aria-label="更多操作"
                    >
                      <template #icon><IconEllipsis /></template>
                    </NButton>
                  </NDropdown>
                </div>
              </div>
            </template>
          </NVirtualList>

          <BackToTop :container="listContainer" />
        </div>
      </div>
    </div>

    <div v-if="statusText" class="statusbar">
      {{ statusText }}
    </div>

    <!-- 拖拽 / 上传进度 -->
    <div v-if="dragging" class="drop-mask">
      <IconUpload class="drop-icon" />
      <span>松开上传到当前目录</span>
    </div>

    <input ref="fileInput" type="file" multiple hidden @change="onFileChange" />
    <input ref="folderInput" type="file" webkitdirectory multiple hidden @change="onFolderChange" />

    <FormDialog
      v-model:show="uploadMenuOpen"
      title="上传选项"
      width="sm"
      mask-closable
      close-on-esc
    >
      <div class="choice-list">
        <button class="choice-btn" @click="chooseUpload('file')">
          <IconUpload />
          <span class="choice-text">
            <span class="choice-title">上传文件</span>
            <span class="choice-desc">可一次选择多个文件</span>
          </span>
        </button>
        <button class="choice-btn" @click="chooseUpload('folder')">
          <IconFolder />
          <span class="choice-text">
            <span class="choice-title">上传文件夹</span>
            <span class="choice-desc">保留本地目录结构</span>
          </span>
        </button>
      </div>
      <div class="choice-radio">
        <span class="choice-radio-label">重名时</span>
        <Select
          class="conflict-select"
          v-model:value="uploadConflict"
          :options="uploadConflictOptions"
        />
      </div>
    </FormDialog>

    <FormDialog
      :show="dialogMode !== null"
      :title="dialogMode === 'dir' ? '新建文件夹' : dialogMode === 'file' ? '新建文件' : '重命名'"
      width="sm"
      @mask-click="confirmDialogMask"
      @esc="closeDialogNow"
      @update:show="(value) => !value && closeDialogNow()"
    >
      <NForm label-placement="top" size="small">
        <FormField label="名称" required>
          <NInput v-model:value="dialogName" placeholder="名称" />
        </FormField>
      </NForm>
      <template #footer>
        <FormActions
          submit-text="确定"
          :loading="dialogBusy"
          @cancel="closeDialogNow()"
          @submit="submitDialog"
        />
      </template>
    </FormDialog>

    <FormDialog
      :show="permOpen"
      title="权限与所属用户"
      width="sm"
      @mask-click="confirmPermMask"
      @esc="closePermNow"
      @update:show="(value) => !value && closePermNow()"
    >
      <NForm label-placement="top" size="small">
        <p class="form-tip">已选择 {{ permTargets.length }} 项</p>
        <FormField label="权限">
          <PermissionEditor v-model="permMode" />
        </FormField>
        <div class="perm-row">
          <FormField label="所有者 UID">
            <NInputNumber v-model:value="permUid" :min="0" />
          </FormField>
          <FormField label="所属组 GID">
            <NInputNumber v-model:value="permGid" :min="0" />
          </FormField>
        </div>
        <NCheckbox v-model:checked="permRecursive">递归应用到所有子目录和文件</NCheckbox>
        <p class="form-tip">
          所属用户来自文件系统（Windows 通常为 0:0，且系统不支持修改）；修改权限和所属需要管理员。
        </p>
      </NForm>
      <template #footer>
        <FormActions
          cancel-text="取消"
          submit-text="保存权限"
          @cancel="closePermNow()"
          @submit="applyMode"
        >
          <template #extra>
            <NButton size="small" @click="applyOwner">保存所属</NButton>
          </template>
        </FormActions>
      </template>
    </FormDialog>

    <FileConflictDialog
      :show="conflictOpen"
      :names="conflictNames"
      :dangerous-names="conflictDangerousNames"
      @update:show="onConflictShow"
      @choose="chooseConflict"
    />

    <FormDialog
      :show="zipOpen"
      title="压缩为 ZIP"
      width="sm"
      @mask-click="confirmZipMask"
      @esc="closeZipNow"
      @update:show="(value) => !value && closeZipNow()"
    >
      <NForm label-placement="top" size="small">
        <FormField label="压缩包名称" required>
          <NInput v-model:value="zipName" placeholder="压缩包名称，例如 photos.zip" />
        </FormField>
      </NForm>
      <template #footer>
        <FormActions
          submit-text="开始压缩"
          :loading="zipBusy"
          @cancel="closeZipNow()"
          @submit="createZip"
        />
      </template>
    </FormDialog>

    <FormDialog
      :show="offlineOpen"
      title="离线下载"
      width="md"
      @mask-click="confirmOfflineMask"
      @esc="closeOfflineNow"
      @update:show="(value) => !value && closeOfflineNow()"
    >
      <NForm label-placement="top" size="small">
        <FormField label="下载地址" required>
          <NInput v-model:value="offlineUrl" placeholder="https://example.com/file.zip" />
        </FormField>
        <FormField label="保存文件名（可选）">
          <NInput v-model:value="offlineName" placeholder="留空则使用远端文件名" />
        </FormField>
        <p class="form-tip">文件会保存到当前目录；支持随时取消，取消后不会留下半个文件。</p>
      </NForm>
      <template #footer>
        <FormActions submit-text="开始下载" @cancel="closeOfflineNow()" @submit="startOffline" />
      </template>
    </FormDialog>

    <FormDialog v-model:show="propsOpen" title="属性" width="md" mask-closable close-on-esc>
      <div v-if="propsEntry" class="props">
        <div class="prop-row">
          <span class="prop-label">名称</span>
          <span class="prop-value">{{ propsEntry.name }}</span>
        </div>
        <div class="prop-row">
          <span class="prop-label">路径</span>
          <span class="prop-value">{{ propsEntry.path }}</span>
        </div>
        <div class="prop-row">
          <span class="prop-label">类型</span>
          <span class="prop-value">{{ typeLabel(propsEntry) }}</span>
        </div>
        <div v-if="propsEntry.isSymlink" class="prop-row">
          <span class="prop-label">链接目标</span>
          <span class="prop-value" :class="{ danger: propsEntry.linkExternal }">
            {{ propsEntry.linkTarget || '未知' }}（{{ linkTypeName(propsEntry) }}）
          </span>
        </div>
        <div class="prop-row">
          <span class="prop-label">大小</span>
          <span class="prop-value">
            <template v-if="propsEntry.kind === 'dir'">
              <template v-if="propsSize">
                {{ formatSize(propsSize.size) }}（{{ propsSize.files }} 个文件，{{ propsSize.dirs }}
                个目录）
              </template>
              <NButton
                v-else
                text
                type="primary"
                size="tiny"
                :loading="propsSizeLoading"
                @click="calcPropsSize"
              >
                {{ propsSizeLoading ? '计算中…' : '计算文件夹大小' }}
              </NButton>
            </template>
            <template v-else>{{ formatSize(propsEntry.size) }}</template>
          </span>
        </div>
        <div class="prop-row">
          <span class="prop-label">权限</span>
          <span class="prop-value">{{ propsEntry.mode }}（{{ propsEntry.modeText }}）</span>
        </div>
        <div class="prop-row">
          <span class="prop-label">所属</span>
          <span class="prop-value">UID {{ propsEntry.uid }} · GID {{ propsEntry.gid }}</span>
        </div>
        <div class="prop-row">
          <span class="prop-label">硬链接数</span>
          <span class="prop-value">{{ propsEntry.nlink }}</span>
        </div>
        <div class="prop-row">
          <span class="prop-label">创建时间</span>
          <span class="prop-value">
            {{ propsEntry.birthtime ? formatDate(propsEntry.birthtime) : '未知' }}
          </span>
        </div>
        <div class="prop-row">
          <span class="prop-label">修改时间</span>
          <span class="prop-value">{{ formatDate(propsEntry.mtime) }}</span>
        </div>
        <div class="prop-row">
          <span class="prop-label">状态变更</span>
          <span class="prop-value">
            {{ propsEntry.ctime ? formatDate(propsEntry.ctime) : '未知' }}
          </span>
        </div>
      </div>
      <template #footer>
        <div class="dialog-actions">
          <NButton v-if="isAdmin && propsEntry" size="small" @click="editPropsPermission">
            权限 / 所属
          </NButton>
          <NButton size="small" type="primary" @click="propsOpen = false">关闭</NButton>
        </div>
      </template>
    </FormDialog>

    <ShareDialog
      v-if="sharePath"
      v-model:show="shareOpen"
      kind="file"
      :target="sharePath"
      :title="shareName"
      :is-directory="shareIsDir"
    />

    <FormDialog
      :show="mediaOpen"
      :title="mediaKind === 'music' ? '扫描音乐到音乐库' : '扫描图片到壁纸库'"
      width="sm"
      @mask-click="confirmMediaMask"
      @esc="closeMediaNow"
      @update:show="(value) => !value && closeMediaNow()"
    >
      <NForm label-placement="top" size="small">
        <FormField label="扫描对象">
          <NInput :value="mediaEntry?.name ?? ''" readonly />
        </FormField>
        <FormField label="扫描范围">
          <NCheckbox v-model:checked="mediaRecursive">包含子目录</NCheckbox>
        </FormField>
        <FormField label="原文件处理">
          <NCheckbox v-model:checked="mediaKeepOriginal">保留原文件</NCheckbox>
        </FormField>
        <FormField label="可见性">
          <Select v-model:value="mediaVisibility" :options="mediaVisibilityOptions" />
        </FormField>
        <FormField v-if="mediaKind === 'wallpaper'" label="壁纸类型">
          <Select v-model:value="mediaWallpaperType" :options="mediaWallpaperOptions" />
        </FormField>
        <FormField v-if="mediaKind === 'music' && mediaPlaylists.length > 0" label="同时加入歌单">
          <Select
            v-model:value="mediaPlaylistId"
            clearable
            placeholder="不加入歌单"
            :options="mediaPlaylistOptions"
          />
        </FormField>
        <p class="form-tip">
          {{
            mediaKeepOriginal
              ? `会复制导入到${mediaKind === 'music' ? '音乐库' : '壁纸库'}，保留原文件；已导入过的相同文件会跳过。`
              : `会移动导入到${mediaKind === 'music' ? '音乐库' : '壁纸库'}，导入成功后删除原文件；已导入过的相同文件也会移除原文件。`
          }}
          扫描在任务中心进行，可随时取消。
        </p>
      </NForm>
      <template #footer>
        <FormActions
          submit-text="开始扫描"
          :loading="mediaBusy"
          @cancel="closeMediaNow()"
          @submit="submitMediaImport"
        />
      </template>
    </FormDialog>
  </div>
</template>

<style scoped>
.browser {
  position: relative;
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  container-type: inline-size;
}

.bar,
.subbar {
  display: flex;
  flex-shrink: 0;
  gap: 0.75rem;
  align-items: center;
  padding: 0.5rem 0.75rem;
}

.config-banner {
  display: flex;
  flex-shrink: 0;
  gap: 0.375rem;
  align-items: flex-start;
  padding: 0.375rem 0.75rem;
  font-size: 0.625rem;
  line-height: 1.6;
  color: var(--h-warning);
  background: color-mix(in oklab, var(--h-warning) 12%, transparent);
  border-bottom: 1px solid color-mix(in oklab, var(--h-warning) 35%, transparent);
}

.config-banner svg {
  flex: none;
  margin-top: 0.125rem;
}

.bar {
  border-bottom: 1px solid var(--h-border);
  flex-wrap: wrap;
  row-gap: 0.375rem;
}

.subbar {
  flex-wrap: nowrap;
  gap: 0.5rem;
  align-items: center;
  padding-top: 0.375rem;
  padding-bottom: 0.375rem;
  border-bottom: 1px solid var(--h-border);
}

.search-meta {
  display: flex;
  flex-shrink: 0;
  flex-wrap: wrap;
  gap: 0.75rem;
  row-gap: 0.25rem;
  align-items: center;
  padding: 0.25rem 0.75rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.search-meta .scope {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 18rem;
}

.search-meta .warn {
  color: var(--h-warning);
}

.search-meta .muted {
  opacity: 0.75;
}

.path-area {
  display: flex;
  flex: 1;
  gap: 0.25rem;
  align-items: center;
  min-width: 0;
}

.nav-btn,
.path-refresh {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.625rem;
  height: 1.625rem;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid transparent;
  border-radius: 0.3125rem;
}

.nav-btn:hover:not(:disabled),
.path-refresh:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
  border-color: var(--h-border);
}

.nav-btn:disabled {
  cursor: not-allowed;
  opacity: 0.3;
}

.crumbs {
  display: flex;
  flex: 1;
  gap: 0.125rem;
  align-items: center;
  min-width: 0;
  overflow: hidden;
}

.crumb-edit {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.5rem;
  height: 1.5rem;
  margin-left: auto;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.3125rem;
}

.crumb-edit:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.path-box {
  position: relative;
  flex: 1;
  min-width: 0;
}

.path-input {
  width: 100%;
  height: 1.875rem;
  padding: 0 0.5rem;
  font-family: var(--h-font);
  font-size: 0.75rem;
  color: var(--h-text);
  background: var(--h-surface-2);
  border: 1px solid var(--h-primary-border);
  border-radius: 0.375rem;
  outline: none;
}

.path-suggest {
  position: absolute;
  top: calc(100% + 0.25rem);
  right: 0;
  left: 0;
  z-index: 30;
  max-height: 15rem;
  overflow-y: auto;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
  box-shadow: var(--h-shadow);
}

.suggest-row {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  width: 100%;
  height: 1.875rem;
  padding: 0 0.5rem;
  font-size: 0.75rem;
  color: var(--h-text);
  text-align: left;
  cursor: pointer;
  background: transparent;
  border: 0;
}

.suggest-row:hover {
  background: var(--h-hover);
}

.suggest-icon {
  flex-shrink: 0;
  font-size: 0.8125rem;
  color: var(--h-primary);
}

.suggest-name {
  flex: 1;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.suggest-kind {
  flex-shrink: 0;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
}

.crumb {
  flex: 0 1 auto;
  min-width: 2.25rem;
  max-width: 12rem;
  padding: 0.125rem 0.375rem;
  overflow: hidden;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.3125rem;
}

.crumb-more {
  flex: none;
  min-width: 1.375rem;
  max-width: 1.375rem;
  padding: 0.125rem 0;
  text-align: center;
}

.crumb:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.crumb.current {
  min-width: 2.25rem;
  max-width: 16rem;
  color: var(--h-text-strong);
  font-weight: 500;
}

.crumb-sep {
  flex-shrink: 0;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  opacity: 0.6;
}

.actions {
  display: flex;
  flex-shrink: 0;
  flex-wrap: wrap;
  gap: 0.125rem;
  align-items: center;
}

.tool {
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
  transition: all 0.12s ease;
}

.tool:hover:not(:disabled) {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.tool:disabled {
  cursor: not-allowed;
  opacity: 0.35;
}

.search-wrap {
  flex: 1 1 16rem;
  min-width: 0;
}

/* 深度搜索开关：开启时用强调色浅底，关闭时保持灰字，便于一眼区分 */
.deep-toggle {
  --n-height: 1.25rem !important;
  --n-padding: 0 0.375rem !important;
  font-weight: 500;
  border-radius: 0.25rem;
}

.deep-toggle:not(.is-active) {
  color: var(--h-text-dim) !important;
}

.deep-toggle:not(.is-active):hover {
  color: var(--h-text-strong) !important;
  background-color: var(--h-hover) !important;
}

.deep-toggle.is-active {
  color: var(--h-primary) !important;
  background-color: var(--h-primary-soft) !important;
}

.deep-toggle.is-active:hover {
  background-color: var(--h-primary-soft-hover) !important;
}

.search {
  display: flex;
  flex: 1 1 16rem;
  gap: 0.375rem;
  align-items: center;
  min-width: 0;
  height: 1.875rem;
  padding: 0 0.625rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.search-icon {
  flex-shrink: 0;
  font-size: 0.8125rem;
  color: var(--h-text-dim);
}

.search input {
  width: 100%;
  min-width: 0;
  font-size: 0.75rem;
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
  padding: 0;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
}

.deep-btn {
  flex-shrink: 0;
  height: 1.25rem;
  padding: 0 0.375rem;
  font-size: 0.5625rem;
  font-weight: 600;
  color: var(--h-text-dim);
  white-space: nowrap;
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 0.25rem;
}

.deep-btn:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.deep-btn.active {
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.search-go {
  flex-shrink: 0;
  height: 1.25rem;
  padding: 0 0.5rem;
  font-size: 0.5625rem;
  font-weight: 600;
  color: var(--h-primary);
  white-space: nowrap;
  cursor: pointer;
  background: var(--h-primary-soft);
  border: 1px solid var(--h-primary-border);
  border-radius: 0.25rem;
}

.search-go:hover {
  background: color-mix(in oklab, var(--h-primary) 18%, transparent);
}

.text-btn {
  padding: 0.1875rem 0.4375rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.3125rem;
}

.text-btn:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.text-btn.danger:hover {
  color: var(--h-danger);
  background: color-mix(in oklab, var(--h-danger) 14%, transparent);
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

.statusbar {
  flex-shrink: 0;
  padding: 0.375rem 0.75rem;
  overflow: hidden;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
  background: var(--h-surface);
  border-top: 1px solid var(--h-border);
}

.content > :not(.list-scroll) {
  width: auto;
  margin: 0.5rem 0.75rem 0;
}

.list-scroll {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
  padding-bottom: 0;
  overflow: hidden;
}

.file-grid {
  flex: 1;
  min-height: 0;
}

/* 列表视图由 NVirtualList 自己滚动，外层只负责排版 */
.list-scroll.is-list {
  display: flex;
  flex-direction: column;
  padding-top: 0.5rem;
  overflow: hidden;
}

.hint {
  padding: 2rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
}

.hint.error {
  color: var(--h-danger);
}

.hint-row {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem;
  align-items: center;
  justify-content: center;
  padding: 2rem;
}

.hint-row .hint {
  padding: 0;
  font-size: 0.75rem;
}

.hint-row .text-btn {
  padding: 0.25rem 0.5rem;
  font-size: 0.6875rem;
  color: var(--h-primary);
  cursor: pointer;
  background: var(--h-primary-soft);
  border: 1px solid var(--h-primary-border);
  border-radius: 0.375rem;
}

/* ------------------------------- 列表 ------------------------------- */
.list {
  position: relative;
  display: flex;
  flex: 1;
  flex-direction: column;
  width: 100%;
  min-height: 0;
  font-size: 0.75rem;
}

.list-head,
.list-row {
  display: grid;
  grid-template-columns: 2rem minmax(0, 1fr) 3rem 4rem 3.5rem 2.25rem;
  align-items: center;
}

.list-head {
  flex: none;
  padding-right: calc(0.75rem + var(--h-scrollbar-track));
  padding-left: 0.75rem;
  background: var(--h-surface);
  border-bottom: 1px solid var(--h-border);
}

.list-head > div {
  box-sizing: border-box;
  padding: 0.4375rem 0.5rem;
  overflow: hidden;
  font-weight: 500;
  color: var(--h-text-dim);
  text-align: left;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.list-head > div.check-col,
.list-row > div.check-col {
  padding: 0 0.25rem;
  line-height: 0;
  text-align: center;
}

.list-head .name-col,
.list-head .size-col,
.list-head .time-col {
  cursor: pointer;
}

.list-head .more-col {
  cursor: default;
}

.list-virtual {
  --h-vl-padding-x: 0.75rem;
  flex: 1;
  min-height: 0;
}

.list-row {
  box-sizing: border-box;
  height: var(--files-row-height, 2.25rem);
  cursor: pointer;
  border-bottom: 1px solid color-mix(in oklab, var(--h-border) 55%, transparent);
}

.list-row > div {
  box-sizing: border-box;
  padding: 0 0.5rem;
  overflow: hidden;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
}

/* 只有文件名用正文颜色，其余次要列（大小 / 权限 / 所属 / 时间）更淡 */
.list-row > div.name-col {
  color: var(--h-text);
}

.list-row:hover {
  background: var(--h-hover);
}

.list-row.selected {
  background: var(--h-primary-soft);
}

.list-row.drop-target {
  background: var(--h-primary-soft);
  outline: 1px dashed var(--h-primary);
  outline-offset: -1px;
}

.more-col {
  width: 2.25rem;
  text-align: right;
  cursor: default;
}

/* 行尾「更多」图标再紧凑一点，减少按钮内的空白占位 */
.more-col :deep(.h-icon-btn) {
  --n-width: 1.25rem !important;
  --n-height: 1.25rem !important;
  width: 1.25rem !important;
  height: 1.25rem !important;
}

.more-col :deep(.h-icon-btn svg) {
  width: 0.75rem !important;
  height: 0.75rem !important;
  font-size: 0.75rem !important;
}

.more-btn {
  display: inline-flex;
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

.more-btn:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.sort {
  margin-left: 0.125rem;
  color: var(--h-primary);
}

.check-col {
  width: 2rem;
  padding-right: 0.25rem;
  padding-left: 0.25rem;
  line-height: 0;
  text-align: center;
  vertical-align: middle;
}

.name-col {
  min-width: 0;
  padding-right: 0.75rem;
}

.name-inner {
  display: flex;
  gap: 0.4375rem;
  align-items: center;
  min-width: 0;
}

.row-icon {
  flex-shrink: 0;
  font-size: 0.9375rem;
  color: var(--h-primary);
}

.row-thumb {
  flex-shrink: 0;
  width: 1.5rem;
  height: 1.5rem;
  object-fit: cover;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.25rem;
}

.row-name {
  display: flex;
  flex: 1 1 auto;
  align-items: center;
  min-width: 0;
  overflow: hidden;
  line-height: 1.4;
  white-space: nowrap;
}

.row-name-text {
  flex: 0 1 auto;
  min-width: 0;
}

.link-target {
  flex: 0 1 auto;
  min-width: 0;
  padding-left: 0.5rem;
  overflow: hidden;
  color: var(--h-warning);
  text-overflow: ellipsis;
  word-break: break-all;
}

.link-target.danger {
  color: var(--h-danger);
}

.clickable {
  cursor: pointer;
}

.clickable:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.tag {
  display: inline-flex;
  flex-shrink: 0;
  gap: 0.125rem;
  align-items: center;
  padding: 0 0.25rem;
  font-size: 0.5625rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-radius: 0.25rem;
}

.tag.danger {
  color: var(--h-danger);
  background: color-mix(in oklab, var(--h-danger) 14%, transparent);
}

.fav-star {
  flex-shrink: 0;
  width: 0.8125rem;
  height: 0.8125rem;
  color: var(--h-warning);
  fill: currentColor;
}

.card-name .fav-star {
  flex-shrink: 0;
  margin-right: 0.25rem;
}

.meta-icon {
  font-size: 0.625rem;
}

/* 文件夹大小计算中只显示一个小转圈，避免「计算中…」把列撑宽 */
.size-spin {
  display: inline-block;
  width: 0.625rem;
  height: 0.625rem;
  vertical-align: -0.125rem;
  border: 1.5px solid color-mix(in oklab, var(--h-primary) 28%, transparent);
  border-top-color: var(--h-primary);
  border-radius: 50%;
  animation: size-spin 0.7s linear infinite;
}

@keyframes size-spin {
  to {
    transform: rotate(360deg);
  }
}

/* 正在打开的文件：用行内/卡片内的转圈替换图标，明确点击已生效 */
.entry-spin {
  display: inline-block;
  flex-shrink: 0;
  box-sizing: border-box;
  border: 2px solid color-mix(in oklab, var(--h-primary) 26%, transparent);
  border-top-color: var(--h-primary);
  border-radius: 50%;
  animation: size-spin 0.7s linear infinite;
}

.row-spin {
  width: 0.875rem;
  height: 0.875rem;
}

.card-spin {
  width: 1.5rem;
  height: 1.5rem;
}

.list-row.is-opening,
.card.is-opening {
  cursor: progress;
}

.list-row.is-opening .row-name,
.card.is-opening .card-name {
  color: var(--h-text-dim);
}

@media (prefers-reduced-motion: reduce) {
  .size-spin,
  .entry-spin {
    animation: none;
    opacity: 0.75;
  }
}

.size-col {
  width: 3rem;
  white-space: nowrap;
}

/* 大小 / 权限 / 时间 / 操作列内容都短，收紧左右留白，别让列与列之间空太大 */
.list-head > .size-col,
.list-head > .perm-col,
.list-head > .time-col,
.list-head > .more-col,
.list-row > .size-col,
.list-row > .perm-col,
.list-row > .time-col,
.list-row > .more-col {
  padding-right: 0.25rem;
  padding-left: 0.25rem;
}

/* 文件夹未计算大小前是按钮，字号和其余大小文字保持一致 */
.size-col :deep(.n-button) {
  font-size: 0.5625rem;
}

.size-btn {
  padding: 0.0625rem 0.3125rem;
  font-size: 0.625rem;
  color: var(--h-primary);
  cursor: pointer;
  background: transparent;
  border: 1px dashed var(--h-primary-border);
  border-radius: 0.25rem;
}

.size-btn:disabled {
  cursor: progress;
  opacity: 0.6;
}

.perm-col {
  width: 4rem;
  white-space: nowrap;
}

.perm-inner {
  display: flex;
  flex-direction: column;
  gap: 0.0625rem;
  line-height: 1.15;
}

.perm-mode {
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  font-variant-numeric: tabular-nums;
}

.perm-owner {
  font-size: 0.5rem;
  color: var(--h-text-dim);
  font-variant-numeric: tabular-nums;
  opacity: 0.8;
}

.perm-row {
  display: flex;
  gap: 0.5rem;
}

.perm-row > * {
  flex: 1;
}

.conflict-list {
  padding: 0.5rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text);
  word-break: break-all;
  background: var(--h-surface-2);
  border-radius: 0.375rem;
}

.choice-list {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
}

.choice-btn {
  display: flex;
  gap: 0.625rem;
  align-items: center;
  padding: 0.625rem 0.75rem;
  color: var(--h-text);
  text-align: left;
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.choice-btn:hover {
  background: var(--h-hover);
  border-color: var(--h-primary-border);
}

.choice-btn > svg {
  flex-shrink: 0;
  font-size: 1.25rem;
  color: var(--h-primary);
}

.choice-text {
  display: flex;
  flex-direction: column;
  gap: 0.125rem;
}

.choice-title {
  font-size: 0.8125rem;
}

.choice-desc {
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.choice-radio {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  margin-top: 0.75rem;
  font-size: 0.75rem;
  color: var(--h-text);
}

.choice-radio-label {
  flex-shrink: 0;
  margin-right: auto;
  white-space: nowrap;
}

.conflict-select {
  flex: 0 0 6.5rem;
  width: 6.5rem;
}

.props {
  display: flex;
  flex-direction: column;
  gap: 0.125rem;
}
.prop-row {
  display: flex;
  gap: 0.75rem;
  align-items: baseline;
  padding: 0.3125rem 0;
  border-bottom: 1px solid var(--h-border);
}

.prop-row:last-child {
  border-bottom: 0;
}

.prop-label {
  flex-shrink: 0;
  width: 5rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.prop-value {
  min-width: 0;
  font-size: 0.75rem;
  color: var(--h-text);
  word-break: break-all;
}

.prop-value.danger {
  color: var(--h-danger);
}

.time-col {
  width: 3.5rem;
  white-space: nowrap;
}

/* 次要列字号比文件名小一档：表头 10px、内容 9px */
.list-head .size-col,
.list-head .perm-col,
.list-head .time-col {
  font-size: 0.625rem;
}

.list-row .size-col,
.list-row .perm-col,
.list-row .time-col {
  font-size: 0.5625rem;
}

.row-actions {
  width: 5.5rem;
  text-align: right;
}

.row-actions-inner {
  display: flex;
  gap: 0.125rem;
  justify-content: flex-end;
}

.list-head > div,
.list-row > div {
  vertical-align: middle;
}

.row-btn {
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
  opacity: 0;
}

.list-row:hover .row-btn {
  opacity: 1;
}

.row-btn:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.row-btn.danger:hover {
  color: var(--h-danger);
  background: color-mix(in oklab, var(--h-danger) 14%, transparent);
}

/* ------------------------------- 网格 ------------------------------- */
.grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(7.5rem, 1fr));
  gap: 0.625rem;
}

.card {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
  align-items: center;
  padding: 0.875rem 0.5rem 0.625rem;
  text-align: center;
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.625rem;
  transition: all 0.12s ease;
}

.card:hover {
  border-color: var(--h-primary-border);
}

.card.selected {
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.card.drop-target {
  border-color: var(--h-primary);
  box-shadow: 0 0 0 1px var(--h-primary);
}

.card-check {
  position: absolute;
  top: 0.125rem;
  left: 0.125rem;
  z-index: 1;
}

.card-more {
  position: absolute;
  top: 0.125rem;
  right: 0.125rem;
  z-index: 2;
  opacity: 0;
  transition: opacity 0.15s ease;
}

.card:hover .card-more,
.card-more:focus-within {
  opacity: 1;
}

@container (max-width: 520px) {
  .card-more {
    opacity: 1;
  }
}

.card .check {
  width: 1rem;
  height: 1rem;
  margin: 0;
  cursor: pointer;
  accent-color: var(--h-primary);
  pointer-events: none;
}

.card-media {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 100%;
  aspect-ratio: 4 / 3;
  overflow: hidden;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.card-icon {
  font-size: 2.75rem;
  color: var(--h-primary);
  opacity: 0.85;
}

.card-thumb {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.card-name {
  display: flex;
  align-items: center;
  width: 100%;
  min-width: 0;
  font-size: 0.75rem;
  color: var(--h-text);
}

.card-name-text {
  flex: 1;
  min-width: 0;
}

.card-meta {
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

/* ------------------------------ 拖拽 / 上传 ------------------------------ */
.drop-mask {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  align-items: center;
  justify-content: center;
  font-size: 0.8125rem;
  color: var(--h-primary);
  pointer-events: none;
  background: color-mix(in oklab, var(--h-surface) 82%, transparent);
  border: 2px dashed var(--h-primary-border);
  border-radius: var(--h-radius);
}

.drop-icon {
  font-size: 2rem;
}

.modal-form {
  display: flex;
  flex-direction: column;
  gap: 0.625rem;
}

.form-tip {
  margin: 0;
  font-size: 0.625rem;
  line-height: 1.6;
  color: var(--h-text-dim);
}

.dialog-actions {
  display: flex;
  gap: 0.5rem;
  justify-content: flex-end;
}

@container (max-width: 42rem) {
  .bar > .path-area {
    flex: 1 1 100%;
  }

  .actions {
    justify-content: flex-end;
    width: 100%;
  }

  .subbar {
    flex-wrap: nowrap;
  }

  .search {
    flex: 1 1 100%;
  }

  .selection {
    flex-wrap: wrap;
    row-gap: 0.25rem;
  }

  /* 隐藏“权限 / 所属”列时同步去掉它占的网格轨道，否则最后会多出一条空列 */
  .list-head,
  .list-row {
    grid-template-columns: 2rem minmax(0, 1fr) 3rem 3.5rem 2.25rem;
  }

  .perm-col {
    display: none;
  }
}
</style>
