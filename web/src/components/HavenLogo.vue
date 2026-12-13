<script setup lang="ts">
import { computed } from 'vue';

import catFace from '@/assets/images/haven-cat-face.png';

const props = withDefaults(
  defineProps<{
    /** 传入可访问名称时作为图片暴露；留空则按装饰图处理 */
    label?: string;
    /** mask 图片地址 */
    src?: string;
    /** 图片宽高比，默认使用猫脸 logo 的比例 */
    aspect?: string;
  }>(),
  {
    label: '',
    src: catFace,
    aspect: '273 / 162',
  },
);

const logoStyle = computed(() => ({
  '--haven-logo-mask': `url('${props.src}')`,
  '--haven-logo-aspect': props.aspect,
}));
</script>

<template>
  <span
    class="haven-logo"
    :style="logoStyle"
    :role="label ? 'img' : undefined"
    :aria-label="label || undefined"
    :aria-hidden="label ? undefined : 'true'"
  />
</template>

<style scoped>
.haven-logo {
  display: block;
  flex-shrink: 0;
  aspect-ratio: var(--haven-logo-aspect, 273 / 162);
  user-select: none;
  background: linear-gradient(
    135deg,
    var(--h-primary-pressed) 0%,
    var(--h-primary) 62%,
    color-mix(in oklab, var(--h-primary) 55%, white) 100%
  );
  -webkit-mask: var(--haven-logo-mask) center / contain no-repeat;
  mask: var(--haven-logo-mask) center / contain no-repeat;
  mask-mode: alpha;
}
</style>
