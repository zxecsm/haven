package library

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

const libraryGraceMs int64 = 10 * 60 * 1000

// libraryMaintenanceMu 让文件库清理/清空临时目录串行执行。
var libraryMaintenanceMu sync.Mutex

// CleanupHooks 是任务进度回调（与 httpapi 任务上下文解耦）。
type CleanupHooks struct {
	SetDetail      func(detail string)
	Add            func(files, bytes, items int64, detail string)
	ThrowIfAborted func() error
}

func (h *CleanupHooks) setDetail(detail string) {
	if h != nil && h.SetDetail != nil {
		h.SetDetail(detail)
	}
}

func (h *CleanupHooks) add(files, bytes, items int64, detail string) {
	if h != nil && h.Add != nil {
		h.Add(files, bytes, items, detail)
	}
}

func (h *CleanupHooks) checkAbort(ctx context.Context) error {
	if h != nil && h.ThrowIfAborted != nil {
		if err := h.ThrowIfAborted(); err != nil {
			return err
		}
	}
	if ctx != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
	}
	return nil
}

// LibraryTrashCleanupResult 是清空文件库临时目录的结果。
type LibraryTrashCleanupResult struct {
	RemovedDirs  int64 `json:"removedDirs"`
	RemovedFiles int64 `json:"removedFiles"`
	FreedBytes   int64 `json:"freedBytes"`
}

// LibrarySweepResult 是手动清理文件库的结果。
type LibrarySweepResult struct {
	RemovedRefs     int64  `json:"removedRefs"`
	RemovedChatRefs int64  `json:"removedChatRefs"`
	RemovedBlobs    int64  `json:"removedBlobs"`
	MovedBytes      int64  `json:"movedBytes"`
	OrphanFiles     int64  `json:"orphanFiles"`
	MissingFiles    int64  `json:"missingFiles"`
	RemovedDirs     int64  `json:"removedDirs"`
	TrashDir        string `json:"trashDir"`
}

// OrphanRefCleanupResult 是失效引用清理结果。
type OrphanRefCleanupResult struct {
	RemovedRefs     int64 `json:"removedRefs"`
	RemovedChatRefs int64 `json:"removedChatRefs"`
}

// ReclaimableStats 是可回收无引用 blob 的统计。
type ReclaimableStats struct {
	Blobs int64 `json:"blobs"`
	Bytes int64 `json:"bytes"`
}

// CleanupOrphanRefs 清理失效引用：只删除 library_ref 行，不碰磁盘文件。
func (s *Service) CleanupOrphanRefs(ctx context.Context, hooks *CleanupHooks) (OrphanRefCleanupResult, error) {
	return s.cleanupOrphanRefs(ctx, hooks)
}

func (s *Service) cleanupOrphanRefs(ctx context.Context, hooks *CleanupHooks) (OrphanRefCleanupResult, error) {
	result := OrphanRefCleanupResult{}
	now := timeutil.NowMs()
	for _, rule := range OrphanRefRules {
		if err := hooks.checkAbort(ctx); err != nil {
			return result, err
		}
		grace := rule.GraceMs
		if grace <= 0 {
			grace = libraryGraceMs
		}
		hooks.setDetail("检查 " + rule.Type + " 引用")
		res, err := s.DB.SQL.ExecContext(ctx,
			"DELETE FROM library_ref WHERE "+rule.Where+" AND created_at < ?", now-grace)
		if err != nil {
			return result, err
		}
		removed, _ := res.RowsAffected()
		result.RemovedRefs += removed
		if rule.Type == "chat" {
			result.RemovedChatRefs += removed
		}
		if removed > 0 {
			hooks.add(0, 0, removed, "已清理 "+rule.Type+" 失效引用")
		}
	}
	return result, nil
}

// ReclaimableStats 统计当前可回收的无引用 blob（不删除任何内容）。
func (s *Service) ReclaimableStats() (ReclaimableStats, error) {
	return s.ReclaimableStatsContext(context.Background())
}

// ReclaimableStatsContext 是带 context 的可回收统计。
func (s *Service) ReclaimableStatsContext(ctx context.Context) (ReclaimableStats, error) {
	result := ReclaimableStats{}
	graceCutoff := timeutil.NowMs() - libraryGraceMs
	inUseSQL := strings.ReplaceAll(BlobInUseSQL, "?", "b.hash")
	query := `SELECT COUNT(*) AS blobs, COALESCE(SUM(b.size), 0) AS bytes
		FROM library_blob b
		WHERE b.created_at < ?
		  AND NOT EXISTS (SELECT 1 FROM library_ref r WHERE r.blob_hash = b.hash)
		  AND NOT EXISTS (` + inUseSQL + `)`
	if err := s.DB.SQL.QueryRowContext(ctx, query, graceCutoff).Scan(&result.Blobs, &result.Bytes); err != nil {
		return result, err
	}
	return result, nil
}

func (s *Service) moveToQuarantine(source, relativePath, runDir string) bool {
	target := filepath.Join(runDir, relativePath)
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return false
	}
	if err := movePath(source, target); err != nil {
		return false
	}
	return true
}

func (s *Service) pruneEmptyDirs(dir string, cutoff int64) (bool, int64) {
	root := filepath.Clean(s.Paths.BlobsDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !os.IsNotExist(err) {
			return true, 0
		}
		return true, 0
	}
	empty := true
	var removed int64
	for _, entry := range entries {
		abs := filepath.Join(dir, entry.Name())
		if !entry.IsDir() {
			empty = false
			continue
		}
		info, lstatErr := os.Lstat(abs)
		if lstatErr != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			empty = false
			continue
		}
		childEmpty, childRemoved := s.pruneEmptyDirs(abs, cutoff)
		removed += childRemoved
		if !childEmpty {
			empty = false
		}
	}
	if !empty || filepath.Clean(dir) == root {
		return empty, removed
	}
	info, statErr := os.Stat(dir)
	if statErr != nil || info.ModTime().UnixMilli() >= cutoff {
		return true, removed
	}
	if err := os.Remove(dir); err == nil {
		return true, removed + 1
	}
	return true, removed
}

// SweepLibrary 手动清理文件库：失效引用、无引用 blob、孤儿文件、空目录。
func (s *Service) SweepLibrary(ctx context.Context, hooks *CleanupHooks) (LibrarySweepResult, error) {
	libraryMaintenanceMu.Lock()
	defer libraryMaintenanceMu.Unlock()
	return s.sweepLibraryUnlocked(ctx, hooks)
}

// reconcileQuarantineLocked 把仍存在于 library_blob 但磁盘文件缺失的隔离文件恢复回文件库，
// 用于修复“移动到隔离区后进程崩溃/删行失败”的窗口。
func (s *Service) reconcileQuarantineLocked(ctx context.Context) {
	root := s.Paths.TrashLibraryDir
	if root == "" {
		return
	}
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if entry.IsDir() || !entry.Type().IsRegular() {
			return nil
		}
		hash := entry.Name()
		if !IsBlobHash(hash) {
			return nil
		}
		var one int
		err := s.DB.SQL.QueryRowContext(context.Background(),
			"SELECT 1 FROM library_blob WHERE hash = ?", hash).Scan(&one)
		if err != nil {
			return nil
		}
		target, pathErr := s.BlobPath(hash)
		if pathErr != nil || blobFileExists(target) {
			return nil
		}
		_ = os.MkdirAll(filepath.Dir(target), 0o700)
		_ = movePath(path, target)
		return nil
	})
}

// ReconcileLibraryTrash 供后台维护调用：恢复误留在隔离区但仍有 blob 行的文件。
func (s *Service) ReconcileLibraryTrash(ctx context.Context) {
	libraryMaintenanceMu.Lock()
	defer libraryMaintenanceMu.Unlock()
	s.reconcileQuarantineLocked(ctx)
}

func (s *Service) sweepLibraryUnlocked(ctx context.Context, hooks *CleanupHooks) (result LibrarySweepResult, err error) {
	result = LibrarySweepResult{}
	trashDir := ""
	defer func() {
		result.TrashDir = trashDir
	}()
	runDir := func() string {
		if trashDir == "" {
			trashDir = filepath.Join(s.Paths.TrashLibraryDir, id.New())
		}
		return trashDir
	}
	graceCutoff := timeutil.NowMs() - libraryGraceMs
	s.reconcileQuarantineLocked(ctx)

	orphanRefs, err := s.cleanupOrphanRefs(ctx, hooks)
	if err != nil {
		return result, err
	}
	result.RemovedRefs = orphanRefs.RemovedRefs
	result.RemovedChatRefs = orphanRefs.RemovedChatRefs

	type zeroBlob struct {
		hash string
		size int64
	}
	rows, err := s.DB.SQL.QueryContext(ctx,
		`SELECT hash, size FROM library_blob b
		 WHERE b.created_at < ?
		   AND NOT EXISTS (SELECT 1 FROM library_ref r WHERE r.blob_hash = b.hash)`,
		graceCutoff)
	if err != nil {
		return result, err
	}
	var zero []zeroBlob
	for rows.Next() {
		var item zeroBlob
		if scanErr := rows.Scan(&item.hash, &item.size); scanErr != nil {
			_ = rows.Close()
			return result, scanErr
		}
		zero = append(zero, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return result, err
	}
	_ = rows.Close()

	for _, blob := range zero {
		if err := hooks.checkAbort(ctx); err != nil {
			return result, err
		}
		inUse, err := s.BlobInUse(ctx, blob.hash)
		if err != nil {
			return result, err
		}
		refs, err := s.refCount(ctx, blob.hash)
		if err != nil {
			return result, err
		}
		if inUse || refs > 0 {
			continue
		}
		hooks.setDetail("移动无引用文件 " + prefixShort(blob.hash))
		source, err := s.BlobPath(blob.hash)
		if err != nil {
			return result, err
		}
		relativePath, err := filepath.Rel(s.Paths.BlobsDir, source)
		if err != nil {
			return result, err
		}
		if !s.moveToQuarantine(source, relativePath, runDir()) {
			// 物理文件缺失时无法移入隔离区，若仍无引用则直接清理僵尸 blob 行。
			if _, statErr := os.Stat(source); errors.Is(statErr, os.ErrNotExist) {
				if removeErr := s.removeBlobRow(ctx, blob.hash); removeErr == nil {
					s.RemoveBlobThumbnails(blob.hash)
					result.RemovedBlobs++
					hooks.add(1, 0, 0, "已清理缺失文件的记录 "+prefixShort(blob.hash))
				}
			}
			continue
		}
		quarantinePath := filepath.Join(runDir(), relativePath)
		rollback := func() {
			_ = movePath(quarantinePath, source)
		}
		inUse, err = s.BlobInUse(ctx, blob.hash)
		if err != nil {
			rollback()
			return result, err
		}
		refs, err = s.refCount(ctx, blob.hash)
		if err != nil {
			rollback()
			return result, err
		}
		if inUse || refs > 0 {
			rollback()
			continue
		}
		if err := s.removeBlobRow(ctx, blob.hash); err != nil {
			rollback()
			if isForeignKeyErr(err) {
				continue
			}
			return result, err
		}
		s.RemoveBlobThumbnails(blob.hash)
		result.RemovedBlobs++
		result.MovedBytes += blob.size
		hooks.add(1, blob.size, 0, "已移入临时目录 "+prefixShort(blob.hash))
	}
	result.TrashDir = trashDir

	knownRows, err := s.DB.SQL.QueryContext(ctx, "SELECT hash FROM library_blob")
	if err != nil {
		return result, err
	}
	known := map[string]struct{}{}
	for knownRows.Next() {
		var hash string
		if scanErr := knownRows.Scan(&hash); scanErr != nil {
			_ = knownRows.Close()
			return result, scanErr
		}
		known[hash] = struct{}{}
	}
	if err := knownRows.Err(); err != nil {
		_ = knownRows.Close()
		return result, err
	}
	_ = knownRows.Close()

	onDisk := map[string]struct{}{}
	var walk func(dir string) error
	walk = func(dir string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		for _, entry := range entries {
			if err := hooks.checkAbort(ctx); err != nil {
				return err
			}
			abs := filepath.Join(dir, entry.Name())
			if entry.IsDir() {
				if err := walk(abs); err != nil {
					return err
				}
				continue
			}
			if !entry.Type().IsRegular() {
				continue
			}
			onDisk[entry.Name()] = struct{}{}
			if _, ok := known[entry.Name()]; ok {
				continue
			}
			info, statErr := os.Stat(abs)
			if statErr != nil || timeutil.NowMs()-info.ModTime().UnixMilli() < libraryGraceMs {
				continue
			}
			hooks.setDetail("移动孤儿文件 " + prefixShort(entry.Name()))
			relativePath, relErr := filepath.Rel(s.Paths.BlobsDir, abs)
			if relErr != nil {
				return relErr
			}
			if !s.moveToQuarantine(abs, relativePath, runDir()) {
				continue
			}
			result.OrphanFiles++
			result.MovedBytes += info.Size()
			hooks.add(1, info.Size(), 0, "已移入临时目录")
		}
		return nil
	}
	if err := walk(s.Paths.BlobsDir); err != nil {
		return result, err
	}
	for hash := range known {
		if _, ok := onDisk[hash]; !ok {
			result.MissingFiles++
		}
	}
	_, pruned := s.pruneEmptyDirs(s.Paths.BlobsDir, graceCutoff)
	result.RemovedDirs = pruned
	result.TrashDir = trashDir
	hooks.setDetail("清理完成")
	return result, nil
}

func prefixShort(hash string) string {
	if len(hash) > 12 {
		return hash[:12]
	}
	return hash
}

func isForeignKeyErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToUpper(err.Error())
	return strings.Contains(msg, "FOREIGN KEY") || strings.Contains(msg, "CONSTRAINT_FOREIGNKEY")
}

// deleteTree 后序遍历删除文件或目录，并统计文件数与字节数。
func deleteTree(ctx context.Context, hooks *CleanupHooks, root string) (int64, int64, error) {
	var files, bytes int64
	var walk func(path string) error
	walk = func(path string) error {
		if err := hooks.checkAbort(ctx); err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			entries, readErr := os.ReadDir(path)
			if readErr != nil {
				if os.IsNotExist(readErr) {
					return nil
				}
				return readErr
			}
			for _, entry := range entries {
				if err := walk(filepath.Join(path, entry.Name())); err != nil {
					return err
				}
			}
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
			return nil
		}
		files++
		if info.Mode()&os.ModeSymlink == 0 {
			bytes += info.Size()
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	err := walk(root)
	return files, bytes, err
}

// PruneLibraryTrash 删除超过指定时间的文件库清理临时运行目录。
func (s *Service) PruneLibraryTrash(olderThanMs int64) (int64, error) {
	libraryMaintenanceMu.Lock()
	defer libraryMaintenanceMu.Unlock()
	root := s.Paths.TrashLibraryDir
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	cutoff := timeutil.NowMs() - olderThanMs
	var removed int64
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil || info.ModTime().UnixMilli() >= cutoff {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, entry.Name())); err == nil {
			removed++
		}
	}
	return removed, nil
}

// EmptyLibraryTrash 彻底删除文件库清理临时目录。
func (s *Service) EmptyLibraryTrash(ctx context.Context, hooks *CleanupHooks) (LibraryTrashCleanupResult, error) {
	libraryMaintenanceMu.Lock()
	defer libraryMaintenanceMu.Unlock()
	return s.emptyLibraryTrashUnlocked(ctx, hooks)
}

func (s *Service) emptyLibraryTrashUnlocked(ctx context.Context, hooks *CleanupHooks) (LibraryTrashCleanupResult, error) {
	result := LibraryTrashCleanupResult{}
	root := s.Paths.TrashLibraryDir
	entries, err := os.ReadDir(root)
	if err != nil {
		if !os.IsNotExist(err) {
			return result, err
		}
		entries = nil
	}
	for _, entry := range entries {
		if err := hooks.checkAbort(ctx); err != nil {
			return result, err
		}
		abs := filepath.Join(root, entry.Name())
		hooks.setDetail("正在删除 " + entry.Name())
		files, bytes, delErr := deleteTree(ctx, hooks, abs)
		if delErr != nil {
			return result, delErr
		}
		result.RemovedFiles += files
		result.FreedBytes += bytes
		if entry.IsDir() {
			result.RemovedDirs++
		}
		hooks.add(0, 0, 1, "已删除 "+entry.Name())
	}
	_ = os.RemoveAll(root)
	hooks.setDetail("临时目录已清空")
	return result, nil
}

// ThumbnailScope 是缩略图清理范围。
type ThumbnailScope string

const (
	ThumbnailScopeImageHost  ThumbnailScope = "image-host"
	ThumbnailScopeChat       ThumbnailScope = "chat"
	ThumbnailScopeMusic      ThumbnailScope = "music"
	ThumbnailScopeWallpapers ThumbnailScope = "wallpapers"
	ThumbnailScopeAvatars    ThumbnailScope = "avatars"
	ThumbnailScopeFiles      ThumbnailScope = "files"
)

// ThumbnailScopes 是所有允许的缩略图清理范围（顺序固定）。
var ThumbnailScopes = []ThumbnailScope{
	ThumbnailScopeImageHost, ThumbnailScopeChat, ThumbnailScopeMusic,
	ThumbnailScopeWallpapers, ThumbnailScopeAvatars, ThumbnailScopeFiles,
}

var thumbnailCacheDirs = map[string]bool{
	string(ThumbnailScopeImageHost):  true,
	string(ThumbnailScopeChat):       true,
	string(ThumbnailScopeMusic):      true,
	string(ThumbnailScopeWallpapers): true,
	string(ThumbnailScopeAvatars):    true,
}

var thumbnailScopeLabel = map[ThumbnailScope]string{
	ThumbnailScopeImageHost:  "图床",
	ThumbnailScopeChat:       "聊天",
	ThumbnailScopeMusic:      "音乐",
	ThumbnailScopeWallpapers: "壁纸",
	ThumbnailScopeAvatars:    "头像",
	ThumbnailScopeFiles:      "文件管理器",
}

// ThumbnailScopeResult 是单个范围的缩略图清理结果。
type ThumbnailScopeResult struct {
	Scope        ThumbnailScope `json:"scope"`
	RemovedFiles int64          `json:"removedFiles"`
	FreedBytes   int64          `json:"freedBytes"`
}

// ThumbnailCleanupResult 是缩略图清理任务结果。
type ThumbnailCleanupResult struct {
	RemovedFiles int64                  `json:"removedFiles"`
	FreedBytes   int64                  `json:"freedBytes"`
	Scopes       []ThumbnailScopeResult `json:"scopes"`
}

func (s *Service) userThumbnailDirs() []string {
	entries, err := os.ReadDir(s.Paths.ThumbnailsDir)
	if err != nil {
		return nil
	}
	dirs := make([]string, 0)
	for _, entry := range entries {
		if entry.IsDir() && !thumbnailCacheDirs[entry.Name()] {
			dirs = append(dirs, filepath.Join(s.Paths.ThumbnailsDir, entry.Name()))
		}
	}
	return dirs
}

// CleanupThumbnails 直接删除指定范围的缩略图缓存，不做有效性判断。
func (s *Service) CleanupThumbnails(ctx context.Context, scopes []ThumbnailScope, hooks *CleanupHooks) (ThumbnailCleanupResult, error) {
	libraryMaintenanceMu.Lock()
	defer libraryMaintenanceMu.Unlock()
	return s.cleanupThumbnailsLocked(ctx, scopes, hooks)
}

func (s *Service) cleanupThumbnailsLocked(ctx context.Context, scopes []ThumbnailScope, hooks *CleanupHooks) (ThumbnailCleanupResult, error) {
	result := ThumbnailCleanupResult{Scopes: make([]ThumbnailScopeResult, 0, len(scopes))}
	for _, scope := range scopes {
		if err := hooks.checkAbort(ctx); err != nil {
			return result, err
		}
		label := thumbnailScopeLabel[scope]
		if label == "" {
			label = string(scope)
		}
		hooks.setDetail("正在清理" + label + "缩略图")
		var targets []string
		if scope == ThumbnailScopeFiles {
			targets = s.userThumbnailDirs()
		} else {
			targets = []string{filepath.Join(s.Paths.ThumbnailsDir, string(scope))}
		}
		var files, bytes int64
		for _, target := range targets {
			if err := hooks.checkAbort(ctx); err != nil {
				return result, err
			}
			f, b, err := deleteTree(ctx, hooks, target)
			if err != nil {
				return result, err
			}
			files += f
			bytes += b
		}
		result.Scopes = append(result.Scopes, ThumbnailScopeResult{
			Scope:        scope,
			RemovedFiles: files,
			FreedBytes:   bytes,
		})
		result.RemovedFiles += files
		result.FreedBytes += bytes
		hooks.add(files, bytes, 0, fmt.Sprintf("%s：已删除 %d 个缩略图", label, files))
	}
	hooks.setDetail("缩略图清理完成")
	return result, nil
}

// ClearUserFileThumbnails 删除某个用户的文件管理器缩略图目录。
func (s *Service) ClearUserFileThumbnails(userID string) {
	libraryMaintenanceMu.Lock()
	defer libraryMaintenanceMu.Unlock()
	_ = os.RemoveAll(filepath.Join(s.Paths.ThumbnailsDir, userID))
}

// ClearUserAvatarThumbnails 删除某个用户的头像缩略图（含旧版本和临时文件）。
func (s *Service) ClearUserAvatarThumbnails(userID string) {
	libraryMaintenanceMu.Lock()
	defer libraryMaintenanceMu.Unlock()
	entries, err := os.ReadDir(s.Paths.AvatarsThumbDir)
	if err != nil {
		return
	}
	prefix := userID + "-"
	dotPrefix := "." + userID + "-"
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, prefix) || strings.HasPrefix(name, dotPrefix) {
			_ = os.RemoveAll(filepath.Join(s.Paths.AvatarsThumbDir, name))
		}
	}
}
