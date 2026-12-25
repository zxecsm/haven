package httpapi

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/secret"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

type musicSubsonicStatus struct {
	Enabled     bool    `json:"enabled"`
	HasPassword bool    `json:"hasPassword"`
	Username    string  `json:"username"`
	ServerPath  string  `json:"serverPath"`
	Password    *string `json:"password,omitempty"`
}

func (s *serverState) musicSubsonicStatusFor(ctx context.Context, userID string) (*musicSubsonicStatus, error) {
	m := s.musicDB()
	var username string
	err := m.q.QueryRowContext(ctx, "SELECT username FROM user WHERE id = ?", userID).Scan(&username)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperr.NotFound("用户不存在")
	}
	if err != nil {
		return nil, err
	}
	var enabled int64
	hasPassword := true
	err = m.q.QueryRowContext(ctx,
		"SELECT enabled FROM music_subsonic_account WHERE user_id = ?", userID).Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) {
		hasPassword = false
		enabled = 0
	} else if err != nil {
		return nil, err
	}
	return &musicSubsonicStatus{
		Enabled: enabled == 1, HasPassword: hasPassword,
		Username: username, ServerPath: "/rest",
	}, nil
}

func (s *serverState) musicSubsonicRotate(ctx context.Context, userID string) (*musicSubsonicStatus, error) {
	m := s.musicDB()
	var userExists int
	err := m.q.QueryRowContext(ctx, "SELECT 1 FROM user WHERE id = ?", userID).Scan(&userExists)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperr.NotFound("用户不存在")
	}
	if err != nil {
		return nil, err
	}
	raw := make([]byte, 18)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	password := hex.EncodeToString(raw)
	cfg := s.uploadConfig()
	passwordEnc, err := secret.Encrypt(map[string]string{"password": password}, cfg.SecretKeys.Current, cfg.SecretKeys.Keys)
	if err != nil {
		return nil, err
	}
	now := timeutil.NowMs()
	_, err = m.q.ExecContext(ctx,
		`INSERT INTO music_subsonic_account (user_id, password_enc, enabled, created_at, updated_at)
		 VALUES (?, ?, 1, ?, ?)
		 ON CONFLICT (user_id) DO UPDATE SET
		   password_enc = excluded.password_enc,
		   enabled = excluded.enabled,
		   updated_at = excluded.updated_at`,
		userID, passwordEnc, now, now)
	if err != nil {
		return nil, err
	}
	status, err := s.musicSubsonicStatusFor(ctx, userID)
	if err != nil {
		return nil, err
	}
	status.Password = &password
	return status, nil
}

func (s *serverState) musicSubsonicSetEnabled(ctx context.Context, userID string, enabled bool) (*musicSubsonicStatus, error) {
	m := s.musicDB()
	var one int
	err := m.q.QueryRowContext(ctx,
		"SELECT 1 FROM music_subsonic_account WHERE user_id = ?", userID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperr.NotFound("请先生成 Subsonic 密码")
	}
	if err != nil {
		return nil, err
	}
	value := 0
	if enabled {
		value = 1
	}
	if _, err := m.q.ExecContext(ctx,
		"UPDATE music_subsonic_account SET enabled = ?, updated_at = ? WHERE user_id = ?",
		value, timeutil.NowMs(), userID); err != nil {
		return nil, err
	}
	return s.musicSubsonicStatusFor(ctx, userID)
}

func (s *serverState) musicSubsonicRemove(ctx context.Context, userID string) (*musicSubsonicStatus, error) {
	m := s.musicDB()
	if _, err := m.q.ExecContext(ctx,
		"DELETE FROM music_subsonic_account WHERE user_id = ?", userID); err != nil {
		return nil, err
	}
	return s.musicSubsonicStatusFor(ctx, userID)
}

func (s *serverState) musicHandleSubsonicStatus(c *gin.Context) {
	user := currentUserFrom(c)
	result, err := s.musicSubsonicStatusFor(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandleSubsonicRotate(c *gin.Context) {
	user := currentUserFrom(c)
	result, err := s.musicSubsonicRotate(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandleSubsonicSetEnabled(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	enabled, err := musicRequiredBool(obj, "enabled")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.musicSubsonicSetEnabled(c.Request.Context(), user.ID, enabled)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) musicHandleSubsonicRemove(c *gin.Context) {
	user := currentUserFrom(c)
	result, err := s.musicSubsonicRemove(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}
