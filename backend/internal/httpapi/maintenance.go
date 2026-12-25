package httpapi

import (
	"context"
	"time"

	"go.uber.org/zap"
)

// startBackgroundMaintenance 启动阶段 3 的后台维护任务（仅生产启动时传入 BackgroundCtx 才会运行）。
func (s *serverState) startBackgroundMaintenance(ctx context.Context) {
	go func() {
		// 启动时清理过期上传分片与删除隔离区残留
		if removed := s.cleanupStaleUploads(); removed > 0 && s.logger != nil {
			s.logger.Info("已清理过期上传分片", zap.Int("files", removed))
		}
		s.cleanupQuarantineForActiveUsers(ctx)

		// 每小时清理文件库失效引用（只删 library_ref，不删除 blob）
		if s.lib != nil && s.db != nil {
			if _, err := s.lib.CleanupOrphanRefs(ctx, nil); err != nil && s.logger != nil {
				s.logger.Warn("清理文件库失效引用失败", zap.Error(err))
			}
		}

		hourly := time.NewTicker(time.Hour)
		daily := time.NewTicker(24 * time.Hour)
		defer hourly.Stop()
		defer daily.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-hourly.C:
				if s.lib != nil && s.db != nil {
					if _, err := s.lib.CleanupOrphanRefs(ctx, nil); err != nil && s.logger != nil {
						s.logger.Warn("清理文件库失效引用失败", zap.Error(err))
					}
				}
			case <-daily.C:
				if removed := s.cleanupStaleUploads(); removed > 0 && s.logger != nil {
					s.logger.Info("已清理过期上传分片", zap.Int("files", removed))
				}
				if s.db != nil {
					if _, err := s.shareCleanupRevokedShares(ctx); err != nil && s.logger != nil {
						s.logger.Warn("清理历史撤销分享失败", zap.Error(err))
					}
					_, _ = s.cleanupExpiredFriendRequests(ctx)
					_, _ = s.cleanupClearedChatMessages(ctx)
					s.cleanupQuarantineForActiveUsers(ctx)
					if s.lib != nil {
						if _, err := s.lib.SweepLibrary(ctx, nil); err != nil && s.logger != nil {
							s.logger.Warn("自动清理文件库失败", zap.Error(err))
						}
						if _, err := s.lib.PruneLibraryTrash(7 * 24 * 60 * 60 * 1000); err != nil && s.logger != nil {
							s.logger.Warn("清理文件库临时目录失败", zap.Error(err))
						}
					}
				}
			}
		}
	}()
}

func (s *serverState) fileRevokeShares(ctx context.Context, userID string, paths ...string) {
	if len(paths) == 0 {
		return
	}
	_, _ = s.shareRevokeFileSharesForPaths(ctx, userID, paths)
}

func (s *serverState) cleanupQuarantineForActiveUsers(ctx context.Context) {
	if s.db == nil {
		return
	}
	users, err := s.db.Users.ListActive(ctx)
	if err != nil {
		return
	}
	for _, user := range users {
		select {
		case <-ctx.Done():
			return
		default:
		}
		s.fileCollectQuarantineGarbage(ctx, user.ID)
		s.fileReconcileTrashUser(ctx, user.ID)
		if removed := s.fileCleanupTempArtifacts(ctx, user.ID); removed > 0 && s.logger != nil {
			s.logger.Debug("已清理文件临时残留", zap.String("userId", user.ID), zap.Int("files", removed))
		}
	}
}
