// Package config 集中管理运行环境变量、config.json 与全部数据路径。
//
// 单根目录原则：所有应用状态都在 $HAVEN_DATA_DIR 下，内部数据收敛于
// $HAVEN_DATA_DIR/.haven/，该目录受文件 API 保护。
package config

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

// HiddenDirName 是数据根下的唯一保留目录名，文件 API 禁止访问。
const HiddenDirName = ".haven"

// Env 是从进程环境变量解析出的启动配置。
type Env struct {
	Host          string
	Port          int
	DataDir       string
	CookieSecure  string // auto | always | never
	TrustProxy    string
	LogLevel      string
	AllowRestart  bool
	AdminPassword string
	NodeEnv       string
	IsProduction  bool
}

var logLevels = map[string]bool{
	"trace": true, "debug": true, "info": true, "warn": true, "error": true, "fatal": true, "silent": true,
}

func parseLogLevel(value string, isProd bool) string {
	v := strings.ToLower(strings.TrimSpace(value))
	if logLevels[v] {
		return v
	}
	if isProd {
		return "info"
	}
	return "debug"
}

func parseCookieSecure(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "on", "yes", "always":
		return "always"
	case "0", "false", "off", "no", "never":
		return "never"
	default:
		return "auto"
	}
}

// loadDotEnv 读取当前目录下可选的 .env 文件；已存在的进程环境变量优先，不被覆盖。
func loadDotEnv() {
	path := strings.TrimSpace(os.Getenv("HAVEN_ENV_FILE"))
	if path == "" {
		path = ".env"
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		value = strings.TrimSpace(value)
		if len(value) >= 2 && ((value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'')) {
			value = value[1 : len(value)-1]
		}
		_ = os.Setenv(key, value)
	}
}

// LoadEnv 读取环境变量，语义对齐旧 server/src/config/env.ts。
func LoadEnv() Env {
	loadDotEnv()
	nodeEnv := os.Getenv("NODE_ENV")
	if nodeEnv == "" {
		nodeEnv = "development"
	}
	isProd := nodeEnv == "production"

	port := 5555
	if raw := strings.TrimSpace(os.Getenv("PORT")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n < 65536 {
			port = n
		}
	}

	host := strings.TrimSpace(os.Getenv("HOST"))
	if host == "" {
		host = "::"
	}

	dataDir := strings.TrimSpace(os.Getenv("HAVEN_DATA_DIR"))
	if dataDir == "" {
		dataDir = "app_data"
	}
	if abs, err := filepath.Abs(dataDir); err == nil {
		dataDir = abs
	}

	trustProxy := strings.TrimSpace(os.Getenv("TRUST_PROXY"))
	if trustProxy == "" {
		trustProxy = "off"
	}

	allowRestart := os.Getenv("HAVEN_ALLOW_RESTART") == "1"
	if !allowRestart {
		if _, err := os.Stat("/.dockerenv"); err == nil {
			allowRestart = true
		}
	}

	return Env{
		Host:          host,
		Port:          port,
		DataDir:       dataDir,
		CookieSecure:  parseCookieSecure(os.Getenv("COOKIE_SECURE")),
		TrustProxy:    trustProxy,
		LogLevel:      parseLogLevel(os.Getenv("LOG_LEVEL"), isProd),
		AllowRestart:  allowRestart,
		AdminPassword: os.Getenv("HAVEN_ADMIN_PASSWORD"),
		NodeEnv:       nodeEnv,
		IsProduction:  isProd,
	}
}

// TrustProxyMode 解析 TRUST_PROXY：off -> 0（不信任代理），数字/常见开关 -> N，
// 其余按 IP/CIDR 列表原样交给上层（Gin 通过 TrustedProxies 设置）。
func TrustProxyMode(value string) (int, []string) {
	v := strings.ToLower(strings.TrimSpace(value))
	if v == "" {
		return 0, nil
	}
	switch v {
	case "off", "0", "false", "no":
		return 0, nil
	case "on", "true", "yes", "all", "1", "proxy":
		return 1, nil
	case "loopback":
		return 0, []string{"127.0.0.1", "::1"}
	case "linklocal":
		return 0, []string{"169.254.0.0/16", "fe80::/10"}
	case "uniquelocal":
		return 0, []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7"}
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		return n, nil
	}
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return 0, out
}

// Paths 是所有磁盘路径的唯一来源；业务代码不得自行拼接保留目录。
type Paths struct {
	DataDir          string
	HiddenDir        string
	DBDir            string
	DBFile           string
	ConfigFile       string
	UploadsDir       string
	TmpDir           string
	LibraryDir       string
	BlobsDir         string
	UsersDir         string
	TrashDir         string
	TrashLibraryDir  string
	TrashFilesDir    string
	FileDraftsDir    string
	FileRevisionsDir string
	CacheDir         string
	ThumbnailsDir    string
	AvatarsThumbDir  string
	LogsDir          string
}

// NewPaths 基于数据根目录推导全部路径。
func NewPaths(dataDir string) Paths {
	hidden := filepath.Join(dataDir, HiddenDirName)
	return Paths{
		DataDir:          dataDir,
		HiddenDir:        hidden,
		DBDir:            filepath.Join(hidden, "db"),
		DBFile:           filepath.Join(hidden, "db", "haven.db"),
		ConfigFile:       filepath.Join(hidden, "config.json"),
		UploadsDir:       filepath.Join(hidden, "uploads"),
		TmpDir:           filepath.Join(hidden, "tmp"),
		LibraryDir:       filepath.Join(hidden, "library"),
		BlobsDir:         filepath.Join(hidden, "library", "blobs"),
		UsersDir:         filepath.Join(hidden, "users"),
		TrashDir:         filepath.Join(hidden, "trash"),
		TrashLibraryDir:  filepath.Join(hidden, "trash", "library"),
		TrashFilesDir:    filepath.Join(hidden, "trash", "files"),
		FileDraftsDir:    filepath.Join(hidden, "file-drafts"),
		FileRevisionsDir: filepath.Join(hidden, "file-revisions"),
		CacheDir:         filepath.Join(hidden, "cache"),
		ThumbnailsDir:    filepath.Join(hidden, "cache", "thumbnails"),
		AvatarsThumbDir:  filepath.Join(hidden, "cache", "thumbnails", "avatars"),
		LogsDir:          filepath.Join(hidden, "logs"),
	}
}

// Ensure 创建数据根与内部目录，权限遵循 .haven 0700、子目录 0700。
func (p Paths) Ensure() error {
	dirs := []struct {
		path string
		perm os.FileMode
	}{
		{p.DataDir, 0o750},
		{p.HiddenDir, 0o700},
		{p.DBDir, 0o700},
		{p.UploadsDir, 0o700},
		{p.TmpDir, 0o700},
		{p.LibraryDir, 0o700},
		{p.BlobsDir, 0o700},
		{p.UsersDir, 0o700},
		{p.TrashDir, 0o700},
		{p.TrashLibraryDir, 0o700},
		{p.TrashFilesDir, 0o700},
		{p.FileDraftsDir, 0o700},
		{p.FileRevisionsDir, 0o700},
		{p.CacheDir, 0o700},
		{p.ThumbnailsDir, 0o700},
		{p.AvatarsThumbDir, 0o700},
		{p.LogsDir, 0o700},
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d.path, d.perm); err != nil {
			return fmt.Errorf("create directory %s: %w", d.path, err)
		}
	}
	return nil
}

// BlobPath 返回内容寻址 blob 的路径（size 进度的前三层前缀）。
func (p Paths) BlobPath(hash string) string {
	if len(hash) < 6 {
		return filepath.Join(p.BlobsDir, hash)
	}
	return filepath.Join(p.BlobsDir, hash[0:2], hash[2:4], hash[4:6], hash)
}

// UserFilesRoot 返回普通用户的文件根目录（members 私有的 .haven/users/<id>）。
func (p Paths) UserFilesRoot(userID string) string {
	return filepath.Join(p.UsersDir, userID)
}

const (
	MB = 1024 * 1024
	GB = 1024 * MB
)

// FilesConfig 是文件管理器行为。
type FilesConfig struct {
	AllowConfigDir                bool `json:"allowConfigDir"`
	RevisionMaxCount              int  `json:"revisionMaxCount"`
	RevisionMaxFileMb             int  `json:"revisionMaxFileMb"`
	RevisionMaxUserMb             int  `json:"revisionMaxUserMb"`
	OfflineDownloadTimeoutSeconds int  `json:"offlineDownloadTimeoutSeconds"`
}

// UploadsConfig 是各上传用途大小上限（字节）。
type UploadsConfig struct {
	FileManager  int64 `json:"fileManager"`
	ChatImage    int64 `json:"chatImage"`
	ChatVoice    int64 `json:"chatVoice"`
	ChatFile     int64 `json:"chatFile"`
	ImageHost    int64 `json:"imageHost"`
	Wallpaper    int64 `json:"wallpaper"`
	Avatar       int64 `json:"avatar"`
	Music        int64 `json:"music"`
	MusicCover   int64 `json:"musicCover"`
	MusicVideo   int64 `json:"musicVideo"`
	MaxFileSize  int64 `json:"maxFileSize"`
	ChunkMinSize int64 `json:"chunkMinSize"`
	ChunkMaxSize int64 `json:"chunkMaxSize"`

	// 暂存目录（未完成上传）配额与生命周期。
	MaxSessionsPerUser      int   `json:"maxSessionsPerUser"`
	MaxStagingBytesPerUser  int64 `json:"maxStagingBytesPerUser"`
	MaxStagingBytesTotal    int64 `json:"maxStagingBytesTotal"`
	MinFreeDiskBytes        int64 `json:"minFreeDiskBytes"`
	MaxSessionLifetimeHours int   `json:"maxSessionLifetimeHours"`
}

// RetentionConfig 是各类自动清理与保留策略（天/分钟）。
type RetentionConfig struct {
	LibraryTrashDays        int `json:"libraryTrashDays"`
	FileTrashOrphanDays     int `json:"fileTrashOrphanDays"`
	DraftOrphanGraceMinutes int `json:"draftOrphanGraceMinutes"`
	StaleUploadDays         int `json:"staleUploadDays"`
	RevokedShareDays        int `json:"revokedShareDays"`
}

// BookmarksConfig 是书签元数据/图标抓取与缓存参数。
type BookmarksConfig struct {
	MetadataTimeoutMs       int `json:"metadataTimeoutMs"`
	IconTimeoutMs           int `json:"iconTimeoutMs"`
	MaxPageKb               int `json:"maxPageKb"`
	MaxIconKb               int `json:"maxIconKb"`
	IconCacheSuccessMinutes int `json:"iconCacheSuccessMinutes"`
	IconCacheFailureMinutes int `json:"iconCacheFailureMinutes"`
	FaviconCacheDays        int `json:"faviconCacheDays"`
}

// ChatConfig 是聊天与社交行为策略。
type ChatConfig struct {
	FriendRequestTtlDays        int `json:"friendRequestTtlDays"`
	FriendRequestRetentionDays  int `json:"friendRequestRetentionDays"`
	NudgeCooldownSeconds        int `json:"nudgeCooldownSeconds"`
	PresenceOfflineDelaySeconds int `json:"presenceOfflineDelaySeconds"`
}

// SessionsConfig 是会话策略。
type SessionsConfig struct {
	TTLDays         int `json:"ttlDays"`
	MaxPerUser      int `json:"maxPerUser"`
	MaxLifetimeDays int `json:"maxLifetimeDays"`
	TokenMaxPerUser int `json:"tokenMaxPerUser"`
}

// SecurityConfig 是登录失败限流与图片验证码策略；LoginCaptcha* 字段同时用于登录/分享密码失败风控与注册/免密登录强制验证。
type SecurityConfig struct {
	LoginWindowMinutes          int  `json:"loginWindowMinutes"`
	LoginMaxAttempts            int  `json:"loginMaxAttempts"`
	LoginCaptchaEnabled         bool `json:"loginCaptchaEnabled"`
	LoginCaptchaThreshold       int  `json:"loginCaptchaThreshold"`
	LoginCaptchaWindowMinutes   int  `json:"loginCaptchaWindowMinutes"`
	LoginCaptchaDurationMinutes int  `json:"loginCaptchaDurationMinutes"`
	CaptchaTtlSeconds           int  `json:"captchaTtlSeconds"`
}

type SharesConfig struct {
	MonthlyLimit int `json:"monthlyLimit"`
}

type LogsConfig struct {
	RetentionDays int `json:"retentionDays"`
	MaxFileMb     int `json:"maxFileMb"`
}

type NotificationsConfig struct {
	ForwardRetries        int `json:"forwardRetries"`
	ForwardTimeoutSeconds int `json:"forwardTimeoutSeconds"`
	ChatQuietMs           int `json:"chatQuietMs"`
	ChatMaxWaitMs         int `json:"chatMaxWaitMs"`
	MaxActive             int `json:"maxActive"`
	MaxActivePerUser      int `json:"maxActivePerUser"`
}

// SSHConfig 是 SSH 终端、SFTP 与保活相关的运行参数。
type SSHConfig struct {
	ConnectTimeoutSeconds            int `json:"connectTimeoutSeconds"`
	TestTimeoutSeconds               int `json:"testTimeoutSeconds"`
	KeepaliveIntervalSeconds         int `json:"keepaliveIntervalSeconds"`
	KeepaliveTimeoutSeconds          int `json:"keepaliveTimeoutSeconds"`
	TerminalHeartbeatIntervalSeconds int `json:"terminalHeartbeatIntervalSeconds"`
	TerminalHeartbeatTimeoutSeconds  int `json:"terminalHeartbeatTimeoutSeconds"`
	SFTPIdleTimeoutMinutes           int `json:"sftpIdleTimeoutMinutes"`
	MaxTerminalSessionsPerUser       int `json:"maxTerminalSessionsPerUser"`
	MaxSFTPSessionsPerUser           int `json:"maxSftpSessionsPerUser"`
}

// OperationsConfig 是后台运维与调度相关参数。
type OperationsConfig struct {
	RestartCooldownSeconds           int `json:"restartCooldownSeconds"`
	ReminderSchedulerIntervalSeconds int `json:"reminderSchedulerIntervalSeconds"`
}

type LimitsNotes struct {
	Count   int `json:"count"`
	Folders int `json:"folders"`
	Depth   int `json:"depth"`
	Direct  int `json:"direct"`
}

type LimitsBookmarks struct {
	Count  int `json:"count"`
	Groups int `json:"groups"`
	Depth  int `json:"depth"`
}

type LimitsCount struct {
	Count int `json:"count"`
}

type LimitsMusic struct {
	Tracks            int `json:"tracks"`
	Playlists         int `json:"playlists"`
	PlaylistTracks    int `json:"playlistTracks"`
	Favorites         int `json:"favorites"`
	FavoritePlaylists int `json:"favoritePlaylists"`
}

type LimitsReminders struct {
	Pending int `json:"pending"`
	Total   int `json:"total"`
}

type LimitsSSH struct {
	Hosts                 int `json:"hosts"`
	Groups                int `json:"groups"`
	GroupDepth            int `json:"groupDepth"`
	QuickGroups           int `json:"quickGroups"`
	QuickCommandsPerGroup int `json:"quickCommandsPerGroup"`
	QuickCommandsTotal    int `json:"quickCommandsTotal"`
}

type LimitsFriends struct {
	Max int `json:"max"`
}

type LimitsChat struct {
	GroupMembers int `json:"groupMembers"`
	Groups       int `json:"groups"`
}

type LimitsSearch struct {
	Engines int `json:"engines"`
	History int `json:"history"`
}

type LimitsFiles struct {
	Favorites              int `json:"favorites"`
	History                int `json:"history"`
	TextFileMb             int `json:"textFileMb"`
	OfflineDownloadGb      int `json:"offlineDownloadGb"`
	ScanFiles              int `json:"scanFiles"`
	ScanErrors             int `json:"scanErrors"`
	SearchEntries          int `json:"searchEntries"`
	SearchDepth            int `json:"searchDepth"`
	SearchSnapshotTtlSec   int `json:"searchSnapshotTtlSec"`
	SearchSnapshotsPerUser int `json:"searchSnapshotsPerUser"`
	UnzipMaxFiles          int `json:"unzipMaxFiles"`
	UnzipMaxGb             int `json:"unzipMaxGb"`
	UnzipMaxRatio          int `json:"unzipMaxRatio"`
}

type LimitsShares struct {
	MaxExpireDays int `json:"maxExpireDays"`
}

type LimitsClipboard struct {
	MaxMb int `json:"maxMb"`
}

type LimitsNotifications struct {
	Max int `json:"max"`
}

type LimitsTasks struct {
	History int `json:"history"`
}

// LimitsConfig 是用户内容配额与接口限制。
type LimitsConfig struct {
	PageSize      int                 `json:"pageSize"`
	Bulk          int                 `json:"bulk"`
	Notes         LimitsNotes         `json:"notes"`
	Bookmarks     LimitsBookmarks     `json:"bookmarks"`
	Images        LimitsCount         `json:"images"`
	Wallpapers    LimitsCount         `json:"wallpapers"`
	Music         LimitsMusic         `json:"music"`
	Reminders     LimitsReminders     `json:"reminders"`
	SSH           LimitsSSH           `json:"ssh"`
	Friends       LimitsFriends       `json:"friends"`
	Chat          LimitsChat          `json:"chat"`
	Search        LimitsSearch        `json:"search"`
	Files         LimitsFiles         `json:"files"`
	Shares        LimitsShares        `json:"shares"`
	Clipboard     LimitsClipboard     `json:"clipboard"`
	Notifications LimitsNotifications `json:"notifications"`
	Tasks         LimitsTasks         `json:"tasks"`
}

// RateLimitsConfig 是接口限流（次/分钟）与并发上限。
type RateLimitsConfig struct {
	APIPerMinute              int `json:"apiPerMinute"`
	AuthPasswordlessPerMinute int `json:"authPasswordlessPerMinute"`
	AuthCaptchaPerMinute      int `json:"authCaptchaPerMinute"`
	BookmarkMetadataPerMinute int `json:"bookmarkMetadataPerMinute"`
	BookmarkIconPerMinute     int `json:"bookmarkIconPerMinute"`
	SearchIconPerMinute       int `json:"searchIconPerMinute"`
	ShareUnlockPerMinute      int `json:"shareUnlockPerMinute"`
	SSHTestPerMinute          int `json:"sshTestPerMinute"`
	ForwardTestPerMinute      int `json:"forwardTestPerMinute"`

	SubsonicAnonymousCoverPerMinute  int `json:"subsonicAnonymousCoverPerMinute"`
	SubsonicAuthenticatedPerMinute   int `json:"subsonicAuthenticatedPerMinute"`
	SubsonicPerIPPerMinute           int `json:"subsonicPerIpPerMinute"`
	SubsonicStreamConcurrency        int `json:"subsonicStreamConcurrency"`
	SubsonicStreamPerUserConcurrency int `json:"subsonicStreamPerUserConcurrency"`
	SubsonicStreamPerIPConcurrency   int `json:"subsonicStreamPerIpConcurrency"`
}

// RuntimeConfig 是 config.json 中可热改的运行参数。
type RuntimeConfig struct {
	LogLevel     string `json:"logLevel"`
	CookieSecure string `json:"cookieSecure"`
	TrustProxy   string `json:"trustProxy"`
}

// PublicAPIConfig 是对外公开只读接口配置。
type PublicAPIConfig struct {
	Enabled            bool   `json:"enabled"`
	TokenHash          string `json:"tokenHash"`
	TokenPrefix        string `json:"tokenPrefix"`
	AllowAnonymous     bool   `json:"allowAnonymous"`
	RateLimitPerMinute int    `json:"rateLimitPerMinute"`
	RandomWallpaper    bool   `json:"randomWallpaper"`
	Favicon            bool   `json:"favicon"`
}

// SecretKeysConfig 是敏感字段加密密钥环。
type SecretKeysConfig struct {
	Current string            `json:"current"`
	Keys    map[string]string `json:"keys"`
}

// FileConfig 是 config.json 的完整结构（对齐旧 ConfigFileSchema）。
type FileConfig struct {
	AllowRegister bool                `json:"allowRegister"`
	Files         FilesConfig         `json:"files"`
	Uploads       UploadsConfig       `json:"uploads"`
	Sessions      SessionsConfig      `json:"sessions"`
	Security      SecurityConfig      `json:"security"`
	Shares        SharesConfig        `json:"shares"`
	Logs          LogsConfig          `json:"logs"`
	Notifications NotificationsConfig `json:"notifications"`
	Limits        LimitsConfig        `json:"limits"`
	RateLimits    RateLimitsConfig    `json:"rateLimits"`
	Retention     RetentionConfig     `json:"retention"`
	Bookmarks     BookmarksConfig     `json:"bookmarks"`
	Chat          ChatConfig          `json:"chat"`
	SSH           SSHConfig           `json:"ssh"`
	Operations    OperationsConfig    `json:"operations"`
	Runtime       RuntimeConfig       `json:"runtime"`
	CustomHead    string              `json:"customHead"`
	CustomBody    string              `json:"customBody"`
	PublicAPI     PublicAPIConfig     `json:"publicApi"`
	SecretKeys    SecretKeysConfig    `json:"secretKeys"`
}

func defaultLimits() LimitsConfig {
	return LimitsConfig{
		PageSize:   200,
		Bulk:       5000,
		Notes:      LimitsNotes{Count: 10000, Folders: 1000, Depth: 8, Direct: 1000},
		Bookmarks:  LimitsBookmarks{Count: 20000, Groups: 1000, Depth: 8},
		Images:     LimitsCount{Count: 10000},
		Wallpapers: LimitsCount{Count: 10000},
		Music: LimitsMusic{
			Tracks: 10000, Playlists: 500, PlaylistTracks: 2000, Favorites: 2000, FavoritePlaylists: 2000,
		},
		Reminders: LimitsReminders{Pending: 5000, Total: 20000},
		SSH: LimitsSSH{
			Hosts: 1000, Groups: 200, GroupDepth: 4, QuickGroups: 100,
			QuickCommandsPerGroup: 200, QuickCommandsTotal: 2000,
		},
		Friends: LimitsFriends{Max: 5000},
		Chat:    LimitsChat{GroupMembers: 200, Groups: 0},
		Search:  LimitsSearch{Engines: 20, History: 100},
		Files: LimitsFiles{
			Favorites: 200, History: 100, TextFileMb: 10, OfflineDownloadGb: 10,
			ScanFiles: 5000, ScanErrors: 12, SearchEntries: 200000, SearchDepth: 0,
			SearchSnapshotTtlSec: 300, SearchSnapshotsPerUser: 4,
			UnzipMaxFiles: 20000, UnzipMaxGb: 20, UnzipMaxRatio: 200,
		},
		Shares:        LimitsShares{MaxExpireDays: 365},
		Clipboard:     LimitsClipboard{MaxMb: 2},
		Notifications: LimitsNotifications{Max: 1000},
		Tasks:         LimitsTasks{History: 100},
	}
}

func defaultRateLimits() RateLimitsConfig {
	return RateLimitsConfig{
		APIPerMinute:              600,
		AuthPasswordlessPerMinute: 20,
		AuthCaptchaPerMinute:      30,
		BookmarkMetadataPerMinute: 20,
		BookmarkIconPerMinute:     60,
		SearchIconPerMinute:       20,
		ShareUnlockPerMinute:      10,
		SSHTestPerMinute:          5,
		ForwardTestPerMinute:      5,

		SubsonicAnonymousCoverPerMinute:  120,
		SubsonicAuthenticatedPerMinute:   600,
		SubsonicPerIPPerMinute:           600,
		SubsonicStreamConcurrency:        32,
		SubsonicStreamPerUserConcurrency: 6,
		SubsonicStreamPerIPConcurrency:   6,
	}
}

func randomSecret() string {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(key)
}

// DefaultFileConfig 根据环境变量生成默认配置。
func DefaultFileConfig(env Env) FileConfig {
	return FileConfig{
		AllowRegister: false,
		Files: FilesConfig{
			AllowConfigDir:                false,
			RevisionMaxCount:              20,
			RevisionMaxFileMb:             100,
			RevisionMaxUserMb:             500,
			OfflineDownloadTimeoutSeconds: 20,
		},
		Uploads: UploadsConfig{
			FileManager:  10 * GB,
			ChatImage:    20 * MB,
			ChatVoice:    10 * MB,
			ChatFile:     10 * GB,
			ImageHost:    20 * MB,
			Wallpaper:    20 * MB,
			Avatar:       5 * MB,
			Music:        50 * MB,
			MusicCover:   5 * MB,
			MusicVideo:   200 * MB,
			MaxFileSize:  10 * GB,
			ChunkMinSize: 4 * MB,
			ChunkMaxSize: 50 * MB,

			MaxSessionsPerUser:      20,
			MaxStagingBytesPerUser:  20 * GB,
			MaxStagingBytesTotal:    100 * GB,
			MinFreeDiskBytes:        5 * GB,
			MaxSessionLifetimeHours: 24,
		},
		Sessions: SessionsConfig{TTLDays: 7, MaxPerUser: 100, MaxLifetimeDays: 60, TokenMaxPerUser: 50},
		Security: SecurityConfig{
			LoginWindowMinutes:          30,
			LoginMaxAttempts:            30,
			LoginCaptchaEnabled:         true,
			LoginCaptchaThreshold:       5,
			LoginCaptchaWindowMinutes:   15,
			LoginCaptchaDurationMinutes: 30,
			CaptchaTtlSeconds:           120,
		},
		Shares: SharesConfig{MonthlyLimit: 100},
		Logs:   LogsConfig{RetentionDays: 14, MaxFileMb: 10},
		Notifications: NotificationsConfig{
			ForwardRetries:        1,
			ForwardTimeoutSeconds: 10,
			ChatQuietMs:           1000,
			ChatMaxWaitMs:         10000,
			MaxActive:             20,
			MaxActivePerUser:      3,
		},
		Limits:     defaultLimits(),
		RateLimits: defaultRateLimits(),
		Retention: RetentionConfig{
			LibraryTrashDays:        7,
			FileTrashOrphanDays:     7,
			DraftOrphanGraceMinutes: 60,
			StaleUploadDays:         7,
			RevokedShareDays:        30,
		},
		Bookmarks: BookmarksConfig{
			MetadataTimeoutMs:       9000,
			IconTimeoutMs:           6000,
			MaxPageKb:               1024,
			MaxIconKb:               512,
			IconCacheSuccessMinutes: 30,
			IconCacheFailureMinutes: 60,
			FaviconCacheDays:        7,
		},
		Chat: ChatConfig{
			FriendRequestTtlDays:        30,
			FriendRequestRetentionDays:  90,
			NudgeCooldownSeconds:        30,
			PresenceOfflineDelaySeconds: 15,
		},
		SSH: SSHConfig{
			ConnectTimeoutSeconds:            9,
			TestTimeoutSeconds:               12,
			KeepaliveIntervalSeconds:         15,
			KeepaliveTimeoutSeconds:          10,
			TerminalHeartbeatIntervalSeconds: 25,
			TerminalHeartbeatTimeoutSeconds:  100,
			SFTPIdleTimeoutMinutes:           30,
			MaxTerminalSessionsPerUser:       20,
			MaxSFTPSessionsPerUser:           4,
		},
		Operations: OperationsConfig{
			RestartCooldownSeconds:           30,
			ReminderSchedulerIntervalSeconds: 30,
		},
		Runtime: RuntimeConfig{
			LogLevel:     env.LogLevel,
			CookieSecure: env.CookieSecure,
			TrustProxy:   env.TrustProxy,
		},
		CustomHead: "",
		CustomBody: "",
		PublicAPI: PublicAPIConfig{
			Enabled: false, TokenHash: "", TokenPrefix: "", AllowAnonymous: false,
			RateLimitPerMinute: 60, RandomWallpaper: true, Favicon: true,
		},
		SecretKeys: SecretKeysConfig{
			Current: "default",
			Keys:    map[string]string{"default": randomSecret()},
		},
	}
}

func inRange(name string, v, min, max int) error {
	if v < min || v > max {
		return fmt.Errorf("%s 必须在 %d-%d 之间", name, min, max)
	}
	return nil
}

func inRange64(name string, v, min, max int64) error {
	if v < min || v > max {
		return fmt.Errorf("%s 必须在 %d-%d 之间", name, min, max)
	}
	return nil
}

// clampLegacyLimits 兼容旧配置：部分整表拉取的配额上限后来越收越紧，
// 加载时把超出新上限的旧值压到上限，避免升级后因校验失败无法启动。
func clampLegacyLimits(c *FileConfig) {
	clamp := func(v *int, max int) {
		if *v > max {
			*v = max
		}
	}
	clamp(&c.Limits.Notes.Folders, 2000)
	clamp(&c.Limits.Bookmarks.Groups, 2000)
	clamp(&c.Limits.Search.Engines, 200)
	clamp(&c.Limits.Search.History, 1000)
	clamp(&c.Limits.Files.Favorites, 1000)
	clamp(&c.Limits.Files.History, 1000)
	clamp(&c.Limits.SSH.Hosts, 2000)
	clamp(&c.Limits.SSH.Groups, 500)
	clamp(&c.Limits.SSH.QuickGroups, 200)
	clamp(&c.Limits.SSH.QuickCommandsPerGroup, 500)
	clamp(&c.Limits.SSH.QuickCommandsTotal, 5000)
	clamp(&c.Limits.Chat.GroupMembers, 1000)
	clamp(&c.Limits.Tasks.History, 1000)
	clamp(&c.Limits.Music.PlaylistTracks, 5000)
}

// Validate 校验配置合法性（对齐旧 ConfigFileSchema 的范围约束）。
func (c FileConfig) Validate() error {
	for name, v := range map[string]int64{
		"uploads.fileManager": c.Uploads.FileManager,
		"uploads.chatImage":   c.Uploads.ChatImage,
		"uploads.chatVoice":   c.Uploads.ChatVoice,
		"uploads.chatFile":    c.Uploads.ChatFile,
		"uploads.imageHost":   c.Uploads.ImageHost,
		"uploads.wallpaper":   c.Uploads.Wallpaper,
		"uploads.music":       c.Uploads.Music,
	} {
		if err := inRange64(name, v, 1, 100*GB); err != nil {
			return err
		}
	}
	if err := inRange64("uploads.avatar", c.Uploads.Avatar, 1, 100*MB); err != nil {
		return err
	}
	if err := inRange64("uploads.musicCover", c.Uploads.MusicCover, 1, 100*MB); err != nil {
		return err
	}
	if err := inRange64("uploads.musicVideo", c.Uploads.MusicVideo, 1, 100*GB); err != nil {
		return err
	}
	if err := inRange64("uploads.maxFileSize", c.Uploads.MaxFileSize, 1, 100*GB); err != nil {
		return err
	}
	if err := inRange64("uploads.chunkMinSize", c.Uploads.ChunkMinSize, 1*MB, 100*MB); err != nil {
		return err
	}
	if err := inRange64("uploads.chunkMaxSize", c.Uploads.ChunkMaxSize, 1*MB, 1024*MB); err != nil {
		return err
	}
	if c.Uploads.ChunkMaxSize < c.Uploads.ChunkMinSize {
		return errors.New("uploads.chunkMaxSize 不能小于 uploads.chunkMinSize")
	}
	if c.Uploads.MaxFileSize < c.Uploads.ChunkMaxSize {
		return errors.New("uploads.maxFileSize 不能小于 uploads.chunkMaxSize")
	}
	if err := inRange("uploads.maxSessionsPerUser", c.Uploads.MaxSessionsPerUser, 1, 1000); err != nil {
		return err
	}
	if err := inRange64("uploads.maxStagingBytesPerUser", c.Uploads.MaxStagingBytesPerUser, 1*MB, 100*GB); err != nil {
		return err
	}
	if err := inRange64("uploads.maxStagingBytesTotal", c.Uploads.MaxStagingBytesTotal, 1*MB, 1024*GB); err != nil {
		return err
	}
	if c.Uploads.MaxStagingBytesTotal < c.Uploads.MaxStagingBytesPerUser {
		return errors.New("uploads.maxStagingBytesTotal 不能小于 uploads.maxStagingBytesPerUser")
	}
	if err := inRange64("uploads.minFreeDiskBytes", c.Uploads.MinFreeDiskBytes, 0, 1024*GB); err != nil {
		return err
	}
	if err := inRange("uploads.maxSessionLifetimeHours", c.Uploads.MaxSessionLifetimeHours, 1, 720); err != nil {
		return err
	}
	if err := inRange("files.revisionMaxCount", c.Files.RevisionMaxCount, 1, 1000); err != nil {
		return err
	}
	if err := inRange("files.revisionMaxFileMb", c.Files.RevisionMaxFileMb, 1, 102400); err != nil {
		return err
	}
	if err := inRange("files.revisionMaxUserMb", c.Files.RevisionMaxUserMb, 1, 102400); err != nil {
		return err
	}
	if c.Files.RevisionMaxUserMb < c.Files.RevisionMaxFileMb {
		return errors.New("files.revisionMaxUserMb 不能小于 files.revisionMaxFileMb")
	}
	if err := inRange("files.offlineDownloadTimeoutSeconds", c.Files.OfflineDownloadTimeoutSeconds, 5, 600); err != nil {
		return err
	}
	for name, pair := range map[string][3]int{
		"sessions.ttlDays":                            {c.Sessions.TTLDays, 1, 365},
		"sessions.maxPerUser":                         {c.Sessions.MaxPerUser, 1, 1000},
		"sessions.maxLifetimeDays":                    {c.Sessions.MaxLifetimeDays, 1, 365},
		"sessions.tokenMaxPerUser":                    {c.Sessions.TokenMaxPerUser, 1, 1000},
		"security.loginWindowMinutes":                 {c.Security.LoginWindowMinutes, 1, 1440},
		"security.loginMaxAttempts":                   {c.Security.LoginMaxAttempts, 1, 1000},
		"security.loginCaptchaThreshold":              {c.Security.LoginCaptchaThreshold, 1, 100},
		"security.loginCaptchaWindowMinutes":          {c.Security.LoginCaptchaWindowMinutes, 1, 1440},
		"security.loginCaptchaDurationMinutes":        {c.Security.LoginCaptchaDurationMinutes, 1, 1440},
		"security.captchaTtlSeconds":                  {c.Security.CaptchaTtlSeconds, 30, 1800},
		"shares.monthlyLimit":                         {c.Shares.MonthlyLimit, 0, 10000},
		"logs.retentionDays":                          {c.Logs.RetentionDays, 1, 365},
		"logs.maxFileMb":                              {c.Logs.MaxFileMb, 1, 1024},
		"notifications.forwardRetries":                {c.Notifications.ForwardRetries, 0, 5},
		"notifications.forwardTimeoutSeconds":         {c.Notifications.ForwardTimeoutSeconds, 1, 120},
		"notifications.chatQuietMs":                   {c.Notifications.ChatQuietMs, 100, 60000},
		"notifications.chatMaxWaitMs":                 {c.Notifications.ChatMaxWaitMs, 1000, 600000},
		"notifications.maxActive":                     {c.Notifications.MaxActive, 1, 200},
		"notifications.maxActivePerUser":              {c.Notifications.MaxActivePerUser, 1, 50},
		"limits.pageSize":                             {c.Limits.PageSize, 1, 500},
		"limits.bulk":                                 {c.Limits.Bulk, 1, 1000000},
		"limits.notes.count":                          {c.Limits.Notes.Count, 1, 1000000},
		"limits.notes.folders":                        {c.Limits.Notes.Folders, 1, 2000},
		"limits.notes.depth":                          {c.Limits.Notes.Depth, 1, 32},
		"limits.notes.direct":                         {c.Limits.Notes.Direct, 1, 100000},
		"limits.bookmarks.count":                      {c.Limits.Bookmarks.Count, 1, 1000000},
		"limits.bookmarks.groups":                     {c.Limits.Bookmarks.Groups, 1, 2000},
		"limits.bookmarks.depth":                      {c.Limits.Bookmarks.Depth, 1, 32},
		"limits.images.count":                         {c.Limits.Images.Count, 1, 1000000},
		"limits.wallpapers.count":                     {c.Limits.Wallpapers.Count, 1, 1000000},
		"limits.music.tracks":                         {c.Limits.Music.Tracks, 1, 1000000},
		"limits.music.playlists":                      {c.Limits.Music.Playlists, 1, 100000},
		"limits.music.playlistTracks":                 {c.Limits.Music.PlaylistTracks, 1, 5000},
		"limits.music.favorites":                      {c.Limits.Music.Favorites, 1, 100000},
		"limits.music.favoritePlaylists":              {c.Limits.Music.FavoritePlaylists, 1, 100000},
		"limits.reminders.pending":                    {c.Limits.Reminders.Pending, 1, 100000},
		"limits.reminders.total":                      {c.Limits.Reminders.Total, 1, 1000000},
		"limits.ssh.hosts":                            {c.Limits.SSH.Hosts, 1, 2000},
		"limits.ssh.groups":                           {c.Limits.SSH.Groups, 1, 500},
		"limits.ssh.groupDepth":                       {c.Limits.SSH.GroupDepth, 1, 32},
		"limits.ssh.quickGroups":                      {c.Limits.SSH.QuickGroups, 1, 200},
		"limits.ssh.quickCommandsPerGroup":            {c.Limits.SSH.QuickCommandsPerGroup, 1, 500},
		"limits.ssh.quickCommandsTotal":               {c.Limits.SSH.QuickCommandsTotal, 1, 5000},
		"limits.friends.max":                          {c.Limits.Friends.Max, 1, 100000},
		"limits.chat.groupMembers":                    {c.Limits.Chat.GroupMembers, 1, 1000},
		"limits.chat.groups":                          {c.Limits.Chat.Groups, 0, 100000},
		"limits.search.engines":                       {c.Limits.Search.Engines, 1, 200},
		"limits.search.history":                       {c.Limits.Search.History, 1, 1000},
		"limits.files.favorites":                      {c.Limits.Files.Favorites, 1, 1000},
		"limits.files.history":                        {c.Limits.Files.History, 1, 1000},
		"limits.files.textFileMb":                     {c.Limits.Files.TextFileMb, 1, 100},
		"limits.files.offlineDownloadGb":              {c.Limits.Files.OfflineDownloadGb, 1, 10240},
		"limits.files.scanFiles":                      {c.Limits.Files.ScanFiles, 1, 100000},
		"limits.files.scanErrors":                     {c.Limits.Files.ScanErrors, 1, 1000},
		"limits.files.searchEntries":                  {c.Limits.Files.SearchEntries, 0, 10000000},
		"limits.files.searchDepth":                    {c.Limits.Files.SearchDepth, 0, 1024},
		"limits.files.searchSnapshotTtlSec":           {c.Limits.Files.SearchSnapshotTtlSec, 30, 86400},
		"limits.files.searchSnapshotsPerUser":         {c.Limits.Files.SearchSnapshotsPerUser, 1, 32},
		"limits.files.unzipMaxFiles":                  {c.Limits.Files.UnzipMaxFiles, 1, 1000000},
		"limits.files.unzipMaxGb":                     {c.Limits.Files.UnzipMaxGb, 1, 1024},
		"limits.files.unzipMaxRatio":                  {c.Limits.Files.UnzipMaxRatio, 1, 10000},
		"limits.shares.maxExpireDays":                 {c.Limits.Shares.MaxExpireDays, 1, 3650},
		"limits.clipboard.maxMb":                      {c.Limits.Clipboard.MaxMb, 1, 100},
		"limits.notifications.max":                    {c.Limits.Notifications.Max, 1, 100000},
		"limits.tasks.history":                        {c.Limits.Tasks.History, 1, 1000},
		"retention.libraryTrashDays":                  {c.Retention.LibraryTrashDays, 1, 3650},
		"retention.fileTrashOrphanDays":               {c.Retention.FileTrashOrphanDays, 1, 3650},
		"retention.draftOrphanGraceMinutes":           {c.Retention.DraftOrphanGraceMinutes, 1, 1440},
		"retention.staleUploadDays":                   {c.Retention.StaleUploadDays, 1, 3650},
		"retention.revokedShareDays":                  {c.Retention.RevokedShareDays, 1, 3650},
		"bookmarks.metadataTimeoutMs":                 {c.Bookmarks.MetadataTimeoutMs, 500, 60000},
		"bookmarks.iconTimeoutMs":                     {c.Bookmarks.IconTimeoutMs, 500, 60000},
		"bookmarks.maxPageKb":                         {c.Bookmarks.MaxPageKb, 16, 10240},
		"bookmarks.maxIconKb":                         {c.Bookmarks.MaxIconKb, 16, 10240},
		"bookmarks.iconCacheSuccessMinutes":           {c.Bookmarks.IconCacheSuccessMinutes, 1, 1440},
		"bookmarks.iconCacheFailureMinutes":           {c.Bookmarks.IconCacheFailureMinutes, 1, 1440},
		"bookmarks.faviconCacheDays":                  {c.Bookmarks.FaviconCacheDays, 1, 365},
		"chat.friendRequestTtlDays":                   {c.Chat.FriendRequestTtlDays, 1, 365},
		"chat.friendRequestRetentionDays":             {c.Chat.FriendRequestRetentionDays, 1, 3650},
		"chat.nudgeCooldownSeconds":                   {c.Chat.NudgeCooldownSeconds, 1, 3600},
		"chat.presenceOfflineDelaySeconds":            {c.Chat.PresenceOfflineDelaySeconds, 1, 300},
		"ssh.connectTimeoutSeconds":                   {c.SSH.ConnectTimeoutSeconds, 1, 60},
		"ssh.testTimeoutSeconds":                      {c.SSH.TestTimeoutSeconds, 1, 120},
		"ssh.keepaliveIntervalSeconds":                {c.SSH.KeepaliveIntervalSeconds, 5, 300},
		"ssh.keepaliveTimeoutSeconds":                 {c.SSH.KeepaliveTimeoutSeconds, 1, 300},
		"ssh.terminalHeartbeatIntervalSeconds":        {c.SSH.TerminalHeartbeatIntervalSeconds, 5, 300},
		"ssh.terminalHeartbeatTimeoutSeconds":         {c.SSH.TerminalHeartbeatTimeoutSeconds, 10, 3600},
		"ssh.sftpIdleTimeoutMinutes":                  {c.SSH.SFTPIdleTimeoutMinutes, 1, 1440},
		"ssh.maxTerminalSessionsPerUser":              {c.SSH.MaxTerminalSessionsPerUser, 1, 100},
		"ssh.maxSftpSessionsPerUser":                  {c.SSH.MaxSFTPSessionsPerUser, 1, 20},
		"operations.restartCooldownSeconds":           {c.Operations.RestartCooldownSeconds, 1, 3600},
		"operations.reminderSchedulerIntervalSeconds": {c.Operations.ReminderSchedulerIntervalSeconds, 5, 3600},
	} {
		if err := inRange(name, pair[0], pair[1], pair[2]); err != nil {
			return err
		}
	}
	if c.Chat.FriendRequestRetentionDays < c.Chat.FriendRequestTtlDays {
		return errors.New("chat.friendRequestRetentionDays 不能小于 chat.friendRequestTtlDays")
	}
	if c.Notifications.ChatMaxWaitMs < c.Notifications.ChatQuietMs {
		return errors.New("notifications.chatMaxWaitMs 不能小于 notifications.chatQuietMs")
	}
	if c.Notifications.MaxActive < c.Notifications.MaxActivePerUser {
		return errors.New("notifications.maxActive 不能小于 notifications.maxActivePerUser")
	}
	if c.SSH.TerminalHeartbeatTimeoutSeconds <= c.SSH.TerminalHeartbeatIntervalSeconds {
		return errors.New("ssh.terminalHeartbeatTimeoutSeconds 必须大于 ssh.terminalHeartbeatIntervalSeconds")
	}
	for name, v := range map[string]int{
		"rateLimits.apiPerMinute":                     c.RateLimits.APIPerMinute,
		"rateLimits.authPasswordlessPerMinute":        c.RateLimits.AuthPasswordlessPerMinute,
		"rateLimits.authCaptchaPerMinute":             c.RateLimits.AuthCaptchaPerMinute,
		"rateLimits.bookmarkMetadataPerMinute":        c.RateLimits.BookmarkMetadataPerMinute,
		"rateLimits.bookmarkIconPerMinute":            c.RateLimits.BookmarkIconPerMinute,
		"rateLimits.searchIconPerMinute":              c.RateLimits.SearchIconPerMinute,
		"rateLimits.shareUnlockPerMinute":             c.RateLimits.ShareUnlockPerMinute,
		"rateLimits.sshTestPerMinute":                 c.RateLimits.SSHTestPerMinute,
		"rateLimits.forwardTestPerMinute":             c.RateLimits.ForwardTestPerMinute,
		"rateLimits.subsonicAnonymousCoverPerMinute":  c.RateLimits.SubsonicAnonymousCoverPerMinute,
		"rateLimits.subsonicAuthenticatedPerMinute":   c.RateLimits.SubsonicAuthenticatedPerMinute,
		"rateLimits.subsonicPerIpPerMinute":           c.RateLimits.SubsonicPerIPPerMinute,
		"rateLimits.subsonicStreamConcurrency":        c.RateLimits.SubsonicStreamConcurrency,
		"rateLimits.subsonicStreamPerUserConcurrency": c.RateLimits.SubsonicStreamPerUserConcurrency,
		"rateLimits.subsonicStreamPerIpConcurrency":   c.RateLimits.SubsonicStreamPerIPConcurrency,
	} {
		if err := inRange(name, v, 1, 100000); err != nil {
			return err
		}
	}
	if !logLevels[c.Runtime.LogLevel] {
		return fmt.Errorf("runtime.logLevel 不合法：%s", c.Runtime.LogLevel)
	}
	switch c.Runtime.CookieSecure {
	case "auto", "always", "never":
	default:
		return fmt.Errorf("runtime.cookieSecure 不合法：%s", c.Runtime.CookieSecure)
	}
	if utf8.RuneCountInString(c.Runtime.TrustProxy) > 200 {
		return errors.New("runtime.trustProxy 过长")
	}
	if utf8.RuneCountInString(c.CustomHead) > 100000 || utf8.RuneCountInString(c.CustomBody) > 100000 {
		return errors.New("自定义代码超过 100000 字符上限")
	}
	if err := inRange("publicApi.rateLimitPerMinute", c.PublicAPI.RateLimitPerMinute, 1, 6000); err != nil {
		return err
	}
	if utf8.RuneCountInString(c.PublicAPI.TokenHash) > 128 {
		return errors.New("publicApi.tokenHash 过长")
	}
	if utf8.RuneCountInString(c.PublicAPI.TokenPrefix) > 16 {
		return errors.New("publicApi.tokenPrefix 过长")
	}
	if n := utf8.RuneCountInString(c.SecretKeys.Current); n < 1 || n > 64 {
		return errors.New("secretKeys.current 长度需为 1-64")
	}
	if len(c.SecretKeys.Keys) == 0 {
		return errors.New("secretKeys.keys 不能为空")
	}
	if len(c.SecretKeys.Keys) > 10000 {
		return errors.New("secretKeys.keys 数量过多")
	}
	for id, value := range c.SecretKeys.Keys {
		if n := utf8.RuneCountInString(id); n < 1 || n > 64 {
			return fmt.Errorf("secretKeys.keys 键长度不合法：%s", id)
		}
		if n := utf8.RuneCountInString(value); n < 32 || n > 256 {
			return fmt.Errorf("secretKeys.keys.%s 长度需为 32-256", id)
		}
	}
	return nil
}

// Store 持有只读配置快照，读多写少。
type Store struct {
	path string
	env  Env
	mu   sync.Mutex
	cur  FileConfig
}

// NewStore 加载 config.json；不存在或损坏时用默认值并写回规范化结果。
func NewStore(paths Paths, env Env) (*Store, error) {
	s := &Store{path: paths.ConfigFile, env: env}
	cur, err := loadFileConfig(paths.ConfigFile, env)
	if err != nil {
		return nil, err
	}
	s.cur = cur
	if err := writeFileConfigAtomic(paths.ConfigFile, cur); err != nil {
		return nil, err
	}
	return s, nil
}

func loadFileConfig(path string, env Env) (FileConfig, error) {
	cfg := DefaultFileConfig(env)
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return cfg, fmt.Errorf("读取 config.json 失败：%w", err)
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return cfg, nil
	}
	// 损坏 JSON 直接拒绝启动，避免生成新密钥覆盖原有加密数据。
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &top); err != nil {
		return cfg, fmt.Errorf("config.json 解析失败：%w", err)
	}
	if _, ok := top["secretKeys"]; ok {
		cfg.SecretKeys = SecretKeysConfig{}
	}
	if err := json.Unmarshal([]byte(text), &cfg); err != nil {
		return cfg, fmt.Errorf("config.json 校验失败：%w", err)
	}
	if cfg.SecretKeys.Keys == nil {
		cfg.SecretKeys.Keys = map[string]string{}
	}
	clampLegacyLimits(&cfg)
	if err := cfg.Validate(); err != nil {
		return cfg, fmt.Errorf("config.json 校验失败：%w", err)
	}
	return cfg, nil
}

func writeFileConfigAtomic(path string, cfg FileConfig) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write config.json: %w", err)
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		// Windows 上权限位受限，忽略失败
		_ = err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename config.json: %w", err)
	}
	return nil
}

func cloneConfig(c FileConfig) FileConfig {
	keys := make(map[string]string, len(c.SecretKeys.Keys))
	for k, v := range c.SecretKeys.Keys {
		keys[k] = v
	}
	c.SecretKeys.Keys = keys
	return c
}

// Get 返回当前配置快照（并发安全，返回深拷贝）。
func (s *Store) Get() FileConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneConfig(s.cur)
}

// Update 应用修改、校验并原子写回 config.json。
func (s *Store) Update(fn func(*FileConfig) error) (FileConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := cloneConfig(s.cur)
	if err := fn(&next); err != nil {
		return FileConfig{}, err
	}
	if next.SecretKeys.Keys == nil {
		next.SecretKeys.Keys = map[string]string{}
	}
	if err := next.Validate(); err != nil {
		return FileConfig{}, err
	}
	if err := writeFileConfigAtomic(s.path, next); err != nil {
		return FileConfig{}, err
	}
	s.cur = next
	return cloneConfig(next), nil
}

// MustGet 便于服务层在已持有 Store 时快速读取。
func (s *Store) MustGet() FileConfig { return s.Get() }
