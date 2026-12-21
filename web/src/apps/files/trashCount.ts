import { ref } from 'vue';

import { filesApi } from '@/api/files';

/** 回收站条目数：侧栏徽标与回收站页共用，任何增删后调用 refresh 对齐服务端 */
export const trashCount = ref(0);

export async function refreshTrashCount(): Promise<void> {
  try {
    const result = await filesApi.trashCount();
    trashCount.value = result.total;
  } catch {
    // 计数失败不影响文件管理，保留旧值
  }
}

export function setTrashCount(total: number): void {
  trashCount.value = Math.max(0, total);
}
