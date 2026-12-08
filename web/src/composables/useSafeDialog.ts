import { useDialog, type DialogOptions, type DialogReactive } from 'naive-ui';

/**
 * `useDialog` 的安全包装：
 * 确认按钮的 `onPositiveClick` 返回 Promise 时，自动让确认按钮进入 loading/disabled，
 * 直到请求结束。快速连点也只会执行一次。
 */
export function useSafeDialog(): ReturnType<typeof useDialog> {
  const dialog = useDialog();

  function wrap(factory: (options: DialogOptions) => DialogReactive) {
    return (options: DialogOptions): DialogReactive => {
      const original = options.onPositiveClick;
      if (!original) return factory(options);

      let instance: DialogReactive;
      instance = factory({
        ...options,
        onPositiveClick: async (event: MouseEvent) => {
          if (instance.loading) return;
          instance.loading = true;
          try {
            return await original(event);
          } finally {
            instance.loading = false;
          }
        },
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
