const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;
/** 时钟轻微不同步的容差：刚创建的文件可能比浏览器时间晚几秒 */
const CLOCK_SKEW_TOLERANCE = 5 * MINUTE;

function pad(value: number): string {
  return String(value).padStart(2, '0');
}

/** 完整时间：YYYY-MM-DD HH:mm */
export function formatFullTime(ms: number): string {
  const date = new Date(ms);
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(
    date.getHours(),
  )}:${pad(date.getMinutes())}`;
}

/** 只到年月日：YYYY-MM-DD，列表里的时间列用它保持紧凑 */
export function formatDateOnly(ms: number): string {
  const date = new Date(ms);
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`;
}

/** 自然月差：不足一个整月时不计入 */
function monthsBetween(from: Date, to: Date): number {
  let months = (to.getFullYear() - from.getFullYear()) * 12 + (to.getMonth() - from.getMonth());
  if (to.getDate() < from.getDate()) months -= 1;
  return Math.max(0, months);
}

/**
 * 文件列表使用的人性化时间：
 * 刚刚 / N 分钟以前 / N 个小时以前 / N 天以前 / N 个月以前 / 年月日
 * 超过一年时只显示年月日，避免时分秒把时间列撑宽。
 * compact 为 true 时使用更短的写法（N 分钟前 / N 小时前 / N 天前 / N 个月前）。
 */
export function formatRelativeTime(ms: number, now = Date.now(), compact = false): string {
  if (!ms) return '—';

  const diff = now - ms;
  // 时钟轻微不同步时，刚创建的文件可能比浏览器时间晚一点，仍按「刚刚」显示
  if (diff < 0) {
    return -diff < CLOCK_SKEW_TOLERANCE ? '刚刚' : formatDateOnly(ms);
  }
  if (diff < MINUTE) return '刚刚';
  // compact 用于文件列表这类窄列，去掉「个」「以」让时间刚好放得下
  if (diff < HOUR) {
    return compact
      ? `${Math.floor(diff / MINUTE)} 分钟前`
      : `${Math.floor(diff / MINUTE)} 分钟以前`;
  }
  if (diff < DAY) {
    return compact ? `${Math.floor(diff / HOUR)} 小时前` : `${Math.floor(diff / HOUR)} 个小时以前`;
  }

  const months = monthsBetween(new Date(ms), new Date(now));
  if (months < 1) {
    return compact ? `${Math.floor(diff / DAY)} 天前` : `${Math.floor(diff / DAY)} 天以前`;
  }
  if (months < 12) return compact ? `${months} 个月前` : `${months} 个月以前`;
  return formatDateOnly(ms);
}
