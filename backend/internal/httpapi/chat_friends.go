package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"math"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/utils/cursor"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

const (
	chatFriendRequestTTLDays       = 30
	chatFriendRequestRetentionDays = 90
	chatDayMs                      = int64(24 * 60 * 60 * 1000)
)

func chatPendingCutoff(now int64) int64 {
	return now - int64(chatFriendRequestTTLDays)*chatDayMs
}

func (s *serverState) chatPendingCutoff(now int64) int64 {
	return now - int64(s.chatSettings().FriendRequestTtlDays)*chatDayMs
}

func (s *serverState) chatMaxFriends() int {
	value := s.config.Get().Limits.Friends.Max
	if value <= 0 {
		return 5000
	}
	return value
}

func (s *serverState) chatRequireActiveUser(ctx context.Context, repo *chatRepo, userID, message string) (*db.UserRow, error) {
	user, err := repo.findUserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if user == nil || user.Status != "active" {
		return nil, apperr.NotFound(message)
	}
	return user, nil
}

func (s *serverState) chatFriendUserPublic(ctx context.Context, repo *chatRepo, row *db.UserRow, viewerID string, showOnline bool) chatFriendUser {
	remark := ""
	groupNickname := ""
	if viewerID != "" && viewerID != row.ID {
		remark, _ = repo.getRemark(ctx, viewerID, row.ID)
		groupNickname, _ = repo.sharedGroupNickname(ctx, viewerID, row.ID)
	}
	displayName := chatPickDisplayName(remark, groupNickname, row.DisplayName, row.Username)
	if displayName == "" {
		displayName = row.Username
	}
	return chatFriendUser{
		ID: row.ID, Username: row.Username, DisplayName: displayName,
		Avatar: chatUserAvatarURL(row),
		Online: showOnline && s.isUserOnline(row.ID) && row.Stealth != 1,
	}
}

func (s *serverState) chatFriendRequestPublic(ctx context.Context, repo *chatRepo, row *chatFriendRequestRow, user *db.UserRow, viewerID string) chatFriendRequestPublic {
	return chatFriendRequestPublic{
		ID:        row.ID,
		User:      s.chatFriendUserPublic(ctx, repo, user, viewerID, false),
		CreatedAt: row.CreatedAt,
	}
}

func (s *serverState) chatFriendProfile(ctx context.Context, userID, targetID string) (*chatFriendUserProfile, error) {
	repo := s.chatRepo()
	target, err := s.chatRequireActiveUser(ctx, repo, targetID, "用户不存在")
	if err != nil {
		return nil, err
	}
	self := userID == targetID
	relation := "none"
	var requestID *string
	if !self {
		friend, err := repo.isFriend(ctx, userID, targetID)
		if err != nil {
			return nil, err
		}
		if friend {
			relation = "friend"
		} else {
			pending, err := repo.findPendingBetween(ctx, userID, targetID, s.chatPendingCutoff(timeutil.NowMs()))
			if err != nil {
				return nil, err
			}
			if pending != nil {
				if pending.FromID == userID {
					relation = "pending_out"
				} else {
					relation = "pending_in"
				}
				rid := pending.ID
				requestID = &rid
			}
		}
	}
	var conversationID *string
	if !self {
		conv, err := repo.findDirectConversation(ctx, userID, targetID)
		if err != nil {
			return nil, err
		}
		if conv != nil {
			cid := conv.ID
			conversationID = &cid
		}
	}
	showOnline := self || relation == "friend"
	friendUser := s.chatFriendUserPublic(ctx, repo, target, userID, showOnline)
	return &chatFriendUserProfile{
		chatFriendSearchUser: chatFriendSearchUser{
			chatFriendUser: friendUser, Relation: relation, RequestID: requestID,
		},
		Self: self, ConversationID: conversationID,
	}, nil
}

func (s *serverState) chatFriendSearch(ctx context.Context, userID, query string, page, limit int, rawCursor string) (*chatFriendSearchPageResponse, error) {
	repo := s.chatRepo()
	keyword := noteTrimSpace(query)
	pageSize := chatNormalizeSmallPageSize(limit)
	total, err := s.db.Users.CountNonFriends(ctx, userID, keyword)
	if err != nil {
		return nil, err
	}
	scope := "chat:friend-search:" + keyword
	cutoff := s.chatPendingCutoff(timeutil.NowMs())

	mapRows := func(rows []*db.UserRow) ([]chatFriendSearchUser, error) {
		if len(rows) == 0 {
			return make([]chatFriendSearchUser, 0), nil
		}
		ids := make([]string, 0, len(rows))
		for _, user := range rows {
			ids = append(ids, user.ID)
		}
		requests, err := repo.pendingAmong(ctx, userID, ids, cutoff)
		if err != nil {
			return nil, err
		}
		pendingByPeer := make(map[string]chatFriendRequestRow)
		for _, request := range requests {
			peerID := request.FromID
			if request.FromID == userID {
				peerID = request.ToID
			}
			if _, ok := pendingByPeer[peerID]; !ok {
				pendingByPeer[peerID] = request
			}
		}
		out := make([]chatFriendSearchUser, 0, len(rows))
		for _, user := range rows {
			relation := "none"
			var requestID *string
			if pending, ok := pendingByPeer[user.ID]; ok {
				if pending.FromID == userID {
					relation = "pending_out"
				} else {
					relation = "pending_in"
				}
				rid := pending.ID
				requestID = &rid
			}
			out = append(out, chatFriendSearchUser{
				chatFriendUser: s.chatFriendUserPublic(ctx, repo, user, userID, false),
				Relation:       relation, RequestID: requestID,
			})
		}
		return out, nil
	}

	if keyword != "" {
		rankScope := scope + ":rank"
		offset := 0
		if rawCursor != "" {
			decoded, decodeErr := searchDecodeOffsetCursor(rawCursor, rankScope)
			if decodeErr != nil {
				return nil, decodeErr
			}
			offset = decoded
		} else {
			lastPage := int(math.Max(1, math.Ceil(float64(total)/float64(pageSize))))
			current := page
			if current < 1 {
				current = 1
			}
			if current > lastPage {
				current = lastPage
			}
			offset = (current - 1) * pageSize
		}
		rows, listErr := s.db.Users.ListNonFriends(ctx, userID, keyword, pageSize+1, offset)
		if listErr != nil {
			return nil, listErr
		}
		pageRows := rows
		if len(pageRows) > pageSize {
			pageRows = pageRows[:pageSize]
		}
		items, mapErr := mapRows(pageRows)
		if mapErr != nil {
			return nil, mapErr
		}
		var nextCursor *string
		if len(rows) > pageSize {
			nextCursor, mapErr = searchEncodeOffsetCursor(rankScope, offset+pageSize)
			if mapErr != nil {
				return nil, mapErr
			}
		}
		return &chatFriendSearchPageResponse{
			Items: items, Total: total, Page: offset/pageSize + 1, PageSize: pageSize, NextCursor: nextCursor,
		}, nil
	}

	if rawCursor != "" {
		values, err := cursor.Decode(rawCursor, scope)
		if err != nil {
			return nil, err
		}
		if len(values) < 2 {
			return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
		}
		username, okUser := values[0].(string)
		curID, okID := values[1].(string)
		if !okUser || !okID {
			return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
		}
		rows, err := repo.listNonFriendsAfter(ctx, userID, keyword, username, curID, pageSize+1)
		if err != nil {
			return nil, err
		}
		pageData, err := cursor.ToCursorPage(rows, pageSize, func(u *db.UserRow) (string, error) {
			return cursor.Encode(scope, []cursor.Value{u.Username, u.ID})
		})
		if err != nil {
			return nil, err
		}
		items, err := mapRows(pageData.Items)
		if err != nil {
			return nil, err
		}
		return &chatFriendSearchPageResponse{
			Items: items, Total: total, Page: 1, PageSize: pageSize, NextCursor: pageData.NextCursor,
		}, nil
	}

	lastPage := int(math.Max(1, math.Ceil(float64(total)/float64(pageSize))))
	current := page
	if current < 1 {
		current = 1
	}
	if current > lastPage {
		current = lastPage
	}
	var rows []*db.UserRow
	if total > 0 {
		rows, err = s.db.Users.ListNonFriends(ctx, userID, keyword, pageSize, (current-1)*pageSize)
		if err != nil {
			return nil, err
		}
	}
	items, err := mapRows(rows)
	if err != nil {
		return nil, err
	}
	var nextCursor *string
	if int64(current*pageSize) < total && len(rows) > 0 {
		last := rows[len(rows)-1]
		encoded, err := cursor.Encode(scope, []cursor.Value{last.Username, last.ID})
		if err != nil {
			return nil, err
		}
		nextCursor = &encoded
	}
	return &chatFriendSearchPageResponse{
		Items: items, Total: total, Page: current, PageSize: pageSize, NextCursor: nextCursor,
	}, nil
}

func chatNormalizeSmallPageSize(limit int) int {
	if limit <= 0 {
		return 20
	}
	if limit > 50 {
		return 50
	}
	return limit
}

func (s *serverState) chatFriendListRequests(ctx context.Context, userID string) (*chatFriendListRequestsResponse, error) {
	repo := s.chatRepo()
	cutoff := s.chatPendingCutoff(timeutil.NowMs())
	incomingRows, err := repo.listIncoming(ctx, userID, cutoff)
	if err != nil {
		return nil, err
	}
	incoming := make([]chatFriendRequestPublic, 0, len(incomingRows))
	for i := range incomingRows {
		request := &incomingRows[i]
		user, err := repo.findUserByID(ctx, request.FromID)
		if err != nil {
			return nil, err
		}
		if user == nil || user.Status != "active" {
			continue
		}
		incoming = append(incoming, s.chatFriendRequestPublic(ctx, repo, request, user, userID))
	}
	outgoingRows, err := repo.listOutgoing(ctx, userID, cutoff)
	if err != nil {
		return nil, err
	}
	outgoing := make([]chatFriendRequestPublic, 0, len(outgoingRows))
	for i := range outgoingRows {
		request := &outgoingRows[i]
		user, err := repo.findUserByID(ctx, request.ToID)
		if err != nil {
			return nil, err
		}
		if user == nil || user.Status != "active" {
			continue
		}
		outgoing = append(outgoing, s.chatFriendRequestPublic(ctx, repo, request, user, userID))
	}
	return &chatFriendListRequestsResponse{Incoming: incoming, Outgoing: outgoing}, nil
}

func (s *serverState) chatFriendSendRequest(ctx context.Context, userID, targetID string) (*chatFriendRequestSendResponse, error) {
	repo := s.chatRepo()
	if targetID == userID {
		return nil, apperr.BadRequest("不能添加自己为朋友")
	}
	maxFriends := s.chatMaxFriends()
	friendCount, err := repo.countFriends(ctx, userID)
	if err != nil {
		return nil, err
	}
	if friendCount >= int64(maxFriends) {
		return nil, apperr.BadRequest(fmt.Sprintf("好友数量已达上限（%d）", maxFriends))
	}
	if _, err := s.chatRequireActiveUser(ctx, repo, targetID, "用户不存在"); err != nil {
		return nil, err
	}
	friend, err := repo.isFriend(ctx, userID, targetID)
	if err != nil {
		return nil, err
	}
	if friend {
		return nil, apperr.Conflict("你们已经是朋友了")
	}
	now := timeutil.NowMs()
	pending, err := repo.findPendingBetween(ctx, userID, targetID, s.chatPendingCutoff(now))
	if err != nil {
		return nil, err
	}
	if pending != nil {
		if pending.FromID == userID {
			return nil, apperr.Conflict("好友申请已发送，等待对方确认")
		}
		result, err := s.chatFriendAccept(ctx, userID, pending.ID)
		if err != nil {
			return nil, err
		}
		friendCopy := result.Friend
		return &chatFriendRequestSendResponse{
			Accepted: true, Request: nil, Friend: &friendCopy, Conversation: result.Conversation,
		}, nil
	}
	created, err := repo.createRequest(ctx, id.New(), userID, targetID, now)
	if err != nil {
		return nil, err
	}
	sender, err := s.chatRequireActiveUser(ctx, repo, userID, "用户不存在")
	if err != nil {
		return nil, err
	}
	senderPublic := s.chatFriendUserPublic(ctx, repo, sender, targetID, false)
	requestPublic := s.chatFriendRequestPublic(ctx, repo, created, sender, targetID)
	s.notificationPush(notificationPushInput{
		UserID: targetID, Kind: "friend",
		Title:     senderPublic.DisplayName + " 请求添加你为朋友",
		Body:      "打开聊天，在「新的朋友」里确认是否同意",
		App:       "chat",
		Payload:   map[string]any{"tab": "requests", "avatar": senderPublic.Avatar},
		DedupeKey: "friend-request:" + sender.ID,
		RefType:   "friend", RefID: sender.ID,
	})
	s.pushToUser(targetID, "chat", map[string]any{"kind": "friend-request", "request": requestPublic})
	return &chatFriendRequestSendResponse{
		Accepted: false, Request: &requestPublic, Friend: nil,
	}, nil
}

func (s *serverState) chatFriendAccept(ctx context.Context, userID, requestID string) (*chatFriendAcceptResponse, error) {
	repo := s.chatRepo()
	request, err := repo.findRequestByID(ctx, requestID)
	if err != nil {
		return nil, err
	}
	now := timeutil.NowMs()
	if request == nil || request.ToID != userID || request.Status != "pending" {
		return nil, apperr.NotFound("好友申请不存在或已处理")
	}
	if request.CreatedAt <= s.chatPendingCutoff(now) {
		_ = repo.updateRequestStatus(ctx, request.ID, "cancelled", now)
		return nil, apperr.NotFound("好友申请不存在或已处理")
	}
	requester, err := s.chatRequireActiveUser(ctx, repo, request.FromID, "申请人不存在")
	if err != nil {
		return nil, err
	}
	me, err := s.chatRequireActiveUser(ctx, repo, userID, "用户不存在")
	if err != nil {
		return nil, err
	}
	maxFriends := s.chatMaxFriends()
	myCount, err := repo.countFriends(ctx, userID)
	if err != nil {
		return nil, err
	}
	reqCount, err := repo.countFriends(ctx, requester.ID)
	if err != nil {
		return nil, err
	}
	if myCount >= int64(maxFriends) || reqCount >= int64(maxFriends) {
		return nil, apperr.BadRequest(fmt.Sprintf("好友数量已达上限（%d）", maxFriends))
	}
	conversationID := ""
	txNow := timeutil.NowMs()
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txRepo := chatTxRepo(tx)
		if err := txRepo.updateRequestStatus(ctx, request.ID, "accepted", txNow); err != nil {
			return err
		}
		if err := txRepo.addFriend(ctx, userID, requester.ID, txNow); err != nil {
			return err
		}
		if err := txRepo.addFriend(ctx, requester.ID, userID, txNow); err != nil {
			return err
		}
		if err := txRepo.closePendingBetween(ctx, userID, requester.ID, txNow); err != nil {
			return err
		}
		conv, err := s.chatEnsureDirectConversation(ctx, txRepo, userID, requester.ID)
		if err != nil {
			return err
		}
		conversationID = conv.ID
		return nil
	}); err != nil {
		return nil, err
	}
	myConversation, err := s.chatConversation(ctx, userID, conversationID)
	if err != nil {
		return nil, err
	}
	requesterConversation, err := s.chatConversation(ctx, requester.ID, conversationID)
	if err != nil {
		return nil, err
	}
	meForRequester := s.chatFriendUserPublic(ctx, repo, me, requester.ID, true)
	requesterForMe := s.chatFriendUserPublic(ctx, repo, requester, userID, true)
	s.chatMarkNotificationRef(ctx, userID, "friend", requester.ID)
	s.notificationPush(notificationPushInput{
		UserID: requester.ID, Kind: "friend",
		Title:     meForRequester.DisplayName + " 已同意你的好友申请",
		Body:      "你们现在可以聊天了",
		App:       "chat",
		Payload:   map[string]any{"conversationId": conversationID, "avatar": chatUserAvatarURL(me)},
		DedupeKey: "friend-accepted:" + me.ID,
		RefType:   "friend", RefID: me.ID,
	})
	s.pushToUser(requester.ID, "chat", map[string]any{
		"kind": "friend-accepted", "friend": meForRequester, "conversation": requesterConversation,
	})
	s.pushToUser(userID, "chat", map[string]any{
		"kind": "friend-accepted", "friend": requesterForMe, "conversation": myConversation,
	})
	return &chatFriendAcceptResponse{Friend: requesterForMe, Conversation: myConversation}, nil
}

func (s *serverState) chatFriendReject(ctx context.Context, userID, requestID string) (map[string]any, error) {
	repo := s.chatRepo()
	request, err := repo.findRequestByID(ctx, requestID)
	if err != nil {
		return nil, err
	}
	now := timeutil.NowMs()
	if request == nil || request.ToID != userID || request.Status != "pending" {
		return nil, apperr.NotFound("好友申请不存在或已处理")
	}
	if request.CreatedAt <= s.chatPendingCutoff(now) {
		_ = repo.updateRequestStatus(ctx, request.ID, "cancelled", now)
		return nil, apperr.NotFound("好友申请不存在或已处理")
	}
	if err := repo.updateRequestStatus(ctx, request.ID, "rejected", now); err != nil {
		return nil, err
	}
	me, err := s.chatRequireActiveUser(ctx, repo, userID, "用户不存在")
	if err != nil {
		return nil, err
	}
	meForRequester := s.chatFriendUserPublic(ctx, repo, me, request.FromID, false)
	s.chatMarkNotificationRef(ctx, userID, "friend", request.FromID)
	s.notificationPush(notificationPushInput{
		UserID: request.FromID, Kind: "friend",
		Title:     meForRequester.DisplayName + " 拒绝了你的好友申请",
		Body:      "",
		App:       "chat",
		Payload:   map[string]any{"tab": "requests", "avatar": chatUserAvatarURL(me)},
		DedupeKey: "friend-rejected:" + me.ID,
		RefType:   "friend", RefID: me.ID,
	})
	s.pushToUser(request.FromID, "chat", map[string]any{
		"kind": "friend-request-rejected", "requestId": request.ID,
	})
	return map[string]any{"rejected": true}, nil
}

func (s *serverState) chatFriendCancel(ctx context.Context, userID, requestID string) (map[string]any, error) {
	repo := s.chatRepo()
	request, err := repo.findRequestByID(ctx, requestID)
	if err != nil {
		return nil, err
	}
	now := timeutil.NowMs()
	if request == nil || request.FromID != userID || request.Status != "pending" {
		return nil, apperr.NotFound("好友申请不存在或已处理")
	}
	if request.CreatedAt <= s.chatPendingCutoff(now) {
		_ = repo.updateRequestStatus(ctx, request.ID, "cancelled", now)
		return nil, apperr.NotFound("好友申请不存在或已处理")
	}
	if err := repo.updateRequestStatus(ctx, request.ID, "cancelled", now); err != nil {
		return nil, err
	}
	sender, err := s.chatRequireActiveUser(ctx, repo, userID, "用户不存在")
	if err != nil {
		return nil, err
	}
	senderForTarget := s.chatFriendUserPublic(ctx, repo, sender, request.ToID, false)
	s.chatMarkNotificationRef(ctx, request.ToID, "friend", sender.ID)
	s.notificationPush(notificationPushInput{
		UserID: request.ToID, Kind: "friend",
		Title:     senderForTarget.DisplayName + " 撤回了好友申请",
		Body:      "",
		App:       "chat",
		Payload:   map[string]any{"tab": "requests", "avatar": chatUserAvatarURL(sender)},
		DedupeKey: "friend-cancelled:" + sender.ID,
		RefType:   "friend", RefID: sender.ID,
	})
	s.pushToUser(request.ToID, "chat", map[string]any{
		"kind": "friend-request-cancelled", "requestId": request.ID,
	})
	return map[string]any{"cancelled": true}, nil
}

func (s *serverState) chatFriendSetRemark(ctx context.Context, userID, friendID, remark string) (map[string]any, error) {
	repo := s.chatRepo()
	friend, err := repo.isFriend(ctx, userID, friendID)
	if err != nil {
		return nil, err
	}
	if !friend {
		return nil, apperr.NotFound("你们还不是朋友")
	}
	value := truncateString(noteTrimSpace(remark), 32)
	if err := repo.updateRemark(ctx, userID, friendID, value); err != nil {
		return nil, err
	}
	s.pushToUser(userID, "chat", map[string]any{"kind": "friend-remark", "friendId": friendID, "remark": value})
	return map[string]any{"friendId": friendID, "remark": value}, nil
}

func (s *serverState) chatFriendSetMuted(ctx context.Context, userID, friendID string, muted bool) (map[string]any, error) {
	repo := s.chatRepo()
	friend, err := repo.isFriend(ctx, userID, friendID)
	if err != nil {
		return nil, err
	}
	if !friend {
		return nil, apperr.NotFound("你们还不是朋友")
	}
	if err := repo.setMuted(ctx, userID, friendID, muted); err != nil {
		return nil, err
	}
	s.pushToUser(userID, "chat", map[string]any{"kind": "friend-muted", "friendId": friendID, "muted": muted})
	return map[string]any{"friendId": friendID, "muted": muted}, nil
}

func (s *serverState) chatFriendSetMutedMany(ctx context.Context, userID string, friendIDs []string, muted bool) (map[string]any, error) {
	repo := s.chatRepo()
	ids, err := repo.friendIDsAmong(ctx, userID, chatUniqueStrings(friendIDs))
	if err != nil {
		return nil, err
	}
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txRepo := chatTxRepo(tx)
		for _, friendID := range ids {
			if err := txRepo.setMuted(ctx, userID, friendID, muted); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if len(ids) > 0 {
		s.pushToUser(userID, "chat", map[string]any{"kind": "friend-muted", "friendIds": ids, "muted": muted})
	}
	return map[string]any{"updated": len(ids), "muted": muted}, nil
}

func (s *serverState) chatFriendRemove(ctx context.Context, userID, friendID string) (map[string]any, error) {
	repo := s.chatRepo()
	friend, err := repo.isFriend(ctx, userID, friendID)
	if err != nil {
		return nil, err
	}
	if !friend {
		return nil, apperr.NotFound("你们还不是朋友")
	}
	conv, err := repo.findDirectConversation(ctx, userID, friendID)
	if err != nil {
		return nil, err
	}
	conversationID := ""
	attachments := make([]string, 0)
	if conv != nil {
		conversationID = conv.ID
		attachments, err = repo.fileContentsInConversation(ctx, conv.ID)
		if err != nil {
			return nil, err
		}
	}
	myRemark, err := repo.getRemark(ctx, friendID, userID)
	if err != nil {
		return nil, err
	}
	now := timeutil.NowMs()
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txRepo := chatTxRepo(tx)
		if err := txRepo.removeFriend(ctx, userID, friendID); err != nil {
			return err
		}
		if err := txRepo.removeFriend(ctx, friendID, userID); err != nil {
			return err
		}
		if err := txRepo.closePendingBetween(ctx, userID, friendID, now); err != nil {
			return err
		}
		if conv != nil {
			if _, err := txRepo.deleteConversation(ctx, conv.ID); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if err := s.chatDropUnusedAttachments(ctx, attachments); err != nil {
		s.logger.Warn("清理聊天附件引用失败")
	}
	s.pushToUser(userID, "chat", map[string]any{"kind": "conversation-removed", "conversationId": conversationID, "peerId": friendID})
	s.pushToUser(friendID, "chat", map[string]any{"kind": "conversation-removed", "conversationId": conversationID, "peerId": userID})
	s.pushToUser(userID, "chat", map[string]any{"kind": "friend-removed", "friendId": friendID})
	s.pushToUser(friendID, "chat", map[string]any{"kind": "friend-removed", "friendId": userID})
	me, err := repo.findUserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if me != nil {
		sharedNick, _ := repo.sharedGroupNickname(ctx, friendID, userID)
		myTitleName := chatPickDisplayName(myRemark, sharedNick, me.DisplayName, me.Username)
		if myTitleName == "" {
			myTitleName = me.Username
		}
		s.notificationPush(notificationPushInput{
			UserID: friendID, Kind: "friend",
			Title:     myTitleName + " 已将你从好友中删除",
			Body:      "好友关系和聊天记录已清空",
			App:       "",
			Payload:   map[string]any{"avatar": chatUserAvatarURL(me)},
			DedupeKey: "friend-removed:" + me.ID,
			RefType:   "friend", RefID: me.ID,
		})
	}
	return map[string]any{"removed": true}, nil
}

func (s *serverState) chatFriendRemoveMany(ctx context.Context, userID string, friendIDs []string) (map[string]any, error) {
	repo := s.chatRepo()
	ids := make([]string, 0, len(friendIDs))
	for _, fid := range chatUniqueStrings(friendIDs) {
		if fid != userID {
			ids = append(ids, fid)
		}
	}
	if len(ids) == 0 {
		return map[string]any{"removed": 0}, nil
	}
	existing, err := repo.friendIDsAmong(ctx, userID, ids)
	if err != nil {
		return nil, err
	}
	if len(existing) == 0 {
		return map[string]any{"removed": 0}, nil
	}
	attachmentSet := make(map[string]bool)
	remarks := make(map[string]string)
	conversations := make(map[string]string)
	convIDs := make([]string, 0)
	for _, friendID := range existing {
		conv, err := repo.findDirectConversation(ctx, userID, friendID)
		if err != nil {
			return nil, err
		}
		if conv != nil {
			conversations[friendID] = conv.ID
			convIDs = append(convIDs, conv.ID)
			keys, err := repo.fileContentsInConversation(ctx, conv.ID)
			if err != nil {
				return nil, err
			}
			for _, key := range keys {
				attachmentSet[key] = true
			}
		}
		remark, err := repo.getRemark(ctx, friendID, userID)
		if err != nil {
			return nil, err
		}
		remarks[friendID] = remark
	}
	now := timeutil.NowMs()
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txRepo := chatTxRepo(tx)
		for _, friendID := range existing {
			if err := txRepo.removeFriend(ctx, userID, friendID); err != nil {
				return err
			}
			if err := txRepo.removeFriend(ctx, friendID, userID); err != nil {
				return err
			}
			if err := txRepo.closePendingBetween(ctx, userID, friendID, now); err != nil {
				return err
			}
			conv, err := txRepo.findDirectConversation(ctx, userID, friendID)
			if err != nil {
				return err
			}
			if conv != nil {
				if _, err := txRepo.deleteConversation(ctx, conv.ID); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	attachmentKeys := make([]string, 0, len(attachmentSet))
	for key := range attachmentSet {
		attachmentKeys = append(attachmentKeys, key)
	}
	if err := s.chatDropUnusedAttachments(ctx, attachmentKeys); err != nil {
		s.logger.Warn("清理聊天附件引用失败")
	}
	me, err := repo.findUserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	for _, friendID := range existing {
		conversationID := conversations[friendID]
		s.pushToUser(friendID, "chat", map[string]any{
			"kind": "conversation-removed", "conversationId": conversationID, "peerId": userID,
		})
		s.pushToUser(friendID, "chat", map[string]any{"kind": "friend-removed", "friendId": userID})
		if me == nil {
			continue
		}
		sharedNick, _ := repo.sharedGroupNickname(ctx, friendID, userID)
		myTitleName := chatPickDisplayName(remarks[friendID], sharedNick, me.DisplayName, me.Username)
		if myTitleName == "" {
			myTitleName = me.Username
		}
		s.notificationPush(notificationPushInput{
			UserID: friendID, Kind: "friend",
			Title:     myTitleName + " 已将你从好友中删除",
			Body:      "好友关系和聊天记录已清空",
			App:       "",
			Payload:   map[string]any{"avatar": chatUserAvatarURL(me)},
			DedupeKey: "friend-removed:" + me.ID,
			RefType:   "friend", RefID: me.ID,
		})
	}
	s.pushToUser(userID, "chat", map[string]any{
		"kind": "conversation-removed", "conversationIds": convIDs, "peerIds": existing,
	})
	s.pushToUser(userID, "chat", map[string]any{"kind": "friend-removed", "friendIds": existing})
	return map[string]any{"removed": len(existing)}, nil
}
