package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/utils/device"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/password"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
	"github.com/zxecsm/haven/backend/internal/utils/totp"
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

func (s *serverState) login(ctx context.Context, usernameVal, passwordVal string, code *string, meta sessionMeta) (*loginResult, error) {
	s.loginGuard.check(usernameVal)
	row, err := s.db.Users.FindByUsername(ctx, usernameVal)
	if err != nil {
		return nil, err
	}
	if row == nil {
		burn := passwordVal
		if burn == "" {
			burn = "invalid-password"
		}
		password.BurnCheck(burn)
		s.loginGuard.fail(usernameVal)
		return nil, apperr.New("AUTH_INVALID", "登录失败", http.StatusUnauthorized, "用户名或密码错误")
	}
	matched := false
	if passwordVal != "" {
		ok, verifyErr := password.Verify(passwordVal, row.PasswordHash)
		if verifyErr == nil {
			matched = ok
		}
	}
	if !matched || row.Status != "active" {
		s.loginGuard.fail(usernameVal)
		return nil, apperr.New("AUTH_INVALID", "登录失败", http.StatusUnauthorized, "用户名或密码错误")
	}
	if row.TwoFAEnabled == 1 {
		if code == nil || *code == "" {
			s.loginGuard.fail(usernameVal)
			return nil, apperr.New("AUTH_2FA_REQUIRED", "需要两步验证", http.StatusUnauthorized, "请输入两步验证码")
		}
		if !totp.VerifyOnce(row.ID, row.TwoFASecret, *code, "login", 1) {
			s.loginGuard.fail(usernameVal)
			return nil, apperr.New("AUTH_2FA_INVALID", "两步验证失败", http.StatusUnauthorized, "验证码不正确")
		}
	}
	s.loginGuard.success(usernameVal)
	sess, err := s.session.create(ctx, row.ID, meta)
	if err != nil {
		return nil, err
	}
	s.notifyLogin(row.ID, sess.SessionID, "password", meta)
	return &loginResult{User: toPublicUser(row), Token: sess.Token, ExpiresAt: sess.ExpiresAt}, nil
}

func (s *serverState) register(ctx context.Context, usernameInput, passwordVal string, meta sessionMeta) (*loginResult, error) {
	if !s.config.Get().AllowRegister {
		return nil, apperr.Forbidden("注册功能已关闭")
	}
	usernameVal := strings.TrimSpace(usernameInput)
	if !username.Valid(usernameVal) {
		return nil, apperr.BadRequest(username.Rule)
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
	result, err := s.login(c.Request.Context(), input.Username, input.Password, input.Code, s.requestMeta(c))
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.session.setCookie(c, result.Token)
	c.JSON(http.StatusOK, loginResponse{User: result.User, ExpiresAt: result.ExpiresAt})
}

func (s *serverState) handleRegister(c *gin.Context) {
	input, err := parseRegisterInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	result, err := s.register(c.Request.Context(), input.Username, input.Password, s.requestMeta(c))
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
