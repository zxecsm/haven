<script setup lang="ts">
import { onKeyStroke, useElementSize, useEventListener, useStorage } from '@vueuse/core';
import IconEllipsis from '~icons/lucide/ellipsis';
import IconFilm from '~icons/lucide/film';
import IconGlobe from '~icons/lucide/globe';
import IconHeart from '~icons/lucide/heart';
import IconHistory from '~icons/lucide/history';
import IconListMusic from '~icons/lucide/list-music';
import IconLock from '~icons/lucide/lock';
import IconMusic from '~icons/lucide/music';
import IconPanelLeft from '~icons/lucide/panel-left';
import IconPause from '~icons/lucide/pause';
import IconPlay from '~icons/lucide/play';
import IconPlus from '~icons/lucide/plus';
import IconUpload from '~icons/lucide/upload';
import {
  NButton,
  NCheckbox,
  NDropdown,
  NForm,
  NInput,
  NVirtualList,
  useMessage,
  type DropdownOption,
} from 'naive-ui';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { useDirtyForm } from '@/composables/useDirtyForm';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';

import { formatDuration, musicApi, parseLyrics, type MusicTrackSort } from '@/api/music';
import BackToTop from '@/components/BackToTop.vue';
import CatEmpty from '@/components/CatEmpty.vue';
import HavenLogo from '@/components/HavenLogo.vue';
import ImageViewer, { type ViewerImage } from '@/components/ImageViewer.vue';
import ListSkeleton from '@/components/ListSkeleton.vue';
import HighlightText from '@/components/HighlightText.vue';
import MarqueeText from '@/components/ui/MarqueeText.vue';
import SearchInput from '@/components/SearchInput.vue';
import SelectionBar from '@/components/SelectionBar.vue';
import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import ShareDialog from '@/components/ShareDialog.vue';
import TopProgress from '@/components/TopProgress.vue';
import VirtualList from '@/components/VirtualList.vue';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';
import MultiSelectButton from '@/components/ui/MultiSelectButton.vue';
import Select from '@/components/ui/Select.vue';
import TrashDialog from '@/components/ui/TrashDialog.vue';
import TrashIcon from '@/components/ui/TrashIcon.vue';
import type { TrashItem, TrashScrollPosition } from '@/components/ui/trash';
import { usePendingSet } from '@/composables/usePendingSet';
import { useVirtualScrollContainer } from '@/composables/useVirtualScrollContainer';
import { dangerOption, dividerOption } from '@/utils/dropdown';
import { APP_COMPACT_WIDTH } from '@/utils/layout';
import { BASE_FONT_SIZE } from '@/utils/rem';
import type {
  MusicDevice,
  MusicPlaybackState,
  MusicPlaylist,
  MusicRemoteCommand,
  MusicRepeat,
  MusicTrack,
  MusicVisibility,
} from '@/types/api';
import { useAuthStore } from '@/stores/auth';
import { useMusicHistoryStore } from '@/stores/musicHistory';
import { useRealtimeStore } from '@/stores/realtime';
import { useSettingsStore } from '@/stores/settings';
import { useTrackHudStore } from '@/stores/trackHud';
import { useVolumeHudStore } from '@/stores/volumeHud';
import { effectiveZ, useWindowStore } from '@/stores/window';
import { deviceLabel } from '@/utils/device';
import { imageFailed, markImageFailed } from '@/utils/imageError';
import { onMusicCommand, type MusicCommand } from '@/utils/musicCommands';
import { musicCoverThumb } from '@/utils/musicCover';
import { toPlayMode, usePlayModePref, useVolumePref } from '@/utils/musicPrefs';
import { createShuffleOrder, stepShuffleOrder, syncShuffleOrder } from '@/utils/musicShuffle';
import { useUploadStore } from '@/uploads/queue';
import PlayerBar from './components/PlayerBar.vue';
import PlayerPanel from './components/PlayerPanel.vue';
import TrackEditModal from './components/TrackEditModal.vue';

const auth = useAuthStore();
const trackHud = useTrackHudStore();
const volumeHud = useVolumeHudStore();
const musicHistory = useMusicHistoryStore();
const realtime = useRealtimeStore();
const settings = useSettingsStore();
const windows = useWindowStore();
const uploads = useUploadStore();
const message = useMessage();
const dialog = useSafeDialog();

function createDeviceId(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID();
  }
  return `device-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
}

// 每个音乐窗口实例独立生成设备标识，避免同标签页多开窗口或复制标签页时
// 多个窗口共享同一个 deviceId 导致远程命令被重复执行。
const deviceId = ref(createDeviceId());
/** 界面偏好按标签页保存，刷新后仍能保留当前视图/排序等状态 */
const tabStorageId = useStorage('haven:music:client-tab', createDeviceId(), sessionStorage);
const deviceName = useStorage('haven:music:device', deviceLabel());
const PLAYBACK_HEARTBEAT_MS = 5000;
const REMOTE_TICK_MS = 500;
/** 跟随远端时，超过该偏差直接硬同步，避免长期错位 */
const REMOTE_HARD_DRIFT_SECONDS = 1.2;
/** 跟随远端播放时，低于该偏差不校正，避免每次心跳都引起小幅抖动 */
const REMOTE_DRIFT_DEADBAND_SECONDS = 0.4;
/** 中等偏差只向服务端位置平滑靠拢，每次最多修正 20% */
const REMOTE_DRIFT_SMOOTH_FACTOR = 0.2;
/** 控制端发出 seek 后，目标端确认前忽略旧进度的保护时长 */
const REMOTE_SEEK_LOCK_MS = 2500;
/** 控制端调整远程音量/倍速/模式后，等待目标端回传确认的保护时长 */
const REMOTE_VALUE_LOCK_MS = 3000;
const REMOTE_VOLUME_DEBOUNCE_MS = 160;
const REMOTE_RATE_DEBOUNCE_MS = 120;

/** 远端进度锚点使用单调时钟，避免系统时间调整导致进度跳变 */
function remoteClockNow(): number {
  return typeof performance !== 'undefined' ? performance.now() : Date.now();
}
const deviceDisplayName = computed(() => {
  const suffix = deviceId.value.slice(0, 4);
  return deviceName.value.includes(suffix) ? deviceName.value : `${deviceName.value} · ${suffix}`;
});

/** 每个标签页独立保存 UI 状态，刷新后不丢失；播放设备身份则按窗口实例独立 */
function clientStorageKey(name: string): string {
  return `haven:music:${name}:${tabStorageId.value}`;
}

const userId = computed(() => auth.user?.id ?? '');
const historyEntries = computed(() => musicHistory.recent(userId.value));
const historyTracks = computed<MusicTrack[]>(() =>
  historyEntries.value.map((entry) => entry.track),
);
const historyPlayedAtById = computed(
  () => new Map(historyEntries.value.map((entry) => [entry.track.id, entry.playedAt])),
);

const tracks = ref<MusicTrack[]>([]);
const favoriteTracks = ref<MusicTrack[]>([]);
const favoritesLoaded = ref(false);
const playlists = ref<MusicPlaylist[]>([]);
const playlistPageSize = ref(100);
const playlistNextCursor = ref<string | null>(null);
const playlistLoadingMore = ref(false);
const currentPlaylistMeta = ref<MusicPlaylist | null>(null);
const publicPlaylists = ref<MusicPlaylist[]>([]);
const publicPlaylistPageSize = ref(50);
const publicPlaylistTotal = ref(0);
const publicPlaylistNextCursor = ref<string | null>(null);
const publicPlaylistLoadingMore = ref(false);
const favoritesTab = useStorage<'tracks' | 'playlists'>(
  clientStorageKey('favoritesTab'),
  'tracks',
  sessionStorage,
);
const favoritePlaylists = ref<MusicPlaylist[]>([]);
const favoritePlaylistPageSize = ref(50);
const favoritePlaylistTotal = ref(0);
const favoritePlaylistNextCursor = ref<string | null>(null);
const favoritePlaylistLoadingMore = ref(false);
const trashOpen = ref(false);
const trashTab = ref<'tracks' | 'playlists'>('tracks');
const trashLoading = ref(false);
const trashLoadingMore = ref(false);
const trashHasMore = ref(false);
const trashItems = ref<TrashItem[]>([]);
/** 回收站接口返回的完整数据，用于恢复时在本地重建，无需重新拉取列表 */
const trashTrackCache = new Map<string, MusicTrack>();
const trashPlaylistCache = new Map<string, MusicPlaylist>();
const trashTrackTotal = ref(0);
const trashPlaylistTotal = ref(0);
const trashTotal = computed(() =>
  trashTab.value === 'tracks' ? trashTrackTotal.value : trashPlaylistTotal.value,
);
const trashGrandTotal = computed(() => trashTrackTotal.value + trashPlaylistTotal.value);
const trashButtonTitle = computed(() =>
  trashGrandTotal.value > 0
    ? `回收站：歌曲 ${trashTrackTotal.value} 首，歌单 ${trashPlaylistTotal.value} 个`
    : '回收站',
);
const TRASH_PAGE_SIZE = 50;
let trashLoadSeq = 0;
const trashNextCursor = ref<string | null>(null);
const trashDialogRef = ref<{
  capturePosition: () => TrashScrollPosition;
  restorePosition: (position: TrashScrollPosition) => Promise<void>;
} | null>(null);
const playlistTracks = ref<MusicTrack[]>([]);
const publicPlaylistDetail = ref<MusicPlaylist | null>(null);
const publicPlaylistTracks = ref<MusicTrack[]>([]);
const view = useStorage<string>(clientStorageKey('view'), 'mine', sessionStorage);
/**
 * 「全部音乐」内部再分歌曲 / MV 两栏：侧栏不再增加导航项，
 * MV 复用同一套服务端分页和虚拟列表。
 */
const libraryTab = useStorage<'tracks' | 'mv'>(
  clientStorageKey('libraryTab'),
  'tracks',
  sessionStorage,
);
const search = ref('');
const searchText = ref('');
const sortKey = ref<MusicTrackSort>('recent');
const libraryPageSize = ref(100);
const libraryTotal = ref(0);
const libraryNextCursor = ref<string | null>(null);
const libraryLoadingMore = ref(false);
const mineTotal = ref(0);
const allTotal = ref(0);
const videoTotal = ref(0);
const favoriteTotal = ref(0);
const selectedTrackIds = ref<Set<string>>(new Set());
const selectionAnchor = ref<string | null>(null);
const trackSelecting = ref(false);
const draggingTrackIds = ref<string[]>([]);
const draggingPlaylistId = ref<string | null>(null);
const dropPlaylistId = ref<string | null>(null);
const dropPlaylistPosition = ref<'before' | 'after' | null>(null);
const dropTrackId = ref<string | null>(null);
const dropTrackPosition = ref<'before' | 'after' | null>(null);
const failedCovers = ref<Record<string, boolean>>({});
const trackListRef = ref<InstanceType<typeof NVirtualList> | null>(null);
const mvListRef = ref<InstanceType<typeof NVirtualList> | null>(null);
const propertyOpen = ref(false);
const propertyTrack = ref<MusicTrack | null>(null);
const coverPreviewOpen = ref(false);
const coverPreviewImages = ref<ViewerImage[]>([]);
const historyRemoveOpen = ref(false);
const historyRemoveTarget = ref<MusicTrack | null>(null);
const historyRemoveTrack = ref(false);
const historyRemoving = ref(false);
const historyBatchRemoveOpen = ref(false);
const historyBatchRemoveTrack = ref(false);
const historyBatchRemoving = ref(false);
const historyClearOpen = ref(false);
const loading = ref(false);
/** 搜索 / 排序 / 切换视图时单独刷新列表的加载态 */
const filterLoading = ref(false);
/** 音乐上传任务未结束时暂停实时刷新，避免整表重拉覆盖本地插入的歌曲 */
const uploadBusy = computed(() =>
  uploads.tasks.some(
    (task) => task.target === 'music' && (task.status === 'queued' || task.status === 'uploading'),
  ),
);
const uploadDialog = ref(false);
const uploadPlaylistId = ref('');
const uploadFiles = ref<File[]>([]);
const uploadPlaylistOptions = computed(() => [
  { label: '不加入歌单', value: '' },
  ...playlists.value.map((playlist) => ({
    label: playlist.name,
    value: playlist.id,
  })),
]);
const uploadFileSummary = computed(() => {
  const files = uploadFiles.value;
  if (files.length === 0) return '未选择文件';
  if (files.length === 1) return files[0]?.name ?? '已选择 1 个文件';
  return `已选择 ${files.length} 个文件`;
});
/** 行内收藏 / 歌单操作按 id 记录进行中状态 */
const trackPending = usePendingSet<string>();
const removeTrackPending = usePendingSet<string>();
const playlistPending = usePendingSet<string>();
const batchFavoriteBusy = ref(false);
const batchTrackBusy = ref(false);
const batchPlaylistBusy = ref(false);
const trashBusy = ref(false);
const addPlaylistBusy = ref('');
const playlistVisibilityBusy = ref(false);

const current = ref<MusicTrack | null>(null);
const queue = ref<MusicTrack[]>([]);
/** 本次随机会话的播放顺序，只在当前播放端内存中维护，不对应服务端队列顺序 */
const shuffleOrder = ref<string[]>([]);
const audio = ref<HTMLAudioElement>();
const playing = ref(false);
/** 正在缓冲：已经发出播放指令，但浏览器还没攒够可以出声的数据 */
const buffering = ref(false);
const currentTime = ref(0);
const duration = ref(0);
/** 音量和播放模式跨窗口持久化；倍速等其余播放状态仍按窗口存 sessionStorage */
const volume = useVolumePref();
const playModePref = usePlayModePref();
const playbackRate = useStorage(clientStorageKey('rate'), 1, sessionStorage);
const initialPlayMode = playModePref.value;
const repeat = ref<MusicRepeat>(initialPlayMode === 'one' ? 'one' : 'all');
const shuffle = ref(initialPlayMode === 'shuffle');
const uploadVisibility = useStorage<MusicVisibility>('haven:music:uploadVisibility', 'private');
const lastTrackId = useStorage(clientStorageKey('last'), '', sessionStorage);
/** 服务端共享播放状态是否已拉到：未拉到前不能用当前歌单的歌曲顶替正在播放 */
const playbackReady = ref(false);
let pendingPanelAutoplay = false;
let pendingPlayAfterReady = false;

const lyricsText = ref('');
const lyricsLines = ref<Array<{ time: number; text: string; translation: string }>>([]);
let currentSeq = 0;
let historyPlaySeq = 0;

const activeDeviceId = ref('');
const activeDeviceName = ref('');
const remotePlaying = ref(false);
const remoteAnchor = ref({ position: 0, at: 0, playing: false });
const pendingSeek = ref<number | null>(null);
let pushTimer: ReturnType<typeof setTimeout> | null = null;
let filterLoadSeq = 0;
let libraryLoadSeq = 0;
let publicPlaylistLoadSeq = 0;
let favoritesLoadSeq = 0;
let fullLoadSeq = 0;
let syncTimer: ReturnType<typeof setInterval> | null = null;
let remoteTickTimer: ReturnType<typeof setInterval> | null = null;
let deviceUpdateTimer: ReturnType<typeof setTimeout> | null = null;
let remoteSeekTimer: ReturnType<typeof setTimeout> | null = null;
let remoteVolumeTimer: ReturnType<typeof setTimeout> | null = null;
let remoteRateTimer: ReturnType<typeof setTimeout> | null = null;
let remoteApplySeq = 0;
/** 控制端乐观 seek：目标端确认前保持用户拖到的位置，避免被旧心跳拉回 */
let remoteSeekPending: { position: number; until: number } | null = null;
/** 控制端乐观调整远程音量/倍速/模式：目标端确认前忽略尚未更新的设备广播或旧播放状态 */
let remoteVolumePending: { value: number; until: number } | null = null;
let remoteRatePending: { value: number; until: number } | null = null;
let remotePlayModePending: {
  repeat: 'off' | 'all' | 'one';
  shuffle: boolean;
  until: number;
} | null = null;
let remoteDragging = false;
/** 丢弃晚到的旧播放状态（HTTP 响应可能晚于 WS 推送） */
let lastAppliedPlaybackAt = 0;
let libraryReloadTimer: ReturnType<typeof setTimeout> | null = null;
let deferredRealtimeTimer: ReturnType<typeof setTimeout> | null = null;
let pendingLibraryReload = false;
let pendingPlaylistsRefresh = false;
let hasOpenedRealtime = false;
let musicCommandOff: (() => void) | null = null;
let suppressPush = false;
/** 本地增删改后短暂忽略自己触发的实时刷新，避免整表重拉覆盖本地结果；期间错过的其它事件会延后补拉 */
let suppressRealtimeUntil = 0;

function realtimeBlocked(): boolean {
  return uploadBusy.value || Date.now() < suppressRealtimeUntil;
}

function scheduleDeferredRealtimeFlush(): void {
  if (!pendingLibraryReload && !pendingPlaylistsRefresh) return;
  if (deferredRealtimeTimer) return;
  const wait = uploadBusy.value ? 500 : Math.max(50, suppressRealtimeUntil - Date.now());
  deferredRealtimeTimer = setTimeout(() => {
    deferredRealtimeTimer = null;
    if (realtimeBlocked()) {
      scheduleDeferredRealtimeFlush();
      return;
    }
    const doLibrary = pendingLibraryReload;
    const doPlaylists = pendingPlaylistsRefresh;
    pendingLibraryReload = false;
    pendingPlaylistsRefresh = false;
    if (doPlaylists) {
      void refreshPlaylists().catch((error) => message.error((error as Error).message));
    }
    if (doLibrary) {
      void load().catch((error) => message.error((error as Error).message));
    }
  }, wait);
}

function markSelfWrite(): void {
  suppressRealtimeUntil = Date.now() + 2000;
  if (libraryReloadTimer) {
    clearTimeout(libraryReloadTimer);
    libraryReloadTimer = null;
  }
  scheduleDeferredRealtimeFlush();
}

const devices = ref<MusicDevice[]>([]);
const remoteTargetId = ref('');
const remoteTargetName = ref('');
const remoteTargetVolume = ref(0.8);
const remoteTargetRate = ref(1);

const isActiveDevice = computed(
  () => !activeDeviceId.value || activeDeviceId.value === deviceId.value,
);
const isRemoteControlling = computed(
  () => Boolean(remoteTargetId.value) && remoteTargetId.value !== deviceId.value,
);
const hasLocalPlayback = computed(
  () => isActiveDevice.value || (!isRemoteControlling.value && playing.value),
);
const remoteVolume = computed(() =>
  isRemoteControlling.value ? remoteTargetVolume.value : volume.value,
);
const remoteRate = computed(() =>
  isRemoteControlling.value ? remoteTargetRate.value : playbackRate.value,
);
const displayPlaying = computed(() =>
  isRemoteControlling.value ? remotePlaying.value : playing.value,
);

/** 进入随机模式时重新生成随机顺序；退出时直接丢弃，下次进入再生成新的 */
function resetShuffleOrder(): void {
  if (!shuffle.value) {
    shuffleOrder.value = [];
    return;
  }
  shuffleOrder.value = createShuffleOrder(
    queue.value.map((track) => track.id),
    current.value?.id ?? null,
  );
}

/** 队列运行时增删歌曲后同步随机顺序：移除失效项，新增项随机插入 */
function reconcileShuffleOrder(): void {
  if (!shuffle.value) {
    shuffleOrder.value = [];
    return;
  }
  const ids = queue.value.map((track) => track.id);
  shuffleOrder.value =
    shuffleOrder.value.length > 0
      ? syncShuffleOrder(shuffleOrder.value, ids, current.value?.id ?? null)
      : createShuffleOrder(ids, current.value?.id ?? null);
}

watch(shuffle, (enabled) => {
  if (enabled) resetShuffleOrder();
  else shuffleOrder.value = [];
});

/** 本机作为播放端时，随机模式下队列面板按实际随机顺序展示 */
const displayQueue = computed(() => {
  if (!shuffle.value || !isActiveDevice.value || shuffleOrder.value.length === 0) {
    return queue.value;
  }
  const byId = new Map(queue.value.map((track) => [track.id, track]));
  const ordered = shuffleOrder.value
    .map((id) => byId.get(id))
    .filter((track): track is MusicTrack => Boolean(track));
  const seen = new Set(ordered.map((track) => track.id));
  return [...ordered, ...queue.value.filter((track) => !seen.has(track.id))];
});

const panelOpen = ref(false);
const editOpen = ref(false);
const editTrack = ref<MusicTrack | null>(null);

const playlistDialog = ref(false);
const editingPlaylist = ref<MusicPlaylist | null>(null);
const playlistName = ref('');
const playlistSaving = ref(false);
const playlistVisibility = ref<MusicVisibility>('private');
const selectedPlaylistIds = ref<Set<string>>(new Set());
const playlistSelectionAnchor = ref<string | null>(null);
const playlistSelecting = ref(false);
const shareOpen = ref(false);
const sharePlaylist = ref<MusicPlaylist | null>(null);
const playlistVisibilityOptions = [
  { label: '私密', value: 'private' },
  { label: '公开', value: 'public' },
];

const playlistGuard = useDirtyForm(
  () => [playlistName.value, playlistVisibility.value],
  () => {
    playlistDialog.value = false;
  },
  '歌单内容已经修改，关闭后不会保留。',
);
const { closeNow: closePlaylistNow, confirmMaskClose: confirmPlaylistMask } = playlistGuard;
const playlistBatchVisibilityOptions: DropdownOption[] = [
  { label: '设为公开', key: 'public' },
  { label: '设为私密', key: 'private' },
];
const trackBatchVisibilityOptions: DropdownOption[] = [
  { label: '设为公开', key: 'public' },
  { label: '设为私密', key: 'private' },
];
const SORT_OPTIONS = [
  { label: '默认排序', value: 'recent' },
  { label: '标题 A-Z', value: 'title' },
  { label: '歌手 A-Z', value: 'artist' },
  { label: '专辑 A-Z', value: 'album' },
];
const addDialog = ref(false);
const addTrackIds = ref<string[]>([]);

const fileInput = ref<HTMLInputElement>();
const root = ref<HTMLElement>();
const { width } = useElementSize(root);
const compact = computed(() => width.value > 0 && width.value < APP_COMPACT_WIDTH);
const sidebarOpen = ref(false);

/** 虚拟列表行高：与原有行高一致，按界面缩放取整，避免半像素抖动 */
const playlistRowSize = computed(() => Math.round(2.25 * BASE_FONT_SIZE * settings.scale));
/** 列表底部留白移入滚动内容内部，滚动条贴面板底部 */
const contentBottomInset = computed(() => Math.round(0.75 * BASE_FONT_SIZE * settings.scale));
const sidebarBottomInset = computed(() => Math.round(0.5 * BASE_FONT_SIZE * settings.scale));
/** 与 .public-playlist 行高保持一致，按缩放取整后通过样式变量同步 */
const publicPlaylistRowSize = computed(() => Math.round(3 * BASE_FONT_SIZE * settings.scale));
/** 「加入歌单」弹窗按列表长度收缩，超过上限后滚动 */
const addPlaylistListHeight = computed(
  () => `min(${playlists.value.length * playlistRowSize.value}px, 45vh, 22rem)`,
);
const trackRowSize = computed(() => Math.round(3 * BASE_FONT_SIZE * settings.scale));
/** MV 网格：按容器宽度算列数，行高固定后交给 NVirtualList 做行虚拟化 */
const mvHostRef = ref<HTMLElement | null>(null);
const { width: mvHostWidth } = useElementSize(mvHostRef);
const MV_INSET_X_REM = 0.75;
const SCROLLBAR_TRACK_REM = 0.5;
const mvGap = computed(() => Math.round(0.75 * BASE_FONT_SIZE * settings.scale));
const mvCardMin = computed(() => Math.round(12 * BASE_FONT_SIZE * settings.scale));
const mvAvailableWidth = computed(() =>
  Math.max(
    0,
    mvHostWidth.value -
      Math.round(MV_INSET_X_REM * BASE_FONT_SIZE * settings.scale) * 2 -
      Math.round(SCROLLBAR_TRACK_REM * BASE_FONT_SIZE * settings.scale),
  ),
);
const mvColumns = computed(() => {
  if (mvHostWidth.value <= 0) return 2;
  return Math.max(
    1,
    Math.floor((mvAvailableWidth.value + mvGap.value) / (mvCardMin.value + mvGap.value)),
  );
});
const mvCardWidth = computed(() => {
  if (mvHostWidth.value <= 0) return mvCardMin.value;
  const totalGap = (mvColumns.value - 1) * mvGap.value;
  return Math.max(0, (mvAvailableWidth.value - totalGap) / mvColumns.value);
});
/**
 * 行高估算：封面 16:9 + 封面与信息间距 0.375rem + 标题 / 副标题两行（按约 1.32 倍行高）
 * + 行底间距 mvGap。实际行高交给 item-resizable 测量兜底，这里尽量贴近以减少首屏修正。
 */
const mvRowSize = computed(() =>
  Math.round((mvCardWidth.value * 9) / 16 + 2.9375 * BASE_FONT_SIZE * settings.scale + mvGap.value),
);
interface MvRow {
  key: string;
  items: MusicTrack[];
}
const mvRows = computed<MvRow[]>(() => {
  const columns = mvColumns.value;
  const rows: MvRow[] = [];
  for (let index = 0; index < tracks.value.length; index += columns) {
    const items = tracks.value.slice(index, index + columns);
    rows.push({ key: items[0]!.id, items });
  }
  return rows;
});
const playlistListRef = ref<InstanceType<typeof NVirtualList> | null>(null);
const publicPlaylistListRef = ref<InstanceType<typeof NVirtualList> | null>(null);
const favoritePlaylistListRef = ref<InstanceType<typeof NVirtualList> | null>(null);
const trackScrollContainer = useVirtualScrollContainer(trackListRef);
const mvScrollContainer = useVirtualScrollContainer(mvListRef);
const playlistScrollContainer = useVirtualScrollContainer(playlistListRef);
const publicPlaylistScrollContainer = useVirtualScrollContainer(publicPlaylistListRef);
const favoritePlaylistScrollContainer = useVirtualScrollContainer(favoritePlaylistListRef);

/** 刷新列表前记录滚动位置，写回时不会被新内容拉回顶部 */
function captureScrollTop(instance: InstanceType<typeof NVirtualList> | null): number {
  return instance?.getScrollContainer()?.scrollTop ?? 0;
}

async function restoreScrollTop(
  instance: InstanceType<typeof NVirtualList> | null,
  top: number,
): Promise<void> {
  if (top <= 0) return;
  await nextTick();
  const element = instance?.getScrollContainer();
  if (!element) return;
  element.scrollTop = Math.min(top, Math.max(0, element.scrollHeight - element.clientHeight));
}

const currentPlaylistId = computed(() =>
  view.value.startsWith('playlist:') ? view.value.slice('playlist:'.length) : '',
);
const currentPublicPlaylistId = computed(() =>
  view.value.startsWith('public-playlist:') ? view.value.slice('public-playlist:'.length) : '',
);
const serverManagedView = computed(() => view.value === 'mine' || view.value === 'all');
const paginatedView = computed(() => view.value === 'mine' || view.value === 'all');
/** 「全部音乐」切到 MV 栏：查询带 hasVideo，按歌曲创建时间倒序 */
const mvMode = computed(() => view.value === 'all' && libraryTab.value === 'mv');
const effectiveSort = computed<MusicTrackSort>(() => (mvMode.value ? 'created' : sortKey.value));
/** 是否属于自己的曲目：自己的歌在列表中无需再标注上传者 */
const isOwnTrack = (track: MusicTrack): boolean => track.ownerId === auth.user?.id;
const canEditTrack = (track: MusicTrack): boolean => isOwnTrack(track);
const canDeleteTrack = (track: MusicTrack): boolean => canEditTrack(track);

const visibleTracks = computed(() => {
  if (serverManagedView.value) {
    return tracks.value;
  }

  const base =
    view.value === 'favorites'
      ? favoriteTracks.value
      : view.value === 'history'
        ? historyTracks.value
        : currentPlaylistId.value
          ? playlistTracks.value
          : publicPlaylistTracks.value;
  const needle = search.value.trim().toLowerCase();
  const list = needle
    ? base.filter((track) =>
        [track.title, track.artist, track.album, track.ownerName].some((value) =>
          value.toLowerCase().includes(needle),
        ),
      )
    : base;

  if (sortKey.value === 'recent') return list;

  return [...list].sort((a, b) => {
    if (sortKey.value === 'title') {
      return a.title.localeCompare(b.title, 'zh-CN');
    }
    if (sortKey.value === 'artist') {
      return a.artist.localeCompare(b.artist, 'zh-CN') || a.title.localeCompare(b.title, 'zh-CN');
    }
    return a.album.localeCompare(b.album, 'zh-CN') || a.title.localeCompare(b.title, 'zh-CN');
  });
});

const selectedCount = computed(() => selectedTrackIds.value.size);
const allSelectedTracks = computed(
  () =>
    visibleTracks.value.length > 0 &&
    visibleTracks.value.every((track) => selectedTrackIds.value.has(track.id)),
);
const allSelectedFavorite = computed(
  () => selectedTracks.value.length > 0 && selectedTracks.value.every((track) => track.favorite),
);
const batchMoreOptions = computed<DropdownOption[]>(() => {
  const options: DropdownOption[] = [];
  if (currentPlaylistId.value) options.push({ label: '从歌单移除', key: 'remove' });
  if (view.value === 'history') {
    options.push(dangerOption('删除历史记录', 'history-remove'));
  } else if (canBatchDelete.value) {
    if (options.length > 0) options.push(dividerOption('divider-batch-delete'));
    options.push(dangerOption('删除', 'delete'));
  }
  return options;
});
const listRefreshing = computed(
  () =>
    (loading.value ||
      filterLoading.value ||
      libraryLoadingMore.value ||
      playlistLoadingMore.value ||
      publicPlaylistLoadingMore.value ||
      favoritePlaylistLoadingMore.value) &&
    (visibleTracks.value.length > 0 ||
      publicPlaylists.value.length > 0 ||
      favoritePlaylists.value.length > 0),
);
const selectedTracks = computed(() =>
  visibleTracks.value.filter((track) => selectedTrackIds.value.has(track.id)),
);

/** 按当前展示顺序收集选中的歌曲 ID */
function selectedOrderedTrackIds(): string[] {
  const ordered = selectedTracks.value.map((track) => track.id);
  const seen = new Set(ordered);
  for (const id of selectedTrackIds.value) {
    if (!seen.has(id)) {
      seen.add(id);
      ordered.push(id);
    }
  }
  return ordered;
}

/** 按当前展示顺序收集选中的歌单 ID */
function selectedOrderedPlaylistIds(): string[] {
  const ordered = playlists.value
    .filter((playlist) => selectedPlaylistIds.value.has(playlist.id))
    .map((playlist) => playlist.id);
  const seen = new Set(ordered);
  for (const id of selectedPlaylistIds.value) {
    if (!seen.has(id)) {
      seen.add(id);
      ordered.push(id);
    }
  }
  return ordered;
}

const selectedPlaylistCount = computed(() => selectedPlaylistIds.value.size);
const allPlaylistsSelected = computed(
  () =>
    playlists.value.length > 0 &&
    playlists.value.every((playlist) => selectedPlaylistIds.value.has(playlist.id)),
);
const canBatchDelete = computed(
  () => selectedTracks.value.length > 0 && selectedTracks.value.every(canDeleteTrack),
);
const manualPlaylistOrder = computed(
  () => Boolean(currentPlaylistId.value) && sortKey.value === 'recent',
);

const propertyRows = computed<Array<{ label: string; value: string }>>(() => {
  const track = propertyTrack.value;
  if (!track) return [];
  const owner =
    track.ownerName && track.ownerUsername && track.ownerName !== track.ownerUsername
      ? `${track.ownerName} (@${track.ownerUsername})`
      : track.ownerName || track.ownerUsername || '未知用户';
  return [
    { label: '歌曲标题', value: track.title || '未命名歌曲' },
    { label: '歌手', value: track.artist || '未知歌手' },
    { label: '专辑', value: track.album || '未填写' },
    { label: '时长', value: formatDuration(track.duration) },
    { label: '文件大小', value: formatBytes(track.size) },
    { label: '可见性', value: track.visibility === 'public' ? '公开' : '私密' },
    { label: '上传者', value: owner },
    { label: '添加时间', value: formatDateTime(track.createdAt) },
    { label: '歌词', value: track.hasLyrics ? '已添加' : '无' },
    { label: 'MV', value: track.hasVideo ? `已上传（${formatBytes(track.videoSize)}）` : '无' },
    { label: '收藏状态', value: track.favorite ? '已收藏' : '未收藏' },
    { label: '歌曲 ID', value: track.id },
  ];
});

function formatBytes(bytes: number): string {
  if (!bytes || bytes < 0) return '—';
  const units = ['B', 'KB', 'MB', 'GB'];
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit += 1;
  }
  return `${value.toFixed(unit === 0 ? 0 : 1)} ${units[unit]}`;
}

function formatDateTime(value: number): string {
  if (!value) return '—';
  return new Date(value).toLocaleString('zh-CN', { hour12: false });
}

function trackSubtitle(track: MusicTrack): string {
  const parts = [track.artist || '未知歌手'];
  if (!isOwnTrack(track)) {
    parts.push(track.ownerName || track.ownerUsername || '未知用户');
  }
  return parts.join(' · ');
}

function formatHistoryTime(ms: number): string {
  return new Date(ms).toLocaleString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  });
}

function historyTimeText(trackId: string): string {
  const playedAt = historyPlayedAtById.value.get(trackId);
  return playedAt ? formatHistoryTime(playedAt) : '';
}

/** 当前正在展示的曲目列表实例：普通视图是行列表，MV 栏是网格列表 */
function activeTrackList(): InstanceType<typeof NVirtualList> | null {
  return mvMode.value ? mvListRef.value : trackListRef.value;
}

function resetTrackScroll(): void {
  const reset = (): void => {
    const element = activeTrackList()?.getScrollContainer();
    if (element) element.scrollTop = 0;
  };
  reset();
  void nextTick(reset);
}

function trackMenuOptions(track: MusicTrack): DropdownOption[] {
  const options: DropdownOption[] = [];
  if (track.hasVideo) options.push({ label: '播放 MV', key: 'play-video' });
  if (canEditTrack(track)) {
    options.push({ label: track.hasVideo ? '更换 MV' : '上传 MV', key: 'video' });
  }
  if (canEditTrack(track)) options.push({ label: '编辑歌曲', key: 'edit' });
  if (track.visibility === 'public' && track.ownerId !== auth.user?.id) {
    options.push({ label: '保存到我的音乐', key: 'save' });
  }
  if (currentPlaylistId.value) options.push({ label: '从歌单移除', key: 'remove' });
  if (view.value === 'favorites' && track.favorite) {
    options.push({ label: '取消收藏', key: 'unfavorite' });
  }
  options.push({ label: '添加到歌单', key: 'add-playlist' });
  options.push({ label: '下载歌曲', key: 'download' });
  options.push({ label: '查看属性', key: 'properties' });
  if (view.value === 'history') {
    options.push({ type: 'divider', key: 'divider-history' });
    options.push(dangerOption('删除历史记录', 'history-remove'));
  } else if (canDeleteTrack(track)) {
    options.push({ type: 'divider', key: 'divider' });
    options.push(dangerOption('删除歌曲', 'delete'));
  }
  return options;
}

function onTrackMenuSelect(track: MusicTrack, key: string): void {
  if (key === 'play-video') {
    openVideoWindow(track);
  } else if (key === 'video') {
    openEdit(track);
  } else if (key === 'edit') {
    openEdit(track);
  } else if (key === 'save') {
    void savePublicTrack(track);
  } else if (key === 'remove') {
    void removeFromCurrentPlaylist(track);
  } else if (key === 'unfavorite') {
    void toggleFavorite(track);
  } else if (key === 'add-playlist') {
    openAddToPlaylist(track);
  } else if (key === 'download') {
    void downloadTrack(track);
  } else if (key === 'properties') {
    openProperties(track);
  } else if (key === 'history-remove') {
    openHistoryRemove(track);
  } else if (key === 'delete') {
    deleteTrack(track);
  }
}

async function savePublicTrack(track: MusicTrack): Promise<void> {
  try {
    const saved = await musicApi.saveTrack(track.id);
    message.success(`已保存《${saved.title}》到我的音乐`);
    await loadCounts();
  } catch (error) {
    message.error((error as Error).message);
  }
}

function openProperties(track: MusicTrack): void {
  propertyTrack.value = track;
  propertyOpen.value = true;
}

async function downloadTrack(track: MusicTrack): Promise<void> {
  try {
    const response = await fetch(track.streamUrl, { credentials: 'same-origin' });
    if (!response.ok) throw new Error('下载失败，请稍后重试');
    const blob = await response.blob();
    const url = URL.createObjectURL(blob);
    const link = document.createElement('a');
    link.href = url;
    link.download = musicDownloadFilename(track, response);
    document.body.appendChild(link);
    link.click();
    link.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  } catch (error) {
    message.error((error as Error).message || '下载失败');
  }
}

function musicDownloadFilename(track: MusicTrack, response: Response): string {
  const disposition = response.headers.get('Content-Disposition') || '';
  const match = /filename\*?=(?:UTF-8'')?([^;]+)/i.exec(disposition);
  if (match?.[1]) {
    try {
      return decodeURIComponent(match[1].trim().replace(/^"|"$/g, ''));
    } catch {
      // 忽略无法解码的文件名，继续走下方兜底
    }
  }
  const mime = ((response.headers.get('Content-Type') || '').split(';')[0] || '')
    .trim()
    .toLowerCase();
  const extMap: Record<string, string> = {
    'audio/mpeg': '.mp3',
    'audio/mp3': '.mp3',
    'audio/flac': '.flac',
    'audio/x-flac': '.flac',
    'audio/wav': '.wav',
    'audio/x-wav': '.wav',
    'audio/wave': '.wav',
    'audio/ogg': '.ogg',
    'audio/aac': '.aac',
    'audio/mp4': '.m4a',
    'audio/x-m4a': '.m4a',
    'audio/webm': '.webm',
    'audio/opus': '.opus',
    'audio/ape': '.ape',
    'audio/x-ape': '.ape',
  };
  const base = (track.title || '未命名歌曲').replace(/[\\/:*?"<>|]+/g, '_').trim() || '未命名歌曲';
  return base + (extMap[mime] || '');
}

function openCoverPreview(track: MusicTrack | null): void {
  if (!track?.coverUrl) return;
  // 属性弹窗是挂在 body 上的模态层，会盖住应用内的图片预览，预览前先把它关掉
  propertyOpen.value = false;
  coverPreviewImages.value = [
    {
      src: track.coverUrl,
      name: track.title || '封面',
      downloadUrl: track.coverUrl,
    },
  ];
  coverPreviewOpen.value = true;
}

const favoriteCount = computed(() => favoriteTotal.value + favoritePlaylistTotal.value);
const mineCount = computed(() => mineTotal.value);
const allCount = computed(() => allTotal.value);
const visiblePublicPlaylists = computed(() => publicPlaylists.value);
const visibleFavoritePlaylists = computed(() => favoritePlaylists.value);

const searchPlaceholder = computed(() => {
  if (view.value === 'public') return '搜索公开歌单、用户…';
  if (view.value === 'favorites' && favoritesTab.value === 'playlists') return '搜索收藏的歌单…';
  if (view.value === 'all') return '搜索我的音乐和公开音乐…';
  if (view.value === 'history') return '搜索播放历史…';
  if (currentPlaylistId.value || currentPublicPlaylistId.value) return '搜索歌单内歌曲…';
  return '搜索歌曲、歌手、专辑、用户…';
});

function onCoverError(id: string): void {
  failedCovers.value = { ...failedCovers.value, [id]: true };
}

function submitSearch(): void {
  search.value = searchText.value.trim();
  clearTrackSelection();
}

function clearTrackSelection(): void {
  selectionAnchor.value = null;
  if (selectedTrackIds.value.size > 0) selectedTrackIds.value = new Set();
}

function toggleTrackSelectMode(): void {
  trackSelecting.value = !trackSelecting.value;
  if (trackSelecting.value) {
    resetDragState();
    exitPlaylistSelectMode();
  } else clearTrackSelection();
}

function exitTrackSelectMode(): void {
  if (!trackSelecting.value) return;
  clearTrackSelection();
  trackSelecting.value = false;
}

function toggleTrackSelect(id: string): void {
  const next = new Set(selectedTrackIds.value);
  if (next.has(id)) {
    next.delete(id);
    selectionAnchor.value = id;
    selectedTrackIds.value = next;
    return;
  }
  next.add(id);
  selectedTrackIds.value = next;
  selectionAnchor.value = id;
}

function selectTrackRange(id: string): void {
  const list = visibleTracks.value.map((track) => track.id);
  const to = list.indexOf(id);
  if (to < 0) return;
  const anchor = selectionAnchor.value;
  const from = anchor ? list.indexOf(anchor) : -1;
  if (from < 0) {
    selectedTrackIds.value = new Set([id]);
    selectionAnchor.value = id;
    return;
  }
  const start = Math.min(from, to);
  const end = Math.max(from, to);
  selectedTrackIds.value = new Set(list.slice(start, end + 1));
  selectionAnchor.value = id;
}

function onTrackPick(track: MusicTrack, event: MouseEvent): void {
  if (event.shiftKey) {
    event.preventDefault();
    selectTrackRange(track.id);
    return;
  }
  toggleTrackSelect(track.id);
}

function onTrackRowClick(track: MusicTrack, event: MouseEvent): void {
  if (!trackSelecting.value) {
    playTrack(track);
    return;
  }
  if (event.shiftKey) {
    event.preventDefault();
    selectTrackRange(track.id);
    return;
  }
  toggleTrackSelect(track.id);
}

function onTrackCoverClick(track: MusicTrack, event: MouseEvent): void {
  if (trackSelecting.value) {
    onTrackRowClick(track, event);
    return;
  }
  openProperties(track);
}

/** 触摸端长按歌曲：仅在已进入多选且存在选中项时从锚点做区间选择 */
function onTrackLongPress(track: MusicTrack): void {
  if (!trackSelecting.value || selectedTrackIds.value.size === 0 || !selectionAnchor.value) return;
  if (selectedTrackIds.value.has(track.id)) {
    selectionAnchor.value = track.id;
    return;
  }
  selectTrackRange(track.id);
}

function toggleSelectAllTracks(): void {
  if (
    visibleTracks.value.length > 0 &&
    visibleTracks.value.every((track) => selectedTrackIds.value.has(track.id))
  ) {
    clearTrackSelection();
    return;
  }
  const ids = visibleTracks.value.map((track) => track.id);
  selectedTrackIds.value = new Set(ids);
  selectionAnchor.value = ids[0] ?? null;
}

watch([() => view.value, () => favoritesTab.value, sortKey, search, libraryTab], async () => {
  clearTrackSelection();
  resetTrackScroll();

  const seq = ++filterLoadSeq;
  if (view.value === 'history') {
    filterLoading.value = false;
    return;
  }
  filterLoading.value = true;
  try {
    if (serverManagedView.value) {
      libraryNextCursor.value = null;
      await loadServerTracks({ reset: true });
    } else if (view.value === 'public') {
      publicPlaylistNextCursor.value = null;
      await loadPublicPlaylists({ reset: true });
    } else if (view.value === 'favorites' && favoritesTab.value === 'playlists') {
      favoritePlaylistNextCursor.value = null;
      await loadFavoritePlaylists({ reset: true });
    } else if (
      view.value === 'favorites' &&
      favoritesTab.value === 'tracks' &&
      (!favoritesLoaded.value || (favoriteTracks.value.length === 0 && favoriteTotal.value > 0))
    ) {
      // 在歌单里收藏过歌曲后，已加载过的收藏缓存可能仍是空的；进入收藏页时兜底拉取一次
      await loadFavorites();
    }
  } catch (error) {
    if (seq === filterLoadSeq) message.error((error as Error).message);
  } finally {
    if (seq === filterLoadSeq) filterLoading.value = false;
  }
});

/** 音乐库滚动到底部时继续拉取 */
function onTrackListScroll(event: Event): void {
  if (!serverManagedView.value) return;
  const el = event.target as HTMLElement | null;
  if (!el || !libraryNextCursor.value || loading.value || libraryLoadingMore.value) return;
  if (el.scrollTop + el.clientHeight < el.scrollHeight - trackRowSize.value * 4) return;
  void loadMoreServerTracks();
}

/** MV 网格滚动到底部时继续拉取，阈值按网格行高算 */
function onMvListScroll(event: Event): void {
  const el = event.target as HTMLElement | null;
  if (!el || !libraryNextCursor.value || loading.value || libraryLoadingMore.value) return;
  if (el.scrollTop + el.clientHeight < el.scrollHeight - mvRowSize.value * 2) return;
  void loadMoreServerTracks();
}

function selectLibraryTab(tab: 'tracks' | 'mv'): void {
  if (libraryTab.value === tab) return;
  libraryTab.value = tab;
}

async function loadMoreServerTracks(): Promise<void> {
  const cursor = libraryNextCursor.value;
  if (!cursor || loading.value || libraryLoadingMore.value) return;

  const seq = libraryLoadSeq;
  libraryLoadingMore.value = true;
  try {
    const page = await musicApi.list(view.value as 'mine' | 'all', {
      q: search.value.trim() || undefined,
      pageSize: libraryPageSize.value,
      sort: effectiveSort.value,
      hasVideo: mvMode.value || undefined,
      cursor,
    });
    if (seq !== libraryLoadSeq) return;
    const known = new Set(tracks.value.map((track) => track.id));
    tracks.value = [...tracks.value, ...page.items.filter((track) => !known.has(track.id))];
    libraryTotal.value = page.total;
    libraryNextCursor.value = page.nextCursor;
  } catch (error) {
    if (seq === libraryLoadSeq) message.error((error as Error).message);
  } finally {
    libraryLoadingMore.value = false;
  }
}

/** 合并歌单页，按 id 去重，避免续页时因排序变化重复插入 */
function mergePlaylists(existing: MusicPlaylist[], incoming: MusicPlaylist[]): MusicPlaylist[] {
  if (incoming.length === 0) return existing;
  const known = new Set(existing.map((playlist) => playlist.id));
  return [...existing, ...incoming.filter((playlist) => !known.has(playlist.id))];
}

/**
 * 载入我的歌单。
 * - reset=true：重新从第一页开始
 * - reset=false：按当前已加载深度重载（排序/拖拽后保持滚动位置与游标一致）
 */
let playlistLoadSeq = 0;

async function loadPlaylists(options: { reset?: boolean } = {}): Promise<void> {
  const reset = options.reset ?? true;
  const seq = ++playlistLoadSeq;
  if (reset) playlistLoadingMore.value = false;
  const top = captureScrollTop(playlistListRef.value);
  const depth = reset
    ? playlistPageSize.value
    : Math.max(playlistPageSize.value, playlists.value.length);

  const collected: MusicPlaylist[] = [];
  let cursor: string | null = null;
  let latestCursor: string | null = null;

  for (let page = 0; page < 40; page += 1) {
    const result = await musicApi.playlistPage({
      pageSize: playlistPageSize.value,
      cursor: cursor ?? undefined,
    });
    collected.push(...result.items);
    latestCursor = result.nextCursor;
    if (collected.length >= depth || !latestCursor) break;
    cursor = latestCursor;
  }

  if (seq !== playlistLoadSeq) return;

  playlists.value = mergePlaylists([], collected);
  playlistNextCursor.value = latestCursor;
  if (reset) {
    playlistListRef.value?.scrollTo({ position: 'top' });
  } else {
    await restoreScrollTop(playlistListRef.value, top);
  }
}

async function loadMorePlaylists(): Promise<void> {
  const cursor = playlistNextCursor.value;
  if (!cursor || loading.value || playlistLoadingMore.value) return;

  const seq = playlistLoadSeq;
  playlistLoadingMore.value = true;
  try {
    const page = await musicApi.playlistPage({
      pageSize: playlistPageSize.value,
      cursor,
    });
    if (seq !== playlistLoadSeq) return;
    playlists.value = mergePlaylists(playlists.value, page.items);
    playlistNextCursor.value = page.nextCursor;
  } catch (error) {
    if (seq === playlistLoadSeq) message.error((error as Error).message);
  } finally {
    playlistLoadingMore.value = false;
  }
}

function onPlaylistListScroll(event: Event): void {
  const el = event.target as HTMLElement | null;
  if (!el || !playlistNextCursor.value || playlistLoadingMore.value) return;
  if (el.scrollTop + el.clientHeight < el.scrollHeight - playlistRowSize.value * 4) return;
  void loadMorePlaylists();
}

/** 「加入歌单」等选择器需要完整歌单列表；已全部加载时直接复用 */
async function ensureAllPlaylists(): Promise<void> {
  if (!playlistNextCursor.value) return;
  const seq = ++playlistLoadSeq;
  playlistLoadingMore.value = false;
  const top = captureScrollTop(playlistListRef.value);
  const all = await musicApi.playlists();
  if (seq !== playlistLoadSeq) return;
  playlists.value = mergePlaylists(playlists.value, all);
  playlistNextCursor.value = null;
  await restoreScrollTop(playlistListRef.value, top);
}

/** 公开歌单滚动到底部时继续拉取 */
function onPublicPlaylistScroll(event: Event): void {
  const el = event.target as HTMLElement | null;
  if (!el || !publicPlaylistNextCursor.value || publicPlaylistLoadingMore.value) return;
  if (el.scrollTop + el.clientHeight < el.scrollHeight - publicPlaylistRowSize.value * 3) return;
  void loadMorePublicPlaylists();
}

async function loadMorePublicPlaylists(): Promise<void> {
  const cursor = publicPlaylistNextCursor.value;
  if (!cursor || publicPlaylistLoadingMore.value) return;

  const seq = publicPlaylistLoadSeq;
  publicPlaylistLoadingMore.value = true;
  try {
    const page = await musicApi.publicPlaylists({
      q: search.value.trim() || undefined,
      pageSize: publicPlaylistPageSize.value,
      cursor,
    });
    if (seq !== publicPlaylistLoadSeq) return;
    const known = new Set(publicPlaylists.value.map((playlist) => playlist.id));
    publicPlaylists.value = [
      ...publicPlaylists.value,
      ...page.items.filter((playlist) => !known.has(playlist.id)),
    ];
    publicPlaylistTotal.value = page.total;
    publicPlaylistNextCursor.value = page.nextCursor;
  } catch (error) {
    if (seq === publicPlaylistLoadSeq) message.error((error as Error).message);
  } finally {
    publicPlaylistLoadingMore.value = false;
  }
}

async function loadCounts(): Promise<void> {
  const counts = await musicApi.counts();
  mineTotal.value = counts.mine;
  allTotal.value = counts.all;
  favoriteTotal.value = counts.favorites;
  videoTotal.value = counts.videos;
  favoritePlaylistTotal.value = counts.favoritePlaylists;
  trashTrackTotal.value = counts.trashTracks;
  trashPlaylistTotal.value = counts.trashPlaylists;
}

async function loadServerTracks(options: { reset?: boolean } = {}): Promise<void> {
  if (!serverManagedView.value) return;

  const seq = ++libraryLoadSeq;
  const reset = options.reset ?? false;
  const depth = reset
    ? libraryPageSize.value
    : Math.max(libraryPageSize.value, tracks.value.length);
  const scope = view.value as 'mine' | 'all';
  const collected: MusicTrack[] = [];
  let total = 0;
  let cursor: string | null = null;
  let latestCursor: string | null = null;

  for (let page = 0; page < 30; page += 1) {
    const result = await musicApi.list(scope, {
      q: search.value.trim() || undefined,
      pageSize: libraryPageSize.value,
      sort: effectiveSort.value,
      hasVideo: mvMode.value || undefined,
      cursor: cursor ?? undefined,
    });
    if (seq !== libraryLoadSeq) return;
    total = result.total;
    collected.push(...result.items);
    latestCursor = result.nextCursor;
    if (collected.length >= depth || !latestCursor) break;
    cursor = latestCursor;
  }

  if (seq !== libraryLoadSeq) return;
  tracks.value = collected;
  libraryTotal.value = total;
  libraryNextCursor.value = latestCursor;
}

async function loadFavorites(): Promise<void> {
  const seq = ++favoritesLoadSeq;
  const items: MusicTrack[] = [];
  let cursor: string | undefined;
  for (let page = 0; page < 50; page += 1) {
    const result = await musicApi.list('favorites', {
      sort: 'recent',
      pageSize: 200,
      cursor,
    });
    if (seq !== favoritesLoadSeq) return;
    items.push(...result.items);
    if (!result.nextCursor) break;
    cursor = result.nextCursor;
  }
  if (seq !== favoritesLoadSeq) return;
  favoriteTracks.value = items;
  favoritesLoaded.value = true;
}

async function loadPublicPlaylists(options: { reset?: boolean } = {}): Promise<void> {
  const seq = ++publicPlaylistLoadSeq;
  const top = captureScrollTop(publicPlaylistListRef.value);
  const reset = options.reset ?? false;
  const depth = reset
    ? publicPlaylistPageSize.value
    : Math.max(publicPlaylistPageSize.value, publicPlaylists.value.length);

  const collected: MusicPlaylist[] = [];
  let total = 0;
  let cursor: string | null = null;
  let latestCursor: string | null = null;

  for (let page = 0; page < 30; page += 1) {
    const result = await musicApi.publicPlaylists({
      q: search.value.trim() || undefined,
      pageSize: publicPlaylistPageSize.value,
      cursor: cursor ?? undefined,
    });
    if (seq !== publicPlaylistLoadSeq) return;
    total = result.total;
    collected.push(...result.items);
    latestCursor = result.nextCursor;
    if (collected.length >= depth || !latestCursor) break;
    cursor = latestCursor;
  }

  if (seq !== publicPlaylistLoadSeq) return;
  publicPlaylists.value = collected;
  publicPlaylistTotal.value = total;
  publicPlaylistNextCursor.value = latestCursor;
  if (reset) {
    publicPlaylistListRef.value?.scrollTo({ position: 'top' });
  } else {
    await restoreScrollTop(publicPlaylistListRef.value, top);
  }
}

let favoritePlaylistLoadSeq = 0;

async function loadFavoritePlaylists(options: { reset?: boolean } = {}): Promise<void> {
  const reset = options.reset ?? true;
  const seq = ++favoritePlaylistLoadSeq;
  if (reset) favoritePlaylistLoadingMore.value = false;
  const top = captureScrollTop(favoritePlaylistListRef.value);
  const page = await musicApi.favoritePlaylistPage({
    q: search.value.trim() || undefined,
    pageSize: favoritePlaylistPageSize.value,
    cursor: reset ? undefined : (favoritePlaylistNextCursor.value ?? undefined),
  });
  if (seq !== favoritePlaylistLoadSeq) return;

  favoritePlaylists.value = reset
    ? page.items
    : mergePlaylists(favoritePlaylists.value, page.items);
  favoritePlaylistTotal.value = page.total;
  favoritePlaylistNextCursor.value = page.nextCursor;

  if (reset) {
    favoritePlaylistListRef.value?.scrollTo({ position: 'top' });
  } else {
    await restoreScrollTop(favoritePlaylistListRef.value, top);
  }
}

async function loadMoreFavoritePlaylists(): Promise<void> {
  const cursor = favoritePlaylistNextCursor.value;
  if (!cursor || favoritePlaylistLoadingMore.value) return;

  const seq = favoritePlaylistLoadSeq;
  favoritePlaylistLoadingMore.value = true;
  try {
    const page = await musicApi.favoritePlaylistPage({
      q: search.value.trim() || undefined,
      pageSize: favoritePlaylistPageSize.value,
      cursor,
    });
    if (seq !== favoritePlaylistLoadSeq) return;
    favoritePlaylists.value = mergePlaylists(favoritePlaylists.value, page.items);
    favoritePlaylistTotal.value = page.total;
    favoritePlaylistNextCursor.value = page.nextCursor;
  } catch (error) {
    if (seq === favoritePlaylistLoadSeq) message.error((error as Error).message);
  } finally {
    favoritePlaylistLoadingMore.value = false;
  }
}

function onFavoritePlaylistScroll(event: Event): void {
  const el = event.target as HTMLElement | null;
  if (!el || !favoritePlaylistNextCursor.value || favoritePlaylistLoadingMore.value) return;
  if (el.scrollTop + el.clientHeight < el.scrollHeight - publicPlaylistRowSize.value * 4) return;
  void loadMoreFavoritePlaylists();
}

function mapTrashTrack(track: MusicTrack): TrashItem {
  return {
    id: track.id,
    title: track.title,
    subtitle:
      [track.artist, track.album, track.ownerName].filter(Boolean).join(' · ') || '未知歌手',
    thumbUrl: musicCoverThumb(track.coverUrl) || undefined,
  };
}

function mapTrashPlaylist(playlist: MusicPlaylist): TrashItem {
  return {
    id: playlist.id,
    title: playlist.name,
    subtitle: `${playlist.trackCount} 首 · ${playlist.ownerName || '未知用户'}`,
    thumbUrl: musicCoverThumb(playlist.coverUrl) || undefined,
  };
}

function musicTrashPage(cursor: string | null) {
  return trashTab.value === 'tracks'
    ? musicApi.trashTracks(1, TRASH_PAGE_SIZE, cursor ?? undefined)
    : musicApi.trashPlaylists(1, TRASH_PAGE_SIZE, cursor ?? undefined);
}

function mapMusicTrashItems(
  items: Array<MusicTrack | MusicPlaylist>,
  isTracks: boolean,
): TrashItem[] {
  return items.map((item) =>
    isTracks ? mapTrashTrack(item as MusicTrack) : mapTrashPlaylist(item as MusicPlaylist),
  );
}

async function loadMusicTrash(): Promise<void> {
  const seq = ++trashLoadSeq;
  trashLoading.value = true;
  try {
    const result = await musicTrashPage(null);
    if (seq !== trashLoadSeq) return;
    const isTracks = trashTab.value === 'tracks';
    if (isTracks) {
      for (const item of result.items) trashTrackCache.set(item.id, item as MusicTrack);
    } else {
      for (const item of result.items) trashPlaylistCache.set(item.id, item as MusicPlaylist);
    }
    trashItems.value = mapMusicTrashItems(result.items, isTracks);
    if (isTracks) trashTrackTotal.value = result.total;
    else trashPlaylistTotal.value = result.total;
    trashNextCursor.value = result.nextCursor;
    trashHasMore.value = Boolean(result.nextCursor);
  } catch (error) {
    if (seq === trashLoadSeq) message.error((error as Error).message);
  } finally {
    if (seq === trashLoadSeq) trashLoading.value = false;
  }
}

async function loadMoreMusicTrash(): Promise<void> {
  const cursor = trashNextCursor.value;
  if (trashLoading.value || trashLoadingMore.value || !cursor) return;

  const seq = trashLoadSeq;
  trashLoadingMore.value = true;
  try {
    const result = await musicTrashPage(cursor);
    if (seq !== trashLoadSeq) return;

    const isTracks = trashTab.value === 'tracks';
    if (isTracks) {
      for (const item of result.items) trashTrackCache.set(item.id, item as MusicTrack);
    } else {
      for (const item of result.items) trashPlaylistCache.set(item.id, item as MusicPlaylist);
    }
    const known = new Set(trashItems.value.map((item) => item.id));
    const additions = mapMusicTrashItems(result.items, isTracks).filter(
      (item) => !known.has(item.id),
    );
    trashItems.value = [...trashItems.value, ...additions];
    if (isTracks) trashTrackTotal.value = result.total;
    else trashPlaylistTotal.value = result.total;
    trashNextCursor.value = result.nextCursor;
    trashHasMore.value = Boolean(result.nextCursor);
  } catch (error) {
    if (seq === trashLoadSeq) message.error((error as Error).message);
  } finally {
    if (seq === trashLoadSeq) trashLoadingMore.value = false;
  }
}

function openMusicTrash(tab: 'tracks' | 'playlists' = 'tracks'): void {
  trashTab.value = tab;
  trashOpen.value = true;
  trashNextCursor.value = null;
  trashHasMore.value = false;
  void loadMusicTrash();
}

function selectMusicTrashTab(tab: 'tracks' | 'playlists'): void {
  if (trashTab.value === tab) return;
  trashTab.value = tab;
  trashItems.value = [];
  trashNextCursor.value = null;
  trashHasMore.value = false;
  void loadMusicTrash();
}

async function restoreMusicTrash(ids: string[]): Promise<void> {
  const isTracks = trashTab.value === 'tracks';
  if (ids.length === 0 || trashBusy.value) return;
  trashBusy.value = true;
  markSelfWrite();
  const succeeded = [...ids];
  let restoredCount = 0;
  try {
    const restored = isTracks
      ? await musicApi.restoreTracks(ids)
      : await musicApi.restorePlaylists(ids);
    restoredCount = restored.restored;
    message.success(isTracks ? `已恢复 ${restoredCount} 首歌曲` : `已恢复 ${restoredCount} 个歌单`);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    if (succeeded.length > 0) {
      if (isTracks) {
        for (const id of succeeded) {
          const track = trashTrackCache.get(id);
          trashTrackCache.delete(id);
          if (!track) continue;
          insertRestoredTrack(track);
        }
      } else {
        for (const id of succeeded) {
          const playlist = trashPlaylistCache.get(id);
          trashPlaylistCache.delete(id);
          if (playlist) restorePlaylistLocally(playlist);
        }
      }
      const restoredIds = new Set(succeeded);
      trashItems.value = trashItems.value.filter((item) => !restoredIds.has(item.id));
      if (isTracks) {
        trashTrackTotal.value = Math.max(0, trashTrackTotal.value - restoredCount);
      } else {
        trashPlaylistTotal.value = Math.max(0, trashPlaylistTotal.value - restoredCount);
      }
    }
    trashBusy.value = false;
  }
}

async function purgeMusicTrash(ids: string[]): Promise<void> {
  const isTracks = trashTab.value === 'tracks';
  if (ids.length === 0 || trashBusy.value) return;
  trashBusy.value = true;
  markSelfWrite();
  const succeeded = [...ids];
  let purgedCount = 0;
  try {
    const result = isTracks ? await musicApi.purgeTracks(ids) : await musicApi.purgePlaylists(ids);
    purgedCount = result.purged;
    message.success(
      isTracks ? `已彻底删除 ${purgedCount} 首歌曲` : `已彻底删除 ${purgedCount} 个歌单`,
    );
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    if (succeeded.length > 0) {
      if (isTracks) {
        for (const id of succeeded) trashTrackCache.delete(id);
        removeTracksLocally(succeeded);
      } else {
        for (const id of succeeded) trashPlaylistCache.delete(id);
        removePlaylistsLocally(succeeded);
      }
      const purged = new Set(succeeded);
      trashItems.value = trashItems.value.filter((item) => !purged.has(item.id));
      if (isTracks) {
        trashTrackTotal.value = Math.max(0, trashTrackTotal.value - purgedCount);
      } else {
        trashPlaylistTotal.value = Math.max(0, trashPlaylistTotal.value - purgedCount);
      }
    }
    trashBusy.value = false;
  }
}

async function emptyMusicTrash(): Promise<void> {
  const isTracks = trashTab.value === 'tracks';
  if (trashBusy.value) return;
  trashBusy.value = true;
  markSelfWrite();
  try {
    const result = isTracks
      ? await musicApi.emptyTrackTrash()
      : await musicApi.emptyPlaylistTrash();
    message.success(
      isTracks
        ? `已清空歌曲回收站，共 ${result.purged} 首`
        : `已清空歌单回收站，共 ${result.purged} 个`,
    );
    const ids = trashItems.value.map((item) => item.id);
    if (isTracks) {
      trashTrackCache.clear();
      removeTracksLocally(ids);
      trashTrackTotal.value = 0;
    } else {
      trashPlaylistCache.clear();
      removePlaylistsLocally(ids);
      trashPlaylistTotal.value = 0;
    }
    trashItems.value = [];
    trashNextCursor.value = null;
    trashHasMore.value = false;
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    trashBusy.value = false;
  }
}

function selectFavoritesTab(tab: 'tracks' | 'playlists'): void {
  if (favoritesTab.value === tab) return;
  favoritesTab.value = tab;
  search.value = '';
  searchText.value = '';
  clearTrackSelection();
}

async function load(): Promise<void> {
  const seq = ++fullLoadSeq;
  const startView = view.value;
  const playlistTop = captureScrollTop(playlistListRef.value);
  const trackTop = captureScrollTop(activeTrackList());
  loading.value = true;
  try {
    await loadCounts();
    if (seq !== fullLoadSeq) return;
    await loadPlaylists({ reset: true });
    if (seq !== fullLoadSeq) return;
    await loadPublicPlaylists();
    if (seq !== fullLoadSeq) return;

    if (serverManagedView.value) {
      await loadServerTracks();
    } else if (view.value === 'favorites') {
      if (favoritesTab.value === 'playlists') await loadFavoritePlaylists({ reset: true });
      else await loadFavorites();
    }
    if (seq !== fullLoadSeq) return;

    if (view.value.startsWith('playlist:')) {
      const id = view.value.slice('playlist:'.length);
      const detail = await musicApi.playlist(id).catch(() => null);
      if (seq !== fullLoadSeq) return;
      if (!detail) {
        view.value = 'mine';
        currentPlaylistMeta.value = null;
        playlistTracks.value = [];
      } else {
        currentPlaylistMeta.value = detail.playlist;
        playlistTracks.value = detail.tracks;
      }
    }

    if (view.value.startsWith('public-playlist:')) {
      const id = view.value.slice('public-playlist:'.length);
      const detail = await musicApi.playlist(id).catch(() => null);
      if (seq !== fullLoadSeq) return;
      if (!detail) {
        view.value = 'public';
        publicPlaylistDetail.value = null;
        publicPlaylistTracks.value = [];
      } else {
        publicPlaylistDetail.value = detail.playlist;
        publicPlaylistTracks.value = detail.tracks;
      }
    }

    if (current.value) {
      const found = [
        ...tracks.value,
        ...favoriteTracks.value,
        ...playlistTracks.value,
        ...publicPlaylistTracks.value,
      ].find((track) => track.id === current.value?.id);
      if (found) applyTrack(found, false);
    }

    if (!current.value && lastTrackId.value) {
      const last =
        [
          ...tracks.value,
          ...favoriteTracks.value,
          ...playlistTracks.value,
          ...publicPlaylistTracks.value,
        ].find((track) => track.id === lastTrackId.value) ??
        (await musicApi.get(lastTrackId.value).catch(() => null));
      if (seq !== fullLoadSeq) return;
      if (last) {
        await setCurrent(last, false, false);
        if (seq !== fullLoadSeq) return;
        // 播放队列以服务端保存的播放状态或当前实际队列为准，不从当前视图歌单重建
        if (queue.value.length === 0) {
          queue.value = [last];
          reconcileShuffleOrder();
        }
      }
    }
  } catch (error) {
    if (seq === fullLoadSeq) message.error((error as Error).message);
  } finally {
    if (seq === fullLoadSeq) {
      loading.value = false;
      // 只在视图没变时还原滚动位置，避免删掉当前歌单后跳到其他视图的旧位置
      if (view.value === startView) {
        await restoreScrollTop(playlistListRef.value, playlistTop);
        await restoreScrollTop(activeTrackList(), trackTop);
      }
    }
  }
}

async function refreshPlaylists(): Promise<void> {
  const startView = view.value;
  const playlistTop = captureScrollTop(playlistListRef.value);
  const trackTop = captureScrollTop(activeTrackList());
  try {
    await loadPlaylists({ reset: true });
    await loadPublicPlaylists();

    const playlistId = currentPlaylistId.value;
    if (playlistId) {
      const detail = await musicApi.playlist(playlistId).catch(() => null);
      if (!detail) {
        view.value = 'mine';
        currentPlaylistMeta.value = null;
        playlistTracks.value = [];
        return;
      }
      currentPlaylistMeta.value = detail.playlist;
      playlistTracks.value = detail.tracks;
    }

    const publicId = currentPublicPlaylistId.value;
    if (publicId) {
      const detail = await musicApi.playlist(publicId).catch(() => null);
      if (!detail) {
        view.value = 'public';
        publicPlaylistDetail.value = null;
        publicPlaylistTracks.value = [];
      } else {
        publicPlaylistDetail.value = detail.playlist;
        publicPlaylistTracks.value = detail.tracks;
      }
    }
  } catch {
    // 歌单刷新失败时保留当前内容
  } finally {
    if (view.value === startView) {
      await restoreScrollTop(playlistListRef.value, playlistTop);
      await restoreScrollTop(activeTrackList(), trackTop);
    }
  }
}

/* ------------------------------- 客户端与远程控制 ------------------------------- */

function registerOwnDevice(): void {
  realtime.registerDevice({
    deviceId: deviceId.value,
    deviceName: deviceDisplayName.value,
    volume: volume.value,
    rate: playbackRate.value,
  });
}

function scheduleDeviceUpdate(): void {
  if (deviceUpdateTimer) clearTimeout(deviceUpdateTimer);
  deviceUpdateTimer = setTimeout(() => {
    deviceUpdateTimer = null;
    registerOwnDevice();
  }, 300);
}

const REMOTE_DEVICE_EPSILON = 0.005;

function applyRemoteTargetVolume(next: number): void {
  const volumeValue = Math.max(0, Math.min(1, Number.isFinite(next) ? next : 0.8));
  if (remoteVolumePending) {
    const confirmed = Math.abs(volumeValue - remoteVolumePending.value) <= REMOTE_DEVICE_EPSILON;
    if (!confirmed && remoteClockNow() < remoteVolumePending.until) return;
    remoteVolumePending = null;
  }
  remoteTargetVolume.value = volumeValue;
}

function applyRemoteTargetRate(next: number): void {
  const rateValue = normalizeRate(Number.isFinite(next) ? next : 1);
  if (remoteRatePending) {
    const confirmed = Math.abs(rateValue - remoteRatePending.value) <= REMOTE_DEVICE_EPSILON;
    if (!confirmed && remoteClockNow() < remoteRatePending.until) return;
    remoteRatePending = null;
  }
  remoteTargetRate.value = rateValue;
}

function applyDevices(list: MusicDevice[]): void {
  devices.value = list;
  if (!remoteTargetId.value) return;

  const target = list.find((device) => device.id === remoteTargetId.value);
  if (!target) {
    exitRemoteControl(false);
    message.warning('远程控制的客户端已离线');
    return;
  }
  remoteTargetName.value = target.name;
  applyRemoteTargetVolume(target.volume);
  applyRemoteTargetRate(target.rate ?? 1);
}

async function loadDevices(): Promise<void> {
  try {
    applyDevices(await musicApi.devices());
  } catch {
    // 设备列表失败不影响本地播放
  }
}

function pauseLocalForRemote(): void {
  if (!audio.value || audio.value.paused) return;
  suppressPush = true;
  audio.value.pause();
}

function resetRemoteSyncState(): void {
  remoteVolumePending = null;
  remoteRatePending = null;
  remotePlayModePending = null;
  if (remoteVolumeTimer) {
    clearTimeout(remoteVolumeTimer);
    remoteVolumeTimer = null;
  }
  if (remoteRateTimer) {
    clearTimeout(remoteRateTimer);
    remoteRateTimer = null;
  }
}

function selectRemoteTarget(device: MusicDevice): void {
  if (device.id === deviceId.value) return;
  if (isRemoteControlling.value && remoteTargetId.value !== device.id) exitRemoteControl();
  resetRemoteSyncState();
  remoteTargetId.value = device.id;
  remoteTargetName.value = device.name;
  remoteTargetVolume.value = Math.max(0, Math.min(1, device.volume));
  remoteTargetRate.value = normalizeRate(device.rate ?? 1);
  pauseLocalForRemote();
  void sendRemote({ type: 'sync' });
  message.success(`已连接「${device.name}」`);
}

function exitRemoteControl(stopTarget = true): void {
  const target = remoteTargetId.value;
  resetRemoteSyncState();
  remoteTargetId.value = '';
  remoteTargetName.value = '';
  remotePlaying.value = false;
  remoteDragging = false;
  remoteSeekPending = null;
  if (remoteSeekTimer) {
    clearTimeout(remoteSeekTimer);
    remoteSeekTimer = null;
  }

  if (stopTarget && target) {
    void musicApi
      .remote({
        targetDeviceId: target,
        fromDeviceId: deviceId.value,
        fromDeviceName: deviceDisplayName.value,
        command: { type: 'pause' },
      })
      .catch(() => undefined);
  }
}

async function sendRemote(command: MusicRemoteCommand): Promise<boolean> {
  if (!isRemoteControlling.value) return false;
  try {
    await musicApi.remote({
      targetDeviceId: remoteTargetId.value,
      fromDeviceId: deviceId.value,
      fromDeviceName: deviceDisplayName.value,
      command,
    });
    return true;
  } catch (error) {
    message.error((error as Error).message);
    return false;
  }
}

function normalizeRate(value: number): number {
  return Math.round(Math.min(4, Math.max(0.25, value)) * 100) / 100;
}

function onVolumeChange(value: number): void {
  if (isRemoteControlling.value) {
    const next = Math.max(0, Math.min(1, value));
    remoteTargetVolume.value = next;
    remoteVolumePending = { value: next, until: remoteClockNow() + REMOTE_VALUE_LOCK_MS };
    if (remoteVolumeTimer) clearTimeout(remoteVolumeTimer);
    remoteVolumeTimer = setTimeout(() => {
      remoteVolumeTimer = null;
      if (remoteVolumePending) remoteVolumePending.until = remoteClockNow() + REMOTE_VALUE_LOCK_MS;
      void sendRemote({ type: 'volume', volume: next }).then((ok) => {
        if (!ok && remoteVolumePending?.value === next) remoteVolumePending = null;
      });
    }, REMOTE_VOLUME_DEBOUNCE_MS);
    return;
  }
  volume.value = value;
}

/** 非远程控制时倍速仅本机生效；远程控制时同步到目标客户端 */
function onRateChange(value: number): void {
  const next = normalizeRate(value);
  if (isRemoteControlling.value) {
    remoteTargetRate.value = next;
    remoteRatePending = { value: next, until: remoteClockNow() + REMOTE_VALUE_LOCK_MS };
    if (remoteRateTimer) clearTimeout(remoteRateTimer);
    remoteRateTimer = setTimeout(() => {
      remoteRateTimer = null;
      if (remoteRatePending) remoteRatePending.until = remoteClockNow() + REMOTE_VALUE_LOCK_MS;
      void sendRemote({ type: 'rate', rate: next }).then((ok) => {
        if (!ok && remoteRatePending?.value === next) remoteRatePending = null;
      });
    }, REMOTE_RATE_DEBOUNCE_MS);
    return;
  }
  playbackRate.value = next;
}

watch(
  playbackRate,
  (value) => {
    if (!audio.value) return;
    audio.value.playbackRate = value;
    scheduleDeviceUpdate();
  },
  { immediate: true },
);

function changeVolumeBy(delta: number): void {
  const base = isRemoteControlling.value ? remoteTargetVolume.value : volume.value;
  const next = Math.min(1, Math.max(0, Math.round((base + delta) * 100) / 100));
  onVolumeChange(next);
  volumeHud.show(next);
}

function isTextInputTarget(target: EventTarget | null): boolean {
  const element = target as HTMLElement | null;
  return Boolean(element?.closest('input, textarea, select, [contenteditable="true"]'));
}

function isInteractiveTarget(target: EventTarget | null): boolean {
  const element = target as HTMLElement | null;
  return Boolean(
    element?.closest(
      'input, textarea, select, button, a, [contenteditable="true"], [role="button"]',
    ),
  );
}

function onGlobalKeydown(event: KeyboardEvent): void {
  if (event.code === 'Space') {
    if (
      event.ctrlKey ||
      event.metaKey ||
      event.altKey ||
      event.repeat ||
      isInteractiveTarget(event.target)
    ) {
      return;
    }
    event.preventDefault();
    togglePlay();
    return;
  }

  if (isTextInputTarget(event.target)) return;
  if (!(event.ctrlKey || event.metaKey) || event.altKey) return;
  if (event.key === 'ArrowLeft') {
    event.preventDefault();
    previous();
  } else if (event.key === 'ArrowRight') {
    event.preventDefault();
    step(1);
  } else if (event.key === 'ArrowUp') {
    event.preventDefault();
    changeVolumeBy(0.05);
  } else if (event.key === 'ArrowDown') {
    event.preventDefault();
    changeVolumeBy(-0.05);
  }
}

useEventListener(window, 'keydown', onGlobalKeydown);

async function remotePlayTrack(
  trackId: string,
  queueIds?: string[],
  queueTracks?: MusicTrack[],
): Promise<void> {
  let nextQueue: MusicTrack[];
  if (queueTracks?.length) {
    nextQueue = queueTracks;
  } else {
    const ids = queueIds?.length ? queueIds : queue.value.map((track) => track.id);
    nextQueue = ids
      .map(
        (id) =>
          tracks.value.find((track) => track.id === id) ??
          queue.value.find((track) => track.id === id),
      )
      .filter((track): track is MusicTrack => Boolean(track));
  }

  const track =
    nextQueue.find((item) => item.id === trackId) ??
    tracks.value.find((item) => item.id === trackId) ??
    queue.value.find((item) => item.id === trackId) ??
    (await musicApi.get(trackId).catch(() => null));
  if (!track) return;
  if (!nextQueue.some((item) => item.id === track.id)) nextQueue = [track, ...nextQueue];

  queue.value = nextQueue;
  if (shuffle.value) {
    shuffleOrder.value = createShuffleOrder(
      queue.value.map((item) => item.id),
      track.id,
    );
  } else {
    shuffleOrder.value = [];
  }
  await setCurrent(track, true);
}

async function remoteSeekTo(position: number): Promise<void> {
  const shouldPlay = isActiveDevice.value ? playing.value : remotePlaying.value;
  activeDeviceId.value = deviceId.value;
  activeDeviceName.value = deviceDisplayName.value;
  remotePlaying.value = false;
  pendingSeek.value = position;
  currentTime.value = position;

  await nextTick();
  const player = audio.value;
  if (player) {
    player.playbackRate = playbackRate.value;
    if (player.readyState >= 1) {
      player.currentTime = Math.min(position, Math.max(0, player.duration || position));
      currentTime.value = player.currentTime;
      pendingSeek.value = null;
    }
    if (shouldPlay) {
      // 不等待 play() 完成再上报：缓冲较慢时先让控制端确认目标位置，避免它一直停在旧进度
      void player.play().catch(() => {
        playing.value = false;
        schedulePushState(80);
      });
    }
  }
  schedulePushState(80);
}

async function applyRemoteCommand(command: MusicRemoteCommand, fromName: string): Promise<void> {
  if (isRemoteControlling.value) exitRemoteControl(false);

  switch (command.type) {
    case 'sync':
      activeDeviceId.value = deviceId.value;
      activeDeviceName.value = deviceDisplayName.value;
      remotePlaying.value = false;
      await pushPlaybackState(true);
      break;
    case 'play':
      if (!playbackReady.value) await loadPlayback();
      if (!current.value) {
        // 播放状态未确认前不能拿当前歌单的歌曲顶替正在播放
        if (!playbackReady.value) break;
        const first = queue.value[0] ?? visibleTracks.value[0];
        if (first) await playTrack(first);
      } else {
        await takeOver(true);
      }
      break;
    case 'pause':
      if (current.value) await takeOver(false);
      break;
    case 'toggle': {
      if (!playbackReady.value) await loadPlayback();
      if (playing.value) {
        await takeOver(false);
      } else if (current.value) {
        await takeOver(true);
      } else if (playbackReady.value) {
        const first = queue.value[0] ?? visibleTracks.value[0];
        if (first) await playTrack(first);
      }
      break;
    }
    case 'next':
      step(1);
      break;
    case 'previous':
      step(-1);
      break;
    case 'playTrack':
      await remotePlayTrack(command.trackId, command.queue, command.queueTracks);
      break;
    case 'seek':
      await remoteSeekTo(command.position);
      break;
    case 'volume':
      volume.value = Math.max(0, Math.min(1, command.volume));
      break;
    case 'rate':
      playbackRate.value = normalizeRate(command.rate);
      break;
    case 'repeat':
      repeat.value = command.repeat;
      schedulePushState(80);
      break;
    case 'shuffle':
      shuffle.value = command.shuffle;
      schedulePushState(80);
      break;
    case 'playMode':
      repeat.value = command.repeat;
      shuffle.value = command.shuffle;
      schedulePushState(80);
      break;
  }

  if (command.type === 'playTrack') {
    message.info(`「${fromName}」正在远程播放`);
  }
}

onMounted(async () => {
  await load();
  await loadPlayback();
  if (shuffle.value) resetShuffleOrder();
  musicCommandOff = onMusicCommand(handleMusicCommand);
  if (realtime.status === 'open') hasOpenedRealtime = true;
  registerOwnDevice();
  void loadDevices();
  if (audio.value) audio.value.volume = volume.value;
  if (audio.value) audio.value.playbackRate = playbackRate.value;

  syncTimer = setInterval(() => {
    if (isActiveDevice.value && current.value && playing.value) {
      void pushPlaybackState();
    }
  }, PLAYBACK_HEARTBEAT_MS);

  // 远程控制/被同步端用本地锚点平滑推进进度，避免只能等目标每 5 秒心跳才跳一次
  remoteTickTimer = setInterval(() => {
    if (isActiveDevice.value || !current.value || !remotePlaying.value) return;
    // 控制端拖动/等待 seek 确认期间不推进，避免把用户选择的位置拉走
    if (remoteDragging || remoteSeekPending) return;
    // 本机正在独立播放时以本地 audio 为准，远端心跳不能覆盖本地进度
    if (audio.value && !audio.value.paused) return;
    currentTime.value = remotePositionNow();
    syncMediaSessionPosition();
  }, REMOTE_TICK_MS);

  window.addEventListener('pagehide', releasePlaybackOnLeave);
  document.addEventListener('visibilitychange', onDocumentVisibilityChange);
});

onBeforeUnmount(() => {
  window.removeEventListener('pagehide', releasePlaybackOnLeave);
  document.removeEventListener('visibilitychange', onDocumentVisibilityChange);
  if (syncTimer) clearInterval(syncTimer);
  if (remoteTickTimer) clearInterval(remoteTickTimer);
  if (pushTimer) clearTimeout(pushTimer);
  if (deviceUpdateTimer) clearTimeout(deviceUpdateTimer);
  if (remoteSeekTimer) clearTimeout(remoteSeekTimer);
  resetRemoteSyncState();
  if (libraryReloadTimer) clearTimeout(libraryReloadTimer);
  if (deferredRealtimeTimer) clearTimeout(deferredRealtimeTimer);
  musicCommandOff?.();
  trackHud.hide();
  releasePlaybackOnLeave();
  realtime.unregisterDevice();
  if (isRemoteControlling.value) exitRemoteControl(false);
});

watch(
  () => realtime.lastEvent,
  (event) => {
    if (!event || event.topic !== 'music') return;
    const data = event.data as {
      type?: string;
      state?: MusicPlaybackState;
      devices?: MusicDevice[];
      ids?: string[];
      favorite?: boolean;
      targetDeviceId?: string;
      from?: { id: string; name: string };
      command?: MusicRemoteCommand;
      reason?: string;
    } | null;
    if (data?.type === 'devices') {
      applyDevices(data.devices ?? []);
      return;
    }
    if (data?.type === 'remote') {
      if (data.targetDeviceId === deviceId.value && data.command) {
        void applyRemoteCommand(data.command, data.from?.name ?? '其他客户端');
      }
      return;
    }
    if (data?.type === 'playlists') {
      if (realtimeBlocked()) {
        pendingPlaylistsRefresh = true;
        scheduleDeferredRealtimeFlush();
        return;
      }
      void refreshPlaylists();
      return;
    }
    if (data?.type === 'library') {
      if (realtimeBlocked()) {
        pendingLibraryReload = true;
        scheduleDeferredRealtimeFlush();
        return;
      }
      // 导入/批量操作可能连续触发多次 library，合并成一次列表刷新
      if (libraryReloadTimer) clearTimeout(libraryReloadTimer);
      libraryReloadTimer = setTimeout(() => {
        libraryReloadTimer = null;
        void load().catch((error) => message.error((error as Error).message));
      }, 400);
      return;
    }
    if (
      data?.type === 'favorite' &&
      Array.isArray(data.ids) &&
      typeof data.favorite === 'boolean'
    ) {
      if (realtimeBlocked()) {
        pendingLibraryReload = true;
        scheduleDeferredRealtimeFlush();
        return;
      }
      applyTrackPatch(data.ids, { favorite: data.favorite });
      if (view.value === 'favorites') {
        if (data.favorite) {
          void loadFavorites().catch((error) => message.error((error as Error).message));
        } else {
          const removed = new Set(data.ids);
          favoriteTracks.value = favoriteTracks.value.filter((track) => !removed.has(track.id));
        }
      } else if (data.favorite) {
        // 其他设备新增收藏时拿不到完整歌曲信息，标记收藏缓存过期，下次进入收藏页重新拉取
        favoritesLoaded.value = false;
      } else {
        const removed = new Set(data.ids);
        favoriteTracks.value = favoriteTracks.value.filter((track) => !removed.has(track.id));
      }
      void loadCounts();
      return;
    }
    if (data?.type !== 'playback' || !data.state) return;
    const serverState = data.reason === 'server';
    // 自己上报的普通回声忽略；服务端因删除/改私密等主动清理播放状态时必须应用。
    if (data.state.deviceId === deviceId.value && !serverState) return;
    applyRemotePlayback(data.state, { server: serverState });
  },
);

watch(
  () => realtime.status,
  (status) => {
    if (status !== 'open') return;
    const reconnected = hasOpenedRealtime;
    hasOpenedRealtime = true;
    registerOwnDevice();
    void loadDevices();
    if (reconnected) {
      // 断线期间可能错过曲库/歌单事件，重连后补拉一次
      pendingLibraryReload = true;
      pendingPlaylistsRefresh = true;
      scheduleDeferredRealtimeFlush();
    }
    if (isActiveDevice.value && current.value && playing.value) {
      void pushPlaybackState();
    } else {
      void loadPlayback();
    }
  },
);

async function selectView(next: string): Promise<void> {
  view.value = next;
  search.value = '';
  searchText.value = '';
  sortKey.value = 'recent';
  clearTrackSelection();
  if (next === 'all') void loadCounts();
  if (next.startsWith('playlist:')) {
    const id = next.slice('playlist:'.length);
    currentPlaylistMeta.value = null;
    playlistTracks.value = [];
    try {
      const detail = await musicApi.playlist(id);
      if (view.value !== next) return;
      currentPlaylistMeta.value = detail.playlist;
      playlistTracks.value = detail.tracks;
    } catch (error) {
      if (view.value !== next) return;
      message.error((error as Error).message);
      view.value = 'mine';
    }
  } else if (next.startsWith('public-playlist:')) {
    const id = next.slice('public-playlist:'.length);
    publicPlaylistDetail.value = null;
    publicPlaylistTracks.value = [];
    try {
      const detail = await musicApi.playlist(id);
      if (view.value !== next) return;
      publicPlaylistDetail.value = detail.playlist;
      publicPlaylistTracks.value = detail.tracks;
    } catch (error) {
      if (view.value !== next) return;
      message.error((error as Error).message);
      view.value = 'public';
    }
  }
  if (compact.value) sidebarOpen.value = false;
}

/** 仅当歌词文本真正变化时重建数组，避免每次远端心跳让歌词视图重新滚动 */
function setLyrics(track: MusicTrack | null): void {
  const text = track?.lyrics ?? '';
  if (text === lyricsText.value) return;
  lyricsText.value = text;
  lyricsLines.value = parseLyrics(text);
}

function clampPosition(position: number, total: number): number {
  const value = Math.max(0, position);
  return total > 0 ? Math.min(value, total) : value;
}

function playbackPositionNow(state: MusicPlaybackState): number {
  const elapsed = state.playing ? Math.max(0, (state.serverNow - state.updatedAt) / 1000) : 0;
  return clampPosition(state.position + elapsed, state.track?.duration ?? 0);
}

function remotePositionNow(): number {
  const anchor = remoteAnchor.value;
  const elapsed = anchor.playing ? Math.max(0, (remoteClockNow() - anchor.at) / 1000) : 0;
  return clampPosition(anchor.position + elapsed, duration.value);
}

function syncQueue(next: MusicTrack[]): void {
  if (
    next.length === queue.value.length &&
    next.every((track, index) => track.id === queue.value[index]?.id)
  ) {
    return;
  }
  queue.value = next;
  reconcileShuffleOrder();
}

async function loadPlayback(): Promise<void> {
  try {
    const state = await musicApi.playback();
    playbackReady.value = true;
    if (state.deviceId) applyRemotePlayback(state);
    flushPendingPlaybackActions();
  } catch {
    // 播放状态同步失败时仍可本地播放
  }
}

/** 播放状态拉取完成后再处理启动期间被点下的播放/打开播放器请求 */
function flushPendingPlaybackActions(): void {
  if (!playbackReady.value) return;
  const wantPanelPlay = pendingPanelAutoplay && panelOpen.value;
  const wantPlay = pendingPlayAfterReady;
  pendingPanelAutoplay = false;
  pendingPlayAfterReady = false;
  // 服务端已有正在播放的歌曲时，等待的操作已被真实状态满足
  if (current.value || (!wantPanelPlay && !wantPlay)) return;
  const first = visibleTracks.value[0];
  if (first) void playTrack(first);
}

function applyRemotePlayback(
  state: MusicPlaybackState,
  options: { server?: boolean } = {},
): void {
  // 丢弃晚到的旧状态：例如可见性恢复时 loadPlayback 的 HTTP 响应晚于 WS 推送。
  // 服务端主动清理播放状态（删除/改私密等）时以服务端为准，不受旧状态时间戳过滤。
  if (!options.server && state.updatedAt > 0 && state.updatedAt < lastAppliedPlaybackAt) return;
  if (state.updatedAt > 0 && state.updatedAt > lastAppliedPlaybackAt) {
    lastAppliedPlaybackAt = state.updatedAt;
  }

  const sameDevice = state.deviceId === deviceId.value;
  const localPlaying = Boolean(audio.value && !audio.value.paused && current.value);
  // 其他设备接管播放时，本机必须停止出声并跟随共享状态，避免多端同时播放。
  if (!sameDevice && localPlaying) pauseLocalForRemote();

  activeDeviceId.value = state.deviceId;
  activeDeviceName.value = state.deviceName;
  remotePlaying.value = state.playing;
  // 播放模式只在远程控制时同步；独立播放时各设备保留自己的模式。
  // 控制端刚切换模式后，目标端确认前先忽略旧心跳里的模式，避免来回跳。
  if (isRemoteControlling.value) {
    const pending = remotePlayModePending;
    const confirmed = Boolean(
      pending && pending.repeat === state.repeat && pending.shuffle === state.shuffle,
    );
    if (!pending || confirmed || remoteClockNow() >= pending.until) {
      remotePlayModePending = null;
      repeat.value = state.repeat;
      shuffle.value = state.shuffle;
    }
  }
  syncQueue(state.queue);

  const sameTrack = Boolean(state.track && current.value?.id === state.track.id);
  const applyLocalDirectly = options.server && sameDevice;
  if (applyLocalDirectly && localPlaying && (!state.track || !sameTrack || !state.playing)) {
    pauseLocalForRemote();
  }

  const resumeLocalPlayback = (): void => {
    if (!applyLocalDirectly || !state.playing || !state.track) return;
    void nextTick(() => {
      const player = audio.value;
      if (!player || !current.value || current.value.id !== state.track?.id) return;
      player.playbackRate = playbackRate.value;
      if (player.paused) {
        void player.play().catch(() => {
          playing.value = false;
          schedulePushState(80);
        });
      }
    });
  };

  if (!state.track) {
    currentSeq += 1;
    remoteSeekPending = null;
    remoteAnchor.value = { position: 0, at: remoteClockNow(), playing: false };
    audio.value?.pause();
    current.value = null;
    lastTrackId.value = '';
    currentTime.value = 0;
    duration.value = 0;
    pendingSeek.value = null;
    setLyrics(null);
    clearMediaSession();
    return;
  }

  current.value = sameTrack ? { ...current.value, ...state.track } : state.track;
  lastTrackId.value = state.track.id;
  if (!sameTrack && sameDevice && state.playing) showTrackChangeHud(state.track);
  if (!sameTrack || (state.track.lyrics ?? '') !== lyricsText.value) {
    setLyrics(current.value);
  }
  duration.value = state.track.duration;
  if (
    sameTrack &&
    audio.value &&
    Number.isFinite(audio.value.duration) &&
    audio.value.duration > 0
  ) {
    duration.value = audio.value.duration;
  }

  const remotePos = clampPosition(playbackPositionNow(state), duration.value);

  // 控制端刚拖动/发出 seek 时，目标端确认前可能先收到旧心跳，保持用户选择的位置
  let lockedPosition: number | null = null;
  if (remoteSeekPending) {
    if (remoteClockNow() >= remoteSeekPending.until || !sameTrack) {
      remoteSeekPending = null;
    } else if (remoteDragging || Math.abs(remotePos - remoteSeekPending.position) > 0.75) {
      lockedPosition = remoteSeekPending.position;
    } else {
      remoteSeekPending = null;
    }
  }

  const previousAnchor = remoteAnchor.value;
  const drift = remotePos - remotePositionNow();
  // 同曲目且播放态一致时才走平滑校正；切歌、播放/暂停切换、大偏差或暂停时的实际跳转直接硬同步
  const steady = sameTrack && previousAnchor.at > 0 && previousAnchor.playing === state.playing;
  const shouldHardSync =
    lockedPosition !== null ||
    !sameTrack ||
    !steady ||
    pendingSeek.value !== null ||
    Math.abs(drift) > REMOTE_HARD_DRIFT_SECONDS ||
    (!state.playing && Math.abs(drift) > 0.05);

  if (lockedPosition !== null) {
    currentTime.value = clampPosition(lockedPosition, duration.value);
    remoteAnchor.value = { position: lockedPosition, at: remoteClockNow(), playing: state.playing };
    if (!sameDevice) audio.value?.pause();
    syncMediaSessionState();
    syncMediaSessionPosition();
    resumeLocalPlayback();
    return;
  }

  if (!shouldHardSync) {
    // 保持原锚点继续外推，不 seek；中等偏差只把锚点向服务端位置靠一点，避免每次心跳都回跳
    if (!sameDevice) audio.value?.pause();
    if (state.playing && Math.abs(drift) > REMOTE_DRIFT_DEADBAND_SECONDS) {
      const nextAnchor = previousAnchor.position + drift * REMOTE_DRIFT_SMOOTH_FACTOR;
      remoteAnchor.value = {
        ...previousAnchor,
        position: clampPosition(nextAnchor, duration.value),
      };
      currentTime.value = remotePositionNow();
    }
    syncMediaSessionState();
    syncMediaSessionPosition();
    resumeLocalPlayback();
    return;
  }

  if (!sameTrack) {
    currentSeq += 1;
    remoteSeekPending = null;
  }

  const position = remotePos;
  remoteAnchor.value = { position, at: remoteClockNow(), playing: state.playing };
  currentTime.value = position;
  pendingSeek.value = position;

  if (sameTrack) {
    syncMediaSessionState();
    syncMediaSessionPosition();
  } else {
    updateMediaSession();
  }

  if (!sameDevice) audio.value?.pause();

  const seq = ++remoteApplySeq;
  void nextTick(() => {
    if (seq !== remoteApplySeq) return;
    const player = audio.value;
    if (!player || player.readyState < 1) return;
    player.currentTime = Math.min(position, Math.max(0, player.duration || position));
    currentTime.value = player.currentTime;
    pendingSeek.value = null;
  });
  resumeLocalPlayback();
}

function claimPlayback(): void {
  activeDeviceId.value = deviceId.value;
  activeDeviceName.value = deviceDisplayName.value;
  remotePlaying.value = false;
}

function schedulePushState(delay = 500, claim = true): void {
  if (suppressPush) return;
  if (claim) claimPlayback();
  if (pushTimer) clearTimeout(pushTimer);
  pushTimer = setTimeout(() => {
    pushTimer = null;
    void pushPlaybackState(claim);
  }, delay);
}

async function pushPlaybackState(claim = false): Promise<void> {
  if (suppressPush) return;
  if (claim) claimPlayback();
  if (!isActiveDevice.value) return;

  try {
    const state = await musicApi.setPlayback({
      trackId: current.value?.id ?? null,
      queue: queue.value.map((track) => track.id),
      // 音频尚未 seek 完成时先上报目标位置，避免其它端收到旧进度后再回跳
      position: pendingSeek.value ?? audio.value?.currentTime ?? currentTime.value,
      playing: playing.value,
      repeat: repeat.value,
      shuffle: shuffle.value,
      deviceId: deviceId.value,
      deviceName: deviceDisplayName.value,
      claim,
    });
    if (state.deviceId !== deviceId.value) {
      applyRemotePlayback(state);
    } else {
      activeDeviceId.value = state.deviceId;
      activeDeviceName.value = state.deviceName;
    }
  } catch {
    // 同步失败不影响本地播放
  }
}

function releasePlaybackOnLeave(): void {
  if (audio.value && !audio.value.paused) {
    suppressPush = true;
    audio.value.pause();
  }
  if (!isActiveDevice.value || !current.value) return;
  const body = {
    trackId: current.value.id,
    queue: queue.value.map((track) => track.id),
    position: pendingSeek.value ?? audio.value?.currentTime ?? currentTime.value,
    playing: false,
    repeat: repeat.value,
    shuffle: shuffle.value,
    deviceId: deviceId.value,
    deviceName: deviceDisplayName.value,
    claim: false,
  };
  try {
    void fetch('/api/music/playback', {
      method: 'PUT',
      credentials: 'include',
      keepalive: true,
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    });
  } catch {
    // 页面正在关闭时尽力而为
  }
}

function onDocumentVisibilityChange(): void {
  if (document.visibilityState !== 'visible') return;
  if (isActiveDevice.value && current.value) {
    void pushPlaybackState();
  } else if (current.value) {
    void loadPlayback();
  }
}

async function takeOver(play = true, positionOverride?: number): Promise<void> {
  if (isRemoteControlling.value) exitRemoteControl();
  if (!playbackReady.value) await loadPlayback();
  const wasActive = isActiveDevice.value;
  if (!current.value) {
    if (!playbackReady.value) return;
    const first = queue.value[0] ?? visibleTracks.value[0];
    if (first) void playTrack(first);
    return;
  }

  const position =
    positionOverride !== undefined
      ? positionOverride
      : wasActive || playing.value
        ? (audio.value?.currentTime ?? currentTime.value)
        : remotePositionNow();
  activeDeviceId.value = deviceId.value;
  activeDeviceName.value = deviceDisplayName.value;
  remotePlaying.value = false;
  currentTime.value = position;
  pendingSeek.value = position;

  await nextTick();
  const player = audio.value;
  if (player) {
    player.playbackRate = playbackRate.value;
    if (player.readyState >= 1) {
      player.currentTime = Math.min(position, Math.max(0, player.duration || position));
      pendingSeek.value = null;
    }
    if (play) {
      try {
        await player.play();
      } catch {
        // 浏览器可能阻止自动播放，用户再次点击即可
      }
    } else {
      player.pause();
      playing.value = false;
    }
  }
  await pushPlaybackState(true);
}

/** 音乐窗口是否被隐藏：最小化，或被其他窗口盖住 */
function musicWindowHidden(): boolean {
  const musicWin = windows.windows.find((item) => item.app === 'music');
  if (!musicWin) return false;
  if (musicWin.minimized) return true;
  const musicZ = effectiveZ(musicWin);
  return windows.windows.some(
    (item) => item.id !== musicWin.id && !item.minimized && effectiveZ(item) > musicZ,
  );
}

/** 看不到音乐窗口时，在顶部居中短暂提示切歌 */
function showTrackChangeHud(track: MusicTrack): void {
  if (!musicWindowHidden()) return;
  trackHud.show({
    id: track.id,
    title: track.title,
    artist: track.artist,
    coverUrl: track.coverUrl,
  });
}

async function setCurrent(track: MusicTrack, autoplay: boolean, sync = true): Promise<void> {
  const seq = ++currentSeq;
  const trackChanged = current.value?.id !== track.id;
  if (sync) {
    activeDeviceId.value = deviceId.value;
    activeDeviceName.value = deviceDisplayName.value;
    remotePlaying.value = false;
  }
  pendingSeek.value = null;
  current.value = track;
  lastTrackId.value = track.id;
  currentTime.value = 0;
  duration.value = track.duration;
  updateMediaSession();
  if (trackChanged && autoplay) showTrackChangeHud(track);

  // 先出声再补详情：音频只依赖 streamUrl，换歌后浏览器会立刻按 Range 请求音频。
  // 详情接口（歌词等）放在后面，不再挡在“点击 → 出声”的关键路径上。
  if (autoplay) {
    await nextTick();
    if (seq !== currentSeq) return;
    if (audio.value) audio.value.playbackRate = playbackRate.value;
    void audio.value?.play().catch(() => undefined);
  }

  if (sync) schedulePushState(120);

  try {
    const detail = await musicApi.get(track.id);
    if (seq !== currentSeq) return;
    current.value = { ...current.value, ...detail };
    setLyrics(detail);
  } catch {
    if (seq !== currentSeq) return;
    setLyrics(null);
  }
}

async function playTrack(track: MusicTrack): Promise<void> {
  const seq = ++historyPlaySeq;
  if (isRemoteControlling.value) {
    void sendRemote({
      type: 'playTrack',
      trackId: track.id,
      queue: visibleTracks.value.map((item) => item.id),
    });
    return;
  }

  if (current.value?.id === track.id) {
    togglePlay();
    return;
  }

  let target = track;
  if (view.value === 'history') {
    try {
      target = await musicApi.get(track.id);
    } catch {
      if (seq === historyPlaySeq) message.error('歌曲已不存在或无权访问');
      return;
    }
    if (seq !== historyPlaySeq) return;
    musicHistory.updateHistoryTrack(userId.value, track.id, target);
  }

  queue.value =
    view.value === 'history'
      ? visibleTracks.value.map((item) => (item.id === target.id ? target : item))
      : [...visibleTracks.value];
  if (shuffle.value) {
    shuffleOrder.value = createShuffleOrder(
      queue.value.map((item) => item.id),
      target.id,
    );
  } else {
    shuffleOrder.value = [];
  }
  await setCurrent(target, true);
}

function togglePlay(): void {
  if (isRemoteControlling.value) {
    void sendRemote({ type: 'toggle' });
    return;
  }
  if (!current.value) {
    if (!playbackReady.value) {
      pendingPlayAfterReady = true;
      return;
    }
    const first = visibleTracks.value[0];
    if (first) void playTrack(first);
    return;
  }
  if (!isActiveDevice.value) {
    if (playing.value) {
      claimPlayback();
      audio.value?.pause();
      return;
    }
    void takeOver();
    return;
  }
  if (audio.value?.paused) void audio.value.play().catch(() => undefined);
  else audio.value?.pause();
}

function step(offset: number): void {
  if (isRemoteControlling.value) {
    void sendRemote({ type: offset > 0 ? 'next' : 'previous' });
    return;
  }
  if (!current.value || queue.value.length === 0) return;

  if (shuffle.value) {
    if (shuffleOrder.value.length === 0) resetShuffleOrder();
    const nextId = stepShuffleOrder(
      shuffleOrder.value,
      current.value.id,
      offset,
      repeat.value === 'all',
    );
    if (!nextId) return;
    const next = queue.value.find((track) => track.id === nextId);
    if (next) void setCurrent(next, true);
    return;
  }

  const index = queue.value.findIndex((track) => track.id === current.value?.id);
  const nextIndex = index + offset;
  if (nextIndex < 0 || nextIndex >= queue.value.length) {
    if (repeat.value === 'all') {
      void setCurrent(queue.value[offset > 0 ? 0 : queue.value.length - 1] as MusicTrack, true);
    }
    return;
  }
  void setCurrent(queue.value[nextIndex] as MusicTrack, true);
}

function onEnded(): void {
  buffering.value = false;
  if (repeat.value === 'one') {
    if (audio.value) {
      audio.value.currentTime = 0;
      void audio.value.play().catch(() => undefined);
      schedulePushState(200);
    }
    return;
  }
  step(1);
}

function previous(): void {
  if (isRemoteControlling.value) {
    void sendRemote({ type: 'previous' });
    return;
  }
  if (!isActiveDevice.value) {
    step(-1);
    return;
  }
  if (audio.value && audio.value.currentTime > 3) {
    audio.value.currentTime = 0;
    currentTime.value = 0;
    schedulePushState(250);
    return;
  }
  step(-1);
}

/** 全局快捷键 / 键盘媒体键；窗口刚打开时由命令总线补发 */
function handleMusicCommand(command: MusicCommand): void {
  switch (command) {
    case 'toggle':
      togglePlay();
      return;
    case 'previous':
      previous();
      return;
    case 'next':
      step(1);
      return;
    case 'volume-up':
    case 'volume-down':
      changeVolumeBy(command === 'volume-up' ? 0.05 : -0.05);
      return;
  }
}

function seek(value: number): void {
  if (isRemoteControlling.value) {
    const position = clampPosition(value, duration.value);
    // 乐观更新：目标端回包前保持拖动位置，避免被尚未执行 seek 的旧心跳拉回去
    remoteSeekPending = { position, until: remoteClockNow() + REMOTE_SEEK_LOCK_MS };
    remoteAnchor.value = { position, at: remoteClockNow(), playing: remotePlaying.value };
    currentTime.value = position;
    if (remoteSeekTimer) {
      clearTimeout(remoteSeekTimer);
      remoteSeekTimer = null;
    }
    // 拖动过程中由 onSeekEnd 统一发送；键盘/媒体键等离散 seek 走短暂防抖
    if (remoteDragging) return;
    remoteSeekTimer = setTimeout(() => {
      remoteSeekTimer = null;
      if (remoteSeekPending) remoteSeekPending.until = remoteClockNow() + REMOTE_SEEK_LOCK_MS;
      void sendRemote({ type: 'seek', position }).then((ok) => {
        if (!ok && remoteSeekPending?.position === position) remoteSeekPending = null;
      });
    }, 160);
    return;
  }
  if (!isActiveDevice.value) {
    // 跟随其他设备时拖动进度视为接管本机播放，保持原来的播放/暂停意图。
    void takeOver(remotePlaying.value, value);
    return;
  }
  pendingSeek.value = null;
  if (audio.value) audio.value.currentTime = value;
  currentTime.value = value;
  syncMediaSessionPosition();
  schedulePushState(700);
}

function onSeekStart(): void {
  if (!isRemoteControlling.value) return;
  remoteDragging = true;
  if (remoteSeekTimer) {
    clearTimeout(remoteSeekTimer);
    remoteSeekTimer = null;
  }
  if (remoteSeekPending) remoteSeekPending.until = remoteClockNow() + REMOTE_SEEK_LOCK_MS;
}

function onSeekEnd(): void {
  const wasDragging = remoteDragging;
  remoteDragging = false;
  if (!wasDragging || !isRemoteControlling.value || !remoteSeekPending) return;
  if (remoteSeekTimer) {
    clearTimeout(remoteSeekTimer);
    remoteSeekTimer = null;
  }
  const position = remoteSeekPending.position;
  remoteSeekPending.until = remoteClockNow() + REMOTE_SEEK_LOCK_MS;
  void sendRemote({ type: 'seek', position }).then((ok) => {
    if (!ok && remoteSeekPending?.position === position) remoteSeekPending = null;
  });
}

function onTimeUpdate(): void {
  const player = audio.value;
  if (!player) return;
  // 跟随/远程控制时本地 audio 是暂停的，进度由远端锚点驱动；
  // 忽略 seek 触发的旧 timeupdate，避免把进度条改回去
  if (!isActiveDevice.value && player.paused) return;
  currentTime.value = player.currentTime;
  syncMediaSessionPosition();
}

function onLoadedMetadata(): void {
  const player = audio.value;
  if (!player) return;
  if (Number.isFinite(player.duration) && player.duration > 0) {
    duration.value = player.duration;
  }
  player.playbackRate = playbackRate.value;
  if (pendingSeek.value === null) {
    syncMediaSessionPosition();
    return;
  }

  // 跟随远端加载时按当前外推位置 seek，而不是使用很久前收到事件时的快照
  const desired = isActiveDevice.value ? pendingSeek.value : remotePositionNow();
  const total =
    Number.isFinite(player.duration) && player.duration > 0 ? player.duration : duration.value;
  const target = clampPosition(desired, total);
  player.currentTime = target;
  currentTime.value = target;
  pendingSeek.value = null;
  syncMediaSessionPosition();
  if (isActiveDevice.value && !suppressPush) schedulePushState(80);
}

function rememberPlayed(track: MusicTrack): void {
  if (!userId.value || !track.id) return;
  musicHistory.record(userId.value, track);
}

function onPlay(): void {
  playing.value = true;
  if (current.value) rememberPlayed(current.value);
  syncMediaSessionState();
  syncMediaSessionPosition();
  if (isActiveDevice.value && !suppressPush) schedulePushState(80);
}

/** 缓冲中：网络还没把要播的那一段送过来，按钮上转圈提示，避免看起来像卡死 */
function onAudioWaiting(): void {
  buffering.value = true;
}

function onAudioCanPlay(): void {
  buffering.value = false;
}

function onAudioPlaying(): void {
  buffering.value = false;
  playing.value = true;
}

function onPause(): void {
  playing.value = false;
  buffering.value = false;
  syncMediaSessionState();
  syncMediaSessionPosition();
  if (suppressPush) {
    suppressPush = false;
    return;
  }
  if (isActiveDevice.value) schedulePushState(80);
}

function togglePanel(): void {
  panelOpen.value = !panelOpen.value;
  if (panelOpen.value) sidebarOpen.value = false;
  if (panelOpen.value && !current.value) {
    if (!playbackReady.value) {
      pendingPanelAutoplay = true;
      return;
    }
    const first = visibleTracks.value[0];
    if (first) void playTrack(first);
  }
}

function closePlayerPanel(): void {
  panelOpen.value = false;
}

const playMode = computed<'all' | 'one' | 'shuffle'>(() => toPlayMode(repeat.value, shuffle.value));

function cyclePlayMode(): void {
  const next = playMode.value === 'all' ? 'one' : playMode.value === 'one' ? 'shuffle' : 'all';
  const nextShuffle = next === 'shuffle';
  const nextRepeat = next === 'one' ? 'one' : 'all';
  shuffle.value = nextShuffle;
  repeat.value = nextRepeat;
  // 非远程控制时切换模式只影响本机，不抢占共享播放会话
  if (!isRemoteControlling.value) return;
  remotePlayModePending = {
    repeat: nextRepeat,
    shuffle: nextShuffle,
    until: remoteClockNow() + REMOTE_VALUE_LOCK_MS,
  };
  void sendRemote({ type: 'playMode', repeat: nextRepeat, shuffle: nextShuffle }).then((ok) => {
    if (
      !ok &&
      remotePlayModePending?.repeat === nextRepeat &&
      remotePlayModePending.shuffle === nextShuffle
    ) {
      remotePlayModePending = null;
    }
  });
}

function playQueueTrack(track: MusicTrack): void {
  if (isRemoteControlling.value) {
    void sendRemote({
      type: 'playTrack',
      trackId: track.id,
      queue: queue.value.map((item) => item.id),
    });
    return;
  }
  if (current.value?.id === track.id) {
    togglePlay();
    return;
  }
  void setCurrent(track, true);
}

/** 从播放队列移除歌曲；删到当前歌曲时按随机顺序/原队列位置切到下一首并保持播放状态 */
function removeTracksFromQueue(ids: Iterable<string>, options: { advance?: boolean } = {}): void {
  const removed = new Set(ids);
  if (removed.size === 0) return;

  const currentId = current.value?.id;
  const currentRemoved = Boolean(currentId && removed.has(currentId));
  const index = currentId ? queue.value.findIndex((track) => track.id === currentId) : -1;
  let shuffleNextId: string | null = null;
  if (currentRemoved && currentId && shuffle.value) {
    const start = shuffleOrder.value.indexOf(currentId);
    if (start >= 0) {
      for (let offset = 1; offset < shuffleOrder.value.length; offset += 1) {
        const id = shuffleOrder.value[(start + offset) % shuffleOrder.value.length];
        if (id && !removed.has(id)) {
          shuffleNextId = id;
          break;
        }
      }
    }
  }

  queue.value = queue.value.filter((track) => !removed.has(track.id));
  reconcileShuffleOrder();

  if (!currentRemoved || options.advance === false) return;

  const next =
    (shuffleNextId ? queue.value.find((track) => track.id === shuffleNextId) : undefined) ??
    queue.value[Math.min(Math.max(index, 0), queue.value.length - 1)];
  if (next) {
    void setCurrent(next, playing.value);
    return;
  }

  audio.value?.pause();
  current.value = null;
  lastTrackId.value = '';
  currentTime.value = 0;
  duration.value = 0;
  pendingSeek.value = null;
  setLyrics(null);
  clearMediaSession();
}

function removeQueueTrack(trackId: string): void {
  if (!isActiveDevice.value) return;
  removeTracksFromQueue([trackId]);
  schedulePushState(120);
}

function clearQueue(): void {
  if (!isActiveDevice.value) return;
  queue.value = current.value ? [current.value] : [];
  reconcileShuffleOrder();
  schedulePushState(80);
}

watch(volume, (value) => {
  if (audio.value) audio.value.volume = value;
  scheduleDeviceUpdate();
});

/** 播放模式写回偏好；repeat='off' 只可能来自远端命令，不是 UI 选项，不写回避免污染偏好 */
watch([repeat, shuffle], () => {
  if (repeat.value === 'off') return;
  playModePref.value = toPlayMode(repeat.value, shuffle.value);
});

watch(
  () => current.value?.id,
  () => {
    if (pendingSeek.value !== null) return;
    currentTime.value = 0;
    duration.value = current.value?.duration ?? 0;
  },
);

const mediaSessionActions: MediaSessionAction[] = [
  'play',
  'pause',
  'previoustrack',
  'nexttrack',
  'seekbackward',
  'seekforward',
  'seekto',
];

function setMediaAction(
  action: MediaSessionAction,
  handler: ((details: MediaSessionActionDetails) => void) | null,
): void {
  try {
    navigator.mediaSession.setActionHandler(action, handler);
  } catch {
    // 浏览器不支持该动作时忽略
  }
}

/** 同步系统媒体通知上的播放进度（时长 / 已播放 / 可拖动进度条） */
function syncMediaSessionPosition(): void {
  if (!('mediaSession' in navigator) || !navigator.mediaSession.setPositionState) return;
  if (!current.value) return;

  const player = audio.value;
  const total =
    player && Number.isFinite(player.duration) && player.duration > 0
      ? player.duration
      : duration.value;
  if (!Number.isFinite(total) || total <= 0) return;

  const rate = player && player.playbackRate > 0 ? player.playbackRate : 1;
  const position = Math.min(Math.max(currentTime.value, 0), total);

  try {
    navigator.mediaSession.setPositionState({ duration: total, position, playbackRate: rate });
  } catch {
    // 参数非法时部分浏览器会抛错，忽略即可
  }
}

function syncMediaSessionState(): void {
  if (!('mediaSession' in navigator) || !current.value) return;
  navigator.mediaSession.playbackState = displayPlaying.value ? 'playing' : 'paused';
}

function clearMediaSession(): void {
  if (!('mediaSession' in navigator)) return;
  navigator.mediaSession.metadata = null;
  navigator.mediaSession.playbackState = 'none';
  for (const action of mediaSessionActions) setMediaAction(action, null);
}

function mediaSeekBy(offset: number): void {
  const player = audio.value;
  const base = isActiveDevice.value && player ? player.currentTime : currentTime.value;
  seek(Math.min(Math.max(base + offset, 0), duration.value || base + offset));
}

function updateMediaSession(): void {
  if (!('mediaSession' in navigator) || !current.value) {
    clearMediaSession();
    return;
  }

  navigator.mediaSession.metadata = new MediaMetadata({
    title: current.value.title,
    artist: current.value.artist,
    album: current.value.album,
    artwork: current.value.coverUrl
      ? [{ src: musicCoverThumb(current.value.coverUrl), sizes: '256x256', type: 'image/webp' }]
      : [],
  });

  setMediaAction('play', () => togglePlay());
  setMediaAction('pause', () => togglePlay());
  setMediaAction('previoustrack', previous);
  setMediaAction('nexttrack', () => step(1));
  setMediaAction('seekbackward', (details) => mediaSeekBy(-(details.seekOffset ?? 10)));
  setMediaAction('seekforward', (details) => mediaSeekBy(details.seekOffset ?? 10));
  setMediaAction('seekto', (details) => {
    if (details.action === 'seekto' && typeof details.seekTime === 'number') seek(details.seekTime);
  });

  syncMediaSessionState();
  syncMediaSessionPosition();
}

/* ------------------------------- 歌曲操作 ------------------------------- */

function patchTrack(updated: MusicTrack): void {
  const replace = (list: MusicTrack[]): MusicTrack[] =>
    list.map((track) => (track.id === updated.id ? { ...track, ...updated } : track));

  tracks.value = replace(tracks.value);
  favoriteTracks.value = replace(favoriteTracks.value);
  playlistTracks.value = replace(playlistTracks.value);
  publicPlaylistTracks.value = replace(publicPlaylistTracks.value);
}

function applyTrack(updated: MusicTrack, syncLyrics = true): void {
  patchTrack(updated);
  musicHistory.updateHistoryTrack(userId.value, updated.id, updated);
  queue.value = queue.value.map((track) =>
    track.id === updated.id ? { ...track, ...updated } : track,
  );

  if (current.value?.id === updated.id) {
    current.value = { ...current.value, ...updated };
    if (syncLyrics) {
      if (updated.lyrics !== undefined) {
        lyricsText.value = updated.lyrics;
        lyricsLines.value = parseLyrics(updated.lyrics);
      }
    }
  }
}

function applyTrackPatch(ids: string[], patch: Partial<MusicTrack>): void {
  const set = new Set(ids);
  const apply = (list: MusicTrack[]) =>
    list.map((track) => (set.has(track.id) ? { ...track, ...patch } : track));
  tracks.value = apply(tracks.value);
  favoriteTracks.value = apply(favoriteTracks.value);
  playlistTracks.value = apply(playlistTracks.value);
  publicPlaylistTracks.value = apply(publicPlaylistTracks.value);
  queue.value = apply(queue.value);
  for (const id of ids) {
    musicHistory.updateHistoryTrack(userId.value, id, patch);
  }
  if (current.value && set.has(current.value.id)) {
    current.value = { ...current.value, ...patch };
  }
}

/** 本地调整歌单歌曲数，避免一次增删后重新拉取整个歌单列表 */
function adjustPlaylistTrackCount(id: string, delta: number): void {
  if (!id || delta === 0) return;
  const patch = (playlist: MusicPlaylist): MusicPlaylist =>
    playlist.id === id
      ? { ...playlist, trackCount: Math.max(0, playlist.trackCount + delta) }
      : playlist;
  playlists.value = playlists.value.map(patch);
  publicPlaylists.value = publicPlaylists.value.map(patch);
  favoritePlaylists.value = favoritePlaylists.value.map(patch);
  if (publicPlaylistDetail.value?.id === id) {
    publicPlaylistDetail.value = {
      ...publicPlaylistDetail.value,
      trackCount: Math.max(0, publicPlaylistDetail.value.trackCount + delta),
    };
  }
}

/** 删除歌曲后按本地数据调整侧栏计数，替代整表重新加载 */
function applyRemovedTrackTotals(removed: MusicTrack[]): void {
  if (removed.length === 0) return;
  const userId = auth.user?.id;
  const ownRemoved = removed.filter((track) => track.ownerId === userId).length;
  mineTotal.value = Math.max(0, mineTotal.value - ownRemoved);
  allTotal.value = Math.max(0, allTotal.value - removed.length);
  videoTotal.value = Math.max(
    0,
    videoTotal.value - removed.filter((track) => track.hasVideo).length,
  );
  favoriteTotal.value = Math.max(
    0,
    favoriteTotal.value - removed.filter((track) => track.favorite).length,
  );
  if (ownRemoved > 0) trashTrackTotal.value += ownRemoved;
}

/** 从本地各歌曲列表移除歌曲，并同步曲库 / 当前歌单计数 */
function removeTracksLocally(ids: string[]): void {
  const removed = new Set(ids);
  if (removed.size === 0) return;

  const libraryRemoved = tracks.value.filter((track) => removed.has(track.id)).length;
  const playlistRemoved = playlistTracks.value.filter((track) => removed.has(track.id)).length;
  const publicRemoved = publicPlaylistTracks.value.filter((track) => removed.has(track.id)).length;

  tracks.value = tracks.value.filter((track) => !removed.has(track.id));
  favoriteTracks.value = favoriteTracks.value.filter((track) => !removed.has(track.id));
  playlistTracks.value = playlistTracks.value.filter((track) => !removed.has(track.id));
  publicPlaylistTracks.value = publicPlaylistTracks.value.filter((track) => !removed.has(track.id));

  if (libraryRemoved > 0) libraryTotal.value = Math.max(0, libraryTotal.value - libraryRemoved);
  if (playlistRemoved > 0 && currentPlaylistId.value) {
    adjustPlaylistTrackCount(currentPlaylistId.value, -playlistRemoved);
  }
  if (publicRemoved > 0 && currentPublicPlaylistId.value) {
    adjustPlaylistTrackCount(currentPublicPlaylistId.value, -publicRemoved);
  }

  // 只从当前播放队列移除被删歌曲；删到正在播放的歌曲时接续下一首，不重建整个队列
  removeTracksFromQueue(removed, { advance: isActiveDevice.value });
}

/** 从本地歌单列表移除歌单，替代重新拉取歌单列表 */
function removePlaylistsLocally(ids: string[]): void {
  const removed = new Set(ids);
  if (removed.size === 0) return;

  const userId = auth.user?.id;
  const ownRemoved = playlists.value.filter(
    (playlist) => removed.has(playlist.id) && playlist.ownerId === userId,
  ).length;

  playlists.value = playlists.value.filter((playlist) => !removed.has(playlist.id));
  publicPlaylists.value = publicPlaylists.value.filter((playlist) => !removed.has(playlist.id));
  favoritePlaylists.value = favoritePlaylists.value.filter((playlist) => !removed.has(playlist.id));
  if (ownRemoved > 0) trashPlaylistTotal.value += ownRemoved;

  if (currentPlaylistId.value && removed.has(currentPlaylistId.value)) {
    view.value = 'mine';
    playlistTracks.value = [];
  }
  if (publicPlaylistDetail.value && removed.has(publicPlaylistDetail.value.id)) {
    publicPlaylistDetail.value = null;
    publicPlaylistTracks.value = [];
    if (currentPublicPlaylistId.value) view.value = 'public';
  }
}

/** 从本地已加载的歌曲里按 id 取曲目，用于把新增歌曲放到当前歌单最前 */
function lookupLocalTracks(ids: string[]): MusicTrack[] {
  const pool = [
    ...visibleTracks.value,
    ...favoriteTracks.value,
    ...tracks.value,
    ...playlistTracks.value,
    ...publicPlaylistTracks.value,
    ...queue.value,
  ];
  const byId = new Map(pool.map((track) => [track.id, track]));
  return ids.map((id) => byId.get(id)).filter((track): track is MusicTrack => Boolean(track));
}

/** 上传成功后按当前排序插入本地曲库，避免整表刷新 */
function insertLibraryTrack(track: MusicTrack): void {
  if (!serverManagedView.value) return;
  if (!track.id || tracks.value.some((item) => item.id === track.id)) return;
  if (mvMode.value && !track.hasVideo) return;
  if (view.value === 'mine' && track.ownerId !== auth.user?.id) return;
  if (
    view.value === 'all' &&
    track.visibility !== 'public' &&
    track.ownerId !== auth.user?.id
  ) {
    return;
  }

  // 搜索视图是服务端过滤的，只有匹配当前关键词时才插入
  const needle = search.value.trim().toLowerCase();
  if (
    needle &&
    ![track.title, track.artist, track.album, track.ownerName].some((value) =>
      value.toLowerCase().includes(needle),
    )
  ) {
    return;
  }

  let index: number;
  if (sortKey.value === 'recent') {
    // 默认按创建时间倒序（最新在前），刚上传/恢复的歌曲必然最新，插到最前
    index = 0;
  } else {
    const compare = (a: MusicTrack, b: MusicTrack): number => {
      if (sortKey.value === 'title') return a.title.localeCompare(b.title, 'zh-CN');
      if (sortKey.value === 'artist') {
        return a.artist.localeCompare(b.artist, 'zh-CN') || a.title.localeCompare(b.title, 'zh-CN');
      }
      return a.album.localeCompare(b.album, 'zh-CN') || a.title.localeCompare(b.title, 'zh-CN');
    };
    index = tracks.value.findIndex((item) => compare(item, track) > 0);
  }
  tracks.value =
    index < 0
      ? [...tracks.value, track]
      : [...tracks.value.slice(0, index), track, ...tracks.value.slice(index)];
  libraryTotal.value += 1;
}

/** 恢复歌曲：回收站接口已返回完整曲目，可直接放回本地曲库 */
function insertRestoredTrack(track: MusicTrack): void {
  // 回收站接口为了安全不带 streamUrl，恢复时补上后端固定路径，避免再拉一次详情
  const restored = track.streamUrl
    ? track
    : { ...track, streamUrl: `/api/music/stream/${track.id}` };
  const userId = auth.user?.id;
  const visible = restored.visibility === 'public' || restored.ownerId === userId;
  if (restored.ownerId === userId) mineTotal.value += 1;
  if (visible) allTotal.value += 1;
  if (visible && restored.hasVideo) videoTotal.value += 1;
  if (visible && restored.favorite) favoriteTotal.value += 1;

  insertLibraryTrack(restored);
  if (
    restored.favorite &&
    favoritesLoaded.value &&
    !favoriteTracks.value.some((item) => item.id === restored.id)
  ) {
    const index = favoriteTracks.value.findIndex(
      (item) =>
        item.createdAt < restored.createdAt ||
        (item.createdAt === restored.createdAt && item.id < restored.id),
    );
    favoriteTracks.value =
      index < 0
        ? [...favoriteTracks.value, restored]
        : [...favoriteTracks.value.slice(0, index), restored, ...favoriteTracks.value.slice(index)];
  }
}

/** 恢复歌单：回收站接口已返回完整歌单，可直接放回本地列表 */
function restorePlaylistLocally(playlist: MusicPlaylist): void {
  const userId = auth.user?.id;
  if (playlist.ownerId === userId && !playlists.value.some((item) => item.id === playlist.id)) {
    playlists.value = [...playlists.value, playlist];
  }
}

/** 歌单拖拽排序：直接移动本地数组，不重新拉取歌单 */
function reorderPlaylistLocally(
  movedId: string,
  targetId: string,
  position: 'before' | 'after' | null,
): void {
  const list = [...playlists.value];
  const from = list.findIndex((playlist) => playlist.id === movedId);
  if (from < 0) return;
  const [moved] = list.splice(from, 1);
  if (!moved) return;

  if (!position) {
    list.push(moved);
  } else {
    const target = list.findIndex((playlist) => playlist.id === targetId);
    if (target < 0) return;
    list.splice(position === 'after' ? target + 1 : target, 0, moved);
  }
  playlists.value = list;
}

/** 歌单内歌曲拖拽排序：直接移动本地数组，不重新拉取歌单歌曲 */
function reorderPlaylistTracksLocally(
  movedIds: string[],
  targetId: string,
  position: 'before' | 'after',
): void {
  const moving = new Set(movedIds);
  if (moving.size === 0) return;
  const ordered = playlistTracks.value.filter((track) => moving.has(track.id));
  if (ordered.length === 0) return;
  const rest = playlistTracks.value.filter((track) => !moving.has(track.id));
  const target = rest.findIndex((track) => track.id === targetId);
  if (target < 0) return;
  const index = position === 'after' ? target + 1 : target;
  playlistTracks.value = [...rest.slice(0, index), ...ordered, ...rest.slice(index)];
}

async function toggleFavorite(track: MusicTrack): Promise<void> {
  if (!trackPending.start(track.id)) return;
  markSelfWrite();

  try {
    const updated = await musicApi.setFavorite(track.id, !track.favorite);
    applyTrack(updated, false);
    if (view.value === 'favorites') {
      if (!updated.favorite) {
        favoriteTracks.value = favoriteTracks.value.filter((item) => item.id !== updated.id);
      }
    } else if (favoritesLoaded.value) {
      // 在歌单等其他页面收藏/取消收藏时，同步维护已加载的收藏列表，避免进入收藏页显示旧数据
      favoriteTracks.value = updated.favorite
        ? [updated, ...favoriteTracks.value.filter((item) => item.id !== updated.id)]
        : favoriteTracks.value.filter((item) => item.id !== updated.id);
    }
    void loadCounts();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    trackPending.finish(track.id);
  }
}

function openEdit(track?: MusicTrack): void {
  const target = track ?? current.value;
  if (!target || !canEditTrack(target)) return;
  editTrack.value = target;
  editOpen.value = true;
}

function openVideoWindow(track: MusicTrack): void {
  if (!track.hasVideo || !track.videoUrl) {
    message.warning('这首歌还没有 MV');
    return;
  }
  audio.value?.pause();
  if (isRemoteControlling.value && remotePlaying.value) {
    void sendRemote({ type: 'pause' });
  }

  windows.open('video', {
    title: `${track.title} · MV`,
    key: `mv:${track.id}`,
    singleton: true,
    props: {
      src: track.videoUrl,
      poster: track.coverUrl || undefined,
      title: track.title,
      downloadUrl: track.videoUrl,
    },
  });
}

function onEditSaved(track: MusicTrack): void {
  markSelfWrite();
  applyTrack(track);
  message.success('歌曲信息已更新');
}

/** 后台 MV 上传 / 删除只同步列表和播放条，弹窗自己提示，避免误报「歌曲信息已更新」 */
function onEditPatched(track: MusicTrack): void {
  markSelfWrite();
  applyTrack(track);
  void loadCounts();
  // 「全部音乐 · MV」只展示带 MV 的歌曲，上传 / 删除会改变列表成员，按服务端分页重载
  if (mvMode.value) {
    libraryNextCursor.value = null;
    void loadServerTracks({ reset: true }).catch((error) =>
      message.error((error as Error).message),
    );
  }
}

function deleteTrack(track: MusicTrack): void {
  if (!canDeleteTrack(track)) return;
  dialog.warning({
    title: '删除音乐',
    content: `「${track.title}」会移入歌曲回收站，可在回收站中恢复。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        markSelfWrite();
        await musicApi.remove(track.id);
        applyRemovedTrackTotals([track]);
        removeTracksLocally([track.id]);
        schedulePushState(120);
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

/* ------------------------------- 播放历史 ------------------------------- */

function applyRemovedHistoryTracks(ids: string[], trackedTracks: MusicTrack[]): void {
  if (!userId.value || ids.length === 0) return;
  const localRemoved = lookupLocalTracks(ids);
  const idSet = new Set(ids);
  const fallback = trackedTracks.filter((track) => idSet.has(track.id));
  applyRemovedTrackTotals(localRemoved.length > 0 ? localRemoved : fallback);
  removeTracksLocally(ids);
  musicHistory.removeByTrackIds(userId.value, ids);
  schedulePushState(120);
}

function removeSelectedTrackIds(ids: Iterable<string>): void {
  if (selectedTrackIds.value.size === 0) return;
  const next = new Set(selectedTrackIds.value);
  let changed = false;
  for (const id of ids) {
    if (next.delete(id)) changed = true;
  }
  if (changed) selectedTrackIds.value = next;
}

function openHistoryRemove(track: MusicTrack): void {
  historyRemoveTarget.value = track;
  historyRemoveTrack.value = false;
  historyRemoveOpen.value = true;
}

async function confirmHistoryRemove(): Promise<void> {
  const track = historyRemoveTarget.value;
  if (!track || !userId.value || historyRemoving.value) return;
  const alsoRemove = historyRemoveTrack.value && canDeleteTrack(track);
  historyRemoving.value = true;
  try {
    if (alsoRemove) {
      markSelfWrite();
      await musicApi.remove(track.id);
      applyRemovedHistoryTracks([track.id], [track]);
    } else {
      musicHistory.removeByTrackIds(userId.value, [track.id]);
    }
    removeSelectedTrackIds([track.id]);
    historyRemoveOpen.value = false;
    message.success(alsoRemove ? '已删除历史记录，歌曲移入回收站' : '已删除历史记录');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    historyRemoving.value = false;
  }
}

function openHistoryBatchRemove(): void {
  if (selectedTracks.value.length === 0) return;
  historyBatchRemoveTrack.value = false;
  historyBatchRemoveOpen.value = true;
}

async function confirmHistoryBatchRemove(): Promise<void> {
  const tracks = [...selectedTracks.value];
  const ids = tracks.map((track) => track.id);
  if (ids.length === 0 || !userId.value || historyBatchRemoving.value) return;
  const alsoRemove = historyBatchRemoveTrack.value && canBatchDelete.value;
  historyBatchRemoving.value = true;
  const removedIds: string[] = [];
  let removed = 0;
  try {
    if (alsoRemove) {
      markSelfWrite();
      const result = await musicApi.removeTracks(ids);
      removed = result.removed;
      removedIds.push(...ids);
      applyRemovedHistoryTracks(removedIds, tracks);
    } else {
      musicHistory.removeByTrackIds(userId.value, ids);
    }
    clearTrackSelection();
    historyBatchRemoveOpen.value = false;
    message.success(
      alsoRemove
        ? `已删除 ${removedIds.length} 条历史记录，${removed} 首歌曲移入回收站`
        : `已删除 ${ids.length} 条历史记录`,
    );
  } catch (error) {
    message.error((error as Error).message);
    if (removedIds.length > 0) {
      applyRemovedHistoryTracks(removedIds, tracks);
      removeSelectedTrackIds(removedIds);
    }
  } finally {
    historyBatchRemoving.value = false;
  }
}

function confirmHistoryClear(): void {
  if (!userId.value) return;
  clearTrackSelection();
  trackSelecting.value = false;
  musicHistory.clearHistory(userId.value);
  historyClearOpen.value = false;
  message.success('已清空播放历史');
}

/* ------------------------------- 歌单 ------------------------------- */

function playlistMenuOptions(): DropdownOption[] {
  return [
    { label: '编辑歌单', key: 'edit' },
    { label: '分享歌单', key: 'share' },
    dividerOption('divider-delete'),
    dangerOption('删除歌单', 'delete'),
  ];
}

function onPlaylistMenu(playlist: MusicPlaylist, key: string | number): void {
  const value = String(key);
  if (value === 'edit') openPlaylistDialog(playlist);
  else if (value === 'share') {
    sharePlaylist.value = playlist;
    shareOpen.value = true;
  } else if (value === 'delete') deletePlaylist(playlist);
}

function togglePlaylistSelection(id: string): void {
  const next = new Set(selectedPlaylistIds.value);
  if (next.has(id)) next.delete(id);
  else next.add(id);
  selectedPlaylistIds.value = next;
  playlistSelectionAnchor.value = id;
}

function selectPlaylistRange(id: string): void {
  const ids = playlists.value.map((playlist) => playlist.id);
  const to = ids.indexOf(id);
  if (to < 0) return;
  const anchor = playlistSelectionAnchor.value;
  const from = anchor ? ids.indexOf(anchor) : -1;
  if (from < 0) {
    selectedPlaylistIds.value = new Set([id]);
    playlistSelectionAnchor.value = id;
    return;
  }
  const start = Math.min(from, to);
  const end = Math.max(from, to);
  selectedPlaylistIds.value = new Set(ids.slice(start, end + 1));
  playlistSelectionAnchor.value = id;
}

function clearPlaylistSelection(): void {
  selectedPlaylistIds.value = new Set();
  playlistSelectionAnchor.value = null;
}

function togglePlaylistSelectAll(): void {
  if (allPlaylistsSelected.value) {
    clearPlaylistSelection();
    return;
  }
  selectedPlaylistIds.value = new Set(playlists.value.map((playlist) => playlist.id));
  playlistSelectionAnchor.value = playlists.value[0]?.id ?? null;
}

function togglePlaylistSelectMode(): void {
  playlistSelecting.value = !playlistSelecting.value;
  if (playlistSelecting.value) {
    resetDragState();
    exitTrackSelectMode();
  } else clearPlaylistSelection();
}

function exitPlaylistSelectMode(): void {
  if (!playlistSelecting.value) return;
  clearPlaylistSelection();
  playlistSelecting.value = false;
}

onKeyStroke('Escape', () => {
  if (trackSelecting.value) exitTrackSelectMode();
  if (playlistSelecting.value) exitPlaylistSelectMode();
});

function onPlaylistRowClick(playlist: MusicPlaylist, event: MouseEvent): void {
  if (!playlistSelecting.value) {
    void selectView(`playlist:${playlist.id}`);
    return;
  }
  if (event.shiftKey) {
    event.preventDefault();
    selectPlaylistRange(playlist.id);
    return;
  }
  togglePlaylistSelection(playlist.id);
}

function onPlaylistPick(playlist: MusicPlaylist, event: MouseEvent): void {
  event.preventDefault();
  if (event.shiftKey) selectPlaylistRange(playlist.id);
  else togglePlaylistSelection(playlist.id);
}

/** 触摸端长按歌单：仅在已进入多选且存在选中项时从锚点做区间选择 */
function onPlaylistLongPress(playlist: MusicPlaylist): void {
  if (
    !playlistSelecting.value ||
    selectedPlaylistIds.value.size === 0 ||
    !playlistSelectionAnchor.value
  ) {
    return;
  }
  if (selectedPlaylistIds.value.has(playlist.id)) {
    playlistSelectionAnchor.value = playlist.id;
    return;
  }
  selectPlaylistRange(playlist.id);
}

async function batchPlaylistVisibility(value: string | number): Promise<void> {
  const ids = selectedOrderedPlaylistIds();
  if (ids.length === 0 || batchPlaylistBusy.value) return;
  const visibility = value === 'public' ? 'public' : 'private';
  batchPlaylistBusy.value = true;
  markSelfWrite();
  try {
    const result = await musicApi.batchPlaylistVisibility(ids, visibility);
    const ownerId = auth.user?.id;
    for (const id of ids) {
      const existing =
        playlists.value.find((playlist) => playlist.id === id) ??
        favoritePlaylists.value.find((playlist) => playlist.id === id) ??
        publicPlaylists.value.find((playlist) => playlist.id === id);
      if (!existing || existing.ownerId !== ownerId) continue;
      applyPlaylistUpdate({ ...existing, visibility });
    }
    message.success(
      `已将 ${result.updated} 个歌单设为${visibility === 'public' ? '公开' : '私密'}${
        result.skipped > 0 ? `，跳过 ${result.skipped} 个` : ''
      }`,
    );
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    clearPlaylistSelection();
    batchPlaylistBusy.value = false;
  }
}

function batchDeletePlaylists(): void {
  const ids = selectedOrderedPlaylistIds();
  if (ids.length === 0 || batchPlaylistBusy.value) return;
  dialog.warning({
    title: '批量删除歌单',
    content: `确定删除选中的 ${ids.length} 个歌单吗？歌单会进入回收站，歌曲本身不会被删除。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      batchPlaylistBusy.value = true;
      markSelfWrite();
      const succeeded: string[] = [];
      let removed = 0;
      try {
        const result = await musicApi.batchRemovePlaylists(ids);
        removed = result.removed;
        succeeded.push(...ids);
        message.success(`已删除 ${removed} 个歌单`);
      } catch (error) {
        message.error((error as Error).message);
      } finally {
        if (succeeded.length > 0) {
          removePlaylistsLocally(succeeded);
        }
        clearPlaylistSelection();
        batchPlaylistBusy.value = false;
      }
    },
  });
}

function openPlaylistDialog(playlist: MusicPlaylist | null = null): void {
  editingPlaylist.value = playlist;
  playlistName.value = playlist?.name ?? '';
  playlistVisibility.value = playlist?.visibility ?? 'private';
  playlistDialog.value = true;
  playlistGuard.markClean();
}

async function savePlaylist(): Promise<void> {
  if (playlistSaving.value) return;
  const name = playlistName.value.trim();
  if (!name) return;

  playlistSaving.value = true;
  markSelfWrite();
  try {
    if (editingPlaylist.value) {
      const updated = await musicApi.updatePlaylist(editingPlaylist.value.id, {
        name,
        visibility: playlistVisibility.value,
      });
      applyPlaylistUpdate(updated);
      closePlaylistNow();
      message.success('歌单已更新');
    } else {
      const playlist = await musicApi.createPlaylist(name, playlistVisibility.value);
      if (!playlists.value.some((item) => item.id === playlist.id)) {
        playlists.value = [...playlists.value, playlist];
      }
      closePlaylistNow();
      await selectView(`playlist:${playlist.id}`);
    }
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    playlistSaving.value = false;
  }
}

function deletePlaylist(playlist: MusicPlaylist): void {
  dialog.warning({
    title: '删除歌单',
    content: `「${playlist.name}」会移入歌单回收站（不会删除歌曲）。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        markSelfWrite();
        await musicApi.removePlaylist(playlist.id);
        removePlaylistsLocally([playlist.id]);
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

async function openAddToPlaylist(track: MusicTrack): Promise<void> {
  addTrackIds.value = [track.id];
  try {
    await ensureAllPlaylists();
  } catch (error) {
    message.error((error as Error).message);
  }
  addDialog.value = true;
}

const addMenuOptions: DropdownOption[] = [
  { label: '加入歌单…', key: 'playlist' },
  { label: '加入播放列表', key: 'queue' },
];

async function onAddMenuSelect(ids: string[], key: string | number): Promise<void> {
  if (ids.length === 0) return;
  if (String(key) === 'playlist') {
    addTrackIds.value = ids;
    try {
      await ensureAllPlaylists();
    } catch (error) {
      message.error((error as Error).message);
    }
    addDialog.value = true;
  } else if (String(key) === 'queue') {
    addTracksToQueue(ids);
  }
}

function addTracksToQueue(ids: string[]): void {
  if (isRemoteControlling.value) {
    message.warning('远程控制时无法修改本机播放列表，请先退出远程控制');
    return;
  }
  if (!isActiveDevice.value) {
    message.warning('当前正在同步其他设备，请先在此设备播放后再修改播放列表');
    return;
  }
  const pool = [
    ...visibleTracks.value,
    ...favoriteTracks.value,
    ...tracks.value,
    ...playlistTracks.value,
    ...publicPlaylistTracks.value,
    ...queue.value,
  ];
  const byId = new Map(pool.map((track) => [track.id, track]));
  const additions = ids
    .map((id) => byId.get(id))
    .filter((track): track is MusicTrack => Boolean(track));
  if (additions.length === 0) return;

  const existing = new Set(queue.value.map((track) => track.id));
  const fresh = additions.filter((track) => !existing.has(track.id));
  if (fresh.length === 0) {
    message.info('所选歌曲已在播放列表中');
    return;
  }

  queue.value = [...queue.value, ...fresh];
  if (!current.value) {
    if (shuffle.value) {
      shuffleOrder.value = createShuffleOrder(
        queue.value.map((track) => track.id),
        fresh[0]!.id,
      );
    }
    void setCurrent(fresh[0]!, false);
  } else {
    reconcileShuffleOrder();
    schedulePushState(80);
  }
  message.success(`已添加 ${fresh.length} 首到播放列表`);
}

async function addToPlaylist(playlist: MusicPlaylist): Promise<void> {
  const ids = addTrackIds.value;
  if (ids.length === 0 || addPlaylistBusy.value) return;

  addPlaylistBusy.value = playlist.id;
  markSelfWrite();
  let added = 0;
  let skipped = 0;
  const processedIds: string[] = [];
  try {
    if (ids.length === 1) {
      const result = await musicApi.addToPlaylist(playlist.id, ids[0]!);
      added = result.added;
      processedIds.push(...ids);
    } else {
      const result = await musicApi.addToPlaylistBatch(playlist.id, ids);
      added = result.added;
      skipped = result.skipped;
      processedIds.push(...ids);
    }
    message.success(
      skipped > 0
        ? `已添加 ${added} 首到「${playlist.name}」，跳过 ${skipped} 首重复歌曲`
        : `已添加 ${added} 首到「${playlist.name}」`,
    );
    addDialog.value = false;
    clearTrackSelection();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    if (added > 0) adjustPlaylistTrackCount(playlist.id, added);
    if (view.value === `playlist:${playlist.id}` && processedIds.length > 0) {
      const existing = new Set(playlistTracks.value.map((track) => track.id));
      const additions = lookupLocalTracks(processedIds).filter((track) => !existing.has(track.id));
      if (additions.length > 0) playlistTracks.value = [...additions, ...playlistTracks.value];
    }
    addPlaylistBusy.value = '';
  }
}

async function removeFromCurrentPlaylist(track: MusicTrack): Promise<void> {
  const playlistId = currentPlaylistId.value;
  if (!playlistId || !removeTrackPending.start(track.id)) return;

  markSelfWrite();
  try {
    await musicApi.removeFromPlaylist(playlistId, track.id);
    playlistTracks.value = playlistTracks.value.filter((item) => item.id !== track.id);
    adjustPlaylistTrackCount(playlistId, -1);
    message.success('已从歌单移除');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    removeTrackPending.finish(track.id);
  }
}

async function batchRemoveFromCurrentPlaylist(): Promise<void> {
  const playlistId = currentPlaylistId.value;
  const ids = selectedOrderedTrackIds();
  if (!playlistId || ids.length === 0 || batchTrackBusy.value) return;
  batchTrackBusy.value = true;
  markSelfWrite();
  const succeeded: string[] = [];
  let removed = 0;
  try {
    const result = await musicApi.removeFromPlaylistBatch(playlistId, ids);
    removed = result.removed;
    succeeded.push(...ids);
    message.success(`已从歌单移除 ${removed} 首`);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    if (succeeded.length > 0) {
      const removedIds = new Set(succeeded);
      playlistTracks.value = playlistTracks.value.filter((track) => !removedIds.has(track.id));
      if (removed > 0) adjustPlaylistTrackCount(playlistId, -removed);
    }
    clearTrackSelection();
    batchTrackBusy.value = false;
  }
}

async function batchSetVisibility(value: string | number): Promise<void> {
  const ids = selectedOrderedTrackIds();
  if (ids.length === 0 || batchTrackBusy.value) return;
  const visibility: MusicVisibility = value === 'public' ? 'public' : 'private';
  batchTrackBusy.value = true;
  markSelfWrite();
  const localIds = selectedTracks.value.filter(canEditTrack).map((track) => track.id);
  try {
    const result = await musicApi.batchTrackVisibility(ids, visibility);
    if (result.updated > 0) {
      if (localIds.length > 0) applyTrackPatch(localIds, { visibility });
      message.success(
        `已将 ${result.updated} 首歌曲设为${visibility === 'public' ? '公开' : '私密'}${
          result.skipped > 0 ? `，跳过 ${result.skipped} 首非本人歌曲` : ''
        }`,
      );
    } else {
      message.warning('只能修改自己上传的歌曲');
    }
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    clearTrackSelection();
    batchTrackBusy.value = false;
  }
}

async function batchSetFavorite(favorite: boolean): Promise<void> {
  const ids = selectedOrderedTrackIds();
  if (ids.length === 0 || batchFavoriteBusy.value) return;

  batchFavoriteBusy.value = true;
  markSelfWrite();
  const selected = [...selectedTracks.value];
  try {
    const result = await musicApi.setTracksFavorite(ids, favorite);
    applyTrackPatch(ids, { favorite });
    const changed = new Set(ids);
    if (!favorite && view.value === 'favorites') {
      favoriteTracks.value = favoriteTracks.value.filter((track) => !changed.has(track.id));
    } else if (view.value !== 'favorites' && favoritesLoaded.value) {
      // 与单曲收藏保持一致：批量收藏后立即补齐已加载的收藏缓存
      if (favorite) {
        const additions = selected.filter((track) => changed.has(track.id));
        favoriteTracks.value = [
          ...additions,
          ...favoriteTracks.value.filter((track) => !changed.has(track.id)),
        ];
      } else {
        favoriteTracks.value = favoriteTracks.value.filter((track) => !changed.has(track.id));
      }
    }
    message.success(favorite ? `已收藏 ${result.updated} 首` : `已取消收藏 ${result.updated} 首`);
    void loadCounts();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    clearTrackSelection();
    batchFavoriteBusy.value = false;
  }
}

function onBatchMoreSelect(key: string | number): void {
  if (key === 'remove') {
    void batchRemoveFromCurrentPlaylist();
  } else if (key === 'history-remove') {
    openHistoryBatchRemove();
  } else if (key === 'delete') {
    batchDeleteTracks();
  }
}

function batchDeleteTracks(): void {
  const ids = selectedOrderedTrackIds();
  if (ids.length === 0 || batchTrackBusy.value) return;
  if (!canBatchDelete.value) {
    message.warning('选中的歌曲里有不能删除的歌曲');
    return;
  }
  dialog.warning({
    title: '删除歌曲',
    content: `选中的 ${ids.length} 首歌曲会移入歌曲回收站，可在回收站中恢复。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      batchTrackBusy.value = true;
      markSelfWrite();
      const succeeded: string[] = [];
      let removed = 0;
      try {
        const result = await musicApi.removeTracks(ids);
        removed = result.removed;
        succeeded.push(...ids);
        message.success(`已删除 ${removed} 首歌曲`);
      } catch (error) {
        message.error((error as Error).message);
      } finally {
        if (succeeded.length > 0) {
          applyRemovedTrackTotals(lookupLocalTracks(succeeded));
          removeTracksLocally(succeeded);
        }
        clearTrackSelection();
        batchTrackBusy.value = false;
      }
    },
  });
}

/** 歌单多选或歌曲多选 / 公开歌单视图下禁止拖拽排序 */
const canDragPlaylist = computed(() => !playlistSelecting.value);
const canDragTrack = computed(() => !currentPublicPlaylistId.value && !trackSelecting.value);

function resetDragState(): void {
  draggingTrackIds.value = [];
  draggingPlaylistId.value = null;
  dropPlaylistId.value = null;
  dropPlaylistPosition.value = null;
  dropTrackId.value = null;
  dropTrackPosition.value = null;
}

function onTrackDragStart(track: MusicTrack, event: DragEvent): void {
  if (!canDragTrack.value) return;
  const ids = selectedTrackIds.value.has(track.id) ? selectedOrderedTrackIds() : [track.id];
  draggingTrackIds.value = ids;
  draggingPlaylistId.value = null;
  if (event.dataTransfer) {
    event.dataTransfer.effectAllowed = 'copyMove';
    event.dataTransfer.setData('application/x-haven-tracks', JSON.stringify(ids));
  }
}

function onPlaylistDragStart(playlist: MusicPlaylist, event: DragEvent): void {
  if (!canDragPlaylist.value) return;
  draggingPlaylistId.value = playlist.id;
  draggingTrackIds.value = [];
  if (event.dataTransfer) {
    event.dataTransfer.effectAllowed = 'move';
    event.dataTransfer.setData('application/x-haven-playlist', playlist.id);
  }
}

function onPlaylistDragOver(playlist: MusicPlaylist, event: DragEvent): void {
  if (!canDragPlaylist.value || (!draggingTrackIds.value.length && !draggingPlaylistId.value))
    return;
  if (draggingPlaylistId.value === playlist.id) {
    dropPlaylistId.value = '';
    dropPlaylistPosition.value = null;
    return;
  }
  event.preventDefault();
  event.stopPropagation();

  if (draggingPlaylistId.value) {
    const rect = (event.currentTarget as HTMLElement).getBoundingClientRect();
    dropPlaylistPosition.value = event.clientY - rect.top < rect.height / 2 ? 'before' : 'after';
  } else {
    dropPlaylistPosition.value = null;
  }
  dropPlaylistId.value = playlist.id;
}

function onPlaylistDragLeave(playlist: MusicPlaylist): void {
  if (dropPlaylistId.value === playlist.id) {
    dropPlaylistId.value = null;
    dropPlaylistPosition.value = null;
  }
}

async function onPlaylistDrop(playlist: MusicPlaylist): Promise<void> {
  if (!canDragPlaylist.value) {
    resetDragState();
    return;
  }
  const trackIds = [...draggingTrackIds.value];
  const playlistId = draggingPlaylistId.value;
  const position = dropPlaylistPosition.value;
  resetDragState();
  if (!trackIds.length && !playlistId) return;

  markSelfWrite();
  try {
    if (trackIds.length > 0) {
      let added = 0;
      let skipped = 0;
      const processedIds: string[] = [];
      try {
        const result = await musicApi.addToPlaylistBatch(playlist.id, trackIds);
        added = result.added;
        skipped = result.skipped;
        processedIds.push(...trackIds);
        message.success(
          skipped > 0
            ? `已添加 ${added} 首到「${playlist.name}」，跳过 ${skipped} 首重复歌曲`
            : `已添加 ${added} 首到「${playlist.name}」`,
        );
        clearTrackSelection();
      } finally {
        if (added > 0) adjustPlaylistTrackCount(playlist.id, added);
        if (currentPlaylistId.value === playlist.id && processedIds.length > 0) {
          const existing = new Set(playlistTracks.value.map((track) => track.id));
          const additions = lookupLocalTracks(processedIds).filter(
            (track) => !existing.has(track.id),
          );
          if (additions.length > 0) playlistTracks.value = [...additions, ...playlistTracks.value];
        }
      }
      return;
    }

    if (playlistId && playlistId !== playlist.id) {
      const updated = await musicApi.positionPlaylist(playlistId, {
        beforeId: position === 'before' ? playlist.id : null,
        afterId: position === 'after' ? playlist.id : null,
      });
      applyPlaylistUpdate(updated);
      reorderPlaylistLocally(playlistId, playlist.id, position);
      // 重排后排序键会变，按已加载深度重载一次，保证游标与顺序一致
      void loadPlaylists({ reset: false }).catch((error) =>
        message.error((error as Error).message),
      );
    }
  } catch (error) {
    message.error((error as Error).message);
  }
}

function onTrackDragOver(track: MusicTrack, event: DragEvent): void {
  if (!canDragTrack.value || !manualPlaylistOrder.value || !draggingTrackIds.value.length) return;
  if (draggingTrackIds.value.includes(track.id)) return;
  event.preventDefault();
  event.stopPropagation();
  const rect = (event.currentTarget as HTMLElement).getBoundingClientRect();
  dropTrackId.value = track.id;
  dropTrackPosition.value = event.clientY - rect.top < rect.height / 2 ? 'before' : 'after';
}

function onTrackDragLeave(track: MusicTrack): void {
  if (dropTrackId.value === track.id) {
    dropTrackId.value = null;
    dropTrackPosition.value = null;
  }
}

async function onTrackDrop(track: MusicTrack): Promise<void> {
  if (!canDragTrack.value) {
    resetDragState();
    return;
  }
  const playlistId = currentPlaylistId.value;
  const ids = draggingTrackIds.value.filter((id) => id !== track.id);
  const position = dropTrackPosition.value ?? 'before';
  resetDragState();
  if (!playlistId || ids.length === 0) return;

  markSelfWrite();
  try {
    await musicApi.positionPlaylistTracks(playlistId, ids, {
      beforeId: position === 'before' ? track.id : null,
      afterId: position === 'after' ? track.id : null,
    });
    reorderPlaylistTracksLocally(ids, track.id, position);
    clearTrackSelection();
  } catch (error) {
    message.error((error as Error).message);
  }
}

const currentPlaylist = computed(() => {
  const id = currentPlaylistId.value;
  if (!id) return null;
  return (
    playlists.value.find((playlist) => playlist.id === id) ??
    (currentPlaylistMeta.value?.id === id ? currentPlaylistMeta.value : null)
  );
});

function applyPlaylistUpdate(updated: MusicPlaylist): void {
  playlists.value = playlists.value.some((playlist) => playlist.id === updated.id)
    ? playlists.value.map((playlist) => (playlist.id === updated.id ? updated : playlist))
    : playlists.value;
  if (currentPlaylistMeta.value?.id === updated.id) currentPlaylistMeta.value = updated;
  publicPlaylists.value = publicPlaylists.value.map((playlist) =>
    playlist.id === updated.id ? updated : playlist,
  );
  favoritePlaylists.value = favoritePlaylists.value
    .map((playlist) => (playlist.id === updated.id ? updated : playlist))
    .filter((playlist) => playlist.favorite);
  if (publicPlaylistDetail.value?.id === updated.id) publicPlaylistDetail.value = updated;
}

async function togglePublicPlaylistFavorite(playlist: MusicPlaylist): Promise<void> {
  const key = `${playlist.id}:favorite`;
  if (!playlistPending.start(key)) return;
  markSelfWrite();

  try {
    const updated = await musicApi.favoritePlaylist(playlist.id, !playlist.favorite);
    applyPlaylistUpdate(updated);
    void loadCounts();
    // 收藏歌单分页后，新收藏项不在已加载页里；正在浏览时重新拉第一页
    if (view.value === 'favorites' && favoritesTab.value === 'playlists') {
      void loadFavoritePlaylists({ reset: true }).catch(() => undefined);
    }
    message.success(updated.favorite ? '已收藏歌单' : '已取消收藏');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    playlistPending.finish(key);
  }
}

async function copyPublicPlaylist(playlist: MusicPlaylist): Promise<void> {
  const key = `${playlist.id}:copy`;
  if (!playlistPending.start(key)) return;
  markSelfWrite();

  try {
    const created = await musicApi.copyPlaylist(playlist.id);
    if (!playlists.value.some((item) => item.id === created.id)) {
      playlists.value = [...playlists.value, created];
    }
    message.success(`已复制到「${created.name}」`);
    await selectView(`playlist:${created.id}`);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    playlistPending.finish(key);
  }
}

async function openPublicPlaylist(playlist: MusicPlaylist): Promise<void> {
  await selectView(`public-playlist:${playlist.id}`);
}

async function toggleCurrentPlaylistVisibility(): Promise<void> {
  const playlist = currentPlaylist.value;
  if (!playlist || playlistVisibilityBusy.value) return;

  playlistVisibilityBusy.value = true;
  markSelfWrite();
  try {
    const updated = await musicApi.updatePlaylist(playlist.id, {
      visibility: playlist.visibility === 'public' ? 'private' : 'public',
    });
    applyPlaylistUpdate(updated);
    message.success(updated.visibility === 'public' ? '歌单已公开' : '歌单已设为私密');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    playlistVisibilityBusy.value = false;
  }
}

/* ------------------------------- 上传 ------------------------------- */

function pickFiles(): void {
  fileInput.value?.click();
}

function openUploadDialog(): void {
  const playingPlaylist = currentPlaylist.value;
  const viewingOwnPlaylist =
    Boolean(currentPlaylistId.value) && playingPlaylist?.ownerId === auth.user?.id;
  uploadPlaylistId.value =
    viewingOwnPlaylist && currentPlaylistId.value ? currentPlaylistId.value : '';
  uploadFiles.value = [];
  uploadDialog.value = true;
  void ensureAllPlaylists().catch((error) => message.error((error as Error).message));
}

function closeUploadDialog(): void {
  uploadDialog.value = false;
  uploadFiles.value = [];
}

/** 上传成功后同步目标歌单的计数与当前歌单曲目列表 */
async function syncUploadPlaylist(playlistId: string): Promise<void> {
  try {
    const detail = await musicApi.playlist(playlistId);
    applyPlaylistUpdate(detail.playlist);
    if (currentPlaylistId.value === playlistId) {
      currentPlaylistMeta.value = detail.playlist;
      playlistTracks.value = detail.tracks;
    }
  } catch {
    // 目标歌单可能在弹窗打开后被删除，此时上传本身已失败或无需同步
  }
}

async function upload(
  files: File[],
  playlistId: string | null,
  visibility: MusicVisibility,
): Promise<void> {
  if (!files.length) return;

  markSelfWrite();
  try {
    const started = files.map((file) =>
      uploads.enqueue({
        target: 'music',
        file,
        meta: { visibility, ...(playlistId ? { playlistId } : {}) },
        onSuccess: (result) => {
          const track = result as MusicTrack & { duplicate?: boolean; restored?: boolean };
          if (!track?.id) return;
          if (track.duplicate && !track.restored) return;
          insertLibraryTrack(track);
        },
      }),
    );

    const outcomes = await Promise.all(started.map((item) => item.done));
    let added = 0;
    let skipped = 0;
    let restoredFromTrash = 0;
    const errors: string[] = [];

    for (const outcome of outcomes) {
      if (!outcome.ok) {
        if (outcome.error) errors.push(outcome.error.message);
        continue;
      }
      const track = outcome.result as MusicTrack & { duplicate?: boolean; restored?: boolean };
      if (track.duplicate && !track.restored) {
        skipped += 1;
      } else {
        added += 1;
        mineTotal.value += 1;
        allTotal.value += 1;
        if (track.duplicate && track.restored) restoredFromTrash += 1;
      }
    }
    if (restoredFromTrash > 0) {
      trashTrackTotal.value = Math.max(0, trashTrackTotal.value - restoredFromTrash);
    }

    if (playlistId && added + skipped > 0) {
      await syncUploadPlaylist(playlistId);
    }

    const playlistName = playlistId
      ? playlists.value.find((playlist) => playlist.id === playlistId)?.name
      : '';
    const playlistSuffix = playlistId
      ? playlistName
        ? `，已加入歌单「${playlistName}」`
        : '，已加入所选歌单'
      : '';

    if (added > 0 || skipped > 0) {
      if (skipped > 0) {
        message.success(
          playlistId
            ? `新增 ${added} 首，${skipped} 首已存在${playlistSuffix}`
            : `新增 ${added} 首，${skipped} 首已存在，已跳过`,
        );
      } else {
        message.success(`已上传 ${added} 首音乐${playlistSuffix}`);
      }
    }
    if (errors.length > 0) message.error(errors.slice(0, 2).join('；'));
  } finally {
    markSelfWrite();
    if (fileInput.value) fileInput.value.value = '';
  }
}

function confirmUpload(): void {
  const files = uploadFiles.value;
  if (!files.length) return;
  const playlistId = uploadPlaylistId.value || null;
  const visibility = uploadVisibility.value;
  uploadDialog.value = false;
  uploadFiles.value = [];
  void upload(files, playlistId, visibility);
}

function onFileChange(event: Event): void {
  const input = event.target as HTMLInputElement;
  uploadFiles.value = Array.from(input.files ?? []);
  input.value = '';
}
</script>

<template>
  <div ref="root" class="music-app" :class="{ compact }" @dragend="resetDragState">
    <TopProgress :active="listRefreshing" />
    <div v-if="sidebarOpen" class="backdrop" @click="sidebarOpen = false" />

    <aside class="sidebar h-sidebar" :class="{ open: sidebarOpen }">
      <nav class="nav">
        <button :class="{ active: view === 'public' }" @click="selectView('public')">
          <IconGlobe />
          <span>公开歌单</span>
          <span class="count">{{ publicPlaylistTotal }}</span>
        </button>
        <button :class="{ active: view === 'all' }" @click="selectView('all')">
          <IconListMusic />
          <span>全部音乐</span>
          <span class="count">{{ allCount }}</span>
        </button>
        <button :class="{ active: view === 'mine' }" @click="selectView('mine')">
          <IconMusic />
          <span>我的音乐</span>
          <span class="count">{{ mineCount }}</span>
        </button>
        <button :class="{ active: view === 'favorites' }" @click="selectView('favorites')">
          <IconHeart />
          <span>我的收藏</span>
          <span class="count">{{ favoriteCount }}</span>
        </button>
        <button :class="{ active: view === 'history' }" @click="selectView('history')">
          <IconHistory />
          <span>播放历史</span>
          <span class="count">{{ historyEntries.length }}</span>
        </button>
      </nav>

      <div class="playlist-head h-sidebar-section">
        <div class="playlist-head-actions h-sidebar-section-actions">
          <MultiSelectButton
            :active="playlistSelecting"
            size="tiny"
            @toggle="togglePlaylistSelectMode"
          />
          <NButton
            class="h-icon-btn"
            quaternary
            size="tiny"
            title="新建歌单"
            aria-label="新建歌单"
            @click="openPlaylistDialog()"
          >
            <template #icon><IconPlus /></template>
          </NButton>
        </div>
      </div>

      <SelectionBar
        v-if="selectedPlaylistCount > 0"
        :count="selectedPlaylistCount"
        :all-selected="allPlaylistsSelected"
        @toggle-all="togglePlaylistSelectAll"
        @clear="exitPlaylistSelectMode"
      >
        <NDropdown
          trigger="click"
          size="small"
          :options="playlistBatchVisibilityOptions"
          :disabled="batchPlaylistBusy"
          @select="batchPlaylistVisibility"
        >
          <NButton size="tiny" :disabled="batchPlaylistBusy">可见性</NButton>
        </NDropdown>
        <NButton
          size="tiny"
          type="error"
          ghost
          :loading="batchPlaylistBusy"
          :disabled="batchPlaylistBusy"
          @click="batchDeletePlaylists"
          >删除</NButton
        >
      </SelectionBar>

      <div
        class="playlists"
        :data-long-press-select="playlistSelecting && selectedPlaylistIds.size > 0 ? '' : undefined"
      >
        <NVirtualList
          v-if="playlists.length > 0"
          ref="playlistListRef"
          class="playlist-virtual h-vl-inset-x"
          :style="{ '--playlist-row-height': `${playlistRowSize}px` }"
          :items="playlists"
          :item-size="playlistRowSize"
          key-field="id"
          ignore-item-resize
          :padding-bottom="4 + sidebarBottomInset"
          @scroll="onPlaylistListScroll"
        >
          <template #default="{ item: playlist }">
            <div
              class="playlist"
              :class="{
                active: view === `playlist:${playlist.id}`,
                selected: selectedPlaylistIds.has(playlist.id),
                dragging: draggingPlaylistId === playlist.id,
                'drop-target': dropPlaylistId === playlist.id && !dropPlaylistPosition,
                'drop-before': dropPlaylistId === playlist.id && dropPlaylistPosition === 'before',
                'drop-after': dropPlaylistId === playlist.id && dropPlaylistPosition === 'after',
              }"
              :draggable="canDragPlaylist"
              v-long-press="() => onPlaylistLongPress(playlist)"
              @click="onPlaylistRowClick(playlist, $event)"
              @dragstart="onPlaylistDragStart(playlist, $event)"
              @dragover="onPlaylistDragOver(playlist, $event)"
              @dragleave="onPlaylistDragLeave(playlist)"
              @drop.stop.prevent="onPlaylistDrop(playlist)"
            >
              <SelectionCheck
                v-if="playlistSelecting"
                class="playlist-pick"
                :checked="selectedPlaylistIds.has(playlist.id)"
                :label="`选择歌单 ${playlist.name}`"
                @pick="onPlaylistPick(playlist, $event)"
              />
              <span class="playlist-cover">
                <img
                  v-if="playlist.coverUrl && !failedCovers[playlist.id]"
                  :src="musicCoverThumb(playlist.coverUrl)"
                  alt=""
                  loading="lazy"
                  @error="onCoverError(playlist.id)"
                />
                <IconMusic v-else class="playlist-icon" />
              </span>
              <MarqueeText class="playlist-name" mode="hover" :speed="30" :text="playlist.name" />
              <span v-if="playlist.visibility === 'private'" class="playlist-visibility">私密</span>
              <span class="count">{{ playlist.trackCount }}</span>
              <NDropdown
                trigger="click"
                size="small"
                placement="bottom-end"
                :options="playlistMenuOptions()"
                @select="(key) => onPlaylistMenu(playlist, key)"
              >
                <NButton
                  quaternary
                  size="tiny"
                  class="playlist-more h-icon-btn"
                  title="更多"
                  aria-label="更多"
                  @click.stop
                >
                  <template #icon><IconEllipsis /></template>
                </NButton>
              </NDropdown>
            </div>
          </template>
        </NVirtualList>
        <CatEmpty v-else size="xs" text="还没有歌单" hint="建一个歌单，把喜欢的歌收进来" />

        <BackToTop
          :container="playlistScrollContainer"
          offset-right="0.5rem"
          offset-bottom="0.5rem"
        />
      </div>

      <footer class="side-foot h-sidebar-foot">
        <button
          type="button"
          class="foot-btn h-sidebar-foot-btn"
          :title="trashButtonTitle"
          @click="openMusicTrash('tracks')"
        >
          <TrashIcon />
          <span>回收站</span>
          <span v-if="trashGrandTotal > 0" class="h-sidebar-count">
            {{ trashGrandTotal > 99 ? '99+' : trashGrandTotal }}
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
          title="音乐库"
          aria-label="音乐库"
          @click="sidebarOpen = !sidebarOpen"
        >
          <template #icon><IconPanelLeft /></template>
        </NButton>

        <div class="search-wrap">
          <SearchInput
            v-model="searchText"
            :placeholder="searchPlaceholder"
            :busy="loading || filterLoading"
            @search="submitSearch"
          />
        </div>

        <MultiSelectButton :active="trackSelecting" @toggle="toggleTrackSelectMode" />

        <NButton
          size="small"
          type="primary"
          class="upload-btn"
          title="上传音乐"
          aria-label="上传音乐"
          @click="openUploadDialog"
        >
          <template #icon><IconUpload /></template>
          <span v-if="!compact" class="upload-text">上传</span>
        </NButton>
      </header>

      <div class="content">
        <div v-if="view === 'favorites'" class="favorites-tabs">
          <button
            :class="{ active: favoritesTab === 'tracks' }"
            @click="selectFavoritesTab('tracks')"
          >
            收藏歌曲
            <span>{{ favoriteTotal }}</span>
          </button>
          <button
            :class="{ active: favoritesTab === 'playlists' }"
            @click="selectFavoritesTab('playlists')"
          >
            收藏歌单
            <span>{{ favoritePlaylistTotal }}</span>
          </button>
        </div>

        <section v-if="view === 'public'" class="library">
          <div class="library-head">
            <span>公开歌单</span>
            <span class="library-count">{{ publicPlaylistTotal }} 个</span>
          </div>

          <ListSkeleton
            v-if="(loading || filterLoading) && visiblePublicPlaylists.length === 0"
            variant="list"
            :count="6"
          />
          <CatEmpty
            v-else-if="visiblePublicPlaylists.length === 0"
            size="sm"
            :text="search ? '没有匹配的公开歌单' : '还没有公开歌单'"
            :hint="search ? '换个关键词试试' : '等朋友分享，或先看看全部音乐'"
          />

          <NVirtualList
            v-else
            ref="publicPlaylistListRef"
            class="public-playlist-list h-vl-inset-x"
            :style="{ '--public-playlist-row-height': `${publicPlaylistRowSize}px` }"
            :items="visiblePublicPlaylists"
            :item-size="publicPlaylistRowSize"
            key-field="id"
            ignore-item-resize
            :padding-bottom="4 + contentBottomInset"
            @scroll="onPublicPlaylistScroll"
          >
            <template #default="{ item: playlist }">
              <div class="public-playlist" @click="openPublicPlaylist(playlist)">
                <span class="public-playlist-icon">
                  <img
                    v-if="playlist.coverUrl && !failedCovers[playlist.id]"
                    :src="musicCoverThumb(playlist.coverUrl)"
                    alt=""
                    loading="lazy"
                    @error="onCoverError(playlist.id)"
                  />
                  <HavenLogo v-else class="public-playlist-face" />
                </span>
                <span class="public-playlist-info">
                  <MarqueeText class="public-playlist-name" mode="hover" :speed="30">
                    <HighlightText :text="playlist.name" :query="search" />
                  </MarqueeText>
                  <span class="public-playlist-meta">
                    <HighlightText :text="playlist.ownerName || '未知用户'" :query="search" /> ·
                    {{ playlist.trackCount }} 首 · {{ playlist.favoriteCount }} 人收藏
                  </span>
                </span>
                <NButton
                  quaternary
                  size="tiny"
                  class="playlist-fav"
                  :class="{ on: playlist.favorite }"
                  :type="playlist.favorite ? 'primary' : 'default'"
                  :title="playlist.favorite ? '取消收藏' : '收藏歌单'"
                  aria-label="切换收藏"
                  :loading="playlistPending.isPending(`${playlist.id}:favorite`)"
                  :disabled="playlistPending.isPending(`${playlist.id}:favorite`)"
                  @click.stop="togglePublicPlaylistFavorite(playlist)"
                >
                  <IconHeart />
                  <span>{{ playlist.favoriteCount }}</span>
                </NButton>
                <NButton
                  text
                  size="tiny"
                  class="playlist-copy"
                  :loading="playlistPending.isPending(`${playlist.id}:copy`)"
                  :disabled="playlistPending.isPending(`${playlist.id}:copy`)"
                  @click.stop="copyPublicPlaylist(playlist)"
                >
                  复制
                </NButton>
              </div>
            </template>
          </NVirtualList>

          <BackToTop :container="publicPlaylistScrollContainer" />
        </section>

        <section v-else-if="view === 'favorites' && favoritesTab === 'playlists'" class="library">
          <div class="library-head">
            <span>收藏歌单</span>
            <span class="library-count">{{ favoritePlaylistTotal }} 个</span>
          </div>

          <ListSkeleton
            v-if="(loading || filterLoading) && favoritePlaylists.length === 0"
            variant="list"
            :count="6"
          />
          <CatEmpty
            v-else-if="visibleFavoritePlaylists.length === 0"
            size="sm"
            :text="search ? '没有匹配的收藏歌单' : '还没有收藏的歌单'"
            :hint="search ? '换个关键词试试' : '在公开歌单里点收藏，会出现在这里'"
          />

          <NVirtualList
            v-else
            ref="favoritePlaylistListRef"
            class="public-playlist-list h-vl-inset-x"
            :style="{ '--public-playlist-row-height': `${publicPlaylistRowSize}px` }"
            :items="visibleFavoritePlaylists"
            :item-size="publicPlaylistRowSize"
            key-field="id"
            ignore-item-resize
            :padding-bottom="4 + contentBottomInset"
            @scroll="onFavoritePlaylistScroll"
          >
            <template #default="{ item: playlist }">
              <div class="public-playlist" @click="openPublicPlaylist(playlist)">
                <span class="public-playlist-icon">
                  <img
                    v-if="playlist.coverUrl && !failedCovers[playlist.id]"
                    :src="musicCoverThumb(playlist.coverUrl)"
                    alt=""
                    loading="lazy"
                    @error="onCoverError(playlist.id)"
                  />
                  <HavenLogo v-else class="public-playlist-face" />
                </span>
                <span class="public-playlist-info">
                  <MarqueeText class="public-playlist-name" mode="hover" :speed="30">
                    <HighlightText :text="playlist.name" :query="search" />
                  </MarqueeText>
                  <span class="public-playlist-meta">
                    <HighlightText :text="playlist.ownerName || '未知用户'" :query="search" /> ·
                    {{ playlist.trackCount }} 首 · {{ playlist.favoriteCount }} 人收藏
                  </span>
                </span>
                <NButton
                  quaternary
                  size="tiny"
                  class="playlist-fav on"
                  type="primary"
                  title="取消收藏"
                  aria-label="取消收藏"
                  :loading="playlistPending.isPending(`${playlist.id}:favorite`)"
                  :disabled="playlistPending.isPending(`${playlist.id}:favorite`)"
                  @click.stop="togglePublicPlaylistFavorite(playlist)"
                >
                  <IconHeart />
                  <span>{{ playlist.favoriteCount }}</span>
                </NButton>
                <NButton
                  text
                  size="tiny"
                  class="playlist-copy"
                  :loading="playlistPending.isPending(`${playlist.id}:copy`)"
                  :disabled="playlistPending.isPending(`${playlist.id}:copy`)"
                  @click.stop="copyPublicPlaylist(playlist)"
                >
                  复制
                </NButton>
              </div>
            </template>
          </NVirtualList>

          <BackToTop :container="favoritePlaylistScrollContainer" />
        </section>

        <section v-else class="library">
          <div class="library-head">
            <span v-if="currentPlaylistId && currentPlaylist" class="library-title">
              {{ currentPlaylist.name }}
              <NButton
                text
                size="tiny"
                class="visibility-btn"
                :type="currentPlaylist.visibility === 'public' ? 'primary' : 'default'"
                :title="currentPlaylist.visibility === 'public' ? '设为私密' : '设为公开'"
                :loading="playlistVisibilityBusy"
                :disabled="playlistVisibilityBusy"
                @click.stop="toggleCurrentPlaylistVisibility"
              >
                {{ currentPlaylist.visibility === 'public' ? '公开' : '私密' }}
              </NButton>
            </span>
            <span v-else-if="currentPublicPlaylistId && publicPlaylistDetail" class="library-title">
              {{ publicPlaylistDetail.name }}
              <span class="public-owner">by {{ publicPlaylistDetail.ownerName }}</span>
              <NButton
                text
                size="tiny"
                class="visibility-btn"
                :class="{ on: publicPlaylistDetail.favorite }"
                :type="publicPlaylistDetail.favorite ? 'primary' : 'default'"
                :loading="playlistPending.isPending(`${publicPlaylistDetail.id}:favorite`)"
                :disabled="playlistPending.isPending(`${publicPlaylistDetail.id}:favorite`)"
                @click.stop="togglePublicPlaylistFavorite(publicPlaylistDetail)"
              >
                <IconHeart />
                {{ publicPlaylistDetail.favorite ? '已收藏' : '收藏' }}
                {{ publicPlaylistDetail.favoriteCount }}
              </NButton>
              <NButton
                text
                size="tiny"
                class="visibility-btn"
                :loading="playlistPending.isPending(`${publicPlaylistDetail.id}:copy`)"
                :disabled="playlistPending.isPending(`${publicPlaylistDetail.id}:copy`)"
                @click.stop="copyPublicPlaylist(publicPlaylistDetail)"
              >
                复制到我的歌单
              </NButton>
            </span>
            <span v-else class="library-title-group">
              <span>{{
                view === 'mine'
                  ? '我的音乐'
                  : view === 'favorites'
                    ? '我的收藏'
                    : view === 'history'
                      ? '播放历史'
                      : '全部音乐'
              }}</span>
              <span v-if="view === 'all'" class="library-tabs">
                <button
                  type="button"
                  :class="{ active: libraryTab === 'tracks' }"
                  @click.stop="selectLibraryTab('tracks')"
                >
                  歌曲
                </button>
                <button
                  type="button"
                  :class="{ active: libraryTab === 'mv' }"
                  @click.stop="selectLibraryTab('mv')"
                >
                  MV<span class="library-tabs-count">{{ videoTotal }}</span>
                </button>
              </span>
              <span v-if="view === 'all'" class="library-subhint">
                {{ mvMode ? '公开 + 自己的' : '含公开音乐' }}
              </span>
              <span v-if="view === 'history'" class="library-subhint">
                最近播放 · 最多保留 200 条
              </span>
              <NButton
                v-if="view === 'history' && historyEntries.length > 0"
                size="tiny"
                quaternary
                class="history-clear-btn"
                @click.stop="historyClearOpen = true"
              >
                清空历史
              </NButton>
            </span>
            <Select
              v-if="!mvMode"
              v-model:value="sortKey"
              size="small"
              :options="SORT_OPTIONS"
              class="sort-select"
            />
            <span class="library-count">
              {{
                mvMode
                  ? `${libraryTotal} 个 MV`
                  : `${serverManagedView ? libraryTotal : visibleTracks.length} 首`
              }}
            </span>
          </div>

          <SelectionBar
            v-if="selectedCount > 0"
            :count="selectedCount"
            unit="首"
            :all-selected="allSelectedTracks"
            @toggle-all="toggleSelectAllTracks"
            @clear="exitTrackSelectMode"
          >
            <NButton
              size="tiny"
              :loading="batchFavoriteBusy"
              :disabled="batchFavoriteBusy || batchTrackBusy"
              @click="batchSetFavorite(!allSelectedFavorite)"
            >
              {{ allSelectedFavorite ? '取消收藏' : '收藏' }}
            </NButton>
            <NDropdown
              trigger="click"
              :options="trackBatchVisibilityOptions"
              :disabled="batchFavoriteBusy || batchTrackBusy"
              @select="batchSetVisibility"
            >
              <NButton size="tiny" :disabled="batchFavoriteBusy || batchTrackBusy">可见性</NButton>
            </NDropdown>
            <NDropdown
              trigger="click"
              :options="addMenuOptions"
              :disabled="batchFavoriteBusy || batchTrackBusy"
              @select="(key) => onAddMenuSelect(selectedOrderedTrackIds(), key)"
            >
              <NButton size="tiny" :disabled="batchFavoriteBusy || batchTrackBusy">添加</NButton>
            </NDropdown>
            <NDropdown
              v-if="batchMoreOptions.length > 0"
              trigger="click"
              :options="batchMoreOptions"
              :disabled="batchFavoriteBusy || batchTrackBusy"
              @select="onBatchMoreSelect"
            >
              <NButton size="tiny" :disabled="batchFavoriteBusy || batchTrackBusy">更多</NButton>
            </NDropdown>
          </SelectionBar>

          <ListSkeleton
            v-if="(loading || filterLoading) && visibleTracks.length === 0 && view !== 'history'"
            variant="list"
            :count="8"
          />
          <CatEmpty
            v-else-if="visibleTracks.length === 0"
            :text="
              search
                ? mvMode
                  ? '没有匹配的 MV'
                  : '没有匹配的歌曲'
                : mvMode
                  ? '还没有公开 MV'
                  : currentPlaylistId
                    ? '歌单还没有歌曲，去「全部音乐」里添加吧'
                    : currentPublicPlaylistId
                      ? '这个歌单暂时没有可显示的歌曲'
                      : view === 'history'
                        ? '还没有播放记录'
                        : view === 'favorites'
                          ? '还没有收藏的歌曲，点击歌曲旁的心形即可收藏'
                          : view === 'mine'
                            ? '还没有自己的音乐，上传一些吧'
                            : '暂时没有可显示的音乐'
            "
            :hint="
              search
                ? '换个关键词试试'
                : mvMode
                  ? '在歌曲菜单里上传 MV 后会显示在这里'
                  : currentPlaylistId
                    ? '歌单会按添加顺序排列'
                    : currentPublicPlaylistId
                      ? '等分享者添加歌曲'
                      : view === 'history'
                        ? '播放过的歌曲会按时间出现在这里'
                        : view === 'favorites'
                          ? '喜欢的歌会出现在这里'
                          : view === 'mine'
                            ? '支持常见音频格式，猫帮你整理'
                            : '稍后再看看，或上传第一首'
            "
          />

          <div v-else-if="mvMode" ref="mvHostRef" class="mv-list">
            <NVirtualList
              ref="mvListRef"
              :key="`mv-${mvColumns}`"
              class="mv-virtual h-vl-inset-x"
              :items="mvRows"
              :item-size="mvRowSize"
              item-resizable
              key-field="key"
              :padding-bottom="8 + contentBottomInset"
              @scroll="onMvListScroll"
            >
              <template #default="{ item: row }">
                <div
                  class="mv-row"
                  :style="{
                    gap: `${mvGap}px`,
                    gridTemplateColumns: `repeat(${mvColumns}, minmax(0, 1fr))`,
                    paddingBottom: `${mvGap}px`,
                  }"
                >
                  <article
                    v-for="track in row.items"
                    :key="track.id"
                    class="mv-card"
                    :title="track.artist ? `${track.title} · ${track.artist}` : track.title"
                    @click="openVideoWindow(track)"
                  >
                    <div class="mv-cover">
                      <img
                        v-if="track.coverUrl"
                        :src="musicCoverThumb(track.coverUrl)"
                        :alt="track.title"
                        loading="lazy"
                        decoding="async"
                      />
                      <div v-else class="mv-cover-fallback"><IconFilm /></div>
                      <span class="mv-play"><IconPlay /></span>
                      <span v-if="track.videoSize > 0" class="mv-size">
                        {{ formatBytes(track.videoSize) }}
                      </span>
                    </div>
                    <div class="mv-info">
                      <MarqueeText class="mv-title" mode="hover" :speed="30">
                        <HighlightText :text="track.title" :query="search" />
                      </MarqueeText>
                      <MarqueeText class="mv-sub" mode="hover" :speed="30">
                        <HighlightText
                          :text="track.artist || '未知歌手'"
                          :query="search"
                        /><template v-if="!isOwnTrack(track) && track.ownerName">
                          · <HighlightText :text="track.ownerName" :query="search"
                        /></template>
                      </MarqueeText>
                    </div>
                  </article>
                </div>
              </template>
            </NVirtualList>

            <BackToTop :container="mvScrollContainer" />
          </div>

          <div
            v-else
            class="track-list"
            :data-long-press-select="trackSelecting && selectedTrackIds.size > 0 ? '' : undefined"
          >
            <NVirtualList
              ref="trackListRef"
              class="track-virtual h-vl-inset-x"
              :style="{ '--track-row-height': `${trackRowSize}px` }"
              :items="visibleTracks"
              :item-size="trackRowSize"
              key-field="id"
              ignore-item-resize
              :padding-bottom="8 + contentBottomInset"
              @scroll="onTrackListScroll"
            >
              <template #default="{ item: track }">
                <div
                  class="track"
                  :class="{
                    playing: current?.id === track.id,
                    selected: selectedTrackIds.has(track.id),
                    'drag-source':
                      draggingTrackIds.length > 1 && draggingTrackIds.includes(track.id),
                    'drop-before': dropTrackId === track.id && dropTrackPosition === 'before',
                    'drop-after': dropTrackId === track.id && dropTrackPosition === 'after',
                  }"
                  :draggable="canDragTrack"
                  v-long-press="() => onTrackLongPress(track)"
                  @click="onTrackRowClick(track, $event)"
                  @dragstart="onTrackDragStart(track, $event)"
                  @dragover="onTrackDragOver(track, $event)"
                  @dragleave="onTrackDragLeave(track)"
                  @drop.stop.prevent="onTrackDrop(track)"
                >
                  <SelectionCheck
                    v-if="trackSelecting"
                    class="track-pick"
                    :checked="selectedTrackIds.has(track.id)"
                    :label="`选择歌曲 ${track.title}`"
                    @pick="onTrackPick(track, $event)"
                  />
                  <div
                    class="track-cover"
                    :class="{ current: current?.id === track.id, clickable: !trackSelecting }"
                    :title="trackSelecting ? undefined : '查看歌曲属性'"
                    :role="trackSelecting ? undefined : 'button'"
                    :tabindex="trackSelecting ? undefined : 0"
                    @click.stop="onTrackCoverClick(track, $event)"
                    @keydown.enter.stop.prevent="!trackSelecting && openProperties(track)"
                    @keydown.space.stop.prevent="!trackSelecting && openProperties(track)"
                  >
                    <img
                      v-if="track.coverUrl && !imageFailed(track.coverUrl)"
                      :src="musicCoverThumb(track.coverUrl)"
                      :alt="track.title"
                      loading="lazy"
                      @error="markImageFailed(track.coverUrl)"
                    />
                    <IconMusic v-else />
                    <span v-if="current?.id === track.id" class="track-cover-state">
                      <IconPause v-if="playing" />
                      <IconPlay v-else />
                    </span>
                  </div>
                  <div class="track-info">
                    <MarqueeText class="track-title" mode="hover" :speed="30">
                      <HighlightText :text="track.title" :query="search" />
                    </MarqueeText>
                    <span class="track-sub">
                      <MarqueeText class="track-artist" mode="hover" :speed="30">
                        <HighlightText :text="trackSubtitle(track)" :query="search" />
                      </MarqueeText>
                      <span
                        v-if="view === 'history' && historyTimeText(track.id)"
                        class="track-history-time"
                      >
                        · {{ historyTimeText(track.id) }}
                      </span>
                    </span>
                  </div>
                  <span v-if="track.visibility === 'private'" class="track-visibility">私密</span>
                  <div class="track-actions" @click.stop>
                    <NButton
                      v-if="track.hasVideo"
                      class="h-icon-btn"
                      quaternary
                      size="tiny"
                      title="播放 MV"
                      aria-label="播放 MV"
                      @click="openVideoWindow(track)"
                    >
                      <template #icon><IconFilm /></template>
                    </NButton>
                    <NButton
                      v-if="view !== 'favorites'"
                      class="h-icon-btn favorite-heart"
                      :class="{ 'is-active': track.favorite }"
                      quaternary
                      size="tiny"
                      :type="track.favorite ? 'primary' : 'default'"
                      :title="track.favorite ? '取消收藏' : '收藏'"
                      aria-label="切换收藏"
                      :loading="trackPending.isPending(track.id)"
                      :disabled="trackPending.isPending(track.id)"
                      @click="toggleFavorite(track)"
                    >
                      <template #icon><IconHeart /></template>
                    </NButton>
                    <NDropdown
                      trigger="click"
                      placement="bottom-end"
                      :options="addMenuOptions"
                      @select="(key) => onAddMenuSelect([track.id], key)"
                    >
                      <NButton
                        class="h-icon-btn"
                        quaternary
                        size="tiny"
                        title="添加"
                        aria-label="添加"
                      >
                        <template #icon><IconPlus /></template>
                      </NButton>
                    </NDropdown>
                    <NDropdown
                      trigger="click"
                      placement="bottom-end"
                      :options="trackMenuOptions(track)"
                      @select="(key) => onTrackMenuSelect(track, String(key))"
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

            <BackToTop :container="trackScrollContainer" />
          </div>
        </section>
      </div>

      <PlayerBar
        :track="current"
        :playing="displayPlaying"
        :buffering="buffering && hasLocalPlayback"
        :current-time="currentTime"
        :duration="duration"
        :expanded="panelOpen"
        :is-active-device="hasLocalPlayback"
        :remote-device="activeDeviceName"
        :remote-playing="remotePlaying"
        :remote-controlling-name="isRemoteControlling ? remoteTargetName : ''"
        @expand="togglePanel"
        @toggle="togglePlay"
        @next="step(1)"
      />
    </main>

    <Transition name="panel">
      <PlayerPanel
        v-if="panelOpen"
        :track="current"
        :playing="displayPlaying"
        :buffering="buffering && hasLocalPlayback"
        :client-id="deviceId"
        :current-time="currentTime"
        :duration="duration"
        :volume="remoteVolume"
        :rate="remoteRate"
        :mode="playMode"
        :lyrics="lyricsLines"
        :queue="displayQueue"
        :can-edit="current ? canEditTrack(current) : false"
        :can-delete="current ? canDeleteTrack(current) : false"
        :favorite-busy="current ? trackPending.isPending(current.id) : false"
        :is-active-device="hasLocalPlayback"
        :remote-device="activeDeviceName"
        :remote-playing="remotePlaying"
        :remote-controlling-name="isRemoteControlling ? remoteTargetName : ''"
        :remote-target-id="remoteTargetId"
        :remote-target-volume="remoteTargetVolume"
        :devices="devices"
        :self-device-id="deviceId"
        :active-device-id="activeDeviceId"
        @close="closePlayerPanel"
        @toggle="togglePlay"
        @previous="previous"
        @next="step(1)"
        @seek="seek"
        @seek-start="onSeekStart"
        @seek-end="onSeekEnd"
        @update:volume="onVolumeChange"
        @update:rate="onRateChange"
        @cycle-mode="cyclePlayMode"
        @favorite="current && toggleFavorite(current)"
        @add-playlist="current && openAddToPlaylist(current)"
        @properties="current && openProperties(current)"
        @download="current && downloadTrack(current)"
        @open-video="current && openVideoWindow(current)"
        @edit="openEdit"
        @delete="current && deleteTrack(current)"
        @takeover="takeOver"
        @play-queue="playQueueTrack"
        @remove-queue="removeQueueTrack"
        @clear-queue="clearQueue"
        @select-device="selectRemoteTarget"
        @exit-remote="exitRemoteControl"
      />
    </Transition>

    <audio
      ref="audio"
      :src="current?.streamUrl || undefined"
      preload="auto"
      @timeupdate="onTimeUpdate"
      @loadedmetadata="onLoadedMetadata"
      @play="onPlay"
      @playing="onAudioPlaying"
      @waiting="onAudioWaiting"
      @stalled="onAudioWaiting"
      @canplay="onAudioCanPlay"
      @pause="onPause"
      @ended="onEnded"
    />

    <input ref="fileInput" type="file" accept="audio/*" multiple hidden @change="onFileChange" />

    <FormDialog
      :show="uploadDialog"
      title="上传音乐"
      width="sm"
      mask-closable
      close-on-esc
      @update:show="(value) => !value && closeUploadDialog()"
    >
      <NForm label-placement="top" size="small" @submit.prevent="confirmUpload">
        <FormField label="上传到歌单">
          <Select
            v-model:value="uploadPlaylistId"
            :options="uploadPlaylistOptions"
            placeholder="不加入歌单"
          />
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
        <FormField label="音频文件">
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

    <TrackEditModal
      v-model:show="editOpen"
      :track="editTrack"
      @saved="onEditSaved"
      @patched="onEditPatched"
      @play-video="openVideoWindow"
    />

    <FormDialog
      v-model:show="historyRemoveOpen"
      title="删除历史记录"
      width="sm"
      mask-closable
      close-on-esc
    >
      <div class="history-remove">
        <p>确定删除「{{ historyRemoveTarget?.title }}」这条播放记录吗？</p>
        <div
          v-if="historyRemoveTarget && canDeleteTrack(historyRemoveTarget)"
          class="history-remove-option"
          @click="historyRemoveTrack = !historyRemoveTrack"
        >
          <NCheckbox v-model:checked="historyRemoveTrack" @click.stop />
          <span>同时删除歌曲（移入回收站）</span>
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
        <p>确定删除选中的 {{ selectedCount }} 条播放记录吗？</p>
        <div
          v-if="canBatchDelete"
          class="history-remove-option"
          @click="historyBatchRemoveTrack = !historyBatchRemoveTrack"
        >
          <NCheckbox v-model:checked="historyBatchRemoveTrack" @click.stop />
          <span>同时删除这些歌曲（移入回收站）</span>
        </div>
      </div>
      <template #footer>
        <FormActions
          submit-text="删除"
          :loading="historyBatchRemoving"
          @cancel="historyBatchRemoveOpen = false"
          @submit="confirmHistoryBatchRemove"
        />
      </template>
    </FormDialog>

    <FormDialog
      v-model:show="historyClearOpen"
      title="清空播放历史"
      width="sm"
      mask-closable
      close-on-esc
    >
      <div class="history-remove">
        <p>确定清空全部 {{ historyEntries.length }} 条播放记录吗？歌曲不会从音乐库删除。</p>
      </div>
      <template #footer>
        <FormActions
          submit-text="清空"
          @cancel="historyClearOpen = false"
          @submit="confirmHistoryClear"
        />
      </template>
    </FormDialog>

    <FormDialog v-model:show="propertyOpen" title="歌曲属性" width="sm" mask-closable close-on-esc>
      <div v-if="propertyTrack" class="property-card">
        <div class="property-hero">
          <div
            class="property-cover"
            :class="{ clickable: propertyTrack.coverUrl }"
            :title="propertyTrack.coverUrl ? '预览封面原图' : undefined"
            @click="openCoverPreview(propertyTrack)"
          >
            <img
              v-if="propertyTrack.coverUrl && !imageFailed(propertyTrack.coverUrl)"
              :src="musicCoverThumb(propertyTrack.coverUrl)"
              alt=""
              @error="markImageFailed(propertyTrack.coverUrl)"
            />
            <IconMusic v-else />
          </div>
          <div class="property-heading">
            <span class="property-title">{{ propertyTrack.title }}</span>
            <span class="property-artist">{{ propertyTrack.artist || '未知歌手' }}</span>
          </div>
        </div>
        <dl class="property-list">
          <div v-for="row in propertyRows" :key="row.label" class="property-row">
            <dt>{{ row.label }}</dt>
            <dd>{{ row.value }}</dd>
          </div>
        </dl>
      </div>
    </FormDialog>

    <ImageViewer
      v-if="coverPreviewOpen"
      :images="coverPreviewImages"
      :start="0"
      @close="coverPreviewOpen = false"
    />

    <FormDialog
      :show="playlistDialog"
      :title="editingPlaylist ? '编辑歌单' : '新建歌单'"
      width="sm"
      @mask-click="confirmPlaylistMask"
      @esc="closePlaylistNow"
      @update:show="(value) => !value && closePlaylistNow()"
    >
      <NForm label-placement="top" size="small">
        <FormField label="歌单名称" required>
          <NInput v-model:value="playlistName" placeholder="歌单名称" />
        </FormField>
        <FormField label="可见性">
          <Select
            v-model:value="playlistVisibility"
            :options="playlistVisibilityOptions"
            placeholder="可见性"
          />
        </FormField>
      </NForm>
      <template #footer>
        <FormActions
          :submit-text="editingPlaylist ? '保存' : '创建'"
          :loading="playlistSaving"
          @cancel="closePlaylistNow()"
          @submit="savePlaylist"
        />
      </template>
    </FormDialog>

    <FormDialog
      v-model:show="addDialog"
      :title="addTrackIds.length > 1 ? `加入歌单（${addTrackIds.length} 首）` : '加入歌单'"
      width="sm"
      mask-closable
      close-on-esc
    >
      <VirtualList
        v-if="playlists.length > 0"
        class="playlist-options"
        padding-right="1.5rem"
        :style="{ '--playlist-row-height': `${playlistRowSize}px` }"
        :items="playlists"
        :item-size="playlistRowSize"
        :height="addPlaylistListHeight"
        key-field="id"
        :padding-bottom="4"
      >
        <template #default="{ item: playlist }">
          <button
            class="playlist-option"
            :class="{ 'h-busy': addPlaylistBusy === playlist.id }"
            :disabled="Boolean(addPlaylistBusy)"
            @click="addToPlaylist(playlist)"
          >
            <IconListMusic />
            <span>{{ playlist.name }}</span>
            <span class="count">{{ playlist.trackCount }}</span>
          </button>
        </template>
      </VirtualList>
      <CatEmpty
        v-else
        size="xs"
        text="还没有歌单，先建一个"
        hint="建好歌单后，把喜欢的歌曲放进去"
      />
      <template #footer>
        <div class="dialog-actions">
          <NButton
            size="small"
            @click="
              addDialog = false;
              openPlaylistDialog();
            "
            >新建歌单</NButton
          >
        </div>
      </template>
    </FormDialog>

    <ShareDialog
      v-if="sharePlaylist"
      v-model:show="shareOpen"
      kind="playlist"
      :target="sharePlaylist.id"
      :title="sharePlaylist.name"
      allow-private-tracks
    />

    <TrashDialog
      ref="trashDialogRef"
      v-model:show="trashOpen"
      :title="trashTab === 'tracks' ? '音乐回收站 · 歌曲' : '音乐回收站 · 歌单'"
      :items="trashItems"
      :loading="trashLoading"
      :loading-more="trashLoadingMore"
      :has-more="trashHasMore"
      :total="trashTotal"
      :unit="trashTab === 'tracks' ? '首' : '个'"
      :busy="trashBusy"
      empty-text="回收站是空的"
      empty-hint="删除的歌曲或歌单会先来到这里"
      @load-more="loadMoreMusicTrash"
      @restore="restoreMusicTrash"
      @purge="purgeMusicTrash"
      @empty="emptyMusicTrash"
    >
      <template #tabs>
        <div class="trash-tabs">
          <button :class="{ active: trashTab === 'tracks' }" @click="selectMusicTrashTab('tracks')">
            歌曲
            <span class="trash-tab-count">{{ trashTrackTotal }}</span>
          </button>
          <button
            :class="{ active: trashTab === 'playlists' }"
            @click="selectMusicTrashTab('playlists')"
          >
            歌单
            <span class="trash-tab-count">{{ trashPlaylistTotal }}</span>
          </button>
        </div>
      </template>
    </TrashDialog>
  </div>
</template>

<style scoped>
.music-app {
  --player-bar: 3.5rem;

  position: relative;
  display: flex;
  height: 100%;
  min-height: 0;
  overflow: hidden;
  background: var(--h-surface);
}

.nav {
  display: flex;
  flex-shrink: 0;
  flex-direction: column;
  gap: 0.0625rem;
  padding: 0.375rem;
}

.nav button {
  display: flex;
  gap: 0.4375rem;
  align-items: center;
  height: 1.875rem;
  padding: 0 0.5rem;
  font-size: 0.8125rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.4375rem;
}

.nav button:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.nav button.active {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
}

.nav button svg {
  color: var(--h-primary);
}

.nav .count {
  margin-left: auto;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.playlists {
  position: relative;
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
  /* 横向与底部不留白，让虚拟列表滚动条贴到侧栏右侧和底部；内容留白由列表内边距提供 */
  padding: 0;
}

.playlists > :not(.playlist-virtual):not(.h-back-to-top) {
  width: auto;
  margin-right: 0.375rem;
  margin-bottom: 0.5rem;
  margin-left: 0.375rem;
}

.playlist-virtual {
  --h-vl-padding-x: 0.375rem;
  flex: 1;
  min-height: 0;
}

.playlist {
  position: relative;
  display: flex;
  gap: 0.3125rem;
  align-items: center;
  height: var(--playlist-row-height, 2.25rem);
  padding: 0 0.375rem;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  border-radius: 0.4375rem;
}

.playlist:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.playlist.active {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
}

.playlist.selected {
  color: var(--h-text-strong);
  background: color-mix(in oklab, var(--h-primary) 12%, transparent);
}

.playlist-cover {
  position: relative;
}

.playlist-icon {
  flex-shrink: 0;
  color: var(--h-primary);
}

.playlist-name {
  flex: 1;
  min-width: 0;
}

.playlist-visibility {
  flex: none;
  padding: 0.0625rem 0.25rem;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 999rem;
}

.playlist-visibility.public {
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.playlist-more {
  display: none;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.25rem;
  height: 1.25rem;
  padding: 0;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.25rem;
}

.playlist:hover .playlist-more,
.playlist.selected .playlist-more {
  display: flex;
}

.playlist-more:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.playlist .count {
  font-size: 0.625rem;
  opacity: 0.8;
}

.side-empty {
  padding: 0.5rem 0.75rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
}

.main {
  position: relative;
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
}

.topbar {
  display: flex;
  flex-shrink: 0;
  gap: 0.5rem;
  align-items: center;
  height: 3rem;
  padding: 0 0.75rem;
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
  height: 2rem;
  padding: 0 0.625rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.search-icon {
  flex-shrink: 0;
  font-size: 0.875rem;
  color: var(--h-text-dim);
}

.search input {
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
  padding: 0;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
}

.upload-btn {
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
}

.upload-visibility-picker {
  display: flex;
  gap: 0.375rem;
}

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

.upload-visibility-picker button:hover:not(:disabled):not(.active) {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.upload-visibility-picker button.active {
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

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

.upload-btn:disabled {
  cursor: wait;
  opacity: 0.7;
}

.tool {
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

.content {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
  /* 横向与底部不留白，让虚拟列表滚动条贴到面板右侧和底部；内容留白由列表内边距提供 */
  padding: 0.75rem 0 0;
  overflow: hidden;
}

.content > :not(.library):not(.track-list):not(.mv-list):not(.h-virtual-list) {
  width: auto;
  margin-right: 0.75rem;
  margin-left: 0.75rem;
}

.content :deep(.h-virtual-list__empty) {
  padding-right: 0.75rem;
  padding-left: 0.75rem;
}

.library {
  position: relative;
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
}

.library
  > :not(.h-virtual-list):not(.track-list):not(.mv-list):not(.public-playlist-list):not(
    .h-back-to-top
  ) {
  width: auto;
  margin-right: 0.75rem;
  margin-left: 0.75rem;
}

.favorites-tabs {
  display: flex;
  flex-shrink: 0;
  gap: 0.375rem;
  padding: 0 0.25rem 0.625rem;
}

.favorites-tabs button {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  height: 1.875rem;
  padding: 0 0.75rem;
  font-family: inherit;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 999rem;
}

.favorites-tabs button:hover {
  color: var(--h-text-strong);
  border-color: var(--h-primary-border);
}

.favorites-tabs button.active {
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.favorites-tabs button span {
  font-size: 0.625rem;
  opacity: 0.8;
}

.trash-tabs {
  display: flex;
  flex-shrink: 0;
  gap: 0.375rem;
}

.trash-tabs button {
  height: 1.75rem;
  padding: 0 0.75rem;
  font-family: inherit;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 999rem;
}

.trash-tabs button.active {
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.trash-tab-count {
  margin-left: 0.25rem;
  font-size: 0.625rem;
  font-variant-numeric: tabular-nums;
  opacity: 0.8;
}

/* ------------------------------- 列表 ------------------------------- */
.library-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  padding: 0 0.25rem 0.375rem;
  font-size: 0.75rem;
  color: var(--h-text-dim);
}

.library-count {
  flex-shrink: 0;
  padding-left: 0.5rem;
  font-size: 0.625rem;
  white-space: nowrap;
}

.library-subhint {
  margin-left: 0.375rem;
  font-size: 0.625rem;
  font-weight: 400;
  color: var(--h-text-dim);
  opacity: 0.8;
}

.library-title-group {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem;
  align-items: center;
  min-width: 0;
  color: var(--h-text);
}

.library-tabs {
  display: inline-flex;
  padding: 0.0625rem;
  background: rgba(127, 127, 127, 0.12);
  border-radius: 0.375rem;
}

.library-tabs button {
  padding: 0.125rem 0.5rem;
  font-family: inherit;
  font-size: 0.625rem;
  line-height: 1.4;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: none;
  border-radius: 0.3125rem;
}

.library-tabs button.active {
  color: var(--h-primary);
  background: var(--h-primary-soft);
}

.library-tabs-count {
  margin-left: 0.25rem;
  font-size: 0.5625rem;
  opacity: 0.8;
}

.library-title {
  display: flex;
  flex-wrap: wrap;
  gap: 0.375rem;
  align-items: center;
  min-width: 0;
  color: var(--h-text);
}

.public-owner {
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.visibility-btn {
  display: inline-flex;
  gap: 0.1875rem;
  align-items: center;
  height: 1.375rem;
  padding: 0 0.375rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 999rem;
}

@media (hover: hover) {
  .visibility-btn:hover:not(.public):not(.on) {
    color: var(--h-text-strong);
    border-color: var(--h-border-strong);
    background: var(--h-hover);
  }
}

.visibility-btn.public {
  color: var(--h-primary);
  border-color: var(--h-primary-border);
  background: var(--h-primary-soft);
}

.visibility-btn.on {
  color: var(--h-danger);
  border-color: var(--h-danger-border);
  background: var(--h-danger-soft);
}

@media (hover: hover) {
  .visibility-btn.on:hover {
    background: color-mix(in oklab, var(--h-danger) 20%, transparent);
  }
}

.visibility-btn.on :deep(svg path) {
  fill: currentColor;
}

.public-playlist-list {
  --h-vl-padding-x: 0.75rem;
  flex: 1;
  min-height: 0;
}

.public-playlist {
  box-sizing: border-box;
  display: flex;
  gap: 0.625rem;
  align-items: center;
  height: var(--public-playlist-row-height, 3rem);
  padding: 0.375rem 0.5rem;
  cursor: pointer;
  border-radius: 0.5rem;
}

.public-playlist:hover {
  background: var(--h-hover);
}

.public-playlist-icon {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 2.25rem;
  height: 2.25rem;
  color: var(--h-primary);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.public-playlist-face {
  width: 1.75rem;
  height: auto;
}

.public-playlist-info {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.0625rem;
  min-width: 0;
}

.public-playlist-name {
  min-width: 0;
  font-size: 0.8125rem;
  color: var(--h-text);
}

.public-playlist-meta {
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.playlist-fav,
.playlist-copy {
  display: flex;
  flex-shrink: 0;
  gap: 0.1875rem;
  align-items: center;
  height: 1.625rem;
  padding: 0 0.4375rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 999rem;
}

@media (hover: hover) {
  .playlist-fav:hover:not(.on) {
    color: var(--h-danger);
    border-color: var(--h-danger-border);
  }
}

.playlist-fav.on {
  color: var(--h-danger);
  border-color: var(--h-danger-border);
  background: var(--h-danger-soft);
}

@media (hover: hover) {
  .playlist-fav.on:hover {
    background: color-mix(in oklab, var(--h-danger) 20%, transparent);
  }
}

.playlist-fav.on :deep(svg path) {
  fill: currentColor;
}

.playlist-copy:hover {
  color: var(--h-primary);
  border-color: var(--h-primary-border);
}

.track-list {
  position: relative;
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
}

.track-virtual {
  --h-vl-padding-x: 0.75rem;
  flex: 1;
  min-height: 0;
}

/* ------------------------------- MV 网格 ------------------------------- */
.mv-list {
  position: relative;
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
}

.mv-virtual {
  --h-vl-padding-x: 0.75rem;
  flex: 1;
  min-height: 0;
}

.mv-row {
  display: grid;
}

.mv-card {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
  min-width: 0;
  cursor: pointer;
}

.mv-cover {
  position: relative;
  overflow: hidden;
  aspect-ratio: 16 / 9;
  background: #000;
  border-radius: 0.5rem;
}

.mv-cover img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.mv-cover-fallback {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 100%;
  height: 100%;
  font-size: 1.5rem;
  color: var(--h-text-dim);
  background: rgba(127, 127, 127, 0.12);
}

.mv-play {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 1.75rem;
  color: rgba(255, 255, 255, 0.9);
  pointer-events: none;
  background: rgba(0, 0, 0, 0.3);
  opacity: 0;
  transition: opacity 0.15s;
}

.mv-card:hover .mv-play,
.mv-card:focus-within .mv-play {
  opacity: 1;
}

.mv-size {
  position: absolute;
  right: 0.375rem;
  bottom: 0.375rem;
  padding: 0 0.25rem;
  font-size: 0.5625rem;
  color: rgba(255, 255, 255, 0.85);
  background: rgba(0, 0, 0, 0.55);
  border-radius: 0.25rem;
}

.mv-info {
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.mv-title {
  min-width: 0;
  font-size: 0.75rem;
  color: var(--h-text);
}

.mv-sub {
  min-width: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.track {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  height: var(--track-row-height, 3rem);
  padding: 0 0.5rem;
  font-size: 0.75rem;
  cursor: pointer;
  border-radius: 0.4375rem;
}

.track:hover {
  background: var(--h-hover);
}

.track.playing {
  background: var(--h-primary-soft);
}

.track-cover {
  position: relative;
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 2.125rem;
  height: 2.125rem;
  overflow: hidden;
  font-size: 0.875rem;
  color: var(--h-primary);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.track-cover.clickable {
  cursor: pointer;
  transition:
    border-color 0.12s ease,
    box-shadow 0.12s ease;
}

.track-cover.clickable:hover,
.track-cover.clickable:focus-visible {
  border-color: var(--h-primary-border);
  box-shadow: 0 0 0 2px var(--h-primary-soft);
  outline: none;
}

.track-cover img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.track-cover-state {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 0.875rem;
  color: #fff;
  pointer-events: none;
  background: color-mix(in oklab, #000 48%, transparent);
}

.track-info {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.0625rem;
  min-width: 0;
}

.track-title {
  min-width: 0;
  color: var(--h-text);
}

.track.playing .track-title {
  font-weight: 600;
  color: var(--h-primary);
}

.track-sub {
  display: flex;
  gap: 0.3125rem;
  align-items: center;
  min-width: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.track-artist {
  min-width: 0;
}

.track-history-time {
  flex: none;
  white-space: nowrap;
}

.track-visibility {
  flex: none;
  padding: 0.0625rem 0.3125rem;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 999rem;
}

.track-visibility.public {
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.track-actions {
  display: flex;
  flex-shrink: 0;
  gap: 0.125rem;
  justify-content: flex-end;
  margin-left: auto;
}

.track-actions :deep(.favorite-heart.is-active),
.track-actions :deep(.favorite-heart.is-active:hover) {
  color: var(--h-danger) !important;
  background-color: transparent !important;
}

.track-actions :deep(.favorite-heart.is-active svg path) {
  fill: currentColor;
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

.act:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.act.on {
  color: var(--h-danger);
}

.act.danger:hover {
  color: var(--h-danger);
  background: color-mix(in oklab, var(--h-danger) 14%, transparent);
}

.hint {
  padding: 1.5rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
}

/* ------------------------------- 弹窗 ------------------------------- */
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

.dialog-actions {
  display: flex;
  gap: 0.5rem;
  justify-content: flex-end;
}

.property-card {
  display: flex;
  flex-direction: column;
  gap: 0.875rem;
}

.property-hero {
  display: flex;
  gap: 0.75rem;
  align-items: center;
}

.property-cover {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 4.5rem;
  height: 4.5rem;
  overflow: hidden;
  font-size: 1.5rem;
  color: var(--h-primary);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.625rem;
}

.property-cover.clickable {
  cursor: zoom-in;
  transition:
    border-color 0.12s ease,
    box-shadow 0.12s ease;
}

.property-cover.clickable:hover {
  border-color: var(--h-primary-border);
  box-shadow: 0 0 0 2px var(--h-primary-soft);
}

.property-cover img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.property-heading {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
  min-width: 0;
}

.property-title {
  overflow: hidden;
  font-size: 0.9375rem;
  font-weight: 600;
  color: var(--h-text-strong);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.property-artist {
  font-size: 0.75rem;
  color: var(--h-text-dim);
}

.property-list {
  display: flex;
  flex-direction: column;
  gap: 0.125rem;
  margin: 0;
}

.property-row {
  display: grid;
  grid-template-columns: 6rem minmax(0, 1fr);
  gap: 0.75rem;
  padding: 0.4375rem 0.625rem;
  font-size: 0.75rem;
  border-radius: 0.375rem;
}

.property-row:nth-child(odd) {
  background: var(--h-surface-2);
}

.property-row dt {
  color: var(--h-text-dim);
}

.property-row dd {
  min-width: 0;
  margin: 0;
  color: var(--h-text);
  word-break: break-all;
}

.playlist-options {
  /* 抵消 FormDialog 卡片右内边距，让虚拟列表滚动条贴到弹窗最右侧 */
  width: auto;
  margin-right: -1.5rem;
}

.playlist-option {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  box-sizing: border-box;
  width: 100%;
  height: calc(var(--playlist-row-height, 2.25rem) - 0.25rem);
  margin-bottom: 0.25rem;
  padding: 0 0.5rem;
  font-size: 0.75rem;
  color: var(--h-text);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 0;
  border-radius: 0.375rem;
}

.playlist-option:hover {
  background: var(--h-hover);
}

.playlist-option .count {
  margin-left: auto;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

/* ------------------------------- 展开动画 ------------------------------- */
.panel-enter-active,
.panel-leave-active {
  transition:
    transform 0.24s cubic-bezier(0.2, 0.9, 0.2, 1),
    opacity 0.18s ease;
}

.panel-enter-from,
.panel-leave-to {
  opacity: 0;
  transform: translateY(100%);
}

/* ------------------------------- 紧凑布局 ------------------------------- */
.only-compact {
  display: none;
}

.music-app.compact .only-compact {
  display: flex;
}

.music-app.compact .upload-text {
  display: none;
}

.music-app.compact .upload-btn {
  justify-content: center;
  width: 2rem;
  padding: 0;
}

.music-app.compact .sidebar {
  position: absolute;
  top: 0;
  bottom: var(--player-bar);
  left: 0;
  z-index: 20;
  width: var(--h-sidebar-compact-width);
  transform: translateX(-100%);
  transition: transform 0.2s ease;
}

.music-app.compact .sidebar.open {
  transform: none;
}

.music-app.compact .backdrop {
  position: absolute;
  inset: 0 0 var(--player-bar) 0;
  z-index: 15;
  background: rgba(0, 0, 0, 0.45);
}

.music-app.compact .track-album {
  display: none;
}

.music-app.compact .track-index {
  display: none;
}

.music-app.compact .track-actions {
  width: auto;
}

@media (hover: none) {
  .track-actions {
    pointer-events: auto;
    opacity: 1;
  }

  .playlist-more {
    display: flex;
  }
}
.search-go {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.5rem;
  height: 1.5rem;
  padding: 0;
  color: var(--h-primary);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.search-go:hover {
  background: var(--h-hover);
}

.sort-select {
  width: 7.5rem;
  margin-left: auto;
}

.playlist {
  position: relative;
  height: var(--playlist-row-height, 2.25rem);
}

.playlist-cover {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.5rem;
  height: 1.5rem;
  overflow: hidden;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.playlist-cover img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.playlist-cover .playlist-icon {
  font-size: 0.75rem;
}

.playlist.dragging {
  opacity: 0.4;
}

.playlist.drop-before::before,
.playlist.drop-after::after {
  position: absolute;
  right: 0.375rem;
  left: 0.375rem;
  height: 2px;
  background: var(--h-primary);
  border-radius: 999rem;
  content: '';
}

.playlist.drop-before::before {
  top: -1px;
}

.playlist.drop-after::after {
  bottom: -1px;
}

.playlist.drop-target {
  background: var(--h-primary-soft);
  box-shadow: inset 0 0 0 1px var(--h-primary-border);
}

.track {
  position: relative;
}

.track.selected {
  background: var(--h-primary-soft);
}

.track.drag-source {
  opacity: 0.4;
}

.track.drop-before::before,
.track.drop-after::after {
  position: absolute;
  right: 0.375rem;
  left: 0.375rem;
  height: 2px;
  background: var(--h-primary);
  border-radius: 999rem;
  content: '';
}

.track.drop-before::before {
  top: -1px;
}

.track.drop-after::after {
  bottom: -1px;
}

.public-playlist-icon img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  border-radius: 0.375rem;
}
</style>
