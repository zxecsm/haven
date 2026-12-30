-- +goose Up
CREATE TABLE api_token (
  id           TEXT    PRIMARY KEY,           -- ULID
  user_id      TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  name         TEXT    NOT NULL,
  token_hash   TEXT    NOT NULL UNIQUE,       -- sha256(token) 十六进制
  token_prefix TEXT    NOT NULL,              -- 展示用前缀（不含完整 token）
  scopes       TEXT    NOT NULL,              -- 逗号分隔的权限范围
  created_at   INTEGER NOT NULL,
  last_used_at INTEGER NOT NULL DEFAULT 0,
  expires_at   INTEGER NOT NULL DEFAULT 0     -- 0 表示永不过期
) STRICT;

CREATE INDEX idx_api_token_user ON api_token (user_id);
