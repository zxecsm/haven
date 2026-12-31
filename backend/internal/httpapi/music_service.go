package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/batch"
	"github.com/zxecsm/haven/backend/internal/utils/cursor"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/imageutil"
	"github.com/zxecsm/haven/backend/internal/utils/sortkey"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

const musicPlaybackStaleMs int64 = 120_000

type musicPublicTrack struct {
	ID            string  `json:"id"`
	Title         string  `json:"title"`
	Artist        string  `json:"artist"`
	Album         string  `json:"album"`
	Duration      float64 `json:"duration"`
	Favorite      bool    `json:"favorite"`
	Visibility    string  `json:"visibility"`
	OwnerID       string  `json:"ownerId"`
	OwnerName     string  `json:"ownerName"`
	OwnerUsername string  `json:"ownerUsername"`
	Size          int64   `json:"size"`
	CreatedAt     int64   `json:"createdAt"`
	HasLyrics     bool    `json:"hasLyrics"`
	HasVideo      bool    `json:"hasVideo"`
	VideoSize     int64   `json:"videoSize"`
	StreamURL     string  `json:"streamUrl"`
	VideoURL      string  `json:"videoUrl"`
	CoverURL      string  `json:"coverUrl"`
	Lyrics        *string `json:"lyrics,omitempty"`
	Duplicate     *bool   `json:"duplicate,omitempty"`
	Restored      *bool   `json:"restored,omitempty"`
}

type musicPublicPlaylist struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Visibility    string `json:"visibility"`
	OwnerID       string `json:"ownerId"`
	OwnerName     string `json:"ownerName"`
	OwnerUsername string `json:"ownerUsername"`
	TrackCount    int64  `json:"trackCount"`
	Favorite      bool   `json:"favorite"`
	FavoriteCount int64  `json:"favoriteCount"`
	CoverURL      string `json:"coverUrl"`
	CreatedAt     int64  `json:"createdAt"`
	UpdatedAt     int64  `json:"updatedAt"`
}

type musicTrackPage struct {
	Items      []musicPublicTrack `json:"items"`
	Total      int64              `json:"total"`
	Page       int                `json:"page"`
	PageSize   int                `json:"pageSize"`
	NextCursor *string            `json:"nextCursor"`
}

type musicPlaylistPage struct {
	Items      []musicPublicPlaylist `json:"items"`
	Total      int64                 `json:"total"`
	Page       int                   `json:"page"`
	PageSize   int                   `json:"pageSize"`
	NextCursor *string               `json:"nextCursor"`
}

type musicPlaybackState struct {
	Track      *musicPublicTrack  `json:"track"`
	Queue      []musicPublicTrack `json:"queue"`
	Position   float64            `json:"position"`
	Playing    bool               `json:"playing"`
	Repeat     string             `json:"repeat"`
	Shuffle    bool               `json:"shuffle"`
	DeviceID   string             `json:"deviceId"`
	DeviceName string             `json:"deviceName"`
	UpdatedAt  int64              `json:"updatedAt"`
	ServerNow  int64              `json:"serverNow"`
}

type musicDevice struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Volume float64 `json:"volume"`
	Rate   float64 `json:"rate"`
}

type musicTrackChanges struct {
	Title      *string
	Artist     *string
	Album      *string
	Lyrics     *string
	Cover      *string
	Visibility *string
}

type musicCountsResponse struct {
	Mine              int64 `json:"mine"`
	All               int64 `json:"all"`
	Favorites         int64 `json:"favorites"`
	Videos            int64 `json:"videos"`
	FavoritePlaylists int64 `json:"favoritePlaylists"`
	TrashTracks       int64 `json:"trashTracks"`
	TrashPlaylists    int64 `json:"trashPlaylists"`
}

type musicUploadResult struct {
	Track *musicPublicTrack
}

func musicBoolPtr(v bool) *bool       { return &v }
func musicStringPtr(v string) *string { return &v }

func musicToPublicTrack(row *musicTrackRow, includeLyrics bool) musicPublicTrack {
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
	out := musicPublicTrack{
		ID:            row.ID,
		Title:         row.Title,
		Artist:        row.Artist,
		Album:         row.Album,
		Duration:      row.Duration,
		Favorite:      row.Favorite == 1,
		Visibility:    row.Visibility,
		OwnerID:       row.UserID,
		OwnerName:     row.OwnerName,
		OwnerUsername: row.OwnerUsername,
		Size:          row.Size,
		CreatedAt:     row.CreatedAt,
		HasLyrics:     len(row.Lyrics) > 0,
		HasVideo:      row.VideoPath != "",
		VideoSize:     row.VideoSize,
		StreamURL:     "/api/music/stream/" + row.ID,
		VideoURL:      videoURL,
		CoverURL:      coverURL,
	}
	if includeLyrics {
		lyrics := row.Lyrics
		out.Lyrics = &lyrics
	}
	return out
}

func musicIsoNow() int64 { return timeutil.NowMs() }

func (s *serverState) musicCanViewTrack(_ context.Context, _ *musicDB, row *musicTrackRow, userID string) bool {
	if row == nil {
		return false
	}
	return row.UserID == userID || row.Visibility == "public"
}

func (s *serverState) musicRequireTrack(ctx context.Context, m *musicDB, trackID string) (*musicTrackRow, error) {
	row, err := m.musicFindTrack(ctx, trackID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("音乐不存在")
	}
	return row, nil
}

func (s *serverState) musicRequireTrackAccess(ctx context.Context, m *musicDB, userID, trackID string) (*musicTrackRow, error) {
	row, err := m.musicFindTrackForViewer(ctx, userID, trackID)
	if err != nil {
		return nil, err
	}
	if row == nil || !s.musicCanViewTrack(ctx, m, row, userID) {
		return nil, apperr.NotFound("音乐不存在")
	}
	return row, nil
}

func (s *serverState) musicRequireTrackCoverAccess(ctx context.Context, m *musicDB, userID, trackID string) (*musicTrackRow, error) {
	row, err := m.musicFindTrackForViewer(ctx, userID, trackID)
	if err != nil {
		return nil, err
	}
	if row != nil && s.musicCanViewTrack(ctx, m, row, userID) {
		return row, nil
	}
	anyRow, err := m.musicFindAnyTrack(ctx, trackID)
	if err != nil {
		return nil, err
	}
	if anyRow == nil || !anyRow.DeletedAt.Valid || anyRow.UserID != userID {
		return nil, apperr.NotFound("音乐不存在")
	}
	return anyRow, nil
}

func (s *serverState) musicResolveTracksForViewer(ctx context.Context, m *musicDB, userID string, ids []string) ([]*musicTrackRow, error) {
	if len(ids) == 0 {
		return []*musicTrackRow{}, nil
	}
	rows, err := m.musicFindTracksForViewer(ctx, userID, ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*musicTrackRow, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}
	out := make([]*musicTrackRow, 0, len(ids))
	for _, trackID := range ids {
		row := byID[trackID]
		if row == nil {
			continue
		}
		if s.musicCanViewTrack(ctx, m, row, userID) {
			out = append(out, row)
		}
	}
	return out, nil
}

func musicTrackCursorValues(row *musicTrackRow) []cursor.Value {
	return []cursor.Value{row.CreatedAt, row.TitleSort, row.ArtistSort, row.AlbumSort, row.ID}
}

func musicTrackCursorScope(scope, sortName, q string, videosOnly bool) string {
	scopeKey := "music:tracks:" + scope + ":" + sortName + ":" + strings.TrimSpace(q)
	if videosOnly {
		scopeKey += ":video"
	}
	return scopeKey
}

func musicReadTrackCursor(raw, scope string) (*musicPlaybackCursor, error) {
	values, err := cursor.Decode(raw, scope)
	if err != nil {
		return nil, err
	}
	if len(values) != 5 {
		return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
	}
	createdAt, ok0 := values[0].(float64)
	titleSort, ok1 := values[1].(string)
	artistSort, ok2 := values[2].(string)
	albumSort, ok3 := values[3].(string)
	idValue, ok4 := values[4].(string)
	if !ok0 || !ok1 || !ok2 || !ok3 || !ok4 {
		return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
	}
	return &musicPlaybackCursor{
		CreatedAt:  int64(createdAt),
		TitleSort:  titleSort,
		ArtistSort: artistSort,
		AlbumSort:  albumSort,
		ID:         idValue,
	}, nil
}

func musicEncodeCursor(scope string, values []cursor.Value) (string, error) {
	return cursor.Encode(scope, values)
}

func (s *serverState) musicList(ctx context.Context, userID, q, scope string, page, pageSize int, sortName, rawCursor string, videosOnly bool) (*musicTrackPage, error) {
	m := s.musicDB()
	scopeKey := musicTrackCursorScope(scope, sortName, q, videosOnly)
	options := musicTrackQuery{
		VideosOnly: videosOnly,
		Q:          q,
		Sort:       sortName,
	}
	switch scope {
	case "mine":
		options.OwnerID = userID
		options.IncludeAll = true
	case "favorites":
		options.FavoritesOnly = true
	}
	total, err := m.musicCountTracks(ctx, userID, options)
	if err != nil {
		return nil, err
	}
	safePageSize := pageSize
	if safePageSize < 1 {
		safePageSize = 1
	}
	if safePageSize > 200 {
		safePageSize = 200
	}
	safePage := page
	if safePage < 1 {
		safePage = 1
	}
	if musicTrackRelevance(options) {
		offset := (safePage - 1) * safePageSize
		if rawCursor != "" {
			values, err := cursor.Decode(rawCursor, scopeKey)
			if err != nil {
				return nil, err
			}
			if len(values) != 1 {
				return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
			}
			offsetValue, ok := values[0].(float64)
			if !ok || offsetValue < 0 {
				return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
			}
			offset = int(offsetValue)
		}
		options.HasLimit = true
		options.Limit = safePageSize
		options.Offset = offset
		rows, err := m.musicListTracks(ctx, userID, options)
		if err != nil {
			return nil, err
		}
		var next *string
		if int64(offset+safePageSize) < total && len(rows) > 0 {
			encoded, encErr := cursor.Encode(scopeKey, []cursor.Value{float64(offset + safePageSize)})
			if encErr != nil {
				return nil, encErr
			}
			next = &encoded
		}
		items := make([]musicPublicTrack, 0, len(rows))
		for _, row := range rows {
			items = append(items, musicToPublicTrack(row, false))
		}
		return &musicTrackPage{
			Items:      items,
			Total:      total,
			Page:       offset/safePageSize + 1,
			PageSize:   safePageSize,
			NextCursor: next,
		}, nil
	}
	if rawCursor != "" {
		cur, err := musicReadTrackCursor(rawCursor, scopeKey)
		if err != nil {
			return nil, err
		}
		rows, err := m.musicListTracksAfter(ctx, userID, options, *cur, safePageSize+1)
		if err != nil {
			return nil, err
		}
		var next *string
		pageRows := rows
		if len(rows) > safePageSize {
			pageRows = rows[:safePageSize]
			last := pageRows[len(pageRows)-1]
			encoded, encErr := musicEncodeCursor(scopeKey, musicTrackCursorValues(last))
			if encErr != nil {
				return nil, encErr
			}
			next = &encoded
		}
		items := make([]musicPublicTrack, 0, len(pageRows))
		for _, row := range pageRows {
			items = append(items, musicToPublicTrack(row, false))
		}
		return &musicTrackPage{Items: items, Total: total, Page: 1, PageSize: safePageSize, NextCursor: next}, nil
	}
	options.HasLimit = true
	options.Limit = safePageSize
	options.Offset = (safePage - 1) * safePageSize
	rows, err := m.musicListTracks(ctx, userID, options)
	if err != nil {
		return nil, err
	}
	var next *string
	if int64(safePage*safePageSize) < total && len(rows) > 0 {
		last := rows[len(rows)-1]
		encoded, encErr := musicEncodeCursor(scopeKey, musicTrackCursorValues(last))
		if encErr != nil {
			return nil, encErr
		}
		next = &encoded
	}
	items := make([]musicPublicTrack, 0, len(rows))
	for _, row := range rows {
		items = append(items, musicToPublicTrack(row, false))
	}
	return &musicTrackPage{Items: items, Total: total, Page: safePage, PageSize: safePageSize, NextCursor: next}, nil
}

func (s *serverState) musicGet(ctx context.Context, userID, trackID string) (*musicPublicTrack, error) {
	m := s.musicDB()
	row, err := s.musicRequireTrackAccess(ctx, m, userID, trackID)
	if err != nil {
		return nil, err
	}
	out := musicToPublicTrack(row, true)
	return &out, nil
}

func (s *serverState) musicCounts(ctx context.Context, userID string) (*musicCountsResponse, error) {
	m := s.musicDB()
	mine, err := m.musicCountTracks(ctx, userID, musicTrackQuery{OwnerID: userID, IncludeAll: true})
	if err != nil {
		return nil, err
	}
	all, err := m.musicCountTracks(ctx, userID, musicTrackQuery{})
	if err != nil {
		return nil, err
	}
	favorites, err := m.musicCountTracks(ctx, userID, musicTrackQuery{FavoritesOnly: true})
	if err != nil {
		return nil, err
	}
	videos, err := m.musicCountTracks(ctx, userID, musicTrackQuery{VideosOnly: true})
	if err != nil {
		return nil, err
	}
	favPlaylists, err := m.musicCountFavoritePlaylists(ctx, userID, "")
	if err != nil {
		return nil, err
	}
	trashTracks, err := m.musicCountTrashTracks(ctx, userID)
	if err != nil {
		return nil, err
	}
	trashPlaylists, err := m.musicCountTrashPlaylists(ctx, userID)
	if err != nil {
		return nil, err
	}
	return &musicCountsResponse{
		Mine: mine, All: all, Favorites: favorites, Videos: videos,
		FavoritePlaylists: favPlaylists, TrashTracks: trashTracks, TrashPlaylists: trashPlaylists,
	}, nil
}

/* --------------------------------- 限制 --------------------------------- */

func (s *serverState) musicFormatMb(value int64) string {
	const gb int64 = 1024 * 1024 * 1024
	if value >= gb {
		f := float64(value) / float64(gb)
		if f == math.Trunc(f) {
			return fmt.Sprintf("%dGB", int64(f))
		}
		return fmt.Sprintf("%.1fGB", f)
	}
	f := float64(value) / float64(1024*1024)
	if f == math.Trunc(f) {
		return fmt.Sprintf("%dMB", int64(f))
	}
	return fmt.Sprintf("%.1fMB", f)
}

func (s *serverState) musicConfig() (int, int, int, int, int, int64, int64, int64) {
	cfg := s.uploadConfig()
	lim := cfg.Limits.Music
	return lim.Tracks, lim.Playlists, lim.PlaylistTracks, lim.Favorites, lim.FavoritePlaylists,
		cfg.Uploads.Music, cfg.Uploads.MusicCover, cfg.Uploads.MusicVideo
}

func (s *serverState) musicQueueLimit() int {
	_, _, playlistTracks, _, _, _, _, _ := s.musicConfig()
	if playlistTracks <= 0 {
		playlistTracks = 2000
	}
	return playlistTracks
}

func (s *serverState) musicAssertCanCreateTracks(ctx context.Context, m *musicDB, userID string, additional int) error {
	if additional <= 0 {
		return nil
	}
	tracksLimit, _, _, _, _, _, _, _ := s.musicConfig()
	current, err := m.musicCountTracksByOwner(ctx, userID)
	if err != nil {
		return err
	}
	if current+int64(additional) > int64(tracksLimit) {
		return apperr.BadRequest(fmt.Sprintf("音乐数量已达上限（%d 首），请先删除旧歌曲", tracksLimit))
	}
	return nil
}

func (s *serverState) musicAssertCanCreateTrack(ctx context.Context, m *musicDB, userID string) error {
	return s.musicAssertCanCreateTracks(ctx, m, userID, 1)
}

func (s *serverState) musicAssertCanCreatePlaylist(ctx context.Context, m *musicDB, userID string) error {
	_, playlistsLimit, _, _, _, _, _, _ := s.musicConfig()
	current, err := m.musicCountPlaylists(ctx, userID)
	if err != nil {
		return err
	}
	if current >= int64(playlistsLimit) {
		return apperr.BadRequest(fmt.Sprintf("歌单数量已达上限（%d 个）", playlistsLimit))
	}
	return nil
}

func (s *serverState) musicAssertCanAddPlaylistTracks(ctx context.Context, m *musicDB, playlistID string, count int) error {
	if count <= 0 {
		return nil
	}
	_, _, playlistTracksLimit, _, _, _, _, _ := s.musicConfig()
	current, err := m.musicCountPlaylistTracks(ctx, playlistID)
	if err != nil {
		return err
	}
	if current+int64(count) > int64(playlistTracksLimit) {
		return apperr.BadRequest(fmt.Sprintf("单个歌单最多 %d 首歌曲", playlistTracksLimit))
	}
	return nil
}

func (s *serverState) musicAssertCanFavorite(ctx context.Context, m *musicDB, userID string, additional int) error {
	if additional <= 0 {
		return nil
	}
	_, _, _, favoritesLimit, _, _, _, _ := s.musicConfig()
	current, err := m.musicCountFavorites(ctx, userID)
	if err != nil {
		return err
	}
	if current+int64(additional) > int64(favoritesLimit) {
		remaining := int64(favoritesLimit) - current
		if remaining < 0 {
			remaining = 0
		}
		return apperr.BadRequest(fmt.Sprintf("收藏最多 %d 首歌曲，还可收藏 %d 首", favoritesLimit, remaining))
	}
	return nil
}

func (s *serverState) musicAssertCanFavoritePlaylist(ctx context.Context, m *musicDB, userID string) error {
	_, _, _, _, favoritePlaylistsLimit, _, _, _ := s.musicConfig()
	current, err := m.musicCountFavoritePlaylists(ctx, userID, "")
	if err != nil {
		return err
	}
	if current+1 > int64(favoritePlaylistsLimit) {
		remaining := int64(favoritePlaylistsLimit) - current
		if remaining < 0 {
			remaining = 0
		}
		return apperr.BadRequest(fmt.Sprintf("收藏歌单最多 %d 个，还可收藏 %d 个", favoritePlaylistsLimit, remaining))
	}
	return nil
}

func (s *serverState) musicAssertCoverSize(size int) error {
	_, _, _, _, _, _, coverLimit, _ := s.musicConfig()
	if int64(size) > coverLimit {
		return apperr.BadRequest(fmt.Sprintf("封面不能超过 %s", s.musicFormatMb(coverLimit)))
	}
	return nil
}

func (s *serverState) musicBulkLimit() int {
	if s.config == nil {
		return batch.DefaultBulkLimit
	}
	limit := s.config.Get().Limits.Bulk
	if limit <= 0 {
		return batch.DefaultBulkLimit
	}
	return limit
}

func (s *serverState) musicAssertBatchSize(count int) error {
	limit := s.musicBulkLimit()
	if count > limit {
		return apperr.BadRequest(fmt.Sprintf("一次最多操作 %d 首歌曲", limit))
	}
	return nil
}

/* ------------------------------- 收藏/保存 ------------------------------- */

func (s *serverState) musicSetFavorite(ctx context.Context, userID, trackID string, favorite bool) (*musicPublicTrack, error) {
	m := s.musicDB()
	if _, err := s.musicRequireTrackAccess(ctx, m, userID, trackID); err != nil {
		return nil, err
	}
	if favorite {
		ids, err := m.musicFavoriteTrackIDs(ctx, userID, []string{trackID})
		if err != nil {
			return nil, err
		}
		if len(ids) == 0 {
			if err := s.musicAssertCanFavorite(ctx, m, userID, 1); err != nil {
				return nil, err
			}
		}
	}
	if err := m.musicSetFavorite(ctx, userID, trackID, favorite, timeutil.NowMs()); err != nil {
		return nil, err
	}
	s.musicPublishFavorite(userID, []string{trackID}, favorite)
	return s.musicGet(ctx, userID, trackID)
}

func (s *serverState) musicPublishPlaylists(userID string) {
	s.pushToUser(userID, "music", map[string]any{"type": "playlists", "userId": userID})
}

func (s *serverState) musicPublishLibrary(userID string) {
	s.pushToUser(userID, "music", map[string]any{"type": "library"})
}

func (s *serverState) musicPublishFavorite(userID string, ids []string, favorite bool) {
	s.pushToUser(userID, "music", map[string]any{"type": "favorite", "ids": ids, "favorite": favorite})
}

// musicPublishTrackAudience 通知收藏或歌单里引用了这些歌曲的其他用户刷新列表。
func (s *serverState) musicPublishTrackAudience(ctx context.Context, m *musicDB, trackIDs []string, exclude ...string) {
	if s == nil || m == nil || len(trackIDs) == 0 {
		return
	}
	users, err := m.musicListTrackAudienceUsers(ctx, trackIDs)
	if err != nil {
		return
	}
	skip := make(map[string]bool, len(exclude))
	for _, userID := range exclude {
		skip[userID] = true
	}
	for _, userID := range users {
		if !skip[userID] {
			s.musicPublishLibrary(userID)
		}
	}
}

func (s *serverState) musicSavePublicTrack(ctx context.Context, userID, trackID string) (*musicPublicTrack, error) {
	m := s.musicDB()
	track, err := m.musicFindTrackForViewer(ctx, userID, trackID)
	if err != nil {
		return nil, err
	}
	if track == nil || track.Visibility != "public" || track.UserID == userID {
		return nil, apperr.NotFound("歌曲不存在")
	}
	savedID, cloned, err := s.musicCloneTrackToUser(ctx, m, userID, track)
	if err != nil {
		return nil, err
	}
	if cloned {
		s.musicPublishLibrary(userID)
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

func (s *serverState) musicCloneTrackToUser(ctx context.Context, m *musicDB, userID string, track *musicTrackRow) (string, bool, error) {
	if track.UserID == userID {
		return track.ID, false, nil
	}
	existing, err := m.musicFindByOwnerAndPath(ctx, userID, track.Path)
	if err != nil {
		return "", false, err
	}
	if existing != nil {
		return existing.ID, false, nil
	}
	trashed, err := m.musicFindAnyByOwnerAndPath(ctx, userID, track.Path)
	if err != nil {
		return "", false, err
	}
	if trashed != nil {
		now := timeutil.NowMs()
		if _, err := m.musicRestoreTrack(ctx, trashed.ID, now); err != nil {
			return "", false, err
		}
		patch := musicTrackPatch{
			Title:      musicStringPtr(track.Title),
			Artist:     musicStringPtr(track.Artist),
			Album:      musicStringPtr(track.Album),
			Lyrics:     musicStringPtr(track.Lyrics),
			Visibility: musicStringPtr("private"),
			TitleSort:  musicStringPtr(sortkey.Pinyin(track.Title)),
			ArtistSort: musicStringPtr(sortkey.Pinyin(track.Artist)),
			AlbumSort:  musicStringPtr(sortkey.Pinyin(track.Album)),
		}
		if err := m.musicUpdateTrack(ctx, trashed.ID, patch, now); err != nil {
			return "", false, err
		}
		return trashed.ID, true, nil
	}
	if err := s.musicAssertCanCreateTrack(ctx, m, userID); err != nil {
		return "", false, err
	}
	newID := id.New()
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
	now := timeutil.NowMs()
	err = m.musicCreateTrack(ctx, musicCreateTrackInput{
		ID: newID, UserID: userID, Title: track.Title, Artist: track.Artist, Album: track.Album,
		Duration: track.Duration, Path: track.Path, Cover: track.Cover,
		VideoPath: track.VideoPath, VideoSize: track.VideoSize, Lyrics: track.Lyrics,
		Visibility: "private", Size: track.Size,
		TitleSort: sortkey.Pinyin(track.Title), ArtistSort: sortkey.Pinyin(track.Artist),
		AlbumSort: sortkey.Pinyin(track.Album), Now: now,
	})
	if err != nil {
		return "", false, err
	}
	return newID, true, nil
}

/* --------------------------------- 上传 --------------------------------- */

func (s *serverState) musicNormalizeUploadPlaylistID(ctx context.Context, m *musicDB, userID string, playlistID *string) (*string, error) {
	if playlistID == nil {
		return nil, nil
	}
	trimmed := strings.TrimSpace(*playlistID)
	if trimmed == "" {
		return nil, nil
	}
	playlist, err := m.musicFindPlaylist(ctx, userID, trimmed)
	if err != nil {
		return nil, err
	}
	if playlist == nil {
		return nil, apperr.NotFound("歌单不存在")
	}
	return &trimmed, nil
}

func (s *serverState) musicAttachTrackToPlaylist(ctx context.Context, m *musicDB, userID string, playlistID *string, trackID string, publish bool) (bool, error) {
	if playlistID == nil {
		return false, nil
	}
	order, err := m.musicPlaylistItemOrder(ctx, *playlistID)
	if err != nil {
		return false, err
	}
	exists := false
	for _, item := range order {
		if item.TrackID == trackID {
			exists = true
			break
		}
	}
	if !exists {
		if err := s.musicAssertCanAddPlaylistTracks(ctx, m, *playlistID, 1); err != nil {
			return false, err
		}
	}
	added, err := m.musicAddPlaylistTrack(ctx, *playlistID, trackID, nil)
	if err != nil {
		return false, err
	}
	if added {
		if err := m.musicTouchPlaylist(ctx, *playlistID, timeutil.NowMs()); err != nil {
			return added, err
		}
		if publish {
			s.musicPublishPlaylists(userID)
		}
	}
	return added, nil
}

func musicTitleFromFilename(filename string) string {
	if dot := strings.LastIndexByte(filename, '.'); dot >= 0 {
		return filename[:dot]
	}
	return filename
}

type musicCreateFromBlobOptions struct {
	PublishLibrary   *bool
	PlaylistID       *string
	SuppressRealtime bool
}

func (o musicCreateFromBlobOptions) shouldPublishLibrary() bool {
	return !o.SuppressRealtime && (o.PublishLibrary == nil || *o.PublishLibrary)
}

func (s *serverState) musicCreateTrackFromBlob(ctx context.Context, userID, blobHash string, blobSize int64, blobMime, filename, lyrics, visibility string, opts musicCreateFromBlobOptions) (*musicPublicTrack, error) {
	if blobSize <= 0 {
		return nil, apperr.BadRequest("文件为空")
	}
	if blobSize > s.uploadConfig().Uploads.Music {
		return nil, apperr.BadRequest("音频大小超过系统限制")
	}
	m := s.musicDB()
	playlistID, err := s.musicNormalizeUploadPlaylistID(ctx, m, userID, opts.PlaylistID)
	if err != nil {
		return nil, err
	}
	if _, err := musicExtensionFor(filename, blobMime); err != nil {
		return nil, err
	}
	newID := id.New()
	now := timeutil.NowMs()
	meta := musicParseAudioMeta(s.paths.BlobPath(blobHash))
	embedded := musicEmbeddedLyrics(meta)
	lyricsText := lyrics
	if strings.TrimSpace(lyrics) == "" {
		lyricsText = embedded
	}
	title := truncateString(strings.TrimSpace(meta.Title), 200)
	if title == "" {
		title = musicTitleFromFilename(filename)
	}
	artist := truncateString(strings.TrimSpace(meta.Artist), 200)
	album := truncateString(strings.TrimSpace(meta.Album), 200)

	existing, err := m.musicFindByOwnerAndPath(ctx, userID, blobHash)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		current, findErr := m.musicFindTrackForViewer(ctx, userID, existing.ID)
		if findErr != nil {
			return nil, findErr
		}
		if current == nil {
			current = existing
		}
		if _, attachErr := s.musicAttachTrackToPlaylist(ctx, m, userID, playlistID, existing.ID, !opts.SuppressRealtime); attachErr != nil {
			return nil, attachErr
		}
		out := musicToPublicTrack(current, true)
		out.Duplicate = musicBoolPtr(true)
		out.Restored = musicBoolPtr(false)
		return &out, nil
	}

	trashed, err := m.musicFindAnyByOwnerAndPath(ctx, userID, blobHash)
	if err != nil {
		return nil, err
	}
	if trashed != nil {
		if _, err := m.musicRestoreTrack(ctx, trashed.ID, now); err != nil {
			return nil, err
		}
		patch := musicTrackPatch{
			Title:      musicStringPtr(title),
			Artist:     musicStringPtr(artist),
			Album:      musicStringPtr(album),
			Lyrics:     musicStringPtr(truncateString(lyricsText, 200000)),
			Visibility: musicStringPtr(visibility),
			TitleSort:  musicStringPtr(sortkey.Pinyin(title)),
			ArtistSort: musicStringPtr(sortkey.Pinyin(artist)),
			AlbumSort:  musicStringPtr(sortkey.Pinyin(album)),
		}
		if err := m.musicUpdateTrack(ctx, trashed.ID, patch, now); err != nil {
			return nil, err
		}
		if _, err := s.musicAttachTrackToPlaylist(ctx, m, userID, playlistID, trashed.ID, !opts.SuppressRealtime); err != nil {
			return nil, err
		}
		if !opts.SuppressRealtime {
			s.musicPublishPlaylists(userID)
		}
		if opts.shouldPublishLibrary() {
			s.musicPublishLibrary(userID)
		}
		row, err := m.musicFindTrackForViewer(ctx, userID, trashed.ID)
		if err != nil {
			return nil, err
		}
		if row == nil {
			row = trashed
		}
		out := musicToPublicTrack(row, true)
		out.Duplicate = musicBoolPtr(true)
		out.Restored = musicBoolPtr(true)
		return &out, nil
	}

	if err := s.musicAssertCanCreateTrack(ctx, m, userID); err != nil {
		return nil, err
	}
	if playlistID != nil {
		if err := s.musicAssertCanAddPlaylistTracks(ctx, m, *playlistID, 1); err != nil {
			return nil, err
		}
	}
	if err := s.lib.SetRef(ctx, "music", newID, userID, blobHash); err != nil {
		return nil, err
	}
	coverHash := ""
	if meta.Picture != nil && len(meta.Picture.Data) > 0 && len(meta.Picture.Data) <= 2*1024*1024 {
		coverExt := musicCoverExtension(meta.Picture.Ext, meta.Picture.MimeType)
		coverMime := "image/jpeg"
		if coverExt != "jpg" {
			coverMime = "image/" + coverExt
		}
		stored, storeErr := s.lib.StoreBuffer(ctx, meta.Picture.Data, coverMime)
		if storeErr != nil {
			return nil, storeErr
		}
		coverHash = stored.Hash
		if refErr := s.lib.SetRef(ctx, "music_cover", newID, userID, coverHash); refErr != nil {
			return nil, refErr
		}
	}
	err = m.musicCreateTrack(ctx, musicCreateTrackInput{
		ID: newID, UserID: userID, Title: title, Artist: artist, Album: album,
		Duration: meta.Duration, Path: blobHash, Cover: coverHash,
		Lyrics: truncateString(lyricsText, 200000), Visibility: visibility,
		Size: blobSize, TitleSort: sortkey.Pinyin(title), ArtistSort: sortkey.Pinyin(artist),
		AlbumSort: sortkey.Pinyin(album), Now: now,
	})
	if err != nil {
		return nil, err
	}
	if _, err := s.musicAttachTrackToPlaylist(ctx, m, userID, playlistID, newID, !opts.SuppressRealtime); err != nil {
		return nil, err
	}
	if opts.shouldPublishLibrary() {
		s.musicPublishLibrary(userID)
	}
	row, err := m.musicFindTrackForViewer(ctx, userID, newID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, errors.New("保存音乐失败")
	}
	out := musicToPublicTrack(row, true)
	out.Duplicate = musicBoolPtr(false)
	out.Restored = musicBoolPtr(false)
	return &out, nil
}

type musicSaveUploadOptions struct {
	PlaylistID       *string
	SuppressRealtime bool
}

func (s *serverState) musicSaveUpload(ctx context.Context, userID string, buffer []byte, filename, mime, lyrics, visibility string, opts musicSaveUploadOptions) (*musicPublicTrack, error) {
	m := s.musicDB()
	if _, err := s.musicNormalizeUploadPlaylistID(ctx, m, userID, opts.PlaylistID); err != nil {
		return nil, err
	}
	ext, err := musicExtensionFor(filename, mime)
	if err != nil {
		return nil, err
	}
	baseMime := mime
	if idx := strings.IndexByte(baseMime, ';'); idx >= 0 {
		baseMime = baseMime[:idx]
	}
	baseMime = strings.ToLower(strings.TrimSpace(baseMime))
	audioMime := "application/octet-stream"
	if strings.HasPrefix(baseMime, "audio/") {
		audioMime = baseMime
	} else if mapped := musicAudioMimeByExt[ext]; mapped != "" {
		audioMime = mapped
	}
	stored, err := s.lib.StoreBuffer(ctx, buffer, audioMime)
	if err != nil {
		return nil, err
	}
	return s.musicCreateTrackFromBlob(ctx, userID, stored.Hash, stored.Size, audioMime, filename, lyrics, visibility, musicCreateFromBlobOptions{
		PublishLibrary:   musicBoolPtr(true),
		PlaylistID:       opts.PlaylistID,
		SuppressRealtime: opts.SuppressRealtime,
	})
}

/* --------------------------------- 编辑 --------------------------------- */

func (s *serverState) musicAssertCoverHash(ctx context.Context, m *musicDB, userID, hash string) error {
	if !library.IsBlobHash(hash) {
		return apperr.BadRequest("封面格式不正确")
	}
	var mime string
	err := m.q.QueryRowContext(ctx, "SELECT mime FROM library_blob WHERE hash = ?", hash).Scan(&mime)
	if errors.Is(err, sql.ErrNoRows) {
		return apperr.BadRequest("封面必须是图片")
	}
	if err != nil {
		return err
	}
	if !musicIsCoverMime(mime) {
		return apperr.BadRequest("封面必须是图片")
	}
	if !s.lib.HasRefForUser(userID, hash, []string{"music_cover"}) {
		return apperr.BadRequest("封面不存在或无权使用")
	}
	return nil
}

func (s *serverState) musicCleanTrackChanges(ctx context.Context, m *musicDB, userID string, input musicTrackChanges) (*musicTrackChanges, error) {
	result := &musicTrackChanges{}
	if input.Title != nil {
		title := truncateString(noteTrimSpace(*input.Title), 200)
		if title == "" {
			return nil, apperr.BadRequest("标题不能为空")
		}
		result.Title = &title
	}
	if input.Artist != nil {
		artist := truncateString(noteTrimSpace(*input.Artist), 200)
		result.Artist = &artist
	}
	if input.Album != nil {
		album := truncateString(noteTrimSpace(*input.Album), 200)
		result.Album = &album
	}
	if input.Lyrics != nil {
		lyrics := truncateString(*input.Lyrics, 200000)
		result.Lyrics = &lyrics
	}
	if input.Cover != nil && *input.Cover != "" {
		if err := s.musicAssertCoverHash(ctx, m, userID, *input.Cover); err != nil {
			return nil, err
		}
		cover := *input.Cover
		result.Cover = &cover
	}
	if input.Visibility != nil {
		visibility := *input.Visibility
		if visibility != "public" && visibility != "private" {
			return nil, apperr.BadRequest("歌曲可见性不正确")
		}
		result.Visibility = &visibility
	}
	return result, nil
}

func musicHasTrackChanges(changes *musicTrackChanges) bool {
	return changes.Title != nil || changes.Artist != nil || changes.Album != nil ||
		changes.Lyrics != nil || changes.Cover != nil || changes.Visibility != nil
}

func (s *serverState) musicApplyTrackChanges(ctx context.Context, m *musicDB, userID string, track *musicTrackRow, changes *musicTrackChanges) (*musicPublicTrack, error) {
	if changes.Cover != nil {
		if err := s.lib.SetRef(ctx, "music_cover", track.ID, userID, *changes.Cover); err != nil {
			return nil, err
		}
	}
	now := timeutil.NowMs()
	nextTitle := track.Title
	if changes.Title != nil {
		nextTitle = *changes.Title
	}
	nextArtist := track.Artist
	if changes.Artist != nil {
		nextArtist = *changes.Artist
	}
	nextAlbum := track.Album
	if changes.Album != nil {
		nextAlbum = *changes.Album
	}
	patch := musicTrackPatch{
		Title:      changes.Title,
		Artist:     changes.Artist,
		Album:      changes.Album,
		Lyrics:     changes.Lyrics,
		Cover:      changes.Cover,
		Visibility: changes.Visibility,
		TitleSort:  musicStringPtr(sortkey.Pinyin(nextTitle)),
		ArtistSort: musicStringPtr(sortkey.Pinyin(nextArtist)),
		AlbumSort:  musicStringPtr(sortkey.Pinyin(nextAlbum)),
	}
	if err := m.musicUpdateTrack(ctx, track.ID, patch, now); err != nil {
		return nil, err
	}
	s.musicPublishLibrary(userID)
	s.musicPublishTrackAudience(ctx, m, []string{track.ID}, userID)
	if changes.Visibility != nil && *changes.Visibility != track.Visibility {
		if err := s.musicRefreshPlaybackAccessForTracks(ctx, []string{track.ID}); err != nil {
			return nil, err
		}
	}
	updated, err := m.musicFindTrackForViewer(ctx, userID, track.ID)
	if err != nil {
		return nil, err
	}
	if updated == nil {
		return nil, apperr.NotFound("音乐不存在")
	}
	out := musicToPublicTrack(updated, true)
	return &out, nil
}

func (s *serverState) musicUpdate(ctx context.Context, userID, trackID string, input musicTrackChanges) (*musicPublicTrack, error) {
	m := s.musicDB()
	track, err := s.musicRequireTrack(ctx, m, trackID)
	if err != nil {
		return nil, err
	}
	if track.UserID != userID {
		return nil, apperr.Forbidden("只能修改自己的歌曲")
	}
	changes, err := s.musicCleanTrackChanges(ctx, m, userID, input)
	if err != nil {
		return nil, err
	}
	return s.musicApplyTrackChanges(ctx, m, userID, track, changes)
}

func (s *serverState) musicUpdateWithCover(ctx context.Context, userID, trackID string, input musicTrackChanges, coverBuffer []byte, coverMime string) (*musicPublicTrack, error) {
	m := s.musicDB()
	track, err := s.musicRequireTrack(ctx, m, trackID)
	if err != nil {
		return nil, err
	}
	if track.UserID != userID {
		return nil, apperr.Forbidden("只能修改自己的歌曲")
	}
	changes, err := s.musicCleanTrackChanges(ctx, m, userID, input)
	if err != nil {
		return nil, err
	}
	if len(coverBuffer) > 0 {
		if err := s.musicAssertCoverSize(len(coverBuffer)); err != nil {
			return nil, err
		}
		mime, mimeErr := musicValidateCoverMime(coverBuffer, coverMime)
		if mimeErr != nil {
			return nil, mimeErr
		}
		stored, storeErr := s.lib.StoreBuffer(ctx, coverBuffer, mime)
		if storeErr != nil {
			return nil, storeErr
		}
		hash := stored.Hash
		changes.Cover = &hash
	}
	if !musicHasTrackChanges(changes) {
		return nil, apperr.BadRequest("没有需要修改的内容")
	}
	return s.musicApplyTrackChanges(ctx, m, userID, track, changes)
}

/* ------------------------------- 删除/回收站 ------------------------------- */

func (s *serverState) musicRemove(ctx context.Context, userID, trackID string, publish bool) (string, error) {
	m := s.musicDB()
	row, err := s.musicRequireTrack(ctx, m, trackID)
	if err != nil {
		return "", err
	}
	if row.UserID != userID {
		return "", apperr.Forbidden("只能删除自己的歌曲")
	}
	playbackUsers, err := s.musicRemoveTracksFromPlayback(ctx, m, []string{trackID})
	if err != nil {
		return "", err
	}
	if _, err := m.musicSoftDeleteTrack(ctx, trackID, timeutil.NowMs()); err != nil {
		return "", err
	}
	for _, playbackUser := range playbackUsers {
		state, stateErr := s.musicToPublicPlayback(ctx, m, playbackUser)
		if stateErr != nil {
			return "", stateErr
		}
		s.pushToUser(playbackUser, "music", map[string]any{"type": "playback", "state": state, "reason": "server"})
	}
	if publish {
		s.musicPublishLibrary(row.UserID)
		s.musicPublishTrackAudience(ctx, m, []string{trackID}, row.UserID, userID)
		if row.UserID != userID {
			s.musicPublishLibrary(userID)
		}
	}
	return row.UserID, nil
}

func (s *serverState) musicTrashTracks(ctx context.Context, userID string, page, pageSize int, rawCursor string) (*musicTrackPage, error) {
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
	view := func(row *musicTrackRow) musicPublicTrack {
		out := musicToPublicTrack(row, false)
		out.StreamURL = ""
		return out
	}
	if rawCursor != "" {
		values, err := cursor.Decode(rawCursor, "music:trash-tracks")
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
		rows, err := m.musicListTrashTracksAfter(ctx, userID, int64(deletedAt), idValue, safePageSize+1)
		if err != nil {
			return nil, err
		}
		pageRows := rows
		var next *string
		if len(rows) > safePageSize {
			pageRows = rows[:safePageSize]
			last := pageRows[len(pageRows)-1]
			encoded, encErr := musicEncodeCursor("music:trash-tracks", []cursor.Value{last.DeletedAt.Int64, last.ID})
			if encErr != nil {
				return nil, encErr
			}
			next = &encoded
		}
		total, err := m.musicCountTrashTracks(ctx, userID)
		if err != nil {
			return nil, err
		}
		items := make([]musicPublicTrack, 0, len(pageRows))
		for _, row := range pageRows {
			items = append(items, view(row))
		}
		return &musicTrackPage{Items: items, Total: total, Page: 1, PageSize: safePageSize, NextCursor: next}, nil
	}
	rows, total, err := m.musicListTrashTracks(ctx, userID, safePageSize, (safePage-1)*safePageSize)
	if err != nil {
		return nil, err
	}
	var next *string
	if int64(safePage*safePageSize) < total && len(rows) > 0 {
		last := rows[len(rows)-1]
		encoded, encErr := musicEncodeCursor("music:trash-tracks", []cursor.Value{last.DeletedAt.Int64, last.ID})
		if encErr != nil {
			return nil, encErr
		}
		next = &encoded
	}
	items := make([]musicPublicTrack, 0, len(rows))
	for _, row := range rows {
		items = append(items, view(row))
	}
	return &musicTrackPage{Items: items, Total: total, Page: safePage, PageSize: safePageSize, NextCursor: next}, nil
}

func (s *serverState) musicRestoreTracks(ctx context.Context, userID string, ids []string) (map[string]any, error) {
	unique := musicUniqueStrings(ids)
	if err := s.musicAssertBatchSize(len(unique)); err != nil {
		return nil, err
	}
	m := s.musicDB()
	now := timeutil.NowMs()
	var restored int
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txm := &musicDB{q: tx}
		for _, trackID := range unique {
			row, err := txm.musicFindAnyTrack(ctx, trackID)
			if err != nil {
				return err
			}
			if row == nil || !row.DeletedAt.Valid || row.UserID != userID {
				return apperr.NotFound("歌曲不存在")
			}
			changed, err := txm.musicRestoreTrack(ctx, trackID, now)
			if err != nil {
				return err
			}
			restored += int(changed)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if restored > 0 {
		s.musicPublishLibrary(userID)
		s.musicPublishTrackAudience(ctx, m, ids, userID)
	}
	return map[string]any{"restored": restored}, nil
}

func (s *serverState) musicPurgeTracks(ctx context.Context, userID string, ids []string) (map[string]any, error) {
	unique := musicUniqueStrings(ids)
	if err := s.musicAssertBatchSize(len(unique)); err != nil {
		return nil, err
	}
	m := s.musicDB()
	var rows []*musicTrackRow
	var playbackUsers []string
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txm := &musicDB{q: tx}
		for _, trackID := range unique {
			row, err := txm.musicFindAnyTrack(ctx, trackID)
			if err != nil {
				return err
			}
			if row == nil || !row.DeletedAt.Valid || row.UserID != userID {
				continue
			}
			rows = append(rows, row)
		}
		trackIDs := make([]string, 0, len(rows))
		for _, row := range rows {
			trackIDs = append(trackIDs, row.ID)
		}
		var err error
		playbackUsers, err = s.musicRemoveTracksFromPlayback(ctx, txm, trackIDs)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if _, err := txm.musicRemoveTrack(ctx, row.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if library.IsBlobHash(row.Path) {
			_ = s.lib.RemoveRef(ctx, "music", row.ID)
		}
		if row.Cover != "" && library.IsBlobHash(row.Cover) {
			_ = s.lib.RemoveRef(ctx, "music_cover", row.ID)
		}
		if row.VideoPath != "" && library.IsBlobHash(row.VideoPath) {
			_ = s.lib.RemoveRef(ctx, "music_video", row.ID)
		}
	}
	for _, playbackUser := range playbackUsers {
		state, stateErr := s.musicToPublicPlayback(ctx, m, playbackUser)
		if stateErr != nil {
			return nil, stateErr
		}
		s.pushToUser(playbackUser, "music", map[string]any{"type": "playback", "state": state, "reason": "server"})
	}
	if len(rows) > 0 {
		s.musicPublishLibrary(userID)
	}
	return map[string]any{"purged": len(rows)}, nil
}

func (s *serverState) musicEmptyTrackTrash(ctx context.Context, userID string) (map[string]any, error) {
	m := s.musicDB()
	var rows []*musicTrackRow
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txm := &musicDB{q: tx}
		var err error
		rows, err = txm.musicEmptyTrackTrash(ctx, userID)
		return err
	})
	if err != nil {
		return nil, err
	}
	trackIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		trackIDs = append(trackIDs, row.ID)
	}
	playbackUsers, err := s.musicRemoveTracksFromPlayback(ctx, m, trackIDs)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if library.IsBlobHash(row.Path) {
			_ = s.lib.RemoveRef(ctx, "music", row.ID)
		}
		if row.Cover != "" && library.IsBlobHash(row.Cover) {
			_ = s.lib.RemoveRef(ctx, "music_cover", row.ID)
		}
		if row.VideoPath != "" && library.IsBlobHash(row.VideoPath) {
			_ = s.lib.RemoveRef(ctx, "music_video", row.ID)
		}
	}
	for _, playbackUser := range playbackUsers {
		state, stateErr := s.musicToPublicPlayback(ctx, m, playbackUser)
		if stateErr != nil {
			return nil, stateErr
		}
		s.pushToUser(playbackUser, "music", map[string]any{"type": "playback", "state": state, "reason": "server"})
	}
	if len(rows) > 0 {
		s.musicPublishLibrary(userID)
	}
	return map[string]any{"purged": len(rows)}, nil
}

/* --------------------------------- 批量 --------------------------------- */

func (s *serverState) musicSetTracksFavorite(ctx context.Context, userID string, ids []string, favorite bool) (map[string]any, error) {
	unique := musicUniqueStrings(ids)
	if err := s.musicAssertBatchSize(len(unique)); err != nil {
		return nil, err
	}
	m := s.musicDB()
	for _, trackID := range unique {
		if _, err := s.musicRequireTrackAccess(ctx, m, userID, trackID); err != nil {
			return nil, err
		}
	}
	if favorite {
		existing, err := m.musicFavoriteTrackIDs(ctx, userID, unique)
		if err != nil {
			return nil, err
		}
		existingSet := make(map[string]bool, len(existing))
		for _, trackID := range existing {
			existingSet[trackID] = true
		}
		additional := 0
		for _, trackID := range unique {
			if !existingSet[trackID] {
				additional++
			}
		}
		if err := s.musicAssertCanFavorite(ctx, m, userID, additional); err != nil {
			return nil, err
		}
	}
	now := timeutil.NowMs()
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txm := &musicDB{q: tx}
		for _, trackID := range unique {
			if err := txm.musicSetFavorite(ctx, userID, trackID, favorite, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.musicPublishFavorite(userID, unique, favorite)
	return map[string]any{"updated": len(unique)}, nil
}

func (s *serverState) musicSetTracksVisibility(ctx context.Context, userID string, ids []string, visibility string) (map[string]any, error) {
	m := s.musicDB()
	unique := musicUniqueStrings(ids)
	if err := s.musicAssertBatchSize(len(unique)); err != nil {
		return nil, err
	}
	if visibility != "public" && visibility != "private" {
		return nil, apperr.BadRequest("歌曲可见性不正确")
	}
	now := timeutil.NowMs()
	updatedIDs := make([]string, 0, len(unique))
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txm := &musicDB{q: tx}
		for _, trackID := range unique {
			track, err := txm.musicFindTrack(ctx, trackID)
			if err != nil {
				return err
			}
			if track == nil || track.UserID != userID {
				continue
			}
			if err := txm.musicUpdateTrack(ctx, trackID, musicTrackPatch{Visibility: musicStringPtr(visibility)}, now); err != nil {
				return err
			}
			updatedIDs = append(updatedIDs, trackID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(updatedIDs) > 0 {
		s.musicPublishLibrary(userID)
		s.musicPublishTrackAudience(ctx, m, updatedIDs, userID)
		if err := s.musicRefreshPlaybackAccessForTracks(ctx, updatedIDs); err != nil {
			return nil, err
		}
	}
	return map[string]any{"updated": len(updatedIDs), "skipped": len(unique) - len(updatedIDs)}, nil
}

func (s *serverState) musicRemoveTracks(ctx context.Context, userID string, ids []string) (map[string]any, error) {
	unique := musicUniqueStrings(ids)
	if err := s.musicAssertBatchSize(len(unique)); err != nil {
		return nil, err
	}
	m := s.musicDB()
	now := timeutil.NowMs()
	owners := map[string]bool{userID: true}
	var playbackUsers []string
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txm := &musicDB{q: tx}
		rows := make([]*musicTrackRow, 0, len(unique))
		for _, trackID := range unique {
			row, err := s.musicRequireTrack(ctx, txm, trackID)
			if err != nil {
				return err
			}
			if row.UserID != userID {
				return apperr.Forbidden("只能删除自己的歌曲")
			}
			rows = append(rows, row)
		}
		trackIDs := make([]string, 0, len(rows))
		for _, row := range rows {
			trackIDs = append(trackIDs, row.ID)
		}
		var err error
		playbackUsers, err = s.musicRemoveTracksFromPlayback(ctx, txm, trackIDs)
		if err != nil {
			return err
		}
		for _, row := range rows {
			owners[row.UserID] = true
			if _, err := txm.musicSoftDeleteTrack(ctx, row.ID, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, playbackUser := range playbackUsers {
		state, stateErr := s.musicToPublicPlayback(ctx, m, playbackUser)
		if stateErr != nil {
			return nil, stateErr
		}
		s.pushToUser(playbackUser, "music", map[string]any{"type": "playback", "state": state, "reason": "server"})
	}
	for owner := range owners {
		s.musicPublishLibrary(owner)
	}
	s.musicPublishTrackAudience(ctx, m, unique, userID)
	return map[string]any{"removed": len(unique)}, nil
}

/* --------------------------------- 媒体 --------------------------------- */

type musicFileResult struct {
	Path     string
	Filename string
	Mime     string
}

func (s *serverState) musicAudioFile(ctx context.Context, userID, trackID string) (*musicFileResult, error) {
	m := s.musicDB()
	row, err := s.musicRequireTrackAccess(ctx, m, userID, trackID)
	if err != nil {
		return nil, err
	}
	if !library.IsBlobHash(row.Path) {
		return nil, apperr.NotFound("音频不存在")
	}
	mime := strings.ToLower(s.lib.BlobMime(ctx, row.Path))
	if !musicSafeAudioMimes[mime] {
		mime = "application/octet-stream"
	}
	return &musicFileResult{Path: s.paths.BlobPath(row.Path), Filename: row.Path, Mime: mime}, nil
}

func (s *serverState) musicCoverFile(ctx context.Context, userID, trackID string) (*musicFileResult, error) {
	m := s.musicDB()
	row, err := s.musicRequireTrackCoverAccess(ctx, m, userID, trackID)
	if err != nil {
		return nil, err
	}
	if row.Cover == "" || !library.IsBlobHash(row.Cover) {
		return nil, apperr.NotFound("封面不存在")
	}
	return &musicFileResult{
		Path: s.paths.BlobPath(row.Cover), Filename: row.Cover,
		Mime: s.lib.BlobMime(ctx, row.Cover),
	}, nil
}

func (s *serverState) musicCoverThumbnail(ctx context.Context, userID, trackID string) (string, error) {
	m := s.musicDB()
	row, err := s.musicRequireTrackCoverAccess(ctx, m, userID, trackID)
	if err != nil {
		return "", err
	}
	if row.Cover == "" || !library.IsBlobHash(row.Cover) {
		return "", apperr.NotFound("封面不存在")
	}
	target := filepath.Join(s.paths.ThumbnailsDir, "music", fmt.Sprintf("%s-%d", row.Cover, thumbnailSizeMusicCover))
	return imageutil.EnsureSmartThumbnail(imageutil.ThumbnailTask{
		Source:          s.paths.BlobPath(row.Cover),
		Target:          target,
		Size:            thumbnailSizeMusicCover,
		Fit:             "cover",
		Quality:         82,
		FailMessage:     "无法生成封面缩略图",
		OversizeMessage: "封面尺寸过大，无法生成缩略图",
	})
}

func (s *serverState) musicVideoFile(ctx context.Context, userID, trackID string) (*musicFileResult, error) {
	m := s.musicDB()
	row, err := s.musicRequireTrackAccess(ctx, m, userID, trackID)
	if err != nil {
		return nil, err
	}
	if row.VideoPath == "" || !library.IsBlobHash(row.VideoPath) {
		return nil, apperr.NotFound("MV 不存在")
	}
	mime := strings.ToLower(s.lib.BlobMime(ctx, row.VideoPath))
	safeMime := "video/mp4"
	ext := "mp4"
	if mime == "video/webm" {
		safeMime = "video/webm"
		ext = "webm"
	}
	title := row.Title
	if title == "" {
		title = "mv"
	}
	return &musicFileResult{
		Path: s.paths.BlobPath(row.VideoPath), Filename: title + "." + ext, Mime: safeMime,
	}, nil
}

func (s *serverState) musicRemoveVideo(ctx context.Context, userID, trackID string) (*musicPublicTrack, error) {
	m := s.musicDB()
	track, err := s.musicRequireTrack(ctx, m, trackID)
	if err != nil {
		return nil, err
	}
	if track.UserID != userID {
		return nil, apperr.Forbidden("只能删除自己歌曲的 MV")
	}
	if err := m.musicSetTrackVideo(ctx, trackID, "", 0, timeutil.NowMs()); err != nil {
		return nil, err
	}
	if err := s.lib.RemoveRef(ctx, "music_video", trackID); err != nil {
		return nil, err
	}
	s.musicPublishLibrary(track.UserID)
	s.musicPublishTrackAudience(ctx, m, []string{trackID}, track.UserID)
	updated, err := m.musicFindTrackForViewer(ctx, userID, trackID)
	if err != nil {
		return nil, err
	}
	if updated == nil {
		return nil, apperr.NotFound("音乐不存在")
	}
	out := musicToPublicTrack(updated, true)
	return &out, nil
}

func (s *serverState) musicVideoLimit() int64 {
	_, _, _, _, _, _, _, videoLimit := s.musicConfig()
	return videoLimit
}

/* ------------------------------- 播放状态 ------------------------------- */

func musicEncodeQueue(ids []string) string {
	if ids == nil {
		ids = []string{}
	}
	data, err := json.Marshal(ids)
	if err != nil {
		return "[]"
	}
	return string(data)
}

func (s *serverState) musicParseQueue(raw string) []string {
	limit := s.musicQueueLimit()
	var parsed any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return []string{}
	}
	arr, ok := parsed.([]any)
	if !ok {
		return []string{}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(arr))
	for _, value := range arr {
		text, ok := value.(string)
		if !ok || seen[text] {
			continue
		}
		seen[text] = true
		out = append(out, text)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func (s *serverState) musicToPublicPlayback(ctx context.Context, m *musicDB, userID string) (*musicPlaybackState, error) {
	row, err := m.musicFindPlayback(ctx, userID)
	if err != nil {
		return nil, err
	}
	serverNow := timeutil.NowMs()
	if row == nil {
		return &musicPlaybackState{
			Track: nil, Queue: make([]musicPublicTrack, 0), Position: 0, Playing: false,
			Repeat: "all", Shuffle: false, DeviceID: "", DeviceName: "",
			UpdatedAt: serverNow, ServerNow: serverNow,
		}, nil
	}
	queueIDs := s.musicParseQueue(row.Queue)
	queueRows, err := s.musicResolveTracksForViewer(ctx, m, userID, queueIDs)
	if err != nil {
		return nil, err
	}
	queue := make([]musicPublicTrack, 0, len(queueRows))
	for _, track := range queueRows {
		queue = append(queue, musicToPublicTrack(track, false))
	}
	var current *musicPublicTrack
	if row.TrackID.Valid && row.TrackID.String != "" {
		track, err := m.musicFindTrackForViewer(ctx, userID, row.TrackID.String)
		if err != nil {
			return nil, err
		}
		if track != nil && s.musicCanViewTrack(ctx, m, track, userID) {
			pub := musicToPublicTrack(track, true)
			current = &pub
		}
	}
	playing := row.Playing == 1 && serverNow-row.UpdatedAt <= musicPlaybackStaleMs
	return &musicPlaybackState{
		Track: current, Queue: queue, Position: row.Position, Playing: playing,
		Repeat: row.Repeat, Shuffle: row.Shuffle == 1, DeviceID: row.DeviceID,
		DeviceName: row.DeviceName, UpdatedAt: row.UpdatedAt, ServerNow: serverNow,
	}, nil
}

func (s *serverState) musicRefreshPlaybackAccess(ctx context.Context, m *musicDB, userID string) error {
	row, err := m.musicFindPlayback(ctx, userID)
	if err != nil || row == nil {
		return err
	}
	now := timeutil.NowMs()
	queueIDs := s.musicParseQueue(row.Queue)
	queueRows, err := s.musicResolveTracksForViewer(ctx, m, userID, queueIDs)
	if err != nil {
		return err
	}
	nextQueueIDs := make([]string, 0, len(queueRows))
	for _, track := range queueRows {
		nextQueueIDs = append(nextQueueIDs, track.ID)
	}
	hasTrack := row.TrackID.Valid && row.TrackID.String != ""
	trackAccessible := !hasTrack
	if hasTrack {
		current, findErr := m.musicFindTrackForViewer(ctx, userID, row.TrackID.String)
		if findErr != nil {
			return findErr
		}
		if current != nil {
			trackAccessible = s.musicCanViewTrack(ctx, m, current, userID)
		} else {
			trackAccessible = false
		}
	}
	nextTrackID := row.TrackID
	if !trackAccessible {
		nextTrackID = sql.NullString{}
	}
	freshPlaying := row.Playing == 1 && now-row.UpdatedAt <= musicPlaybackStaleMs
	nextPlaying := trackAccessible && freshPlaying
	if len(nextQueueIDs) != len(queueIDs) || nextTrackID != row.TrackID {
		if _, err := m.musicSavePlayback(ctx, musicSavePlaybackInput{
			UserID: userID, TrackID: nextTrackID, Queue: musicEncodeQueue(nextQueueIDs),
			Position: row.Position, Playing: nextPlaying, Repeat: row.Repeat,
			Shuffle: row.Shuffle == 1, DeviceID: row.DeviceID, DeviceName: row.DeviceName, Now: row.UpdatedAt,
		}); err != nil {
			return err
		}
	}
	state, err := s.musicToPublicPlayback(ctx, m, userID)
	if err != nil {
		return err
	}
	s.pushToUser(userID, "music", map[string]any{"type": "playback", "state": state, "reason": "server"})
	return nil
}

func (s *serverState) musicRefreshPlaybackAccessForTracks(ctx context.Context, trackIDs []string) error {
	m := s.musicDB()
	users, err := m.musicListPlaybackUsersByTrackIDs(ctx, trackIDs)
	if err != nil {
		return err
	}
	for _, userID := range users {
		if err := s.musicRefreshPlaybackAccess(ctx, m, userID); err != nil {
			return err
		}
	}
	return nil
}

func (s *serverState) musicRemoveTracksFromPlayback(ctx context.Context, m *musicDB, trackIDs []string) ([]string, error) {
	removed := map[string]bool{}
	unique := make([]string, 0, len(trackIDs))
	for _, trackID := range trackIDs {
		if trackID == "" || removed[trackID] {
			continue
		}
		removed[trackID] = true
		unique = append(unique, trackID)
	}
	if len(unique) == 0 {
		return []string{}, nil
	}
	users, err := m.musicListPlaybackUsersByTrackIDs(ctx, unique)
	if err != nil {
		return nil, err
	}
	now := timeutil.NowMs()
	for _, userID := range users {
		row, err := m.musicFindPlayback(ctx, userID)
		if err != nil {
			return nil, err
		}
		if row == nil {
			continue
		}
		queueIDs := s.musicParseQueue(row.Queue)
		nextQueue := make([]string, 0, len(queueIDs))
		for _, queuedID := range queueIDs {
			if !removed[queuedID] {
				nextQueue = append(nextQueue, queuedID)
			}
		}
		currentRemoved := row.TrackID.Valid && removed[row.TrackID.String]
		if len(nextQueue) == len(queueIDs) && !currentRemoved {
			continue
		}
		nextTrackID := row.TrackID
		nextPosition := row.Position
		nextPlaying := row.Playing
		if currentRemoved {
			index := -1
			for i, queuedID := range queueIDs {
				if row.TrackID.Valid && queuedID == row.TrackID.String {
					index = i
					break
				}
			}
			picked := sql.NullString{}
			for i := maxInt(index+1, 0); i < len(queueIDs); i++ {
				candidate := queueIDs[i]
				if candidate != "" && !removed[candidate] {
					picked = sql.NullString{String: candidate, Valid: true}
					break
				}
			}
			if !picked.Valid && len(nextQueue) > 0 {
				idx := index
				if idx < 0 {
					idx = 0
				}
				if idx > len(nextQueue)-1 {
					idx = len(nextQueue) - 1
				}
				picked = sql.NullString{String: nextQueue[idx], Valid: true}
			}
			freshPlaying := row.Playing == 1 && now-row.UpdatedAt <= musicPlaybackStaleMs
			nextTrackID = picked
			nextPosition = 0
			nextPlaying = 0
			if picked.Valid && freshPlaying {
				nextPlaying = 1
			}
		}
		if _, err := m.musicSavePlayback(ctx, musicSavePlaybackInput{
			UserID: userID, TrackID: nextTrackID, Queue: musicEncodeQueue(nextQueue),
			Position: nextPosition, Playing: nextPlaying == 1, Repeat: row.Repeat,
			Shuffle: row.Shuffle == 1, DeviceID: row.DeviceID, DeviceName: row.DeviceName, Now: now,
		}); err != nil {
			return nil, err
		}
	}
	return users, nil
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

type musicPlaybackInput struct {
	HasTrackID bool
	TrackID    *string
	HasQueue   bool
	Queue      []string
	Position   *float64
	Playing    *bool
	Repeat     *string
	Shuffle    *bool
	DeviceID   string
	DeviceName *string
	Claim      bool
}

func (s *serverState) musicSetPlayback(ctx context.Context, userID string, input musicPlaybackInput) (*musicPlaybackState, error) {
	m := s.musicDB()
	if input.HasTrackID && input.TrackID != nil {
		if _, err := s.musicRequireTrackAccess(ctx, m, userID, *input.TrackID); err != nil {
			return nil, err
		}
	}
	existing, err := m.musicFindPlayback(ctx, userID)
	if err != nil {
		return nil, err
	}
	deviceID := truncateString(noteTrimSpace(input.DeviceID), 64)
	if existing != nil && existing.DeviceID != "" && existing.DeviceID != deviceID && !input.Claim {
		return s.musicToPublicPlayback(ctx, m, userID)
	}
	var trackID sql.NullString
	if input.HasTrackID {
		if input.TrackID != nil {
			trackID = sql.NullString{String: *input.TrackID, Valid: true}
		}
	} else if existing != nil {
		trackID = existing.TrackID
	}
	limit := s.musicQueueLimit()
	var queue []string
	if input.HasQueue {
		deduped := musicUniqueStrings(input.Queue)
		if len(deduped) > limit {
			deduped = deduped[:limit]
		}
		rows, err := s.musicResolveTracksForViewer(ctx, m, userID, deduped)
		if err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		queue = make([]string, 0, len(rows))
		for _, row := range rows {
			if seen[row.ID] {
				continue
			}
			seen[row.ID] = true
			queue = append(queue, row.ID)
			if len(queue) >= limit {
				break
			}
		}
	} else if existing != nil {
		queue = s.musicParseQueue(existing.Queue)
	} else {
		queue = []string{}
	}
	position := 0.0
	if input.Position != nil {
		position = *input.Position
	} else if existing != nil {
		position = existing.Position
	}
	if position < 0 {
		position = 0
	}
	if position > 86400 {
		position = 86400
	}
	hasTrack := trackID.Valid && trackID.String != ""
	playing := false
	if hasTrack {
		if input.Playing != nil {
			playing = *input.Playing
		} else if existing != nil {
			playing = existing.Playing == 1
		}
	}
	repeat := "all"
	if input.Repeat != nil {
		repeat = *input.Repeat
	} else if existing != nil {
		repeat = existing.Repeat
	}
	shuffle := false
	if input.Shuffle != nil {
		shuffle = *input.Shuffle
	} else if existing != nil {
		shuffle = existing.Shuffle == 1
	}
	deviceName := ""
	if input.DeviceName != nil {
		deviceName = *input.DeviceName
	} else if existing != nil {
		deviceName = existing.DeviceName
	}
	deviceName = truncateString(noteTrimSpace(deviceName), 64)
	if _, err := m.musicSavePlayback(ctx, musicSavePlaybackInput{
		UserID: userID, TrackID: trackID, Queue: musicEncodeQueue(queue),
		Position: position, Playing: playing, Repeat: repeat, Shuffle: shuffle,
		DeviceID: deviceID, DeviceName: deviceName, Now: timeutil.NowMs(),
	}); err != nil {
		return nil, err
	}
	state, err := s.musicToPublicPlayback(ctx, m, userID)
	if err != nil {
		return nil, err
	}
	s.pushToUser(userID, "music", map[string]any{"type": "playback", "state": state})
	return state, nil
}

func (s *serverState) musicPlayback(ctx context.Context, userID string) (*musicPlaybackState, error) {
	m := s.musicDB()
	return s.musicToPublicPlayback(ctx, m, userID)
}

/* ------------------------------- 设备/远程 ------------------------------- */

var musicListUserDevicesFn = func(s *serverState, userID string) []musicDevice {
	if s == nil || s.realtime == nil {
		return []musicDevice{}
	}
	devices := s.realtime.listUserDevices(userID)
	out := make([]musicDevice, 0, len(devices))
	for _, device := range devices {
		out = append(out, musicDevice{
			ID:     device.ID,
			Name:   device.Name,
			Volume: device.Volume,
			Rate:   device.Rate,
		})
	}
	return out
}

var musicIsUserDeviceOnlineFn = func(s *serverState, userID, deviceID string) bool {
	if s == nil || s.realtime == nil {
		return false
	}
	return s.realtime.isUserDeviceOnline(userID, deviceID)
}

func (s *serverState) musicDevices(userID string) []musicDevice {
	items := musicListUserDevicesFn(s, userID)
	if items == nil {
		return []musicDevice{}
	}
	return items
}

type musicRemoteInput struct {
	TargetDeviceID string
	FromDeviceID   string
	FromDeviceName string
	Command        musicRemoteCommand
}

type musicRemoteCommand struct {
	Type     string
	TrackID  string
	HasQueue bool
	Queue    []string
	Position *float64
	Volume   *float64
	Rate     *float64
	Repeat   string
	Shuffle  bool
}

func (s *serverState) musicRemote(ctx context.Context, userID string, input musicRemoteInput) (map[string]any, error) {
	if !musicIsUserDeviceOnlineFn(s, userID, input.TargetDeviceID) {
		return nil, apperr.Conflict("目标客户端不在线")
	}
	if input.FromDeviceID == input.TargetDeviceID {
		return nil, apperr.BadRequest("不能远程控制当前设备")
	}
	fromName := ""
	fromFound := false
	for _, device := range s.musicDevices(userID) {
		if device.ID == input.FromDeviceID {
			fromName = device.Name
			fromFound = true
			break
		}
	}
	if !fromFound {
		return nil, apperr.Conflict("控制端不在线或设备标识无效")
	}
	command := map[string]any{"type": input.Command.Type}
	switch input.Command.Type {
	case "playTrack":
		m := s.musicDB()
		current, err := s.musicRequireTrackAccess(ctx, m, userID, input.Command.TrackID)
		if err != nil {
			return nil, err
		}
		command["trackId"] = input.Command.TrackID
		if input.Command.HasQueue {
			limit := s.musicQueueLimit()
			deduped := musicUniqueStrings(input.Command.Queue)
			if len(deduped) > limit {
				deduped = deduped[:limit]
			}
			rows, err := s.musicResolveTracksForViewer(ctx, m, userID, deduped)
			if err != nil {
				return nil, err
			}
			found := false
			for _, row := range rows {
				if row.ID == current.ID {
					found = true
					break
				}
			}
			if !found {
				if len(rows) >= limit {
					rows = rows[:limit-1]
				}
				rows = append([]*musicTrackRow{current}, rows...)
			}
			if len(rows) > limit {
				rows = rows[:limit]
			}
			queueIDs := make([]string, 0, len(rows))
			queueTracks := make([]musicPublicTrack, 0, len(rows))
			for _, row := range rows {
				queueIDs = append(queueIDs, row.ID)
				queueTracks = append(queueTracks, musicToPublicTrack(row, false))
			}
			command["queue"] = queueIDs
			command["queueTracks"] = queueTracks
		}
	case "seek":
		if input.Command.Position != nil {
			command["position"] = *input.Command.Position
		}
	case "volume":
		if input.Command.Volume != nil {
			command["volume"] = *input.Command.Volume
		}
	case "rate":
		if input.Command.Rate != nil {
			command["rate"] = *input.Command.Rate
		}
	case "repeat":
		command["repeat"] = input.Command.Repeat
	case "shuffle":
		command["shuffle"] = input.Command.Shuffle
	case "playMode":
		command["repeat"] = input.Command.Repeat
		command["shuffle"] = input.Command.Shuffle
	}
	s.pushToUser(userID, "music", map[string]any{
		"type":           "remote",
		"targetDeviceId": input.TargetDeviceID,
		"from":           map[string]any{"id": input.FromDeviceID, "name": fromName},
		"command":        command,
	})
	return map[string]any{"ok": true}, nil
}
