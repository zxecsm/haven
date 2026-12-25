package httpapi

import (
	"context"

	"github.com/zxecsm/haven/backend/internal/db"
)

type profileUserPayload struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Avatar      string `json:"avatar"`
	UpdatedAt   int64  `json:"updatedAt"`
}

type userProfilePayload struct {
	Kind string             `json:"kind"`
	User profileUserPayload `json:"user"`
}

type accountSettingsPayload struct {
	Stealth          bool   `json:"stealth"`
	AllowRemoteLogin bool   `json:"allowRemoteLogin"`
	ForwardEnabled   bool   `json:"forwardEnabled"`
	ForwardURL       string `json:"forwardUrl"`
	TwoFactorEnabled bool   `json:"twoFactorEnabled"`
}

type ownSettingsEvent struct {
	Kind     string                 `json:"kind"`
	Settings accountSettingsPayload `json:"settings"`
}

func (s *serverState) pushToUser(userID, topic string, data any) {
	if s.deps.PushToUser != nil {
		s.deps.PushToUser(userID, topic, data)
	}
	s.publishToUser(userID, topic, data, "")
}

func (s *serverState) pushToUserExceptConn(userID, topic string, data any, excludeConnID string) {
	if s.deps.PushToUser != nil {
		s.deps.PushToUser(userID, topic, data)
	}
	s.publishToUser(userID, topic, data, excludeConnID)
}

func (s *serverState) pushToUsers(userIDs []string, topic string, data any) {
	if s.deps.PushToUsers != nil {
		s.deps.PushToUsers(userIDs, topic, data)
	}
	s.publishToUsers(userIDs, topic, data, "")
}

func (s *serverState) pushToUserExceptSession(userID, topic string, data any, exceptSessionID string) {
	if s.deps.PushToUserExceptSession != nil {
		s.deps.PushToUserExceptSession(userID, topic, data, exceptSessionID)
	}
	s.publishToUserExceptSession(userID, topic, data, exceptSessionID)
}

func (s *serverState) closeAllUserConnections(userID, reason string) {
	if s.deps.CloseAllUserConnections != nil {
		s.deps.CloseAllUserConnections(userID, reason)
	}
	s.closeRealtimeConnections(userID, reason)
	s.closeSSHUserConnections(userID, reason)
}

func (s *serverState) closeOtherUserConnections(userID, keepSessionID, reason string) {
	if s.deps.CloseOtherUserConnections != nil {
		s.deps.CloseOtherUserConnections(userID, keepSessionID, reason)
	}
	s.closeRealtimeOtherSessions(userID, keepSessionID, reason)
	s.closeSSHOtherSessionConnections(userID, keepSessionID, reason)
}

func (s *serverState) friendIDs(ctx context.Context, userID string) ([]string, error) {
	if s.deps.FriendIDs != nil {
		return s.deps.FriendIDs(ctx, userID)
	}
	if s.db == nil {
		return nil, nil
	}
	rows, err := s.db.SQL.QueryContext(ctx, "SELECT friend_id FROM friendship WHERE user_id = ?", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *serverState) broadcastProfile(ctx context.Context, row *db.UserRow) {
	user := toPublicUser(row)
	if user == nil {
		return
	}
	friends, _ := s.friendIDs(ctx, row.ID)
	targets := make([]string, 0, len(friends)+1)
	targets = append(targets, friends...)
	targets = append(targets, row.ID)
	s.pushToUsers(targets, "chat", userProfilePayload{
		Kind: "user-profile",
		User: profileUserPayload{
			ID:          user.ID,
			Username:    user.Username,
			DisplayName: user.DisplayName,
			Avatar:      user.Avatar,
			UpdatedAt:   user.UpdatedAt,
		},
	})
}

func (s *serverState) broadcastOwnSettings(row *db.UserRow) {
	user := toPublicUser(row)
	if user == nil {
		return
	}
	s.pushToUser(row.ID, "user", ownSettingsEvent{
		Kind: "account-settings",
		Settings: accountSettingsPayload{
			Stealth:          user.Stealth,
			AllowRemoteLogin: user.AllowRemoteLogin,
			ForwardEnabled:   user.ForwardEnabled,
			ForwardURL:       user.ForwardURL,
			TwoFactorEnabled: user.TwoFactorEnabled,
		},
	})
}
