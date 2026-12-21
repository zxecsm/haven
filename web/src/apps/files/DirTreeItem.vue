<script setup lang="ts">
import IconChevronRight from '~icons/lucide/chevron-right';
import IconFolder from '~icons/lucide/folder';
import IconFolderOpen from '~icons/lucide/folder-open';
import { computed } from 'vue';

import { fileIcon } from './icons';
import type { DirTreeNode } from './dirTree';

defineOptions({ name: 'DirTreeItem' });

const props = defineProps<{
  node: DirTreeNode;
  depth: number;
  activePath: string | null;
  expanded: boolean;
  loading: boolean;
  /** 根目录行点击时整体收起 / 展开所有子项，而不是只选中 */
  toggleOnClick?: boolean;
  /** 这一行是否允许作为拖拽来源（根目录、保留目录和文件不允许） */
  dragSource?: boolean;
  dropTarget?: boolean;
  dragging?: boolean;
}>();

const emit = defineEmits<{
  open: [path: string];
  'open-file': [path: string];
  toggle: [path: string];
  'drag-start': [path: string, event: DragEvent];
  'drag-end': [];
  'drag-over': [path: string, event: DragEvent];
  'drag-leave': [path: string];
  drop: [event: DragEvent];
}>();

const isDir = computed(() => props.node.kind === 'dir');

function handleDragStart(event: DragEvent): void {
  if (!isDir.value || !props.dragSource) {
    event.preventDefault();
    return;
  }
  event.stopPropagation();
  emit('drag-start', props.node.path, event);
}

function handleDragEnd(): void {
  emit('drag-end');
}

function handleDragOver(event: DragEvent): void {
  if (!isDir.value) return;
  emit('drag-over', props.node.path, event);
}

function handleDragLeave(event: DragEvent): void {
  if (!isDir.value) return;
  const related = event.relatedTarget as Node | null;
  const current = event.currentTarget as HTMLElement | null;
  if (current && related && current.contains(related)) return;
  emit('drag-leave', props.node.path);
}

function handleDrop(event: DragEvent): void {
  if (!isDir.value) return;
  emit('drop', event);
}

function select(): void {
  if (!isDir.value) {
    emit('open-file', props.node.path);
    return;
  }
  if (props.toggleOnClick) {
    emit('open', props.node.path);
    emit('toggle', props.node.path);
    return;
  }
  emit('open', props.node.path);
  if (!props.expanded) emit('toggle', props.node.path);
}

function handleChevron(event: MouseEvent): void {
  event.stopPropagation();
  emit('toggle', props.node.path);
}
</script>

<template>
  <div class="tree-node">
    <div
      class="row"
      :class="{
        active: activePath === node.path,
        'drop-target': isDir && dropTarget,
        dragging: isDir && dragging,
      }"
      :style="{ paddingLeft: `${0.375 + depth * 0.875}rem` }"
      :draggable="isDir && dragSource"
      @click="select"
      @dragstart="handleDragStart"
      @dragend="handleDragEnd"
      @dragover="handleDragOver"
      @dragleave="handleDragLeave"
      @drop="handleDrop"
    >
      <button v-if="isDir" class="chevron" :class="{ open: expanded }" @click="handleChevron">
        <IconChevronRight />
      </button>
      <span v-else class="chevron-spacer" />

      <component
        :is="isDir ? (expanded ? IconFolderOpen : IconFolder) : fileIcon(node.name, 'file')"
        class="icon"
        :class="{ 'file-icon': !isDir }"
      />
      <span class="name">{{ node.name }}</span>
      <span v-if="loading" class="loading" />
    </div>
  </div>
</template>

<style scoped>
.tree-node {
  box-sizing: border-box;
  height: var(--tree-row-height, 1.75rem);
}

.row {
  box-sizing: border-box;
  display: flex;
  gap: 0.375rem;
  align-items: center;
  height: var(--tree-row-height, 1.75rem);
  padding-right: 0.5rem;
  font-size: 0.8125rem;
  color: var(--h-text-dim);
  cursor: pointer;
  border-radius: 0.4375rem;
  transition: background 0.12s ease;
}

.row:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.row.active {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
}

.row[draggable='true'] {
  cursor: grab;
}

.row.dragging {
  opacity: 0.5;
}

.row.drop-target {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
  box-shadow: inset 0 0 0 1px var(--h-primary);
}

.chevron {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 0.875rem;
  height: 0.875rem;
  padding: 0;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  transition: transform 0.15s ease;
}

.chevron.open {
  transform: rotate(90deg);
}

.chevron-spacer {
  flex-shrink: 0;
  width: 0.875rem;
  height: 0.875rem;
}

.icon {
  flex-shrink: 0;
  font-size: 0.875rem;
  color: var(--h-primary);
}

.file-icon {
  color: var(--h-text-dim);
}

.name {
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.loading {
  width: 0.375rem;
  height: 0.375rem;
  background: var(--h-primary);
  border-radius: 50%;
}
</style>
