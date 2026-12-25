package httpapi

import (
	"context"
	"encoding/base64"
	"os"
	"strings"

	"github.com/zxecsm/haven/backend/internal/apperr"
)

func searchHostOfTemplate(template string) (string, error) {
	parsed, err := searchSampleURL(template)
	if err != nil {
		return "", err
	}
	host := strings.ToLower(parsed.Host)
	if host == "" {
		host = strings.ToLower(parsed.Hostname())
	}
	return host, nil
}

func (s *serverState) searchUploadIcon(ctx context.Context, userID string, buffer []byte, mime string) (string, error) {
	if len(buffer) == 0 {
		return "", apperr.BadRequest("图标数据为空")
	}
	if len(buffer) > bmkMaxIconBytes {
		return "", apperr.BadRequest("图标不能超过 512KB")
	}
	file, err := s.bmkSaveIconBuffer(ctx, buffer, mime)
	if err != nil {
		return "", err
	}
	if err := s.lib.ClaimBookmarkIconPreview(ctx, userID, file); err != nil {
		return "", err
	}
	return file, nil
}

func (s *serverState) searchFetchIcon(ctx context.Context, userID, template string) (string, string, error) {
	host, err := searchHostOfTemplate(template)
	if err != nil {
		return "", "", err
	}
	allowPrivate := s.bmkAllowPrivateFor(ctx, userID)
	file, err := s.bmkFetchHostIcon(ctx, host, allowPrivate)
	if err != nil {
		return "", "", err
	}
	if file == "" {
		return "", "", apperr.NotFound("没有获取到网站图标，可以手动上传")
	}
	if err := s.lib.ClaimBookmarkIconPreview(ctx, userID, file); err != nil {
		return "", "", err
	}
	preview := ""
	if data, readErr := os.ReadFile(s.paths.BlobPath(file)); readErr == nil {
		mime := s.lib.BlobMime(ctx, file)
		if mime == "" {
			mime = "image/png"
		}
		preview = "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
	}
	return file, preview, nil
}
