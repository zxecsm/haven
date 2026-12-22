/** 单次批量请求上限，与后端保持一致 */
export const BATCH_LIMIT = 500;

/** 按固定大小切分数组，保持原始顺序 */
export function chunkList<T>(items: readonly T[], size = BATCH_LIMIT): T[][] {
  if (size <= 0) throw new RangeError('batch size must be positive');
  const result: T[][] = [];
  for (let offset = 0; offset < items.length; offset += size) {
    result.push(items.slice(offset, offset + size));
  }
  return result;
}

export interface RunBatchedOptions {
  size?: number;
  onProgress?: (completed: number, total: number) => void;
}

/**
 * 按固定上限串行分批执行请求，保持分片顺序并汇总每批结果。
 * 超过上限时自动拆成多次请求；空数组不会触发请求。
 */
export async function runBatched<T, R>(
  items: readonly T[],
  worker: (batch: T[], index: number, total: number) => Promise<R>,
  options: RunBatchedOptions = {},
): Promise<R[]> {
  const batches = chunkList(items, options.size ?? BATCH_LIMIT);
  const results: R[] = [];
  for (let index = 0; index < batches.length; index += 1) {
    results.push(await worker(batches[index]!, index, batches.length));
    options.onProgress?.(index + 1, batches.length);
  }
  return results;
}
