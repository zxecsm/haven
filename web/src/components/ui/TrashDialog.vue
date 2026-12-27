<script setup lang="ts">
import { NButton, NVirtualList } from 'naive-ui';
import { computed, nextTick, ref, watch } from 'vue';

import BackToTop from '@/components/BackToTop.vue';
import CatEmpty from '@/components/CatEmpty.vue';
import ImageViewer, { type ViewerImage } from '@/components/ImageViewer.vue';
import {
  BACK_TO_TOP_DEFAULT_THRESHOLD,
  useBackToTopClearance,
} from '@/composables/useBackToTopClearance';
import { useVirtualScrollContainer } from '@/composables/useVirtualScrollContainer';
import ListSkeleton from '@/components/ListSkeleton.vue';
import SelectionBar from '@/components/SelectionBar.vue';
import TopProgress from '@/components/TopProgress.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import TrashRow from '@/components/ui/TrashRow.vue';
import type { TrashItem, TrashScrollPosition } from '@/components/ui/trash';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { useSettingsStore } from '@/stores/settings';
import { resolveLongPressSelectAction } from '@/utils/longPress';
import { BASE_FONT_SIZE } from '@/utils/rem';

const props = withDefaults(
  defineProps<{
    show: boolean;
    title: string;
    items: TrashItem[];
    loading?: boolean;
    total?: number;
    unit?: string;
    emptyText?: string;
    emptyHint?: string;
    hasMore?: boolean;
    loadingMore?: boolean;
    busy?: boolean;
  }>(),
  {
    loading: false,
    total: 0,
    unit: '项',
    emptyText: '回收站是空的',
    emptyHint: '删除的内容会先来到这里',
    hasMore: false,
    loadingMore: false,
    busy: false,
  },
);

const emit = defineEmits<{
  'update:show': [value: boolean];
  restore: [ids: string[]];
  purge: [ids: string[]];
  empty: [];
  'load-more': [];
}>();

const dialog = useSafeDialog();
const settings = useSettingsStore();
const selectedIds = ref<Set<string>>(new Set());
const selectionAnchor = ref<string | null>(null);
const listRef = ref<InstanceType<typeof NVirtualList> | null>(null);
const listContainer = useVirtualScrollContainer(listRef);
/** 回收站原图预览：只对提供了 src 的行生效 */
const previewOpen = ref(false);
const previewStart = ref(0);
const previewImages = computed<ViewerImage[]>(() =>
  props.items
    .filter((item) => Boolean(item.src))
    .map((item) => ({
      src: item.src as string,
      name: item.title,
      downloadUrl: item.downloadUrl || (item.src as string),
    })),
);

/** 回收站行高：缩略图 2.25rem + 内边距，按界面缩放取整 */
const virtualRowSize = computed(() => Math.round(3 * BASE_FONT_SIZE * settings.scale));
/** 列表底部留白，计入容器高度，避免少量记录时内容溢出出现滚动条 */
const LIST_PADDING_BOTTOM = 4;
const backToTopClearance = useBackToTopClearance();
/** 内容高度不超过阈值时按钮永远不会出现，不必预留底部空白 */
const listPaddingBottom = computed(() => {
  const rowsHeight = Math.max(1, props.items.length) * virtualRowSize.value;
  return rowsHeight > BACK_TO_TOP_DEFAULT_THRESHOLD
    ? LIST_PADDING_BOTTOM + backToTopClearance.value
    : LIST_PADDING_BOTTOM;
});
const virtualListHeight = computed(() => {
  const contentHeight =
    Math.max(1, props.items.length) * virtualRowSize.value + listPaddingBottom.value;
  return `min(${contentHeight}px, 58vh, 30rem)`;
});
const selectedCount = computed(() => selectedIds.value.size);
const allSelected = computed(
  () => props.items.length > 0 && props.items.every((item) => selectedIds.value.has(item.id)),
);

watch(
  () => props.items,
  () => {
    const visible = new Set(props.items.map((item) => item.id));
    selectedIds.value = new Set([...selectedIds.value].filter((id) => visible.has(id)));
    if (selectionAnchor.value && !visible.has(selectionAnchor.value)) {
      selectionAnchor.value = null;
    }
  },
);

watch(
  () => props.show,
  (show) => {
    if (!show) {
      selectedIds.value = new Set();
      selectionAnchor.value = null;
    }
  },
);

function toggle(id: string): void {
  const next = new Set(selectedIds.value);
  if (next.has(id)) next.delete(id);
  else next.add(id);
  selectedIds.value = next;
  selectionAnchor.value = id;
}

/** Shift 选择：从锚点到当前项之间的所有项 */
function selectRange(id: string): void {
  const list = props.items.map((item) => item.id);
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
  selectedIds.value = new Set(list.slice(start, end + 1));
}

function onSelect(id: string, event: MouseEvent): void {
  if (event.shiftKey) {
    event.preventDefault();
    selectRange(id);
    return;
  }
  toggle(id);
}

/** 触摸端长按：未进入多选时选中并进入多选；已进入多选时做区间选择 */
function onLongPress(id: string): void {
  const selected = selectedIds.value.has(id);
  const action = resolveLongPressSelectAction({
    hasSelection: selectedIds.value.size > 0,
    hasAnchor: Boolean(selectionAnchor.value),
    selected,
  });
  if (action === 'enter') {
    if (!selected) toggle(id);
    selectionAnchor.value = id;
    return;
  }
  if (action === 'reanchor') {
    selectionAnchor.value = id;
    return;
  }
  selectRange(id);
}

function toggleAll(): void {
  selectionAnchor.value = null;
  selectedIds.value = allSelected.value ? new Set() : new Set(props.items.map((item) => item.id));
}

function restore(): void {
  if (selectedCount.value === 0 || props.busy) return;
  emit('restore', [...selectedIds.value]);
  selectedIds.value = new Set();
}

function confirmPurge(ids: string[]): void {
  if (ids.length === 0 || props.busy) return;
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
  if (props.total <= 0 || props.busy) return;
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

function openPreview(item: TrashItem): void {
  const index = previewImages.value.findIndex((entry) => entry.src === item.src);
  if (index < 0) return;
  previewStart.value = Math.max(0, index);
  previewOpen.value = true;
}

function scrollElement(): HTMLElement | null {
  return listRef.value?.getScrollContainer() ?? null;
}

/** 记录当前第一条可见项，供恢复/删除后还原滚动位置 */
function capturePosition(): TrashScrollPosition {
  const element = scrollElement();
  const top = element?.scrollTop ?? 0;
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
    :mask-closable="!previewOpen"
    :close-on-esc="!previewOpen"
    @update:show="emit('update:show', $event)"
  >
    <div
      ref="rootRef"
      class="trash-dialog"
      data-long-press-always
      :data-long-press-select="selectedCount > 0 ? '' : undefined"
    >
      <TopProgress :active="busy || ((loading || loadingMore) && items.length > 0)" />
      <slot name="tabs" />
      <p class="trash-hint">回收站中的内容仍占用数量上限，且不会自动清理，彻底删除后释放。</p>

      <SelectionBar
        v-if="selectedCount > 0"
        inline
        :count="selectedCount"
        :unit="unit"
        :all-selected="allSelected"
        @toggle-all="toggleAll"
        @clear="selectedIds = new Set()"
      >
        <NButton size="tiny" :disabled="busy" @click="restore">恢复</NButton>
        <NButton size="tiny" type="error" ghost :disabled="busy" @click="purgeSelected">
          彻底删除
        </NButton>
      </SelectionBar>

      <ListSkeleton v-if="loading && items.length === 0" variant="list" :count="6" />
      <CatEmpty v-else-if="items.length === 0" size="sm" :text="emptyText" :hint="emptyHint" />

      <NVirtualList
        v-else
        ref="listRef"
        class="trash-list trash-virtual h-vl-inset-x"
        :style="{ height: virtualListHeight, '--trash-row-height': `${virtualRowSize}px` }"
        :items="items"
        :item-size="virtualRowSize"
        key-field="id"
        ignore-item-resize
        :padding-bottom="listPaddingBottom"
        @scroll="onVirtualScroll"
      >
        <template #default="{ item }">
          <TrashRow
            v-long-press="() => onLongPress(item.id)"
            :item="item"
            :selected="selectedIds.has(item.id)"
            :previewable="Boolean(item.src)"
            @toggle="onSelect(item.id, $event)"
            @pick="onSelect(item.id, $event)"
            @preview="openPreview(item)"
          />
        </template>
      </NVirtualList>

      <BackToTop :container="listContainer" />

      <ImageViewer
        v-if="previewOpen"
        :images="previewImages"
        :start="previewStart"
        @close="previewOpen = false"
      />
    </div>

    <template #footer>
      <div class="trash-footer">
        <NButton
          size="small"
          type="error"
          ghost
          :disabled="busy || total <= 0"
          :loading="busy"
          @click="emptyTrash"
        >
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

.trash-list {
  display: flex;
  flex-direction: column;
  gap: 0.125rem;
  max-height: min(58vh, 30rem);
  overflow-y: auto;
}

.trash-virtual {
  /* 抵消 FormDialog 卡片右内边距，让虚拟列表滚动条贴到弹窗最右侧 */
  --h-vl-padding-right: 1.5rem;
  display: block;
  flex: none;
  gap: 0;
  width: calc(100% + 1.5rem);
  max-height: none;
  min-height: 0;
  margin-right: -1.5rem;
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
