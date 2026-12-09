const AVATAR_THUMB_SIZE = 128;

/** 列表和聊天统一使用的头像缩略图地址 */
export function avatarThumb(url: string | null | undefined): string {
  if (!url) return '';
  try {
    const parsed = new URL(url, window.location.origin);
    parsed.searchParams.set('size', String(AVATAR_THUMB_SIZE));
    return `${parsed.pathname}${parsed.search}`;
  } catch {
    return url;
  }
}

/** 资料弹窗预览原图：去掉缩略图参数，显式请求原文件 */
export function avatarOriginal(url: string | null | undefined): string {
  if (!url) return '';
  try {
    const parsed = new URL(url, window.location.origin);
    parsed.searchParams.delete('size');
    parsed.searchParams.set('original', '1');
    return `${parsed.pathname}${parsed.search}`;
  } catch {
    return url;
  }
}
