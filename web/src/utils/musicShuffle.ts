/**
 * 生成一份随机播放顺序：当前歌曲保持在第一位，其余歌曲做 Fisher–Yates 洗牌。
 * 播放过程中只沿这份顺序前后移动，不再重新随机。
 */
export function createShuffleOrder(
  ids: readonly string[],
  currentId?: string | null,
  random: () => number = Math.random,
): string[] {
  const unique = [...new Set(ids)];
  let first: string | undefined;
  if (currentId) {
    const index = unique.indexOf(currentId);
    if (index >= 0) first = unique.splice(index, 1)[0];
  }
  for (let i = unique.length - 1; i > 0; i -= 1) {
    const j = Math.floor(random() * (i + 1));
    const current = unique[i];
    const swap = unique[j];
    if (current === undefined || swap === undefined) continue;
    unique[i] = swap;
    unique[j] = current;
  }
  return first === undefined ? unique : [first, ...unique];
}

/** 队列增删歌曲时保持已有随机顺序，只移除失效歌曲并把新增歌曲插入随机位置 */
export function syncShuffleOrder(
  order: readonly string[],
  ids: readonly string[],
  anchorId?: string | null,
  random: () => number = Math.random,
): string[] {
  const unique = [...new Set(ids)];
  const valid = new Set(unique);
  const next = order.filter((id) => valid.has(id));
  if (next.length === 0) return createShuffleOrder(unique, anchorId, random);
  const known = new Set(next);
  for (const id of unique) {
    if (known.has(id)) continue;
    const index = Math.floor(random() * (next.length + 1));
    next.splice(index, 0, id);
    known.add(id);
  }
  return next;
}

/**
 * 在随机顺序中找当前歌曲前/后一首；offset 为 -1 或 1。
 * wrap=false 时到达边界返回 null（用于不循环的模式）。
 */
export function stepShuffleOrder(
  order: readonly string[],
  currentId: string | null | undefined,
  offset: number,
  wrap = true,
): string | null {
  if (order.length === 0) return null;
  const index = currentId ? order.indexOf(currentId) : -1;
  if (index < 0) {
    return offset > 0 ? (order[0] ?? null) : (order[order.length - 1] ?? null);
  }
  const next = index + offset;
  if (next < 0 || next >= order.length) {
    if (!wrap) return null;
    return order[((next % order.length) + order.length) % order.length] ?? null;
  }
  return order[next] ?? null;
}
