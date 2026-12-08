import { parse } from 'node-html-parser';

import { AppError } from '../../utils/errors.js';
import { fetchBuffer, fetchText, parseSafeUrl } from '../../utils/net/ssrf.js';
import { libraryService } from '../library/service.js';

const MAX_ICON_BYTES = 512 * 1024;
const MAX_PAGE_BYTES = 1024 * 1024;

const CONTENT_TYPE_EXT: Record<string, string> = {
  'image/png': 'png',
  'image/jpeg': 'jpg',
  'image/jpg': 'jpg',
  'image/gif': 'gif',
  'image/webp': 'webp',
  'image/avif': 'avif',
  'image/svg+xml': 'svg',
  'image/x-icon': 'ico',
  'image/vnd.microsoft.icon': 'ico',
  'image/ico': 'ico',
};

const ALLOWED_EXT = new Set(['png', 'jpg', 'gif', 'webp', 'avif', 'svg', 'ico']);

export interface PageMetadata {
  title: string;
  description: string;
  siteName: string;
  iconCandidates: string[];
}

function cleanText(value: string | undefined | null, max: number): string {
  return (value ?? '').replace(/\s+/g, ' ').trim().slice(0, max);
}

function extFromUrl(url: string): string {
  try {
    const path = new URL(url).pathname.toLowerCase();
    const match = path.match(/\.([a-z0-9]+)$/);
    const ext = match?.[1] ?? '';
    return ext === 'jpeg' ? 'jpg' : ext;
  } catch {
    return '';
  }
}

function iconExtension(contentType: string, url: string): string {
  const type = contentType.split(';')[0]?.trim().toLowerCase() ?? '';
  const fromType = CONTENT_TYPE_EXT[type];
  if (fromType) return fromType;

  // 有些站点返回 application/octet-stream，按 URL 后缀兜底
  const fromUrl = extFromUrl(url);
  if (fromUrl && ALLOWED_EXT.has(fromUrl)) return fromUrl;

  return '';
}

/**
 * 从 HTML 提取标题、描述和候选图标。
 * 图标按 rel 类型和 sizes 打分，越大越优先。
 */
export function parsePageMetadata(html: string, baseUrl: URL): PageMetadata {
  const root = parse(html, { blockTextElements: { script: false, style: false } });

  let title = '';
  let description = '';
  let siteName = '';

  const titleTag = cleanText(root.querySelector('title')?.text, 200);
  title = titleTag;

  const icons: Array<{ href: string; score: number }> = [];

  for (const meta of root.querySelectorAll('meta')) {
    const key = (
      meta.getAttribute('property') ??
      meta.getAttribute('name') ??
      meta.getAttribute('itemprop') ??
      ''
    ).toLowerCase();
    const content = meta.getAttribute('content');
    if (!content) continue;

    if ((key === 'og:title' || key === 'twitter:title') && !title) {
      title = cleanText(content, 200);
    }
    if (key === 'og:description' || key === 'twitter:description' || key === 'description') {
      if (!description) description = cleanText(content, 500);
    }
    if (key === 'og:site_name') {
      siteName = cleanText(content, 100);
    }
  }

  for (const link of root.querySelectorAll('link')) {
    const rel = (link.getAttribute('rel') ?? '').toLowerCase();
    const href = link.getAttribute('href');
    if (!href || href.startsWith('data:')) continue;

    const isIcon =
      rel.includes('icon') ||
      rel === 'apple-touch-icon' ||
      rel === 'apple-touch-icon-precomposed' ||
      rel === 'mask-icon' ||
      rel === 'fluid-icon';
    if (!isIcon) continue;

    let score = 100;
    if (rel.includes('icon')) score += 1000;
    if (rel === 'apple-touch-icon' || rel === 'apple-touch-icon-precomposed') score += 2000;
    if (rel === 'fluid-icon') score += 1500;
    if (rel === 'mask-icon') score += 500;

    const sizes = link.getAttribute('sizes') ?? '';
    for (const size of sizes.split(/\s+/)) {
      const match = size.match(/^(\d+)x(\d+)$/);
      if (match) score += Number(match[1]) * Number(match[2]);
    }

    try {
      const resolved = new URL(href, baseUrl).href;
      if (!resolved.startsWith('http')) continue;
      icons.push({ href: resolved, score });
    } catch {
      // 忽略非法图标地址
    }
  }

  const seen = new Set<string>();
  const iconCandidates: string[] = [];
  for (const icon of icons.sort((a, b) => b.score - a.score)) {
    if (seen.has(icon.href)) continue;
    seen.add(icon.href);
    iconCandidates.push(icon.href);
  }

  // 兜底：/favicon.ico
  const fallback = new URL('/favicon.ico', baseUrl).href;
  if (!seen.has(fallback)) iconCandidates.push(fallback);

  return { title, description, siteName, iconCandidates };
}

async function saveIcon(buffer: Buffer, contentType: string, sourceUrl: string): Promise<string> {
  const ext = iconExtension(contentType, sourceUrl);
  if (!ext) throw AppError.badRequest('不支持的图标格式');

  const mime = contentType.split(';')[0]?.trim().toLowerCase().startsWith('image/')
    ? contentType.split(';')[0]!.trim().toLowerCase()
    : ext === 'jpg'
      ? 'image/jpeg'
      : `image/${ext}`;
  const stored = await libraryService.storeBuffer(buffer, mime);
  return stored.hash;
}

/** 保存用户上传的自定义图标 */
export async function saveIconBuffer(
  buffer: Buffer,
  contentType: string,
  sourceUrl = '',
): Promise<string> {
  return saveIcon(buffer, contentType, sourceUrl);
}

export interface SiteMetadata {
  url: string;
  title: string;
  description: string;
  siteName: string;
  icon: string;
}

export interface FetchMetadataOptions {
  pageTimeoutMs?: number;
  iconTimeoutMs?: number;
  maxIcons?: number;
}

/**
 * 抓取站点信息 + favicon。
 * - 页面响应限制 1MB，图标限制 512KB
 * - 所有请求（包括重定向和图标）都走 SSRF 安全请求
 * - 图标落本地磁盘，按内容哈希去重
 */
export async function fetchSiteMetadata(
  rawUrl: string,
  options: FetchMetadataOptions = {},
): Promise<SiteMetadata> {
  const url = parseSafeUrl(rawUrl);
  const page = await fetchText(url.href, {
    maxBytes: MAX_PAGE_BYTES,
    timeoutMs: options.pageTimeoutMs ?? 9000,
    accept: 'text/html,application/xhtml+xml',
  });

  const contentType = page.contentType;
  if (contentType && !contentType.includes('html') && !contentType.includes('xml')) {
    throw AppError.badRequest('目标不是网页');
  }

  const meta = parsePageMetadata(page.text, page.finalUrl);

  let icon = '';
  const candidates = meta.iconCandidates.slice(0, options.maxIcons ?? 4);
  for (const candidate of candidates) {
    try {
      const safe = parseSafeUrl(candidate);
      const image = await fetchBuffer(safe.href, {
        maxBytes: MAX_ICON_BYTES,
        timeoutMs: options.iconTimeoutMs ?? 6000,
        accept: 'image/*,*/*;q=0.8',
      });
      icon = await saveIcon(image.buffer, image.contentType, safe.href);
      break;
    } catch {
      // 某个图标失败就换下一个候选
    }
  }

  return {
    url: page.finalUrl.href,
    title: cleanText(meta.title, 200) || page.finalUrl.hostname,
    description: cleanText(meta.description, 500),
    siteName: cleanText(meta.siteName, 100),
    icon,
  };
}
