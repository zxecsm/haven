package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

// ---------------------------------------------------------------------------
// Realtime event payloads (same shape as old Node publishToUser calls)
// ---------------------------------------------------------------------------

type notesCreatedEvent struct {
	Kind string      `json:"kind"`
	Note noteSummary `json:"note"`
}

type notesUpdatedEvent struct {
	Kind    string      `json:"kind"`
	Note    noteSummary `json:"note"`
	Changed []string    `json:"changed"`
}

type notesReorderedEvent struct {
	Kind         string   `json:"kind"`
	IDs          []string `json:"ids"`
	NotebookID   *string  `json:"notebookId"`
	ParentNoteID *string  `json:"parentNoteId"`
	SortOrder    int64    `json:"sortOrder"`
}

type notesIDsEvent struct {
	Kind string   `json:"kind"`
	IDs  []string `json:"ids"`
}

type notesMovedEvent struct {
	Kind       string        `json:"kind"`
	IDs        []string      `json:"ids"`
	NotebookID *string       `json:"notebookId"`
	Notes      []noteSummary `json:"notes"`
}

type notesTrashEmptiedEvent struct {
	Kind string `json:"kind"`
}

type notesImportedEvent struct {
	Kind       string  `json:"kind"`
	NotebookID *string `json:"notebookId"`
	Count      int     `json:"count"`
}

type notebookCreatedEvent struct {
	Kind   string         `json:"kind"`
	Folder notebookPublic `json:"folder"`
}

type notebookUpdatedEvent struct {
	Kind             string          `json:"kind"`
	Folder           notebookPublic  `json:"folder"`
	PreviousParentID *string         `json:"previousParentId"`
	Siblings         []notebookOrder `json:"siblings,omitempty"`
}

type notebookDeletedEvent struct {
	Kind   string   `json:"kind"`
	IDs    []string `json:"ids"`
	RootID string   `json:"rootId"`
}

type sharesChangedEvent struct {
	Type string `json:"type"`
}

func notesTagsOrEmpty(tagMap map[string][]string, noteID string) []string {
	tags := tagMap[noteID]
	if tags == nil {
		return []string{}
	}
	return tags
}

func notesToSummary(row *noteRow, tags []string, snippet *string, rank *float64) noteSummary {
	if tags == nil {
		tags = []string{}
	}
	return noteSummary{
		ID:           row.ID,
		Title:        row.Title,
		Excerpt:      row.Excerpt,
		Snippet:      snippet,
		SortOrder:    row.SortOrder,
		NotebookID:   row.NotebookID,
		ParentNoteID: row.ParentNoteID,
		Tags:         tags,
		Status:       row.Status,
		CreatedAt:    row.CreatedAt,
		UpdatedAt:    row.UpdatedAt,
		Rank:         rank,
	}
}

func notesToDetail(row *noteRow, tags []string) noteDetail {
	return noteDetail{
		noteSummary: notesToSummary(row, tags, nil, nil),
		Content:     row.Content,
	}
}

// ---------------------------------------------------------------------------
// List / search / tree
// ---------------------------------------------------------------------------

func (s *serverState) noteList(ctx context.Context, userID string, query *noteListQuery) (*noteListResponse, error) {
	if query.Q == "" {
		cursor, err := noteDecodeCursor(query.Cursor)
		if err != nil {
			return nil, err
		}
		rows, err := noteList(ctx, s.db.SQL, noteFilter{
			UserID:     userID,
			NotebookID: query.NotebookID,
			Tag:        query.Tag,
		}, cursor, query.Limit+1)
		if err != nil {
			return nil, err
		}
		hasMore := int64(len(rows)) > query.Limit
		page := rows
		if hasMore {
			page = rows[:query.Limit]
		}
		noteIDs := make([]string, 0, len(page))
		for i := range page {
			noteIDs = append(noteIDs, page[i].ID)
		}
		tagMap, err := noteTagsByNoteIDs(ctx, s.db.SQL, noteIDs)
		if err != nil {
			return nil, err
		}
		items := make([]noteSummary, 0, len(page))
		for i := range page {
			items = append(items, notesToSummary(&page[i], notesTagsOrEmpty(tagMap, page[i].ID), nil, nil))
		}
		var nextCursor *string
		if hasMore && len(page) > 0 {
			last := page[len(page)-1]
			value := noteEncodeCursor(last.SortOrder, last.UpdatedAt, last.ID)
			nextCursor = &value
		}
		return &noteListResponse{Items: items, NextCursor: nextCursor}, nil
	}
	return s.noteSearch(ctx, userID, query)
}

func (s *serverState) noteSearch(ctx context.Context, userID string, query *noteListQuery) (*noteListResponse, error) {
	tokens := noteTokenizeQuery(query.Q)
	if len(tokens) == 0 {
		return &noteListResponse{Items: []noteSummary{}, NextCursor: nil}, nil
	}
	offset, err := noteDecodeSearchCursor(query.Cursor)
	if err != nil {
		return nil, err
	}
	limit := query.Limit
	useFts := true
	for _, token := range tokens {
		if jsLength(token) < 3 {
			useFts = false
			break
		}
	}
	filter := noteFilter{UserID: userID, NotebookID: query.NotebookID, Tag: query.Tag}

	if useFts {
		quoted := make([]string, 0, len(tokens))
		for _, token := range tokens {
			quoted = append(quoted, `"`+strings.ReplaceAll(token, `"`, `""`)+`"`)
		}
		match := strings.Join(quoted, " AND ")
		rows, err := noteSearchFts(ctx, s.db.SQL, filter, match, limit+1, offset)
		if err != nil {
			return nil, err
		}
		hasMore := int64(len(rows)) > limit
		page := rows
		if hasMore {
			page = rows[:limit]
		}
		noteIDs := make([]string, 0, len(page))
		for i := range page {
			noteIDs = append(noteIDs, page[i].ID)
		}
		tagMap, err := noteTagsByNoteIDs(ctx, s.db.SQL, noteIDs)
		if err != nil {
			return nil, err
		}
		items := make([]noteSummary, 0, len(page))
		for i := range page {
			row := &page[i]
			var snippet *string
			if row.ContentSnippet != nil && strings.Contains(*row.ContentSnippet, "<mark>") {
				snippet = row.ContentSnippet
			} else if row.TitleSnippet != nil && strings.Contains(*row.TitleSnippet, "<mark>") {
				snippet = row.TitleSnippet
			} else {
				value := row.Excerpt
				snippet = &value
			}
			rank := row.Rank
			items = append(items, notesToSummary(&row.noteRow, notesTagsOrEmpty(tagMap, row.ID), snippet, &rank))
		}
		var nextCursor *string
		if hasMore {
			value := noteEncodeSearchCursor(offset + limit)
			nextCursor = &value
		}
		return &noteListResponse{Items: items, NextCursor: nextCursor}, nil
	}

	likes := make([]string, 0, len(tokens))
	for _, token := range tokens {
		likes = append(likes, "%"+noteEscapeLike(token)+"%")
	}
	rows, err := noteSearchLike(ctx, s.db.SQL, filter, likes, limit+1, offset)
	if err != nil {
		return nil, err
	}
	hasMore := int64(len(rows)) > limit
	page := rows
	if hasMore {
		page = rows[:limit]
	}
	noteIDs := make([]string, 0, len(page))
	for i := range page {
		noteIDs = append(noteIDs, page[i].ID)
	}
	tagMap, err := noteTagsByNoteIDs(ctx, s.db.SQL, noteIDs)
	if err != nil {
		return nil, err
	}
	items := make([]noteSummary, 0, len(page))
	for i := range page {
		items = append(items, notesToSummary(&page[i], notesTagsOrEmpty(tagMap, page[i].ID), nil, nil))
	}
	var nextCursor *string
	if hasMore {
		value := noteEncodeSearchCursor(offset + limit)
		nextCursor = &value
	}
	return &noteListResponse{Items: items, NextCursor: nextCursor}, nil
}

func (s *serverState) noteGet(ctx context.Context, userID, noteID string) (*noteDetail, error) {
	row, err := noteFindByID(ctx, s.db.SQL, userID, noteID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("笔记不存在")
	}
	tagMap, err := noteTagsByNoteIDs(ctx, s.db.SQL, []string{row.ID})
	if err != nil {
		return nil, err
	}
	detail := notesToDetail(row, notesTagsOrEmpty(tagMap, row.ID))
	return &detail, nil
}

func (s *serverState) noteTree(ctx context.Context, userID string) (*noteTreeResponse, error) {
	folders, err := notebookListByUser(ctx, s.db.SQL, userID)
	if err != nil {
		return nil, err
	}
	notes, err := noteListTree(ctx, s.db.SQL, userID)
	if err != nil {
		return nil, err
	}
	resp := &noteTreeResponse{
		Folders: make([]noteTreeFolder, 0, len(folders)),
		Notes:   make([]noteTreeNote, 0, len(notes)),
	}
	for _, folder := range folders {
		resp.Folders = append(resp.Folders, noteTreeFolder{
			ID: folder.ID, Name: folder.Name, ParentID: folder.ParentID, SortOrder: folder.SortOrder,
		})
	}
	for _, note := range notes {
		resp.Notes = append(resp.Notes, noteTreeNote{
			ID: note.ID, Title: note.Title, ParentNoteID: note.ParentNoteID, NotebookID: note.NotebookID,
			SortOrder: note.SortOrder, UpdatedAt: note.UpdatedAt, Excerpt: note.Excerpt,
		})
	}
	return resp, nil
}

func (s *serverState) noteStats(ctx context.Context, userID string) (*noteStatsResponse, error) {
	notesCount, err := noteCountActive(ctx, s.db.SQL, userID)
	if err != nil {
		return nil, err
	}
	foldersCount, err := notebookCountActive(ctx, s.db.SQL, userID)
	if err != nil {
		return nil, err
	}
	trashedNotes, err := noteCountTrashedRoots(ctx, s.db.SQL, userID)
	if err != nil {
		return nil, err
	}
	trashedFolders, err := notebookCountDeletedRoots(ctx, s.db.SQL, userID)
	if err != nil {
		return nil, err
	}
	return &noteStatsResponse{
		Notes: notesCount, Folders: foldersCount, Trashed: trashedNotes + trashedFolders,
	}, nil
}

func (s *serverState) noteTreeChildren(ctx context.Context, userID string, input *treeChildrenQuery) (*noteTreeChildrenResponse, error) {
	var notebookID, parentNoteID *string
	folders := make([]noteTreeChildFolder, 0)

	if input.ParentType == "folder" {
		if input.ParentID == nil {
			return nil, apperr.BadRequest("缺少分类 ID")
		}
		owner, err := notebookFindOwned(ctx, s.db.SQL, userID, *input.ParentID)
		if err != nil {
			return nil, err
		}
		if owner == nil {
			return nil, apperr.NotFound("分类不存在")
		}
		notebookID = input.ParentID
		children, err := notebookListChildren(ctx, s.db.SQL, userID, input.ParentID)
		if err != nil {
			return nil, err
		}
		for _, child := range children {
			folders = append(folders, noteTreeChildFolder{
				ID: child.ID, Name: child.Name, ParentID: child.ParentID,
				SortOrder: child.SortOrder, HasChildren: child.HasChildren,
			})
		}
	} else if input.ParentType == "note" {
		if input.ParentID == nil {
			return nil, apperr.BadRequest("缺少笔记 ID")
		}
		owner, err := noteFindByID(ctx, s.db.SQL, userID, *input.ParentID)
		if err != nil {
			return nil, err
		}
		if owner == nil {
			return nil, apperr.NotFound("笔记不存在")
		}
		parentNoteID = input.ParentID
	} else {
		children, err := notebookListChildren(ctx, s.db.SQL, userID, nil)
		if err != nil {
			return nil, err
		}
		for _, child := range children {
			folders = append(folders, noteTreeChildFolder{
				ID: child.ID, Name: child.Name, ParentID: child.ParentID,
				SortOrder: child.SortOrder, HasChildren: child.HasChildren,
			})
		}
	}

	cursor, err := noteDecodeCursor(input.Cursor)
	if err != nil {
		return nil, err
	}
	rows, err := noteListTreeChildren(ctx, s.db.SQL, userID, notebookID, parentNoteID, input.ParentType == "root", cursor, input.Limit+1)
	if err != nil {
		return nil, err
	}
	hasMore := int64(len(rows)) > input.Limit
	page := rows
	if hasMore {
		page = rows[:input.Limit]
	}
	var nextCursor *string
	if hasMore && len(page) > 0 {
		last := page[len(page)-1]
		value := noteEncodeCursor(last.SortOrder, last.UpdatedAt, last.ID)
		nextCursor = &value
	}
	notes := make([]noteTreeChildNote, 0, len(page))
	for _, note := range page {
		notes = append(notes, noteTreeChildNote{
			ID: note.ID, Title: note.Title, ParentNoteID: note.ParentNoteID, NotebookID: note.NotebookID,
			SortOrder: note.SortOrder, UpdatedAt: note.UpdatedAt, Excerpt: note.Excerpt, HasChildren: note.HasChildren,
		})
	}
	return &noteTreeChildrenResponse{Folders: folders, Notes: notes, NextCursor: nextCursor}, nil
}

func (s *serverState) noteTreePath(ctx context.Context, userID, noteID string) (*noteTreePathResponse, error) {
	note, err := noteFindByID(ctx, s.db.SQL, userID, noteID)
	if err != nil {
		return nil, err
	}
	if note == nil {
		return nil, apperr.NotFound("笔记不存在")
	}
	folders := make([]noteTreeFolder, 0)
	seenFolders := make(map[string]bool)
	var folderID *string
	if note.NotebookID != nil {
		folderID = note.NotebookID
	}
	for folderID != nil && !seenFolders[*folderID] {
		seenFolders[*folderID] = true
		folder, err := notebookFindOwned(ctx, s.db.SQL, userID, *folderID)
		if err != nil {
			return nil, err
		}
		if folder == nil {
			break
		}
		folders = append([]noteTreeFolder{{
			ID: folder.ID, Name: folder.Name, ParentID: folder.ParentID, SortOrder: folder.SortOrder,
		}}, folders...)
		folderID = folder.ParentID
	}

	notes := make([]noteTreePathNote, 0)
	seenNotes := make(map[string]bool)
	var parentNoteID *string
	if note.ParentNoteID != nil {
		parentNoteID = note.ParentNoteID
	}
	for parentNoteID != nil && !seenNotes[*parentNoteID] {
		seenNotes[*parentNoteID] = true
		parent, err := noteFindByID(ctx, s.db.SQL, userID, *parentNoteID)
		if err != nil {
			return nil, err
		}
		if parent == nil {
			break
		}
		notes = append([]noteTreePathNote{{
			ID: parent.ID, Title: parent.Title, ParentNoteID: parent.ParentNoteID,
		}}, notes...)
		parentNoteID = parent.ParentNoteID
	}
	return &noteTreePathResponse{Folders: folders, Notes: notes}, nil
}

// ---------------------------------------------------------------------------
// Create / update / position
// ---------------------------------------------------------------------------

func (s *serverState) noteCreateInTx(ctx context.Context, tx *sql.Tx, userID string, input *noteCreateInput, enforceLimits bool) (*noteRow, []string, error) {
	notebookID := input.NotebookID
	parentNoteID := input.ParentNoteID
	if parentNoteID != nil {
		parent, err := s.assertNoteParent(ctx, tx, userID, nil, *parentNoteID)
		if err != nil {
			return nil, nil, err
		}
		notebookID = parent.NotebookID
		parentNoteID = noteStrPtr(parent.ID)
	}
	if err := s.assertNoteNotebook(ctx, tx, userID, notebookID); err != nil {
		return nil, nil, err
	}
	if enforceLimits {
		if err := s.assertCanCreateNote(ctx, tx, userID, notebookID, parentNoteID); err != nil {
			return nil, nil, err
		}
	}
	noteID := id.New()
	tags := noteNormalizeTags(input.Tags)
	now := timeutil.NowMs()
	maxOrder, err := noteMaxSortOrder(ctx, tx, userID, notebookID, parentNoteID)
	if err != nil {
		return nil, nil, err
	}
	row, err := noteCreate(ctx, tx, struct {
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
	}{
		ID:           noteID,
		UserID:       userID,
		NotebookID:   notebookID,
		ParentNoteID: parentNoteID,
		Title:        input.Title,
		Content:      input.Content,
		Excerpt:      noteToExcerpt(input.Content, 180),
		TagsText:     strings.Join(tags, " "),
		SortOrder:    maxOrder + 1024,
		Now:          now,
	})
	if err != nil {
		return nil, nil, err
	}
	if _, err := noteSyncTags(ctx, tx, noteID, userID, tags); err != nil {
		return nil, nil, err
	}
	return row, tags, nil
}

func (s *serverState) noteCreate(ctx context.Context, userID string, input *noteCreateInput, notify, enforceLimits bool) (*noteDetail, error) {
	var created *noteRow
	var tags []string
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		row, normalized, err := s.noteCreateInTx(ctx, tx, userID, input, enforceLimits)
		if err != nil {
			return err
		}
		created = row
		tags = normalized
		return nil
	})
	if err != nil {
		return nil, err
	}
	summary := notesToSummary(created, tags, nil, nil)
	if notify {
		s.pushToUser(userID, "notes", notesCreatedEvent{Kind: "note-created", Note: summary})
	}
	detail := noteDetail{noteSummary: summary, Content: created.Content}
	return &detail, nil
}

func (s *serverState) noteUpdate(ctx context.Context, userID, noteID string, input *noteUpdateInput) (*noteDetail, error) {
	var (
		updated     *noteRow
		updatedTags []string
		changed     []string
	)
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		existing, err := noteFindByID(ctx, tx, userID, noteID)
		if err != nil {
			return err
		}
		if existing == nil {
			return apperr.NotFound("笔记不存在")
		}

		nextNotebookID := existing.NotebookID
		if input.NotebookID.Present {
			nextNotebookID = input.NotebookID.Value
		}
		nextParentNoteID := existing.ParentNoteID
		if input.ParentNoteID.Present {
			nextParentNoteID = input.ParentNoteID.Value
		}
		if input.ParentNoteID.Present && input.ParentNoteID.Value != nil {
			parent, err := s.assertNoteParent(ctx, tx, userID, &noteID, *input.ParentNoteID.Value)
			if err != nil {
				return err
			}
			nextNotebookID = parent.NotebookID
			nextParentNoteID = noteStrPtr(parent.ID)
		} else if !input.ParentNoteID.Present && input.NotebookID.Present &&
			!notePtrStringEqual(nextNotebookID, existing.NotebookID) && existing.ParentNoteID != nil {
			nextParentNoteID = nil
		}
		if err := s.assertNoteNotebook(ctx, tx, userID, nextNotebookID); err != nil {
			return err
		}
		notebookChanged := !notePtrStringEqual(nextNotebookID, existing.NotebookID)
		parentChanged := !notePtrStringEqual(nextParentNoteID, existing.ParentNoteID)
		if notebookChanged || parentChanged {
			if err := s.assertCanMoveNote(ctx, tx, userID, noteID, nextNotebookID, nextParentNoteID); err != nil {
				return err
			}
		}

		var tags []string
		hasTags := input.TagsPresent
		tagsText := ""
		var existingTags []string
		if hasTags {
			tags = noteNormalizeTags(input.Tags)
			tagsText = strings.Join(tags, " ")
			tagMap, err := noteTagsByNoteIDs(ctx, tx, []string{noteID})
			if err != nil {
				return err
			}
			existingTags = notesTagsOrEmpty(tagMap, noteID)
		}
		now := timeutil.NowMs()
		if now <= existing.UpdatedAt {
			now = existing.UpdatedAt + 1
		}
		contentChanged := input.Content != nil && *input.Content != existing.Content
		titleChanged := input.Title != nil && *input.Title != existing.Title
		tagsChanged := hasTags && !noteTagsEqual(existingTags, tags)

		if contentChanged || titleChanged {
			if err := noteRevisionInsert(ctx, tx, id.New(), userID, existing.ID, existing.Title, existing.Content, int64(len(existing.Content)), now); err != nil {
				return err
			}
		}
		patch := noteUpdatePatch{Now: now}
		if input.Title != nil {
			patch.Title = input.Title
		}
		if input.Content != nil {
			patch.Content = input.Content
			excerpt := noteToExcerpt(*input.Content, 180)
			patch.Excerpt = &excerpt
		}
		if notebookChanged {
			patch.SetNotebookID = true
			patch.NotebookID = nextNotebookID
		}
		if parentChanged {
			patch.SetParentNoteID = true
			patch.ParentNoteID = nextParentNoteID
		}
		if hasTags {
			patch.TagsText = &tagsText
		}
		row, err := noteUpdate(ctx, tx, noteID, userID, patch)
		if err != nil {
			return err
		}
		if row == nil {
			return errors.New("更新笔记失败")
		}
		if notebookChanged {
			if _, err := noteMoveDescendantsToNotebook(ctx, tx, noteID, nextNotebookID, userID, now); err != nil {
				return err
			}
		}
		if tagsChanged {
			if _, err := noteSyncTags(ctx, tx, noteID, userID, tags); err != nil {
				return err
			}
		}
		if hasTags {
			updatedTags = tags
		} else {
			tagMap, err := noteTagsByNoteIDs(ctx, tx, []string{noteID})
			if err != nil {
				return err
			}
			updatedTags = notesTagsOrEmpty(tagMap, noteID)
		}
		changed = make([]string, 0, 4)
		if titleChanged {
			changed = append(changed, "title")
		}
		if contentChanged {
			changed = append(changed, "content")
		}
		if notebookChanged || parentChanged {
			changed = append(changed, "tree")
		}
		if tagsChanged {
			changed = append(changed, "tags")
		}
		updated = row
		return nil
	})
	if err != nil {
		return nil, err
	}
	summary := notesToSummary(updated, updatedTags, nil, nil)
	s.pushToUser(userID, "notes", notesUpdatedEvent{Kind: "note-updated", Note: summary, Changed: changed})
	for _, field := range changed {
		if field == "title" {
			s.pushToUser(userID, "shares", sharesChangedEvent{Type: "shares"})
			break
		}
	}
	detail := noteDetail{noteSummary: summary, Content: updated.Content}
	return &detail, nil
}

func (s *serverState) notePosition(ctx context.Context, userID, noteID string, input *notePositionInput) (*noteSummary, error) {
	existing, err := noteFindByID(ctx, s.db.SQL, userID, noteID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, apperr.NotFound("笔记不存在")
	}

	var anchorID *string
	if input.BeforeID.Present && input.BeforeID.Value != nil {
		anchorID = input.BeforeID.Value
	} else if input.AfterID.Present && input.AfterID.Value != nil {
		anchorID = input.AfterID.Value
	}
	if anchorID != nil && *anchorID == noteID {
		tagMap, err := noteTagsByNoteIDs(ctx, s.db.SQL, []string{noteID})
		if err != nil {
			return nil, err
		}
		summary := notesToSummary(existing, notesTagsOrEmpty(tagMap, noteID), nil, nil)
		return &summary, nil
	}
	var anchor *noteRow
	if anchorID != nil {
		anchor, err = noteFindByID(ctx, s.db.SQL, userID, *anchorID)
		if err != nil {
			return nil, err
		}
	}
	if anchor != nil && anchor.ID == noteID {
		anchor = nil
	}

	var parentNoteID *string
	var notebookID *string
	if input.ParentNoteID.Present && input.ParentNoteID.Value != nil {
		parent, err := s.assertNoteParent(ctx, s.db.SQL, userID, &noteID, *input.ParentNoteID.Value)
		if err != nil {
			return nil, err
		}
		parentNoteID = noteStrPtr(parent.ID)
		notebookID = parent.NotebookID
	} else if input.NotebookID.Present {
		notebookID = input.NotebookID.Value
		if input.ParentNoteID.Present {
			parentNoteID = nil
		} else if notePtrStringEqual(notebookID, existing.NotebookID) {
			parentNoteID = existing.ParentNoteID
		} else {
			parentNoteID = nil
			if existing.ParentNoteID != nil {
				parent, err := noteFindByID(ctx, s.db.SQL, userID, *existing.ParentNoteID)
				if err != nil {
					return nil, err
				}
				if parent != nil && notePtrStringEqual(parent.NotebookID, notebookID) {
					parentNoteID = noteStrPtr(parent.ID)
				}
			}
		}
	} else if input.ParentNoteID.Present {
		parentNoteID = nil
		notebookID = existing.NotebookID
	} else if anchor != nil {
		parentNoteID = anchor.ParentNoteID
		notebookID = anchor.NotebookID
	} else {
		parentNoteID = existing.ParentNoteID
		notebookID = existing.NotebookID
	}

	if err := s.assertNoteNotebook(ctx, s.db.SQL, userID, notebookID); err != nil {
		return nil, err
	}
	if err := s.assertCanMoveNote(ctx, s.db.SQL, userID, noteID, notebookID, parentNoteID); err != nil {
		return nil, err
	}
	if anchor != nil && (!notePtrStringEqual(anchor.ParentNoteID, parentNoteID) || !notePtrStringEqual(anchor.NotebookID, notebookID)) {
		anchor = nil
	}

	now := timeutil.NowMs()
	var updated *noteRow
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		allSiblings, err := noteSiblings(ctx, tx, userID, notebookID, parentNoteID)
		if err != nil {
			return err
		}
		order := make([]noteSibling, 0, len(allSiblings))
		for _, item := range allSiblings {
			if item.ID != noteID {
				order = append(order, item)
			}
		}
		maxOrder, err := noteMaxSortOrder(ctx, tx, userID, notebookID, parentNoteID)
		if err != nil {
			return err
		}
		sortOrder := maxOrder + 1024

		if anchor != nil {
			insertBefore := input.BeforeID.Present && input.BeforeID.Value != nil
			index := -1
			for i, item := range order {
				if item.ID == anchor.ID {
					index = i
					break
				}
			}
			if index < 0 {
				index = len(order)
			}
			if !insertBefore {
				index++
			}
			var prev, next *noteSibling
			if index-1 >= 0 && index-1 < len(order) {
				prev = &order[index-1]
			}
			if index >= 0 && index < len(order) {
				next = &order[index]
			}
			if prev != nil && next != nil {
				if prev.SortOrder-next.SortOrder > 1 {
					sortOrder = next.SortOrder + noteFloorDiv64(prev.SortOrder-next.SortOrder, 2)
				} else {
					for i := range order {
						value := int64(len(order)-i) * 1024
						if err := noteSetSortOrder(ctx, tx, order[i].ID, userID, value); err != nil {
							return err
						}
						order[i].SortOrder = value
					}
					var before, after *noteSibling
					if index-1 >= 0 && index-1 < len(order) {
						before = &order[index-1]
					}
					if index >= 0 && index < len(order) {
						after = &order[index]
					}
					if after != nil {
						beforeValue := int64(0)
						if before != nil {
							beforeValue = before.SortOrder
						}
						sortOrder = after.SortOrder + noteFloorDiv64(beforeValue-after.SortOrder, 2)
					} else {
						beforeValue := int64(0)
						if before != nil {
							beforeValue = before.SortOrder
						}
						sortOrder = beforeValue - 1024
					}
				}
			} else if prev != nil {
				sortOrder = prev.SortOrder - 1024
			} else if next != nil {
				sortOrder = next.SortOrder + 1024
			}
		}

		row, err := noteSetPosition(ctx, tx, noteID, userID, notebookID, parentNoteID, sortOrder)
		if err != nil {
			return err
		}
		if row == nil {
			return errors.New("更新笔记位置失败")
		}
		if !notePtrStringEqual(notebookID, existing.NotebookID) {
			if _, err := noteMoveDescendantsToNotebook(ctx, tx, noteID, notebookID, userID, now); err != nil {
				return err
			}
		}
		updated = row
		return nil
	})
	if err != nil {
		return nil, err
	}
	tagMap, err := noteTagsByNoteIDs(ctx, s.db.SQL, []string{noteID})
	if err != nil {
		return nil, err
	}
	summary := notesToSummary(updated, notesTagsOrEmpty(tagMap, noteID), nil, nil)
	s.pushToUser(userID, "notes", notesReorderedEvent{
		Kind: "notes-reordered", IDs: []string{noteID}, NotebookID: notebookID,
		ParentNoteID: parentNoteID, SortOrder: summary.SortOrder,
	})
	return &summary, nil
}

// ---------------------------------------------------------------------------
// Drafts / revisions / export / import
// ---------------------------------------------------------------------------

func (s *serverState) noteDraft(ctx context.Context, userID, noteID string) (*noteDraftResponse, error) {
	note, err := noteFindByID(ctx, s.db.SQL, userID, noteID)
	if err != nil {
		return nil, err
	}
	if note == nil {
		return nil, apperr.NotFound("笔记不存在")
	}
	row, err := noteDraftFind(ctx, s.db.SQL, userID, noteID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, nil
	}
	return &noteDraftResponse{
		Title: row.Title, Content: row.Content, Tags: noteDecodeDraftTags(row.TagsText),
		UpdatedAt: row.UpdatedAt,
	}, nil
}

func (s *serverState) noteSaveDraft(ctx context.Context, userID, noteID string, input *noteDraftInput) (int64, error) {
	title := ""
	content := ""
	tagsText := noteEncodeDraftTags(nil)
	if input.TitlePresent {
		title = truncateString(input.Title, 200)
	}
	if input.ContentPresent {
		content = input.Content
	}
	if input.TagsPresent {
		tagsText = noteEncodeDraftTags(input.Tags)
	}
	now := timeutil.NowMs()
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		note, err := noteFindByID(ctx, tx, userID, noteID)
		if err != nil {
			return err
		}
		if note == nil {
			return apperr.NotFound("笔记不存在")
		}
		return noteDraftSave(ctx, tx, userID, noteID, title, content, tagsText,
			input.TitlePresent, input.ContentPresent, input.TagsPresent, now)
	})
	if err != nil {
		return 0, err
	}
	return now, nil
}

func (s *serverState) noteRemoveDraft(ctx context.Context, userID, noteID string) error {
	_, err := noteDraftRemove(ctx, s.db.SQL, userID, noteID)
	return err
}

func (s *serverState) noteRevisions(ctx context.Context, userID, noteID string) ([]noteRevisionItem, error) {
	note, err := noteFindByID(ctx, s.db.SQL, userID, noteID)
	if err != nil {
		return nil, err
	}
	if note == nil {
		return nil, apperr.NotFound("笔记不存在")
	}
	rows, err := noteRevisionList(ctx, s.db.SQL, userID, noteID)
	if err != nil {
		return nil, err
	}
	items := make([]noteRevisionItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, noteRevisionItem{ID: row.ID, Title: row.Title, Size: row.Size, CreatedAt: row.CreatedAt})
	}
	return items, nil
}

func (s *serverState) noteRevision(ctx context.Context, userID, revisionID string) (*noteRevisionDetail, error) {
	row, err := noteRevisionFindOwned(ctx, s.db.SQL, userID, revisionID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("历史版本不存在")
	}
	return &noteRevisionDetail{
		ID: row.ID, NoteID: row.NoteID, Title: row.Title, Content: row.Content,
		Size: row.Size, CreatedAt: row.CreatedAt,
	}, nil
}

func (s *serverState) noteClearRevisions(ctx context.Context, userID, noteID string) (int64, error) {
	note, err := noteFindByID(ctx, s.db.SQL, userID, noteID)
	if err != nil {
		return 0, err
	}
	if note == nil {
		return 0, apperr.NotFound("笔记不存在")
	}
	return noteRevisionRemoveByNote(ctx, s.db.SQL, userID, noteID)
}

func (s *serverState) noteExportMarkdown(ctx context.Context, userID string, ids []string, selected bool) ([]noteExportFile, error) {
	var rows []noteRow
	var err error
	if selected {
		rows, err = noteListByIDsWithContent(ctx, s.db.SQL, userID, noteUniqueStrings(ids))
	} else {
		rows, err = noteListAllWithContent(ctx, s.db.SQL, userID)
	}
	if err != nil {
		return nil, err
	}
	noteIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		noteIDs = append(noteIDs, row.ID)
	}
	tagMap, err := noteTagsByNoteIDs(ctx, s.db.SQL, noteIDs)
	if err != nil {
		return nil, err
	}
	used := make(map[string]bool)
	files := make([]noteExportFile, 0, len(rows))
	for _, row := range rows {
		tags := notesTagsOrEmpty(tagMap, row.ID)
		frontmatter := strings.Join([]string{
			"---",
			"title: " + noteJSONString(row.Title),
			"tags: " + noteJSONString(tags),
			"created: " + noteISOTime(row.CreatedAt),
			"updated: " + noteISOTime(row.UpdatedAt),
			"---",
			"",
		}, "\n")
		files = append(files, noteExportFile{
			Name:    noteUniqueFileName(row.Title, used),
			Content: frontmatter + row.Content,
		})
	}
	return files, nil
}

func (s *serverState) noteImportMarkdown(ctx context.Context, userID string, files []noteImportFile, notebookID *string) (*noteImportResponse, error) {
	type preparedNoteImport struct {
		name    string
		title   string
		content string
		tags    []string
	}
	prepared := make([]preparedNoteImport, 0, len(files))
	for _, file := range files {
		parsed := noteParseMarkdownFile(file.Content)
		fallback := noteExtractMarkdownFallback(file.Name)
		title := parsed.Title
		if title == "" {
			title = fallback
		}
		if title == "" {
			title = "无标题笔记"
		}
		title = truncateString(title, 200)
		tags := parsed.Tags
		if len(tags) > 20 {
			tags = tags[:20]
		}
		prepared = append(prepared, preparedNoteImport{name: file.Name, title: title, content: parsed.Content, tags: tags})
	}
	imported := 0
	failed := make([]noteImportFailure, 0)
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if err := s.assertNoteNotebook(ctx, tx, userID, notebookID); err != nil {
			return err
		}
		if err := s.assertCanImportNotes(ctx, tx, userID, notebookID, len(files)); err != nil {
			return err
		}
		for _, item := range prepared {
			_, _, err := s.noteCreateInTx(ctx, tx, userID, &noteCreateInput{
				Title: item.title, Content: item.content, NotebookID: notebookID,
				ParentNoteID: nil, Tags: item.tags,
			}, false)
			if err != nil {
				failed = append(failed, noteImportFailure{Name: item.name, Error: err.Error()})
				continue
			}
			imported++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if imported > 0 {
		s.pushToUser(userID, "notes", notesImportedEvent{Kind: "notes-imported", NotebookID: notebookID, Count: imported})
	}
	return &noteImportResponse{Imported: imported, Failed: failed}, nil
}

// ---------------------------------------------------------------------------
// Remove / batch / trash
// ---------------------------------------------------------------------------

func (s *serverState) noteRemove(ctx context.Context, userID, noteID string) error {
	now := timeutil.NowMs()
	var subtreeIDs []string
	var sharesRevoked int64
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		existing, err := noteFindByID(ctx, tx, userID, noteID)
		if err != nil {
			return err
		}
		if existing == nil {
			return apperr.NotFound("笔记不存在")
		}
		ids, err := noteSubtreeIDs(ctx, tx, userID, noteID)
		if err != nil {
			return err
		}
		if err := noteSoftDelete(ctx, tx, noteID, userID, now); err != nil {
			return err
		}
		if _, err := noteDraftRemoveByNotes(ctx, tx, userID, ids); err != nil {
			return err
		}
		removed, err := noteShareRevokeByTargets(ctx, tx, userID, "note", ids, now)
		if err != nil {
			return err
		}
		subtreeIDs = ids
		sharesRevoked = removed
		return nil
	})
	if err != nil {
		return err
	}
	if sharesRevoked > 0 {
		s.pushToUser(userID, "shares", sharesChangedEvent{Type: "shares"})
	}
	s.pushToUser(userID, "notes", notesIDsEvent{Kind: "note-deleted", IDs: subtreeIDs})
	return nil
}

func (s *serverState) noteRemoveMany(ctx context.Context, userID string, ids []string) (*noteRemoveManyResponse, error) {
	now := timeutil.NowMs()
	ordered := noteUniqueStrings(ids)
	var removedIDs, affectedIDs []string
	var sharesRevoked int64
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		activeRows, err := noteFindActiveByIDs(ctx, tx, userID, ordered)
		if err != nil {
			return err
		}
		activeSet := make(map[string]bool, len(activeRows))
		for _, row := range activeRows {
			activeSet[row.ID] = true
		}
		removedIDs = make([]string, 0, len(ordered))
		for _, noteID := range ordered {
			if activeSet[noteID] {
				removedIDs = append(removedIDs, noteID)
			}
		}
		affectedIDs, err = noteSubtreeIDsMany(ctx, tx, userID, removedIDs)
		if err != nil {
			return err
		}
		if len(removedIDs) > 0 {
			if err := noteSoftDeleteMany(ctx, tx, userID, removedIDs, now); err != nil {
				return err
			}
		}
		if _, err := noteDraftRemoveByNotes(ctx, tx, userID, affectedIDs); err != nil {
			return err
		}
		removed, err := noteShareRevokeByTargets(ctx, tx, userID, "note", affectedIDs, now)
		if err != nil {
			return err
		}
		sharesRevoked = removed
		return nil
	})
	if err != nil {
		return nil, err
	}
	if sharesRevoked > 0 {
		s.pushToUser(userID, "shares", sharesChangedEvent{Type: "shares"})
	}
	if len(removedIDs) > 0 {
		s.pushToUser(userID, "notes", notesIDsEvent{Kind: "note-deleted", IDs: affectedIDs})
	}
	return &noteRemoveManyResponse{Removed: len(removedIDs)}, nil
}

func (s *serverState) noteMoveMany(ctx context.Context, userID string, ids []string, notebookID *string) (*noteMoveManyResponse, error) {
	now := timeutil.NowMs()
	ordered := noteUniqueStrings(ids)
	movedIDs := make([]string, 0, len(ordered))
	movedRows := make([]*noteRow, 0, len(ordered))
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if err := s.assertNoteNotebook(ctx, tx, userID, notebookID); err != nil {
			return err
		}
		if err := s.assertCanMoveNotes(ctx, tx, userID, ordered, notebookID); err != nil {
			return err
		}
		activeRows, err := noteFindActiveByIDs(ctx, tx, userID, ordered)
		if err != nil {
			return err
		}
		activeSet := make(map[string]bool, len(activeRows))
		for _, row := range activeRows {
			activeSet[row.ID] = true
		}
		maxOrder, err := noteMaxSortOrder(ctx, tx, userID, notebookID, nil)
		if err != nil {
			return err
		}
		base := maxOrder + 1024
		for index, noteID := range ordered {
			if !activeSet[noteID] {
				continue
			}
			row, err := noteMoveToNotebookRoot(ctx, tx, noteID, userID, notebookID, base+int64(len(ordered)-index)*1024, now)
			if err != nil {
				return err
			}
			if row == nil {
				return errors.New("更新笔记位置失败")
			}
			movedIDs = append(movedIDs, noteID)
			movedRows = append(movedRows, row)
		}
		if len(movedIDs) > 0 {
			if _, err := noteMoveDescendantsManyToNotebook(ctx, tx, movedIDs, notebookID, userID, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	tagMap, err := noteTagsByNoteIDs(ctx, s.db.SQL, movedIDs)
	if err != nil {
		return nil, err
	}
	notes := make([]noteSummary, 0, len(movedRows))
	for _, row := range movedRows {
		notes = append(notes, notesToSummary(row, notesTagsOrEmpty(tagMap, row.ID), nil, nil))
	}
	if len(movedIDs) > 0 {
		s.pushToUser(userID, "notes", notesMovedEvent{
			Kind: "note-moved", IDs: movedIDs, NotebookID: notebookID, Notes: notes,
		})
	}
	return &noteMoveManyResponse{Moved: len(movedIDs), Notes: notes}, nil
}

func (s *serverState) noteTrash(ctx context.Context, userID string, input *trashQuery) (*noteTrashResponse, error) {
	limit := input.Limit
	if limit == 0 {
		limit = 50
	}
	offset, err := noteDecodeTrashCursor(input.Cursor)
	if err != nil {
		return nil, err
	}
	fetchLimit := offset + limit
	if fetchLimit < offset {
		fetchLimit = offset
	}
	noteRows, err := noteListTrashedRoots(ctx, s.db.SQL, userID, fetchLimit, 0)
	if err != nil {
		return nil, err
	}
	folderRows, err := notebookListDeletedRootsPage(ctx, s.db.SQL, userID, fetchLimit)
	if err != nil {
		return nil, err
	}
	merged := make([]noteTrashItem, 0, len(noteRows)+len(folderRows))
	for _, row := range noteRows {
		merged = append(merged, noteTrashItem{
			Kind: "note", ID: row.ID, Title: row.Title, Excerpt: row.Excerpt, DeletedAt: row.DeletedAt,
		})
	}
	for _, row := range folderRows {
		merged = append(merged, noteTrashItem{
			Kind: "folder", ID: row.ID, Title: row.Name, Excerpt: "", DeletedAt: row.DeletedAt,
		})
	}
	sort.SliceStable(merged, func(i, j int) bool {
		var left, right int64
		if merged[i].DeletedAt != nil {
			left = *merged[i].DeletedAt
		}
		if merged[j].DeletedAt != nil {
			right = *merged[j].DeletedAt
		}
		return left > right
	})
	start64 := offset
	if start64 < 0 || start64 > int64(len(merged)) {
		start64 = int64(len(merged))
	}
	end64 := start64 + limit
	if end64 < start64 || end64 > int64(len(merged)) {
		end64 = int64(len(merged))
	}
	page := merged[int(start64):int(end64)]
	noteIDs := make([]string, 0)
	folderIDs := make([]string, 0)
	for _, item := range page {
		if item.Kind == "note" {
			noteIDs = append(noteIDs, item.ID)
		} else {
			folderIDs = append(folderIDs, item.ID)
		}
	}
	noteSizes, err := noteTrashedSubtreeSizes(ctx, s.db.SQL, userID, noteIDs)
	if err != nil {
		return nil, err
	}
	folderCounts, err := notebookDeletedRootNoteCounts(ctx, s.db.SQL, userID, folderIDs)
	if err != nil {
		return nil, err
	}
	items := make([]noteTrashItem, 0, len(page))
	for _, item := range page {
		if item.Kind == "note" {
			size := int64(1)
			if v, ok := noteSizes[item.ID]; ok {
				size = v
			}
			item.ChildCount = size - 1
			if item.ChildCount < 0 {
				item.ChildCount = 0
			}
		} else {
			item.ChildCount = folderCounts[item.ID]
		}
		items = append(items, item)
	}
	noteTotal, err := noteCountTrashedRoots(ctx, s.db.SQL, userID)
	if err != nil {
		return nil, err
	}
	folderTotal, err := notebookCountDeletedRoots(ctx, s.db.SQL, userID)
	if err != nil {
		return nil, err
	}
	total := noteTotal + folderTotal
	var nextCursor *string
	if offset+limit < total {
		value := noteEncodeTrashCursor(offset + limit)
		nextCursor = &value
	}
	return &noteTrashResponse{Items: items, Total: total, NextCursor: nextCursor}, nil
}

func (s *serverState) noteRestore(ctx context.Context, userID, noteID string) (int64, error) {
	row, err := noteFindAnyByID(ctx, s.db.SQL, userID, noteID)
	if err != nil {
		return 0, err
	}
	if row == nil || row.Status != "trashed" {
		return 0, apperr.NotFound("回收站笔记不存在")
	}
	now := timeutil.NowMs()
	var restored int64
	var eventIDs []string
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		targetNotebookID, targetParentNoteID, err := s.assertCanRestoreNote(ctx, tx, userID, noteID, row)
		if err != nil {
			return err
		}
		ids, err := noteSubtreeIDs(ctx, tx, userID, noteID)
		if err != nil {
			return err
		}
		value, err := noteRestoreSubtree(ctx, tx, noteID, userID, now)
		if err != nil {
			return err
		}
		if err := noteRestoreRootPlacement(ctx, tx, noteID, userID, targetNotebookID, targetParentNoteID); err != nil {
			return err
		}
		restored = value
		eventIDs = ids
		return nil
	})
	if err != nil {
		return 0, err
	}
	if len(eventIDs) == 0 {
		eventIDs = []string{noteID}
	}
	s.pushToUser(userID, "notes", notesIDsEvent{Kind: "note-restored", IDs: noteUniqueStrings(eventIDs)})
	return restored, nil
}

func (s *serverState) noteRestoreMany(ctx context.Context, userID string, ids []string) (*noteRestoreManyResponse, error) {
	restored := 0
	skipped := 0
	restoredIDs := make([]string, 0)
	ordered := noteUniqueStrings(ids)
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		for _, noteID := range ordered {
			row, err := noteFindAnyByID(ctx, tx, userID, noteID)
			if err != nil {
				return err
			}
			if row == nil || row.Status != "trashed" {
				skipped++
				continue
			}
			targetNotebookID, targetParentNoteID, err := s.assertCanRestoreNote(ctx, tx, userID, noteID, row)
			if err != nil {
				if noteIsAppErrorStatus(err, 400) {
					skipped++
					continue
				}
				return err
			}
			subtreeIDs, err := noteSubtreeIDs(ctx, tx, userID, noteID)
			if err != nil {
				return err
			}
			changes, err := noteRestoreSubtree(ctx, tx, noteID, userID, timeutil.NowMs())
			if err != nil {
				if noteIsAppErrorStatus(err, 400) {
					skipped++
					continue
				}
				return err
			}
			if changes == 0 {
				skipped++
				continue
			}
			if err := noteRestoreRootPlacement(ctx, tx, noteID, userID, targetNotebookID, targetParentNoteID); err != nil {
				return err
			}
			restored++
			restoredIDs = append(restoredIDs, subtreeIDs...)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(restoredIDs) > 0 {
		s.pushToUser(userID, "notes", notesIDsEvent{Kind: "note-restored", IDs: noteUniqueStrings(restoredIDs)})
	}
	return &noteRestoreManyResponse{Restored: restored, Skipped: skipped}, nil
}

func (s *serverState) notePurge(ctx context.Context, userID, noteID string) error {
	row, err := noteFindAnyByID(ctx, s.db.SQL, userID, noteID)
	if err != nil {
		return err
	}
	if row == nil || row.Status != "trashed" {
		return apperr.NotFound("回收站笔记不存在")
	}
	var eventIDs []string
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		ids, err := noteSubtreeIDs(ctx, tx, userID, noteID)
		if err != nil {
			return err
		}
		if _, err := notePurge(ctx, tx, noteID, userID); err != nil {
			return err
		}
		eventIDs = ids
		return nil
	})
	if err != nil {
		return err
	}
	if len(eventIDs) == 0 {
		eventIDs = []string{noteID}
	}
	s.pushToUser(userID, "notes", notesIDsEvent{Kind: "note-purged", IDs: noteUniqueStrings(eventIDs)})
	return nil
}

func (s *serverState) notePurgeMany(ctx context.Context, userID string, ids []string) (*notePurgeManyResponse, error) {
	ordered := noteUniqueStrings(ids)
	var purgedIDs []string
	var eventIDs []string
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		rows, err := noteFindAnyByIDs(ctx, tx, userID, ordered)
		if err != nil {
			return err
		}
		trashedRoots := make([]string, 0, len(rows))
		for i := range rows {
			if rows[i].Status == "trashed" {
				trashedRoots = append(trashedRoots, rows[i].ID)
			}
		}
		if len(trashedRoots) > 0 {
			affected, err := noteSubtreeIDsMany(ctx, tx, userID, trashedRoots)
			if err != nil {
				return err
			}
			eventIDs = affected
		}
		value, err := notePurgeMany(ctx, tx, userID, ordered)
		if err != nil {
			return err
		}
		purgedIDs = value
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(purgedIDs) > 0 {
		if len(eventIDs) == 0 {
			eventIDs = purgedIDs
		}
		s.pushToUser(userID, "notes", notesIDsEvent{Kind: "note-purged", IDs: noteUniqueStrings(eventIDs)})
	}
	return &notePurgeManyResponse{Purged: len(purgedIDs), Skipped: len(ordered) - len(purgedIDs)}, nil
}

func (s *serverState) noteEmptyTrash(ctx context.Context, userID string) (*noteEmptyTrashResponse, error) {
	var removed int64
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		noteCount, err := notePurgeAll(ctx, tx, userID)
		if err != nil {
			return err
		}
		_, folderNotes, err := notebookPurgeAllTrashed(ctx, tx, userID)
		if err != nil {
			return err
		}
		removed = noteCount + folderNotes
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.pushToUser(userID, "notes", notesTrashEmptiedEvent{Kind: "trash-emptied"})
	return &noteEmptyTrashResponse{Removed: removed}, nil
}
