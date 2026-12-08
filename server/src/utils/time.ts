/**
 * 全项目统一用毫秒时间戳（INTEGER）存时间：
 * - 比 ISO 字符串小，索引更紧凑；
 * - 直接参与比较/排序，不需要额外转换；
 * - 前端拿到后 new Date(ms) 即可。
 */
export function nowMs(): number {
  return Date.now();
}

/** 会话滑动续期的节流窗口：1 小时内不重复写库 */
export const TOUCH_INTERVAL_MS = 60 * 60 * 1000;
