<script setup lang="ts">
import { NButton, NVirtualList, useMessage } from 'naive-ui';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { computed, nextTick, onMounted, ref, watch } from 'vue';
import { useStorage } from '@vueuse/core';

import { filesApi } from '@/api/files';
import CatEmpty from '@/components/CatEmpty.vue';
import ListSkeleton from '@/components/ListSkeleton.vue';
import TrashIcon from '@/components/ui/TrashIcon.vue';
import TopProgress from '@/components/TopProgress.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import { useSettingsStore } from '@/stores/settings';
import { useTaskStore } from '@/stores/tasks';
import type { TrashItem } from '@/types/api';
import { BASE_FONT_SIZE } from '@/utils/rem';
import { formatFullTime, formatRelativeTime } from '@/utils/relativeTime';
import { fileIcon, formatSize } from './icons';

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
/** 虚拟列表行高：和原来的 32px 行高一致，按界面缩放取整 */
const trashRowSize = computed(() => Math.round(2 * BASE_FONT_SIZE * settings.scale));
const propsItem = ref<TrashItem | null>(null);
const propsOpen = ref(false);

/** 和后端批量操作保持一致：一次最多 200 条 */
const SELECT_LIMIT = 200;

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

function scrollElement(): HTMLElement | null {
  return trashListRef.value?.getScrollContainer() ?? bodyRef.value;
}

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

  if (selected.value.length >= SELECT_LIMIT) {
    message.warning(`一次最多选择 ${SELECT_LIMIT} 项`);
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

  const start = Math.min(from, to);
  const end = Math.max(from, to);
  const range = list.slice(start, end + 1);
  if (range.length > SELECT_LIMIT) {
    message.warning(`一次最多选择 ${SELECT_LIMIT} 项`);
    return;
  }
  selected.value = range;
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

function toggleSelectAll(): void {
  if (allSelected.value) {
    const pageIds = new Set(items.value.map((item) => item.id));
    selected.value = selected.value.filter((id) => !pageIds.has(id));
    return;
  }

  const pageIds = items.value.map((item) => item.id);
  const merged = [...new Set([...selected.value, ...pageIds])];
  if (merged.length > SELECT_LIMIT) {
    selected.value = merged.slice(0, SELECT_LIMIT);
    message.warning(`一次最多选择 ${SELECT_LIMIT} 项，已取消多余的选中`);
    return;
  }
  selected.value = merged;
}

watch(
  () => tasks.items.map((task) => `${task.id}:${task.status}`).join('|'),
  () => {
    for (const task of tasks.items) {
      if (!['trash-empty', 'trash-restore', 'trash-purge'].includes(task.type)) continue;
      if (task.status !== 'done') continue;
      if (handledTasks.has(task.id)) continue;
      handledTasks.add(task.id);
      if (!task.finishedAt || task.finishedAt < mountedAt) continue;

      message.success(
        task.type === 'trash-empty'
          ? '回收站已清空'
          : task.type === 'trash-restore'
            ? '已恢复选中的项目'
            : '已彻底删除选中的项目',
      );
      void reloadPreserving();
      emit('refresh-tree');
    }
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
    nextCursor.value = result.nextCursor;
  } catch (error) {
    message.error((error as Error).message);
    items.value = [];
    total.value = 0;
    nextCursor.value = null;
  } finally {
    loading.value = false;
  }
}

/** 重载到当前已加载深度并保持滚动位置 */
async function reloadPreserving(): Promise<void> {
  const top = scrollElement()?.scrollTop ?? 0;
  const depth = Math.max(pageSize.value, items.value.length);
  loading.value = true;
  try {
    const collected: TrashItem[] = [];
    let cursor: string | null = null;
    let latestTotal = total.value;
    let latestCursor: string | null = null;

    for (let page = 0; page < 30; page += 1) {
      const result = await filesApi.trashList(1, pageSize.value, cursor ?? undefined);
      latestTotal = result.total;
      collected.push(...result.items);
      latestCursor = result.nextCursor;
      if (collected.length >= depth || !latestCursor) break;
      cursor = latestCursor;
    }

    items.value = collected;
    total.value = latestTotal;
    nextCursor.value = latestCursor;
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    loading.value = false;
    // 删除 / 恢复后列表会收缩，尽量回到原来的滚动位置而不是跳回顶部
    await nextTick();
    const element = scrollElement();
    if (element) element.scrollTop = Math.min(top, element.scrollHeight);
  }
}

function restoreSelected(): void {
  const ids = selected.value.slice(0, SELECT_LIMIT);
  if (ids.length === 0) return;

  dialog.warning({
    title: '批量恢复',
    content: `确定恢复选中的 ${ids.length} 项吗？若原位置已有同名文件，会自动重命名。`,
    positiveText: '恢复',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        const { task } = await filesApi.restoreMany(ids, 'rename');
        tasks.receive(task);
        message.success('已开始恢复');
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

function purgeSelected(): void {
  const ids = selected.value.slice(0, SELECT_LIMIT);
  if (ids.length === 0) return;

  dialog.warning({
    title: '彻底删除',
    content: `选中的 ${ids.length} 项将无法恢复，确定删除吗？`,
    positiveText: '彻底删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        const { task } = await filesApi.purgeMany(ids);
        tasks.receive(task);
        message.success('已开始彻底删除');
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

function empty(): void {
  if (total.value === 0) return;

  dialog.warning({
    title: '清空回收站',
    content: `回收站里的 ${total.value} 项将被永久删除。`,
    positiveText: '清空',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        const { task } = await filesApi.emptyTrash();
        tasks.receive(task);
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

onMounted(load);
</script>

<template>
  <div class="trash">
    <TopProgress :active="refreshing" />
    <header class="head">
      <span class="title">回收站</span>
      <button class="empty-btn" :disabled="total === 0" @click="empty">
        <TrashIcon />
        清空回收站
      </button>
    </header>

    <div class="selectbar">
      <span class="select-hint">选中后操作</span>
      <template v-if="selected.length > 0">
        <span class="count">已选 {{ selected.length }} / {{ SELECT_LIMIT }} 项</span>
        <button class="text-btn" @click="restoreSelected">恢复</button>
        <button class="text-btn danger" @click="purgeSelected">彻底删除</button>
        <button class="text-btn" @click="selected = []">取消</button>
      </template>
    </div>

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
          class="list-virtual"
          :style="{ '--trash-row-height': `${trashRowSize}px` }"
          :items="items"
          :item-size="trashRowSize"
          key-field="id"
          ignore-item-resize
          :padding-bottom="4"
          @scroll="onListScroll"
        >
          <template #default="{ item }">
            <div class="list-row">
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
      </div>
    </div>

    <FormDialog v-model:show="propsOpen" title="回收站属性" width="sm">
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

.selectbar {
  display: flex;
  flex-shrink: 0;
  flex-wrap: wrap;
  gap: 0.5rem;
  align-items: center;
  min-height: 2.25rem;
  padding: 0.25rem 0.75rem;
  border-bottom: 1px solid var(--h-border);
}

.select-hint {
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.count {
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.text-btn {
  padding: 0.1875rem 0.4375rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  cursor: pointer;
  background: transparent;
  border: 1px solid transparent;
  border-radius: 0.3125rem;
}

.text-btn:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.text-btn.danger {
  color: var(--h-danger);
}

.text-btn.danger:hover {
  color: var(--h-danger);
  background: color-mix(in oklab, var(--h-danger) 12%, transparent);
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
  padding: 0.5rem 0.75rem;
  overflow: hidden;
}

.hint {
  padding: 2rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
}

.list {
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
