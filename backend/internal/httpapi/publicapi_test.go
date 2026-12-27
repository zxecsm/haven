package httpapi

import (
	"strconv"
	"testing"
	"time"
)

func TestPublicAPILimiterRetryAfterAndPrune(t *testing.T) {
	limiter := newPublicAPILimiter()
	now := time.Now().UnixMilli()
	if ok, retry := limiter.take("ip:1.2.3.4", 2, now); !ok || retry != 0 {
		t.Fatalf("first request should pass: ok=%v retry=%d", ok, retry)
	}
	if ok, _ := limiter.take("ip:1.2.3.4", 2, now); !ok {
		t.Fatalf("second request should pass")
	}
	if ok, retry := limiter.take("ip:1.2.3.4", 2, now); ok || retry < 1 || retry > 60 {
		t.Fatalf("third request should be limited: ok=%v retry=%d", ok, retry)
	}
	// 过期 bucket 会被清理
	limiter2 := newPublicAPILimiter()
	limiter2.take("ip:old", 10, now)
	limiter2.take("ip:new", 10, now+publicAPIBucketPruneIntervalMs+1)
	limiter2.mu.Lock()
	_, oldExists := limiter2.buckets["ip:old"]
	_, newExists := limiter2.buckets["ip:new"]
	limiter2.mu.Unlock()
	if oldExists || !newExists {
		t.Fatalf("expired bucket should be pruned: old=%v new=%v", oldExists, newExists)
	}
}

func TestPublicAPILimiterBoundsBucketCount(t *testing.T) {
	limiter := newPublicAPILimiter()
	now := time.Now().UnixMilli()
	for i := 0; i < publicAPIBucketMaxEntries+500; i++ {
		limiter.take("ip:10.0.0."+strconv.Itoa(i), 10, now)
	}
	limiter.mu.Lock()
	got := len(limiter.buckets)
	limiter.mu.Unlock()
	if got > publicAPIBucketMaxEntries {
		t.Fatalf("public api limiter buckets=%d exceed limit=%d", got, publicAPIBucketMaxEntries)
	}
	if got < publicAPIBucketTrimTarget {
		t.Fatalf("public api limiter buckets=%d should stay above trim target=%d", got, publicAPIBucketTrimTarget)
	}
}
