package httpapi

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

var (
	fileActiveSizeMu sync.Mutex
	fileActiveSize   = map[string]int{}
)

const fileMaxSizeRequestsPerUser = 2

func (s *serverState) fileBulkLimit() int {
	if s.config == nil {
		return 5000
	}
	limit := s.config.Get().Limits.Bulk
	if limit <= 0 {
		return 5000
	}
	return limit
}

/* --------------------------------- 参数校验 --------------------------------- */

func fileQueryStringRequired(c *gin.Context, field string, max int) (string, error) {
	raw, ok := c.GetQuery(field)
	if !ok {
		return "", invalidTypeError(field, "string", nil, false)
	}
	if err := checkStringRange(raw, field, 1, max, "", ""); err != nil {
		return "", err
	}
	return raw, nil
}

func fileQueryStringDefault(c *gin.Context, field string, def string, max int) (string, error) {
	raw, ok := c.GetQuery(field)
	if !ok {
		return def, nil
	}
	if err := checkStringRange(raw, field, 0, max, "", ""); err != nil {
		return "", err
	}
	return raw, nil
}

func fileQueryOptionalString(c *gin.Context, field string, max int) (*string, error) {
	raw, ok := c.GetQuery(field)
	if !ok {
		return nil, nil
	}
	if err := checkStringRange(raw, field, 0, max, "", ""); err != nil {
		return nil, err
	}
	return &raw, nil
}

func fileParseQueryIntRaw(raw, field string, min, max int) (int, error) {
	trimmed := strings.TrimSpace(raw)
	var value int
	if trimmed == "" {
		value = 0
	} else {
		parsed, err := strconv.ParseFloat(trimmed, 64)
		if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
			return 0, fieldError(field, fmt.Sprintf("无效输入：期望数字，实际接收 %q", raw))
		}
		if math.Trunc(parsed) != parsed {
			return 0, fieldError(field, "无效输入：期望整数")
		}
		value = int(parsed)
	}
	if value < min {
		return 0, fieldError(field, fmt.Sprintf("数值过小：期望 number >=%d", min))
	}
	if max > 0 && value > max {
		return 0, fieldError(field, fmt.Sprintf("数值过大：期望 number <=%d", max))
	}
	return value, nil
}

func fileQueryIntDefault(c *gin.Context, field string, def, min, max int) (int, error) {
	raw, ok := c.GetQuery(field)
	if !ok {
		return def, nil
	}
	return fileParseQueryIntRaw(raw, field, min, max)
}

func fileQueryOptionalInt(c *gin.Context, field string, min, max int) (*int, error) {
	raw, ok := c.GetQuery(field)
	if !ok {
		return nil, nil
	}
	value, err := fileParseQueryIntRaw(raw, field, min, max)
	if err != nil {
		return nil, err
	}
	return &value, nil
}

func fileQueryEnum(c *gin.Context, field string, allowed []string, def string) (string, error) {
	raw, ok := c.GetQuery(field)
	if !ok {
		return def, nil
	}
	for _, item := range allowed {
		if raw == item {
			return raw, nil
		}
	}
	quoted := make([]string, len(allowed))
	for i, item := range allowed {
		quoted[i] = `"` + item + `"`
	}
	return "", fieldError(field, "无效选项：期望以下之一 "+strings.Join(quoted, "|"))
}

func fileBodyStringDefault(obj map[string]any, field, def string, max int) (string, error) {
	raw, present, err := zString(obj, field, false)
	if err != nil {
		return "", err
	}
	if !present {
		return def, nil
	}
	if err := checkStringRange(raw, field, 0, max, "", ""); err != nil {
		return "", err
	}
	return raw, nil
}

func fileBodyStringRequired(obj map[string]any, field string, min, max int, trim bool) (string, error) {
	raw, _, err := zString(obj, field, true)
	if err != nil {
		return "", err
	}
	if trim {
		raw = strings.TrimSpace(raw)
	}
	if err := checkStringRange(raw, field, min, max, "", ""); err != nil {
		return "", err
	}
	return raw, nil
}

func fileBodyOptionalString(obj map[string]any, field string, max int, trim bool) (*string, error) {
	raw, present, err := zString(obj, field, false)
	if err != nil {
		return nil, err
	}
	if !present {
		return nil, nil
	}
	if trim {
		raw = strings.TrimSpace(raw)
	}
	if err := checkStringRange(raw, field, 0, max, "", ""); err != nil {
		return nil, err
	}
	return &raw, nil
}

func fileBodyArray(obj map[string]any, field string, minItems, maxItemLen, bulkLimit int) ([]string, error) {
	value, present := obj[field]
	if !present {
		return nil, invalidTypeError(field, "数组", nil, false)
	}
	arr, ok := value.([]any)
	if !ok {
		return nil, invalidTypeError(field, "数组", value, true)
	}
	if len(arr) < minItems {
		return nil, fieldError(field, fmt.Sprintf("数值过小：期望 array >=%d 项", minItems))
	}
	out := make([]string, 0, len(arr))
	for i, item := range arr {
		itemField := fmt.Sprintf("%s.%d", field, i)
		str, ok := item.(string)
		if !ok {
			return nil, invalidTypeError(itemField, "string", item, true)
		}
		if err := checkStringRange(str, itemField, 1, maxItemLen, "", ""); err != nil {
			return nil, err
		}
		out = append(out, str)
	}
	if bulkLimit <= 0 {
		bulkLimit = 5000
	}
	if len(out) > bulkLimit {
		return nil, fieldError(field, fmt.Sprintf("一次最多操作 %d 项", bulkLimit))
	}
	return out, nil
}

func fileBodyIDArray(obj map[string]any, field string, length, bulkLimit int) ([]string, error) {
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
	out := make([]string, 0, len(arr))
	for i, item := range arr {
		itemField := fmt.Sprintf("%s.%d", field, i)
		str, ok := item.(string)
		if !ok {
			return nil, invalidTypeError(itemField, "string", item, true)
		}
		if length > 0 && jsLength(str) != length {
			return nil, fieldError(itemField, fmt.Sprintf("字符串长度不正确：期望 %d 字符", length))
		}
		out = append(out, str)
	}
	if bulkLimit <= 0 {
		bulkLimit = 5000
	}
	if len(out) > bulkLimit {
		return nil, fieldError(field, fmt.Sprintf("一次最多操作 %d 项", bulkLimit))
	}
	return out, nil
}

func fileJSONIntValue(value any) (int64, bool, bool) {
	// 返回值：整数值、是否数字、是否成功转换
	switch v := value.(type) {
	case json.Number:
		raw := v.String()
		if strings.ContainsAny(raw, ".eE") {
			parsed, err := strconv.ParseFloat(raw, 64)
			if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) || math.Trunc(parsed) != parsed {
				return 0, true, false
			}
			return int64(parsed), true, true
		}
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return 0, true, false
		}
		return parsed, true, true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v {
			return 0, true, false
		}
		return int64(v), true, true
	case float32:
		f := float64(v)
		if math.Trunc(f) != f {
			return 0, true, false
		}
		return int64(f), true, true
	case int:
		return int64(v), true, true
	case int64:
		return v, true, true
	case int32:
		return int64(v), true, true
	default:
		return 0, false, false
	}
}

func fileBodyIntValue(obj map[string]any, field string, min, max int64, required bool, def int64) (int64, error) {
	value, present := obj[field]
	if !present {
		if required {
			return 0, invalidTypeError(field, "数字", nil, false)
		}
		return def, nil
	}
	parsed, isNumber, ok := fileJSONIntValue(value)
	if !isNumber {
		return 0, invalidTypeError(field, "数字", value, true)
	}
	if !ok {
		return 0, fieldError(field, "无效输入：期望整数")
	}
	if parsed < min {
		return 0, fieldError(field, fmt.Sprintf("数值过小：期望 number >=%d", min))
	}
	if max >= 0 && parsed > max {
		return 0, fieldError(field, fmt.Sprintf("数值过大：期望 number <=%d", max))
	}
	return parsed, nil
}

func fileBodyBoolDefault(obj map[string]any, field string, def bool) (bool, error) {
	value, present, err := zBool(obj, field)
	if err != nil {
		return false, err
	}
	if !present {
		return def, nil
	}
	return value, nil
}

func fileBodyConflict(obj map[string]any, def string) (string, error) {
	raw, present, err := zString(obj, "conflict", false)
	if err != nil {
		return "", err
	}
	if !present {
		return def, nil
	}
	switch raw {
	case "error", "overwrite", "rename":
		return raw, nil
	default:
		return "", fieldError("conflict", `无效选项：期望以下之一 "error"|"overwrite"|"rename"`)
	}
}

func fileQueryRequiredPath(c *gin.Context, field string) (string, error) {
	return fileQueryStringRequired(c, field, 1024)
}

/* --------------------------------- 路由注册 --------------------------------- */

func (s *serverState) registerFileRoutes(api *gin.RouterGroup) {
	files := api.Group("/files", s.session.requireAuth())

	files.GET("/list", s.handleFileList)
	files.POST("/exists", s.handleFileExists)
	files.GET("/tree", s.handleFileTree)
	files.GET("/complete", s.handleFileComplete)
	files.GET("/stat", s.handleFileStat)
	files.POST("/search/scan", s.handleFileSearchScan)
	files.GET("/search/page", s.handleFileSearchPage)

	files.GET("/text", s.handleFileReadText)
	files.PUT("/text", s.handleFileWriteText)
	files.POST("/dir", s.handleFileCreateDir)
	files.POST("/file", s.handleFileCreateFile)
	files.PATCH("/rename", s.handleFileRename)

	files.POST("/move", s.handleFileMove)
	files.POST("/copy", s.handleFileCopy)

	files.GET("/size", s.handleFileSizeSync)
	files.POST("/size", s.handleFileSizeTask)
	files.POST("/mode", s.handleFileMode)
	files.POST("/chown", s.handleFileChown)

	files.POST("/trash", s.handleFileTrash)
	files.DELETE("", s.handleFileRemove)
	files.DELETE("/", s.handleFileRemove)
	files.GET("/trash/count", s.handleFileTrashCount)
	files.GET("/trash", s.handleFileTrashList)
	files.POST("/trash/restore", s.handleFileRestore)
	files.POST("/trash/restore-batch", s.handleFileRestoreBatch)
	files.POST("/trash/purge", s.handleFilePurgeBatch)
	files.DELETE("/trash/:id", s.handleFilePurgeOne)
	files.DELETE("/trash", s.handleFileEmptyTrash)

	files.POST("/zip", s.handleFileZip)
	files.POST("/unzip", s.handleFileUnzip)
	files.POST("/offline", s.handleFileOffline)
	files.POST("/import-media", s.handleFileImportMedia)

	files.GET("/favorites", s.handleFileFavorites)
	files.POST("/favorites", s.handleFileFavoriteToggle)
	files.POST("/favorites/batch/delete", s.handleFileFavoritesBatchDelete)
	files.DELETE("/favorites", s.handleFileFavoritesClear)

	files.GET("/history", s.handleFileHistory)
	files.POST("/history", s.handleFileHistoryRecord)
	files.POST("/history/batch/delete", s.handleFileHistoryBatchDelete)
	files.DELETE("/history", s.handleFileHistoryClear)

	files.GET("/draft", s.handleFileDraftGet)
	files.PUT("/draft", s.handleFileDraftPut)
	files.DELETE("/draft", s.handleFileDraftDelete)

	files.GET("/revisions", s.handleFileRevisions)
	files.DELETE("/revisions", s.handleFileRevisionsClear)
	files.POST("/revisions/cleanup", s.handleFileRevisionsCleanup)
	files.GET("/revisions/:id", s.handleFileRevisionGet)

	files.GET("/thumb", s.handleFileThumb)
	files.HEAD("/thumb", s.handleFileThumb)
	files.GET("/download", s.handleFileDownload)
	files.HEAD("/download", s.handleFileDownload)
	files.GET("/raw", s.handleFileRaw)
	files.HEAD("/raw", s.handleFileRaw)
}

/* --------------------------------- 处理器 --------------------------------- */

func (s *serverState) handleFileList(c *gin.Context) {
	user := currentUserFrom(c)
	pathValue, err := fileQueryStringDefault(c, "path", "/", 1024)
	if err != nil {
		abortWithError(c, err)
		return
	}
	page, err := fileQueryIntDefault(c, "page", 1, 1, 0)
	if err != nil {
		abortWithError(c, err)
		return
	}
	pageSize, err := fileQueryIntDefault(c, "pageSize", 100, 1, 200)
	if err != nil {
		abortWithError(c, err)
		return
	}
	limit, err := fileQueryOptionalInt(c, "limit", 1, 200)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if limit != nil {
		pageSize = *limit
	}
	cursorValue, err := fileQueryOptionalString(c, "cursor", 4096)
	if err != nil {
		abortWithError(c, err)
		return
	}
	sortKey, err := fileQueryEnum(c, "sort", []string{"name", "size", "mtime", "ctime"}, "name")
	if err != nil {
		abortWithError(c, err)
		return
	}
	dirValue, err := fileQueryEnum(c, "dir", []string{"asc", "desc"}, "asc")
	if err != nil {
		abortWithError(c, err)
		return
	}
	qRaw, err := fileQueryStringDefault(c, "q", "", 200)
	if err != nil {
		abortWithError(c, err)
		return
	}
	showHiddenInt, err := fileQueryIntDefault(c, "showHidden", 0, 0, 1)
	if err != nil {
		abortWithError(c, err)
		return
	}
	cursorStr := ""
	if cursorValue != nil {
		cursorStr = *cursorValue
	}
	result, err := s.fileList(c.Request.Context(), user.ID, pathValue, fileListOptions{
		Page: page, PageSize: pageSize, Sort: sortKey, Dir: dirValue,
		Q: strings.TrimSpace(qRaw), ShowHidden: showHiddenInt == 1, Cursor: cursorStr,
	})
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleFileExists(c *gin.Context) {
	user := currentUserFrom(c)
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	pathValue, err := fileBodyStringDefault(obj, "path", "/", 1024)
	if err != nil {
		abortWithError(c, err)
		return
	}
	names, err := fileBodyArray(obj, "names", 1, 255, s.fileBulkLimit())
	if err != nil {
		abortWithError(c, err)
		return
	}
	existing, err := s.fileExistingNames(c.Request.Context(), user.ID, pathValue, names)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"existing": existing})
}

func (s *serverState) handleFileTree(c *gin.Context) {
	user := currentUserFrom(c)
	pathValue, err := fileQueryStringDefault(c, "path", "/", 1024)
	if err != nil {
		abortWithError(c, err)
		return
	}
	includeFilesInt, err := fileQueryIntDefault(c, "includeFiles", 0, 0, 1)
	if err != nil {
		abortWithError(c, err)
		return
	}
	limit, err := fileQueryOptionalInt(c, "limit", 1, 500)
	if err != nil {
		abortWithError(c, err)
		return
	}
	cursorValue, err := fileQueryOptionalString(c, "cursor", 4096)
	if err != nil {
		abortWithError(c, err)
		return
	}
	cursorStr := ""
	if cursorValue != nil {
		cursorStr = *cursorValue
	}
	result, err := s.fileTree(c.Request.Context(), user.ID, pathValue, includeFilesInt == 1, limit, cursorStr)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleFileComplete(c *gin.Context) {
	user := currentUserFrom(c)
	pathValue, err := fileQueryStringDefault(c, "path", "/", 1024)
	if err != nil {
		abortWithError(c, err)
		return
	}
	items, err := s.fileComplete(c.Request.Context(), user.ID, pathValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if items == nil {
		items = []fileCompleteItem{}
	}
	c.JSON(http.StatusOK, map[string]any{"items": items})
}

func (s *serverState) handleFileStat(c *gin.Context) {
	user := currentUserFrom(c)
	pathValue, err := fileQueryRequiredPath(c, "path")
	if err != nil {
		abortWithError(c, err)
		return
	}
	entry, err := s.fileStatEntry(c.Request.Context(), user.ID, pathValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, entry)
}

func (s *serverState) handleFileSearchScan(c *gin.Context) {
	user := currentUserFrom(c)
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	pathValue, err := fileBodyStringDefault(obj, "path", "/", 1024)
	if err != nil {
		abortWithError(c, err)
		return
	}
	deep, err := fileBodyBoolDefault(obj, "deep", true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	force, err := fileBodyBoolDefault(obj, "force", false)
	if err != nil {
		abortWithError(c, err)
		return
	}
	result, err := s.fileStartSearchScan(c.Request.Context(), user.ID, pathValue, deep, force)
	if err != nil {
		abortWithError(c, err)
		return
	}
	status := http.StatusOK
	if result.Task != nil {
		status = http.StatusAccepted
	}
	c.JSON(status, result)
}

func (s *serverState) handleFileSearchPage(c *gin.Context) {
	user := currentUserFrom(c)
	snapshotID, err := fileQueryStringRequired(c, "snapshotId", 64)
	if err != nil {
		abortWithError(c, err)
		return
	}
	qRaw, err := fileQueryStringRequired(c, "q", 200)
	if err != nil {
		abortWithError(c, err)
		return
	}
	qRaw = strings.TrimSpace(qRaw)
	if err := checkStringRange(qRaw, "q", 1, 200, "", ""); err != nil {
		abortWithError(c, err)
		return
	}
	offset, err := fileQueryIntDefault(c, "offset", 0, 0, 0)
	if err != nil {
		abortWithError(c, err)
		return
	}
	limit, err := fileQueryIntDefault(c, "limit", 100, 1, 500)
	if err != nil {
		abortWithError(c, err)
		return
	}
	sortKey, err := fileQueryEnum(c, "sort", []string{"name", "size", "mtime", "ctime", "relevance"}, "name")
	if err != nil {
		abortWithError(c, err)
		return
	}
	dirValue, err := fileQueryEnum(c, "dir", []string{"asc", "desc"}, "asc")
	if err != nil {
		abortWithError(c, err)
		return
	}
	showHiddenInt, err := fileQueryIntDefault(c, "showHidden", 0, 0, 1)
	if err != nil {
		abortWithError(c, err)
		return
	}
	result, err := s.fileQuerySearchSnapshot(c.Request.Context(), user.ID, snapshotID, fileSearchOptions{
		Q: qRaw, Offset: offset, Limit: limit, Sort: sortKey, Dir: dirValue,
		ShowHidden: showHiddenInt == 1,
	})
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleFileReadText(c *gin.Context) {
	user := currentUserFrom(c)
	pathValue, err := fileQueryRequiredPath(c, "path")
	if err != nil {
		abortWithError(c, err)
		return
	}
	result, err := s.fileReadText(c.Request.Context(), user.ID, pathValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleFileWriteText(c *gin.Context) {
	user := currentUserFrom(c)
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	pathValue, err := fileBodyStringRequired(obj, "path", 1, 1024, false)
	if err != nil {
		abortWithError(c, err)
		return
	}
	content, _, err := zString(obj, "content", true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if err := checkStringRange(content, "content", 0, 100*1024*1024, "", ""); err != nil {
		abortWithError(c, err)
		return
	}
	result, err := s.fileWriteText(c.Request.Context(), user.ID, pathValue, content)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleFileCreateDir(c *gin.Context) {
	user := currentUserFrom(c)
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	pathValue, err := fileBodyStringDefault(obj, "path", "/", 1024)
	if err != nil {
		abortWithError(c, err)
		return
	}
	name, err := fileBodyStringRequired(obj, "name", 1, 255, true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	entry, err := s.fileCreateDir(c.Request.Context(), user.ID, pathValue, name, true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusCreated, entry)
}

func (s *serverState) handleFileCreateFile(c *gin.Context) {
	user := currentUserFrom(c)
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	pathValue, err := fileBodyStringDefault(obj, "path", "/", 1024)
	if err != nil {
		abortWithError(c, err)
		return
	}
	name, err := fileBodyStringRequired(obj, "name", 1, 255, true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	content := ""
	if raw, present, err := zString(obj, "content", false); err != nil {
		abortWithError(c, err)
		return
	} else if present {
		if err := checkStringRange(raw, "content", 0, 100*1024*1024, "", ""); err != nil {
			abortWithError(c, err)
			return
		}
		content = raw
	}
	entry, err := s.fileCreateFile(c.Request.Context(), user.ID, pathValue, name, content)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusCreated, entry)
}

func (s *serverState) handleFileRename(c *gin.Context) {
	user := currentUserFrom(c)
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	pathValue, err := fileBodyStringRequired(obj, "path", 1, 1024, false)
	if err != nil {
		abortWithError(c, err)
		return
	}
	name, err := fileBodyStringRequired(obj, "name", 1, 255, true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	entry, err := s.fileRename(c.Request.Context(), user.ID, pathValue, name)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, entry)
}

func (s *serverState) handleFileMove(c *gin.Context) {
	user := currentUserFrom(c)
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	paths, err := fileBodyArray(obj, "paths", 1, 1024, s.fileBulkLimit())
	if err != nil {
		abortWithError(c, err)
		return
	}
	to, err := fileBodyStringDefault(obj, "to", "/", 1024)
	if err != nil {
		abortWithError(c, err)
		return
	}
	conflict, err := fileBodyConflict(obj, "error")
	if err != nil {
		abortWithError(c, err)
		return
	}
	task := s.taskStart(user.ID, taskStartOptions{
		App: "files", Type: "move", Title: fmt.Sprintf("移动 %d 个项目", len(paths)),
	}, func(tctx *taskRunContext) (any, error) {
		moved, err := s.fileMove(tctx, user.ID, paths, to, conflict, tctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"moved": moved}, nil
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

func (s *serverState) handleFileCopy(c *gin.Context) {
	user := currentUserFrom(c)
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	paths, err := fileBodyArray(obj, "paths", 1, 1024, s.fileBulkLimit())
	if err != nil {
		abortWithError(c, err)
		return
	}
	to, err := fileBodyStringDefault(obj, "to", "/", 1024)
	if err != nil {
		abortWithError(c, err)
		return
	}
	conflict, err := fileBodyConflict(obj, "error")
	if err != nil {
		abortWithError(c, err)
		return
	}
	task := s.taskStart(user.ID, taskStartOptions{
		App: "files", Type: "copy", Title: fmt.Sprintf("复制 %d 个项目", len(paths)),
	}, func(tctx *taskRunContext) (any, error) {
		copied, err := s.fileCopy(tctx, user.ID, paths, to, conflict, tctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"copied": copied}, nil
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

func (s *serverState) handleFileSizeSync(c *gin.Context) {
	user := currentUserFrom(c)
	pathValue, err := fileQueryRequiredPath(c, "path")
	if err != nil {
		abortWithError(c, err)
		return
	}
	fileActiveSizeMu.Lock()
	current := fileActiveSize[user.ID]
	if current >= fileMaxSizeRequestsPerUser {
		fileActiveSizeMu.Unlock()
		abortWithError(c, apperr.BadRequest("正在统计的目录过多，请等待当前统计完成"))
		return
	}
	fileActiveSize[user.ID] = current + 1
	fileActiveSizeMu.Unlock()
	defer func() {
		fileActiveSizeMu.Lock()
		left := fileActiveSize[user.ID] - 1
		if left <= 0 {
			delete(fileActiveSize, user.ID)
		} else {
			fileActiveSize[user.ID] = left
		}
		fileActiveSizeMu.Unlock()
	}()
	result, err := s.fileDirectorySize(c.Request.Context(), user.ID, pathValue, nil)
	if err != nil {
		if c.Request.Context().Err() != nil {
			return
		}
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleFileSizeTask(c *gin.Context) {
	user := currentUserFrom(c)
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	pathValue, err := fileBodyStringRequired(obj, "path", 1, 1024, false)
	if err != nil {
		abortWithError(c, err)
		return
	}
	parts := strings.Split(pathValue, "/")
	name := "根目录"
	for i := len(parts) - 1; i >= 0; i-- {
		if parts[i] != "" {
			name = parts[i]
			break
		}
	}
	task := s.taskStart(user.ID, taskStartOptions{
		App: "files", Type: "size", Title: fmt.Sprintf("计算 %s 大小", name), Ephemeral: true,
	}, func(tctx *taskRunContext) (any, error) {
		return s.fileDirectorySize(tctx, user.ID, pathValue, tctx)
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

func (s *serverState) handleFileMode(c *gin.Context) {
	user := currentUserFrom(c)
	if !isSuperadminUser(user) {
		abortWithError(c, apperr.Forbidden("只有超级管理员可以修改权限"))
		return
	}
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	paths, err := fileBodyArray(obj, "paths", 1, 1024, s.fileBulkLimit())
	if err != nil {
		abortWithError(c, err)
		return
	}
	mode, _, err := zString(obj, "mode", true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	validMode := len(mode) == 3
	for i := 0; validMode && i < len(mode); i++ {
		if mode[i] < '0' || mode[i] > '7' {
			validMode = false
		}
	}
	if !validMode {
		abortWithError(c, fieldError("mode", "权限必须是三位八进制数字"))
		return
	}
	recursive, err := fileBodyBoolDefault(obj, "recursive", false)
	if err != nil {
		abortWithError(c, err)
		return
	}
	task := s.taskStart(user.ID, taskStartOptions{
		App: "files", Type: "mode", Title: fmt.Sprintf("设置权限（%d 个项目）", len(paths)),
	}, func(tctx *taskRunContext) (any, error) {
		return s.fileSetMode(tctx, user.ID, paths, mode, recursive, tctx)
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

func (s *serverState) handleFileChown(c *gin.Context) {
	user := currentUserFrom(c)
	if !isSuperadminUser(user) {
		abortWithError(c, apperr.Forbidden("只有超级管理员可以修改所属用户"))
		return
	}
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	paths, err := fileBodyArray(obj, "paths", 1, 1024, s.fileBulkLimit())
	if err != nil {
		abortWithError(c, err)
		return
	}
	uid, err := fileBodyIntValue(obj, "uid", 0, 4294967295, true, 0)
	if err != nil {
		abortWithError(c, err)
		return
	}
	gid, err := fileBodyIntValue(obj, "gid", 0, 4294967295, true, 0)
	if err != nil {
		abortWithError(c, err)
		return
	}
	recursive, err := fileBodyBoolDefault(obj, "recursive", false)
	if err != nil {
		abortWithError(c, err)
		return
	}
	task := s.taskStart(user.ID, taskStartOptions{
		App: "files", Type: "chown", Title: fmt.Sprintf("设置所属用户（%d 个项目）", len(paths)),
	}, func(tctx *taskRunContext) (any, error) {
		return s.fileSetOwner(tctx, user.ID, paths, int(uid), int(gid), recursive, tctx)
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

func (s *serverState) handleFileTrash(c *gin.Context) {
	user := currentUserFrom(c)
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	paths, err := fileBodyArray(obj, "paths", 1, 1024, s.fileBulkLimit())
	if err != nil {
		abortWithError(c, err)
		return
	}
	task := s.taskStart(user.ID, taskStartOptions{
		App: "files", Type: "trash", Title: fmt.Sprintf("移入回收站 %d 个项目", len(paths)),
	}, func(tctx *taskRunContext) (any, error) {
		return s.fileTrash(tctx, user.ID, paths, tctx)
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

func (s *serverState) handleFileRemove(c *gin.Context) {
	user := currentUserFrom(c)
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	paths, err := fileBodyArray(obj, "paths", 1, 1024, s.fileBulkLimit())
	if err != nil {
		abortWithError(c, err)
		return
	}
	task := s.taskStart(user.ID, taskStartOptions{
		App: "files", Type: "delete", Title: fmt.Sprintf("删除 %d 个项目", len(paths)),
	}, func(tctx *taskRunContext) (any, error) {
		return s.fileRemove(tctx, user.ID, paths, tctx)
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

func (s *serverState) handleFileTrashCount(c *gin.Context) {
	user := currentUserFrom(c)
	result, err := s.fileCountTrash(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleFileTrashList(c *gin.Context) {
	user := currentUserFrom(c)
	page, err := fileQueryIntDefault(c, "page", 1, 1, 0)
	if err != nil {
		abortWithError(c, err)
		return
	}
	pageSize, err := fileQueryIntDefault(c, "pageSize", 50, 1, 200)
	if err != nil {
		abortWithError(c, err)
		return
	}
	limit, err := fileQueryOptionalInt(c, "limit", 1, 200)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if limit != nil {
		pageSize = *limit
	}
	cursorValue, err := fileQueryOptionalString(c, "cursor", 4096)
	if err != nil {
		abortWithError(c, err)
		return
	}
	cursorStr := ""
	if cursorValue != nil {
		cursorStr = *cursorValue
	}
	result, err := s.fileListTrash(c.Request.Context(), user.ID, page, pageSize, cursorStr)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleFileRestore(c *gin.Context) {
	user := currentUserFrom(c)
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	idValue, err := fileBodyStringRequired(obj, "id", 1, 1024, false)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if jsLength(idValue) != 26 {
		abortWithError(c, fieldError("id", "字符串长度不正确：期望 26 字符"))
		return
	}
	conflict, err := fileBodyConflict(obj, "error")
	if err != nil {
		abortWithError(c, err)
		return
	}
	path, err := s.fileRestore(c.Request.Context(), user.ID, idValue, conflict)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"path": path})
}

func (s *serverState) handleFileRestoreBatch(c *gin.Context) {
	user := currentUserFrom(c)
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ids, err := fileBodyIDArray(obj, "ids", 26, s.fileBulkLimit())
	if err != nil {
		abortWithError(c, err)
		return
	}
	conflict, err := fileBodyConflict(obj, "rename")
	if err != nil {
		abortWithError(c, err)
		return
	}
	task := s.taskStart(user.ID, taskStartOptions{
		App: "files", Type: "trash-restore", Title: fmt.Sprintf("恢复 %d 个项目", len(ids)),
	}, func(tctx *taskRunContext) (any, error) {
		return s.fileRestoreMany(tctx, user.ID, ids, conflict, tctx)
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

func (s *serverState) handleFilePurgeBatch(c *gin.Context) {
	user := currentUserFrom(c)
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ids, err := fileBodyIDArray(obj, "ids", 26, s.fileBulkLimit())
	if err != nil {
		abortWithError(c, err)
		return
	}
	task := s.taskStart(user.ID, taskStartOptions{
		App: "files", Type: "trash-purge", Title: fmt.Sprintf("彻底删除 %d 个项目", len(ids)),
	}, func(tctx *taskRunContext) (any, error) {
		return s.filePurgeMany(tctx, user.ID, ids, tctx)
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

func (s *serverState) handleFilePurgeOne(c *gin.Context) {
	user := currentUserFrom(c)
	idValue := c.Param("id")
	if jsLength(idValue) != 26 {
		abortWithError(c, fieldError("id", "字符串长度不正确：期望 26 字符"))
		return
	}
	if err := s.filePurge(c.Request.Context(), user.ID, idValue, nil); err != nil {
		abortWithError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *serverState) handleFileEmptyTrash(c *gin.Context) {
	user := currentUserFrom(c)
	task := s.taskStart(user.ID, taskStartOptions{
		App: "files", Type: "trash-empty", Title: "清空回收站",
	}, func(tctx *taskRunContext) (any, error) {
		if err := s.fileEmptyTrash(tctx, user.ID, tctx); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

func (s *serverState) handleFileZip(c *gin.Context) {
	user := currentUserFrom(c)
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	paths, err := fileBodyArray(obj, "paths", 1, 1024, s.fileBulkLimit())
	if err != nil {
		abortWithError(c, err)
		return
	}
	dest, err := fileBodyStringDefault(obj, "dest", "/", 1024)
	if err != nil {
		abortWithError(c, err)
		return
	}
	name, err := fileBodyStringRequired(obj, "name", 1, 200, true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	task := s.taskStart(user.ID, taskStartOptions{
		App: "files", Type: "zip", Title: fmt.Sprintf("压缩 %d 个项目", len(paths)),
	}, func(tctx *taskRunContext) (any, error) {
		return s.fileZipPaths(tctx, user.ID, paths, dest, name, tctx)
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

func (s *serverState) handleFileUnzip(c *gin.Context) {
	user := currentUserFrom(c)
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	pathValue, err := fileBodyStringRequired(obj, "path", 1, 1024, false)
	if err != nil {
		abortWithError(c, err)
		return
	}
	dest, err := fileBodyOptionalString(obj, "dest", 1024, false)
	if err != nil {
		abortWithError(c, err)
		return
	}
	task := s.taskStart(user.ID, taskStartOptions{
		App: "files", Type: "unzip", Title: "解压文件",
	}, func(tctx *taskRunContext) (any, error) {
		return s.fileUnzipFile(tctx, user.ID, pathValue, dest, tctx)
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

func (s *serverState) handleFileOffline(c *gin.Context) {
	user := currentUserFrom(c)
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	rawURL, err := fileBodyStringRequired(obj, "url", 1, 2048, true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	pathValue, err := fileBodyStringDefault(obj, "path", "/", 1024)
	if err != nil {
		abortWithError(c, err)
		return
	}
	name, err := fileBodyOptionalString(obj, "name", 200, true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	task := s.taskStart(user.ID, taskStartOptions{
		App: "files", Type: "offline", Title: "离线下载",
	}, func(tctx *taskRunContext) (any, error) {
		return s.fileOfflineDownload(tctx, user.ID, rawURL, pathValue, name, tctx)
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

func (s *serverState) handleFileFavorites(c *gin.Context) {
	user := currentUserFrom(c)
	items, err := s.fileFavorites(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"items": items})
}

func (s *serverState) handleFileFavoriteToggle(c *gin.Context) {
	user := currentUserFrom(c)
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	pathValue, err := fileBodyStringRequired(obj, "path", 1, 1024, false)
	if err != nil {
		abortWithError(c, err)
		return
	}
	result, err := s.fileToggleFavorite(c.Request.Context(), user.ID, pathValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func fileBodyExtraIDs(s *serverState, c *gin.Context) ([]string, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	return fileBodyArray(obj, "ids", 1, 100, s.fileBulkLimit())
}

func (s *serverState) handleFileFavoritesBatchDelete(c *gin.Context) {
	user := currentUserFrom(c)
	ids, err := fileBodyExtraIDs(s, c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	removed, err := fileFavoritesRemove(c.Request.Context(), s, user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"removed": removed})
}

func (s *serverState) handleFileFavoritesClear(c *gin.Context) {
	user := currentUserFrom(c)
	removed, err := fileFavoritesClear(c.Request.Context(), s, user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"removed": removed})
}

func (s *serverState) handleFileHistory(c *gin.Context) {
	user := currentUserFrom(c)
	items, err := s.fileHistory(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"items": items})
}

func (s *serverState) handleFileHistoryRecord(c *gin.Context) {
	user := currentUserFrom(c)
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	pathValue, err := fileBodyStringRequired(obj, "path", 1, 1024, false)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if err := s.fileRecordHistory(c.Request.Context(), user.ID, pathValue); err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"ok": true})
}

func (s *serverState) handleFileHistoryBatchDelete(c *gin.Context) {
	user := currentUserFrom(c)
	ids, err := fileBodyExtraIDs(s, c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	removed, err := fileHistoryRemove(c.Request.Context(), s, user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"removed": removed})
}

func (s *serverState) handleFileHistoryClear(c *gin.Context) {
	user := currentUserFrom(c)
	if _, err := fileHistoryClear(c.Request.Context(), s, user.ID); err != nil {
		abortWithError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *serverState) handleFileDraftGet(c *gin.Context) {
	user := currentUserFrom(c)
	pathValue, err := fileQueryRequiredPath(c, "path")
	if err != nil {
		abortWithError(c, err)
		return
	}
	result, err := s.fileDraftGet(c.Request.Context(), user.ID, pathValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if result == nil {
		c.JSON(http.StatusOK, nil)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleFileDraftPut(c *gin.Context) {
	user := currentUserFrom(c)
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	pathValue, err := fileBodyStringRequired(obj, "path", 1, 1024, false)
	if err != nil {
		abortWithError(c, err)
		return
	}
	content, _, err := zString(obj, "content", true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if err := checkStringRange(content, "content", 0, 100*1024*1024, "", ""); err != nil {
		abortWithError(c, err)
		return
	}
	result, err := s.fileSaveDraft(c.Request.Context(), user.ID, pathValue, content)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleFileDraftDelete(c *gin.Context) {
	user := currentUserFrom(c)
	pathValue, err := fileQueryRequiredPath(c, "path")
	if err != nil {
		abortWithError(c, err)
		return
	}
	if err := s.fileRemoveDraft(c.Request.Context(), user.ID, pathValue); err != nil {
		abortWithError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *serverState) handleFileRevisions(c *gin.Context) {
	user := currentUserFrom(c)
	pathValue, err := fileQueryRequiredPath(c, "path")
	if err != nil {
		abortWithError(c, err)
		return
	}
	items, err := s.fileRevisions(c.Request.Context(), user.ID, pathValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"items": items})
}

func (s *serverState) handleFileRevisionsClear(c *gin.Context) {
	user := currentUserFrom(c)
	pathValue, err := fileQueryRequiredPath(c, "path")
	if err != nil {
		abortWithError(c, err)
		return
	}
	removed, err := s.fileClearRevisions(c.Request.Context(), user.ID, pathValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"removed": removed})
}

func (s *serverState) handleFileRevisionsCleanup(c *gin.Context) {
	user := currentUserFrom(c)
	removed, err := s.fileCleanupOrphanRevisions(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"removed": removed})
}

func (s *serverState) handleFileRevisionGet(c *gin.Context) {
	user := currentUserFrom(c)
	revisionID := c.Param("id")
	if !id.IsUlid(revisionID) {
		abortWithError(c, fieldError("", "版本 ID 不正确"))
		return
	}
	result, err := s.fileRevisionGet(c.Request.Context(), user.ID, revisionID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}
