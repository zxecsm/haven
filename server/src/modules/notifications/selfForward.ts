import { createHmac, randomBytes } from 'node:crypto';

/**
 * 每次进程重启都会重新生成：
 * - 请求头名称按实例随机，避免不同 Haven 实例互相识别成“自己转发给自己”；
 * - 请求头值按发送方的收信 token 做 HMAC：同一用户转发给自己时会与接收方期望值一致，
 *   同实例其他用户之间的转发不会误判，也不会把明文 token 带给外部接收端。
 */
export const SELF_FORWARD_HEADER = `x-haven-forward-${randomBytes(12).toString('hex')}`;
export const SELF_FORWARD_TOKEN = randomBytes(32).toString('base64url');

/** 跨实例转发链路计数头：达到上限后不再继续转发，防止 A↔B 之间形成无限循环 */
export const FORWARD_HOP_HEADER = 'x-haven-forward-hop';
export const MAX_FORWARD_HOPS = 3;

export function selfForwardMarker(receiveToken: string): string {
  return createHmac('sha256', SELF_FORWARD_TOKEN).update(receiveToken).digest('base64url');
}
