/**
 * 搜索框只在桌面、较大窗口下自动聚焦。
 * 小屏幕或触屏设备打开窗口时保持未聚焦，避免自动弹出软键盘。
 */
export function shouldAutofocusSearch(): boolean {
  if (typeof window === 'undefined') return false;
  return window.innerWidth >= 768 && window.matchMedia('(pointer: fine)').matches;
}
