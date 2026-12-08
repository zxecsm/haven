let installed = false;

function isEditable(target: Element): boolean {
  return Boolean(
    target.closest('input, textarea, select, [contenteditable]:not([contenteditable="false"])'),
  );
}

/**
 * Shift 点击多选时，浏览器默认会把列表文字一起选中。
 * 在捕获阶段拦住非输入区域的 Shift + mousedown，只阻止文本选择，
 * 不影响后续 click 事件里的 range 多选逻辑。
 */
export function installShiftSelectionGuard(): void {
  if (installed || typeof document === 'undefined') return;
  installed = true;

  document.addEventListener(
    'mousedown',
    (event) => {
      if (!event.shiftKey) return;
      const target = event.target;
      if (!(target instanceof Element)) return;
      if (isEditable(target)) return;
      event.preventDefault();
    },
    true,
  );
}
