package httpapi

import (
	"context"

	"github.com/zxecsm/haven/backend/internal/utils/batch"
)

// reminderMarkUnreadNotificationsRead 把指定待办关联的未读到期通知标为已读，
// 返回被更新的通知 ID，供多端同步使用。
func reminderMarkUnreadNotificationsRead(ctx context.Context, q reminderQueryer, userID string, reminderIDs []string, now int64) ([]string, error) {
	ids := make([]string, 0)
	for _, chunk := range batch.Chunk(reminderIDs, batch.InternalBatchSize) {
		if len(chunk) == 0 {
			continue
		}
		query := "UPDATE notification SET read_at = ? WHERE user_id = ? AND kind = 'reminder' AND ref_type = 'reminder' AND read_at IS NULL AND ref_id IN (" +
			reminderPlaceholders(len(chunk)) + ") RETURNING id"
		args := make([]any, 0, 2+len(chunk))
		args = append(args, now, userID)
		args = append(args, reminderChunkArgs(chunk)...)
		rows, err := q.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return nil, err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return ids, nil
}

// reminderDeleteNotificationsFor 删除指定待办关联的全部到期通知（含已读），
// 返回被删除的通知 ID，供多端同步使用。
func reminderDeleteNotificationsFor(ctx context.Context, q reminderQueryer, userID string, reminderIDs []string) ([]string, error) {
	ids := make([]string, 0)
	for _, chunk := range batch.Chunk(reminderIDs, batch.InternalBatchSize) {
		if len(chunk) == 0 {
			continue
		}
		query := "DELETE FROM notification WHERE user_id = ? AND kind = 'reminder' AND ref_type = 'reminder' AND ref_id IN (" +
			reminderPlaceholders(len(chunk)) + ") RETURNING id"
		args := make([]any, 0, 1+len(chunk))
		args = append(args, userID)
		args = append(args, reminderChunkArgs(chunk)...)
		rows, err := q.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return nil, err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return ids, nil
}

// reminderDeleteNotificationsForDone 删除该用户所有已完成待办关联的到期通知，
// 返回被删除的通知 ID。需在删除已完成待办之前调用。
func reminderDeleteNotificationsForDone(ctx context.Context, q reminderQueryer, userID string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `
		DELETE FROM notification
		WHERE user_id = ? AND kind = 'reminder' AND ref_type = 'reminder'
		  AND ref_id IN (SELECT id FROM reminder WHERE user_id = ? AND done_at IS NOT NULL)
		RETURNING id`, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]string, 0)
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
