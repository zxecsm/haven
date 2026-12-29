// Package recovery 生成与校验两步验证的一次性恢复码。
package recovery

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"strings"
)

const (
	// DefaultCodeCount 是每次生成的恢复码数量。
	DefaultCodeCount = 10
	codeBytes        = 10 // 80 bit 熵，Base32 编码后为 16 位
	normalizedLen    = 16
)

var encoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// Generate 生成 count 个一次性恢复码，展示格式为 XXXX-XXXX-XXXX-XXXX。
func Generate(count int) ([]string, error) {
	if count <= 0 {
		count = DefaultCodeCount
	}
	out := make([]string, 0, count)
	buf := make([]byte, codeBytes)
	for i := 0; i < count; i++ {
		if _, err := rand.Read(buf); err != nil {
			return nil, err
		}
		raw := encoding.EncodeToString(buf)
		out = append(out, raw[0:4]+"-"+raw[4:8]+"-"+raw[8:12]+"-"+raw[12:16])
	}
	return out, nil
}

// Normalize 去掉分隔符并转成大写，得到用于哈希和比较的规范形式。
func Normalize(code string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(code)) {
		if r == '-' || r == ' ' || r == '\t' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Hash 返回归一化恢复码的 SHA-256 十六进制摘要。
func Hash(code string) string {
	sum := sha256.Sum256([]byte(Normalize(code)))
	return hex.EncodeToString(sum[:])
}

// IsTOTP 判断输入是否为 6 位数字动态码。
func IsTOTP(code string) bool {
	cleaned := strings.TrimSpace(code)
	if len(cleaned) != 6 {
		return false
	}
	for i := 0; i < len(cleaned); i++ {
		if cleaned[i] < '0' || cleaned[i] > '9' {
			return false
		}
	}
	return true
}

// ValidFormat 判断输入是否符合恢复码格式（16 位 Base32 字符，忽略分隔符与大小写）。
func ValidFormat(code string) bool {
	norm := Normalize(code)
	if len(norm) != normalizedLen {
		return false
	}
	for i := 0; i < len(norm); i++ {
		c := norm[i]
		if (c >= 'A' && c <= 'Z') || (c >= '2' && c <= '7') {
			continue
		}
		return false
	}
	return true
}
