import { computed, reactive, ref } from 'vue';

/**
 * 全局请求活动指示。
 *
 * 只统计「用户刚刚操作过」的写请求（POST / PUT / PATCH / DELETE）：
 * - 点击、按键之后 500ms 内发出的写请求，才会点亮顶部进度条；
 * - 输入停顿后的草稿自动保存、实时事件触发的后台写入等不会闪进度条；
 * - GET 请求不统计，列表加载继续用骨架屏 / TopProgress。
 *
 * 这样用户点任何会写数据的按钮，即使那个按钮忘了写 loading，也能看到顶部反馈。
 */

const SHOW_DELAY = 140;
const MIN_VISIBLE = 420;
/** 用户操作后多久内发出的请求算作「这次操作引起的」 */
const INTERACTION_WINDOW = 500;

const pending = ref(0);
const visible = ref(false);

let showTimer: ReturnType<typeof setTimeout> | null = null;
let hideTimer: ReturnType<typeof setTimeout> | null = null;
let visibleSince = 0;
let lastInteractionAt = Number.NEGATIVE_INFINITY;
let installed = false;

export const requestActivity = reactive({
  active: computed(() => visible.value),
  pending: computed(() => pending.value),
});

/** 在 main.ts 里调用一次，记录最近一次真实用户操作的时间点 */
export function installRequestActivityTracking(): void {
  if (installed || typeof window === 'undefined') return;
  installed = true;

  const markInteraction = (): void => {
    lastInteractionAt = performance.now();
  };

  // pointerup / click 覆盖「按住鼠标一会儿再松开」的情况；
  // keydown 覆盖 Enter 提交、Ctrl+S 等键盘操作；
  // change / drop 覆盖选完文件、拖放排序后才发请求的操作。
  for (const eventName of [
    'pointerdown',
    'pointerup',
    'click',
    'keydown',
    'change',
    'drop',
  ] as const) {
    window.addEventListener(eventName, markInteraction, { capture: true, passive: true });
  }
}

function hasRecentInteraction(): boolean {
  return performance.now() - lastInteractionAt <= INTERACTION_WINDOW;
}

function clearShowTimer(): void {
  if (showTimer) clearTimeout(showTimer);
  showTimer = null;
}

function scheduleShow(): void {
  if (visible.value || showTimer) return;

  showTimer = setTimeout(() => {
    showTimer = null;
    if (pending.value === 0) return;
    visible.value = true;
    visibleSince = performance.now();
  }, SHOW_DELAY);
}

function scheduleHide(): void {
  clearShowTimer();

  if (!visible.value) return;

  // 至少显示一小段时间，避免快请求造成闪烁
  const remaining = MIN_VISIBLE - (performance.now() - visibleSince);
  if (hideTimer) clearTimeout(hideTimer);
  hideTimer = setTimeout(
    () => {
      hideTimer = null;
      if (pending.value === 0) visible.value = false;
    },
    Math.max(0, remaining),
  );
}

/**
 * 把一个写请求登记为「进行中」，返回结束时必须调用的函数。
 *
 * 如果当前没有近期用户操作，会直接返回空函数，不做任何 UI 更新。
 */
export function beginRequest(): () => void {
  if (!hasRecentInteraction()) return () => undefined;

  if (hideTimer) {
    clearTimeout(hideTimer);
    hideTimer = null;
  }

  pending.value += 1;
  if (!visible.value) scheduleShow();

  let finished = false;
  return () => {
    if (finished) return;
    finished = true;
    pending.value = Math.max(0, pending.value - 1);
    if (pending.value === 0) scheduleHide();
  };
}
