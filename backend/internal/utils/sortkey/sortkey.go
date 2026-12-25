// Package sortkey 生成用于 A-Z 排序的拼音键。
package sortkey

import (
	"strings"

	"github.com/mozillazg/go-pinyin"
)

// Pinyin 生成无声调小写拼音排序键；非中文字符按原顺序保留并转小写。
// 空输入返回空串，异常时回退为原字符串小写。
func Pinyin(value string) (out string) {
	text := strings.TrimSpace(value)
	if text == "" {
		return ""
	}
	defer func() {
		if recover() != nil {
			out = strings.ToLower(text)
		}
	}()
	args := pinyin.NewArgs()
	args.Style = pinyin.Normal
	args.Fallback = func(r rune, _ pinyin.Args) []string {
		return []string{string(r)}
	}
	var b strings.Builder
	for _, part := range pinyin.Pinyin(text, args) {
		for _, s := range part {
			b.WriteString(s)
		}
	}
	return strings.ToLower(b.String())
}
