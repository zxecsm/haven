package httpapi

import (
	"context"
	"database/sql"
	"sort"
	"strings"

	"github.com/zxecsm/haven/backend/internal/utils/batch"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

const (
	noteColumns  = `rowid, id, user_id, notebook_id, parent_note_id, title, content, excerpt, tags_text, status, sort_order, created_at, updated_at, deleted_at`
	noteColumnsN = `n.rowid, n.id, n.user_id, n.notebook_id, n.parent_note_id, n.title, n.content, n.excerpt, n.tags_text, n.status, n.sort_order, n.created_at, n.updated_at, n.deleted_at`

	notebookColumns  = `id, user_id, parent_id, name, sort_order, created_at, updated_at, deleted_at`
	notebookColumnsB = `b.id, b.user_id, b.parent_id, b.name, b.sort_order, b.created_at, b.updated_at, b.deleted_at`
)

type noteQuerier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func notePlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func scanNoteRow(sc noteRowScanner) (*noteRow, error) {
	var row noteRow
	var notebookID, parentNoteID sql.NullString
	var deletedAt sql.NullInt64
	err := sc.Scan(
		&row.Rowid, &row.ID, &row.UserID, &notebookID, &parentNoteID,
		&row.Title, &row.Content, &row.Excerpt, &row.TagsText,
		&row.Status, &row.SortOrder, &row.CreatedAt, &row.UpdatedAt, &deletedAt,
	)
	if err != nil {
		return nil, err
	}
	row.NotebookID = noteNullStringPtr(notebookID)
	row.ParentNoteID = noteNullStringPtr(parentNoteID)
	row.DeletedAt = noteNullInt64Ptr(deletedAt)
	return &row, nil
}

func scanNoteRows(rows *sql.Rows) ([]noteRow, error) {
	defer rows.Close()
	out := make([]noteRow, 0)
	for rows.Next() {
		row, err := scanNoteRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *row)
	}
	return out, rows.Err()
}

func scanNotebookRow(sc noteRowScanner) (*notebookRow, error) {
	var row notebookRow
	var parentID sql.NullString
	var deletedAt sql.NullInt64
	err := sc.Scan(
		&row.ID, &row.UserID, &parentID, &row.Name,
		&row.SortOrder, &row.CreatedAt, &row.UpdatedAt, &deletedAt,
	)
	if err != nil {
		return nil, err
	}
	row.ParentID = noteNullStringPtr(parentID)
	row.DeletedAt = noteNullInt64Ptr(deletedAt)
	return &row, nil
}

func scanNotebookRows(rows *sql.Rows) ([]notebookRow, error) {
	defer rows.Close()
	out := make([]notebookRow, 0)
	for rows.Next() {
		row, err := scanNotebookRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *row)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// Notifications / bookmarks repos used by notes
// ---------------------------------------------------------------------------

func noteShareRevokeByTarget(ctx context.Context, q noteQuerier, userID, kind, targetID string, now int64) (int64, error) {
	res, err := q.ExecContext(ctx,
		`UPDATE share SET revoked_at = ? WHERE user_id = ? AND kind = ? AND target_id = ? AND revoked_at IS NULL`,
		now, userID, kind, targetID,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func noteShareRevokeByTargets(ctx context.Context, q noteQuerier, userID, kind string, targetIDs []string, now int64) (int64, error) {
	unique := make([]string, 0, len(targetIDs))
	seen := make(map[string]bool, len(targetIDs))
	for _, targetID := range targetIDs {
		if targetID == "" || seen[targetID] {
			continue
		}
		seen[targetID] = true
		unique = append(unique, targetID)
	}
	if len(unique) == 0 {
		return 0, nil
	}
	var total int64
	for _, chunk := range batch.Chunk(unique, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+3)
		args = append(args, now, userID, kind)
		for _, targetID := range chunk {
			args = append(args, targetID)
		}
		res, err := q.ExecContext(ctx,
			`UPDATE share SET revoked_at = ?
			 WHERE user_id = ? AND kind = ? AND revoked_at IS NULL
			   AND target_id IN (`+notePlaceholders(len(chunk))+`)`,
			args...,
		)
		if err != nil {
			return total, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
}

// ---------------------------------------------------------------------------
// Notebook repo
// ---------------------------------------------------------------------------

func notebookListByUser(ctx context.Context, q noteQuerier, userID string) ([]notebookRow, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+notebookColumns+` FROM notebook
		 WHERE user_id = ? AND deleted_at IS NULL
		 ORDER BY sort_order, name COLLATE NOCASE, id`, userID)
	if err != nil {
		return nil, err
	}
	return scanNotebookRows(rows)
}

func notebookCountActive(ctx context.Context, q noteQuerier, userID string) (int64, error) {
	var total int64
	err := q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM notebook WHERE user_id = ? AND deleted_at IS NULL`, userID).Scan(&total)
	return total, err
}

func notebookSearchByUser(ctx context.Context, q noteQuerier, userID, keyword string, limit int) ([]notebookRow, error) {
	pattern := "%" + noteEscapeLike(keyword) + "%"
	if limit < 1 {
		limit = 1
	}
	if limit > 500 {
		limit = 500
	}
	rows, err := q.QueryContext(ctx,
		`SELECT `+notebookColumns+` FROM notebook
		 WHERE user_id = ? AND deleted_at IS NULL
		   AND name LIKE ? ESCAPE '\'
		 ORDER BY sort_order, name COLLATE NOCASE, id
		 LIMIT ?`, userID, pattern, limit)
	if err != nil {
		return nil, err
	}
	return scanNotebookRows(rows)
}

func notebookListByIDs(ctx context.Context, q noteQuerier, userID string, ids []string) ([]notebookRow, error) {
	if len(ids) == 0 {
		return []notebookRow{}, nil
	}
	out := make([]notebookRow, 0)
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+1)
		args = append(args, userID)
		for _, v := range chunk {
			args = append(args, v)
		}
		rows, err := q.QueryContext(ctx,
			`SELECT `+notebookColumns+` FROM notebook
			 WHERE user_id = ? AND deleted_at IS NULL AND id IN (`+notePlaceholders(len(chunk))+`)`,
			args...)
		if err != nil {
			return nil, err
		}
		part, err := scanNotebookRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, part...)
	}
	return out, nil
}

func notebookListChildren(ctx context.Context, q noteQuerier, userID string, parentID *string) ([]notebookWithChildren, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+notebookColumnsB+`,
		        (
		          EXISTS (
		            SELECT 1 FROM notebook c
		            WHERE c.parent_id = b.id AND c.deleted_at IS NULL AND c.user_id = b.user_id
		          )
		          OR EXISTS (
		            SELECT 1 FROM note n
		            WHERE n.notebook_id = b.id
		              AND n.user_id = b.user_id
		              AND n.parent_note_id IS NULL
		              AND n.status = 'active'
		          )
		        ) AS has_children
		 FROM notebook b
		 WHERE b.user_id = ? AND b.deleted_at IS NULL
		   AND ((? IS NULL AND b.parent_id IS NULL) OR b.parent_id = ?)
		 ORDER BY b.sort_order, b.name COLLATE NOCASE, b.id`,
		userID, noteNullableArgString(parentID), noteNullableArgString(parentID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]notebookWithChildren, 0)
	for rows.Next() {
		var row notebookWithChildren
		var rowParentID sql.NullString
		var deletedAt sql.NullInt64
		var hasChildren int
		err := rows.Scan(
			&row.ID, &row.UserID, &rowParentID, &row.Name,
			&row.SortOrder, &row.CreatedAt, &row.UpdatedAt, &deletedAt, &hasChildren,
		)
		if err != nil {
			return nil, err
		}
		row.ParentID = noteNullStringPtr(rowParentID)
		row.DeletedAt = noteNullInt64Ptr(deletedAt)
		row.HasChildren = hasChildren == 1
		out = append(out, row)
	}
	return out, rows.Err()
}

func notebookSiblings(ctx context.Context, q noteQuerier, userID string, parentID *string) ([]notebookRow, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+notebookColumns+` FROM notebook
		 WHERE user_id = ? AND deleted_at IS NULL
		   AND ((? IS NULL AND parent_id IS NULL) OR parent_id = ?)
		 ORDER BY sort_order, id`,
		userID, noteNullableArgString(parentID), noteNullableArgString(parentID))
	if err != nil {
		return nil, err
	}
	return scanNotebookRows(rows)
}

func notebookMaxSortOrder(ctx context.Context, q noteQuerier, userID string, parentID *string) (int64, error) {
	var value int64
	err := q.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(sort_order), 0) AS value
		 FROM notebook
		 WHERE user_id = ? AND deleted_at IS NULL
		   AND ((? IS NULL AND parent_id IS NULL) OR parent_id = ?)`,
		userID, noteNullableArgString(parentID), noteNullableArgString(parentID)).Scan(&value)
	return value, err
}

func notebookSetPosition(ctx context.Context, q noteQuerier, id, userID string, parentID *string, sortOrder int64) (*notebookRow, error) {
	row, err := scanNotebookRow(q.QueryRowContext(ctx,
		`UPDATE notebook SET parent_id = ?, sort_order = ?
		 WHERE id = ? AND user_id = ? AND deleted_at IS NULL
		 RETURNING `+notebookColumns,
		noteNullableArgString(parentID), sortOrder, id, userID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return row, err
}

func notebookSetSortOrder(ctx context.Context, q noteQuerier, id, userID string, sortOrder int64) error {
	_, err := q.ExecContext(ctx,
		`UPDATE notebook SET sort_order = ? WHERE id = ? AND user_id = ?`, sortOrder, id, userID)
	return err
}

func notebookCountAll(ctx context.Context, q noteQuerier, userID string) (int64, error) {
	var total int64
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM notebook WHERE user_id = ?`, userID).Scan(&total)
	return total, err
}

func notebookDepth(ctx context.Context, q noteQuerier, userID, id string) (int, error) {
	var depth int
	err := q.QueryRowContext(ctx,
		`WITH RECURSIVE up(id, parent_id, depth) AS (
		   SELECT id, parent_id, 1 FROM notebook
		   WHERE id = ? AND user_id = ? AND deleted_at IS NULL
		   UNION ALL
		   SELECT b.id, b.parent_id, up.depth + 1
		   FROM notebook b JOIN up ON b.id = up.parent_id
		   WHERE b.user_id = ? AND b.deleted_at IS NULL
		 )
		 SELECT COALESCE(MAX(depth), 0) AS depth FROM up`, id, userID, userID).Scan(&depth)
	return depth, err
}

func notebookSubtreeHeight(ctx context.Context, q noteQuerier, userID, id string) (int, error) {
	var depth int
	err := q.QueryRowContext(ctx,
		`WITH RECURSIVE nodes(id, kind, depth) AS (
		   SELECT id, 'folder', 0 FROM notebook
		   WHERE id = ? AND user_id = ? AND deleted_at IS NULL
		   UNION ALL
		   SELECT b.id, 'folder', nodes.depth + 1
		   FROM notebook b JOIN nodes ON b.parent_id = nodes.id
		   WHERE nodes.kind = 'folder' AND b.user_id = ? AND b.deleted_at IS NULL
		   UNION ALL
		   SELECT n.id, 'note', nodes.depth + 1
		   FROM note n JOIN nodes ON n.notebook_id = nodes.id
		   WHERE nodes.kind = 'folder' AND n.user_id = ?
		     AND n.parent_note_id IS NULL AND n.status = 'active'
		   UNION ALL
		   SELECT n.id, 'note', nodes.depth + 1
		   FROM note n JOIN nodes ON n.parent_note_id = nodes.id
		   WHERE nodes.kind = 'note' AND n.user_id = ? AND n.status = 'active'
		 )
		 SELECT COALESCE(MAX(depth), 0) AS depth FROM nodes`,
		id, userID, userID, userID, userID).Scan(&depth)
	return depth, err
}

func notebookFindOwned(ctx context.Context, q noteQuerier, userID, id string) (*notebookRow, error) {
	row, err := scanNotebookRow(q.QueryRowContext(ctx,
		`SELECT `+notebookColumns+` FROM notebook WHERE user_id = ? AND id = ? AND deleted_at IS NULL`,
		userID, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return row, err
}

func notebookFindAnyOwned(ctx context.Context, q noteQuerier, userID, id string) (*notebookRow, error) {
	row, err := scanNotebookRow(q.QueryRowContext(ctx,
		`SELECT `+notebookColumns+` FROM notebook WHERE user_id = ? AND id = ?`, userID, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return row, err
}

func notebookFindAnyOwnedByIDs(ctx context.Context, q noteQuerier, userID string, ids []string) ([]notebookRow, error) {
	out := make([]notebookRow, 0)
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+1)
		args = append(args, userID)
		for _, v := range chunk {
			args = append(args, v)
		}
		rows, err := q.QueryContext(ctx,
			`SELECT `+notebookColumns+` FROM notebook
			 WHERE user_id = ? AND id IN (`+notePlaceholders(len(chunk))+`)`, args...)
		if err != nil {
			return nil, err
		}
		part, err := scanNotebookRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, part...)
	}
	return out, nil
}

func notebookCreate(ctx context.Context, q noteQuerier, input struct {
	ID        string
	UserID    string
	ParentID  *string
	Name      string
	SortOrder int64
	Now       int64
}) (*notebookRow, error) {
	row, err := scanNotebookRow(q.QueryRowContext(ctx,
		`INSERT INTO notebook (id, user_id, parent_id, name, sort_order, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 RETURNING `+notebookColumns,
		input.ID, input.UserID, noteNullableArgString(input.ParentID), input.Name, input.SortOrder, input.Now, input.Now))
	return row, err
}

func notebookUpdate(ctx context.Context, q noteQuerier, id, userID string, patch notebookUpdatePatch) (*notebookRow, error) {
	sets := make([]string, 0, 4)
	values := make([]any, 0, 6)
	if patch.Name != nil {
		sets = append(sets, "name = ?")
		values = append(values, *patch.Name)
	}
	if patch.ParentID.Present {
		sets = append(sets, "parent_id = ?")
		values = append(values, noteNullableArgString(patch.ParentID.Value))
	}
	if patch.SortOrder != nil {
		sets = append(sets, "sort_order = ?")
		values = append(values, *patch.SortOrder)
	}
	sets = append(sets, "updated_at = ?")
	values = append(values, timeutil.NowMs())
	values = append(values, id, userID)
	row, err := scanNotebookRow(q.QueryRowContext(ctx,
		`UPDATE notebook SET `+strings.Join(sets, ", ")+`
		 WHERE id = ? AND user_id = ?
		 RETURNING `+notebookColumns, values...))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return row, err
}

func notebookSoftDeleteSubtree(ctx context.Context, q noteQuerier, id, userID string, now int64) (int64, error) {
	res, err := q.ExecContext(ctx,
		`WITH RECURSIVE sub(id) AS (
		   SELECT id FROM notebook WHERE id = ? AND user_id = ?
		   UNION ALL
		   SELECT n.id FROM notebook n JOIN sub ON n.parent_id = sub.id
		 )
		 UPDATE notebook SET deleted_at = ?, updated_at = ?
		 WHERE id IN (SELECT id FROM sub) AND user_id = ? AND deleted_at IS NULL`,
		id, userID, now, now, userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func notebookRestoreSubtree(ctx context.Context, q noteQuerier, id, userID string, now int64) (int64, error) {
	res, err := q.ExecContext(ctx,
		`WITH RECURSIVE sub(id) AS (
		   SELECT id FROM notebook WHERE id = ? AND user_id = ?
		   UNION ALL
		   SELECT n.id FROM notebook n JOIN sub ON n.parent_id = sub.id
		 )
		 UPDATE notebook SET deleted_at = NULL, updated_at = ?
		 WHERE id IN (SELECT id FROM sub) AND user_id = ? AND deleted_at IS NOT NULL`,
		id, userID, now, userID)
	if err != nil {
		return 0, err
	}
	changes, _ := res.RowsAffected()
	if changes > 0 {
		if _, err := q.ExecContext(ctx,
			`WITH RECURSIVE sub(id) AS (
			   SELECT id FROM notebook WHERE id = ? AND user_id = ?
			   UNION ALL
			   SELECT n.id FROM notebook n JOIN sub ON n.parent_id = sub.id
			 )
			 UPDATE notebook SET parent_id = NULL
			 WHERE id IN (SELECT id FROM sub) AND user_id = ?
			   AND parent_id IS NOT NULL
			   AND NOT EXISTS (
			     SELECT 1 FROM notebook p
			     WHERE p.id = notebook.parent_id AND p.user_id = notebook.user_id AND p.deleted_at IS NULL
			   )`,
			id, userID, userID); err != nil {
			return 0, err
		}
	}
	return changes, nil
}

func notebookPurgeAllTrashed(ctx context.Context, q noteQuerier, userID string) (folders, notes int64, err error) {
	resNotes, err := q.ExecContext(ctx,
		`WITH RECURSIVE sub(id) AS (
		   SELECT id FROM notebook WHERE user_id = ? AND deleted_at IS NOT NULL
		   UNION ALL
		   SELECT n.id FROM notebook n JOIN sub ON n.parent_id = sub.id
		 )
		 DELETE FROM note
		 WHERE user_id = ? AND notebook_id IN (SELECT id FROM sub)`, userID, userID)
	if err != nil {
		return 0, 0, err
	}
	notes, _ = resNotes.RowsAffected()
	resFolders, err := q.ExecContext(ctx,
		`DELETE FROM notebook WHERE user_id = ? AND deleted_at IS NOT NULL`, userID)
	if err != nil {
		return 0, 0, err
	}
	folders, _ = resFolders.RowsAffected()
	return folders, notes, nil
}

type notebookPurgeResult struct {
	Folders       int64
	Notes         int64
	PurgedIDs     []string
	AllDeletedIDs []string
}

func notebookPurgeSubtrees(ctx context.Context, q noteQuerier, userID string, ids []string) (*notebookPurgeResult, error) {
	unique := noteUniqueStrings(ids)
	result := &notebookPurgeResult{PurgedIDs: make([]string, 0), AllDeletedIDs: make([]string, 0)}
	for _, chunk := range batch.Chunk(unique, batch.InternalBatchSize) {
		placeholders := notePlaceholders(len(chunk))
		args := make([]any, 0, len(chunk)+3)
		for _, v := range chunk {
			args = append(args, v)
		}
		args = append(args, userID, userID, userID)
		resNotes, err := q.ExecContext(ctx,
			`WITH RECURSIVE sub(id) AS (
			   SELECT id FROM notebook WHERE id IN (`+placeholders+`) AND user_id = ? AND deleted_at IS NOT NULL
			   UNION ALL
			   SELECT n.id FROM notebook n JOIN sub ON n.parent_id = sub.id
			   WHERE n.user_id = ?
			 )
			 DELETE FROM note WHERE user_id = ? AND notebook_id IN (SELECT id FROM sub)`, args...)
		if err != nil {
			return nil, err
		}
		noteChanges, _ := resNotes.RowsAffected()
		result.Notes += noteChanges

		rows, err := q.QueryContext(ctx,
			`WITH RECURSIVE sub(id) AS (
			   SELECT id FROM notebook WHERE id IN (`+placeholders+`) AND user_id = ? AND deleted_at IS NOT NULL
			   UNION ALL
			   SELECT n.id FROM notebook n JOIN sub ON n.parent_id = sub.id
			   WHERE n.user_id = ?
			 )
			 DELETE FROM notebook WHERE user_id = ? AND id IN (SELECT id FROM sub)
			 RETURNING id`, args...)
		if err != nil {
			return nil, err
		}
		deleted := make([]string, 0)
		for rows.Next() {
			var rowID string
			if err := rows.Scan(&rowID); err != nil {
				rows.Close()
				return nil, err
			}
			deleted = append(deleted, rowID)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
		result.Folders += int64(len(deleted))
		result.AllDeletedIDs = append(result.AllDeletedIDs, deleted...)
		chunkSet := make(map[string]bool, len(chunk))
		for _, v := range chunk {
			chunkSet[v] = true
		}
		for _, rowID := range deleted {
			if chunkSet[rowID] {
				result.PurgedIDs = append(result.PurgedIDs, rowID)
			}
		}
	}
	return result, nil
}

func notebookSubtreeHeightAny(ctx context.Context, q noteQuerier, userID, id string) (int, error) {
	var depth int
	err := q.QueryRowContext(ctx,
		`WITH RECURSIVE nodes(id, kind, depth) AS (
		   SELECT id, 'folder', 0 FROM notebook WHERE id = ? AND user_id = ?
		   UNION ALL
		   SELECT b.id, 'folder', nodes.depth + 1
		   FROM notebook b JOIN nodes ON b.parent_id = nodes.id
		   WHERE nodes.kind = 'folder' AND b.user_id = ?
		   UNION ALL
		   SELECT n.id, 'note', nodes.depth + 1
		   FROM note n JOIN nodes ON n.notebook_id = nodes.id
		   WHERE nodes.kind = 'folder' AND n.user_id = ? AND n.status = 'active'
		   UNION ALL
		   SELECT n.id, 'note', nodes.depth + 1
		   FROM note n JOIN nodes ON n.parent_note_id = nodes.id
		   WHERE nodes.kind = 'note' AND n.user_id = ? AND n.status = 'active'
		 )
		 SELECT COALESCE(MAX(depth), 0) AS depth FROM nodes`,
		id, userID, userID, userID, userID).Scan(&depth)
	return depth, err
}

func notebookSubtreeIDs(ctx context.Context, q noteQuerier, userID, id string) ([]string, error) {
	rows, err := q.QueryContext(ctx,
		`WITH RECURSIVE sub(id) AS (
		   SELECT id FROM notebook WHERE id = ? AND user_id = ?
		   UNION ALL
		   SELECT n.id FROM notebook n JOIN sub ON n.parent_id = sub.id
		   WHERE n.user_id = ?
		 )
		 SELECT id FROM sub`, id, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var rowID string
		if err := rows.Scan(&rowID); err != nil {
			return nil, err
		}
		out = append(out, rowID)
	}
	return out, rows.Err()
}

func notebookListDeletedRootsPage(ctx context.Context, q noteQuerier, userID string, limit int64) ([]notebookRow, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+notebookColumnsN+` FROM notebook n
		 LEFT JOIN notebook p ON p.id = n.parent_id
		 WHERE n.user_id = ? AND n.deleted_at IS NOT NULL
		   AND (n.parent_id IS NULL OR p.id IS NULL OR p.deleted_at IS NULL)
		 ORDER BY n.deleted_at DESC, n.updated_at DESC, n.id DESC
		 LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	return scanNotebookRows(rows)
}

const notebookColumnsN = `n.id, n.user_id, n.parent_id, n.name, n.sort_order, n.created_at, n.updated_at, n.deleted_at`

func notebookCountDeletedRoots(ctx context.Context, q noteQuerier, userID string) (int64, error) {
	var total int64
	err := q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM notebook n
		 LEFT JOIN notebook p ON p.id = n.parent_id
		 WHERE n.user_id = ? AND n.deleted_at IS NOT NULL
		   AND (n.parent_id IS NULL OR p.id IS NULL OR p.deleted_at IS NULL)`, userID).Scan(&total)
	return total, err
}

func notebookDeletedRootNoteCounts(ctx context.Context, q noteQuerier, userID string, rootIDs []string) (map[string]int64, error) {
	result := make(map[string]int64)
	if len(rootIDs) == 0 {
		return result, nil
	}
	placeholders := notePlaceholders(len(rootIDs))
	args := make([]any, 0, len(rootIDs)+2)
	args = append(args, userID)
	for _, v := range rootIDs {
		args = append(args, v)
	}
	args = append(args, userID)
	rows, err := q.QueryContext(ctx,
		`WITH RECURSIVE tree(root_id, id) AS (
		   SELECT id, id FROM notebook
		   WHERE user_id = ? AND deleted_at IS NOT NULL AND id IN (`+placeholders+`)
		   UNION ALL
		   SELECT tree.root_id, n.id FROM notebook n
		   JOIN tree ON n.parent_id = tree.id
		   WHERE n.deleted_at IS NOT NULL AND n.user_id = ?
		 )
		 SELECT tree.root_id, COUNT(note.id) AS total
		 FROM tree
		 LEFT JOIN note ON note.notebook_id = tree.id AND note.status = 'active'
		 GROUP BY tree.root_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var rootID string
		var total int64
		if err := rows.Scan(&rootID, &total); err != nil {
			return nil, err
		}
		result[rootID] = total
	}
	return result, rows.Err()
}

// ---------------------------------------------------------------------------
// Notes repo
// ---------------------------------------------------------------------------

func noteFindByID(ctx context.Context, q noteQuerier, userID, noteID string) (*noteRow, error) {
	row, err := scanNoteRow(q.QueryRowContext(ctx,
		`SELECT `+noteColumnsN+` FROM note n
		 WHERE n.user_id = ? AND n.id = ? AND n.status != 'trashed'
		   AND (n.notebook_id IS NULL OR EXISTS (
		     SELECT 1 FROM notebook b WHERE b.id = n.notebook_id AND b.deleted_at IS NULL
		   ))`, userID, noteID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return row, err
}

func noteFindActiveByIDs(ctx context.Context, q noteQuerier, userID string, ids []string) ([]noteRow, error) {
	out := make([]noteRow, 0)
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+1)
		args = append(args, userID)
		for _, v := range chunk {
			args = append(args, v)
		}
		rows, err := q.QueryContext(ctx,
			`SELECT `+noteColumnsN+` FROM note n
			 WHERE n.user_id = ? AND n.id IN (`+notePlaceholders(len(chunk))+`) AND n.status != 'trashed'
			   AND (n.notebook_id IS NULL OR EXISTS (
			     SELECT 1 FROM notebook b WHERE b.id = n.notebook_id AND b.deleted_at IS NULL
			   ))`, args...)
		if err != nil {
			return nil, err
		}
		part, err := scanNoteRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, part...)
	}
	return out, nil
}

func noteCreate(ctx context.Context, q noteQuerier, input struct {
	ID           string
	UserID       string
	NotebookID   *string
	ParentNoteID *string
	Title        string
	Content      string
	Excerpt      string
	TagsText     string
	SortOrder    int64
	Now          int64
}) (*noteRow, error) {
	return scanNoteRow(q.QueryRowContext(ctx,
		`INSERT INTO note
		   (id, user_id, notebook_id, parent_note_id, title, content, excerpt, tags_text, sort_order, status, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?, ?)
		 RETURNING `+noteColumns,
		input.ID, input.UserID, noteNullableArgString(input.NotebookID), noteNullableArgString(input.ParentNoteID),
		input.Title, input.Content, input.Excerpt, input.TagsText, input.SortOrder, input.Now, input.Now))
}

func noteUpdate(ctx context.Context, q noteQuerier, id, userID string, patch noteUpdatePatch) (*noteRow, error) {
	sets := make([]string, 0, 9)
	values := make([]any, 0, 11)
	if patch.Title != nil {
		sets = append(sets, "title = ?")
		values = append(values, *patch.Title)
	}
	if patch.Content != nil {
		sets = append(sets, "content = ?")
		values = append(values, *patch.Content)
	}
	if patch.Excerpt != nil {
		sets = append(sets, "excerpt = ?")
		values = append(values, *patch.Excerpt)
	}
	if patch.TagsText != nil {
		sets = append(sets, "tags_text = ?")
		values = append(values, *patch.TagsText)
	}
	if patch.SetNotebookID {
		sets = append(sets, "notebook_id = ?")
		values = append(values, noteNullableArgString(patch.NotebookID))
	}
	if patch.SetParentNoteID {
		sets = append(sets, "parent_note_id = ?")
		values = append(values, noteNullableArgString(patch.ParentNoteID))
	}
	sets = append(sets, "updated_at = ?")
	values = append(values, patch.Now)
	values = append(values, id, userID)
	row, err := scanNoteRow(q.QueryRowContext(ctx,
		`UPDATE note SET `+strings.Join(sets, ", ")+`
		 WHERE id = ? AND user_id = ?
		 RETURNING `+noteColumns, values...))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return row, err
}

func noteSoftDelete(ctx context.Context, q noteQuerier, id, userID string, now int64) error {
	_, err := q.ExecContext(ctx,
		`WITH RECURSIVE sub(id) AS (
		   SELECT id FROM note WHERE id = ? AND user_id = ?
		   UNION ALL
		   SELECT n.id FROM note n JOIN sub ON n.parent_note_id = sub.id
		   WHERE n.user_id = ?
		 )
		 UPDATE note SET status = 'trashed', deleted_at = ?, updated_at = ?
		 WHERE id IN (SELECT id FROM sub) AND user_id = ? AND status != 'trashed'`,
		id, userID, userID, now, now, userID)
	return err
}

func noteSoftDeleteMany(ctx context.Context, q noteQuerier, userID string, ids []string, now int64) error {
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		placeholders := notePlaceholders(len(chunk))
		args := make([]any, 0, len(chunk)+5)
		for _, v := range chunk {
			args = append(args, v)
		}
		args = append(args, userID, userID, now, now, userID)
		if _, err := q.ExecContext(ctx,
			`WITH RECURSIVE sub(id) AS (
			   SELECT id FROM note WHERE id IN (`+placeholders+`) AND user_id = ?
			   UNION ALL
			   SELECT n.id FROM note n JOIN sub ON n.parent_note_id = sub.id
			   WHERE n.user_id = ?
			 )
			 UPDATE note SET status = 'trashed', deleted_at = ?, updated_at = ?
			 WHERE id IN (SELECT id FROM sub) AND user_id = ? AND status != 'trashed'`, args...); err != nil {
			return err
		}
	}
	return nil
}

func noteIDsByNotebookIDs(ctx context.Context, q noteQuerier, userID string, notebookIDs []string) ([]string, error) {
	out := make([]string, 0)
	for _, chunk := range batch.Chunk(notebookIDs, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+1)
		args = append(args, userID)
		for _, v := range chunk {
			args = append(args, v)
		}
		rows, err := q.QueryContext(ctx,
			`SELECT id FROM note WHERE user_id = ? AND notebook_id IN (`+notePlaceholders(len(chunk))+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var rowID string
			if err := rows.Scan(&rowID); err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, rowID)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return out, nil
}

func noteSubtreeIDs(ctx context.Context, q noteQuerier, userID, id string) ([]string, error) {
	rows, err := q.QueryContext(ctx,
		`WITH RECURSIVE sub(id) AS (
		   SELECT id FROM note WHERE id = ? AND user_id = ?
		   UNION ALL
		   SELECT n.id FROM note n JOIN sub ON n.parent_note_id = sub.id
		   WHERE n.user_id = ?
		 )
		 SELECT id FROM sub`, id, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var rowID string
		if err := rows.Scan(&rowID); err != nil {
			return nil, err
		}
		out = append(out, rowID)
	}
	return out, rows.Err()
}

func noteSubtreeIDsMany(ctx context.Context, q noteQuerier, userID string, ids []string) ([]string, error) {
	seen := make(map[string]bool)
	out := make([]string, 0)
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+2)
		for _, v := range chunk {
			args = append(args, v)
		}
		args = append(args, userID, userID)
		rows, err := q.QueryContext(ctx,
			`WITH RECURSIVE sub(id) AS (
			   SELECT id FROM note WHERE id IN (`+notePlaceholders(len(chunk))+`) AND user_id = ?
			   UNION ALL
			   SELECT n.id FROM note n JOIN sub ON n.parent_note_id = sub.id
			   WHERE n.user_id = ?
			 )
			 SELECT id FROM sub`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var rowID string
			if err := rows.Scan(&rowID); err != nil {
				rows.Close()
				return nil, err
			}
			if !seen[rowID] {
				seen[rowID] = true
				out = append(out, rowID)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return out, nil
}

func noteListTrashedRoots(ctx context.Context, q noteQuerier, userID string, limit, offset int64) ([]noteRow, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+noteColumnsN+` FROM note n
		 LEFT JOIN note p ON p.id = n.parent_note_id
		 WHERE n.user_id = ? AND n.status = 'trashed'
		   AND (n.parent_note_id IS NULL OR p.id IS NULL OR p.status != 'trashed')
		 ORDER BY n.deleted_at DESC, n.updated_at DESC, n.id DESC
		 LIMIT ? OFFSET ?`, userID, limit, offset)
	if err != nil {
		return nil, err
	}
	return scanNoteRows(rows)
}

func noteCountTrashedRoots(ctx context.Context, q noteQuerier, userID string) (int64, error) {
	var total int64
	err := q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM note n
		 LEFT JOIN note p ON p.id = n.parent_note_id
		 WHERE n.user_id = ? AND n.status = 'trashed'
		   AND (n.parent_note_id IS NULL OR p.id IS NULL OR p.status != 'trashed')`, userID).Scan(&total)
	return total, err
}

func noteTrashedSubtreeSizes(ctx context.Context, q noteQuerier, userID string, rootIDs []string) (map[string]int64, error) {
	result := make(map[string]int64)
	if len(rootIDs) == 0 {
		return result, nil
	}
	placeholders := notePlaceholders(len(rootIDs))
	args := make([]any, 0, len(rootIDs)+2)
	args = append(args, userID)
	for _, v := range rootIDs {
		args = append(args, v)
	}
	args = append(args, userID)
	rows, err := q.QueryContext(ctx,
		`WITH RECURSIVE tree(root_id, id) AS (
		   SELECT id, id FROM note
		   WHERE user_id = ? AND status = 'trashed' AND id IN (`+placeholders+`)
		   UNION ALL
		   SELECT tree.root_id, n.id FROM note n
		   JOIN tree ON n.parent_note_id = tree.id
		   WHERE n.status = 'trashed' AND n.user_id = ?
		 )
		 SELECT root_id, COUNT(*) AS total FROM tree GROUP BY root_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var rootID string
		var total int64
		if err := rows.Scan(&rootID, &total); err != nil {
			return nil, err
		}
		result[rootID] = total
	}
	return result, rows.Err()
}

func noteFindAnyByID(ctx context.Context, q noteQuerier, userID, id string) (*noteRow, error) {
	row, err := scanNoteRow(q.QueryRowContext(ctx,
		`SELECT `+noteColumns+` FROM note WHERE user_id = ? AND id = ?`, userID, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return row, err
}

func noteFindAnyByIDs(ctx context.Context, q noteQuerier, userID string, ids []string) ([]noteRow, error) {
	out := make([]noteRow, 0)
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+1)
		args = append(args, userID)
		for _, v := range chunk {
			args = append(args, v)
		}
		rows, err := q.QueryContext(ctx,
			`SELECT `+noteColumns+` FROM note WHERE user_id = ? AND id IN (`+notePlaceholders(len(chunk))+`)`, args...)
		if err != nil {
			return nil, err
		}
		part, err := scanNoteRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, part...)
	}
	return out, nil
}

func noteCountAll(ctx context.Context, q noteQuerier, userID string) (int64, error) {
	var total int64
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM note WHERE user_id = ?`, userID).Scan(&total)
	return total, err
}

func noteCountActive(ctx context.Context, q noteQuerier, userID string) (int64, error) {
	var total int64
	err := q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM note n
		 WHERE n.user_id = ? AND n.status = 'active'
		   AND (n.notebook_id IS NULL OR EXISTS (
		     SELECT 1 FROM notebook b WHERE b.id = n.notebook_id AND b.deleted_at IS NULL
		   ))`, userID).Scan(&total)
	return total, err
}

func noteCountDirectActive(ctx context.Context, q noteQuerier, userID string, notebookID, parentNoteID *string) (int64, error) {
	var total int64
	var err error
	if parentNoteID != nil {
		err = q.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM note
			 WHERE user_id = ? AND parent_note_id = ? AND status = 'active'`,
			userID, *parentNoteID).Scan(&total)
		return total, err
	}
	if notebookID != nil {
		err = q.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM note
			 WHERE user_id = ? AND notebook_id = ? AND parent_note_id IS NULL AND status = 'active'`,
			userID, *notebookID).Scan(&total)
		return total, err
	}
	err = q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM note
		 WHERE user_id = ? AND notebook_id IS NULL AND parent_note_id IS NULL AND status = 'active'`,
		userID).Scan(&total)
	return total, err
}

func noteSubtreeHeight(ctx context.Context, q noteQuerier, userID, id string) (int, error) {
	var depth int
	err := q.QueryRowContext(ctx,
		`WITH RECURSIVE sub(id, depth) AS (
		   SELECT id, 0 FROM note WHERE id = ? AND user_id = ?
		   UNION ALL
		   SELECT n.id, sub.depth + 1
		   FROM note n JOIN sub ON n.parent_note_id = sub.id
		   WHERE n.user_id = ?
		 )
		 SELECT COALESCE(MAX(depth), 0) AS depth FROM sub`, id, userID, userID).Scan(&depth)
	return depth, err
}

func noteSubtreeHeights(ctx context.Context, q noteQuerier, userID string, ids []string) (map[string]int, error) {
	result := make(map[string]int)
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+2)
		for _, v := range chunk {
			args = append(args, v)
		}
		args = append(args, userID, userID)
		rows, err := q.QueryContext(ctx,
			`WITH RECURSIVE sub(root_id, id, depth) AS (
			   SELECT id, id, 0 FROM note WHERE id IN (`+notePlaceholders(len(chunk))+`) AND user_id = ?
			   UNION ALL
			   SELECT sub.root_id, n.id, sub.depth + 1
			   FROM note n JOIN sub ON n.parent_note_id = sub.id
			   WHERE n.user_id = ?
			 )
			 SELECT root_id, COALESCE(MAX(depth), 0) AS depth FROM sub GROUP BY root_id`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var rootID string
			var depth int
			if err := rows.Scan(&rootID, &depth); err != nil {
				rows.Close()
				return nil, err
			}
			result[rootID] = depth
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return result, nil
}

func noteRestoreSubtree(ctx context.Context, q noteQuerier, id, userID string, now int64) (int64, error) {
	res, err := q.ExecContext(ctx,
		`WITH RECURSIVE sub(id) AS (
		   SELECT id FROM note WHERE id = ? AND user_id = ?
		   UNION ALL
		   SELECT n.id FROM note n JOIN sub ON n.parent_note_id = sub.id
		 )
		 UPDATE note SET status = 'active', deleted_at = NULL, updated_at = ?
		 WHERE id IN (SELECT id FROM sub) AND user_id = ? AND status = 'trashed'`,
		id, userID, now, userID)
	if err != nil {
		return 0, err
	}
	changes, _ := res.RowsAffected()
	if changes > 0 {
		if _, err := q.ExecContext(ctx,
			`WITH RECURSIVE sub(id) AS (
			   SELECT id FROM note WHERE id = ? AND user_id = ?
			   UNION ALL
			   SELECT n.id FROM note n JOIN sub ON n.parent_note_id = sub.id
			 )
			 UPDATE note SET notebook_id = NULL
			 WHERE id IN (SELECT id FROM sub) AND user_id = ?
			   AND notebook_id IN (SELECT id FROM notebook WHERE deleted_at IS NOT NULL)`,
			id, userID, userID); err != nil {
			return 0, err
		}
		if _, err := q.ExecContext(ctx,
			`WITH RECURSIVE sub(id) AS (
			   SELECT id FROM note WHERE id = ? AND user_id = ?
			   UNION ALL
			   SELECT n.id FROM note n JOIN sub ON n.parent_note_id = sub.id
			 )
			 UPDATE note SET parent_note_id = NULL
			 WHERE id IN (SELECT id FROM sub) AND user_id = ?
			   AND parent_note_id IS NOT NULL
			   AND NOT EXISTS (
			     SELECT 1 FROM note p
			     WHERE p.id = note.parent_note_id AND p.user_id = note.user_id
			       AND p.status != 'trashed'
			       AND (p.notebook_id IS NULL OR EXISTS (
			         SELECT 1 FROM notebook b WHERE b.id = p.notebook_id AND b.deleted_at IS NULL
			       ))
			   )`,
			id, userID, userID); err != nil {
			return 0, err
		}
	}
	return changes, nil
}

func noteRestoreRootPlacement(ctx context.Context, q noteQuerier, id, userID string, notebookID, parentNoteID *string) error {
	_, err := q.ExecContext(ctx,
		`UPDATE note SET notebook_id = ?, parent_note_id = ?
		 WHERE id = ? AND user_id = ? AND status = 'active'`,
		noteNullableArgString(notebookID), noteNullableArgString(parentNoteID), id, userID)
	return err
}

func notePurge(ctx context.Context, q noteQuerier, id, userID string) (int64, error) {
	res, err := q.ExecContext(ctx,
		`DELETE FROM note WHERE id = ? AND user_id = ? AND status = 'trashed'`, id, userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func notePurgeMany(ctx context.Context, q noteQuerier, userID string, ids []string) ([]string, error) {
	purged := make([]string, 0)
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+1)
		args = append(args, userID)
		for _, v := range chunk {
			args = append(args, v)
		}
		rows, err := q.QueryContext(ctx,
			`DELETE FROM note WHERE user_id = ? AND status = 'trashed' AND id IN (`+notePlaceholders(len(chunk))+`)
			 RETURNING id`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var rowID string
			if err := rows.Scan(&rowID); err != nil {
				rows.Close()
				return nil, err
			}
			purged = append(purged, rowID)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return purged, nil
}

func notePurgeAll(ctx context.Context, q noteQuerier, userID string) (int64, error) {
	res, err := q.ExecContext(ctx, `DELETE FROM note WHERE user_id = ? AND status = 'trashed'`, userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

type noteFilter struct {
	UserID     string
	NotebookID *string
	Tag        string
}

func noteFilterSQL(filter noteFilter) (string, []any) {
	parts := []string{
		"n.user_id = ?",
		"n.status = 'active'",
		`(n.notebook_id IS NULL OR EXISTS (
		   SELECT 1 FROM notebook b WHERE b.id = n.notebook_id AND b.deleted_at IS NULL
		 ))`,
	}
	args := []any{filter.UserID}
	if filter.NotebookID != nil {
		parts = append(parts, "n.notebook_id = ?")
		args = append(args, *filter.NotebookID)
	}
	if filter.Tag != "" {
		parts = append(parts, `EXISTS (
		   SELECT 1 FROM note_tag nt
		   JOIN tag t ON t.id = nt.tag_id
		   WHERE nt.note_id = n.id AND t.name = ? COLLATE NOCASE
		 )`)
		args = append(args, filter.Tag)
	}
	return strings.Join(parts, " AND "), args
}

func noteList(ctx context.Context, q noteQuerier, filter noteFilter, cursor *noteCursor, limit int64) ([]noteRow, error) {
	where, args := noteFilterSQL(filter)
	parts := []string{where}
	if cursor != nil {
		parts = append(parts, "(n.sort_order, n.updated_at, n.id) < (?, ?, ?)")
		args = append(args, cursor.SortOrder, cursor.UpdatedAt, cursor.ID)
	}
	args = append(args, limit)
	rows, err := q.QueryContext(ctx,
		`SELECT `+noteColumnsN+` FROM note n
		 WHERE `+strings.Join(parts, " AND ")+`
		 ORDER BY n.sort_order DESC, n.updated_at DESC, n.id DESC
		 LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	return scanNoteRows(rows)
}

func noteSearchFts(ctx context.Context, q noteQuerier, filter noteFilter, match string, limit, offset int64) ([]noteSearchRow, error) {
	where, args := noteFilterSQL(filter)
	allArgs := make([]any, 0, len(args)+3)
	allArgs = append(allArgs, match)
	allArgs = append(allArgs, args...)
	allArgs = append(allArgs, limit, offset)
	rows, err := q.QueryContext(ctx,
		`SELECT `+noteColumnsN+`,
		        bm25(note_fts, 5.0, 1.0) AS rank,
		        snippet(note_fts, 0, '<mark>', '</mark>', '…', 16) AS title_snippet,
		        snippet(note_fts, 1, '<mark>', '</mark>', '…', 24) AS content_snippet
		 FROM note_fts
		 JOIN note n ON n.rowid = note_fts.rowid
		 WHERE note_fts MATCH ? AND `+where+`
		 ORDER BY rank, n.updated_at DESC, n.id DESC
		 LIMIT ? OFFSET ?`, allArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]noteSearchRow, 0)
	for rows.Next() {
		var row noteSearchRow
		var notebookID, parentNoteID sql.NullString
		var deletedAt sql.NullInt64
		var titleSnippet, contentSnippet sql.NullString
		err := rows.Scan(
			&row.Rowid, &row.ID, &row.UserID, &notebookID, &parentNoteID,
			&row.Title, &row.Content, &row.Excerpt, &row.TagsText,
			&row.Status, &row.SortOrder, &row.CreatedAt, &row.UpdatedAt, &deletedAt,
			&row.Rank, &titleSnippet, &contentSnippet,
		)
		if err != nil {
			return nil, err
		}
		row.NotebookID = noteNullStringPtr(notebookID)
		row.ParentNoteID = noteNullStringPtr(parentNoteID)
		row.DeletedAt = noteNullInt64Ptr(deletedAt)
		row.TitleSnippet = noteNullStringPtr(titleSnippet)
		row.ContentSnippet = noteNullStringPtr(contentSnippet)
		out = append(out, row)
	}
	return out, rows.Err()
}

func noteSearchLike(ctx context.Context, q noteQuerier, filter noteFilter, tokens []string, limit, offset int64) ([]noteRow, error) {
	where, args := noteFilterSQL(filter)
	clauses := make([]string, 0, len(tokens))
	allArgs := append([]any{}, args...)
	for _, token := range tokens {
		pattern := "%" + searchEscapeLike(token) + "%"
		clauses = append(clauses, `(n.title LIKE ? ESCAPE '\' OR n.content LIKE ? ESCAPE '\')`)
		allArgs = append(allArgs, pattern, pattern)
	}
	scoreSQL, scoreArgs := searchSQLScore([]searchSQLField{
		{Expr: "n.title", Weight: 10},
		{Expr: "n.content", Weight: 4},
	}, tokens)
	allArgs = append(allArgs, scoreArgs...)
	allArgs = append(allArgs, limit, offset)
	rows, err := q.QueryContext(ctx,
		`SELECT `+noteColumnsN+` FROM note n
		 WHERE `+where+`
		   AND `+strings.Join(clauses, " AND ")+`
		 ORDER BY `+scoreSQL+` DESC, n.updated_at DESC, n.id DESC
		 LIMIT ? OFFSET ?`, allArgs...)
	if err != nil {
		return nil, err
	}
	return scanNoteRows(rows)
}

func noteListTree(ctx context.Context, q noteQuerier, userID string) ([]noteTreeRow, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT n.id, n.title, n.notebook_id, n.parent_note_id, n.sort_order, n.updated_at, n.excerpt
		 FROM note n
		 WHERE n.user_id = ? AND n.status = 'active'
		   AND (n.notebook_id IS NULL OR EXISTS (
		     SELECT 1 FROM notebook b WHERE b.id = n.notebook_id AND b.deleted_at IS NULL
		   ))
		 ORDER BY n.sort_order DESC, n.updated_at DESC, n.id DESC`, userID)
	if err != nil {
		return nil, err
	}
	return scanNoteTreeRows(rows)
}

func scanNoteTreeRows(rows *sql.Rows) ([]noteTreeRow, error) {
	defer rows.Close()
	out := make([]noteTreeRow, 0)
	for rows.Next() {
		var row noteTreeRow
		var notebookID, parentNoteID sql.NullString
		if err := rows.Scan(&row.ID, &row.Title, &notebookID, &parentNoteID, &row.SortOrder, &row.UpdatedAt, &row.Excerpt); err != nil {
			return nil, err
		}
		row.NotebookID = noteNullStringPtr(notebookID)
		row.ParentNoteID = noteNullStringPtr(parentNoteID)
		out = append(out, row)
	}
	return out, rows.Err()
}

func noteListTreeChildren(ctx context.Context, q noteQuerier, userID string, notebookID, parentNoteID *string, root bool, cursor *noteCursor, limit int64) ([]noteTreeRow, error) {
	parts := []string{
		"n.user_id = ?",
		"n.status = 'active'",
		`(n.notebook_id IS NULL OR EXISTS (
		   SELECT 1 FROM notebook b WHERE b.id = n.notebook_id AND b.deleted_at IS NULL
		 ))`,
	}
	args := []any{userID}
	if root {
		parts = append(parts, "n.notebook_id IS NULL", "n.parent_note_id IS NULL")
	} else if parentNoteID != nil {
		parts = append(parts, "n.parent_note_id = ?")
		args = append(args, *parentNoteID)
	} else {
		parts = append(parts, "n.notebook_id = ?")
		value := ""
		if notebookID != nil {
			value = *notebookID
		}
		args = append(args, value)
		parts = append(parts, "n.parent_note_id IS NULL")
	}
	if cursor != nil {
		parts = append(parts, "(n.sort_order, n.updated_at, n.id) < (?, ?, ?)")
		args = append(args, cursor.SortOrder, cursor.UpdatedAt, cursor.ID)
	}
	args = append(args, limit)
	rows, err := q.QueryContext(ctx,
		`SELECT n.id, n.title, n.notebook_id, n.parent_note_id, n.sort_order, n.updated_at, n.excerpt,
		        EXISTS (
		          SELECT 1 FROM note c
		          WHERE c.parent_note_id = n.id AND c.status = 'active'
		        ) AS has_children
		 FROM note n
		 WHERE `+strings.Join(parts, " AND ")+`
		 ORDER BY n.sort_order DESC, n.updated_at DESC, n.id DESC
		 LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]noteTreeRow, 0)
	for rows.Next() {
		var row noteTreeRow
		var notebookIDVal, parentNoteIDVal sql.NullString
		var hasChildren int
		if err := rows.Scan(&row.ID, &row.Title, &notebookIDVal, &parentNoteIDVal, &row.SortOrder, &row.UpdatedAt, &row.Excerpt, &hasChildren); err != nil {
			return nil, err
		}
		row.NotebookID = noteNullStringPtr(notebookIDVal)
		row.ParentNoteID = noteNullStringPtr(parentNoteIDVal)
		row.HasChildren = hasChildren == 1
		out = append(out, row)
	}
	return out, rows.Err()
}

func noteListAllWithContent(ctx context.Context, q noteQuerier, userID string) ([]noteRow, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+noteColumnsN+` FROM note n
		 WHERE n.user_id = ? AND n.status = 'active'
		   AND (n.notebook_id IS NULL OR EXISTS (
		     SELECT 1 FROM notebook b WHERE b.id = n.notebook_id AND b.deleted_at IS NULL
		   ))
		 ORDER BY n.updated_at DESC, n.id DESC`, userID)
	if err != nil {
		return nil, err
	}
	return scanNoteRows(rows)
}

func noteListByIDsWithContent(ctx context.Context, q noteQuerier, userID string, ids []string) ([]noteRow, error) {
	if len(ids) == 0 {
		return []noteRow{}, nil
	}
	out := make([]noteRow, 0)
	for _, chunk := range batch.Chunk(ids, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+1)
		args = append(args, userID)
		for _, v := range chunk {
			args = append(args, v)
		}
		rows, err := q.QueryContext(ctx,
			`SELECT `+noteColumnsN+` FROM note n
			 WHERE n.user_id = ? AND n.status = 'active' AND n.id IN (`+notePlaceholders(len(chunk))+`)
			   AND (n.notebook_id IS NULL OR EXISTS (
			     SELECT 1 FROM notebook b WHERE b.id = n.notebook_id AND b.deleted_at IS NULL
			   ))`, args...)
		if err != nil {
			return nil, err
		}
		part, err := scanNoteRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, part...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].UpdatedAt != out[j].UpdatedAt {
			return out[i].UpdatedAt > out[j].UpdatedAt
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

func noteMoveDescendantsToNotebook(ctx context.Context, q noteQuerier, noteID string, notebookID *string, userID string, now int64) (int64, error) {
	res, err := q.ExecContext(ctx,
		`WITH RECURSIVE sub(id) AS (
		   SELECT id FROM note WHERE parent_note_id = ? AND user_id = ?
		   UNION ALL
		   SELECT n.id FROM note n JOIN sub ON n.parent_note_id = sub.id WHERE n.user_id = ?
		 )
		 UPDATE note SET notebook_id = ?, updated_at = ?
		 WHERE id IN (SELECT id FROM sub) AND user_id = ?`,
		noteID, userID, userID, noteNullableArgString(notebookID), now, userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func noteMoveDescendantsManyToNotebook(ctx context.Context, q noteQuerier, noteIDs []string, notebookID *string, userID string, now int64) (int64, error) {
	var changes int64
	for _, chunk := range batch.Chunk(noteIDs, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+5)
		for _, v := range chunk {
			args = append(args, v)
		}
		args = append(args, userID, userID, noteNullableArgString(notebookID), now, userID)
		res, err := q.ExecContext(ctx,
			`WITH RECURSIVE sub(id) AS (
			   SELECT id FROM note WHERE id IN (`+notePlaceholders(len(chunk))+`) AND user_id = ?
			   UNION ALL
			   SELECT n.id FROM note n JOIN sub ON n.parent_note_id = sub.id
			   WHERE n.user_id = ?
			 )
			 UPDATE note SET notebook_id = ?, updated_at = ?
			 WHERE id IN (SELECT id FROM sub) AND user_id = ?`, args...)
		if err != nil {
			return changes, err
		}
		n, _ := res.RowsAffected()
		changes += n
	}
	return changes, nil
}

func noteMoveToNotebookRoot(ctx context.Context, q noteQuerier, id, userID string, notebookID *string, sortOrder, now int64) (*noteRow, error) {
	row, err := scanNoteRow(q.QueryRowContext(ctx,
		`UPDATE note SET notebook_id = ?, parent_note_id = NULL, sort_order = ?, updated_at = ?
		 WHERE id = ? AND user_id = ? AND status != 'trashed'
		 RETURNING `+noteColumns,
		noteNullableArgString(notebookID), sortOrder, now, id, userID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return row, err
}

func noteMaxSortOrder(ctx context.Context, q noteQuerier, userID string, notebookID, parentNoteID *string) (int64, error) {
	var value int64
	err := q.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(sort_order), 0) AS value
		 FROM note
		 WHERE user_id = ? AND status = 'active' AND notebook_id IS ? AND parent_note_id IS ?`,
		userID, noteNullableArgString(notebookID), noteNullableArgString(parentNoteID)).Scan(&value)
	return value, err
}

func noteSiblings(ctx context.Context, q noteQuerier, userID string, notebookID, parentNoteID *string) ([]noteSibling, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT id, sort_order FROM note
		 WHERE user_id = ? AND status = 'active' AND notebook_id IS ? AND parent_note_id IS ?
		 ORDER BY sort_order DESC, updated_at DESC, id DESC`,
		userID, noteNullableArgString(notebookID), noteNullableArgString(parentNoteID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]noteSibling, 0)
	for rows.Next() {
		var item noteSibling
		if err := rows.Scan(&item.ID, &item.SortOrder); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func noteSetPosition(ctx context.Context, q noteQuerier, id, userID string, notebookID, parentNoteID *string, sortOrder int64) (*noteRow, error) {
	row, err := scanNoteRow(q.QueryRowContext(ctx,
		`UPDATE note SET notebook_id = ?, parent_note_id = ?, sort_order = ?
		 WHERE id = ? AND user_id = ? AND status != 'trashed'
		 RETURNING `+noteColumns,
		noteNullableArgString(notebookID), noteNullableArgString(parentNoteID), sortOrder, id, userID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return row, err
}

func noteSetSortOrder(ctx context.Context, q noteQuerier, id, userID string, sortOrder int64) error {
	_, err := q.ExecContext(ctx, `UPDATE note SET sort_order = ? WHERE id = ? AND user_id = ?`, sortOrder, id, userID)
	return err
}

func noteSyncTags(ctx context.Context, q noteQuerier, noteID, userID string, names []string) ([]string, error) {
	cleaned := noteNormalizeTags(names)
	if _, err := q.ExecContext(ctx,
		`DELETE FROM note_tag
		 WHERE note_id = ?
		   AND EXISTS (SELECT 1 FROM note WHERE id = ? AND user_id = ?)`,
		noteID, noteID, userID); err != nil {
		return nil, err
	}
	for _, name := range cleaned {
		var tagID string
		err := q.QueryRowContext(ctx,
			`INSERT INTO tag (id, user_id, name, created_at)
			 VALUES (?, ?, ?, ?)
			 ON CONFLICT (user_id, name) DO UPDATE SET name = excluded.name
			 RETURNING id`,
			id.New(), userID, name, timeutil.NowMs()).Scan(&tagID)
		if err != nil {
			return nil, err
		}
		if _, err := q.ExecContext(ctx,
			`INSERT OR IGNORE INTO note_tag (note_id, tag_id) VALUES (?, ?)`, noteID, tagID); err != nil {
			return nil, err
		}
	}
	return cleaned, nil
}

func noteTagsByNoteIDs(ctx context.Context, q noteQuerier, noteIDs []string) (map[string][]string, error) {
	result := make(map[string][]string)
	for _, chunk := range batch.Chunk(noteIDs, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk))
		for _, v := range chunk {
			args = append(args, v)
		}
		rows, err := q.QueryContext(ctx,
			`SELECT nt.note_id, t.name
			 FROM note_tag nt
			 JOIN tag t ON t.id = nt.tag_id
			 WHERE nt.note_id IN (`+notePlaceholders(len(chunk))+`)
			 ORDER BY t.name`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var noteID, name string
			if err := rows.Scan(&noteID, &name); err != nil {
				rows.Close()
				return nil, err
			}
			result[noteID] = append(result[noteID], name)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return result, nil
}

// ---------------------------------------------------------------------------
// Draft repo
// ---------------------------------------------------------------------------

func noteDraftFind(ctx context.Context, q noteQuerier, userID, noteID string) (*noteDraftRow, error) {
	var row noteDraftRow
	err := q.QueryRowContext(ctx,
		`SELECT user_id, note_id, title, content, tags_text, updated_at
		 FROM note_draft WHERE user_id = ? AND note_id = ?`, userID, noteID).Scan(
		&row.UserID, &row.NoteID, &row.Title, &row.Content, &row.TagsText, &row.UpdatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func noteDraftSave(ctx context.Context, q noteQuerier, userID, noteID, title, content, tagsText string, titlePresent, contentPresent, tagsPresent bool, now int64) error {
	_, err := q.ExecContext(ctx,
		`INSERT INTO note_draft (user_id, note_id, title, content, tags_text, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT (user_id, note_id)
		 DO UPDATE SET
		   title = CASE WHEN ? THEN excluded.title ELSE note_draft.title END,
		   content = CASE WHEN ? THEN excluded.content ELSE note_draft.content END,
		   tags_text = CASE WHEN ? THEN excluded.tags_text ELSE note_draft.tags_text END,
		   updated_at = excluded.updated_at`,
		userID, noteID, title, content, tagsText, now, titlePresent, contentPresent, tagsPresent)
	return err
}

func noteDraftRemoveByNotes(ctx context.Context, q noteQuerier, userID string, noteIDs []string) (int64, error) {
	var changes int64
	for _, chunk := range batch.Chunk(noteIDs, batch.InternalBatchSize) {
		args := make([]any, 0, len(chunk)+1)
		args = append(args, userID)
		for _, v := range chunk {
			args = append(args, v)
		}
		res, err := q.ExecContext(ctx,
			`DELETE FROM note_draft WHERE user_id = ? AND note_id IN (`+notePlaceholders(len(chunk))+`)`, args...)
		if err != nil {
			return changes, err
		}
		n, _ := res.RowsAffected()
		changes += n
	}
	return changes, nil
}

func noteDraftRemove(ctx context.Context, q noteQuerier, userID, noteID string) (int64, error) {
	res, err := q.ExecContext(ctx, `DELETE FROM note_draft WHERE user_id = ? AND note_id = ?`, userID, noteID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ---------------------------------------------------------------------------
// Revision repo
// ---------------------------------------------------------------------------

func noteRevisionInsert(ctx context.Context, q noteQuerier, idValue, userID, noteID, title, content string, size, now int64) error {
	if _, err := q.ExecContext(ctx,
		`INSERT INTO note_revision (id, user_id, note_id, title, content, size, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		idValue, userID, noteID, title, content, size, now); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx,
		`DELETE FROM note_revision
		 WHERE user_id = ?
		   AND note_id = ?
		   AND id NOT IN (
		     SELECT id FROM note_revision
		     WHERE user_id = ? AND note_id = ?
		     ORDER BY created_at DESC LIMIT ?
		   )`,
		userID, noteID, userID, noteID, int64(20))
	return err
}

func noteRevisionList(ctx context.Context, q noteQuerier, userID, noteID string) ([]noteRevisionRow, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT id, user_id, note_id, title, size, created_at, '' AS content
		 FROM note_revision
		 WHERE user_id = ? AND note_id = ?
		 ORDER BY created_at DESC`, userID, noteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]noteRevisionRow, 0)
	for rows.Next() {
		var row noteRevisionRow
		if err := rows.Scan(&row.ID, &row.UserID, &row.NoteID, &row.Title, &row.Size, &row.CreatedAt, &row.Content); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func noteRevisionFindOwned(ctx context.Context, q noteQuerier, userID, rid string) (*noteRevisionRow, error) {
	var row noteRevisionRow
	err := q.QueryRowContext(ctx,
		`SELECT id, user_id, note_id, title, content, size, created_at
		 FROM note_revision WHERE user_id = ? AND id = ?`, userID, rid).Scan(
		&row.ID, &row.UserID, &row.NoteID, &row.Title, &row.Content, &row.Size, &row.CreatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func noteRevisionRemoveByNote(ctx context.Context, q noteQuerier, userID, noteID string) (int64, error) {
	res, err := q.ExecContext(ctx,
		`DELETE FROM note_revision WHERE user_id = ? AND note_id = ?`, userID, noteID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
