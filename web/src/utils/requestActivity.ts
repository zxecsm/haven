import { reactive } from 'vue';

/**
 * 窗口级请求活动指示。
 *
 * 每个窗口顶部的进度条只反映「这个窗口里刚操作过」的请求：
 * - 点击、按键之后 500ms 内发出的写请求，才算这次操作引起的；
 * - 搜索、筛选、刷新列表等读请求使用稍长的 800ms 窗口，覆盖输入防抖；
 * - 请求归属于操作发生的窗口；弹窗 / 下拉菜单被 Teleport 到 body 时，
 *   回退到当前聚焦窗口；
 * - 输入停顿后的草稿自动保存、实时事件触发的后台写入和轮询读取
 *   需要传 `{ silent: true }`，不会点亮进度条。
 */

const SHOW_DELAY = 140;
const MIN_VISIBLE = 420;
/** 用户操作后多久内发出的写请求算作「这次操作引起的」 */
const WRITE_INTERACTION_WINDOW = 500;
/** 读请求要覆盖搜索防抖，窗口放宽一些 */
const READ_INTERACTION_WINDOW = 800;

export type RequestKind = 'read' | 'write';

interface WindowActivity {
  pending: number;
  visible: boolean;
  showTimer: ReturnType<typeof setTimeout> | null;
  hideTimer: ReturnType<typeof setTimeout> | null;
  visibleSince: number;
}

/** 只放需要参与响应式渲染的 visible，timers/pending 放在普通 Map 里 */
const visibleByWindow = reactive<Record<string, boolean>>({});
const states = new Map<string, WindowActivity>();

let lastInteractionAt = Number.NEGATIVE_INFINITY;
let lastInteractionWindowId = '';
let currentWindowId = '';
let installed = false;

/** 窗口聚焦 / 新建 / 关闭时同步，供弹窗等拿不到 DOM 祖先的请求归属使用 */
export function setCurrentWindowId(id: string | null): void {
  currentWindowId = id ?? '';
}

/** WindowFrame 用这个决定是否显示该窗口顶部的进度条 */
export function windowRequestActive(id: string): boolean {
  return visibleByWindow[id] === true;
}

/** 在 main.ts 里调用一次，记录最近一次真实用户操作的时间点和所属窗口 */
export function installRequestActivityTracking(): void {
  if (installed || typeof window === 'undefined') return;
  installed = true;

  const markInteraction = (event: Event): void => {
    lastInteractionAt = performance.now();

    const target = event.target;
    const frame = target instanceof Element ? target.closest<HTMLElement>('[data-win-id]') : null;
    lastInteractionWindowId = frame?.dataset.winId || currentWindowId;
  };

  // pointerup / click 覆盖「按住鼠标一会儿再松开」的情况；
  // keydown / input 覆盖 Enter 提交、Ctrl+S、输入法上屏等键盘操作；
  // change / drop 覆盖选完文件、拖放排序后才发请求的操作。
  for (const eventName of [
    'pointerdown',
    'pointerup',
    'click',
    'keydown',
    'input',
    'compositionend',
    'change',
    'drop',
  ] as const) {
    window.addEventListener(eventName, markInteraction, { capture: true, passive: true });
  }
}

function isRecentInteraction(kind: RequestKind): boolean {
  const windowMs = kind === 'read' ? READ_INTERACTION_WINDOW : WRITE_INTERACTION_WINDOW;
  return performance.now() - lastInteractionAt <= windowMs;
}

function stateFor(windowId: string): WindowActivity {
  let state = states.get(windowId);
  if (!state) {
    state = {
      pending: 0,
      visible: false,
      showTimer: null,
      hideTimer: null,
      visibleSince: 0,
    };
    states.set(windowId, state);
  }
  return state;
}

function setVisible(windowId: string, state: WindowActivity, visible: boolean): void {
  state.visible = visible;
  if (visible) visibleByWindow[windowId] = true;
  else delete visibleByWindow[windowId];
}

function scheduleShow(windowId: string, state: WindowActivity): void {
  if (state.visible || state.showTimer) return;

  state.showTimer = setTimeout(() => {
    state.showTimer = null;
    if (state.pending === 0) return;
    state.visibleSince = performance.now();
    setVisible(windowId, state, true);
  }, SHOW_DELAY);
}

function scheduleHide(windowId: string, state: WindowActivity): void {
  if (state.showTimer) {
    clearTimeout(state.showTimer);
    state.showTimer = null;
  }

  if (!state.visible) {
    if (state.hideTimer) {
      clearTimeout(state.hideTimer);
      state.hideTimer = null;
    }
    delete visibleByWindow[windowId];
    if (state.pending === 0) states.delete(windowId);
    return;
  }

  // 至少显示一小段时间，避免快请求造成闪烁
  const remaining = MIN_VISIBLE - (performance.now() - state.visibleSince);
  if (state.hideTimer) clearTimeout(state.hideTimer);
  state.hideTimer = setTimeout(
    () => {
      state.hideTimer = null;
      if (state.pending === 0) {
        setVisible(windowId, state, false);
        states.delete(windowId);
      }
    },
    Math.max(0, remaining),
  );
}

/**
 * 把一个请求登记到它所属的窗口，返回结束时必须调用的函数。
 *
 * 如果当前没有近期用户操作，或者请求不属于任何窗口（登录 / 分享等独立页面），
 * 会直接返回空函数，不做任何 UI 更新。轮询等后台请求应传 `silent`，
 * 不进入这里。
 */
export function beginRequest(kind: RequestKind = 'write'): () => void {
  if (!isRecentInteraction(kind)) return () => undefined;

  const windowId = lastInteractionWindowId || currentWindowId;
  if (!windowId) return () => undefined;

  const state = stateFor(windowId);

  if (state.hideTimer) {
    clearTimeout(state.hideTimer);
    state.hideTimer = null;
  }

  state.pending += 1;
  if (!state.visible) scheduleShow(windowId, state);

  let finished = false;
  return () => {
    if (finished) return;
    finished = true;
    state.pending = Math.max(0, state.pending - 1);
    if (state.pending === 0) scheduleHide(windowId, state);
  };
}
