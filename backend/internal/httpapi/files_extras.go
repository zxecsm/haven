package httpapi

import (
	"context"
	"fmt"
	"time"

	"github.com/zxecsm/haven/backend/internal/apperr"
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
	normalized, err := fileNormalizeRelReadWith(rel, s.fileAllowConfigDir(ctx, userID))
	if err != nil {
		return nil, err
	}
	row, err := fileDraftFind(ctx, s, userID, normalized)
	if err != nil || row == nil {
		return nil, err
	}
	return &fileDraftView{Content: row.Content, Size: row.Size, UpdatedAt: row.UpdatedAt}, nil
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
	if size > 2*1024*1024 {
		return nil, apperr.BadRequest("草稿超过 2MB")
	}
	now := time.Now().UnixMilli()
	if err := fileDraftSave(ctx, s, fileDraftRow{
		UserID: userID, Path: resolved.Rel, Content: content, Size: size, UpdatedAt: now,
	}); err != nil {
		return nil, err
	}
	return map[string]any{"savedAt": now}, nil
}

func (s *serverState) fileRemoveDraft(ctx context.Context, userID, rel string) error {
	normalized, err := fileNormalizeRelReadWith(rel, s.fileAllowConfigDir(ctx, userID))
	if err != nil {
		return err
	}
	_, err = fileDraftRemove(ctx, s, userID, normalized)
	return err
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
	row, err := fileRevisionFindOwned(ctx, s, userID, revisionID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("历史版本不存在")
	}
	return &fileRevisionDetail{
		ID: row.ID, Path: row.Path, Name: row.Name, Content: row.Content,
		Size: row.Size, CreatedAt: row.CreatedAt,
	}, nil
}

func (s *serverState) fileClearRevisions(ctx context.Context, userID, rel string) (int64, error) {
	normalized, err := fileNormalizeRelReadWith(rel, s.fileAllowConfigDir(ctx, userID))
	if err != nil {
		return 0, err
	}
	return fileRevisionRemoveByPath(ctx, s, userID, normalized)
}

func (s *serverState) fileCleanupOrphanRevisions(ctx context.Context, userID string) (int, error) {
	paths, err := fileRevisionPaths(ctx, s, userID)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, path := range paths {
		if _, err := s.fileResolveExisting(ctx, userID, path); err != nil {
			_, _ = fileRevisionRemoveByPath(ctx, s, userID, path)
			_, _ = fileDraftRemove(ctx, s, userID, path)
			removed++
		}
	}
	return removed, nil
}
