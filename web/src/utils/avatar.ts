const CHAT_AVATAR_SIZE = 128;

/** 聊天内统一使用的头像缩略图地址 */
export function avatarThumb(url: string | null | undefined, size = CHAT_AVATAR_SIZE): string {
  if (!url) return '';
  try {
    const parsed = new URL(url, window.location.origin);
    parsed.searchParams.set('size', String(size));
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
