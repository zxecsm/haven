-- +goose Up
-- 旧版本只写 remind_at 的待办迁移到 due_at，保留原生效时间。
UPDATE reminder
SET due_at = remind_at
WHERE due_at IS NULL AND remind_at IS NOT NULL;

DROP INDEX IF EXISTS idx_reminder_user;
DROP INDEX IF EXISTS idx_reminder_pending;
DROP INDEX IF EXISTS idx_reminder_pending_page;
DROP INDEX IF EXISTS idx_reminder_due_expression;

ALTER TABLE reminder DROP COLUMN remind_at;

CREATE INDEX idx_reminder_user
  ON reminder (user_id, done_at, due_at);

CREATE INDEX idx_reminder_pending
  ON reminder (done_at, notified_at, due_at);

CREATE INDEX idx_reminder_pending_page
  ON reminder (user_id, pinned DESC,
               (COALESCE(due_at, 9007199254740991)) ASC,
               created_at DESC, id ASC)
  WHERE done_at IS NULL;

CREATE INDEX idx_reminder_due_expression
  ON reminder (due_at)
  WHERE done_at IS NULL AND notified_at IS NULL;
