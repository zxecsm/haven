package httpapi

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
)

// ProblemDetails 是 RFC 9457 错误响应体（与 openapi.yaml ProblemDetails 一致）。
type ProblemDetails struct {
	Type      string `json:"type"`
	Title     string `json:"title"`
	Status    int    `json:"status"`
	Detail    string `json:"detail,omitempty"`
	Instance  string `json:"instance,omitempty"`
	Code      string `json:"code"`
	RequestID string `json:"requestId,omitempty"`
}

// AppError 保留为统一业务错误类型的别名。
type AppError = apperr.Error

// NewAppError 构造业务错误。
func NewAppError(code, title string, status int, detail string) *AppError {
	return apperr.New(code, title, status, detail)
}

// ProblemFromError 将业务错误映射为 problem+json。
func ProblemFromError(err error, requestID, instance string) ProblemDetails {
	var appErr *apperr.Error
	if errors.As(err, &appErr) {
		return ProblemDetails{
			Title:     appErr.Title,
			Status:    appErr.Status,
			Detail:    appErr.Detail,
			Instance:  instance,
			Code:      appErr.Code,
			RequestID: requestID,
		}
	}
	return ProblemDetails{
		Title:     "服务器内部错误",
		Status:    http.StatusInternalServerError,
		Instance:  instance,
		Code:      "INTERNAL_ERROR",
		RequestID: requestID,
	}
}

// WriteProblem 写出标准 problem+json。
func WriteProblem(c *gin.Context, p ProblemDetails) {
	p.Type = "about:blank"
	c.Header("Content-Type", "application/problem+json; charset=utf-8")
	c.Header("X-Content-Type-Options", "nosniff")
	c.AbortWithStatusJSON(p.Status, p)
}

func abortWithError(c *gin.Context, err error) {
	requestID := RequestIDFrom(c)
	instance := ""
	if c.Request != nil {
		instance = redactURL(c.Request.URL.RequestURI())
	}
	WriteProblem(c, ProblemFromError(err, requestID, instance))
}

// abortProblemDetail 用于直接构造指定 title/status/code 的业务错误。
func abortProblemDetail(c *gin.Context, code, title string, status int, detail string) {
	abortWithError(c, apperr.New(code, title, status, detail))
}
