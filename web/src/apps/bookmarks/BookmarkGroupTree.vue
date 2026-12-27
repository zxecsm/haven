<script setup lang="ts">
import IconBookmarks from '~icons/lucide/book-marked';
import IconInbox from '~icons/lucide/inbox';
import { NVirtualList } from 'naive-ui';
import { computed, nextTick, ref } from 'vue';

import BackToTop from '@/components/BackToTop.vue';
import CatEmpty from '@/components/CatEmpty.vue';
import { useBackToTopClearance } from '@/composables/useBackToTopClearance';
import { useVirtualScrollContainer } from '@/composables/useVirtualScrollContainer';
import { useSettingsStore } from '@/stores/settings';
import type { BookmarkGroup } from '@/types/api';
import { BASE_FONT_SIZE } from '@/utils/rem';
import BookmarkGroupItem from './BookmarkGroupItem.vue';
import { buildGroupTree, findGroupNode, flattenVisibleGroups } from './tree';

const props = defineProps<{
  groups: BookmarkGroup[];
  selectedId: string;
  selectedGroupIds: Set<string>;
  expanded: Record<string, boolean>;
  counts: Map<string, number>;
  total: number;
  ungrouped: number;
  dragType: 'bookmark' | 'group' | null;
  draggingId: string | null;
  selectMode?: boolean;
}>();

const emit = defineEmits<{
  select: [id: string, event?: MouseEvent];
  pick: [id: string, event: MouseEvent];
  toggle: [id: string, open: boolean];
  'add-group': [parentId: string];
  rename: [id: string, name: string];
  delete: [id: string];
  'drag-start': [id: string];
  'drag-end': [];
  'drop-on-group': [id: string | null, position: 'before' | 'inside' | 'after'];
  'long-press': [id: string];
}>();

const settings = useSettingsStore();
const roots = computed(() => buildGroupTree(props.groups));
const visibleRows = computed(() => flattenVisibleGroups(roots.value, props.expanded));

/** 虚拟列表行高与界面缩放保持一致，避免半像素导致错位 */
const listRef = ref<InstanceType<typeof NVirtualList> | null>(null);
const treeScrollContainer = useVirtualScrollContainer(listRef);
const treeRowSize = computed(() => Math.round(1.875 * BASE_FONT_SIZE * settings.scale));
const treeBottomInset = computed(() => Math.round(0.5 * BASE_FONT_SIZE * settings.scale));
const treeBackToTopClearance = useBackToTopClearance();
let treeScrollTop = 0;
/** 用户滚动序号：异步刷新回来时如果用户已经滚动过，就不再强行还原 */
let treeScrollSeq = 0;

/** 重命名状态放在侧栏，行被虚拟列表回收后输入也不会丢 */
const renamingId = ref<string | null>(null);
const renameDraft = ref('');

function treeScrollElement(): HTMLElement | null {
  return listRef.value?.getScrollContainer() ?? null;
}

function onTreeScroll(event: Event): void {
  treeScrollTop = (event.target as HTMLElement).scrollTop;
  treeScrollSeq += 1;
}

/** 记录当前滚动位置，供刷新 / 删除分组后还原 */
function capturePosition(): { top: number; seq: number } {
  const element = treeScrollElement();
  return { top: element?.scrollTop ?? treeScrollTop, seq: treeScrollSeq };
}

async function restorePosition(position: { top: number; seq: number }): Promise<void> {
  await nextTick();
  const element = treeScrollElement();
  if (!element) return;

  // 请求期间用户自己滚过，就把控制权留给用户
  if (treeScrollSeq !== position.seq) return;

  element.scrollTop = Math.min(Math.max(0, position.top), element.scrollHeight);
  treeScrollTop = element.scrollTop;
}

function startRename(id: string): void {
  const node = findGroupNode(roots.value, id);
  if (!node) return;
  renamingId.value = id;
  renameDraft.value = node.name;
}

function updateRenameDraft(value: string): void {
  if (renamingId.value) renameDraft.value = value;
}

function commitRename(id: string): void {
  // 回车和失焦可能同时触发，已经提交过就直接忽略
  if (renamingId.value !== id) return;

  const node = findGroupNode(roots.value, id);
  const name = renameDraft.value.trim();
  renamingId.value = null;
  renameDraft.value = '';

  if (!node || !name || name === node.name) return;
  emit('rename', id, name);
}

function cancelRename(): void {
  renamingId.value = null;
  renameDraft.value = '';
}

function onRootDrop(): void {
  stopDragScroll();
  if (props.selectMode || props.dragType !== 'group') return;
  emit('drop-on-group', null, 'inside');
}

/** 行收到拖放后也停止边缘自动滚动：书签拖拽的 dragend 发生在内容区，不会冒泡到这里 */
function forwardDrop(id: string | null, position: 'before' | 'inside' | 'after'): void {
  stopDragScroll();
  if (props.selectMode) return;
  emit('drop-on-group', id, position);
}

/* -------------------- 拖拽到边缘时自动滚动 -------------------- */

let dragScrollFrame = 0;
let dragScrollDirection = 0;

function dragScrollStep(): void {
  const element = treeScrollElement();
  if (!element || dragScrollDirection === 0) {
    dragScrollFrame = 0;
    return;
  }
  element.scrollTop += dragScrollDirection;
  dragScrollFrame = requestAnimationFrame(dragScrollStep);
}

function setDragScroll(direction: number): void {
  dragScrollDirection = direction;
  if (direction !== 0 && dragScrollFrame === 0) {
    dragScrollFrame = requestAnimationFrame(dragScrollStep);
  }
}

function stopDragScroll(): void {
  dragScrollDirection = 0;
  if (dragScrollFrame) {
    cancelAnimationFrame(dragScrollFrame);
    dragScrollFrame = 0;
  }
}

function onTreeDragOver(event: DragEvent): void {
  const element = treeScrollElement();
  if (!element || !props.dragType || props.selectMode) {
    stopDragScroll();
    return;
  }

  const rect = element.getBoundingClientRect();
  const threshold = 28;
  if (event.clientY < rect.top + threshold) setDragScroll(-10);
  else if (event.clientY > rect.bottom - threshold) setDragScroll(10);
  else setDragScroll(0);
}

function onTreeDragLeave(event: DragEvent): void {
  const related = event.relatedTarget as Node | null;
  if (related && (event.currentTarget as HTMLElement).contains(related)) return;
  stopDragScroll();
}

defineExpose({ capturePosition, restorePosition });
</script>

<template>
  <div class="group-tree" @dragover.prevent @drop.prevent="onRootDrop">
    <button
      class="special"
      :class="{ active: selectedId === 'all' }"
      @click="emit('select', 'all')"
      @dragover.prevent.stop
      @drop.prevent.stop="stopDragScroll"
    >
      <IconBookmarks class="special-icon" />
      <span class="special-name">全部书签</span>
      <span class="special-count">{{ total }}</span>
    </button>

    <button
      class="special"
      :class="{ active: selectedId === 'ungrouped' }"
      @click="emit('select', 'ungrouped')"
      @dragover.prevent.stop
      @drop.prevent.stop="forwardDrop(null, 'inside')"
    >
      <IconInbox class="special-icon" />
      <span class="special-name">未分类</span>
      <span class="special-count">{{ ungrouped }}</span>
    </button>

    <div
      class="tree-scroll"
      @dragover.prevent="onTreeDragOver"
      @dragleave="onTreeDragLeave"
      @dragend="stopDragScroll"
      @drop.prevent.stop="onRootDrop"
    >
      <NVirtualList
        v-if="visibleRows.length > 0"
        ref="listRef"
        class="tree-list h-vl-inset-x"
        :style="{ '--tree-row-height': `${treeRowSize}px` }"
        :items="visibleRows"
        :item-size="treeRowSize"
        key-field="key"
        ignore-item-resize
        :padding-bottom="8 + treeBottomInset + treeBackToTopClearance"
        @scroll="onTreeScroll"
      >
        <template #default="{ item: row }">
          <BookmarkGroupItem
            :node="row.node"
            :depth="row.depth"
            :selected-id="selectedId"
            :selected-group-ids="selectedGroupIds"
            :expanded="expanded"
            :counts="counts"
            :drag-type="dragType"
            :dragging-id="draggingId"
            :select-mode="selectMode"
            :renaming="renamingId === row.node.id"
            :rename-draft="renameDraft"
            @select="(id, event) => emit('select', id, event)"
            @pick="(id, event) => emit('pick', id, event)"
            @toggle="(id, open) => emit('toggle', id, open)"
            @add-group="emit('add-group', $event)"
            @start-rename="startRename"
            @update-rename-draft="updateRenameDraft"
            @commit-rename="commitRename"
            @cancel-rename="cancelRename"
            @delete="emit('delete', $event)"
            @drag-start="emit('drag-start', $event)"
            @drag-end="emit('drag-end')"
            @drop-on-group="(id, position) => forwardDrop(id, position)"
            @long-press="(id) => emit('long-press', id)"
          />
        </template>
      </NVirtualList>

      <CatEmpty
        v-if="roots.length === 0"
        size="xs"
        text="还没有分组"
        hint="点右上角 + 新建第一个分组"
      />

      <BackToTop :container="treeScrollContainer" />
    </div>
  </div>
</template>

<style scoped>
.group-tree {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
  gap: 0.0625rem;
  /* 横向与底部不留白，让虚拟列表滚动条贴到侧栏右侧和底部；内容留白由列表内边距提供 */
  padding: 0;
  overflow: hidden;
}

.tree-scroll {
  position: relative;
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
  margin-top: 0.25rem;
  overflow: hidden;
}

.tree-scroll > :not(.tree-list):not(.h-back-to-top) {
  width: auto;
  margin-right: 0.375rem;
  margin-left: 0.375rem;
}

.tree-list {
  --h-vl-padding-x: 0.375rem;
  flex: 1;
  min-height: 0;
}

.special {
  display: flex;
  flex-shrink: 0;
  gap: 0.4375rem;
  align-items: center;
  height: 1.875rem;
  padding: 0 0.5rem;
  margin: 0 0.375rem;
  font-size: 0.8125rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.4375rem;
  transition: background 0.12s ease;
}

.special:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.special.active {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
}

.special-icon {
  flex-shrink: 0;
  font-size: 0.875rem;
  color: var(--h-primary);
}

.special-name {
  flex: 1;
  text-align: left;
}

.special-count {
  font-size: 0.625rem;
  color: var(--h-text-dim);
  opacity: 0.8;
}

.empty {
  padding: 0.5rem 0.75rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
}
</style>
