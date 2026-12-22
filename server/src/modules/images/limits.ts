import { getConfig } from '../../config/index.js';
import { imageRepo } from '../../db/repos/image.repo.js';
import { BATCH_LIMIT } from '../../utils/batch.js';
import { AppError } from '../../utils/errors.js';

export const IMAGE_LIMITS = {
  get perUser() {
    return getConfig().limits.images.count;
  },
  get batch() {
    return BATCH_LIMIT;
  },
  get pageSize() {
    return getConfig().limits.pageSize;
  },
};

export function assertCanCreateImages(userId: string, count = 1): void {
  if (count <= 0) return;
  if (imageRepo.countByOwner(userId) + count > IMAGE_LIMITS.perUser) {
    throw AppError.badRequest(`图片数量已达上限（${IMAGE_LIMITS.perUser} 张），请先删除旧图片`);
  }
}

export function assertBatchSize(count: number): void {
  if (count > IMAGE_LIMITS.batch) {
    throw AppError.badRequest(`一次最多操作 ${IMAGE_LIMITS.batch} 张图片`);
  }
}
