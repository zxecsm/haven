// Package password 提供 Argon2id PHC 密码哈希与校验（对齐旧 @node-rs/argon2 默认参数）。
package password

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	memory  uint32 = 19456 // 19 MiB
	time    uint32 = 2
	threads uint8  = 1
	saltLen        = 16
	keyLen  uint32 = 32
)

// DummyHash 是固定 Argon2id 哈希，用户不存在时也执行一次等价耗时校验，防止用户名枚举。
const DummyHash = "$argon2id$v=19$m=19456,t=2,p=1$NbChiQk8sS0mCSfAzPP26A$MpaAExDQoApyFkb7PUab+r9cvC+THc1BFq0BPIHMU0"

var b64 = base64.RawStdEncoding

// Hash 使用 Argon2id 生成 PHC 字符串。
func Hash(plain string) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate password salt: %w", err)
	}
	key := argon2.IDKey([]byte(plain), salt, time, memory, threads, keyLen)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s",
		memory, time, threads, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// Verify 校验明文是否匹配 PHC 哈希；哈希格式损坏返回错误。
func Verify(plain, storedHash string) (bool, error) {
	parts := strings.Split(storedHash, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, errors.New("invalid argon2id hash")
	}
	if parts[2] != "v=19" {
		return false, errors.New("unsupported argon2 version")
	}
	var m, t, p uint32
	for _, kv := range strings.Split(parts[3], ",") {
		pair := strings.SplitN(kv, "=", 2)
		if len(pair) != 2 {
			return false, errors.New("invalid argon2 params")
		}
		n, err := strconv.ParseUint(pair[1], 10, 32)
		if err != nil {
			return false, errors.New("invalid argon2 params")
		}
		switch pair[0] {
		case "m":
			m = uint32(n)
		case "t":
			t = uint32(n)
		case "p":
			p = uint32(n)
		}
	}
	if m == 0 || t == 0 || p == 0 {
		return false, errors.New("invalid argon2 params")
	}
	salt, err := b64.DecodeString(parts[4])
	if err != nil || len(salt) == 0 {
		return false, errors.New("invalid argon2 salt")
	}
	expected, err := b64.DecodeString(parts[5])
	if err != nil || len(expected) == 0 {
		return false, errors.New("invalid argon2 key")
	}
	got := argon2.IDKey([]byte(plain), salt, t, m, uint8(p), uint32(len(expected)))
	if subtle.ConstantTimeCompare(got, expected) != 1 {
		return false, nil
	}
	return true, nil
}

// BurnCheck 在用户不存在时执行一次等价耗时的校验（忽略错误）。
func BurnCheck(plain string) {
	_, _ = Verify(plain, DummyHash)
}
