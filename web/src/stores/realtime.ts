import { acceptHMRUpdate, defineStore } from 'pinia';
import { ref } from 'vue';

import { clientBuildId } from '@/utils/appBuild';

export type RealtimeStatus = 'idle' | 'connecting' | 'open' | 'closed';

export interface RealtimeEvent {
  topic: string;
  seq: number;
  ts: number;
  data: unknown;
}

interface ServerMessage {
  t: string;
  connId?: string;
  topic?: string;
  seq?: number;
  ts?: number;
  data?: unknown;
  buildId?: string | null;
}

export const useRealtimeStore = defineStore('realtime', () => {
  const status = ref<RealtimeStatus>('idle');
  const connId = ref('');
  const lastEvent = ref<RealtimeEvent | null>(null);
  /** 服务端托管的前端构建比本页面新，提示用户刷新 */
  const updateAvailable = ref(false);
  const updateBuildId = ref('');

  let socket: WebSocket | null = null;
  let retry = 0;
  let timer: ReturnType<typeof setTimeout> | null = null;
  let manual = false;
  let deviceInfo: { deviceId: string; deviceName: string; volume: number } | null = null;

  function send(message: unknown): void {
    if (socket?.readyState === WebSocket.OPEN) socket.send(JSON.stringify(message));
  }

  function registerDevice(device: { deviceId: string; deviceName: string; volume: number }): void {
    deviceInfo = device;
    send({ t: 'device', ...device });
  }

  function unregisterDevice(): void {
    deviceInfo = null;
    send({ t: 'device', deviceId: '' });
  }

  function markUpdate(buildId: string): void {
    updateBuildId.value = buildId;
    updateAvailable.value = true;
  }

  /** 服务端下发的构建 ID 与页面自身不一致时，标记有新版本 */
  function checkServerBuild(buildId: unknown): void {
    // 开发模式没有注入 meta，交给 Vite HMR，不弹更新提示
    if (!import.meta.env.PROD) return;
    if (typeof buildId !== 'string' || !buildId) return;
    // 旧版本页面没有 meta（clientBuildId 为空），也提示刷新，完成后即可正常对比
    if (clientBuildId && buildId === clientBuildId) return;
    markUpdate(buildId);
  }

  /**
   * Service Worker 脚本本身变化时 controllerchange 会触发，作为 WS 之外的补充信号。
   * 首次注册的 clients.claim() 也会触发一次，需要忽略。
   */
  function watchServiceWorker(): void {
    if (!import.meta.env.PROD || !('serviceWorker' in navigator)) return;

    const hadController = Boolean(navigator.serviceWorker.controller);
    let firstChange = true;

    navigator.serviceWorker.addEventListener('controllerchange', () => {
      if (!hadController && firstChange) {
        firstChange = false;
        return;
      }
      firstChange = false;
      if (!updateAvailable.value) markUpdate('service-worker');
    });
  }

  watchServiceWorker();

  function schedule(delay?: number): void {
    if (timer) clearTimeout(timer);
    const wait = delay ?? Math.min(15_000, 800 * 2 ** retry);
    retry += 1;
    timer = setTimeout(connect, wait);
  }

  function connect(): void {
    if (
      socket &&
      (socket.readyState === WebSocket.OPEN || socket.readyState === WebSocket.CONNECTING)
    ) {
      return;
    }

    manual = false;
    status.value = 'connecting';

    const protocol = location.protocol === 'https:' ? 'wss' : 'ws';
    socket = new WebSocket(`${protocol}://${location.host}/ws`);

    socket.onopen = () => {
      status.value = 'open';
      retry = 0;
      socket?.send(
        JSON.stringify({
          t: 'sub',
          topics: [
            'app',
            'notify',
            'chat',
            'auth',
            'user',
            'music',
            'wallpapers',
            'images',
            'clipboard',
            'files',
            'tasks',
            'notes',
            'reminders',
            'bookmarks',
            'shares',
            'ssh',
            'search',
          ],
        }),
      );
      if (deviceInfo) socket?.send(JSON.stringify({ t: 'device', ...deviceInfo }));
    };

    socket.onmessage = (event) => {
      let message: ServerMessage;
      try {
        message = JSON.parse(String(event.data)) as ServerMessage;
      } catch {
        return;
      }

      if (message.t === 'haven') {
        if (message.connId) connId.value = message.connId;
        // 服务重启后重连时，hello 里带着新构建 ID
        checkServerBuild(message.buildId);
      }
      if (message.t === 'event' && message.topic && typeof message.seq === 'number') {
        lastEvent.value = {
          topic: message.topic,
          seq: message.seq,
          ts: message.ts ?? Date.now(),
          data: message.data,
        };
        if (message.topic === 'app') {
          const data = message.data as { buildId?: unknown } | null | undefined;
          checkServerBuild(data?.buildId);
        }
      }
      if (message.t === 'bye') {
        socket?.close();
        schedule(300);
      }
    };

    socket.onclose = () => {
      socket = null;
      status.value = manual ? 'idle' : 'closed';
      if (!manual) schedule();
    };

    socket.onerror = () => {
      // close 事件里统一重连，这里只标记状态
      status.value = 'closed';
    };
  }

  function disconnect(): void {
    manual = true;
    if (timer) clearTimeout(timer);
    timer = null;
    socket?.close(1000, 'client');
    socket = null;
    status.value = 'idle';
  }

  /** 从后台切回前台或网络恢复时立刻重连，不等退避定时器 */
  function resume(): void {
    if (manual) return;
    retry = 0;
    if (timer) clearTimeout(timer);
    timer = null;
    connect();
  }

  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'visible') resume();
  });
  window.addEventListener('online', resume);
  window.addEventListener('pageshow', resume);

  return {
    status,
    connId,
    lastEvent,
    updateAvailable,
    updateBuildId,
    connect,
    disconnect,
    send,
    registerDevice,
    unregisterDevice,
  };
});

if (import.meta.hot) {
  import.meta.hot.accept(acceptHMRUpdate(useRealtimeStore, import.meta.hot));
}
