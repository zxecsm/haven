package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
	"github.com/zxecsm/haven/backend/internal/utils/token"
)

const (
	apiTokenPrefix           = "hvn_"
	apiTokenDisplayPrefixLen = 12
	maxAPITokenNameLen       = 64
	maxAPITokenExpiryDays    = 3650
	apiTokenTouchIntervalMs  = 60_000
	authKindContextKey       = "haven.authKind"
	apiTokenScopesContextKey = "haven.apiTokenScopes"
	apiTokenIDContextKey     = "haven.apiTokenId"
	authKindCookie           = "cookie"
	authKindToken            = "token"
	scopeNotesRead           = "notes:read"
	scopeNotesCreate         = "notes:create"
	scopeBookmarksRead       = "bookmarks:read"
	scopeBookmarksCreate     = "bookmarks:create"
	scopeRemindersRead       = "reminders:read"
	scopeRemindersCreate     = "reminders:create"
)

var defaultAPITokenScopes = []string{
	scopeNotesRead,
	scopeNotesCreate,
	scopeBookmarksRead,
	scopeBookmarksCreate,
	scopeRemindersRead,
	scopeRemindersCreate,
}

// apiTokenRouteScopes 是访问 Token 可以调用的接口白名单：值为空表示只要求 Token 有效。
var apiTokenRouteScopes = map[string]string{
	"GET /api/users/me":            "",
	"GET /api/notes":               scopeNotesRead,
	"GET /api/notes/tree":          scopeNotesRead,
	"GET /api/notes/tree/children": scopeNotesRead,
	"GET /api/notes/tree/path/:id": scopeNotesRead,
	"GET /api/notes/stats":         scopeNotesRead,
	"POST /api/notes":              scopeNotesCreate,
	"GET /api/notes/:id":           scopeNotesRead,
	"GET /api/notebooks":           scopeNotesRead,
	"GET /api/notebooks/count":     scopeNotesRead,
	"POST /api/notebooks":          scopeNotesCreate,
	"GET /api/bookmarks/tree":      scopeBookmarksRead,
	"GET /api/bookmarks/list":      scopeBookmarksRead,
	"GET /api/bookmarks/search":    scopeBookmarksRead,
	"GET /api/bookmarks/:id":       scopeBookmarksRead,
	"POST /api/bookmarks":          scopeBookmarksCreate,
	"POST /api/bookmark-groups":    scopeBookmarksCreate,
	"GET /api/reminders":           scopeRemindersRead,
	"GET /api/reminders/summary":   scopeRemindersRead,
	"POST /api/reminders":          scopeRemindersCreate,
}

type apiTokenItem struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Prefix     string   `json:"prefix"`
	Scopes     []string `json:"scopes"`
	CreatedAt  int64    `json:"createdAt"`
	LastUsedAt int64    `json:"lastUsedAt"`
	ExpiresAt  int64    `json:"expiresAt"`
	Expired    bool     `json:"expired"`
}

type apiTokenListResponse struct {
	Items []apiTokenItem `json:"items"`
	Max   int            `json:"max"`
}

type apiTokenCreateResponse struct {
	Token string       `json:"token"`
	Item  apiTokenItem `json:"item"`
}

type resolvedAPIToken struct {
	TokenID string
	User    *PublicUser
	Scopes  []string
}

func newAPITokenValue() string {
	return apiTokenPrefix + token.NewSessionToken()
}

func apiTokenPrefixOf(value string) string {
	if len(value) <= apiTokenDisplayPrefixLen {
		return value
	}
	return value[:apiTokenDisplayPrefixLen]
}

func parseAPITokenScopes(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func toAPITokenItem(row *db.APITokenRow, now int64) apiTokenItem {
	return apiTokenItem{
		ID:         row.ID,
		Name:       row.Name,
		Prefix:     row.TokenPrefix,
		Scopes:     parseAPITokenScopes(row.Scopes),
		CreatedAt:  row.CreatedAt,
		LastUsedAt: row.LastUsedAt,
		ExpiresAt:  row.ExpiresAt,
		Expired:    row.ExpiresAt > 0 && row.ExpiresAt <= now,
	}
}

func (s *serverState) resolveAPIToken(ctx context.Context, tokenValue string) (*resolvedAPIToken, error) {
	if s.db == nil || tokenValue == "" {
		return nil, nil
	}
	row, err := s.db.APITokens.FindByTokenHash(ctx, token.HashToken(tokenValue))
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, nil
	}
	now := timeutil.NowMs()
	if row.ExpiresAt > 0 && row.ExpiresAt <= now {
		return nil, nil
	}
	userRow, err := s.db.Users.FindByID(ctx, row.UserID)
	if err != nil {
		return nil, err
	}
	if userRow == nil || userRow.Status != "active" {
		return nil, nil
	}
	if now-row.LastUsedAt > apiTokenTouchIntervalMs {
		_ = s.db.APITokens.TouchLastUsed(ctx, row.ID, now)
	}
	return &resolvedAPIToken{
		TokenID: row.ID,
		User:    toPublicUser(userRow),
		Scopes:  parseAPITokenScopes(row.Scopes),
	}, nil
}

func requestAPIToken(c *gin.Context) string {
	if c.Request == nil {
		return ""
	}
	// 公开 API 使用独立的 API Key（也允许 Authorization: Bearer），不要按登录 Token 解析。
	if strings.HasPrefix(c.Request.URL.Path, "/api/public/") {
		return ""
	}
	auth := strings.TrimSpace(c.GetHeader("Authorization"))
	if len(auth) >= 7 && strings.EqualFold(auth[:7], "Bearer ") {
		if value := strings.TrimSpace(auth[7:]); value != "" {
			return value
		}
	}
	if value := strings.TrimSpace(c.GetHeader("X-API-Token")); value != "" {
		return value
	}
	return ""
}

func authKindFrom(c *gin.Context) string {
	if v, ok := c.Get(authKindContextKey); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return authKindCookie
}

func tokenScopesFrom(c *gin.Context) []string {
	if v, ok := c.Get(apiTokenScopesContextKey); ok {
		if scopes, ok := v.([]string); ok {
			return scopes
		}
	}
	return nil
}

func tokenHasScope(c *gin.Context, scope string) bool {
	if scope == "" {
		return true
	}
	for _, s := range tokenScopesFrom(c) {
		if s == scope {
			return true
		}
	}
	return false
}

func (s *serverState) tokenPolicyMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if authKindFrom(c) != authKindToken {
			return
		}
		path := ""
		method := ""
		if c.Request != nil {
			path = c.FullPath()
			method = c.Request.Method
		}
		scope, allowed := apiTokenRouteScopes[method+" "+path]
		if !allowed {
			abortWithError(c, apperr.Forbidden("访问 Token 无权访问该接口"))
			return
		}
		if !tokenHasScope(c, scope) {
			abortWithError(c, apperr.Forbidden("访问 Token 缺少权限："+scope))
			return
		}
	}
}

func (s *serverState) listAPITokens(ctx context.Context, userID string) ([]apiTokenItem, error) {
	rows, err := s.db.APITokens.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	now := timeutil.NowMs()
	items := make([]apiTokenItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, toAPITokenItem(row, now))
	}
	return items, nil
}

func parseAPITokenCreateInput(c *gin.Context) (name string, expiresAt int64, err error) {
	obj, err := readObject(c)
	if err != nil {
		return "", 0, err
	}
	nameVal, present, err := zString(obj, "name", true)
	if err != nil {
		return "", 0, err
	}
	if !present {
		return "", 0, invalidTypeError("name", "string", nil, false)
	}
	nameVal = strings.TrimSpace(nameVal)
	if err := checkStringRange(nameVal, "name", 1, maxAPITokenNameLen, "名称不能为空", "名称不能超过 64 个字符"); err != nil {
		return "", 0, err
	}
	raw, hasExpires := obj["expiresAt"]
	if hasExpires && raw != nil {
		switch v := raw.(type) {
		case json.Number:
			n, convErr := v.Int64()
			if convErr != nil {
				return "", 0, invalidTypeError("expiresAt", "integer", raw, true)
			}
			expiresAt = n
		case float64:
			if float64(int64(v)) != v {
				return "", 0, invalidTypeError("expiresAt", "integer", raw, true)
			}
			expiresAt = int64(v)
		default:
			return "", 0, invalidTypeError("expiresAt", "integer", raw, true)
		}
		now := timeutil.NowMs()
		if expiresAt <= now {
			return "", 0, fieldError("expiresAt", "过期时间必须晚于当前时间")
		}
		if expiresAt > now+int64(maxAPITokenExpiryDays)*dayMs {
			return "", 0, fieldError("expiresAt", "过期时间最多可设置为 10 年后")
		}
	}
	return nameVal, expiresAt, nil
}

func (s *serverState) apiTokenLimit() int {
	limit := s.config.Get().Sessions.TokenMaxPerUser
	if limit <= 0 {
		return 50
	}
	return limit
}

func (s *serverState) createAPIToken(ctx context.Context, userID, name string, expiresAt int64) (*apiTokenCreateResponse, error) {
	count, err := s.db.APITokens.CountByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	limit := s.apiTokenLimit()
	if count >= int64(limit) {
		return nil, apperr.New("TOKEN_LIMIT", "访问 Token 数量已达上限", http.StatusConflict,
			fmt.Sprintf("每个账号最多创建 %d 个访问 Token，请先撤销不再使用的 Token", limit))
	}
	value := newAPITokenValue()
	row := &db.APITokenRow{
		ID:          id.New(),
		UserID:      userID,
		Name:        name,
		TokenHash:   token.HashToken(value),
		TokenPrefix: apiTokenPrefixOf(value),
		Scopes:      strings.Join(defaultAPITokenScopes, ","),
		CreatedAt:   timeutil.NowMs(),
		ExpiresAt:   expiresAt,
	}
	if err := s.db.APITokens.Insert(ctx, db.CreateAPITokenInput{
		ID:          row.ID,
		UserID:      row.UserID,
		Name:        row.Name,
		TokenHash:   row.TokenHash,
		TokenPrefix: row.TokenPrefix,
		Scopes:      row.Scopes,
		ExpiresAt:   row.ExpiresAt,
	}); err != nil {
		return nil, err
	}
	return &apiTokenCreateResponse{Token: value, Item: toAPITokenItem(row, row.CreatedAt)}, nil
}

func (s *serverState) handleListAPITokens(c *gin.Context) {
	user := currentUserFrom(c)
	items, err := s.listAPITokens(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, apiTokenListResponse{Items: items, Max: s.apiTokenLimit()})
}

func (s *serverState) handleCreateAPIToken(c *gin.Context) {
	name, expiresAt, err := parseAPITokenCreateInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.createAPIToken(c.Request.Context(), user.ID, name, expiresAt)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusCreated, result)
}

func (s *serverState) handleRevokeAPIToken(c *gin.Context) {
	param := c.Param("id")
	if !id.IsUlid(param) {
		abortWithError(c, fieldError("", "Token 标识不正确"))
		return
	}
	user := currentUserFrom(c)
	row, err := s.db.APITokens.FindOwned(c.Request.Context(), user.ID, param)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if row == nil {
		abortWithError(c, apperr.NotFound("访问 Token 不存在"))
		return
	}
	if _, err := s.db.APITokens.DeleteOwned(c.Request.Context(), user.ID, param); err != nil {
		abortWithError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *serverState) handleRevokeAPITokensBatch(c *gin.Context) {
	ids, err := parseSessionIDs(c, s.config.Get().Limits.Bulk)
	if err != nil {
		abortWithError(c, err)
		return
	}
	seen := make(map[string]bool, len(ids))
	unique := make([]string, 0, len(ids))
	for _, value := range ids {
		if seen[value] {
			continue
		}
		seen[value] = true
		unique = append(unique, value)
	}
	user := currentUserFrom(c)
	var revoked int64
	err = s.db.WithTx(c.Request.Context(), func(tx *sql.Tx) error {
		for _, value := range unique {
			res, execErr := tx.ExecContext(c.Request.Context(),
				"DELETE FROM api_token WHERE user_id = ? AND id = ?", user.ID, value)
			if execErr != nil {
				return execErr
			}
			n, _ := res.RowsAffected()
			revoked += n
		}
		return nil
	})
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, revokedResponse{Revoked: int(revoked)})
}

func (s *serverState) handleRevokeAllAPITokens(c *gin.Context) {
	user := currentUserFrom(c)
	revoked, err := s.db.APITokens.DeleteByUser(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, revokedResponse{Revoked: int(revoked)})
}
