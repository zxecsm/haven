-- +goose Up
-- 群成员角色只保留群主与普通成员，移除不可用的管理员角色；
-- 历史数据里残留的 admin 统一降级为 member。
CREATE TABLE chat_member_new (
  conversation_id TEXT    NOT NULL REFERENCES chat_conversation (id) ON DELETE CASCADE,
  user_id         TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  role            TEXT    NOT NULL DEFAULT 'member'
                  CHECK (role IN ('owner', 'member')),
  muted           INTEGER NOT NULL DEFAULT 0,
  nickname        TEXT    NOT NULL DEFAULT '',
  joined_at       INTEGER NOT NULL,
  joined_rowid    INTEGER NOT NULL DEFAULT 0,
  left_at         INTEGER,
  last_read_at    INTEGER,
  last_read_id    TEXT,
  PRIMARY KEY (conversation_id, user_id)
) STRICT, WITHOUT ROWID;

INSERT INTO chat_member_new
  (conversation_id, user_id, role, muted, nickname, joined_at, joined_rowid,
   left_at, last_read_at, last_read_id)
SELECT
  conversation_id, user_id,
  CASE WHEN role = 'owner' THEN 'owner' ELSE 'member' END,
  muted, nickname, joined_at, joined_rowid, left_at, last_read_at, last_read_id
FROM chat_member;

DROP TABLE chat_member;

ALTER TABLE chat_member_new RENAME TO chat_member;

CREATE INDEX idx_chat_member_user
  ON chat_member (user_id, conversation_id);

CREATE INDEX idx_chat_member_conversation
  ON chat_member (conversation_id, joined_at);
