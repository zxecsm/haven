// Package sortkey 生成用于 A-Z 排序的拼音键。
package sortkey

import (
	"strings"
	"sync"

	"github.com/mozillazg/go-pinyin"
)

const pinyinCacheMax = 8192

var (
	pinyinCacheMu sync.Mutex
	pinyinCache   = map[string]string{}
)

// Pinyin 生成无声调小写拼音排序键；非中文字符按原顺序保留并转小写。
// 空输入返回空串，异常时回退为原字符串小写。
func Pinyin(value string) string {
	text := strings.TrimSpace(value)
	if text == "" {
		return ""
	}
	ascii := true
	for i := 0; i < len(text); i++ {
		if text[i] >= 0x80 {
			ascii = false
			break
		}
	}
	// 纯 ASCII 名称走拼音转换的 Fallback 结果与直接小写完全一致，省掉整条转换链路。
	if ascii {
		return strings.ToLower(text)
	}
	pinyinCacheMu.Lock()
	if cached, ok := pinyinCache[text]; ok {
		pinyinCacheMu.Unlock()
		return cached
	}
	pinyinCacheMu.Unlock()
	out := pinyinSlow(text)
	pinyinCacheMu.Lock()
	if len(pinyinCache) >= pinyinCacheMax {
		pinyinCache = map[string]string{}
	}
	pinyinCache[text] = out
	pinyinCacheMu.Unlock()
	return out
}

func pinyinSlow(text string) (out string) {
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
