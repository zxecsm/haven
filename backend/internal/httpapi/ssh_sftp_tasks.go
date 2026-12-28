package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/pkg/sftp"

	"github.com/zxecsm/haven/backend/internal/apperr"
)

// sshSFTPPartialError 表示目标已完整写入，但清理源等后续步骤失败。
// 调用方必须保留新目标，不能按普通失败回滚删除，否则可能两份数据都丢失。
type sshSFTPPartialError struct {
	Err error
}

func (e *sshSFTPPartialError) Error() string        { return e.Err.Error() }
func (e *sshSFTPPartialError) Unwrap() error        { return e.Err }
func (e *sshSFTPPartialError) PartialSuccess() bool { return true }

/* ------------------------------- 任务辅助工具 ------------------------------- */

// sshSFTPTaskSession 获取会话并占用活动计数；会话已关闭时返回错误。
func (s *serverState) sshSFTPTaskSession(userID, sessionID string) (*sftpSession, *sftpManager, error) {
	mgr := s.sshRuntime().sftp
	sess, err := mgr.get(context.Background(), userID, sessionID)
	if err != nil {
		return nil, mgr, err
	}
	if !mgr.beginActivity(sess) {
		return nil, mgr, apperr.BadRequest("SFTP 会话已关闭")
	}
	return sess, mgr, nil
}

func sshSFTPIndexedName(name string, index int) string {
	if dot := strings.LastIndexByte(name, '.'); dot > 0 {
		return name[:dot] + " (" + strconv.Itoa(index) + ")" + name[dot:]
	}
	return name + " (" + strconv.Itoa(index) + ")"
}

// sshSFTPUniqueTarget 在目录内寻找不与现有项冲突的名称，规则与主文件管理器一致：name (2).ext。
func sshSFTPUniqueTarget(sftpClient *sftp.Client, dir, name string) (string, string, error) {
	for index := 1; ; index++ {
		candidate := name
		if index > 1 {
			candidate = sshSFTPIndexedName(name, index)
		}
		full := sshSFTPJoinPath(dir, candidate)
		_, err := sftpClient.Lstat(full)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return full, candidate, nil
			}
			return "", "", err
		}
	}
}

// sshSFTPTransferTarget 根据冲突策略解析目标路径。
func sshSFTPTransferTarget(sftpClient *sftp.Client, source string, sourceInfo os.FileInfo, destDir, name, conflict string) (target string, finalName string, overwrite bool, err error) {
	full := sshSFTPJoinPath(destDir, name)
	existing, exists, err := sshSFTPLstat(sftpClient, full)
	if err != nil {
		return "", "", false, err
	}
	if !exists {
		return full, name, false, nil
	}
	switch conflict {
	case "error":
		return "", "", false, apperr.Conflict("目标已存在同名项：" + name)
	case "rename":
		target, finalName, err = sshSFTPUniqueTarget(sftpClient, destDir, name)
		return target, finalName, false, err
	case "overwrite":
		if sshSFTPPathSame(sftpClient, full, source) {
			return "", "", false, apperr.BadRequest("源路径和目标路径相同")
		}
		if sshSFTPPathContains(sftpClient, full, source) {
			return "", "", false, apperr.BadRequest("不能覆盖包含源路径的目标目录")
		}
		if existing.IsDir() && !sourceInfo.IsDir() {
			return "", "", false, apperr.Conflict("同名文件夹已存在，无法覆盖")
		}
		return full, name, true, nil
	default:
		return "", "", false, apperr.BadRequest("无效的同名处理方式")
	}
}

func sshSFTPLstat(sftpClient *sftp.Client, target string) (os.FileInfo, bool, error) {
	info, err := sftpClient.Lstat(sshSFTPNormalizePath(target))
	if err == nil {
		return info, true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	return nil, false, err
}

func sshSFTPTaskError(tctx *taskRunContext, err error) error {
	if err == nil {
		return nil
	}
	if tctx != nil && tctx.Context != nil && tctx.Context.Err() != nil {
		return errTaskCancelled
	}
	return err
}

func sshSFTPShouldFallbackCopy(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, sftp.ErrSSHFxOpUnsupported) {
		return true
	}
	var statusErr *sftp.StatusError
	if errors.As(err, &statusErr) && statusErr.FxCode() == sftp.ErrSSHFxOpUnsupported {
		return true
	}
	if fileIsCrossDevice(err) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "op_unsupported") || strings.Contains(msg, "operation unsupported") ||
		strings.Contains(msg, "rename not supported") || strings.Contains(msg, "not supported by server")
}

func sshSFTPCopyPathTask(tctx *taskRunContext, sftpClient *sftp.Client, from, to string) error {
	if err := tctx.ThrowIfAborted(); err != nil {
		return err
	}
	from = sshSFTPNormalizePath(from)
	to = sshSFTPNormalizePath(to)
	info, err := sftpClient.Lstat(from)
	if err != nil {
		return err
	}
	mode := info.Mode()
	if mode&os.ModeSymlink != 0 {
		target, err := sftpClient.ReadLink(from)
		if err != nil {
			return err
		}
		if target == "" {
			return nil
		}
		if err := sftpClient.Symlink(target, to); err != nil {
			return err
		}
		tctx.Add(taskProgressAdd{Files: 1})
		return nil
	}
	if info.IsDir() {
		dirMode := mode.Perm()
		if dirMode == 0 {
			dirMode = 0o755
		}
		if err := sftpClient.MkdirAll(to); err != nil {
			return err
		}
		entries, err := sftpClient.ReadDir(from)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := tctx.ThrowIfAborted(); err != nil {
				return err
			}
			name := entry.Name()
			if name == "." || name == ".." {
				continue
			}
			if err := sshSFTPCopyPathTask(tctx, sftpClient, sshSFTPJoinPath(from, name), sshSFTPJoinPath(to, name)); err != nil {
				return err
			}
		}
		_ = sftpClient.Chmod(to, dirMode)
		_ = sftpClient.Chtimes(to, info.ModTime(), info.ModTime())
		return nil
	}
	if !mode.IsRegular() {
		return nil
	}
	src, err := sftpClient.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := sftpClient.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	buf := make([]byte, 32*1024)
	for {
		if err := tctx.ThrowIfAborted(); err != nil {
			_ = dst.Close()
			return err
		}
		n, readErr := src.Read(buf)
		if n > 0 {
			if _, writeErr := dst.Write(buf[:n]); writeErr != nil {
				_ = dst.Close()
				return writeErr
			}
			tctx.Add(taskProgressAdd{Bytes: int64(n)})
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			_ = dst.Close()
			return readErr
		}
	}
	if err := dst.Close(); err != nil {
		return err
	}
	fileMode := mode.Perm()
	if fileMode == 0 {
		fileMode = 0o644
	}
	_ = sftpClient.Chmod(to, fileMode)
	_ = sftpClient.Chtimes(to, info.ModTime(), info.ModTime())
	tctx.Add(taskProgressAdd{Files: 1})
	return nil
}

// sshSFTPMovePathTask 优先使用重命名；仅服务端不支持重命名或跨设备时才退回复制后删除源。
func sshSFTPMovePathTask(tctx *taskRunContext, sftpClient *sftp.Client, from, to string) error {
	if err := tctx.ThrowIfAborted(); err != nil {
		return err
	}
	if err := sshSFTPRenameOverwrite(sftpClient, from, to); err == nil {
		return nil
	} else if !sshSFTPShouldFallbackCopy(err) {
		return err
	}
	if err := sshSFTPCopyPathTask(tctx, sftpClient, from, to); err != nil {
		_ = sshSFTPRemovePath(sftpClient, to)
		return err
	}
	if err := tctx.ThrowIfAborted(); err != nil {
		return &sshSFTPPartialError{Err: fmt.Errorf("已复制到目标，但操作已取消，源路径仍保留: %w", err)}
	}
	if err := sshSFTPRemovePath(sftpClient, from); err != nil {
		// 目标副本已完整写入，必须保留；回滚删除目标会在源被部分删除时造成数据丢失。
		return &sshSFTPPartialError{Err: fmt.Errorf("已复制到目标，但清理源路径失败: %w", err)}
	}
	return nil
}

// sshSFTPRemovePathTask 递归删除路径，支持取消与进度上报；符号链接只删除链接本身。
func sshSFTPRemovePathTask(tctx *taskRunContext, sftpClient *sftp.Client, target string) error {
	if err := tctx.ThrowIfAborted(); err != nil {
		return err
	}
	target = sshSFTPNormalizePath(target)
	info, err := sftpClient.Lstat(target)
	if err != nil {
		return sshSFTPTaskError(tctx, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		if err := sftpClient.Remove(target); err != nil {
			return sshSFTPTaskError(tctx, err)
		}
		tctx.Add(taskProgressAdd{Files: 1, Bytes: info.Size()})
		return nil
	}
	entries, err := sftpClient.ReadDir(target)
	if err != nil {
		return sshSFTPTaskError(tctx, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == "." || name == ".." {
			continue
		}
		if err := sshSFTPRemovePathTask(tctx, sftpClient, sshSFTPJoinPath(target, name)); err != nil {
			return err
		}
	}
	if err := tctx.ThrowIfAborted(); err != nil {
		return err
	}
	if err := sftpClient.RemoveDirectory(target); err != nil {
		return sshSFTPTaskError(tctx, err)
	}
	return nil
}

func sshSFTPChmodTree(tctx *taskRunContext, sftpClient *sftp.Client, target string, mode os.FileMode, recursive bool) error {
	if err := tctx.ThrowIfAborted(); err != nil {
		return err
	}
	target = sshSFTPNormalizePath(target)
	info, err := sftpClient.Lstat(target)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	if recursive && info.IsDir() {
		entries, err := sftpClient.ReadDir(target)
		if err != nil {
			return sshSFTPTaskError(tctx, err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if name == "." || name == ".." {
				continue
			}
			if err := sshSFTPChmodTree(tctx, sftpClient, sshSFTPJoinPath(target, name), mode, true); err != nil {
				return err
			}
		}
	}
	if err := sftpClient.Chmod(target, mode); err != nil {
		return sshSFTPTaskError(tctx, err)
	}
	tctx.Add(taskProgressAdd{Items: 1, Files: 1})
	return nil
}

func sshSFTPChownTree(tctx *taskRunContext, sftpClient *sftp.Client, target string, uid, gid int, recursive bool) error {
	if err := tctx.ThrowIfAborted(); err != nil {
		return err
	}
	target = sshSFTPNormalizePath(target)
	info, err := sftpClient.Lstat(target)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	if recursive && info.IsDir() {
		entries, err := sftpClient.ReadDir(target)
		if err != nil {
			return sshSFTPTaskError(tctx, err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if name == "." || name == ".." {
				continue
			}
			if err := sshSFTPChownTree(tctx, sftpClient, sshSFTPJoinPath(target, name), uid, gid, true); err != nil {
				return err
			}
		}
	}
	if err := sftpClient.Chown(target, uid, gid); err != nil {
		return sshSFTPTaskError(tctx, err)
	}
	tctx.Add(taskProgressAdd{Items: 1, Files: 1})
	return nil
}

/* ------------------------------- 任务执行器 ------------------------------- */

func (s *serverState) sshSFTPDeleteTask(userID, sessionID string, paths []string, tctx *taskRunContext) (map[string]any, error) {
	sess, mgr, err := s.sshSFTPTaskSession(userID, sessionID)
	if err != nil {
		return nil, err
	}
	defer mgr.endActivity(sess)

	for _, raw := range paths {
		if sshSFTPNormalizePath(raw) == "/" {
			return nil, apperr.BadRequest("不能删除根目录")
		}
	}
	targets := sshSFTPNormalizeBatchPaths(paths)
	total := int64(len(targets))
	tctx.Set(taskProgressUpdate{ItemsTotal: &total, Detail: taskStrPtr("正在删除")})
	removed := make([]string, 0, len(targets))
	result := func() map[string]any { return map[string]any{"removed": removed} }
	for _, target := range targets {
		if err := tctx.ThrowIfAborted(); err != nil {
			return result(), err
		}
		if err := sshSFTPRemovePathTask(tctx, sess.sftp, target); err != nil {
			return result(), err
		}
		removed = append(removed, target)
		tctx.Add(taskProgressAdd{Items: 1, Detail: taskStrPtr("已删除 " + path.Base(target))})
	}
	return result(), nil
}

func (s *serverState) sshSFTPMoveTask(userID, sessionID string, paths []string, targetDir, conflict string, tctx *taskRunContext) (map[string]any, error) {
	sess, mgr, err := s.sshSFTPTaskSession(userID, sessionID)
	if err != nil {
		return nil, err
	}
	defer mgr.endActivity(sess)

	dir := sshSFTPNormalizePath(targetDir)
	dirInfo, err := sess.sftp.Stat(dir)
	if err != nil {
		return nil, err
	}
	if !dirInfo.IsDir() {
		return nil, apperr.BadRequest("目标不是目录")
	}
	for _, raw := range paths {
		if sshSFTPNormalizePath(raw) == "/" {
			return nil, apperr.BadRequest("不能移动根目录")
		}
	}
	moved := make([]string, 0, len(paths))
	result := func() map[string]any { return map[string]any{"moved": moved} }
	for _, from := range sshSFTPNormalizeBatchPaths(paths) {
		if err := tctx.ThrowIfAborted(); err != nil {
			return result(), err
		}
		if from == "/" {
			return result(), apperr.BadRequest("不能移动根目录")
		}
		sourceInfo, err := sess.sftp.Lstat(from)
		if err != nil {
			return result(), err
		}
		name := path.Base(from)
		if name == "" || name == "." || name == "/" {
			return result(), apperr.BadRequest("无效的源路径")
		}
		if sshSFTPPathSame(sess.sftp, sshSFTPJoinPath(dir, name), from) {
			continue
		}
		isRealDir := sourceInfo.IsDir() && sourceInfo.Mode()&os.ModeSymlink == 0
		if isRealDir && sshSFTPPathContains(sess.sftp, from, dir) {
			return result(), apperr.BadRequest("不能把目录移动到自身或其子目录")
		}
		target, finalName, _, err := sshSFTPTransferTarget(sess.sftp, from, sourceInfo, dir, name, conflict)
		if err != nil {
			return result(), err
		}
		if err := sshSFTPWithOverwrite(sess.sftp, target, func() error {
			return sshSFTPMovePathTask(tctx, sess.sftp, from, target)
		}); err != nil {
			return result(), err
		}
		moved = append(moved, target)
		tctx.Add(taskProgressAdd{Items: 1, Detail: taskStrPtr("已移动 " + finalName)})
	}
	return result(), nil
}

func (s *serverState) sshSFTPCopyTask(userID, sessionID string, paths []string, targetDir, conflict string, tctx *taskRunContext) (map[string]any, error) {
	sess, mgr, err := s.sshSFTPTaskSession(userID, sessionID)
	if err != nil {
		return nil, err
	}
	defer mgr.endActivity(sess)

	dir := sshSFTPNormalizePath(targetDir)
	dirInfo, err := sess.sftp.Stat(dir)
	if err != nil {
		return nil, err
	}
	if !dirInfo.IsDir() {
		return nil, apperr.BadRequest("目标不是目录")
	}
	for _, raw := range paths {
		if sshSFTPNormalizePath(raw) == "/" {
			return nil, apperr.BadRequest("不能复制根目录")
		}
	}
	copied := make([]string, 0, len(paths))
	result := func() map[string]any { return map[string]any{"copied": copied} }
	for _, from := range sshSFTPNormalizeBatchPaths(paths) {
		if err := tctx.ThrowIfAborted(); err != nil {
			return result(), err
		}
		if from == "/" {
			return result(), apperr.BadRequest("不能复制根目录")
		}
		sourceInfo, err := sess.sftp.Lstat(from)
		if err != nil {
			return result(), err
		}
		name := path.Base(from)
		if name == "" || name == "." || name == "/" {
			return result(), apperr.BadRequest("无效的源路径")
		}
		if sshSFTPPathSame(sess.sftp, sshSFTPJoinPath(dir, name), from) && conflict != "rename" {
			return result(), apperr.BadRequest("源路径和目标路径相同")
		}
		isRealDir := sourceInfo.IsDir() && sourceInfo.Mode()&os.ModeSymlink == 0
		if isRealDir && sshSFTPPathContains(sess.sftp, from, dir) {
			return result(), apperr.BadRequest("不能把目录复制到自身或其子目录")
		}
		target, finalName, _, err := sshSFTPTransferTarget(sess.sftp, from, sourceInfo, dir, name, conflict)
		if err != nil {
			return result(), err
		}
		tctx.Set(taskProgressUpdate{Detail: taskStrPtr("正在复制 " + finalName)})
		copyErr := sshSFTPWithOverwrite(sess.sftp, target, func() error {
			err := sshSFTPCopyPathTask(tctx, sess.sftp, from, target)
			if err != nil {
				_ = sshSFTPRemovePath(sess.sftp, target)
			}
			return err
		})
		if copyErr != nil {
			return result(), copyErr
		}
		copied = append(copied, target)
		tctx.Add(taskProgressAdd{Items: 1})
	}
	return result(), nil
}

func (s *serverState) sshSFTPModeTask(userID, sessionID string, paths []string, mode os.FileMode, recursive bool, tctx *taskRunContext) (map[string]any, error) {
	sess, mgr, err := s.sshSFTPTaskSession(userID, sessionID)
	if err != nil {
		return nil, err
	}
	defer mgr.endActivity(sess)

	done := make([]string, 0, len(paths))
	for _, target := range sshSFTPNormalizeBatchPaths(paths) {
		if err := tctx.ThrowIfAborted(); err != nil {
			return map[string]any{"paths": done}, err
		}
		if target == "/" {
			return nil, apperr.Forbidden("不能修改根目录权限")
		}
		if err := sshSFTPChmodTree(tctx, sess.sftp, target, mode, recursive); err != nil {
			return map[string]any{"paths": done}, err
		}
		done = append(done, target)
	}
	return map[string]any{"paths": done}, nil
}

func (s *serverState) sshSFTPChownTask(userID, sessionID string, paths []string, uid, gid int, recursive bool, tctx *taskRunContext) (map[string]any, error) {
	sess, mgr, err := s.sshSFTPTaskSession(userID, sessionID)
	if err != nil {
		return nil, err
	}
	defer mgr.endActivity(sess)

	done := make([]string, 0, len(paths))
	for _, target := range sshSFTPNormalizeBatchPaths(paths) {
		if err := tctx.ThrowIfAborted(); err != nil {
			return map[string]any{"paths": done}, err
		}
		if target == "/" {
			return nil, apperr.Forbidden("不能修改根目录所属用户")
		}
		if err := sshSFTPChownTree(tctx, sess.sftp, target, uid, gid, recursive); err != nil {
			return map[string]any{"paths": done}, err
		}
		done = append(done, target)
	}
	return map[string]any{"paths": done}, nil
}
