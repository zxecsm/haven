package httpapi

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/zxecsm/haven/backend/internal/utils/id"
)

var errFileExists = errors.New("目标已存在")

func fileIsExistsErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrExist) || os.IsExist(err) || errors.Is(err, errFileExists) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "file exists") || strings.Contains(msg, "already exists") ||
		strings.Contains(msg, "已存在")
}

func fileIsCrossDevice(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "cross-device") || strings.Contains(msg, "exdev") ||
		strings.Contains(msg, "not same device") || strings.Contains(msg, "different disk") ||
		strings.Contains(msg, "invalid cross-device")
}

func fileMovePath(source, target string, copyFn func(string, string) error) error {
	if err := os.Rename(source, target); err == nil {
		return nil
	} else if !fileIsCrossDevice(err) {
		return err
	}
	if copyFn == nil {
		copyFn = func(from, to string) error {
			return fileCopyPath(from, to, nil, "", false)
		}
	}
	if err := copyFn(source, target); err != nil {
		_ = os.RemoveAll(target)
		return err
	}
	return os.RemoveAll(source)
}

func fileMoveFileExclusive(source, target string, copyFn func(string, string) error) error {
	placed := false
	err := os.Link(source, target)
	if err == nil {
		placed = true
	} else if fileIsExistsErr(err) {
		return errFileExists
	} else {
		if copyFn != nil {
			if err := copyFn(source, target); err != nil {
				if fileIsExistsErr(err) {
					return errFileExists
				}
				return err
			}
			placed = true
		} else {
			src, err := os.Open(source)
			if err != nil {
				return err
			}
			dst, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
			if err != nil {
				_ = src.Close()
				if fileIsExistsErr(err) {
					return errFileExists
				}
				return err
			}
			_, copyErr := io.Copy(dst, src)
			closeErr := dst.Close()
			_ = src.Close()
			if copyErr != nil {
				_ = os.Remove(target)
				return copyErr
			}
			if closeErr != nil {
				_ = os.Remove(target)
				return closeErr
			}
			placed = true
		}
	}
	if placed {
		if err := os.Remove(source); err != nil {
			return err
		}
	}
	return nil
}

func fileCreateEntryLink(target, targetAbs string) error {
	if err := os.Symlink(target, targetAbs); err == nil {
		return nil
	} else if fileIsExistsErr(err) {
		return errFileExists
	}
	if _, err := os.Lstat(targetAbs); err == nil {
		return errFileExists
	}
	// 没有创建符号链接的权限（Windows 普通用户、FAT/SMB 等）时降级为普通文件，
	// 内容写入链接目标路径文本，保证复制/移动目录仍能完成（对齐旧实现）。
	// 不再通过 cmd.exe 拼接路径，避免命令注入风险。
	if err := os.WriteFile(targetAbs, []byte(target), 0o644); err != nil {
		if fileIsExistsErr(err) {
			return errFileExists
		}
		return err
	}
	return nil
}

func fileCopyPath(sourceAbs, targetAbs string, ctx *taskRunContext, detail string, exclusive bool) error {
	if err := ctx.ThrowIfAborted(); err != nil {
		return err
	}
	info, err := os.Lstat(sourceAbs)
	if err != nil {
		return err
	}
	if fileInfoIsSymlink(info) {
		target, err := os.Readlink(sourceAbs)
		if err != nil || target == "" {
			return nil
		}
		if err := fileCreateEntryLink(target, targetAbs); err != nil {
			return err
		}
		ctx.Add(taskProgressAdd{Files: 1, Detail: taskStrPtr(detail)})
		return nil
	}
	if info.IsDir() {
		if err := os.MkdirAll(targetAbs, 0o755); err != nil {
			return err
		}
		entries, err := os.ReadDir(sourceAbs)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := ctx.ThrowIfAborted(); err != nil {
				return err
			}
			childDetail := detail + "/" + entry.Name()
			if err := fileCopyPath(filepath.Join(sourceAbs, entry.Name()), filepath.Join(targetAbs, entry.Name()), ctx, childDetail, exclusive); err != nil {
				return err
			}
		}
		return nil
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	src, err := os.Open(sourceAbs)
	if err != nil {
		return err
	}
	defer src.Close()
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if exclusive {
		flags = os.O_WRONLY | os.O_CREATE | os.O_EXCL
	}
	dst, err := os.OpenFile(targetAbs, flags, 0o644)
	if err != nil {
		if exclusive && fileIsExistsErr(err) {
			return errFileExists
		}
		return err
	}
	buf := make([]byte, 1024*1024)
	for {
		if err := ctx.ThrowIfAborted(); err != nil {
			_ = dst.Close()
			_ = os.Remove(targetAbs)
			return err
		}
		n, readErr := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				_ = dst.Close()
				_ = os.Remove(targetAbs)
				return werr
			}
			ctx.Add(taskProgressAdd{Bytes: int64(n), Detail: taskStrPtr(detail)})
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			_ = dst.Close()
			_ = os.Remove(targetAbs)
			return readErr
		}
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(targetAbs)
		return err
	}
	ctx.Add(taskProgressAdd{Files: 1, Detail: taskStrPtr(detail)})
	return nil
}

// fileTempDir 返回用户专属的内部临时目录（位于 .haven/uploads 下），
// 用于压缩、离线下载、秒传复制等中间产物，避免污染用户可见目录。
func (s *serverState) fileTempDir(userID string) (string, error) {
	dir, err := s.uploadUserDir(userID)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

func (s *serverState) fileNewTempPath(userID, kind string) (string, error) {
	dir, err := s.fileTempDir(userID)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "file-"+kind+"-"+id.New()+".tmp"), nil
}

func (s *serverState) fileAtomicWrite(userID, abs, content string) error {
	_ = userID
	// 临时文件放在目标同目录，保证同文件系统原子 rename；权限沿用原文件或 0644。
	mode := os.FileMode(0o644)
	if info, err := os.Stat(abs); err == nil {
		mode = info.Mode().Perm()
	}
	tmp := filepath.Join(filepath.Dir(abs), ".haven-write-"+id.New()+".tmp")
	if err := os.WriteFile(tmp, []byte(content), mode); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, abs); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (s *serverState) fileWithOverwrite(userID, targetAbs string, action func() error) error {
	_ = userID
	// 覆盖备份放在目标同目录，保证同文件系统 rename 原子性并支持跨挂载点场景。
	backupAbs := filepath.Join(filepath.Dir(targetAbs), ".haven-ow-"+id.New())
	if err := os.Rename(targetAbs, backupAbs); err != nil {
		return err
	}
	if err := action(); err != nil {
		_ = os.RemoveAll(targetAbs)
		_ = os.Rename(backupAbs, targetAbs)
		return err
	}
	_ = os.RemoveAll(backupAbs)
	return nil
}
