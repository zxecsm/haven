/**
 * 当前浏览器的平台标签，用于「剪贴板（来自 xxx）」这类跨设备提示。
 * 音乐模块和剪贴板模块共用，避免两边各写一份。
 */
export function deviceLabel(): string {
  const platform =
    (navigator as Navigator & { userAgentData?: { platform?: string } }).userAgentData?.platform ??
    navigator.platform ??
    '';
  return `${platform || '浏览器'} 客户端`;
}
