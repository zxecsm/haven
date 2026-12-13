import { useDialog, type DialogOptions, type DialogReactive } from 'naive-ui';

/**
 * `useDialog` 的安全包装：
 * - 确认按钮的 `onPositiveClick` 返回 Promise 时，自动让确认按钮进入 loading/disabled，
 *   直到请求结束。快速连点也只会执行一次。
 * - 默认补上遮罩关闭逻辑：Naive UI 的 DialogEnvironment 只有在提供 `onMaskClick`
 *   时才会处理 `maskClosable`，否则点遮罩没有反应。
 */
export function useSafeDialog(): ReturnType<typeof useDialog> {
  const dialog = useDialog();

  function wrap(factory: (options: DialogOptions) => DialogReactive) {
    return (options: DialogOptions): DialogReactive => {
      const originalPositive = options.onPositiveClick;
      const originalMask = options.onMaskClick;
      const allowMaskClose = options.maskClosable !== false;

      let instance: DialogReactive;
      instance = factory({
        // alert 的退出动作在底部按钮上，不再额外给右上角 ×
        closable: false,
        ...options,
        maskClosable: false,
        onMaskClick: (event: MouseEvent) => {
          originalMask?.(event);
          if (allowMaskClose) instance.destroy();
        },
        ...(originalPositive
          ? {
              onPositiveClick: async (event: MouseEvent) => {
                if (instance.loading) return;
                instance.loading = true;
                try {
                  return await originalPositive(event);
                } finally {
                  instance.loading = false;
                }
              },
            }
          : {}),
      });
      return instance;
    };
  }

  return {
    ...dialog,
    create: wrap(dialog.create),
    success: wrap(dialog.success),
    warning: wrap(dialog.warning),
    error: wrap(dialog.error),
    info: wrap(dialog.info),
  };
}
