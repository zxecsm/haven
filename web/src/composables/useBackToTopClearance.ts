import { computed, type ComputedRef } from 'vue';

import { useSettingsStore } from '@/stores/settings';
import { BASE_FONT_SIZE } from '@/utils/rem';

/** 回到顶部按钮直径（rem），与 BackToTop.vue 的宽高保持一致 */
export const BACK_TO_TOP_SIZE_REM = 2;
/** 滚动超过该距离才显示按钮（px），与 BackToTop.vue 默认 threshold 保持一致 */
export const BACK_TO_TOP_DEFAULT_THRESHOLD = 480;
/** 按钮默认底部偏移与额外视觉间距（rem） */
export const BACK_TO_TOP_DEFAULT_OFFSET_BOTTOM_REM = 0.75;
export const BACK_TO_TOP_CLEARANCE_GAP_REM = 0.5;

/**
 * 滚动内容底部需要为「回到顶部」悬浮按钮预留的留白（px）。
 * 高度 = 按钮直径 + 底部偏移 + 与末行的间距，随界面缩放同步变化。
 * offsetBottomRem 需与该列表使用的 <BackToTop offset-bottom="..."> 保持一致。
 */
export function useBackToTopClearance(
  offsetBottomRem = BACK_TO_TOP_DEFAULT_OFFSET_BOTTOM_REM,
): ComputedRef<number> {
  const settings = useSettingsStore();
  return computed(() =>
    Math.round(
      (BACK_TO_TOP_SIZE_REM + offsetBottomRem + BACK_TO_TOP_CLEARANCE_GAP_REM) *
        BASE_FONT_SIZE *
        settings.scale,
    ),
  );
}
