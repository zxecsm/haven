export type PresenceListener = (userId: string, online: boolean) => void;

const listeners = new Set<PresenceListener>();

/** 订阅账号级别的在线状态变化（0 台设备 -> 1 台，1 台 -> 0 台） */
export function onPresenceChange(listener: PresenceListener): () => void {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export function emitPresenceChange(userId: string, online: boolean): void {
  for (const listener of listeners) {
    try {
      listener(userId, online);
    } catch {
      // 单个监听器失败不能影响其它业务
    }
  }
}
