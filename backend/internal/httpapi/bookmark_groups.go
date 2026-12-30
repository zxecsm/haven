package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/batch"
)

type bmkGroupCreateInput struct {
	Name     string
	ParentID *string
}

type bmkGroupUpdateInput struct {
	Name        *string
	ParentID    *string
	ParentIDSet bool
}

func (s *serverState) registerBookmarkGroupRoutes(api *gin.RouterGroup) {
	groups := api.Group("/bookmark-groups", s.session.requireAuth())
	groups.POST("", s.handleBmkCreateGroup)
	groups.POST("/reorder", s.handleBmkReorderGroups)
	groups.POST("/batch/delete", s.handleBmkRemoveGroups)
	groups.PATCH("/:id", s.handleBmkUpdateGroup)
	groups.DELETE("/:id", s.handleBmkRemoveGroup)
}

func (s *serverState) handleBmkCreateGroup(c *gin.Context) {
	input, err := bmkParseGroupCreateInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	group, err := s.bmkCreateGroup(c.Request.Context(), user.ID, input.Name, input.ParentID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusCreated, group)
}

func (s *serverState) handleBmkUpdateGroup(c *gin.Context) {
	idParam := c.Param("id")
	idValue, err := bmkParseIDParam("id", idParam)
	if err != nil {
		abortWithError(c, err)
		return
	}
	input, err := bmkParseGroupUpdateInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	group, err := s.bmkUpdateGroup(c.Request.Context(), user.ID, idValue, &input)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, group)
}

func (s *serverState) handleBmkRemoveGroup(c *gin.Context) {
	idParam := c.Param("id")
	idValue, err := bmkParseIDParam("id", idParam)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.bmkRemoveGroup(c.Request.Context(), user.ID, idValue); err != nil {
		abortWithError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *serverState) handleBmkReorderGroups(c *gin.Context) {
	input, err := s.bmkParseGroupReorderInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	moved, err := s.bmkReorderGroups(c.Request.Context(), user.ID, input.IDs, input.GroupID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"moved": moved})
}

func (s *serverState) handleBmkRemoveGroups(c *gin.Context) {
	ids, err := s.bmkParseIDsInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	removed, err := s.bmkRemoveGroups(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"removed": removed})
}

func (s *serverState) bmkTree(ctx context.Context, userID string) ([]bmkPublicGroup, *bmkPublicCounts, error) {
	q := s.db.SQL
	rows, err := bmkGroupListByUser(ctx, q, userID)
	if err != nil {
		return nil, nil, err
	}
	groups := make([]bmkPublicGroup, 0, len(rows))
	for _, row := range rows {
		groups = append(groups, bmkToPublicGroup(row))
	}
	counts, err := bmkBookmarkCounts(ctx, q, userID)
	if err != nil {
		return nil, nil, err
	}
	return groups, counts, nil
}

func (s *serverState) bmkEmit(userID string, data any) {
	s.pushToUser(userID, "bookmarks", data)
}

func (s *serverState) bmkCreateGroup(ctx context.Context, userID, name string, parentID *string) (*bmkPublicGroup, error) {
	trimmed := bmkSliceJS(strings.TrimSpace(name), 64)
	if trimmed == "" {
		return nil, apperr.BadRequest("分组名称不能为空")
	}
	var row *bmkGroupRow
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if parentID != nil {
			parent, err := bmkGroupFindOwned(ctx, tx, userID, *parentID)
			if err != nil {
				return err
			}
			if parent == nil {
				return apperr.BadRequest("父分组不存在")
			}
		}
		if err := s.bmkAssertCanCreateGroup(ctx, tx, userID, parentID); err != nil {
			return err
		}
		now := bmkNow()
		sortOrder := now
		var maxOrder int64
		var parentArg any
		if parentID != nil {
			parentArg = *parentID
		}
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(sort_order), 0) FROM bmk_group WHERE user_id = ? AND parent_id IS ?", userID, parentArg).Scan(&maxOrder); err != nil {
			return err
		}
		if sortOrder <= maxOrder {
			sortOrder = maxOrder + 1
		}
		created, err := bmkGroupCreate(ctx, tx, bmkNewID(), userID, parentID, trimmed, sortOrder, now)
		if err != nil {
			return err
		}
		row = created
		return nil
	})
	if err != nil {
		return nil, err
	}
	group := bmkToPublicGroup(row)
	s.bmkEmit(userID, map[string]any{"kind": "group-created", "group": group})
	return &group, nil
}

func (s *serverState) bmkAssertGroupParent(ctx context.Context, q bmkSQL, userID, idValue, parentID string) error {
	if parentID == idValue {
		return apperr.BadRequest("不能把分组移动到自身")
	}
	seen := map[string]struct{}{idValue: {}}
	cursorID := parentID
	for cursorID != "" {
		if _, ok := seen[cursorID]; ok {
			return apperr.BadRequest("不能把分组移动到自己的子分组")
		}
		seen[cursorID] = struct{}{}
		row, err := bmkGroupFindOwned(ctx, q, userID, cursorID)
		if err != nil {
			return err
		}
		if row == nil {
			return apperr.BadRequest("父分组不存在")
		}
		if row.ParentID.Valid {
			cursorID = row.ParentID.String
		} else {
			cursorID = ""
		}
	}
	return nil
}

func (s *serverState) bmkUpdateGroup(ctx context.Context, userID, idValue string, patch *bmkGroupUpdateInput) (*bmkPublicGroup, error) {
	var row *bmkGroupRow
	var previousParent any
	nameChanged := false
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		existing, err := bmkGroupFindOwned(ctx, tx, userID, idValue)
		if err != nil {
			return err
		}
		if existing == nil {
			return apperr.NotFound("分组不存在")
		}
		if patch.ParentIDSet && patch.ParentID != nil {
			if err := s.bmkAssertGroupParent(ctx, tx, userID, idValue, *patch.ParentID); err != nil {
				return err
			}
			if err := s.bmkAssertCanMoveGroup(ctx, tx, userID, idValue, patch.ParentID); err != nil {
				return err
			}
		}
		var namePtr *string
		if patch.Name != nil {
			name := bmkSliceJS(strings.TrimSpace(*patch.Name), 64)
			if name == "" {
				name = existing.Name
			}
			if name == "" {
				return apperr.BadRequest("分组名称不能为空")
			}
			namePtr = &name
		}
		updated, err := bmkGroupUpdate(ctx, tx, idValue, bmkGroupPatch{
			Name:      namePtr,
			ParentID:  patch.ParentID,
			ParentSet: patch.ParentIDSet,
		}, bmkNow())
		if err != nil {
			return err
		}
		row = updated
		if existing.ParentID.Valid {
			previousParent = existing.ParentID.String
		}
		nameChanged = row.Name != existing.Name
		return nil
	})
	if err != nil {
		return nil, err
	}
	group := bmkToPublicGroup(row)
	s.bmkEmit(userID, map[string]any{
		"kind":             "group-updated",
		"group":            group,
		"previousParentId": previousParent,
	})
	if nameChanged {
		s.sharePublish(userID)
	}
	return &group, nil
}

func (s *serverState) bmkRemoveGroup(ctx context.Context, userID, idValue string) error {
	var ids, trashed []string
	var revoked int
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		existing, err := bmkGroupFindOwned(ctx, tx, userID, idValue)
		if err != nil {
			return err
		}
		if existing == nil {
			return apperr.NotFound("分组不存在")
		}
		groups, err := bmkGroupListByUser(ctx, tx, userID)
		if err != nil {
			return err
		}
		ids = []string{idValue}
		idsSet := map[string]struct{}{idValue: {}}
		grew := true
		for grew {
			grew = false
			for _, item := range groups {
				if item.ParentID.Valid {
					if _, ok := idsSet[item.ParentID.String]; ok {
						if _, exists := idsSet[item.ID]; !exists {
							idsSet[item.ID] = struct{}{}
							ids = append(ids, item.ID)
							grew = true
						}
					}
				}
			}
		}
		trashed, err = bmkBookmarkTrashByGroups(ctx, tx, userID, ids, bmkNow())
		if err != nil {
			return err
		}
		revoked, err = s.bmkRevokeShareTargetsTx(ctx, tx, userID, ids)
		if err != nil {
			return err
		}
		if _, err := bmkGroupRemove(ctx, tx, userID, idValue); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.bmkEmit(userID, map[string]any{"kind": "group-removed", "ids": ids})
	if len(trashed) > 0 {
		s.bmkEmit(userID, map[string]any{"kind": "bookmark-trashed", "ids": trashed})
	}
	if revoked > 0 {
		s.pushToUser(userID, "shares", map[string]any{"type": "shares"})
	}
	return nil
}

func (s *serverState) bmkReorderGroups(ctx context.Context, userID string, ids []string, parentID *string) (int, error) {
	unique := bmkUniqueStrings(ids)
	var moved int
	now := bmkNow()
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if parentID != nil {
			parent, err := bmkGroupFindOwned(ctx, tx, userID, *parentID)
			if err != nil {
				return err
			}
			if parent == nil {
				return apperr.BadRequest("父分组不存在")
			}
		}
		for _, idValue := range unique {
			row, err := bmkGroupFindOwned(ctx, tx, userID, idValue)
			if err != nil {
				return err
			}
			if row == nil {
				return apperr.NotFound("分组不存在")
			}
			if parentID != nil {
				if err := s.bmkAssertGroupParent(ctx, tx, userID, idValue, *parentID); err != nil {
					return err
				}
			}
			if err := s.bmkAssertCanMoveGroup(ctx, tx, userID, idValue, parentID); err != nil {
				return err
			}
		}
		var txErr error
		moved, txErr = bmkGroupReorder(ctx, tx, userID, unique, parentID, now)
		return txErr
	})
	if err != nil {
		return 0, err
	}
	var parentValue any
	if parentID != nil {
		parentValue = *parentID
	}
	s.bmkEmit(userID, map[string]any{"kind": "group-reordered", "ids": unique, "parentId": parentValue})
	return moved, nil
}

func (s *serverState) bmkRemoveGroups(ctx context.Context, userID string, ids []string) (int, error) {
	unique := bmkUniqueStrings(ids)
	if len(unique) == 0 {
		return 0, apperr.BadRequest("请选择要删除的分组")
	}
	var removed, trashed []string
	var revoked int
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		groups, err := bmkGroupListByUser(ctx, tx, userID)
		if err != nil {
			return err
		}
		byID := make(map[string]*bmkGroupRow, len(groups))
		for _, group := range groups {
			byID[group.ID] = group
		}
		for _, idValue := range unique {
			if _, ok := byID[idValue]; !ok {
				return apperr.NotFound("分组不存在")
			}
		}
		selected := make(map[string]struct{}, len(unique))
		for _, idValue := range unique {
			selected[idValue] = struct{}{}
		}
		topmost := make([]string, 0, len(unique))
		for _, idValue := range unique {
			parent := ""
			if row := byID[idValue]; row != nil && row.ParentID.Valid {
				parent = row.ParentID.String
			}
			isTop := true
			visited := make(map[string]struct{})
			for parent != "" {
				if _, ok := selected[parent]; ok {
					isTop = false
					break
				}
				if _, ok := visited[parent]; ok {
					break
				}
				visited[parent] = struct{}{}
				if row := byID[parent]; row != nil && row.ParentID.Valid {
					parent = row.ParentID.String
				} else {
					parent = ""
				}
			}
			if isTop {
				topmost = append(topmost, idValue)
			}
		}
		removed = make([]string, 0)
		removedSet := make(map[string]struct{})
		var collect func(id string)
		collect = func(id string) {
			if _, ok := removedSet[id]; ok {
				return
			}
			removedSet[id] = struct{}{}
			removed = append(removed, id)
			for _, group := range groups {
				if group.ParentID.Valid && group.ParentID.String == id {
					collect(group.ID)
				}
			}
		}
		for _, idValue := range topmost {
			collect(idValue)
		}
		trashed, err = bmkBookmarkTrashByGroups(ctx, tx, userID, removed, bmkNow())
		if err != nil {
			return err
		}
		revoked, err = s.bmkRevokeShareTargetsTx(ctx, tx, userID, removed)
		if err != nil {
			return err
		}
		for _, idValue := range topmost {
			if _, err := bmkGroupRemove(ctx, tx, userID, idValue); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	s.bmkEmit(userID, map[string]any{"kind": "group-removed", "ids": removed})
	if len(trashed) > 0 {
		s.bmkEmit(userID, map[string]any{"kind": "bookmark-trashed", "ids": trashed})
	}
	if revoked > 0 {
		s.pushToUser(userID, "shares", map[string]any{"type": "shares"})
	}
	return len(removed), nil
}

func (s *serverState) bmkRevokeShareTargetsTx(ctx context.Context, tx *sql.Tx, userID string, targetIDs []string) (int, error) {
	if s.db == nil {
		return 0, nil
	}
	unique := make([]string, 0, len(targetIDs))
	seen := make(map[string]struct{}, len(targetIDs))
	for _, value := range targetIDs {
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		unique = append(unique, value)
	}
	if len(unique) == 0 {
		return 0, nil
	}
	now := bmkNow()
	removed := 0
	for _, chunk := range batch.Chunk(unique, batch.InternalBatchSize) {
		placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(chunk)), ", ")
		args := make([]any, 0, len(chunk)+2)
		args = append(args, now, userID)
		for _, value := range chunk {
			args = append(args, value)
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE share SET revoked_at = ?
			 WHERE user_id = ? AND kind = 'bookmark_group' AND revoked_at IS NULL
			   AND target_id IN (`+placeholders+`)`, args...)
		if err != nil {
			return 0, fmt.Errorf("撤销分组分享失败: %w", err)
		}
		n, _ := res.RowsAffected()
		removed += int(n)
	}
	return removed, nil
}
