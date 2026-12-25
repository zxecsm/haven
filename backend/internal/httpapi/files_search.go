package httpapi

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

/* --------------------------------- 文件修订号 --------------------------------- */

var (
	fileRevisionMu  sync.Mutex
	fileRevisionMap = map[string]int64{}
)

func getFilesRevision(userID string) int64 {
	fileRevisionMu.Lock()
	defer fileRevisionMu.Unlock()
	return fileRevisionMap[userID]
}

func bumpFilesRevision(userID string) {
	fileRevisionMu.Lock()
	fileRevisionMap[userID] = fileRevisionMap[userID] + 1
	fileRevisionMu.Unlock()
}

/* --------------------------------- 搜索快照 --------------------------------- */

type fileSearchSnapshotRow struct {
	Name      string
	Path      string
	Kind      string
	Size      int64
	Mtime     int64
	Ctime     int64
	IsSymlink bool
}

type fileSearchSnapshot struct {
	ID        string
	UserID    string
	Root      string
	Deep      bool
	Revision  int64
	BuiltAt   int64
	ExpiresAt int64
	Rows      []fileSearchSnapshotRow
	Truncated bool
}

type fileSearchSnapshotInfo struct {
	ID        string `json:"id"`
	BuiltAt   int64  `json:"builtAt"`
	Total     int    `json:"total"`
	Truncated bool   `json:"truncated"`
	Stale     bool   `json:"stale"`
}

type fileSearchPageResult struct {
	Items    []fileEntry            `json:"items"`
	Total    int                    `json:"total"`
	Offset   int                    `json:"offset"`
	Limit    int                    `json:"limit"`
	HasMore  bool                   `json:"hasMore"`
	Snapshot fileSearchSnapshotInfo `json:"snapshot"`
}

type fileSearchScanResult struct {
	Snapshot *fileSearchSnapshotInfo `json:"snapshot,omitempty"`
	Task     *taskView               `json:"task,omitempty"`
}

type fileSearchOptions struct {
	Q          string
	Offset     int
	Limit      int
	Sort       string
	Dir        string
	ShowHidden bool
}

const (
	fileSearchMaxPageSize   = 500
	fileSearchDirBatch      = 8
	fileSearchGlobalMaxRows = 1000000
)

var (
	fileSnapshotMu    sync.Mutex
	fileSnapshots     = map[string]*fileSearchSnapshot{}
	fileSnapshotByKey = map[string]string{}

	fileScanInflightMu sync.Mutex
	fileScanInflight   = map[string]*fileSearchInflightEntry{}
)

type fileSearchInflightEntry struct {
	task *taskView
	done bool
}

func (s *serverState) fileSnapshotTTLMs() int64 {
	sec := s.config.Get().Limits.Files.SearchSnapshotTtlSec
	if sec <= 0 {
		sec = 300
	}
	return int64(sec) * 1000
}

func fileSnapshotKey(userID, root string, deep bool, revision int64) string {
	d := 0
	if deep {
		d = 1
	}
	return fmt.Sprintf("%s\x00%s\x00%d\x00%d", userID, root, d, revision)
}

func fileSnapshotInfo(snapshot *fileSearchSnapshot) fileSearchSnapshotInfo {
	return fileSearchSnapshotInfo{
		ID:        snapshot.ID,
		BuiltAt:   snapshot.BuiltAt,
		Total:     len(snapshot.Rows),
		Truncated: snapshot.Truncated,
		Stale:     snapshot.Revision != getFilesRevision(snapshot.UserID),
	}
}

func fileRemoveSnapshotLocked(snapshot *fileSearchSnapshot) {
	delete(fileSnapshots, snapshot.ID)
	key := fileSnapshotKey(snapshot.UserID, snapshot.Root, snapshot.Deep, snapshot.Revision)
	if fileSnapshotByKey[key] == snapshot.ID {
		delete(fileSnapshotByKey, key)
	}
}

func (s *serverState) filePruneSnapshotsLocked(incomingRows int) {
	now := time.Now().UnixMilli()
	for _, snapshot := range fileSnapshots {
		if snapshot.ExpiresAt <= now {
			fileRemoveSnapshotLocked(snapshot)
		}
	}
	limit := s.config.Get().Limits.Files.SearchSnapshotsPerUser
	if limit <= 0 {
		limit = 4
	}
	byUser := map[string][]*fileSearchSnapshot{}
	for _, snapshot := range fileSnapshots {
		byUser[snapshot.UserID] = append(byUser[snapshot.UserID], snapshot)
	}
	for _, list := range byUser {
		sort.Slice(list, func(i, j int) bool { return list[i].BuiltAt < list[j].BuiltAt })
		for len(list) > limit {
			oldest := list[0]
			list = list[1:]
			fileRemoveSnapshotLocked(oldest)
		}
	}
	totalRows := 0
	for _, snapshot := range fileSnapshots {
		totalRows += len(snapshot.Rows)
	}
	if totalRows+incomingRows <= fileSearchGlobalMaxRows {
		return
	}
	all := make([]*fileSearchSnapshot, 0, len(fileSnapshots))
	for _, snapshot := range fileSnapshots {
		all = append(all, snapshot)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].BuiltAt < all[j].BuiltAt })
	for _, snapshot := range all {
		if totalRows+incomingRows <= fileSearchGlobalMaxRows {
			break
		}
		fileRemoveSnapshotLocked(snapshot)
		totalRows -= len(snapshot.Rows)
	}
}

func (s *serverState) fileStoreSnapshot(snapshot *fileSearchSnapshot) {
	fileSnapshotMu.Lock()
	defer fileSnapshotMu.Unlock()
	key := fileSnapshotKey(snapshot.UserID, snapshot.Root, snapshot.Deep, snapshot.Revision)
	if oldID := fileSnapshotByKey[key]; oldID != "" && oldID != snapshot.ID {
		if old := fileSnapshots[oldID]; old != nil {
			fileRemoveSnapshotLocked(old)
		}
	}
	s.filePruneSnapshotsLocked(len(snapshot.Rows))
	fileSnapshots[snapshot.ID] = snapshot
	fileSnapshotByKey[key] = snapshot.ID
	s.filePruneSnapshotsLocked(0)
}

func (s *serverState) fileFindSnapshot(userID, root string, deep bool, revision int64) *fileSearchSnapshot {
	fileSnapshotMu.Lock()
	defer fileSnapshotMu.Unlock()
	key := fileSnapshotKey(userID, root, deep, revision)
	idValue := fileSnapshotByKey[key]
	if idValue == "" {
		return nil
	}
	snapshot := fileSnapshots[idValue]
	if snapshot == nil {
		delete(fileSnapshotByKey, key)
		return nil
	}
	if snapshot.ExpiresAt <= time.Now().UnixMilli() {
		fileRemoveSnapshotLocked(snapshot)
		return nil
	}
	return snapshot
}

func (s *serverState) fileGetSnapshot(userID, snapshotID string) (*fileSearchSnapshot, error) {
	fileSnapshotMu.Lock()
	defer fileSnapshotMu.Unlock()
	snapshot := fileSnapshots[snapshotID]
	if snapshot == nil || snapshot.UserID != userID {
		return nil, apperr.New("SEARCH_SNAPSHOT_NOT_FOUND", "搜索快照不存在", 404, "")
	}
	now := time.Now().UnixMilli()
	if snapshot.ExpiresAt <= now {
		fileRemoveSnapshotLocked(snapshot)
		return nil, apperr.New("SEARCH_SNAPSHOT_EXPIRED", "搜索结果已过期", 410, "请重新搜索")
	}
	snapshot.ExpiresAt = now + s.fileSnapshotTTLMs()
	copied := *snapshot
	copied.Rows = snapshot.Rows
	return &copied, nil
}

func (s *serverState) fileBuildSearchSnapshot(userID, root string, deep bool, revision int64, ctx *taskRunContext) (*fileSearchSnapshot, error) {
	start, err := s.fileResolveExistingDir(ctx, userID, root)
	if err != nil {
		return nil, err
	}
	allowConfigDir := start.AllowConfigDir
	limits := s.config.Get().Limits.Files
	maxEntries := limits.SearchEntries
	if maxEntries <= 0 {
		maxEntries = int(^uint(0) >> 1)
	}
	maxDepth := limits.SearchDepth

	rows := make([]fileSearchSnapshotRow, 0)
	truncated := false
	type frontierItem struct {
		abs   string
		rel   string
		depth int
	}
	frontier := []frontierItem{{abs: start.Abs, rel: start.Rel, depth: 0}}
	for len(frontier) > 0 && !truncated {
		if err := ctx.ThrowIfAborted(); err != nil {
			return nil, err
		}
		take := fileSearchDirBatch
		if take > len(frontier) {
			take = len(frontier)
		}
		batch := frontier[:take]
		frontier = frontier[take:]
		for _, dir := range batch {
			if err := ctx.ThrowIfAborted(); err != nil {
				return nil, err
			}
			entries, _ := os.ReadDir(dir.abs)
			for _, entry := range entries {
				if err := ctx.ThrowIfAborted(); err != nil {
					return nil, err
				}
				if dir.rel == "/" && fileIsReservedNameFor(entry.Name(), allowConfigDir) {
					continue
				}
				childRel, err := fileJoinRelReadWith(dir.rel, entry.Name(), allowConfigDir)
				if err != nil {
					continue
				}
				abs := filepath.Join(dir.abs, entry.Name())
				info, err := os.Lstat(abs)
				if err != nil || info == nil {
					continue
				}
				isSymlink := fileInfoIsSymlink(info)
				isDir := fileInfoIsRealDir(info)
				kind := "file"
				if isDir {
					kind = "dir"
				}
				var size int64
				if !isDir {
					size = info.Size()
				}
				mtime := info.ModTime().UnixMilli()
				ctime := fileStatCtime(info)
				if ctime == 0 {
					ctime = mtime
				}
				if len(rows) >= maxEntries {
					truncated = true
					break
				}
				rows = append(rows, fileSearchSnapshotRow{
					Name:      entry.Name(),
					Path:      childRel,
					Kind:      kind,
					Size:      size,
					Mtime:     mtime,
					Ctime:     ctime,
					IsSymlink: isSymlink,
				})
				recurse := isDir && deep && (maxDepth <= 0 || dir.depth < maxDepth)
				if recurse {
					frontier = append(frontier, frontierItem{abs: abs, rel: childRel, depth: dir.depth + 1})
				}
			}
			label := start.Rel
			if label == "/" {
				label = "根目录"
			}
			ctx.Add(taskProgressAdd{Files: int64(len(entries)), Detail: taskStrPtr("正在扫描 " + label)})
			if truncated {
				break
			}
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Kind != b.Kind {
			return a.Kind == "dir"
		}
		return fileCompareLocale(a.Name, b.Name) < 0
	})
	now := time.Now().UnixMilli()
	return &fileSearchSnapshot{
		ID:        id.New(),
		UserID:    userID,
		Root:      start.Rel,
		Deep:      deep,
		Revision:  revision,
		BuiltAt:   now,
		ExpiresAt: now + s.fileSnapshotTTLMs(),
		Rows:      rows,
		Truncated: truncated,
	}, nil
}

func (s *serverState) fileStartSearchScan(ctx context.Context, userID, path string, deep, force bool) (*fileSearchScanResult, error) {
	start, err := s.fileResolveExistingDir(ctx, userID, path)
	if err != nil {
		return nil, err
	}
	root := start.Rel
	revision := getFilesRevision(userID)
	if !force {
		if cached := s.fileFindSnapshot(userID, root, deep, revision); cached != nil {
			info := fileSnapshotInfo(cached)
			return &fileSearchScanResult{Snapshot: &info}, nil
		}
	}
	label := root
	if label == "/" {
		label = "根目录"
	}
	inflightKey := fileSnapshotKey(userID, root, deep, revision)
	if force {
		inflightKey += "\x00force"
	}
	fileScanInflightMu.Lock()
	if existing := fileScanInflight[inflightKey]; existing != nil {
		task := existing.task
		fileScanInflightMu.Unlock()
		if task != nil {
			return &fileSearchScanResult{Task: task}, nil
		}
		fileScanInflightMu.Lock()
	}
	entry := &fileSearchInflightEntry{}
	task := s.taskStart(userID, taskStartOptions{
		App:       "files",
		Type:      "search-scan",
		Title:     "搜索 " + label,
		Ephemeral: true,
	}, func(tctx *taskRunContext) (any, error) {
		defer func() {
			fileScanInflightMu.Lock()
			entry.done = true
			if fileScanInflight[inflightKey] == entry {
				delete(fileScanInflight, inflightKey)
			}
			fileScanInflightMu.Unlock()
		}()
		snapshot, err := s.fileBuildSearchSnapshot(userID, root, deep, revision, tctx)
		if err != nil {
			return nil, err
		}
		s.fileStoreSnapshot(snapshot)
		return map[string]any{
			"snapshotId": snapshot.ID,
			"total":      len(snapshot.Rows),
			"truncated":  snapshot.Truncated,
			"builtAt":    snapshot.BuiltAt,
		}, nil
	})
	if task != nil {
		entry.task = task
		fileScanInflight[inflightKey] = entry
	}
	fileScanInflightMu.Unlock()
	return &fileSearchScanResult{Task: task}, nil
}

func fileCompareSnapshotRows(a, b fileSearchSnapshotRow, sortKey, dir string) int {
	sign := 1
	if dir == "desc" {
		sign = -1
	}
	if a.Kind != b.Kind {
		if a.Kind == "dir" {
			return -1 * sign
		}
		return 1 * sign
	}
	result := 0
	switch sortKey {
	case "name":
		result = fileCompareLocale(a.Name, b.Name)
	case "size":
		if a.Size < b.Size {
			result = -1
		} else if a.Size > b.Size {
			result = 1
		}
	case "ctime":
		if a.Ctime < b.Ctime {
			result = -1
		} else if a.Ctime > b.Ctime {
			result = 1
		}
	default:
		if a.Mtime < b.Mtime {
			result = -1
		} else if a.Mtime > b.Mtime {
			result = 1
		}
	}
	if result == 0 {
		result = fileCompareLocale(a.Name, b.Name)
	}
	return result * sign
}

func (s *serverState) fileQuerySearchSnapshot(ctx context.Context, userID, snapshotID string, opts fileSearchOptions) (*fileSearchPageResult, error) {
	snapshot, err := s.fileGetSnapshot(userID, snapshotID)
	if err != nil {
		return nil, err
	}
	needle := strings.ToLower(strings.TrimSpace(opts.Q))
	if needle == "" {
		return nil, apperr.BadRequest("搜索关键词不能为空")
	}
	filtered := make([]fileSearchSnapshotRow, 0)
	for _, row := range snapshot.Rows {
		if !opts.ShowHidden && strings.HasPrefix(row.Name, ".") {
			continue
		}
		if strings.Contains(strings.ToLower(row.Name), needle) {
			filtered = append(filtered, row)
		}
	}
	sorted := filtered
	if !(opts.Sort == "name" && (opts.Dir == "" || opts.Dir == "asc")) {
		sorted = append([]fileSearchSnapshotRow(nil), filtered...)
		sort.SliceStable(sorted, func(i, j int) bool {
			return fileCompareSnapshotRows(sorted[i], sorted[j], opts.Sort, opts.Dir) < 0
		})
	}
	offset := opts.Offset
	if offset < 0 {
		offset = 0
	}
	limit := opts.Limit
	if limit < 1 {
		limit = 1
	}
	if limit > fileSearchMaxPageSize {
		limit = fileSearchMaxPageSize
	}
	start := offset
	if start > len(sorted) {
		start = len(sorted)
	}
	end := start + limit
	if end > len(sorted) {
		end = len(sorted)
	}
	pageRows := sorted[start:end]
	items := make([]fileEntry, 0, len(pageRows))
	for _, row := range pageRows {
		resolved, err := s.fileDescribeEntry(ctx, userID, row.Path)
		if err != nil || resolved == nil {
			continue
		}
		entry := s.fileToEntry(resolved, row.Name, !row.IsSymlink)
		if entry != nil {
			items = append(items, *entry)
		}
	}
	return &fileSearchPageResult{
		Items:    items,
		Total:    len(sorted),
		Offset:   offset,
		Limit:    limit,
		HasMore:  offset+len(pageRows) < len(sorted),
		Snapshot: fileSnapshotInfo(snapshot),
	}, nil
}
