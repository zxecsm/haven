// Package id 提供 ULID 生成与 token 工具。
package id

import (
	"crypto/rand"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"
)

var (
	mu      sync.Mutex
	entropy = ulid.Monotonic(rand.Reader, 0)
)

// New 生成 26 位 ULID 字符串（时间有序、单调递增）。
func New() string {
	mu.Lock()
	defer mu.Unlock()
	return ulid.MustNew(ulid.Timestamp(time.Now()), entropy).String()
}

// NewAt 使用指定毫秒时间戳生成 ULID。
func NewAt(ms int64) string {
	mu.Lock()
	defer mu.Unlock()
	return ulid.MustNew(ulid.Timestamp(time.UnixMilli(ms)), entropy).String()
}
