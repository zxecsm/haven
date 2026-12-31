package httpapi

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/cursor"
)

// 搜索相关度分层：完全匹配 > 前缀匹配 > 包含匹配。
const (
	searchScoreExact    = 100
	searchScorePrefix   = 70
	searchScoreContains = 35
	searchMaxTokens     = 5
)

// searchQueryTokens 把搜索词按空白拆成小写关键词并去重，最多取 searchMaxTokens 个。
func searchQueryTokens(query string) []string {
	fields := searchSplitQueryFields(strings.ToLower(strings.TrimSpace(query)))
	if len(fields) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(fields))
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		if seen[field] {
			continue
		}
		seen[field] = true
		out = append(out, field)
		if len(out) >= searchMaxTokens {
			break
		}
	}
	return out
}

// searchSplitQueryFields 按空白、标点以及中英文边界切分搜索词，无需词典即可拆分混合输入。
func searchSplitQueryFields(query string) []string {
	const (
		kindNone   = 0
		kindLetter = 1
		kindHan    = 2
	)
	out := make([]string, 0, 4)
	var current []rune
	lastKind := kindNone
	flush := func() {
		if len(current) > 0 {
			out = append(out, string(current))
			current = current[:0]
		}
	}
	for _, r := range query {
		switch {
		case unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r):
			flush()
			lastKind = kindNone
		case unicode.Is(unicode.Han, r):
			if lastKind != kindHan {
				flush()
			}
			current = append(current, r)
			lastKind = kindHan
		default:
			if lastKind != kindLetter {
				flush()
			}
			current = append(current, r)
			lastKind = kindLetter
		}
	}
	flush()
	return out
}

// searchEscapeLike 转义 LIKE 模式中的通配符（转义符为反斜杠）。
func searchEscapeLike(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `%`, `\%`)
	value = strings.ReplaceAll(value, `_`, `\_`)
	return value
}

// searchSQLField 描述参与相关度计算的一个字段表达式及其权重。
type searchSQLField struct {
	Expr   string
	Weight int
}

// searchSQLScore 生成按关键词累计的 SQL 相关度表达式及对应参数。
// 完全匹配 100、前缀 70、包含 35，再乘以字段权重并求和；未命中记 0。
func searchSQLScore(fields []searchSQLField, tokens []string) (string, []any) {
	if len(tokens) == 0 || len(fields) == 0 {
		return "0", nil
	}
	tokenParts := make([]string, 0, len(tokens))
	args := make([]any, 0, len(tokens)*len(fields)*3)
	for _, token := range tokens {
		fieldParts := make([]string, 0, len(fields))
		escaped := searchEscapeLike(token)
		for _, field := range fields {
			lower := "LOWER(" + field.Expr + ")"
			part := "(CASE WHEN " + lower + " = ? THEN " + strconv.Itoa(searchScoreExact) +
				" WHEN " + lower + " LIKE ? ESCAPE '\\' THEN " + strconv.Itoa(searchScorePrefix) +
				" WHEN " + lower + " LIKE ? ESCAPE '\\' THEN " + strconv.Itoa(searchScoreContains) +
				" ELSE 0 END)"
			if field.Weight != 1 {
				part = "(" + part + " * " + strconv.Itoa(field.Weight) + ")"
			}
			fieldParts = append(fieldParts, part)
			args = append(args, token, escaped+"%", "%"+escaped+"%")
		}
		tokenParts = append(tokenParts, "("+strings.Join(fieldParts, " + ")+")")
	}
	return "(" + strings.Join(tokenParts, " + ") + ")", args
}

// searchTextScore 是 Go 侧版本的相关度打分，用于无法在 SQL 中排序的场景（如文件快照）。
func searchTextScore(text string, tokens []string) int {
	lower := strings.ToLower(text)
	score := 0
	for _, token := range tokens {
		switch {
		case lower == token:
			score += searchScoreExact
		case strings.HasPrefix(lower, token):
			score += searchScorePrefix
		case strings.Contains(lower, token):
			score += searchScoreContains
		}
	}
	return score
}

// searchTextMatchesAll 判断文本是否包含全部关键词。
func searchTextMatchesAll(text string, tokens []string) bool {
	lower := strings.ToLower(text)
	for _, token := range tokens {
		if !strings.Contains(lower, token) {
			return false
		}
	}
	return true
}

// searchDecodeOffsetCursor 解码按相关度排序时使用的 offset 游标。
func searchDecodeOffsetCursor(raw, scope string) (int, error) {
	values, err := cursor.Decode(raw, scope)
	if err != nil {
		return 0, err
	}
	if len(values) != 1 {
		return 0, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
	}
	offsetValue, ok := values[0].(float64)
	if !ok || offsetValue < 0 {
		return 0, apperr.BadRequestCode("分页游标无效", "CURSOR_INVALID")
	}
	return int(offsetValue), nil
}

// searchEncodeOffsetCursor 编码按相关度排序时使用的 offset 游标。
func searchEncodeOffsetCursor(scope string, offset int) (*string, error) {
	if offset < 1 {
		offset = 0
	}
	encoded, err := cursor.Encode(scope, []cursor.Value{float64(offset)})
	if err != nil {
		return nil, err
	}
	return &encoded, nil
}
