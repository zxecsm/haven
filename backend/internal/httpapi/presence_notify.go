package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"go.uber.org/zap"
)

// presenceOfflineDelay 是离线通知防抖时间的测试覆盖值；非正值时读取动态配置。
var presenceOfflineDelay time.Duration

type presenceChatEvent struct {
	Kind   string `json:"kind"`
	UserID string `json:"userId"`
	Online bool   `json:"online"`
}

type presenceNotifierState struct {
	mu          sync.Mutex
	knownOnline map[string]bool
	timers      map[string]*time.Timer
	stopped     bool
}

var (
	notifPresenceStatesMu sync.Mutex
	notifPresenceStates   = map[*serverState]*presenceNotifierState{}
)

// initPresenceNotifications 监听账号级在线状态变化，给好友发送上线/离线通知。
// 幂等：同一 serverState 只注册一次。
func (s *serverState) initPresenceNotifications() {
	if s == nil {
		return
	}
	notifPresenceStatesMu.Lock()
	if _, exists := notifPresenceStates[s]; exists {
		notifPresenceStatesMu.Unlock()
		return
	}
	st := &presenceNotifierState{
		knownOnline: map[string]bool{},
		timers:      map[string]*time.Timer{},
	}
	notifPresenceStates[s] = st
	notifPresenceStatesMu.Unlock()

	s.setPresenceChangeHook(func(userID string, online bool) {
		s.notifHandlePresenceChange(st, userID, online)
	})
}

// stopPresenceNotifications 停止该实例尚未触发的离线确认定时器。
func (s *serverState) stopPresenceNotifications() {
	notifPresenceStatesMu.Lock()
	st := notifPresenceStates[s]
	notifPresenceStatesMu.Unlock()
	if st == nil {
		return
	}
	st.mu.Lock()
	st.stopped = true
	for key, timer := range st.timers {
		if timer != nil {
			timer.Stop()
		}
		delete(st.timers, key)
	}
	st.mu.Unlock()
}

func (s *serverState) notifHandlePresenceChange(st *presenceNotifierState, userID string, online bool) {
	if s == nil || st == nil || userID == "" {
		return
	}
	st.mu.Lock()
	if st.stopped {
		st.mu.Unlock()
		return
	}
	if online {
		if pending, exists := st.timers[userID]; exists {
			if pending != nil {
				pending.Stop()
			}
			delete(st.timers, userID)
			st.mu.Unlock()
			return
		}
		if st.knownOnline[userID] {
			st.mu.Unlock()
			return
		}
		st.knownOnline[userID] = true
		st.mu.Unlock()
		s.notifyPresence(userID, true)
		return
	}
	if pending, exists := st.timers[userID]; exists {
		if pending != nil {
			pending.Stop()
		}
		delete(st.timers, userID)
	}
	delay := presenceOfflineDelay
	if delay <= 0 {
		delay = time.Duration(s.chatSettings().PresenceOfflineDelaySeconds) * time.Second
	}
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		st.mu.Lock()
		if st.stopped || st.timers[userID] != timer {
			st.mu.Unlock()
			return
		}
		delete(st.timers, userID)
		if s.isUserOnline(userID) {
			st.mu.Unlock()
			return
		}
		delete(st.knownOnline, userID)
		st.mu.Unlock()
		s.notifyPresence(userID, false)
	})
	st.timers[userID] = timer
	st.mu.Unlock()
}

// notifyPresence 给指定用户的所有好友发送上线/离线通知。
// - 隐身用户不触发
// - 只给好友发（非好友看不到在线状态）
// - 同一好友的未读上线/离线通知按 dedupeKey 合并
func (s *serverState) notifyPresence(userID string, online bool) {
	if !s.notifDBReady() {
		return
	}
	ctx := context.Background()
	user, err := s.db.Users.FindByID(ctx, userID)
	if err != nil {
		s.notifDebug("在线通知读取用户失败", zap.String("userId", userID), zap.Error(err))
		return
	}
	if user == nil || user.Status != "active" || user.Stealth == 1 {
		return
	}
	name := user.DisplayName
	if name == "" {
		name = user.Username
	}
	avatar := ""
	if pub := toPublicUser(user); pub != nil {
		avatar = pub.Avatar
	}

	rows, err := s.db.SQL.QueryContext(ctx,
		`SELECT u.id FROM friendship f
		 JOIN user u ON u.id = f.friend_id
		 WHERE f.user_id = ? AND u.status = 'active'
		 ORDER BY u.username COLLATE NOCASE`, userID)
	if err != nil {
		s.notifDebug("在线通知查询好友失败", zap.String("userId", userID), zap.Error(err))
		return
	}
	var friendIDs []string
	for rows.Next() {
		var friendID string
		if scanErr := rows.Scan(&friendID); scanErr != nil {
			_ = rows.Close()
			s.notifDebug("在线通知读取好友失败", zap.String("userId", userID), zap.Error(scanErr))
			return
		}
		friendIDs = append(friendIDs, friendID)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		s.notifDebug("在线通知遍历好友失败", zap.String("userId", userID), zap.Error(err))
		return
	}
	_ = rows.Close()

	for _, friendID := range friendIDs {
		remark := ""
		muted := false
		var remarkValue string
		var mutedValue int
		relErr := s.db.SQL.QueryRowContext(ctx,
			`SELECT remark, muted FROM friendship WHERE user_id = ? AND friend_id = ?`,
			friendID, userID).Scan(&remarkValue, &mutedValue)
		if relErr == nil {
			remark = remarkValue
			muted = mutedValue == 1
		} else if !errors.Is(relErr, sql.ErrNoRows) {
			s.notifDebug("在线通知读取好友关系失败",
				zap.String("userId", userID), zap.String("friendId", friendID), zap.Error(relErr))
			continue
		}

		conversationID := ""
		directKey := userID + ":" + friendID
		if friendID < userID {
			directKey = friendID + ":" + userID
		}
		var cid string
		convErr := s.db.SQL.QueryRowContext(ctx,
			`SELECT id FROM chat_conversation WHERE direct_key = ? AND type = 'direct'`,
			directKey).Scan(&cid)
		if convErr == nil {
			conversationID = cid
		} else if !errors.Is(convErr, sql.ErrNoRows) {
			s.notifDebug("在线通知查询会话失败", zap.String("userId", userID), zap.Error(convErr))
		}

		label := remark
		if label == "" {
			label = name
		}
		stateText := "离线了"
		if online {
			stateText = "上线了"
		}
		payload := map[string]any{
			"conversationId": conversationID,
			"peerId":         userID,
			"online":         online,
			"avatar":         avatar,
		}
		if muted {
			payload["silent"] = true
		}
		s.notificationPush(notificationPushInput{
			UserID:    friendID,
			Kind:      "presence",
			Title:     label + " " + stateText,
			Body:      "",
			App:       "chat",
			Payload:   payload,
			DedupeKey: "presence:" + userID,
			RefType:   "presence",
			RefID:     userID,
		})
		s.pushToUser(friendID, "chat", presenceChatEvent{Kind: "presence", UserID: userID, Online: online})
	}
}
