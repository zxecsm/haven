package httpapi

import "time"

func nowMs() int { return int(time.Now().UnixMilli()) }
