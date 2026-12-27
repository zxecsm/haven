package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/sortkey"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

// ---------------------------------------------------------------------------
// Validation helpers
// ---------------------------------------------------------------------------

func notebookParseIDParam(c *gin.Context) (string, error) {
	value := c.Param("id")
	if !id.IsUlid(value) {
		return "", fieldError("id", "ID 格式不正确")
	}
	return value, nil
}

func parseNotebookListQuery(c *gin.Context) (*notebookListQuery, error) {
	obj := noteQueryObject(c)
	out := &notebookListQuery{}
	q, present, err := noteOptionalString(obj, "q", 0, 64, "", "", true)
	if err != nil {
		return nil, err
	}
	if present {
		out.Q = q
	}
	if v, present := obj["limit"]; present {
		min, max := noteNumberBounds(1, 500)
		limit, err := noteParseCoercedNumber("limit", v, true, min, true, max)
		if err != nil {
			return nil, err
		}
		out.Limit = &limit
	}
	return out, nil
}

func parseNotebookCreateInput(c *gin.Context) (*notebookCreateInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	out := &notebookCreateInput{}
	name, err := noteRequiredString(obj, "name", 1, 64, "", "", true)
	if err != nil {
		return nil, err
	}
	out.Name = name
	parentID, _, err := noteOptionalUlid(obj, "parentId")
	if err != nil {
		return nil, err
	}
	out.ParentID = parentID
	return out, nil
}

func parseNotebookUpdateInput(c *gin.Context) (*notebookUpdateInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	out := &notebookUpdateInput{}
	hasAny := false
	if name, present, err := noteOptionalString(obj, "name", 1, 64, "", "", true); err != nil {
		return nil, err
	} else if present {
		hasAny = true
		out.Name = &name
	}
	parentID, err := noteNullishUlid(obj, "parentId")
	if err != nil {
		return nil, err
	}
	if parentID.Present {
		hasAny = true
	}
	out.ParentID = parentID
	if v, present := obj["sortOrder"]; present {
		hasAny = true
		min := 0.0
		max := 1_000_000.0
		value, err := noteParseStrictInt("sortOrder", v, &min, true, &max)
		if err != nil {
			return nil, err
		}
		out.SortOrder = &value
	}
	if !hasAny {
		return nil, fieldError("", "至少提供一个要修改的字段")
	}
	return out, nil
}

func parseNotebookPositionInput(c *gin.Context) (*notebookPositionInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	out := &notebookPositionInput{}
	if out.ParentID, err = noteNullishUlid(obj, "parentId"); err != nil {
		return nil, err
	}
	if out.BeforeID, err = noteNullishUlid(obj, "beforeId"); err != nil {
		return nil, err
	}
	if out.AfterID, err = noteNullishUlid(obj, "afterId"); err != nil {
		return nil, err
	}
	if out.BeforeID.Present && out.BeforeID.Value != nil && out.AfterID.Present && out.AfterID.Value != nil {
		return nil, fieldError("", "不能同时指定前后锚点")
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func notebookToPublic(row *notebookRow) notebookPublic {
	return notebookPublic{
		ID: row.ID, Name: row.Name, ParentID: row.ParentID, SortOrder: row.SortOrder,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

func notebookZhKey(name string) string {
	return sortkey.Pinyin(strings.ToLower(name))
}

func notebookCompareRows(a, b *notebookRow) bool {
	if a.SortOrder != b.SortOrder {
		return a.SortOrder < b.SortOrder
	}
	ka, kb := notebookZhKey(a.Name), notebookZhKey(b.Name)
	if ka != kb {
		return ka < kb
	}
	if a.Name != b.Name {
		return a.Name < b.Name
	}
	return a.ID < b.ID
}

func (s *serverState) assertFolderParent(ctx context.Context, q noteQuerier, userID, folderID, parentID string) error {
	if parentID == folderID {
		return apperr.BadRequest("不能把文件夹移动到自身")
	}
	seen := map[string]bool{folderID: true}
	cursor := parentID
	for cursor != "" {
		if seen[cursor] {
			return apperr.BadRequest("不能把文件夹移动到自己的子文件夹")
		}
		seen[cursor] = true
		row, err := notebookFindOwned(ctx, q, userID, cursor)
		if err != nil {
			return err
		}
		if row == nil {
			return apperr.BadRequest("父文件夹不存在")
		}
		if row.ParentID == nil {
			cursor = ""
		} else {
			cursor = *row.ParentID
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Notebook service + handlers
// ---------------------------------------------------------------------------

func (s *serverState) registerNotebookRoutes(api *gin.RouterGroup) {
	notebooks := api.Group("/notebooks", s.session.requireAuth())
	notebooks.GET("/count", s.handleNotebookCount)
	notebooks.GET("", s.handleNotebookList)
	notebooks.POST("", s.handleNotebookCreate)
	notebooks.PATCH("/:id/position", s.handleNotebookPosition)
	notebooks.PATCH("/:id", s.handleNotebookUpdate)
	notebooks.POST("/restore-batch", s.handleNotebookRestoreBatch)
	notebooks.POST("/purge", s.handleNotebookPurge)
	notebooks.DELETE("/:id", s.handleNotebookDelete)
}

func (s *serverState) handleNotebookCount(c *gin.Context) {
	user := currentUserFrom(c)
	total, err := notebookCountActive(c.Request.Context(), s.db.SQL, user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, notebookCountResponse{Total: total})
}

func (s *serverState) handleNotebookList(c *gin.Context) {
	query, err := parseNotebookListQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ctx := c.Request.Context()
	user := currentUserFrom(c)
	keyword := noteTrimSpace(query.Q)
	if keyword == "" {
		rows, err := notebookListByUser(ctx, s.db.SQL, user.ID)
		if err != nil {
			abortWithError(c, err)
			return
		}
		out := make([]notebookPublic, 0, len(rows))
		for i := range rows {
			out = append(out, notebookToPublic(&rows[i]))
		}
		c.JSON(http.StatusOK, out)
		return
	}
	limit := 200
	if query.Limit != nil {
		limit = int(*query.Limit)
	}
	matched, err := notebookSearchByUser(ctx, s.db.SQL, user.ID, keyword, limit)
	if err != nil {
		abortWithError(c, err)
		return
	}
	rows := make(map[string]*notebookRow, len(matched))
	for i := range matched {
		row := matched[i]
		rows[row.ID] = &row
	}
	pending := make(map[string]bool)
	for i := range matched {
		parentID := matched[i].ParentID
		if parentID != nil && !notebookRowsHas(rows, *parentID) {
			pending[*parentID] = true
		}
	}
	for depth := 0; depth < 32 && len(pending) > 0; depth++ {
		ids := make([]string, 0, len(pending))
		for value := range pending {
			ids = append(ids, value)
		}
		parents, err := notebookListByIDs(ctx, s.db.SQL, user.ID, ids)
		if err != nil {
			abortWithError(c, err)
			return
		}
		next := make(map[string]bool)
		for i := range parents {
			row := parents[i]
			if _, ok := rows[row.ID]; ok {
				continue
			}
			copied := row
			rows[row.ID] = &copied
			if row.ParentID != nil {
				if _, ok := rows[*row.ParentID]; !ok {
					next[*row.ParentID] = true
				}
			}
		}
		pending = next
	}
	list := make([]*notebookRow, 0, len(rows))
	for _, row := range rows {
		list = append(list, row)
	}
	sort.SliceStable(list, func(i, j int) bool { return notebookCompareRows(list[i], list[j]) })
	out := make([]notebookPublic, 0, len(list))
	for _, row := range list {
		out = append(out, notebookToPublic(row))
	}
	c.JSON(http.StatusOK, out)
}

func notebookRowsHas(rows map[string]*notebookRow, key string) bool {
	_, ok := rows[key]
	return ok
}

func (s *serverState) handleNotebookCreate(c *gin.Context) {
	input, err := parseNotebookCreateInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ctx := c.Request.Context()
	user := currentUserFrom(c)
	if input.ParentID != nil {
		parent, err := notebookFindOwned(ctx, s.db.SQL, user.ID, *input.ParentID)
		if err != nil {
			abortWithError(c, err)
			return
		}
		if parent == nil {
			abortWithError(c, apperr.BadRequest("父文件夹不存在"))
			return
		}
	}
	if err := s.assertCanCreateFolder(ctx, s.db.SQL, user.ID, input.ParentID); err != nil {
		abortWithError(c, err)
		return
	}
	maxOrder, err := notebookMaxSortOrder(ctx, s.db.SQL, user.ID, input.ParentID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	row, err := notebookCreate(ctx, s.db.SQL, struct {
		ID        string
		UserID    string
		ParentID  *string
		Name      string
		SortOrder int64
		Now       int64
	}{
		ID: id.New(), UserID: user.ID, ParentID: input.ParentID, Name: input.Name,
		SortOrder: maxOrder + 1024, Now: timeutil.NowMs(),
	})
	if err != nil {
		abortWithError(c, err)
		return
	}
	if row == nil {
		abortWithError(c, errors.New("创建笔记本失败"))
		return
	}
	public := notebookToPublic(row)
	s.pushToUser(user.ID, "notes", notebookCreatedEvent{Kind: "folder-created", Folder: public})
	c.JSON(http.StatusCreated, public)
}

func (s *serverState) handleNotebookUpdate(c *gin.Context) {
	folderID, err := notebookParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	input, err := parseNotebookUpdateInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ctx := c.Request.Context()
	user := currentUserFrom(c)
	existing, err := notebookFindOwned(ctx, s.db.SQL, user.ID, folderID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if existing == nil {
		abortWithError(c, apperr.NotFound("文件夹不存在"))
		return
	}
	if input.ParentID.Present && input.ParentID.Value != nil {
		if err := s.assertFolderParent(ctx, s.db.SQL, user.ID, folderID, *input.ParentID.Value); err != nil {
			abortWithError(c, err)
			return
		}
	}
	if input.ParentID.Present && !notePtrStringEqual(input.ParentID.Value, existing.ParentID) {
		if err := s.assertCanMoveFolder(ctx, s.db.SQL, user.ID, folderID, input.ParentID.Value); err != nil {
			abortWithError(c, err)
			return
		}
	}
	row, err := notebookUpdate(ctx, s.db.SQL, folderID, user.ID, notebookUpdatePatch{
		Name: input.Name, ParentID: input.ParentID, SortOrder: input.SortOrder,
	})
	if err != nil {
		abortWithError(c, err)
		return
	}
	if row == nil {
		abortWithError(c, errors.New("更新笔记本失败"))
		return
	}
	public := notebookToPublic(row)
	s.pushToUser(user.ID, "notes", notebookUpdatedEvent{
		Kind: "folder-updated", Folder: public, PreviousParentID: existing.ParentID,
	})
	if row.Name != existing.Name {
		s.pushToUser(user.ID, "shares", sharesChangedEvent{Type: "shares"})
	}
	c.JSON(http.StatusOK, public)
}

func (s *serverState) handleNotebookPosition(c *gin.Context) {
	folderID, err := notebookParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	input, err := parseNotebookPositionInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ctx := c.Request.Context()
	user := currentUserFrom(c)
	existing, err := notebookFindOwned(ctx, s.db.SQL, user.ID, folderID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if existing == nil {
		abortWithError(c, apperr.NotFound("文件夹不存在"))
		return
	}

	var anchorID *string
	if input.BeforeID.Present && input.BeforeID.Value != nil {
		anchorID = input.BeforeID.Value
	} else if input.AfterID.Present && input.AfterID.Value != nil {
		anchorID = input.AfterID.Value
	}
	if anchorID != nil && *anchorID == folderID {
		c.JSON(http.StatusOK, notebookPositionResponse{
			Folder: notebookToPublic(existing), Siblings: []notebookOrder{},
		})
		return
	}
	var anchor *notebookRow
	if anchorID != nil {
		anchor, err = notebookFindOwned(ctx, s.db.SQL, user.ID, *anchorID)
		if err != nil {
			abortWithError(c, err)
			return
		}
	}
	var parentID *string
	if input.ParentID.Present {
		parentID = input.ParentID.Value
	} else if anchor != nil {
		parentID = anchor.ParentID
	} else {
		parentID = existing.ParentID
	}
	if parentID != nil {
		if err := s.assertFolderParent(ctx, s.db.SQL, user.ID, folderID, *parentID); err != nil {
			abortWithError(c, err)
			return
		}
	}
	if !notePtrStringEqual(parentID, existing.ParentID) {
		if err := s.assertCanMoveFolder(ctx, s.db.SQL, user.ID, folderID, parentID); err != nil {
			abortWithError(c, err)
			return
		}
	}
	if anchor != nil && !notePtrStringEqual(anchor.ParentID, parentID) {
		anchor = nil
	}

	allSiblings, err := notebookSiblings(ctx, s.db.SQL, user.ID, parentID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	siblings := make([]notebookRow, 0, len(allSiblings))
	for _, row := range allSiblings {
		if row.ID != folderID {
			siblings = append(siblings, row)
		}
	}
	sort.SliceStable(siblings, func(i, j int) bool { return notebookCompareRows(&siblings[i], &siblings[j]) })

	insertIndex := len(siblings)
	if anchor != nil {
		anchorIndex := -1
		for i := range siblings {
			if siblings[i].ID == anchor.ID {
				anchorIndex = i
				break
			}
		}
		if anchorIndex >= 0 {
			insertIndex = anchorIndex
			if input.AfterID.Present && input.AfterID.Value != nil {
				insertIndex++
			}
		}
	}

	orderedIDs := make([]string, 0, len(siblings)+1)
	for i := 0; i < insertIndex; i++ {
		orderedIDs = append(orderedIDs, siblings[i].ID)
	}
	orderedIDs = append(orderedIDs, folderID)
	for i := insertIndex; i < len(siblings); i++ {
		orderedIDs = append(orderedIDs, siblings[i].ID)
	}
	orders := make([]notebookOrder, 0, len(orderedIDs))
	for i, value := range orderedIDs {
		orders = append(orders, notebookOrder{ID: value, SortOrder: int64(i+1) * 1024})
	}

	var moved *notebookRow
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		for _, order := range orders {
			if order.ID == folderID {
				row, err := notebookSetPosition(ctx, tx, folderID, user.ID, parentID, order.SortOrder)
				if err != nil {
					return err
				}
				moved = row
			} else {
				if err := notebookSetSortOrder(ctx, tx, order.ID, user.ID, order.SortOrder); err != nil {
					return err
				}
			}
		}
		if moved == nil {
			return errors.New("更新分类位置失败")
		}
		return nil
	})
	if err != nil {
		abortWithError(c, err)
		return
	}
	public := notebookToPublic(moved)
	s.pushToUser(user.ID, "notes", notebookUpdatedEvent{
		Kind: "folder-updated", Folder: public, PreviousParentID: existing.ParentID, Siblings: orders,
	})
	c.JSON(http.StatusOK, notebookPositionResponse{Folder: public, Siblings: orders})
}

func (s *serverState) handleNotebookRestoreBatch(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ids, err := s.noteParseBulkIDList(obj, "ids")
	if err != nil {
		abortWithError(c, err)
		return
	}
	ctx := c.Request.Context()
	user := currentUserFrom(c)
	restored := 0
	skipped := 0
	restoredIDs := make([]string, 0)
	ordered := noteUniqueStrings(ids)
	rows, err := notebookFindAnyOwnedByIDs(ctx, s.db.SQL, user.ID, ordered)
	if err != nil {
		abortWithError(c, err)
		return
	}
	rowsByID := make(map[string]*notebookRow, len(rows))
	for i := range rows {
		rowsByID[rows[i].ID] = &rows[i]
	}
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		for _, folderID := range ordered {
			row := rowsByID[folderID]
			if row == nil || row.DeletedAt == nil {
				skipped++
				continue
			}
			if err := s.assertCanRestoreFolder(ctx, tx, user.ID, folderID, row); err != nil {
				if noteIsAppErrorStatus(err, 400) {
					skipped++
					continue
				}
				return err
			}
			subtreeIDs, err := notebookSubtreeIDs(ctx, tx, user.ID, folderID)
			if err != nil {
				return err
			}
			if _, err := notebookRestoreSubtree(ctx, tx, folderID, user.ID, timeutil.NowMs()); err != nil {
				if noteIsAppErrorStatus(err, 400) {
					skipped++
					continue
				}
				return err
			}
			restored++
			restoredIDs = append(restoredIDs, subtreeIDs...)
		}
		return nil
	})
	if err != nil {
		abortWithError(c, err)
		return
	}
	if len(restoredIDs) > 0 {
		s.pushToUser(user.ID, "notes", notesIDsEvent{Kind: "folder-restored", IDs: noteUniqueStrings(restoredIDs)})
	}
	c.JSON(http.StatusOK, notebookRestoreManyResponse{Restored: restored, Skipped: skipped})
}

func (s *serverState) handleNotebookPurge(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ids, err := s.noteParseBulkIDList(obj, "ids")
	if err != nil {
		abortWithError(c, err)
		return
	}
	ctx := c.Request.Context()
	user := currentUserFrom(c)
	var result *notebookPurgeResult
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		value, err := notebookPurgeSubtrees(ctx, tx, user.ID, ids)
		if err != nil {
			return err
		}
		result = value
		return nil
	})
	if err != nil {
		abortWithError(c, err)
		return
	}
	eventIDs := result.AllDeletedIDs
	if len(eventIDs) == 0 {
		eventIDs = result.PurgedIDs
	}
	if len(eventIDs) > 0 {
		s.pushToUser(user.ID, "notes", notesIDsEvent{Kind: "folder-purged", IDs: eventIDs})
	}
	c.JSON(http.StatusOK, notebookPurgeResponse{Folders: result.Folders, Notes: result.Notes})
}

func (s *serverState) handleNotebookDelete(c *gin.Context) {
	folderID, err := notebookParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ctx := c.Request.Context()
	user := currentUserFrom(c)
	existing, err := notebookFindOwned(ctx, s.db.SQL, user.ID, folderID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if existing == nil {
		abortWithError(c, apperr.NotFound("文件夹不存在"))
		return
	}
	subtreeIDs, err := notebookSubtreeIDs(ctx, s.db.SQL, user.ID, folderID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	noteIDs, err := noteIDsByNotebookIDs(ctx, s.db.SQL, user.ID, subtreeIDs)
	if err != nil {
		abortWithError(c, err)
		return
	}
	var sharesRevoked int64
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		now := timeutil.NowMs()
		if _, err := notebookSoftDeleteSubtree(ctx, tx, folderID, user.ID, now); err != nil {
			return err
		}
		removedNotebooks, err := noteShareRevokeByTargets(ctx, tx, user.ID, "notebook", subtreeIDs, now)
		if err != nil {
			return err
		}
		removedNotes, err := noteShareRevokeByTargets(ctx, tx, user.ID, "note", noteIDs, now)
		if err != nil {
			return err
		}
		sharesRevoked = removedNotebooks + removedNotes
		return nil
	})
	if err != nil {
		abortWithError(c, err)
		return
	}
	if sharesRevoked > 0 {
		s.pushToUser(user.ID, "shares", sharesChangedEvent{Type: "shares"})
	}
	s.pushToUser(user.ID, "notes", notebookDeletedEvent{Kind: "folder-deleted", IDs: subtreeIDs, RootID: folderID})
	c.Status(http.StatusNoContent)
}
