package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

/* ------------------------------- service types ------------------------------ */

type subsonicTrackRow struct {
	ID         string
	UserID     string
	Title      string
	Artist     string
	Album      string
	Duration   float64
	Path       string
	Cover      string
	Lyrics     string
	Visibility string
	Size       int64
	CreatedAt  int64
	UpdatedAt  int64
	DeletedAt  sql.NullInt64
}

type subsonicAlbumRow struct {
	Artist       string
	Album        string
	ArtistSort   string
	AlbumSort    string
	SongCount    int64
	Duration     float64
	CreatedAt    int64
	CoverTrackID sql.NullString
}

type subsonicArtistRow struct {
	Artist       string
	ArtistSort   string
	AlbumCount   int64
	SongCount    int64
	CreatedAt    int64
	CoverTrackID sql.NullString
}

type subsonicPlaylistRow struct {
	ID         string
	UserID     string
	Name       string
	Visibility string
	SortOrder  int64
	CreatedAt  int64
	UpdatedAt  int64
	DeletedAt  sql.NullInt64
}

type subsonicViewer struct {
	id         string
	includeAll bool
}

func subsonicViewerOf(session *subsonicSession) subsonicViewer {
	return subsonicViewer{id: session.userId, includeAll: session.includeAll}
}

type subsonicFavoriteInfo struct {
	times   map[string]int64
	albums  map[string]int64
	artists map[string]int64
}

type subsonicTrackQuery struct {
	includeAll    bool
	favoritesOnly bool
	q             string
	artist        *string
	album         *string
	limit         int
	offset        int
	order         string
	random        bool
}

const subsonicTrackColumns = `t.id, t.user_id, t.title, t.artist, t.album, t.duration,
	t.path, t.cover, t.lyrics, t.visibility, t.size, t.created_at, t.updated_at, t.deleted_at`

func subsonicScanTrack(scanner interface{ Scan(...any) error }) (*subsonicTrackRow, error) {
	var row subsonicTrackRow
	err := scanner.Scan(
		&row.ID, &row.UserID, &row.Title, &row.Artist, &row.Album, &row.Duration,
		&row.Path, &row.Cover, &row.Lyrics, &row.Visibility, &row.Size,
		&row.CreatedAt, &row.UpdatedAt, &row.DeletedAt,
	)
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func subsonicIsNoRows(err error) bool {
	return errors.Is(err, sql.ErrNoRows)
}

func subsonicIsBlobHash(value string) bool {
	return library.IsBlobHash(value)
}

func subsonicSearchPattern(q string) string {
	escaped := q
	escaped = strings.ReplaceAll(escaped, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `%`, `\%`)
	escaped = strings.ReplaceAll(escaped, `_`, `\_`)
	return "%" + strings.TrimSpace(escaped) + "%"
}

func subsonicTrackConditions(viewerID string, opts subsonicTrackQuery) ([]string, []any) {
	clauses := []string{"t.deleted_at IS NULL"}
	var args []any
	if !opts.includeAll {
		clauses = append(clauses, "(t.visibility = 'public' OR t.user_id = ?)")
		args = append(args, viewerID)
	}
	if opts.favoritesOnly {
		clauses = append(clauses, "EXISTS(SELECT 1 FROM music_favorite mf WHERE mf.track_id = t.id AND mf.user_id = ?)")
		args = append(args, viewerID)
	}
	if opts.artist != nil {
		clauses = append(clauses, "t.artist = ?")
		args = append(args, *opts.artist)
	}
	if opts.album != nil {
		clauses = append(clauses, "t.album = ?")
		args = append(args, *opts.album)
	}
	if strings.TrimSpace(opts.q) != "" {
		pattern := subsonicSearchPattern(opts.q)
		clauses = append(clauses, `(
			t.title LIKE ? ESCAPE '\'
			OR t.artist LIKE ? ESCAPE '\'
			OR t.album LIKE ? ESCAPE '\'
			OR COALESCE(NULLIF(u.display_name, ''), u.username) LIKE ? ESCAPE '\'
		)`)
		args = append(args, pattern, pattern, pattern, pattern)
	}
	return clauses, args
}

func (s *serverState) subsonicListTracks(viewerID string, opts subsonicTrackQuery) ([]*subsonicTrackRow, error) {
	clauses, args := subsonicTrackConditions(viewerID, opts)
	order := "ORDER BY t.created_at DESC, t.id DESC"
	if opts.random {
		order = "ORDER BY RANDOM()"
	} else if opts.order == "album" {
		order = "ORDER BY t.created_at ASC, t.id ASC"
	}
	query := "SELECT " + subsonicTrackColumns + " FROM music_track t JOIN user u ON u.id = t.user_id WHERE " +
		strings.Join(clauses, " AND ") + " " + order
	if opts.limit >= 0 {
		query += " LIMIT ? OFFSET ?"
		args = append(args, opts.limit, opts.offset)
	}
	rows, err := s.db.SQL.QueryContext(context.Background(), query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*subsonicTrackRow, 0)
	for rows.Next() {
		row, err := subsonicScanTrack(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *serverState) subsonicCountTracks(viewerID string, includeAll bool) (int64, error) {
	clauses, args := subsonicTrackConditions(viewerID, subsonicTrackQuery{includeAll: includeAll})
	var total int64
	err := s.db.SQL.QueryRowContext(context.Background(),
		"SELECT COUNT(*) FROM music_track t JOIN user u ON u.id = t.user_id WHERE "+strings.Join(clauses, " AND "),
		args...).Scan(&total)
	return total, err
}

func (s *serverState) subsonicFindTrackForViewer(trackID string) (*subsonicTrackRow, error) {
	row, err := subsonicScanTrack(s.db.SQL.QueryRowContext(context.Background(),
		"SELECT "+subsonicTrackColumns+" FROM music_track t WHERE t.id = ? AND t.deleted_at IS NULL", trackID))
	if subsonicIsNoRows(err) {
		return nil, nil
	}
	return row, err
}

func subsonicCanViewTrack(row *subsonicTrackRow, viewer subsonicViewer) bool {
	if row == nil {
		return false
	}
	return row.UserID == viewer.id || row.Visibility == "public"
}

func (s *serverState) subsonicRequireTrack(viewer subsonicViewer, rawID string) (*subsonicTrackRow, error) {
	trackID, ok := subsonicParseTrackID(rawID)
	if !ok {
		return nil, subsonicNotFoundErr("歌曲不存在")
	}
	row, err := s.subsonicFindTrackForViewer(trackID)
	if err != nil {
		return nil, err
	}
	if row == nil || !subsonicCanViewTrack(row, viewer) {
		return nil, subsonicNotFoundErr("歌曲不存在")
	}
	return row, nil
}

func (s *serverState) subsonicFavoriteInfo(viewer subsonicViewer) (*subsonicFavoriteInfo, error) {
	info := &subsonicFavoriteInfo{
		times:   make(map[string]int64),
		albums:  make(map[string]int64),
		artists: make(map[string]int64),
	}
	rows, err := s.db.SQL.QueryContext(context.Background(),
		`SELECT f.track_id, f.created_at
		 FROM music_favorite f
		 JOIN music_track t ON t.id = f.track_id
		 WHERE f.user_id = ? AND t.deleted_at IS NULL`, viewer.id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var trackID string
		var createdAt int64
		if err := rows.Scan(&trackID, &createdAt); err != nil {
			rows.Close()
			return nil, err
		}
		info.times[trackID] = createdAt
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	favorites, err := s.subsonicListTracks(viewer.id, subsonicTrackQuery{
		includeAll:    viewer.includeAll,
		favoritesOnly: true,
		limit:         -1,
	})
	if err != nil {
		return nil, err
	}
	for _, row := range favorites {
		at := row.CreatedAt
		if t, ok := info.times[row.ID]; ok {
			at = t
		}
		key := row.Artist + "\x00" + row.Album
		if current, ok := info.albums[key]; !ok || at < current {
			info.albums[key] = at
		}
		if current, ok := info.artists[row.Artist]; !ok || at < current {
			info.artists[row.Artist] = at
		}
	}
	return info, nil
}

/* --------------------------------- payloads --------------------------------- */

func subsonicDisplayArtist(value string) string {
	if v := strings.TrimSpace(value); v != "" {
		return v
	}
	return "未知艺术家"
}

func subsonicDisplayAlbum(value string) string {
	if v := strings.TrimSpace(value); v != "" {
		return v
	}
	return "未知专辑"
}

func subsonicDisplayTitle(value string) string {
	if v := strings.TrimSpace(value); v != "" {
		return v
	}
	return "(未命名)"
}

func subsonicAlbumKey(artist, album string) string {
	return artist + "\x00" + album
}

func (s *serverState) subsonicBlobMime(hash string) string {
	if s.lib == nil {
		return "application/octet-stream"
	}
	return s.lib.BlobMime(context.Background(), hash)
}

func (s *serverState) subsonicSongPayload(row *subsonicTrackRow, favorites *subsonicFavoriteInfo) map[string]any {
	mime := s.subsonicBlobMime(row.Path)
	album := subsonicAlbumID(row.Artist, row.Album)
	artist := subsonicArtistID(row.Artist)
	suffix := subsonicSuffixOf(mime)
	payload := map[string]any{
		"id":          subsonicTrackID(row.ID),
		"parent":      album,
		"isDir":       false,
		"title":       subsonicDisplayTitle(row.Title),
		"album":       subsonicDisplayAlbum(row.Album),
		"artist":      subsonicDisplayArtist(row.Artist),
		"albumArtist": subsonicDisplayArtist(row.Artist),
		"size":        row.Size,
		"contentType": mime,
		"suffix":      suffix,
		"duration":    int(math.Round(row.Duration)),
		"path":        subsonicDisplayArtist(row.Artist) + "/" + subsonicDisplayAlbum(row.Album) + "/" + subsonicDisplayTitle(row.Title) + "." + suffix,
		"playCount":   0,
		"albumId":     album,
		"artistId":    artist,
		"type":        "music",
		"isVideo":     false,
	}
	if row.Cover != "" {
		payload["coverArt"] = subsonicTrackID(row.ID)
	} else {
		payload["coverArt"] = album
	}
	if row.Duration > 0 {
		bitRate := int(math.Round(float64(row.Size) * 8 / row.Duration / 1000))
		if bitRate < 1 {
			bitRate = 1
		}
		payload["bitRate"] = bitRate
	}
	if created := subsonicIso(row.CreatedAt); created != "" {
		payload["created"] = created
	}
	if favorites != nil {
		if starred := favorites.times[row.ID]; starred != 0 {
			if v := subsonicIso(starred); v != "" {
				payload["starred"] = v
			}
		}
	}
	return payload
}

func (s *serverState) subsonicAlbumPayload(row *subsonicAlbumRow, favorites *subsonicFavoriteInfo) map[string]any {
	albumID := subsonicAlbumID(row.Artist, row.Album)
	coverArt := albumID
	if row.CoverTrackID.Valid && row.CoverTrackID.String != "" {
		coverArt = subsonicTrackID(row.CoverTrackID.String)
	}
	payload := map[string]any{
		"id":        albumID,
		"name":      subsonicDisplayAlbum(row.Album),
		"coverArt":  coverArt,
		"artist":    subsonicDisplayArtist(row.Artist),
		"artistId":  subsonicArtistID(row.Artist),
		"songCount": row.SongCount,
		"duration":  int(math.Round(row.Duration)),
		"playCount": 0,
	}
	if created := subsonicIso(row.CreatedAt); created != "" {
		payload["created"] = created
	}
	if favorites != nil {
		if starred := favorites.albums[subsonicAlbumKey(row.Artist, row.Album)]; starred != 0 {
			if v := subsonicIso(starred); v != "" {
				payload["starred"] = v
			}
		}
	}
	return payload
}

func (s *serverState) subsonicAlbumChildPayload(row *subsonicAlbumRow, parent string, favorites *subsonicFavoriteInfo) map[string]any {
	payload := s.subsonicAlbumPayload(row, favorites)
	payload["parent"] = parent
	payload["isDir"] = true
	payload["title"] = payload["name"]
	return payload
}

func (s *serverState) subsonicArtistPayload(row *subsonicArtistRow, favorites *subsonicFavoriteInfo) map[string]any {
	artistID := subsonicArtistID(row.Artist)
	coverArt := artistID
	if row.CoverTrackID.Valid && row.CoverTrackID.String != "" {
		coverArt = subsonicTrackID(row.CoverTrackID.String)
	}
	payload := map[string]any{
		"id":         artistID,
		"name":       subsonicDisplayArtist(row.Artist),
		"coverArt":   coverArt,
		"albumCount": row.AlbumCount,
	}
	if favorites != nil {
		if starred := favorites.artists[row.Artist]; starred != 0 {
			if v := subsonicIso(starred); v != "" {
				payload["starred"] = v
			}
		}
	}
	return payload
}

func (s *serverState) subsonicArtistChildPayload(row *subsonicArtistRow, parent string) map[string]any {
	coverArt := subsonicArtistID(row.Artist)
	if row.CoverTrackID.Valid && row.CoverTrackID.String != "" {
		coverArt = subsonicTrackID(row.CoverTrackID.String)
	}
	return map[string]any{
		"id":         subsonicArtistID(row.Artist),
		"parent":     parent,
		"isDir":      true,
		"title":      subsonicDisplayArtist(row.Artist),
		"albumCount": row.AlbumCount,
		"coverArt":   coverArt,
	}
}

func subsonicInitialOf(sortValue string) string {
	if sortValue == "" {
		return "#"
	}
	runes := []rune(sortValue)
	if len(runes) == 0 {
		return "#"
	}
	first := runes[0]
	if (first >= 'A' && first <= 'Z') || (first >= 'a' && first <= 'z') || (first >= '0' && first <= '9') {
		return strings.ToUpper(string(first))
	}
	return "#"
}

func (s *serverState) subsonicIndexGroups(rows []*subsonicArtistRow, favorites *subsonicFavoriteInfo) []any {
	groups := make(map[string][]any)
	for _, row := range rows {
		sortValue := row.ArtistSort
		if sortValue == "" {
			sortValue = row.Artist
		}
		letter := subsonicInitialOf(sortValue)
		groups[letter] = append(groups[letter], s.subsonicArtistPayload(row, favorites))
	}
	names := make([]string, 0, len(groups))
	for name := range groups {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		a, b := names[i], names[j]
		if a == b {
			return false
		}
		if a == "#" {
			return false
		}
		if b == "#" {
			return true
		}
		return a < b
	})
	out := make([]any, 0, len(names))
	for _, name := range names {
		out = append(out, map[string]any{
			"name":   name,
			"artist": groups[name],
		})
	}
	return out
}

/* ------------------------------- album / artist ----------------------------- */

func subsonicAlbumOrder(sortKey string, starredOnly bool) string {
	if sortKey == "alphabeticalByName" {
		return "ORDER BY album_sort ASC, artist_sort ASC, album ASC"
	}
	if sortKey == "alphabeticalByArtist" {
		return "ORDER BY artist_sort ASC, album_sort ASC, album ASC"
	}
	if sortKey == "random" {
		return "ORDER BY RANDOM()"
	}
	if sortKey == "starred" || starredOnly {
		return "ORDER BY created_at DESC, album_sort ASC, artist_sort ASC"
	}
	return "ORDER BY created_at DESC, album_sort ASC, artist_sort ASC"
}

func (s *serverState) subsonicListAlbums(viewerID string, includeAll bool, q, artist, album string, hasArtist, hasAlbum, starredOnly bool, sortKey string, limit, offset int) ([]*subsonicAlbumRow, error) {
	clauses := []string{"t.deleted_at IS NULL"}
	var args []any
	if !includeAll {
		clauses = append(clauses, "(t.visibility = 'public' OR t.user_id = ?)")
		args = append(args, viewerID)
	}
	if hasArtist {
		clauses = append(clauses, "t.artist = ?")
		args = append(args, artist)
	}
	if hasAlbum {
		clauses = append(clauses, "t.album = ?")
		args = append(args, album)
	}
	if strings.TrimSpace(q) != "" {
		pattern := subsonicSearchPattern(q)
		clauses = append(clauses, `(t.album LIKE ? ESCAPE '\' OR t.artist LIKE ? ESCAPE '\')`)
		args = append(args, pattern, pattern)
	}
	having := ""
	if starredOnly {
		having = `HAVING EXISTS (
			SELECT 1 FROM music_favorite f
			JOIN music_track ft ON ft.id = f.track_id
			WHERE f.user_id = ? AND ft.artist = t.artist AND ft.album = t.album
			  AND ft.deleted_at IS NULL
		)`
		args = append(args, viewerID)
	}
	limitSQL := ""
	if limit >= 0 {
		limitSQL = " LIMIT ? OFFSET ?"
		args = append(args, limit, offset)
	}
	query := `SELECT
		t.artist AS artist,
		t.album AS album,
		MIN(t.artist_sort) AS artist_sort,
		MIN(t.album_sort) AS album_sort,
		COUNT(*) AS song_count,
		COALESCE(SUM(t.duration), 0) AS duration,
		MAX(t.created_at) AS created_at,
		MAX(CASE WHEN t.cover <> '' THEN t.id END) AS cover_track_id
	FROM music_track t
	WHERE ` + strings.Join(clauses, " AND ") + `
	GROUP BY t.artist, t.album
	` + having + ` ` + subsonicAlbumOrder(sortKey, starredOnly) + limitSQL

	rows, err := s.db.SQL.QueryContext(context.Background(), query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*subsonicAlbumRow, 0)
	for rows.Next() {
		var row subsonicAlbumRow
		if err := rows.Scan(
			&row.Artist, &row.Album, &row.ArtistSort, &row.AlbumSort,
			&row.SongCount, &row.Duration, &row.CreatedAt, &row.CoverTrackID,
		); err != nil {
			return nil, err
		}
		out = append(out, &row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *serverState) subsonicListArtists(viewerID string, includeAll bool, q, artist string, hasArtist bool) ([]*subsonicArtistRow, error) {
	clauses := []string{"t.deleted_at IS NULL"}
	var args []any
	if !includeAll {
		clauses = append(clauses, "(t.visibility = 'public' OR t.user_id = ?)")
		args = append(args, viewerID)
	}
	if hasArtist {
		clauses = append(clauses, "t.artist = ?")
		args = append(args, artist)
	}
	if strings.TrimSpace(q) != "" {
		clauses = append(clauses, `t.artist LIKE ? ESCAPE '\'`)
		args = append(args, subsonicSearchPattern(q))
	}
	query := `SELECT
		t.artist AS artist,
		MIN(t.artist_sort) AS artist_sort,
		COUNT(DISTINCT t.album) AS album_count,
		COUNT(*) AS song_count,
		MAX(t.created_at) AS created_at,
		MAX(CASE WHEN t.cover <> '' THEN t.id END) AS cover_track_id
	FROM music_track t
	WHERE ` + strings.Join(clauses, " AND ") + `
	GROUP BY t.artist
	ORDER BY artist_sort ASC, artist ASC`
	rows, err := s.db.SQL.QueryContext(context.Background(), query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*subsonicArtistRow, 0)
	for rows.Next() {
		var row subsonicArtistRow
		if err := rows.Scan(
			&row.Artist, &row.ArtistSort, &row.AlbumCount, &row.SongCount,
			&row.CreatedAt, &row.CoverTrackID,
		); err != nil {
			return nil, err
		}
		out = append(out, &row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *serverState) subsonicFindAlbum(viewerID string, includeAll bool, artist, album string) (*subsonicAlbumRow, error) {
	rows, err := s.subsonicListAlbums(viewerID, includeAll, "", artist, album, true, true, false, "newest", 1, 0)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return rows[0], nil
}

func (s *serverState) subsonicFindArtist(viewerID string, includeAll bool, artist string) (*subsonicArtistRow, error) {
	rows, err := s.subsonicListArtists(viewerID, includeAll, "", artist, true)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return rows[0], nil
}

/* --------------------------------- playlists -------------------------------- */

func subsonicScanPlaylist(scanner interface{ Scan(...any) error }) (*subsonicPlaylistRow, error) {
	var row subsonicPlaylistRow
	err := scanner.Scan(
		&row.ID, &row.UserID, &row.Name, &row.Visibility, &row.SortOrder,
		&row.CreatedAt, &row.UpdatedAt, &row.DeletedAt,
	)
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (s *serverState) subsonicFindPlaylistByID(playlistID string) (*subsonicPlaylistRow, error) {
	row, err := subsonicScanPlaylist(s.db.SQL.QueryRowContext(context.Background(),
		`SELECT id, user_id, name, visibility, sort_order, created_at, updated_at, deleted_at
		 FROM music_playlist WHERE id = ? AND deleted_at IS NULL`, playlistID))
	if subsonicIsNoRows(err) {
		return nil, nil
	}
	return row, err
}

func (s *serverState) subsonicFindOwnPlaylist(userID, playlistID string) (*subsonicPlaylistRow, error) {
	row, err := subsonicScanPlaylist(s.db.SQL.QueryRowContext(context.Background(),
		`SELECT id, user_id, name, visibility, sort_order, created_at, updated_at, deleted_at
		 FROM music_playlist WHERE user_id = ? AND id = ? AND deleted_at IS NULL`, userID, playlistID))
	if subsonicIsNoRows(err) {
		return nil, nil
	}
	return row, err
}

func (s *serverState) subsonicListOwnPlaylists(userID string) ([]*subsonicPlaylistRow, error) {
	rows, err := s.db.SQL.QueryContext(context.Background(),
		`SELECT id, user_id, name, visibility, sort_order, created_at, updated_at, deleted_at
		 FROM music_playlist
		 WHERE user_id = ? AND deleted_at IS NULL
		 ORDER BY sort_order, created_at, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*subsonicPlaylistRow, 0)
	for rows.Next() {
		row, err := subsonicScanPlaylist(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *serverState) subsonicListPlaylistTracks(playlistID, viewerID string) ([]*subsonicTrackRow, error) {
	rows, err := s.db.SQL.QueryContext(context.Background(),
		`SELECT t.id, t.user_id, t.title, t.artist, t.album, t.duration,
			t.path, t.cover, t.lyrics, t.visibility, t.size, t.created_at, t.updated_at, t.deleted_at
		 FROM music_playlist_item item
		 JOIN music_track t ON t.id = item.track_id
		 WHERE item.playlist_id = ? AND t.deleted_at IS NULL
		   AND (t.visibility = 'public' OR t.user_id = ?)
		 ORDER BY item.sort_order, t.created_at, t.id`, playlistID, viewerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*subsonicTrackRow, 0)
	for rows.Next() {
		row, err := subsonicScanTrack(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *serverState) subsonicPlaylistStats(playlistID, viewerID string) (int, string, error) {
	var count int
	var first sql.NullString
	err := s.db.SQL.QueryRowContext(context.Background(),
		`SELECT
		   (SELECT COUNT(*) FROM music_playlist_item i
		    JOIN music_track t ON t.id = i.track_id
		    WHERE i.playlist_id = ? AND t.deleted_at IS NULL
		      AND (t.visibility = 'public' OR t.user_id = ?)),
		   (SELECT t.id FROM music_playlist_item i
		    JOIN music_track t ON t.id = i.track_id
		    WHERE i.playlist_id = ? AND t.deleted_at IS NULL
		      AND (t.visibility = 'public' OR t.user_id = ?)
		    ORDER BY i.sort_order, t.created_at, t.id LIMIT 1)`,
		playlistID, viewerID, playlistID, viewerID).Scan(&count, &first)
	if err != nil {
		return 0, "", err
	}
	if first.Valid {
		return count, first.String, nil
	}
	return count, "", nil
}

func (s *serverState) subsonicPlaylistPayload(row *subsonicPlaylistRow) (map[string]any, error) {
	owner := ""
	if user, err := s.db.Users.FindByID(context.Background(), row.UserID); err != nil {
		return nil, err
	} else if user != nil {
		owner = user.Username
	}
	count, firstTrackID, err := s.subsonicPlaylistStats(row.ID, row.UserID)
	if err != nil {
		return nil, err
	}
	coverArt := subsonicPlaylistID(row.ID)
	if firstTrackID != "" {
		coverArt = subsonicTrackID(firstTrackID)
	}
	payload := map[string]any{
		"id":        subsonicPlaylistID(row.ID),
		"name":      row.Name,
		"comment":   "",
		"owner":     owner,
		"public":    row.Visibility == "public",
		"songCount": count,
		"duration":  0,
		"coverArt":  coverArt,
	}
	if created := subsonicIso(row.CreatedAt); created != "" {
		payload["created"] = created
	}
	if changed := subsonicIso(row.UpdatedAt); changed != "" {
		payload["changed"] = changed
	}
	return payload, nil
}

func (s *serverState) subsonicRequirePlaylist(viewer subsonicViewer, rawID string) (*subsonicPlaylistRow, error) {
	playlistID, ok := subsonicParsePlaylistID(rawID)
	if !ok {
		return nil, subsonicNotFoundErr("歌单不存在")
	}
	row, err := s.subsonicFindPlaylistByID(playlistID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, subsonicNotFoundErr("歌单不存在")
	}
	if row.Visibility != "public" && row.UserID != viewer.id {
		return nil, subsonicNotFoundErr("歌单不存在")
	}
	return row, nil
}

func (s *serverState) subsonicPlaylistTracksForViewer(viewer subsonicViewer, row *subsonicPlaylistRow) ([]*subsonicTrackRow, error) {
	if row.Visibility != "public" && row.UserID != viewer.id {
		return nil, subsonicNotFoundErr("歌单不存在")
	}
	return s.subsonicListPlaylistTracks(row.ID, viewer.id)
}

func (s *serverState) subsonicPlaylistDetail(row *subsonicPlaylistRow, tracks []*subsonicTrackRow, favorites *subsonicFavoriteInfo) (map[string]any, error) {
	owner := ""
	if user, err := s.db.Users.FindByID(context.Background(), row.UserID); err != nil {
		return nil, err
	} else if user != nil {
		owner = user.Username
	}
	coverArt := subsonicPlaylistID(row.ID)
	for _, track := range tracks {
		if track.Cover != "" {
			coverArt = subsonicTrackID(track.ID)
			break
		}
	}
	entries := make([]any, 0, len(tracks))
	totalDuration := 0.0
	for _, track := range tracks {
		totalDuration += track.Duration
		entries = append(entries, s.subsonicSongPayload(track, favorites))
	}
	payload := map[string]any{
		"id":        subsonicPlaylistID(row.ID),
		"name":      row.Name,
		"comment":   "",
		"owner":     owner,
		"public":    row.Visibility == "public",
		"songCount": len(tracks),
		"duration":  int(math.Round(totalDuration)),
		"coverArt":  coverArt,
		"entry":     entries,
	}
	if created := subsonicIso(row.CreatedAt); created != "" {
		payload["created"] = created
	}
	if changed := subsonicIso(row.UpdatedAt); changed != "" {
		payload["changed"] = changed
	}
	return payload, nil
}

func (s *serverState) subsonicPlaylistItemOrder(playlistID, viewerID string) ([]string, error) {
	rows, err := s.db.SQL.QueryContext(context.Background(),
		`SELECT i.track_id
		 FROM music_playlist_item i
		 JOIN music_track t ON t.id = i.track_id
		 WHERE i.playlist_id = ? AND t.deleted_at IS NULL
		   AND (t.visibility = 'public' OR t.user_id = ?)
		 ORDER BY i.sort_order, t.created_at, t.id`, playlistID, viewerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var trackID string
		if err := rows.Scan(&trackID); err != nil {
			return nil, err
		}
		out = append(out, trackID)
	}
	return out, rows.Err()
}

func (s *serverState) subsonicPlaylistTrackCount(playlistID string) (int, error) {
	var count int
	err := s.db.SQL.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM music_playlist_item i
		 JOIN music_track t ON t.id = i.track_id
		 WHERE i.playlist_id = ? AND t.deleted_at IS NULL`, playlistID).Scan(&count)
	return count, err
}

func (s *serverState) subsonicAddPlaylistTracks(userID, playlistID string, ids []string) error {
	unique := make([]string, 0, len(ids))
	seen := make(map[string]bool)
	for _, item := range ids {
		if !seen[item] {
			seen[item] = true
			unique = append(unique, item)
		}
	}
	if len(unique) == 0 {
		return nil
	}
	if s.config != nil && len(unique) > s.config.Get().Limits.Bulk {
		return apperr.BadRequest("单次最多操作 " + strconv.Itoa(s.config.Get().Limits.Bulk) + " 首歌曲")
	}
	playlist, err := s.subsonicFindOwnPlaylist(userID, playlistID)
	if err != nil {
		return err
	}
	if playlist == nil {
		return apperr.NotFound("歌单不存在")
	}
	viewer := subsonicViewer{id: userID}
	for _, trackID := range unique {
		row, err := s.subsonicFindTrackForViewer(trackID)
		if err != nil {
			return err
		}
		if row == nil || !subsonicCanViewTrack(row, viewer) {
			return apperr.NotFound("音乐不存在")
		}
	}
	existing := make(map[string]bool)
	order, err := s.subsonicPlaylistItemOrder(playlistID, userID)
	if err != nil {
		return err
	}
	for _, trackID := range order {
		existing[trackID] = true
	}
	fresh := make([]string, 0, len(unique))
	for _, trackID := range unique {
		if !existing[trackID] {
			fresh = append(fresh, trackID)
		}
	}
	if len(fresh) == 0 {
		return nil
	}
	limit := 2000
	if s.config != nil {
		limit = s.config.Get().Limits.Music.PlaylistTracks
	}
	current, err := s.subsonicPlaylistTrackCount(playlistID)
	if err != nil {
		return err
	}
	if current+len(fresh) > limit {
		return apperr.BadRequest("单个歌单最多 " + strconv.Itoa(limit) + " 首歌曲")
	}
	var minSort sql.NullInt64
	if err := s.db.SQL.QueryRowContext(context.Background(),
		"SELECT MIN(sort_order) FROM music_playlist_item WHERE playlist_id = ?", playlistID).Scan(&minSort); err != nil {
		return err
	}
	base := int64(1024)
	if minSort.Valid {
		base = minSort.Int64
	}
	added := 0
	for i, trackID := range fresh {
		sortOrder := base - int64(len(fresh)-i)*1024
		res, err := s.db.SQL.ExecContext(context.Background(),
			`INSERT OR IGNORE INTO music_playlist_item (playlist_id, track_id, sort_order)
			 VALUES (?, ?, ?)`, playlistID, trackID, sortOrder)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			added++
		}
	}
	if added > 0 {
		_, _ = s.db.SQL.ExecContext(context.Background(),
			"UPDATE music_playlist SET updated_at = ? WHERE id = ?", timeutil.NowMs(), playlistID)
		s.musicPublishPlaylists(userID)
	}
	return nil
}

func (s *serverState) subsonicRemovePlaylistTracks(userID, playlistID string, trackIDs []string) error {
	if len(trackIDs) == 0 {
		return nil
	}
	playlist, err := s.subsonicFindOwnPlaylist(userID, playlistID)
	if err != nil {
		return err
	}
	if playlist == nil {
		return apperr.NotFound("歌单不存在")
	}
	removed := int64(0)
	for _, trackID := range trackIDs {
		res, err := s.db.SQL.ExecContext(context.Background(),
			"DELETE FROM music_playlist_item WHERE playlist_id = ? AND track_id = ?", playlistID, trackID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			removed += n
		}
	}
	if removed > 0 {
		_, _ = s.db.SQL.ExecContext(context.Background(),
			"UPDATE music_playlist SET updated_at = ? WHERE id = ?", timeutil.NowMs(), playlistID)
		s.musicPublishPlaylists(userID)
	}
	return nil
}

func (s *serverState) subsonicCreatePlaylist(userID, name, visibility string) (*subsonicPlaylistRow, error) {
	name = strings.TrimSpace(name)
	if runes := []rune(name); len(runes) > 100 {
		name = string(runes[:100])
	}
	if name == "" {
		return nil, apperr.BadRequest("歌单名称不能为空")
	}
	if visibility != "public" && visibility != "private" {
		return nil, apperr.BadRequest("歌单可见性不正确")
	}
	limit := 500
	if s.config != nil {
		limit = s.config.Get().Limits.Music.Playlists
	}
	var count int
	if err := s.db.SQL.QueryRowContext(context.Background(),
		"SELECT COUNT(*) FROM music_playlist WHERE user_id = ?", userID).Scan(&count); err != nil {
		return nil, err
	}
	if count >= limit {
		return nil, apperr.BadRequest("歌单数量已达上限（" + strconv.Itoa(limit) + " 个）")
	}
	var maxSort int64
	if err := s.db.SQL.QueryRowContext(context.Background(),
		"SELECT COALESCE(MAX(sort_order), 0) FROM music_playlist WHERE user_id = ? AND deleted_at IS NULL", userID).Scan(&maxSort); err != nil {
		return nil, err
	}
	now := timeutil.NowMs()
	row := &subsonicPlaylistRow{
		ID:         id.New(),
		UserID:     userID,
		Name:       name,
		Visibility: visibility,
		SortOrder:  maxSort + 1024,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	_, err := s.db.SQL.ExecContext(context.Background(),
		`INSERT INTO music_playlist (id, user_id, name, visibility, sort_order, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		row.ID, row.UserID, row.Name, row.Visibility, row.SortOrder, row.CreatedAt, row.UpdatedAt)
	if err != nil {
		return nil, err
	}
	s.musicPublishPlaylists(userID)
	return row, nil
}

func (s *serverState) subsonicUpdatePlaylist(userID, playlistID, name string, visibility *string) error {
	row, err := s.subsonicFindOwnPlaylist(userID, playlistID)
	if err != nil {
		return err
	}
	if row == nil {
		return apperr.NotFound("歌单不存在")
	}
	sets := make([]string, 0, 3)
	args := make([]any, 0, 4)
	if name != "" {
		name = strings.TrimSpace(name)
		if runes := []rune(name); len(runes) > 100 {
			name = string(runes[:100])
		}
		if name == "" {
			return apperr.BadRequest("歌单名称不能为空")
		}
		sets = append(sets, "name = ?")
		args = append(args, name)
	}
	if visibility != nil {
		if *visibility != "public" && *visibility != "private" {
			return apperr.BadRequest("歌单可见性不正确")
		}
		sets = append(sets, "visibility = ?")
		args = append(args, *visibility)
	}
	if len(sets) == 0 {
		return nil
	}
	sets = append(sets, "updated_at = ?")
	args = append(args, timeutil.NowMs(), playlistID, userID)
	if _, err = s.db.SQL.ExecContext(context.Background(),
		"UPDATE music_playlist SET "+strings.Join(sets, ", ")+" WHERE id = ? AND user_id = ? AND deleted_at IS NULL",
		args...); err != nil {
		return err
	}
	s.musicPublishPlaylists(userID)
	if name != "" && name != row.Name {
		s.sharePublish(userID)
	}
	return nil
}

func (s *serverState) subsonicRemovePlaylist(userID, playlistID string) error {
	row, err := s.subsonicFindOwnPlaylist(userID, playlistID)
	if err != nil {
		return err
	}
	if row == nil {
		return apperr.NotFound("歌单不存在")
	}
	now := timeutil.NowMs()
	if _, err = s.db.SQL.ExecContext(context.Background(),
		`UPDATE music_playlist SET deleted_at = ?, updated_at = ?
		 WHERE user_id = ? AND id = ? AND deleted_at IS NULL`, now, now, userID, playlistID); err != nil {
		return err
	}
	s.musicRevokeSharesForTarget(context.Background(), s.db.SQL, userID, "playlist", playlistID, now)
	s.musicPublishPlaylists(userID)
	return nil
}

/* ---------------------------------- favorites ------------------------------- */

func (s *serverState) subsonicSetFavorite(userID, trackID string, favorite bool) error {
	viewer := subsonicViewer{id: userID}
	row, err := s.subsonicFindTrackForViewer(trackID)
	if err != nil {
		return err
	}
	if row == nil || !subsonicCanViewTrack(row, viewer) {
		return apperr.NotFound("音乐不存在")
	}
	if favorite {
		var exists int
		_ = s.db.SQL.QueryRowContext(context.Background(),
			"SELECT COUNT(*) FROM music_favorite WHERE user_id = ? AND track_id = ?", userID, trackID).Scan(&exists)
		if exists == 0 {
			limit := 2000
			if s.config != nil {
				limit = s.config.Get().Limits.Music.Favorites
			}
			var count int
			if err := s.db.SQL.QueryRowContext(context.Background(),
				"SELECT COUNT(*) FROM music_favorite WHERE user_id = ?", userID).Scan(&count); err != nil {
				return err
			}
			if count+1 > limit {
				return apperr.BadRequest("收藏最多 " + strconv.Itoa(limit) + " 首歌曲")
			}
		}
		if _, err = s.db.SQL.ExecContext(context.Background(),
			`INSERT INTO music_favorite (user_id, track_id, created_at)
			 VALUES (?, ?, ?) ON CONFLICT (user_id, track_id) DO NOTHING`,
			userID, trackID, timeutil.NowMs()); err != nil {
			return err
		}
		s.musicPublishFavorite(userID, []string{trackID}, true)
		return nil
	}
	if _, err = s.db.SQL.ExecContext(context.Background(),
		"DELETE FROM music_favorite WHERE user_id = ? AND track_id = ?", userID, trackID); err != nil {
		return err
	}
	s.musicPublishFavorite(userID, []string{trackID}, false)
	return nil
}

func (s *serverState) subsonicCollectTrackIDs(params *subsonicParams, viewer subsonicViewer) ([]string, error) {
	ids := make([]string, 0)
	seen := make(map[string]bool)
	add := func(value string) {
		if !seen[value] {
			seen[value] = true
			ids = append(ids, value)
		}
	}
	for _, raw := range params.getAll("id") {
		if trackID, ok := subsonicParseTrackID(raw); ok {
			add(trackID)
		}
	}
	for _, raw := range params.getAll("albumId") {
		parsed, ok := subsonicParseAlbumID(raw)
		if !ok {
			continue
		}
		artist, album := parsed.artist, parsed.album
		rows, err := s.subsonicListTracks(viewer.id, subsonicTrackQuery{
			includeAll: viewer.includeAll,
			artist:     &artist,
			album:      &album,
			limit:      200,
		})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			add(row.ID)
		}
	}
	for _, raw := range params.getAll("artistId") {
		artist, ok := subsonicParseArtistID(raw)
		if !ok {
			continue
		}
		value := artist
		rows, err := s.subsonicListTracks(viewer.id, subsonicTrackQuery{
			includeAll: viewer.includeAll,
			artist:     &value,
			limit:      200,
		})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			add(row.ID)
		}
	}
	return ids, nil
}

/* ----------------------------------- lyrics --------------------------------- */

type subsonicLyricLine struct {
	start    int
	value    string
	hasStart bool
}

type subsonicParsedLyrics struct {
	synced bool
	lines  []subsonicLyricLine
}

var (
	subsonicLRCStamp    = regexp.MustCompile(`\[([0-9]{1,2}):([0-9]{2})(?:[.:]([0-9]{1,3}))?\]`)
	subsonicLRCOffset   = regexp.MustCompile(`(?i)\[offset:\s*([+-]?[0-9]+)\s*\]`)
	subsonicLRCMetadata = regexp.MustCompile(`(?i)^\[[a-z]+:.*\]$`)
)

func subsonicLRCMillis(minutes, seconds, fraction string) int {
	frac := fraction
	if frac == "" {
		frac = "0"
	}
	for len(frac) < 3 {
		frac += "0"
	}
	if len(frac) > 3 {
		frac = frac[:3]
	}
	ms, _ := strconv.Atoi(frac)
	minuteValue, _ := strconv.Atoi(minutes)
	secondValue, _ := strconv.Atoi(seconds)
	return minuteValue*60000 + secondValue*1000 + ms
}

func subsonicParseLyrics(raw string) subsonicParsedLyrics {
	offset := 0
	if match := subsonicLRCOffset.FindStringSubmatch(raw); match != nil {
		if value, err := strconv.Atoi(match[1]); err == nil {
			offset = value
		}
	}
	groups := make(map[int][]string)
	order := make([]int, 0)
	for _, line := range strings.Split(raw, "\n") {
		matches := subsonicLRCStamp.FindAllStringSubmatch(line, -1)
		stamps := make([]int, 0, len(matches))
		for _, match := range matches {
			stamps = append(stamps, subsonicLRCMillis(match[1], match[2], match[3]))
		}
		text := strings.TrimSpace(subsonicLRCStamp.ReplaceAllString(line, ""))
		if text == "" || len(stamps) == 0 {
			continue
		}
		for _, stamp := range stamps {
			start := stamp + offset
			if start < 0 {
				start = 0
			}
			if _, exists := groups[start]; !exists {
				order = append(order, start)
			}
			groups[start] = append(groups[start], text)
		}
	}
	if len(order) > 0 {
		sort.Ints(order)
		lines := make([]subsonicLyricLine, 0, len(order))
		for _, start := range order {
			lines = append(lines, subsonicLyricLine{
				start:    start,
				hasStart: true,
				value:    strings.Join(groups[start], "\n"),
			})
		}
		return subsonicParsedLyrics{synced: true, lines: lines}
	}
	lines := make([]subsonicLyricLine, 0)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || subsonicLRCMetadata.MatchString(line) {
			continue
		}
		lines = append(lines, subsonicLyricLine{value: line})
	}
	return subsonicParsedLyrics{synced: false, lines: lines}
}

/* ------------------------------- media helpers ------------------------------ */

var subsonicSafeAudioMime = map[string]bool{
	"audio/mpeg": true,
	"audio/flac": true,
	"audio/wav":  true,
	"audio/ogg":  true,
	"audio/mp4":  true,
	"audio/aac":  true,
	"audio/opus": true,
	"audio/webm": true,
}

func (s *serverState) subsonicStreamFile(c *gin.Context, session *subsonicSession, rawID string) (subsonicFile, error) {
	viewer := subsonicViewerOf(session)
	row, err := s.subsonicRequireTrack(viewer, rawID)
	if err != nil {
		return subsonicFile{}, err
	}
	if !library.IsBlobHash(row.Path) {
		return subsonicFile{}, apperr.NotFound("音频不存在")
	}
	mime := strings.ToLower(s.subsonicBlobMime(row.Path))
	if !subsonicSafeAudioMime[mime] {
		mime = "application/octet-stream"
	}
	downloadName := subsonicDisplayTitle(row.Title) + "." + subsonicSuffixOf(mime)
	return subsonicFile{
		path:         s.paths.BlobPath(row.Path),
		mime:         mime,
		downloadName: downloadName,
	}, nil
}

func (s *serverState) subsonicCoverTrackForID(viewer subsonicViewer, rawID string) (*subsonicTrackRow, error) {
	if _, ok := subsonicParseTrackID(rawID); ok {
		return s.subsonicRequireTrack(viewer, rawID)
	}
	if album, ok := subsonicParseAlbumID(rawID); ok {
		artist, albumName := album.artist, album.album
		rows, err := s.subsonicListTracks(viewer.id, subsonicTrackQuery{
			includeAll: viewer.includeAll,
			artist:     &artist,
			album:      &albumName,
			limit:      -1,
		})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if row.Cover != "" {
				return row, nil
			}
		}
		return nil, subsonicNotFoundErr("封面不存在")
	}
	if artist, ok := subsonicParseArtistID(rawID); ok {
		value := artist
		rows, err := s.subsonicListTracks(viewer.id, subsonicTrackQuery{
			includeAll: viewer.includeAll,
			artist:     &value,
			limit:      -1,
		})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if row.Cover != "" {
				return row, nil
			}
		}
		return nil, subsonicNotFoundErr("封面不存在")
	}
	if _, ok := subsonicParsePlaylistID(rawID); ok {
		row, err := s.subsonicRequirePlaylist(viewer, rawID)
		if err != nil {
			return nil, err
		}
		tracks, err := s.subsonicPlaylistTracksForViewer(viewer, row)
		if err != nil {
			return nil, err
		}
		for _, track := range tracks {
			if track.Cover != "" {
				return track, nil
			}
		}
		return nil, subsonicNotFoundErr("封面不存在")
	}
	return nil, subsonicNotFoundErr("封面不存在")
}

func (s *serverState) subsonicCoverFileForTrack(c *gin.Context, row *subsonicTrackRow) (subsonicFile, error) {
	if row == nil || row.Cover == "" || !library.IsBlobHash(row.Cover) {
		return subsonicFile{}, apperr.NotFound("封面不存在")
	}
	return subsonicFile{
		path: s.paths.BlobPath(row.Cover),
		mime: s.lib.BlobMime(c.Request.Context(), row.Cover),
	}, nil
}

func (s *serverState) subsonicCoverFile(c *gin.Context, session *subsonicSession, rawID string) (subsonicFile, error) {
	row, err := s.subsonicCoverTrackForID(subsonicViewerOf(session), rawID)
	if err != nil {
		return subsonicFile{}, err
	}
	return s.subsonicCoverFileForTrack(c, row)
}

func (s *serverState) subsonicCoverFileAnon(c *gin.Context, rawID string) (subsonicFile, error) {
	row, err := s.subsonicCoverTrackForID(subsonicViewer{id: "", includeAll: false}, rawID)
	if err != nil {
		return subsonicFile{}, err
	}
	return s.subsonicCoverFileForTrack(c, row)
}

func openFileForServing(path string) (*os.File, error) {
	return os.Open(path)
}

func isNotFoundFileError(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrInvalid) || strings.Contains(strings.ToLower(err.Error()), "not a directory")
}

/* --------------------------------- dispatch --------------------------------- */

func (s *serverState) subsonicDispatch(c *gin.Context, session *subsonicSession, method, rawMethod string, params *subsonicParams) (map[string]any, error) {
	switch method {
	case "ping":
		return map[string]any{}, nil
	case "getlicense":
		return map[string]any{
			"license": map[string]any{"valid": true, "email": "", "licenseExpires": ""},
		}, nil
	case "getmusicfolders":
		return map[string]any{
			"musicFolders": map[string]any{
				"musicFolder": []any{map[string]any{"id": subsonicROOT_ID, "name": "音乐库"}},
			},
		}, nil
	case "getartists":
		return s.subsonicGetArtists(session)
	case "getindexes":
		return s.subsonicGetIndexes(session)
	case "getartist":
		return s.subsonicGetArtist(session, params)
	case "getalbum":
		return s.subsonicGetAlbum(session, params)
	case "getalbumlist":
		return s.subsonicGetAlbumList(session, params, false)
	case "getalbumlist2":
		return s.subsonicGetAlbumList(session, params, true)
	case "getmusicdirectory":
		return s.subsonicGetMusicDirectory(session, params)
	case "getsong":
		return s.subsonicGetSong(session, params)
	case "search":
		return s.subsonicSearch(session, params, "search")
	case "search2":
		return s.subsonicSearch(session, params, "search2")
	case "search3":
		return s.subsonicSearch(session, params, "search3")
	case "getrandomsongs":
		return s.subsonicGetRandomSongs(session, params)
	case "getstarred":
		return s.subsonicGetStarred(session, "starred")
	case "getstarred2":
		return s.subsonicGetStarred(session, "starred2")
	case "star":
		return s.subsonicSetStar(session, params, true)
	case "unstar":
		return s.subsonicSetStar(session, params, false)
	case "setrating":
		return map[string]any{}, nil
	case "scrobble":
		return map[string]any{}, nil
	case "getplaylists":
		return s.subsonicGetPlaylists(session)
	case "getplaylist":
		return s.subsonicGetPlaylist(session, params)
	case "createplaylist":
		return s.subsonicCreatePlaylistHandler(session, params)
	case "updateplaylist":
		return s.subsonicUpdatePlaylistHandler(session, params)
	case "deleteplaylist":
		return s.subsonicDeletePlaylist(session, params)
	case "getlyrics":
		return s.subsonicGetLyrics(session, params)
	case "getlyricsbysongid":
		return s.subsonicGetLyricsBySongID(session, params)
	case "getscanstatus":
		return s.subsonicGetScanStatus(session)
	case "startscan":
		return s.subsonicGetScanStatus(session)
	case "getgenres":
		return map[string]any{"genres": map[string]any{"genre": []any{}}}, nil
	case "getsongsbygenre":
		return map[string]any{"songsByGenre": map[string]any{"song": []any{}}}, nil
	case "getnowplaying":
		return map[string]any{"nowPlaying": map[string]any{"entry": []any{}}}, nil
	case "getplayqueue":
		return map[string]any{"playQueue": map[string]any{"entry": []any{}, "current": "", "position": 0}}, nil
	case "saveplayqueue":
		return map[string]any{}, nil
	case "getbookmarks":
		return map[string]any{"bookmarks": map[string]any{"bookmark": []any{}}}, nil
	case "createbookmark", "deletebookmark":
		return map[string]any{}, nil
	case "getuser":
		return s.subsonicGetUser(session), nil
	case "getusers":
		user := s.subsonicGetUser(session)["user"]
		return map[string]any{"users": map[string]any{"user": []any{user}}}, nil
	case "getopensubsonicextensions":
		return map[string]any{
			"openSubsonicExtensions": []any{
				map[string]any{"name": "songLyrics", "versions": []any{1}},
			},
		}, nil
	case "getartistinfo", "getartistinfo2":
		key := "artistInfo"
		if method == "getartistinfo2" {
			key = "artistInfo2"
		}
		return map[string]any{
			key: map[string]any{
				"biography":      "",
				"musicBrainzId":  "",
				"lastFmUrl":      "",
				"smallImageUrl":  "",
				"mediumImageUrl": "",
				"largeImageUrl":  "",
				"similarArtist":  []any{},
			},
		}, nil
	case "getalbuminfo", "getalbuminfo2":
		key := "albumInfo"
		if method == "getalbuminfo2" {
			key = "albumInfo"
		}
		return map[string]any{
			key: map[string]any{
				"notes":          "",
				"musicBrainzId":  "",
				"lastFmUrl":      "",
				"smallImageUrl":  "",
				"mediumImageUrl": "",
				"largeImageUrl":  "",
			},
		}, nil
	case "getsimilarsongs":
		return map[string]any{"similarSongs": map[string]any{"song": []any{}}}, nil
	case "getsimilarsongs2":
		return map[string]any{"similarSongs2": map[string]any{"song": []any{}}}, nil
	case "gettopsongs":
		return map[string]any{"topSongs": map[string]any{"song": []any{}}}, nil
	case "getpodcasts":
		return map[string]any{"podcasts": map[string]any{"channel": []any{}}}, nil
	case "getnewestpodcasts":
		return map[string]any{"newestPodcasts": map[string]any{"episode": []any{}}}, nil
	case "getinternetradiostations":
		return map[string]any{"internetRadioStations": map[string]any{"internetRadioStation": []any{}}}, nil
	case "getchatmessages":
		return map[string]any{"chatMessages": map[string]any{"chatMessage": []any{}}}, nil
	case "getvideos":
		return map[string]any{"videos": map[string]any{"video": []any{}}}, nil
	case "getcaptions":
		return map[string]any{"captions": map[string]any{"caption": []any{}}}, nil
	case "getshares":
		return map[string]any{"shares": map[string]any{"share": []any{}}}, nil
	case "createshare", "updateshare", "deleteshare", "gettranscodedecision":
		return map[string]any{}, nil
	case "jukeboxcontrol":
		return map[string]any{
			"jukeboxStatus": map[string]any{
				"currentIndex": -1,
				"playing":      false,
				"gain":         1,
				"position":     0,
			},
		}, nil
	}
	return nil, subsonicNewError(subsonicErrorGeneric, "Unknown method: "+rawMethod)
}

func (s *serverState) subsonicGetArtists(session *subsonicSession) (map[string]any, error) {
	viewer := subsonicViewerOf(session)
	favorites, err := s.subsonicFavoriteInfo(viewer)
	if err != nil {
		return nil, err
	}
	rows, err := s.subsonicListArtists(viewer.id, viewer.includeAll, "", "", false)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"artists": map[string]any{
			"ignoredArticles": "",
			"index":           s.subsonicIndexGroups(rows, favorites),
		},
	}, nil
}

func (s *serverState) subsonicGetIndexes(session *subsonicSession) (map[string]any, error) {
	viewer := subsonicViewerOf(session)
	favorites, err := s.subsonicFavoriteInfo(viewer)
	if err != nil {
		return nil, err
	}
	rows, err := s.subsonicListArtists(viewer.id, viewer.includeAll, "", "", false)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"indexes": map[string]any{
			"ignoredArticles": "",
			"index":           s.subsonicIndexGroups(rows, favorites),
		},
	}, nil
}

func (s *serverState) subsonicGetArtist(session *subsonicSession, params *subsonicParams) (map[string]any, error) {
	raw, ok := params.get("id")
	if !ok || raw == "" {
		return nil, subsonicMissingParam("id")
	}
	artist, ok := subsonicParseArtistID(raw)
	if !ok {
		return nil, subsonicNotFoundErr("艺人不存在")
	}
	viewer := subsonicViewerOf(session)
	row, err := s.subsonicFindArtist(viewer.id, viewer.includeAll, artist)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, subsonicNotFoundErr("艺人不存在")
	}
	favorites, err := s.subsonicFavoriteInfo(viewer)
	if err != nil {
		return nil, err
	}
	albums, err := s.subsonicListAlbums(viewer.id, viewer.includeAll, "", artist, "", true, false, false, "newest", 10000, 0)
	if err != nil {
		return nil, err
	}
	albumList := make([]any, 0, len(albums))
	for _, album := range albums {
		albumList = append(albumList, s.subsonicAlbumPayload(album, favorites))
	}
	payload := s.subsonicArtistPayload(row, favorites)
	payload["album"] = albumList
	return map[string]any{"artist": payload}, nil
}

func (s *serverState) subsonicGetAlbum(session *subsonicSession, params *subsonicParams) (map[string]any, error) {
	raw, ok := params.get("id")
	if !ok || raw == "" {
		return nil, subsonicMissingParam("id")
	}
	parsed, ok := subsonicParseAlbumID(raw)
	if !ok {
		return nil, subsonicNotFoundErr("专辑不存在")
	}
	viewer := subsonicViewerOf(session)
	row, err := s.subsonicFindAlbum(viewer.id, viewer.includeAll, parsed.artist, parsed.album)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, subsonicNotFoundErr("专辑不存在")
	}
	favorites, err := s.subsonicFavoriteInfo(viewer)
	if err != nil {
		return nil, err
	}
	artist, album := parsed.artist, parsed.album
	tracks, err := s.subsonicListTracks(viewer.id, subsonicTrackQuery{
		includeAll: viewer.includeAll,
		artist:     &artist,
		album:      &album,
		limit:      -1,
		order:      "album",
	})
	if err != nil {
		return nil, err
	}
	songs := make([]any, 0, len(tracks))
	for _, track := range tracks {
		songs = append(songs, s.subsonicSongPayload(track, favorites))
	}
	payload := s.subsonicAlbumPayload(row, favorites)
	payload["song"] = songs
	return map[string]any{"album": payload}, nil
}

func subsonicAlbumSortOf(typeValue string) (sortKey string, starredOnly, empty bool) {
	switch typeValue {
	case "alphabeticalByName":
		return "alphabeticalByName", false, false
	case "alphabeticalByArtist":
		return "alphabeticalByArtist", false, false
	case "random":
		return "random", false, false
	case "starred":
		return "starred", true, false
	case "frequent":
		return "frequent", false, false
	case "highest":
		return "highest", false, false
	case "byYear", "byGenre":
		return "newest", false, true
	default:
		return "newest", false, false
	}
}

func (s *serverState) subsonicGetAlbumList(session *subsonicSession, params *subsonicParams, second bool) (map[string]any, error) {
	viewer := subsonicViewerOf(session)
	typeValue := params.getOrEmpty("type")
	sortKey, starredOnly, empty := subsonicAlbumSortOf(typeValue)
	key := "albumList"
	if second {
		key = "albumList2"
	}
	if empty {
		return map[string]any{key: map[string]any{"album": []any{}}}, nil
	}
	size := params.intValue("size", 10, 1, 500)
	offset := params.intValue("offset", 0, 0, 100000)
	rows, err := s.subsonicListAlbums(viewer.id, viewer.includeAll, "", "", "", false, false, starredOnly, sortKey, size, offset)
	if err != nil {
		return nil, err
	}
	favorites, err := s.subsonicFavoriteInfo(viewer)
	if err != nil {
		return nil, err
	}
	albums := make([]any, 0, len(rows))
	for _, row := range rows {
		if second {
			albums = append(albums, s.subsonicAlbumPayload(row, favorites))
		} else {
			albums = append(albums, s.subsonicAlbumChildPayload(row, subsonicROOT_ID, favorites))
		}
	}
	return map[string]any{key: map[string]any{"album": albums}}, nil
}

func (s *serverState) subsonicGetMusicDirectory(session *subsonicSession, params *subsonicParams) (map[string]any, error) {
	raw := subsonicROOT_ID
	if value, ok := params.get("id"); ok {
		raw = value
	}
	viewer := subsonicViewerOf(session)
	favorites, err := s.subsonicFavoriteInfo(viewer)
	if err != nil {
		return nil, err
	}
	if raw == subsonicROOT_ID || raw == "1" || raw == "" {
		artists, err := s.subsonicListArtists(viewer.id, viewer.includeAll, "", "", false)
		if err != nil {
			return nil, err
		}
		children := make([]any, 0, len(artists))
		for _, row := range artists {
			children = append(children, s.subsonicArtistChildPayload(row, subsonicROOT_ID))
		}
		return map[string]any{
			"directory": map[string]any{
				"id":    subsonicROOT_ID,
				"name":  "音乐库",
				"child": children,
			},
		}, nil
	}
	if artist, ok := subsonicParseArtistID(raw); ok {
		row, err := s.subsonicFindArtist(viewer.id, viewer.includeAll, artist)
		if err != nil {
			return nil, err
		}
		if row == nil {
			return nil, subsonicNotFoundErr("艺人不存在")
		}
		albums, err := s.subsonicListAlbums(viewer.id, viewer.includeAll, "", artist, "", true, false, false, "newest", 10000, 0)
		if err != nil {
			return nil, err
		}
		children := make([]any, 0, len(albums))
		for _, album := range albums {
			children = append(children, s.subsonicAlbumChildPayload(album, subsonicArtistID(artist), favorites))
		}
		return map[string]any{
			"directory": map[string]any{
				"id":     subsonicArtistID(artist),
				"parent": subsonicROOT_ID,
				"name":   subsonicDisplayArtist(artist),
				"child":  children,
			},
		}, nil
	}
	if album, ok := subsonicParseAlbumID(raw); ok {
		row, err := s.subsonicFindAlbum(viewer.id, viewer.includeAll, album.artist, album.album)
		if err != nil {
			return nil, err
		}
		if row == nil {
			return nil, subsonicNotFoundErr("专辑不存在")
		}
		artist, albumName := album.artist, album.album
		tracks, err := s.subsonicListTracks(viewer.id, subsonicTrackQuery{
			includeAll: viewer.includeAll,
			artist:     &artist,
			album:      &albumName,
			limit:      -1,
			order:      "album",
		})
		if err != nil {
			return nil, err
		}
		children := make([]any, 0, len(tracks))
		for _, track := range tracks {
			children = append(children, s.subsonicSongPayload(track, favorites))
		}
		return map[string]any{
			"directory": map[string]any{
				"id":     subsonicAlbumID(album.artist, album.album),
				"parent": subsonicArtistID(album.artist),
				"name":   subsonicDisplayAlbum(album.album),
				"child":  children,
			},
		}, nil
	}
	return nil, subsonicNotFoundErr("目录不存在")
}

func (s *serverState) subsonicGetSong(session *subsonicSession, params *subsonicParams) (map[string]any, error) {
	raw, ok := params.get("id")
	if !ok || raw == "" {
		return nil, subsonicMissingParam("id")
	}
	viewer := subsonicViewerOf(session)
	track, err := s.subsonicRequireTrack(viewer, raw)
	if err != nil {
		return nil, err
	}
	favorites, err := s.subsonicFavoriteInfo(viewer)
	if err != nil {
		return nil, err
	}
	return map[string]any{"song": s.subsonicSongPayload(track, favorites)}, nil
}

func (s *serverState) subsonicSearch(session *subsonicSession, params *subsonicParams, shape string) (map[string]any, error) {
	viewer := subsonicViewerOf(session)
	query := strings.TrimSpace(params.getOrEmpty("query"))
	key := "searchResult"
	if shape == "search2" {
		key = "searchResult2"
	} else if shape == "search3" {
		key = "searchResult3"
	}
	if query == "" {
		return map[string]any{
			key: map[string]any{"artist": []any{}, "album": []any{}, "song": []any{}},
		}, nil
	}
	songCount := params.intValue("songCount", 20, 0, 500)
	songOffset := params.intValue("songOffset", 0, 0, 100000)
	albumCount := params.intValue("albumCount", 20, 0, 500)
	albumOffset := params.intValue("albumOffset", 0, 0, 100000)
	artistCount := params.intValue("artistCount", 20, 0, 500)
	artistOffset := params.intValue("artistOffset", 0, 0, 100000)

	favorites, err := s.subsonicFavoriteInfo(viewer)
	if err != nil {
		return nil, err
	}
	var tracks []*subsonicTrackRow
	if songCount > 0 {
		tracks, err = s.subsonicListTracks(viewer.id, subsonicTrackQuery{
			includeAll: viewer.includeAll,
			q:          query,
			limit:      songCount,
			offset:     songOffset,
		})
		if err != nil {
			return nil, err
		}
	}
	var albums []*subsonicAlbumRow
	if albumCount > 0 {
		albums, err = s.subsonicListAlbums(viewer.id, viewer.includeAll, query, "", "", false, false, false, "alphabeticalByName", albumCount, albumOffset)
		if err != nil {
			return nil, err
		}
	}
	var artists []*subsonicArtistRow
	if artistCount > 0 {
		allArtists, err := s.subsonicListArtists(viewer.id, viewer.includeAll, query, "", false)
		if err != nil {
			return nil, err
		}
		if artistOffset < len(allArtists) {
			end := artistOffset + artistCount
			if end > len(allArtists) {
				end = len(allArtists)
			}
			artists = allArtists[artistOffset:end]
		}
	}
	artistPayloads := make([]any, 0, len(artists))
	for _, row := range artists {
		artistPayloads = append(artistPayloads, s.subsonicArtistPayload(row, favorites))
	}
	albumPayloads := make([]any, 0, len(albums))
	for _, row := range albums {
		albumPayloads = append(albumPayloads, s.subsonicAlbumPayload(row, favorites))
	}
	songPayloads := make([]any, 0, len(tracks))
	for _, row := range tracks {
		songPayloads = append(songPayloads, s.subsonicSongPayload(row, favorites))
	}
	return map[string]any{
		key: map[string]any{
			"artist": artistPayloads,
			"album":  albumPayloads,
			"song":   songPayloads,
		},
	}, nil
}

func (s *serverState) subsonicGetRandomSongs(session *subsonicSession, params *subsonicParams) (map[string]any, error) {
	viewer := subsonicViewerOf(session)
	size := params.intValue("size", 10, 1, 500)
	favorites, err := s.subsonicFavoriteInfo(viewer)
	if err != nil {
		return nil, err
	}
	tracks, err := s.subsonicListTracks(viewer.id, subsonicTrackQuery{
		includeAll: viewer.includeAll,
		limit:      size,
		random:     true,
	})
	if err != nil {
		return nil, err
	}
	songs := make([]any, 0, len(tracks))
	for _, track := range tracks {
		songs = append(songs, s.subsonicSongPayload(track, favorites))
	}
	return map[string]any{"randomSongs": map[string]any{"song": songs}}, nil
}

func (s *serverState) subsonicGetStarred(session *subsonicSession, key string) (map[string]any, error) {
	viewer := subsonicViewerOf(session)
	favorites, err := s.subsonicFavoriteInfo(viewer)
	if err != nil {
		return nil, err
	}
	tracks, err := s.subsonicListTracks(viewer.id, subsonicTrackQuery{
		includeAll:    viewer.includeAll,
		favoritesOnly: true,
		limit:         -1,
	})
	if err != nil {
		return nil, err
	}
	albums, err := s.subsonicListAlbums(viewer.id, viewer.includeAll, "", "", "", false, false, true, "starred", 500, 0)
	if err != nil {
		return nil, err
	}
	allArtists, err := s.subsonicListArtists(viewer.id, viewer.includeAll, "", "", false)
	if err != nil {
		return nil, err
	}
	artists := make([]*subsonicArtistRow, 0)
	for _, row := range allArtists {
		if _, ok := favorites.artists[row.Artist]; ok {
			artists = append(artists, row)
		}
	}
	artistPayloads := make([]any, 0, len(artists))
	for _, row := range artists {
		artistPayloads = append(artistPayloads, s.subsonicArtistPayload(row, favorites))
	}
	albumPayloads := make([]any, 0, len(albums))
	for _, row := range albums {
		albumPayloads = append(albumPayloads, s.subsonicAlbumPayload(row, favorites))
	}
	songPayloads := make([]any, 0, len(tracks))
	for _, row := range tracks {
		songPayloads = append(songPayloads, s.subsonicSongPayload(row, favorites))
	}
	return map[string]any{
		key: map[string]any{
			"artist": artistPayloads,
			"album":  albumPayloads,
			"song":   songPayloads,
		},
	}, nil
}

func (s *serverState) subsonicSetStar(session *subsonicSession, params *subsonicParams, favorite bool) (map[string]any, error) {
	viewer := subsonicViewerOf(session)
	ids, err := s.subsonicCollectTrackIDs(params, viewer)
	if err != nil {
		return nil, err
	}
	for _, trackID := range ids {
		_ = s.subsonicSetFavorite(viewer.id, trackID, favorite)
	}
	return map[string]any{}, nil
}

func (s *serverState) subsonicGetPlaylists(session *subsonicSession) (map[string]any, error) {
	viewer := subsonicViewerOf(session)
	rows, err := s.subsonicListOwnPlaylists(viewer.id)
	if err != nil {
		return nil, err
	}
	playlists := make([]any, 0, len(rows))
	for _, row := range rows {
		payload, err := s.subsonicPlaylistPayload(row)
		if err != nil {
			return nil, err
		}
		playlists = append(playlists, payload)
	}
	return map[string]any{"playlists": map[string]any{"playlist": playlists}}, nil
}

func (s *serverState) subsonicGetPlaylist(session *subsonicSession, params *subsonicParams) (map[string]any, error) {
	raw, ok := params.get("id")
	if !ok || raw == "" {
		return nil, subsonicMissingParam("id")
	}
	viewer := subsonicViewerOf(session)
	row, err := s.subsonicRequirePlaylist(viewer, raw)
	if err != nil {
		return nil, err
	}
	tracks, err := s.subsonicPlaylistTracksForViewer(viewer, row)
	if err != nil {
		return nil, err
	}
	favorites, err := s.subsonicFavoriteInfo(viewer)
	if err != nil {
		return nil, err
	}
	playlist, err := s.subsonicPlaylistDetail(row, tracks, favorites)
	if err != nil {
		return nil, err
	}
	return map[string]any{"playlist": playlist}, nil
}

func (s *serverState) subsonicCreatePlaylistHandler(session *subsonicSession, params *subsonicParams) (map[string]any, error) {
	viewer := subsonicViewerOf(session)
	existingRaw, hasExisting := params.get("playlistId")
	name := strings.TrimSpace(params.getOrEmpty("name"))
	visibility := "private"
	if params.boolValue("public", false) {
		visibility = "public"
	}
	songIDs := make([]string, 0)
	for _, raw := range params.getAll("songId") {
		if trackID, ok := subsonicParseTrackID(raw); ok {
			songIDs = append(songIDs, trackID)
		}
	}

	var playlist *subsonicPlaylistRow
	if hasExisting && existingRaw != "" {
		row, err := s.subsonicRequirePlaylist(viewer, existingRaw)
		if err != nil {
			return nil, err
		}
		if row.UserID != viewer.id {
			return nil, subsonicNotFoundErr("歌单不存在")
		}
		if name != "" || params.has("public") {
			var visPtr *string
			if params.has("public") {
				visPtr = &visibility
			}
			if err := s.subsonicUpdatePlaylist(viewer.id, row.ID, name, visPtr); err != nil {
				return nil, err
			}
		}
		if len(songIDs) > 0 {
			if err := s.subsonicAddPlaylistTracks(viewer.id, row.ID, songIDs); err != nil {
				return nil, err
			}
		}
		refreshed, err := s.subsonicFindPlaylistByID(row.ID)
		if err != nil {
			return nil, err
		}
		if refreshed == nil {
			return nil, subsonicNotFoundErr("歌单不存在")
		}
		playlist = refreshed
	} else {
		if name == "" {
			return nil, subsonicMissingParam("name")
		}
		created, err := s.subsonicCreatePlaylist(viewer.id, name, visibility)
		if err != nil {
			return nil, err
		}
		if len(songIDs) > 0 {
			if err := s.subsonicAddPlaylistTracks(viewer.id, created.ID, songIDs); err != nil {
				return nil, err
			}
		}
		refreshed, err := s.subsonicFindPlaylistByID(created.ID)
		if err != nil {
			return nil, err
		}
		if refreshed == nil {
			return nil, subsonicNotFoundErr("歌单不存在")
		}
		playlist = refreshed
	}

	tracks, err := s.subsonicListPlaylistTracks(playlist.ID, viewer.id)
	if err != nil {
		return nil, err
	}
	favorites, err := s.subsonicFavoriteInfo(viewer)
	if err != nil {
		return nil, err
	}
	detail, err := s.subsonicPlaylistDetail(playlist, tracks, favorites)
	if err != nil {
		return nil, err
	}
	return map[string]any{"playlist": detail}, nil
}

func (s *serverState) subsonicUpdatePlaylistHandler(session *subsonicSession, params *subsonicParams) (map[string]any, error) {
	viewer := subsonicViewerOf(session)
	raw, ok := params.get("playlistId")
	if !ok || raw == "" {
		return nil, subsonicMissingParam("playlistId")
	}
	row, err := s.subsonicRequirePlaylist(viewer, raw)
	if err != nil {
		return nil, err
	}
	if row.UserID != viewer.id {
		return nil, subsonicNotFoundErr("歌单不存在")
	}
	name := strings.TrimSpace(params.getOrEmpty("name"))
	var visPtr *string
	if params.has("public") {
		vis := "private"
		if params.boolValue("public", false) {
			vis = "public"
		}
		visPtr = &vis
	}
	if name != "" || visPtr != nil {
		if err := s.subsonicUpdatePlaylist(viewer.id, row.ID, name, visPtr); err != nil {
			return nil, err
		}
	}
	add := make([]string, 0)
	for _, rawItem := range params.getAll("songIdToAdd") {
		if trackID, ok := subsonicParseTrackID(rawItem); ok {
			add = append(add, trackID)
		}
	}
	if len(add) > 0 {
		if err := s.subsonicAddPlaylistTracks(viewer.id, row.ID, add); err != nil {
			return nil, err
		}
	}
	removeIndexes := make([]int, 0)
	for _, rawItem := range params.getAll("songIndexToRemove") {
		value, err := strconv.Atoi(strings.TrimSpace(rawItem))
		if err == nil && value >= 0 {
			removeIndexes = append(removeIndexes, value)
		}
	}
	if len(removeIndexes) > 0 {
		sort.Sort(sort.Reverse(sort.IntSlice(removeIndexes)))
		order, err := s.subsonicPlaylistItemOrder(row.ID, viewer.id)
		if err != nil {
			return nil, err
		}
		removeIDs := make([]string, 0)
		seen := make(map[string]bool)
		for _, index := range removeIndexes {
			if index < len(order) {
				trackID := order[index]
				if trackID != "" && !seen[trackID] {
					seen[trackID] = true
					removeIDs = append(removeIDs, trackID)
				}
			}
		}
		if len(removeIDs) > 0 {
			if err := s.subsonicRemovePlaylistTracks(viewer.id, row.ID, removeIDs); err != nil {
				return nil, err
			}
		}
	}
	return map[string]any{}, nil
}

func (s *serverState) subsonicDeletePlaylist(session *subsonicSession, params *subsonicParams) (map[string]any, error) {
	raw, ok := params.get("id")
	if !ok || raw == "" {
		return nil, subsonicMissingParam("id")
	}
	viewer := subsonicViewerOf(session)
	row, err := s.subsonicRequirePlaylist(viewer, raw)
	if err != nil {
		return nil, err
	}
	if row.UserID != viewer.id {
		return nil, subsonicNotFoundErr("歌单不存在")
	}
	if err := s.subsonicRemovePlaylist(viewer.id, row.ID); err != nil {
		return nil, err
	}
	return map[string]any{}, nil
}

func (s *serverState) subsonicGetLyrics(session *subsonicSession, params *subsonicParams) (map[string]any, error) {
	viewer := subsonicViewerOf(session)
	var row *subsonicTrackRow
	rawID, hasID := params.get("id")
	if hasID && rawID != "" {
		var err error
		row, err = s.subsonicRequireTrack(viewer, rawID)
		if err != nil {
			return nil, err
		}
	} else {
		artist := params.getOrEmpty("artist")
		title := params.getOrEmpty("title")
		if artist == "" || title == "" {
			return nil, subsonicMissingParam("id or artist and title")
		}
		query := subsonicTrackQuery{includeAll: viewer.includeAll, limit: 200}
		if artist != "" {
			query.artist = &artist
		}
		if artist == "" && title != "" {
			query.q = title
		}
		rows, err := s.subsonicListTracks(viewer.id, query)
		if err != nil {
			return nil, err
		}
		for _, item := range rows {
			if title == "" || strings.EqualFold(item.Title, title) {
				row = item
				break
			}
		}
	}
	if row == nil || strings.TrimSpace(row.Lyrics) == "" {
		return nil, subsonicNotFoundErr("歌词不存在")
	}
	return map[string]any{
		"lyrics": map[string]any{
			"artist": subsonicDisplayArtist(row.Artist),
			"title":  subsonicDisplayTitle(row.Title),
			"value":  row.Lyrics,
		},
	}, nil
}

func (s *serverState) subsonicGetLyricsBySongID(session *subsonicSession, params *subsonicParams) (map[string]any, error) {
	viewer := subsonicViewerOf(session)
	raw, ok := params.get("id")
	if !ok || raw == "" {
		return nil, subsonicMissingParam("id")
	}
	row, err := s.subsonicRequireTrack(viewer, raw)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(row.Lyrics) == "" {
		return nil, subsonicNotFoundErr("歌词不存在")
	}
	parsed := subsonicParseLyrics(row.Lyrics)
	lines := make([]any, 0, len(parsed.lines))
	for _, line := range parsed.lines {
		item := map[string]any{"value": line.value}
		if parsed.synced {
			item["start"] = line.start
		}
		lines = append(lines, item)
	}
	return map[string]any{
		"lyricsList": map[string]any{
			"structuredLyrics": []any{
				map[string]any{
					"displayArtist": subsonicDisplayArtist(row.Artist),
					"displayTitle":  subsonicDisplayTitle(row.Title),
					"lang":          "und",
					"synced":        parsed.synced,
					"line":          lines,
				},
			},
		},
	}, nil
}

func (s *serverState) subsonicGetScanStatus(session *subsonicSession) (map[string]any, error) {
	viewer := subsonicViewerOf(session)
	count, err := s.subsonicCountTracks(viewer.id, viewer.includeAll)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"scanStatus": map[string]any{
			"scanning": false,
			"count":    count,
		},
	}, nil
}

func (s *serverState) subsonicGetUser(session *subsonicSession) map[string]any {
	admin := session.row.IsSuperadmin == 1 || session.row.Role == "admin"
	return map[string]any{
		"user": map[string]any{
			"username":            session.username,
			"email":               "",
			"scrobblingEnabled":   false,
			"adminRole":           admin,
			"settingsRole":        admin,
			"downloadRole":        true,
			"uploadRole":          true,
			"playlistRole":        true,
			"coverArtRole":        true,
			"commentRole":         false,
			"podcastRole":         false,
			"shareRole":           false,
			"videoConversionRole": false,
			"avatarVersion":       0,
		},
	}
}
