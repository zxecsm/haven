package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

var (
	noteCodeBlockRe    = regexp.MustCompile("(?s)```.*?```")
	noteInlineCodeRe   = regexp.MustCompile("`[^`]*`")
	noteImageRe        = regexp.MustCompile(`!\[([^\]]*)\]\([^)]*\)`)
	noteLinkRe         = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	noteMarkupRe       = regexp.MustCompile(`[#>*_~\-+]`)
	noteFrontmatterRe  = regexp.MustCompile("(?s)^---\\r?\\n(.*?)\\r?\\n---\\r?\\n?")
	noteFrontmatterSep = regexp.MustCompile(`\r?\n`)
	noteTagsInlineRe   = regexp.MustCompile(`^\[(.*)\]$`)
	noteTagsLineRe     = regexp.MustCompile(`[,，]`)
)

func noteIsSpaceRune(r rune) bool {
	return unicode.IsSpace(r) || r == '\uFEFF'
}

func noteTrimSpace(s string) string {
	return strings.TrimFunc(s, noteIsSpaceRune)
}

func noteCollapseSpaces(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range s {
		if noteIsSpaceRune(r) {
			if !space {
				b.WriteByte(' ')
				space = true
			}
			continue
		}
		b.WriteRune(r)
		space = false
	}
	return b.String()
}

// noteToExcerpt 去掉常见 Markdown 标记，生成列表页用的纯文本摘要。
func noteToExcerpt(markdown string, maxLength int) string {
	plain := noteCodeBlockRe.ReplaceAllString(markdown, " ")
	plain = noteInlineCodeRe.ReplaceAllString(plain, " ")
	plain = noteImageRe.ReplaceAllString(plain, "${1}")
	plain = noteLinkRe.ReplaceAllString(plain, "${1}")
	plain = noteMarkupRe.ReplaceAllString(plain, " ")
	plain = strings.TrimSpace(noteCollapseSpaces(plain))
	if jsLength(plain) > maxLength {
		return truncateString(plain, maxLength) + "…"
	}
	return plain
}

// noteEscapeLike 转义 LIKE 查询里的通配符。
func noteEscapeLike(input string) string {
	var b strings.Builder
	b.Grow(len(input))
	for _, r := range input {
		if r == '\\' || r == '%' || r == '_' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// noteTokenizeQuery 把搜索词按空白切分并保序去重。
func noteTokenizeQuery(query string) []string {
	fields := strings.FieldsFunc(query, noteIsSpaceRune)
	seen := make(map[string]bool, len(fields))
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if f == "" || seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
	}
	return out
}

// noteNormalizeTags 标签规范化：去空白、去重、限长、限数量。
func noteNormalizeTags(names []string) []string {
	seen := make(map[string]bool, len(names))
	unique := make([]string, 0, len(names))
	for _, raw := range names {
		name := noteTrimSpace(raw)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		unique = append(unique, name)
	}
	out := make([]string, 0, len(unique))
	for _, name := range unique {
		if len(out) >= 20 {
			break
		}
		out = append(out, truncateString(name, 32))
	}
	return out
}

func noteTagsEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	left := append([]string(nil), a...)
	right := append([]string(nil), b...)
	sort.Strings(left)
	sort.Strings(right)
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func noteJSONString(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "null"
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

func noteISOTime(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}

func noteEncodeDraftTags(tags []string) string {
	return noteJSONString(noteNormalizeTags(tags))
}

func noteDecodeDraftTags(raw string) []string {
	var parsed any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return []string{}
	}
	arr, ok := parsed.([]any)
	if !ok {
		return []string{}
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func noteSafeFileName(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r == '\\' || r == '/' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|' || r < 0x20 {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.TrimSpace(noteCollapseSpaces(b.String()))
	cleaned = truncateString(cleaned, 120)
	if cleaned == "" {
		return "未命名笔记"
	}
	return cleaned
}

func noteUniqueFileName(name string, used map[string]bool) string {
	safe := noteSafeFileName(name)
	candidate := safe + ".md"
	index := 1
	for used[strings.ToLower(candidate)] {
		index++
		candidate = safe + " (" + strconv.Itoa(index) + ").md"
	}
	used[strings.ToLower(candidate)] = true
	return candidate
}

func noteStripQuotes(value string) string {
	if len(value) > 0 && (value[0] == '"' || value[0] == '\'') {
		value = value[1:]
	}
	if len(value) > 0 && (value[len(value)-1] == '"' || value[len(value)-1] == '\'') {
		value = value[:len(value)-1]
	}
	return strings.TrimSpace(value)
}

func noteParseTagItem(item string) string {
	return noteStripQuotes(strings.TrimSpace(item))
}

type parsedMarkdown struct {
	Title   string
	Tags    []string
	Content string
}

// noteParseMarkdownFile 解析可选的 YAML frontmatter，只识别 title/tags，正文原样保留。
func noteParseMarkdownFile(raw string) parsedMarkdown {
	text := strings.TrimPrefix(raw, "\uFEFF")
	match := noteFrontmatterRe.FindStringSubmatchIndex(text)
	if match == nil {
		return parsedMarkdown{Title: "", Tags: []string{}, Content: text}
	}
	meta := text[match[2]:match[3]]
	content := text[match[1]:]
	title := ""
	tags := make([]string, 0)
	for _, line := range noteFrontmatterSep.Split(meta, -1) {
		separator := strings.Index(line, ":")
		if separator < 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:separator]))
		value := strings.TrimSpace(line[separator+1:])
		if key == "title" {
			title = noteStripQuotes(value)
		}
		if key == "tags" {
			if jsonMatch := noteTagsInlineRe.FindStringSubmatch(value); jsonMatch != nil {
				for _, item := range strings.Split(jsonMatch[1], ",") {
					if tag := noteParseTagItem(item); tag != "" {
						tags = append(tags, tag)
					}
				}
			} else {
				for _, item := range noteTagsLineRe.Split(value, -1) {
					if tag := noteParseTagItem(item); tag != "" {
						tags = append(tags, tag)
					}
				}
			}
		}
	}
	return parsedMarkdown{Title: title, Tags: tags, Content: content}
}

func noteExtractMarkdownFallback(name string) string {
	last := -1
	for i, r := range name {
		if r == '/' || r == '\\' {
			last = i + len(string(r))
		}
	}
	base := name
	if last >= 0 && last <= len(name) {
		base = name[last:]
	}
	if len(base) >= 3 && strings.EqualFold(base[len(base)-3:], ".md") {
		base = base[:len(base)-3]
	}
	return base
}

func noteUniqueStrings(ids []string) []string {
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func noteFloorDiv64(a, b int64) int64 {
	if a >= 0 {
		return a / b
	}
	return -((-a + b - 1) / b)
}

// ---------------------------------------------------------------------------
// Notes cursors
// ---------------------------------------------------------------------------

func noteEncodeCursor(sortOrder, updatedAt int64, id string) string {
	raw := strconv.FormatInt(sortOrder, 10) + "." + strconv.FormatInt(updatedAt, 10) + "." + id
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func noteDecodeCursor(raw string) (*noteCursor, error) {
	if raw == "" {
		return nil, nil
	}
	bytesValue, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, apperr.BadRequest("分页游标无效")
	}
	parts := strings.Split(string(bytesValue), ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil, apperr.BadRequest("分页游标无效")
	}
	sortOrder, err1 := strconv.ParseInt(parts[0], 10, 64)
	updatedAt, err2 := strconv.ParseInt(parts[1], 10, 64)
	if err1 != nil || err2 != nil || !id.IsUlid(parts[2]) {
		return nil, apperr.BadRequest("分页游标无效")
	}
	return &noteCursor{SortOrder: float64(sortOrder), UpdatedAt: float64(updatedAt), ID: parts[2]}, nil
}

func noteEncodeSearchCursor(offset int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte("search:" + strconv.FormatInt(offset, 10)))
}

func noteDecodeSearchCursor(raw string) (int64, error) {
	if raw == "" {
		return 0, nil
	}
	bytesValue, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return 0, apperr.BadRequest("分页游标无效")
	}
	text := string(bytesValue)
	if !strings.HasPrefix(text, "search:") {
		return 0, apperr.BadRequest("分页游标无效")
	}
	value := noteJSNumberFromString(text[len("search:"):])
	if math.IsNaN(value) || math.IsInf(value, 0) || math.Trunc(value) != value || value < 0 {
		return 0, apperr.BadRequest("分页游标无效")
	}
	return int64(value), nil
}

func noteEncodeTrashCursor(offset int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte("trash:" + strconv.FormatInt(offset, 10)))
}

func noteDecodeTrashCursor(raw string) (int64, error) {
	if raw == "" {
		return 0, nil
	}
	bytesValue, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return 0, apperr.BadRequest("回收站游标无效")
	}
	text := string(bytesValue)
	if !strings.HasPrefix(text, "trash:") {
		return 0, apperr.BadRequest("回收站游标无效")
	}
	value := noteJSNumberFromString(text[len("trash:"):])
	if math.IsNaN(value) || math.IsInf(value, 0) || math.Trunc(value) != value || value < 0 {
		return 0, apperr.BadRequest("回收站游标无效")
	}
	return int64(value), nil
}
