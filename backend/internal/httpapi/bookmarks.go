package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/cursor"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

type bmkCreateInput struct {
	URL         string
	Title       *string
	GroupID     *string
	GroupIDSet  bool
	Icon        *string
	Description *string
	Tags        []string
	TagsSet     bool
}

type bmkUpdateInput struct {
	URL           *string
	Title         *string
	GroupID       *string
	GroupIDSet    bool
	Icon          *string
	Description   *string
	Tags          []string
	TagsSet       bool
	BaseUpdatedAt *int64
}

type bmkIconUploadInput struct {
	Data string
	Mime string
}

type bmkListInput struct {
	Scope    string
	GroupID  *string
	Q        string
	Page     int
	PageSize int
	Cursor   string
}

type bmkListResult struct {
	Items      []bmkPublicBookmark `json:"items"`
	Total      int                 `json:"total"`
	Page       int                 `json:"page"`
	PageSize   int                 `json:"pageSize"`
	NextCursor *string             `json:"nextCursor"`
	Counts     *bmkPublicCounts    `json:"counts"`
}

type bmkTrashListResult struct {
	Items      []bmkPublicBookmark `json:"items"`
	Total      int                 `json:"total"`
	Page       int                 `json:"page"`
	PageSize   int                 `json:"pageSize"`
	NextCursor *string             `json:"nextCursor"`
}

type bmkMoveInput struct {
	IDs     []string
	GroupID *string
}

type bmkPositionInput struct {
	GroupID  *string
	BeforeID *string
	AfterID  *string
}

/* --------------------------------- 路由注册 --------------------------------- */

func (s *serverState) registerBookmarkRoutes(api *gin.RouterGroup) {
	bookmarks := api.Group("/bookmarks", s.session.requireAuth())

	metadataLimiter := newMemoryRateLimiter(func() rateLimitConfig {
		cfg := s.config.Get()
		limit := cfg.RateLimits.BookmarkMetadataPerMinute
		return rateLimitConfig{
			limit:    limit,
			windowMs: 60_000,
			detail:   fmt.Sprintf("获取网站信息每分钟最多 %d 次", limit),
		}
	}, bmkUserOrIPKey, false)

	iconLimiter := newMemoryRateLimiter(func() rateLimitConfig {
		cfg := s.config.Get()
		limit := cfg.RateLimits.BookmarkIconPerMinute
		return rateLimitConfig{
			limit:    limit,
			windowMs: 60_000,
			detail:   fmt.Sprintf("操作书签图标每分钟最多 %d 次", limit),
		}
	}, bmkUserOrIPKey, false)
	iconMiddleware := s.bmkIconLimitMiddleware(iconLimiter)

	bookmarks.GET("/tree", s.handleBmkTree)
	bookmarks.GET("/list", s.handleBmkList)
	bookmarks.GET("/search", s.handleBmkSearch)
	bookmarks.GET("/export", s.handleBmkExport)
	bookmarks.POST("/fetch", metadataLimiter.Middleware(), s.handleBmkFetch)

	bookmarks.GET("/icons/:file", s.handleBmkServeIcon)
	bookmarks.POST("/icon", iconMiddleware, s.handleBmkUploadIcon)

	bookmarks.POST("/import", s.handleBmkImport)
	bookmarks.POST("/trash", s.handleBmkTrash)
	bookmarks.GET("/trash", s.handleBmkTrashPage)
	bookmarks.GET("/trash/count", s.handleBmkTrashCount)
	bookmarks.POST("/trash/restore", s.handleBmkRestore)
	bookmarks.POST("/trash/purge", s.handleBmkPurge)
	bookmarks.DELETE("/trash", s.handleBmkEmptyTrash)
	bookmarks.DELETE("/trash/:id", s.handleBmkPurgeOne)

	bookmarks.GET("/:id", s.handleBmkGet)
	bookmarks.POST("", s.handleBmkCreate)
	bookmarks.PATCH("/:id/position", s.handleBmkPlace)
	bookmarks.GET("/:id/icon", iconMiddleware, s.handleBmkRequestIcon)
	bookmarks.POST("/:id/icon", iconMiddleware, s.handleBmkFetchIcon)
	bookmarks.PATCH("/:id", s.handleBmkUpdate)
	bookmarks.DELETE("/:id", s.handleBmkRemove)
	bookmarks.POST("/move", s.handleBmkMove)
	bookmarks.POST("/reorder", s.handleBmkReorder)

	s.registerBmkHistoryRoutes(api)
}

func bmkUserOrIPKey(c *gin.Context) string {
	if u := currentUserFrom(c); u != nil && u.ID != "" {
		return u.ID
	}
	return ipKeyGenerator(requestClientIP(c))
}

func (s *serverState) bmkIconLimitMiddleware(limiter *memoryRateLimiter) gin.HandlerFunc {
	mw := limiter.Middleware()
	return func(c *gin.Context) {
		if c.Request != nil && c.Request.Method == http.MethodGet {
			if idValue := c.Param("id"); idValue != "" {
				if u := currentUserFrom(c); u != nil {
					row, err := bmkBookmarkFindOwned(c.Request.Context(), s.db.SQL, u.ID, idValue)
					if err == nil && row != nil && row.Icon != "" {
						c.Next()
						return
					}
				}
			}
		}
		mw(c)
	}
}

/* ---------------------------------- 查询 ---------------------------------- */

func (s *serverState) handleBmkTree(c *gin.Context) {
	user := currentUserFrom(c)
	groups, counts, err := s.bmkTree(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"groups": groups, "counts": counts})
}

func (s *serverState) handleBmkList(c *gin.Context) {
	input, err := bmkParseListQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.bmkList(c.Request.Context(), user.ID, input)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleBmkSearch(c *gin.Context) {
	q, limit, err := bmkParseSearchQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	items, err := s.bmkSearch(c.Request.Context(), user.ID, q, limit)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, items)
}

/* ---------------------------------- CRUD ---------------------------------- */

func (s *serverState) handleBmkGet(c *gin.Context) {
	idValue, err := bmkParseIDParam("", c.Param("id"))
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	bookmark, err := s.bmkGet(c.Request.Context(), user.ID, idValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, bookmark)
}

func (s *serverState) handleBmkCreate(c *gin.Context) {
	input, err := bmkParseCreateInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	bookmark, err := s.bmkCreate(c.Request.Context(), user.ID, input)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusCreated, bookmark)
}

func (s *serverState) handleBmkUpdate(c *gin.Context) {
	idValue, err := bmkParseIDParam("", c.Param("id"))
	if err != nil {
		abortWithError(c, err)
		return
	}
	input, err := bmkParseUpdateInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	bookmark, err := s.bmkUpdate(c.Request.Context(), user.ID, idValue, input)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, bookmark)
}

func (s *serverState) handleBmkRemove(c *gin.Context) {
	idValue, err := bmkParseIDParam("", c.Param("id"))
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.bmkRemove(c.Request.Context(), user.ID, idValue); err != nil {
		abortWithError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *serverState) handleBmkPlace(c *gin.Context) {
	idValue, err := bmkParseIDParam("", c.Param("id"))
	if err != nil {
		abortWithError(c, err)
		return
	}
	input, err := bmkParsePositionInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	bookmark, err := s.bmkPlace(c.Request.Context(), user.ID, idValue, input)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, bookmark)
}

func (s *serverState) handleBmkMove(c *gin.Context) {
	input, err := s.bmkParseMoveInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	moved, err := s.bmkMove(c.Request.Context(), user.ID, input.IDs, input.GroupID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"moved": moved})
}

func (s *serverState) handleBmkReorder(c *gin.Context) {
	input, err := s.bmkParseMoveInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	moved, err := s.bmkReorder(c.Request.Context(), user.ID, input.IDs, input.GroupID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"moved": moved})
}

/* -------------------------------- 回收站 --------------------------------- */

func (s *serverState) handleBmkTrash(c *gin.Context) {
	ids, err := s.bmkParseIDsInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	count, err := s.bmkTrash(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"trashed": count})
}

func (s *serverState) handleBmkTrashPage(c *gin.Context) {
	query, err := bmkParsePageQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	pageSize := query.PageSize
	if query.Limit != nil {
		pageSize = *query.Limit
	}
	user := currentUserFrom(c)
	result, err := s.bmkTrashPage(c.Request.Context(), user.ID, query, pageSize)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleBmkTrashCount(c *gin.Context) {
	user := currentUserFrom(c)
	count, err := bmkBookmarkTrashCount(c.Request.Context(), s.db.SQL, user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"count": count})
}

func (s *serverState) handleBmkRestore(c *gin.Context) {
	ids, groupID, err := s.bmkParseRestoreInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	count, err := s.bmkRestore(c.Request.Context(), user.ID, ids, groupID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"restored": count})
}

func (s *serverState) handleBmkPurge(c *gin.Context) {
	ids, err := s.bmkParseIDsInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	count, err := s.bmkPurge(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"purged": count})
}

func (s *serverState) handleBmkEmptyTrash(c *gin.Context) {
	user := currentUserFrom(c)
	count, err := s.bmkEmptyTrash(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"purged": count})
}

func (s *serverState) handleBmkPurgeOne(c *gin.Context) {
	idValue, err := bmkParseIDParam("", c.Param("id"))
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	count, err := s.bmkPurge(c.Request.Context(), user.ID, []string{idValue})
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"purged": count})
}

/* --------------------------------- 服务实现 -------------------------------- */

func (s *serverState) bmkList(ctx context.Context, userID string, input bmkListInput) (*bmkListResult, error) {
	q := s.db.SQL
	var groupID *string
	if input.Scope == "group" {
		groupID = input.GroupID
		if groupID == nil {
			return nil, apperr.BadRequest("请选择分组")
		}
		if err := s.bmkAssertGroup(ctx, q, userID, groupID); err != nil {
			return nil, err
		}
	}
	pageSize := input.PageSize
	if pageSize > 200 {
		pageSize = 200
	}
	if pageSize < 1 {
		pageSize = 1
	}
	pattern := bmkLikePattern(input.Q)
	manual := groupID != nil || input.Scope == "ungrouped"
	scope := fmt.Sprintf("bookmarks:list:%s:%s:%s", input.Scope, bmkNullableValue(input.GroupID), strings.TrimSpace(input.Q))
	filters := bmkListFilters{Ungrouped: input.Scope == "ungrouped", GroupID: groupID, Pattern: pattern}
	total, err := bmkBookmarkCountList(ctx, q, userID, filters)
	if err != nil {
		return nil, err
	}
	counts, err := bmkBookmarkCounts(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	if input.Cursor != "" {
		cur, err := bmkReadListCursor(input.Cursor, scope, manual)
		if err != nil {
			return nil, err
		}
		rows, err := bmkBookmarkListAfter(ctx, q, userID, filters, *cur, pageSize+1)
		if err != nil {
			return nil, err
		}
		items := make([]bmkPublicBookmark, 0, len(rows))
		var next *string
		limitRows := rows
		if len(limitRows) > pageSize {
			limitRows = limitRows[:pageSize]
			encoded := bmkEncodeListCursor(scope, limitRows[len(limitRows)-1], manual)
			next = &encoded
		}
		for _, row := range limitRows {
			items = append(items, bmkToPublic(row))
		}
		return &bmkListResult{
			Items: items, Total: total, Page: 1, PageSize: pageSize, NextCursor: next, Counts: counts,
		}, nil
	}
	totalPages := (total + pageSize - 1) / pageSize
	if totalPages < 1 {
		totalPages = 1
	}
	page := input.Page
	if page > totalPages {
		page = totalPages
	}
	if page < 1 {
		page = 1
	}
	offset := (page - 1) * pageSize
	rows, err := bmkBookmarkListPage(ctx, q, userID, filters, pageSize, offset)
	if err != nil {
		return nil, err
	}
	items := make([]bmkPublicBookmark, 0, len(rows))
	for _, row := range rows {
		items = append(items, bmkToPublic(row))
	}
	var next *string
	if page*pageSize < total && len(rows) > 0 {
		encoded := bmkEncodeListCursor(scope, rows[len(rows)-1], manual)
		next = &encoded
	}
	return &bmkListResult{
		Items: items, Total: total, Page: page, PageSize: pageSize, NextCursor: next, Counts: counts,
	}, nil
}

func bmkNullableValue(ptr *string) string {
	if ptr == nil {
		return ""
	}
	return *ptr
}

func (s *serverState) bmkTrashPage(ctx context.Context, userID string, query bmkPageQuery, pageSize int) (*bmkTrashListResult, error) {
	q := s.db.SQL
	if pageSize > 200 {
		pageSize = 200
	}
	if pageSize < 1 {
		pageSize = 1
	}
	pattern := bmkLikePattern(query.Q)
	total, err := bmkBookmarkTrashCountFiltered(ctx, q, userID, pattern)
	if err != nil {
		return nil, err
	}
	scope := "bookmarks:trash:" + strings.TrimSpace(query.Q)
	if query.Cursor != "" {
		cur, err := bmkReadTrashCursor(query.Cursor, scope)
		if err != nil {
			return nil, err
		}
		rows, err := bmkBookmarkTrashAfter(ctx, q, userID, pattern, *cur, pageSize+1)
		if err != nil {
			return nil, err
		}
		limitRows := rows
		var next *string
		if len(limitRows) > pageSize {
			limitRows = limitRows[:pageSize]
			last := limitRows[len(limitRows)-1]
			encoded, encErr := cursor.Encode(scope, []cursor.Value{last.DeletedAt.Int64, last.ID})
			if encErr != nil {
				return nil, encErr
			}
			next = &encoded
		}
		items := make([]bmkPublicBookmark, 0, len(limitRows))
		for _, row := range limitRows {
			items = append(items, bmkToPublic(row))
		}
		return &bmkTrashListResult{
			Items: items, Total: total, Page: 1, PageSize: pageSize, NextCursor: next,
		}, nil
	}
	totalPages := (total + pageSize - 1) / pageSize
	if totalPages < 1 {
		totalPages = 1
	}
	page := query.Page
	if page > totalPages {
		page = totalPages
	}
	if page < 1 {
		page = 1
	}
	offset := (page - 1) * pageSize
	rows, err := bmkBookmarkTrashPage(ctx, q, userID, pattern, pageSize, offset)
	if err != nil {
		return nil, err
	}
	items := make([]bmkPublicBookmark, 0, len(rows))
	for _, row := range rows {
		items = append(items, bmkToPublic(row))
	}
	var next *string
	if page*pageSize < total && len(rows) > 0 {
		last := rows[len(rows)-1]
		encoded, encErr := cursor.Encode(scope, []cursor.Value{last.DeletedAt.Int64, last.ID})
		if encErr != nil {
			return nil, encErr
		}
		next = &encoded
	}
	return &bmkTrashListResult{
		Items: items, Total: total, Page: page, PageSize: pageSize, NextCursor: next,
	}, nil
}

func (s *serverState) bmkSearch(ctx context.Context, userID, query string, limit int) ([]bmkPublicBookmark, error) {
	pattern := "%" + bmkEscapeLike(strings.TrimSpace(query)) + "%"
	rows, err := bmkBookmarkSearch(ctx, s.db.SQL, userID, pattern, limit)
	if err != nil {
		return nil, err
	}
	out := make([]bmkPublicBookmark, 0, len(rows))
	for _, row := range rows {
		out = append(out, bmkToPublic(row))
	}
	return out, nil
}

func (s *serverState) bmkGet(ctx context.Context, userID, idValue string) (*bmkPublicBookmark, error) {
	row, err := bmkBookmarkFindOwned(ctx, s.db.SQL, userID, idValue)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("书签不存在")
	}
	out := bmkToPublic(row)
	return &out, nil
}

func (s *serverState) bmkAssertGroup(ctx context.Context, q bmkSQL, userID string, groupID *string) error {
	if groupID == nil {
		return nil
	}
	row, err := bmkGroupFindOwned(ctx, q, userID, *groupID)
	if err != nil {
		return err
	}
	if row == nil {
		return apperr.BadRequest("分组不存在")
	}
	return nil
}

func (s *serverState) bmkNormalizeIcon(ctx context.Context, userID string, icon *string) (string, error) {
	if icon == nil || *icon == "" {
		return "", nil
	}
	hash := *icon
	if !library.IsBlobHash(hash) {
		return "", apperr.BadRequest("图标格式不正确")
	}
	mime := strings.ToLower(s.bmkBlobMime(ctx, hash))
	if !strings.HasPrefix(mime, "image/") {
		return "", apperr.BadRequest("图标必须是图片")
	}
	exists, err := bmkBookmarkExistsIconForUser(ctx, s.db.SQL, userID, hash)
	if err != nil {
		return "", err
	}
	if !exists && !s.bmkHasIconPreview(ctx, userID, hash) {
		return "", apperr.BadRequest("图标不存在或无权使用")
	}
	return hash, nil
}

func (s *serverState) bmkInsertBookmark(ctx context.Context, userID string, input bmkCreateInput, icon string, releasePreview bool) (*bmkPublicBookmark, error) {
	normalizedURL, err := bmkNormalizeURL(input.URL)
	if err != nil {
		return nil, err
	}
	groupID := input.GroupID
	tags := bmkNormalizeTags(input.Tags)
	titleRaw := ""
	if input.Title != nil {
		titleRaw = *input.Title
	}
	title := bmkSliceJS(strings.TrimSpace(titleRaw), 200)
	if title == "" {
		title = bmkFallbackTitle(normalizedURL)
	}
	description := ""
	if input.Description != nil {
		description = bmkSliceJS(strings.TrimSpace(*input.Description), 2000)
	}
	now := bmkNow()
	var row *bmkRow
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if err := s.bmkAssertGroup(ctx, tx, userID, groupID); err != nil {
			return err
		}
		if err := s.bmkAssertCanCreateBookmark(ctx, tx, userID); err != nil {
			return err
		}
		maxOrder, err := bmkBookmarkMaxSortOrder(ctx, tx, userID, groupID)
		if err != nil {
			return err
		}
		created, err := bmkBookmarkCreate(ctx, tx, bmkCreateRowInput{
			ID:          bmkNewID(),
			UserID:      userID,
			GroupID:     groupID,
			Title:       title,
			URL:         normalizedURL,
			Icon:        icon,
			Description: description,
			TagsText:    strings.Join(tags, " "),
			Pinned:      false,
			SortOrder:   maxOrder + 1024,
			Now:         now,
		})
		if err != nil {
			return err
		}
		if icon != "" {
			if err := s.lib.SetRefTx(ctx, tx, bmkIconOwnerType, created.ID, userID, icon); err != nil {
				return err
			}
			if releasePreview {
				if err := s.bmkReleaseIconPreviewTx(ctx, tx, userID, icon); err != nil {
					return err
				}
			}
		}
		row = created
		return nil
	})
	if err != nil {
		return nil, err
	}
	bookmark := bmkToPublic(row)
	s.bmkEmit(userID, map[string]any{"kind": "bookmark-created", "bookmark": bookmark})
	return &bookmark, nil
}

func (s *serverState) bmkCreate(ctx context.Context, userID string, input bmkCreateInput) (*bmkPublicBookmark, error) {
	icon, err := s.bmkNormalizeIcon(ctx, userID, input.Icon)
	if err != nil {
		return nil, err
	}
	return s.bmkInsertBookmark(ctx, userID, input, icon, true)
}

func bmkNullableStringEqual(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func bmkBookmarkConflictError() error {
	return apperr.New(
		"BOOKMARK_CONFLICT",
		"书签已被其他设备修改",
		http.StatusConflict,
		"该书签已在其他设备更新，请确认最新内容后再保存",
	)
}

func (s *serverState) bmkUpdate(ctx context.Context, userID, idValue string, input bmkUpdateInput) (*bmkPublicBookmark, error) {
	var urlPtr *string
	if input.URL != nil {
		normalized, err := bmkNormalizeURL(*input.URL)
		if err != nil {
			return nil, err
		}
		urlPtr = &normalized
	}
	var iconPtr *string
	if input.Icon != nil {
		hash, err := s.bmkNormalizeIcon(ctx, userID, input.Icon)
		if err != nil {
			return nil, err
		}
		iconPtr = &hash
	}
	var updatedRow *bmkRow
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		existing, err := bmkBookmarkFindOwned(ctx, tx, userID, idValue)
		if err != nil {
			return err
		}
		if existing == nil {
			return apperr.NotFound("书签不存在")
		}
		if input.BaseUpdatedAt != nil && existing.UpdatedAt != *input.BaseUpdatedAt {
			return bmkBookmarkConflictError()
		}
		if input.GroupIDSet {
			if err := s.bmkAssertGroup(ctx, tx, userID, input.GroupID); err != nil {
				return err
			}
		}
		existingGroup := bmkStringPtr(existing.GroupID)
		nextGroup := existingGroup
		if input.GroupIDSet {
			nextGroup = input.GroupID
		}
		groupChanged := input.GroupIDSet && !bmkNullableStringEqual(nextGroup, existingGroup)
		var titlePtr *string
		if input.Title != nil {
			title := bmkSliceJS(strings.TrimSpace(*input.Title), 200)
			if title == "" {
				baseURL := existing.URL
				if urlPtr != nil {
					baseURL = *urlPtr
				}
				title = bmkFallbackTitle(baseURL)
			}
			titlePtr = &title
		}
		var tagsTextPtr *string
		if input.TagsSet {
			joined := strings.Join(bmkNormalizeTags(input.Tags), " ")
			tagsTextPtr = &joined
		}
		var descPtr *string
		if input.Description != nil {
			description := bmkSliceJS(strings.TrimSpace(*input.Description), 2000)
			descPtr = &description
		}
		expectedUpdatedAt := existing.UpdatedAt
		patch := bmkBookmarkPatch{
			GroupID:           nextGroup,
			GroupSet:          input.GroupIDSet,
			Title:             titlePtr,
			URL:               urlPtr,
			Icon:              iconPtr,
			Description:       descPtr,
			TagsText:          tagsTextPtr,
			ExpectedUpdatedAt: &expectedUpdatedAt,
		}
		if groupChanged {
			maxOrder, err := bmkBookmarkMaxSortOrder(ctx, tx, userID, nextGroup)
			if err != nil {
				return err
			}
			order := maxOrder + 1024
			patch.SortOrder = &order
		}
		nowMs := bmkNow()
		if nowMs <= existing.UpdatedAt {
			nowMs = existing.UpdatedAt + 1
		}
		row, err := bmkBookmarkUpdate(ctx, tx, userID, idValue, patch, nowMs)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return bmkBookmarkConflictError()
			}
			return err
		}
		if iconPtr != nil {
			if *iconPtr != "" {
				if err := s.lib.SetRefTx(ctx, tx, bmkIconOwnerType, idValue, userID, *iconPtr); err != nil {
					return err
				}
				if err := s.bmkReleaseIconPreviewTx(ctx, tx, userID, *iconPtr); err != nil {
					return err
				}
			} else {
				if err := s.lib.RemoveRefTx(ctx, tx, bmkIconOwnerType, idValue); err != nil {
					return err
				}
			}
		}
		updatedRow = row
		return nil
	})
	if err != nil {
		return nil, err
	}
	bookmark := bmkToPublic(updatedRow)
	s.bmkEmit(userID, map[string]any{"kind": "bookmark-updated", "bookmark": bookmark})
	return &bookmark, nil
}

func (s *serverState) bmkRemove(ctx context.Context, userID, idValue string) error {
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		existing, err := bmkBookmarkFindOwned(ctx, tx, userID, idValue)
		if err != nil {
			return err
		}
		if existing == nil {
			return apperr.NotFound("书签不存在")
		}
		_, err = bmkBookmarkTrash(ctx, tx, userID, []string{idValue}, bmkNow())
		return err
	})
	if err != nil {
		return err
	}
	s.bmkEmit(userID, map[string]any{"kind": "bookmark-trashed", "ids": []string{idValue}})
	return nil
}

func (s *serverState) bmkTrash(ctx context.Context, userID string, ids []string) (int, error) {
	unique := bmkUniqueStrings(ids)
	var count int
	now := bmkNow()
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		found, err := bmkBookmarkFindOwnedMany(ctx, tx, userID, unique)
		if err != nil {
			return err
		}
		if len(found) != len(unique) {
			return apperr.NotFound("书签不存在")
		}
		var txErr error
		count, txErr = bmkBookmarkTrash(ctx, tx, userID, unique, now)
		return txErr
	})
	if err != nil {
		return 0, err
	}
	s.bmkEmit(userID, map[string]any{"kind": "bookmark-trashed", "ids": unique})
	return count, nil
}

func (s *serverState) bmkRestore(ctx context.Context, userID string, ids []string, groupID *string) (int, error) {
	unique := bmkUniqueStrings(ids)
	var count int
	now := bmkNow()
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if err := s.bmkAssertGroup(ctx, tx, userID, groupID); err != nil {
			return err
		}
		found, err := bmkBookmarkFindTrashedMany(ctx, tx, userID, unique)
		if err != nil {
			return err
		}
		if len(found) != len(unique) {
			return apperr.NotFound("回收站里没有这个书签")
		}
		count, err = bmkBookmarkRestore(ctx, tx, userID, unique, groupID, now)
		return err
	})
	if err != nil {
		return 0, err
	}
	var groupValue any
	if groupID != nil {
		groupValue = *groupID
	}
	s.bmkEmit(userID, map[string]any{"kind": "bookmark-restored", "ids": unique, "groupId": groupValue})
	return count, nil
}

func (s *serverState) bmkPurge(ctx context.Context, userID string, ids []string) (int, error) {
	unique := bmkUniqueStrings(ids)
	var count int
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		rows, err := bmkBookmarkFindTrashedMany(ctx, tx, userID, unique)
		if err != nil {
			return err
		}
		if len(rows) != len(unique) {
			return apperr.NotFound("回收站里没有这个书签")
		}
		count, err = bmkBookmarkPurge(ctx, tx, userID, unique)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.Icon == "" {
				continue
			}
			if err := s.lib.RemoveRefTx(ctx, tx, bmkIconOwnerType, row.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	s.bmkEmit(userID, map[string]any{"kind": "bookmark-purged", "ids": unique})
	return count, nil
}

func (s *serverState) bmkEmptyTrash(ctx context.Context, userID string) (int, error) {
	var rows []*bmkRow
	var count int
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var err error
		rows, err = bmkBookmarkTrashList(ctx, tx, userID)
		if err != nil {
			return err
		}
		count, err = bmkBookmarkEmptyTrash(ctx, tx, userID)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.Icon == "" {
				continue
			}
			if err := s.lib.RemoveRefTx(ctx, tx, bmkIconOwnerType, row.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	s.bmkEmit(userID, map[string]any{"kind": "bookmark-purged", "ids": ids})
	return count, nil
}

func (s *serverState) bmkMove(ctx context.Context, userID string, ids []string, groupID *string) (int, error) {
	unique := bmkUniqueStrings(ids)
	var moved int
	now := bmkNow()
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if err := s.bmkAssertGroup(ctx, tx, userID, groupID); err != nil {
			return err
		}
		for _, idValue := range unique {
			row, err := bmkBookmarkFindOwned(ctx, tx, userID, idValue)
			if err != nil {
				return err
			}
			if row == nil {
				return apperr.NotFound("书签不存在")
			}
		}
		var txErr error
		moved, txErr = bmkBookmarkMove(ctx, tx, unique, groupID, userID, now)
		return txErr
	})
	if err != nil {
		return 0, err
	}
	var groupValue any
	if groupID != nil {
		groupValue = *groupID
	}
	s.bmkEmit(userID, map[string]any{"kind": "bookmark-moved", "ids": unique, "groupId": groupValue})
	return moved, nil
}

func (s *serverState) bmkReorder(ctx context.Context, userID string, ids []string, groupID *string) (int, error) {
	unique := bmkUniqueStrings(ids)
	var moved int
	now := bmkNow()
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if err := s.bmkAssertGroup(ctx, tx, userID, groupID); err != nil {
			return err
		}
		for _, idValue := range unique {
			row, err := bmkBookmarkFindOwned(ctx, tx, userID, idValue)
			if err != nil {
				return err
			}
			if row == nil {
				return apperr.NotFound("书签不存在")
			}
		}
		var txErr error
		moved, txErr = bmkBookmarkReorder(ctx, tx, unique, groupID, userID, now)
		return txErr
	})
	if err != nil {
		return 0, err
	}
	var groupValue any
	if groupID != nil {
		groupValue = *groupID
	}
	s.bmkEmit(userID, map[string]any{"kind": "bookmark-reordered", "ids": unique, "groupId": groupValue})
	return moved, nil
}

func (s *serverState) bmkPlace(ctx context.Context, userID, idValue string, input bmkPositionInput) (*bmkPublicBookmark, error) {
	var result *bmkPublicBookmark
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		q := tx
		bookmark, err := bmkBookmarkFindOwned(ctx, q, userID, idValue)
		if err != nil {
			return err
		}
		if bookmark == nil {
			return apperr.NotFound("书签不存在")
		}
		var anchorID *string
		if input.BeforeID != nil {
			anchorID = input.BeforeID
		} else if input.AfterID != nil {
			anchorID = input.AfterID
		}
		if anchorID != nil && *anchorID == idValue {
			out := bmkToPublic(bookmark)
			result = &out
			return nil
		}
		if err := s.bmkAssertGroup(ctx, q, userID, input.GroupID); err != nil {
			return err
		}
		targetGroup := input.GroupID
		var anchor *bmkRow
		if anchorID != nil {
			anchor, err = bmkBookmarkFindOwned(ctx, q, userID, *anchorID)
			if err != nil {
				return err
			}
			if anchor == nil {
				return apperr.NotFound("锚点书签不存在")
			}
			if !bmkNullableStringEqual(bmkStringPtr(anchor.GroupID), targetGroup) {
				return apperr.BadRequest("锚点不在目标分组中")
			}
		}
		order, err := bmkBookmarkOrderInGroup(ctx, q, userID, targetGroup)
		if err != nil {
			return err
		}
		anchorIndex := -1
		if anchor != nil && anchor.ID != idValue {
			for i, item := range order {
				if item.ID == anchor.ID {
					anchorIndex = i
					break
				}
			}
		}
		var sortOrder int64
		if anchorIndex >= 0 {
			insertBefore := input.BeforeID != nil
			filtered := make([]bmkOrderItem, 0, len(order))
			for _, item := range order {
				if item.ID == idValue {
					continue
				}
				filtered = append(filtered, item)
			}
			order = filtered
			index := -1
			for i, item := range order {
				if item.ID == *anchorID {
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
			var prev, next *bmkOrderItem
			if index-1 >= 0 && index-1 < len(order) {
				prev = &order[index-1]
			}
			if index >= 0 && index < len(order) {
				next = &order[index]
			}
			if prev != nil && next != nil {
				if next.SortOrder-prev.SortOrder > 1 {
					sortOrder = prev.SortOrder + (next.SortOrder-prev.SortOrder)/2
				} else {
					for i := range order {
						value := int64(i+1) * 1024
						if err := bmkBookmarkSetSortOrder(ctx, q, order[i].ID, value); err != nil {
							return err
						}
						order[i].SortOrder = value
					}
					var before, after *bmkOrderItem
					if index-1 >= 0 && index-1 < len(order) {
						before = &order[index-1]
					}
					if index >= 0 && index < len(order) {
						after = &order[index]
					}
					if before != nil && after != nil {
						sortOrder = before.SortOrder + 512
					} else if after != nil {
						sortOrder = after.SortOrder
					} else {
						sortOrder = 1024
					}
				}
			} else if prev != nil {
				sortOrder = prev.SortOrder + 1024
			} else if next != nil {
				sortOrder = next.SortOrder - 1024
			} else {
				sortOrder = 1024
			}
		} else {
			maxOrder, err := bmkBookmarkMaxSortOrder(ctx, q, userID, targetGroup)
			if err != nil {
				return err
			}
			sortOrder = maxOrder + 1024
		}
		row, err := bmkBookmarkUpdate(ctx, q, userID, idValue, bmkBookmarkPatch{
			GroupID:   targetGroup,
			GroupSet:  true,
			SortOrder: &sortOrder,
		}, bmkNow())
		if err != nil {
			if err == sql.ErrNoRows {
				return apperr.NotFound("书签不存在")
			}
			return err
		}
		out := bmkToPublic(row)
		result = &out
		return nil
	})
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, apperr.NotFound("书签不存在")
	}
	var groupValue any
	if result.GroupID != nil {
		groupValue = *result.GroupID
	}
	s.bmkEmit(userID, map[string]any{
		"kind":     "bookmark-reordered",
		"bookmark": result,
		"groupId":  groupValue,
	})
	return result, nil
}

/* --------------------------------- 输入解析 -------------------------------- */

func bmkParseIDParam(field, value string) (string, error) {
	if !id.IsUlid(value) {
		return "", fieldError(field, "ID 格式不正确")
	}
	return value, nil
}

func bmkOptionalString(obj map[string]any, field string, max int, maxMsg string) (*string, bool, error) {
	value, present, err := zString(obj, field, false)
	if err != nil {
		return nil, present, err
	}
	if !present {
		return nil, false, nil
	}
	if max > 0 {
		if err := checkStringRange(value, field, 0, max, "", maxMsg); err != nil {
			return nil, present, err
		}
	}
	return &value, true, nil
}

func bmkParseURLField(obj map[string]any, field string, required bool) (string, bool, error) {
	value, present, err := zString(obj, field, required)
	if err != nil {
		return "", present, err
	}
	if !present {
		return "", false, nil
	}
	trimmed := strings.TrimSpace(value)
	if err := checkStringRange(trimmed, field, 1, 2048, "请输入网址", "网址过长"); err != nil {
		return "", true, err
	}
	return trimmed, true, nil
}

func bmkParseNullableIDField(obj map[string]any, field string) (*string, bool, error) {
	value, present := obj[field]
	if !present {
		return nil, false, nil
	}
	if value == nil {
		return nil, true, nil
	}
	str, ok := value.(string)
	if !ok {
		return nil, true, invalidTypeError(field, "string", value, true)
	}
	if !id.IsUlid(str) {
		return nil, true, fieldError(field, "ID 格式不正确")
	}
	return &str, true, nil
}

func bmkParseTagsField(obj map[string]any) ([]string, bool, error) {
	value, present := obj["tags"]
	if !present {
		return nil, false, nil
	}
	arr, ok := value.([]any)
	if !ok {
		return nil, true, invalidTypeError("tags", "数组", value, true)
	}
	if len(arr) > 20 {
		return nil, true, fieldError("tags", "数值过大：期望 array <=20 项")
	}
	out := make([]string, 0, len(arr))
	for i, item := range arr {
		field := fmt.Sprintf("tags.%d", i)
		str, ok := item.(string)
		if !ok {
			return nil, true, invalidTypeError(field, "string", item, true)
		}
		trimmed := strings.TrimSpace(str)
		if err := checkStringRange(trimmed, field, 1, 32, "", ""); err != nil {
			return nil, true, err
		}
		out = append(out, trimmed)
	}
	return out, true, nil
}

func bmkParseBaseUpdatedAt(obj map[string]any) (*int64, error) {
	value, present := obj["baseUpdatedAt"]
	if !present {
		return nil, nil
	}
	var num float64
	switch v := value.(type) {
	case json.Number:
		parsed, err := strconv.ParseFloat(v.String(), 64)
		if err != nil {
			return nil, fieldError("baseUpdatedAt", "无效输入：期望数字")
		}
		num = parsed
	case float64:
		num = v
	case int:
		num = float64(v)
	case int64:
		num = float64(v)
	default:
		return nil, invalidTypeError("baseUpdatedAt", "数字", value, true)
	}
	if math.IsNaN(num) || math.IsInf(num, 0) || math.Trunc(num) != num {
		return nil, fieldError("baseUpdatedAt", "无效输入：期望整数")
	}
	if num < 0 {
		return nil, fieldError("baseUpdatedAt", "数值过小：期望 number >=0")
	}
	v := int64(num)
	return &v, nil
}

func bmkParseCreateInput(c *gin.Context) (bmkCreateInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return bmkCreateInput{}, err
	}
	input := bmkCreateInput{}
	urlValue, _, err := bmkParseURLField(obj, "url", true)
	if err != nil {
		return input, err
	}
	input.URL = urlValue
	title, _, err := bmkOptionalString(obj, "title", 200, "")
	if err != nil {
		return input, err
	}
	input.Title = title
	groupID, groupSet, err := bmkParseNullableIDField(obj, "groupId")
	if err != nil {
		return input, err
	}
	input.GroupID = groupID
	input.GroupIDSet = groupSet
	icon, _, err := bmkOptionalString(obj, "icon", 120, "")
	if err != nil {
		return input, err
	}
	input.Icon = icon
	description, _, err := bmkOptionalString(obj, "description", 2000, "")
	if err != nil {
		return input, err
	}
	input.Description = description
	tags, tagsSet, err := bmkParseTagsField(obj)
	if err != nil {
		return input, err
	}
	input.Tags = tags
	input.TagsSet = tagsSet
	return input, nil
}

func bmkParseUpdateInput(c *gin.Context) (bmkUpdateInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return bmkUpdateInput{}, err
	}
	input := bmkUpdateInput{}
	hasAny := false
	if urlValue, present, err := bmkParseURLField(obj, "url", false); err != nil {
		return input, err
	} else if present {
		hasAny = true
		input.URL = &urlValue
	}
	if title, present, err := bmkOptionalString(obj, "title", 200, ""); err != nil {
		return input, err
	} else if present {
		hasAny = true
		input.Title = title
	}
	if groupID, present, err := bmkParseNullableIDField(obj, "groupId"); err != nil {
		return input, err
	} else if present {
		hasAny = true
		input.GroupID = groupID
		input.GroupIDSet = true
	}
	if icon, present, err := bmkOptionalString(obj, "icon", 120, ""); err != nil {
		return input, err
	} else if present {
		hasAny = true
		input.Icon = icon
	}
	if description, present, err := bmkOptionalString(obj, "description", 2000, ""); err != nil {
		return input, err
	} else if present {
		hasAny = true
		input.Description = description
	}
	if tags, present, err := bmkParseTagsField(obj); err != nil {
		return input, err
	} else if present {
		hasAny = true
		input.Tags = tags
		input.TagsSet = true
	}
	base, err := bmkParseBaseUpdatedAt(obj)
	if err != nil {
		return input, err
	}
	input.BaseUpdatedAt = base
	if !hasAny {
		return input, fieldError("", "至少提供一个字段")
	}
	return input, nil
}

func bmkParsePositionInput(c *gin.Context) (bmkPositionInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return bmkPositionInput{}, err
	}
	input := bmkPositionInput{}
	if groupID, _, err := bmkParseNullableIDField(obj, "groupId"); err != nil {
		return input, err
	} else {
		input.GroupID = groupID
	}
	if beforeID, _, err := bmkParseNullableIDField(obj, "beforeId"); err != nil {
		return input, err
	} else {
		input.BeforeID = beforeID
	}
	if afterID, _, err := bmkParseNullableIDField(obj, "afterId"); err != nil {
		return input, err
	} else {
		input.AfterID = afterID
	}
	if input.BeforeID != nil && input.AfterID != nil {
		return input, fieldError("", "不能同时指定前后锚点")
	}
	return input, nil
}

func bmkParseIDsField(obj map[string]any, field string, bulkLimit int) ([]string, error) {
	value, present := obj[field]
	if !present {
		return nil, invalidTypeError(field, "数组", nil, false)
	}
	arr, ok := value.([]any)
	if !ok {
		return nil, invalidTypeError(field, "数组", value, true)
	}
	if len(arr) < 1 {
		return nil, fieldError(field, "数值过小：期望 array >=1 项")
	}
	ids := make([]string, 0, len(arr))
	for i, item := range arr {
		itemField := fmt.Sprintf("%s.%d", field, i)
		str, ok := item.(string)
		if !ok {
			return nil, invalidTypeError(itemField, "string", item, true)
		}
		if !id.IsUlid(str) {
			return nil, fieldError(itemField, "ID 格式不正确")
		}
		ids = append(ids, str)
	}
	if bulkLimit <= 0 {
		bulkLimit = 5000
	}
	if len(ids) > bulkLimit {
		return nil, fieldError(field, fmt.Sprintf("一次最多操作 %d 项", bulkLimit))
	}
	return ids, nil
}

func (s *serverState) bmkBulkLimit() int {
	if s.config == nil {
		return 5000
	}
	limit := s.config.Get().Limits.Bulk
	if limit <= 0 {
		return 5000
	}
	return limit
}

func (s *serverState) bmkParseIDsInput(c *gin.Context) ([]string, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	return bmkParseIDsField(obj, "ids", s.bmkBulkLimit())
}

func (s *serverState) bmkParseRestoreInput(c *gin.Context) ([]string, *string, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, nil, err
	}
	ids, err := bmkParseIDsField(obj, "ids", s.bmkBulkLimit())
	if err != nil {
		return nil, nil, err
	}
	groupID, _, err := bmkParseNullableIDField(obj, "groupId")
	if err != nil {
		return nil, nil, err
	}
	return ids, groupID, nil
}

func (s *serverState) bmkParseMoveInput(c *gin.Context) (bmkMoveInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return bmkMoveInput{}, err
	}
	ids, err := bmkParseIDsField(obj, "ids", s.bmkBulkLimit())
	if err != nil {
		return bmkMoveInput{}, err
	}
	groupID, _, err := bmkParseNullableIDField(obj, "groupId")
	if err != nil {
		return bmkMoveInput{}, err
	}
	return bmkMoveInput{IDs: ids, GroupID: groupID}, nil
}

func bmkParseGroupCreateInput(c *gin.Context) (bmkGroupCreateInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return bmkGroupCreateInput{}, err
	}
	nameRaw, _, err := zString(obj, "name", true)
	if err != nil {
		return bmkGroupCreateInput{}, err
	}
	name := strings.TrimSpace(nameRaw)
	if err := checkStringRange(name, "name", 1, 64, "请输入分组名称", ""); err != nil {
		return bmkGroupCreateInput{}, err
	}
	parentID, _, err := bmkParseNullableIDField(obj, "parentId")
	if err != nil {
		return bmkGroupCreateInput{}, err
	}
	return bmkGroupCreateInput{Name: name, ParentID: parentID}, nil
}

func bmkParseGroupUpdateInput(c *gin.Context) (bmkGroupUpdateInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return bmkGroupUpdateInput{}, err
	}
	input := bmkGroupUpdateInput{}
	hasAny := false
	if value, present, err := zString(obj, "name", false); err != nil {
		return input, err
	} else if present {
		hasAny = true
		name := strings.TrimSpace(value)
		if err := checkStringRange(name, "name", 1, 64, "", ""); err != nil {
			return input, err
		}
		input.Name = &name
	}
	if parentID, present, err := bmkParseNullableIDField(obj, "parentId"); err != nil {
		return input, err
	} else if present {
		hasAny = true
		input.ParentID = parentID
		input.ParentIDSet = true
	}
	if !hasAny {
		return input, fieldError("", "至少提供一个字段")
	}
	return input, nil
}

func (s *serverState) bmkParseGroupReorderInput(c *gin.Context) (bmkMoveInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return bmkMoveInput{}, err
	}
	ids, err := bmkParseIDsField(obj, "ids", s.bmkBulkLimit())
	if err != nil {
		return bmkMoveInput{}, err
	}
	parentID, _, err := bmkParseNullableIDField(obj, "parentId")
	if err != nil {
		return bmkMoveInput{}, err
	}
	return bmkMoveInput{IDs: ids, GroupID: parentID}, nil
}

func bmkParseIconUploadInput(c *gin.Context) (bmkIconUploadInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return bmkIconUploadInput{}, err
	}
	data, _, err := zString(obj, "data", true)
	if err != nil {
		return bmkIconUploadInput{}, err
	}
	if err := checkStringRange(data, "data", 1, 800_000, "", ""); err != nil {
		return bmkIconUploadInput{}, err
	}
	mimeRaw, _, err := zString(obj, "mime", true)
	if err != nil {
		return bmkIconUploadInput{}, err
	}
	mime := strings.TrimSpace(mimeRaw)
	if err := checkStringRange(mime, "mime", 1, 100, "", ""); err != nil {
		return bmkIconUploadInput{}, err
	}
	return bmkIconUploadInput{Data: data, Mime: mime}, nil
}

/* --------------------------------- 查询解析 -------------------------------- */

type bmkPageQuery struct {
	Page     int
	PageSize int
	Limit    *int
	Cursor   string
	Q        string
}

// bmkRejectDuplicateQuery 拒绝重复 query 参数（旧版 Zod 标量字段会 400）。
func bmkRejectDuplicateQuery(c *gin.Context) error {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return nil
	}
	for key, values := range c.Request.URL.Query() {
		if len(values) > 1 {
			return fieldError(key, "查询参数只能出现一次")
		}
	}
	return nil
}

func bmkQueryFirst(c *gin.Context, key string) (string, bool) {
	if c.Request == nil || c.Request.URL == nil {
		return "", false
	}
	values, ok := c.Request.URL.Query()[key]
	if !ok || len(values) == 0 {
		return "", false
	}
	return values[0], true
}

func bmkCoerceIntQuery(field, raw string, min, max int) (int, error) {
	trimmed := strings.TrimSpace(raw)
	num, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(num) || math.IsInf(num, 0) {
		return 0, fieldError(field, "无效输入：期望 number，实际接收 string")
	}
	if math.Trunc(num) != num {
		return 0, fieldError(field, "无效输入：期望整数")
	}
	if num < float64(min) {
		if min == 1 {
			return 0, fieldError(field, "数值过小：期望 number >=1")
		}
		return 0, fieldError(field, fmt.Sprintf("数值过小：期望 number >=%d", min))
	}
	if max > 0 && num > float64(max) {
		return 0, fieldError(field, fmt.Sprintf("数值过大：期望 number <=%d", max))
	}
	return int(num), nil
}

func bmkParsePageQuery(c *gin.Context) (bmkPageQuery, error) {
	out := bmkPageQuery{Page: 1, PageSize: 60}
	if err := bmkRejectDuplicateQuery(c); err != nil {
		return out, err
	}
	if raw, ok := bmkQueryFirst(c, "page"); ok {
		value, err := bmkCoerceIntQuery("page", raw, 1, math.MaxInt32)
		if err != nil {
			return out, err
		}
		out.Page = value
	}
	if raw, ok := bmkQueryFirst(c, "pageSize"); ok {
		value, err := bmkCoerceIntQuery("pageSize", raw, 1, 200)
		if err != nil {
			return out, err
		}
		out.PageSize = value
	}
	if raw, ok := bmkQueryFirst(c, "limit"); ok {
		value, err := bmkCoerceIntQuery("limit", raw, 1, 200)
		if err != nil {
			return out, err
		}
		out.Limit = &value
	}
	if raw, ok := bmkQueryFirst(c, "cursor"); ok {
		if err := checkStringRange(raw, "cursor", 0, 4096, "", ""); err != nil {
			return out, err
		}
		out.Cursor = raw
	}
	if raw, ok := bmkQueryFirst(c, "q"); ok {
		q := strings.TrimSpace(raw)
		if err := checkStringRange(q, "q", 0, 100, "", ""); err != nil {
			return out, err
		}
		out.Q = q
	}
	return out, nil
}

func bmkParseListQuery(c *gin.Context) (bmkListInput, error) {
	page, err := bmkParsePageQuery(c)
	if err != nil {
		return bmkListInput{}, err
	}
	input := bmkListInput{
		Scope:    "all",
		Q:        page.Q,
		Page:     page.Page,
		PageSize: page.PageSize,
		Cursor:   page.Cursor,
	}
	if page.Limit != nil {
		input.PageSize = *page.Limit
	}
	if raw, ok := bmkQueryFirst(c, "scope"); ok {
		switch raw {
		case "all", "ungrouped", "group":
			input.Scope = raw
		default:
			return input, fieldError("scope", `无效选项：期望以下之一 "all"|"ungrouped"|"group"`)
		}
	}
	if raw, ok := bmkQueryFirst(c, "groupId"); ok {
		if !id.IsUlid(raw) {
			return input, fieldError("groupId", "ID 格式不正确")
		}
		value := raw
		input.GroupID = &value
	}
	return input, nil
}

func bmkParseSearchQuery(c *gin.Context) (string, int, error) {
	if err := bmkRejectDuplicateQuery(c); err != nil {
		return "", 0, err
	}
	rawQ, ok := bmkQueryFirst(c, "q")
	if !ok {
		return "", 0, invalidTypeError("q", "string", nil, false)
	}
	q := strings.TrimSpace(rawQ)
	if err := checkStringRange(q, "q", 1, 100, "", ""); err != nil {
		return "", 0, err
	}
	limit := 50
	if raw, ok := bmkQueryFirst(c, "limit"); ok {
		value, err := bmkCoerceIntQuery("limit", raw, 1, 200)
		if err != nil {
			return "", 0, err
		}
		limit = value
	}
	return q, limit, nil
}
