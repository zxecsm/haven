<script setup lang="ts">
import { computed } from 'vue';

const props = defineProps<{ text: string }>();

interface Segment {
  text: string;
  mark: boolean;
}

/**
 * 后端 FTS snippet 用 <mark> 包高亮词。
 * 这里拆成文本片段渲染，不碰 v-html，避免笔记内容里的 HTML 被执行。
 */
const segments = computed<Segment[]>(() => {
  const result: Segment[] = [];
  const pattern = /<mark>([\s\S]*?)<\/mark>/g;
  let lastIndex = 0;
  let match: RegExpExecArray | null;

  while ((match = pattern.exec(props.text)) !== null) {
    if (match.index > lastIndex) {
      result.push({ text: props.text.slice(lastIndex, match.index), mark: false });
    }
    result.push({ text: match[1] ?? '', mark: true });
    lastIndex = pattern.lastIndex;
  }

  if (lastIndex < props.text.length) {
    result.push({ text: props.text.slice(lastIndex), mark: false });
  }

  return result;
});
</script>

<template>
  <span class="highlight-text">
    <template v-for="(segment, index) in segments" :key="index">
      <mark v-if="segment.mark">{{ segment.text }}</mark>
      <template v-else>{{ segment.text }}</template>
    </template>
  </span>
</template>

<style scoped>
.highlight-text {
  overflow-wrap: anywhere;
}

mark {
  padding: 0 0.125em;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-radius: 0.25em;
}
</style>
