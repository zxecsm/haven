// Package id 提供 ULID 生成、校验与带时间戳 Token 工具。
//
// ULID 使用 Crockford Base32（去掉 I L O U）：26 个字符中前 10 位是
// 48 位毫秒时间戳，后 16 位是 80 位随机数。同一毫秒内随机段 +1 保证严格
// 递增；系统时钟回拨时沿用上次时间，保证新 ID 永远大于旧 ID。
package id

import (
	"crypto/rand"
	"encoding/base64"
	"math/big"
	"regexp"
	"sync"
	"time"
)

const (
	Alphabet    = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	timeChars   = 10
	randomChars = 16
)

var (
	mu         sync.Mutex
	lastTime   int64 = -1
	lastRandom       = big.NewInt(0)
	maxRandom        = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 80), big.NewInt(1))
	ulidRegex        = regexp.MustCompile(`^[0-7][0-9A-HJKMNP-TV-Z]{25}$`)
)

func encodeBase32(value *big.Int, chars int) string {
	out := make([]byte, chars)
	rest := new(big.Int).Set(value)
	mask := big.NewInt(31)
	tmp := new(big.Int)
	for i := chars - 1; i >= 0; i-- {
		tmp.And(rest, mask)
		out[i] = Alphabet[tmp.Int64()]
		rest.Rsh(rest, 5)
	}
	return string(out)
}

func random80() *big.Int {
	buf := make([]byte, 10)
	if _, err := rand.Read(buf); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	return new(big.Int).SetBytes(buf)
}

// NewAt 使用指定毫秒时间戳生成 ULID。
func NewAt(ms int64) string {
	mu.Lock()
	defer mu.Unlock()
	time := ms
	if time < lastTime {
		time = lastTime
	}
	if time == lastTime {
		lastRandom.Add(lastRandom, big.NewInt(1))
		if lastRandom.Cmp(maxRandom) > 0 {
			time++
			lastTime = time
			lastRandom = big.NewInt(0)
		}
	} else {
		lastTime = time
		lastRandom = random80()
	}
	return encodeBase32(big.NewInt(time), timeChars) + encodeBase32(lastRandom, randomChars)
}

// New 生成当前时间的 ULID。
func New() string { return NewAt(time.Now().UnixMilli()) }

// IsUlid 判断是否为合法 ULID（长度 26、首字符 0-7、Crockford 字符集）。
func IsUlid(value string) bool { return ulidRegex.MatchString(value) }

// TokenStamp 返回 10 位 Crockford Base32 毫秒时间戳，格式与 ULID 时间部分一致。
func TokenStamp(nowMs int64) string {
	return encodeBase32(big.NewInt(nowMs), timeChars)
}

// TimedToken 是带时间戳前缀的随机凭据及其展示用短标识。
type TimedToken struct {
	// Token 形如 `<prefix>_<stamp>_<body>`；无前缀时 `<stamp>_<body>`。
	Token string
	// Hint 形如 `<prefix>_<body 前 6 位>`，刻意不含时间戳。
	Hint string
}

// NewTimedToken 生成带时间戳的随机 Token / Key。
func NewTimedToken(prefix string, randomBytes int, nowMs int64) TimedToken {
	if randomBytes <= 0 {
		randomBytes = 24
	}
	buf := make([]byte, randomBytes)
	if _, err := rand.Read(buf); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	body := []byte(base64.RawURLEncoding.EncodeToString(buf))
	for i := range body {
		if body[i] >= 'a' && body[i] <= 'z' {
			body[i] -= 'a' - 'A'
		}
	}
	head := ""
	if prefix != "" {
		head = prefix + "_"
	}
	hintBody := string(body)
	if len(hintBody) > 6 {
		hintBody = hintBody[:6]
	}
	return TimedToken{
		Token: head + TokenStamp(nowMs) + "_" + string(body),
		Hint:  head + hintBody,
	}
}

// TimedTokenNow 使用当前时间生成带时间戳 Token。
func TimedTokenNow(prefix string, randomBytes int) TimedToken {
	return NewTimedToken(prefix, randomBytes, time.Now().UnixMilli())
}

// RandomToken 生成带时间戳前缀的随机 URL-safe 凭据。
func RandomToken(randomBytes int) string {
	return TimedTokenNow("", randomBytes).Token
}

// UlidTime 从合法 ULID 还原毫秒时间戳；非法返回 (0,false)。
func UlidTime(value string) (int64, bool) {
	if !IsUlid(value) {
		return 0, false
	}
	var total int64
	for i := 0; i < timeChars; i++ {
		idx := -1
		for j := 0; j < len(Alphabet); j++ {
			if Alphabet[j] == value[i] {
				idx = j
				break
			}
		}
		if idx < 0 {
			return 0, false
		}
		total = (total << 5) | int64(idx)
	}
	return total, true
}
