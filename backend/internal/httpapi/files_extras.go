package httpapi

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

type fileFavoriteView struct {
	ID        string `json:"id"`
	Path      string `json:"path"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	CreatedAt int64  `json:"createdAt"`
}

type fileFavoriteToggleResult struct {
	Favorited bool              `json:"favorited"`
	Favorite  *fileFavoriteView `json:"favorite,omitempty"`
}

type fileHistoryView struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	OpenedAt int64  `json:"openedAt"`
}

type fileDraftView struct {
	Content   string `json:"content"`
	Size      int64  `json:"size"`
	UpdatedAt int64  `json:"updatedAt"`
}

type fileRevisionView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	CreatedAt int64  `json:"createdAt"`
}

type fileRevisionDetail struct {
	ID        string `json:"id"`
	Path      string `json:"path"`
	Name      string `json:"name"`
	Content   string `json:"content"`
	Size      int64  `json:"size"`
	CreatedAt int64  `json:"createdAt"`
}

func (s *serverState) fileFavorites(ctx context.Context, userID string) ([]fileFavoriteView, error) {
	rows, err := fileFavoritesList(ctx, s, userID)
	if err != nil {
		return nil, err
	}
	out := make([]fileFavoriteView, 0, len(rows))
	for _, row := range rows {
		out = append(out, fileFavoriteView{
			ID: row.ID, Path: row.Path, Name: row.Name, Kind: row.Kind, CreatedAt: row.CreatedAt,
		})
	}
	return out, nil
}

func (s *serverState) fileToggleFavorite(ctx context.Context, userID, rel string) (*fileFavoriteToggleResult, error) {
	resolved, err := s.fileResolveExisting(ctx, userID, rel)
	if err != nil {
		return nil, err
	}
	existing, err := fileFavoriteFindByPath(ctx, s, userID, resolved.Rel)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		if _, err := fileFavoriteRemovePath(ctx, s, userID, resolved.Rel); err != nil {
			return nil, err
		}
		return &fileFavoriteToggleResult{Favorited: false}, nil
	}
	limit := s.config.Get().Limits.Files.Favorites
	count, err := fileFavoriteCount(ctx, s, userID)
	if err != nil {
		return nil, err
	}
	if count >= limit {
		return nil, apperr.BadRequest(fmt.Sprintf("收藏夹最多 %d 项，请先取消一些收藏", limit))
	}
	name := fileBaseNameWith(resolved.Rel, resolved.AllowConfigDir)
	if name == "" {
		name = "根目录"
	}
	kind := "file"
	if resolved.TargetStat != nil && resolved.TargetStat.IsDir() {
		kind = "dir"
	}
	row, err := fileFavoriteInsert(ctx, s, fileFavoriteRow{
		ID: id.New(), UserID: userID, Path: resolved.Rel, Name: name, Kind: kind,
		CreatedAt: time.Now().UnixMilli(),
	})
	if err != nil {
		return nil, err
	}
	view := &fileFavoriteView{
		ID: row.ID, Path: row.Path, Name: row.Name, Kind: row.Kind, CreatedAt: row.CreatedAt,
	}
	return &fileFavoriteToggleResult{Favorited: true, Favorite: view}, nil
}

func (s *serverState) fileHistory(ctx context.Context, userID string) ([]fileHistoryView, error) {
	limit := s.config.Get().Limits.Files.History
	if limit <= 0 {
		limit = 100
	}
	rows, err := fileHistoryList(ctx, s, userID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]fileHistoryView, 0, len(rows))
	for _, row := range rows {
		out = append(out, fileHistoryView{
			ID: row.ID, Path: row.Path, Name: row.Name, Kind: row.Kind, OpenedAt: row.OpenedAt,
		})
	}
	return out, nil
}

func (s *serverState) fileRecordHistory(ctx context.Context, userID, rel string) error {
	resolved, err := s.fileResolveExisting(ctx, userID, rel)
	if err != nil {
		return err
	}
	name := fileBaseNameWith(resolved.Rel, resolved.AllowConfigDir)
	if name == "" {
		name = "根目录"
	}
	kind := "file"
	if resolved.TargetStat != nil && resolved.TargetStat.IsDir() {
		kind = "dir"
	}
	limit := s.config.Get().Limits.Files.History
	if limit <= 0 {
		limit = 100
	}
	return fileHistoryUpsert(ctx, s, fileHistoryRow{
		ID: id.New(), UserID: userID, Path: resolved.Rel, Name: name, Kind: kind,
		OpenedAt: time.Now().UnixMilli(),
	}, limit)
}

func (s *serverState) fileDraftGet(ctx context.Context, userID, rel string) (*fileDraftView, error) {
	unlockContent := s.lockFileContentRead()
	defer unlockContent()
	normalized, err := fileNormalizeRelReadWith(rel, s.fileAllowConfigDir(ctx, userID))
	if err != nil {
		return nil, err
	}
	row, err := fileDraftFind(ctx, s, userID, normalized)
	if err != nil || row == nil {
		return nil, err
	}
	key := fileDraftContentKey(userID, normalized)
	data, err := s.fileDraftReadContent(key)
	if err != nil {
		return nil, err
	}
	if data == nil {
		// 元数据还在但正文已丢失，清掉残留记录，避免编辑器反复提示无效草稿。
		_, _ = fileDraftRemove(ctx, s, userID, normalized)
		return nil, nil
	}
	return &fileDraftView{Content: string(data), Size: int64(len(data)), UpdatedAt: row.UpdatedAt}, nil
}

func (s *serverState) fileSaveDraft(ctx context.Context, userID, rel, content string) (map[string]any, error) {
	resolved, err := s.fileResolveExisting(ctx, userID, rel)
	if err != nil {
		return nil, err
	}
	if resolved.TargetStat == nil || !resolved.TargetStat.Mode().IsRegular() {
		return nil, apperr.BadRequest("不是文件")
	}
	size := int64(len(content))
	// 草稿上限跟随在线编辑大小上限，大文件也能正常自动保存草稿。
	if size > s.fileTextMaxBytes() {
		return nil, apperr.BadRequest("草稿超过可编辑大小上限")
	}
	hash := library.FullHashBuffer([]byte(content))
	unlockContent := s.lockFileContentRead()
	defer unlockContent()
	unlock := s.fileContentLocks.lock("file-content:" + userID)
	defer unlock()

	key := fileDraftContentKey(userID, resolved.Rel)
	target := s.fileDraftContentPath(key)
	existing, err := fileDraftFind(ctx, s, userID, resolved.Rel)
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	if existing != nil && existing.Hash == hash {
		if info, statErr := os.Stat(target); statErr == nil && !info.IsDir() && info.Size() == size {
			if err := fileDraftUpsert(ctx, s, fileDraftRow{
				UserID: userID, Path: resolved.Rel, Hash: hash, Size: size, UpdatedAt: now,
			}); err != nil {
				return nil, err
			}
			return map[string]any{"savedAt": now}, nil
		}
	}
	if err := fileDraftPrepareQuota(ctx, s, userID, resolved.Rel, size); err != nil {
		return nil, err
	}
	if err := fileContentWriteAtomic(target, []byte(content)); err != nil {
		return nil, err
	}
	if err := fileDraftUpsert(ctx, s, fileDraftRow{
		UserID: userID, Path: resolved.Rel, Hash: hash, Size: size, UpdatedAt: now,
	}); err != nil {
		return nil, err
	}
	return map[string]any{"savedAt": now}, nil
}

// fileDraftDeleteLocked 删除草稿元数据并同步移除正文文件；调用方需已持有该用户的文件内容锁。
func (s *serverState) fileDraftDeleteLocked(ctx context.Context, userID, normalized string) error {
	if _, err := fileDraftRemove(ctx, s, userID, normalized); err != nil {
		return err
	}
	target := s.fileDraftContentPath(fileDraftContentKey(userID, normalized))
	if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (s *serverState) fileRemoveDraft(ctx context.Context, userID, rel string) error {
	normalized, err := fileNormalizeRelReadWith(rel, s.fileAllowConfigDir(ctx, userID))
	if err != nil {
		return err
	}
	unlockContent := s.lockFileContentRead()
	defer unlockContent()
	unlock := s.fileContentLocks.lock("file-content:" + userID)
	defer unlock()
	return s.fileDraftDeleteLocked(ctx, userID, normalized)
}

func (s *serverState) fileRevisions(ctx context.Context, userID, rel string) ([]fileRevisionView, error) {
	normalized, err := fileNormalizeRelReadWith(rel, s.fileAllowConfigDir(ctx, userID))
	if err != nil {
		return nil, err
	}
	rows, err := fileRevisionList(ctx, s, userID, normalized)
	if err != nil {
		return nil, err
	}
	out := make([]fileRevisionView, 0, len(rows))
	for _, row := range rows {
		out = append(out, fileRevisionView{
			ID: row.ID, Name: row.Name, Size: row.Size, CreatedAt: row.CreatedAt,
		})
	}
	return out, nil
}

func (s *serverState) fileRevisionGet(ctx context.Context, userID, revisionID string) (*fileRevisionDetail, error) {
	unlockContent := s.lockFileContentRead()
	defer unlockContent()
	row, err := fileRevisionFindOwned(ctx, s, userID, revisionID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("历史版本不存在")
	}
	data, err := s.fileRevisionReadBlob(row.Hash)
	if err != nil {
		return nil, err
	}
	return &fileRevisionDetail{
		ID: row.ID, Path: row.Path, Name: row.Name, Content: string(data),
		Size: row.Size, CreatedAt: row.CreatedAt,
	}, nil
}

func (s *serverState) fileClearRevisions(ctx context.Context, userID, rel string) (int64, error) {
	normalized, err := fileNormalizeRelReadWith(rel, s.fileAllowConfigDir(ctx, userID))
	if err != nil {
		return 0, err
	}
	unlockContent := s.lockFileContentRead()
	defer unlockContent()
	unlock := s.fileContentLocks.lock("file-content:" + userID)
	defer unlock()
	return fileRevisionRemoveByPath(ctx, s, userID, normalized)
}

func (s *serverState) fileCleanupOrphanRevisions(ctx context.Context, userID string) (int, error) {
	unlockContent := s.lockFileContentRead()
	defer unlockContent()
	unlock := s.fileContentLocks.lock("file-content:" + userID)
	defer unlock()
	paths, err := fileRevisionPaths(ctx, s, userID)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, path := range paths {
		_, resolveErr := s.fileResolveExisting(ctx, userID, path)
		if resolveErr == nil {
			continue
		}
		ae, ok := resolveErr.(*apperr.Error)
		if !ok || ae.Code != "NOT_FOUND" {
			// 只有确认源文件不存在时才清理；其它解析错误保留历史版本与草稿。
			if s != nil && s.logger != nil {
				s.logger.Warn("检查历史版本源文件失败，已保留历史与草稿")
			}
			continue
		}
		_, _ = fileRevisionRemoveByPath(ctx, s, userID, path)
		_ = s.fileDraftDeleteLocked(ctx, userID, path)
		removed++
	}
	return removed, nil
}
