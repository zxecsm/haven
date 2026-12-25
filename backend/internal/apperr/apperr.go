// Package apperr 定义业务错误类型，HTTP 层统一映射为 RFC 9457 problem+json。
package apperr

import "net/http"

// Error 是带稳定 code、标题、HTTP 状态和用户可读 detail 的业务错误。
type Error struct {
	Code   string
	Title  string
	Detail string
	Status int
	Err    error
}

func (e *Error) Error() string {
	if e.Detail != "" {
		return e.Detail
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return e.Title
}

func (e *Error) Unwrap() error { return e.Err }

// New 构造业务错误。
func New(code, title string, status int, detail string) *Error {
	return &Error{Code: code, Title: title, Status: status, Detail: detail}
}

func BadRequest(detail string) *Error {
	return New("BAD_REQUEST", "请求参数不合法", http.StatusBadRequest, detail)
}

func BadRequestCode(detail, code string) *Error {
	return New(code, "请求参数不合法", http.StatusBadRequest, detail)
}

func ValidationFailed(detail string) *Error {
	return New("VALIDATION_FAILED", "请求参数不合法", http.StatusBadRequest, detail)
}

func Unauthorized(detail string) *Error {
	if detail == "" {
		detail = "请先登录"
	}
	return New("AUTH_REQUIRED", "未登录", http.StatusUnauthorized, detail)
}

func Forbidden(detail string) *Error {
	if detail == "" {
		detail = "没有权限执行该操作"
	}
	return New("FORBIDDEN", "禁止访问", http.StatusForbidden, detail)
}

func NotFound(detail string) *Error {
	if detail == "" {
		detail = "资源不存在"
	}
	return New("NOT_FOUND", "未找到", http.StatusNotFound, detail)
}

func Conflict(detail string) *Error {
	return New("CONFLICT", "资源冲突", http.StatusConflict, detail)
}

func RateLimited(detail string) *Error {
	if detail == "" {
		detail = "请求过于频繁，请稍后再试"
	}
	return New("RATE_LIMITED", "请求过于频繁", http.StatusTooManyRequests, detail)
}
