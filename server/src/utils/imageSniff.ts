/**
 * 按文件头判断图片真实格式。
 *
 * 只信内容，不信 Content-Type 和 URL 后缀：很多站点在 `/favicon.ico` 上返回一张
 * HTML 错误页，却带着 `image/x-icon`；也有站点把 SVG/HTML 声明成 `image/png`。
 * 抓取图标前必须确认它真是一张图片，否则会把 HTML 当图片存进文件库、再以图片
 * 类型发回浏览器。
 */

export interface SniffedImage {
  /** 规范化的 MIME，可直接写进响应头 */
  mime: string;
  /** 短格式名：png / jpg / gif / webp / avif / ico / bmp / svg */
  ext: string;
}

/** SVG 是文本格式，只需要看开头一小段 */
const TEXT_HEAD_BYTES = 4096;

function hasBytes(buffer: Buffer, bytes: number[], offset = 0): boolean {
  if (buffer.length < offset + bytes.length) return false;
  for (let i = 0; i < bytes.length; i += 1) {
    if (buffer[offset + i] !== bytes[i]) return false;
  }
  return true;
}

function asciiAt(buffer: Buffer, offset: number, length: number): string {
  if (buffer.length < offset + length) return '';
  return buffer.subarray(offset, offset + length).toString('latin1');
}

/** SVG 偶尔带 BOM、XML 声明或注释，但根元素必须还是 <svg> */
function looksLikeSvg(buffer: Buffer): boolean {
  const head = buffer.subarray(0, TEXT_HEAD_BYTES).toString('utf8').replace(/^\uFEFF/, '');
  if (!head.trimStart().startsWith('<')) return false;

  const svgAt = head.search(/<svg[\s>]/i);
  return svgAt >= 0 && svgAt < TEXT_HEAD_BYTES;
}

/**
 * 识别图片格式，认不出来返回 null（调用方按“不是图片”处理）。
 * 只覆盖图标、头像这类实际会用到的格式，TIFF/HEIC 之类不认。
 */
export function sniffImageType(buffer: Buffer): SniffedImage | null {
  if (buffer.length < 4) return null;

  // PNG
  if (hasBytes(buffer, [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a])) {
    return { mime: 'image/png', ext: 'png' };
  }

  // JPEG
  if (hasBytes(buffer, [0xff, 0xd8, 0xff])) {
    return { mime: 'image/jpeg', ext: 'jpg' };
  }

  // GIF87a / GIF89a
  if (asciiAt(buffer, 0, 6) === 'GIF87a' || asciiAt(buffer, 0, 6) === 'GIF89a') {
    return { mime: 'image/gif', ext: 'gif' };
  }

  // WebP: RIFF....WEBP
  if (asciiAt(buffer, 0, 4) === 'RIFF' && asciiAt(buffer, 8, 4) === 'WEBP') {
    return { mime: 'image/webp', ext: 'webp' };
  }

  // AVIF / AVIS: ....ftypavif
  if (asciiAt(buffer, 4, 4) === 'ftyp') {
    const brand = asciiAt(buffer, 8, 4);
    if (brand === 'avif' || brand === 'avis') return { mime: 'image/avif', ext: 'avif' };
  }

  // ICO / CUR
  if (hasBytes(buffer, [0x00, 0x00, 0x01, 0x00])) {
    return { mime: 'image/x-icon', ext: 'ico' };
  }
  if (hasBytes(buffer, [0x00, 0x00, 0x02, 0x00])) {
    return { mime: 'image/x-icon', ext: 'ico' };
  }

  // BMP
  if (asciiAt(buffer, 0, 2) === 'BM') {
    return { mime: 'image/bmp', ext: 'bmp' };
  }

  if (looksLikeSvg(buffer)) return { mime: 'image/svg+xml', ext: 'svg' };

  return null;
}
