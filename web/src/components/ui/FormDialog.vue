<script setup lang="ts">
import { NModal } from 'naive-ui';
import { computed, ref, watch } from 'vue';

const props = withDefaults(
  defineProps<{
    show: boolean;
    title: string;
    width?: 'sm' | 'md' | 'lg';
    maskClosable?: boolean;
    closeOnEsc?: boolean;
  }>(),
  {
    width: 'md',
    maskClosable: false,
    closeOnEsc: false,
  },
);

const emit = defineEmits<{
  'update:show': [value: boolean];
  'mask-click': [];
  esc: [];
}>();

const widthMap = {
  sm: 'var(--h-dialog-sm)',
  md: 'var(--h-dialog-md)',
  lg: 'var(--h-dialog-lg)',
} as const;

const dialogStyle = computed(() => ({
  width: `min(94vw, ${widthMap[props.width]})`,
}));

const bodyRef = ref<HTMLElement | null>(null);

/** 不属于遮罩的浮层：下拉菜单、日期面板、其它弹窗等 */
const FLOATING_LAYER_SELECTOR = [
  '.n-popover',
  '.n-dropdown',
  '.n-base-select-menu',
  '.n-date-panel',
  '.n-time-picker-panel',
  '.n-color-picker-panel',
  '.n-modal',
  '.n-dialog',
  '.n-drawer',
].join(', ');

/** 同一次触摸会由 touchend 和随后补发的 mouseup 各触发一次遮罩点击 */
const MASK_DUPLICATE_WINDOW_MS = 700;
let lastMaskEvent = { type: '', at: 0 };

watch(
  () => props.show,
  (value) => {
    if (value) lastMaskEvent = { type: '', at: 0 };
  },
);

/**
 * 屏蔽同一次触摸产生的第二次遮罩点击。
 *
 * naive-ui 的 NModal 用 clickoutside 判断遮罩点击，而 clickoutside 同时监听
 * touch 和 mouse 两套事件；移动端一次点按会先触发 touchend、再补发 mouseup，
 * 于是业务会收到两次 mask-click。这里只在「touch 后紧跟 mouse」时丢弃后者，
 * 连续两次真实点按是 touch → (重复 mouse) → touch，不会误伤。
 */
function isDuplicateMaskEvent(event: MouseEvent): boolean {
  const fromTouch = event.type.startsWith('touch');
  const fromMouse = event.type.startsWith('mouse') || event.type === 'click';
  const now = performance.now();
  if (
    fromMouse &&
    lastMaskEvent.type.startsWith('touch') &&
    now - lastMaskEvent.at < MASK_DUPLICATE_WINDOW_MS
  ) {
    return true;
  }
  lastMaskEvent = { type: event.type, at: now };
  return false;
}

/**
 * Naive UI 的 NModal 只要点击卡片以外的区域就会触发 mask-click，
 * 包括 Teleport 到浮层里的下拉菜单、日期面板和其它弹窗。
 * 这里只把真正落在当前弹窗遮罩上的点击转发给业务，避免选下拉选项时误关表单。
 */
function handleMaskClick(event: MouseEvent): void {
  const target = event.target;
  if (!(target instanceof Element)) return;
  if (target.closest(FLOATING_LAYER_SELECTOR)) return;
  const container = bodyRef.value?.closest('.n-modal-container');
  if (!container || !container.contains(target)) return;
  if (isDuplicateMaskEvent(event)) return;
  emit('mask-click');
}
</script>

<template>
  <NModal
    :show="show"
    preset="card"
    :title="title"
    :bordered="false"
    :closable="!$slots.footer"
    class="form-dialog"
    :style="dialogStyle"
    :mask-closable="maskClosable"
    :close-on-esc="closeOnEsc"
    @update:show="(value) => !value && emit('update:show', false)"
    @mask-click="handleMaskClick"
    @esc="emit('esc')"
  >
    <div ref="bodyRef" class="form-dialog-body">
      <slot />
    </div>
    <template v-if="$slots.footer" #footer>
      <slot name="footer" />
    </template>
  </NModal>
</template>

<style scoped>
.form-dialog-body :deep(.n-form) {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
}

.form-dialog-body :deep(.n-select) {
  min-width: 8rem;
}
</style>
