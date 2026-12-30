package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/zxecsm/haven/backend/internal/apperr"
)

var (
	fileDispositionEncodedRe = regexp.MustCompile(`(?i)filename\*=UTF-8''([^;]+)`)
	fileDispositionPlainRe   = regexp.MustCompile(`(?i)filename="?([^";]+)"?`)
)

func fileFilenameFromHeaders(headers http.Header, finalURL *url.URL) string {
	disposition := headers.Get("Content-Disposition")
	if matches := fileDispositionEncodedRe.FindStringSubmatch(disposition); len(matches) > 1 {
		if decoded, err := url.PathUnescape(matches[1]); err == nil && decoded != "" {
			return decoded
		}
	}
	if matches := fileDispositionPlainRe.FindStringSubmatch(disposition); len(matches) > 1 {
		if matches[1] != "" {
			return matches[1]
		}
	}
	if finalURL != nil {
		pathname := finalURL.Path
		if decoded, err := url.PathUnescape(pathname); err == nil {
			pathname = decoded
		}
		parts := strings.Split(pathname, "/")
		for i := len(parts) - 1; i >= 0; i-- {
			if parts[i] != "" {
				return parts[i]
			}
		}
	}
	return fmt.Sprintf("download-%d", time.Now().UnixMilli())
}

func (s *serverState) fileMaxOfflineBytes() int64 {
	gb := s.config.Get().Limits.Files.OfflineDownloadGb
	if gb <= 0 {
		gb = 10
	}
	return int64(gb) * 1024 * 1024 * 1024
}

func (s *serverState) fileOfflineDownload(ctx context.Context, userID, rawURL, destRel string, preferredName *string, tctx *taskRunContext) (map[string]any, error) {
	if tctx != nil && tctx.Context != nil {
		ctx = tctx.Context
	}
	dest, err := s.fileResolveExistingDir(ctx, userID, destRel)
	if err != nil {
		return nil, err
	}
	allowPrivate := false
	if s.db != nil && s.db.Users != nil {
		row, err := s.db.Users.FindByID(ctx, userID)
		if err != nil {
			return nil, err
		}
		allowPrivate = userRowIsSuperadmin(row)
	}
	parsed, err := bmkParseHTTPURL(rawURL, true, allowPrivate)
	if err != nil {
		return nil, err
	}
	timeoutSeconds := 20
	if s.config != nil {
		timeoutSeconds = positiveInt(s.config.Get().Files.OfflineDownloadTimeoutSeconds, timeoutSeconds)
	}
	// 总超时同时覆盖拨号/TLS/响应头与响应体读取，避免慢速服务端无限占用任务与临时文件。
	reqCtx := ctx
	var cancel context.CancelFunc
	if timeoutSeconds > 0 {
		reqCtx, cancel = context.WithTimeout(ctx, time.Duration(timeoutSeconds)*time.Second)
		defer cancel()
	}
	request, err := http.NewRequestWithContext(reqCtx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, apperr.BadRequest("URL 格式不正确")
	}
	request.Header.Set("User-Agent", "Mozilla/5.0 (compatible; haven-bot/2.0; +https://github.com/)")
	request.Header.Set("Accept", "*/*")
	request.Header.Set("Accept-Encoding", "identity")
	client := bmkNewSafeClient(allowPrivate, time.Duration(timeoutSeconds)*time.Second)
	resp, err := client.Do(request)
	if err != nil {
		return nil, bmkMapNetworkError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, apperr.BadRequest(fmt.Sprintf("目标站点返回 %d", resp.StatusCode))
	}
	if err := tctx.ThrowIfAborted(); err != nil {
		return nil, err
	}
	finalURL := parsed
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL
	}
	name := ""
	if preferredName != nil {
		name = strings.TrimSpace(*preferredName)
	}
	if name == "" {
		name = fileFilenameFromHeaders(resp.Header, finalURL)
	}
	if err := fileAssertValidName(name); err != nil {
		return nil, err
	}
	if err := fileAssertCanCreateAtWith(dest.Rel, name, dest.AllowConfigDir); err != nil {
		return nil, err
	}
	targetRel, err := fileJoinRelWith(dest.Rel, name, dest.AllowConfigDir)
	if err != nil {
		return nil, err
	}
	target, err := s.fileResolveNewTarget(ctx, userID, targetRel)
	if err != nil {
		return nil, err
	}
	if _, err := os.Lstat(target.Abs); err == nil {
		return nil, apperr.Conflict("同名文件已存在：" + name)
	}

	maxBytes := s.fileMaxOfflineBytes()
	var total int64
	if resp.ContentLength > 0 {
		total = resp.ContentLength
		if total > maxBytes {
			total = maxBytes
		}
	}
	temp, err := s.fileNewTempPath(userID, "offline")
	if err != nil {
		return nil, err
	}
	out, err := os.OpenFile(temp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, err
	}
	success := false
	defer func() {
		if !success {
			_ = os.Remove(temp)
		}
	}()
	var received int64
	buf := make([]byte, 1024*1024)
	for {
		if err := tctx.ThrowIfAborted(); err != nil {
			_ = out.Close()
			return nil, err
		}
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			received += int64(n)
			if received > maxBytes {
				_ = out.Close()
				return nil, apperr.BadRequest("离线文件超过大小上限")
			}
			if _, werr := out.Write(buf[:n]); werr != nil {
				_ = out.Close()
				return nil, werr
			}
			var bytesTotal *int64
			if total > 0 {
				bytesTotal = taskI64Ptr(total)
			}
			tctx.Set(taskProgressUpdate{
				BytesDone: taskI64Ptr(received), BytesTotal: bytesTotal,
				FilesTotal: taskI64Ptr(1), Detail: taskStrPtr("正在下载 " + name),
			})
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			_ = out.Close()
			mapped := bmkMapNetworkError(readErr)
			if mapped != readErr {
				return nil, mapped
			}
			return nil, readErr
		}
	}
	if err := out.Close(); err != nil {
		return nil, err
	}
	if err := tctx.ThrowIfAborted(); err != nil {
		return nil, err
	}
	if err := fileMoveFileExclusive(temp, target.Abs, nil); err != nil {
		if fileIsExistsErr(err) {
			return nil, apperr.Conflict("同名文件已存在：" + name)
		}
		return nil, err
	}
	success = true
	s.fileMarkChanged(userID, target.Rel)
	tctx.Set(taskProgressUpdate{
		FilesDone: taskI64Ptr(1), FilesTotal: taskI64Ptr(1),
		BytesDone: taskI64Ptr(received), Detail: taskStrPtr("下载完成"),
	})
	return map[string]any{"path": target.Rel, "size": received}, nil
}
