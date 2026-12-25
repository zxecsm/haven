// Package cursor 提供不透明游标分页编码/解码。
//
// 列表接口统一使用 limit + cursor；游标内含 scope，防止把 A 列表的游标
// 用到 B 列表。服务端按「排序键 + id」做 keyset 查询，不使用 OFFSET。
package cursor

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"

	"github.com/zxecsm/haven/backend/internal/apperr"
)

const (
	Version        = 1
	MaxCursorLen   = 4096
	MaxScopeLen    = 200
	MaxValueLength = 1024
)

// Value 是允许的游标值类型：string、float64（number）或 nil。
type Value = any

type payload struct {
	V int     `json:"v"`
	S string  `json:"s"`
	K []Value `json:"k"`
}

func invalidCursor() *apperr.Error {
	return apperr.BadRequestCode("分页游标无效，请刷新列表后重试", "CURSOR_INVALID")
}

func normalizeScope(scope string) (string, error) {
	if scope == "" {
		return "", errors.New("游标 scope 不合法")
	}
	if len([]rune(scope)) <= MaxScopeLen {
		return scope, nil
	}
	sum := sha256.Sum256([]byte(scope))
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func isValue(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case float64:
		return !math.IsNaN(x) && !math.IsInf(x, 0)
	case int:
		return true
	case int64:
		return true
	case string:
		return len([]rune(x)) <= MaxValueLength
	default:
		return false
	}
}

// Encode 把排序键元组编码成不透明游标。
func Encode(scope string, values []Value) (string, error) {
	normalized, err := normalizeScope(scope)
	if err != nil {
		return "", err
	}
	if len(values) == 0 {
		return "", errors.New("游标值不合法")
	}
	for _, v := range values {
		if !isValue(v) {
			return "", errors.New("游标值不合法")
		}
	}
	raw, err := json.Marshal(payload{V: Version, S: normalized, K: values})
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// Decode 解码游标；raw 为空时返回 (nil, nil)，格式/scope 不匹配时返回 CURSOR_INVALID。
func Decode(raw, scope string) ([]Value, error) {
	if raw == "" {
		return nil, nil
	}
	if len(raw) > MaxCursorLen {
		return nil, invalidCursor()
	}
	bytes, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, invalidCursor()
	}
	var p payload
	if err := json.Unmarshal(bytes, &p); err != nil {
		return nil, invalidCursor()
	}
	expected, err := normalizeScope(scope)
	if err != nil {
		return nil, invalidCursor()
	}
	if p.V != Version || p.S != expected || len(p.K) == 0 {
		return nil, invalidCursor()
	}
	for _, v := range p.K {
		if !isValue(v) {
			return nil, invalidCursor()
		}
	}
	return p.K, nil
}

// Page 是分页结果。
type Page[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"nextCursor"`
}

// ToCursorPage 按 limit+1 切页：最后一条用于生成下一页游标。
func ToCursorPage[T any](rows []T, limit int, encode func(T) (string, error)) (Page[T], error) {
	safeLimit := limit
	if safeLimit < 1 {
		safeLimit = 1
	}
	if len(rows) <= safeLimit {
		return Page[T]{Items: rows, NextCursor: nil}, nil
	}
	items := rows[:safeLimit]
	next, err := encode(items[len(items)-1])
	if err != nil {
		return Page[T]{}, err
	}
	return Page[T]{Items: items, NextCursor: &next}, nil
}
