/**
 * 搜索框同时充当地址栏：判断输入应该交给搜索引擎，还是直接当作网址打开。
 *
 * 规则尽量贴近浏览器地址栏：
 * - 带空白一律当搜索词（「vue 3 响应式」「上海 天气」）
 * - 显式写 http(s):// 的原样打开
 * - javascript: / data: / file: 等其它协议当搜索词，避免执行本地脚本
 * - localhost、IP、*.local 这类内网地址补 http://，公网域名补 https://
 */

export type AddressTarget = { kind: 'url'; url: string } | { kind: 'search'; query: string };

/** 这些后缀通常只在内网使用，默认走 http 而不是 https */
const LOCAL_SUFFIXES = [
  '.localhost',
  '.local',
  '.lan',
  '.internal',
  '.home.arpa',
  '.home',
  '.corp',
];

const EXPLICIT_HTTP = /^https?:/i;
const LOCALHOST = /^localhost(?::\d{1,5})?(?:[/?#].*)?$/i;
const IPV4 = /^\d{1,3}(?:\.\d{1,3}){3}(?::\d{1,5})?(?:[/?#].*)?$/;
const IPV6 = /^\[[0-9a-f:.]+\](?::\d{1,5})?(?:[/?#].*)?$/i;
const DOMAIN =
  /^(?:[\p{L}\p{N}_](?:[\p{L}\p{N}_-]*[\p{L}\p{N}_])?\.)+(?:[\p{L}]{2,}|xn--[a-z0-9-]+)(?::\d{1,5})?(?:[/?#].*)?$/u;

function toUrl(raw: string): string | null {
  try {
    const url = new URL(raw);
    if (url.protocol !== 'http:' && url.protocol !== 'https:') return null;
    if (!url.hostname) return null;
    // 带账号密码的地址会被浏览器显示成钓鱼样式，直接当搜索词
    if (url.username || url.password) return null;
    return url.href;
  } catch {
    return null;
  }
}

function isLocalHost(hostname: string): boolean {
  const host = hostname.toLowerCase();
  if (host === 'localhost' || host.endsWith('.localhost')) return true;
  if (host.startsWith('[')) return true; // IPv6 字面量
  if (/^\d{1,3}(?:\.\d{1,3}){3}$/.test(host)) return true;
  return LOCAL_SUFFIXES.some((suffix) => host.endsWith(suffix));
}

/** 输入内容的真实意图：打开网址，还是拿去做搜索 */
export function resolveAddress(raw: string): AddressTarget {
  const text = raw.trim();
  if (!text) return { kind: 'search', query: '' };
  // 地址栏本来就放不下超长网址，顺便挡住超长输入跑正则
  if (text.length > 2048) return { kind: 'search', query: text };
  if (/\s/.test(text)) return { kind: 'search', query: text };

  if (EXPLICIT_HTTP.test(text)) {
    const url = toUrl(text);
    return url ? { kind: 'url', url } : { kind: 'search', query: text };
  }

  // 注意「example.com:8080」也符合协议写法，所以先按主机 / IP 判断
  let candidate: string;
  if (LOCALHOST.test(text) || IPV4.test(text) || IPV6.test(text)) {
    candidate = `http://${text}`;
  } else if (DOMAIN.test(text)) {
    const hostname = text.split(/[/?#]/, 1)[0]!.replace(/:\d+$/, '');
    candidate = `${isLocalHost(hostname) ? 'http' : 'https'}://${text}`;
  } else {
    return { kind: 'search', query: text };
  }

  const url = toUrl(candidate);
  return url ? { kind: 'url', url } : { kind: 'search', query: text };
}

/** 展示用：去掉根路径的尾部斜杠，例如 https://example.com/ → https://example.com */
export function displayAddress(url: string): string {
  return url.replace(/^([a-z][a-z0-9+.-]*:\/\/[^/?#]+)\/$/i, '$1');
}
