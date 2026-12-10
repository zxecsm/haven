import { reactive } from 'vue';

/**
 * 本次会话里加载失败的图片地址。
 *
 * 同一张图片可能同时出现在列表、播放器和详情里，记录一次失败可以让所有位置
 * 立刻切换到备用占位，既不会反复请求同一张坏图，也不会到处闪浏览器默认的破图图标。
 * 图片地址变化（重新上传、换成别的文件）时会用新地址重新尝试。
 */
const failedImages = reactive(new Set<string>());

/** 图片是否已经确认加载失败 */
export function imageFailed(url: string | null | undefined): boolean {
  if (!url) return false;
  return failedImages.has(url);
}

/** 标记图片加载失败 */
export function markImageFailed(url: string | null | undefined): void {
  if (!url) return;
  failedImages.add(url);
}

/** 图片恢复可用时清除失败记录（例如重新上传同地址的封面） */
export function forgetImageFailure(url: string | null | undefined): void {
  if (!url) return;
  failedImages.delete(url);
}
