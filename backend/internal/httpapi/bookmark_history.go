package httpapi

import (
	"context"
	"database/sql"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

type bmkHistoryItem struct {
	BookmarkID string `json:"bookmarkId"`
	Title      string `json:"title"`
	URL        string `json:"url"`
	Icon       string `json:"icon"`
	OpenedAt   int64  `json:"openedAt"`
}

func (s *serverState) registerBmkHistoryRoutes(api *gin.RouterGroup) {
	search := api.Group("/search", s.session.requireAuth())
	search.GET("/bookmark-history", s.handleBmkHistoryList)
	search.POST("/bookmark-history", s.handleBmkHistoryRecord)
	search.DELETE("/bookmark-history", s.handleBmkHistoryClear)
}

func (s *serverState) bmkHistoryMax(ctx context.Context) int {
	_ = ctx
	if s.config == nil {
		return 100
	}
	limit := s.config.Get().Limits.Search.History
	if limit < 1 {
		limit = 1
	}
	return limit
}

func (s *serverState) handleBmkHistoryList(c *gin.Context) {
	if err := bmkRejectDuplicateQuery(c); err != nil {
		abortWithError(c, err)
		return
	}
	maxLimit := s.bmkHistoryMax(c.Request.Context())
	limit := 20
	if maxLimit < limit {
		limit = maxLimit
	}
	if raw, ok := bmkQueryFirst(c, "limit"); ok {
		value, err := bmkCoerceIntQuery("limit", raw, 1, maxLimit)
		if err != nil {
			abortWithError(c, err)
			return
		}
		limit = value
	}
	user := currentUserFrom(c)
	rows, err := s.db.SQL.QueryContext(c.Request.Context(),
		`SELECT b.id, b.title, b.url, b.icon, h.opened_at
		 FROM bookmark_history h
		 JOIN bookmark b ON b.id = h.bookmark_id AND b.user_id = h.user_id
		 WHERE h.user_id = ? AND b.deleted_at IS NULL
		 ORDER BY h.opened_at DESC, h.bookmark_id DESC
		 LIMIT ?`, user.ID, limit)
	if err != nil {
		abortWithError(c, err)
		return
	}
	defer rows.Close()
	items := make([]bmkHistoryItem, 0)
	for rows.Next() {
		var item bmkHistoryItem
		if err := rows.Scan(&item.BookmarkID, &item.Title, &item.URL, &item.Icon, &item.OpenedAt); err != nil {
			abortWithError(c, err)
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (s *serverState) handleBmkHistoryRecord(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	bookmarkID, _, err := zString(obj, "bookmarkId", true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if err := checkStringRange(bookmarkID, "bookmarkId", 1, 0, "", ""); err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	ctx := c.Request.Context()
	unlock := s.lockSearchUser(user.ID)
	defer unlock()
	bookmark, err := bmkBookmarkFindOwned(ctx, s.db.SQL, user.ID, bookmarkID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if bookmark == nil {
		abortWithError(c, apperr.NotFound("书签不存在"))
		return
	}
	now := timeutil.NowMs()
	retention := s.bmkHistoryMax(ctx)
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO bookmark_history (user_id, bookmark_id, opened_at)
			 VALUES (?, ?, ?)
			 ON CONFLICT (user_id, bookmark_id)
			 DO UPDATE SET opened_at = excluded.opened_at`,
			user.ID, bookmarkID, now); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx,
			`DELETE FROM bookmark_history
			 WHERE user_id = ?
			   AND bookmark_id NOT IN (
			     SELECT bookmark_id FROM bookmark_history
			     WHERE user_id = ?
			     ORDER BY opened_at DESC, bookmark_id DESC
			     LIMIT ?
			   )`, user.ID, user.ID, retention)
		return err
	})
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.pushToUser(user.ID, "search", map[string]any{
		"kind": "bookmark-history",
		"item": bmkHistoryItem{
			BookmarkID: bookmark.ID,
			Title:      bookmark.Title,
			URL:        bookmark.URL,
			Icon:       bookmark.Icon,
			OpenedAt:   now,
		},
	})
	c.Status(http.StatusNoContent)
}

func (s *serverState) handleBmkHistoryClear(c *gin.Context) {
	user := currentUserFrom(c)
	ctx := c.Request.Context()
	unlock := s.lockSearchUser(user.ID)
	defer unlock()
	if _, err := s.db.SQL.ExecContext(ctx, "DELETE FROM bookmark_history WHERE user_id = ?", user.ID); err != nil {
		abortWithError(c, err)
		return
	}
	s.pushToUser(user.ID, "search", map[string]any{"kind": "bookmark-history-cleared"})
	c.Status(http.StatusNoContent)
}
