/**
 * 让屏幕保持常亮，并尽量让页面在后台存活。
 *
 * 优先使用 Screen Wake Lock API（Chrome / Edge / 新版 Safari）。
 * 不支持或申请失败时，退回循环播放静音的小视频，这是 iOS 上常见的保活方案。
 * 页面切到后台时浏览器会自动释放锁，回到前台会立即重新申请。
 * 是否开启由设置里的「保持常亮」开关控制，默认关闭。
 */

import { ref } from 'vue';

const RETRY_MS = 15_000;

export type KeepAwakeStatus = 'off' | 'pending' | 'wake-lock' | 'fallback' | 'suspended';

/** 设置页展示用：当前常亮状态 */
export const keepAwakeStatus = ref<KeepAwakeStatus>('off');

/** 是否支持 Screen Wake Lock；不支持时走静音视频兜底 */
export function isWakeLockSupported(): boolean {
  return typeof navigator !== 'undefined' && 'wakeLock' in navigator;
}

let started = false;
let sentinel: WakeLockSentinel | null = null;
let retryTimer: ReturnType<typeof setTimeout> | null = null;

let fallbackVideo: HTMLVideoElement | null = null;
let fallbackStream: MediaStream | null = null;
let fallbackTimer: ReturnType<typeof setInterval> | null = null;
let gestureHandler: (() => void) | null = null;

function setStatus(status: KeepAwakeStatus): void {
  keepAwakeStatus.value = status;
  document.documentElement.dataset.keepAwake = status;
}

function clearRetry(): void {
  if (retryTimer) clearTimeout(retryTimer);
  retryTimer = null;
}

function retryLater(): void {
  if (retryTimer) return;
  retryTimer = setTimeout(() => {
    retryTimer = null;
    if (started && document.visibilityState === 'visible') void requestWakeLock();
  }, RETRY_MS);
}

function stopFallback(): void {
  if (gestureHandler) {
    window.removeEventListener('pointerdown', gestureHandler);
    window.removeEventListener('keydown', gestureHandler);
    gestureHandler = null;
  }
  if (fallbackTimer) clearInterval(fallbackTimer);
  fallbackTimer = null;

  fallbackStream?.getTracks().forEach((track) => track.stop());
  fallbackStream = null;

  if (fallbackVideo) {
    fallbackVideo.pause();
    fallbackVideo.srcObject = null;
    fallbackVideo.remove();
    fallbackVideo = null;
  }
}

/** 静音循环视频：内容只有 2×2 的明暗像素，开销极低 */
function enableFallback(): void {
  if (!started || fallbackVideo) return;

  const canvas = document.createElement('canvas');
  canvas.width = 2;
  canvas.height = 2;
  const context = canvas.getContext('2d');
  if (!context || typeof canvas.captureStream !== 'function') {
    setStatus('off');
    return;
  }

  const draw = (): void => {
    context.fillStyle = Date.now() % 2 === 0 ? '#000' : '#111';
    context.fillRect(0, 0, 2, 2);
  };
  draw();

  const stream = canvas.captureStream(1);
  const video = document.createElement('video');
  video.muted = true;
  video.playsInline = true;
  video.autoplay = true;
  video.srcObject = stream;
  video.style.cssText =
    'position:fixed;left:-9999px;top:0;width:1px;height:1px;opacity:0;pointer-events:none;';
  document.body.append(video);

  fallbackVideo = video;
  fallbackStream = stream;
  fallbackTimer = setInterval(draw, 1_000);

  const removeGesture = (): void => {
    if (!gestureHandler) return;
    window.removeEventListener('pointerdown', gestureHandler);
    window.removeEventListener('keydown', gestureHandler);
    gestureHandler = null;
  };

  const addGesture = (): void => {
    if (gestureHandler) return;
    gestureHandler = () => {
      void video
        .play()
        .then(removeGesture)
        .catch(() => undefined);
    };
    window.addEventListener('pointerdown', gestureHandler, { passive: true });
    window.addEventListener('keydown', gestureHandler, { passive: true });
  };

  // 部分浏览器要求用户交互后才能播放，失败时挂一次性手势监听
  void video.play().then(removeGesture).catch(addGesture);

  setStatus('fallback');
}

async function requestWakeLock(): Promise<void> {
  if (!started || document.visibilityState !== 'visible') return;
  if (!('wakeLock' in navigator) || !navigator.wakeLock) {
    // 没有 API 时重试不会成功，直接用兼容模式
    enableFallback();
    return;
  }
  if (sentinel) {
    // 浏览器没有在切后台时释放锁，回到前台直接沿用
    setStatus('wake-lock');
    return;
  }

  clearRetry();
  try {
    sentinel = await navigator.wakeLock.request('screen');
    sentinel.addEventListener('release', () => {
      sentinel = null;
      if (started && document.visibilityState === 'visible') {
        setStatus('suspended');
        retryLater();
      }
    });
    stopFallback();
    setStatus('wake-lock');
  } catch {
    // 电量低、省电模式、权限策略等都可能拒绝，退回视频方案
    enableFallback();
    retryLater();
  }
}

function handleVisibility(): void {
  if (document.visibilityState === 'visible') {
    void requestWakeLock();
    // 后台被节流的定时器在这里恢复，避免视频停帧
    if (fallbackVideo) void fallbackVideo.play().catch(() => undefined);
  } else {
    clearRetry();
    stopFallback();
    if (started) setStatus('suspended');
  }
}

function handleOnline(): void {
  if (document.visibilityState === 'visible') void requestWakeLock();
}

export function startKeepAwake(): void {
  if (started || typeof document === 'undefined') return;
  started = true;

  document.addEventListener('visibilitychange', handleVisibility);
  window.addEventListener('online', handleOnline);
  window.addEventListener('pageshow', handleOnline);
  // 让浏览器尽量不回收本站数据（PWA 安装场景下更稳）
  void navigator.storage?.persist?.().catch(() => undefined);
  setStatus('pending');
  void requestWakeLock();
}

export function stopKeepAwake(): void {
  if (!started) return;
  started = false;

  clearRetry();
  document.removeEventListener('visibilitychange', handleVisibility);
  window.removeEventListener('online', handleOnline);
  window.removeEventListener('pageshow', handleOnline);

  sentinel?.release().catch(() => undefined);
  sentinel = null;
  stopFallback();
  setStatus('off');
}
