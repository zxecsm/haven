package httpapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/imageutil"
)

type libraryInstantResponse struct {
	Matched bool `json:"matched"`
	Result  any  `json:"result,omitempty"`
}

func (s *serverState) handleLibraryInstantUpload(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	challengeID, _, err := zString(obj, "challengeId", true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if !libraryChallengeIDRegexp.MatchString(challengeID) {
		abortWithError(c, fieldError("challengeId", "校验 ID 格式不正确"))
		return
	}
	fullHash, _, err := zString(obj, "fullHash", true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if !libraryHashPattern.MatchString(fullHash) {
		abortWithError(c, fieldError("fullHash", "文件校验信息不正确"))
		return
	}
	purpose, err := libInstantParseEnum(obj, "purpose", true, []string{
		"file", "chat", "music", "music-video", "wallpaper", "image", "avatar", "bookmark-icon",
	}, "")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	ctx := c.Request.Context()
	blob, pinID, err := s.lib.ConsumeChallengePinned(ctx, user.ID, challengeID, fullHash)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if blob == nil {
		c.JSON(http.StatusOK, libraryInstantResponse{Matched: false})
		return
	}
	// 秒传消费后到业务落库/后台复制完成前，持有临时保护引用，避免并发文件库清理移走 blob。
	defer func() {
		_ = s.lib.RemoveRef(context.Background(), library.InstantPinOwner, pinID)
	}()

	var result any
	switch purpose {
	case "file":
		result, err = s.libraryInstantFileTarget(ctx, user.ID, blob, obj)
	case "chat":
		result, err = s.libraryInstantChatTarget(ctx, user.ID, blob, obj)
	case "music":
		result, err = s.libraryInstantMusicTarget(ctx, user.ID, blob, obj)
	case "music-video":
		result, err = s.libraryInstantMusicVideoTarget(ctx, user.ID, blob, obj)
	case "wallpaper":
		result, err = s.libraryInstantWallpaperTarget(ctx, user.ID, blob, obj)
	case "image":
		result, err = s.libraryInstantImageTarget(ctx, user.ID, blob, obj)
	case "avatar":
		result, err = s.libraryInstantAvatarTarget(ctx, user.ID, blob, obj)
	case "bookmark-icon":
		result, err = s.libraryInstantBookmarkIconTarget(ctx, user.ID, blob, obj)
	default:
		err = apperr.BadRequest("不支持的上传目标")
	}
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, libraryInstantResponse{Matched: true, Result: result})
}

func libInstantParseMetaObject(obj map[string]any) (map[string]any, error) {
	raw, present := obj["meta"]
	if !present || raw == nil {
		return map[string]any{}, nil
	}
	meta, ok := raw.(map[string]any)
	if !ok {
		return nil, invalidTypeError("meta", "object", raw, true)
	}
	return meta, nil
}

func libInstantParseEnum(obj map[string]any, field string, required bool, allowed []string, fallback string) (string, error) {
	value, present, err := zString(obj, field, required)
	if err != nil {
		return "", err
	}
	if !present {
		if fallback != "" {
			return fallback, nil
		}
		return "", nil
	}
	for _, candidate := range allowed {
		if value == candidate {
			return value, nil
		}
	}
	quoted := make([]string, len(allowed))
	for i, candidate := range allowed {
		quoted[i] = `"` + candidate + `"`
	}
	return "", fieldError(field, "无效选项：期望以下之一 "+strings.Join(quoted, "|"))
}

func libInstantRequiredTrimmed(meta map[string]any, field string, maxLen int) (string, error) {
	value, _, err := zString(meta, field, true)
	if err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(value)
	if err := checkStringRange(trimmed, field, 1, maxLen, "", ""); err != nil {
		return "", err
	}
	return trimmed, nil
}

func libInstantOptionalString(meta map[string]any, field string, maxLen int, trim bool) (*string, error) {
	value, present, err := zString(meta, field, false)
	if err != nil {
		return nil, err
	}
	if !present {
		return nil, nil
	}
	if trim {
		value = strings.TrimSpace(value)
	}
	if err := checkStringRange(value, field, 0, maxLen, "", ""); err != nil {
		return nil, err
	}
	return &value, nil
}

func libInstantOptionalInt(meta map[string]any, field string, min int64, max int64, hasMax bool) (int64, error) {
	value, _, err := libParseZodInt(meta, field, false, min, false, max, hasMax)
	return value, err
}

/* ---------------------------------- 文件管理器 ---------------------------------- */

const libInstantCopyAsyncBytes int64 = 64 * 1024 * 1024

type libInstantPendingCopy struct {
	Pending bool   `json:"pending"`
	Path    string `json:"path"`
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	TaskID  string `json:"taskId,omitempty"`
}

func (s *serverState) libraryInstantFileTarget(ctx context.Context, userID string, blob *library.BlobInfo, obj map[string]any) (any, error) {
	meta, err := libInstantParseMetaObject(obj)
	if err != nil {
		return nil, err
	}
	destRel := "/"
	if raw, present := meta["path"]; present {
		value, ok := raw.(string)
		if !ok {
			return nil, invalidTypeError("path", "string", raw, true)
		}
		destRel = value
	}
	if err := checkStringRange(destRel, "path", 0, 1024, "", ""); err != nil {
		return nil, err
	}
	name, err := libInstantRequiredTrimmed(meta, "name", 255)
	if err != nil {
		return nil, err
	}
	conflict := "rename"
	if raw, present := meta["conflict"]; present {
		value, ok := raw.(string)
		if !ok {
			return nil, invalidTypeError("conflict", "string", raw, true)
		}
		switch value {
		case "error", "overwrite", "rename", "skip":
			conflict = value
		default:
			return nil, fieldError("conflict", `无效选项：期望以下之一 "error"|"overwrite"|"rename"|"skip"`)
		}
	}

	if err := fileAssertValidName(name); err != nil {
		return nil, err
	}
	dest, err := s.fileResolveExistingDir(ctx, userID, destRel)
	if err != nil {
		return nil, err
	}
	if err := fileAssertCanCreateAtWith(dest.Rel, name, dest.AllowConfigDir); err != nil {
		return nil, err
	}
	targetRel, err := fileJoinRelWith(dest.Rel, name, dest.AllowConfigDir)
	if err != nil {
		return nil, err
	}
	target, err := s.fileResolveNewTarget(ctx, userID, targetRel)
	if err != nil {
		return nil, err
	}
	existing, _ := os.Lstat(target.Abs)
	overwrite := false
	if existing != nil {
		switch conflict {
		case "error":
			return nil, apperr.Conflict("同名文件已存在：" + name)
		case "skip":
			resolved, descErr := s.fileDescribeEntry(ctx, userID, targetRel)
			if descErr != nil {
				return nil, descErr
			}
			entry := s.fileToEntry(resolved, name, true)
			if entry == nil {
				return nil, apperr.Conflict("同名文件已存在：" + name)
			}
			entry.WasSkipped = true
			return entry, nil
		case "rename":
			name = fileUniqueNameIn(dest.Abs, name)
			targetRel, err = fileJoinRelWith(dest.Rel, name, dest.AllowConfigDir)
			if err != nil {
				return nil, err
			}
			target, err = s.fileResolveNewTarget(ctx, userID, targetRel)
			if err != nil {
				return nil, err
			}
		case "overwrite":
			if existing.IsDir() {
				return nil, apperr.Conflict("同名文件夹已存在，无法覆盖")
			}
			overwrite = true
		}
	}

	source := s.paths.BlobPath(blob.Hash)
	info, err := os.Stat(source)
	if err != nil {
		return nil, err
	}
	size := info.Size()
	cfg := s.config.Get()
	if size > cfg.Uploads.FileManager {
		return nil, apperr.BadRequest("单个文件不能超过 " + uploadFormatBytes(cfg.Uploads.FileManager))
	}
	if size >= libInstantCopyAsyncBytes {
		pending := &libInstantPendingCopy{Pending: true, Path: dest.Rel, Name: name, Size: size}
		bgPinID := "copy:" + id.New()
		if err := s.lib.SetRef(ctx, library.InstantPinOwner, bgPinID, userID, blob.Hash); err != nil {
			return nil, err
		}
		task := s.libraryInstantStartFileCopyTask(userID, source, target.Abs, targetRel, dest.Rel, name, overwrite, size, bgPinID)
		if task != nil {
			pending.TaskID = task.ID
		} else {
			go s.libraryInstantFileBackgroundCopy(userID, source, target.Abs, targetRel, dest.Rel, name, overwrite, size, bgPinID)
		}
		return pending, nil
	}
	if err := s.libraryInstantCopyBlob(ctx, userID, source, target.Abs, overwrite, nil); err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, apperr.Conflict("同名文件已存在：" + name)
		}
		return nil, err
	}
	s.libraryInstantAfterFileWrite(ctx, userID, targetRel, overwrite)
	return s.libraryInstantDescribeFile(ctx, userID, targetRel, name)
}

func (s *serverState) libraryInstantAfterFileWrite(ctx context.Context, userID, targetRel string, overwritten bool) {
	if overwritten {
		s.fileRevokeShares(ctx, userID, targetRel)
		s.fileRemoveMetadataForPath(ctx, userID, targetRel)
	}
	s.fileMarkChanged(userID, targetRel)
}

func (s *serverState) libraryInstantPushCopyFailed(userID, destRel, name string, err error) {
	message := ""
	if err != nil {
		message = err.Error()
	}
	if message == "" {
		message = "请稍后重试"
	}
	s.pushToUser(userID, "files", map[string]any{
		"type": "file-copy-failed", "path": destRel, "name": name, "message": message,
	})
}

func (s *serverState) libraryInstantFileCopyRun(ctx context.Context, userID, source, targetAbs, targetRel, destRel, name string, overwrite bool, size int64, tc *taskRunContext) (any, error) {
	if info, statErr := os.Stat(targetAbs); statErr == nil {
		if info.IsDir() {
			return nil, apperr.Conflict("同名文件夹已存在，无法覆盖")
		}
		if !overwrite {
			return nil, apperr.Conflict("同名文件已存在：" + name)
		}
	}
	if tc != nil {
		total := int64(1)
		bytesTotal := size
		detail := "正在保存 " + name
		tc.Set(taskProgressUpdate{FilesTotal: &total, BytesTotal: &bytesTotal, Detail: &detail})
	}
	if err := s.libraryInstantCopyBlob(ctx, userID, source, targetAbs, overwrite, tc); err != nil {
		return nil, err
	}
	s.libraryInstantAfterFileWrite(context.Background(), userID, targetRel, overwrite)
	entry, err := s.libraryInstantDescribeFile(context.Background(), userID, targetRel, name)
	if err != nil {
		return nil, err
	}
	var copiedSize int64
	if fe, ok := entry.(*fileEntry); ok && fe != nil {
		copiedSize = fe.Size
	}
	s.pushToUser(userID, "files", map[string]any{
		"type": "file-ready", "path": destRel, "name": name, "size": copiedSize, "entry": entry,
	})
	return entry, nil
}

func (s *serverState) libraryInstantStartFileCopyTask(userID, source, targetAbs, targetRel, destRel, name string, overwrite bool, size int64, pinID string) *taskView {
	return s.taskStart(userID, taskStartOptions{
		App: "files", Type: "upload", Title: "上传：" + name,
	}, func(tc *taskRunContext) (any, error) {
		defer func() {
			_ = s.lib.RemoveRef(context.Background(), library.InstantPinOwner, pinID)
		}()
		entry, err := s.libraryInstantFileCopyRun(tc, userID, source, targetAbs, targetRel, destRel, name, overwrite, size, tc)
		if err != nil {
			s.libraryInstantPushCopyFailed(userID, destRel, name, err)
			return nil, err
		}
		if tc != nil {
			filesDone := int64(1)
			total := int64(1)
			detail := "上传完成"
			tc.Set(taskProgressUpdate{FilesDone: &filesDone, FilesTotal: &total, Detail: &detail})
		}
		return entry, nil
	})
}

func (s *serverState) libraryInstantFileBackgroundCopy(userID, source, targetAbs, targetRel, destRel, name string, overwrite bool, size int64, pinID string) {
	defer func() {
		_ = s.lib.RemoveRef(context.Background(), library.InstantPinOwner, pinID)
	}()
	_, err := s.libraryInstantFileCopyRun(context.Background(), userID, source, targetAbs, targetRel, destRel, name, overwrite, size, nil)
	if err != nil {
		s.libraryInstantPushCopyFailed(userID, destRel, name, err)
	}
}

func (s *serverState) libraryInstantDescribeFile(ctx context.Context, userID, targetRel, name string) (any, error) {
	resolved, err := s.fileDescribeEntry(ctx, userID, targetRel)
	if err != nil {
		return nil, err
	}
	entry := s.fileToEntry(resolved, name, true)
	if entry == nil {
		return nil, errors.New("保存文件失败")
	}
	return entry, nil
}

func (s *serverState) libraryInstantCopyBlob(ctx context.Context, userID, sourceAbs, targetAbs string, overwrite bool, tc *taskRunContext) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if tc != nil {
		if err := tc.ThrowIfAborted(); err != nil {
			return err
		}
	}
	// 目标同目录临时文件，支持跨挂载点并保证原子落位；权限沿用目标或 0644。
	mode := os.FileMode(0o644)
	if overwrite {
		if info, err := os.Stat(targetAbs); err == nil {
			mode = info.Mode().Perm()
		}
	}
	temp, err := s.fileNewTempPath(userID, "copy")
	if err != nil {
		return err
	}
	in, err := os.Open(sourceAbs)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(temp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		_ = os.Remove(temp)
		return err
	}
	buf := make([]byte, 512*1024)
	var copyErr error
	for {
		if ctx != nil && ctx.Err() != nil {
			copyErr = ctx.Err()
			break
		}
		if tc != nil {
			if err := tc.ThrowIfAborted(); err != nil {
				copyErr = err
				break
			}
		}
		n, readErr := in.Read(buf)
		if n > 0 {
			if _, writeErr := out.Write(buf[:n]); writeErr != nil {
				copyErr = writeErr
				break
			}
			if tc != nil {
				tc.Add(taskProgressAdd{Bytes: int64(n)})
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			copyErr = readErr
			break
		}
	}
	if copyErr != nil {
		_ = out.Close()
		_ = os.Remove(temp)
		return copyErr
	}
	if closeErr := out.Close(); closeErr != nil {
		_ = os.Remove(temp)
		return closeErr
	}
	defer os.Remove(temp)
	if overwrite {
		return s.fileWithOverwrite(userID, targetAbs, func() error {
			if err := os.Rename(temp, targetAbs); err == nil {
				return nil
			}
			if err := uploadCopyFileStream(temp, targetAbs, false, nil); err != nil {
				return err
			}
			_ = os.Chmod(targetAbs, mode)
			return nil
		})
	}
	if err := fileMoveFileExclusive(temp, targetAbs, nil); err != nil {
		if fileIsExistsErr(err) {
			return os.ErrExist
		}
		return err
	}
	return nil
}

// libraryInstantReadBlobLimited 在读取整个 blob 之前先按业务上限校验大小，避免大文件打爆内存。
func (s *serverState) libraryInstantReadBlobLimited(blob *library.BlobInfo, limit int64, sizeMessage string) ([]byte, error) {
	if blob.Size <= 0 {
		return nil, apperr.BadRequest("文件为空")
	}
	if blob.Size > limit {
		return nil, apperr.BadRequest(sizeMessage)
	}
	buffer, err := os.ReadFile(s.paths.BlobPath(blob.Hash))
	if err != nil {
		return nil, err
	}
	if int64(len(buffer)) > limit {
		return nil, apperr.BadRequest(sizeMessage)
	}
	return buffer, nil
}

/* ----------------------------------- 头像 ----------------------------------- */

func (s *serverState) libraryInstantAvatarTarget(ctx context.Context, userID string, blob *library.BlobInfo, obj map[string]any) (any, error) {
	if _, err := libInstantParseMetaObject(obj); err != nil {
		return nil, err
	}
	cfg := s.config.Get()
	buffer, err := s.libraryInstantReadBlobLimited(blob, cfg.Uploads.Avatar, "头像大小超过系统限制")
	if err != nil {
		return nil, err
	}
	return s.avatarSave(ctx, userID, buffer, blob.Mime)
}

/* ---------------------------------- 书签图标 ---------------------------------- */

func (s *serverState) libraryInstantBookmarkIconTarget(ctx context.Context, userID string, blob *library.BlobInfo, obj map[string]any) (any, error) {
	if _, err := libInstantParseMetaObject(obj); err != nil {
		return nil, err
	}
	if !strings.HasPrefix(strings.ToLower(blob.Mime), "image/") {
		return nil, apperr.BadRequest("图标必须是图片")
	}
	if blob.Size > 512*1024 {
		return nil, apperr.BadRequest("图标不能超过 512KB")
	}
	buffer, err := os.ReadFile(s.paths.BlobPath(blob.Hash))
	if err != nil {
		return nil, err
	}
	sniffed := imageutil.Sniff(buffer)
	if sniffed == nil || sniffed.Mime == "image/svg+xml" {
		return nil, apperr.BadRequest("不支持的图标格式")
	}
	if err := s.bmkClaimIconPreview(ctx, userID, blob.Hash); err != nil {
		return nil, err
	}
	return gin.H{"file": blob.Hash}, nil
}

/* ----------------------------------- 图床 ----------------------------------- */

func (s *serverState) libraryInstantImageTarget(ctx context.Context, userID string, blob *library.BlobInfo, obj map[string]any) (any, error) {
	meta, err := libInstantParseMetaObject(obj)
	if err != nil {
		return nil, err
	}
	title := ""
	if value, err := libInstantOptionalString(meta, "title", 120, false); err != nil {
		return nil, err
	} else if value != nil {
		title = *value
	}
	cfg := s.config.Get()
	buffer, err := s.libraryInstantReadBlobLimited(blob, cfg.Uploads.ImageHost, "图片大小超过系统限制")
	if err != nil {
		return nil, err
	}
	result, err := s.mediaImageSave(ctx, userID, buffer, blob.Mime, title)
	if err != nil {
		return nil, err
	}
	s.notifyImageLibrary(userID)
	return result, nil
}

/* ----------------------------------- 壁纸 ----------------------------------- */

func (s *serverState) libraryInstantWallpaperTarget(ctx context.Context, userID string, blob *library.BlobInfo, obj map[string]any) (any, error) {
	meta, err := libInstantParseMetaObject(obj)
	if err != nil {
		return nil, err
	}
	wallType, err := libInstantParseEnum(meta, "type", true, []string{"desktop", "mobile"}, "")
	if err != nil {
		return nil, err
	}
	title := ""
	if value, err := libInstantOptionalString(meta, "title", 100, false); err != nil {
		return nil, err
	} else if value != nil {
		title = *value
	}
	visibility, err := libInstantParseEnum(meta, "visibility", false, []string{"public", "private"}, "private")
	if err != nil {
		return nil, err
	}
	cfg := s.config.Get()
	buffer, err := s.libraryInstantReadBlobLimited(blob, cfg.Uploads.Wallpaper, "图片大小超过系统限制")
	if err != nil {
		return nil, err
	}
	result, err := s.mediaWallpaperSave(ctx, userID, buffer, blob.Mime, title, &wallType, visibility)
	if err != nil {
		return nil, err
	}
	s.notifyWallpaperLibrary(userID)
	return result, nil
}

/* ----------------------------------- 聊天 ----------------------------------- */

type libInstantChatAttachment struct {
	Key  string `json:"key"`
	URL  string `json:"url"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	Mime string `json:"mime"`
	Type string `json:"type"`
}

var libInstantChatInvalidNameChars = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]`)
var libInstantChatWhitespace = regexp.MustCompile(`\s+`)

func libInstantSanitizeChatName(value, fallback string) string {
	name := libInstantChatInvalidNameChars.ReplaceAllString(value, "")
	name = libInstantChatWhitespace.ReplaceAllString(name, " ")
	name = strings.TrimSpace(name)
	name = truncateString(name, 120)
	if name == "" {
		return fallback
	}
	return name
}

var libInstantImageMimeExt = map[string]string{
	"image/png": "png", "image/jpeg": "jpg", "image/gif": "gif",
	"image/webp": "webp", "image/avif": "avif",
}

var libInstantVoiceMimeExt = map[string]string{
	"audio/webm": "webm", "audio/ogg": "ogg", "audio/mpeg": "mp3",
	"audio/wav": "wav", "audio/mp4": "m4a",
}

var libInstantExtMime = map[string]string{
	"png": "image/png", "jpg": "image/jpeg", "jpeg": "image/jpeg", "gif": "image/gif",
	"webp": "image/webp", "avif": "image/avif",
	"webm": "audio/webm", "ogg": "audio/ogg", "mp3": "audio/mpeg", "wav": "audio/wav", "m4a": "audio/mp4",
}

func libInstantAttachmentSpec(kind, rawMime, originalName string) (string, string, error) {
	normalized := imageutil.NormalizeImageMime(rawMime)
	ext := ""
	switch kind {
	case "image":
		ext = libInstantImageMimeExt[normalized]
		if ext == "" {
			return "", "", apperr.BadRequest("只支持 PNG/JPG/GIF/WebP/AVIF 图片")
		}
	case "voice":
		ext = libInstantVoiceMimeExt[normalized]
		if ext == "" {
			return "", "", apperr.BadRequest("不支持的语音格式")
		}
	default:
		if dot := strings.LastIndexByte(originalName, '.'); dot >= 0 && dot < len(originalName)-1 {
			rawExt := strings.ToLower(originalName[dot+1:])
			var b strings.Builder
			for _, r := range rawExt {
				if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
					b.WriteRune(r)
				}
			}
			ext = truncateString(b.String(), 10)
		}
		if ext == "" {
			ext = "bin"
		}
	}
	mime := libInstantExtMime[ext]
	if mime == "" {
		mime = "application/octet-stream"
	}
	return ext, mime, nil
}

func (s *serverState) libraryInstantChatTarget(ctx context.Context, userID string, blob *library.BlobInfo, obj map[string]any) (any, error) {
	meta, err := libInstantParseMetaObject(obj)
	if err != nil {
		return nil, err
	}
	kind, err := libInstantParseEnum(meta, "kind", true, []string{"image", "voice", "file"}, "")
	if err != nil {
		return nil, err
	}
	name, err := libInstantRequiredTrimmed(meta, "name", 255)
	if err != nil {
		return nil, err
	}
	mimeOverride, err := libInstantOptionalString(meta, "mime", 200, false)
	if err != nil {
		return nil, err
	}
	conversationID, err := libInstantOptionalString(meta, "conversationId", 64, false)
	if err != nil {
		return nil, err
	}
	replyToID, err := libInstantOptionalString(meta, "replyToId", 64, false)
	if err != nil {
		return nil, err
	}
	duration, err := libInstantOptionalInt(meta, "duration", 0, 3600, true)
	if err != nil {
		return nil, err
	}
	conversationStr := ""
	if conversationID != nil {
		conversationStr = strings.TrimSpace(*conversationID)
	}
	replyStr := ""
	if replyToID != nil {
		replyStr = strings.TrimSpace(*replyToID)
	}
	if conversationStr != "" {
		if !id.IsUlid(conversationStr) {
			return nil, apperr.BadRequest("会话不正确")
		}
		if _, err := s.uploadRequireConversationMember(ctx, userID, conversationStr); err != nil {
			return nil, err
		}
	}
	if replyStr != "" {
		if conversationStr == "" {
			return nil, apperr.BadRequest("回复消息缺少会话")
		}
		if !id.IsUlid(replyStr) {
			return nil, apperr.BadRequest("回复的消息不正确")
		}
	}
	rawMime := blob.Mime
	if mimeOverride != nil && *mimeOverride != "" {
		rawMime = *mimeOverride
	}
	if _, specMime, err := libInstantAttachmentSpec(kind, rawMime, name); err != nil {
		return nil, err
	} else {
		cfg := s.config.Get()
		var limit int64
		limitMsg := ""
		switch kind {
		case "image":
			limit = cfg.Uploads.ChatImage
			limitMsg = "图片不能超过 20MB"
		case "voice":
			limit = cfg.Uploads.ChatVoice
			limitMsg = "语音不能超过 50MB"
		default:
			limit = cfg.Uploads.ChatFile
			limitMsg = "文件不能超过 10GB"
		}
		if blob.Size > limit {
			return nil, apperr.BadRequest(limitMsg)
		}
		chatOwnerID := chatUploadOwnerID(userID, blob.Hash)
		if err := s.lib.SetRef(ctx, "chat", chatOwnerID, userID, blob.Hash); err != nil {
			return nil, err
		}
		spec := libInstantChatAttachment{
			Key: blob.Hash, URL: "/api/chat/file/" + blob.Hash,
			Name: libInstantSanitizeChatName(name, map[bool]string{true: "图片", false: "文件"}[kind == "image"]),
			Size: blob.Size, Mime: specMime, Type: kind,
		}
		if conversationStr == "" {
			return spec, nil
		}
		message, err := s.libraryInstantSendChatMessage(ctx, userID, blob, spec, kind, duration, replyToID, conversationStr)
		if err != nil {
			_ = s.lib.RemoveRef(ctx, "chat", chatOwnerID)
			return nil, err
		}
		return struct {
			libInstantChatAttachment
			Message any `json:"message"`
		}{spec, message}, nil
	}
}

func (s *serverState) libraryInstantSendChatMessage(ctx context.Context, userID string, blob *library.BlobInfo, spec libInstantChatAttachment, kind string, duration int64, replyToID *string, conversationID string) (any, error) {
	durationVal := float64(duration)
	replyID := ""
	if replyToID != nil {
		replyID = strings.TrimSpace(*replyToID)
	}
	message, err := s.chatSend(ctx, userID, chatSendInput{
		ConversationID: conversationID,
		Type:           kind,
		Key:            blob.Hash,
		HasKey:         true,
		Name:           spec.Name,
		HasName:        true,
		Duration:       &durationVal,
		ReplyToID:      replyID,
	})
	if err != nil {
		return nil, err
	}
	return chatMessagePublicToMap(message), nil
}

/* ----------------------------------- 音乐 ----------------------------------- */

func (s *serverState) libraryInstantMusicTarget(ctx context.Context, userID string, blob *library.BlobInfo, obj map[string]any) (any, error) {
	meta, err := libInstantParseMetaObject(obj)
	if err != nil {
		return nil, err
	}
	filename, err := libInstantRequiredTrimmed(meta, "filename", 255)
	if err != nil {
		return nil, err
	}
	visibility, err := libInstantParseEnum(meta, "visibility", false, []string{"public", "private"}, "private")
	if err != nil {
		return nil, err
	}
	playlistRaw, err := libInstantOptionalString(meta, "playlistId", 64, true)
	if err != nil {
		return nil, err
	}
	var playlistID *string
	if playlistRaw != nil {
		trimmed := strings.TrimSpace(*playlistRaw)
		if trimmed != "" {
			playlistID = &trimmed
		}
	}
	cfg := s.config.Get()
	if blob.Size <= 0 {
		return nil, apperr.BadRequest("文件为空")
	}
	if blob.Size > cfg.Uploads.Music {
		return nil, apperr.BadRequest("音频大小超过系统限制")
	}
	return s.musicCreateTrackFromBlob(ctx, userID, blob.Hash, blob.Size, blob.Mime, filename, "", visibility, musicCreateFromBlobOptions{
		PublishLibrary: musicBoolPtr(true),
		PlaylistID:     playlistID,
	})
}

/* --------------------------------- 音乐 MV --------------------------------- */

func (s *serverState) libraryInstantMusicVideoTarget(ctx context.Context, userID string, blob *library.BlobInfo, obj map[string]any) (any, error) {
	meta, err := libInstantParseMetaObject(obj)
	if err != nil {
		return nil, err
	}
	trackID, err := libInstantRequiredTrimmed(meta, "trackId", 64)
	if err != nil || !id.IsUlid(trackID) {
		return nil, apperr.BadRequest("歌曲 ID 不正确")
	}
	name, err := libInstantRequiredTrimmed(meta, "name", 255)
	if err != nil {
		return nil, err
	}
	mimeOverride, err := libInstantOptionalString(meta, "mime", 200, false)
	if err != nil {
		return nil, err
	}
	row, err := s.uploadMusicFindTrack(ctx, trackID)
	if err != nil {
		return nil, err
	}
	if row.UserID != userID {
		return nil, apperr.Forbidden("只能给自己的歌曲上传 MV")
	}
	if err := s.uploadAssertMusicVideoSize(blob.Size); err != nil {
		return nil, err
	}
	rawMime := blob.Mime
	if mimeOverride != nil && *mimeOverride != "" {
		rawMime = *mimeOverride
	}
	spec, err := uploadNormalizeMusicVideoMeta(name, rawMime)
	if err != nil {
		return nil, err
	}
	detected, err := uploadDetectMusicVideoMime(s.paths.BlobPath(blob.Hash))
	if err != nil {
		return nil, err
	}
	if detected != spec.Mime {
		return nil, apperr.BadRequest("MV 扩展名与文件内容不一致")
	}
	return s.uploadAttachMusicVideoBlob(ctx, userID, row, blob.Hash, blob.Size)
}
