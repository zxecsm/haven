// Package config 集中管理运行环境变量、config.json 与全部数据路径。
//
// 单根目录原则：所有应用状态都在 $HAVEN_DATA_DIR 下，内部数据收敛于
// $HAVEN_DATA_DIR/.haven/，该目录受文件 API 保护。
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
)

// HiddenDirName 是数据根下的唯一保留目录名，文件 API 禁止访问。
const HiddenDirName = ".haven"

// Env 是从进程环境变量解析出的启动配置。
type Env struct {
	Host          string
	Port          int
	DataDir       string
	PublicDir     string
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

// LoadEnv 读取环境变量，语义对齐 README 与旧 server/src/config/env.ts。
func LoadEnv() Env {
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
		dataDir = "/data"
	}
	if abs, err := filepath.Abs(dataDir); err == nil {
		dataDir = abs
	}

	publicDir := strings.TrimSpace(os.Getenv("HAVEN_PUBLIC_DIR"))
	if publicDir != "" {
		if abs, err := filepath.Abs(publicDir); err == nil {
			publicDir = abs
		}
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
		PublicDir:     publicDir,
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
	DataDir         string
	HiddenDir       string
	DBDir           string
	DBFile          string
	ConfigFile      string
	SecretsDir      string
	MasterKeyFile   string
	UploadsDir      string
	TmpDir          string
	LibraryDir      string
	BlobsDir        string
	UsersDir        string
	TrashDir        string
	TrashLibraryDir string
	TrashFilesDir   string
	CacheDir        string
	ThumbnailsDir   string
	LogsDir         string
}

// NewPaths 基于数据根目录推导全部路径。
func NewPaths(dataDir string) Paths {
	hidden := filepath.Join(dataDir, HiddenDirName)
	return Paths{
		DataDir:         dataDir,
		HiddenDir:       hidden,
		DBDir:           filepath.Join(hidden, "db"),
		DBFile:          filepath.Join(hidden, "db", "haven.db"),
		ConfigFile:      filepath.Join(hidden, "config.json"),
		SecretsDir:      filepath.Join(hidden, "secrets"),
		MasterKeyFile:   filepath.Join(hidden, "secrets", "master.key"),
		UploadsDir:      filepath.Join(hidden, "uploads"),
		TmpDir:          filepath.Join(hidden, "tmp"),
		LibraryDir:      filepath.Join(hidden, "library"),
		BlobsDir:        filepath.Join(hidden, "library", "blobs"),
		UsersDir:        filepath.Join(hidden, "users"),
		TrashDir:        filepath.Join(hidden, "trash"),
		TrashLibraryDir: filepath.Join(hidden, "trash", "library"),
		TrashFilesDir:   filepath.Join(hidden, "trash", "files"),
		CacheDir:        filepath.Join(hidden, "cache"),
		ThumbnailsDir:   filepath.Join(hidden, "cache", "thumbnails"),
		LogsDir:         filepath.Join(hidden, "logs"),
	}
}

// Ensure 创建数据根与内部目录，权限遵循 .haven 0700、子目录 0750。
func (p Paths) Ensure() error {
	dirs := []struct {
		path string
		perm os.FileMode
	}{
		{p.DataDir, 0o750},
		{p.HiddenDir, 0o700},
		{p.DBDir, 0o700},
		{p.SecretsDir, 0o700},
		{p.UploadsDir, 0o700},
		{p.TmpDir, 0o700},
		{p.LibraryDir, 0o700},
		{p.BlobsDir, 0o700},
		{p.UsersDir, 0o700},
		{p.TrashDir, 0o700},
		{p.TrashLibraryDir, 0o700},
		{p.TrashFilesDir, 0o700},
		{p.CacheDir, 0o700},
		{p.ThumbnailsDir, 0o700},
		{p.LogsDir, 0o700},
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d.path, d.perm); err != nil {
			return fmt.Errorf("create directory %s: %w", d.path, err)
		}
	}
	return nil
}

// RuntimeConfig 是 config.json 中可热改的运行参数。
type RuntimeConfig struct {
	LogLevel     string `json:"logLevel"`
	CookieSecure string `json:"cookieSecure"`
	TrustProxy   string `json:"trustProxy"`
	AllowRestart bool   `json:"allowRestart"`
}

// FileConfig 是 config.json 的结构。阶段 0 仅包含登录页与运行参数，
// 后续阶段在保持 JSON 字段向后兼容的前提下扩展业务配置节。
type FileConfig struct {
	AllowRegister bool          `json:"allowRegister"`
	CustomHead    string        `json:"customHead"`
	CustomBody    string        `json:"customBody"`
	Runtime       RuntimeConfig `json:"runtime"`
}

// DefaultFileConfig 根据环境变量生成默认配置。
func DefaultFileConfig(env Env) FileConfig {
	return FileConfig{
		AllowRegister: false,
		CustomHead:    "",
		CustomBody:    "",
		Runtime: RuntimeConfig{
			LogLevel:     env.LogLevel,
			CookieSecure: env.CookieSecure,
			TrustProxy:   env.TrustProxy,
			AllowRestart: env.AllowRestart,
		},
	}
}

func normalizeFileConfig(c *FileConfig) {
	if !logLevels[c.Runtime.LogLevel] {
		c.Runtime.LogLevel = "info"
	}
	switch c.Runtime.CookieSecure {
	case "auto", "always", "never":
	default:
		c.Runtime.CookieSecure = "auto"
	}
	if strings.TrimSpace(c.Runtime.TrustProxy) == "" {
		c.Runtime.TrustProxy = "off"
	}
	if len(c.CustomHead) > 100_000 {
		c.CustomHead = c.CustomHead[:100_000]
	}
	if len(c.CustomBody) > 100_000 {
		c.CustomBody = c.CustomBody[:100_000]
	}
}

// Validate 校验配置合法性。
func (c FileConfig) Validate() error {
	if !logLevels[c.Runtime.LogLevel] {
		return fmt.Errorf("runtime.logLevel 不合法：%s", c.Runtime.LogLevel)
	}
	switch c.Runtime.CookieSecure {
	case "auto", "always", "never":
	default:
		return fmt.Errorf("runtime.cookieSecure 不合法：%s", c.Runtime.CookieSecure)
	}
	if len(c.CustomHead) > 100_000 || len(c.CustomBody) > 100_000 {
		return errors.New("自定义代码超过 100000 字节上限")
	}
	return nil
}

// Store 持有只读配置快照，读多写少。
type Store struct {
	path string
	env  Env
	cur  atomic.Value // FileConfig
}

// NewStore 加载 config.json；不存在或损坏时用默认值并写回一份。
func NewStore(paths Paths, env Env) (*Store, error) {
	s := &Store{path: paths.ConfigFile, env: env}
	cur, err := loadFileConfig(paths.ConfigFile, env)
	if err != nil {
		return nil, err
	}
	s.cur.Store(cur)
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
		return cfg, fmt.Errorf("read config.json: %w", err)
	}
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return cfg, fmt.Errorf("config.json 解析失败：%w", err)
		}
	}
	if err := cfg.Validate(); err != nil {
		return cfg, fmt.Errorf("config.json 校验失败：%w", err)
	}
	normalizeFileConfig(&cfg)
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
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename config.json: %w", err)
	}
	return nil
}

// Get 返回当前配置快照（并发安全，调用方不得修改返回结构内的可变引用；
// FileConfig 全部为值类型/字符串，此处直接返回值）。
func (s *Store) Get() FileConfig {
	return s.cur.Load().(FileConfig)
}

// Update 合并修改、校验并原子写回 config.json。
func (s *Store) Update(fn func(*FileConfig)) (FileConfig, error) {
	next := s.Get()
	fn(&next)
	normalizeFileConfig(&next)
	if err := next.Validate(); err != nil {
		return FileConfig{}, err
	}
	if err := writeFileConfigAtomic(s.path, next); err != nil {
		return FileConfig{}, err
	}
	s.cur.Store(next)
	return next, nil
}
