import { z } from 'zod';

import { getConfig } from '../config/index.js';
import { AppError } from './errors.js';

/**
 * 服务端内部固定分片大小。
 * 仅用于 SQL 参数拆分等实现细节，不暴露给前端，也不限制单次业务请求的条目数。
 */
export const INTERNAL_BATCH_SIZE = 500;

/** 单次批量接口允许提交的最大条目数，运行时读取 limits.bulk */
export function getBulkLimit(): number {
  return getConfig().limits.bulk;
}

/** 通用批量大小校验，运行时读取动态配置 */
export function assertBulkSize(count: number, unit = '项'): void {
  const limit = getBulkLimit();
  if (count > limit) {
    throw AppError.badRequest(`一次最多操作 ${limit} ${unit}`);
  }
}

/**
 * 为数组 schema 附加运行时的批量上限校验。
 * 不能在模块加载时把 limits.bulk 固化到 schema 里，否则动态修改配置不会生效。
 */
export function withBulkLimit<T extends z.ZodType>(schema: T): T {
  return schema.superRefine((value, ctx) => {
    if (!Array.isArray(value)) return;
    const limit = getBulkLimit();
    if (value.length > limit) {
      ctx.addIssue({
        code: 'custom',
        message: `一次最多操作 ${limit} 项`,
      });
    }
  }) as T;
}

/** 按固定大小切分数组，保持原始顺序（仅服务端内部使用） */
export function chunkInternal<T>(
  items: readonly T[],
  size = INTERNAL_BATCH_SIZE,
): T[][] {
  if (size <= 0) throw new RangeError('batch size must be positive');
  const result: T[][] = [];
  for (let offset = 0; offset < items.length; offset += size) {
    result.push(items.slice(offset, offset + size));
  }
  return result;
}

export function chunked<T>(items: readonly T[], size = INTERNAL_BATCH_SIZE): T[][] {
  return chunkInternal(items, size);
}
