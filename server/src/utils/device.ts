/**
 * 把原始 User-Agent 归纳成「系统 · 客户端」的简短标签，用于访问日志。
 * 只做常见客户端的粗粒度识别，不追求版本号；识别不出来时回退到通用名称。
 */

/** 命令行工具 / 第三方 Subsonic 客户端：这些 UA 没有「系统 · 浏览器」结构 */
const TOOLS: Array<[RegExp, string]> = [
  [/^curl\//i, 'curl'],
  [/^wget\//i, 'Wget'],
  [/python-requests|python-urllib|aiohttp/i, 'Python'],
  [/^node(-fetch)?\b|^undici\b/i, 'Node'],
  [/^go-http-client\b/i, 'Go'],
  [/^dsub\b/i, 'DSub'],
  [/symfonium/i, 'Symfonium'],
  [/feishin/i, 'Feishin'],
  [/sonixd/i, 'Sonixd'],
  [/^okhttp\b/i, 'okhttp'],
  [/^postmanruntime\b/i, 'Postman'],
  [/^insomnia\b/i, 'Insomnia'],
];

const BOT = /bot\b|crawler|spider|crawling|slurp|preview|facebookexternalhit/i;

function detectOs(ua: string): string {
  // Android 的 UA 里同时带 "Linux"，iOS 的 UA 里同时带 "like Mac OS X"，必须先判断
  if (/Windows/.test(ua)) return 'Windows';
  if (/Android/.test(ua)) return 'Android';
  if (/iPhone|iPad|iPod/.test(ua)) return 'iOS';
  if (/CrOS/.test(ua)) return 'ChromeOS';
  if (/Mac OS X|Macintosh/.test(ua)) return 'macOS';
  if (/Linux/.test(ua)) return 'Linux';
  return '未知系统';
}

function detectClient(ua: string): string {
  // Edge / Opera 的 UA 里也带 Chrome，必须排在前面
  if (/Edg\//.test(ua)) return 'Edge';
  if (/OPR\/|Opera/.test(ua)) return 'Opera';
  if (/Chrome\/|CriOS\//.test(ua)) return 'Chrome';
  if (/Firefox\/|FxiOS\//.test(ua)) return 'Firefox';
  if (/Safari\//.test(ua)) return 'Safari';
  if (/MSIE |Trident\//.test(ua)) return 'IE';
  return '浏览器';
}

export function describeDevice(userAgent: string): string {
  const ua = userAgent.trim();
  if (!ua) return '未知设备';

  for (const [pattern, label] of TOOLS) {
    if (pattern.test(ua)) return label;
  }
  if (BOT.test(ua)) return '爬虫 / 脚本';

  return `${detectOs(ua)} · ${detectClient(ua)}`;
}

export interface ClientDeviceInfo {
  browser: string;
  os: string;
  mobile: boolean;
  /** 「浏览器 · 系统」，与登录设备列表的展示保持一致 */
  label: string;
}

/** 浏览器/系统维度的登录设备描述，用于登录会话列表和登录提醒 */
export function describeClientDevice(userAgent: string): ClientDeviceInfo {
  const ua = userAgent.trim();
  const browser = /MicroMessenger/i.test(ua)
    ? '微信'
    : /Edg\//i.test(ua)
      ? 'Edge'
      : /OPR\//i.test(ua)
        ? 'Opera'
        : /Firefox\//i.test(ua)
          ? 'Firefox'
          : /Chrome\/|CriOS\//i.test(ua)
            ? 'Chrome'
            : /Safari\//i.test(ua)
              ? 'Safari'
              : '未知浏览器';

  const mobile = /Android|iPhone|iPad|iPod|Mobile/i.test(ua);
  const os = ua ? detectOs(ua) : '未知系统';
  return { browser, os, mobile, label: `${browser} · ${os}` };
}
