package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/batch"
	"github.com/zxecsm/haven/backend/internal/utils/cursor"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/password"
	usernameutil "github.com/zxecsm/haven/backend/internal/utils/username"
)

type adminUserItem struct {
	ID               string `json:"id"`
	Username         string `json:"username"`
	DisplayName      string `json:"displayName"`
	Role             string `json:"role"`
	Avatar           string `json:"avatar"`
	TwoFactorEnabled bool   `json:"twoFactorEnabled"`
	Status           string `json:"status"`
	SessionCount     int64  `json:"sessionCount"`
	LastSeenAt       *int64 `json:"lastSeenAt"`
	Online           bool   `json:"online"`
	CreatedAt        int64  `json:"createdAt"`
	UpdatedAt        int64  `json:"updatedAt"`
}

type adminUserSummary struct {
	Total    int64 `json:"total"`
	Active   int64 `json:"active"`
	Disabled int64 `json:"disabled"`
	Admins   int64 `json:"admins"`
	Online   int64 `json:"online"`
}

type adminUserListResult struct {
	Items      []adminUserItem  `json:"items"`
	Total      int64            `json:"total"`
	Page       int              `json:"page"`
	PageSize   int              `json:"pageSize"`
	NextCursor *string          `json:"nextCursor"`
	Summary    adminUserSummary `json:"summary"`
}

type adminUserSkipped struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

type adminUserListQuery struct {
	Q        string
	Status   string
	Role     string
	Page     int
	PageSize int
	Limit    int
	Cursor   string
}

func adminUserItemFromRow(row *db.UserRow, sessionCount int64, lastSeen *int64, online map[string]struct{}) adminUserItem {
	public := toPublicUser(row)
	_, isOnline := online[row.ID]
	return adminUserItem{
		ID:               public.ID,
		Username:         public.Username,
		DisplayName:      public.DisplayName,
		Role:             public.Role,
		Avatar:           public.Avatar,
		TwoFactorEnabled: public.TwoFactorEnabled,
		Status:           row.Status,
		SessionCount:     sessionCount,
		LastSeenAt:       lastSeen,
		Online:           isOnline,
		CreatedAt:        public.CreatedAt,
		UpdatedAt:        public.UpdatedAt,
	}
}

func adminUserItemFromAdminRow(row *db.AdminUserRow, online map[string]struct{}) adminUserItem {
	var lastSeen *int64
	if row.LastSeenAt.Valid {
		v := row.LastSeenAt.Int64
		lastSeen = &v
	}
	return adminUserItemFromRow(&row.UserRow, row.SessionCount, lastSeen, online)
}

func (s *serverState) adminUserStatsFor(ctx context.Context, userID string) (int64, *int64) {
	var count int64
	var last sql.NullInt64
	if err := s.db.SQL.QueryRowContext(ctx,
		`SELECT (SELECT COUNT(*) FROM session WHERE user_id = ?),
		        (SELECT MAX(last_seen_at) FROM session WHERE user_id = ?)`, userID, userID).
		Scan(&count, &last); err != nil {
		return 0, nil
	}
	if last.Valid {
		v := last.Int64
		return count, &v
	}
	return count, nil
}

func adminParseListInt(values map[string][]string, field string, fallback int, min, max int, required bool) (int, bool, error) {
	raw, present := values[field]
	if !present || len(raw) == 0 {
		if required {
			return fallback, false, nil
		}
		return fallback, false, nil
	}
	value, err := adminParseZodInt(raw[0], field, min, max, true, max > 0)
	if err != nil {
		return 0, true, err
	}
	return value, true, nil
}

func parseAdminUserListQuery(c *gin.Context) (adminUserListQuery, error) {
	values := c.Request.URL.Query()
	out := adminUserListQuery{Page: 1, PageSize: 20}
	if raw, ok := values["q"]; ok && len(raw) > 0 {
		trimmed := strings.TrimSpace(raw[0])
		if err := checkStringRange(trimmed, "q", 0, 100, "", ""); err != nil {
			return out, err
		}
		out.Q = trimmed
	}
	if raw, ok := values["status"]; ok && len(raw) > 0 {
		v := raw[0]
		if v != "active" && v != "disabled" {
			return out, fieldError("status", `无效选项：期望以下之一 "active"|"disabled"`)
		}
		out.Status = v
	}
	if raw, ok := values["role"]; ok && len(raw) > 0 {
		v := raw[0]
		if v != "superadmin" && v != "admin" && v != "member" {
			return out, fieldError("role", `无效选项：期望以下之一 "superadmin"|"admin"|"member"`)
		}
		out.Role = v
	}
	if page, _, err := adminParseListInt(values, "page", 1, 1, 0, false); err != nil {
		return out, err
	} else {
		out.Page = page
	}
	if pageSize, _, err := adminParseListInt(values, "pageSize", 20, 1, 100, false); err != nil {
		return out, err
	} else {
		out.PageSize = pageSize
	}
	if limit, present, err := adminParseListInt(values, "limit", 0, 1, 100, false); err != nil {
		return out, err
	} else if present {
		out.Limit = limit
	}
	if raw, ok := values["cursor"]; ok && len(raw) > 0 {
		v := raw[0]
		if err := checkStringRange(v, "cursor", 0, 4096, "", ""); err != nil {
			return out, err
		}
		out.Cursor = v
	}
	return out, nil
}

func (s *serverState) isAdminTargetSuperadmin(row *db.UserRow) bool {
	return userRowIsSuperadmin(row)
}

func (s *serverState) adminRequireActor(ctx context.Context, actorID string) (*db.UserRow, error) {
	row, err := s.db.Users.FindByID(ctx, actorID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.Unauthorized("")
	}
	return row, nil
}

func (s *serverState) adminRequireTarget(ctx context.Context, targetID string) (*db.UserRow, error) {
	row, err := s.db.Users.FindByID(ctx, targetID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("用户不存在")
	}
	return row, nil
}

func (s *serverState) adminAssertCanManage(actor, target *db.UserRow) error {
	if s.isAdminTargetSuperadmin(target) {
		return apperr.Forbidden("不能操作超级管理员")
	}
	if !s.isAdminTargetSuperadmin(actor) && target.Role == "admin" {
		return apperr.Forbidden("管理员不能操作其他管理员")
	}
	return nil
}

func (s *serverState) adminProtectTarget(ctx context.Context, actor, target *db.UserRow, action string) error {
	if target.ID == actor.ID {
		return apperr.BadRequest("不能对自己执行该操作")
	}
	if err := s.adminAssertCanManage(actor, target); err != nil {
		return err
	}
	if target.Role == "admin" || s.isAdminTargetSuperadmin(target) {
		activeAdmins, err := s.db.Users.CountActiveAdmins(ctx)
		if err != nil {
			return err
		}
		if activeAdmins <= 1 {
			return apperr.BadRequest("至少需要保留一个启用状态的管理员")
		}
	}
	if action == "disable" && target.Status != "active" {
		return apperr.BadRequest("该用户已经是停用状态")
	}
	return nil
}

func (s *serverState) adminAudit(actorID, action string, targetIDs []string, extra ...zap.Field) {
	fields := []zap.Field{
		zap.String("adminId", actorID),
		zap.String("action", action),
		zap.Strings("targetIds", targetIDs),
	}
	fields = append(fields, extra...)
	s.logger.Warn("管理员操作："+action, fields...)
}

// adminDeleteUserAccount 与旧 deleteUserAccount 一致：停用、清理会话/任务/目录/缩略图并删除用户。
func (s *serverState) adminDeleteUserAccount(ctx context.Context, target *db.UserRow) error {
	superadmin := userRowIsSuperadmin(target)
	if !superadmin {
		if _, err := s.db.Users.SetStatus(ctx, target.ID, "disabled"); err != nil {
			return err
		}
	}
	if _, err := s.db.Sessions.DeleteByUser(ctx, target.ID); err != nil {
		return err
	}
	s.closeAllUserConnections(target.ID, "account deleted")
	clearUserUploadHashCache(target.ID)
	tasksStopped := s.cancelUserTasksAndWait(target.ID, 3000)
	if !tasksStopped {
		s.logger.Warn("用户删除前任务未完全停止", zap.String("userId", target.ID))
	}
	if _, err := s.db.Users.Remove(ctx, target.ID); err != nil {
		return err
	}
	if _, err := s.db.SQL.ExecContext(ctx, "DELETE FROM ssh_known_host WHERE user_id = ?", target.ID); err != nil {
		s.logger.Warn("清理已删除用户 SSH 指纹失败", zap.String("userId", target.ID), zap.Error(err))
	}

	if err := s.cleanupOrphanConversationsAfterUserDelete(ctx); err != nil {
		return err
	}

	dirs := []string{
		filepath.Join(s.paths.UploadsDir, target.ID),
		filepath.Join(s.paths.TrashFilesDir, target.ID),
	}
	if !superadmin {
		dirs = append(dirs, s.paths.UserFilesRoot(target.ID))
	}
	s.removeUserAccountFiles(target.ID, dirs)

	s.logger.Warn("用户账号已删除", zap.String("userId", target.ID), zap.String("username", target.Username))
	return nil
}

// cleanupOrphanConversationsAfterUserDelete 清理失去全部成员的会话及其附件引用。
func (s *serverState) cleanupOrphanConversationsAfterUserDelete(ctx context.Context) error {
	rows, err := s.db.SQL.QueryContext(ctx,
		`SELECT c.id, c.avatar FROM chat_conversation c
		 WHERE NOT EXISTS (
		   SELECT 1 FROM chat_member cm
		   WHERE cm.conversation_id = c.id AND cm.left_at IS NULL
		 )`)
	if err != nil {
		return err
	}
	type orphanConversation struct {
		id     string
		avatar string
	}
	var orphans []orphanConversation
	for rows.Next() {
		var item orphanConversation
		if err := rows.Scan(&item.id, &item.avatar); err != nil {
			_ = rows.Close()
			return err
		}
		orphans = append(orphans, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	attachmentKeys := make(map[string]struct{})
	for _, conversation := range orphans {
		if conversation.avatar != "" {
			attachmentKeys[conversation.avatar] = struct{}{}
		}
		msgRows, err := s.db.SQL.QueryContext(ctx,
			`SELECT DISTINCT content FROM chat_message
			 WHERE conversation_id = ? AND type NOT IN ('text', 'system')`, conversation.id)
		if err != nil {
			return err
		}
		for msgRows.Next() {
			var content string
			if err := msgRows.Scan(&content); err != nil {
				_ = msgRows.Close()
				return err
			}
			if content != "" {
				attachmentKeys[content] = struct{}{}
			}
		}
		if err := msgRows.Err(); err != nil {
			_ = msgRows.Close()
			return err
		}
		_ = msgRows.Close()
	}
	if len(orphans) > 0 {
		if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
			for _, conversation := range orphans {
				if _, err := tx.ExecContext(ctx, "DELETE FROM chat_conversation WHERE id = ?", conversation.id); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}

	for key := range attachmentKeys {
		if !library.IsBlobHash(key) {
			continue
		}
		var one int
		err := s.db.SQL.QueryRowContext(ctx,
			`SELECT 1 FROM chat_message
			   WHERE type NOT IN ('text', 'system') AND content = ?
			 UNION ALL
			 SELECT 1 FROM chat_conversation WHERE avatar = ?
			 LIMIT 1`, key, key).Scan(&one)
		if err == nil {
			continue
		}
		if s.lib != nil {
			_, _ = s.lib.RemoveRefByBlob(ctx, "chat", key)
		}
	}
	return nil
}

func (s *serverState) removeUserAccountFiles(userID string, dirs []string) {
	s.uploadForgetUserQuota(userID)
	for _, dir := range dirs {
		if err := os.RemoveAll(dir); err != nil {
			s.logger.Warn("删除用户目录失败", zap.String("path", dir), zap.Error(err))
		}
	}
	if s.lib != nil {
		s.lib.ClearUserFileThumbnails(userID)
		s.lib.ClearUserAvatarThumbnails(userID)
	} else {
		_ = os.RemoveAll(filepath.Join(s.paths.ThumbnailsDir, userID))
		clearUserAvatarThumbnails(s.paths.AvatarsThumbDir, userID)
	}
}

func clearUserUploadHashCache(userID string) {
	uploadHashCacheMu.Lock()
	prefix := userID + ":"
	for key := range uploadHashCache {
		if strings.HasPrefix(key, prefix) {
			delete(uploadHashCache, key)
		}
	}
	uploadHashCacheMu.Unlock()
}

func adminAssertPassword(value string) error {
	n := jsLength(value)
	if n < 6 || n > 128 {
		return apperr.BadRequest("密码长度需为 6-128 位")
	}
	return nil
}

func adminErrMessage(err error) string {
	if err == nil {
		return "操作失败"
	}
	if appErr, ok := err.(*apperr.Error); ok {
		if appErr.Detail != "" {
			return appErr.Detail
		}
		if appErr.Title != "" {
			return appErr.Title
		}
	}
	if msg := err.Error(); msg != "" {
		return msg
	}
	return "操作失败"
}

func (s *serverState) handleAdminListUsers(c *gin.Context) {
	ctx := c.Request.Context()
	input, err := parseAdminUserListQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	limit := input.PageSize
	if input.Limit > 0 {
		limit = input.Limit
	}
	offset := (input.Page - 1) * limit
	query := db.AdminUserQuery{
		Q:      input.Q,
		Status: input.Status,
		Role:   input.Role,
		Limit:  limit,
		Offset: offset,
	}
	total, err := s.db.Users.AdminCount(ctx, query)
	if err != nil {
		abortWithError(c, err)
		return
	}
	summaryRow, err := s.db.Users.AdminSummary(ctx)
	if err != nil {
		abortWithError(c, err)
		return
	}
	onlineIDs := s.adminOnlineUserIDs()
	onlineSet := make(map[string]struct{}, len(onlineIDs))
	for _, onlineID := range onlineIDs {
		onlineSet[onlineID] = struct{}{}
	}
	summary := adminUserSummary{
		Total:    summaryRow.Total,
		Active:   summaryRow.Active,
		Disabled: summaryRow.Disabled,
		Admins:   summaryRow.Admins,
		Online:   int64(len(onlineIDs)),
	}
	scope := fmt.Sprintf("admin:users:%s:%s:%s", input.Q, input.Status, input.Role)

	if input.Cursor != "" {
		values, err := cursor.Decode(input.Cursor, scope)
		if err != nil || len(values) < 2 {
			abortWithError(c, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID"))
			return
		}
		var createdAt int64
		switch v := values[0].(type) {
		case float64:
			createdAt = int64(v)
		case int64:
			createdAt = v
		case int:
			createdAt = int64(v)
		default:
			abortWithError(c, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID"))
			return
		}
		cursorID, ok := values[1].(string)
		if !ok {
			abortWithError(c, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID"))
			return
		}
		pageQuery := query
		pageQuery.Limit = limit + 1
		rows, err := s.db.Users.AdminListAfter(ctx, pageQuery, createdAt, cursorID)
		if err != nil {
			abortWithError(c, err)
			return
		}
		var nextCursor *string
		if len(rows) > limit {
			rows = rows[:limit]
			last := rows[len(rows)-1]
			encoded, err := cursor.Encode(scope, []any{last.CreatedAt, last.ID})
			if err != nil {
				abortWithError(c, err)
				return
			}
			nextCursor = &encoded
		}
		items := make([]adminUserItem, 0, len(rows))
		for _, row := range rows {
			items = append(items, adminUserItemFromAdminRow(row, onlineSet))
		}
		c.JSON(http.StatusOK, adminUserListResult{
			Items:      items,
			Total:      total,
			Page:       1,
			PageSize:   limit,
			NextCursor: nextCursor,
			Summary:    summary,
		})
		return
	}

	rows, err := s.db.Users.AdminList(ctx, query)
	if err != nil {
		abortWithError(c, err)
		return
	}
	items := make([]adminUserItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, adminUserItemFromAdminRow(row, onlineSet))
	}
	var nextCursor *string
	if int64(input.Page*limit) < total && len(rows) > 0 {
		last := rows[len(rows)-1]
		encoded, err := cursor.Encode(scope, []any{last.CreatedAt, last.ID})
		if err != nil {
			abortWithError(c, err)
			return
		}
		nextCursor = &encoded
	}
	c.JSON(http.StatusOK, adminUserListResult{
		Items:      items,
		Total:      total,
		Page:       input.Page,
		PageSize:   limit,
		NextCursor: nextCursor,
		Summary:    summary,
	})
}

func parseAdminCreateUserInput(c *gin.Context) (username, displayName, passwordVal, role string, err error) {
	obj, err := readObject(c)
	if err != nil {
		return "", "", "", "", err
	}
	usernameRaw, _, err := zString(obj, "username", true)
	if err != nil {
		return "", "", "", "", err
	}
	username = strings.TrimSpace(usernameRaw)
	if err := checkStringRange(username, "username", 2, 32, "用户名至少 2 个字符", "用户名过长"); err != nil {
		return "", "", "", "", err
	}
	if err := checkStringRegex(username, "username", usernameutil.Pattern, "", usernameutil.Rule); err != nil {
		return "", "", "", "", err
	}
	passwordVal, _, err = zString(obj, "password", true)
	if err != nil {
		return "", "", "", "", err
	}
	if err := checkStringRange(passwordVal, "password", 6, 128, "密码至少 6 位", "密码过长"); err != nil {
		return "", "", "", "", err
	}
	if displayRaw, present, err := zString(obj, "displayName", false); err != nil {
		return "", "", "", "", err
	} else if present {
		displayName = strings.TrimSpace(displayRaw)
		if err := checkStringRange(displayName, "displayName", 0, 32, "", ""); err != nil {
			return "", "", "", "", err
		}
	}
	if roleRaw, present, err := zString(obj, "role", false); err != nil {
		return "", "", "", "", err
	} else if present {
		if roleRaw != "admin" && roleRaw != "member" {
			return "", "", "", "", fieldError("role", `无效选项：期望以下之一 "admin"|"member"`)
		}
		role = roleRaw
	}
	return username, displayName, passwordVal, role, nil
}

func (s *serverState) handleAdminCreateUser(c *gin.Context) {
	ctx := c.Request.Context()
	usernameVal, displayName, passwordVal, role, err := parseAdminCreateUserInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	actorID := ""
	if user != nil {
		actorID = user.ID
	}
	actor, err := s.adminRequireActor(ctx, actorID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if !usernameutil.Valid(usernameVal) {
		abortWithError(c, apperr.BadRequest(usernameutil.Rule))
		return
	}
	exists, err := s.db.Users.FindByUsername(ctx, usernameVal)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if exists != nil {
		abortWithError(c, apperr.Conflict("用户名已被占用"))
		return
	}
	if err := adminAssertPassword(passwordVal); err != nil {
		abortWithError(c, err)
		return
	}
	if role == "" {
		role = "member"
	}
	if role == "admin" && !s.isAdminTargetSuperadmin(actor) {
		abortWithError(c, apperr.Forbidden("只有超级管理员可以创建管理员"))
		return
	}
	hash, err := password.Hash(passwordVal)
	if err != nil {
		abortWithError(c, err)
		return
	}
	name := truncateString(strings.TrimSpace(displayName), 32)
	if name == "" {
		name = usernameVal
	}
	row, err := s.db.Users.Create(ctx, db.CreateUserInput{
		ID:           id.New(),
		Username:     usernameVal,
		DisplayName:  name,
		PasswordHash: hash,
		Role:         role,
	})
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.adminAudit(actorID, "user.create", []string{row.ID}, zap.String("role", role))
	item := adminUserItemFromRow(row, 0, nil, map[string]struct{}{})
	c.JSON(http.StatusCreated, item)
}

func parseAdminUserID(c *gin.Context, param string) (string, error) {
	value := c.Param(param)
	if !id.IsUlid(value) {
		return "", fieldError("", "用户标识不正确")
	}
	return value, nil
}

func parseAdminStatusBody(c *gin.Context) (string, error) {
	obj, err := readObject(c)
	if err != nil {
		return "", err
	}
	raw, _, err := zString(obj, "status", true)
	if err != nil {
		return "", err
	}
	if raw != "active" && raw != "disabled" {
		return "", fieldError("status", `无效选项：期望以下之一 "active"|"disabled"`)
	}
	return raw, nil
}

func parseAdminRoleBody(c *gin.Context) (string, error) {
	obj, err := readObject(c)
	if err != nil {
		return "", err
	}
	raw, _, err := zString(obj, "role", true)
	if err != nil {
		return "", err
	}
	if raw != "admin" && raw != "member" {
		return "", fieldError("role", `无效选项：期望以下之一 "admin"|"member"`)
	}
	return raw, nil
}

func parseAdminPasswordBody(c *gin.Context) (string, error) {
	obj, err := readObject(c)
	if err != nil {
		return "", err
	}
	raw, _, err := zString(obj, "password", true)
	if err != nil {
		return "", err
	}
	if err := checkStringRange(raw, "password", 6, 128, "密码至少 6 位", "密码过长"); err != nil {
		return "", err
	}
	return raw, nil
}

func (s *serverState) handleAdminSetUserStatus(c *gin.Context) {
	ctx := c.Request.Context()
	targetID, err := parseAdminUserID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	status, err := parseAdminStatusBody(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	actorID := ""
	if user != nil {
		actorID = user.ID
	}
	actor, err := s.adminRequireActor(ctx, actorID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	target, err := s.adminRequireTarget(ctx, targetID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if status == "disabled" {
		if err := s.adminProtectTarget(ctx, actor, target, "disable"); err != nil {
			abortWithError(c, err)
			return
		}
	} else if err := s.adminAssertCanManage(actor, target); err != nil {
		abortWithError(c, err)
		return
	}
	if _, err := s.db.Users.SetStatus(ctx, targetID, status); err != nil {
		abortWithError(c, err)
		return
	}
	if status == "disabled" {
		if _, err := s.db.Sessions.DeleteByUser(ctx, targetID); err != nil {
			abortWithError(c, err)
			return
		}
		s.closeAllUserConnections(targetID, "account disabled")
		s.cancelUserTasksAndWait(targetID, 0)
	}
	action := "user.enable"
	if status == "disabled" {
		action = "user.disable"
	}
	s.adminAudit(actorID, action, []string{targetID})
	c.JSON(http.StatusOK, okResponse{OK: true})
}

func (s *serverState) handleAdminResetUserPassword(c *gin.Context) {
	ctx := c.Request.Context()
	targetID, err := parseAdminUserID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	passwordVal, err := parseAdminPasswordBody(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	actorID := ""
	if user != nil {
		actorID = user.ID
	}
	actor, err := s.adminRequireActor(ctx, actorID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	target, err := s.adminRequireTarget(ctx, targetID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if err := s.adminAssertCanManage(actor, target); err != nil {
		abortWithError(c, err)
		return
	}
	if err := adminAssertPassword(passwordVal); err != nil {
		abortWithError(c, err)
		return
	}
	hash, err := password.Hash(passwordVal)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if err := s.db.Users.UpdatePasswordHash(ctx, targetID, hash); err != nil {
		abortWithError(c, err)
		return
	}
	if _, err := s.db.Sessions.DeleteByUser(ctx, targetID); err != nil {
		abortWithError(c, err)
		return
	}
	s.closeAllUserConnections(targetID, "password reset")
	s.adminAudit(actorID, "user.password.reset", []string{targetID})
	c.JSON(http.StatusOK, okResponse{OK: true})
}

func (s *serverState) handleAdminResetUserTwoFactor(c *gin.Context) {
	ctx := c.Request.Context()
	targetID, err := parseAdminUserID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	actorID := ""
	if user != nil {
		actorID = user.ID
	}
	actor, err := s.adminRequireActor(ctx, actorID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	target, err := s.adminRequireTarget(ctx, targetID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if err := s.adminAssertCanManage(actor, target); err != nil {
		abortWithError(c, err)
		return
	}
	if _, err := s.db.Users.SetTwoFactor(ctx, targetID, "", false); err != nil {
		abortWithError(c, err)
		return
	}
	if _, err := s.db.Sessions.DeleteByUser(ctx, targetID); err != nil {
		abortWithError(c, err)
		return
	}
	s.closeAllUserConnections(targetID, "2fa reset")
	s.adminAudit(actorID, "user.2fa.reset", []string{targetID})
	c.JSON(http.StatusOK, okResponse{OK: true})
}

func (s *serverState) handleAdminListUserSessions(c *gin.Context) {
	ctx := c.Request.Context()
	targetID, err := parseAdminUserID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	actorID := ""
	if user != nil {
		actorID = user.ID
	}
	actor, err := s.adminRequireActor(ctx, actorID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	target, err := s.adminRequireTarget(ctx, targetID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if err := s.adminAssertCanManage(actor, target); err != nil {
		abortWithError(c, err)
		return
	}
	items, err := s.listSessions(ctx, targetID, "")
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, sessionsResponse{Items: items})
}

func (s *serverState) handleAdminRevokeUserSessions(c *gin.Context) {
	ctx := c.Request.Context()
	targetID, err := parseAdminUserID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	actorID := ""
	if user != nil {
		actorID = user.ID
	}
	actor, err := s.adminRequireActor(ctx, actorID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	target, err := s.adminRequireTarget(ctx, targetID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if err := s.adminAssertCanManage(actor, target); err != nil {
		abortWithError(c, err)
		return
	}
	revoked, err := s.revokeAllSessions(ctx, targetID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.adminAudit(actorID, "user.session.revoke-all", []string{targetID}, zap.Int("revoked", revoked))
	c.JSON(http.StatusOK, revokedResponse{Revoked: revoked})
}

func (s *serverState) handleAdminRevokeUserSession(c *gin.Context) {
	ctx := c.Request.Context()
	targetID, err := parseAdminUserID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	sessionID, err := parseAdminUserID(c, "sessionId")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	actorID := ""
	if user != nil {
		actorID = user.ID
	}
	actor, err := s.adminRequireActor(ctx, actorID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	target, err := s.adminRequireTarget(ctx, targetID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if err := s.adminAssertCanManage(actor, target); err != nil {
		abortWithError(c, err)
		return
	}
	if err := s.revokeSession(ctx, targetID, sessionID); err != nil {
		abortWithError(c, err)
		return
	}
	s.adminAudit(actorID, "user.session.revoke", []string{targetID}, zap.String("sessionId", sessionID))
	c.Status(http.StatusNoContent)
}

func (s *serverState) handleAdminSetUserRole(c *gin.Context) {
	ctx := c.Request.Context()
	targetID, err := parseAdminUserID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	role, err := parseAdminRoleBody(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	actorID := ""
	if user != nil {
		actorID = user.ID
	}
	actor, err := s.adminRequireActor(ctx, actorID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if !s.isAdminTargetSuperadmin(actor) {
		abortWithError(c, apperr.Forbidden("只有超级管理员可以修改角色"))
		return
	}
	target, err := s.adminRequireTarget(ctx, targetID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if s.isAdminTargetSuperadmin(target) {
		abortWithError(c, apperr.Forbidden("不能修改超级管理员的角色"))
		return
	}
	if target.ID == actorID {
		abortWithError(c, apperr.BadRequest("不能修改自己的角色"))
		return
	}
	updated := target
	if target.Role != role {
		updated, err = s.db.Users.SetRole(ctx, targetID, role)
		if err != nil {
			abortWithError(c, err)
			return
		}
		if role == "member" {
			if _, err := s.db.Sessions.DeleteByUser(ctx, targetID); err != nil {
				abortWithError(c, err)
				return
			}
			s.closeAllUserConnections(targetID, "role changed")
		}
		s.adminAudit(actorID, "user.role", []string{targetID}, zap.String("role", role))
	}
	count, lastSeen := s.adminUserStatsFor(ctx, targetID)
	online := s.adminOnlineUserSet()
	c.JSON(http.StatusOK, adminUserItemFromRow(updated, count, lastSeen, online))
}

func (s *serverState) handleAdminTransferSuperadmin(c *gin.Context) {
	abortWithError(c, apperr.Forbidden("超级管理员不允许转移"))
}

func (s *serverState) handleAdminDeleteUser(c *gin.Context) {
	ctx := c.Request.Context()
	targetID, err := parseAdminUserID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	actorID := ""
	if user != nil {
		actorID = user.ID
	}
	actor, err := s.adminRequireActor(ctx, actorID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	target, err := s.adminRequireTarget(ctx, targetID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if err := s.adminProtectTarget(ctx, actor, target, "delete"); err != nil {
		abortWithError(c, err)
		return
	}
	if err := s.adminDeleteUserAccount(ctx, target); err != nil {
		abortWithError(c, err)
		return
	}
	s.adminAudit(actorID, "user.delete", []string{targetID})
	c.Status(http.StatusNoContent)
}

func parseAdminBatchInput(c *gin.Context, bulkLimit int) (string, []string, error) {
	obj, err := readObject(c)
	if err != nil {
		return "", nil, err
	}
	actionRaw, _, err := zString(obj, "action", true)
	if err != nil {
		return "", nil, err
	}
	switch actionRaw {
	case "disable", "enable", "reset2fa", "delete":
	default:
		return "", nil, fieldError("action", `无效选项：期望以下之一 "disable"|"enable"|"reset2fa"|"delete"`)
	}
	value, present := obj["ids"]
	if !present {
		return "", nil, invalidTypeError("ids", "数组", nil, false)
	}
	arr, ok := value.([]any)
	if !ok {
		return "", nil, invalidTypeError("ids", "数组", value, true)
	}
	if len(arr) < 1 {
		return "", nil, fieldError("ids", "数值过小：期望 array >=1 项")
	}
	if bulkLimit <= 0 {
		bulkLimit = batch.DefaultBulkLimit
	}
	if len(arr) > bulkLimit {
		return "", nil, fieldError("ids", fmt.Sprintf("一次最多操作 %d 项", bulkLimit))
	}
	ids := make([]string, 0, len(arr))
	for i, item := range arr {
		field := fmt.Sprintf("ids.%d", i)
		s, ok := item.(string)
		if !ok {
			return "", nil, invalidTypeError(field, "string", item, true)
		}
		if !id.IsUlid(s) {
			return "", nil, fieldError(field, "用户标识不正确")
		}
		ids = append(ids, s)
	}
	return actionRaw, ids, nil
}

func (s *serverState) handleAdminBatchUsers(c *gin.Context) {
	ctx := c.Request.Context()
	action, ids, err := parseAdminBatchInput(c, s.config.Get().Limits.Bulk)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	actorID := ""
	if user != nil {
		actorID = user.ID
	}
	if _, err := s.adminRequireActor(ctx, actorID); err != nil {
		abortWithError(c, err)
		return
	}
	seen := make(map[string]struct{}, len(ids))
	unique := make([]string, 0, len(ids))
	for _, item := range ids {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		unique = append(unique, item)
	}
	updated := 0
	skipped := make([]adminUserSkipped, 0)
	for _, targetID := range unique {
		err := s.adminBatchOne(ctx, actorID, action, targetID)
		if err == nil {
			updated++
			continue
		}
		skipped = append(skipped, adminUserSkipped{ID: targetID, Reason: adminErrMessage(err)})
	}
	s.adminAudit(actorID, "user.batch."+action, ids,
		zap.Int("updated", updated), zap.Int("skipped", len(skipped)))
	c.JSON(http.StatusOK, struct {
		Updated int                `json:"updated"`
		Skipped []adminUserSkipped `json:"skipped"`
	}{Updated: updated, Skipped: skipped})
}

func (s *serverState) adminBatchOne(ctx context.Context, actorID, action, targetID string) error {
	actor, err := s.adminRequireActor(ctx, actorID)
	if err != nil {
		return err
	}
	target, err := s.adminRequireTarget(ctx, targetID)
	if err != nil {
		return err
	}
	switch action {
	case "disable":
		return s.adminSetStatus(ctx, actorID, actor, target, "disabled")
	case "enable":
		return s.adminSetStatus(ctx, actorID, actor, target, "active")
	case "reset2fa":
		if err := s.adminAssertCanManage(actor, target); err != nil {
			return err
		}
		if _, err := s.db.Users.SetTwoFactor(ctx, targetID, "", false); err != nil {
			return err
		}
		if _, err := s.db.Sessions.DeleteByUser(ctx, targetID); err != nil {
			return err
		}
		s.closeAllUserConnections(targetID, "2fa reset")
		s.adminAudit(actorID, "user.2fa.reset", []string{targetID})
		return nil
	case "delete":
		if err := s.adminProtectTarget(ctx, actor, target, "delete"); err != nil {
			return err
		}
		if err := s.adminDeleteUserAccount(ctx, target); err != nil {
			return err
		}
		s.adminAudit(actorID, "user.delete", []string{targetID})
		return nil
	default:
		return apperr.BadRequest("不支持的操作")
	}
}

func (s *serverState) adminSetStatus(ctx context.Context, actorID string, actor, target *db.UserRow, status string) error {
	if status == "disabled" {
		if err := s.adminProtectTarget(ctx, actor, target, "disable"); err != nil {
			return err
		}
	} else if err := s.adminAssertCanManage(actor, target); err != nil {
		return err
	}
	if _, err := s.db.Users.SetStatus(ctx, target.ID, status); err != nil {
		return err
	}
	if status == "disabled" {
		if _, err := s.db.Sessions.DeleteByUser(ctx, target.ID); err != nil {
			return err
		}
		s.closeAllUserConnections(target.ID, "account disabled")
		s.cancelUserTasksAndWait(target.ID, 0)
	}
	action := "user.enable"
	if status == "disabled" {
		action = "user.disable"
	}
	s.adminAudit(actorID, action, []string{target.ID})
	return nil
}
