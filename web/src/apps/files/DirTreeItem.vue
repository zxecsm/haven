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
  /** 目录是否能展开 / 收起（有子项或还没加载完时）；空目录不显示箭头 */
  expandable: boolean;
  /** 这一行是否允许作为拖拽来源（根目录和系统保留目录不允许） */
  dragSource?: boolean;
  dropTarget?: boolean;
  dragging?: boolean;
}>();

const emit = defineEmits<{
  open: [path: string];
  'open-file': [path: string];
  toggle: [path: string];
  'drag-start': [path: string, event: DragEvent];
  'drag-over': [path: string, event: DragEvent];
  'drag-leave': [path: string];
  drop: [event: DragEvent];
}>();

const isDir = computed(() => props.node.kind === 'dir');
const canExpand = computed(() => isDir.value && props.expandable);

function handleDragStart(event: DragEvent): void {
  if (!props.dragSource) {
    event.preventDefault();
    return;
  }
  event.stopPropagation();
  emit('drag-start', props.node.path, event);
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
  emit('open', props.node.path);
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
        dragging,
      }"
      :style="{ paddingLeft: `${0.375 + depth * 0.875}rem` }"
      :draggable="dragSource"
      @click="select"
      @dragstart="handleDragStart"
      @dragover="handleDragOver"
      @dragleave="handleDragLeave"
      @drop="handleDrop"
    >
      <button
        v-if="canExpand"
        class="chevron"
        :class="{ open: expanded }"
        :title="expanded ? '收起' : '展开'"
        :aria-expanded="expanded"
        @click="handleChevron"
      >
        <IconChevronRight />
      </button>
      <span v-else class="chevron-spacer" />

      <component
        :is="
          isDir
            ? expanded && canExpand
              ? IconFolderOpen
              : IconFolder
            : fileIcon(node.name, 'file')
        "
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

.chevron:hover {
  background: var(--h-hover);
}

.chevron.open {
  transform: rotate(90deg);
}

.chevron-spacer {
  flex-shrink: 0;
  width: 0.875rem;
  height: 0.875rem;
  margin: 0 0.0625rem;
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
