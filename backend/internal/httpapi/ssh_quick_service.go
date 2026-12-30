package httpapi

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

const sshMaxHistory = 200

func sshToQuickGroupPublic(row *sshQuickGroupRow) sshQuickGroupPublic {
	return sshQuickGroupPublic{
		ID:        row.ID,
		Title:     row.Title,
		IsDefault: row.IsDefault == 1,
		SortOrder: row.SortOrder,
		Commands:  []sshQuickCommandPublic{},
	}
}

func sshToQuickCommandPublic(row *sshQuickCommandRow) sshQuickCommandPublic {
	return sshQuickCommandPublic{
		ID:        row.ID,
		GroupID:   row.GroupID,
		Title:     row.Title,
		Command:   row.Command,
		Enter:     row.Enter == 1,
		SortOrder: row.SortOrder,
	}
}

func sshCleanQuickTitle(value string) (string, error) {
	title := truncateString(noteTrimSpace(value), 64)
	if title == "" {
		return "", apperr.BadRequest("标题不能为空")
	}
	return title, nil
}

func sshCleanQuickCommand(value string) (string, error) {
	command := truncateString(value, 10000)
	if noteTrimSpace(command) == "" {
		return "", apperr.BadRequest("命令不能为空")
	}
	return command, nil
}

func (s *serverState) sshQuickList(ctx context.Context, userID string) ([]sshQuickGroupPublic, error) {
	q := s.db.SQL
	groups, err := sshQuickGroupListByUser(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	commands, err := sshQuickCommandListByUser(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	out := make([]sshQuickGroupPublic, 0, len(groups))
	for _, group := range groups {
		public := sshToQuickGroupPublic(group)
		for _, cmd := range commands {
			if cmd.GroupID == group.ID {
				public.Commands = append(public.Commands, sshToQuickCommandPublic(cmd))
			}
		}
		out = append(out, public)
	}
	return out, nil
}

func (s *serverState) sshQuickCreateGroup(ctx context.Context, userID, titleRaw string) (*sshQuickGroupRow, error) {
	limit := s.sshLimits().QuickGroups
	q := s.db.SQL
	groups, err := sshQuickGroupListByUser(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	if len(groups) >= limit {
		return nil, apperr.BadRequest(fmt.Sprintf("快捷命令分组最多 %d 个", limit))
	}
	title, err := sshCleanQuickTitle(titleRaw)
	if err != nil {
		return nil, err
	}
	now := timeutil.NowMs()
	sortOrder, err := sshQuickGroupNextSortOrder(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	row, err := sshQuickGroupCreate(ctx, q, id.New(), userID, title, sortOrder, false, now)
	if err != nil {
		return nil, err
	}
	return row, nil
}

func (s *serverState) sshQuickUpdateGroup(ctx context.Context, userID, idValue, titleRaw string) (*sshQuickGroupRow, error) {
	q := s.db.SQL
	group, err := sshQuickGroupFindOwned(ctx, q, userID, idValue)
	if err != nil {
		return nil, err
	}
	if group == nil {
		return nil, apperr.NotFound("快捷命令分组不存在")
	}
	title, err := sshCleanQuickTitle(titleRaw)
	if err != nil {
		return nil, err
	}
	return sshQuickGroupUpdate(ctx, q, userID, idValue, &title, nil, timeutil.NowMs())
}

func (s *serverState) sshQuickRemoveGroup(ctx context.Context, userID, idValue string) error {
	q := s.db.SQL
	group, err := sshQuickGroupFindOwned(ctx, q, userID, idValue)
	if err != nil {
		return err
	}
	if group == nil {
		return apperr.NotFound("快捷命令分组不存在")
	}
	_, err = sshQuickGroupRemove(ctx, q, userID, idValue)
	return err
}

func (s *serverState) sshQuickReorderGroups(ctx context.Context, userID, fromID, toID string) error {
	q := s.db.SQL
	from, err := sshQuickGroupFindOwned(ctx, q, userID, fromID)
	if err != nil {
		return err
	}
	to, err := sshQuickGroupFindOwned(ctx, q, userID, toID)
	if err != nil {
		return err
	}
	if from == nil || to == nil {
		return apperr.NotFound("快捷命令分组不存在")
	}
	list, err := sshQuickGroupListByUser(ctx, q, userID)
	if err != nil {
		return err
	}
	fromIndex, toIndex := -1, -1
	for i, item := range list {
		if item.ID == fromID {
			fromIndex = i
		}
		if item.ID == toID {
			toIndex = i
		}
	}
	if fromIndex < 0 || toIndex < 0 || fromIndex == toIndex {
		return nil
	}
	moved := list[fromIndex]
	rest := make([]*sshQuickGroupRow, 0, len(list)-1)
	rest = append(rest, list[:fromIndex]...)
	rest = append(rest, list[fromIndex+1:]...)
	if toIndex > len(rest) {
		toIndex = len(rest)
	}
	if toIndex < 0 {
		toIndex = 0
	}
	ordered := make([]*sshQuickGroupRow, 0, len(list))
	ordered = append(ordered, rest[:toIndex]...)
	ordered = append(ordered, moved)
	ordered = append(ordered, rest[toIndex:]...)
	now := timeutil.NowMs()
	return s.db.WithTx(ctx, func(tx *sql.Tx) error {
		for index, item := range ordered {
			so := int64(index)
			if _, err := sshQuickGroupUpdate(ctx, tx, userID, item.ID, nil, &so, now); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *serverState) sshQuickRemoveGroups(ctx context.Context, userID string, ids []string) (int, error) {
	unique := sshUniqueStrings(ids)
	if err := s.sshBulkAssert(len(unique)); err != nil {
		return 0, err
	}
	removed := 0
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		for _, idValue := range unique {
			row, err := sshQuickGroupFindOwned(ctx, tx, userID, idValue)
			if err != nil {
				return err
			}
			if row == nil {
				return apperr.NotFound("快捷命令分组不存在")
			}
		}
		for _, idValue := range unique {
			if _, err := sshQuickGroupRemove(ctx, tx, userID, idValue); err != nil {
				return err
			}
		}
		removed = len(unique)
		return nil
	})
	return removed, err
}

func (s *serverState) sshQuickPositionGroups(ctx context.Context, userID string, ids []string, beforeID, afterID *string) error {
	unique := sshUniqueStrings(ids)
	if err := s.sshBulkAssert(len(unique)); err != nil {
		return err
	}
	q := s.db.SQL
	all, err := sshQuickGroupListByUser(ctx, q, userID)
	if err != nil {
		return err
	}
	selected := make(map[string]struct{}, len(unique))
	for _, idValue := range unique {
		selected[idValue] = struct{}{}
	}
	byID := make(map[string]*sshQuickGroupRow, len(all))
	for _, row := range all {
		byID[row.ID] = row
	}
	moving := make([]*sshQuickGroupRow, 0, len(unique))
	for _, idValue := range unique {
		row := byID[idValue]
		if row == nil {
			return apperr.NotFound("快捷命令分组不存在")
		}
		moving = append(moving, row)
	}
	anchorID := beforeID
	if anchorID == nil {
		anchorID = afterID
	}
	if anchorID != nil {
		if _, ok := selected[*anchorID]; ok {
			return nil
		}
	}
	rest := make([]*sshQuickGroupRow, 0, len(all))
	for _, row := range all {
		if _, skip := selected[row.ID]; skip {
			continue
		}
		rest = append(rest, row)
	}
	index := len(rest)
	if anchorID != nil {
		index = -1
		for i, row := range rest {
			if row.ID == *anchorID {
				index = i
				break
			}
		}
		if index < 0 {
			return apperr.BadRequest("目标分组不存在")
		}
		if afterID != nil {
			index++
		}
	}
	ordered := make([]*sshQuickGroupRow, 0, len(all))
	ordered = append(ordered, rest[:index]...)
	ordered = append(ordered, moving...)
	ordered = append(ordered, rest[index:]...)
	now := timeutil.NowMs()
	return s.db.WithTx(ctx, func(tx *sql.Tx) error {
		for sortOrder, item := range ordered {
			if item.SortOrder != int64(sortOrder) {
				so := int64(sortOrder)
				if _, err := sshQuickGroupUpdate(ctx, tx, userID, item.ID, nil, &so, now); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

/* --------------------------------- 快捷命令 -------------------------------- */

func (s *serverState) sshQuickAssertGroupCapacity(ctx context.Context, q sshSQL, userID, groupID, excludeID string, add int) error {
	if add <= 0 {
		return nil
	}
	all, err := sshQuickCommandListByUser(ctx, q, userID)
	if err != nil {
		return err
	}
	count := 0
	for _, item := range all {
		if item.GroupID == groupID && item.ID != excludeID {
			count++
		}
	}
	limit := s.sshLimits().QuickCommandsPerGroup
	if count+add > limit {
		return apperr.BadRequest(fmt.Sprintf("每个分组最多 %d 条快捷命令", limit))
	}
	return nil
}

func (s *serverState) sshQuickCreateCommand(ctx context.Context, userID, groupID, titleRaw, commandRaw string, enter bool) (*sshQuickCommandRow, error) {
	q := s.db.SQL
	group, err := sshQuickGroupFindOwned(ctx, q, userID, groupID)
	if err != nil {
		return nil, err
	}
	if group == nil {
		return nil, apperr.BadRequest("快捷命令分组不存在")
	}
	limits := s.sshLimits()
	all, err := sshQuickCommandListByUser(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	if len(all) >= limits.QuickCommandsTotal {
		return nil, apperr.BadRequest(fmt.Sprintf("快捷命令总数最多 %d 条", limits.QuickCommandsTotal))
	}
	perGroup := 0
	for _, item := range all {
		if item.GroupID == group.ID {
			perGroup++
		}
	}
	if perGroup >= limits.QuickCommandsPerGroup {
		return nil, apperr.BadRequest(fmt.Sprintf("每个分组最多 %d 条快捷命令", limits.QuickCommandsPerGroup))
	}
	title, err := sshCleanQuickTitle(titleRaw)
	if err != nil {
		return nil, err
	}
	command, err := sshCleanQuickCommand(commandRaw)
	if err != nil {
		return nil, err
	}
	sortOrder, err := sshQuickCommandNextSortOrder(ctx, q, group.ID)
	if err != nil {
		return nil, err
	}
	enterValue := 0
	if enter {
		enterValue = 1
	}
	now := timeutil.NowMs()
	return sshQuickCommandCreate(ctx, q, &sshQuickCommandRow{
		ID: id.New(), UserID: userID, GroupID: group.ID, Title: title, Command: command,
		Enter: enterValue, SortOrder: sortOrder, CreatedAt: now, UpdatedAt: now,
	})
}

func (s *serverState) sshQuickUpdateCommand(ctx context.Context, userID, idValue string, patch sshQuickCommandPatch) (*sshQuickCommandRow, error) {
	q := s.db.SQL
	existing, err := sshQuickCommandFindOwned(ctx, q, userID, idValue)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, apperr.NotFound("快捷命令不存在")
	}
	if patch.GroupID != nil {
		group, err := sshQuickGroupFindOwned(ctx, q, userID, *patch.GroupID)
		if err != nil {
			return nil, err
		}
		if group == nil {
			return nil, apperr.BadRequest("快捷命令分组不存在")
		}
		if group.ID != existing.GroupID {
			if err := s.sshQuickAssertGroupCapacity(ctx, q, userID, group.ID, idValue, 1); err != nil {
				return nil, err
			}
		}
	}
	if patch.Title != nil {
		title, err := sshCleanQuickTitle(*patch.Title)
		if err != nil {
			return nil, err
		}
		patch.Title = &title
	}
	if patch.Command != nil {
		command, err := sshCleanQuickCommand(*patch.Command)
		if err != nil {
			return nil, err
		}
		patch.Command = &command
	}
	return sshQuickCommandUpdate(ctx, q, userID, idValue, patch, timeutil.NowMs())
}

func (s *serverState) sshQuickRemoveCommand(ctx context.Context, userID, idValue string) error {
	q := s.db.SQL
	existing, err := sshQuickCommandFindOwned(ctx, q, userID, idValue)
	if err != nil {
		return err
	}
	if existing == nil {
		return apperr.NotFound("快捷命令不存在")
	}
	_, err = sshQuickCommandRemove(ctx, q, userID, idValue)
	return err
}

func (s *serverState) sshQuickReorderCommands(ctx context.Context, userID, groupID, fromID, toID string) error {
	q := s.db.SQL
	group, err := sshQuickGroupFindOwned(ctx, q, userID, groupID)
	if err != nil {
		return err
	}
	if group == nil {
		return apperr.NotFound("快捷命令分组不存在")
	}
	from, err := sshQuickCommandFindOwned(ctx, q, userID, fromID)
	if err != nil {
		return err
	}
	to, err := sshQuickCommandFindOwned(ctx, q, userID, toID)
	if err != nil {
		return err
	}
	if from == nil || to == nil || from.GroupID != groupID || to.GroupID != groupID {
		return apperr.BadRequest("快捷命令不在同一分组")
	}
	all, err := sshQuickCommandListByUser(ctx, q, userID)
	if err != nil {
		return err
	}
	list := make([]*sshQuickCommandRow, 0)
	for _, item := range all {
		if item.GroupID == groupID {
			list = append(list, item)
		}
	}
	fromIndex, toIndex := -1, -1
	for i, item := range list {
		if item.ID == fromID {
			fromIndex = i
		}
		if item.ID == toID {
			toIndex = i
		}
	}
	if fromIndex < 0 || toIndex < 0 || fromIndex == toIndex {
		return nil
	}
	moved := list[fromIndex]
	rest := make([]*sshQuickCommandRow, 0, len(list)-1)
	rest = append(rest, list[:fromIndex]...)
	rest = append(rest, list[fromIndex+1:]...)
	if toIndex > len(rest) {
		toIndex = len(rest)
	}
	if toIndex < 0 {
		toIndex = 0
	}
	ordered := make([]*sshQuickCommandRow, 0, len(list))
	ordered = append(ordered, rest[:toIndex]...)
	ordered = append(ordered, moved)
	ordered = append(ordered, rest[toIndex:]...)
	now := timeutil.NowMs()
	return s.db.WithTx(ctx, func(tx *sql.Tx) error {
		for index, item := range ordered {
			so := int64(index)
			if _, err := sshQuickCommandUpdate(ctx, tx, userID, item.ID, sshQuickCommandPatch{SortOrder: &so}, now); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *serverState) sshQuickMoveCommand(ctx context.Context, userID, idValue, toGroupID string) (*sshQuickCommandRow, error) {
	q := s.db.SQL
	command, err := sshQuickCommandFindOwned(ctx, q, userID, idValue)
	if err != nil {
		return nil, err
	}
	if command == nil {
		return nil, apperr.NotFound("快捷命令不存在")
	}
	group, err := sshQuickGroupFindOwned(ctx, q, userID, toGroupID)
	if err != nil {
		return nil, err
	}
	if group == nil {
		return nil, apperr.BadRequest("快捷命令分组不存在")
	}
	if command.GroupID == group.ID {
		return command, nil
	}
	if err := s.sshQuickAssertGroupCapacity(ctx, q, userID, group.ID, idValue, 1); err != nil {
		return nil, err
	}
	sortOrder, err := sshQuickCommandNextSortOrder(ctx, q, group.ID)
	if err != nil {
		return nil, err
	}
	return sshQuickCommandUpdate(ctx, q, userID, idValue, sshQuickCommandPatch{GroupID: &group.ID, SortOrder: &sortOrder}, timeutil.NowMs())
}

func (s *serverState) sshQuickRemoveCommands(ctx context.Context, userID string, ids []string) (int, error) {
	unique := sshUniqueStrings(ids)
	if err := s.sshBulkAssert(len(unique)); err != nil {
		return 0, err
	}
	removed := 0
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		for _, idValue := range unique {
			row, err := sshQuickCommandFindOwned(ctx, tx, userID, idValue)
			if err != nil {
				return err
			}
			if row == nil {
				return apperr.NotFound("快捷命令不存在")
			}
		}
		for _, idValue := range unique {
			if _, err := sshQuickCommandRemove(ctx, tx, userID, idValue); err != nil {
				return err
			}
		}
		removed = len(unique)
		return nil
	})
	return removed, err
}

func (s *serverState) sshQuickMoveCommands(ctx context.Context, userID string, ids []string, toGroupID string) (int, string, error) {
	unique := sshUniqueStrings(ids)
	if err := s.sshBulkAssert(len(unique)); err != nil {
		return 0, "", err
	}
	moved := 0
	now := timeutil.NowMs()
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		group, err := sshQuickGroupFindOwned(ctx, tx, userID, toGroupID)
		if err != nil {
			return err
		}
		if group == nil {
			return apperr.BadRequest("快捷命令分组不存在")
		}
		moving := make([]string, 0, len(unique))
		for _, idValue := range unique {
			row, err := sshQuickCommandFindOwned(ctx, tx, userID, idValue)
			if err != nil {
				return err
			}
			if row == nil {
				return apperr.NotFound("快捷命令不存在")
			}
			if row.GroupID != group.ID {
				moving = append(moving, idValue)
			}
		}
		if err := s.sshQuickAssertGroupCapacity(ctx, tx, userID, group.ID, "", len(moving)); err != nil {
			return err
		}
		for _, idValue := range moving {
			sortOrder, err := sshQuickCommandNextSortOrder(ctx, tx, group.ID)
			if err != nil {
				return err
			}
			if _, err := sshQuickCommandUpdate(ctx, tx, userID, idValue, sshQuickCommandPatch{GroupID: &group.ID, SortOrder: &sortOrder}, now); err != nil {
				return err
			}
		}
		moved = len(moving)
		return nil
	})
	return moved, toGroupID, err
}

func (s *serverState) sshQuickPositionCommands(ctx context.Context, userID, groupID string, ids []string, beforeID, afterID *string) error {
	unique := sshUniqueStrings(ids)
	if err := s.sshBulkAssert(len(unique)); err != nil {
		return err
	}
	q := s.db.SQL
	group, err := sshQuickGroupFindOwned(ctx, q, userID, groupID)
	if err != nil {
		return err
	}
	if group == nil {
		return apperr.NotFound("快捷命令分组不存在")
	}
	all, err := sshQuickCommandListByUser(ctx, q, userID)
	if err != nil {
		return err
	}
	list := make([]*sshQuickCommandRow, 0)
	for _, item := range all {
		if item.GroupID == groupID {
			list = append(list, item)
		}
	}
	selected := make(map[string]struct{}, len(unique))
	for _, idValue := range unique {
		selected[idValue] = struct{}{}
	}
	byID := make(map[string]*sshQuickCommandRow, len(list))
	for _, item := range list {
		byID[item.ID] = item
	}
	moving := make([]*sshQuickCommandRow, 0, len(unique))
	for _, idValue := range unique {
		item := byID[idValue]
		if item == nil {
			return apperr.NotFound("快捷命令不存在")
		}
		moving = append(moving, item)
	}
	anchorID := beforeID
	if anchorID == nil {
		anchorID = afterID
	}
	if anchorID != nil {
		if _, ok := selected[*anchorID]; ok {
			return nil
		}
	}
	rest := make([]*sshQuickCommandRow, 0, len(list))
	for _, item := range list {
		if _, skip := selected[item.ID]; skip {
			continue
		}
		rest = append(rest, item)
	}
	index := len(rest)
	if anchorID != nil {
		index = -1
		for i, item := range rest {
			if item.ID == *anchorID {
				index = i
				break
			}
		}
		if index < 0 {
			return apperr.BadRequest("目标快捷命令不存在")
		}
		if afterID != nil {
			index++
		}
	}
	ordered := make([]*sshQuickCommandRow, 0, len(list))
	ordered = append(ordered, rest[:index]...)
	ordered = append(ordered, moving...)
	ordered = append(ordered, rest[index:]...)
	now := timeutil.NowMs()
	return s.db.WithTx(ctx, func(tx *sql.Tx) error {
		for sortOrder, item := range ordered {
			if item.SortOrder != int64(sortOrder) {
				so := int64(sortOrder)
				if _, err := sshQuickCommandUpdate(ctx, tx, userID, item.ID, sshQuickCommandPatch{SortOrder: &so}, now); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

/* --------------------------------- 历史 ----------------------------------- */

func (s *serverState) sshHistory(ctx context.Context, userID string) ([]string, error) {
	rows, err := sshHistoryListByUser(ctx, s.db.SQL, userID, sshMaxHistory)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Command)
	}
	return out, nil
}

func (s *serverState) sshAddHistory(ctx context.Context, userID, command string) ([]string, error) {
	value := truncateString(noteTrimSpace(command), 2000)
	if value == "" {
		return s.sshHistory(ctx, userID)
	}
	now := timeutil.NowMs()
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if err := sshHistoryAdd(ctx, tx, id.New(), userID, value, now); err != nil {
			return err
		}
		return sshHistoryPrune(ctx, tx, userID, sshMaxHistory)
	})
	if err != nil {
		return nil, err
	}
	return s.sshHistory(ctx, userID)
}
