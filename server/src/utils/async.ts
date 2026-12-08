/**
 * 以固定并发跑完一组异步任务：最多同时进行 `limit` 个。
 *
 * 文件系统操作大多是异步的，但串行 `for await` 会把上千次调用排成一条长链；
 * 并发跑能让 libuv 线程池吃满，同时用 limit 防止一次打开过多句柄。
 */
export async function mapLimit<T, R>(
  items: readonly T[],
  limit: number,
  fn: (item: T, index: number) => Promise<R>,
): Promise<R[]> {
  const size = Math.max(1, Math.floor(limit));
  const results = new Array<R>(items.length);
  let next = 0;

  const worker = async (): Promise<void> => {
    for (;;) {
      const index = next;
      next += 1;
      if (index >= items.length) return;
      results[index] = await fn(items[index] as T, index);
    }
  };

  await Promise.all(Array.from({ length: Math.min(size, items.length) }, worker));
  return results;
}
