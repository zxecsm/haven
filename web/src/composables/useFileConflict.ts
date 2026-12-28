import { onScopeDispose, ref } from 'vue';

export type FileConflictChoice = 'overwrite' | 'rename';

export interface FileConflictOptions {
  /** 覆盖目标会等于或包含源路径的同名项：禁止覆盖，只允许重命名或取消 */
  dangerousNames?: string[];
}

/** 同名项处理弹窗的共享状态：粘贴移动和拖拽移动走同一套选择 */
export function useFileConflict() {
  const conflictOpen = ref(false);
  const conflictNames = ref<string[]>([]);
  const conflictDangerousNames = ref<string[]>([]);
  let resolveChoice: ((choice: FileConflictChoice | null) => void) | null = null;

  function chooseConflict(choice: FileConflictChoice | null): void {
    // 危险冲突即使被程序误触发也拒绝覆盖
    const safeChoice = choice === 'overwrite' && conflictDangerousNames.value.length > 0 ? null : choice;
    conflictOpen.value = false;
    const resolve = resolveChoice;
    resolveChoice = null;
    resolve?.(safeChoice);
  }

  function askConflict(names: string[], options: FileConflictOptions = {}): Promise<FileConflictChoice | null> {
    resolveChoice?.(null);
    conflictNames.value = [...names];
    const dangerous = new Set(options.dangerousNames ?? []);
    conflictDangerousNames.value = names.filter((name) => dangerous.has(name));
    conflictOpen.value = true;
    return new Promise((resolve) => {
      resolveChoice = resolve;
    });
  }

  function onConflictShow(value: boolean): void {
    if (!value) chooseConflict(null);
  }

  onScopeDispose(() => chooseConflict(null));

  return {
    conflictOpen,
    conflictNames,
    conflictDangerousNames,
    askConflict,
    chooseConflict,
    onConflictShow,
  };
}
