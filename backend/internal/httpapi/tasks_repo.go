package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

type taskDBWrite struct {
	ID         string
	UserID     string
	App        string
	Type       string
	Title      string
	Detail     string
	Status     string
	FilesDone  int64
	FilesTotal *int64
	BytesDone  int64
	BytesTotal *int64
	ItemsDone  int64
	ItemsTotal *int64
	Error      string
	Result     *string
	CreatedAt  int64
	StartedAt  *int64
	FinishedAt *int64
}

type taskDBRow struct {
	ID         string
	UserID     string
	App        string
	Type       string
	Title      string
	Detail     string
	Status     string
	FilesDone  int64
	FilesTotal *int64
	BytesDone  int64
	BytesTotal *int64
	ItemsDone  int64
	ItemsTotal *int64
	Error      string
	Result     sql.NullString
	CreatedAt  int64
	StartedAt  *int64
	FinishedAt *int64
}

type taskSQLScanner interface {
	Scan(dest ...any) error
}

func taskI64Arg(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

func taskStrArg(v *string) any {
	if v == nil {
		return nil
	}
	return *v
}

func taskNullI64(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	return taskI64Ptr(v.Int64)
}

const taskSelectColumns = `id, user_id, app, type, title, detail, status,
       files_done, files_total, bytes_done, bytes_total,
       items_done, items_total, error, result,
       created_at, started_at, finished_at`

func taskScanDBRow(sc taskSQLScanner) (*taskDBRow, error) {
	var row taskDBRow
	var filesTotal, bytesTotal, itemsTotal, startedAt, finishedAt sql.NullInt64
	err := sc.Scan(
		&row.ID, &row.UserID, &row.App, &row.Type, &row.Title, &row.Detail, &row.Status,
		&row.FilesDone, &filesTotal, &row.BytesDone, &bytesTotal,
		&row.ItemsDone, &itemsTotal, &row.Error, &row.Result,
		&row.CreatedAt, &startedAt, &finishedAt,
	)
	if err != nil {
		return nil, err
	}
	row.FilesTotal = taskNullI64(filesTotal)
	row.BytesTotal = taskNullI64(bytesTotal)
	row.ItemsTotal = taskNullI64(itemsTotal)
	row.StartedAt = taskNullI64(startedAt)
	row.FinishedAt = taskNullI64(finishedAt)
	return &row, nil
}

func taskRepoInsert(database *db.DB, in taskDBWrite) error {
	if database == nil || database.SQL == nil {
		return nil
	}
	_, err := database.SQL.ExecContext(context.Background(), `INSERT INTO task (
         id, user_id, app, type, title, detail, status,
         files_done, files_total, bytes_done, bytes_total,
         items_done, items_total, error, result,
         created_at, started_at, finished_at
       ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		in.ID, in.UserID, in.App, in.Type, in.Title, in.Detail, in.Status,
		in.FilesDone, taskI64Arg(in.FilesTotal), in.BytesDone, taskI64Arg(in.BytesTotal),
		in.ItemsDone, taskI64Arg(in.ItemsTotal), in.Error, taskStrArg(in.Result),
		in.CreatedAt, taskI64Arg(in.StartedAt), taskI64Arg(in.FinishedAt),
	)
	return err
}

func taskRepoUpdate(database *db.DB, in taskDBWrite) error {
	if database == nil || database.SQL == nil {
		return nil
	}
	_, err := database.SQL.ExecContext(context.Background(), `UPDATE task SET
         app = ?, type = ?, title = ?, status = ?,
         files_done = ?, files_total = ?, bytes_done = ?, bytes_total = ?,
         items_done = ?, items_total = ?, detail = ?, error = ?,
         result = ?, started_at = ?, finished_at = ?
       WHERE id = ? AND user_id = ?`,
		in.App, in.Type, in.Title, in.Status,
		in.FilesDone, taskI64Arg(in.FilesTotal), in.BytesDone, taskI64Arg(in.BytesTotal),
		in.ItemsDone, taskI64Arg(in.ItemsTotal), in.Detail, in.Error,
		taskStrArg(in.Result), taskI64Arg(in.StartedAt), taskI64Arg(in.FinishedAt),
		in.ID, in.UserID,
	)
	return err
}

func taskRepoList(database *db.DB, userID string, limit int) ([]*taskDBRow, error) {
	if database == nil || database.SQL == nil {
		return nil, nil
	}
	rows, err := database.SQL.QueryContext(context.Background(), `SELECT `+taskSelectColumns+`
       FROM task
       WHERE user_id = ?
       ORDER BY created_at DESC
       LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*taskDBRow
	for rows.Next() {
		row, err := taskScanDBRow(rows)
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

func taskRepoFind(database *db.DB, userID, taskID string) (*taskDBRow, error) {
	if database == nil || database.SQL == nil {
		return nil, nil
	}
	row, err := taskScanDBRow(database.SQL.QueryRowContext(context.Background(),
		`SELECT `+taskSelectColumns+` FROM task WHERE user_id = ? AND id = ?`, userID, taskID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return row, nil
}

func taskRepoMarkInterrupted(database *db.DB, now int64) (int64, error) {
	if database == nil || database.SQL == nil {
		return 0, nil
	}
	res, err := database.SQL.ExecContext(context.Background(), `UPDATE task
       SET status = 'interrupted', finished_at = ?
       WHERE status IN ('queued', 'running')`, now)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func taskRepoClearFinished(database *db.DB, userID string) (int64, error) {
	if database == nil || database.SQL == nil {
		return 0, nil
	}
	res, err := database.SQL.ExecContext(context.Background(), `DELETE FROM task
       WHERE user_id = ?
         AND status IN ('done', 'error', 'cancelled', 'interrupted')`, userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func taskRepoRemove(database *db.DB, userID, taskID string) (int64, error) {
	if database == nil || database.SQL == nil {
		return 0, nil
	}
	res, err := database.SQL.ExecContext(context.Background(),
		`DELETE FROM task WHERE user_id = ? AND id = ?`, userID, taskID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func taskRepoTrim(database *db.DB, userID string, keep int) error {
	if database == nil || database.SQL == nil {
		return nil
	}
	_, err := database.SQL.ExecContext(context.Background(), `DELETE FROM task
       WHERE user_id = ?
         AND id NOT IN (
           SELECT id FROM task WHERE user_id = ? ORDER BY created_at DESC LIMIT ?
         )`, userID, userID, keep)
	return err
}

func taskRowToView(row *taskDBRow) taskView {
	hasResult := row.Result.Valid && row.Result.String != ""
	return taskView{
		ID:         row.ID,
		App:        row.App,
		Type:       row.Type,
		Title:      row.Title,
		Detail:     row.Detail,
		Status:     row.Status,
		FilesDone:  row.FilesDone,
		FilesTotal: taskCloneI64(row.FilesTotal),
		BytesDone:  row.BytesDone,
		BytesTotal: taskCloneI64(row.BytesTotal),
		ItemsDone:  row.ItemsDone,
		ItemsTotal: taskCloneI64(row.ItemsTotal),
		Error:      row.Error,
		HasResult:  hasResult,
		Ephemeral:  false,
		CreatedAt:  row.CreatedAt,
		StartedAt:  taskCloneI64(row.StartedAt),
		FinishedAt: taskCloneI64(row.FinishedAt),
	}
}

func taskRowToDetail(row *taskDBRow) *taskDetailView {
	detail := &taskDetailView{taskView: taskRowToView(row)}
	if row.Result.Valid && row.Result.String != "" {
		var parsed any
		if err := json.Unmarshal([]byte(row.Result.String), &parsed); err == nil {
			detail.Result = parsed
		}
	}
	return detail
}

type taskNotifyPayload struct {
	TaskID   string `json:"taskId"`
	TaskType string `json:"taskType"`
}

type taskNotificationPublic struct {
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

type taskNotifyEvent struct {
	Notification taskNotificationPublic `json:"notification"`
}

type taskNotificationRow struct {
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

const taskNotificationColumns = `id, user_id, kind, title, body, app, payload, dedupe_key, ref_type, ref_id, read_at, created_at, updated_at`

func taskScanNotificationRow(sc taskSQLScanner) (*taskNotificationRow, error) {
	var row taskNotificationRow
	var readAt sql.NullInt64
	err := sc.Scan(
		&row.ID, &row.UserID, &row.Kind, &row.Title, &row.Body, &row.App, &row.Payload,
		&row.DedupeKey, &row.RefType, &row.RefID, &readAt, &row.CreatedAt, &row.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	row.ReadAt = taskNullI64(readAt)
	return &row, nil
}

func taskTrimNotifications(database *db.DB, userID string, keep int) error {
	if database == nil || database.SQL == nil || keep <= 0 {
		return nil
	}
	ctx := context.Background()
	var total int64
	if err := database.SQL.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM notification WHERE user_id = ?", userID).Scan(&total); err != nil {
		return err
	}
	excess := total - int64(keep)
	if excess <= 0 {
		return nil
	}
	res, err := database.SQL.ExecContext(ctx, `DELETE FROM notification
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
	_, err = database.SQL.ExecContext(ctx, `DELETE FROM notification
       WHERE id IN (
         SELECT id FROM notification
         WHERE user_id = ? AND read_at IS NULL
         ORDER BY updated_at ASC, id ASC
         LIMIT ?
       )`, userID, excess)
	return err
}

// taskNotifyFailure 对齐旧 notificationService.push(task 失败通知) 的最小实现：
// 未读去重合并、首次插入后裁剪、写入后推送 notify 事件。
func (s *serverState) taskNotifyFailure(t *taskRecord) error {
	if s == nil || s.db == nil || s.db.SQL == nil {
		return nil
	}
	ctx := context.Background()
	now := taskNowMs()
	payloadMap := map[string]any{
		"taskId":   t.id,
		"taskType": t.typeName,
	}
	payloadBytes, err := json.Marshal(taskNotifyPayload{TaskID: t.id, TaskType: t.typeName})
	if err != nil {
		return err
	}
	payloadJSON := string(payloadBytes)
	bodyErr := t.errMsg
	if bodyErr == "" {
		bodyErr = "未知错误"
	}
	body := fmt.Sprintf("%s：%s", t.title, bodyErr)
	dedupeKey := "task-failed:" + t.id

	var existingID string
	err = s.db.SQL.QueryRowContext(ctx, `SELECT id FROM notification
         WHERE user_id = ? AND dedupe_key = ? AND read_at IS NULL
         ORDER BY updated_at DESC
         LIMIT 1`, t.userID, dedupeKey).Scan(&existingID)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
		existingID = ""
	}
	if err != nil {
		return err
	}

	var row *taskNotificationRow
	if existingID != "" {
		row, err = taskScanNotificationRow(s.db.SQL.QueryRowContext(ctx, `UPDATE notification
           SET kind = ?, title = ?, body = ?, app = ?, payload = ?,
               ref_type = ?, ref_id = ?, updated_at = ?
           WHERE id = ? AND read_at IS NULL
           RETURNING `+taskNotificationColumns,
			"task", "任务失败", body, "tasks", payloadJSON,
			"task", t.id, now, existingID,
		))
	} else {
		row, err = taskScanNotificationRow(s.db.SQL.QueryRowContext(ctx, `INSERT INTO notification
             (id, user_id, kind, title, body, app, payload, dedupe_key, ref_type, ref_id, read_at, created_at, updated_at)
           VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?)
           RETURNING `+taskNotificationColumns,
			id.New(), t.userID, "task", "任务失败", body, "tasks", payloadJSON,
			dedupeKey, "task", t.id, now, now,
		))
		if err == nil {
			if trimErr := taskTrimNotifications(s.db, t.userID, s.taskNotificationsLimit()); trimErr != nil {
				s.taskLogWarn("通知裁剪失败", zap.String("userId", t.userID), zap.Error(trimErr))
			}
		}
	}
	if err != nil {
		return err
	}

	public := taskNotificationPublic{
		ID:        row.ID,
		Kind:      row.Kind,
		Title:     row.Title,
		Body:      row.Body,
		App:       row.App,
		Payload:   payloadMap,
		RefType:   row.RefType,
		RefID:     row.RefID,
		ReadAt:    row.ReadAt,
		CreatedAt: row.CreatedAt,
		UpdatedAt: row.UpdatedAt,
	}
	s.pushToUser(t.userID, "notify", taskNotifyEvent{Notification: public})
	return nil
}
