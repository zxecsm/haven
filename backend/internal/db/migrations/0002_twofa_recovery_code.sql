-- +goose Up
CREATE TABLE user_twofa_recovery_code (
  id         INTEGER PRIMARY KEY,
  user_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  code_hash  TEXT    NOT NULL,
  created_at INTEGER NOT NULL,
  UNIQUE (user_id, code_hash)
) STRICT;

CREATE INDEX idx_user_twofa_recovery_code_user ON user_twofa_recovery_code (user_id);
