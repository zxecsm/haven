import { getConfig } from '../../config/index.js';
import { assertBulkSize, getBulkLimit } from '../../utils/batch.js';
import { AppError } from '../../utils/errors.js';

export const SSH_LIMITS = {
  get hosts() {
    return getConfig().limits.ssh.hosts;
  },
  get groups() {
    return getConfig().limits.ssh.groups;
  },
  get groupDepth() {
    return getConfig().limits.ssh.groupDepth;
  },
  get quickGroups() {
    return getConfig().limits.ssh.quickGroups;
  },
  get quickCommandsPerGroup() {
    return getConfig().limits.ssh.quickCommandsPerGroup;
  },
  get quickCommandsTotal() {
    return getConfig().limits.ssh.quickCommandsTotal;
  },
  get batch() {
    return getBulkLimit();
  },
};

export function assertBatchSize(count: number): void {
  assertBulkSize(count, '项');
}
