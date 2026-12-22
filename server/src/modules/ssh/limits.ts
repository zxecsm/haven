import { getConfig } from '../../config/index.js';
import { BATCH_LIMIT } from '../../utils/batch.js';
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
    return BATCH_LIMIT;
  },
};

export function assertBatchSize(count: number): void {
  if (count > SSH_LIMITS.batch) {
    throw AppError.badRequest(`一次最多操作 ${SSH_LIMITS.batch} 项`);
  }
}
