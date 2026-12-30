package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
	"github.com/zxecsm/haven/backend/internal/utils/token"
)

const (
	passwordlessTTLMs             int64 = 2 * 60 * 1000
	passwordlessMaxPerUser              = 3
	passwordlessMaxTotal                = 10_000
	passwordlessRequestIDAttempts       = 10
)

type pendingLogin struct {
	UserID      string // 空字符串表示占位请求（账号不存在 / 未开启免密登录等），永远不会被批准
	Username    string // 小写规范化后的用户名，用于状态轮询匹配
	RequestID   string
	MatchNumber string
	IP          string
	UserAgent   string
	CreatedAt   int64
	Seq         int64
	ExpiresAt   int64
	Status      string // pending | approved
}

type passwordlessService struct {
	state          *serverState
	mu             sync.Mutex
	pending        map[string]*pendingLogin // key 为 requestId
	seq            int64
	placeholderKey []byte
}

func newPasswordlessService(state *serverState) *passwordlessService {
	seed := token.NewRequestID() + token.NewRequestID()
	sum := sha256.Sum256([]byte(seed))
	return &passwordlessService{state: state, pending: make(map[string]*pendingLogin), placeholderKey: sum[:]}
}

func passwordlessUsernameKey(username string) string {
	return strings.ToLower(strings.TrimSpace(username))
}

func (s *passwordlessService) cleanupLocked(now int64) {
	for key, item := range s.pending {
		if item.ExpiresAt <= now {
			delete(s.pending, key)
		}
	}
}

func (s *passwordlessService) newRequestIDLocked() (string, error) {
	for attempt := 0; attempt < passwordlessRequestIDAttempts; attempt++ {
		requestID := token.NewRequestID()
		if _, exists := s.pending[requestID]; !exists {
			return requestID, nil
		}
	}
	return "", apperr.BadRequest("登录请求生成失败，请重试")
}

// placeholderRequestID 生成无状态的占位请求 ID：前 8 字节为过期时间，
// 后 8 字节为用户名与过期时间的 HMAC，长度仍为 22 位 base64url。
func (s *passwordlessService) placeholderRequestID(usernameKey string, expiresAt int64) string {
	payload := make([]byte, 16)
	binary.BigEndian.PutUint64(payload[:8], uint64(expiresAt))
	mac := hmac.New(sha256.New, s.placeholderKey)
	mac.Write([]byte(usernameKey))
	mac.Write([]byte{0})
	mac.Write(payload[:8])
	copy(payload[8:], mac.Sum(nil)[:8])
	return base64.RawURLEncoding.EncodeToString(payload)
}

func (s *passwordlessService) parsePlaceholderRequestID(usernameKey, requestID string) (int64, bool) {
	payload, err := base64.RawURLEncoding.DecodeString(requestID)
	if err != nil || len(payload) != 16 {
		return 0, false
	}
	mac := hmac.New(sha256.New, s.placeholderKey)
	mac.Write([]byte(usernameKey))
	mac.Write([]byte{0})
	mac.Write(payload[:8])
	if !hmac.Equal(payload[8:], mac.Sum(nil)[:8]) {
		return 0, false
	}
	return int64(binary.BigEndian.Uint64(payload[:8])), true
}

func passwordlessChallenge() (string, []string) {
	number := strconv.Itoa(token.RandomInt(10, 100))
	choices := []string{number}
	for len(choices) < 3 {
		candidate := strconv.Itoa(token.RandomInt(10, 100))
		duplicate := false
		for _, existing := range choices {
			if existing == candidate {
				duplicate = true
				break
			}
		}
		if !duplicate {
			choices = append(choices, candidate)
		}
	}
	for i := len(choices) - 1; i > 0; i-- {
		j := token.RandomInt(0, i+1)
		choices[i], choices[j] = choices[j], choices[i]
	}
	return number, choices
}

type passwordlessRequestResult struct {
	RequestID string `json:"requestId"`
	Number    string `json:"number"`
	ExpiresAt int64  `json:"expiresAt"`
}

type loginRequestPayload struct {
	Kind      string   `json:"kind"`
	RequestID string   `json:"requestId"`
	Choices   []string `json:"choices"`
	IP        string   `json:"ip"`
	UserAgent string   `json:"userAgent"`
	ExpiresAt int64    `json:"expiresAt"`
}

func (s *passwordlessService) request(usernameVal string, captcha *captchaAnswer, meta sessionMeta) (*passwordlessRequestResult, error) {
	if err := s.state.requireCaptcha(captcha, "AUTH_CAPTCHA_REQUIRED", "AUTH_CAPTCHA_INVALID"); err != nil {
		return nil, err
	}
	now := timeutil.NowMs()
	s.mu.Lock()
	s.cleanupLocked(now)
	s.mu.Unlock()

	row, err := s.state.db.Users.FindByUsername(context.Background(), usernameVal)
	if err != nil {
		return nil, err
	}

	now = timeutil.NowMs()
	userAgent := truncateString(meta.UserAgent, 255)
	usernameKey := passwordlessUsernameKey(usernameVal)
	realUser := row != nil && row.Status == "active" && row.AllowRemoteLogin == 1
	userID := ""
	if realUser {
		userID = row.ID
		usernameKey = passwordlessUsernameKey(row.Username)
	}
	expiresAt := now + passwordlessTTLMs
	if !realUser {
		// 占位请求不写入 pending、不占全局配额，仅返回可离线验证的占位令牌。
		number, _ := passwordlessChallenge()
		requestID := s.placeholderRequestID(usernameKey, expiresAt)
		return &passwordlessRequestResult{RequestID: requestID, Number: number, ExpiresAt: expiresAt}, nil
	}

	s.mu.Lock()
	s.cleanupLocked(now)
	// 同一设备（IP + UA）重复发起时复用已有 pending；真实账号与占位请求表现一致。
	for _, item := range s.pending {
		if item.Status != "pending" || item.UserID != userID || item.Username != usernameKey {
			continue
		}
		if item.IP != meta.IP || item.UserAgent != userAgent {
			continue
		}
		result := &passwordlessRequestResult{
			RequestID: item.RequestID,
			Number:    item.MatchNumber,
			ExpiresAt: item.ExpiresAt,
		}
		s.mu.Unlock()
		return result, nil
	}
	if realUser {
		// 达到单用户上限时淘汰最旧的 pending，避免攻击者占满名额后阻止本人发起登录。
		var oldest *pendingLogin
		activeForUser := 0
		for _, item := range s.pending {
			if item.UserID != row.ID || item.Status != "pending" {
				continue
			}
			activeForUser++
			if oldest == nil || item.Seq < oldest.Seq {
				oldest = item
			}
		}
		if activeForUser >= passwordlessMaxPerUser && oldest != nil {
			delete(s.pending, oldest.RequestID)
		}
	}
	if len(s.pending) >= passwordlessMaxTotal {
		s.mu.Unlock()
		return nil, apperr.RateLimited("登录请求过多，请稍后再试")
	}
	requestID, err := s.newRequestIDLocked()
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	number, choices := passwordlessChallenge()
	s.seq++
	s.pending[requestID] = &pendingLogin{
		UserID:      userID,
		Username:    usernameKey,
		RequestID:   requestID,
		MatchNumber: number,
		IP:          meta.IP,
		UserAgent:   userAgent,
		CreatedAt:   now,
		Seq:         s.seq,
		ExpiresAt:   expiresAt,
		Status:      "pending",
	}
	s.mu.Unlock()

	// 只有真实开启免密登录的账号才会推送审批请求，占位请求不推送。
	if realUser {
		s.state.pushToUser(row.ID, "auth", loginRequestPayload{
			Kind:      "login-request",
			RequestID: requestID,
			Choices:   choices,
			IP:        meta.IP,
			UserAgent: userAgent,
			ExpiresAt: expiresAt,
		})
	}
	return &passwordlessRequestResult{RequestID: requestID, Number: number, ExpiresAt: expiresAt}, nil
}

type passwordlessStatusResult struct {
	Status    string
	Token     string
	ExpiresAt int64
	User      *PublicUser
}

func (s *passwordlessService) status(usernameVal, requestID string) (*passwordlessStatusResult, error) {
	now := timeutil.NowMs()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupLocked(now)

	usernameKey := passwordlessUsernameKey(usernameVal)
	item := s.pending[requestID]
	if item == nil || item.Username != usernameKey {
		if exp, ok := s.parsePlaceholderRequestID(usernameKey, requestID); ok && exp > now {
			return &passwordlessStatusResult{Status: "pending"}, nil
		}
		return &passwordlessStatusResult{Status: "expired"}, nil
	}
	if item.Status == "pending" {
		return &passwordlessStatusResult{Status: "pending"}, nil
	}
	if item.Status == "denied" {
		delete(s.pending, requestID)
		return &passwordlessStatusResult{Status: "denied"}, nil
	}
	row, err := s.state.db.Users.FindByID(context.Background(), item.UserID)
	if err != nil {
		return nil, err
	}
	if row == nil || row.Status != "active" || row.AllowRemoteLogin != 1 {
		delete(s.pending, requestID)
		return &passwordlessStatusResult{Status: "expired"}, nil
	}
	meta := sessionMeta{IP: item.IP, UserAgent: item.UserAgent}
	sess, err := s.state.session.create(context.Background(), row.ID, meta)
	if err != nil {
		return nil, err
	}
	delete(s.pending, requestID)
	s.state.notifyLogin(row.ID, sess.SessionID, "passwordless", meta)
	return &passwordlessStatusResult{
		Status:    "approved",
		Token:     sess.Token,
		ExpiresAt: sess.ExpiresAt,
		User:      toPublicUser(row),
	}, nil
}

func (s *passwordlessService) approve(userID, requestID, number string) error {
	now := timeutil.NowMs()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupLocked(now)
	item := s.pending[requestID]
	if item == nil {
		return apperr.NotFound("登录请求不存在或已过期")
	}
	if item.UserID == "" || item.UserID != userID {
		return apperr.NotFound("登录请求不存在或已过期")
	}
	if item.ExpiresAt <= now {
		delete(s.pending, requestID)
		return apperr.NotFound("登录请求已过期")
	}
	if item.Status != "pending" {
		return apperr.NotFound("登录请求已处理")
	}
	if item.MatchNumber != number {
		delete(s.pending, requestID)
		return apperr.BadRequestCode("数字不匹配，本次登录请求已作废，请重新发起登录", "PASSWORDLESS_MISMATCH")
	}
	item.Status = "approved"
	return nil
}

func (s *passwordlessService) deny(userID, requestID string) {
	now := timeutil.NowMs()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupLocked(now)
	item := s.pending[requestID]
	if item == nil || item.UserID == "" || item.UserID != userID {
		return
	}
	item.Status = "denied"
}

func (s *serverState) handlePasswordlessRequest(c *gin.Context) {
	input, err := parsePasswordlessRequest(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	result, err := s.passwordless.request(input.Username, input.Captcha, s.requestMeta(c))
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

type passwordlessApprovedResponse struct {
	Status    string      `json:"status"`
	ExpiresAt int64       `json:"expiresAt"`
	User      *PublicUser `json:"user"`
}

type passwordlessPendingResponse struct {
	Status string `json:"status"`
}

func (s *serverState) handlePasswordlessStatus(c *gin.Context) {
	usernameVal, requestID, err := parsePasswordlessStatus(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	result, err := s.passwordless.status(usernameVal, requestID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if result.Status == "approved" {
		s.session.setCookie(c, result.Token)
		c.JSON(http.StatusOK, passwordlessApprovedResponse{
			Status:    "approved",
			ExpiresAt: result.ExpiresAt,
			User:      result.User,
		})
		return
	}
	c.JSON(http.StatusOK, passwordlessPendingResponse{Status: result.Status})
}

func (s *serverState) handlePasswordlessApprove(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	requestID, number, err := parsePasswordlessApprove(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if err := s.passwordless.approve(user.ID, requestID, number); err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, okResponse{OK: true})
}

func (s *serverState) handlePasswordlessDeny(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	requestID, err := parsePasswordlessDeny(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.passwordless.deny(user.ID, requestID)
	c.JSON(http.StatusOK, okResponse{OK: true})
}
