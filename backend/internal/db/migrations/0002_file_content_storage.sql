-- +goose Up
-- 旧草稿和历史版本内容直接存在数据库里，体积不可控；按新方案直接丢弃旧数据。
DROP TABLE file_draft;
DROP TABLE file_revision;

CREATE TABLE file_draft (
  user_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  path       TEXT    NOT NULL,
  hash       TEXT    NOT NULL,
  size       INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, path)
) STRICT;

CREATE TABLE file_revision (
  id         TEXT    PRIMARY KEY,
  user_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  path       TEXT    NOT NULL,
  name       TEXT    NOT NULL,
  hash       TEXT    NOT NULL,
  size       INTEGER NOT NULL,
  created_at INTEGER NOT NULL
) STRICT;

CREATE INDEX idx_file_revision_path
  ON file_revision (user_id, path, created_at DESC);
