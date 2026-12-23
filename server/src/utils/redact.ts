const SENSITIVE_QUERY =
  /^(key|token|password|passcode|code|secret|api[_-]?key|access_token|p|t|s|salt)$/i;

/** 分享 token、收信 token 和内容寻址附件/图标哈希不能作为日志中的访问线索 */
const SENSITIVE_PATH = [
  /^(\/s\/)[^/]+/,
  /^(\/api\/public\/shares\/)[^/]+/,
  /^(\/api\/s\/)[^/]+/,
  /^(\/api\/chat\/(?:file|thumb|avatar)\/)[^/]+/,
  /^(\/api\/bookmarks\/icons\/)[^/]+/,
  /^(\/api\/search\/icons\/)[^/]+/,
];

/** 把 URL 中可能出现在日志里的敏感查询参数和路径 token 替换成 [redacted] */
export function redactUrl(raw: string | undefined): string {
  if (!raw) return raw ?? '';
  try {
    const url = new URL(raw, 'http://localhost');
    let changed = false;

    let pathname = url.pathname;
    for (const pattern of SENSITIVE_PATH) {
      const next = pathname.replace(pattern, '$1[redacted]');
      if (next !== pathname) {
        pathname = next;
        changed = true;
      }
    }

    for (const name of [...url.searchParams.keys()]) {
      if (SENSITIVE_QUERY.test(name)) {
        url.searchParams.set(name, 'redacted');
        changed = true;
      }
    }
    if (!changed) return raw;
    return `${pathname}${url.search}${url.hash}`;
  } catch {
    return raw;
  }
}

/** 复制对象并脱敏敏感键（用于 query / params） */
export function redactRecord(record: unknown): unknown {
  if (!record || typeof record !== 'object' || Array.isArray(record)) return record;
  const copy: Record<string, unknown> = {};
  for (const [name, value] of Object.entries(record as Record<string, unknown>)) {
    copy[name] = SENSITIVE_QUERY.test(name) ? 'redacted' : value;
  }
  return copy;
}
