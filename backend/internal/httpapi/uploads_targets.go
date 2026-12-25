package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

/* ----------------------------- 聊天附件 ----------------------------- */

var uploadImageMime = map[string]string{
	"image/png": "png", "image/jpeg": "jpg", "image/gif": "gif",
	"image/webp": "webp", "image/avif": "avif",
}

var uploadVoiceMime = map[string]string{
	"audio/webm": "webm", "audio/ogg": "ogg", "audio/mpeg": "mp3",
	"audio/wav": "wav", "audio/mp4": "m4a",
}

var uploadExtMime = map[string]string{
	"png": "image/png", "jpg": "image/jpeg", "jpeg": "image/jpeg", "gif": "image/gif",
	"webp": "image/webp", "avif": "image/avif", "webm": "audio/webm", "ogg": "audio/ogg",
	"mp3": "audio/mpeg", "wav": "audio/wav", "m4a": "audio/mp4",
}

func uploadChatLimits(cfg config.FileConfig) map[string]int64 {
	return map[string]int64{
		"image": cfg.Uploads.ChatImage,
		"voice": cfg.Uploads.ChatVoice,
		"file":  cfg.Uploads.ChatFile,
	}
}

func uploadNormalizeImageMime(mime string) string {
	value := mime
	if idx := strings.IndexByte(value, ';'); idx >= 0 {
		value = value[:idx]
	}
	value = strings.ToLower(noteTrimSpace(value))
	if value == "image/jpg" || value == "image/pjpeg" {
		return "image/jpeg"
	}
	return value
}

func uploadSanitizeName(value, fallback string) string {
	var b strings.Builder
	for _, r := range value {
		switch r {
		case '\\', '/', ':', '*', '?', '"', '<', '>', '|':
			continue
		}
		if r <= 0x1f {
			continue
		}
		b.WriteRune(r)
	}
	collapsed := noteCollapseSpaces(b.String())
	// noteCollapseSpaces 把换行等空白压成普通空格，此处不再保留 BOM 以外的特殊分隔。
	collapsed = noteTrimSpace(collapsed)
	result := truncateString(collapsed, 120)
	if result == "" {
		return fallback
	}
	return result
}

type uploadAttachmentSpecResult struct {
	Ext  string
	Mime string
	Name string
}

func uploadAttachmentSpec(kind, mime, originalName string) (*uploadAttachmentSpecResult, error) {
	mimeType := uploadNormalizeImageMime(mime)
	ext := ""
	switch kind {
	case "image":
		ext = uploadImageMime[mimeType]
		if ext == "" {
			return nil, apperr.BadRequest("只支持 PNG/JPG/GIF/WebP/AVIF 图片")
		}
	case "voice":
		ext = uploadVoiceMime[mimeType]
		if ext == "" {
			return nil, apperr.BadRequest("不支持的语音格式")
		}
	default:
		if idx := strings.LastIndex(originalName, "."); idx >= 0 {
			ext = originalName[idx+1:]
		} else {
			ext = originalName
		}
		ext = strings.ToLower(ext)
		var cleaned strings.Builder
		for _, r := range ext {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
				cleaned.WriteRune(r)
			}
		}
		ext = truncateString(cleaned.String(), 10)
		if ext == "" {
			ext = "bin"
		}
	}
	outMime := "application/octet-stream"
	if mapped, ok := uploadExtMime[ext]; ok {
		outMime = mapped
	}
	fallback := "文件"
	if kind == "image" {
		fallback = "图片"
	}
	return &uploadAttachmentSpecResult{
		Ext:  ext,
		Mime: outMime,
		Name: uploadSanitizeName(originalName, fallback),
	}, nil
}

func (s *serverState) uploadLib() *library.Service {
	if s.lib != nil {
		return s.lib
	}
	return &library.Service{DB: s.db, Paths: s.paths, Config: s.config}
}

func (s *serverState) uploadQuickHashFile(path string) (string, error) {
	return library.QuickHashFile(path)
}

type uploadConversationCtx struct {
	Type        string
	JoinedRowid int64
}

func (s *serverState) uploadRequireConversationMember(ctx context.Context, userID, conversationID string) (*uploadConversationCtx, error) {
	if s.db == nil || s.db.SQL == nil {
		return nil, apperr.NotFound("会话不存在")
	}
	var convType string
	err := s.db.SQL.QueryRowContext(ctx, "SELECT type FROM chat_conversation WHERE id = ?", conversationID).Scan(&convType)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperr.NotFound("会话不存在")
	}
	if err != nil {
		return nil, err
	}
	var joinedRowid int64
	err = s.db.SQL.QueryRowContext(ctx,
		"SELECT joined_rowid FROM chat_member WHERE conversation_id = ? AND user_id = ? AND left_at IS NULL",
		conversationID, userID).Scan(&joinedRowid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperr.NotFound("会话不存在")
	}
	if err != nil {
		return nil, err
	}
	return &uploadConversationCtx{Type: convType, JoinedRowid: joinedRowid}, nil
}

func (s *serverState) uploadAssertCanChatDirect(ctx context.Context, userID, conversationID string, conv *uploadConversationCtx) error {
	if conv.Type != "direct" {
		return nil
	}
	rows, err := s.db.SQL.QueryContext(ctx,
		"SELECT user_id FROM chat_member WHERE conversation_id = ? AND left_at IS NULL", conversationID)
	if err != nil {
		return err
	}
	defer rows.Close()
	peerID := userID
	for rows.Next() {
		var memberID string
		if err := rows.Scan(&memberID); err != nil {
			return err
		}
		if memberID != userID {
			peerID = memberID
			break
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if peerID == userID {
		return nil
	}
	var one int
	err = s.db.SQL.QueryRowContext(ctx,
		"SELECT 1 FROM friendship WHERE user_id = ? AND friend_id = ? LIMIT 1", userID, peerID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return apperr.Forbidden("你们还不是朋友，请先发送好友申请")
	}
	return err
}

func (s *serverState) uploadChatSaveFile(ctx context.Context, userID string, meta *uploadMeta, partPath, fullHash, quickHash string) (map[string]any, error) {
	spec, err := uploadAttachmentSpec(meta.Kind, meta.Mime, meta.Name)
	if err != nil {
		return nil, err
	}
	lib := s.uploadLib()
	stored, err := lib.StoreTempWithHash(ctx, partPath, spec.Mime, fullHash, quickHash)
	if err != nil {
		return nil, err
	}
	if err := lib.SetRef(ctx, "chat", userID+":"+stored.Hash, userID, stored.Hash); err != nil {
		return nil, err
	}
	return map[string]any{
		"key":  stored.Hash,
		"url":  "/api/chat/file/" + stored.Hash,
		"name": spec.Name,
		"size": stored.Size,
		"mime": spec.Mime,
		"type": meta.Kind,
	}, nil
}

type uploadChatMessageRow struct {
	Rowid          int64
	ID             string
	ConversationID string
	FromID         sql.NullString
	Type           string
	Content        string
	Meta           string
	Duration       float64
	ReplyToID      sql.NullString
	CreatedAt      int64
}

func (s *serverState) uploadChatFindMessage(ctx context.Context, messageID string) (*uploadChatMessageRow, error) {
	var row uploadChatMessageRow
	err := s.db.SQL.QueryRowContext(ctx,
		`SELECT rowid, id, conversation_id, from_id, type, content, meta, duration, reply_to_id, created_at
		 FROM chat_message WHERE id = ?`, messageID).
		Scan(&row.Rowid, &row.ID, &row.ConversationID, &row.FromID, &row.Type, &row.Content,
			&row.Meta, &row.Duration, &row.ReplyToID, &row.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func uploadAvatarURL(row *uploadChatUser) string {
	if row == nil || row.Avatar == "" {
		return ""
	}
	return fmt.Sprintf("/api/users/avatar/%s?v=%d", row.ID, row.UpdatedAt)
}

type uploadChatUser struct {
	ID          string
	Username    string
	DisplayName string
	Avatar      string
	UpdatedAt   int64
}

func (s *serverState) uploadChatUser(ctx context.Context, userID string) *uploadChatUser {
	if s.db == nil || s.db.SQL == nil || userID == "" {
		return nil
	}
	var u uploadChatUser
	err := s.db.SQL.QueryRowContext(ctx,
		"SELECT id, username, display_name, avatar, updated_at FROM user WHERE id = ?", userID).
		Scan(&u.ID, &u.Username, &u.DisplayName, &u.Avatar, &u.UpdatedAt)
	if err != nil {
		return nil
	}
	return &u
}

func uploadChatDisplayName(u *uploadChatUser) string {
	if u == nil {
		return "系统"
	}
	if noteTrimSpace(u.DisplayName) != "" {
		return noteTrimSpace(u.DisplayName)
	}
	if noteTrimSpace(u.Username) != "" {
		return noteTrimSpace(u.Username)
	}
	return "系统"
}

func (s *serverState) uploadChatBlobInfo(ctx context.Context, hash string) (int64, string) {
	if s.db == nil || s.db.SQL == nil {
		return 0, ""
	}
	var size int64
	var mime string
	err := s.db.SQL.QueryRowContext(ctx,
		"SELECT size, mime FROM library_blob WHERE hash = ?", hash).Scan(&size, &mime)
	if err != nil {
		return 0, ""
	}
	return size, mime
}

func uploadChatReplyPreview(row *uploadChatMessageRow) string {
	if row == nil {
		return ""
	}
	if row.Type == "system" {
		return row.Content
	}
	switch row.Type {
	case "image":
		return "[图片]"
	case "voice":
		return "[语音]"
	case "file":
		if row.Meta != "" {
			return "[文件] " + row.Meta
		}
		return "[文件] 附件"
	default:
		return row.Content
	}
}

func (s *serverState) uploadChatPublicMessage(ctx context.Context, row *uploadChatMessageRow, viewerID string) map[string]any {
	hasFile := row.Type == "image" || row.Type == "file" || row.Type == "voice"
	fileURL := ""
	var size int64
	if hasFile {
		fileURL = "/api/chat/file/" + row.Content
		size, _ = s.uploadChatBlobInfo(ctx, row.Content)
	}
	isSystem := row.Type == "system"
	var sender *uploadChatUser
	if row.FromID.Valid {
		sender = s.uploadChatUser(ctx, row.FromID.String)
	}
	fromName := "系统"
	if isSystem {
		fromName = "系统"
	} else if sender != nil {
		fromName = uploadChatDisplayName(sender)
	}
	content := row.Content
	if hasFile {
		content = ""
	}
	thumbURL := ""
	if row.Type == "image" && fileURL != "" {
		if size >= 100*1024 {
			thumbURL = "/api/chat/thumb/" + row.Content
		} else {
			thumbURL = fileURL
		}
	}
	var replyTo any = nil
	if row.ReplyToID.Valid && row.ReplyToID.String != "" {
		target, _ := s.uploadChatFindMessage(ctx, row.ReplyToID.String)
		if target == nil {
			replyTo = map[string]any{
				"id": row.ReplyToID.String, "fromId": "", "fromName": "", "fromAvatar": "",
				"type": "system", "preview": "消息已撤回", "recalled": true, "available": false, "createdAt": 0,
			}
		} else {
			var targetSender *uploadChatUser
			if target.FromID.Valid {
				targetSender = s.uploadChatUser(ctx, target.FromID.String)
			}
			recalled := target.Type == "system"
			available := !recalled
			preview := uploadChatReplyPreview(target)
			if recalled {
				preview = "消息已撤回"
			}
			replyTo = map[string]any{
				"id": target.ID, "fromId": target.FromID.String, "fromName": uploadChatDisplayName(targetSender),
				"fromAvatar": uploadAvatarURL(targetSender), "type": target.Type, "preview": preview,
				"recalled": recalled, "available": available, "createdAt": target.CreatedAt,
			}
		}
	}
	fromID := ""
	if !isSystem && row.FromID.Valid {
		fromID = row.FromID.String
	}
	return map[string]any{
		"id":             row.ID,
		"conversationId": row.ConversationID,
		"fromId":         fromID,
		"fromName":       fromName,
		"fromAvatar":     uploadAvatarURL(sender),
		"type":           row.Type,
		"content":        content,
		"fileUrl":        fileURL,
		"thumbUrl":       thumbURL,
		"size":           size,
		"name":           row.Meta,
		"duration":       row.Duration,
		"replyTo":        replyTo,
		"createdAt":      row.CreatedAt,
		"mine":           !isSystem && row.FromID.Valid && row.FromID.String == viewerID,
	}
}

func (s *serverState) uploadChatReplay(ctx context.Context, userID, uploadID string) any {
	if !id.IsUlid(uploadID) || s.db == nil || s.db.SQL == nil {
		return nil
	}
	row, err := s.uploadChatFindMessage(ctx, uploadID)
	if err != nil || row == nil {
		return nil
	}
	if row.Type == "text" || row.Type == "system" {
		return nil
	}
	if !row.FromID.Valid || row.FromID.String != userID {
		return nil
	}
	var joinedRowid int64
	err = s.db.SQL.QueryRowContext(ctx,
		"SELECT joined_rowid FROM chat_member WHERE conversation_id = ? AND user_id = ? AND left_at IS NULL",
		row.ConversationID, userID).Scan(&joinedRowid)
	if err != nil {
		return nil
	}
	if joinedRowid > 0 && row.Rowid <= joinedRowid {
		return nil
	}
	message := s.uploadChatPublicMessage(ctx, row, userID)
	blobSize, blobMime := s.uploadChatBlobInfo(ctx, row.Content)
	return map[string]any{
		"key":     row.Content,
		"url":     "/api/chat/file/" + row.Content,
		"name":    row.Meta,
		"size":    blobSize,
		"mime":    blobMime,
		"type":    row.Type,
		"message": message,
	}
}

func (s *serverState) uploadChatSend(ctx context.Context, userID, uploadID string, meta *uploadMeta, attachment map[string]any) (map[string]any, error) {
	conversationID := meta.ConversationID
	conv, err := s.uploadRequireConversationMember(ctx, userID, conversationID)
	if err != nil {
		return nil, err
	}
	if err := s.uploadAssertCanChatDirect(ctx, userID, conversationID, conv); err != nil {
		return nil, err
	}

	if existing, err := s.uploadChatFindMessage(ctx, uploadID); err != nil {
		return nil, err
	} else if existing != nil {
		if existing.FromID.Valid && existing.FromID.String == userID &&
			existing.ConversationID == conversationID &&
			(conv.JoinedRowid <= 0 || existing.Rowid > conv.JoinedRowid) {
			return s.uploadChatPublicMessage(ctx, existing, userID), nil
		}
		return nil, apperr.Conflict("消息 ID 冲突")
	}

	var replyToID sql.NullString
	if meta.ReplyToID != "" {
		target, err := s.uploadChatFindMessage(ctx, meta.ReplyToID)
		if err != nil {
			return nil, err
		}
		if target == nil || target.ConversationID != conversationID {
			return nil, apperr.BadRequest("回复的消息不存在")
		}
		if target.Type == "system" {
			return nil, apperr.BadRequest("该消息不支持回复")
		}
		if conv.JoinedRowid > 0 && target.Rowid <= conv.JoinedRowid {
			return nil, apperr.BadRequest("回复的消息不存在")
		}
		var clearedAt sql.NullInt64
		var clearedID sql.NullString
		if err := s.db.SQL.QueryRowContext(ctx,
			"SELECT cleared_at, cleared_id FROM chat_thread WHERE user_id = ? AND conversation_id = ?",
			userID, conversationID).Scan(&clearedAt, &clearedID); err == nil && clearedAt.Valid {
			if target.CreatedAt < clearedAt.Int64 ||
				(target.CreatedAt == clearedAt.Int64 && clearedID.Valid && target.ID <= clearedID.String) {
				return nil, apperr.BadRequest("回复的消息不存在")
			}
		}
		replyToID = sql.NullString{String: meta.ReplyToID, Valid: true}
	}

	key, _ := attachment["key"].(string)
	name, _ := attachment["name"].(string)
	if !library.IsBlobHash(key) {
		return nil, apperr.BadRequest("附件无效")
	}
	kind := meta.Kind
	if kind == "" {
		kind = "file"
	}
	metaName := uploadSanitizeName(name, "文件")
	if kind == "image" {
		metaName = uploadSanitizeName(name, "图片")
	}
	duration := float64(meta.Duration)
	if duration < 0 || duration > 3600 {
		duration = 0
	}
	now := timeutil.NowMs()

	memberRows, err := s.db.SQL.QueryContext(ctx,
		"SELECT user_id FROM chat_member WHERE conversation_id = ? AND left_at IS NULL", conversationID)
	if err != nil {
		return nil, err
	}
	var memberIDs []string
	for memberRows.Next() {
		var memberID string
		if err := memberRows.Scan(&memberID); err != nil {
			_ = memberRows.Close()
			return nil, err
		}
		memberIDs = append(memberIDs, memberID)
	}
	if err := memberRows.Err(); err != nil {
		_ = memberRows.Close()
		return nil, err
	}
	_ = memberRows.Close()

	tx, err := s.db.SQL.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	rollback := func(cause error) (map[string]any, error) {
		_ = tx.Rollback()
		return nil, cause
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO chat_message (id, conversation_id, from_id, type, content, meta, duration, reply_to_id, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		uploadID, conversationID, userID, kind, key, metaName, duration,
		nullableUploadString(replyToID), now); err != nil {
		return rollback(err)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM chat_draft WHERE user_id = ? AND conversation_id = ?", userID, conversationID); err != nil {
		return rollback(err)
	}
	if _, err := tx.ExecContext(ctx, "UPDATE chat_conversation SET updated_at = ? WHERE id = ?", now, conversationID); err != nil {
		return rollback(err)
	}
	isDirect := conv.Type == "direct"
	for _, memberID := range memberIDs {
		var peerID any = nil
		if isDirect {
			peer := memberID
			for _, other := range memberIDs {
				if other != memberID {
					peer = other
					break
				}
			}
			peerID = peer
		}
		delta := 0
		if memberID != userID {
			delta = 1
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO chat_thread
			   (user_id, conversation_id, peer_id, last_message_id, last_message_at, unread, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT (user_id, conversation_id) DO UPDATE SET
			   last_message_id = excluded.last_message_id,
			   last_message_at = excluded.last_message_at,
			   last_message_kind = '',
			   last_message_preview = '',
			   last_message_from = '',
			   unread = chat_thread.unread + excluded.unread,
			   updated_at = excluded.updated_at`,
			memberID, conversationID, peerID, uploadID, now, delta, now); err != nil {
			return rollback(err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	row := &uploadChatMessageRow{
		ID:             uploadID,
		ConversationID: conversationID,
		FromID:         sql.NullString{String: userID, Valid: true},
		Type:           kind,
		Content:        key,
		Meta:           metaName,
		Duration:       duration,
		ReplyToID:      replyToID,
		CreatedAt:      now,
	}
	return s.uploadChatPublicMessage(ctx, row, userID), nil
}

func nullableUploadString(value sql.NullString) any {
	if !value.Valid {
		return nil
	}
	return value.String
}

/* ----------------------------- 音乐 MV ----------------------------- */

type uploadMusicVideoMeta struct {
	Name string
	Mime string
}

var uploadMusicVideoExt = map[string]bool{"mp4": true, "m4v": true, "webm": true}
var uploadMusicVideoMime = map[string]bool{
	"video/mp4": true, "video/x-m4v": true, "video/webm": true,
}

func (s *serverState) uploadAssertMusicVideoSize(size int64) error {
	if size <= 0 {
		return apperr.BadRequest("MV 文件大小不正确")
	}
	limit := s.uploadConfig().Uploads.MusicVideo
	if size > limit {
		return apperr.BadRequest("MV 不能超过 " + uploadFormatMb(limit))
	}
	return nil
}

func uploadNormalizeMusicVideoMeta(filename, rawMime string) (*uploadMusicVideoMeta, error) {
	name := truncateString(noteTrimSpace(filename), 255)
	ext := ""
	if idx := strings.LastIndex(name, "."); idx >= 0 {
		ext = strings.ToLower(name[idx+1:])
	} else {
		ext = strings.ToLower(name)
	}
	if !uploadMusicVideoExt[ext] {
		return nil, apperr.BadRequest("MV 只支持 MP4 / WebM 格式")
	}
	declared := rawMime
	if idx := strings.IndexByte(declared, ';'); idx >= 0 {
		declared = declared[:idx]
	}
	declared = strings.ToLower(noteTrimSpace(declared))
	if declared != "" && !uploadMusicVideoMime[declared] {
		return nil, apperr.BadRequest("MV 只支持 MP4 / WebM 格式")
	}
	expected := "video/mp4"
	if ext == "webm" {
		expected = "video/webm"
	}
	if declared != "" && (declared == "video/webm") != (expected == "video/webm") {
		return nil, apperr.BadRequest("MV 扩展名与文件类型不一致")
	}
	return &uploadMusicVideoMeta{Name: name, Mime: expected}, nil
}

func (s *serverState) uploadMusicTrackOwner(ctx context.Context, trackID string) (string, error) {
	if s.db == nil || s.db.SQL == nil {
		return "", apperr.NotFound("音乐不存在")
	}
	var ownerID string
	err := s.db.SQL.QueryRowContext(ctx,
		"SELECT user_id FROM music_track WHERE id = ? AND deleted_at IS NULL", trackID).Scan(&ownerID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", apperr.NotFound("音乐不存在")
	}
	if err != nil {
		return "", err
	}
	return ownerID, nil
}

func (s *serverState) uploadMusicVideoSpec(ctx context.Context, userID, trackID, filename, mime string, size int64) (*uploadMusicVideoMeta, error) {
	ownerID, err := s.uploadMusicTrackOwner(ctx, trackID)
	if err != nil {
		return nil, err
	}
	if ownerID != userID {
		return nil, apperr.Forbidden("只能给自己的歌曲上传 MV")
	}
	if err := s.uploadAssertMusicVideoSize(size); err != nil {
		return nil, err
	}
	return uploadNormalizeMusicVideoMeta(filename, mime)
}

func uploadDetectMusicVideoMime(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	buf := make([]byte, 128)
	n, readErr := f.Read(buf)
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return "", readErr
	}
	buf = buf[:n]
	if len(buf) >= 12 && string(buf[4:8]) == "ftyp" {
		brand := strings.ToLower(strings.TrimSpace(string(buf[8:12])))
		if brand == "qt" {
			return "", apperr.BadRequest("不支持 QuickTime(.mov) 容器，请转换为 MP4")
		}
		return "video/mp4", nil
	}
	if len(buf) >= 4 && buf[0] == 0x1a && buf[1] == 0x45 && buf[2] == 0xdf && buf[3] == 0xa3 {
		head := strings.ToLower(string(buf))
		if !strings.Contains(head, "webm") {
			return "", apperr.BadRequest("暂不支持 MKV，请使用 WebM 容器")
		}
		return "video/webm", nil
	}
	return "", apperr.BadRequest("无法识别的 MV 格式，请使用 MP4 / WebM")
}

type uploadMusicTrackRow struct {
	ID         string
	UserID     string
	Title      string
	Artist     string
	Album      string
	Duration   float64
	Path       string
	Cover      string
	VideoPath  string
	VideoSize  int64
	Lyrics     string
	Visibility string
	Size       int64
	CreatedAt  int64
	UpdatedAt  int64
}

func (s *serverState) uploadMusicFindTrack(ctx context.Context, trackID string) (*uploadMusicTrackRow, error) {
	var row uploadMusicTrackRow
	err := s.db.SQL.QueryRowContext(ctx,
		`SELECT id, user_id, title, artist, album, duration, path, cover, video_path, video_size,
		        lyrics, visibility, size, created_at, updated_at
		 FROM music_track WHERE id = ? AND deleted_at IS NULL`, trackID).
		Scan(&row.ID, &row.UserID, &row.Title, &row.Artist, &row.Album, &row.Duration,
			&row.Path, &row.Cover, &row.VideoPath, &row.VideoSize, &row.Lyrics,
			&row.Visibility, &row.Size, &row.CreatedAt, &row.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperr.NotFound("音乐不存在")
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (s *serverState) uploadMusicPublicTrack(ctx context.Context, row *uploadMusicTrackRow, viewerID string) map[string]any {
	owner := s.uploadChatUser(ctx, row.UserID)
	ownerName := ""
	ownerUsername := ""
	if owner != nil {
		ownerUsername = owner.Username
		ownerName = owner.DisplayName
		if ownerName == "" {
			ownerName = owner.Username
		}
	}
	favorite := false
	var favCount int
	if err := s.db.SQL.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM music_favorite WHERE user_id = ? AND track_id = ?", viewerID, row.ID).
		Scan(&favCount); err == nil && favCount > 0 {
		favorite = true
	}
	videoURL := ""
	if row.VideoPath != "" {
		version := row.VideoPath
		if len(version) > 12 {
			version = version[:12]
		}
		videoURL = fmt.Sprintf("/api/music/video/%s?v=%s", row.ID, version)
	}
	coverURL := ""
	if row.Cover != "" {
		coverURL = fmt.Sprintf("/api/music/cover/%s?v=%d", row.ID, row.UpdatedAt)
	}
	return map[string]any{
		"id":            row.ID,
		"title":         row.Title,
		"artist":        row.Artist,
		"album":         row.Album,
		"duration":      row.Duration,
		"favorite":      favorite,
		"visibility":    row.Visibility,
		"ownerId":       row.UserID,
		"ownerName":     ownerName,
		"ownerUsername": ownerUsername,
		"size":          row.Size,
		"createdAt":     row.CreatedAt,
		"hasLyrics":     len(row.Lyrics) > 0,
		"hasVideo":      row.VideoPath != "",
		"videoSize":     row.VideoSize,
		"streamUrl":     "/api/music/stream/" + row.ID,
		"videoUrl":      videoURL,
		"coverUrl":      coverURL,
		"lyrics":        row.Lyrics,
	}
}

func (s *serverState) uploadAttachMusicVideo(ctx context.Context, userID string, meta *uploadMeta, partPath string) (map[string]any, error) {
	row, err := s.uploadMusicFindTrack(ctx, meta.TrackID)
	if err != nil {
		return nil, err
	}
	if row.UserID != userID {
		return nil, apperr.Forbidden("只能给自己的歌曲上传 MV")
	}
	if err := s.uploadAssertMusicVideoSize(meta.Size); err != nil {
		return nil, err
	}
	info, err := os.Stat(partPath)
	if err != nil {
		return nil, err
	}
	if err := s.uploadAssertMusicVideoSize(info.Size()); err != nil {
		return nil, err
	}
	spec, err := uploadNormalizeMusicVideoMeta(meta.Name, meta.Mime)
	if err != nil {
		return nil, err
	}
	detected, err := uploadDetectMusicVideoMime(partPath)
	if err != nil {
		return nil, err
	}
	if detected != spec.Mime {
		return nil, apperr.BadRequest("MV 扩展名与文件内容不一致")
	}
	lib := s.uploadLib()
	stored, err := lib.StoreTemp(ctx, partPath, detected)
	if err != nil {
		return nil, err
	}
	now := timeutil.NowMs()
	previousPath, previousSize := row.VideoPath, row.VideoSize
	if _, err := s.db.SQL.ExecContext(ctx,
		"UPDATE music_track SET video_path = ?, video_size = ?, updated_at = ? WHERE id = ?",
		stored.Hash, stored.Size, now, row.ID); err != nil {
		return nil, err
	}
	if err := lib.SetRef(ctx, "music_video", row.ID, userID, stored.Hash); err != nil {
		_, _ = s.db.SQL.ExecContext(context.Background(),
			"UPDATE music_track SET video_path = ?, video_size = ?, updated_at = ? WHERE id = ?",
			previousPath, previousSize, row.UpdatedAt, row.ID)
		return nil, err
	}
	updated, err := s.uploadMusicFindTrack(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	return s.uploadMusicPublicTrack(ctx, updated, userID), nil
}
