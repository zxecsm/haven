import { ref } from 'vue';

import type { ViewerImage } from '@/components/ImageViewer.vue';

/**
 * 笔记预览里的图片点击：
 * - 图床图片 /i/<id>：用应用内 ImageViewer 预览原图
 * - 外部图片：新标签页打开，不进入图集
 * - 图片外层有 <a> 时，外部图片交给链接本身处理
 */
export function useNoteImagePreview(onOpen?: (images: ViewerImage[], start: number) => void) {
  const open = ref(false);
  const images = ref<ViewerImage[]>([]);
  const start = ref(0);

  function openExternal(img: HTMLImageElement): void {
    const src = img.currentSrc || img.src;
    if (!src) return;
    window.open(src, '_blank', 'noopener,noreferrer');
  }

  function openLocal(container: HTMLElement, img: HTMLImageElement): void {
    const local = Array.from(
      container.querySelectorAll<HTMLImageElement>('img[data-original]'),
    ).filter((item) => Boolean(item.dataset.original));
    if (local.length === 0) return;

    images.value = local.map((item) => ({
      src: item.dataset.original || '',
      name: item.alt?.trim() || item.title?.trim() || '图片',
      downloadUrl: item.dataset.original || '',
    }));
    start.value = Math.max(0, local.indexOf(img));
    if (onOpen) {
      onOpen(images.value, start.value);
      return;
    }
    open.value = true;
  }

  function handleImage(container: HTMLElement, img: HTMLImageElement, event: Event): void {
    if (img.dataset.original) {
      event.preventDefault();
      openLocal(container, img);
      return;
    }
    if (img.dataset.external && !img.closest('a')) {
      event.preventDefault();
      openExternal(img);
    }
  }

  function onClick(event: MouseEvent): void {
    const container = event.currentTarget as HTMLElement | null;
    const target = event.target;
    if (!container || !(target instanceof Element)) return;
    const img = target.closest<HTMLImageElement>('img');
    if (!img || !container.contains(img)) return;
    handleImage(container, img, event);
  }

  function onKeydown(event: KeyboardEvent): void {
    if (event.key !== 'Enter' && event.key !== ' ') return;
    const container = event.currentTarget as HTMLElement | null;
    const target = event.target;
    if (!container || !(target instanceof HTMLImageElement)) return;
    if (!container.contains(target)) return;
    handleImage(container, target, event);
  }

  return { open, images, start, onClick, onKeydown };
}
