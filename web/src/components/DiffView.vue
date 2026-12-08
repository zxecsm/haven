<script setup lang="ts">
import { diffLines } from 'diff';
import { computed } from 'vue';

const props = defineProps<{
  oldText: string;
  newText: string;
  oldLabel?: string;
  newLabel?: string;
}>();

interface DiffRow {
  kind: 'add' | 'del' | 'same';
  text: string;
  oldLine: number | null;
  newLine: number | null;
}

const MAX_ROWS = 4000;

const result = computed(() => {
  const rows: DiffRow[] = [];
  let oldLine = 1;
  let newLine = 1;
  let added = 0;
  let removed = 0;
  let truncated = false;

  for (const part of diffLines(props.oldText ?? '', props.newText ?? '')) {
    const kind = part.added ? 'add' : part.removed ? 'del' : 'same';
    if (kind === 'add') added += 1;
    if (kind === 'del') removed += 1;

    const lines = part.value.split('\n');
    if (lines.length > 0 && lines[lines.length - 1] === '') lines.pop();

    for (const line of lines) {
      if (rows.length >= MAX_ROWS) {
        truncated = true;
        break;
      }
      rows.push({
        kind,
        text: line,
        oldLine: kind === 'add' ? null : oldLine++,
        newLine: kind === 'del' ? null : newLine++,
      });
    }
    if (truncated) break;
  }

  return { rows, added, removed, truncated };
});
</script>

<template>
  <div class="diff">
    <div class="diff-meta">
      <span class="diff-label">{{ oldLabel ?? '历史版本' }}</span>
      <span class="diff-arrow">→</span>
      <span class="diff-label">{{ newLabel ?? '当前版本' }}</span>
      <span class="diff-stat"
        ><span class="add">+{{ result.added }}</span>
        <span class="del">-{{ result.removed }}</span></span
      >
    </div>

    <div class="diff-body">
      <div v-for="(row, index) in result.rows" :key="index" class="diff-row" :class="row.kind">
        <span class="line-no">{{ row.oldLine ?? '' }}</span>
        <span class="line-no">{{ row.newLine ?? '' }}</span>
        <span class="mark">{{ row.kind === 'add' ? '+' : row.kind === 'del' ? '-' : ' ' }}</span>
        <span class="line-text">{{ row.text }}</span>
      </div>
      <p v-if="result.truncated" class="diff-tip">差异过大，只显示前 {{ MAX_ROWS }} 行。</p>
      <p v-if="result.rows.length === 0" class="diff-tip">两个版本内容相同。</p>
    </div>
  </div>
</template>

<style scoped>
.diff {
  display: flex;
  flex-direction: column;
  min-height: 0;
  overflow: hidden;
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.diff-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 0.375rem;
  align-items: center;
  padding: 0.4375rem 0.625rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  background: var(--h-surface-2);
  border-bottom: 1px solid var(--h-border);
}

.diff-arrow {
  color: var(--h-text-dim);
}

.diff-stat {
  margin-left: auto;
  font-variant-numeric: tabular-nums;
}

.diff-stat .add {
  color: var(--h-success);
}

.diff-stat .del {
  color: var(--h-danger);
}

.diff-body {
  max-height: 26rem;
  overflow: auto;
  font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  font-size: 0.75rem;
  line-height: 1.5;
}

.diff-row {
  display: grid;
  grid-template-columns: 2.5rem 2.5rem 1.25rem 1fr;
  min-width: max-content;
}

.diff-row.add {
  background: color-mix(in oklab, var(--h-success) 12%, transparent);
}

.diff-row.del {
  background: color-mix(in oklab, var(--h-danger) 12%, transparent);
}

.line-no {
  padding: 0 0.375rem;
  color: var(--h-text-dim);
  text-align: right;
  user-select: none;
  border-right: 1px solid var(--h-border);
}

.mark {
  color: var(--h-text-dim);
  text-align: center;
  user-select: none;
}

.line-text {
  padding: 0 0.5rem;
  color: var(--h-text);
  white-space: pre-wrap;
  word-break: break-all;
}

.diff-tip {
  padding: 0.75rem;
  margin: 0;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  text-align: center;
}
</style>
