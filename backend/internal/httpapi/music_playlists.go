package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strings"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/cursor"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

type musicPlaylistDetail struct {
	Playlist musicPublicPlaylist `json:"playlist"`
	Tracks   []musicPublicTrack  `json:"tracks"`
}

func (s *serverState) musicPlaylistPublic(ctx context.Context, row *musicPlaylistRow, trackCount int64, favoriteOverride *bool, favCountOverride *int64) musicPublicPlaylist {
	cover := row.Cover
	firstTrackID := ""
	if row.FirstTrackID.Valid {
		firstTrackID = row.FirstTrackID.String
	}
	coverURL := ""
	if cover != "" && firstTrackID != "" {
		coverURL = fmt.Sprintf("/api/music/cover/%s?v=%s", firstTrackID, cover)
	}
	ownerName := row.OwnerName
	if ownerName == "" {
		if user, err := s.db.Users.FindByID(ctx, row.UserID); err == nil && user != nil {
			ownerName = user.DisplayName
			if ownerName == "" {
				ownerName = user.Username
			}
		}
	}
	favorite := row.Favorite == 1
	if favoriteOverride != nil {
		favorite = *favoriteOverride
	}
	favCount := row.FavoriteCount
	if favCountOverride != nil {
		favCount = *favCountOverride
	}
	return musicPublicPlaylist{
		ID: row.ID, Name: row.Name, Visibility: row.Visibility,
		OwnerID: row.UserID, OwnerName: ownerName, OwnerUsername: row.OwnerUsername,
		TrackCount: trackCount, Favorite: favorite, FavoriteCount: favCount,
		CoverURL: coverURL, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

func musicOwnPlaylistCursorValues(row *musicPlaylistRow) []cursor.Value {
	return []cursor.Value{row.SortOrder, row.CreatedAt, row.ID}
}

func musicPublicPlaylistCursorValues(row *musicPlaylistRow) []cursor.Value {
	return []cursor.Value{row.Favorite, row.FavoriteCount, row.UpdatedAt, row.ID}
}

func musicFavoritePlaylistCursorValues(row *musicPlaylistRow) []cursor.Value {
	return []cursor.Value{row.UpdatedAt, row.ID}
}

func (s *serverState) musicReadOwnPlaylistCursor(raw string) (*musicOwnPlaylistCursor, error) {
	values, err := cursor.Decode(raw, "music:playlists")
	if err != nil {
		return nil, err
	}
	if len(values) != 3 {
		return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
	}
	sortOrder, ok0 := values[0].(float64)
	createdAt, ok1 := values[1].(float64)
	idValue, ok2 := values[2].(string)
	if !ok0 || !ok1 || !ok2 {
		return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
	}
	return &musicOwnPlaylistCursor{SortOrder: int64(sortOrder), CreatedAt: int64(createdAt), ID: idValue}, nil
}

func musicPublicPlaylistScope(q string) string {
	return "music:public-playlists:" + strings.TrimSpace(q)
}

func musicFavoritePlaylistScope(q string) string {
	return "music:favorite-playlists:" + strings.TrimSpace(q)
}

func (s *serverState) musicReadPublicPlaylistCursor(raw, scope string) (*musicPublicPlaylistCursor, error) {
	values, err := cursor.Decode(raw, scope)
	if err != nil {
		return nil, err
	}
	if len(values) != 4 {
		return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
	}
	favorite, ok0 := values[0].(float64)
	favoriteCount, ok1 := values[1].(float64)
	updatedAt, ok2 := values[2].(float64)
	idValue, ok3 := values[3].(string)
	if !ok0 || !ok1 || !ok2 || !ok3 {
		return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
	}
	return &musicPublicPlaylistCursor{
		Favorite: int64(favorite), FavoriteCount: int64(favoriteCount),
		UpdatedAt: int64(updatedAt), ID: idValue,
	}, nil
}

func (s *serverState) musicReadFavoritePlaylistCursor(raw, scope string) (*musicFavoritePlaylistCursor, error) {
	values, err := cursor.Decode(raw, scope)
	if err != nil {
		return nil, err
	}
	if len(values) != 2 {
		return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
	}
	updatedAt, ok0 := values[0].(float64)
	idValue, ok1 := values[1].(string)
	if !ok0 || !ok1 {
		return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
	}
	return &musicFavoritePlaylistCursor{UpdatedAt: int64(updatedAt), ID: idValue}, nil
}

func (s *serverState) musicPlaylists(ctx context.Context, userID string, page, pageSize int, rawCursor string) (*musicPlaylistPage, error) {
	m := s.musicDB()
	safePageSize := pageSize
	if safePageSize < 1 {
		safePageSize = 100
	}
	if safePageSize > 500 {
		safePageSize = 500
	}
	safePage := page
	if safePage < 1 {
		safePage = 1
	}
	total, err := m.musicCountActivePlaylists(ctx, userID)
	if err != nil {
		return nil, err
	}
	view := func(row *musicPlaylistRow) musicPublicPlaylist {
		return s.musicPlaylistPublic(ctx, row, row.TrackCount, nil, nil)
	}
	if rawCursor != "" {
		cur, err := s.musicReadOwnPlaylistCursor(rawCursor)
		if err != nil {
			return nil, err
		}
		rows, err := m.musicListPlaylistsAfter(ctx, userID, *cur, safePageSize+1)
		if err != nil {
			return nil, err
		}
		pageRows := rows
		var next *string
		if len(rows) > safePageSize {
			pageRows = rows[:safePageSize]
			last := pageRows[len(pageRows)-1]
			encoded, encErr := musicEncodeCursor("music:playlists", musicOwnPlaylistCursorValues(last))
			if encErr != nil {
				return nil, encErr
			}
			next = &encoded
		}
		items := make([]musicPublicPlaylist, 0, len(pageRows))
		for _, row := range pageRows {
			items = append(items, view(row))
		}
		return &musicPlaylistPage{Items: items, Total: total, Page: 1, PageSize: safePageSize, NextCursor: next}, nil
	}
	rows, err := m.musicListPlaylists(ctx, userID, safePageSize, (safePage-1)*safePageSize)
	if err != nil {
		return nil, err
	}
	var next *string
	if int64(safePage*safePageSize) < total && len(rows) > 0 {
		last := rows[len(rows)-1]
		encoded, encErr := musicEncodeCursor("music:playlists", musicOwnPlaylistCursorValues(last))
		if encErr != nil {
			return nil, encErr
		}
		next = &encoded
	}
	items := make([]musicPublicPlaylist, 0, len(rows))
	for _, row := range rows {
		items = append(items, view(row))
	}
	return &musicPlaylistPage{Items: items, Total: total, Page: safePage, PageSize: safePageSize, NextCursor: next}, nil
}

func (s *serverState) musicPublicPlaylists(ctx context.Context, userID, q string, page, pageSize int, rawCursor string) (*musicPlaylistPage, error) {
	m := s.musicDB()
	safePageSize := pageSize
	if safePageSize < 1 {
		safePageSize = 1
	}
	if safePageSize > 100 {
		safePageSize = 100
	}
	safePage := page
	if safePage < 1 {
		safePage = 1
	}
	total, err := m.musicCountPublicPlaylists(ctx, userID, q)
	if err != nil {
		return nil, err
	}
	scope := musicPublicPlaylistScope(q)
	view := func(row *musicPlaylistRow) musicPublicPlaylist {
		return s.musicPlaylistPublic(ctx, row, row.TrackCount, nil, nil)
	}
	if rawCursor != "" {
		cur, err := s.musicReadPublicPlaylistCursor(rawCursor, scope)
		if err != nil {
			return nil, err
		}
		rows, err := m.musicListPublicPlaylistsAfter(ctx, userID, q, *cur, safePageSize+1)
		if err != nil {
			return nil, err
		}
		pageRows := rows
		var next *string
		if len(rows) > safePageSize {
			pageRows = rows[:safePageSize]
			last := pageRows[len(pageRows)-1]
			encoded, encErr := musicEncodeCursor(scope, musicPublicPlaylistCursorValues(last))
			if encErr != nil {
				return nil, encErr
			}
			next = &encoded
		}
		items := make([]musicPublicPlaylist, 0, len(pageRows))
		for _, row := range pageRows {
			items = append(items, view(row))
		}
		return &musicPlaylistPage{Items: items, Total: total, Page: 1, PageSize: safePageSize, NextCursor: next}, nil
	}
	rows, err := m.musicListPublicPlaylists(ctx, userID, q, safePageSize, (safePage-1)*safePageSize)
	if err != nil {
		return nil, err
	}
	var next *string
	if int64(safePage*safePageSize) < total && len(rows) > 0 {
		last := rows[len(rows)-1]
		encoded, encErr := musicEncodeCursor(scope, musicPublicPlaylistCursorValues(last))
		if encErr != nil {
			return nil, encErr
		}
		next = &encoded
	}
	items := make([]musicPublicPlaylist, 0, len(rows))
	for _, row := range rows {
		items = append(items, view(row))
	}
	return &musicPlaylistPage{Items: items, Total: total, Page: safePage, PageSize: safePageSize, NextCursor: next}, nil
}

func (s *serverState) musicFavoritePlaylists(ctx context.Context, userID, q string, page, pageSize int, rawCursor string) (*musicPlaylistPage, error) {
	m := s.musicDB()
	safePageSize := pageSize
	if safePageSize < 1 {
		safePageSize = 50
	}
	if safePageSize > 500 {
		safePageSize = 500
	}
	safePage := page
	if safePage < 1 {
		safePage = 1
	}
	total, err := m.musicCountFavoritePlaylists(ctx, userID, q)
	if err != nil {
		return nil, err
	}
	scope := musicFavoritePlaylistScope(q)
	view := func(row *musicPlaylistRow) musicPublicPlaylist {
		return s.musicPlaylistPublic(ctx, row, row.TrackCount, nil, nil)
	}
	if rawCursor != "" {
		cur, err := s.musicReadFavoritePlaylistCursor(rawCursor, scope)
		if err != nil {
			return nil, err
		}
		rows, err := m.musicListFavoritePlaylistsAfter(ctx, userID, q, *cur, safePageSize+1)
		if err != nil {
			return nil, err
		}
		pageRows := rows
		var next *string
		if len(rows) > safePageSize {
			pageRows = rows[:safePageSize]
			last := pageRows[len(pageRows)-1]
			encoded, encErr := musicEncodeCursor(scope, musicFavoritePlaylistCursorValues(last))
			if encErr != nil {
				return nil, encErr
			}
			next = &encoded
		}
		items := make([]musicPublicPlaylist, 0, len(pageRows))
		for _, row := range pageRows {
			items = append(items, view(row))
		}
		return &musicPlaylistPage{Items: items, Total: total, Page: 1, PageSize: safePageSize, NextCursor: next}, nil
	}
	rows, err := m.musicListFavoritePlaylists(ctx, userID, q, safePageSize, (safePage-1)*safePageSize)
	if err != nil {
		return nil, err
	}
	var next *string
	if int64(safePage*safePageSize) < total && len(rows) > 0 {
		last := rows[len(rows)-1]
		encoded, encErr := musicEncodeCursor(scope, musicFavoritePlaylistCursorValues(last))
		if encErr != nil {
			return nil, encErr
		}
		next = &encoded
	}
	items := make([]musicPublicPlaylist, 0, len(rows))
	for _, row := range rows {
		items = append(items, view(row))
	}
	return &musicPlaylistPage{Items: items, Total: total, Page: safePage, PageSize: safePageSize, NextCursor: next}, nil
}

func (s *serverState) musicCreatePlaylist(ctx context.Context, userID, name, visibility string) (*musicPublicPlaylist, error) {
	trimmed := truncateString(noteTrimSpace(name), 100)
	if trimmed == "" {
		return nil, apperr.BadRequest("歌单名称不能为空")
	}
	if visibility != "public" && visibility != "private" {
		return nil, apperr.BadRequest("歌单可见性不正确")
	}
	m := s.musicDB()
	if err := s.musicAssertCanCreatePlaylist(ctx, m, userID); err != nil {
		return nil, err
	}
	sortOrder, err := m.musicMaxPlaylistSortOrder(ctx, userID)
	if err != nil {
		return nil, err
	}
	now := timeutil.NowMs()
	row, err := m.musicCreatePlaylist(ctx, id.New(), userID, trimmed, visibility, sortOrder+1024, now)
	if err != nil {
		return nil, err
	}
	s.musicPublishPlaylists(userID)
	out := s.musicPlaylistPublic(ctx, row, 0, nil, nil)
	return &out, nil
}

func (s *serverState) musicUpdatePlaylist(ctx context.Context, userID, playlistID string, name *string, visibility *string) (*musicPublicPlaylist, error) {
	m := s.musicDB()
	playlist, err := m.musicFindPlaylist(ctx, userID, playlistID)
	if err != nil {
		return nil, err
	}
	if playlist == nil {
		return nil, apperr.NotFound("歌单不存在")
	}
	patch := musicPlaylistPatch{}
	if name != nil {
		trimmed := truncateString(noteTrimSpace(*name), 100)
		if trimmed == "" {
			return nil, apperr.BadRequest("歌单名称不能为空")
		}
		patch.Name = &trimmed
	}
	if visibility != nil {
		if *visibility != "public" && *visibility != "private" {
			return nil, apperr.BadRequest("歌单可见性不正确")
		}
		value := *visibility
		patch.Visibility = &value
	}
	if patch.Name == nil && patch.Visibility == nil {
		return nil, apperr.BadRequest("没有需要修改的内容")
	}
	if err := m.musicUpdatePlaylist(ctx, playlistID, patch, timeutil.NowMs()); err != nil {
		return nil, err
	}
	row, err := m.musicFindPlaylist(ctx, userID, playlistID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		row = playlist
	}
	stats, err := m.musicPlaylistStats(ctx, playlistID)
	if err != nil {
		return nil, err
	}
	favorite, err := m.musicIsPlaylistFavorite(ctx, userID, playlistID)
	if err != nil {
		return nil, err
	}
	favCount, err := m.musicPlaylistFavoriteCount(ctx, playlistID)
	if err != nil {
		return nil, err
	}
	row.Cover = ""
	if stats.Cover.Valid {
		row.Cover = stats.Cover.String
	}
	row.FirstTrackID = stats.FirstTrackID
	s.musicPublishPlaylists(userID)
	out := s.musicPlaylistPublic(ctx, row, stats.TrackCount, &favorite, &favCount)
	return &out, nil
}

func musicFloorHalf(gap int64) int64 {
	return int64(math.Floor(float64(gap) / 2))
}

func (s *serverState) musicPositionPlaylist(ctx context.Context, userID, playlistID string, beforeID, afterID *string) (*musicPublicPlaylist, error) {
	m := s.musicDB()
	playlist, err := m.musicFindPlaylist(ctx, userID, playlistID)
	if err != nil {
		return nil, err
	}
	if playlist == nil {
		return nil, apperr.NotFound("歌单不存在")
	}
	anchorID := ""
	if beforeID != nil {
		anchorID = *beforeID
	} else if afterID != nil {
		anchorID = *afterID
	}
	var anchor *musicPlaylistRow
	if anchorID != "" {
		anchor, err = m.musicFindPlaylist(ctx, userID, anchorID)
		if err != nil {
			return nil, err
		}
	}
	if anchor != nil && anchor.ID == playlistID {
		count, err := m.musicCountPlaylistTracks(ctx, playlistID)
		if err != nil {
			return nil, err
		}
		out := s.musicPlaylistPublic(ctx, playlist, count, nil, nil)
		return &out, nil
	}
	order, err := m.musicPlaylistOrder(ctx, userID)
	if err != nil {
		return nil, err
	}
	filtered := make([]musicPlaylistItemRow, 0, len(order))
	for _, item := range order {
		if item.TrackID != playlistID {
			filtered = append(filtered, item)
		}
	}
	order = filtered
	maxSort, err := m.musicMaxPlaylistSortOrder(ctx, userID)
	if err != nil {
		return nil, err
	}
	sortOrder := maxSort + 1024
	if anchor != nil {
		insertBefore := beforeID != nil
		index := -1
		for i, item := range order {
			if item.TrackID == anchor.ID {
				index = i
				break
			}
		}
		if index < 0 {
			index = len(order)
		}
		if !insertBefore {
			index++
		}
		var prev, next *musicPlaylistItemRow
		if index-1 >= 0 && index-1 < len(order) {
			prev = &order[index-1]
		}
		if index >= 0 && index < len(order) {
			next = &order[index]
		}
		if prev != nil && next != nil {
			gap := next.SortOrder - prev.SortOrder
			if gap > 1 {
				sortOrder = prev.SortOrder + musicFloorHalf(gap)
			} else {
				for i := range order {
					value := int64(i+1) * 1024
					if err := m.musicSetPlaylistSortOrder(ctx, order[i].TrackID, userID, value); err != nil {
						return nil, err
					}
					order[i].SortOrder = value
				}
				var before, after *musicPlaylistItemRow
				if index-1 >= 0 && index-1 < len(order) {
					before = &order[index-1]
				}
				if index >= 0 && index < len(order) {
					after = &order[index]
				}
				if before != nil {
					afterSort := before.SortOrder + 2048
					if after != nil {
						afterSort = after.SortOrder
					}
					sortOrder = before.SortOrder + musicFloorHalf(afterSort-before.SortOrder)
				} else if after != nil {
					sortOrder = after.SortOrder - 1024
				} else {
					sortOrder = 1024 - 1024
				}
			}
		} else if prev != nil {
			sortOrder = prev.SortOrder + 1024
		} else if next != nil {
			sortOrder = next.SortOrder - 1024
		}
	}
	if err := m.musicSetPlaylistSortOrder(ctx, playlistID, userID, sortOrder); err != nil {
		return nil, err
	}
	row, err := m.musicFindPlaylist(ctx, userID, playlistID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		row = playlist
	}
	stats, err := m.musicPlaylistStats(ctx, playlistID)
	if err != nil {
		return nil, err
	}
	favorite, err := m.musicIsPlaylistFavorite(ctx, userID, playlistID)
	if err != nil {
		return nil, err
	}
	favCount, err := m.musicPlaylistFavoriteCount(ctx, playlistID)
	if err != nil {
		return nil, err
	}
	row.Cover = ""
	if stats.Cover.Valid {
		row.Cover = stats.Cover.String
	}
	row.FirstTrackID = stats.FirstTrackID
	s.musicPublishPlaylists(userID)
	out := s.musicPlaylistPublic(ctx, row, stats.TrackCount, &favorite, &favCount)
	return &out, nil
}

func (s *serverState) musicRevokeSharesForTarget(ctx context.Context, q musicQuerier, userID, kind, targetID string, now int64) {
	res, err := q.ExecContext(ctx,
		`UPDATE share SET revoked_at = ?
		 WHERE user_id = ? AND kind = ? AND target_id = ? AND revoked_at IS NULL`,
		now, userID, kind, targetID)
	if err != nil {
		return
	}
	if changed, _ := res.RowsAffected(); changed > 0 {
		s.pushToUser(userID, "shares", map[string]any{"type": "shares"})
	}
}

func (s *serverState) musicRemovePlaylist(ctx context.Context, userID, playlistID string) error {
	m := s.musicDB()
	playlist, err := m.musicFindPlaylist(ctx, userID, playlistID)
	if err != nil {
		return err
	}
	if playlist == nil {
		return apperr.NotFound("歌单不存在")
	}
	now := timeutil.NowMs()
	if _, err := m.musicSoftDeletePlaylist(ctx, userID, playlistID, now); err != nil {
		return err
	}
	s.musicRevokeSharesForTarget(ctx, m.q, userID, "playlist", playlistID, now)
	s.musicPublishPlaylists(userID)
	return nil
}

func (s *serverState) musicSetPlaylistsVisibility(ctx context.Context, userID string, ids []string, visibility string) (map[string]any, error) {
	unique := musicUniqueStrings(ids)
	if err := s.musicAssertBatchSize(len(unique)); err != nil {
		return nil, err
	}
	if visibility != "public" && visibility != "private" {
		return nil, apperr.BadRequest("歌单可见性不正确")
	}
	now := timeutil.NowMs()
	var updated, skipped int
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txm := &musicDB{q: tx}
		for _, playlistID := range unique {
			playlist, err := txm.musicFindPlaylist(ctx, userID, playlistID)
			if err != nil {
				return err
			}
			if playlist == nil {
				skipped++
				continue
			}
			value := visibility
			if err := txm.musicUpdatePlaylist(ctx, playlistID, musicPlaylistPatch{Visibility: &value}, now); err != nil {
				return err
			}
			updated++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if updated > 0 {
		s.musicPublishPlaylists(userID)
	}
	return map[string]any{"updated": updated, "skipped": skipped}, nil
}

func (s *serverState) musicRemovePlaylists(ctx context.Context, userID string, ids []string) (map[string]any, error) {
	unique := musicUniqueStrings(ids)
	if err := s.musicAssertBatchSize(len(unique)); err != nil {
		return nil, err
	}
	var removed, skipped int
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txm := &musicDB{q: tx}
		for _, playlistID := range unique {
			playlist, err := txm.musicFindPlaylist(ctx, userID, playlistID)
			if err != nil {
				return err
			}
			if playlist == nil {
				skipped++
				continue
			}
			now := timeutil.NowMs()
			if _, err := txm.musicSoftDeletePlaylist(ctx, userID, playlistID, now); err != nil {
				return err
			}
			s.musicRevokeSharesForTarget(ctx, txm.q, userID, "playlist", playlistID, now)
			removed++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if removed > 0 {
		s.musicPublishPlaylists(userID)
	}
	return map[string]any{"removed": removed, "skipped": skipped}, nil
}

func (s *serverState) musicTrashPlaylists(ctx context.Context, userID string, page, pageSize int, rawCursor string) (*musicPlaylistPage, error) {
	m := s.musicDB()
	safePageSize := pageSize
	if safePageSize < 1 {
		safePageSize = 100
	}
	if safePageSize > 200 {
		safePageSize = 200
	}
	safePage := page
	if safePage < 1 {
		safePage = 1
	}
	view := func(row *musicPlaylistRow) musicPublicPlaylist {
		return s.musicPlaylistPublic(ctx, row, row.TrackCount, nil, nil)
	}
	if rawCursor != "" {
		values, err := cursor.Decode(rawCursor, "music:trash-playlists")
		if err != nil {
			return nil, err
		}
		if len(values) != 2 {
			return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
		}
		deletedAt, ok0 := values[0].(float64)
		idValue, ok1 := values[1].(string)
		if !ok0 || !ok1 {
			return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
		}
		rows, err := m.musicListTrashPlaylistsAfter(ctx, userID, int64(deletedAt), idValue, safePageSize+1)
		if err != nil {
			return nil, err
		}
		pageRows := rows
		var next *string
		if len(rows) > safePageSize {
			pageRows = rows[:safePageSize]
			last := pageRows[len(pageRows)-1]
			encoded, encErr := musicEncodeCursor("music:trash-playlists", []cursor.Value{last.DeletedAt.Int64, last.ID})
			if encErr != nil {
				return nil, encErr
			}
			next = &encoded
		}
		total, err := m.musicCountTrashPlaylists(ctx, userID)
		if err != nil {
			return nil, err
		}
		items := make([]musicPublicPlaylist, 0, len(pageRows))
		for _, row := range pageRows {
			items = append(items, view(row))
		}
		return &musicPlaylistPage{Items: items, Total: total, Page: 1, PageSize: safePageSize, NextCursor: next}, nil
	}
	rows, total, err := m.musicListTrashPlaylists(ctx, userID, safePageSize, (safePage-1)*safePageSize)
	if err != nil {
		return nil, err
	}
	var next *string
	if int64(safePage*safePageSize) < total && len(rows) > 0 {
		last := rows[len(rows)-1]
		encoded, encErr := musicEncodeCursor("music:trash-playlists", []cursor.Value{last.DeletedAt.Int64, last.ID})
		if encErr != nil {
			return nil, encErr
		}
		next = &encoded
	}
	items := make([]musicPublicPlaylist, 0, len(rows))
	for _, row := range rows {
		items = append(items, view(row))
	}
	return &musicPlaylistPage{Items: items, Total: total, Page: safePage, PageSize: safePageSize, NextCursor: next}, nil
}

func (s *serverState) musicRestorePlaylists(ctx context.Context, userID string, ids []string) (map[string]any, error) {
	unique := musicUniqueStrings(ids)
	if err := s.musicAssertBatchSize(len(unique)); err != nil {
		return nil, err
	}
	now := timeutil.NowMs()
	owners := map[string]bool{}
	var restored int
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txm := &musicDB{q: tx}
		for _, playlistID := range unique {
			row, err := txm.musicFindAnyPlaylistByID(ctx, playlistID)
			if err != nil {
				return err
			}
			if row == nil || !row.DeletedAt.Valid {
				continue
			}
			if row.UserID != userID && !s.musicIsSuperadmin(ctx, txm, userID) {
				continue
			}
			changed, err := txm.musicRestorePlaylist(ctx, row.UserID, playlistID, now)
			if err != nil {
				return err
			}
			restored += int(changed)
			owners[row.UserID] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if restored > 0 {
		owners[userID] = true
		for owner := range owners {
			s.musicPublishPlaylists(owner)
		}
	}
	return map[string]any{"restored": restored}, nil
}

func (s *serverState) musicPurgePlaylists(ctx context.Context, userID string, ids []string) (map[string]any, error) {
	unique := musicUniqueStrings(ids)
	if err := s.musicAssertBatchSize(len(unique)); err != nil {
		return nil, err
	}
	var purged int
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txm := &musicDB{q: tx}
		super := s.musicIsSuperadmin(ctx, txm, userID)
		for _, playlistID := range unique {
			row, err := txm.musicFindAnyPlaylistByID(ctx, playlistID)
			if err != nil {
				return err
			}
			if row == nil || !row.DeletedAt.Valid {
				continue
			}
			if row.UserID != userID && !super {
				continue
			}
			if _, err := txm.musicRemovePlaylist(ctx, row.UserID, playlistID); err != nil {
				return err
			}
			s.musicRevokeSharesForTarget(ctx, txm.q, row.UserID, "playlist", playlistID, timeutil.NowMs())
			purged++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if purged > 0 {
		s.musicPublishPlaylists(userID)
	}
	return map[string]any{"purged": purged}, nil
}

func (s *serverState) musicEmptyPlaylistTrash(ctx context.Context, userID string) (map[string]any, error) {
	m := s.musicDB()
	rows, err := m.musicEmptyPlaylistTrash(ctx, userID)
	if err != nil {
		return nil, err
	}
	if len(rows) > 0 {
		s.musicPublishPlaylists(userID)
	}
	return map[string]any{"purged": len(rows)}, nil
}

func (s *serverState) musicPlaylistTracksForViewer(ctx context.Context, m *musicDB, playlist *musicPlaylistRow, viewerID string) ([]*musicTrackRow, error) {
	if s.musicIsSuperadmin(ctx, m, viewerID) && playlist.UserID != viewerID {
		return m.musicListPlaylistTracks(ctx, playlist.ID, playlist.UserID)
	}
	return m.musicListPlaylistTracks(ctx, playlist.ID, viewerID)
}

func (s *serverState) musicPlaylist(ctx context.Context, userID, playlistID string) (*musicPlaylistDetail, error) {
	m := s.musicDB()
	playlist, err := m.musicFindPlaylistByID(ctx, playlistID)
	if err != nil {
		return nil, err
	}
	if playlist == nil {
		return nil, apperr.NotFound("歌单不存在")
	}
	if playlist.Visibility != "public" && playlist.UserID != userID && !s.musicIsSuperadmin(ctx, m, userID) {
		return nil, apperr.NotFound("歌单不存在")
	}
	tracks, err := s.musicPlaylistTracksForViewer(ctx, m, playlist, userID)
	if err != nil {
		return nil, err
	}
	row := *playlist
	row.Cover = ""
	row.FirstTrackID = sql.NullString{}
	if len(tracks) > 0 {
		row.Cover = tracks[0].Cover
		row.FirstTrackID = sql.NullString{String: tracks[0].ID, Valid: true}
	}
	favorite, err := m.musicIsPlaylistFavorite(ctx, userID, playlist.ID)
	if err != nil {
		return nil, err
	}
	favCount, err := m.musicPlaylistFavoriteCount(ctx, playlist.ID)
	if err != nil {
		return nil, err
	}
	summary := s.musicPlaylistPublic(ctx, &row, int64(len(tracks)), &favorite, &favCount)
	publicTracks := make([]musicPublicTrack, 0, len(tracks))
	for _, track := range tracks {
		publicTracks = append(publicTracks, musicToPublicTrack(track, false))
	}
	return &musicPlaylistDetail{Playlist: summary, Tracks: publicTracks}, nil
}

func (s *serverState) musicPlaylistTracks(ctx context.Context, userID, playlistID string) ([]musicPublicTrack, error) {
	detail, err := s.musicPlaylist(ctx, userID, playlistID)
	if err != nil {
		return nil, err
	}
	return detail.Tracks, nil
}

func (s *serverState) musicPlaylistHeadSortStart(ctx context.Context, m *musicDB, playlistID string, count int) (int64, error) {
	minSort, hasMin, err := m.musicMinPlaylistItemSortOrder(ctx, playlistID)
	if err != nil {
		return 0, err
	}
	base := int64(1024)
	if hasMin {
		base = minSort
	}
	if count < 0 {
		count = 0
	}
	return base - int64(count)*1024, nil
}

func (s *serverState) musicAddPlaylistTrackWithSort(ctx context.Context, userID, playlistID, trackID string, sortOrder *int64, publish bool) (map[string]any, error) {
	m := s.musicDB()
	playlist, err := m.musicFindPlaylist(ctx, userID, playlistID)
	if err != nil {
		return nil, err
	}
	if playlist == nil {
		return nil, apperr.NotFound("歌单不存在")
	}
	if _, err := s.musicRequireTrackAccess(ctx, m, userID, trackID); err != nil {
		return nil, err
	}
	order, err := m.musicPlaylistItemOrder(ctx, playlistID)
	if err != nil {
		return nil, err
	}
	exists := false
	for _, item := range order {
		if item.TrackID == trackID {
			exists = true
			break
		}
	}
	if !exists {
		if err := s.musicAssertCanAddPlaylistTracks(ctx, m, playlistID, 1); err != nil {
			return nil, err
		}
	}
	added, err := m.musicAddPlaylistTrack(ctx, playlistID, trackID, sortOrder)
	if err != nil {
		return nil, err
	}
	if added {
		if err := m.musicTouchPlaylist(ctx, playlistID, timeutil.NowMs()); err != nil {
			return nil, err
		}
	}
	if publish {
		s.musicPublishPlaylists(userID)
	}
	count := 0
	if added {
		count = 1
	}
	return map[string]any{"added": count}, nil
}

func (s *serverState) musicAddPlaylistTrack(ctx context.Context, userID, playlistID, trackID string) (map[string]any, error) {
	return s.musicAddPlaylistTrackWithSort(ctx, userID, playlistID, trackID, nil, true)
}

func (s *serverState) musicAddPlaylistTracks(ctx context.Context, userID, playlistID string, trackIDs []string) (map[string]any, error) {
	unique := musicUniqueStrings(trackIDs)
	if err := s.musicAssertBatchSize(len(unique)); err != nil {
		return nil, err
	}
	now := timeutil.NowMs()
	var added int64
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txm := &musicDB{q: tx}
		playlist, err := txm.musicFindPlaylist(ctx, userID, playlistID)
		if err != nil {
			return err
		}
		if playlist == nil {
			return apperr.NotFound("歌单不存在")
		}
		for _, trackID := range unique {
			if _, err := s.musicRequireTrackAccess(ctx, txm, userID, trackID); err != nil {
				return err
			}
		}
		order, err := txm.musicPlaylistItemOrder(ctx, playlistID)
		if err != nil {
			return err
		}
		existing := make(map[string]bool, len(order))
		for _, item := range order {
			existing[item.TrackID] = true
		}
		fresh := make([]string, 0, len(unique))
		for _, trackID := range unique {
			if !existing[trackID] {
				fresh = append(fresh, trackID)
			}
		}
		if err := s.musicAssertCanAddPlaylistTracks(ctx, txm, playlistID, len(fresh)); err != nil {
			return err
		}
		added, err = txm.musicAddPlaylistTracks(ctx, playlistID, fresh)
		if err != nil {
			return err
		}
		if added > 0 {
			if err := txm.musicTouchPlaylist(ctx, playlistID, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.musicPublishPlaylists(userID)
	return map[string]any{"added": int(added), "skipped": len(unique) - int(added)}, nil
}

func (s *serverState) musicRemovePlaylistTrack(ctx context.Context, userID, playlistID, trackID string) (map[string]any, error) {
	m := s.musicDB()
	playlist, err := m.musicFindPlaylist(ctx, userID, playlistID)
	if err != nil {
		return nil, err
	}
	if playlist == nil {
		return nil, apperr.NotFound("歌单不存在")
	}
	now := timeutil.NowMs()
	if err := m.musicRemovePlaylistTrack(ctx, playlistID, trackID); err != nil {
		return nil, err
	}
	if err := m.musicTouchPlaylist(ctx, playlistID, now); err != nil {
		return nil, err
	}
	s.musicPublishPlaylists(userID)
	return map[string]any{"ok": true}, nil
}

func (s *serverState) musicRemovePlaylistTracks(ctx context.Context, userID, playlistID string, trackIDs []string) (map[string]any, error) {
	unique := musicUniqueStrings(trackIDs)
	if err := s.musicAssertBatchSize(len(unique)); err != nil {
		return nil, err
	}
	var removed int64
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txm := &musicDB{q: tx}
		playlist, err := txm.musicFindPlaylist(ctx, userID, playlistID)
		if err != nil {
			return err
		}
		if playlist == nil {
			return apperr.NotFound("歌单不存在")
		}
		removed, err = txm.musicRemovePlaylistTracks(ctx, playlistID, unique)
		if err != nil {
			return err
		}
		if removed > 0 {
			if err := txm.musicTouchPlaylist(ctx, playlistID, timeutil.NowMs()); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.musicPublishPlaylists(userID)
	return map[string]any{"removed": removed}, nil
}

func (s *serverState) musicPositionPlaylistTrack(ctx context.Context, userID, playlistID, trackID string, beforeID, afterID *string) (map[string]any, error) {
	m := s.musicDB()
	playlist, err := m.musicFindPlaylist(ctx, userID, playlistID)
	if err != nil {
		return nil, err
	}
	if playlist == nil {
		return nil, apperr.NotFound("歌单不存在")
	}
	order, err := m.musicPlaylistItemOrder(ctx, playlistID)
	if err != nil {
		return nil, err
	}
	found := false
	for _, item := range order {
		if item.TrackID == trackID {
			found = true
			break
		}
	}
	if !found {
		return nil, apperr.NotFound("歌曲不在歌单中")
	}
	anchorID := ""
	if beforeID != nil {
		anchorID = *beforeID
	} else if afterID != nil {
		anchorID = *afterID
	}
	if anchorID == trackID {
		return map[string]any{"ok": true}, nil
	}
	if anchorID != "" {
		hasAnchor := false
		for _, item := range order {
			if item.TrackID == anchorID {
				hasAnchor = true
				break
			}
		}
		if !hasAnchor {
			return nil, apperr.BadRequest("目标歌曲不在歌单中")
		}
	}
	list := make([]musicPlaylistItemRow, 0, len(order))
	for _, item := range order {
		if item.TrackID != trackID {
			list = append(list, item)
		}
	}
	sortOrder := int64(1024)
	if len(list) > 0 {
		sortOrder = list[len(list)-1].SortOrder + 1024
	}
	if anchorID != "" {
		insertBefore := beforeID != nil
		index := -1
		for i, item := range list {
			if item.TrackID == anchorID {
				index = i
				break
			}
		}
		if index < 0 {
			index = len(list)
		}
		if !insertBefore {
			index++
		}
		var prev, next *musicPlaylistItemRow
		if index-1 >= 0 && index-1 < len(list) {
			prev = &list[index-1]
		}
		if index >= 0 && index < len(list) {
			next = &list[index]
		}
		if prev != nil && next != nil {
			gap := next.SortOrder - prev.SortOrder
			if gap > 1 {
				sortOrder = prev.SortOrder + musicFloorHalf(gap)
			} else {
				for i := range list {
					value := int64(i+1) * 1024
					if err := m.musicSetPlaylistItemSortOrder(ctx, playlistID, list[i].TrackID, value); err != nil {
						return nil, err
					}
					list[i].SortOrder = value
				}
				var before, after *musicPlaylistItemRow
				if index-1 >= 0 && index-1 < len(list) {
					before = &list[index-1]
				}
				if index >= 0 && index < len(list) {
					after = &list[index]
				}
				if before != nil {
					afterSort := before.SortOrder + 2048
					if after != nil {
						afterSort = after.SortOrder
					}
					sortOrder = before.SortOrder + musicFloorHalf(afterSort-before.SortOrder)
				} else if after != nil {
					sortOrder = after.SortOrder - 1024
				} else {
					sortOrder = 1024 - 1024
				}
			}
		} else if prev != nil {
			sortOrder = prev.SortOrder + 1024
		} else if next != nil {
			sortOrder = next.SortOrder - 1024
		}
	}
	if err := m.musicSetPlaylistItemSortOrder(ctx, playlistID, trackID, sortOrder); err != nil {
		return nil, err
	}
	if err := m.musicTouchPlaylist(ctx, playlistID, timeutil.NowMs()); err != nil {
		return nil, err
	}
	s.musicPublishPlaylists(userID)
	return map[string]any{"ok": true}, nil
}

func (s *serverState) musicPositionPlaylistTracks(ctx context.Context, userID, playlistID string, trackIDs []string, beforeID, afterID *string) (map[string]any, error) {
	unique := musicUniqueStrings(trackIDs)
	if err := s.musicAssertBatchSize(len(unique)); err != nil {
		return nil, err
	}
	m := s.musicDB()
	playlist, err := m.musicFindPlaylist(ctx, userID, playlistID)
	if err != nil {
		return nil, err
	}
	if playlist == nil {
		return nil, apperr.NotFound("歌单不存在")
	}
	order, err := m.musicPlaylistItemOrder(ctx, playlistID)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]musicPlaylistItemRow, len(order))
	for _, item := range order {
		byID[item.TrackID] = item
	}
	for _, trackID := range unique {
		if _, ok := byID[trackID]; !ok {
			return nil, apperr.NotFound("歌曲不在歌单中")
		}
	}
	selected := make(map[string]bool, len(unique))
	for _, trackID := range unique {
		selected[trackID] = true
	}
	anchorID := ""
	if beforeID != nil {
		anchorID = *beforeID
	} else if afterID != nil {
		anchorID = *afterID
	}
	if anchorID != "" && selected[anchorID] {
		return map[string]any{"ok": true}, nil
	}
	if anchorID != "" {
		if _, ok := byID[anchorID]; !ok {
			return nil, apperr.BadRequest("目标歌曲不在歌单中")
		}
	}
	moving := make([]musicPlaylistItemRow, 0, len(unique))
	for _, trackID := range unique {
		moving = append(moving, byID[trackID])
	}
	rest := make([]musicPlaylistItemRow, 0, len(order)-len(moving))
	for _, item := range order {
		if !selected[item.TrackID] {
			rest = append(rest, item)
		}
	}
	index := len(rest)
	if anchorID != "" {
		index = -1
		for i, item := range rest {
			if item.TrackID == anchorID {
				index = i
				break
			}
		}
		if index < 0 {
			index = len(rest)
		}
		if afterID != nil {
			index++
		}
	}
	merged := make([]musicPlaylistItemRow, 0, len(rest)+len(moving))
	merged = append(merged, rest[:index]...)
	merged = append(merged, moving...)
	merged = append(merged, rest[index:]...)
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txm := &musicDB{q: tx}
		for i := range merged {
			value := int64(i+1) * 1024
			if merged[i].SortOrder != value {
				if err := txm.musicSetPlaylistItemSortOrder(ctx, playlistID, merged[i].TrackID, value); err != nil {
					return err
				}
			}
		}
		return txm.musicTouchPlaylist(ctx, playlistID, timeutil.NowMs())
	})
	if err != nil {
		return nil, err
	}
	s.musicPublishPlaylists(userID)
	return map[string]any{"ok": true}, nil
}

func (s *serverState) musicFavoritePlaylist(ctx context.Context, userID, playlistID string, favorite bool) (*musicPublicPlaylist, error) {
	m := s.musicDB()
	playlist, err := m.musicFindPlaylistByID(ctx, playlistID)
	if err != nil {
		return nil, err
	}
	if playlist == nil {
		return nil, apperr.NotFound("歌单不存在")
	}
	if playlist.Visibility != "public" && playlist.UserID != userID {
		return nil, apperr.NotFound("歌单不存在")
	}
	if favorite {
		isFav, err := m.musicIsPlaylistFavorite(ctx, userID, playlistID)
		if err != nil {
			return nil, err
		}
		if !isFav {
			if err := s.musicAssertCanFavoritePlaylist(ctx, m, userID); err != nil {
				return nil, err
			}
		}
	}
	if err := m.musicSetPlaylistFavorite(ctx, userID, playlistID, favorite, timeutil.NowMs()); err != nil {
		return nil, err
	}
	s.musicPublishPlaylists(userID)
	detail, err := s.musicPlaylist(ctx, userID, playlistID)
	if err != nil {
		return nil, err
	}
	return &detail.Playlist, nil
}

func (s *serverState) musicCopyPlaylist(ctx context.Context, userID, playlistID string, name *string) (*musicPublicPlaylist, error) {
	m := s.musicDB()
	source, err := m.musicFindPlaylistByID(ctx, playlistID)
	if err != nil {
		return nil, err
	}
	if source == nil {
		return nil, apperr.NotFound("歌单不存在")
	}
	if source.Visibility != "public" && source.UserID != userID {
		return nil, apperr.NotFound("歌单不存在")
	}
	tracks, err := s.musicPlaylistTracksForViewer(ctx, m, source, userID)
	if err != nil {
		return nil, err
	}
	trimmed := ""
	if name != nil {
		trimmed = truncateString(noteTrimSpace(*name), 100)
	}
	if trimmed == "" {
		trimmed = source.Name + "（副本）"
	}
	if err := s.musicAssertCanCreatePlaylist(ctx, m, userID); err != nil {
		return nil, err
	}
	_, _, playlistTracksLimit, _, _, _, _, _ := s.musicConfig()
	if len(tracks) > playlistTracksLimit {
		return nil, apperr.BadRequest(fmt.Sprintf("单个歌单最多 %d 首歌曲", playlistTracksLimit))
	}
	trackIDs := make([]string, 0, len(tracks))
	for _, track := range tracks {
		trackIDs = append(trackIDs, track.ID)
	}
	var row *musicPlaylistRow
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txm := &musicDB{q: tx}
		maxSort, err := txm.musicMaxPlaylistSortOrder(ctx, userID)
		if err != nil {
			return err
		}
		row, err = txm.musicCreatePlaylist(ctx, id.New(), userID, trimmed, "private", maxSort+1024, timeutil.NowMs())
		if err != nil {
			return err
		}
		_, err = txm.musicAddPlaylistTracks(ctx, row.ID, trackIDs)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.musicPublishPlaylists(userID)
	out := s.musicPlaylistPublic(ctx, row, int64(len(tracks)), nil, nil)
	return &out, nil
}

// musicCopySharedPlaylist / musicSaveSharedTrack are used by the shares module when it
// is wired; kept here as music-service operations matching the old service API.
func (s *serverState) musicCopySharedPlaylist(ctx context.Context, userID, playlistID string, allowPrivate bool, name *string, targetPlaylistID *string) (*musicPublicPlaylist, error) {
	m := s.musicDB()
	source, err := m.musicFindPlaylistByID(ctx, playlistID)
	if err != nil {
		return nil, err
	}
	if source == nil {
		return nil, apperr.NotFound("分享的歌单不存在")
	}
	tracks, err := s.musicSharedPlaylistTracks(ctx, m, source, allowPrivate)
	if err != nil {
		return nil, err
	}
	var target *musicPlaylistRow
	if targetPlaylistID != nil {
		target, err = m.musicFindPlaylist(ctx, userID, *targetPlaylistID)
		if err != nil {
			return nil, err
		}
		if target == nil {
			return nil, apperr.NotFound("目标歌单不存在")
		}
	}
	trimmed := ""
	if name != nil {
		trimmed = truncateString(noteTrimSpace(*name), 100)
	}
	if trimmed == "" {
		trimmed = source.Name + "（分享）"
	}
	_, _, playlistTracksLimit, _, _, _, _, _ := s.musicConfig()
	if target == nil {
		if err := s.musicAssertCanCreatePlaylist(ctx, m, userID); err != nil {
			return nil, err
		}
		if len(tracks) > playlistTracksLimit {
			return nil, apperr.BadRequest(fmt.Sprintf("单个歌单最多 %d 首歌曲", playlistTracksLimit))
		}
	} else {
		if err := s.musicAssertCanAddPlaylistTracks(ctx, m, target.ID, len(tracks)); err != nil {
			return nil, err
		}
	}
	newCount := s.musicCountNewTracksForUser(ctx, m, userID, tracks)
	if err := s.musicAssertCanCreateTracks(ctx, m, userID, newCount); err != nil {
		return nil, err
	}
	targetIDs := make([]string, 0, len(tracks))
	seen := map[string]bool{}
	libraryChanged := false
	for _, track := range tracks {
		clonedID, cloned, err := s.musicCloneTrackToUser(ctx, m, userID, track)
		if err != nil {
			return nil, err
		}
		if cloned {
			libraryChanged = true
		}
		if !seen[clonedID] {
			seen[clonedID] = true
			targetIDs = append(targetIDs, clonedID)
		}
	}
	if target != nil {
		if err := s.musicAssertCanAddPlaylistTracks(ctx, m, target.ID, len(targetIDs)); err != nil {
			return nil, err
		}
		if _, err := m.musicAddPlaylistTracks(ctx, target.ID, targetIDs); err != nil {
			return nil, err
		}
		if libraryChanged {
			s.musicPublishLibrary(userID)
		}
		s.musicPublishPlaylists(userID)
		count, err := m.musicCountPlaylistTracks(ctx, target.ID)
		if err != nil {
			return nil, err
		}
		out := s.musicPlaylistPublic(ctx, target, count, nil, nil)
		return &out, nil
	}
	maxSort, err := m.musicMaxPlaylistSortOrder(ctx, userID)
	if err != nil {
		return nil, err
	}
	row, err := m.musicCreatePlaylist(ctx, id.New(), userID, trimmed, "private", maxSort+1024, timeutil.NowMs())
	if err != nil {
		return nil, err
	}
	if _, err := m.musicAddPlaylistTracks(ctx, row.ID, targetIDs); err != nil {
		return nil, err
	}
	if libraryChanged {
		s.musicPublishLibrary(userID)
	}
	s.musicPublishPlaylists(userID)
	out := s.musicPlaylistPublic(ctx, row, int64(len(targetIDs)), nil, nil)
	return &out, nil
}

func (s *serverState) musicSharedPlaylistTracks(ctx context.Context, m *musicDB, source *musicPlaylistRow, allowPrivate bool) ([]*musicTrackRow, error) {
	if allowPrivate {
		return m.musicListPlaylistTracks(ctx, source.ID, source.UserID)
	}
	return m.musicListPlaylistTracks(ctx, source.ID, "")
}

func (s *serverState) musicCountNewTracksForUser(ctx context.Context, m *musicDB, userID string, tracks []*musicTrackRow) int {
	seenPaths := map[string]bool{}
	additional := 0
	for _, track := range tracks {
		if track.UserID == userID {
			continue
		}
		if seenPaths[track.Path] {
			continue
		}
		seenPaths[track.Path] = true
		existing, err := m.musicFindByOwnerAndPath(ctx, userID, track.Path)
		if err == nil && existing != nil {
			continue
		}
		anyRow, err := m.musicFindAnyByOwnerAndPath(ctx, userID, track.Path)
		if err == nil && anyRow != nil {
			continue
		}
		additional++
	}
	return additional
}

func (s *serverState) musicSaveSharedTrack(ctx context.Context, userID, sourcePlaylistID, trackID string, allowPrivate bool, targetPlaylistID *string) (*musicPublicTrack, error) {
	m := s.musicDB()
	source, err := m.musicFindPlaylistByID(ctx, sourcePlaylistID)
	if err != nil {
		return nil, err
	}
	if source == nil {
		return nil, apperr.NotFound("分享的歌单不存在")
	}
	tracks, err := s.musicSharedPlaylistTracks(ctx, m, source, allowPrivate)
	if err != nil {
		return nil, err
	}
	var track *musicTrackRow
	for _, item := range tracks {
		if item.ID == trackID {
			track = item
			break
		}
	}
	if track == nil {
		return nil, apperr.NotFound("歌曲不存在")
	}
	var target *musicPlaylistRow
	if targetPlaylistID != nil {
		target, err = m.musicFindPlaylist(ctx, userID, *targetPlaylistID)
		if err != nil {
			return nil, err
		}
		if target == nil {
			return nil, apperr.NotFound("目标歌单不存在")
		}
		reusable, err := m.musicFindByOwnerAndPath(ctx, userID, track.Path)
		if err != nil {
			return nil, err
		}
		if reusable == nil {
			reusable, err = m.musicFindAnyByOwnerAndPath(ctx, userID, track.Path)
			if err != nil {
				return nil, err
			}
		}
		alreadyInTarget := false
		if reusable != nil {
			order, err := m.musicPlaylistItemOrder(ctx, target.ID)
			if err != nil {
				return nil, err
			}
			for _, item := range order {
				if item.TrackID == reusable.ID {
					alreadyInTarget = true
					break
				}
			}
		}
		if !alreadyInTarget {
			if err := s.musicAssertCanAddPlaylistTracks(ctx, m, target.ID, 1); err != nil {
				return nil, err
			}
		}
	}
	savedID, cloned, err := s.musicCloneTrackToUser(ctx, m, userID, track)
	if err != nil {
		return nil, err
	}
	if cloned {
		s.musicPublishLibrary(userID)
	}
	if target != nil {
		if _, err := m.musicAddPlaylistTrack(ctx, target.ID, savedID, nil); err != nil {
			return nil, err
		}
		s.musicPublishPlaylists(userID)
	}
	row, err := m.musicFindTrackForViewer(ctx, userID, savedID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("歌曲不存在")
	}
	out := musicToPublicTrack(row, true)
	return &out, nil
}
