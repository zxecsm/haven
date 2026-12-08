import { imageRepo } from '../../db/repos/image.repo.js';
import { AppError } from '../../utils/errors.js';

export const IMAGE_LIMITS = {
  perUser: 10_000,
  batch: 200,
  pageSize: 200,
} as const;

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
