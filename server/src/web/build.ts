import { createHash } from 'node:crypto';
import { readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';

import { env } from '../config/env.js';

export interface WebBuild {
  /** index.html 内容哈希，前后端据此判断前端构建是否变化 */
  id: string;
  html: string;
  mtimeMs: number;
  size: number;
}

const INDEX_FILE = 'index.html';
const WATCH_INTERVAL_MS = 10_000;

let cached: WebBuild | null = null;

function indexFile(): string {
  return join(env.publicDir, INDEX_FILE);
}

/**
 * 读取当前前端构建。
 * 每次调用先 stat，文件未变化时复用缓存；变化后立即重新读取，
 * 这样把新的 dist 热替换进挂载目录时，用户刷新也能拿到新的 index.html。
 */
export function currentWebBuild(): WebBuild | null {
  let mtimeMs = 0;
  let size = 0;
  try {
    const stat = statSync(indexFile());
    if (!stat.isFile()) {
      cached = null;
      return null;
    }
    mtimeMs = stat.mtimeMs;
    size = stat.size;
  } catch {
    cached = null;
    return null;
  }

  if (cached && cached.mtimeMs === mtimeMs && cached.size === size) return cached;

  try {
    const html = readFileSync(indexFile(), 'utf8');
    cached = {
      id: createHash('sha256').update(html).digest('hex').slice(0, 16),
      html,
      mtimeMs,
      size,
    };
    return cached;
  } catch {
    cached = null;
    return null;
  }
}

export function currentBuildId(): string | null {
  return currentWebBuild()?.id ?? null;
}

/**
 * 轮询检测前端构建变化；目录被热替换（未重启进程）时也能发现。
 * 返回停止函数。
 */
export function watchWebBuild(
  onChange: (build: WebBuild) => void,
  intervalMs = WATCH_INTERVAL_MS,
): () => void {
  let lastId = currentWebBuild()?.id ?? null;

  const timer = setInterval(() => {
    const build = currentWebBuild();
    if (!build || build.id === lastId) return;
    lastId = build.id;
    onChange(build);
  }, intervalMs);
  timer.unref();

  return () => clearInterval(timer);
}
