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
import type { NoteTreeTarget, TreeNode } from './tree';

defineOptions({ name: 'NoteTreeItem' });

const props = defineProps<{
  node: TreeNode;
  depth: number;
  /** 编辑区当前打开的笔记，始终保留高亮 */
  openNoteId: string | null;
  /** 新建 / 导入等操作的目标落点 */
  target: NoteTreeTarget;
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
  'select-root': [];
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
/** 只有存在子项时才认定为已展开；空文件夹即使持久化为 true 也显示闭合图标 */
const isExpandedWithChildren = computed(() => isOpen.value && hasChildren.value);

/** 正在编辑的笔记：与操作目标解耦，点击文件夹或空白不会让它失去高亮 */
const isOpenNote = computed(() => props.node.kind === 'note' && props.openNoteId === props.node.id);

const isTarget = computed(() => {
  if (isGroup.value) return props.target.kind === 'root';
  // 笔记作为目标时就是当前打开的笔记，只用图标主色标记，不再叠加整行底色
  if (props.node.kind === 'note') return false;
  return props.target.kind === 'folder' && props.target.id === props.node.id;
});

const icon = computed(() => {
  if (!isFolder.value && !isGroup.value) return IconFileText;
  // 空文件夹（没有子项）始终用闭合图标，即使展开状态被持久化为 true
  return isExpandedWithChildren.value ? IconFolderOpen : IconFolder;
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
  if (props.batchMode) {
    dropPosition.value = null;
    if (event.dataTransfer) event.dataTransfer.dropEffect = 'none';
    return;
  }
  const active = getActiveNoteDrag();
  if (!isGroup.value && active?.sourceId === props.node.id) {
    dropPosition.value = null;
    if (event.dataTransfer) event.dataTransfer.dropEffect = 'none';
    return;
  }

  // 根目录「未分类」接收所有笔记 / 文件夹，放到最顶层
  if (isGroup.value) {
    if (event.dataTransfer) event.dataTransfer.dropEffect = 'move';
    dropPosition.value = 'inside';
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
  if (props.batchMode) return;
  const raw = event.dataTransfer?.getData('application/x-haven-note');
  if (!raw) return;
  try {
    const source = JSON.parse(raw) as { sourceKind: 'folder' | 'note'; sourceId: string };
    if (props.node.kind === 'group') {
      emit('move-node', {
        sourceKind: source.sourceKind,
        sourceId: source.sourceId,
        targetKind: null,
        targetId: null,
        position: 'inside',
      });
      return;
    }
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
  emit('toggle', props.node.id, !isExpandedWithChildren.value);
}

function onClick(event: MouseEvent): void {
  if (props.renaming) return;

  if (isGroup.value) {
    emit('select-root');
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
  if (props.node.kind === 'group') {
    emit('create-note', { notebookId: null, parentNoteId: null });
    return;
  }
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

/** 根目录只能新建，不提供重命名 / 分享 / 删除 */
const rootMoreOptions: DropdownOption[] = [
  { label: '新建子笔记', key: 'create-note' },
  { label: '新建子文件夹', key: 'create-folder' },
];

const moreOptions = computed(() => (isGroup.value ? rootMoreOptions : folderMoreOptions));

function onFolderMore(key: string | number): void {
  if (key === 'create-note') {
    emit(
      'create-note',
      props.node.kind === 'group'
        ? { notebookId: null, parentNoteId: null }
        : { notebookId: props.node.id, parentNoteId: null },
    );
  } else if (key === 'create-folder') {
    emit('create-folder', props.node.kind === 'group' ? null : props.node.id);
  } else if (props.node.kind === 'folder') {
    if (key === 'rename') emit('start-rename', props.node.id);
    else if (key === 'share') emit('share-folder', props.node.id);
    else if (key === 'delete') emit('delete-folder', props.node.id);
  }
}
</script>

<template>
  <div class="tree-node">
    <div
      class="row"
      :class="{
        'is-folder': isFolder,
        'is-group': isGroup,
        'is-open': isOpenNote,
        'is-target': isTarget,
        'drop-before': dropPosition === 'before',
        'drop-inside': dropPosition === 'inside',
        'drop-after': dropPosition === 'after',
      }"
      :style="{ paddingLeft: `${0.5 + depth * 0.875}rem` }"
      :draggable="canDrag"
      v-long-press="onLongPress"
      @click="onClick($event)"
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
        :class="{ open: isExpandedWithChildren }"
        :title="isExpandedWithChildren ? '收起' : '展开'"
        :aria-expanded="isExpandedWithChildren"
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
        <button class="action" title="新建子笔记" @click.stop="createChild">
          <IconPlus />
        </button>
        <NDropdown
          v-if="isFolder || isGroup"
          trigger="click"
          size="small"
          :options="moreOptions"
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

.row.is-target {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
}

/* 当前打开的笔记只把图标换成主色，不再额外画边框或底色 */
.row.is-open .node-icon {
  color: var(--h-primary);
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
