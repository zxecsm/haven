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

// fileContentCleanupStats 记录一次孤儿草稿/历史正文清理的结果。
type fileContentCleanupStats struct {
	DraftFiles    int64
	RevisionFiles int64
	Bytes         int64
}

func (r fileContentCleanupStats) Files() int64 {
	return r.DraftFiles + r.RevisionFiles
}

func (s *serverState) lockFileContentRead() func() {
	s.fileContentGate.RLock()
	return s.fileContentGate.RUnlock
}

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
// 自动清理传入宽限期避开并发写入窗口；手动清理会在持写锁后传入 0 立即清理。
func (s *serverState) fileContentCleanupOrphans(
	ctx context.Context,
	grace time.Duration,
	onRemove func(draft bool, size int64),
) (fileContentCleanupStats, error) {
	stats := fileContentCleanupStats{}
	if s == nil || s.db == nil || s.db.SQL == nil {
		return stats, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.fileContentGate.Lock()
	defer s.fileContentGate.Unlock()

	revisionHashes := map[string]struct{}{}
	rows, err := s.db.SQL.QueryContext(ctx, `SELECT DISTINCT hash FROM file_revision`)
	if err != nil {
		return stats, err
	}
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			_ = rows.Close()
			return stats, err
		}
		revisionHashes[hash] = struct{}{}
	}
	if err := rows.Close(); err != nil {
		return stats, err
	}
	if err := rows.Err(); err != nil {
		return stats, err
	}

	draftKeys := map[string]struct{}{}
	rows, err = s.db.SQL.QueryContext(ctx, `SELECT user_id, path FROM file_draft`)
	if err != nil {
		return stats, err
	}
	for rows.Next() {
		var userID, path string
		if err := rows.Scan(&userID, &path); err != nil {
			_ = rows.Close()
			return stats, err
		}
		draftKeys[fileDraftContentKey(userID, path)] = struct{}{}
	}
	if err := rows.Close(); err != nil {
		return stats, err
	}
	if err := rows.Err(); err != nil {
		return stats, err
	}

	cutoff := time.Now().Add(-grace)
	cleanupDir := func(root string, keep map[string]struct{}, draft bool) error {
		return filepath.WalkDir(root, func(current string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			if err := ctx.Err(); err != nil {
				return err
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
			if err := os.Remove(current); err != nil {
				return nil
			}
			if draft {
				stats.DraftFiles++
			} else {
				stats.RevisionFiles++
			}
			stats.Bytes += info.Size()
			if onRemove != nil {
				onRemove(draft, info.Size())
			}
			return nil
		})
	}
	if err := cleanupDir(s.paths.FileRevisionsDir, revisionHashes, false); err != nil {
		return stats, err
	}
	if err := cleanupDir(s.paths.FileDraftsDir, draftKeys, true); err != nil {
		return stats, err
	}
	return stats, nil
}
