import { z } from 'zod';

import { isUlid } from '../../utils/id.js';

const ulidString = z.string().refine(isUlid, 'ID 格式不正确');

export const SearchEngineInput = z.object({
  name: z.string().trim().min(1, '请输入名称').max(40, '名称过长'),
  letter: z.string().trim().max(3).optional(),
  color: z
    .string()
    .regex(/^#[0-9a-f]{6}$/i, '颜色格式不正确')
    .optional(),
  url: z.string().trim().min(1, '请输入搜索地址').max(2048, '地址过长'),
  icon: z.string().max(80).optional(),
});

export const SearchEngineUpdateInput = SearchEngineInput.partial().refine(
  (value) => Object.keys(value).length > 0,
  '至少提供一个字段',
);

export const SearchEngineIdParams = z.object({ id: ulidString });

export const CurrentEngineInput = z.object({ engineId: ulidString });

export const SearchHistoryInput = z
  .object({
    query: z.string().trim().min(1, '请输入关键词').max(2048, '关键词过长'),
    engineId: ulidString.nullish(),
    kind: z.enum(['search', 'url']).default('search'),
  })
  .refine((value) => value.kind === 'url' || value.query.length <= 200, {
    message: '关键词过长',
    path: ['query'],
  });

export const SearchIconUploadInput = z.object({
  data: z.string().min(1).max(800_000),
  mime: z.string().trim().min(1).max(100),
});

export const SearchIconFetchInput = z.object({
  url: z.string().trim().min(1).max(2048),
});

export type SearchEngineInput = z.infer<typeof SearchEngineInput>;
export type SearchEngineUpdateInput = z.infer<typeof SearchEngineUpdateInput>;
