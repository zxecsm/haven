package httpapi

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/utils/id"
)

// noteQueryObject 把 url.Values 转成近似 Express 的 req.query 对象。
func noteQueryObject(c *gin.Context) map[string]any {
	out := map[string]any{}
	if c.Request == nil || c.Request.URL == nil {
		return out
	}
	for k, values := range c.Request.URL.Query() {
		if len(values) == 1 {
			out[k] = values[0]
			continue
		}
		if len(values) > 1 {
			arr := make([]any, len(values))
			for i, v := range values {
				arr[i] = v
			}
			out[k] = arr
		}
	}
	return out
}

func noteFormatZodNumber(n float64) string {
	if n == math.Trunc(n) && math.Abs(n) <= 1e15 {
		return strconv.FormatInt(int64(n), 10)
	}
	return strconv.FormatFloat(n, 'g', -1, 64)
}

func noteJSNumberFromString(s string) float64 {
	t := noteTrimSpace(s)
	if t == "" {
		return 0
	}
	switch t {
	case "Infinity", "+Infinity":
		return math.Inf(1)
	case "-Infinity":
		return math.Inf(-1)
	}
	lower := strings.ToLower(t)
	if lower == "nan" || strings.Contains(lower, "inf") {
		return math.NaN()
	}
	if len(t) > 2 && t[0] == '0' {
		switch t[1] {
		case 'x', 'X':
			n, err := strconv.ParseUint(t[2:], 16, 64)
			if err != nil {
				return math.NaN()
			}
			return float64(n)
		case 'b', 'B':
			n, err := strconv.ParseUint(t[2:], 2, 64)
			if err != nil {
				return math.NaN()
			}
			return float64(n)
		case 'o', 'O':
			n, err := strconv.ParseUint(t[2:], 8, 64)
			if err != nil {
				return math.NaN()
			}
			return float64(n)
		}
	}
	f, err := strconv.ParseFloat(t, 64)
	if err != nil {
		return math.NaN()
	}
	return f
}

func noteCoerceZodNumber(v any) float64 {
	switch x := v.(type) {
	case nil:
		return 0
	case bool:
		if x {
			return 1
		}
		return 0
	case string:
		return noteJSNumberFromString(x)
	case json.Number:
		f, _ := x.Float64()
		return f
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case int32:
		return float64(x)
	case []any:
		if len(x) == 0 {
			return 0
		}
		if len(x) == 1 {
			return noteCoerceZodNumber(x[0])
		}
		return math.NaN()
	default:
		return math.NaN()
	}
}

func noteParseStrictNumber(field string, v any) (float64, error) {
	switch x := v.(type) {
	case json.Number:
		f, _ := x.Float64()
		return f, nil
	case float64:
		return x, nil
	case float32:
		return float64(x), nil
	case int:
		return float64(x), nil
	case int64:
		return float64(x), nil
	case int32:
		return float64(x), nil
	default:
		return 0, invalidTypeError(field, "数字", v, true)
	}
}

func noteValidateZodNumber(field string, n float64, requireInt bool, min *float64, minInclusive bool, max *float64) error {
	if math.IsNaN(n) {
		return fieldError(field, "无效输入：期望 数字，实际接收 NaN")
	}
	if math.IsInf(n, 0) {
		return fieldError(field, "无效输入：期望 数字，实际接收 数字")
	}
	if requireInt && (math.Trunc(n) != n || math.Abs(n) > 9007199254740991) {
		return fieldError(field, "无效输入：期望 int，实际接收 数字")
	}
	if min != nil {
		if minInclusive {
			if n < *min {
				return fieldError(field, fmt.Sprintf("数值过小：期望 number >=%s", noteFormatZodNumber(*min)))
			}
		} else if n <= *min {
			return fieldError(field, fmt.Sprintf("数值过小：期望 number >%s", noteFormatZodNumber(*min)))
		}
	}
	if max != nil && n > *max {
		return fieldError(field, fmt.Sprintf("数值过大：期望 number <=%s", noteFormatZodNumber(*max)))
	}
	return nil
}

func noteNumberBounds(min, max float64) (*float64, *float64) {
	return &min, &max
}

// noteParseCoercedNumber 处理 z.coerce.number()。
func noteParseCoercedNumber(field string, v any, requireInt bool, min *float64, minInclusive bool, max *float64) (int64, error) {
	n := noteCoerceZodNumber(v)
	if err := noteValidateZodNumber(field, n, requireInt, min, minInclusive, max); err != nil {
		return 0, err
	}
	return int64(n), nil
}

// noteParseStrictInt 处理 z.number().int()...（不 coerce）。
func noteParseStrictInt(field string, v any, min *float64, minInclusive bool, max *float64) (int64, error) {
	n, err := noteParseStrictNumber(field, v)
	if err != nil {
		return 0, err
	}
	if err := noteValidateZodNumber(field, n, true, min, minInclusive, max); err != nil {
		return 0, err
	}
	return int64(n), nil
}

func noteOptionalString(obj map[string]any, field string, min, max int, minMsg, maxMsg string, trim bool) (string, bool, error) {
	raw, present, err := zString(obj, field, false)
	if err != nil {
		return "", false, err
	}
	if !present {
		return "", false, nil
	}
	value := raw
	if trim {
		value = noteTrimSpace(value)
	}
	if err := checkStringRange(value, field, min, max, minMsg, maxMsg); err != nil {
		return "", true, err
	}
	return value, true, nil
}

func noteRequiredString(obj map[string]any, field string, min, max int, minMsg, maxMsg string, trim bool) (string, error) {
	raw, _, err := zString(obj, field, true)
	if err != nil {
		return "", err
	}
	value := raw
	if trim {
		value = noteTrimSpace(value)
	}
	if err := checkStringRange(value, field, min, max, minMsg, maxMsg); err != nil {
		return "", err
	}
	return value, nil
}

func noteParseUlidValue(field string, v any) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", invalidTypeError(field, "string", v, true)
	}
	if !id.IsUlid(s) {
		return "", fieldError(field, "ID 格式不正确")
	}
	return s, nil
}

func noteOptionalUlid(obj map[string]any, field string) (*string, bool, error) {
	v, present := obj[field]
	if !present {
		return nil, false, nil
	}
	if v == nil {
		return nil, true, nil
	}
	s, err := noteParseUlidValue(field, v)
	if err != nil {
		return nil, true, err
	}
	return &s, true, nil
}

func noteNullishUlid(obj map[string]any, field string) (triString, error) {
	v, present := obj[field]
	if !present {
		return triString{}, nil
	}
	if v == nil {
		return triString{Present: true, Value: nil}, nil
	}
	s, err := noteParseUlidValue(field, v)
	if err != nil {
		return triString{}, err
	}
	return triString{Present: true, Value: &s}, nil
}

func noteRequiredUlid(obj map[string]any, field string) (string, error) {
	v, present := obj[field]
	if !present {
		return "", invalidTypeError(field, "string", nil, false)
	}
	return noteParseUlidValue(field, v)
}

func noteParseTagsValue(v any, field string) ([]string, error) {
	arr, ok := v.([]any)
	if !ok {
		return nil, invalidTypeError(field, "数组", v, true)
	}
	if len(arr) > 20 {
		return nil, fieldError(field, "数值过大：期望 array <=20 项")
	}
	out := make([]string, 0, len(arr))
	for i, item := range arr {
		f := fmt.Sprintf("%s.%d", field, i)
		raw, ok := item.(string)
		if !ok {
			return nil, invalidTypeError(f, "string", item, true)
		}
		value := noteTrimSpace(raw)
		if err := checkStringRange(value, f, 1, 32, "", ""); err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, nil
}

func (s *serverState) noteBulkLimit() int {
	limit := s.config.Get().Limits.Bulk
	if limit <= 0 {
		limit = 5000
	}
	return limit
}

// noteParseBulkIDList 解析 { field: z.array(ulid).min(1) + withBulkLimit }。
func (s *serverState) noteParseBulkIDList(obj map[string]any, field string) ([]string, error) {
	v, present := obj[field]
	if !present {
		return nil, invalidTypeError(field, "数组", nil, false)
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, invalidTypeError(field, "数组", v, true)
	}
	out := make([]string, 0, len(arr))
	for i, item := range arr {
		f := fmt.Sprintf("%s.%d", field, i)
		raw, ok := item.(string)
		if !ok {
			return nil, invalidTypeError(f, "string", item, true)
		}
		if !id.IsUlid(raw) {
			return nil, fieldError(f, "ID 格式不正确")
		}
		out = append(out, raw)
	}
	if len(arr) < 1 {
		return nil, fieldError(field, "数值过小：期望 array >=1 项")
	}
	if limit := s.noteBulkLimit(); len(arr) > limit {
		return nil, fieldError(field, fmt.Sprintf("一次最多操作 %d 项", limit))
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Notes schema parsers
// ---------------------------------------------------------------------------

func parseNoteListQuery(c *gin.Context) (*noteListQuery, error) {
	obj := noteQueryObject(c)
	out := &noteListQuery{}

	q, present, err := noteOptionalString(obj, "q", 0, 200, "", "", true)
	if err != nil {
		return nil, err
	}
	if present {
		out.Q = q
	}

	notebookID, _, err := noteOptionalUlid(obj, "notebookId")
	if err != nil {
		return nil, err
	}
	out.NotebookID = notebookID

	tag, present, err := noteOptionalString(obj, "tag", 1, 32, "", "", true)
	if err != nil {
		return nil, err
	}
	if present {
		out.Tag = tag
	}

	cursor, _, err := zString(obj, "cursor", false)
	if err != nil {
		return nil, err
	}
	if cursor != "" {
		if err := checkStringRange(cursor, "cursor", 0, 200, "", ""); err != nil {
			return nil, err
		}
	}
	out.Cursor = cursor

	if v, present := obj["limit"]; present {
		min, max := noteNumberBounds(1, 100)
		limit, err := noteParseCoercedNumber("limit", v, true, min, true, max)
		if err != nil {
			return nil, err
		}
		out.Limit = limit
	} else {
		out.Limit = 20
	}
	return out, nil
}

func parseTreeChildrenQuery(c *gin.Context) (*treeChildrenQuery, error) {
	obj := noteQueryObject(c)
	out := &treeChildrenQuery{ParentType: "root"}

	if v, present := obj["parentType"]; present {
		s, ok := v.(string)
		if !ok {
			return nil, fieldError("parentType", `无效选项：期望以下之一 "root"|"folder"|"note"`)
		}
		switch s {
		case "root", "folder", "note":
			out.ParentType = s
		default:
			return nil, fieldError("parentType", `无效选项：期望以下之一 "root"|"folder"|"note"`)
		}
	}

	parentID, _, err := noteOptionalUlid(obj, "parentId")
	if err != nil {
		return nil, err
	}
	out.ParentID = parentID

	cursor, _, err := zString(obj, "cursor", false)
	if err != nil {
		return nil, err
	}
	if cursor != "" {
		if err := checkStringRange(cursor, "cursor", 0, 200, "", ""); err != nil {
			return nil, err
		}
	}
	out.Cursor = cursor

	if v, present := obj["limit"]; present {
		min, max := noteNumberBounds(1, 100)
		limit, err := noteParseCoercedNumber("limit", v, true, min, true, max)
		if err != nil {
			return nil, err
		}
		out.Limit = limit
	} else {
		out.Limit = 50
	}

	if out.ParentType != "root" && out.ParentID == nil {
		return nil, fieldError("", "缺少父节点 ID")
	}
	return out, nil
}

func parseTrashQuery(c *gin.Context) (*trashQuery, error) {
	obj := noteQueryObject(c)
	out := &trashQuery{}
	cursor, _, err := zString(obj, "cursor", false)
	if err != nil {
		return nil, err
	}
	if cursor != "" {
		if err := checkStringRange(cursor, "cursor", 0, 200, "", ""); err != nil {
			return nil, err
		}
	}
	out.Cursor = cursor
	if v, present := obj["limit"]; present {
		min, max := noteNumberBounds(1, 100)
		limit, err := noteParseCoercedNumber("limit", v, true, min, true, max)
		if err != nil {
			return nil, err
		}
		out.Limit = limit
	} else {
		out.Limit = 50
	}
	return out, nil
}

func parseNoteIDParam(c *gin.Context) (string, error) {
	value := c.Param("id")
	if !id.IsUlid(value) {
		return "", fieldError("id", "ID 格式不正确")
	}
	return value, nil
}

func parseNoteCreateInput(c *gin.Context) (*noteCreateInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	out := &noteCreateInput{}

	title, err := noteRequiredString(obj, "title", 1, 200, "标题不能为空", "标题过长", true)
	if err != nil {
		return nil, err
	}
	out.Title = title

	content, present, err := zString(obj, "content", false)
	if err != nil {
		return nil, err
	}
	if !present {
		content = ""
	}
	if err := checkStringRange(content, "content", 0, 2_000_000, "", "正文过长"); err != nil {
		return nil, err
	}
	out.Content = content

	notebookID, _, err := noteOptionalUlid(obj, "notebookId")
	if err != nil {
		return nil, err
	}
	out.NotebookID = notebookID

	parentNoteID, _, err := noteOptionalUlid(obj, "parentNoteId")
	if err != nil {
		return nil, err
	}
	out.ParentNoteID = parentNoteID

	if v, present := obj["tags"]; present {
		tags, err := noteParseTagsValue(v, "tags")
		if err != nil {
			return nil, err
		}
		out.Tags = tags
	} else {
		out.Tags = []string{}
	}
	return out, nil
}

func parseNoteUpdateInput(c *gin.Context) (*noteUpdateInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	out := &noteUpdateInput{}
	hasAny := false

	if title, present, err := noteOptionalString(obj, "title", 1, 200, "", "", true); err != nil {
		return nil, err
	} else if present {
		hasAny = true
		out.Title = &title
	}

	if content, present, err := zString(obj, "content", false); err != nil {
		return nil, err
	} else if present {
		hasAny = true
		if err := checkStringRange(content, "content", 0, 2_000_000, "", ""); err != nil {
			return nil, err
		}
		out.Content = &content
	}

	if v, present := obj["baseUpdatedAt"]; present {
		hasAny = true
		min := 0.0
		value, err := noteParseCoercedNumber("baseUpdatedAt", v, true, &min, false, nil)
		if err != nil {
			return nil, err
		}
		out.BaseUpdatedAt = noteInt64Ptr(value)
	}

	notebookID, err := noteNullishUlid(obj, "notebookId")
	if err != nil {
		return nil, err
	}
	if notebookID.Present {
		hasAny = true
	}
	out.NotebookID = notebookID

	parentNoteID, err := noteNullishUlid(obj, "parentNoteId")
	if err != nil {
		return nil, err
	}
	if parentNoteID.Present {
		hasAny = true
	}
	out.ParentNoteID = parentNoteID

	if v, present := obj["tags"]; present {
		hasAny = true
		tags, err := noteParseTagsValue(v, "tags")
		if err != nil {
			return nil, err
		}
		out.TagsPresent = true
		out.Tags = tags
	}

	if !hasAny {
		return nil, fieldError("", "至少提供一个要修改的字段")
	}
	return out, nil
}

func parseNotePositionInput(c *gin.Context) (*notePositionInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	out := &notePositionInput{}
	if out.NotebookID, err = noteNullishUlid(obj, "notebookId"); err != nil {
		return nil, err
	}
	if out.ParentNoteID, err = noteNullishUlid(obj, "parentNoteId"); err != nil {
		return nil, err
	}
	if out.BeforeID, err = noteNullishUlid(obj, "beforeId"); err != nil {
		return nil, err
	}
	if out.AfterID, err = noteNullishUlid(obj, "afterId"); err != nil {
		return nil, err
	}
	if out.BeforeID.Present && out.BeforeID.Value != nil && out.AfterID.Present && out.AfterID.Value != nil {
		return nil, fieldError("", "不能同时指定前后锚点")
	}
	return out, nil
}

func parseNoteDraftInput(c *gin.Context) (*noteDraftInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	out := &noteDraftInput{}

	title, present, err := zString(obj, "title", false)
	if err != nil {
		return nil, err
	}
	if present {
		title = noteTrimSpace(title)
		if err := checkStringRange(title, "title", 0, 200, "", ""); err != nil {
			return nil, err
		}
		out.Title = title
	}

	content, present, err := zString(obj, "content", false)
	if err != nil {
		return nil, err
	}
	if present {
		if err := checkStringRange(content, "content", 0, 2_000_000, "", ""); err != nil {
			return nil, err
		}
		out.Content = content
	}

	if v, present := obj["tags"]; present {
		tags, err := noteParseTagsValue(v, "tags")
		if err != nil {
			return nil, err
		}
		out.Tags = tags
	} else {
		out.Tags = []string{}
	}

	if v, present := obj["baseUpdatedAt"]; present {
		if v == nil {
			out.BaseUpdatedAt = nil
		} else {
			min := 0.0
			value, err := noteParseStrictInt("baseUpdatedAt", v, &min, true, nil)
			if err != nil {
				return nil, err
			}
			out.BaseUpdatedAt = noteInt64Ptr(value)
		}
	}
	return out, nil
}
