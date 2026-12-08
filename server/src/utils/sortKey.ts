import { pinyin } from 'pinyin-pro';

/**
 * 生成用于 A-Z 排序的拼音键。
 * 中文转无声调小写拼音，英文/数字保留并转小写。
 */
export function pinyinSortKey(value: string): string {
  const text = value.trim();
  if (!text) return '';
  try {
    return pinyin(text, { toneType: 'none', type: 'array', nonZh: 'consecutive' })
      .join('')
      .toLowerCase();
  } catch {
    return text.toLowerCase();
  }
}
