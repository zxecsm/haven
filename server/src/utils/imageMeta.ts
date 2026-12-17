import { createRequire } from 'node:module';
import { open } from 'node:fs/promises';

import { imageSize } from 'image-size';

import { sniffImageType } from './imageSniff.js';

const sharp = createRequire(import.meta.url)('sharp') as unknown as (
  input: Buffer,
  options?: { limitInputPixels?: number },
) => import('sharp').Sharp;

export interface ImageMeta {
  width: number;
  height: number;
  /** 统一成 jpg / png / webp 这类短格式名 */
  type: string;
}

/** 把部分客户端发送的非标准 JPEG MIME 归一化 */
export function normalizeImageMime(mime: string): string {
  const type = mime.split(';')[0]?.trim().toLowerCase() ?? '';
  if (type === 'image/jpg' || type === 'image/pjpeg') return 'image/jpeg';
  return type;
}

export interface DetectedImageFormat {
  /** 短格式名：jpg / png / webp / avif / gif / bmp */
  ext: string;
  mime: string;
}

const DETECTED_EXT_FORMATS: Record<string, { ext: string; mime: string }> = {
  jpeg: { ext: 'jpg', mime: 'image/jpeg' },
  jpg: { ext: 'jpg', mime: 'image/jpeg' },
  png: { ext: 'png', mime: 'image/png' },
  gif: { ext: 'gif', mime: 'image/gif' },
  webp: { ext: 'webp', mime: 'image/webp' },
  avif: { ext: 'avif', mime: 'image/avif' },
  bmp: { ext: 'bmp', mime: 'image/bmp' },
};

const DETECTED_FORMAT_EXT: Record<string, { ext: string; mime: string }> = {
  jpg: { ext: 'jpg', mime: 'image/jpeg' },
  png: { ext: 'png', mime: 'image/png' },
  gif: { ext: 'gif', mime: 'image/gif' },
  webp: { ext: 'webp', mime: 'image/webp' },
  avif: { ext: 'avif', mime: 'image/avif' },
  bmp: { ext: 'bmp', mime: 'image/bmp' },
};

/** 只按图片内容识别出的格式决定 MIME/扩展名，不信任客户端声明 */
export function formatFromDetectedType(type: string | undefined): DetectedImageFormat | null {
  const detected = (type ?? '').trim().toLowerCase();
  if (!detected) return null;
  return DETECTED_EXT_FORMATS[detected] ?? null;
}

/** 读取文件头部真实格式，用于按内容返回 MIME，避免共享 blob 的首次 MIME 污染 */
export async function detectImageFormatFromFile(path: string): Promise<DetectedImageFormat | null> {
  let handle;
  try {
    handle = await open(path, 'r');
    const buffer = Buffer.alloc(4096);
    const { bytesRead } = await handle.read(buffer, 0, buffer.length, 0);
    if (bytesRead <= 0) return null;
    const sniffed = sniffImageType(buffer.subarray(0, bytesRead));
    if (!sniffed) return null;
    return DETECTED_FORMAT_EXT[sniffed.ext] ?? null;
  } catch {
    return null;
  } finally {
    await handle?.close().catch(() => undefined);
  }
}

/**
 * 读取图片尺寸。
 * image-size 很轻量，但少数合法 JPEG 会误报 truncated；失败时用 sharp 兜底。
 */
export async function readImageMeta(buffer: Buffer): Promise<ImageMeta | null> {
  try {
    const dimensions = imageSize(buffer);
    if (dimensions.width && dimensions.height) {
      return {
        width: dimensions.width,
        height: dimensions.height,
        type: (dimensions.type ?? '').toLowerCase().replace('jpeg', 'jpg'),
      };
    }
  } catch {
    // 继续尝试 sharp
  }

  try {
    const metadata = await sharp(buffer, { limitInputPixels: 80_000_000 }).metadata();
    if (metadata.width && metadata.height) {
      return {
        width: metadata.width,
        height: metadata.height,
        type: (metadata.format ?? '').toLowerCase().replace('jpeg', 'jpg'),
      };
    }
  } catch {
    // 两种方式都失败，交给调用方返回业务错误
  }

  return null;
}
