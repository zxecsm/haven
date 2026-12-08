<script setup lang="ts">
import IconChevronRight from '~icons/lucide/chevron-right';
import IconFileText from '~icons/lucide/file-text';
import IconFolder from '~icons/lucide/folder';
import IconFolderOpen from '~icons/lucide/folder-open';
import IconMoreHorizontal from '~icons/lucide/more-horizontal';
import IconPlus from '~icons/lucide/plus';
import { NDropdown, type DropdownOption } from 'naive-ui';
import { computed, nextTick, ref } from 'vue';

import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import type { TreeNode } from './tree';

defineOptions({ name: 'NoteTreeItem' });

const props = defineProps<{
  node: TreeNode;
  depth: number;
  selectedId: string | null;
  selectedFolderId: string | null;
  expanded: Record<string, boolean>;
  batchMode?: boolean;
  selectedIds?: string[];
  moreByParent?: Record<string, string | null>;
  loadingMoreByParent?: Record<string, boolean>;
}>();

const emit = defineEmits<{
  'select-note': [id: string];
  'select-folder': [id: string];
  toggle: [id: string, open: boolean];
  'load-more': [id: string];
  'create-note': [context: { notebookId: string | null; parentNoteId: string | null }];
  'create-folder': [parentId: string | null];
  'rename-folder': [id: string, name: string];
  'delete-folder': [id: string];
  'share-folder': [id: string];
  'toggle-select': [id: string, shiftKey: boolean];
  'move-node': [
    payload: {
      sourceKind: 'folder' | 'note';
      sourceId: string;
      targetKind: 'folder' | 'note' | null;
      targetId: string | null;
      position?: 'before' | 'inside' | 'after';
    },
  ];
}>();

const isFolder = computed(() => props.node.kind === 'folder');
const hasChildren = computed(() => props.node.hasChildren || props.node.children.length > 0);
const moreKey = computed(() => `${props.node.kind}:${props.node.id}`);

// 懒加载：默认全部闭合，只有用户展开过或恢复路径时才打开
const isOpen = computed(() => props.expanded[props.node.id] ?? false);

const isActive = computed(() =>
  isFolder.value
    ? props.selectedFolderId === props.node.id && props.selectedId === null
    : props.selectedId === props.node.id,
);

const icon = computed(() => {
  if (!isFolder.value) return IconFileText;
  return isOpen.value ? IconFolderOpen : IconFolder;
});

const title = computed(() => (props.node.kind === 'folder' ? props.node.name : props.node.title));

const editing = ref(false);
const draft = ref('');
const inputRef = ref<HTMLInputElement>();
const dropPosition = ref<'before' | 'inside' | 'after' | null>(null);

function onDragStart(event: DragEvent): void {
  if (editing.value) return;
  event.stopPropagation();
  event.dataTransfer?.setData(
    'application/x-haven-note',
    JSON.stringify({
      sourceKind: props.node.kind,
      sourceId: props.node.id,
    }),
  );
  if (event.dataTransfer) event.dataTransfer.effectAllowed = 'move';
}

function onDragOver(event: DragEvent): void {
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'move';
  if (props.node.kind === 'folder') {
    dropPosition.value = 'inside';
    return;
  }
  const rect = (event.currentTarget as HTMLElement).getBoundingClientRect();
  const offset = event.clientY - rect.top;
  dropPosition.value =
    offset < rect.height * 0.25 ? 'before' : offset > rect.height * 0.75 ? 'after' : 'inside';
}

function onDrop(event: DragEvent): void {
  const position = dropPosition.value ?? 'inside';
  dropPosition.value = null;
  const raw = event.dataTransfer?.getData('application/x-haven-note');
  if (!raw) return;
  try {
    const source = JSON.parse(raw) as { sourceKind: 'folder' | 'note'; sourceId: string };
    emit('move-node', {
      sourceKind: source.sourceKind,
      sourceId: source.sourceId,
      targetKind: props.node.kind,
      targetId: props.node.id,
      position,
    });
  } catch {
    // 忽略无效拖拽数据
  }
}

function toggle(): void {
  if (!hasChildren.value) return;
  emit('toggle', props.node.id, !isOpen.value);
}

function onClick(event: MouseEvent): void {
  if (editing.value) return;

  if (props.node.kind === 'note') {
    if (props.batchMode) {
      emit('toggle-select', props.node.id, event.shiftKey);
      return;
    }
    emit('select-note', props.node.id);
    return;
  }

  emit('select-folder', props.node.id);
  toggle();
}

function startRename(): void {
  if (props.node.kind !== 'folder') return;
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
  if (!name || props.node.kind !== 'folder' || name === props.node.name) return;
  emit('rename-folder', props.node.id, name);
}

function cancelRename(): void {
  editing.value = false;
}

function createChild(): void {
  if (props.node.kind === 'folder') {
    emit('create-note', { notebookId: props.node.id, parentNoteId: null });
    return;
  }

  emit('create-note', { notebookId: props.node.notebookId, parentNoteId: props.node.id });
}

const folderMoreOptions: DropdownOption[] = [
  { label: '重命名', key: 'rename' },
  { label: '分享分类', key: 'share' },
  { type: 'divider', key: 'divider' },
  { label: '删除文件夹', key: 'delete', props: { style: 'color: var(--h-danger)' } },
];

function onFolderMore(key: string | number): void {
  if (key === 'rename') startRename();
  else if (key === 'share') emit('share-folder', props.node.id);
  else if (key === 'delete') emit('delete-folder', props.node.id);
}
</script>

<template>
  <div class="tree-node">
    <div
      class="row"
      :class="{
        'is-folder': isFolder,
        'is-active': isActive,
        'drop-before': dropPosition === 'before',
        'drop-inside': dropPosition === 'inside',
        'drop-after': dropPosition === 'after',
      }"
      :style="{ paddingLeft: `${0.5 + depth * 0.875}rem` }"
      :draggable="!editing && !batchMode"
      @click="onClick($event)"
      @dblclick="startRename"
      @dragstart="onDragStart"
      @dragover.prevent="onDragOver"
      @dragleave="dropPosition = null"
      @drop.prevent.stop="onDrop"
    >
      <SelectionCheck
        v-if="!isFolder && batchMode"
        class="batch-check"
        :checked="Boolean(selectedIds?.includes(node.id))"
        :label="`选择 ${title}`"
        @pick="(event) => emit('toggle-select', node.id, event.shiftKey)"
      />

      <button
        v-if="hasChildren"
        class="chevron"
        :class="{ open: isOpen }"
        :title="isOpen ? '收起' : '展开'"
        @click.stop="toggle"
      >
        <IconChevronRight />
      </button>
      <span v-else class="chevron placeholder" />

      <component :is="icon" class="node-icon" />

      <input
        v-if="editing"
        ref="inputRef"
        v-model="draft"
        class="rename-input"
        @click.stop
        @keydown.enter.prevent="commitRename"
        @keydown.esc.prevent="cancelRename"
        @blur="commitRename"
      />
      <span v-else class="node-title">{{ title }}</span>

      <span class="actions">
        <button class="action" title="新建子笔记" @click.stop="createChild">
          <IconPlus />
        </button>
        <NDropdown
          v-if="isFolder"
          trigger="click"
          size="small"
          :options="folderMoreOptions"
          @select="onFolderMore"
        >
          <button class="action" title="更多" @click.stop>
            <IconMoreHorizontal />
          </button>
        </NDropdown>
      </span>
    </div>

    <div v-if="isOpen" class="children">
      <NoteTreeItem
        v-for="child in node.children"
        :key="child.id"
        :node="child"
        :depth="depth + 1"
        :selected-id="selectedId"
        :selected-folder-id="selectedFolderId"
        :expanded="expanded"
        :batch-mode="batchMode"
        :selected-ids="selectedIds"
        :more-by-parent="moreByParent"
        :loading-more-by-parent="loadingMoreByParent"
        @select-note="emit('select-note', $event)"
        @select-folder="emit('select-folder', $event)"
        @toggle="(id, open) => emit('toggle', id, open)"
        @load-more="emit('load-more', $event)"
        @create-note="emit('create-note', $event)"
        @create-folder="emit('create-folder', $event)"
        @rename-folder="(id, name) => emit('rename-folder', id, name)"
        @delete-folder="emit('delete-folder', $event)"
        @share-folder="emit('share-folder', $event)"
        @toggle-select="(id, shiftKey) => emit('toggle-select', id, shiftKey)"
        @move-node="emit('move-node', $event)"
      />

      <p v-if="loadingMoreByParent?.[moreKey]" class="tree-hint">加载中…</p>
      <button
        v-else-if="moreByParent?.[moreKey]"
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
.row {
  position: relative;
  display: flex;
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

.row:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.row.is-active {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
}

.row.is-folder {
  font-weight: 500;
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

.chevron {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1rem;
  height: 1rem;
  padding: 0;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.25rem;
  transition: transform 0.15s ease;
}

.chevron.open {
  transform: rotate(90deg);
}

.chevron.placeholder {
  cursor: default;
}

.batch-check {
  flex-shrink: 0;
}

.node-icon {
  flex-shrink: 0;
  font-size: 0.875rem;
  color: var(--h-text-dim);
}

.row.is-folder .node-icon {
  color: var(--h-primary);
}

.node-title {
  flex: 1;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.rename-input {
  flex: 1;
  min-width: 0;
  height: 1.5rem;
  padding: 0 0.375rem;
  font: inherit;
  color: var(--h-text-strong);
  background: var(--h-surface);
  border: 1px solid var(--h-primary-border);
  border-radius: 0.3125rem;
  outline: none;
}

.actions {
  display: flex;
  flex-shrink: 0;
  gap: 0.125rem;
  opacity: 0;
  transition: opacity 0.12s ease;
}

.row:hover .actions,
.row:focus-within .actions {
  opacity: 1;
}

.action {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.375rem;
  height: 1.375rem;
  font-size: 0.875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.3125rem;
}

.action:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.action.danger:hover {
  color: var(--h-danger);
  background: color-mix(in oklab, var(--h-danger) 16%, transparent);
}

.tree-hint,
.tree-more {
  display: block;
  margin: 0.1875rem 0 0.25rem 0.5rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.tree-hint {
  pointer-events: none;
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

@media (hover: none) {
  .actions {
    opacity: 1;
  }
}
</style>
