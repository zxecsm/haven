package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/netip"
	"regexp"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/logging"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	secretutil "github.com/zxecsm/haven/backend/internal/utils/secret"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

type adminPublicAPIConfig struct {
	Enabled            bool   `json:"enabled"`
	TokenPrefix        string `json:"tokenPrefix"`
	HasToken           bool   `json:"hasToken"`
	AllowAnonymous     bool   `json:"allowAnonymous"`
	RateLimitPerMinute int    `json:"rateLimitPerMinute"`
	RandomWallpaper    bool   `json:"randomWallpaper"`
	Favicon            bool   `json:"favicon"`
}

type adminPublicConfig struct {
	AllowRegister bool                       `json:"allowRegister"`
	Files         config.FilesConfig         `json:"files"`
	Uploads       config.UploadsConfig       `json:"uploads"`
	Sessions      config.SessionsConfig      `json:"sessions"`
	Security      config.SecurityConfig      `json:"security"`
	Shares        config.SharesConfig        `json:"shares"`
	Logs          config.LogsConfig          `json:"logs"`
	Notifications config.NotificationsConfig `json:"notifications"`
	Limits        config.LimitsConfig        `json:"limits"`
	RateLimits    config.RateLimitsConfig    `json:"rateLimits"`
	Retention     config.RetentionConfig     `json:"retention"`
	Bookmarks     config.BookmarksConfig     `json:"bookmarks"`
	Chat          config.ChatConfig          `json:"chat"`
	SSH           config.SSHConfig           `json:"ssh"`
	Operations    config.OperationsConfig    `json:"operations"`
	Runtime       config.RuntimeConfig       `json:"runtime"`
	CustomHead    string                     `json:"customHead"`
	CustomBody    string                     `json:"customBody"`
	PublicAPI     adminPublicAPIConfig       `json:"publicApi"`
	SecretKeyID   string                     `json:"secretKeyId"`
}

func buildAdminPublicConfig(cfg config.FileConfig, superadmin bool) adminPublicConfig {
	out := adminPublicConfig{
		AllowRegister: cfg.AllowRegister,
		Files:         cfg.Files,
		Uploads:       cfg.Uploads,
		Sessions:      cfg.Sessions,
		Security:      cfg.Security,
		Shares:        cfg.Shares,
		Logs:          cfg.Logs,
		Notifications: cfg.Notifications,
		Limits:        cfg.Limits,
		RateLimits:    cfg.RateLimits,
		Retention:     cfg.Retention,
		Bookmarks:     cfg.Bookmarks,
		Chat:          cfg.Chat,
		SSH:           cfg.SSH,
		Operations:    cfg.Operations,
		Runtime:       cfg.Runtime,
		CustomHead:    cfg.CustomHead,
		CustomBody:    cfg.CustomBody,
		PublicAPI: adminPublicAPIConfig{
			Enabled:            cfg.PublicAPI.Enabled,
			TokenPrefix:        cfg.PublicAPI.TokenPrefix,
			HasToken:           cfg.PublicAPI.TokenHash != "",
			AllowAnonymous:     cfg.PublicAPI.AllowAnonymous,
			RateLimitPerMinute: cfg.PublicAPI.RateLimitPerMinute,
			RandomWallpaper:    cfg.PublicAPI.RandomWallpaper,
			Favicon:            cfg.PublicAPI.Favicon,
		},
		SecretKeyID: cfg.SecretKeys.Current,
	}
	if !superadmin {
		out.CustomHead = ""
		out.CustomBody = ""
		out.Files.AllowConfigDir = false
		out.PublicAPI.Enabled = false
		out.PublicAPI.TokenPrefix = ""
		out.PublicAPI.HasToken = false
	}
	return out
}

var adminTrustProxyPreset = map[string]bool{
	"off": true, "0": true, "false": true, "no": true,
	"on": true, "true": true, "yes": true, "all": true, "proxy": true,
	"loopback": true, "linklocal": true, "uniquelocal": true,
}

func adminValidTrustProxy(value string) bool {
	normalized := strings.ToLower(strings.TrimSpace(value))
	if normalized == "" {
		return false
	}
	if adminTrustProxyPreset[normalized] {
		return true
	}
	if regexp.MustCompile(`^\d+$`).MatchString(normalized) {
		n := 0
		for _, ch := range normalized {
			n = n*10 + int(ch-'0')
			if n > 100 {
				return false
			}
		}
		return true
	}
	for _, raw := range strings.Split(normalized, ",") {
		part := strings.TrimSpace(raw)
		if part == "" {
			return false
		}
		pieces := strings.Split(part, "/")
		if len(pieces) > 2 || pieces[0] == "" {
			return false
		}
		addr, err := netip.ParseAddr(pieces[0])
		if err != nil {
			return false
		}
		if len(pieces) == 2 {
			prefix, err := netip.ParsePrefix(part)
			if err != nil {
				return false
			}
			maxBits := 32
			if addr.Is6() {
				maxBits = 128
			}
			if prefix.Bits() < 0 || prefix.Bits() > maxBits {
				return false
			}
		}
	}
	return true
}

var adminConfigKeyOrder = []string{
	"allowRegister", "files", "uploads", "sessions", "security", "shares",
	"logs", "notifications", "limits", "rateLimits", "retention", "bookmarks",
	"chat", "ssh", "operations", "runtime", "customHead", "customBody", "publicApi",
}

var adminConfigKnownKeys = func() map[string]bool {
	out := make(map[string]bool, len(adminConfigKeyOrder))
	for _, k := range adminConfigKeyOrder {
		out[k] = true
	}
	return out
}()

type adminConfigPatch struct {
	Raw  map[string]any
	Keys []string
}

func parseAdminConfigPatch(c *gin.Context) (*adminConfigPatch, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	patch := &adminConfigPatch{Raw: make(map[string]any)}
	for _, key := range adminConfigKeyOrder {
		value, present := obj[key]
		if !present {
			continue
		}
		if key == "publicApi" {
			if m, ok := value.(map[string]any); ok {
				cleaned := make(map[string]any, len(m))
				for k, v := range m {
					if k == "tokenHash" || k == "tokenPrefix" {
						continue
					}
					cleaned[k] = v
				}
				value = cleaned
			}
		}
		patch.Raw[key] = value
		patch.Keys = append(patch.Keys, key)
	}
	if len(patch.Keys) == 0 {
		return nil, fieldError("", "至少提供一个配置项")
	}
	return patch, nil
}

func adminDeepMergeMap(dst, src map[string]any) map[string]any {
	if dst == nil {
		dst = make(map[string]any)
	}
	for k, v := range src {
		if vm, ok := v.(map[string]any); ok {
			dm, _ := dst[k].(map[string]any)
			dst[k] = adminDeepMergeMap(dm, vm)
			continue
		}
		dst[k] = v
	}
	return dst
}

func decodeConfigMap(cfg config.FileConfig) (map[string]any, error) {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func mergedAdminConfig(current config.FileConfig, patch *adminConfigPatch) (config.FileConfig, error) {
	base, err := decodeConfigMap(current)
	if err != nil {
		return config.FileConfig{}, err
	}
	merged := adminDeepMergeMap(base, patch.Raw)
	// 权限与类型检查：先用标准 JSON 解码捕获字段类型错误。
	raw, err := json.Marshal(merged)
	if err != nil {
		return config.FileConfig{}, apperr.ValidationFailed("参数：配置格式不正确")
	}
	var next config.FileConfig
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&next); err != nil {
		return config.FileConfig{}, apperr.ValidationFailed("参数：配置格式不正确")
	}
	if rawRuntime, ok := patch.Raw["runtime"].(map[string]any); ok {
		if tp, present := rawRuntime["trustProxy"]; present {
			if s, ok := tp.(string); ok && !adminValidTrustProxy(s) {
				return config.FileConfig{}, fieldError("runtime.trustProxy", "Trust Proxy 配置不合法")
			}
		}
	}
	if err := next.Validate(); err != nil {
		return config.FileConfig{}, apperr.ValidationFailed("参数：" + err.Error())
	}
	return next, nil
}

func adminPatchForbiddenForAdmin(patch *adminConfigPatch) bool {
	for _, key := range patch.Keys {
		switch key {
		case "shares":
		case "runtime":
			raw := patch.Raw[key]
			m, ok := raw.(map[string]any)
			if !ok {
				return true
			}
			for k := range m {
				if k != "logLevel" {
					return true
				}
			}
		default:
			return true
		}
	}
	return false
}

func (s *serverState) registerAdminConfigRoutes(api *gin.RouterGroup) {
	s.registerAllAdminRoutes(api)
}

func (s *serverState) registerAdminConfigCore(admin *gin.RouterGroup) {
	admin.GET("/config", s.handleAdminGetConfig)
	admin.PUT("/config", s.handleAdminPutConfig)
	admin.POST("/public-api/rotate", s.handleAdminRotatePublicToken)
}

func (s *serverState) handleAdminGetConfig(c *gin.Context) {
	user := currentUserFrom(c)
	c.JSON(http.StatusOK, buildAdminPublicConfig(s.config.Get(), isSuperadminUser(user)))
}

func (s *serverState) handleAdminPutConfig(c *gin.Context) {
	user := currentUserFrom(c)
	patch, err := parseAdminConfigPatch(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	current := s.config.Get()
	if _, err := mergedAdminConfig(current, patch); err != nil {
		abortWithError(c, err)
		return
	}
	if !isSuperadminUser(user) && adminPatchForbiddenForAdmin(patch) {
		abortWithError(c, apperr.Forbidden("只有超级管理员可以修改日志、配额、限流、安全和上传配置"))
		return
	}
	saved, err := s.config.Update(func(cfg *config.FileConfig) error {
		next, err := mergedAdminConfig(*cfg, patch)
		if err != nil {
			return err
		}
		*cfg = next
		return nil
	})
	if err != nil {
		abortWithError(c, err)
		return
	}
	if s.trust != nil {
		s.trust.update(saved.Runtime.TrustProxy)
	}
	// runtime.logLevel 热更新日志级别
	if raw, ok := patch.Raw["runtime"].(map[string]any); ok {
		if _, has := raw["logLevel"]; has {
			if err := logging.SetLevel(saved.Runtime.LogLevel); err != nil {
				abortWithError(c, err)
				return
			}
		}
	}
	fields := append([]string(nil), patch.Keys...)
	sort.Strings(fields)
	s.logger.Warn("管理员更新系统配置",
		zap.String("adminId", user.ID),
		zap.Strings("fields", fields),
	)
	c.JSON(http.StatusOK, buildAdminPublicConfig(saved, isSuperadminUser(user)))
}

func (s *serverState) handleAdminRotatePublicToken(c *gin.Context) {
	if !isSuperadminUser(currentUserFrom(c)) {
		abortWithError(c, apperr.Forbidden("只有超级管理员可以访问"))
		return
	}
	generated := id.TimedTokenNow("hapi", 24)
	hash := sha256.Sum256([]byte(generated.Token))
	tokenHash := hex.EncodeToString(hash[:])
	if _, err := s.config.Update(func(cfg *config.FileConfig) error {
		cfg.PublicAPI.TokenHash = tokenHash
		cfg.PublicAPI.TokenPrefix = generated.Hint
		return nil
	}); err != nil {
		abortWithError(c, err)
		return
	}
	s.logger.Warn("管理员轮换公开接口 Key", zap.String("prefix", generated.Hint))
	c.JSON(http.StatusOK, struct {
		Token  string `json:"token"`
		Prefix string `json:"prefix"`
	}{Token: generated.Token, Prefix: generated.Hint})
}

func (s *serverState) handleAdminRotateSecretKey(c *gin.Context) {
	user := currentUserFrom(c)
	if !isSuperadminUser(user) {
		abortWithError(c, apperr.Forbidden("只有超级管理员可以访问"))
		return
	}
	ctx := c.Request.Context()
	current := s.config.Get()
	oldKeys := current.SecretKeys

	keyID := "key_" + id.TokenStamp(timeutil.NowMs()) + "_" + randomHex(4)
	secretBytes := make([]byte, 32)
	if _, err := rand.Read(secretBytes); err != nil {
		abortWithError(c, err)
		return
	}
	newSecret := base64.RawURLEncoding.EncodeToString(secretBytes)

	// 先把新 key 放进密钥环，旧数据仍可解密；失败后仍能重试
	if _, err := s.config.Update(func(cfg *config.FileConfig) error {
		keys := make(map[string]string, len(cfg.SecretKeys.Keys)+1)
		for k, v := range cfg.SecretKeys.Keys {
			keys[k] = v
		}
		keys[keyID] = newSecret
		cfg.SecretKeys.Keys = keys
		return nil
	}); err != nil {
		abortWithError(c, err)
		return
	}

	reencrypted := 0

	sshRows, err := loadSecretRows(ctx, s, "SELECT id, secret FROM ssh_host")
	if err != nil {
		abortWithError(c, err)
		return
	}
	for _, row := range sshRows {
		if row[1] == "" {
			continue
		}
		payload, err := secretutil.DecryptWith(row[1], oldKeys.Keys)
		if err != nil {
			abortWithError(c, err)
			return
		}
		next, err := secretutil.EncryptWithKey(json.RawMessage(payload), keyID, newSecret)
		if err != nil {
			abortWithError(c, err)
			return
		}
		if _, err := s.db.SQL.ExecContext(ctx, "UPDATE ssh_host SET secret = ? WHERE id = ?", next, row[0]); err != nil {
			abortWithError(c, err)
			return
		}
		reencrypted++
	}

	subsonicRows, err := loadSecretRows(ctx, s, "SELECT user_id, password_enc FROM music_subsonic_account")
	if err != nil {
		abortWithError(c, err)
		return
	}
	for _, row := range subsonicRows {
		if row[1] == "" {
			continue
		}
		payload, err := secretutil.DecryptWith(row[1], oldKeys.Keys)
		if err != nil {
			abortWithError(c, err)
			return
		}
		next, err := secretutil.EncryptWithKey(json.RawMessage(payload), keyID, newSecret)
		if err != nil {
			abortWithError(c, err)
			return
		}
		if _, err := s.db.SQL.ExecContext(ctx,
			"UPDATE music_subsonic_account SET password_enc = ?, updated_at = ? WHERE user_id = ?",
			next, timeutil.NowMs(), row[0]); err != nil {
			abortWithError(c, err)
			return
		}
		reencrypted++
	}

	saved, err := s.config.Update(func(cfg *config.FileConfig) error {
		cfg.SecretKeys = config.SecretKeysConfig{
			Current: keyID,
			Keys:    map[string]string{keyID: newSecret},
		}
		return nil
	})
	if err != nil {
		abortWithError(c, err)
		return
	}
	if saved.SecretKeys.Current != keyID {
		abortWithError(c, apperr.New("SECRET_ROTATE_FAILED", "密钥轮换失败", http.StatusInternalServerError, ""))
		return
	}
	s.logger.Warn("管理员轮换敏感字段加密密钥",
		zap.String("adminId", user.ID),
		zap.String("keyId", keyID),
		zap.Int("reencrypted", reencrypted),
	)
	c.JSON(http.StatusOK, struct {
		KeyID       string `json:"keyId"`
		Reencrypted int    `json:"reencrypted"`
	}{KeyID: keyID, Reencrypted: reencrypted})
}

func randomHex(byteLen int) string {
	buf := make([]byte, byteLen)
	if _, err := rand.Read(buf); err != nil {
		return strings.Repeat("0", byteLen*2)
	}
	return hex.EncodeToString(buf)
}

// loadSecretRows 先把结果全部读出并关闭 rows，避免单连接 SQLite 在遍历时执行 UPDATE 卡死。
func loadSecretRows(ctx context.Context, s *serverState, query string) ([][2]string, error) {
	rows, err := s.db.SQL.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var id, value string
		if err := rows.Scan(&id, &value); err != nil {
			return nil, err
		}
		out = append(out, [2]string{id, value})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
