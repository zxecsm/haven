<script setup lang="ts">
import IconArrowLeft from '~icons/lucide/arrow-left';
import IconArrowRight from '~icons/lucide/arrow-right';
import IconArrowUp from '~icons/lucide/arrow-up';
import IconChevronRight from '~icons/lucide/chevron-right';
import IconEllipsis from '~icons/lucide/ellipsis';
import IconFilePlus from '~icons/lucide/file-plus';
import IconFolderPlus from '~icons/lucide/folder-plus';
import IconRefreshCw from '~icons/lucide/refresh-cw';
import IconSearch from '~icons/lucide/search';
import IconUpload from '~icons/lucide/upload';
import IconX from '~icons/lucide/x';
import { NButton, NDropdown, NForm, NInput, useMessage, type DropdownOption } from 'naive-ui';
import { useElementSize, useStorage } from '@vueuse/core';
import { isTouchPointer } from '@/composables/useTouchDrag';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { useDirtyForm } from '@/composables/useDirtyForm';
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue';

import { sshApi } from '@/api/ssh';
import CatEmpty from '@/components/CatEmpty.vue';
import HighlightText from '@/components/HighlightText.vue';
import ListSkeleton from '@/components/ListSkeleton.vue';
import SearchInput from '@/components/SearchInput.vue';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';
import MarqueeText from '@/components/ui/MarqueeText.vue';
import SelectionBar from '@/components/SelectionBar.vue';
import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import TopProgress from '@/components/TopProgress.vue';
import type { SshRemoteItem } from '@/types/api';
import { dangerOption, dividerOption } from '@/utils/dropdown';
import { resolveLongPressSelectAction } from '@/utils/longPress';
import { formatFullTime, formatRelativeTime } from '@/utils/relativeTime';
import { scrollListToTop } from '@/utils/scroll';
import { useUploadStore } from '@/uploads/queue';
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
const uploads = useUploadStore();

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
let openSeq = 0;
let openRequestSeq = 0;

const sortKey = ref<'name' | 'time' | 'size'>('name');
const sortDesc = ref(false);

const query = ref('');
/** 搜索栏是否展开：默认收起，点工具栏的搜索按钮才显示 */
const searchOpen = ref(false);
const searchInputRef = ref<{ focus: () => void }>();
const page = ref(1);
const pageSize = useStorage('haven:ssh:sftpPageSize', 100);

const selected = ref<Set<string>>(new Set());
const selectionAnchor = ref<string | null>(null);

const filteredItems = computed(() => {
  const keyword = query.value.trim().toLowerCase();
  if (!keyword) return items.value;
  return items.value.filter(
    (item) =>
      item.name.toLowerCase().includes(keyword) || item.linkTarget?.toLowerCase().includes(keyword),
  );
});

const sortedItems = computed(() => {
  const list = [...filteredItems.value];
  list.sort((a, b) => {
    if (a.type !== b.type) return a.type === 'dir' ? -1 : 1;
    let result = 0;
    if (sortKey.value === 'name') result = a.name.localeCompare(b.name, 'zh-CN');
    else if (sortKey.value === 'size') result = a.size - b.size;
    else result = a.mtime - b.mtime;
    return sortDesc.value ? -result : result;
  });
  return list;
});

const totalCount = computed(() => filteredItems.value.length);
const totalPages = computed(() => Math.max(1, Math.ceil(totalCount.value / pageSize.value)));
const pagedItems = computed(() => {
  const start = (page.value - 1) * pageSize.value;
  return sortedItems.value.slice(start, start + pageSize.value);
});

const allPageSelected = computed(
  () =>
    pagedItems.value.length > 0 && pagedItems.value.every((item) => selected.value.has(item.name)),
);

watch([query, sortKey, sortDesc, pageSize], () => {
  page.value = 1;
  scrollListToTop(listRef.value);
});

// 切换到其他目录时退出搜索，避免旧关键词留在搜索框并筛选新目录
watch(path, () => {
  page.value = 1;
  if (query.value) query.value = '';
  searchOpen.value = false;
});

/** 展开搜索栏并聚焦输入框；已展开时再次触发只聚焦 */
function openSearch(): void {
  searchOpen.value = true;
  void nextTick(() => searchInputRef.value?.focus());
}

/** 收起搜索栏：清空关键词并恢复完整列表 */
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

watch(totalPages, (total) => {
  if (page.value > total) page.value = total;
});

watch([page, pageSize, query, sortKey, sortDesc], () => {
  selected.value = new Set();
  selectionAnchor.value = null;
});

function changePage(next: number): void {
  page.value = next;
  scrollListToTop(listRef.value);
}

function changePageSize(next: number): void {
  pageSize.value = next;
  scrollListToTop(listRef.value);
}

const breadcrumbs = computed(() => {
  if (path.value === '/') return [{ name: '/', path: '/' }];
  const parts = path.value.split('/').filter(Boolean);
  const list = [{ name: '/', path: '/' }];
  let current = '';
  for (const part of parts) {
    current += `/${part}`;
    list.push({ name: part, path: current });
  }
  return list;
});

const HIDDEN_CRUMB = '__hidden_crumb__';
const crumbsRef = ref<HTMLElement>();
const listRef = ref<HTMLElement>();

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

function currentScrollTop(): number {
  return listRef.value?.scrollTop ?? 0;
}

function restoreScroll(top: number): void {
  const el = listRef.value;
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
    label: crumb.name === '/' ? '根目录' : crumb.name,
  })),
);

function parentOf(target: string): string {
  if (target === '/') return '/';
  const index = target.lastIndexOf('/');
  return index <= 0 ? '/' : target.slice(0, index);
}

function joinPath(base: string, name: string): string {
  return `${base.replace(/\/$/, '')}/${name}`;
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
      // 请求返回前已关闭或切换了主机，立即释放刚创建的会话。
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
  if (sessionId.value) {
    const id = sessionId.value;
    sessionId.value = '';
    void sshApi.closeSftpSession(id).catch(() => undefined);
  }
  items.value = [];
  selected.value = new Set();
  selectionAnchor.value = null;
  editor.show = false;
  moveModal.show = false;
  permModal.show = false;
  jumpModal.show = false;
  if (emitUpdate) emit('update:show', false);
}

function hasPendingWork(): boolean {
  return (editor.show && editorDirty.value) || busy.value;
}

function closeManager(): void {
  if (editor.show && editorDirty.value) {
    const extra = busy.value ? '文件管理器中还有上传任务进行中。' : '';
    dialog.warning({
      title: '关闭文件管理',
      content: `编辑器中的修改尚未保存，关闭后会丢失。${extra}`,
      positiveText: '仍然关闭',
      negativeText: '继续编辑',
      onPositiveClick: async () => {
        await close();
      },
    });
    return;
  }
  if (busy.value) {
    dialog.warning({
      title: '关闭文件管理',
      content: '还有上传任务进行中，关闭文件管理会中断上传，确定关闭吗？',
      positiveText: '仍然关闭',
      negativeText: '取消',
      onPositiveClick: async () => {
        await close();
      },
    });
    return;
  }
  void close();
}

/** 每次打开文件管理器都恢复初始状态，避免带入上次的搜索、排序、选中项或弹窗 */
function resetForOpen(): void {
  cancelOpening();
  loadSeq += 1;
  scrollMemory.clear();
  history.value = [];
  historyIndex.value = -1;
  query.value = '';
  searchOpen.value = false;
  page.value = 1;
  sortKey.value = 'name';
  sortDesc.value = false;
  selected.value = new Set();
  selectionAnchor.value = null;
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
  moveModal.show = false;
  moveModal.target = null;
  moveModal.targetDir = '/';
  moveModal.mode = 'move';
  moveModal.saving = false;
  permModal.show = false;
  permModal.target = null;
  permModal.mode = '';
  permModal.saving = false;
  jumpModal.show = false;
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
});

onBeforeUnmount(() => {
  window.removeEventListener('pagehide', closeOnPageHide);
  window.removeEventListener('beforeunload', closeOnPageHide);
  closeOnPageHide();
  void close(false);
});

/* -------------------------------- 排序 -------------------------------- */

function setSort(key: 'name' | 'time' | 'size'): void {
  if (sortKey.value === key) sortDesc.value = !sortDesc.value;
  else {
    sortKey.value = key;
    sortDesc.value = false;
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

function removeItem(item: SshRemoteItem): void {
  dialog.warning({
    title: '删除文件',
    content: `确认删除「${item.name}」？目录会递归删除。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await sshApi.sftpDelete(sessionId.value, [joinPath(path.value, item.name)]);
        await load();
      } catch (err) {
        message.error((err as Error).message);
      }
    },
  });
}

function toggleSelect(name: string, shiftKey = false): void {
  if (shiftKey && selectionAnchor.value) {
    const names = pagedItems.value.map((item) => item.name);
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
  if (allPageSelected.value) {
    selected.value = new Set();
    return;
  }
  selected.value = new Set(pagedItems.value.map((item) => item.name));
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

function menuOptions(item: SshRemoteItem): DropdownOption[] {
  const options: DropdownOption[] = [];
  if (item.type === 'file' && !item.linkBroken) {
    options.push({ label: '下载', key: 'download' });
    options.push({ label: '下载为 ZIP', key: 'download-zip' });
  } else if (item.type === 'dir') {
    options.push({ label: '下载为 ZIP', key: 'download-zip' });
  }
  options.push({ label: '重命名', key: 'rename' });
  options.push({ label: '移动到…', key: 'move' });
  options.push({ label: '复制到…', key: 'copy' });
  options.push({ label: '修改权限…', key: 'chmod' });
  options.push(dividerOption('divider'));
  options.push(dangerOption('删除', 'delete'));
  return options;
}

function onMenuSelect(item: SshRemoteItem, key: string | number): void {
  if (key === 'download') download(item);
  else if (key === 'download-zip') downloadZip(item);
  else if (key === 'rename') openRename(item);
  else if (key === 'move') openTransferModal(item, 'move');
  else if (key === 'copy') openTransferModal(item, 'copy');
  else if (key === 'chmod') openPermModal(item);
  else if (key === 'delete') removeItem(item);
}

function openTransferModal(item: SshRemoteItem, mode: 'move' | 'copy'): void {
  moveModal.mode = mode;
  moveModal.target = item;
  moveModal.targetDir = path.value;
  moveModal.saving = false;
  moveModal.show = true;
}

async function saveTransfer(): Promise<void> {
  if (moveModal.saving || !moveModal.target) return;
  const targetDir = moveModal.targetDir.trim() || '/';
  const source = joinPath(path.value, moveModal.target.name);
  moveModal.saving = true;
  try {
    if (moveModal.mode === 'move') {
      await sshApi.sftpMove(sessionId.value, source, targetDir);
      message.success('已移动');
    } else {
      await sshApi.sftpCopy(sessionId.value, source, targetDir);
      message.success('已复制');
    }
    moveModal.show = false;
    await load();
  } catch (err) {
    message.error((err as Error).message);
  } finally {
    moveModal.saving = false;
  }
}

function openPermModal(item: SshRemoteItem): void {
  permModal.target = item;
  permModal.mode = item.mode;
  permModal.saving = false;
  permModal.show = true;
}

async function savePerm(): Promise<void> {
  if (permModal.saving || !permModal.target) return;
  const mode = permModal.mode.trim();
  if (!/^[0-7]{3,4}$/.test(mode)) {
    message.warning('权限格式应为 3-4 位八进制数字，例如 644 或 0755');
    return;
  }
  permModal.saving = true;
  try {
    await sshApi.sftpChmod(sessionId.value, joinPath(path.value, permModal.target.name), mode);
    permModal.show = false;
    await load();
  } catch (err) {
    message.error((err as Error).message);
  } finally {
    permModal.saving = false;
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
      try {
        await sshApi.sftpDelete(
          sessionId.value,
          names.map((name) => joinPath(path.value, name)),
        );
        selectionAnchor.value = null;
      } catch (err) {
        message.error((err as Error).message);
      } finally {
        await load();
      }
    },
  });
}

/* -------------------------------- 上传/下载 -------------------------------- */

function pickUpload(): void {
  fileInput.value?.click();
}

async function onUpload(event: Event): Promise<void> {
  const input = event.target as HTMLInputElement;
  const files = [...(input.files ?? [])];
  input.value = '';
  await uploadFiles(files);
}

function confirmUploadOverwrite(files: File[]): Promise<boolean> {
  const existing = new Set(items.value.map((item) => item.name));
  const conflicts = files.filter((file) => existing.has(file.name));
  if (conflicts.length === 0) return Promise.resolve(true);
  return new Promise((resolve) => {
    let settled = false;
    const finish = (value: boolean) => {
      if (settled) return;
      settled = true;
      resolve(value);
    };
    const names = conflicts
      .slice(0, 3)
      .map((file) => file.name)
      .join('、');
    const suffix = conflicts.length > 3 ? ` 等 ${conflicts.length} 个` : '';
    dialog.warning({
      title: '覆盖同名文件',
      content: `当前目录已存在 ${names}${suffix}，继续上传会覆盖原文件，是否继续？`,
      positiveText: '覆盖并上传',
      negativeText: '取消',
      onPositiveClick: () => finish(true),
      onNegativeClick: () => finish(false),
      onClose: () => finish(false),
      onMaskClick: () => finish(false),
    });
  });
}

async function uploadFiles(files: File[]): Promise<void> {
  if (files.length === 0) return;
  if (!(await confirmUploadOverwrite(files))) return;

  busy.value = true;
  try {
    const started = files.map((file) =>
      uploads.enqueue({
        target: 'sftp',
        file,
        meta: { sessionId: sessionId.value, path: path.value },
        onSuccess: () => {
          void load(path.value, { keepOpening: true });
        },
      }),
    );

    const outcomes = await Promise.all(started.map((item) => item.done));
    const done = outcomes.filter((outcome) => outcome.ok).length;
    const canceled = outcomes.filter((outcome) => outcome.canceled).length;
    const errors = outcomes
      .map((outcome) => outcome.error?.message)
      .filter((text): text is string => Boolean(text));

    if (done > 0) message.success(`已上传 ${done} 个文件`);
    if (canceled > 0) message.info(`已取消 ${canceled} 个上传`);
    if (errors.length > 0) message.error(errors.slice(0, 2).join('；'));
  } finally {
    busy.value = false;
  }
}

function onDrop(event: DragEvent): void {
  const files = [...(event.dataTransfer?.files ?? [])];
  if (files.length > 0) void uploadFiles(files);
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

function downloadZip(item: SshRemoteItem): void {
  const url = sshApi.sftpDownloadZipUrl(sessionId.value, joinPath(path.value, item.name));
  const link = document.createElement('a');
  link.href = url;
  link.download = `${item.name}.zip`;
  document.body.appendChild(link);
  link.click();
  link.remove();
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

const moveModal = reactive({
  show: false,
  mode: 'move' as 'move' | 'copy',
  target: null as SshRemoteItem | null,
  targetDir: '/',
  saving: false,
});

const permModal = reactive({
  show: false,
  target: null as SshRemoteItem | null,
  mode: '',
  saving: false,
});

const jumpModal = reactive({
  show: false,
  path: '/',
});

function openJumpPath(): void {
  jumpModal.path = path.value;
  jumpModal.show = true;
}

function saveJumpPath(): void {
  const target = jumpModal.path.trim();
  if (!target) {
    message.warning('请输入目标路径');
    return;
  }
  jumpModal.show = false;
  if (target === path.value) void load();
  else navigate(target);
}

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
  // 以发出请求时的内容作为已保存基线，保存期间继续输入时仍会保持未保存状态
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

async function copyPath(): Promise<void> {
  try {
    await navigator.clipboard.writeText(path.value);
    message.success('路径已复制');
  } catch {
    message.error('复制失败');
  }
}

defineExpose({ hasPendingWork });
</script>

<template>
  <div v-if="show" class="fm-overlay">
    <section class="fm-panel">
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

            <div ref="crumbsRef" class="crumb">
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
                  {{ crumb.name === '/' ? '根目录' : crumb.name }}
                </button>
              </template>
            </div>
            <NButton
              class="h-icon-btn"
              quaternary
              size="tiny"
              title="跳转到指定路径"
              aria-label="跳转到指定路径"
              @click="openJumpPath"
            >
              转到
            </NButton>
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
              title="上传文件"
              aria-label="上传文件"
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
          </div>
        </header>

        <!-- 搜索栏：默认收起，点工具栏搜索按钮展开；收起时清空关键词 -->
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
          :all-selected="allPageSelected"
          @toggle-all="toggleSelectAll"
          @clear="clearSelection"
        >
          <NButton size="tiny" type="error" ghost @click="deleteSelected">删除选中</NButton>
        </SelectionBar>

        <div
          class="fm-list-wrap"
          data-long-press-always
          :data-long-press-select="selected.size > 0 ? '' : undefined"
          @dragover.prevent
          @drop.prevent="onDrop"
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

          <div v-else ref="listRef" class="fm-list">
            <table class="list">
              <thead>
                <tr>
                  <th class="check-col">
                    <SelectionCheck
                      :checked="allPageSelected"
                      :indeterminate="selected.size > 0 && !allPageSelected"
                      label="全选当前页"
                      @pick="toggleSelectAll"
                    />
                  </th>
                  <th class="name-col" @click="setSort('name')">
                    名称
                    <span v-if="sortKey === 'name'" class="sort">{{ sortDesc ? '↓' : '↑' }}</span>
                  </th>
                  <th class="size-col" @click="setSort('size')">
                    大小
                    <span v-if="sortKey === 'size'" class="sort">{{ sortDesc ? '↓' : '↑' }}</span>
                  </th>
                  <th class="perm-col">权限 / 所属</th>
                  <th class="time-col" @click="setSort('time')">
                    更新时间
                    <span v-if="sortKey === 'time'" class="sort">{{ sortDesc ? '↓' : '↑' }}</span>
                  </th>
                  <th class="more-col"></th>
                </tr>
              </thead>
              <tbody>
                <tr
                  v-for="item in pagedItems"
                  :key="item.name"
                  :class="{
                    selected: selected.has(item.name),
                    'is-opening': isOpening(item),
                  }"
                  :aria-busy="isOpening(item) || undefined"
                  v-long-press="() => onRowLongPress(item)"
                  @click="onRowClick(item, $event)"
                >
                  <td class="check-col">
                    <SelectionCheck
                      :checked="selected.has(item.name)"
                      :label="`选择 ${item.name}`"
                      @pick="onCheckboxClick(item.name, $event)"
                    />
                  </td>
                  <td class="name-col">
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
                        <span class="row-mobile-meta">
                          {{
                            item.linkBroken
                              ? '失效链接'
                              : item.type === 'dir'
                                ? '文件夹'
                                : formatSize(item.size)
                          }}
                          · {{ relativeTime(item.mtime) }}
                        </span>
                      </span>
                      <span v-if="item.hardLink" class="tag" title="硬链接">硬链</span>
                    </div>
                  </td>
                  <td class="size-col">
                    {{ item.type === 'dir' || item.linkBroken ? '—' : formatSize(item.size) }}
                  </td>
                  <td
                    class="perm-col"
                    :title="`${item.modeText} · UID ${item.uid} · GID ${item.gid}`"
                  >
                    <div class="perm-inner">
                      <span class="perm-mode">{{ item.mode }}</span>
                      <span class="perm-owner">{{ item.uid }}:{{ item.gid }}</span>
                    </div>
                  </td>
                  <td class="time-col" :title="formatFullTime(item.mtime)">
                    {{ relativeTime(item.mtime) }}
                  </td>
                  <td class="more-col" @click.stop>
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
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </div>

        <footer class="fm-foot">
          <button type="button" class="path-text" title="复制路径" @click="copyPath">
            {{ path }}
          </button>
          <div v-if="totalPages > 1 || totalCount > 0" class="fm-pager">
            <NButton
              size="tiny"
              quaternary
              :disabled="page <= 1"
              title="上一页"
              @click="changePage(page - 1)"
            >
              ‹
            </NButton>
            <span>{{ page }} / {{ totalPages }}</span>
            <NButton
              size="tiny"
              quaternary
              :disabled="page >= totalPages"
              title="下一页"
              @click="changePage(page + 1)"
            >
              ›
            </NButton>
            <NButton
              size="tiny"
              quaternary
              title="切换每页条数"
              @click="changePageSize(pageSize === 100 ? 50 : pageSize === 50 ? 200 : 100)"
            >
              {{ pageSize }}/页
            </NButton>
          </div>
          <span>
            {{ busy ? '上传中…' : openingPath ? '正在打开…' : `${totalCount} 项` }}
            <template v-if="query.trim() && totalCount !== items.length">
              （共 {{ items.length }} 项）
            </template>
          </span>
        </footer>
      </div>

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
        :show="jumpModal.show"
        title="跳转到路径"
        width="sm"
        close-on-esc
        @mask-click="jumpModal.show = false"
        @esc="jumpModal.show = false"
        @update:show="(value) => !value && (jumpModal.show = false)"
      >
        <NForm label-placement="top" size="small">
          <FormField label="目录路径" required>
            <NInput
              v-model:value="jumpModal.path"
              placeholder="/home/user"
              @keydown.enter.prevent="saveJumpPath"
            />
          </FormField>
        </NForm>
        <template #footer>
          <FormActions @cancel="jumpModal.show = false" @submit="saveJumpPath" />
        </template>
      </FormDialog>

      <FormDialog
        :show="moveModal.show"
        :title="moveModal.mode === 'move' ? '移动到' : '复制到'"
        width="sm"
        close-on-esc
        @mask-click="moveModal.show = false"
        @esc="moveModal.show = false"
        @update:show="(value) => !value && (moveModal.show = false)"
      >
        <NForm label-placement="top" size="small">
          <FormField label="目标目录" required>
            <NInput
              v-model:value="moveModal.targetDir"
              placeholder="/home/user"
              @keydown.enter.prevent="saveTransfer"
            />
          </FormField>
          <p class="transfer-hint">
            将{{ moveModal.mode === 'move' ? '移动' : '复制' }}「{{
              moveModal.target?.name
            }}」到该目录。
          </p>
        </NForm>
        <template #footer>
          <FormActions
            :loading="moveModal.saving"
            @cancel="moveModal.show = false"
            @submit="saveTransfer"
          />
        </template>
      </FormDialog>

      <FormDialog
        :show="permModal.show"
        title="修改权限"
        width="sm"
        close-on-esc
        @mask-click="permModal.show = false"
        @esc="permModal.show = false"
        @update:show="(value) => !value && (permModal.show = false)"
      >
        <NForm label-placement="top" size="small">
          <FormField label="权限位（八进制）" required>
            <NInput
              v-model:value="permModal.mode"
              placeholder="644"
              maxlength="4"
              @keydown.enter.prevent="savePerm"
            />
          </FormField>
          <p class="transfer-hint">
            「{{ permModal.target?.name }}」当前权限 {{ permModal.target?.mode }}，例如
            644、755、0755。
          </p>
        </NForm>
        <template #footer>
          <FormActions
            :loading="permModal.saving"
            @cancel="permModal.show = false"
            @submit="savePerm"
          />
        </template>
      </FormDialog>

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

      <input ref="fileInput" type="file" multiple hidden @change="onUpload" />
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

.fm-pager {
  flex-shrink: 0;
  border-top: 1px solid var(--h-border);
}

.fm-list-wrap {
  position: relative;
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
}

.fm-list {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
}

/* 与文件管理器窗口保持同一套列表样式 */
.list {
  width: 100%;
  border-collapse: collapse;
  font-size: 0.75rem;
}

.list th {
  position: sticky;
  top: 0;
  z-index: 1;
  padding: 0.4375rem 0.5rem;
  font-weight: 500;
  color: var(--h-text-dim);
  text-align: left;
  cursor: pointer;
  background: var(--h-surface);
  border-bottom: 1px solid var(--h-border);
}

.list th.more-col {
  cursor: default;
}

.list td {
  padding: 0.375rem 0.5rem;
  color: var(--h-text-dim);
  vertical-align: middle;
  border-bottom: 1px solid color-mix(in oklab, var(--h-border) 55%, transparent);
}

/* 只有文件名用正文颜色，其余次要列（大小 / 权限 / 所属 / 时间）更淡 */
.list td.name-col {
  color: var(--h-text);
}

.list tbody tr {
  height: 2.25rem;
  cursor: pointer;
}

.list tbody tr:hover {
  background: var(--h-hover);
}

.list tbody tr.selected {
  background: var(--h-primary-soft);
}

.list tbody tr.is-opening {
  cursor: progress;
}

.list tbody tr.is-opening .row-name {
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
  width: 100%;
  min-width: 0;
  max-width: 0;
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
  width: 0.9375rem;
  height: 0.9375rem;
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
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  line-height: 1.4;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.row-name .row-name-text {
  display: inline-flex;
  max-width: 100%;
  vertical-align: bottom;
}

.link-target {
  padding-left: 0.5rem;
  color: var(--h-warning);
  word-break: break-all;
}

.link-target.danger {
  color: var(--h-danger);
}

.row-mobile-meta {
  display: none;
  overflow: hidden;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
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
  width: 4rem;
  white-space: nowrap;
}

.perm-col {
  width: 4.25rem;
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
  width: 4.25rem;
  white-space: nowrap;
}

/* 次要列字号比文件名小一档：表头 10px、内容 9px */
.list th.size-col,
.list th.perm-col,
.list th.time-col {
  font-size: 0.625rem;
}

.list td.size-col,
.list td.perm-col,
.list td.time-col {
  font-size: 0.5625rem;
}

.more-col {
  width: 2.75rem;
  text-align: right;
  cursor: default;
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

.fm-pager {
  display: flex;
  flex-shrink: 0;
  gap: 0.25rem;
  align-items: center;
  white-space: nowrap;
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

  .perm-col {
    display: none;
  }
}

@container fm (max-width: 32rem) {
  .fm {
    padding-right: 0.5rem;
    padding-left: 0.5rem;
  }

  .size-col,
  .time-col {
    display: none;
  }

  .row-mobile-meta {
    display: block;
  }

  .row-name {
    line-height: 1.35;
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
</style>
