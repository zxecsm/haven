package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

type clipboardPublic struct {
	Text      string `json:"text"`
	Source    string `json:"source"`
	UpdatedAt int64  `json:"updatedAt"`
}

type clipboardPushPayload struct {
	Text       string `json:"text"`
	Source     string `json:"source"`
	UpdatedAt  int64  `json:"updatedAt"`
	FromConnID string `json:"fromConnId"`
}

type clipboardInput struct {
	Text         string
	Source       string
	ClientConnID string
}

func clipboardMaxMb(s *serverState) int {
	if s != nil && s.config != nil {
		if v := s.config.Get().Limits.Clipboard.MaxMb; v > 0 {
			return v
		}
	}
	return 2
}

func clipboardParseInput(c *gin.Context) (*clipboardInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	text, _, err := zString(obj, "text", true)
	if err != nil {
		return nil, err
	}
	sourceRaw, hasSource, err := zString(obj, "source", false)
	if err != nil {
		return nil, err
	}
	source := ""
	if hasSource {
		source = strings.TrimSpace(sourceRaw)
	}
	if err := checkStringRange(source, "source", 0, 80, "", ""); err != nil {
		return nil, err
	}
	connRaw, hasConn, err := zString(obj, "clientConnId", false)
	if err != nil {
		return nil, err
	}
	clientConnID := ""
	if hasConn {
		clientConnID = strings.TrimSpace(connRaw)
	}
	if err := checkStringRange(clientConnID, "clientConnId", 0, 64, "", ""); err != nil {
		return nil, err
	}
	return &clipboardInput{Text: text, Source: source, ClientConnID: clientConnID}, nil
}

func (s *serverState) clipboardGet(ctx context.Context, userID string) (*clipboardPublic, error) {
	if s == nil || s.db == nil || s.db.SQL == nil {
		return nil, errors.New("database unavailable")
	}
	var out clipboardPublic
	err := s.db.SQL.QueryRowContext(ctx,
		"SELECT text, source, updated_at FROM clipboard WHERE user_id = ?", userID,
	).Scan(&out.Text, &out.Source, &out.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return &clipboardPublic{}, nil
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *serverState) clipboardSave(ctx context.Context, userID string, input *clipboardInput) (*clipboardPublic, error) {
	if s == nil || s.db == nil || s.db.SQL == nil {
		return nil, errors.New("database unavailable")
	}
	if input.Text == "" {
		return nil, apperr.BadRequestCode("剪贴板内容为空", "CLIPBOARD_EMPTY")
	}
	maxMb := clipboardMaxMb(s)
	if len([]byte(input.Text)) > maxMb*1024*1024 {
		return nil, apperr.New(
			"CLIPBOARD_TOO_LARGE",
			"剪贴板内容过大",
			http.StatusRequestEntityTooLarge,
			fmt.Sprintf("剪贴板内容不能超过 %dMB", maxMb),
		)
	}
	now := timeutil.NowMs()
	if _, err := s.db.SQL.ExecContext(ctx, `
		INSERT INTO clipboard (user_id, text, source, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT (user_id) DO UPDATE SET
			text = excluded.text,
			source = excluded.source,
			updated_at = excluded.updated_at`,
		userID, input.Text, input.Source, now,
	); err != nil {
		return nil, err
	}
	out := &clipboardPublic{Text: input.Text, Source: input.Source, UpdatedAt: now}
	// Note: stage 1 Deps has no websocket connection verification / excludeConnId callback.
	// Until the realtime hub is wired, fromConnId is kept empty (only verified own
	// connections may be echoed back, matching the old server's security invariant).
	payload := clipboardPushPayload{
		Text:       out.Text,
		Source:     out.Source,
		UpdatedAt:  out.UpdatedAt,
		FromConnID: "",
	}
	s.pushToUser(userID, "clipboard", payload)
	return out, nil
}

func (s *serverState) handleClipboardGet(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	result, err := s.clipboardGet(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleClipboardPost(c *gin.Context) {
	user := currentUserFrom(c)
	if user == nil {
		abortWithError(c, apperr.Unauthorized(""))
		return
	}
	input, err := clipboardParseInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	result, err := s.clipboardSave(c.Request.Context(), user.ID, input)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) registerClipboardRoutes(api *gin.RouterGroup) {
	clipboard := api.Group("/clipboard", s.session.requireAuth())
	clipboard.GET("", s.handleClipboardGet)
	clipboard.POST("", s.handleClipboardPost)
}
