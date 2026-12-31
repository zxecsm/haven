package httpapi

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/sortkey"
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

func bumpFilesRevision(userID string) int64 {
	fileRevisionMu.Lock()
	next := fileRevisionMap[userID] + 1
	fileRevisionMap[userID] = next
	fileRevisionMu.Unlock()
	return next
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
	LowerName string
	PinyinKey string
}

type fileSearchSnapshot struct {
	ID             string
	UserID         string
	Root           string
	RootDir        string
	RootReal       string
	AllowConfigDir bool
	DirMods        map[string]int64
	Deep           bool
	Revision       int64
	BuiltAt        int64
	ExpiresAt      int64
	Rows           []fileSearchSnapshotRow
	Truncated      bool
	queryCache     *fileSearchQueryCache
}

// fileSearchQueryCache 缓存同一快照下最近一次过滤/排序结果，
// 翻页时不再重复全量过滤与 Lstat。
type fileSearchQueryCache struct {
	mu    sync.Mutex
	key   string
	rows  []fileSearchSnapshotRow
	total int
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

// 快照缓存键不包含修订号：修订号变化时先校验已扫描目录的 mtime，
// 文件树没有实际结构变化就直接复用快照，避免一次无关写入就全盘重扫。
func fileSnapshotKey(userID, root string, deep bool) string {
	d := 0
	if deep {
		d = 1
	}
	return fmt.Sprintf("%s\x00%s\x00%d", userID, root, d)
}

func fileSnapshotInflightKey(userID, root string, deep bool, revision int64) string {
	return fmt.Sprintf("%s\x00%d", fileSnapshotKey(userID, root, deep), revision)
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
	key := fileSnapshotKey(snapshot.UserID, snapshot.Root, snapshot.Deep)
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
	key := fileSnapshotKey(snapshot.UserID, snapshot.Root, snapshot.Deep)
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

func fileAbsFromRel(rootDir, rel string) string {
	if rel == "" || rel == "/" {
		return rootDir
	}
	return filepath.Join(rootDir, filepath.FromSlash(strings.TrimPrefix(rel, "/")))
}

func fileSearchWorkers(n int) int {
	if n < 1 {
		return 1
	}
	workers := runtime.GOMAXPROCS(0)
	if workers < 4 {
		workers = 4
	}
	if workers > 16 {
		workers = 16
	}
	if workers > n {
		workers = n
	}
	return workers
}

func (s *serverState) fileSnapshotDirsUnchanged(snapshot *fileSearchSnapshot) bool {
	if len(snapshot.DirMods) == 0 {
		return true
	}
	type dirCheck struct {
		rel   string
		mtime int64
	}
	checks := make([]dirCheck, 0, len(snapshot.DirMods))
	for rel, mtime := range snapshot.DirMods {
		checks = append(checks, dirCheck{rel: rel, mtime: mtime})
	}
	unchanged := func(check dirCheck) bool {
		info, err := os.Stat(fileAbsFromRel(snapshot.RootDir, check.rel))
		return err == nil && info.IsDir() && info.ModTime().UnixMilli() == check.mtime
	}
	workers := fileSearchWorkers(len(checks))
	if workers <= 1 {
		for _, check := range checks {
			if !unchanged(check) {
				return false
			}
		}
		return true
	}
	var failed atomic.Bool
	chunk := (len(checks) + workers - 1) / workers
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		start := w * chunk
		if start >= len(checks) {
			break
		}
		end := start + chunk
		if end > len(checks) {
			end = len(checks)
		}
		wg.Add(1)
		go func(from, to int) {
			defer wg.Done()
			for i := from; i < to; i++ {
				if failed.Load() || !unchanged(checks[i]) {
					failed.Store(true)
					return
				}
			}
		}(start, end)
	}
	wg.Wait()
	return !failed.Load()
}

func (s *serverState) fileFindSnapshot(userID, root string, deep bool, revision int64) *fileSearchSnapshot {
	fileSnapshotMu.Lock()
	key := fileSnapshotKey(userID, root, deep)
	idValue := fileSnapshotByKey[key]
	if idValue == "" {
		fileSnapshotMu.Unlock()
		return nil
	}
	snapshot := fileSnapshots[idValue]
	if snapshot == nil {
		delete(fileSnapshotByKey, key)
		fileSnapshotMu.Unlock()
		return nil
	}
	if snapshot.ExpiresAt <= time.Now().UnixMilli() {
		fileRemoveSnapshotLocked(snapshot)
		fileSnapshotMu.Unlock()
		return nil
	}
	if snapshot.Revision == revision {
		copied := *snapshot
		fileSnapshotMu.Unlock()
		return &copied
	}
	fileSnapshotMu.Unlock()

	if !s.fileSnapshotDirsUnchanged(snapshot) {
		fileSnapshotMu.Lock()
		if fileSnapshots[snapshot.ID] == snapshot {
			fileRemoveSnapshotLocked(snapshot)
		}
		fileSnapshotMu.Unlock()
		return nil
	}

	fileSnapshotMu.Lock()
	defer fileSnapshotMu.Unlock()
	if fileSnapshots[snapshot.ID] != snapshot {
		return nil
	}
	snapshot.Revision = revision
	copied := *snapshot
	return &copied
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
	dirMods := map[string]int64{}
	truncated := false
	type frontierItem struct {
		abs   string
		rel   string
		depth int
	}
	type dirScanResult struct {
		dir     frontierItem
		rows    []fileSearchSnapshotRow
		count   int
		modTime int64
		hasMod  bool
	}
	frontier := []frontierItem{{abs: start.Abs, rel: start.Rel, depth: 0}}
	workers := runtime.GOMAXPROCS(0)
	if workers < 4 {
		workers = 4
	}
	if workers > 16 {
		workers = 16
	}
	workerAborted := func() bool {
		return ctx != nil && ctx.Context != nil && ctx.Context.Err() != nil
	}
	for len(frontier) > 0 && !truncated {
		if err := ctx.ThrowIfAborted(); err != nil {
			return nil, err
		}
		take := workers
		if take > len(frontier) {
			take = len(frontier)
		}
		batch := frontier[:take]
		frontier = frontier[take:]
		results := make([]dirScanResult, len(batch))
		var wg sync.WaitGroup
		for i := range batch {
			wg.Add(1)
			go func(index int) {
				defer wg.Done()
				dir := batch[index]
				results[index].dir = dir
				if workerAborted() {
					return
				}
				if info, statErr := os.Stat(dir.abs); statErr == nil && info != nil {
					results[index].modTime = info.ModTime().UnixMilli()
					results[index].hasMod = true
				}
				entries, readErr := os.ReadDir(dir.abs)
				if readErr != nil {
					return
				}
				results[index].count = len(entries)
				dirRows := make([]fileSearchSnapshotRow, 0, len(entries))
				for _, entry := range entries {
					name := entry.Name()
					if fileIsHiddenArtifactName(name) {
						continue
					}
					if dir.rel == "/" && fileIsReservedNameFor(name, allowConfigDir) {
						continue
					}
					childRel, relErr := fileChildRel(dir.rel, name, allowConfigDir)
					if relErr != nil {
						continue
					}
					isSymlink := fileDirentIsSymlink(entry)
					isDir := fileDirentIsDir(entry)
					kind := "file"
					if isDir {
						kind = "dir"
					}
					dirRows = append(dirRows, fileSearchSnapshotRow{
						Name:      name,
						Path:      childRel,
						Kind:      kind,
						IsSymlink: isSymlink,
						LowerName: strings.ToLower(name),
						PinyinKey: sortkey.Pinyin(name),
					})
				}
				results[index].rows = dirRows
			}(i)
		}
		wg.Wait()
		if err := ctx.ThrowIfAborted(); err != nil {
			return nil, err
		}
		for _, result := range results {
			if result.hasMod {
				dirMods[result.dir.rel] = result.modTime
			}
			for _, row := range result.rows {
				if len(rows) >= maxEntries {
					truncated = true
					break
				}
				rows = append(rows, row)
				if row.Kind == "dir" && deep && (maxDepth <= 0 || result.dir.depth < maxDepth) {
					frontier = append(frontier, frontierItem{
						abs:   filepath.Join(result.dir.abs, row.Name),
						rel:   row.Path,
						depth: result.dir.depth + 1,
					})
				}
			}
			label := start.Rel
			if label == "/" {
				label = "根目录"
			}
			ctx.Add(taskProgressAdd{Files: int64(result.count), Detail: taskStrPtr("正在扫描 " + label)})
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
		return fileCompareSearchKeys(a, b) < 0
	})
	now := time.Now().UnixMilli()
	return &fileSearchSnapshot{
		ID:             id.New(),
		UserID:         userID,
		Root:           start.Rel,
		RootDir:        start.Root,
		RootReal:       start.RootReal,
		AllowConfigDir: allowConfigDir,
		DirMods:        dirMods,
		Deep:           deep,
		Revision:       revision,
		BuiltAt:        now,
		ExpiresAt:      now + s.fileSnapshotTTLMs(),
		Rows:           rows,
		Truncated:      truncated,
		queryCache:     &fileSearchQueryCache{},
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
	inflightKey := fileSnapshotInflightKey(userID, root, deep, revision)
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

func fileCompareSearchKeys(a, b fileSearchSnapshotRow) int {
	return fileCompareLocaleSortKeys(
		fileLocaleSortKey{pinyin: a.PinyinKey, lower: a.LowerName, raw: a.Name},
		fileLocaleSortKey{pinyin: b.PinyinKey, lower: b.LowerName, raw: b.Name},
	)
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
		result = fileCompareSearchKeys(a, b)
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
		result = fileCompareSearchKeys(a, b)
	}
	return result * sign
}

// fileFillSearchRowMeta 仅对需要按大小/时间排序的匹配项补读元数据，
// 扫描快照时不再对每个目录项执行 Lstat。
func (s *serverState) fileFillSearchRowMeta(snapshot *fileSearchSnapshot, rows []fileSearchSnapshotRow) {
	if len(rows) == 0 {
		return
	}
	fill := func(row *fileSearchSnapshotRow) {
		abs := fileAbsFromRel(snapshot.RootDir, row.Path)
		info, err := os.Lstat(abs)
		if err != nil || info == nil {
			return
		}
		if fileInfoIsRealDir(info) {
			row.Size = 0
		} else {
			row.Size = info.Size()
		}
		row.Mtime = info.ModTime().UnixMilli()
		ctime := fileStatCtime(info)
		if ctime == 0 {
			ctime = row.Mtime
		}
		row.Ctime = ctime
	}
	workers := fileSearchWorkers(len(rows))
	if workers <= 1 {
		for i := range rows {
			fill(&rows[i])
		}
		return
	}
	var wg sync.WaitGroup
	chunk := (len(rows) + workers - 1) / workers
	for w := 0; w < workers; w++ {
		start := w * chunk
		if start >= len(rows) {
			break
		}
		end := start + chunk
		if end > len(rows) {
			end = len(rows)
		}
		wg.Add(1)
		go func(from, to int) {
			defer wg.Done()
			for i := from; i < to; i++ {
				fill(&rows[i])
			}
		}(start, end)
	}
	wg.Wait()
}

func (s *serverState) fileDescribeSearchRow(ctx context.Context, userID string, snapshot *fileSearchSnapshot, base *fileWalkBase, row fileSearchSnapshotRow) (*fileResolved, error) {
	abs := fileAbsFromRel(snapshot.RootDir, row.Path)
	info, err := os.Lstat(abs)
	if err != nil {
		return nil, err
	}
	if row.IsSymlink || fileInfoIsSymlink(info) {
		return s.fileDescribeEntryWithBase(ctx, userID, row.Path, base)
	}
	return &fileResolved{
		Root:           snapshot.RootDir,
		RootReal:       snapshot.RootReal,
		Abs:            abs,
		Real:           abs,
		Rel:            row.Path,
		AllowConfigDir: snapshot.AllowConfigDir,
		Stat:           info,
		TargetStat:     info,
		External:       false,
	}, nil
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
	sortKey := opts.Sort
	if sortKey == "" {
		sortKey = "name"
	}
	dir := opts.Dir
	if dir == "" {
		dir = "asc"
	}
	if sortKey == "name" && dir == "asc" {
		sortKey = "relevance"
	}
	filtered, total := s.searchSnapshotRows(snapshot, needle, sortKey, dir, opts.ShowHidden)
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
	if start > total {
		start = total
	}
	end := start + limit
	if end > total {
		end = total
	}
	pageRows := filtered[start:end]
	items := make([]fileEntry, 0, len(pageRows))
	base := &fileWalkBase{
		root:           snapshot.RootDir,
		rootReal:       snapshot.RootReal,
		allowConfigDir: snapshot.AllowConfigDir,
	}
	for _, row := range pageRows {
		resolved, err := s.fileDescribeSearchRow(ctx, userID, snapshot, base, row)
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
		Total:    total,
		Offset:   offset,
		Limit:    limit,
		HasMore:  offset+len(pageRows) < total,
		Snapshot: fileSnapshotInfo(snapshot),
	}, nil
}

func (s *serverState) searchSnapshotRows(snapshot *fileSearchSnapshot, needle, sortKey, dir string, showHidden bool) ([]fileSearchSnapshotRow, int) {
	if snapshot.queryCache == nil {
		snapshot.queryCache = &fileSearchQueryCache{}
	}
	cache := snapshot.queryCache
	cacheKey := needle + "\x00" + sortKey + "\x00" + dir + "\x00" + strconv.FormatBool(showHidden)
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.key == cacheKey && cache.rows != nil {
		return cache.rows, cache.total
	}
	tokens := searchQueryTokens(needle)
	if len(tokens) == 0 {
		tokens = []string{needle}
	}
	filtered := make([]fileSearchSnapshotRow, 0)
	for _, row := range snapshot.Rows {
		if !showHidden && strings.HasPrefix(row.Name, ".") {
			continue
		}
		lower := row.LowerName
		if lower == "" {
			lower = strings.ToLower(row.Name)
		}
		if searchTextMatchesAll(lower, tokens) {
			filtered = append(filtered, row)
		}
	}
	if sortKey == "relevance" {
		slices.SortStableFunc(filtered, func(a, b fileSearchSnapshotRow) int {
			scoreA := searchTextScore(a.Name, tokens) * 10
			scoreB := searchTextScore(b.Name, tokens) * 10
			if scoreA != scoreB {
				if scoreA > scoreB {
					return -1
				}
				return 1
			}
			if a.Kind != b.Kind {
				if a.Kind == "dir" {
					return -1
				}
				return 1
			}
			return fileCompareSearchKeys(a, b)
		})
	} else if !(sortKey == "name" && dir == "asc") {
		if sortKey != "name" {
			s.fileFillSearchRowMeta(snapshot, filtered)
		}
		slices.SortStableFunc(filtered, func(a, b fileSearchSnapshotRow) int {
			return fileCompareSnapshotRows(a, b, sortKey, dir)
		})
	}
	cache.key = cacheKey
	cache.rows = filtered
	cache.total = len(filtered)
	return cache.rows, cache.total
}
