import dns from 'node:dns';
import http from 'node:http';
import https from 'node:https';
import net from 'node:net';
import zlib from 'node:zlib';
import type { Readable } from 'node:stream';

import { AppError } from '../../utils/errors.js';

/**
 * SSRF 防护。
 *
 * 关键点：不仅校验第一次请求的 URL，还要在 **建立连接时** 用 safeLookup 校验 DNS 结果，
 * 并且每一跳重定向都重新校验。这样能防住 DNS rebinding 和 302 跳内网的组合攻击。
 */

const blockList = new net.BlockList();

const IPV4_BLOCKS: Array<[string, number]> = [
  ['0.0.0.0', 8],
  ['10.0.0.0', 8],
  ['100.64.0.0', 10], // CGNAT
  ['127.0.0.0', 8],
  ['169.254.0.0', 16], // 链路本地 / 云元数据
  ['172.16.0.0', 12],
  ['192.0.0.0', 24],
  ['192.0.2.0', 24],
  ['192.88.99.0', 24],
  ['192.168.0.0', 16],
  ['198.18.0.0', 15],
  ['198.51.100.0', 24],
  ['203.0.113.0', 24],
  ['224.0.0.0', 4],
  ['240.0.0.0', 4],
  ['255.255.255.255', 32],
];

const IPV6_BLOCKS: Array<[string, number]> = [
  ['::', 128],
  ['::1', 128],
  ['64:ff9b::', 96], // NAT64
  ['100::', 64],
  ['2001::', 32], // Teredo
  ['2001:10::', 28],
  ['2001:20::', 28],
  ['2001:db8::', 32],
  ['2002::', 16],
  ['fc00::', 7],
  ['fe80::', 10],
  ['ff00::', 8],
];

for (const [address, prefix] of IPV4_BLOCKS) blockList.addSubnet(address, prefix, 'ipv4');
for (const [address, prefix] of IPV6_BLOCKS) blockList.addSubnet(address, prefix, 'ipv6');

function stripIp(ip: string): string {
  return ip
    .trim()
    .replace(/^\[|\]$/g, '')
    .replace(/%.*$/, '');
}

/** 统一 IPv4/IPv6 写法，处理 IPv4-mapped IPv6 */
function normalizeIp(ip: string): { address: string; family: 'ipv4' | 'ipv6' } | null {
  const address = stripIp(ip);
  const family = net.isIP(address);
  if (family === 0) return null;

  if (family === 6) {
    const dotted = address.match(/^::ffff:(\d{1,3}(?:\.\d{1,3}){3})$/i);
    if (dotted) return { address: dotted[1] as string, family: 'ipv4' };

    const hex = address.match(/^::ffff:([0-9a-f]{1,4}):([0-9a-f]{1,4})$/i);
    if (hex) {
      const hi = Number.parseInt(hex[1] as string, 16);
      const lo = Number.parseInt(hex[2] as string, 16);
      return {
        address: `${(hi >> 8) & 255}.${hi & 255}.${(lo >> 8) & 255}.${lo & 255}`,
        family: 'ipv4',
      };
    }
  }

  return { address, family: family === 6 ? 'ipv6' : 'ipv4' };
}

/** 是否是禁止访问的地址（内网、回环、链路本地、保留、组播等） */
export function isBlockedIp(ip: string): boolean {
  const normalized = normalizeIp(ip);
  if (!normalized) return true;
  return blockList.check(normalized.address, normalized.family);
}

/**
 * 建立连接时使用的判断：测试环境允许回环地址，便于用本地 HTTP 服务器验证转发；
 * 生产环境仍然严格拦截。对外的 isBlockedIp 保持严格语义，避免测试里出现双标准。
 * allowPrivate=true 时不做网段限制（仅超级管理员的服务端抓取使用）。
 */
function isBlockedForConnection(ip: string, allowPrivate = false): boolean {
  const normalized = normalizeIp(ip);
  if (!normalized) return true;
  if (allowPrivate) return false;

  if (process.env.NODE_ENV === 'test') {
    if (normalized.family === 'ipv4' && normalized.address.startsWith('127.')) return false;
    if (normalized.family === 'ipv6' && normalized.address === '::1') return false;
  }

  return blockList.check(normalized.address, normalized.family);
}

function ssrfError(message = '目标地址不允许访问'): Error {
  const error = new Error(message);
  (error as { code?: string }).code = 'ESSRF';
  return error;
}

/**
 * 自定义 DNS lookup：连接时解析并校验 IP。
 * - 只要解析结果里出现一个内网地址就拒绝（避免轮询混入）
 * - IP 字面量也在这里拦截，因为 Node 会跳过 lookup
 */
export function safeLookup(
  hostname: string,
  options: dns.LookupOptions,
  callback: (
    error: NodeJS.ErrnoException | null,
    address: string | dns.LookupAddress[],
    family?: number,
  ) => void,
  allowPrivate = false,
): void {
  const host = stripIp(hostname);
  const literal = net.isIP(host);

  if (literal) {
    if (isBlockedForConnection(host, allowPrivate)) {
      callback(ssrfError() as NodeJS.ErrnoException, '');
      return;
    }
    callback(null, host, literal);
    return;
  }

  dns.lookup(host, { all: true, family: options?.family ?? 0 }, (error, addresses) => {
    if (error) {
      callback(error, '');
      return;
    }

    const list = Array.isArray(addresses) ? addresses : [];
    if (list.length === 0) {
      callback(ssrfError('目标地址无法解析') as NodeJS.ErrnoException, '');
      return;
    }

    for (const item of list) {
      if (isBlockedForConnection(item.address, allowPrivate)) {
        callback(ssrfError() as NodeJS.ErrnoException, '');
        return;
      }
    }

    if (options?.all) {
      callback(null, list);
      return;
    }

    const first = list[0] as dns.LookupAddress;
    callback(null, first.address, first.family);
  });
}

/**
 * 校验并规范化 URL：只允许 http/https、不允许带账号密码。
 * blockPrivate=true 时额外拦截内网 IP（用于服务端抓取）；仅保存书签链接时不需要。
 * allowPrivate=true 时跳过内网拦截（只给超级管理员用）。
 */
export function parseHttpUrl(raw: string, blockPrivate = false, allowPrivate = false): URL {
  let url: URL;
  try {
    url = new URL(String(raw).trim());
  } catch {
    throw AppError.badRequest('URL 格式不正确');
  }

  if (url.protocol !== 'http:' && url.protocol !== 'https:') {
    throw AppError.badRequest('只支持 http/https 地址');
  }
  if (url.username || url.password) {
    throw AppError.badRequest('URL 不能包含账号密码');
  }
  if (!url.hostname) throw AppError.badRequest('URL 缺少主机名');

  const host = stripIp(url.hostname);
  if (blockPrivate && !allowPrivate) {
    if (host.toLowerCase() === 'localhost' || host.toLowerCase().endsWith('.localhost')) {
      if (process.env.NODE_ENV !== 'test') {
        throw AppError.badRequest('目标地址不允许访问');
      }
    }
    if (net.isIP(host) && isBlockedForConnection(host)) {
      throw AppError.badRequest('目标地址不允许访问');
    }
  }

  return url;
}

/** 抓取外部资源前使用：默认拦截内网 / 回环 / 元数据地址，allowPrivate 仅供超级管理员 */
export function parseSafeUrl(raw: string, allowPrivate = false): URL {
  return parseHttpUrl(raw, true, allowPrivate);
}

interface SafeRequestOptions {
  maxBytes?: number;
  timeoutMs?: number;
  headers?: Record<string, string>;
  maxRedirects?: number;
  accept?: string;
  /** 请求方法，默认 GET */
  method?: string;
  /** 请求体；GET/HEAD 会忽略 */
  body?: string | Buffer;
  /** 为 true 时 4xx/5xx 不抛错，交给调用方读取状态和响应体 */
  allowErrorStatus?: boolean;
  /** 为 true 时允许请求内网地址（仅超级管理员的服务端抓取） */
  allowPrivate?: boolean;
}

interface SafeResponse {
  stream: Readable;
  statusCode: number;
  headers: http.IncomingHttpHeaders;
  finalUrl: URL;
}

function decompress(response: http.IncomingMessage): Readable {
  const encoding = String(response.headers['content-encoding'] ?? '').toLowerCase();

  if (encoding.includes('br')) return response.pipe(zlib.createBrotliDecompress());
  if (encoding.includes('gzip')) return response.pipe(zlib.createGunzip());
  if (encoding.includes('deflate')) return response.pipe(zlib.createInflate());
  return response;
}

function requestOnce(url: URL, options: SafeRequestOptions): Promise<http.IncomingMessage> {
  return new Promise((resolve, reject) => {
    const client = url.protocol === 'https:' ? https : http;
    const timeout = options.timeoutMs ?? 8000;
    const method = (options.method ?? 'GET').toUpperCase();
    const allowPrivate = options.allowPrivate === true;
    const hasBody = options.body !== undefined && method !== 'GET' && method !== 'HEAD';
    const headers: Record<string, string> = {
      'user-agent': 'Mozilla/5.0 (compatible; haven-bot/2.0; +https://github.com/)',
      accept: options.accept ?? 'text/html,application/xhtml+xml',
      'accept-language': 'zh-CN,zh;q=0.9,en;q=0.5',
      'accept-encoding': 'identity',
      ...options.headers,
    };
    if (
      hasBody &&
      !Object.keys(headers).some(
        (key) =>
          key.toLowerCase() === 'content-length' || key.toLowerCase() === 'transfer-encoding',
      )
    ) {
      headers['content-length'] = String(Buffer.byteLength(options.body as string | Buffer));
    }

    const request = client.request(
      {
        protocol: url.protocol,
        hostname: url.hostname,
        port: url.port || undefined,
        path: `${url.pathname}${url.search}`,
        method,
        // 连接时用安全 lookup 校验真实 IP，防 DNS rebinding
        lookup: ((
          host: string,
          lookupOptions: dns.LookupOptions,
          callback: Parameters<typeof safeLookup>[2],
        ) =>
          safeLookup(host, lookupOptions, callback, allowPrivate)) as unknown as net.LookupFunction,
        headers,
      },
      resolve,
    );

    request.setTimeout(timeout, () => {
      request.destroy(ssrfError('请求超时'));
    });
    request.on('error', (error) => {
      reject(
        (error as { code?: string }).code === 'ESSRF' ? AppError.badRequest(error.message) : error,
      );
    });
    request.end(hasBody ? options.body : undefined);
  });
}

/** 安全请求：逐跳校验重定向，返回解压后的流和最终 URL */
export async function safeRequest(
  rawUrl: string,
  options: SafeRequestOptions = {},
): Promise<SafeResponse> {
  let url = parseSafeUrl(rawUrl, options.allowPrivate === true);
  const maxRedirects = options.maxRedirects ?? 5;
  let method = (options.method ?? 'GET').toUpperCase();
  let body = options.body;

  for (let hop = 0; hop <= maxRedirects; hop += 1) {
    const response = await requestOnce(url, { ...options, method, body });
    const status = response.statusCode ?? 0;

    if ([301, 302, 303, 307, 308].includes(status) && response.headers.location) {
      response.resume();
      url = parseSafeUrl(
        new URL(response.headers.location, url).href,
        options.allowPrivate === true,
      );
      // 与 fetch 保持一致：301/302/303 改为 GET 且丢弃请求体，307/308 保留
      if ([301, 302, 303].includes(status)) {
        method = 'GET';
        body = undefined;
      }
      continue;
    }

    if (status >= 400 && !options.allowErrorStatus) {
      response.resume();
      throw AppError.badRequest(`目标站点返回 ${status}`);
    }

    return {
      stream: decompress(response),
      statusCode: status,
      headers: response.headers,
      finalUrl: url,
    };
  }

  throw AppError.badRequest('重定向次数过多');
}

/** 读取有限大小的响应体 */
export async function fetchBuffer(
  rawUrl: string,
  options: SafeRequestOptions = {},
): Promise<{ buffer: Buffer; contentType: string; finalUrl: URL }> {
  const maxBytes = options.maxBytes ?? 1024 * 1024;
  const response = await safeRequest(rawUrl, options);
  const contentType = String(response.headers['content-type'] ?? '').toLowerCase();

  // 对方已经声明了长度就直接拒绝，不用先下 1MB 再截断
  const declared = Number(response.headers['content-length'] ?? '');
  if (Number.isFinite(declared) && declared > maxBytes) {
    response.stream.destroy();
    throw AppError.badRequest('目标页面过大');
  }

  const chunks: Buffer[] = [];
  let total = 0;

  for await (const chunk of response.stream) {
    const buffer = Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk as Uint8Array);
    total += buffer.length;
    if (total > maxBytes) {
      response.stream.destroy();
      throw AppError.badRequest('目标页面过大');
    }
    chunks.push(buffer);
  }

  return { buffer: Buffer.concat(chunks), contentType, finalUrl: response.finalUrl };
}

export async function fetchText(
  rawUrl: string,
  options: SafeRequestOptions = {},
): Promise<{ text: string; contentType: string; finalUrl: URL }> {
  const result = await fetchBuffer(rawUrl, {
    ...options,
    maxBytes: options.maxBytes ?? 1024 * 1024,
  });
  return {
    text: result.buffer.toString('utf8'),
    contentType: result.contentType,
    finalUrl: result.finalUrl,
  };
}
