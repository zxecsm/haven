export interface NoteDragPayload {
  sourceKind: 'folder' | 'note';
  sourceId: string;
}

/** 当前正在拖拽的树节点：dragover 阶段浏览器读不到 dataTransfer 内容，用共享状态判断来源类型 */
let active: NoteDragPayload | null = null;

export function setActiveNoteDrag(payload: NoteDragPayload | null): void {
  active = payload;
}

export function getActiveNoteDrag(): NoteDragPayload | null {
  return active;
}
