package httpapi

import "sync"

// 在线状态优先读取实时 hub（realtimeHub），同时保留可注册 provider 以兼容
// 单元测试或外部注入。未连接时返回空集合。
var adminPresence = struct {
	mu          sync.RWMutex
	userIDs     func() []string
	connections func() int
}{}

// SetOnlineUsersProvider 注册在线用户 ID 提供者。
func SetOnlineUsersProvider(fn func() []string) {
	adminPresence.mu.Lock()
	adminPresence.userIDs = fn
	adminPresence.mu.Unlock()
}

// SetOnlineConnectionsProvider 注册实时连接数提供者。
func SetOnlineConnectionsProvider(fn func() int) {
	adminPresence.mu.Lock()
	adminPresence.connections = fn
	adminPresence.mu.Unlock()
}

func adminProviderUserIDs() []string {
	adminPresence.mu.RLock()
	fn := adminPresence.userIDs
	adminPresence.mu.RUnlock()
	if fn == nil {
		return nil
	}
	return fn()
}

func adminProviderConnections() int {
	adminPresence.mu.RLock()
	fn := adminPresence.connections
	adminPresence.mu.RUnlock()
	if fn == nil {
		return 0
	}
	return fn()
}

func (s *serverState) adminOnlineUserIDs() []string {
	var raw []string
	if s != nil {
		raw = append(raw, s.onlineUserIDs()...)
	}
	raw = append(raw, adminProviderUserIDs()...)
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, id := range raw {
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func (s *serverState) adminOnlineUserSet() map[string]struct{} {
	ids := s.adminOnlineUserIDs()
	set := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		set[id] = struct{}{}
	}
	return set
}

func (s *serverState) adminIsUserOnline(userID string) bool {
	if s != nil && s.isUserOnline(userID) {
		return true
	}
	for _, id := range adminProviderUserIDs() {
		if id == userID {
			return true
		}
	}
	return false
}

func (s *serverState) adminOnlineConnectionCount() int {
	count := 0
	if s != nil {
		count = s.onlineCount()
	}
	if provider := adminProviderConnections(); provider > count {
		count = provider
	}
	return count
}

// ResetAdminPresenceForTest 清空在线状态 provider（仅测试使用）。
func ResetAdminPresenceForTest() {
	SetOnlineUsersProvider(nil)
	SetOnlineConnectionsProvider(nil)
}
