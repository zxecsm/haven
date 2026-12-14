export interface TrashItem {
  id: string;
  title: string;
  subtitle?: string;
  thumbUrl?: string;
  /** 原图地址，提供后在回收站里可点开预览 */
  src?: string;
  downloadUrl?: string;
}

/** 虚拟列表刷新后用于恢复滚动位置的锚点 */
export interface TrashScrollPosition {
  key: string | null;
  offset: number;
  top: number;
}
