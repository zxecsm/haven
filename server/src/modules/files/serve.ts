import type { Response } from 'express';

import { sendProblem } from '../../middleware/error.js';
import { logger } from '../../utils/logger.js';
import { extensionOf, mimeOf } from './paths.js';

/**
 * 这些扩展名即使在预览里也强制下载：
 * 浏览器把它们当文档打开时会在站点同源执行脚本，等同于 XSS。
 */
const NEVER_INLINE_EXT = new Set([
  'html',
  'htm',
  'xhtml',
  'xht',
  'shtml',
  'xml',
  'xsl',
  'xslt',
  'js',
  'mjs',
  'cjs',
  'hta',
]);

/** 即使没有扩展名，声明的类型属于可执行文档时也不能内联 */
const DANGEROUS_MIME =
  /(?:text\/html|application\/xhtml|(?:application|text)\/(?:xml|javascript|ecmascript))/i;

export function canInline(name: string, mime?: string): boolean {
  if (NEVER_INLINE_EXT.has(extensionOf(name))) return false;
  if (mime && DANGEROUS_MIME.test(mime)) return false;
  return true;
}

/**
 * 统一的文件响应：
 * - HTML / SVG / XML / JS 等危险类型始终 attachment，避免在站点同源执行脚本
 * - 其它类型按调用方要求决定 inline / attachment
 * - 统一 nosniff，禁止浏览器内容嗅探
 */
export function sendFileResponse(
  res: Response,
  abs: string,
  name: string,
  options: {
    inline?: boolean;
    mime?: string;
    cacheControl?: string;
    acceptRanges?: boolean;
  } = {},
): void {
  const mime = options.mime || mimeOf(name);
  const inline = Boolean(options.inline) && canInline(name, mime);
  const filename = name || 'download';

  if (options.cacheControl) res.setHeader('Cache-Control', options.cacheControl);
  res.setHeader('X-Content-Type-Options', 'nosniff');
  res.type(mime);
  res.setHeader(
    'Content-Disposition',
    `${inline ? 'inline' : 'attachment'}; filename*=UTF-8''${encodeURIComponent(filename)}`,
  );
  // SVG 允许内联（文件管理里当图片预览），但用 sandbox 阻断直接打开时执行脚本。
  // 扩展名可能是伪装成 png，因此同时检查 mime。
  if (inline && (extensionOf(filename) === 'svg' || /image\/svg\+xml/i.test(mime))) {
    res.setHeader('Content-Security-Policy', 'sandbox');
  }

  res.sendFile(
    abs,
    { dotfiles: 'allow', ...(options.acceptRanges ? { acceptRanges: true } : {}) },
    (error) => {
      if (!error) return;
      if (res.headersSent) {
        logger.error(
          { err: error, path: abs, requestId: (res.req as { requestId?: string }).requestId },
          '文件流响应中断',
        );
        res.destroy();
        return;
      }
      const code = (error as NodeJS.ErrnoException).code;
      if (code === 'ENOENT' || code === 'ENOTDIR') {
        sendProblem(res, {
          title: '文件不存在',
          status: 404,
          detail: '文件不存在或已被删除',
          code: 'FILE_NOT_FOUND',
          requestId: (res.req as { requestId?: string }).requestId,
        });
        return;
      }
      logger.error(
        { err: error, path: abs, requestId: (res.req as { requestId?: string }).requestId },
        '文件发送失败',
      );
      sendProblem(res, {
        title: '文件发送失败',
        status: 500,
        code: 'FILE_SEND_FAILED',
        requestId: (res.req as { requestId?: string }).requestId,
      });
    },
  );
}
