package httpapi

import (
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	loginGuardResetAfterMs int64 = 30 * 60_000
	loginGuardBaseDelayMs  int64 = 250
	loginGuardMaxDelayMs   int64 = 3000
	loginGuardMaxEntries         = 10_000
)

type loginAttemptEntry struct {
	failures      int
	lastFailureAt int64
}

type loginGuard struct {
	mu       sync.Mutex
	attempts map[string]*loginAttemptEntry
	sleep    func(time.Duration)
}

func newLoginGuard() *loginGuard {
	return &loginGuard{
		attempts: make(map[string]*loginAttemptEntry),
		sleep:    time.Sleep,
	}
}

func loginGuardKey(username string) string {
	return strings.ToLower(strings.TrimSpace(username))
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

func (g *loginGuard) pruneLocked(now int64) {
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
	excess := len(items) - loginGuardMaxEntries
	for i := 0; i < excess; i++ {
		delete(g.attempts, items[i].key)
	}
}

// check 登录前调用：有失败记录时先等待递增延迟。
func (g *loginGuard) check(username string) {
	now := time.Now().UnixMilli()
	g.mu.Lock()
	g.pruneLocked(now)
	entry := g.attempts[loginGuardKey(username)]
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

func (g *loginGuard) fail(username string) {
	now := time.Now().UnixMilli()
	g.mu.Lock()
	defer g.mu.Unlock()
	key := loginGuardKey(username)
	entry := g.attempts[key]
	if entry == nil {
		entry = &loginAttemptEntry{}
		g.attempts[key] = entry
	}
	entry.failures++
	entry.lastFailureAt = now
	g.pruneLocked(now)
}

func (g *loginGuard) success(username string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.attempts, loginGuardKey(username))
}

func (g *loginGuard) reset(username string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if username == "" {
		g.attempts = make(map[string]*loginAttemptEntry)
		return
	}
	delete(g.attempts, loginGuardKey(username))
}
