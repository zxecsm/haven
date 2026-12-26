package httpapi

import (
	"path"
	"strings"
	"sync"
	"time"
)

const (
	fileChangeFlushDelay = 120 * time.Millisecond
	fileChangeMaxPaths   = 200
)

type fileChangePending struct {
	paths map[string]struct{}
	timer *time.Timer
}

// fileChangeNotifier 按用户聚合文件变更并在短延迟后推送一次 files 事件，
// 避免批量操作逐条推送造成实时通道风暴。
type fileChangeNotifier struct {
	mu       sync.Mutex
	pending  map[string]*fileChangePending
	delay    time.Duration
	push     func(userID string, data any)
	revision func(userID string) int64
}

func newFileChangeNotifier(push func(userID string, data any), revision func(userID string) int64) *fileChangeNotifier {
	return &fileChangeNotifier{
		pending:  map[string]*fileChangePending{},
		delay:    fileChangeFlushDelay,
		push:     push,
		revision: revision,
	}
}

func fileCleanEventPath(raw string) string {
	if raw == "" {
		return ""
	}
	return path.Clean("/" + strings.TrimPrefix(raw, "/"))
}

func (n *fileChangeNotifier) notify(userID string, paths ...string) {
	if n == nil || userID == "" {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	entry := n.pending[userID]
	if entry == nil {
		entry = &fileChangePending{paths: map[string]struct{}{}}
		n.pending[userID] = entry
		entry.timer = time.AfterFunc(n.delay, func() { n.flush(userID) })
	}
	for _, raw := range paths {
		if cleaned := fileCleanEventPath(raw); cleaned != "" {
			entry.paths[cleaned] = struct{}{}
		}
	}
}

func (n *fileChangeNotifier) flush(userID string) {
	if n == nil {
		return
	}
	n.mu.Lock()
	entry := n.pending[userID]
	if entry == nil {
		n.mu.Unlock()
		return
	}
	delete(n.pending, userID)
	paths := make([]string, 0, len(entry.paths))
	for p := range entry.paths {
		paths = append(paths, p)
	}
	truncated := false
	if len(paths) > fileChangeMaxPaths {
		paths = paths[:fileChangeMaxPaths]
		truncated = true
	}
	n.mu.Unlock()

	dirs := make([]string, 0, len(paths))
	seenDirs := make(map[string]struct{}, len(paths))
	for _, p := range paths {
		dir := path.Dir(p)
		if dir == "" {
			dir = "/"
		}
		if _, ok := seenDirs[dir]; ok {
			continue
		}
		seenDirs[dir] = struct{}{}
		dirs = append(dirs, dir)
	}
	payload := map[string]any{
		"type": "files-changed",
		"dirs": dirs,
		"rev":  int64(0),
	}
	if len(paths) > 0 {
		payload["paths"] = paths
	} else {
		payload["full"] = true
	}
	if truncated {
		payload["truncated"] = true
	}
	if n.revision != nil {
		payload["rev"] = n.revision(userID)
	}
	if n.push != nil {
		n.push(userID, payload)
	}
}

// fileMarkChanged 同时提升搜索修订号并通知在线终端刷新受影响的目录。
func (s *serverState) fileMarkChanged(userID string, paths ...string) {
	if s == nil || userID == "" {
		return
	}
	bumpFilesRevision(userID)
	if s.fileEvents != nil {
		s.fileEvents.notify(userID, paths...)
	}
}
