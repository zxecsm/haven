export type ScrollEasing = (progress: number) => number;

export interface AnimateScrollOptions {
  /** 动画时长（毫秒）；传 0 或不传 target 时直接定位 */
  duration?: number;
  easing?: ScrollEasing;
}

export function prefersReducedMotion(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-reduced-motion: reduce)').matches
  );
}

export function easeOutCubic(progress: number): number {
  return 1 - Math.pow(1 - progress, 3);
}

/**
 * 在滚动容器内用 requestAnimationFrame 平滑滚动到目标位置。
 * 返回取消函数；被打断时停在当前位置，不会跳回起点或终点。
 */
export function animateScrollTop(
  element: HTMLElement,
  target: number,
  options: AnimateScrollOptions = {},
): () => void {
  const duration = Math.max(0, options.duration ?? 360);
  const easing = options.easing ?? easeOutCubic;
  const max = Math.max(0, element.scrollHeight - element.clientHeight);
  const from = element.scrollTop;
  const to = Math.min(max, Math.max(0, target));

  if (duration === 0 || Math.abs(to - from) < 1 || prefersReducedMotion()) {
    element.scrollTop = to;
    return () => undefined;
  }

  let frame = 0;
  let cancelled = false;
  const startedAt = performance.now();

  const step = (now: number): void => {
    if (cancelled) return;
    const progress = Math.min(1, Math.max(0, (now - startedAt) / duration));
    element.scrollTop = from + (to - from) * easing(progress);
    if (progress < 1) {
      frame = requestAnimationFrame(step);
    } else {
      frame = 0;
    }
  };

  frame = requestAnimationFrame(step);

  return () => {
    if (cancelled) return;
    cancelled = true;
    if (frame) cancelAnimationFrame(frame);
    frame = 0;
  };
}
