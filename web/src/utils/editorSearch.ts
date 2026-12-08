import { SearchCursor, SearchQuery, setSearchQuery } from '@codemirror/search';
import { EditorView } from '@codemirror/view';

export interface SearchMatchInfo {
  total: number;
  index: number;
}

interface MatchRange {
  from: number;
  to: number;
}

function collectMatches(view: EditorView, query: string, caseSensitive: boolean): MatchRange[] {
  if (!query) return [];
  const ranges: MatchRange[] = [];
  const normalize = caseSensitive ? undefined : (value: string) => value.toLowerCase();
  const cursor = new SearchCursor(view.state.doc, query, 0, view.state.doc.length, normalize);
  while (!cursor.next().done) {
    ranges.push({ from: cursor.value.from, to: cursor.value.to });
  }
  return ranges;
}

export function countSearchMatches(
  view: EditorView,
  query: string,
  caseSensitive: boolean,
): SearchMatchInfo {
  const ranges = collectMatches(view, query, caseSensitive);
  const selection = view.state.selection.main;
  let index = -1;
  ranges.forEach((range, position) => {
    if (range.from <= selection.from && selection.from <= range.to) index = position;
  });
  return { total: ranges.length, index };
}

/** 用 CodeMirror 自带的高亮查询标记全部匹配 */
export function applySearchQuery(view: EditorView, query: string, caseSensitive: boolean): void {
  view.dispatch({
    effects: setSearchQuery.of(new SearchQuery({ search: query, caseSensitive, literal: true })),
  });
}

/** 从当前选区向前/向后选中一个匹配，按回车或按钮时调用 */
export function selectSearchMatch(
  view: EditorView,
  query: string,
  caseSensitive: boolean,
  direction: 1 | -1,
): boolean {
  const ranges = collectMatches(view, query, caseSensitive);
  if (ranges.length === 0) return false;

  const selection = view.state.selection.main;
  let target: MatchRange | undefined;

  if (direction > 0) {
    target = ranges.find(
      (range) =>
        range.from > selection.from || (range.from === selection.from && range.to > selection.to),
    );
  } else {
    target = [...ranges]
      .reverse()
      .find(
        (range) =>
          range.to < selection.to || (range.to === selection.to && range.from < selection.from),
      );
  }

  target ??= direction > 0 ? ranges[0] : ranges[ranges.length - 1];
  if (!target) return false;

  view.dispatch({
    selection: { anchor: target.from, head: target.to },
    effects: EditorView.scrollIntoView(target.from, { y: 'center' }),
  });
  return true;
}
