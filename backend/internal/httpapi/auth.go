package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/utils/device"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/password"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
	"github.com/zxecsm/haven/backend/internal/utils/username"
)

type loginResult struct {
	User      *PublicUser
	Token     string
	ExpiresAt int64
}

type loginDeviceNotice struct {
	Browser string `json:"browser"`
	OS      string `json:"os"`
	Mobile  bool   `json:"mobile"`
	Label   string `json:"label"`
}

type loginNoticePayload struct {
	Kind      string            `json:"kind"`
	SessionID string            `json:"sessionId"`
	Method    string            `json:"method"`
	Device    loginDeviceNotice `json:"device"`
	IP        string            `json:"ip"`
	At        int64             `json:"at"`
}

func (s *serverState) notifyLogin(userID, sessionID, method string, meta sessionMeta) {
	info := device.DescribeClientDevice(meta.UserAgent)
	payload := loginNoticePayload{
		Kind:      "login",
		SessionID: sessionID,
		Method:    method,
		Device: loginDeviceNotice{
			Browser: info.Browser,
			OS:      info.OS,
			Mobile:  info.Mobile,
			Label:   info.Label,
		},
		IP: truncateString(meta.IP, 64),
		At: timeutil.NowMs(),
	}
	s.pushToUserExceptSession(userID, "auth", payload, sessionID)
}

type captchaAnswer struct {
	ID     string
	Points []captchaPoint
}

func (s *serverState) login(ctx context.Context, usernameVal, passwordVal string, code *string, captcha *captchaAnswer, meta sessionMeta) (*loginResult, error) {
	sec := s.config.Get().Security
	if s.accountGuard.required(usernameVal, sec) {
		if err := s.requireCaptcha(captcha, "AUTH_CAPTCHA_REQUIRED", "AUTH_CAPTCHA_INVALID"); err != nil {
			return nil, err
		}
	}
	row, err := s.db.Users.FindByUsername(ctx, usernameVal)
	if err != nil {
		return nil, err
	}
	if row == nil {
		// 未知用户也执行一次完整的 Argon2 校验，避免通过响应耗时枚举用户名。
		password.BurnCheck(passwordVal)
		s.accountGuard.fail(usernameVal, sec)
		return nil, apperr.New("AUTH_INVALID", "登录失败", http.StatusUnauthorized, "用户名或密码错误")
	}
	// 无论密码是否为空都执行校验（空密码必然不匹配），保持与未知用户一致的耗时。
	ok, verifyErr := password.Verify(passwordVal, row.PasswordHash)
	matched := verifyErr == nil && ok
	if !matched || row.Status != "active" {
		s.accountGuard.fail(usernameVal, sec)
		return nil, apperr.New("AUTH_INVALID", "登录失败", http.StatusUnauthorized, "用户名或密码错误")
	}
	if row.TwoFAEnabled == 1 {
		if code == nil || *code == "" {
			// 仅要求输入验证码不算凭证失败，不累计账号失败次数。
			return nil, apperr.New("AUTH_2FA_REQUIRED", "需要两步验证", http.StatusUnauthorized, "请输入两步验证码")
		}
		ok, err := s.verifySecondFactor(ctx, row.ID, row.TwoFASecret, *code, "login")
		if err != nil {
			return nil, err
		}
		if !ok {
			s.accountGuard.fail(usernameVal, sec)
			return nil, apperr.New("AUTH_2FA_INVALID", "两步验证失败", http.StatusUnauthorized, "验证码或恢复码不正确")
		}
	}
	s.accountGuard.success(usernameVal)
	sess, err := s.session.create(ctx, row.ID, meta)
	if err != nil {
		return nil, err
	}
	s.notifyLogin(row.ID, sess.SessionID, "password", meta)
	return &loginResult{User: toPublicUser(row), Token: sess.Token, ExpiresAt: sess.ExpiresAt}, nil
}

func (s *serverState) register(ctx context.Context, usernameInput, passwordVal string, captcha *captchaAnswer, meta sessionMeta) (*loginResult, error) {
	if !s.config.Get().AllowRegister {
		return nil, apperr.Forbidden("注册功能已关闭")
	}
	usernameVal := strings.TrimSpace(usernameInput)
	if !username.Valid(usernameVal) {
		return nil, apperr.BadRequest(username.Rule)
	}
	if err := s.requireCaptcha(captcha, "AUTH_CAPTCHA_REQUIRED", "AUTH_CAPTCHA_INVALID"); err != nil {
		return nil, err
	}
	exists, err := s.db.Users.FindByUsername(ctx, usernameVal)
	if err != nil {
		return nil, err
	}
	if exists != nil {
		return nil, apperr.Conflict("用户名已被占用")
	}
	hash, err := password.Hash(passwordVal)
	if err != nil {
		return nil, err
	}
	row, err := s.db.Users.Create(ctx, db.CreateUserInput{
		ID:           id.New(),
		Username:     usernameVal,
		DisplayName:  usernameVal,
		PasswordHash: hash,
		Role:         "member",
	})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return nil, apperr.Conflict("用户名已被占用")
		}
		return nil, err
	}
	sess, err := s.session.create(ctx, row.ID, meta)
	if err != nil {
		return nil, err
	}
	s.notifyLogin(row.ID, sess.SessionID, "register", meta)
	return &loginResult{User: toPublicUser(row), Token: sess.Token, ExpiresAt: sess.ExpiresAt}, nil
}

func (s *serverState) requestMeta(c *gin.Context) sessionMeta {
	return sessionMeta{
		UserAgent: c.GetHeader("User-Agent"),
		IP:        requestClientIP(c),
	}
}

func (s *serverState) handleBootstrap(c *gin.Context) {
	cfg := s.config.Get()
	c.JSON(http.StatusOK, bootstrapResponse{
		AllowRegister: cfg.AllowRegister,
		CustomHead:    cfg.CustomHead,
		CustomBody:    cfg.CustomBody,
	})
}

func (s *serverState) handleLogin(c *gin.Context) {
	input, err := parseLoginInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	result, err := s.login(c.Request.Context(), input.Username, input.Password, input.Code, input.Captcha, s.requestMeta(c))
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.session.setCookie(c, result.Token)
	c.JSON(http.StatusOK, loginResponse{User: result.User, ExpiresAt: result.ExpiresAt})
}

func (s *serverState) handleCaptcha(c *gin.Context) {
	ttlSeconds := 120
	if s.config != nil {
		ttlSeconds = positiveInt(s.config.Get().Security.CaptchaTtlSeconds, ttlSeconds)
	}
	challenge, err := s.captcha.issueWithTTL(c.Query("theme"), time.Duration(ttlSeconds)*time.Second)
	if err != nil {
		s.logger.Warn("生成验证码失败", zap.Error(err))
		abortWithError(c, apperr.New("CAPTCHA_UNAVAILABLE", "验证码不可用", http.StatusInternalServerError, "验证码生成失败，请稍后再试"))
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, challenge)
}

func (s *serverState) handleRegister(c *gin.Context) {
	input, err := parseRegisterInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	result, err := s.register(c.Request.Context(), input.Username, input.Password, input.Captcha, s.requestMeta(c))
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.session.setCookie(c, result.Token)
	c.JSON(http.StatusCreated, loginResponse{User: result.User, ExpiresAt: result.ExpiresAt})
}

func (s *serverState) handleLogout(c *gin.Context) {
	tokenValue := sessionCookieToken(c)
	if tokenValue != "" {
		if err := s.session.destroy(c.Request.Context(), tokenValue); err != nil && !errors.Is(err, context.Canceled) {
			abortWithError(c, err)
			return
		}
	}
	s.session.clearCookie(c)
	c.Status(http.StatusNoContent)
}
