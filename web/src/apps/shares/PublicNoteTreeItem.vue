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
/** 只有存在子项时才认定为已展开；空文件夹始终显示闭合图标 */
const isExpandedWithChildren = computed(() => isOpen.value && hasChildren.value);
const title = computed(() => (props.node.kind === 'note' ? props.node.title : props.node.name));
const icon = computed(() => {
  if (!isFolder.value) return IconFileText;
  return isExpandedWithChildren.value ? IconFolderOpen : IconFolder;
});

function onClick(): void {
  emit('select', props.node.id);
}
</script>

<template>
  <div class="nb-node">
    <div
      class="nb-row"
      :class="{ active: selectedId === node.id }"
      :style="{ paddingLeft: `${0.5 + depth * 0.875}rem` }"
      @click="onClick"
    >
      <button
        v-if="hasChildren"
        class="chevron"
        :class="{ open: isExpandedWithChildren }"
        :title="isExpandedWithChildren ? '收起' : '展开'"
        :aria-expanded="isExpandedWithChildren"
        @click.stop="emit('toggle', node.id, !isExpandedWithChildren)"
      >
        <IconChevronRight />
      </button>
      <span v-else class="chevron placeholder" aria-hidden="true" />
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
  line-height: 1.25rem;
  color: var(--h-text-dim);
  text-align: left;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.4375rem;
}

.nb-row:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.nb-row.active {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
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

.node-icon {
  flex-shrink: 0;
  font-size: 0.875rem;
}

.node-icon.folder,
.nb-row.active .node-icon {
  color: var(--h-primary);
}

.node-title {
  flex: 1;
  min-width: 0;
}
</style>
