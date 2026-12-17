/**
 * 文件库 blob 的全局使用判定与失效引用清理规则。
 *
 * 新增保存 blob hash 的业务表时，只需要维护这一个文件：
 * - `BLOB_IN_USE_SQL`：判断 blob 是否仍被业务数据引用（GC / sweep 兜底）；
 * - `ORPHAN_REF_SQL`：按 owner_type 清理已失效的 `library_ref` 行。
 */
export const BLOB_IN_USE_SQL = `
  SELECT 1 FROM library_ref WHERE blob_hash = ?
  UNION ALL SELECT 1 FROM chat_message m
    WHERE m.type NOT IN ('text', 'system') AND m.content = ?
      AND EXISTS (
        SELECT 1 FROM chat_member cm
        WHERE cm.conversation_id = m.conversation_id AND cm.left_at IS NULL
      )
  UNION ALL SELECT 1 FROM chat_conversation c
    WHERE c.avatar = ?
      AND EXISTS (
        SELECT 1 FROM chat_member cm
        WHERE cm.conversation_id = c.id AND cm.left_at IS NULL
      )
  UNION ALL SELECT 1 FROM music_track WHERE path = ? OR cover = ? OR video_path = ?
  UNION ALL SELECT 1 FROM wallpaper WHERE path = ?
  UNION ALL SELECT 1 FROM image_host WHERE path = ?
  UNION ALL SELECT 1 FROM user WHERE avatar = ?
  UNION ALL SELECT 1 FROM bookmark WHERE icon = ?
  UNION ALL SELECT 1 FROM search_engine WHERE icon = ?
`;

export const BLOB_IN_USE_PARAMS = 11;

export const ORPHAN_REF_SQL: Record<string, string> = {
  chat: `owner_type = 'chat'
    AND NOT EXISTS (
      SELECT 1 FROM chat_message m
      JOIN chat_member cm ON cm.conversation_id = m.conversation_id AND cm.left_at IS NULL
      WHERE m.type NOT IN ('text', 'system') AND m.content = library_ref.blob_hash
    )
    AND NOT EXISTS (
      SELECT 1 FROM chat_conversation c
      JOIN chat_member cm ON cm.conversation_id = c.id AND cm.left_at IS NULL
      WHERE c.avatar <> '' AND c.avatar = library_ref.blob_hash
    )`,
  music: `owner_type = 'music'
    AND NOT EXISTS (
      SELECT 1 FROM music_track t
      WHERE t.id = library_ref.owner_id AND t.path = library_ref.blob_hash
    )`,
  music_cover: `owner_type = 'music_cover'
    AND NOT EXISTS (
      SELECT 1 FROM music_track t
      WHERE t.id = library_ref.owner_id AND t.cover = library_ref.blob_hash
    )`,
  music_video: `owner_type = 'music_video'
    AND NOT EXISTS (
      SELECT 1 FROM music_track t
      WHERE t.id = library_ref.owner_id AND t.video_path = library_ref.blob_hash
    )`,
  wallpaper: `owner_type = 'wallpaper'
    AND NOT EXISTS (
      SELECT 1 FROM wallpaper w
      WHERE w.id = library_ref.owner_id AND w.path = library_ref.blob_hash
    )`,
  image: `owner_type = 'image'
    AND NOT EXISTS (
      SELECT 1 FROM image_host i
      WHERE i.id = library_ref.owner_id AND i.path = library_ref.blob_hash
    )`,
  avatar: `owner_type = 'avatar'
    AND NOT EXISTS (
      SELECT 1 FROM user u
      WHERE u.id = library_ref.owner_id AND u.avatar = library_ref.blob_hash
    )`,
  bookmark_icon: `owner_type = 'bookmark_icon'
    AND NOT EXISTS (
      SELECT 1 FROM bookmark b
      WHERE b.id = library_ref.owner_id AND b.icon = library_ref.blob_hash
    )`,
  // 预览引用只用于保存前展示，宽限期后统一清理
  bookmark_icon_preview: `owner_type = 'bookmark_icon_preview'`,
  search_engine_icon: `owner_type = 'search_engine_icon'
    AND NOT EXISTS (
      SELECT 1 FROM search_engine s
      WHERE s.id = library_ref.owner_id AND s.icon = library_ref.blob_hash
    )`,
};
