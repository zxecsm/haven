package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode/utf16"

	"golang.org/x/net/idna"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/batch"
	"github.com/zxecsm/haven/backend/internal/utils/cursor"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

type bmkSQL interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type bmkRow struct {
	ID          string
	UserID      string
	GroupID     sql.NullString
	Title       string
	URL         string
	Icon        string
	Description string
	TagsText    string
	Pinned      int
	SortOrder   int64
	DeletedAt   sql.NullInt64
	CreatedAt   int64
	UpdatedAt   int64
}

type bmkGroupRow struct {
	ID        string
	UserID    string
	ParentID  sql.NullString
	Name      string
	Icon      string
	SortOrder int64
	CreatedAt int64
	UpdatedAt int64
}

type bmkPublicBookmark struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	URL         string   `json:"url"`
	Icon        string   `json:"icon"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	GroupID     *string  `json:"groupId"`
	SortOrder   int64    `json:"sortOrder"`
	DeletedAt   *int64   `json:"deletedAt"`
	CreatedAt   int64    `json:"createdAt"`
	UpdatedAt   int64    `json:"updatedAt"`
}

type bmkPublicCounts struct {
	All          int            `json:"all"`
	Ungrouped    int            `json:"ungrouped"`
	Trash        int            `json:"trash"`
	MissingIcons int            `json:"missingIcons"`
	ByGroup      map[string]int `json:"byGroup"`
}

type bmkPublicGroup struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	ParentID  *string `json:"parentId"`
	Icon      string  `json:"icon"`
	SortOrder int64   `json:"sortOrder"`
}

type bmkSiteMetadata struct {
	URL         string `json:"url"`
	Title       string `json:"title"`
	Description string `json:"description"`
	SiteName    string `json:"siteName"`
	Icon        string `json:"icon"`
	// 仅在 SkipIconStore 时返回图标原始数据，不写入资源库 blob。
	IconData []byte `json:"-"`
	IconMime string `json:"-"`
}

type bmkListFilters struct {
	Ungrouped bool
	GroupID   *string
	Pattern   string
}

type bmkListCursor struct {
	SortOrder *int64
	Timestamp int64
	ID        string
}

type bmkTrashCursor struct {
	DeletedAt int64
	ID        string
}

const bmkBookmarkColumns = "id, user_id, group_id, title, url, icon, description, tags_text, pinned, sort_order, created_at, updated_at, deleted_at"
const bmkGroupColumns = "id, user_id, parent_id, name, icon, sort_order, created_at, updated_at"

func bmkStringPtr(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	v := ns.String
	return &v
}

func bmkInt64Ptr(ni sql.NullInt64) *int64 {
	if !ni.Valid {
		return nil
	}
	v := ni.Int64
	return &v
}

type bmkScanner interface {
	Scan(dest ...any) error
}

func bmkScanRow(sc bmkScanner) (*bmkRow, error) {
	var row bmkRow
	err := sc.Scan(
		&row.ID, &row.UserID, &row.GroupID, &row.Title, &row.URL, &row.Icon,
		&row.Description, &row.TagsText, &row.Pinned, &row.SortOrder,
		&row.CreatedAt, &row.UpdatedAt, &row.DeletedAt,
	)
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func bmkScanGroup(sc bmkScanner) (*bmkGroupRow, error) {
	var row bmkGroupRow
	err := sc.Scan(
		&row.ID, &row.UserID, &row.ParentID, &row.Name, &row.Icon,
		&row.SortOrder, &row.CreatedAt, &row.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func bmkRowsToBookmarks(rows *sql.Rows, err error) ([]*bmkRow, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*bmkRow, 0)
	for rows.Next() {
		row, scanErr := bmkScanRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func bmkRowsToGroups(rows *sql.Rows, err error) ([]*bmkGroupRow, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*bmkGroupRow, 0)
	for rows.Next() {
		row, scanErr := bmkScanGroup(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func bmkSplitTags(tagsText string) []string {
	if strings.TrimSpace(tagsText) == "" {
		return []string{}
	}
	parts := regexp.MustCompile(`\s+`).Split(strings.TrimSpace(tagsText), -1)
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func bmkNormalizeTags(names []string) []string {
	expanded := make([]string, 0, len(names))
	for _, name := range names {
		for _, part := range strings.Fields(name) {
			expanded = append(expanded, part)
		}
	}
	seen := make(map[string]struct{}, len(expanded))
	out := make([]string, 0, len(expanded))
	for _, name := range expanded {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, bmkSliceJS(trimmed, 32))
	}
	if len(out) > 20 {
		out = out[:20]
	}
	return out
}

// bmkSliceJS 对齐 JS String.prototype.slice(0, max) 的 UTF-16 码元截断。
func bmkSliceJS(value string, max int) string {
	if max <= 0 {
		return ""
	}
	units := utf16.Encode([]rune(value))
	if len(units) <= max {
		return value
	}
	return string(utf16.Decode(units[:max]))
}

func bmkToPublic(row *bmkRow) bmkPublicBookmark {
	var deletedAt *int64
	if row.DeletedAt.Valid {
		v := row.DeletedAt.Int64
		deletedAt = &v
	}
	return bmkPublicBookmark{
		ID:          row.ID,
		Title:       row.Title,
		URL:         row.URL,
		Icon:        row.Icon,
		Description: row.Description,
		Tags:        bmkSplitTags(row.TagsText),
		GroupID:     bmkStringPtr(row.GroupID),
		SortOrder:   row.SortOrder,
		DeletedAt:   deletedAt,
		CreatedAt:   row.CreatedAt,
		UpdatedAt:   row.UpdatedAt,
	}
}

func bmkToPublicGroup(row *bmkGroupRow) bmkPublicGroup {
	return bmkPublicGroup{
		ID:        row.ID,
		Name:      row.Name,
		ParentID:  bmkStringPtr(row.ParentID),
		Icon:      row.Icon,
		SortOrder: row.SortOrder,
	}
}

func bmkParseHTTPURL(raw string, blockPrivate, allowPrivate bool) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" {
		return nil, apperr.BadRequest("URL 格式不正确")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, apperr.BadRequest("只支持 http/https 地址")
	}
	if u.User != nil {
		pwd, _ := u.User.Password()
		if u.User.Username() != "" || pwd != "" {
			return nil, apperr.BadRequest("URL 不能包含账号密码")
		}
		u.User = nil
	}
	hostname := u.Hostname()
	if hostname == "" {
		return nil, apperr.BadRequest("URL 缺少主机名")
	}
	hostLower := strings.ToLower(hostname)
	if net.ParseIP(hostLower) == nil {
		if ascii, err := idna.Lookup.ToASCII(hostLower); err == nil && ascii != "" {
			hostLower = strings.ToLower(ascii)
		}
	}
	port := u.Port()
	if port != "" {
		if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
			port = ""
		}
	}
	host := hostLower
	if strings.Contains(hostLower, ":") && !strings.HasPrefix(hostLower, "[") {
		host = "[" + hostLower + "]"
	}
	if port != "" {
		host += ":" + port
	}
	u.Scheme = scheme
	u.Host = host
	if u.Path == "" && u.Opaque == "" {
		u.Path = "/"
	} else if u.RawPath == "" {
		// 对齐 WHATWG URL：折叠路径中的 . 与 .. 段（保留重复斜杠与尾斜杠）。
		u.Path = bmkRemoveDotSegments(u.Path)
	}

	if blockPrivate && !allowPrivate {
		if hostLower == "localhost" || strings.HasSuffix(hostLower, ".localhost") {
			return nil, apperr.BadRequest("目标地址不允许访问")
		}
		if ip := bmkNumericHostIP(hostLower); ip != nil && bmkIsBlockedIP(ip) {
			return nil, apperr.BadRequest("目标地址不允许访问")
		}
	}
	return u, nil
}

func bmkRemoveDotSegments(p string) string {
	if p == "" {
		return p
	}
	trailing := strings.HasSuffix(p, "/")
	parts := strings.Split(p, "/")
	out := make([]string, 0, len(parts))
	for i, seg := range parts {
		if i == 0 && seg == "" {
			out = append(out, "")
			continue
		}
		switch seg {
		case ".":
			continue
		case "..":
			if len(out) > 1 {
				out = out[:len(out)-1]
			}
		default:
			out = append(out, seg)
		}
	}
	res := strings.Join(out, "/")
	if trailing && !strings.HasSuffix(res, "/") {
		res += "/"
	}
	if res == "" {
		return "/"
	}
	return res
}

func bmkNormalizeURL(raw string) (string, error) {
	u, err := bmkParseHTTPURL(raw, false, false)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

func bmkFallbackTitle(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return rawURL
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	if host == "" {
		return rawURL
	}
	return host
}

func bmkEscapeLike(input string) string {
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

func bmkLikePattern(query string) string {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return ""
	}
	return "%" + bmkEscapeLike(trimmed) + "%"
}

/* --------------------------------- 分组仓储 --------------------------------- */

func bmkGroupListByUser(ctx context.Context, q bmkSQL, userID string) ([]*bmkGroupRow, error) {
	rows, err := q.QueryContext(ctx,
		"SELECT "+bmkGroupColumns+" FROM bmk_group WHERE user_id = ? ORDER BY sort_order, name COLLATE NOCASE, id",
		userID)
	return bmkRowsToGroups(rows, err)
}

func bmkGroupCountAll(ctx context.Context, q bmkSQL, userID string) (int, error) {
	var count int
	err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM bmk_group WHERE user_id = ?", userID).Scan(&count)
	return count, err
}

func bmkGroupFindOwned(ctx context.Context, q bmkSQL, userID, id string) (*bmkGroupRow, error) {
	row := q.QueryRowContext(ctx,
		"SELECT "+bmkGroupColumns+" FROM bmk_group WHERE user_id = ? AND id = ?", userID, id)
	out, err := bmkScanGroup(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return out, err
}

func bmkGroupCreate(ctx context.Context, q bmkSQL, id, userID string, parentID *string, name string, sortOrder, now int64) (*bmkGroupRow, error) {
	row := q.QueryRowContext(ctx,
		`INSERT INTO bmk_group (id, user_id, parent_id, name, sort_order, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 RETURNING `+bmkGroupColumns,
		id, userID, parentID, name, sortOrder, now, now)
	out, err := bmkScanGroup(row)
	if err != nil {
		return nil, fmt.Errorf("创建书签分组失败: %w", err)
	}
	return out, nil
}

type bmkGroupPatch struct {
	Name      *string
	ParentID  *string
	ParentSet bool
	SortOrder *int64
	Icon      *string
}

func bmkGroupUpdate(ctx context.Context, q bmkSQL, id string, patch bmkGroupPatch, now int64) (*bmkGroupRow, error) {
	sets := make([]string, 0, 5)
	values := make([]any, 0, 6)
	if patch.Name != nil {
		sets = append(sets, "name = ?")
		values = append(values, *patch.Name)
	}
	if patch.ParentSet {
		sets = append(sets, "parent_id = ?")
		if patch.ParentID == nil {
			values = append(values, nil)
		} else {
			values = append(values, *patch.ParentID)
		}
	}
	if patch.SortOrder != nil {
		sets = append(sets, "sort_order = ?")
		values = append(values, *patch.SortOrder)
	}
	if patch.Icon != nil {
		sets = append(sets, "icon = ?")
		values = append(values, *patch.Icon)
	}
	sets = append(sets, "updated_at = ?")
	values = append(values, now)
	values = append(values, id)
	row := q.QueryRowContext(ctx,
		"UPDATE bmk_group SET "+strings.Join(sets, ", ")+" WHERE id = ? RETURNING "+bmkGroupColumns,
		values...)
	out, err := bmkScanGroup(row)
	if err != nil {
		return nil, fmt.Errorf("更新书签分组失败: %w", err)
	}
	return out, nil
}

func bmkGroupRemove(ctx context.Context, q bmkSQL, userID, id string) (int64, error) {
	res, err := q.ExecContext(ctx, "DELETE FROM bmk_group WHERE user_id = ? AND id = ?", userID, id)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func bmkGroupReorder(ctx context.Context, q bmkSQL, userID string, ids []string, parentID *string, now int64) (int, error) {
	unique := bmkUniqueStrings(ids)
	if len(unique) == 0 {
		return 0, nil
	}
	groups, err := bmkGroupListByUser(ctx, q, userID)
	if err != nil {
		return 0, err
	}
	passed := make(map[string]struct{}, len(unique))
	for _, id := range unique {
		passed[id] = struct{}{}
	}
	remaining := make([]*bmkGroupRow, 0)
	for _, group := range groups {
		if bmkNullStringEqual(group.ParentID, parentID) {
			if _, ok := passed[group.ID]; !ok {
				remaining = append(remaining, group)
			}
		}
	}
	var base int64
	for _, group := range remaining {
		if group.SortOrder > base {
			base = group.SortOrder
		}
	}
	count := 0
	for index, id := range unique {
		var sortOrder int64
		if len(remaining) == 0 {
			sortOrder = int64(index)
		} else {
			sortOrder = base + int64(index+1)*1024
		}
		var parentArg any
		if parentID != nil {
			parentArg = *parentID
		}
		res, err := q.ExecContext(ctx,
			"UPDATE bmk_group SET parent_id = ?, sort_order = ?, updated_at = ? WHERE id = ? AND user_id = ?",
			parentArg, sortOrder, now, id, userID)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		count += int(n)
	}
	return count, nil
}

func bmkNullStringEqual(ns sql.NullString, ptr *string) bool {
	if !ns.Valid {
		return ptr == nil
	}
	return ptr != nil && ns.String == *ptr
}

func bmkUniqueStrings(ids []string) []string {
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

/* --------------------------------- 书签仓储 --------------------------------- */

func bmkBookmarkListByUser(ctx context.Context, q bmkSQL, userID string) ([]*bmkRow, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+bmkBookmarkColumns+` FROM bookmark
		 WHERE user_id = ? AND deleted_at IS NULL
		 ORDER BY sort_order, updated_at DESC, id DESC`, userID)
	return bmkRowsToBookmarks(rows, err)
}

func bmkFilterClause(userID string, filters bmkListFilters) (string, []any) {
	parts := []string{"user_id = ?", "deleted_at IS NULL"}
	values := []any{userID}
	if filters.Ungrouped {
		parts = append(parts, "group_id IS NULL")
	} else if filters.GroupID != nil {
		parts = append(parts, "group_id = ?")
		values = append(values, *filters.GroupID)
	}
	if filters.Pattern != "" {
		parts = append(parts, "(title LIKE ? ESCAPE '\\' OR url LIKE ? ESCAPE '\\' OR description LIKE ? ESCAPE '\\' OR tags_text LIKE ? ESCAPE '\\')")
		values = append(values, filters.Pattern, filters.Pattern, filters.Pattern, filters.Pattern)
	}
	return strings.Join(parts, " AND "), values
}

func bmkBookmarkCountList(ctx context.Context, q bmkSQL, userID string, filters bmkListFilters) (int, error) {
	where, values := bmkFilterClause(userID, filters)
	var count int
	err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM bookmark WHERE "+where, values...).Scan(&count)
	return count, err
}

func bmkBookmarkListPage(ctx context.Context, q bmkSQL, userID string, filters bmkListFilters, limit, offset int) ([]*bmkRow, error) {
	where, values := bmkFilterClause(userID, filters)
	order := "created_at DESC, id DESC"
	if filters.GroupID != nil || filters.Ungrouped {
		order = "sort_order, updated_at DESC, id DESC"
	}
	values = append(values, limit, offset)
	rows, err := q.QueryContext(ctx,
		"SELECT "+bmkBookmarkColumns+" FROM bookmark WHERE "+where+" ORDER BY "+order+" LIMIT ? OFFSET ?",
		values...)
	return bmkRowsToBookmarks(rows, err)
}

func bmkBookmarkListAfter(ctx context.Context, q bmkSQL, userID string, filters bmkListFilters, cur bmkListCursor, limit int) ([]*bmkRow, error) {
	where, values := bmkFilterClause(userID, filters)
	if filters.GroupID != nil || filters.Ungrouped {
		if cur.SortOrder == nil {
			return nil, fmt.Errorf("手动排序游标缺少 sort_order")
		}
		values = append(values, *cur.SortOrder, *cur.SortOrder, cur.Timestamp, cur.Timestamp, cur.ID, limit)
		rows, err := q.QueryContext(ctx,
			`SELECT `+bmkBookmarkColumns+` FROM bookmark
			 WHERE `+where+`
			   AND (sort_order > ? OR (sort_order = ? AND (updated_at < ? OR (updated_at = ? AND id < ?))))
			 ORDER BY sort_order, updated_at DESC, id DESC LIMIT ?`, values...)
		return bmkRowsToBookmarks(rows, err)
	}
	values = append(values, cur.Timestamp, cur.Timestamp, cur.ID, limit)
	rows, err := q.QueryContext(ctx,
		`SELECT `+bmkBookmarkColumns+` FROM bookmark
		 WHERE `+where+`
		   AND (created_at < ? OR (created_at = ? AND id < ?))
		 ORDER BY created_at DESC, id DESC LIMIT ?`, values...)
	return bmkRowsToBookmarks(rows, err)
}

func bmkBookmarkCounts(ctx context.Context, q bmkSQL, userID string) (*bmkPublicCounts, error) {
	var total, ungrouped, trash, missing int
	err := q.QueryRowContext(ctx,
		`SELECT
		   COALESCE(SUM(CASE WHEN deleted_at IS NULL THEN 1 ELSE 0 END), 0),
		   COALESCE(SUM(CASE WHEN deleted_at IS NULL AND group_id IS NULL THEN 1 ELSE 0 END), 0),
		   COALESCE(SUM(CASE WHEN deleted_at IS NOT NULL THEN 1 ELSE 0 END), 0),
		   COALESCE(SUM(CASE WHEN deleted_at IS NULL AND icon = '' THEN 1 ELSE 0 END), 0)
		 FROM bookmark WHERE user_id = ?`, userID).
		Scan(&total, &ungrouped, &trash, &missing)
	if err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx,
		`SELECT group_id, COUNT(*) FROM bookmark
		 WHERE user_id = ? AND deleted_at IS NULL AND group_id IS NOT NULL
		 GROUP BY group_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byGroup := make(map[string]int)
	for rows.Next() {
		var gid string
		var count int
		if err := rows.Scan(&gid, &count); err != nil {
			return nil, err
		}
		byGroup[gid] = count
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &bmkPublicCounts{
		All: total, Ungrouped: ungrouped, Trash: trash, MissingIcons: missing, ByGroup: byGroup,
	}, nil
}

func bmkBookmarkCountAll(ctx context.Context, q bmkSQL, userID string) (int, error) {
	var count int
	err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM bookmark WHERE user_id = ?", userID).Scan(&count)
	return count, err
}

func bmkBookmarkTrashList(ctx context.Context, q bmkSQL, userID string) ([]*bmkRow, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+bmkBookmarkColumns+` FROM bookmark
		 WHERE user_id = ? AND deleted_at IS NOT NULL
		 ORDER BY deleted_at DESC, id DESC`, userID)
	return bmkRowsToBookmarks(rows, err)
}

func bmkTrashWhere(userID, pattern string) (string, []any) {
	parts := []string{"user_id = ?", "deleted_at IS NOT NULL"}
	values := []any{userID}
	if pattern != "" {
		parts = append(parts, "(title LIKE ? ESCAPE '\\' OR url LIKE ? ESCAPE '\\' OR description LIKE ? ESCAPE '\\' OR tags_text LIKE ? ESCAPE '\\')")
		values = append(values, pattern, pattern, pattern, pattern)
	}
	return strings.Join(parts, " AND "), values
}

func bmkBookmarkTrashCountFiltered(ctx context.Context, q bmkSQL, userID, pattern string) (int, error) {
	where, values := bmkTrashWhere(userID, pattern)
	var count int
	err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM bookmark WHERE "+where, values...).Scan(&count)
	return count, err
}

func bmkBookmarkTrashPage(ctx context.Context, q bmkSQL, userID, pattern string, limit, offset int) ([]*bmkRow, error) {
	where, values := bmkTrashWhere(userID, pattern)
	values = append(values, limit, offset)
	rows, err := q.QueryContext(ctx,
		"SELECT "+bmkBookmarkColumns+" FROM bookmark WHERE "+where+" ORDER BY deleted_at DESC, id DESC LIMIT ? OFFSET ?",
		values...)
	return bmkRowsToBookmarks(rows, err)
}

func bmkBookmarkTrashAfter(ctx context.Context, q bmkSQL, userID, pattern string, cur bmkTrashCursor, limit int) ([]*bmkRow, error) {
	where, values := bmkTrashWhere(userID, pattern)
	values = append(values, cur.DeletedAt, cur.DeletedAt, cur.ID, limit)
	rows, err := q.QueryContext(ctx,
		`SELECT `+bmkBookmarkColumns+` FROM bookmark
		 WHERE `+where+` AND (deleted_at < ? OR (deleted_at = ? AND id < ?))
		 ORDER BY deleted_at DESC, id DESC LIMIT ?`, values...)
	return bmkRowsToBookmarks(rows, err)
}

func bmkBookmarkTrashCount(ctx context.Context, q bmkSQL, userID string) (int, error) {
	var count int
	err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM bookmark WHERE user_id = ? AND deleted_at IS NOT NULL", userID).Scan(&count)
	return count, err
}

func bmkBookmarkMaxSortOrder(ctx context.Context, q bmkSQL, userID string, groupID *string) (int64, error) {
	var value int64
	var groupArg any
	if groupID != nil {
		groupArg = *groupID
	}
	err := q.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(sort_order), 0) FROM bookmark
		 WHERE user_id = ? AND deleted_at IS NULL AND group_id IS ?`, userID, groupArg).Scan(&value)
	return value, err
}

type bmkOrderItem struct {
	ID        string
	SortOrder int64
}

func bmkBookmarkOrderInGroup(ctx context.Context, q bmkSQL, userID string, groupID *string) ([]bmkOrderItem, error) {
	var groupArg any
	if groupID != nil {
		groupArg = *groupID
	}
	rows, err := q.QueryContext(ctx,
		`SELECT id, sort_order FROM bookmark
		 WHERE user_id = ? AND deleted_at IS NULL AND group_id IS ?
		 ORDER BY sort_order, updated_at DESC, id DESC`, userID, groupArg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]bmkOrderItem, 0)
	for rows.Next() {
		var item bmkOrderItem
		if err := rows.Scan(&item.ID, &item.SortOrder); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func bmkBookmarkSetSortOrder(ctx context.Context, q bmkSQL, id string, sortOrder int64) error {
	_, err := q.ExecContext(ctx, "UPDATE bookmark SET sort_order = ? WHERE id = ?", sortOrder, id)
	return err
}

func bmkBookmarkSetIcon(ctx context.Context, q bmkSQL, userID, id, expectedIcon, icon string) (bool, error) {
	res, err := q.ExecContext(ctx,
		`UPDATE bookmark SET icon = ?
		 WHERE id = ? AND user_id = ? AND deleted_at IS NULL AND icon = ?`,
		icon, id, userID, expectedIcon)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func bmkBookmarkExistsIconForUser(ctx context.Context, q bmkSQL, userID, icon string) (bool, error) {
	var ok int
	err := q.QueryRowContext(ctx,
		`SELECT 1 FROM bookmark WHERE user_id = ? AND icon = ? LIMIT 1`,
		userID, icon).Scan(&ok)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func bmkBookmarkSearch(ctx context.Context, q bmkSQL, userID, query string, limit int) ([]*bmkRow, error) {
	tokens := searchQueryTokens(query)
	if len(tokens) == 0 {
		return []*bmkRow{}, nil
	}
	clauses := make([]string, 0, len(tokens)+1)
	clauses = append(clauses, "user_id = ? AND deleted_at IS NULL")
	args := make([]any, 0, 1+len(tokens)*7)
	args = append(args, userID)
	for _, token := range tokens {
		pattern := "%" + searchEscapeLike(token) + "%"
		clauses = append(clauses, `(title LIKE ? ESCAPE '\' OR url LIKE ? ESCAPE '\' OR description LIKE ? ESCAPE '\' OR tags_text LIKE ? ESCAPE '\')`)
		args = append(args, pattern, pattern, pattern, pattern)
	}
	scoreSQL, scoreArgs := searchSQLScore([]searchSQLField{
		{Expr: "title", Weight: 10},
		{Expr: "tags_text", Weight: 8},
		{Expr: "url", Weight: 8},
		{Expr: "description", Weight: 4},
	}, tokens)
	args = append(args, scoreArgs...)
	args = append(args, limit)
	rows, err := q.QueryContext(ctx,
		`SELECT `+bmkBookmarkColumns+` FROM bookmark
		 WHERE `+strings.Join(clauses, " AND ")+`
		 ORDER BY `+scoreSQL+` DESC, updated_at DESC, id DESC LIMIT ?`,
		args...)
	return bmkRowsToBookmarks(rows, err)
}

func bmkBookmarkFindOwned(ctx context.Context, q bmkSQL, userID, id string) (*bmkRow, error) {
	row := q.QueryRowContext(ctx,
		"SELECT "+bmkBookmarkColumns+" FROM bookmark WHERE user_id = ? AND id = ? AND deleted_at IS NULL",
		userID, id)
	out, err := bmkScanRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return out, err
}

type bmkCreateRowInput struct {
	ID          string
	UserID      string
	GroupID     *string
	Title       string
	URL         string
	Icon        string
	Description string
	TagsText    string
	Pinned      bool
	SortOrder   int64
	Now         int64
}

func bmkBookmarkCreate(ctx context.Context, q bmkSQL, in bmkCreateRowInput) (*bmkRow, error) {
	var groupArg any
	if in.GroupID != nil {
		groupArg = *in.GroupID
	}
	pinned := 0
	if in.Pinned {
		pinned = 1
	}
	row := q.QueryRowContext(ctx,
		`INSERT INTO bookmark
		   (id, user_id, group_id, title, url, icon, description, tags_text, pinned, sort_order, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 RETURNING `+bmkBookmarkColumns,
		in.ID, in.UserID, groupArg, in.Title, in.URL, in.Icon, in.Description, in.TagsText,
		pinned, in.SortOrder, in.Now, in.Now)
	out, err := bmkScanRow(row)
	if err != nil {
		return nil, fmt.Errorf("创建书签失败: %w", err)
	}
	return out, nil
}

type bmkBookmarkPatch struct {
	GroupID           *string
	GroupSet          bool
	Title             *string
	URL               *string
	Icon              *string
	Description       *string
	TagsText          *string
	Pinned            *bool
	SortOrder         *int64
	ExpectedUpdatedAt *int64
}

func bmkBookmarkUpdate(ctx context.Context, q bmkSQL, userID, id string, patch bmkBookmarkPatch, now int64) (*bmkRow, error) {
	sets := make([]string, 0, 9)
	values := make([]any, 0, 10)
	if patch.GroupSet {
		sets = append(sets, "group_id = ?")
		if patch.GroupID == nil {
			values = append(values, nil)
		} else {
			values = append(values, *patch.GroupID)
		}
	}
	if patch.Title != nil {
		sets = append(sets, "title = ?")
		values = append(values, *patch.Title)
	}
	if patch.URL != nil {
		sets = append(sets, "url = ?")
		values = append(values, *patch.URL)
	}
	if patch.Icon != nil {
		sets = append(sets, "icon = ?")
		values = append(values, *patch.Icon)
	}
	if patch.Description != nil {
		sets = append(sets, "description = ?")
		values = append(values, *patch.Description)
	}
	if patch.TagsText != nil {
		sets = append(sets, "tags_text = ?")
		values = append(values, *patch.TagsText)
	}
	if patch.Pinned != nil {
		sets = append(sets, "pinned = ?")
		if *patch.Pinned {
			values = append(values, 1)
		} else {
			values = append(values, 0)
		}
	}
	if patch.SortOrder != nil {
		sets = append(sets, "sort_order = ?")
		values = append(values, *patch.SortOrder)
	}
	sets = append(sets, "updated_at = ?")
	values = append(values, now)
	where := "id = ? AND user_id = ? AND deleted_at IS NULL"
	values = append(values, id, userID)
	if patch.ExpectedUpdatedAt != nil {
		where += " AND updated_at = ?"
		values = append(values, *patch.ExpectedUpdatedAt)
	}
	row := q.QueryRowContext(ctx,
		"UPDATE bookmark SET "+strings.Join(sets, ", ")+" WHERE "+where+" RETURNING "+bmkBookmarkColumns,
		values...)
	out, err := bmkScanRow(row)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, sql.ErrNoRows
		}
		return nil, fmt.Errorf("更新书签失败: %w", err)
	}
	return out, nil
}

func bmkBookmarkMove(ctx context.Context, q bmkSQL, ids []string, groupID *string, userID string, now int64) (int, error) {
	base, err := bmkBookmarkMaxSortOrder(ctx, q, userID, groupID)
	if err != nil {
		return 0, err
	}
	var groupArg any
	if groupID != nil {
		groupArg = *groupID
	}
	count := 0
	for index, id := range ids {
		res, err := q.ExecContext(ctx,
			`UPDATE bookmark SET group_id = ?, sort_order = ?, updated_at = ?
			 WHERE id = ? AND user_id = ? AND deleted_at IS NULL`,
			groupArg, base+int64(index+1)*1024, now, id, userID)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		count += int(n)
	}
	return count, nil
}

func bmkBookmarkReorder(ctx context.Context, q bmkSQL, ids []string, groupID *string, userID string, now int64) (int, error) {
	var groupArg any
	if groupID != nil {
		groupArg = *groupID
	}
	count := 0
	for index, id := range ids {
		res, err := q.ExecContext(ctx,
			`UPDATE bookmark SET group_id = ?, sort_order = ?, updated_at = ?
			 WHERE id = ? AND user_id = ? AND deleted_at IS NULL`,
			groupArg, int64(index), now, id, userID)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		count += int(n)
	}
	return count, nil
}

func bmkBookmarkFindOwnedMany(ctx context.Context, q bmkSQL, userID string, ids []string) ([]string, error) {
	found := make([]string, 0, len(ids))
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(chunk)), ", ")
		args := make([]any, 0, len(chunk)+1)
		args = append(args, userID)
		for _, item := range chunk {
			args = append(args, item)
		}
		rows, err := q.QueryContext(ctx,
			`SELECT id FROM bookmark WHERE user_id = ? AND deleted_at IS NULL AND id IN (`+placeholders+`)`,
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
			found = append(found, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return found, nil
}

func bmkBookmarkFindTrashedMany(ctx context.Context, q bmkSQL, userID string, ids []string) ([]*bmkRow, error) {
	found := make([]*bmkRow, 0, len(ids))
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(chunk)), ", ")
		args := make([]any, 0, len(chunk)+1)
		args = append(args, userID)
		for _, item := range chunk {
			args = append(args, item)
		}
		rows, err := q.QueryContext(ctx,
			`SELECT `+bmkBookmarkColumns+` FROM bookmark
			 WHERE user_id = ? AND deleted_at IS NOT NULL AND id IN (`+placeholders+`)`,
			args...)
		part, err := bmkRowsToBookmarks(rows, err)
		if err != nil {
			return nil, err
		}
		found = append(found, part...)
	}
	return found, nil
}

func bmkBookmarkTrash(ctx context.Context, q bmkSQL, userID string, ids []string, now int64) (int, error) {
	count := 0
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(chunk)), ", ")
		args := make([]any, 0, len(chunk)+3)
		args = append(args, now, now, userID)
		for _, item := range chunk {
			args = append(args, item)
		}
		res, err := q.ExecContext(ctx,
			`UPDATE bookmark SET deleted_at = ?, pinned = 0, updated_at = ?
			 WHERE user_id = ? AND deleted_at IS NULL AND id IN (`+placeholders+`)`,
			args...)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		count += int(n)
	}
	return count, nil
}

func bmkBookmarkRestore(ctx context.Context, q bmkSQL, userID string, ids []string, groupID *string, now int64) (int, error) {
	base, err := bmkBookmarkMaxSortOrder(ctx, q, userID, groupID)
	if err != nil {
		return 0, err
	}
	var groupArg any
	if groupID != nil {
		groupArg = *groupID
	}
	seen := make(map[string]struct{}, len(ids))
	order := base
	count := 0
	for _, item := range ids {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		order += 1024
		res, err := q.ExecContext(ctx,
			`UPDATE bookmark SET deleted_at = NULL, group_id = ?, sort_order = ?, updated_at = ?
			 WHERE user_id = ? AND deleted_at IS NOT NULL AND id = ?`,
			groupArg, order, now, userID, item)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		count += int(n)
	}
	return count, nil
}

func bmkBookmarkPurge(ctx context.Context, q bmkSQL, userID string, ids []string) (int, error) {
	count := 0
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(chunk)), ", ")
		args := make([]any, 0, len(chunk)+1)
		args = append(args, userID)
		for _, item := range chunk {
			args = append(args, item)
		}
		res, err := q.ExecContext(ctx,
			`DELETE FROM bookmark WHERE user_id = ? AND deleted_at IS NOT NULL AND id IN (`+placeholders+`)`,
			args...)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		count += int(n)
	}
	return count, nil
}

func bmkBookmarkEmptyTrash(ctx context.Context, q bmkSQL, userID string) (int, error) {
	res, err := q.ExecContext(ctx, "DELETE FROM bookmark WHERE user_id = ? AND deleted_at IS NOT NULL", userID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func bmkBookmarkDeleteRow(ctx context.Context, q bmkSQL, userID, id string) (int, error) {
	res, err := q.ExecContext(ctx, "DELETE FROM bookmark WHERE user_id = ? AND id = ?", userID, id)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func bmkBookmarkListActiveKeys(ctx context.Context, q bmkSQL, userID string) ([]struct {
	GroupID *string
	URL     string
}, error) {
	rows, err := q.QueryContext(ctx, "SELECT group_id, url FROM bookmark WHERE user_id = ? AND deleted_at IS NULL", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]struct {
		GroupID *string
		URL     string
	}, 0)
	for rows.Next() {
		var groupID sql.NullString
		var rawURL string
		if err := rows.Scan(&groupID, &rawURL); err != nil {
			return nil, err
		}
		out = append(out, struct {
			GroupID *string
			URL     string
		}{GroupID: bmkStringPtr(groupID), URL: rawURL})
	}
	return out, rows.Err()
}

/* --------------------------------- 限额与分组树 -------------------------------- */

func (s *serverState) bmkLimits() (bookmarks, groups, depth int) {
	cfg := s.config.Get().Limits.Bookmarks
	return cfg.Count, cfg.Groups, cfg.Depth
}

func bmkDepthError(depth int) error {
	return apperr.BadRequest(fmt.Sprintf("分组层级最多 %d 层", depth))
}

func (s *serverState) bmkGroupDepth(ctx context.Context, q bmkSQL, userID, groupID string) (int, error) {
	groups, err := bmkGroupListByUser(ctx, q, userID)
	if err != nil {
		return 0, err
	}
	parents := make(map[string]string, len(groups))
	for _, group := range groups {
		if group.ParentID.Valid {
			parents[group.ID] = group.ParentID.String
		}
	}
	seen := make(map[string]struct{})
	depth := 1
	cursorID := parents[groupID]
	for cursorID != "" {
		if _, ok := seen[cursorID]; ok {
			break
		}
		seen[cursorID] = struct{}{}
		depth++
		cursorID = parents[cursorID]
	}
	return depth, nil
}

func (s *serverState) bmkGroupSubtreeHeight(ctx context.Context, q bmkSQL, userID, groupID string) (int, error) {
	groups, err := bmkGroupListByUser(ctx, q, userID)
	if err != nil {
		return 0, err
	}
	children := make(map[string][]string)
	for _, group := range groups {
		if group.ParentID.Valid {
			children[group.ParentID.String] = append(children[group.ParentID.String], group.ID)
		}
	}
	var height func(id string, seen map[string]bool) int
	height = func(id string, seen map[string]bool) int {
		if seen[id] {
			return 1
		}
		seen[id] = true
		maxHeight := 0
		for _, child := range children[id] {
			if h := height(child, seen); h > maxHeight {
				maxHeight = h
			}
		}
		delete(seen, id)
		return maxHeight + 1
	}
	return height(groupID, map[string]bool{}), nil
}

func (s *serverState) bmkAssertCanCreateBookmark(ctx context.Context, q bmkSQL, userID string) error {
	limits, _, _ := s.bmkLimits()
	count, err := bmkBookmarkCountAll(ctx, q, userID)
	if err != nil {
		return err
	}
	if count >= limits {
		return apperr.BadRequest(fmt.Sprintf("书签数量已达上限（%d 个），请先清空回收站或删除旧书签", limits))
	}
	return nil
}

func (s *serverState) bmkAssertCanCreateGroup(ctx context.Context, q bmkSQL, userID string, parentID *string) error {
	_, groupLimit, depthLimit := s.bmkLimits()
	count, err := bmkGroupCountAll(ctx, q, userID)
	if err != nil {
		return err
	}
	if count >= groupLimit {
		return apperr.BadRequest(fmt.Sprintf("分组数量已达上限（%d 个），请先删除旧分组", groupLimit))
	}
	if parentID != nil {
		depth, err := s.bmkGroupDepth(ctx, q, userID, *parentID)
		if err != nil {
			return err
		}
		if depth+1 > depthLimit {
			return bmkDepthError(depthLimit)
		}
	}
	return nil
}

func (s *serverState) bmkAssertCanFitSubtree(ctx context.Context, q bmkSQL, userID string, parentID *string, subtreeHeight int) error {
	_, _, depthLimit := s.bmkLimits()
	parentDepth := 0
	if parentID != nil {
		var err error
		parentDepth, err = s.bmkGroupDepth(ctx, q, userID, *parentID)
		if err != nil {
			return err
		}
	}
	if parentDepth+subtreeHeight > depthLimit {
		return bmkDepthError(depthLimit)
	}
	return nil
}

func (s *serverState) bmkAssertCanMoveGroup(ctx context.Context, q bmkSQL, userID, groupID string, parentID *string) error {
	height, err := s.bmkGroupSubtreeHeight(ctx, q, userID, groupID)
	if err != nil {
		return err
	}
	return s.bmkAssertCanFitSubtree(ctx, q, userID, parentID, height)
}

func (s *serverState) bmkAssertCanImportBookmarks(ctx context.Context, q bmkSQL, userID string, newBookmarks, newGroups int) error {
	bookmarkLimit, groupLimit, _ := s.bmkLimits()
	if newBookmarks > 0 {
		count, err := bmkBookmarkCountAll(ctx, q, userID)
		if err != nil {
			return err
		}
		if count+newBookmarks > bookmarkLimit {
			return apperr.BadRequest(fmt.Sprintf("导入后会超过书签数量上限（%d 个），请先清理回收站或减少文件", bookmarkLimit))
		}
	}
	if newGroups > 0 {
		count, err := bmkGroupCountAll(ctx, q, userID)
		if err != nil {
			return err
		}
		if count+newGroups > groupLimit {
			return apperr.BadRequest(fmt.Sprintf("导入后会超过分组数量上限（%d 个），请先删除旧分组或减少文件", groupLimit))
		}
	}
	return nil
}

/* --------------------------------- 游标辅助 --------------------------------- */

func bmkReadListCursor(raw, scope string, manual bool) (*bmkListCursor, error) {
	values, err := cursor.Decode(raw, scope)
	if err != nil {
		return nil, err
	}
	invalid := apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
	if len(values) < 3 {
		return nil, invalid
	}
	var sortOrder *int64
	if manual {
		n, ok := values[0].(float64)
		if !ok {
			return nil, invalid
		}
		v := int64(n)
		sortOrder = &v
	} else if values[0] != nil {
		return nil, invalid
	}
	ts, ok := values[1].(float64)
	if !ok {
		return nil, invalid
	}
	idValue, ok := values[2].(string)
	if !ok {
		return nil, invalid
	}
	return &bmkListCursor{SortOrder: sortOrder, Timestamp: int64(ts), ID: idValue}, nil
}

func bmkEncodeListCursor(scope string, row *bmkRow, manual bool) string {
	var first any
	var ts int64
	if manual {
		first = row.SortOrder
		ts = row.UpdatedAt
	} else {
		first = nil
		ts = row.CreatedAt
	}
	encoded, err := cursor.Encode(scope, []cursor.Value{first, ts, row.ID})
	if err != nil {
		return ""
	}
	return encoded
}

func bmkReadTrashCursor(raw, scope string) (*bmkTrashCursor, error) {
	values, err := cursor.Decode(raw, scope)
	if err != nil {
		return nil, err
	}
	invalid := apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
	if len(values) < 2 {
		return nil, invalid
	}
	ts, ok := values[0].(float64)
	if !ok {
		return nil, invalid
	}
	idValue, ok := values[1].(string)
	if !ok {
		return nil, invalid
	}
	return &bmkTrashCursor{DeletedAt: int64(ts), ID: idValue}, nil
}

/* --------------------------------- 图标引用辅助 -------------------------------- */

const (
	bmkIconOwnerType    = "bookmark_icon"
	bmkIconPreviewOwner = "bookmark_icon_preview"
)

func bmkIconPreviewID(userID, hash string) string {
	return userID + ":" + hash
}

func (s *serverState) bmkClaimIconPreview(ctx context.Context, userID, hash string) error {
	if !library.IsBlobHash(hash) {
		return nil
	}
	return s.lib.SetRef(ctx, bmkIconPreviewOwner, bmkIconPreviewID(userID, hash), userID, hash)
}

func (s *serverState) bmkHasIconPreview(ctx context.Context, userID, hash string) bool {
	if !library.IsBlobHash(hash) {
		return false
	}
	return s.lib.RefHash(ctx, bmkIconPreviewOwner, bmkIconPreviewID(userID, hash)) == hash
}

func (s *serverState) bmkReleaseIconPreviewTx(ctx context.Context, tx *sql.Tx, userID, hash string) error {
	if !library.IsBlobHash(hash) {
		return nil
	}
	return s.lib.RemoveRefTx(ctx, tx, bmkIconPreviewOwner, bmkIconPreviewID(userID, hash))
}

func bmkBookmarkTrashByGroups(ctx context.Context, q bmkSQL, userID string, groupIDs []string, now int64) ([]string, error) {
	unique := bmkUniqueStrings(groupIDs)
	trashed := make([]string, 0)
	for _, chunk := range batch.Chunk(unique, batch.InternalBatchSize) {
		placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(chunk)), ", ")
		args := make([]any, 0, len(chunk)+3)
		args = append(args, now, now, userID)
		for _, item := range chunk {
			args = append(args, item)
		}
		rows, err := q.QueryContext(ctx,
			`UPDATE bookmark SET deleted_at = ?, pinned = 0, updated_at = ?
			 WHERE user_id = ? AND deleted_at IS NULL AND group_id IN (`+placeholders+`)
			 RETURNING id`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var idValue string
			if err := rows.Scan(&idValue); err != nil {
				rows.Close()
				return nil, err
			}
			trashed = append(trashed, idValue)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return trashed, nil
}

func (s *serverState) bmkBlobMime(ctx context.Context, hash string) string {
	mime := s.lib.BlobMime(ctx, hash)
	if mime == "" {
		return "application/octet-stream"
	}
	return mime
}

func bmkNow() int64 { return timeutil.NowMs() }

func bmkNewID() string { return id.New() }

func bmkSortIconCandidates(candidates []bmkIconCandidate) {
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].Score > candidates[j].Score
	})
}
