/**
 * Subsonic 把参数同时放在 query 和 form body 里，而且 `id` / `songId` /
 * `songIndexToRemove` 这类参数可以重复出现。这里统一收集成一个大小写不敏感的
 * 多值容器，路由只从这里取值。
 */
export class SubsonicParams {
  private readonly values = new Map<string, string[]>();

  constructor(...sources: unknown[]) {
    for (const source of sources) this.add(source);
  }

  private add(source: unknown): void {
    if (!source || typeof source !== 'object' || Array.isArray(source)) return;

    for (const [rawKey, rawValue] of Object.entries(source as Record<string, unknown>)) {
      const key = rawKey.toLowerCase();
      const list = this.values.get(key) ?? [];

      if (Array.isArray(rawValue)) {
        for (const value of rawValue) {
          if (typeof value === 'string') list.push(value);
          else if (typeof value === 'number' || typeof value === 'boolean')
            list.push(String(value));
        }
      } else if (typeof rawValue === 'string') {
        list.push(rawValue);
      } else if (typeof rawValue === 'number' || typeof rawValue === 'boolean') {
        list.push(String(rawValue));
      }

      if (list.length > 0) this.values.set(key, list);
    }
  }

  get(name: string): string | null {
    const list = this.values.get(name.toLowerCase());
    return list && list.length > 0 ? (list[list.length - 1] ?? null) : null;
  }

  getAll(name: string): string[] {
    return this.values.get(name.toLowerCase()) ?? [];
  }

  has(name: string): boolean {
    return this.values.has(name.toLowerCase());
  }

  int(name: string, fallback: number, min = 0, max = Number.MAX_SAFE_INTEGER): number {
    const raw = this.get(name);
    if (raw === null || raw.trim() === '') return fallback;
    const value = Number(raw);
    if (!Number.isFinite(value)) return fallback;
    return Math.max(min, Math.min(max, Math.trunc(value)));
  }

  bool(name: string, fallback = false): boolean {
    const raw = this.get(name);
    if (raw === null) return fallback;
    return raw === '1' || raw.toLowerCase() === 'true' || raw.toLowerCase() === 'yes';
  }
}
