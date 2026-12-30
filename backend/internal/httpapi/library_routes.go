package httpapi

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/library"
)

const libraryAbsoluteMaxBytes int64 = 100 * 1024 * 1024 * 1024

var (
	libraryHashPattern       = regexp.MustCompile(`^[a-f0-9]{64}$`)
	libraryChallengeIDRegexp = regexp.MustCompile(`^[a-f0-9]{32}$`)
)

func (s *serverState) registerLibraryRoutes(api *gin.RouterGroup) {
	libraryRoutes := api.Group("/library", s.session.requireAuth())

	libraryRoutes.POST("/probe", s.handleLibraryProbe)
	libraryRoutes.POST("/challenge/verify", s.handleLibraryChallengeVerify)
	libraryRoutes.POST("/instant-upload", s.handleLibraryInstantUpload)

	libraryRoutes.GET("/cleanup-preview", s.session.requireSuperadmin(), s.handleLibraryCleanupPreview)
	libraryRoutes.POST("/cleanup", s.session.requireSuperadmin(), s.handleLibraryCleanup)
	libraryRoutes.POST("/cleanup-trash", s.session.requireSuperadmin(), s.handleLibraryCleanupTrash)
	libraryRoutes.POST("/cleanup-thumbnails", s.session.requireSuperadmin(), s.handleLibraryCleanupThumbnails)
}

func (s *serverState) libraryMaxBytes() int64 {
	if s.config != nil {
		return library.MaxUploadsBytes(s.config.Get().Uploads)
	}
	return libraryAbsoluteMaxBytes
}

func libParseZodInt(obj map[string]any, field string, required bool, min int64, exclusiveMin bool, max int64, hasMax bool) (int64, bool, error) {
	value, present := obj[field]
	if !present {
		if required {
			return 0, false, invalidTypeError(field, "数字", nil, false)
		}
		return 0, false, nil
	}
	var n float64
	switch x := value.(type) {
	case json.Number:
		parsed, err := x.Float64()
		if err != nil {
			return 0, true, invalidTypeError(field, "数字", value, true)
		}
		n = parsed
	case float64:
		n = x
	case float32:
		n = float64(x)
	case int:
		n = float64(x)
	case int64:
		n = float64(x)
	case int32:
		n = float64(x)
	default:
		return 0, true, invalidTypeError(field, "数字", value, true)
	}
	if math.IsNaN(n) {
		return 0, true, fieldError(field, "无效输入：期望 数字，实际接收 NaN")
	}
	if math.IsInf(n, 0) {
		return 0, true, fieldError(field, "无效输入：期望 数字，实际接收 数字")
	}
	if math.Trunc(n) != n || math.Abs(n) > 9007199254740991 {
		return 0, true, fieldError(field, "无效输入：期望 int，实际接收 数字")
	}
	if exclusiveMin {
		if n <= float64(min) {
			return 0, true, fieldError(field, fmt.Sprintf("数值过小：期望 number >%d", min))
		}
	} else if n < float64(min) {
		return 0, true, fieldError(field, fmt.Sprintf("数值过小：期望 number >=%d", min))
	}
	if hasMax && n > float64(max) {
		return 0, true, fieldError(field, fmt.Sprintf("数值过大：期望 number <=%d", max))
	}
	return int64(n), true, nil
}

func libParseRequiredString(obj map[string]any, field string, minLen, maxLen int) (string, error) {
	value, _, err := zString(obj, field, true)
	if err != nil {
		return "", err
	}
	if err := checkStringRange(value, field, minLen, maxLen, "", ""); err != nil {
		return "", err
	}
	return value, nil
}

func libParseOptionalString(obj map[string]any, field string, maxLen int) (*string, error) {
	value, present, err := zString(obj, field, false)
	if err != nil {
		return nil, err
	}
	if !present {
		return nil, nil
	}
	if err := checkStringRange(value, field, 0, maxLen, "", ""); err != nil {
		return nil, err
	}
	return &value, nil
}

func (s *serverState) handleLibraryProbe(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	size, _, err := libParseZodInt(obj, "size", true, 0, true, libraryAbsoluteMaxBytes, true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	quickHash, _, err := zString(obj, "quickHash", true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if !libraryHashPattern.MatchString(quickHash) {
		abortWithError(c, fieldError("quickHash", "文件校验信息不正确"))
		return
	}
	user := currentUserFrom(c)
	result, err := s.lib.Probe(c.Request.Context(), user.ID, size, quickHash, s.libraryMaxBytes())
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleLibraryChallengeVerify(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	challengeID, _, err := zString(obj, "challengeId", true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if !libraryChallengeIDRegexp.MatchString(challengeID) {
		abortWithError(c, fieldError("challengeId", "校验 ID 格式不正确"))
		return
	}
	responsesRaw, present := obj["responses"]
	if !present {
		abortWithError(c, invalidTypeError("responses", "数组", nil, false))
		return
	}
	items, ok := responsesRaw.([]any)
	if !ok {
		abortWithError(c, invalidTypeError("responses", "数组", responsesRaw, true))
		return
	}
	if len(items) < 1 {
		abortWithError(c, fieldError("responses", "数值过小：期望 array >=1 项"))
		return
	}
	if len(items) > 16 {
		abortWithError(c, fieldError("responses", "数值过大：期望 array <=16 项"))
		return
	}
	responses := make([]library.ChallengeResponse, 0, len(items))
	for i, item := range items {
		entry, ok := item.(map[string]any)
		if !ok {
			abortWithError(c, invalidTypeError(fmt.Sprintf("responses.%d", i), "object", item, true))
			return
		}
		index, _, indexErr := libParseZodInt(entry, "index", true, 0, false, 0, false)
		if indexErr != nil {
			abortWithError(c, fieldError(fmt.Sprintf("responses.%d.index", i), strings.TrimPrefix(indexErr.Error(), "index：")))
			return
		}
		hashValue, _, hashErr := zString(entry, "hash", true)
		if hashErr != nil {
			abortWithError(c, hashErr)
			return
		}
		if !libraryHashPattern.MatchString(hashValue) {
			abortWithError(c, fieldError(fmt.Sprintf("responses.%d.hash", i), "文件校验信息不正确"))
			return
		}
		responses = append(responses, library.ChallengeResponse{Index: int(index), Hash: hashValue})
	}
	user := currentUserFrom(c)
	passed, err := s.lib.VerifyChallenge(c.Request.Context(), user.ID, challengeID, responses)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"passed": passed})
}

func (s *serverState) handleLibraryCleanupPreview(c *gin.Context) {
	stats, err := s.lib.ReclaimableStatsContext(c.Request.Context())
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, stats)
}

func libraryCleanupHooks(ctx *taskRunContext) *library.CleanupHooks {
	return &library.CleanupHooks{
		ThrowIfAborted: ctx.ThrowIfAborted,
		SetDetail: func(detail string) {
			ctx.Set(taskProgressUpdate{Detail: &detail})
		},
		Add: func(files, bytes, items int64, detail string) {
			update := taskProgressAdd{Files: files, Bytes: bytes, Items: items}
			if detail != "" {
				update.Detail = &detail
			}
			ctx.Add(update)
		},
	}
}

type libraryCleanupTaskResult struct {
	library.LibrarySweepResult
	RemovedDraftFiles    int64 `json:"removedDraftFiles"`
	RemovedRevisionFiles int64 `json:"removedRevisionFiles"`
	FreedContentBytes    int64 `json:"freedContentBytes"`
}

func (s *serverState) handleLibraryCleanup(c *gin.Context) {
	user := currentUserFrom(c)
	task := s.taskStart(user.ID, taskStartOptions{
		App:   "library",
		Type:  "library-cleanup",
		Title: "清理未使用的文件",
	}, func(ctx *taskRunContext) (any, error) {
		hooks := libraryCleanupHooks(ctx)
		result, err := s.lib.SweepLibrary(ctx, hooks)
		if err != nil {
			return nil, err
		}
		hooks.SetDetail("清理无引用的草稿与历史版本正文")
		cleaned, err := s.fileContentCleanupOrphans(ctx, 0, func(_ bool, size int64) {
			hooks.Add(1, size, 1, "")
		})
		if err != nil {
			return nil, err
		}
		return libraryCleanupTaskResult{
			LibrarySweepResult:   result,
			RemovedDraftFiles:    cleaned.DraftFiles,
			RemovedRevisionFiles: cleaned.RevisionFiles,
			FreedContentBytes:    cleaned.Bytes,
		}, nil
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

func (s *serverState) handleLibraryCleanupTrash(c *gin.Context) {
	user := currentUserFrom(c)
	task := s.taskStart(user.ID, taskStartOptions{
		App:   "library",
		Type:  "library-trash-cleanup",
		Title: "彻底删除待清理文件",
	}, func(ctx *taskRunContext) (any, error) {
		return s.lib.EmptyLibraryTrash(ctx, libraryCleanupHooks(ctx))
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

var libraryThumbnailScopeMessages = `无效选项：期望以下之一 "image-host"|"chat"|"music"|"wallpapers"|"avatars"|"files"`

func parseLibraryThumbnailScopes(c *gin.Context) ([]library.ThumbnailScope, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	field := "scopes"
	raw, present := obj["scopes"]
	if !present {
		// 兼容旧客户端提交的 scope 字段。
		field = "scope"
		raw, present = obj["scope"]
	}
	if !present {
		return nil, invalidTypeError("scopes", "数组", nil, false)
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, invalidTypeError(field, "数组", raw, true)
	}
	if len(items) < 1 {
		return nil, fieldError(field, "数值过小：期望 array >=1 项")
	}
	if len(items) > 6 {
		return nil, fieldError(field, "数值过大：期望 array <=6 项")
	}
	allowed := map[string]bool{}
	for _, scope := range library.ThumbnailScopes {
		allowed[string(scope)] = true
	}
	scopes := make([]library.ThumbnailScope, 0, len(items))
	for i, item := range items {
		value, ok := item.(string)
		if !ok {
			return nil, invalidTypeError(fmt.Sprintf("%s.%d", field, i), "string", item, true)
		}
		if !allowed[value] {
			return nil, fieldError(fmt.Sprintf("%s.%d", field, i), libraryThumbnailScopeMessages)
		}
		scopes = append(scopes, library.ThumbnailScope(value))
	}
	return scopes, nil
}

func (s *serverState) handleLibraryCleanupThumbnails(c *gin.Context) {
	scopes, err := parseLibraryThumbnailScopes(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	task := s.taskStart(user.ID, taskStartOptions{
		App:   "library",
		Type:  "thumbnail-cleanup",
		Title: "清理缩略图",
	}, func(ctx *taskRunContext) (any, error) {
		return s.lib.CleanupThumbnails(ctx, scopes, libraryCleanupHooks(ctx))
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}
