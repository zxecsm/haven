package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
	"github.com/zxecsm/haven/backend/internal/utils/token"
)

const (
	sessionCookieName         = "sid"
	userContextKey            = "haven.user"
	sessionIDContextKey       = "haven.sessionId"
	userIDContextKey          = "haven.userId"
	dayMs               int64 = 24 * 60 * 60 * 1000
)

type sessionMeta struct {
	UserAgent string
	IP        string
}

type sessionResult struct {
	Token     string
	ExpiresAt int64
	SessionID string
}

type resolvedSession struct {
	SessionID string
	User      *PublicUser
	ExpiresAt int64
	Renewed   bool
}

type sessionService struct {
	state *serverState
}

func (s *sessionService) limits() (ttlMs, maxLifetimeMs int64, maxPerUser int) {
	cfg := s.state.config.Get().Sessions
	return int64(cfg.TTLDays) * dayMs, int64(cfg.MaxLifetimeDays) * dayMs, cfg.MaxPerUser
}

func (s *sessionService) create(ctx context.Context, userID string, meta sessionMeta) (*sessionResult, error) {
	now := timeutil.NowMs()
	tokenValue := token.NewSessionToken()
	sessionID := id.New()
	ttlMs, maxLifetimeMs, maxPerUser := s.limits()
	expiresAt := now + ttlMs
	if maxExpires := now + maxLifetimeMs; maxExpires < expiresAt {
		expiresAt = maxExpires
	}
	ua := truncateString(meta.UserAgent, 255)
	ip := truncateString(meta.IP, 64)
	if err := s.state.db.Sessions.Insert(ctx, db.CreateSessionInput{
		ID:        sessionID,
		UserID:    userID,
		TokenHash: token.HashToken(tokenValue),
		ExpiresAt: expiresAt,
		UserAgent: ua,
		IP:        ip,
	}); err != nil {
		return nil, err
	}
	trimmed, err := s.state.db.Sessions.Trim(ctx, userID, maxPerUser, now)
	if err == nil {
		for _, trimmedID := range trimmed {
			s.closeSession(trimmedID, "session limit")
		}
	}
	return &sessionResult{Token: tokenValue, ExpiresAt: expiresAt, SessionID: sessionID}, nil
}

func (s *sessionService) resolve(ctx context.Context, tokenValue string) (*resolvedSession, error) {
	if s.state.db == nil || tokenValue == "" {
		return nil, nil
	}
	tokenHash := token.HashToken(tokenValue)
	session, err := s.state.db.Sessions.FindByTokenHash(ctx, tokenHash)
	if err != nil {
		return nil, err
	}
	if session == nil {
		return nil, nil
	}
	now := timeutil.NowMs()
	ttlMs, maxLifetimeMs, _ := s.limits()
	maxExpiresAt := session.CreatedAt + maxLifetimeMs
	if session.ExpiresAt <= now || maxExpiresAt <= now {
		_, _ = s.state.db.Sessions.DeleteByTokenHash(ctx, tokenHash)
		return nil, nil
	}
	row, err := s.state.db.Users.FindByID(ctx, session.UserID)
	if err != nil {
		return nil, err
	}
	if row == nil || row.Status != "active" {
		_, _ = s.state.db.Sessions.DeleteByTokenHash(ctx, tokenHash)
		return nil, nil
	}
	renewed := false
	if now-session.LastSeenAt > timeutil.TouchIntervalMs {
		newExpires := now + ttlMs
		if maxExpiresAt < newExpires {
			newExpires = maxExpiresAt
		}
		if err := s.state.db.Sessions.Touch(ctx, session.ID, now, newExpires); err != nil {
			return nil, err
		}
		renewed = true
	}
	expiresAt := session.ExpiresAt
	if maxExpiresAt < expiresAt {
		expiresAt = maxExpiresAt
	}
	return &resolvedSession{
		SessionID: session.ID,
		User:      toPublicUser(row),
		ExpiresAt: expiresAt,
		Renewed:   renewed,
	}, nil
}

func (s *sessionService) destroy(ctx context.Context, tokenValue string) error {
	if s.state.db == nil || tokenValue == "" {
		return nil
	}
	tokenHash := token.HashToken(tokenValue)
	session, err := s.state.db.Sessions.FindByTokenHash(ctx, tokenHash)
	if err != nil {
		return err
	}
	if _, err := s.state.db.Sessions.DeleteByTokenHash(ctx, tokenHash); err != nil {
		return err
	}
	if session != nil {
		s.closeSession(session.ID, "logout")
	}
	return nil
}

func (s *sessionService) purgeExpired(ctx context.Context) (int64, error) {
	if s.state.db == nil {
		return 0, nil
	}
	now := timeutil.NowMs()
	_, maxLifetimeMs, _ := s.limits()
	expired, err := s.state.db.Sessions.PurgeExpired(ctx, now)
	if err != nil {
		return 0, err
	}
	old, err := s.state.db.Sessions.PurgeOlderThan(ctx, now-maxLifetimeMs)
	if err != nil {
		return expired, err
	}
	return expired + old, nil
}

func (s *sessionService) closeSession(sessionID, reason string) {
	if s.state.deps.CloseAllSessionConnections != nil {
		s.state.deps.CloseAllSessionConnections(sessionID, reason)
	}
	s.state.closeRealtimeSession(sessionID, reason)
	s.state.closeSSHSessionConnections(sessionID, reason)
}

func (s *sessionService) cookieSecure(c *gin.Context) bool {
	mode := s.state.config.Get().Runtime.CookieSecure
	switch mode {
	case "always":
		return true
	case "never":
		return false
	default:
		return requestProtocol(c) == "https"
	}
}

func (s *sessionService) setCookie(c *gin.Context, tokenValue string) {
	cfg := s.state.config.Get()
	maxAge := cfg.Sessions.TTLDays * 24 * 60 * 60
	if maxAge <= 0 {
		maxAge = 7 * 24 * 60 * 60
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     sessionCookieName,
		Value:    tokenValue,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   s.cookieSecure(c),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *sessionService) clearCookie(c *gin.Context) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
		HttpOnly: true,
		Secure:   s.cookieSecure(c),
		SameSite: http.SameSiteLaxMode,
	})
}

func sessionCookieToken(c *gin.Context) string {
	if c.Request == nil {
		return ""
	}
	cookie, err := c.Request.Cookie(sessionCookieName)
	if err != nil || cookie == nil {
		return ""
	}
	return cookie.Value
}

func (s *sessionService) attachUser() gin.HandlerFunc {
	return func(c *gin.Context) {
		if tokenValue := requestAPIToken(c); tokenValue != "" {
			resolved, err := s.state.resolveAPIToken(c.Request.Context(), tokenValue)
			if err != nil {
				abortWithError(c, err)
				return
			}
			if resolved == nil {
				abortWithError(c, apperr.New("AUTH_REQUIRED", "需要登录", http.StatusUnauthorized, "访问 Token 无效或已过期"))
				return
			}
			c.Set(userContextKey, resolved.User)
			c.Set(userIDContextKey, resolved.User.ID)
			c.Set(authKindContextKey, authKindToken)
			c.Set(apiTokenScopesContextKey, resolved.Scopes)
			c.Set(apiTokenIDContextKey, resolved.TokenID)
			return
		}
		tokenValue := sessionCookieToken(c)
		if tokenValue == "" {
			return
		}
		resolved, err := s.resolve(c.Request.Context(), tokenValue)
		if err != nil {
			abortWithError(c, err)
			return
		}
		if resolved == nil {
			return
		}
		c.Set(userContextKey, resolved.User)
		c.Set(sessionIDContextKey, resolved.SessionID)
		c.Set(userIDContextKey, resolved.User.ID)
		if resolved.Renewed {
			s.setCookie(c, tokenValue)
		}
	}
}

func currentUserFrom(c *gin.Context) *PublicUser {
	if v, ok := c.Get(userContextKey); ok {
		if u, ok := v.(*PublicUser); ok {
			return u
		}
	}
	return nil
}

func currentSessionIDFrom(c *gin.Context) string {
	if v, ok := c.Get(sessionIDContextKey); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func isSuperadminUser(u *PublicUser) bool {
	return u != nil && u.Role == "superadmin"
}

func isAdminUser(u *PublicUser) bool {
	return u != nil && (u.Role == "admin" || u.Role == "superadmin")
}

func (s *sessionService) requireAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		if currentUserFrom(c) == nil {
			abortWithError(c, apperr.Unauthorized(""))
			return
		}
	}
}

func (s *sessionService) requireAdmin() gin.HandlerFunc {
	return func(c *gin.Context) {
		u := currentUserFrom(c)
		if u == nil {
			abortWithError(c, apperr.Unauthorized(""))
			return
		}
		if !isAdminUser(u) {
			abortWithError(c, apperr.Forbidden("只有管理员可以访问"))
			return
		}
	}
}

func (s *sessionService) requireSuperadmin() gin.HandlerFunc {
	return func(c *gin.Context) {
		u := currentUserFrom(c)
		if u == nil {
			abortWithError(c, apperr.Unauthorized(""))
			return
		}
		if !isSuperadminUser(u) {
			abortWithError(c, apperr.Forbidden("只有超级管理员可以访问"))
			return
		}
	}
}
