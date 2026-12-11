import { z } from 'zod';

import { isUlid } from '../../utils/id.js';

const ulidString = z.string().refine(isUlid, 'ID 格式不正确');

export const NoteIdParams = z.object({ id: ulidString });

export const NoteListQuery = z.object({
  /** 搜索词；不传就是普通列表 */
  q: z.string().trim().max(200).optional(),
  notebookId: ulidString.optional(),
  tag: z.string().trim().min(1).max(32).optional(),
  cursor: z.string().max(200).optional(),
  limit: z.coerce.number().int().min(1).max(100).default(20),
});

export const NoteCreateInput = z.object({
  title: z.string().trim().min(1, '标题不能为空').max(200, '标题过长'),
  content: z.string().max(2_000_000, '正文过长').default(''),
  notebookId: ulidString.nullish(),
  /** 父笔记：在树里创建子页面 */
  parentNoteId: ulidString.nullish(),
  tags: z.array(z.string().trim().min(1).max(32)).max(20).default([]),
});

export const NoteUpdateInput = z
  .object({
    title: z.string().trim().min(1).max(200).optional(),
    content: z.string().max(2_000_000).optional(),
    /** 乐观锁：编辑开始时的 updated_at */
    baseUpdatedAt: z.coerce.number().int().positive().optional(),
    notebookId: ulidString.nullish(),
    /** 传 null 表示提升为顶层笔记 */
    parentNoteId: ulidString.nullish(),
    tags: z.array(z.string().trim().min(1).max(32)).max(20).optional(),
  })
  .refine((value) => Object.keys(value).length > 0, '至少提供一个要修改的字段');

export const NotePositionInput = z
  .object({
    notebookId: ulidString.nullish(),
    parentNoteId: ulidString.nullish(),
    beforeId: ulidString.nullish(),
    afterId: ulidString.nullish(),
  })
  .refine((value) => !(value.beforeId && value.afterId), '不能同时指定前后锚点');

export type NoteListQuery = z.infer<typeof NoteListQuery>;

export const TreeChildrenQuery = z
  .object({
    parentType: z.enum(['root', 'folder', 'note']).default('root'),
    parentId: ulidString.optional(),
    cursor: z.string().max(200).optional(),
    limit: z.coerce.number().int().min(1).max(100).default(50),
  })
  .refine((value) => value.parentType === 'root' || Boolean(value.parentId), '缺少父节点 ID');
export type TreeChildrenQuery = z.infer<typeof TreeChildrenQuery>;

/** 回收站分页：前端滚到底部自动加载下一页 */
export const TrashQuery = z.object({
  cursor: z.string().max(200).optional(),
  limit: z.coerce.number().int().min(1).max(100).default(50),
});
export type TrashQuery = z.infer<typeof TrashQuery>;

export type NoteCreateInput = z.infer<typeof NoteCreateInput>;
export type NoteUpdateInput = z.infer<typeof NoteUpdateInput>;
