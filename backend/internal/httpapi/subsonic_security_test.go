package httpapi

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/zxecsm/haven/backend/internal/config"
)

func subsonicSetRateLimits(t *testing.T, e *subsonicTestEnv, mutate func(*config.RateLimitsConfig)) {
	t.Helper()
	if _, err := e.store.Update(func(cfg *config.FileConfig) error {
		mutate(&cfg.RateLimits)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSubsonicAnonymousCoverRateLimit(t *testing.T) {
	e := subsonicTestNewEnv(t)
	coverHash := e.addCover()
	trackID, _ := e.addTrack(e.adminID, "Public Song", "Artist", "Album", "", "public", 1, coverHash)
	subsonicSetRateLimits(t, e, func(r *config.RateLimitsConfig) {
		r.SubsonicAnonymousCoverPerMinute = 2
	})

	id := "tr-" + trackID
	for i := 0; i < 2; i++ {
		res := e.do(http.MethodGet, "/rest/getCoverArt", map[string]string{"id": id}, nil)
		if res.code != http.StatusOK {
			t.Fatalf("anonymous cover #%d status=%d body=%s", i+1, res.code, res.body)
		}
	}
	limited := e.do(http.MethodGet, "/rest/getCoverArt", map[string]string{"id": id}, nil)
	if limited.code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 for anonymous cover, got %d body=%s", limited.code, limited.body)
	}
	if limited.header.Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on limited cover request")
	}

	// Authenticated cover requests use the per-user limiter, not the anonymous cover bucket.
	authed := e.do(http.MethodGet, "/rest/getCoverArt", e.auth(map[string]string{"id": id}), nil)
	if authed.code != http.StatusOK {
		t.Fatalf("authenticated cover should still work, got %d body=%s", authed.code, authed.body)
	}
}

func TestSubsonicAccountWideLockout(t *testing.T) {
	e := subsonicTestNewEnv(t)
	// 模拟 60 个不同 IP 各失败一次：单 IP 桶未满，但账号维度累计达到阈值后应锁定。
	tracker := e.state.subsonicAuthTracker()
	for i := 0; i < subsonicAccountFailureLimit; i++ {
		ipKey, acctKey := subsonicFailureKeys("admin", fmt.Sprintf("198.51.100.%d", i%250))
		tracker.recordFailure(ipKey, acctKey)
	}
	locked := e.do(http.MethodGet, "/rest/ping", e.auth(nil), nil)
	subsonicTestFailed(t, locked, 40)
}

func TestSubsonicUserRateLimit(t *testing.T) {
	e := subsonicTestNewEnv(t)
	subsonicSetRateLimits(t, e, func(r *config.RateLimitsConfig) {
		r.SubsonicAuthenticatedPerMinute = 1
	})
	subsonicTestOK(t, e.do(http.MethodGet, "/rest/ping", e.auth(nil), nil))
	limited := e.do(http.MethodGet, "/rest/ping", e.auth(nil), nil)
	if limited.code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 for user rate limit, got %d body=%s", limited.code, limited.body)
	}
	if limited.header.Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on user-limited request")
	}
}

func TestSubsonicStreamConcurrencyLimit(t *testing.T) {
	e := subsonicTestNewEnv(t)
	trackID, _ := e.addTrack(e.adminID, "Song", "Artist", "Album", "", "public", 1, "")
	subsonicSetRateLimits(t, e, func(r *config.RateLimitsConfig) {
		r.SubsonicStreamConcurrency = 1
		r.SubsonicStreamPerUserConcurrency = 1
		r.SubsonicStreamPerIPConcurrency = 1
	})
	release, ok := e.state.subsonicStreamGate.acquire("other-user", "other-ip", 1, 1, 1)
	if !ok {
		t.Fatal("expected initial gate acquire to succeed")
	}
	limited := e.do(http.MethodGet, "/rest/stream", e.auth(map[string]string{"id": "tr-" + trackID}), nil)
	if limited.code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 when stream concurrency exhausted, got %d body=%s", limited.code, limited.body)
	}
	if limited.header.Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on limited stream")
	}
	release()
	release() // 重复释放必须幂等
	if got := e.state.subsonicStreamGate.inFlight(); got != 0 {
		t.Fatalf("in-flight after release = %d", got)
	}
	okRes := e.do(http.MethodGet, "/rest/stream", e.auth(map[string]string{"id": "tr-" + trackID}), nil)
	if okRes.code != http.StatusOK {
		t.Fatalf("stream after release status=%d body=%s", okRes.code, okRes.body)
	}
	if !strings.Contains(okRes.header.Get("Content-Type"), "audio/wav") {
		t.Fatalf("unexpected stream content type: %v", okRes.header)
	}
}
