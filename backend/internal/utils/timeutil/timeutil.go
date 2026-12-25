// Package timeutil 统一毫秒时间戳工具。
package timeutil

import (
	"strconv"
	"time"
)

// NowMs 返回当前 Unix 毫秒时间戳。
func NowMs() int64 { return time.Now().UnixMilli() }

// NowMsString 返回当前 Unix 毫秒时间戳的十进制字符串。
func NowMsString() string { return strconv.FormatInt(NowMs(), 10) }

// TouchIntervalMs 是会话滑动续期写库的节流窗口：1 小时内不重复写库。
const TouchIntervalMs int64 = 60 * 60 * 1000
