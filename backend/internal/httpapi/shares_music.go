package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/sortkey"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

var shareAudioMimePattern = regexp.MustCompile(`(?i)^audio/[a-z0-9.+-]+$`)

type shareMusicPlaylistRow struct {
	ID         string
	UserID     string
	Name       string
	Visibility string
	SortOrder  int64
	CreatedAt  int64
	UpdatedAt  int64
	DeletedAt  *int64
}

type shareMusicTrackRow struct {
	ID            string
	UserID        string
	Title         string
	Artist        string
	Album         string
	Duration      float64
	Path          string
	Cover         string
	VideoPath     string
	VideoSize     int64
	Lyrics        string
	Visibility    string
	Size          int64
	CreatedAt     int64
	UpdatedAt     int64
	OwnerName     string
	OwnerUsername string
	Favorite      int
}

const shareMusicTrackColumns = `t.id, t.user_id, t.title, t.artist, t.album, t.duration,
	t.path, t.cover, t.video_path, t.video_size, t.lyrics, t.visibility, t.size,
	t.created_at, t.updated_at`

const shareMusicTrackSelect = `SELECT ` + shareMusicTrackColumns + `,
	COALESCE(NULLIF(u.display_name, ''), u.username) AS owner_name,
	u.username AS owner_username,
	EXISTS(SELECT 1 FROM music_favorite f WHERE f.track_id = t.id AND f.user_id = ?) AS favorite
	FROM music_track t
	JOIN user u ON u.id = t.user_id`

func shareMusicScanTrack(sc shareScanner) (*shareMusicTrackRow, error) {
	var row shareMusicTrackRow
	err := sc.Scan(
		&row.ID, &row.UserID, &row.Title, &row.Artist, &row.Album, &row.Duration,
		&row.Path, &row.Cover, &row.VideoPath, &row.VideoSize, &row.Lyrics, &row.Visibility,
		&row.Size, &row.CreatedAt, &row.UpdatedAt,
		&row.OwnerName, &row.OwnerUsername, &row.Favorite,
	)
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func shareMusicFindPlaylist(ctx context.Context, q shareQuerier, userID, idValue string) (*shareMusicPlaylistRow, error) {
	var row shareMusicPlaylistRow
	var deletedAt sql.NullInt64
	err := q.QueryRowContext(ctx,
		`SELECT id, user_id, name, visibility, sort_order, created_at, updated_at, deleted_at
		 FROM music_playlist WHERE user_id = ? AND id = ? AND deleted_at IS NULL`,
		userID, idValue).
		Scan(&row.ID, &row.UserID, &row.Name, &row.Visibility, &row.SortOrder, &row.CreatedAt, &row.UpdatedAt, &deletedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if deletedAt.Valid {
		v := deletedAt.Int64
		row.DeletedAt = &v
	}
	return &row, nil
}

func shareMusicFindPlaylistByID(ctx context.Context, q shareQuerier, idValue string) (*shareMusicPlaylistRow, error) {
	var row shareMusicPlaylistRow
	var deletedAt sql.NullInt64
	err := q.QueryRowContext(ctx,
		`SELECT id, user_id, name, visibility, sort_order, created_at, updated_at, deleted_at
		 FROM music_playlist WHERE id = ? AND deleted_at IS NULL`, idValue).
		Scan(&row.ID, &row.UserID, &row.Name, &row.Visibility, &row.SortOrder, &row.CreatedAt, &row.UpdatedAt, &deletedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if deletedAt.Valid {
		v := deletedAt.Int64
		row.DeletedAt = &v
	}
	return &row, nil
}

func shareMusicListPlaylistTracks(ctx context.Context, q shareQuerier, playlistID, viewerID string) ([]*shareMusicTrackRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+shareMusicTrackColumns+`,
		COALESCE(NULLIF(u.display_name, ''), u.username) AS owner_name,
		u.username AS owner_username,
		EXISTS(SELECT 1 FROM music_favorite f WHERE f.track_id = t.id AND f.user_id = ?) AS favorite
		FROM music_playlist_item item
		JOIN music_track t ON t.id = item.track_id
		JOIN user u ON u.id = t.user_id
		WHERE item.playlist_id = ?
		  AND t.deleted_at IS NULL
		  AND (t.visibility = 'public' OR t.user_id = ?)
		ORDER BY item.sort_order, t.created_at`, viewerID, playlistID, viewerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*shareMusicTrackRow, 0)
	for rows.Next() {
		row, scanErr := shareMusicScanTrack(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func shareMusicFindPlaylistTrack(ctx context.Context, q shareQuerier, playlistID, viewerID, trackID string) (*shareMusicTrackRow, error) {
	row, err := shareMusicScanTrack(q.QueryRowContext(ctx, `SELECT `+shareMusicTrackColumns+`,
		COALESCE(NULLIF(u.display_name, ''), u.username) AS owner_name,
		u.username AS owner_username,
		EXISTS(SELECT 1 FROM music_favorite f WHERE f.track_id = t.id AND f.user_id = ?) AS favorite
		FROM music_playlist_item item
		JOIN music_track t ON t.id = item.track_id
		JOIN user u ON u.id = t.user_id
		WHERE item.playlist_id = ? AND item.track_id = ?
		  AND t.deleted_at IS NULL
		  AND (t.visibility = 'public' OR t.user_id = ?)
		LIMIT 1`, viewerID, playlistID, trackID, viewerID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return row, err
}

func shareMusicFindTrackForViewer(ctx context.Context, q shareQuerier, viewerID, trackID string) (*shareMusicTrackRow, error) {
	row, err := shareMusicScanTrack(q.QueryRowContext(ctx,
		shareMusicTrackSelect+` WHERE t.id = ? AND t.deleted_at IS NULL`, viewerID, trackID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return row, err
}

func shareMusicFindTrackByOwnerPath(ctx context.Context, q shareQuerier, userID, pathValue string, includeDeleted bool) (*shareMusicTrackRow, error) {
	query := `SELECT ` + shareMusicTrackColumns + `, '', '', 0
		FROM music_track t WHERE t.user_id = ? AND t.path = ? AND t.deleted_at IS NULL
		ORDER BY t.created_at LIMIT 1`
	if includeDeleted {
		query = `SELECT ` + shareMusicTrackColumns + `, '', '', 0
			FROM music_track t WHERE t.user_id = ? AND t.path = ?
			ORDER BY t.created_at DESC, t.id DESC LIMIT 1`
	}
	row, err := shareMusicScanTrack(q.QueryRowContext(ctx, query, userID, pathValue))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return row, err
}

func shareMusicCountTracksByOwner(ctx context.Context, q shareQuerier, userID string) (int64, error) {
	var total int64
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM music_track WHERE user_id = ?`, userID).Scan(&total)
	return total, err
}

func shareMusicCountPlaylists(ctx context.Context, q shareQuerier, userID string) (int64, error) {
	var total int64
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM music_playlist WHERE user_id = ?`, userID).Scan(&total)
	return total, err
}

func shareMusicCountPlaylistTracks(ctx context.Context, q shareQuerier, playlistID string) (int64, error) {
	var total int64
	err := q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM music_playlist_item i
		 JOIN music_track t ON t.id = i.track_id
		 WHERE i.playlist_id = ? AND t.deleted_at IS NULL`, playlistID).Scan(&total)
	return total, err
}

func shareMusicPlaylistHasTrack(ctx context.Context, q shareQuerier, playlistID, trackID string) (bool, error) {
	var count int64
	err := q.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM music_playlist_item WHERE playlist_id = ? AND track_id = ?",
		playlistID, trackID).Scan(&count)
	return count > 0, err
}

// shareMusicCountNewTargetTracks 估算把分享歌单加入已有目标歌单时真正会新增的歌曲数，
// 已存在（包括已保存过/回收站中的同一路径）的歌曲不重复占用歌单容量。
func (s *serverState) shareMusicCountNewTargetTracks(ctx context.Context, q shareQuerier, userID, targetID string, tracks []*shareMusicTrackRow) (int, error) {
	seen := make(map[string]bool)
	additional := 0
	for _, track := range tracks {
		key := track.Path
		if key == "" {
			key = track.ID
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		reusableID := ""
		if track.UserID == userID {
			reusableID = track.ID
		} else {
			existing, err := shareMusicFindTrackByOwnerPath(ctx, q, userID, track.Path, false)
			if err != nil {
				return 0, err
			}
			if existing != nil {
				reusableID = existing.ID
			} else {
				trashed, err := shareMusicFindTrackByOwnerPath(ctx, q, userID, track.Path, true)
				if err != nil {
					return 0, err
				}
				if trashed != nil {
					reusableID = trashed.ID
				}
			}
		}
		if reusableID != "" {
			already, err := shareMusicPlaylistHasTrack(ctx, q, targetID, reusableID)
			if err != nil {
				return 0, err
			}
			if already {
				continue
			}
		}
		additional++
	}
	return additional, nil
}

func shareMusicMaxPlaylistSortOrder(ctx context.Context, q shareQuerier, userID string) (int64, error) {
	var value int64
	err := q.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(sort_order), 0) FROM music_playlist WHERE user_id = ? AND deleted_at IS NULL`,
		userID).Scan(&value)
	return value, err
}

func shareMusicMinPlaylistItemSortOrder(ctx context.Context, q shareQuerier, playlistID string) (*int64, error) {
	var value sql.NullInt64
	err := q.QueryRowContext(ctx,
		`SELECT MIN(sort_order) FROM music_playlist_item WHERE playlist_id = ?`, playlistID).Scan(&value)
	if err != nil {
		return nil, err
	}
	if !value.Valid {
		return nil, nil
	}
	v := value.Int64
	return &v, nil
}

func shareMusicAddPlaylistTrack(ctx context.Context, q shareQuerier, playlistID, trackID string) (bool, error) {
	res, err := q.ExecContext(ctx,
		`INSERT OR IGNORE INTO music_playlist_item (playlist_id, track_id, sort_order)
		 VALUES (?, ?, (SELECT COALESCE(MIN(sort_order), 1024) - 1024 FROM music_playlist_item WHERE playlist_id = ?))`,
		playlistID, trackID, playlistID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func shareMusicAddPlaylistTracks(ctx context.Context, q shareQuerier, playlistID string, trackIDs []string) (int64, error) {
	if len(trackIDs) == 0 {
		return 0, nil
	}
	minValue, err := shareMusicMinPlaylistItemSortOrder(ctx, q, playlistID)
	if err != nil {
		return 0, err
	}
	base := int64(1024)
	if minValue != nil {
		base = *minValue
	}
	var added int64
	for i, trackID := range trackIDs {
		sortOrder := base - int64(len(trackIDs)-i)*1024
		res, err := q.ExecContext(ctx,
			`INSERT OR IGNORE INTO music_playlist_item (playlist_id, track_id, sort_order) VALUES (?, ?, ?)`,
			playlistID, trackID, sortOrder)
		if err != nil {
			return added, err
		}
		n, _ := res.RowsAffected()
		added += n
	}
	return added, nil
}

func (s *serverState) shareMusicPublishLibrary(userID string) {
	s.pushToUser(userID, "music", map[string]any{"type": "library"})
}

func (s *serverState) shareMusicPublishPlaylists(userID string) {
	s.pushToUser(userID, "music", map[string]any{"type": "playlists", "userId": userID})
}

func (s *serverState) shareMusicAssertCanCreateTracks(ctx context.Context, q shareQuerier, userID string, additional int) error {
	if additional <= 0 {
		return nil
	}
	limit := s.config.Get().Limits.Music.Tracks
	count, err := shareMusicCountTracksByOwner(ctx, q, userID)
	if err != nil {
		return err
	}
	if count+int64(additional) > int64(limit) {
		return apperr.BadRequest(fmt.Sprintf("音乐数量已达上限（%d 首），请先删除旧歌曲", limit))
	}
	return nil
}

func (s *serverState) shareMusicAssertCanCreatePlaylist(ctx context.Context, q shareQuerier, userID string) error {
	limit := s.config.Get().Limits.Music.Playlists
	count, err := shareMusicCountPlaylists(ctx, q, userID)
	if err != nil {
		return err
	}
	if count >= int64(limit) {
		return apperr.BadRequest(fmt.Sprintf("歌单数量已达上限（%d 个）", limit))
	}
	return nil
}

func (s *serverState) shareMusicAssertCanAddPlaylistTracks(ctx context.Context, q shareQuerier, playlistID string, count int) error {
	if count <= 0 {
		return nil
	}
	limit := s.config.Get().Limits.Music.PlaylistTracks
	current, err := shareMusicCountPlaylistTracks(ctx, q, playlistID)
	if err != nil {
		return err
	}
	if current+int64(count) > int64(limit) {
		return apperr.BadRequest(fmt.Sprintf("单个歌单最多 %d 首歌曲", limit))
	}
	return nil
}

func (s *serverState) shareMusicCloneTrackToUser(ctx context.Context, userID string, track *shareMusicTrackRow) (string, bool, error) {
	if track.UserID == userID {
		return track.ID, false, nil
	}
	q := s.db.SQL
	existing, err := shareMusicFindTrackByOwnerPath(ctx, q, userID, track.Path, false)
	if err != nil {
		return "", false, err
	}
	if existing != nil {
		return existing.ID, false, nil
	}
	trashed, err := shareMusicFindTrackByOwnerPath(ctx, q, userID, track.Path, true)
	if err != nil {
		return "", false, err
	}
	now := timeutil.NowMs()
	if trashed != nil {
		if _, err := q.ExecContext(ctx,
			`UPDATE music_track SET deleted_at = NULL, updated_at = ? WHERE id = ? AND deleted_at IS NOT NULL`,
			now, trashed.ID); err != nil {
			return "", false, err
		}
		if _, err := q.ExecContext(ctx,
			`UPDATE music_track
			 SET title = ?, artist = ?, album = ?, lyrics = ?, visibility = 'private',
			     title_sort = ?, artist_sort = ?, album_sort = ?, updated_at = ?
			 WHERE id = ?`,
			track.Title, track.Artist, track.Album, track.Lyrics,
			sortkey.Pinyin(track.Title), sortkey.Pinyin(track.Artist), sortkey.Pinyin(track.Album),
			now, trashed.ID); err != nil {
			return "", false, err
		}
		return trashed.ID, true, nil
	}
	if err := s.shareMusicAssertCanCreateTracks(ctx, q, userID, 1); err != nil {
		return "", false, err
	}
	newID := id.New()
	if s.lib != nil {
		if err := s.lib.SetRef(ctx, "music", newID, userID, track.Path); err != nil {
			return "", false, err
		}
		if track.Cover != "" {
			if err := s.lib.SetRef(ctx, "music_cover", newID, userID, track.Cover); err != nil {
				return "", false, err
			}
		}
		if track.VideoPath != "" {
			if err := s.lib.SetRef(ctx, "music_video", newID, userID, track.VideoPath); err != nil {
				return "", false, err
			}
		}
	}
	if _, err := q.ExecContext(ctx,
		`INSERT INTO music_track
		   (id, user_id, title, artist, album, duration, path, cover, video_path, video_size,
		    lyrics, visibility, size, title_sort, artist_sort, album_sort, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'private', ?, ?, ?, ?, ?, ?)`,
		newID, userID, track.Title, track.Artist, track.Album, track.Duration,
		track.Path, track.Cover, track.VideoPath, track.VideoSize, track.Lyrics, track.Size,
		sortkey.Pinyin(track.Title), sortkey.Pinyin(track.Artist), sortkey.Pinyin(track.Album),
		now, now); err != nil {
		return "", false, err
	}
	return newID, true, nil
}

func (s *serverState) shareMusicCountNewTracks(ctx context.Context, userID string, tracks []*shareMusicTrackRow) (int, error) {
	q := s.db.SQL
	seenPaths := make(map[string]struct{})
	additional := 0
	for _, track := range tracks {
		if track.UserID == userID {
			continue
		}
		if _, ok := seenPaths[track.Path]; ok {
			continue
		}
		seenPaths[track.Path] = struct{}{}
		existing, err := shareMusicFindTrackByOwnerPath(ctx, q, userID, track.Path, false)
		if err != nil {
			return 0, err
		}
		if existing != nil {
			continue
		}
		anyRow, err := shareMusicFindTrackByOwnerPath(ctx, q, userID, track.Path, true)
		if err != nil {
			return 0, err
		}
		if anyRow != nil {
			continue
		}
		additional++
	}
	return additional, nil
}

func shareMusicTrackPublicMap(row *shareMusicTrackRow, includeLyrics bool) map[string]any {
	videoURL := ""
	if row.VideoPath != "" {
		version := row.VideoPath
		if len(version) > 12 {
			version = version[:12]
		}
		videoURL = fmt.Sprintf("/api/music/video/%s?v=%s", row.ID, version)
	}
	coverURL := ""
	if row.Cover != "" {
		coverURL = fmt.Sprintf("/api/music/cover/%s?v=%d", row.ID, row.UpdatedAt)
	}
	out := map[string]any{
		"id":            row.ID,
		"title":         row.Title,
		"artist":        row.Artist,
		"album":         row.Album,
		"duration":      row.Duration,
		"favorite":      row.Favorite == 1,
		"visibility":    row.Visibility,
		"ownerId":       row.UserID,
		"ownerName":     row.OwnerName,
		"ownerUsername": row.OwnerUsername,
		"size":          row.Size,
		"createdAt":     row.CreatedAt,
		"hasLyrics":     len(row.Lyrics) > 0,
		"hasVideo":      row.VideoPath != "",
		"videoSize":     row.VideoSize,
		"streamUrl":     "/api/music/stream/" + row.ID,
		"videoUrl":      videoURL,
		"coverUrl":      coverURL,
	}
	if includeLyrics {
		out["lyrics"] = row.Lyrics
	}
	return out
}

func shareMusicPlaylistPublicMap(ctx context.Context, q shareQuerier, viewerID string, row *shareMusicPlaylistRow, trackCount int64) map[string]any {
	ownerName := ""
	ownerUsername := ""
	if userRow, err := (&dbUserLookup{q: q}).find(ctx, row.UserID); err == nil && userRow != nil {
		ownerName = userRow.DisplayName
		if ownerName == "" {
			ownerName = userRow.Username
		}
		ownerUsername = userRow.Username
	}
	coverURL := ""
	firstTrackID := ""
	var firstCover string
	if err := q.QueryRowContext(ctx,
		`SELECT t.id, t.cover FROM music_playlist_item i
		 JOIN music_track t ON t.id = i.track_id
		 WHERE i.playlist_id = ? AND t.deleted_at IS NULL
		   AND (t.visibility = 'public' OR t.user_id = ?)
		 ORDER BY i.sort_order, t.created_at, t.id LIMIT 1`, row.ID, viewerID).
		Scan(&firstTrackID, &firstCover); err == nil && firstCover != "" && firstTrackID != "" {
		coverURL = fmt.Sprintf("/api/music/cover/%s?v=%s", firstTrackID, firstCover)
	}
	var favorite int
	if viewerID != "" {
		_ = q.QueryRowContext(ctx,
			`SELECT EXISTS(SELECT 1 FROM music_playlist_favorite WHERE playlist_id = ? AND user_id = ?)`,
			row.ID, viewerID).Scan(&favorite)
	}
	var favoriteCount int
	_ = q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM music_playlist_favorite WHERE playlist_id = ?`, row.ID).Scan(&favoriteCount)
	return map[string]any{
		"id":            row.ID,
		"name":          row.Name,
		"visibility":    row.Visibility,
		"ownerId":       row.UserID,
		"ownerName":     ownerName,
		"ownerUsername": ownerUsername,
		"trackCount":    trackCount,
		"favorite":      favorite == 1,
		"favoriteCount": favoriteCount,
		"coverUrl":      coverURL,
		"createdAt":     row.CreatedAt,
		"updatedAt":     row.UpdatedAt,
	}
}

// dbUserLookup 避免依赖用户模块中可能变化的仓储实现，只查询分享响应所需的两个字段。
type dbUserLookup struct{ q shareQuerier }

type shareUserBrief struct {
	Username    string
	DisplayName string
}

func (l *dbUserLookup) find(ctx context.Context, userID string) (*shareUserBrief, error) {
	var row shareUserBrief
	err := l.q.QueryRowContext(ctx,
		`SELECT username, display_name FROM user WHERE id = ?`, userID).
		Scan(&row.Username, &row.DisplayName)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (s *serverState) shareMusicPublicPlaylistPayload(ctx context.Context, row *shareRow, viewerID string) (map[string]any, error) {
	q := s.db.SQL
	playlist, err := shareMusicFindPlaylist(ctx, q, row.UserID, row.TargetID)
	if err != nil {
		return nil, err
	}
	if playlist == nil {
		return nil, apperr.NotFound("分享的歌单不存在")
	}
	trackViewerID := ""
	if row.AllowPrivateTracks == 1 {
		trackViewerID = row.UserID
	}
	tracks, err := shareMusicListPlaylistTracks(ctx, q, playlist.ID, trackViewerID)
	if err != nil {
		return nil, err
	}
	trackViews := make([]map[string]any, 0, len(tracks))
	for _, track := range tracks {
		coverURL := ""
		if track.Cover != "" {
			coverURL = fmt.Sprintf("/api/public/shares/%s/cover/%s", row.Token, track.ID)
		}
		videoURL := ""
		if track.VideoPath != "" {
			version := track.VideoPath
			if len(version) > 12 {
				version = version[:12]
			}
			videoURL = fmt.Sprintf("/api/public/shares/%s/video/%s?v=%s", row.Token, track.ID, version)
		}
		trackViews = append(trackViews, map[string]any{
			"id":        track.ID,
			"title":     track.Title,
			"artist":    track.Artist,
			"album":     track.Album,
			"duration":  track.Duration,
			"hasLyrics": len(track.Lyrics) > 0,
			"hasVideo":  track.VideoPath != "",
			"videoSize": track.VideoSize,
			"coverUrl":  coverURL,
			"streamUrl": fmt.Sprintf("/api/public/shares/%s/stream/%s", row.Token, track.ID),
			"videoUrl":  videoURL,
		})
	}
	var favorite int
	if viewerID != "" {
		_ = q.QueryRowContext(ctx,
			"SELECT EXISTS(SELECT 1 FROM music_playlist_favorite WHERE playlist_id = ? AND user_id = ?)",
			playlist.ID, viewerID).Scan(&favorite)
	}
	var favoriteCount int64
	_ = q.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM music_playlist_favorite WHERE playlist_id = ?", playlist.ID).Scan(&favoriteCount)
	return map[string]any{
		"playlist": map[string]any{
			"id":            playlist.ID,
			"name":          playlist.Name,
			"visibility":    playlist.Visibility,
			"trackCount":    len(tracks),
			"favorite":      favorite == 1,
			"favoriteCount": favoriteCount,
		},
		"tracks": trackViews,
	}, nil
}

func (s *serverState) shareMusicPublicTrack(ctx context.Context, row *shareRow, trackID string, unlocked bool) (*shareMusicTrackRow, error) {
	if row.PasswordHash != "" && !unlocked {
		return nil, sharePasswordError()
	}
	if row.Kind != shareKindPlaylist {
		return nil, apperr.NotFound("分享不是歌单")
	}
	viewerID := ""
	if row.AllowPrivateTracks == 1 {
		viewerID = row.UserID
	}
	track, err := shareMusicFindPlaylistTrack(ctx, s.db.SQL, row.TargetID, viewerID, trackID)
	if err != nil {
		return nil, err
	}
	if track == nil {
		return nil, apperr.NotFound("歌曲不存在")
	}
	return track, nil
}

func (s *serverState) shareMusicPublicAudio(ctx context.Context, row *shareRow, trackID string, unlocked bool) (string, string, error) {
	track, err := s.shareMusicPublicTrack(ctx, row, trackID, unlocked)
	if err != nil {
		return "", "", err
	}
	if !library.IsBlobHash(track.Path) {
		return "", "", apperr.NotFound("音频不存在")
	}
	mime := strings.ToLower(s.lib.BlobMime(ctx, track.Path))
	if !shareAudioMimePattern.MatchString(mime) {
		mime = "application/octet-stream"
	}
	return s.paths.BlobPath(track.Path), mime, nil
}

func (s *serverState) shareMusicPublicVideo(ctx context.Context, row *shareRow, trackID string, unlocked bool) (string, string, error) {
	track, err := s.shareMusicPublicTrack(ctx, row, trackID, unlocked)
	if err != nil {
		return "", "", err
	}
	if track.VideoPath == "" || !library.IsBlobHash(track.VideoPath) {
		return "", "", apperr.NotFound("MV 不存在")
	}
	mime := strings.ToLower(s.lib.BlobMime(ctx, track.VideoPath))
	if mime != "video/webm" {
		mime = "video/mp4"
	}
	return s.paths.BlobPath(track.VideoPath), mime, nil
}

func (s *serverState) shareMusicPublicCover(ctx context.Context, row *shareRow, trackID string, unlocked bool) (string, string, error) {
	track, err := s.shareMusicPublicTrack(ctx, row, trackID, unlocked)
	if err != nil {
		return "", "", err
	}
	if track.Cover == "" || !library.IsBlobHash(track.Cover) {
		return "", "", apperr.NotFound("封面不存在")
	}
	return s.paths.BlobPath(track.Cover), s.lib.BlobMime(ctx, track.Cover), nil
}

/* ------------------------- 保存分享歌单 / 单曲 ------------------------- */

func (s *serverState) shareMusicSaveTrack(ctx context.Context, userID, sourcePlaylistID, trackID string, allowPrivate bool, targetPlaylistID *string) (map[string]any, error) {
	q := s.db.SQL
	source, err := shareMusicFindPlaylistByID(ctx, q, sourcePlaylistID)
	if err != nil {
		return nil, err
	}
	if source == nil {
		return nil, apperr.NotFound("分享的歌单不存在")
	}
	viewerID := ""
	if allowPrivate {
		viewerID = source.UserID
	}
	tracks, err := shareMusicListPlaylistTracks(ctx, q, source.ID, viewerID)
	if err != nil {
		return nil, err
	}
	var track *shareMusicTrackRow
	for _, item := range tracks {
		if item.ID == trackID {
			track = item
			break
		}
	}
	if track == nil {
		return nil, apperr.NotFound("歌曲不存在")
	}
	var target *shareMusicPlaylistRow
	if targetPlaylistID != nil && *targetPlaylistID != "" {
		found, err := shareMusicFindPlaylist(ctx, q, userID, *targetPlaylistID)
		if err != nil {
			return nil, err
		}
		if found == nil {
			return nil, apperr.NotFound("目标歌单不存在")
		}
		target = found
		reusable, err := shareMusicFindTrackByOwnerPath(ctx, q, userID, track.Path, false)
		if err != nil {
			return nil, err
		}
		if reusable == nil {
			reusable, err = shareMusicFindTrackByOwnerPath(ctx, q, userID, track.Path, true)
			if err != nil {
				return nil, err
			}
		}
		already := false
		if reusable != nil {
			already, err = shareMusicPlaylistHasTrack(ctx, q, target.ID, reusable.ID)
			if err != nil {
				return nil, err
			}
		}
		if !already {
			if err := s.shareMusicAssertCanAddPlaylistTracks(ctx, q, target.ID, 1); err != nil {
				return nil, err
			}
		}
	}
	savedID, cloned, err := s.shareMusicCloneTrackToUser(ctx, userID, track)
	if err != nil {
		return nil, err
	}
	if cloned {
		s.shareMusicPublishLibrary(userID)
	}
	if target != nil {
		if _, err := shareMusicAddPlaylistTrack(ctx, q, target.ID, savedID); err != nil {
			return nil, err
		}
		s.shareMusicPublishPlaylists(userID)
	}
	row, err := shareMusicFindTrackForViewer(ctx, q, userID, savedID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("歌曲不存在")
	}
	return shareMusicTrackPublicMap(row, true), nil
}

func (s *serverState) shareMusicCopyPlaylist(ctx context.Context, userID, sourcePlaylistID string, allowPrivate bool, name *string, targetPlaylistID *string) (map[string]any, error) {
	q := s.db.SQL
	source, err := shareMusicFindPlaylistByID(ctx, q, sourcePlaylistID)
	if err != nil {
		return nil, err
	}
	if source == nil {
		return nil, apperr.NotFound("分享的歌单不存在")
	}
	viewerID := ""
	if allowPrivate {
		viewerID = source.UserID
	}
	tracks, err := shareMusicListPlaylistTracks(ctx, q, source.ID, viewerID)
	if err != nil {
		return nil, err
	}
	var target *shareMusicPlaylistRow
	if targetPlaylistID != nil && *targetPlaylistID != "" {
		found, err := shareMusicFindPlaylist(ctx, q, userID, *targetPlaylistID)
		if err != nil {
			return nil, err
		}
		if found == nil {
			return nil, apperr.NotFound("目标歌单不存在")
		}
		target = found
	}
	trimmed := ""
	if name != nil {
		trimmed = truncateString(strings.TrimSpace(*name), 100)
	}
	if trimmed == "" {
		trimmed = source.Name + "（分享）"
	}
	playlistTracksLimit := s.config.Get().Limits.Music.PlaylistTracks
	if target == nil {
		if err := s.shareMusicAssertCanCreatePlaylist(ctx, q, userID); err != nil {
			return nil, err
		}
		if len(tracks) > playlistTracksLimit {
			return nil, apperr.BadRequest(fmt.Sprintf("单个歌单最多 %d 首歌曲", playlistTracksLimit))
		}
	} else {
		newTargetCount, err := s.shareMusicCountNewTargetTracks(ctx, q, userID, target.ID, tracks)
		if err != nil {
			return nil, err
		}
		if err := s.shareMusicAssertCanAddPlaylistTracks(ctx, q, target.ID, newTargetCount); err != nil {
			return nil, err
		}
	}
	newCount, err := s.shareMusicCountNewTracks(ctx, userID, tracks)
	if err != nil {
		return nil, err
	}
	if err := s.shareMusicAssertCanCreateTracks(ctx, q, userID, newCount); err != nil {
		return nil, err
	}
	targetIDs := make([]string, 0, len(tracks))
	seen := make(map[string]struct{})
	libraryChanged := false
	for _, track := range tracks {
		clonedID, cloned, err := s.shareMusicCloneTrackToUser(ctx, userID, track)
		if err != nil {
			return nil, err
		}
		if cloned {
			libraryChanged = true
		}
		if _, ok := seen[clonedID]; ok {
			continue
		}
		seen[clonedID] = struct{}{}
		targetIDs = append(targetIDs, clonedID)
	}
	if target != nil {
		if _, err := shareMusicAddPlaylistTracks(ctx, q, target.ID, targetIDs); err != nil {
			return nil, err
		}
		if libraryChanged {
			s.shareMusicPublishLibrary(userID)
		}
		s.shareMusicPublishPlaylists(userID)
		count, err := shareMusicCountPlaylistTracks(ctx, q, target.ID)
		if err != nil {
			return nil, err
		}
		return shareMusicPlaylistPublicMap(ctx, q, userID, target, count), nil
	}
	now := timeutil.NowMs()
	maxOrder, err := shareMusicMaxPlaylistSortOrder(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	newPlaylist := &shareMusicPlaylistRow{
		ID: id.New(), UserID: userID, Name: trimmed, Visibility: "private",
		SortOrder: maxOrder + 1024, CreatedAt: now, UpdatedAt: now,
	}
	if _, err := q.ExecContext(ctx,
		`INSERT INTO music_playlist (id, user_id, name, visibility, sort_order, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		newPlaylist.ID, newPlaylist.UserID, newPlaylist.Name, newPlaylist.Visibility,
		newPlaylist.SortOrder, newPlaylist.CreatedAt, newPlaylist.UpdatedAt); err != nil {
		return nil, err
	}
	if _, err := shareMusicAddPlaylistTracks(ctx, q, newPlaylist.ID, targetIDs); err != nil {
		return nil, err
	}
	if libraryChanged {
		s.shareMusicPublishLibrary(userID)
	}
	s.shareMusicPublishPlaylists(userID)
	return shareMusicPlaylistPublicMap(ctx, q, userID, newPlaylist, int64(len(targetIDs))), nil
}
