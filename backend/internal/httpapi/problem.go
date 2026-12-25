package httpapi

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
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

// AppError 是业务错误，HTTP 层统一映射为 problem+json。
type AppError struct {
	Code   string
	Title  string
	Detail string
	Status int
	Err    error
}

func (e *AppError) Error() string {
	if e.Detail != "" {
		return e.Detail
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return e.Title
}

func (e *AppError) Unwrap() error { return e.Err }

func NewAppError(code, title string, status int, detail string) *AppError {
	return &AppError{Code: code, Title: title, Status: status, Detail: detail}
}

func BadRequest(detail string) *AppError {
	return NewAppError("BAD_REQUEST", "请求参数不合法", http.StatusBadRequest, detail)
}

func ValidationFailed(detail string) *AppError {
	return NewAppError("VALIDATION_FAILED", "请求参数不合法", http.StatusBadRequest, detail)
}

func Unauthorized(detail string) *AppError {
	if detail == "" {
		detail = "请先登录"
	}
	return NewAppError("AUTH_REQUIRED", "未登录", http.StatusUnauthorized, detail)
}

func Forbidden(detail string) *AppError {
	if detail == "" {
		detail = "没有权限执行该操作"
	}
	return NewAppError("FORBIDDEN", "禁止访问", http.StatusForbidden, detail)
}

func NotFound(detail string) *AppError {
	if detail == "" {
		detail = "资源不存在"
	}
	return NewAppError("NOT_FOUND", "未找到", http.StatusNotFound, detail)
}

func Conflict(detail string) *AppError {
	return NewAppError("CONFLICT", "资源冲突", http.StatusConflict, detail)
}

func RateLimited(detail string) *AppError {
	if detail == "" {
		detail = "请求过于频繁，请稍后再试"
	}
	return NewAppError("RATE_LIMITED", "请求过于频繁", http.StatusTooManyRequests, detail)
}

func ProblemFromError(err error, requestID, instance string) ProblemDetails {
	var appErr *AppError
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
