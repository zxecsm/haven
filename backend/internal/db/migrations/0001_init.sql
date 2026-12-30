-- +goose Up
CREATE TABLE user (
  id                 TEXT    PRIMARY KEY,           -- ULID
  username           TEXT    NOT NULL COLLATE NOCASE UNIQUE,
  display_name       TEXT    NOT NULL,
  password_hash      TEXT    NOT NULL,              -- Argon2id PHC 字符串
  role               TEXT    NOT NULL DEFAULT 'member'
                       CHECK (role IN ('admin', 'member')),
  status             TEXT    NOT NULL DEFAULT 'active'
                       CHECK (status IN ('active', 'disabled')),
  avatar             TEXT    NOT NULL DEFAULT '',
  stealth            INTEGER NOT NULL DEFAULT 0,
  allow_remote_login INTEGER NOT NULL DEFAULT 1,
  twofa_secret       TEXT    NOT NULL DEFAULT '',
  twofa_enabled      INTEGER NOT NULL DEFAULT 0,
  forward_enabled    INTEGER NOT NULL DEFAULT 0,
  forward_url        TEXT    NOT NULL DEFAULT '',
  forward_method     TEXT    NOT NULL DEFAULT 'POST',
  forward_headers    TEXT    NOT NULL DEFAULT '{}',
  forward_body       TEXT    NOT NULL DEFAULT '{"title":"{{title}}","text":"{{text}}","event":"{{event}}"}',
  forward_content_type TEXT  NOT NULL DEFAULT 'application/json',
  forward_kinds      TEXT    NOT NULL DEFAULT 'chat,presence,reminder',
  receive_enabled    INTEGER NOT NULL DEFAULT 0,
  receive_token      TEXT    NOT NULL DEFAULT '',
  is_superadmin      INTEGER NOT NULL DEFAULT 0,
  desktop_wallpaper_id TEXT  REFERENCES wallpaper (id) ON DELETE SET NULL,
  mobile_wallpaper_id  TEXT  REFERENCES wallpaper (id) ON DELETE SET NULL,
  created_at         INTEGER NOT NULL,
  updated_at         INTEGER NOT NULL
) STRICT;

CREATE TABLE user_twofa_recovery_code (
  id         INTEGER PRIMARY KEY,
  user_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  code_hash  TEXT    NOT NULL,
  created_at INTEGER NOT NULL,
  UNIQUE (user_id, code_hash)
) STRICT;

CREATE INDEX idx_user_twofa_recovery_code_user ON user_twofa_recovery_code (user_id);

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

CREATE TABLE session (
  id           TEXT    PRIMARY KEY,           -- ULID
  user_id      TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  token_hash   TEXT    NOT NULL UNIQUE,       -- sha256(token) 十六进制
  created_at   INTEGER NOT NULL,
  last_seen_at INTEGER NOT NULL,
  expires_at   INTEGER NOT NULL,
  user_agent   TEXT    NOT NULL DEFAULT '',
  ip           TEXT    NOT NULL DEFAULT ''
) STRICT;

CREATE TABLE notebook (
  id         TEXT    PRIMARY KEY,
  user_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  parent_id  TEXT    REFERENCES notebook (id) ON DELETE CASCADE,
  name       TEXT    NOT NULL,
  sort_order INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  deleted_at INTEGER
) STRICT;

CREATE TABLE note (
  rowid          INTEGER PRIMARY KEY,
  id             TEXT    NOT NULL UNIQUE,
  user_id        TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  notebook_id    TEXT    REFERENCES notebook (id) ON DELETE SET NULL,
  parent_note_id TEXT    REFERENCES note (id) ON DELETE CASCADE,
  title          TEXT    NOT NULL,
  content        TEXT    NOT NULL DEFAULT '',
  -- 列表页展示的纯文本摘要，写入时计算，避免列表查询时解析 Markdown
  excerpt        TEXT    NOT NULL DEFAULT '',
  tags_text      TEXT    NOT NULL DEFAULT '',   -- 空格分隔的标签快照，仅用于展示
  pinned         INTEGER NOT NULL DEFAULT 0 CHECK (pinned IN (0, 1)),
  status         TEXT    NOT NULL DEFAULT 'active'
                 CHECK (status IN ('active', 'archived', 'trashed')),
  sort_order     INTEGER NOT NULL DEFAULT 0,
  created_at     INTEGER NOT NULL,
  updated_at     INTEGER NOT NULL,
  deleted_at     INTEGER
) STRICT;

CREATE TABLE tag (
  id         TEXT    PRIMARY KEY,
  user_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  name       TEXT    NOT NULL COLLATE NOCASE,
  created_at INTEGER NOT NULL,
  UNIQUE (user_id, name)
) STRICT;

CREATE TABLE note_tag (
  note_id TEXT NOT NULL REFERENCES note (id) ON DELETE CASCADE,
  tag_id  TEXT NOT NULL REFERENCES tag (id) ON DELETE CASCADE,
  PRIMARY KEY (note_id, tag_id)
) STRICT, WITHOUT ROWID;

CREATE VIRTUAL TABLE note_fts USING fts5 (
  title,
  content,
  content = 'note',
  content_rowid = 'rowid',
  tokenize = 'trigram'
);

CREATE TABLE file_trash (
  id            TEXT    PRIMARY KEY,      -- ULID
  user_id       TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  original_path TEXT    NOT NULL,         -- 删除前在用户目录里的路径
  trash_path    TEXT    NOT NULL,         -- 回收站目录名（ULID）
  name          TEXT    NOT NULL,
  kind          TEXT    NOT NULL CHECK (kind IN ('file', 'dir')),
  size          INTEGER NOT NULL DEFAULT 0,
  deleted_at    INTEGER NOT NULL
) STRICT;

CREATE TABLE bmk_group (
  id         TEXT    PRIMARY KEY,
  user_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  parent_id  TEXT    REFERENCES bmk_group (id) ON DELETE CASCADE,
  name       TEXT    NOT NULL,
  icon       TEXT    NOT NULL DEFAULT '',
  sort_order INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE bookmark (
  id          TEXT    PRIMARY KEY,
  user_id     TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  group_id    TEXT    REFERENCES bmk_group (id) ON DELETE SET NULL,
  title       TEXT    NOT NULL,
  url         TEXT    NOT NULL,
  icon        TEXT    NOT NULL DEFAULT '',
  description TEXT    NOT NULL DEFAULT '',
  tags_text   TEXT    NOT NULL DEFAULT '',
  pinned      INTEGER NOT NULL DEFAULT 0 CHECK (pinned IN (0, 1)),
  sort_order  INTEGER NOT NULL DEFAULT 0,
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL,
  deleted_at  INTEGER
) STRICT;

-- 会话（单聊和群聊统一用一张表）：
-- - type='direct'：两个成员的私聊，direct_key = '较小用户ID:较大用户ID'
-- - type='group'：群聊，群名 / 群头像 / 群公告存在这里
CREATE TABLE chat_conversation (
  id            TEXT    PRIMARY KEY,           -- ULID
  type          TEXT    NOT NULL CHECK (type IN ('direct', 'group')),
  name          TEXT    NOT NULL DEFAULT '',   -- 群名，单聊为空
  avatar        TEXT    NOT NULL DEFAULT '',   -- 群头像的 blob hash，单聊为空
  announcement  TEXT    NOT NULL DEFAULT '',   -- 群公告
  owner_id      TEXT    REFERENCES user (id) ON DELETE SET NULL,  -- 群主
  direct_key    TEXT    NOT NULL DEFAULT '',   -- 单聊唯一键，群聊为空
  member_count  INTEGER NOT NULL DEFAULT 0,
  created_at    INTEGER NOT NULL,
  updated_at    INTEGER NOT NULL
) STRICT;

-- 成员关系：joined_at / left_at 记录进出群时间；joined_rowid 是入群时的最大消息 rowid，
-- 新成员只能看到 rowid 大于该值的消息（入群前的历史消息与附件不可见）
CREATE TABLE chat_member (
  conversation_id TEXT    NOT NULL REFERENCES chat_conversation (id) ON DELETE CASCADE,
  user_id         TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  role            TEXT    NOT NULL DEFAULT 'member'
                   CHECK (role IN ('owner', 'member')),
  muted           INTEGER NOT NULL DEFAULT 0,
  nickname        TEXT    NOT NULL DEFAULT '',  -- 群昵称，为空表示使用用户昵称 / 用户名
  joined_at       INTEGER NOT NULL,
  joined_rowid    INTEGER NOT NULL DEFAULT 0,
  left_at         INTEGER,
  last_read_at    INTEGER,
  last_read_id    TEXT,
  PRIMARY KEY (conversation_id, user_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE chat_message (
  id              TEXT    PRIMARY KEY,
  conversation_id TEXT    NOT NULL REFERENCES chat_conversation (id) ON DELETE CASCADE,
  from_id         TEXT    REFERENCES user (id) ON DELETE SET NULL,
  type            TEXT    NOT NULL CHECK (type IN ('text', 'image', 'file', 'voice', 'system')),
  content         TEXT    NOT NULL,       -- 文本内容，或附件 key
  meta            TEXT    NOT NULL DEFAULT '', -- 附件原始文件名
  duration        REAL    NOT NULL DEFAULT 0,
  reply_to_id     TEXT    REFERENCES chat_message (id) ON DELETE SET NULL, -- 回复的消息 ID
  created_at      INTEGER NOT NULL,
  read_at         INTEGER
) STRICT;

CREATE TABLE reminder (
  id          TEXT    PRIMARY KEY,
  user_id     TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  title       TEXT    NOT NULL,
  note        TEXT    NOT NULL DEFAULT '',
  due_at      INTEGER,
  done_at     INTEGER,
  notified_at INTEGER,
  pinned      INTEGER NOT NULL DEFAULT 0 CHECK (pinned IN (0, 1)),
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL
) STRICT;

CREATE TABLE image_host (
  id         TEXT    PRIMARY KEY,
  user_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  title      TEXT    NOT NULL,
  path       TEXT    NOT NULL,
  mime       TEXT    NOT NULL,
  width      INTEGER NOT NULL DEFAULT 0,
  height     INTEGER NOT NULL DEFAULT 0,
  size       INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  deleted_at INTEGER
) STRICT;

CREATE TABLE ssh_group (
  id         TEXT    PRIMARY KEY,
  user_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  parent_id  TEXT    REFERENCES ssh_group (id) ON DELETE CASCADE,
  name       TEXT    NOT NULL,
  sort_order INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE ssh_host (
  id         TEXT    PRIMARY KEY,
  user_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  group_id   TEXT    REFERENCES ssh_group (id) ON DELETE SET NULL,
  title      TEXT    NOT NULL,
  host       TEXT    NOT NULL,
  port       INTEGER NOT NULL DEFAULT 22,
  username   TEXT    NOT NULL,
  auth_type  TEXT    NOT NULL CHECK (auth_type IN ('password', 'key')),
  secret     TEXT    NOT NULL,   -- AES-256-GCM 加密后的密码 / 私钥
  sort_order INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE ssh_known_host (
  user_id     TEXT    NOT NULL,
  host        TEXT    NOT NULL,
  port        INTEGER NOT NULL,
  fingerprint TEXT    NOT NULL,
  created_at  INTEGER NOT NULL,
  PRIMARY KEY (user_id, host, port)
);

CREATE TABLE file_favorite (
  id         TEXT    PRIMARY KEY,
  user_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  path       TEXT    NOT NULL,
  name       TEXT    NOT NULL,
  kind       TEXT    NOT NULL CHECK (kind IN ('file', 'dir')),
  created_at INTEGER NOT NULL,
  UNIQUE (user_id, path)
) STRICT;

CREATE TABLE file_history (
  id        TEXT    PRIMARY KEY,
  user_id   TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  path      TEXT    NOT NULL,
  name      TEXT    NOT NULL,
  kind      TEXT    NOT NULL CHECK (kind IN ('file', 'dir')),
  opened_at INTEGER NOT NULL,
  UNIQUE (user_id, path)
) STRICT;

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

CREATE TABLE note_revision (
  id         TEXT    PRIMARY KEY,
  user_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  note_id    TEXT    NOT NULL REFERENCES note (id) ON DELETE CASCADE,
  title      TEXT    NOT NULL,
  content    TEXT    NOT NULL,
  size       INTEGER NOT NULL,
  created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE note_draft (
  user_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  note_id    TEXT    NOT NULL REFERENCES note (id) ON DELETE CASCADE,
  title      TEXT    NOT NULL,
  content    TEXT    NOT NULL,
  tags_text  TEXT    NOT NULL DEFAULT '',
  base_updated_at INTEGER,              -- 草稿对应的笔记 updated_at，保存时用于冲突检测
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, note_id)
) STRICT;

CREATE TABLE library_blob (
  hash       TEXT    PRIMARY KEY,
  quick_hash TEXT    NOT NULL,
  size       INTEGER NOT NULL,
  mime       TEXT    NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE library_ref (
  owner_type TEXT    NOT NULL,
  owner_id   TEXT    NOT NULL,
  user_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  blob_hash  TEXT    NOT NULL REFERENCES library_blob (hash) ON DELETE RESTRICT,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (owner_type, owner_id)
) STRICT;

CREATE TABLE friend_request (
  id         TEXT    PRIMARY KEY,
  from_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  to_id      TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  status     TEXT    NOT NULL DEFAULT 'pending'
             CHECK (status IN ('pending', 'accepted', 'rejected', 'cancelled')),
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  CHECK (from_id <> to_id)
) STRICT;

CREATE TABLE friendship (
  user_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  friend_id  TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  remark     TEXT    NOT NULL DEFAULT '',
  muted      INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, friend_id),
  CHECK (user_id <> friend_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE notification (
  id         TEXT    PRIMARY KEY,
  user_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  kind       TEXT    NOT NULL,
  title      TEXT    NOT NULL,
  body       TEXT    NOT NULL DEFAULT '',
  app        TEXT    NOT NULL DEFAULT '',
  payload    TEXT    NOT NULL DEFAULT '{}',
  dedupe_key TEXT    NOT NULL DEFAULT '',
  ref_type   TEXT    NOT NULL DEFAULT '',
  ref_id     TEXT    NOT NULL DEFAULT '',
  read_at    INTEGER,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE chat_draft (
  user_id         TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  conversation_id TEXT    NOT NULL REFERENCES chat_conversation (id) ON DELETE CASCADE,
  content         TEXT    NOT NULL,
  updated_at      INTEGER NOT NULL,
  PRIMARY KEY (user_id, conversation_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE ssh_quick_group (
  id         TEXT    PRIMARY KEY,
  user_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  title      TEXT    NOT NULL,
  sort_order INTEGER NOT NULL DEFAULT 0,
  is_default INTEGER NOT NULL DEFAULT 0 CHECK (is_default IN (0, 1)),
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE ssh_quick_command (
  id         TEXT    PRIMARY KEY,
  user_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  group_id   TEXT    NOT NULL REFERENCES ssh_quick_group (id) ON DELETE CASCADE,
  title      TEXT    NOT NULL,
  command    TEXT    NOT NULL,
  enter      INTEGER NOT NULL DEFAULT 0 CHECK (enter IN (0, 1)),
  sort_order INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE ssh_history_command (
  id         TEXT    PRIMARY KEY,
  user_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  command    TEXT    NOT NULL,
  created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE music_track (
  id          TEXT    PRIMARY KEY,
  user_id     TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  title       TEXT    NOT NULL,
  artist      TEXT    NOT NULL DEFAULT '',
  album       TEXT    NOT NULL DEFAULT '',
  duration    REAL    NOT NULL DEFAULT 0,
  path        TEXT    NOT NULL,
  cover       TEXT    NOT NULL DEFAULT '',
  video_path  TEXT    NOT NULL DEFAULT '',   -- 可选 MV，文件放在文件库，只保存 blob 哈希和大小
  video_size  INTEGER NOT NULL DEFAULT 0,
  lyrics      TEXT    NOT NULL DEFAULT '',
  visibility  TEXT    NOT NULL DEFAULT 'private'
              CHECK (visibility IN ('public', 'private')),
  size        INTEGER NOT NULL DEFAULT 0,
  title_sort  TEXT    NOT NULL DEFAULT '',
  artist_sort TEXT    NOT NULL DEFAULT '',
  album_sort  TEXT    NOT NULL DEFAULT '',
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL,
  deleted_at  INTEGER
) STRICT;

CREATE TABLE music_playlist (
  id         TEXT    PRIMARY KEY,
  user_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  name       TEXT    NOT NULL,
  visibility TEXT    NOT NULL DEFAULT 'private'
             CHECK (visibility IN ('public', 'private')),
  sort_order INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  deleted_at INTEGER
) STRICT;

CREATE TABLE music_playlist_item (
  playlist_id TEXT    NOT NULL REFERENCES music_playlist (id) ON DELETE CASCADE,
  track_id    TEXT    NOT NULL REFERENCES music_track (id) ON DELETE CASCADE,
  sort_order  INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (playlist_id, track_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE music_playlist_favorite (
  user_id     TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  playlist_id TEXT    NOT NULL REFERENCES music_playlist (id) ON DELETE CASCADE,
  created_at  INTEGER NOT NULL,
  PRIMARY KEY (user_id, playlist_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE music_favorite (
  user_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  track_id   TEXT    NOT NULL REFERENCES music_track (id) ON DELETE CASCADE,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, track_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE music_playback (
  user_id     TEXT    PRIMARY KEY REFERENCES user (id) ON DELETE CASCADE,
  track_id    TEXT    REFERENCES music_track (id) ON DELETE SET NULL,
  queue       TEXT    NOT NULL DEFAULT '[]',
  position    REAL    NOT NULL DEFAULT 0,
  playing     INTEGER NOT NULL DEFAULT 0 CHECK (playing IN (0, 1)),
  repeat      TEXT    NOT NULL DEFAULT 'all'
              CHECK (repeat IN ('off', 'all', 'one')),
  shuffle     INTEGER NOT NULL DEFAULT 0 CHECK (shuffle IN (0, 1)),
  device_id   TEXT    NOT NULL DEFAULT '',
  device_name TEXT    NOT NULL DEFAULT '',
  updated_at  INTEGER NOT NULL
) STRICT;

CREATE TABLE music_subsonic_account (
  user_id      TEXT    PRIMARY KEY REFERENCES user (id) ON DELETE CASCADE,
  password_enc TEXT    NOT NULL,
  enabled      INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
  created_at   INTEGER NOT NULL,
  updated_at   INTEGER NOT NULL
) STRICT;

CREATE TABLE wallpaper (
  id         TEXT    PRIMARY KEY,
  user_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  title      TEXT    NOT NULL,
  path       TEXT    NOT NULL,
  type       TEXT    NOT NULL CHECK (type IN ('desktop', 'mobile')),
  width      INTEGER NOT NULL DEFAULT 0,
  height     INTEGER NOT NULL DEFAULT 0,
  size       INTEGER NOT NULL DEFAULT 0,
  visibility TEXT    NOT NULL DEFAULT 'private'
             CHECK (visibility IN ('public', 'private')),
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  deleted_at INTEGER
) STRICT;

CREATE TABLE wallpaper_favorite (
  user_id      TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  wallpaper_id TEXT    NOT NULL REFERENCES wallpaper (id) ON DELETE CASCADE,
  created_at   INTEGER NOT NULL,
  PRIMARY KEY (user_id, wallpaper_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE clipboard (
  user_id    TEXT    PRIMARY KEY REFERENCES user (id) ON DELETE CASCADE,
  text       TEXT    NOT NULL,
  source     TEXT    NOT NULL DEFAULT '',
  updated_at INTEGER NOT NULL
) STRICT, WITHOUT ROWID;

CREATE TABLE task (
  id          TEXT    PRIMARY KEY,
  user_id     TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  app         TEXT    NOT NULL,
  type        TEXT    NOT NULL,
  title       TEXT    NOT NULL,
  detail      TEXT    NOT NULL DEFAULT '',
  status      TEXT    NOT NULL CHECK (status IN ('queued', 'running', 'done', 'error', 'cancelled', 'interrupted')),
  files_done  INTEGER NOT NULL DEFAULT 0,
  files_total INTEGER,
  bytes_done  INTEGER NOT NULL DEFAULT 0,
  bytes_total INTEGER,
  items_done  INTEGER NOT NULL DEFAULT 0,
  items_total INTEGER,
  error       TEXT    NOT NULL DEFAULT '',
  result      TEXT,
  created_at  INTEGER NOT NULL,
  started_at  INTEGER,
  finished_at INTEGER
) STRICT;

-- 每个用户视角下的会话摘要（列表项）：
-- cleared_at / cleared_id 是「清空聊天」的游标水位，只清自己的视图
CREATE TABLE chat_thread (
  user_id              TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  conversation_id      TEXT    NOT NULL REFERENCES chat_conversation (id) ON DELETE CASCADE,
  peer_id              TEXT    REFERENCES user (id) ON DELETE SET NULL,
  last_message_id      TEXT,
  last_message_at      INTEGER NOT NULL DEFAULT 0,
  last_message_kind    TEXT    NOT NULL DEFAULT '',
  last_message_preview TEXT    NOT NULL DEFAULT '',
  last_message_from    TEXT    NOT NULL DEFAULT '',
  unread               INTEGER NOT NULL DEFAULT 0,
  last_read_at         INTEGER,
  last_read_id         TEXT,
  cleared_at           INTEGER,
  cleared_id           TEXT,
  pinned_at            INTEGER,
  updated_at           INTEGER NOT NULL,
  PRIMARY KEY (user_id, conversation_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE share (
  id                   TEXT    PRIMARY KEY,
  user_id              TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  kind                 TEXT    NOT NULL
                       CHECK (kind IN ('file', 'dir', 'note', 'bookmark_group', 'playlist', 'notebook')),
  target_id            TEXT    NOT NULL,
  token                TEXT    NOT NULL UNIQUE,
  title                TEXT    NOT NULL,
  password_hash        TEXT    NOT NULL DEFAULT '',
  allow_private_tracks INTEGER NOT NULL DEFAULT 0,
  expires_at           INTEGER,
  created_at           INTEGER NOT NULL,
  revoked_at           INTEGER,
  last_access_at       INTEGER,
  views                INTEGER NOT NULL DEFAULT 0,
  downloads            INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE TABLE search_engine (
  id         TEXT    PRIMARY KEY,
  user_id    TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  name       TEXT    NOT NULL,
  letter     TEXT    NOT NULL DEFAULT '',
  color      TEXT    NOT NULL DEFAULT '#0aa1e0',
  url        TEXT    NOT NULL,
  icon       TEXT    NOT NULL DEFAULT '',
  sort_order INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE search_preference (
  user_id           TEXT PRIMARY KEY REFERENCES user (id) ON DELETE CASCADE,
  current_engine_id TEXT REFERENCES search_engine (id) ON DELETE SET NULL
) STRICT;

CREATE TABLE search_history (
  id          TEXT    PRIMARY KEY,
  user_id     TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  query       TEXT    NOT NULL,
  engine_id   TEXT    REFERENCES search_engine (id) ON DELETE SET NULL,
  engine_name TEXT    NOT NULL DEFAULT '',
  kind        TEXT    NOT NULL DEFAULT 'search'
              CHECK (kind IN ('search', 'url')),
  searched_at INTEGER NOT NULL,
  UNIQUE (user_id, query)
) STRICT;

CREATE TABLE bookmark_history (
  user_id     TEXT    NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  bookmark_id TEXT    NOT NULL REFERENCES bookmark (id) ON DELETE CASCADE,
  opened_at   INTEGER NOT NULL,
  PRIMARY KEY (user_id, bookmark_id)
) STRICT, WITHOUT ROWID;

CREATE INDEX idx_user_status ON user (status);

CREATE UNIQUE INDEX idx_user_receive_token
  ON user (receive_token) WHERE receive_token != '';

CREATE UNIQUE INDEX idx_user_single_superadmin
  ON user (is_superadmin) WHERE is_superadmin = 1;

CREATE INDEX idx_session_user ON session (user_id);

CREATE INDEX idx_session_expires ON session (expires_at);

CREATE INDEX idx_notebook_user_parent
  ON notebook (user_id, parent_id, sort_order, id);

CREATE INDEX idx_notebook_user_deleted
  ON notebook (user_id, deleted_at);

CREATE INDEX idx_note_list
  ON note (user_id, status, pinned DESC, updated_at DESC, id DESC);

CREATE INDEX idx_note_notebook
  ON note (notebook_id, updated_at DESC, id DESC);

CREATE INDEX idx_note_trashed
  ON note (user_id, deleted_at DESC)
  WHERE status = 'trashed';

CREATE INDEX idx_note_tree
  ON note (user_id, parent_note_id, pinned DESC, updated_at DESC, id DESC);

CREATE INDEX idx_note_folder_children
  ON note (user_id, notebook_id, parent_note_id, sort_order DESC, updated_at DESC, id DESC);

CREATE INDEX idx_note_sort_page
  ON note (user_id, status, sort_order DESC, updated_at DESC, id DESC);

CREATE INDEX idx_note_tag_tag ON note_tag (tag_id, note_id);

CREATE INDEX idx_note_revision_note
  ON note_revision (user_id, note_id, created_at DESC);

CREATE INDEX idx_file_trash_user
  ON file_trash (user_id, deleted_at DESC);

CREATE INDEX idx_bmk_group_user_parent
  ON bmk_group (user_id, parent_id, sort_order, id);

CREATE INDEX idx_bookmark_user_group
  ON bookmark (user_id, group_id, sort_order, created_at DESC, id);

CREATE INDEX idx_bookmark_user_updated
  ON bookmark (user_id, updated_at DESC, id DESC);

CREATE INDEX idx_bookmark_user_deleted
  ON bookmark (user_id, deleted_at DESC);

-- 单聊唯一键：两个人只有一个会话；群聊的 direct_key 为空，不参与唯一约束
CREATE UNIQUE INDEX idx_chat_conversation_direct
  ON chat_conversation (direct_key) WHERE direct_key <> '';

CREATE INDEX idx_chat_conversation_type
  ON chat_conversation (type, updated_at DESC);

CREATE INDEX idx_chat_member_user
  ON chat_member (user_id, conversation_id);

CREATE INDEX idx_chat_member_conversation
  ON chat_member (conversation_id, joined_at);

CREATE INDEX idx_chat_message_page
  ON chat_message (conversation_id, created_at DESC, id DESC);

CREATE INDEX idx_chat_message_unread
  ON chat_message (conversation_id, read_at, created_at DESC);

CREATE INDEX idx_chat_message_reply_to
  ON chat_message (reply_to_id) WHERE reply_to_id IS NOT NULL;

CREATE INDEX idx_chat_draft_user
  ON chat_draft (user_id, updated_at DESC);

CREATE INDEX idx_chat_thread_page
  ON chat_thread (user_id, last_message_at DESC, conversation_id ASC);

CREATE INDEX idx_chat_thread_peer
  ON chat_thread (user_id, peer_id) WHERE peer_id IS NOT NULL;

CREATE INDEX idx_chat_message_content
  ON chat_message (content);

CREATE INDEX idx_reminder_user
  ON reminder (user_id, done_at, due_at);

CREATE INDEX idx_reminder_pending
  ON reminder (done_at, notified_at, due_at);

CREATE INDEX idx_reminder_pending_page
  ON reminder (user_id, pinned DESC,
               (COALESCE(due_at, 9007199254740991)) ASC,
               created_at DESC, id ASC)
  WHERE done_at IS NULL;

CREATE INDEX idx_reminder_done_page
  ON reminder (user_id, done_at DESC, id ASC)
  WHERE done_at IS NOT NULL;

CREATE INDEX idx_image_host_user
  ON image_host (user_id, created_at DESC);

CREATE INDEX idx_ssh_group_user
  ON ssh_group (user_id, parent_id, sort_order, id);

CREATE INDEX idx_ssh_host_user
  ON ssh_host (user_id, group_id, title, id);

CREATE INDEX idx_ssh_host_sort
  ON ssh_host (user_id, group_id, sort_order, title, id);

CREATE INDEX idx_ssh_quick_group_user
  ON ssh_quick_group (user_id, sort_order, id);

CREATE INDEX idx_ssh_quick_command_group
  ON ssh_quick_command (group_id, sort_order, id);

CREATE INDEX idx_ssh_history_user
  ON ssh_history_command (user_id, created_at DESC);

CREATE INDEX idx_file_favorite_user
  ON file_favorite (user_id, created_at DESC);

CREATE INDEX idx_file_history_user
  ON file_history (user_id, opened_at DESC);

CREATE INDEX idx_file_revision_path
  ON file_revision (user_id, path, created_at DESC);

CREATE INDEX idx_library_blob_quick
  ON library_blob (quick_hash, size);

CREATE INDEX idx_library_ref_blob
  ON library_ref (blob_hash);

CREATE INDEX idx_library_ref_user
  ON library_ref (user_id, owner_type);

CREATE INDEX idx_friend_request_to
  ON friend_request (to_id, status, created_at DESC);

CREATE INDEX idx_friend_request_from
  ON friend_request (from_id, status, created_at DESC);

CREATE INDEX idx_friendship_friend
  ON friendship (friend_id, user_id);

CREATE INDEX idx_notification_user
  ON notification (user_id, read_at, updated_at DESC);

CREATE INDEX idx_notification_ref
  ON notification (user_id, ref_type, ref_id, read_at);

CREATE INDEX idx_music_track_owner
  ON music_track (user_id, created_at DESC);

CREATE INDEX idx_music_track_visibility
  ON music_track (visibility, created_at DESC);

CREATE INDEX idx_music_track_path
  ON music_track (path);

CREATE INDEX idx_music_track_title_sort
  ON music_track (title_sort, id);

CREATE INDEX idx_music_track_artist_sort
  ON music_track (artist_sort, title_sort, id);

CREATE INDEX idx_music_track_album_sort
  ON music_track (album_sort, title_sort, id);

CREATE INDEX idx_music_track_subsonic_album
  ON music_track (artist, album);

CREATE INDEX idx_music_track_subsonic_artist
  ON music_track (artist);

CREATE INDEX idx_music_track_video
  ON music_track (created_at DESC, id DESC)
  WHERE video_path <> '';

CREATE INDEX idx_music_playlist_owner
  ON music_playlist (user_id, created_at);

CREATE INDEX idx_music_playlist_visibility
  ON music_playlist (visibility, updated_at DESC);

CREATE INDEX idx_music_playlist_sort
  ON music_playlist (user_id, sort_order, created_at, id);

CREATE INDEX idx_music_playlist_favorite_playlist
  ON music_playlist_favorite (playlist_id, created_at DESC);

CREATE INDEX idx_music_favorite_user
  ON music_favorite (user_id, created_at DESC);

CREATE UNIQUE INDEX idx_wallpaper_owner_path
  ON wallpaper (user_id, path);

CREATE INDEX idx_wallpaper_user_type
  ON wallpaper (user_id, type, created_at DESC);

CREATE INDEX idx_wallpaper_visibility_type
  ON wallpaper (visibility, type, created_at DESC);

CREATE INDEX idx_wallpaper_favorite_wallpaper
  ON wallpaper_favorite (wallpaper_id, created_at DESC);

CREATE UNIQUE INDEX idx_image_host_owner_path
  ON image_host (user_id, path);

CREATE INDEX idx_image_host_deleted
  ON image_host (user_id, deleted_at);

CREATE INDEX idx_wallpaper_deleted
  ON wallpaper (user_id, deleted_at);

CREATE INDEX idx_music_track_deleted
  ON music_track (user_id, deleted_at);

CREATE INDEX idx_music_playlist_deleted
  ON music_playlist (user_id, deleted_at);

CREATE INDEX idx_task_user_created
  ON task (user_id, created_at DESC);

CREATE INDEX idx_search_engine_user
  ON search_engine (user_id, sort_order, created_at, id);

CREATE INDEX idx_search_history_user
  ON search_history (user_id, searched_at DESC, id DESC);

CREATE INDEX idx_bookmark_history_user
  ON bookmark_history (user_id, opened_at DESC, bookmark_id);

CREATE INDEX idx_share_user
  ON share (user_id, created_at DESC);

CREATE INDEX idx_share_target
  ON share (user_id, kind, target_id);

CREATE INDEX idx_chat_conversation_avatar ON chat_conversation (avatar);

CREATE INDEX idx_music_track_cover ON music_track (cover);

CREATE INDEX idx_music_track_video_path ON music_track (video_path);

CREATE INDEX idx_wallpaper_path ON wallpaper (path);

CREATE INDEX idx_image_host_path ON image_host (path);

CREATE INDEX idx_user_avatar ON user (avatar);

CREATE INDEX idx_bookmark_icon ON bookmark (icon);

CREATE INDEX idx_search_engine_icon ON search_engine (icon);

CREATE UNIQUE INDEX idx_notification_unread_dedupe_unique
  ON notification (user_id, dedupe_key) WHERE read_at IS NULL AND dedupe_key <> '';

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
  ON reminder (due_at)
  WHERE done_at IS NULL AND notified_at IS NULL;

-- +goose StatementBegin
CREATE TRIGGER note_fts_ai AFTER INSERT ON note BEGIN
  INSERT INTO note_fts (rowid, title, content)
  VALUES (new.rowid, new.title, new.content);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER note_fts_ad AFTER DELETE ON note BEGIN
  INSERT INTO note_fts (note_fts, rowid, title, content)
  VALUES ('delete', old.rowid, old.title, old.content);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER note_fts_au AFTER UPDATE OF title, content ON note BEGIN
  INSERT INTO note_fts (note_fts, rowid, title, content)
  VALUES ('delete', old.rowid, old.title, old.content);
  INSERT INTO note_fts (rowid, title, content)
  VALUES (new.rowid, new.title, new.content);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_superadmin_no_delete
BEFORE DELETE ON user
WHEN OLD.is_superadmin = 1
BEGIN
  SELECT RAISE(ABORT, 'superadmin cannot be deleted');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER trg_superadmin_no_disable
BEFORE UPDATE OF status ON user
WHEN OLD.is_superadmin = 1 AND NEW.status != 'active'
BEGIN
  SELECT RAISE(ABORT, 'superadmin cannot be disabled');
END;
-- +goose StatementEnd
