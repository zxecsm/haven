export interface TrashItem {
  id: string;
  title: string;
  subtitle?: string;
  thumbUrl?: string;
}

/** 虚拟列表刷新后用于恢复滚动位置的锚点 */
export interface TrashScrollPosition {
  key: string | null;
  offset: number;
  top: number;
}
