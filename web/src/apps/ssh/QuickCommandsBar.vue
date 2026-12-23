<script setup lang="ts">
import IconMoreHorizontal from '~icons/lucide/more-horizontal';
import IconPlus from '~icons/lucide/plus';
import IconTerminal from '~icons/lucide/terminal';
import {
  NButton,
  NDropdown,
  NForm,
  NInput,
  NSwitch,
  useMessage,
  type DropdownOption,
} from 'naive-ui';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { useDirtyForm } from '@/composables/useDirtyForm';
import { onKeyStroke } from '@vueuse/core';
import { computed, onMounted, reactive, ref, watch } from 'vue';

import { sshApi } from '@/api/ssh';
import CatEmpty from '@/components/CatEmpty.vue';
import FolderSelect from '@/components/FolderSelect.vue';
import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import SelectionBar from '@/components/SelectionBar.vue';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';
import MarqueeText from '@/components/ui/MarqueeText.vue';
import type { SshQuickCommand, SshQuickGroup } from '@/types/api';
import { dangerOption, dividerOption } from '@/utils/dropdown';

const emit = defineEmits<{
  run: [command: string, enter: boolean];
}>();

const selectMode = defineModel<boolean>('selectMode', { default: false });

const message = useMessage();
const dialog = useSafeDialog();

const groups = ref<SshQuickGroup[]>([]);
const activeGroupId = ref('');
const loading = ref(false);

const activeGroup = computed(
  () => groups.value.find((group) => group.id === activeGroupId.value) ?? groups.value[0] ?? null,
);

const selectedGroupIds = ref<Set<string>>(new Set());
const groupAnchor = ref<string | null>(null);
const selectedCommandIds = ref<Set<string>>(new Set());
const commandAnchor = ref<string | null>(null);
const moveTargetGroupId = ref('');

const selectedGroups = computed(() =>
  groups.value.filter((group) => selectedGroupIds.value.has(group.id)),
);
const selectedCommands = computed(() =>
  (activeGroup.value?.commands ?? []).filter((command) => selectedCommandIds.value.has(command.id)),
);

/** 按当前展示顺序收集选中的分组 ID */
function selectedOrderedGroupIds(): string[] {
  const ordered = selectedGroups.value.map((group) => group.id);
  const seen = new Set(ordered);
  for (const id of selectedGroupIds.value) {
    if (!seen.has(id)) {
      seen.add(id);
      ordered.push(id);
    }
  }
  return ordered;
}

/** 按当前展示顺序收集选中的命令 ID */
function selectedOrderedCommandIds(): string[] {
  const ordered = selectedCommands.value.map((command) => command.id);
  const seen = new Set(ordered);
  for (const id of selectedCommandIds.value) {
    if (!seen.has(id)) {
      seen.add(id);
      ordered.push(id);
    }
  }
  return ordered;
}
const allGroupsSelected = computed(
  () =>
    groups.value.length > 0 && groups.value.every((group) => selectedGroupIds.value.has(group.id)),
);
const allCommandsSelected = computed(() => {
  const commands = activeGroup.value?.commands ?? [];
  return (
    commands.length > 0 && commands.every((command) => selectedCommandIds.value.has(command.id))
  );
});

function clearGroupSelection(): void {
  groupAnchor.value = null;
  selectedGroupIds.value = new Set();
  moveTargetGroupId.value = '';
}

function clearCommandSelection(): void {
  commandAnchor.value = null;
  selectedCommandIds.value = new Set();
}

function exitSelectMode(): void {
  if (!selectMode.value) return;
  selectMode.value = false;
  clearGroupSelection();
  clearCommandSelection();
}

watch(selectMode, (value) => {
  if (value) {
    resetDrag();
    return;
  }
  clearGroupSelection();
  clearCommandSelection();
});

onKeyStroke('Escape', () => {
  if (selectMode.value) exitSelectMode();
});

function toggleGroupSelection(id: string): void {
  if (selectedCommandIds.value.size > 0) clearCommandSelection();
  const next = new Set(selectedGroupIds.value);
  if (next.has(id)) next.delete(id);
  else next.add(id);
  selectedGroupIds.value = next;
  groupAnchor.value = id;
}

function selectGroupRange(id: string): void {
  const ids = groups.value.map((group) => group.id);
  const to = ids.indexOf(id);
  const from = groupAnchor.value ? ids.indexOf(groupAnchor.value) : -1;
  if (to < 0) return;
  if (from < 0) {
    selectedGroupIds.value = new Set([id]);
    groupAnchor.value = id;
    return;
  }
  const start = Math.min(from, to);
  const end = Math.max(from, to);
  selectedGroupIds.value = new Set(ids.slice(start, end + 1));
  groupAnchor.value = id;
}

function toggleCommandSelection(id: string): void {
  if (selectedGroupIds.value.size > 0) clearGroupSelection();
  const next = new Set(selectedCommandIds.value);
  if (next.has(id)) next.delete(id);
  else next.add(id);
  selectedCommandIds.value = next;
  commandAnchor.value = id;
}

function selectCommandRange(id: string): void {
  const ids = (activeGroup.value?.commands ?? []).map((command) => command.id);
  const to = ids.indexOf(id);
  const from = commandAnchor.value ? ids.indexOf(commandAnchor.value) : -1;
  if (to < 0) return;
  if (from < 0) {
    selectedCommandIds.value = new Set([id]);
    commandAnchor.value = id;
    return;
  }
  const start = Math.min(from, to);
  const end = Math.max(from, to);
  selectedCommandIds.value = new Set(ids.slice(start, end + 1));
  commandAnchor.value = id;
}

function selectGroup(id: string): void {
  activeGroupId.value = id;
  clearCommandSelection();
}

function onGroupClick(event: MouseEvent, group: SshQuickGroup): void {
  if (!selectMode.value) {
    selectGroup(group.id);
    return;
  }
  if (event.shiftKey) {
    event.preventDefault();
    selectGroupRange(group.id);
    return;
  }
  toggleGroupSelection(group.id);
}

function onCommandClick(event: MouseEvent, command: SshQuickCommand): void {
  if (!selectMode.value) {
    runCommand(command);
    return;
  }
  if (event.shiftKey) {
    event.preventDefault();
    selectCommandRange(command.id);
    return;
  }
  toggleCommandSelection(command.id);
}

/** 触摸端长按快捷分组：仅在已进入多选且存在选中项时从锚点做区间选择 */
function onGroupLongPress(group: SshQuickGroup): void {
  if (!selectMode.value || selectedGroupIds.value.size === 0 || !groupAnchor.value) return;
  if (selectedGroupIds.value.has(group.id)) {
    groupAnchor.value = group.id;
    return;
  }
  selectGroupRange(group.id);
}

/** 触摸端长按快捷命令：仅在已进入多选且存在选中项时从锚点做区间选择 */
function onCommandLongPress(command: SshQuickCommand): void {
  if (!selectMode.value || selectedCommandIds.value.size === 0 || !commandAnchor.value) return;
  if (selectedCommandIds.value.has(command.id)) {
    commandAnchor.value = command.id;
    return;
  }
  selectCommandRange(command.id);
}

async function load(): Promise<void> {
  loading.value = true;
  try {
    groups.value = await sshApi.quick();
    clearGroupSelection();
    clearCommandSelection();
    if (!groups.value.some((group) => group.id === activeGroupId.value)) {
      activeGroupId.value =
        groups.value.find((group) => group.isDefault)?.id ?? groups.value[0]?.id ?? '';
    }
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    loading.value = false;
  }
}

onMounted(load);
defineExpose({ reload: load });

/* ------------------------------- 分组菜单 ------------------------------- */

function groupMenu(group: SshQuickGroup): DropdownOption[] {
  return [
    { label: '添加命令', key: 'add' },
    { label: '编辑分组', key: 'edit' },
    dividerOption('divider-delete'),
    dangerOption('删除分组', 'delete'),
  ];
}

function handleGroupAction(key: string, group: SshQuickGroup): void {
  if (key === 'add') {
    openCommandModal(null, group.id);
  } else if (key === 'edit') {
    openGroupModal(group);
  } else if (key === 'delete') {
    removeGroup(group);
  }
}

function commandMenu(): DropdownOption[] {
  return [
    { label: '编辑命令', key: 'edit' },
    dividerOption('divider-delete'),
    dangerOption('删除命令', 'delete'),
  ];
}

function handleCommandAction(key: string, command: SshQuickCommand): void {
  if (key === 'edit') openCommandModal(command);
  else if (key === 'delete') removeCommand(command);
}

/* ------------------------------- 分组编辑 ------------------------------- */

const groupModal = ref(false);
const editingGroup = ref<SshQuickGroup | null>(null);
const groupTitle = ref('');
const savingGroup = ref(false);

const groupGuard = useDirtyForm(
  () => [groupTitle.value],
  () => {
    groupModal.value = false;
  },
  '分组名称已经修改，关闭后不会保留。',
);
const { closeNow: closeQuickGroupNow, confirmMaskClose: confirmQuickGroupMask } = groupGuard;

function openGroupModal(group: SshQuickGroup | null): void {
  editingGroup.value = group;
  groupTitle.value = group?.title ?? '';
  groupModal.value = true;
  groupGuard.markClean();
}

async function saveGroup(): Promise<void> {
  const title = groupTitle.value.trim();
  if (!title) {
    message.warning('请输入分组名称');
    return;
  }

  savingGroup.value = true;
  try {
    if (editingGroup.value) {
      await sshApi.updateQuickGroup(editingGroup.value.id, title);
    } else {
      const created = await sshApi.createQuickGroup(title);
      activeGroupId.value = created.id;
    }
    closeQuickGroupNow();
    await load();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    savingGroup.value = false;
  }
}

function removeGroup(group: SshQuickGroup): void {
  dialog.warning({
    title: '删除快捷命令分组',
    content: `「${group.title}」里的命令会一并删除。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await sshApi.removeQuickGroup(group.id);
        await load();
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

/* ------------------------------- 命令编辑 ------------------------------- */

const commandModal = ref(false);
const editingCommand = ref<SshQuickCommand | null>(null);
const savingCommand = ref(false);
const commandForm = reactive({
  groupId: '',
  title: '',
  command: '',
  enter: false,
});

const commandGuard = useDirtyForm(
  () => [commandForm.groupId, commandForm.title, commandForm.command, commandForm.enter],
  () => {
    commandModal.value = false;
  },
  '快捷命令已经修改，关闭后不会保留。',
);
const { closeNow: closeQuickCommandNow, confirmMaskClose: confirmQuickCommandMask } = commandGuard;

const groupSelectNodes = computed(() =>
  groups.value.map((group) => ({
    id: group.id,
    name: group.title,
    sortOrder: group.sortOrder,
  })),
);

function openCommandModal(command: SshQuickCommand | null, groupId?: string): void {
  if (!command && !activeGroup.value && !groupId) {
    message.warning('请先创建快捷命令分组');
    return;
  }
  editingCommand.value = command;
  commandForm.groupId = command?.groupId ?? groupId ?? activeGroup.value?.id ?? '';
  commandForm.title = command?.title ?? '';
  commandForm.command = command?.command ?? '';
  commandForm.enter = command?.enter ?? false;
  commandModal.value = true;
  commandGuard.markClean();
}

async function saveCommand(): Promise<void> {
  const title = commandForm.title.trim();
  const command = commandForm.command;
  if (!title) {
    message.warning('请输入标题');
    return;
  }
  if (!command.trim()) {
    message.warning('请输入命令');
    return;
  }

  savingCommand.value = true;
  try {
    if (editingCommand.value) {
      await sshApi.updateQuickCommand(editingCommand.value.id, {
        groupId: commandForm.groupId,
        title,
        command,
        enter: commandForm.enter,
      });
    } else {
      await sshApi.createQuickCommand({
        groupId: commandForm.groupId,
        title,
        command,
        enter: commandForm.enter,
      });
    }
    activeGroupId.value = commandForm.groupId;
    closeQuickCommandNow();
    await load();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    savingCommand.value = false;
  }
}

function removeCommand(command: SshQuickCommand): void {
  dialog.warning({
    title: '删除快捷命令',
    content: `确认删除「${command.title}」？`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await sshApi.removeQuickCommand(command.id);
        await load();
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

/* -------------------------------- 拖拽 / 批量 -------------------------------- */

/** 多选状态下禁止拖拽排序 */
const canDrag = computed(() => !selectMode.value);
const dragGroupIds = ref<string[]>([]);
const dragCommandIds = ref<string[]>([]);
const groupDropId = ref('');
const groupDropPosition = ref<'before' | 'after' | null>(null);
const commandDropId = ref('');
const commandDropPosition = ref<'before' | 'after' | null>(null);

function resetDrag(): void {
  dragGroupIds.value = [];
  dragCommandIds.value = [];
  groupDropId.value = '';
  groupDropPosition.value = null;
  commandDropId.value = '';
  commandDropPosition.value = null;
}

function onGroupDragStart(event: DragEvent, group: SshQuickGroup): void {
  if (!canDrag.value) return;
  const ids = selectedGroupIds.value.has(group.id) ? selectedOrderedGroupIds() : [group.id];
  dragGroupIds.value = ids;
  dragCommandIds.value = [];
  event.dataTransfer?.setData('text/plain', JSON.stringify({ kind: 'quick-group', ids }));
}

function onCommandDragStart(event: DragEvent, command: SshQuickCommand): void {
  if (!canDrag.value) return;
  const ids = selectedCommandIds.value.has(command.id)
    ? selectedOrderedCommandIds()
    : [command.id];
  dragCommandIds.value = ids;
  dragGroupIds.value = [];
  event.dataTransfer?.setData('text/plain', JSON.stringify({ kind: 'quick-command', ids }));
}

function onGroupDragOver(event: DragEvent, group: SshQuickGroup): void {
  if (!canDrag.value) return;
  if (dragGroupIds.value.length === 0 && dragCommandIds.value.length === 0) return;
  if (dragGroupIds.value.includes(group.id)) {
    groupDropId.value = '';
    groupDropPosition.value = null;
    return;
  }
  event.preventDefault();
  const rect = (event.currentTarget as HTMLElement).getBoundingClientRect();
  if (dragCommandIds.value.length > 0) {
    groupDropPosition.value = null;
  } else {
    groupDropPosition.value = event.clientX - rect.left < rect.width / 2 ? 'before' : 'after';
  }
  groupDropId.value = group.id;
}

function onGroupDragLeave(group: SshQuickGroup): void {
  if (groupDropId.value === group.id) {
    groupDropId.value = '';
    groupDropPosition.value = null;
  }
}

async function dropOnGroup(group: SshQuickGroup): Promise<void> {
  if (!canDrag.value) {
    resetDrag();
    return;
  }
  const commandIds = [...dragCommandIds.value];
  const groupIds = [...dragGroupIds.value];
  const position = groupDropPosition.value;
  resetDrag();
  if (groupIds.length > 0 && groupIds.includes(group.id)) return;

  try {
    if (commandIds.length > 0) {
      await sshApi.moveQuickCommands(commandIds, group.id);
      activeGroupId.value = group.id;
      await load();
    } else if (groupIds.length > 0) {
      await sshApi.positionQuickGroups(groupIds, {
        beforeId: position === 'before' ? group.id : null,
        afterId: position === 'after' ? group.id : null,
      });
      await load();
    }
  } catch (error) {
    message.error((error as Error).message);
  }
}

function onCommandDragOver(event: DragEvent, command: SshQuickCommand): void {
  if (!canDrag.value || dragCommandIds.value.length === 0) return;
  if (dragCommandIds.value.includes(command.id)) {
    commandDropId.value = '';
    commandDropPosition.value = null;
    return;
  }
  event.preventDefault();
  event.stopPropagation();
  const rect = (event.currentTarget as HTMLElement).getBoundingClientRect();
  commandDropId.value = command.id;
  commandDropPosition.value = event.clientX - rect.left < rect.width / 2 ? 'before' : 'after';
}

function onCommandDragLeave(command: SshQuickCommand): void {
  if (commandDropId.value === command.id) {
    commandDropId.value = '';
    commandDropPosition.value = null;
  }
}

async function dropOnCommand(target: SshQuickCommand): Promise<void> {
  if (!canDrag.value) {
    resetDrag();
    return;
  }
  const ids = [...dragCommandIds.value];
  const position = commandDropPosition.value ?? 'before';
  resetDrag();
  if (ids.length === 0 || ids.includes(target.id) || !activeGroup.value) return;

  try {
    await sshApi.positionQuickCommands(activeGroup.value.id, ids, {
      beforeId: position === 'before' ? target.id : null,
      afterId: position === 'after' ? target.id : null,
    });
    await load();
  } catch (error) {
    message.error((error as Error).message);
  }
}

function toggleAllGroups(): void {
  if (allGroupsSelected.value) {
    clearGroupSelection();
    return;
  }
  selectedGroupIds.value = new Set(groups.value.map((group) => group.id));
  groupAnchor.value = groups.value[0]?.id ?? null;
}

function toggleAllCommands(): void {
  if (allCommandsSelected.value) {
    clearCommandSelection();
    return;
  }
  const commands = activeGroup.value?.commands ?? [];
  selectedCommandIds.value = new Set(commands.map((command) => command.id));
  commandAnchor.value = commands[0]?.id ?? null;
}

function removeSelectedGroups(): void {
  const ids = selectedOrderedGroupIds();
  if (ids.length === 0) return;
  dialog.warning({
    title: '删除快捷命令分组',
    content: `选中的 ${ids.length} 个分组及其命令会一并删除。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await sshApi.removeQuickGroups(ids);
      } catch (error) {
        message.error((error as Error).message);
      } finally {
        await load();
      }
    },
  });
}

function removeSelectedCommands(): void {
  const ids = selectedOrderedCommandIds();
  if (ids.length === 0) return;
  dialog.warning({
    title: '删除快捷命令',
    content: `确认删除选中的 ${ids.length} 条快捷命令？`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await sshApi.removeQuickCommands(ids);
      } catch (error) {
        message.error((error as Error).message);
      } finally {
        await load();
      }
    },
  });
}

async function moveSelectedCommands(): Promise<void> {
  const ids = selectedOrderedCommandIds();
  if (ids.length === 0 || !moveTargetGroupId.value) return;
  try {
    await sshApi.moveQuickCommands(ids, moveTargetGroupId.value);
    activeGroupId.value = moveTargetGroupId.value;
    await load();
  } catch (error) {
    message.error((error as Error).message);
  }
}

function runCommand(command: SshQuickCommand): void {
  emit('run', command.command, command.enter);
}
</script>

<template>
  <section class="quick-bar">
    <div
      class="quick-groups"
      :data-long-press-select="selectMode && selectedGroupIds.size > 0 ? '' : undefined"
    >
      <div
        v-for="group in groups"
        :key="group.id"
        class="quick-group"
        :class="{
          active: group.id === activeGroup?.id,
          selected: selectedGroupIds.has(group.id),
          dragging: dragGroupIds.includes(group.id),
          'drop-before': groupDropId === group.id && groupDropPosition === 'before',
          'drop-after': groupDropId === group.id && groupDropPosition === 'after',
        }"
        :draggable="canDrag"
        v-long-press="() => onGroupLongPress(group)"
        @dragstart="onGroupDragStart($event, group)"
        @dragend="resetDrag"
        @dragover="onGroupDragOver($event, group)"
        @dragleave="onGroupDragLeave(group)"
        @drop.prevent="dropOnGroup(group)"
      >
        <SelectionCheck
          v-if="selectMode"
          class="quick-check"
          :checked="selectedGroupIds.has(group.id)"
          :label="`选择分组 ${group.title}`"
          @pick="onGroupClick($event, group)"
        />
        <button class="group-title" data-allow-long-press @click="onGroupClick($event, group)">
          {{ group.title }}
        </button>
        <NDropdown
          trigger="click"
          size="small"
          :options="groupMenu(group)"
          @select="(key: string) => handleGroupAction(key, group)"
        >
          <NButton
            quaternary
            size="tiny"
            class="group-menu h-icon-btn"
            title="分组操作"
            aria-label="分组操作"
          >
            <template #icon><IconMoreHorizontal /></template>
          </NButton>
        </NDropdown>
      </div>

      <NButton
        quaternary
        size="tiny"
        class="group-add h-icon-btn"
        title="新建分组"
        aria-label="新建分组"
        @click="openGroupModal(null)"
      >
        <template #icon><IconPlus /></template>
      </NButton>
    </div>

    <SelectionBar
      v-if="selectedGroupIds.size > 0"
      :count="selectedGroupIds.size"
      :all-selected="allGroupsSelected"
      @toggle-all="toggleAllGroups"
      @clear="exitSelectMode"
    >
      <NButton size="tiny" type="error" ghost @click="removeSelectedGroups"> 删除 </NButton>
    </SelectionBar>

    <SelectionBar
      v-if="selectedCommandIds.size > 0"
      :count="selectedCommandIds.size"
      :all-selected="allCommandsSelected"
      @toggle-all="toggleAllCommands"
      @clear="exitSelectMode"
    >
      <FolderSelect
        v-model="moveTargetGroupId"
        size="tiny"
        :nodes="groupSelectNodes"
        placeholder="移动到分组"
        search-placeholder="搜索分组…"
        empty-text="没有匹配的分组"
        class="quick-move-select"
      />
      <NButton size="tiny" :disabled="!moveTargetGroupId" @click="moveSelectedCommands">
        移动
      </NButton>
      <NButton size="tiny" type="error" ghost @click="removeSelectedCommands"> 删除 </NButton>
    </SelectionBar>

    <div
      class="quick-commands"
      :data-long-press-select="selectMode && selectedCommandIds.size > 0 ? '' : undefined"
    >
      <div
        v-for="command in activeGroup?.commands ?? []"
        :key="command.id"
        class="quick-command"
        :class="{
          selected: selectedCommandIds.has(command.id),
          dragging: dragCommandIds.includes(command.id),
          'drop-before': commandDropId === command.id && commandDropPosition === 'before',
          'drop-after': commandDropId === command.id && commandDropPosition === 'after',
        }"
        :title="`${command.command}\n自动回车：${command.enter ? '是' : '否'}`"
        :draggable="canDrag"
        v-long-press="() => onCommandLongPress(command)"
        @dragstart="onCommandDragStart($event, command)"
        @dragend="resetDrag"
        @dragover="onCommandDragOver($event, command)"
        @dragleave="onCommandDragLeave(command)"
        @drop.prevent.stop="dropOnCommand(command)"
        @click="onCommandClick($event, command)"
      >
        <SelectionCheck
          v-if="selectMode"
          class="quick-check command-check"
          :checked="selectedCommandIds.has(command.id)"
          :label="`选择命令 ${command.title}`"
          @pick="onCommandClick($event, command)"
        />
        <IconTerminal class="command-icon" />
        <MarqueeText class="command-title" mode="hover" :speed="30" :text="command.title" />
        <NDropdown
          trigger="click"
          size="small"
          placement="bottom-end"
          :options="commandMenu()"
          @select="(key) => handleCommandAction(String(key), command)"
        >
          <NButton
            quaternary
            size="tiny"
            class="command-action h-icon-btn"
            title="更多"
            aria-label="更多"
            @click.stop
          >
            <template #icon><IconMoreHorizontal /></template>
          </NButton>
        </NDropdown>
      </div>

      <NButton
        size="tiny"
        class="command-add"
        :disabled="!activeGroup"
        :title="activeGroup ? '添加快捷命令' : '请先创建分组'"
        @click="openCommandModal(null)"
      >
        <template #icon><IconPlus /></template>
        添加命令
      </NButton>

      <CatEmpty
        v-if="!loading && groups.length === 0"
        size="sm"
        text="还没有快捷命令分组"
        hint="先点上方 + 创建一个分组"
      />
      <CatEmpty
        v-else-if="!loading && activeGroup && activeGroup.commands.length === 0"
        size="sm"
        text="这个分组还没有快捷命令"
        hint="点「添加命令」创建一条"
      />
    </div>

    <FormDialog
      :show="groupModal"
      :title="editingGroup ? '编辑快捷命令分组' : '新建快捷命令分组'"
      width="sm"
      @mask-click="confirmQuickGroupMask"
      @esc="closeQuickGroupNow"
      @update:show="(value) => !value && closeQuickGroupNow()"
    >
      <NForm label-placement="top" size="small">
        <FormField label="分组名称" required>
          <NInput v-model:value="groupTitle" placeholder="分组名称" @keydown.enter="saveGroup" />
        </FormField>
      </NForm>
      <template #footer>
        <FormActions :loading="savingGroup" @cancel="closeQuickGroupNow()" @submit="saveGroup" />
      </template>
    </FormDialog>

    <FormDialog
      :show="commandModal"
      :title="editingCommand ? '编辑快捷命令' : '添加快捷命令'"
      width="md"
      @mask-click="confirmQuickCommandMask"
      @esc="closeQuickCommandNow"
      @update:show="(value) => !value && closeQuickCommandNow()"
    >
      <NForm label-placement="top" size="small">
        <FormField label="标题">
          <NInput v-model:value="commandForm.title" placeholder="查看负载" />
        </FormField>
        <FormField label="命令">
          <NInput
            v-model:value="commandForm.command"
            type="textarea"
            :autosize="{ minRows: 3, maxRows: 8 }"
            placeholder="uptime"
          />
        </FormField>
        <div class="form-inline">
          <FormField label="分组" class="grow">
            <FolderSelect
              v-model="commandForm.groupId"
              :nodes="groupSelectNodes"
              placeholder="选择分组"
              search-placeholder="搜索分组…"
              empty-text="还没有分组"
            />
          </FormField>
          <FormField label="自动回车" class="enter-switch">
            <NSwitch v-model:value="commandForm.enter" />
          </FormField>
        </div>
      </NForm>
      <template #footer>
        <FormActions
          :loading="savingCommand"
          @cancel="closeQuickCommandNow()"
          @submit="saveCommand"
        />
      </template>
    </FormDialog>
  </section>
</template>

<style scoped>
.quick-bar {
  display: flex;
  flex-direction: column;
  min-height: 0;
  background:
    linear-gradient(180deg, color-mix(in oklab, var(--h-surface-2) 55%, transparent), transparent),
    var(--h-surface);
}

.quick-groups {
  display: flex;
  flex-shrink: 0;
  gap: 0.375rem;
  align-items: center;
  padding: 0.5rem 0.625rem 0.25rem;
  overflow-x: auto;
}

.quick-group {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  height: 1.875rem;
  color: var(--h-text-dim);
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
  box-shadow: 0 1px 0 color-mix(in oklab, var(--h-text) 3%, transparent);
  transition:
    color 0.12s ease,
    border-color 0.12s ease,
    background 0.12s ease;
}

.quick-group:hover {
  color: var(--h-text);
  border-color: var(--h-primary-border);
}

.quick-group.active {
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
  box-shadow: inset 0 0 0 1px color-mix(in oklab, var(--h-primary) 12%, transparent);
}

.quick-group.dragging {
  opacity: 0.5;
}

.group-title {
  max-width: 9rem;
  height: 100%;
  padding: 0 0.625rem;
  overflow: hidden;
  font-family: inherit;
  font-size: 0.6875rem;
  font-weight: 500;
  color: inherit;
  text-overflow: ellipsis;
  white-space: nowrap;
  cursor: pointer;
  background: transparent;
  border: 0;
}

.group-menu {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.375rem;
  height: 100%;
  color: inherit;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-left: 1px solid var(--h-border);
  border-radius: 0 0.5rem 0.5rem 0;
  opacity: 0.7;
}

.group-menu:hover {
  background: var(--h-hover);
  opacity: 1;
}

.quick-check {
  flex: none;
}

.quick-move-select {
  width: 10rem;
  max-width: 100%;
}

.quick-group {
  position: relative;
}

.quick-group.selected,
.quick-command.selected {
  border-color: var(--h-primary);
  box-shadow: 0 0 0 1px var(--h-primary-border);
}

.quick-group.drop-before::before,
.quick-group.drop-after::after {
  position: absolute;
  top: 0.125rem;
  bottom: 0.125rem;
  width: 2px;
  background: var(--h-primary);
  border-radius: 999rem;
  content: '';
}

.quick-group.drop-before::before {
  left: -0.25rem;
}

.quick-group.drop-after::after {
  right: -0.25rem;
}

.quick-command {
  position: relative;
}

.quick-command.drop-before::before,
.quick-command.drop-after::after {
  position: absolute;
  top: 0.125rem;
  bottom: 0.125rem;
  width: 2px;
  background: var(--h-primary);
  border-radius: 999rem;
  content: '';
}

.quick-command.drop-before::before {
  left: -0.25rem;
}

.quick-command.drop-after::after {
  right: -0.25rem;
}

.command-check {
  flex: none;
}

.group-add {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.875rem;
  height: 1.875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px dashed var(--h-border-strong);
  border-radius: 0.5rem;
}

.group-add:hover {
  color: var(--h-primary);
  border-color: var(--h-primary-border);
  background: var(--h-primary-soft);
}

.quick-commands {
  display: flex;
  flex-wrap: wrap;
  gap: 0.4375rem;
  align-content: flex-start;
  min-height: 3rem;
  padding: 0.5rem 0.625rem 0.625rem;
  margin-top: 0.25rem;
  overflow-y: auto;
  border-top: 1px solid var(--h-border);
}

.quick-command {
  display: flex;
  flex-shrink: 0;
  gap: 0.375rem;
  align-items: center;
  height: 2rem;
  max-width: 15rem;
  padding: 0 0.3rem 0 0.4rem;
  color: var(--h-text);
  cursor: pointer;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
  box-shadow: 0 1px 0 color-mix(in oklab, var(--h-text) 4%, transparent);
  transition:
    border-color 0.12s ease,
    background 0.12s ease;
}

.quick-command:hover {
  background: var(--h-hover);
  border-color: var(--h-primary-border);
}

.quick-command.dragging {
  opacity: 0.45;
}

.command-icon {
  flex-shrink: 0;
  box-sizing: content-box;
  width: 0.8125rem;
  height: 0.8125rem;
  padding: 0.1875rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-radius: 0.3125rem;
}

.command-title {
  flex: 1;
  min-width: 0;
  font-size: 0.6875rem;
  font-weight: 500;
}

.command-action {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.125rem;
  height: 1.125rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.25rem;
}

.command-action:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.command-action.remove:hover {
  color: var(--h-danger);
}

.command-add {
  display: flex;
  flex-shrink: 0;
  gap: 0.25rem;
  align-items: center;
  height: 2rem;
  padding: 0 0.625rem;
  font-family: inherit;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px dashed var(--h-border-strong);
  border-radius: 0.5rem;
}

.command-add:hover:not(:disabled) {
  color: var(--h-primary);
  border-color: var(--h-primary-border);
  background: var(--h-primary-soft);
}

.command-add:disabled {
  cursor: not-allowed;
  opacity: 0.45;
}

.empty-hint {
  align-self: center;
  width: 100%;
  margin: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  text-align: center;
}

.form-inline {
  display: flex;
  gap: 0.5rem;
  align-items: flex-end;
}

.form-inline .grow {
  flex: 1;
}

.enter-switch {
  flex-shrink: 0;
  min-width: 6rem;
}
</style>
