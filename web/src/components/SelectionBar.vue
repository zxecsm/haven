<script setup lang="ts">
import IconX from '~icons/lucide/x';
import { NButton } from 'naive-ui';
import { computed, onMounted, ref } from 'vue';
import SelectAllButton from '@/components/ui/SelectAllButton.vue';
import { useAuthStore } from '@/stores/auth';

const props = withDefaults(
  defineProps<{
    count: number;
    unit?: string;
    countText?: string;
    allSelected?: boolean;
    showSelectAll?: boolean;
    selectAllDisabled?: boolean;
    /** 按普通文档流渲染（弹窗、内嵌面板、组件预览用），默认悬浮在窗口底部 */
    inline?: boolean;
  }>(),
  {
    unit: '项',
    countText: '',
    allSelected: false,
    showSelectAll: true,
    selectAllDisabled: false,
    inline: false,
  },
);

defineEmits<{
  toggleAll: [];
  clear: [];
}>();

const auth = useAuthStore();
const displayText = computed(() => props.countText || `已选 ${props.count} ${props.unit}`);
const overLimit = computed(() => props.count > auth.bulkLimit);
const hintText = computed(() => (overLimit.value ? `单次最多操作 ${auth.bulkLimit} 项` : ''));

const anchorEl = ref<HTMLElement | null>(null);
const target = ref<HTMLElement | null>(null);

/**
 * 同一窗口内的批量操作栏统一挂到 .frame-body 底部的占位栏里，
 * 作为正常文档流的底部栏参与布局，内容区会自动让出高度，
 * 不会遮住列表最后一项；同时不受各页面滚动容器 / 侧栏宽度影响。
 */
function resolveLayer(): HTMLElement | null {
  const frame = anchorEl.value?.closest('.frame-body');
  if (!frame) return null;

  for (const child of Array.from(frame.children)) {
    if (child instanceof HTMLElement && child.classList.contains('selection-bar-layer'))
      return child;
  }

  const layer = document.createElement('div');
  layer.className = 'selection-bar-layer';
  frame.appendChild(layer);
  return layer;
}

onMounted(() => {
  if (props.inline) return;
  target.value = resolveLayer();
});
</script>

<template>
  <span v-if="!inline" ref="anchorEl" class="selection-anchor" aria-hidden="true" />
  <Teleport :to="target ?? 'body'" :disabled="inline || !target">
    <div class="selection-bar" :class="{ 'is-inline': inline }" role="region" aria-label="批量操作">
      <span class="selection-count" :class="{ 'is-over-limit': overLimit }" aria-live="polite">
        <span class="selection-count__text">{{ displayText }}</span>
        <span v-if="hintText" class="selection-count__hint">· {{ hintText }}</span>
      </span>

      <SelectAllButton
        v-if="showSelectAll"
        class="selection-all"
        :all-selected="allSelected"
        :disabled="selectAllDisabled"
        @toggle="$emit('toggleAll')"
      />

      <div class="selection-actions">
        <slot />
      </div>

      <NButton
        class="selection-clear h-icon-btn"
        quaternary
        size="small"
        title="取消选择"
        aria-label="取消选择"
        @click="$emit('clear')"
      >
        <template #icon><IconX /></template>
      </NButton>
    </div>
  </Teleport>
</template>

<style scoped>
.selection-anchor {
  display: none;
}

.selection-bar {
  display: flex;
  flex-wrap: wrap;
  gap: 0.375rem 0.5rem;
  align-items: center;
  justify-content: center;
  box-sizing: border-box;
  width: 100%;
  max-width: 100%;
  margin: 0;
  padding: 0.5rem 0.75rem calc(0.5rem + env(safe-area-inset-bottom, 0px));
  color: var(--h-text);
  background: var(--h-surface);
  border-top: 1px solid var(--h-border);
}

.selection-bar.is-inline {
  width: auto;
  max-width: 100%;
  margin: 0;
  padding-bottom: 0.5rem;
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.selection-count {
  display: inline-flex;
  flex: 0 0 auto;
  align-items: center;
  font-size: 0.6875rem;
  font-weight: 500;
  color: var(--h-text-dim);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.selection-count.is-over-limit {
  color: var(--h-danger);
}

.selection-count__hint {
  margin-left: 0.25rem;
}

.selection-all,
.selection-actions :deep(.n-button) {
  flex: 0 0 auto;
  box-sizing: border-box;
  height: 1.625rem;
  font-size: 0.6875rem;
}

.selection-all {
  width: 1.625rem !important;
  height: 1.625rem !important;
  color: var(--h-text-dim);
}

/* 操作按钮直接参与外层换行，只有整行真的放不下时才换行 */
.selection-actions {
  display: contents;
}

.selection-actions > :deep(*) {
  flex: 0 0 auto;
  box-sizing: border-box;
}

.selection-actions :deep(.h-select),
.selection-actions :deep(.folder-select) {
  max-width: min(13rem, 100%);
}

.selection-actions :deep(.n-button) {
  padding: 0 0.625rem;
  border-radius: 0.5rem;
}

.selection-clear {
  flex: 0 0 auto;
  width: 1.625rem !important;
  height: 1.625rem !important;
  color: var(--h-text-dim);
  border-radius: 0.375rem !important;
}

.selection-clear:hover {
  color: var(--h-danger);
  background: var(--h-danger-soft);
}

@media (hover: hover) {
  .selection-all:hover {
    background: var(--h-primary-soft);
  }
}

@media (pointer: coarse) {
  .selection-all,
  .selection-actions :deep(.n-button) {
    height: 2rem;
    font-size: 0.75rem;
  }

  .selection-all {
    width: 2rem !important;
    height: 2rem !important;
  }

  .selection-actions :deep(.n-button) {
    padding: 0 0.75rem;
  }

  .selection-clear {
    width: 2rem !important;
    height: 2rem !important;
  }
}
</style>
