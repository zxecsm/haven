package httpapi

import (
	"context"
	"fmt"

	"github.com/zxecsm/haven/backend/internal/apperr"
)

func (s *serverState) noteLimits() (notes, folders, depth, direct int) {
	cfg := s.config.Get().Limits.Notes
	return cfg.Count, cfg.Folders, cfg.Depth, cfg.Direct
}

func (s *serverState) noteFolderDepth(ctx context.Context, q noteQuerier, userID, folderID string) (int, error) {
	return notebookDepth(ctx, q, userID, folderID)
}

// noteNoteDepth 笔记在混合树中的层级：分类层级 + 父笔记链长度。
func (s *serverState) noteNoteDepth(ctx context.Context, q noteQuerier, userID, noteID string) (int, error) {
	current, err := noteFindByID(ctx, q, userID, noteID)
	if err != nil {
		return 0, err
	}
	count := 0
	var top *noteRow
	seen := make(map[string]bool)
	for current != nil && !seen[current.ID] {
		seen[current.ID] = true
		count++
		top = current
		if current.ParentNoteID == nil {
			current = nil
			break
		}
		next, err := noteFindByID(ctx, q, userID, *current.ParentNoteID)
		if err != nil {
			return 0, err
		}
		current = next
	}
	if top == nil {
		return 0, nil
	}
	if top.NotebookID != nil {
		depth, err := s.noteFolderDepth(ctx, q, userID, *top.NotebookID)
		if err != nil {
			return 0, err
		}
		return count + depth, nil
	}
	return count, nil
}

func (s *serverState) noteTargetDepth(ctx context.Context, q noteQuerier, userID string, notebookID, parentNoteID *string) (int, error) {
	if parentNoteID != nil {
		depth, err := s.noteNoteDepth(ctx, q, userID, *parentNoteID)
		if err != nil {
			return 0, err
		}
		return depth + 1, nil
	}
	if notebookID != nil {
		depth, err := s.noteFolderDepth(ctx, q, userID, *notebookID)
		if err != nil {
			return 0, err
		}
		return depth + 1, nil
	}
	return 1, nil
}

func (s *serverState) noteAssertDepth(depth int) error {
	_, _, maxDepth, _ := s.noteLimits()
	if depth > maxDepth {
		return apperr.BadRequest(fmt.Sprintf("笔记层级最多 %d 层", maxDepth))
	}
	return nil
}

func (s *serverState) assertCanCreateNote(ctx context.Context, q noteQuerier, userID string, notebookID, parentNoteID *string) error {
	limitNotes, _, _, directLimit := s.noteLimits()
	count, err := noteCountAll(ctx, q, userID)
	if err != nil {
		return err
	}
	if count >= int64(limitNotes) {
		return apperr.BadRequest(fmt.Sprintf("笔记数量已达上限（%d 篇），请先清理回收站或删除旧笔记", limitNotes))
	}
	depth, err := s.noteTargetDepth(ctx, q, userID, notebookID, parentNoteID)
	if err != nil {
		return err
	}
	if err := s.noteAssertDepth(depth); err != nil {
		return err
	}
	direct, err := noteCountDirectActive(ctx, q, userID, notebookID, parentNoteID)
	if err != nil {
		return err
	}
	if direct >= int64(directLimit) {
		return apperr.BadRequest(fmt.Sprintf("该位置下笔记数量已达上限（%d 篇）", directLimit))
	}
	return nil
}

func (s *serverState) assertCanMoveNote(ctx context.Context, q noteQuerier, userID, noteID string, notebookID, parentNoteID *string) error {
	existing, err := noteFindByID(ctx, q, userID, noteID)
	if err != nil {
		return err
	}
	if existing == nil {
		return nil
	}
	depth, err := s.noteTargetDepth(ctx, q, userID, notebookID, parentNoteID)
	if err != nil {
		return err
	}
	height, err := noteSubtreeHeight(ctx, q, userID, noteID)
	if err != nil {
		return err
	}
	if err := s.noteAssertDepth(depth + height); err != nil {
		return err
	}
	if notePtrStringEqual(existing.NotebookID, notebookID) && notePtrStringEqual(existing.ParentNoteID, parentNoteID) {
		return nil
	}
	_, _, _, directLimit := s.noteLimits()
	direct, err := noteCountDirectActive(ctx, q, userID, notebookID, parentNoteID)
	if err != nil {
		return err
	}
	if direct >= int64(directLimit) {
		return apperr.BadRequest(fmt.Sprintf("目标位置下笔记数量已达上限（%d 篇）", directLimit))
	}
	return nil
}

func (s *serverState) assertCanMoveNotes(ctx context.Context, q noteQuerier, userID string, noteIDs []string, notebookID *string) error {
	_, _, _, directLimit := s.noteLimits()
	depth, err := s.noteTargetDepth(ctx, q, userID, notebookID, nil)
	if err != nil {
		return err
	}
	ids := noteUniqueStrings(noteIDs)
	direct, err := noteCountDirectActive(ctx, q, userID, notebookID, nil)
	if err != nil {
		return err
	}
	rows, err := noteFindActiveByIDs(ctx, q, userID, ids)
	if err != nil {
		return err
	}
	active := make(map[string]*noteRow, len(rows))
	for i := range rows {
		active[rows[i].ID] = &rows[i]
	}
	movingIDs := make([]string, 0, len(ids))
	for _, noteID := range ids {
		if _, ok := active[noteID]; ok {
			movingIDs = append(movingIDs, noteID)
		}
	}
	heights, err := noteSubtreeHeights(ctx, q, userID, movingIDs)
	if err != nil {
		return err
	}
	additions := int64(0)
	for _, noteID := range movingIDs {
		if err := s.noteAssertDepth(depth + heights[noteID]); err != nil {
			return err
		}
		existing := active[noteID]
		if notePtrStringEqual(existing.NotebookID, notebookID) && existing.ParentNoteID == nil {
			continue
		}
		additions++
	}
	if direct+additions > int64(directLimit) {
		return apperr.BadRequest(fmt.Sprintf("目标位置下笔记数量已达上限（%d 篇）", directLimit))
	}
	return nil
}

func (s *serverState) assertCanRestoreNote(ctx context.Context, q noteQuerier, userID, noteID string, preloaded *noteRow) (*string, *string, error) {
	row := preloaded
	if row == nil {
		found, err := noteFindAnyByID(ctx, q, userID, noteID)
		if err != nil {
			return nil, nil, err
		}
		row = found
	}
	if row == nil || row.Status != "trashed" {
		return nil, nil, nil
	}
	var targetNotebookID, targetParentNoteID *string
	if row.ParentNoteID != nil {
		parentAny, err := noteFindAnyByID(ctx, q, userID, *row.ParentNoteID)
		if err != nil {
			return nil, nil, err
		}
		if parentAny != nil && parentAny.Status == "trashed" {
			return nil, nil, apperr.BadRequest("父笔记仍在回收站，请先恢复父笔记")
		}
		parent, err := noteFindByID(ctx, q, userID, *row.ParentNoteID)
		if err != nil {
			return nil, nil, err
		}
		if parent != nil {
			targetNotebookID = parent.NotebookID
			targetParentNoteID = noteStrPtr(parent.ID)
		}
	}
	if targetParentNoteID == nil && targetNotebookID == nil && row.NotebookID != nil {
		owner, err := notebookFindOwned(ctx, q, userID, *row.NotebookID)
		if err != nil {
			return nil, nil, err
		}
		if owner != nil {
			targetNotebookID = row.NotebookID
		}
	}
	depth, err := s.noteTargetDepth(ctx, q, userID, targetNotebookID, targetParentNoteID)
	if err != nil {
		return nil, nil, err
	}
	height, err := noteSubtreeHeight(ctx, q, userID, noteID)
	if err != nil {
		return nil, nil, err
	}
	if err := s.noteAssertDepth(depth + height); err != nil {
		return nil, nil, err
	}
	_, _, _, directLimit := s.noteLimits()
	direct, err := noteCountDirectActive(ctx, q, userID, targetNotebookID, targetParentNoteID)
	if err != nil {
		return nil, nil, err
	}
	if direct+1 > int64(directLimit) {
		return nil, nil, apperr.BadRequest(fmt.Sprintf("目标位置下笔记数量已达上限（%d 篇）", directLimit))
	}
	return targetNotebookID, targetParentNoteID, nil
}

func (s *serverState) assertCanRestoreFolder(ctx context.Context, q noteQuerier, userID, folderID string, preloaded *notebookRow) error {
	row := preloaded
	if row == nil {
		found, err := notebookFindAnyOwned(ctx, q, userID, folderID)
		if err != nil {
			return err
		}
		row = found
	}
	if row == nil || row.DeletedAt == nil {
		return nil
	}
	depth := 1
	if row.ParentID != nil {
		parentAny, err := notebookFindAnyOwned(ctx, q, userID, *row.ParentID)
		if err != nil {
			return err
		}
		if parentAny != nil && parentAny.DeletedAt != nil {
			return apperr.BadRequest("父分类仍在回收站，请先恢复父分类")
		}
		parent, err := notebookFindOwned(ctx, q, userID, *row.ParentID)
		if err != nil {
			return err
		}
		if parent != nil {
			parentDepth, err := s.noteFolderDepth(ctx, q, userID, parent.ID)
			if err != nil {
				return err
			}
			depth = parentDepth + 1
		}
	}
	height, err := notebookSubtreeHeightAny(ctx, q, userID, folderID)
	if err != nil {
		return err
	}
	return s.noteAssertDepth(depth + height)
}

func (s *serverState) assertCanImportNotes(ctx context.Context, q noteQuerier, userID string, notebookID *string, count int) error {
	if count <= 0 {
		return nil
	}
	limitNotes, _, _, directLimit := s.noteLimits()
	total, err := noteCountAll(ctx, q, userID)
	if err != nil {
		return err
	}
	if total+int64(count) > int64(limitNotes) {
		return apperr.BadRequest(fmt.Sprintf("导入后会超过笔记数量上限（%d 篇），请先清理回收站或减少文件", limitNotes))
	}
	depth, err := s.noteTargetDepth(ctx, q, userID, notebookID, nil)
	if err != nil {
		return err
	}
	if err := s.noteAssertDepth(depth); err != nil {
		return err
	}
	direct, err := noteCountDirectActive(ctx, q, userID, notebookID, nil)
	if err != nil {
		return err
	}
	if direct+int64(count) > int64(directLimit) {
		return apperr.BadRequest(fmt.Sprintf("导入后会超过该位置下的笔记上限（%d 篇）", directLimit))
	}
	return nil
}

func (s *serverState) assertCanCreateFolder(ctx context.Context, q noteQuerier, userID string, parentID *string) error {
	_, folderLimit, _, _ := s.noteLimits()
	total, err := notebookCountAll(ctx, q, userID)
	if err != nil {
		return err
	}
	if total >= int64(folderLimit) {
		return apperr.BadRequest(fmt.Sprintf("分类数量已达上限（%d 个），请先清理回收站或删除旧分类", folderLimit))
	}
	depth := 1
	if parentID != nil {
		parentDepth, err := s.noteFolderDepth(ctx, q, userID, *parentID)
		if err != nil {
			return err
		}
		depth = parentDepth + 1
	}
	return s.noteAssertDepth(depth)
}

func (s *serverState) assertCanMoveFolder(ctx context.Context, q noteQuerier, userID, folderID string, parentID *string) error {
	depth := 1
	if parentID != nil {
		parentDepth, err := s.noteFolderDepth(ctx, q, userID, *parentID)
		if err != nil {
			return err
		}
		depth = parentDepth + 1
	}
	height, err := notebookSubtreeHeight(ctx, q, userID, folderID)
	if err != nil {
		return err
	}
	return s.noteAssertDepth(depth + height)
}

// assertNoteParent 校验父笔记并防止成环。
func (s *serverState) assertNoteParent(ctx context.Context, q noteQuerier, userID string, noteID *string, parentID string) (*noteRow, error) {
	parent, err := noteFindByID(ctx, q, userID, parentID)
	if err != nil {
		return nil, err
	}
	if parent == nil {
		return nil, apperr.BadRequest("父笔记不存在")
	}
	seen := make(map[string]bool)
	if noteID != nil {
		seen[*noteID] = true
	}
	cursor := parentID
	for cursor != "" {
		if seen[cursor] {
			return nil, apperr.BadRequest("不能把笔记移动到自己的子笔记下")
		}
		seen[cursor] = true
		row, err := noteFindByID(ctx, q, userID, cursor)
		if err != nil {
			return nil, err
		}
		if row == nil {
			return nil, apperr.BadRequest("父笔记不存在")
		}
		if row.ParentNoteID == nil {
			cursor = ""
		} else {
			cursor = *row.ParentNoteID
		}
	}
	return parent, nil
}

func (s *serverState) assertNoteNotebook(ctx context.Context, q noteQuerier, userID string, notebookID *string) error {
	if notebookID == nil {
		return nil
	}
	row, err := notebookFindOwned(ctx, q, userID, *notebookID)
	if err != nil {
		return err
	}
	if row == nil {
		return apperr.BadRequest("笔记本不存在")
	}
	return nil
}
