package db

import "database/sql"

// UserRow 对应 user 表一行。
type UserRow struct {
	ID                 string
	Username           string
	DisplayName        string
	PasswordHash       string
	Role               string // admin | member
	Status             string // active | disabled
	Avatar             string
	Stealth            int
	AllowRemoteLogin   int
	TwoFASecret        string
	TwoFAEnabled       int
	ForwardEnabled     int
	ForwardURL         string
	ForwardMethod      string
	ForwardHeaders     string
	ForwardBody        string
	ForwardContentType string
	ForwardKinds       string
	ReceiveEnabled     int
	ReceiveToken       string
	IsSuperadmin       int
	DesktopWallpaperID sql.NullString
	MobileWallpaperID  sql.NullString
	CreatedAt          int64
	UpdatedAt          int64
}

// SessionRow 对应 session 表一行。
type SessionRow struct {
	ID         string
	UserID     string
	TokenHash  string
	CreatedAt  int64
	LastSeenAt int64
	ExpiresAt  int64
	UserAgent  string
	IP         string
}

// APITokenRow 对应 api_token 表一行。
type APITokenRow struct {
	ID          string
	UserID      string
	Name        string
	TokenHash   string
	TokenPrefix string
	Scopes      string
	CreatedAt   int64
	LastUsedAt  int64
	ExpiresAt   int64
}
