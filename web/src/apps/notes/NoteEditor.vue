<script setup lang="ts">
import { indentWithTab, redo, redoDepth, undo, undoDepth } from '@codemirror/commands';
import { markdown } from '@codemirror/lang-markdown';
import { HighlightStyle, indentUnit, syntaxHighlighting } from '@codemirror/language';
import { search } from '@codemirror/search';
import { Compartment, EditorState, Prec, type Extension } from '@codemirror/state';
import { EditorView, keymap } from '@codemirror/view';
import { tags as hlTags } from '@lezer/highlight';
import { useElementSize, useStorage } from '@vueuse/core';
import { basicSetup } from 'codemirror';
import hljs from 'highlight.js';
import MarkdownIt, { type Token } from 'markdown-it';
import markdownItAbbr from 'markdown-it-abbr';
import markdownItAnchor from 'markdown-it-anchor';
import markdownItContainer from 'markdown-it-container';
import markdownItDeflist from 'markdown-it-deflist';
import { full as markdownItEmoji } from 'markdown-it-emoji';
import markdownItFootnote from 'markdown-it-footnote';
import markdownItIns from 'markdown-it-ins';
import markdownItMark from 'markdown-it-mark';
import markdownItSub from 'markdown-it-sub';
import markdownItSup from 'markdown-it-sup';
import markdownItTaskLists from 'markdown-it-task-lists';
import {
  NButton,
  NForm,
  NInput,
  NInputNumber,
  NSelect,
  useMessage,
  type InputInst,
} from 'naive-ui';
import IconClock from '~icons/lucide/clock';
import IconImagePlus from '~icons/lucide/image-plus';
import IconLink from '~icons/lucide/link';
import IconMinus from '~icons/lucide/minus';
import IconPlus from '~icons/lucide/plus';
import IconRedo from '~icons/lucide/redo-2';
import IconSearch from '~icons/lucide/search';
import IconSquareCode from '~icons/lucide/square-code';
import IconTable from '~icons/lucide/table';
import IconUndo from '~icons/lucide/undo-2';
import IconWrapText from '~icons/lucide/wrap-text';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';

import EditorFoot from '@/components/EditorFoot.vue';
import EditorSearch from '@/components/EditorSearch.vue';
import CatEmpty from '@/components/CatEmpty.vue';
import type { ViewerImage } from '@/components/ImageViewer.vue';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';
import { useDirtyForm } from '@/composables/useDirtyForm';
import { useEditorStats } from '@/composables/useEditorStats';
import { useNoteImagePreview } from '@/composables/useNoteImagePreview';
import type { HostedImage } from '@/types/api';
import { applySearchQuery, countSearchMatches, selectSearchMatch } from '@/utils/editorSearch';
import { editorAutocomplete } from '@/utils/editorCompletion';
import { APP_COMPACT_WIDTH } from '@/utils/layout';
import {
  addTokenLines,
  configureMarkdownImages,
  sanitizeNoteHtml,
  wrapCodeLines,
} from '@/utils/markdown';
import { useUploadStore } from '@/uploads/queue';

const props = defineProps<{ modelValue: string; updatedText?: string; compact?: boolean }>();
const emit = defineEmits<{
  change: [markdown: string];
  'preview-images': [payload: { images: ViewerImage[]; start: number }];
}>();

const {
  lines,
  chars,
  selectedChars,
  line,
  column,
  sync: syncStats,
  track: trackStats,
} = useEditorStats();

const message = useMessage();
const uploads = useUploadStore();
const { onClick: onPreviewImageClick, onKeydown: onPreviewImageKeydown } = useNoteImagePreview(
  (images, start) => {
    emit('preview-images', { images, start });
  },
);

type ViewMode = 'edit' | 'split' | 'preview';

/** 编辑 / 分屏 / 预览，默认编辑；用户切换后一直保持，不随打开笔记变化 */
const mode = useStorage<ViewMode>('haven:notes:viewMode', 'edit');
const fontSize = useStorage<number>('haven:editor:font', 14);
const wrap = useStorage<boolean>('haven:editor:wrap', true);
const tabSize = useStorage<number>('haven:editor:tab', 2);
const tabSizeOptions = [2, 4, 8].map((value) => ({ label: `${value}`, value }));
const storedSplitRatio = useStorage<number>('haven:notes:split', 0.5);
const clampSplitRatio = (value: number): number => Math.min(0.75, Math.max(0.25, value));
const splitRatio = ref(clampSplitRatio(Number(storedSplitRatio.value) || 0.5));
let splitPersistTimer: number | null = null;

/** 拖拽时只更新界面比例，按节流频率落 localStorage，松手时再补一次 */
function scheduleSplitPersist(): void {
  if (splitPersistTimer !== null) return;
  splitPersistTimer = window.setTimeout(() => {
    splitPersistTimer = null;
    storedSplitRatio.value = splitRatio.value;
  }, 150);
}

function persistSplitRatio(): void {
  if (splitPersistTimer !== null) {
    window.clearTimeout(splitPersistTimer);
    splitPersistTimer = null;
  }
  storedSplitRatio.value = splitRatio.value;
}

const root = ref<HTMLElement>();
const panes = ref<HTMLElement>();
const editorHost = ref<HTMLElement>();
const previewScroll = ref<HTMLElement>();
const previewBody = ref<HTMLElement>();

const { width } = useElementSize(root);
/** 窗口变窄时上下排列：上编辑，下预览 */
const stacked = computed(() => width.value > 0 && width.value < APP_COMPACT_WIDTH);

/* =============================== Markdown =============================== */

const md = new MarkdownIt({
  html: true,
  linkify: true,
  breaks: false,
});

configureMarkdownImages(md);

md.use(markdownItMark);
md.use(markdownItTaskLists, { enabled: false, label: true });
md.use(markdownItIns);
md.use(markdownItSub);
md.use(markdownItSup);
md.use(markdownItEmoji);
md.use(markdownItFootnote);
md.use(markdownItDeflist);
md.use(markdownItAbbr);
md.use(markdownItAnchor, {
  slugify: (value: string) => String(value).trim().toLowerCase().replace(/\s+/g, '-'),
  permalink: markdownItAnchor.permalink.linkInsideHeader({
    symbol: '#',
    placement: 'after',
    ariaHidden: true,
    space: true,
  }),
});

const containers: Record<string, string> = {
  tip: '提示',
  info: '说明',
  note: '笔记',
  warning: '注意',
  danger: '警告',
};

for (const [type, label] of Object.entries(containers)) {
  md.use(markdownItContainer, type, {
    render(tokens: Token[], idx: number) {
      const token = tokens[idx];
      if (!token) return '';
      if (token.nesting === 1) {
        const title = token.info.trim().slice(type.length).trim() || label;
        const startLine = token.map ? token.map[0] + 1 : 0;
        return `<div${
          startLine ? ` data-line="${startLine}"` : ''
        } class="md-container md-container-${type}"><p class="md-container-title">${md.utils.escapeHtml(
          title,
        )}</p>\n`;
      }
      return '</div>\n';
    },
  });
}

/** ::: details 可折叠内容 */
md.use(markdownItContainer, 'details', {
  render(tokens: Token[], idx: number) {
    const token = tokens[idx];
    if (!token) return '';
    if (token.nesting === 1) {
      const title = token.info.trim().slice('details'.length).trim() || '展开查看';
      const startLine = token.map ? token.map[0] + 1 : 0;
      return `<details${
        startLine ? ` data-line="${startLine}"` : ''
      } class="md-details"><summary>${md.utils.escapeHtml(title)}</summary>\n`;
    }
    return '</details>\n';
  },
});

/** 站外链接默认新标签页打开，站内锚点保持当前页 */
md.renderer.rules.link_open = (tokens, idx, options) => {
  const token = tokens[idx];
  if (token) {
    const href = String(token.attrGet('href') ?? '');
    if (href && !href.startsWith('#')) {
      token.attrSet('target', '_blank');
      token.attrSet('rel', 'noopener noreferrer');
    }
  }
  return md.renderer.renderToken(tokens, idx, options);
};

/** 代码块用 highlight.js，直接输出 <pre>，避免 markdown-it 再包一层 */
md.renderer.rules.fence = (tokens, idx) => {
  const token = tokens[idx];
  if (!token) return '';
  const info = token.info.trim().split(/\s+/)[0] ?? '';
  const language = info && hljs.getLanguage(info) ? info : '';
  const code = language
    ? hljs.highlight(token.content, { language }).value
    : md.utils.escapeHtml(token.content);
  const cls = language ? ` class="language-${md.utils.escapeHtml(language)}"` : '';
  const fenceLine = token.map ? token.map[0] + 1 : 0;
  // 代码内容从围栏下一行开始，逐行加锚点后长代码块也能精细同步
  const body = fenceLine ? wrapCodeLines(code, fenceLine + 1) : code;
  const lineAttr = fenceLine ? ` data-line="${fenceLine}"` : '';
  return `<pre${lineAttr} class="hljs"><code${cls}>${body}</code></pre>\n`;
};

interface PreviewBlock {
  line: number;
  html: string;
}

/** 每个顶层块带源码行号，用于预览行号和双向滚动同步 */
const blocks = ref<PreviewBlock[]>([]);

function renderPreview(source: string): void {
  const env: Record<string, unknown> = {};
  const tokens = md.parse(source, env);
  addTokenLines(tokens);
  const output: PreviewBlock[] = [];
  let index = 0;

  while (index < tokens.length) {
    const start = index;
    const first = tokens[start] as Token;
    let depth = first.nesting;
    let end = start + 1;
    while (depth > 0 && end < tokens.length) {
      depth += (tokens[end] as Token).nesting;
      end += 1;
    }

    const group = tokens.slice(start, end);
    const previous = output[output.length - 1];
    const line = first.map ? first.map[0] + 1 : (previous?.line ?? 1);
    output.push({
      line,
      html: sanitizeNoteHtml(md.renderer.render(group, md.options, env)),
    });
    index = end;
  }

  blocks.value = output;
  invalidateAnchors();
}

/* =============================== 编辑器 =============================== */

const markdownHighlight = HighlightStyle.define([
  { tag: [hlTags.heading], color: 'var(--md-keyword)', fontWeight: '700' },
  { tag: [hlTags.strong], color: 'var(--h-text-strong)', fontWeight: '700' },
  { tag: [hlTags.emphasis], fontStyle: 'italic' },
  { tag: [hlTags.link, hlTags.url], color: 'var(--md-link)', textDecoration: 'underline' },
  { tag: [hlTags.monospace], color: 'var(--md-type)' },
  { tag: [hlTags.quote, hlTags.comment], color: 'var(--md-comment)', fontStyle: 'italic' },
  { tag: [hlTags.list], color: 'var(--md-keyword)' },
  { tag: [hlTags.meta, hlTags.processingInstruction], color: 'var(--md-comment)' },
]);

const theme = EditorView.theme({
  '&': {
    height: '100%',
    color: 'var(--h-text)',
    backgroundColor: 'transparent',
  },
  '&.cm-focused': { outline: 'none' },
  '.cm-scroller': {
    fontFamily: 'ui-monospace, SFMono-Regular, Consolas, "Liberation Mono", monospace',
    fontSize: 'var(--note-font-size, 0.875rem)',
    lineHeight: '1.75',
  },
  '.cm-content': { padding: '0.875rem 0 4rem', caretColor: 'var(--h-primary)' },
  '.cm-gutters': {
    color: 'var(--h-text-dim)',
    backgroundColor: 'transparent',
    border: 'none',
    paddingRight: '0.5rem',
  },
  '.cm-activeLine': {
    backgroundColor: 'color-mix(in oklab, var(--h-text) 4%, transparent)',
  },
  '.cm-activeLineGutter': {
    color: 'var(--h-text)',
    backgroundColor: 'transparent',
  },
  '.cm-selectionBackground, &.cm-focused .cm-selectionBackground': {
    backgroundColor: 'var(--selection-bg)',
  },
  '&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground': {
    backgroundColor: 'var(--selection-bg)',
  },
  '.cm-line::selection, .cm-line ::selection, .cm-content ::selection': {
    backgroundColor: 'transparent',
    color: 'var(--selection-fg)',
  },
  '.cm-cursor, .cm-dropCursor': { borderLeftColor: 'var(--h-primary)' },
});

const settingsCompartment = new Compartment();
let view: EditorView | null = null;
let applying = false;
/** 最近一次与 Vue 同步的文档内容：避免每次 props 变化都 doc.toString() 全量比较 */
let knownDocValue = '';

function editorSettings(): Extension {
  const tab = Math.min(8, Math.max(2, Number(tabSize.value) || 2));
  return [
    wrap.value ? EditorView.lineWrapping : [],
    Prec.highest([EditorState.tabSize.of(tab), indentUnit.of(' '.repeat(tab))]),
  ];
}

const canUndo = ref(false);
const canRedo = ref(false);
const searchOpen = ref(false);
const searchQuery = ref('');
const searchCaseSensitive = ref(false);
const searchTotal = ref(0);
const searchIndex = ref(-1);
let suppressSearchWatch = false;

function selectedSearchText(): string {
  if (!view) return '';
  const { from, to } = view.state.selection.main;
  if (from === to) return '';
  const firstLine =
    view.state
      .sliceDoc(from, to)
      .split(/\r?\n/)
      .map((line) => line.trim())
      .find(Boolean) ?? '';
  return firstLine.slice(0, 120);
}

function refreshHistoryState(): void {
  canUndo.value = view ? undoDepth(view.state) > 0 : false;
  canRedo.value = view ? redoDepth(view.state) > 0 : false;
}

function undoEdit(): void {
  if (!view) return;
  undo(view);
  view.focus();
  refreshHistoryState();
}

function redoEdit(): void {
  if (!view) return;
  redo(view);
  view.focus();
  refreshHistoryState();
}

function refreshSearchCounts(): void {
  if (!view || !searchOpen.value || !searchQuery.value) {
    searchTotal.value = 0;
    searchIndex.value = -1;
    return;
  }
  const info = countSearchMatches(view, searchQuery.value, searchCaseSensitive.value);
  searchTotal.value = info.total;
  searchIndex.value = info.index;
}

function runSearch(selectFirst: boolean): void {
  if (!view) return;
  if (!searchOpen.value || !searchQuery.value) {
    searchTotal.value = 0;
    searchIndex.value = -1;
    applySearchQuery(view, '', false);
    return;
  }
  applySearchQuery(view, searchQuery.value, searchCaseSensitive.value);
  if (selectFirst) {
    selectSearchMatch(view, searchQuery.value, searchCaseSensitive.value, 1);
  }
  refreshSearchCounts();
}

function openSearch(): boolean {
  if (mode.value === 'preview') {
    mode.value = 'split';
    void nextTick(() => view?.requestMeasure());
  }
  suppressSearchWatch = true;
  const selected = selectedSearchText();
  if (selected) searchQuery.value = selected;
  searchOpen.value = true;
  if (view && searchQuery.value) {
    applySearchQuery(view, searchQuery.value, searchCaseSensitive.value);
    refreshSearchCounts();
  }
  void nextTick(() => {
    suppressSearchWatch = false;
  });
  return true;
}

function closeSearch(): void {
  searchOpen.value = false;
  searchQuery.value = '';
  searchTotal.value = 0;
  searchIndex.value = -1;
  if (view) {
    applySearchQuery(view, '', false);
    view.focus();
  }
}

function searchNext(): void {
  if (!view || !searchQuery.value) return;
  selectSearchMatch(view, searchQuery.value, searchCaseSensitive.value, 1);
  refreshSearchCounts();
}

function searchPrev(): void {
  if (!view || !searchQuery.value) return;
  selectSearchMatch(view, searchQuery.value, searchCaseSensitive.value, -1);
  refreshSearchCounts();
}

/** 返回是否成功插入；编辑器已销毁（切换了笔记）时返回 false */
function insertText(text: string): boolean {
  if (!view) return false;
  const { from, to } = view.state.selection.main;
  view.dispatch({
    changes: { from, to, insert: text },
    selection: { anchor: from + text.length },
  });
  view.focus();
  return true;
}

/** 上传完成时如果已经切走笔记，编辑器会被销毁，插入会静默丢失，这里兜底提示 */
async function copyUploadedImage(markdown: string, url: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(markdown);
    message.info('图片已上传，但笔记已切换，图片链接已复制');
  } catch {
    message.info(`图片已上传：${url}`);
  }
}

/** 图片标题写进 Markdown 前转义方括号/反斜杠和换行，避免破坏图片语法 */
function escapeMarkdownAlt(value: string): string {
  return value
    .replace(/\s+/g, ' ')
    .trim()
    .replace(/[\\[\]]/g, '\\$&');
}

function uploadImages(files: File[]): void {
  for (const file of files) {
    const title = file.name.replace(/\.[^.]+$/, '') || '笔记图片';
    uploads.enqueue({
      target: 'image',
      file,
      meta: { title },
      onSuccess: (result) => {
        const image = result as HostedImage;
        const markdown = `![${escapeMarkdownAlt(image.title)}](${image.url})\n`;
        if (!insertText(markdown)) void copyUploadedImage(markdown, image.url);
      },
      onError: (error) => message.error(error.message),
    });
  }
}

function imageFiles(list: FileList | undefined | null): File[] {
  return Array.from(list ?? []).filter((file) => file.type.startsWith('image/'));
}

/* =============================== 滚动同步 =============================== */

type SyncSource = 'editor' | 'preview' | null;

interface PreviewAnchor {
  /** 源码行号（1 起） */
  line: number;
  /** 相对预览滚动内容顶部的坐标 */
  top: number;
}

let syncSource: SyncSource = null;
let syncTimer: number | null = null;
let anchors: PreviewAnchor[] = [];
let anchorsDirty = true;
let previewObserver: ResizeObserver | null = null;
let editorScrollFrame: number | null = null;
let previewScrollFrame: number | null = null;

function lockSync(source: SyncSource): void {
  syncSource = source;
  if (syncTimer !== null) window.clearTimeout(syncTimer);
  syncTimer = window.setTimeout(() => {
    syncSource = null;
    syncTimer = null;
  }, 140);
}

function invalidateAnchors(): void {
  anchorsDirty = true;
}

/** 收集预览里所有带 data-line 的元素，转成“源码行 → 内容坐标”的锚点 */
function ensureAnchors(): PreviewAnchor[] {
  if (!anchorsDirty) return anchors;
  anchorsDirty = false;
  anchors = [];

  const pane = previewScroll.value;
  const body = previewBody.value;
  if (!pane || !body) return anchors;

  const paneTop = pane.getBoundingClientRect().top;
  const scrollTop = pane.scrollTop;
  const maxLine = view ? view.state.doc.lines : Number.MAX_SAFE_INTEGER;
  const list: PreviewAnchor[] = [];
  let lastLine = 0;

  for (const element of body.querySelectorAll<HTMLElement>('[data-line]')) {
    const line = Number(element.dataset.line) || 0;
    // 同一行保留 DOM 中最靠前的元素（外层块优先）；超过文档行号的来源不可信
    if (line <= lastLine || line > maxLine) continue;
    const rect = element.getBoundingClientRect();
    // details 收起、v-show 隐藏等情况元素不可见，跳过避免污染锚点
    const hidden =
      typeof element.checkVisibility === 'function'
        ? !element.checkVisibility()
        : rect.width === 0 && rect.height === 0;
    if (hidden) continue;
    const previous = list[list.length - 1];
    // 位置随行号单调递增，异常时钳制到上一个锚点
    const top = Math.max(previous ? previous.top : 0, rect.top - paneTop + scrollTop);
    list.push({ line, top });
    lastLine = line;
  }

  anchors = list;
  return anchors;
}

/** 源码行 → 预览内容坐标，落在两个锚点之间时按行数插值 */
function topForLine(line: number): number {
  const list = ensureAnchors();
  const first = list[0];
  const last = list[list.length - 1];
  if (!first || !last) return 0;
  if (line <= first.line) return first.top;
  if (line >= last.line) return last.top;

  let low = 0;
  let high = list.length - 1;
  while (low < high) {
    const mid = Math.ceil((low + high) / 2);
    if (list[mid]!.line <= line) low = mid;
    else high = mid - 1;
  }
  const current = list[low]!;
  const next = list[low + 1];
  if (!next || next.line === current.line) return current.top;
  const ratio = (line - current.line) / (next.line - current.line);
  return current.top + (next.top - current.top) * ratio;
}

/** 预览内容坐标 → 源码行，落在两个锚点之间时按位置插值 */
function lineForTop(top: number): number {
  const list = ensureAnchors();
  const first = list[0];
  const last = list[list.length - 1];
  if (!first || !last) return 1;
  if (top <= first.top) return first.line;
  if (top >= last.top) return last.line;

  let low = 0;
  let high = list.length - 1;
  while (low < high) {
    const mid = Math.ceil((low + high) / 2);
    if (list[mid]!.top <= top) low = mid;
    else high = mid - 1;
  }
  const current = list[low]!;
  const next = list[low + 1];
  if (!next || next.top <= current.top) return current.line;
  const ratio = (top - current.top) / (next.top - current.top);
  return current.line + (next.line - current.line) * ratio;
}

function editorTopLine(): number {
  if (!view) return 1;
  const block = view.lineBlockAtHeight(view.scrollDOM.scrollTop + 6);
  return view.state.doc.lineAt(block.from).number;
}

function scrollPreviewToLine(line: number): void {
  const pane = previewScroll.value;
  if (!pane || mode.value === 'edit') return;

  const top = Math.max(0, topForLine(line) - 6);
  if (Math.abs(pane.scrollTop - top) < 2) return;
  lockSync('editor');
  pane.scrollTop = top;
}

function syncFromEditor(): void {
  if (mode.value === 'edit' || !view) return;
  scrollPreviewToLine(editorTopLine());
}

function onEditorScroll(): void {
  if (syncSource === 'preview' || mode.value === 'edit' || !view) return;
  if (editorScrollFrame !== null) return;
  editorScrollFrame = window.requestAnimationFrame(() => {
    editorScrollFrame = null;
    syncFromEditor();
  });
}

function syncPreviewToEditor(): void {
  const pane = previewScroll.value;
  if (!pane || !view) return;

  const line = Math.round(lineForTop(pane.scrollTop + 10));
  const target = view.state.doc.line(Math.min(Math.max(line, 1), view.state.doc.lines));
  lockSync('preview');
  view.dispatch({ effects: EditorView.scrollIntoView(target.from, { y: 'start' }) });
}

function onPreviewScroll(): void {
  if (syncSource === 'editor' || mode.value !== 'split' || !view) return;
  if (previewScrollFrame !== null) return;
  previewScrollFrame = window.requestAnimationFrame(() => {
    previewScrollFrame = null;
    if (syncSource === 'editor' || mode.value !== 'split' || !view) return;
    syncPreviewToEditor();
  });
}

/** 图片加载、details 展开或容器尺寸变化后锚点失效，重新采样并同步 */
function onPreviewLayoutChange(): void {
  invalidateAnchors();
  if (mode.value === 'edit') return;
  void nextTick(syncFromEditor);
}

/** 分屏时点击预览块，把编辑器光标跳到对应的源码行 */
function onPreviewBlockClick(event: MouseEvent): void {
  if (mode.value !== 'split' || !view) return;
  const target = event.target;
  if (!(target instanceof HTMLElement)) return;
  // 链接、图片、复选框、details 等交互元素保持原行为
  if (target.closest('a, img, input, button, label, summary')) return;

  // 正在选中文字时不跳转，避免打断复制
  const selection = window.getSelection();
  if (selection && !selection.isCollapsed && selection.toString().trim()) return;

  // 取最近一层带行号的元素：列表项、表格行、代码行都能精确跳转
  const lineElement = target.closest<HTMLElement>('[data-line]');
  const line = Number(lineElement?.dataset.line) || 0;
  if (line <= 0) return;

  const targetLine = view.state.doc.line(Math.min(Math.max(line, 1), view.state.doc.lines));
  lockSync('preview');
  view.dispatch({
    selection: { anchor: targetLine.from },
    effects: EditorView.scrollIntoView(targetLine.from, { y: 'center' }),
  });
  view.focus();
}

/* =============================== 渲染调度 =============================== */

let renderTimer: number | null = null;
let renderMaxTimer: number | null = null;
let pendingRenderSource = '';

function cancelRender(): void {
  if (renderTimer !== null) {
    window.clearTimeout(renderTimer);
    renderTimer = null;
  }
  if (renderMaxTimer !== null) {
    window.clearTimeout(renderMaxTimer);
    renderMaxTimer = null;
  }
}

function flushRender(): void {
  cancelRender();
  renderPreview(pendingRenderSource);
  void nextTick(() => {
    if (mode.value !== 'edit' && view) scrollPreviewToLine(editorTopLine());
  });
}

function scheduleRender(source: string): void {
  pendingRenderSource = source;
  if (renderTimer !== null) window.clearTimeout(renderTimer);
  renderTimer = window.setTimeout(flushRender, 80);
  // 连续输入时也保证预览最多 400ms 刷新一次
  if (renderMaxTimer === null) renderMaxTimer = window.setTimeout(flushRender, 400);
}

/* =============================== 图片 / 表格 =============================== */

const imageInput = ref<HTMLInputElement>();
const tableOpen = ref(false);
const tableRows = ref<number | null>(3);
const tableCols = ref<number | null>(3);

const linkOpen = ref(false);
const linkText = ref('');
const linkUrl = ref('');
const linkUrlInput = ref<InputInst>();
let linkRange = { from: 0, to: 0 };

const tableGuard = useDirtyForm(
  () => [tableRows.value, tableCols.value],
  () => {
    tableOpen.value = false;
  },
  '表格尺寸已经修改，关闭后不会保留。',
);
const { closeNow: closeTableNow, confirmMaskClose: confirmTableMask } = tableGuard;

const linkGuard = useDirtyForm(
  () => [linkText.value, linkUrl.value],
  () => {
    linkOpen.value = false;
  },
  '链接内容已经填写，关闭后不会保留。',
);
const { closeNow: closeLinkNow, confirmMaskClose: confirmLinkMask } = linkGuard;

function openTableDialog(): void {
  tableOpen.value = true;
  tableGuard.markClean();
}

function openLinkDialog(): boolean {
  if (!view) return false;
  const { from, to } = view.state.selection.main;
  linkRange = { from, to };
  linkText.value = view.state.sliceDoc(from, to);
  linkUrl.value = '';
  linkOpen.value = true;
  linkGuard.markClean();
  void nextTick(() => linkUrlInput.value?.focus());
  return true;
}

function insertLink(): void {
  if (!view) return;
  const url = linkUrl.value.trim();
  if (!url) {
    message.warning('请填写链接地址');
    return;
  }
  const text = linkText.value.trim() || url;
  const markdown = `[${text}](${url})`;
  view.dispatch({
    changes: { from: linkRange.from, to: linkRange.to, insert: markdown },
  });
  view.focus();
  closeLinkNow();
}

/** Ctrl+Shift+K：把选中内容包进代码块 */
function insertCodeBlock(editor: EditorView): boolean {
  const { from, to } = editor.state.selection.main;
  const selected = editor.state.sliceDoc(from, to);
  const before = from > 0 ? editor.state.sliceDoc(from - 1, from) : '\n';
  const prefix = before === '\n' ? '' : '\n';
  const insert = `${prefix}\`\`\`\n${selected}\n\`\`\`\n`;
  const cursor = from + prefix.length + 4 + selected.length;

  editor.dispatch({
    changes: { from, to, insert },
    selection: { anchor: cursor },
  });
  editor.focus();
  return true;
}

function insertCodeBlockFromToolbar(): void {
  if (view) insertCodeBlock(view);
}

function pickImage(): void {
  imageInput.value?.click();
}

function onImageChange(event: Event): void {
  const input = event.target as HTMLInputElement;
  const files = imageFiles(input.files);
  input.value = '';
  if (files.length > 0) void uploadImages(files);
}

function insertTable(): void {
  const rows = Math.min(20, Math.max(1, Number(tableRows.value) || 3));
  const cols = Math.min(10, Math.max(1, Number(tableCols.value) || 3));
  const header = `| ${Array.from({ length: cols }, (_, i) => `列 ${i + 1}`).join(' | ')} |`;
  const divider = `| ${Array.from({ length: cols }, () => '---').join(' | ')} |`;
  const body = Array.from(
    { length: rows },
    () => `| ${Array.from({ length: cols }, () => ' ').join(' | ')} |`,
  );
  closeTableNow();
  insertText(`\n${[header, divider, ...body].join('\n')}\n`);
}

function changeFontSize(delta: number): void {
  fontSize.value = Math.min(20, Math.max(12, (Number(fontSize.value) || 14) + delta));
}

/* =============================== 分栏拖拽 =============================== */

let dragging = false;
let dragPointerId: number | null = null;
let splitterElement: HTMLElement | null = null;

function startDrag(event: PointerEvent): void {
  if (event.pointerType === 'mouse' && event.button !== 0) return;
  if (dragPointerId !== null) return;

  const element = event.currentTarget as HTMLElement;
  event.preventDefault();
  dragging = true;
  dragPointerId = event.pointerId;
  splitterElement = element;
  try {
    element.setPointerCapture(event.pointerId);
  } catch {
    // 指针可能已经释放，忽略即可
  }

  window.addEventListener('pointermove', onDrag, { passive: false });
  window.addEventListener('pointerup', endDrag);
  window.addEventListener('pointercancel', endDrag);
}

function onDrag(event: PointerEvent): void {
  if (!dragging || event.pointerId !== dragPointerId || !panes.value) return;
  event.preventDefault();
  const rect = panes.value.getBoundingClientRect();
  const ratio = stacked.value
    ? (event.clientY - rect.top) / rect.height
    : (event.clientX - rect.left) / rect.width;
  splitRatio.value = clampSplitRatio(ratio);
  scheduleSplitPersist();
  view?.requestMeasure();
}

function endDrag(event?: PointerEvent): void {
  if (event && dragPointerId !== null && event.pointerId !== dragPointerId) return;
  if (!dragging) return;

  dragging = false;
  if (
    splitterElement &&
    dragPointerId !== null &&
    splitterElement.hasPointerCapture?.(dragPointerId)
  ) {
    try {
      splitterElement.releasePointerCapture(dragPointerId);
    } catch {
      // 指针可能已经释放
    }
  }
  dragPointerId = null;
  splitterElement = null;

  window.removeEventListener('pointermove', onDrag);
  window.removeEventListener('pointerup', endDrag);
  window.removeEventListener('pointercancel', endDrag);
  persistSplitRatio();
  view?.requestMeasure();
  void nextTick(syncFromEditor);
}

/* =============================== 生命周期 =============================== */

function createView(): void {
  if (!editorHost.value) return;

  view = new EditorView({
    parent: editorHost.value,
    state: EditorState.create({
      doc: props.modelValue,
      extensions: [
        basicSetup,
        Prec.high(
          keymap.of([
            { key: 'Mod-k', run: () => openLinkDialog() },
            { key: 'Mod-Shift-k', run: (editor) => insertCodeBlock(editor) },
            { key: 'Mod-f', run: () => openSearch() },
          ]),
        ),
        keymap.of([indentWithTab]),
        search(),
        settingsCompartment.of(editorSettings()),
        markdown(),
        theme,
        syntaxHighlighting(markdownHighlight),
        editorAutocomplete,
        EditorView.domEventHandlers({
          paste(event) {
            const files = imageFiles(event.clipboardData?.files);
            if (files.length === 0) return false;
            event.preventDefault();
            void uploadImages(files);
            return true;
          },
          drop(event) {
            const files = imageFiles(event.dataTransfer?.files);
            if (files.length === 0) return false;
            event.preventDefault();
            void uploadImages(files);
            return true;
          },
        }),
        EditorView.updateListener.of((update) => {
          trackStats(update);
          refreshHistoryState();
          if (searchOpen.value) refreshSearchCounts();
          if (!update.docChanged || applying) return;
          const value = update.state.doc.toString();
          knownDocValue = value;
          emit('change', value);
          scheduleRender(value);
        }),
      ],
    }),
  });

  knownDocValue = props.modelValue;
  syncStats(view.state);
  refreshHistoryState();
  view.scrollDOM.addEventListener('scroll', onEditorScroll, { passive: true });
}

onMounted(async () => {
  renderPreview(props.modelValue);
  createView();
  await nextTick();
  view?.requestMeasure();
  syncFromEditor();

  const body = previewBody.value;
  if (body) {
    // 图片懒加载会改变高度，details 展开同理，都要重新采样锚点
    body.addEventListener('load', onPreviewLayoutChange, true);
    body.addEventListener('toggle', onPreviewLayoutChange, true);
    if (typeof ResizeObserver !== 'undefined') {
      previewObserver = new ResizeObserver(onPreviewLayoutChange);
      previewObserver.observe(body);
    }
  }
});

watch(
  () => props.modelValue,
  (value) => {
    if (!view || value === knownDocValue) return;
    knownDocValue = value;
    cancelRender();
    pendingRenderSource = value;
    // 只有外部真正替换了整篇文档时才重置光标和滚动位置
    applying = true;
    view.dispatch({
      changes: { from: 0, to: view.state.doc.length, insert: value },
      selection: { anchor: 0 },
      effects: EditorView.scrollIntoView(0, { y: 'start' }),
    });
    applying = false;
    renderPreview(value);
    if (previewScroll.value) previewScroll.value.scrollTop = 0;
    void nextTick(syncFromEditor);
  },
);

watch(mode, async () => {
  invalidateAnchors();
  await nextTick();
  view?.requestMeasure();
  syncFromEditor();
});

watch([wrap, tabSize], () => {
  view?.dispatch({ effects: settingsCompartment.reconfigure(editorSettings()) });
});

watch(fontSize, async () => {
  invalidateAnchors();
  await nextTick();
  view?.requestMeasure();
  syncFromEditor();
});

let searchDebounceTimer: number | null = null;

function scheduleSearchFromInput(): void {
  if (searchDebounceTimer !== null) window.clearTimeout(searchDebounceTimer);
  searchDebounceTimer = window.setTimeout(() => {
    searchDebounceTimer = null;
    if (searchOpen.value && !suppressSearchWatch) runSearch(true);
  }, 120);
}

watch([searchQuery, searchCaseSensitive], () => {
  if (!searchOpen.value || suppressSearchWatch) return;
  scheduleSearchFromInput();
});

watch(storedSplitRatio, (value) => {
  if (splitPersistTimer !== null) return;
  const next = clampSplitRatio(Number(value) || 0.5);
  if (next !== splitRatio.value) splitRatio.value = next;
});

watch([stacked, splitRatio], async () => {
  invalidateAnchors();
  await nextTick();
  view?.requestMeasure();
  syncFromEditor();
});

onBeforeUnmount(() => {
  if (dragging) endDrag();
  cancelRender();
  if (searchDebounceTimer !== null) {
    window.clearTimeout(searchDebounceTimer);
    searchDebounceTimer = null;
  }
  if (splitPersistTimer !== null) {
    window.clearTimeout(splitPersistTimer);
    splitPersistTimer = null;
  }
  persistSplitRatio();
  if (syncTimer !== null) window.clearTimeout(syncTimer);
  if (editorScrollFrame !== null) window.cancelAnimationFrame(editorScrollFrame);
  if (previewScrollFrame !== null) window.cancelAnimationFrame(previewScrollFrame);
  previewObserver?.disconnect();
  previewObserver = null;
  const body = previewBody.value;
  body?.removeEventListener('load', onPreviewLayoutChange, true);
  body?.removeEventListener('toggle', onPreviewLayoutChange, true);
  window.removeEventListener('pointermove', onDrag);
  window.removeEventListener('pointerup', endDrag);
  window.removeEventListener('pointercancel', endDrag);
  view?.scrollDOM.removeEventListener('scroll', onEditorScroll);
  view?.destroy();
  view = null;
});

function focus(): void {
  view?.focus();
}

defineExpose({ focus });
</script>

<template>
  <div ref="root" class="note-editor" :class="{ compact }" :style="{ '--split-ratio': splitRatio }">
    <div class="toolbar">
      <div class="mode-tabs" role="group" aria-label="编辑模式">
        <button
          class="mode-tab"
          :class="{ active: mode === 'edit' }"
          title="只看编辑框"
          @click="mode = 'edit'"
        >
          编辑
        </button>
        <button
          class="mode-tab"
          :class="{ active: mode === 'split' }"
          title="一边编辑，一边预览"
          @click="mode = 'split'"
        >
          分屏
        </button>
        <button
          class="mode-tab"
          :class="{ active: mode === 'preview' }"
          title="只看渲染效果"
          @click="mode = 'preview'"
        >
          预览
        </button>
      </div>

      <div class="tools">
        <button class="tool" title="撤销" :disabled="!canUndo" @click="undoEdit">
          <IconUndo />
        </button>
        <button class="tool" title="重做" :disabled="!canRedo" @click="redoEdit">
          <IconRedo />
        </button>
        <button class="tool" :class="{ on: searchOpen }" title="搜索 (Ctrl+F)" @click="openSearch">
          <IconSearch />
        </button>
        <span class="divider" />
        <button class="tool" title="创建链接 (Ctrl+K)" @click="openLinkDialog"><IconLink /></button>
        <button class="tool" title="插入代码块 (Ctrl+Shift+K)" @click="insertCodeBlockFromToolbar">
          <IconSquareCode />
        </button>
        <button class="tool" title="上传图片" @click="pickImage"><IconImagePlus /></button>
        <button class="tool" title="插入表格" @click="openTableDialog"><IconTable /></button>
        <button class="tool" :class="{ on: wrap }" title="自动换行" @click="wrap = !wrap">
          <IconWrapText />
        </button>
        <div class="tab-field" title="Tab 宽度">
          Tab
          <NSelect
            v-model:value="tabSize"
            size="tiny"
            :options="tabSizeOptions"
            :virtual-scroll="false"
            :consistent-menu-width="false"
            class="tab-size-select"
            :menu-props="{ class: 'tab-size-select-menu' }"
          />
        </div>
        <span class="divider" />
        <button
          class="tool"
          title="减小字号"
          :disabled="fontSize <= 12"
          @click="changeFontSize(-1)"
        >
          <IconMinus />
        </button>
        <span class="font-size">{{ fontSize }}</span>
        <button class="tool" title="增大字号" :disabled="fontSize >= 20" @click="changeFontSize(1)">
          <IconPlus />
        </button>
      </div>
    </div>

    <div
      ref="panes"
      class="panes"
      :class="{ split: mode === 'split', stacked: mode === 'split' && stacked }"
    >
      <section v-show="mode !== 'preview'" class="pane editor-pane">
        <div
          ref="editorHost"
          class="editor-host"
          :class="{ 'search-open': searchOpen }"
          :style="{ '--note-font-size': `${fontSize}px` }"
        />
      </section>

      <div
        v-if="mode === 'split'"
        class="splitter"
        :class="{ horizontal: stacked }"
        role="separator"
        :aria-orientation="stacked ? 'horizontal' : 'vertical'"
        @pointerdown="startDrag"
      />

      <section
        v-show="mode !== 'edit'"
        ref="previewScroll"
        class="pane preview-pane"
        @scroll.passive="onPreviewScroll"
      >
        <div
          ref="previewBody"
          class="preview-body note-preview"
          :style="{ fontSize: `${fontSize}px` }"
          @click="onPreviewImageClick"
          @keydown="onPreviewImageKeydown"
        >
          <div
            v-for="(block, index) in blocks"
            :key="`${block.line}-${index}`"
            class="md-block"
            :data-line="block.line"
            @click="onPreviewBlockClick"
          >
            <div class="md-block-body" v-html="block.html" />
          </div>
          <CatEmpty
            v-if="blocks.length === 0"
            size="xs"
            text="预览还是空的"
            hint="开始写点什么，猫在稿纸上等你"
          />
        </div>
      </section>
    </div>

    <EditorFoot
      :lines="lines"
      :chars="chars"
      :selected-chars="selectedChars"
      :line="line"
      :column="column"
      ext="MD"
    >
      <span v-if="updatedText" class="foot-meta">
        <IconClock />
        最近修改 {{ updatedText }}
      </span>
    </EditorFoot>

    <input ref="imageInput" type="file" accept="image/*" multiple hidden @change="onImageChange" />

    <EditorSearch
      v-if="searchOpen"
      v-model="searchQuery"
      v-model:case-sensitive="searchCaseSensitive"
      :total="searchTotal"
      :current="searchIndex"
      placeholder="在当前笔记中搜索…"
      @next="searchNext"
      @prev="searchPrev"
      @close="closeSearch"
    />

    <FormDialog
      :show="tableOpen"
      title="插入表格"
      width="sm"
      @mask-click="confirmTableMask"
      @esc="closeTableNow"
      @update:show="(value) => !value && closeTableNow()"
    >
      <NForm label-placement="top" size="small">
        <FormField label="行数">
          <NInputNumber v-model:value="tableRows" :min="1" :max="20" />
        </FormField>
        <FormField label="列数">
          <NInputNumber v-model:value="tableCols" :min="1" :max="10" />
        </FormField>
      </NForm>
      <template #footer>
        <FormActions submit-text="插入" @cancel="closeTableNow()" @submit="insertTable" />
      </template>
    </FormDialog>

    <FormDialog
      :show="linkOpen"
      title="创建链接"
      width="sm"
      @mask-click="confirmLinkMask"
      @esc="closeLinkNow"
      @update:show="(value) => !value && closeLinkNow()"
    >
      <NForm label-placement="top" size="small">
        <FormField label="链接文字">
          <NInput v-model:value="linkText" placeholder="链接文字" />
        </FormField>
        <FormField label="链接地址">
          <NInput
            ref="linkUrlInput"
            v-model:value="linkUrl"
            placeholder="https://"
            @keydown.enter="insertLink"
          />
        </FormField>
      </NForm>
      <template #footer>
        <FormActions submit-text="插入" @cancel="closeLinkNow()" @submit="insertLink" />
      </template>
    </FormDialog>
  </div>
</template>

<style scoped>
.note-editor {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
  position: relative;
}

.note-editor :deep(.editor-search) {
  top: 2.75rem;
}

.toolbar {
  display: flex;
  flex-shrink: 0;
  gap: 0.5rem;
  align-items: center;
  justify-content: space-between;
  padding: 0.375rem 0.75rem;
  overflow-x: auto;
  scrollbar-width: none;
  border-bottom: 1px solid var(--h-border);
}

.toolbar::-webkit-scrollbar {
  display: none;
}

.note-editor.compact .toolbar {
  gap: 0.25rem;
  padding: 0.375rem 0.5rem;
}

.note-editor.compact .mode-tab {
  padding: 0.1875rem 0.5rem;
}

.note-editor.compact .tool {
  width: 1.625rem;
}

.note-editor.compact .divider {
  margin: 0 0.125rem;
}

.note-editor.compact .tab-field .tab-size-select {
  width: 3rem;
}

.mode-tabs {
  display: flex;
  flex-shrink: 0;
  gap: 0.125rem;
  padding: 0.125rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.mode-tab {
  flex-shrink: 0;
  padding: 0.1875rem 0.625rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
  transition: all 0.12s ease;
}

.mode-tab:hover {
  color: var(--h-text-strong);
}

.mode-tab.active {
  color: var(--h-primary);
  background: var(--h-primary-soft);
  box-shadow: inset 0 0 0 1px var(--h-primary-border);
}

.tools {
  display: flex;
  flex-shrink: 0;
  gap: 0.125rem;
  align-items: center;
}

.tool {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
  font-size: 0.875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
  transition: all 0.12s ease;
}

.tool:hover:not(:disabled) {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.tool:disabled {
  cursor: not-allowed;
  opacity: 0.35;
}

.tool.on {
  color: var(--h-primary);
  background: var(--h-primary-soft);
}

.tab-field {
  display: flex;
  flex-shrink: 0;
  gap: 0.25rem;
  align-items: center;
  height: 1.75rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.tab-field .tab-size-select {
  flex: none;
  width: 3.5rem;
}

.divider {
  width: 1px;
  height: 1rem;
  margin: 0 0.25rem;
  background: var(--h-border);
}

.font-size {
  min-width: 1.25rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  text-align: center;
}

.foot-meta {
  display: inline-flex;
  gap: 0.25rem;
  align-items: center;
}

.foot-meta svg {
  width: 0.75rem;
  height: 0.75rem;
}

.panes {
  display: flex;
  flex: 1;
  min-height: 0;
}

.pane {
  display: flex;
  flex: 1 1 0;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
}

.panes.split .editor-pane {
  flex: 0 0 calc(var(--split-ratio) * 100% - 0.1875rem);
}

.panes.split.stacked {
  flex-direction: column;
}

.panes.split.stacked .editor-pane {
  flex: 0 0 calc(var(--split-ratio) * 100% - 0.1875rem);
}

.editor-host {
  flex: 1;
  min-height: 0;
  overflow: hidden;
}

.editor-host:deep(.cm-editor) {
  height: 100%;
}

.editor-host:deep(.cm-scroller) {
  overflow: auto;
}

.editor-host.search-open :deep(.cm-content) {
  padding-top: 3.25rem !important;
}

.splitter {
  position: relative;
  z-index: 2;
  flex: 0 0 0.375rem;
  cursor: col-resize;
  background: transparent;
  border-right: 1px solid var(--h-border);
  border-left: 1px solid var(--h-border);
  touch-action: none;
  user-select: none;
  transition: background 0.12s ease;
}

.splitter::before {
  position: absolute;
  inset: 0;
  content: '';
}

.splitter:hover {
  background: var(--h-primary-soft);
}

.splitter.horizontal {
  cursor: row-resize;
  border: 0;
  border-top: 1px solid var(--h-border);
  border-bottom: 1px solid var(--h-border);
}

@media (pointer: coarse) {
  /* 触摸端扩大可拖动区域，视觉上仍保持细线 */
  .splitter::before {
    inset: 0 -0.75rem;
  }

  .splitter.horizontal::before {
    inset: -0.75rem 0;
  }
}

.preview-pane {
  overflow-y: auto;
}

.preview-body {
  min-height: 100%;
  padding: 0.875rem 1rem 4rem;
  color: var(--h-text);
  line-height: 1.75;
}

.preview-empty {
  padding: 1rem 0 0 3rem;
  margin: 0;
  color: var(--h-text-dim);
}

.md-block-body {
  min-width: 0;
}

:deep(.note-preview > .md-block + .md-block) {
  margin-top: 0.125rem;
}

:deep(.note-preview > *) {
  margin-top: 0;
  margin-bottom: 0;
}

/* ------------------------------ 预览排版 ------------------------------ */

:deep(.note-preview h1),
:deep(.note-preview h2),
:deep(.note-preview h3),
:deep(.note-preview h4),
:deep(.note-preview h5),
:deep(.note-preview h6) {
  font-weight: 600;
  line-height: 1.35;
  color: var(--h-text-strong);
}

:deep(.note-preview h1) {
  margin: 0.6em 0 0.35em;
  font-size: 1.75em;
}

:deep(.note-preview h2) {
  margin: 0.55em 0 0.3em;
  font-size: 1.375em;
}

:deep(.note-preview h3) {
  margin: 0.5em 0 0.25em;
  font-size: 1.15em;
}

:deep(.note-preview h4),
:deep(.note-preview h5),
:deep(.note-preview h6) {
  margin: 0.4em 0 0.2em;
  font-size: 1em;
}

:deep(.md-block-body > :first-child) {
  margin-top: 0;
}

:deep(.md-block-body > :last-child) {
  margin-bottom: 0;
}

:deep(.note-preview p) {
  margin: 0.35em 0;
}

:deep(.note-preview ul),
:deep(.note-preview ol) {
  padding-left: 1.375rem;
  margin: 0.35em 0;
}

:deep(.note-preview li) {
  margin: 0.15em 0;
}

:deep(.note-preview li > p) {
  margin: 0;
}

:deep(.note-preview blockquote) {
  padding: 0.25rem 0 0.25rem 0.875rem;
  margin: 0.6em 0;
  color: var(--h-text-dim);
  border-left: 3px solid var(--h-primary-border);
}

:deep(.note-preview blockquote > :first-child) {
  margin-top: 0;
}

:deep(.note-preview blockquote > :last-child) {
  margin-bottom: 0;
}

:deep(.note-preview code) {
  padding: 0.125rem 0.3125rem;
  font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  font-size: 0.88em;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.3125rem;
}

:deep(.note-preview pre) {
  padding: 0.875rem 1rem;
  margin: 0.6em 0;
  overflow-x: auto;
  font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  font-size: 0.8125rem;
  line-height: 1.6;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.625rem;
}

:deep(.note-preview pre code) {
  padding: 0;
  background: transparent;
  border: 0;
}

:deep(.note-preview mark) {
  padding: 0 0.15em;
  color: inherit;
  background: color-mix(in oklab, var(--h-warning) 45%, transparent);
  border-radius: 0.2em;
}

:deep(.note-preview table) {
  display: block;
  width: 100%;
  margin: 0.6em 0;
  overflow-x: auto;
  border-collapse: collapse;
}

:deep(.note-preview th),
:deep(.note-preview td) {
  min-width: 4rem;
  padding: 0.375rem 0.625rem;
  text-align: left;
  vertical-align: top;
  border: 1px solid var(--h-border);
}

:deep(.note-preview th) {
  font-weight: 600;
  background: var(--h-surface-2);
}

:deep(.note-preview tr:nth-child(even) td) {
  background: color-mix(in oklab, var(--h-text) 2.5%, transparent);
}

:deep(.note-preview a) {
  color: var(--h-primary);
  text-decoration: underline;
  text-underline-offset: 0.15em;
}

:deep(.note-preview hr) {
  margin: 1em 0;
  border: 0;
  border-top: 1px solid var(--h-border);
}

:deep(.note-preview img) {
  max-width: 100%;
  border-radius: 0.5rem;
}

:deep(.note-preview img[data-original]) {
  cursor: zoom-in;
}

:deep(.note-preview img[data-external]) {
  cursor: pointer;
}

:deep(.note-preview img:focus-visible) {
  outline: 2px solid var(--h-primary-border);
  outline-offset: 2px;
}

:deep(.note-preview ul.contains-task-list) {
  padding-left: 0.25rem;
  list-style: none;
}

:deep(.note-preview li.task-list-item) {
  display: flex;
  gap: 0.5rem;
  align-items: flex-start;
}

:deep(.note-preview li.task-list-item > label) {
  flex-shrink: 0;
  margin-top: 0.25em;
}

:deep(.note-preview input[type='checkbox']) {
  accent-color: var(--h-primary);
}

/* ::: tip / info / warning / danger 等容器 */
:deep(.note-preview .md-container) {
  padding: 0.5rem 0.75rem;
  margin: 0.6em 0;
  background: var(--h-surface-2);
  border-left: 3px solid var(--h-primary);
  border-radius: 0.375rem;
}

:deep(.note-preview .md-container-title) {
  display: flex;
  gap: 0.3em;
  align-items: center;
  margin: 0 0 0.25em;
  font-size: 0.9em;
  font-weight: 600;
  color: var(--h-primary);
}

:deep(.note-preview .md-container-title::before) {
  flex-shrink: 0;
  width: 0.45em;
  height: 0.45em;
  background: currentColor;
  border-radius: 50%;
  content: '';
}

:deep(.note-preview .md-container-tip) {
  background: color-mix(in oklab, var(--h-primary) 9%, transparent);
  border-left-color: var(--h-primary);
}

:deep(.note-preview .md-container-tip .md-container-title) {
  color: var(--h-primary);
}

:deep(.note-preview .md-container-info) {
  background: color-mix(in oklab, var(--md-info) 9%, transparent);
  border-left-color: var(--md-info);
}

:deep(.note-preview .md-container-info .md-container-title) {
  color: var(--md-info);
}

:deep(.note-preview .md-container-note) {
  background: color-mix(in oklab, var(--h-success) 9%, transparent);
  border-left-color: var(--h-success);
}

:deep(.note-preview .md-container-note .md-container-title) {
  color: var(--h-success);
}

:deep(.note-preview .md-container-warning) {
  background: color-mix(in oklab, var(--h-warning) 10%, transparent);
  border-left-color: var(--h-warning);
}

:deep(.note-preview .md-container-warning .md-container-title) {
  color: var(--h-warning);
}

:deep(.note-preview .md-container-danger) {
  background: color-mix(in oklab, var(--h-danger) 9%, transparent);
  border-left-color: var(--h-danger);
}

:deep(.note-preview .md-container-danger .md-container-title) {
  color: var(--h-danger);
}

/* ::: details 折叠内容 */
:deep(.note-preview .md-details) {
  padding: 0.5rem 0.75rem;
  margin: 0.6em 0;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

:deep(.note-preview .md-details > summary) {
  font-weight: 600;
  color: var(--h-text-strong);
  cursor: pointer;
  user-select: none;
}

:deep(.note-preview .md-details[open] > summary) {
  margin-bottom: 0.5rem;
}

:deep(.note-preview .md-details > summary::marker) {
  color: var(--h-primary);
}

/* 标题锚点 */
:deep(.note-preview .header-anchor) {
  margin-left: 0.35em;
  font-weight: 400;
  color: var(--h-text-dim);
  text-decoration: none;
  opacity: 0;
  transition: opacity 0.12s ease;
}

:deep(.note-preview h1:hover .header-anchor),
:deep(.note-preview h2:hover .header-anchor),
:deep(.note-preview h3:hover .header-anchor),
:deep(.note-preview h4:hover .header-anchor),
:deep(.note-preview h5:hover .header-anchor),
:deep(.note-preview h6:hover .header-anchor) {
  opacity: 0.75;
}

/* 新标签页链接 */
:deep(.note-preview a[target='_blank'])::after {
  margin-left: 0.15em;
  font-size: 0.8em;
  vertical-align: super;
  content: '↗';
  opacity: 0.65;
}

/* 插入 / 上标 / 下标 / 缩写 / 键盘 */
:deep(.note-preview ins) {
  text-decoration: underline;
  text-decoration-color: var(--h-success);
  text-underline-offset: 0.15em;
}

:deep(.note-preview sup),
:deep(.note-preview sub) {
  font-size: 0.75em;
  line-height: 0;
}

:deep(.note-preview abbr[title]) {
  text-decoration: underline dotted;
  text-underline-offset: 0.2em;
  cursor: help;
}

:deep(.note-preview kbd) {
  padding: 0.1em 0.35em;
  font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  font-size: 0.82em;
  color: var(--h-text-strong);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border-strong);
  border-bottom-width: 2px;
  border-radius: 0.3em;
}

/* 定义列表 */
:deep(.note-preview dl) {
  margin: 0.5em 0;
}

:deep(.note-preview dt) {
  font-weight: 600;
  color: var(--h-text-strong);
}

:deep(.note-preview dd) {
  margin: 0.15em 0 0.4em 1.25em;
  color: var(--h-text);
}

/* 脚注 */
:deep(.note-preview .footnotes) {
  padding-top: 0.6em;
  margin-top: 1em;
  font-size: 0.9em;
  border-top: 1px solid var(--h-border);
}

:deep(.note-preview .footnotes-sep) {
  display: none;
}

:deep(.note-preview .footnote-ref a),
:deep(.note-preview .footnote-backref) {
  color: var(--h-primary);
  text-decoration: none;
}

:deep(.note-preview .footnotes-list) {
  padding-left: 1.25rem;
}

/* highlight.js */
:deep(.note-preview .hljs-comment),
:deep(.note-preview .hljs-quote) {
  font-style: italic;
  color: var(--md-comment);
}

:deep(.note-preview .hljs-keyword),
:deep(.note-preview .hljs-selector-tag),
:deep(.note-preview .hljs-built_in),
:deep(.note-preview .hljs-name),
:deep(.note-preview .hljs-tag) {
  color: var(--md-keyword);
}

:deep(.note-preview .hljs-string),
:deep(.note-preview .hljs-title),
:deep(.note-preview .hljs-section),
:deep(.note-preview .hljs-attribute),
:deep(.note-preview .hljs-attr) {
  color: var(--md-string);
}

:deep(.note-preview .hljs-number),
:deep(.note-preview .hljs-literal),
:deep(.note-preview .hljs-variable),
:deep(.note-preview .hljs-template-variable),
:deep(.note-preview .hljs-params) {
  color: var(--md-number);
}

:deep(.note-preview .hljs-type),
:deep(.note-preview .hljs-class .hljs-title) {
  color: var(--md-type);
}

:deep(.note-preview .hljs-function .hljs-title),
:deep(.note-preview .hljs-title.function_) {
  color: var(--md-function);
}

:deep(.note-preview .hljs-link),
:deep(.note-preview .hljs-url) {
  color: var(--md-link);
}

@media (max-width: 767px) {
  .toolbar {
    padding: 0.375rem 0.5rem;
  }

  .preview-body {
    padding: 0.75rem 0.75rem 3rem;
  }
}
</style>
