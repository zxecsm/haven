<script setup lang="ts">
import IconEye from '~icons/lucide/eye';
import MarqueeText from '@/components/ui/MarqueeText.vue';
import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import TrashIcon from '@/components/ui/TrashIcon.vue';
import type { TrashItem } from '@/components/ui/trash';
import { imageFailed, markImageFailed } from '@/utils/imageError';

defineProps<{
  item: TrashItem;
  selected: boolean;
  /** 是否可点开原图预览（需要 item.src） */
  previewable?: boolean;
}>();

const emit = defineEmits<{
  toggle: [event: MouseEvent];
  pick: [event: MouseEvent];
  preview: [];
}>();
</script>

<template>
  <div class="trash-row" :class="{ picked: selected }" @click="emit('toggle', $event)">
    <SelectionCheck
      :checked="selected"
      :label="`选择 ${item.title}`"
      @pick="emit('pick', $event)"
    />
    <span
      class="trash-thumb"
      :class="{ previewable }"
      :title="previewable ? `预览 ${item.title}` : undefined"
      @click.stop="previewable && emit('preview')"
    >
      <img
        v-if="item.thumbUrl && !imageFailed(item.thumbUrl)"
        :src="item.thumbUrl"
        alt=""
        loading="lazy"
        @error="markImageFailed(item.thumbUrl)"
      />
      <TrashIcon v-else />
      <span v-if="previewable" class="trash-thumb-overlay">
        <IconEye />
      </span>
    </span>
    <span class="trash-main">
      <MarqueeText class="trash-title" mode="hover" :speed="30" :text="item.title" />
      <MarqueeText
        v-if="item.subtitle"
        class="trash-subtitle"
        mode="hover"
        :speed="30"
        :text="item.subtitle"
      />
    </span>
  </div>
</template>

<style scoped>
.trash-row {
  box-sizing: border-box;
  display: flex;
  gap: 0.5rem;
  align-items: center;
  height: var(--trash-row-height, 3rem);
  padding: 0 0.5rem;
  cursor: pointer;
  border-radius: 0.5rem;
  contain: layout style;
}

.trash-row:hover {
  background: var(--h-hover);
}

.trash-row.picked {
  background: var(--h-primary-soft);
}

.trash-thumb {
  position: relative;
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 2.25rem;
  height: 2.25rem;
  overflow: hidden;
  color: var(--h-text-dim);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.trash-thumb.previewable {
  cursor: zoom-in;
}

.trash-thumb-overlay {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  color: #fff;
  font-size: 0.8125rem;
  background: rgba(3, 7, 14, 0.45);
  opacity: 0;
  transition: opacity 0.12s ease;
}

.trash-thumb.previewable:hover .trash-thumb-overlay {
  opacity: 1;
}

@media (hover: none) {
  .trash-thumb-overlay {
    opacity: 1;
    background: rgba(3, 7, 14, 0.3);
  }
}

.trash-thumb img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.trash-main {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.125rem;
  min-width: 0;
}

.trash-title {
  min-width: 0;
  font-size: 0.75rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.trash-subtitle {
  min-width: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}
</style>
