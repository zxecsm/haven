package library

import (
	"context"
	"database/sql"
	"errors"
)

func isNoRows(err error) bool {
	return errors.Is(err, sql.ErrNoRows)
}

// BlobInUseSQL 判断 blob 是否仍被业务数据引用（11 个 ? 占位参数，全部传同一个 hash）。
const BlobInUseSQL = `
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
`

// BlobInUseParams 是 BlobInUseSQL 的参数个数。
const BlobInUseParams = 11

type orphanRefRule struct {
	Type    string
	Where   string
	GraceMs int64
}

// OrphanRefRules 按旧 blobRefs.ts 的顺序保存各 owner_type 的失效引用清理条件。
var OrphanRefRules = []orphanRefRule{
	{
		Type: "chat",
		Where: `owner_type = 'chat'
    AND NOT EXISTS (
      SELECT 1 FROM chat_message m
      JOIN chat_member cm ON cm.conversation_id = m.conversation_id AND cm.left_at IS NULL
      WHERE m.type NOT IN ('text', 'system')
        AND m.content = library_ref.blob_hash
        AND instr(library_ref.owner_id, ':') > 1
        AND m.from_id = substr(library_ref.owner_id, 1, instr(library_ref.owner_id, ':') - 1)
    )
    AND NOT EXISTS (
      SELECT 1 FROM chat_conversation c
      JOIN chat_member cm ON cm.conversation_id = c.id AND cm.left_at IS NULL
      WHERE c.avatar <> '' AND c.avatar = library_ref.blob_hash
        AND instr(library_ref.owner_id, ':') > 1
        AND cm.user_id = substr(library_ref.owner_id, 1, instr(library_ref.owner_id, ':') - 1)
    )`,
	},
	{
		Type: "music",
		Where: `owner_type = 'music'
    AND NOT EXISTS (
      SELECT 1 FROM music_track t
      WHERE t.id = library_ref.owner_id AND t.path = library_ref.blob_hash
    )`,
	},
	{
		Type: "music_cover",
		Where: `owner_type = 'music_cover'
    AND NOT EXISTS (
      SELECT 1 FROM music_track t
      WHERE t.id = library_ref.owner_id AND t.cover = library_ref.blob_hash
    )`,
	},
	{
		Type: "music_video",
		Where: `owner_type = 'music_video'
    AND NOT EXISTS (
      SELECT 1 FROM music_track t
      WHERE t.id = library_ref.owner_id AND t.video_path = library_ref.blob_hash
    )`,
	},
	{
		Type: "wallpaper",
		Where: `owner_type = 'wallpaper'
    AND NOT EXISTS (
      SELECT 1 FROM wallpaper w
      WHERE w.id = library_ref.owner_id AND w.path = library_ref.blob_hash
    )`,
	},
	{
		Type: "image",
		Where: `owner_type = 'image'
    AND NOT EXISTS (
      SELECT 1 FROM image_host i
      WHERE i.id = library_ref.owner_id AND i.path = library_ref.blob_hash
    )`,
	},
	{
		Type: "avatar",
		Where: `owner_type = 'avatar'
    AND NOT EXISTS (
      SELECT 1 FROM user u
      WHERE u.id = library_ref.owner_id AND u.avatar = library_ref.blob_hash
    )`,
	},
	{
		Type: "bookmark_icon",
		Where: `owner_type = 'bookmark_icon'
    AND NOT EXISTS (
      SELECT 1 FROM bookmark b
      WHERE b.id = library_ref.owner_id AND b.icon = library_ref.blob_hash
    )`,
	},
	{
		// 预览引用只用于保存前展示，宽限期后统一清理（放宽到 24 小时，避免长开编辑页失效）
		Type:    "bookmark_icon_preview",
		Where:   `owner_type = 'bookmark_icon_preview'`,
		GraceMs: 24 * 60 * 60 * 1000,
	},
	{
		// 秒传消费后的临时保护引用；正常结束后立即删除，异常崩溃时按宽限期兜底清理
		Type:    "instant_pin",
		Where:   `owner_type = 'instant_pin'`,
		GraceMs: 24 * 60 * 60 * 1000,
	},
	{
		Type: "search_engine_icon",
		Where: `owner_type = 'search_engine_icon'
    AND NOT EXISTS (
      SELECT 1 FROM search_engine s
      WHERE s.id = library_ref.owner_id AND s.icon = library_ref.blob_hash
    )`,
	},
}

// BlobInUse 判断 blob 是否仍被任何业务数据引用。
func (s *Service) BlobInUse(ctx context.Context, hash string) (bool, error) {
	args := make([]any, BlobInUseParams)
	for i := range args {
		args[i] = hash
	}
	var one int
	err := s.DB.SQL.QueryRowContext(ctx, BlobInUseSQL, args...).Scan(&one)
	if err != nil {
		if isNoRows(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
