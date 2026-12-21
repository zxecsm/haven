<script setup lang="ts">
withDefaults(
  defineProps<{
    lines: number;
    chars: number;
    selectedChars?: number;
    line?: number;
    column?: number;
    ext?: string;
  }>(),
  {
    selectedChars: 0,
    line: 1,
    column: 1,
    ext: '',
  },
);
</script>

<template>
  <footer class="editor-foot">
    <span class="stat" title="光标位置">行 {{ line }}，列 {{ column }}</span>
    <span class="stat">{{ lines }} 行</span>
    <span class="stat">{{ chars }} 字符</span>
    <span
      class="stat stat-selected"
      :class="{ active: selectedChars > 0 }"
      title="选中字符数"
    >
      选中 {{ selectedChars }} 字符
    </span>
    <span v-if="ext" class="stat-ext">{{ ext.toUpperCase() }}</span>
    <span v-if="$slots.default" class="foot-extra"><slot /></span>
  </footer>
</template>

<style scoped>
.editor-foot {
  display: flex;
  flex-shrink: 0;
  gap: 0.75rem;
  align-items: center;
  min-height: 1.625rem;
  padding: 0.25rem 0.75rem;
  overflow-x: auto;
  font-size: 0.625rem;
  font-variant-numeric: tabular-nums;
  line-height: 1.3;
  color: var(--h-text-dim);
  white-space: nowrap;
  border-top: 1px solid var(--h-border);
  scrollbar-width: none;
}

.editor-foot::-webkit-scrollbar {
  display: none;
}

.stat-selected {
  color: var(--h-text-dim);
}

.stat-selected.active {
  color: var(--h-primary);
}

.stat-ext {
  letter-spacing: 0.02em;
}

.foot-extra {
  display: flex;
  gap: 0.25rem;
  align-items: center;
  margin-left: auto;
  padding-left: 0.75rem;
}

.foot-extra:empty {
  display: none;
}
</style>
