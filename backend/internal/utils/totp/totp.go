// Package totp 实现与旧实现兼容的 TOTP（RFC 6238，SHA1/6 位/30 秒）。
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
)

const base32Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"

// Base32Encode 不带填充的 RFC 4648 Base32 编码。
func Base32Encode(buf []byte) string {
	var out strings.Builder
	bits := 0
	var value uint32
	for _, b := range buf {
		value = (value << 8) | uint32(b)
		bits += 8
		for bits >= 5 {
			bits -= 5
			out.WriteByte(base32Alphabet[(value>>bits)&31])
		}
	}
	if bits > 0 {
		out.WriteByte(base32Alphabet[(value<<(5-bits))&31])
	}
	return out.String()
}

// Base32Decode 解码 Base32（忽略填充和非法字符，与旧实现一致）。
func Base32Decode(input string) []byte {
	input = strings.TrimRight(strings.ToUpper(input), "=")
	out := make([]byte, 0, len(input)*5/8)
	bits := 0
	var value uint32
	for i := 0; i < len(input); i++ {
		idx := strings.IndexByte(base32Alphabet, input[i])
		if idx < 0 {
			continue
		}
		value = (value << 5) | uint32(idx)
		bits += 5
		if bits >= 8 {
			bits -= 8
			out = append(out, byte((value>>bits)&0xff))
		}
	}
	return out
}

// GenerateSecret 生成 160 位随机密钥（Base32）。
func GenerateSecret() string {
	buf := make([]byte, 20)
	if _, err := rand.Read(buf); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	return Base32Encode(buf)
}

// Code 计算指定毫秒时间的动态码。
func Code(secret string, atMs int64, step, digits int) string {
	if step <= 0 {
		step = 30
	}
	if digits <= 0 {
		digits = 6
	}
	counter := uint64(atMs / 1000 / int64(step))
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	mac := hmac.New(sha1.New, Base32Decode(secret))
	_, _ = mac.Write(msg[:])
	digest := mac.Sum(nil)
	offset := digest[len(digest)-1] & 0x0f
	binaryCode := (uint32(digest[offset]&0x7f) << 24) |
		(uint32(digest[offset+1]) << 16) |
		(uint32(digest[offset+2]) << 8) |
		uint32(digest[offset+3])
	mod := uint32(1)
	for i := 0; i < digits; i++ {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", digits, binaryCode%mod)
}

// CodeNow 使用当前时间计算动态码。
func CodeNow(secret string) string {
	return Code(secret, time.Now().UnixMilli(), 30, 6)
}

func cleanCode(code string) string {
	var b strings.Builder
	for _, r := range code {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\v' || r == '\f' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func isSixDigits(value string) bool {
	if len(value) != 6 {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}

// VerifyAt 校验动态码，允许前后各 window 个时间片。
func VerifyAt(secret, code string, atMs int64, window int) bool {
	cleaned := cleanCode(code)
	if !isSixDigits(cleaned) || secret == "" {
		return false
	}
	for offset := -window; offset <= window; offset++ {
		if Code(secret, atMs+int64(offset)*30_000, 30, 6) == cleaned {
			return true
		}
	}
	return false
}

// Verify 使用当前时间校验动态码。
func Verify(secret, code string, window int) bool {
	return VerifyAt(secret, code, time.Now().UnixMilli(), window)
}

var (
	usedMu    sync.Mutex
	usedCodes = make(map[string]int64)
)

// ResetReplayCache 清空防重放缓存（测试用）。
func ResetReplayCache() {
	usedMu.Lock()
	defer usedMu.Unlock()
	usedCodes = make(map[string]int64)
}

// VerifyOnceAt 一次性校验：同一 userId + scope + code 在有效期内只能使用一次。
func VerifyOnceAt(userID, secret, code, scope string, atMs int64, window int) bool {
	if scope == "" {
		scope = "login"
	}
	cleaned := cleanCode(code)
	if !VerifyAt(secret, cleaned, atMs, window) {
		return false
	}
	usedMu.Lock()
	defer usedMu.Unlock()
	for key, expiresAt := range usedCodes {
		if expiresAt <= atMs {
			delete(usedCodes, key)
		}
	}
	key := userID + ":" + scope + ":" + cleaned
	if _, exists := usedCodes[key]; exists {
		return false
	}
	usedCodes[key] = atMs + int64(2*window+1)*30_000
	return true
}

// VerifyOnce 使用当前时间做一次性校验。
func VerifyOnce(userID, secret, code, scope string, window int) bool {
	return VerifyOnceAt(userID, secret, code, scope, time.Now().UnixMilli(), window)
}

// encodeURIComponent 对齐 JS encodeURIComponent 的保留字符集合。
func encodeURIComponent(value string) string {
	const unreserved = "-_.!~*'()"
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		ch := value[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') ||
			strings.IndexByte(unreserved, ch) >= 0 {
			b.WriteByte(ch)
		} else {
			fmt.Fprintf(&b, "%%%02X", ch)
		}
	}
	return b.String()
}

// AuthURL 生成 otpauth:// URL，参数顺序与旧实现一致。
func AuthURL(issuer, account, secret string) string {
	label := encodeURIComponent(issuer + ":" + account)
	// 参数顺序固定：secret, issuer, algorithm, digits, period
	return "otpauth://totp/" + label +
		"?secret=" + url.QueryEscape(secret) +
		"&issuer=" + url.QueryEscape(issuer) +
		"&algorithm=SHA1&digits=6&period=30"
}
