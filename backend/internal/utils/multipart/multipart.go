// Package multipart 提供流式单文件 multipart 解析（不使用 ParseMultipartForm 缓存整表单）。
package multipart

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/zxecsm/haven/backend/internal/apperr"
)

// File 是解析出的单个上传文件。
type File struct {
	Field    string
	Filename string
	Mime     string
	Buffer   []byte
}

// Form 是解析结果；File 为 nil 表示没有上传文件。
type Form struct {
	Fields map[string]string
	File   *File
}

// Options 控制解析限制。
type Options struct {
	FileSize    int64
	MaxFields   int
	SizeMessage string
	FileFilter  func(field, mime, filename string) bool
}

// ErrAborted 表示客户端在上传过程中断开。
var ErrAborted = errors.New("multipart aborted")

// ReadSingleFile 解析 multipart 表单，最多接受一个符合条件的文件。
func ReadSingleFile(r *http.Request, opts Options) (*Form, error) {
	if opts.MaxFields <= 0 {
		opts.MaxFields = 10
	}
	if opts.SizeMessage == "" {
		opts.SizeMessage = "文件大小超过系统限制"
	}
	if r.Body == nil {
		return nil, apperr.BadRequest("请求体格式不正确")
	}
	reader, err := r.MultipartReader()
	if err != nil {
		if errors.Is(err, http.ErrNotMultipart) {
			return nil, apperr.BadRequest("请求体格式不正确")
		}
		return nil, apperr.BadRequest("请求体格式不正确")
	}
	form := &Form{Fields: map[string]string{}}
	fieldCount := 0
	accepted := false
	exceeded := false
	aborted := false

	for {
		part, err := reader.NextPart()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			aborted = true
			break
		}
		name := part.FormName()
		filename := part.FileName()
		if filename == "" && part.Header.Get("Content-Disposition") != "" && !strings.Contains(part.Header.Get("Content-Disposition"), "filename=") {
			// 普通字段
			data, readErr := io.ReadAll(io.LimitReader(part, 1<<20))
			_ = part.Close()
			if readErr != nil {
				aborted = true
				break
			}
			fieldCount++
			if fieldCount <= opts.MaxFields {
				form.Fields[name] = string(data)
			}
			continue
		}
		mime := part.Header.Get("Content-Type")
		if accepted || (opts.FileFilter != nil && !opts.FileFilter(name, mime, filename)) {
			_, _ = io.Copy(io.Discard, part)
			_ = part.Close()
			continue
		}
		accepted = true
		limit := opts.FileSize
		if limit < 0 {
			limit = 0
		}
		// 多读 1 字节判断是否超限
		data, readErr := io.ReadAll(io.LimitReader(part, limit+1))
		_ = part.Close()
		if readErr != nil {
			aborted = true
			break
		}
		if int64(len(data)) > limit {
			exceeded = true
			_, _ = io.Copy(io.Discard, part)
			continue
		}
		form.File = &File{Field: name, Filename: filename, Mime: mime, Buffer: data}
	}
	if aborted {
		return form, ErrAborted
	}
	if exceeded {
		return nil, apperr.BadRequest(opts.SizeMessage)
	}
	return form, nil
}
