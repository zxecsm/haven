import { randomBytes } from 'node:crypto';

/**
 * 每次进程重启都会重新生成：
 * - 请求头名称按实例随机，避免不同 Haven 实例互相识别成“自己转发给自己”；
 * - 请求头值同样随机，收信接口只忽略本实例自己发出的转发请求。
 */
export const SELF_FORWARD_HEADER = `x-haven-forward-${randomBytes(12).toString('hex')}`;
export const SELF_FORWARD_TOKEN = randomBytes(32).toString('base64url');
