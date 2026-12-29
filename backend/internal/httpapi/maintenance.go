package httpapi

import (
	"context"
	"fmt"
	"time"

	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/library"
)

// startBackgroundMaintenance 启动阶段 3 的后台维护任务（仅生产启动时传入 BackgroundCtx 才会运行）。
func (s *serverState) startBackgroundMaintenance(ctx context.Context) {
	go func() {
		// 启动时清理过期上传分片与删除隔离区残留
		if removed := s.cleanupStaleUploads(); removed > 0 && s.logger != nil {
			s.logger.Info("已清理过期上传分片", zap.Int("files", removed))
		}
		s.cleanupQuarantineForActiveUsers(ctx)
		library.StartChallengeJanitor(ctx)
		if cleaned, err := s.fileContentCleanupOrphans(ctx, s.fileDraftOrphanGrace(), nil); err != nil && s.logger != nil {
			s.logger.Warn("清理文件草稿/历史正文失败", zap.Error(err))
		} else if cleaned.Files() > 0 && s.logger != nil {
			s.logger.Info("已清理无引用的文件草稿/历史正文", zap.Int64("files", cleaned.Files()))
		}

		// 启动时对账：隔离区里仍有 blob 行的文件恢复回文件库
		if s.lib != nil && s.db != nil {
			s.lib.ReconcileLibraryTrash(ctx)
			// 清理超过保留天数的文件库隔离区目录
			if _, err := s.lib.PruneLibraryTrash(s.libraryTrashRetentionMs()); err != nil && s.logger != nil {
				s.logger.Warn("清理文件库隔离区失败", zap.Error(err))
			}
		}

		// 每小时清理文件库失效引用（只删 library_ref，不删除 blob）
		if s.lib != nil && s.db != nil {
			if _, err := s.lib.CleanupOrphanRefs(ctx, nil); err != nil && s.logger != nil {
				s.logger.Warn("清理文件库失效引用失败", zap.Error(err))
			}
		}
		// 撤销/过期分享在启动时先清理一次（与旧版一致），之后每天清理
		if s.db != nil {
			if _, err := s.shareCleanupRevokedShares(ctx); err != nil && s.logger != nil {
				s.logger.Warn("清理历史撤销分享失败", zap.Error(err))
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
				if removed := s.cleanupStaleUploads(); removed > 0 && s.logger != nil {
					s.logger.Info("已清理过期上传分片", zap.Int("files", removed))
				}
				if cleaned, err := s.fileContentCleanupOrphans(ctx, s.fileDraftOrphanGrace(), nil); err != nil && s.logger != nil {
					s.logger.Warn("清理文件草稿/历史正文失败", zap.Error(err))
				} else if cleaned.Files() > 0 && s.logger != nil {
					s.logger.Info("已清理无引用的文件草稿/历史正文", zap.Int64("files", cleaned.Files()))
				}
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
						s.lib.ReconcileLibraryTrash(ctx)
						_, _ = s.lib.PruneLibraryTrash(s.libraryTrashRetentionMs())
					}
					// 文件库物理清理保留给超级管理员手动触发（POST /api/library/cleanup），
					// 避免自动删除仍可用于秒传恢复的 blob。
				}
			}
		}
	}()
}

func (s *serverState) fileRevokeShares(ctx context.Context, userID string, paths ...string) {
	if len(paths) == 0 {
		return
	}
	revokeCtx := context.Background()
	if ctx != nil {
		revokeCtx = context.WithoutCancel(ctx)
	}
	removed, err := s.shareRevokeFileSharesForPaths(revokeCtx, userID, paths)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("撤销文件分享失败",
				zap.String("userId", userID),
				zap.Strings("paths", paths),
				zap.Error(err),
			)
		}
		return
	}
	if removed > 0 {
		name := fileBaseName(paths[0])
		if name == "" {
			name = "文件"
		}
		s.notificationPush(notificationPushInput{
			UserID: userID,
			Kind:   "share",
			Title:  "分享已自动取消",
			Body:   fmt.Sprintf("文件「%s」被重命名、移动、覆盖或删除，相关的 %d 条分享已失效。", name, removed),
			App:    "shares",
		})
	}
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
