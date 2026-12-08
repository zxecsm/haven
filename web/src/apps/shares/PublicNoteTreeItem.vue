<script setup lang="ts">
import IconChevronRight from '~icons/lucide/chevron-right';
import IconFileText from '~icons/lucide/file-text';
import IconFolder from '~icons/lucide/folder';
import IconFolderOpen from '~icons/lucide/folder-open';
import { computed } from 'vue';

import type { TreeNode } from '@/apps/notes/tree';

defineOptions({ name: 'PublicNoteTreeItem' });

const props = defineProps<{
  node: TreeNode;
  depth: number;
  expanded: Record<string, boolean>;
  moreByParent: Record<string, string | null>;
  loadingByParent: Record<string, boolean>;
  selectedId: string | null;
}>();

const emit = defineEmits<{
  toggle: [id: string, open: boolean];
  select: [id: string];
  'load-more': [id: string];
}>();

const isFolder = computed(() => props.node.kind === 'folder');
const hasChildren = computed(() => props.node.hasChildren || props.node.children.length > 0);
const isOpen = computed(() => props.expanded[props.node.id] ?? false);
const moreKey = computed(() => `${props.node.kind}:${props.node.id}`);
const title = computed(() => (props.node.kind === 'folder' ? props.node.name : props.node.title));
const icon = computed(() => {
  if (!isFolder.value) return IconFileText;
  return isOpen.value ? IconFolderOpen : IconFolder;
});

function onClick(): void {
  if (isFolder.value) {
    emit('toggle', props.node.id, !isOpen.value);
    return;
  }
  emit('select', props.node.id);
}
</script>

<template>
  <div class="nb-node">
    <div
      class="nb-row"
      :class="{ active: node.kind === 'note' && selectedId === node.id }"
      :style="{ paddingLeft: `${0.5 + depth * 0.875}rem` }"
      @click="onClick"
    >
      <button
        v-if="hasChildren"
        class="chevron-btn"
        :class="{ open: isOpen }"
        :title="isOpen ? '收起' : '展开'"
        @click.stop="emit('toggle', node.id, !isOpen)"
      >
        <IconChevronRight />
      </button>
      <span v-else class="chevron-placeholder" />
      <component :is="icon" class="node-icon" :class="{ folder: isFolder }" />
      <span class="node-title">{{ title }}</span>
    </div>

    <div v-if="isOpen" class="children">
      <PublicNoteTreeItem
        v-for="child in node.children"
        :key="child.id"
        :node="child"
        :depth="depth + 1"
        :expanded="expanded"
        :more-by-parent="moreByParent"
        :loading-by-parent="loadingByParent"
        :selected-id="selectedId"
        @toggle="(id, open) => emit('toggle', id, open)"
        @select="emit('select', $event)"
        @load-more="emit('load-more', $event)"
      />
      <p v-if="loadingByParent[moreKey]" class="tree-hint">加载中…</p>
      <button
        v-else-if="moreByParent[moreKey]"
        class="tree-more"
        :style="{ marginLeft: `${0.5 + (depth + 1) * 0.875}rem` }"
        @click.stop="emit('load-more', node.id)"
      >
        加载更多
      </button>
    </div>
  </div>
</template>

<style scoped>
.nb-row {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  width: 100%;
  height: 1.875rem;
  padding-right: 0.375rem;
  font-family: inherit;
  font-size: 0.8125rem;
  color: var(--h-text-dim);
  text-align: left;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.nb-row:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.nb-row.active {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
}

.chevron-btn,
.chevron-placeholder {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 0.875rem;
  height: 0.875rem;
  padding: 0;
  color: var(--h-text-dim);
  background: transparent;
  border: 0;
}

.chevron-btn {
  cursor: pointer;
  transition: transform 0.15s ease;
}

.chevron-btn.open {
  transform: rotate(90deg);
}

.node-icon {
  flex-shrink: 0;
  font-size: 0.875rem;
}

.node-icon.folder {
  color: var(--h-primary);
}

.node-title {
  flex: 1;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.tree-hint,
.tree-more {
  display: block;
  margin: 0.125rem 0 0.25rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.tree-more {
  padding: 0.125rem 0.375rem;
  font-family: inherit;
  cursor: pointer;
  background: transparent;
  border: 1px dashed var(--h-border);
  border-radius: 0.3125rem;
}

.tree-more:hover {
  color: var(--h-text);
  border-color: var(--h-primary-border);
}
</style>
