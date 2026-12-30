package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	adminLogMaxStatsBytes  = 16 * 1024 * 1024
	adminLogLiveTailBytes  = 512 * 1024
	adminLogInitialTailLen = 1024 * 1024
)

type adminLogEntry struct {
	ID         string         `json:"id"`
	Time       int64          `json:"time"`
	Level      string         `json:"level"`
	Msg        string         `json:"msg"`
	RequestID  string         `json:"requestId,omitempty"`
	UserID     string         `json:"userId,omitempty"`
	Device     string         `json:"device,omitempty"`
	UserAgent  string         `json:"userAgent,omitempty"`
	Method     string         `json:"method,omitempty"`
	URL        string         `json:"url,omitempty"`
	Status     *int           `json:"status,omitempty"`
	DurationMs *float64       `json:"durationMs,omitempty"`
	Data       map[string]any `json:"data"`
}

type adminLogResult struct {
	Items      []adminLogEntry `json:"items"`
	HasMore    bool            `json:"hasMore"`
	NextBefore *int64          `json:"nextBefore"`
}

type adminLogStatsResult struct {
	Files     int   `json:"files"`
	Size      int64 `json:"size"`
	Errors1h  int   `json:"errors1h"`
	Errors24h int   `json:"errors24h"`
}

type adminLogQuery struct {
	After  *int64
	Before *int64
	Levels []string
	Q      string
	Limit  int
}

type adminLogFile struct {
	path  string
	name  string
	size  int64
	mtime int64
}

var adminLogRequestMessages = map[string]bool{
	"request completed": true,
	"request errored":   true,
	"request aborted":   true,
}

var adminLogIgnoredDataKeys = map[string]bool{
	"level":        true,
	"time":         true,
	"pid":          true,
	"hostname":     true,
	"app":          true,
	"msg":          true,
	"req":          true,
	"res":          true,
	"err":          true,
	"error":        true,
	"responseTime": true,
	"requestId":    true,
	"userId":       true,
	"device":       true,
	"userAgent":    true,
	"method":       true,
	"url":          true,
	"status":       true,
	"durationMs":   true,
	"ip":           true,
}

var adminLogLevelNames = map[int]string{
	10: "trace",
	20: "debug",
	30: "info",
	40: "warn",
	50: "error",
	60: "fatal",
}

func adminParseZodInt(raw, field string, min, max int, hasMin, hasMax bool) (int, error) {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0, fieldError(field, "无效输入：期望数字")
	}
	if hasMin && value < min {
		return 0, fieldError(field, fmt.Sprintf("数值过小：期望 number >=%d", min))
	}
	if hasMax && value > max {
		return 0, fieldError(field, fmt.Sprintf("数值过大：期望 number <=%d", max))
	}
	return value, nil
}

func parseAdminLogQuery(c *gin.Context) (adminLogQuery, error) {
	values := c.Request.URL.Query()
	out := adminLogQuery{Limit: 100}
	if raw := values.Get("after"); raw != "" {
		n, err := adminParseZodInt(raw, "after", 0, 0, true, false)
		if err != nil {
			return out, err
		}
		v := int64(n)
		out.After = &v
	}
	if raw := values.Get("before"); raw != "" {
		n, err := adminParseZodInt(raw, "before", 0, 0, true, false)
		if err != nil {
			return out, err
		}
		v := int64(n)
		out.Before = &v
	}
	if raw, ok := values["levels"]; ok && len(raw) > 0 {
		trimmed := strings.TrimSpace(raw[0])
		if err := checkStringRange(trimmed, "levels", 0, 100, "", ""); err != nil {
			return out, err
		}
		for _, item := range strings.Split(trimmed, ",") {
			if part := strings.TrimSpace(item); part != "" {
				out.Levels = append(out.Levels, part)
			}
		}
	}
	if raw := values.Get("q"); raw != "" {
		trimmed := strings.TrimSpace(raw)
		if err := checkStringRange(trimmed, "q", 0, 200, "", ""); err != nil {
			return out, err
		}
		out.Q = trimmed
	}
	if raw := values.Get("limit"); raw != "" {
		n, err := adminParseZodInt(raw, "limit", 1, 200, true, true)
		if err != nil {
			return out, err
		}
		out.Limit = n
	}
	return out, nil
}

func adminListLogFiles(dir string) []adminLogFile {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	files := make([]adminLogFile, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".log") {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.IsDir() {
			continue
		}
		files = append(files, adminLogFile{
			path:  filepath.Join(dir, entry.Name()),
			name:  entry.Name(),
			size:  info.Size(),
			mtime: info.ModTime().UnixMilli(),
		})
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].mtime > files[j].mtime })
	return files
}

func adminReadLogTail(path string, maxBytes int64) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return ""
	}
	size := info.Size()
	length := maxBytes
	if length > size {
		length = size
	}
	if length <= 0 {
		return ""
	}
	buf := make([]byte, length)
	n, err := file.ReadAt(buf, size-length)
	if err != nil && err != io.EOF {
		return ""
	}
	text := string(buf[:n])
	if size > length {
		if idx := strings.IndexByte(text, '\n'); idx >= 0 {
			return text[idx+1:]
		}
	}
	return text
}

func adminReadLogHead(path string, maxBytes int64) string {
	if maxBytes <= 0 {
		return ""
	}
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxBytes))
	if err != nil {
		return ""
	}
	return string(data)
}

func adminAsMap(value any) map[string]any {
	if m, ok := value.(map[string]any); ok {
		return m
	}
	return nil
}

func adminAsString(value any) string {
	if s, ok := value.(string); ok {
		return s
	}
	return ""
}

func adminAsFloat(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func adminCompactError(value any) map[string]any {
	if value == nil {
		return nil
	}
	if s, ok := value.(string); ok {
		if s == "" {
			return nil
		}
		return map[string]any{"message": s}
	}
	if _, ok := value.(map[string]any); !ok {
		return map[string]any{"message": fmt.Sprint(value)}
	}
	raw := value.(map[string]any)
	compact := make(map[string]any)
	if s := adminAsString(raw["type"]); s != "" {
		compact["type"] = s
	} else if s := adminAsString(raw["name"]); s != "" {
		compact["type"] = s
	}
	if s := adminAsString(raw["message"]); s != "" {
		compact["message"] = s
	}
	if code, ok := raw["code"]; ok {
		switch c := code.(type) {
		case string:
			if c != "" {
				compact["code"] = c
			}
		case float64:
			compact["code"] = c
		}
	}
	if s := adminAsString(raw["stack"]); s != "" {
		compact["stack"] = s
	}
	if len(compact) == 0 {
		return nil
	}
	return compact
}

func adminCompactRecord(value any) map[string]any {
	m := adminAsMap(value)
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func adminParseLogTime(value any) int64 {
	if n, ok := adminAsFloat(value); ok {
		return int64(n)
	}
	if s, ok := value.(string); ok {
		s = strings.TrimSpace(s)
		if s == "" {
			return 0
		}
		if n, err := strconv.ParseFloat(s, 64); err == nil {
			return int64(n)
		}
		for _, layout := range []string{
			time.RFC3339Nano,
			"2006-01-02T15:04:05.000Z0700",
			"2006-01-02T15:04:05Z0700",
			"2006-01-02T15:04:05.000Z07:00",
		} {
			if t, err := time.Parse(layout, s); err == nil {
				return t.UnixMilli()
			}
		}
	}
	return 0
}

func adminNormalizeLogLevel(value any) string {
	if n, ok := adminAsFloat(value); ok {
		if name, exists := adminLogLevelNames[int(n)]; exists {
			return name
		}
		return "info"
	}
	if s, ok := value.(string); ok {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "trace":
			return "trace"
		case "debug":
			return "debug"
		case "info":
			return "info"
		case "warn", "warning":
			return "warn"
		case "error", "dpanic", "panic":
			return "error"
		case "fatal":
			return "fatal"
		case "silent":
			return "silent"
		}
		if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
			if name, exists := adminLogLevelNames[n]; exists {
				return name
			}
		}
	}
	return "info"
}

func adminNormalizeLogLine(line, fileName string, lineNumber int) *adminLogEntry {
	var raw map[string]any
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return nil
	}
	logTime := adminParseLogTime(raw["time"])
	if logTime == 0 {
		return nil
	}
	req := adminAsMap(raw["req"])
	res := adminAsMap(raw["res"])
	var errValue any = raw["err"]
	if errValue == nil {
		errValue = raw["error"]
	}
	compactErr := adminCompactError(errValue)

	data := make(map[string]any)
	for key, value := range raw {
		if adminLogIgnoredDataKeys[key] || value == nil {
			continue
		}
		data[key] = value
	}
	if query := adminCompactRecord(req["query"]); query != nil {
		data["query"] = query
	}
	if params := adminCompactRecord(req["params"]); params != nil {
		data["params"] = params
	}
	ip := ""
	if s := adminAsString(req["ip"]); s != "" {
		ip = s
	} else if s := adminAsString(req["remoteAddress"]); s != "" {
		ip = s
	} else if s := adminAsString(raw["ip"]); s != "" {
		ip = s
	}
	if ip != "" {
		data["ip"] = ip
	}
	if compactErr != nil {
		data["err"] = compactErr
	}

	rawMessage := adminAsString(raw["msg"])
	errorMessage := adminAsString(compactErr["message"])
	msg := rawMessage
	if adminLogRequestMessages[rawMessage] {
		msg = errorMessage
	} else if msg == "" {
		msg = errorMessage
	}

	entry := &adminLogEntry{
		ID:        fmt.Sprintf("%s:%d:%d", fileName, lineNumber, logTime),
		Time:      logTime,
		Level:     adminNormalizeLogLevel(raw["level"]),
		Msg:       msg,
		RequestID: adminAsString(raw["requestId"]),
		UserID:    adminAsString(raw["userId"]),
		Device:    adminAsString(raw["device"]),
		UserAgent: adminAsString(raw["userAgent"]),
		Method:    adminAsString(raw["method"]),
		URL:       adminAsString(raw["url"]),
		Data:      data,
	}
	if entry.RequestID == "" {
		entry.RequestID = adminAsString(req["id"])
	}
	if entry.Method == "" {
		entry.Method = adminAsString(req["method"])
	}
	if entry.URL == "" {
		entry.URL = adminAsString(req["url"])
	}
	if statusVal, ok := adminAsFloat(raw["status"]); ok && statusVal != 0 {
		status := int(statusVal)
		entry.Status = &status
	} else if statusVal, ok := adminAsFloat(res["statusCode"]); ok {
		status := int(statusVal)
		entry.Status = &status
	}
	if durationVal, ok := adminAsFloat(raw["durationMs"]); ok {
		entry.DurationMs = &durationVal
	} else if durationVal, ok := adminAsFloat(raw["responseTime"]); ok {
		entry.DurationMs = &durationVal
	}
	return entry
}

func adminParseLogText(text, fileName string, offset int) []adminLogEntry {
	entries := make([]adminLogEntry, 0)
	lines := strings.Split(text, "\n")
	for index, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if entry := adminNormalizeLogLine(line, fileName, offset+index); entry != nil {
			entries = append(entries, *entry)
		}
	}
	return entries
}

func adminLogMatches(entry adminLogEntry, query adminLogQuery) bool {
	if query.After != nil && entry.Time <= *query.After {
		return false
	}
	if query.Before != nil && entry.Time >= *query.Before {
		return false
	}
	if len(query.Levels) > 0 {
		matched := false
		for _, level := range query.Levels {
			if entry.Level == level {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if query.Q != "" {
		// 旧实现使用空白拼接后忽略大小写包含匹配
		status := ""
		if entry.Status != nil {
			status = strconv.Itoa(*entry.Status)
		}
		duration := ""
		if entry.DurationMs != nil {
			duration = strconv.FormatFloat(*entry.DurationMs, 'f', -1, 64)
		}
		dataJSON, _ := json.Marshal(entry.Data)
		parts := []string{
			entry.Msg, entry.Level, entry.Method, entry.URL, entry.RequestID,
			entry.UserID, entry.Device, entry.UserAgent, status, duration, string(dataJSON),
		}
		haystack := make([]string, 0, len(parts))
		for _, part := range parts {
			if part != "" {
				haystack = append(haystack, part)
			}
		}
		joined := strings.ToLower(strings.Join(haystack, " "))
		if !strings.Contains(joined, strings.ToLower(query.Q)) {
			return false
		}
	}
	return true
}

func queryAdminLogs(dir string, query adminLogQuery) adminLogResult {
	result := adminLogResult{Items: make([]adminLogEntry, 0), HasMore: false, NextBefore: nil}
	files := adminListLogFiles(dir)
	if len(files) == 0 {
		return result
	}
	live := query.After != nil
	entries := make([]adminLogEntry, 0)
	hasMore := false
	scanned := int64(0)
	for _, file := range files {
		if len(entries) >= query.Limit+1 {
			break
		}
		tailOnly := live || query.Before == nil
		var text string
		if tailOnly {
			maxBytes := int64(adminLogInitialTailLen)
			if live {
				maxBytes = adminLogLiveTailBytes
			}
			text = adminReadLogTail(file.path, maxBytes)
			if file.size > maxBytes {
				hasMore = true
			}
		} else {
			remaining := int64(adminLogMaxStatsBytes) - scanned
			if remaining <= 0 {
				hasMore = true
				break
			}
			if file.size > remaining {
				text = adminReadLogHead(file.path, remaining)
				hasMore = true
			} else {
				raw, err := os.ReadFile(file.path)
				if err != nil {
					continue
				}
				text = string(raw)
			}
		}
		scanned += int64(len(text))
		entries = append(entries, adminParseLogText(text, file.name, 0)...)
		if scanned >= adminLogMaxStatsBytes {
			hasMore = true
			break
		}
	}
	filtered := make([]adminLogEntry, 0, len(entries))
	for _, entry := range entries {
		if adminLogMatches(entry, query) {
			filtered = append(filtered, entry)
		}
	}
	sort.SliceStable(filtered, func(i, j int) bool { return filtered[i].Time > filtered[j].Time })
	if len(filtered) > query.Limit+1 {
		filtered = filtered[:query.Limit+1]
	}
	items := filtered
	if len(items) > query.Limit {
		items = items[:query.Limit]
	}
	var nextBefore *int64
	var lastTime int64
	for i := range items {
		if i == 0 || items[i].Time < lastTime {
			lastTime = items[i].Time
		}
	}
	if len(items) > 0 {
		v := lastTime
		nextBefore = &v
	}
	hasMoreResult := len(filtered) > query.Limit || hasMore
	if hasMoreResult && nextBefore == nil {
		var oldest *int64
		for i := range entries {
			if oldest == nil || entries[i].Time < *oldest {
				v := entries[i].Time
				oldest = &v
			}
		}
		if oldest != nil {
			nextBefore = oldest
		} else {
			hasMoreResult = false
		}
	}
	result.Items = items
	result.HasMore = hasMoreResult
	result.NextBefore = nextBefore
	return result
}

func adminLogStatsForDir(dir string) adminLogStatsResult {
	now := time.Now().UnixMilli()
	files := adminListLogFiles(dir)
	out := adminLogStatsResult{Files: len(files)}
	for _, file := range files {
		out.Size += file.size
	}
	scanned := int64(0)
	for _, file := range files {
		if now-file.mtime > 24*60*60*1000 {
			continue
		}
		if scanned >= adminLogMaxStatsBytes {
			break
		}
		raw, err := os.ReadFile(file.path)
		if err != nil {
			continue
		}
		text := string(raw)
		scanned += int64(len(text))
		for _, entry := range adminParseLogText(text, file.name, 0) {
			if entry.Level != "error" && entry.Level != "fatal" {
				continue
			}
			if entry.Time >= now-24*60*60*1000 {
				out.Errors24h++
			}
			if entry.Time >= now-60*60*1000 {
				out.Errors1h++
			}
		}
	}
	return out
}

func (s *serverState) handleAdminLogs(c *gin.Context) {
	query, err := parseAdminLogQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, queryAdminLogs(s.paths.LogsDir, query))
}

func (s *serverState) handleAdminLogStats(c *gin.Context) {
	c.JSON(http.StatusOK, adminLogStatsForDir(s.paths.LogsDir))
}

// CleanupLogs 清理超过保留天数的 .log 文件（启动/定时清理使用）。
func CleanupLogs(dir string, retentionDays int) int {
	return cleanupAdminLogs(dir, retentionDays)
}

// cleanupAdminLogs 清理超过保留天数的 .log 文件（启动/定时清理使用）。
func cleanupAdminLogs(dir string, retentionDays int) int {
	if retentionDays <= 0 {
		retentionDays = 14
	}
	cutoff := time.Now().UnixMilli() - int64(retentionDays)*24*60*60*1000
	removed := 0
	for _, file := range adminListLogFiles(dir) {
		if file.mtime < cutoff {
			if os.Remove(file.path) == nil {
				removed++
			}
		}
	}
	return removed
}
