package multipart

import (
	"bytes"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zxecsm/haven/backend/internal/apperr"
)

func multipartRequest(t *testing.T, field, filename, mime string, data []byte, extraField string) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	if extraField != "" {
		_ = w.WriteField("note", extraField)
	}
	h := make(map[string][]string)
	h["Content-Disposition"] = []string{`form-data; name="` + field + `"; filename="` + filename + `"`}
	h["Content-Type"] = []string{mime}
	part, err := w.CreatePart(h)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(data)
	_ = w.Close()
	req := httptest.NewRequest(http.MethodPost, "/upload", &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	return req
}

func TestReadSingleFile(t *testing.T) {
	req := multipartRequest(t, "file", "a.png", "image/png", []byte("hello"), "meta")
	form, err := ReadSingleFile(req, Options{FileSize: 1024, MaxFields: 2, SizeMessage: "太大"})
	if err != nil {
		t.Fatal(err)
	}
	if form.File == nil || form.File.Field != "file" || form.File.Filename != "a.png" || form.File.Mime != "image/png" || string(form.File.Buffer) != "hello" {
		t.Fatalf("unexpected file: %+v", form.File)
	}
	if form.Fields["note"] != "meta" {
		t.Fatalf("fields=%+v", form.Fields)
	}

	// 超过大小限制返回业务错误文案
	req = multipartRequest(t, "file", "a.png", "image/png", bytes.Repeat([]byte("x"), 20), "")
	_, err = ReadSingleFile(req, Options{FileSize: 10, SizeMessage: "文件太大"})
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Detail != "文件太大" {
		t.Fatalf("oversize err=%v", err)
	}

	// 无文件
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	_ = w.WriteField("note", "only")
	_ = w.Close()
	req = httptest.NewRequest(http.MethodPost, "/upload", &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	form, err = ReadSingleFile(req, Options{FileSize: 10})
	if err != nil || form.File != nil || form.Fields["note"] != "only" {
		t.Fatalf("no-file form=%+v err=%v", form, err)
	}

	// 非 multipart 请求返回 400 业务错误
	req = httptest.NewRequest(http.MethodPost, "/upload", bytes.NewReader([]byte("{}")))
	req.Header.Set("Content-Type", "application/json")
	_, err = ReadSingleFile(req, Options{FileSize: 10})
	if !errors.As(err, &ae) || ae.Code != "BAD_REQUEST" || ae.Detail != "请求体格式不正确" {
		t.Fatalf("non-multipart err=%v", err)
	}
}
