-- +goose Up
-- 历史重复的未读去重记录只保留最新一条，其余标记为已读，避免唯一索引创建失败。
UPDATE notification
SET read_at = updated_at
WHERE read_at IS NULL
  AND dedupe_key <> ''
  AND EXISTS (
    SELECT 1 FROM notification newer
    WHERE newer.user_id = notification.user_id
      AND newer.dedupe_key = notification.dedupe_key
      AND newer.read_at IS NULL
      AND (newer.updated_at > notification.updated_at
           OR (newer.updated_at = notification.updated_at AND newer.id > notification.id))
  );

DROP INDEX IF EXISTS idx_notification_unread_dedupe;

CREATE UNIQUE INDEX idx_notification_unread_dedupe_unique
  ON notification (user_id, dedupe_key)
  WHERE read_at IS NULL AND dedupe_key <> '';
