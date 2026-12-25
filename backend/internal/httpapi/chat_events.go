package httpapi

import (
	"context"

	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

func (s *serverState) chatMarkNotificationRef(ctx context.Context, userID, kind, refID string) {
	if s == nil || s.db == nil {
		return
	}
	_ = s.chatRepo().markNotificationRef(ctx, userID, kind, refID, timeutil.NowMs())
}

func (s *serverState) chatNotifyMessage(ctx context.Context, conv *chatConversationRow, sender *db.UserRow, preview string, silentFor map[string]bool, kind string, cache *chatDisplayCache) {
	if conv == nil || sender == nil {
		return
	}
	if cache == nil {
		cache = newChatDisplayCache(s, ctx)
	}
	if kind == "" {
		kind = "message"
	}
	members, err := s.chatRepo().listMembers(ctx, conv.ID)
	if err != nil {
		return
	}
	direct := conv.Type == chatConvDirect
	for _, member := range members {
		if member.UserID == sender.ID {
			continue
		}
		muted := member.Muted == 1 || silentFor[member.UserID]
		if !muted && direct {
			muted, _ = s.chatRepo().isMuted(ctx, member.UserID, sender.ID)
		}
		fallback := sender.DisplayName
		if fallback == "" {
			fallback = sender.Username
		}
		senderName := s.chatDisplayNameForUser(cache, member.UserID, sender.ID, conv, fallback)
		title := conv.Name
		if direct {
			title = senderName
		} else if title == "" {
			title = "群聊"
		}
		body := preview
		if !direct {
			body = senderName + "：" + preview
		}
		payload := map[string]any{
			"conversationId": conv.ID,
			"kind":           kind,
			"avatar":         chatUserAvatarURL(sender),
		}
		if muted {
			payload["silent"] = true
		}
		s.notificationPush(notificationPushInput{
			UserID:    member.UserID,
			Kind:      "chat",
			Title:     title,
			Body:      body,
			App:       "chat",
			Payload:   payload,
			DedupeKey: "chat:" + conv.ID,
			RefType:   "chat",
			RefID:     conv.ID,
		})
	}
}

func (s *serverState) chatPublishMessageToConversation(ctx context.Context, convID string, row *chatMessageRow, cache *chatDisplayCache, conv *chatConversationRow) {
	if row == nil {
		return
	}
	if conv == nil {
		conv, _ = s.chatRepo().findConversation(ctx, convID)
	}
	memberIDs, err := s.chatRepo().listActiveMemberIDs(ctx, convID)
	if err != nil {
		return
	}
	for _, memberID := range memberIDs {
		s.pushToUser(memberID, "chat", map[string]any{
			"conversationId": convID,
			"message":        chatMessagePublicToMap(s.chatToPublicMessage(row, memberID, cache, conv)),
		})
	}
}

func (s *serverState) chatPublishConversationEvent(ctx context.Context, convID string, data map[string]any, excludeUserID string) {
	memberIDs, err := s.chatRepo().listActiveMemberIDs(ctx, convID)
	if err != nil {
		return
	}
	targets := make([]string, 0, len(memberIDs))
	for _, memberID := range memberIDs {
		if memberID == excludeUserID {
			continue
		}
		targets = append(targets, memberID)
	}
	if len(targets) == 0 {
		return
	}
	payload := make(map[string]any, len(data)+1)
	payload["conversationId"] = convID
	for k, v := range data {
		payload[k] = v
	}
	s.pushToUsers(targets, "chat", payload)
}

func (s *serverState) chatPublishGroupEvent(ctx context.Context, convID string, data map[string]any, extraUserIDs []string) {
	activeIDs, err := s.chatRepo().listActiveMemberIDs(ctx, convID)
	if err != nil {
		return
	}
	seen := make(map[string]bool, len(activeIDs)+len(extraUserIDs))
	targets := make([]string, 0, len(activeIDs)+len(extraUserIDs))
	for _, uid := range activeIDs {
		if uid == "" || seen[uid] {
			continue
		}
		seen[uid] = true
		targets = append(targets, uid)
	}
	for _, uid := range extraUserIDs {
		if uid == "" || seen[uid] {
			continue
		}
		seen[uid] = true
		targets = append(targets, uid)
	}
	if len(targets) == 0 {
		return
	}
	payload := make(map[string]any, len(data)+1)
	payload["conversationId"] = convID
	for k, v := range data {
		payload[k] = v
	}
	s.pushToUsers(targets, "chat", payload)
}

func chatMessagePublicToMap(msg *chatMessagePublic) map[string]any {
	if msg == nil {
		return nil
	}
	return map[string]any{
		"id":             msg.ID,
		"conversationId": msg.ConversationID,
		"fromId":         msg.FromID,
		"fromName":       msg.FromName,
		"fromAvatar":     msg.FromAvatar,
		"type":           msg.Type,
		"content":        msg.Content,
		"fileUrl":        msg.FileURL,
		"thumbUrl":       msg.ThumbURL,
		"size":           msg.Size,
		"name":           msg.Name,
		"duration":       msg.Duration,
		"replyTo":        msg.ReplyTo,
		"createdAt":      msg.CreatedAt,
		"mine":           msg.Mine,
	}
}
