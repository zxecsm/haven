<script setup lang="ts">
import { computed } from 'vue';

const props = defineProps<{
  text?: string | number | null;
  query?: string;
}>();

const MAX_TOKENS = 5;

/** 与后端搜索一致：按空白、标点、中英文边界拆词并去重。 */
function splitQueryTokens(query: string): string[] {
  const tokens: string[] = [];
  let current = '';
  let kind = 0;
  const push = () => {
    if (current) tokens.push(current);
    current = '';
  };
  for (const ch of query.trim().toLowerCase()) {
    if (/\s/.test(ch) || /[\p{P}\p{S}]/u.test(ch)) {
      push();
      kind = 0;
      continue;
    }
    const nextKind = /\p{Script=Han}/u.test(ch) ? 2 : 1;
    if (kind !== 0 && kind !== nextKind) push();
    current += ch;
    kind = nextKind;
  }
  push();
  return [...new Set(tokens)].slice(0, MAX_TOKENS);
}

function escapeRegExp(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

const parts = computed(() => {
  const text = String(props.text ?? '');
  const tokens = splitQueryTokens(props.query ?? '');
  if (!text || tokens.length === 0) return [{ text, match: false }];

  tokens.sort((a, b) => b.length - a.length);
  const pattern = new RegExp(tokens.map(escapeRegExp).join('|'), 'gi');
  const result: Array<{ text: string; match: boolean }> = [];
  let lastIndex = 0;

  for (const match of text.matchAll(pattern)) {
    const index = match.index ?? 0;
    const matched = match[0];
    if (!matched) continue;
    if (index > lastIndex) result.push({ text: text.slice(lastIndex, index), match: false });
    result.push({ text: matched, match: true });
    lastIndex = index + matched.length;
  }
  if (lastIndex < text.length) result.push({ text: text.slice(lastIndex), match: false });

  return result.length > 0 ? result : [{ text, match: false }];
});
</script>

<template>
  <span class="highlight-text"
    ><template v-for="(part, index) in parts" :key="index"
      ><mark v-if="part.match" class="h-highlight">{{ part.text }}</mark
      ><template v-else>{{ part.text }}</template></template
    ></span
  >
</template>

<style scoped>
.highlight-text {
  white-space: inherit;
}

.h-highlight {
  padding: 0 0.0625rem;
  color: inherit;
  background: color-mix(in oklab, var(--h-warning) 34%, transparent);
  border-radius: 0.1875rem;
}
</style>
