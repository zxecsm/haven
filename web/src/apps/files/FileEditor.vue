<script setup lang="ts">
import { Compartment, EditorState, Prec, type Extension } from '@codemirror/state';
import { HighlightStyle, indentUnit, syntaxHighlighting } from '@codemirror/language';
import { search } from '@codemirror/search';
import { EditorView, keymap } from '@codemirror/view';
import {
  indentWithTab,
  redo,
  redoDepth,
  toggleComment,
  undo,
  undoDepth,
} from '@codemirror/commands';
import { tags as hlTags } from '@lezer/highlight';
import IconHistory from '~icons/lucide/history';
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
import { NButton, NSelect, useMessage } from 'naive-ui';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';

import { filesApi } from '@/api/files';
import EditorSearch from '@/components/EditorSearch.vue';
import CatEmpty from '@/components/CatEmpty.vue';
import { useSettingsStore } from '@/stores/settings';
import type { FileRevision, FileRevisionDetail } from '@/types/api';
import { applySearchQuery, countSearchMatches, selectSearchMatch } from '@/utils/editorSearch';
import { editorAutocomplete } from '@/utils/editorCompletion';
import { editorLanguage } from '@/utils/editorLanguage';
import DiffView from '@/components/DiffView.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import { recallEditorMemory, rememberEditorMemory } from './tabMemory';

const props = defineProps<{
  /** 所属标签页，切走再切回来时用它找回光标和滚动位置 */
  tabId: string;
  path: string;
  title: string;
  content: string;
  ext: string;
  dirty: boolean;
  saving: boolean;
  warning?: string;
}>();

const emit = defineEmits<{
  update: [content: string];
  save: [];
  close: [];
}>();

const message = useMessage();
const dialog = useSafeDialog();
const settings = useSettingsStore();

const host = ref<HTMLElement>();
let view: EditorView | null = null;
let applying = false;
let draftTimer: ReturnType<typeof setTimeout> | null = null;
const language = new Compartment();
const settingsCompartment = new Compartment();
const syntaxCompartment = new Compartment();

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

const wrap = useStorage('haven:editor:wrap', true);
const fontSize = useStorage('haven:editor:font', 14);
const tabSize = useStorage('haven:editor:tab', 2);
const tabSizeOptions = [2, 4, 8].map((value) => ({ label: `${value}`, value }));

function changeFontSize(delta: number): void {
  fontSize.value = Math.min(20, Math.max(12, (Number(fontSize.value) || 14) + delta));
}

const historyOpen = ref(false);
const historyLoading = ref(false);
const revisions = ref<FileRevision[]>([]);
const revisionDetail = ref<FileRevisionDetail | null>(null);
const diffLoading = ref(false);

function clearThisHistory(): void {
  dialog.warning({
    title: '清理历史',
    content: '确定清理该文件的全部保存历史吗？当前文件内容不会改变。',
    positiveText: '清理',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        const result = await filesApi.clearRevisions(props.path);
        revisions.value = [];
        revisionDetail.value = null;
        message.success(`已清理 ${result.removed} 版历史`);
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

function cleanupOrphanHistory(): void {
  dialog.warning({
    title: '清理失效历史',
    content: '将清理已经不存在的文件留下的历史记录，确定继续吗？',
    positiveText: '清理',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        const result = await filesApi.cleanupRevisions();
        message.success(`已清理 ${result.removed} 个失效文件的历史`);
        revisions.value = await filesApi.revisions(props.path);
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

const currentText = computed(() => props.content);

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

const languageExtension = computed<Extension>(() => editorLanguage(props.ext));

const theme = EditorView.theme({
  '&': {
    height: '100%',
    color: 'var(--h-text)',
    backgroundColor: 'transparent',
  },
  '&.cm-focused': { outline: 'none' },
  '.cm-scroller': {
    fontFamily: 'ui-monospace, SFMono-Regular, Consolas, "Liberation Mono", monospace',
    lineHeight: '1.7',
  },
  '.cm-content': { padding: '0.75rem 0', caretColor: 'var(--h-primary)' },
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
  // CodeMirror 用绘制层画选中背景，原生选中背景设为透明；
  // 文字颜色用主题令牌，避免深色下选中后变成黑字
  '.cm-line::selection, .cm-line ::selection, .cm-content ::selection': {
    backgroundColor: 'transparent',
    color: 'var(--selection-fg)',
  },
  '.cm-cursor, .cm-dropCursor': { borderLeftColor: 'var(--h-primary)' },
  '.cm-panels': {
    color: 'var(--h-text)',
    backgroundColor: 'var(--h-surface)',
  },
  '.cm-tooltip': {
    color: 'var(--h-text)',
    backgroundColor: 'var(--h-surface)',
    border: '1px solid var(--h-border)',
  },
});

/** 光标位置限制在文档范围内，避免换过内容后越界 */
function clampOffset(value: number): number {
  if (!Number.isFinite(value)) return 0;
  return Math.min(Math.max(0, Math.round(value)), props.content.length);
}

function createView(): void {
  if (!host.value) return;

  // 切回该标签页时沿用上次的光标和滚动位置；同一标签换了文件则重新从顶部开始
  const memory = recallEditorMemory(props.tabId);
  const restore = memory && memory.path === props.path ? memory : null;

  view = new EditorView({
    parent: host.value,
    state: EditorState.create({
      doc: props.content,
      selection: restore
        ? { anchor: clampOffset(restore.anchor), head: clampOffset(restore.head) }
        : undefined,
      extensions: [
        basicSetup,
        keymap.of([indentWithTab]),
        Prec.high(
          keymap.of([
            { key: 'Mod-f', run: () => openSearch() },
            { key: 'Mod-/', run: toggleComment },
          ]),
        ),
        search(),
        theme,
        syntaxCompartment.of(syntaxExtension()),
        settingsCompartment.of(settingsExtension()),
        language.of(languageExtension.value),
        editorAutocomplete,
        EditorView.updateListener.of((update) => {
          refreshHistoryState();
          if (searchOpen.value) refreshSearchCounts();
          if (!update.docChanged || applying) return;
          const content = update.state.doc.toString();
          emit('update', content);
          scheduleDraft(content);
        }),
      ],
    }),
    scrollTo: restore?.scroll,
  });

  refreshHistoryState();
}

/** 切换标签时替换文档，不触发 update 事件 */
function setDocument(content: string): void {
  if (!view) return;
  applying = true;
  view.dispatch({
    changes: { from: 0, to: view.state.doc.length, insert: content },
  });
  applying = false;
}

/** 编辑内容 1.2 秒后自动保存草稿，意外关闭也能恢复 */
function scheduleDraft(content: string): void {
  if (draftTimer) clearTimeout(draftTimer);
  const path = props.path;
  draftTimer = setTimeout(() => {
    void filesApi.saveDraft(path, content).catch(() => undefined);
  }, 1200);
}

async function checkDraft(): Promise<void> {
  const path = props.path;
  const draft = await filesApi.draft(path).catch(() => null);
  if (!draft || path !== props.path) return;

  if (draft.content === props.content) {
    void filesApi.removeDraft(path).catch(() => undefined);
    return;
  }

  dialog.warning({
    title: '发现未保存的草稿',
    content: `「${props.title}」有一份 ${new Date(draft.updatedAt).toLocaleString('zh-CN')} 的草稿，是否恢复？`,
    positiveText: '恢复草稿',
    negativeText: '忽略',
    onPositiveClick: () => {
      if (path !== props.path) return;
      setDocument(draft.content);
      emit('update', draft.content);
      message.success('草稿已恢复，记得保存');
    },
    onNegativeClick: () => {
      void filesApi.removeDraft(path).catch(() => undefined);
    },
  });
}

function applySettings(): void {
  view?.dispatch({ effects: settingsCompartment.reconfigure(settingsExtension()) });
}

async function openHistory(): Promise<void> {
  historyOpen.value = true;
  historyLoading.value = true;
  revisionDetail.value = null;
  try {
    revisions.value = await filesApi.revisions(props.path);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    historyLoading.value = false;
  }
}

async function compareRevision(revision: FileRevision): Promise<void> {
  diffLoading.value = true;
  try {
    revisionDetail.value = await filesApi.revision(revision.id);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    diffLoading.value = false;
  }
}

function restoreRevision(): void {
  const detail = revisionDetail.value;
  if (!detail) return;
  setDocument(detail.content);
  emit('update', detail.content);
  revisionDetail.value = null;
  historyOpen.value = false;
  message.success('已载入历史版本，保存后生效');
}

function closeEditor(): void {
  if (props.dirty) {
    const content = view?.state.doc.toString() ?? props.content;
    void filesApi.saveDraft(props.path, content).catch(() => undefined);
  }
  emit('close');
}

onMounted(() => {
  createView();
  void checkDraft();
});

watch(
  () => props.path,
  () => {
    if (draftTimer) clearTimeout(draftTimer);
    draftTimer = null;
    setDocument(props.content);
    view?.dispatch({ effects: language.reconfigure(languageExtension.value) });
    void checkDraft();
  },
);

watch([wrap, fontSize, tabSize], applySettings);

watch([searchQuery, searchCaseSensitive], () => {
  if (searchOpen.value && !suppressSearchWatch) runSearch(true);
});

watch(
  () => settings.isDark,
  () => {
    view?.dispatch({ effects: syntaxCompartment.reconfigure(syntaxExtension()) });
  },
);

onBeforeUnmount(() => {
  if (view) {
    const { anchor, head } = view.state.selection.main;
    rememberEditorMemory(props.tabId, {
      path: props.path,
      scroll: view.scrollSnapshot(),
      anchor,
      head,
    });
  }
  if (draftTimer) clearTimeout(draftTimer);
  if (props.dirty) {
    const content = view?.state.doc.toString() ?? props.content;
    void filesApi.saveDraft(props.path, content).catch(() => undefined);
  }
  view?.destroy();
  view = null;
});

function formatTime(ms: number): string {
  return new Date(ms).toLocaleString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  });
}

const lines = computed(() => (props.content.match(/\n/g)?.length ?? 0) + 1);
const chars = computed(() => props.content.length);
</script>

<template>
  <div class="editor">
    <header class="editor-head">
      <span class="path" :title="path">{{ path }}</span>
      <div class="head-actions">
        <span class="status" :class="{ dirty, saving }">
          {{ saving ? '保存中…' : dirty ? '未保存' : '已保存' }}
        </span>
        <button
          class="save-btn"
          title="保存 (Ctrl+S)"
          :disabled="!dirty || saving"
          @click="emit('save')"
        >
          <IconSave />
          <span>保存</span>
        </button>
        <button class="tool-opt head-opt" title="历史记录" @click="openHistory">
          <IconHistory />
          <span>历史</span>
        </button>
        <button class="close-btn" title="关闭文件，返回上一级" @click="closeEditor">
          <IconX />
          <span>关闭</span>
        </button>
      </div>
    </header>

    <div class="editor-tools">
      <button class="tool-opt" title="撤销" :disabled="!canUndo" @click="undoEdit">
        <IconUndo />
      </button>
      <button class="tool-opt" title="重做" :disabled="!canRedo" @click="redoEdit">
        <IconRedo />
      </button>
      <button
        class="tool-opt"
        :class="{ active: searchOpen }"
        title="搜索 (Ctrl+F)"
        @click="openSearch"
      >
        <IconSearch />
      </button>
      <button
        class="tool-opt"
        :class="{ active: wrap }"
        :title="wrap ? '关闭自动换行' : '开启自动换行'"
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
    </div>

    <div ref="host" class="editor-host" :class="{ 'search-open': searchOpen }" />

    <footer class="editor-foot">
      <span>{{ lines }} 行</span>
      <span>{{ chars }} 字符</span>
      <span>{{ ext.toUpperCase() || 'TEXT' }}</span>
    </footer>

    <div v-if="warning" class="config-warning">
      {{ warning }}
    </div>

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

    <FormDialog v-model:show="historyOpen" title="编辑历史" width="md" mask-closable close-on-esc>
      <p v-if="historyLoading || diffLoading" class="history-hint">加载中…</p>
      <template v-else-if="revisionDetail">
        <DiffView
          :old-text="revisionDetail.content"
          :new-text="currentText"
          :old-label="`历史版本 ${formatTime(revisionDetail.createdAt)}`"
          new-label="当前编辑内容"
        />
      </template>
      <CatEmpty
        v-else-if="revisions.length === 0"
        size="xs"
        text="还没有保存历史"
        hint="保存后这里会出现历史版本"
      />
      <div v-else class="history-list">
        <div v-for="revision in revisions" :key="revision.id" class="history-row">
          <span class="history-time">{{ formatTime(revision.createdAt) }}</span>
          <span class="history-size">{{ revision.size }} 字节</span>
          <NButton size="tiny" @click="compareRevision(revision)">对比</NButton>
        </div>
      </div>
      <template #footer>
        <div class="history-actions">
          <template v-if="revisionDetail">
            <NButton size="small" @click="revisionDetail = null">返回列表</NButton>
            <NButton size="small" type="primary" @click="restoreRevision">恢复此版本</NButton>
          </template>
          <template v-else>
            <NButton size="small" @click="cleanupOrphanHistory">清理失效历史</NButton>
            <NButton size="small" @click="clearThisHistory">清理此文件历史</NButton>
            <NButton size="small" @click="historyOpen = false">关闭</NButton>
          </template>
        </div>
      </template>
    </FormDialog>
  </div>
</template>

<style scoped>
.editor {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  position: relative;
}

.editor :deep(.editor-search) {
  top: 4.5rem;
}

.editor-head {
  display: flex;
  flex-shrink: 0;
  gap: 0.75rem;
  align-items: center;
  height: 2.25rem;
  padding: 0 0.75rem;
  border-bottom: 1px solid var(--h-border);
}

.head-actions {
  display: flex;
  flex-shrink: 0;
  gap: 0.375rem;
  align-items: center;
}

.path {
  flex: 1;
  overflow: hidden;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.status {
  flex-shrink: 0;
  font-size: 0.6875rem;
  color: var(--h-success);
}

.status.dirty {
  color: var(--h-warning);
}

.status.saving {
  color: var(--h-primary);
}

.save-btn {
  display: flex;
  flex-shrink: 0;
  gap: 0.25rem;
  align-items: center;
  height: 1.625rem;
  padding: 0 0.5rem;
  font-size: 0.6875rem;
  color: var(--h-on-primary);
  cursor: pointer;
  background: var(--h-primary);
  border: 0;
  border-radius: 0.375rem;
}

.save-btn:disabled {
  color: var(--h-text-dim);
  cursor: not-allowed;
  background: var(--h-surface-2);
}

.close-btn {
  display: flex;
  flex-shrink: 0;
  gap: 0.25rem;
  align-items: center;
  height: 1.625rem;
  padding: 0 0.5rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.close-btn:hover {
  color: var(--h-danger);
  background: color-mix(in oklab, var(--h-danger) 12%, transparent);
  border-color: color-mix(in oklab, var(--h-danger) 40%, transparent);
}

.editor-tools {
  display: flex;
  flex-shrink: 0;
  flex-wrap: wrap;
  gap: 0.375rem;
  align-items: center;
  min-height: 2rem;
  padding: 0.25rem 0.75rem;
  border-bottom: 1px solid var(--h-border);
}

.tool-opt {
  display: flex;
  gap: 0.25rem;
  align-items: center;
  height: 1.5rem;
  padding: 0 0.4375rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid transparent;
  border-radius: 0.3125rem;
}

.tool-opt:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.tool-opt.active {
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.tool-opt.head-opt {
  flex-shrink: 0;
  height: 1.625rem;
  padding: 0 0.5rem;
  font-size: 0.6875rem;
}

.tool-opt:disabled {
  cursor: not-allowed;
  opacity: 0.35;
}

.tool-field {
  display: flex;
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

.history-hint {
  padding: 1rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
}

.history-list {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
  max-height: min(55vh, 28rem);
  padding-right: 0.25rem;
  overflow-y: auto;
}

.history-row {
  display: flex;
  gap: 0.75rem;
  align-items: center;
  padding: 0.375rem 0.5rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.history-time {
  flex: 1;
  font-size: 0.6875rem;
  color: var(--h-text);
}

.history-size {
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.history-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem;
  justify-content: flex-end;
}

.editor-host {
  flex: 1;
  min-height: 0;
  overflow: hidden;
}

.editor-host.search-open :deep(.cm-content) {
  padding-top: 3.25rem !important;
}

.editor-foot {
  display: flex;
  flex-shrink: 0;
  gap: 1rem;
  align-items: center;
  height: 1.625rem;
  padding: 0 0.75rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  border-top: 1px solid var(--h-border);
}

.config-warning {
  flex-shrink: 0;
  padding: 0.375rem 0.75rem;
  font-size: 0.625rem;
  line-height: 1.6;
  color: var(--h-warning);
  background: color-mix(in oklab, var(--h-warning) 12%, transparent);
  border-top: 1px solid color-mix(in oklab, var(--h-warning) 35%, transparent);
}
</style>
