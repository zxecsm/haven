<script setup lang="ts">
import IconChevronRight from '~icons/lucide/chevron-right';
import IconFolder from '~icons/lucide/folder';
import IconFolderOpen from '~icons/lucide/folder-open';
import IconMoreHorizontal from '~icons/lucide/more-horizontal';
import IconServer from '~icons/lucide/server';
import { NDropdown, type DropdownOption } from 'naive-ui';
import { computed, nextTick, ref } from 'vue';

import { dangerOption, dividerOption } from '@/utils/dropdown';
import HighlightText from '@/components/HighlightText.vue';
import MarqueeText from '@/components/ui/MarqueeText.vue';
import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import type { SshHost } from '@/types/api';
import type { SshGroupNode } from './tree';

defineOptions({ name: 'SshGroupNodeItem' });

const props = defineProps<{
  node: SshGroupNode;
  depth: number;
  selectedHostId: string | null;
  selectedGroupId: string | null;
  expanded: Record<string, boolean>;
  selectedIds: Set<string>;
  selectMode?: boolean;
  dropTargetId: string | null;
  dropPosition: 'before' | 'after' | 'inside' | null;
  query?: string;
}>();

const emit = defineEmits<{
  'open-host': [host: SshHost, newTab?: boolean];
  toggle: [id: string, open: boolean];
  'add-host': [groupId: string | null];
  'add-group': [parentId: string | null];
  'rename-group': [id: string, name: string];
  'delete-group': [id: string];
  'edit-host': [host: SshHost];
  'reset-host-key': [host: SshHost];
  'delete-host': [host: SshHost];
  select: [id: string, event: MouseEvent];
  'select-group': [id: string];
  'long-press': [id: string];
}>();

const isOpen = computed(() => props.expanded[props.node.id] ?? true);
const total = computed(() => props.node.hosts.length + props.node.children.length);
/** 空分组保持闭合状态（箭头收起、图标闭合） */
const showOpen = computed(() => isOpen.value && total.value > 0);

const editing = ref(false);
const draft = ref('');
const inputRef = ref<HTMLInputElement>();

const groupMenuOptions: DropdownOption[] = [
  { label: '新建主机', key: 'add-host' },
  { label: '新建子分组', key: 'add-group' },
  { label: '重命名', key: 'rename' },
  dividerOption('divider-delete'),
  dangerOption('删除分组', 'delete'),
];

const hostMenuOptions: DropdownOption[] = [
  { label: '在新标签页打开', key: 'new-tab' },
  { label: '编辑', key: 'edit' },
  { label: '重置信任指纹', key: 'reset-key' },
  dividerOption('divider-delete'),
  dangerOption('删除主机', 'delete'),
];

const groupClasses = computed(() => ({
  active: props.selectedGroupId === props.node.id,
  'drop-before': props.dropTargetId === props.node.id && props.dropPosition === 'before',
  'drop-after': props.dropTargetId === props.node.id && props.dropPosition === 'after',
  'drop-inside': props.dropTargetId === props.node.id && props.dropPosition === 'inside',
}));

function toggle(event: MouseEvent): void {
  event.stopPropagation();
  emit('toggle', props.node.id, !showOpen.value);
}

function onGroupClick(): void {
  emit('select-group', props.node.id);
}

function handleGroupMenu(key: string): void {
  if (key === 'add-host') emit('add-host', props.node.id);
  else if (key === 'add-group') emit('add-group', props.node.id);
  else if (key === 'rename') startRename();
  else if (key === 'delete') emit('delete-group', props.node.id);
}

function onHostClick(event: MouseEvent, host: SshHost): void {
  if (props.selectMode) {
    event.preventDefault();
    emit('select', host.id, event);
    return;
  }
  emit('open-host', host);
}

function onHostCheck(event: MouseEvent, host: SshHost): void {
  event.stopPropagation();
  emit('select', host.id, event);
}

/** 触摸端长按主机行：交给父级进入多选或扩展区间选择 */
function onHostLongPress(host: SshHost): void {
  emit('long-press', host.id);
}

function handleHostMenu(key: string, host: SshHost): void {
  if (key === 'new-tab') emit('open-host', host, true);
  else if (key === 'edit') emit('edit-host', host);
  else if (key === 'reset-key') emit('reset-host-key', host);
  else if (key === 'delete') emit('delete-host', host);
}

function startRename(): void {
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
  emit('rename-group', props.node.id, name);
}
</script>

<template>
  <div class="ssh-group">
    <div
      class="row group-row"
      :class="groupClasses"
      :style="{ paddingLeft: `${0.25 + depth * 0.625}rem` }"
      :data-ssh-kind="'group'"
      :data-ssh-id="node.id"
      :data-ssh-parent-id="node.parentId ?? ''"
      :draggable="!editing && !selectMode"
      @click="onGroupClick"
    >
      <button
        v-if="total > 0"
        class="chevron"
        :class="{ open: showOpen }"
        :title="showOpen ? '收起' : '展开'"
        :aria-expanded="showOpen"
        @click="toggle"
      >
        <IconChevronRight />
      </button>
      <span v-else class="chevron placeholder" aria-hidden="true" />
      <component :is="showOpen ? IconFolderOpen : IconFolder" class="icon" />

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
      <MarqueeText v-else class="name" mode="hover" :speed="30">
        <HighlightText :text="node.name" :query="query" />
      </MarqueeText>

      <span class="count">{{ total }}</span>

      <span class="actions" @click.stop @dragstart.stop data-no-touch-drag>
        <NDropdown
          trigger="click"
          size="small"
          placement="bottom-end"
          :options="groupMenuOptions"
          @select="handleGroupMenu"
        >
          <button class="action" title="更多"><IconMoreHorizontal /></button>
        </NDropdown>
      </span>
    </div>

    <div v-if="showOpen">
      <div
        v-for="host in node.hosts"
        :key="host.id"
        class="row host-row"
        :class="{
          active: selectedHostId === host.id,
          selected: selectedIds.has(host.id),
          'drop-before': dropTargetId === host.id && dropPosition === 'before',
          'drop-after': dropTargetId === host.id && dropPosition === 'after',
        }"
        :style="{ paddingLeft: `${1 + depth * 0.625}rem` }"
        :data-ssh-kind="'host'"
        :data-ssh-id="host.id"
        :data-ssh-group-id="host.groupId ?? ''"
        :draggable="!selectMode"
        v-long-press="() => onHostLongPress(host)"
        @click="onHostClick($event, host)"
      >
        <SelectionCheck
          v-if="selectMode"
          class="host-check"
          :checked="selectedIds.has(host.id)"
          :label="`选择主机 ${host.title}`"
          @pick="onHostCheck($event, host)"
        />
        <IconServer class="icon host-icon" />
        <span class="host-text">
          <MarqueeText class="name" mode="hover" :speed="30">
            <HighlightText :text="host.title" :query="query" />
          </MarqueeText>
          <MarqueeText class="host-address" mode="hover" :speed="30">
            <HighlightText :text="`${host.username}@${host.host}:${host.port}`" :query="query" />
          </MarqueeText>
        </span>
        <span class="actions" @click.stop @dragstart.stop data-no-touch-drag>
          <NDropdown
            trigger="click"
            size="small"
            placement="bottom-end"
            :options="hostMenuOptions"
            @select="(key) => handleHostMenu(String(key), host)"
          >
            <button class="action" title="更多"><IconMoreHorizontal /></button>
          </NDropdown>
        </span>
      </div>

      <SshGroupNodeItem
        v-for="child in node.children"
        :key="child.id"
        :node="child"
        :depth="depth + 1"
        :selected-host-id="selectedHostId"
        :selected-group-id="selectedGroupId"
        :expanded="expanded"
        :selected-ids="selectedIds"
        :select-mode="selectMode"
        :drop-target-id="dropTargetId"
        :drop-position="dropPosition"
        :query="query"
        @open-host="(host, newTab) => emit('open-host', host, newTab)"
        @toggle="(id, open) => emit('toggle', id, open)"
        @add-host="emit('add-host', $event)"
        @add-group="emit('add-group', $event)"
        @rename-group="(id, name) => emit('rename-group', id, name)"
        @delete-group="emit('delete-group', $event)"
        @edit-host="emit('edit-host', $event)"
        @reset-host-key="emit('reset-host-key', $event)"
        @delete-host="emit('delete-host', $event)"
        @select="(id, event) => emit('select', id, event)"
        @select-group="(id) => emit('select-group', id)"
        @long-press="(id) => emit('long-press', id)"
      />
    </div>
  </div>
</template>

<style scoped>
.row {
  position: relative;
  display: flex;
  gap: 0.25rem;
  align-items: center;
  height: 1.75rem;
  padding-right: 0.25rem;
  font-size: 0.8125rem;
  color: var(--h-text-dim);
  cursor: pointer;
  border-radius: 0.375rem;
}

.row:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.row.selected {
  background: color-mix(in oklab, var(--h-primary) 12%, transparent);
}

.group-row.active,
.host-row.active {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
}

.host-row {
  height: 2.5rem;
}

.host-check {
  flex: none;
}

.host-text {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.125rem;
  min-width: 0;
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

.icon {
  flex-shrink: 0;
  font-size: 0.8125rem;
  color: var(--h-primary);
}

.host-icon {
  color: var(--h-text-dim);
}

.name {
  flex: 1;
  min-width: 0;
}

.host-address {
  min-width: 0;
  font-size: 0.53125rem;
  color: var(--h-text-dim);
}

.count {
  flex-shrink: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  opacity: 0.8;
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

.actions {
  display: flex;
  flex-shrink: 0;
  gap: 0.0625rem;
  opacity: 0;
}

.row:hover .actions,
.row.selected .actions {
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

.row.drop-before::before,
.row.drop-after::after {
  position: absolute;
  right: 0.25rem;
  left: 0.25rem;
  height: 2px;
  background: var(--h-primary);
  border-radius: 999px;
  content: '';
}

.row.drop-before::before {
  top: -1px;
}

.row.drop-after::after {
  bottom: -1px;
}

.row.drop-inside {
  background: var(--h-primary-soft);
  box-shadow: inset 0 0 0 1px var(--h-primary-border);
}

@media (hover: none) {
  .actions {
    opacity: 1;
  }
}
</style>
