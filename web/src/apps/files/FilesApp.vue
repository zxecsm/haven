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
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';

import { filesApi } from '@/api/files';
import CatEmpty from '@/components/CatEmpty.vue';
import TrashIcon from '@/components/ui/TrashIcon.vue';
import { useAuthStore } from '@/stores/auth';
import { useWindowStore } from '@/stores/window';
import type { FileEntry } from '@/types/api';
import { dangerOption, dividerOption } from '@/utils/dropdown';
import { APP_COMPACT_WIDTH } from '@/utils/layout';
import { isPlayableVideo } from '@/utils/media';
import DirectoryTree from './DirectoryTree.vue';
import FileBrowser from './FileBrowser.vue';
import FileEditor from './FileEditor.vue';
import FilePreview from './FilePreview.vue';
import TrashView from './TrashView.vue';
import { fileIcon } from './icons';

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
  size: number;
  mtime: number;
  dirty: boolean;
  saving: boolean;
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
const windows = useWindowStore();

const tabs = ref<Tab[]>([]);
const activeId = ref<string | null>(null);
const treeRefresh = ref(0);
const clipboard = ref<{ mode: 'copy' | 'cut'; paths: string[] } | null>(null);
const scrollRestoreToken = ref(0);

const root = ref<HTMLElement>();
const tabsRef = ref<HTMLElement>();
const { width } = useElementSize(root);
const { width: tabsWidth } = useElementSize(tabsRef);
const compact = computed(() => width.value > 0 && width.value < APP_COMPACT_WIDTH);
const treeOpen = ref(false);

const opening = ref(false);
const tabMenuOpen = ref(false);

const activeTab = computed(() => tabs.value.find((tab) => tab.id === activeId.value) ?? null);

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
  activate(value);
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
function leaveGuard(action: () => void): void {
  const tab = activeTab.value;
  if (tab?.kind === 'file' && tab.dirty) {
    dialog.warning({
      title: '有未保存的修改',
      content: `「${tab.title}」还有未保存的改动，继续操作会关闭该标签并保存草稿。`,
      positiveText: '继续',
      negativeText: '取消',
      onPositiveClick: action,
    });
    return;
  }
  action();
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

function activate(id: string): void {
  activeId.value = id;
}

function openDir(path: string, options: { newTab?: boolean } = {}): void {
  leaveGuard(() => {
    const tab = activeTab.value;
    if (options.newTab || !tab) {
      const id = nextTabId();
      tabs.value.push(dirTab(id, path));
      activate(id);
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
      replaceTab(tab.id, dirTab(tab.id, path));
    }
    void filesApi.recordHistory(path).catch(() => undefined);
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
  void filesApi.recordHistory(path).catch(() => undefined);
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
      onPositiveClick: () => void doOpenFile(entry),
    });
    return;
  }
  await doOpenFile(entry);
}

async function doOpenFile(entry: FileEntry): Promise<void> {
  const current = activeTab.value;
  const id = current?.id ?? nextTabId();
  const sourceTab =
    current?.kind === 'dir' ? current : current?.kind === 'file' ? current.returnTab : undefined;
  const returnTab = sourceTab ? { ...sourceTab, history: [...sourceTab.history] } : undefined;

  const base: Omit<FileTab, 'content' | 'isText' | 'mtime' | 'size'> = {
    id,
    kind: 'file',
    path: entry.path,
    title: entry.name,
    ext: entry.ext,
    mime: entry.mime,
    dirty: false,
    saving: false,
    returnTab,
  };

  if (!entry.isText) {
    replaceTab(id, {
      ...base,
      isText: false,
      content: '',
      mtime: entry.mtime,
      size: entry.size,
    });
    activate(id);
    void filesApi.recordHistory(entry.path).catch(() => undefined);
    if (compact.value) treeOpen.value = false;
    return;
  }

  opening.value = true;
  try {
    const text = await filesApi.readText(entry.path);
    replaceTab(id, {
      ...base,
      isText: true,
      content: text.content,
      mtime: text.mtime,
      size: text.size,
    });
    activate(id);
    void filesApi.recordHistory(entry.path).catch(() => undefined);
    if (compact.value) treeOpen.value = false;
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    opening.value = false;
  }
}

async function openTreeFile(path: string): Promise<void> {
  try {
    const entry = await filesApi.stat(path);
    await openFile(entry);
  } catch (error) {
    message.error((error as Error).message);
  }
}

function openTrash(): void {
  leaveGuard(() => {
    const tab = activeTab.value;
    if (!tab) {
      const id = nextTabId();
      tabs.value.push({ id, kind: 'trash', path: '', title: '回收站' });
      activate(id);
    } else {
      replaceTab(tab.id, { id: tab.id, kind: 'trash', path: '', title: '回收站' });
      activate(tab.id);
    }
    if (compact.value) treeOpen.value = false;
  });
}

function openConfig(): void {
  if (auth.user?.role !== 'superadmin') {
    message.warning('只有超级管理员可以管理系统配置目录');
    return;
  }
  openDir('/.h_config');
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

  tabs.value.splice(index, 1);
  if (activeId.value !== id) return;

  const next = tabs.value[index] ?? tabs.value[index - 1] ?? null;
  activeId.value = next?.id ?? null;
}

function closeTab(id: string): void {
  const tab = tabs.value.find((item) => item.id === id);
  if (!tab) return;

  if (tab.kind === 'file' && tab.dirty) {
    dialog.warning({
      title: '关闭未保存的文件？',
      content: `「${tab.title}」还有未保存的改动，关闭后可从草稿恢复。`,
      positiveText: '关闭',
      negativeText: '取消',
      onPositiveClick: () => removeTab(id),
    });
    return;
  }

  removeTab(id);
}

/** 文件编辑器关闭时已经保存草稿，直接恢复来源目录标签 */
function closeFileTab(): void {
  const tab = activeTab.value;
  if (tab?.kind === 'file') removeTab(tab.id);
}

function batchClose(predicate: (tab: Tab, index: number) => boolean, label: string): void {
  const activeIndex = tabs.value.findIndex((tab) => tab.id === activeId.value);
  const targets = tabs.value.filter((tab, index) => predicate(tab, index));
  if (targets.length === 0) return;

  const apply = () => {
    const targetIds = new Set(targets.map((tab) => tab.id));
    for (const tab of targets) {
      if (tab.kind === 'file' && tab.dirty) {
        void filesApi.saveDraft(tab.path, tab.content).catch(() => undefined);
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

function onTrashed(paths: string[]): void {
  const affected = (path: string): boolean =>
    paths.some((target) => path === target || path.startsWith(`${target}/`));

  tabs.value = tabs.value.filter((tab) => tab.kind === 'trash' || !affected(tab.path));
  if (!tabs.value.some((tab) => tab.id === activeId.value)) {
    activeId.value = tabs.value[tabs.value.length - 1]?.id ?? null;
  }
  treeRefresh.value += 1;
}

function onEditorUpdate(content: string): void {
  const tab = activeTab.value;
  if (!tab || tab.kind !== 'file') return;
  tab.content = content;
  tab.dirty = true;
}

async function saveActive(): Promise<void> {
  const tab = activeTab.value;
  if (!tab || tab.kind !== 'file' || !tab.isText || !tab.dirty || tab.saving) return;

  tab.saving = true;
  try {
    const result = await filesApi.writeText(tab.path, tab.content);
    tab.mtime = result.mtime;
    tab.size = result.size;
    tab.dirty = false;
    void filesApi.removeDraft(tab.path).catch(() => undefined);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    tab.saving = false;
  }
}

useEventListener(window, 'keydown', (event: KeyboardEvent) => {
  if (!(event.ctrlKey || event.metaKey) || event.key.toLowerCase() !== 's') return;
  event.preventDefault();
  void saveActive();
});

onMounted(() => {
  openDir('/');
});

// 关闭窗口时把未保存的编辑内容尽力写回，避免直接丢失
onBeforeUnmount(() => {
  for (const tab of tabs.value) {
    if (tab.kind === 'file' && tab.isText && tab.dirty) {
      void filesApi.writeText(tab.path, tab.content).catch(() => undefined);
    }
  }
});
</script>

<template>
  <div ref="root" class="files-app" :class="{ compact }">
    <div v-if="treeOpen" class="backdrop" @click="treeOpen = false" />

    <aside class="sidebar" :class="{ open: treeOpen }">
      <DirectoryTree
        :active-path="activeTreePath"
        :refresh-token="treeRefresh"
        @open="openDir"
        @open-file="openTreeFile"
        @open-trash="openTrash"
        @open-config="openConfig"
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
        <div v-if="opening" class="opening">正在打开…</div>

        <FileBrowser
          v-if="activeTab?.kind === 'dir'"
          :key="activeTab.id"
          :tab-id="activeTab.id"
          :path="activeTab.path"
          :clipboard="clipboard"
          :can-go-back="canGoBack"
          :can-go-forward="canGoForward"
          :scroll-restore-token="scrollRestoreToken"
          @open-dir="openDir"
          @open-file="openFile"
          @set-clipboard="clipboard = $event"
          @trashed="onTrashed"
          @refresh-tree="treeRefresh += 1"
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
          :warning="
            activeTab.path.startsWith('/.h_config/')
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

.sidebar {
  display: flex;
  flex-shrink: 0;
  flex-direction: column;
  width: 15rem;
  min-height: 0;
  background: var(--h-surface);
  border-right: 1px solid var(--h-border);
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
  z-index: 5;
  padding: 0.25rem 0.625rem;
  font-size: 0.6875rem;
  color: var(--h-text);
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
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
  width: min(80%, 18rem);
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
