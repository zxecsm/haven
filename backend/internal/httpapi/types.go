package httpapi

import (
	"fmt"

	"github.com/zxecsm/haven/backend/internal/db"
)

// PublicUser 是返回给前端的用户信息（字段顺序与原 Node 实现一致，绝不包含密码/2FA 密钥）。
type PublicUser struct {
	ID               string `json:"id"`
	Username         string `json:"username"`
	DisplayName      string `json:"displayName"`
	Role             string `json:"role"`
	Avatar           string `json:"avatar"`
	Stealth          bool   `json:"stealth"`
	AllowRemoteLogin bool   `json:"allowRemoteLogin"`
	TwoFactorEnabled bool   `json:"twoFactorEnabled"`
	ForwardEnabled   bool   `json:"forwardEnabled"`
	ForwardURL       string `json:"forwardUrl"`
	CreatedAt        int64  `json:"createdAt"`
	UpdatedAt        int64  `json:"updatedAt"`
}

// userRowIsSuperadmin 统一超管判定：数据库标志位或角色为 superadmin 均视为超管（对齐旧版 isSuperadmin）。
func userRowIsSuperadmin(row *db.UserRow) bool {
	return row != nil && (row.IsSuperadmin == 1 || row.Role == "superadmin")
}

func toPublicUser(row *db.UserRow) *PublicUser {
	if row == nil {
		return nil
	}
	role := row.Role
	if row.IsSuperadmin == 1 {
		role = "superadmin"
	}
	avatar := ""
	if row.Avatar != "" {
		avatar = fmt.Sprintf("/api/users/avatar/%s?v=%d", row.ID, row.UpdatedAt)
	}
	return &PublicUser{
		ID:               row.ID,
		Username:         row.Username,
		DisplayName:      row.DisplayName,
		Role:             role,
		Avatar:           avatar,
		Stealth:          row.Stealth == 1,
		AllowRemoteLogin: row.AllowRemoteLogin == 1,
		TwoFactorEnabled: row.TwoFAEnabled == 1,
		ForwardEnabled:   row.ForwardEnabled == 1,
		ForwardURL:       row.ForwardURL,
		CreatedAt:        row.CreatedAt,
		UpdatedAt:        row.UpdatedAt,
	}
}

type loginResponse struct {
	User      *PublicUser `json:"user"`
	ExpiresAt int64       `json:"expiresAt"`
}

type twoFactorEnableResponse struct {
	User          *PublicUser `json:"user"`
	RecoveryCodes []string    `json:"recoveryCodes"`
}

type twoFactorRecoveryCodesResponse struct {
	Remaining int `json:"remaining"`
}

type twoFactorRecoveryCodesRegenerateResponse struct {
	RecoveryCodes []string `json:"recoveryCodes"`
}

type bootstrapResponse struct {
	AllowRegister bool   `json:"allowRegister"`
	CustomHead    string `json:"customHead"`
	CustomBody    string `json:"customBody"`
}

type okResponse struct {
	OK bool `json:"ok"`
}

type limitsResponse struct {
	Bulk                                int   `json:"bulk"`
	ClipboardMaxMb                      int   `json:"clipboardMaxMb"`
	NotificationsMax                    int   `json:"notificationsMax"`
	TasksHistory                        int   `json:"tasksHistory"`
	SSHHosts                            int   `json:"sshHosts"`
	SSHGroups                           int   `json:"sshGroups"`
	SSHMaxTerminalSessionsPerUser       int   `json:"sshMaxTerminalSessionsPerUser"`
	SSHTerminalHeartbeatIntervalSeconds int   `json:"sshTerminalHeartbeatIntervalSeconds"`
	AvatarMaxBytes                      int64 `json:"avatarMaxBytes"`
	MusicCoverMaxBytes                  int64 `json:"musicCoverMaxBytes"`
	BookmarkIconMaxBytes                int64 `json:"bookmarkIconMaxBytes"`
}

type sessionItem struct {
	ID         string `json:"id"`
	Current    bool   `json:"current"`
	Browser    string `json:"browser"`
	OS         string `json:"os"`
	Device     string `json:"device"`
	Mobile     bool   `json:"mobile"`
	IP         string `json:"ip"`
	CreatedAt  int64  `json:"createdAt"`
	LastSeenAt int64  `json:"lastSeenAt"`
	ExpiresAt  int64  `json:"expiresAt"`
}

type sessionsResponse struct {
	Items []sessionItem `json:"items"`
}

type revokedResponse struct {
	Revoked int `json:"revoked"`
}

type twoFactorSetupResponse struct {
	Secret     string `json:"secret"`
	OtpauthURL string `json:"otpauthUrl"`
	QRDataURL  string `json:"qrDataUrl"`
}
