export type NoteStatus = 'active' | 'archived' | 'trashed';

/** 数据库里的笔记行 */
export interface NoteRow {
  rowid: number;
  id: string;
  user_id: string;
  notebook_id: string | null;
  /** 父笔记：非 null 表示这是某篇笔记的子页面 */
  parent_note_id: string | null;
  title: string;
  content: string;
  excerpt: string;
  tags_text: string;
  sort_order: number;
  status: NoteStatus;
  created_at: number;
  updated_at: number;
  deleted_at: number | null;
}

/** 列表页/搜索结果用的摘要（不含正文） */
export interface NoteSummary {
  id: string;
  title: string;
  excerpt: string;
  /** 命中的高亮片段，只有全文搜索时才有 */
  snippet: string | null;
  sortOrder: number;
  notebookId: string | null;
  parentNoteId: string | null;
  tags: string[];
  status: NoteStatus;
  createdAt: number;
  updatedAt: number;
  /** 搜索相关度（越小越相关），只有 FTS 结果才有 */
  rank?: number;
}

export interface NoteDetail extends NoteSummary {
  content: string;
}

/** 游标分页：按 手动顺序 -> 更新时间 -> id 的稳定顺序翻页 */
export interface NoteCursor {
  sortOrder: number;
  updatedAt: number;
  id: string;
}

/** FTS 查询行：除笔记本体外，附带相关度和两个片段 */
export interface NoteSearchRow extends NoteRow {
  rank: number;
  title_snippet: string | null;
  content_snippet: string | null;
}

/** 树形列表用的轻量行，不带正文 */
export interface NoteTreeRow {
  id: string;
  title: string;
  notebook_id: string | null;
  parent_note_id: string | null;
  sort_order: number;
  updated_at: number;
  excerpt: string;
  /** 懒加载时是否还有子笔记 */
  has_children?: number;
}
