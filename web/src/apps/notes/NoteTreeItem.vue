<script setup lang="ts">
import IconChevronRight from '~icons/lucide/chevron-right';
import IconFileText from '~icons/lucide/file-text';
import IconFolder from '~icons/lucide/folder';
import IconFolderOpen from '~icons/lucide/folder-open';
import IconMoreHorizontal from '~icons/lucide/more-horizontal';
import IconPlus from '~icons/lucide/plus';
import { NDropdown, type DropdownOption } from 'naive-ui';
import { computed, nextTick, ref, watch } from 'vue';

import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import MarqueeText from '@/components/ui/MarqueeText.vue';
import { getActiveNoteDrag, setActiveNoteDrag } from './drag';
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
  /** 重命名由父组件统一管理，避免虚拟列表卸载行后丢失输入 */
  renaming?: boolean;
  renameDraft?: string;
}>();

const emit = defineEmits<{
  'select-note': [id: string];
  'select-folder': [id: string];
  toggle: [id: string, open: boolean];
  'create-note': [context: { notebookId: string | null; parentNoteId: string | null }];
  'create-folder': [parentId: string | null];
  'start-rename': [id: string];
  'update-rename-draft': [value: string];
  'commit-rename': [id: string];
  'cancel-rename': [];
  'delete-folder': [id: string];
  'share-folder': [id: string];
  'toggle-select': [id: string, shiftKey: boolean];
  'long-press': [id: string];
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
const isGroup = computed(() => props.node.kind === 'group');
const hasChildren = computed(() => props.node.hasChildren || props.node.children.length > 0);
/** 多选或重命名时禁止拖拽排序，分组行只负责展开 */
const canDrag = computed(() => !props.renaming && !props.batchMode && !isGroup.value);

// 懒加载：默认全部闭合，只有用户展开过或恢复路径时才打开；「未分类」分组默认展开
const isOpen = computed(() => props.expanded[props.node.id] ?? isGroup.value);

const isActive = computed(() => {
  // 根目录「未分类」只是合成的分组行，不参与选中
  if (isGroup.value) return false;
  if (isFolder.value) {
    return props.selectedFolderId === props.node.id && props.selectedId === null;
  }
  return props.selectedId === props.node.id;
});

const icon = computed(() => {
  if (isGroup.value) return isOpen.value ? IconFolderOpen : IconFolder;
  if (!isFolder.value) return IconFileText;
  return isOpen.value ? IconFolderOpen : IconFolder;
});

const title = computed(() => (props.node.kind === 'note' ? props.node.title : props.node.name));

const inputRef = ref<HTMLInputElement>();
const dropPosition = ref<'before' | 'inside' | 'after' | null>(null);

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

function onDragStart(event: DragEvent): void {
  if (!canDrag.value) return;
  if (props.node.kind !== 'folder' && props.node.kind !== 'note') return;
  event.stopPropagation();
  const payload = {
    sourceKind: props.node.kind,
    sourceId: props.node.id,
  };
  setActiveNoteDrag(payload);
  event.dataTransfer?.setData('application/x-haven-note', JSON.stringify(payload));
  if (event.dataTransfer) event.dataTransfer.effectAllowed = 'move';
}

function onDragEnd(): void {
  setActiveNoteDrag(null);
  dropPosition.value = null;
}

function onDragOver(event: DragEvent): void {
  if (isGroup.value || props.batchMode) {
    dropPosition.value = null;
    if (event.dataTransfer) event.dataTransfer.dropEffect = 'none';
    return;
  }
  const active = getActiveNoteDrag();
  if (active?.sourceId === props.node.id) {
    dropPosition.value = null;
    if (event.dataTransfer) event.dataTransfer.dropEffect = 'none';
    return;
  }

  // 文件夹不能挂到笔记下面，拖到笔记行上时不给可放置提示
  if (props.node.kind === 'note' && active?.sourceKind === 'folder') {
    dropPosition.value = null;
    if (event.dataTransfer) event.dataTransfer.dropEffect = 'none';
    return;
  }

  if (event.dataTransfer) event.dataTransfer.dropEffect = 'move';
  // 笔记拖到文件夹上固定放进内部；文件夹之间按行内位置支持前置/放入/后置排序
  if (props.node.kind === 'folder' && active?.sourceKind !== 'folder') {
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
  if (props.node.kind === 'group' || props.batchMode) return;
  const raw = event.dataTransfer?.getData('application/x-haven-note');
  if (!raw) return;
  try {
    const source = JSON.parse(raw) as { sourceKind: 'folder' | 'note'; sourceId: string };
    if (source.sourceKind === 'folder' && props.node.kind === 'note') return;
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
  if (props.renaming) return;

  if (isGroup.value) {
    toggle();
    return;
  }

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

function onDblClick(): void {
  if (!isFolder.value) return;
  emit('start-rename', props.node.id);
}

/** 触摸端长按笔记行：进入多选或扩展区间选择 */
function onLongPress(): void {
  if (props.renaming || props.node.kind !== 'note') return;
  emit('long-press', props.node.id);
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

function createChild(): void {
  if (props.node.kind === 'group') return;
  if (props.node.kind === 'folder') {
    emit('create-note', { notebookId: props.node.id, parentNoteId: null });
    return;
  }

  emit('create-note', { notebookId: props.node.notebookId, parentNoteId: props.node.id });
}

const folderMoreOptions: DropdownOption[] = [
  { label: '新建子笔记', key: 'create-note' },
  { label: '新建子文件夹', key: 'create-folder' },
  { type: 'divider', key: 'divider-create' },
  { label: '重命名', key: 'rename' },
  { label: '分享分类', key: 'share' },
  { type: 'divider', key: 'divider-manage' },
  { label: '删除文件夹', key: 'delete', props: { style: 'color: var(--h-danger)' } },
];

function onFolderMore(key: string | number): void {
  if (key === 'create-note') emit('create-note', { notebookId: props.node.id, parentNoteId: null });
  else if (key === 'create-folder') emit('create-folder', props.node.id);
  else if (key === 'rename') emit('start-rename', props.node.id);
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
        'is-group': isGroup,
        'is-active': isActive,
        'drop-before': dropPosition === 'before',
        'drop-inside': dropPosition === 'inside',
        'drop-after': dropPosition === 'after',
      }"
      :style="{ paddingLeft: `${0.5 + depth * 0.875}rem` }"
      :draggable="canDrag"
      v-long-press="onLongPress"
      @click="onClick($event)"
      @dblclick="onDblClick"
      @dragstart="onDragStart"
      @dragend="onDragEnd"
      @dragover.prevent="onDragOver"
      @dragleave="dropPosition = null"
      @drop.prevent.stop="onDrop"
    >
      <SelectionCheck
        v-if="node.kind === 'note' && batchMode"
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
        v-if="renaming"
        ref="inputRef"
        :value="renameDraft ?? ''"
        class="rename-input"
        @click.stop
        @input="onRenameInput"
        @keydown="onRenameKeydown"
        @blur="emit('commit-rename', node.id)"
      />
      <MarqueeText v-else class="node-title" mode="hover" :speed="30" :text="title" />

      <span class="actions">
        <button v-if="!isGroup" class="action" title="新建子笔记" @click.stop="createChild">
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
  </div>
</template>

<style scoped>
/* 行高固定，避免 hover 时任何布局/绘制波动影响虚拟列表 */
.tree-node {
  height: var(--tree-row-height, 1.875rem);
  contain: layout style;
}

.row {
  position: relative;
  display: flex;
  gap: 0.375rem;
  align-items: center;
  height: var(--tree-row-height, 1.875rem);
  padding-right: 0.375rem;
  font-size: 0.8125rem;
  line-height: 1.25rem;
  color: var(--h-text-dim);
  cursor: pointer;
  border-radius: 0.4375rem;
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

.row.is-group {
  font-weight: 500;
  color: var(--h-text);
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

.row.is-group .node-icon {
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

@media (hover: none) {
  .actions {
    opacity: 1;
  }
}
</style>
