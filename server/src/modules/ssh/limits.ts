import { AppError } from '../../utils/errors.js';

export const SSH_LIMITS = {
  hosts: 1_000,
  groups: 200,
  groupDepth: 4,
  quickGroups: 100,
  quickCommandsPerGroup: 200,
  quickCommandsTotal: 2_000,
  batch: 200,
} as const;

export function assertBatchSize(count: number): void {
  if (count > SSH_LIMITS.batch) {
    throw AppError.badRequest(`一次最多操作 ${SSH_LIMITS.batch} 项`);
  }
}
