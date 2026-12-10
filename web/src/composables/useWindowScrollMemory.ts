/**
 * 窗口内容滚动位置记忆。
 *
 * 桌面里的窗口是一直挂着的，但标签页切到后台时浏览器会暂停布局和合成，
 * 回到前台重新出帧后，窗口内部那些滚动容器（列表、编辑器、文件浏览等）
 * 往往会被重新夹到 0，看起来就是「一切回来滚动条就跳回顶部」。
 *
 * 这里在页面隐藏前把每个窗口里滚动过的元素记下来，回到前台后再写回去：
 * - 只记 scrollTop > 0 的容器，代价很小
 * - 只在元素还停在顶部时才恢复，避免和各应用自己的滚动逻辑抢
 * - 列表数据可能是回到前台后才异步拉回来的，所以多补几次，用户一动手就放弃
 */

interface ScrollSnapshot {
  el: HTMLElement;
  top: number;
}

/** 回到前台后布局 / 数据都可能是异步的，隔几档再补一次 */
const RESTORE_DELAYS = [0, 120, 400, 900];

let disposer: (() => void) | null = null;

/**
 * 安装滚动记忆，返回卸载函数；重复调用只会安装一次。
 */
export function installWindowScrollMemory(): () => void {
  if (disposer) return disposer;

  let snapshots: ScrollSnapshot[] = [];
  let timers: number[] = [];
  let token = 0;

  function clearTimers(): void {
    for (const id of timers) window.clearTimeout(id);
    timers = [];
  }

  /** 收集所有窗口里滚动过的容器 */
  function collect(): ScrollSnapshot[] {
    const result: ScrollSnapshot[] = [];
    for (const frame of document.querySelectorAll<HTMLElement>('.window-frame')) {
      for (const el of [frame, ...frame.querySelectorAll<HTMLElement>('*')]) {
        if (el.scrollTop <= 0) continue;
        if (el.scrollHeight - el.clientHeight <= 0) continue;
        result.push({ el, top: el.scrollTop });
      }
    }
    return result;
  }

  function restore(): void {
    if (snapshots.length === 0) return;

    for (const { el, top } of snapshots) {
      // 窗口已经被关掉了
      if (!el.isConnected) continue;
      // 应用自己已经恢复，或者用户已经滚过了
      if (el.scrollTop > 0) continue;

      // 内容还没渲染回来时先跳过，留给下一档重试
      const max = el.scrollHeight - el.clientHeight;
      if (max <= 0) continue;

      el.scrollTop = Math.min(top, max);
    }
  }

  function scheduleRestore(): void {
    if (snapshots.length === 0) return;

    clearTimers();
    const current = ++token;
    for (const delay of RESTORE_DELAYS) {
      const id = window.setTimeout(() => {
        if (current !== token) return;
        requestAnimationFrame(() => {
          if (current === token) restore();
        });
      }, delay);
      timers.push(id);
    }

    // 所有档位都试过就清掉快照，避免以后和用户的滚动打架
    const last = RESTORE_DELAYS[RESTORE_DELAYS.length - 1] ?? 0;
    timers.push(
      window.setTimeout(() => {
        if (current !== token) return;
        snapshots = [];
      }, last + 200),
    );
  }

  function capture(): void {
    clearTimers();
    token += 1;
    snapshots = collect();
  }

  /** 用户开始操作就放弃恢复，绝不抢滚动 */
  function abandon(): void {
    if (snapshots.length === 0) return;
    snapshots = [];
    clearTimers();
  }

  function onVisibilityChange(): void {
    if (document.visibilityState === 'hidden') capture();
    else scheduleRestore();
  }

  function onPageShow(event: PageTransitionEvent): void {
    if (event.persisted) scheduleRestore();
  }

  const userEvents = ['pointerdown', 'wheel', 'touchstart', 'keydown'] as const;
  const listenerOptions: AddEventListenerOptions = { capture: true, passive: true };

  document.addEventListener('visibilitychange', onVisibilityChange);
  window.addEventListener('pagehide', capture);
  window.addEventListener('pageshow', onPageShow);
  for (const type of userEvents) document.addEventListener(type, abandon, listenerOptions);

  disposer = () => {
    clearTimers();
    document.removeEventListener('visibilitychange', onVisibilityChange);
    window.removeEventListener('pagehide', capture);
    window.removeEventListener('pageshow', onPageShow);
    for (const type of userEvents) document.removeEventListener(type, abandon, listenerOptions);
    disposer = null;
  };

  return disposer;
}
