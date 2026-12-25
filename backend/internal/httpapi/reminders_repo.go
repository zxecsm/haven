package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/zxecsm/haven/backend/internal/utils/batch"
)

const reminderColumns = "id, user_id, title, note, due_at, remind_at, done_at, notified_at, pinned, created_at, updated_at"

type reminderRow struct {
	ID         string
	UserID     string
	Title      string
	Note       string
	DueAt      *int64
	RemindAt   *int64
	DoneAt     *int64
	NotifiedAt *int64
	Pinned     int
	CreatedAt  int64
	UpdatedAt  int64
}

type reminderScanner interface {
	Scan(dest ...any) error
}

type reminderQueryer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func reminderNullIntPtr(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	n := v.Int64
	return &n
}

func reminderOptArg(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

func reminderScanRow(row reminderScanner) (*reminderRow, error) {
	var r reminderRow
	var dueAt, remindAt, doneAt, notifiedAt sql.NullInt64
	err := row.Scan(
		&r.ID, &r.UserID, &r.Title, &r.Note,
		&dueAt, &remindAt, &doneAt, &notifiedAt,
		&r.Pinned, &r.CreatedAt, &r.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	r.DueAt = reminderNullIntPtr(dueAt)
	r.RemindAt = reminderNullIntPtr(remindAt)
	r.DoneAt = reminderNullIntPtr(doneAt)
	r.NotifiedAt = reminderNullIntPtr(notifiedAt)
	return &r, nil
}

type reminderCreateRowInput struct {
	ID       string
	UserID   string
	Title    string
	Note     string
	DueAt    *int64
	RemindAt *int64
	Pinned   bool
	Now      int64
}

func reminderCreateRow(ctx context.Context, q reminderQueryer, input reminderCreateRowInput) (*reminderRow, error) {
	pinned := 0
	if input.Pinned {
		pinned = 1
	}
	row, err := reminderScanRow(q.QueryRowContext(ctx, `
		INSERT INTO reminder
			(id, user_id, title, note, due_at, remind_at, pinned, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		RETURNING `+reminderColumns,
		input.ID, input.UserID, input.Title, input.Note,
		reminderOptArg(input.DueAt), reminderOptArg(input.RemindAt), pinned, input.Now, input.Now,
	))
	if err != nil {
		return nil, err
	}
	return row, nil
}

type reminderRowPatch struct {
	Title         *string
	Note          *string
	DueAt         *int64
	DueAtSet      bool
	RemindAt      *int64
	RemindAtSet   bool
	DoneAt        *int64
	DoneAtSet     bool
	NotifiedAt    *int64
	NotifiedAtSet bool
	Pinned        *bool
}

func reminderUpdateRow(ctx context.Context, q reminderQueryer, id string, patch reminderRowPatch, now int64) (*reminderRow, error) {
	sets := make([]string, 0, 8)
	values := make([]any, 0, 9)
	if patch.Title != nil {
		sets = append(sets, "title = ?")
		values = append(values, *patch.Title)
	}
	if patch.Note != nil {
		sets = append(sets, "note = ?")
		values = append(values, *patch.Note)
	}
	if patch.DueAtSet {
		sets = append(sets, "due_at = ?")
		values = append(values, reminderOptArg(patch.DueAt))
	}
	if patch.RemindAtSet {
		sets = append(sets, "remind_at = ?")
		values = append(values, reminderOptArg(patch.RemindAt))
	}
	if patch.DoneAtSet {
		sets = append(sets, "done_at = ?")
		values = append(values, reminderOptArg(patch.DoneAt))
	}
	if patch.NotifiedAtSet {
		sets = append(sets, "notified_at = ?")
		values = append(values, reminderOptArg(patch.NotifiedAt))
	}
	if patch.Pinned != nil {
		sets = append(sets, "pinned = ?")
		if *patch.Pinned {
			values = append(values, 1)
		} else {
			values = append(values, 0)
		}
	}
	sets = append(sets, "updated_at = ?")
	values = append(values, now)
	values = append(values, id)

	row, err := reminderScanRow(q.QueryRowContext(ctx,
		"UPDATE reminder SET "+strings.Join(sets, ", ")+" WHERE id = ? RETURNING "+reminderColumns,
		values...,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("更新提醒失败")
	}
	if err != nil {
		return nil, err
	}
	return row, nil
}

func reminderFindOwned(ctx context.Context, q reminderQueryer, userID, id string) (*reminderRow, error) {
	row, err := reminderScanRow(q.QueryRowContext(ctx,
		"SELECT "+reminderColumns+" FROM reminder WHERE user_id = ? AND id = ?",
		userID, id,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return row, nil
}

func reminderListPendingPage(ctx context.Context, q reminderQueryer, userID string, cursor *reminderDecodedCursor, limit int, group string, offset int) ([]*reminderRow, error) {
	var b strings.Builder
	b.WriteString("WITH pending AS (SELECT ")
	b.WriteString(reminderColumns)
	b.WriteString(", COALESCE(due_at, remind_at, 9007199254740991) AS sort_at FROM reminder WHERE user_id = ? AND done_at IS NULL")
	args := make([]any, 0, 12)
	args = append(args, userID)
	switch group {
	case "due":
		b.WriteString(" AND (due_at IS NOT NULL OR remind_at IS NOT NULL)")
	case "plain":
		b.WriteString(" AND due_at IS NULL AND remind_at IS NULL")
	}
	b.WriteString(") SELECT ")
	b.WriteString(reminderColumns)
	b.WriteString(" FROM pending")
	if cursor != nil {
		b.WriteString(` WHERE pinned < ? OR (pinned = ? AND sort_at > ?)
			OR (pinned = ? AND sort_at = ? AND created_at < ?)
			OR (pinned = ? AND sort_at = ? AND created_at = ? AND id > ?)`)
		args = append(args,
			cursor.Pinned,
			cursor.Pinned, cursor.SortAt,
			cursor.Pinned, cursor.SortAt, cursor.CreatedAt,
			cursor.Pinned, cursor.SortAt, cursor.CreatedAt, cursor.ID,
		)
	}
	b.WriteString(" ORDER BY pinned DESC, sort_at ASC, created_at DESC, id ASC LIMIT ? OFFSET ?")
	args = append(args, limit, offset)

	rows, err := q.QueryContext(ctx, b.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*reminderRow, 0, limit)
	for rows.Next() {
		row, err := reminderScanRow(rows)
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

func reminderListDonePage(ctx context.Context, q reminderQueryer, userID string, cursor *reminderDecodedCursor, limit int, offset int) ([]*reminderRow, error) {
	var b strings.Builder
	b.WriteString("SELECT ")
	b.WriteString(reminderColumns)
	b.WriteString(" FROM reminder WHERE user_id = ? AND done_at IS NOT NULL")
	args := make([]any, 0, 6)
	args = append(args, userID)
	if cursor != nil {
		b.WriteString(" AND (done_at < ? OR (done_at = ? AND id > ?))")
		args = append(args, cursor.DoneAt, cursor.DoneAt, cursor.ID)
	}
	b.WriteString(" ORDER BY done_at DESC, id ASC LIMIT ? OFFSET ?")
	args = append(args, limit, offset)

	rows, err := q.QueryContext(ctx, b.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*reminderRow, 0, limit)
	for rows.Next() {
		row, err := reminderScanRow(rows)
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

func reminderLoadCounts(ctx context.Context, q reminderQueryer, userID string, now int64) (reminderCounts, error) {
	soonBefore := now + reminderSoonMs
	var out reminderCounts
	err := q.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN done_at IS NULL THEN 1 ELSE 0 END), 0) AS pending,
			COALESCE(SUM(CASE WHEN done_at IS NOT NULL THEN 1 ELSE 0 END), 0) AS done,
			COALESCE(SUM(CASE WHEN done_at IS NULL
				AND (due_at IS NOT NULL OR remind_at IS NOT NULL) THEN 1 ELSE 0 END), 0) AS pending_due,
			COALESCE(SUM(CASE WHEN done_at IS NULL
				AND due_at IS NULL AND remind_at IS NULL THEN 1 ELSE 0 END), 0) AS pending_plain,
			COALESCE(SUM(CASE WHEN done_at IS NULL
				AND COALESCE(due_at, remind_at) < ? THEN 1 ELSE 0 END), 0) AS pending_soon
		FROM reminder
		WHERE user_id = ?`,
		soonBefore, userID,
	).Scan(&out.Pending, &out.Done, &out.PendingDue, &out.PendingPlain, &out.PendingSoon)
	if err != nil {
		return reminderCounts{}, err
	}
	return out, nil
}

func reminderClearDoneRows(ctx context.Context, q reminderQueryer, userID string) (int64, error) {
	res, err := q.ExecContext(ctx, "DELETE FROM reminder WHERE user_id = ? AND done_at IS NOT NULL", userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func reminderPlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func reminderChunkArgs(chunk []string) []any {
	args := make([]any, len(chunk))
	for i, v := range chunk {
		args[i] = v
	}
	return args
}

func reminderQueryRows(ctx context.Context, q reminderQueryer, query string, args ...any) ([]*reminderRow, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*reminderRow, 0)
	for rows.Next() {
		row, err := reminderScanRow(rows)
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

func reminderCompleteMany(ctx context.Context, q reminderQueryer, userID string, ids []string, now int64) ([]*reminderRow, error) {
	rows := make([]*reminderRow, 0, len(ids))
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		if len(chunk) == 0 {
			continue
		}
		query := "UPDATE reminder SET done_at = ?, updated_at = ? WHERE user_id = ? AND done_at IS NULL AND id IN (" +
			reminderPlaceholders(len(chunk)) + ") RETURNING " + reminderColumns
		args := make([]any, 0, 3+len(chunk))
		args = append(args, now, now, userID)
		args = append(args, reminderChunkArgs(chunk)...)
		part, err := reminderQueryRows(ctx, q, query, args...)
		if err != nil {
			return nil, err
		}
		rows = append(rows, part...)
	}
	return rows, nil
}

func reminderUncompleteMany(ctx context.Context, q reminderQueryer, userID string, ids []string, now int64) ([]*reminderRow, error) {
	rows := make([]*reminderRow, 0, len(ids))
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		if len(chunk) == 0 {
			continue
		}
		query := "UPDATE reminder SET done_at = NULL, notified_at = NULL, updated_at = ? WHERE user_id = ? AND done_at IS NOT NULL AND id IN (" +
			reminderPlaceholders(len(chunk)) + ") RETURNING " + reminderColumns
		args := make([]any, 0, 2+len(chunk))
		args = append(args, now, userID)
		args = append(args, reminderChunkArgs(chunk)...)
		part, err := reminderQueryRows(ctx, q, query, args...)
		if err != nil {
			return nil, err
		}
		rows = append(rows, part...)
	}
	return rows, nil
}

func reminderCountDoneOwned(ctx context.Context, q reminderQueryer, userID string, ids []string) (int64, error) {
	var total int64
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		if len(chunk) == 0 {
			continue
		}
		query := "SELECT COUNT(*) FROM reminder WHERE user_id = ? AND done_at IS NOT NULL AND id IN (" +
			reminderPlaceholders(len(chunk)) + ")"
		args := make([]any, 0, 1+len(chunk))
		args = append(args, userID)
		args = append(args, reminderChunkArgs(chunk)...)
		var count int64
		if err := q.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
			return 0, err
		}
		total += count
	}
	return total, nil
}

func reminderPinMany(ctx context.Context, q reminderQueryer, userID string, ids []string, pinned bool, now int64) ([]*reminderRow, error) {
	pinnedInt := 0
	if pinned {
		pinnedInt = 1
	}
	rows := make([]*reminderRow, 0, len(ids))
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		if len(chunk) == 0 {
			continue
		}
		query := "UPDATE reminder SET pinned = ?, updated_at = ? WHERE user_id = ? AND id IN (" +
			reminderPlaceholders(len(chunk)) + ") RETURNING " + reminderColumns
		args := make([]any, 0, 3+len(chunk))
		args = append(args, pinnedInt, now, userID)
		args = append(args, reminderChunkArgs(chunk)...)
		part, err := reminderQueryRows(ctx, q, query, args...)
		if err != nil {
			return nil, err
		}
		rows = append(rows, part...)
	}
	return rows, nil
}

func reminderRemoveMany(ctx context.Context, q reminderQueryer, userID string, ids []string) ([]*reminderRow, error) {
	rows := make([]*reminderRow, 0, len(ids))
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		if len(chunk) == 0 {
			continue
		}
		query := "DELETE FROM reminder WHERE user_id = ? AND id IN (" +
			reminderPlaceholders(len(chunk)) + ") RETURNING " + reminderColumns
		args := make([]any, 0, 1+len(chunk))
		args = append(args, userID)
		args = append(args, reminderChunkArgs(chunk)...)
		part, err := reminderQueryRows(ctx, q, query, args...)
		if err != nil {
			return nil, err
		}
		rows = append(rows, part...)
	}
	return rows, nil
}

func reminderListDue(ctx context.Context, q reminderQueryer, now int64, limit int) ([]*reminderRow, error) {
	return reminderQueryRows(ctx,
		q,
		"SELECT "+reminderColumns+` FROM reminder
		 WHERE done_at IS NULL
		   AND notified_at IS NULL
		   AND COALESCE(due_at, remind_at) IS NOT NULL
		   AND COALESCE(due_at, remind_at) <= ?
		 ORDER BY COALESCE(due_at, remind_at) ASC
		 LIMIT ?`,
		now, limit,
	)
}

func reminderMarkStaleNotified(ctx context.Context, q reminderQueryer, cutoff, now int64) (int64, error) {
	res, err := q.ExecContext(ctx, `
		UPDATE reminder SET notified_at = ?
		WHERE done_at IS NULL AND notified_at IS NULL
		  AND COALESCE(due_at, remind_at) IS NOT NULL
		  AND COALESCE(due_at, remind_at) <= ?`,
		now, cutoff,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func reminderClaimNotification(ctx context.Context, q reminderQueryer, id string, now int64) (bool, error) {
	res, err := q.ExecContext(ctx, `
		UPDATE reminder SET notified_at = ?
		WHERE id = ? AND notified_at IS NULL AND done_at IS NULL`,
		now, id,
	)
	if err != nil {
		return false, err
	}
	changes, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return changes > 0, nil
}

func reminderReleaseNotification(ctx context.Context, q reminderQueryer, id string, claimedAt int64) error {
	_, err := q.ExecContext(ctx, `
		UPDATE reminder SET notified_at = NULL
		WHERE id = ? AND notified_at = ? AND done_at IS NULL`,
		id, claimedAt,
	)
	return err
}
