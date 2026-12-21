import { onScopeDispose, ref } from 'vue';

export type FileConflictChoice = 'overwrite' | 'rename';

/** 同名项处理弹窗的共享状态：粘贴移动和拖拽移动走同一套选择 */
export function useFileConflict() {
  const conflictOpen = ref(false);
  const conflictNames = ref<string[]>([]);
  let resolveChoice: ((choice: FileConflictChoice | null) => void) | null = null;

  function chooseConflict(choice: FileConflictChoice | null): void {
    conflictOpen.value = false;
    const resolve = resolveChoice;
    resolveChoice = null;
    resolve?.(choice);
  }

  function askConflict(names: string[]): Promise<FileConflictChoice | null> {
    resolveChoice?.(null);
    conflictNames.value = [...names];
    conflictOpen.value = true;
    return new Promise((resolve) => {
      resolveChoice = resolve;
    });
  }

  function onConflictShow(value: boolean): void {
    if (!value) chooseConflict(null);
  }

  onScopeDispose(() => chooseConflict(null));

  return { conflictOpen, conflictNames, askConflict, chooseConflict, onConflictShow };
}
