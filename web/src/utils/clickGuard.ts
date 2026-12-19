let suppressUntil = 0;

/** 标记桌面手势刚刚触发，让随后浏览器补发的 click 效果（如点击爱心）被忽略 */
export function suppressClickEffects(duration = 400): void {
  suppressUntil = Date.now() + duration;
}

export function isClickEffectSuppressed(): boolean {
  return Date.now() < suppressUntil;
}
