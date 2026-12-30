package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/zxecsm/haven/backend/internal/apperr"
)

type sshSQL interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type sshScanner interface {
	Scan(dest ...any) error
}

/* --------------------------------- 分组 ----------------------------------- */

const sshGroupColumns = "id, user_id, parent_id, name, sort_order, created_at, updated_at"

func sshScanGroup(sc sshScanner) (*sshGroupRow, error) {
	var row sshGroupRow
	if err := sc.Scan(&row.ID, &row.UserID, &row.ParentID, &row.Name, &row.SortOrder, &row.CreatedAt, &row.UpdatedAt); err != nil {
		return nil, err
	}
	return &row, nil
}

func sshGroupListByUser(ctx context.Context, q sshSQL, userID string) ([]*sshGroupRow, error) {
	rows, err := q.QueryContext(ctx,
		"SELECT "+sshGroupColumns+" FROM ssh_group WHERE user_id = ? ORDER BY sort_order, name COLLATE NOCASE, id",
		userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*sshGroupRow, 0)
	for rows.Next() {
		row, err := sshScanGroup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func sshGroupFindOwned(ctx context.Context, q sshSQL, userID, id string) (*sshGroupRow, error) {
	row := q.QueryRowContext(ctx,
		"SELECT "+sshGroupColumns+" FROM ssh_group WHERE user_id = ? AND id = ?", userID, id)
	out, err := sshScanGroup(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return out, err
}

func sshGroupCountByUser(ctx context.Context, q sshSQL, userID string) (int, error) {
	var total int
	err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM ssh_group WHERE user_id = ?", userID).Scan(&total)
	return total, err
}

func sshGroupNextSortOrder(ctx context.Context, q sshSQL, userID string, parentID *string) (int64, error) {
	var value int64
	var parentArg any
	if parentID != nil {
		parentArg = *parentID
	}
	err := q.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(sort_order), -1) + 1 FROM ssh_group WHERE user_id = ? AND parent_id IS ?`,
		userID, parentArg).Scan(&value)
	return value, err
}

func sshGroupCreate(ctx context.Context, q sshSQL, idValue, userID string, parentID *string, name string, sortOrder, now int64) (*sshGroupRow, error) {
	var parentArg any
	if parentID != nil {
		parentArg = *parentID
	}
	row := q.QueryRowContext(ctx,
		`INSERT INTO ssh_group (id, user_id, parent_id, name, sort_order, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING `+sshGroupColumns,
		idValue, userID, parentArg, name, sortOrder, now, now)
	out, err := sshScanGroup(row)
	if err != nil {
		return nil, fmt.Errorf("创建分组失败: %w", err)
	}
	return out, nil
}

type sshGroupPatch struct {
	Name        *string
	ParentID    *string
	ParentIDSet bool
	SortOrder   *int64
}

func sshGroupUpdate(ctx context.Context, q sshSQL, userID, idValue string, patch sshGroupPatch, now int64) (*sshGroupRow, error) {
	sets := make([]string, 0, 4)
	values := make([]any, 0, 6)
	if patch.Name != nil {
		sets = append(sets, "name = ?")
		values = append(values, *patch.Name)
	}
	if patch.ParentIDSet {
		sets = append(sets, "parent_id = ?")
		values = append(values, sshNullStringArg(patch.ParentID))
	}
	if patch.SortOrder != nil {
		sets = append(sets, "sort_order = ?")
		values = append(values, *patch.SortOrder)
	}
	sets = append(sets, "updated_at = ?")
	values = append(values, now)
	values = append(values, idValue, userID)
	row := q.QueryRowContext(ctx,
		"UPDATE ssh_group SET "+strings.Join(sets, ", ")+" WHERE id = ? AND user_id = ? RETURNING "+sshGroupColumns,
		values...)
	out, err := sshScanGroup(row)
	if err != nil {
		return nil, fmt.Errorf("更新分组失败: %w", err)
	}
	return out, nil
}

func sshGroupRemove(ctx context.Context, q sshSQL, userID, idValue string) (int64, error) {
	res, err := q.ExecContext(ctx, "DELETE FROM ssh_group WHERE user_id = ? AND id = ?", userID, idValue)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

/* --------------------------------- 主机 ----------------------------------- */

const sshHostColumns = "id, user_id, group_id, title, host, port, username, auth_type, secret, sort_order, created_at, updated_at"

func sshScanHost(sc sshScanner) (*sshHostRow, error) {
	var row sshHostRow
	if err := sc.Scan(
		&row.ID, &row.UserID, &row.GroupID, &row.Title, &row.Host, &row.Port,
		&row.Username, &row.AuthType, &row.Secret, &row.SortOrder, &row.CreatedAt, &row.UpdatedAt,
	); err != nil {
		return nil, err
	}
	return &row, nil
}

func sshHostListByUser(ctx context.Context, q sshSQL, userID string) ([]*sshHostRow, error) {
	rows, err := q.QueryContext(ctx,
		"SELECT "+sshHostColumns+" FROM ssh_host WHERE user_id = ? ORDER BY sort_order, title COLLATE NOCASE, id",
		userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*sshHostRow, 0)
	for rows.Next() {
		row, err := sshScanHost(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func sshHostFindOwned(ctx context.Context, q sshSQL, userID, idValue string) (*sshHostRow, error) {
	row := q.QueryRowContext(ctx,
		"SELECT "+sshHostColumns+" FROM ssh_host WHERE user_id = ? AND id = ?", userID, idValue)
	out, err := sshScanHost(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return out, err
}

func sshHostCountByUser(ctx context.Context, q sshSQL, userID string) (int, error) {
	var total int
	err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM ssh_host WHERE user_id = ?", userID).Scan(&total)
	return total, err
}

func sshHostNextSortOrder(ctx context.Context, q sshSQL, userID string, groupID *string) (int64, error) {
	var value int64
	var groupArg any
	if groupID != nil {
		groupArg = *groupID
	}
	err := q.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(sort_order), -1) + 1 FROM ssh_host WHERE user_id = ? AND group_id IS ?`,
		userID, groupArg).Scan(&value)
	return value, err
}

func sshHostCreate(ctx context.Context, q sshSQL, row *sshHostRow) (*sshHostRow, error) {
	out, err := sshScanHost(q.QueryRowContext(ctx,
		`INSERT INTO ssh_host
		   (id, user_id, group_id, title, host, port, username, auth_type, secret, sort_order, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING `+sshHostColumns,
		row.ID, row.UserID, sshNullStringArg(sshStringPtr(row.GroupID)), row.Title, row.Host, row.Port,
		row.Username, row.AuthType, row.Secret, row.SortOrder, row.CreatedAt, row.UpdatedAt))
	if err != nil {
		return nil, fmt.Errorf("创建 SSH 配置失败: %w", err)
	}
	return out, nil
}

type sshHostPatch struct {
	GroupID           *string
	GroupIDSet        bool
	Title             *string
	Host              *string
	Port              *int
	Username          *string
	AuthType          *string
	Secret            *string
	SortOrder         *int64
	ExpectedUpdatedAt *int64
}

func sshHostUpdate(ctx context.Context, q sshSQL, userID, idValue string, patch sshHostPatch, now int64) (*sshHostRow, error) {
	sets := make([]string, 0, 9)
	values := make([]any, 0, 11)
	if patch.GroupIDSet {
		sets = append(sets, "group_id = ?")
		values = append(values, sshNullStringArg(patch.GroupID))
	}
	if patch.Title != nil {
		sets = append(sets, "title = ?")
		values = append(values, *patch.Title)
	}
	if patch.Host != nil {
		sets = append(sets, "host = ?")
		values = append(values, *patch.Host)
	}
	if patch.Port != nil {
		sets = append(sets, "port = ?")
		values = append(values, *patch.Port)
	}
	if patch.Username != nil {
		sets = append(sets, "username = ?")
		values = append(values, *patch.Username)
	}
	if patch.AuthType != nil {
		sets = append(sets, "auth_type = ?")
		values = append(values, *patch.AuthType)
	}
	if patch.Secret != nil {
		sets = append(sets, "secret = ?")
		values = append(values, *patch.Secret)
	}
	if patch.SortOrder != nil {
		sets = append(sets, "sort_order = ?")
		values = append(values, *patch.SortOrder)
	}
	sets = append(sets, "updated_at = ?")
	values = append(values, now)
	values = append(values, idValue, userID)
	query := "UPDATE ssh_host SET " + strings.Join(sets, ", ") + " WHERE id = ? AND user_id = ?"
	if patch.ExpectedUpdatedAt != nil {
		query += " AND updated_at = ?"
		values = append(values, *patch.ExpectedUpdatedAt)
	}
	query += " RETURNING " + sshHostColumns
	out, err := sshScanHost(q.QueryRowContext(ctx, query, values...))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) && patch.ExpectedUpdatedAt != nil {
			return nil, apperr.Conflict("主机已被其他设备修改，请刷新后重试")
		}
		return nil, fmt.Errorf("更新 SSH 配置失败: %w", err)
	}
	return out, nil
}

func sshHostRemove(ctx context.Context, q sshSQL, userID, idValue string) (int64, error) {
	res, err := q.ExecContext(ctx, "DELETE FROM ssh_host WHERE user_id = ? AND id = ?", userID, idValue)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

/* ------------------------------- Known hosts ------------------------------ */

func sshKnownHostFind(ctx context.Context, q sshSQL, userID, host string, port int) (*sshKnownHostRow, error) {
	var row sshKnownHostRow
	err := q.QueryRowContext(ctx,
		"SELECT user_id, host, port, fingerprint, created_at FROM ssh_known_host WHERE user_id = ? AND host = ? AND port = ?",
		userID, host, port).Scan(&row.UserID, &row.Host, &row.Port, &row.Fingerprint, &row.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func sshKnownHostCreate(ctx context.Context, q sshSQL, userID, host string, port int, fingerprint string, now int64) error {
	_, err := q.ExecContext(ctx,
		`INSERT OR IGNORE INTO ssh_known_host (user_id, host, port, fingerprint, created_at)
		 VALUES (?, ?, ?, ?, ?)`, userID, host, port, fingerprint, now)
	return err
}

func sshKnownHostRemoveHost(ctx context.Context, q sshSQL, userID, host string, port int) error {
	_, err := q.ExecContext(ctx,
		"DELETE FROM ssh_known_host WHERE user_id = ? AND host = ? AND port = ?", userID, host, port)
	return err
}

func sshHostCountUsingTarget(ctx context.Context, q sshSQL, userID, hostKey string, port int, excludeID string) (int, error) {
	var total int
	err := q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM ssh_host
		 WHERE user_id = ? AND LOWER(TRIM(host)) = ? AND port = ? AND id <> ?`,
		userID, strings.ToLower(strings.TrimSpace(hostKey)), port, excludeID).Scan(&total)
	return total, err
}

// sshKnownHostRemoveIfUnused 仅当没有其他主机配置仍在使用该 host:port 时移除指纹。
func (s *serverState) sshKnownHostRemoveIfUnused(ctx context.Context, q sshSQL, userID, hostKey string, port int) error {
	used, err := sshHostCountUsingTarget(ctx, q, userID, hostKey, port, "")
	if err != nil {
		return err
	}
	if used > 0 {
		return nil
	}
	return sshKnownHostRemoveHost(ctx, q, userID, hostKey, port)
}

/* ------------------------------ 快捷命令分组 ------------------------------- */

const sshQuickGroupColumns = "id, user_id, title, sort_order, is_default, created_at, updated_at"

func sshScanQuickGroup(sc sshScanner) (*sshQuickGroupRow, error) {
	var row sshQuickGroupRow
	if err := sc.Scan(&row.ID, &row.UserID, &row.Title, &row.SortOrder, &row.IsDefault, &row.CreatedAt, &row.UpdatedAt); err != nil {
		return nil, err
	}
	return &row, nil
}

func sshQuickGroupListByUser(ctx context.Context, q sshSQL, userID string) ([]*sshQuickGroupRow, error) {
	rows, err := q.QueryContext(ctx,
		"SELECT "+sshQuickGroupColumns+" FROM ssh_quick_group WHERE user_id = ? ORDER BY is_default DESC, sort_order, created_at, id",
		userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*sshQuickGroupRow, 0)
	for rows.Next() {
		row, err := sshScanQuickGroup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func sshQuickGroupFindOwned(ctx context.Context, q sshSQL, userID, idValue string) (*sshQuickGroupRow, error) {
	row := q.QueryRowContext(ctx,
		"SELECT "+sshQuickGroupColumns+" FROM ssh_quick_group WHERE user_id = ? AND id = ?", userID, idValue)
	out, err := sshScanQuickGroup(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return out, err
}

func sshQuickGroupNextSortOrder(ctx context.Context, q sshSQL, userID string) (int64, error) {
	var value int64
	err := q.QueryRowContext(ctx,
		"SELECT COALESCE(MAX(sort_order), -1) + 1 FROM ssh_quick_group WHERE user_id = ?", userID).Scan(&value)
	return value, err
}

func sshQuickGroupCreate(ctx context.Context, q sshSQL, idValue, userID, title string, sortOrder int64, isDefault bool, now int64) (*sshQuickGroupRow, error) {
	def := 0
	if isDefault {
		def = 1
	}
	row := q.QueryRowContext(ctx,
		`INSERT INTO ssh_quick_group (id, user_id, title, sort_order, is_default, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING `+sshQuickGroupColumns,
		idValue, userID, title, sortOrder, def, now, now)
	out, err := sshScanQuickGroup(row)
	if err != nil {
		return nil, fmt.Errorf("创建快捷命令分组失败: %w", err)
	}
	return out, nil
}

func sshQuickGroupUpdate(ctx context.Context, q sshSQL, userID, idValue string, title *string, sortOrder *int64, now int64) (*sshQuickGroupRow, error) {
	sets := make([]string, 0, 3)
	values := make([]any, 0, 5)
	if title != nil {
		sets = append(sets, "title = ?")
		values = append(values, *title)
	}
	if sortOrder != nil {
		sets = append(sets, "sort_order = ?")
		values = append(values, *sortOrder)
	}
	sets = append(sets, "updated_at = ?")
	values = append(values, now)
	values = append(values, idValue, userID)
	out, err := sshScanQuickGroup(q.QueryRowContext(ctx,
		"UPDATE ssh_quick_group SET "+strings.Join(sets, ", ")+" WHERE id = ? AND user_id = ? RETURNING "+sshQuickGroupColumns,
		values...))
	if err != nil {
		return nil, fmt.Errorf("更新快捷命令分组失败: %w", err)
	}
	return out, nil
}

func sshQuickGroupRemove(ctx context.Context, q sshSQL, userID, idValue string) (int64, error) {
	res, err := q.ExecContext(ctx, "DELETE FROM ssh_quick_group WHERE user_id = ? AND id = ?", userID, idValue)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

/* ------------------------------- 快捷命令 --------------------------------- */

const sshQuickCommandColumns = "id, user_id, group_id, title, command, enter, sort_order, created_at, updated_at"

func sshScanQuickCommand(sc sshScanner) (*sshQuickCommandRow, error) {
	var row sshQuickCommandRow
	if err := sc.Scan(&row.ID, &row.UserID, &row.GroupID, &row.Title, &row.Command, &row.Enter, &row.SortOrder, &row.CreatedAt, &row.UpdatedAt); err != nil {
		return nil, err
	}
	return &row, nil
}

func sshQuickCommandListByUser(ctx context.Context, q sshSQL, userID string) ([]*sshQuickCommandRow, error) {
	rows, err := q.QueryContext(ctx,
		"SELECT "+sshQuickCommandColumns+" FROM ssh_quick_command WHERE user_id = ? ORDER BY sort_order, created_at, id",
		userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*sshQuickCommandRow, 0)
	for rows.Next() {
		row, err := sshScanQuickCommand(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func sshQuickCommandFindOwned(ctx context.Context, q sshSQL, userID, idValue string) (*sshQuickCommandRow, error) {
	row := q.QueryRowContext(ctx,
		"SELECT "+sshQuickCommandColumns+" FROM ssh_quick_command WHERE user_id = ? AND id = ?", userID, idValue)
	out, err := sshScanQuickCommand(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return out, err
}

func sshQuickCommandNextSortOrder(ctx context.Context, q sshSQL, groupID string) (int64, error) {
	var value int64
	err := q.QueryRowContext(ctx,
		"SELECT COALESCE(MAX(sort_order), -1) + 1 FROM ssh_quick_command WHERE group_id = ?", groupID).Scan(&value)
	return value, err
}

func sshQuickCommandCreate(ctx context.Context, q sshSQL, row *sshQuickCommandRow) (*sshQuickCommandRow, error) {
	enter := 0
	if row.Enter != 0 {
		enter = 1
	}
	out, err := sshScanQuickCommand(q.QueryRowContext(ctx,
		`INSERT INTO ssh_quick_command
		   (id, user_id, group_id, title, command, enter, sort_order, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING `+sshQuickCommandColumns,
		row.ID, row.UserID, row.GroupID, row.Title, row.Command, enter, row.SortOrder, row.CreatedAt, row.UpdatedAt))
	if err != nil {
		return nil, fmt.Errorf("创建快捷命令失败: %w", err)
	}
	return out, nil
}

type sshQuickCommandPatch struct {
	GroupID   *string
	Title     *string
	Command   *string
	Enter     *bool
	SortOrder *int64
}

func sshQuickCommandUpdate(ctx context.Context, q sshSQL, userID, idValue string, patch sshQuickCommandPatch, now int64) (*sshQuickCommandRow, error) {
	sets := make([]string, 0, 6)
	values := make([]any, 0, 8)
	if patch.GroupID != nil {
		sets = append(sets, "group_id = ?")
		values = append(values, *patch.GroupID)
	}
	if patch.Title != nil {
		sets = append(sets, "title = ?")
		values = append(values, *patch.Title)
	}
	if patch.Command != nil {
		sets = append(sets, "command = ?")
		values = append(values, *patch.Command)
	}
	if patch.Enter != nil {
		sets = append(sets, "enter = ?")
		if *patch.Enter {
			values = append(values, 1)
		} else {
			values = append(values, 0)
		}
	}
	if patch.SortOrder != nil {
		sets = append(sets, "sort_order = ?")
		values = append(values, *patch.SortOrder)
	}
	sets = append(sets, "updated_at = ?")
	values = append(values, now)
	values = append(values, idValue, userID)
	out, err := sshScanQuickCommand(q.QueryRowContext(ctx,
		"UPDATE ssh_quick_command SET "+strings.Join(sets, ", ")+" WHERE id = ? AND user_id = ? RETURNING "+sshQuickCommandColumns,
		values...))
	if err != nil {
		return nil, fmt.Errorf("更新快捷命令失败: %w", err)
	}
	return out, nil
}

func sshQuickCommandRemove(ctx context.Context, q sshSQL, userID, idValue string) (int64, error) {
	res, err := q.ExecContext(ctx, "DELETE FROM ssh_quick_command WHERE user_id = ? AND id = ?", userID, idValue)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

/* --------------------------------- 历史 ----------------------------------- */

func sshHistoryListByUser(ctx context.Context, q sshSQL, userID string, limit int) ([]*sshHistoryRow, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT id, user_id, command, created_at FROM ssh_history_command
		 WHERE user_id = ? ORDER BY created_at DESC, id DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*sshHistoryRow, 0, limit)
	for rows.Next() {
		var row sshHistoryRow
		if err := rows.Scan(&row.ID, &row.UserID, &row.Command, &row.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, &row)
	}
	return out, rows.Err()
}

func sshHistoryAdd(ctx context.Context, q sshSQL, idValue, userID, command string, now int64) error {
	if _, err := q.ExecContext(ctx,
		"DELETE FROM ssh_history_command WHERE user_id = ? AND command = ?", userID, command); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx,
		"INSERT INTO ssh_history_command (id, user_id, command, created_at) VALUES (?, ?, ?, ?)",
		idValue, userID, command, now)
	return err
}

func sshHistoryPrune(ctx context.Context, q sshSQL, userID string, keep int) error {
	_, err := q.ExecContext(ctx,
		`DELETE FROM ssh_history_command
		 WHERE user_id = ?
		   AND id NOT IN (
		     SELECT id FROM ssh_history_command
		     WHERE user_id = ?
		     ORDER BY created_at DESC, id DESC
		     LIMIT ?
		   )`, userID, userID, keep)
	return err
}
