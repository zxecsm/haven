// Package timeutil 统一毫秒时间戳工具。
package timeutil

import "time"

// NowMs 返回当前 Unix 毫秒时间戳。
func NowMs() int64 { return time.Now().UnixMilli() }

// TouchIntervalMs 是会话滑动续期写库的节流窗口：1 小时内不重复写库。
const TouchIntervalMs int64 = 60 * 60 * 1000
