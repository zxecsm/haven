import { acceptHMRUpdate, defineStore } from 'pinia';
import { ref } from 'vue';

import { clientBuildId } from '@/utils/appBuild';

export type RealtimeStatus = 'idle' | 'connecting' | 'open' | 'closed';
export type RealtimeListener = (event: RealtimeEvent) => void;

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

/** 应用层心跳：既给连接保活，也能发现不会触发 close 的假死链路 */
const PING_INTERVAL_MS = 25_000;
const PING_TIMEOUT_MS = 10_000;

export const useRealtimeStore = defineStore('realtime', () => {
  const status = ref<RealtimeStatus>('idle');
  const connId = ref('');
  const lastEvent = ref<RealtimeEvent | null>(null);
  /** 重连成功后递增，供页面在可能漏收事件时做一次全量兜底刷新 */
  const resyncSeq = ref(0);
  /** 服务端托管的前端构建比本页面新，提示用户刷新 */
  const updateAvailable = ref(false);
  const updateBuildId = ref('');

  const listeners = new Set<RealtimeListener>();
  let hasOpenedOnce = false;

  /** 逐条订阅实时事件，避免多条事件在同一渲染周期被 lastEvent 覆盖 */
  function subscribe(listener: RealtimeListener): () => void {
    listeners.add(listener);
    return () => {
      listeners.delete(listener);
    };
  }

  function dispatchEvent(event: RealtimeEvent): void {
    lastEvent.value = event;
    for (const listener of Array.from(listeners)) {
      try {
        listener(event);
      } catch {
        // 单个订阅者异常不影响其他订阅者
      }
    }
  }

  let socket: WebSocket | null = null;
  let retry = 0;
  let timer: ReturnType<typeof setTimeout> | null = null;
  let manual = false;
  /** 服务端主动 bye（重启 / 会话过期）：下次重连不用等退避 */
  let byeRequested = false;
  /** 连接代次：旧连接的回调一律忽略，避免重连后状态被旧连接覆盖 */
  let generation = 0;
  let deviceInfo: { deviceId: string; deviceName: string; volume: number; rate: number } | null =
    null;

  let pingTimer: ReturnType<typeof setInterval> | null = null;
  let pongTimer: ReturnType<typeof setTimeout> | null = null;
  let pingId = 0;

  function send(message: unknown): void {
    if (socket?.readyState === WebSocket.OPEN) socket.send(JSON.stringify(message));
  }

  function registerDevice(device: {
    deviceId: string;
    deviceName: string;
    volume: number;
    rate: number;
  }): void {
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

  function clearPongTimer(): void {
    if (pongTimer) clearTimeout(pongTimer);
    pongTimer = null;
  }

  function stopHeartbeat(): void {
    if (pingTimer) clearInterval(pingTimer);
    pingTimer = null;
    clearPongTimer();
  }

  /** 收到任何服务端消息都说明链路还活着 */
  function markAlive(): void {
    clearPongTimer();
  }

  /**
   * 每 25 秒 ping 一次。浏览器休眠、网络切换后 TCP 连接可能已经断开，
   * 但 onclose 迟迟不触发（假死）；收不到 pong 就主动断开重连。
   */
  function heartbeatTick(): void {
    if (document.visibilityState !== 'visible') return;
    if (socket?.readyState !== WebSocket.OPEN) return;

    send({ t: 'ping', id: ++pingId });
    clearPongTimer();
    pongTimer = setTimeout(() => {
      pongTimer = null;
      dropStale();
    }, PING_TIMEOUT_MS);
  }

  function startHeartbeat(): void {
    stopHeartbeat();
    pingTimer = setInterval(heartbeatTick, PING_INTERVAL_MS);
  }

  /** 丢弃疑似假死的连接并立即重连；旧连接的回调会被代次检查忽略 */
  function dropStale(): void {
    const stale = socket;
    generation += 1;
    socket = null;
    stopHeartbeat();
    if (stale) {
      try {
        stale.close(4000, 'stale');
      } catch {
        // 已经断开，忽略
      }
    }
    status.value = 'closed';
    retry = 0;
    connect();
  }

  function connect(): void {
    if (
      socket &&
      (socket.readyState === WebSocket.OPEN || socket.readyState === WebSocket.CONNECTING)
    ) {
      return;
    }

    manual = false;
    if (timer) clearTimeout(timer);
    timer = null;
    status.value = 'connecting';

    const protocol = location.protocol === 'https:' ? 'wss' : 'ws';
    const ws = new WebSocket(`${protocol}://${location.host}/ws`);
    const generationAtConnect = ++generation;
    socket = ws;

    ws.onopen = () => {
      if (generationAtConnect !== generation) return;
      status.value = 'open';
      retry = 0;
      if (hasOpenedOnce) resyncSeq.value += 1;
      hasOpenedOnce = true;
      ws.send(
        JSON.stringify({
          t: 'sub',
          topics: [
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
      if (deviceInfo) ws.send(JSON.stringify({ t: 'device', ...deviceInfo }));
      startHeartbeat();
    };

    ws.onmessage = (event) => {
      if (generationAtConnect !== generation) return;
      markAlive();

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
        dispatchEvent({
          topic: message.topic,
          seq: message.seq,
          ts: message.ts ?? Date.now(),
          data: message.data,
        });
      }
      if (message.t === 'bye') {
        byeRequested = true;
        ws.close();
      }
    };

    ws.onclose = () => {
      if (generationAtConnect !== generation) return;
      const wasBye = byeRequested;
      byeRequested = false;
      socket = null;
      stopHeartbeat();
      status.value = manual ? 'idle' : 'closed';
      if (!manual) schedule(wasBye ? 300 : undefined);
    };

    ws.onerror = () => {
      // close 事件里统一重连，这里只标记状态
      if (generationAtConnect !== generation) return;
      status.value = 'closed';
    };
  }

  function disconnect(): void {
    manual = true;
    generation += 1;
    if (timer) clearTimeout(timer);
    timer = null;
    const old = socket;
    socket = null;
    stopHeartbeat();
    old?.close(1000, 'client');
    status.value = 'idle';
  }

  /** 从后台切回前台或网络恢复时立刻探活 / 重连，不等退避定时器 */
  function resume(): void {
    if (manual) return;
    retry = 0;
    if (timer) {
      clearTimeout(timer);
      timer = null;
    }
    if (!socket) {
      connect();
      return;
    }
    // 后台期间心跳是停掉的，回到前台后恢复定时器并立刻探活
    startHeartbeat();
    heartbeatTick();
  }

  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'visible') resume();
    else stopHeartbeat();
  });
  window.addEventListener('online', resume);
  window.addEventListener('pageshow', resume);

  return {
    status,
    connId,
    lastEvent,
    resyncSeq,
    updateAvailable,
    updateBuildId,
    subscribe,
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
