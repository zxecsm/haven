/**
 * 小屏幕或触屏设备不自动聚焦，避免打开页面/窗口时直接弹出软键盘。
 */
export function shouldAutofocusInput(): boolean {
  if (typeof window === 'undefined') return false;
  return window.innerWidth >= 768 && window.matchMedia('(pointer: fine)').matches;
}

/** 搜索框自动聚焦条件与普通输入框一致 */
export function shouldAutofocusSearch(): boolean {
  return shouldAutofocusInput();
}
