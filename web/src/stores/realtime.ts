import { defineStore } from 'pinia';
import { ref } from 'vue';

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
}

export const useRealtimeStore = defineStore('realtime', () => {
  const status = ref<RealtimeStatus>('idle');
  const connId = ref('');
  const lastEvent = ref<RealtimeEvent | null>(null);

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

      if (message.t === 'haven' && message.connId) connId.value = message.connId;
      if (message.t === 'event' && message.topic && typeof message.seq === 'number') {
        lastEvent.value = {
          topic: message.topic,
          seq: message.seq,
          ts: message.ts ?? Date.now(),
          data: message.data,
        };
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

  return { status, connId, lastEvent, connect, disconnect, send, registerDevice, unregisterDevice };
});
