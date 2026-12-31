package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"os"
	"strings"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/utils/cursor"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/imageutil"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

type chatGroupCreateInput struct {
	Name      string
	MemberIDs []string
	Avatar    string
}

type chatGroupUpdateInput struct {
	Name         *string
	Announcement *string
	Avatar       *string
}

var chatSafeAvatarMime = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true,
	"image/webp": true, "image/avif": true, "image/bmp": true,
}

func (s *serverState) chatGroupMaxMembers() int {
	value := s.config.Get().Limits.Chat.GroupMembers
	if value <= 0 {
		return 200
	}
	return value
}

func (s *serverState) chatGroupMaxOwnedGroups() int {
	return s.config.Get().Limits.Chat.Groups
}

func chatGroupValidName(value string) (string, error) {
	name := noteTrimSpace(value)
	if name == "" {
		return "", apperr.BadRequest("群名称不能为空")
	}
	if jsLength(name) > 30 {
		return "", apperr.BadRequest("群名称不能超过 30 个字符")
	}
	return name, nil
}

func chatGroupValidAnnouncement(value string) (string, error) {
	text := noteTrimSpace(value)
	if jsLength(text) > 500 {
		return "", apperr.BadRequest("群公告不能超过 500 个字符")
	}
	return text, nil
}

func (s *serverState) chatGroupValidAvatar(ctx context.Context, userID, value, currentAvatar string) (string, error) {
	key := noteTrimSpace(value)
	if key == "" {
		return "", nil
	}
	if !chatBlobHashPattern(key) {
		return "", apperr.BadRequest("群头像无效")
	}
	repo := s.chatRepo()
	blob, err := repo.findBlob(ctx, key)
	if err != nil {
		return "", err
	}
	if blob == nil {
		return "", apperr.BadRequest("群头像不存在")
	}
	if key != currentAvatar {
		refUser, refHash, ok, err := repo.findChatRef(ctx, chatUploadOwnerID(userID, key))
		if err != nil {
			return "", err
		}
		if !ok || refUser != userID || refHash != key {
			return "", apperr.BadRequest("群头像无效")
		}
	}
	f, err := os.Open(s.paths.BlobPath(key))
	if err != nil {
		return "", apperr.BadRequest("群头像不存在")
	}
	defer f.Close()
	buf := make([]byte, 4096)
	n, readErr := f.Read(buf)
	if readErr != nil && n == 0 {
		return "", apperr.BadRequest("群头像不存在")
	}
	sniffed := imageutil.Sniff(buf[:n])
	if sniffed == nil || !chatSafeAvatarMime[sniffed.Mime] {
		return "", apperr.BadRequest("群头像只支持常见图片格式")
	}
	return key, nil
}

func chatBlobHashPattern(value string) bool {
	if len(value) != 64 {
		return false
	}
	for i := 0; i < len(value); i++ {
		ch := value[i]
		if (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') {
			continue
		}
		return false
	}
	return true
}

func (s *serverState) chatGroupRequire(ctx context.Context, repo *chatRepo, userID, convID string) (*chatConversationRow, *chatMemberRow, error) {
	conv, member, err := s.chatRequireConversationMember(ctx, repo, userID, convID)
	if err != nil {
		return nil, nil, err
	}
	if conv.Type != chatConvGroup {
		return nil, nil, apperr.NotFound("群聊不存在")
	}
	return conv, member, nil
}

func (s *serverState) chatGroupMemberName(ctx context.Context, repo *chatRepo, convID, userID string) string {
	nickname, _ := repo.findMemberNickname(ctx, convID, userID)
	if nickname != "" {
		return nickname
	}
	user, _ := repo.findUserByID(ctx, userID)
	if user != nil {
		if user.DisplayName != "" {
			return user.DisplayName
		}
		return user.Username
	}
	return "某位成员"
}

func (s *serverState) chatGroupMemberPublic(ctx context.Context, row *chatMemberUserRow, viewerID string, friendships map[string]chatFriendLink) chatGroupMemberPublic {
	relation, hasRelation := friendships[row.UserID]
	remark := ""
	if row.UserID != viewerID && hasRelation {
		remark = relation.Remark
	}
	displayName := chatPickDisplayName(remark, row.Nickname, row.DisplayName, row.Username)
	if displayName == "" {
		displayName = row.Username
	}
	online := (row.UserID == viewerID || hasRelation) && s.isUserOnline(row.UserID) && row.Stealth != 1
	return chatGroupMemberPublic{
		UserID: row.UserID, Username: row.Username, DisplayName: displayName,
		Nickname: row.Nickname,
		Avatar:   chatAvatarURL(row.UserID, row.Avatar, row.UserUpdatedAt),
		Online:   online, Role: row.Role, JoinedAt: row.JoinedAt,
	}
}

func (s *serverState) chatGroupDetail(ctx context.Context, userID, convID string) (*chatGroupDetailResponse, error) {
	repo := s.chatRepo()
	if _, _, err := s.chatGroupRequire(ctx, repo, userID, convID); err != nil {
		return nil, err
	}
	convPublic, err := s.chatConversation(ctx, userID, convID)
	if err != nil {
		return nil, err
	}
	friendships, err := repo.listFriendships(ctx, userID)
	if err != nil {
		return nil, err
	}
	rows, err := repo.listMembers(ctx, convID)
	if err != nil {
		return nil, err
	}
	members := make([]chatGroupMemberPublic, 0, len(rows))
	for i := range rows {
		members = append(members, s.chatGroupMemberPublic(ctx, &rows[i], userID, friendships))
	}
	return &chatGroupDetailResponse{
		Conversation: convPublic, Members: members, MaxMembers: s.chatGroupMaxMembers(),
	}, nil
}

func (s *serverState) chatGroupMembers(ctx context.Context, userID, convID, keyword string) (*chatGroupMembersResponse, error) {
	repo := s.chatRepo()
	if _, _, err := s.chatGroupRequire(ctx, repo, userID, convID); err != nil {
		return nil, err
	}
	friendships, err := repo.listFriendships(ctx, userID)
	if err != nil {
		return nil, err
	}
	rows, err := repo.listMembers(ctx, convID)
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(noteTrimSpace(keyword))
	members := make([]chatGroupMemberPublic, 0, len(rows))
	for i := range rows {
		member := s.chatGroupMemberPublic(ctx, &rows[i], userID, friendships)
		if q != "" {
			if !strings.Contains(strings.ToLower(member.Username), q) &&
				!strings.Contains(strings.ToLower(member.DisplayName), q) &&
				!strings.Contains(strings.ToLower(member.Nickname), q) {
				continue
			}
		}
		members = append(members, member)
	}
	return &chatGroupMembersResponse{Members: members, MaxMembers: s.chatGroupMaxMembers()}, nil
}

func (s *serverState) chatGroupCreate(ctx context.Context, userID string, input chatGroupCreateInput) (*chatConversationPublic, error) {
	repo := s.chatRepo()
	name, err := chatGroupValidName(input.Name)
	if err != nil {
		return nil, err
	}
	avatar, err := s.chatGroupValidAvatar(ctx, userID, input.Avatar, "")
	if err != nil {
		return nil, err
	}
	creator, err := s.chatRequireActiveUser(ctx, repo, userID, "用户不存在")
	if err != nil {
		return nil, err
	}
	_ = creator
	limit := s.chatGroupMaxOwnedGroups()
	if limit > 0 {
		owned, err := repo.countOwnedGroups(ctx, userID)
		if err != nil {
			return nil, err
		}
		if owned >= int64(limit) {
			return nil, apperr.BadRequest(fmt.Sprintf("建群数量已达上限（%d）", limit))
		}
	}
	memberIDs := make([]string, 0, len(input.MemberIDs))
	seen := make(map[string]bool)
	for _, memberID := range input.MemberIDs {
		if memberID == "" || memberID == userID || seen[memberID] {
			continue
		}
		seen[memberID] = true
		memberIDs = append(memberIDs, memberID)
	}
	memberLimit := s.chatGroupMaxMembers()
	if len(memberIDs)+1 > memberLimit {
		return nil, apperr.BadRequest(fmt.Sprintf("群成员不能超过 %d 人", memberLimit))
	}
	for _, memberID := range memberIDs {
		user, err := repo.findUserByID(ctx, memberID)
		if err != nil {
			return nil, err
		}
		if user == nil || user.Status != "active" {
			return nil, apperr.BadRequest("部分成员不存在或已被禁用")
		}
		friend, err := repo.isFriend(ctx, userID, memberID)
		if err != nil {
			return nil, err
		}
		if !friend {
			return nil, apperr.BadRequest("只能邀请好友加入群聊")
		}
	}
	now := timeutil.NowMs()
	conv := &chatConversationRow{
		ID: id.New(), Type: chatConvGroup, Name: name, Avatar: avatar,
		Announcement: "", OwnerID: sql.NullString{String: userID, Valid: true}, DirectKey: "",
		MemberCount: int64(len(memberIDs) + 1), CreatedAt: now, UpdatedAt: now,
	}
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txRepo := chatTxRepo(tx)
		if err := txRepo.insertConversation(ctx, conv); err != nil {
			return err
		}
		if err := txRepo.insertMember(ctx, conv.ID, userID, chatRoleOwner, now); err != nil {
			return err
		}
		if err := txRepo.ensureThread(ctx, userID, conv.ID, nil, now); err != nil {
			return err
		}
		for _, memberID := range memberIDs {
			if err := txRepo.insertMember(ctx, conv.ID, memberID, chatRoleMember, now); err != nil {
				return err
			}
			if err := txRepo.ensureThread(ctx, memberID, conv.ID, nil, now); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	s.chatPublishGroupEvent(ctx, conv.ID, map[string]any{"kind": "group-updated"}, nil)
	return s.chatConversation(ctx, userID, conv.ID)
}

func (s *serverState) chatGroupUpdate(ctx context.Context, userID, convID string, input chatGroupUpdateInput) (*chatConversationPublic, error) {
	repo := s.chatRepo()
	conv, member, err := s.chatGroupRequire(ctx, repo, userID, convID)
	if err != nil {
		return nil, err
	}
	if member.Role != chatRoleOwner {
		return nil, apperr.Forbidden("只有群主可以修改群资料")
	}
	now := timeutil.NowMs()
	patch := chatConversationPatch{Now: now}
	systemText := ""
	removedAvatar := ""
	if input.Name != nil {
		name, err := chatGroupValidName(*input.Name)
		if err != nil {
			return nil, err
		}
		if name != conv.Name {
			patch.Name = &name
			systemText = s.chatGroupMemberName(ctx, repo, convID, userID) + " 将群名修改为「" + name + "」"
		}
	}
	if input.Announcement != nil {
		announcement, err := chatGroupValidAnnouncement(*input.Announcement)
		if err != nil {
			return nil, err
		}
		patch.Announcement = &announcement
	}
	if input.Avatar != nil {
		avatar, err := s.chatGroupValidAvatar(ctx, userID, *input.Avatar, conv.Avatar)
		if err != nil {
			return nil, err
		}
		if avatar != conv.Avatar {
			patch.Avatar = &avatar
			if conv.Avatar != "" {
				removedAvatar = conv.Avatar
			}
		}
	}
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		return chatTxRepo(tx).updateConversation(ctx, convID, patch)
	}); err != nil {
		return nil, err
	}
	if removedAvatar != "" {
		if err := s.chatDropUnusedAttachments(ctx, []string{removedAvatar}); err != nil {
			s.logger.Warn("清理群头像附件引用失败")
		}
	}
	if systemText != "" {
		if err := s.chatPostSystemMessage(ctx, convID, systemText); err != nil {
			return nil, err
		}
	}
	s.chatPublishGroupEvent(ctx, convID, map[string]any{"kind": "group-updated"}, nil)
	return s.chatConversation(ctx, userID, convID)
}

func (s *serverState) chatGroupAddMembers(ctx context.Context, userID, convID string, userIDs []string) (*chatGroupAddMembersResponse, error) {
	repo := s.chatRepo()
	conv, member, err := s.chatGroupRequire(ctx, repo, userID, convID)
	if err != nil {
		return nil, err
	}
	if member.Role != chatRoleOwner {
		return nil, apperr.Forbidden("只有群主可以邀请成员")
	}
	now := timeutil.NowMs()
	uniqueIDs := make([]string, 0, len(userIDs))
	for _, uid := range chatUniqueStrings(userIDs) {
		if uid != "" {
			uniqueIDs = append(uniqueIDs, uid)
		}
	}
	if len(uniqueIDs) == 0 {
		return nil, apperr.BadRequest("请选择要邀请的成员")
	}
	activeIDs, err := repo.listActiveMemberIDs(ctx, convID)
	if err != nil {
		return nil, err
	}
	existing := make(map[string]bool, len(activeIDs))
	for _, uid := range activeIDs {
		existing[uid] = true
	}
	toAdd := make([]string, 0)
	for _, uid := range uniqueIDs {
		if !existing[uid] {
			toAdd = append(toAdd, uid)
		}
	}
	if len(toAdd) == 0 {
		return nil, apperr.BadRequest("这些用户已经在群里了")
	}
	memberLimit := s.chatGroupMaxMembers()
	if len(activeIDs)+len(toAdd) > memberLimit {
		return nil, apperr.BadRequest(fmt.Sprintf("群成员不能超过 %d 人", memberLimit))
	}
	names := make([]string, 0, len(toAdd))
	for _, uid := range toAdd {
		user, err := repo.findUserByID(ctx, uid)
		if err != nil {
			return nil, err
		}
		if user == nil || user.Status != "active" {
			return nil, apperr.BadRequest("部分用户不存在或已被禁用")
		}
		friend, err := repo.isFriend(ctx, userID, uid)
		if err != nil {
			return nil, err
		}
		if !friend {
			return nil, apperr.BadRequest("只能邀请好友加入群聊")
		}
		name := user.DisplayName
		if name == "" {
			name = user.Username
		}
		names = append(names, name)
	}
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txRepo := chatTxRepo(tx)
		for _, uid := range toAdd {
			if err := txRepo.insertMember(ctx, convID, uid, chatRoleMember, now); err != nil {
				return err
			}
			if err := txRepo.ensureThread(ctx, uid, convID, nil, now); err != nil {
				return err
			}
		}
		count, err := txRepo.countActiveMembers(ctx, convID)
		if err != nil {
			return err
		}
		return txRepo.updateConversation(ctx, convID, chatConversationPatch{MemberCount: &count, Now: now})
	}); err != nil {
		return nil, err
	}
	if conv.Name != "" {
		if err := s.chatPostSystemMessage(ctx, convID, strings.Join(names, "、")+" 加入了群聊"); err != nil {
			return nil, err
		}
	}
	s.chatPublishGroupEvent(ctx, convID, map[string]any{
		"kind": "group-members-changed", "added": toAdd, "removed": []string{},
	}, nil)
	conversation, err := s.chatConversation(ctx, userID, convID)
	if err != nil {
		return nil, err
	}
	return &chatGroupAddMembersResponse{Added: len(toAdd), Conversation: conversation}, nil
}

func (s *serverState) chatGroupRemoveMember(ctx context.Context, userID, convID, targetID string) (*chatGroupRemoveMemberResponse, error) {
	repo := s.chatRepo()
	conv, member, err := s.chatGroupRequire(ctx, repo, userID, convID)
	if err != nil {
		return nil, err
	}
	if targetID == userID {
		return nil, apperr.BadRequest("请使用退出群聊")
	}
	if member.Role != chatRoleOwner {
		return nil, apperr.Forbidden("只有群主可以移出成员")
	}
	target, err := repo.findActiveMember(ctx, convID, targetID)
	if err != nil {
		return nil, err
	}
	if target == nil {
		return nil, apperr.NotFound("该成员不在群里")
	}
	if target.Role == chatRoleOwner {
		return nil, apperr.BadRequest("不能移出群主")
	}
	now := timeutil.NowMs()
	targetName := s.chatGroupMemberName(ctx, repo, convID, targetID)
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txRepo := chatTxRepo(tx)
		if err := txRepo.markMemberLeft(ctx, convID, targetID, now); err != nil {
			return err
		}
		if _, err := txRepo.deleteThread(ctx, targetID, convID); err != nil {
			return err
		}
		if err := txRepo.deleteDraft(ctx, targetID, convID); err != nil {
			return err
		}
		count, err := txRepo.countActiveMembers(ctx, convID)
		if err != nil {
			return err
		}
		return txRepo.updateConversation(ctx, convID, chatConversationPatch{MemberCount: &count, Now: now})
	}); err != nil {
		return nil, err
	}
	s.pushToUser(targetID, "chat", map[string]any{"kind": "group-removed", "conversationId": convID})
	if conv.Name != "" {
		if err := s.chatPostSystemMessage(ctx, convID, targetName+" 被移出群聊"); err != nil {
			return nil, err
		}
	}
	s.chatPublishGroupEvent(ctx, convID, map[string]any{
		"kind": "group-members-changed", "added": []string{}, "removed": []string{targetID},
	}, nil)
	conversation, err := s.chatConversation(ctx, userID, convID)
	if err != nil {
		return nil, err
	}
	return &chatGroupRemoveMemberResponse{Removed: true, Conversation: conversation}, nil
}

func (s *serverState) chatGroupLeave(ctx context.Context, userID, convID string) (map[string]any, error) {
	repo := s.chatRepo()
	conv, member, err := s.chatGroupRequire(ctx, repo, userID, convID)
	if err != nil {
		return nil, err
	}
	if member.Role == chatRoleOwner {
		return nil, apperr.BadRequest("群主需要先转让群主或解散群聊")
	}
	now := timeutil.NowMs()
	selfName := s.chatGroupMemberName(ctx, repo, convID, userID)
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txRepo := chatTxRepo(tx)
		if err := txRepo.markMemberLeft(ctx, convID, userID, now); err != nil {
			return err
		}
		if _, err := txRepo.deleteThread(ctx, userID, convID); err != nil {
			return err
		}
		if err := txRepo.deleteDraft(ctx, userID, convID); err != nil {
			return err
		}
		count, err := txRepo.countActiveMembers(ctx, convID)
		if err != nil {
			return err
		}
		return txRepo.updateConversation(ctx, convID, chatConversationPatch{MemberCount: &count, Now: now})
	}); err != nil {
		return nil, err
	}
	if conv.Name != "" {
		if err := s.chatPostSystemMessage(ctx, convID, selfName+" 退出了群聊"); err != nil {
			return nil, err
		}
	}
	s.chatPublishGroupEvent(ctx, convID, map[string]any{
		"kind": "group-members-changed", "added": []string{}, "removed": []string{userID},
	}, nil)
	s.pushToUser(userID, "chat", map[string]any{"kind": "group-removed", "conversationId": convID})
	return map[string]any{"left": true}, nil
}

func (s *serverState) chatGroupTransfer(ctx context.Context, userID, convID, toUserID string) (*chatConversationPublic, error) {
	repo := s.chatRepo()
	conv, _, err := s.chatGroupRequire(ctx, repo, userID, convID)
	if err != nil {
		return nil, err
	}
	me, err := repo.findActiveMember(ctx, convID, userID)
	if err != nil {
		return nil, err
	}
	if me == nil || me.Role != chatRoleOwner {
		return nil, apperr.Forbidden("只有群主可以转让群主")
	}
	if toUserID == userID {
		return nil, apperr.BadRequest("不能转让给自己")
	}
	target, err := repo.findActiveMember(ctx, convID, toUserID)
	if err != nil {
		return nil, err
	}
	if target == nil {
		return nil, apperr.NotFound("该成员不在群里")
	}
	now := timeutil.NowMs()
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		txRepo := chatTxRepo(tx)
		if err := txRepo.updateConversation(ctx, convID, chatConversationPatch{OwnerID: &toUserID, Now: now}); err != nil {
			return err
		}
		if err := txRepo.setMemberRole(ctx, convID, userID, chatRoleMember); err != nil {
			return err
		}
		return txRepo.setMemberRole(ctx, convID, toUserID, chatRoleOwner)
	}); err != nil {
		return nil, err
	}
	if conv.Name != "" {
		if err := s.chatPostSystemMessage(ctx, convID, s.chatGroupMemberName(ctx, repo, convID, toUserID)+" 成为了新群主"); err != nil {
			return nil, err
		}
	}
	s.chatPublishGroupEvent(ctx, convID, map[string]any{"kind": "group-updated"}, nil)
	return s.chatConversation(ctx, userID, convID)
}

func (s *serverState) chatGroupDissolve(ctx context.Context, userID, convID string) (map[string]any, error) {
	repo := s.chatRepo()
	conv, member, err := s.chatGroupRequire(ctx, repo, userID, convID)
	if err != nil {
		return nil, err
	}
	if member.Role != chatRoleOwner {
		return nil, apperr.Forbidden("只有群主可以解散群聊")
	}
	activeIDs, err := repo.listActiveMemberIDs(ctx, convID)
	if err != nil {
		return nil, err
	}
	attachments, err := repo.fileContentsInConversation(ctx, convID)
	if err != nil {
		return nil, err
	}
	if conv.Avatar != "" {
		attachments = append(attachments, conv.Avatar)
	}
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		return chatTxRepo(tx).deleteConversationData(ctx, convID)
	}); err != nil {
		return nil, err
	}
	s.pushToUsers(activeIDs, "chat", map[string]any{"kind": "group-removed", "conversationId": convID})
	go func() {
		if err := s.chatDropUnusedAttachments(context.Background(), attachments); err != nil && s.logger != nil {
			s.logger.Warn("清理群聊附件引用失败")
		}
	}()
	return map[string]any{"dissolved": true}, nil
}

func (s *serverState) chatGroupSetMuted(ctx context.Context, userID, convID string, muted bool) (*chatGroupMutedResponse, error) {
	repo := s.chatRepo()
	if _, _, err := s.chatGroupRequire(ctx, repo, userID, convID); err != nil {
		return nil, err
	}
	if err := repo.setMemberMuted(ctx, convID, userID, muted); err != nil {
		return nil, err
	}
	s.pushToUser(userID, "chat", map[string]any{"kind": "group-muted", "conversationId": convID, "muted": muted})
	return &chatGroupMutedResponse{ConversationID: convID, Muted: muted}, nil
}

func (s *serverState) chatGroupSetMemberNickname(ctx context.Context, userID, convID, targetUserID, rawNickname string) (*chatGroupNicknameResponse, error) {
	repo := s.chatRepo()
	_, member, err := s.chatGroupRequire(ctx, repo, userID, convID)
	if err != nil {
		return nil, err
	}
	target, err := repo.findActiveMember(ctx, convID, targetUserID)
	if err != nil {
		return nil, err
	}
	if target == nil {
		return nil, apperr.NotFound("该成员不在群里")
	}
	if targetUserID != userID && member.Role != chatRoleOwner {
		return nil, apperr.Forbidden("只有群主可以修改其他成员的群昵称")
	}
	nickname := noteTrimSpace(rawNickname)
	if jsLength(nickname) > 32 {
		return nil, apperr.BadRequest("群昵称不能超过 32 个字符")
	}
	if _, err := repo.setMemberNickname(ctx, convID, targetUserID, nickname); err != nil {
		return nil, err
	}
	targetUser, err := repo.findUserByID(ctx, targetUserID)
	if err != nil {
		return nil, err
	}
	remark := ""
	if targetUserID != userID {
		remark, _ = repo.getRemark(ctx, userID, targetUserID)
	}
	displayName := ""
	username := ""
	if targetUser != nil {
		displayName = targetUser.DisplayName
		username = targetUser.Username
	}
	resolved := chatPickDisplayName(remark, nickname, displayName, username)
	if resolved == "" {
		resolved = username
	}
	s.chatPublishGroupEvent(ctx, convID, map[string]any{
		"kind": "group-members-changed", "added": []string{}, "removed": []string{},
		"updated": []string{targetUserID},
	}, nil)
	return &chatGroupNicknameResponse{
		ConversationID: convID, UserID: targetUserID, Nickname: nickname, DisplayName: resolved,
	}, nil
}

func (s *serverState) chatGroupPageCandidates(ctx context.Context, userID string, convID *string, scope, keyword string, page, limit int, rawCursor string) (*chatGroupCandidatesPageResponse, error) {
	repo := s.chatRepo()
	text := noteTrimSpace(keyword)
	pageSize := chatNormalizeSmallPageSize(limit)
	total, err := s.db.Users.CountGroupCandidates(ctx, userID, convID, text)
	if err != nil {
		return nil, err
	}
	mapRows := func(rows []*db.UserRow) ([]chatGroupCandidatePublic, error) {
		out := make([]chatGroupCandidatePublic, 0, len(rows))
		for _, user := range rows {
			displayName := user.DisplayName
			if displayName == "" {
				displayName = user.Username
			}
			friend := user.ID == userID
			if !friend {
				friend, err = repo.isFriend(ctx, userID, user.ID)
				if err != nil {
					return nil, err
				}
			}
			online := friend && s.isUserOnline(user.ID) && user.Stealth != 1
			out = append(out, chatGroupCandidatePublic{
				ID: user.ID, Username: user.Username, DisplayName: displayName,
				Avatar: chatUserAvatarURL(user), Online: online,
			})
		}
		return out, nil
	}
	if text != "" {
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
		rows, listErr := s.db.Users.ListGroupCandidates(ctx, userID, convID, text, pageSize+1, offset)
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
		return &chatGroupCandidatesPageResponse{
			Items: items, Total: total, Page: offset/pageSize + 1, PageSize: pageSize,
			NextCursor: nextCursor, MaxMembers: s.chatGroupMaxMembers(),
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
		rows, err := repo.listGroupCandidatesAfter(ctx, userID, convID, text, username, curID, pageSize+1)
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
		return &chatGroupCandidatesPageResponse{
			Items: items, Total: total, Page: 1, PageSize: pageSize,
			NextCursor: pageData.NextCursor, MaxMembers: s.chatGroupMaxMembers(),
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
		rows, err = s.db.Users.ListGroupCandidates(ctx, userID, convID, text, pageSize, (current-1)*pageSize)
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
	return &chatGroupCandidatesPageResponse{
		Items: items, Total: total, Page: current, PageSize: pageSize,
		NextCursor: nextCursor, MaxMembers: s.chatGroupMaxMembers(),
	}, nil
}

func (s *serverState) chatGroupCandidates(ctx context.Context, userID, convID, keyword string, page, limit int, rawCursor string) (*chatGroupCandidatesPageResponse, error) {
	repo := s.chatRepo()
	if _, _, err := s.chatGroupRequire(ctx, repo, userID, convID); err != nil {
		return nil, err
	}
	scope := "chat:group-candidates:" + convID + ":" + noteTrimSpace(keyword)
	return s.chatGroupPageCandidates(ctx, userID, &convID, scope, keyword, page, limit, rawCursor)
}

func (s *serverState) chatGroupSearchUsers(ctx context.Context, userID, keyword string, page, limit int, rawCursor string) (*chatGroupCandidatesPageResponse, error) {
	scope := "chat:group-users:" + noteTrimSpace(keyword)
	return s.chatGroupPageCandidates(ctx, userID, nil, scope, keyword, page, limit, rawCursor)
}
