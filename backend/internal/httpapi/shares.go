package httpapi

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

const (
	shareMaxExpireHoursSchema int64 = 24 * 3650
	shareTokenMaxSchema             = 128
	shareTargetMaxSchema            = 2048
)

var shareAllKinds = map[string]bool{
	"file": true, "dir": true, "note": true, "bookmark_group": true, "playlist": true, "notebook": true,
}

var shareCreateKinds = map[string]bool{
	"file": true, "note": true, "bookmark_group": true, "playlist": true, "notebook": true,
}

func (s *serverState) registerShareRoutes(api *gin.RouterGroup) {
	shares := api.Group("/shares", s.session.requireAuth())
	shares.GET("", s.handleShareList)
	shares.GET("/limits", s.handleShareLimits)
	shares.POST("", s.handleShareCreate)
	shares.DELETE("/batch", s.handleShareRevokeBatch)
	shares.PATCH("/:id", s.handleShareUpdate)
	shares.DELETE("/:id", s.handleShareRevoke)
}

func shareParseIDParam(c *gin.Context, field, value string) (string, error) {
	if !id.IsUlid(value) {
		return "", fieldError(field, "分享 ID 不正确")
	}
	return value, nil
}

func shareQueryIntField(obj map[string]any, field string, def int, min int, max *float64) (int, error) {
	value, present := obj[field]
	if !present {
		return def, nil
	}
	minBound := float64(min)
	parsed, err := noteParseCoercedNumber(field, value, true, &minBound, true, max)
	if err != nil {
		return 0, err
	}
	return int(parsed), nil
}

func shareQueryStringField(obj map[string]any, field string, max int) (string, bool, error) {
	value, present := obj[field]
	if !present {
		return "", false, nil
	}
	raw, ok := value.(string)
	if !ok {
		return "", true, invalidTypeError(field, "string", value, true)
	}
	if err := checkStringRange(raw, field, 0, max, "", ""); err != nil {
		return "", true, err
	}
	return raw, true, nil
}

func shareParseKindQuery(obj map[string]any) (string, bool, error) {
	value, present := obj["kind"]
	if !present {
		return "", false, nil
	}
	raw, ok := value.(string)
	if !ok {
		return "", true, invalidTypeError("kind", "string", value, true)
	}
	if !shareCreateKinds[raw] {
		return "", true, fieldError("kind", `无效选项：期望以下之一 "file"|"note"|"bookmark_group"|"playlist"|"notebook"`)
	}
	return raw, true, nil
}

func shareParseListQuery(c *gin.Context) (kinds []string, kindsPresent bool, page, pageSize int, cursorRaw string, err error) {
	obj := noteQueryObject(c)

	kind, kindPresent, kindErr := shareParseKindQuery(obj)
	if kindErr != nil {
		return nil, false, 0, 0, "", kindErr
	}

	var requestedKinds []string
	var requestedPresent bool
	if kindsRaw, present, kerr := shareQueryStringField(obj, "kinds", 200); kerr != nil {
		return nil, false, 0, 0, "", kerr
	} else if present && strings.TrimSpace(kindsRaw) != "" {
		requestedPresent = true
		for _, item := range strings.Split(kindsRaw, ",") {
			trimmed := strings.TrimSpace(item)
			if trimmed == "" {
				continue
			}
			if !shareAllKinds[trimmed] {
				return nil, false, 0, 0, "", apperr.BadRequest(fmt.Sprintf("分享类型不正确：%s", trimmed))
			}
			requestedKinds = append(requestedKinds, trimmed)
		}
		if requestedKinds == nil {
			requestedKinds = []string{}
		}
	}
	if requestedPresent {
		kinds = requestedKinds
		kindsPresent = true
	} else if kindPresent {
		if kind == "file" {
			kinds = []string{"file", "dir"}
		} else {
			kinds = []string{kind}
		}
		kindsPresent = true
	}

	maxPageSize := 100.0
	pageVal, perr := shareQueryIntField(obj, "page", 1, 1, nil)
	if perr != nil {
		return nil, false, 0, 0, "", perr
	}
	pageSizeVal, serr := shareQueryIntField(obj, "pageSize", 20, 1, &maxPageSize)
	if serr != nil {
		return nil, false, 0, 0, "", serr
	}
	if value, present := obj["limit"]; present {
		limitN, lerr := noteParseCoercedNumber("limit", value, true, func() *float64 { v := 1.0; return &v }(), true, &maxPageSize)
		if lerr != nil {
			return nil, false, 0, 0, "", lerr
		}
		pageSizeVal = int(limitN)
	}
	cursorValue, _, cerr := shareQueryStringField(obj, "cursor", 4096)
	if cerr != nil {
		return nil, false, 0, 0, "", cerr
	}

	return kinds, kindsPresent, pageVal, pageSizeVal, cursorValue, nil
}

func (s *serverState) handleShareList(c *gin.Context) {
	kinds, kindsPresent, page, pageSize, cursorRaw, err := shareParseListQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.shareList(c.Request.Context(), user.ID, kinds, kindsPresent, page, pageSize, cursorRaw)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleShareLimits(c *gin.Context) {
	user := currentUserFrom(c)
	options, err := s.shareOptions(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, options)
}

func shareParseExpiresField(obj map[string]any) (bool, *int64, error) {
	value, present := obj["expiresHours"]
	if !present {
		return false, nil, nil
	}
	if value == nil {
		return true, nil, nil
	}
	n, err := noteParseStrictNumber("expiresHours", value)
	if err != nil {
		return true, nil, err
	}
	minBound := 1.0
	maxBound := float64(shareMaxExpireHoursSchema)
	if err := noteValidateZodNumber("expiresHours", n, true, &minBound, true, &maxBound); err != nil {
		return true, nil, err
	}
	result := int64(n)
	return true, &result, nil
}

func shareParsePasswordField(obj map[string]any) (*string, error) {
	value, present := obj["password"]
	if !present {
		return nil, nil
	}
	raw, ok := value.(string)
	if !ok {
		return nil, invalidTypeError("password", "string", value, true)
	}
	if err := checkStringRange(raw, "password", 0, shareTokenMaxSchema, "", "密码过长"); err != nil {
		return nil, err
	}
	return &raw, nil
}

func parseShareCreateInput(c *gin.Context) (*shareCreateInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	kindRaw, _, err := zString(obj, "kind", true)
	if err != nil {
		return nil, err
	}
	if !shareCreateKinds[kindRaw] {
		return nil, fieldError("kind", `无效选项：期望以下之一 "file"|"note"|"bookmark_group"|"playlist"|"notebook"`)
	}
	targetRaw, _, err := zString(obj, "target", true)
	if err != nil {
		return nil, err
	}
	target := noteTrimSpace(targetRaw)
	if err := checkStringRange(target, "target", 1, shareTargetMaxSchema, "", ""); err != nil {
		return nil, err
	}
	_, expires, err := shareParseExpiresField(obj)
	if err != nil {
		return nil, err
	}
	password, err := shareParsePasswordField(obj)
	if err != nil {
		return nil, err
	}
	allowPrivate, _, err := zBool(obj, "allowPrivateTracks")
	if err != nil {
		return nil, err
	}
	passwordValue := ""
	if password != nil {
		passwordValue = *password
	}
	return &shareCreateInput{
		Kind: kindRaw, Target: target, ExpiresHours: expires,
		Password: passwordValue, AllowPrivateTracks: allowPrivate,
	}, nil
}

func parseShareUpdateInput(c *gin.Context) (*shareUpdateInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	input := &shareUpdateInput{}
	expiresPresent, expires, err := shareParseExpiresField(obj)
	if err != nil {
		return nil, err
	}
	input.ExpiresHoursPresent = expiresPresent
	input.ExpiresHours = expires
	password, err := shareParsePasswordField(obj)
	if err != nil {
		return nil, err
	}
	input.Password = password
	if allow, present, err := zBool(obj, "allowPrivateTracks"); err != nil {
		return nil, err
	} else if present {
		v := allow
		input.AllowPrivateTracks = &v
	}
	return input, nil
}

func (s *serverState) handleShareCreate(c *gin.Context) {
	input, err := parseShareCreateInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	view, err := s.shareCreate(c.Request.Context(), user.ID, input)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusCreated, view)
}

func parseShareBatchIDs(c *gin.Context, bulkLimit int) ([]string, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	value, present := obj["ids"]
	if !present {
		return nil, invalidTypeError("ids", "数组", nil, false)
	}
	arr, ok := value.([]any)
	if !ok {
		return nil, invalidTypeError("ids", "数组", value, true)
	}
	if len(arr) < 1 {
		return nil, fieldError("ids", "数值过小：期望 array >=1 项")
	}
	ids := make([]string, 0, len(arr))
	for i, item := range arr {
		field := fmt.Sprintf("ids.%d", i)
		raw, ok := item.(string)
		if !ok {
			return nil, invalidTypeError(field, "string", item, true)
		}
		if !id.IsUlid(raw) {
			return nil, fieldError(field, "分享 ID 不正确")
		}
		ids = append(ids, raw)
	}
	if bulkLimit <= 0 {
		bulkLimit = 5000
	}
	if len(ids) > bulkLimit {
		return nil, fieldError("ids", fmt.Sprintf("一次最多操作 %d 项", bulkLimit))
	}
	return ids, nil
}

func (s *serverState) handleShareRevokeBatch(c *gin.Context) {
	limit := 5000
	if s.config != nil {
		if v := s.config.Get().Limits.Bulk; v > 0 {
			limit = v
		}
	}
	ids, err := parseShareBatchIDs(c, limit)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	removed, err := s.shareRevokeMany(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"revoked": removed})
}

func (s *serverState) handleShareUpdate(c *gin.Context) {
	idValue, err := shareParseIDParam(c, "id", c.Param("id"))
	if err != nil {
		abortWithError(c, err)
		return
	}
	input, err := parseShareUpdateInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	view, err := s.shareUpdate(c.Request.Context(), user.ID, idValue, input)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

func (s *serverState) handleShareRevoke(c *gin.Context) {
	idValue, err := shareParseIDParam(c, "id", c.Param("id"))
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.shareRevoke(c.Request.Context(), user.ID, idValue); err != nil {
		abortWithError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
