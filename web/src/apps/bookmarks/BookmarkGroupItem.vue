<script setup lang="ts">
import IconChevronRight from '~icons/lucide/chevron-right';
import IconFolder from '~icons/lucide/folder';
import IconFolderOpen from '~icons/lucide/folder-open';
import IconMoreHorizontal from '~icons/lucide/more-horizontal';
import IconPlus from '~icons/lucide/plus';
import { NDropdown } from 'naive-ui';
import type { DropdownOption } from 'naive-ui';
import { computed, nextTick, ref } from 'vue';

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
  'drop-on-group': [id: string, position: 'before' | 'inside' | 'after'];
}>();

const isOpen = computed(() => props.expanded[props.node.id] ?? true);
const count = computed(() => props.counts.get(props.node.id) ?? 0);
const isPicked = computed(() => props.selectedGroupIds.has(props.node.id));
const dropHint = ref<'before' | 'inside' | 'after' | null>(null);

const moreOptions: DropdownOption[] = [
  { label: '重命名', key: 'rename' },
  { type: 'divider', key: 'divider-actions' },
  { label: '删除分组', key: 'delete', props: { style: 'color: var(--h-danger)' } },
];

function onDragOver(event: DragEvent): void {
  if (!props.dragType) return;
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
  if (!props.dragType) return;
  event.preventDefault();
  event.stopPropagation();
  const position = props.dragType === 'bookmark' ? 'inside' : (dropHint.value ?? 'inside');
  dropHint.value = null;
  emit('drop-on-group', props.node.id, position);
}

function onDragStart(event: DragEvent): void {
  event.stopPropagation();
  emit('drag-start', props.node.id);
}

const editing = ref(false);
const draft = ref('');
const inputRef = ref<HTMLInputElement>();

function toggle(event: MouseEvent): void {
  event.stopPropagation();
  emit('toggle', props.node.id, !isOpen.value);
}

function startRename(event?: MouseEvent): void {
  event?.stopPropagation();
  draft.value = props.node.name;
  editing.value = true;
  void nextTick(() => {
    inputRef.value?.focus();
    inputRef.value?.select();
  });
}

function commitRename(): void {
  if (!editing.value) return;
  editing.value = false;

  const name = draft.value.trim();
  if (!name || name === props.node.name) return;
  emit('rename', props.node.id, name);
}

function onMore(key: string | number): void {
  if (key === 'rename') startRename();
  else if (key === 'delete') emit('delete', props.node.id);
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
      draggable="true"
      @click="emit('select', node.id, $event)"
      @dblclick="startRename"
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
        v-if="node.children.length > 0"
        class="chevron"
        :class="{ open: isOpen }"
        @click="toggle"
      >
        <IconChevronRight />
      </button>
      <span v-else class="chevron placeholder" />

      <component :is="isOpen ? IconFolderOpen : IconFolder" class="icon" />

      <input
        v-if="editing"
        ref="inputRef"
        v-model="draft"
        class="rename"
        @click.stop
        @keydown.enter.prevent="commitRename"
        @keydown.esc.prevent="editing = false"
        @blur="commitRename"
      />
      <span v-else class="name">{{ node.name }}</span>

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

    <div v-if="isOpen && node.children.length > 0">
      <BookmarkGroupItem
        v-for="child in node.children"
        :key="child.id"
        :node="child"
        :depth="depth + 1"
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
    </div>
  </div>
</template>

<style scoped>
.row {
  display: flex;
  position: relative;
  gap: 0.375rem;
  align-items: center;
  height: 1.875rem;
  padding-right: 0.375rem;
  font-size: 0.8125rem;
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
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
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
