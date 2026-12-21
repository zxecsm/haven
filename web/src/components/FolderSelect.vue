<script setup lang="ts">
import { useEventListener } from '@vueuse/core';
import { NInput, NPopover, NVirtualList } from 'naive-ui';
import { computed, nextTick, ref, watch } from 'vue';
import IconChevronDown from '~icons/lucide/chevron-down';

import HighlightText from '@/components/HighlightText.vue';
import { BASE_FONT_SIZE } from '@/utils/rem';
import { useSettingsStore } from '@/stores/settings';

/**
 * 分层文件夹/分组下拉框（自绘）。
 *
 * 之所以不用 NSelect 的虚拟滚动：当前桌面窗口 + rem 缩放布局下
 * NSelect 打开虚拟滚动会算不出菜单高度，表现为点开没有内容。
 * 这里用 NPopover 负责定位、NVirtualList 负责渲染，项目里的虚拟列表
 * 在侧栏等场景已经验证稳定。
 *
 * - 输入扁平节点，内部按 parentId 建树后 DFS 拍平，label 使用「A / B / C」路径
 * - 本地模式直接过滤 nodes；remote 模式把输入交给父级搜索
 * - 选项始终虚拟滚动，上千条也只渲染视口附近的行
 */
export interface FolderSelectNode {
  id: string;
  name: string;
  parentId?: string | null;
  sortOrder?: number;
}

const props = withDefaults(
  defineProps<{
    nodes: FolderSelectNode[];
    /** 传空字符串表示不显示根选项 */
    rootLabel?: string;
    rootValue?: string;
    /** 隐藏这些节点及其整棵子树（例如不能把分组移到自己或后代下） */
    excludeIds?: string[] | Set<string>;
    /** 由父级提供搜索结果时设为 true，输入会通过 search 事件抛出 */
    remote?: boolean;
    loading?: boolean;
    filterable?: boolean;
    /** 路径分隔符 */
    separator?: string;
    size?: 'tiny' | 'small' | 'medium';
    placeholder?: string;
    /** 搜索框占位文案（非远程模式） */
    searchPlaceholder?: string;
    /** 没有匹配项时的提示 */
    emptyText?: string;
    disabled?: boolean;
  }>(),
  {
    rootLabel: '',
    rootValue: '__root__',
    excludeIds: () => [],
    remote: false,
    loading: false,
    filterable: true,
    separator: ' / ',
    size: 'small',
    placeholder: '请选择',
    searchPlaceholder: '搜索分组…',
    emptyText: '没有匹配的分组',
    disabled: false,
  },
);

const model = defineModel<string>({ default: '' });

const emits = defineEmits<{
  search: [query: string];
}>();

const settings = useSettingsStore();

const open = ref(false);
const pattern = ref('');
const pendingIndex = ref(0);
const triggerRef = ref<HTMLButtonElement | null>(null);
const panelRef = ref<HTMLElement | null>(null);
const listRef = ref<InstanceType<typeof NVirtualList> | null>(null);
const searchRef = ref<{ focus: () => void } | null>(null);

const rowSize = computed(() =>
  Math.round((props.size === 'tiny' ? 1.75 : 2) * BASE_FONT_SIZE * settings.scale),
);
const maxPanelHeight = computed(() => Math.round(16 * BASE_FONT_SIZE * settings.scale));

const rows = computed(() => {
  const byId = new Map(props.nodes.map((node) => [node.id, node]));
  const excluded = new Set(props.excludeIds);
  const children = new Map<string, FolderSelectNode[]>();

  for (const node of props.nodes) {
    // 孤立节点（父级不在结果里）按根节点处理，避免整棵分支消失
    const key = node.parentId && byId.has(node.parentId) ? node.parentId : '';
    const list = children.get(key);
    if (list) list.push(node);
    else children.set(key, [node]);
  }

  for (const list of children.values()) {
    list.sort(
      (a, b) =>
        (a.sortOrder ?? 0) - (b.sortOrder ?? 0) ||
        a.name.localeCompare(b.name, 'zh-CN') ||
        a.id.localeCompare(b.id),
    );
  }

  const result: Array<{ key: string; label: string; value: string }> = [];
  if (props.rootLabel) {
    result.push({ key: `root:${props.rootValue}`, label: props.rootLabel, value: props.rootValue });
  }

  const visited = new Set<string>();
  const walk = (parentKey: string, prefix: string): void => {
    for (const node of children.get(parentKey) ?? []) {
      if (visited.has(node.id) || excluded.has(node.id)) continue;
      visited.add(node.id);
      const path = prefix ? `${prefix}${props.separator}${node.name}` : node.name;
      result.push({ key: `node:${node.id}`, label: path, value: node.id });
      walk(node.id, path);
    }
  };
  walk('', '');

  return result;
});

/** 本地按整条路径过滤；远程模式的结果由父级筛好（含祖先），这里不再过滤 */
const visibleRows = computed(() => {
  if (props.remote) return rows.value;
  const needle = pattern.value.trim().toLowerCase();
  if (!needle) return rows.value;
  return rows.value.filter((row) => row.label.toLowerCase().includes(needle));
});

const listHeight = computed(() => {
  const count = visibleRows.value.length;
  if (count === 0) return 0;
  return Math.min(Math.max(count, 1) * rowSize.value, maxPanelHeight.value);
});

/** 远程搜索替换选项后，保留当前已选项的 label，避免触发器显示原始 id */
const cachedSelection = ref<{ id: string; label: string } | null>(null);
const selectedLabel = computed(() => {
  const row = rows.value.find((item) => item.value === model.value);
  if (row) return row.label;
  if (model.value === props.rootValue) return props.rootLabel;
  return cachedSelection.value?.id === model.value ? cachedSelection.value.label : '';
});

const showPlaceholder = computed(() => !selectedLabel.value);

watch(
  [() => model.value, rows],
  () => {
    const row = rows.value.find((item) => item.value === model.value);
    if (row) cachedSelection.value = { id: row.value, label: row.label };
  },
  { immediate: true },
);

watch(
  () => visibleRows.value.length,
  (length) => {
    if (pendingIndex.value >= length) pendingIndex.value = Math.max(0, length - 1);
  },
);

watch(
  () => props.disabled,
  (disabled) => {
    if (disabled) closePanel();
  },
);

function openPanel(): void {
  if (props.disabled || open.value) return;
  open.value = true;
  pattern.value = '';
  if (props.remote) emits('search', '');
  pendingIndex.value = Math.max(
    0,
    visibleRows.value.findIndex((row) => row.value === model.value),
  );
  void nextTick(() => {
    if (props.filterable) searchRef.value?.focus();
    else panelRef.value?.focus();
    scrollToPending();
  });
}

function closePanel(refocus = false): void {
  if (!open.value) return;
  open.value = false;
  pattern.value = '';
  if (refocus) triggerRef.value?.focus();
}

function togglePanel(): void {
  if (open.value) closePanel();
  else openPanel();
}

function onPopoverShow(show: boolean): void {
  if (!show && open.value) closePanel();
}

function onPatternInput(value: string): void {
  pattern.value = value;
  pendingIndex.value = 0;
  if (!props.remote) return;
  emits('search', value);
}

function movePending(delta: number): void {
  const total = visibleRows.value.length;
  if (total === 0) return;
  pendingIndex.value = (pendingIndex.value + delta + total) % total;
  scrollToPending();
}

function scrollToPending(): void {
  if (visibleRows.value.length === 0) return;
  void nextTick(() => {
    listRef.value?.scrollTo({ index: pendingIndex.value, debounce: false });
  });
}

function chooseRow(row: { value: string; label: string }): void {
  model.value = row.value;
  cachedSelection.value = { id: row.value, label: row.label };
  closePanel(true);
}

function choosePending(): void {
  const row = visibleRows.value[pendingIndex.value];
  if (row) chooseRow(row);
}

function onKeydown(event: KeyboardEvent): void {
  if (event.key === 'Escape') {
    event.preventDefault();
    closePanel(true);
    return;
  }
  if (event.key === 'ArrowDown') {
    event.preventDefault();
    movePending(1);
    return;
  }
  if (event.key === 'ArrowUp') {
    event.preventDefault();
    movePending(-1);
    return;
  }
  if (event.key === 'Enter' && props.filterable) {
    event.preventDefault();
    choosePending();
  }
}

useEventListener(triggerRef, 'keydown', (event: KeyboardEvent) => {
  if (event.key === 'ArrowDown' || event.key === 'Enter' || event.key === ' ') {
    if (!open.value) {
      event.preventDefault();
      openPanel();
    }
  }
});

useEventListener(
  document,
  'pointerdown',
  (event: PointerEvent) => {
    if (!open.value) return;
    const target = event.target as Node | null;
    if (!target) return;
    if (triggerRef.value?.contains(target) || panelRef.value?.contains(target)) return;
    closePanel();
  },
  true,
);
</script>

<template>
  <div
    class="folder-select"
    :class="[`folder-select--${size}`, { 'is-open': open, 'is-disabled': disabled }]"
  >
    <NPopover
      :show="open"
      trigger="manual"
      placement="bottom-start"
      width="trigger"
      :show-arrow="false"
      :scrollable="false"
      raw
      @update:show="onPopoverShow"
    >
      <template #trigger>
        <button
          ref="triggerRef"
          type="button"
          class="fs-trigger"
          :disabled="disabled"
          aria-haspopup="listbox"
          :aria-expanded="open"
          @click="togglePanel"
        >
          <span class="fs-value" :class="{ 'is-placeholder': showPlaceholder }">
            {{ showPlaceholder ? placeholder : selectedLabel }}
          </span>
          <IconChevronDown class="fs-arrow" />
        </button>
      </template>

      <div ref="panelRef" class="fs-panel" tabindex="-1" @keydown="onKeydown">
        <div v-if="filterable" class="fs-search">
          <NInput
            ref="searchRef"
            :value="pattern"
            :size="size === 'tiny' ? 'tiny' : 'small'"
            :placeholder="remote ? '输入名称搜索…' : searchPlaceholder"
            clearable
            @update:value="onPatternInput"
          />
        </div>

        <div v-if="loading" class="fs-status">加载中…</div>

        <NVirtualList
          v-if="visibleRows.length > 0"
          ref="listRef"
          class="fs-list"
          :style="{ height: `${listHeight}px` }"
          :items="visibleRows"
          :item-size="rowSize"
          key-field="key"
          ignore-item-resize
        >
          <template #default="{ item: row, index }">
            <button
              type="button"
              class="fs-option"
              :class="{ 'is-pending': index === pendingIndex, 'is-selected': row.value === model }"
              :style="{ height: `${rowSize}px` }"
              :title="row.label"
              role="option"
              :aria-selected="row.value === model"
              @click="chooseRow(row)"
            >
              <span class="fs-option-label"
                ><HighlightText :text="row.label" :query="pattern"
              /></span>
              <span v-if="row.value === model" class="fs-check">✓</span>
            </button>
          </template>
        </NVirtualList>

        <div v-else-if="!loading" class="fs-status">
          {{ remote && !pattern.trim() ? '输入名称搜索分组…' : emptyText }}
        </div>
      </div>
    </NPopover>
  </div>
</template>

<style scoped>
.folder-select {
  position: relative;
  display: block;
  width: 100%;
  min-width: min(8rem, 100%);
  max-width: 100%;
}

.fs-trigger {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  box-sizing: border-box;
  width: 100%;
  height: 2rem;
  padding: 0 0.625rem;
  font-family: inherit;
  font-size: 0.75rem;
  color: var(--h-text);
  text-align: left;
  cursor: pointer;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
  outline: none;
  transition:
    border-color 0.15s ease,
    box-shadow 0.15s ease;
}

.fs-trigger:hover:not(:disabled) {
  border-color: var(--h-primary-border);
}

.fs-trigger:focus-visible,
.folder-select.is-open .fs-trigger {
  border-color: var(--h-primary);
  box-shadow: 0 0 0 2px var(--h-primary-soft);
}

.folder-select--tiny .fs-trigger {
  height: 1.75rem;
  padding: 0 0.5rem;
  font-size: 0.6875rem;
  border-radius: 0.375rem;
}

.folder-select--medium .fs-trigger {
  height: 2.125rem;
  font-size: 0.8125rem;
}

.fs-trigger:disabled {
  cursor: not-allowed;
  opacity: 0.55;
}

.fs-value {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.fs-value.is-placeholder {
  color: var(--h-text-dim);
}

.fs-arrow {
  flex: none;
  width: 0.875rem;
  height: 0.875rem;
  opacity: 0.7;
  transition: transform 0.15s ease;
}

.folder-select.is-open .fs-arrow {
  transform: rotate(180deg);
}

.fs-panel {
  display: flex;
  flex-direction: column;
  max-width: 100%;
  overflow: hidden;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
  box-shadow: 0 0.5rem 1.5rem rgb(0 0 0 / 18%);
  outline: none;
}

.fs-search {
  padding: 0.375rem;
  border-bottom: 1px solid var(--h-border);
}

.fs-list {
  flex: none;
}

.fs-option {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  box-sizing: border-box;
  width: 100%;
  padding: 0 0.625rem;
  overflow: hidden;
  font-family: inherit;
  font-size: 0.75rem;
  color: var(--h-text);
  text-align: left;
  cursor: pointer;
  background: transparent;
  border: 0;
}

.fs-option.is-pending,
.fs-option:hover {
  background: var(--h-hover);
}

.fs-option.is-selected {
  color: var(--h-primary);
}

.fs-option-label {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.fs-check {
  flex: none;
  font-size: 0.75rem;
}

.fs-status {
  padding: 0.75rem 0.625rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  text-align: center;
}
</style>
