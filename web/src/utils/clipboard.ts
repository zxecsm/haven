/** 剪贴板文本的 UTF-8 字节数，和服务端的上限计算保持一致 */
export function textBytes(text: string): number {
  return new TextEncoder().encode(text).length;
}

/** 读取系统剪贴板；浏览器不支持或未授权时抛出可展示的错误 */
export async function readClipboardText(): Promise<string> {
  if (!navigator.clipboard?.readText) {
    throw new Error('当前浏览器不支持读取系统剪贴板');
  }
  return (await navigator.clipboard.readText()) || '';
}

/**
 * 写入系统剪贴板。
 * 非安全上下文（局域网 HTTP）没有 navigator.clipboard，退回旧式的 textarea + execCommand。
 */
export async function writeClipboardText(text: string): Promise<void> {
  if (navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text);
      return;
    } catch {
      // 权限被拒时继续走兜底方案
    }
  }

  const area = document.createElement('textarea');
  area.value = text;
  area.setAttribute('readonly', '');
  area.style.cssText = 'position:fixed;top:-9999px;left:-9999px;opacity:0;';
  document.body.appendChild(area);
  area.select();
  area.setSelectionRange(0, area.value.length);

  let ok = false;
  try {
    ok = document.execCommand('copy');
  } finally {
    document.body.removeChild(area);
  }

  if (!ok) throw new Error('复制失败，请手动选择内容复制');
}
