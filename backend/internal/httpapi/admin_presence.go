package httpapi

func (s *serverState) adminOnlineUserIDs() []string {
	var raw []string
	if s != nil {
		raw = append(raw, s.onlineUserIDs()...)
	}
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
	return s != nil && s.isUserOnline(userID)
}

func (s *serverState) adminOnlineConnectionCount() int {
	if s == nil {
		return 0
	}
	return s.onlineCount()
}
