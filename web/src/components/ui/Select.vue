<script setup lang="ts">
import { useEventListener, useWindowSize } from '@vueuse/core';
import { NPopover, NVirtualList } from 'naive-ui';
import { computed, nextTick, ref, watch } from 'vue';
import IconCheck from '~icons/lucide/check';
import IconChevronDown from '~icons/lucide/chevron-down';
import IconX from '~icons/lucide/x';

import BackToTop from '@/components/BackToTop.vue';
import HighlightText from '@/components/HighlightText.vue';
import SearchInput from '@/components/SearchInput.vue';
import {
  BACK_TO_TOP_DEFAULT_THRESHOLD,
  useBackToTopClearance,
} from '@/composables/useBackToTopClearance';
import { useVirtualScrollContainer } from '@/composables/useVirtualScrollContainer';
import { useSettingsStore } from '@/stores/settings';
import { BASE_FONT_SIZE } from '@/utils/rem';

/**
 * 统一的下拉选择组件：自定义外观 + 本地搜索 + 键盘操作 + 虚拟滚动。
 * 弹层继续由 NPopover 负责定位和 Teleport，复用桌面任务栏的层级与测量规则，
 * 虚拟列表、搜索框和关键词高亮则和 FolderSelect 共用同一套基础组件。
 */
export interface SelectOption {
  label: string;
  value: string | number;
  disabled?: boolean;
}

const props = withDefaults(
  defineProps<{
    options: SelectOption[];
    size?: 'tiny' | 'small' | 'medium';
    placeholder?: string;
    clearable?: boolean;
    disabled?: boolean;
    loading?: boolean;
    /** true 始终显示搜索框，auto 在选项较多时显示，false 不显示 */
    searchable?: boolean | 'auto';
    /** 'instant' 输入即过滤；'submit' 点搜索按钮 / 回车后才应用关键词 */
    searchMode?: 'instant' | 'submit';
    /** 选项较多时显示搜索框的阈值（searchable="auto" 时生效） */
    searchThreshold?: number;
    searchPlaceholder?: string;
    emptyText?: string;
    remote?: boolean;
    /** 选项内容较长时，弹层至少达到的宽度（单位 rem） */
    minPanelWidth?: number;
    maxPanelWidth?: number;
    /** 透传给下拉面板的额外 class，兼容旧样式里的定制入口 */
    panelClass?: string;
  }>(),
  {
    size: 'small',
    placeholder: '请选择',
    clearable: false,
    disabled: false,
    loading: false,
    searchable: 'auto',
    searchMode: 'instant',
    searchThreshold: 5,
    searchPlaceholder: '搜索选项…',
    emptyText: '没有匹配的选项',
    remote: false,
    minPanelWidth: 0,
    maxPanelWidth: 24,
    panelClass: '',
  },
);

const model = defineModel<string | number | null>('value', { default: null });

const emits = defineEmits<{
  search: [query: string];
  clear: [];
}>();

interface SelectRow {
  key: string;
  label: string;
  value: string | number;
  disabled: boolean;
}

const settings = useSettingsStore();
const { width: viewportWidth, height: viewportHeight } = useWindowSize();

const open = ref(false);
const searchDraft = ref('');
const appliedPattern = ref('');
const pendingIndex = ref(0);
const triggerRef = ref<HTMLElement | null>(null);
const triggerWidth = ref(0);
const panelRef = ref<HTMLElement | null>(null);
const listRef = ref<InstanceType<typeof NVirtualList> | null>(null);
const listContainer = useVirtualScrollContainer(listRef);
const backToTopClearance = useBackToTopClearance(0.375);
const searchRef = ref<{ focus: () => void } | null>(null);
const cachedSelection = ref<{ value: string | number; label: string } | null>(null);

const rootFontSize = computed(() => BASE_FONT_SIZE * settings.scale);
const labelFontSize = computed(
  () =>
    (props.size === 'tiny' ? 0.6875 : props.size === 'medium' ? 0.8125 : 0.75) * rootFontSize.value,
);
const rowSize = computed(() => Math.round((props.size === 'tiny' ? 1.75 : 2) * rootFontSize.value));
const showSearch = computed(
  () =>
    props.searchable === true ||
    (props.searchable === 'auto' && props.options.length > props.searchThreshold),
);
/** 输入即过滤时实时生效，提交模式则在应用搜索后生效 */
const appliedQuery = computed(() =>
  (props.searchMode === 'instant' ? searchDraft.value : appliedPattern.value).trim(),
);

const rows = computed<SelectRow[]>(() =>
  props.options.map((option, index) => ({
    key: `${index}:${typeof option.value}:${String(option.value)}`,
    label: option.label,
    value: option.value,
    disabled: Boolean(option.disabled),
  })),
);

const visibleRows = computed(() => {
  if (props.remote) return rows.value;
  const needle = appliedQuery.value.toLocaleLowerCase();
  if (!needle) return rows.value;
  return rows.value.filter((row) => row.label.toLocaleLowerCase().includes(needle));
});

const maxListHeight = computed(() => {
  const preferred = Math.round(16 * rootFontSize.value);
  const viewport =
    viewportHeight.value || (typeof window !== 'undefined' ? window.innerHeight : 800);
  const available = Math.round(viewport / 2 - 4.5 * rootFontSize.value);
  return Math.max(rowSize.value * 3, Math.min(preferred, available));
});

const maxPanelWidth = computed(() => {
  const viewport =
    viewportWidth.value || (typeof window !== 'undefined' ? window.innerWidth : 1024);
  const margin = Math.round(0.75 * rootFontSize.value);
  const available = Math.max(
    Math.round(8 * rootFontSize.value),
    viewport - margin * 2,
  );
  const preferred = Math.max(
    Math.round(props.maxPanelWidth * rootFontSize.value),
    Math.ceil(triggerWidth.value),
  );
  return Math.min(available, preferred);
});

function visualUnits(text: string): number {
  let units = 0;
  for (const char of text) {
    units += (char.codePointAt(0) ?? 0) >= 0x2e80 ? 1 : 0.58;
  }
  return units;
}

/** 弹层至少和触发器等宽，选项较长时适当加宽，但不超过视口和最大宽度 */
const panelWidth = computed(() => {
  const minimum = Math.min(
    Math.round(props.minPanelWidth * rootFontSize.value),
    maxPanelWidth.value,
  );
  let width = Math.max(triggerWidth.value, minimum);
  const extra = Math.round(3 * rootFontSize.value);
  for (const row of rows.value) {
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

/** 最大滚动距离不超过阈值时按钮永远不会出现，不必预留底部空白 */
const listPaddingBottom = computed(() => {
  const contentHeight = Math.max(visibleRows.value.length, 1) * rowSize.value;
  const maxScroll = contentHeight + backToTopClearance.value - listHeight.value;
  return maxScroll > BACK_TO_TOP_DEFAULT_THRESHOLD ? backToTopClearance.value : 0;
});

const selectedLabel = computed(() => {
  const row = rows.value.find((item) => item.value === model.value);
  if (row) return row.label;
  return cachedSelection.value?.value === model.value ? cachedSelection.value.label : '';
});
const showPlaceholder = computed(() => !selectedLabel.value);
const showClear = computed(
  () => props.clearable && !props.disabled && !showPlaceholder.value,
);

watch(
  [() => model.value, rows],
  () => {
    const row = rows.value.find((item) => item.value === model.value);
    if (row) cachedSelection.value = { value: row.value, label: row.label };
  },
  { immediate: true },
);

watch(
  () => props.disabled,
  (disabled) => {
    if (disabled) closePanel();
  },
);

watch(appliedQuery, () => {
  if (!open.value || props.searchMode !== 'instant') return;
  resetPending();
});

watch(visibleRows, (list) => {
  if (!open.value) return;
  if (list.length === 0) {
    pendingIndex.value = 0;
    return;
  }
  const current = list[pendingIndex.value];
  if (!current || current.disabled) {
    const selected = list.findIndex((row) => row.value === model.value && !row.disabled);
    const fallback = list.findIndex((row) => !row.disabled);
    pendingIndex.value = selected >= 0 ? selected : Math.max(0, fallback);
    scrollToPending();
  }
});

function measureTrigger(): void {
  triggerWidth.value = triggerRef.value?.getBoundingClientRect().width ?? 0;
}

function firstEnabledIndex(list: SelectRow[], preferSelected: boolean): number {
  if (preferSelected) {
    const selected = list.findIndex((row) => row.value === model.value && !row.disabled);
    if (selected >= 0) return selected;
  }
  const fallback = list.findIndex((row) => !row.disabled);
  return Math.max(0, fallback);
}

function resetPending(preferSelected = true): void {
  const list = visibleRows.value;
  pendingIndex.value = list.length ? firstEnabledIndex(list, preferSelected) : 0;
  scrollToPending();
}

function scrollToPending(): void {
  if (visibleRows.value.length === 0) return;
  void nextTick(() => {
    listRef.value?.scrollTo({ index: pendingIndex.value, debounce: false });
  });
}

function openPanel(): void {
  if (props.disabled || open.value) return;
  measureTrigger();
  open.value = true;
  searchDraft.value = '';
  appliedPattern.value = '';
  if (props.remote) emits('search', '');
  resetPending();
  void nextTick(() => {
    if (showSearch.value) searchRef.value?.focus();
    else panelRef.value?.focus();
    scrollToPending();
  });
}

function closePanel(refocus = false): void {
  if (!open.value) return;
  open.value = false;
  searchDraft.value = '';
  appliedPattern.value = '';
  if (refocus) triggerRef.value?.focus();
}

function togglePanel(): void {
  if (props.disabled) return;
  if (open.value) closePanel(true);
  else openPanel();
}

function onPopoverShow(show: boolean): void {
  if (!show && open.value) closePanel();
}

function applySearch(): void {
  appliedPattern.value = searchDraft.value.trim();
  if (props.remote) emits('search', appliedPattern.value);
  if (props.searchMode === 'submit') resetPending();
}

function onSearchKeydown(event: KeyboardEvent): void {
  if (event.key !== 'Enter' || event.isComposing) return;
  if (props.searchMode === 'instant') {
    if (visibleRows.value.length > 0) {
      event.preventDefault();
      choosePending();
    }
    return;
  }
  const query = searchDraft.value.trim();
  // 关键词没变时再按回车，直接确认当前高亮项（与 FolderSelect 一致）
  if (query && query === appliedPattern.value && visibleRows.value.length > 0) {
    event.preventDefault();
    choosePending();
  }
}

function movePending(delta: number): void {
  const list = visibleRows.value;
  if (list.length === 0) return;
  let next = pendingIndex.value;
  for (let step = 0; step < list.length; step += 1) {
    next = (next + delta + list.length) % list.length;
    if (!list[next]?.disabled) {
      pendingIndex.value = next;
      break;
    }
  }
  scrollToPending();
}

function jumpPending(toEnd: boolean): void {
  const list = visibleRows.value;
  if (list.length === 0) return;
  if (toEnd) {
    for (let index = list.length - 1; index >= 0; index -= 1) {
      if (!list[index]?.disabled) {
        pendingIndex.value = index;
        break;
      }
    }
  } else {
    pendingIndex.value = firstEnabledIndex(list, false);
  }
  scrollToPending();
}

function chooseRow(row: SelectRow): void {
  if (row.disabled) return;
  model.value = row.value;
  cachedSelection.value = { value: row.value, label: row.label };
  closePanel(true);
}

function choosePending(): void {
  const row = visibleRows.value[pendingIndex.value];
  if (row) chooseRow(row);
}

function clearSelection(): void {
  if (props.disabled) return;
  model.value = null;
  cachedSelection.value = null;
  if (open.value) closePanel(true);
  emits('clear');
}

function onKeydown(event: KeyboardEvent): void {
  if (event.defaultPrevented) return;
  if (event.key === 'Escape') {
    event.preventDefault();
    event.stopPropagation();
    closePanel(true);
    return;
  }
  if (event.key === 'ArrowDown') {
    event.preventDefault();
    event.stopPropagation();
    movePending(1);
    return;
  }
  if (event.key === 'ArrowUp') {
    event.preventDefault();
    event.stopPropagation();
    movePending(-1);
    return;
  }
  if (event.key === 'Home') {
    event.preventDefault();
    jumpPending(false);
    return;
  }
  if (event.key === 'End') {
    event.preventDefault();
    jumpPending(true);
    return;
  }
  if (event.key === 'Enter') {
    // 提交模式下输入框里的第一次回车由 SearchInput 应用搜索，不在这里直接选中
    const target = event.target;
    if (
      props.searchMode === 'submit' &&
      target instanceof HTMLInputElement &&
      panelRef.value?.contains(target)
    ) {
      return;
    }
    event.preventDefault();
    choosePending();
  }
}

function onTriggerClick(): void {
  if (props.disabled) return;
  togglePanel();
}

function onTriggerKeydown(event: KeyboardEvent): void {
  if (props.disabled) return;
  if (open.value) {
    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      closePanel(true);
    }
    return;
  }
  if (event.key === 'ArrowDown' || event.key === 'ArrowUp' || event.key === 'Enter' || event.key === ' ') {
    event.preventDefault();
    openPanel();
  }
}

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
    class="h-select"
    :class="[`h-select--${size}`, { 'is-open': open, 'is-disabled': disabled }]"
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
        <div
          ref="triggerRef"
          class="h-select-trigger"
          :class="{ 'is-open': open, 'is-disabled': disabled }"
          role="combobox"
          aria-haspopup="listbox"
          :aria-expanded="open"
          :aria-disabled="disabled"
          :tabindex="disabled ? -1 : 0"
          :title="showPlaceholder ? placeholder : selectedLabel"
          @click="onTriggerClick"
          @keydown="onTriggerKeydown"
        >
          <span class="h-select-value" :class="{ 'is-placeholder': showPlaceholder }">
            {{ showPlaceholder ? placeholder : selectedLabel }}
          </span>
          <button
            v-if="showClear"
            type="button"
            class="h-select-clear"
            title="清除"
            aria-label="清除"
            tabindex="-1"
            @mousedown.prevent
            @click.stop="clearSelection"
          >
            <IconX />
          </button>
          <IconChevronDown class="h-select-arrow" />
        </div>
      </template>

      <div
        ref="panelRef"
        class="h-select-panel"
        :class="[`h-select-panel--${size}`, panelClass]"
        tabindex="-1"
        @keydown="onKeydown"
      >
        <div v-if="showSearch" class="h-select-search">
          <SearchInput
            ref="searchRef"
            v-model="searchDraft"
            :size="size === 'tiny' ? 'tiny' : 'small'"
            :show-button="searchMode === 'submit'"
            :submit-on-enter="searchMode === 'submit'"
            :placeholder="searchPlaceholder"
            @search="applySearch"
            @keydown="onSearchKeydown"
          />
        </div>

        <div v-if="loading" class="h-select-status">加载中…</div>

        <NVirtualList
          v-if="visibleRows.length > 0"
          ref="listRef"
          class="h-select-list"
          :style="{ height: `${listHeight}px` }"
          :items="visibleRows"
          :item-size="rowSize"
          key-field="key"
          ignore-item-resize
          :padding-bottom="listPaddingBottom"
        >
          <template #default="{ item: row, index }">
            <button
              type="button"
              class="h-select-option"
              :class="{
                'is-pending': index === pendingIndex,
                'is-selected': row.value === model,
              }"
              :style="{ height: `${rowSize}px` }"
              :title="row.label"
              :disabled="row.disabled"
              role="option"
              tabindex="-1"
              :aria-selected="row.value === model"
              @click="chooseRow(row)"
            >
              <span class="h-select-option-label">
                <HighlightText :text="row.label" :query="appliedQuery" />
              </span>
              <IconCheck v-if="row.value === model" class="h-select-check" />
            </button>
          </template>
        </NVirtualList>

        <div v-else-if="!loading" class="h-select-status">{{ emptyText }}</div>

        <BackToTop :container="listContainer" offset-right="0.375rem" offset-bottom="0.375rem" />
      </div>
    </NPopover>
  </div>
</template>

<style scoped>
:where(.h-select) {
  position: relative;
  display: block;
  width: 100%;
  min-width: 0;
  max-width: 100%;
  font-size: 0.75rem;
}

.h-select--tiny {
  font-size: 0.6875rem;
}

.h-select--medium {
  font-size: 0.8125rem;
}

.h-select-trigger {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  box-sizing: border-box;
  width: 100%;
  height: 2rem;
  padding: 0 0.5rem 0 0.625rem;
  font-family: inherit;
  font-size: inherit;
  color: var(--h-text);
  text-align: left;
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
  outline: none;
  user-select: none;
  transition:
    border-color 0.15s ease,
    box-shadow 0.15s ease,
    background-color 0.15s ease;
}

.h-select-trigger:hover:not(.is-disabled) {
  border-color: var(--h-primary-border);
}

.h-select-trigger:focus-visible,
.h-select-trigger.is-open {
  border-color: var(--h-primary);
  box-shadow: 0 0 0 2px var(--h-primary-soft);
}

.h-select-trigger.is-disabled {
  cursor: not-allowed;
  opacity: 0.55;
}

.h-select--tiny .h-select-trigger {
  height: 1.75rem;
  padding: 0 0.375rem 0 0.5rem;
  border-radius: 0.375rem;
}

.h-select--medium .h-select-trigger {
  height: 2.125rem;
  padding: 0 0.625rem 0 0.75rem;
}

.h-select-value {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.h-select-value.is-placeholder {
  color: var(--h-text-dim);
}

.h-select-arrow {
  flex: none;
  width: 0.875rem;
  height: 0.875rem;
  opacity: 0.7;
  transition: transform 0.15s ease;
}

.h-select.is-open .h-select-arrow {
  transform: rotate(180deg);
}

.h-select-clear {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 1.125rem;
  height: 1.125rem;
  padding: 0;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.25rem;
  opacity: 0.7;
  transition:
    color 0.15s ease,
    background-color 0.15s ease,
    opacity 0.15s ease;
}

.h-select-clear:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
  opacity: 1;
}

.h-select-clear svg {
  width: 0.75rem;
  height: 0.75rem;
}

.h-select-panel {
  position: relative;
  display: flex;
  flex-direction: column;
  box-sizing: border-box;
  width: 100%;
  max-width: 100%;
  overflow: hidden;
  font-size: 0.75rem;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.625rem;
  outline: none;
  box-shadow:
    0 0.75rem 2rem rgb(0 0 0 / 20%),
    0 0 0 1px color-mix(in oklab, var(--h-primary) 6%, transparent);
  animation: h-select-panel-in 0.14s ease-out;
}

.h-select-panel--tiny {
  font-size: 0.6875rem;
}

.h-select-panel--medium {
  font-size: 0.8125rem;
}

@keyframes h-select-panel-in {
  from {
    opacity: 0;
    transform: translateY(-0.25rem) scale(0.985);
  }

  to {
    opacity: 1;
    transform: none;
  }
}

.h-select-search {
  flex: none;
  padding: 0.375rem;
  border-bottom: 1px solid var(--h-border);
}

.h-select-list {
  flex: none;
  width: 100%;
}

/* 选项不足以滚动时不预留滚动条槽位，避免面板右侧多出一条空白 */
.h-select-panel :deep(.v-vl) {
  scrollbar-gutter: auto;
}

.h-select-panel .h-select-list::-webkit-scrollbar {
  width: 0.5rem !important;
  height: 0 !important;
}

.h-select-panel .h-select-list::-webkit-scrollbar-track {
  margin: 0.25rem 0;
}

.h-select-panel .h-select-list::-webkit-scrollbar-thumb {
  border: 0.125rem solid transparent;
  background-clip: content-box;
  border-radius: 999rem;
}

.h-select-option {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  box-sizing: border-box;
  width: 100%;
  padding: 0 0.625rem;
  overflow: hidden;
  font-family: inherit;
  font-size: inherit;
  color: var(--h-text);
  text-align: left;
  cursor: pointer;
  background: transparent;
  border: 0;
  transition:
    background-color 0.12s ease,
    color 0.12s ease;
}

.h-select-option.is-pending,
.h-select-option:hover:not(:disabled) {
  background: var(--h-hover);
}

.h-select-option.is-selected {
  font-weight: 500;
  color: var(--h-primary);
  background: var(--h-primary-soft);
}

.h-select-option.is-selected.is-pending,
.h-select-option.is-selected:hover:not(:disabled) {
  background: var(--h-primary-soft-hover);
}

.h-select-option:disabled {
  cursor: not-allowed;
  opacity: 0.45;
}

.h-select-option-label {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.h-select-check {
  flex: none;
  width: 0.875rem;
  height: 0.875rem;
}

.h-select--tiny .h-select-arrow {
  width: 0.75rem;
  height: 0.75rem;
}

.h-select-panel--tiny .h-select-check {
  width: 0.75rem;
  height: 0.75rem;
}

.h-select-status {
  padding: 0.75rem 0.625rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  text-align: center;
}

@media (prefers-reduced-motion: reduce) {
  .h-select-panel {
    animation: none;
  }

  .h-select-arrow,
  .h-select-trigger,
  .h-select-clear,
  .h-select-option {
    transition: none;
  }
}
</style>
