import { wallpaperRepo } from '../../db/repos/wallpaper.repo.js';
import { AppError } from '../../utils/errors.js';

export const WALLPAPER_LIMITS = {
  perUser: 10_000,
  batch: 200,
  pageSize: 200,
} as const;

export function assertCanCreateWallpapers(userId: string, count = 1): void {
  if (count <= 0) return;
  if (wallpaperRepo.countByOwner(userId) + count > WALLPAPER_LIMITS.perUser) {
    throw AppError.badRequest(`壁纸数量已达上限（${WALLPAPER_LIMITS.perUser} 张），请先删除旧壁纸`);
  }
}

export function assertBatchSize(count: number): void {
  if (count > WALLPAPER_LIMITS.batch) {
    throw AppError.badRequest(`一次最多操作 ${WALLPAPER_LIMITS.batch} 张壁纸`);
  }
}
