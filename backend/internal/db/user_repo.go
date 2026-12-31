package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/zxecsm/haven/backend/internal/utils/batch"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

var userFields = []string{
	"id", "username", "display_name", "password_hash", "role", "status", "avatar",
	"stealth", "allow_remote_login", "twofa_secret", "twofa_enabled",
	"forward_enabled", "forward_url", "forward_method", "forward_headers", "forward_body",
	"forward_content_type", "forward_kinds", "receive_enabled", "receive_token",
	"is_superadmin", "desktop_wallpaper_id", "mobile_wallpaper_id", "created_at", "updated_at",
}

var userColumns = strings.Join(userFields, ", ")

func qualifiedUserColumns(alias string) string {
	out := make([]string, len(userFields))
	for i, f := range userFields {
		out[i] = alias + "." + f
	}
	return strings.Join(out, ", ")
}

var adminSelect = `SELECT ` + qualifiedUserColumns("u") + `,
	(SELECT COUNT(*) FROM session s WHERE s.user_id = u.id) AS session_count,
	(SELECT MAX(s.last_seen_at) FROM session s WHERE s.user_id = u.id) AS last_seen_at
	FROM user u `

func findUser(row rowScanner) (*UserRow, error) {
	u, err := scanUser(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return u, err
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanUser(row rowScanner) (*UserRow, error) {
	var u UserRow
	err := row.Scan(
		&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.Role, &u.Status, &u.Avatar,
		&u.Stealth, &u.AllowRemoteLogin, &u.TwoFASecret, &u.TwoFAEnabled,
		&u.ForwardEnabled, &u.ForwardURL, &u.ForwardMethod, &u.ForwardHeaders, &u.ForwardBody,
		&u.ForwardContentType, &u.ForwardKinds, &u.ReceiveEnabled, &u.ReceiveToken,
		&u.IsSuperadmin, &u.DesktopWallpaperID, &u.MobileWallpaperID, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func scanUsers(rows *sql.Rows, err error) ([]*UserRow, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*UserRow
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// CreateUserInput 是创建用户所需字段。
type CreateUserInput struct {
	ID           string
	Username     string
	DisplayName  string
	PasswordHash string
	Role         string // 默认 member
	IsSuperadmin bool
}

// UserPatch 是 UpdateProfile 的可选修改字段。
type UserPatch struct {
	Username           *string
	DisplayName        *string
	Stealth            *bool
	AllowRemoteLogin   *bool
	ForwardEnabled     *bool
	ForwardURL         *string
	ForwardMethod      *string
	ForwardHeaders     *string
	ForwardBody        *string
	ForwardContentType *string
	ForwardKinds       *string
	ReceiveEnabled     *bool
	ReceiveToken       *string
}

// AdminUserQuery 是管理端用户列表查询条件。
type AdminUserQuery struct {
	Q      string
	Status string
	Role   string
	Limit  int
	Offset int
}

// AdminUserRow 是管理端列表项（附会话数与最近活跃）。
type AdminUserRow struct {
	UserRow
	SessionCount int64
	LastSeenAt   sql.NullInt64
}

// AdminSummary 是用户统计。
type AdminSummary struct {
	Total    int64
	Active   int64
	Disabled int64
	Admins   int64
}

// UserRepo 封装 user 表访问。
type UserRepo struct{ db *DB }

func escapeLike(v string) string {
	var b strings.Builder
	b.Grow(len(v))
	for _, r := range v {
		if r == '\\' || r == '%' || r == '_' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// FindByID 按 ID 查用户。
func (r *UserRepo) FindByID(ctx context.Context, id string) (*UserRow, error) {
	return findUser(r.db.SQL.QueryRowContext(ctx,
		"SELECT "+userColumns+" FROM user WHERE id = ?", id))
}

// FindByUsername 按用户名查用户（列带 COLLATE NOCASE，大小写不敏感）。
func (r *UserRepo) FindByUsername(ctx context.Context, username string) (*UserRow, error) {
	return findUser(r.db.SQL.QueryRowContext(ctx,
		"SELECT "+userColumns+" FROM user WHERE username = ?", username))
}

// FindByReceiveToken 按外部收信 token 查用户。
func (r *UserRepo) FindByReceiveToken(ctx context.Context, token string) (*UserRow, error) {
	return findUser(r.db.SQL.QueryRowContext(ctx,
		"SELECT "+userColumns+" FROM user WHERE receive_token = ?", token))
}

// Count 统计用户总数。
func (r *UserRepo) Count(ctx context.Context) (int64, error) {
	var total int64
	err := r.db.SQL.QueryRowContext(ctx, "SELECT COUNT(*) FROM user").Scan(&total)
	return total, err
}

// ListActive 列出全部启用用户，按用户名排序。
func (r *UserRepo) ListActive(ctx context.Context) ([]*UserRow, error) {
	rows, err := r.db.SQL.QueryContext(ctx,
		"SELECT "+userColumns+" FROM user WHERE status = 'active' ORDER BY username COLLATE NOCASE")
	return scanUsers(rows, err)
}

// SearchActive 按用户名 / 昵称模糊搜索启用用户。
func (r *UserRepo) SearchActive(ctx context.Context, query string, limit int) ([]*UserRow, error) {
	pattern := "%" + escapeLike(query) + "%"
	rows, err := r.db.SQL.QueryContext(ctx,
		`SELECT `+userColumns+` FROM user
		 WHERE status = 'active'
		   AND (username LIKE ? ESCAPE '\' OR display_name LIKE ? ESCAPE '\')
		 ORDER BY username COLLATE NOCASE
		 LIMIT ?`, pattern, pattern, limit)
	return scanUsers(rows, err)
}

func nonFriendFilter(userID, query string) (string, []any) {
	keyword := strings.TrimSpace(query)
	values := []any{userID, userID}
	sqlText := `u.status = 'active'
		AND u.id <> ?
		AND NOT EXISTS (
			SELECT 1 FROM friendship f WHERE f.user_id = ? AND f.friend_id = u.id
		)`
	for _, token := range userSearchTokens(keyword) {
		pattern := "%" + userSearchEscapeLike(token) + "%"
		sqlText += ` AND (u.username LIKE ? ESCAPE '\' OR u.display_name LIKE ? ESCAPE '\')`
		values = append(values, pattern, pattern)
	}
	return sqlText, values
}

// ListNonFriends 列出添加好友候选（排除自己与已是好友）。
func (r *UserRepo) ListNonFriends(ctx context.Context, userID, query string, limit, offset int) ([]*UserRow, error) {
	filter, values := nonFriendFilter(userID, query)
	orderSQL, orderArgs := userSearchOrder(query)
	values = append(values, orderArgs...)
	values = append(values, limit, offset)
	rows, err := r.db.SQL.QueryContext(ctx,
		`SELECT `+qualifiedUserColumns("u")+`
		 FROM user u WHERE `+filter+`
		 `+orderSQL+`
		 LIMIT ? OFFSET ?`, values...)
	return scanUsers(rows, err)
}

type nameIDCursor struct {
	Username string
	ID       string
}

// ListNonFriendsAfter 游标分页版 ListNonFriends。
func (r *UserRepo) ListNonFriendsAfter(ctx context.Context, userID, query string, cursor nameIDCursor, limit int) ([]*UserRow, error) {
	filter, values := nonFriendFilter(userID, query)
	values = append(values, cursor.Username, cursor.Username, cursor.ID, limit)
	rows, err := r.db.SQL.QueryContext(ctx,
		`SELECT `+qualifiedUserColumns("u")+`
		 FROM user u WHERE `+filter+`
		   AND (u.username COLLATE NOCASE > ? OR (u.username COLLATE NOCASE = ? AND u.id > ?))
		 ORDER BY u.username COLLATE NOCASE, u.id
		 LIMIT ?`, values...)
	return scanUsers(rows, err)
}

// CountNonFriends 统计添加好友候选。
func (r *UserRepo) CountNonFriends(ctx context.Context, userID, query string) (int64, error) {
	filter, values := nonFriendFilter(userID, query)
	var total int64
	err := r.db.SQL.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM user u WHERE `+filter, values...).Scan(&total)
	return total, err
}

func groupCandidateFilter(userID string, conversationID *string, query string) (string, []any) {
	keyword := strings.TrimSpace(query)
	values := []any{userID, userID}
	sqlText := `u.status = 'active' AND u.id <> ?
		AND EXISTS (SELECT 1 FROM friendship f WHERE f.user_id = ? AND f.friend_id = u.id)`
	if conversationID != nil && *conversationID != "" {
		sqlText += ` AND NOT EXISTS (
			SELECT 1 FROM chat_member cm
			WHERE cm.conversation_id = ? AND cm.user_id = u.id AND cm.left_at IS NULL
		)`
		values = append(values, *conversationID)
	}
	for _, token := range userSearchTokens(keyword) {
		pattern := "%" + userSearchEscapeLike(token) + "%"
		sqlText += ` AND (u.username LIKE ? ESCAPE '\' OR u.display_name LIKE ? ESCAPE '\')`
		values = append(values, pattern, pattern)
	}
	return sqlText, values
}

// ListGroupCandidates 列出群聊候选用户。
func (r *UserRepo) ListGroupCandidates(ctx context.Context, userID string, conversationID *string, query string, limit, offset int) ([]*UserRow, error) {
	filter, values := groupCandidateFilter(userID, conversationID, query)
	orderSQL, orderArgs := userSearchOrder(query)
	values = append(values, orderArgs...)
	values = append(values, limit, offset)
	rows, err := r.db.SQL.QueryContext(ctx,
		`SELECT `+qualifiedUserColumns("u")+`
		 FROM user u WHERE `+filter+`
		 `+orderSQL+`
		 LIMIT ? OFFSET ?`, values...)
	return scanUsers(rows, err)
}

// ListGroupCandidatesAfter 游标分页版 ListGroupCandidates。
func (r *UserRepo) ListGroupCandidatesAfter(ctx context.Context, userID string, conversationID *string, query string, cursor nameIDCursor, limit int) ([]*UserRow, error) {
	filter, values := groupCandidateFilter(userID, conversationID, query)
	values = append(values, cursor.Username, cursor.Username, cursor.ID, limit)
	rows, err := r.db.SQL.QueryContext(ctx,
		`SELECT `+qualifiedUserColumns("u")+`
		 FROM user u WHERE `+filter+`
		   AND (u.username COLLATE NOCASE > ? OR (u.username COLLATE NOCASE = ? AND u.id > ?))
		 ORDER BY u.username COLLATE NOCASE, u.id
		 LIMIT ?`, values...)
	return scanUsers(rows, err)
}

// CountGroupCandidates 统计群聊候选用户。
func (r *UserRepo) CountGroupCandidates(ctx context.Context, userID string, conversationID *string, query string) (int64, error) {
	filter, values := groupCandidateFilter(userID, conversationID, query)
	var total int64
	err := r.db.SQL.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM user u WHERE `+filter, values...).Scan(&total)
	return total, err
}

func adminWhere(query AdminUserQuery) (string, []any) {
	var clauses []string
	var values []any
	if query.Q != "" {
		pattern := "%" + escapeLike(query.Q) + "%"
		clauses = append(clauses, `(u.username LIKE ? ESCAPE '\' OR u.display_name LIKE ? ESCAPE '\')`)
		values = append(values, pattern, pattern)
	}
	if query.Status != "" {
		clauses = append(clauses, "u.status = ?")
		values = append(values, query.Status)
	}
	if query.Role != "" {
		switch query.Role {
		case "superadmin":
			clauses = append(clauses, "u.is_superadmin = 1")
		case "admin":
			clauses = append(clauses, "u.role = 'admin' AND u.is_superadmin = 0")
		default:
			clauses = append(clauses, "u.role = 'member'")
		}
	}
	if len(clauses) == 0 {
		return "", values
	}
	return "WHERE " + strings.Join(clauses, " AND "), values
}

func scanAdminUsers(rows *sql.Rows, err error) ([]*AdminUserRow, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*AdminUserRow
	for rows.Next() {
		var u UserRow
		var sc int64
		var last sql.NullInt64
		err := rows.Scan(
			&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.Role, &u.Status, &u.Avatar,
			&u.Stealth, &u.AllowRemoteLogin, &u.TwoFASecret, &u.TwoFAEnabled,
			&u.ForwardEnabled, &u.ForwardURL, &u.ForwardMethod, &u.ForwardHeaders, &u.ForwardBody,
			&u.ForwardContentType, &u.ForwardKinds, &u.ReceiveEnabled, &u.ReceiveToken,
			&u.IsSuperadmin, &u.DesktopWallpaperID, &u.MobileWallpaperID, &u.CreatedAt, &u.UpdatedAt,
			&sc, &last,
		)
		if err != nil {
			return nil, err
		}
		out = append(out, &AdminUserRow{UserRow: u, SessionCount: sc, LastSeenAt: last})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// AdminList 管理端用户分页列表。
func (r *UserRepo) AdminList(ctx context.Context, query AdminUserQuery) ([]*AdminUserRow, error) {
	where, values := adminWhere(query)
	values = append(values, query.Limit, query.Offset)
	rows, err := r.db.SQL.QueryContext(ctx,
		adminSelect+where+` ORDER BY u.created_at DESC, u.id DESC LIMIT ? OFFSET ?`, values...)
	return scanAdminUsers(rows, err)
}

func (r *UserRepo) AdminListAfter(ctx context.Context, query AdminUserQuery, createdAt int64, id string) ([]*AdminUserRow, error) {
	where, values := adminWhere(query)
	if where == "" {
		where = "WHERE 1 = 1"
	}
	values = append(values, createdAt, createdAt, id, query.Limit)
	rows, err := r.db.SQL.QueryContext(ctx,
		adminSelect+where+` AND (u.created_at < ? OR (u.created_at = ? AND u.id < ?))
		 ORDER BY u.created_at DESC, u.id DESC LIMIT ?`, values...)
	return scanAdminUsers(rows, err)
}

// AdminCount 统计符合条件的用户数。
func (r *UserRepo) AdminCount(ctx context.Context, query AdminUserQuery) (int64, error) {
	where, values := adminWhere(query)
	var total int64
	err := r.db.SQL.QueryRowContext(ctx, "SELECT COUNT(*) FROM user u "+where, values...).Scan(&total)
	return total, err
}

// AdminSummary 用户统计概览。
func (r *UserRepo) AdminSummary(ctx context.Context) (AdminSummary, error) {
	var s AdminSummary
	err := r.db.SQL.QueryRowContext(ctx,
		`SELECT COUNT(*),
		        COALESCE(SUM(CASE WHEN status = 'active' THEN 1 ELSE 0 END), 0),
		        COALESCE(SUM(CASE WHEN status = 'disabled' THEN 1 ELSE 0 END), 0),
		        COALESCE(SUM(CASE WHEN role = 'admin' OR is_superadmin = 1 THEN 1 ELSE 0 END), 0)
		 FROM user`).Scan(&s.Total, &s.Active, &s.Disabled, &s.Admins)
	return s, err
}

// CountActiveAdmins 统计启用中的管理员数。
func (r *UserRepo) CountActiveAdmins(ctx context.Context) (int64, error) {
	var total int64
	err := r.db.SQL.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM user WHERE (role = 'admin' OR is_superadmin = 1) AND status = 'active'").Scan(&total)
	return total, err
}

// FindSuperadmin 查找超级管理员。
func (r *UserRepo) FindSuperadmin(ctx context.Context) (*UserRow, error) {
	return findUser(r.db.SQL.QueryRowContext(ctx,
		"SELECT "+userColumns+" FROM user WHERE is_superadmin = 1 LIMIT 1"))
}

// SetRole 修改角色。
func (r *UserRepo) SetRole(ctx context.Context, id, role string) (*UserRow, error) {
	row, err := scanUser(r.db.SQL.QueryRowContext(ctx,
		`UPDATE user SET role = ?, updated_at = ? WHERE id = ? RETURNING `+userColumns,
		role, timeutil.NowMs(), id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("更新用户角色失败")
	}
	return row, err
}

// SetSuperadmin 设为超级管理员。
func (r *UserRepo) SetSuperadmin(ctx context.Context, id string) (*UserRow, error) {
	row, err := scanUser(r.db.SQL.QueryRowContext(ctx,
		"UPDATE user SET is_superadmin = 1, role = 'admin', updated_at = ? WHERE id = ? RETURNING "+userColumns,
		timeutil.NowMs(), id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("设置超级管理员失败")
	}
	return row, err
}

// SetStatus 启用/禁用用户。
func (r *UserRepo) SetStatus(ctx context.Context, id, status string) (*UserRow, error) {
	row, err := scanUser(r.db.SQL.QueryRowContext(ctx,
		`UPDATE user SET status = ?, updated_at = ? WHERE id = ? RETURNING `+userColumns,
		status, timeutil.NowMs(), id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("更新用户状态失败")
	}
	return row, err
}

// Remove 删除用户，返回影响行数。
func (r *UserRepo) Remove(ctx context.Context, id string) (int64, error) {
	res, err := r.db.SQL.ExecContext(ctx, "DELETE FROM user WHERE id = ?", id)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Create 创建用户。
func (r *UserRepo) Create(ctx context.Context, input CreateUserInput) (*UserRow, error) {
	now := timeutil.NowMs()
	role := input.Role
	if role == "" {
		role = "member"
	}
	superadmin := 0
	if input.IsSuperadmin {
		superadmin = 1
	}
	row, err := scanUser(r.db.SQL.QueryRowContext(ctx,
		`INSERT INTO user (id, username, display_name, password_hash, role, is_superadmin, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?) RETURNING `+userColumns,
		input.ID, input.Username, input.DisplayName, input.PasswordHash, role, superadmin, now, now))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("创建用户失败")
	}
	return row, err
}

// UpdatePasswordHash 更新密码哈希。
func (r *UserRepo) UpdatePasswordHash(ctx context.Context, id, passwordHash string) error {
	_, err := r.db.SQL.ExecContext(ctx,
		"UPDATE user SET password_hash = ?, updated_at = ? WHERE id = ?",
		passwordHash, timeutil.NowMs(), id)
	return err
}

// UpdateProfile 按提供字段更新资料/设置。
func (r *UserRepo) UpdateProfile(ctx context.Context, id string, patch UserPatch) (*UserRow, error) {
	var sets []string
	var values []any
	add := func(column string, value any) {
		sets = append(sets, column+" = ?")
		values = append(values, value)
	}
	if patch.Username != nil {
		add("username", *patch.Username)
	}
	if patch.DisplayName != nil {
		add("display_name", *patch.DisplayName)
	}
	if patch.Stealth != nil {
		add("stealth", boolInt(*patch.Stealth))
	}
	if patch.AllowRemoteLogin != nil {
		add("allow_remote_login", boolInt(*patch.AllowRemoteLogin))
	}
	if patch.ForwardEnabled != nil {
		add("forward_enabled", boolInt(*patch.ForwardEnabled))
	}
	if patch.ForwardURL != nil {
		add("forward_url", *patch.ForwardURL)
	}
	if patch.ForwardMethod != nil {
		add("forward_method", *patch.ForwardMethod)
	}
	if patch.ForwardHeaders != nil {
		add("forward_headers", *patch.ForwardHeaders)
	}
	if patch.ForwardBody != nil {
		add("forward_body", *patch.ForwardBody)
	}
	if patch.ForwardContentType != nil {
		add("forward_content_type", *patch.ForwardContentType)
	}
	if patch.ForwardKinds != nil {
		add("forward_kinds", *patch.ForwardKinds)
	}
	if patch.ReceiveEnabled != nil {
		add("receive_enabled", boolInt(*patch.ReceiveEnabled))
	}
	if patch.ReceiveToken != nil {
		add("receive_token", *patch.ReceiveToken)
	}
	add("updated_at", timeutil.NowMs())
	values = append(values, id)
	row, err := scanUser(r.db.SQL.QueryRowContext(ctx,
		"UPDATE user SET "+strings.Join(sets, ", ")+" WHERE id = ? RETURNING "+userColumns, values...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("更新用户失败")
	}
	return row, err
}

// SetTwoFactor 设置 TOTP 密钥与开关；关闭时同时清理全部恢复码。
func (r *UserRepo) SetTwoFactor(ctx context.Context, id, secret string, enabled bool) (*UserRow, error) {
	var row *UserRow
	err := r.db.WithTx(ctx, func(tx *sql.Tx) error {
		now := timeutil.NowMs()
		var err error
		row, err = scanUser(tx.QueryRowContext(ctx,
			`UPDATE user SET twofa_secret = ?, twofa_enabled = ?, updated_at = ? WHERE id = ? RETURNING `+userColumns,
			secret, boolInt(enabled), now, id))
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("更新两步验证失败")
		}
		if err != nil {
			return err
		}
		if !enabled {
			if _, err := tx.ExecContext(ctx, `DELETE FROM user_twofa_recovery_code WHERE user_id = ?`, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return row, nil
}

// EnableTwoFactorWithRecoveryCodes 开启两步验证并在同一事务内替换恢复码。
func (r *UserRepo) EnableTwoFactorWithRecoveryCodes(ctx context.Context, id, secret string, codeHashes []string) (*UserRow, error) {
	var row *UserRow
	err := r.db.WithTx(ctx, func(tx *sql.Tx) error {
		now := timeutil.NowMs()
		var err error
		row, err = scanUser(tx.QueryRowContext(ctx,
			`UPDATE user SET twofa_secret = ?, twofa_enabled = 1, updated_at = ? WHERE id = ? RETURNING `+userColumns,
			secret, now, id))
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("更新两步验证失败")
		}
		if err != nil {
			return err
		}
		return replaceRecoveryCodesTx(ctx, tx, id, codeHashes, now)
	})
	if err != nil {
		return nil, err
	}
	return row, nil
}

func replaceRecoveryCodesTx(ctx context.Context, tx *sql.Tx, userID string, codeHashes []string, now int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_twofa_recovery_code WHERE user_id = ?`, userID); err != nil {
		return err
	}
	for _, hash := range codeHashes {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO user_twofa_recovery_code (user_id, code_hash, created_at) VALUES (?, ?, ?)`,
			userID, hash, now); err != nil {
			return err
		}
	}
	return nil
}

// ReplaceTwoFactorRecoveryCodes 重新生成恢复码，旧码全部作废。
func (r *UserRepo) ReplaceTwoFactorRecoveryCodes(ctx context.Context, userID string, codeHashes []string) error {
	return r.db.WithTx(ctx, func(tx *sql.Tx) error {
		return replaceRecoveryCodesTx(ctx, tx, userID, codeHashes, timeutil.NowMs())
	})
}

// CountTwoFactorRecoveryCodes 返回用户尚未使用的恢复码数量。
func (r *UserRepo) CountTwoFactorRecoveryCodes(ctx context.Context, userID string) (int, error) {
	var count int
	err := r.db.SQL.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM user_twofa_recovery_code WHERE user_id = ?`, userID).Scan(&count)
	return count, err
}

// ConsumeTwoFactorRecoveryCode 一次性消费恢复码，命中并删除返回 true。
func (r *UserRepo) ConsumeTwoFactorRecoveryCode(ctx context.Context, userID, codeHash string) (bool, error) {
	res, err := r.db.SQL.ExecContext(ctx,
		`DELETE FROM user_twofa_recovery_code WHERE user_id = ? AND code_hash = ?`, userID, codeHash)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// UpdateAvatar 更新头像 blob 哈希。
func (r *UserRepo) UpdateAvatar(ctx context.Context, id, avatar string) (*UserRow, error) {
	row, err := scanUser(r.db.SQL.QueryRowContext(ctx,
		`UPDATE user SET avatar = ?, updated_at = ? WHERE id = ? RETURNING `+userColumns,
		avatar, timeutil.NowMs(), id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("更新头像失败")
	}
	return row, err
}

// FindSlotUsersMany 批量查出每张壁纸被哪些用户设为桌面/移动端槽位。
func (r *UserRepo) FindSlotUsersMany(ctx context.Context, wallpaperIDs []string) (map[string][]string, error) {
	result := make(map[string]map[string]bool)
	for _, chunk := range batch.Chunk(wallpaperIDs, 0) {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, 0, len(chunk)*2)
		for _, id := range chunk {
			args = append(args, id)
		}
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := r.db.SQL.QueryContext(ctx,
			`SELECT id, desktop_wallpaper_id, mobile_wallpaper_id FROM user
			 WHERE desktop_wallpaper_id IN (`+placeholders+`)
			    OR mobile_wallpaper_id IN (`+placeholders+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var uid string
			var desktop, mobile sql.NullString
			if err := rows.Scan(&uid, &desktop, &mobile); err != nil {
				_ = rows.Close()
				return nil, err
			}
			for _, id := range []sql.NullString{desktop, mobile} {
				if !id.Valid || id.String == "" {
					continue
				}
				if result[id.String] == nil {
					result[id.String] = make(map[string]bool)
				}
				result[id.String][uid] = true
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	out := make(map[string][]string, len(result))
	for id, users := range result {
		list := make([]string, 0, len(users))
		for uid := range users {
			list = append(list, uid)
		}
		out[id] = list
	}
	return out, nil
}

// FindSlotUsers 返回单张壁纸的槽位用户。
func (r *UserRepo) FindSlotUsers(ctx context.Context, wallpaperID string) ([]string, error) {
	m, err := r.FindSlotUsersMany(ctx, []string{wallpaperID})
	if err != nil {
		return nil, err
	}
	return m[wallpaperID], nil
}

// SetWallpaperSlot 设置桌面/移动壁纸槽位。
func (r *UserRepo) SetWallpaperSlot(ctx context.Context, userID, typ string, wallpaperID *string) (*UserRow, error) {
	column := "desktop_wallpaper_id"
	if typ == "mobile" {
		column = "mobile_wallpaper_id"
	}
	row, err := scanUser(r.db.SQL.QueryRowContext(ctx,
		"UPDATE user SET "+column+" = ? WHERE id = ? RETURNING "+userColumns, wallpaperID, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("保存壁纸设置失败")
	}
	return row, err
}
