/** 去掉常见 Markdown 标记，生成列表页用的纯文本摘要 */
export function toExcerpt(markdown: string, maxLength = 180): string {
  const plain = markdown
    // 代码块整段丢弃，避免摘要里全是代码
    .replace(/```[\s\S]*?```/g, ' ')
    .replace(/`[^`]*`/g, ' ')
    // 图片/链接保留文字
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\[([^\]]*)\]\([^)]*\)/g, '$1')
    // 标题、强调、引用、列表等符号
    .replace(/[#>*_~\-+]/g, ' ')
    .replace(/\s+/g, ' ')
    .trim();

  return plain.length > maxLength ? `${plain.slice(0, maxLength)}…` : plain;
}

/**
 * LIKE 查询转义：用户输入里的 % _ \ 必须转义，
 * 否则搜索 "100%" 会变成通配符。
 */
export function escapeLike(input: string): string {
  return input.replace(/[\\%_]/g, (char) => `\\${char}`);
}

/** 把用户输入的搜索词切成去重后的片段（按空白切分） */
export function tokenizeQuery(query: string): string[] {
  return [...new Set(query.trim().split(/\s+/).filter(Boolean))];
}

/** 标签规范化：去空白、去重、限长、限数量 */
export function normalizeTags(names: string[]): string[] {
  return [...new Set(names.map((name) => name.trim()).filter(Boolean))]
    .map((name) => name.slice(0, 32))
    .slice(0, 20);
}
