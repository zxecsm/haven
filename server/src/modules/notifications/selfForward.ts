import { randomBytes } from 'node:crypto';

/** 每次进程重启都会重新生成，用于识别“自己转发给自己”的请求 */
export const SELF_FORWARD_HEADER = 'x-haven-forward-token';
export const SELF_FORWARD_TOKEN = randomBytes(32).toString('base64url');
