import { clipboardRepo, type ClipboardRow } from '../../db/repos/clipboard.repo.js';
import { notificationRepo } from '../../db/repos/notification.repo.js';
import { publishToUser } from '../../realtime/hub.js';
import { AppError } from '../../utils/errors.js';
import { nowMs } from '../../utils/time.js';
import { notificationService } from '../notifications/service.js';

/** 单个剪贴板内容的上限，和旧版保持一致（1MB，按 UTF-8 字节算） */
export const CLIPBOARD_MAX_BYTES = 1024 * 1024;
const PREVIEW_LENGTH = 300;

export interface ClipboardPublic {
  text: string;
  source: string;
  updatedAt: number;
}

function toPublic(row: ClipboardRow | null): ClipboardPublic {
  if (!row) return { text: '', source: '', updatedAt: 0 };
  return { text: row.text, source: row.source, updatedAt: row.updated_at };
}

/** 通知中心只放预览，完整内容仍从剪贴板接口读取 */
function preview(text: string): string {
  const single = text.replace(/\s+/g, ' ').trim();
  return single.length > PREVIEW_LENGTH ? `${single.slice(0, PREVIEW_LENGTH)}…` : single;
}

export const clipboardService = {
  get(userId: string): ClipboardPublic {
    return toPublic(clipboardRepo.get(userId));
  },

  /**
   * 保存当前用户的最新剪贴板，并推给同账号的其它在线设备。
   * `clientConnId` 是发送页面自己的 WS 连接，推送时跳过它，避免自己弹自己的窗。
   */
  save(
    userId: string,
    input: { text: string; source: string; clientConnId: string },
  ): ClipboardPublic {
    const { text, source, clientConnId } = input;
    if (!text) throw AppError.badRequest('剪贴板内容为空', 'CLIPBOARD_EMPTY');
    if (Buffer.byteLength(text, 'utf8') > CLIPBOARD_MAX_BYTES) {
      throw new AppError(
        'CLIPBOARD_TOO_LARGE',
        '剪贴板内容过大',
        413,
        `剪贴板内容不能超过 ${CLIPBOARD_MAX_BYTES / 1024 / 1024}MB`,
      );
    }

    const now = nowMs();
    const row = clipboardRepo.save({ userId, text, source, now });
    const data = toPublic(row);
    const excludeConnId = clientConnId || undefined;

    publishToUser(userId, 'clipboard', { ...data, fromConnId: clientConnId }, excludeConnId);

    // 剪贴板只保留最新一条，通知中心也同步只留最新记录
    notificationRepo.clearKind(userId, 'clipboard');
    notificationService.push({
      userId,
      kind: 'clipboard',
      title: source ? `剪贴板（${source}）` : '剪贴板',
      body: preview(text),
      app: '',
      payload: { source, fromConnId: clientConnId },
      excludeConnId,
    });

    return data;
  },
};
