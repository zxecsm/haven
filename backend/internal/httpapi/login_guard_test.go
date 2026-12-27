package httpapi

import (
	"strconv"
	"testing"
	"time"
)

func newTestLoginGuard() (*loginGuard, *[]time.Duration) {
	g := newLoginGuard()
	var sleeps []time.Duration
	g.sleep = func(d time.Duration) { sleeps = append(sleeps, d) }
	return g, &sleeps
}

func TestLoginGuardDelayIsolatedByIP(t *testing.T) {
	g, sleeps := newTestLoginGuard()
	for i := 0; i < 4; i++ {
		g.fail("alice", "203.0.113.1")
	}
	// 同一 IP 再次尝试需要等待递增延迟
	g.check("alice", "203.0.113.1")
	if len(*sleeps) != 1 || (*sleeps)[0] < 250*time.Millisecond {
		t.Fatalf("same ip should delay, sleeps=%v", *sleeps)
	}
	// 其他 IP 不受影响，攻击者无法从别处拖慢目标账号
	*sleeps = nil
	g.check("alice", "203.0.113.2")
	if len(*sleeps) != 0 {
		t.Fatalf("other ip should not delay, sleeps=%v", *sleeps)
	}
	// 同 IP 的另一个用户名不受影响
	g.check("bob", "203.0.113.1")
	if len(*sleeps) != 0 {
		t.Fatalf("other username should not delay, sleeps=%v", *sleeps)
	}
	// 成功登录只清除当前 IP 的失败记录
	g.success("alice", "203.0.113.1")
	g.check("alice", "203.0.113.1")
	if len(*sleeps) != 0 {
		t.Fatalf("success should clear delay, sleeps=%v", *sleeps)
	}
}

func TestLoginGuardExpiredFailuresReset(t *testing.T) {
	g, sleeps := newTestLoginGuard()
	g.fail("alice", "203.0.113.1")
	g.mu.Lock()
	g.attempts[loginGuardKey("alice", "203.0.113.1")].lastFailureAt = time.Now().UnixMilli() - loginGuardResetAfterMs - 1
	g.mu.Unlock()
	g.check("alice", "203.0.113.1")
	if len(*sleeps) != 0 {
		t.Fatalf("expired failure should not delay, sleeps=%v", *sleeps)
	}
	g.fail("alice", "203.0.113.1")
	g.mu.Lock()
	entry := g.attempts[loginGuardKey("alice", "203.0.113.1")]
	g.mu.Unlock()
	if entry == nil || entry.failures != 1 {
		t.Fatalf("expired failures should restart from 1, entry=%+v", entry)
	}
}

func TestLoginGuardBoundsEntriesWithoutSortingEveryFailure(t *testing.T) {
	g, _ := newTestLoginGuard()
	now := time.Now().UnixMilli()
	g.mu.Lock()
	for i := 0; i < loginGuardMaxEntries+500; i++ {
		key := loginGuardKey("user", "10.0.0."+strconv.Itoa(i))
		g.attempts[key] = &loginAttemptEntry{failures: 1, lastFailureAt: now}
	}
	g.mu.Unlock()
	g.fail("target", "203.0.113.1")
	g.mu.Lock()
	got := len(g.attempts)
	_, keptTarget := g.attempts[loginGuardKey("target", "203.0.113.1")]
	g.mu.Unlock()
	if got > loginGuardMaxEntries {
		t.Fatalf("entries exceed limit: %d", got)
	}
	if got != loginGuardTrimTarget {
		t.Fatalf("expected trim to target after overflow, got %d want %d", got, loginGuardTrimTarget)
	}
	if !keptTarget {
		t.Fatalf("newly failed target entry should be kept")
	}
}
