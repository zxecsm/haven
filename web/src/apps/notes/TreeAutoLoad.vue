<script setup lang="ts">
import { onMounted } from 'vue';

const props = defineProps<{
  loading?: boolean;
}>();

const emit = defineEmits<{
  load: [];
}>();

function retry(): void {
  if (props.loading) return;
  emit('load');
}

// 虚拟列表只在行进入渲染窗口时才挂载它，挂载即代表已经滚到需要续页的位置
onMounted(retry);
</script>

<template>
  <div
    class="tree-auto-load"
    role="button"
    tabindex="0"
    :aria-busy="loading"
    title="加载更多"
    @click="retry"
    @keydown.enter.prevent="retry"
  >
    <span v-if="loading">加载中…</span>
    <span v-else>加载更多</span>
  </div>
</template>

<style scoped>
.tree-auto-load {
  box-sizing: border-box;
  display: flex;
  align-items: center;
  height: var(--tree-row-height, 1.875rem);
  padding: 0 0.375rem;
  overflow: hidden;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  cursor: pointer;
}

.tree-auto-load:hover {
  color: var(--h-text);
}
</style>
