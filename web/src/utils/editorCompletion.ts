import { completeAnyWord } from '@codemirror/autocomplete';
import { EditorState } from '@codemirror/state';

/**
 * CodeMirror 自带的补全框架不会自动补全文档里的任意单词，
 * 这里把官方 completeAnyWord 注册为补全源，实现原生“当前文档补全”。
 */
export const editorAutocomplete = EditorState.languageData.of(() => [
  { autocomplete: completeAnyWord },
]);
