package httpapi

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

type searchEngineInput struct {
	Name   string
	Letter *string
	Color  *string
	URL    string
	Icon   *string
}

type searchEngineUpdateInput struct {
	Name              *string
	Letter            *string
	Color             *string
	URL               *string
	Icon              *string
	ExpectedUpdatedAt int64
}

type searchHistoryInput struct {
	Query    string
	EngineID *string
	Kind     string
}

func (s *serverState) registerSearchRoutes(api *gin.RouterGroup) {
	search := api.Group("/search", s.session.requireAuth())

	iconLimiter := newMemoryRateLimiter(func() rateLimitConfig {
		limit := 20
		if s.config != nil {
			limit = s.config.Get().RateLimits.SearchIconPerMinute
		}
		return rateLimitConfig{
			limit:    limit,
			windowMs: 60_000,
			detail:   fmt.Sprintf("操作搜索引擎图标每分钟最多 %d 次", limit),
		}
	}, bmkUserOrIPKey, false)

	search.GET("/engines", s.handleSearchEngines)
	search.POST("/engines", s.handleSearchCreateEngine)
	search.PATCH("/engines/:id", s.handleSearchUpdateEngine)
	search.DELETE("/engines/:id", s.handleSearchDeleteEngine)
	search.PUT("/current-engine", s.handleSearchSetCurrentEngine)

	search.POST("/icons", iconLimiter.Middleware(), s.handleSearchUploadIcon)
	search.POST("/icons/fetch", iconLimiter.Middleware(), s.handleSearchFetchIcon)
	search.GET("/icons/:file", s.handleSearchServeIcon)

	search.GET("/history", s.handleSearchHistoryList)
	search.POST("/history", s.handleSearchHistoryRecord)
	search.DELETE("/history", s.handleSearchHistoryClear)
}

/* --------------------------------- 校验解析 -------------------------------- */

func searchParseEngineInput(c *gin.Context) (searchEngineInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return searchEngineInput{}, err
	}
	var input searchEngineInput

	nameRaw, _, err := zString(obj, "name", true)
	if err != nil {
		return input, err
	}
	name := strings.TrimSpace(nameRaw)
	if err := checkStringRange(name, "name", 1, 40, "请输入名称", "名称过长"); err != nil {
		return input, err
	}
	input.Name = name

	if raw, present, err := zString(obj, "letter", false); err != nil {
		return input, err
	} else if present {
		letter := strings.TrimSpace(raw)
		if err := checkStringRange(letter, "letter", 0, 3, "", ""); err != nil {
			return input, err
		}
		input.Letter = &letter
	}

	if raw, present, err := zString(obj, "color", false); err != nil {
		return input, err
	} else if present {
		if !searchColorPattern.MatchString(raw) {
			return input, fieldError("color", "颜色格式不正确")
		}
		color := raw
		input.Color = &color
	}

	urlRaw, _, err := zString(obj, "url", true)
	if err != nil {
		return input, err
	}
	urlValue := strings.TrimSpace(urlRaw)
	if err := checkStringRange(urlValue, "url", 1, 2048, "请输入搜索地址", "地址过长"); err != nil {
		return input, err
	}
	input.URL = urlValue

	if raw, present, err := zString(obj, "icon", false); err != nil {
		return input, err
	} else if present {
		if err := checkStringRange(raw, "icon", 0, 80, "", ""); err != nil {
			return input, err
		}
		icon := raw
		input.Icon = &icon
	}
	return input, nil
}

func searchParseEngineUpdateInput(c *gin.Context) (searchEngineUpdateInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return searchEngineUpdateInput{}, err
	}
	var input searchEngineUpdateInput
	hasAny := false

	if raw, present, err := zString(obj, "name", false); err != nil {
		return input, err
	} else if present {
		hasAny = true
		name := strings.TrimSpace(raw)
		if err := checkStringRange(name, "name", 1, 40, "请输入名称", "名称过长"); err != nil {
			return input, err
		}
		input.Name = &name
	}

	if raw, present, err := zString(obj, "letter", false); err != nil {
		return input, err
	} else if present {
		hasAny = true
		letter := strings.TrimSpace(raw)
		if err := checkStringRange(letter, "letter", 0, 3, "", ""); err != nil {
			return input, err
		}
		input.Letter = &letter
	}

	if raw, present, err := zString(obj, "color", false); err != nil {
		return input, err
	} else if present {
		hasAny = true
		if !searchColorPattern.MatchString(raw) {
			return input, fieldError("color", "颜色格式不正确")
		}
		color := raw
		input.Color = &color
	}

	if raw, present, err := zString(obj, "url", false); err != nil {
		return input, err
	} else if present {
		hasAny = true
		urlValue := strings.TrimSpace(raw)
		if err := checkStringRange(urlValue, "url", 1, 2048, "请输入搜索地址", "地址过长"); err != nil {
			return input, err
		}
		input.URL = &urlValue
	}

	if raw, present, err := zString(obj, "icon", false); err != nil {
		return input, err
	} else if present {
		hasAny = true
		if err := checkStringRange(raw, "icon", 0, 80, "", ""); err != nil {
			return input, err
		}
		icon := raw
		input.Icon = &icon
	}

	if value, present := obj["expectedUpdatedAt"]; present && value != nil {
		switch number := value.(type) {
		case json.Number:
			parsed, err := strconv.ParseInt(number.String(), 10, 64)
			if err != nil || parsed < 0 {
				return input, fieldError("expectedUpdatedAt", "版本号格式不正确")
			}
			input.ExpectedUpdatedAt = parsed
		case float64:
			if number < 0 || number != math.Trunc(number) || number > math.MaxInt64 {
				return input, fieldError("expectedUpdatedAt", "版本号格式不正确")
			}
			input.ExpectedUpdatedAt = int64(number)
		default:
			return input, fieldError("expectedUpdatedAt", "版本号格式不正确")
		}
	}

	if !hasAny && input.ExpectedUpdatedAt == 0 {
		return input, fieldError("", "至少提供一个字段")
	}
	return input, nil
}

func searchParseHistoryInput(c *gin.Context) (searchHistoryInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return searchHistoryInput{}, err
	}
	input := searchHistoryInput{Kind: "search"}

	queryRaw, _, err := zString(obj, "query", true)
	if err != nil {
		return input, err
	}
	query := strings.TrimSpace(queryRaw)
	if err := checkStringRange(query, "query", 1, 2048, "请输入关键词", "关键词过长"); err != nil {
		return input, err
	}
	input.Query = query

	if value, present := obj["engineId"]; present && value != nil {
		str, ok := value.(string)
		if !ok {
			return input, invalidTypeError("engineId", "string", value, true)
		}
		if !id.IsUlid(str) {
			return input, fieldError("engineId", "ID 格式不正确")
		}
		engineID := str
		input.EngineID = &engineID
	}

	if value, present := obj["kind"]; present {
		kind, ok := value.(string)
		if !ok || (kind != "search" && kind != "url") {
			return input, fieldError("kind", `无效选项：期望以下之一 "search"|"url"`)
		}
		input.Kind = kind
	}

	if input.Kind != "url" && jsLength(input.Query) > 200 {
		return input, fieldError("query", "关键词过长")
	}
	return input, nil
}

func searchParseIconFetchInput(c *gin.Context) (string, error) {
	obj, err := readObject(c)
	if err != nil {
		return "", err
	}
	raw, _, err := zString(obj, "url", true)
	if err != nil {
		return "", err
	}
	urlValue := strings.TrimSpace(raw)
	if err := checkStringRange(urlValue, "url", 1, 2048, "", ""); err != nil {
		return "", err
	}
	return urlValue, nil
}

/* --------------------------------- 路由处理器 ------------------------------- */

func (s *serverState) handleSearchEngines(c *gin.Context) {
	user := currentUserFrom(c)
	resp, err := s.searchEngines(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, resp)
}

func (s *serverState) handleSearchCreateEngine(c *gin.Context) {
	input, err := searchParseEngineInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	engine, err := s.searchCreateEngine(c.Request.Context(), user.ID, input)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusCreated, engine)
}

func (s *serverState) handleSearchUpdateEngine(c *gin.Context) {
	engineID, err := bmkParseIDParam("id", c.Param("id"))
	if err != nil {
		abortWithError(c, err)
		return
	}
	input, err := searchParseEngineUpdateInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	engine, err := s.searchUpdateEngine(c.Request.Context(), user.ID, engineID, input, input.ExpectedUpdatedAt)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, engine)
}

func (s *serverState) handleSearchDeleteEngine(c *gin.Context) {
	engineID, err := bmkParseIDParam("id", c.Param("id"))
	if err != nil {
		abortWithError(c, err)
		return
	}
	expectedUpdatedAt := int64(0)
	if c.Request != nil {
		if raw := c.Query("expectedUpdatedAt"); raw != "" {
			value, convErr := bmkCoerceIntQuery("expectedUpdatedAt", raw, 0, 0)
			if convErr != nil {
				abortWithError(c, convErr)
				return
			}
			expectedUpdatedAt = int64(value)
		}
	}
	user := currentUserFrom(c)
	if err := s.searchDeleteEngine(c.Request.Context(), user.ID, engineID, expectedUpdatedAt); err != nil {
		abortWithError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *serverState) handleSearchSetCurrentEngine(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	engineID, _, err := zString(obj, "engineId", true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if !id.IsUlid(engineID) {
		abortWithError(c, fieldError("engineId", "ID 格式不正确"))
		return
	}
	user := currentUserFrom(c)
	if err := s.searchSetCurrentEngine(c.Request.Context(), user.ID, engineID); err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"engineId": engineID})
}

func (s *serverState) handleSearchUploadIcon(c *gin.Context) {
	input, err := bmkParseIconUploadInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	buffer, err := bmkDecodeBase64(input.Data)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	file, err := s.searchUploadIcon(c.Request.Context(), user.ID, buffer, input.Mime)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"file": file})
}

func (s *serverState) handleSearchFetchIcon(c *gin.Context) {
	urlValue, err := searchParseIconFetchInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	file, preview, err := s.searchFetchIcon(c.Request.Context(), user.ID, urlValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"file": file, "preview": preview})
}

func (s *serverState) handleSearchServeIcon(c *gin.Context) {
	file := c.Param("file")
	if !library.IsBlobHash(file) {
		abortWithError(c, fieldError("file", "图标名称不合法"))
		return
	}
	user := currentUserFrom(c)
	ctx := c.Request.Context()
	exists, err := searchEngineExistsIconForUser(ctx, s.db.SQL, user.ID, file)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if !exists {
		abortWithError(c, apperr.NotFound("图标不存在"))
		return
	}
	data, err := os.ReadFile(s.paths.BlobPath(file))
	if err != nil {
		abortWithError(c, apperr.NotFound("图标不存在"))
		return
	}
	mime := s.lib.BlobMime(ctx, file)
	if mime == "" {
		mime = "image/png"
	}
	c.Header("Cache-Control", "private, max-age=31536000, immutable")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	c.Data(http.StatusOK, mime, data)
}

func (s *serverState) handleSearchHistoryList(c *gin.Context) {
	if err := bmkRejectDuplicateQuery(c); err != nil {
		abortWithError(c, err)
		return
	}
	maxLimit := s.searchLimits().History
	if maxLimit < 1 {
		maxLimit = 1
	}
	limit := 50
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
	items, err := s.searchHistory(c.Request.Context(), user.ID, limit)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (s *serverState) handleSearchHistoryRecord(c *gin.Context) {
	input, err := searchParseHistoryInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	item, err := s.searchRecordHistory(c.Request.Context(), user.ID, input)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if item == nil {
		abortWithError(c, apperr.BadRequest("请先在搜索引擎管理里添加一个引擎"))
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *serverState) handleSearchHistoryClear(c *gin.Context) {
	user := currentUserFrom(c)
	if err := s.searchClearHistory(c.Request.Context(), user.ID); err != nil {
		abortWithError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
