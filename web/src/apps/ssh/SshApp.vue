<script setup lang="ts">
import '@xterm/xterm/css/xterm.css';

import { FitAddon } from '@xterm/addon-fit';
import { WebLinksAddon } from '@xterm/addon-web-links';
import { Terminal } from '@xterm/xterm';
import { onKeyStroke, useDebounceFn, useElementSize, useResizeObserver } from '@vueuse/core';
import IconArrowDown from '~icons/lucide/arrow-down';
import IconArrowLeft from '~icons/lucide/arrow-left';
import IconArrowRight from '~icons/lucide/arrow-right';
import IconArrowUp from '~icons/lucide/arrow-up';
import IconClipboardCopy from '~icons/lucide/clipboard-copy';
import IconEllipsis from '~icons/lucide/ellipsis';
import IconEye from '~icons/lucide/eye';
import IconEyeOff from '~icons/lucide/eye-off';
import IconFolderOpen from '~icons/lucide/folder-open';
import IconFolderPlus from '~icons/lucide/folder-plus';
import IconHistory from '~icons/lucide/history';
import IconMaximize2 from '~icons/lucide/maximize-2';
import IconMinimize2 from '~icons/lucide/minimize-2';
import IconPanelLeft from '~icons/lucide/panel-left';
import IconPlus from '~icons/lucide/plus';
import IconRefreshCw from '~icons/lucide/refresh-cw';
import IconSend from '~icons/lucide/send';
import IconServer from '~icons/lucide/server';
import IconSearch from '~icons/lucide/search';
import IconX from '~icons/lucide/x';
import CatEmpty from '@/components/CatEmpty.vue';
import FolderSelect from '@/components/FolderSelect.vue';
import HighlightText from '@/components/HighlightText.vue';
import SearchInput from '@/components/SearchInput.vue';
import {
  NButton,
  NDropdown,
  NForm,
  NInput,
  NRadioButton,
  NRadioGroup,
  useMessage,
  type DropdownOption,
} from 'naive-ui';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { useDirtyForm } from '@/composables/useDirtyForm';
import { computed, inject, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue';

import { sshApi, type SshHostInput } from '@/api/ssh';
import ListSkeleton from '@/components/ListSkeleton.vue';
import TopProgress from '@/components/TopProgress.vue';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';
import MarqueeText from '@/components/ui/MarqueeText.vue';
import MultiSelectButton from '@/components/ui/MultiSelectButton.vue';
import SelectionBar from '@/components/SelectionBar.vue';
import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import { useSettingsStore } from '@/stores/settings';
import { useRealtimeStore } from '@/stores/realtime';
import { useAuthStore } from '@/stores/auth';
import type { SshExportConfig, SshGroup, SshHost, SshImportResult } from '@/types/api';
import { dangerOption, dividerOption } from '@/utils/dropdown';
import { APP_COMPACT_WIDTH } from '@/utils/layout';
import { windowCloseGuardKey } from '@/composables/windowCloseGuard';

import QuickCommandsBar from './QuickCommandsBar.vue';
import SshFileManager from './SshFileManager.vue';
import SshGroupNodeItem from './SshGroupNodeItem.vue';
import { buildSshTree, ungroupedHosts, type SshGroupNode } from './tree';

const message = useMessage();
const dialog = useSafeDialog();
const settings = useSettingsStore();
const realtime = useRealtimeStore();
const auth = useAuthStore();
const registerWindowGuard = inject(windowCloseGuardKey, null);
const sshHostLimit = computed(() => auth.runtimeLimits.sshHosts);
const sshGroupLimit = computed(() => auth.runtimeLimits.sshGroups);

/* ------------------------------- 主机树 ------------------------------- */

const groups = ref<SshGroup[]>([]);
const hosts = ref<SshHost[]>([]);
const loading = ref(false);
const initialLoading = computed(
  () => loading.value && hosts.value.length === 0 && groups.value.length === 0,
);
const refreshing = computed(
  () => loading.value && (hosts.value.length > 0 || groups.value.length > 0),
);
const expanded = reactive<Record<string, boolean>>({});

const tree = computed(() => buildSshTree(groups.value, hosts.value));
const loose = computed(() => ungroupedHosts(hosts.value));
const hostSearch = ref('');
const hostSearchDraft = ref('');

function applyHostSearch(): void {
  hostSearch.value = hostSearchDraft.value.trim();
}

function clearHostSearch(): void {
  hostSearchDraft.value = '';
  hostSearch.value = '';
}

function matchesHost(host: SshHost, keyword: string): boolean {
  return (
    host.title.toLowerCase().includes(keyword) ||
    host.host.toLowerCase().includes(keyword) ||
    host.username.toLowerCase().includes(keyword) ||
    String(host.port).includes(keyword)
  );
}

function filterTree(nodes: SshGroupNode[], keyword: string): SshGroupNode[] {
  const result: SshGroupNode[] = [];
  for (const node of nodes) {
    if (node.name.toLowerCase().includes(keyword)) {
      result.push(node);
      continue;
    }
    const children = filterTree(node.children, keyword);
    const hosts = node.hosts.filter((host) => matchesHost(host, keyword));
    if (hosts.length > 0 || children.length > 0) {
      result.push({ ...node, hosts, children });
    }
  }
  return result;
}

const filteredTree = computed(() => {
  const keyword = hostSearch.value.trim().toLowerCase();
  return keyword ? filterTree(tree.value, keyword) : tree.value;
});

const filteredLoose = computed(() => {
  const keyword = hostSearch.value.trim().toLowerCase();
  return keyword ? loose.value.filter((host) => matchesHost(host, keyword)) : loose.value;
});

/* ----------------------------- 主机树选择 / 拖拽 ----------------------------- */

type TreeItemKind = 'group' | 'host';

interface FlatTreeItem {
  kind: TreeItemKind;
  id: string;
}

interface TreeDragPayload {
  kind: TreeItemKind;
  ids: string[];
}

interface TreeDropTarget {
  kind: 'root' | 'group' | 'host';
  id: string;
  position: 'before' | 'after' | 'inside';
  groupId?: string | null;
  parentId?: string | null;
}

const treeRef = ref<HTMLElement>();
const selectedGroupId = ref<string | null>(null);
const selectedHostIds = ref<Set<string>>(new Set());
const treeAnchor = ref<string | null>(null);
const treeSelecting = ref(false);
const quickSelecting = ref(false);
const treeMoveTarget = ref('');
const treeMoving = ref(false);
const treeDrag = ref<TreeDragPayload | null>(null);
const treeDropTarget = ref<TreeDropTarget | null>(null);

const canDragTree = computed(() => !treeSelecting.value);
const selectedHostCount = computed(() => selectedHostIds.value.size);
const treeDropId = computed(() =>
  treeDropTarget.value && treeDropTarget.value.kind !== 'root' ? treeDropTarget.value.id : null,
);
const treeDropPosition = computed(() => treeDropTarget.value?.position ?? null);
const treeRootDrop = computed(() => treeDropTarget.value?.kind === 'root');

function flattenVisibleTree(nodes: SshGroupNode[], out: FlatTreeItem[]): void {
  for (const node of nodes) {
    out.push({ kind: 'group', id: node.id });
    if (!(expanded[node.id] ?? true)) continue;
    for (const host of node.hosts) out.push({ kind: 'host', id: host.id });
    flattenVisibleTree(node.children, out);
  }
}

const visibleTreeItems = computed<FlatTreeItem[]>(() => {
  const out: FlatTreeItem[] = [];
  flattenVisibleTree(filteredTree.value, out);
  for (const host of filteredLoose.value) out.push({ kind: 'host', id: host.id });
  return out;
});

const visibleHostIds = computed(() =>
  visibleTreeItems.value.filter((item) => item.kind === 'host').map((item) => item.id),
);

/** 按当前展示顺序收集选中的主机 ID，折叠隐藏的残留选中项追加在后面 */
function selectedOrderedHostIds(): string[] {
  const ordered = visibleHostIds.value.filter((id) => selectedHostIds.value.has(id));
  const seen = new Set(ordered);
  for (const id of selectedHostIds.value) {
    if (!seen.has(id)) {
      seen.add(id);
      ordered.push(id);
    }
  }
  return ordered;
}
const allVisibleHostsSelected = computed(
  () =>
    visibleHostIds.value.length > 0 &&
    visibleHostIds.value.every((id) => selectedHostIds.value.has(id)),
);

function clearTreeSelection(): void {
  selectedHostIds.value = new Set();
  treeAnchor.value = null;
}

function pruneTreeSelection(): void {
  if (selectedHostIds.value.size === 0) return;
  const ids = new Set(hosts.value.map((host) => host.id));
  const next = new Set([...selectedHostIds.value].filter((id) => ids.has(id)));
  if (next.size !== selectedHostIds.value.size) selectedHostIds.value = next;
  if (treeAnchor.value && !ids.has(treeAnchor.value)) treeAnchor.value = null;
}

function toggleSelectMode(): void {
  treeSelecting.value = !treeSelecting.value;
  if (treeSelecting.value) {
    resetTreeDrag();
    quickSelecting.value = false;
  } else clearTreeSelection();
}

function toggleQuickSelectMode(): void {
  quickSelecting.value = !quickSelecting.value;
  if (quickSelecting.value) {
    resetTreeDrag();
    exitSelectMode();
  }
}

watch(treeSelecting, (value) => {
  if (!value) clearTreeSelection();
});

function exitSelectMode(): void {
  if (!treeSelecting.value) return;
  clearTreeSelection();
  treeSelecting.value = false;
}

onKeyStroke('Escape', () => {
  if (treeSelecting.value) exitSelectMode();
  if (quickSelecting.value) quickSelecting.value = false;
  historyOpen.value = false;
});

function toggleHostSelection(id: string): void {
  const next = new Set(selectedHostIds.value);
  if (next.has(id)) next.delete(id);
  else next.add(id);
  selectedHostIds.value = next;
  treeAnchor.value = id;
}

function replaceHostSelection(items: FlatTreeItem[]): void {
  const hosts = new Set<string>();
  for (const item of items) {
    if (item.kind === 'host') hosts.add(item.id);
  }
  selectedHostIds.value = hosts;
}

function toggleAllTreeHosts(): void {
  if (allVisibleHostsSelected.value) {
    clearTreeSelection();
    return;
  }
  replaceHostSelection(visibleTreeItems.value);
}

function onTreeSelect(id: string, event: MouseEvent): void {
  if (event.shiftKey) {
    const items = visibleTreeItems.value;
    const to = items.findIndex((item) => item.kind === 'host' && item.id === id);
    if (to < 0) return;
    const from = treeAnchor.value
      ? items.findIndex((item) => item.kind === 'host' && item.id === treeAnchor.value)
      : -1;
    if (from < 0) replaceHostSelection([{ kind: 'host', id }]);
    else {
      const start = Math.min(from, to);
      const end = Math.max(from, to);
      replaceHostSelection(items.slice(start, end + 1));
    }
    treeAnchor.value = id;
    return;
  }
  toggleHostSelection(id);
}

/** 触摸端长按主机树节点：仅在已进入多选且存在选中项时从锚点做区间选择 */
function onTreeLongPress(id: string): void {
  if (!treeSelecting.value || selectedHostIds.value.size === 0 || !treeAnchor.value) return;
  if (selectedHostIds.value.has(id)) {
    treeAnchor.value = id;
    return;
  }
  const items = visibleTreeItems.value;
  const to = items.findIndex((item) => item.kind === 'host' && item.id === id);
  if (to < 0) return;
  const from = items.findIndex((item) => item.kind === 'host' && item.id === treeAnchor.value);
  if (from < 0) replaceHostSelection([{ kind: 'host', id }]);
  else replaceHostSelection(items.slice(Math.min(from, to), Math.max(from, to) + 1));
  treeAnchor.value = id;
}

async function moveSelectedTree(): Promise<void> {
  const hostIds = selectedOrderedHostIds();
  if (hostIds.length === 0) return;
  const target = treeMoveTarget.value || null;

  treeMoving.value = true;
  try {
    await sshApi.positionHosts(hostIds, target, {});
    await loadTree();
    message.success('已移动');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    treeMoving.value = false;
  }
}

function removeSelectedTree(): void {
  const hostIds = selectedOrderedHostIds();
  if (hostIds.length === 0) return;
  dialog.warning({
    title: '删除选中主机',
    content: `将删除选中的 ${hostIds.length} 台主机，相关终端标签会一并关闭。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await sshApi.removeHosts(hostIds);
        await loadTree();
        message.success('已删除');
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

function treeRowFromTarget(target: EventTarget | null): HTMLElement | null {
  return target instanceof Element
    ? (target.closest<HTMLElement>('[data-ssh-kind]') ?? null)
    : null;
}

function onTreeDragStart(event: DragEvent): void {
  if (!canDragTree.value) return;
  const row = treeRowFromTarget(event.target);
  if (!row) return;
  const kind = row.dataset.sshKind as TreeItemKind | undefined;
  const id = row.dataset.sshId;
  if ((kind !== 'host' && kind !== 'group') || !id) return;

  const ids = kind === 'host' && selectedHostIds.value.has(id) ? selectedOrderedHostIds() : [id];
  treeDrag.value = { kind, ids };
  event.dataTransfer?.setData('application/x-haven-ssh', JSON.stringify({ kind, ids }));
  if (event.dataTransfer) event.dataTransfer.effectAllowed = 'move';
}

function onTreeDragOver(event: DragEvent): void {
  if (!canDragTree.value) return;
  const drag = treeDrag.value;
  if (!drag) return;
  event.preventDefault();
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'move';

  const row = treeRowFromTarget(event.target);
  if (!row) {
    treeDropTarget.value = {
      kind: 'root',
      id: '',
      position: 'inside',
      groupId: null,
      parentId: null,
    };
    return;
  }

  const kind = row.dataset.sshKind as TreeItemKind;
  const id = row.dataset.sshId ?? '';
  if (!id) return;
  if (drag.kind === kind && drag.ids.includes(id)) {
    treeDropTarget.value = null;
    return;
  }

  const rect = row.getBoundingClientRect();
  const ratio = (event.clientY - rect.top) / Math.max(1, rect.height);

  if (drag.kind === 'host') {
    if (kind === 'group') {
      treeDropTarget.value = { kind: 'group', id, position: 'inside', groupId: id };
    } else {
      const groupId = row.dataset.sshGroupId || null;
      treeDropTarget.value = {
        kind: 'host',
        id,
        position: ratio < 0.5 ? 'before' : 'after',
        groupId,
      };
    }
    return;
  }

  if (kind === 'group') {
    const parentId = row.dataset.sshParentId || null;
    if (ratio < 0.3) {
      treeDropTarget.value = { kind: 'group', id, position: 'before', parentId };
    } else if (ratio > 0.7) {
      treeDropTarget.value = { kind: 'group', id, position: 'after', parentId };
    } else {
      treeDropTarget.value = { kind: 'group', id, position: 'inside', parentId: id };
    }
  } else {
    const parentId = row.dataset.sshGroupId || null;
    if (parentId) {
      if (drag.ids.includes(parentId)) {
        treeDropTarget.value = null;
        return;
      }
      treeDropTarget.value = { kind: 'group', id: parentId, position: 'inside', parentId };
    } else {
      treeDropTarget.value = {
        kind: 'root',
        id: '',
        position: 'inside',
        parentId: null,
      };
    }
  }
}

function resetTreeDrag(): void {
  treeDrag.value = null;
  treeDropTarget.value = null;
}

async function onTreeDrop(event: DragEvent): Promise<void> {
  event.preventDefault();
  if (!canDragTree.value) {
    resetTreeDrag();
    return;
  }
  const drag = treeDrag.value;
  const drop = treeDropTarget.value;
  if (
    !drag ||
    !drop ||
    (drop.id && drag.ids.includes(drop.id)) ||
    (drag.kind === 'group' && drop.parentId && drag.ids.includes(drop.parentId))
  ) {
    resetTreeDrag();
    return;
  }

  const anchor =
    (drop.position === 'before' || drop.position === 'after') && !drag.ids.includes(drop.id)
      ? drop.id
      : null;
  try {
    if (drag.kind === 'host') {
      const groupId = drop.kind === 'root' ? null : (drop.groupId ?? null);
      await sshApi.positionHosts(drag.ids, groupId, {
        beforeId: drop.position === 'before' ? anchor : null,
        afterId: drop.position === 'after' ? anchor : null,
      });
    } else {
      const parentId = drop.kind === 'root' ? null : (drop.parentId ?? null);
      await sshApi.positionGroups(drag.ids, parentId, {
        beforeId: drop.position === 'before' ? anchor : null,
        afterId: drop.position === 'after' ? anchor : null,
      });
    }
    await loadTree();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    resetTreeDrag();
  }
}

let treeLoadSeq = 0;

async function loadTree(): Promise<void> {
  const seq = ++treeLoadSeq;
  loading.value = true;
  try {
    const result = await sshApi.tree();
    if (seq !== treeLoadSeq) return;
    groups.value = result.groups;
    hosts.value = result.hosts;
    if (
      selectedGroupId.value &&
      !result.groups.some((group) => group.id === selectedGroupId.value)
    ) {
      selectedGroupId.value = null;
    }
    pruneTreeSelection();
    syncOpenTabs();
  } catch (error) {
    if (seq !== treeLoadSeq) return;
    message.error((error as Error).message);
  } finally {
    if (seq === treeLoadSeq) loading.value = false;
  }
}

/** 主机列表刷新后同步标签页：已删除的主机关闭对应标签，存活主机更新标题等信息 */
function syncOpenTabs(): void {
  const byId = new Map(hosts.value.map((host) => [host.id, host]));
  const removed: string[] = [];
  for (const tab of tabs.value) {
    const host = byId.get(tab.host.id);
    if (!host) {
      removed.push(tab.id);
      continue;
    }
    tab.host = host;
    tab.title = host.title;
  }
  if (removed.length > 0) closeTabsByIds(removed);
}

let historyLoadSeq = 0;

async function loadHistory(): Promise<void> {
  const seq = ++historyLoadSeq;
  try {
    const items = await sshApi.history();
    if (seq === historyLoadSeq) history.value = items;
  } catch {
    // 历史命令失败不影响终端
  }
}

onMounted(async () => {
  document.addEventListener('pointerdown', onDocumentPointerDown);
  await Promise.all([loadTree(), loadHistory()]);
});

function toggleGroup(id: string, open: boolean): void {
  expanded[id] = open;
}

function selectGroup(id: string): void {
  selectedGroupId.value = id;
}

function onLooseHostClick(event: MouseEvent, host: SshHost): void {
  if (!treeSelecting.value) {
    openHost(host);
    return;
  }
  event.preventDefault();
  onTreeSelect(host.id, event);
}

function onLooseHostCheck(event: MouseEvent, host: SshHost): void {
  event.stopPropagation();
  onTreeSelect(host.id, event);
}

function onLooseHostMenu(key: string, host: SshHost): void {
  onHostMenuSelect(key, host);
}

function onTreeDragLeave(event: DragEvent): void {
  const related = event.relatedTarget;
  if (related instanceof Node && treeRef.value?.contains(related)) return;
  treeDropTarget.value = null;
}

/* ------------------------------ 主机表单 ------------------------------ */

const hostModal = ref(false);
const editingHost = ref<SshHost | null>(null);
const savingHost = ref(false);
const testingHost = ref(false);

const hostForm = reactive({
  title: '',
  groupId: null as string | null,
  host: '',
  port: '22',
  username: '',
  authType: 'password' as 'password' | 'key',
  password: '',
  privateKey: '',
  passphrase: '',
});
const hostKeyVisible = ref(true);
const maskedPrivateKey = computed(() => hostForm.privateKey.replace(/[^\r\n]/g, '•'));

const hostGuard = useDirtyForm(
  () => [
    hostForm.title,
    hostForm.groupId,
    hostForm.host,
    hostForm.port,
    hostForm.username,
    hostForm.authType,
    hostForm.password,
    hostForm.privateKey,
    hostForm.passphrase,
  ],
  () => {
    hostModal.value = false;
  },
  '主机信息已经修改，关闭后不会保留。',
);
const { closeNow: closeHostNow, confirmMaskClose: confirmHostMask } = hostGuard;

function startAddHost(groupId: string | null = selectedGroupId.value): void {
  editingHost.value = null;
  Object.assign(hostForm, {
    title: '',
    groupId,
    host: '',
    port: '22',
    username: '',
    authType: 'password',
    password: '',
    privateKey: '',
    passphrase: '',
  });
  hostKeyVisible.value = true;
  hostModal.value = true;
  hostGuard.markClean();
}

async function startEditHost(host: SshHost): Promise<void> {
  try {
    // 详情接口返回解密后的凭据，编辑时直接回填，方便查看和复制
    const detail = await sshApi.getHost(host.id);
    editingHost.value = host;
    Object.assign(hostForm, {
      title: detail.title,
      groupId: detail.groupId,
      host: detail.host,
      port: String(detail.port),
      username: detail.username,
      authType: detail.authType,
      password: detail.password,
      privateKey: detail.privateKey,
      passphrase: detail.passphrase,
    });
    hostKeyVisible.value = true;
    hostModal.value = true;
    hostGuard.markClean();
  } catch (error) {
    message.error((error as Error).message);
  }
}

/** 组装接口参数：密码和私钥可以同时保存，authType 只决定当前使用哪种方式登录 */
function hostPayload(): SshHostInput {
  return {
    title: hostForm.title.trim(),
    host: hostForm.host.trim(),
    port: Number(hostForm.port) || 22,
    username: hostForm.username.trim(),
    authType: hostForm.authType,
    groupId: hostForm.groupId,
    password: hostForm.password,
    privateKey: hostForm.privateKey,
    passphrase: hostForm.passphrase,
  };
}

async function saveHost(): Promise<void> {
  if (!hostForm.title.trim()) {
    message.warning('请输入名称');
    return;
  }
  if (!hostForm.host.trim()) {
    message.warning('请输入主机地址');
    return;
  }
  if (!hostForm.username.trim()) {
    message.warning('请输入用户名');
    return;
  }
  if (hostForm.authType === 'password' && !hostForm.password) {
    message.warning('请输入密码');
    return;
  }
  if (hostForm.authType === 'key' && !hostForm.privateKey) {
    message.warning('请粘贴私钥');
    return;
  }

  savingHost.value = true;
  try {
    if (editingHost.value) {
      await sshApi.updateHost(editingHost.value.id, {
        ...hostPayload(),
        expectedUpdatedAt: editingHost.value.updatedAt,
      });
      message.success('已保存');
    } else {
      await sshApi.createHost(hostPayload());
      message.success('已添加');
    }

    closeHostNow();
    await loadTree();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    savingHost.value = false;
  }
}

async function testHost(): Promise<void> {
  if (!hostForm.host.trim() || !hostForm.username.trim()) {
    message.warning('先填写主机和用户名');
    return;
  }
  if (hostForm.authType === 'password' && !hostForm.password) {
    message.warning('请输入密码');
    return;
  }
  if (hostForm.authType === 'key' && !hostForm.privateKey) {
    message.warning('请粘贴私钥');
    return;
  }

  testingHost.value = true;
  try {
    const result = await sshApi.testInput(hostPayload());
    message.success(result.message);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    testingHost.value = false;
  }
}

const hostMenuOptions: DropdownOption[] = [
  { label: '在新标签页打开', key: 'new-tab' },
  { label: '编辑', key: 'edit' },
  { label: '重置信任指纹', key: 'reset-key' },
  dividerOption('divider-edit'),
  dangerOption('删除主机', 'delete'),
];

function onHostMenuSelect(key: string, host: SshHost): void {
  if (key === 'new-tab') openHost(host, true);
  else if (key === 'edit') void startEditHost(host);
  else if (key === 'reset-key') resetHostKey(host);
  else if (key === 'delete') removeHost(host);
}

function resetHostKey(host: SshHost): void {
  dialog.warning({
    title: '重置信任指纹',
    content: `将清除「${host.title}」的主机密钥指纹，下次连接会重新记录新指纹。仅在确认远端主机确实重装或更换密钥后操作。`,
    positiveText: '重置',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await sshApi.resetHostKey(host.id);
        message.success('已重置信任指纹');
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

function removeHost(host: SshHost): void {
  dialog.warning({
    title: '删除主机',
    content: `「${host.title}」的配置会被删除。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await sshApi.removeHost(host.id);
        closeTabByHost(host.id);
        await loadTree();
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

/* ------------------------------ 分组表单 ------------------------------ */

const groupModal = ref(false);
const editingGroup = ref<{ id: string; name: string } | null>(null);
const groupForm = reactive({ name: '', parentId: null as string | null });

const groupGuard = useDirtyForm(
  () => [groupForm.name, groupForm.parentId],
  () => {
    groupModal.value = false;
  },
  '分组信息已经修改，关闭后不会保留。',
);
const { closeNow: closeSshGroupNow, confirmMaskClose: confirmSshGroupMask } = groupGuard;

function startAddGroup(parentId: string | null = selectedGroupId.value): void {
  editingGroup.value = null;
  groupForm.name = '';
  groupForm.parentId = parentId;
  groupModal.value = true;
  groupGuard.markClean();
}

function startRenameGroup(id: string, name: string): void {
  editingGroup.value = { id, name };
  groupForm.name = name;
  groupForm.parentId = null;
  groupModal.value = true;
  groupGuard.markClean();
}

async function saveGroup(): Promise<void> {
  const name = groupForm.name.trim();
  if (!name) {
    message.warning('请输入分组名称');
    return;
  }

  try {
    if (editingGroup.value) {
      await sshApi.updateGroup(editingGroup.value.id, { name });
    } else {
      await sshApi.createGroup(name, groupForm.parentId);
    }
    closeSshGroupNow();
    await loadTree();
  } catch (error) {
    message.error((error as Error).message);
  }
}

function removeGroup(id: string): void {
  dialog.warning({
    title: '删除分组',
    content: '子分组会一并删除，分组里的主机会移动到「未分组」。',
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await sshApi.removeGroup(id);
        await loadTree();
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

/* ------------------------------- 终端 ------------------------------- */

type TabStatus = 'connecting' | 'open' | 'reconnecting' | 'closed' | 'error';

interface TerminalTab {
  id: string;
  title: string;
  host: SshHost;
  status: TabStatus;
  error?: string;
}

interface Session {
  tab: TerminalTab;
  term: Terminal;
  fit: FitAddon;
  /** 重连时会被替换成新的连接，未连接时为 null */
  ws: WebSocket | null;
  observer: ResizeObserver;
  cleanupTouch: () => void;
  cleanupKeys: () => void;
  sendResize: (force?: boolean) => void;
  lastCols: number;
  lastRows: number;
  /** 用户主动关闭标签页，不再自动重连 */
  disposed: boolean;
  /** 服务端明确结束（shell 退出、鉴权失败、会话过期），不自动重连 */
  fatal: boolean;
  reconnectTimer: ReturnType<typeof setTimeout> | null;
  reconnectAttempts: number;
  /** 发 ping 后等待响应的定时器；期间收到任何服务端消息都会清除 */
  probeTimer: ReturnType<typeof setTimeout> | null;
  /** 是否成功连接过，用于重连后的会话提示 */
  everReady: boolean;
}

/** 主动探活间隔跟随管理后台的 SSH 终端心跳配置 */
const terminalPingIntervalMs = computed(
  () => Math.max(1, auth.runtimeLimits.sshTerminalHeartbeatIntervalSeconds) * 1000,
);
/** 常规探活等待时长 */
const TERMINAL_PING_TIMEOUT_MS = 15_000;
/** 页面恢复前台时的快速探活时长，超时立即重建连接 */
const TERMINAL_RESUME_PING_TIMEOUT_MS = 5_000;
/** 连续重连次数上限，超过后交给用户手动重连 */
const TERMINAL_RECONNECT_MAX = 10;

/** 与后端 /ws/terminal 关闭码保持一致 */
const CLOSE_SESSION_INVALID = 4001;
const CLOSE_HOST_NOT_FOUND = 4004;
const CLOSE_SESSION_REPLACED = 4009;

function closeReasonText(reason?: string): string | undefined {
  if (!reason) return undefined;
  if (
    reason === 'session expired' ||
    reason === 'session invalid' ||
    reason === 'session revoked' ||
    reason === 'sessions revoked' ||
    reason === 'account changed' ||
    reason === 'account disabled' ||
    reason === 'account deleted' ||
    reason === 'password changed' ||
    reason === 'password reset' ||
    reason === '2fa reset' ||
    reason === 'role changed'
  ) {
    return '登录状态已失效，请重新登录';
  }
  if (reason === 'logout') return '登录状态已退出，请重新登录';
  if (reason === 'session replaced') return '终端会话已被新的连接替换';
  if (reason === 'host deleted') return '主机已被删除';
  if (reason === 'host updated') return '主机配置已变更，请重新连接';
  return undefined;
}

const tabs = ref<TerminalTab[]>([]);
const activeId = ref('');
const sessions = new Map<string, Session>();
const termEls = new Map<string, HTMLElement>();

const activeTab = computed(() => tabs.value.find((tab) => tab.id === activeId.value) ?? null);

const maxTerminalTabs = computed(() =>
  Math.max(1, auth.runtimeLimits.sshMaxTerminalSessionsPerUser),
);
const tabsScroller = ref<HTMLElement>();
const tabMetrics = ref<Array<{ id: string; width: number }>>([]);
const visibleTabIds = ref<string[]>([]);
const tabMenu = reactive({ show: false, x: 0, y: 0, tabId: '' });
let tabPressTimer: number | null = null;
let tabPressStartX = 0;
let tabPressStartY = 0;
let suppressTabClick = false;

const hiddenTabs = computed(() =>
  tabs.value.filter((tab) => !visibleTabIds.value.includes(tab.id)),
);

/** 同一主机打开多个标签页时追加序号，方便区分 */
function tabLabel(tab: TerminalTab): string {
  const sameHost = tabs.value.filter((item) => item.host.id === tab.host.id);
  if (sameHost.length <= 1) return tab.title;
  return `${tab.title} (${sameHost.findIndex((item) => item.id === tab.id) + 1})`;
}

const overflowMenuOptions = computed<DropdownOption[]>(() => {
  const options: DropdownOption[] = hiddenTabs.value.map((tab) => ({
    label: tabLabel(tab),
    key: `tab:${tab.id}`,
  }));
  if (options.length > 0) options.push(dividerOption('divider-tabs'));
  options.push(
    {
      label: '关闭左侧标签页',
      key: 'close-left',
      disabled: !hasLeftTabs(activeId.value),
    },
    {
      label: '关闭右侧标签页',
      key: 'close-right',
      disabled: !hasRightTabs(activeId.value),
    },
    {
      label: '关闭其他标签页',
      key: 'close-others',
      disabled: !hasOtherTabs(activeId.value),
    },
    dividerOption('divider-close'),
    {
      ...dangerOption('关闭所有标签页', 'close-all'),
      disabled: tabs.value.length === 0,
    },
  );
  return options;
});

const configMenuOptions: DropdownOption[] = [
  { label: '导出主机配置', key: 'export-hosts' },
  { label: '导出快捷命令', key: 'export-quick' },
  dividerOption('divider-config'),
  { label: '导入主机配置', key: 'import-hosts' },
  { label: '导入快捷命令', key: 'import-quick' },
];

const importInput = ref<HTMLInputElement>();
const importScope = ref<'hosts' | 'quick'>('hosts');
const quickRefreshKey = ref(0);
const quickCommandsRef = ref<InstanceType<typeof QuickCommandsBar> | null>(null);

const refreshSshHosts = useDebounceFn(() => {
  void loadTree();
}, 150);

const refreshSshQuick = useDebounceFn(() => {
  void quickCommandsRef.value?.reload();
}, 150);

const refreshSshHistory = useDebounceFn(() => {
  void loadHistory();
}, 150);

// 注：realtime 订阅在 onBeforeUnmount 中取消
const unsubscribeSshRealtime = realtime.subscribe((event) => {
  if (event.topic !== 'ssh') return;
  const data = event.data as { type?: string; items?: string[] } | null;
  if (data?.type === 'hosts') refreshSshHosts();
  else if (data?.type === 'quick') refreshSshQuick();
  else if (data?.type === 'history') {
    if (Array.isArray(data.items)) {
      historyLoadSeq += 1;
      history.value = data.items;
    } else refreshSshHistory();
  }
});

watch(
  () => realtime.status,
  (status) => {
    if (status !== 'open') return;
    refreshSshHosts();
    void quickCommandsRef.value?.reload();
    refreshSshHistory();
  },
);

function onConfigMenu(key: string): void {
  if (key === 'export-hosts') exportConfig('hosts');
  else if (key === 'export-quick') exportConfig('quick');
  else if (key === 'import-hosts') chooseImport('hosts');
  else if (key === 'import-quick') chooseImport('quick');
}

function chooseImport(scope: 'hosts' | 'quick'): void {
  importScope.value = scope;
  if (importInput.value) {
    importInput.value.value = '';
    importInput.value.click();
  }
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

function exportConfig(scope: 'hosts' | 'quick'): void {
  const download = async (): Promise<void> => {
    try {
      const data = await sshApi.exportConfig(scope, scope === 'hosts');
      downloadJson(`haven-ssh-${scope}-${new Date().toISOString().slice(0, 10)}.json`, data);
      message.success(scope === 'hosts' ? '主机配置已导出' : '快捷命令配置已导出');
    } catch (error) {
      message.error((error as Error).message);
    }
  };

  if (scope === 'hosts') {
    dialog.warning({
      title: '导出主机配置',
      content: '导出的 JSON 文件会包含主机密码、私钥等明文凭据，请妥善保管，不要上传到公开位置。',
      positiveText: '仍然导出',
      negativeText: '取消',
      onPositiveClick: download,
    });
    return;
  }

  void download();
}

async function onImportConfigChange(event: Event): Promise<void> {
  const input = event.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = '';
  if (!file) return;

  const scope = importScope.value;
  let data: SshExportConfig;
  try {
    const parsed = JSON.parse(await file.text()) as SshExportConfig;
    if (parsed.format !== 'haven-ssh' || parsed.version !== 1) {
      throw new Error('不是有效的 Haven SSH 配置文件');
    }
    if (scope === 'hosts' && !parsed.hosts) {
      throw new Error('这个文件里没有主机配置');
    }
    if (scope === 'quick' && !parsed.quickCommands) {
      throw new Error('这个文件里没有快捷命令配置');
    }
    data = parsed;
  } catch (error) {
    message.error((error as Error).message);
    return;
  }

  const hosts = scope === 'hosts' ? (data.hosts?.items ?? []) : [];
  const groups = scope === 'hosts' ? (data.hosts?.groups?.length ?? 0) : 0;
  const quickGroups = scope === 'quick' ? (data.quickCommands?.groups ?? []) : [];
  const commands = quickGroups.reduce((sum, group) => sum + (group.commands?.length ?? 0), 0);
  const missingSecrets = hosts.filter((host) =>
    host.authType === 'password' ? !host.password : !host.privateKey,
  ).length;

  const content =
    scope === 'hosts'
      ? `将导入 ${groups} 个主机分组、${hosts.length} 台主机。${
          missingSecrets > 0 ? `其中 ${missingSecrets} 台主机没有凭据，会被跳过。` : ''
        }`
      : `将导入 ${commands} 条快捷命令。`;

  dialog.info({
    title: scope === 'hosts' ? '导入主机配置' : '导入快捷命令配置',
    content,
    positiveText: '开始导入',
    negativeText: '取消',
    onPositiveClick: async () => {
      const base = {
        format: 'haven-ssh' as const,
        version: 1 as const,
        exportedAt: data.exportedAt,
      };
      const payload: SshExportConfig = {
        ...base,
        ...(scope === 'hosts' ? { hosts: data.hosts } : { quickCommands: data.quickCommands }),
      };
      const total: SshImportResult = {
        groupsCreated: 0,
        hostsImported: 0,
        hostsSkipped: 0,
        quickGroupsCreated: 0,
        commandsImported: 0,
        commandsSkipped: 0,
      };
      let importedAny = false;
      try {
        const result = await sshApi.importConfig(payload);
        importedAny = true;
        total.groupsCreated += result.groupsCreated;
        total.hostsImported += result.hostsImported;
        total.hostsSkipped += result.hostsSkipped;
        total.quickGroupsCreated += result.quickGroupsCreated;
        total.commandsImported += result.commandsImported;
        total.commandsSkipped += result.commandsSkipped;
        message.success(
          scope === 'hosts'
            ? `导入完成：新增主机 ${total.hostsImported} 台，跳过 ${total.hostsSkipped} 台`
            : `导入完成：新增命令 ${total.commandsImported} 条，跳过 ${total.commandsSkipped} 条`,
        );
      } catch (error) {
        message.error((error as Error).message);
      } finally {
        if (importedAny) {
          await loadTree();
          quickRefreshKey.value += 1;
        }
      }
    },
  });
}

function measureTabs(): void {
  const el = tabsScroller.value;
  if (!el) return;
  const metrics = [...el.querySelectorAll<HTMLElement>('.tab')]
    .map((node) => ({ id: node.dataset.tabId ?? '', width: node.getBoundingClientRect().width }))
    .filter((item) => item.id && item.width > 0);
  tabMetrics.value = metrics;
  updateVisibleTabs(el.clientWidth);
}

function updateVisibleTabs(containerWidth?: number): void {
  const el = tabsScroller.value;
  const width = containerWidth ?? el?.clientWidth ?? 0;
  if (!el || width <= 0 || tabs.value.length === 0) {
    visibleTabIds.value = tabs.value.map((tab) => tab.id);
    return;
  }

  const gap = Number.parseFloat(getComputedStyle(el).columnGap || '0') || 0;
  const rootFont = Number.parseFloat(getComputedStyle(document.documentElement).fontSize) || 16;
  const addNode = el.querySelector<HTMLElement>('.tabs-add');
  const addWidth = addNode?.getBoundingClientRect().width ?? rootFont * 1.75;
  const addMargin = addNode
    ? Number.parseFloat(getComputedStyle(addNode).marginLeft || '0') || 0
    : 0;
  // 新建按钮固定在标签条末尾，算可见标签数时要给它留出位置
  const addReserve = addWidth + addMargin + gap;
  // 「更多标签」按钮在标签条外面，出现时会把标签条挤窄，这里预留一格
  const moreReserve = rootFont * 1.75 + rootFont * 0.25 + gap;
  const metrics = tabMetrics.value;
  const total = metrics.reduce((sum, item, index) => sum + item.width + (index > 0 ? gap : 0), 0);

  let maxVisible = metrics.length;
  if (total + addReserve + moreReserve > width) {
    const available = Math.max(0, width - addReserve - moreReserve);
    let used = 0;
    let count = 0;
    for (const item of metrics) {
      const next = used + item.width + (count > 0 ? gap : 0);
      if (next > available + 1) break;
      used = next;
      count += 1;
    }
    maxVisible = Math.max(1, count);
  }

  const activeIndex = tabs.value.findIndex((tab) => tab.id === activeId.value);
  if (maxVisible >= tabs.value.length) {
    visibleTabIds.value = tabs.value.map((tab) => tab.id);
    return;
  }

  if (activeIndex >= maxVisible) {
    visibleTabIds.value = [
      ...tabs.value.slice(0, Math.max(0, maxVisible - 1)).map((tab) => tab.id),
      tabs.value[activeIndex]!.id,
    ];
    return;
  }

  visibleTabIds.value = tabs.value.slice(0, maxVisible).map((tab) => tab.id);
}

useResizeObserver(tabsScroller, () => measureTabs());

watch(
  () => tabs.value.length,
  () => void nextTick(measureTabs),
);

watch(activeId, () => updateVisibleTabs());

function onOverflowTabSelect(key: string | number): void {
  const value = String(key);
  if (value === 'close-left') {
    void closeTabsForAction('left', activeId.value);
    return;
  }
  if (value === 'close-right') {
    void closeTabsForAction('right', activeId.value);
    return;
  }
  if (value === 'close-others') {
    void closeTabsForAction('others', activeId.value);
    return;
  }
  if (value === 'close-all') {
    void closeTabsForAction('all', activeId.value);
    return;
  }
  if (value.startsWith('tab:')) activate(value.slice(4));
}

function hasLeftTabs(id: string): boolean {
  return tabs.value.findIndex((tab) => tab.id === id) > 0;
}

function hasRightTabs(id: string): boolean {
  const index = tabs.value.findIndex((tab) => tab.id === id);
  return index >= 0 && index < tabs.value.length - 1;
}

function hasOtherTabs(id: string): boolean {
  return tabs.value.some((tab) => tab.id !== id);
}

function openTabMenuAt(x: number, y: number, id: string): void {
  tabMenu.tabId = id;
  tabMenu.x = Math.max(4, Math.min(x, window.innerWidth - 180));
  tabMenu.y = Math.max(4, Math.min(y, window.innerHeight - 240));
  tabMenu.show = true;
}

function openTabMenu(event: MouseEvent, id: string): void {
  event.preventDefault();
  event.stopPropagation();
  openTabMenuAt(event.clientX, event.clientY, id);
}

function closeTabMenu(): void {
  tabMenu.show = false;
  tabMenu.tabId = '';
}

function onDocumentPointerDown(event: PointerEvent): void {
  if (!tabMenu.show) return;
  const target = event.target;
  if (target instanceof Element && target.closest('.tab-menu')) return;
  closeTabMenu();
}

function clearTabPressTimer(): void {
  if (tabPressTimer !== null) {
    window.clearTimeout(tabPressTimer);
    tabPressTimer = null;
  }
}

function onTabPointerDown(event: PointerEvent, id: string): void {
  if (event.pointerType === 'mouse') return;
  clearTabPressTimer();
  tabPressStartX = event.clientX;
  tabPressStartY = event.clientY;
  tabPressTimer = window.setTimeout(() => {
    tabPressTimer = null;
    suppressTabClick = true;
    openTabMenuAt(tabPressStartX, tabPressStartY, id);
  }, 450);
}

function onTabPointerMove(event: PointerEvent): void {
  if (tabPressTimer === null) return;
  if (Math.hypot(event.clientX - tabPressStartX, event.clientY - tabPressStartY) > 8) {
    clearTabPressTimer();
  }
}

function onTabClick(id: string): void {
  if (suppressTabClick) {
    suppressTabClick = false;
    return;
  }
  activate(id);
}

function closeTabsByIds(ids: string[]): void {
  const set = new Set(ids);
  if (set.size === 0) return;
  const index = tabs.value.findIndex((tab) => set.has(tab.id));
  for (const id of set) destroy(id);
  const next = tabs.value.filter((tab) => !set.has(tab.id));
  tabs.value = next;
  if (set.has(activeId.value) || !next.some((tab) => tab.id === activeId.value)) {
    const neighbour = next[Math.min(Math.max(index, 0), next.length - 1)];
    activeId.value = neighbour?.id ?? '';
    if (neighbour) activate(neighbour.id);
  }
}

type TabCloseAction = 'current' | 'left' | 'right' | 'others' | 'all';

async function closeTabsForAction(action: TabCloseAction, id: string): Promise<void> {
  const index = tabs.value.findIndex((tab) => tab.id === id);
  if (index < 0) return;

  let ids: string[] = [];
  let title = '关闭终端标签页';
  let content = '';
  if (action === 'current') {
    ids = [id];
    content = `确定关闭当前标签页吗？当前终端会话会立即断开。`;
  } else if (action === 'left') {
    ids = tabs.value.slice(0, index).map((tab) => tab.id);
    content = `确定关闭左侧 ${ids.length} 个终端标签页吗？这些会话会立即断开。`;
  } else if (action === 'right') {
    ids = tabs.value.slice(index + 1).map((tab) => tab.id);
    content = `确定关闭右侧 ${ids.length} 个终端标签页吗？这些会话会立即断开。`;
  } else if (action === 'others') {
    ids = tabs.value.filter((tab) => tab.id !== id).map((tab) => tab.id);
    content = `确定关闭其他 ${ids.length} 个终端标签页吗？这些会话会立即断开。`;
  } else {
    ids = tabs.value.map((tab) => tab.id);
    title = '关闭全部标签页';
    content = `确定关闭 ${ids.length} 个终端标签页吗？所有会话会立即断开。`;
  }
  if (ids.length === 0) return;
  if (ids.includes(activeId.value) && fileManagerOpen.value) {
    const count = fileManagerRef.value?.activeTaskCount?.() ?? 0;
    if (count > 0) {
      content += ` 关闭当前标签会一并关闭文件管理器并取消 ${count} 个进行中的文件任务。`;
    }
  }
  const ok = await confirmCloseTabs(ids, title, content);
  if (ok) closeTabsByIds(ids);
}

function runTabMenuAction(action: TabCloseAction): void {
  const id = tabMenu.tabId;
  closeTabMenu();
  void closeTabsForAction(action, id);
}

function openTabMenuInNewTab(): void {
  const tab = tabs.value.find((item) => item.id === tabMenu.tabId);
  closeTabMenu();
  if (tab) openHost(tab.host, true);
}

const root = ref<HTMLElement>();
const { width, height } = useElementSize(root);
const compact = computed(() => width.value > 0 && width.value < APP_COMPACT_WIDTH);
const treeOpen = ref(false);

const command = ref('');
const commandInputRef = ref<HTMLInputElement>();
const history = ref<string[]>([]);
const historyIndex = ref(-1);
const historyOpen = ref(false);
const historySearch = ref('');
const historyKeyword = computed(() => historySearch.value.trim());
const filteredHistory = computed(() => {
  const keyword = historyKeyword.value.toLocaleLowerCase();
  if (!keyword) return history.value;
  return history.value.filter((item) => item.toLocaleLowerCase().includes(keyword));
});
watch(historyOpen, (open) => {
  if (!open) historySearch.value = '';
});
const ctrlActive = ref(false);
const altActive = ref(false);
const fileManagerOpen = ref(false);
const fileManagerRef = ref<InstanceType<typeof SshFileManager> | null>(null);
const fullWidth = ref(false);
// 移动端不提供全宽模式，窗口缩窄后自动退出，避免侧边栏被永久隐藏
watch(compact, (value) => {
  if (value) fullWidth.value = false;
});
const fullHeight = ref(false);
// 隐藏快捷命令时退出其多选，避免批量操作栏残留在窗口底部
watch(fullHeight, (value) => {
  if (value) quickSelecting.value = false;
});
const savedQuickPercent = Number(localStorage.getItem('haven:ssh-quick-percent') ?? 35);
const quickPercent = ref(
  Number.isFinite(savedQuickPercent) ? Math.min(70, Math.max(15, savedQuickPercent)) : 35,
);
const workspaceRef = ref<HTMLElement>();
const logOpen = ref(false);
const logText = ref('');

let tabSeq = 0;

/** 当前页面实例的随机标识：避免不同设备/标签页打开同一主机时生成相同的终端 key。 */
function newClientInstanceId(): string {
  const cryptoObj = globalThis.crypto;
  if (cryptoObj && typeof cryptoObj.randomUUID === 'function') {
    return cryptoObj.randomUUID();
  }
  const part = () => Math.random().toString(36).slice(2, 10);
  return `${Date.now().toString(36)}-${part()}-${part()}`;
}

const clientInstanceId = newClientInstanceId();

function setTermEl(id: string, el: Element | null): void {
  if (el instanceof HTMLElement) termEls.set(id, el);
  else termEls.delete(id);
}

function readVar(name: string, fallback: string): string {
  const value = getComputedStyle(document.documentElement).getPropertyValue(name).trim();
  return value || fallback;
}

/** xterm 不认 CSS 变量，spawn 时读取一次当前主题色 */
function terminalTheme() {
  return {
    background: readVar('--h-surface', '#0a101c'),
    foreground: readVar('--h-text', '#e2e8f0'),
    cursor: readVar('--h-primary', '#22d3ee'),
    cursorAccent: readVar('--h-surface', '#0a101c'),
    selectionBackground: readVar('--selection-bg', 'rgba(99, 102, 241, 0.35)'),
    selectionForeground: readVar('--selection-fg', '#e2e8f0'),
    black: '#0b1220',
    red: '#f87171',
    green: '#34d399',
    yellow: '#fbbf24',
    blue: '#60a5fa',
    magenta: '#c084fc',
    cyan: '#22d3ee',
    white: '#e2e8f0',
    brightBlack: '#64748b',
    brightRed: '#fca5a5',
    brightGreen: '#6ee7b7',
    brightYellow: '#fcd34d',
    brightBlue: '#93c5fd',
    brightMagenta: '#d8b4fe',
    brightCyan: '#67e8f9',
    brightWhite: '#f8fafc',
  };
}

/** 终端字号跟随全局主题字号缩放（默认 16px 根字号下为 13px） */
function terminalFontSize(): number {
  const root = Number.parseFloat(getComputedStyle(document.documentElement).fontSize) || 16;
  return Math.round(root * 0.8125);
}

/** xterm 默认不处理移动端滑动，这里把手指位移换算成 scrollLines，并补上惯性 */
function attachTerminalTouch(el: HTMLElement, term: Terminal): () => void {
  const MOVE_THRESHOLD = 6;
  let moved = false;
  let startX = 0;
  let startY = 0;
  let lastY = 0;
  let lastMoveTime = 0;
  let velocity = 0;
  let scrollAcc = 0;
  let scrollCellH = 20;
  let momentumId = 0;

  function screenRect(): DOMRect | null {
    const screen = el.querySelector('.xterm-screen');
    return screen ? screen.getBoundingClientRect() : null;
  }

  function cellHeight(): number {
    const rect = screenRect();
    if (rect && term.rows) return rect.height / term.rows;
    return (term.options.fontSize || 13) * 1.2;
  }

  function scrollByPixels(dy: number): void {
    scrollAcc += dy;
    const lines = Math.trunc(scrollAcc / scrollCellH);
    if (lines) {
      term.scrollLines(-lines);
      scrollAcc -= lines * scrollCellH;
    }
  }

  function stopMomentum(): void {
    if (momentumId) cancelAnimationFrame(momentumId);
    momentumId = 0;
  }

  function startMomentum(v: number): void {
    if (Math.abs(v) < 0.05) return;
    stopMomentum();
    let last = performance.now();
    const step = (now: number) => {
      const dt = Math.min(now - last, 50);
      last = now;
      scrollByPixels(v * dt);
      v *= Math.exp(-0.004 * dt);
      const buffer = term.buffer.active;
      const atTop = buffer.viewportY <= 0;
      const atBottom = buffer.viewportY >= buffer.baseY;
      if (Math.abs(v) > 0.01 && !(atTop && v > 0) && !(atBottom && v < 0)) {
        momentumId = requestAnimationFrame(step);
      } else {
        momentumId = 0;
      }
    };
    momentumId = requestAnimationFrame(step);
  }

  function onTouchStart(event: TouchEvent): void {
    if (event.touches.length !== 1) return;
    const touch = event.touches[0];
    if (!touch) return;
    stopMomentum();
    scrollAcc = 0;
    velocity = 0;
    scrollCellH = cellHeight();
    moved = false;
    startX = touch.clientX;
    startY = touch.clientY;
    lastY = touch.clientY;
    lastMoveTime = performance.now();
  }

  function onTouchMove(event: TouchEvent): void {
    if (event.touches.length !== 1) return;
    const touch = event.touches[0];
    if (!touch) return;

    if (
      Math.abs(touch.clientY - startY) > MOVE_THRESHOLD ||
      Math.abs(touch.clientX - startX) > MOVE_THRESHOLD
    ) {
      moved = true;
    }
    if (!moved) {
      lastY = touch.clientY;
      return;
    }

    event.preventDefault();
    const dy = touch.clientY - lastY;
    lastY = touch.clientY;
    const now = performance.now();
    const dt = now - lastMoveTime;
    if (dt > 0) velocity = velocity * 0.5 + (dy / dt) * 0.5;
    lastMoveTime = now;
    scrollByPixels(dy);
  }

  function onTouchEnd(event: TouchEvent): void {
    if (moved) {
      if (event.cancelable) event.preventDefault();
      startMomentum(performance.now() - lastMoveTime > 100 ? 0 : velocity);
    }
    moved = false;
  }

  el.addEventListener('touchstart', onTouchStart, { passive: false });
  el.addEventListener('touchmove', onTouchMove, { passive: false });
  el.addEventListener('touchend', onTouchEnd, { passive: false });
  el.addEventListener('touchcancel', stopMomentum);

  return () => {
    stopMomentum();
    el.removeEventListener('touchstart', onTouchStart);
    el.removeEventListener('touchmove', onTouchMove);
    el.removeEventListener('touchend', onTouchEnd);
    el.removeEventListener('touchcancel', stopMomentum);
  };
}

async function copyTerminalSelection(term: Terminal): Promise<void> {
  const text = term.getSelection();
  if (!text) {
    message.info('请先选中要复制的终端文本');
    return;
  }

  try {
    if (!navigator.clipboard?.writeText) throw new Error('clipboard unavailable');
    await navigator.clipboard.writeText(text);
    message.success('已复制选中的内容');
  } catch {
    const textarea = document.createElement('textarea');
    textarea.value = text;
    textarea.style.position = 'fixed';
    textarea.style.opacity = '0';
    document.body.appendChild(textarea);
    textarea.select();
    try {
      document.execCommand('copy');
      message.success('已复制选中的内容');
    } catch {
      message.error('复制失败，请手动选择文本');
    } finally {
      textarea.remove();
    }
  }
}

function attachTerminalKeys(el: HTMLElement, term: Terminal): () => void {
  const handler = (event: KeyboardEvent) => {
    if (
      event.type === 'keydown' &&
      (event.ctrlKey || event.metaKey) &&
      event.shiftKey &&
      (event.key.toLowerCase() === 'c' || event.code === 'KeyC')
    ) {
      event.preventDefault();
      event.stopPropagation();
      void copyTerminalSelection(term);
    }
  };
  el.addEventListener('keydown', handler, true);
  return () => el.removeEventListener('keydown', handler, true);
}

function openHost(host: SshHost, newTab = false): void {
  treeOpen.value = false;
  clearTreeSelection();

  if (!newTab) {
    const existing = tabs.value.find((tab) => tab.host.id === host.id);
    if (existing) {
      activate(existing.id);
      return;
    }
  }

  if (tabs.value.length >= maxTerminalTabs.value) {
    message.warning(`最多同时打开 ${maxTerminalTabs.value} 个终端`);
    return;
  }

  const tab: TerminalTab = {
    id: `${host.id}-${++tabSeq}-${clientInstanceId}`,
    title: host.title,
    host,
    status: 'connecting',
  };
  tabs.value = [...tabs.value, tab];
  activeId.value = tab.id;

  void nextTick(() => spawn(tab));
}

function spawn(source: TerminalTab): void {
  // 必须拿 ref 数组里的响应式代理：直接改创建时的原始对象不会触发视图更新
  const tab = tabs.value.find((item) => item.id === source.id) ?? source;
  const el = termEls.get(tab.id);
  if (!el) return;

  const term = new Terminal({
    cursorBlink: true,
    fontSize: terminalFontSize(),
    lineHeight: 1.2,
    fontFamily: readVar(
      '--h-font-mono',
      "'Cascadia Code', 'JetBrains Mono', Menlo, Consolas, monospace",
    ),
    scrollback: 5000,
    theme: terminalTheme(),
  });
  const fit = new FitAddon();
  term.loadAddon(fit);
  term.loadAddon(new WebLinksAddon());
  term.open(el);
  const cleanupKeys = attachTerminalKeys(el, term);

  try {
    fit.fit();
  } catch {
    // 容器还没尺寸时忽略，ResizeObserver 会再触发
  }

  const cleanupTouch = attachTerminalTouch(el, term);

  const session: Session = {
    tab,
    term,
    fit,
    ws: null,
    cleanupTouch,
    cleanupKeys,
    sendResize: () => {},
    lastCols: 0,
    lastRows: 0,
    disposed: false,
    fatal: false,
    reconnectTimer: null,
    reconnectAttempts: 0,
    probeTimer: null,
    everReady: false,
    observer: new ResizeObserver(() => {
      if (el.clientWidth === 0 || el.clientHeight === 0) return;
      if (tab.id !== activeId.value || resizingQuick) return;
      scheduleRefit();
    }),
  };
  session.observer.observe(el);
  sessions.set(tab.id, session);

  // 字体加载后单元格尺寸可能变化，再按最终字体度量校准一次
  void document.fonts.ready.then(() => {
    if (sessions.get(tab.id) === session) scheduleRefit();
  });

  term.onData((data) => handleTermInput(data, session));
  connectTerminal(session);
}

/** 建立（或重建）终端 WebSocket；Terminal 实例和滚动缓冲会保留 */
function connectTerminal(session: Session): void {
  if (session.disposed || session.ws) return;

  if (session.reconnectTimer) {
    clearTimeout(session.reconnectTimer);
    session.reconnectTimer = null;
  }
  if (session.probeTimer) {
    clearTimeout(session.probeTimer);
    session.probeTimer = null;
  }

  const { tab, term } = session;
  session.fatal = false;
  const reconnecting = session.reconnectAttempts > 0;
  tab.status = reconnecting ? 'reconnecting' : 'connecting';
  if (!reconnecting) delete tab.error;

  const protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
  const ws = new WebSocket(
    `${protocol}//${location.host}/ws/terminal?hostId=${encodeURIComponent(tab.host.id)}&key=${encodeURIComponent(tab.id)}`,
  );
  session.ws = ws;

  const sendResize = (force = false) => {
    if (ws.readyState !== WebSocket.OPEN) return;
    if (!force && term.cols === session.lastCols && term.rows === session.lastRows) return;
    session.lastCols = term.cols;
    session.lastRows = term.rows;
    ws.send(JSON.stringify({ t: 'resize', cols: term.cols, rows: term.rows }));
  };
  session.sendResize = sendResize;

  ws.onopen = () => {
    sendResize(true);
    term.focus();
  };

  ws.onmessage = (event) => {
    if (session.probeTimer) {
      clearTimeout(session.probeTimer);
      session.probeTimer = null;
    }

    let payload: {
      t?: string;
      data?: string;
      message?: string;
      reason?: string;
      retryable?: boolean;
    };
    try {
      payload = JSON.parse(String(event.data)) as typeof payload;
    } catch {
      return;
    }

    if (payload.t === 'data' && typeof payload.data === 'string') {
      term.write(payload.data);
    } else if (payload.t === 'ping') {
      // 服务端心跳：回 pong 让服务端知道这条链路还活着
      if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ t: 'pong' }));
    } else if (payload.t === 'ready') {
      const reconnected = session.everReady;
      session.everReady = true;
      session.reconnectAttempts = 0;
      tab.status = 'open';
      delete tab.error;
      if (reconnected) term.write('\r\n\x1b[90m已建立新的终端会话\x1b[0m\r\n');
      sendResize(true);
      term.focus();
    } else if (payload.t === 'error') {
      const errorMessage = payload.message ?? '连接失败';
      if (payload.retryable) {
        // 并发超限 / 限流等临时错误：只展示原因，onclose 后继续退避重试
        tab.error = errorMessage;
      } else {
        session.fatal = true;
        tab.status = 'error';
        tab.error = errorMessage;
        term.write(`\r\n\x1b[31m${errorMessage}\x1b[0m\r\n`);
      }
    } else if (payload.t === 'close') {
      // SSH 传输层断开（对端重启、网络抖动等）可以重新建立会话；
      // 不能和 shell 退出 / 登录失效一样按终态处理，否则必须手动重连。
      if (payload.reason === 'ssh closed') {
        tab.status = 'reconnecting';
        term.write('\r\n\x1b[90mSSH 连接已断开，正在重连…\x1b[0m\r\n');
        return;
      }
      session.fatal = true;
      const reasonText = closeReasonText(payload.reason);
      if (reasonText) {
        tab.status = 'error';
        tab.error = reasonText;
      } else if (tab.status !== 'error') {
        tab.status = 'closed';
      }
      term.write('\r\n\x1b[90m连接已断开\x1b[0m\r\n');
    }
  };

  ws.onclose = (event?: Event) => {
    if (session.ws !== ws) return;
    session.ws = null;
    if (session.probeTimer) {
      clearTimeout(session.probeTimer);
      session.probeTimer = null;
    }
    if (session.disposed) return;

    const code = (event as CloseEvent | undefined)?.code ?? 0;

    // 服务端已给出 error / close 帧（shell 退出、鉴权失败等）时不再自动重连
    if (session.fatal) {
      if (tab.status !== 'error' && tab.status !== 'closed') tab.status = 'closed';
      return;
    }

    if (code === CLOSE_SESSION_INVALID) {
      tab.status = 'error';
      tab.error = '登录状态已失效，请重新登录';
      return;
    }
    if (code === CLOSE_HOST_NOT_FOUND) {
      tab.status = 'error';
      tab.error = 'SSH 配置不存在或已被删除';
      return;
    }
    if (code === CLOSE_SESSION_REPLACED) {
      tab.status = 'error';
      tab.error = '终端会话已被新的连接替换';
      return;
    }

    // 1006 网络断开、1012 服务端重启、4029 临时超限等统一走退避重连
    scheduleReconnect(session);
  };

  ws.onerror = () => {
    // 统一在 onclose 里处理，避免重复重连
  };
}

/** 网络中断、代理掐断后自动重连，指数退避避免刷服务端 */
function scheduleReconnect(session: Session): void {
  if (session.disposed || session.reconnectTimer) return;

  if (session.reconnectAttempts >= TERMINAL_RECONNECT_MAX) {
    session.tab.status = 'closed';
    session.tab.error = '连接已断开，请手动重新连接';
    return;
  }

  const delay = Math.min(30_000, 1_000 * 2 ** session.reconnectAttempts);
  session.reconnectAttempts += 1;
  session.tab.status = 'reconnecting';
  session.reconnectTimer = setTimeout(() => {
    session.reconnectTimer = null;
    connectTerminal(session);
  }, delay);
}

let terminalPingTimer: ReturnType<typeof setInterval> | null = null;

/** 发送探活 ping；限定时间内没有收到任何服务端消息就丢弃旧连接并重建 */
function sendPing(session: Session, timeoutMs = TERMINAL_PING_TIMEOUT_MS): void {
  const ws = session.ws;
  if (!ws || ws.readyState !== WebSocket.OPEN) return;
  try {
    ws.send(JSON.stringify({ t: 'ping' }));
  } catch {
    return;
  }
  if (session.probeTimer) clearTimeout(session.probeTimer);
  session.probeTimer = setTimeout(() => {
    session.probeTimer = null;
    if (session.disposed || session.ws !== ws || ws.readyState !== WebSocket.OPEN) return;
    recycleSocket(session);
  }, timeoutMs);
}

/** 假死链路可能永远不会触发 onclose，主动丢弃旧连接并立即安排重连 */
function recycleSocket(session: Session): void {
  const ws = session.ws;
  if (!ws) return;
  session.ws = null;
  if (session.probeTimer) {
    clearTimeout(session.probeTimer);
    session.probeTimer = null;
  }
  try {
    ws.close();
  } catch {
    // 忽略
  }
  if (!session.disposed && !session.fatal) scheduleReconnect(session);
}

function startTerminalPing(): void {
  if (terminalPingTimer) return;

  terminalPingTimer = setInterval(() => {
    // 后台标签页的定时器会被节流，静默时交给服务端心跳维持连接
    if (document.visibilityState !== 'visible') return;

    for (const session of sessions.values()) {
      if (session.disposed) continue;
      const ws = session.ws;
      if (!ws || ws.readyState !== WebSocket.OPEN) continue;
      sendPing(session);
    }
  }, terminalPingIntervalMs.value);
}

function stopTerminalPing(): void {
  if (terminalPingTimer) clearInterval(terminalPingTimer);
  terminalPingTimer = null;
}

watch(terminalPingIntervalMs, () => {
  if (!terminalPingTimer) return;
  stopTerminalPing();
  startTerminalPing();
});

/** 页面回到前台 / 网络恢复时立刻探活或重连；连接还活着时不打断会话 */
function resumeTerminals(): void {
  if (document.visibilityState !== 'visible') return;

  for (const session of sessions.values()) {
    if (session.disposed) continue;

    const ws = session.ws;
    if (ws && ws.readyState === WebSocket.OPEN) {
      sendPing(session, TERMINAL_RESUME_PING_TIMEOUT_MS);
      continue;
    }
    if (ws && ws.readyState === WebSocket.CONNECTING) continue;

    if (session.reconnectTimer) {
      clearTimeout(session.reconnectTimer);
      session.reconnectTimer = null;
      connectTerminal(session);
      continue;
    }

    if (!session.fatal && session.tab.status !== 'error') {
      session.reconnectAttempts = 0;
      connectTerminal(session);
    }
  }
}

onMounted(() => {
  startTerminalPing();
  document.addEventListener('visibilitychange', resumeTerminals);
  window.addEventListener('online', resumeTerminals);
  window.addEventListener('pageshow', resumeTerminals);
});

onBeforeUnmount(() => {
  stopTerminalPing();
  unsubscribeSshRealtime();
  document.removeEventListener('visibilitychange', resumeTerminals);
  window.removeEventListener('online', resumeTerminals);
  window.removeEventListener('pageshow', resumeTerminals);
});

function restart(tab: TerminalTab): void {
  destroy(tab.id);
  tab.status = 'connecting';
  delete tab.error;
  void nextTick(() => spawn(tab));
}

function destroy(id: string): void {
  const session = sessions.get(id);
  if (!session) return;
  sessions.delete(id);
  session.disposed = true;
  if (session.reconnectTimer) {
    clearTimeout(session.reconnectTimer);
    session.reconnectTimer = null;
  }
  if (session.probeTimer) {
    clearTimeout(session.probeTimer);
    session.probeTimer = null;
  }

  session.cleanupTouch();
  session.cleanupKeys();
  session.observer.disconnect();
  try {
    session.ws?.close();
  } catch {
    // 忽略
  }
  session.term.dispose();
}

let activating = false;

async function activate(id: string): Promise<void> {
  if (activating) return;
  if (
    id !== activeId.value &&
    fileManagerOpen.value &&
    fileManagerRef.value?.hasActiveTasks?.()
  ) {
    activating = true;
    const ok = await confirmCloseTabs(
      [id],
      '切换终端标签',
      '切换标签会关闭当前文件管理器并取消进行中的文件任务，确定继续吗？',
    );
    activating = false;
    if (!ok) return;
  }
  activeId.value = id;
  treeOpen.value = false;

  const session = sessions.get(id);
  if (session) {
    void nextTick(() => {
      try {
        session.fit.fit();
      } catch {
        // 忽略
      }
      session.sendResize();
      session.term.focus();
    });
  }
}

function confirmCloseTabs(ids: string[], title: string, content: string): Promise<boolean> {
  if (ids.length === 0) return Promise.resolve(true);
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
      positiveText: '关闭',
      negativeText: '取消',
      onPositiveClick: () => finish(true),
      onNegativeClick: () => finish(false),
      onClose: () => finish(false),
      onMaskClick: () => finish(false),
    });
  });
}

if (registerWindowGuard) {
  registerWindowGuard(async () => {
    const hasTabs = tabs.value.length > 0;
    if (!hasTabs && !fileManagerOpen.value) return true;
    const pendingWork = fileManagerOpen.value && fileManagerRef.value?.hasPendingWork?.();
    const parts: string[] = [];
    if (hasTabs) parts.push(`${tabs.value.length} 个终端会话`);
    if (fileManagerOpen.value) parts.push('文件管理器');
    const extra = pendingWork
      ? ' 文件管理器中还有未保存的编辑、进行中的上传或文件任务（关闭窗口会取消任务）。'
      : '';
    return confirmCloseTabs(
      hasTabs ? tabs.value.map((tab) => tab.id) : ['__window__'],
      '关闭终端窗口',
      `确定关闭窗口吗？${parts.join('、')}会立即断开。${extra}`,
    );
  });
}

function closeTab(id: string): void {
  const tab = tabs.value.find((item) => item.id === id);
  if (!tab) return;
  const taskCount =
    id === activeId.value && fileManagerOpen.value
      ? (fileManagerRef.value?.activeTaskCount?.() ?? 0)
      : 0;
  const taskNote =
    taskCount > 0 ? ` 关闭当前标签会一并关闭文件管理器并取消 ${taskCount} 个进行中的文件任务。` : '';
  void confirmCloseTabs(
    [id],
    '关闭终端标签页',
    `确定关闭「${tabLabel(tab)}」吗？当前终端会话会立即断开。${taskNote}`,
  ).then((ok) => {
    if (ok) closeTabsByIds([id]);
  });
}

function closeTabByHost(hostId: string): void {
  closeTabsByIds(tabs.value.filter((tab) => tab.host.id === hostId).map((tab) => tab.id));
}

/* --------------------------- 命令输入 / 快捷键 --------------------------- */

function currentSession(): Session | null {
  return activeId.value ? (sessions.get(activeId.value) ?? null) : null;
}

let refitFrame = 0;

function fitActive(): void {
  const session = currentSession();
  if (!session) return;
  try {
    session.fit.fit();
  } catch {
    // 容器尺寸为 0 时忽略
  }
  session.sendResize();
}

/** 窗口/终端容器变化时按帧合并重排并同步 PTY 尺寸，避免拖动时每个事件都 fit */
function scheduleRefit(): void {
  if (refitFrame) return;
  refitFrame = requestAnimationFrame(() => {
    refitFrame = 0;
    fitActive();
  });
}

function resetModifiers(): void {
  ctrlActive.value = false;
  altActive.value = false;
}

function focusActiveTerminal(): void {
  const session = currentSession();
  if (session && activeTab.value?.status === 'open') session.term.focus();
}

function toggleModifier(key: 'ctrl' | 'alt'): void {
  if (key === 'ctrl') {
    ctrlActive.value = !ctrlActive.value;
    altActive.value = false;
  } else {
    altActive.value = !altActive.value;
    ctrlActive.value = false;
  }
  focusActiveTerminal();
}

function sendToTerminal(text: string, enter = false, focusTerminal = true): boolean {
  const session = currentSession();
  if (
    !session ||
    !session.ws ||
    session.ws.readyState !== WebSocket.OPEN ||
    activeTab.value?.status !== 'open'
  ) {
    message.warning('请先打开并连接到一台主机');
    return false;
  }
  session.ws.send(JSON.stringify({ t: 'input', data: enter ? `${text}\r` : text }));
  if (focusTerminal) session.term.focus();
  return true;
}

function runCommandLine(): void {
  const value = command.value;
  if (!sendToTerminal(value, true, false)) return;

  command.value = '';
  historyIndex.value = -1;
  historyOpen.value = false;
  if (!value.trim()) return;

  void sshApi
    .addHistory(value)
    .then((items) => {
      history.value = items;
    })
    .catch(() => undefined);
}

function clearCommand(): void {
  command.value = '';
  historyIndex.value = -1;
  void nextTick(() => commandInputRef.value?.focus());
}

function handleCommandKey(event: KeyboardEvent): void {
  if (event.key === 'Enter' && !event.shiftKey) {
    event.preventDefault();
    runCommandLine();
    return;
  }

  if (event.key !== 'ArrowUp' && event.key !== 'ArrowDown') return;
  if (history.value.length === 0) return;
  event.preventDefault();

  if (event.key === 'ArrowUp') {
    historyIndex.value = Math.min(historyIndex.value + 1, history.value.length - 1);
  } else {
    historyIndex.value = Math.max(historyIndex.value - 1, -1);
  }
  command.value = historyIndex.value >= 0 ? (history.value[historyIndex.value] ?? '') : '';
}

const KEY_SEQUENCES: Record<string, string> = {
  Escape: '\x1b',
  Tab: '\t',
  ArrowUp: '\x1b[A',
  ArrowDown: '\x1b[B',
  ArrowLeft: '\x1b[D',
  ArrowRight: '\x1b[C',
};

function sendKey(key: string): void {
  const sequence = KEY_SEQUENCES[key];
  if (sequence) sendToTerminal(sequence, false);
}

function selectHistory(item: string): void {
  command.value = item;
  historyOpen.value = false;
}

function handleHistorySearch(source: 'enter' | 'button' | 'clear' | 'debounce'): void {
  if (source !== 'enter') return;
  const first = filteredHistory.value[0];
  if (first) selectHistory(first);
}

let repeatTimer: ReturnType<typeof setInterval> | null = null;

function startRepeat(key: string): void {
  stopRepeat();
  sendKey(key);
  repeatTimer = setInterval(() => sendKey(key), 80);
}

function stopRepeat(): void {
  if (repeatTimer) clearInterval(repeatTimer);
  repeatTimer = null;
}

function handleTermInput(data: string, session: Session): void {
  let out = data;

  if (ctrlActive.value && data.length === 1) {
    out = String.fromCharCode(data.toUpperCase().charCodeAt(0) - 64);
    resetModifiers();
  } else if (altActive.value && data.length === 1) {
    out = `\x1b${data}`;
    resetModifiers();
  }

  const ws = session.ws;
  if (!ws || ws.readyState !== WebSocket.OPEN) return;
  // 单条 WS 消息受后端 256KB 限制，大段粘贴分片发送，避免整条连接被关闭。
  const maxChunk = 32 * 1024;
  for (let offset = 0; offset < out.length;) {
    let end = Math.min(out.length, offset + maxChunk);
    if (end < out.length) {
      const code = out.charCodeAt(end - 1);
      if (code >= 0xd800 && code <= 0xdbff) end -= 1;
    }
    if (end <= offset) end = Math.min(out.length, offset + 1);
    ws.send(JSON.stringify({ t: 'input', data: out.slice(offset, end) }));
    offset = end;
  }
}

function collectLog(): string {
  const session = currentSession();
  if (!session) return '';
  const buffer = session.term.buffer.active;
  let text = '';
  for (let index = 0; index < buffer.length; index += 1) {
    const line = buffer.getLine(index);
    if (line) text += `${line.translateToString(true)}\n`;
  }
  return text;
}

function openLog(): void {
  const text = collectLog();
  if (!text) {
    message.warning('没有可查看的终端内容');
    return;
  }
  logText.value = text;
  logOpen.value = true;
}

async function copyLogText(): Promise<void> {
  try {
    await navigator.clipboard.writeText(logText.value);
    message.success('终端日志已复制');
  } catch {
    message.error('复制失败，请手动选择内容');
  }
}

/* ------------------------------- 快捷高度 ------------------------------- */

let resizeStartY = 0;
let resizeStartPercent = 0;
let resizingQuick = false;

function startQuickResize(event: PointerEvent): void {
  event.preventDefault();
  const target = event.currentTarget as HTMLElement | null;
  target?.setPointerCapture?.(event.pointerId);
  resizeStartY = event.clientY;
  resizeStartPercent = quickPercent.value;
  resizingQuick = true;
  window.addEventListener('pointermove', onQuickResize, { passive: false });
  window.addEventListener('pointerup', stopQuickResize, { once: true });
  window.addEventListener('pointercancel', stopQuickResize, { once: true });
}

function onQuickResize(event: PointerEvent): void {
  event.preventDefault();
  const workspaceHeight = workspaceRef.value?.clientHeight || 500;
  const delta = ((resizeStartY - event.clientY) / workspaceHeight) * 100;
  quickPercent.value = Math.max(15, Math.min(70, Math.round(resizeStartPercent + delta)));
}

function stopQuickResize(): void {
  window.removeEventListener('pointermove', onQuickResize);
  resizingQuick = false;
  localStorage.setItem('haven:ssh-quick-percent', String(quickPercent.value));
  scheduleRefit();
}

const STATUS_TEXT: Record<TabStatus, string> = {
  connecting: '连接中…',
  open: '已连接',
  reconnecting: '正在重连…',
  closed: '已断开',
  error: '连接失败',
};

onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onDocumentPointerDown);
  window.removeEventListener('pointermove', onQuickResize);
  clearTabPressTimer();
  if (refitFrame) {
    cancelAnimationFrame(refitFrame);
    refitFrame = 0;
  }
  stopRepeat();
  for (const id of [...sessions.keys()]) destroy(id);
});

// 主题或缩放改变时，重新渲染终端并同步尺寸
watch(
  () => [settings.isDark, settings.accent, settings.scale],
  async () => {
    await nextTick();
    const theme = terminalTheme();
    const fontSize = terminalFontSize();
    for (const session of sessions.values()) {
      session.term.options.theme = theme;
      session.term.options.fontSize = fontSize;
      session.term.refresh(0, session.term.rows - 1);
    }
    scheduleRefit();
  },
);

// 容器尺寸、全宽/全高变化时，下一帧重新适配终端
watch(
  [height, fullWidth, fullHeight],
  () => {
    void nextTick(() => scheduleRefit());
  },
  { immediate: true },
);
</script>

<template>
  <div
    ref="root"
    class="ssh-app"
    :class="{ compact, 'full-width': fullWidth, 'full-height': fullHeight }"
  >
    <TopProgress :active="refreshing" />
    <div v-if="treeOpen" class="backdrop" @click="treeOpen = false" />

    <aside class="sidebar h-sidebar" :class="{ open: treeOpen }">
      <div class="side-head h-sidebar-head">
        <div class="side-actions h-sidebar-actions">
          <NDropdown
            trigger="click"
            size="small"
            :options="configMenuOptions"
            @select="onConfigMenu"
          >
            <NButton
              class="h-icon-btn"
              quaternary
              size="small"
              title="导入 / 导出配置"
              aria-label="导入 / 导出配置"
            >
              <template #icon><IconEllipsis /></template>
            </NButton>
          </NDropdown>
          <NButton
            class="h-icon-btn"
            quaternary
            size="small"
            title="新建分组"
            aria-label="新建分组"
            @click="startAddGroup()"
          >
            <template #icon><IconFolderPlus /></template>
          </NButton>
          <MultiSelectButton :active="treeSelecting" @toggle="toggleSelectMode" />
          <NButton
            class="h-icon-btn"
            quaternary
            size="small"
            title="新建主机"
            aria-label="新建主机"
            @click="startAddHost()"
          >
            <template #icon><IconPlus /></template>
          </NButton>
        </div>
      </div>

      <input
        ref="importInput"
        class="hidden-input"
        type="file"
        accept=".json,application/json"
        @change="onImportConfigChange"
      />

      <div class="side-search h-sidebar-search">
        <SearchInput
          v-model="hostSearchDraft"
          placeholder="搜索主机名称或地址"
          @search="applyHostSearch"
          @clear="clearHostSearch"
        />
      </div>

      <SelectionBar
        v-if="selectedHostCount > 0"
        :count="selectedHostCount"
        unit="台主机"
        :all-selected="allVisibleHostsSelected"
        @toggle-all="toggleAllTreeHosts"
        @clear="exitSelectMode"
      >
        <FolderSelect
          v-model="treeMoveTarget"
          size="tiny"
          :nodes="groups"
          root-label="根目录"
          root-value=""
          class="tree-move-select"
          placeholder="移动到"
          search-placeholder="搜索分组…"
          empty-text="没有匹配的分组"
        />
        <NButton size="tiny" :disabled="treeMoving" @click="moveSelectedTree">移动</NButton>
        <NButton size="tiny" type="error" ghost @click="removeSelectedTree">删除</NButton>
      </SelectionBar>

      <div
        ref="treeRef"
        class="tree"
        :class="{ 'root-drop': treeRootDrop }"
        :data-long-press-select="treeSelecting && selectedHostCount > 0 ? '' : undefined"
        @dragstart="onTreeDragStart"
        @dragover.prevent="onTreeDragOver"
        @dragleave="onTreeDragLeave"
        @drop.prevent="onTreeDrop"
        @dragend="resetTreeDrag"
      >
        <ListSkeleton v-if="initialLoading" variant="list" :count="6" />
        <CatEmpty
          v-else-if="filteredTree.length === 0 && filteredLoose.length === 0"
          size="xs"
          :text="hostSearch ? '没有匹配的主机' : '还没有主机'"
          :hint="hostSearch ? '换个关键词试试' : '点右上角 + 添加第一台主机'"
        />

        <SshGroupNodeItem
          v-for="node in filteredTree"
          :key="node.id"
          :node="node"
          :depth="0"
          :selected-host-id="activeTab?.host.id ?? null"
          :selected-group-id="selectedGroupId"
          :expanded="expanded"
          :selected-ids="selectedHostIds"
          :select-mode="treeSelecting"
          :drop-target-id="treeDropId"
          :drop-position="treeDropPosition"
          :query="hostSearch"
          @open-host="openHost"
          @toggle="toggleGroup"
          @select="onTreeSelect"
          @select-group="selectGroup"
          @add-host="startAddHost"
          @add-group="startAddGroup"
          @rename-group="startRenameGroup"
          @delete-group="removeGroup"
          @edit-host="startEditHost"
          @reset-host-key="resetHostKey"
          @delete-host="removeHost"
          @long-press="onTreeLongPress"
        />

        <div
          v-for="host in filteredLoose"
          :key="host.id"
          class="loose-host"
          :class="{
            active: activeTab?.host.id === host.id,
            selected: selectedHostIds.has(host.id),
            'drop-before': treeDropId === host.id && treeDropPosition === 'before',
            'drop-after': treeDropId === host.id && treeDropPosition === 'after',
          }"
          :data-ssh-kind="'host'"
          :data-ssh-id="host.id"
          :data-ssh-group-id="''"
          :draggable="canDragTree"
          v-long-press="() => onTreeLongPress(host.id)"
          @click="onLooseHostClick($event, host)"
        >
          <SelectionCheck
            v-if="treeSelecting"
            class="loose-check"
            :checked="selectedHostIds.has(host.id)"
            :label="`选择主机 ${host.title}`"
            @pick="onLooseHostCheck($event, host)"
          />
          <IconServer class="loose-icon" />
          <span class="loose-text">
            <MarqueeText class="loose-name" mode="hover" :speed="30">
              <HighlightText :text="host.title" :query="hostSearch" />
            </MarqueeText>
            <MarqueeText class="loose-address" mode="hover" :speed="30">
              <HighlightText
                :text="`${host.username}@${host.host}:${host.port}`"
                :query="hostSearch"
              />
            </MarqueeText>
          </span>
          <span class="loose-actions" @click.stop @dragstart.stop data-no-touch-drag>
            <NDropdown
              trigger="click"
              size="small"
              placement="bottom-end"
              :options="hostMenuOptions"
              @select="(key) => onLooseHostMenu(String(key), host)"
            >
              <NButton class="h-icon-btn" quaternary size="tiny" title="更多" aria-label="更多">
                <template #icon><IconEllipsis /></template>
              </NButton>
            </NDropdown>
          </span>
        </div>
      </div>

      <footer class="side-foot h-sidebar-foot">
        <span class="h-sidebar-foot-stats">
          {{ hosts.length }}/{{ sshHostLimit }} 台主机 · {{ groups.length }}/{{
            sshGroupLimit
          }}
          个分组 · 终端 {{ tabs.length }}/{{ maxTerminalTabs }}
        </span>
      </footer>
    </aside>

    <main class="main">
      <div class="tabs-bar">
        <NButton
          quaternary
          size="small"
          class="tree-toggle h-icon-btn"
          title="主机列表"
          aria-label="主机列表"
          @click="treeOpen = !treeOpen"
        >
          <template #icon><IconPanelLeft /></template>
        </NButton>

        <div ref="tabsScroller" class="tabs">
          <button
            v-for="tab in tabs"
            :key="tab.id"
            class="tab"
            :class="{
              active: tab.id === activeId,
              'tab-hidden': !visibleTabIds.includes(tab.id),
            }"
            :data-tab-id="tab.id"
            @click="onTabClick(tab.id)"
            @contextmenu.prevent.stop="openTabMenu($event, tab.id)"
            @pointerdown="onTabPointerDown($event, tab.id)"
            @pointermove="onTabPointerMove"
            @pointerup="clearTabPressTimer"
            @pointerleave="clearTabPressTimer"
            @pointercancel="clearTabPressTimer"
          >
            <i class="status-dot" :class="tab.status" />
            <MarqueeText class="tab-name" mode="hover" :speed="30" :text="tabLabel(tab)" />
            <span class="tab-close" title="关闭" @pointerdown.stop @click.stop="closeTab(tab.id)">
              <IconX />
            </span>
          </button>

          <NButton
            class="h-icon-btn tabs-add"
            quaternary
            size="small"
            title="新建连接"
            aria-label="新建连接"
            @click="startAddHost()"
          >
            <template #icon><IconPlus /></template>
          </NButton>
        </div>

        <NDropdown
          trigger="click"
          size="small"
          placement="bottom-end"
          :options="overflowMenuOptions"
          @select="onOverflowTabSelect"
        >
          <NButton
            class="h-icon-btn"
            quaternary
            size="tiny"
            title="标签页菜单"
            aria-label="标签页菜单"
          >
            <template #icon><IconEllipsis /></template>
          </NButton>
        </NDropdown>
      </div>

      <div ref="workspaceRef" class="workspace">
        <div class="terminal-shell">
          <div class="terminal-area">
            <div v-for="tab in tabs" :key="tab.id" v-show="tab.id === activeId" class="term-host">
              <div :ref="(el) => setTermEl(tab.id, el as Element | null)" class="term-mount" />
            </div>

            <div v-if="!tabs.length" class="placeholder">
              <CatEmpty text="终端还空着" hint="从左侧选一台主机，或先新建连接">
                <NButton size="small" type="primary" @click="startAddHost()">
                  <template #icon><IconPlus /></template>
                  新建连接
                </NButton>
              </CatEmpty>
            </div>

            <div
              v-else-if="activeTab && activeTab.status !== 'open'"
              class="overlay"
              :class="{
                passive: activeTab.status === 'connecting' || activeTab.status === 'reconnecting',
              }"
            >
              <div class="overlay-card">
                <span class="overlay-title">{{ STATUS_TEXT[activeTab.status] }}</span>
                <p v-if="activeTab.error" class="overlay-error">{{ activeTab.error }}</p>
                <p v-if="activeTab.status === 'closed'" class="overlay-error">
                  终端会话已结束，可以重新连接同一台主机。
                </p>
                <div class="overlay-actions">
                  <NButton
                    v-if="activeTab.status !== 'connecting'"
                    size="small"
                    type="primary"
                    @click="restart(activeTab)"
                  >
                    <template #icon><IconRefreshCw /></template>
                    重新连接
                  </NButton>
                  <NButton size="small" @click="closeTab(activeTab.id)">关闭标签</NButton>
                </div>
              </div>
            </div>
          </div>

          <div class="command-bar">
            <div class="command-input" :class="{ focus: command.length > 0 }">
              <span class="prompt">$</span>
              <input
                ref="commandInputRef"
                v-model="command"
                type="text"
                autocomplete="off"
                placeholder="输入命令，Enter 发送，↑↓ 切换历史"
                @keydown="handleCommandKey"
              />
              <NButton
                v-if="command"
                quaternary
                size="tiny"
                class="input-clear h-icon-btn"
                title="清空"
                aria-label="清空"
                @mousedown.prevent
                @click="clearCommand"
              >
                <template #icon><IconX /></template>
              </NButton>
            </div>

            <NButton
              class="h-icon-btn"
              quaternary
              size="small"
              type="primary"
              title="发送命令"
              aria-label="发送命令"
              @click="runCommandLine"
            >
              <template #icon><IconSend /></template>
            </NButton>

            <NButton
              class="h-icon-btn"
              :class="{ 'is-active': historyOpen }"
              quaternary
              size="tiny"
              title="历史命令"
              aria-label="历史命令"
              :aria-expanded="historyOpen"
              :disabled="history.length === 0"
              @click="historyOpen = !historyOpen"
            >
              <template #icon><IconHistory /></template>
            </NButton>
            <NButton
              class="h-icon-btn"
              quaternary
              size="small"
              title="查看终端日志"
              aria-label="查看终端日志"
              @click="openLog"
            >
              <template #icon><IconClipboardCopy /></template>
            </NButton>
            <NButton
              class="h-icon-btn"
              quaternary
              size="small"
              title="文件管理"
              aria-label="文件管理"
              :disabled="!activeTab"
              @click="fileManagerOpen = true"
            >
              <template #icon><IconFolderOpen /></template>
            </NButton>
            <NButton
              v-if="!compact"
              class="h-icon-btn"
              :class="{ 'is-active': fullWidth }"
              quaternary
              size="small"
              :type="fullWidth ? 'primary' : 'default'"
              title="全宽模式"
              aria-label="全宽模式"
              @click="fullWidth = !fullWidth"
            >
              <template #icon>
                <IconMaximize2 v-if="!fullWidth" />
                <IconMinimize2 v-else />
              </template>
            </NButton>
            <NButton
              class="h-icon-btn"
              :class="{ 'is-active': fullHeight }"
              quaternary
              size="small"
              :type="fullHeight ? 'primary' : 'default'"
              :title="fullHeight ? '显示快捷命令' : '隐藏快捷命令'"
              aria-label="切换快捷命令"
              @click="fullHeight = !fullHeight"
            >
              <template #icon>
                <IconArrowDown v-if="!fullHeight" />
                <IconArrowUp v-else />
              </template>
            </NButton>
          </div>

          <div v-if="historyOpen" class="history-layer" @click.self="historyOpen = false">
            <div class="history-panel" role="menu" aria-label="历史命令">
              <div class="history-head">
                <span>历史命令</span>
                <span v-if="historyKeyword" class="history-count">
                  {{ filteredHistory.length }}/{{ history.length }}
                </span>
              </div>
              <div class="history-search">
                <SearchInput
                  v-model="historySearch"
                  size="tiny"
                  placeholder="搜索历史命令"
                  aria-label="搜索历史命令"
                  :show-button="false"
                  @search="handleHistorySearch"
                />
              </div>
              <div class="history-list">
                <button
                  v-for="(item, index) in filteredHistory"
                  :key="`${index}:${item}`"
                  type="button"
                  class="history-item"
                  role="menuitem"
                  :title="item"
                  @click="selectHistory(item)"
                >
                  <HighlightText :text="item" :query="historyKeyword" />
                </button>
                <div v-if="filteredHistory.length === 0" class="history-empty">
                  没有匹配的历史命令
                </div>
              </div>
            </div>
          </div>
        </div>

        <div class="quick-footer" :style="{ height: `${quickPercent}%` }">
          <div class="quick-resize" title="拖动调整高度" @pointerdown="startQuickResize" />
          <div class="shortcut-bar">
            <div class="shortcut-keys">
              <button class="key-btn" @click="sendKey('Tab')">Tab</button>
              <button
                class="key-btn"
                :class="{ active: ctrlActive }"
                @mousedown.prevent
                @click="toggleModifier('ctrl')"
              >
                Ctrl
              </button>
              <button
                class="key-btn"
                :class="{ active: altActive }"
                @mousedown.prevent
                @click="toggleModifier('alt')"
              >
                Alt
              </button>
              <button class="key-btn" @click="sendKey('Escape')">Esc</button>
              <button
                class="key-btn key-icon"
                title="上"
                @pointerdown.prevent="startRepeat('ArrowUp')"
                @pointerup="stopRepeat"
                @pointerleave="stopRepeat"
                @pointercancel="stopRepeat"
              >
                <IconArrowUp />
              </button>
              <button
                class="key-btn key-icon"
                title="下"
                @pointerdown.prevent="startRepeat('ArrowDown')"
                @pointerup="stopRepeat"
                @pointerleave="stopRepeat"
                @pointercancel="stopRepeat"
              >
                <IconArrowDown />
              </button>
              <button
                class="key-btn key-icon"
                title="左"
                @pointerdown.prevent="startRepeat('ArrowLeft')"
                @pointerup="stopRepeat"
                @pointerleave="stopRepeat"
                @pointercancel="stopRepeat"
              >
                <IconArrowLeft />
              </button>
              <button
                class="key-btn key-icon"
                title="右"
                @pointerdown.prevent="startRepeat('ArrowRight')"
                @pointerup="stopRepeat"
                @pointerleave="stopRepeat"
                @pointercancel="stopRepeat"
              >
                <IconArrowRight />
              </button>
            </div>
            <MultiSelectButton
              class="shortcut-select"
              :active="quickSelecting"
              size="tiny"
              @toggle="toggleQuickSelectMode"
            />
          </div>

          <QuickCommandsBar
            :key="quickRefreshKey"
            ref="quickCommandsRef"
            v-model:select-mode="quickSelecting"
            @run="(value: string, enter: boolean) => sendToTerminal(value, enter)"
          />
        </div>
      </div>
    </main>

    <SshFileManager
      ref="fileManagerRef"
      v-model:show="fileManagerOpen"
      :host-id="activeTab?.host.id ?? ''"
      :host-title="activeTab?.title ?? ''"
    />

    <div
      v-if="tabMenu.show"
      class="tab-menu"
      :style="{ left: `${tabMenu.x}px`, top: `${tabMenu.y}px` }"
      @pointerdown.stop
      @contextmenu.prevent
    >
      <button type="button" @click="openTabMenuInNewTab">在新标签页打开</button>
      <span class="tab-menu-divider" />
      <button type="button" @click="runTabMenuAction('current')">关闭当前标签页</button>
      <button
        type="button"
        :disabled="!hasLeftTabs(tabMenu.tabId)"
        @click="runTabMenuAction('left')"
      >
        关闭左侧标签页
      </button>
      <button
        type="button"
        :disabled="!hasRightTabs(tabMenu.tabId)"
        @click="runTabMenuAction('right')"
      >
        关闭右侧标签页
      </button>
      <button
        type="button"
        :disabled="!hasOtherTabs(tabMenu.tabId)"
        @click="runTabMenuAction('others')"
      >
        关闭其他标签页
      </button>
      <span class="tab-menu-divider" />
      <button type="button" class="danger" @click="runTabMenuAction('all')">关闭全部标签页</button>
    </div>

    <div v-if="logOpen" class="log-overlay">
      <section class="log-panel">
        <header class="log-head">
          <span>终端日志</span>
          <span class="log-hint">可直接选择文本，或点击复制全部</span>
          <NButton size="tiny" @click="copyLogText">复制全部</NButton>
          <NButton
            class="h-icon-btn"
            quaternary
            size="tiny"
            title="关闭"
            aria-label="关闭"
            @click="logOpen = false"
          >
            <template #icon><IconX /></template>
          </NButton>
        </header>
        <pre class="log-content">{{ logText }}</pre>
      </section>
    </div>

    <!-- 主机编辑 -->
    <FormDialog
      :show="hostModal"
      :title="editingHost ? '编辑 SSH 主机' : '新建 SSH 主机'"
      width="md"
      @mask-click="confirmHostMask"
      @esc="closeHostNow"
      @update:show="(value) => !value && closeHostNow()"
    >
      <NForm label-placement="top" size="small">
        <div class="form-row">
          <FormField label="名称">
            <NInput v-model:value="hostForm.title" placeholder="我的服务器" />
          </FormField>
          <FormField label="分组">
            <FolderSelect
              :model-value="hostForm.groupId ?? ''"
              :nodes="groups"
              root-label="未分组"
              root-value=""
              placeholder="未分组"
              search-placeholder="搜索分组…"
              empty-text="还没有分组，可直接保存到「未分组」"
              @update:model-value="(value) => (hostForm.groupId = value || null)"
            />
          </FormField>
        </div>

        <div class="form-row">
          <FormField label="主机地址" class="grow">
            <NInput v-model:value="hostForm.host" placeholder="192.168.1.10 或 example.com" />
          </FormField>
          <FormField label="端口" class="port">
            <NInput v-model:value="hostForm.port" placeholder="22" />
          </FormField>
        </div>

        <FormField label="用户名">
          <NInput v-model:value="hostForm.username" placeholder="root" />
        </FormField>

        <FormField label="认证方式">
          <NRadioGroup v-model:value="hostForm.authType">
            <NRadioButton value="password">密码</NRadioButton>
            <NRadioButton value="key">私钥</NRadioButton>
          </NRadioGroup>
        </FormField>

        <FormField label="密码">
          <NInput
            v-model:value="hostForm.password"
            type="password"
            show-password-on="click"
            placeholder="SSH 登录密码"
          />
        </FormField>

        <FormField label="私钥">
          <div class="secret-row key-row">
            <NInput
              v-if="hostKeyVisible"
              v-model:value="hostForm.privateKey"
              type="textarea"
              :autosize="{ minRows: 4, maxRows: 10 }"
              placeholder="-----BEGIN OPENSSH PRIVATE KEY-----"
            />
            <NInput
              v-else
              :value="maskedPrivateKey"
              type="textarea"
              readonly
              :autosize="{ minRows: 4, maxRows: 10 }"
            />
            <div class="secret-actions">
              <NButton
                class="secret-btn"
                quaternary
                size="small"
                :title="hostKeyVisible ? '隐藏私钥' : '显示私钥'"
                :aria-label="hostKeyVisible ? '隐藏私钥' : '显示私钥'"
                @click="hostKeyVisible = !hostKeyVisible"
              >
                <template #icon>
                  <component :is="hostKeyVisible ? IconEyeOff : IconEye" />
                </template>
              </NButton>
            </div>
          </div>
        </FormField>

        <FormField label="私钥口令（可选）">
          <NInput
            v-model:value="hostForm.passphrase"
            type="password"
            show-password-on="click"
            placeholder="私钥口令"
          />
        </FormField>

        <p class="form-tip">
          密码和私钥可以同时保存，登录时使用当前选择的认证方式。凭据会使用 AES-256-GCM
          加密保存，可在编辑主机时查看或手动复制。
        </p>
      </NForm>

      <template #footer>
        <FormActions :loading="savingHost" @cancel="closeHostNow()" @submit="saveHost">
          <template #extra>
            <NButton size="small" :loading="testingHost" @click="testHost">测试连接</NButton>
          </template>
        </FormActions>
      </template>
    </FormDialog>

    <!-- 分组编辑 -->
    <FormDialog
      :show="groupModal"
      :title="editingGroup ? '重命名分组' : '新建分组'"
      width="sm"
      @mask-click="confirmSshGroupMask"
      @esc="closeSshGroupNow"
      @update:show="(value) => !value && closeSshGroupNow()"
    >
      <NForm label-placement="top" size="small">
        <FormField label="分组名称" required>
          <NInput v-model:value="groupForm.name" placeholder="生产环境" />
        </FormField>
        <FormField v-if="!editingGroup" label="上级分组">
          <FolderSelect
            :model-value="groupForm.parentId ?? ''"
            :nodes="groups"
            root-label="顶层分组"
            root-value=""
            placeholder="顶层分组"
            search-placeholder="搜索分组…"
            empty-text="还没有分组"
            @update:model-value="(value) => (groupForm.parentId = value || null)"
          />
        </FormField>
      </NForm>

      <template #footer>
        <FormActions @cancel="closeSshGroupNow()" @submit="saveGroup" />
      </template>
    </FormDialog>
  </div>
</template>

<style scoped>
.ssh-app {
  position: relative;
  display: flex;
  height: 100%;
  min-height: 0;
  overflow: hidden;
  background: var(--h-surface);
}

.hidden-input {
  display: none;
}

.tree {
  flex: 1;
  min-height: 0;
  padding: 0 0.375rem 0.5rem;
  overflow-y: auto;
}

.tree.root-drop {
  background: color-mix(in oklab, var(--h-primary) 8%, transparent);
  box-shadow: inset 0 0 0 1px var(--h-primary-border);
}

.tree-move-select {
  width: 10rem;
  max-width: 100%;
}

.side-hint {
  padding: 1rem 0.5rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
}

.loose-host {
  position: relative;
  display: flex;
  gap: 0.25rem;
  align-items: center;
  height: 2.5rem;
  padding: 0 0.25rem;
  color: var(--h-text-dim);
  cursor: pointer;
  border-radius: 0.375rem;
}

.loose-check {
  flex: none;
}

.loose-host:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.loose-host.active {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
}

.loose-host.selected {
  background: color-mix(in oklab, var(--h-primary) 12%, transparent);
}

.loose-host.drop-before::before,
.loose-host.drop-after::after {
  position: absolute;
  right: 0.25rem;
  left: 0.25rem;
  height: 2px;
  background: var(--h-primary);
  border-radius: 999px;
  content: '';
}

.loose-host.drop-before::before {
  top: -1px;
}

.loose-host.drop-after::after {
  bottom: -1px;
}

.loose-icon {
  flex-shrink: 0;
  font-size: 0.875rem;
}

.loose-text {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.125rem;
  min-width: 0;
}

.loose-name {
  min-width: 0;
  font-size: 0.8125rem;
}

.loose-address {
  min-width: 0;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
}

.loose-act {
  display: none;
  align-items: center;
  justify-content: center;
  width: 1.25rem;
  height: 1.25rem;
  font-size: 0.875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.25rem;
}

.loose-host:hover .loose-act {
  display: flex;
}

.loose-host.selected .loose-act {
  display: flex;
}

.loose-act:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.main {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
  overflow: hidden;
}

.tabs-bar {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  height: 2.75rem;
  padding-right: 0.375rem;
  padding-left: 0.5rem;
  background: var(--h-surface);
  border-bottom: 1px solid var(--h-border);
}

.tree-toggle {
  display: none;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 2rem;
  height: 2rem;
  margin-left: 0;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.tabs {
  position: relative;
  display: flex;
  flex: 1;
  gap: 0.1875rem;
  align-items: center;
  min-width: 0;
  padding: 0.25rem 0;
  overflow: hidden;
}

.tab.tab-hidden {
  position: absolute;
  visibility: hidden;
  pointer-events: none;
}

.tab {
  display: flex;
  flex-shrink: 0;
  gap: 0.3125rem;
  align-items: center;
  max-width: 11rem;
  height: 1.875rem;
  padding: 0 0.3125rem 0 0.5rem;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid transparent;
  border-radius: 0.375rem;
}

.tab:hover {
  background: var(--h-hover);
}

.tab.active {
  color: var(--h-text-strong);
  background: var(--h-surface-2);
  border-color: var(--h-border);
}

.status-dot {
  flex-shrink: 0;
  width: 0.4375rem;
  height: 0.4375rem;
  border-radius: 50%;
}

.status-dot.connecting {
  background: var(--h-warning);
}

.status-dot.reconnecting {
  background: var(--h-warning);
  animation: status-pulse 1.2s ease-in-out infinite;
}

@keyframes status-pulse {
  50% {
    opacity: 0.35;
  }
}

.status-dot.open {
  background: var(--h-success);
}

.status-dot.closed {
  background: var(--h-text-dim);
}

.status-dot.error {
  background: var(--h-danger);
}

.tab-name {
  flex: 1;
  min-width: 0;
}

.tab-close {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.125rem;
  height: 1.125rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  border-radius: 0.25rem;
  opacity: 0;
}

.tab:hover .tab-close,
.tab.active .tab-close {
  opacity: 1;
}

.tab-close:hover {
  color: var(--h-danger);
  background: var(--h-hover);
}

.tabs-add {
  position: sticky;
  right: 0;
  z-index: 1;
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
  margin-left: 0.25rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.tabs-more {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
  margin-left: 0.25rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.tabs-more:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.tab-menu {
  position: fixed;
  z-index: 3000;
  display: flex;
  flex-direction: column;
  min-width: 9.5rem;
  padding: 0.25rem;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
  box-shadow: var(--h-shadow);
}

.tab-menu button {
  height: 1.75rem;
  padding: 0 0.5rem;
  font-family: inherit;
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

.tab-menu button:disabled {
  cursor: not-allowed;
  opacity: 0.4;
}

.tab-menu button.danger {
  color: var(--h-danger);
}

.tab-menu-divider {
  height: 1px;
  margin: 0.25rem 0.25rem;
  background: var(--h-border);
}

@media (hover: none) {
  .loose-act {
    display: flex;
  }
}

.tabs-add:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.terminal-area {
  position: relative;
  flex: 1;
  min-height: 0;
  overflow: hidden;
  background: var(--h-surface);
}

.command-bar {
  display: flex;
  flex-shrink: 0;
  gap: 0.25rem;
  align-items: center;
  padding: 0.375rem 0.5rem;
  background: var(--h-surface);
  border-top: 1px solid var(--h-border);
}

.history-layer {
  position: absolute;
  inset: 0;
  z-index: 30;
  display: flex;
  align-items: flex-end;
  justify-content: flex-end;
  padding: 0.5rem 0.5rem 3.125rem;
}

.history-panel {
  display: flex;
  flex-direction: column;
  width: min(24rem, 100%);
  max-height: min(20rem, calc(100% - 3.625rem));
  overflow: hidden;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
  box-shadow: var(--h-shadow-strong);
}

.history-head {
  display: flex;
  flex-shrink: 0;
  gap: 0.5rem;
  align-items: center;
  justify-content: space-between;
  padding: 0.5rem 0.625rem 0.25rem;
  font-size: 0.6875rem;
  font-weight: 600;
  color: var(--h-text-dim);
}

.history-count {
  font-weight: 400;
  font-variant-numeric: tabular-nums;
}

.history-search {
  flex-shrink: 0;
  padding: 0 0.5rem 0.5rem;
  border-bottom: 1px solid var(--h-border);
}

.history-list {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
  padding: 0.25rem;
  overflow-y: auto;
  overscroll-behavior: contain;
}

.history-item {
  display: -webkit-box;
  flex-shrink: 0;
  width: 100%;
  padding: 0.4375rem 0.5rem;
  overflow: hidden;
  font-family: var(--h-font-mono, monospace);
  font-size: 0.75rem;
  line-height: 1.45;
  color: var(--h-text);
  text-align: left;
  word-break: break-word;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.3125rem;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 3;
}

.history-item:active {
  background: var(--h-hover);
}

.history-empty {
  padding: 1rem 0.5rem;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
}

@media (hover: hover) {
  .history-item:hover {
    color: var(--h-text-strong);
    background: var(--h-hover);
  }
}

.command-input {
  display: flex;
  flex: 1;
  gap: 0.375rem;
  align-items: center;
  min-width: 0;
  height: 2rem;
  padding: 0 0.5rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.4375rem;
}

.command-input:focus-within {
  border-color: var(--h-primary-border);
}

.prompt {
  flex-shrink: 0;
  font-family: var(--h-font-mono, monospace);
  font-size: 0.8125rem;
  color: var(--h-primary);
}

.command-input input {
  flex: 1;
  min-width: 0;
  font-family: var(--h-font-mono, monospace);
  font-size: 0.8125rem;
  color: var(--h-text);
  background: transparent;
  border: 0;
  outline: none;
}

.input-clear {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.125rem;
  height: 1.125rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.25rem;
}

.input-clear:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.cmd-btn {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.875rem;
  height: 1.875rem;
  font-size: 0.8125rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid transparent;
  border-radius: 0.375rem;
}

@media (hover: hover) {
  .cmd-btn:hover:not(:disabled):not(.active):not(.primary) {
    color: var(--h-text-strong);
    background: var(--h-hover);
    border-color: var(--h-border-strong);
  }
}

.cmd-btn.active {
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

@media (hover: hover) {
  .cmd-btn.active:hover:not(:disabled) {
    background: var(--h-primary-soft-hover);
  }
}

.cmd-btn:disabled {
  cursor: not-allowed;
  opacity: 0.35;
}

.cmd-btn.primary {
  color: var(--h-on-primary);
  background: var(--h-primary);
}

.cmd-btn.primary:hover {
  color: var(--h-on-primary);
  background: var(--h-primary-hover);
}

.shortcut-bar {
  display: flex;
  flex-shrink: 0;
  gap: 0.25rem;
  align-items: center;
  padding: 0.25rem 0.5rem;
  background: var(--h-surface);
}

.shortcut-keys {
  display: flex;
  flex: 1;
  gap: 0.25rem;
  align-items: center;
  min-width: 0;
  overflow-x: auto;
}

.shortcut-select {
  flex-shrink: 0;
}

.key-btn {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  min-width: 2rem;
  height: 1.5rem;
  padding: 0 0.4375rem;
  font-family: inherit;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.3125rem;
}

@media (hover: hover) {
  .key-btn:hover:not(.active) {
    color: var(--h-text-strong);
    background: var(--h-hover);
    border-color: var(--h-border-strong);
  }
}

.key-btn.active {
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

@media (hover: hover) {
  .key-btn.active:hover {
    background: var(--h-primary-soft-hover);
  }
}

.key-btn.key-icon {
  width: 1.75rem;
  padding: 0;
  font-size: 0.75rem;
}

.workspace {
  position: relative;
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
  overflow: hidden;
}

.terminal-shell {
  position: relative;
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
  overflow: hidden;
}

.quick-footer {
  position: relative;
  display: flex;
  flex-shrink: 0;
  flex-direction: column;
  min-height: 0;
  overflow: visible;
  background: var(--h-surface);
  border-top: 1px solid var(--h-border);
}

.quick-footer :deep(.quick-bar) {
  flex: 1;
  min-height: 0;
  overflow: hidden;
}

.quick-resize {
  position: absolute;
  top: -0.375rem;
  right: 0;
  left: 0;
  z-index: 5;
  height: 0.75rem;
  cursor: ns-resize;
  touch-action: none;
  user-select: none;
}

.quick-resize::after {
  position: absolute;
  top: 50%;
  left: 50%;
  width: 2rem;
  height: 0.1875rem;
  content: '';
  background: var(--h-border-strong);
  border-radius: 999rem;
  transform: translate(-50%, -50%);
  opacity: 0.7;
}

.quick-resize:hover {
  background: color-mix(in oklab, var(--h-primary) 20%, transparent);
}

.quick-resize:hover::after {
  background: var(--h-primary);
  opacity: 1;
}

.log-overlay {
  position: absolute;
  inset: 0;
  z-index: 35;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 0.75rem;
  background: rgba(2, 6, 16, 0.42);
}

.log-panel {
  display: flex;
  flex-direction: column;
  width: min(96%, 60rem);
  height: min(88%, 44rem);
  overflow: hidden;
  font-family: var(--h-font-mono, monospace);
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.75rem;
  box-shadow: var(--h-shadow-strong);
}

.log-head {
  display: flex;
  flex-shrink: 0;
  gap: 0.5rem;
  align-items: center;
  height: 2.5rem;
  padding: 0 0.75rem;
  font-size: 0.8125rem;
  font-weight: 600;
  color: var(--h-text-strong);
  border-bottom: 1px solid var(--h-border);
}

.log-hint {
  flex: 1;
  font-size: 0.625rem;
  font-weight: 400;
  color: var(--h-text-dim);
}

.log-btn {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  height: 1.625rem;
  padding: 0 0.5rem;
  font-family: inherit;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 0.3125rem;
}

.log-btn:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.log-content {
  flex: 1;
  min-height: 0;
  padding: 0.75rem;
  margin: 0;
  overflow: auto;
  font-family: inherit;
  font-size: 0.6875rem;
  line-height: 1.55;
  color: var(--h-text);
  white-space: pre-wrap;
  word-break: break-word;
  user-select: text;
  background: var(--h-surface-2);
}

/* 关闭按钮图标几何居中：naive 的 .n-icon-slot 静止态只有 top:50% 没有 translateY 补偿，
   过渡类移除后图标会偏下；让图标容器填满按钮并自行 flex 居中，不依赖过渡态 */
.log-head :deep(.n-button__icon) {
  width: 100% !important;
  height: 100% !important;
  display: flex !important;
  align-items: center !important;
  justify-content: center !important;
}

.log-head :deep(.n-icon-slot) {
  position: static !important;
  transform: none !important;
  width: 100% !important;
  height: 100% !important;
  display: flex !important;
  align-items: center !important;
  justify-content: center !important;
}

.ssh-app.full-width .sidebar {
  display: none;
}

.ssh-app.full-width .tree-toggle {
  display: none;
}

.ssh-app.full-height .shortcut-bar,
.ssh-app.full-height .quick-footer {
  display: none;
}

.term-host {
  position: absolute;
  inset: 0;
  padding: 0.5rem;
  background: var(--h-surface);
  touch-action: none;
}

.term-mount {
  width: 100%;
  height: 100%;
}

.term-mount :deep(.xterm) {
  height: 100%;
  background: transparent;
}

.term-mount :deep(.xterm-viewport) {
  background-color: var(--h-surface) !important;
}

.placeholder {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
  align-items: center;
  justify-content: center;
  padding: 1.5rem;
  text-align: center;
  color: var(--h-text-dim);
}

.placeholder-icon {
  font-size: 2.75rem;
  color: var(--h-primary);
  opacity: 0.75;
}

.placeholder h2 {
  margin: 0.375rem 0 0;
  font-size: 1rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.placeholder p {
  margin: 0 0 0.5rem;
  font-size: 0.75rem;
}

.overlay {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 1rem;
  background: var(--h-bg);
}

.overlay.passive {
  pointer-events: none;
  background: transparent;
}

.overlay-card {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  align-items: center;
  max-width: min(26rem, 100%);
  padding: 1.25rem 1.5rem;
  text-align: center;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.75rem;
  box-shadow: var(--h-shadow);
}

.overlay-title {
  font-size: 0.875rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.overlay-error {
  margin: 0;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  word-break: break-word;
}

.overlay-actions {
  display: flex;
  gap: 0.5rem;
}

.form-row {
  display: flex;
  gap: 0.5rem;
}

.form-row > :deep(.n-form-item) {
  flex: 1 1 0;
  min-width: 0;
}

.form-row .grow {
  flex: 3;
}

.form-row .port {
  flex: 1;
  max-width: 7rem;
}

.secret-row {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  width: 100%;
}

.secret-row > :deep(.n-input) {
  flex: 1 1 0;
  min-width: 0;
}

.secret-row.key-row {
  align-items: flex-start;
}

.secret-actions {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
}

.secret-btn {
  flex: none;
}

.form-tip {
  margin: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.backdrop {
  display: none;
}

.ssh-app.compact .tree-toggle {
  display: flex;
}

.ssh-app.compact .sidebar {
  position: absolute;
  top: 0;
  bottom: 0;
  left: 0;
  z-index: 20;
  width: var(--h-sidebar-compact-width);
  transform: translateX(-100%);
  transition: transform 0.2s ease;
}

.ssh-app.compact .sidebar.open {
  transform: none;
}

.ssh-app.compact .backdrop {
  position: absolute;
  inset: 0;
  z-index: 15;
  display: block;
  background: rgba(0, 0, 0, 0.45);
}

@media (max-width: 640px) {
  .form-row {
    flex-direction: column;
  }

  .field.port {
    max-width: none;
  }
}
</style>
