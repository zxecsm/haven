package httpapi

import (
	"context"
	"fmt"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

const (
	reminderSchedulerTickMs  = 30 * time.Second
	reminderSchedulerFirstMs = time.Second
	reminderSchedulerBatch   = 100
	reminderSchedulerBatches = 20
)

func reminderEffectiveMs(rem *reminderRow) (int64, bool) {
	if rem.DueAt != nil {
		return *rem.DueAt, true
	}
	return 0, false
}

func reminderDueBody(note string) string {
	if note == "" {
		return "待办已到期"
	}
	return note
}

func (s *serverState) pushReminderNotification(ctx context.Context, rem *reminderRow, target int64) error {
	if !s.notifDBReady() {
		return nil
	}
	var due any
	if rem.DueAt != nil {
		due = *rem.DueAt
	}
	payload := map[string]any{
		"reminderId": rem.ID,
		"dueAt":      due,
	}
	_, err := s.notificationPushWithOptions(notificationPushInput{
		UserID:    rem.UserID,
		Kind:      "reminder",
		Title:     rem.Title,
		Body:      reminderDueBody(rem.Note),
		App:       "reminders",
		Payload:   payload,
		DedupeKey: fmt.Sprintf("reminder:%s:%d", rem.ID, target),
		RefType:   "reminder",
		RefID:     rem.ID,
	}, 0)
	return err
}

func (s *serverState) processDueRemindersAt(ctx context.Context, now int64) (int, error) {
	if s == nil || s.db == nil || s.db.SQL == nil {
		return 0, nil
	}
	q := s.db.SQL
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
			effectiveAt, ok := reminderEffectiveMs(row)
			if !ok {
				continue
			}
			claimed, err := reminderClaimNotification(ctx, q, row.ID, effectiveAt, now)
			if err != nil {
				return sent, err
			}
			if claimed == nil {
				// 期间被完成、已通知或改期，交由下一轮重新判断
				continue
			}
			target, ok := reminderEffectiveMs(claimed)
			if !ok || target > now {
				// 理论上不会发生（claim 已校验生效时间一致且列表只取已到期行），
				// 保守回滚占用，避免新时间被误标为已通知。
				_ = reminderReleaseNotification(ctx, q, claimed.ID, now)
				continue
			}
			if err := s.pushReminderNotification(ctx, claimed, target); err != nil {
				_ = reminderReleaseNotification(ctx, q, claimed.ID, now)
				if s.logger != nil {
					s.logger.Error("待办通知发送失败", zap.String("reminderId", claimed.ID), zap.Error(err))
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
	return s.startReminderSchedulerDynamic(ctx)
}

// startReminderSchedulerDynamic 每轮按当前配置重新计算调度间隔，保存新配置后无需重启即可生效。
func (s *serverState) startReminderSchedulerDynamic(ctx context.Context) (stop func()) {
	if s == nil || s.db == nil || s.db.SQL == nil {
		return func() {}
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
		timer := time.NewTimer(reminderSchedulerFirstMs)
		defer timer.Stop()
		first := true
		for {
			select {
			case <-ctx.Done():
				return
			case <-stopCh:
				return
			case <-timer.C:
				if first {
					first = false
				}
				s.runReminderSchedulerTick(ctx)
				sec := s.operationsSettings().ReminderSchedulerIntervalSeconds
				if sec <= 0 {
					sec = 30
				}
				timer.Reset(time.Duration(sec) * time.Second)
			}
		}
	}()
	return stop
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
