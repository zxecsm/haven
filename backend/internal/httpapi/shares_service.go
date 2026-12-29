package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/batch"
	"github.com/zxecsm/haven/backend/internal/utils/cursor"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/password"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

type shareCreateInput struct {
	Kind               string
	Target             string
	ExpiresHours       *int64
	Password           string
	AllowPrivateTracks bool
}

type shareUpdateInput struct {
	ExpiresHoursPresent bool
	ExpiresHours        *int64
	Password            *string
	AllowPrivateTracks  *bool
}

const (
	sharePasswordMinLength  = 4
	shareSaveSyncMaxBytes   = int64(8 << 20)
	sharePublicDownloadTTLS = "public, max-age=60"
)

type shareSaveInput struct {
	Name       *string
	BookmarkID *string
	GroupID    *string
	NotebookID *string
	TrackID    *string
	PlaylistID *string
	EntryPath  *string
	DestPath   *string
}

type shareView struct {
	ID                 string `json:"id"`
	Kind               string `json:"kind"`
	Target             string `json:"target"`
	Title              string `json:"title"`
	Token              string `json:"token"`
	URL                string `json:"url"`
	HasPassword        bool   `json:"hasPassword"`
	AllowPrivateTracks bool   `json:"allowPrivateTracks"`
	ExpiresAt          *int64 `json:"expiresAt"`
	CreatedAt          int64  `json:"createdAt"`
	LastAccessAt       *int64 `json:"lastAccessAt"`
	Views              int64  `json:"views"`
	Downloads          int64  `json:"downloads"`
}

type shareMonthlyStats struct {
	Used  int64 `json:"used"`
	Limit int   `json:"limit"`
}

type shareListResponse struct {
	Items      []shareView       `json:"items"`
	Total      int64             `json:"total"`
	Page       int               `json:"page"`
	PageSize   int               `json:"pageSize"`
	NextCursor *string           `json:"nextCursor"`
	Monthly    shareMonthlyStats `json:"monthly"`
}

type shareDownloadTarget struct {
	Abs  string
	Name string
	Rel  string
}

type shareBookmarkPublicItem struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	URL         string   `json:"url"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	IconURL     string   `json:"iconUrl"`
	CreatedAt   int64    `json:"createdAt"`
}

type shareBookmarkPageResponse struct {
	Items      []shareBookmarkPublicItem `json:"items"`
	Total      int                       `json:"total"`
	Page       int                       `json:"page"`
	PageSize   int                       `json:"pageSize"`
	NextCursor *string                   `json:"nextCursor"`
}

func sharePasswordError() error {
	return apperr.New("SHARE_PASSWORD", "需要访问密码", 401, "请输入分享密码")
}

func shareMonthStart(now int64) int64 {
	t := time.UnixMilli(now)
	start := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location())
	return start.UnixMilli()
}

func (s *serverState) shareMonthlyStats(ctx context.Context, userID string, now int64) (shareMonthlyStats, error) {
	used, err := shareCountCreatedSince(ctx, s.db.SQL, userID, shareMonthStart(now))
	if err != nil {
		return shareMonthlyStats{}, err
	}
	limit := 0
	if s.config != nil {
		limit = s.config.Get().Shares.MonthlyLimit
	}
	return shareMonthlyStats{Used: used, Limit: limit}, nil
}

func (s *serverState) shareOptions(ctx context.Context, userID string) (map[string]any, error) {
	monthly, err := s.shareMonthlyStats(ctx, userID, timeutil.NowMs())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"maxExpireDays":     s.shareMaxExpireDays(),
		"monthlyUsed":       monthly.Used,
		"monthlyLimit":      monthly.Limit,
		"passwordMinLength": sharePasswordMinLength,
	}, nil
}

func (s *serverState) shareMaxExpireDays() int {
	if s.config == nil {
		return 365
	}
	days := s.config.Get().Limits.Shares.MaxExpireDays
	if days <= 0 {
		days = 365
	}
	return days
}

func (s *serverState) shareAssertExpireHours(hours int64) error {
	if hours <= 0 {
		return apperr.BadRequest("有效期不合法")
	}
	maxHours := int64(s.shareMaxExpireDays()) * 24
	if hours > maxHours {
		days := maxHours / 24
		if days < 1 {
			days = 1
		}
		return apperr.BadRequest(fmt.Sprintf("有效期不能超过 %d 天", days))
	}
	return nil
}

func (s *serverState) sharePublish(userID string) {
	s.pushToUser(userID, "shares", sharesChangedEvent{Type: "shares"})
}

func (s *serverState) shareLiveTitle(ctx context.Context, row *shareRow) string {
	q := s.db.SQL
	switch row.Kind {
	case shareKindNote:
		note, err := noteFindByID(ctx, q, row.UserID, row.TargetID)
		if err == nil && note != nil {
			if note.Title == "" {
				return "无标题笔记"
			}
			return note.Title
		}
	case shareKindNotebook:
		notebook, err := notebookFindOwned(ctx, q, row.UserID, row.TargetID)
		if err == nil && notebook != nil && notebook.Name != "" {
			return notebook.Name
		}
	case shareKindBookmarkGroup:
		group, err := bmkGroupFindOwned(ctx, q, row.UserID, row.TargetID)
		if err == nil && group != nil && group.Name != "" {
			return group.Name
		}
	case shareKindPlaylist:
		playlist, err := shareMusicFindPlaylist(ctx, q, row.UserID, row.TargetID)
		if err == nil && playlist != nil && playlist.Name != "" {
			return playlist.Name
		}
	}
	return row.Title
}

func shareTitleKey(kind, idValue string) string { return kind + ":" + idValue }

func shareUniqueIDs(ids []string) []string {
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, value := range ids {
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func shareScanTitles(rows *sql.Rows, err error, kind string, out map[string]string) {
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var idValue, title string
		if scanErr := rows.Scan(&idValue, &title); scanErr != nil {
			return
		}
		if kind == shareKindNote && title == "" {
			title = "无标题笔记"
		}
		out[shareTitleKey(kind, idValue)] = title
	}
}

// shareLiveTitleMap 批量读取列表分享的实时标题，避免逐条查询目标表。
func (s *serverState) shareLiveTitleMap(ctx context.Context, userID string, rows []*shareRow) map[string]string {
	out := make(map[string]string, len(rows))
	if len(rows) == 0 {
		return out
	}
	idsByKind := make(map[string][]string, 4)
	for _, row := range rows {
		switch row.Kind {
		case shareKindNote, shareKindNotebook, shareKindBookmarkGroup, shareKindPlaylist:
			idsByKind[row.Kind] = append(idsByKind[row.Kind], row.TargetID)
		}
	}
	q := s.db.SQL
	if ids := shareUniqueIDs(idsByKind[shareKindNote]); len(ids) > 0 {
		args := make([]any, 0, len(ids)+1)
		args = append(args, userID)
		for _, value := range ids {
			args = append(args, value)
		}
		queryRows, err := q.QueryContext(ctx,
			`SELECT n.id, n.title FROM note n
			 WHERE n.user_id = ? AND n.id IN (`+notePlaceholders(len(ids))+`)
			   AND n.status != 'trashed'`,
			args...)
		shareScanTitles(queryRows, err, shareKindNote, out)
	}
	if ids := shareUniqueIDs(idsByKind[shareKindNotebook]); len(ids) > 0 {
		args := make([]any, 0, len(ids)+1)
		args = append(args, userID)
		for _, value := range ids {
			args = append(args, value)
		}
		queryRows, err := q.QueryContext(ctx,
			`SELECT id, name FROM notebook WHERE user_id = ? AND deleted_at IS NULL AND id IN (`+notePlaceholders(len(ids))+`)`,
			args...)
		shareScanTitles(queryRows, err, shareKindNotebook, out)
	}
	if ids := shareUniqueIDs(idsByKind[shareKindBookmarkGroup]); len(ids) > 0 {
		args := make([]any, 0, len(ids)+1)
		args = append(args, userID)
		for _, value := range ids {
			args = append(args, value)
		}
		queryRows, err := q.QueryContext(ctx,
			`SELECT id, name FROM bmk_group WHERE user_id = ? AND id IN (`+notePlaceholders(len(ids))+`)`,
			args...)
		shareScanTitles(queryRows, err, shareKindBookmarkGroup, out)
	}
	if ids := shareUniqueIDs(idsByKind[shareKindPlaylist]); len(ids) > 0 {
		args := make([]any, 0, len(ids)+1)
		args = append(args, userID)
		for _, value := range ids {
			args = append(args, value)
		}
		queryRows, err := q.QueryContext(ctx,
			`SELECT id, name FROM music_playlist WHERE user_id = ? AND deleted_at IS NULL AND id IN (`+notePlaceholders(len(ids))+`)`,
			args...)
		shareScanTitles(queryRows, err, shareKindPlaylist, out)
	}
	return out
}

func (s *serverState) shareToViewWithTitle(ctx context.Context, row *shareRow, title string) shareView {
	return shareView{
		ID:                 row.ID,
		Kind:               row.Kind,
		Target:             row.TargetID,
		Title:              title,
		Token:              row.Token,
		URL:                "/s/" + row.Token,
		HasPassword:        row.PasswordHash != "",
		AllowPrivateTracks: row.AllowPrivateTracks == 1,
		ExpiresAt:          row.ExpiresAt,
		CreatedAt:          row.CreatedAt,
		LastAccessAt:       row.LastAccessAt,
		Views:              row.Views,
		Downloads:          row.Downloads,
	}
}

func (s *serverState) shareToView(ctx context.Context, row *shareRow) shareView {
	return s.shareToViewWithTitle(ctx, row, s.shareLiveTitle(ctx, row))
}

func (s *serverState) shareRowsToViews(ctx context.Context, userID string, rows []*shareRow) []shareView {
	titles := s.shareLiveTitleMap(ctx, userID, rows)
	items := make([]shareView, 0, len(rows))
	for _, row := range rows {
		title, ok := titles[shareTitleKey(row.Kind, row.TargetID)]
		if !ok {
			title = s.shareLiveTitle(ctx, row)
		}
		items = append(items, s.shareToViewWithTitle(ctx, row, title))
	}
	return items
}

func (s *serverState) shareCreate(ctx context.Context, userID string, input *shareCreateInput) (*shareView, error) {
	now := timeutil.NowMs()
	kind := input.Kind
	target := strings.TrimSpace(input.Target)
	title := ""

	switch input.Kind {
	case shareKindFile:
		resolved, err := s.fileResolveExisting(ctx, userID, target)
		if err != nil {
			return nil, err
		}
		if err := shareAssertShareableResolved(resolved); err != nil {
			return nil, err
		}
		if resolved.Rel == "/" {
			return nil, apperr.BadRequest("不能分享根目录")
		}
		target = resolved.Rel
		if resolved.TargetStat != nil && resolved.TargetStat.IsDir() {
			kind = shareKindDir
		} else {
			kind = shareKindFile
		}
		title = fileBaseName(resolved.Rel)
		if title == "" {
			title = "根目录"
		}
	case shareKindNote:
		note, err := noteFindByID(ctx, s.db.SQL, userID, target)
		if err != nil {
			return nil, err
		}
		if note == nil {
			return nil, apperr.NotFound("笔记不存在")
		}
		title = note.Title
		if title == "" {
			title = "无标题笔记"
		}
	case shareKindBookmarkGroup:
		group, err := bmkGroupFindOwned(ctx, s.db.SQL, userID, target)
		if err != nil {
			return nil, err
		}
		if group == nil {
			return nil, apperr.NotFound("分组不存在")
		}
		title = group.Name
	case shareKindPlaylist:
		playlist, err := shareMusicFindPlaylist(ctx, s.db.SQL, userID, target)
		if err != nil {
			return nil, err
		}
		if playlist == nil {
			return nil, apperr.NotFound("歌单不存在")
		}
		title = playlist.Name
	case shareKindNotebook:
		notebook, err := notebookFindOwned(ctx, s.db.SQL, userID, target)
		if err != nil {
			return nil, err
		}
		if notebook == nil {
			return nil, apperr.NotFound("笔记分类不存在")
		}
		title = notebook.Name
	default:
		return nil, apperr.BadRequest("分享类型不正确")
	}

	if input.ExpiresHours != nil {
		if err := s.shareAssertExpireHours(*input.ExpiresHours); err != nil {
			return nil, err
		}
	}
	plainPassword := strings.TrimSpace(input.Password)
	if jsLength(plainPassword) > 128 {
		return nil, apperr.BadRequest("密码过长")
	}
	if plainPassword != "" && jsLength(plainPassword) < sharePasswordMinLength {
		return nil, apperr.BadRequest(fmt.Sprintf("密码至少需要 %d 个字符", sharePasswordMinLength))
	}
	passwordHash := ""
	if plainPassword != "" {
		hash, err := shareHashPassword(plainPassword)
		if err != nil {
			return nil, err
		}
		passwordHash = hash
	}

	monthlyLimit := 0
	if s.config != nil {
		monthlyLimit = s.config.Get().Shares.MonthlyLimit
	}
	row := &shareRow{
		ID:                 id.New(),
		UserID:             userID,
		Kind:               kind,
		TargetID:           target,
		Token:              shareNewToken(),
		Title:              title,
		PasswordHash:       passwordHash,
		AllowPrivateTracks: 0,
		CreatedAt:          now,
	}
	if input.AllowPrivateTracks {
		row.AllowPrivateTracks = 1
	}
	if input.ExpiresHours != nil {
		expires := now + *input.ExpiresHours*3600_000
		row.ExpiresAt = &expires
	}
	var created *shareRow
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if monthlyLimit > 0 {
			used, err := shareCountCreatedSince(ctx, tx, userID, shareMonthStart(now))
			if err != nil {
				return err
			}
			if used >= int64(monthlyLimit) {
				return apperr.BadRequest(fmt.Sprintf("本月最多创建 %d 条分享", monthlyLimit))
			}
		}
		inserted, err := shareInsert(ctx, tx, row)
		if err != nil {
			return err
		}
		created = inserted
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.sharePublish(userID)
	view := s.shareToView(ctx, created)
	return &view, nil
}

func (s *serverState) shareList(ctx context.Context, userID string, kinds []string, kindsPresent bool, page, pageSize int, rawCursor string) (*shareListResponse, error) {
	q := s.db.SQL
	total, err := shareCountByUser(ctx, q, userID, kinds)
	if err != nil {
		return nil, err
	}
	monthly, err := s.shareMonthlyStats(ctx, userID, timeutil.NowMs())
	if err != nil {
		return nil, err
	}
	scope := shareKindsScope(kinds, kindsPresent)

	if rawCursor != "" {
		values, err := cursor.Decode(rawCursor, scope)
		if err != nil {
			return nil, err
		}
		if len(values) < 2 {
			return nil, shareInvalidCursor()
		}
		createdAt, ok := shareCursorNumber(values[0])
		if !ok {
			return nil, shareInvalidCursor()
		}
		idValue, ok := values[1].(string)
		if !ok {
			return nil, shareInvalidCursor()
		}
		rows, err := shareListAfter(ctx, q, userID, kinds, createdAt, idValue, pageSize+1)
		if err != nil {
			return nil, err
		}
		var next *string
		if len(rows) > pageSize {
			rows = rows[:pageSize]
			last := rows[len(rows)-1]
			encoded, err := cursor.Encode(scope, []cursor.Value{last.CreatedAt, last.ID})
			if err != nil {
				return nil, err
			}
			next = &encoded
		}
		items := s.shareRowsToViews(ctx, userID, rows)
		return &shareListResponse{
			Items: items, Total: total, Page: 1, PageSize: pageSize,
			NextCursor: next, Monthly: monthly,
		}, nil
	}

	offset := (page - 1) * pageSize
	rows, err := shareListByUser(ctx, q, userID, kinds, pageSize, offset)
	if err != nil {
		return nil, err
	}
	items := s.shareRowsToViews(ctx, userID, rows)
	var next *string
	if int64(page)*int64(pageSize) < total && len(rows) > 0 {
		last := rows[len(rows)-1]
		encoded, err := cursor.Encode(scope, []cursor.Value{last.CreatedAt, last.ID})
		if err != nil {
			return nil, err
		}
		next = &encoded
	}
	return &shareListResponse{
		Items: items, Total: total, Page: page, PageSize: pageSize,
		NextCursor: next, Monthly: monthly,
	}, nil
}

func (s *serverState) shareUpdate(ctx context.Context, userID, idValue string, input *shareUpdateInput) (*shareView, error) {
	q := s.db.SQL
	row, err := shareFindOwned(ctx, q, userID, idValue)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("分享不存在")
	}
	now := timeutil.NowMs()
	wasExpired := row.ExpiresAt != nil && *row.ExpiresAt <= now
	passwordHash := row.PasswordHash
	if input.Password != nil {
		plain := strings.TrimSpace(*input.Password)
		if jsLength(plain) > 128 {
			return nil, apperr.BadRequest("密码过长")
		}
		if plain != "" && jsLength(plain) < sharePasswordMinLength {
			return nil, apperr.BadRequest(fmt.Sprintf("密码至少需要 %d 个字符", sharePasswordMinLength))
		}
		if plain != "" {
			hash, err := shareHashPassword(plain)
			if err != nil {
				return nil, err
			}
			passwordHash = hash
		} else {
			passwordHash = ""
		}
	}
	allowPrivate := row.AllowPrivateTracks == 1
	if input.AllowPrivateTracks != nil && row.Kind == shareKindPlaylist {
		allowPrivate = *input.AllowPrivateTracks
	}
	expiresAt := row.ExpiresAt
	if input.ExpiresHoursPresent {
		if input.ExpiresHours == nil {
			expiresAt = nil
		} else {
			if err := s.shareAssertExpireHours(*input.ExpiresHours); err != nil {
				return nil, err
			}
			value := now + *input.ExpiresHours*3600_000
			expiresAt = &value
		}
	}
	stillExpired := expiresAt != nil && *expiresAt <= now
	if wasExpired && stillExpired {
		return nil, apperr.BadRequest("分享已过期，请设置新的有效期或改为永久有效")
	}
	token := row.Token
	if wasExpired && !stillExpired {
		// 过期后重新启用时换发新 token，避免旧链接重新生效。
		token = shareNewToken()
	}
	updated, err := shareUpdate(ctx, q, userID, idValue, token, passwordHash, allowPrivate, expiresAt)
	if err != nil {
		return nil, err
	}
	if updated == nil {
		return nil, apperr.NotFound("分享不存在")
	}
	s.sharePublish(userID)
	view := s.shareToView(ctx, updated)
	return &view, nil
}

func (s *serverState) shareRevoke(ctx context.Context, userID, idValue string) error {
	removed, err := shareRemove(ctx, s.db.SQL, userID, idValue, timeutil.NowMs())
	if err != nil {
		return err
	}
	if removed == 0 {
		return apperr.NotFound("分享不存在")
	}
	s.sharePublish(userID)
	return nil
}

func (s *serverState) shareRevokeMany(ctx context.Context, userID string, ids []string) (int64, error) {
	unique := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, item := range ids {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		unique = append(unique, item)
	}
	now := timeutil.NowMs()
	var removed int64
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		for _, item := range unique {
			n, err := shareRemove(ctx, tx, userID, item, now)
			if err != nil {
				return err
			}
			removed += n
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if removed > 0 {
		s.sharePublish(userID)
	}
	return removed, nil
}

func (s *serverState) shareCleanupRevokedShares(ctx context.Context) (int64, error) {
	now := timeutil.NowMs()
	prunedRevoked, revokedUsers, err := sharePruneRevoked(ctx, s.db.SQL, shareMonthStart(now))
	if err != nil {
		return 0, err
	}
	prunedExpired, expiredUsers, err := sharePruneExpired(ctx, s.db.SQL, now-s.revokedShareRetentionMs())
	if err != nil {
		return prunedRevoked, err
	}
	affected := make(map[string]struct{}, len(revokedUsers)+len(expiredUsers))
	for _, userID := range revokedUsers {
		affected[userID] = struct{}{}
	}
	for _, userID := range expiredUsers {
		affected[userID] = struct{}{}
	}
	for userID := range affected {
		s.sharePublish(userID)
	}
	return prunedRevoked + prunedExpired, nil
}

// sharePathFold 在大小写不敏感文件系统上按忽略大小写的方式比较路径，
// 避免不同大小写引用同一路径时漏撤销分享。
func sharePathFold(value string) string {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.ToLower(value)
	}
	return value
}

func shareIsSameOrInside(pathValue, changed string) bool {
	p := sharePathFold(pathValue)
	c := sharePathFold(changed)
	return p == c || (c != "/" && strings.HasPrefix(p, c+"/"))
}

// shareRevokeFileSharesForPaths 可供文件改名/移动/删除/覆盖路径时接入的撤销辅助。
func (s *serverState) shareRevokeFileSharesForPaths(ctx context.Context, userID string, paths []string) (int, error) {
	changed := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, p := range paths {
		if p == "" {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		changed = append(changed, p)
	}
	if len(changed) == 0 {
		return 0, nil
	}
	targets, err := shareListActiveFileTargets(ctx, s.db.SQL, userID)
	if err != nil {
		return 0, err
	}
	if len(targets) == 0 {
		return 0, nil
	}
	now := timeutil.NowMs()
	removed := 0
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		for _, row := range targets {
			matched := false
			for _, p := range changed {
				if shareIsSameOrInside(row.TargetID, p) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
			n, err := shareRemove(ctx, tx, userID, row.ID, now)
			if err != nil {
				return err
			}
			removed += int(n)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if removed > 0 {
		s.sharePublish(userID)
	}
	return removed, nil
}

/* ------------------------------ 公开访问服务 ------------------------------ */

func (s *serverState) shareResolve(ctx context.Context, token string) (*shareRow, error) {
	row, err := shareFindByToken(ctx, s.db.SQL, token)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("分享不存在或已取消")
	}
	if row.ExpiresAt != nil && *row.ExpiresAt <= timeutil.NowMs() {
		return nil, apperr.NotFound("分享链接已过期")
	}
	owner, err := s.db.Users.FindByID(ctx, row.UserID)
	if err != nil {
		return nil, err
	}
	if owner == nil || owner.Status != "active" {
		return nil, apperr.NotFound("分享不存在或已取消")
	}
	return row, nil
}

func (s *serverState) shareAssertPassword(row *shareRow, plain string, unlocked bool, captcha *captchaAnswer) error {
	if row.PasswordHash == "" || unlocked {
		return nil
	}
	if plain == "" {
		return sharePasswordError()
	}
	sec := config.SecurityConfig{}
	if s.config != nil {
		sec = s.config.Get().Security
	}
	if s.shareGuard.required(row.Token, sec) {
		if err := s.requireCaptcha(captcha, "SHARE_CAPTCHA_REQUIRED", "SHARE_CAPTCHA_INVALID"); err != nil {
			return err
		}
	}
	matched := false
	ok, err := password.Verify(plain, row.PasswordHash)
	if err == nil {
		matched = ok
	}
	if !matched {
		s.shareGuard.fail(row.Token, sec)
		return sharePasswordError()
	}
	s.shareGuard.success(row.Token)
	return nil
}

func (s *serverState) sharePublicOwner(ctx context.Context, row *shareRow) any {
	owner, err := s.db.Users.FindByID(ctx, row.UserID)
	if err != nil || owner == nil {
		return nil
	}
	displayName := owner.DisplayName
	if displayName == "" {
		displayName = owner.Username
	}
	avatar := ""
	if owner.Avatar != "" {
		avatar = fmt.Sprintf("/api/public/shares/%s/owner/avatar?v=%d", row.Token, owner.UpdatedAt)
	}
	return map[string]any{
		"displayName": displayName,
		"username":    owner.Username,
		"avatar":      avatar,
	}
}

func (s *serverState) sharePublicBase(ctx context.Context, row *shareRow, viewerID string) map[string]any {
	return map[string]any{
		"share": map[string]any{
			"kind":        row.Kind,
			"title":       s.shareLiveTitle(ctx, row),
			"createdAt":   row.CreatedAt,
			"expiresAt":   row.ExpiresAt,
			"hasPassword": row.PasswordHash != "",
		},
		"owner":         s.sharePublicOwner(ctx, row),
		"viewerIsOwner": viewerID != "" && viewerID == row.UserID,
	}
}

func shareSplitNoteTags(tagsText string) []string {
	if tagsText == "" {
		return []string{}
	}
	return strings.Split(tagsText, " ")
}

func shareSplitBookmarkTags(tagsText string) []string {
	return bmkSplitTags(tagsText)
}

func shareAssertShareablePath(rel string) error {
	first := ""
	for _, seg := range strings.Split(rel, "/") {
		if seg != "" {
			first = seg
			break
		}
	}
	switch strings.ToLower(first) {
	case ".haven":
		return apperr.NotFound("分享路径不存在")
	}
	return nil
}

func shareAssertShareableResolved(resolved *fileResolved) error {
	if resolved == nil {
		return apperr.NotFound("分享路径不存在")
	}
	if err := shareAssertShareablePath(resolved.Rel); err != nil {
		return err
	}
	if !fileIsWithinRoot(resolved.RootReal, resolved.Real) {
		return apperr.NotFound("分享路径不存在")
	}
	rel, err := filepath.Rel(resolved.RootReal, resolved.Real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return apperr.NotFound("分享路径不存在")
	}
	slash := filepath.ToSlash(rel)
	first := strings.Split(slash, "/")[0]
	switch strings.ToLower(first) {
	case ".haven":
		return apperr.NotFound("分享路径不存在")
	}
	return nil
}

func (s *serverState) shareResolveDirRoot(ctx context.Context, row *shareRow) (string, error) {
	resolved, err := s.fileResolveExisting(ctx, row.UserID, row.TargetID)
	if err != nil || resolved == nil || resolved.TargetStat == nil || !resolved.TargetStat.IsDir() {
		return "", apperr.NotFound("分享的目录不存在")
	}
	if err := shareAssertShareableResolved(resolved); err != nil {
		return "", err
	}
	return resolved.Real, nil
}

func shareAssertWithinShare(shareRootReal string, resolved *fileResolved) error {
	if err := shareAssertShareableResolved(resolved); err != nil {
		return err
	}
	if resolved == nil || !fileIsWithinRoot(shareRootReal, resolved.Real) {
		return apperr.NotFound("分享路径不存在")
	}
	return nil
}

func shareEntryView(entry fileEntry, prefix string) map[string]any {
	relPath := entry.Path
	if strings.HasPrefix(entry.Path, prefix) {
		relPath = entry.Path[len(prefix):]
	} else {
		relPath = entry.Name
	}
	return map[string]any{
		"name":    entry.Name,
		"relPath": relPath,
		"kind":    entry.Kind,
		"size":    entry.Size,
		"mtime":   entry.Mtime,
		"mime":    entry.Mime,
		"ext":     entry.Ext,
	}
}

func (s *serverState) sharePublicDirListing(ctx context.Context, row *shareRow, relPath *string, page, pageSize int, cursorRaw string, showHidden bool) (map[string]any, error) {
	currentRel := ""
	if relPath != nil {
		normalized, err := fileNormalizeRelRead(*relPath)
		if err != nil {
			return nil, err
		}
		currentRel = strings.TrimPrefix(normalized, "/")
	}
	target := row.TargetID
	if currentRel != "" {
		base := row.TargetID
		if base == "/" {
			base = ""
		}
		normalized, err := fileNormalizeRelRead(base + "/" + currentRel)
		if err != nil {
			return nil, err
		}
		target = normalized
	}
	shareRootReal, err := s.shareResolveDirRoot(ctx, row)
	if err != nil {
		return nil, err
	}
	resolved, err := s.fileResolveExisting(ctx, row.UserID, target)
	if err != nil || resolved == nil || resolved.TargetStat == nil || !resolved.TargetStat.IsDir() {
		return nil, apperr.NotFound("分享的目录不存在")
	}
	if err := shareAssertWithinShare(shareRootReal, resolved); err != nil {
		return nil, err
	}
	listing, err := s.fileList(ctx, row.UserID, target, fileListOptions{
		Page: page, PageSize: pageSize, Cursor: cursorRaw, ShowHidden: showHidden,
	})
	if err != nil {
		return nil, err
	}
	prefix := row.TargetID
	if prefix == "/" {
		prefix = "/"
	} else {
		prefix += "/"
	}
	entries := make([]map[string]any, 0, len(listing.Entries))
	for _, entry := range listing.Entries {
		entries = append(entries, shareEntryView(entry, prefix))
	}
	return map[string]any{
		"path":       currentRel,
		"entries":    entries,
		"total":      listing.Total,
		"page":       listing.Page,
		"pageSize":   listing.PageSize,
		"nextCursor": listing.NextCursor,
	}, nil
}

func (s *serverState) sharePublicView(ctx context.Context, token, plainPassword string, captcha *captchaAnswer, relPath *string, unlocked bool, page, pageSize int, cursorRaw string, showHidden bool, viewerID string) (map[string]any, error) {
	row, err := s.shareResolve(ctx, token)
	if err != nil {
		return nil, err
	}
	if err := s.shareAssertPassword(row, plainPassword, unlocked, captcha); err != nil {
		return nil, err
	}
	if row.Kind == shareKindFile {
		resolved, err := s.fileResolveExisting(ctx, row.UserID, row.TargetID)
		if err != nil || resolved == nil || resolved.TargetStat == nil || !resolved.TargetStat.Mode().IsRegular() {
			return nil, apperr.NotFound("分享的文件不存在")
		}
		if err := shareAssertShareableResolved(resolved); err != nil {
			return nil, err
		}
		_ = shareTouch(ctx, s.db.SQL, row.ID, timeutil.NowMs())
		payload := s.sharePublicBase(ctx, row, viewerID)
		payload["path"] = ""
		payload["entries"] = []map[string]any{}
		payload["total"] = 0
		payload["page"] = page
		payload["pageSize"] = pageSize
		payload["nextCursor"] = nil
		return payload, nil
	}
	if row.Kind == shareKindDir {
		listing, err := s.sharePublicDirListing(ctx, row, relPath, page, pageSize, cursorRaw, showHidden)
		if err != nil {
			return nil, err
		}
		if (relPath == nil || *relPath == "") && cursorRaw == "" && page == 1 {
			_ = shareTouch(ctx, s.db.SQL, row.ID, timeutil.NowMs())
		}
		payload := s.sharePublicBase(ctx, row, viewerID)
		for k, v := range listing {
			payload[k] = v
		}
		return payload, nil
	}
	payload := s.sharePublicBase(ctx, row, viewerID)
	switch row.Kind {
	case shareKindNote:
		note, err := noteFindByID(ctx, s.db.SQL, row.UserID, row.TargetID)
		if err != nil {
			return nil, err
		}
		if note == nil {
			return nil, apperr.NotFound("分享的笔记不存在")
		}
		payload["note"] = map[string]any{
			"id":        note.ID,
			"title":     note.Title,
			"content":   note.Content,
			"tags":      shareSplitNoteTags(note.TagsText),
			"updatedAt": note.UpdatedAt,
		}
	case shareKindNotebook:
		notebook, err := notebookFindOwned(ctx, s.db.SQL, row.UserID, row.TargetID)
		if err != nil {
			return nil, err
		}
		if notebook == nil {
			return nil, apperr.NotFound("分享的笔记分类不存在")
		}
		payload["notebook"] = map[string]any{
			"id":        notebook.ID,
			"name":      notebook.Name,
			"updatedAt": notebook.UpdatedAt,
		}
	case shareKindBookmarkGroup:
		groupPayload, err := s.shareBookmarkGroupPayload(ctx, row)
		if err != nil {
			return nil, err
		}
		for k, v := range groupPayload {
			payload[k] = v
		}
	case shareKindPlaylist:
		playlistPayload, err := s.shareMusicPublicPlaylistPayload(ctx, row, viewerID)
		if err != nil {
			return nil, err
		}
		for k, v := range playlistPayload {
			payload[k] = v
		}
	}
	_ = shareTouch(ctx, s.db.SQL, row.ID, timeutil.NowMs())
	return payload, nil
}

/* ------------------------------ 公开书签分组 ------------------------------ */

type shareBookmarkGroupContext struct {
	Group  *bmkGroupRow
	Groups []*bmkGroupRow
	IDs    map[string]bool
}

func (s *serverState) shareBookmarkGroupContext(ctx context.Context, row *shareRow) (*shareBookmarkGroupContext, error) {
	q := s.db.SQL
	group, err := bmkGroupFindOwned(ctx, q, row.UserID, row.TargetID)
	if err != nil {
		return nil, err
	}
	if group == nil {
		return nil, apperr.NotFound("分享的分组不存在")
	}
	groups, err := bmkGroupListByUser(ctx, q, row.UserID)
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{group.ID: true}
	grew := true
	for grew {
		grew = false
		for _, item := range groups {
			if item.ParentID.Valid && ids[item.ParentID.String] && !ids[item.ID] {
				ids[item.ID] = true
				grew = true
			}
		}
	}
	filtered := make([]*bmkGroupRow, 0, len(groups))
	for _, item := range groups {
		if ids[item.ID] {
			filtered = append(filtered, item)
		}
	}
	return &shareBookmarkGroupContext{Group: group, Groups: filtered, IDs: ids}, nil
}

func shareBookmarkCountByGroups(ctx context.Context, q shareQuerier, ownerID string, groupIDs []string) (int64, error) {
	if len(groupIDs) == 0 {
		return 0, nil
	}
	var total int64
	for _, chunk := range batch.Chunk(groupIDs, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+1)
		args = append(args, ownerID)
		for _, g := range chunk {
			args = append(args, g)
		}
		var count int64
		if err := q.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM bookmark
			 WHERE user_id = ? AND deleted_at IS NULL AND group_id IN (`+notePlaceholders(len(chunk))+`)`,
			args...).Scan(&count); err != nil {
			return 0, err
		}
		total += count
	}
	return total, nil
}

func shareCompareManualBookmark(a, b *bmkRow) bool {
	if a.SortOrder != b.SortOrder {
		return a.SortOrder < b.SortOrder
	}
	if a.UpdatedAt != b.UpdatedAt {
		return a.UpdatedAt > b.UpdatedAt
	}
	if a.ID != b.ID {
		return a.ID > b.ID
	}
	return false
}

func shareBookmarkListPageByGroups(ctx context.Context, q shareQuerier, ownerID string, groupIDs []string, limit, offset int) ([]*bmkRow, int64, error) {
	if len(groupIDs) == 0 {
		return []*bmkRow{}, 0, nil
	}
	total, err := shareBookmarkCountByGroups(ctx, q, ownerID, groupIDs)
	if err != nil {
		return nil, 0, err
	}
	rows := make([]*bmkRow, 0)
	fetchLimit := offset + limit
	for _, chunk := range batch.Chunk(groupIDs, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+2)
		args = append(args, ownerID)
		for _, g := range chunk {
			args = append(args, g)
		}
		args = append(args, fetchLimit)
		part, err := bmkRowsToBookmarks(q.QueryContext(ctx,
			`SELECT `+bmkBookmarkColumns+` FROM bookmark
			 WHERE user_id = ? AND deleted_at IS NULL AND group_id IN (`+notePlaceholders(len(chunk))+`)
			 ORDER BY sort_order, updated_at DESC, id DESC
			 LIMIT ?`, args...))
		if err != nil {
			return nil, 0, err
		}
		rows = append(rows, part...)
	}
	sort.SliceStable(rows, func(i, j int) bool { return shareCompareManualBookmark(rows[i], rows[j]) })
	if offset >= len(rows) {
		return []*bmkRow{}, total, nil
	}
	end := offset + limit
	if end > len(rows) {
		end = len(rows)
	}
	return rows[offset:end], total, nil
}

func shareBookmarkListAfterGroups(ctx context.Context, q shareQuerier, ownerID string, groupIDs []string, sortOrder, timestamp int64, idValue string, limit int) ([]*bmkRow, error) {
	if len(groupIDs) == 0 {
		return []*bmkRow{}, nil
	}
	rows := make([]*bmkRow, 0)
	for _, chunk := range batch.Chunk(groupIDs, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+6)
		args = append(args, ownerID)
		for _, g := range chunk {
			args = append(args, g)
		}
		args = append(args, sortOrder, sortOrder, timestamp, timestamp, idValue, limit)
		part, err := bmkRowsToBookmarks(q.QueryContext(ctx,
			`SELECT `+bmkBookmarkColumns+` FROM bookmark
			 WHERE user_id = ? AND deleted_at IS NULL AND group_id IN (`+notePlaceholders(len(chunk))+`)
			   AND (sort_order > ? OR (sort_order = ? AND (updated_at < ? OR (updated_at = ? AND id < ?))))
			 ORDER BY sort_order, updated_at DESC, id DESC
			 LIMIT ?`, args...))
		if err != nil {
			return nil, err
		}
		rows = append(rows, part...)
	}
	sort.SliceStable(rows, func(i, j int) bool { return shareCompareManualBookmark(rows[i], rows[j]) })
	if len(rows) > limit {
		rows = rows[:limit]
	}
	return rows, nil
}

func (s *serverState) shareBookmarkGroupPayload(ctx context.Context, row *shareRow) (map[string]any, error) {
	ctxInfo, err := s.shareBookmarkGroupContext(ctx, row)
	if err != nil {
		return nil, err
	}
	groupIDs := make([]string, 0, len(ctxInfo.IDs))
	for gid := range ctxInfo.IDs {
		groupIDs = append(groupIDs, gid)
	}
	total, err := shareBookmarkCountByGroups(ctx, s.db.SQL, row.UserID, groupIDs)
	if err != nil {
		return nil, err
	}
	groups := make([]map[string]any, 0, len(ctxInfo.Groups))
	for _, item := range ctxInfo.Groups {
		var parentID any
		if item.ParentID.Valid {
			parentID = item.ParentID.String
		}
		groups = append(groups, map[string]any{
			"id":       item.ID,
			"name":     item.Name,
			"parentId": parentID,
		})
	}
	return map[string]any{
		"group": map[string]any{
			"id":   ctxInfo.Group.ID,
			"name": ctxInfo.Group.Name,
			"icon": ctxInfo.Group.Icon,
		},
		"groups": groups,
		"total":  total,
	}, nil
}

func (s *serverState) sharePublicBookmarkItem(row *shareRow, item *bmkRow) shareBookmarkPublicItem {
	iconURL := ""
	if item.Icon != "" {
		iconURL = fmt.Sprintf("/api/public/shares/%s/icon/%s", row.Token, item.ID)
	}
	return shareBookmarkPublicItem{
		ID:          item.ID,
		Title:       item.Title,
		URL:         item.URL,
		Description: item.Description,
		Tags:        shareSplitBookmarkTags(item.TagsText),
		IconURL:     iconURL,
		CreatedAt:   item.CreatedAt,
	}
}

func (s *serverState) sharePublicBookmarkPage(ctx context.Context, token string, page, pageSize int, plainPassword string, unlocked bool, cursorRaw string) (*shareBookmarkPageResponse, error) {
	row, err := s.shareResolve(ctx, token)
	if err != nil {
		return nil, err
	}
	if err := s.shareAssertPassword(row, plainPassword, unlocked, nil); err != nil {
		return nil, err
	}
	if row.Kind != shareKindBookmarkGroup {
		return nil, apperr.NotFound("分享不是书签")
	}
	ctxInfo, err := s.shareBookmarkGroupContext(ctx, row)
	if err != nil {
		return nil, err
	}
	groupIDs := make([]string, 0, len(ctxInfo.IDs))
	for gid := range ctxInfo.IDs {
		groupIDs = append(groupIDs, gid)
	}
	scope := "public:bookmarks:" + row.ID
	if cursorRaw != "" {
		values, err := cursor.Decode(cursorRaw, scope)
		if err != nil {
			return nil, err
		}
		invalid := shareInvalidCursor()
		if len(values) < 3 {
			return nil, invalid
		}
		sortOrder, ok1 := shareCursorNumber(values[0])
		timestamp, ok2 := shareCursorNumber(values[1])
		idValue, ok3 := values[2].(string)
		if !ok1 || !ok2 || !ok3 {
			return nil, invalid
		}
		rows, err := shareBookmarkListAfterGroups(ctx, s.db.SQL, row.UserID, groupIDs, sortOrder, timestamp, idValue, pageSize+1)
		if err != nil {
			return nil, err
		}
		total, err := shareBookmarkCountByGroups(ctx, s.db.SQL, row.UserID, groupIDs)
		if err != nil {
			return nil, err
		}
		var next *string
		if len(rows) > pageSize {
			rows = rows[:pageSize]
			last := rows[len(rows)-1]
			encoded, err := cursor.Encode(scope, []cursor.Value{last.SortOrder, last.UpdatedAt, last.ID})
			if err != nil {
				return nil, err
			}
			next = &encoded
		}
		items := make([]shareBookmarkPublicItem, 0, len(rows))
		for _, item := range rows {
			items = append(items, s.sharePublicBookmarkItem(row, item))
		}
		return &shareBookmarkPageResponse{
			Items: items, Total: int(total), Page: 1, PageSize: pageSize, NextCursor: next,
		}, nil
	}
	offset := (page - 1) * pageSize
	rows, total, err := shareBookmarkListPageByGroups(ctx, s.db.SQL, row.UserID, groupIDs, pageSize, offset)
	if err != nil {
		return nil, err
	}
	var next *string
	if int64(page)*int64(pageSize) < total && len(rows) > 0 {
		last := rows[len(rows)-1]
		encoded, err := cursor.Encode(scope, []cursor.Value{last.SortOrder, last.UpdatedAt, last.ID})
		if err != nil {
			return nil, err
		}
		next = &encoded
	}
	items := make([]shareBookmarkPublicItem, 0, len(rows))
	for _, item := range rows {
		items = append(items, s.sharePublicBookmarkItem(row, item))
	}
	return &shareBookmarkPageResponse{
		Items: items, Total: int(total), Page: page, PageSize: pageSize, NextCursor: next,
	}, nil
}

func (s *serverState) sharePublicBookmarkIcon(ctx context.Context, token, bookmarkID string, unlocked bool) (string, error) {
	row, err := s.shareResolve(ctx, token)
	if err != nil {
		return "", err
	}
	if row.PasswordHash != "" && !unlocked {
		return "", sharePasswordError()
	}
	if row.Kind != shareKindBookmarkGroup {
		return "", apperr.NotFound("分享不是书签")
	}
	ctxInfo, err := s.shareBookmarkGroupContext(ctx, row)
	if err != nil {
		return "", err
	}
	bookmark, err := bmkBookmarkFindOwned(ctx, s.db.SQL, row.UserID, bookmarkID)
	if err != nil {
		return "", err
	}
	if bookmark == nil || !bookmark.GroupID.Valid || !ctxInfo.IDs[bookmark.GroupID.String] {
		return "", apperr.NotFound("图标不存在")
	}
	if bookmark.Icon == "" {
		return "", apperr.NotFound("图标不存在")
	}
	if !library.IsBlobHash(bookmark.Icon) {
		return "", apperr.BadRequest("图标格式不正确")
	}
	return s.paths.BlobPath(bookmark.Icon), nil
}

/* ------------------------------ 公开笔记分类 ------------------------------ */

func shareNotebookSubtreeSet(ctx context.Context, q shareQuerier, userID, rootID string) (map[string]bool, error) {
	all, err := notebookListByUser(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	children := make(map[string][]string)
	for _, item := range all {
		if item.ParentID != nil {
			children[*item.ParentID] = append(children[*item.ParentID], item.ID)
		}
	}
	ids := map[string]bool{rootID: true}
	queue := []string{rootID}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		for _, child := range children[current] {
			if ids[child] {
				continue
			}
			ids[child] = true
			queue = append(queue, child)
		}
	}
	return ids, nil
}

// shareNotebookNoteInSubtree 校验笔记自身及其全部祖先笔记都属于分享分类子树，
// 防御历史上父子分类不一致的脏数据被公开分享暴露。
func shareNotebookNoteInSubtree(ctx context.Context, q shareQuerier, userID string, note *noteRow, subtree map[string]bool) (bool, error) {
	seen := make(map[string]bool)
	current := note
	for current != nil && !seen[current.ID] {
		seen[current.ID] = true
		if current.NotebookID == nil || !subtree[*current.NotebookID] {
			return false, nil
		}
		if current.ParentNoteID == nil {
			return true, nil
		}
		parent, err := noteFindByID(ctx, q, userID, *current.ParentNoteID)
		if err != nil {
			return false, err
		}
		if parent == nil {
			return false, nil
		}
		current = parent
	}
	return false, nil
}

func (s *serverState) sharePublicNotebookChildren(ctx context.Context, token string, parentID *string, cursorRaw, plainPassword string, unlocked bool) (*noteTreeChildrenResponse, error) {
	row, err := s.shareResolve(ctx, token)
	if err != nil {
		return nil, err
	}
	if err := s.shareAssertPassword(row, plainPassword, unlocked, nil); err != nil {
		return nil, err
	}
	if row.Kind != shareKindNotebook {
		return nil, apperr.NotFound("分享不是笔记分类")
	}
	root, err := notebookFindOwned(ctx, s.db.SQL, row.UserID, row.TargetID)
	if err != nil {
		return nil, err
	}
	if root == nil {
		return nil, apperr.NotFound("分享的笔记分类不存在")
	}
	target := root.ID
	parentType := "folder"
	if parentID != nil && *parentID != "" {
		folder, err := notebookFindOwned(ctx, s.db.SQL, row.UserID, *parentID)
		if err != nil {
			return nil, err
		}
		if folder != nil {
			subtree, err := shareNotebookSubtreeSet(ctx, s.db.SQL, row.UserID, root.ID)
			if err != nil {
				return nil, err
			}
			if !subtree[*parentID] {
				return nil, apperr.NotFound("分类不存在")
			}
			target = *parentID
		} else {
			note, err := noteFindByID(ctx, s.db.SQL, row.UserID, *parentID)
			if err != nil {
				return nil, err
			}
			if note == nil || note.NotebookID == nil {
				return nil, apperr.NotFound("笔记不存在")
			}
			subtree, err := shareNotebookSubtreeSet(ctx, s.db.SQL, row.UserID, root.ID)
			if err != nil {
				return nil, err
			}
			inSubtree, err := shareNotebookNoteInSubtree(ctx, s.db.SQL, row.UserID, note, subtree)
			if err != nil {
				return nil, err
			}
			if !inSubtree {
				return nil, apperr.NotFound("笔记不存在")
			}
			target = *parentID
			parentType = "note"
		}
	}
	return s.noteTreeChildren(ctx, row.UserID, &treeChildrenQuery{
		ParentType: parentType, ParentID: &target, Cursor: cursorRaw, Limit: 50,
	})
}

func (s *serverState) sharePublicNotebookNote(ctx context.Context, token, noteID string, unlocked bool) (map[string]any, error) {
	row, err := s.shareResolve(ctx, token)
	if err != nil {
		return nil, err
	}
	if row.PasswordHash != "" && !unlocked {
		return nil, sharePasswordError()
	}
	if row.Kind != shareKindNotebook {
		return nil, apperr.NotFound("分享不是笔记分类")
	}
	root, err := notebookFindOwned(ctx, s.db.SQL, row.UserID, row.TargetID)
	if err != nil {
		return nil, err
	}
	if root == nil {
		return nil, apperr.NotFound("分享的笔记分类不存在")
	}
	note, err := noteFindByID(ctx, s.db.SQL, row.UserID, noteID)
	if err != nil {
		return nil, err
	}
	if note == nil || note.NotebookID == nil {
		return nil, apperr.NotFound("笔记不存在")
	}
	subtree, err := shareNotebookSubtreeSet(ctx, s.db.SQL, row.UserID, root.ID)
	if err != nil {
		return nil, err
	}
	inSubtree, err := shareNotebookNoteInSubtree(ctx, s.db.SQL, row.UserID, note, subtree)
	if err != nil {
		return nil, err
	}
	if !inSubtree {
		return nil, apperr.NotFound("笔记不存在")
	}
	return map[string]any{
		"note": map[string]any{
			"id":        note.ID,
			"title":     note.Title,
			"content":   note.Content,
			"tags":      shareSplitNoteTags(note.TagsText),
			"updatedAt": note.UpdatedAt,
		},
	}, nil
}

/* ------------------------------ 公开下载 ------------------------------ */

func (s *serverState) sharePublicDownload(ctx context.Context, row *shareRow, relPath *string, unlocked bool) (*shareDownloadTarget, error) {
	if err := s.shareAssertPassword(row, "", unlocked, nil); err != nil {
		return nil, err
	}
	if row.Kind != shareKindFile && row.Kind != shareKindDir {
		return nil, apperr.NotFound("分享不是文件")
	}
	target := row.TargetID
	shareRootReal := ""
	if row.Kind == shareKindDir {
		if relPath == nil || *relPath == "" {
			return nil, apperr.BadRequest("缺少文件路径")
		}
		rootReal, err := s.shareResolveDirRoot(ctx, row)
		if err != nil {
			return nil, err
		}
		shareRootReal = rootReal
		base := row.TargetID
		if base == "/" {
			base = ""
		}
		trimmed := strings.TrimLeft(*relPath, "/")
		normalized, err := fileNormalizeRelRead(base + "/" + trimmed)
		if err != nil {
			return nil, err
		}
		target = normalized
	} else if relPath != nil && *relPath != "" {
		return nil, apperr.BadRequest("文件分享不需要路径")
	}
	resolved, err := s.fileResolveExisting(ctx, row.UserID, target)
	if err != nil {
		return nil, err
	}
	if shareRootReal != "" {
		if err := shareAssertWithinShare(shareRootReal, resolved); err != nil {
			return nil, err
		}
	} else {
		if err := shareAssertShareableResolved(resolved); err != nil {
			return nil, err
		}
	}
	if resolved.TargetStat == nil || !resolved.TargetStat.Mode().IsRegular() {
		return nil, apperr.BadRequest("不是文件")
	}
	_ = shareCountDownload(ctx, s.db.SQL, row.ID, timeutil.NowMs())
	return &shareDownloadTarget{
		Abs:  resolved.Real,
		Name: fileBaseName(resolved.Rel),
		Rel:  resolved.Rel,
	}, nil
}

/* ------------------------------ 保存分享 ------------------------------ */

func (s *serverState) shareSanitizeSharedIcon(ctx context.Context, icon string) string {
	if icon == "" || !library.IsBlobHash(icon) {
		return ""
	}
	mime := strings.ToLower(s.lib.BlobMime(ctx, icon))
	if !strings.HasPrefix(mime, "image/") {
		return ""
	}
	return icon
}

func (s *serverState) shareSaveShared(ctx context.Context, token, userID string, input *shareSaveInput, plainPassword string, unlocked bool) (map[string]any, error) {
	row, err := s.shareResolve(ctx, token)
	if err != nil {
		return nil, err
	}
	if err := s.shareAssertPassword(row, plainPassword, unlocked, nil); err != nil {
		return nil, err
	}
	if row.UserID == userID {
		return nil, apperr.BadRequest("不能保存自己的分享")
	}
	switch row.Kind {
	case shareKindNote:
		return s.shareSaveNote(ctx, row, userID, input.NotebookID)
	case shareKindPlaylist:
		allowPrivate := row.AllowPrivateTracks == 1
		if input.TrackID != nil && *input.TrackID != "" {
			track, err := s.shareMusicSaveTrack(ctx, userID, row.TargetID, *input.TrackID, allowPrivate, input.PlaylistID)
			if err != nil {
				return nil, err
			}
			return map[string]any{"kind": "track", "track": track}, nil
		}
		playlist, err := s.shareMusicCopyPlaylist(ctx, userID, row.TargetID, allowPrivate, input.Name, input.PlaylistID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"kind": "playlist", "playlist": playlist}, nil
	case shareKindBookmarkGroup:
		return s.shareSaveBookmarks(ctx, row, userID, input.BookmarkID, input.GroupID)
	case shareKindFile, shareKindDir:
		destPath := "/"
		if input.DestPath != nil && *input.DestPath != "" {
			destPath = *input.DestPath
		}
		return s.shareSaveFile(ctx, row, userID, destPath, input.EntryPath)
	default:
		return nil, apperr.NotFound("分享类型不支持保存")
	}
}

func (s *serverState) shareSaveNote(ctx context.Context, row *shareRow, userID string, notebookID *string) (map[string]any, error) {
	note, err := noteFindByID(ctx, s.db.SQL, row.UserID, row.TargetID)
	if err != nil {
		return nil, err
	}
	if note == nil {
		return nil, apperr.NotFound("分享的笔记不存在")
	}
	detail, err := s.noteCreate(ctx, userID, &noteCreateInput{
		Title:      note.Title,
		Content:    note.Content,
		Tags:       shareSplitNoteTags(note.TagsText),
		NotebookID: notebookID,
	}, true, true)
	if err != nil {
		return nil, err
	}
	return map[string]any{"kind": "note", "note": detail}, nil
}

type shareBookmarkSourceGroup struct {
	ID       string
	ParentID *string
	Name     string
}

type shareBookmarkSourceItem struct {
	GroupID     *string
	Title       string
	URL         string
	Description string
	Tags        []string
	CreatedAt   int64
	Icon        string
}

func (s *serverState) shareSaveBookmarks(ctx context.Context, row *shareRow, userID string, bookmarkID, groupID *string) (map[string]any, error) {
	ctxInfo, err := s.shareBookmarkGroupContext(ctx, row)
	if err != nil {
		return nil, err
	}
	if bookmarkID != nil && *bookmarkID != "" {
		source, err := bmkBookmarkFindOwned(ctx, s.db.SQL, row.UserID, *bookmarkID)
		if err != nil {
			return nil, err
		}
		if source == nil || !source.GroupID.Valid || !ctxInfo.IDs[source.GroupID.String] {
			return nil, apperr.NotFound("分享的书签不存在")
		}
		icon := s.shareSanitizeSharedIcon(ctx, source.Icon)
		title := source.Title
		description := source.Description
		bookmark, err := s.bmkInsertBookmark(ctx, userID, bmkCreateInput{
			URL:         source.URL,
			Title:       &title,
			GroupID:     groupID,
			Description: &description,
			Tags:        shareSplitBookmarkTags(source.TagsText),
		}, icon, false)
		if err != nil {
			return nil, err
		}
		return map[string]any{"kind": "bookmark", "bookmark": bookmark}, nil
	}

	if groupID != nil && *groupID != "" {
		parent, err := bmkGroupFindOwned(ctx, s.db.SQL, userID, *groupID)
		if err != nil {
			return nil, err
		}
		if parent == nil {
			return nil, apperr.BadRequest("分组不存在")
		}
	}
	groups := make([]shareBookmarkSourceGroup, 0, len(ctxInfo.Groups))
	for _, item := range ctxInfo.Groups {
		var parent *string
		if item.ParentID.Valid {
			v := item.ParentID.String
			parent = &v
		}
		groups = append(groups, shareBookmarkSourceGroup{ID: item.ID, ParentID: parent, Name: item.Name})
	}
	allBookmarks, err := bmkBookmarkListByUser(ctx, s.db.SQL, row.UserID)
	if err != nil {
		return nil, err
	}
	sourceItems := make([]shareBookmarkSourceItem, 0)
	for _, item := range allBookmarks {
		if !item.GroupID.Valid || !ctxInfo.IDs[item.GroupID.String] {
			continue
		}
		gid := item.GroupID.String
		sourceItems = append(sourceItems, shareBookmarkSourceItem{
			GroupID:     &gid,
			Title:       item.Title,
			URL:         item.URL,
			Description: item.Description,
			Tags:        shareSplitBookmarkTags(item.TagsText),
			CreatedAt:   item.CreatedAt,
			Icon:        item.Icon,
		})
	}
	result, err := s.shareCopySharedBookmarkGroup(ctx, userID, ctxInfo.Group.ID, ctxInfo.Group.Name, groups, sourceItems, groupID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"kind":      "bookmarks",
		"group":     bmkToPublicGroup(result.Group),
		"bookmarks": result.Bookmarks,
	}, nil
}

type shareSharedGroupCopyResult struct {
	Group     *bmkGroupRow
	Bookmarks int
}

func (s *serverState) shareUniqueGroupName(ctx context.Context, q shareQuerier, userID string, parentID *string, base string) (string, error) {
	groups, err := bmkGroupListByUser(ctx, q, userID)
	if err != nil {
		return "", err
	}
	names := make(map[string]bool)
	for _, group := range groups {
		if bmkNullStringEqual(group.ParentID, parentID) {
			names[group.Name] = true
		}
	}
	trimmed := bmkSliceJS(strings.TrimSpace(base), 64)
	if trimmed == "" {
		trimmed = "分享分组"
	}
	if !names[trimmed] {
		return trimmed, nil
	}
	for index := 2; index < 1000; index++ {
		candidate := bmkSliceJS(fmt.Sprintf("%s（%d）", trimmed, index), 64)
		if !names[candidate] {
			return candidate, nil
		}
	}
	return bmkSliceJS(trimmed, 56) + "（分享）", nil
}

func (s *serverState) shareCopySharedBookmarkGroup(ctx context.Context, userID, rootID, rootName string, groups []shareBookmarkSourceGroup, bookmarks []shareBookmarkSourceItem, parentID *string) (*shareSharedGroupCopyResult, error) {
	if len(groups) == 0 {
		return nil, apperr.BadRequest("分享分组结构不完整")
	}
	groupsByID := make(map[string]shareBookmarkSourceGroup, len(groups))
	for _, group := range groups {
		if group.ID == "" {
			return nil, apperr.BadRequest("分享分组结构不完整")
		}
		if _, ok := groupsByID[group.ID]; ok {
			return nil, apperr.BadRequest("分享分组结构不完整")
		}
		groupsByID[group.ID] = group
	}
	if _, ok := groupsByID[rootID]; !ok {
		return nil, apperr.BadRequest("分享分组结构不完整")
	}
	children := make(map[string][]string)
	for _, group := range groups {
		if group.ID == rootID {
			continue
		}
		if group.ParentID == nil || *group.ParentID == "" {
			return nil, apperr.BadRequest("分享分组结构不完整")
		}
		if _, ok := groupsByID[*group.ParentID]; !ok {
			return nil, apperr.BadRequest("分享分组结构不完整")
		}
		children[*group.ParentID] = append(children[*group.ParentID], group.ID)
	}
	visited := make(map[string]bool)
	stack := []string{rootID}
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if visited[current] {
			return nil, apperr.BadRequest("分享分组结构不完整")
		}
		visited[current] = true
		for _, child := range children[current] {
			stack = append(stack, child)
		}
	}
	if len(visited) != len(groups) {
		return nil, apperr.BadRequest("分享分组结构不完整")
	}
	var height func(node string, seen map[string]bool) int
	height = func(node string, seen map[string]bool) int {
		if seen[node] {
			return 1
		}
		seen[node] = true
		maxHeight := 0
		for _, child := range children[node] {
			if h := height(child, seen); h > maxHeight {
				maxHeight = h
			}
		}
		delete(seen, node)
		return maxHeight + 1
	}
	subtreeHeight := height(rootID, map[string]bool{})
	if err := s.bmkAssertCanFitSubtree(ctx, s.db.SQL, userID, parentID, subtreeHeight); err != nil {
		return nil, err
	}
	filtered := make([]shareBookmarkSourceItem, 0, len(bookmarks))
	for _, bookmark := range bookmarks {
		normalized, err := bmkNormalizeURL(bookmark.URL)
		if err != nil {
			continue
		}
		bookmark.URL = normalized
		bookmark.Icon = s.shareSanitizeSharedIcon(ctx, bookmark.Icon)
		filtered = append(filtered, bookmark)
	}
	if err := s.bmkAssertCanImportBookmarks(ctx, s.db.SQL, userID, len(filtered), len(groups)); err != nil {
		return nil, err
	}
	now := timeutil.NowMs()
	mapping := make(map[string]string)
	var rootRow *bmkGroupRow
	var txErr = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if parentID != nil && *parentID != "" {
			parent, err := bmkGroupFindOwned(ctx, tx, userID, *parentID)
			if err != nil {
				return err
			}
			if parent == nil {
				return apperr.BadRequest("父分组不存在")
			}
		}
		groupSeq := int64(0)
		var createSubtree func(sourceID string, targetParent *string) error
		createSubtree = func(sourceID string, targetParent *string) error {
			src, ok := groupsByID[sourceID]
			if !ok {
				return apperr.BadRequest("分享分组结构不完整")
			}
			name := ""
			if sourceID == rootID {
				uniqueName, err := s.shareUniqueGroupName(ctx, tx, userID, targetParent, rootName)
				if err != nil {
					return err
				}
				name = uniqueName
			} else {
				trimmed := bmkSliceJS(strings.TrimSpace(src.Name), 64)
				if trimmed == "" {
					trimmed = "未命名分组"
				}
				name = trimmed
			}
			row, err := bmkGroupCreate(ctx, tx, bmkNewID(), userID, targetParent, name, now+groupSeq, now)
			if err != nil {
				return err
			}
			groupSeq++
			mapping[sourceID] = row.ID
			if sourceID == rootID {
				rootRow = row
			}
			for _, childID := range children[sourceID] {
				childParent := row.ID
				if err := createSubtree(childID, &childParent); err != nil {
					return err
				}
			}
			return nil
		}
		if err := createSubtree(rootID, parentID); err != nil {
			return err
		}
		counters := make(map[string]int)
		for _, bookmark := range filtered {
			var newGroupID *string
			if bookmark.GroupID != nil {
				if mapped, ok := mapping[*bookmark.GroupID]; ok {
					v := mapped
					newGroupID = &v
				}
			}
			key := ""
			if newGroupID != nil {
				key = *newGroupID
			}
			order := counters[key]
			counters[key] = order + 1
			tags := bmkNormalizeTags(bookmark.Tags)
			icon := bookmark.Icon
			newID := bmkNewID()
			title := bmkSliceJS(strings.TrimSpace(bookmark.Title), 200)
			if title == "" {
				title = bookmark.URL
			}
			description := bmkSliceJS(strings.TrimSpace(bookmark.Description), 2000)
			if _, err := bmkBookmarkCreate(ctx, tx, bmkCreateRowInput{
				ID: newID, UserID: userID, GroupID: newGroupID, Title: title, URL: bookmark.URL,
				Icon: icon, Description: description, TagsText: strings.Join(tags, " "),
				Pinned: false, SortOrder: int64(order+1) * 1024, Now: now,
			}); err != nil {
				return err
			}
			if icon != "" {
				if err := s.lib.SetRefTx(ctx, tx, bmkIconOwnerType, newID, userID, icon); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}
	if rootRow == nil {
		return nil, apperr.BadRequest("分享分组结构不完整")
	}
	s.bmkEmit(userID, map[string]any{
		"kind":      "bookmarks-imported",
		"groups":    len(groups),
		"bookmarks": len(filtered),
		"skipped":   len(bookmarks) - len(filtered),
	})
	return &shareSharedGroupCopyResult{Group: rootRow, Bookmarks: len(filtered)}, nil
}

/* ------------------------------ 保存文件 ------------------------------ */

func shareIsReservedShareName(name string) bool {
	switch strings.ToLower(name) {
	case ".haven":
		return true
	}
	return false
}

func shareChooseUniqueDirName(destAbs, base string) string {
	name := base
	if _, err := os.Lstat(filepath.Join(destAbs, name)); errors.Is(err, os.ErrNotExist) {
		return name
	}
	for index := 2; index < 1000; index++ {
		candidate := fmt.Sprintf("%s (%d)", base, index)
		if _, err := os.Lstat(filepath.Join(destAbs, candidate)); errors.Is(err, os.ErrNotExist) {
			return candidate
		}
	}
	return fmt.Sprintf("%s (%d)", base, 1000)
}

func (s *serverState) shareCopyFileToDest(ctx context.Context, destUserID, destRelDir, desiredName, sourceAbs string, conflictRename bool, tctx *taskRunContext) (string, string, error) {
	dest, err := s.fileResolveExistingDir(ctx, destUserID, destRelDir)
	if err != nil {
		return "", "", err
	}
	if err := fileAssertReadableName(desiredName); err != nil {
		return "", "", err
	}
	if err := fileAssertCanCreateAt(dest.Rel, desiredName); err != nil {
		return "", "", err
	}
	name := desiredName
	if conflictRename {
		name = fileUniqueNameIn(dest.Abs, desiredName)
	} else if _, err := os.Lstat(filepath.Join(dest.Abs, desiredName)); err == nil {
		return "", "", apperr.Conflict("同名文件已存在：" + desiredName)
	}
	targetRel, err := fileJoinRelRead(dest.Rel, name)
	if err != nil {
		return "", "", err
	}
	target, err := s.fileResolveNewTargetRead(ctx, destUserID, targetRel)
	if err != nil {
		return "", "", err
	}
	if err := fileCopyPath(sourceAbs, target.Abs, tctx, name, true); err != nil {
		if fileIsExistsErr(err) {
			return "", "", apperr.Conflict("同名文件已存在：" + name)
		}
		return "", "", err
	}
	s.fileMarkChanged(destUserID, target.Rel)
	return target.Rel, name, nil
}

func (s *serverState) shareCopyDirectoryTree(ctx context.Context, destUserID string, sourceAbs, destRel string, topLevel bool, tctx *taskRunContext) error {
	if err := tctx.ThrowIfAborted(); err != nil {
		return err
	}
	entries, err := os.ReadDir(sourceAbs)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := tctx.ThrowIfAborted(); err != nil {
			return err
		}
		childAbs := filepath.Join(sourceAbs, entry.Name())
		info, err := os.Lstat(childAbs)
		if err != nil {
			continue
		}
		if fileInfoIsSymlink(info) {
			continue
		}
		if topLevel && shareIsReservedShareName(entry.Name()) {
			continue
		}
		if info.IsDir() {
			created, err := s.fileCreateDir(ctx, destUserID, destRel, entry.Name(), false)
			if err != nil {
				return err
			}
			if err := s.shareCopyDirectoryTree(ctx, destUserID, childAbs, created.Path, false, tctx); err != nil {
				return err
			}
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		_, name, err := s.shareCopyFileToDest(ctx, destUserID, destRel, entry.Name(), childAbs, false, tctx)
		if err != nil {
			return err
		}
		size := info.Size()
		tctx.Add(taskProgressAdd{Files: 1, Bytes: size, Detail: taskStrPtr("保存 " + name)})
	}
	return nil
}

func (s *serverState) shareSaveFilesPath(ctx context.Context, destUserID, sourceUserID, sourceRel, destRel string, tctx *taskRunContext, guard func(*fileResolved) error) (map[string]any, error) {
	source, err := s.fileResolveExisting(ctx, sourceUserID, sourceRel)
	if err != nil {
		return nil, err
	}
	if guard != nil {
		if err := guard(source); err != nil {
			return nil, err
		}
	}
	if source == nil || source.TargetStat == nil {
		return nil, apperr.NotFound("分享的路径不存在")
	}
	if source.TargetStat.Mode().IsRegular() {
		name := fileBaseName(source.Rel)
		targetRel, savedName, err := s.shareCopyFileToDest(ctx, destUserID, destRel, name, source.Real, true, tctx)
		if err != nil {
			return nil, err
		}
		tctx.Add(taskProgressAdd{Files: 1, Bytes: source.TargetStat.Size(), Detail: taskStrPtr("保存 " + savedName)})
		return map[string]any{"kind": "file", "path": targetRel, "name": savedName}, nil
	}
	if !source.TargetStat.IsDir() {
		return nil, apperr.BadRequest("分享路径不是普通文件或目录")
	}
	dest, err := s.fileResolveExistingDir(ctx, destUserID, destRel)
	if err != nil {
		return nil, err
	}
	base := fileBaseName(source.Rel)
	if base == "" {
		base = "分享文件夹"
	}
	targetName := shareChooseUniqueDirName(dest.Abs, base)
	root, err := s.fileCreateDir(ctx, destUserID, dest.Rel, targetName, false)
	if err != nil {
		return nil, err
	}
	if err := s.shareCopyDirectoryTree(ctx, destUserID, source.Real, root.Path, true, tctx); err != nil {
		return nil, err
	}
	s.fileMarkChanged(destUserID, root.Path)
	return map[string]any{"kind": "dir", "path": root.Path, "name": root.Name}, nil
}

func (s *serverState) shareStartSaveFileTask(ctx context.Context, row *shareRow, userID, sourceRel, destPath string, guard func(*fileResolved) error) map[string]any {
	title := fmt.Sprintf("保存分享「%s」", s.shareLiveTitle(ctx, row))
	task := s.taskStart(userID, taskStartOptions{App: "files", Type: "copy", Title: title}, func(tctx *taskRunContext) (any, error) {
		return s.shareSaveFilesPath(tctx, userID, row.UserID, sourceRel, destPath, tctx, guard)
	})
	return map[string]any{"kind": "task", "task": task}
}

func (s *serverState) shareSaveFile(ctx context.Context, row *shareRow, userID, destPath string, entryPath *string) (map[string]any, error) {
	if err := shareAssertShareablePath(row.TargetID); err != nil {
		return nil, err
	}
	if row.Kind == shareKindFile {
		resolved, err := s.fileResolveExisting(ctx, row.UserID, row.TargetID)
		if err != nil {
			return nil, err
		}
		if err := shareAssertShareableResolved(resolved); err != nil {
			return nil, err
		}
		if resolved.TargetStat != nil && resolved.TargetStat.Size() > shareSaveSyncMaxBytes {
			return s.shareStartSaveFileTask(ctx, row, userID, row.TargetID, destPath, shareAssertShareableResolved), nil
		}
		result, err := s.shareSaveFilesPath(ctx, userID, row.UserID, row.TargetID, destPath, nil, shareAssertShareableResolved)
		if err != nil {
			return nil, err
		}
		return map[string]any{"kind": "file", "result": result}, nil
	}
	shareRootReal, err := s.shareResolveDirRoot(ctx, row)
	if err != nil {
		return nil, err
	}
	sourceRel := row.TargetID
	if entryPath != nil && *entryPath != "" {
		normalizedEntry, err := fileNormalizeRelRead(*entryPath)
		if err != nil {
			return nil, err
		}
		base := row.TargetID
		if base == "/" {
			base = ""
		}
		sourceRel, err = fileNormalizeRelRead(base + "/" + strings.TrimPrefix(normalizedEntry, "/"))
		if err != nil {
			return nil, err
		}
	}
	if err := shareAssertShareablePath(sourceRel); err != nil {
		return nil, err
	}
	guard := func(current *fileResolved) error {
		return shareAssertWithinShare(shareRootReal, current)
	}
	if entryPath != nil && *entryPath != "" {
		resolved, err := s.fileResolveExisting(ctx, row.UserID, sourceRel)
		if err != nil {
			return nil, err
		}
		if err := shareAssertWithinShare(shareRootReal, resolved); err != nil {
			return nil, err
		}
		if resolved.TargetStat != nil && resolved.TargetStat.Mode().IsRegular() {
			if resolved.TargetStat.Size() > shareSaveSyncMaxBytes {
				return s.shareStartSaveFileTask(ctx, row, userID, sourceRel, destPath, guard), nil
			}
			result, err := s.shareSaveFilesPath(ctx, userID, row.UserID, sourceRel, destPath, nil, guard)
			if err != nil {
				return nil, err
			}
			return map[string]any{"kind": "file", "result": result}, nil
		}
	} else {
		resolved, err := s.fileResolveExisting(ctx, row.UserID, sourceRel)
		if err != nil {
			return nil, err
		}
		if err := shareAssertWithinShare(shareRootReal, resolved); err != nil {
			return nil, err
		}
	}
	return s.shareStartSaveFileTask(ctx, row, userID, sourceRel, destPath, guard), nil
}

/* ------------------------------ 小工具 ------------------------------ */

func shareClampPageSize(size int, def, max int) int {
	if size <= 0 {
		size = def
	}
	if max > 0 && size > max {
		size = max
	}
	return size
}

func shareParseInt64Value(v any) (int64, bool) {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) || math.Trunc(x) != x {
			return 0, false
		}
		return int64(x), true
	case int64:
		return x, true
	case int:
		return int64(x), true
	default:
		return 0, false
	}
}
