/** 客户端 -> 服务端 */
export type ClientMessage =
  | { t: 'sub'; topics: string[]; seq?: number }
  | { t: 'unsub'; topics: string[] }
  | { t: 'device'; deviceId: string; deviceName?: string; volume?: number; rate?: number }
  | { t: 'ping'; id?: string | number };

export interface EventMessage {
  t: 'event';
  topic: string;
  /** 服务端全局单调递增序号，用于断线续传 */
  seq: number;
  ts: number;
  data: unknown;
}

export type ServerMessage =
  | EventMessage
  | {
      t: 'haven';
      connId: string;
      serverTime: number;
      topics: string[];
      /** 当前服务端托管的前端构建 ID，前端与自身版本不一致时提示刷新 */
      buildId?: string | null;
    }
  | { t: 'pong'; id?: string | number }
  | { t: 'resync'; topics: string[] }
  | { t: 'bye'; reason: string };

/** 业务事件主题，新模块在这里登记，避免字符串散落 */
export const TOPICS = {
  /** 前端构建更新，提示在线客户端刷新 */
  app: 'app',
  notify: 'notify',
  chat: 'chat',
  task: 'task',
  file: 'file',
  clipboard: 'clipboard',
} as const;

export type Topic = (typeof TOPICS)[keyof typeof TOPICS];
