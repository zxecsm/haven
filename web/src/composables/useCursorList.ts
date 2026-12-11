import { computed, ref, type ComputedRef, type Ref } from 'vue';

/**
 * 游标列表状态。
 *
 * 配合虚拟列表使用：首屏只拉一页，滚到底继续拉；删除/编辑/已读等操作直接改本地数组，
 * 不重新请求第一页，因此滚动位置不会被拉回顶部。
 */

export interface CursorPage<T> {
  items: T[];
  nextCursor: string | null;
  total?: number;
}

export interface CursorListOptions<T> {
  /** 拉取一页；cursor 为 null 表示第一页 */
  fetch: (cursor: string | null) => Promise<CursorPage<T>>;
  /** 稳定唯一键，用于去重和局部更新 */
  key: (item: T) => string;
}

export interface CursorListState<T> {
  items: Ref<T[]>;
  total: Ref<number | null>;
  nextCursor: Ref<string | null>;
  loading: Ref<boolean>;
  loadingMore: Ref<boolean>;
  error: Ref<string>;
  hasMore: ComputedRef<boolean>;
  reload: () => Promise<boolean>;
  loadMore: () => Promise<boolean>;
  reset: () => void;
  remove: (id: string) => boolean;
  removeWhere: (predicate: (item: T) => boolean) => number;
  patch: (id: string, patch: Partial<T> | ((item: T) => T | void)) => boolean;
  insert: (item: T, index?: number) => boolean;
  replace: (items: T[]) => void;
  setTotal: (total: number | null) => void;
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

export function useCursorList<T>(options: CursorListOptions<T>): CursorListState<T> {
  const items = ref<T[]>([]) as Ref<T[]>;
  const total = ref<number | null>(null);
  const nextCursor = ref<string | null>(null);
  const loading = ref(false);
  const loadingMore = ref(false);
  const error = ref('');
  const hasMore = computed(() => nextCursor.value !== null);

  /** 请求序号：搜索词/筛选变化后旧请求的结果直接丢弃 */
  let seq = 0;

  function dedupe(rows: T[]): T[] {
    const seen = new Set<string>();
    const result: T[] = [];
    for (const row of rows) {
      const id = options.key(row);
      if (seen.has(id)) continue;
      seen.add(id);
      result.push(row);
    }
    return result;
  }

  function applyTotal(value: number | undefined): void {
    if (typeof value === 'number' && Number.isFinite(value)) total.value = value;
  }

  async function reload(): Promise<boolean> {
    const current = ++seq;
    loading.value = true;
    loadingMore.value = false;
    error.value = '';
    try {
      const page = await options.fetch(null);
      if (current !== seq) return false;
      items.value = dedupe(page.items);
      nextCursor.value = page.nextCursor;
      applyTotal(page.total);
      return true;
    } catch (cause) {
      if (current === seq) {
        error.value = errorMessage(cause);
        items.value = [];
        nextCursor.value = null;
      }
      return false;
    } finally {
      if (current === seq) loading.value = false;
    }
  }

  async function loadMore(): Promise<boolean> {
    const cursor = nextCursor.value;
    if (!cursor || loading.value || loadingMore.value) return false;

    const current = seq;
    loadingMore.value = true;
    error.value = '';
    try {
      const page = await options.fetch(cursor);
      if (current !== seq) return false;
      const known = new Set(items.value.map((item) => options.key(item)));
      items.value = [...items.value, ...page.items.filter((item) => !known.has(options.key(item)))];
      nextCursor.value = page.nextCursor;
      applyTotal(page.total);
      return true;
    } catch (cause) {
      if (current === seq) error.value = errorMessage(cause);
      return false;
    } finally {
      if (current === seq) loadingMore.value = false;
    }
  }

  function reset(): void {
    seq += 1;
    items.value = [];
    total.value = null;
    nextCursor.value = null;
    loading.value = false;
    loadingMore.value = false;
    error.value = '';
  }

  function bumpTotal(delta: number): void {
    if (total.value === null) return;
    total.value = Math.max(0, total.value + delta);
  }

  function remove(id: string): boolean {
    const index = items.value.findIndex((item) => options.key(item) === id);
    if (index < 0) return false;
    items.value.splice(index, 1);
    bumpTotal(-1);
    return true;
  }

  function removeWhere(predicate: (item: T) => boolean): number {
    const before = items.value.length;
    items.value = items.value.filter((item) => !predicate(item));
    const removed = before - items.value.length;
    if (removed > 0) bumpTotal(-removed);
    return removed;
  }

  function patch(id: string, patchValue: Partial<T> | ((item: T) => T | void)): boolean {
    const index = items.value.findIndex((item) => options.key(item) === id);
    if (index < 0) return false;
    const current = items.value[index] as T;
    if (typeof patchValue === 'function') {
      const next = patchValue(current);
      if (next) items.value.splice(index, 1, next);
      return true;
    }
    items.value.splice(index, 1, { ...current, ...patchValue });
    return true;
  }

  /** 本地插入；默认放在最前面，index 可指定位置 */
  function insert(item: T, index = 0): boolean {
    const id = options.key(item);
    if (items.value.some((entry) => options.key(entry) === id)) return false;
    const target = Math.max(0, Math.min(items.value.length, index));
    items.value.splice(target, 0, item);
    bumpTotal(1);
    return true;
  }

  function replace(next: T[]): void {
    items.value = dedupe(next);
  }

  function setTotal(value: number | null): void {
    total.value = value;
  }

  return {
    items,
    total,
    nextCursor,
    loading,
    loadingMore,
    error,
    hasMore,
    reload,
    loadMore,
    reset,
    remove,
    removeWhere,
    patch,
    insert,
    replace,
    setTotal,
  };
}
