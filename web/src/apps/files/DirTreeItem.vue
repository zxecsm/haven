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
}>();

const emit = defineEmits<{
  open: [path: string];
  'open-file': [path: string];
  toggle: [path: string];
}>();

const isDir = computed(() => props.node.kind === 'dir');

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
      :class="{ active: activePath === node.path }"
      :style="{ paddingLeft: `${0.375 + depth * 0.875}rem` }"
      @click="select"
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
