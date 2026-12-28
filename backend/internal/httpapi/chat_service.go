package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/cursor"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

type chatConversationQuery struct {
	Page     int
	PageSize int
	Q        string
	Cursor   string
}

type chatDisplayCache struct {
	s                *serverState
	ctx              context.Context
	repo             *chatRepo
	users            map[string]*db.UserRow
	usersLoaded      map[string]bool
	remarks          map[string]string
	remarksLoaded    map[string]bool
	groupNicknames   map[string]string
	groupNickLoaded  map[string]bool
	sharedNicknames  map[string]string
	sharedNickLoaded map[string]bool
	messages         map[string]*chatMessageRow
	messagesLoaded   map[string]bool
	watermarks       map[string]chatWatermark
	watermarkLoaded  map[string]bool
	joinedRowids     map[string]int64
	joinedLoaded     map[string]bool
	blobs            map[string]*chatBlobInfo
	blobsLoaded      map[string]bool
}

func newChatDisplayCache(s *serverState, ctx context.Context) *chatDisplayCache {
	return &chatDisplayCache{
		s: s, ctx: ctx, repo: s.chatRepo(),
		users: make(map[string]*db.UserRow), usersLoaded: make(map[string]bool),
		remarks: make(map[string]string), remarksLoaded: make(map[string]bool),
		groupNicknames: make(map[string]string), groupNickLoaded: make(map[string]bool),
		sharedNicknames: make(map[string]string), sharedNickLoaded: make(map[string]bool),
		messages: make(map[string]*chatMessageRow), messagesLoaded: make(map[string]bool),
		watermarks: make(map[string]chatWatermark), watermarkLoaded: make(map[string]bool),
		joinedRowids: make(map[string]int64), joinedLoaded: make(map[string]bool),
		blobs: make(map[string]*chatBlobInfo), blobsLoaded: make(map[string]bool),
	}
}

func (c *chatDisplayCache) cachedUser(userID string) *db.UserRow {
	if userID == "" {
		return nil
	}
	if c.usersLoaded[userID] {
		return c.users[userID]
	}
	row, _ := c.repo.findUserByID(c.ctx, userID)
	c.users[userID] = row
	c.usersLoaded[userID] = true
	return row
}

func (c *chatDisplayCache) cachedRemark(viewerID, targetID string) string {
	if viewerID == "" || targetID == "" || viewerID == targetID {
		return ""
	}
	key := viewerID + ":" + targetID
	if c.remarksLoaded[key] {
		return c.remarks[key]
	}
	remark, _ := c.repo.getRemark(c.ctx, viewerID, targetID)
	c.remarks[key] = remark
	c.remarksLoaded[key] = true
	return remark
}

func (c *chatDisplayCache) cachedGroupNickname(convID, userID string) string {
	if convID == "" || userID == "" {
		return ""
	}
	key := convID + ":" + userID
	if c.groupNickLoaded[key] {
		return c.groupNicknames[key]
	}
	nickname, _ := c.repo.findMemberNickname(c.ctx, convID, userID)
	c.groupNicknames[key] = nickname
	c.groupNickLoaded[key] = true
	return nickname
}

func (c *chatDisplayCache) cachedSharedGroupNickname(viewerID, targetID string) string {
	if viewerID == "" || targetID == "" || viewerID == targetID {
		return ""
	}
	key := viewerID + ":" + targetID
	if c.sharedNickLoaded[key] {
		return c.sharedNicknames[key]
	}
	nickname, _ := c.repo.sharedGroupNickname(c.ctx, viewerID, targetID)
	c.sharedNicknames[key] = nickname
	c.sharedNickLoaded[key] = true
	return nickname
}

func (c *chatDisplayCache) cachedJoinedRowid(userID, convID string) int64 {
	key := userID + ":" + convID
	if c.joinedLoaded[key] {
		return c.joinedRowids[key]
	}
	member, _ := c.repo.findActiveMember(c.ctx, convID, userID)
	var joined int64
	if member != nil {
		joined = member.JoinedRowid
	}
	c.joinedRowids[key] = joined
	c.joinedLoaded[key] = true
	return joined
}

func (c *chatDisplayCache) cachedWatermark(userID, convID string) chatWatermark {
	key := userID + ":" + convID
	if c.watermarkLoaded[key] {
		return c.watermarks[key]
	}
	w := chatWatermark{}
	thread, err := c.repo.findThread(c.ctx, userID, convID)
	if err == nil && thread != nil && thread.ClearedAt.Valid {
		w.At = thread.ClearedAt
		w.ID = chatStringOrEmpty(thread.ClearedID)
	}
	c.watermarks[key] = w
	c.watermarkLoaded[key] = true
	return w
}

func (c *chatDisplayCache) cachedMessage(msgID string) *chatMessageRow {
	if msgID == "" {
		return nil
	}
	if c.messagesLoaded[msgID] {
		return c.messages[msgID]
	}
	row, err := c.repo.findMessage(c.ctx, msgID)
	if err != nil {
		row = nil
	}
	c.messages[msgID] = row
	c.messagesLoaded[msgID] = true
	return row
}

func (c *chatDisplayCache) preloadReplyTargets(rows []*chatMessageRow) {
	ids := make([]string, 0)
	seen := make(map[string]bool)
	for _, row := range rows {
		if row == nil || !row.ReplyToID.Valid || row.ReplyToID.String == "" {
			continue
		}
		rid := row.ReplyToID.String
		if c.messagesLoaded[rid] || seen[rid] {
			continue
		}
		seen[rid] = true
		ids = append(ids, rid)
	}
	if len(ids) == 0 {
		return
	}
	found, _ := c.repo.findMessagesByIDs(c.ctx, ids)
	for i := range found {
		row := found[i]
		c.messages[row.ID] = &row
		c.messagesLoaded[row.ID] = true
	}
	for _, rid := range ids {
		if !c.messagesLoaded[rid] {
			c.messages[rid] = nil
			c.messagesLoaded[rid] = true
		}
	}
}

func (c *chatDisplayCache) cachedBlob(hash string) *chatBlobInfo {
	if hash == "" {
		return nil
	}
	if c.blobsLoaded[hash] {
		return c.blobs[hash]
	}
	blob, err := c.repo.findBlob(c.ctx, hash)
	if err != nil {
		blob = nil
	}
	c.blobs[hash] = blob
	c.blobsLoaded[hash] = true
	return blob
}

func (s *serverState) chatWatermarkFor(ctx context.Context, userID, convID string) (chatWatermark, error) {
	thread, err := s.chatRepo().findThread(ctx, userID, convID)
	if err != nil {
		return chatWatermark{}, err
	}
	if thread == nil || !thread.ClearedAt.Valid {
		return chatWatermark{}, nil
	}
	return chatWatermark{At: thread.ClearedAt, ID: chatStringOrEmpty(thread.ClearedID)}, nil
}

func chatVisibleAfterWatermark(row *chatMessageRow, watermark chatWatermark) bool {
	if !watermark.At.Valid {
		return true
	}
	return row.CreatedAt > watermark.At.Int64 ||
		(row.CreatedAt == watermark.At.Int64 && row.ID > watermark.ID)
}

func chatMessageVisibleToMember(row *chatMessageRow, watermark chatWatermark, joinedRowid int64) bool {
	if joinedRowid > 0 && row.Rowid <= joinedRowid {
		return false
	}
	return chatVisibleAfterWatermark(row, watermark)
}

func (s *serverState) chatDisplayNameForUser(cache *chatDisplayCache, viewerID, targetID string, conv *chatConversationRow, fallback string) string {
	if targetID == "" {
		return fallback
	}
	user := cache.cachedUser(targetID)
	remark := cache.cachedRemark(viewerID, targetID)
	groupNickname := ""
	if conv != nil {
		if conv.Type == chatConvGroup {
			groupNickname = cache.cachedGroupNickname(conv.ID, targetID)
		} else if conv.Type == chatConvDirect && targetID != viewerID {
			groupNickname = cache.cachedSharedGroupNickname(viewerID, targetID)
		}
	}
	displayName := ""
	username := ""
	if user != nil {
		displayName = user.DisplayName
		username = user.Username
	}
	if name := chatPickDisplayName(remark, groupNickname, displayName, username); name != "" {
		return name
	}
	return fallback
}

func (s *serverState) chatToPublicReply(row *chatMessageRow, viewerID string, cache *chatDisplayCache, conv *chatConversationRow) *chatReplyPublic {
	if row == nil || !row.ReplyToID.Valid || row.ReplyToID.String == "" {
		return nil
	}
	replyID := row.ReplyToID.String
	target := cache.cachedMessage(replyID)
	unavailable := func() *chatReplyPublic {
		return &chatReplyPublic{
			ID: replyID, FromID: "", FromName: "", FromAvatar: "",
			Type: chatTypeSystem, Preview: "消息不可见", Recalled: false, Available: false, CreatedAt: 0,
		}
	}
	if target == nil || target.ConversationID != row.ConversationID {
		return unavailable()
	}
	joinedRowid := cache.cachedJoinedRowid(viewerID, row.ConversationID)
	if joinedRowid > 0 && target.Rowid <= joinedRowid {
		return unavailable()
	}
	if !chatVisibleAfterWatermark(target, cache.cachedWatermark(viewerID, row.ConversationID)) {
		return unavailable()
	}
	recalled := target.Type == chatTypeSystem
	available := true
	sender := cache.cachedUser(chatStringOrEmpty(target.FromID))
	fromName := "系统"
	fromAvatar := ""
	if target.FromID.Valid && target.FromID.String != "" {
		fromName = s.chatDisplayNameForUser(cache, viewerID, target.FromID.String, conv, "系统")
		if sender != nil {
			fromAvatar = chatUserAvatarURL(sender)
		}
	}
	return &chatReplyPublic{
		ID: target.ID, FromID: chatStringOrEmpty(target.FromID), FromName: fromName,
		FromAvatar: fromAvatar, Type: target.Type, Preview: chatPreviewForMessage(*target),
		Recalled: recalled, Available: available, CreatedAt: target.CreatedAt,
	}
}

func (s *serverState) chatToPublicMessage(row *chatMessageRow, viewerID string, cache *chatDisplayCache, conv *chatConversationRow) *chatMessagePublic {
	hasFile := row.Type == chatTypeImage || row.Type == chatTypeFile || row.Type == chatTypeVoice
	size := int64(0)
	fileURL := ""
	if hasFile {
		if blob := cache.cachedBlob(row.Content); blob != nil {
			size = blob.Size
		}
		fileURL = "/api/chat/file/" + row.Content
	}
	fromIDValue := chatStringOrEmpty(row.FromID)
	sender := cache.cachedUser(fromIDValue)
	isSystem := row.Type == chatTypeSystem
	senderName := "系统"
	if fromIDValue != "" {
		senderName = s.chatDisplayNameForUser(cache, viewerID, fromIDValue, conv, "系统")
	}
	content := row.Content
	if isSystem && fromIDValue != "" {
		content = senderName + " 撤回了一条消息"
	} else if hasFile {
		content = ""
	}
	fromID := ""
	if !isSystem {
		fromID = fromIDValue
	}
	fromName := "系统"
	if !isSystem && sender != nil {
		fromName = senderName
	}
	fromAvatar := ""
	if !isSystem && sender != nil {
		fromAvatar = chatUserAvatarURL(sender)
	}
	thumbURL := ""
	if row.Type == chatTypeImage && fileURL != "" {
		if size >= 100*1024 {
			thumbURL = "/api/chat/thumb/" + row.Content
		} else {
			thumbURL = fileURL
		}
	}
	mine := !isSystem && fromIDValue != "" && fromIDValue == viewerID
	return &chatMessagePublic{
		ID: row.ID, ConversationID: row.ConversationID,
		FromID: fromID, FromName: fromName, FromAvatar: fromAvatar,
		Type: row.Type, Content: content, FileURL: fileURL, ThumbURL: thumbURL,
		Size: size, Name: row.Meta, Duration: row.Duration,
		ReplyTo:   s.chatToPublicReply(row, viewerID, cache, conv),
		CreatedAt: row.CreatedAt, Mine: mine,
	}
}

func chatFirstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func (s *serverState) chatToPublicConversation(row *chatConversationListRow, viewerID, draft string, cache *chatDisplayCache) *chatConversationPublic {
	direct := row.ConversationType == chatConvDirect
	peerID := chatStringOrEmpty(row.PeerID)
	self := direct && peerID == viewerID
	peerDisplayName := chatStringOrEmpty(row.PeerDisplayName)
	peerUsername := chatStringOrEmpty(row.PeerUsername)
	nickname := chatFirstNonEmpty(peerDisplayName, peerUsername)
	groupNickname := row.PeerGroupNickname
	remark := row.Remark
	displayName := row.ConversationName
	if self {
		displayName = "文件传输助手"
	} else if direct {
		displayName = chatPickDisplayName(remark, groupNickname, peerDisplayName, peerUsername)
	}
	var lastMessage *chatMessagePublic
	if row.MID.Valid && row.MID.String != "" {
		msg := &chatMessageRow{
			Rowid: 0, ID: row.MID.String, ConversationID: row.ConversationID,
			FromID:  row.MFromID,
			Type:    chatStringOr(row.MType, chatTypeText),
			Content: chatStringOrEmpty(row.MContent), Meta: chatStringOrEmpty(row.MMeta),
			Duration: chatNullFloat(row.MDuration), ReplyToID: row.MReplyToID,
			CreatedAt: chatNullInt(row.MCreatedAt),
		}
		var sender *db.UserRow
		mFromID := chatStringOrEmpty(row.MFromID)
		if mFromID != "" {
			sender = cache.cachedUser(mFromID)
			if sender == nil {
				sender = &db.UserRow{
					ID:          mFromID,
					Username:    chatFirstNonEmpty(chatStringOrEmpty(row.MFromUsername), chatStringOrEmpty(row.MFromName)),
					DisplayName: chatStringOrEmpty(row.MFromName),
					Avatar:      chatStringOrEmpty(row.MFromAvatar),
					UpdatedAt:   chatNullInt(row.MFromUpdatedAt),
				}
			}
		}
		hasFile := msg.Type == chatTypeImage || msg.Type == chatTypeFile || msg.Type == chatTypeVoice
		size := int64(0)
		fileURL := ""
		if hasFile {
			if blob := cache.cachedBlob(msg.Content); blob != nil {
				size = blob.Size
			}
			fileURL = "/api/chat/file/" + msg.Content
		}
		isSystem := msg.Type == chatTypeSystem
		lastGroupNickname := chatStringOrEmpty(row.MFromNickname)
		if direct && mFromID == peerID {
			lastGroupNickname = groupNickname
		}
		senderDisplay := chatStringOrEmpty(row.MFromName)
		senderUsername := chatStringOrEmpty(row.MFromUsername)
		if sender != nil {
			senderDisplay = chatFirstNonEmpty(sender.DisplayName, senderDisplay)
			senderUsername = chatFirstNonEmpty(sender.Username, senderUsername)
		}
		lastSenderName := chatPickDisplayName(chatStringOrEmpty(row.MFromRemark), lastGroupNickname, senderDisplay, senderUsername)
		content := msg.Content
		if isSystem && mFromID != "" {
			content = chatFirstNonEmpty(lastSenderName, "某位成员") + " 撤回了一条消息"
		} else if hasFile {
			content = ""
		}
		thumbURL := ""
		if msg.Type == chatTypeImage && fileURL != "" {
			if size >= 100*1024 {
				thumbURL = "/api/chat/thumb/" + msg.Content
			} else {
				thumbURL = fileURL
			}
		}
		fromID := ""
		if !isSystem {
			fromID = mFromID
		}
		fromName := "系统"
		if !isSystem {
			fromName = chatFirstNonEmpty(lastSenderName, "系统")
		}
		fromAvatar := ""
		if !isSystem && sender != nil {
			fromAvatar = chatUserAvatarURL(sender)
		}
		lastMessage = &chatMessagePublic{
			ID: msg.ID, ConversationID: row.ConversationID,
			FromID: fromID, FromName: fromName, FromAvatar: fromAvatar,
			Type: msg.Type, Content: content, FileURL: fileURL, ThumbURL: thumbURL,
			Size: size, Name: msg.Meta, Duration: msg.Duration,
			ReplyTo:   s.chatToPublicReply(msg, viewerID, cache, &chatConversationRow{ID: row.ConversationID, Type: row.ConversationType}),
			CreatedAt: msg.CreatedAt, Mine: !isSystem && mFromID == viewerID,
		}
	} else if row.LastMessageKind != "" {
		if row.LastMessageKind == "cleared" {
			lastMessage = &chatMessagePublic{
				ID: "thread:cleared", ConversationID: row.ConversationID,
				FromID: "", FromName: "", FromAvatar: "",
				Type: chatTypeSystem, Content: row.LastMessagePreview,
				FileURL: "", ThumbURL: "", Size: 0, Name: "", Duration: 0, ReplyTo: nil,
				CreatedAt: row.LastMessageAt, Mine: false,
			}
		} else {
			fromUser := cache.cachedUser(row.LastMessageFrom)
			fromName := ""
			if row.LastMessageFrom != "" {
				fromName = s.chatDisplayNameForUser(cache, viewerID, row.LastMessageFrom, &chatConversationRow{ID: row.ConversationID, Type: row.ConversationType}, "")
			}
			lastMessage = &chatMessagePublic{
				ID: "thread:" + row.LastMessageKind, ConversationID: row.ConversationID,
				FromID: row.LastMessageFrom, FromName: conditionalString(fromUser != nil, fromName, ""),
				FromAvatar: conditionalString(fromUser != nil, chatUserAvatarURL(fromUser), ""),
				Type:       chatTypeText, Content: row.LastMessagePreview,
				FileURL: "", ThumbURL: "", Size: 0, Name: "", Duration: 0, ReplyTo: nil,
				CreatedAt: row.LastMessageAt, Mine: row.LastMessageFrom == viewerID,
			}
		}
	}
	avatar := ""
	if direct {
		avatar = chatAvatarURL(peerID, chatStringOrEmpty(row.PeerAvatar), chatNullInt(row.PeerUpdatedAt))
	} else if row.ConversationAvatar != "" {
		avatar = "/api/chat/avatar/" + row.ConversationAvatar
	}
	online := false
	if direct && !self {
		stealth := chatNullInt(row.PeerStealth)
		online = s.isUserOnline(peerID) && stealth != 1
	}
	return &chatConversationPublic{
		ID: row.ConversationID, Type: row.ConversationType,
		Name: displayName, DisplayName: displayName,
		Nickname:      conditionalString(self, "文件传输助手", nickname),
		GroupNickname: conditionalString(self, "", groupNickname),
		Remark:        remark, Username: peerUsername, Avatar: avatar, PeerID: conditionalString(direct, peerID, ""),
		Self: self, Online: online, Muted: row.Muted == 1, Pinned: row.PinnedAt.Valid,
		Unread: row.Unread, Draft: draft, LastMessage: lastMessage,
		MemberCount: row.MemberCount, Role: row.Role, Announcement: row.Announcement,
		OwnerID: chatStringOrEmpty(row.OwnerID), CreatedAt: row.ConversationCreatedAt, UpdatedAt: row.ConversationUpdatedAt,
	}
}

func chatNullInt(v sql.NullInt64) int64 {
	if !v.Valid {
		return 0
	}
	return v.Int64
}

func chatNullFloat(v sql.NullFloat64) float64 {
	if !v.Valid {
		return 0
	}
	return v.Float64
}

func conditionalString(cond bool, a, b string) string {
	if cond {
		return a
	}
	return b
}

/* ----------------------------- conversation ops ----------------------------- */

func (s *serverState) chatRequireConversationMember(ctx context.Context, repo *chatRepo, userID, convID string) (*chatConversationRow, *chatMemberRow, error) {
	conv, err := repo.findConversation(ctx, convID)
	if err != nil {
		return nil, nil, err
	}
	if conv == nil {
		return nil, nil, apperr.NotFound("会话不存在")
	}
	member, err := repo.findActiveMember(ctx, convID, userID)
	if err != nil {
		return nil, nil, err
	}
	if member == nil {
		return nil, nil, apperr.NotFound("会话不存在")
	}
	return conv, member, nil
}

func (s *serverState) chatDirectPeerID(ctx context.Context, repo *chatRepo, convID, viewerID string) (string, error) {
	ids, err := repo.listActiveMemberIDs(ctx, convID)
	if err != nil {
		return "", err
	}
	for _, uid := range ids {
		if uid != viewerID {
			return uid, nil
		}
	}
	return viewerID, nil
}

func (s *serverState) chatAssertCanChatDirect(ctx context.Context, repo *chatRepo, conv *chatConversationRow, userID string) error {
	if conv.Type != chatConvDirect {
		return nil
	}
	peerID, err := s.chatDirectPeerID(ctx, repo, conv.ID, userID)
	if err != nil {
		return err
	}
	if peerID == userID {
		return nil
	}
	friend, err := repo.isFriend(ctx, userID, peerID)
	if err != nil {
		return err
	}
	if !friend {
		return apperr.Forbidden("你们还不是朋友，请先发送好友申请")
	}
	return nil
}

func (s *serverState) chatEnsureSelfConversation(ctx context.Context, repo *chatRepo, userID string) (*chatConversationRow, error) {
	now := timeutil.NowMs()
	conv, err := repo.findDirectConversation(ctx, userID, userID)
	if err != nil {
		return nil, err
	}
	if conv == nil {
		conv = &chatConversationRow{
			ID: id.New(), Type: chatConvDirect, DirectKey: chatDirectKey(userID, userID),
			MemberCount: 1, CreatedAt: now, UpdatedAt: now,
		}
		if err := repo.insertConversation(ctx, conv); err != nil {
			return nil, err
		}
	}
	member, err := repo.findActiveMember(ctx, conv.ID, userID)
	if err != nil {
		return nil, err
	}
	if member == nil {
		if err := repo.insertMember(ctx, conv.ID, userID, chatRoleMember, now); err != nil {
			return nil, err
		}
	}
	peer := userID
	if err := repo.ensureThread(ctx, userID, conv.ID, &peer, now); err != nil {
		return nil, err
	}
	return conv, nil
}

func (s *serverState) chatEnsureDirectConversation(ctx context.Context, repo *chatRepo, userA, userB string) (*chatConversationRow, error) {
	now := timeutil.NowMs()
	conv, err := repo.findDirectConversation(ctx, userA, userB)
	if err != nil {
		return nil, err
	}
	if conv == nil {
		memberCount := int64(2)
		if userA == userB {
			memberCount = 1
		}
		conv = &chatConversationRow{
			ID: id.New(), Type: chatConvDirect, DirectKey: chatDirectKey(userA, userB),
			MemberCount: memberCount, CreatedAt: now, UpdatedAt: now,
		}
		if err := repo.insertConversation(ctx, conv); err != nil {
			return nil, err
		}
	}
	members := []string{userA}
	if userA != userB {
		members = []string{userA, userB}
	}
	for _, memberID := range members {
		active, err := repo.findActiveMember(ctx, conv.ID, memberID)
		if err != nil {
			return nil, err
		}
		if active == nil {
			if err := repo.insertMember(ctx, conv.ID, memberID, chatRoleMember, now); err != nil {
				return nil, err
			}
		}
		peerID := memberID
		if userA != userB {
			if memberID == userA {
				peerID = userB
			} else {
				peerID = userA
			}
		}
		if err := repo.ensureThread(ctx, memberID, conv.ID, &peerID, now); err != nil {
			return nil, err
		}
	}
	return conv, nil
}

func chatClampPageSize(value, maxValue, fallback int) int {
	if value <= 0 {
		value = fallback
	}
	if value < 1 {
		value = 1
	}
	if value > maxValue {
		value = maxValue
	}
	return value
}

func (s *serverState) chatListConversations(ctx context.Context, userID string, opts chatConversationQuery) (*chatConversationPageResponse, error) {
	keyword := noteTrimSpace(opts.Q)
	pageSize := opts.PageSize
	if pageSize <= 0 {
		pageSize = 200
	}
	if pageSize > 200 {
		pageSize = 200
	}
	if pageSize < 1 {
		pageSize = 1
	}
	scope := "chat:conversations:" + keyword
	if _, err := s.chatEnsureSelfConversation(ctx, s.chatRepo(), userID); err != nil {
		return nil, err
	}
	repo := s.chatRepo()
	total, err := repo.countThreads(ctx, userID, keyword)
	if err != nil {
		return nil, err
	}
	cache := newChatDisplayCache(s, ctx)

	mapRows := func(rows []chatConversationListRow) ([]chatConversationPublic, error) {
		msgRows := make([]*chatMessageRow, 0, len(rows))
		convIDs := make([]string, 0, len(rows))
		for i := range rows {
			row := &rows[i]
			convIDs = append(convIDs, row.ConversationID)
			if row.MID.Valid && row.MID.String != "" {
				msgRows = append(msgRows, &chatMessageRow{
					ID: row.MID.String, ConversationID: row.ConversationID,
					ReplyToID: row.MReplyToID,
				})
			}
		}
		cache.preloadReplyTargets(msgRows)
		draftRows, err := repo.draftsFor(ctx, userID, convIDs)
		if err != nil {
			return nil, err
		}
		drafts := make(map[string]string, len(draftRows))
		for _, draft := range draftRows {
			drafts[draft.ConversationID] = draft.Content
		}
		out := make([]chatConversationPublic, 0, len(rows))
		for i := range rows {
			row := &rows[i]
			out = append(out, *s.chatToPublicConversation(row, userID, drafts[row.ConversationID], cache))
		}
		return out, nil
	}

	if opts.Cursor != "" {
		values, err := cursor.Decode(opts.Cursor, scope)
		if err != nil {
			return nil, err
		}
		if len(values) < 3 {
			return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
		}
		rank, okRank := chatCursorNumber(values[0])
		lastAt, okAt := chatCursorNumber(values[1])
		convID, okConv := values[2].(string)
		if !okRank || !okAt || !okConv {
			return nil, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
		}
		rows, err := repo.listThreadsAfter(ctx, userID, pageSize+1, keyword, int(rank), lastAt, convID)
		if err != nil {
			return nil, err
		}
		pageData, err := cursor.ToCursorPage(rows, pageSize, func(row chatConversationListRow) (string, error) {
			return cursor.Encode(scope, []cursor.Value{row.SortRank, row.LastMessageAt, row.ConversationID})
		})
		if err != nil {
			return nil, err
		}
		items, err := mapRows(pageData.Items)
		if err != nil {
			return nil, err
		}
		return &chatConversationPageResponse{
			Items: items, Total: total, Page: 1, PageSize: pageSize, NextCursor: pageData.NextCursor,
		}, nil
	}

	pageCount := int(math.Max(1, math.Ceil(float64(total)/float64(pageSize))))
	page := opts.Page
	if page < 1 {
		page = 1
	}
	if page > pageCount {
		page = pageCount
	}
	offset := (page - 1) * pageSize
	rows, err := repo.listThreads(ctx, userID, pageSize, offset, keyword)
	if err != nil {
		return nil, err
	}
	items, err := mapRows(rows)
	if err != nil {
		return nil, err
	}
	var nextCursor *string
	if page*pageSize < int(total) && len(rows) > 0 {
		last := rows[len(rows)-1]
		encoded, err := cursor.Encode(scope, []cursor.Value{last.SortRank, last.LastMessageAt, last.ConversationID})
		if err != nil {
			return nil, err
		}
		nextCursor = &encoded
	}
	return &chatConversationPageResponse{
		Items: items, Total: total, Page: page, PageSize: pageSize, NextCursor: nextCursor,
	}, nil
}

func chatCursorNumber(v any) (int64, bool) {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return 0, false
		}
		if math.Trunc(x) == x && math.Abs(x) <= 9007199254740991 {
			return int64(x), true
		}
		return 0, false
	case int:
		return int64(x), true
	case int64:
		return x, true
	default:
		return 0, false
	}
}

func (s *serverState) chatConversation(ctx context.Context, userID, convID string) (*chatConversationPublic, error) {
	repo := s.chatRepo()
	if _, err := s.chatEnsureSelfConversation(ctx, repo, userID); err != nil {
		return nil, err
	}
	if _, _, err := s.chatRequireConversationMember(ctx, repo, userID, convID); err != nil {
		return nil, err
	}
	row, err := repo.findThreadRow(ctx, userID, convID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		conv, err := repo.findConversation(ctx, convID)
		if err != nil {
			return nil, err
		}
		if conv == nil {
			return nil, apperr.NotFound("会话不存在")
		}
		var peerID *string
		if conv.Type == chatConvDirect {
			peer, err := s.chatDirectPeerID(ctx, repo, convID, userID)
			if err != nil {
				return nil, err
			}
			peerID = &peer
		}
		if err := repo.ensureThread(ctx, userID, convID, peerID, timeutil.NowMs()); err != nil {
			return nil, err
		}
		row, err = repo.findThreadRow(ctx, userID, convID)
		if err != nil {
			return nil, err
		}
	}
	if row == nil {
		return nil, apperr.NotFound("会话不存在")
	}
	draft, err := repo.getDraft(ctx, userID, convID)
	if err != nil {
		return nil, err
	}
	draftContent := ""
	if draft != nil {
		draftContent = draft.Content
	}
	cache := newChatDisplayCache(s, ctx)
	if row.MID.Valid && row.MID.String != "" {
		cache.preloadReplyTargets([]*chatMessageRow{{ID: row.MID.String, ConversationID: convID, ReplyToID: row.MReplyToID}})
	}
	return s.chatToPublicConversation(row, userID, draftContent, cache), nil
}

func (s *serverState) chatTotalUnread(ctx context.Context, userID string) (int64, error) {
	return s.chatRepo().totalUnread(ctx, userID)
}

func (s *serverState) chatListMessages(ctx context.Context, userID, convID string, query chatMessageQuery) ([]chatMessagePublic, error) {
	repo := s.chatRepo()
	conv, member, err := s.chatRequireConversationMember(ctx, repo, userID, convID)
	if err != nil {
		return nil, err
	}
	watermark, err := s.chatWatermarkFor(ctx, userID, convID)
	if err != nil {
		return nil, err
	}
	cache := newChatDisplayCache(s, ctx)
	cache.watermarks[userID+":"+convID] = watermark
	cache.watermarkLoaded[userID+":"+convID] = true
	cache.joinedRowids[userID+":"+convID] = member.JoinedRowid
	cache.joinedLoaded[userID+":"+convID] = true

	var rows []chatMessageRow
	if query.After != nil {
		rows, err = repo.listMessagesAfter(ctx, convID, watermark, *query.After, query.AfterID, query.Limit, member.JoinedRowid)
	} else {
		rows, err = repo.listMessages(ctx, convID, watermark, query, member.JoinedRowid)
		if err == nil {
			for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
				rows[i], rows[j] = rows[j], rows[i]
			}
		}
	}
	if err != nil {
		return nil, err
	}
	ptrRows := make([]*chatMessageRow, 0, len(rows))
	for i := range rows {
		ptrRows = append(ptrRows, &rows[i])
	}
	cache.preloadReplyTargets(ptrRows)
	out := make([]chatMessagePublic, 0, len(rows))
	for i := range rows {
		out = append(out, *s.chatToPublicMessage(&rows[i], userID, cache, conv))
	}
	return out, nil
}

func (s *serverState) chatResolveReplyTarget(ctx context.Context, repo *chatRepo, userID, convID string, joinedRowid int64, replyToID string) (*chatMessageRow, error) {
	if replyToID == "" {
		return nil, nil
	}
	target, err := repo.findMessage(ctx, replyToID)
	if err != nil {
		return nil, err
	}
	if target == nil || target.ConversationID != convID {
		return nil, apperr.BadRequest("回复的消息不存在")
	}
	if target.Type == chatTypeSystem {
		return nil, apperr.BadRequest("该消息不支持回复")
	}
	watermark, err := s.chatWatermarkFor(ctx, userID, convID)
	if err != nil {
		return nil, err
	}
	if !chatMessageVisibleToMember(target, watermark, joinedRowid) {
		return nil, apperr.BadRequest("回复的消息不存在")
	}
	return target, nil
}

func (s *serverState) chatSend(ctx context.Context, userID string, input chatSendInput) (*chatMessagePublic, error) {
	repo := s.chatRepo()
	conv, member, err := s.chatRequireConversationMember(ctx, repo, userID, input.ConversationID)
	if err != nil {
		return nil, err
	}
	if err := s.chatAssertCanChatDirect(ctx, repo, conv, userID); err != nil {
		return nil, err
	}
	idempotentResult := func(existing *chatMessageRow) (*chatMessagePublic, error) {
		if chatStringOrEmpty(existing.FromID) == userID &&
			existing.ConversationID == input.ConversationID &&
			(member.JoinedRowid <= 0 || existing.Rowid > member.JoinedRowid) {
			return s.chatToPublicMessage(existing, userID, newChatDisplayCache(s, ctx), conv), nil
		}
		return nil, apperr.Conflict("消息 ID 冲突")
	}
	if input.ID != "" {
		existing, err := repo.findMessage(ctx, input.ID)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			return idempotentResult(existing)
		}
	}
	replyTarget, err := s.chatResolveReplyTarget(ctx, repo, userID, input.ConversationID, member.JoinedRowid, input.ReplyToID)
	if err != nil {
		return nil, err
	}

	content := ""
	meta := ""
	duration := float64(0)
	if input.Type == chatTypeText {
		content = noteTrimSpace(input.Text)
		if content == "" {
			return nil, apperr.BadRequest("消息不能为空")
		}
		if jsLength(content) > 4000 {
			return nil, apperr.BadRequest("消息过长")
		}
	} else {
		if input.Key == "" || !library.IsBlobHash(input.Key) {
			return nil, apperr.BadRequest("附件无效")
		}
		blob, err := repo.findBlob(ctx, input.Key)
		if err != nil {
			return nil, err
		}
		if blob == nil {
			return nil, apperr.BadRequest("附件不存在")
		}
		refUser, refHash, ok, err := repo.findChatRef(ctx, chatUploadOwnerID(userID, input.Key))
		if err != nil {
			return nil, err
		}
		if !ok || refUser != userID || refHash != input.Key {
			return nil, apperr.BadRequest("附件不存在")
		}
		limits := chatUploadLimits(s.config.Get().Uploads)
		if blob.Size > limits[input.Type] {
			return nil, apperr.BadRequest("附件大小超过限制")
		}
		mimeValue := strings.ToLower(blob.Mime)
		if input.Type == chatTypeImage {
			if _, ok := chatImageMimeExt[mimeValue]; !ok {
				return nil, apperr.BadRequest("只支持 PNG/JPG/GIF/WebP/AVIF 图片")
			}
		}
		if input.Type == chatTypeVoice {
			if _, ok := chatVoiceMimeExt[mimeValue]; !ok {
				return nil, apperr.BadRequest("不支持的语音格式")
			}
		}
		content = input.Key
		fallback := "文件"
		if input.Type == chatTypeImage {
			fallback = "图片"
		}
		meta = uploadSanitizeName(input.Name, fallback)
		if input.Duration != nil {
			duration = *input.Duration
		}
		if math.IsNaN(duration) || math.IsInf(duration, 0) || duration < 0 || duration > 3600 {
			duration = 0
		}
	}

	now := timeutil.NowMs()
	memberIDs, err := repo.listActiveMemberIDs(ctx, input.ConversationID)
	if err != nil {
		return nil, err
	}
	msgID := input.ID
	if msgID == "" {
		msgID = id.New()
	}
	var fromID sql.NullString
	fromID = sql.NullString{String: userID, Valid: true}
	var replyTo sql.NullString
	if replyTarget != nil {
		replyTo = sql.NullString{String: replyTarget.ID, Valid: true}
	}
	var inserted *chatMessageRow
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txRepo := chatTxRepo(tx)
		row, err := txRepo.insertMessage(ctx, chatMessageRow{
			ID: msgID, ConversationID: input.ConversationID, FromID: fromID,
			Type: input.Type, Content: content, Meta: meta, Duration: duration,
			ReplyToID: replyTo, CreatedAt: now,
		})
		if err != nil {
			return err
		}
		inserted = row
		if err := txRepo.deleteDraft(ctx, userID, input.ConversationID); err != nil {
			return err
		}
		if err := txRepo.touchThreads(ctx, input.ConversationID, memberIDs, conv.Type == chatConvDirect, row.ID, row.CreatedAt, &userID); err != nil {
			return err
		}
		return txRepo.updateConversation(ctx, input.ConversationID, chatConversationPatch{Now: now})
	}); err != nil {
		if input.ID != "" && chatIsUniqueConstraintError(err) {
			existing, findErr := repo.findMessage(ctx, input.ID)
			if findErr != nil {
				return nil, findErr
			}
			if existing != nil {
				return idempotentResult(existing)
			}
		}
		return nil, err
	}
	cache := newChatDisplayCache(s, ctx)
	sender, err := repo.findUserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if sender != nil {
		preview := chatNotificationPreview(input.Type, content, meta)
		s.chatNotifyMessage(ctx, conv, sender, preview, nil, "message", cache)
	}
	s.chatPublishMessageToConversation(ctx, input.ConversationID, inserted, cache, conv)
	return s.chatToPublicMessage(inserted, userID, cache, conv), nil
}

func chatIsUniqueConstraintError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToUpper(err.Error())
	return strings.Contains(msg, "UNIQUE CONSTRAINT FAILED") || strings.Contains(msg, "CONSTRAINT_UNIQUE") ||
		strings.Contains(msg, "CONSTRAINT FAILED: UNIQUE")
}

func chatUploadLimits(uploads config.UploadsConfig) map[string]int64 {
	return map[string]int64{
		chatTypeImage: uploads.ChatImage,
		chatTypeVoice: uploads.ChatVoice,
		chatTypeFile:  uploads.ChatFile,
	}
}

func (s *serverState) chatPostSystemMessage(ctx context.Context, convID, text string) error {
	repo := s.chatRepo()
	conv, err := repo.findConversation(ctx, convID)
	if err != nil {
		return err
	}
	if conv == nil {
		return nil
	}
	now := timeutil.NowMs()
	memberIDs, err := repo.listActiveMemberIDs(ctx, convID)
	if err != nil {
		return err
	}
	var inserted *chatMessageRow
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txRepo := chatTxRepo(tx)
		row, err := txRepo.insertMessage(ctx, chatMessageRow{
			ID: id.New(), ConversationID: convID, Type: chatTypeSystem,
			Content: text, Meta: "", Duration: 0, CreatedAt: now,
		})
		if err != nil {
			return err
		}
		inserted = row
		if err := txRepo.touchThreads(ctx, convID, memberIDs, conv.Type == chatConvDirect, row.ID, row.CreatedAt, nil); err != nil {
			return err
		}
		return txRepo.updateConversation(ctx, convID, chatConversationPatch{Now: now})
	}); err != nil {
		return err
	}
	s.chatPublishMessageToConversation(ctx, convID, inserted, newChatDisplayCache(s, ctx), conv)
	return nil
}

func (s *serverState) chatRecall(ctx context.Context, userID, convID string, ids []string) (*chatRecallResponse, error) {
	repo := s.chatRepo()
	conv, member, err := s.chatRequireConversationMember(ctx, repo, userID, convID)
	if err != nil {
		return nil, err
	}
	uniqueIDs := chatUniqueStrings(ids)
	rows := make([]chatMessageRow, 0, len(uniqueIDs))
	for _, msgID := range uniqueIDs {
		row, err := repo.findMessage(ctx, msgID)
		if err != nil {
			return nil, err
		}
		if row == nil {
			continue
		}
		if row.ConversationID != convID || chatStringOrEmpty(row.FromID) != userID || row.Type == chatTypeSystem {
			continue
		}
		if member.JoinedRowid > 0 && row.Rowid <= member.JoinedRowid {
			continue
		}
		rows = append(rows, *row)
	}
	if len(rows) == 0 {
		return &chatRecallResponse{Recalled: []string{}, Skipped: len(uniqueIDs), Messages: []chatMessagePublic{}}, nil
	}
	attachments := make([]string, 0)
	for _, row := range rows {
		if row.Type != chatTypeText && row.Type != chatTypeSystem && row.Content != "" {
			attachments = append(attachments, row.Content)
		}
	}
	now := timeutil.NowMs()
	recalledIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		recalledIDs = append(recalledIDs, row.ID)
	}
	memberIDs, err := repo.listActiveMemberIDs(ctx, convID)
	if err != nil {
		return nil, err
	}
	baseCache := newChatDisplayCache(s, ctx)
	sender := baseCache.cachedUser(userID)
	baseName := "某位成员"
	if conv.Type == chatConvGroup {
		nickname := cacheGroupNicknameFallback(baseCache, convID, userID)
		displayName := ""
		username := ""
		if sender != nil {
			displayName = sender.DisplayName
			username = sender.Username
		}
		if name := chatPickDisplayName("", nickname, displayName, username); name != "" {
			baseName = name
		}
	} else if sender != nil {
		baseName = chatFirstNonEmpty(sender.DisplayName, sender.Username, "某位成员")
	}
	notice := baseName + " 撤回了一条消息"

	var updatedRows []chatMessageRow
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txRepo := chatTxRepo(tx)
		for _, row := range rows {
			if _, err := txRepo.recallMessage(ctx, row.ID, notice); err != nil {
				return err
			}
		}
		for _, memberID := range memberIDs {
			if err := txRepo.recomputeThread(ctx, memberID, convID, now); err != nil {
				return err
			}
		}
		originals := make([]chatMessageRow, 0, len(rows))
		for _, row := range rows {
			fresh, err := txRepo.findMessage(ctx, row.ID)
			if err != nil {
				return err
			}
			if fresh != nil {
				originals = append(originals, *fresh)
			}
		}
		replies, err := txRepo.findRepliesTo(ctx, recalledIDs)
		if err != nil {
			return err
		}
		index := make(map[string]int, len(originals)+len(replies))
		merged := make([]chatMessageRow, 0, len(originals)+len(replies))
		for _, row := range originals {
			index[row.ID] = len(merged)
			merged = append(merged, row)
		}
		for _, row := range replies {
			if pos, ok := index[row.ID]; ok {
				merged[pos] = row
			} else {
				index[row.ID] = len(merged)
				merged = append(merged, row)
			}
		}
		updatedRows = merged
		return nil
	}); err != nil {
		return nil, err
	}

	cache := newChatDisplayCache(s, ctx)
	ptrRows := make([]*chatMessageRow, 0, len(updatedRows))
	for i := range updatedRows {
		ptrRows = append(ptrRows, &updatedRows[i])
	}
	cache.preloadReplyTargets(ptrRows)
	if wm, err := s.chatWatermarkFor(ctx, userID, convID); err == nil {
		cache.watermarks[userID+":"+convID] = wm
		cache.watermarkLoaded[userID+":"+convID] = true
	}
	for _, memberID := range memberIDs {
		messages := make([]map[string]any, 0, len(updatedRows))
		for i := range updatedRows {
			messages = append(messages, chatMessagePublicToMap(s.chatToPublicMessage(&updatedRows[i], memberID, cache, conv)))
		}
		var unread int64
		if thread, err := repo.findThread(ctx, memberID, convID); err == nil && thread != nil {
			unread = thread.Unread
		}
		s.pushToUser(memberID, "chat", map[string]any{
			"kind": "messages-recalled", "conversationId": convID,
			"ids": recalledIDs, "messages": messages, "unread": unread,
		})
	}
	if err := s.chatDropUnusedAttachments(ctx, attachments); err != nil {
		s.logger.Warn("清理聊天附件引用失败")
	}
	messages := make([]chatMessagePublic, 0, len(updatedRows))
	for i := range updatedRows {
		messages = append(messages, *s.chatToPublicMessage(&updatedRows[i], userID, cache, conv))
	}
	return &chatRecallResponse{
		Recalled: recalledIDs, Skipped: len(uniqueIDs) - len(rows), Messages: messages,
	}, nil
}

func cacheGroupNicknameFallback(cache *chatDisplayCache, convID, userID string) string {
	return cache.cachedGroupNickname(convID, userID)
}

func (s *serverState) chatIsSelfConversation(ctx context.Context, repo *chatRepo, conv *chatConversationRow, userID string) (bool, error) {
	if conv == nil || conv.Type != chatConvDirect {
		return false, nil
	}
	peerID, err := s.chatDirectPeerID(ctx, repo, conv.ID, userID)
	if err != nil {
		return false, err
	}
	return peerID == userID, nil
}

/* chatDeleteMessages 仅用于文件传输助手：绕过撤回提示，直接从库里删除消息。 */
func (s *serverState) chatDeleteMessages(ctx context.Context, userID, convID string, ids []string) (*chatDeleteResponse, error) {
	repo := s.chatRepo()
	conv, member, err := s.chatRequireConversationMember(ctx, repo, userID, convID)
	if err != nil {
		return nil, err
	}
	self, err := s.chatIsSelfConversation(ctx, repo, conv, userID)
	if err != nil {
		return nil, err
	}
	if !self {
		return nil, apperr.BadRequest("仅文件传输助手支持删除消息")
	}
	uniqueIDs := chatUniqueStrings(ids)
	rows := make([]chatMessageRow, 0, len(uniqueIDs))
	for _, msgID := range uniqueIDs {
		row, err := repo.findMessage(ctx, msgID)
		if err != nil {
			return nil, err
		}
		if row == nil {
			continue
		}
		if row.ConversationID != convID || row.Type == chatTypeSystem || chatStringOrEmpty(row.FromID) != userID {
			continue
		}
		if member.JoinedRowid > 0 && row.Rowid <= member.JoinedRowid {
			continue
		}
		rows = append(rows, *row)
	}
	if len(rows) == 0 {
		conversation, err := s.chatConversation(ctx, userID, convID)
		if err != nil {
			return nil, err
		}
		return &chatDeleteResponse{
			Deleted: []string{}, Skipped: len(uniqueIDs),
			Messages: []chatMessagePublic{}, Conversation: conversation,
		}, nil
	}
	deletedIDs := make([]string, 0, len(rows))
	attachments := make([]string, 0)
	for _, row := range rows {
		deletedIDs = append(deletedIDs, row.ID)
		if row.Type != chatTypeText && row.Type != chatTypeSystem && row.Content != "" {
			attachments = append(attachments, row.Content)
		}
	}
	replies, err := repo.findRepliesTo(ctx, deletedIDs)
	if err != nil {
		return nil, err
	}
	replyIDs := make([]string, 0, len(replies))
	for _, row := range replies {
		replyIDs = append(replyIDs, row.ID)
	}
	now := timeutil.NowMs()
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txRepo := chatTxRepo(tx)
		if _, err := txRepo.deleteMessagesByIDs(ctx, deletedIDs); err != nil {
			return err
		}
		return txRepo.recomputeThread(ctx, userID, convID, now)
	}); err != nil {
		return nil, err
	}
	updatedReplies := make([]chatMessageRow, 0, len(replyIDs))
	if len(replyIDs) > 0 {
		replyRows, err := repo.findMessagesByIDs(ctx, replyIDs)
		if err != nil {
			return nil, err
		}
		updatedReplies = append(updatedReplies, replyRows...)
	}
	cache := newChatDisplayCache(s, ctx)
	ptrRows := make([]*chatMessageRow, 0, len(updatedReplies))
	for i := range updatedReplies {
		ptrRows = append(ptrRows, &updatedReplies[i])
	}
	cache.preloadReplyTargets(ptrRows)
	replyMessages := make([]chatMessagePublic, 0, len(updatedReplies))
	for i := range updatedReplies {
		replyMessages = append(replyMessages, *s.chatToPublicMessage(&updatedReplies[i], userID, cache, conv))
	}
	conversation, err := s.chatConversation(ctx, userID, convID)
	if err != nil {
		return nil, err
	}
	s.pushToUser(userID, "chat", map[string]any{
		"kind": "messages-deleted", "conversationId": convID,
		"ids": deletedIDs, "messages": replyMessages, "conversation": conversation,
	})
	if err := s.chatDropUnusedAttachments(ctx, attachments); err != nil && s.logger != nil {
		s.logger.Warn("清理聊天附件引用失败")
	}
	return &chatDeleteResponse{
		Deleted: deletedIDs, Skipped: len(uniqueIDs) - len(rows),
		Messages: replyMessages, Conversation: conversation,
	}, nil
}

func (s *serverState) chatClear(ctx context.Context, userID, convID string) (*chatClearResponse, error) {
	repo := s.chatRepo()
	conv, _, err := s.chatRequireConversationMember(ctx, repo, userID, convID)
	if err != nil {
		return nil, err
	}
	self, err := s.chatIsSelfConversation(ctx, repo, conv, userID)
	if err != nil {
		return nil, err
	}
	if self {
		return s.chatClearSelf(ctx, userID, convID)
	}
	latest, err := repo.latestVisibleMessage(ctx, userID, convID)
	if err != nil {
		return nil, err
	}
	now := timeutil.NowMs()
	clearedAt := now
	clearedID := ""
	if latest != nil {
		clearedAt = latest.CreatedAt
		clearedID = latest.ID
	}
	preview := "聊天记录已清空"
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txRepo := chatTxRepo(tx)
		var peerID *string
		if conv.Type == chatConvDirect {
			peer, err := s.chatDirectPeerID(ctx, txRepo, convID, userID)
			if err != nil {
				return err
			}
			peerID = &peer
		}
		if err := txRepo.ensureThread(ctx, userID, convID, peerID, now); err != nil {
			return err
		}
		return txRepo.clearThread(ctx, userID, convID, clearedAt, clearedID, preview, now)
	}); err != nil {
		return nil, err
	}
	s.pushToUser(userID, "chat", map[string]any{
		"kind": "conversation-cleared", "conversationId": convID,
		"clearedAt": clearedAt, "clearedId": clearedID,
	})
	go func() {
		if _, _, _, err := s.chatSweepClearedMessages(context.Background(), convID); err != nil && s.logger != nil {
			s.logger.Warn("回收已清空聊天消息失败")
		}
	}()
	return &chatClearResponse{Cleared: true, ClearedAt: clearedAt, ClearedID: clearedID}, nil
}

/* chatClearSelf 文件传输助手只有一个成员，清空直接删除全部消息行并回收附件引用。 */
func (s *serverState) chatClearSelf(ctx context.Context, userID, convID string) (*chatClearResponse, error) {
	preview := "聊天记录已清空"
	var clearedAt int64
	attachments := make([]string, 0)
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txRepo := chatTxRepo(tx)
		keys, err := txRepo.fileContentsInConversation(ctx, convID)
		if err != nil {
			return err
		}
		if _, err := txRepo.deleteMessagesByConversation(ctx, convID); err != nil {
			return err
		}
		clearedAt = timeutil.NowMs()
		peer := userID
		if err := txRepo.ensureThread(ctx, userID, convID, &peer, clearedAt); err != nil {
			return err
		}
		if err := txRepo.clearThread(ctx, userID, convID, clearedAt, "", preview, clearedAt); err != nil {
			return err
		}
		attachments = keys
		return nil
	}); err != nil {
		return nil, err
	}
	s.pushToUser(userID, "chat", map[string]any{
		"kind": "conversation-cleared", "conversationId": convID,
		"clearedAt": clearedAt, "clearedId": "",
	})
	if len(attachments) > 0 {
		if err := s.chatDropUnusedAttachments(ctx, attachments); err != nil && s.logger != nil {
			s.logger.Warn("清理聊天附件引用失败")
		}
	}
	return &chatClearResponse{Cleared: true, ClearedAt: clearedAt, ClearedID: ""}, nil
}

func (s *serverState) chatForward(ctx context.Context, userID, convID string, ids []string, toConvID string) (*chatForwardResponse, error) {
	repo := s.chatRepo()
	_, member, err := s.chatRequireConversationMember(ctx, repo, userID, convID)
	if err != nil {
		return nil, err
	}
	target, _, err := s.chatRequireConversationMember(ctx, repo, userID, toConvID)
	if err != nil {
		return nil, err
	}
	if err := s.chatAssertCanChatDirect(ctx, repo, target, userID); err != nil {
		return nil, err
	}
	watermark, err := s.chatWatermarkFor(ctx, userID, convID)
	if err != nil {
		return nil, err
	}
	sourceRows := make([]chatMessageRow, 0)
	for _, msgID := range chatUniqueStrings(ids) {
		row, err := repo.findMessage(ctx, msgID)
		if err != nil {
			return nil, err
		}
		if row == nil || row.ConversationID != convID {
			continue
		}
		if !chatMessageVisibleToMember(row, watermark, member.JoinedRowid) || row.Type == chatTypeSystem {
			continue
		}
		sourceRows = append(sourceRows, *row)
	}
	sort.SliceStable(sourceRows, func(i, j int) bool {
		if sourceRows[i].CreatedAt == sourceRows[j].CreatedAt {
			return sourceRows[i].ID < sourceRows[j].ID
		}
		return sourceRows[i].CreatedAt < sourceRows[j].CreatedAt
	})
	if len(sourceRows) == 0 {
		return nil, apperr.BadRequest("没有可转发的消息")
	}
	now := timeutil.NowMs()
	memberIDs, err := repo.listActiveMemberIDs(ctx, toConvID)
	if err != nil {
		return nil, err
	}
	var fromID sql.NullString
	fromID = sql.NullString{String: userID, Valid: true}
	created := make([]chatMessageRow, 0, len(sourceRows))
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txRepo := chatTxRepo(tx)
		for _, src := range sourceRows {
			row, err := txRepo.insertMessage(ctx, chatMessageRow{
				ID: id.New(), ConversationID: toConvID, FromID: fromID,
				Type: src.Type, Content: src.Content, Meta: src.Meta,
				Duration: src.Duration, CreatedAt: now,
			})
			if err != nil {
				return err
			}
			created = append(created, *row)
		}
		if len(created) > 0 {
			last := created[len(created)-1]
			if err := txRepo.touchThreads(ctx, toConvID, memberIDs, target.Type == chatConvDirect, last.ID, last.CreatedAt, &userID); err != nil {
				return err
			}
			if err := txRepo.updateConversation(ctx, toConvID, chatConversationPatch{Now: now}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	cache := newChatDisplayCache(s, ctx)
	sender, err := repo.findUserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if sender != nil {
		first := sourceRows[0]
		body := chatNotificationPreview(first.Type, first.Content, first.Meta)
		if len(sourceRows) > 1 {
			body = fmt.Sprintf("[转发] %d 条消息", len(sourceRows))
		}
		s.chatNotifyMessage(ctx, target, sender, body, nil, "message", cache)
	}
	for i := range created {
		s.chatPublishMessageToConversation(ctx, toConvID, &created[i], cache, target)
	}
	messages := make([]chatMessagePublic, 0, len(created))
	for i := range created {
		messages = append(messages, *s.chatToPublicMessage(&created[i], userID, cache, target))
	}
	return &chatForwardResponse{Forwarded: len(created), Messages: messages}, nil
}

func (s *serverState) chatMarkRead(ctx context.Context, userID, convID string) (int64, error) {
	repo := s.chatRepo()
	conv, _, err := s.chatRequireConversationMember(ctx, repo, userID, convID)
	if err != nil {
		return 0, err
	}
	now := timeutil.NowMs()
	thread, err := repo.findThread(ctx, userID, convID)
	if err != nil {
		return 0, err
	}
	var previous int64
	if thread != nil {
		previous = thread.Unread
	}
	var peerID *string
	if conv.Type == chatConvDirect {
		peer, err := s.chatDirectPeerID(ctx, repo, convID, userID)
		if err != nil {
			return 0, err
		}
		peerID = &peer
	}
	if err := repo.ensureThread(ctx, userID, convID, peerID, now); err != nil {
		return 0, err
	}
	if err := repo.markThreadRead(ctx, userID, convID, now); err != nil {
		return 0, err
	}
	s.pushToUser(userID, "chat", map[string]any{"kind": "conversation-read", "conversationId": convID})
	return previous, nil
}

func (s *serverState) chatMarkReadMany(ctx context.Context, userID string, convIDs []string) (map[string]any, error) {
	ids := chatUniqueStrings(convIDs)
	if len(ids) == 0 {
		return map[string]any{"read": int64(0), "conversations": 0}, nil
	}
	now := timeutil.NowMs()
	var read int64
	count := 0
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txRepo := chatTxRepo(tx)
		for _, convID := range ids {
			conv, err := txRepo.findConversation(ctx, convID)
			if err != nil {
				return err
			}
			if conv == nil {
				continue
			}
			member, err := txRepo.findActiveMember(ctx, convID, userID)
			if err != nil {
				return err
			}
			if member == nil {
				continue
			}
			thread, err := txRepo.findThread(ctx, userID, convID)
			if err != nil {
				return err
			}
			if thread != nil {
				read += thread.Unread
			}
			var peerID *string
			if conv.Type == chatConvDirect {
				peer, err := s.chatDirectPeerID(ctx, txRepo, convID, userID)
				if err != nil {
					return err
				}
				peerID = &peer
			}
			if err := txRepo.ensureThread(ctx, userID, convID, peerID, now); err != nil {
				return err
			}
			if err := txRepo.markThreadRead(ctx, userID, convID, now); err != nil {
				return err
			}
			count++
		}
		return nil
	}); err != nil {
		return nil, err
	}
	s.pushToUser(userID, "chat", map[string]any{"kind": "conversation-read", "conversationIds": ids})
	return map[string]any{"read": read, "conversations": count}, nil
}

func (s *serverState) chatSetPinned(ctx context.Context, userID, convID string, pinned bool) (map[string]any, error) {
	repo := s.chatRepo()
	conv, _, err := s.chatRequireConversationMember(ctx, repo, userID, convID)
	if err != nil {
		return nil, err
	}
	var peerID *string
	if conv.Type == chatConvDirect {
		peer, err := s.chatDirectPeerID(ctx, repo, convID, userID)
		if err != nil {
			return nil, err
		}
		if peer == userID {
			return nil, apperr.BadRequest("文件传输助手不支持置顶")
		}
		peerID = &peer
	}
	now := timeutil.NowMs()
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txRepo := chatTxRepo(tx)
		if err := txRepo.ensureThread(ctx, userID, convID, peerID, now); err != nil {
			return err
		}
		var pinnedAt *int64
		if pinned {
			pinnedAt = &now
		}
		_, err := txRepo.setThreadPinned(ctx, userID, convID, pinnedAt)
		return err
	}); err != nil {
		return nil, err
	}
	s.pushToUser(userID, "chat", map[string]any{
		"kind": "conversation-pinned", "conversationId": convID,
		"conversationIds": []string{convID}, "pinned": pinned,
	})
	return map[string]any{"conversationId": convID, "pinned": pinned}, nil
}

func (s *serverState) chatSetPinnedMany(ctx context.Context, userID string, convIDs []string, pinned bool) (map[string]any, error) {
	ids := chatUniqueStrings(convIDs)
	now := timeutil.NowMs()
	updated := make([]string, 0)
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txRepo := chatTxRepo(tx)
		for _, convID := range ids {
			conv, err := txRepo.findConversation(ctx, convID)
			if err != nil {
				return err
			}
			if conv == nil {
				continue
			}
			member, err := txRepo.findActiveMember(ctx, convID, userID)
			if err != nil {
				return err
			}
			if member == nil {
				continue
			}
			var peerID *string
			if conv.Type == chatConvDirect {
				peer, err := s.chatDirectPeerID(ctx, txRepo, convID, userID)
				if err != nil {
					return err
				}
				if peer == userID {
					continue
				}
				peerID = &peer
			}
			if err := txRepo.ensureThread(ctx, userID, convID, peerID, now); err != nil {
				return err
			}
			var pinnedAt *int64
			if pinned {
				pinnedAt = &now
			}
			changes, err := txRepo.setThreadPinned(ctx, userID, convID, pinnedAt)
			if err != nil {
				return err
			}
			if changes > 0 {
				updated = append(updated, convID)
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if len(updated) > 0 {
		s.pushToUser(userID, "chat", map[string]any{
			"kind": "conversation-pinned", "conversationIds": updated, "pinned": pinned,
		})
	}
	return map[string]any{"updated": len(updated), "pinned": pinned}, nil
}

func (s *serverState) chatSetMutedMany(ctx context.Context, userID string, convIDs []string, muted bool) (map[string]any, error) {
	ids := chatUniqueStrings(convIDs)
	friendIDs := make([]string, 0)
	groupIDs := make([]string, 0)
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txRepo := chatTxRepo(tx)
		for _, convID := range ids {
			conv, err := txRepo.findConversation(ctx, convID)
			if err != nil {
				return err
			}
			if conv == nil {
				continue
			}
			member, err := txRepo.findActiveMember(ctx, convID, userID)
			if err != nil {
				return err
			}
			if member == nil {
				continue
			}
			if conv.Type == chatConvGroup {
				if err := txRepo.setMemberMuted(ctx, convID, userID, muted); err != nil {
					return err
				}
				groupIDs = append(groupIDs, convID)
				continue
			}
			peerID, err := s.chatDirectPeerID(ctx, txRepo, convID, userID)
			if err != nil {
				return err
			}
			if peerID == "" || peerID == userID {
				continue
			}
			friend, err := txRepo.isFriend(ctx, userID, peerID)
			if err != nil {
				return err
			}
			if !friend {
				continue
			}
			if err := txRepo.setMuted(ctx, userID, peerID, muted); err != nil {
				return err
			}
			friendIDs = append(friendIDs, peerID)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if len(friendIDs) > 0 {
		s.pushToUser(userID, "chat", map[string]any{"kind": "friend-muted", "friendIds": friendIDs, "muted": muted})
	}
	for _, convID := range groupIDs {
		s.pushToUser(userID, "chat", map[string]any{"kind": "group-muted", "conversationId": convID, "muted": muted})
	}
	return map[string]any{"updated": len(friendIDs) + len(groupIDs), "muted": muted}, nil
}

func (s *serverState) chatMarkAllRead(ctx context.Context, userID string) (int64, error) {
	repo := s.chatRepo()
	read, err := repo.totalUnread(ctx, userID)
	if err != nil {
		return 0, err
	}
	now := timeutil.NowMs()
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		_, err := chatTxRepo(tx).markAllThreadsRead(ctx, userID, now)
		return err
	}); err != nil {
		return 0, err
	}
	s.pushToUser(userID, "chat", map[string]any{"kind": "all-read"})
	return read, nil
}

func (s *serverState) chatGetDraft(ctx context.Context, userID, convID string) (*chatDraftResponse, error) {
	repo := s.chatRepo()
	if _, _, err := s.chatRequireConversationMember(ctx, repo, userID, convID); err != nil {
		return nil, err
	}
	draft, err := repo.getDraft(ctx, userID, convID)
	if err != nil {
		return nil, err
	}
	if draft == nil {
		return &chatDraftResponse{Content: "", UpdatedAt: nil}, nil
	}
	updated := draft.UpdatedAt
	return &chatDraftResponse{Content: draft.Content, UpdatedAt: &updated}, nil
}

func (s *serverState) chatSaveDraft(ctx context.Context, userID, convID, content string) (*chatDraftResponse, error) {
	repo := s.chatRepo()
	if _, _, err := s.chatRequireConversationMember(ctx, repo, userID, convID); err != nil {
		return nil, err
	}
	value := truncateString(content, 4000)
	if noteTrimSpace(value) == "" {
		if err := repo.deleteDraft(ctx, userID, convID); err != nil {
			return nil, err
		}
		return &chatDraftResponse{Content: "", UpdatedAt: nil}, nil
	}
	now := timeutil.NowMs()
	if err := repo.saveDraft(ctx, userID, convID, value, now); err != nil {
		return nil, err
	}
	return &chatDraftResponse{Content: value, UpdatedAt: &now}, nil
}

func (s *serverState) chatNudge(ctx context.Context, userID, convID string) (*chatNudgeResponse, error) {
	repo := s.chatRepo()
	conv, _, err := s.chatRequireConversationMember(ctx, repo, userID, convID)
	if err != nil {
		return nil, err
	}
	if conv.Type != chatConvDirect {
		return nil, apperr.BadRequest("群聊不支持抖一抖")
	}
	peerID, err := s.chatDirectPeerID(ctx, repo, convID, userID)
	if err != nil {
		return nil, err
	}
	if peerID == userID {
		return nil, apperr.BadRequest("不能抖自己")
	}
	if err := s.chatAssertCanChatDirect(ctx, repo, conv, userID); err != nil {
		return nil, err
	}
	peer, err := repo.findUserByID(ctx, peerID)
	if err != nil {
		return nil, err
	}
	if peer == nil || peer.Status != "active" {
		return nil, apperr.NotFound("联系人不存在")
	}
	if peer.Stealth == 1 || !s.isUserOnline(peerID) {
		return &chatNudgeResponse{Online: false}, nil
	}
	cooldownMs := int64(s.chatSettings().NudgeCooldownSeconds) * 1000
	slot := takeChatNudgeSlotWithCooldown(userID, peerID, timeutil.NowMs(), cooldownMs)
	if !slot.Allowed {
		retry := slot.RetryAfterMs
		return &chatNudgeResponse{Online: true, Limited: true, RetryAfterMs: &retry}, nil
	}
	muted, err := repo.isMuted(ctx, peerID, userID)
	if err != nil {
		return nil, err
	}
	message, err := s.chatSend(ctx, userID, chatSendInput{
		ConversationID: convID, Type: chatTypeText, Text: "抖一抖", HasText: true,
	})
	if err != nil {
		return nil, err
	}
	if !muted {
		s.pushToUser(peerID, "chat", map[string]any{"kind": "nudge", "conversationId": convID, "peerId": userID})
	}
	return &chatNudgeResponse{Online: true, Message: message}, nil
}

func (s *serverState) chatReplayUploadResult(ctx context.Context, userID, uploadID string) any {
	if !id.IsUlid(uploadID) || s.db == nil {
		return nil
	}
	repo := s.chatRepo()
	row, err := repo.findMessage(ctx, uploadID)
	if err != nil || row == nil {
		return nil
	}
	if row.Type == chatTypeText || row.Type == chatTypeSystem {
		return nil
	}
	if chatStringOrEmpty(row.FromID) != userID {
		return nil
	}
	member, err := repo.findActiveMember(ctx, row.ConversationID, userID)
	if err != nil || member == nil {
		return nil
	}
	if member.JoinedRowid > 0 && row.Rowid <= member.JoinedRowid {
		return nil
	}
	conv, err := repo.findConversation(ctx, row.ConversationID)
	if err != nil {
		return nil
	}
	message := s.chatToPublicMessage(row, userID, newChatDisplayCache(s, ctx), conv)
	blob, _ := repo.findBlob(ctx, row.Content)
	size := int64(0)
	mimeValue := ""
	if blob != nil {
		size = blob.Size
		mimeValue = blob.Mime
	}
	return map[string]any{
		"key": row.Content, "url": message.FileURL, "name": message.Name,
		"size": size, "mime": mimeValue, "type": message.Type, "message": chatMessagePublicToMap(message),
	}
}

/* ----------------------------- attachment GC ----------------------------- */

func (s *serverState) chatDropUnusedAttachments(ctx context.Context, keys []string) error {
	if s == nil || s.db == nil {
		return nil
	}
	repo := s.chatRepo()
	seen := make(map[string]bool)
	for _, key := range keys {
		if seen[key] || !library.IsBlobHash(key) {
			continue
		}
		seen[key] = true
		contentCount, err := repo.countByContent(ctx, key)
		if err != nil {
			return err
		}
		if contentCount > 0 {
			continue
		}
		avatarCount, err := repo.countByAvatar(ctx, key)
		if err != nil {
			return err
		}
		if avatarCount > 0 {
			continue
		}
		if err := repo.deleteChatRefsByBlob(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

const chatSweepBatchSize = 500

func (s *serverState) chatSweepClearedMessages(ctx context.Context, convID string) (int, int, int, error) {
	if s == nil || s.db == nil {
		return 0, 0, 0, nil
	}
	repo := s.chatRepo()
	var conversationIDs []string
	var err error
	if convID != "" {
		conversationIDs = []string{convID}
	} else {
		conversationIDs, err = repo.listConversationIDsWithMessages(ctx)
		if err != nil {
			return 0, 0, 0, err
		}
	}
	attachments := make(map[string]bool)
	removedMessages := 0
	touched := 0
	for _, conversationID := range conversationIDs {
		removedHere := false
		for {
			var batch []chatMessageRow
			if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
				txRepo := chatTxRepo(tx)
				rows, err := txRepo.listFullyClearedMessages(ctx, conversationID, chatSweepBatchSize)
				if err != nil {
					return err
				}
				if len(rows) == 0 {
					return nil
				}
				ids := make([]string, 0, len(rows))
				for _, row := range rows {
					ids = append(ids, row.ID)
				}
				if _, err := txRepo.deleteMessagesByIDs(ctx, ids); err != nil {
					return err
				}
				batch = rows
				return nil
			}); err != nil {
				return removedMessages, touched, len(attachments), err
			}
			if len(batch) == 0 {
				break
			}
			removedHere = true
			removedMessages += len(batch)
			for _, row := range batch {
				if row.Type != chatTypeText && row.Type != chatTypeSystem && row.Content != "" {
					attachments[row.Content] = true
				}
			}
			if len(batch) < chatSweepBatchSize {
				break
			}
		}
		if removedHere {
			touched++
		}
	}
	if len(attachments) > 0 {
		keys := make([]string, 0, len(attachments))
		for key := range attachments {
			keys = append(keys, key)
		}
		if err := s.chatDropUnusedAttachments(ctx, keys); err != nil {
			return removedMessages, touched, len(attachments), err
		}
	}
	return removedMessages, touched, len(attachments), nil
}

func (s *serverState) cleanupClearedChatMessages(ctx context.Context) (int, error) {
	removed, _, _, err := s.chatSweepClearedMessages(ctx, "")
	return removed, err
}

func (s *serverState) cleanupExpiredFriendRequests(ctx context.Context) (int, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	now := timeutil.NowMs()
	chatCfg := s.chatSettings()
	pendingCutoff := now - int64(chatCfg.FriendRequestTtlDays)*msPerDay
	finishedCutoff := now - int64(chatCfg.FriendRequestRetentionDays)*msPerDay
	var total int64
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txRepo := chatTxRepo(tx)
		expired, err := txRepo.expirePendingBefore(ctx, pendingCutoff, now)
		if err != nil {
			return err
		}
		removed, err := txRepo.deleteFinishedBefore(ctx, finishedCutoff)
		if err != nil {
			return err
		}
		total = expired + removed
		return nil
	}); err != nil {
		return 0, err
	}
	return int(total), nil
}
