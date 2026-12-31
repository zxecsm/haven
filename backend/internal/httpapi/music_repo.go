package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/zxecsm/haven/backend/internal/utils/batch"
)

type musicTrackRow struct {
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
	TitleSort     string
	ArtistSort    string
	AlbumSort     string
	CreatedAt     int64
	UpdatedAt     int64
	DeletedAt     sql.NullInt64
	OwnerName     string
	OwnerUsername string
	Favorite      int64
}

type musicPlaylistRow struct {
	ID            string
	UserID        string
	Name          string
	Visibility    string
	SortOrder     int64
	CreatedAt     int64
	UpdatedAt     int64
	DeletedAt     sql.NullInt64
	OwnerName     string
	OwnerUsername string
	FavoriteCount int64
	Favorite      int64
	TrackCount    int64
	FirstTrackID  sql.NullString
	Cover         string
}

type musicPlaybackRow struct {
	UserID     string
	TrackID    sql.NullString
	Queue      string
	Position   float64
	Playing    int64
	Repeat     string
	Shuffle    int64
	DeviceID   string
	DeviceName string
	UpdatedAt  int64
}

type musicPlaylistItemRow struct {
	TrackID   string
	SortOrder int64
}

type musicPlaybackCursor struct {
	CreatedAt  int64
	TitleSort  string
	ArtistSort string
	AlbumSort  string
	ID         string
}

type musicPublicPlaylistCursor struct {
	Favorite      int64
	FavoriteCount int64
	UpdatedAt     int64
	ID            string
}

type musicOwnPlaylistCursor struct {
	SortOrder int64
	CreatedAt int64
	ID        string
}

type musicFavoritePlaylistCursor struct {
	UpdatedAt int64
	ID        string
}

type musicTrackQuery struct {
	OwnerID       string
	IncludeAll    bool
	FavoritesOnly bool
	VideosOnly    bool
	Q             string
	Artist        string
	HasArtist     bool
	Album         string
	HasAlbum      bool
	Sort          string
	Limit         int
	Offset        int
	HasLimit      bool
}

type musicQuerier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type musicDB struct {
	q musicQuerier
}

type musicRowScanner interface {
	Scan(dest ...any) error
}

const (
	musicTrackRawColumns = `id, user_id, title, artist, album, duration, path, cover, video_path, video_size, lyrics, visibility, size, title_sort, artist_sort, album_sort, created_at, updated_at, deleted_at`
	musicTrackColumns    = `t.id, t.user_id, t.title, t.artist, t.album, t.duration, t.path, t.cover, t.video_path, t.video_size, t.lyrics, t.visibility, t.size, t.title_sort, t.artist_sort, t.album_sort, t.created_at, t.updated_at, t.deleted_at`
)

const musicTrackSelectSQL = `SELECT ` + musicTrackColumns + `,
	COALESCE(NULLIF(u.display_name, ''), u.username) AS owner_name,
	u.username AS owner_username,
	EXISTS(
		SELECT 1 FROM music_favorite f
		WHERE f.track_id = t.id AND f.user_id = ?
	) AS favorite
	FROM music_track t
	JOIN user u ON u.id = t.user_id`

const musicPlaylistColumns = `p.id, p.user_id, p.name, p.visibility, p.sort_order, p.created_at, p.updated_at, p.deleted_at`

const musicPlaylistSelectSQL = `SELECT ` + musicPlaylistColumns + `,
	COALESCE(NULLIF(u.display_name, ''), u.username) AS owner_name,
	u.username AS owner_username,
	(
		SELECT COUNT(*) FROM music_playlist_favorite pf
		WHERE pf.playlist_id = p.id
	) AS favorite_count,
	EXISTS(
		SELECT 1 FROM music_playlist_favorite pf
		WHERE pf.playlist_id = p.id AND pf.user_id = ?
	) AS favorite,
	(
		SELECT COUNT(*) FROM music_playlist_item i
		JOIN music_track t ON t.id = i.track_id
		WHERE i.playlist_id = p.id AND t.deleted_at IS NULL AND (t.visibility = 'public' OR t.user_id = ?)
	) AS track_count,
	(
		SELECT t.id
		FROM music_playlist_item i
		JOIN music_track t ON t.id = i.track_id
		WHERE i.playlist_id = p.id AND t.deleted_at IS NULL AND (t.visibility = 'public' OR t.user_id = ?)
		ORDER BY i.sort_order, t.created_at, t.id
		LIMIT 1
	) AS first_track_id,
	(
		SELECT t.cover
		FROM music_playlist_item i
		JOIN music_track t ON t.id = i.track_id
		WHERE i.playlist_id = p.id AND t.deleted_at IS NULL AND (t.visibility = 'public' OR t.user_id = ?)
		ORDER BY i.sort_order, t.created_at, t.id
		LIMIT 1
	) AS cover
	FROM music_playlist p
	JOIN user u ON u.id = p.user_id`

const musicPlaylistRawSelect = `SELECT p.id, p.user_id, p.name, p.visibility, p.sort_order, p.created_at, p.updated_at, p.deleted_at,
	'', '', 0, 0, 0, NULL, '' FROM music_playlist p`

func (s *serverState) musicDB() *musicDB {
	return &musicDB{q: s.db.SQL}
}

func musicScanTrackRaw(sc musicRowScanner) (*musicTrackRow, error) {
	var row musicTrackRow
	err := sc.Scan(
		&row.ID, &row.UserID, &row.Title, &row.Artist, &row.Album, &row.Duration,
		&row.Path, &row.Cover, &row.VideoPath, &row.VideoSize, &row.Lyrics,
		&row.Visibility, &row.Size, &row.TitleSort, &row.ArtistSort, &row.AlbumSort,
		&row.CreatedAt, &row.UpdatedAt, &row.DeletedAt,
	)
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func musicScanTrackWithOwner(sc musicRowScanner) (*musicTrackRow, error) {
	var row musicTrackRow
	err := sc.Scan(
		&row.ID, &row.UserID, &row.Title, &row.Artist, &row.Album, &row.Duration,
		&row.Path, &row.Cover, &row.VideoPath, &row.VideoSize, &row.Lyrics,
		&row.Visibility, &row.Size, &row.TitleSort, &row.ArtistSort, &row.AlbumSort,
		&row.CreatedAt, &row.UpdatedAt, &row.DeletedAt,
		&row.OwnerName, &row.OwnerUsername, &row.Favorite,
	)
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func musicScanPlaylist(sc musicRowScanner) (*musicPlaylistRow, error) {
	var row musicPlaylistRow
	var cover sql.NullString
	err := sc.Scan(
		&row.ID, &row.UserID, &row.Name, &row.Visibility, &row.SortOrder,
		&row.CreatedAt, &row.UpdatedAt, &row.DeletedAt,
		&row.OwnerName, &row.OwnerUsername, &row.FavoriteCount, &row.Favorite,
		&row.TrackCount, &row.FirstTrackID, &cover,
	)
	if err != nil {
		return nil, err
	}
	if cover.Valid {
		row.Cover = cover.String
	}
	return &row, nil
}

func musicScanPlayback(sc musicRowScanner) (*musicPlaybackRow, error) {
	var row musicPlaybackRow
	err := sc.Scan(
		&row.UserID, &row.TrackID, &row.Queue, &row.Position, &row.Playing,
		&row.Repeat, &row.Shuffle, &row.DeviceID, &row.DeviceName, &row.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func musicEscapeLike(input string) string {
	var b strings.Builder
	b.Grow(len(input))
	for _, r := range input {
		if r == '\\' || r == '%' || r == '_' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func musicSearchPattern(q string) string {
	return "%" + musicEscapeLike(strings.TrimSpace(q)) + "%"
}

func musicTrackConditions(viewerID string, options musicTrackQuery) (string, []any) {
	clauses := []string{"t.deleted_at IS NULL"}
	params := make([]any, 0)

	if options.OwnerID != "" {
		clauses = append(clauses, "t.user_id = ?")
		params = append(params, options.OwnerID)
	}
	if !options.IncludeAll {
		clauses = append(clauses, "(t.visibility = 'public' OR t.user_id = ?)")
		params = append(params, viewerID)
	}
	if options.FavoritesOnly {
		clauses = append(clauses, "EXISTS(SELECT 1 FROM music_favorite mf WHERE mf.track_id = t.id AND mf.user_id = ?)")
		params = append(params, viewerID)
	}
	if options.VideosOnly {
		clauses = append(clauses, "t.video_path <> ''")
	}
	if options.HasArtist {
		clauses = append(clauses, "t.artist = ?")
		params = append(params, options.Artist)
	}
	if options.HasAlbum {
		clauses = append(clauses, "t.album = ?")
		params = append(params, options.Album)
	}
	if strings.TrimSpace(options.Q) != "" {
		for _, token := range searchQueryTokens(options.Q) {
			pattern := "%" + searchEscapeLike(token) + "%"
			clauses = append(clauses, `(
				t.title LIKE ? ESCAPE '\'
				OR t.artist LIKE ? ESCAPE '\'
				OR t.album LIKE ? ESCAPE '\'
				OR COALESCE(NULLIF(u.display_name, ''), u.username) LIKE ? ESCAPE '\'
			)`)
			params = append(params, pattern, pattern, pattern, pattern)
		}
	}
	return "WHERE " + strings.Join(clauses, " AND "), params
}

// musicTrackRelevance 判断是否使用相关度排序：有搜索词且未显式选择其它排序。
func musicTrackRelevance(options musicTrackQuery) bool {
	return strings.TrimSpace(options.Q) != "" && (options.Sort == "" || options.Sort == "recent")
}

func musicTrackOrder(options musicTrackQuery) (string, []any) {
	if musicTrackRelevance(options) {
		score, args := searchSQLScore([]searchSQLField{
			{Expr: "t.title", Weight: 15},
			{Expr: "t.artist", Weight: 6},
			{Expr: "t.album", Weight: 6},
			{Expr: "COALESCE(NULLIF(u.display_name, ''), u.username)", Weight: 2},
		}, searchQueryTokens(options.Q))
		return "ORDER BY " + score + " DESC, t.created_at DESC, t.id DESC", args
	}
	switch options.Sort {
	case "title":
		return "ORDER BY t.title_sort ASC, t.id ASC", nil
	case "artist":
		return "ORDER BY t.artist_sort ASC, t.title_sort ASC, t.id ASC", nil
	case "album":
		return "ORDER BY t.album_sort ASC, t.title_sort ASC, t.id ASC", nil
	default:
		return "ORDER BY t.created_at DESC, t.id DESC", nil
	}
}

func (m *musicDB) musicListTracks(ctx context.Context, viewerID string, options musicTrackQuery) ([]*musicTrackRow, error) {
	where, params := musicTrackConditions(viewerID, options)
	orderSQL, orderArgs := musicTrackOrder(options)
	query := musicTrackSelectSQL + " " + where + " " + orderSQL
	args := make([]any, 0, len(params)+len(orderArgs)+3)
	args = append(args, viewerID)
	args = append(args, params...)
	args = append(args, orderArgs...)
	if options.HasLimit {
		limit := options.Limit
		if limit < 0 {
			limit = 0
		}
		offset := options.Offset
		if offset < 0 {
			offset = 0
		}
		query += " LIMIT ? OFFSET ?"
		args = append(args, limit, offset)
	}
	rows, err := m.q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*musicTrackRow, 0)
	for rows.Next() {
		row, scanErr := musicScanTrackWithOwner(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (m *musicDB) musicListTracksAfter(ctx context.Context, viewerID string, options musicTrackQuery, cursor musicPlaybackCursor, limit int) ([]*musicTrackRow, error) {
	where, params := musicTrackConditions(viewerID, options)
	sortName := options.Sort
	if sortName == "" {
		sortName = "recent"
	}
	var predicate string
	var cursorParams []any
	switch sortName {
	case "title":
		predicate = "(t.title_sort, t.id) > (?, ?)"
		cursorParams = []any{cursor.TitleSort, cursor.ID}
	case "artist":
		predicate = "(t.artist_sort, t.title_sort, t.id) > (?, ?, ?)"
		cursorParams = []any{cursor.ArtistSort, cursor.TitleSort, cursor.ID}
	case "album":
		predicate = "(t.album_sort, t.title_sort, t.id) > (?, ?, ?)"
		cursorParams = []any{cursor.AlbumSort, cursor.TitleSort, cursor.ID}
	default:
		predicate = "(t.created_at, t.id) < (?, ?)"
		cursorParams = []any{cursor.CreatedAt, cursor.ID}
	}
	clause := where + " AND " + predicate
	orderSQL, orderArgs := musicTrackOrder(options)
	query := musicTrackSelectSQL + " " + clause + " " + orderSQL + " LIMIT ?"
	args := make([]any, 0, 2+len(params)+len(cursorParams)+len(orderArgs))
	args = append(args, viewerID)
	args = append(args, params...)
	args = append(args, cursorParams...)
	args = append(args, orderArgs...)
	args = append(args, limit)
	rows, err := m.q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*musicTrackRow, 0)
	for rows.Next() {
		row, scanErr := musicScanTrackWithOwner(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (m *musicDB) musicCountTracks(ctx context.Context, viewerID string, options musicTrackQuery) (int64, error) {
	where, params := musicTrackConditions(viewerID, options)
	var total int64
	err := m.q.QueryRowContext(ctx,
		`SELECT COUNT(*) AS total
		 FROM music_track t
		 JOIN user u ON u.id = t.user_id
		 `+where, params...).Scan(&total)
	return total, err
}

func (m *musicDB) musicFindTrack(ctx context.Context, id string) (*musicTrackRow, error) {
	row, err := musicScanTrackRaw(m.q.QueryRowContext(ctx,
		`SELECT `+musicTrackRawColumns+` FROM music_track WHERE id = ? AND deleted_at IS NULL`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return row, err
}

func (m *musicDB) musicFindAnyTrack(ctx context.Context, id string) (*musicTrackRow, error) {
	row, err := musicScanTrackRaw(m.q.QueryRowContext(ctx,
		`SELECT `+musicTrackRawColumns+` FROM music_track WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return row, err
}

func (m *musicDB) musicFindTrackForViewer(ctx context.Context, viewerID, id string) (*musicTrackRow, error) {
	row, err := musicScanTrackWithOwner(m.q.QueryRowContext(ctx,
		musicTrackSelectSQL+` WHERE t.id = ? AND t.deleted_at IS NULL`, viewerID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return row, err
}

func (m *musicDB) musicFindTracksForViewer(ctx context.Context, viewerID string, ids []string) ([]*musicTrackRow, error) {
	unique := musicUniqueStrings(ids)
	if len(unique) == 0 {
		return []*musicTrackRow{}, nil
	}
	out := make([]*musicTrackRow, 0, len(unique))
	for _, chunk := range batch.Chunk(unique, batch.InternalBatchSize) {
		placeholders := musicPlaceholders(len(chunk))
		args := make([]any, 0, len(chunk)+1)
		args = append(args, viewerID)
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := m.q.QueryContext(ctx,
			musicTrackSelectSQL+` WHERE t.id IN (`+placeholders+`) AND t.deleted_at IS NULL`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			row, scanErr := musicScanTrackWithOwner(rows)
			if scanErr != nil {
				rows.Close()
				return nil, scanErr
			}
			out = append(out, row)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return out, nil
}

func (m *musicDB) musicFindByOwnerAndPath(ctx context.Context, userID, path string) (*musicTrackRow, error) {
	row, err := musicScanTrackRaw(m.q.QueryRowContext(ctx,
		`SELECT `+musicTrackRawColumns+` FROM music_track
		 WHERE user_id = ? AND path = ? AND deleted_at IS NULL
		 ORDER BY created_at LIMIT 1`, userID, path))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return row, err
}

func (m *musicDB) musicFindAnyByOwnerAndPath(ctx context.Context, userID, path string) (*musicTrackRow, error) {
	row, err := musicScanTrackRaw(m.q.QueryRowContext(ctx,
		`SELECT `+musicTrackRawColumns+` FROM music_track
		 WHERE user_id = ? AND path = ?
		 ORDER BY created_at DESC, id DESC LIMIT 1`, userID, path))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return row, err
}

type musicCreateTrackInput struct {
	ID         string
	UserID     string
	Title      string
	Artist     string
	Album      string
	Duration   float64
	Path       string
	Cover      string
	VideoPath  string
	VideoSize  int64
	Lyrics     string
	Visibility string
	Size       int64
	TitleSort  string
	ArtistSort string
	AlbumSort  string
	Now        int64
}

func (m *musicDB) musicCreateTrack(ctx context.Context, input musicCreateTrackInput) error {
	_, err := m.q.ExecContext(ctx,
		`INSERT INTO music_track
		 (id, user_id, title, artist, album, duration, path, cover, video_path, video_size,
		  lyrics, visibility, size, title_sort, artist_sort, album_sort, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		input.ID, input.UserID, input.Title, input.Artist, input.Album, input.Duration,
		input.Path, input.Cover, input.VideoPath, input.VideoSize, input.Lyrics,
		input.Visibility, input.Size, input.TitleSort, input.ArtistSort, input.AlbumSort,
		input.Now, input.Now,
	)
	return err
}

type musicTrackPatch struct {
	Title      *string
	Artist     *string
	Album      *string
	Lyrics     *string
	Cover      *string
	Visibility *string
	TitleSort  *string
	ArtistSort *string
	AlbumSort  *string
}

func (m *musicDB) musicUpdateTrack(ctx context.Context, id string, patch musicTrackPatch, now int64) error {
	sets := make([]string, 0, 10)
	values := make([]any, 0, 12)
	add := func(column string, value *string) {
		if value == nil {
			return
		}
		sets = append(sets, column+" = ?")
		values = append(values, *value)
	}
	add("title", patch.Title)
	add("artist", patch.Artist)
	add("album", patch.Album)
	add("lyrics", patch.Lyrics)
	add("cover", patch.Cover)
	add("visibility", patch.Visibility)
	add("title_sort", patch.TitleSort)
	add("artist_sort", patch.ArtistSort)
	add("album_sort", patch.AlbumSort)
	sets = append(sets, "updated_at = ?")
	values = append(values, now)
	values = append(values, id)
	_, err := m.q.ExecContext(ctx, "UPDATE music_track SET "+strings.Join(sets, ", ")+" WHERE id = ?", values...)
	return err
}

func (m *musicDB) musicSetTrackVideo(ctx context.Context, id, path string, size int64, now int64) error {
	_, err := m.q.ExecContext(ctx,
		`UPDATE music_track SET video_path = ?, video_size = ?, updated_at = ? WHERE id = ?`,
		path, size, now, id)
	return err
}

func (m *musicDB) musicRemoveTrack(ctx context.Context, id string) (int64, error) {
	res, err := m.q.ExecContext(ctx, "DELETE FROM music_track WHERE id = ?", id)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (m *musicDB) musicSoftDeleteTrack(ctx context.Context, id string, now int64) (int64, error) {
	res, err := m.q.ExecContext(ctx,
		"UPDATE music_track SET deleted_at = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL",
		now, now, id)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (m *musicDB) musicRestoreTrack(ctx context.Context, id string, now int64) (int64, error) {
	res, err := m.q.ExecContext(ctx,
		"UPDATE music_track SET deleted_at = NULL, updated_at = ? WHERE id = ? AND deleted_at IS NOT NULL",
		now, id)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (m *musicDB) musicListTrashTracks(ctx context.Context, userID string, limit, offset int) ([]*musicTrackRow, int64, error) {
	rows, err := m.q.QueryContext(ctx,
		musicTrackSelectSQL+`
		 WHERE t.user_id = ? AND t.deleted_at IS NOT NULL
		 ORDER BY t.deleted_at DESC, t.id DESC
		 LIMIT ? OFFSET ?`,
		userID, userID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := make([]*musicTrackRow, 0)
	for rows.Next() {
		row, scanErr := musicScanTrackWithOwner(rows)
		if scanErr != nil {
			return nil, 0, scanErr
		}
		items = append(items, row)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	total, err := m.musicCountTrashTracks(ctx, userID)
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (m *musicDB) musicListTrashTracksAfter(ctx context.Context, userID string, deletedAt int64, id string, limit int) ([]*musicTrackRow, error) {
	rows, err := m.q.QueryContext(ctx,
		musicTrackSelectSQL+`
		 WHERE t.user_id = ? AND t.deleted_at IS NOT NULL
		   AND (t.deleted_at < ? OR (t.deleted_at = ? AND t.id < ?))
		 ORDER BY t.deleted_at DESC, t.id DESC
		 LIMIT ?`,
		userID, userID, deletedAt, deletedAt, id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]*musicTrackRow, 0)
	for rows.Next() {
		row, scanErr := musicScanTrackWithOwner(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		items = append(items, row)
	}
	return items, rows.Err()
}

func (m *musicDB) musicCountTrashTracks(ctx context.Context, userID string) (int64, error) {
	var total int64
	err := m.q.QueryRowContext(ctx,
		"SELECT COUNT(*) AS total FROM music_track WHERE user_id = ? AND deleted_at IS NOT NULL",
		userID).Scan(&total)
	return total, err
}

func (m *musicDB) musicEmptyTrackTrash(ctx context.Context, userID string) ([]*musicTrackRow, error) {
	tx, ok := m.q.(*sql.Tx)
	if ok {
		return m.musicEmptyTrackTrashWithTx(ctx, tx, userID)
	}
	rows, err := m.q.QueryContext(ctx,
		`SELECT `+musicTrackRawColumns+` FROM music_track WHERE user_id = ? AND deleted_at IS NOT NULL`,
		userID)
	if err != nil {
		return nil, err
	}
	items := make([]*musicTrackRow, 0)
	for rows.Next() {
		row, scanErr := musicScanTrackRaw(rows)
		if scanErr != nil {
			rows.Close()
			return nil, scanErr
		}
		items = append(items, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if len(items) > 0 {
		if _, err := m.q.ExecContext(ctx, "DELETE FROM music_track WHERE user_id = ? AND deleted_at IS NOT NULL", userID); err != nil {
			return nil, err
		}
	}
	return items, nil
}

func (m *musicDB) musicEmptyTrackTrashWithTx(ctx context.Context, tx *sql.Tx, userID string) ([]*musicTrackRow, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT `+musicTrackRawColumns+` FROM music_track WHERE user_id = ? AND deleted_at IS NOT NULL`,
		userID)
	if err != nil {
		return nil, err
	}
	items := make([]*musicTrackRow, 0)
	for rows.Next() {
		row, scanErr := musicScanTrackRaw(rows)
		if scanErr != nil {
			rows.Close()
			return nil, scanErr
		}
		items = append(items, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for _, item := range items {
		if _, err := tx.ExecContext(ctx, "DELETE FROM music_track WHERE id = ?", item.ID); err != nil {
			return nil, err
		}
	}
	return items, nil
}

func (m *musicDB) musicSetFavorite(ctx context.Context, userID, trackID string, favorite bool, now int64) error {
	if favorite {
		_, err := m.q.ExecContext(ctx,
			`INSERT INTO music_favorite (user_id, track_id, created_at)
			 VALUES (?, ?, ?)
			 ON CONFLICT (user_id, track_id) DO NOTHING`,
			userID, trackID, now)
		return err
	}
	_, err := m.q.ExecContext(ctx,
		"DELETE FROM music_favorite WHERE user_id = ? AND track_id = ?", userID, trackID)
	return err
}

func (m *musicDB) musicCountFavorites(ctx context.Context, userID string) (int64, error) {
	var total int64
	err := m.q.QueryRowContext(ctx,
		"SELECT COUNT(*) AS total FROM music_favorite WHERE user_id = ?", userID).Scan(&total)
	return total, err
}

func (m *musicDB) musicFavoriteTrackIDs(ctx context.Context, userID string, trackIDs []string) ([]string, error) {
	result := make([]string, 0, len(trackIDs))
	for _, chunk := range batch.Chunk(musicUniqueStrings(trackIDs), batch.InternalBatchSize) {
		if len(chunk) == 0 {
			continue
		}
		placeholders := musicPlaceholders(len(chunk))
		args := make([]any, 0, len(chunk)+1)
		args = append(args, userID)
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := m.q.QueryContext(ctx,
			`SELECT track_id FROM music_favorite WHERE user_id = ? AND track_id IN (`+placeholders+`)`,
			args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			result = append(result, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return result, nil
}

func (m *musicDB) musicCountTracksByOwner(ctx context.Context, userID string) (int64, error) {
	var total int64
	err := m.q.QueryRowContext(ctx,
		"SELECT COUNT(*) AS total FROM music_track WHERE user_id = ?", userID).Scan(&total)
	return total, err
}

/* --------------------------------- 歌单 --------------------------------- */

func (m *musicDB) musicListPlaylists(ctx context.Context, userID string, limit, offset int) ([]*musicPlaylistRow, error) {
	query := musicPlaylistSelectSQL + `
		WHERE p.user_id = ? AND p.deleted_at IS NULL
		ORDER BY p.sort_order, p.created_at, p.id`
	args := []any{userID, userID, userID, userID, userID}
	if limit >= 0 {
		query += " LIMIT ? OFFSET ?"
		args = append(args, limit, offset)
	}
	rows, err := m.q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*musicPlaylistRow, 0)
	for rows.Next() {
		row, scanErr := musicScanPlaylist(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (m *musicDB) musicListPlaylistsAfter(ctx context.Context, userID string, cur musicOwnPlaylistCursor, limit int) ([]*musicPlaylistRow, error) {
	rows, err := m.q.QueryContext(ctx,
		musicPlaylistSelectSQL+`
		 WHERE p.user_id = ? AND p.deleted_at IS NULL
		   AND (
		     p.sort_order > ?
		     OR (p.sort_order = ? AND p.created_at > ?)
		     OR (p.sort_order = ? AND p.created_at = ? AND p.id > ?)
		   )
		 ORDER BY p.sort_order, p.created_at, p.id
		 LIMIT ?`,
		userID, userID, userID, userID, userID,
		cur.SortOrder, cur.SortOrder, cur.CreatedAt,
		cur.SortOrder, cur.CreatedAt, cur.ID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*musicPlaylistRow, 0)
	for rows.Next() {
		row, scanErr := musicScanPlaylist(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (m *musicDB) musicCountActivePlaylists(ctx context.Context, userID string) (int64, error) {
	var total int64
	err := m.q.QueryRowContext(ctx,
		"SELECT COUNT(*) AS total FROM music_playlist WHERE user_id = ? AND deleted_at IS NULL",
		userID).Scan(&total)
	return total, err
}

func (m *musicDB) musicFindPlaylist(ctx context.Context, userID, id string) (*musicPlaylistRow, error) {
	row, err := musicScanPlaylist(m.q.QueryRowContext(ctx,
		musicPlaylistRawSelect+" WHERE p.user_id = ? AND p.id = ? AND p.deleted_at IS NULL",
		userID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return row, err
}

func (m *musicDB) musicFindPlaylistByID(ctx context.Context, id string) (*musicPlaylistRow, error) {
	row, err := musicScanPlaylist(m.q.QueryRowContext(ctx,
		musicPlaylistRawSelect+" WHERE p.id = ? AND p.deleted_at IS NULL", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return row, err
}

func (m *musicDB) musicFindAnyPlaylistByID(ctx context.Context, id string) (*musicPlaylistRow, error) {
	row, err := musicScanPlaylist(m.q.QueryRowContext(ctx,
		musicPlaylistRawSelect+" WHERE p.id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return row, err
}

func musicPublicPlaylistConditions(viewerID, q string) (string, []any) {
	where := []string{"p.visibility = 'public'", "p.user_id <> ?", "p.deleted_at IS NULL"}
	params := []any{viewerID}
	if strings.TrimSpace(q) != "" {
		pattern := musicSearchPattern(q)
		where = append(where, `(
			p.name LIKE ? ESCAPE '\'
			OR COALESCE(NULLIF(u.display_name, ''), u.username) LIKE ? ESCAPE '\'
		)`)
		params = append(params, pattern, pattern)
	}
	return strings.Join(where, " AND "), params
}

func musicFavoritePlaylistConditions(viewerID, q string) (string, []any) {
	where := []string{
		"p.visibility = 'public'",
		"p.user_id <> ?",
		"p.deleted_at IS NULL",
		"EXISTS (SELECT 1 FROM music_playlist_favorite pf WHERE pf.playlist_id = p.id AND pf.user_id = ?)",
	}
	params := []any{viewerID, viewerID}
	if strings.TrimSpace(q) != "" {
		pattern := musicSearchPattern(q)
		where = append(where, `(
			p.name LIKE ? ESCAPE '\'
			OR COALESCE(NULLIF(u.display_name, ''), u.username) LIKE ? ESCAPE '\'
		)`)
		params = append(params, pattern, pattern)
	}
	return strings.Join(where, " AND "), params
}

func (m *musicDB) musicListPublicPlaylists(ctx context.Context, viewerID, q string, limit, offset int) ([]*musicPlaylistRow, error) {
	where, params := musicPublicPlaylistConditions(viewerID, q)
	query := musicPlaylistSelectSQL + " WHERE " + where + " ORDER BY favorite DESC, favorite_count DESC, p.updated_at DESC, p.id DESC"
	args := make([]any, 0, 4+len(params)+2)
	args = append(args, viewerID, viewerID, viewerID, viewerID)
	args = append(args, params...)
	if limit >= 0 {
		query += " LIMIT ? OFFSET ?"
		args = append(args, limit, offset)
	}
	rows, err := m.q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*musicPlaylistRow, 0)
	for rows.Next() {
		row, scanErr := musicScanPlaylist(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (m *musicDB) musicCountPublicPlaylists(ctx context.Context, viewerID, q string) (int64, error) {
	where, params := musicPublicPlaylistConditions(viewerID, q)
	var total int64
	err := m.q.QueryRowContext(ctx,
		`SELECT COUNT(*) AS total
		 FROM music_playlist p
		 JOIN user u ON u.id = p.user_id
		 WHERE `+where, params...).Scan(&total)
	return total, err
}

func (m *musicDB) musicListPublicPlaylistsAfter(ctx context.Context, viewerID, q string, cur musicPublicPlaylistCursor, limit int) ([]*musicPlaylistRow, error) {
	where, params := musicPublicPlaylistConditions(viewerID, q)
	predicate := `(
		(CASE WHEN EXISTS(
			SELECT 1 FROM music_playlist_favorite pf
			WHERE pf.playlist_id = p.id AND pf.user_id = ?
		) THEN 1 ELSE 0 END),
		(SELECT COUNT(*) FROM music_playlist_favorite pc WHERE pc.playlist_id = p.id),
		p.updated_at,
		p.id
	) < (?, ?, ?, ?)`
	query := musicPlaylistSelectSQL + " WHERE " + where + " AND " + predicate +
		" ORDER BY favorite DESC, favorite_count DESC, p.updated_at DESC, p.id DESC LIMIT ?"
	args := make([]any, 0, 4+len(params)+6)
	args = append(args, viewerID, viewerID, viewerID, viewerID)
	args = append(args, params...)
	args = append(args, viewerID, cur.Favorite, cur.FavoriteCount, cur.UpdatedAt, cur.ID, limit)
	rows, err := m.q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*musicPlaylistRow, 0)
	for rows.Next() {
		row, scanErr := musicScanPlaylist(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (m *musicDB) musicListFavoritePlaylists(ctx context.Context, viewerID, q string, limit, offset int) ([]*musicPlaylistRow, error) {
	where, params := musicFavoritePlaylistConditions(viewerID, q)
	query := musicPlaylistSelectSQL + " WHERE " + where + " ORDER BY p.updated_at DESC, p.id DESC"
	args := make([]any, 0, 4+len(params)+2)
	args = append(args, viewerID, viewerID, viewerID, viewerID)
	args = append(args, params...)
	if limit >= 0 {
		query += " LIMIT ? OFFSET ?"
		args = append(args, limit, offset)
	}
	rows, err := m.q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*musicPlaylistRow, 0)
	for rows.Next() {
		row, scanErr := musicScanPlaylist(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (m *musicDB) musicListFavoritePlaylistsAfter(ctx context.Context, viewerID, q string, cur musicFavoritePlaylistCursor, limit int) ([]*musicPlaylistRow, error) {
	where, params := musicFavoritePlaylistConditions(viewerID, q)
	query := musicPlaylistSelectSQL + " WHERE " + where +
		" AND (p.updated_at < ? OR (p.updated_at = ? AND p.id < ?))" +
		" ORDER BY p.updated_at DESC, p.id DESC LIMIT ?"
	args := make([]any, 0, 4+len(params)+4)
	args = append(args, viewerID, viewerID, viewerID, viewerID)
	args = append(args, params...)
	args = append(args, cur.UpdatedAt, cur.UpdatedAt, cur.ID, limit)
	rows, err := m.q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*musicPlaylistRow, 0)
	for rows.Next() {
		row, scanErr := musicScanPlaylist(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (m *musicDB) musicCountFavoritePlaylists(ctx context.Context, viewerID, q string) (int64, error) {
	where, params := musicFavoritePlaylistConditions(viewerID, q)
	var total int64
	err := m.q.QueryRowContext(ctx,
		`SELECT COUNT(*) AS total
		 FROM music_playlist p
		 JOIN user u ON u.id = p.user_id
		 WHERE `+where, params...).Scan(&total)
	return total, err
}

func (m *musicDB) musicCreatePlaylist(ctx context.Context, id, userID, name, visibility string, sortOrder, now int64) (*musicPlaylistRow, error) {
	_, err := m.q.ExecContext(ctx,
		`INSERT INTO music_playlist (id, user_id, name, visibility, sort_order, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, userID, name, visibility, sortOrder, now, now)
	if err != nil {
		return nil, err
	}
	return m.musicFindPlaylistByID(ctx, id)
}

type musicPlaylistPatch struct {
	Name       *string
	Visibility *string
	SortOrder  *int64
}

func (m *musicDB) musicUpdatePlaylist(ctx context.Context, id string, patch musicPlaylistPatch, now int64) error {
	sets := make([]string, 0, 4)
	values := make([]any, 0, 5)
	if patch.Name != nil {
		sets = append(sets, "name = ?")
		values = append(values, *patch.Name)
	}
	if patch.Visibility != nil {
		sets = append(sets, "visibility = ?")
		values = append(values, *patch.Visibility)
	}
	if patch.SortOrder != nil {
		sets = append(sets, "sort_order = ?")
		values = append(values, *patch.SortOrder)
	}
	sets = append(sets, "updated_at = ?")
	values = append(values, now)
	values = append(values, id)
	_, err := m.q.ExecContext(ctx, "UPDATE music_playlist SET "+strings.Join(sets, ", ")+" WHERE id = ?", values...)
	return err
}

func (m *musicDB) musicRemovePlaylist(ctx context.Context, userID, id string) (int64, error) {
	res, err := m.q.ExecContext(ctx, "DELETE FROM music_playlist WHERE user_id = ? AND id = ?", userID, id)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (m *musicDB) musicTouchPlaylist(ctx context.Context, id string, now int64) error {
	_, err := m.q.ExecContext(ctx, "UPDATE music_playlist SET updated_at = ? WHERE id = ?", now, id)
	return err
}

func (m *musicDB) musicSoftDeletePlaylist(ctx context.Context, userID, id string, now int64) (int64, error) {
	res, err := m.q.ExecContext(ctx,
		"UPDATE music_playlist SET deleted_at = ?, updated_at = ? WHERE user_id = ? AND id = ? AND deleted_at IS NULL",
		now, now, userID, id)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (m *musicDB) musicRestorePlaylist(ctx context.Context, userID, id string, now int64) (int64, error) {
	res, err := m.q.ExecContext(ctx,
		"UPDATE music_playlist SET deleted_at = NULL, updated_at = ? WHERE user_id = ? AND id = ? AND deleted_at IS NOT NULL",
		now, userID, id)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (m *musicDB) musicListTrashPlaylists(ctx context.Context, userID string, limit, offset int) ([]*musicPlaylistRow, int64, error) {
	rows, err := m.q.QueryContext(ctx,
		musicPlaylistSelectSQL+`
		 WHERE p.user_id = ? AND p.deleted_at IS NOT NULL
		 ORDER BY p.deleted_at DESC, p.id DESC
		 LIMIT ? OFFSET ?`,
		userID, userID, userID, userID, userID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := make([]*musicPlaylistRow, 0)
	for rows.Next() {
		row, scanErr := musicScanPlaylist(rows)
		if scanErr != nil {
			return nil, 0, scanErr
		}
		items = append(items, row)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	total, err := m.musicCountTrashPlaylists(ctx, userID)
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (m *musicDB) musicListTrashPlaylistsAfter(ctx context.Context, userID string, deletedAt int64, id string, limit int) ([]*musicPlaylistRow, error) {
	rows, err := m.q.QueryContext(ctx,
		musicPlaylistSelectSQL+`
		 WHERE p.user_id = ? AND p.deleted_at IS NOT NULL
		   AND (p.deleted_at < ? OR (p.deleted_at = ? AND p.id < ?))
		 ORDER BY p.deleted_at DESC, p.id DESC
		 LIMIT ?`,
		userID, userID, userID, userID, userID, deletedAt, deletedAt, id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*musicPlaylistRow, 0)
	for rows.Next() {
		row, scanErr := musicScanPlaylist(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (m *musicDB) musicCountTrashPlaylists(ctx context.Context, userID string) (int64, error) {
	var total int64
	err := m.q.QueryRowContext(ctx,
		"SELECT COUNT(*) AS total FROM music_playlist WHERE user_id = ? AND deleted_at IS NOT NULL",
		userID).Scan(&total)
	return total, err
}

func (m *musicDB) musicEmptyPlaylistTrash(ctx context.Context, userID string) ([]*musicPlaylistRow, error) {
	rows, err := m.q.QueryContext(ctx,
		`SELECT `+musicPlaylistRawColumns()+` FROM music_playlist p WHERE p.user_id = ? AND p.deleted_at IS NOT NULL`,
		userID)
	if err != nil {
		return nil, err
	}
	items := make([]*musicPlaylistRow, 0)
	for rows.Next() {
		row, scanErr := musicScanPlaylist(rows)
		if scanErr != nil {
			rows.Close()
			return nil, scanErr
		}
		items = append(items, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if len(items) > 0 {
		if _, err := m.q.ExecContext(ctx,
			"DELETE FROM music_playlist WHERE user_id = ? AND deleted_at IS NOT NULL", userID); err != nil {
			return nil, err
		}
	}
	return items, nil
}

func musicPlaylistRawColumns() string {
	return musicPlaylistColumns + `, '', '', 0, 0, 0, NULL, ''`
}

func (m *musicDB) musicCountPlaylists(ctx context.Context, userID string) (int64, error) {
	var total int64
	err := m.q.QueryRowContext(ctx,
		"SELECT COUNT(*) AS total FROM music_playlist WHERE user_id = ?", userID).Scan(&total)
	return total, err
}

func (m *musicDB) musicMaxPlaylistSortOrder(ctx context.Context, userID string) (int64, error) {
	var value int64
	err := m.q.QueryRowContext(ctx,
		"SELECT COALESCE(MAX(sort_order), 0) AS value FROM music_playlist WHERE user_id = ? AND deleted_at IS NULL",
		userID).Scan(&value)
	return value, err
}

func (m *musicDB) musicPlaylistOrder(ctx context.Context, userID string) ([]musicPlaylistItemRow, error) {
	rows, err := m.q.QueryContext(ctx,
		`SELECT id, sort_order FROM music_playlist
		 WHERE user_id = ? AND deleted_at IS NULL
		 ORDER BY sort_order, created_at, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]musicPlaylistItemRow, 0)
	for rows.Next() {
		var item musicPlaylistItemRow
		if err := rows.Scan(&item.TrackID, &item.SortOrder); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (m *musicDB) musicSetPlaylistSortOrder(ctx context.Context, id, userID string, sortOrder int64) error {
	_, err := m.q.ExecContext(ctx,
		"UPDATE music_playlist SET sort_order = ? WHERE id = ? AND user_id = ?", sortOrder, id, userID)
	return err
}

type musicPlaylistStats struct {
	TrackCount   int64
	FirstTrackID sql.NullString
	Cover        sql.NullString
}

func (m *musicDB) musicPlaylistStats(ctx context.Context, id string) (*musicPlaylistStats, error) {
	var stats musicPlaylistStats
	err := m.q.QueryRowContext(ctx,
		`SELECT
		   (SELECT COUNT(*) FROM music_playlist_item i
		    JOIN music_track t ON t.id = i.track_id
		    WHERE i.playlist_id = ? AND t.deleted_at IS NULL) AS track_count,
		   (SELECT t.id
		    FROM music_playlist_item i
		    JOIN music_track t ON t.id = i.track_id
		    WHERE i.playlist_id = ? AND t.deleted_at IS NULL
		    ORDER BY i.sort_order, t.created_at, t.id
		    LIMIT 1) AS first_track_id,
		   (SELECT t.cover
		    FROM music_playlist_item i
		    JOIN music_track t ON t.id = i.track_id
		    WHERE i.playlist_id = ? AND t.deleted_at IS NULL
		    ORDER BY i.sort_order, t.created_at, t.id
		    LIMIT 1) AS cover`,
		id, id, id).Scan(&stats.TrackCount, &stats.FirstTrackID, &stats.Cover)
	if errors.Is(err, sql.ErrNoRows) {
		return &musicPlaylistStats{}, nil
	}
	if err != nil {
		return nil, err
	}
	return &stats, nil
}

func (m *musicDB) musicCountPlaylistTracks(ctx context.Context, playlistID string) (int64, error) {
	var total int64
	err := m.q.QueryRowContext(ctx,
		`SELECT COUNT(*) AS total
		 FROM music_playlist_item i
		 JOIN music_track t ON t.id = i.track_id
		 WHERE i.playlist_id = ? AND t.deleted_at IS NULL`, playlistID).Scan(&total)
	return total, err
}

func (m *musicDB) musicPlaylistItemOrder(ctx context.Context, playlistID string) ([]musicPlaylistItemRow, error) {
	rows, err := m.q.QueryContext(ctx,
		`SELECT i.track_id, i.sort_order
		 FROM music_playlist_item i
		 JOIN music_track t ON t.id = i.track_id
		 WHERE i.playlist_id = ? AND t.deleted_at IS NULL
		 ORDER BY i.sort_order, i.track_id`, playlistID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]musicPlaylistItemRow, 0)
	for rows.Next() {
		var item musicPlaylistItemRow
		if err := rows.Scan(&item.TrackID, &item.SortOrder); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (m *musicDB) musicSetPlaylistItemSortOrder(ctx context.Context, playlistID, trackID string, sortOrder int64) error {
	_, err := m.q.ExecContext(ctx,
		"UPDATE music_playlist_item SET sort_order = ? WHERE playlist_id = ? AND track_id = ?",
		sortOrder, playlistID, trackID)
	return err
}

func (m *musicDB) musicListPlaylistTracks(ctx context.Context, playlistID, viewerID string) ([]*musicTrackRow, error) {
	rows, err := m.q.QueryContext(ctx,
		`SELECT `+musicTrackColumns+`,
		   COALESCE(NULLIF(u.display_name, ''), u.username) AS owner_name,
		   u.username AS owner_username,
		   EXISTS(
		     SELECT 1 FROM music_favorite f
		     WHERE f.track_id = t.id AND f.user_id = ?
		   ) AS favorite
		 FROM music_playlist_item item
		 JOIN music_track t ON t.id = item.track_id
		 JOIN user u ON u.id = t.user_id
		 WHERE item.playlist_id = ?
		   AND t.deleted_at IS NULL
		   AND (t.visibility = 'public' OR t.user_id = ?)
		 ORDER BY item.sort_order, t.created_at`,
		viewerID, playlistID, viewerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*musicTrackRow, 0)
	for rows.Next() {
		row, scanErr := musicScanTrackWithOwner(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (m *musicDB) musicFindPlaylistTrack(ctx context.Context, playlistID, viewerID, trackID string) (*musicTrackRow, error) {
	row, err := musicScanTrackWithOwner(m.q.QueryRowContext(ctx,
		`SELECT `+musicTrackColumns+`,
		   COALESCE(NULLIF(u.display_name, ''), u.username) AS owner_name,
		   u.username AS owner_username,
		   EXISTS(
		     SELECT 1 FROM music_favorite f
		     WHERE f.track_id = t.id AND f.user_id = ?
		   ) AS favorite
		 FROM music_playlist_item item
		 JOIN music_track t ON t.id = item.track_id
		 JOIN user u ON u.id = t.user_id
		 WHERE item.playlist_id = ? AND item.track_id = ?
		   AND t.deleted_at IS NULL
		   AND (t.visibility = 'public' OR t.user_id = ?)
		 LIMIT 1`,
		viewerID, playlistID, trackID, viewerID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return row, err
}

func (m *musicDB) musicMinPlaylistItemSortOrder(ctx context.Context, playlistID string) (int64, bool, error) {
	var value sql.NullInt64
	err := m.q.QueryRowContext(ctx,
		"SELECT MIN(sort_order) AS value FROM music_playlist_item WHERE playlist_id = ?",
		playlistID).Scan(&value)
	if err != nil {
		return 0, false, err
	}
	if !value.Valid {
		return 0, false, nil
	}
	return value.Int64, true, nil
}

func (m *musicDB) musicAddPlaylistTrack(ctx context.Context, playlistID, trackID string, sortOrder *int64) (bool, error) {
	var res sql.Result
	var err error
	if sortOrder != nil {
		res, err = m.q.ExecContext(ctx,
			`INSERT OR IGNORE INTO music_playlist_item (playlist_id, track_id, sort_order)
			 VALUES (?, ?, ?)`, playlistID, trackID, *sortOrder)
	} else {
		res, err = m.q.ExecContext(ctx,
			`INSERT OR IGNORE INTO music_playlist_item (playlist_id, track_id, sort_order)
			 VALUES (?, ?, (SELECT COALESCE(MIN(sort_order), 1024) - 1024 FROM music_playlist_item WHERE playlist_id = ?))`,
			playlistID, trackID, playlistID)
	}
	if err != nil {
		return false, err
	}
	changed, err := res.RowsAffected()
	return changed > 0, err
}

func (m *musicDB) musicAddPlaylistTracks(ctx context.Context, playlistID string, trackIDs []string) (int64, error) {
	if len(trackIDs) == 0 {
		return 0, nil
	}
	base, hasMin, err := m.musicMinPlaylistItemSortOrder(ctx, playlistID)
	if err != nil {
		return 0, err
	}
	if !hasMin {
		base = 1024
	}
	var added int64
	const insertBatch = 200
	for offset := 0; offset < len(trackIDs); offset += insertBatch {
		end := offset + insertBatch
		if end > len(trackIDs) {
			end = len(trackIDs)
		}
		slice := trackIDs[offset:end]
		placeholders := make([]string, len(slice))
		values := make([]any, 0, len(slice)*3)
		for i, trackID := range slice {
			placeholders[i] = "(?, ?, ?)"
			globalIndex := offset + i
			sortOrder := base - int64(len(trackIDs)-globalIndex)*1024
			values = append(values, playlistID, trackID, sortOrder)
		}
		res, err := m.q.ExecContext(ctx,
			`INSERT OR IGNORE INTO music_playlist_item (playlist_id, track_id, sort_order) VALUES `+
				strings.Join(placeholders, ", "), values...)
		if err != nil {
			return 0, err
		}
		changed, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		added += changed
	}
	return added, nil
}

func (m *musicDB) musicRemovePlaylistTrack(ctx context.Context, playlistID, trackID string) error {
	_, err := m.q.ExecContext(ctx,
		"DELETE FROM music_playlist_item WHERE playlist_id = ? AND track_id = ?", playlistID, trackID)
	return err
}

func (m *musicDB) musicRemovePlaylistTracks(ctx context.Context, playlistID string, trackIDs []string) (int64, error) {
	if len(trackIDs) == 0 {
		return 0, nil
	}
	var removed int64
	for _, chunk := range batch.Chunk(trackIDs, batch.InternalBatchSize) {
		placeholders := musicPlaceholders(len(chunk))
		args := make([]any, 0, len(chunk)+1)
		args = append(args, playlistID)
		for _, id := range chunk {
			args = append(args, id)
		}
		res, err := m.q.ExecContext(ctx,
			`DELETE FROM music_playlist_item WHERE playlist_id = ? AND track_id IN (`+placeholders+`)`,
			args...)
		if err != nil {
			return 0, err
		}
		changed, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		removed += changed
	}
	return removed, nil
}

func (m *musicDB) musicSetPlaylistFavorite(ctx context.Context, userID, playlistID string, favorite bool, now int64) error {
	if favorite {
		_, err := m.q.ExecContext(ctx,
			`INSERT INTO music_playlist_favorite (user_id, playlist_id, created_at)
			 VALUES (?, ?, ?)
			 ON CONFLICT (user_id, playlist_id) DO NOTHING`, userID, playlistID, now)
		return err
	}
	_, err := m.q.ExecContext(ctx,
		"DELETE FROM music_playlist_favorite WHERE user_id = ? AND playlist_id = ?", userID, playlistID)
	return err
}

func (m *musicDB) musicPlaylistFavoriteCount(ctx context.Context, playlistID string) (int64, error) {
	var total int64
	err := m.q.QueryRowContext(ctx,
		"SELECT COUNT(*) AS total FROM music_playlist_favorite WHERE playlist_id = ?", playlistID).Scan(&total)
	return total, err
}

func (m *musicDB) musicIsPlaylistFavorite(ctx context.Context, userID, playlistID string) (bool, error) {
	var total int64
	err := m.q.QueryRowContext(ctx,
		"SELECT COUNT(*) AS total FROM music_playlist_favorite WHERE user_id = ? AND playlist_id = ?",
		userID, playlistID).Scan(&total)
	return total > 0, err
}

/* ------------------------------- 播放状态 ------------------------------- */

func (m *musicDB) musicFindPlayback(ctx context.Context, userID string) (*musicPlaybackRow, error) {
	row, err := musicScanPlayback(m.q.QueryRowContext(ctx,
		`SELECT user_id, track_id, queue, position, playing, repeat, shuffle, device_id, device_name, updated_at
		 FROM music_playback WHERE user_id = ?`, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return row, err
}

type musicSavePlaybackInput struct {
	UserID     string
	TrackID    sql.NullString
	Queue      string
	Position   float64
	Playing    bool
	Repeat     string
	Shuffle    bool
	DeviceID   string
	DeviceName string
	Now        int64
}

func (m *musicDB) musicSavePlayback(ctx context.Context, input musicSavePlaybackInput) (*musicPlaybackRow, error) {
	playing := 0
	if input.Playing {
		playing = 1
	}
	shuffle := 0
	if input.Shuffle {
		shuffle = 1
	}
	row, err := musicScanPlayback(m.q.QueryRowContext(ctx,
		`INSERT INTO music_playback
		   (user_id, track_id, queue, position, playing, repeat, shuffle, device_id, device_name, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (user_id) DO UPDATE SET
		   track_id = excluded.track_id,
		   queue = excluded.queue,
		   position = excluded.position,
		   playing = excluded.playing,
		   repeat = excluded.repeat,
		   shuffle = excluded.shuffle,
		   device_id = excluded.device_id,
		   device_name = excluded.device_name,
		   updated_at = excluded.updated_at
		 RETURNING user_id, track_id, queue, position, playing, repeat, shuffle, device_id, device_name, updated_at`,
		input.UserID, input.TrackID, input.Queue, input.Position, playing, input.Repeat,
		shuffle, input.DeviceID, input.DeviceName, input.Now))
	if err != nil {
		return nil, err
	}
	return row, nil
}

func (m *musicDB) musicListTrackAudienceUsers(ctx context.Context, trackIDs []string) ([]string, error) {
	unique := musicUniqueStrings(trackIDs)
	if len(unique) == 0 {
		return []string{}, nil
	}
	seen := map[string]bool{}
	users := make([]string, 0)
	for _, chunk := range batch.Chunk(unique, batch.InternalBatchSize) {
		placeholders := musicPlaceholders(len(chunk))
		args := make([]any, 0, len(chunk)*2)
		for _, trackID := range chunk {
			args = append(args, trackID)
		}
		for _, trackID := range chunk {
			args = append(args, trackID)
		}
		rows, err := m.q.QueryContext(ctx,
			"SELECT DISTINCT user_id FROM music_favorite WHERE track_id IN ("+placeholders+") "+
				"UNION SELECT DISTINCT p.user_id FROM music_playlist p "+
				"JOIN music_playlist_item i ON i.playlist_id = p.id "+
				"WHERE p.deleted_at IS NULL AND i.track_id IN ("+placeholders+")", args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var userID string
			if err := rows.Scan(&userID); err != nil {
				rows.Close()
				return nil, err
			}
			if userID != "" && !seen[userID] {
				seen[userID] = true
				users = append(users, userID)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return users, nil
}

func (m *musicDB) musicListPlaybackUsersByTrackIDs(ctx context.Context, trackIDs []string) ([]string, error) {
	unique := musicUniqueStrings(trackIDs)
	if len(unique) == 0 {
		return []string{}, nil
	}
	seen := map[string]bool{}
	users := make([]string, 0)
	for _, chunk := range batch.Chunk(unique, batch.InternalBatchSize) {
		clauses := make([]string, len(chunk))
		args := make([]any, 0, len(chunk)*2)
		for i, id := range chunk {
			clauses[i] = "(track_id = ? OR queue LIKE ?)"
			args = append(args, id, `%"`+id+`"%`)
		}
		rows, err := m.q.QueryContext(ctx,
			"SELECT DISTINCT user_id FROM music_playback WHERE "+strings.Join(clauses, " OR "), args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var userID string
			if err := rows.Scan(&userID); err != nil {
				rows.Close()
				return nil, err
			}
			if !seen[userID] {
				seen[userID] = true
				users = append(users, userID)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return users, nil
}

func musicPlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func musicUniqueStrings(items []string) []string {
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		if seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}
