<script setup lang="ts">
import { NButton, NVirtualList } from 'naive-ui';
import { computed, nextTick, ref, watch } from 'vue';

import CatEmpty from '@/components/CatEmpty.vue';
import ListSkeleton from '@/components/ListSkeleton.vue';
import Pager from '@/components/Pager.vue';
import SelectionBar from '@/components/SelectionBar.vue';
import TopProgress from '@/components/TopProgress.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import TrashRow from '@/components/ui/TrashRow.vue';
import type { TrashItem, TrashScrollPosition } from '@/components/ui/trash';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { useSettingsStore } from '@/stores/settings';
import { BASE_FONT_SIZE } from '@/utils/rem';
import { scrollListToTop } from '@/utils/scroll';

const props = withDefaults(
  defineProps<{
    show: boolean;
    title: string;
    items: TrashItem[];
    loading?: boolean;
    total?: number;
    page?: number;
    pageSize?: number;
    unit?: string;
    emptyText?: string;
    emptyHint?: string;
    sizes?: number[];
    /** 使用虚拟列表 + 滚动到底部自动加载；不开启时保持原来的分页模式 */
    virtual?: boolean;
    hasMore?: boolean;
    loadingMore?: boolean;
  }>(),
  {
    loading: false,
    total: 0,
    page: 1,
    pageSize: 60,
    unit: '项',
    emptyText: '回收站是空的',
    emptyHint: '删除的内容会先来到这里',
    sizes: () => [60, 100, 200],
    virtual: false,
    hasMore: false,
    loadingMore: false,
  },
);

const emit = defineEmits<{
  'update:show': [value: boolean];
  restore: [ids: string[]];
  purge: [ids: string[]];
  empty: [];
  'update:page': [page: number];
  'update:pageSize': [size: number];
  'load-more': [];
}>();

const dialog = useSafeDialog();
const settings = useSettingsStore();
const selectedIds = ref<Set<string>>(new Set());
const rootRef = ref<HTMLElement | null>(null);
const listRef = ref<InstanceType<typeof NVirtualList> | null>(null);

/** 回收站行高：缩略图 2.25rem + 内边距，按界面缩放取整 */
const virtualRowSize = computed(() => Math.round(3 * BASE_FONT_SIZE * settings.scale));
const virtualListHeight = computed(
  () => `min(${Math.max(1, props.items.length) * virtualRowSize.value}px, 58vh, 30rem)`,
);
const selectedCount = computed(() => selectedIds.value.size);
const allSelected = computed(
  () => props.items.length > 0 && props.items.every((item) => selectedIds.value.has(item.id)),
);

watch(
  () => props.items,
  () => {
    const visible = new Set(props.items.map((item) => item.id));
    selectedIds.value = new Set([...selectedIds.value].filter((id) => visible.has(id)));
  },
);

watch(
  () => props.show,
  (show) => {
    if (!show) selectedIds.value = new Set();
  },
);

function toggle(id: string): void {
  const next = new Set(selectedIds.value);
  if (next.has(id)) next.delete(id);
  else next.add(id);
  selectedIds.value = next;
}

function toggleAll(): void {
  selectedIds.value = allSelected.value ? new Set() : new Set(props.items.map((item) => item.id));
}

function restore(): void {
  if (selectedCount.value === 0) return;
  emit('restore', [...selectedIds.value]);
  selectedIds.value = new Set();
}

function confirmPurge(ids: string[]): void {
  if (ids.length === 0) return;
  dialog.warning({
    title: '彻底删除',
    content: `选中的 ${ids.length} ${props.unit}将无法恢复，确定继续吗？`,
    positiveText: '彻底删除',
    negativeText: '取消',
    onPositiveClick: () => {
      emit('purge', ids);
      selectedIds.value = new Set();
    },
  });
}

function purgeSelected(): void {
  confirmPurge([...selectedIds.value]);
}

function emptyTrash(): void {
  if (props.total <= 0) return;
  dialog.warning({
    title: '清空回收站',
    content: '回收站中的所有内容将被彻底删除，无法恢复。',
    positiveText: '清空',
    negativeText: '取消',
    onPositiveClick: () => {
      emit('empty');
      selectedIds.value = new Set();
    },
  });
}

function close(): void {
  emit('update:show', false);
}

function changePage(next: number): void {
  emit('update:page', next);
  scrollListToTop(rootRef.value);
}

function changePageSize(size: number): void {
  emit('update:pageSize', size);
  scrollListToTop(rootRef.value);
}

function scrollElement(): HTMLElement | null {
  return props.virtual ? (listRef.value?.getScrollContainer() ?? null) : rootRef.value;
}

/** 记录当前第一条可见项，供恢复/删除后还原滚动位置 */
function capturePosition(): TrashScrollPosition {
  const element = scrollElement();
  const top = element?.scrollTop ?? 0;
  if (!props.virtual) return { key: null, offset: 0, top };

  const rowSize = virtualRowSize.value;
  const index = rowSize > 0 ? Math.floor(top / rowSize) : 0;
  return {
    key: props.items[index]?.id ?? null,
    offset: rowSize > 0 ? top - index * rowSize : 0,
    top,
  };
}

async function restorePosition(position: TrashScrollPosition): Promise<void> {
  await nextTick();
  const element = scrollElement();
  if (!element) return;

  if (!props.virtual) {
    element.scrollTop = position.top;
    return;
  }

  const index = position.key ? props.items.findIndex((item) => item.id === position.key) : -1;
  const target = index >= 0 ? index * virtualRowSize.value + position.offset : position.top;
  element.scrollTop = Math.min(target, element.scrollHeight);
}

function onVirtualScroll(event: Event): void {
  const element = event.target as HTMLElement | null;
  if (!element || !props.hasMore || props.loadingMore || props.loading) return;
  if (element.scrollTop + element.clientHeight >= element.scrollHeight - virtualRowSize.value * 4) {
    emit('load-more');
  }
}

defineExpose({ capturePosition, restorePosition });
</script>

<template>
  <FormDialog
    :show="show"
    :title="title"
    width="lg"
    mask-closable
    close-on-esc
    @update:show="emit('update:show', $event)"
  >
    <div ref="rootRef" class="trash-dialog">
      <TopProgress :active="(loading || loadingMore) && items.length > 0" />
      <slot name="tabs" />
      <p class="trash-hint">回收站中的内容仍占用数量上限，且不会自动清理，彻底删除后释放。</p>

      <SelectionBar
        v-if="selectedCount > 0"
        :count="selectedCount"
        :unit="unit"
        :all-selected="allSelected"
        class="trash-selection"
        @toggle-all="toggleAll"
        @clear="selectedIds = new Set()"
      >
        <NButton size="tiny" @click="restore">恢复</NButton>
        <NButton size="tiny" type="error" ghost @click="purgeSelected">彻底删除</NButton>
      </SelectionBar>

      <ListSkeleton v-if="loading && items.length === 0" variant="list" :count="6" />
      <CatEmpty v-else-if="items.length === 0" size="sm" :text="emptyText" :hint="emptyHint" />

      <NVirtualList
        v-else-if="virtual"
        ref="listRef"
        class="trash-list trash-virtual"
        :style="{ height: virtualListHeight, '--trash-row-height': `${virtualRowSize}px` }"
        :items="items"
        :item-size="virtualRowSize"
        key-field="id"
        ignore-item-resize
        :padding-bottom="4"
        @scroll="onVirtualScroll"
      >
        <template #default="{ item }">
          <TrashRow
            :item="item"
            :selected="selectedIds.has(item.id)"
            @toggle="toggle(item.id)"
            @pick="toggle(item.id)"
          />
        </template>
      </NVirtualList>

      <div v-else class="trash-list">
        <TrashRow
          v-for="item in items"
          :key="item.id"
          :item="item"
          :selected="selectedIds.has(item.id)"
          @toggle="toggle(item.id)"
          @pick="toggle(item.id)"
        />
      </div>

      <Pager
        v-if="!virtual && total > pageSize"
        :page="page"
        :page-size="pageSize"
        :total="total"
        :sizes="sizes"
        :unit="unit"
        @update:page="changePage"
        @update:page-size="changePageSize"
      />
    </div>

    <template #footer>
      <div class="trash-footer">
        <NButton size="small" type="error" ghost :disabled="total <= 0" @click="emptyTrash">
          清空回收站
        </NButton>
        <NButton size="small" @click="close">关闭</NButton>
      </div>
    </template>
  </FormDialog>
</template>

<style scoped>
.trash-dialog {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  min-height: 12rem;
}

.trash-hint {
  margin: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.trash-selection {
  flex-shrink: 0;
}

.trash-list {
  display: flex;
  flex-direction: column;
  gap: 0.125rem;
  max-height: min(58vh, 30rem);
  overflow-y: auto;
}

.trash-virtual {
  display: block;
  flex: none;
  gap: 0;
  max-height: none;
  min-height: 0;
  overflow: visible;
}

.trash-empty {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.25rem;
  align-items: center;
  justify-content: center;
  min-height: 10rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
}

.trash-empty small {
  font-size: 0.625rem;
  opacity: 0.8;
}

.trash-footer {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  justify-content: space-between;
  width: 100%;
}
</style>
