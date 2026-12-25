// Package batch 提供服务端内部批量分片常量与工具。
package batch

// InternalBatchSize 仅用于 SQL 参数拆分等内部实现，不限制单次业务请求条目数。
const InternalBatchSize = 500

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
