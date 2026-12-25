-- +goose Up
CREATE INDEX idx_chat_conversation_avatar ON chat_conversation (avatar);
CREATE INDEX idx_music_track_cover ON music_track (cover);
CREATE INDEX idx_music_track_video_path ON music_track (video_path);
CREATE INDEX idx_wallpaper_path ON wallpaper (path);
CREATE INDEX idx_image_host_path ON image_host (path);
CREATE INDEX idx_user_avatar ON user (avatar);
CREATE INDEX idx_bookmark_icon ON bookmark (icon);
CREATE INDEX idx_search_engine_icon ON search_engine (icon);

CREATE INDEX idx_notification_unread_dedupe
  ON notification (user_id, dedupe_key) WHERE read_at IS NULL;
CREATE INDEX idx_notification_unread_ref
  ON notification (user_id, kind, ref_id) WHERE read_at IS NULL;
CREATE INDEX idx_notification_read_page
  ON notification (user_id, updated_at DESC, id DESC) WHERE read_at IS NOT NULL;

CREATE INDEX idx_share_revoked_created
  ON share (revoked_at, created_at) WHERE revoked_at IS NOT NULL;
CREATE INDEX idx_share_expires ON share (expires_at);
CREATE INDEX idx_session_created ON session (created_at);
CREATE INDEX idx_friend_request_status_created
  ON friend_request (status, created_at);
CREATE INDEX idx_friend_request_status_updated
  ON friend_request (status, updated_at);
CREATE INDEX idx_reminder_due_expression
  ON reminder (COALESCE(due_at, remind_at))
  WHERE done_at IS NULL AND notified_at IS NULL;
