<script setup lang="ts">
import { useEventListener } from '@vueuse/core';
import IconArrowUpRight from '~icons/lucide/arrow-up-right';
import IconBookmark from '~icons/lucide/bookmark';
import IconCheck from '~icons/lucide/check';
import IconGlobe from '~icons/lucide/globe';
import IconHistory from '~icons/lucide/history';
import IconSearch from '~icons/lucide/search';
import IconSettings2 from '~icons/lucide/settings-2';
import IconSparkles from '~icons/lucide/sparkles';
import IconUpload from '~icons/lucide/upload';
import { NButton, NColorPicker, NForm, NInput, useMessage } from 'naive-ui';
import logoHaven from '@/assets/images/logo-haven.png';
import CatEmpty from '@/components/CatEmpty.vue';
import HavenLogo from '@/components/HavenLogo.vue';
import SearchInput from '@/components/SearchInput.vue';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { useDirtyForm } from '@/composables/useDirtyForm';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';

import { bookmarksApi, hostOf } from '@/api/bookmarks';
import { searchApi } from '@/api/search';
import { useAuthStore } from '@/stores/auth';
import { useRealtimeStore } from '@/stores/realtime';
import type { Bookmark, BookmarkHistoryEntry, SearchEngine, SearchHistoryEntry } from '@/types/api';
import { displayAddress, resolveAddress } from '@/utils/addressInput';
import { shouldAutofocusSearch } from '@/utils/autofocus';
import { imageFailed, markImageFailed } from '@/utils/imageError';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';
import MarqueeText from '@/components/ui/MarqueeText.vue';
import HighlightText from '@/components/HighlightText.vue';

type ResultMode = 'split' | 'bookmarks' | 'history';

const BOOKMARK_SHOW = 50;
const BOOKMARK_QUERY_MAX = 100;
const RECENT_CHIPS = 12;
const RECENT_BOOKMARKS = 8;

const message = useMessage();
const dialog = useSafeDialog();
const auth = useAuthStore();

const engines = ref<SearchEngine[]>([]);
const engineLimit = ref(20);
/** 服务端允许保留的历史条数；0 表示尚未拿到服务端配置，此时不主动截断 */
const historyLimit = ref(0);
const currentEngineId = ref('');
const history = ref<SearchHistoryEntry[]>([]);
const recentBookmarks = ref<BookmarkHistoryEntry[]>([]);
const query = ref('');
const searchInput = ref<{ focus: () => void; select: () => void }>();
const bookmarkMatches = ref<Bookmark[]>([]);
const bookmarkSearching = ref(false);
const bookmarkSearchError = ref('');
const resultMode = ref<ResultMode>('split');
const engineMenuOpen = ref(false);
const engineSelectRef = ref<HTMLElement>();

let searchTimer: ReturnType<typeof setTimeout> | null = null;
let searchSeq = 0;
let enginesLoadSeq = 0;
let historyLoadSeq = 0;
let recentLoadSeq = 0;
let historyEpoch = 0;
let recentEpoch = 0;
let pendingCurrentEngineId = '';

const currentEngine = computed(
  () => engines.value.find((item) => item.id === currentEngineId.value) ?? engines.value[0] ?? null,
);

/** 输入看起来像网址时的目标地址 */
const urlTarget = computed(() => {
  const target = resolveAddress(query.value);
  return target.kind === 'url' ? target : null;
});

const submitTitle = computed(() => (urlTarget.value ? '打开' : '搜索'));

const hasQuery = computed(() => query.value.trim().length > 0);

function historyMatchScore(text: string, tokens: string[]): number {
  const lower = text.toLowerCase();
  let score = 0;
  for (const token of tokens) {
    if (lower === token) score += 100;
    else if (lower.startsWith(token)) score += 70;
    else if (lower.includes(token)) score += 35;
    else return -1;
  }
  return score;
}

const historyMatches = computed(() => {
  const needle = query.value.trim().toLowerCase();
  if (!needle) return [];
  const tokens = needle.split(/\s+/).filter(Boolean).slice(0, 5);
  if (tokens.length === 0) return [];
  return history.value
    .map((item, index) => ({ item, index, score: historyMatchScore(item.query, tokens) }))
    .filter((entry) => entry.score >= 0)
    .sort((a, b) => b.score - a.score || a.index - b.index)
    .map((entry) => entry.item);
});

const recentChips = computed(() => history.value.slice(0, RECENT_CHIPS));

const hasResults = computed(
  () => bookmarkMatches.value.length > 0 || historyMatches.value.length > 0,
);

useEventListener(document, 'click', (event) => {
  if (!engineSelectRef.value?.contains(event.target as Node)) engineMenuOpen.value = false;
});

/** 窗口回到前台时补拉一次全量，弥补慢消费丢弃事件或后台期间错过的事件 */
let resyncTimer: ReturnType<typeof setTimeout> | null = null;

function scheduleResync(): void {
  if (resyncTimer) return;
  resyncTimer = setTimeout(() => {
    resyncTimer = null;
    void reloadSearchData();
    void loadRecentBookmarks();
    refreshBookmarkMatches();
  }, 400);
}

useEventListener(window, 'focus', () => {
  scheduleResync();
});

useEventListener(document, 'visibilitychange', () => {
  if (document.visibilityState === 'visible') scheduleResync();
});

async function loadEngines(): Promise<void> {
  const seq = ++enginesLoadSeq;
  try {
    const result = await searchApi.engines();
    if (seq !== enginesLoadSeq) return;
    engines.value = result.items;
    let current = result.currentEngineId ?? result.items[0]?.id ?? '';
    if (pendingCurrentEngineId) {
      if (result.items.some((item) => item.id === pendingCurrentEngineId)) {
        current = pendingCurrentEngineId;
      }
      pendingCurrentEngineId = '';
    }
    currentEngineId.value = current;
    if (result.limits) {
      engineLimit.value = Math.max(1, Math.trunc(result.limits.engines));
      historyLimit.value = Math.max(1, Math.trunc(result.limits.history));
    }
    reconcileManagerWithLoadedEngines();
  } catch (error) {
    if (seq === enginesLoadSeq) message.error((error as Error).message);
  }
}

async function loadHistory(): Promise<void> {
  const seq = ++historyLoadSeq;
  try {
    const limit = historyLimit.value > 0 ? historyLimit.value : undefined;
    const result = await searchApi.history(limit);
    if (seq !== historyLoadSeq) return;
    history.value = result.items;
  } catch {
    if (seq === historyLoadSeq) history.value = [];
  }
}

async function reloadSearchData(): Promise<void> {
  await loadEngines();
  await loadHistory();
}

async function loadRecentBookmarks(): Promise<void> {
  const seq = ++recentLoadSeq;
  try {
    const result = await searchApi.bookmarkHistory(RECENT_BOOKMARKS);
    if (seq !== recentLoadSeq) return;
    recentBookmarks.value = result.items;
  } catch {
    if (seq === recentLoadSeq) recentBookmarks.value = [];
  }
}

const realtime = useRealtimeStore();
let realtimeHadOpened = realtime.status === 'open';

onMounted(() => {
  void reloadSearchData();
  void loadRecentBookmarks();
  if (shouldAutofocusSearch()) {
    void nextTick(() => searchInput.value?.focus());
  }
});

/* ------------------------------ 多端同步 ------------------------------ */

interface SearchRealtimeEvent {
  kind:
    | 'engines'
    | 'current-engine'
    | 'history'
    | 'history-cleared'
    | 'bookmark-history'
    | 'bookmark-history-cleared';
  items?: SearchEngine[];
  currentEngineId?: string | null;
  engineId?: string;
  item?: SearchHistoryEntry | BookmarkHistoryEntry;
}

function applyEngines(items: SearchEngine[], currentId: string | null | undefined): void {
  engines.value = items;
  currentEngineId.value = currentId ?? items[0]?.id ?? '';
  pendingCurrentEngineId = '';
  reconcileManagerWithRealtimeEngines();
}

function capHistory(list: SearchHistoryEntry[]): SearchHistoryEntry[] {
  return historyLimit.value > 0 ? list.slice(0, historyLimit.value) : list;
}

function applyHistoryEntry(item: SearchHistoryEntry): void {
  history.value = capHistory([
    item,
    ...history.value.filter((entry) => entry.query !== item.query),
  ]);
}

function applyRecentBookmark(item: BookmarkHistoryEntry): void {
  recentBookmarks.value = [
    item,
    ...recentBookmarks.value.filter((entry) => entry.bookmarkId !== item.bookmarkId),
  ].slice(0, RECENT_BOOKMARKS);
}

function handleSearchEvent(event: SearchRealtimeEvent): void {
  switch (event.kind) {
    case 'engines':
      if (Array.isArray(event.items)) {
        enginesLoadSeq += 1;
        applyEngines(event.items, event.currentEngineId);
      }
      break;
    case 'current-engine':
      if (event.engineId) {
        if (engines.value.some((item) => item.id === event.engineId)) {
          enginesLoadSeq += 1;
          currentEngineId.value = event.engineId;
        } else if (engines.value.length === 0) {
          pendingCurrentEngineId = event.engineId;
        }
      }
      break;
    case 'history':
      if (event.item && 'query' in event.item) {
        historyLoadSeq += 1;
        applyHistoryEntry(event.item);
      }
      break;
    case 'history-cleared':
      historyLoadSeq += 1;
      historyEpoch += 1;
      history.value = [];
      break;
    case 'bookmark-history':
      if (event.item && 'bookmarkId' in event.item) {
        recentLoadSeq += 1;
        applyRecentBookmark(event.item);
      }
      break;
    case 'bookmark-history-cleared':
      recentLoadSeq += 1;
      recentEpoch += 1;
      recentBookmarks.value = [];
      break;
  }
}

watch(
  () => realtime.lastEvent,
  (event) => {
    if (!event) return;
    // 书签被编辑/删除后，最近打开列表和当前匹配结果都要跟着刷新
    if (event.topic === 'bookmarks') {
      scheduleBookmarkRefresh();
      return;
    }
    if (event.topic !== 'search') return;
    const data = event.data as SearchRealtimeEvent | null;
    if (!data || typeof data.kind !== 'string') return;
    handleSearchEvent(data);
  },
);

let bookmarkRefreshTimer: ReturnType<typeof setTimeout> | null = null;

function scheduleBookmarkRefresh(): void {
  recentLoadSeq += 1;
  if (bookmarkRefreshTimer) return;
  bookmarkRefreshTimer = setTimeout(() => {
    bookmarkRefreshTimer = null;
    void loadRecentBookmarks();
    refreshBookmarkMatches();
  }, 250);
}

onBeforeUnmount(() => {
  if (bookmarkRefreshTimer) clearTimeout(bookmarkRefreshTimer);
  if (searchTimer) clearTimeout(searchTimer);
  if (resyncTimer) clearTimeout(resyncTimer);
  if (iconFetchTask) iconFetchTask = null;
});

watch(
  () => realtime.status,
  (status) => {
    if (status !== 'open') return;
    // 断线重连后补一次全量，避免错过离线期间的变更
    if (realtimeHadOpened) {
      void reloadSearchData();
      void loadRecentBookmarks();
      refreshBookmarkMatches();
    }
    realtimeHadOpened = true;
  },
);

async function runBookmarkSearch(needle: string, seq: number): Promise<void> {
  bookmarkSearching.value = true;
  try {
    const result = await bookmarksApi.search(needle, BOOKMARK_SHOW);
    if (seq === searchSeq) {
      bookmarkMatches.value = result.slice(0, BOOKMARK_SHOW);
      bookmarkSearchError.value = '';
    }
  } catch {
    if (seq === searchSeq) {
      bookmarkMatches.value = [];
      bookmarkSearchError.value = '书签搜索失败，请稍后重试';
    }
  } finally {
    if (seq === searchSeq) bookmarkSearching.value = false;
  }
}

function refreshBookmarkMatches(): void {
  const needle = query.value.trim();
  if (!needle || needle.length > BOOKMARK_QUERY_MAX) return;
  if (searchTimer) {
    clearTimeout(searchTimer);
    searchTimer = null;
  }
  const seq = ++searchSeq;
  bookmarkSearchError.value = '';
  void runBookmarkSearch(needle, seq);
}

watch(query, () => {
  const needle = query.value.trim();
  // 立即作废在途请求，避免防抖期间旧结果回写到新关键词下
  const seq = ++searchSeq;
  if (searchTimer) {
    clearTimeout(searchTimer);
    searchTimer = null;
  }
  bookmarkSearchError.value = '';
  if (!needle) {
    bookmarkSearching.value = false;
    bookmarkMatches.value = [];
    return;
  }
  if (needle.length > BOOKMARK_QUERY_MAX) {
    bookmarkSearching.value = false;
    bookmarkMatches.value = [];
    bookmarkSearchError.value = `书签搜索最多支持 ${BOOKMARK_QUERY_MAX} 个字`;
    return;
  }

  // 新关键词一变化就丢弃旧结果，防抖/请求期间不再展示不匹配的旧条目
  bookmarkMatches.value = [];
  bookmarkSearching.value = true;
  searchTimer = setTimeout(() => {
    searchTimer = null;
    void runBookmarkSearch(needle, seq);
  }, 250);
});

function searchUrl(target: SearchEngine, value: string): string {
  const encoded = encodeURIComponent(value);
  const hasPlaceholder = target.url.includes('{query}') || target.url.includes('%s');
  if (!hasPlaceholder) return `${target.url}${encoded}`;
  return target.url.replaceAll('{query}', encoded).replaceAll('%s', encoded);
}

function engineName(id: string | null): string {
  if (!id) return '搜索';
  return engines.value.find((item) => item.id === id)?.name ?? '搜索';
}

function selectEngine(id: string): void {
  const previous = currentEngineId.value;
  currentEngineId.value = id;
  engineMenuOpen.value = false;
  void searchApi.setCurrentEngine(id).catch((error: unknown) => {
    if (currentEngineId.value === id) currentEngineId.value = previous;
    message.error((error as Error).message);
  });
}

let localEntrySeq = 0;

function nextLocalEntryId(): string {
  localEntrySeq += 1;
  return `local-${Date.now()}-${localEntrySeq}`;
}

function rememberHistory(entry: SearchHistoryEntry): void {
  history.value = capHistory([
    entry,
    ...history.value.filter((item) => item.query !== entry.query),
  ]);
}

/** 乐观写入历史；请求失败时只回滚仍属于本次请求的本地条目，避免影响其他端同步到的新数据 */
function applyOptimisticHistory(entry: SearchHistoryEntry, request: Promise<void>): void {
  const previous = history.value.find((item) => item.query === entry.query);
  const epoch = historyEpoch;
  rememberHistory(entry);
  void request.catch(() => {
    if (epoch !== historyEpoch) return;
    const index = history.value.findIndex((item) => item.id === entry.id);
    if (index < 0) return;
    const next = history.value.slice();
    if (previous) {
      next[index] = previous;
    } else {
      next.splice(index, 1);
    }
    history.value = next;
  });
}

/** 直接打开网址（和浏览器地址栏一致：新标签页打开）并写入历史 */
function openAddress(url: string): void {
  const entry: SearchHistoryEntry = {
    id: nextLocalEntryId(),
    query: url,
    engineId: null,
    engineName: '',
    kind: 'url',
    time: Date.now(),
  };
  applyOptimisticHistory(entry, searchApi.recordVisit(url));
  window.open(url, '_blank', 'noopener');
}

function submit(
  value = query.value.trim(),
  engineId: string | null = currentEngineId.value,
  mode: 'auto' | 'search' = 'auto',
  options: { keepCurrentEngine?: boolean } = {},
): void {
  const text = value.trim();
  if (!text) return;

  query.value = text;
  engineMenuOpen.value = false;

  // 像网址就直接打开；用户明确要求搜索时（Ctrl/⌘ + 回车、点「搜索」）跳过这一步
  if (mode === 'auto') {
    const address = resolveAddress(text);
    if (address.kind === 'url') {
      openAddress(address.url);
      return;
    }
  }

  const target = engines.value.find((item) => item.id === engineId) ?? currentEngine.value;
  if (!target) {
    message.warning('请先在搜索引擎管理里添加一个引擎');
    return;
  }

  if (!options.keepCurrentEngine && currentEngineId.value !== target.id) {
    currentEngineId.value = target.id;
    void searchApi.setCurrentEngine(target.id).catch(() => undefined);
  }

  // 历史记录最长 200 字，先与服务端保持一致的截断，避免乐观条目和服务器记录对不上
  const historyQuery = text.slice(0, 200);
  const entry: SearchHistoryEntry = {
    id: nextLocalEntryId(),
    query: historyQuery,
    engineId: target.id,
    engineName: target.name,
    kind: 'search',
    time: Date.now(),
  };
  applyOptimisticHistory(entry, searchApi.recordHistory(historyQuery, target.id));
  window.open(searchUrl(target, text), '_blank', 'noopener');
}

/** Ctrl / ⌘ + 回车：输入像网址时也强制走搜索引擎 */
function onSearchKeydown(event: KeyboardEvent): void {
  if (event.key !== 'Enter' || event.defaultPrevented) return;
  if (event.isComposing) return;
  if (!event.ctrlKey && !event.metaKey) return;
  event.preventDefault();
  submit(query.value, currentEngineId.value, 'search');
}

function fillFromHistory(item: SearchHistoryEntry): void {
  query.value = item.query;
  void nextTick(() => {
    searchInput.value?.focus();
    searchInput.value?.select();
  });
}

function rememberRecentBookmark(entry: BookmarkHistoryEntry): void {
  recentBookmarks.value = [
    entry,
    ...recentBookmarks.value.filter((item) => item.bookmarkId !== entry.bookmarkId),
  ].slice(0, RECENT_BOOKMARKS);
}

function applyOptimisticRecent(entry: BookmarkHistoryEntry, request: Promise<void>): void {
  const previous = recentBookmarks.value.find((item) => item.bookmarkId === entry.bookmarkId);
  const epoch = recentEpoch;
  rememberRecentBookmark(entry);
  void request.catch(() => {
    if (epoch !== recentEpoch) return;
    const index = recentBookmarks.value.indexOf(entry);
    if (index < 0) return;
    const next = recentBookmarks.value.slice();
    if (previous) {
      next[index] = previous;
    } else {
      next.splice(index, 1);
    }
    recentBookmarks.value = next;
  });
}

function openBookmark(bookmark: Bookmark): void {
  const entry: BookmarkHistoryEntry = {
    bookmarkId: bookmark.id,
    title: bookmark.title,
    url: bookmark.url,
    icon: bookmark.icon,
    openedAt: Date.now(),
  };
  applyOptimisticRecent(entry, searchApi.recordBookmarkOpen(bookmark.id));
  window.open(bookmark.url, '_blank', 'noopener');
}

function openRecentBookmark(item: BookmarkHistoryEntry): void {
  const entry: BookmarkHistoryEntry = { ...item, openedAt: Date.now() };
  applyOptimisticRecent(entry, searchApi.recordBookmarkOpen(item.bookmarkId));
  window.open(item.url, '_blank', 'noopener');
}

function clearHistory(): void {
  if (history.value.length === 0) return;
  dialog.warning({
    title: '清空搜索记录',
    content: '所有搜索历史都会被删除，确定继续吗？',
    positiveText: '清空',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await searchApi.clearHistory();
        historyLoadSeq += 1;
        historyEpoch += 1;
        history.value = [];
        message.success('搜索记录已清空');
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

function clearRecentBookmarks(): void {
  if (recentBookmarks.value.length === 0) return;
  dialog.warning({
    title: '清空最近打开',
    content: '所有最近打开的书签记录都会被删除。',
    positiveText: '清空',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await searchApi.clearBookmarkHistory();
        recentLoadSeq += 1;
        recentEpoch += 1;
        recentBookmarks.value = [];
        message.success('最近打开记录已清空');
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

function formatTime(ms: number): string {
  const date = new Date(ms);
  const pad = (value: number) => String(value).padStart(2, '0');
  return `${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

/* ------------------------------ 搜索引擎管理 ------------------------------ */

interface EngineDraft {
  name: string;
  letter: string;
  color: string;
  url: string;
  icon: string;
}

const managerOpen = ref(false);
const formOpen = ref(false);
const editingEngineId = ref<string | null>(null);
const draft = ref<EngineDraft>({ name: '', letter: '', color: '#0aa1e0', url: '', icon: '' });
const originalUrl = ref('');
const iconUploaded = ref(false);
const iconUploading = ref(false);
const iconFetching = ref(false);
const savingEngine = ref(false);
const iconInput = ref<HTMLInputElement>();
const engineImportInput = ref<HTMLInputElement>();
const enginesExporting = ref(false);
const enginesImporting = ref(false);
const iconRemoved = ref(false);
const originalIcon = ref('');
const draftPreview = ref('');
const IMPORT_FILE_MAX_BYTES = 2 * 1024 * 1024;
let iconFetchSeq = 0;
let iconFetchTask: { url: string; promise: Promise<void> } | null = null;
let originalEngine: SearchEngine | null = null;

/** 让仍在途的旧图标抓取请求失效，避免回写到当前表单 */
function invalidateIconFetch(): void {
  iconFetchSeq += 1;
  iconFetching.value = false;
  iconFetchTask = null;
}

function sameEngineValues(
  a: SearchEngine,
  b: { name: string; letter: string; color: string; url: string; icon: string },
): boolean {
  return (
    a.name === b.name &&
    a.letter === b.letter &&
    a.color === b.color &&
    a.url === b.url &&
    a.icon === b.icon
  );
}

function reconcileManagerWithRealtimeEngines(): void {
  if (!formOpen.value || !editingEngineId.value || savingEngine.value) return;
  const currentId = editingEngineId.value;
  const incoming = engines.value.find((item) => item.id === currentId);
  if (!incoming) {
    message.warning('正在编辑的搜索引擎已在其他设备删除，表单已关闭');
    cancelForm();
    return;
  }
  if (!originalEngine || sameEngineValues(incoming, originalEngine)) return;
  const draftValues = {
    name: draft.value.name.trim(),
    letter: draft.value.letter.trim(),
    color: draft.value.color || '#0aa1e0',
    url: draft.value.url.trim(),
    icon: draft.value.icon,
  };
  if (sameEngineValues(incoming, draftValues)) {
    originalEngine = { ...incoming };
    return;
  }
  message.warning('该搜索引擎已在其他设备修改，请重新编辑');
  cancelForm();
}

function reconcileManagerWithLoadedEngines(): void {
  if (!formOpen.value || !editingEngineId.value || savingEngine.value) return;
  const currentId = editingEngineId.value;
  if (!engines.value.some((item) => item.id === currentId)) {
    message.warning('正在编辑的搜索引擎已被删除，表单已关闭');
    cancelForm();
    return;
  }
  const incoming = engines.value.find((item) => item.id === currentId);
  if (incoming && originalEngine && !sameEngineValues(incoming, originalEngine)) {
    const draftValues = {
      name: draft.value.name.trim(),
      letter: draft.value.letter.trim(),
      color: draft.value.color || '#0aa1e0',
      url: draft.value.url.trim(),
      icon: draft.value.icon,
    };
    if (!sameEngineValues(incoming, draftValues)) {
      message.warning('该搜索引擎已在其他设备修改，请重新编辑');
      cancelForm();
    } else {
      originalEngine = { ...incoming };
    }
  }
}

interface EngineExportItem {
  name: string;
  letter: string;
  color: string;
  url: string;
  icon: string;
}

interface EngineExportFile {
  format: 'haven-search-engines';
  version: 1;
  exportedAt: string;
  engines: EngineExportItem[];
}

const managerGuard = useDirtyForm(
  () =>
    formOpen.value
      ? [draft.value.name, draft.value.letter, draft.value.color, draft.value.url, draft.value.icon]
      : [],
  () => {
    cancelForm();
    managerOpen.value = false;
  },
  '搜索引擎内容已经修改，关闭后不会保留。',
);
const { closeNow: closeManagerNow, confirmMaskClose: confirmManagerMask } = managerGuard;

function validSearchUrl(template: string): boolean {
  try {
    const sample = template.includes('{query}')
      ? template.replaceAll('{query}', 'test')
      : template.includes('%s')
        ? template.replaceAll('%s', 'test')
        : `${template}test`;
    const url = new URL(sample);
    if (url.protocol !== 'http:' && url.protocol !== 'https:') return false;
    // 与后端保持一致：不允许带账号密码的地址
    return !url.username && !url.password;
  } catch {
    return false;
  }
}

const draftIconSrc = computed(() => {
  if (!draft.value.icon) return '';
  if (draftPreview.value) return draftPreview.value;
  // 只有已保存到服务器的原图标才能直接走接口地址；新上传/新抓取用 data URL 预览
  if (editingEngineId.value && draft.value.icon === originalIcon.value) {
    return engineIconUrl(draft.value.icon);
  }
  return '';
});

function engineIconUrl(icon: string): string {
  return icon ? searchApi.iconUrl(icon) : '';
}

function downloadJson(filename: string, value: unknown): void {
  const blob = new Blob([JSON.stringify(value, null, 2)], { type: 'application/json' });
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement('a');
  anchor.href = url;
  anchor.download = filename;
  document.body.appendChild(anchor);
  anchor.click();
  anchor.remove();
  URL.revokeObjectURL(url);
}

function blobToDataUrl(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result ?? ''));
    reader.onerror = () => reject(new Error('读取图标失败'));
    reader.readAsDataURL(blob);
  });
}

async function engineIconDataUrl(icon: string): Promise<string> {
  if (!icon) return '';
  try {
    const response = await fetch(engineIconUrl(icon));
    if (!response.ok) return '';
    const blob = await response.blob();
    if (blob.size > auth.runtimeLimits.bookmarkIconMaxBytes) return '';
    return await blobToDataUrl(blob);
  } catch {
    return '';
  }
}

async function exportEngines(): Promise<void> {
  if (enginesExporting.value) return;
  enginesExporting.value = true;
  try {
    const items = await Promise.all(
      engines.value.map(async (item) => ({
        name: item.name,
        letter: item.letter,
        color: item.color,
        url: item.url,
        icon: await engineIconDataUrl(item.icon),
      })),
    );
    const data: EngineExportFile = {
      format: 'haven-search-engines',
      version: 1,
      exportedAt: new Date().toISOString(),
      engines: items,
    };
    downloadJson(`haven-search-engines-${new Date().toISOString().slice(0, 10)}.json`, data);
    message.success(`已导出 ${items.length} 个搜索引擎`);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    enginesExporting.value = false;
  }
}

function chooseEngineImport(): void {
  const input = engineImportInput.value;
  if (!input) return;
  input.value = '';
  input.click();
}

function normalizeEngineUrl(url: string): string {
  return url.trim().toLowerCase();
}

function colorOrFallback(value: unknown): string {
  return typeof value === 'string' && /^#[0-9a-f]{6}$/i.test(value) ? value : '#0aa1e0';
}

function sanitizeImportedEngine(raw: unknown): EngineExportItem | null {
  if (!raw || typeof raw !== 'object') return null;
  const item = raw as Partial<EngineExportItem>;
  const name = typeof item.name === 'string' ? item.name.trim().slice(0, 40) : '';
  const url = typeof item.url === 'string' ? item.url.trim().slice(0, 2048) : '';
  if (!name || !validSearchUrl(url)) return null;
  const rawIcon = typeof item.icon === 'string' ? item.icon : '';
  const maxIconChars = Math.ceil((auth.runtimeLimits.bookmarkIconMaxBytes * 4) / 3) + 1024;
  return {
    name,
    letter: typeof item.letter === 'string' ? item.letter.trim().slice(0, 3) : '',
    color: colorOrFallback(item.color),
    url,
    icon: rawIcon.length <= maxIconChars ? rawIcon : '',
  };
}

function dataUrlToFile(dataUrl: string, filename: string): File | null {
  const match = /^data:([^;,]+)?(;base64)?,(.*)$/.exec(dataUrl);
  if (!match) return null;
  const mime = match[1] || 'image/png';
  const payload = match[3] ?? '';
  try {
    const binary = match[2] ? atob(payload) : decodeURIComponent(payload);
    if (binary.length > auth.runtimeLimits.bookmarkIconMaxBytes) return null;
    const bytes = new Uint8Array(binary.length);
    for (let index = 0; index < binary.length; index += 1) {
      bytes[index] = binary.charCodeAt(index);
    }
    return new File([bytes], filename, { type: mime });
  } catch {
    return null;
  }
}

async function onEngineImportChange(event: Event): Promise<void> {
  const input = event.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = '';
  if (!file) return;
  if (file.size > IMPORT_FILE_MAX_BYTES) {
    message.error('配置文件不能超过 2MB');
    return;
  }

  let data: EngineExportFile;
  try {
    const parsed = JSON.parse(await file.text()) as Partial<EngineExportFile>;
    if (parsed.format !== 'haven-search-engines' || parsed.version !== 1) {
      throw new Error('不是有效的 Haven 搜索引擎配置文件');
    }
    if (!Array.isArray(parsed.engines)) {
      throw new Error('配置文件里没有搜索引擎');
    }
    data = parsed as EngineExportFile;
  } catch (error) {
    message.error((error as Error).message);
    return;
  }

  const items = data.engines
    .map((item) => sanitizeImportedEngine(item))
    .filter((item): item is EngineExportItem => Boolean(item));
  const existing = new Set(engines.value.map((item) => normalizeEngineUrl(item.url)));
  const accepted: EngineExportItem[] = [];
  let duplicates = 0;
  let overLimit = 0;

  for (const item of items) {
    const key = normalizeEngineUrl(item.url);
    if (existing.has(key)) {
      duplicates += 1;
      continue;
    }
    if (engines.value.length + accepted.length >= engineLimit.value) {
      overLimit += 1;
      continue;
    }
    existing.add(key);
    accepted.push(item);
  }

  const invalid = data.engines.length - items.length;
  if (accepted.length === 0) {
    const reasons: string[] = [];
    if (duplicates) reasons.push(`${duplicates} 个重复项`);
    if (overLimit) reasons.push(`${overLimit} 个超出数量上限`);
    if (invalid) reasons.push(`${invalid} 个格式无效`);
    message.warning(
      reasons.length ? `没有可导入的搜索引擎：${reasons.join('、')}` : '没有可导入的搜索引擎',
    );
    return;
  }

  const notes: string[] = [];
  if (duplicates) notes.push(`跳过 ${duplicates} 个重复项`);
  if (overLimit) notes.push(`跳过 ${overLimit} 个超出数量上限`);
  if (invalid) notes.push(`跳过 ${invalid} 个格式无效`);

  dialog.info({
    title: '导入搜索引擎',
    content: `将导入 ${accepted.length} 个搜索引擎${notes.length ? `，${notes.join('，')}` : ''}。`,
    positiveText: '开始导入',
    negativeText: '取消',
    onPositiveClick: async () => {
      enginesImporting.value = true;
      let imported = 0;
      let failed = 0;
      let iconFailed = 0;
      try {
        for (const item of accepted) {
          try {
            let icon = '';
            if (item.icon.startsWith('data:image/')) {
              const iconFile = dataUrlToFile(item.icon, 'engine-icon');
              if (iconFile) {
                try {
                  icon = await searchApi.uploadIcon(iconFile);
                } catch {
                  iconFailed += 1;
                }
              }
            }
            await searchApi.createEngine({
              name: item.name,
              letter: item.letter,
              color: item.color,
              url: item.url,
              icon,
            });
            imported += 1;
          } catch {
            failed += 1;
          }
        }
        await loadEngines();
        const parts = [`已导入 ${imported} 个搜索引擎`];
        if (failed) parts.push(`${failed} 个创建失败`);
        if (iconFailed) parts.push(`${iconFailed} 个图标恢复失败`);
        message.success(parts.join('，'));
      } finally {
        enginesImporting.value = false;
      }
    },
  });
}

function startAdd(): void {
  invalidateIconFetch();
  editingEngineId.value = null;
  originalEngine = null;
  originalUrl.value = '';
  originalIcon.value = '';
  iconUploaded.value = false;
  iconRemoved.value = false;
  draftPreview.value = '';
  draft.value = { name: '', letter: 'B', color: '#0aa1e0', url: '', icon: '' };
  formOpen.value = true;
  managerGuard.markClean();
}

function startEdit(item: SearchEngine): void {
  invalidateIconFetch();
  editingEngineId.value = item.id;
  originalEngine = { ...item };
  originalUrl.value = item.url;
  originalIcon.value = item.icon;
  iconUploaded.value = false;
  iconRemoved.value = false;
  draftPreview.value = '';
  draft.value = {
    name: item.name,
    letter: item.letter,
    color: item.color,
    url: item.url,
    icon: item.icon,
  };
  formOpen.value = true;
  managerGuard.markClean();
}

function cancelForm(): void {
  formOpen.value = false;
  editingEngineId.value = null;
  originalEngine = null;
  managerGuard.markClean();
}

async function onIconChange(event: Event): Promise<void> {
  const input = event.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = '';
  if (!file) return;

  invalidateIconFetch();
  iconUploading.value = true;
  try {
    const preview = await blobToDataUrl(file).catch(() => '');
    draft.value.icon = await searchApi.uploadIcon(file);
    draftPreview.value = preview;
    iconUploaded.value = true;
    iconRemoved.value = false;
    message.success('图标已上传');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    iconUploading.value = false;
  }
}

async function fetchEngineIcon(notify = false): Promise<void> {
  if (iconUploaded.value || iconRemoved.value) return;
  if (!validSearchUrl(draft.value.url)) {
    if (notify) message.warning('请输入有效的搜索地址');
    return;
  }

  const url = draft.value.url.trim();
  const urlChanged = url !== originalUrl.value;
  if (draft.value.icon && !urlChanged) return;

  // 同一网址已有抓取请求在途时直接复用，避免 blur + 保存重复请求消耗限流额度
  if (iconFetchTask && iconFetchTask.url === url) {
    await iconFetchTask.promise;
    if (notify) {
      if (draft.value.icon) message.success('已自动获取图标');
      else message.warning('没有自动获取到图标，可以手动上传');
    }
    return;
  }

  const seq = ++iconFetchSeq;
  iconFetching.value = true;
  const task = (async () => {
    try {
      const result = await searchApi.fetchIcon(url);
      if (seq !== iconFetchSeq || draft.value.url.trim() !== url) return;
      if (result.file) {
        draft.value.icon = result.file;
        draftPreview.value = result.preview;
        if (notify) message.success('已自动获取图标');
      } else if (urlChanged) {
        draft.value.icon = '';
        draftPreview.value = '';
      }
    } catch {
      if (seq === iconFetchSeq && draft.value.url.trim() === url && urlChanged) {
        // 网址已经变了但新图标没抓到，不能继续沿用旧站点的图标
        draft.value.icon = '';
        draftPreview.value = '';
      }
      if (notify) message.warning('没有自动获取到图标，可以手动上传');
    } finally {
      if (seq === iconFetchSeq) {
        iconFetching.value = false;
        if (iconFetchTask?.url === url) iconFetchTask = null;
      }
    }
  })();
  iconFetchTask = { url, promise: task };
  await task;
}

function removeDraftIcon(): void {
  invalidateIconFetch();
  draft.value.icon = '';
  draftPreview.value = '';
  iconUploaded.value = false;
  iconRemoved.value = true;
}

async function saveEngine(): Promise<void> {
  if (savingEngine.value) return;
  const name = draft.value.name.trim();
  const url = draft.value.url.trim();
  if (!name) {
    message.warning('请输入搜索引擎名称');
    return;
  }
  if (!validSearchUrl(url)) {
    message.warning('请输入有效的 http/https 搜索地址');
    return;
  }

  savingEngine.value = true;
  try {
    const urlChanged = url !== originalUrl.value;
    if (!iconUploaded.value && !iconRemoved.value && (!draft.value.icon || urlChanged)) {
      await fetchEngineIcon(false);
    }

    const payload = {
      name,
      letter: draft.value.letter.trim(),
      color: draft.value.color || '#0aa1e0',
      url,
      icon: draft.value.icon,
    };
    const editingId = editingEngineId.value;
    const persist = (body: typeof payload) =>
      editingId
        ? searchApi.updateEngine(editingId, {
            ...body,
            expectedUpdatedAt: originalEngine?.updatedAt,
          })
        : searchApi.createEngine(body);

    try {
      await persist(payload);
    } catch (error) {
      // 表单停留过久时临时预览引用可能已被维护任务清理，用本地 data URL 重新上传后重试一次
      if (
        (error as Error).message.includes('图标不存在或无权使用') &&
        payload.icon &&
        draftPreview.value.startsWith('data:image/')
      ) {
        const iconFile = dataUrlToFile(draftPreview.value, 'engine-icon');
        if (!iconFile) throw error;
        const uploadedIcon = await searchApi.uploadIcon(iconFile);
        draft.value.icon = uploadedIcon;
        iconUploaded.value = true;
        await persist({ ...payload, icon: uploadedIcon });
      } else {
        throw error;
      }
    }
    formOpen.value = false;
    editingEngineId.value = null;
    originalEngine = null;
    managerGuard.markClean();
    await loadEngines();
    message.success('搜索引擎已保存');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    savingEngine.value = false;
  }
}

function deleteEngine(item: SearchEngine): void {
  if (engines.value.length <= 1) {
    message.warning('至少保留一个搜索引擎');
    return;
  }
  dialog.warning({
    title: '删除搜索引擎',
    content: `确定删除「${item.name}」吗？`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await searchApi.deleteEngine(item.id, item.updatedAt);
        await loadEngines();
        if (editingEngineId.value === item.id) cancelForm();
        message.success('已删除');
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

function openManager(): void {
  managerOpen.value = true;
  cancelForm();
}
</script>

<template>
  <div class="search-app">
    <div class="hero">
      <HavenLogo class="hero-logo" :src="logoHaven" aspect="266 / 139" label="Haven" />

      <div class="search-box">
        <SearchInput
          ref="searchInput"
          v-model="query"
          class="hero-search"
          size="large"
          placeholder="搜索关键词，或输入网址直接打开…"
          :busy="bookmarkSearching"
          :submit-title="submitTitle"
          @search="submit()"
          @keydown="onSearchKeydown"
        >
          <template #prefix>
            <div ref="engineSelectRef" class="engine-select" @click.stop>
              <button
                class="engine-select-btn"
                :title="currentEngine ? `当前：${currentEngine.name}` : '选择搜索引擎'"
                @click="engineMenuOpen = !engineMenuOpen"
              >
                <img
                  v-if="currentEngine?.icon && !imageFailed(engineIconUrl(currentEngine.icon))"
                  :src="engineIconUrl(currentEngine.icon)"
                  alt=""
                  class="engine-select-icon"
                  @error="markImageFailed(engineIconUrl(currentEngine.icon))"
                />
                <span
                  v-else
                  class="engine-badge"
                  :style="{ background: currentEngine?.color ?? 'var(--h-text-dim)' }"
                >
                  {{ currentEngine?.letter ?? '?' }}
                </span>
              </button>

              <div v-if="engineMenuOpen" class="engine-menu">
                <button
                  v-for="item in engines"
                  :key="item.id"
                  class="engine-menu-item"
                  @click="selectEngine(item.id)"
                >
                  <img
                    v-if="item.icon && !imageFailed(engineIconUrl(item.icon))"
                    :src="engineIconUrl(item.icon)"
                    alt=""
                    class="engine-select-icon"
                    @error="markImageFailed(engineIconUrl(item.icon))"
                  />
                  <span v-else class="engine-badge" :style="{ background: item.color }">
                    {{ item.letter }}
                  </span>
                  <span class="engine-menu-name">{{ item.name }}</span>
                  <IconCheck v-if="item.id === currentEngineId" class="engine-menu-check" />
                </button>
                <button
                  class="engine-menu-manage"
                  @click="
                    engineMenuOpen = false;
                    openManager();
                  "
                >
                  <IconSettings2 />
                  管理搜索引擎
                </button>
              </div>
            </div>
          </template>
        </SearchInput>
      </div>
    </div>

    <div class="body">
      <template v-if="hasQuery">
        <div v-if="urlTarget" class="direct-open">
          <button class="direct-open-main" @click="submit()">
            <span class="direct-open-icon"><IconGlobe /></span>
            <span class="direct-open-text">
              <span class="direct-open-url">{{ displayAddress(urlTarget.url) }}</span>
              <span class="direct-open-hint">回车在新标签页打开；Ctrl / ⌘ + 回车改用搜索</span>
            </span>
          </button>
          <button
            class="direct-open-alt"
            :title="`用 ${currentEngine?.name ?? '搜索引擎'} 搜索「${query}」，快捷键 Ctrl / ⌘ + 回车`"
            @click="submit(query, currentEngineId, 'search')"
          >
            <IconSearch />
            搜索
          </button>
        </div>

        <div class="result-tabs">
          <button :class="{ active: resultMode === 'split' }" @click="resultMode = 'split'">
            双栏
          </button>
          <button :class="{ active: resultMode === 'bookmarks' }" @click="resultMode = 'bookmarks'">
            书签匹配 {{ bookmarkMatches.length }}
          </button>
          <button :class="{ active: resultMode === 'history' }" @click="resultMode = 'history'">
            搜索历史 {{ historyMatches.length }}
          </button>
        </div>

        <div class="result-grid" :class="{ single: resultMode !== 'split' }">
          <section v-if="resultMode !== 'history'" class="result-col">
            <h2>
              <IconBookmark /> 书签匹配 <span>{{ bookmarkMatches.length }}</span>
              <span v-if="bookmarkSearching" class="searching-hint">搜索中…</span>
            </h2>
            <div class="col-scroll">
              <button
                v-for="item in bookmarkMatches"
                :key="item.id"
                class="row"
                @click="openBookmark(item)"
              >
                <span class="row-icon"><IconBookmark /></span>
                <span class="row-main">
                  <MarqueeText class="row-title" mode="hover" :speed="30">
                    <HighlightText :text="item.title" :query="query" />
                  </MarqueeText>
                  <MarqueeText class="row-sub" mode="hover" :speed="30">
                    <HighlightText :text="hostOf(item.url)" :query="query" />
                  </MarqueeText>
                </span>
                <IconArrowUpRight class="row-external" />
              </button>
              <CatEmpty
                v-if="
                  resultMode === 'bookmarks' &&
                  bookmarkMatches.length === 0 &&
                  !bookmarkSearching &&
                  !bookmarkSearchError
                "
                size="xs"
                text="没有匹配的书签"
                hint="换个关键词，猫再翻翻书签"
              />
              <p v-else-if="bookmarkSearchError && !bookmarkSearching" class="col-empty">
                {{ bookmarkSearchError }}
              </p>
            </div>
          </section>

          <section v-if="resultMode !== 'bookmarks'" class="result-col">
            <h2>
              <IconHistory /> 搜索历史匹配 <span>{{ historyMatches.length }}</span>
              <button v-if="history.length" class="clear-all" @click="clearHistory">清空</button>
            </h2>
            <div class="col-scroll">
              <div
                v-for="item in historyMatches"
                :key="`${item.query}-${item.time}`"
                class="row"
                role="button"
                tabindex="0"
                :title="`填入搜索框：${item.query}`"
                @click="fillFromHistory(item)"
                @keydown.enter.self.prevent="fillFromHistory(item)"
                @keydown.space.self.prevent="fillFromHistory(item)"
              >
                <span class="row-icon" :class="item.kind === 'url' ? 'direct' : 'history'">
                  <IconGlobe v-if="item.kind === 'url'" />
                  <IconHistory v-else />
                </span>
                <span class="row-main">
                  <MarqueeText class="row-title" mode="hover" :speed="30">
                    <HighlightText
                      :text="item.kind === 'url' ? displayAddress(item.query) : item.query"
                      :query="query"
                    />
                  </MarqueeText>
                  <MarqueeText class="row-sub" mode="hover" :speed="30"
                    >{{
                      item.kind === 'url'
                        ? '直接访问'
                        : item.engineName || engineName(item.engineId)
                    }}
                    · {{ formatTime(item.time) }}</MarqueeText
                  >
                </span>
                <button
                  class="row-external-btn"
                  :title="item.kind === 'url' ? '在新标签页打开' : '在新标签页搜索'"
                  :aria-label="item.kind === 'url' ? '在新标签页打开' : '在新标签页搜索'"
                  @click.stop="
                    submit(item.query, item.engineId, item.kind === 'search' ? 'search' : 'auto', {
                      keepCurrentEngine: true,
                    })
                  "
                >
                  <IconArrowUpRight />
                </button>
              </div>
              <CatEmpty
                v-if="resultMode === 'history' && historyMatches.length === 0"
                size="xs"
                text="没有匹配的搜索历史"
                hint="搜索过的内容会记在这里"
              />
            </div>
          </section>
        </div>

        <CatEmpty
          v-if="resultMode === 'split' && !hasResults && !bookmarkSearching && !bookmarkSearchError"
          size="sm"
          :text="
            urlTarget
              ? `没有匹配的书签或历史，按回车直接打开 ${displayAddress(urlTarget.url)}`
              : `没有匹配的书签或历史，按回车用 ${currentEngine?.name ?? '搜索引擎'} 搜索「${query}」`
          "
          :hint="
            urlTarget ? '回车直接打开，或点「搜索」用搜索引擎搜' : '换个关键词，或换一个搜索引擎'
          "
        />
      </template>

      <template v-else>
        <section v-if="recentChips.length > 0" class="section">
          <h2>
            <IconHistory /> 最近搜索
            <button class="clear-all" @click="clearHistory">清空</button>
          </h2>
          <div class="chips">
            <button
              v-for="item in recentChips"
              :key="`${item.query}-${item.time}`"
              class="chip"
              :title="item.kind === 'url' ? '直接打开' : item.query"
              @click="
                submit(item.query, item.engineId, item.kind === 'search' ? 'search' : 'auto', {
                  keepCurrentEngine: true,
                })
              "
            >
              {{ item.kind === 'url' ? displayAddress(item.query) : item.query }}
            </button>
          </div>
        </section>

        <section v-if="recentBookmarks.length > 0" class="section">
          <h2>
            <IconBookmark /> 最近打开书签
            <button class="clear-all" @click="clearRecentBookmarks">清空</button>
          </h2>
          <div class="bookmarks">
            <button
              v-for="item in recentBookmarks"
              :key="item.bookmarkId"
              class="bookmark"
              @click="openRecentBookmark(item)"
            >
              <img
                v-if="item.icon && !imageFailed(`/api/bookmarks/icons/${item.icon}`)"
                :src="`/api/bookmarks/icons/${item.icon}`"
                alt=""
                @error="markImageFailed(`/api/bookmarks/icons/${item.icon}`)"
              />
              <span v-else class="bookmark-letter">{{ (item.title[0] ?? '?').toUpperCase() }}</span>
              <span class="bookmark-text">
                <MarqueeText class="bookmark-name" mode="hover" :speed="30" :text="item.title" />
                <MarqueeText
                  class="bookmark-host"
                  mode="hover"
                  :speed="30"
                  :text="hostOf(item.url)"
                />
              </span>
            </button>
          </div>
        </section>
      </template>
    </div>

    <FormDialog
      :show="managerOpen"
      title="搜索引擎管理"
      width="md"
      @mask-click="confirmManagerMask"
      @esc="closeManagerNow"
      @update:show="(value) => !value && closeManagerNow()"
    >
      <div class="engine-list">
        <div v-for="item in engines" :key="item.id" class="engine-row">
          <img
            v-if="item.icon && !imageFailed(engineIconUrl(item.icon))"
            :src="engineIconUrl(item.icon)"
            alt=""
            class="engine-row-icon"
            @error="markImageFailed(engineIconUrl(item.icon))"
          />
          <span v-else class="engine-badge" :style="{ background: item.color }">{{
            item.letter
          }}</span>
          <div class="engine-main">
            <span class="engine-name">{{ item.name }}</span>
            <span class="engine-url">{{ item.url }}</span>
          </div>
          <NButton size="tiny" quaternary @click="startEdit(item)">编辑</NButton>
          <NButton
            size="tiny"
            quaternary
            type="error"
            :disabled="engines.length <= 1"
            @click="deleteEngine(item)"
          >
            删除
          </NButton>
        </div>
        <CatEmpty
          v-if="engines.length === 0"
          size="xs"
          text="还没有搜索引擎，点下方按钮添加"
          hint="添加后猫才知道去哪儿找"
        />
      </div>

      <input
        ref="engineImportInput"
        type="file"
        accept=".json,application/json"
        hidden
        @change="onEngineImportChange"
      />

      <div v-if="formOpen" class="engine-form">
        <div class="engine-form-title">
          {{ editingEngineId ? '编辑搜索引擎' : '添加搜索引擎' }}
        </div>
        <NForm label-placement="top" size="small">
          <div class="form-grid">
            <FormField label="名称">
              <NInput v-model:value="draft.name" placeholder="Google" />
            </FormField>
            <FormField label="字母">
              <NInput v-model:value="draft.letter" maxlength="3" placeholder="G" />
            </FormField>
            <FormField label="颜色">
              <NColorPicker v-model:value="draft.color" size="small" :show-alpha="false" />
            </FormField>
          </div>
          <FormField
            label="搜索地址"
            hint="用 {query} 表示关键词；不写会自动把关键词追加到地址末尾。"
          >
            <NInput
              v-model:value="draft.url"
              placeholder="https://example.com/search?q={query}"
              @blur="fetchEngineIcon(false)"
            />
          </FormField>
        </NForm>

        <div class="icon-field">
          <span class="icon-label">图标</span>
          <img
            v-if="draftIconSrc && !imageFailed(draftIconSrc)"
            :src="draftIconSrc"
            alt=""
            class="engine-form-icon"
            @error="markImageFailed(draftIconSrc)"
          />
          <span v-else class="engine-badge" :style="{ background: draft.color }">
            {{ draft.letter || '?' }}
          </span>
          <NButton size="tiny" quaternary :loading="iconFetching" @click="fetchEngineIcon(true)">
            <template #icon><IconSparkles /></template>
            自动获取
          </NButton>
          <NButton size="tiny" quaternary :loading="iconUploading" @click="iconInput?.click()">
            <template #icon><IconUpload /></template>
            上传
          </NButton>
          <NButton v-if="draft.icon" size="tiny" quaternary @click="removeDraftIcon">
            移除
          </NButton>
          <input
            ref="iconInput"
            type="file"
            accept="image/png,image/jpeg,image/webp,image/gif,image/avif,image/svg+xml,image/x-icon,image/bmp"
            hidden
            @change="onIconChange"
          />
        </div>

        <FormActions
          :loading="savingEngine || iconFetching"
          @cancel="cancelForm"
          @submit="saveEngine"
        />
      </div>

      <template #footer>
        <div class="manager-footer">
          <template v-if="!formOpen">
            <NButton
              size="small"
              :loading="enginesImporting"
              :disabled="enginesExporting"
              @click="chooseEngineImport"
            >
              导入
            </NButton>
            <NButton
              size="small"
              :loading="enginesExporting"
              :disabled="enginesImporting"
              @click="exportEngines"
            >
              导出
            </NButton>
          </template>
          <span class="footer-spacer" />
          <NButton v-if="!formOpen" size="small" type="primary" @click="startAdd">
            添加搜索引擎
          </NButton>
          <NButton size="small" @click="closeManagerNow()">关闭</NButton>
        </div>
      </template>
    </FormDialog>
  </div>
</template>

<style scoped>
.search-app {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  overflow-y: auto;
  background:
    radial-gradient(48rem 28rem at 50% -10%, var(--h-primary-soft), transparent 70%),
    var(--h-surface);
}

.hero {
  display: flex;
  flex-shrink: 0;
  flex-direction: column;
  gap: 0.5rem;
  align-items: center;
  padding: 2.5rem 1.25rem 1.25rem;
  text-align: center;
}

.logo {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 3rem;
  height: 3rem;
  font-size: 1.5rem;
  color: var(--h-on-primary);
  background: linear-gradient(
    140deg,
    color-mix(in oklab, var(--h-primary) 95%, white),
    color-mix(in oklab, var(--h-primary) 45%, #6366f1)
  );
  border-radius: 0.875rem;
  box-shadow: 0 0.75rem 1.75rem color-mix(in oklab, var(--h-primary) 28%, transparent);
}

h1 {
  margin: 0.375rem 0 0;
  font-size: 1.25rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.hero p {
  margin: 0 0 0.5rem;
  font-size: 0.75rem;
  color: var(--h-text-dim);
}

.search-box {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  width: min(38rem, 100%);
}

.hero-search {
  /* 图标尺寸与四周留白成对出现：40px 框高 - 上下边框 2px - 2 × 5px 留白 = 28px */
  --engine-chip-size: 1.75rem;
  --engine-chip-inset: 0.3125rem;

  flex: 1;
  min-width: 0;
}

/* 搜索引擎图标紧贴左侧一点点，且和上、下、右（图标与输入文字的间距）用同一份留白 */
.hero-search.h-search :deep(.h-search__shell) {
  gap: var(--engine-chip-inset);
  padding-right: var(--engine-chip-inset);
  padding-left: var(--engine-chip-inset);
}

.engine-badge {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.5rem;
  height: 1.5rem;
  font-size: 0.625rem;
  font-weight: 600;
  color: #fff;
  border-radius: 0.375rem;
}

.engines {
  display: flex;
  flex-wrap: wrap;
  gap: 0.3125rem;
  justify-content: center;
  margin-top: 0.25rem;
}

.engine {
  display: flex;
  gap: 0.3125rem;
  align-items: center;
  height: 1.625rem;
  padding: 0 0.5rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid transparent;
  border-radius: 999rem;
}

.engine:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.engine.active {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.engine.manage {
  border-color: var(--h-border);
}

.engine-dot {
  width: 0.375rem;
  height: 0.375rem;
  border-radius: 50%;
}

.body {
  padding: 0.5rem 1.25rem 1.25rem;
}

/* 输入被识别成网址时的两个入口：直接打开 / 仍然用搜索引擎搜索 */
.direct-open {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  width: 100%;
  max-width: 42rem;
  padding: 0.375rem;
  margin: 0 auto 0.75rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-primary-border);
  border-radius: 0.75rem;
}

.direct-open-main {
  display: flex;
  flex: 1;
  gap: 0.625rem;
  align-items: center;
  min-width: 0;
  padding: 0.25rem 0.375rem;
  text-align: left;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.5rem;
  transition: background 0.12s ease;
}

.direct-open-main:hover {
  background: var(--h-primary-soft);
}

.direct-open-icon {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
  font-size: 0.875rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-radius: 0.4375rem;
}

.direct-open-text {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
}

.direct-open-url {
  overflow: hidden;
  font-size: 0.8125rem;
  color: var(--h-text-strong);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.direct-open-hint {
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.direct-open-alt {
  display: flex;
  flex-shrink: 0;
  gap: 0.25rem;
  align-items: center;
  height: 1.875rem;
  padding: 0 0.625rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
  transition:
    color 0.12s ease,
    background 0.12s ease,
    border-color 0.12s ease;
}

.direct-open-alt:hover {
  color: var(--h-primary);
  background: var(--h-hover);
  border-color: var(--h-primary-border);
}

.result-tabs {
  display: flex;
  gap: 0.125rem;
  width: fit-content;
  padding: 0.125rem;
  margin: 0 auto 0.75rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.result-tabs button {
  height: 1.625rem;
  padding: 0 0.625rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.result-tabs button:hover {
  color: var(--h-text-strong);
}

.result-tabs button.active {
  color: var(--h-primary);
  background: var(--h-primary-soft);
  box-shadow: inset 0 0 0 1px var(--h-primary-border);
}

.result-grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
  gap: 1rem;
  max-width: 58rem;
  margin: 0 auto;
}

.result-grid.single {
  grid-template-columns: minmax(0, 1fr);
  max-width: 42rem;
}

.result-col {
  min-width: 0;
  padding: 0.75rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.75rem;
}

.result-col h2 {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  margin: 0 0 0.5rem;
  font-size: 0.6875rem;
  font-weight: 600;
  color: var(--h-text-dim);
  letter-spacing: 0.06em;
}

.result-col h2 span {
  color: var(--h-text-dim);
  opacity: 0.7;
}

.result-col h2 .searching-hint {
  margin-left: auto;
  font-weight: 500;
  color: var(--h-primary);
  letter-spacing: 0;
  opacity: 1;
}

.col-scroll {
  max-height: 18rem;
  overflow-y: auto;
}

.col-empty {
  padding: 1rem 0;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
}

.section {
  max-width: 42rem;
  margin: 0 auto 1rem;
}

.section h2 {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  margin: 0 0 0.5rem;
  font-size: 0.6875rem;
  font-weight: 600;
  color: var(--h-text-dim);
  letter-spacing: 0.06em;
}

.clear-all {
  margin-left: auto;
  padding: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
}

.clear-all:hover {
  color: var(--h-danger);
}

.row {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  width: 100%;
  padding: 0.5rem 0.625rem;
  text-align: left;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.5rem;
}

.row:hover {
  background: var(--h-hover);
}

.row:focus-visible {
  outline: 2px solid var(--h-primary-border);
  outline-offset: -2px;
}

.row-icon {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-radius: 0.4375rem;
}

.row-icon.history {
  color: var(--h-warning);
  background: color-mix(in oklab, var(--h-warning) 14%, transparent);
}

.row-icon.direct {
  color: var(--h-primary);
  background: var(--h-primary-soft);
}

.row-main {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
}

.row-title {
  min-width: 0;
  font-size: 0.8125rem;
  color: var(--h-text);
}

.row-sub {
  min-width: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.row-external {
  flex-shrink: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  opacity: 0.6;
}

.row-external-btn {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
  padding: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
  opacity: 0.6;
  transition:
    color 0.12s ease,
    background 0.12s ease,
    opacity 0.12s ease;
}

.row-external-btn:hover {
  color: var(--h-primary);
  background: var(--h-hover);
  opacity: 1;
}

.chips {
  display: flex;
  flex-wrap: wrap;
  gap: 0.375rem;
}

.chip {
  padding: 0.1875rem 0.625rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 999rem;
}

.chip:hover {
  color: var(--h-primary);
  border-color: var(--h-primary-border);
}

.bookmarks {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(7rem, 1fr));
  gap: 0.5rem;
}

.bookmark {
  display: flex;
  gap: 0.4375rem;
  align-items: center;
  height: 2.5rem;
  padding: 0 0.5rem;
  overflow: hidden;
  text-align: left;
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.bookmark:hover {
  border-color: var(--h-primary-border);
}

.bookmark img {
  flex-shrink: 0;
  width: 1.25rem;
  height: 1.25rem;
  object-fit: contain;
}

.bookmark-letter {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.25rem;
  height: 1.25rem;
  font-size: 0.625rem;
  font-weight: 600;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-radius: 0.3125rem;
}

.bookmark-name {
  min-width: 0;
  font-size: 0.6875rem;
  color: var(--h-text);
}

.hint {
  max-width: 42rem;
  padding: 1rem;
  margin: 0.75rem auto 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
}

/* ------------------------------ 搜索引擎管理 ------------------------------ */

.engine-list {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
  max-height: 16rem;
  overflow-y: auto;
}

.engine-row {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  padding: 0.4375rem 0.5rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.engine-main {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
}

.engine-name {
  font-size: 0.8125rem;
  color: var(--h-text);
}

.engine-url {
  overflow: hidden;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.engine-empty {
  padding: 1rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
}

.engine-form {
  padding: 0.75rem;
  margin-top: 0.75rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-primary-border);
  border-radius: 0.5rem;
}

.engine-form-title {
  margin-bottom: 0.5rem;
  font-size: 0.75rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.form-grid {
  display: grid;
  grid-template-columns: 2fr 0.8fr 0.8fr;
  gap: 0.5rem;
}

.manager-footer {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem;
  align-items: center;
}

.footer-spacer {
  flex: 1;
}

@media (max-width: 720px) {
  .result-grid {
    grid-template-columns: minmax(0, 1fr);
  }

  .col-scroll {
    max-height: 14rem;
  }

  .form-grid {
    grid-template-columns: 1fr 1fr;
  }
}
.engine-row-icon,
.engine-form-icon {
  flex-shrink: 0;
  width: 1.75rem;
  height: 1.75rem;
  object-fit: contain;
  background: color-mix(in oklab, var(--h-surface) 18%, white 82%);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.icon-field {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem;
  align-items: center;
  margin-top: 0.75rem;
}

.icon-label {
  font-size: 0.75rem;
  color: var(--h-text-dim);
}

.hero {
  padding: 1.5rem 1.25rem 1rem;
}

.hero-logo {
  width: min(15rem, 70%);
  height: auto;
  max-height: 6rem;
  object-fit: contain;
}

.engine-select {
  position: relative;
  flex-shrink: 0;
}

.engine-select-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 0;
  cursor: pointer;
  background: transparent;
  border: 0;
}

.engine-select-btn .engine-select-icon,
.engine-select-btn .engine-badge {
  width: var(--engine-chip-size);
  height: var(--engine-chip-size);
  border-radius: 0.4375rem;
}

.engine-select-btn .engine-badge {
  font-size: 0.75rem;
}

.engine-select-icon {
  width: 1.5rem;
  height: 1.5rem;
  object-fit: contain;
  background: color-mix(in oklab, var(--h-surface) 18%, white 82%);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.engine-menu {
  position: absolute;
  top: calc(100% + 0.5rem);
  left: -0.25rem;
  z-index: 50;
  width: 14rem;
  padding: 0.375rem;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.625rem;
  box-shadow: 0 0.75rem 2rem rgba(0, 0, 0, 0.22);
}

.engine-menu-item {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  width: 100%;
  height: 2.25rem;
  padding: 0 0.5rem;
  font-size: 0.75rem;
  color: var(--h-text);
  text-align: left;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.engine-menu-item:hover {
  background: var(--h-hover);
}

.engine-menu-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.engine-menu-check {
  flex-shrink: 0;
  color: var(--h-primary);
}

.engine-menu-manage {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  width: 100%;
  height: 2.25rem;
  padding: 0 0.5rem;
  margin-top: 0.25rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-top: 1px solid var(--h-border);
  border-radius: 0 0 0.375rem 0.375rem;
}

.engine-menu-manage:hover {
  color: var(--h-primary);
  background: var(--h-hover);
}

.bookmark {
  height: auto;
  min-height: 2.75rem;
  padding: 0.375rem 0.5rem;
}

.bookmark-text {
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.bookmark-host {
  min-width: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}
</style>
