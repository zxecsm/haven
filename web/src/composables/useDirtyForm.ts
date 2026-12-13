import type { DialogReactive } from 'naive-ui';

import { useSafeDialog } from './useSafeDialog';

/** 移动端 touchend 后补发的鼠标事件会落在刚打开的确认框上，忽略这段时间内的遮罩点击 */
const MASK_CLOSE_GUARD_MS = 400;

/**
 * 弹窗表单的“未保存”保护。
 *
 * 约定：
 * - 点右上角叉叉、取消按钮、Esc：直接关闭，不提示；
 * - 点弹窗外的遮罩层：如果表单有改动，先确认，避免误触丢失输入；
 * - 保存成功后调用 closeNow()，不会弹提示。
 */
export function useDirtyForm(
  snapshot: () => unknown,
  close: () => void,
  content = '表单内容已经修改，关闭后不会保留。',
) {
  const dialog = useSafeDialog();
  let baseline = serialize(snapshot());
  // 确认框本身也 Teleport 在 body 上，点击它会再次触发原弹窗的遮罩点击；
  // 用它挡住这段期间内的重复确认，直到确认框完全关闭。
  let confirming = false;
  // 最近一次关闭的时间。移动端一次触摸会先后触发 touch 和兼容鼠标两套事件，
  // 两套都会让 naive-ui 的 NModal 触发一次遮罩点击；关闭后的这段时间内直接忽略。
  let closedAt = 0;

  function isDirty(): boolean {
    return serialize(snapshot()) !== baseline;
  }

  function markClean(): void {
    baseline = serialize(snapshot());
    closedAt = 0;
  }

  function closeNow(): void {
    close();
    // 关闭动作本身可能改变快照（例如把 dialogMode 置为 null）。基线必须在关闭
    // 之后再采样，否则移动端补发的第二次遮罩点击会把“已经关闭”误判成“表单已修改”，
    // 弹出放弃修改的确认框。
    baseline = serialize(snapshot());
    closedAt = performance.now();
  }

  function confirmMaskClose(): void {
    if (confirming) return;
    if (closedAt && performance.now() - closedAt < MASK_CLOSE_GUARD_MS) return;

    if (!isDirty()) {
      closeNow();
      return;
    }

    confirming = true;
    let instance: DialogReactive;
    const openedAt = performance.now();
    instance = dialog.warning({
      title: '放弃未保存的修改？',
      content,
      positiveText: '放弃修改',
      negativeText: '继续编辑',
      // 移动端 touchend 打开确认框后，浏览器补发的 mousedown / mouseup
      // 会落在新确认框的遮罩上；默认 maskClosable 会把它立即关掉，
      // 看起来就像点击遮罩没有任何反应。这里改为手动关闭并加短暂保护。
      maskClosable: false,
      onMaskClick: () => {
        if (performance.now() - openedAt < MASK_CLOSE_GUARD_MS) return;
        instance.destroy();
      },
      onPositiveClick: closeNow,
      onAfterLeave: () => {
        confirming = false;
      },
    });
  }

  return { isDirty, markClean, closeNow, confirmMaskClose };
}

function serialize(value: unknown): string {
  return JSON.stringify(value, (_key, item) => {
    if (!item || typeof item !== 'object' || Array.isArray(item)) return item;
    const record = item as Record<string, unknown>;
    const sorted: Record<string, unknown> = {};
    for (const key of Object.keys(record).sort()) sorted[key] = record[key];
    return sorted;
  });
}
