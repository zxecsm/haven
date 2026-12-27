<script setup lang="ts">
import { NButton, NVirtualList, useMessage } from 'naive-ui';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { isTouchPointer } from '@/composables/useTouchDrag';
import { computed, onMounted, ref, watch } from 'vue';
import { useStorage } from '@vueuse/core';

import { filesApi } from '@/api/files';
import BackToTop from '@/components/BackToTop.vue';
import CatEmpty from '@/components/CatEmpty.vue';
import ListSkeleton from '@/components/ListSkeleton.vue';
import { useVirtualScrollContainer } from '@/composables/useVirtualScrollContainer';
import SelectionBar from '@/components/SelectionBar.vue';
import TrashIcon from '@/components/ui/TrashIcon.vue';
import TopProgress from '@/components/TopProgress.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import { useSettingsStore } from '@/stores/settings';
import { useTaskStore } from '@/stores/tasks';
import type { TaskView, TrashItem } from '@/types/api';
import { resolveLongPressSelectAction } from '@/utils/longPress';
import { BASE_FONT_SIZE } from '@/utils/rem';
import { formatFullTime, formatRelativeTime } from '@/utils/relativeTime';
import { fileIcon, formatSize } from './icons';
import { setTrashCount } from './trashCount';

const emit = defineEmits<{ 'refresh-tree': [] }>();

const message = useMessage();
const dialog = useSafeDialog();
const tasks = useTaskStore();
const settings = useSettingsStore();
const mountedAt = Date.now();

function relativeTime(ms: number): string {
  return formatRelativeTime(ms);
}
const handledTasks = new Set<string>();
/** 已经按"开始运行"处理过的任务：彻底删除会先把条目改名隔离，行可以立刻消失 */
const startedTasks = new Set<string>();
/** 批量恢复 / 彻底删除时记下选中的 id，任务完成后直接从本地列表移除 */
const pendingTaskIds = new Map<string, string[]>();

const items = ref<TrashItem[]>([]);
const initialLoading = computed(() => loading.value && items.value.length === 0);
const refreshing = computed(() => loading.value && items.value.length > 0);
const total = ref(0);
const loading = ref(false);
const selected = ref<string[]>([]);
const selectedSet = computed(() => new Set(selected.value));
const selectionAnchor = ref<string | null>(null);
const pageSize = useStorage('haven:trash:pageSize', 50);
const nextCursor = ref<string | null>(null);
const loadingMore = ref(false);
const bodyRef = ref<HTMLElement | null>(null);
const trashListRef = ref<InstanceType<typeof NVirtualList> | null>(null);
const trashScrollContainer = useVirtualScrollContainer(trashListRef);
/** 虚拟列表行高：和原来的 32px 行高一致，按界面缩放取整 */
const trashRowSize = computed(() => Math.round(2 * BASE_FONT_SIZE * settings.scale));
const trashBottomInset = computed(() => Math.round(0.5 * BASE_FONT_SIZE * settings.scale));
const propsItem = ref<TrashItem | null>(null);
const propsOpen = ref(false);

const batchBusy = ref(false);

function openProperties(item: TrashItem): void {
  propsItem.value = item;
  propsOpen.value = true;
}

function fullDate(ms: number): string {
  return new Date(ms).toLocaleString('zh-CN', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  });
}

const allSelected = computed(
  () => items.value.length > 0 && items.value.every((item) => selectedSet.value.has(item.id)),
);

function onListScroll(event: Event): void {
  const element = event.target as HTMLElement | null;
  if (!element || !nextCursor.value || loading.value || loadingMore.value) return;
  if (element.scrollTop + element.clientHeight < element.scrollHeight - trashRowSize.value * 3) {
    return;
  }
  void loadMore();
}

async function loadMore(): Promise<void> {
  const cursor = nextCursor.value;
  if (!cursor || loading.value || loadingMore.value) return;

  loadingMore.value = true;
  try {
    const result = await filesApi.trashList(1, pageSize.value, cursor);
    const known = new Set(items.value.map((item) => item.id));
    items.value = [...items.value, ...result.items.filter((item) => !known.has(item.id))];
    total.value = result.total;
    setTrashCount(result.total);
    nextCursor.value = result.nextCursor;
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    loadingMore.value = false;
  }
}

function toggleSelect(id: string): void {
  if (selectedSet.value.has(id)) {
    selected.value = selected.value.filter((item) => item !== id);
    selectionAnchor.value = id;
    return;
  }

  selected.value = [...selected.value, id];
  selectionAnchor.value = id;
}

/** Shift 选择：从锚点到当前项之间的所有项（仅当前页） */
function selectRange(id: string): void {
  const list = items.value.map((item) => item.id);
  const to = list.indexOf(id);
  if (to < 0) return;

  const anchor = selectionAnchor.value;
  const from = anchor ? list.indexOf(anchor) : -1;
  if (from < 0) {
    selected.value = [id];
    selectionAnchor.value = id;
    return;
  }

  selected.value = list.slice(Math.min(from, to), Math.max(from, to) + 1);
}

/** 勾选热区由单元格处理，点偏一点也不会漏选 */
function onCheckboxClick(id: string, event: MouseEvent): void {
  event.stopPropagation();
  if (event.shiftKey) {
    selectRange(id);
    return;
  }
  toggleSelect(id);
}

/** 触摸端长按：未进入多选时选中并进入多选；已进入多选时做区间选择 */
function onRowLongPress(id: string): void {
  const isSelected = selectedSet.value.has(id);
  const action = resolveLongPressSelectAction({
    hasSelection: selected.value.length > 0,
    hasAnchor: Boolean(selectionAnchor.value),
    selected: isSelected,
  });
  if (action === 'enter') {
    if (!isSelected) toggleSelect(id);
    selectionAnchor.value = id;
    return;
  }
  if (action === 'reanchor') {
    selectionAnchor.value = id;
    return;
  }
  selectRange(id);
}

function onRowClick(id: string): void {
  if (selected.value.length > 0 && isTouchPointer()) toggleSelect(id);
}

function toggleSelectAll(): void {
  if (allSelected.value) {
    const pageIds = new Set(items.value.map((item) => item.id));
    selected.value = selected.value.filter((id) => !pageIds.has(id));
    return;
  }

  const pageIds = items.value.map((item) => item.id);
  selected.value = [...new Set([...selected.value, ...pageIds])];
}

function clearAllLocally(): void {
  items.value = [];
  total.value = 0;
  setTrashCount(0);
  nextCursor.value = null;
  selected.value = [];
  selectionAnchor.value = null;
  propsItem.value = null;
  propsOpen.value = false;
}

function removeIdsLocally(ids: string[]): void {
  if (ids.length === 0) return;

  const removed = new Set(ids);
  items.value = items.value.filter((item) => !removed.has(item.id));
  total.value = Math.max(0, total.value - removed.size);
  setTrashCount(total.value);
  selected.value = selected.value.filter((id) => !removed.has(id));
  if (selectionAnchor.value && removed.has(selectionAnchor.value)) selectionAnchor.value = null;
  if (propsItem.value && removed.has(propsItem.value.id)) {
    propsItem.value = null;
    propsOpen.value = false;
  }
}

async function applyFinishedTask(task: TaskView): Promise<void> {
  const ids = pendingTaskIds.get(task.id) ?? [];
  pendingTaskIds.delete(task.id);

  if (task.type === 'trash-empty') {
    clearAllLocally();
    return;
  }

  const detail = task.hasResult ? await tasks.loadDetail(task.id) : null;
  const result = detail?.result as
    { restored?: string[]; purged?: string[]; failed?: Array<{ id: string }> } | undefined;
  const failed = new Set(result?.failed?.map((item) => item.id) ?? []);
  const removedIds =
    task.type === 'trash-restore'
      ? ids.filter((id) => !failed.has(id))
      : (result?.purged ?? ids.filter((id) => !failed.has(id)));

  removeIdsLocally(removedIds);
}

/** 恢复任务依赖提交时记录的条目 id；完成推送若早于接口响应，需等 id 登记后再处理 */
function finishDoneTask(task: TaskView): void {
  if (handledTasks.has(task.id)) return;
  if (task.type === 'trash-restore' && !pendingTaskIds.has(task.id)) return;
  handledTasks.add(task.id);
  if (!task.finishedAt || task.finishedAt < mountedAt) {
    pendingTaskIds.delete(task.id);
    return;
  }

  message.success(
    task.type === 'trash-empty'
      ? '回收站已清空'
      : task.type === 'trash-restore'
        ? '已恢复选中的项目'
        : '已彻底删除选中的项目',
  );
  // 只从本地列表移除受影响项，保留已加载分页与滚动位置
  void applyFinishedTask(task);
  // 清空 / 彻底删除不影响可见目录树，恢复会新增条目
  if (task.type === 'trash-restore') emit('refresh-tree');
}

function processTask(task: TaskView): void {
  if (!['trash-empty', 'trash-restore', 'trash-purge'].includes(task.type)) return;

  // 彻底删除会先把条目改名隔离，记录此刻已经删掉：磁盘回收可能还要跑几分钟，
  // 列表不能一直挂着这些行（恢复要等真正完成，不改本地列表）
  if (task.status === 'running' && !startedTasks.has(task.id)) {
    startedTasks.add(task.id);
    if (task.type === 'trash-empty') clearAllLocally();
    else if (task.type === 'trash-purge') removeIdsLocally(pendingTaskIds.get(task.id) ?? []);
  }

  if (task.status !== 'done') {
    if (['error', 'cancelled', 'interrupted'].includes(task.status)) {
      pendingTaskIds.delete(task.id);
      // 失败 / 取消时本地已经移除的行可能还在服务端，回读一次对齐
      if (startedTasks.has(task.id) && task.type !== 'trash-restore') void load();
    }
    return;
  }
  finishDoneTask(task);
}

/** 接口响应后补处理一次：任务可能在后端立即完成，完成推送早于响应时 store 不会再触发 watch */
function syncReceivedTask(task: TaskView): void {
  const current = tasks.items.find((item) => item.id === task.id) ?? task;
  processTask(current);
}

watch(
  () => tasks.items.map((task) => `${task.id}:${task.status}`).join('|'),
  () => {
    for (const task of tasks.items) processTask(task);
  },
);

async function load(): Promise<void> {
  loading.value = true;
  selected.value = [];
  selectionAnchor.value = null;
  try {
    const result = await filesApi.trashList(1, pageSize.value);
    items.value = result.items;
    total.value = result.total;
    setTrashCount(result.total);
    nextCursor.value = result.nextCursor;
  } catch (error) {
    message.error((error as Error).message);
    items.value = [];
    total.value = 0;
    setTrashCount(0);
    nextCursor.value = null;
  } finally {
    loading.value = false;
  }
}

function restoreSelected(): void {
  const ids = [...selected.value];
  if (ids.length === 0 || batchBusy.value) return;

  dialog.warning({
    title: '批量恢复',
    content: `确定恢复选中的 ${ids.length} 项吗？若原位置已有同名文件，会自动重命名。`,
    positiveText: '恢复',
    negativeText: '取消',
    onPositiveClick: async () => {
      if (batchBusy.value) return;
      batchBusy.value = true;
      try {
        const { task } = await filesApi.restoreMany(ids, 'rename');
        pendingTaskIds.set(task.id, ids);
        tasks.receive(task);
        syncReceivedTask(task);
        message.success('已开始恢复');
      } catch (error) {
        message.error((error as Error).message);
      } finally {
        batchBusy.value = false;
      }
    },
  });
}

function purgeSelected(): void {
  const ids = [...selected.value];
  if (ids.length === 0 || batchBusy.value) return;

  dialog.warning({
    title: '彻底删除',
    content: `选中的 ${ids.length} 项将无法恢复，确定删除吗？`,
    positiveText: '彻底删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      if (batchBusy.value) return;
      batchBusy.value = true;
      try {
        const { task } = await filesApi.purgeMany(ids);
        pendingTaskIds.set(task.id, ids);
        // WS 推送通常早于接口响应：任务已经在跑时这里补一次本地移除
        if (task.status !== 'queued') {
          startedTasks.add(task.id);
          removeIdsLocally(ids);
        }
        tasks.receive(task);
        syncReceivedTask(task);
        message.success('已开始彻底删除');
      } catch (error) {
        message.error((error as Error).message);
      } finally {
        batchBusy.value = false;
      }
    },
  });
}

function empty(): void {
  if (total.value === 0 || batchBusy.value) return;

  dialog.warning({
    title: '清空回收站',
    content: `回收站里的 ${total.value} 项将被永久删除。`,
    positiveText: '清空',
    negativeText: '取消',
    onPositiveClick: async () => {
      if (batchBusy.value) return;
      batchBusy.value = true;
      try {
        const { task } = await filesApi.emptyTrash();
        if (task.status !== 'queued') {
          startedTasks.add(task.id);
          clearAllLocally();
        }
        tasks.receive(task);
        syncReceivedTask(task);
      } catch (error) {
        message.error((error as Error).message);
      } finally {
        batchBusy.value = false;
      }
    },
  });
}

onMounted(load);
</script>

<template>
  <div
    class="trash"
    data-long-press-always
    :data-long-press-select="selected.length > 0 ? '' : undefined"
  >
    <TopProgress :active="refreshing" />
    <header class="head">
      <span class="title">回收站</span>
      <button class="empty-btn" :disabled="total === 0 || batchBusy" @click="empty">
        <TrashIcon />
        清空回收站
      </button>
    </header>

    <SelectionBar
      v-if="selected.length > 0"
      :count="selected.length"
      :count-text="`已选 ${selected.length} 项`"
      :all-selected="allSelected"
      @toggle-all="toggleSelectAll"
      @clear="selected = []"
    >
      <NButton size="tiny" :loading="batchBusy" :disabled="batchBusy" @click="restoreSelected">
        恢复
      </NButton>
      <NButton
        size="tiny"
        type="error"
        ghost
        :loading="batchBusy"
        :disabled="batchBusy"
        @click="purgeSelected"
      >
        彻底删除
      </NButton>
    </SelectionBar>

    <div ref="bodyRef" class="body">
      <ListSkeleton v-if="initialLoading" variant="list" :count="8" />
      <CatEmpty
        v-else-if="total === 0"
        size="sm"
        text="回收站空空的"
        hint="删除的文件会先来这里待着"
      />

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
          <div class="name-col">名称</div>
          <div class="original-col">原位置</div>
          <div class="size-col">大小</div>
          <div class="time-col">删除时间</div>
        </div>

        <NVirtualList
          ref="trashListRef"
          class="list-virtual h-vl-inset-x"
          :style="{ '--trash-row-height': `${trashRowSize}px` }"
          :items="items"
          :item-size="trashRowSize"
          key-field="id"
          ignore-item-resize
          :padding-bottom="4 + trashBottomInset"
          @scroll="onListScroll"
        >
          <template #default="{ item }">
            <div
              class="list-row"
              v-long-press="() => onRowLongPress(item.id)"
              @click="onRowClick(item.id)"
            >
              <div class="check-col">
                <SelectionCheck
                  :checked="selectedSet.has(item.id)"
                  :label="`选择 ${item.name}`"
                  @pick="onCheckboxClick(item.id, $event)"
                />
              </div>
              <div class="name-col">
                <div class="name-inner">
                  <component :is="fileIcon(item.name, item.kind)" class="icon" />
                  <span :title="item.name">{{ item.name }}</span>
                </div>
              </div>
              <div class="original-col" :title="item.originalPath">{{ item.originalPath }}</div>
              <div class="size-col clickable" title="查看属性" @click="openProperties(item)">
                {{ item.kind === 'dir' ? '—' : formatSize(item.size) }}
              </div>
              <div
                class="time-col clickable"
                :title="`${formatFullTime(item.deletedAt)}（点击查看属性）`"
                @click="openProperties(item)"
              >
                {{ relativeTime(item.deletedAt) }}
              </div>
            </div>
          </template>
        </NVirtualList>

        <BackToTop :container="trashScrollContainer" />
      </div>
    </div>

    <FormDialog v-model:show="propsOpen" title="回收站属性" width="sm" mask-closable close-on-esc>
      <div v-if="propsItem" class="props">
        <div class="prop-row">
          <span class="prop-label">名称</span>
          <span class="prop-value">{{ propsItem.name }}</span>
        </div>
        <div class="prop-row">
          <span class="prop-label">类型</span>
          <span class="prop-value">{{ propsItem.kind === 'dir' ? '文件夹' : '文件' }}</span>
        </div>
        <div class="prop-row">
          <span class="prop-label">原位置</span>
          <span class="prop-value">{{ propsItem.originalPath }}</span>
        </div>
        <div class="prop-row">
          <span class="prop-label">大小</span>
          <span class="prop-value">
            {{
              propsItem.kind === 'dir'
                ? '文件夹（不统计大小）'
                : `${formatSize(propsItem.size)}（${propsItem.size.toLocaleString('zh-CN')} 字节）`
            }}
          </span>
        </div>
        <div class="prop-row">
          <span class="prop-label">删除时间</span>
          <span class="prop-value">{{ fullDate(propsItem.deletedAt) }}</span>
        </div>
        <div class="prop-row">
          <span class="prop-label">条目 ID</span>
          <span class="prop-value">{{ propsItem.id }}</span>
        </div>
      </div>
      <template #footer>
        <div class="dialog-actions">
          <NButton size="small" type="primary" @click="propsOpen = false">关闭</NButton>
        </div>
      </template>
    </FormDialog>
  </div>
</template>

<style scoped>
.trash {
  position: relative;
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}

.head {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: space-between;
  height: 2.75rem;
  padding: 0 0.75rem;
  border-bottom: 1px solid var(--h-border);
}

.title {
  font-size: 0.8125rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.head-actions {
  display: flex;
  gap: 0.375rem;
  align-items: center;
}

.check-col {
  width: 2rem;
  padding-right: 0.25rem;
  padding-left: 0.25rem;
  line-height: 0;
  text-align: center;
  vertical-align: middle;
}

.empty-btn {
  display: flex;
  gap: 0.25rem;
  align-items: center;
  height: 1.75rem;
  padding: 0 0.5rem;
  font-size: 0.6875rem;
  color: var(--h-danger);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.empty-btn:hover:not(:disabled) {
  background: color-mix(in oklab, var(--h-danger) 12%, transparent);
}

.empty-btn:disabled {
  cursor: not-allowed;
  opacity: 0.4;
}

.body {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
  /* 横向与底部不留白，让虚拟列表滚动条贴到面板右侧和底部；内容留白由列表内边距提供 */
  padding: 0.5rem 0 0;
  overflow: hidden;
}

.body > :not(.list) {
  width: auto;
  margin-right: 0.75rem;
  margin-left: 0.75rem;
}

.hint {
  padding: 2rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
}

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
  grid-template-columns: 2rem minmax(0, 30%) minmax(0, 1fr) 4rem 4.25rem;
  align-items: center;
}

.list-head {
  flex: none;
  padding-right: calc(0.75rem + var(--h-scrollbar-track));
  padding-left: 0.75rem;
  border-bottom: 1px solid var(--h-border);
}

.list-head > div {
  box-sizing: border-box;
  padding: 0.4375rem 0.5rem;
  overflow: hidden;
  font-weight: 500;
  color: var(--h-text-dim);
  text-align: left;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.list-head > div.check-col,
.list-row > div.check-col {
  padding: 0 0.25rem;
  line-height: 0;
  text-align: center;
}

.list-head .size-col,
.list-head .time-col {
  font-size: 0.625rem;
}

.list-virtual {
  --h-vl-padding-x: 0.75rem;
  flex: 1;
  min-height: 0;
}

.list-row {
  box-sizing: border-box;
  height: var(--trash-row-height, 2rem);
  border-bottom: 1px solid color-mix(in oklab, var(--h-border) 55%, transparent);
}

.list-row > div {
  box-sizing: border-box;
  padding: 0 0.5rem;
  overflow: hidden;
  color: var(--h-text-dim);
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* 只有文件名用正文颜色，大小 / 删除时间等次要列更淡 */
.list-row > div.name-col {
  color: var(--h-text);
}

.name-inner {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  min-width: 0;
}

.name-inner span {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.icon {
  flex: none;
  color: var(--h-text-dim);
}

.original-col {
  color: var(--h-text-dim);
}

.size-col,
.time-col {
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  white-space: nowrap;
}

.clickable {
  cursor: pointer;
}

.clickable:hover {
  color: var(--h-primary);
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

.list-head > div,
.list-row > div {
  vertical-align: middle;
}
</style>
