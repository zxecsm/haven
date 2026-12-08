<script setup lang="ts">
import IconBookmarks from '~icons/lucide/book-marked';
import IconInbox from '~icons/lucide/inbox';
import { computed } from 'vue';

import CatEmpty from '@/components/CatEmpty.vue';
import TrashIcon from '@/components/ui/TrashIcon.vue';
import type { BookmarkGroup } from '@/types/api';
import BookmarkGroupItem from './BookmarkGroupItem.vue';
import { buildGroupTree } from './tree';

const props = defineProps<{
  groups: BookmarkGroup[];
  selectedId: string;
  selectedGroupIds: Set<string>;
  expanded: Record<string, boolean>;
  counts: Map<string, number>;
  total: number;
  ungrouped: number;
  trashCount: number;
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
}>();

const roots = computed(() => buildGroupTree(props.groups));
</script>

<template>
  <div
    class="group-tree"
    @dragover.prevent
    @drop.prevent="dragType === 'group' && emit('drop-on-group', null, 'inside')"
  >
    <button
      class="special"
      :class="{ active: selectedId === 'all' }"
      @click="emit('select', 'all')"
      @dragover.prevent.stop
      @drop.prevent.stop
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
      @drop.prevent.stop="emit('drop-on-group', null, 'inside')"
    >
      <IconInbox class="special-icon" />
      <span class="special-name">未分类</span>
      <span class="special-count">{{ ungrouped }}</span>
    </button>

    <button
      class="special"
      :class="{ active: selectedId === 'trash' }"
      @click="emit('select', 'trash')"
      @dragover.prevent.stop
      @drop.prevent.stop
    >
      <TrashIcon class="special-icon" />
      <span class="special-name">回收站</span>
      <span class="special-count">{{ trashCount }}</span>
    </button>

    <div class="divider" />

    <div class="tree-scroll">
      <BookmarkGroupItem
        v-for="node in roots"
        :key="node.id"
        :node="node"
        :depth="0"
        :selected-id="selectedId"
        :selected-group-ids="selectedGroupIds"
        :expanded="expanded"
        :counts="counts"
        :drag-type="dragType"
        :dragging-id="draggingId"
        :select-mode="selectMode"
        @select="(id, event) => emit('select', id, event)"
        @pick="(id, event) => emit('pick', id, event)"
        @toggle="(id, open) => emit('toggle', id, open)"
        @add-group="emit('add-group', $event)"
        @rename="(id, name) => emit('rename', id, name)"
        @delete="emit('delete', $event)"
        @drag-start="emit('drag-start', $event)"
        @drag-end="emit('drag-end')"
        @drop-on-group="(id, position) => emit('drop-on-group', id, position)"
      />

      <CatEmpty
        v-if="roots.length === 0"
        size="xs"
        text="还没有分组"
        hint="点右上角 + 新建第一个分组"
      />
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
  padding: 0 0.375rem 0.5rem;
  overflow: hidden;
}

.tree-scroll {
  flex: 1;
  min-height: 0;
  padding-right: 0.125rem;
  overflow-y: auto;
}

.special {
  display: flex;
  flex-shrink: 0;
  gap: 0.4375rem;
  align-items: center;
  width: 100%;
  height: 1.875rem;
  padding: 0 0.5rem;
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

.divider {
  flex-shrink: 0;
  height: 1px;
  margin: 0.3125rem 0.375rem;
  background: var(--h-border);
}

.empty {
  padding: 0.5rem 0.75rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
}
</style>
