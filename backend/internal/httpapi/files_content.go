package httpapi

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

const (
	fileRevisionMaxCount        = 20
	fileRevisionMaxBytesPerFile = int64(100 * 1024 * 1024)
	fileRevisionMaxBytesPerUser = int64(500 * 1024 * 1024)
	fileContentGCGrace          = time.Hour
	fileDraftContentDirPerm     = 0o700
	fileDraftContentFilePerm    = 0o600
)

// 草稿固定按“用户 + 路径”映射到一个文件，自动保存时原子覆盖，避免频繁产生垃圾文件。
func fileDraftContentKey(userID, path string) string {
	return library.FullHashBuffer([]byte(userID + "\x00" + path))
}

func (s *serverState) fileDraftContentPath(key string) string {
	return filepath.Join(s.paths.FileDraftsDir, key)
}

func (s *serverState) fileRevisionContentPath(hash string) (string, error) {
	if !library.IsBlobHash(hash) {
		return "", apperr.BadRequest("文件版本校验信息不正确")
	}
	return filepath.Join(s.paths.FileRevisionsDir, hash[:2], hash), nil
}

// fileContentWriteAtomic 先写同目录临时文件再改名，确保读取方看到完整内容。
func fileContentWriteAtomic(target string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(target), fileDraftContentDirPerm); err != nil {
		return err
	}
	tmp := target + ".tmp-" + id.New()
	if err := os.WriteFile(tmp, data, fileDraftContentFilePerm); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		// Windows 上覆盖已存在目标时 rename 可能失败，移除后重试一次。
		if removeErr := os.Remove(target); removeErr == nil {
			if retryErr := os.Rename(tmp, target); retryErr == nil {
				return nil
			}
		}
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// fileRevisionWriteBlob 按内容哈希落盘；相同内容已存在时直接复用。
func (s *serverState) fileRevisionWriteBlob(hash string, data []byte) error {
	target, err := s.fileRevisionContentPath(hash)
	if err != nil {
		return err
	}
	if info, statErr := os.Stat(target); statErr == nil && !info.IsDir() && info.Size() == int64(len(data)) {
		return nil
	}
	if err := fileContentWriteAtomic(target, data); err != nil {
		// 并发写入同一内容时目标可能已被另一方放置，内容寻址下可直接复用。
		if info, statErr := os.Stat(target); statErr == nil && !info.IsDir() && info.Size() == int64(len(data)) {
			return nil
		}
		return err
	}
	return nil
}

func (s *serverState) fileDraftReadContent(key string) ([]byte, error) {
	target := s.fileDraftContentPath(key)
	data, err := os.ReadFile(target)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

func (s *serverState) fileRevisionReadBlob(hash string) ([]byte, error) {
	target, err := s.fileRevisionContentPath(hash)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(target)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, apperr.NotFound("历史版本内容不存在")
	}
	return data, err
}

// fileContentCleanupOrphans 删除超过宽限期且数据库已无引用的草稿/历史正文文件。
// 宽限期用于避开“正文已落盘、元数据尚未提交”的并发窗口。
func (s *serverState) fileContentCleanupOrphans(ctx context.Context, grace time.Duration) (int, error) {
	if s == nil || s.db == nil || s.db.SQL == nil {
		return 0, nil
	}
	revisionHashes := map[string]struct{}{}
	rows, err := s.db.SQL.QueryContext(ctx, `SELECT DISTINCT hash FROM file_revision`)
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			_ = rows.Close()
			return 0, err
		}
		revisionHashes[hash] = struct{}{}
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}

	draftKeys := map[string]struct{}{}
	rows, err = s.db.SQL.QueryContext(ctx, `SELECT user_id, path FROM file_draft`)
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		var userID, path string
		if err := rows.Scan(&userID, &path); err != nil {
			_ = rows.Close()
			return 0, err
		}
		draftKeys[fileDraftContentKey(userID, path)] = struct{}{}
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}

	cutoff := time.Now().Add(-grace)
	removed := 0
	cleanupDir := func(root string, keep map[string]struct{}) int {
		count := 0
		_ = filepath.WalkDir(root, func(current string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			if ctx != nil && ctx.Err() != nil {
				return ctx.Err()
			}
			if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				return nil
			}
			if _, ok := keep[filepath.Base(current)]; ok {
				return nil
			}
			info, err := entry.Info()
			if err != nil || info.ModTime().After(cutoff) {
				return nil
			}
			if err := os.Remove(current); err == nil {
				count++
			}
			return nil
		})
		return count
	}
	removed += cleanupDir(s.paths.FileRevisionsDir, revisionHashes)
	removed += cleanupDir(s.paths.FileDraftsDir, draftKeys)
	return removed, nil
}
