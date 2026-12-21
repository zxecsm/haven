import { shallowRef } from 'vue';

/** 文件管理器内部的拖拽类型；带上路径，跨文件窗口也能识别 */
export const FILE_DRAG_MIME = 'application/x-haven-files';

export interface ActiveFileDrag {
  paths: string[];
}

/** 仅用于拖拽经过目标时判断能否放下；真正 drop 时以 DataTransfer 里的数据为准 */
export const activeFileDrag = shallowRef<ActiveFileDrag | null>(null);

export function startFileDrag(event: DragEvent, paths: string[]): void {
  const unique = [
    ...new Set(paths.filter((path) => typeof path === 'string' && path.startsWith('/'))),
  ];
  if (unique.length === 0) return;
  activeFileDrag.value = { paths: unique };
  event.dataTransfer?.setData(FILE_DRAG_MIME, JSON.stringify(unique));
  event.dataTransfer?.setData('text/plain', unique.join('\n'));
  if (event.dataTransfer) event.dataTransfer.effectAllowed = 'move';
}

export function clearFileDrag(): void {
  activeFileDrag.value = null;
}

export function isFileDragEvent(event: DragEvent): boolean {
  return event.dataTransfer?.types.includes(FILE_DRAG_MIME) ?? false;
}

export function readFileDrag(event: DragEvent): string[] {
  const raw = event.dataTransfer?.getData(FILE_DRAG_MIME) ?? '';
  if (!raw) return [];
  try {
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed.filter(
      (path): path is string => typeof path === 'string' && path.startsWith('/'),
    );
  } catch {
    return [];
  }
}
