/** 客户端 -> 服务端 */
export type ClientMessage =
  | { t: 'sub'; topics: string[]; seq?: number }
  | { t: 'unsub'; topics: string[] }
  | { t: 'device'; deviceId: string; deviceName?: string; volume?: number }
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
  | { t: 'haven'; connId: string; serverTime: number; topics: string[] }
  | { t: 'pong'; id?: string | number }
  | { t: 'resync'; topics: string[] }
  | { t: 'bye'; reason: string };

/** 业务事件主题，新模块在这里登记，避免字符串散落 */
export const TOPICS = {
  notify: 'notify',
  chat: 'chat',
  task: 'task',
  file: 'file',
  clipboard: 'clipboard',
} as const;

export type Topic = (typeof TOPICS)[keyof typeof TOPICS];
