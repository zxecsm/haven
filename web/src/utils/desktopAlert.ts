/** 页面是否不可见或不在前台：此时需要浏览器通知提醒用户 */
export function pageIsHidden(): boolean {
  return document.visibilityState === 'hidden' || !document.hasFocus();
}

export interface BrowserAlertInput {
  id: string;
  title: string;
  body?: string;
  icon?: string;
  onClick?: () => void;
}

/** 展示浏览器系统通知；未授权或创建失败时返回 false，由调用方回退到提示音 */
export function showBrowserAlert(input: BrowserAlertInput): boolean {
  if (typeof Notification === 'undefined' || Notification.permission !== 'granted') return false;

  try {
    const native = new Notification(input.title, {
      body: input.body || undefined,
      tag: input.id,
      icon: input.icon,
    });

    native.onclick = () => {
      window.focus();
      input.onClick?.();
      native.close();
    };

    // 浏览器通知本身不会被页面管理，手动兜底关闭，避免一直挂在系统里
    setTimeout(() => native.close(), 15_000);
    return true;
  } catch {
    return false;
  }
}
