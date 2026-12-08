<script setup lang="ts">
import { computed } from 'vue';

const props = defineProps<{
  text?: string | number | null;
  query?: string;
}>();

const parts = computed(() => {
  const text = String(props.text ?? '');
  const query = (props.query ?? '').trim();
  if (!text || !query) return [{ text, match: false }];

  const lowerText = text.toLocaleLowerCase();
  const lowerQuery = query.toLocaleLowerCase();
  const result: Array<{ text: string; match: boolean }> = [];
  let index = 0;

  while (index < text.length) {
    const found = lowerText.indexOf(lowerQuery, index);
    if (found < 0) {
      result.push({ text: text.slice(index), match: false });
      break;
    }
    if (found > index) result.push({ text: text.slice(index, found), match: false });
    result.push({ text: text.slice(found, found + query.length), match: true });
    index = found + query.length;
  }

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
