<script setup lang="ts">
import IconChevronRight from '~icons/lucide/chevron-right';
import IconFolder from '~icons/lucide/folder';
import IconFolderOpen from '~icons/lucide/folder-open';
import IconMoreHorizontal from '~icons/lucide/more-horizontal';
import IconPlus from '~icons/lucide/plus';
import { NDropdown } from 'naive-ui';
import type { DropdownOption } from 'naive-ui';
import { computed, nextTick, ref, watch } from 'vue';

import MarqueeText from '@/components/ui/MarqueeText.vue';
import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import type { GroupNode } from './tree';

defineOptions({ name: 'BookmarkGroupItem' });

const props = defineProps<{
  node: GroupNode;
  depth: number;
  selectedId: string;
  selectedGroupIds: Set<string>;
  expanded: Record<string, boolean>;
  counts: Map<string, number>;
  dragType: 'bookmark' | 'group' | null;
  draggingId: string | null;
  selectMode?: boolean;
  /** 重命名由侧栏统一管理，避免行被虚拟列表卸载后输入丢失 */
  renaming?: boolean;
  renameDraft?: string;
}>();

const emit = defineEmits<{
  select: [id: string, event?: MouseEvent];
  pick: [id: string, event: MouseEvent];
  toggle: [id: string, open: boolean];
  'add-group': [parentId: string];
  'start-rename': [id: string];
  'update-rename-draft': [value: string];
  'commit-rename': [id: string];
  'cancel-rename': [];
  delete: [id: string];
  'drag-start': [id: string];
  'drag-end': [];
  'drop-on-group': [id: string, position: 'before' | 'inside' | 'after'];
  'long-press': [id: string];
}>();

const isOpen = computed(() => props.expanded[props.node.id] ?? true);
/** 只有存在子项时才认定为已展开；空文件夹即使持久化为 true 也显示闭合图标 */
const hasChildren = computed(() => props.node.children.length > 0);
const isExpandedWithChildren = computed(() => isOpen.value && hasChildren.value);
const count = computed(() => props.counts.get(props.node.id) ?? 0);
const isPicked = computed(() => props.selectedGroupIds.has(props.node.id));
/** 多选或重命名时禁止拖拽排序 */
const canDrag = computed(() => !props.renaming && !props.selectMode);
const dropHint = ref<'before' | 'inside' | 'after' | null>(null);
const inputRef = ref<HTMLInputElement>();

// 行被虚拟列表复用/重新挂载时，重命名输入框也能自动聚焦
watch(
  () => props.renaming,
  async (value) => {
    if (!value) return;
    await nextTick();
    inputRef.value?.focus();
    inputRef.value?.select();
  },
  { immediate: true },
);

const moreOptions: DropdownOption[] = [
  { label: '重命名', key: 'rename' },
  { type: 'divider', key: 'divider-actions' },
  { label: '删除分组', key: 'delete', props: { style: 'color: var(--h-danger)' } },
];

function onDragOver(event: DragEvent): void {
  if (!props.dragType || props.selectMode) return;
  if (props.dragType === 'group' && props.draggingId === props.node.id) {
    dropHint.value = null;
    return;
  }
  event.preventDefault();
  event.stopPropagation();

  if (props.dragType === 'bookmark') {
    dropHint.value = 'inside';
    return;
  }

  const rect = (event.currentTarget as HTMLElement).getBoundingClientRect();
  const offset = event.clientY - rect.top;
  dropHint.value =
    offset < rect.height * 0.25 ? 'before' : offset > rect.height * 0.75 ? 'after' : 'inside';
}

function onDrop(event: DragEvent): void {
  if (!props.dragType || props.selectMode) return;
  event.preventDefault();
  event.stopPropagation();
  const position = props.dragType === 'bookmark' ? 'inside' : (dropHint.value ?? 'inside');
  dropHint.value = null;
  emit('drop-on-group', props.node.id, position);
}

function onDragStart(event: DragEvent): void {
  if (!canDrag.value) return;
  event.stopPropagation();
  emit('drag-start', props.node.id);
}

function toggle(event: MouseEvent): void {
  event.stopPropagation();
  emit('toggle', props.node.id, !isOpen.value);
}

function startRename(): void {
  emit('start-rename', props.node.id);
}

function onRenameInput(event: Event): void {
  emit('update-rename-draft', (event.target as HTMLInputElement).value);
}

function onRenameKeydown(event: KeyboardEvent): void {
  if (event.isComposing) return;
  if (event.key === 'Enter') {
    event.preventDefault();
    emit('commit-rename', props.node.id);
  } else if (event.key === 'Escape') {
    event.preventDefault();
    emit('cancel-rename');
  }
}

function onMore(key: string | number): void {
  if (key === 'rename') startRename();
  else if (key === 'delete') emit('delete', props.node.id);
}

/** 触摸端长按分组行：进入分组多选或扩展区间选择 */
function onLongPress(): void {
  if (props.renaming) return;
  emit('long-press', props.node.id);
}
</script>

<template>
  <div class="group-node">
    <div
      class="row"
      :class="{
        active: selectedId === node.id,
        selected: isPicked,
        dragging: draggingId === node.id,
        'drop-before': dropHint === 'before',
        'drop-inside': dropHint === 'inside',
        'drop-after': dropHint === 'after',
      }"
      :style="{ paddingLeft: `${0.375 + depth * 0.875}rem` }"
      :draggable="canDrag"
      v-long-press="onLongPress"
      @click="emit('select', node.id, $event)"
      @dragstart="onDragStart"
      @dragend="emit('drag-end')"
      @dragover="onDragOver"
      @dragleave="dropHint = null"
      @drop="onDrop"
    >
      <SelectionCheck
        v-if="selectMode"
        class="pick"
        :checked="isPicked"
        :label="`选择分组 ${node.name}`"
        @pick="emit('pick', node.id, $event)"
      />

      <button
        v-if="hasChildren"
        class="chevron"
        :class="{ open: isExpandedWithChildren }"
        :title="isExpandedWithChildren ? '收起' : '展开'"
        :aria-expanded="isExpandedWithChildren"
        @click="toggle"
      >
        <IconChevronRight />
      </button>
      <span v-else class="chevron placeholder" aria-hidden="true" />

      <component :is="isExpandedWithChildren ? IconFolderOpen : IconFolder" class="icon" />

      <input
        v-if="renaming"
        ref="inputRef"
        :value="renameDraft ?? ''"
        class="rename"
        @click.stop
        @input="onRenameInput"
        @keydown="onRenameKeydown"
        @blur="emit('commit-rename', node.id)"
      />
      <MarqueeText v-else class="name" mode="hover" :speed="30" :text="node.name" />

      <span v-if="count > 0" class="count">{{ count }}</span>

      <span class="actions">
        <button class="action" title="新建子分组" @click.stop="emit('add-group', node.id)">
          <IconPlus />
        </button>
        <NDropdown trigger="click" :options="moreOptions" @select="onMore">
          <button class="action" title="更多" @click.stop>
            <IconMoreHorizontal />
          </button>
        </NDropdown>
      </span>
    </div>
  </div>
</template>

<style scoped>
/* 行高固定，避免 hover / 拖拽时的布局波动影响虚拟列表 */
.group-node {
  height: var(--tree-row-height, 1.875rem);
  contain: layout style;
}

.row {
  display: flex;
  position: relative;
  box-sizing: border-box;
  gap: 0.375rem;
  align-items: center;
  height: var(--tree-row-height, 1.875rem);
  padding-right: 0.375rem;
  font-size: 0.8125rem;
  line-height: 1.25rem;
  color: var(--h-text-dim);
  cursor: pointer;
  border-radius: 0.4375rem;
  transition: background 0.12s ease;
}

.row.dragging {
  opacity: 0.45;
}

.row.drop-inside {
  background: var(--h-primary-soft);
  box-shadow: inset 0 0 0 1px var(--h-primary-border);
}

.row.drop-before::before,
.row.drop-after::after {
  position: absolute;
  right: 0.375rem;
  left: 0.375rem;
  height: 2px;
  background: var(--h-primary);
  border-radius: 999rem;
  content: '';
}

.row.drop-before::before {
  top: -1px;
}

.row.drop-after::after {
  bottom: -1px;
}

.row:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.row.active {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
}

.row.selected:not(.active) {
  background: color-mix(in oklab, var(--h-primary) 8%, transparent);
}

.pick {
  flex-shrink: 0;
}

.chevron {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.25rem;
  height: 1.25rem;
  margin: 0 -0.125rem;
  padding: 0;
  font-size: 0.875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.25rem;
  transition:
    transform 0.15s ease,
    background 0.12s ease;
}

.chevron:not(.placeholder):hover {
  background: var(--h-hover);
}

.chevron.open {
  transform: rotate(90deg);
}

.chevron.placeholder {
  cursor: default;
}

.icon {
  flex-shrink: 0;
  font-size: 0.875rem;
  color: var(--h-primary);
}

.name {
  flex: 1;
  min-width: 0;
}

.rename {
  flex: 1;
  min-width: 0;
  height: 1.375rem;
  padding: 0 0.3125rem;
  font: inherit;
  color: var(--h-text-strong);
  background: var(--h-surface);
  border: 1px solid var(--h-primary-border);
  border-radius: 0.25rem;
  outline: none;
}

.count {
  flex-shrink: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  opacity: 0.8;
}

.actions {
  display: flex;
  flex-shrink: 0;
  gap: 0.0625rem;
  opacity: 0;
}

.row:hover .actions,
.row:focus-within .actions {
  opacity: 1;
}

.action {
  display: flex;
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

.action:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

@media (hover: none) {
  .actions {
    opacity: 1;
  }
}
</style>
