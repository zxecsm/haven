package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

// keyedMutex 按用户串行化搜索模块的变更、快照与事件推送，
// 保证同一用户的数据库提交顺序与实时事件顺序一致。
type keyedMutex struct {
	mu    sync.Mutex
	locks map[string]*keyedMutexEntry
}

type keyedMutexEntry struct {
	mu   sync.Mutex
	refs int
}

func (m *keyedMutex) lock(key string) func() {
	m.mu.Lock()
	if m.locks == nil {
		m.locks = make(map[string]*keyedMutexEntry)
	}
	entry := m.locks[key]
	if entry == nil {
		entry = &keyedMutexEntry{}
		m.locks[key] = entry
	}
	entry.refs++
	m.mu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		m.mu.Lock()
		entry.refs--
		if entry.refs <= 0 {
			delete(m.locks, key)
		}
		m.mu.Unlock()
	}
}

func (s *serverState) lockSearchUser(userID string) func() {
	return s.searchLocks.lock("search:" + userID)
}

const (
	searchDefaultEngineName   = "Bing"
	searchDefaultEngineLetter = "B"
	searchDefaultEngineColor  = "#0aa1e0"
	searchDefaultEngineURL    = "https://www.bing.com/search?q={query}"
	searchEngineIconOwnerType = "search_engine_icon"
)

var searchColorPattern = regexp.MustCompile(`(?i)^#[0-9a-f]{6}$`)

type searchEngineRow struct {
	ID        string
	UserID    string
	Name      string
	Letter    string
	Color     string
	URL       string
	Icon      string
	SortOrder int64
	CreatedAt int64
	UpdatedAt int64
}

type searchPublicEngine struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Letter    string `json:"letter"`
	Color     string `json:"color"`
	URL       string `json:"url"`
	Icon      string `json:"icon"`
	SortOrder int64  `json:"sortOrder"`
	UpdatedAt int64  `json:"updatedAt"`
}

type searchPublicHistory struct {
	ID         string  `json:"id"`
	Query      string  `json:"query"`
	EngineID   *string `json:"engineId"`
	EngineName string  `json:"engineName"`
	Kind       string  `json:"kind"`
	Time       int64   `json:"time"`
}

type searchEnginesView struct {
	Items           []searchPublicEngine `json:"items"`
	CurrentEngineID *string              `json:"currentEngineId"`
}

type searchEngineLimits struct {
	Engines int `json:"engines"`
	History int `json:"history"`
}

type searchEnginesResponse struct {
	Items           []searchPublicEngine `json:"items"`
	CurrentEngineID *string              `json:"currentEngineId"`
	Limits          searchEngineLimits   `json:"limits"`
}

func searchToPublicEngine(row searchEngineRow) searchPublicEngine {
	return searchPublicEngine{
		ID:        row.ID,
		Name:      row.Name,
		Letter:    row.Letter,
		Color:     row.Color,
		URL:       row.URL,
		Icon:      row.Icon,
		SortOrder: row.SortOrder,
		UpdatedAt: row.UpdatedAt,
	}
}

/* --------------------------------- 仓储辅助 -------------------------------- */

func searchListEngineRows(ctx context.Context, q bmkSQL, userID string) ([]searchEngineRow, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT id, user_id, name, letter, color, url, icon, sort_order, created_at, updated_at
		 FROM search_engine
		 WHERE user_id = ?
		 ORDER BY sort_order, created_at, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]searchEngineRow, 0)
	for rows.Next() {
		var row searchEngineRow
		if err := rows.Scan(&row.ID, &row.UserID, &row.Name, &row.Letter, &row.Color,
			&row.URL, &row.Icon, &row.SortOrder, &row.CreatedAt, &row.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func searchCountEngineRows(ctx context.Context, q bmkSQL, userID string) (int, error) {
	var total int
	if err := q.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM search_engine WHERE user_id = ?", userID).Scan(&total); err != nil {
		return 0, err
	}
	return total, nil
}

func searchMaxEngineSortOrder(ctx context.Context, q bmkSQL, userID string) (int64, error) {
	var value int64
	if err := q.QueryRowContext(ctx,
		"SELECT COALESCE(MAX(sort_order), 0) FROM search_engine WHERE user_id = ?", userID).Scan(&value); err != nil {
		return 0, err
	}
	return value, nil
}

func searchFindEngineOwned(ctx context.Context, q bmkSQL, userID, engineID string) (*searchEngineRow, error) {
	var row searchEngineRow
	err := q.QueryRowContext(ctx,
		`SELECT id, user_id, name, letter, color, url, icon, sort_order, created_at, updated_at
		 FROM search_engine
		 WHERE user_id = ? AND id = ?`, userID, engineID).
		Scan(&row.ID, &row.UserID, &row.Name, &row.Letter, &row.Color,
			&row.URL, &row.Icon, &row.SortOrder, &row.CreatedAt, &row.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func searchEngineExistsIconForUser(ctx context.Context, q bmkSQL, userID, icon string) (bool, error) {
	var one int
	err := q.QueryRowContext(ctx,
		"SELECT 1 FROM search_engine WHERE user_id = ? AND icon = ? LIMIT 1", userID, icon).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func searchInsertEngineRow(ctx context.Context, q bmkSQL, row searchEngineRow) error {
	_, err := q.ExecContext(ctx,
		`INSERT INTO search_engine
		   (id, user_id, name, letter, color, url, icon, sort_order, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		row.ID, row.UserID, row.Name, row.Letter, row.Color, row.URL, row.Icon,
		row.SortOrder, row.CreatedAt, row.UpdatedAt)
	return err
}

func searchUpdateEngineRow(ctx context.Context, q bmkSQL, row searchEngineRow) error {
	_, err := q.ExecContext(ctx,
		`UPDATE search_engine
		 SET name = ?, letter = ?, color = ?, url = ?, icon = ?, updated_at = ?
		 WHERE id = ? AND user_id = ?`,
		row.Name, row.Letter, row.Color, row.URL, row.Icon, row.UpdatedAt, row.ID, row.UserID)
	return err
}

func searchRemoveEngineRow(ctx context.Context, q bmkSQL, userID, engineID string) error {
	_, err := q.ExecContext(ctx,
		"DELETE FROM search_engine WHERE user_id = ? AND id = ?", userID, engineID)
	return err
}

func searchGetPreference(ctx context.Context, q bmkSQL, userID string) (string, error) {
	var value sql.NullString
	err := q.QueryRowContext(ctx,
		"SELECT current_engine_id FROM search_preference WHERE user_id = ?", userID).Scan(&value)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !value.Valid {
		return "", nil
	}
	return value.String, nil
}

func searchSetPreference(ctx context.Context, q bmkSQL, userID string, engineID *string) error {
	var value any
	if engineID != nil {
		value = *engineID
	}
	_, err := q.ExecContext(ctx,
		`INSERT INTO search_preference (user_id, current_engine_id)
		 VALUES (?, ?)
		 ON CONFLICT (user_id) DO UPDATE SET current_engine_id = excluded.current_engine_id`,
		userID, value)
	return err
}

func searchListHistoryRows(ctx context.Context, q bmkSQL, userID string, limit int) ([]searchPublicHistory, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT id, query, engine_id, engine_name, kind, searched_at
		 FROM search_history
		 WHERE user_id = ?
		 ORDER BY searched_at DESC, id DESC
		 LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]searchPublicHistory, 0)
	for rows.Next() {
		var (
			item     searchPublicHistory
			engineID sql.NullString
		)
		if err := rows.Scan(&item.ID, &item.Query, &engineID, &item.EngineName, &item.Kind, &item.Time); err != nil {
			return nil, err
		}
		if engineID.Valid {
			value := engineID.String
			item.EngineID = &value
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func searchUpsertHistoryTx(ctx context.Context, tx *sql.Tx, userID, query string, engineID *string, engineName, kind string, now int64, retention int) (*searchPublicHistory, error) {
	var engineArg any
	if engineID != nil {
		engineArg = *engineID
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO search_history (id, user_id, query, engine_id, engine_name, kind, searched_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (user_id, query)
		 DO UPDATE SET
		   engine_id = excluded.engine_id,
		   engine_name = excluded.engine_name,
		   kind = excluded.kind,
		   searched_at = excluded.searched_at`,
		id.New(), userID, query, engineArg, engineName, kind, now); err != nil {
		return nil, err
	}
	var (
		item       searchPublicHistory
		engineNull sql.NullString
	)
	if err := tx.QueryRowContext(ctx,
		`SELECT id, query, engine_id, engine_name, kind, searched_at
		 FROM search_history
		 WHERE user_id = ? AND query = ?`, userID, query).
		Scan(&item.ID, &item.Query, &engineNull, &item.EngineName, &item.Kind, &item.Time); err != nil {
		return nil, err
	}
	if engineNull.Valid {
		value := engineNull.String
		item.EngineID = &value
	}
	if retention < 1 {
		retention = 1
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM search_history
		 WHERE user_id = ?
		   AND id NOT IN (
		     SELECT id FROM search_history
		     WHERE user_id = ?
		     ORDER BY searched_at DESC, id DESC
		     LIMIT ?
		   )`, userID, userID, retention); err != nil {
		return nil, err
	}
	return &item, nil
}

/* --------------------------------- 业务规则 -------------------------------- */

func searchSampleURL(template string) (*url.URL, error) {
	sample := strings.ReplaceAll(template, "{query}", "haven")
	sample = strings.ReplaceAll(sample, "%s", "haven")
	return bmkParseHTTPURL(sample, false, false)
}

func searchNormalizeURL(template string) (string, error) {
	if _, err := searchSampleURL(template); err != nil {
		return "", err
	}
	return strings.TrimSpace(template), nil
}

func searchNormalizeLetter(name, letter string) string {
	value := strings.TrimSpace(letter)
	if value == "" {
		trimmedName := strings.TrimSpace(name)
		if trimmedName != "" {
			value = bmkSliceJS(trimmedName, 1)
		}
	}
	if value == "" {
		value = "?"
	}
	return bmkSliceJS(value, 3)
}

func searchNormalizeColor(color string) string {
	if color != "" && searchColorPattern.MatchString(color) {
		return color
	}
	return searchDefaultEngineColor
}

func (s *serverState) searchLimits() searchEngineLimits {
	limits := searchEngineLimits{Engines: 20, History: 100}
	if s.config != nil {
		cfg := s.config.Get().Limits.Search
		limits.Engines = cfg.Engines
		limits.History = cfg.History
	}
	return limits
}

func (s *serverState) searchHistoryRetention() int {
	limit := s.searchLimits().History
	if limit < 1 {
		limit = 1
	}
	return limit
}

func (s *serverState) searchNormalizeIcon(ctx context.Context, userID, icon string) (string, error) {
	if icon == "" {
		return "", nil
	}
	if !library.IsBlobHash(icon) {
		return "", apperr.BadRequest("图标格式不正确")
	}
	mime := s.lib.BlobMime(ctx, icon)
	if !strings.HasPrefix(strings.ToLower(mime), "image/") {
		return "", apperr.BadRequest("图标必须是图片")
	}
	exists, err := searchEngineExistsIconForUser(ctx, s.db.SQL, userID, icon)
	if err != nil {
		return "", err
	}
	if !exists && !s.lib.HasBookmarkIconPreview(ctx, userID, icon) {
		return "", apperr.BadRequest("图标不存在或无权使用")
	}
	return icon, nil
}

// searchEngines 读取搜索引擎视图；首次访问时初始化默认 Bing 并写入偏好。
// 全部在用户互斥锁内完成，避免并发 GET 重复创建默认引擎或事件乱序。
func (s *serverState) searchEngines(ctx context.Context, userID string) (*searchEnginesResponse, error) {
	unlock := s.lockSearchUser(userID)
	defer unlock()
	view, err := s.searchEnginesViewOn(ctx, s.db.SQL, userID)
	if err != nil {
		return nil, err
	}
	limits := s.searchLimits()
	return &searchEnginesResponse{
		Items:           view.Items,
		CurrentEngineID: view.CurrentEngineID,
		Limits:          searchEngineLimits{Engines: limits.Engines, History: limits.History},
	}, nil
}

func (s *serverState) searchEnginesViewOn(ctx context.Context, q bmkSQL, userID string) (*searchEnginesView, error) {
	count, err := searchCountEngineRows(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	if count == 0 {
		now := timeutil.NowMs()
		row := searchEngineRow{
			ID:        id.New(),
			UserID:    userID,
			Name:      searchDefaultEngineName,
			Letter:    searchDefaultEngineLetter,
			Color:     searchDefaultEngineColor,
			URL:       searchDefaultEngineURL,
			Icon:      "",
			SortOrder: now,
			CreatedAt: now,
			UpdatedAt: now,
		}
		if err := searchInsertEngineRow(ctx, q, row); err != nil {
			return nil, err
		}
		rowID := row.ID
		if err := searchSetPreference(ctx, q, userID, &rowID); err != nil {
			return nil, err
		}
	}
	rows, err := searchListEngineRows(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	items := make([]searchPublicEngine, 0, len(rows))
	for _, row := range rows {
		items = append(items, searchToPublicEngine(row))
	}
	current, err := searchGetPreference(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	valid := false
	if current != "" {
		for _, item := range items {
			if item.ID == current {
				valid = true
				break
			}
		}
	}
	var currentPtr *string
	if valid {
		value := current
		currentPtr = &value
	} else if len(items) > 0 {
		value := items[0].ID
		currentPtr = &value
		if err := searchSetPreference(ctx, q, userID, &value); err != nil {
			return nil, err
		}
	}
	return &searchEnginesView{Items: items, CurrentEngineID: currentPtr}, nil
}

func (s *serverState) searchEmitEngines(userID string, view *searchEnginesView) {
	var current any
	if view.CurrentEngineID != nil {
		current = *view.CurrentEngineID
	}
	s.pushToUser(userID, "search", map[string]any{
		"kind":            "engines",
		"items":           view.Items,
		"currentEngineId": current,
	})
}

func (s *serverState) searchEmitHistory(userID string, item *searchPublicHistory) {
	s.pushToUser(userID, "search", map[string]any{
		"kind": "history",
		"item": item,
	})
}

func (s *serverState) searchCreateEngine(ctx context.Context, userID string, input searchEngineInput) (*searchPublicEngine, error) {
	unlock := s.lockSearchUser(userID)
	defer unlock()
	limits := s.searchLimits()
	if limits.Engines < 1 {
		limits.Engines = 1
	}
	name := bmkSliceJS(strings.TrimSpace(input.Name), 40)
	if name == "" {
		return nil, apperr.BadRequest("请输入名称")
	}
	urlValue, err := searchNormalizeURL(input.URL)
	if err != nil {
		return nil, err
	}
	icon := ""
	if input.Icon != nil {
		icon, err = s.searchNormalizeIcon(ctx, userID, *input.Icon)
		if err != nil {
			return nil, err
		}
	}
	letterInput := ""
	if input.Letter != nil {
		letterInput = *input.Letter
	}
	color := searchDefaultEngineColor
	if input.Color != nil {
		color = searchNormalizeColor(*input.Color)
	}

	var row searchEngineRow
	var view *searchEnginesView
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		count, err := searchCountEngineRows(ctx, tx, userID)
		if err != nil {
			return err
		}
		if count >= limits.Engines {
			return apperr.BadRequest(fmt.Sprintf("最多只能保存 %d 个搜索引擎", limits.Engines))
		}
		maxOrder, err := searchMaxEngineSortOrder(ctx, tx, userID)
		if err != nil {
			return err
		}
		now := timeutil.NowMs()
		row = searchEngineRow{
			ID:        id.New(),
			UserID:    userID,
			Name:      name,
			Letter:    searchNormalizeLetter(name, letterInput),
			Color:     color,
			URL:       urlValue,
			Icon:      icon,
			SortOrder: maxOrder + 1024,
			CreatedAt: now,
			UpdatedAt: now,
		}
		if err := searchInsertEngineRow(ctx, tx, row); err != nil {
			return err
		}
		if icon != "" {
			if err := s.lib.SetRefTx(ctx, tx, searchEngineIconOwnerType, row.ID, userID, icon); err != nil {
				return err
			}
			// 图标已正式挂到引擎，释放临时预览引用。
			if err := s.lib.RemoveRefTx(ctx, tx, library.BookmarkIconPreviewOwner,
				library.BookmarkIconPreviewID(userID, icon)); err != nil {
				return err
			}
		}
		pref, err := searchGetPreference(ctx, tx, userID)
		if err != nil {
			return err
		}
		if pref == "" {
			rowID := row.ID
			if err := searchSetPreference(ctx, tx, userID, &rowID); err != nil {
				return err
			}
		}
		view, err = s.searchEnginesViewOn(ctx, tx, userID)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.searchEmitEngines(userID, view)
	out := searchToPublicEngine(row)
	return &out, nil
}

func (s *serverState) searchUpdateEngine(ctx context.Context, userID, engineID string, input searchEngineUpdateInput, expectedUpdatedAt int64) (*searchPublicEngine, error) {
	unlock := s.lockSearchUser(userID)
	defer unlock()

	var normalizedURL string
	if input.URL != nil {
		urlValue, err := searchNormalizeURL(*input.URL)
		if err != nil {
			return nil, err
		}
		normalizedURL = urlValue
	}
	var normalizedIcon string
	if input.Icon != nil {
		icon, err := s.searchNormalizeIcon(ctx, userID, *input.Icon)
		if err != nil {
			return nil, err
		}
		normalizedIcon = icon
	}

	var updated searchEngineRow
	var view *searchEnginesView
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		existing, err := searchFindEngineOwned(ctx, tx, userID, engineID)
		if err != nil {
			return err
		}
		if existing == nil {
			return apperr.NotFound("搜索引擎不存在")
		}
		if expectedUpdatedAt > 0 && existing.UpdatedAt != expectedUpdatedAt {
			return apperr.New("SEARCH_ENGINE_CONFLICT", "搜索引擎已被其他设备修改，请刷新后重试", http.StatusConflict, "")
		}
		name := existing.Name
		if input.Name != nil {
			name = bmkSliceJS(strings.TrimSpace(*input.Name), 40)
			if name == "" {
				return apperr.BadRequest("请输入名称")
			}
		}
		urlValue := existing.URL
		if input.URL != nil {
			urlValue = normalizedURL
		}
		icon := existing.Icon
		if input.Icon != nil {
			icon = normalizedIcon
		}
		letter := existing.Letter
		if input.Letter != nil || input.Name != nil {
			letterInput := existing.Letter
			if input.Letter != nil {
				letterInput = *input.Letter
			}
			letter = searchNormalizeLetter(name, letterInput)
		}
		color := existing.Color
		if input.Color != nil {
			color = searchNormalizeColor(*input.Color)
		}
		updated = *existing
		updated.Name = name
		updated.Letter = letter
		updated.Color = color
		updated.URL = urlValue
		updated.Icon = icon
		updated.UpdatedAt = timeutil.NowMs()
		if err := searchUpdateEngineRow(ctx, tx, updated); err != nil {
			return err
		}
		if icon != existing.Icon {
			if existing.Icon != "" {
				if err := s.lib.RemoveRefTx(ctx, tx, searchEngineIconOwnerType, engineID); err != nil {
					return err
				}
			}
			if icon != "" {
				if err := s.lib.SetRefTx(ctx, tx, searchEngineIconOwnerType, engineID, userID, icon); err != nil {
					return err
				}
				if err := s.lib.RemoveRefTx(ctx, tx, library.BookmarkIconPreviewOwner,
					library.BookmarkIconPreviewID(userID, icon)); err != nil {
					return err
				}
			}
		}
		view, err = s.searchEnginesViewOn(ctx, tx, userID)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.searchEmitEngines(userID, view)
	out := searchToPublicEngine(updated)
	return &out, nil
}

func (s *serverState) searchDeleteEngine(ctx context.Context, userID, engineID string, expectedUpdatedAt int64) error {
	unlock := s.lockSearchUser(userID)
	defer unlock()
	var view *searchEnginesView
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		count, err := searchCountEngineRows(ctx, tx, userID)
		if err != nil {
			return err
		}
		if count <= 1 {
			return apperr.BadRequest("至少保留一个搜索引擎")
		}
		existing, err := searchFindEngineOwned(ctx, tx, userID, engineID)
		if err != nil {
			return err
		}
		if existing == nil {
			return apperr.NotFound("搜索引擎不存在")
		}
		if expectedUpdatedAt > 0 && existing.UpdatedAt != expectedUpdatedAt {
			return apperr.New("SEARCH_ENGINE_CONFLICT", "搜索引擎已被其他设备修改，请刷新后重试", http.StatusConflict, "")
		}
		if err := searchRemoveEngineRow(ctx, tx, userID, engineID); err != nil {
			return err
		}
		if existing.Icon != "" {
			if err := s.lib.RemoveRefTx(ctx, tx, searchEngineIconOwnerType, engineID); err != nil {
				return err
			}
		}
		remaining, err := searchListEngineRows(ctx, tx, userID)
		if err != nil {
			return err
		}
		current, err := searchGetPreference(ctx, tx, userID)
		if err != nil {
			return err
		}
		if current == "" || current == engineID {
			var next *string
			if len(remaining) > 0 {
				value := remaining[0].ID
				next = &value
			}
			if err := searchSetPreference(ctx, tx, userID, next); err != nil {
				return err
			}
		}
		view, err = s.searchEnginesViewOn(ctx, tx, userID)
		return err
	})
	if err != nil {
		return err
	}
	s.searchEmitEngines(userID, view)
	return nil
}

func (s *serverState) searchSetCurrentEngine(ctx context.Context, userID, engineID string) error {
	unlock := s.lockSearchUser(userID)
	defer unlock()
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		existing, err := searchFindEngineOwned(ctx, tx, userID, engineID)
		if err != nil {
			return err
		}
		if existing == nil {
			return apperr.NotFound("搜索引擎不存在")
		}
		return searchSetPreference(ctx, tx, userID, &engineID)
	})
	if err != nil {
		return err
	}
	s.pushToUser(userID, "search", map[string]any{
		"kind":     "current-engine",
		"engineId": engineID,
	})
	return nil
}

func (s *serverState) searchHistory(ctx context.Context, userID string, limit int) ([]searchPublicHistory, error) {
	retention := s.searchHistoryRetention()
	if limit < 1 {
		limit = 1
	}
	if limit > retention {
		limit = retention
	}
	return searchListHistoryRows(ctx, s.db.SQL, userID, limit)
}

// ErrSearchEngineUnavailable 表示记录搜索历史时找不到可用的搜索引擎。
var ErrSearchEngineUnavailable = errors.New("没有可用的搜索引擎")

func (s *serverState) searchRecordHistory(ctx context.Context, userID string, input searchHistoryInput) (*searchPublicHistory, error) {
	unlock := s.lockSearchUser(userID)
	defer unlock()

	kind := "search"
	if input.Kind == "url" {
		kind = "url"
	}
	retention := s.searchHistoryRetention()
	if kind == "url" {
		parsed, err := bmkParseHTTPURL(input.Query, false, false)
		if err != nil {
			return nil, err
		}
		var item *searchPublicHistory
		err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
			var txErr error
			item, txErr = searchUpsertHistoryTx(ctx, tx, userID, parsed.String(), nil, "", kind, timeutil.NowMs(), retention)
			return txErr
		})
		if err != nil {
			return nil, err
		}
		s.searchEmitHistory(userID, item)
		return item, nil
	}
	query := bmkSliceJS(strings.TrimSpace(input.Query), 200)
	if query == "" {
		return nil, apperr.BadRequest("请输入关键词")
	}

	var item *searchPublicHistory
	var seededView *searchEnginesView
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var engine *searchEngineRow
		var err error
		if input.EngineID != nil && *input.EngineID != "" {
			engine, err = searchFindEngineOwned(ctx, tx, userID, *input.EngineID)
			if err != nil {
				return err
			}
		}
		if engine == nil {
			current, err := searchGetPreference(ctx, tx, userID)
			if err != nil {
				return err
			}
			if current != "" {
				engine, err = searchFindEngineOwned(ctx, tx, userID, current)
				if err != nil {
					return err
				}
			}
		}
		if engine == nil {
			view, err := s.searchEnginesViewOn(ctx, tx, userID)
			if err != nil {
				return err
			}
			seededView = view
			if view.CurrentEngineID != nil {
				engine, err = searchFindEngineOwned(ctx, tx, userID, *view.CurrentEngineID)
				if err != nil {
					return err
				}
			}
			if engine == nil && len(view.Items) > 0 {
				engine, err = searchFindEngineOwned(ctx, tx, userID, view.Items[0].ID)
				if err != nil {
					return err
				}
			}
		}
		if engine == nil {
			return ErrSearchEngineUnavailable
		}
		engineID := engine.ID
		item, err = searchUpsertHistoryTx(ctx, tx, userID, query, &engineID, engine.Name, kind, timeutil.NowMs(), retention)
		return err
	})
	if err != nil {
		if errors.Is(err, ErrSearchEngineUnavailable) {
			return nil, apperr.BadRequest("请先在搜索引擎管理里添加一个引擎")
		}
		return nil, err
	}
	if seededView != nil {
		s.searchEmitEngines(userID, seededView)
	}
	s.searchEmitHistory(userID, item)
	return item, nil
}

func (s *serverState) searchClearHistory(ctx context.Context, userID string) error {
	unlock := s.lockSearchUser(userID)
	defer unlock()
	if _, err := s.db.SQL.ExecContext(ctx, "DELETE FROM search_history WHERE user_id = ?", userID); err != nil {
		return err
	}
	s.pushToUser(userID, "search", map[string]any{"kind": "history-cleared"})
	return nil
}
