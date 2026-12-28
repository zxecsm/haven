<script setup lang="ts">
import IconArrowLeft from '~icons/lucide/arrow-left';
import IconArrowRight from '~icons/lucide/arrow-right';
import IconArrowUp from '~icons/lucide/arrow-up';
import IconChevronRight from '~icons/lucide/chevron-right';
import IconClipboardPaste from '~icons/lucide/clipboard-paste';
import IconEllipsis from '~icons/lucide/ellipsis';
import IconEye from '~icons/lucide/eye';
import IconEyeOff from '~icons/lucide/eye-off';
import IconFilePlus from '~icons/lucide/file-plus';
import IconFolder from '~icons/lucide/folder';
import IconFolderPlus from '~icons/lucide/folder-plus';
import IconRefreshCw from '~icons/lucide/refresh-cw';
import IconSearch from '~icons/lucide/search';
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
import { useElementSize, useStorage } from '@vueuse/core';
import { isTouchPointer } from '@/composables/useTouchDrag';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { useDirtyForm } from '@/composables/useDirtyForm';
import { useFileConflict } from '@/composables/useFileConflict';
import { useVirtualScrollContainer } from '@/composables/useVirtualScrollContainer';
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue';

import { sshApi } from '@/api/ssh';
import type { UploadConflict } from '@/api/uploads';
import BackToTop from '@/components/BackToTop.vue';
import CatEmpty from '@/components/CatEmpty.vue';
import HighlightText from '@/components/HighlightText.vue';
import ListSkeleton from '@/components/ListSkeleton.vue';
import SearchInput from '@/components/SearchInput.vue';
import SelectionBar from '@/components/SelectionBar.vue';
import TopProgress from '@/components/TopProgress.vue';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';
import MarqueeText from '@/components/ui/MarqueeText.vue';
import PermissionEditor from '@/components/ui/PermissionEditor.vue';
import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import Select from '@/components/ui/Select.vue';
import { useSettingsStore } from '@/stores/settings';
import { useTaskStore } from '@/stores/tasks';
import type { SshRemoteItem, TaskView } from '@/types/api';
import { writeClipboardText } from '@/utils/clipboard';
import { dangerOption, dividerOption } from '@/utils/dropdown';
import { resolveLongPressSelectAction } from '@/utils/longPress';
import { BASE_FONT_SIZE } from '@/utils/rem';
import { formatFullTime, formatRelativeTime } from '@/utils/relativeTime';
import { useUploadStore } from '@/uploads/queue';
import FileConflictDialog from '../files/FileConflictDialog.vue';
import {
  baseNameOfPath,
  joinFilePath,
  normalizeCopyPaths,
  normalizeFilePath,
  normalizeMovePaths,
  normalizeSelectionPaths,
  targetContainsSource,
} from '../files/fileMove';
import { fileIcon } from '../files/icons';
import SshFileEditor from './SshFileEditor.vue';

const props = defineProps<{
  show: boolean;
  hostId: string;
  hostTitle: string;
}>();

const emit = defineEmits<{
  'update:show': [value: boolean];
}>();

const message = useMessage();
const dialog = useSafeDialog();
const settings = useSettingsStore();
const uploads = useUploadStore();
const tasks = useTaskStore();
const {
  conflictOpen,
  conflictNames,
  conflictDangerousNames,
  askConflict,
  chooseConflict,
  onConflictShow,
} = useFileConflict();

const sessionId = ref('');
const home = ref('/');
const path = ref('/');
const history = ref<string[]>([]);
const historyIndex = ref(-1);
const items = ref<SshRemoteItem[]>([]);
const loading = ref(false);
const error = ref('');
const busy = ref(false);
const openingPath = ref<string | null>(null);
const fileInput = ref<HTMLInputElement>();
const folderInput = ref<HTMLInputElement>();
let openSeq = 0;
let openRequestSeq = 0;

const sortKey = ref<'name' | 'size' | 'mtime'>('name');
const sortDir = ref<1 | -1>(1);

const query = ref('');
/** 搜索栏是否展开：默认收起，点工具栏的搜索按钮才显示 */
const searchOpen = ref(false);
const searchInputRef = ref<{ focus: () => void }>();
const showHidden = useStorage('haven:ssh:hidden', false);

const selected = ref<Set<string>>(new Set());
const selectionAnchor = ref<string | null>(null);
const clipboard = ref<{ mode: 'copy' | 'cut'; paths: string[] } | null>(null);

const filteredItems = computed(() => {
  const keyword = query.value.trim().toLowerCase();
  return items.value.filter((item) => {
    if (!showHidden.value && item.name.startsWith('.')) return false;
    if (!keyword) return true;
    return (
      item.name.toLowerCase().includes(keyword) || item.linkTarget?.toLowerCase().includes(keyword)
    );
  });
});

const sortedItems = computed(() => {
  const list = [...filteredItems.value];
  list.sort((a, b) => {
    if (a.type !== b.type) return (a.type === 'dir' ? -1 : 1) * sortDir.value;
    let result = 0;
    if (sortKey.value === 'name') result = a.name.localeCompare(b.name, 'zh-CN');
    else if (sortKey.value === 'size') result = a.size - b.size;
    else result = a.mtime - b.mtime;
    if (result === 0 && sortKey.value !== 'name') {
      result = a.name.localeCompare(b.name, 'zh-CN');
    }
    return result * sortDir.value;
  });
  return list;
});

const totalCount = computed(() => filteredItems.value.length);
/** 虚拟列表行高：与原来的 2.25rem 行高一致，按界面缩放取整 */
const listRowSize = computed(() => Math.round(2.25 * BASE_FONT_SIZE * settings.scale));
const allSelected = computed(
  () =>
    sortedItems.value.length > 0 &&
    sortedItems.value.every((item) => selected.value.has(item.name)),
);

const selectedItems = computed(() => items.value.filter((item) => selected.value.has(item.name)));

watch([query, sortKey, sortDir, showHidden], () => {
  selected.value = new Set();
  selectionAnchor.value = null;
  scrollToTop();
});

watch(path, () => {
  if (query.value) query.value = '';
  searchOpen.value = false;
});

const breadcrumbs = computed(() => {
  const parts = path.value.split('/').filter(Boolean);
  const list = [{ name: '根目录', path: '/' }];
  let current = '';
  for (const part of parts) {
    current += `/${part}`;
    list.push({ name: part, path: current });
  }
  return list;
});

const HIDDEN_CRUMB = '__hidden_crumb__';
const crumbsRef = ref<HTMLElement>();
const listRef = ref<InstanceType<typeof NVirtualList> | null>(null);
const listContainer = useVirtualScrollContainer(listRef);

/** 目录滚动位置记忆：前进/后退以及关闭编辑器后按路径还原 */
const scrollMemory = new Map<string, number>();
const MAX_SCROLL_MEMORY = 200;

function rememberScroll(target: string, top: number): void {
  if (!target) return;
  if (!scrollMemory.has(target) && scrollMemory.size >= MAX_SCROLL_MEMORY) {
    const oldest = scrollMemory.keys().next().value;
    if (oldest !== undefined) scrollMemory.delete(oldest);
  }
  scrollMemory.set(target, Math.max(0, top));
}

function recallScroll(target: string): number | undefined {
  return scrollMemory.get(target);
}

function scrollToTop(): void {
  const el = listContainer.value;
  if (el) el.scrollTop = 0;
  else listRef.value?.scrollTo({ top: 0, debounce: false });
}

function currentScrollTop(): number {
  return listContainer.value?.scrollTop ?? 0;
}

function restoreScroll(top: number): void {
  const el = listContainer.value;
  if (!el) return;
  const max = Math.max(0, el.scrollHeight - el.clientHeight);
  el.scrollTop = Math.min(Math.max(0, top), max);
}
const { width: crumbsWidth } = useElementSize(crumbsRef);
const crumbBudget = computed(() => {
  const width = crumbsWidth.value;
  if (width < 240) return 2;
  if (width < 380) return 3;
  if (width < 560) return 4;
  return 6;
});
const visibleCrumbs = computed(() => {
  const all = breadcrumbs.value;
  const budget = Math.max(2, Math.min(all.length, crumbBudget.value));
  if (all.length <= budget) return all;
  return [all[0]!, { name: '…', path: HIDDEN_CRUMB }, ...all.slice(-(budget - 1))];
});
const hiddenCrumbs = computed(() => {
  const visible = new Set(visibleCrumbs.value.map((crumb) => crumb.path));
  return breadcrumbs.value.filter((crumb) => !visible.has(crumb.path));
});
const hiddenCrumbOptions = computed(() =>
  hiddenCrumbs.value.map((crumb) => ({
    key: crumb.path,
    label: crumb.name,
  })),
);

function parentOf(target: string): string {
  if (target === '/') return '/';
  const index = target.lastIndexOf('/');
  return index <= 0 ? '/' : target.slice(0, index);
}

function joinPath(base: string, name: string): string {
  return joinFilePath(base, name) || `${base.replace(/\/+$/, '')}/${name}`;
}

function baseName(target: string): string {
  return baseNameOfPath(target) || '/';
}

function cancelOpening(): void {
  openSeq += 1;
  openingPath.value = null;
}

function isOpening(item: SshRemoteItem): boolean {
  return openingPath.value === joinPath(path.value, item.name);
}

function formatSize(size: number): string {
  if (size < 1024) return `${size} B`;
  if (size < 1024 * 1024) return `${(size / 1024).toFixed(1)} KB`;
  if (size < 1024 * 1024 * 1024) return `${(size / 1024 / 1024).toFixed(1)} MB`;
  return `${(size / 1024 / 1024 / 1024).toFixed(2)} GB`;
}

const relativeTime = (ms: number): string => formatRelativeTime(ms);

function iconFor(item: SshRemoteItem) {
  const ext = item.name.includes('.') ? (item.name.split('.').pop()?.toLowerCase() ?? '') : '';
  return fileIcon(item.name, item.type, ext);
}

function linkTypeLabel(item: SshRemoteItem): string {
  if (item.linkBroken) return '失效';
  if (item.linkTargetType === 'dir') return '文件夹';
  if (item.linkTargetType === 'file') return '文件';
  return '未知';
}

function rowTitle(item: SshRemoteItem): string {
  if (item.fileType === 'symlink') {
    return `${item.name} → ${item.linkTarget ?? '未知'}`;
  }
  return item.name;
}

function openEntry(item: SshRemoteItem): void {
  if (item.fileType === 'symlink' && (item.linkBroken || item.linkTargetType === 'unknown')) {
    message.warning('该符号链接已失效或无法访问');
    return;
  }
  if (item.type === 'dir') {
    navigate(joinPath(path.value, item.name));
    return;
  }
  void openFile(item);
}

function navigate(target: string): void {
  if (target === path.value) return;
  void load(target, { pushHistory: true });
}

let loadSeq = 0;

async function load(
  target = path.value,
  options: { keepOpening?: boolean; pushHistory?: boolean; historyIndex?: number } = {},
): Promise<void> {
  if (!options.keepOpening) cancelOpening();
  if (!sessionId.value) return;
  const fromPath = path.value;
  const leaving = target !== fromPath || options.historyIndex !== undefined;
  const savedTop = currentScrollTop();
  if (fromPath && leaving) rememberScroll(fromPath, savedTop);
  const seq = ++loadSeq;
  loading.value = true;
  error.value = '';
  let restoreTop: number | null = null;
  try {
    const result = await sshApi.sftpList(sessionId.value, target);
    if (seq !== loadSeq) return;
    let nextScroll = savedTop;
    if (options.historyIndex !== undefined) {
      nextScroll = recallScroll(result.path) ?? recallScroll(target) ?? 0;
    } else if (leaving) {
      nextScroll = 0;
    }
    path.value = result.path;
    items.value = result.items;
    selected.value = new Set();
    selectionAnchor.value = null;
    restoreTop = nextScroll;
    if (options.pushHistory) {
      const base = history.value.slice(0, historyIndex.value + 1);
      if (base[base.length - 1] === result.path) {
        historyIndex.value = base.length - 1;
      } else {
        history.value = [...base, result.path];
        historyIndex.value = history.value.length - 1;
      }
    } else if (options.historyIndex !== undefined) {
      historyIndex.value = options.historyIndex;
      history.value[options.historyIndex] = result.path;
    } else if (historyIndex.value >= 0) {
      history.value[historyIndex.value] = result.path;
    }
  } catch (err) {
    if (seq !== loadSeq) return;
    error.value = (err as Error).message;
  } finally {
    if (seq === loadSeq) {
      loading.value = false;
      if (restoreTop !== null) {
        const top = restoreTop;
        await nextTick();
        if (seq === loadSeq) restoreScroll(top);
      }
    }
  }
}

const canGoBack = computed(() => historyIndex.value > 0);
const canGoForward = computed(() => historyIndex.value < history.value.length - 1);

function moveHistory(delta: number): void {
  const next = historyIndex.value + delta;
  const target = history.value[next];
  if (!target) return;
  cancelOpening();
  void load(target, { historyIndex: next });
}

function goBack(): void {
  moveHistory(-1);
}

function goForward(): void {
  moveHistory(1);
}

function goUp(): void {
  navigate(parentOf(path.value));
}

/* ------------------------------- 任务跟踪 ------------------------------- */

interface TaskMutation {
  cutClear?: boolean;
}

const ownTaskIds = ref<string[]>([]);
const handledTaskIds = new Set<string>();
const pendingTaskMutations = new Map<string, TaskMutation>();
const FINISHED_TASK_STATUSES = new Set(['done', 'error', 'cancelled', 'interrupted']);
let taskReloadTimer: ReturnType<typeof setTimeout> | null = null;

const ownTasks = computed(() => tasks.items.filter((task) => ownTaskIds.value.includes(task.id)));
const activeOwnTasks = computed(() =>
  ownTasks.value.filter((task) => task.status === 'queued' || task.status === 'running'),
);

function scheduleReloadAfterTask(): void {
  if (taskReloadTimer) clearTimeout(taskReloadTimer);
  taskReloadTimer = setTimeout(() => {
    taskReloadTimer = null;
    if (sessionId.value && props.show) void load(path.value, { keepOpening: true });
  }, 150);
}

function trackTask(task: TaskView, mutation?: TaskMutation): void {
  if (!ownTaskIds.value.includes(task.id)) {
    ownTaskIds.value = [...ownTaskIds.value, task.id];
  }
  if (mutation) pendingTaskMutations.set(task.id, mutation);
  tasks.receive(task);
  // 任务可能在后端立即完成，完成推送先于接口响应到达；此时 store 会保留已完成状态，
  // 不会再触发 watch，需要在登记任务后主动补处理一次。
  const current = tasks.items.find((item) => item.id === task.id) ?? task;
  if (FINISHED_TASK_STATUSES.has(current.status)) handleFinishedTask(current);
}

function handleFinishedTask(task: TaskView): void {
  if (!ownTaskIds.value.includes(task.id) || handledTaskIds.has(task.id)) return;
  if (!FINISHED_TASK_STATUSES.has(task.status)) return;
  handledTaskIds.add(task.id);
  const mutation = pendingTaskMutations.get(task.id);
  pendingTaskMutations.delete(task.id);
  if (task.status === 'done') {
    if (task.type === 'copy') message.success('复制完成');
    else if (task.type === 'move') message.success('移动完成');
    else if (task.type === 'delete') message.success('删除完成');
    else if (task.type === 'mode') message.success('权限已更新');
    else if (task.type === 'chown') message.success('所属已更新');
    else if (task.type === 'zip') message.success('压缩完成');
    else if (task.type === 'unzip') message.success('解压完成');
    if (mutation?.cutClear && clipboard.value?.mode === 'cut') clipboard.value = null;
  } else if (task.status === 'error') {
    message.error(task.error || '任务失败');
  } else if (task.status === 'cancelled') {
    message.info('任务已取消');
  }
  scheduleReloadAfterTask();
}

watch(
  () => tasks.items.map((task) => `${task.id}:${task.status}`).join('|'),
  () => {
    for (const task of tasks.items) {
      handleFinishedTask(task);
    }
  },
  { immediate: true },
);

function resetTaskTracking(): void {
  ownTaskIds.value = [];
  handledTaskIds.clear();
  pendingTaskMutations.clear();
  if (taskReloadTimer) {
    clearTimeout(taskReloadTimer);
    taskReloadTimer = null;
  }
}

async function cancelOwnActiveTasks(): Promise<void> {
  const ids = activeOwnTasks.value.map((task) => task.id);
  if (ids.length === 0) return;
  await Promise.allSettled(ids.map((id) => tasks.cancel(id)));
}

async function submitTaskRequest(
  request: () => Promise<{ task: TaskView }>,
  mutation?: TaskMutation,
): Promise<boolean> {
  try {
    const { task } = await request();
    trackTask(task, mutation);
    return true;
  } catch (err) {
    message.error((err as Error).message);
    return false;
  }
}

/* ------------------------------- 打开/关闭 ------------------------------- */

async function open(): Promise<void> {
  if (!props.hostId) {
    await close(false);
    return;
  }
  const requestedHostId = props.hostId;
  await close(false);
  const seq = ++openRequestSeq;
  resetForOpen();
  loading.value = true;
  error.value = '';
  try {
    const session = await sshApi.createSftpSession(requestedHostId);
    if (seq !== openRequestSeq || !props.show || props.hostId !== requestedHostId) {
      void sshApi.closeSftpSession(session.id).catch(() => undefined);
      return;
    }
    sessionId.value = session.id;
    home.value = session.home;
    path.value = session.home;
    await load(session.home, { pushHistory: true });
  } catch (err) {
    if (seq === openRequestSeq) error.value = (err as Error).message;
  } finally {
    if (seq === openRequestSeq) loading.value = false;
  }
}

function closeOnPageHide(): void {
  if (sessionId.value) sshApi.closeSftpSessionOnUnload(sessionId.value);
}

async function close(emitUpdate = true): Promise<void> {
  openRequestSeq += 1;
  cancelOpening();
  loading.value = false;
  const activeIds = activeOwnTasks.value.map((task) => task.id);
  if (activeIds.length > 0) {
    void Promise.allSettled(activeIds.map((id) => tasks.cancel(id)));
  }
  if (sessionId.value) {
    const id = sessionId.value;
    sessionId.value = '';
    void sshApi.closeSftpSession(id).catch(() => undefined);
  }
  items.value = [];
  path.value = '/';
  home.value = '/';
  selected.value = new Set();
  selectionAnchor.value = null;
  clipboard.value = null;
  if (conflictOpen.value) chooseConflict(null);
  uploadMenuOpen.value = false;
  draggingUpload.value = false;
  uploadDragDepth = 0;
  dragPaths.value = null;
  dropTargetName.value = null;
  editor.show = false;
  permOpen.value = false;
  permTargets.value = [];
  zipOpen.value = false;
  zipName.value = '';
  zipTargets.value = [];
  zipBusy.value = false;
  zipGuard.markClean();
  resetTaskTracking();
  if (emitUpdate) emit('update:show', false);
}

function hasPendingWork(): boolean {
  return (editor.show && editorDirty.value) || busy.value || activeOwnTasks.value.length > 0;
}

function hasActiveTasks(): boolean {
  return activeOwnTasks.value.length > 0;
}

function activeTaskCount(): number {
  return activeOwnTasks.value.length;
}

function closeManager(): void {
  const activeCount = activeOwnTasks.value.length;
  const reasons: string[] = [];
  if (editor.show && editorDirty.value) reasons.push('编辑器中的修改尚未保存');
  if (busy.value) reasons.push('还有上传任务进行中');
  if (activeCount > 0) reasons.push(`还有 ${activeCount} 个文件任务进行中，关闭后会取消这些任务`);
  if (reasons.length === 0) {
    void close();
    return;
  }
  dialog.warning({
    title: '关闭文件管理',
    content: `${reasons.join('，')}。确定关闭吗？`,
    positiveText: '仍然关闭',
    negativeText: '取消',
    onPositiveClick: async () => {
      await cancelOwnActiveTasks();
      await close();
    },
  });
}

/** 每次打开文件管理器都恢复初始状态，避免带入上次的搜索、排序、选中项或弹窗 */
function resetForOpen(): void {
  cancelOpening();
  loadSeq += 1;
  items.value = [];
  path.value = '/';
  home.value = '/';
  scrollMemory.clear();
  history.value = [];
  historyIndex.value = -1;
  query.value = '';
  searchOpen.value = false;
  sortKey.value = 'name';
  sortDir.value = 1;
  selected.value = new Set();
  selectionAnchor.value = null;
  clipboard.value = null;
  if (conflictOpen.value) chooseConflict(null);
  error.value = '';
  nameModal.show = false;
  nameModal.mode = 'dir';
  nameModal.name = '';
  nameModal.target = null;
  nameModal.saving = false;
  nameGuard.markClean();
  editor.show = false;
  editor.path = '';
  editor.name = '';
  editor.content = '';
  editor.original = '';
  editor.mtime = undefined;
  editor.saving = false;
  permOpen.value = false;
  permTargets.value = [];
  permMode.value = '644';
  permUid.value = 0;
  permGid.value = 0;
  permRecursive.value = false;
  permGuard.markClean();
  zipOpen.value = false;
  zipName.value = '';
  zipTargets.value = [];
  zipBusy.value = false;
  zipGuard.markClean();
  uploadMenuOpen.value = false;
  draggingUpload.value = false;
  uploadDragDepth = 0;
  dragPaths.value = null;
  dropTargetName.value = null;
  if (fileInput.value) fileInput.value.value = '';
  if (folderInput.value) folderInput.value.value = '';
  resetTaskTracking();
}

watch(
  () => props.show,
  (show) => {
    if (show) void open();
    else void close(false);
  },
);

watch(
  () => props.hostId,
  () => {
    if (!props.show) return;
    if (props.hostId) void open();
    else void close(false);
  },
);

onMounted(() => {
  window.addEventListener('pagehide', closeOnPageHide);
  window.addEventListener('beforeunload', closeOnPageHide);
  window.addEventListener('keydown', onKeyboard);
});

onBeforeUnmount(() => {
  window.removeEventListener('pagehide', closeOnPageHide);
  window.removeEventListener('beforeunload', closeOnPageHide);
  window.removeEventListener('keydown', onKeyboard);
  closeOnPageHide();
  void close(false);
});

/* -------------------------------- 排序 -------------------------------- */

function setSort(key: 'name' | 'size' | 'mtime'): void {
  if (sortKey.value === key) sortDir.value = sortDir.value === 1 ? -1 : 1;
  else {
    sortKey.value = key;
    sortDir.value = 1;
  }
}

/* ------------------------------- 搜索 ------------------------------- */

function openSearch(): void {
  searchOpen.value = true;
  void nextTick(() => searchInputRef.value?.focus());
}

function collapseSearch(): void {
  if (query.value) query.value = '';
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

/* ------------------------------- 创建/重命名 ------------------------------- */

const nameModal = reactive({
  show: false,
  mode: 'dir' as 'dir' | 'file' | 'rename',
  name: '',
  target: null as SshRemoteItem | null,
  saving: false,
});

const nameGuard = useDirtyForm(
  () => [nameModal.mode, nameModal.name],
  () => {
    nameModal.show = false;
  },
  '名称已经修改，关闭后不会保存。',
);
const { closeNow: closeNameNow, confirmMaskClose: confirmNameMask } = nameGuard;

function openCreate(mode: 'dir' | 'file'): void {
  nameModal.mode = mode;
  nameModal.name = '';
  nameModal.target = null;
  nameModal.show = true;
  nameGuard.markClean();
}

function openRename(item: SshRemoteItem): void {
  nameModal.mode = 'rename';
  nameModal.name = item.name;
  nameModal.target = item;
  nameModal.show = true;
  nameGuard.markClean();
}

async function saveName(): Promise<void> {
  if (nameModal.saving) return;
  const name = nameModal.name.trim();
  if (!name) {
    message.warning('请输入名称');
    return;
  }

  nameModal.saving = true;
  try {
    if (nameModal.mode === 'dir') {
      await sshApi.sftpMkdir(sessionId.value, path.value, name);
    } else if (nameModal.mode === 'file') {
      await sshApi.sftpCreate(sessionId.value, path.value, name);
    } else if (nameModal.target) {
      await sshApi.sftpRename(sessionId.value, joinPath(path.value, nameModal.target.name), name);
    }
    closeNameNow();
    await load();
  } catch (err) {
    message.error((err as Error).message);
  } finally {
    nameModal.saving = false;
  }
}

/* -------------------------------- 删除 -------------------------------- */

function confirmAction(title: string, content: string, positiveText: string): Promise<boolean> {
  return new Promise((resolve) => {
    let settled = false;
    const finish = (value: boolean) => {
      if (settled) return;
      settled = true;
      resolve(value);
    };
    dialog.warning({
      title,
      content,
      positiveText,
      negativeText: '取消',
      onPositiveClick: () => finish(true),
      onNegativeClick: () => finish(false),
      onClose: () => finish(false),
      onMaskClick: () => finish(false),
    });
  });
}

function removeItem(item: SshRemoteItem): void {
  dialog.warning({
    title: '删除文件',
    content: `确认删除「${item.name}」？目录会递归删除。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      const ok = await submitTaskRequest(() =>
        sshApi.sftpDelete(sessionId.value, [joinPath(path.value, item.name)]),
      );
      if (ok) message.info('已开始删除');
    },
  });
}

function toggleSelect(name: string, shiftKey = false): void {
  if (shiftKey && selectionAnchor.value) {
    const names = sortedItems.value.map((item) => item.name);
    const from = names.indexOf(selectionAnchor.value);
    const to = names.indexOf(name);
    if (from >= 0 && to >= 0) {
      const start = Math.min(from, to);
      const end = Math.max(from, to);
      selected.value = new Set(names.slice(start, end + 1));
      selectionAnchor.value = name;
      return;
    }
  }

  const next = new Set(selected.value);
  if (next.has(name)) next.delete(name);
  else next.add(name);
  selected.value = next;
  selectionAnchor.value = name;
}

function toggleSelectAll(): void {
  selectionAnchor.value = null;
  if (allSelected.value) {
    selected.value = new Set();
    return;
  }
  selected.value = new Set(sortedItems.value.map((item) => item.name));
}

function onCheckboxClick(name: string, event: MouseEvent): void {
  event.stopPropagation();
  toggleSelect(name, event.shiftKey);
}

function onRowClick(item: SshRemoteItem, event: MouseEvent): void {
  if (event.ctrlKey || event.metaKey || event.shiftKey) {
    toggleSelect(item.name, event.shiftKey);
    return;
  }
  if (selected.value.size > 0 && isTouchPointer()) {
    toggleSelect(item.name);
    return;
  }
  openEntry(item);
}

/** 触摸端长按文件行：未进入多选时选中并进入多选；已进入多选时做区间选择 */
function onRowLongPress(item: SshRemoteItem): void {
  const isSelected = selected.value.has(item.name);
  const action = resolveLongPressSelectAction({
    hasSelection: selected.value.size > 0,
    hasAnchor: Boolean(selectionAnchor.value),
    selected: isSelected,
  });
  if (action === 'enter') {
    if (!isSelected) toggleSelect(item.name);
    else selectionAnchor.value = item.name;
    return;
  }
  if (action === 'reanchor') {
    selectionAnchor.value = item.name;
    return;
  }
  toggleSelect(item.name, true);
}

function clearSelection(): void {
  selected.value = new Set();
  selectionAnchor.value = null;
}

/* ------------------------------- 菜单/批量 ------------------------------- */

function selectedPaths(): string[] {
  return selectedItems.value.map((item) => joinPath(path.value, item.name));
}

function menuOptions(item: SshRemoteItem): DropdownOption[] {
  const options: DropdownOption[] = [];
  if (item.type === 'file' && !item.linkBroken) {
    options.push({ label: '下载', key: 'download' });
  }
  options.push({ label: '重命名', key: 'rename' });
  options.push({ label: '复制', key: 'copy' });
  options.push({ label: '剪切', key: 'cut' });
  options.push({ label: '复制路径', key: 'copy-path' });
  options.push(dividerOption('divider-archive'));
  options.push({ label: '压缩', key: 'zip' });
  if (item.type === 'file' && !item.linkBroken && item.name.toLowerCase().endsWith('.zip')) {
    options.push({ label: '解压', key: 'unzip' });
  }
  options.push({ label: '权限 / 所属', key: 'permission' });
  options.push(dividerOption('divider'));
  options.push(dangerOption('删除', 'delete'));
  return options;
}

function onMenuSelect(item: SshRemoteItem, key: string | number): void {
  switch (String(key)) {
    case 'download':
      download(item);
      break;
    case 'rename':
      openRename(item);
      break;
    case 'copy':
      setClipboard('copy', [joinPath(path.value, item.name)]);
      break;
    case 'cut':
      setClipboard('cut', [joinPath(path.value, item.name)]);
      break;
    case 'copy-path':
      copyTextToClipboard(joinPath(path.value, item.name), '路径已复制');
      break;
    case 'zip':
      openZipDialog([item]);
      break;
    case 'unzip':
      unzipEntry(item);
      break;
    case 'permission':
      openPermission([item]);
      break;
    case 'delete':
      removeItem(item);
      break;
  }
}

function setClipboard(mode: 'copy' | 'cut', paths: string[]): void {
  const normalized = normalizeSelectionPaths(paths);
  if (normalized.length === 0) return;
  clipboard.value = { mode, paths: normalized };
  message.success(mode === 'copy' ? '已复制到剪贴板' : '已剪切到剪贴板');
}

function copySelected(mode: 'copy' | 'cut'): void {
  const paths = selectedPaths();
  if (paths.length === 0) return;
  setClipboard(mode, paths);
}

const selectionMoreOptions = computed<DropdownOption[]>(() => {
  const entries = selectedItems.value;
  const single = entries.length === 1 ? entries[0] : null;
  const options: DropdownOption[] = [];
  if (single) options.push({ key: 'rename', label: '重命名' });
  if (options.length > 0) options.push(dividerOption('divider-archive'));
  options.push({ key: 'zip', label: '压缩' });
  if (
    single &&
    single.type === 'file' &&
    !single.linkBroken &&
    single.name.toLowerCase().endsWith('.zip')
  ) {
    options.push({ key: 'unzip', label: '解压' });
  }
  options.push(dividerOption('divider-actions'));
  options.push({ key: 'copy-path', label: '复制路径' });
  options.push(dividerOption('divider-permission'));
  options.push({ key: 'permission', label: '权限 / 所属' });
  return options;
});

function onSelectionMore(key: string | number): void {
  switch (String(key)) {
    case 'rename':
      if (selectedItems.value.length === 1 && selectedItems.value[0]) {
        openRename(selectedItems.value[0]);
      }
      break;
    case 'zip':
      openZipDialog(selectedItems.value);
      break;
    case 'unzip':
      if (selectedItems.value.length === 1 && selectedItems.value[0]) {
        unzipEntry(selectedItems.value[0]);
      }
      break;
    case 'copy-path':
      copySelectedPaths();
      break;
    case 'permission':
      openPermission(selectedItems.value);
      break;
  }
}

function copyTextToClipboard(text: string, successText: string): void {
  void writeClipboardText(text)
    .then(() => message.success(successText))
    .catch((err) => message.error((err as Error).message || '复制失败'));
}

function copySelectedPaths(): void {
  const paths = selectedPaths();
  if (paths.length === 0) return;
  copyTextToClipboard(
    paths.join('\n'),
    paths.length > 1 ? `已复制 ${paths.length} 条路径` : '路径已复制',
  );
}

function copyCurrentPath(): void {
  copyTextToClipboard(path.value, '路径已复制');
}

function download(item: SshRemoteItem): void {
  const url = sshApi.sftpDownloadUrl(sessionId.value, joinPath(path.value, item.name));
  const link = document.createElement('a');
  link.href = url;
  link.download = item.name;
  document.body.appendChild(link);
  link.click();
  link.remove();
}

function downloadSelected(): void {
  for (const item of selectedItems.value) {
    if (item.type === 'file' && !item.linkBroken) download(item);
  }
}

function deleteSelected(): void {
  const names = [...selected.value];
  if (names.length === 0) return;
  dialog.warning({
    title: '批量删除',
    content: `确认删除选中的 ${names.length} 项？`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      const ok = await submitTaskRequest(() =>
        sshApi.sftpDelete(
          sessionId.value,
          names.map((name) => joinPath(path.value, name)),
        ),
      );
      if (ok) {
        message.info('已开始删除');
        selectionAnchor.value = null;
        selected.value = new Set();
      }
    },
  });
}

/* ------------------------------- 复制/剪切/粘贴 ------------------------------- */

async function paste(): Promise<void> {
  const clip = clipboard.value;
  if (!clip || !sessionId.value) return;
  const targetDir = normalizeFilePath(path.value);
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

  const confirmed = await confirmAction(
    clip.mode === 'copy' ? '粘贴副本' : '粘贴移动',
    `将 ${paths.length} 项${clip.mode === 'copy' ? '复制' : '移动'}到「${targetDir}」？`,
    '粘贴',
  );
  if (!confirmed) return;

  const names = [...new Set(paths.map((item) => baseName(item)))];
  let existing: string[];
  try {
    existing = await sshApi.sftpExists(sessionId.value, targetDir, names);
  } catch (err) {
    message.error(`检查同名项失败：${(err as Error).message}`);
    return;
  }
  const conflicts = names.filter((name) => existing.includes(name));
  const dangerousNames = conflicts.filter((name) => {
    const target = joinFilePath(targetDir, name);
    return paths.some(
      (item) => baseNameOfPath(item) === name && targetContainsSource(target, item),
    );
  });
  let conflict: 'error' | 'overwrite' | 'rename' = 'rename';
  if (conflicts.length > 0) {
    const choice = await askConflict(conflicts, { dangerousNames });
    if (!choice) return;
    conflict = choice;
  }

  const response =
    clip.mode === 'copy'
      ? sshApi.sftpCopy(sessionId.value, paths, targetDir, conflict)
      : sshApi.sftpMove(sessionId.value, paths, targetDir, conflict);
  const ok = await submitTaskRequest(
    () => response,
    clip.mode === 'cut' ? { cutClear: true } : undefined,
  );
  if (ok) message.info(clip.mode === 'copy' ? '已开始复制' : '已开始移动');
}

async function movePathsTo(paths: string[], targetDir: string, targetName: string): Promise<void> {
  const target = normalizeFilePath(targetDir);
  const normalized = normalizeMovePaths(paths, target);
  if (!target || normalized.length === 0) return;
  const confirmed = await confirmAction(
    '移动项目',
    normalized.length === 1
      ? `将「${baseName(normalized[0] ?? '')}」移动到「${targetName}」？`
      : `将选中的 ${normalized.length} 个项目移动到「${targetName}」？`,
    '移动',
  );
  if (!confirmed) return;

  const names = [...new Set(normalized.map((item) => baseName(item)))];
  let existing: string[];
  try {
    existing = await sshApi.sftpExists(sessionId.value, target, names);
  } catch (err) {
    message.error(`检查同名项失败：${(err as Error).message}`);
    return;
  }
  const conflicts = names.filter((name) => existing.includes(name));
  const dangerousNames = conflicts.filter((name) => {
    const conflictTarget = joinFilePath(target, name);
    return normalized.some(
      (item) => baseNameOfPath(item) === name && targetContainsSource(conflictTarget, item),
    );
  });
  let conflict: 'error' | 'overwrite' | 'rename' = 'rename';
  if (conflicts.length > 0) {
    const choice = await askConflict(conflicts, { dangerousNames });
    if (!choice) return;
    conflict = choice;
  }
  const ok = await submitTaskRequest(() =>
    sshApi.sftpMove(sessionId.value, normalized, target, conflict),
  );
  if (ok) message.info('已开始移动');
}

/* ------------------------------- 拖拽移动 ------------------------------- */

const SSH_DRAG_MIME = 'application/x-haven-ssh-sftp';
const dragPaths = ref<string[] | null>(null);
const dropTargetName = ref<string | null>(null);

function isInternalSshDrag(event: DragEvent): boolean {
  return event.dataTransfer?.types.includes(SSH_DRAG_MIME) ?? false;
}

function readSshDrag(event: DragEvent): string[] {
  const raw = event.dataTransfer?.getData(SSH_DRAG_MIME) ?? '';
  if (raw) {
    try {
      const parsed: unknown = JSON.parse(raw);
      if (Array.isArray(parsed)) {
        return parsed.filter(
          (item): item is string => typeof item === 'string' && item.startsWith('/'),
        );
      }
    } catch {
      // 忽略
    }
  }
  return dragPaths.value ?? [];
}

function onRowDragStart(item: SshRemoteItem, event: DragEvent): void {
  const rawPaths =
    selected.value.has(item.name) && selectedItems.value.length > 0
      ? selectedPaths()
      : [joinPath(path.value, item.name)];
  const paths = normalizeSelectionPaths(rawPaths);
  if (paths.length === 0) {
    event.preventDefault();
    return;
  }
  dragPaths.value = paths;
  dropTargetName.value = null;
  event.dataTransfer?.setData(SSH_DRAG_MIME, JSON.stringify(paths));
  event.dataTransfer?.setData('text/plain', paths.join('\n'));
  if (event.dataTransfer) event.dataTransfer.effectAllowed = 'move';
}

function onRowDragEnd(): void {
  dragPaths.value = null;
  dropTargetName.value = null;
}

function canDropOnDir(item: SshRemoteItem): boolean {
  if (item.type !== 'dir' || (item.fileType === 'symlink' && item.linkBroken)) return false;
  return normalizeMovePaths(dragPaths.value ?? [], joinPath(path.value, item.name)).length > 0;
}

function onDirDragOver(item: SshRemoteItem, event: DragEvent): void {
  if (!isInternalSshDrag(event)) return;
  if (!canDropOnDir(item)) {
    if (dropTargetName.value === item.name) dropTargetName.value = null;
    return;
  }
  event.preventDefault();
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'move';
  dropTargetName.value = item.name;
}

function onDirDragLeave(item: SshRemoteItem, event: DragEvent): void {
  const related = event.relatedTarget as Node | null;
  const current = event.currentTarget as HTMLElement | null;
  if (current && related && current.contains(related)) return;
  if (dropTargetName.value === item.name) dropTargetName.value = null;
}

function onDirDrop(item: SshRemoteItem, event: DragEvent): void {
  if (!isInternalSshDrag(event)) return;
  event.preventDefault();
  event.stopPropagation();
  dropTargetName.value = null;
  const targetDir = joinPath(path.value, item.name);
  const paths = normalizeMovePaths(readSshDrag(event), targetDir);
  dragPaths.value = null;
  if (paths.length === 0) return;
  void movePathsTo(paths, targetDir, item.name);
}

/* ------------------------------- 权限/所属 ------------------------------- */

const permOpen = ref(false);
const permTargets = ref<SshRemoteItem[]>([]);
const permMode = ref('644');
const permUid = ref<number | null>(0);
const permGid = ref<number | null>(0);
const permRecursive = ref(false);

const permGuard = useDirtyForm(
  () => [permMode.value, permUid.value, permGid.value, permRecursive.value],
  () => {
    permOpen.value = false;
  },
  '权限设置已经修改，关闭后不会保留。',
);
const { closeNow: closePermNow, confirmMaskClose: confirmPermMask } = permGuard;

function openPermission(targets: SshRemoteItem[] = selectedItems.value): void {
  if (targets.length === 0) {
    message.warning('请先选择文件或文件夹');
    return;
  }
  permTargets.value = targets;
  permMode.value = targets[0]?.mode ?? '644';
  permUid.value = targets[0]?.uid ?? 0;
  permGid.value = targets[0]?.gid ?? 0;
  permRecursive.value = false;
  permOpen.value = true;
  permGuard.markClean();
}

function permissionPaths(): string[] {
  return permTargets.value.map((item) => joinPath(path.value, item.name));
}

async function applyMode(): Promise<void> {
  const mode = permMode.value;
  if (!/^[0-7]{3}$/.test(mode)) {
    message.warning('权限必须是三位八进制数字，例如 644');
    return;
  }
  const paths = permissionPaths();
  const recursive = permRecursive.value;
  closePermNow();
  const ok = await submitTaskRequest(() =>
    sshApi.sftpSetMode(sessionId.value, paths, mode, recursive),
  );
  if (ok) message.info('已开始设置权限');
}

async function applyOwner(): Promise<void> {
  const uid = permUid.value;
  const gid = permGid.value;
  if (
    uid === null ||
    gid === null ||
    !Number.isInteger(uid) ||
    !Number.isInteger(gid) ||
    uid < 0 ||
    gid < 0
  ) {
    message.warning('UID 和 GID 必须是非负整数');
    return;
  }
  const paths = permissionPaths();
  const recursive = permRecursive.value;
  closePermNow();
  const ok = await submitTaskRequest(() =>
    sshApi.sftpSetOwner(sessionId.value, paths, uid, gid, recursive),
  );
  if (ok) message.info('已开始设置所属');
}

/* ------------------------------- 压缩/解压 ------------------------------- */

const zipOpen = ref(false);
const zipName = ref('');
const zipTargets = ref<SshRemoteItem[]>([]);
const zipBusy = ref(false);

const zipGuard = useDirtyForm(
  () => [zipName.value],
  () => {
    zipOpen.value = false;
  },
  '压缩包名称已经修改，关闭后不会保留。',
);
const { closeNow: closeZipNow, confirmMaskClose: confirmZipMask } = zipGuard;

function openZipDialog(entries: SshRemoteItem[] = selectedItems.value): void {
  if (entries.length === 0) {
    message.warning('请先选择要压缩的文件或文件夹');
    return;
  }
  zipTargets.value = entries;
  zipName.value =
    entries.length === 1 ? `${entries[0]!.name.replace(/\.[^.]+$/, '')}.zip` : 'archive.zip';
  zipOpen.value = true;
  zipGuard.markClean();
}

async function createZip(): Promise<void> {
  if (zipBusy.value) return;
  const name = zipName.value.trim();
  if (!name) {
    message.warning('请输入压缩包名称');
    return;
  }
  const dest = normalizeFilePath(path.value);
  const paths = normalizeSelectionPaths(
    zipTargets.value.map((item) => joinPath(dest, item.name)),
  );
  if (!dest || paths.length === 0) {
    message.warning('没有可压缩的项目');
    return;
  }
  zipBusy.value = true;
  try {
    const ok = await submitTaskRequest(() => sshApi.sftpZip(sessionId.value, paths, dest, name));
    if (ok) {
      closeZipNow();
      message.info('已开始压缩');
    }
  } finally {
    zipBusy.value = false;
  }
}

function unzipEntry(item: SshRemoteItem): void {
  if (item.type !== 'file' || item.linkBroken || !item.name.toLowerCase().endsWith('.zip')) {
    message.warning('请选择 .zip 压缩包');
    return;
  }
  void submitTaskRequest(() =>
    sshApi.sftpUnzip(sessionId.value, joinPath(path.value, item.name)),
  ).then((ok) => {
    if (ok) message.info('已开始解压');
  });
}

/* ------------------------------- 上传 ------------------------------- */

const uploadConflict = useStorage<UploadConflict>('haven:ssh:uploadConflict', 'rename');
const uploadConflictOptions: Array<{ label: string; value: UploadConflict }> = [
  { label: '跳过', value: 'skip' },
  { label: '重命名', value: 'rename' },
  { label: '覆盖', value: 'overwrite' },
];
const uploadMenuOpen = ref(false);
const draggingUpload = ref(false);
let uploadDragDepth = 0;

interface PendingUpload {
  file: File;
  parts: string[];
}

function pickUpload(): void {
  uploadMenuOpen.value = true;
}

function chooseUpload(kind: 'file' | 'folder'): void {
  uploadMenuOpen.value = false;
  if (kind === 'file') fileInput.value?.click();
  else folderInput.value?.click();
}

function resetUploadInputs(): void {
  if (fileInput.value) fileInput.value.value = '';
  if (folderInput.value) folderInput.value.value = '';
}

let uploadRefreshTimer: ReturnType<typeof setTimeout> | null = null;
function scheduleUploadRefresh(): void {
  if (uploadRefreshTimer) clearTimeout(uploadRefreshTimer);
  uploadRefreshTimer = setTimeout(() => {
    uploadRefreshTimer = null;
    if (sessionId.value && props.show) void load(path.value, { keepOpening: true });
  }, 350);
}

async function ensureDirectories(base: string, dirs: string[][]): Promise<boolean> {
  const created = new Set<string>();
  for (const parts of dirs) {
    let current = base;
    for (const part of parts) {
      current = joinPath(current, part);
      created.add(current);
    }
  }
  const ordered = [...created].sort((a, b) => a.split('/').length - b.split('/').length);
  let createdAny = false;
  for (const dir of ordered) {
    const index = dir.lastIndexOf('/');
    const parent = index <= 0 ? '/' : dir.slice(0, index);
    const name = dir.slice(index + 1);
    try {
      await sshApi.sftpMkdir(sessionId.value, parent, name);
      createdAny = true;
    } catch (error) {
      if ((error as { status?: number }).status !== 409) throw error;
    }
  }
  return createdAny;
}

async function uploadSftpPending(inputItems: PendingUpload[]): Promise<void> {
  if (inputItems.length === 0 || !sessionId.value) return;
  const base = path.value;
  let uploadItems = inputItems;
  let skipped = 0;
  if (uploadConflict.value === 'skip') {
    const names = inputItems.map((item) => item.parts[0] ?? item.file.name);
    const existing = new Set(await sshApi.sftpExists(sessionId.value, base, names).catch(() => []));
    uploadItems = inputItems.filter((item) => {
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
    if (uploadItems.length === 0) {
      resetUploadInputs();
      message.info(`已跳过 ${skipped} 个同名文件和目录`);
      return;
    }
  }

  busy.value = true;
  try {
    const createdDirs = await ensureDirectories(
      base,
      uploadItems.map((item) => item.parts),
    );
    if (createdDirs) scheduleUploadRefresh();
    const targets = uploadItems.map((item) => {
      let dir = base;
      for (const part of item.parts) dir = joinPath(dir, part);
      return { file: item.file, path: dir, name: item.file.name };
    });
    const started = targets.map((target) =>
      uploads.enqueue({
        target: 'sftp',
        file: target.file,
        meta: {
          sessionId: sessionId.value,
          path: target.path,
          name: target.name,
          conflict: uploadConflict.value,
        },
        onSuccess: (result) => {
          const wasSkipped = Boolean((result as { skipped?: boolean } | undefined)?.skipped);
          if (!wasSkipped) scheduleUploadRefresh();
        },
      }),
    );
    const outcomes = await Promise.all(started.map((item) => item.done));
    const uploaded = outcomes.filter((outcome) => outcome.ok).length;
    const serverSkipped = outcomes.filter(
      (outcome) =>
        outcome.ok && Boolean((outcome.result as { skipped?: boolean } | undefined)?.skipped),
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
    busy.value = false;
    resetUploadInputs();
  }
}

function onFileChange(event: Event): void {
  const input = event.target as HTMLInputElement;
  void uploadSftpPending(Array.from(input.files ?? []).map((file) => ({ file, parts: [] })));
}

function onFolderChange(event: Event): void {
  const input = event.target as HTMLInputElement;
  const uploadItems = Array.from(input.files ?? []).map((file) => {
    const relative = (file as File & { webkitRelativePath?: string }).webkitRelativePath ?? '';
    const segments = relative.split('/').filter(Boolean);
    segments.pop();
    return { file, parts: segments };
  });
  void uploadSftpPending(uploadItems);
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

async function collectDroppedEntry(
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
    await collectDroppedEntry(child, [...parts, entry.name], out);
  }
}

function isExternalUploadDrag(event: DragEvent): boolean {
  const transfer = event.dataTransfer;
  if (!transfer || isInternalSshDrag(event)) return false;
  return transfer.types.includes('Files');
}

function onPanelDragEnter(event: DragEvent): void {
  if (!isExternalUploadDrag(event)) return;
  uploadDragDepth += 1;
  draggingUpload.value = true;
}

function onPanelDragLeave(): void {
  if (uploadDragDepth === 0) return;
  uploadDragDepth = Math.max(0, uploadDragDepth - 1);
  if (uploadDragDepth === 0) draggingUpload.value = false;
}

function onPanelDragOver(event: DragEvent): void {
  if (isInternalSshDrag(event)) return;
  if (!event.dataTransfer?.types.includes('Files')) return;
  event.preventDefault();
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'copy';
  draggingUpload.value = true;
}

function onPanelDrop(event: DragEvent): void {
  if (isInternalSshDrag(event)) return;
  uploadDragDepth = 0;
  draggingUpload.value = false;
  const transfer = event.dataTransfer;
  if (!transfer) return;
  event.preventDefault();
  const entries: FileSystemEntry[] = [];
  for (const item of Array.from(transfer.items ?? [])) {
    const entry = item.webkitGetAsEntry?.();
    if (entry) entries.push(entry);
  }
  if (entries.length > 0) {
    void (async () => {
      const dropped: PendingUpload[] = [];
      for (const entry of entries) await collectDroppedEntry(entry, [], dropped);
      await uploadSftpPending(dropped);
    })();
    return;
  }
  const files = Array.from(transfer.files ?? []);
  if (files.length > 0) {
    void uploadSftpPending(files.map((file) => ({ file, parts: [] })));
  }
}

/* -------------------------------- 编辑器 -------------------------------- */

const editor = reactive({
  show: false,
  path: '',
  name: '',
  content: '',
  original: '',
  mtime: undefined as number | undefined,
  saving: false,
});

const editorExt = computed(() => editor.name.split('.').pop()?.toLowerCase() ?? '');
const editorDirty = computed(() => editor.content !== editor.original);

async function openFile(item: SshRemoteItem): Promise<void> {
  if (!sessionId.value) return;
  const target = joinPath(path.value, item.name);
  if (openingPath.value === target) return;
  const seq = ++openSeq;
  const fromPath = path.value;
  const savedTop = currentScrollTop();
  openingPath.value = target;
  try {
    const result = await sshApi.sftpRead(sessionId.value, target);
    if (seq !== openSeq) return;
    if (result.type === 'other') {
      download(item);
      message.info(`已开始下载「${item.name}」`);
      return;
    }
    rememberScroll(fromPath, savedTop);
    editor.path = target;
    editor.name = item.name;
    editor.content = result.data;
    editor.original = result.data;
    editor.mtime = result.mtime ?? item.mtime;
    editor.show = true;
  } catch (err) {
    if (seq !== openSeq) return;
    message.error((err as Error).message);
  } finally {
    if (seq === openSeq) openingPath.value = null;
  }
}

async function saveEditor(): Promise<void> {
  if (!editor.path || editor.saving) return;
  editor.saving = true;
  const writtenContent = editor.content;
  try {
    const result = await sshApi.sftpWrite(
      sessionId.value,
      editor.path,
      writtenContent,
      editor.mtime,
    );
    editor.original = writtenContent;
    if (typeof result?.mtime === 'number') editor.mtime = result.mtime;
    message.success('已保存');
  } catch (err) {
    message.error((err as Error).message);
  } finally {
    editor.saving = false;
  }
}

/** 关闭编辑器后把列表滚回打开文件前的位置 */
function finishCloseEditor(): void {
  editor.show = false;
  const top = recallScroll(path.value) ?? currentScrollTop();
  void nextTick(() => restoreScroll(top));
}

function closeEditor(): void {
  if (editorDirty.value) {
    dialog.warning({
      title: '关闭编辑器',
      content: '还有未保存的修改，确认关闭？',
      positiveText: '关闭',
      negativeText: '继续编辑',
      onPositiveClick: finishCloseEditor,
    });
    return;
  }
  finishCloseEditor();
}

/* ------------------------------- 快捷键 ------------------------------- */

function isEditableTarget(target: EventTarget | null): boolean {
  const element = target as HTMLElement | null;
  if (!element) return false;
  const tag = element.tagName;
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || element.isContentEditable;
}

function onKeyboard(event: KeyboardEvent): void {
  if (!props.show || !sessionId.value) return;
  if (isEditableTarget(event.target) || editor.show) return;
  if (document.querySelector('.n-modal')) return;
  const ctrl = event.ctrlKey || event.metaKey;
  const key = event.key.toLowerCase();
  if (ctrl && key === 'a') {
    event.preventDefault();
    selected.value = new Set(sortedItems.value.map((item) => item.name));
    return;
  }
  if (ctrl && key === 'c') {
    if (selectedItems.value.length > 0) {
      event.preventDefault();
      copySelected('copy');
    }
    return;
  }
  if (ctrl && key === 'x') {
    if (selectedItems.value.length > 0) {
      event.preventDefault();
      copySelected('cut');
    }
    return;
  }
  if (ctrl && key === 'v') {
    if (clipboard.value) {
      event.preventDefault();
      void paste();
    }
    return;
  }
  if (key === 'delete') {
    if (selectedItems.value.length > 0) {
      event.preventDefault();
      deleteSelected();
    }
    return;
  }
  if (key === 'escape' && selected.value.size > 0) {
    clearSelection();
    return;
  }
  if (ctrl && key === 'f') {
    event.preventDefault();
    openSearch();
  }
}

defineExpose({ hasPendingWork, hasActiveTasks, activeTaskCount });
</script>

<template>
  <div v-if="show" class="fm-overlay">
    <section
      class="fm-panel"
      @dragenter="onPanelDragEnter"
      @dragover="onPanelDragOver"
      @dragleave="onPanelDragLeave"
      @drop="onPanelDrop"
    >
      <div v-if="draggingUpload" class="fm-drop-mask">
        <IconUpload class="fm-drop-icon" />
        <span>松开上传到当前目录</span>
      </div>
      <header class="fm-titlebar">
        <span class="fm-title">
          文件管理
          <em v-if="hostTitle">· {{ hostTitle }}</em>
        </span>
        <NButton
          quaternary
          size="small"
          class="fm-close h-icon-btn"
          title="关闭"
          aria-label="关闭"
          @click="closeManager"
        >
          <template #icon><IconX /></template>
        </NButton>
      </header>
      <div class="fm-progress">
        <TopProgress :active="(loading && items.length > 0) || Boolean(openingPath)" />
      </div>

      <div class="fm">
        <header class="fm-head">
          <div class="fm-path">
            <NButton
              class="h-icon-btn"
              quaternary
              size="small"
              title="后退"
              aria-label="后退"
              :disabled="!canGoBack"
              @click="goBack"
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
              @click="goForward"
            >
              <template #icon><IconArrowRight /></template>
            </NButton>
            <NButton
              class="h-icon-btn"
              quaternary
              size="small"
              title="上一级"
              aria-label="上一级"
              @click="goUp"
            >
              <template #icon><IconArrowUp /></template>
            </NButton>

            <nav ref="crumbsRef" class="crumb">
              <template v-for="(crumb, index) in visibleCrumbs" :key="crumb.path">
                <IconChevronRight v-if="index > 0" class="crumb-sep" />
                <NDropdown
                  v-if="crumb.path === HIDDEN_CRUMB"
                  trigger="click"
                  size="small"
                  :options="hiddenCrumbOptions"
                  @select="(key: string | number) => navigate(String(key))"
                >
                  <button
                    class="crumb-item crumb-more"
                    :title="`显示 ${hiddenCrumbs.length} 个上级目录`"
                  >
                    …
                  </button>
                </NDropdown>
                <button
                  v-else
                  class="crumb-item"
                  :class="{ current: crumb.path === path }"
                  :title="crumb.path"
                  @click="navigate(crumb.path)"
                >
                  {{ crumb.name }}
                </button>
              </template>
            </nav>
          </div>

          <div class="fm-actions">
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
              :class="{ 'is-active': showHidden }"
              quaternary
              size="small"
              :type="showHidden ? 'primary' : 'default'"
              :title="showHidden ? '隐藏以点开头的文件和文件夹' : '显示隐藏的文件和文件夹'"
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
              quaternary
              size="small"
              title="刷新"
              aria-label="刷新"
              :loading="loading"
              :disabled="loading"
              @click="load()"
            >
              <template #icon><IconRefreshCw /></template>
            </NButton>
            <NButton
              class="h-icon-btn"
              quaternary
              size="small"
              title="上传"
              aria-label="上传"
              :disabled="busy"
              @click="pickUpload"
            >
              <template #icon><IconUpload /></template>
            </NButton>
            <NButton
              class="h-icon-btn"
              quaternary
              size="small"
              title="新建目录"
              aria-label="新建目录"
              @click="openCreate('dir')"
            >
              <template #icon><IconFolderPlus /></template>
            </NButton>
            <NButton
              class="h-icon-btn"
              quaternary
              size="small"
              title="新建文件"
              aria-label="新建文件"
              @click="openCreate('file')"
            >
              <template #icon><IconFilePlus /></template>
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
          </div>
        </header>

        <div v-if="searchOpen" class="fm-subbar">
          <div class="fm-search">
            <SearchInput
              ref="searchInputRef"
              v-model="query"
              placeholder="筛选当前目录…"
              :show-button="false"
              @keydown="onSearchKeydown"
            />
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

        <SelectionBar
          v-if="selected.size > 0"
          :count="selected.size"
          :all-selected="allSelected"
          @toggle-all="toggleSelectAll"
          @clear="clearSelection"
        >
          <NButton size="tiny" @click="copySelected('copy')">复制</NButton>
          <NButton size="tiny" @click="copySelected('cut')">剪切</NButton>
          <NButton
            v-if="!selectedItems.some((item) => item.type === 'dir')"
            size="tiny"
            @click="downloadSelected"
          >
            下载
          </NButton>
          <NButton size="tiny" type="error" ghost @click="deleteSelected">删除</NButton>
          <NDropdown
            trigger="click"
            size="small"
            :options="selectionMoreOptions"
            @select="onSelectionMore"
          >
            <NButton size="tiny">更多 ▾</NButton>
          </NDropdown>
        </SelectionBar>

        <div
          class="fm-list-wrap"
          data-long-press-always
          :data-long-press-select="selected.size > 0 ? '' : undefined"
        >
          <ListSkeleton v-if="loading && items.length === 0" variant="list" :count="8" />
          <p v-else-if="error" class="fm-hint error">{{ error }}</p>
          <CatEmpty
            v-else-if="items.length === 0"
            size="xs"
            :text="query.trim() ? '没找到匹配的文件' : '这个目录空空的'"
            :hint="query.trim() ? '换个关键词试试' : '拖拽文件到这里，或点上传'"
          />
          <CatEmpty
            v-else-if="totalCount === 0"
            size="xs"
            text="没找到匹配的文件"
            hint="换个关键词试试"
          />

          <div v-else class="fm-list">
            <div class="list-head">
              <div class="check-col">
                <SelectionCheck
                  :checked="allSelected"
                  :indeterminate="selected.size > 0 && !allSelected"
                  label="全选"
                  @pick="toggleSelectAll"
                />
              </div>
              <div class="name-col" @click="setSort('name')">
                名称
                <span v-if="sortKey === 'name'" class="sort">{{
                  sortDir === 1 ? '↑' : '↓'
                }}</span>
              </div>
              <div class="size-col" @click="setSort('size')">
                大小
                <span v-if="sortKey === 'size'" class="sort">{{
                  sortDir === 1 ? '↑' : '↓'
                }}</span>
              </div>
              <div class="perm-col">权限 / 所属</div>
              <div class="time-col" title="更新时间" @click="setSort('mtime')">
                更新时间
                <span v-if="sortKey === 'mtime'" class="sort">{{
                  sortDir === 1 ? '↑' : '↓'
                }}</span>
              </div>
              <div class="more-col"></div>
            </div>

            <NVirtualList
              ref="listRef"
              class="list-virtual"
              :style="{ '--fm-row-height': `${listRowSize}px` }"
              :items="sortedItems"
              :item-size="listRowSize"
              key-field="name"
              ignore-item-resize
              :padding-bottom="4"
            >
              <template #default="{ item }">
                <div
                  class="list-row"
                  :class="{
                    selected: selected.has(item.name),
                    'is-opening': isOpening(item),
                    'drop-target': dropTargetName === item.name,
                  }"
                  :aria-busy="isOpening(item) || undefined"
                  draggable="true"
                  v-long-press="() => onRowLongPress(item)"
                  @click="onRowClick(item, $event)"
                  @dragstart="onRowDragStart(item, $event)"
                  @dragend="onRowDragEnd"
                  @dragover="onDirDragOver(item, $event)"
                  @dragleave="onDirDragLeave(item, $event)"
                  @drop="onDirDrop(item, $event)"
                >
                  <div class="check-col">
                    <SelectionCheck
                      :checked="selected.has(item.name)"
                      :label="`选择 ${item.name}`"
                      @pick="onCheckboxClick(item.name, $event)"
                    />
                  </div>
                  <div class="name-col">
                    <div class="name-inner">
                      <span
                        v-if="isOpening(item)"
                        class="row-spinner"
                        role="status"
                        aria-label="正在打开"
                      />
                      <component
                        v-else
                        :is="iconFor(item)"
                        class="row-icon"
                        :class="{ 'link-broken': item.linkBroken }"
                      />
                      <span class="row-name" :title="rowTitle(item)">
                        <MarqueeText class="row-name-text" mode="hover" :speed="30">
                          <HighlightText :text="item.name" :query="query" />
                        </MarqueeText>
                        <span
                          v-if="item.fileType === 'symlink'"
                          class="link-target"
                          :class="{ danger: item.linkBroken }"
                          >=&gt;
                          <HighlightText :text="item.linkTarget || '未知'" :query="query" />（{{
                            linkTypeLabel(item)
                          }}）</span
                        >
                      </span>
                      <span v-if="item.hardLink" class="tag" title="硬链接">硬链</span>
                    </div>
                  </div>
                  <div class="size-col">
                    {{ item.type === 'dir' || item.linkBroken ? '—' : formatSize(item.size) }}
                  </div>
                  <div
                    class="perm-col"
                    :title="`${item.modeText} · UID ${item.uid} · GID ${item.gid}`"
                  >
                    <div class="perm-inner">
                      <span class="perm-mode">{{ item.mode }}</span>
                      <span class="perm-owner">{{ item.uid }}:{{ item.gid }}</span>
                    </div>
                  </div>
                  <div class="time-col" :title="formatFullTime(item.mtime)">
                    {{ relativeTime(item.mtime) }}
                  </div>
                  <div class="more-col" @click.stop>
                    <NDropdown
                      trigger="click"
                      size="small"
                      :options="menuOptions(item)"
                      @select="(key: string | number) => onMenuSelect(item, key)"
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

        <footer class="fm-foot">
          <button type="button" class="path-text" title="复制路径" @click="copyCurrentPath">
            {{ path }}
          </button>
          <span>
            {{ busy ? '上传中…' : openingPath ? '正在打开…' : `${totalCount} 项` }}
            <template v-if="query.trim() && totalCount !== items.length">
              （共 {{ items.length }} 项）
            </template>
          </span>
        </footer>
      </div>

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
        :show="nameModal.show"
        :title="
          nameModal.mode === 'rename'
            ? '重命名'
            : nameModal.mode === 'dir'
              ? '新建目录'
              : '新建文件'
        "
        width="sm"
        close-on-esc
        @mask-click="confirmNameMask"
        @esc="closeNameNow"
        @update:show="(value) => !value && closeNameNow()"
      >
        <NForm label-placement="top" size="small">
          <FormField :label="nameModal.mode === 'dir' ? '目录名称' : '文件名称'" required>
            <NInput
              v-model:value="nameModal.name"
              :placeholder="nameModal.mode === 'dir' ? '目录名称' : '文件名称'"
            />
          </FormField>
        </NForm>
        <template #footer>
          <FormActions :loading="nameModal.saving" @cancel="closeNameNow" @submit="saveName" />
        </template>
      </FormDialog>

      <FormDialog
        :show="zipOpen"
        title="压缩包 (ZIP)"
        width="sm"
        @mask-click="confirmZipMask"
        @esc="closeZipNow"
        @update:show="(value) => !value && closeZipNow()"
      >
        <NForm label-placement="top" size="small">
          <FormField label="压缩包名称" required>
            <NInput v-model:value="zipName" placeholder="压缩包名称，例如 photos.zip" />
          </FormField>
          <p class="form-tip">同名压缩包会自动重命名，例如 photos (2).zip。</p>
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
        :show="permOpen"
        title="权限与所属"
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
          <p class="form-tip">修改权限和所属由远端服务器上的 SSH 账号权限决定。</p>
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

      <div v-if="editor.show" class="fm-editor-overlay">
        <SshFileEditor
          :path="editor.path"
          :title="editor.name"
          :content="editor.content"
          :ext="editorExt"
          :dirty="editorDirty"
          :saving="editor.saving"
          @update="(value: string) => (editor.content = value)"
          @save="saveEditor"
          @close="closeEditor"
        />
      </div>

      <input ref="fileInput" type="file" multiple hidden @change="onFileChange" />
      <input
        ref="folderInput"
        type="file"
        webkitdirectory
        multiple
        hidden
        @change="onFolderChange"
      />
    </section>
  </div>
</template>

<style scoped>
.fm-overlay {
  position: absolute;
  inset: 0;
  z-index: 40;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 0.75rem;
  background: rgba(2, 6, 16, 0.42);
  container: fm-overlay / inline-size;
}

.fm-panel {
  position: relative;
  display: flex;
  flex-direction: column;
  width: min(96%, 64rem);
  height: min(92%, 52rem);
  overflow: hidden;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.75rem;
  box-shadow: var(--h-shadow-strong);
}

.fm-progress {
  position: relative;
  z-index: 60;
  height: 0;
}

.fm-titlebar {
  display: flex;
  flex-shrink: 0;
  gap: 0.5rem;
  align-items: center;
  height: 2.5rem;
  padding: 0 0.75rem;
  border-bottom: 1px solid var(--h-border);
}

.fm-title {
  flex-shrink: 0;
  font-size: 0.8125rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.fm-title em {
  font-size: 0.6875rem;
  font-style: normal;
  font-weight: 400;
  color: var(--h-text-dim);
}

.fm-close {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
  margin-left: auto;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.fm-close:hover {
  color: var(--h-danger);
  background: var(--h-hover);
}

.fm-editor-overlay {
  position: absolute;
  inset: 0;
  z-index: 10;
  display: flex;
  flex-direction: column;
  background: var(--h-surface);
}

.fm-editor-overlay > * {
  flex: 1;
  min-height: 0;
}

.fm {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
  padding: 0 0.75rem 0.5rem;
  container: fm / inline-size;
}

.fm-head {
  display: flex;
  flex-shrink: 0;
  flex-wrap: wrap;
  gap: 0.375rem;
  align-items: center;
  min-height: 2.5rem;
  padding-bottom: 0.25rem;
  border-bottom: 1px solid var(--h-border);
}

.fm-path {
  display: flex;
  flex: 1;
  gap: 0.25rem;
  align-items: center;
  min-width: 0;
  min-height: 1.75rem;
}

.fm-actions {
  display: flex;
  flex-shrink: 0;
  gap: 0.25rem;
  align-items: center;
}

.crumb {
  display: flex;
  flex: 1;
  gap: 0.125rem;
  align-items: center;
  height: 1.75rem;
  min-width: 0;
  overflow: hidden;
}

.crumb-item {
  display: inline-flex;
  flex: 0 1 auto;
  align-items: center;
  height: 1.5rem;
  min-width: 2.25rem;
  max-width: 12rem;
  padding: 0 0.375rem;
  overflow: hidden;
  font-family: inherit;
  font-size: 0.75rem;
  line-height: 1;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.3125rem;
}

.crumb-item:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.crumb-item.current {
  min-width: 2.25rem;
  max-width: 16rem;
  color: var(--h-text-strong);
  font-weight: 500;
}

.crumb-more {
  flex: none;
  min-width: 1.375rem;
  max-width: 1.375rem;
  padding: 0;
  text-align: center;
}

.crumb-sep {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  opacity: 0.6;
}

.fm-subbar {
  display: flex;
  flex-shrink: 0;
  gap: 0.5rem;
  align-items: center;
  padding: 0.375rem 0;
  border-bottom: 1px solid var(--h-border);
}

.fm-search {
  flex: 1 1 14rem;
  min-width: 0;
}

.fm-list-wrap {
  position: relative;
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
}

/* 列表由 NVirtualList 自己滚动，外层只负责排版 */
.fm-list {
  position: relative;
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
  overflow: hidden;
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
  padding-right: var(--h-scrollbar-track);
  background: var(--h-surface);
  border-bottom: 1px solid var(--h-border);
}

.list-head > div {
  box-sizing: border-box;
  min-width: 0;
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

/* 大小 / 权限 / 时间 / 操作列内容都短，收紧左右留白，和文件管理器保持一致 */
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

.list-head .name-col,
.list-head .size-col,
.list-head .time-col {
  cursor: pointer;
}

.list-head .more-col {
  cursor: default;
}

.list-virtual {
  --h-vl-padding-x: 0px;
  flex: 1;
  min-height: 0;
}

.list-row {
  box-sizing: border-box;
  height: var(--fm-row-height, 2.25rem);
  cursor: pointer;
  border-bottom: 1px solid color-mix(in oklab, var(--h-border) 55%, transparent);
}

.list-row > div {
  box-sizing: border-box;
  min-width: 0;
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

.list-row.is-opening {
  cursor: progress;
}

.list-row.is-opening .row-name {
  color: var(--h-text-dim);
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

.row-icon.link-broken {
  color: var(--h-danger);
}

.row-spinner {
  flex-shrink: 0;
  box-sizing: border-box;
  width: 0.875rem;
  height: 0.875rem;
  border: 2px solid color-mix(in oklab, var(--h-primary) 26%, transparent);
  border-top-color: var(--h-primary);
  border-radius: 50%;
  animation: row-spin 0.7s linear infinite;
}

@keyframes row-spin {
  to {
    transform: rotate(360deg);
  }
}

@media (prefers-reduced-motion: reduce) {
  .row-spinner {
    animation: none;
    opacity: 0.75;
  }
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

.row-name .row-name-text {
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

.sort {
  margin-left: 0.125rem;
  color: var(--h-primary);
}

.size-col {
  width: 3rem;
  white-space: nowrap;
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

.time-col {
  width: 3.5rem;
  white-space: nowrap;
}

/* 次要列字号比文件名小一档：表头 10px、内容 9px */
.list-head > .size-col,
.list-head > .perm-col,
.list-head > .time-col {
  font-size: 0.625rem;
}

.list-row > .size-col,
.list-row > .perm-col,
.list-row > .time-col {
  font-size: 0.5625rem;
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

.fm-hint {
  padding: 1.5rem;
  margin: 0;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  text-align: center;
}

.fm-hint.error {
  color: var(--h-danger);
}

.fm-foot {
  display: flex;
  flex-shrink: 0;
  gap: 0.5rem;
  align-items: center;
  padding-top: 0.375rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  border-top: 1px solid var(--h-border);
}

.path-text {
  flex: 1;
  min-width: 0;
  padding: 0;
  overflow: hidden;
  font-family: inherit;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  text-align: left;
  white-space: nowrap;
  text-overflow: ellipsis;
  cursor: pointer;
  background: transparent;
  border: 0;
}

.path-text:hover {
  color: var(--h-primary);
}

.transfer-hint {
  margin: 0.5rem 0 0;
  font-size: 0.65rem;
  color: var(--h-text-dim);
}

/* 与文件管理器窗口一致的响应式规则 */
@container fm (max-width: 42rem) {
  .fm-head {
    row-gap: 0.375rem;
  }

  .fm-path {
    flex: 1 1 100%;
  }

  .fm-actions {
    justify-content: flex-end;
    width: 100%;
  }

  .list-head,
  .list-row {
    grid-template-columns: 2rem minmax(0, 1fr) 3rem 3.5rem 2.25rem;
  }

  .perm-col {
    display: none;
  }
}

@container fm (max-width: 32rem) {
  .fm {
    padding-right: 0.5rem;
    padding-left: 0.5rem;
  }
}

@container fm-overlay (max-width: 40rem) {
  .fm-panel {
    width: calc(100% + 1.5rem);
    height: calc(100% + 1.5rem);
    margin: -0.75rem;
    border: 0;
    border-radius: 0;
  }
}
.list-row.drop-target {
  background: var(--h-primary-soft);
  outline: 1px dashed var(--h-primary);
  outline-offset: -1px;
}

.fm-drop-mask {
  position: absolute;
  inset: 0;
  z-index: 25;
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
  border-radius: 0.75rem;
}

.fm-drop-icon {
  font-size: 2rem;
}

.form-tip {
  margin: 0;
  font-size: 0.625rem;
  line-height: 1.6;
  color: var(--h-text-dim);
}

.perm-row {
  display: flex;
  gap: 0.5rem;
}

.perm-row > * {
  flex: 1;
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
  font-size: 0.75rem;
  font-weight: 500;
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
</style>
