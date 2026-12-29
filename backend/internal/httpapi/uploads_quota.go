package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/shirou/gopsutil/v4/disk"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

const (
	uploadDefaultMaxSessionsPerUser            = 20
	uploadDefaultMaxStagingBytesPerUser  int64 = 20 * 1024 * 1024 * 1024
	uploadDefaultMaxStagingBytesTotal    int64 = 100 * 1024 * 1024 * 1024
	uploadDefaultMinFreeDiskBytes        int64 = 5 * 1024 * 1024 * 1024
	uploadDefaultMaxSessionLifetimeHours       = 24
)

type uploadStagingLimits struct {
	MaxSessionsPerUser     int
	MaxStagingBytesPerUser int64
	MaxStagingBytesTotal   int64
	MinFreeDiskBytes       int64
	MaxSessionLifetimeMs   int64
}

type uploadQuotaUser struct {
	sessions int
	bytes    int64
}

// uploadQuotaLedger 记录当前进程内所有未完成上传会话的预留额度。
// 每个会话在 uploadInit 时按声明大小预留，完成、取消、过期清理或删除用户时释放。
type uploadQuotaLedger struct {
	mu         sync.Mutex
	loaded     bool
	users      map[string]*uploadQuotaUser
	totalBytes int64
}

// uploadDiskFreeFn 可在测试中替换以模拟磁盘剩余空间。
var uploadDiskFreeFn = func(path string) (int64, bool) {
	usage, err := disk.Usage(path)
	if err != nil || usage == nil {
		return 0, false
	}
	return int64(usage.Free), true
}

func (s *serverState) uploadStagingLimits() uploadStagingLimits {
	out := uploadStagingLimits{
		MaxSessionsPerUser:     uploadDefaultMaxSessionsPerUser,
		MaxStagingBytesPerUser: uploadDefaultMaxStagingBytesPerUser,
		MaxStagingBytesTotal:   uploadDefaultMaxStagingBytesTotal,
		MinFreeDiskBytes:       uploadDefaultMinFreeDiskBytes,
		MaxSessionLifetimeMs:   int64(uploadDefaultMaxSessionLifetimeHours) * 60 * 60 * 1000,
	}
	if s == nil || s.config == nil {
		return out
	}
	cur := s.config.Get().Uploads
	out.MaxSessionsPerUser = positiveInt(cur.MaxSessionsPerUser, out.MaxSessionsPerUser)
	out.MaxStagingBytesPerUser = positiveInt64(cur.MaxStagingBytesPerUser, out.MaxStagingBytesPerUser)
	out.MaxStagingBytesTotal = positiveInt64(cur.MaxStagingBytesTotal, out.MaxStagingBytesTotal)
	if cur.MinFreeDiskBytes >= 0 {
		out.MinFreeDiskBytes = cur.MinFreeDiskBytes
	}
	lifetimeHours := positiveInt(cur.MaxSessionLifetimeHours, uploadDefaultMaxSessionLifetimeHours)
	out.MaxSessionLifetimeMs = int64(lifetimeHours) * 60 * 60 * 1000
	return out
}

func (s *serverState) uploadSessionExpired(meta *uploadMeta, now int64) bool {
	if meta == nil || meta.CreatedAt <= 0 {
		return false
	}
	lim := s.uploadStagingLimits()
	if lim.MaxSessionLifetimeMs <= 0 {
		return false
	}
	return now-meta.CreatedAt >= lim.MaxSessionLifetimeMs
}

func uploadExpiredError() error {
	return apperr.New("UPLOAD_EXPIRED", "上传会话已过期", http.StatusGone, "上传会话已超过最长保留时间，请重新发起上传")
}

func uploadQuotaError(detail string) error {
	return apperr.New("UPLOAD_QUOTA", "暂存空间不足", http.StatusInsufficientStorage, detail)
}

func uploadDiskFullError() error {
	return apperr.New("UPLOAD_DISK_FULL", "磁盘空间不足", http.StatusInsufficientStorage, "服务器磁盘剩余空间不足，请稍后再试")
}

func (s *serverState) uploadQuotaEnsureLoadedLocked() {
	q := &s.uploadQuota
	if q.loaded {
		return
	}
	q.loaded = true
	if q.users == nil {
		q.users = map[string]*uploadQuotaUser{}
	}
	q.totalBytes = 0
	entries, err := os.ReadDir(s.paths.UploadsDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		userID := entry.Name()
		if !uploadUserIDPattern.MatchString(userID) {
			continue
		}
		sessions, bytes := uploadScanUserUsage(filepath.Join(s.paths.UploadsDir, userID), userID)
		if sessions == 0 && bytes == 0 {
			continue
		}
		q.users[userID] = &uploadQuotaUser{sessions: sessions, bytes: bytes}
		q.totalBytes += bytes
	}
}

// uploadReserveQuota 在创建会话前原子检查并预留单用户会话数、用户/全局字节配额与磁盘余量。
func (s *serverState) uploadReserveQuota(userID string, size int64) error {
	if size < 0 {
		size = 0
	}
	lim := s.uploadStagingLimits()
	q := &s.uploadQuota
	q.mu.Lock()
	defer q.mu.Unlock()
	s.uploadQuotaEnsureLoadedLocked()
	if q.users == nil {
		q.users = map[string]*uploadQuotaUser{}
	}
	u := q.users[userID]
	if u == nil {
		u = &uploadQuotaUser{}
		q.users[userID] = u
	}
	if lim.MaxSessionsPerUser > 0 && u.sessions >= lim.MaxSessionsPerUser {
		if u.sessions == 0 && u.bytes == 0 {
			delete(q.users, userID)
		}
		return apperr.New("UPLOAD_SESSION_LIMIT", "上传会话数已达上限", http.StatusTooManyRequests,
			fmt.Sprintf("同时进行的上传不能超过 %d 个，请等待现有上传完成或取消", lim.MaxSessionsPerUser))
	}
	if lim.MaxStagingBytesPerUser > 0 && u.bytes+size > lim.MaxStagingBytesPerUser {
		if u.sessions == 0 && u.bytes == 0 {
			delete(q.users, userID)
		}
		return uploadQuotaError(fmt.Sprintf("未完成的上传占用空间不能超过 %s，请完成或取消已有上传", uploadFormatBytes(lim.MaxStagingBytesPerUser)))
	}
	if lim.MaxStagingBytesTotal > 0 && q.totalBytes+size > lim.MaxStagingBytesTotal {
		if u.sessions == 0 && u.bytes == 0 {
			delete(q.users, userID)
		}
		return uploadQuotaError("服务器暂存空间不足，请稍后再试")
	}
	if lim.MinFreeDiskBytes > 0 {
		if free, ok := uploadDiskFreeFn(s.paths.UploadsDir); ok && free < lim.MinFreeDiskBytes+size {
			if u.sessions == 0 && u.bytes == 0 {
				delete(q.users, userID)
			}
			return uploadDiskFullError()
		}
	}
	u.sessions++
	u.bytes += size
	q.totalBytes += size
	return nil
}

func (s *serverState) uploadReleaseQuota(userID string, sessions int, bytes int64) {
	if sessions <= 0 && bytes <= 0 {
		return
	}
	q := &s.uploadQuota
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.loaded {
		return
	}
	u := q.users[userID]
	if u == nil {
		return
	}
	if sessions > 0 {
		u.sessions -= sessions
		if u.sessions < 0 {
			u.sessions = 0
		}
	}
	if bytes > 0 {
		u.bytes -= bytes
		if u.bytes < 0 {
			u.bytes = 0
		}
		q.totalBytes -= bytes
		if q.totalBytes < 0 {
			q.totalBytes = 0
		}
	}
	if u.sessions == 0 && u.bytes == 0 {
		delete(q.users, userID)
	}
}

func (s *serverState) uploadForgetUserQuota(userID string) {
	q := &s.uploadQuota
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.loaded || q.users == nil {
		return
	}
	u := q.users[userID]
	if u == nil {
		return
	}
	q.totalBytes -= u.bytes
	if q.totalBytes < 0 {
		q.totalBytes = 0
	}
	delete(q.users, userID)
}

func uploadSessionGroups(entries []os.DirEntry) map[string][]string {
	groups := map[string][]string{}
	for _, entry := range entries {
		name := entry.Name()
		for _, suffix := range []string{".part", ".json", ".hash"} {
			if strings.HasSuffix(name, suffix) {
				base := strings.TrimSuffix(name, suffix)
				if id.IsUlid(base) {
					groups[base] = append(groups[base], name)
				}
				break
			}
		}
	}
	return groups
}

func uploadReadSessionMetaFile(dir, base, userID string) (*uploadMeta, bool) {
	raw, err := os.ReadFile(filepath.Join(dir, base+".json"))
	if err != nil {
		return nil, false
	}
	var meta uploadMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return nil, false
	}
	if meta.ID != base || meta.UserID != userID {
		return nil, false
	}
	return &meta, true
}

func uploadScanUserUsage(dir, userID string) (int, int64) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0
	}
	groups := uploadSessionGroups(entries)
	sessions := 0
	var bytes int64
	for base := range groups {
		sessions++
		if meta, ok := uploadReadSessionMetaFile(dir, base, userID); ok {
			bytes += meta.Size
		} else {
			bytes += uploadSizeOf(filepath.Join(dir, base+".part"))
		}
	}
	return sessions, bytes
}

// uploadSessionStale 判断会话是否应清理：优先按 CreatedAt 的绝对寿命，其次按文件 mtime 的空闲时长。
func uploadSessionStale(dir, userID, base string, now, staleMs, lifetimeMs int64) bool {
	if meta, ok := uploadReadSessionMetaFile(dir, base, userID); ok {
		if lifetimeMs > 0 && meta.CreatedAt > 0 && now-meta.CreatedAt >= lifetimeMs {
			return true
		}
	}
	var latest int64
	for _, suffix := range []string{".part", ".json", ".hash"} {
		info, err := os.Lstat(filepath.Join(dir, base+suffix))
		if err != nil {
			continue
		}
		if ts := info.ModTime().UnixMilli(); ts > latest {
			latest = ts
		}
	}
	if latest == 0 {
		return false
	}
	return now-latest >= staleMs
}

func uploadNowMs() int64 { return timeutil.NowMs() }
