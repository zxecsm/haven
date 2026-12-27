<script setup lang="ts">
import { NButton, NDropdown, useMessage, type DropdownOption } from 'naive-ui';
import { onKeyStroke } from '@vueuse/core';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';

import IconBookmark from '~icons/lucide/bookmark';
import IconCopy from '~icons/lucide/copy';
import IconFile from '~icons/lucide/file';
import IconFolder from '~icons/lucide/folder';
import IconGlobe from '~icons/lucide/globe';
import IconLink from '~icons/lucide/link';
import IconLock from '~icons/lucide/lock';
import IconMoreHorizontal from '~icons/lucide/more-horizontal';
import IconNotebookPen from '~icons/lucide/notebook-pen';
import IconRefresh from '~icons/lucide/refresh-cw';

import { sharesApi } from '@/api/shares';
import { useClock } from '@/composables/useClock';
import CatEmpty from '@/components/CatEmpty.vue';
import MarqueeText from '@/components/ui/MarqueeText.vue';
import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import ListSkeleton from '@/components/ListSkeleton.vue';
import MultiSelectButton from '@/components/ui/MultiSelectButton.vue';
import SelectionBar from '@/components/SelectionBar.vue';
import TopProgress from '@/components/TopProgress.vue';
import VirtualList from '@/components/VirtualList.vue';
import type { VirtualListAnchor } from '@/composables/useVirtualListController';
import type { ShareItem, ShareKind } from '@/types/api';
import { dangerOption, dividerOption } from '@/utils/dropdown';
import { resolveLongPressSelectAction } from '@/utils/longPress';
import { writeClipboardText } from '@/utils/clipboard';
import { BASE_FONT_SIZE } from '@/utils/rem';
import { scrollListToTop } from '@/utils/scroll';
import { useRealtimeStore } from '@/stores/realtime';
import { useSettingsStore } from '@/stores/settings';

import ShareEditDialog from './ShareEditDialog.vue';

const message = useMessage();
const dialog = useSafeDialog();
const realtime = useRealtimeStore();
const settings = useSettingsStore();
const rootRef = ref<HTMLElement | null>(null);

const items = ref<ShareItem[]>([]);
const loading = ref(true);
const initialLoading = computed(() => loading.value && items.value.length === 0);
const refreshing = computed(() => loading.value && items.value.length > 0);
const error = ref('');

type ShareFilter = 'all' | 'notes' | 'bookmarks' | 'playlists' | 'files';
const filter = ref<ShareFilter>('all');
const SHARE_FILTER_KINDS: Record<Exclude<ShareFilter, 'all'>, ShareKind[]> = {
  notes: ['note', 'notebook'],
  bookmarks: ['bookmark_group'],
  playlists: ['playlist'],
  files: ['file', 'dir'],
};
const PAGE_SIZE = 60;
const total = ref(0);
const nextCursor = ref<string | null>(null);
const loadingMore = ref(false);
const listError = ref('');
const shareRowSize = computed(() => Math.round(3.6 * BASE_FONT_SIZE * settings.scale));
/** 列表底部留白移入滚动内容内部，滚动条贴面板底部 */
const shareListBottomInset = computed(() => Math.round(1.25 * BASE_FONT_SIZE * settings.scale));
const monthly = ref({ used: 0, limit: 0 });
const listRef = ref<{
  capturePosition: () => VirtualListAnchor;
  restorePosition: (anchor: VirtualListAnchor) => Promise<boolean>;
  getScrollContainer: () => HTMLElement | null | undefined;
  scrollToTop: () => void;
} | null>(null);
let loadSeq = 0;
let realtimeReloadTimer: ReturnType<typeof setTimeout> | null = null;

const selectedIds = ref<Set<string>>(new Set());
const selectionAnchor = ref<string | null>(null);
const selecting = ref(false);
const batchBusy = ref(false);
const editOpen = ref(false);
const editTarget = ref<ShareItem | null>(null);

const filterOptions: Array<{ key: ShareFilter; label: string }> = [
  { key: 'all', label: '全部' },
  { key: 'notes', label: '笔记' },
  { key: 'bookmarks', label: '书签' },
  { key: 'playlists', label: '歌单' },
  { key: 'files', label: '文件' },
];

const rowActionOptions: DropdownOption[] = [
  { label: '打开分享页', key: 'open' },
  { label: '编辑分享', key: 'edit' },
  dividerOption('divider-danger'),
  dangerOption('取消分享', 'revoke'),
];
const expiredRowActionOptions: DropdownOption[] = [
  { label: '编辑并重新启用', key: 'edit' },
  dividerOption('divider-danger'),
  dangerOption('取消分享', 'revoke'),
];

function rowActionOptionsFor(item: ShareItem): DropdownOption[] {
  return isExpired(item) ? expiredRowActionOptions : rowActionOptions;
}

const pageIds = computed(() => items.value.map((item) => item.id));
const selectedCount = computed(() => selectedIds.value.size);
const allSelected = computed(
  () => pageIds.value.length > 0 && pageIds.value.every((id) => selectedIds.value.has(id)),
);

const quotaText = computed(() => {
  if (monthly.value.limit <= 0) return `本月已创建 ${monthly.value.used} 条`;
  return `本月已创建 ${monthly.value.used} / ${monthly.value.limit} 条`;
});

/** 底部状态栏的总条数：跟随当前筛选条件 */
const countText = computed(() => (initialLoading.value ? '加载中…' : `共 ${total.value} 条分享`));

/** 定时刷新当前时间，让打开窗口期间到期的分享自动切换为过期样式 */
const now = useClock(30_000);

function kindLabel(kind: ShareKind): string {
  switch (kind) {
    case 'note':
      return '笔记';
    case 'notebook':
      return '笔记分类';
    case 'bookmark_group':
      return '书签';
    case 'playlist':
      return '歌单';
    case 'dir':
      return '文件夹';
    default:
      return '文件';
  }
}

function kindIcon(kind: ShareKind) {
  switch (kind) {
    case 'note':
      return IconNotebookPen;
    case 'notebook':
      return IconFolder;
    case 'bookmark_group':
      return IconBookmark;
    case 'playlist':
      return IconGlobe;
    case 'dir':
      return IconFolder;
    default:
      return IconFile;
  }
}

function formatDate(ms: number | null): string {
  if (!ms) return '—';
  return new Date(ms).toLocaleString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  });
}

function isExpired(item: ShareItem): boolean {
  return item.expiresAt !== null && item.expiresAt <= now.value.getTime();
}

function expiry(item: ShareItem): string {
  if (!item.expiresAt) return '永久有效';
  return isExpired(item) ? '已过期' : `至 ${formatDate(item.expiresAt)}`;
}

function requestPage(cursor: string | null) {
  return sharesApi.list({
    kinds: filter.value === 'all' ? undefined : SHARE_FILTER_KINDS[filter.value],
    page: 1,
    pageSize: PAGE_SIZE,
    cursor: cursor ?? undefined,
  });
}

async function load(): Promise<void> {
  const seq = ++loadSeq;
  loading.value = true;
  error.value = '';
  listError.value = '';
  try {
    const result = await requestPage(null);
    if (seq !== loadSeq) return;
    items.value = result.items;
    total.value = result.total;
    monthly.value = result.monthly;
    nextCursor.value = result.nextCursor;
    selectedIds.value = new Set();
    selectionAnchor.value = null;
    listRef.value?.scrollToTop();
  } catch (err) {
    if (seq === loadSeq) error.value = (err as Error).message;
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
    const result = await requestPage(cursor);
    if (seq !== loadSeq) return;
    const known = new Set(items.value.map((item) => item.id));
    items.value = [...items.value, ...result.items.filter((item) => !known.has(item.id))];
    total.value = result.total;
    nextCursor.value = result.nextCursor;
    monthly.value = result.monthly;
  } catch (err) {
    if (seq === loadSeq) listError.value = (err as Error).message;
  } finally {
    loadingMore.value = false;
  }
}

function scheduleRealtimeReload(): void {
  if (realtimeReloadTimer) clearTimeout(realtimeReloadTimer);
  realtimeReloadTimer = setTimeout(() => {
    realtimeReloadTimer = null;
    void reloadLoaded();
  }, 200);
}

function removeLocal(ids: string[]): void {
  const removed = new Set(ids);
  const before = items.value.length;
  items.value = items.value.filter((item) => !removed.has(item.id));
  total.value = Math.max(0, total.value - (before - items.value.length));
  selectedIds.value = new Set([...selectedIds.value].filter((id) => !removed.has(id)));
  if (selectionAnchor.value && removed.has(selectionAnchor.value)) selectionAnchor.value = null;
}

/** 刷新到当前已加载深度，并按可见项锚点还原滚动位置 */
async function reloadLoaded(): Promise<void> {
  const depth = Math.max(PAGE_SIZE, items.value.length);
  const anchor = listRef.value?.capturePosition() ?? null;
  const seq = ++loadSeq;
  loading.value = true;
  listError.value = '';
  try {
    const collected: ShareItem[] = [];
    let cursor: string | null = null;
    let latestTotal = total.value;
    let latestCursor: string | null = null;

    for (let page = 0; page < 30; page += 1) {
      const result = await requestPage(cursor);
      if (seq !== loadSeq) return;
      latestTotal = result.total;
      collected.push(...result.items);
      latestCursor = result.nextCursor;
      monthly.value = result.monthly;
      if (collected.length >= depth || !latestCursor) break;
      cursor = latestCursor;
    }

    items.value = collected;
    total.value = latestTotal;
    nextCursor.value = latestCursor;
    const remaining = new Set(collected.map((item) => item.id));
    selectedIds.value = new Set([...selectedIds.value].filter((id) => remaining.has(id)));
    if (selectionAnchor.value && !remaining.has(selectionAnchor.value)) {
      selectionAnchor.value = null;
    }
    if (anchor) {
      await nextTick();
      await listRef.value?.restorePosition(anchor);
    }
  } catch (err) {
    if (seq === loadSeq) {
      listError.value = (err as Error).message;
      message.error((err as Error).message);
    }
  } finally {
    if (seq === loadSeq) loading.value = false;
  }
}

function chooseFilter(key: ShareFilter): void {
  if (filter.value === key) return;
  filter.value = key;
  void load();
  scrollListToTop(rootRef.value);
}

function toggleSelected(id: string): void {
  const next = new Set(selectedIds.value);
  if (next.has(id)) {
    next.delete(id);
  } else {
    next.add(id);
  }
  selectedIds.value = next;
  selectionAnchor.value = id;
}

function selectRange(id: string): void {
  const list = pageIds.value;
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

function onPick(item: ShareItem, event: MouseEvent): void {
  event.preventDefault();
  if (event.shiftKey) selectRange(item.id);
  else toggleSelected(item.id);
}

function onRowClick(item: ShareItem, event: MouseEvent): void {
  if (!selecting.value) return;
  const target = event.target as HTMLElement | null;
  if (target?.closest('button, a, input, label, .actions')) return;
  event.preventDefault();
  if (event.shiftKey) selectRange(item.id);
  else toggleSelected(item.id);
}

/** 触摸端长按分享行：未进入多选时选中并进入多选；已进入多选时做区间选择 */
function onRowLongPress(item: ShareItem): void {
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

function toggleAll(): void {
  if (allSelected.value) {
    clearSelection();
    return;
  }
  selectedIds.value = new Set(pageIds.value);
  selectionAnchor.value = pageIds.value[0] ?? null;
}

function clearSelection(): void {
  selectedIds.value = new Set();
  selectionAnchor.value = null;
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

async function copy(item: ShareItem): Promise<void> {
  if (isExpired(item)) return;
  try {
    await writeClipboardText(`${location.origin}${item.url}`);
    message.success('分享链接已复制');
  } catch (error) {
    message.error((error as Error).message);
  }
}

async function copyDirect(item: ShareItem): Promise<void> {
  if (item.kind !== 'file' || item.hasPassword || isExpired(item)) return;
  try {
    await writeClipboardText(`${location.origin}/api/public/shares/${item.token}/download`);
    message.success('文件直链已复制');
  } catch (error) {
    message.error((error as Error).message);
  }
}

function open(item: ShareItem): void {
  if (isExpired(item)) return;
  window.open(item.url, '_blank', 'noopener,noreferrer');
}

function edit(item: ShareItem): void {
  editTarget.value = item;
  editOpen.value = true;
}

function onRowAction(item: ShareItem, key: string | number): void {
  if (key === 'open') open(item);
  else if (key === 'edit') edit(item);
  else if (key === 'revoke') revoke(item);
}

function revoke(item: ShareItem): void {
  dialog.warning({
    title: '取消分享',
    content: `确定取消「${item.title}」的分享链接吗？取消后链接立即失效。`,
    positiveText: '取消分享',
    negativeText: '保留',
    onPositiveClick: async () => {
      try {
        await sharesApi.revoke(item.id);
        message.success('分享已取消');
        removeLocal([item.id]);
      } catch (err) {
        message.error((err as Error).message);
      }
    },
  });
}

function revokeSelected(): void {
  const ids = [...selectedIds.value];
  if (ids.length === 0 || batchBusy.value) return;
  dialog.warning({
    title: '批量取消分享',
    content: `确定取消选中的 ${ids.length} 条分享吗？取消后链接立即失效。`,
    positiveText: '全部取消',
    negativeText: '保留',
    onPositiveClick: async () => {
      batchBusy.value = true;
      try {
        const result = await sharesApi.revokeMany(ids);
        message.success(`已取消 ${result.revoked} 条分享`);
        removeLocal(ids);
      } catch (err) {
        message.error((err as Error).message);
      } finally {
        batchBusy.value = false;
      }
    },
  });
}

function onSaved(item: ShareItem): void {
  const index = items.value.findIndex((entry) => entry.id === item.id);
  if (index >= 0) {
    // 原地替换，不重拉列表
    items.value = items.value.map((entry) => (entry.id === item.id ? item : entry));
    return;
  }
  if (filter.value === 'all' || SHARE_FILTER_KINDS[filter.value].includes(item.kind)) {
    items.value = [item, ...items.value];
    total.value += 1;
  }
}

watch(
  () => realtime.lastEvent,
  (event) => {
    if (event?.topic !== 'shares') return;
    scheduleRealtimeReload();
  },
);

watch(
  () => realtime.resyncSeq,
  () => {
    scheduleRealtimeReload();
  },
);

onMounted(() => void load());
onBeforeUnmount(() => {
  if (realtimeReloadTimer) {
    clearTimeout(realtimeReloadTimer);
    realtimeReloadTimer = null;
  }
});
</script>

<template>
  <div ref="rootRef" class="shares-app">
    <TopProgress :active="refreshing || loadingMore" />
    <header class="head">
      <span class="quota" title="取消或过期的分享也会计入当月创建额度">{{
        quotaText
      }}</span>
      <div class="filters">
        <button
          v-for="option in filterOptions"
          :key="option.key"
          class="filter"
          :class="{ active: filter === option.key }"
          @click="chooseFilter(option.key)"
        >
          {{ option.label }}
        </button>
      </div>
      <MultiSelectButton :active="selecting" @toggle="toggleSelectMode" />
      <NButton
        quaternary
        size="small"
        class="refresh h-icon-btn"
        title="刷新"
        aria-label="刷新"
        :loading="loading"
        :disabled="loading"
        @click="load"
      >
        <template #icon><IconRefresh /></template>
      </NButton>
    </header>

    <SelectionBar
      v-if="selectedCount > 0"
      :count="selectedCount"
      unit="条"
      :all-selected="allSelected"
      @toggle-all="toggleAll"
      @clear="exitSelectMode"
    >
      <NButton size="tiny" type="error" ghost :disabled="batchBusy" @click="revokeSelected">
        取消分享
      </NButton>
    </SelectionBar>

    <ListSkeleton v-if="initialLoading" variant="list" :count="8" />
    <p v-else-if="error" class="hint error">{{ error }}</p>

    <VirtualList
      v-else
      ref="listRef"
      class="h-share-list"
      data-long-press-always
      :data-long-press-select="selecting && selectedIds.size > 0 ? '' : undefined"
      padding-x="1.125rem"
      :items="items"
      :item-size="shareRowSize"
      item-resizable
      key-field="id"
      :has-more="Boolean(nextCursor)"
      :loading-more="loadingMore"
      :load-error="listError"
      :padding-bottom="6 + shareListBottomInset"
      @load-more="loadMore"
    >
      <template #default="{ item }">
        <article
          class="row"
          :class="{ selected: selectedIds.has(item.id), expired: isExpired(item) }"
          v-long-press="() => onRowLongPress(item)"
          @click="onRowClick(item, $event)"
        >
          <SelectionCheck
            v-if="selecting"
            class="pick"
            :checked="selectedIds.has(item.id)"
            :label="`选择 ${item.title}`"
            @pick="onPick(item, $event)"
          />
          <span class="kind-icon"><component :is="kindIcon(item.kind)" /></span>
          <div class="body">
            <div class="line">
              <MarqueeText class="name" mode="hover" :speed="30" :text="item.title" />
              <span class="kind">{{ kindLabel(item.kind) }}</span>
              <span v-if="item.hasPassword" class="badge"><IconLock /> 密码</span>
            </div>
            <div class="meta">
              <span :class="{ expired: isExpired(item) }">{{ expiry(item) }}</span>
              <span>创建于 {{ formatDate(item.createdAt) }}</span>
              <span>{{ item.views }} 次访问</span>
              <span v-if="item.kind === 'file' || item.kind === 'dir'">
                {{ item.downloads }} 次下载
              </span>
            </div>
          </div>
          <div class="actions" @click.stop>
            <NButton
              v-if="!isExpired(item)"
              class="h-icon-btn"
              quaternary
              size="tiny"
              title="复制链接"
              aria-label="复制链接"
              @click="copy(item)"
            >
              <template #icon><IconCopy /></template>
            </NButton>
            <NButton
              class="h-icon-btn"
              v-if="item.kind === 'file' && !item.hasPassword && !isExpired(item)"
              quaternary
              size="tiny"
              title="复制文件直链"
              aria-label="复制文件直链"
              @click="copyDirect(item)"
            >
              <template #icon><IconLink /></template>
            </NButton>
            <NDropdown
              trigger="click"
              size="small"
              placement="bottom-end"
              :options="rowActionOptionsFor(item)"
              @select="(key) => onRowAction(item, key)"
            >
              <NButton class="h-icon-btn" quaternary size="tiny" title="更多" aria-label="更多">
                <template #icon><IconMoreHorizontal /></template>
              </NButton>
            </NDropdown>
          </div>
        </article>
      </template>

      <template #empty>
        <CatEmpty
          :text="filter === 'all' ? '还没有分享，猫帮你看着' : '这个分类还没有分享'"
          hint="可以在笔记、书签、歌单或文件管理器里创建"
        />
      </template>
    </VirtualList>

    <footer class="status-foot">
      <span class="foot-count">{{ countText }}</span>
    </footer>

    <ShareEditDialog v-model:show="editOpen" :share="editTarget" @saved="onSaved" />
  </div>
</template>

<style scoped>
.shares-app {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
  height: 100%;
  min-height: 0;
  /* 横向与底部不留白，让虚拟列表滚动条贴到面板右侧和底部；内容留白由列表内边距提供 */
  padding: 1rem 0 0;
  overflow: hidden;
}

.shares-app > :not(.h-share-list):not(.top-progress):not(.status-foot) {
  width: auto;
  margin-right: 1.125rem;
  margin-left: 1.125rem;
}

.status-foot {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: flex-end;
  padding: 0.375rem 1.125rem;
  /* 抵消父级 flex gap，让状态栏紧贴列表区域底部 */
  margin-top: -0.75rem;
  background: var(--h-surface);
  border-top: 1px solid var(--h-border);
}

.foot-count {
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.h-share-list {
  --h-vl-padding-x: 1.125rem;
  flex: 1;
  min-height: 0;
}

.head {
  display: flex;
  flex-wrap: wrap;
  gap: 0.75rem;
  align-items: center;
}

.quota {
  padding: 0.0625rem 0.375rem;
  font-size: 0.625rem;
  font-weight: 500;
  color: var(--h-text-dim);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 999px;
}

.filters {
  display: flex;
  flex-wrap: nowrap;
  gap: 0.25rem;
  min-width: 0;
  max-width: 100%;
  padding: 0.1875rem;
  margin-left: auto;
  overflow-x: auto;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.filter {
  flex-shrink: 0;
  height: 1.625rem;
  padding: 0 0.5625rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.filter:hover {
  color: var(--h-text);
}

.filter.active {
  color: var(--h-text-strong);
  background: var(--h-surface);
}

.refresh {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 1.875rem;
  height: 1.875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 0.4375rem;
}

.refresh:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.list {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
}

.row {
  display: flex;
  gap: 0.625rem;
  align-items: center;
  padding: 0.625rem 0.75rem;
  margin-bottom: 0.375rem;
  cursor: default;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.625rem;
}

.row.expired {
  background: color-mix(in oklab, var(--h-danger) 5%, var(--h-surface-2));
  border-color: var(--h-danger-border);
}

.row.expired .kind-icon {
  color: var(--h-danger);
  background: var(--h-danger-soft);
}

.row.expired .name {
  color: var(--h-text-dim);
}

.row.selected {
  border-color: var(--h-primary);
  box-shadow: 0 0 0 1px var(--h-primary-border);
}

.pick {
  flex: none;
}

.kind-icon {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 2rem;
  height: 2rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-radius: 0.5rem;
}

.body {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.25rem;
  min-width: 0;
}

.line {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  min-width: 0;
}

.name {
  min-width: 0;
  font-size: 0.8125rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.kind {
  flex: none;
  padding: 0.0625rem 0.3125rem;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  background: var(--h-surface);
  border-radius: 0.25rem;
}

.badge {
  display: inline-flex;
  flex: none;
  gap: 0.125rem;
  align-items: center;
  padding: 0.0625rem 0.3125rem;
  font-size: 0.5625rem;
  color: var(--h-warning);
  background: color-mix(in oklab, var(--h-warning) 14%, transparent);
  border-radius: 0.25rem;
}

.badge svg {
  width: 0.625rem;
  height: 0.625rem;
}

.meta {
  display: flex;
  flex-wrap: wrap;
  gap: 0.625rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.meta .expired {
  font-weight: 600;
  color: var(--h-danger);
}

.actions {
  display: flex;
  flex: none;
  gap: 0.25rem;
  opacity: 0;
  transition: opacity 0.12s ease;
}

.row:hover .actions {
  opacity: 1;
}

.actions button {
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
}

.actions button:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.hint {
  padding: 2rem 1rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
}

.hint.error {
  color: var(--h-danger);
}

@media (max-width: 520px) {
  .filters {
    width: 100%;
    margin-left: 0;
  }

  .refresh {
    margin-left: auto;
  }

  .kind-icon {
    display: none;
  }
}

@media (hover: none) {
  .actions {
    opacity: 1;
  }
}
</style>
