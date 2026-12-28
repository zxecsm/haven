package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/cursor"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

type fileListOptions struct {
	Page       int
	PageSize   int
	Sort       string
	Dir        string
	Q          string
	ShowHidden bool
	Cursor     string
}

type fileListResult struct {
	Path       string         `json:"path"`
	Parent     *string        `json:"parent"`
	Entries    []fileEntry    `json:"entries"`
	Total      int            `json:"total"`
	Counts     fileListCounts `json:"counts"`
	Page       int            `json:"page"`
	PageSize   int            `json:"pageSize"`
	Rev        string         `json:"rev"`
	NextCursor *string        `json:"nextCursor"`
}

type fileDirSizeResult struct {
	Path  string `json:"path"`
	Size  int64  `json:"size"`
	Files int64  `json:"files"`
	Dirs  int64  `json:"dirs"`
}

type fileRemoveResult struct {
	Removed int   `json:"removed"`
	Files   int64 `json:"files"`
	Bytes   int64 `json:"bytes"`
	Failed  int   `json:"failed"`
}

type fileTrashItem struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	OriginalPath string `json:"originalPath"`
	Kind         string `json:"kind"`
	Size         int64  `json:"size"`
	DeletedAt    int64  `json:"deletedAt"`
}

type fileTrashListResult struct {
	Items      []fileTrashItem `json:"items"`
	Total      int             `json:"total"`
	Page       int             `json:"page"`
	PageSize   int             `json:"pageSize"`
	NextCursor *string         `json:"nextCursor"`
}

type fileCursorEntry struct {
	Kind  string
	Name  string
	Size  int64
	Ctime int64
	Mtime int64
}

const (
	fileListPageMax = 200
)

func fileCompareEntries(a, b fileEntry, sortKey, dir string) int {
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

func fileCursorNumber(value any) (int64, bool) {
	switch v := value.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return int64(v), true
	case int:
		return int64(v), true
	case int64:
		return v, true
	case int32:
		return int64(v), true
	default:
		return 0, false
	}
}

func fileReadCursor(raw, scope string) (*fileCursorEntry, error) {
	values, err := cursor.Decode(raw, scope)
	if err != nil {
		return nil, err
	}
	if len(values) != 5 {
		return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
	}
	kind, ok := values[0].(string)
	if !ok || (kind != "dir" && kind != "file") {
		return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
	}
	name, ok := values[1].(string)
	if !ok {
		return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
	}
	size, ok1 := fileCursorNumber(values[2])
	ctime, ok2 := fileCursorNumber(values[3])
	mtime, ok3 := fileCursorNumber(values[4])
	if !ok1 || !ok2 || !ok3 {
		return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
	}
	return &fileCursorEntry{Kind: kind, Name: name, Size: size, Ctime: ctime, Mtime: mtime}, nil
}

func fileEncodeCursor(scope string, entry fileEntry) string {
	value, _ := cursor.Encode(scope, []cursor.Value{
		entry.Kind, entry.Name, entry.Size, entry.Ctime, entry.Mtime,
	})
	return value
}

func fileDirentIsDir(entry os.DirEntry) bool {
	return entry.IsDir() && !fileDirEntryIsSymlink(entry)
}

func fileDirentIsSymlink(entry os.DirEntry) bool {
	return fileDirEntryIsSymlink(entry)
}

func fileDirentSortEntry(entry os.DirEntry) fileEntry {
	kind := "file"
	if fileDirentIsDir(entry) {
		kind = "dir"
	}
	return fileEntry{Kind: kind, Name: entry.Name()}
}

func fileVisibleName(parentRel, name, q string, showHidden, allowConfigDir bool) bool {
	if fileIsHiddenArtifactName(name) {
		return false
	}
	if parentRel == "/" && fileIsReservedNameFor(name, allowConfigDir) {
		return false
	}
	if !showHidden && strings.HasPrefix(name, ".") {
		return false
	}
	if q != "" && !strings.Contains(strings.ToLower(name), q) {
		return false
	}
	return fileSafeChildRel(parentRel, name, allowConfigDir) != nil
}

func fileSafeChildRel(parentRel, name string, allowConfigDir bool) *string {
	rel, err := fileJoinRelReadWith(parentRel, name, allowConfigDir)
	if err != nil {
		return nil
	}
	return &rel
}

type fileListCandidate struct {
	name     string
	kind     string
	key      fileLocaleSortKey
	size     int64
	ctime    int64
	mtime    int64
	resolved *fileResolved
}

func fileSortMeta(resolved *fileResolved) (kind string, size, mtime, ctime int64) {
	info := resolved.Stat
	if info == nil {
		return "file", 0, 0, 0
	}
	target := resolved.TargetStat
	kind = "file"
	if !resolved.External && target != nil && target.IsDir() {
		kind = "dir"
	}
	if kind == "file" {
		if target != nil {
			size = target.Size()
		}
	}
	effective := target
	if resolved.External || effective == nil {
		effective = info
	}
	mtime = effective.ModTime().UnixMilli()
	ctime = fileStatCtime(info)
	return kind, size, mtime, ctime
}

func fileCompareListCandidates(a, b fileListCandidate, sortKey, dir string) int {
	sign := 1
	if dir == "desc" {
		sign = -1
	}
	if a.kind != b.kind {
		if a.kind == "dir" {
			return -1 * sign
		}
		return 1 * sign
	}
	result := 0
	switch sortKey {
	case "name":
		result = fileCompareLocaleSortKeys(a.key, b.key)
	case "size":
		if a.size < b.size {
			result = -1
		} else if a.size > b.size {
			result = 1
		}
	case "ctime":
		if a.ctime < b.ctime {
			result = -1
		} else if a.ctime > b.ctime {
			result = 1
		}
	default:
		if a.mtime < b.mtime {
			result = -1
		} else if a.mtime > b.mtime {
			result = 1
		}
	}
	if result == 0 {
		result = fileCompareLocaleSortKeys(a.key, b.key)
	}
	return result * sign
}

func (s *serverState) fileList(ctx context.Context, userID, rel string, opts fileListOptions) (*fileListResult, error) {
	pageSize := opts.PageSize
	if pageSize < 1 {
		pageSize = 100
	}
	if pageSize > fileListPageMax {
		pageSize = fileListPageMax
	}
	requestedPage := opts.Page
	if requestedPage < 1 {
		requestedPage = 1
	}
	sortKey := opts.Sort
	if sortKey == "" {
		sortKey = "name"
	}
	dir := opts.Dir
	if dir == "" {
		dir = "asc"
	}
	q := strings.ToLower(strings.TrimSpace(opts.Q))
	showHidden := opts.ShowHidden

	parent, err := s.fileResolveExistingDir(ctx, userID, rel)
	if err != nil {
		return nil, err
	}
	allowConfigDir := parent.AllowConfigDir
	dirents, err := os.ReadDir(parent.Abs)
	if err != nil {
		return nil, err
	}
	rev := "0"
	if parent.Stat != nil {
		rev = strconv.FormatInt(parent.Stat.ModTime().UnixMilli(), 10)
	}
	candidates := make([]fileListCandidate, 0, len(dirents))
	dirs := 0
	for _, dirent := range dirents {
		name := dirent.Name()
		if fileIsHiddenArtifactName(name) {
			continue
		}
		if parent.Rel == "/" && fileIsReservedNameFor(name, allowConfigDir) {
			continue
		}
		if !showHidden && strings.HasPrefix(name, ".") {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(name), q) {
			continue
		}
		if _, err := fileChildRel(parent.Rel, name, allowConfigDir); err != nil {
			continue
		}
		kind := "file"
		if fileDirentIsDir(dirent) {
			kind = "dir"
			dirs++
		}
		candidates = append(candidates, fileListCandidate{name: name, kind: kind})
	}
	counts := fileListCounts{Dirs: dirs, Files: len(candidates) - dirs}

	showHiddenFlag := 0
	if showHidden {
		showHiddenFlag = 1
	}
	cursorScope := fmt.Sprintf("files:list:%s:%s:%s:%s:%d", parent.Rel, sortKey, dir, q, showHiddenFlag)
	var cursorEntry *fileCursorEntry
	if opts.Cursor != "" {
		cursorEntry, err = fileReadCursor(opts.Cursor, cursorScope)
		if err != nil {
			return nil, err
		}
	}

	total := len(candidates)
	page := requestedPage
	entries := make([]fileEntry, 0)
	var nextCursor *string

	if sortKey == "name" {
		for i := range candidates {
			candidates[i].key = fileMakeLocaleSortKey(candidates[i].name)
		}
		slices.SortStableFunc(candidates, func(a, b fileListCandidate) int {
			return fileCompareListCandidates(a, b, "name", dir)
		})
		total = len(candidates)
		start := 0
		if cursorEntry != nil {
			cursorItem := fileListCandidate{
				name: cursorEntry.Name, kind: cursorEntry.Kind, key: fileMakeLocaleSortKey(cursorEntry.Name),
			}
			found := -1
			for i, candidate := range candidates {
				if fileCompareListCandidates(candidate, cursorItem, "name", dir) > 0 {
					found = i
					break
				}
			}
			if found < 0 {
				start = len(candidates)
			} else {
				start = found
			}
			page = 1
		} else {
			maxPage := 1
			if total > 0 {
				maxPage = (total + pageSize - 1) / pageSize
			}
			if page > maxPage {
				page = maxPage
			}
			start = (page - 1) * pageSize
		}
		end := start + pageSize + 1
		if end > len(candidates) {
			end = len(candidates)
		}
		if start > len(candidates) {
			start = len(candidates)
		}
		pageCandidates := candidates[start:end]
		var lastCandidate *fileListCandidate
		for i := range pageCandidates {
			candidate := &pageCandidates[i]
			item, err := s.fileDescribeChild(ctx, userID, parent, candidate.name)
			if err != nil || item == nil {
				continue
			}
			entry := s.fileToEntry(item, candidate.name, true)
			if entry == nil {
				continue
			}
			entries = append(entries, *entry)
			lastCandidate = candidate
			if len(entries) >= pageSize {
				break
			}
		}
		if len(entries) > 0 && start+len(entries) < len(candidates) && lastCandidate != nil {
			cursorValue := fileEncodeCursor(cursorScope, fileEntry{Kind: lastCandidate.kind, Name: lastCandidate.name})
			nextCursor = &cursorValue
		}
	} else {
		items := make([]fileListCandidate, 0, len(candidates))
		for _, candidate := range candidates {
			resolved, err := s.fileDescribeChild(ctx, userID, parent, candidate.name)
			if err != nil || resolved == nil {
				continue
			}
			kind, size, mtime, ctime := fileSortMeta(resolved)
			items = append(items, fileListCandidate{
				name:     candidate.name,
				kind:     kind,
				key:      fileMakeLocaleSortKey(candidate.name),
				size:     size,
				mtime:    mtime,
				ctime:    ctime,
				resolved: resolved,
			})
		}
		slices.SortStableFunc(items, func(a, b fileListCandidate) int {
			return fileCompareListCandidates(a, b, sortKey, dir)
		})
		total = len(items)
		start := 0
		if cursorEntry != nil {
			cursorItem := fileListCandidate{
				name:  cursorEntry.Name,
				kind:  cursorEntry.Kind,
				key:   fileMakeLocaleSortKey(cursorEntry.Name),
				size:  cursorEntry.Size,
				ctime: cursorEntry.Ctime,
				mtime: cursorEntry.Mtime,
			}
			found := -1
			for i, item := range items {
				if fileCompareListCandidates(item, cursorItem, sortKey, dir) > 0 {
					found = i
					break
				}
			}
			if found < 0 {
				start = len(items)
			} else {
				start = found
			}
			page = 1
		} else {
			maxPage := 1
			if total > 0 {
				maxPage = (total + pageSize - 1) / pageSize
			}
			if page > maxPage {
				page = maxPage
			}
			start = (page - 1) * pageSize
		}
		end := start + pageSize
		if end > len(items) {
			end = len(items)
		}
		if start < len(items) {
			for _, item := range items[start:end] {
				resolved := item.resolved
				if resolved == nil {
					resolved, err = s.fileDescribeChild(ctx, userID, parent, item.name)
					if err != nil || resolved == nil {
						continue
					}
				}
				entry := s.fileToEntry(resolved, item.name, true)
				if entry != nil {
					entries = append(entries, *entry)
				}
			}
		}
		if len(entries) > 0 && start+len(entries) < len(items) {
			last := entries[len(entries)-1]
			cursorValue := fileEncodeCursor(cursorScope, last)
			nextCursor = &cursorValue
		}
	}

	var parentView *string
	if parent.Rel != "/" {
		parentPath, _ := fileParentRelWith(parent.Rel, allowConfigDir)
		parentView = &parentPath
	}
	return &fileListResult{
		Path: parent.Rel, Parent: parentView, Entries: entries, Total: total,
		Counts: counts, Page: page, PageSize: pageSize, Rev: rev, NextCursor: nextCursor,
	}, nil
}

func (s *serverState) fileExistingNames(ctx context.Context, userID, rel string, names []string) ([]string, error) {
	parent, err := s.fileResolveExistingDir(ctx, userID, rel)
	if err != nil {
		return nil, err
	}
	dirents, err := os.ReadDir(parent.Abs)
	if err != nil {
		return nil, err
	}
	allowConfigDir := parent.AllowConfigDir
	existing := map[string]bool{}
	for _, dirent := range dirents {
		if parent.Rel == "/" && fileIsReservedNameFor(dirent.Name(), allowConfigDir) {
			continue
		}
		existing[dirent.Name()] = true
	}
	seen := map[string]bool{}
	out := make([]string, 0)
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		if existing[name] {
			out = append(out, name)
		}
	}
	return out, nil
}

func fileCompareTreeEntries(a, b fileTreeEntry) int {
	ra, rb := 1, 1
	if a.Kind == "dir" {
		ra = 0
	}
	if b.Kind == "dir" {
		rb = 0
	}
	if ra != rb {
		return ra - rb
	}
	return fileCompareLocaleSortKeys(a.key, b.key)
}

func (s *serverState) fileTree(ctx context.Context, userID, rel string, includeFiles bool, limit *int, rawCursor string) (any, error) {
	parent, err := s.fileResolveExistingDir(ctx, userID, rel)
	if err != nil {
		return nil, err
	}
	dirents, err := os.ReadDir(parent.Abs)
	if err != nil {
		return nil, err
	}
	allowConfigDir := parent.AllowConfigDir
	children := make([]fileTreeEntry, 0)
	for _, dirent := range dirents {
		if fileIsHiddenArtifactName(dirent.Name()) {
			continue
		}
		isSymlink := fileDirentIsSymlink(dirent)
		if !includeFiles && !dirent.IsDir() && !isSymlink {
			continue
		}
		if parent.Rel == "/" && fileIsReservedNameFor(dirent.Name(), allowConfigDir) {
			continue
		}
		childRel, err := fileChildRel(parent.Rel, dirent.Name(), allowConfigDir)
		if err != nil {
			continue
		}
		if fileDirentIsDir(dirent) && !isSymlink {
			children = append(children, fileTreeEntry{Name: dirent.Name(), Path: childRel, Kind: "dir", key: fileMakeLocaleSortKey(dirent.Name())})
			continue
		}
		if !isSymlink {
			if includeFiles {
				children = append(children, fileTreeEntry{Name: dirent.Name(), Path: childRel, Kind: "file", key: fileMakeLocaleSortKey(dirent.Name())})
			}
			continue
		}
		target, err := s.fileDescribeChild(ctx, userID, parent, dirent.Name())
		if err != nil || target == nil || target.External || target.TargetStat == nil {
			continue
		}
		if target.TargetStat.IsDir() {
			children = append(children, fileTreeEntry{Name: dirent.Name(), Path: childRel, Kind: "dir", key: fileMakeLocaleSortKey(dirent.Name())})
		} else if includeFiles {
			children = append(children, fileTreeEntry{Name: dirent.Name(), Path: childRel, Kind: "file", key: fileMakeLocaleSortKey(dirent.Name())})
		}
	}
	sortTreeEntries(children)
	if limit == nil {
		return children, nil
	}
	lim := *limit
	if lim < 1 {
		lim = 100
	}
	if lim > 500 {
		lim = 500
	}
	scope := "files:tree:dirs"
	if includeFiles {
		scope = "files:tree:all"
	}
	start := 0
	if rawCursor != "" {
		values, err := cursor.Decode(rawCursor, scope)
		if err != nil {
			return nil, err
		}
		if len(values) != 2 {
			return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
		}
		rankValue, ok1 := fileCursorNumber(values[0])
		name, ok2 := values[1].(string)
		if !ok1 || !ok2 || (rankValue != 0 && rankValue != 1) {
			return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
		}
		cursorKind := "file"
		if rankValue == 0 {
			cursorKind = "dir"
		}
		cursorEntry := fileTreeEntry{Name: name, Kind: cursorKind, key: fileMakeLocaleSortKey(name)}
		start = len(children)
		for i, entry := range children {
			if fileCompareTreeEntries(entry, cursorEntry) > 0 {
				start = i
				break
			}
		}
	}
	end := start + lim
	if end > len(children) {
		end = len(children)
	}
	if start > len(children) {
		start = len(children)
	}
	items := children[start:end]
	var nextCursor *string
	if start+len(items) < len(children) && len(items) > 0 {
		last := items[len(items)-1]
		rank := int64(1)
		if last.Kind == "dir" {
			rank = 0
		}
		value, _ := cursor.Encode(scope, []cursor.Value{rank, last.Name})
		nextCursor = &value
	}
	return fileTreePage{Items: items, NextCursor: nextCursor}, nil
}

func sortTreeEntries(items []fileTreeEntry) {
	slices.SortStableFunc(items, func(a, b fileTreeEntry) int {
		return fileCompareTreeEntries(a, b)
	})
}

type fileCompleteItem struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Kind string `json:"kind"`
}

func (s *serverState) fileComplete(ctx context.Context, userID, input string) ([]fileCompleteItem, error) {
	value := strings.TrimSpace(input)
	if value == "" {
		value = "/"
	}
	if strings.Contains(value, "\\") || strings.ContainsRune(value, '\x00') {
		return nil, apperr.BadRequest("路径不合法")
	}
	lastSlash := strings.LastIndexByte(value, '/')
	parentRaw := "/"
	if lastSlash > 0 {
		parentRaw = value[:lastSlash]
	}
	prefixRaw := value
	if lastSlash >= 0 {
		prefixRaw = value[lastSlash+1:]
	}
	prefix := strings.ToLower(prefixRaw)
	parent, err := s.fileResolveExistingDir(ctx, userID, parentRaw)
	if err != nil {
		return nil, err
	}
	allowConfigDir := parent.AllowConfigDir
	dirents, _ := os.ReadDir(parent.Abs)
	type completeCandidate struct {
		dirent os.DirEntry
		key    fileLocaleSortKey
		first  bool
	}
	matched := make([]completeCandidate, 0)
	for _, dirent := range dirents {
		if fileIsHiddenArtifactName(dirent.Name()) {
			continue
		}
		if parent.Rel == "/" && fileIsReservedNameFor(dirent.Name(), allowConfigDir) {
			continue
		}
		if prefix != "" && !strings.HasPrefix(strings.ToLower(dirent.Name()), prefix) {
			continue
		}
		if _, err := fileChildRel(parent.Rel, dirent.Name(), allowConfigDir); err != nil {
			continue
		}
		matched = append(matched, completeCandidate{
			dirent: dirent,
			key:    fileMakeLocaleSortKey(dirent.Name()),
			first:  fileDirentIsDir(dirent) || fileDirentIsSymlink(dirent),
		})
	}
	slices.SortStableFunc(matched, func(a, b completeCandidate) int {
		if a.first != b.first {
			if a.first {
				return -1
			}
			return 1
		}
		return fileCompareLocaleSortKeys(a.key, b.key)
	})
	if len(matched) > 200 {
		matched = matched[:200]
	}
	type completeItem struct {
		item fileCompleteItem
		key  fileLocaleSortKey
	}
	items := make([]completeItem, 0, len(matched))
	for _, candidate := range matched {
		dirent := candidate.dirent
		childRel, err := fileChildRel(parent.Rel, dirent.Name(), allowConfigDir)
		if err != nil {
			continue
		}
		resolved, err := s.fileDescribeChild(ctx, userID, parent, dirent.Name())
		if err != nil || resolved == nil || resolved.TargetStat == nil {
			continue
		}
		kind := "file"
		if !resolved.External && resolved.TargetStat.IsDir() {
			kind = "dir"
		}
		items = append(items, completeItem{
			item: fileCompleteItem{Name: dirent.Name(), Path: childRel, Kind: kind},
			key:  candidate.key,
		})
	}
	// 再次排序（链接目录判定可能不同），目录优先
	slices.SortStableFunc(items, func(a, b completeItem) int {
		if a.item.Kind != b.item.Kind {
			if a.item.Kind == "dir" {
				return -1
			}
			return 1
		}
		return fileCompareLocaleSortKeys(a.key, b.key)
	})
	if len(items) > 50 {
		items = items[:50]
	}
	result := make([]fileCompleteItem, 0, len(items))
	for _, item := range items {
		result = append(result, item.item)
	}
	return result, nil
}

func (s *serverState) fileStatEntry(ctx context.Context, userID, rel string) (*fileEntry, error) {
	resolved, err := s.fileResolveExisting(ctx, userID, rel)
	if err != nil {
		return nil, err
	}
	entry := s.fileToEntry(resolved, "", true)
	if entry == nil {
		return nil, apperr.BadRequest("不允许访问该文件")
	}
	return entry, nil
}

func (s *serverState) fileReadText(ctx context.Context, userID, rel string) (map[string]any, error) {
	resolved, err := s.fileResolveExisting(ctx, userID, rel)
	if err != nil {
		return nil, err
	}
	if resolved.TargetStat == nil || !resolved.TargetStat.Mode().IsRegular() {
		return nil, apperr.BadRequest("不是文件")
	}
	textMax := s.fileTextMaxBytes()
	if resolved.TargetStat.Size() > textMax {
		return nil, apperr.BadRequest("文件超过可编辑大小上限，无法在线编辑")
	}
	if !fileIsProbablyTextFile(resolved.Real, resolved.TargetStat.Size(), textMax) {
		return nil, apperr.BadRequest("该文件不是文本文件，无法在线编辑")
	}
	data, err := os.ReadFile(resolved.Real)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, apperr.NotFound("文件不存在或已被删除")
		}
		return nil, err
	}
	return map[string]any{
		"path": resolved.Rel, "content": string(data),
		"mtime": resolved.TargetStat.ModTime().UnixMilli(), "size": resolved.TargetStat.Size(),
	}, nil
}

func (s *serverState) fileWriteText(ctx context.Context, userID, rel, content string) (map[string]any, error) {
	unlockContent := s.lockFileContentRead()
	defer unlockContent()
	unlock := s.fileContentLocks.lock("file-content:" + userID)
	defer unlock()
	resolved, err := s.fileResolveExisting(ctx, userID, rel)
	if err != nil {
		return nil, err
	}
	if resolved.TargetStat == nil || !resolved.TargetStat.Mode().IsRegular() {
		return nil, apperr.BadRequest("不是文件")
	}
	name := fileBaseNameWith(resolved.Rel, resolved.AllowConfigDir)
	textMax := s.fileTextMaxBytes()
	if !fileIsProbablyTextFile(resolved.Real, resolved.TargetStat.Size(), textMax) {
		return nil, apperr.BadRequest("该文件不是文本文件，无法在线编辑")
	}
	if int64(len(content)) > textMax {
		return nil, apperr.BadRequest("内容超过可编辑大小上限")
	}
	previousBytes, err := os.ReadFile(resolved.Real)
	if err != nil {
		return nil, err
	}
	previous := string(previousBytes)
	revisionID := ""
	if previous != content {
		hash := library.FullHashBuffer(previousBytes)
		if err := s.fileRevisionWriteBlob(hash, previousBytes); err != nil {
			return nil, err
		}
		candidateID := id.New()
		stored, err := fileRevisionInsert(ctx, s, fileRevisionRow{
			ID: candidateID, UserID: userID, Path: resolved.Rel, Name: name,
			Hash: hash, Size: int64(len(previousBytes)), CreatedAt: time.Now().UnixMilli(),
		})
		if err != nil {
			return nil, err
		}
		if stored {
			revisionID = candidateID
		}
	}
	if err := s.fileAtomicWrite(userID, resolved.Real, content); err != nil {
		if revisionID != "" {
			_ = fileRevisionDeleteById(context.WithoutCancel(ctx), s, userID, revisionID)
		}
		return nil, err
	}
	_ = s.fileDraftDeleteLocked(ctx, userID, resolved.Rel)
	s.fileMarkChanged(userID, resolved.Rel)
	after, err := os.Stat(resolved.Real)
	if err != nil {
		return nil, err
	}
	return map[string]any{"mtime": after.ModTime().UnixMilli(), "size": after.Size()}, nil
}

func (s *serverState) fileCreateDir(ctx context.Context, userID, parentRel, name string, strictName bool) (*fileEntry, error) {
	if strictName {
		if err := fileAssertValidName(name); err != nil {
			return nil, err
		}
	} else if err := fileAssertReadableName(name); err != nil {
		return nil, err
	}
	allowConfigDir := s.fileAllowConfigDir(ctx, userID)
	if err := fileAssertCanCreateAtWith(parentRel, name, allowConfigDir); err != nil {
		return nil, err
	}
	var rel string
	var err error
	if strictName {
		rel, err = fileJoinRelWith(parentRel, name, allowConfigDir)
	} else {
		rel, err = fileJoinRelReadWith(parentRel, name, allowConfigDir)
	}
	if err != nil {
		return nil, err
	}
	var target *fileResolved
	if strictName {
		target, err = s.fileResolveNewTarget(ctx, userID, rel)
	} else {
		target, err = s.fileResolveNewTargetRead(ctx, userID, rel)
	}
	if err != nil {
		return nil, err
	}
	if _, err := os.Lstat(target.Abs); err == nil {
		return nil, apperr.Conflict("同名文件已存在")
	}
	if err := os.Mkdir(target.Abs, 0o755); err != nil {
		if fileIsExistsErr(err) {
			return nil, apperr.Conflict("同名文件已存在")
		}
		return nil, err
	}
	s.fileMarkChanged(userID, target.Rel)
	created, err := s.fileDescribeEntry(ctx, userID, target.Rel)
	if err != nil {
		return nil, err
	}
	entry := s.fileToEntry(created, "", true)
	if entry == nil {
		return nil, errors.New("创建目录失败")
	}
	return entry, nil
}

func (s *serverState) fileCreateFile(ctx context.Context, userID, parentRel, name, content string) (*fileEntry, error) {
	if err := fileAssertValidName(name); err != nil {
		return nil, err
	}
	allowConfigDir := s.fileAllowConfigDir(ctx, userID)
	if err := fileAssertCanCreateAtWith(parentRel, name, allowConfigDir); err != nil {
		return nil, err
	}
	rel, err := fileJoinRelWith(parentRel, name, allowConfigDir)
	if err != nil {
		return nil, err
	}
	target, err := s.fileResolveNewTarget(ctx, userID, rel)
	if err != nil {
		return nil, err
	}
	if _, err := os.Lstat(target.Abs); err == nil {
		return nil, apperr.Conflict("同名文件已存在")
	}
	f, err := os.OpenFile(target.Abs, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if fileIsExistsErr(err) {
			return nil, apperr.Conflict("同名文件已存在")
		}
		return nil, err
	}
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		_ = os.Remove(target.Abs)
		return nil, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(target.Abs)
		return nil, err
	}
	s.fileMarkChanged(userID, target.Rel)
	created, err := s.fileDescribeEntry(ctx, userID, target.Rel)
	if err != nil {
		return nil, err
	}
	entry := s.fileToEntry(created, "", true)
	if entry == nil {
		return nil, errors.New("创建文件失败")
	}
	return entry, nil
}

func fileIsReservedRootPath(rel string) bool {
	name := strings.TrimPrefix(rel, "/")
	if name == "" || strings.Contains(name, "/") {
		return false
	}
	return strings.EqualFold(name, fileHiddenDirName)
}

func (s *serverState) fileRename(ctx context.Context, userID, rel, newName string) (*fileEntry, error) {
	if err := fileAssertValidName(newName); err != nil {
		return nil, err
	}
	if rel == "/" {
		return nil, apperr.Forbidden("不能重命名根目录")
	}
	source, err := s.fileDescribeEntry(ctx, userID, rel)
	if err != nil {
		return nil, err
	}
	if source.Rel == "/" {
		return nil, apperr.Forbidden("不能重命名根目录")
	}
	if fileIsReservedRootPath(source.Rel) {
		return nil, apperr.Forbidden("系统保留目录不能重命名")
	}
	allowConfigDir := s.fileAllowConfigDir(ctx, userID)
	parentRelValue, err := fileParentRelWith(source.Rel, allowConfigDir)
	if err != nil {
		return nil, err
	}
	if err := fileAssertCanCreateAtWith(parentRelValue, newName, allowConfigDir); err != nil {
		return nil, err
	}
	targetRel, err := fileJoinRelWith(parentRelValue, newName, allowConfigDir)
	if err != nil {
		return nil, err
	}
	target, err := s.fileResolveNewTarget(ctx, userID, targetRel)
	if err != nil {
		return nil, err
	}
	if source.Abs == target.Abs {
		entry := s.fileToEntry(source, newName, true)
		if entry == nil {
			return nil, errors.New("重命名失败")
		}
		return entry, nil
	}
	existingInfo, statErr := os.Lstat(target.Abs)
	if statErr == nil {
		// 大小写不敏感文件系统上仅修改大小写时，目标路径 Lstat 会命中源自身；
		// 判为同一文件后走“临时名 → 新名”两步改名，而不是假装成功或报冲突。
		sameEntry := source.Stat != nil && os.SameFile(existingInfo, source.Stat)
		if !sameEntry {
			return nil, apperr.Conflict("同名文件已存在")
		}
		tmpAbs := filepath.Join(filepath.Dir(source.Abs), ".haven-rename-"+id.New()+".tmp")
		if err := os.Rename(source.Abs, tmpAbs); err != nil {
			return nil, err
		}
		if err := os.Rename(tmpAbs, target.Abs); err != nil {
			// 尝试恢复原名；临时名仍可被维护任务识别，避免目标名与原名同时丢失。
			if restoreErr := os.Rename(tmpAbs, source.Abs); restoreErr != nil {
				return nil, fmt.Errorf("重命名失败且恢复原名失败: %w", err)
			}
			return nil, err
		}
	} else if !os.IsNotExist(statErr) {
		return nil, statErr
	} else if source.Stat != nil && source.Stat.Mode().IsRegular() && !fileInfoIsSymlink(source.Stat) {
		if err := fileMoveFileExclusive(source.Abs, target.Abs, nil); err != nil {
			if fileIsExistsErr(err) {
				return nil, apperr.Conflict("同名文件已存在")
			}
			return nil, err
		}
	} else {
		if err := fileMovePath(source.Abs, target.Abs, nil); err != nil {
			return nil, err
		}
	}
	s.fileRevokeShares(ctx, userID, source.Rel)
	s.fileMoveMetadataForPath(ctx, userID, source.Rel, target.Rel)
	s.fileMarkChanged(userID, source.Rel, target.Rel)
	renamed, err := s.fileDescribeEntry(ctx, userID, target.Rel)
	if err != nil {
		return nil, err
	}
	entry := s.fileToEntry(renamed, newName, true)
	if entry == nil {
		return nil, errors.New("重命名失败")
	}
	return entry, nil
}

func samePath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ca == cb {
		return true
	}
	// 默认大小写不敏感的平台按忽略大小写比较；Linux 上保持大小写敏感。
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(ca, cb)
	}
	return false
}

// fileRelWithin 判断 rel 是否等于 base 或位于 base 目录树内（参数均为规范化 API 路径）。
func fileRelWithin(base, rel string) bool {
	if base == "/" {
		return true
	}
	if samePath(base, rel) {
		return true
	}
	if len(rel) <= len(base) || rel[len(base)] != '/' {
		return false
	}
	return samePath(base, rel[:len(base)])
}

// fileNormalizeBatchRels 统一规范化批量路径：去重、去掉尾斜杠变体，并折叠父子重叠项，
// 避免先处理父项目录后子项已不存在导致任务中途失败或重复操作。
func fileNormalizeBatchRels(rels []string, allowConfigDir bool) ([]string, error) {
	unique := make([]string, 0, len(rels))
	seen := make(map[string]bool, len(rels))
	for _, raw := range rels {
		rel, err := fileNormalizeRelReadWith(raw, allowConfigDir)
		if err != nil {
			return nil, err
		}
		key := rel
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			key = strings.ToLower(rel)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		unique = append(unique, rel)
	}
	out := make([]string, 0, len(unique))
	for i, rel := range unique {
		contained := false
		for j, other := range unique {
			if i == j {
				continue
			}
			if fileRelWithin(other, rel) {
				contained = true
				break
			}
		}
		if !contained {
			out = append(out, rel)
		}
	}
	return out, nil
}

type fileTransferTargetInfo struct {
	Name      string
	Rel       string
	Abs       string
	Overwrite bool
}

func fileIsRealDirectory(resolved *fileResolved) bool {
	return resolved != nil && fileInfoIsRealDir(resolved.Stat)
}

func (s *serverState) fileTransferTarget(ctx context.Context, userID string, dest, source *fileResolved, desiredName, conflict string, base *fileWalkBase) (*fileTransferTargetInfo, error) {
	name := desiredName
	allowConfigDir := dest.AllowConfigDir
	rel, err := fileJoinRelReadWith(dest.Rel, name, allowConfigDir)
	if err != nil {
		return nil, err
	}
	target, err := s.fileResolveNewTargetReadWithBase(ctx, userID, rel, base)
	if err != nil {
		return nil, err
	}
	exists, _ := os.Lstat(target.Abs)
	if exists == nil {
		return &fileTransferTargetInfo{Name: name, Rel: rel, Abs: target.Abs}, nil
	}
	if conflict == "error" {
		return nil, apperr.Conflict("目标已存在同名项：" + name)
	}
	if conflict == "rename" {
		name = fileUniqueNameIn(dest.Abs, name)
		rel, err = fileJoinRelReadWith(dest.Rel, name, allowConfigDir)
		if err != nil {
			return nil, err
		}
		target, err = s.fileResolveNewTargetReadWithBase(ctx, userID, rel, base)
		if err != nil {
			return nil, err
		}
		return &fileTransferTargetInfo{Name: name, Rel: rel, Abs: target.Abs}, nil
	}
	if samePath(target.Abs, source.Abs) || samePath(target.Real, source.Real) {
		return nil, apperr.BadRequest("源和目标是同一个文件")
	}
	if fileIsWithinRoot(target.Abs, source.Abs) || fileIsWithinRoot(target.Real, source.Real) {
		return nil, apperr.BadRequest("不能覆盖包含源路径的目标目录")
	}
	if fileInfoIsRealDir(exists) && !fileIsRealDirectory(source) {
		return nil, apperr.Conflict("同名文件夹已存在，无法覆盖")
	}
	return &fileTransferTargetInfo{Name: name, Rel: rel, Abs: target.Abs, Overwrite: true}, nil
}

func (s *serverState) fileMove(ctx context.Context, userID string, rels []string, destRel, conflict string, tctx *taskRunContext) ([]string, error) {
	dest, err := s.fileResolveExistingDir(ctx, userID, destRel)
	if err != nil {
		return nil, err
	}
	rels, err = fileNormalizeBatchRels(rels, dest.AllowConfigDir)
	if err != nil {
		return nil, err
	}
	base := &fileWalkBase{root: dest.Root, rootReal: dest.RootReal, allowConfigDir: dest.AllowConfigDir}
	moved := make([]string, 0, len(rels))
	for _, rel := range rels {
		if err := tctx.ThrowIfAborted(); err != nil {
			return moved, err
		}
		if rel == "/" {
			return moved, apperr.Forbidden("不能移动根目录")
		}
		source, err := s.fileDescribeEntryWithBase(ctx, userID, rel, base)
		if err != nil {
			return moved, err
		}
		if source.Rel == "/" {
			return moved, apperr.Forbidden("不能移动根目录")
		}
		name := fileBaseNameWith(source.Rel, source.AllowConfigDir)
		if fileIsReservedRootPath(source.Rel) {
			return moved, apperr.Forbidden("系统保留目录不能移动")
		}
		if err := fileAssertCanCreateAtWith(dest.Rel, name, dest.AllowConfigDir); err != nil {
			return moved, err
		}
		if fileIsRealDirectory(source) {
			if dest.Rel == source.Rel || strings.HasPrefix(dest.Rel, source.Rel+"/") ||
				fileIsWithinRoot(source.Real, dest.Real) {
				return moved, apperr.BadRequest("不能把目录移动到自身内部")
			}
		}
		target, err := s.fileTransferTarget(ctx, userID, dest, source, name, conflict, base)
		if err != nil {
			return moved, err
		}
		runMove := func() error {
			return fileMovePath(source.Abs, target.Abs, func(from, to string) error {
				return fileCopyPath(from, to, tctx, target.Name, false)
			})
		}
		if target.Overwrite {
			if err := s.fileWithOverwrite(userID, target.Abs, runMove); err != nil {
				return moved, err
			}
		} else if source.Stat != nil && source.Stat.Mode().IsRegular() && !fileInfoIsSymlink(source.Stat) {
			if err := fileMoveFileExclusive(source.Abs, target.Abs, func(from, to string) error {
				return fileCopyPath(from, to, tctx, target.Name, true)
			}); err != nil {
				if fileIsExistsErr(err) {
					return moved, apperr.Conflict("目标已存在同名项：" + target.Name)
				}
				return moved, err
			}
		} else {
			if err := runMove(); err != nil {
				return moved, err
			}
		}
		if target.Overwrite {
			s.fileRevokeShares(ctx, userID, target.Rel)
			s.fileRemoveMetadataForPath(ctx, userID, target.Rel)
		}
		s.fileRevokeShares(ctx, userID, source.Rel)
		s.fileMoveMetadataForPath(ctx, userID, source.Rel, target.Rel)
		moved = append(moved, target.Rel)
		s.fileMarkChanged(userID, source.Rel, target.Rel)
		tctx.Add(taskProgressAdd{Items: 1, Detail: taskStrPtr("已移动 " + target.Name)})
	}
	return moved, nil
}

func (s *serverState) fileCopy(ctx context.Context, userID string, rels []string, destRel, conflict string, tctx *taskRunContext) ([]string, error) {
	dest, err := s.fileResolveExistingDir(ctx, userID, destRel)
	if err != nil {
		return nil, err
	}
	rels, err = fileNormalizeBatchRels(rels, dest.AllowConfigDir)
	if err != nil {
		return nil, err
	}
	base := &fileWalkBase{root: dest.Root, rootReal: dest.RootReal, allowConfigDir: dest.AllowConfigDir}
	copied := make([]string, 0, len(rels))
	for _, rel := range rels {
		if err := tctx.ThrowIfAborted(); err != nil {
			return copied, err
		}
		if rel == "/" {
			return copied, apperr.Forbidden("不能复制根目录")
		}
		source, err := s.fileDescribeEntryWithBase(ctx, userID, rel, base)
		if err != nil {
			return copied, err
		}
		if source.Rel == "/" {
			return copied, apperr.Forbidden("不能复制根目录")
		}
		name := fileBaseNameWith(source.Rel, source.AllowConfigDir)
		if fileIsReservedRootPath(source.Rel) {
			return copied, apperr.Forbidden("系统保留目录不能复制")
		}
		if err := fileAssertCanCreateAtWith(dest.Rel, name, dest.AllowConfigDir); err != nil {
			return copied, err
		}
		if fileIsRealDirectory(source) {
			if dest.Rel == source.Rel || strings.HasPrefix(dest.Rel, source.Rel+"/") ||
				fileIsWithinRoot(source.Real, dest.Real) {
				return copied, apperr.BadRequest("不能把目录复制到自身内部")
			}
		}
		target, err := s.fileTransferTarget(ctx, userID, dest, source, name, conflict, base)
		if err != nil {
			return copied, err
		}
		tctx.Set(taskProgressUpdate{Detail: taskStrPtr("正在复制 " + target.Name)})
		runCopy := func() error {
			return fileCopyPath(source.Abs, target.Abs, tctx, target.Name, false)
		}
		if target.Overwrite {
			if err := s.fileWithOverwrite(userID, target.Abs, runCopy); err != nil {
				return copied, err
			}
		} else if source.Stat != nil && source.Stat.Mode().IsRegular() && !fileInfoIsSymlink(source.Stat) {
			if err := fileCopyPath(source.Abs, target.Abs, tctx, target.Name, true); err != nil {
				if fileIsExistsErr(err) {
					return copied, apperr.Conflict("目标已存在同名项：" + target.Name)
				}
				return copied, err
			}
		} else {
			if err := runCopy(); err != nil {
				_ = os.RemoveAll(target.Abs)
				return copied, err
			}
		}
		if target.Overwrite {
			s.fileRevokeShares(ctx, userID, target.Rel)
			s.fileRemoveMetadataForPath(ctx, userID, target.Rel)
		}
		copied = append(copied, target.Rel)
		s.fileMarkChanged(userID, target.Rel)
		tctx.Add(taskProgressAdd{Items: 1})
	}
	return copied, nil
}

// 回收站路径分配与落盘按用户串行，避免不同用户之间相互阻塞。
var fileTrashUserLocks sync.Map

func fileTrashUserLock(userID string) *sync.Mutex {
	mu, _ := fileTrashUserLocks.LoadOrStore(userID, &sync.Mutex{})
	return mu.(*sync.Mutex)
}

func fileIndexedName(name string, index int) string {
	if dot := strings.LastIndexByte(name, '.'); dot > 0 {
		return name[:dot] + " (" + strconv.Itoa(index) + ")" + name[dot:]
	}
	return name + " (" + strconv.Itoa(index) + ")"
}

// fileUniqueTrashPath 同时检查磁盘与回收站表，避免崩溃残留记录与后续条目复用同一 trash_path。
func (s *serverState) fileUniqueTrashPath(ctx context.Context, userID, root, name string) (string, error) {
	candidate := name
	for index := 1; ; index++ {
		diskExists := false
		if _, err := os.Lstat(filepath.Join(root, candidate)); err == nil {
			diskExists = true
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		var count int64
		if err := s.db.SQL.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM file_trash WHERE user_id = ? AND trash_path = ?",
			userID, candidate).Scan(&count); err != nil {
			return "", err
		}
		if !diskExists && count == 0 {
			return candidate, nil
		}
		candidate = fileIndexedName(name, index+1)
	}
}

func (s *serverState) fileTrash(ctx context.Context, userID string, rels []string, tctx *taskRunContext) ([]string, error) {
	root, err := s.fileEnsureTrashRoot(userID)
	if err != nil {
		return nil, err
	}
	base, err := s.fileWalkBaseFor(ctx, userID)
	if err != nil {
		return nil, err
	}
	rels, err = fileNormalizeBatchRels(rels, base.allowConfigDir)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(rels))
	tctx.Set(taskProgressUpdate{
		ItemsTotal: taskI64Ptr(int64(len(rels))),
		Detail:     taskStrPtr("正在移入回收站"),
	})
	for _, rel := range rels {
		if err := tctx.ThrowIfAborted(); err != nil {
			return ids, err
		}
		if rel == "/" {
			return ids, apperr.Forbidden("不能删除根目录")
		}
		source, err := s.fileDescribeEntryWithBase(ctx, userID, rel, base)
		if err != nil {
			return ids, err
		}
		if source.Rel == "/" {
			return ids, apperr.Forbidden("不能删除根目录")
		}
		if fileIsReservedRootPath(source.Rel) {
			return ids, apperr.Forbidden("系统保留目录不能删除")
		}
		name := fileBaseNameWith(source.Rel, source.AllowConfigDir)
		idValue := id.New()
		linkInfo := source.Stat
		isRealDir := fileInfoIsRealDir(linkInfo)
		kind := "file"
		if isRealDir {
			kind = "dir"
		}
		var size int64
		if kind == "file" && linkInfo != nil {
			size = linkInfo.Size()
		}
		trashLock := fileTrashUserLock(userID)
		trashLock.Lock()
		trashPath, pathErr := s.fileUniqueTrashPath(ctx, userID, root, name)
		if pathErr != nil {
			trashLock.Unlock()
			return ids, pathErr
		}
		// 先写回收站记录再移动文件：崩溃/失败时不会出现“文件在回收站但无记录”，
		// 从而避免对账任务把用户文件当孤儿永久删除。
		if err := fileTrashInsert(ctx, s, fileTrashRow{
			ID: idValue, UserID: userID, OriginalPath: source.Rel, TrashPath: trashPath,
			Name: name, Kind: kind, Size: size, DeletedAt: time.Now().UnixMilli(),
		}); err != nil {
			trashLock.Unlock()
			return ids, err
		}
		trashAbs := filepath.Join(root, trashPath)
		if err := fileMovePath(source.Abs, trashAbs, nil); err != nil {
			_ = fileTrashDeleteById(ctx, s, userID, idValue)
			trashLock.Unlock()
			return ids, err
		}
		trashLock.Unlock()
		s.fileRevokeShares(ctx, userID, source.Rel)
		ids = append(ids, idValue)
		s.fileMarkChanged(userID, source.Rel)
		files := int64(0)
		if kind == "file" {
			files = 1
		}
		tctx.Add(taskProgressAdd{
			Items: 1, Files: files, Bytes: size,
			Detail: taskStrPtr("移入回收站 " + name),
		})
	}
	return ids, nil
}

func (s *serverState) fileRemove(ctx context.Context, userID string, rels []string, tctx *taskRunContext) (*fileRemoveResult, error) {
	type sourceItem struct {
		abs            string
		rel            string
		allowConfigDir bool
	}
	base, err := s.fileWalkBaseFor(ctx, userID)
	if err != nil {
		return nil, err
	}
	rels, err = fileNormalizeBatchRels(rels, base.allowConfigDir)
	if err != nil {
		return nil, err
	}
	tctx.Set(taskProgressUpdate{
		ItemsTotal: taskI64Ptr(int64(len(rels))),
		Detail:     taskStrPtr("正在删除"),
	})
	sources := make([]sourceItem, 0, len(rels))
	for _, rel := range rels {
		if err := tctx.ThrowIfAborted(); err != nil {
			return nil, err
		}
		if rel == "/" {
			return nil, apperr.Forbidden("不能删除根目录")
		}
		source, err := s.fileDescribeEntryWithBase(ctx, userID, rel, base)
		if err != nil {
			return nil, err
		}
		if source.Rel == "/" {
			return nil, apperr.Forbidden("不能删除根目录")
		}
		if fileIsReservedRootPath(source.Rel) {
			return nil, apperr.Forbidden("系统保留目录不能删除")
		}
		sources = append(sources, sourceItem{abs: source.Abs, rel: source.Rel, allowConfigDir: source.AllowConfigDir})
	}
	targets := make([]*fileStagedEntry, 0, len(sources))
	handedOff := false
	defer func() {
		if !handedOff {
			fileRestoreStaged(targets)
			fileReleaseStaged(targets)
		}
	}()
	for _, source := range sources {
		if err := tctx.ThrowIfAborted(); err != nil {
			return nil, err
		}
		targets = append(targets, fileStageForDelete(s, userID, source.abs, fileBaseNameWith(source.rel, source.allowConfigDir)))
	}
	result, err := fileDisposeEntries(targets, tctx)
	if err != nil {
		return nil, err
	}
	handedOff = true
	fileRestoreLeftoverStaged(targets)
	removedPaths := make([]string, 0, len(sources))
	for i, source := range sources {
		// 以实际删除结果为准：隔离区中的目录若未能彻底删除，不应清理其元数据或计入成功数。
		if _, statErr := os.Lstat(targets[i].Abs); statErr == nil {
			continue
		}
		if _, statErr := os.Lstat(source.abs); statErr == nil {
			continue
		}
		s.fileRevokeShares(ctx, userID, source.rel)
		s.fileRemoveMetadataForPath(ctx, userID, source.rel)
		removedPaths = append(removedPaths, source.rel)
	}
	if len(removedPaths) > 0 {
		s.fileMarkChanged(userID, removedPaths...)
	}
	return &fileRemoveResult{
		Removed: len(removedPaths), Files: result.Files, Bytes: result.Bytes, Failed: len(result.Failed),
	}, nil
}

func (s *serverState) fileCountTrash(ctx context.Context, userID string) (map[string]any, error) {
	total, err := fileTrashCount(ctx, s, userID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"total": total}, nil
}

func (s *serverState) fileListTrash(ctx context.Context, userID string, page, pageSize int, rawCursor string) (*fileTrashListResult, error) {
	size := pageSize
	if size < 1 {
		size = 50
	}
	if size > fileListPageMax {
		size = fileListPageMax
	}
	total, err := fileTrashCount(ctx, s, userID)
	if err != nil {
		return nil, err
	}
	if rawCursor != "" {
		values, err := cursor.Decode(rawCursor, "files:trash")
		if err != nil {
			return nil, err
		}
		if len(values) != 2 {
			return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
		}
		deletedAt, ok1 := fileCursorNumber(values[0])
		idValue, ok2 := values[1].(string)
		if !ok1 || !ok2 {
			return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
		}
		rows, err := fileTrashListAfter(ctx, s, userID, size+1, deletedAt, idValue)
		if err != nil {
			return nil, err
		}
		items := make([]fileTrashItem, 0, len(rows))
		for _, row := range rows {
			items = append(items, fileTrashItem{
				ID: row.ID, Name: row.Name, OriginalPath: row.OriginalPath,
				Kind: row.Kind, Size: row.Size, DeletedAt: row.DeletedAt,
			})
		}
		var nextCursor *string
		if len(items) > size {
			items = items[:size]
			last := items[len(items)-1]
			value, _ := cursor.Encode("files:trash", []cursor.Value{last.DeletedAt, last.ID})
			nextCursor = &value
		}
		return &fileTrashListResult{Items: items, Total: total, Page: 1, PageSize: size, NextCursor: nextCursor}, nil
	}
	current := page
	if current < 1 {
		current = 1
	}
	maxPage := 1
	if total > 0 {
		maxPage = (total + size - 1) / size
	}
	if current > maxPage {
		current = maxPage
	}
	rows, err := fileTrashListPage(ctx, s, userID, size, (current-1)*size)
	if err != nil {
		return nil, err
	}
	items := make([]fileTrashItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, fileTrashItem{
			ID: row.ID, Name: row.Name, OriginalPath: row.OriginalPath,
			Kind: row.Kind, Size: row.Size, DeletedAt: row.DeletedAt,
		})
	}
	var nextCursor *string
	if len(items) > 0 && current*size < total {
		last := items[len(items)-1]
		value, _ := cursor.Encode("files:trash", []cursor.Value{last.DeletedAt, last.ID})
		nextCursor = &value
	}
	return &fileTrashListResult{Items: items, Total: total, Page: current, PageSize: size, NextCursor: nextCursor}, nil
}

func (s *serverState) fileEnsureDirChain(ctx context.Context, userID, relDir string) error {
	base, err := s.fileWalkBaseFor(ctx, userID)
	if err != nil {
		return err
	}
	return s.fileEnsureDirChainWithBase(ctx, userID, relDir, base)
}

// fileEnsureDirChainWithBase 自顶向下逐段检查并创建目录，避免每一级都从根重新解析。
func (s *serverState) fileEnsureDirChainWithBase(ctx context.Context, userID, relDir string, base *fileWalkBase) error {
	if base == nil {
		resolved, err := s.fileWalkBaseFor(ctx, userID)
		if err != nil {
			return err
		}
		base = resolved
	}
	allowConfigDir := base.allowConfigDir
	normalized, err := fileNormalizeRelReadWith(relDir, allowConfigDir)
	if err != nil {
		return err
	}
	currentRel := "/"
	currentAbs := base.root
	for _, seg := range strings.Split(normalized, "/") {
		if seg == "" {
			continue
		}
		currentRel, err = fileJoinRelReadWith(currentRel, seg, allowConfigDir)
		if err != nil {
			return err
		}
		currentAbs = filepath.Join(currentAbs, seg)
		info, lerr := os.Lstat(currentAbs)
		if lerr != nil {
			if !errors.Is(lerr, fs.ErrNotExist) {
				return lerr
			}
			if err := os.Mkdir(currentAbs, 0o755); err != nil && !fileIsExistsErr(err) {
				return err
			}
			real, rerr := fileResolveRealPath(currentAbs, 0)
			if rerr != nil {
				return apperr.BadRequest("路径中包含非目录")
			}
			if !fileIsWithinRoot(base.rootReal, real) {
				return apperr.Forbidden("符号链接指向可访问目录之外")
			}
			if err := fileCheckRealAccess(base.rootReal, real, allowConfigDir); err != nil {
				return err
			}
			continue
		}
		real, rerr := fileResolveRealPath(currentAbs, 0)
		if rerr != nil {
			return apperr.BadRequest("路径中包含非目录")
		}
		if !fileIsWithinRoot(base.rootReal, real) {
			return apperr.Forbidden("符号链接指向可访问目录之外")
		}
		if err := fileCheckRealAccess(base.rootReal, real, allowConfigDir); err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			targetInfo, serr := os.Stat(currentAbs)
			if serr != nil || !targetInfo.IsDir() {
				return apperr.BadRequest("路径中包含非目录")
			}
		} else if !info.IsDir() {
			return apperr.BadRequest("路径中包含非目录")
		}
	}
	return nil
}

func (s *serverState) fileRestore(ctx context.Context, userID, idValue, conflict string) (string, error) {
	return s.fileRestoreWithBase(ctx, userID, idValue, conflict, nil)
}

func (s *serverState) fileRestoreWithBase(ctx context.Context, userID, idValue, conflict string, base *fileWalkBase) (string, error) {
	row, err := fileTrashFindOwned(ctx, s, userID, idValue)
	if err != nil {
		return "", err
	}
	if row == nil {
		return "", apperr.NotFound("回收站条目不存在")
	}
	root, err := s.fileEnsureTrashRoot(userID)
	if err != nil {
		return "", err
	}
	sourceAbs := filepath.Join(root, row.TrashPath)
	source, err := os.Lstat(sourceAbs)
	if err != nil || source == nil {
		_ = fileTrashDeleteById(ctx, s, userID, idValue)
		return "", apperr.NotFound("回收站文件已丢失")
	}
	if base == nil {
		resolvedBase, berr := s.fileWalkBaseFor(ctx, userID)
		if berr != nil {
			return "", berr
		}
		base = resolvedBase
	}
	allowConfigDir := base.allowConfigDir
	parentRelPath, err := fileParentRelWith(row.OriginalPath, allowConfigDir)
	if err != nil {
		return "", err
	}
	if err := s.fileEnsureDirChainWithBase(ctx, userID, parentRelPath, base); err != nil {
		return "", err
	}
	target, err := s.fileResolveNewTargetReadWithBase(ctx, userID, row.OriginalPath, base)
	if err != nil {
		return "", err
	}
	exists, _ := os.Lstat(target.Abs)
	overwrite := false
	if exists != nil {
		if conflict == "error" {
			return "", apperr.Conflict("原位置已有同名文件")
		}
		if conflict == "rename" {
			name := fileUniqueNameIn(filepath.Dir(target.Abs), row.Name)
			targetRel, err := fileJoinRelReadWith(parentRelPath, name, allowConfigDir)
			if err != nil {
				return "", err
			}
			target, err = s.fileResolveNewTargetReadWithBase(ctx, userID, targetRel, base)
			if err != nil {
				return "", err
			}
		} else {
			sourceIsRealDir := fileInfoIsRealDir(source)
			if fileInfoIsRealDir(exists) && !sourceIsRealDir {
				return "", apperr.Conflict("原位置已有同名文件夹，无法覆盖")
			}
			overwrite = true
		}
	}
	runMove := func() error {
		return fileMovePath(sourceAbs, target.Abs, nil)
	}
	if overwrite {
		if err := s.fileWithOverwrite(userID, target.Abs, runMove); err != nil {
			return "", err
		}
	} else if source.Mode().IsRegular() && !fileInfoIsSymlink(source) {
		if err := fileMoveFileExclusive(sourceAbs, target.Abs, nil); err != nil {
			if fileIsExistsErr(err) {
				return "", apperr.Conflict("原位置已有同名文件")
			}
			return "", err
		}
	} else {
		if err := runMove(); err != nil {
			return "", err
		}
	}
	if overwrite {
		s.fileRevokeShares(ctx, userID, target.Rel)
		s.fileRemoveMetadataForPath(ctx, userID, target.Rel)
	}
	_ = fileTrashDeleteById(ctx, s, userID, idValue)
	s.fileMarkChanged(userID, target.Rel)
	return target.Rel, nil
}

func (s *serverState) filePurge(ctx context.Context, userID, idValue string, tctx *taskRunContext) error {
	row, err := fileTrashFindOwned(ctx, s, userID, idValue)
	if err != nil {
		return err
	}
	if row == nil {
		return apperr.NotFound("回收站条目不存在")
	}
	root, err := s.fileTrashRoot(userID)
	if err != nil {
		return err
	}
	abs := filepath.Join(root, row.TrashPath)
	staged := fileStageForDelete(s, userID, abs, row.Name)
	defer fileReleaseStaged([]*fileStagedEntry{staged})
	if tctx != nil {
		tctx.Set(taskProgressUpdate{
			ItemsTotal: taskI64Ptr(1),
			Detail:     taskStrPtr("正在彻底删除 " + row.Name),
		})
		if _, err := fileDisposeEntries([]*fileStagedEntry{staged}, tctx); err != nil {
			return err
		}
	} else if _, err := fileDeleteTree(nil, staged.Abs, staged.Label, false); err != nil {
		fileRestoreStaged([]*fileStagedEntry{staged})
		return err
	}
	fileRestoreLeftoverStaged([]*fileStagedEntry{staged})
	if _, statErr := os.Lstat(abs); statErr == nil {
		return apperr.New("DELETE_FAILED", "彻底删除失败", 500, "回收站文件删除失败，请稍后重试")
	}
	if err := fileTrashDeleteById(ctx, s, userID, idValue); err != nil {
		return err
	}
	s.fileRemoveMetadataForPath(ctx, userID, row.OriginalPath)
	s.fileMarkChanged(userID)
	return nil
}

func (s *serverState) fileRedactPathError(err error) string {
	if err == nil {
		return ""
	}
	raw := err.Error()
	dataDir := s.paths.DataDir
	if dataDir == "" {
		dataDir = s.env.DataDir
	}
	if dataDir != "" {
		raw = strings.ReplaceAll(raw, dataDir, "[data]")
	}
	return truncateString(raw, 1000)
}

func (s *serverState) fileRestoreMany(ctx context.Context, userID string, ids []string, conflict string, tctx *taskRunContext) (map[string]any, error) {
	tctx.Set(taskProgressUpdate{
		ItemsTotal: taskI64Ptr(int64(len(ids))),
		Detail:     taskStrPtr("正在恢复"),
	})
	base, err := s.fileWalkBaseFor(ctx, userID)
	if err != nil {
		return nil, err
	}
	restored := make([]string, 0, len(ids))
	failed := make([]map[string]string, 0)
	for _, idValue := range ids {
		if err := tctx.ThrowIfAborted(); err != nil {
			return nil, err
		}
		path, err := s.fileRestoreWithBase(ctx, userID, idValue, conflict, base)
		if err != nil {
			failed = append(failed, map[string]string{"id": idValue, "error": s.fileRedactPathError(err)})
			continue
		}
		restored = append(restored, path)
		tctx.Add(taskProgressAdd{Items: 1, Detail: taskStrPtr("恢复 " + fileBaseNameWith(path, base.allowConfigDir))})
	}
	return map[string]any{"restored": restored, "failed": failed}, nil
}

func (s *serverState) filePurgeMany(ctx context.Context, userID string, ids []string, tctx *taskRunContext) (map[string]any, error) {
	tctx.Set(taskProgressUpdate{
		ItemsTotal: taskI64Ptr(int64(len(ids))),
		Detail:     taskStrPtr("正在彻底删除"),
	})
	type purgeItem struct {
		id   string
		row  *fileTrashRow
		abs  string
		item *fileStagedEntry
	}
	items := make([]purgeItem, 0, len(ids))
	failed := make([]map[string]string, 0)
	targets := make([]*fileStagedEntry, 0, len(ids))
	handedOff := false
	defer func() {
		if !handedOff {
			fileRestoreStaged(targets)
			fileReleaseStaged(targets)
		}
	}()
	for _, idValue := range ids {
		if err := tctx.ThrowIfAborted(); err != nil {
			return nil, err
		}
		row, err := fileTrashFindOwned(ctx, s, userID, idValue)
		if err != nil {
			return nil, err
		}
		if row == nil {
			failed = append(failed, map[string]string{"id": idValue, "error": "回收站条目不存在"})
			continue
		}
		root, err := s.fileTrashRoot(userID)
		if err != nil {
			return nil, err
		}
		abs := filepath.Join(root, row.TrashPath)
		staged := fileStageForDelete(s, userID, abs, row.Name)
		items = append(items, purgeItem{id: idValue, row: row, abs: abs, item: staged})
		targets = append(targets, staged)
	}
	if len(targets) > 0 {
		if _, err := fileDisposeEntries(targets, tctx); err != nil {
			return nil, err
		}
	}
	handedOff = true
	fileRestoreLeftoverStaged(targets)
	purged := make([]string, 0, len(items))
	for _, it := range items {
		if _, statErr := os.Lstat(it.abs); statErr == nil {
			failed = append(failed, map[string]string{"id": it.id, "error": "彻底删除失败"})
			continue
		}
		if err := fileTrashDeleteById(ctx, s, userID, it.id); err != nil {
			failed = append(failed, map[string]string{"id": it.id, "error": err.Error()})
			continue
		}
		s.fileRemoveMetadataForPath(ctx, userID, it.row.OriginalPath)
		purged = append(purged, it.id)
	}
	if len(purged) > 0 {
		s.fileMarkChanged(userID)
	}
	return map[string]any{"purged": purged, "failed": failed}, nil
}

func (s *serverState) fileEmptyTrash(ctx context.Context, userID string, tctx *taskRunContext) error {
	root, err := s.fileEnsureTrashRoot(userID)
	if err != nil {
		return err
	}
	entries, _ := os.ReadDir(root)
	rows, err := fileTrashListByUser(ctx, s, userID)
	if err != nil {
		return err
	}
	targets := make([]*fileStagedEntry, 0, len(entries)+len(rows))
	handedOff := false
	defer func() {
		if !handedOff {
			fileRestoreStaged(targets)
			fileReleaseStaged(targets)
		}
	}()
	seenPaths := make(map[string]bool, len(rows))
	for _, row := range rows {
		seenPaths[row.TrashPath] = true
		if err := tctx.ThrowIfAborted(); err != nil {
			return err
		}
		abs := filepath.Join(root, row.TrashPath)
		if _, statErr := os.Lstat(abs); statErr != nil {
			continue
		}
		targets = append(targets, fileStageForDelete(s, userID, abs, row.Name))
	}
	for _, entry := range entries {
		if err := tctx.ThrowIfAborted(); err != nil {
			return err
		}
		name := entry.Name()
		if name == filePurgeDirName || seenPaths[name] {
			continue
		}
		targets = append(targets, fileStageForDelete(s, userID, filepath.Join(root, name), name))
	}
	// 先物理删除，成功后再删数据库记录；取消或失败时保留未处理条目及其恢复记录。
	if len(targets) > 0 {
		if _, err := fileDisposeEntries(targets, tctx); err != nil {
			return err
		}
	}
	handedOff = true
	fileRestoreLeftoverStaged(targets)
	changed := false
	for _, row := range rows {
		if err := tctx.ThrowIfAborted(); err != nil {
			return err
		}
		abs := filepath.Join(root, row.TrashPath)
		if _, statErr := os.Lstat(abs); statErr == nil {
			continue
		}
		if err := fileTrashDeleteById(ctx, s, userID, row.ID); err != nil {
			return err
		}
		s.fileRemoveMetadataForPath(ctx, userID, row.OriginalPath)
		changed = true
	}
	if changed {
		s.fileMarkChanged(userID)
	}
	s.fileCollectQuarantineGarbage(ctx, userID)
	_, _ = s.fileEnsureTrashRoot(userID)
	return nil
}

func fileAbort(ctx context.Context, tctx *taskRunContext) error {
	if err := tctx.ThrowIfAborted(); err != nil {
		return err
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return nil
}

func (s *serverState) fileDirectorySize(ctx context.Context, userID, rel string, tctx *taskRunContext) (*fileDirSizeResult, error) {
	start, err := s.fileDescribeEntry(ctx, userID, rel)
	if err != nil {
		return nil, err
	}
	if start.Stat != nil && fileInfoIsSymlink(start.Stat) {
		return &fileDirSizeResult{Path: start.Rel, Size: start.Stat.Size(), Files: 1, Dirs: 0}, nil
	}
	stack := []string{start.Abs}
	const maxEntries = 200000
	const timeBudget = 30 * time.Second
	startedAt := time.Now()
	visited := 0
	var size, files, dirs int64
	for len(stack) > 0 {
		if err := fileAbort(ctx, tctx); err != nil {
			return nil, err
		}
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		dirs++
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			if err := fileAbort(ctx, tctx); err != nil {
				return nil, err
			}
			visited++
			if visited > maxEntries || time.Since(startedAt) > timeBudget {
				return nil, apperr.BadRequest("目录层级或文件数量过多，无法在限定时间内完成统计")
			}
			abs := filepath.Join(dir, entry.Name())
			info, err := os.Lstat(abs)
			if err != nil || info == nil {
				continue
			}
			if fileInfoIsSymlink(info) {
				bytes := info.Size()
				size += bytes
				files++
				tctx.Add(taskProgressAdd{Files: 1, Bytes: bytes, Detail: taskStrPtr(entry.Name())})
			} else if info.IsDir() {
				stack = append(stack, abs)
			} else if info.Mode().IsRegular() {
				bytes := info.Size()
				size += bytes
				files++
				tctx.Add(taskProgressAdd{Files: 1, Bytes: bytes, Detail: taskStrPtr(entry.Name())})
			}
		}
	}
	return &fileDirSizeResult{Path: start.Rel, Size: size, Files: files, Dirs: dirs}, nil
}

func (s *serverState) fileSetMode(ctx context.Context, userID string, rels []string, mode string, recursive bool, tctx *taskRunContext) (map[string]any, error) {
	if len(mode) != 3 {
		return nil, apperr.BadRequest("权限必须是三位八进制数字")
	}
	bits, err := strconv.ParseInt(mode, 8, 32)
	if err != nil {
		return nil, apperr.BadRequest("权限必须是三位八进制数字")
	}
	var count int64
	var apply func(abs string) error
	apply = func(abs string) error {
		if err := tctx.ThrowIfAborted(); err != nil {
			return err
		}
		info, err := os.Lstat(abs)
		if err != nil || info == nil {
			return nil
		}
		if !fileInfoIsSymlink(info) {
			if err := os.Chmod(abs, os.FileMode(bits)); err != nil {
				return err
			}
			count++
			tctx.Add(taskProgressAdd{
				Files: 1, Detail: taskStrPtr("正在设置权限：" + filepath.Base(abs)),
			})
		}
		if recursive && fileInfoIsRealDir(info) {
			entries, _ := os.ReadDir(abs)
			for _, entry := range entries {
				if fileDirEntryIsSymlink(entry) {
					continue
				}
				if err := apply(filepath.Join(abs, entry.Name())); err != nil {
					return err
				}
			}
		}
		return nil
	}
	base, err := s.fileWalkBaseFor(ctx, userID)
	if err != nil {
		return nil, err
	}
	rels, err = fileNormalizeBatchRels(rels, base.allowConfigDir)
	if err != nil {
		return nil, err
	}
	for _, rel := range rels {
		if err := tctx.ThrowIfAborted(); err != nil {
			return nil, err
		}
		resolved, err := s.fileResolveExistingWithBase(ctx, userID, rel, base)
		if err != nil {
			return nil, err
		}
		if resolved.Rel == "/" {
			return nil, apperr.Forbidden("不能修改根目录权限")
		}
		if err := apply(resolved.Abs); err != nil {
			return nil, err
		}
	}
	if count > 0 {
		s.fileMarkChanged(userID, rels...)
	}
	return map[string]any{"count": count}, nil
}

func fileIsChownUnsupported(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrPermission) || errors.Is(err, errors.ErrUnsupported) ||
		errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOSYS) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not supported") || strings.Contains(msg, "operation not permitted") ||
		strings.Contains(msg, "invalid argument") || strings.Contains(msg, "not implemented") ||
		strings.Contains(msg, "privilege")
}

func (s *serverState) fileSetOwner(ctx context.Context, userID string, rels []string, uid, gid int, recursive bool, tctx *taskRunContext) (map[string]any, error) {
	var count int64
	var apply func(abs string) error
	owned := func(abs string) error {
		if err := os.Lchown(abs, uid, gid); err != nil {
			if fileIsChownUnsupported(err) {
				return apperr.BadRequest("当前系统或运行权限不支持修改所属用户")
			}
			return err
		}
		count++
		tctx.Add(taskProgressAdd{
			Files: 1, Detail: taskStrPtr("正在设置所属用户：" + filepath.Base(abs)),
		})
		return nil
	}
	apply = func(abs string) error {
		if err := tctx.ThrowIfAborted(); err != nil {
			return err
		}
		info, err := os.Lstat(abs)
		if err != nil || info == nil || fileInfoIsSymlink(info) {
			return nil
		}
		if err := owned(abs); err != nil {
			return err
		}
		if recursive && fileInfoIsRealDir(info) {
			entries, _ := os.ReadDir(abs)
			for _, entry := range entries {
				if fileDirEntryIsSymlink(entry) {
					continue
				}
				if err := apply(filepath.Join(abs, entry.Name())); err != nil {
					return err
				}
			}
		}
		return nil
	}
	base, err := s.fileWalkBaseFor(ctx, userID)
	if err != nil {
		return nil, err
	}
	rels, err = fileNormalizeBatchRels(rels, base.allowConfigDir)
	if err != nil {
		return nil, err
	}
	for _, rel := range rels {
		if err := tctx.ThrowIfAborted(); err != nil {
			return nil, err
		}
		resolved, err := s.fileResolveExistingWithBase(ctx, userID, rel, base)
		if err != nil {
			return nil, err
		}
		if resolved.Rel == "/" {
			return nil, apperr.Forbidden("不能修改根目录所属用户")
		}
		if err := apply(resolved.Abs); err != nil {
			return nil, err
		}
	}
	if count > 0 {
		s.fileMarkChanged(userID, rels...)
	}
	return map[string]any{"count": count}, nil
}

type fileDownloadTarget struct {
	Abs  string
	Name string
	Rel  string
}

func (s *serverState) fileResolveDownload(ctx context.Context, userID, rel string) (*fileDownloadTarget, error) {
	resolved, err := s.fileResolveExisting(ctx, userID, rel)
	if err != nil {
		return nil, err
	}
	if resolved.TargetStat == nil || !resolved.TargetStat.Mode().IsRegular() {
		return nil, apperr.BadRequest("不是文件")
	}
	return &fileDownloadTarget{
		Abs: resolved.Real, Name: fileBaseNameWith(resolved.Rel, resolved.AllowConfigDir), Rel: resolved.Rel,
	}, nil
}
