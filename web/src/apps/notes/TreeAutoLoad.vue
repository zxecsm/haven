<script setup lang="ts">
import { onMounted } from 'vue';

defineProps<{
  loading?: boolean;
}>();

const emit = defineEmits<{
  load: [];
}>();

// 虚拟列表只在行进入渲染窗口时才挂载它，挂载即代表已经滚到需要续页的位置
onMounted(() => emit('load'));
</script>

<template>
  <div class="tree-auto-load">
    <span v-if="loading">加载中…</span>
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
}
</style>
