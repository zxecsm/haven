package httpapi

import (
	"context"
	"database/sql"
	"encoding/base64"
	"image/color"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
	qrcode "github.com/skip2/go-qrcode"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/utils/device"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/password"
	"github.com/zxecsm/haven/backend/internal/utils/recovery"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
	"github.com/zxecsm/haven/backend/internal/utils/totp"
	"github.com/zxecsm/haven/backend/internal/utils/username"
)

func (s *serverState) me(ctx context.Context, userID string) (*PublicUser, error) {
	row, err := s.db.Users.FindByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("用户不存在")
	}
	return toPublicUser(row), nil
}

func (s *serverState) updateProfile(ctx context.Context, userID string, input *profileInput) (*PublicUser, error) {
	row, err := s.db.Users.FindByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("用户不存在")
	}
	patch := db.UserPatch{}
	if input.Username != nil {
		usernameVal := strings.TrimSpace(*input.Username)
		if !username.Valid(usernameVal) {
			return nil, apperr.BadRequest(username.Rule)
		}
		exists, err := s.db.Users.FindByUsername(ctx, usernameVal)
		if err != nil {
			return nil, err
		}
		if exists != nil && exists.ID != userID {
			return nil, apperr.Conflict("用户名已被占用")
		}
		patch.Username = &usernameVal
	}
	if input.DisplayName != nil {
		displayName := truncateString(strings.TrimSpace(*input.DisplayName), 32)
		if displayName == "" {
			return nil, apperr.BadRequest("昵称不能为空")
		}
		patch.DisplayName = &displayName
	}
	if input.Stealth != nil {
		v := *input.Stealth
		patch.Stealth = &v
	}
	if input.AllowRemoteLogin != nil {
		v := *input.AllowRemoteLogin
		patch.AllowRemoteLogin = &v
	}
	updated, err := s.db.Users.UpdateProfile(ctx, userID, patch)
	if err != nil {
		return nil, err
	}
	s.broadcastProfile(ctx, updated)
	if input.Stealth != nil || input.AllowRemoteLogin != nil {
		s.broadcastOwnSettings(updated)
	}
	return toPublicUser(updated), nil
}

func (s *serverState) changePassword(ctx context.Context, userID, sessionID, currentPassword, newPassword string) error {
	row, err := s.db.Users.FindByID(ctx, userID)
	if err != nil {
		return err
	}
	if row == nil {
		return apperr.NotFound("用户不存在")
	}
	matched, verifyErr := password.Verify(currentPassword, row.PasswordHash)
	if verifyErr != nil || !matched {
		return apperr.BadRequest("当前密码不正确")
	}
	if n := jsLength(newPassword); n < 6 || n > 128 {
		return apperr.BadRequest("新密码长度需为 6-128 位")
	}
	if newPassword == currentPassword {
		return apperr.BadRequest("新密码不能与当前密码相同")
	}
	hash, err := password.Hash(newPassword)
	if err != nil {
		return err
	}
	if err := s.db.Users.UpdatePasswordHash(ctx, userID, hash); err != nil {
		return err
	}
	if _, err := s.db.Sessions.DeleteByUserExcept(ctx, userID, sessionID); err != nil {
		return err
	}
	s.closeOtherUserConnections(userID, sessionID, "password changed")
	return nil
}

func newQRDataURL(content string) (string, error) {
	qr, err := qrcode.New(content, qrcode.Medium)
	if err != nil {
		return "", err
	}
	qr.DisableBorder = false
	qr.ForegroundColor = color.RGBA{R: 0x0a, G: 0x10, B: 0x1c, A: 0xff}
	qr.BackgroundColor = color.White
	pngBytes, err := qr.PNG(240)
	if err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes), nil
}

func (s *serverState) setupTwoFactor(ctx context.Context, userID, passwordVal string) (*twoFactorSetupResponse, error) {
	row, err := s.db.Users.FindByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("用户不存在")
	}
	if row.TwoFAEnabled == 1 {
		return nil, apperr.BadRequest("两步验证已开启，请先关闭")
	}
	matched, verifyErr := password.Verify(passwordVal, row.PasswordHash)
	if verifyErr != nil || !matched {
		return nil, apperr.BadRequest("当前密码不正确")
	}
	secret := totp.GenerateSecret()
	if _, err := s.db.Users.SetTwoFactor(ctx, userID, secret, false); err != nil {
		return nil, err
	}
	url := totp.AuthURL("Haven", row.Username, secret)
	qrDataURL, err := newQRDataURL(url)
	if err != nil {
		return nil, err
	}
	return &twoFactorSetupResponse{Secret: secret, OtpauthURL: url, QRDataURL: qrDataURL}, nil
}

// verifySecondFactor 校验 TOTP 动态码或一次性恢复码；恢复码验证通过即被消费。
func (s *serverState) verifySecondFactor(ctx context.Context, userID, secret, code, totpScope string) (bool, error) {
	if recovery.IsTOTP(code) {
		return totp.VerifyOnce(userID, secret, code, totpScope, 1), nil
	}
	if !recovery.ValidFormat(code) {
		return false, nil
	}
	return s.db.Users.ConsumeTwoFactorRecoveryCode(ctx, userID, recovery.Hash(code))
}

func (s *serverState) enableTwoFactor(ctx context.Context, userID, sessionID, code string) (*twoFactorEnableResponse, error) {
	row, err := s.db.Users.FindByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("用户不存在")
	}
	if row.TwoFAEnabled == 1 {
		return nil, apperr.BadRequest("两步验证已开启")
	}
	if row.TwoFASecret == "" {
		return nil, apperr.BadRequest("请先生成两步验证密钥")
	}
	if !totp.VerifyOnce(userID, row.TwoFASecret, code, "2fa-enable", 1) {
		return nil, apperr.BadRequest("验证码不正确")
	}
	codes, err := recovery.Generate(recovery.DefaultCodeCount)
	if err != nil {
		return nil, err
	}
	hashes := make([]string, len(codes))
	for i, c := range codes {
		hashes[i] = recovery.Hash(c)
	}
	updated, err := s.db.Users.EnableTwoFactorWithRecoveryCodes(ctx, userID, row.TwoFASecret, hashes)
	if err != nil {
		return nil, err
	}
	if _, err := s.db.Sessions.DeleteByUserExcept(ctx, userID, sessionID); err != nil {
		return nil, err
	}
	s.closeOtherUserConnections(userID, sessionID, "2fa enabled")
	s.broadcastOwnSettings(updated)
	s.logger.Warn("两步验证已开启", zap.String("userId", userID))
	return &twoFactorEnableResponse{User: toPublicUser(updated), RecoveryCodes: codes}, nil
}

func (s *serverState) disableTwoFactor(ctx context.Context, userID, sessionID, passwordVal, codeVal string) (*PublicUser, error) {
	row, err := s.db.Users.FindByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("用户不存在")
	}
	if row.TwoFAEnabled != 1 {
		return nil, apperr.BadRequest("尚未开启两步验证")
	}
	matched, verifyErr := password.Verify(passwordVal, row.PasswordHash)
	if verifyErr != nil || !matched {
		return nil, apperr.BadRequest("当前密码不正确")
	}
	ok, err := s.verifySecondFactor(ctx, userID, row.TwoFASecret, codeVal, "2fa-disable")
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, apperr.BadRequest("验证码或恢复码不正确")
	}
	updated, err := s.db.Users.SetTwoFactor(ctx, userID, "", false)
	if err != nil {
		return nil, err
	}
	if _, err := s.db.Sessions.DeleteByUserExcept(ctx, userID, sessionID); err != nil {
		return nil, err
	}
	s.closeOtherUserConnections(userID, sessionID, "2fa disabled")
	s.broadcastOwnSettings(updated)
	s.logger.Warn("两步验证已关闭", zap.String("userId", userID))
	return toPublicUser(updated), nil
}

func (s *serverState) twoFactorRecoveryCodeCount(ctx context.Context, userID string) (int, error) {
	row, err := s.db.Users.FindByID(ctx, userID)
	if err != nil {
		return 0, err
	}
	if row == nil {
		return 0, apperr.NotFound("用户不存在")
	}
	if row.TwoFAEnabled != 1 {
		return 0, apperr.BadRequest("尚未开启两步验证")
	}
	return s.db.Users.CountTwoFactorRecoveryCodes(ctx, userID)
}

func (s *serverState) regenerateTwoFactorRecoveryCodes(ctx context.Context, userID, passwordVal, codeVal string) ([]string, error) {
	row, err := s.db.Users.FindByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("用户不存在")
	}
	if row.TwoFAEnabled != 1 {
		return nil, apperr.BadRequest("尚未开启两步验证")
	}
	matched, verifyErr := password.Verify(passwordVal, row.PasswordHash)
	if verifyErr != nil || !matched {
		return nil, apperr.BadRequest("当前密码不正确")
	}
	ok, err := s.verifySecondFactor(ctx, userID, row.TwoFASecret, codeVal, "2fa-recovery-regenerate")
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, apperr.BadRequest("验证码或恢复码不正确")
	}
	codes, err := recovery.Generate(recovery.DefaultCodeCount)
	if err != nil {
		return nil, err
	}
	hashes := make([]string, len(codes))
	for i, c := range codes {
		hashes[i] = recovery.Hash(c)
	}
	if err := s.db.Users.ReplaceTwoFactorRecoveryCodes(ctx, userID, hashes); err != nil {
		return nil, err
	}
	return codes, nil
}

func (s *serverState) setAvatar(ctx context.Context, userID, avatarHash string) (*PublicUser, error) {
	updated, err := s.db.Users.UpdateAvatar(ctx, userID, avatarHash)
	if err != nil {
		return nil, err
	}
	s.broadcastProfile(ctx, updated)
	return toPublicUser(updated), nil
}

func clearUserAvatarThumbnails(dir, userID string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	prefix := userID + "-"
	dotPrefix := "." + userID + "-"
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, prefix) || strings.HasPrefix(name, dotPrefix) {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

func (s *serverState) deleteAccount(ctx context.Context, userID, passwordVal string, code *string) error {
	row, err := s.db.Users.FindByID(ctx, userID)
	if err != nil {
		return err
	}
	if row == nil {
		return apperr.NotFound("用户不存在")
	}
	matched, verifyErr := password.Verify(passwordVal, row.PasswordHash)
	if verifyErr != nil || !matched {
		return apperr.BadRequest("密码不正确")
	}
	if row.TwoFAEnabled == 1 {
		codeVal := ""
		if code != nil {
			codeVal = *code
		}
		if !totp.VerifyOnce(userID, row.TwoFASecret, codeVal, "account-delete", 1) {
			return apperr.BadRequest("两步验证码不正确")
		}
	}
	if row.IsSuperadmin == 1 {
		return apperr.BadRequest("超级管理员不能注销，请先转移身份")
	}
	if row.Role == "admin" {
		admins, err := s.db.Users.CountActiveAdmins(ctx)
		if err != nil {
			return err
		}
		if admins <= 1 {
			return apperr.BadRequest("至少需要保留一个启用状态的管理员")
		}
	}
	if _, err := s.db.Users.SetStatus(ctx, row.ID, "disabled"); err != nil {
		return err
	}
	if _, err := s.db.Sessions.DeleteByUser(ctx, row.ID); err != nil {
		return err
	}
	s.closeAllUserConnections(row.ID, "account deleted")
	clearUserUploadHashCache(row.ID)
	s.cancelUserTasksAndWait(row.ID, 3000)
	if _, err := s.db.Users.Remove(ctx, row.ID); err != nil {
		return err
	}
	if _, err := s.db.SQL.ExecContext(ctx, "DELETE FROM ssh_known_host WHERE user_id = ?", row.ID); err != nil {
		s.logger.Warn("清理注销用户 SSH 指纹失败", zap.String("userId", row.ID), zap.Error(err))
	}
	if err := s.cleanupOrphanConversationsAfterUserDelete(ctx); err != nil {
		s.logger.Warn("清理注销用户会话失败", zap.String("userId", row.ID), zap.Error(err))
	}
	removeUserDirs := []string{
		filepath.Join(s.paths.UploadsDir, row.ID),
		filepath.Join(s.paths.TrashFilesDir, row.ID),
		s.paths.UserFilesRoot(row.ID),
	}
	s.removeUserAccountFiles(row.ID, removeUserDirs)
	s.logger.Warn("用户账号已删除", zap.String("userId", row.ID), zap.String("username", row.Username))
	return nil
}

func (s *serverState) listSessions(ctx context.Context, userID, currentSessionID string) ([]sessionItem, error) {
	now := timeutil.NowMs()
	maxLifetimeDays := s.config.Get().Sessions.MaxLifetimeDays
	oldestAllowed := now - int64(maxLifetimeDays)*dayMs
	rows, err := s.db.Sessions.ListByUser(ctx, userID, now)
	if err != nil {
		return nil, err
	}
	items := make([]sessionItem, 0, len(rows))
	for _, row := range rows {
		if row.CreatedAt <= oldestAllowed {
			continue
		}
		parsed := device.DescribeClientDevice(row.UserAgent)
		items = append(items, sessionItem{
			ID:         row.ID,
			Current:    row.ID == currentSessionID,
			Browser:    parsed.Browser,
			OS:         parsed.OS,
			Device:     parsed.Label,
			Mobile:     parsed.Mobile,
			IP:         row.IP,
			CreatedAt:  row.CreatedAt,
			LastSeenAt: row.LastSeenAt,
			ExpiresAt:  row.ExpiresAt,
		})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Current != items[j].Current {
			return items[i].Current
		}
		return items[i].LastSeenAt > items[j].LastSeenAt
	})
	return items, nil
}

func (s *serverState) revokeSession(ctx context.Context, userID, sessionID string) error {
	row, err := s.db.Sessions.FindOwned(ctx, userID, sessionID)
	if err != nil {
		return err
	}
	if row == nil {
		return apperr.NotFound("登录设备不存在")
	}
	if _, err := s.db.Sessions.DeleteOwned(ctx, userID, sessionID); err != nil {
		return err
	}
	s.session.closeSession(sessionID, "session revoked")
	return nil
}

func (s *serverState) revokeManySessions(ctx context.Context, userID string, sessionIDs []string) (int, error) {
	seen := make(map[string]bool, len(sessionIDs))
	unique := make([]string, 0, len(sessionIDs))
	for _, sid := range sessionIDs {
		if seen[sid] {
			continue
		}
		seen[sid] = true
		unique = append(unique, sid)
	}
	var revoked []string
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		for _, sid := range unique {
			var found string
			err := tx.QueryRowContext(ctx, "SELECT id FROM session WHERE user_id = ? AND id = ?", userID, sid).Scan(&found)
			if err == sql.ErrNoRows {
				continue
			}
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM session WHERE user_id = ? AND id = ?", userID, sid); err != nil {
				return err
			}
			revoked = append(revoked, sid)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	for _, sid := range revoked {
		s.session.closeSession(sid, "session revoked")
	}
	return len(revoked), nil
}

func (s *serverState) revokeOtherSessions(ctx context.Context, userID, currentSessionID string) (int, error) {
	removed, err := s.db.Sessions.DeleteByUserExcept(ctx, userID, currentSessionID)
	if err != nil {
		return 0, err
	}
	s.closeOtherUserConnections(userID, currentSessionID, "session revoked")
	return int(removed), nil
}

func (s *serverState) revokeAllSessions(ctx context.Context, userID string) (int, error) {
	removed, err := s.db.Sessions.DeleteByUser(ctx, userID)
	if err != nil {
		return 0, err
	}
	s.closeAllUserConnections(userID, "sessions revoked")
	return int(removed), nil
}

func (s *serverState) handleMe(c *gin.Context) {
	user := currentUserFrom(c)
	u, err := s.me(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, u)
}

func (s *serverState) handleLimits(c *gin.Context) {
	cfg := s.config.Get()
	sshCfg := s.sshSettings()
	c.JSON(http.StatusOK, limitsResponse{
		Bulk:                                cfg.Limits.Bulk,
		ClipboardMaxMb:                      cfg.Limits.Clipboard.MaxMb,
		NotificationsMax:                    cfg.Limits.Notifications.Max,
		TasksHistory:                        cfg.Limits.Tasks.History,
		SSHHosts:                            cfg.Limits.SSH.Hosts,
		SSHGroups:                           cfg.Limits.SSH.Groups,
		SSHMaxTerminalSessionsPerUser:       sshCfg.MaxTerminalSessionsPerUser,
		SSHTerminalHeartbeatIntervalSeconds: sshCfg.TerminalHeartbeatIntervalSeconds,
		AvatarMaxBytes:                      cfg.Uploads.Avatar,
		MusicCoverMaxBytes:                  cfg.Uploads.MusicCover,
		BookmarkIconMaxBytes:                int64(s.bookmarkSettings().MaxIconKb) * 1024,
	})
}

func (s *serverState) handleUpdateProfile(c *gin.Context) {
	input, err := parseProfileInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	updated, err := s.updateProfile(c.Request.Context(), user.ID, input)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, updated)
}

func (s *serverState) handleChangePassword(c *gin.Context) {
	input, err := parsePasswordInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.changePassword(c.Request.Context(), user.ID, currentSessionIDFrom(c), input.CurrentPassword, input.NewPassword); err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, okResponse{OK: true})
}

func (s *serverState) handleDeleteAccount(c *gin.Context) {
	input, err := parseDeleteAccountInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.deleteAccount(c.Request.Context(), user.ID, input.Password, input.Code); err != nil {
		abortWithError(c, err)
		return
	}
	s.session.clearCookie(c)
	c.Status(http.StatusNoContent)
}

func (s *serverState) handleTwoFactorSetup(c *gin.Context) {
	passwordVal, err := parseTwoFactorPassword(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.setupTwoFactor(c.Request.Context(), user.ID, passwordVal)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleTwoFactorEnable(c *gin.Context) {
	code, err := parseTwoFactorCode(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.enableTwoFactor(c.Request.Context(), user.ID, currentSessionIDFrom(c), code)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleTwoFactorDisable(c *gin.Context) {
	passwordVal, codeVal, err := parseTwoFactorPasswordAndCode(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	updated, err := s.disableTwoFactor(c.Request.Context(), user.ID, currentSessionIDFrom(c), passwordVal, codeVal)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, updated)
}

func (s *serverState) handleTwoFactorRecoveryCodes(c *gin.Context) {
	user := currentUserFrom(c)
	remaining, err := s.twoFactorRecoveryCodeCount(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, twoFactorRecoveryCodesResponse{Remaining: remaining})
}

func (s *serverState) handleTwoFactorRegenerateRecoveryCodes(c *gin.Context) {
	passwordVal, codeVal, err := parseTwoFactorPasswordAndCode(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	codes, err := s.regenerateTwoFactorRecoveryCodes(c.Request.Context(), user.ID, passwordVal, codeVal)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, twoFactorRecoveryCodesRegenerateResponse{RecoveryCodes: codes})
}

func (s *serverState) handleListSessions(c *gin.Context) {
	user := currentUserFrom(c)
	items, err := s.listSessions(c.Request.Context(), user.ID, currentSessionIDFrom(c))
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, sessionsResponse{Items: items})
}

func (s *serverState) handleRevokeSessionsBatch(c *gin.Context) {
	ids, err := parseSessionIDs(c, s.config.Get().Limits.Bulk)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	revoked, err := s.revokeManySessions(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, revokedResponse{Revoked: revoked})
}

func (s *serverState) handleRevokeSessions(c *gin.Context) {
	user := currentUserFrom(c)
	values, has := c.Request.URL.Query()["exceptCurrent"]
	exceptCurrent := has && len(values) == 1 && (values[0] == "1" || values[0] == "true")
	if exceptCurrent {
		revoked, err := s.revokeOtherSessions(c.Request.Context(), user.ID, currentSessionIDFrom(c))
		if err != nil {
			abortWithError(c, err)
			return
		}
		c.JSON(http.StatusOK, revokedResponse{Revoked: revoked})
		return
	}
	revoked, err := s.revokeAllSessions(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.session.clearCookie(c)
	c.JSON(http.StatusOK, revokedResponse{Revoked: revoked})
}

func (s *serverState) handleRevokeSession(c *gin.Context) {
	param := c.Param("id")
	if !id.IsUlid(param) {
		abortWithError(c, fieldError("", "设备标识不正确"))
		return
	}
	user := currentUserFrom(c)
	if err := s.revokeSession(c.Request.Context(), user.ID, param); err != nil {
		abortWithError(c, err)
		return
	}
	if param == currentSessionIDFrom(c) {
		s.session.clearCookie(c)
	}
	c.Status(http.StatusNoContent)
}
