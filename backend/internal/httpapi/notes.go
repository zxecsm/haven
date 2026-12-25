package httpapi

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

const (
	noteBodyLimit       int64 = 16 * 1024 * 1024
	noteImportBodyLimit int64 = 48 * 1024 * 1024
)

func abortNotesBodyProblem(c *gin.Context, status int) {
	title, code, detail := "请求无法处理", "BAD_REQUEST", "请求体格式不正确"
	if status == http.StatusRequestEntityTooLarge {
		title, code, detail = "请求体过大", "PAYLOAD_TOO_LARGE", "请求体超过允许的大小"
	}
	instance := ""
	if c.Request != nil {
		instance = redactURL(c.Request.URL.RequestURI())
	}
	WriteProblem(c, ProblemDetails{
		Title: title, Status: status, Detail: detail, Code: code,
		Instance: instance, RequestID: RequestIDFrom(c),
	})
}

// noteJSONBodyMiddleware 解析 /api/notes* 的 JSON 请求体（全局 BodyParser 跳过这些路径）。
func (s *serverState) noteJSONBodyMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		r := c.Request
		mediaType := contentMediaType(r)
		if !isJSONMediaType(mediaType) {
			c.Next()
			return
		}
		limit := noteBodyLimit
		if stringsHasSuffixPath(r.URL.Path, "/notes/import") || c.FullPath() == "/api/notes/import" {
			limit = noteImportBodyLimit
		}
		if r.ContentLength > limit {
			abortNotesBodyProblem(c, http.StatusRequestEntityTooLarge)
			return
		}
		if r.Body == nil {
			c.Next()
			return
		}
		data, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
		if err != nil {
			c.Next()
			return
		}
		if int64(len(data)) > limit {
			abortNotesBodyProblem(c, http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(data))
		trimmed := bytes.TrimSpace(data)
		if len(trimmed) == 0 {
			c.Set(bodyContextKey, map[string]any{})
			c.Next()
			return
		}
		if trimmed[0] != '{' && trimmed[0] != '[' {
			abortNotesBodyProblem(c, http.StatusBadRequest)
			return
		}
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.UseNumber()
		var value any
		if err := dec.Decode(&value); err != nil {
			abortNotesBodyProblem(c, http.StatusBadRequest)
			return
		}
		var extra any
		if err := dec.Decode(&extra); err != io.EOF {
			abortNotesBodyProblem(c, http.StatusBadRequest)
			return
		}
		c.Set(bodyContextKey, value)
		c.Next()
	}
}

func stringsHasSuffixPath(path, suffix string) bool {
	return len(path) >= len(suffix) && path[len(path)-len(suffix):] == suffix
}

func (s *serverState) registerNoteRoutes(api *gin.RouterGroup) {
	notes := api.Group("/notes", s.session.requireAuth(), s.noteJSONBodyMiddleware())
	notes.GET("", s.handleNoteList)
	notes.GET("/tree", s.handleNoteTree)
	notes.GET("/tree/children", s.handleNoteTreeChildren)
	notes.GET("/tree/path/:id", s.handleNoteTreePath)
	notes.GET("/stats", s.handleNoteStats)
	notes.GET("/export", s.handleNoteExportAll)
	notes.POST("/export", s.handleNoteExportSelected)
	notes.POST("/import", s.handleNoteImport)
	notes.GET("/revisions/:id", s.handleNoteRevision)
	notes.GET("/:id/draft", s.handleNoteDraftGet)
	notes.PUT("/:id/draft", s.handleNoteDraftPut)
	notes.DELETE("/:id/draft", s.handleNoteDraftDelete)
	notes.GET("/:id/revisions", s.handleNoteRevisions)
	notes.DELETE("/:id/revisions", s.handleNoteClearRevisions)
	notes.GET("/trash", s.handleNoteTrash)
	notes.POST("/trash/restore", s.handleNoteRestore)
	notes.POST("/trash/restore-batch", s.handleNoteRestoreBatch)
	notes.POST("/trash/purge", s.handleNotePurgeBatch)
	notes.DELETE("/trash/:id", s.handleNotePurgeSingle)
	notes.DELETE("/trash", s.handleNoteEmptyTrash)
	notes.POST("/batch/delete", s.handleNoteBatchDelete)
	notes.POST("/batch/move", s.handleNoteBatchMove)
	notes.POST("", s.handleNoteCreate)
	notes.GET("/:id", s.handleNoteGet)
	notes.PATCH("/:id/position", s.handleNotePosition)
	notes.PATCH("/:id", s.handleNoteUpdate)
	notes.DELETE("/:id", s.handleNoteDelete)
}

func (s *serverState) handleNoteList(c *gin.Context) {
	query, err := parseNoteListQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.noteList(c.Request.Context(), user.ID, query)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleNoteTree(c *gin.Context) {
	user := currentUserFrom(c)
	result, err := s.noteTree(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleNoteTreeChildren(c *gin.Context) {
	query, err := parseTreeChildrenQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.noteTreeChildren(c.Request.Context(), user.ID, query)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleNoteTreePath(c *gin.Context) {
	noteID, err := parseNoteIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.noteTreePath(c.Request.Context(), user.ID, noteID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleNoteStats(c *gin.Context) {
	user := currentUserFrom(c)
	result, err := s.noteStats(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleNoteExportAll(c *gin.Context) {
	user := currentUserFrom(c)
	files, err := s.noteExportMarkdown(c.Request.Context(), user.ID, nil, false)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.sendNotesZip(c, user.ID, files)
}

func (s *serverState) handleNoteExportSelected(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ids, err := s.noteParseBulkIDList(obj, "ids")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	files, err := s.noteExportMarkdown(c.Request.Context(), user.ID, ids, true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.sendNotesZip(c, user.ID, files)
}

func (s *serverState) sendNotesZip(c *gin.Context, userID string, files []noteExportFile) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, file := range files {
		header := &zip.FileHeader{Name: file.Name, Method: zip.Deflate}
		header.Modified = time.Now().UTC()
		w, err := zw.CreateHeader(header)
		if err != nil {
			s.zipExportError(c, userID, err)
			return
		}
		if _, err := io.WriteString(w, file.Content); err != nil {
			s.zipExportError(c, userID, err)
			return
		}
	}
	if err := zw.Close(); err != nil {
		s.zipExportError(c, userID, err)
		return
	}
	date := time.Now().UTC().Format("2006-01-02")
	c.Header("Content-Type", "application/zip")
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename*=UTF-8''notes-%s.zip", date))
	c.Data(http.StatusOK, "application/zip", buf.Bytes())
}

func (s *serverState) zipExportError(c *gin.Context, userID string, err error) {
	s.logger.Error("导出笔记压缩失败", zap.Error(err), zap.String("userId", userID), zap.String("requestId", RequestIDFrom(c)))
	c.Header("Content-Type", "application/problem+json; charset=utf-8")
	if c.Writer.Written() {
		c.Abort()
		return
	}
	WriteProblem(c, ProblemDetails{
		Title: "导出失败", Status: http.StatusInternalServerError, Code: "NOTES_EXPORT_FAILED",
		Instance: redactURL(c.Request.URL.RequestURI()), RequestID: RequestIDFrom(c),
	})
}

func (s *serverState) parseImportInput(c *gin.Context) (*noteImportInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	out := &noteImportInput{}
	notebookID, _, err := noteOptionalUlid(obj, "notebookId")
	if err != nil {
		return nil, err
	}
	out.NotebookID = notebookID
	v, present := obj["files"]
	if !present {
		return nil, invalidTypeError("files", "数组", nil, false)
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, invalidTypeError("files", "数组", v, true)
	}
	files := make([]noteImportFile, 0, len(arr))
	for i, item := range arr {
		base := fmt.Sprintf("files.%d", i)
		fileObj, ok := item.(map[string]any)
		if !ok {
			return nil, invalidTypeError(base, "object", item, true)
		}
		nameRaw, presentName := fileObj["name"]
		if !presentName {
			return nil, invalidTypeError(base+".name", "string", nil, false)
		}
		name, ok := nameRaw.(string)
		if !ok {
			return nil, invalidTypeError(base+".name", "string", nameRaw, true)
		}
		name = noteTrimSpace(name)
		if err := checkStringRange(name, base+".name", 1, 255, "", ""); err != nil {
			return nil, err
		}
		contentRaw, presentContent := fileObj["content"]
		if !presentContent {
			return nil, invalidTypeError(base+".content", "string", nil, false)
		}
		content, ok := contentRaw.(string)
		if !ok {
			return nil, invalidTypeError(base+".content", "string", contentRaw, true)
		}
		if err := checkStringRange(content, base+".content", 0, 2_000_000, "", ""); err != nil {
			return nil, err
		}
		files = append(files, noteImportFile{Name: name, Content: content})
	}
	if len(arr) < 1 {
		return nil, fieldError("files", "数值过小：期望 array >=1 项")
	}
	if limit := s.noteBulkLimit(); len(arr) > limit {
		return nil, fieldError("files", fmt.Sprintf("一次最多操作 %d 项", limit))
	}
	total := 0
	for _, file := range files {
		total += jsLength(file.Content)
	}
	if total > 10_000_000 {
		return nil, fieldError("", "导入内容总量过大（最多约 1000 万字符）")
	}
	out.Files = files
	return out, nil
}

func (s *serverState) handleNoteImport(c *gin.Context) {
	input, err := s.parseImportInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.noteImportMarkdown(c.Request.Context(), user.ID, input.Files, input.NotebookID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleNoteRevision(c *gin.Context) {
	revisionID, err := parseNoteIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.noteRevision(c.Request.Context(), user.ID, revisionID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleNoteDraftGet(c *gin.Context) {
	noteID, err := parseNoteIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.noteDraft(c.Request.Context(), user.ID, noteID)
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

func (s *serverState) handleNoteDraftPut(c *gin.Context) {
	noteID, err := parseNoteIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	input, err := parseNoteDraftInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	savedAt, err := s.noteSaveDraft(c.Request.Context(), user.ID, noteID, input)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, noteDraftSavedResponse{SavedAt: savedAt})
}

func (s *serverState) handleNoteDraftDelete(c *gin.Context) {
	noteID, err := parseNoteIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.noteRemoveDraft(c.Request.Context(), user.ID, noteID); err != nil {
		abortWithError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *serverState) handleNoteRevisions(c *gin.Context) {
	noteID, err := parseNoteIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	items, err := s.noteRevisions(c.Request.Context(), user.ID, noteID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, noteRevisionListResponse{Items: items})
}

func (s *serverState) handleNoteClearRevisions(c *gin.Context) {
	noteID, err := parseNoteIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	removed, err := s.noteClearRevisions(c.Request.Context(), user.ID, noteID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, noteRemovedResponse{Removed: removed})
}

func (s *serverState) handleNoteTrash(c *gin.Context) {
	query, err := parseTrashQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.noteTrash(c.Request.Context(), user.ID, query)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleNoteRestore(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	noteID, err := noteRequiredUlid(obj, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	restored, err := s.noteRestore(c.Request.Context(), user.ID, noteID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, noteRestoreResponse{Restored: restored})
}

func (s *serverState) handleNoteRestoreBatch(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ids, err := s.noteParseBulkIDList(obj, "ids")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.noteRestoreMany(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleNotePurgeBatch(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ids, err := s.noteParseBulkIDList(obj, "ids")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.notePurgeMany(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleNotePurgeSingle(c *gin.Context) {
	noteID, err := parseNoteIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.notePurge(c.Request.Context(), user.ID, noteID); err != nil {
		abortWithError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *serverState) handleNoteEmptyTrash(c *gin.Context) {
	user := currentUserFrom(c)
	result, err := s.noteEmptyTrash(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleNoteBatchDelete(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ids, err := s.noteParseBulkIDList(obj, "ids")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.noteRemoveMany(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleNoteBatchMove(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ids, err := s.noteParseBulkIDList(obj, "ids")
	if err != nil {
		abortWithError(c, err)
		return
	}
	notebookID, _, err := noteOptionalUlid(obj, "notebookId")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.noteMoveMany(c.Request.Context(), user.ID, ids, notebookID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleNoteCreate(c *gin.Context) {
	input, err := parseNoteCreateInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	detail, err := s.noteCreate(c.Request.Context(), user.ID, input, true, true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusCreated, detail)
}

func (s *serverState) handleNoteGet(c *gin.Context) {
	noteID, err := parseNoteIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	detail, err := s.noteGet(c.Request.Context(), user.ID, noteID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, detail)
}

func (s *serverState) handleNotePosition(c *gin.Context) {
	noteID, err := parseNoteIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	input, err := parseNotePositionInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.notePosition(c.Request.Context(), user.ID, noteID, input)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleNoteUpdate(c *gin.Context) {
	noteID, err := parseNoteIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	input, err := parseNoteUpdateInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.noteUpdate(c.Request.Context(), user.ID, noteID, input)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleNoteDelete(c *gin.Context) {
	noteID, err := parseNoteIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.noteRemove(c.Request.Context(), user.ID, noteID); err != nil {
		abortWithError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
