package httpapi

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/zxecsm/haven/backend/internal/db"
)

const (
	chatTypeText   = "text"
	chatTypeImage  = "image"
	chatTypeFile   = "file"
	chatTypeVoice  = "voice"
	chatTypeSystem = "system"

	chatRoleOwner  = "owner"
	chatRoleMember = "member"

	chatConvDirect = "direct"
	chatConvGroup  = "group"
)

var chatImageMimeExt = map[string]string{
	"image/png": "png", "image/jpeg": "jpg", "image/gif": "gif",
	"image/webp": "webp", "image/avif": "avif",
}

var chatVoiceMimeExt = map[string]string{
	"audio/webm": "webm", "audio/ogg": "ogg", "audio/mpeg": "mp3",
	"audio/wav": "wav", "audio/mp4": "m4a",
}

var chatExtMime = map[string]string{
	"png": "image/png", "jpg": "image/jpeg", "jpeg": "image/jpeg", "gif": "image/gif",
	"webp": "image/webp", "avif": "image/avif", "webm": "audio/webm", "ogg": "audio/ogg",
	"mp3": "audio/mpeg", "wav": "audio/wav", "m4a": "audio/mp4",
}

type chatConversationRow struct {
	ID           string
	Type         string
	Name         string
	Avatar       string
	Announcement string
	OwnerID      sql.NullString
	DirectKey    string
	MemberCount  int64
	CreatedAt    int64
	UpdatedAt    int64
}

type chatMemberRow struct {
	ConversationID string
	UserID         string
	Role           string
	Muted          int
	Nickname       string
	JoinedAt       int64
	JoinedRowid    int64
	LeftAt         sql.NullInt64
	LastReadAt     sql.NullInt64
	LastReadID     sql.NullString
}

type chatMemberUserRow struct {
	chatMemberRow
	Username      string
	DisplayName   string
	Avatar        string
	Stealth       int
	UserUpdatedAt int64
}

type chatMessageRow struct {
	Rowid          int64
	ID             string
	ConversationID string
	FromID         sql.NullString
	Type           string
	Content        string
	Meta           string
	Duration       float64
	ReplyToID      sql.NullString
	CreatedAt      int64
	ReadAt         sql.NullInt64
}

type chatThreadRow struct {
	UserID             string
	ConversationID     string
	PeerID             sql.NullString
	LastMessageID      sql.NullString
	LastMessageAt      int64
	LastMessageKind    string
	LastMessagePreview string
	LastMessageFrom    string
	Unread             int64
	LastReadAt         sql.NullInt64
	LastReadID         sql.NullString
	ClearedAt          sql.NullInt64
	ClearedID          sql.NullString
	PinnedAt           sql.NullInt64
	UpdatedAt          int64
}

type chatDraftRow struct {
	UserID         string
	ConversationID string
	Content        string
	UpdatedAt      int64
}

type chatConversationListRow struct {
	ConversationID        string
	PeerID                sql.NullString
	LastMessageAt         int64
	PinnedAt              sql.NullInt64
	SortRank              int
	Unread                int64
	LastMessageKind       string
	LastMessagePreview    string
	LastMessageFrom       string
	ConversationType      string
	ConversationName      string
	ConversationAvatar    string
	Announcement          string
	OwnerID               sql.NullString
	MemberCount           int64
	ConversationCreatedAt int64
	ConversationUpdatedAt int64
	Role                  string
	Muted                 int
	PeerUsername          sql.NullString
	PeerDisplayName       sql.NullString
	PeerAvatar            sql.NullString
	PeerStealth           sql.NullInt64
	PeerUpdatedAt         sql.NullInt64
	PeerGroupNickname     string
	Remark                string
	MID                   sql.NullString
	MFromID               sql.NullString
	MType                 sql.NullString
	MContent              sql.NullString
	MMeta                 sql.NullString
	MDuration             sql.NullFloat64
	MReplyToID            sql.NullString
	MCreatedAt            sql.NullInt64
	MFromName             sql.NullString
	MFromUsername         sql.NullString
	MFromNickname         sql.NullString
	MFromRemark           sql.NullString
	MFromAvatar           sql.NullString
	MFromUpdatedAt        sql.NullInt64
}

type chatWatermark struct {
	At sql.NullInt64
	ID string
}

type chatFriendRequestRow struct {
	ID        string
	FromID    string
	ToID      string
	Status    string
	CreatedAt int64
	UpdatedAt int64
}

type chatAttachmentSpec struct {
	Ext  string
	Mime string
	Name string
}

type chatMessageQuery struct {
	Before   *int64
	BeforeID string
	After    *int64
	AfterID  string
	Limit    int
	Q        string
	From     *int64
	To       *int64
}

/* ----------------------------- public shapes ----------------------------- */

type chatReplyPublic struct {
	ID         string `json:"id"`
	FromID     string `json:"fromId"`
	FromName   string `json:"fromName"`
	FromAvatar string `json:"fromAvatar"`
	Type       string `json:"type"`
	Preview    string `json:"preview"`
	Recalled   bool   `json:"recalled"`
	Available  bool   `json:"available"`
	CreatedAt  int64  `json:"createdAt"`
}

type chatMessagePublic struct {
	ID             string           `json:"id"`
	ConversationID string           `json:"conversationId"`
	FromID         string           `json:"fromId"`
	FromName       string           `json:"fromName"`
	FromAvatar     string           `json:"fromAvatar"`
	Type           string           `json:"type"`
	Content        string           `json:"content"`
	FileURL        string           `json:"fileUrl"`
	ThumbURL       string           `json:"thumbUrl"`
	Size           int64            `json:"size"`
	Name           string           `json:"name"`
	Duration       float64          `json:"duration"`
	ReplyTo        *chatReplyPublic `json:"replyTo"`
	CreatedAt      int64            `json:"createdAt"`
	Mine           bool             `json:"mine"`
}

type chatConversationPublic struct {
	ID            string             `json:"id"`
	Type          string             `json:"type"`
	Name          string             `json:"name"`
	DisplayName   string             `json:"displayName"`
	Nickname      string             `json:"nickname"`
	GroupNickname string             `json:"groupNickname"`
	Remark        string             `json:"remark"`
	Username      string             `json:"username"`
	Avatar        string             `json:"avatar"`
	PeerID        string             `json:"peerId"`
	Self          bool               `json:"self"`
	Online        bool               `json:"online"`
	Muted         bool               `json:"muted"`
	Pinned        bool               `json:"pinned"`
	Unread        int64              `json:"unread"`
	Draft         string             `json:"draft"`
	LastMessage   *chatMessagePublic `json:"lastMessage"`
	MemberCount   int64              `json:"memberCount"`
	Role          string             `json:"role"`
	Announcement  string             `json:"announcement"`
	OwnerID       string             `json:"ownerId"`
	CreatedAt     int64              `json:"createdAt"`
	UpdatedAt     int64              `json:"updatedAt"`
}

type chatFriendUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Avatar      string `json:"avatar"`
	Online      bool   `json:"online"`
}

type chatFriendSearchUser struct {
	chatFriendUser
	Relation  string  `json:"relation"`
	RequestID *string `json:"requestId"`
}

type chatFriendUserProfile struct {
	chatFriendSearchUser
	Self           bool    `json:"self"`
	ConversationID *string `json:"conversationId"`
}

type chatFriendRequestPublic struct {
	ID        string         `json:"id"`
	User      chatFriendUser `json:"user"`
	CreatedAt int64          `json:"createdAt"`
}

type chatGroupMemberPublic struct {
	UserID      string `json:"userId"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Nickname    string `json:"nickname"`
	Avatar      string `json:"avatar"`
	Online      bool   `json:"online"`
	Role        string `json:"role"`
	JoinedAt    int64  `json:"joinedAt"`
}

type chatGroupCandidatePublic struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Avatar      string `json:"avatar"`
	Online      bool   `json:"online"`
}

type chatConversationPageResponse struct {
	Items      []chatConversationPublic `json:"items"`
	Total      int64                    `json:"total"`
	Page       int                      `json:"page"`
	PageSize   int                      `json:"pageSize"`
	NextCursor *string                  `json:"nextCursor"`
}

type chatFriendSearchPageResponse struct {
	Items      []chatFriendSearchUser `json:"items"`
	Total      int64                  `json:"total"`
	Page       int                    `json:"page"`
	PageSize   int                    `json:"pageSize"`
	NextCursor *string                `json:"nextCursor"`
}

type chatGroupCandidatesPageResponse struct {
	Items      []chatGroupCandidatePublic `json:"items"`
	Total      int64                      `json:"total"`
	Page       int                        `json:"page"`
	PageSize   int                        `json:"pageSize"`
	NextCursor *string                    `json:"nextCursor"`
	MaxMembers int                        `json:"maxMembers"`
}

type chatGroupDetailResponse struct {
	Conversation *chatConversationPublic `json:"conversation"`
	Members      []chatGroupMemberPublic `json:"members"`
	MaxMembers   int                     `json:"maxMembers"`
}

type chatGroupMembersResponse struct {
	Members    []chatGroupMemberPublic `json:"members"`
	MaxMembers int                     `json:"maxMembers"`
}

type chatGroupAddMembersResponse struct {
	Added        int                     `json:"added"`
	Conversation *chatConversationPublic `json:"conversation"`
}

type chatGroupRemoveMemberResponse struct {
	Removed      bool                    `json:"removed"`
	Conversation *chatConversationPublic `json:"conversation"`
}

type chatGroupNicknameResponse struct {
	ConversationID string `json:"conversationId"`
	UserID         string `json:"userId"`
	Nickname       string `json:"nickname"`
	DisplayName    string `json:"displayName"`
}

type chatGroupMutedResponse struct {
	ConversationID string `json:"conversationId"`
	Muted          bool   `json:"muted"`
}

type chatFriendListRequestsResponse struct {
	Incoming []chatFriendRequestPublic `json:"incoming"`
	Outgoing []chatFriendRequestPublic `json:"outgoing"`
}

type chatFriendRequestSendResponse struct {
	Accepted     bool                     `json:"accepted"`
	Request      *chatFriendRequestPublic `json:"request"`
	Friend       *chatFriendUser          `json:"friend"`
	Conversation *chatConversationPublic  `json:"conversation,omitempty"`
}

type chatFriendAcceptResponse struct {
	Friend       chatFriendUser          `json:"friend"`
	Conversation *chatConversationPublic `json:"conversation"`
}

type chatRecallResponse struct {
	Recalled []string            `json:"recalled"`
	Skipped  int                 `json:"skipped"`
	Messages []chatMessagePublic `json:"messages"`
}

type chatDeleteResponse struct {
	Deleted      []string                `json:"deleted"`
	Skipped      int                     `json:"skipped"`
	Messages     []chatMessagePublic     `json:"messages"`
	Conversation *chatConversationPublic `json:"conversation"`
}

type chatForwardResponse struct {
	Forwarded int                 `json:"forwarded"`
	Messages  []chatMessagePublic `json:"messages"`
}

type chatClearResponse struct {
	Cleared   bool   `json:"cleared"`
	ClearedAt int64  `json:"clearedAt"`
	ClearedID string `json:"clearedId"`
}

type chatDraftResponse struct {
	Content   string `json:"content"`
	UpdatedAt *int64 `json:"updatedAt"`
}

type chatNudgeResponse struct {
	Online       bool               `json:"online"`
	Limited      bool               `json:"limited,omitempty"`
	RetryAfterMs *int64             `json:"retryAfterMs,omitempty"`
	Message      *chatMessagePublic `json:"message,omitempty"`
}

type chatMutationResponse struct {
	OK bool `json:"ok"`
}

type chatSendInput struct {
	ID             string
	ConversationID string
	Type           string
	Text           string
	HasText        bool
	Key            string
	HasKey         bool
	Name           string
	HasName        bool
	Duration       *float64
	ReplyToID      string
}

type chatFriendUserRow struct {
	row *db.UserRow
}

func chatAvatarURL(id, avatar string, updatedAt int64) string {
	if avatar == "" || id == "" {
		return ""
	}
	return fmt.Sprintf("/api/users/avatar/%s?v=%d", id, updatedAt)
}

func chatUserAvatarURL(row *db.UserRow) string {
	if row == nil {
		return ""
	}
	return chatAvatarURL(row.ID, row.Avatar, row.UpdatedAt)
}

func chatDirectKey(a, b string) string {
	if a < b {
		return a + ":" + b
	}
	return b + ":" + a
}

func chatUploadOwnerID(userID, blobHash string) string {
	return userID + ":" + blobHash
}

func chatPickDisplayName(remark, groupNickname, displayName, username string) string {
	for _, value := range []string{remark, groupNickname, displayName, username} {
		if text := noteTrimSpace(value); text != "" {
			return text
		}
	}
	return ""
}

func chatStringOrEmpty(v sql.NullString) string {
	if !v.Valid {
		return ""
	}
	return v.String
}

func chatStringOr(v sql.NullString, fallback string) string {
	if !v.Valid || v.String == "" {
		return fallback
	}
	return v.String
}

func chatCollapseWhitespace(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

func chatNotificationPreview(msgType, content, name string) string {
	switch msgType {
	case chatTypeText, chatTypeSystem:
		return content
	case chatTypeImage:
		return "[图片]"
	case chatTypeVoice:
		return "[语音]"
	default:
		if name == "" {
			name = "附件"
		}
		return "[文件] " + name
	}
}

func chatPreviewForMessage(row chatMessageRow) string {
	switch row.Type {
	case chatTypeSystem:
		return "消息已撤回"
	case chatTypeImage:
		return "[图片]"
	case chatTypeVoice:
		return "[语音]"
	case chatTypeFile:
		name := row.Meta
		if name == "" {
			name = "附件"
		}
		return "[文件] " + name
	default:
		text := chatCollapseWhitespace(row.Content)
		if jsLength(text) > chatReplyPreviewMax {
			return truncateString(text, chatReplyPreviewMax) + "…"
		}
		return text
	}
}

const chatReplyPreviewMax = 120
