<script setup lang="ts">
import { css } from '@codemirror/lang-css';
import { html } from '@codemirror/lang-html';
import { javascript } from '@codemirror/lang-javascript';
import { json } from '@codemirror/lang-json';
import { markdown } from '@codemirror/lang-markdown';
import { python } from '@codemirror/lang-python';
import { sql } from '@codemirror/lang-sql';
import { xml } from '@codemirror/lang-xml';
import { indentWithTab, redo, redoDepth, undo, undoDepth } from '@codemirror/commands';
import { HighlightStyle, indentUnit, syntaxHighlighting } from '@codemirror/language';
import { Compartment, EditorState, Prec, type Extension } from '@codemirror/state';
import { EditorView, keymap } from '@codemirror/view';
import { search } from '@codemirror/search';
import { tags as hlTags } from '@lezer/highlight';
import IconMinus from '~icons/lucide/minus';
import IconPlus from '~icons/lucide/plus';
import IconRedo from '~icons/lucide/redo-2';
import IconSave from '~icons/lucide/save';
import IconSearch from '~icons/lucide/search';
import IconUndo from '~icons/lucide/undo-2';
import IconWrapText from '~icons/lucide/wrap-text';
import IconX from '~icons/lucide/x';
import { useStorage } from '@vueuse/core';
import { basicSetup } from 'codemirror';
import { NSelect } from 'naive-ui';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';

import EditorSearch from '@/components/EditorSearch.vue';
import { useSettingsStore } from '@/stores/settings';
import { applySearchQuery, countSearchMatches, selectSearchMatch } from '@/utils/editorSearch';

const props = defineProps<{
  path: string;
  title: string;
  content: string;
  ext: string;
  dirty: boolean;
  saving: boolean;
}>();

const emit = defineEmits<{
  update: [content: string];
  save: [];
  close: [];
}>();

const settings = useSettingsStore();
const host = ref<HTMLElement>();
const canUndo = ref(false);
const canRedo = ref(false);
const wrap = useStorage('haven:editor:wrap', true);
const fontSize = useStorage('haven:editor:font', 14);
const tabSize = useStorage('haven:editor:tab', 2);
const tabSizeOptions = [2, 4, 8].map((value) => ({ label: `${value}`, value }));

let view: EditorView | null = null;
let applying = false;

const searchOpen = ref(false);
const searchQuery = ref('');
const searchCaseSensitive = ref(false);
const searchTotal = ref(0);
const searchIndex = ref(-1);
let suppressSearchWatch = false;

const language = new Compartment();
const settingsCompartment = new Compartment();
const syntaxCompartment = new Compartment();

const lightHighlight = HighlightStyle.define([
  {
    tag: [hlTags.keyword, hlTags.controlKeyword, hlTags.moduleKeyword],
    color: '#7c3aed',
    fontWeight: '600',
  },
  { tag: [hlTags.string, hlTags.special(hlTags.string)], color: '#047857' },
  { tag: [hlTags.number, hlTags.bool, hlTags.null], color: '#b45309' },
  {
    tag: [hlTags.comment, hlTags.lineComment, hlTags.blockComment],
    color: '#64748b',
    fontStyle: 'italic',
  },
  {
    tag: [hlTags.function(hlTags.variableName), hlTags.function(hlTags.propertyName)],
    color: '#1d4ed8',
  },
  { tag: [hlTags.variableName, hlTags.definition(hlTags.variableName)], color: '#0f172a' },
  { tag: [hlTags.typeName, hlTags.className], color: '#0e7490' },
  { tag: [hlTags.tagName], color: '#be123c' },
  { tag: [hlTags.attributeName], color: '#a21caf' },
  { tag: [hlTags.heading], color: '#0f172a', fontWeight: '700' },
  { tag: [hlTags.link, hlTags.url], color: '#0369a1', textDecoration: 'underline' },
  { tag: [hlTags.emphasis], fontStyle: 'italic' },
  { tag: [hlTags.strong], fontWeight: '700' },
  { tag: [hlTags.meta, hlTags.processingInstruction], color: '#475569' },
  { tag: [hlTags.invalid], color: '#b91c1c' },
]);

const darkHighlight = HighlightStyle.define([
  {
    tag: [hlTags.keyword, hlTags.controlKeyword, hlTags.moduleKeyword],
    color: '#c084fc',
    fontWeight: '600',
  },
  { tag: [hlTags.string, hlTags.special(hlTags.string)], color: '#6ee7b7' },
  { tag: [hlTags.number, hlTags.bool, hlTags.null], color: '#fbbf24' },
  {
    tag: [hlTags.comment, hlTags.lineComment, hlTags.blockComment],
    color: '#94a3b8',
    fontStyle: 'italic',
  },
  {
    tag: [hlTags.function(hlTags.variableName), hlTags.function(hlTags.propertyName)],
    color: '#60a5fa',
  },
  { tag: [hlTags.variableName, hlTags.definition(hlTags.variableName)], color: '#e2e8f0' },
  { tag: [hlTags.typeName, hlTags.className], color: '#38bdf8' },
  { tag: [hlTags.tagName], color: '#f472b6' },
  { tag: [hlTags.attributeName], color: '#facc15' },
  { tag: [hlTags.heading], color: '#f8fafc', fontWeight: '700' },
  { tag: [hlTags.link, hlTags.url], color: '#22d3ee', textDecoration: 'underline' },
  { tag: [hlTags.emphasis], fontStyle: 'italic' },
  { tag: [hlTags.strong], fontWeight: '700' },
  { tag: [hlTags.meta, hlTags.processingInstruction], color: '#cbd5e1' },
  { tag: [hlTags.invalid], color: '#f87171' },
]);

function syntaxExtension(): Extension {
  return syntaxHighlighting(settings.isDark ? darkHighlight : lightHighlight);
}

function settingsExtension(): Extension {
  const tab = Math.min(8, Math.max(2, Number(tabSize.value) || 2));
  return [
    wrap.value ? EditorView.lineWrapping : [],
    Prec.highest([EditorState.tabSize.of(tab), indentUnit.of(' '.repeat(tab))]),
    EditorView.theme({
      '.cm-scroller': { fontSize: `${Math.min(20, Math.max(12, Number(fontSize.value) || 14))}px` },
    }),
  ];
}

const languageExtension = computed<Extension>(() => {
  const ext = props.ext.toLowerCase();
  switch (ext) {
    case 'js':
    case 'mjs':
    case 'cjs':
    case 'jsx':
      return javascript({ jsx: true });
    case 'ts':
    case 'tsx':
      return javascript({ typescript: true, jsx: ext === 'tsx' });
    case 'json':
    case 'jsonc':
      return json();
    case 'md':
    case 'markdown':
      return markdown();
    case 'html':
    case 'htm':
    case 'vue':
    case 'svelte':
      return html();
    case 'css':
    case 'scss':
    case 'less':
      return css();
    case 'py':
      return python();
    case 'sql':
      return sql();
    case 'xml':
    case 'svg':
      return xml();
    default:
      return [];
  }
});

const theme = EditorView.theme({
  '&': { height: '100%', color: 'var(--h-text)', backgroundColor: 'transparent' },
  '&.cm-focused': { outline: 'none' },
  '.cm-scroller': {
    fontFamily: 'ui-monospace, SFMono-Regular, Consolas, "Liberation Mono", monospace',
    lineHeight: '1.65',
  },
  '.cm-content': { padding: '0.75rem 0', caretColor: 'var(--h-primary)' },
  '.cm-gutters': {
    color: 'var(--h-text-dim)',
    backgroundColor: 'transparent',
    border: 'none',
    paddingRight: '0.5rem',
  },
  '.cm-activeLine': { backgroundColor: 'color-mix(in oklab, var(--h-text) 4%, transparent)' },
  '.cm-activeLineGutter': { color: 'var(--h-text)', backgroundColor: 'transparent' },
  '.cm-selectionBackground, &.cm-focused .cm-selectionBackground': {
    backgroundColor: 'var(--selection-bg)',
  },
  '.cm-cursor, .cm-dropCursor': { borderLeftColor: 'var(--h-primary)' },
  '.cm-panels': { color: 'var(--h-text)', backgroundColor: 'var(--h-surface)' },
  '.cm-tooltip': {
    color: 'var(--h-text)',
    backgroundColor: 'var(--h-surface)',
    border: '1px solid var(--h-border)',
  },
});

function refreshHistoryState(): void {
  if (!view) return;
  canUndo.value = undoDepth(view.state) > 0;
  canRedo.value = redoDepth(view.state) > 0;
}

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

function createView(): void {
  if (!host.value || view) return;
  view = new EditorView({
    parent: host.value,
    state: EditorState.create({
      doc: props.content,
      extensions: [
        basicSetup,
        search(),
        keymap.of([indentWithTab]),
        Prec.high(
          keymap.of([
            {
              key: 'Mod-s',
              run: () => {
                emit('save');
                return true;
              },
            },
            { key: 'Mod-f', run: () => openSearch() },
          ]),
        ),
        theme,
        syntaxCompartment.of(syntaxExtension()),
        settingsCompartment.of(settingsExtension()),
        language.of(languageExtension.value),
        EditorView.updateListener.of((update) => {
          refreshHistoryState();
          if (!update.docChanged || applying) return;
          emit('update', update.state.doc.toString());
          if (searchOpen.value) refreshSearchCounts();
        }),
      ],
    }),
  });
  refreshHistoryState();
}

function setDocument(content: string): void {
  if (!view) return;
  applying = true;
  view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: content } });
  applying = false;
}

function undoEdit(): void {
  if (view) undo(view);
}

function redoEdit(): void {
  if (view) redo(view);
}

function changeFontSize(delta: number): void {
  fontSize.value = Math.min(20, Math.max(12, (Number(fontSize.value) || 14) + delta));
}

function applySettings(): void {
  view?.dispatch({ effects: settingsCompartment.reconfigure(settingsExtension()) });
}

watch(
  () => props.content,
  (content) => {
    if (view && content !== view.state.doc.toString()) setDocument(content);
  },
);

watch(
  () => [wrap.value, tabSize.value, fontSize.value],
  () => applySettings(),
);

watch(
  () => settings.isDark,
  () => {
    view?.dispatch({ effects: syntaxCompartment.reconfigure(syntaxExtension()) });
  },
);

watch([searchQuery, searchCaseSensitive], () => {
  if (searchOpen.value && !suppressSearchWatch) runSearch(true);
});

onMounted(createView);

onBeforeUnmount(() => {
  view?.destroy();
  view = null;
});

const lines = computed(() => (props.content.match(/\n/g)?.length ?? 0) + 1);
const chars = computed(() => props.content.length);
</script>

<template>
  <div class="editor">
    <header class="editor-head">
      <span class="path" :title="path">{{ path }}</span>
      <span class="status" :class="{ dirty, saving }">
        {{ saving ? '保存中…' : dirty ? '未保存' : '已保存' }}
      </span>
      <button class="close-btn" title="关闭编辑器" @click="emit('close')">
        <IconX />
        <span>关闭</span>
      </button>
    </header>

    <div class="editor-tools">
      <button class="tool-opt" title="撤销" :disabled="!canUndo" @click="undoEdit">
        <IconUndo />
      </button>
      <button class="tool-opt" title="重做" :disabled="!canRedo" @click="redoEdit">
        <IconRedo />
      </button>
      <button
        class="tool-opt icon-only"
        :class="{ active: searchOpen }"
        title="搜索 (Ctrl+F)"
        aria-label="搜索"
        @click="openSearch"
      >
        <IconSearch />
      </button>
      <button
        class="tool-opt icon-only"
        :class="{ active: wrap }"
        title="自动换行"
        aria-label="自动换行"
        @click="wrap = !wrap"
      >
        <IconWrapText />
      </button>
      <div class="tool-field">
        Tab
        <NSelect
          v-model:value="tabSize"
          size="tiny"
          :options="tabSizeOptions"
          :virtual-scroll="false"
          class="tab-size-select"
          :menu-props="{ class: 'tab-size-select-menu' }"
        />
      </div>
      <div class="zoom-group" title="字号">
        <button
          class="zoom-btn"
          title="减小字号"
          :disabled="fontSize <= 12"
          @click="changeFontSize(-1)"
        >
          <IconMinus />
        </button>
        <span class="font-size">{{ fontSize }}</span>
        <button
          class="zoom-btn"
          title="增大字号"
          :disabled="fontSize >= 20"
          @click="changeFontSize(1)"
        >
          <IconPlus />
        </button>
      </div>

      <span class="tools-spacer" />
      <button class="save-btn" :disabled="!dirty || saving" @click="emit('save')">
        <IconSave />
        <span>保存</span>
      </button>
    </div>

    <div ref="host" class="editor-host" :class="{ 'search-open': searchOpen }" />

    <EditorSearch
      v-if="searchOpen"
      v-model="searchQuery"
      v-model:case-sensitive="searchCaseSensitive"
      :total="searchTotal"
      :current="searchIndex"
      placeholder="在当前文件中搜索…"
      @next="searchNext"
      @prev="searchPrev"
      @close="closeSearch"
    />

    <footer class="editor-foot">
      <span>{{ lines }} 行</span>
      <span>{{ chars }} 字符</span>
      <span>{{ ext.toUpperCase() || 'TEXT' }}</span>
    </footer>
  </div>
</template>

<style scoped>
.editor {
  position: relative;
  display: flex;
  flex-direction: column;
  min-height: 0;
  height: 100%;
  background: var(--h-surface);
}

.editor-head {
  display: flex;
  flex-shrink: 0;
  gap: 0.5rem;
  align-items: center;
  padding: 0.4375rem 0.625rem;
  border-bottom: 1px solid var(--h-border);
}

.path {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.status {
  flex-shrink: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.status.dirty {
  color: var(--h-warning);
}

.close-btn {
  display: flex;
  flex-shrink: 0;
  gap: 0.1875rem;
  align-items: center;
  height: 1.5rem;
  padding: 0 0.4375rem;
  font-family: inherit;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 0.3125rem;
}

.close-btn:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.editor-tools {
  display: flex;
  flex-shrink: 0;
  gap: 0.3125rem;
  align-items: center;
  padding: 0.3125rem 0.625rem;
  overflow-x: auto;
  border-bottom: 1px solid var(--h-border);
}

.tool-opt {
  display: flex;
  flex-shrink: 0;
  gap: 0.1875rem;
  align-items: center;
  height: 1.5rem;
  padding: 0 0.4375rem;
  font-family: inherit;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid transparent;
  border-radius: 0.3125rem;
}

@media (hover: hover) {
  .tool-opt:hover:not(:disabled):not(.active) {
    color: var(--h-text-strong);
    background: var(--h-hover);
  }
}

.tool-opt.active {
  color: var(--h-primary);
  background: var(--h-primary-soft);
}

@media (hover: hover) {
  .tool-opt.active:hover:not(:disabled) {
    background: var(--h-primary-soft-hover);
  }
}

.tool-opt:disabled {
  cursor: not-allowed;
  opacity: 0.35;
}

.tool-opt.icon-only {
  justify-content: center;
  width: 1.5rem;
  padding: 0;
}

.tool-field {
  display: flex;
  flex-shrink: 0;
  gap: 0.25rem;
  align-items: center;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.tool-field .tab-size-select {
  flex: none;
  width: 3.5rem;
}

.zoom-group {
  display: flex;
  flex-shrink: 0;
  gap: 0.125rem;
  align-items: center;
}

.zoom-btn {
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

.zoom-btn:hover:not(:disabled) {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.zoom-btn:disabled {
  cursor: not-allowed;
  opacity: 0.35;
}

.font-size {
  min-width: 1.25rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  text-align: center;
}

.tools-spacer {
  flex: 1;
}

.save-btn {
  display: flex;
  flex-shrink: 0;
  gap: 0.1875rem;
  align-items: center;
  height: 1.5rem;
  padding: 0 0.5rem;
  font-family: inherit;
  font-size: 0.625rem;
  color: var(--h-on-primary);
  cursor: pointer;
  background: var(--h-primary);
  border: 0;
  border-radius: 0.3125rem;
}

.save-btn:disabled {
  cursor: not-allowed;
  opacity: 0.45;
}

.editor-host {
  flex: 1;
  min-height: 0;
  overflow: hidden;
}

.editor :deep(.editor-search) {
  top: 4.5rem;
}

.editor-host.search-open :deep(.cm-content) {
  padding-top: 3.25rem !important;
}

.editor-host :deep(.cm-editor) {
  height: 100%;
}

.editor-foot {
  display: flex;
  flex-shrink: 0;
  gap: 0.75rem;
  align-items: center;
  padding: 0.3125rem 0.625rem;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  border-top: 1px solid var(--h-border);
}
</style>
