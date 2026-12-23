<script setup lang="ts">
import IconChevronRight from '~icons/lucide/chevron-right';
import IconFileText from '~icons/lucide/file-text';
import IconFolder from '~icons/lucide/folder';
import IconFolderOpen from '~icons/lucide/folder-open';
import { computed } from 'vue';

import MarqueeText from '@/components/ui/MarqueeText.vue';
import type { TreeNode } from '@/apps/notes/tree';

defineOptions({ name: 'PublicNoteTreeItem' });

const props = defineProps<{
  node: TreeNode;
  depth: number;
  expanded: Record<string, boolean>;
  selectedId: string | null;
}>();

const emit = defineEmits<{
  toggle: [id: string, open: boolean];
  select: [id: string];
}>();

const isFolder = computed(() => props.node.kind === 'folder');
const hasChildren = computed(() => props.node.hasChildren || props.node.children.length > 0);
const isOpen = computed(() => props.expanded[props.node.id] ?? false);
const title = computed(() => (props.node.kind === 'note' ? props.node.title : props.node.name));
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
      <MarqueeText class="node-title" mode="hover" :speed="30" :text="title" />
    </div>
  </div>
</template>

<style scoped>
.nb-row {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  width: 100%;
  height: var(--nb-row-height, 1.875rem);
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
  min-width: 0;
}
</style>
