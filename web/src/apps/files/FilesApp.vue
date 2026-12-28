<script setup lang="ts">
import { useElementSize, useEventListener } from '@vueuse/core';
import IconChevronDown from '~icons/lucide/chevron-down';
import IconEllipsis from '~icons/lucide/ellipsis';
import IconFolder from '~icons/lucide/folder';
import IconPanelLeft from '~icons/lucide/panel-left';
import IconPlus from '~icons/lucide/plus';
import IconX from '~icons/lucide/x';
import { NButton, NDropdown, useMessage, type DropdownOption } from 'naive-ui';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { useFileConflict } from '@/composables/useFileConflict';
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';

import { filesApi, type FileConflict } from '@/api/files';
import { ApiError } from '@/api/http';
import CatEmpty from '@/components/CatEmpty.vue';
import TrashIcon from '@/components/ui/TrashIcon.vue';
import { useAuthStore } from '@/stores/auth';
import { useRealtimeStore } from '@/stores/realtime';
import { useTaskStore } from '@/stores/tasks';
import { useWindowStore } from '@/stores/window';
import type { FileEntry } from '@/types/api';
import { dangerOption, dividerOption } from '@/utils/dropdown';
import { APP_COMPACT_WIDTH } from '@/utils/layout';
import { isPlayableVideo } from '@/utils/media';
import DirectoryTree from './DirectoryTree.vue';
import FileBrowser from './FileBrowser.vue';
import FileConflictDialog from './FileConflictDialog.vue';
import FileEditor from './FileEditor.vue';
import FilePreview from './FilePreview.vue';
import TrashView from './TrashView.vue';
import {
  baseNameOfPath,
  joinFilePath,
  normalizeFilePath,
  normalizeMovePaths,
  pendingMoveFor,
  pendingMoveVersion,
  rememberPendingMove,
  targetContainsSource,
  type FileMoveRequest,
} from './fileMove';
import { fileIcon } from './icons';
import { dropTabSearchSession } from './searchSession';

interface BaseTab {
  id: string;
  path: string;
  title: string;
}

interface DirTab extends BaseTab {
  kind: 'dir';
  history: string[];
  historyIndex: number;
}

interface FileTab extends BaseTab {
  kind: 'file';
  ext: string;
  mime: string;
  isText: boolean;
  content: string;
  /** 已保存到磁盘的内容基线，用于判断当前内容是否真的发生了修改 */
  savedContent: string;
  size: number;
  mtime: number;
  dirty: boolean;
  saving: boolean;
  /** 草稿请求在途（只用于状态提示，不触发顶部进度条） */
  draftSaving: boolean;
  /** 最近一次草稿成功写入的时间，编辑/手动保存后清空 */
  draftSavedAt: number | null;
  /** 从目录打开时记住目录标签，关闭文件后原样恢复前进/后退历史 */
  returnTab?: DirTab;
}

interface TrashTab extends BaseTab {
  kind: 'trash';
}

type Tab = DirTab | FileTab | TrashTab;

const message = useMessage();
const dialog = useSafeDialog();
const auth = useAuthStore();
const tasks = useTaskStore();
const windows = useWindowStore();
const {
  conflictOpen,
  conflictNames,
  conflictDangerousNames,
  askConflict,
  chooseConflict,
  onConflictShow,
} = useFileConflict();

const tabs = ref<Tab[]>([]);
const activeId = ref<string | null>(null);
const treeRefresh = ref(0);
const favoritesToken = ref(0);
const historyToken = ref(0);
const clipboard = ref<{ mode: 'copy' | 'cut'; paths: string[] } | null>(null);
const scrollRestoreToken = ref(0);

const realtime = useRealtimeStore();
let treeRefreshTimer: ReturnType<typeof setTimeout> | null = null;
function scheduleTreeRefresh(): void {
  if (treeRefreshTimer) clearTimeout(treeRefreshTimer);
  treeRefreshTimer = setTimeout(() => {
    treeRefreshTimer = null;
    treeRefresh.value += 1;
  }, 250);
}
const unsubscribeFilesTree = realtime.subscribe((event) => {
  if (event.topic !== 'files') return;
  const data = (event.data ?? {}) as { type?: string };
  if (data.type === 'files-changed' || data.type === 'file-ready') {
    scheduleTreeRefresh();
  }
});
watch(
  () => realtime.resyncSeq,
  () => {
    scheduleTreeRefresh();
  },
);

const root = ref<HTMLElement>();
const tabsRef = ref<HTMLElement>();
const { width } = useElementSize(root);
const { width: tabsWidth } = useElementSize(tabsRef);
const compact = computed(() => width.value > 0 && width.value < APP_COMPACT_WIDTH);
const treeOpen = ref(false);

const openingPath = ref<string | null>(null);
const tabMenuOpen = ref(false);
let openSeq = 0;

const activeTab = computed(() => tabs.value.find((tab) => tab.id === activeId.value) ?? null);

function activeTextFileTab(): FileTab | null {
  const tab = activeTab.value;
  return tab?.kind === 'file' && tab.isText ? tab : null;
}

/** CodeMirror 内部统一使用 \n，内容基线也按同样格式比较，避免 CRLF 文件改回原样后仍判为未保存 */
function normalizeEditorText(value: string): string {
  return value.replace(/\r\n?/g, '\n');
}

function cancelOpening(): void {
  openSeq += 1;
  openingPath.value = null;
}

/* ============================== 草稿保存 ============================== */

let draftTimer: ReturnType<typeof setTimeout> | null = null;
/** 同一时间只跑一个草稿保存循环，避免并发写把旧内容覆盖到新内容 */
let draftInFlight: Promise<boolean> | null = null;
/** 内容回到已保存值后的草稿清理队列：等旧草稿结束后再删，避免晚到的请求把草稿写回来 */
let draftCleanup: Promise<void> | null = null;
/** 当前在途普通草稿请求的取消器：页面隐藏/关闭时让位给 keepalive 最新快照 */
let draftAbort: AbortController | null = null;
/** 每次编辑 +1，保存返回时用于判断期间有没有新输入 */
let editVersion = 0;
/** 每个文件标签订阅最后一次编辑时的 editVersion：切走标签后仍能判断在途保存之后是否有新编辑 */
const tabEditVersions = new Map<string, number>();

function cancelDraftTimer(): void {
  if (draftTimer) {
    clearTimeout(draftTimer);
    draftTimer = null;
  }
}

/** 编辑内容 800ms 后自动保存草稿，只写草稿不写原文件 */
function scheduleDraft(): void {
  cancelDraftTimer();
  draftTimer = setTimeout(() => {
    draftTimer = null;
    // 手动保存期间不并发写草稿（避免旧草稿覆盖刚保存的内容），保存结束后会按 dirty 补写
    if (activeTextFileTab()?.saving) return;
    void saveDraftOnly();
  }, 800);
}

/** 草稿循环：同一时间只发一个请求；期间继续输入则接着把最新内容写上去 */
async function runDraftSave(): Promise<boolean> {
  let ok = true;
  try {
    for (;;) {
      const tab = activeTextFileTab();
      if (!tab || !tab.dirty) break;
      const tabId = tab.id;
      const path = tab.path;
      const version = editVersion;
      tab.draftSaving = true;
      const controller = new AbortController();
      draftAbort = controller;
      let saved = false;
      let fatal = false;
      try {
        const result = await filesApi.saveDraft(path, tab.content, { signal: controller.signal });
        saved = true;
        const current = tabs.value.find((item) => item.id === tabId);
        if (current?.kind === 'file' && current.path === path && editVersion === version) {
          current.draftSavedAt = result.savedAt;
        }
      } catch (error) {
        if (controller.signal.aborted) {
          // 页面关闭/切后台时被 keepalive 请求接管，不再重试
          ok = false;
          break;
        }
        // 超过大小/配额等确定性失败直接提示，避免静默无限重试；网络错误稍后重试
        if (
          error instanceof ApiError &&
          error.status >= 400 &&
          error.status < 500 &&
          error.status !== 408 &&
          error.status !== 429
        ) {
          fatal = true;
          message.error(error.message || '草稿保存失败');
        }
      } finally {
        if (draftAbort === controller) draftAbort = null;
        tab.draftSaving = false;
      }
      if (fatal) {
        ok = false;
        break;
      }
      const latest = tabs.value.find((item) => item.id === tabId);
      if (latest?.kind !== 'file' || latest.path !== path) {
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
    const tab = activeTextFileTab();
    if (tab) tab.draftSaving = false;
    draftInFlight = null;
  }
}

/** 自动/离开前刷草稿都走同一个串行入口，返回是否写入成功 */
async function saveDraftOnly(): Promise<boolean> {
  cancelDraftTimer();
  if (draftCleanup) await draftCleanup.catch(() => undefined);
  if (!draftInFlight) draftInFlight = Promise.resolve().then(runDraftSave);
  return draftInFlight;
}

/** 内容改回已保存值后清掉草稿，和后续自动草稿保存按顺序执行 */
function removeDraftWhenClean(tabId: string, path: string): void {
  const previous = draftCleanup ?? Promise.resolve();
  const cleanup = previous
    .catch(() => undefined)
    .then(async () => {
      if (draftInFlight) await draftInFlight.catch(() => false);
      const current = tabs.value.find((item) => item.id === tabId);
      if (current?.kind === 'file' && current.path === path && current.dirty) return;
      await filesApi.removeDraft(path).catch(() => undefined);
    });
  draftCleanup = cleanup;
  void cleanup.finally(() => {
    if (draftCleanup === cleanup) draftCleanup = null;
  });
}

/** 切换标签/文件前确保当前草稿已落盘；失败时提示并阻止继续切换 */
async function flushDraft(): Promise<boolean> {
  cancelDraftTimer();
  if (!activeTextFileTab()?.dirty) {
    if (draftInFlight) await draftInFlight;
    if (draftCleanup) await draftCleanup.catch(() => undefined);
    return true;
  }
  const ok = await saveDraftOnly();
  if (!ok && activeTextFileTab()?.dirty) message.error('草稿保存失败，请检查网络后重试');
  return ok;
}

/** 页面关闭/切后台兜底：keepalive 请求不会随页面卸载被取消 */
function sendDraftKeepalive(targets?: FileTab[]): void {
  if (draftAbort) {
    draftAbort.abort();
    draftAbort = null;
  }
  const list =
    targets ??
    tabs.value.filter((tab): tab is FileTab => tab.kind === 'file' && tab.isText && tab.dirty);
  for (const tab of list) {
    if (!tab.isText || !tab.dirty) continue;
    void filesApi.saveDraft(tab.path, tab.content, { keepalive: true }).catch(() => undefined);
  }
}

/** 后台检查该文件是否有上次遗留的草稿，不点亮窗口进度条 */
async function checkFileDraft(tab: FileTab): Promise<void> {
  const path = tab.path;
  const draft = await filesApi.draft(path).catch(() => null);
  if (!draft || activeTab.value !== tab || tab.path !== path) return;

  const draftContent = normalizeEditorText(draft.content);
  if (draftContent === tab.content && !tab.dirty) {
    void filesApi.removeDraft(path).catch(() => undefined);
    return;
  }

  dialog.warning({
    title: '发现未保存的草稿',
    content: `「${tab.title}」有一份 ${new Date(draft.updatedAt).toLocaleString('zh-CN')} 的草稿，是否恢复？`,
    positiveText: '恢复草稿',
    negativeText: '忽略',
    onPositiveClick: () => {
      if (activeTab.value !== tab || tab.path !== path) return;
      cancelDraftTimer();
      editVersion += 1;
      tabEditVersions.set(tab.id, editVersion);
      tab.content = draftContent;
      tab.dirty = tab.content !== tab.savedContent;
      tab.draftSavedAt = tab.dirty ? draft.updatedAt : null;
      if (!tab.dirty) removeDraftWhenClean(tab.id, tab.path);
      message.success('草稿已恢复，记得保存');
    },
    onNegativeClick: () => {
      void filesApi.removeDraft(path).catch(() => undefined);
    },
  });
}

/** 标签栏可用宽度换算出的可见标签数，超出部分进入“更多标签”菜单 */
const TAB_SLOT_WIDTH = 96;
const tabWindow = computed(() => {
  const all = tabs.value;
  const available = tabsWidth.value > 0 ? tabsWidth.value : Math.max(240, width.value - 180);
  const budget = Math.max(1, Math.min(8, Math.floor(available / TAB_SLOT_WIDTH)));
  if (all.length <= budget) {
    return { visible: all, hidden: [] as Tab[] };
  }

  const activeIndex = all.findIndex((tab) => tab.id === activeId.value);
  const index = activeIndex < 0 ? 0 : activeIndex;
  const maxStart = all.length - budget;
  const start = Math.max(0, Math.min(index - Math.floor(budget / 2), maxStart));
  const visible = all.slice(start, start + budget);
  const visibleIds = new Set(visible.map((tab) => tab.id));

  return {
    visible,
    hidden: all.filter((tab) => !visibleIds.has(tab.id)),
  };
});

const visibleTabs = computed(() => tabWindow.value.visible);
const hiddenTabs = computed(() => tabWindow.value.hidden);
const hiddenTabOptions = computed<DropdownOption[]>(() => {
  const options: DropdownOption[] = hiddenTabs.value.map((tab) => ({
    key: tab.id,
    label: tab.title,
  }));
  options.push(
    dividerOption('divider-close'),
    { key: '__close_left', label: '关闭左侧所有标签' },
    { key: '__close_right', label: '关闭右侧所有标签' },
    dangerOption('关闭所有标签页', '__close_all'),
  );
  return options;
});

function onOverflowSelect(key: string | number): void {
  const value = String(key);
  if (value === '__close_left') {
    closeLeft();
    return;
  }
  if (value === '__close_right') {
    closeRight();
    return;
  }
  if (value === '__close_all') {
    closeAllTabs();
    return;
  }
  void activate(value);
}

let tabSeq = 0;
/** 桌面里可能同时开着多个文件窗口，给标签 id 加实例前缀，避免窗口之间串用浏览位置 */
const tabNamespace = `files-${Math.random().toString(36).slice(2, 10)}`;

function nextTabId(): string {
  tabSeq += 1;
  return `${tabNamespace}:${tabSeq}`;
}

function dirTitle(path: string): string {
  return path === '/' ? '根目录' : (path.split('/').pop() ?? path);
}

function dirTab(id: string, path: string): DirTab {
  return {
    id,
    kind: 'dir',
    path,
    title: dirTitle(path),
    history: [path],
    historyIndex: 0,
  };
}

function replaceTab(id: string, tab: Tab): void {
  const index = tabs.value.findIndex((item) => item.id === id);
  if (index < 0) tabs.value.push(tab);
  else tabs.value.splice(index, 1, tab);
}

/** 有未保存修改时先确认，再做会离开当前文件的操作 */
function leaveGuard(action: () => void | Promise<void>): void {
  const tab = activeTab.value;
  if (tab?.kind === 'file' && tab.dirty) {
    dialog.warning({
      title: '有未保存的修改',
      content: `「${tab.title}」还有未保存的改动，继续操作会关闭该标签并保存草稿。`,
      positiveText: '继续',
      negativeText: '取消',
      onPositiveClick: async () => {
        if (!(await flushDraft())) return false;
        await action();
      },
    });
    return;
  }
  void action();
}

function parentOf(path: string): string {
  if (path === '/') return '/';
  const index = path.lastIndexOf('/');
  return index <= 0 ? '/' : path.slice(0, index);
}

const activeTreePath = computed(() => {
  const tab = activeTab.value;
  if (!tab) return null;
  if (tab.kind === 'dir') return tab.path;
  if (tab.kind === 'file') return parentOf(tab.path);
  return null;
});

function tabIcon(tab: Tab) {
  if (tab.kind === 'dir') return IconFolder;
  if (tab.kind === 'trash') return TrashIcon;
  return fileIcon(tab.title, 'file', tab.ext);
}

async function activate(id: string): Promise<void> {
  if (activeId.value === id) return;
  if (!(await flushDraft())) {
    tabMenuOpen.value = false;
    return;
  }
  activeId.value = id;
  tabMenuOpen.value = false;
}

function recordHistory(path: string): void {
  // 写库成功后再通知侧栏刷新：否则「最近」页签的 GET 会和这里的 POST 抢跑，
  // 读到写入前的列表，表现为访问记录总是慢一步。
  void filesApi
    .recordHistory(path)
    .then(() => {
      historyToken.value += 1;
    })
    .catch(() => undefined);
}

async function openDir(path: string, options: { newTab?: boolean } = {}): Promise<void> {
  if (options.newTab) {
    // 新标签不会关闭当前文件，无需确认；切走前先把当前文件的草稿落盘
    cancelOpening();
    if (!(await flushDraft())) return;
    const id = nextTabId();
    tabs.value.push(dirTab(id, path));
    activeId.value = id;
    recordHistory(path);
    if (compact.value) treeOpen.value = false;
    return;
  }
  leaveGuard(() => {
    cancelOpening();
    const tab = activeTab.value;
    if (!tab) {
      const id = nextTabId();
      tabs.value.push(dirTab(id, path));
      activeId.value = id;
    } else if (tab.kind === 'dir') {
      if (tab.path === path) return;
      const history = [...tab.history.slice(0, tab.historyIndex + 1), path];
      replaceTab(tab.id, {
        ...tab,
        path,
        title: dirTitle(path),
        history,
        historyIndex: history.length - 1,
      });
    } else {
      dropTabSearchSession(tab.id);
      replaceTab(tab.id, dirTab(tab.id, path));
    }
    recordHistory(path);
    if (compact.value) treeOpen.value = false;
  });
}

const canGoBack = computed(() => {
  const tab = activeTab.value;
  return tab?.kind === 'dir' && tab.historyIndex > 0;
});

const canGoForward = computed(() => {
  const tab = activeTab.value;
  return tab?.kind === 'dir' && tab.historyIndex < tab.history.length - 1;
});

function moveHistory(delta: number): void {
  const tab = activeTab.value;
  if (tab?.kind !== 'dir') return;
  cancelOpening();
  const next = tab.historyIndex + delta;
  const path = tab.history[next];
  if (!path) return;
  replaceTab(tab.id, {
    ...tab,
    path,
    title: dirTitle(path),
    historyIndex: next,
  });
  scrollRestoreToken.value += 1;
  recordHistory(path);
}

function goBack(): void {
  moveHistory(-1);
}

function goForward(): void {
  moveHistory(1);
}

function goUp(): void {
  const tab = activeTab.value;
  if (tab?.kind === 'dir') openDir(parentOf(tab.path));
}

function openVideoWindow(entry: FileEntry): void {
  windows.open('video', {
    title: entry.name,
    key: entry.path,
    singleton: true,
    props: {
      src: filesApi.rawUrl(entry.path),
      downloadUrl: filesApi.downloadUrl(entry.path),
      title: entry.name,
    },
  });
}

async function openFile(entry: FileEntry): Promise<void> {
  if (isPlayableVideo(entry.name)) {
    openVideoWindow(entry);
    return;
  }
  const current = activeTab.value;
  if (current?.kind === 'file' && current.dirty) {
    dialog.warning({
      title: '有未保存的修改',
      content: `「${current.title}」还有未保存的改动，打开新文件会关闭该标签并保存草稿。`,
      positiveText: '继续',
      negativeText: '取消',
      onPositiveClick: () => doOpenFile(entry),
    });
    return;
  }
  await doOpenFile(entry);
}

async function doOpenFile(entry: FileEntry): Promise<void> {
  if (openingPath.value === entry.path) return;
  const seq = ++openSeq;
  openingPath.value = entry.isText ? entry.path : null;
  if (!(await flushDraft())) {
    if (seq === openSeq) openingPath.value = null;
    return;
  }
  if (seq !== openSeq) return;

  const current = activeTab.value;
  const id = current?.id ?? nextTabId();
  const sourceTab =
    current?.kind === 'dir' ? current : current?.kind === 'file' ? current.returnTab : undefined;
  const returnTab = sourceTab ? { ...sourceTab, history: [...sourceTab.history] } : undefined;

  const base: Omit<FileTab, 'content' | 'isText' | 'savedContent' | 'mtime' | 'size'> = {
    id,
    kind: 'file',
    path: entry.path,
    title: entry.name,
    ext: entry.ext,
    mime: entry.mime,
    dirty: false,
    saving: false,
    draftSaving: false,
    draftSavedAt: null,
    returnTab,
  };

  if (!entry.isText) {
    replaceTab(id, {
      ...base,
      isText: false,
      content: '',
      savedContent: '',
      mtime: entry.mtime,
      size: entry.size,
    });
    activeId.value = id;
    recordHistory(entry.path);
    if (compact.value) treeOpen.value = false;
    return;
  }

  try {
    const text = await filesApi.readText(entry.path);
    if (seq !== openSeq) return;
    const initialContent = normalizeEditorText(text.content);
    replaceTab(id, {
      ...base,
      isText: true,
      content: initialContent,
      savedContent: initialContent,
      mtime: text.mtime,
      size: text.size,
    });
    activeId.value = id;
    recordHistory(entry.path);
    if (compact.value) treeOpen.value = false;
    const opened = activeTab.value;
    if (opened?.kind === 'file' && opened.isText) void checkFileDraft(opened);
  } catch (error) {
    if (seq !== openSeq) return;
    message.error((error as Error).message);
  } finally {
    if (seq === openSeq) openingPath.value = null;
  }
}

async function openTreeFile(path: string): Promise<void> {
  if (openingPath.value === path) return;
  const seq = ++openSeq;
  openingPath.value = path;
  try {
    const entry = await filesApi.stat(path);
    if (seq !== openSeq) return;
    openingPath.value = null;
    await openFile(entry);
  } catch (error) {
    if (seq !== openSeq) return;
    message.error((error as Error).message);
  } finally {
    if (seq === openSeq) openingPath.value = null;
  }
}

async function openTrash(): Promise<void> {
  // 回收站固定在新标签页打开，不替换当前目录或文件标签
  cancelOpening();
  if (!(await flushDraft())) return;
  const id = nextTabId();
  tabs.value.push({ id, kind: 'trash', path: '', title: '回收站' });
  activeId.value = id;
  if (compact.value) treeOpen.value = false;
}

function openConfig(): void {
  if (auth.user?.role !== 'superadmin') {
    message.warning('只有超级管理员可以管理系统配置目录');
    return;
  }
  void openDir('/.haven', { newTab: true });
}

function removeTab(id: string): void {
  const index = tabs.value.findIndex((tab) => tab.id === id);
  if (index < 0) return;

  const tab = tabs.value[index];
  if (tab?.kind === 'file' && tab.returnTab) {
    replaceTab(id, { ...tab.returnTab, id });
    activeId.value = id;
    return;
  }

  dropTabSearchSession(id);
  tabs.value.splice(index, 1);
  if (activeId.value !== id) return;
  cancelDraftTimer();

  const next = tabs.value[index] ?? tabs.value[index - 1] ?? null;
  activeId.value = next?.id ?? null;
}

async function closeTab(id: string): Promise<void> {
  const tab = tabs.value.find((item) => item.id === id);
  if (!tab) return;

  if (tab.kind === 'file' && tab.dirty) {
    dialog.warning({
      title: '关闭未保存的文件？',
      content: `「${tab.title}」还有未保存的改动，关闭后可从草稿恢复。`,
      positiveText: '关闭',
      negativeText: '取消',
      onPositiveClick: async () => {
        if (tab.kind !== 'file' || !tab.isText) {
          removeTab(id);
          return;
        }
        if (tab.id === activeId.value) {
          if (!(await flushDraft())) return;
        } else {
          await filesApi.saveDraft(tab.path, tab.content).catch(() => undefined);
        }
        removeTab(id);
      },
    });
    return;
  }

  removeTab(id);
}

/** 文件编辑器关闭前先确保草稿落盘，再恢复来源目录标签 */
async function closeFileTab(): Promise<void> {
  const tab = activeTab.value;
  if (!tab || tab.kind !== 'file') return;
  if (tab.isText && tab.dirty && !(await flushDraft())) return;
  removeTab(tab.id);
}

function batchClose(predicate: (tab: Tab, index: number) => boolean, label: string): void {
  const activeIndex = tabs.value.findIndex((tab) => tab.id === activeId.value);
  const targets = tabs.value.filter((tab, index) => predicate(tab, index));
  if (targets.length === 0) return;

  const apply = () => {
    const targetIds = new Set(targets.map((tab) => tab.id));
    if (targetIds.has(activeId.value ?? '')) {
      cancelDraftTimer();
      if (draftAbort) {
        draftAbort.abort();
        draftAbort = null;
      }
    }
    for (const tab of targets) {
      dropTabSearchSession(tab.id);
      if (tab.kind === 'file' && tab.isText && tab.dirty) {
        void filesApi.saveDraft(tab.path, tab.content, { keepalive: true }).catch(() => undefined);
      }
    }
    tabs.value = tabs.value.filter((tab) => !targetIds.has(tab.id));
    if (!tabs.value.some((tab) => tab.id === activeId.value)) {
      const nextIndex = Math.min(activeIndex, tabs.value.length - 1);
      activeId.value = tabs.value[Math.max(0, nextIndex)]?.id ?? null;
    }
    tabMenuOpen.value = false;
  };

  if (targets.some((tab) => tab.kind === 'file' && tab.dirty)) {
    dialog.warning({
      title: label,
      content: '选中的标签里有未保存的修改，关闭后只能从草稿恢复。',
      positiveText: '仍然关闭',
      negativeText: '取消',
      onPositiveClick: apply,
    });
    return;
  }

  apply();
}

function closeOthers(): void {
  batchClose((tab) => tab.id !== activeId.value, '关闭其他标签');
}

function closeLeft(): void {
  const index = tabs.value.findIndex((tab) => tab.id === activeId.value);
  batchClose((_tab, tabIndex) => tabIndex < index, '关闭左侧标签');
}

function closeRight(): void {
  const index = tabs.value.findIndex((tab) => tab.id === activeId.value);
  batchClose((_tab, tabIndex) => tabIndex > index, '关闭右侧标签');
}

function closeAllTabs(): void {
  batchClose(() => true, '关闭全部标签');
}

function closeTabsUnder(paths: string[], saveDirtyDrafts = false): void {
  const affected = (path: string): boolean =>
    paths.some((target) => path === target || path.startsWith(`${target}/`));

  const removedIds = new Set<string>();
  for (const tab of tabs.value) {
    if (tab.kind === 'trash' || !affected(tab.path)) continue;
    if (saveDirtyDrafts && tab.kind === 'file' && tab.isText && tab.dirty) {
      void filesApi.saveDraft(tab.path, tab.content, { keepalive: true }).catch(() => undefined);
    }
    removedIds.add(tab.id);
    dropTabSearchSession(tab.id);
  }
  tabs.value = tabs.value.filter((tab) => !removedIds.has(tab.id));
  if (!tabs.value.some((tab) => tab.id === activeId.value)) {
    cancelDraftTimer();
    if (draftAbort) {
      draftAbort.abort();
      draftAbort = null;
    }
    activeId.value = tabs.value[tabs.value.length - 1]?.id ?? null;
  }
}

function onTrashed(paths: string[]): void {
  closeTabsUnder(paths);
  treeRefresh.value += 1;
}

function fileNameOf(path: string): string {
  return path === '/' ? '根目录' : (path.split('/').pop() ?? path);
}

function askMoveConfirmation(paths: string[], targetName: string): Promise<boolean> {
  return new Promise((resolve) => {
    let settled = false;
    const done = (value: boolean): void => {
      if (settled) return;
      settled = true;
      resolve(value);
    };
    dialog.warning({
      title: '移动项目',
      content:
        paths.length === 1
          ? `将「${fileNameOf(paths[0] ?? '')}」移动到「${targetName}」？`
          : `将选中的 ${paths.length} 个项目移动到「${targetName}」？`,
      positiveText: '移动',
      negativeText: '取消',
      onPositiveClick: () => done(true),
      onNegativeClick: () => done(false),
      onClose: () => done(false),
      onMaskClick: () => done(false),
    });
  });
}

let movePlanning = false;

/** 列表和侧栏的拖放都走这里：确认、重名处理、提交任务统一管理 */
async function onMoveTo(request: FileMoveRequest): Promise<void> {
  if (movePlanning) return;
  const targetPath = normalizeFilePath(request.targetPath);
  if (!targetPath) return;
  const paths = normalizeMovePaths(request.paths, targetPath);
  if (paths.length === 0) return;

  const affected = (path: string): boolean =>
    paths.some((target) => path === target || path.startsWith(`${target}/`));
  const dirtyTab = tabs.value.find(
    (tab) => tab.kind === 'file' && tab.isText && tab.dirty && affected(tab.path),
  );
  if (dirtyTab?.kind === 'file') {
    dialog.warning({
      title: '有未保存的修改',
      content: `「${dirtyTab.title}」还有未保存的修改，请先保存后再移动，避免改动丢失。`,
      positiveText: '知道了',
    });
    return;
  }

  movePlanning = true;
  try {
    const targetName =
      targetPath === '/' ? '根目录' : request.targetName || fileNameOf(targetPath);
    if (!(await askMoveConfirmation(paths, targetName))) return;

    const names = [...new Set(paths.map((path) => baseNameOfPath(path)))];
    let existing: Set<string>;
    try {
      existing = new Set(await filesApi.exists(targetPath, names));
    } catch (error) {
      message.error(`检查同名项失败：${(error as Error).message}`);
      return;
    }
    const conflicts = names.filter((name) => existing.has(name));
    const dangerousNames = conflicts.filter((name) => {
      const target = joinFilePath(targetPath, name);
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

    const { task } = await filesApi.move(paths, targetPath, conflict);
    rememberPendingMove(task.id, paths, targetPath);
    tasks.receive(task);
    // 任务期间先关闭旧路径的标签页，避免编辑器继续向即将失效的位置写入
    closeTabsUnder(paths);
    message.success('已开始移动');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    movePlanning = false;
  }
}

const TERMINAL_MOVE_STATUSES = new Set(['done', 'error', 'cancelled', 'interrupted']);
const handledMoveTasks = new Set<string>();

function markMoveTaskHandled(taskId: string): void {
  handledMoveTasks.add(taskId);
  while (handledMoveTasks.size > 200) {
    const oldest = handledMoveTasks.values().next().value;
    if (oldest === undefined) break;
    handledMoveTasks.delete(oldest);
  }
}

// 移动完成后关闭仍指向旧路径的标签页，避免任务期间继续向旧路径写草稿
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
      closeTabsUnder(move.paths, true);
    }
  },
);

function onEditorUpdate(rawContent: string): void {
  const tab = activeTextFileTab();
  const content = normalizeEditorText(rawContent);
  if (!tab || tab.content === content) return;

  tab.content = content;
  editVersion += 1;
  tabEditVersions.set(tab.id, editVersion);

  const modified = content !== tab.savedContent;
  tab.dirty = modified;
  if (modified) {
    tab.draftSavedAt = null;
    scheduleDraft();
    return;
  }

  // 内容改回了磁盘上的已保存值：取消待发草稿并清掉服务器草稿，避免下次打开误提示
  cancelDraftTimer();
  tab.draftSavedAt = null;
  removeDraftWhenClean(tab.id, tab.path);
}

async function saveActive(): Promise<void> {
  const tab = activeTextFileTab();
  if (!tab || !tab.dirty || tab.saving) return;

  const tabId = tab.id;
  const path = tab.path;
  cancelDraftTimer();
  tab.saving = true;
  try {
    // 等在途草稿结束，避免保存成功后旧草稿请求又把草稿写回来
    if (draftInFlight) await draftInFlight;
    if (draftCleanup) await draftCleanup.catch(() => undefined);
    const current = tabs.value.find((item) => item.id === tabId);
    if (current?.kind !== 'file' || current.path !== path) return;
    if (!current.dirty) return;
    const version = tabEditVersions.get(tabId) ?? editVersion;
    const writtenContent = current.content;
    const result = await filesApi.writeText(path, writtenContent);
    const editedSinceSave = (tabEditVersions.get(tabId) ?? version) !== version;
    const latest = tabs.value.find((item) => item.id === tabId);
    if (latest?.kind === 'file' && latest.path === path) {
      latest.mtime = result.mtime;
      latest.size = result.size;
      latest.savedContent = writtenContent;
      const modified = latest.content !== writtenContent;
      latest.dirty = modified;
      latest.draftSavedAt = null;
      if (!modified) {
        cancelDraftTimer();
        await filesApi.removeDraft(path).catch(() => undefined);
      } else {
        // 保存期间继续编辑：保留 dirty 和最新内容，稍后保存最新修改
        scheduleDraft();
      }
    } else if (!editedSinceSave) {
      await filesApi.removeDraft(path).catch(() => undefined);
    }
  } catch (error) {
    message.error((error as Error).message);
    if (tabs.value.some((item) => item.id === tabId && item.kind === 'file' && item.dirty)) {
      scheduleDraft();
    }
  } finally {
    const latest = tabs.value.find((item) => item.id === tabId);
    if (latest?.kind === 'file') latest.saving = false;
  }
}

useEventListener(window, 'keydown', (event: KeyboardEvent) => {
  if (!(event.ctrlKey || event.metaKey) || event.key.toLowerCase() !== 's') return;
  event.preventDefault();
  void saveActive();
});

// 页面关闭/切后台兜底：keepalive 写草稿，不会随页面卸载被取消
useEventListener(window, 'pagehide', () => sendDraftKeepalive());
useEventListener(document, 'visibilitychange', () => {
  if (document.visibilityState === 'hidden') sendDraftKeepalive();
});

onMounted(() => {
  openDir('/');
});

onBeforeUnmount(() => {
  if (treeRefreshTimer) clearTimeout(treeRefreshTimer);
  unsubscribeFilesTree();
  cancelDraftTimer();
  sendDraftKeepalive();
  for (const tab of tabs.value) dropTabSearchSession(tab.id);
});
</script>

<template>
  <div ref="root" class="files-app" :class="{ compact }">
    <div v-if="treeOpen" class="backdrop" @click="treeOpen = false" />

    <aside class="sidebar h-sidebar" :class="{ open: treeOpen }">
      <DirectoryTree
        :active-path="activeTreePath"
        :refresh-token="treeRefresh"
        :favorites-token="favoritesToken"
        :history-token="historyToken"
        @open="openDir"
        @open-file="openTreeFile"
        @open-trash="openTrash"
        @open-config="openConfig"
        @favorites-changed="favoritesToken += 1"
        @history-changed="historyToken += 1"
        @move-to="onMoveTo"
      />
    </aside>

    <main class="main">
      <header class="tabbar">
        <NButton
          quaternary
          size="small"
          class="tab-tool only-compact h-icon-btn"
          title="目录树"
          aria-label="目录树"
          @click="treeOpen = !treeOpen"
        >
          <template #icon><IconPanelLeft /></template>
        </NButton>

        <div ref="tabsRef" class="tabs">
          <div
            v-for="tab in visibleTabs"
            :key="tab.id"
            class="tab"
            :class="{ active: tab.id === activeId }"
            :title="tab.path || tab.title"
            @click="activate(tab.id)"
          >
            <component :is="tabIcon(tab)" class="tab-icon" />
            <span class="tab-title">{{ tab.title }}</span>
            <span v-if="tab.kind === 'file' && tab.dirty" class="dirty-dot" />
            <button class="tab-close" title="关闭" @click.stop="closeTab(tab.id)">
              <IconX />
            </button>
          </div>

          <NButton
            quaternary
            size="small"
            class="tab-tool tab-add h-icon-btn"
            title="新建标签页"
            aria-label="新建标签页"
            @click="openDir(activeTab?.kind === 'dir' ? activeTab.path : '/', { newTab: true })"
          >
            <template #icon><IconPlus /></template>
          </NButton>
        </div>

        <NDropdown
          v-if="hiddenTabs.length > 0"
          trigger="click"
          size="small"
          :options="hiddenTabOptions"
          @select="onOverflowSelect"
        >
          <NButton
            quaternary
            size="small"
            class="tab-tool h-icon-btn"
            :title="`更多标签（${hiddenTabs.length}）`"
            aria-label="更多标签"
          >
            <template #icon><IconEllipsis /></template>
          </NButton>
        </NDropdown>
        <span v-else class="tab-overflow-slot" />

        <div class="tab-menu-wrap">
          <NButton
            quaternary
            size="small"
            class="tab-tool h-icon-btn"
            title="批量关闭标签"
            aria-label="批量关闭标签"
            :disabled="tabs.length === 0"
            @click.stop="tabMenuOpen = !tabMenuOpen"
          >
            <template #icon><IconChevronDown /></template>
          </NButton>
          <div v-if="tabMenuOpen" class="menu-mask" @click="tabMenuOpen = false" />
          <div v-if="tabMenuOpen" class="tab-menu" @click.stop>
            <button :disabled="tabs.length <= 1" @click="closeOthers">关闭其他</button>
            <button @click="closeLeft">关闭左侧</button>
            <button @click="closeRight">关闭右侧</button>
            <button class="danger" @click="closeAllTabs">全部关闭</button>
          </div>
        </div>
      </header>

      <div class="tab-body">
        <div v-if="openingPath" class="opening" role="status" aria-live="polite">
          <span class="opening-spin" aria-hidden="true" />
          正在打开…
        </div>

        <FileBrowser
          v-if="activeTab?.kind === 'dir'"
          :key="activeTab.id"
          :tab-id="activeTab.id"
          :path="activeTab.path"
          :clipboard="clipboard"
          :opening-path="openingPath ?? ''"
          :can-go-back="canGoBack"
          :can-go-forward="canGoForward"
          :scroll-restore-token="scrollRestoreToken"
          :favorites-token="favoritesToken"
          @open-dir="openDir"
          @open-file="openFile"
          @set-clipboard="clipboard = $event"
          @trashed="onTrashed"
          @move-to="onMoveTo"
          @refresh-tree="treeRefresh += 1"
          @favorite-changed="favoritesToken += 1"
          @back="goBack"
          @forward="goForward"
          @up="goUp"
        />

        <FileEditor
          v-else-if="activeTab?.kind === 'file' && activeTab.isText"
          :key="activeTab.id"
          :tab-id="activeTab.id"
          :path="activeTab.path"
          :title="activeTab.title"
          :content="activeTab.content"
          :ext="activeTab.ext"
          :dirty="activeTab.dirty"
          :saving="activeTab.saving"
          :draft-saving="activeTab.draftSaving"
          :draft-saved-at="activeTab.draftSavedAt"
          :warning="
            activeTab.path.startsWith('/.haven/')
              ? '这是系统配置目录，修改可能导致应用异常或数据损坏，请谨慎操作。'
              : ''
          "
          @update="onEditorUpdate"
          @save="saveActive"
          @close="closeFileTab"
        />

        <FilePreview
          v-else-if="activeTab?.kind === 'file'"
          :key="activeTab.id"
          :path="activeTab.path"
          :title="activeTab.title"
          :ext="activeTab.ext"
          :mime="activeTab.mime"
          @close="closeFileTab"
        />

        <TrashView v-else-if="activeTab?.kind === 'trash'" @refresh-tree="treeRefresh += 1" />

        <div v-else class="placeholder">
          <CatEmpty text="还没有打开任何文件" hint="从左侧目录打开文件，或新建一个标签页">
            <NButton
              class="new-tab-btn"
              size="small"
              type="primary"
              @click="openDir('/', { newTab: true })"
            >
              新建标签页
            </NButton>
          </CatEmpty>
        </div>
      </div>
    </main>

    <FileConflictDialog
      :show="conflictOpen"
      :names="conflictNames"
      :dangerous-names="conflictDangerousNames"
      @update:show="onConflictShow"
      @choose="chooseConflict"
    />
  </div>
</template>

<style scoped>
.files-app {
  position: relative;
  display: flex;
  height: 100%;
  min-height: 0;
  background: var(--h-surface);
}

.main {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
}

/* ------------------------------- 标签栏 ------------------------------- */
.tabbar {
  display: flex;
  flex-shrink: 0;
  gap: 0.375rem;
  align-items: center;
  height: 2.5rem;
  padding: 0 0.5rem;
  border-bottom: 1px solid var(--h-border);
  background: color-mix(in oklab, var(--h-surface) 92%, var(--h-text) 3%);
}

.tabs {
  display: flex;
  flex: 1;
  gap: 0.25rem;
  align-items: center;
  min-width: 0;
  overflow: hidden;
}

.tab-overflow-slot {
  flex: none;
  width: 1.75rem;
}

.tab {
  display: flex;
  flex: 0 1 auto;
  flex-shrink: 1;
  gap: 0.3125rem;
  align-items: center;
  min-width: 4.5rem;
  max-width: 12rem;
  height: 1.875rem;
  padding: 0 0.375rem 0 0.5rem;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid transparent;
  border-radius: 0.4375rem;
  transition: all 0.12s ease;
}

.tab:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.tab.active {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.tab-icon {
  flex-shrink: 0;
  font-size: 0.8125rem;
  color: var(--h-primary);
}

.tab-title {
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.dirty-dot {
  flex-shrink: 0;
  width: 0.375rem;
  height: 0.375rem;
  background: var(--h-warning);
  border-radius: 50%;
}

.tab-close {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.125rem;
  height: 1.125rem;
  padding: 0;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.25rem;
  opacity: 0;
}

.tab:hover .tab-close,
.tab.active .tab-close {
  opacity: 1;
}

.tab-close:hover {
  color: var(--h-danger);
  background: color-mix(in oklab, var(--h-danger) 14%, transparent);
}

.tab-tool {
  display: flex;
  flex-shrink: 0;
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

/* 新建标签按钮跟在最后一个标签后面，标签挤满时贴住标签条右端 */
.tab-add {
  position: sticky;
  right: 0;
  z-index: 1;
}

.tab-tool:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.tab-tool:disabled {
  cursor: not-allowed;
  opacity: 0.35;
}

.tab-menu-wrap {
  position: relative;
}

.menu-mask {
  position: fixed;
  inset: 0;
  z-index: 40;
}

.tab-menu {
  position: absolute;
  top: calc(100% + 0.25rem);
  right: 0;
  z-index: 50;
  display: flex;
  flex-direction: column;
  width: 8.5rem;
  padding: 0.25rem;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
  box-shadow: var(--h-shadow);
}

.tab-menu button {
  height: 1.75rem;
  padding: 0 0.5rem;
  font-size: 0.6875rem;
  color: var(--h-text);
  text-align: left;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.3125rem;
}

.tab-menu button:hover:not(:disabled) {
  background: var(--h-hover);
}

.tab-menu button.danger:hover {
  color: var(--h-danger);
  background: color-mix(in oklab, var(--h-danger) 12%, transparent);
}

.tab-menu button:disabled {
  cursor: not-allowed;
  opacity: 0.35;
}

.tab-body {
  position: relative;
  flex: 1;
  min-height: 0;
}

.opening {
  position: absolute;
  top: 0.5rem;
  right: 0.75rem;
  z-index: 65;
  display: flex;
  gap: 0.375rem;
  align-items: center;
  padding: 0.25rem 0.625rem;
  font-size: 0.6875rem;
  color: var(--h-text);
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.opening-spin {
  box-sizing: border-box;
  width: 0.75rem;
  height: 0.75rem;
  border: 1.5px solid color-mix(in oklab, var(--h-primary) 26%, transparent);
  border-top-color: var(--h-primary);
  border-radius: 50%;
  animation: opening-spin 0.7s linear infinite;
}

@keyframes opening-spin {
  to {
    transform: rotate(360deg);
  }
}

@media (prefers-reduced-motion: reduce) {
  .opening-spin {
    animation: none;
    opacity: 0.75;
  }
}

.placeholder {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  align-items: center;
  justify-content: center;
  height: 100%;
  font-size: 0.75rem;
  color: var(--h-text-dim);
}

.placeholder-icon {
  font-size: 2.5rem;
  color: var(--h-primary);
  opacity: 0.7;
}

.new-tab-btn {
  padding: 0.25rem 0.625rem;
  font-size: 0.6875rem;
  color: var(--h-on-primary);
  cursor: pointer;
  background: var(--h-primary);
  border: 0;
  border-radius: 0.375rem;
}

/* ------------------------------- 紧凑布局 ------------------------------- */
.only-compact {
  display: none;
}

.files-app.compact .only-compact {
  display: flex;
}

.files-app.compact .sidebar {
  position: absolute;
  top: 0;
  bottom: 0;
  left: 0;
  z-index: 20;
  width: var(--h-sidebar-compact-width);
  transform: translateX(-100%);
  transition: transform 0.2s ease;
}

.files-app.compact .sidebar.open {
  transform: none;
}

.files-app.compact .backdrop {
  position: absolute;
  inset: 0;
  z-index: 15;
  background: rgba(0, 0, 0, 0.45);
}
</style>
