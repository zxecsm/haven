package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/pathsafe"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

var (
	uploadUserIDPattern      = regexp.MustCompile(`^[0-9A-Za-z_-]{16,64}$`)
	uploadInvalidNamePattern = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]`)
	uploadReservedName       = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[1-9]|lpt[1-9])(\..*)?$`)
)

// uploadSameDeviceFn 可在测试中替换以覆盖跨设备完成后台任务分支。
var uploadSameDeviceFn = func(a, b string) bool { return uploadSameDevice(a, b) }

type uploadMeta struct {
	ID             string `json:"id"`
	UserID         string `json:"userId"`
	Purpose        string `json:"purpose"`
	Name           string `json:"name"`
	Mime           string `json:"mime"`
	Size           int64  `json:"size"`
	Kind           string `json:"kind,omitempty"`
	Path           string `json:"path,omitempty"`
	Conflict       string `json:"conflict,omitempty"`
	ConversationID string `json:"conversationId,omitempty"`
	ReplyToID      string `json:"replyToId,omitempty"`
	TrackID        string `json:"trackId,omitempty"`
	Duration       int64  `json:"duration,omitempty"`
	TaskID         string `json:"taskId,omitempty"`
	CreatedAt      int64  `json:"createdAt"`
}

type uploadOffsetError struct {
	err    *apperr.Error
	Offset int64
}

func uploadNewOffsetError(offset int64) error {
	return &uploadOffsetError{
		err:    apperr.New("UPLOAD_OFFSET", "上传偏移不一致", http.StatusConflict, fmt.Sprintf("服务器已收到 %d 字节", offset)),
		Offset: offset,
	}
}

func (e *uploadOffsetError) Error() string { return e.err.Error() }
func (e *uploadOffsetError) Unwrap() error { return e.err }

func uploadAsOffsetError(err error) (*uploadOffsetError, bool) {
	var target *uploadOffsetError
	if errors.As(err, &target) {
		return target, true
	}
	return nil, false
}

func (s *serverState) uploadUserDir(userID string) (string, error) {
	if !uploadUserIDPattern.MatchString(userID) {
		return "", apperr.Forbidden("用户标识不合法")
	}
	return filepath.Join(s.paths.UploadsDir, userID), nil
}

func (s *serverState) uploadPartPath(userID, uploadID string) (string, error) {
	dir, err := s.uploadUserDir(userID)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, uploadID+".part"), nil
}

func (s *serverState) uploadMetaPath(userID, uploadID string) (string, error) {
	dir, err := s.uploadUserDir(userID)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, uploadID+".json"), nil
}

func uploadSizeOf(path string) int64 {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return 0
	}
	return info.Size()
}

func (s *serverState) uploadReadMeta(userID, uploadID string) (*uploadMeta, error) {
	if !id.IsUlid(uploadID) {
		return nil, apperr.BadRequest("上传会话 ID 不正确")
	}
	metaPath, err := s.uploadMetaPath(userID, uploadID)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		return nil, apperr.NotFound("上传会话不存在或已过期")
	}
	var meta uploadMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return nil, apperr.NotFound("上传会话已损坏")
	}
	if meta.ID != uploadID || meta.UserID != userID {
		return nil, apperr.NotFound("上传会话不存在")
	}
	return &meta, nil
}

func uploadSwapFile(tempAbs, targetAbs string) error {
	backupDir := filepath.Join(filepath.Dir(targetAbs), ".haven-ow-"+id.New())
	backupItem := filepath.Join(backupDir, "item")
	backupMeta := filepath.Join(backupDir, "meta")
	hadTarget := false
	if _, err := os.Lstat(targetAbs); err == nil {
		if err := os.Mkdir(backupDir, 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(backupMeta, []byte(filepath.Base(targetAbs)), 0o600); err != nil {
			_ = os.RemoveAll(backupDir)
			return err
		}
		if err := os.Rename(targetAbs, backupItem); err != nil {
			_ = os.RemoveAll(backupDir)
			return err
		}
		hadTarget = true
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(tempAbs, targetAbs); err != nil {
		if hadTarget {
			_ = os.RemoveAll(targetAbs)
			restoreErr := os.Rename(backupItem, targetAbs)
			if restoreErr == nil {
				_ = os.RemoveAll(backupDir)
				return err
			}
			return errors.Join(
				fmt.Errorf("覆盖失败且回滚不完整，原目标已保留在隐藏备份目录 %s: %w", filepath.Base(backupDir), err),
				restoreErr,
			)
		}
		return err
	}
	if hadTarget {
		_ = os.RemoveAll(backupDir)
	}
	return nil
}

func (s *serverState) uploadWriteMeta(userID, uploadID string, meta *uploadMeta) error {
	metaPath, err := s.uploadMetaPath(userID, uploadID)
	if err != nil {
		return err
	}
	data, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	temp := metaPath + ".tmp-" + id.New()
	if err := os.WriteFile(temp, data, 0o600); err != nil {
		_ = os.Remove(temp)
		return err
	}
	if err := uploadSwapFile(temp, metaPath); err != nil {
		_ = os.Remove(temp)
		return err
	}
	return nil
}

func (s *serverState) uploadTouchMeta(userID, uploadID string) {
	if metaPath, err := s.uploadMetaPath(userID, uploadID); err == nil {
		now := time.Now()
		_ = os.Chtimes(metaPath, now, now)
	}
}

func uploadFormatBytes(value int64) string {
	const gb int64 = 1024 * 1024 * 1024
	if value >= gb {
		if value%gb == 0 {
			return strconv.FormatInt(value/gb, 10) + "GB"
		}
		return strconv.FormatFloat(float64(value)/float64(gb), 'f', 1, 64) + "GB"
	}
	return strconv.FormatInt(int64(math.Round(float64(value)/float64(1024*1024))), 10) + "MB"
}

func uploadFormatMb(value int64) string {
	const gb int64 = 1024 * 1024 * 1024
	if value >= gb {
		f := float64(value) / float64(gb)
		if f == math.Trunc(f) {
			return strconv.FormatInt(int64(f), 10) + "GB"
		}
		return strconv.FormatFloat(f, 'f', 1, 64) + "GB"
	}
	f := float64(value) / float64(1024*1024)
	if f == math.Trunc(f) {
		return strconv.FormatInt(int64(f), 10) + "MB"
	}
	return strconv.FormatFloat(f, 'f', 1, 64) + "MB"
}

func uploadAssertValidName(name string) error {
	if name == "" || name == "." || name == ".." {
		return apperr.BadRequest("文件名不合法")
	}
	if jsLength(name) > 255 {
		return apperr.BadRequest("文件名过长")
	}
	if uploadInvalidNamePattern.MatchString(name) {
		return apperr.BadRequest("文件名包含非法字符")
	}
	if uploadReservedName.MatchString(name) {
		return apperr.BadRequest("文件名是系统保留名")
	}
	if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return apperr.BadRequest("文件名不能以点或空格结尾")
	}
	return nil
}

func uploadAssertCanCreateAt(parentRel, name string) error {
	if parentRel == "/" && pathsafe.IsReservedName(name) {
		return apperr.BadRequest("根目录下不能创建系统保留名称")
	}
	return nil
}

func uploadNormalizeRel(input string) (string, error) {
	normalized, err := pathsafe.NormalizeRel(input)
	if err != nil {
		msg := err.Error()
		switch {
		case msg == "路径过长", msg == "路径不能包含反斜杠", msg == "路径不合法", msg == "不能访问保留目录":
			return "", apperr.BadRequest(msg)
		case strings.Contains(msg, "非法名称"):
			return "", apperr.BadRequest("文件名包含非法字符")
		default:
			return "", apperr.BadRequest("路径不合法")
		}
	}
	return normalized, nil
}

func uploadNormalizeRelWith(input string, allowConfigDir bool) (string, error) {
	if !allowConfigDir {
		return uploadNormalizeRel(input)
	}
	return fileNormalizeRelReadWith(input, true)
}

func uploadSafeJoin(root, rel string, allowConfigDir bool) (string, error) {
	if !allowConfigDir {
		return pathsafe.SafeJoin(root, strings.TrimPrefix(rel, "/"))
	}
	target := filepath.Join(root, strings.TrimPrefix(rel, "/"))
	if !fileIsWithinRoot(root, target) {
		return "", errors.New("路径越界")
	}
	return target, nil
}

func uploadResolveWithinRoot(root, target string, allowMissing, allowConfigDir bool) (string, error) {
	rootReal, err := fileResolveRealPath(root, 0)
	if err != nil {
		return "", err
	}
	probe := target
	if _, err := os.Lstat(probe); err != nil {
		if !allowMissing {
			return "", err
		}
		parentReal, err := fileResolveRealPath(filepath.Dir(probe), 0)
		if err != nil {
			return "", err
		}
		if !fileIsWithinRoot(rootReal, parentReal) {
			return "", errors.New("路径越界")
		}
		joined := filepath.Join(parentReal, filepath.Base(probe))
		if err := fileCheckRealAccess(rootReal, joined, allowConfigDir); err != nil {
			return "", err
		}
		return joined, nil
	}
	realPath, err := fileResolveRealPath(probe, 0)
	if err != nil {
		return "", err
	}
	if !fileIsWithinRoot(rootReal, realPath) {
		return "", errors.New("路径越界")
	}
	if err := fileCheckRealAccess(rootReal, realPath, allowConfigDir); err != nil {
		return "", err
	}
	return realPath, nil
}

func uploadRelJoin(parent, name string) string {
	if parent == "/" || parent == "" {
		return "/" + name
	}
	return parent + "/" + name
}

func uploadPathError(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "保留目录"):
		return apperr.Forbidden("不能访问保留目录")
	case strings.Contains(msg, "穿越"), strings.Contains(msg, "不合法"):
		return apperr.BadRequest("路径不合法")
	default:
		return apperr.Forbidden("路径超出可访问目录")
	}
}

func (s *serverState) uploadResolveUserRoot(ctx context.Context, userID string) (string, error) {
	if !uploadUserIDPattern.MatchString(userID) {
		return "", apperr.Forbidden("用户标识不合法")
	}
	root := s.paths.UserFilesRoot(userID)
	if s.db != nil && s.db.Users != nil {
		row, err := s.db.Users.FindByID(ctx, userID)
		if err != nil {
			return "", err
		}
		if userRowIsSuperadmin(row) {
			root = s.paths.DataDir
		}
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	return root, nil
}

type uploadResolvedDir struct {
	rel  string
	abs  string
	real string
}

func (s *serverState) uploadResolveExistingDir(ctx context.Context, userID, relInput string) (*uploadResolvedDir, error) {
	allowConfigDir := s.fileAllowConfigDir(ctx, userID)
	rel, err := uploadNormalizeRelWith(relInput, allowConfigDir)
	if err != nil {
		return nil, err
	}
	root, err := s.uploadResolveUserRoot(ctx, userID)
	if err != nil {
		return nil, err
	}
	abs, err := uploadSafeJoin(root, rel, allowConfigDir)
	if err != nil {
		return nil, uploadPathError(err)
	}
	if _, err := os.Lstat(abs); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, apperr.NotFound("文件或目录不存在")
		}
		return nil, err
	}
	realAbs, err := uploadResolveWithinRoot(root, abs, false, allowConfigDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, apperr.NotFound("文件或目录不存在")
		}
		return nil, uploadPathError(err)
	}
	info, err := os.Stat(realAbs)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, apperr.NotFound("文件或目录不存在")
		}
		return nil, err
	}
	if !info.IsDir() {
		return nil, apperr.BadRequest("目标不是目录")
	}
	return &uploadResolvedDir{rel: rel, abs: abs, real: realAbs}, nil
}

type uploadNewTarget struct {
	rel    string
	abs    string
	exists bool
	isDir  bool
}

func (s *serverState) uploadResolveNewTargetInDir(ctx context.Context, userID string, dest *uploadResolvedDir, name string) (*uploadNewTarget, error) {
	if err := uploadAssertValidName(name); err != nil {
		return nil, err
	}
	allowConfigDir := s.fileAllowConfigDir(ctx, userID)
	rel, err := uploadNormalizeRelWith(uploadRelJoin(dest.rel, name), allowConfigDir)
	if err != nil {
		return nil, err
	}
	root, err := s.uploadResolveUserRoot(ctx, userID)
	if err != nil {
		return nil, err
	}
	abs, err := uploadSafeJoin(root, rel, allowConfigDir)
	if err != nil {
		return nil, uploadPathError(err)
	}
	if _, err := uploadResolveWithinRoot(root, abs, true, allowConfigDir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, apperr.NotFound("文件或目录不存在")
		}
		return nil, uploadPathError(err)
	}
	target := &uploadNewTarget{rel: rel, abs: abs}
	info, err := os.Lstat(abs)
	if err == nil {
		target.exists = true
		target.isDir = info.IsDir()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return target, nil
}

func uploadUniqueNameIn(dirAbs, name string) (string, error) {
	index := 1
	candidate := name
	for {
		if _, err := os.Lstat(filepath.Join(dirAbs, candidate)); err != nil {
			return candidate, nil
		}
		index++
		dot := strings.LastIndex(name, ".")
		if dot > 0 {
			candidate = name[:dot] + " (" + strconv.Itoa(index) + ")" + name[dot:]
		} else {
			candidate = name + " (" + strconv.Itoa(index) + ")"
		}
	}
}

func uploadCopyFileStream(src, dst string, exclusive bool, tc *taskRunContext) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	flags := os.O_WRONLY | os.O_CREATE
	if exclusive {
		flags |= os.O_EXCL
	} else {
		flags |= os.O_TRUNC
	}
	out, err := os.OpenFile(dst, flags, 0o600)
	if err != nil {
		return err
	}
	buf := make([]byte, 256*1024)
	for {
		n, readErr := in.Read(buf)
		if n > 0 {
			if tc != nil {
				if err := tc.ThrowIfAborted(); err != nil {
					_ = out.Close()
					if exclusive {
						_ = os.Remove(dst)
					}
					return err
				}
			}
			if _, writeErr := out.Write(buf[:n]); writeErr != nil {
				_ = out.Close()
				if exclusive {
					_ = os.Remove(dst)
				}
				return writeErr
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			_ = out.Close()
			if exclusive {
				_ = os.Remove(dst)
			}
			return readErr
		}
	}
	if err := out.Close(); err != nil {
		if exclusive {
			_ = os.Remove(dst)
		}
		return err
	}
	return nil
}

func uploadMoveIntoPlace(tempAbs, targetAbs string, overwrite bool, tc *taskRunContext) error {
	// 新文件默认沿用 0644（受 umask 影响）；覆盖已有文件时保留原权限。
	mode := os.FileMode(0o644)
	if overwrite {
		if info, err := os.Stat(targetAbs); err == nil {
			mode = info.Mode().Perm()
		}
	}
	_ = os.Chmod(tempAbs, mode)
	if !overwrite {
		if err := os.Link(tempAbs, targetAbs); err == nil {
			_ = os.Remove(tempAbs)
			return nil
		} else if errors.Is(err, fs.ErrExist) {
			return fs.ErrExist
		}
		if _, statErr := os.Stat(targetAbs); statErr == nil {
			return fs.ErrExist
		}
		if uploadSameDevice(tempAbs, targetAbs) {
			if err := os.Rename(tempAbs, targetAbs); err == nil {
				return nil
			}
			if _, statErr := os.Stat(targetAbs); statErr == nil {
				return fs.ErrExist
			}
		}
		if err := uploadCopyFileStream(tempAbs, targetAbs, true, tc); err != nil {
			return err
		}
		_ = os.Remove(tempAbs)
		return nil
	}
	// 覆盖时先在目标同目录备份旧文件，再原子替换；任何一步失败都恢复旧文件。
	if uploadSameDevice(tempAbs, targetAbs) {
		if err := uploadSwapFile(tempAbs, targetAbs); err == nil {
			return nil
		}
	}
	// 临时文件必须放在目标目录，跨挂载点时才能通过同目录 rename 原子落位。
	tmp := filepath.Join(filepath.Dir(targetAbs), ".file-up-"+id.New()+".tmp")
	if err := uploadCopyFileStream(tempAbs, tmp, false, tc); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = os.Chmod(tmp, mode)
	if err := uploadSwapFile(tmp, targetAbs); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = os.Remove(tempAbs)
	return nil
}

var uploadMimeMap = map[string]string{
	"png": "image/png", "jpg": "image/jpeg", "jpeg": "image/jpeg", "gif": "image/gif",
	"webp": "image/webp", "avif": "image/avif", "bmp": "image/bmp", "ico": "image/x-icon",
	"svg": "image/svg+xml", "mp3": "audio/mpeg", "wav": "audio/wav", "ogg": "audio/ogg",
	"flac": "audio/flac", "m4a": "audio/mp4", "aac": "audio/aac", "mp4": "video/mp4",
	"webm": "video/webm", "mkv": "video/x-matroska", "mov": "video/quicktime",
	"pdf": "application/pdf", "zip": "application/zip", "rar": "application/vnd.rar",
	"7z": "application/x-7z-compressed", "tar": "application/x-tar", "gz": "application/gzip",
	"json": "application/json", "xml": "application/xml", "txt": "text/plain",
	"md": "text/markdown", "css": "text/css", "html": "text/html", "js": "text/javascript",
	"mjs": "text/javascript", "cjs": "text/javascript", "map": "application/json",
	"wasm": "application/wasm", "webmanifest": "application/manifest+json", "vue": "text/plain",
	"yml": "text/yaml", "yaml": "text/yaml", "csv": "text/csv", "log": "text/plain",
	"sh": "text/x-shellscript", "py": "text/x-python", "go": "text/x-go", "rs": "text/x-rust",
	"java": "text/x-java", "c": "text/x-c", "cpp": "text/x-c++", "h": "text/x-c", "sql": "text/x-sql",
}

var uploadTextExt = map[string]bool{
	"txt": true, "md": true, "markdown": true, "json": true, "jsonc": true, "xml": true,
	"yml": true, "yaml": true, "toml": true, "ini": true, "conf": true, "env": true,
	"css": true, "scss": true, "less": true, "html": true, "htm": true, "js": true, "jsx": true,
	"mjs": true, "cjs": true, "ts": true, "tsx": true, "vue": true, "svelte": true, "log": true,
	"csv": true, "tsv": true, "sh": true, "bash": true, "zsh": true, "ps1": true, "py": true,
	"go": true, "rs": true, "java": true, "kt": true, "c": true, "h": true, "cpp": true, "hpp": true,
	"cs": true, "php": true, "rb": true, "lua": true, "sql": true,
}

func uploadExtensionOf(name string) string {
	dot := strings.LastIndex(name, ".")
	if dot <= 0 {
		return ""
	}
	return strings.ToLower(name[dot+1:])
}

func uploadMimeOf(name string) string {
	if mime, ok := uploadMimeMap[uploadExtensionOf(name)]; ok {
		return mime
	}
	return "application/octet-stream"
}

func uploadIsTextName(name string) bool {
	lower := strings.ToLower(name)
	if uploadTextExt[uploadExtensionOf(lower)] {
		return true
	}
	switch lower {
	case "dockerfile", "makefile", "license", "readme", "changelog", ".env", ".gitignore",
		".editorconfig", ".npmrc", ".prettierrc", ".eslintrc":
		return true
	}
	return false
}

func uploadPermissionText(mode os.FileMode) string {
	bits := []struct {
		bit  os.FileMode
		char byte
	}{
		{0o400, 'r'}, {0o200, 'w'}, {0o100, 'x'}, {0o040, 'r'}, {0o020, 'w'}, {0o010, 'x'},
		{0o004, 'r'}, {0o002, 'w'}, {0o001, 'x'},
	}
	out := make([]byte, len(bits))
	for i, item := range bits {
		if mode&item.bit != 0 {
			out[i] = item.char
		} else {
			out[i] = '-'
		}
	}
	return string(out)
}

type uploadFileEntry struct {
	Name           string `json:"name"`
	Path           string `json:"path"`
	Kind           string `json:"kind"`
	Size           int64  `json:"size"`
	Mtime          int64  `json:"mtime"`
	Birthtime      int64  `json:"birthtime"`
	Ctime          int64  `json:"ctime"`
	Mime           string `json:"mime"`
	Ext            string `json:"ext"`
	IsText         bool   `json:"isText"`
	Mode           string `json:"mode"`
	ModeText       string `json:"modeText"`
	UID            int    `json:"uid"`
	GID            int    `json:"gid"`
	Nlink          int    `json:"nlink"`
	IsSymlink      bool   `json:"isSymlink"`
	HardLink       bool   `json:"hardLink"`
	LinkTargetType string `json:"linkTargetType"`
	LinkExternal   bool   `json:"linkExternal"`
	WasSkipped     bool   `json:"wasSkipped,omitempty"`
}

func (s *serverState) uploadBuildEntry(ctx context.Context, userID, rel, abs, name string, wasSkipped bool) (*uploadFileEntry, error) {
	_ = abs
	resolved, err := s.fileDescribeEntry(ctx, userID, rel)
	if err != nil {
		return nil, err
	}
	entry := s.fileToEntry(resolved, name, true)
	if entry == nil {
		return nil, uploadPathError(errors.New("无法读取文件信息"))
	}
	return &uploadFileEntry{
		Name:           entry.Name,
		Path:           entry.Path,
		Kind:           entry.Kind,
		Size:           entry.Size,
		Mtime:          entry.Mtime,
		Birthtime:      entry.Birthtime,
		Ctime:          entry.Ctime,
		Mime:           entry.Mime,
		Ext:            entry.Ext,
		IsText:         entry.IsText,
		Mode:           entry.Mode,
		ModeText:       entry.ModeText,
		UID:            entry.UID,
		GID:            entry.GID,
		Nlink:          int(entry.Nlink),
		IsSymlink:      entry.IsSymlink,
		HardLink:       entry.HardLink,
		LinkTargetType: entry.LinkTargetType,
		LinkExternal:   entry.LinkExternal,
		WasSkipped:     wasSkipped,
	}, nil
}

func (s *serverState) uploadFinishFile(ctx context.Context, userID string, meta *uploadMeta, tc *taskRunContext) (*uploadFileEntry, error) {
	if tc != nil {
		if err := tc.ThrowIfAborted(); err != nil {
			return nil, err
		}
	}
	tempAbs, err := s.uploadPartPath(userID, meta.ID)
	if err != nil {
		return nil, err
	}
	filename := meta.Name
	if err := uploadAssertValidName(filename); err != nil {
		return nil, err
	}
	destRel := meta.Path
	if destRel == "" {
		destRel = "/"
	}
	dest, err := s.uploadResolveExistingDir(ctx, userID, destRel)
	if err != nil {
		return nil, err
	}
	if err := uploadAssertCanCreateAt(dest.rel, filename); err != nil {
		return nil, err
	}
	name := filename
	target, err := s.uploadResolveNewTargetInDir(ctx, userID, dest, name)
	if err != nil {
		return nil, err
	}
	conflict := meta.Conflict
	if conflict == "" {
		conflict = "rename"
	}
	overwrite := false
	if target.exists {
		switch conflict {
		case "error":
			return nil, apperr.Conflict(fmt.Sprintf("同名文件已存在：%s", name))
		case "skip":
			_ = os.Remove(tempAbs)
			entry, entryErr := s.uploadBuildEntry(ctx, userID, target.rel, target.abs, name, false)
			if entryErr != nil || entry == nil {
				return nil, apperr.Conflict(fmt.Sprintf("同名文件已存在：%s", name))
			}
			entry.WasSkipped = true
			return entry, nil
		case "rename":
			name, err = uploadUniqueNameIn(dest.real, name)
			if err != nil {
				return nil, err
			}
			target, err = s.uploadResolveNewTargetInDir(ctx, userID, dest, name)
			if err != nil {
				return nil, err
			}
		case "overwrite":
			if target.isDir {
				return nil, apperr.Conflict("同名文件夹已存在，无法覆盖")
			}
			overwrite = true
		default:
			return nil, apperr.BadRequest("冲突处理方式不正确")
		}
	}
	if err := os.MkdirAll(filepath.Dir(target.abs), 0o700); err != nil {
		return nil, err
	}
	if err := uploadMoveIntoPlace(tempAbs, target.abs, overwrite, tc); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil, apperr.Conflict(fmt.Sprintf("同名文件已存在：%s", name))
		}
		return nil, err
	}
	if overwrite {
		s.fileRevokeShares(ctx, userID, target.rel)
		s.fileRemoveMetadataForPath(ctx, userID, target.rel)
	}
	entry, err := s.uploadBuildEntry(ctx, userID, target.rel, target.abs, name, false)
	if err != nil || entry == nil {
		// 文件已经落位，描述信息失败不应让上传会话卡在“已移动但无法重试”的状态。
		if info, statErr := os.Stat(target.abs); statErr == nil {
			entry = &uploadFileEntry{
				Name: name, Path: target.rel, Kind: "file", Size: info.Size(),
				Mtime: info.ModTime().UnixMilli(), Birthtime: info.ModTime().UnixMilli(),
				Ctime: info.ModTime().UnixMilli(), Ext: uploadExtensionOf(name),
			}
		} else {
			if err != nil {
				return nil, err
			}
			return nil, errors.New("保存上传文件失败")
		}
	}
	s.fileMarkChanged(userID, target.rel)
	return entry, nil
}

type uploadInitResponse struct {
	ID           string `json:"id"`
	Offset       int64  `json:"offset"`
	Size         int64  `json:"size"`
	ChunkSize    int64  `json:"chunkSize"`
	MinChunkSize int64  `json:"minChunkSize"`
	MaxChunkSize int64  `json:"maxChunkSize"`
	Name         string `json:"name"`
	Purpose      string `json:"purpose"`
}

type uploadStatusResponse struct {
	ID           string `json:"id"`
	Purpose      string `json:"purpose"`
	Name         string `json:"name"`
	Size         int64  `json:"size"`
	Offset       int64  `json:"offset"`
	ChunkSize    int64  `json:"chunkSize"`
	MinChunkSize int64  `json:"minChunkSize"`
	MaxChunkSize int64  `json:"maxChunkSize"`
}

func (s *serverState) uploadConfig() config.FileConfig {
	if s.config == nil {
		return config.DefaultFileConfig(config.Env{LogLevel: "silent"})
	}
	return s.config.Get()
}

func (s *serverState) uploadInit(ctx context.Context, userID string, input *uploadInitInput) (*uploadInitResponse, error) {
	name := noteTrimSpace(input.Name)
	mime := truncateString(noteTrimSpace(input.Mime), 200)
	targetPath := ""
	kind := ""
	conversationID := ""
	replyToID := ""
	trackID := ""
	var duration int64

	if input.Size < 0 {
		return nil, apperr.BadRequest("文件大小不合法")
	}
	minChunk, maxChunk, maxFileSize, _ := s.uploadRuntimeLimits()
	if input.Size > maxFileSize {
		return nil, apperr.BadRequest("单个文件不能超过 " + uploadFormatBytes(maxFileSize))
	}

	switch input.Purpose {
	case "file":
		cfg := s.uploadConfig()
		limit := cfg.Uploads.FileManager
		if input.Size > limit {
			return nil, apperr.BadRequest("单个文件不能超过 " + uploadFormatBytes(limit))
		}
		if err := uploadAssertValidName(name); err != nil {
			return nil, err
		}
		dest, err := s.uploadResolveExistingDir(ctx, userID, input.Path)
		if err != nil {
			return nil, err
		}
		if err := uploadAssertCanCreateAt(dest.rel, name); err != nil {
			return nil, err
		}
		targetPath = dest.rel
		conflict := input.Conflict
		if conflict == "" {
			conflict = "rename"
		}
		target, err := s.uploadResolveNewTargetInDir(ctx, userID, dest, name)
		if err != nil {
			return nil, err
		}
		if target.exists {
			if conflict == "error" {
				return nil, apperr.Conflict(fmt.Sprintf("同名文件已存在：%s", name))
			}
			if conflict == "rename" {
				name, err = uploadUniqueNameIn(dest.real, name)
				if err != nil {
					return nil, err
				}
			} else if conflict == "overwrite" && target.isDir {
				return nil, apperr.Conflict("同名文件夹已存在，无法覆盖")
			}
		}
	case "music-video":
		if input.TrackID == "" || !id.IsUlid(input.TrackID) {
			return nil, apperr.BadRequest("歌曲 ID 不正确")
		}
		spec, err := s.uploadMusicVideoSpec(ctx, userID, input.TrackID, name, mime, input.Size)
		if err != nil {
			return nil, err
		}
		name = spec.Name
		mime = spec.Mime
		trackID = input.TrackID
	case "chat":
		kind = input.Kind
		if kind == "" {
			return nil, apperr.BadRequest("缺少附件类型")
		}
		if input.Size == 0 {
			return nil, apperr.BadRequest("文件为空")
		}
		limits := uploadChatLimits(s.uploadConfig())
		limit := limits[kind]
		if input.Size > limit {
			label := "文件"
			if kind == "image" {
				label = "图片"
			} else if kind == "voice" {
				label = "语音"
			}
			return nil, apperr.BadRequest(label + "不能超过 " + uploadFormatBytes(limit))
		}
		if input.ConversationID != nil {
			if !id.IsUlid(*input.ConversationID) {
				return nil, apperr.BadRequest("会话不正确")
			}
			if _, err := s.uploadRequireConversationMember(ctx, userID, *input.ConversationID); err != nil {
				return nil, err
			}
			conversationID = *input.ConversationID
		}
		if input.ReplyToID != nil {
			if !id.IsUlid(*input.ReplyToID) {
				return nil, apperr.BadRequest("回复的消息不正确")
			}
			if conversationID == "" {
				return nil, apperr.BadRequest("回复消息缺少会话")
			}
			replyToID = *input.ReplyToID
		}
		if input.Duration != nil {
			value := *input.Duration
			if value < 0 || value > 3600 {
				return nil, apperr.BadRequest("语音时长不正确")
			}
			duration = value
		}
		spec, err := uploadAttachmentSpec(kind, mime, name)
		if err != nil {
			return nil, err
		}
		name = spec.Name
		mime = spec.Mime
	default:
		return nil, apperr.BadRequest("上传用途不正确")
	}

	s.uploadScheduleStaleCleanup(userID)

	uploadID := id.New()
	chunkSize := uploadChooseChunkSize(input.Size, minChunk, maxChunk)
	meta := &uploadMeta{
		ID:             uploadID,
		UserID:         userID,
		Purpose:        input.Purpose,
		Name:           name,
		Mime:           mime,
		Size:           input.Size,
		Kind:           kind,
		Path:           targetPath,
		ConversationID: conversationID,
		ReplyToID:      replyToID,
		TrackID:        trackID,
		Duration:       duration,
		TaskID:         "",
		CreatedAt:      timeutil.NowMs(),
	}
	if input.Purpose == "file" {
		meta.Conflict = input.Conflict
		if meta.Conflict == "" {
			meta.Conflict = "rename"
		}
	}
	if err := s.uploadReserveQuota(userID, meta.Size); err != nil {
		return nil, err
	}
	rollbackQuota := func() {
		s.uploadReleaseQuota(userID, 1, meta.Size)
	}
	dir, err := s.uploadUserDir(userID)
	if err != nil {
		rollbackQuota()
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		rollbackQuota()
		return nil, err
	}
	partPath := filepath.Join(dir, uploadID+".part")
	if err := os.WriteFile(partPath, []byte{}, 0o600); err != nil {
		rollbackQuota()
		return nil, err
	}
	if err := s.uploadWriteMeta(userID, uploadID, meta); err != nil {
		_ = os.Remove(partPath)
		rollbackQuota()
		return nil, err
	}
	return &uploadInitResponse{
		ID:           uploadID,
		Offset:       0,
		Size:         input.Size,
		ChunkSize:    chunkSize,
		MinChunkSize: minChunk,
		MaxChunkSize: maxChunk,
		Name:         name,
		Purpose:      input.Purpose,
	}, nil
}

func (s *serverState) uploadStatus(ctx context.Context, userID, uploadID string) (*uploadStatusResponse, error) {
	meta, err := s.uploadReadMeta(userID, uploadID)
	if err != nil {
		return nil, err
	}
	if s.uploadSessionExpired(meta, uploadNowMs()) {
		if unlock, lockErr := s.uploadAcquireLock(userID, uploadID); lockErr == nil {
			if current, readErr := s.uploadReadMeta(userID, uploadID); readErr == nil && s.uploadSessionExpired(current, uploadNowMs()) {
				s.uploadDiscardSession(userID, uploadID)
			}
			unlock()
		}
		return nil, uploadExpiredError()
	}
	partPath, err := s.uploadPartPath(userID, uploadID)
	if err != nil {
		return nil, err
	}
	offset := uploadSizeOf(partPath)
	minChunk, maxChunk, _, _ := s.uploadRuntimeLimits()
	return &uploadStatusResponse{
		ID:           meta.ID,
		Purpose:      meta.Purpose,
		Name:         meta.Name,
		Size:         meta.Size,
		Offset:       offset,
		ChunkSize:    uploadChooseChunkSize(meta.Size, minChunk, maxChunk),
		MinChunkSize: minChunk,
		MaxChunkSize: maxChunk,
	}, nil
}

func (s *serverState) uploadAppend(ctx context.Context, userID, uploadID string, offset int64, req *http.Request) (int64, error) {
	_ = ctx
	unlock, err := s.uploadAcquireLock(userID, uploadID)
	if err != nil {
		return 0, err
	}
	defer unlock()

	meta, err := s.uploadReadMeta(userID, uploadID)
	if err != nil {
		return 0, err
	}
	if s.uploadSessionExpired(meta, uploadNowMs()) {
		s.uploadDiscardSession(userID, uploadID)
		return 0, uploadExpiredError()
	}
	partPath, err := s.uploadPartPath(userID, uploadID)
	if err != nil {
		return 0, err
	}
	// 用同一个已打开的 fd 取大小并追加，避免 stat 与 open 之间文件被替换或移动。
	file, err := os.OpenFile(partPath, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return 0, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return 0, err
	}
	current := info.Size()
	if offset != current {
		_ = file.Close()
		return 0, uploadNewOffsetError(current)
	}
	remaining := meta.Size - current
	if remaining < 0 {
		_ = file.Close()
		return 0, uploadNewOffsetError(current)
	}
	if remaining == 0 {
		_ = file.Close()
		uploadDrainBody(req.Body)
		return current, nil
	}
	_, maxChunk, _, _ := s.uploadRuntimeLimits()
	if req.ContentLength >= 0 {
		declared := req.ContentLength
		if declared > remaining {
			_ = file.Close()
			return 0, apperr.BadRequest("上传内容与文件大小不一致，请重试")
		}
		if declared > maxChunk {
			_ = file.Close()
			return 0, apperr.BadRequest("单次上传内容过大，请重试")
		}
	}
	staging := s.uploadStagingLimits()
	if staging.MinFreeDiskBytes > 0 {
		estimate := remaining
		if estimate > maxChunk {
			estimate = maxChunk
		}
		if req.ContentLength >= 0 && req.ContentLength < estimate {
			estimate = req.ContentLength
		}
		if free, ok := uploadDiskFreeFn(s.paths.UploadsDir); ok && free < staging.MinFreeDiskBytes+estimate {
			_ = file.Close()
			return 0, uploadDiskFullError()
		}
	}

	var hashSession *uploadHashSession
	if meta.Purpose == "chat" || meta.Purpose == "music-video" {
		hashSession, err = uploadEnsureHashSession(s, userID, uploadID, partPath)
		if err != nil {
			_ = file.Close()
			return 0, err
		}
	}
	cacheKey := userID + ":" + uploadID
	discardCache := func() {
		if hashSession != nil {
			uploadHashCacheDelete(cacheKey)
		}
	}

	var written int64
	buf := make([]byte, 256*1024)
	for {
		n, readErr := req.Body.Read(buf)
		if n > 0 {
			prospective := written + int64(n)
			if prospective > remaining {
				discardCache()
				_ = file.Close()
				return 0, apperr.BadRequest("上传内容与文件大小不一致，请重试")
			}
			if prospective > maxChunk {
				discardCache()
				_ = file.Close()
				return 0, apperr.BadRequest("单次上传内容过大，请重试")
			}
			if _, writeErr := file.Write(buf[:n]); writeErr != nil {
				discardCache()
				_ = file.Close()
				return 0, writeErr
			}
			if hashSession != nil {
				hashSession.hasher.update(buf[:n])
			}
			written = prospective
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			discardCache()
			_ = file.Close()
			return 0, readErr
		}
	}
	if err := file.Close(); err != nil {
		discardCache()
		return 0, err
	}
	if hashSession != nil {
		hashSession.offset = current + written
		_ = s.uploadSaveHashState(userID, uploadID, hashSession)
	}
	s.uploadTouchMeta(userID, uploadID)
	return current + written, nil
}

type uploadCompleteOutcome struct {
	task   *taskView
	result any
}

func (s *serverState) uploadComplete(ctx context.Context, userID, uploadID string, tc *taskRunContext) (any, error) {
	unlock, err := s.uploadAcquireLock(userID, uploadID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	return s.uploadCompleteLocked(ctx, userID, uploadID, tc)
}

func (s *serverState) uploadCompleteRequest(ctx context.Context, userID, uploadID string) (*uploadCompleteOutcome, error) {
	key := uploadLockKey(s.paths.UploadsDir, userID, uploadID)
	unlock, err := s.uploadAcquireLock(userID, uploadID)
	if err != nil {
		return nil, err
	}
	defer unlock()

	meta, metaErr := s.uploadReadMeta(userID, uploadID)
	if metaErr != nil || meta == nil {
		result, err := s.uploadCompleteLocked(ctx, userID, uploadID, nil)
		if err != nil {
			return nil, err
		}
		return &uploadCompleteOutcome{result: result}, nil
	}

	async := false
	if meta.Purpose == "file" {
		destRel := meta.Path
		if destRel == "" {
			destRel = "/"
		}
		dest, err := s.uploadResolveExistingDir(ctx, userID, destRel)
		if err != nil {
			return nil, err
		}
		partPath, err := s.uploadPartPath(userID, uploadID)
		if err != nil {
			return nil, err
		}
		async = !uploadSameDeviceFn(partPath, dest.abs)
	} else if meta.Purpose == "chat" {
		// 聊天附件正常与文件库同盘，可直接硬链接入库；跨设备时回退复制并转入后台任务。
		partPath, err := s.uploadPartPath(userID, uploadID)
		if err != nil {
			return nil, err
		}
		async = !uploadSameDeviceFn(partPath, s.paths.BlobsDir)
	}
	if !async {
		result, err := s.uploadCompleteLocked(ctx, userID, uploadID, nil)
		if err != nil {
			return nil, err
		}
		return &uploadCompleteOutcome{result: result}, nil
	}

	// 持有 uploadActiveTasksMu 直到任务登记完成：runner 的 defer 删除也会等这把锁，
	// 避免任务在登记前结束导致已结束的指针永久残留在 map 中。
	uploadActiveTasksMu.Lock()
	if existing := uploadActiveTasks[key]; existing != nil {
		if s.uploadActiveTaskRunning(existing) {
			uploadActiveTasksMu.Unlock()
			return &uploadCompleteOutcome{task: existing}, nil
		}
		// 排队中被取消或已结束的旧任务不再可用，清除后重新发起。
		delete(uploadActiveTasks, key)
	}
	taskApp := "files"
	if meta.Purpose == "chat" {
		taskApp = "chat"
	}
	task := s.taskStart(
		userID,
		taskStartOptions{App: taskApp, Type: "upload-complete", Title: "上传：" + meta.Name},
		func(tc *taskRunContext) (any, error) {
			lockKey := uploadLockKey(s.paths.UploadsDir, userID, uploadID)
			taskUnlock, lockErr := s.uploadAcquireLock(userID, uploadID)
			if lockErr != nil {
				return nil, lockErr
			}
			defer taskUnlock()
			defer func() {
				uploadActiveTasksMu.Lock()
				if cur := uploadActiveTasks[lockKey]; cur != nil && cur.ID == tcTaskID(tc) {
					delete(uploadActiveTasks, lockKey)
				}
				uploadActiveTasksMu.Unlock()
			}()
			return s.uploadCompleteLocked(tc, userID, uploadID, tc)
		},
	)
	if task == nil {
		uploadActiveTasksMu.Unlock()
		result, err := s.uploadCompleteLocked(ctx, userID, uploadID, nil)
		if err != nil {
			return nil, err
		}
		return &uploadCompleteOutcome{result: result}, nil
	}
	uploadActiveTasks[key] = task
	uploadActiveTasksMu.Unlock()
	if task.ID != "" {
		meta.TaskID = task.ID
		_ = s.uploadWriteMeta(userID, uploadID, meta)
	}
	return &uploadCompleteOutcome{task: task}, nil
}

func tcTaskID(tc *taskRunContext) string {
	if tc == nil || tc.manager == nil || tc.taskID == "" {
		return ""
	}
	return tc.taskID
}

func (s *serverState) uploadActiveTaskRunning(view *taskView) bool {
	if view == nil || view.ID == "" {
		return false
	}
	m := s.taskManager()
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.tasks[view.ID]
	if rec == nil {
		return false
	}
	return rec.status == taskStatusQueued || rec.status == taskStatusRunning
}

var (
	uploadActiveTasksMu sync.Mutex
	uploadActiveTasks   = map[string]*taskView{}
)

// uploadDiscardSession 删除会话文件并释放其配额预留，返回实际删除的文件数。
// 重复调用时文件已不存在，不会重复扣减配额。
func (s *serverState) uploadDiscardSession(userID, uploadID string) int {
	dir, err := s.uploadUserDir(userID)
	if err != nil {
		return 0
	}
	partPath := filepath.Join(dir, uploadID+".part")
	metaPath := filepath.Join(dir, uploadID+".json")
	hashPath := filepath.Join(dir, uploadID+".hash")
	exists := false
	for _, p := range []string{partPath, metaPath, hashPath} {
		if _, err := os.Lstat(p); err == nil {
			exists = true
			break
		}
	}
	var bytes int64
	if exists {
		if meta, ok := uploadReadSessionMetaFile(dir, uploadID, userID); ok {
			bytes = meta.Size
		} else {
			bytes = uploadSizeOf(partPath)
		}
	}
	removed := 0
	for _, p := range []string{partPath, metaPath, hashPath} {
		if err := os.RemoveAll(p); err == nil {
			removed++
		}
	}
	uploadHashCacheDelete(userID + ":" + uploadID)
	if exists {
		s.uploadReleaseQuota(userID, 1, bytes)
	}
	return removed
}

func (s *serverState) uploadCompleteLocked(ctx context.Context, userID, uploadID string, tc *taskRunContext) (any, error) {
	if replay := s.uploadChatReplay(ctx, userID, uploadID); replay != nil {
		return replay, nil
	}
	if tc != nil {
		if err := tc.ThrowIfAborted(); err != nil {
			return nil, err
		}
	}
	meta, err := s.uploadReadMeta(userID, uploadID)
	if err != nil {
		return nil, err
	}
	if s.uploadSessionExpired(meta, uploadNowMs()) {
		s.uploadDiscardSession(userID, uploadID)
		return nil, uploadExpiredError()
	}
	partPath, err := s.uploadPartPath(userID, uploadID)
	if err != nil {
		return nil, err
	}
	size := uploadSizeOf(partPath)
	if size != meta.Size {
		return nil, uploadNewOffsetError(size)
	}

	var result any
	switch meta.Purpose {
	case "file":
		if tc != nil {
			detail := "正在保存 " + meta.Name
			filesTotal := int64(1)
			tc.Set(taskProgressUpdate{FilesTotal: &filesTotal, Detail: &detail})
		}
		entry, err := s.uploadFinishFile(ctx, userID, meta, tc)
		if err != nil {
			return nil, err
		}
		result = entry
		if tc != nil {
			filesDone := int64(1)
			filesTotal := int64(1)
			detail := "保存完成"
			tc.Set(taskProgressUpdate{FilesDone: &filesDone, FilesTotal: &filesTotal, Detail: &detail})
		}
	case "music-video":
		if meta.TrackID == "" {
			return nil, apperr.BadRequest("上传会话缺少歌曲 ID")
		}
		fullHash, quickHash, err := s.uploadCompleteHashes(userID, uploadID, partPath)
		if err != nil {
			return nil, err
		}
		attached, err := s.uploadAttachMusicVideo(ctx, userID, meta, partPath, fullHash, quickHash)
		if err != nil {
			return nil, err
		}
		result = attached
	default:
		if tc != nil {
			detail := "正在保存 " + meta.Name
			filesTotal := int64(1)
			bytesTotal := meta.Size
			tc.Set(taskProgressUpdate{FilesTotal: &filesTotal, BytesTotal: &bytesTotal, Detail: &detail})
		}
		fullHash, quickHash, err := s.uploadCompleteHashes(userID, uploadID, partPath)
		if err != nil {
			return nil, err
		}
		attachment, err := s.uploadChatSaveFile(ctx, userID, meta, partPath, fullHash, quickHash)
		if err != nil {
			return nil, err
		}
		if meta.ConversationID != "" {
			message, err := s.uploadChatSend(ctx, userID, uploadID, meta, attachment)
			if err != nil {
				// 保存文件后发送失败：释放悬空引用但保留会话与 .part，修复后可直接重试 complete。
				if key, _ := attachment["key"].(string); key != "" {
					_ = s.lib.RemoveRef(ctx, "chat", chatUploadOwnerID(userID, key))
				}
				return nil, err
			}
			combined := make(map[string]any, len(attachment)+1)
			for k, v := range attachment {
				combined[k] = v
			}
			combined["message"] = message
			result = combined
		} else {
			result = attachment
		}
		if tc != nil {
			filesDone := int64(1)
			filesTotal := int64(1)
			bytesDone := meta.Size
			bytesTotal := meta.Size
			detail := "保存完成"
			tc.Set(taskProgressUpdate{FilesDone: &filesDone, FilesTotal: &filesTotal, BytesDone: &bytesDone, BytesTotal: &bytesTotal, Detail: &detail})
		}
	}

	s.uploadDiscardSession(userID, uploadID)
	return result, nil
}

func (s *serverState) uploadAbort(ctx context.Context, userID, uploadID string) error {
	_ = ctx
	unlock, err := s.uploadAcquireLock(userID, uploadID)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := s.uploadReadMeta(userID, uploadID); err != nil {
		return err
	}
	s.uploadDiscardSession(userID, uploadID)
	return nil
}

func (s *serverState) uploadCleanupStaleUser(userID string) int {
	if !uploadUserIDPattern.MatchString(userID) {
		return 0
	}
	dir := filepath.Join(s.paths.UploadsDir, userID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	now := uploadNowMs()
	removed := 0
	staleMs := s.uploadStaleRetentionMs()
	lifetimeMs := s.uploadStagingLimits().MaxSessionLifetimeMs
	// 按上传会话分组：优先按 meta.CreatedAt 判断绝对过期（不受续传刷新 mtime 影响），
	// 其次按组内最新 mtime 判断空闲过期，避免只删掉 json/hash 却留下 part。
	sessions := uploadSessionGroups(entries)
	for _, entry := range entries {
		name := entry.Name()
		isSessionFile := false
		for _, suffix := range []string{".part", ".json", ".hash"} {
			if strings.HasSuffix(name, suffix) && id.IsUlid(strings.TrimSuffix(name, suffix)) {
				isSessionFile = true
				break
			}
		}
		if isSessionFile {
			continue
		}
		file := filepath.Join(dir, name)
		info, statErr := os.Lstat(file)
		if statErr != nil {
			continue
		}
		// 其它临时文件（如 file-copy-*.tmp / file-up-*.tmp / 原子写临时文件）与覆盖备份目录单独按 mtime 清理。
		if strings.HasPrefix(name, ".haven-ow-") || strings.HasSuffix(name, ".tmp") || strings.Contains(name, ".bak-") {
			if now-info.ModTime().UnixMilli() < staleMs {
				continue
			}
			if os.RemoveAll(file) == nil {
				removed++
			}
		}
	}
	for base := range sessions {
		if !uploadSessionStale(dir, userID, base, now, staleMs, lifetimeMs) {
			continue
		}
		unlock, lockErr := s.uploadAcquireLock(userID, base)
		if lockErr != nil {
			continue
		}
		if uploadSessionStale(dir, userID, base, uploadNowMs(), staleMs, lifetimeMs) {
			removed += s.uploadDiscardSession(userID, base)
		}
		unlock()
	}
	return removed
}

// cleanupStaleUploads 清理所有用户超过 7 天未活动的上传临时文件，返回删除的文件数。
func (s *serverState) cleanupStaleUploads() int {
	entries, err := os.ReadDir(s.paths.UploadsDir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		removed += s.uploadCleanupStaleUser(entry.Name())
	}
	return removed
}

var uploadStaleCleanupRunning sync.Map

func (s *serverState) uploadScheduleStaleCleanup(userID string) {
	key := s.paths.UploadsDir + "\x00" + userID
	if _, loaded := uploadStaleCleanupRunning.LoadOrStore(key, struct{}{}); loaded {
		return
	}
	go func() {
		defer uploadStaleCleanupRunning.Delete(key)
		_ = s.uploadCleanupStaleUser(userID)
	}()
}
