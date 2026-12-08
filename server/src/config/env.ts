import { existsSync } from 'node:fs';
import { resolve } from 'node:path';

const nodeEnv = process.env.NODE_ENV ?? 'development';
const isProd = nodeEnv === 'production';

function parseNumber(value: string | undefined, fallback: number): number {
  const parsed = Number(value);
  return Number.isFinite(parsed) ? parsed : fallback;
}

/**
 * TRUST_PROXY 语义：
 * off -> false；1/proxy -> 1；true/all/on/yes -> 1；数字 -> N；其它按 IP/CIDR 列表处理
 */
export function parseTrustProxy(value: string | undefined): boolean | number | string {
  if (!value) return false;
  const normalized = value.trim().toLowerCase();
  if (['off', '0', 'false', 'no'].includes(normalized)) return false;
  if (['on', 'true', 'yes', 'all', '1', 'proxy'].includes(normalized)) return 1;
  if (/^\d+$/.test(normalized)) return Number(normalized);
  return value;
}

/**
 * Cookie 的 Secure 标记：
 * - 不配置时用 auto，按请求实际协议判断，HTTP 部署不会因为 Secure 被浏览器丢弃；
 * - 显式 true/false 时严格按配置走。
 */
function parseCookieSecure(value: string | undefined): boolean | 'auto' {
  if (value === undefined || value === '') return 'auto';
  const normalized = value.trim().toLowerCase();
  if (['1', 'true', 'on', 'yes'].includes(normalized)) return true;
  if (['0', 'false', 'off', 'no'].includes(normalized)) return false;
  return 'auto';
}

export const env = {
  nodeEnv,
  isProd,
  host: process.env.HOST ?? '::',
  port: parseNumber(process.env.PORT, 5555),
  dataDir: resolve(process.env.HAVEN_DATA_DIR ?? 'app_data'),
  publicDir: resolve(process.env.HAVEN_PUBLIC_DIR ?? 'public'),
  cookieSecure: parseCookieSecure(process.env.COOKIE_SECURE),
  trustProxy: parseTrustProxy(process.env.TRUST_PROXY),
  logLevel: process.env.LOG_LEVEL ?? (isProd ? 'info' : 'debug'),
  /** 页面是否允许触发服务重启；Docker 或显式开启时可用 */
  allowRestart: process.env.HAVEN_ALLOW_RESTART === '1' || existsSync('/.dockerenv'),
  adminPassword: process.env.HAVEN_ADMIN_PASSWORD ?? '',
} as const;
