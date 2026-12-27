package httpapi

import (
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	loginGuardResetAfterMs    int64 = 30 * 60_000
	loginGuardBaseDelayMs     int64 = 250
	loginGuardMaxDelayMs      int64 = 3000
	loginGuardMaxEntries            = 10_000
	loginGuardPruneIntervalMs int64 = 60_000
	loginGuardTrimTarget            = loginGuardMaxEntries * 4 / 5
)

type loginAttemptEntry struct {
	failures      int
	lastFailureAt int64
}

type loginGuard struct {
	mu          sync.Mutex
	attempts    map[string]*loginAttemptEntry
	lastPruneAt int64
	sleep       func(time.Duration)
}

func newLoginGuard() *loginGuard {
	return &loginGuard{
		attempts: make(map[string]*loginAttemptEntry),
		sleep:    time.Sleep,
	}
}

// loginGuardKey 按「用户名 + 来源 IP」隔离失败计数，避免攻击者从其他 IP 拖慢目标账号的登录。
func loginGuardKey(username, ip string) string {
	return strings.ToLower(strings.TrimSpace(username)) + "\x00" + strings.TrimSpace(ip)
}

func loginGuardDelay(failures int) int64 {
	if failures <= 0 {
		return 0
	}
	delay := loginGuardBaseDelayMs
	for i := 1; i < failures; i++ {
		delay *= 2
		if delay >= loginGuardMaxDelayMs {
			return loginGuardMaxDelayMs
		}
	}
	if delay > loginGuardMaxDelayMs {
		return loginGuardMaxDelayMs
	}
	return delay
}

// pruneLocked 周期性清理过期记录；平时每次调用只做一次常量判断，避免每次登录都全表扫描。
// 当记录数超过上限时一次性裁剪到目标水位，给后续新增留出余量，避免每次失败都全量排序。
func (g *loginGuard) pruneLocked(now int64) {
	if now-g.lastPruneAt < loginGuardPruneIntervalMs && len(g.attempts) <= loginGuardMaxEntries {
		return
	}
	g.lastPruneAt = now
	for key, entry := range g.attempts {
		if now-entry.lastFailureAt > loginGuardResetAfterMs {
			delete(g.attempts, key)
		}
	}
	if len(g.attempts) <= loginGuardMaxEntries {
		return
	}
	type kv struct {
		key   string
		entry *loginAttemptEntry
	}
	items := make([]kv, 0, len(g.attempts))
	for key, entry := range g.attempts {
		items = append(items, kv{key: key, entry: entry})
	}
	sort.SliceStable(items, func(i, j int) bool {
		return items[i].entry.lastFailureAt < items[j].entry.lastFailureAt
	})
	excess := len(items) - loginGuardTrimTarget
	for i := 0; i < excess; i++ {
		delete(g.attempts, items[i].key)
	}
}

// check 登录前调用：同一用户名 + IP 有失败记录时先等待递增延迟。
func (g *loginGuard) check(username, ip string) {
	now := time.Now().UnixMilli()
	key := loginGuardKey(username, ip)
	g.mu.Lock()
	g.pruneLocked(now)
	entry := g.attempts[key]
	if entry != nil && now-entry.lastFailureAt > loginGuardResetAfterMs {
		delete(g.attempts, key)
		entry = nil
	}
	var delay int64
	if entry != nil && entry.failures > 0 {
		delay = loginGuardDelay(entry.failures)
	}
	sleep := g.sleep
	g.mu.Unlock()
	if delay > 0 {
		sleep(time.Duration(delay) * time.Millisecond)
	}
}

func (g *loginGuard) fail(username, ip string) {
	now := time.Now().UnixMilli()
	g.mu.Lock()
	defer g.mu.Unlock()
	key := loginGuardKey(username, ip)
	entry := g.attempts[key]
	if entry == nil || now-entry.lastFailureAt > loginGuardResetAfterMs {
		entry = &loginAttemptEntry{}
		g.attempts[key] = entry
	}
	entry.failures++
	entry.lastFailureAt = now
	g.pruneLocked(now)
}

func (g *loginGuard) success(username, ip string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.attempts, loginGuardKey(username, ip))
}

func (g *loginGuard) reset(username string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if username == "" {
		g.attempts = make(map[string]*loginAttemptEntry)
		g.lastPruneAt = 0
		return
	}
	prefix := loginGuardKey(username, "")
	for key := range g.attempts {
		if strings.HasPrefix(key, prefix) {
			delete(g.attempts, key)
		}
	}
}
