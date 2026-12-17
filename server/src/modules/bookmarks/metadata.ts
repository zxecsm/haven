import { parse } from 'node-html-parser';

import { AppError } from '../../utils/errors.js';
import { normalizeImageMime } from '../../utils/imageMeta.js';
import { sniffImageType } from '../../utils/imageSniff.js';
import { fetchBuffer, fetchText, parseSafeUrl } from '../../utils/net/ssrf.js';
import { libraryService } from '../library/service.js';

export const MAX_ICON_BYTES = 512 * 1024;
const MAX_PAGE_BYTES = 1024 * 1024;

/** 只抓 HTML 文档；XML/XHTML 是为了兼容用 XML 输出的页面 */
const HTML_CONTENT_TYPES = new Set([
  'text/html',
  'application/xhtml+xml',
  'application/xml',
  'text/xml',
]);

export interface PageMetadata {
  title: string;
  description: string;
  siteName: string;
  iconCandidates: string[];
}

function cleanText(value: string | undefined | null, max: number): string {
  return (value ?? '').replace(/\s+/g, ' ').trim().slice(0, max);
}

/** Content-Type 去掉 charset 并转小写，缺失时为空串 */
function normalizeContentType(value: string): string {
  return value.split(';')[0]?.trim().toLowerCase() ?? '';
}

/**
 * 正文是不是真的网页。
 * 只看前 4KB：站点把 JSON、纯文本或错误页标成 text/html 的情况很常见。
 */
function looksLikeHtml(text: string): boolean {
  return /<!doctype\s+html|<html[\s>]|<head[\s>]|<body[\s>]|<title[\s>]/i.test(
    text.slice(0, 4096),
  );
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

async function saveIcon(buffer: Buffer, contentType: string): Promise<string> {
  if (buffer.length === 0) throw AppError.badRequest('图标数据为空');
  if (buffer.length > MAX_ICON_BYTES) throw AppError.badRequest('图标不能超过 512KB');

  // Content-Type 和 URL 后缀都不可信：站点经常用 image/x-icon 返回 HTML 错误页，
  // 所以按文件头判断真实格式，认不出来就当它不是图片
  const sniffed = sniffImageType(buffer);
  if (!sniffed || sniffed.mime === 'image/svg+xml') {
    const declared = normalizeImageMime(contentType);
    throw AppError.badRequest(declared.startsWith('image/') ? '图标内容不是图片' : '不支持的图标格式');
  }

  const stored = await libraryService.storeBuffer(buffer, sniffed.mime);
  return stored.hash;
}

/** 保存自定义图标（上传、导入、站点抓取共用），格式一律按内容判断 */
export async function saveIconBuffer(buffer: Buffer, contentType = ''): Promise<string> {
  return saveIcon(buffer, contentType);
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
  /** 允许抓取内网地址（仅超级管理员） */
  allowPrivate?: boolean;
}

/**
 * 抓取站点信息 + favicon。
 * - 页面只接受 HTML：Content-Type 要对得上，正文也要真的像网页
 * - 页面响应限制 1MB，图标限制 512KB，超出直接放弃
 * - 所有请求（包括重定向和图标）都走 SSRF 安全请求
 * - 图标必须是真实图片（按文件头判断），落本地磁盘后按内容哈希去重
 */
export async function fetchSiteMetadata(
  rawUrl: string,
  options: FetchMetadataOptions = {},
): Promise<SiteMetadata> {
  const allowPrivate = options.allowPrivate === true;
  const url = parseSafeUrl(rawUrl, allowPrivate);
  const page = await fetchText(url.href, {
    maxBytes: MAX_PAGE_BYTES,
    timeoutMs: options.pageTimeoutMs ?? 9000,
    accept: 'text/html,application/xhtml+xml',
    allowPrivate,
  });

  const pageType = normalizeContentType(page.contentType);
  if (pageType && !HTML_CONTENT_TYPES.has(pageType)) {
    throw AppError.badRequest('目标不是网页');
  }
  if (!looksLikeHtml(page.text)) {
    throw AppError.badRequest('目标不是网页');
  }

  const meta = parsePageMetadata(page.text, page.finalUrl);

  let icon = '';
  const candidates = meta.iconCandidates.slice(0, options.maxIcons ?? 4);
  for (const candidate of candidates) {
    try {
      const safe = parseSafeUrl(candidate, allowPrivate);
      const image = await fetchBuffer(safe.href, {
        maxBytes: MAX_ICON_BYTES,
        timeoutMs: options.iconTimeoutMs ?? 6000,
        accept: 'image/*,*/*;q=0.8',
        allowPrivate,
      });
      icon = await saveIcon(image.buffer, image.contentType);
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
