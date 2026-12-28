package httpapi

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/utils/id"
)

const (
	uploadMinChunkSize int64 = 4 * 1024 * 1024
	uploadMaxChunkSize int64 = 50 * 1024 * 1024
	uploadTargetChunks int64 = 200
	uploadMaxFileSize  int64 = 10 * 1024 * 1024 * 1024
	uploadStaleMs      int64 = 7 * 24 * 60 * 60 * 1000
)

func uploadChooseChunkSize(size, minChunk, maxChunk int64) int64 {
	if minChunk <= 0 {
		minChunk = uploadMinChunkSize
	}
	if maxChunk < minChunk {
		maxChunk = minChunk
	}
	size = (size + uploadTargetChunks - 1) / uploadTargetChunks
	if size < minChunk {
		return minChunk
	}
	if size > maxChunk {
		return maxChunk
	}
	return size
}

type uploadInitInput struct {
	Purpose        string
	Name           string
	Size           int64
	Mime           string
	Kind           string
	Path           string
	Conflict       string
	ConversationID *string
	ReplyToID      *string
	TrackID        string
	Duration       *int64
}

func uploadParseEnum(obj map[string]any, field string, allowed ...string) (string, bool, error) {
	raw, present := obj[field]
	if !present {
		return "", false, nil
	}
	value, ok := raw.(string)
	if ok {
		for _, item := range allowed {
			if value == item {
				return value, true, nil
			}
		}
	}
	return "", true, fieldError(field, `无效选项：期望以下之一 "`+strings.Join(allowed, `"|"`)+`"`)
}

func uploadParseRequiredEnum(obj map[string]any, field string, allowed ...string) (string, error) {
	value, present, err := uploadParseEnum(obj, field, allowed...)
	if err != nil {
		return "", err
	}
	if !present {
		return "", fieldError(field, `无效选项：期望以下之一 "`+strings.Join(allowed, `"|"`)+`"`)
	}
	return value, nil
}

func uploadParseOptionalStringPtr(obj map[string]any, field string, max int) (*string, error) {
	raw, present, err := zString(obj, field, false)
	if err != nil {
		return nil, err
	}
	if !present {
		return nil, nil
	}
	if err := checkStringRange(raw, field, 0, max, "", ""); err != nil {
		return nil, err
	}
	value := raw
	return &value, nil
}

func uploadParseInitInput(c *gin.Context, maxFileSize int64) (*uploadInitInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	out := &uploadInitInput{}

	purpose, err := uploadParseRequiredEnum(obj, "purpose", "file", "chat", "music-video")
	if err != nil {
		return nil, err
	}
	out.Purpose = purpose

	name, err := noteRequiredString(obj, "name", 1, 255, "", "", true)
	if err != nil {
		return nil, err
	}
	out.Name = name

	sizeRaw, present := obj["size"]
	if !present {
		return nil, invalidTypeError("size", "数字", nil, false)
	}
	if maxFileSize <= 0 {
		maxFileSize = uploadMaxFileSize
	}
	minSize, maxSize := noteNumberBounds(0, float64(maxFileSize))
	size, err := noteParseStrictInt("size", sizeRaw, minSize, true, maxSize)
	if err != nil {
		return nil, err
	}
	out.Size = size

	if mime, present, err := noteOptionalString(obj, "mime", 0, 200, "", "", false); err != nil {
		return nil, err
	} else if present {
		out.Mime = mime
	}

	if kind, present, err := uploadParseEnum(obj, "kind", "image", "voice", "file"); err != nil {
		return nil, err
	} else if present {
		out.Kind = kind
	}

	if path, present, err := noteOptionalString(obj, "path", 0, 1024, "", "", false); err != nil {
		return nil, err
	} else if present {
		out.Path = path
	}

	if conflict, present, err := uploadParseEnum(obj, "conflict", "error", "overwrite", "rename", "skip"); err != nil {
		return nil, err
	} else if present {
		out.Conflict = conflict
	}

	if out.ConversationID, err = uploadParseOptionalStringPtr(obj, "conversationId", 64); err != nil {
		return nil, err
	}
	if out.ReplyToID, err = uploadParseOptionalStringPtr(obj, "replyToId", 64); err != nil {
		return nil, err
	}
	if trackID, present, err := noteOptionalString(obj, "trackId", 0, 64, "", "", false); err != nil {
		return nil, err
	} else if present {
		out.TrackID = trackID
	}

	if raw, present := obj["duration"]; present {
		minDuration, maxDuration := noteNumberBounds(0, 3600)
		value, err := noteParseStrictInt("duration", raw, minDuration, true, maxDuration)
		if err != nil {
			return nil, err
		}
		out.Duration = &value
	}
	return out, nil
}

func uploadParseIDParam(c *gin.Context) (string, error) {
	value := c.Param("id")
	if !id.IsUlid(value) {
		return "", fieldError("", "上传会话 ID 不正确")
	}
	return value, nil
}

func uploadParseOffsetQuery(c *gin.Context) (int64, error) {
	query := noteQueryObject(c)
	raw, present := query["offset"]
	if !present {
		return 0, fieldError("offset", "无效输入：期望 数字，实际接收 NaN")
	}
	zero := float64(0)
	return noteParseCoercedNumber("offset", raw, true, &zero, true, nil)
}

func uploadOffsetFromError(err error) (int64, bool) {
	if offsetErr, ok := uploadAsOffsetError(err); ok {
		return offsetErr.Offset, true
	}
	return 0, false
}

func uploadDrainBody(body io.ReadCloser) {
	if body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, body)
}

func (s *serverState) registerUploadRoutes(api *gin.RouterGroup) {
	uploads := api.Group("/uploads", s.session.requireAuth())
	uploads.POST("", s.handleUploadInit)
	uploads.GET("/:id", s.handleUploadStatus)
	uploads.PATCH("/:id", s.handleUploadAppend)
	uploads.POST("/:id/complete", s.handleUploadComplete)
	uploads.DELETE("/:id", s.handleUploadAbort)
}

func (s *serverState) handleUploadInit(c *gin.Context) {
	_, _, maxFileSize, _ := s.uploadRuntimeLimits()
	input, err := uploadParseInitInput(c, maxFileSize)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.uploadInit(c.Request.Context(), user.ID, input)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusCreated, result)
}

func (s *serverState) handleUploadStatus(c *gin.Context) {
	uploadID, err := uploadParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.uploadStatus(c.Request.Context(), user.ID, uploadID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleUploadAppend(c *gin.Context) {
	uploadID, err := uploadParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	offset, err := uploadParseOffsetQuery(c)
	if err != nil {
		uploadDrainBody(c.Request.Body)
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.uploadAppend(c.Request.Context(), user.ID, uploadID, offset, c.Request)
	if err != nil {
		uploadDrainBody(c.Request.Body)
		if offsetValue, ok := uploadOffsetFromError(err); ok {
			c.Header("X-Upload-Offset", fmt.Sprintf("%d", offsetValue))
		}
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"offset": result})
}

func (s *serverState) handleUploadComplete(c *gin.Context) {
	uploadID, err := uploadParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	outcome, err := s.uploadCompleteRequest(c.Request.Context(), user.ID, uploadID)
	if err != nil {
		if offsetValue, ok := uploadOffsetFromError(err); ok {
			c.Header("X-Upload-Offset", fmt.Sprintf("%d", offsetValue))
		}
		abortWithError(c, err)
		return
	}
	if outcome.task != nil {
		c.JSON(http.StatusAccepted, gin.H{"task": outcome.task})
		return
	}
	c.JSON(http.StatusOK, outcome.result)
}

func (s *serverState) handleUploadAbort(c *gin.Context) {
	uploadID, err := uploadParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.uploadAbort(c.Request.Context(), user.ID, uploadID); err != nil {
		abortWithError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
