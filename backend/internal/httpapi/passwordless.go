package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
	"github.com/zxecsm/haven/backend/internal/utils/token"
)

const (
	passwordlessTTLMs             int64 = 2 * 60 * 1000
	passwordlessMaxPerUser              = 3
	passwordlessRequestIDAttempts       = 10
)

type pendingLogin struct {
	UserID      string
	Username    string
	RequestID   string
	MatchNumber string
	IP          string
	UserAgent   string
	ExpiresAt   int64
	Status      string // pending | approved
}

type passwordlessService struct {
	state   *serverState
	mu      sync.Mutex
	pending map[string]*pendingLogin
}

func newPasswordlessService(state *serverState) *passwordlessService {
	return &passwordlessService{state: state, pending: make(map[string]*pendingLogin)}
}

func passwordlessKey(userID, requestID string) string {
	return userID + ":" + requestID
}

func (s *passwordlessService) cleanupLocked(now int64) {
	for key, item := range s.pending {
		if item.ExpiresAt <= now {
			delete(s.pending, key)
		}
	}
}

func (s *passwordlessService) newRequestIDLocked(userID string) (string, error) {
	for attempt := 0; attempt < passwordlessRequestIDAttempts; attempt++ {
		requestID := token.NewRequestID()
		if _, exists := s.pending[passwordlessKey(userID, requestID)]; !exists {
			return requestID, nil
		}
	}
	return "", apperr.BadRequest("登录请求生成失败，请重试")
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

func (s *passwordlessService) request(usernameVal string, meta sessionMeta) (*passwordlessRequestResult, error) {
	now := timeutil.NowMs()
	s.mu.Lock()
	s.cleanupLocked(now)
	s.mu.Unlock()

	row, err := s.state.db.Users.FindByUsername(context.Background(), usernameVal)
	if err != nil {
		return nil, err
	}
	if row == nil || row.Status != "active" || row.AllowRemoteLogin != 1 {
		return nil, apperr.Forbidden("该账号未开启免密登录")
	}

	now = timeutil.NowMs()
	userAgent := truncateString(meta.UserAgent, 255)

	s.mu.Lock()
	s.cleanupLocked(now)
	activeForUser := 0
	for _, item := range s.pending {
		if item.UserID != row.ID {
			continue
		}
		if item.ExpiresAt <= now {
			continue
		}
		if item.Status == "pending" && item.IP == meta.IP && item.UserAgent == userAgent {
			result := &passwordlessRequestResult{
				RequestID: item.RequestID,
				Number:    item.MatchNumber,
				ExpiresAt: item.ExpiresAt,
			}
			s.mu.Unlock()
			return result, nil
		}
		activeForUser++
	}
	if activeForUser >= passwordlessMaxPerUser {
		s.mu.Unlock()
		return nil, apperr.RateLimited("等待批准的登录请求过多，请稍后再试")
	}
	requestID, err := s.newRequestIDLocked(row.ID)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	expiresAt := now + passwordlessTTLMs
	number, choices := passwordlessChallenge()
	s.pending[passwordlessKey(row.ID, requestID)] = &pendingLogin{
		UserID:      row.ID,
		Username:    row.Username,
		RequestID:   requestID,
		MatchNumber: number,
		IP:          meta.IP,
		UserAgent:   userAgent,
		ExpiresAt:   expiresAt,
		Status:      "pending",
	}
	s.mu.Unlock()

	s.state.pushToUser(row.ID, "auth", loginRequestPayload{
		Kind:      "login-request",
		RequestID: requestID,
		Choices:   choices,
		IP:        meta.IP,
		UserAgent: userAgent,
		ExpiresAt: expiresAt,
	})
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

	row, err := s.state.db.Users.FindByUsername(context.Background(), usernameVal)
	if err != nil {
		return nil, err
	}
	if row == nil || row.Status != "active" || row.AllowRemoteLogin != 1 {
		return nil, apperr.NotFound("登录请求已过期，请重新发起")
	}
	key := passwordlessKey(row.ID, requestID)
	item := s.pending[key]
	if item == nil {
		return nil, apperr.NotFound("登录请求已过期，请重新发起")
	}
	if item.Status == "pending" {
		return &passwordlessStatusResult{Status: "pending"}, nil
	}
	meta := sessionMeta{IP: item.IP, UserAgent: item.UserAgent}
	sess, err := s.state.session.create(context.Background(), row.ID, meta)
	if err != nil {
		return nil, err
	}
	delete(s.pending, key)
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
	key := passwordlessKey(userID, requestID)
	item := s.pending[key]
	if item == nil {
		return apperr.NotFound("登录请求不存在或已过期")
	}
	if item.ExpiresAt <= now {
		delete(s.pending, key)
		return apperr.NotFound("登录请求已过期")
	}
	if item.Status != "pending" {
		return apperr.NotFound("登录请求已处理")
	}
	if item.MatchNumber != number {
		delete(s.pending, key)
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
	delete(s.pending, passwordlessKey(userID, requestID))
}

func (s *serverState) handlePasswordlessRequest(c *gin.Context) {
	usernameVal, err := parsePasswordlessRequest(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	result, err := s.passwordless.request(usernameVal, s.requestMeta(c))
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
	c.JSON(http.StatusOK, passwordlessPendingResponse{Status: "pending"})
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
