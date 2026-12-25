// Package token 提供会话 token 哈希与随机凭据生成。
package token

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
)

// HashToken 返回 token 的 sha256 十六进制哈希；数据库只存该值。
func HashToken(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// NewSessionToken 生成 32 字节随机会话 token（base64url，无填充）。
func NewSessionToken() string {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

// NewRequestID 生成 16 字节随机免密请求令牌（base64url，无填充，22 位）。
func NewRequestID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

// RandomInt 返回 [min,max) 的加密安全随机整数。
func RandomInt(min, max int) int {
	if max <= min {
		return min
	}
	span := uint64(max - min)
	limit := ^uint64(0) - (^uint64(0) % span)
	buf := make([]byte, 8)
	for {
		if _, err := rand.Read(buf); err != nil {
			panic("crypto/rand unavailable: " + err.Error())
		}
		var v uint64
		for _, b := range buf {
			v = (v << 8) | uint64(b)
		}
		if v < limit {
			return min + int(v%span)
		}
	}
}
