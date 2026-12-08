/**
 * 全站尺寸统一用 rem，根字号由「界面缩放」控制：
 * - 1rem = 当前根字号（默认 16px × 缩放比例）
 * - 缩放设置变化时只改 documentElement 的 font-size，所有 rem 尺寸等比放大/缩小
 * - 窗口拖拽/缩放来自 interact.js 的像素值，需要在这里做 px <-> rem 转换
 */
export const BASE_FONT_SIZE = 16;

/** 当前根字号（px），由 settings store 在应用缩放时写入，避免每帧读计算样式 */
let rootFontSize = BASE_FONT_SIZE;

export function setRootFontSize(px: number): void {
  rootFontSize = px;
}

export function getRootFontSize(): number {
  return rootFontSize;
}

export function pxToRem(px: number): number {
  return px / rootFontSize;
}

export function remToPx(rem: number): number {
  return rem * rootFontSize;
}

/** 视口尺寸（rem），用于窗口边界计算 */
export function viewportRem(): { width: number; height: number } {
  return {
    width: window.innerWidth / rootFontSize,
    height: window.innerHeight / rootFontSize,
  };
}
