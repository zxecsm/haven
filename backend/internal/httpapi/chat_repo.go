package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/utils/batch"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

type chatDBTX interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type chatRepo struct {
	q chatDBTX
}

func (s *serverState) chatRepo() *chatRepo {
	return &chatRepo{q: s.db.SQL}
}

func chatTxRepo(tx *sql.Tx) *chatRepo {
	return &chatRepo{q: tx}
}

func chatEscapeLike(value string) string {
	var b strings.Builder
	for _, r := range value {
		if r == '\\' || r == '%' || r == '_' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

const chatThreadRank = `CASE
  WHEN t.peer_id = t.user_id THEN 0
  WHEN t.pinned_at IS NOT NULL THEN 1
  ELSE 2
END`

const chatThreadFilter = `
  WHERE t.user_id = ?
    AND ((t.peer_id IS NULL OR t.peer_id <> t.user_id) OR ? = '')
    AND (
      ? = ''
      OR c.name LIKE ? ESCAPE '\'
      OR p.username LIKE ? ESCAPE '\'
      OR p.display_name LIKE ? ESCAPE '\'
      OR COALESCE(f.remark, '') LIKE ? ESCAPE '\'
      OR COALESCE((
        SELECT pm.nickname FROM chat_member pm
        JOIN chat_member vm ON vm.conversation_id = pm.conversation_id
          AND vm.user_id = t.user_id AND vm.left_at IS NULL
        JOIN chat_conversation gc ON gc.id = pm.conversation_id AND gc.type = 'group'
        WHERE pm.user_id = t.peer_id AND pm.left_at IS NULL AND pm.nickname <> ''
        ORDER BY pm.joined_at DESC, pm.conversation_id DESC LIMIT 1
      ), '') LIKE ? ESCAPE '\'
    )
`

const chatThreadSelect = `
  SELECT
    t.conversation_id, t.peer_id, t.last_message_at, t.unread,
    t.pinned_at, ` + chatThreadRank + ` AS sort_rank,
    t.last_message_kind, t.last_message_preview, t.last_message_from,
    c.type AS conversation_type, c.name AS conversation_name,
    c.avatar AS conversation_avatar, c.announcement, c.owner_id, c.member_count,
    c.created_at AS conversation_created_at, c.updated_at AS conversation_updated_at,
    cm.role,
    CASE WHEN c.type = 'direct' THEN COALESCE(f.muted, 0) ELSE cm.muted END AS muted,
    p.username AS peer_username, p.display_name AS peer_display_name,
    p.avatar AS peer_avatar, p.stealth AS peer_stealth, p.updated_at AS peer_updated_at,
    COALESCE((
      SELECT pm.nickname FROM chat_member pm
      JOIN chat_member vm ON vm.conversation_id = pm.conversation_id
        AND vm.user_id = t.user_id AND vm.left_at IS NULL
      JOIN chat_conversation gc ON gc.id = pm.conversation_id AND gc.type = 'group'
      WHERE pm.user_id = t.peer_id AND pm.left_at IS NULL AND pm.nickname <> ''
      ORDER BY pm.joined_at DESC, pm.conversation_id DESC LIMIT 1
    ), '') AS peer_group_nickname,
    COALESCE(f.remark, '') AS remark,
    m.id AS m_id, m.from_id AS m_from_id, m.type AS m_type,
    m.content AS m_content, m.meta AS m_meta, m.duration AS m_duration,
    m.reply_to_id AS m_reply_to_id,
    m.created_at AS m_created_at,
    su.display_name AS m_from_name, su.username AS m_from_username,
    COALESCE(sm.nickname, '') AS m_from_nickname,
    COALESCE(sf.remark, '') AS m_from_remark,
    su.avatar AS m_from_avatar,
    su.updated_at AS m_from_updated_at
  FROM chat_thread t
  JOIN chat_conversation c ON c.id = t.conversation_id
  JOIN chat_member cm ON cm.conversation_id = t.conversation_id AND cm.user_id = t.user_id
  LEFT JOIN user p ON p.id = t.peer_id
  LEFT JOIN friendship f ON f.user_id = t.user_id AND f.friend_id = t.peer_id
  LEFT JOIN chat_message m ON m.id = t.last_message_id
  LEFT JOIN user su ON su.id = m.from_id
  LEFT JOIN chat_member sm ON sm.conversation_id = t.conversation_id
    AND sm.user_id = m.from_id AND sm.left_at IS NULL
  LEFT JOIN friendship sf ON sf.user_id = t.user_id AND sf.friend_id = m.from_id
`

func chatScanConversationListRow(scanner interface{ Scan(...any) error }) (*chatConversationListRow, error) {
	var row chatConversationListRow
	err := scanner.Scan(
		&row.ConversationID, &row.PeerID, &row.LastMessageAt, &row.Unread,
		&row.PinnedAt, &row.SortRank,
		&row.LastMessageKind, &row.LastMessagePreview, &row.LastMessageFrom,
		&row.ConversationType, &row.ConversationName,
		&row.ConversationAvatar, &row.Announcement, &row.OwnerID, &row.MemberCount,
		&row.ConversationCreatedAt, &row.ConversationUpdatedAt,
		&row.Role, &row.Muted,
		&row.PeerUsername, &row.PeerDisplayName,
		&row.PeerAvatar, &row.PeerStealth, &row.PeerUpdatedAt,
		&row.PeerGroupNickname, &row.Remark,
		&row.MID, &row.MFromID, &row.MType,
		&row.MContent, &row.MMeta, &row.MDuration,
		&row.MReplyToID, &row.MCreatedAt,
		&row.MFromName, &row.MFromUsername,
		&row.MFromNickname, &row.MFromRemark,
		&row.MFromAvatar, &row.MFromUpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func chatScanMessage(scanner interface{ Scan(...any) error }) (*chatMessageRow, error) {
	var row chatMessageRow
	err := scanner.Scan(
		&row.Rowid, &row.ID, &row.ConversationID, &row.FromID, &row.Type,
		&row.Content, &row.Meta, &row.Duration, &row.ReplyToID, &row.CreatedAt, &row.ReadAt,
	)
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func chatScanThread(scanner interface{ Scan(...any) error }) (*chatThreadRow, error) {
	var row chatThreadRow
	err := scanner.Scan(
		&row.UserID, &row.ConversationID, &row.PeerID, &row.LastMessageID, &row.LastMessageAt,
		&row.LastMessageKind, &row.LastMessagePreview, &row.LastMessageFrom, &row.Unread,
		&row.LastReadAt, &row.LastReadID, &row.ClearedAt, &row.ClearedID, &row.PinnedAt, &row.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func chatScanMember(scanner interface{ Scan(...any) error }) (*chatMemberRow, error) {
	var row chatMemberRow
	err := scanner.Scan(
		&row.ConversationID, &row.UserID, &row.Role, &row.Muted, &row.Nickname,
		&row.JoinedAt, &row.JoinedRowid, &row.LeftAt, &row.LastReadAt, &row.LastReadID,
	)
	if err != nil {
		return nil, err
	}
	return &row, nil
}

/* ----------------------------- conversations ----------------------------- */

func (r *chatRepo) findConversation(ctx context.Context, convID string) (*chatConversationRow, error) {
	var c chatConversationRow
	err := r.q.QueryRowContext(ctx,
		`SELECT id, type, name, avatar, announcement, owner_id, direct_key, member_count, created_at, updated_at
		 FROM chat_conversation WHERE id = ?`, convID).
		Scan(&c.ID, &c.Type, &c.Name, &c.Avatar, &c.Announcement, &c.OwnerID, &c.DirectKey,
			&c.MemberCount, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (r *chatRepo) findDirectConversation(ctx context.Context, a, b string) (*chatConversationRow, error) {
	var c chatConversationRow
	err := r.q.QueryRowContext(ctx,
		`SELECT id, type, name, avatar, announcement, owner_id, direct_key, member_count, created_at, updated_at
		 FROM chat_conversation WHERE direct_key = ? AND type = 'direct'`, chatDirectKey(a, b)).
		Scan(&c.ID, &c.Type, &c.Name, &c.Avatar, &c.Announcement, &c.OwnerID, &c.DirectKey,
			&c.MemberCount, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (r *chatRepo) insertConversation(ctx context.Context, c *chatConversationRow) error {
	var owner any
	if c.OwnerID.Valid {
		owner = c.OwnerID.String
	}
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO chat_conversation
		   (id, type, name, avatar, announcement, owner_id, direct_key, member_count, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.Type, c.Name, c.Avatar, c.Announcement, owner, c.DirectKey, c.MemberCount, c.CreatedAt, c.UpdatedAt)
	return err
}

type chatConversationPatch struct {
	Name         *string
	Avatar       *string
	Announcement *string
	OwnerID      *string
	MemberCount  *int64
	Now          int64
}

func (r *chatRepo) updateConversation(ctx context.Context, convID string, patch chatConversationPatch) error {
	sets := make([]string, 0, 6)
	args := make([]any, 0, 7)
	if patch.Name != nil {
		sets = append(sets, "name = ?")
		args = append(args, *patch.Name)
	}
	if patch.Avatar != nil {
		sets = append(sets, "avatar = ?")
		args = append(args, *patch.Avatar)
	}
	if patch.Announcement != nil {
		sets = append(sets, "announcement = ?")
		args = append(args, *patch.Announcement)
	}
	if patch.OwnerID != nil {
		sets = append(sets, "owner_id = ?")
		args = append(args, *patch.OwnerID)
	}
	if patch.MemberCount != nil {
		sets = append(sets, "member_count = ?")
		args = append(args, *patch.MemberCount)
	}
	now := patch.Now
	if now == 0 {
		now = timeutil.NowMs()
	}
	sets = append(sets, "updated_at = ?")
	args = append(args, now)
	args = append(args, convID)
	_, err := r.q.ExecContext(ctx,
		"UPDATE chat_conversation SET "+strings.Join(sets, ", ")+" WHERE id = ?", args...)
	return err
}

func (r *chatRepo) deleteConversation(ctx context.Context, convID string) (int64, error) {
	res, err := r.q.ExecContext(ctx, "DELETE FROM chat_conversation WHERE id = ?", convID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// deleteConversationData 在事务内删除群会话及其全部关联数据。
func (r *chatRepo) deleteConversationData(ctx context.Context, convID string) error {
	for _, stmt := range []string{
		"DELETE FROM chat_draft WHERE conversation_id = ?",
		"DELETE FROM chat_thread WHERE conversation_id = ?",
		"DELETE FROM chat_member WHERE conversation_id = ?",
		"DELETE FROM chat_message WHERE conversation_id = ?",
		"DELETE FROM chat_conversation WHERE id = ?",
	} {
		if _, err := r.q.ExecContext(ctx, stmt, convID); err != nil {
			return err
		}
	}
	return nil
}

func (r *chatRepo) countOwnedGroups(ctx context.Context, userID string) (int64, error) {
	var total int64
	err := r.q.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM chat_conversation WHERE type = 'group' AND owner_id = ?", userID).Scan(&total)
	return total, err
}

/* -------------------------------- members -------------------------------- */

func (r *chatRepo) findMember(ctx context.Context, convID, userID string) (*chatMemberRow, error) {
	row, err := chatScanMember(r.q.QueryRowContext(ctx,
		`SELECT conversation_id, user_id, role, muted, nickname, joined_at, joined_rowid, left_at, last_read_at, last_read_id
		 FROM chat_member WHERE conversation_id = ? AND user_id = ?`, convID, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return row, err
}

func (r *chatRepo) findActiveMember(ctx context.Context, convID, userID string) (*chatMemberRow, error) {
	row, err := chatScanMember(r.q.QueryRowContext(ctx,
		`SELECT conversation_id, user_id, role, muted, nickname, joined_at, joined_rowid, left_at, last_read_at, last_read_id
		 FROM chat_member WHERE conversation_id = ? AND user_id = ? AND left_at IS NULL`, convID, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return row, err
}

func (r *chatRepo) insertMember(ctx context.Context, convID, userID, role string, now int64) error {
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO chat_member (conversation_id, user_id, role, muted, joined_at, joined_rowid)
		 VALUES (?, ?, ?, 0, ?, (SELECT COALESCE(MAX(rowid), 0) FROM chat_message))
		 ON CONFLICT (conversation_id, user_id) DO UPDATE SET
		   role = excluded.role,
		   muted = 0,
		   nickname = '',
		   joined_at = excluded.joined_at,
		   joined_rowid = excluded.joined_rowid,
		   left_at = NULL`,
		convID, userID, role, now)
	return err
}

func (r *chatRepo) setMemberRole(ctx context.Context, convID, userID, role string) error {
	_, err := r.q.ExecContext(ctx,
		"UPDATE chat_member SET role = ? WHERE conversation_id = ? AND user_id = ?", role, convID, userID)
	return err
}

func (r *chatRepo) setMemberMuted(ctx context.Context, convID, userID string, muted bool) error {
	v := 0
	if muted {
		v = 1
	}
	_, err := r.q.ExecContext(ctx,
		"UPDATE chat_member SET muted = ? WHERE conversation_id = ? AND user_id = ?", v, convID, userID)
	return err
}

func (r *chatRepo) setMemberNickname(ctx context.Context, convID, userID, nickname string) (int64, error) {
	res, err := r.q.ExecContext(ctx,
		`UPDATE chat_member SET nickname = ? WHERE conversation_id = ? AND user_id = ? AND left_at IS NULL`,
		nickname, convID, userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (r *chatRepo) findMemberNickname(ctx context.Context, convID, userID string) (string, error) {
	var nickname string
	err := r.q.QueryRowContext(ctx,
		`SELECT nickname FROM chat_member WHERE conversation_id = ? AND user_id = ? AND left_at IS NULL`,
		convID, userID).Scan(&nickname)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return nickname, err
}

func (r *chatRepo) sharedGroupNickname(ctx context.Context, viewerID, targetID string) (string, error) {
	if viewerID == "" || targetID == "" {
		return "", nil
	}
	var nickname string
	err := r.q.QueryRowContext(ctx,
		`SELECT pm.nickname FROM chat_member pm
		 JOIN chat_member vm ON vm.conversation_id = pm.conversation_id
		   AND vm.user_id = ? AND vm.left_at IS NULL
		 JOIN chat_conversation gc ON gc.id = pm.conversation_id AND gc.type = 'group'
		 WHERE pm.user_id = ? AND pm.left_at IS NULL AND pm.nickname <> ''
		 ORDER BY pm.joined_at DESC, pm.conversation_id DESC LIMIT 1`,
		viewerID, targetID).Scan(&nickname)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return nickname, err
}

func (r *chatRepo) markMemberLeft(ctx context.Context, convID, userID string, now int64) error {
	_, err := r.q.ExecContext(ctx,
		"UPDATE chat_member SET left_at = ?, role = 'member' WHERE conversation_id = ? AND user_id = ?",
		now, convID, userID)
	return err
}

func (r *chatRepo) listActiveMemberIDs(ctx context.Context, convID string) ([]string, error) {
	rows, err := r.q.QueryContext(ctx,
		"SELECT user_id FROM chat_member WHERE conversation_id = ? AND left_at IS NULL", convID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, err
		}
		out = append(out, uid)
	}
	return out, rows.Err()
}

func (r *chatRepo) countActiveMembers(ctx context.Context, convID string) (int64, error) {
	var total int64
	err := r.q.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM chat_member WHERE conversation_id = ? AND left_at IS NULL", convID).Scan(&total)
	return total, err
}

func (r *chatRepo) listMembers(ctx context.Context, convID string) ([]chatMemberUserRow, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT cm.conversation_id, cm.user_id, cm.role, cm.muted, cm.nickname,
		        cm.joined_at, cm.joined_rowid, cm.left_at, cm.last_read_at, cm.last_read_id,
		        u.username, u.display_name, u.avatar, u.stealth, u.updated_at
		 FROM chat_member cm
		 JOIN user u ON u.id = cm.user_id
		 WHERE cm.conversation_id = ? AND cm.left_at IS NULL
		 ORDER BY CASE cm.role WHEN 'owner' THEN 0 ELSE 1 END,
		          cm.joined_at ASC`, convID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]chatMemberUserRow, 0)
	for rows.Next() {
		var row chatMemberUserRow
		if err := rows.Scan(
			&row.ConversationID, &row.UserID, &row.Role, &row.Muted, &row.Nickname,
			&row.JoinedAt, &row.JoinedRowid, &row.LeftAt, &row.LastReadAt, &row.LastReadID,
			&row.Username, &row.DisplayName, &row.Avatar, &row.Stealth, &row.UserUpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

/* -------------------------------- messages -------------------------------- */

func (r *chatRepo) findMessage(ctx context.Context, msgID string) (*chatMessageRow, error) {
	row, err := chatScanMessage(r.q.QueryRowContext(ctx,
		`SELECT rowid, id, conversation_id, from_id, type, content, meta, duration, reply_to_id, created_at, read_at
		 FROM chat_message WHERE id = ?`, msgID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return row, err
}

func (r *chatRepo) insertMessage(ctx context.Context, input chatMessageRow) (*chatMessageRow, error) {
	var fromID any
	if input.FromID.Valid {
		fromID = input.FromID.String
	}
	var replyTo any
	if input.ReplyToID.Valid && input.ReplyToID.String != "" {
		replyTo = input.ReplyToID.String
	}
	if _, err := r.q.ExecContext(ctx,
		`INSERT INTO chat_message
		   (id, conversation_id, from_id, type, content, meta, duration, reply_to_id, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		input.ID, input.ConversationID, fromID, input.Type, input.Content,
		input.Meta, input.Duration, replyTo, input.CreatedAt); err != nil {
		return nil, err
	}
	return r.findMessage(ctx, input.ID)
}

func (r *chatRepo) findMessagesByIDs(ctx context.Context, ids []string) ([]chatMessageRow, error) {
	unique := chatUniqueNonEmpty(ids)
	if len(unique) == 0 {
		return nil, nil
	}
	out := make([]chatMessageRow, 0, len(unique))
	for _, chunk := range batch.Chunk(unique, 500) {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, len(chunk))
		for i, item := range chunk {
			args[i] = item
		}
		rows, err := r.q.QueryContext(ctx,
			`SELECT rowid, id, conversation_id, from_id, type, content, meta, duration, reply_to_id, created_at, read_at
			 FROM chat_message WHERE id IN (`+placeholders+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			row, err := chatScanMessage(rows)
			if err != nil {
				_ = rows.Close()
				return nil, err
			}
			out = append(out, *row)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return out, nil
}

func (r *chatRepo) findRepliesTo(ctx context.Context, messageIDs []string) ([]chatMessageRow, error) {
	unique := chatUniqueNonEmpty(messageIDs)
	if len(unique) == 0 {
		return nil, nil
	}
	out := make([]chatMessageRow, 0)
	for _, chunk := range batch.Chunk(unique, 500) {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, len(chunk))
		for i, item := range chunk {
			args[i] = item
		}
		rows, err := r.q.QueryContext(ctx,
			`SELECT rowid, id, conversation_id, from_id, type, content, meta, duration, reply_to_id, created_at, read_at
			 FROM chat_message WHERE reply_to_id IN (`+placeholders+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			row, err := chatScanMessage(rows)
			if err != nil {
				_ = rows.Close()
				return nil, err
			}
			out = append(out, *row)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	// Stable sort by created_at then id ASC (matching old repo).
	for i := 1; i < len(out); i++ {
		for j := i; j > 0; j-- {
			a, b := out[j-1], out[j]
			if a.CreatedAt < b.CreatedAt || (a.CreatedAt == b.CreatedAt && a.ID <= b.ID) {
				break
			}
			out[j-1], out[j] = out[j], out[j-1]
		}
	}
	return out, nil
}

func (r *chatRepo) deleteMessagesByIDs(ctx context.Context, ids []string) (int64, error) {
	unique := chatUniqueNonEmpty(ids)
	var changes int64
	for _, chunk := range batch.Chunk(unique, 500) {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, len(chunk))
		for i, item := range chunk {
			args[i] = item
		}
		res, err := r.q.ExecContext(ctx, `DELETE FROM chat_message WHERE id IN (`+placeholders+`)`, args...)
		if err != nil {
			return changes, err
		}
		n, _ := res.RowsAffected()
		changes += n
	}
	return changes, nil
}

func (r *chatRepo) deleteMessagesByConversation(ctx context.Context, convID string) (int64, error) {
	res, err := r.q.ExecContext(ctx, `DELETE FROM chat_message WHERE conversation_id = ?`, convID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (r *chatRepo) listFullyClearedMessages(ctx context.Context, convID string, limit int) ([]chatMessageRow, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT m.rowid, m.id, m.conversation_id, m.from_id, m.type, m.content, m.meta,
		        m.duration, m.reply_to_id, m.created_at, m.read_at
		 FROM chat_message m
		 WHERE m.conversation_id = ?
		   AND NOT EXISTS (
		     SELECT 1 FROM chat_message r WHERE r.reply_to_id = m.id
		   )
		   AND NOT EXISTS (
		     SELECT 1 FROM chat_member cm
		     WHERE cm.conversation_id = m.conversation_id
		       AND cm.left_at IS NULL
		       AND m.rowid > cm.joined_rowid
		       AND NOT EXISTS (
		         SELECT 1 FROM chat_thread t
		         WHERE t.user_id = cm.user_id
		           AND t.conversation_id = m.conversation_id
		           AND t.cleared_at IS NOT NULL
		           AND (
		             m.created_at < t.cleared_at
		             OR (m.created_at = t.cleared_at AND m.id <= COALESCE(t.cleared_id, ''))
		           )
		       )
		   )
		 ORDER BY m.created_at ASC, m.id ASC
		 LIMIT ?`, convID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]chatMessageRow, 0)
	for rows.Next() {
		row, err := chatScanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *row)
	}
	return out, rows.Err()
}

func (r *chatRepo) listConversationIDsWithMessages(ctx context.Context) ([]string, error) {
	rows, err := r.q.QueryContext(ctx, "SELECT DISTINCT conversation_id FROM chat_message")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var idValue string
		if err := rows.Scan(&idValue); err != nil {
			return nil, err
		}
		out = append(out, idValue)
	}
	return out, rows.Err()
}

func (r *chatRepo) recallMessage(ctx context.Context, msgID, content string) (int64, error) {
	res, err := r.q.ExecContext(ctx,
		`UPDATE chat_message SET type = 'system', content = ?, meta = '', duration = 0
		 WHERE id = ? AND type <> 'system'`, content, msgID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (r *chatRepo) latestVisibleMessage(ctx context.Context, userID, convID string) (*chatMessageRow, error) {
	row, err := chatScanMessage(r.q.QueryRowContext(ctx,
		`SELECT m.rowid, m.id, m.conversation_id, m.from_id, m.type, m.content, m.meta,
		        m.duration, m.reply_to_id, m.created_at, m.read_at
		 FROM chat_message m
		 JOIN chat_member cm ON cm.conversation_id = m.conversation_id
		   AND cm.user_id = ? AND cm.left_at IS NULL
		 LEFT JOIN chat_thread t ON t.user_id = cm.user_id AND t.conversation_id = m.conversation_id
		 WHERE m.conversation_id = ? AND m.rowid > cm.joined_rowid
		   AND (t.cleared_at IS NULL OR m.created_at > t.cleared_at
		        OR (m.created_at = t.cleared_at AND m.id > COALESCE(t.cleared_id, '')))
		 ORDER BY m.created_at DESC, m.id DESC LIMIT 1`, userID, convID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return row, err
}

func chatWatermarkArg(w chatWatermark) any {
	if !w.At.Valid {
		return nil
	}
	return w.At.Int64
}

func (r *chatRepo) listMessages(ctx context.Context, convID string, watermark chatWatermark, query chatMessageQuery, minRowid int64) ([]chatMessageRow, error) {
	keyword := noteTrimSpace(query.Q)
	pattern := "%" + chatEscapeLike(keyword) + "%"
	var before, from, to any
	var beforeID string
	if query.Before != nil {
		before = *query.Before
		beforeID = query.BeforeID
	}
	if query.From != nil {
		from = *query.From
	}
	if query.To != nil {
		to = *query.To
	}
	at := chatWatermarkArg(watermark)
	args := []any{
		convID, minRowid,
		at, at, at, watermark.ID,
		before, before, before, beforeID,
		from, from,
		to, to,
		keyword, pattern,
		query.Limit,
	}
	rows, err := r.q.QueryContext(ctx,
		`SELECT rowid, id, conversation_id, from_id, type, content, meta, duration, reply_to_id, created_at, read_at
		 FROM chat_message
		 WHERE conversation_id = ?
		   AND rowid > ?
		   AND (? IS NULL OR created_at > ? OR (created_at = ? AND id > ?))
		   AND (? IS NULL OR created_at < ? OR (created_at = ? AND id < ?))
		   AND (? IS NULL OR created_at >= ?)
		   AND (? IS NULL OR created_at <= ?)
		   AND (? = '' OR (type = 'text' AND content LIKE ? ESCAPE '\'))
		 ORDER BY created_at DESC, id DESC
		 LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]chatMessageRow, 0)
	for rows.Next() {
		row, err := chatScanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *row)
	}
	return out, rows.Err()
}

func (r *chatRepo) listMessagesAfter(ctx context.Context, convID string, watermark chatWatermark, after int64, afterID string, limit int, minRowid int64) ([]chatMessageRow, error) {
	at := chatWatermarkArg(watermark)
	rows, err := r.q.QueryContext(ctx,
		`SELECT rowid, id, conversation_id, from_id, type, content, meta, duration, reply_to_id, created_at, read_at
		 FROM chat_message
		 WHERE conversation_id = ?
		   AND rowid > ?
		   AND (? IS NULL OR created_at > ? OR (created_at = ? AND id > ?))
		   AND (created_at > ? OR (? <> '' AND created_at = ? AND id > ?))
		 ORDER BY created_at ASC, id ASC
		 LIMIT ?`,
		convID, minRowid,
		at, at, at, watermark.ID,
		after, afterID, after, afterID,
		limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]chatMessageRow, 0)
	for rows.Next() {
		row, err := chatScanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *row)
	}
	return out, rows.Err()
}

func (r *chatRepo) countByContent(ctx context.Context, content string) (int64, error) {
	var total int64
	err := r.q.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM chat_message WHERE type NOT IN ('text', 'system') AND content = ?", content).Scan(&total)
	return total, err
}

func (r *chatRepo) countByAvatar(ctx context.Context, content string) (int64, error) {
	var total int64
	err := r.q.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM chat_conversation WHERE avatar <> '' AND avatar = ?", content).Scan(&total)
	return total, err
}

func (r *chatRepo) fileContentsInConversation(ctx context.Context, convID string) ([]string, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT DISTINCT content FROM chat_message WHERE conversation_id = ? AND type NOT IN ('text', 'system')`, convID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var content string
		if err := rows.Scan(&content); err != nil {
			return nil, err
		}
		out = append(out, content)
	}
	return out, rows.Err()
}

func (r *chatRepo) userCanAccessContent(ctx context.Context, userID, content string) (bool, error) {
	var one int
	err := r.q.QueryRowContext(ctx,
		`SELECT 1 FROM chat_message m
		 JOIN chat_member cm ON cm.conversation_id = m.conversation_id
		 LEFT JOIN chat_thread t ON t.user_id = cm.user_id AND t.conversation_id = m.conversation_id
		 WHERE m.content = ? AND m.type NOT IN ('text', 'system')
		   AND cm.user_id = ? AND cm.left_at IS NULL
		   AND m.rowid > cm.joined_rowid
		   AND (t.cleared_at IS NULL OR m.created_at > t.cleared_at
		        OR (m.created_at = t.cleared_at AND m.id > COALESCE(t.cleared_id, '')))
		 LIMIT 1`, content, userID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (r *chatRepo) userCanAccessAvatar(ctx context.Context, userID, content string) (bool, error) {
	var one int
	err := r.q.QueryRowContext(ctx,
		`SELECT 1 FROM chat_conversation c
		 JOIN chat_member cm ON cm.conversation_id = c.id
		 WHERE c.avatar = ? AND cm.user_id = ? AND cm.left_at IS NULL
		 LIMIT 1`, content, userID).Scan(&one)
	// 群头像属于会话资料，不因个人清空聊天记录而失效。
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

/* -------------------------------- threads -------------------------------- */

func (r *chatRepo) ensureThread(ctx context.Context, userID, convID string, peerID *string, now int64) error {
	var peer any
	if peerID != nil {
		peer = *peerID
	}
	_, err := r.q.ExecContext(ctx,
		`INSERT OR IGNORE INTO chat_thread
		   (user_id, conversation_id, peer_id, last_message_id, last_message_at, unread, updated_at)
		 VALUES (?, ?, ?, NULL, 0, 0, ?)`, userID, convID, peer, now)
	return err
}

func (r *chatRepo) touchThreads(ctx context.Context, convID string, memberIDs []string, direct bool, messageID string, at int64, senderID *string) error {
	if len(memberIDs) == 0 {
		return nil
	}
	for _, chunk := range batch.Chunk(memberIDs, 500) {
		values := make([]string, 0, len(chunk))
		args := make([]any, 0, len(chunk)*7)
		for _, userID := range chunk {
			var peer any
			if direct {
				peer = userID
				for _, other := range memberIDs {
					if other != userID {
						peer = other
						break
					}
				}
			}
			delta := 0
			if senderID != nil && *senderID != "" && userID != *senderID {
				delta = 1
			}
			values = append(values, "(?,?,?,?,?,?,?)")
			args = append(args, userID, convID, peer, messageID, at, delta, at)
		}
		if _, err := r.q.ExecContext(ctx,
			`INSERT INTO chat_thread
			   (user_id, conversation_id, peer_id, last_message_id, last_message_at, unread, updated_at)
			 VALUES `+strings.Join(values, ", ")+`
			 ON CONFLICT (user_id, conversation_id) DO UPDATE SET
			   last_message_id = excluded.last_message_id,
			   last_message_at = excluded.last_message_at,
			   last_message_kind = '',
			   last_message_preview = '',
			   last_message_from = '',
			   unread = chat_thread.unread + excluded.unread,
			   updated_at = excluded.updated_at`, args...); err != nil {
			return err
		}
	}
	return nil
}

func (r *chatRepo) markThreadRead(ctx context.Context, userID, convID string, now int64) error {
	thread, err := r.findThread(ctx, userID, convID)
	if err != nil {
		return err
	}
	latest, err := r.latestVisibleMessage(ctx, userID, convID)
	if err != nil {
		return err
	}
	var readAt int64 = now
	readID := ""
	if thread != nil && latest != nil {
		clearedAt := thread.ClearedAt
		clearedID := ""
		if thread.ClearedID.Valid {
			clearedID = thread.ClearedID.String
		}
		visible := !clearedAt.Valid || latest.CreatedAt > clearedAt.Int64 ||
			(latest.CreatedAt == clearedAt.Int64 && latest.ID > clearedID)
		if visible {
			readAt = latest.CreatedAt
			readID = latest.ID
		}
	}
	_, err = r.q.ExecContext(ctx,
		`UPDATE chat_thread SET unread = 0, last_read_at = ?, last_read_id = ?, updated_at = ?
		 WHERE user_id = ? AND conversation_id = ?`, readAt, readID, now, userID, convID)
	return err
}

func (r *chatRepo) markAllThreadsRead(ctx context.Context, userID string, now int64) (int64, error) {
	rows, err := r.q.QueryContext(ctx,
		"SELECT conversation_id FROM chat_thread WHERE user_id = ? AND unread > 0", userID)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var convID string
		if err := rows.Scan(&convID); err != nil {
			_ = rows.Close()
			return 0, err
		}
		ids = append(ids, convID)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	_ = rows.Close()
	for _, convID := range ids {
		if err := r.markThreadRead(ctx, userID, convID, now); err != nil {
			return 0, err
		}
	}
	return int64(len(ids)), nil
}

func (r *chatRepo) setThreadPinned(ctx context.Context, userID, convID string, pinnedAt *int64) (int64, error) {
	var value any
	if pinnedAt != nil {
		value = *pinnedAt
	}
	res, err := r.q.ExecContext(ctx,
		"UPDATE chat_thread SET pinned_at = ? WHERE user_id = ? AND conversation_id = ?", value, userID, convID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (r *chatRepo) clearThread(ctx context.Context, userID, convID string, clearedAt int64, clearedID, preview string, now int64) error {
	_, err := r.q.ExecContext(ctx,
		`UPDATE chat_thread SET
		   cleared_at = ?, cleared_id = ?,
		   last_message_at = ?,
		   last_read_at = ?, last_read_id = ?,
		   last_message_id = NULL,
		   last_message_kind = 'cleared',
		   last_message_preview = ?,
		   last_message_from = ?,
		   unread = 0,
		   updated_at = ?
		 WHERE user_id = ? AND conversation_id = ?`,
		clearedAt, clearedID, clearedAt, clearedAt, clearedID, preview, userID, now, userID, convID)
	return err
}

func (r *chatRepo) recomputeThread(ctx context.Context, userID, convID string, now int64) error {
	thread, err := r.findThread(ctx, userID, convID)
	if err != nil || thread == nil {
		return err
	}
	member, err := r.findMember(ctx, convID, userID)
	if err != nil {
		return err
	}
	minRowid := int64(0)
	if member != nil {
		minRowid = member.JoinedRowid
	}
	clearedAt := chatWatermarkArg(chatWatermark{At: thread.ClearedAt, ID: chatStringOrEmpty(thread.ClearedID)})
	clearedID := chatStringOrEmpty(thread.ClearedID)
	latest, err := chatScanMessage(r.q.QueryRowContext(ctx,
		`SELECT rowid, id, conversation_id, from_id, type, content, meta, duration, reply_to_id, created_at, read_at
		 FROM chat_message
		 WHERE conversation_id = ? AND rowid > ?
		   AND (? IS NULL OR created_at > ? OR (created_at = ? AND id > ?))
		 ORDER BY created_at DESC, id DESC LIMIT 1`,
		convID, minRowid, clearedAt, clearedAt, clearedAt, clearedID))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var lastID any
	lastAt := int64(0)
	if !errors.Is(err, sql.ErrNoRows) && latest != nil {
		lastID = latest.ID
		lastAt = latest.CreatedAt
	}
	readAt := chatWatermarkArg(chatWatermark{At: thread.LastReadAt, ID: chatStringOrEmpty(thread.LastReadID)})
	readID := chatStringOrEmpty(thread.LastReadID)
	var unread int64
	if err := r.q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM chat_message
		 WHERE conversation_id = ? AND rowid > ?
		   AND type <> 'system'
		   AND from_id IS NOT NULL AND from_id <> ?
		   AND (? IS NULL OR created_at > ? OR (created_at = ? AND id > ?))
		   AND (? IS NULL OR created_at > ? OR (created_at = ? AND id > ?))`,
		convID, minRowid, userID, readAt, readAt, readAt, readID,
		clearedAt, clearedAt, clearedAt, clearedID).Scan(&unread); err != nil {
		return err
	}
	_, err = r.q.ExecContext(ctx,
		`UPDATE chat_thread SET
		   last_message_id = ?, last_message_at = ?,
		   last_message_kind = '', last_message_preview = '', last_message_from = '',
		   unread = ?, updated_at = ?
		 WHERE user_id = ? AND conversation_id = ?`,
		lastID, lastAt, unread, now, userID, convID)
	return err
}

func (r *chatRepo) findThread(ctx context.Context, userID, convID string) (*chatThreadRow, error) {
	row, err := chatScanThread(r.q.QueryRowContext(ctx,
		`SELECT user_id, conversation_id, peer_id, last_message_id, last_message_at,
		        last_message_kind, last_message_preview, last_message_from, unread,
		        last_read_at, last_read_id, cleared_at, cleared_id, pinned_at, updated_at
		 FROM chat_thread WHERE user_id = ? AND conversation_id = ?`, userID, convID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return row, err
}

func (r *chatRepo) deleteThread(ctx context.Context, userID, convID string) (int64, error) {
	res, err := r.q.ExecContext(ctx,
		"DELETE FROM chat_thread WHERE user_id = ? AND conversation_id = ?", userID, convID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (r *chatRepo) totalUnread(ctx context.Context, userID string) (int64, error) {
	var total int64
	err := r.q.QueryRowContext(ctx,
		"SELECT COALESCE(SUM(unread), 0) FROM chat_thread WHERE user_id = ?", userID).Scan(&total)
	return total, err
}

func (r *chatRepo) listThreads(ctx context.Context, userID string, limit, offset int, keyword string) ([]chatConversationListRow, error) {
	pattern := "%" + chatEscapeLike(keyword) + "%"
	rows, err := r.q.QueryContext(ctx,
		chatThreadSelect+chatThreadFilter+
			` ORDER BY `+chatThreadRank+` ASC, t.last_message_at DESC, t.conversation_id ASC
			 LIMIT ? OFFSET ?`,
		userID, keyword, keyword, pattern, pattern, pattern, pattern, pattern, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]chatConversationListRow, 0)
	for rows.Next() {
		row, err := chatScanConversationListRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *row)
	}
	return out, rows.Err()
}

func (r *chatRepo) listThreadsAfter(ctx context.Context, userID string, limit int, keyword string, rank int, lastMessageAt int64, convID string) ([]chatConversationListRow, error) {
	pattern := "%" + chatEscapeLike(keyword) + "%"
	rows, err := r.q.QueryContext(ctx,
		chatThreadSelect+chatThreadFilter+
			` AND (
			   `+chatThreadRank+` > ?
			   OR (`+chatThreadRank+` = ? AND (t.last_message_at < ? OR (t.last_message_at = ? AND t.conversation_id > ?)))
			 ) ORDER BY `+chatThreadRank+` ASC, t.last_message_at DESC, t.conversation_id ASC
			 LIMIT ?`,
		userID, keyword, keyword, pattern, pattern, pattern, pattern, pattern,
		rank, rank, lastMessageAt, lastMessageAt, convID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]chatConversationListRow, 0)
	for rows.Next() {
		row, err := chatScanConversationListRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *row)
	}
	return out, rows.Err()
}

func (r *chatRepo) countThreads(ctx context.Context, userID, keyword string) (int64, error) {
	pattern := "%" + chatEscapeLike(keyword) + "%"
	var total int64
	err := r.q.QueryRowContext(ctx,
		`SELECT COUNT(*)
		 FROM chat_thread t
		 JOIN chat_conversation c ON c.id = t.conversation_id
		 JOIN chat_member cm ON cm.conversation_id = t.conversation_id AND cm.user_id = t.user_id
		 LEFT JOIN user p ON p.id = t.peer_id
		 LEFT JOIN friendship f ON f.user_id = t.user_id AND f.friend_id = t.peer_id`+
			chatThreadFilter,
		userID, keyword, keyword, pattern, pattern, pattern, pattern, pattern).Scan(&total)
	return total, err
}

func (r *chatRepo) findThreadRow(ctx context.Context, userID, convID string) (*chatConversationListRow, error) {
	row, err := chatScanConversationListRow(r.q.QueryRowContext(ctx,
		chatThreadSelect+` WHERE t.user_id = ? AND t.conversation_id = ?`, userID, convID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return row, err
}

/* -------------------------------- drafts -------------------------------- */

func (r *chatRepo) getDraft(ctx context.Context, userID, convID string) (*chatDraftRow, error) {
	var row chatDraftRow
	err := r.q.QueryRowContext(ctx,
		"SELECT user_id, conversation_id, content, updated_at FROM chat_draft WHERE user_id = ? AND conversation_id = ?",
		userID, convID).Scan(&row.UserID, &row.ConversationID, &row.Content, &row.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *chatRepo) saveDraft(ctx context.Context, userID, convID, content string, now int64) error {
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO chat_draft (user_id, conversation_id, content, updated_at)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT (user_id, conversation_id)
		 DO UPDATE SET content = excluded.content, updated_at = excluded.updated_at`,
		userID, convID, content, now)
	return err
}

func (r *chatRepo) deleteDraft(ctx context.Context, userID, convID string) error {
	_, err := r.q.ExecContext(ctx,
		"DELETE FROM chat_draft WHERE user_id = ? AND conversation_id = ?", userID, convID)
	return err
}

func (r *chatRepo) draftsFor(ctx context.Context, userID string, convIDs []string) ([]chatDraftRow, error) {
	if len(convIDs) == 0 {
		return nil, nil
	}
	out := make([]chatDraftRow, 0)
	for _, chunk := range batch.Chunk(convIDs, 500) {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, 0, len(chunk)+1)
		args = append(args, userID)
		for _, item := range chunk {
			args = append(args, item)
		}
		rows, err := r.q.QueryContext(ctx,
			`SELECT user_id, conversation_id, content, updated_at FROM chat_draft
			 WHERE user_id = ? AND conversation_id IN (`+placeholders+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var row chatDraftRow
			if err := rows.Scan(&row.UserID, &row.ConversationID, &row.Content, &row.UpdatedAt); err != nil {
				_ = rows.Close()
				return nil, err
			}
			out = append(out, row)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return out, nil
}

/* -------------------------------- friends -------------------------------- */

func (r *chatRepo) findRequestByID(ctx context.Context, requestID string) (*chatFriendRequestRow, error) {
	var row chatFriendRequestRow
	err := r.q.QueryRowContext(ctx,
		"SELECT id, from_id, to_id, status, created_at, updated_at FROM friend_request WHERE id = ?", requestID).
		Scan(&row.ID, &row.FromID, &row.ToID, &row.Status, &row.CreatedAt, &row.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *chatRepo) createRequest(ctx context.Context, requestID, fromID, toID string, now int64) (*chatFriendRequestRow, error) {
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO friend_request (id, from_id, to_id, status, created_at, updated_at)
		 VALUES (?, ?, ?, 'pending', ?, ?)`, requestID, fromID, toID, now, now)
	if err != nil {
		return nil, err
	}
	return &chatFriendRequestRow{ID: requestID, FromID: fromID, ToID: toID, Status: "pending", CreatedAt: now, UpdatedAt: now}, nil
}

func (r *chatRepo) updateRequestStatus(ctx context.Context, requestID, status string, now int64) error {
	_, err := r.q.ExecContext(ctx,
		"UPDATE friend_request SET status = ?, updated_at = ? WHERE id = ?", status, now, requestID)
	return err
}

func (r *chatRepo) closePendingBetween(ctx context.Context, userID, peerID string, now int64) error {
	_, err := r.q.ExecContext(ctx,
		`UPDATE friend_request SET status = 'cancelled', updated_at = ?
		 WHERE status = 'pending'
		   AND ((from_id = ? AND to_id = ?) OR (from_id = ? AND to_id = ?))`,
		now, userID, peerID, peerID, userID)
	return err
}

func (r *chatRepo) findPendingBetween(ctx context.Context, userID, peerID string, createdAfter int64) (*chatFriendRequestRow, error) {
	var row chatFriendRequestRow
	err := r.q.QueryRowContext(ctx,
		`SELECT id, from_id, to_id, status, created_at, updated_at FROM friend_request
		 WHERE status = 'pending' AND created_at > ?
		   AND ((from_id = ? AND to_id = ?) OR (from_id = ? AND to_id = ?))
		 ORDER BY created_at DESC LIMIT 1`,
		createdAfter, userID, peerID, peerID, userID).
		Scan(&row.ID, &row.FromID, &row.ToID, &row.Status, &row.CreatedAt, &row.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *chatRepo) pendingAmong(ctx context.Context, userID string, ids []string, createdAfter int64) ([]chatFriendRequestRow, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	out := make([]chatFriendRequestRow, 0)
	for _, chunk := range batch.Chunk(ids, 500) {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, 0, len(chunk)*2+3)
		args = append(args, createdAfter, userID)
		for _, item := range chunk {
			args = append(args, item)
		}
		args = append(args, userID)
		for _, item := range chunk {
			args = append(args, item)
		}
		rows, err := r.q.QueryContext(ctx,
			`SELECT id, from_id, to_id, status, created_at, updated_at FROM friend_request
			 WHERE status = 'pending' AND created_at > ?
			   AND ((from_id = ? AND to_id IN (`+placeholders+`))
			     OR (to_id = ? AND from_id IN (`+placeholders+`)))`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var row chatFriendRequestRow
			if err := rows.Scan(&row.ID, &row.FromID, &row.ToID, &row.Status, &row.CreatedAt, &row.UpdatedAt); err != nil {
				_ = rows.Close()
				return nil, err
			}
			out = append(out, row)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	// Match old sort: created_at DESC, id DESC.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0; j-- {
			a, b := out[j-1], out[j]
			if a.CreatedAt > b.CreatedAt || (a.CreatedAt == b.CreatedAt && a.ID >= b.ID) {
				break
			}
			out[j-1], out[j] = out[j], out[j-1]
		}
	}
	return out, nil
}

func (r *chatRepo) listIncoming(ctx context.Context, toID string, createdAfter int64) ([]chatFriendRequestRow, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT id, from_id, to_id, status, created_at, updated_at FROM friend_request
		 WHERE to_id = ? AND status = 'pending' AND created_at > ?
		 ORDER BY created_at DESC`, toID, createdAfter)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]chatFriendRequestRow, 0)
	for rows.Next() {
		var row chatFriendRequestRow
		if err := rows.Scan(&row.ID, &row.FromID, &row.ToID, &row.Status, &row.CreatedAt, &row.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (r *chatRepo) listOutgoing(ctx context.Context, fromID string, createdAfter int64) ([]chatFriendRequestRow, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT id, from_id, to_id, status, created_at, updated_at FROM friend_request
		 WHERE from_id = ? AND status = 'pending' AND created_at > ?
		 ORDER BY created_at DESC`, fromID, createdAfter)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]chatFriendRequestRow, 0)
	for rows.Next() {
		var row chatFriendRequestRow
		if err := rows.Scan(&row.ID, &row.FromID, &row.ToID, &row.Status, &row.CreatedAt, &row.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (r *chatRepo) expirePendingBefore(ctx context.Context, cutoff, now int64) (int64, error) {
	res, err := r.q.ExecContext(ctx,
		`UPDATE friend_request SET status = 'cancelled', updated_at = ?
		 WHERE status = 'pending' AND created_at <= ?`, now, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (r *chatRepo) deleteFinishedBefore(ctx context.Context, cutoff int64) (int64, error) {
	res, err := r.q.ExecContext(ctx,
		"DELETE FROM friend_request WHERE status <> 'pending' AND updated_at <= ?", cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (r *chatRepo) isFriend(ctx context.Context, userID, peerID string) (bool, error) {
	var one int
	err := r.q.QueryRowContext(ctx,
		"SELECT 1 FROM friendship WHERE user_id = ? AND friend_id = ? LIMIT 1", userID, peerID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (r *chatRepo) countFriends(ctx context.Context, userID string) (int64, error) {
	var total int64
	err := r.q.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM friendship WHERE user_id = ?", userID).Scan(&total)
	return total, err
}

func (r *chatRepo) getRemark(ctx context.Context, userID, friendID string) (string, error) {
	var remark string
	err := r.q.QueryRowContext(ctx,
		"SELECT remark FROM friendship WHERE user_id = ? AND friend_id = ?", userID, friendID).Scan(&remark)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return remark, err
}

func (r *chatRepo) isMuted(ctx context.Context, userID, friendID string) (bool, error) {
	var muted int
	err := r.q.QueryRowContext(ctx,
		"SELECT muted FROM friendship WHERE user_id = ? AND friend_id = ?", userID, friendID).Scan(&muted)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return muted != 0, err
}

func (r *chatRepo) setMuted(ctx context.Context, userID, friendID string, muted bool) error {
	v := 0
	if muted {
		v = 1
	}
	_, err := r.q.ExecContext(ctx,
		"UPDATE friendship SET muted = ? WHERE user_id = ? AND friend_id = ?", v, userID, friendID)
	return err
}

func (r *chatRepo) updateRemark(ctx context.Context, userID, friendID, remark string) error {
	_, err := r.q.ExecContext(ctx,
		"UPDATE friendship SET remark = ? WHERE user_id = ? AND friend_id = ?", remark, userID, friendID)
	return err
}

func (r *chatRepo) addFriend(ctx context.Context, userID, friendID string, now int64) error {
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO friendship (user_id, friend_id, created_at)
		 VALUES (?, ?, ?) ON CONFLICT (user_id, friend_id) DO NOTHING`, userID, friendID, now)
	return err
}

func (r *chatRepo) removeFriend(ctx context.Context, userID, friendID string) error {
	_, err := r.q.ExecContext(ctx,
		"DELETE FROM friendship WHERE user_id = ? AND friend_id = ?", userID, friendID)
	return err
}

type chatFriendLink struct {
	Remark string
	Muted  bool
}

func (r *chatRepo) listFriendships(ctx context.Context, userID string) (map[string]chatFriendLink, error) {
	rows, err := r.q.QueryContext(ctx,
		"SELECT friend_id, remark, muted FROM friendship WHERE user_id = ?", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]chatFriendLink)
	for rows.Next() {
		var friendID string
		var remark string
		var muted int
		if err := rows.Scan(&friendID, &remark, &muted); err != nil {
			return nil, err
		}
		out[friendID] = chatFriendLink{Remark: remark, Muted: muted != 0}
	}
	return out, rows.Err()
}

func (r *chatRepo) friendIDsAmong(ctx context.Context, userID string, ids []string) ([]string, error) {
	unique := chatUniqueNonEmpty(ids)
	if len(unique) == 0 {
		return nil, nil
	}
	out := make([]string, 0)
	for _, chunk := range batch.Chunk(unique, 500) {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, 0, len(chunk)+1)
		args = append(args, userID)
		for _, item := range chunk {
			args = append(args, item)
		}
		rows, err := r.q.QueryContext(ctx,
			`SELECT friend_id FROM friendship WHERE user_id = ? AND friend_id IN (`+placeholders+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var friendID string
			if err := rows.Scan(&friendID); err != nil {
				_ = rows.Close()
				return nil, err
			}
			out = append(out, friendID)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return out, nil
}

/* --------------------------------- users --------------------------------- */

const chatUserColumns = `id, username, display_name, password_hash, role, status, avatar,
	stealth, allow_remote_login, twofa_secret, twofa_enabled,
	forward_enabled, forward_url, forward_method, forward_headers, forward_body,
	forward_content_type, forward_kinds, receive_enabled, receive_token,
	is_superadmin, desktop_wallpaper_id, mobile_wallpaper_id, created_at, updated_at`

func chatScanUser(scanner interface{ Scan(...any) error }) (*db.UserRow, error) {
	var u db.UserRow
	err := scanner.Scan(
		&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.Role, &u.Status, &u.Avatar,
		&u.Stealth, &u.AllowRemoteLogin, &u.TwoFASecret, &u.TwoFAEnabled,
		&u.ForwardEnabled, &u.ForwardURL, &u.ForwardMethod, &u.ForwardHeaders, &u.ForwardBody,
		&u.ForwardContentType, &u.ForwardKinds, &u.ReceiveEnabled, &u.ReceiveToken,
		&u.IsSuperadmin, &u.DesktopWallpaperID, &u.MobileWallpaperID, &u.CreatedAt, &u.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (r *chatRepo) findUserByID(ctx context.Context, userID string) (*db.UserRow, error) {
	return chatScanUser(r.q.QueryRowContext(ctx, "SELECT "+chatUserColumns+" FROM user WHERE id = ?", userID))
}

func (r *chatRepo) listNonFriendsAfter(ctx context.Context, userID, keyword, username, curID string, limit int) ([]*db.UserRow, error) {
	args := []any{userID, userID}
	filter := `u.status = 'active' AND u.id <> ?
		AND NOT EXISTS (SELECT 1 FROM friendship f WHERE f.user_id = ? AND f.friend_id = u.id)`
	if keyword != "" {
		pattern := "%" + chatEscapeLike(keyword) + "%"
		filter += ` AND (u.username LIKE ? ESCAPE '\' OR u.display_name LIKE ? ESCAPE '\')`
		args = append(args, pattern, pattern)
	}
	args = append(args, username, username, curID, limit)
	rows, err := r.q.QueryContext(ctx,
		`SELECT u.id, u.username, u.display_name, u.password_hash, u.role, u.status, u.avatar,
		        u.stealth, u.allow_remote_login, u.twofa_secret, u.twofa_enabled,
		        u.forward_enabled, u.forward_url, u.forward_method, u.forward_headers, u.forward_body,
		        u.forward_content_type, u.forward_kinds, u.receive_enabled, u.receive_token,
		        u.is_superadmin, u.desktop_wallpaper_id, u.mobile_wallpaper_id, u.created_at, u.updated_at
		 FROM user u WHERE `+filter+`
		   AND (u.username COLLATE NOCASE > ? OR (u.username COLLATE NOCASE = ? AND u.id > ?))
		 ORDER BY u.username COLLATE NOCASE, u.id LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*db.UserRow, 0)
	for rows.Next() {
		u, err := chatScanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (r *chatRepo) listGroupCandidatesAfter(ctx context.Context, userID string, convID *string, keyword, username, curID string, limit int) ([]*db.UserRow, error) {
	args := []any{userID, userID}
	filter := `u.status = 'active' AND u.id <> ?
		AND EXISTS (SELECT 1 FROM friendship f WHERE f.user_id = ? AND f.friend_id = u.id)`
	if convID != nil && *convID != "" {
		filter += ` AND NOT EXISTS (
			SELECT 1 FROM chat_member cm
			WHERE cm.conversation_id = ? AND cm.user_id = u.id AND cm.left_at IS NULL
		)`
		args = append(args, *convID)
	}
	if keyword != "" {
		pattern := "%" + chatEscapeLike(keyword) + "%"
		filter += ` AND (u.username LIKE ? ESCAPE '\' OR u.display_name LIKE ? ESCAPE '\')`
		args = append(args, pattern, pattern)
	}
	args = append(args, username, username, curID, limit)
	rows, err := r.q.QueryContext(ctx,
		`SELECT u.id, u.username, u.display_name, u.password_hash, u.role, u.status, u.avatar,
		        u.stealth, u.allow_remote_login, u.twofa_secret, u.twofa_enabled,
		        u.forward_enabled, u.forward_url, u.forward_method, u.forward_headers, u.forward_body,
		        u.forward_content_type, u.forward_kinds, u.receive_enabled, u.receive_token,
		        u.is_superadmin, u.desktop_wallpaper_id, u.mobile_wallpaper_id, u.created_at, u.updated_at
		 FROM user u WHERE `+filter+`
		   AND (u.username COLLATE NOCASE > ? OR (u.username COLLATE NOCASE = ? AND u.id > ?))
		 ORDER BY u.username COLLATE NOCASE, u.id LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*db.UserRow, 0)
	for rows.Next() {
		u, err := chatScanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

/* -------------------------------- library -------------------------------- */

type chatBlobInfo struct {
	Hash string
	Size int64
	Mime string
}

func (r *chatRepo) findBlob(ctx context.Context, hash string) (*chatBlobInfo, error) {
	var info chatBlobInfo
	err := r.q.QueryRowContext(ctx,
		"SELECT hash, size, mime FROM library_blob WHERE hash = ?", hash).
		Scan(&info.Hash, &info.Size, &info.Mime)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &info, nil
}

func (r *chatRepo) findChatRef(ctx context.Context, ownerID string) (userID, blobHash string, ok bool, err error) {
	err = r.q.QueryRowContext(ctx,
		"SELECT user_id, blob_hash FROM library_ref WHERE owner_type = 'chat' AND owner_id = ?", ownerID).
		Scan(&userID, &blobHash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	return userID, blobHash, true, nil
}

func (r *chatRepo) deleteChatRefsByBlob(ctx context.Context, blobHash string) error {
	_, err := r.q.ExecContext(ctx,
		"DELETE FROM library_ref WHERE owner_type = 'chat' AND blob_hash = ?", blobHash)
	return err
}

func (r *chatRepo) markNotificationRef(ctx context.Context, userID, kind, refID string, now int64) error {
	_, err := r.q.ExecContext(ctx,
		"UPDATE notification SET read_at = ? WHERE user_id = ? AND kind = ? AND ref_id = ? AND read_at IS NULL",
		now, userID, kind, refID)
	return err
}

/* --------------------------------- utils --------------------------------- */

func chatUniqueNonEmpty(items []string) []string {
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

func chatUniqueStrings(items []string) []string {
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		if seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}
