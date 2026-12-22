<script setup lang="ts">
import { useEventListener, useWindowSize } from '@vueuse/core';
import { NPopover, NVirtualList } from 'naive-ui';
import { computed, nextTick, ref, watch } from 'vue';
import IconChevronDown from '~icons/lucide/chevron-down';

import HighlightText from '@/components/HighlightText.vue';
import SearchInput from '@/components/SearchInput.vue';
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
 * - 搜索框使用项目统一 SearchInput，点击搜索按钮或回车后才应用关键词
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
const { width: viewportWidth, height: viewportHeight } = useWindowSize();

const open = ref(false);
const searchDraft = ref('');
const pattern = ref('');
const pendingIndex = ref(0);
const triggerRef = ref<HTMLButtonElement | null>(null);
const triggerWidth = ref(0);
const panelRef = ref<HTMLElement | null>(null);
const listRef = ref<InstanceType<typeof NVirtualList> | null>(null);
const searchRef = ref<{ focus: () => void } | null>(null);

const rootFontSize = computed(() => BASE_FONT_SIZE * settings.scale);
const rowSize = computed(() => Math.round((props.size === 'tiny' ? 1.75 : 2) * rootFontSize.value));
const maxListHeight = computed(() => {
  const preferred = Math.round(16 * rootFontSize.value);
  const viewport =
    viewportHeight.value || (typeof window !== 'undefined' ? window.innerHeight : 800);
  const available = Math.round(viewport / 2 - 4.5 * rootFontSize.value);
  return Math.max(rowSize.value * 3, Math.min(preferred, available));
});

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

const maxPanelWidth = computed(() => {
  const viewport =
    viewportWidth.value || (typeof window !== 'undefined' ? window.innerWidth : 1024);
  const margin = Math.round(0.75 * rootFontSize.value);
  return Math.max(
    Math.round(8 * rootFontSize.value),
    Math.min(Math.round(24 * rootFontSize.value), viewport - margin * 2),
  );
});
const minPanelWidth = computed(() =>
  Math.min(Math.round(15 * rootFontSize.value), maxPanelWidth.value),
);
const labelFontSize = computed(
  () =>
    (props.size === 'tiny' ? 0.6875 : props.size === 'medium' ? 0.8125 : 0.75) * rootFontSize.value,
);

function visualUnits(text: string): number {
  let units = 0;
  for (const char of text) {
    units += (char.codePointAt(0) ?? 0) >= 0x2e80 ? 1 : 0.58;
  }
  return units;
}

/** 弹层宽度不再绑定触发器：至少能放下完整选项，必要时加宽，同时限制在视口内 */
const panelWidth = computed(() => {
  let width = Math.max(triggerWidth.value, minPanelWidth.value);
  const extra = Math.round(3.25 * rootFontSize.value);
  for (const row of visibleRows.value) {
    width = Math.max(width, Math.ceil(visualUnits(row.label) * labelFontSize.value + extra));
    if (width >= maxPanelWidth.value) return maxPanelWidth.value;
  }
  return Math.min(Math.round(width), maxPanelWidth.value);
});

const listHeight = computed(() => {
  const count = visibleRows.value.length;
  if (count === 0) return 0;
  return Math.min(Math.max(count, 1) * rowSize.value, maxListHeight.value);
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

function measureTrigger(): void {
  triggerWidth.value = triggerRef.value?.getBoundingClientRect().width ?? 0;
}

function openPanel(): void {
  if (props.disabled || open.value) return;
  measureTrigger();
  open.value = true;
  searchDraft.value = '';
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
  searchDraft.value = '';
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

function applySearch(): void {
  pattern.value = searchDraft.value.trim();
  pendingIndex.value = Math.max(
    0,
    visibleRows.value.findIndex((row) => row.value === model.value),
  );
  if (props.remote) emits('search', pattern.value);
  scrollToPending();
}

function onSearchKeydown(event: KeyboardEvent): void {
  if (event.key !== 'Enter' || event.isComposing) return;
  // 关键词没变时再按回车，直接确认当前高亮项
  if (pattern.value && searchDraft.value.trim() === pattern.value && visibleRows.value.length) {
    event.preventDefault();
    choosePending();
  }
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
  if (event.defaultPrevented) return;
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
  if (event.key === 'Enter' && !props.filterable) {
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
      :width="panelWidth"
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
          :title="showPlaceholder ? placeholder : selectedLabel"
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
          <SearchInput
            ref="searchRef"
            v-model="searchDraft"
            :size="size === 'tiny' ? 'tiny' : 'small'"
            :placeholder="remote ? '输入名称搜索…' : searchPlaceholder"
            @search="applySearch"
            @keydown="onSearchKeydown"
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
          {{ remote && !pattern.trim() ? '输入名称并搜索分组…' : emptyText }}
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
  box-sizing: border-box;
  width: 100%;
  max-width: 100%;
  overflow: hidden;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
  box-shadow: 0 0.5rem 1.5rem rgb(0 0 0 / 18%);
  outline: none;
}

.fs-search {
  flex: none;
  padding: 0.375rem;
  border-bottom: 1px solid var(--h-border);
}

.fs-list {
  flex: none;
  width: 100%;
}

.fs-panel .fs-list::-webkit-scrollbar {
  width: 0.5rem !important;
  height: 0 !important;
}

.fs-panel .fs-list::-webkit-scrollbar-track {
  margin: 0.25rem 0;
}

.fs-panel .fs-list::-webkit-scrollbar-thumb {
  border: 0.125rem solid transparent;
  background-clip: content-box;
  border-radius: 999rem;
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
