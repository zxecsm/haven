package httpapi

import (
	"sort"
	"sync"
)

const (
	chatNudgeCooldownMs = int64(30_000)
	chatNudgeMaxEntries = 5000
)

type chatNudgeSlot struct {
	Allowed      bool
	RetryAfterMs int64
}

var (
	chatNudgeMu     sync.Mutex
	chatNudgeLastAt = make(map[string]int64)
)

func chatNudgePruneLocked(now, cooldownMs int64) {
	if cooldownMs <= 0 {
		cooldownMs = chatNudgeCooldownMs
	}
	if len(chatNudgeLastAt) > chatNudgeMaxEntries {
		type entry struct {
			key string
			at  int64
		}
		entries := make([]entry, 0, len(chatNudgeLastAt))
		for key, at := range chatNudgeLastAt {
			entries = append(entries, entry{key: key, at: at})
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].at < entries[j].at })
		remove := len(entries) - chatNudgeMaxEntries
		for i := 0; i < remove; i++ {
			delete(chatNudgeLastAt, entries[i].key)
		}
	}
	for key, at := range chatNudgeLastAt {
		if now-at >= cooldownMs {
			delete(chatNudgeLastAt, key)
		}
	}
}

func takeChatNudgeSlot(userID, peerID string, now int64) chatNudgeSlot {
	return takeChatNudgeSlotWithCooldown(userID, peerID, now, chatNudgeCooldownMs)
}

func takeChatNudgeSlotWithCooldown(userID, peerID string, now, cooldownMs int64) chatNudgeSlot {
	if cooldownMs <= 0 {
		cooldownMs = chatNudgeCooldownMs
	}
	chatNudgeMu.Lock()
	defer chatNudgeMu.Unlock()
	key := userID + ":" + peerID
	if previous, ok := chatNudgeLastAt[key]; ok {
		remaining := previous + cooldownMs - now
		if remaining > 0 {
			return chatNudgeSlot{Allowed: false, RetryAfterMs: remaining}
		}
	}
	chatNudgeLastAt[key] = now
	chatNudgePruneLocked(now, cooldownMs)
	return chatNudgeSlot{Allowed: true, RetryAfterMs: 0}
}

func resetChatNudgeGuard() {
	chatNudgeMu.Lock()
	chatNudgeLastAt = make(map[string]int64)
	chatNudgeMu.Unlock()
}
