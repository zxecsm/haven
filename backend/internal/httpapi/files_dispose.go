package httpapi

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/zxecsm/haven/backend/internal/utils/id"
)

/**
 * 删除流水线（对齐旧 dispose.ts）：
 * - 先隔离改名，让条目立刻从原位置消失
 * - 限时预扫描（2 万条 / 1.2 秒）决定能否给出准确百分比
 * - 后序遍历逐文件删除，软链接只删链接本身
 */

const (
	filePurgeDirName      = ".purge"
	fileScanMaxEntries    = 20000
	fileScanBudgetMs      = 1200
	fileDetailEvery       = 64
	fileUnlinkConcurrency = 8 // 语义保留，当前逐条执行
)

var (
	fileQuarantineMu sync.Mutex
	fileQuarantine   = map[string]bool{}
)

type fileScanBudget struct {
	Entries  int
	Deadline time.Time
}

func fileNewScanBudget() *fileScanBudget {
	return &fileScanBudget{Deadline: time.Now().Add(fileScanBudgetMs * time.Millisecond)}
}

type fileEntrySize struct {
	Files    int64
	Bytes    int64
	Complete bool
}

type fileDisposeFailure struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

type fileDisposeStats struct {
	Files  int64                `json:"files"`
	Bytes  int64                `json:"bytes"`
	Dirs   int64                `json:"dirs"`
	Failed []fileDisposeFailure `json:"failed"`
}

type fileDisposeResult struct {
	Measured bool
	Files    int64
	Bytes    int64
	Dirs     int64
	Failed   []fileDisposeFailure
}

type fileStagedEntry struct {
	Abs        string
	Original   string
	Label      string
	staged     bool
	releaseOne sync.Once
	release    func()
}

func fileQuarantineRoot(s *serverState, userID string) (string, error) {
	root, err := s.fileTrashRoot(userID)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, filePurgeDirName), nil
}

// fileStageForDelete 把待删除项改名为隔离区内的隐藏容器（<id>/item + <id>/meta），
// 目录、文件和符号链接都可恢复；跨文件系统等改名失败时退回原地删除。
func fileStageForDelete(s *serverState, userID, abs, label string) *fileStagedEntry {
	entry := &fileStagedEntry{Abs: abs, Original: abs, Label: label, release: func() {}}
	if _, err := os.Lstat(abs); err != nil {
		return entry
	}
	purgeRoot, err := fileQuarantineRoot(s, userID)
	if err != nil {
		return entry
	}
	if err := os.MkdirAll(purgeRoot, 0o700); err != nil {
		return entry
	}
	stageDir := filepath.Join(purgeRoot, id.New())
	if err := os.Mkdir(stageDir, 0o700); err != nil {
		return entry
	}
	item := filepath.Join(stageDir, "item")
	meta := filepath.Join(stageDir, "meta")
	if err := os.WriteFile(meta, []byte(abs), 0o600); err != nil {
		_ = os.RemoveAll(stageDir)
		return entry
	}
	if err := os.Rename(abs, item); err != nil {
		_ = os.RemoveAll(stageDir)
		return entry
	}
	now := time.Now()
	// 改名不更新目录 mtime，这里显式刷新为隔离时间，供崩溃恢复与垃圾清理判断宽限期。
	_ = os.Chtimes(stageDir, now, now)
	fileQuarantineMu.Lock()
	fileQuarantine[stageDir] = true
	fileQuarantineMu.Unlock()
	entry.Abs = item
	entry.staged = true
	entry.release = func() {
		fileQuarantineMu.Lock()
		delete(fileQuarantine, stageDir)
		fileQuarantineMu.Unlock()
	}
	return entry
}

// fileRestoreStagedItem 把隔离条目恢复到原路径；原路径已被占用时改用不冲突的新名称，
// 宁可多留一份可见文件，也不覆盖或丢弃用户数据。
func fileRestoreStagedItem(itemPath, originalPath string) (string, error) {
	if _, err := os.Lstat(itemPath); err != nil {
		return "", err
	}
	dest := originalPath
	if _, err := os.Lstat(dest); err == nil {
		dest = filepath.Join(filepath.Dir(originalPath), fileUniqueNameIn(filepath.Dir(originalPath), filepath.Base(originalPath)))
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(itemPath, dest); err != nil {
		return "", err
	}
	return dest, nil
}

func fileRestoreStaged(targets []*fileStagedEntry) {
	for _, t := range targets {
		if t == nil || !t.staged {
			continue
		}
		if _, err := fileRestoreStagedItem(t.Abs, t.Original); err == nil {
			_ = os.RemoveAll(filepath.Dir(t.Abs))
			t.staged = false
			t.Abs = t.Original
		}
	}
}

// fileRestoreLeftoverStaged 在删除任务结束后，把因部分失败而残留的隔离条目恢复原名，
// 避免“删除失败但文件从原位置消失、留在隐藏隔离区”的情况。
func fileRestoreLeftoverStaged(targets []*fileStagedEntry) {
	for _, t := range targets {
		if t == nil || !t.staged {
			continue
		}
		if _, err := os.Lstat(t.Abs); err != nil {
			continue
		}
		if _, err := fileRestoreStagedItem(t.Abs, t.Original); err == nil {
			_ = os.RemoveAll(filepath.Dir(t.Abs))
			t.staged = false
			t.Abs = t.Original
		}
	}
	fileReleaseStaged(targets)
}

func fileReleaseStaged(targets []*fileStagedEntry) {
	for _, t := range targets {
		if t == nil || t.release == nil {
			continue
		}
		t.releaseOne.Do(t.release)
	}
}

const fileTempArtifactGraceMs int64 = 10 * 60 * 1000

// fileIsInternalTempName 仅用于内部临时目录（.haven/uploads/<userId>）中的文件。
func fileIsInternalTempName(name string) bool {
	if !strings.HasSuffix(name, ".tmp") {
		return false
	}
	return strings.HasPrefix(name, "file-offline-") ||
		strings.HasPrefix(name, "file-zip-") ||
		strings.HasPrefix(name, "file-write-") ||
		strings.HasPrefix(name, "file-ow-") ||
		strings.HasPrefix(name, "file-up-") ||
		strings.HasPrefix(name, "file-copy-")
}

// fileIsHiddenArtifactName 识别临时落在用户目录中的内部产物（原子写入临时文件、
// 覆盖备份、跨盘上传中间文件等），列表/树/补全/搜索均应隐藏，并由维护任务清理。
func fileIsHiddenArtifactName(name string) bool {
	if strings.HasPrefix(name, ".haven-ow-") || strings.HasPrefix(name, ".haven-rename-") {
		return true
	}
	if !strings.HasSuffix(name, ".tmp") {
		return false
	}
	return strings.HasPrefix(name, ".haven-write-") ||
		strings.HasPrefix(name, ".file-zip-") ||
		strings.HasPrefix(name, ".file-offline-") ||
		strings.HasPrefix(name, ".file-up-") ||
		strings.HasPrefix(name, ".file-copy-")
}

func (s *serverState) fileReconcileTrashUser(ctx context.Context, userID string) {
	trashLock := fileTrashUserLock(userID)
	trashLock.Lock()
	defer trashLock.Unlock()
	root, err := s.fileTrashRoot(userID)
	if err != nil {
		return
	}
	rows, err := fileTrashListByUser(ctx, s, userID)
	if err != nil {
		return
	}
	cutoff := time.Now().UnixMilli() - fileTempArtifactGraceMs
	valid := make(map[string]bool, len(rows))
	for _, row := range rows {
		abs := filepath.Join(root, row.TrashPath)
		if _, err := os.Lstat(abs); err != nil {
			if errors.Is(err, fs.ErrNotExist) && row.DeletedAt < cutoff {
				_ = fileTrashDeleteById(ctx, s, userID, row.ID)
			}
			continue
		}
		valid[row.TrashPath] = true
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	// 回收站中无记录的残留条目只在长时间无人认领后才清理，
	// 避免意外中断/回滚失败时把用户文件立即永久删除。
	orphanCutoff := time.Now().UnixMilli() - s.fileTrashOrphanRetentionMs()
	for _, entry := range entries {
		name := entry.Name()
		if name == filePurgeDirName || valid[name] {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.ModTime().UnixMilli() >= orphanCutoff {
			continue
		}
		_ = os.RemoveAll(filepath.Join(root, name))
	}
}

func (s *serverState) fileCleanupTempArtifacts(ctx context.Context, userID string) int {
	dir, err := s.uploadUserDir(userID)
	if err != nil {
		return 0
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	cutoff := time.Now().UnixMilli() - fileTempArtifactGraceMs
	removed := 0
	for _, entry := range entries {
		if ctx != nil && ctx.Err() != nil {
			return removed
		}
		name := entry.Name()
		if !fileIsInternalTempName(name) {
			continue
		}
		full := filepath.Join(dir, name)
		info, err := os.Lstat(full)
		if err != nil || fileInfoIsSymlink(info) {
			continue
		}
		if info.ModTime().UnixMilli() >= cutoff {
			continue
		}
		if err := os.RemoveAll(full); err == nil {
			removed++
		}
	}
	removed += s.fileCleanupUserArtifacts(ctx, userID)
	return removed
}

// fileCleanupUserArtifacts 有预算地遍历用户文件根，清理超过宽限期的遗留临时产物。
func (s *serverState) fileCleanupUserArtifacts(ctx context.Context, userID string) int {
	root, err := s.fileUserRoot(ctx, userID)
	if err != nil {
		return 0
	}
	cutoff := time.Now().UnixMilli() - fileTempArtifactGraceMs
	const maxVisited = 200000
	const timeBudget = 5 * time.Second
	deadline := time.Now().Add(timeBudget)
	visited := 0
	removed := 0
	stack := []string{root}
	for len(stack) > 0 {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		if visited > maxVisited || time.Now().After(deadline) {
			break
		}
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries, readErr := os.ReadDir(dir)
		if readErr != nil {
			continue
		}
		for _, entry := range entries {
			visited++
			if visited > maxVisited {
				break
			}
			name := entry.Name()
			if dir == root && strings.EqualFold(name, fileHiddenDirName) {
				continue
			}
			full := filepath.Join(dir, name)
			if entry.IsDir() {
				if fileDirEntryIsSymlink(entry) {
					continue
				}
				if strings.HasPrefix(name, ".haven-ow-") {
					info, statErr := os.Lstat(full)
					if statErr != nil {
						continue
					}
					if info.ModTime().UnixMilli() >= cutoff {
						continue
					}
					// 覆盖备份目录：进程中断后旧目标仍在这里。目标位置空闲时恢复旧文件，
					// 否则说明新目标已写入成功，清理备份目录即可。
					if s.fileRecoverOverwriteBackup(dir, name) {
						removed++
					}
					continue
				}
				stack = append(stack, full)
				continue
			}
			if !fileIsHiddenArtifactName(name) {
				continue
			}
			// 大小写重命名过程中的临时文件无法从名称还原原名，不自动清理，避免崩溃时丢数据。
			if strings.HasPrefix(name, ".haven-rename-") {
				continue
			}
			info, statErr := os.Lstat(full)
			if statErr != nil || !info.Mode().IsRegular() {
				continue
			}
			if info.ModTime().UnixMilli() >= cutoff {
				continue
			}
			if os.Remove(full) == nil {
				removed++
			}
		}
	}
	return removed
}

// fileRecoverOverwriteBackup 处理用户目录内的覆盖备份目录，返回是否完成清理或恢复。
func (s *serverState) fileRecoverOverwriteBackup(parentDir, backupName string) bool {
	backupDir := filepath.Join(parentDir, backupName)
	metaData, _ := os.ReadFile(filepath.Join(backupDir, "meta"))
	targetName := strings.TrimSpace(string(metaData))
	if targetName == "" || strings.ContainsAny(targetName, `/\`) {
		return os.RemoveAll(backupDir) == nil
	}
	itemPath := filepath.Join(backupDir, "item")
	targetPath := filepath.Join(parentDir, targetName)
	if _, statErr := os.Lstat(itemPath); statErr == nil {
		if _, err := os.Lstat(targetPath); os.IsNotExist(err) {
			if _, restoreErr := fileRestoreStagedItem(itemPath, targetPath); restoreErr == nil {
				return os.RemoveAll(backupDir) == nil
			}
		}
	}
	return os.RemoveAll(backupDir) == nil
}

func (s *serverState) fileCollectQuarantineGarbage(ctx context.Context, userID string) {
	purgeRoot, err := fileQuarantineRoot(s, userID)
	if err != nil {
		return
	}
	entries, err := os.ReadDir(purgeRoot)
	if err != nil || len(entries) == 0 {
		return
	}
	cutoff := time.Now().UnixMilli() - fileTempArtifactGraceMs
	removed := 0
	for _, entry := range entries {
		full := filepath.Join(purgeRoot, entry.Name())
		fileQuarantineMu.Lock()
		active := fileQuarantine[full]
		fileQuarantineMu.Unlock()
		if active {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			continue
		}
		if info.ModTime().UnixMilli() >= cutoff {
			// 刚进入隔离区或尚未完成的删除任务，宽限期内不当作垃圾清理。
			continue
		}
		if entry.IsDir() {
			metaData, metaErr := os.ReadFile(filepath.Join(full, "meta"))
			itemPath := filepath.Join(full, "item")
			if metaErr == nil {
				original := strings.TrimSpace(string(metaData))
				if original != "" {
					if _, statErr := os.Lstat(itemPath); statErr == nil {
						if _, restoreErr := fileRestoreStagedItem(itemPath, original); restoreErr == nil {
							_ = os.RemoveAll(full)
							removed++
							continue
						} else {
							// 恢复失败时保留隔离目录，避免删除唯一副本；留待人工处理或下次清理重试。
							if s != nil && s.logger != nil {
								s.logger.Warn("恢复隔离区残留失败，已保留隔离目录")
							}
							continue
						}
					}
				}
			}
		}
		if err := os.RemoveAll(full); err == nil {
			removed++
		}
	}
	if removed > 0 && s != nil && s.logger != nil {
		s.logger.Debug("已清理删除隔离区残留")
	}
}

func fileMeasureEntry(ctx *taskRunContext, abs string, budget *fileScanBudget) (fileEntrySize, error) {
	if err := ctx.ThrowIfAborted(); err != nil {
		return fileEntrySize{}, err
	}
	info, err := os.Lstat(abs)
	if err != nil || info == nil {
		return fileEntrySize{Files: 0, Bytes: 0, Complete: true}, nil
	}
	if !fileInfoIsRealDir(info) {
		var bytes int64
		if info.Mode().IsRegular() {
			bytes = info.Size()
		}
		return fileEntrySize{Files: 1, Bytes: bytes, Complete: true}, nil
	}
	var files, bytes int64
	stack := []string{abs}
	for len(stack) > 0 {
		if err := ctx.ThrowIfAborted(); err != nil {
			return fileEntrySize{}, err
		}
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			budget.Entries++
			if budget.Entries > fileScanMaxEntries || time.Now().After(budget.Deadline) {
				return fileEntrySize{Files: files, Bytes: bytes, Complete: false}, nil
			}
			child := filepath.Join(dir, entry.Name())
			if fileDirentIsDir(entry) {
				stack = append(stack, child)
				continue
			}
			files++
			if childInfo, err := os.Lstat(child); err == nil && childInfo.Mode().IsRegular() {
				bytes += childInfo.Size()
			}
		}
	}
	return fileEntrySize{Files: files, Bytes: bytes, Complete: true}, nil
}

func fileDeleteTree(ctx *taskRunContext, abs string, label string, countBytes bool) (fileDisposeStats, error) {
	stats := fileDisposeStats{Failed: []fileDisposeFailure{}}
	pendingDetail := 0
	var statsMu sync.Mutex

	display := func(path string) string {
		rel, err := filepath.Rel(abs, path)
		if err != nil || rel == "." || rel == "" {
			return label
		}
		return label + "/" + filepath.ToSlash(rel)
	}
	safeMessage := func(err error) string {
		if err == nil {
			return ""
		}
		msg := err.Error()
		msg = strings.ReplaceAll(msg, abs, label)
		return truncateString(msg, 1000)
	}
	record := func(bytes int64, path string) {
		statsMu.Lock()
		stats.Files++
		stats.Bytes += bytes
		pendingDetail++
		detail := ""
		if pendingDetail >= fileDetailEvery {
			pendingDetail = 0
			detail = truncateString("删除 "+display(path), 200)
		}
		statsMu.Unlock()
		ctx.Add(taskProgressAdd{Files: 1, Bytes: bytes})
		if detail != "" {
			ctx.Set(taskProgressUpdate{Detail: taskStrPtr(detail)})
		}
	}
	addFailure := func(path string, err error) {
		statsMu.Lock()
		stats.Failed = append(stats.Failed, fileDisposeFailure{Path: display(path), Error: safeMessage(err)})
		statsMu.Unlock()
	}

	removeFile := func(path string) error {
		if err := ctx.ThrowIfAborted(); err != nil {
			return err
		}
		var bytes int64
		if countBytes {
			if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
				bytes = info.Size()
			}
		}
		if err := os.Remove(path); err != nil {
			if errors.Is(err, fs.ErrNotExist) || os.IsNotExist(err) {
				return nil
			}
			// 符号链接 / junction 只删除链接本身，绝不递归目标目录
			if info, lstatErr := os.Lstat(path); lstatErr == nil && fileInfoIsSymlink(info) {
				if fallbackErr := os.Remove(path); fallbackErr != nil {
					addFailure(path, fallbackErr)
				}
				return nil
			}
			// Windows 只读属性 / 特殊挂载兜底
			_ = os.Chmod(path, 0o666)
			if fallbackErr := os.RemoveAll(path); fallbackErr != nil {
				addFailure(path, fallbackErr)
				return nil
			}
		}
		record(bytes, path)
		return nil
	}

	rootInfo, err := os.Lstat(abs)
	if err != nil || rootInfo == nil {
		return stats, nil
	}
	type frame struct {
		path     string
		expanded bool
		isDir    bool
	}
	stack := []frame{{path: abs, expanded: false, isDir: fileInfoIsRealDir(rootInfo)}}
	for len(stack) > 0 {
		if err := ctx.ThrowIfAborted(); err != nil {
			return stats, err
		}
		f := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if !f.isDir {
			if err := removeFile(f.path); err != nil {
				return stats, err
			}
			continue
		}
		if f.expanded {
			if err := os.Remove(f.path); err != nil {
				if fallbackErr := os.RemoveAll(f.path); fallbackErr != nil {
					stats.Failed = append(stats.Failed, fileDisposeFailure{Path: display(f.path), Error: safeMessage(fallbackErr)})
				}
			}
			stats.Dirs++
			continue
		}
		entries, _ := os.ReadDir(f.path)
		files := make([]string, 0)
		dirs := make([]frame, 0)
		for _, entry := range entries {
			child := filepath.Join(f.path, entry.Name())
			if fileDirentIsDir(entry) {
				dirs = append(dirs, frame{path: child, expanded: false, isDir: true})
			} else {
				files = append(files, child)
			}
		}
		if len(files) <= 1 {
			for _, file := range files {
				if err := removeFile(file); err != nil {
					return stats, err
				}
			}
		} else {
			sem := make(chan struct{}, fileUnlinkConcurrency)
			var wg sync.WaitGroup
			var errMu sync.Mutex
			var firstErr error
			for _, file := range files {
				file := file
				wg.Add(1)
				sem <- struct{}{}
				go func() {
					defer wg.Done()
					defer func() { <-sem }()
					err := removeFile(file)
					if err != nil {
						errMu.Lock()
						if firstErr == nil {
							firstErr = err
						}
						errMu.Unlock()
					}
				}()
			}
			wg.Wait()
			if firstErr != nil {
				return stats, firstErr
			}
		}
		stack = append(stack, frame{path: f.path, expanded: true, isDir: true})
		stack = append(stack, dirs...)
	}
	return stats, nil
}

func fileDisposeEntries(targets []*fileStagedEntry, ctx *taskRunContext) (fileDisposeResult, error) {
	result := fileDisposeResult{Measured: true, Failed: []fileDisposeFailure{}}
	fail := func(from int, err error) (fileDisposeResult, error) {
		fileRestoreStaged(targets[from:])
		fileReleaseStaged(targets)
		return result, err
	}
	budget := fileNewScanBudget()
	sizes := make([]fileEntrySize, 0, len(targets))
	for _, target := range targets {
		if err := ctx.ThrowIfAborted(); err != nil {
			return fail(0, err)
		}
		size, err := fileMeasureEntry(ctx, target.Abs, budget)
		if err != nil {
			return fail(0, err)
		}
		sizes = append(sizes, size)
		if !size.Complete {
			result.Measured = false
		}
	}
	if result.Measured && len(targets) > 0 {
		var filesTotal, bytesTotal int64
		for _, size := range sizes {
			filesTotal += size.Files
			bytesTotal += size.Bytes
		}
		ctx.Set(taskProgressUpdate{FilesTotal: taskI64Ptr(filesTotal), BytesTotal: taskI64Ptr(bytesTotal)})
	}
	for i, target := range targets {
		if err := ctx.ThrowIfAborted(); err != nil {
			return fail(i, err)
		}
		ctx.Set(taskProgressUpdate{Detail: taskStrPtr("正在删除 " + target.Label)})
		stats, err := fileDeleteTree(ctx, target.Abs, target.Label, result.Measured)
		if err != nil {
			return fail(i, err)
		}
		result.Files += stats.Files
		result.Bytes += stats.Bytes
		result.Dirs += stats.Dirs
		result.Failed = append(result.Failed, stats.Failed...)
		ctx.Add(taskProgressAdd{Items: 1, Detail: taskStrPtr("已删除 " + target.Label)})
	}
	fileReleaseStaged(targets)
	return result, nil
}
