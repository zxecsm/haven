import { userRepo } from '../../db/repos/user.repo.js';
import { AppError } from '../../utils/errors.js';
import { randomToken } from '../../utils/id.js';
import { isSuperadmin } from '../user/roles.js';
import { notifyOwnSettings } from '../user/service.js';
import {
  buildForwardContext,
  forwardConfigFromUser,
  sendForward,
  validateForwardConfig,
  type ForwardConfig,
  type ForwardResult,
} from './forward.js';

export interface NotificationSettings {
  forward: ForwardConfig;
  receive: {
    enabled: boolean;
    token: string;
  };
}

export interface NotificationSettingsInput {
  forward?: Partial<ForwardConfig>;
  receive?: {
    enabled?: boolean;
  };
}

function uniqueReceiveToken(): string {
  for (let index = 0; index < 5; index += 1) {
    const token = randomToken(24);
    if (!userRepo.findByReceiveToken(token)) return token;
  }
  throw new Error('生成收信 token 失败');
}

export const notificationSettingsService = {
  get(userId: string): NotificationSettings {
    const row = userRepo.findById(userId);
    if (!row) throw AppError.notFound('用户不存在');

    return {
      forward: forwardConfigFromUser(row),
      receive: {
        enabled: row.receive_enabled === 1,
        token: row.receive_token,
      },
    };
  },

  update(userId: string, input: NotificationSettingsInput): NotificationSettings {
    const row = userRepo.findById(userId);
    if (!row) throw AppError.notFound('用户不存在');

    const current = forwardConfigFromUser(row);
    const allowPrivate = isSuperadmin(row);
    const nextForward = input.forward
      ? validateForwardConfig({ ...current, ...input.forward }, row.receive_token, allowPrivate)
      : undefined;

    const patch: Parameters<typeof userRepo.updateProfile>[1] = {};

    if (nextForward) {
      patch.forwardEnabled = nextForward.enabled;
      patch.forwardUrl = nextForward.url;
      patch.forwardMethod = nextForward.method;
      patch.forwardHeaders = JSON.stringify(nextForward.headers);
      patch.forwardBody = nextForward.body;
      patch.forwardContentType = nextForward.contentType;
      patch.forwardKinds = nextForward.kinds.join(',');
    }

    if (input.receive?.enabled !== undefined) {
      patch.receiveEnabled = input.receive.enabled;
      if (input.receive.enabled && !row.receive_token) {
        patch.receiveToken = uniqueReceiveToken();
      }
    }

    if (Object.keys(patch).length > 0) {
      userRepo.updateProfile(userId, patch);
      notifyOwnSettings(userId);
    }

    return this.get(userId);
  },

  rotateReceiveToken(userId: string): { token: string } {
    const row = userRepo.findById(userId);
    if (!row) throw AppError.notFound('用户不存在');

    const token = uniqueReceiveToken();
    userRepo.updateProfile(userId, { receiveToken: token });
    notifyOwnSettings(userId);
    return { token };
  },

  async test(userId: string, input: Partial<ForwardConfig>): Promise<ForwardResult> {
    const row = userRepo.findById(userId);
    if (!row) throw AppError.notFound('用户不存在');

    const config = validateForwardConfig(
      { ...input, enabled: true },
      row.receive_token,
      isSuperadmin(row),
    );
    const now = Date.now();
    const notification = {
      kind: 'test',
      title: '测试通知',
      body: '猫从 Haven 探出头：这是一条测试消息',
      app: 'system',
      payload: {
        test: true,
        placeholders: ['title', 'text', 'event', 'kind', 'app', 'time'],
      },
      refType: 'test',
      refId: '',
      createdAt: now,
    };

    const context = buildForwardContext(notification);
    return sendForward(config, context, row.receive_token, undefined, isSuperadmin(row));
  },
};
