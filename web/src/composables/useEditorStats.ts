import type { EditorState } from '@codemirror/state';
import type { ViewUpdate } from '@codemirror/view';
import { ref } from 'vue';

/**
 * 编辑器状态栏统计：行数、字符数、选中字符数和光标行列。
 *
 * 字符口径与文件编辑器一致：UTF-16 码元数，换行、空格也计入。
 * 直接读 CodeMirror 的文档对象，避免每次输入都全文扫描。
 */
export function useEditorStats() {
  const lines = ref(1);
  const chars = ref(0);
  const selectedChars = ref(0);
  const line = ref(1);
  const column = ref(1);

  function sync(state: EditorState): void {
    lines.value = state.doc.lines;
    chars.value = state.doc.length;

    const selection = state.selection.main;
    selectedChars.value = selection.empty ? 0 : selection.to - selection.from;

    const cursorLine = state.doc.lineAt(selection.head);
    line.value = cursorLine.number;
    column.value = selection.head - cursorLine.from + 1;
  }

  function track(update: ViewUpdate): void {
    if (update.docChanged || update.selectionSet) sync(update.state);
  }

  return { lines, chars, selectedChars, line, column, sync, track };
}
