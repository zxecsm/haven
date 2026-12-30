package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

const notificationColumns = "id, user_id, kind, title, body, app, payload, dedupe_key, ref_type, ref_id, read_at, created_at, updated_at"

// notificationPushInput 是通知中心写入接口（与旧 notificationService.push 对齐）。
type notificationPushInput struct {
	UserID    string
	Kind      string
	Title     string
	Body      string
	App       string
	Payload   map[string]any
	DedupeKey string
	RefType   string
	RefID     string
}

type notificationRow struct {
	ID        string
	UserID    string
	Kind      string
	Title     string
	Body      string
	App       string
	Payload   string
	DedupeKey string
	RefType   string
	RefID     string
	ReadAt    *int64
	CreatedAt int64
	UpdatedAt int64
}

type notificationPublic struct {
	ID        string         `json:"id"`
	Kind      string         `json:"kind"`
	Title     string         `json:"title"`
	Body      string         `json:"body"`
	App       string         `json:"app"`
	Payload   map[string]any `json:"payload"`
	RefType   string         `json:"refType"`
	RefID     string         `json:"refId"`
	ReadAt    *int64         `json:"readAt"`
	CreatedAt int64          `json:"createdAt"`
	UpdatedAt int64          `json:"updatedAt"`
}

type notificationNotifyEvent struct {
	Notification notificationPublic `json:"notification"`
}

const (
	notificationSyncRead   = "notify-read"
	notificationSyncRemove = "notify-remove"
	notificationSyncClear  = "notify-clear"
)

// notificationSyncEvent 用于多端同步通知状态变化（已读、删除、清空），
// 与 notificationNotifyEvent 共用 notify 主题，通过 kind 字段区分。
// ids 为空且 kind 为 notify-read 表示全部未读被标记为已读。
type notificationSyncEvent struct {
	Kind   string   `json:"kind"`
	IDs    []string `json:"ids,omitempty"`
	Unread *int     `json:"unread,omitempty"`
}

func (s *serverState) pushNotificationSync(ctx context.Context, userID, kind string, ids []string) {
	if s == nil || userID == "" {
		return
	}
	var unread *int
	if s.notifDBReady() {
		if count, err := s.notifUnread(ctx, userID); err == nil {
			unread = &count
		}
	}
	s.pushToUser(userID, "notify", notificationSyncEvent{Kind: kind, IDs: ids, Unread: unread})
}

type notificationListResult struct {
	Items      []notificationPublic `json:"items"`
	Unread     int                  `json:"unread"`
	HasMore    bool                 `json:"hasMore"`
	NextCursor *string              `json:"nextCursor"`
}

type notificationCursor struct {
	Phase        string
	HasUpdatedAt bool
	UpdatedAt    float64
	ID           string
}

type notifScanner interface {
	Scan(dest ...any) error
}

type notifQueryer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func notifScanNotificationRow(sc notifScanner) (*notificationRow, error) {
	var n notificationRow
	var readAt sql.NullInt64
	err := sc.Scan(
		&n.ID, &n.UserID, &n.Kind, &n.Title, &n.Body, &n.App, &n.Payload,
		&n.DedupeKey, &n.RefType, &n.RefID, &readAt, &n.CreatedAt, &n.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	if readAt.Valid {
		v := readAt.Int64
		n.ReadAt = &v
	}
	return &n, nil
}

func notifParsePayload(raw string) map[string]any {
	out := map[string]any{}
	if strings.TrimSpace(raw) == "" {
		return out
	}
	var value any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&value); err != nil {
		return out
	}
	if m, ok := value.(map[string]any); ok && m != nil {
		return m
	}
	return out
}

func notifToPublic(row *notificationRow) notificationPublic {
	if row == nil {
		return notificationPublic{Payload: map[string]any{}}
	}
	return notificationPublic{
		ID:        row.ID,
		Kind:      row.Kind,
		Title:     row.Title,
		Body:      row.Body,
		App:       row.App,
		Payload:   notifParsePayload(row.Payload),
		RefType:   row.RefType,
		RefID:     row.RefID,
		ReadAt:    row.ReadAt,
		CreatedAt: row.CreatedAt,
		UpdatedAt: row.UpdatedAt,
	}
}

func (s *serverState) notifWarn(msg string, fields ...zap.Field) {
	if s != nil && s.logger != nil {
		s.logger.Warn(msg, fields...)
	}
}

func (s *serverState) notifDebug(msg string, fields ...zap.Field) {
	if s != nil && s.logger != nil {
		s.logger.Debug(msg, fields...)
	}
}

func (s *serverState) notifLimit() int {
	if s != nil && s.config != nil {
		if v := s.config.Get().Limits.Notifications.Max; v > 0 {
			return v
		}
	}
	return 1000
}

func (s *serverState) notifDBReady() bool {
	return s != nil && s.db != nil && s.db.SQL != nil
}

// notificationPush 写入通知、实时推送 notify 事件、裁剪并触发外部转发。
// nil DB/logger 时安全返回。
func (s *serverState) notificationPush(input notificationPushInput) {
	_, _ = s.notificationPushWithOptions(input, 0)
}

// notificationPushWithOptions 是带 forwardHop 的内部实现；返回写入后的公开通知。
func (s *serverState) notificationPushWithOptions(input notificationPushInput, forwardHop int) (notificationPublic, error) {
	if !s.notifDBReady() {
		return notificationPublic{Payload: map[string]any{}}, nil
	}
	ctx := context.Background()
	now := timeutil.NowMs()
	payloadJSON := s.notifPayloadJSON(input)
	row, created, err := notifWrite(ctx, s.db.SQL, input, payloadJSON, now)
	if err != nil {
		return notificationPublic{Payload: map[string]any{}}, err
	}
	pub := notifToPublic(row)
	s.notifAfterWrite(ctx, input.UserID, pub, created, forwardHop)
	return pub, nil
}

func (s *serverState) notifPayloadJSON(input notificationPushInput) string {
	payloadJSON := "{}"
	if input.Payload != nil {
		if data, err := notifJSONMarshal(input.Payload); err == nil {
			payloadJSON = string(data)
		} else {
			s.notifDebug("通知载荷序列化失败", zap.Error(err), zap.String("userId", input.UserID))
		}
	}
	return payloadJSON
}

// notifAfterWrite 执行通知写入事务提交后的副作用：实时推送、裁剪与外部转发。
func (s *serverState) notifAfterWrite(ctx context.Context, userID string, pub notificationPublic, created bool, forwardHop int) {
	if s == nil || !s.notifDBReady() {
		return
	}
	s.pushToUser(userID, "notify", notificationNotifyEvent{Notification: pub})

	if created {
		if keep := s.notifLimit(); keep > 0 {
			if trimErr := notifTrim(ctx, s.db.SQL, userID, keep); trimErr != nil {
				s.notifWarn("通知裁剪失败", zap.String("userId", userID), zap.Error(trimErr))
			}
		}
	}

	// 外部转发失败只记日志，不影响站内通知
	notif := notificationLike{
		Kind:       pub.Kind,
		Title:      pub.Title,
		Body:       pub.Body,
		App:        pub.App,
		Payload:    pub.Payload,
		RefType:    pub.RefType,
		RefID:      pub.RefID,
		CreatedAt:  pub.CreatedAt,
		UpdatedAt:  pub.UpdatedAt,
		ForwardHop: forwardHop,
	}
	target, userErr := s.db.Users.FindByID(ctx, userID)
	if userErr != nil {
		s.notifDebug("外部通知转发准备失败", zap.String("userId", userID), zap.Error(userErr))
	} else if target != nil {
		s.forwardNotification(notif, target)
	}
}

// notifWrite 在给定查询器（*sql.DB 或 *sql.Tx）中写入通知，返回记录与是否新建。
// dedupeKey 非空时先原地合并同用户的未读通知；并发插入由唯一部分索引兜底，
// 遇到唯一冲突后重试更新，保证不会产生重复未读记录。
func notifWrite(ctx context.Context, q notifQueryer, input notificationPushInput, payloadJSON string, now int64) (*notificationRow, bool, error) {
	attempts := 1
	if input.DedupeKey != "" {
		attempts = 3
	}
	for i := 0; i < attempts; i++ {
		if input.DedupeKey != "" {
			row, err := notifUpdateUnreadByDedupe(ctx, q, input.UserID, input.DedupeKey,
				input.Kind, input.Title, input.Body, input.App, payloadJSON,
				input.RefType, input.RefID, now)
			if err != nil {
				return nil, false, err
			}
			if row != nil {
				return row, false, nil
			}
		}
		row, err := notifInsert(ctx, q, id.New(), input.UserID,
			input.Kind, input.Title, input.Body, input.App, payloadJSON, input.DedupeKey,
			input.RefType, input.RefID, now)
		if err == nil {
			return row, true, nil
		}
		if input.DedupeKey == "" || !notifIsUniqueConstraintErr(err) {
			return nil, false, err
		}
	}
	return nil, false, errors.New("notification dedupe conflict")
}

func notifIsUniqueConstraintErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint failed") || strings.Contains(msg, "constraint failed: unique")
}

func notifInsert(ctx context.Context, q notifQueryer, notifID, userID, kind, title, body, app, payload, dedupeKey, refType, refID string, now int64) (*notificationRow, error) {
	row, err := notifScanNotificationRow(q.QueryRowContext(ctx,
		`INSERT INTO notification
			(id, user_id, kind, title, body, app, payload, dedupe_key, ref_type, ref_id, read_at, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?)
		 RETURNING `+notificationColumns,
		notifID, userID, kind, title, body, app, payload, dedupeKey, refType, refID, now, now,
	))
	if err != nil {
		return nil, err
	}
	return row, nil
}

func notifUpdateUnreadByDedupe(ctx context.Context, q notifQueryer, userID, dedupeKey, kind, title, body, app, payload, refType, refID string, now int64) (*notificationRow, error) {
	row, err := notifScanNotificationRow(q.QueryRowContext(ctx,
		`UPDATE notification
		 SET kind = ?, title = ?, body = ?, app = ?, payload = ?,
		     ref_type = ?, ref_id = ?, updated_at = ?
		 WHERE user_id = ? AND dedupe_key = ? AND read_at IS NULL
		 RETURNING `+notificationColumns,
		kind, title, body, app, payload, refType, refID, now, userID, dedupeKey,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return row, nil
}

// notifTrim 每用户最多保留 keep 条：先删最旧的已读，再删最旧的未读。
func notifTrim(ctx context.Context, q notifQueryer, userID string, keep int) error {
	if keep <= 0 {
		return nil
	}
	var total int64
	if err := q.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM notification WHERE user_id = ?", userID).Scan(&total); err != nil {
		return err
	}
	excess := total - int64(keep)
	if excess <= 0 {
		return nil
	}
	res, err := q.ExecContext(ctx,
		`DELETE FROM notification
		 WHERE id IN (
			SELECT id FROM notification
			WHERE user_id = ? AND read_at IS NOT NULL
			ORDER BY updated_at ASC, id ASC
			LIMIT ?
		 )`, userID, excess)
	if err != nil {
		return err
	}
	removed, _ := res.RowsAffected()
	excess -= removed
	if excess <= 0 {
		return nil
	}
	_, err = q.ExecContext(ctx,
		`DELETE FROM notification
		 WHERE id IN (
			SELECT id FROM notification
			WHERE user_id = ? AND read_at IS NULL
			ORDER BY updated_at ASC, id ASC
			LIMIT ?
		 )`, userID, excess)
	return err
}

func notifDecodeCursor(raw string) *notificationCursor {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ":")
	phase := ""
	updatedAtRaw := ""
	notifID := ""
	if len(parts) > 0 {
		phase = parts[0]
	}
	if len(parts) > 1 {
		updatedAtRaw = parts[1]
	}
	if len(parts) > 2 {
		notifID = parts[2]
	}
	if phase != "unread" && phase != "read" {
		return nil
	}
	if updatedAtRaw == "" {
		return &notificationCursor{Phase: phase}
	}
	trimmed := strings.TrimSpace(updatedAtRaw)
	var updatedAt float64
	if trimmed != "" {
		parsed, err := strconv.ParseFloat(trimmed, 64)
		if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
			return nil
		}
		updatedAt = parsed
	}
	if !id.IsUlid(notifID) {
		return nil
	}
	return &notificationCursor{Phase: phase, HasUpdatedAt: true, UpdatedAt: updatedAt, ID: notifID}
}

func notifEncodeCursor(phase string, row *notificationRow) string {
	if row == nil {
		return phase + ":"
	}
	return fmt.Sprintf("%s:%d:%s", phase, row.UpdatedAt, row.ID)
}

func notifListUnread(ctx context.Context, q *sql.DB, userID string, limit int, cursor *notificationCursor) ([]*notificationRow, error) {
	var rows *sql.Rows
	var err error
	if cursor != nil && cursor.HasUpdatedAt {
		rows, err = q.QueryContext(ctx,
			`SELECT `+notificationColumns+` FROM notification
			 WHERE user_id = ? AND read_at IS NULL
			   AND (updated_at < ? OR (updated_at = ? AND id < ?))
			 ORDER BY updated_at DESC, id DESC
			 LIMIT ?`,
			userID, cursor.UpdatedAt, cursor.UpdatedAt, cursor.ID, limit)
	} else {
		rows, err = q.QueryContext(ctx,
			`SELECT `+notificationColumns+` FROM notification
			 WHERE user_id = ? AND read_at IS NULL
			 ORDER BY updated_at DESC, id DESC
			 LIMIT ?`, userID, limit)
	}
	return notifCollectRows(rows, err)
}

func notifListRead(ctx context.Context, q *sql.DB, userID string, limit int, cursor *notificationCursor) ([]*notificationRow, error) {
	var rows *sql.Rows
	var err error
	if cursor != nil && cursor.HasUpdatedAt {
		rows, err = q.QueryContext(ctx,
			`SELECT `+notificationColumns+` FROM notification
			 WHERE user_id = ? AND read_at IS NOT NULL
			   AND (updated_at < ? OR (updated_at = ? AND id < ?))
			 ORDER BY updated_at DESC, id DESC
			 LIMIT ?`,
			userID, cursor.UpdatedAt, cursor.UpdatedAt, cursor.ID, limit)
	} else {
		rows, err = q.QueryContext(ctx,
			`SELECT `+notificationColumns+` FROM notification
			 WHERE user_id = ? AND read_at IS NOT NULL
			 ORDER BY updated_at DESC, id DESC
			 LIMIT ?`, userID, limit)
	}
	return notifCollectRows(rows, err)
}

func notifCollectRows(rows *sql.Rows, err error) ([]*notificationRow, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*notificationRow
	for rows.Next() {
		row, scanErr := notifScanNotificationRow(rows)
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

func notifUnreadCount(ctx context.Context, q *sql.DB, userID string) (int, error) {
	var total int
	if err := q.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM notification WHERE user_id = ? AND read_at IS NULL", userID).Scan(&total); err != nil {
		return 0, err
	}
	return total, nil
}

func (s *serverState) notifList(ctx context.Context, userID string, limit int, rawCursor string) (notificationListResult, error) {
	result := notificationListResult{Items: []notificationPublic{}}
	if !s.notifDBReady() {
		return result, nil
	}
	cursor := notifDecodeCursor(rawCursor)
	collected := make([]*notificationRow, 0)
	hasMore := false
	lastPhase := "unread"
	var nextCursor *string

	if cursor == nil || cursor.Phase == "unread" {
		var unreadCursor *notificationCursor
		if cursor != nil && cursor.HasUpdatedAt {
			unreadCursor = &notificationCursor{HasUpdatedAt: true, UpdatedAt: cursor.UpdatedAt, ID: cursor.ID}
		}
		unread, err := notifListUnread(ctx, s.db.SQL, userID, limit+1, unreadCursor)
		if err != nil {
			return result, err
		}
		if len(unread) > limit {
			collected = append(collected, unread[:limit]...)
			lastPhase = "unread"
			hasMore = true
		} else {
			collected = append(collected, unread...)
			if len(unread) > 0 {
				lastPhase = "unread"
			}
			remaining := limit - len(collected)
			if remaining > 0 {
				read, err := notifListRead(ctx, s.db.SQL, userID, remaining+1, nil)
				if err != nil {
					return result, err
				}
				if len(read) > remaining {
					hasMore = true
				}
				taken := read
				if len(taken) > remaining {
					taken = taken[:remaining]
				}
				collected = append(collected, taken...)
				if len(taken) > 0 {
					lastPhase = "read"
				}
			} else {
				probe, err := notifListRead(ctx, s.db.SQL, userID, 1, nil)
				if err != nil {
					return result, err
				}
				if len(probe) > 0 {
					hasMore = true
					c := notifEncodeCursor("read", nil)
					nextCursor = &c
				}
			}
		}
	} else {
		var readCursor *notificationCursor
		if cursor.HasUpdatedAt {
			readCursor = &notificationCursor{HasUpdatedAt: true, UpdatedAt: cursor.UpdatedAt, ID: cursor.ID}
		}
		read, err := notifListRead(ctx, s.db.SQL, userID, limit+1, readCursor)
		if err != nil {
			return result, err
		}
		if len(read) > limit {
			hasMore = true
		}
		taken := read
		if len(taken) > limit {
			taken = taken[:limit]
		}
		collected = append(collected, taken...)
		if len(taken) > 0 {
			lastPhase = "read"
		}
	}

	if nextCursor == nil && hasMore && len(collected) > 0 {
		c := notifEncodeCursor(lastPhase, collected[len(collected)-1])
		nextCursor = &c
	}

	items := make([]notificationPublic, 0, len(collected))
	for _, row := range collected {
		items = append(items, notifToPublic(row))
	}
	unread, err := notifUnreadCount(ctx, s.db.SQL, userID)
	if err != nil {
		return result, err
	}
	result.Items = items
	result.Unread = unread
	result.HasMore = hasMore
	result.NextCursor = nextCursor
	return result, nil
}

func (s *serverState) notifUnread(ctx context.Context, userID string) (int, error) {
	if !s.notifDBReady() {
		return 0, nil
	}
	return notifUnreadCount(ctx, s.db.SQL, userID)
}

func (s *serverState) notifMarkRead(ctx context.Context, userID, notifID string) (int64, error) {
	if !s.notifDBReady() {
		return 0, nil
	}
	res, err := s.db.SQL.ExecContext(ctx,
		"UPDATE notification SET read_at = ? WHERE id = ? AND user_id = ? AND read_at IS NULL",
		timeutil.NowMs(), notifID, userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *serverState) notifMarkAll(ctx context.Context, userID string) (int64, error) {
	if !s.notifDBReady() {
		return 0, nil
	}
	res, err := s.db.SQL.ExecContext(ctx,
		"UPDATE notification SET read_at = ? WHERE user_id = ? AND read_at IS NULL",
		timeutil.NowMs(), userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func notifCollectIDs(rows *sql.Rows) ([]string, error) {
	ids := make([]string, 0)
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

func (s *serverState) notifMarkKind(ctx context.Context, userID, kind string) ([]string, error) {
	if !s.notifDBReady() {
		return nil, nil
	}
	rows, err := s.db.SQL.QueryContext(ctx,
		"UPDATE notification SET read_at = ? WHERE user_id = ? AND kind = ? AND read_at IS NULL RETURNING id",
		timeutil.NowMs(), userID, kind)
	if err != nil {
		return nil, err
	}
	return notifCollectIDs(rows)
}

func (s *serverState) notifMarkRef(ctx context.Context, userID, kind, refID string) ([]string, error) {
	if !s.notifDBReady() {
		return nil, nil
	}
	rows, err := s.db.SQL.QueryContext(ctx,
		"UPDATE notification SET read_at = ? WHERE user_id = ? AND kind = ? AND ref_id = ? AND read_at IS NULL RETURNING id",
		timeutil.NowMs(), userID, kind, refID)
	if err != nil {
		return nil, err
	}
	return notifCollectIDs(rows)
}

func (s *serverState) notifRemove(ctx context.Context, userID, notifID string) (int64, error) {
	if !s.notifDBReady() {
		return 0, nil
	}
	res, err := s.db.SQL.ExecContext(ctx,
		"DELETE FROM notification WHERE id = ? AND user_id = ?", notifID, userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *serverState) notifClear(ctx context.Context, userID string) (int64, error) {
	if !s.notifDBReady() {
		return 0, nil
	}
	res, err := s.db.SQL.ExecContext(ctx,
		"DELETE FROM notification WHERE user_id = ?", userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
