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
		// 复用旧正文时刷新 mtime，避免带宽容期的自动清理误删刚被引用的文件。
		now := time.Now()
		_ = os.Chtimes(target, now, now)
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
// 自动清理传入宽限期避开并发写入窗口；手动清理传入 0 立即清理。
// 目录扫描先在锁外完成，只有读取数据库引用和实际删除时持有写锁，避免长时间阻塞文件读写。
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
	if grace < 0 {
		grace = 0
	}
	cutoff := time.Now().Add(-grace)

	type candidate struct {
		path  string
		base  string
		draft bool
	}
	candidates := make([]candidate, 0)
	collectDir := func(root string, draft bool) error {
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
			info, err := entry.Info()
			if err != nil || info.ModTime().After(cutoff) {
				return nil
			}
			candidates = append(candidates, candidate{
				path: current, base: filepath.Base(current), draft: draft,
			})
			return nil
		})
	}
	if err := collectDir(s.paths.FileRevisionsDir, false); err != nil {
		return stats, err
	}
	if err := collectDir(s.paths.FileDraftsDir, true); err != nil {
		return stats, err
	}
	if len(candidates) == 0 {
		return stats, nil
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

	for _, item := range candidates {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		if item.draft {
			if _, ok := draftKeys[item.base]; ok {
				continue
			}
		} else if _, ok := revisionHashes[item.base]; ok {
			continue
		}
		info, err := os.Stat(item.path)
		if err != nil || info.IsDir() || info.ModTime().After(cutoff) {
			continue
		}
		if err := os.Remove(item.path); err != nil {
			continue
		}
		if item.draft {
			stats.DraftFiles++
		} else {
			stats.RevisionFiles++
		}
		stats.Bytes += info.Size()
		if onRemove != nil {
			onRemove(item.draft, info.Size())
		}
	}
	return stats, nil
}
