package httpapi

import (
	"database/sql"
	"errors"
)

var _ = errors.As

// ---------------------------------------------------------------------------
// Database row models
// ---------------------------------------------------------------------------

type noteRow struct {
	Rowid        int64
	ID           string
	UserID       string
	NotebookID   *string
	ParentNoteID *string
	Title        string
	Content      string
	Excerpt      string
	TagsText     string
	Status       string
	SortOrder    int64
	CreatedAt    int64
	UpdatedAt    int64
	DeletedAt    *int64
}

type noteSearchRow struct {
	noteRow
	Rank           float64
	TitleSnippet   *string
	ContentSnippet *string
}

type noteTreeRow struct {
	ID           string
	Title        string
	NotebookID   *string
	ParentNoteID *string
	SortOrder    int64
	UpdatedAt    int64
	Excerpt      string
	HasChildren  bool
}

type noteDraftRow struct {
	UserID        string
	NoteID        string
	Title         string
	Content       string
	TagsText      string
	BaseUpdatedAt *int64
	UpdatedAt     int64
}

type noteRevisionRow struct {
	ID        string
	UserID    string
	NoteID    string
	Title     string
	Content   string
	Size      int64
	CreatedAt int64
}

type notebookRow struct {
	ID        string
	UserID    string
	ParentID  *string
	Name      string
	SortOrder int64
	CreatedAt int64
	UpdatedAt int64
	DeletedAt *int64
}

type notebookWithChildren struct {
	notebookRow
	HasChildren bool
}

// ---------------------------------------------------------------------------
// Input models
// ---------------------------------------------------------------------------

// triString 区分字段缺失、显式 null 与字符串值（对齐 zod nullish/optional）。
type triString struct {
	Present bool
	Value   *string
}

type noteListQuery struct {
	Q          string
	NotebookID *string
	Tag        string
	Cursor     string
	Limit      int64
}

type noteCreateInput struct {
	Title        string
	Content      string
	NotebookID   *string
	ParentNoteID *string
	Tags         []string
}

type noteUpdateInput struct {
	Title         *string
	Content       *string
	BaseUpdatedAt *int64
	NotebookID    triString
	ParentNoteID  triString
	TagsPresent   bool
	Tags          []string
}

type notePositionInput struct {
	NotebookID   triString
	ParentNoteID triString
	BeforeID     triString
	AfterID      triString
}

type noteDraftInput struct {
	Title         string
	Content       string
	Tags          []string
	BaseUpdatedAt *int64
}

type noteImportFile struct {
	Name    string
	Content string
}

type noteImportInput struct {
	NotebookID *string
	Files      []noteImportFile
}

type treeChildrenQuery struct {
	ParentType string
	ParentID   *string
	Cursor     string
	Limit      int64
}

type trashQuery struct {
	Cursor string
	Limit  int64
}

type notebookListQuery struct {
	Q     string
	Limit *int64
}

type notebookCreateInput struct {
	Name     string
	ParentID *string
}

type notebookUpdateInput struct {
	Name      *string
	ParentID  triString
	SortOrder *int64
}

type notebookPositionInput struct {
	ParentID triString
	BeforeID triString
	AfterID  triString
}

// ---------------------------------------------------------------------------
// Response models (camelCase, timestamps in Unix ms)
// ---------------------------------------------------------------------------

type noteSummary struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Excerpt      string   `json:"excerpt"`
	Snippet      *string  `json:"snippet"`
	SortOrder    int64    `json:"sortOrder"`
	NotebookID   *string  `json:"notebookId"`
	ParentNoteID *string  `json:"parentNoteId"`
	Tags         []string `json:"tags"`
	Status       string   `json:"status"`
	CreatedAt    int64    `json:"createdAt"`
	UpdatedAt    int64    `json:"updatedAt"`
	Rank         *float64 `json:"rank,omitempty"`
}

type noteDetail struct {
	noteSummary
	Content string `json:"content"`
}

type noteListResponse struct {
	Items      []noteSummary `json:"items"`
	NextCursor *string       `json:"nextCursor"`
}

type noteTreeFolder struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	ParentID  *string `json:"parentId"`
	SortOrder int64   `json:"sortOrder"`
}

type noteTreeNote struct {
	ID           string  `json:"id"`
	Title        string  `json:"title"`
	ParentNoteID *string `json:"parentNoteId"`
	NotebookID   *string `json:"notebookId"`
	SortOrder    int64   `json:"sortOrder"`
	UpdatedAt    int64   `json:"updatedAt"`
	Excerpt      string  `json:"excerpt"`
}

type noteTreeResponse struct {
	Folders []noteTreeFolder `json:"folders"`
	Notes   []noteTreeNote   `json:"notes"`
}

type noteTreeChildFolder struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	ParentID    *string `json:"parentId"`
	SortOrder   int64   `json:"sortOrder"`
	HasChildren bool    `json:"hasChildren"`
}

type noteTreeChildNote struct {
	ID           string  `json:"id"`
	Title        string  `json:"title"`
	ParentNoteID *string `json:"parentNoteId"`
	NotebookID   *string `json:"notebookId"`
	SortOrder    int64   `json:"sortOrder"`
	UpdatedAt    int64   `json:"updatedAt"`
	Excerpt      string  `json:"excerpt"`
	HasChildren  bool    `json:"hasChildren"`
}

type noteTreeChildrenResponse struct {
	Folders    []noteTreeChildFolder `json:"folders"`
	Notes      []noteTreeChildNote   `json:"notes"`
	NextCursor *string               `json:"nextCursor"`
}

type noteTreePathNote struct {
	ID           string  `json:"id"`
	Title        string  `json:"title"`
	ParentNoteID *string `json:"parentNoteId"`
}

type noteTreePathResponse struct {
	Folders []noteTreeFolder   `json:"folders"`
	Notes   []noteTreePathNote `json:"notes"`
}

type noteStatsResponse struct {
	Notes   int64 `json:"notes"`
	Folders int64 `json:"folders"`
	Trashed int64 `json:"trashed"`
}

type noteDraftResponse struct {
	Title         string   `json:"title"`
	Content       string   `json:"content"`
	Tags          []string `json:"tags"`
	BaseUpdatedAt *int64   `json:"baseUpdatedAt"`
	UpdatedAt     int64    `json:"updatedAt"`
}

type noteDraftSavedResponse struct {
	SavedAt int64 `json:"savedAt"`
}

type noteRevisionItem struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Size      int64  `json:"size"`
	CreatedAt int64  `json:"createdAt"`
}

type noteRevisionDetail struct {
	ID        string `json:"id"`
	NoteID    string `json:"noteId"`
	Title     string `json:"title"`
	Content   string `json:"content"`
	Size      int64  `json:"size"`
	CreatedAt int64  `json:"createdAt"`
}

type noteRevisionListResponse struct {
	Items []noteRevisionItem `json:"items"`
}

type noteRemovedResponse struct {
	Removed int64 `json:"removed"`
}

type noteImportFailure struct {
	Name  string `json:"name"`
	Error string `json:"error"`
}

type noteImportResponse struct {
	Imported int                 `json:"imported"`
	Failed   []noteImportFailure `json:"failed"`
}

type noteExportFile struct {
	Name    string
	Content string
}

type noteTrashItem struct {
	Kind       string `json:"kind"`
	ID         string `json:"id"`
	Title      string `json:"title"`
	Excerpt    string `json:"excerpt"`
	DeletedAt  *int64 `json:"deletedAt"`
	ChildCount int64  `json:"childCount"`
}

type noteTrashResponse struct {
	Items      []noteTrashItem `json:"items"`
	Total      int64           `json:"total"`
	NextCursor *string         `json:"nextCursor"`
}

type noteRestoreResponse struct {
	Restored int64 `json:"restored"`
}

type noteRestoreManyResponse struct {
	Restored int `json:"restored"`
	Skipped  int `json:"skipped"`
}

type notePurgeManyResponse struct {
	Purged  int `json:"purged"`
	Skipped int `json:"skipped"`
}

type noteRemoveManyResponse struct {
	Removed int `json:"removed"`
}

type noteMoveManyResponse struct {
	Moved int           `json:"moved"`
	Notes []noteSummary `json:"notes"`
}

type noteEmptyTrashResponse struct {
	Removed int64 `json:"removed"`
}

type notebookPublic struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	ParentID  *string `json:"parentId"`
	SortOrder int64   `json:"sortOrder"`
	CreatedAt int64   `json:"createdAt"`
	UpdatedAt int64   `json:"updatedAt"`
}

type notebookOrder struct {
	ID        string `json:"id"`
	SortOrder int64  `json:"sortOrder"`
}

type notebookPositionResponse struct {
	Folder   notebookPublic  `json:"folder"`
	Siblings []notebookOrder `json:"siblings"`
}

type notebookCountResponse struct {
	Total int64 `json:"total"`
}

type notebookRestoreManyResponse struct {
	Restored int `json:"restored"`
	Skipped  int `json:"skipped"`
}

type notebookPurgeResponse struct {
	Folders int64 `json:"folders"`
	Notes   int64 `json:"notes"`
}

// ---------------------------------------------------------------------------
// Internal cursor / patch models
// ---------------------------------------------------------------------------

type noteCursor struct {
	SortOrder float64
	UpdatedAt float64
	ID        string
}

type noteUpdatePatch struct {
	Title           *string
	Content         *string
	Excerpt         *string
	TagsText        *string
	SetNotebookID   bool
	NotebookID      *string
	SetParentNoteID bool
	ParentNoteID    *string
	Now             int64
}

type notebookUpdatePatch struct {
	Name      *string
	ParentID  triString
	SortOrder *int64
}

type noteSibling struct {
	ID        string
	SortOrder int64
}

// scan helpers
type noteRowScanner interface {
	Scan(dest ...any) error
}

func noteNullStringPtr(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	s := v.String
	return &s
}

func noteNullInt64Ptr(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	n := v.Int64
	return &n
}

func noteStrPtr(v string) *string { return &v }

func noteInt64Ptr(v int64) *int64 { return &v }

func noteNullableArgString(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

func notePtrStringEqual(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func noteIsAppErrorStatus(err error, status int) bool {
	var ae *AppError
	if errors.As(err, &ae) {
		return ae.Status == status
	}
	return false
}
