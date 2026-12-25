package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

const (
	reminderSchedulerTickMs  = 30 * time.Second
	reminderSchedulerFirstMs = time.Second
	reminderSchedulerBatch   = 100
	reminderSchedulerBatches = 20
	reminderSchedulerStaleMs = int64(24 * 60 * 60 * 1000)
)

const reminderNotificationColumns = "id, user_id, kind, title, body, app, payload, dedupe_key, ref_type, ref_id, read_at, created_at, updated_at"

type reminderNotificationPayload struct {
	ReminderID string `json:"reminderId"`
	DueAt      *int64 `json:"dueAt"`
	RemindAt   *int64 `json:"remindAt"`
}

type reminderNotificationRow struct {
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

type reminderNotificationPublic struct {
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

type reminderNotifyEvent struct {
	Notification reminderNotificationPublic `json:"notification"`
}

func reminderScanNotificationRow(row reminderScanner) (*reminderNotificationRow, error) {
	var n reminderNotificationRow
	var readAt sql.NullInt64
	err := row.Scan(
		&n.ID, &n.UserID, &n.Kind, &n.Title, &n.Body, &n.App, &n.Payload,
		&n.DedupeKey, &n.RefType, &n.RefID, &readAt, &n.CreatedAt, &n.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	n.ReadAt = reminderNullIntPtr(readAt)
	return &n, nil
}

func reminderFindUnreadNotificationID(ctx context.Context, q reminderQueryer, userID, dedupeKey string) (string, error) {
	if dedupeKey == "" {
		return "", nil
	}
	var notificationID string
	err := q.QueryRowContext(ctx, `
		SELECT id FROM notification
		WHERE user_id = ? AND dedupe_key = ? AND read_at IS NULL
		ORDER BY updated_at DESC
		LIMIT 1`, userID, dedupeKey,
	).Scan(&notificationID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return notificationID, nil
}

func reminderInsertNotification(ctx context.Context, q reminderQueryer, input struct {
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
	Now       int64
}) (*reminderNotificationRow, error) {
	row, err := reminderScanNotificationRow(q.QueryRowContext(ctx, `
		INSERT INTO notification
			(id, user_id, kind, title, body, app, payload, dedupe_key, ref_type, ref_id, read_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?)
		RETURNING `+reminderNotificationColumns,
		input.ID, input.UserID, input.Kind, input.Title, input.Body, input.App,
		input.Payload, input.DedupeKey, input.RefType, input.RefID, input.Now, input.Now,
	))
	if err != nil {
		return nil, err
	}
	return row, nil
}

func reminderUpdateUnreadNotification(ctx context.Context, q reminderQueryer, notificationID, kind, title, body, app, payload, refType, refID string, now int64) (*reminderNotificationRow, error) {
	row, err := reminderScanNotificationRow(q.QueryRowContext(ctx, `
		UPDATE notification
		SET kind = ?, title = ?, body = ?, app = ?, payload = ?,
		    ref_type = ?, ref_id = ?, updated_at = ?
		WHERE id = ? AND read_at IS NULL
		RETURNING `+reminderNotificationColumns,
		kind, title, body, app, payload, refType, refID, now, notificationID,
	))
	if err != nil {
		return nil, err
	}
	return row, nil
}

func reminderTrimNotifications(ctx context.Context, q reminderQueryer, userID string, keep int) error {
	if keep <= 0 {
		return nil
	}
	var total int64
	if err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM notification WHERE user_id = ?", userID).Scan(&total); err != nil {
		return err
	}
	excess := total - int64(keep)
	if excess <= 0 {
		return nil
	}
	res, err := q.ExecContext(ctx, `
		DELETE FROM notification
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
	_, err = q.ExecContext(ctx, `
		DELETE FROM notification
		WHERE id IN (
			SELECT id FROM notification
			WHERE user_id = ? AND read_at IS NULL
			ORDER BY updated_at ASC, id ASC
			LIMIT ?
		)`, userID, excess)
	return err
}

func reminderDueBody(note string) string {
	if note == "" {
		return "待办已到期"
	}
	return note
}

func reminderNotificationPayloadMap(rem *reminderRow) map[string]any {
	var due any
	if rem.DueAt != nil {
		due = *rem.DueAt
	}
	var remind any
	if rem.RemindAt != nil {
		remind = *rem.RemindAt
	}
	return map[string]any{
		"reminderId": rem.ID,
		"dueAt":      due,
		"remindAt":   remind,
	}
}

func (s *serverState) pushReminderNotification(ctx context.Context, rem *reminderRow, target int64) error {
	q := s.db.SQL
	now := timeutil.NowMs()
	payloadStruct := reminderNotificationPayload{
		ReminderID: rem.ID,
		DueAt:      rem.DueAt,
		RemindAt:   rem.RemindAt,
	}
	payloadBytes, err := json.Marshal(payloadStruct)
	if err != nil {
		return err
	}
	payloadJSON := string(payloadBytes)
	dedupeKey := fmt.Sprintf("reminder:%s:%d", rem.ID, target)
	body := reminderDueBody(rem.Note)

	existingID, err := reminderFindUnreadNotificationID(ctx, q, rem.UserID, dedupeKey)
	if err != nil {
		return err
	}
	var row *reminderNotificationRow
	if existingID != "" {
		row, err = reminderUpdateUnreadNotification(
			ctx, q, existingID, "reminder", rem.Title, body, "reminders",
			payloadJSON, "reminder", rem.ID, now,
		)
	} else {
		row, err = reminderInsertNotification(ctx, q, struct {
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
			Now       int64
		}{
			ID:        id.New(),
			UserID:    rem.UserID,
			Kind:      "reminder",
			Title:     rem.Title,
			Body:      body,
			App:       "reminders",
			Payload:   payloadJSON,
			DedupeKey: dedupeKey,
			RefType:   "reminder",
			RefID:     rem.ID,
			Now:       now,
		})
		if err == nil {
			if keep := reminderNotificationsMax(s); keep > 0 {
				if trimErr := reminderTrimNotifications(ctx, q, rem.UserID, keep); trimErr != nil && s.logger != nil {
					s.logger.Warn("通知裁剪失败", zap.String("userId", rem.UserID), zap.Error(trimErr))
				}
			}
		}
	}
	if err != nil {
		return err
	}

	public := reminderNotificationPublic{
		ID:        row.ID,
		Kind:      row.Kind,
		Title:     row.Title,
		Body:      row.Body,
		App:       row.App,
		Payload:   reminderNotificationPayloadMap(rem),
		RefType:   row.RefType,
		RefID:     row.RefID,
		ReadAt:    row.ReadAt,
		CreatedAt: row.CreatedAt,
		UpdatedAt: row.UpdatedAt,
	}
	s.pushToUser(rem.UserID, "notify", reminderNotifyEvent{Notification: public})
	return nil
}

func (s *serverState) processDueRemindersAt(ctx context.Context, now int64) (int, error) {
	if s == nil || s.db == nil || s.db.SQL == nil {
		return 0, nil
	}
	q := s.db.SQL
	if _, err := reminderMarkStaleNotified(ctx, q, now-reminderSchedulerStaleMs, now); err != nil {
		return 0, err
	}
	sent := 0
	for batchIdx := 0; batchIdx < reminderSchedulerBatches; batchIdx++ {
		rows, err := reminderListDue(ctx, q, now, reminderSchedulerBatch)
		if err != nil {
			return sent, err
		}
		if len(rows) == 0 {
			break
		}
		for _, row := range rows {
			claimed, err := reminderClaimNotification(ctx, q, row.ID, now)
			if err != nil {
				return sent, err
			}
			if !claimed {
				continue
			}
			target := now
			if row.DueAt != nil {
				target = *row.DueAt
			} else if row.RemindAt != nil {
				target = *row.RemindAt
			}
			if now-target > reminderSchedulerStaleMs {
				continue
			}
			if err := s.pushReminderNotification(ctx, row, target); err != nil {
				_ = reminderReleaseNotification(ctx, q, row.ID, now)
				if s.logger != nil {
					s.logger.Error("待办通知发送失败", zap.String("reminderId", row.ID), zap.Error(err))
				}
				continue
			}
			sent++
		}
		if len(rows) < reminderSchedulerBatch {
			break
		}
	}
	return sent, nil
}

// processDueReminders marks due reminders as notified and writes reminder notifications.
// It mirrors the old JS scheduler's processDueReminders(now = nowMs()) behavior.
func (s *serverState) processDueReminders(now int64) int {
	sent, err := s.processDueRemindersAt(context.Background(), now)
	if err != nil && s != nil && s.logger != nil {
		s.logger.Error("待办调度器执行失败", zap.Error(err))
	}
	return sent
}

func (s *serverState) runReminderSchedulerTick(ctx context.Context) {
	if s == nil || s.db == nil || s.db.SQL == nil {
		return
	}
	now := timeutil.NowMs()
	if _, err := s.processDueRemindersAt(ctx, now); err != nil && s.logger != nil {
		s.logger.Error("待办调度器执行失败", zap.Error(err))
	}
}

func (s *serverState) startReminderScheduler(ctx context.Context) (stop func()) {
	return s.startReminderSchedulerWithInterval(ctx, reminderSchedulerTickMs, reminderSchedulerFirstMs)
}

// startReminderSchedulerWithInterval is a test-friendly variant allowing a custom
// tick interval (and optional initial delay). It is safe with nil DB/dependencies.
func (s *serverState) startReminderSchedulerWithInterval(ctx context.Context, tick time.Duration, firstDelay ...time.Duration) (stop func()) {
	first := tick
	if len(firstDelay) > 0 {
		first = firstDelay[0]
	}
	return s.startReminderSchedulerLoop(ctx, tick, first)
}

func (s *serverState) startReminderSchedulerLoop(ctx context.Context, tick, first time.Duration) (stop func()) {
	if s == nil || s.db == nil || s.db.SQL == nil {
		return func() {}
	}
	if tick <= 0 {
		tick = reminderSchedulerTickMs
	}
	if ctx == nil {
		ctx = context.Background()
	}
	stopCh := make(chan struct{})
	done := make(chan struct{})
	var once sync.Once
	stop = func() {
		once.Do(func() {
			close(stopCh)
			<-done
		})
	}
	go func() {
		defer close(done)
		var firstCh <-chan time.Time
		if first >= 0 {
			timer := time.NewTimer(first)
			defer timer.Stop()
			firstCh = timer.C
		}
		ticker := time.NewTicker(tick)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stopCh:
				return
			case <-firstCh:
				firstCh = nil
				s.runReminderSchedulerTick(ctx)
			case <-ticker.C:
				s.runReminderSchedulerTick(ctx)
			}
		}
	}()
	return stop
}
