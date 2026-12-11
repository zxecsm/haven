import { computed, shallowRef } from 'vue';

/**
 * 按 key 管理「正在请求」状态，适合列表 / 卡片上的行内操作。
 *
 * 用法：
 * ```ts
 * const pending = usePendingSet<string>();
 *
 * async function toggle(item: Item) {
 *   if (!pending.start(item.id)) return; // 上一次请求还没回来，忽略重复点击
 *   try {
 *     await api.toggle(item.id);
 *   } finally {
 *     pending.finish(item.id);
 *   }
 * }
 * ```
 *
 * 模板里用 `pending.isPending(item.id)` 绑定 loading / disabled。
 */
export function usePendingSet<Key extends string = string>() {
  const keys = shallowRef<Set<Key>>(new Set());

  const busy = computed(() => keys.value.size > 0);

  function isPending(key: Key): boolean {
    return keys.value.has(key);
  }

  /** 标记开始；如果这个 key 已经在请求中则返回 false，调用方应直接 return */
  function start(key: Key): boolean {
    if (keys.value.has(key)) return false;
    keys.value = new Set(keys.value).add(key);
    return true;
  }

  function finish(key: Key): void {
    if (!keys.value.has(key)) return;
    const next = new Set(keys.value);
    next.delete(key);
    keys.value = next;
  }

  return { busy, isPending, start, finish };
}
