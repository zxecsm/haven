// Package batch 提供服务端内部批量分片常量与业务批量上限校验。
package batch

import (
	"fmt"
	"sync"

	"github.com/zxecsm/haven/backend/internal/apperr"
)

// InternalBatchSize 仅用于 SQL 参数拆分等内部实现，不限制单次业务请求条目数。
const InternalBatchSize = 500

// DefaultBulkLimit 是未注入运行时配置时的批量上限默认值。
const DefaultBulkLimit = 5000

var (
	providerMu sync.RWMutex
	provider   = func() int { return DefaultBulkLimit }
)

// SetBulkLimitProvider 注入运行时配置读取函数（limits.bulk）。
func SetBulkLimitProvider(fn func() int) {
	providerMu.Lock()
	defer providerMu.Unlock()
	if fn == nil {
		provider = func() int { return DefaultBulkLimit }
		return
	}
	provider = fn
}

// BulkLimit 返回当前单次批量接口允许的最大条目数。
func BulkLimit() int {
	providerMu.RLock()
	fn := provider
	providerMu.RUnlock()
	limit := fn()
	if limit <= 0 {
		return DefaultBulkLimit
	}
	return limit
}

// AssertBulkSize 校验批量条目数；超过运行时上限返回 400。
func AssertBulkSize(count int, unit string) error {
	limit := BulkLimit()
	if count > limit {
		return apperr.BadRequest(fmt.Sprintf("一次最多操作 %d %s", limit, unit))
	}
	return nil
}

// Chunk 按 size 切分数组并保持顺序；size <= 0 时使用 InternalBatchSize。
func Chunk[T any](items []T, size int) [][]T {
	if size <= 0 {
		size = InternalBatchSize
	}
	if len(items) == 0 {
		return nil
	}
	out := make([][]T, 0, (len(items)+size-1)/size)
	for offset := 0; offset < len(items); offset += size {
		end := offset + size
		if end > len(items) {
			end = len(items)
		}
		out = append(out, items[offset:end])
	}
	return out
}
