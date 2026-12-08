/** 音乐列表 / 卡片统一使用缩略图；播放器大封面和封面预览保留原图 */
export function musicCoverThumb(url: string | null | undefined, size = 256): string {
  if (!url) return '';
  try {
    const parsed = new URL(url, window.location.origin);
    parsed.searchParams.set('size', String(size));
    return `${parsed.pathname}${parsed.search}`;
  } catch {
    return url;
  }
}
