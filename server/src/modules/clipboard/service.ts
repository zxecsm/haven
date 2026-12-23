import { getConfig } from '../../config/index.js';
import { clipboardRepo, type ClipboardRow } from '../../db/repos/clipboard.repo.js';
import { isUserConnection, publishToUser } from '../../realtime/hub.js';
import { AppError } from '../../utils/errors.js';
import { nowMs } from '../../utils/time.js';

function clipboardMaxBytes(): number {
  return getConfig().limits.clipboard.maxMb * 1024 * 1024;
}

export interface ClipboardPublic {
  text: string;
  source: string;
  updatedAt: number;
}

function toPublic(row: ClipboardRow | null): ClipboardPublic {
  if (!row) return { text: '', source: '', updatedAt: 0 };
  return { text: row.text, source: row.source, updatedAt: row.updated_at };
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
    if (Buffer.byteLength(text, 'utf8') > clipboardMaxBytes()) {
      throw new AppError(
        'CLIPBOARD_TOO_LARGE',
        '剪贴板内容过大',
        413,
        `剪贴板内容不能超过 ${getConfig().limits.clipboard.maxMb}MB`,
      );
    }

    const now = nowMs();
    const row = clipboardRepo.save({ userId, text, source, now });
    const data = toPublic(row);
    // clientConnId 只能是自己当前真实的 WS 连接，防止伪造他人连接 ID
    const verifiedConnId = isUserConnection(userId, clientConnId) ? clientConnId : '';
    const excludeConnId = verifiedConnId || undefined;

    // 剪贴板只通过实时事件通知在线设备，不写入通知中心
    publishToUser(userId, 'clipboard', { ...data, fromConnId: verifiedConnId }, excludeConnId);

    return data;
  },
};
