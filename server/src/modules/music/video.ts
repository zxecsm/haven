import { open } from 'node:fs/promises';

import { getConfig } from '../../config/index.js';
import { AppError } from '../../utils/errors.js';

const VIDEO_EXT = new Set(['mp4', 'm4v', 'webm']);
const VIDEO_MIME = new Set(['video/mp4', 'video/x-m4v', 'video/webm']);

/** MV 上限跟随动态配置 */
export function musicVideoLimit(): number {
  return getConfig().uploads.musicVideo;
}

function formatMb(value: number): string {
  if (value >= 1024 * 1024 * 1024) {
    const gb = value / (1024 * 1024 * 1024);
    return `${Number.isInteger(gb) ? gb : gb.toFixed(1)}GB`;
  }
  const mb = value / (1024 * 1024);
  return `${Number.isInteger(mb) ? mb : mb.toFixed(1)}MB`;
}

export function assertMusicVideoSize(size: number): void {
  if (!Number.isInteger(size) || size <= 0) {
    throw AppError.badRequest('MV 文件大小不正确');
  }
  if (size > musicVideoLimit()) {
    throw AppError.badRequest(`MV 不能超过 ${formatMb(musicVideoLimit())}`);
  }
}

/** 只允许浏览器普遍支持的 MP4 / WebM 容器 */
export function normalizeMusicVideoMeta(
  filename: string,
  rawMime: string,
): { name: string; mime: string } {
  const name = filename.trim().slice(0, 255);
  const ext = name.split('.').pop()?.toLowerCase() ?? '';
  if (!VIDEO_EXT.has(ext)) {
    throw AppError.badRequest('MV 只支持 MP4 / WebM 格式');
  }

  const declared = (rawMime ?? '').split(';')[0]?.trim().toLowerCase() ?? '';
  if (declared && !VIDEO_MIME.has(declared)) {
    throw AppError.badRequest('MV 只支持 MP4 / WebM 格式');
  }

  const expected = ext === 'webm' ? 'video/webm' : 'video/mp4';
  if (declared && (declared === 'video/webm') !== (expected === 'video/webm')) {
    throw AppError.badRequest('MV 扩展名与文件类型不一致');
  }

  return { name, mime: expected };
}

/**
 * 客户端 MIME 可以伪造，完成上传时再按文件头确认容器。
 * MP4 要求 ftyp box；WebM 要求 EBML 头且 DocType 为 webm，而不是普通 mkv。
 */
export async function detectMusicVideoMime(path: string): Promise<string> {
  const handle = await open(path, 'r');
  try {
    const buffer = Buffer.alloc(128);
    const { bytesRead } = await handle.read(buffer, 0, buffer.length, 0);

    if (bytesRead >= 12 && buffer.toString('ascii', 4, 8) === 'ftyp') {
      const brand = buffer.toString('ascii', 8, 12).trim().toLowerCase();
      if (brand === 'qt') {
        throw AppError.badRequest('不支持 QuickTime(.mov) 容器，请转换为 MP4');
      }
      return 'video/mp4';
    }

    if (
      bytesRead >= 4 &&
      buffer[0] === 0x1a &&
      buffer[1] === 0x45 &&
      buffer[2] === 0xdf &&
      buffer[3] === 0xa3
    ) {
      const head = buffer.toString('latin1').toLowerCase();
      if (!head.includes('webm')) {
        throw AppError.badRequest('暂不支持 MKV，请使用 WebM 容器');
      }
      return 'video/webm';
    }
  } finally {
    await handle.close();
  }

  throw AppError.badRequest('无法识别的 MV 格式，请使用 MP4 / WebM');
}
