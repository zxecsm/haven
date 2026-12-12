/**
 * LRC 解析：把音乐库里保存的歌词文本转换成 OpenSubsonic `structuredLyrics` 需要的行结构。
 *
 * Haven 的歌词约定与网页端一致（`web/src/api/music.ts` 的 `parseLyrics`）：
 * `[mm:ss.xx]` 时间标签，同一时间戳下的第一行是原文，其余行是翻译。
 * 没有时间标签的歌词当作纯文本返回，`synced: false`。
 */

export interface ParsedLyricLine {
  /** 起始时间，毫秒；只有同步歌词才有。 */
  start?: number;
  value: string;
}

export interface ParsedLyrics {
  synced: boolean;
  lines: ParsedLyricLine[];
}

const STAMP = /\[(\d{1,2}):(\d{2})(?:[.:](\d{1,3}))?\]/g;
const OFFSET = /\[offset:\s*([+-]?\d+)\s*\]/i;
const METADATA = /^\[[a-z]+:.*\]$/i;

function toMillis(minutes: string, seconds: string, fraction: string | undefined): number {
  const ms = Number((fraction ?? '0').padEnd(3, '0').slice(0, 3));
  return Number(minutes) * 60_000 + Number(seconds) * 1000 + ms;
}

/** 读取 `[offset:+/-ms]`，用于整体平移时间轴。 */
function readOffset(raw: string): number {
  const match = OFFSET.exec(raw);
  if (!match) return 0;
  const value = Number(match[1]);
  return Number.isFinite(value) ? value : 0;
}

export function parseLyrics(raw: string): ParsedLyrics {
  const offset = readOffset(raw);
  const groups = new Map<number, string[]>();
  const order: number[] = [];

  for (const line of raw.split('\n')) {
    STAMP.lastIndex = 0;
    const stamps: number[] = [];
    let match: RegExpExecArray | null;

    while ((match = STAMP.exec(line)) !== null) {
      stamps.push(toMillis(match[1] as string, match[2] as string, match[3]));
    }

    const text = line.replace(STAMP, '').trim();
    if (!text || stamps.length === 0) continue;

    for (const stamp of stamps) {
      const start = Math.max(0, stamp + offset);
      const group = groups.get(start);
      if (group) {
        group.push(text);
      } else {
        groups.set(start, [text]);
        order.push(start);
      }
    }
  }

  if (order.length > 0) {
    return {
      synced: true,
      lines: order
        .sort((a, b) => a - b)
        .map((start) => ({
          start,
          // 相同时间戳的多行是原文 + 翻译，合并成一行交给客户端展示。
          value: groups.get(start)!.join('\n'),
        })),
    };
  }

  return {
    synced: false,
    lines: raw
      .split('\n')
      .map((line) => line.trim())
      .filter((line) => line.length > 0 && !METADATA.test(line))
      .map((value) => ({ value })),
  };
}
