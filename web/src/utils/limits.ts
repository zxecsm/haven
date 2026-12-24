const KB = 1024;
const MB = 1024 * KB;
const GB = 1024 * MB;

function trimNumber(value: number): string {
  return String(Number(value.toFixed(2)));
}

/** 将服务端返回的字节上限格式化为精简的容量文案，例如 5 MB / 512 KB */
export function formatLimitSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B';
  if (bytes >= GB) return `${trimNumber(bytes / GB)} GB`;
  if (bytes >= MB) return `${trimNumber(bytes / MB)} MB`;
  return `${Math.max(1, Math.round(bytes / KB))} KB`;
}
