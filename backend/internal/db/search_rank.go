package db

import (
	"strconv"
	"strings"
	"unicode"
)

const (
	userSearchScoreExact    = 100
	userSearchScorePrefix   = 70
	userSearchScoreContains = 35
	userSearchMaxTokens     = 5
)

// userSearchTokens 拆分搜索关键词并转小写、去重，最多取 userSearchMaxTokens 个。
func userSearchTokens(query string) []string {
	fields := userSearchSplitQueryFields(strings.ToLower(strings.TrimSpace(query)))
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
		if len(out) >= userSearchMaxTokens {
			break
		}
	}
	return out
}

// userSearchSplitQueryFields 按空白、标点以及中英文边界切分搜索词。
func userSearchSplitQueryFields(query string) []string {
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

func userSearchEscapeLike(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `%`, `\%`)
	value = strings.ReplaceAll(value, `_`, `\_`)
	return value
}

// userSearchScoreSQL 生成用户搜索的相关度 SQL 表达式：用户名权重高于昵称。
func userSearchScoreSQL(query string) (string, []any) {
	tokens := userSearchTokens(query)
	if len(tokens) == 0 {
		return "0", nil
	}
	fields := []struct {
		expr   string
		weight int
	}{
		{expr: "u.username", weight: 10},
		{expr: "u.display_name", weight: 8},
	}
	tokenParts := make([]string, 0, len(tokens))
	args := make([]any, 0, len(tokens)*len(fields)*3)
	for _, token := range tokens {
		fieldParts := make([]string, 0, len(fields))
		escaped := userSearchEscapeLike(token)
		for _, field := range fields {
			lower := "LOWER(" + field.expr + ")"
			part := "(CASE WHEN " + lower + " = ? THEN " + strconv.Itoa(userSearchScoreExact) +
				" WHEN " + lower + " LIKE ? ESCAPE '\\' THEN " + strconv.Itoa(userSearchScorePrefix) +
				" WHEN " + lower + " LIKE ? ESCAPE '\\' THEN " + strconv.Itoa(userSearchScoreContains) +
				" ELSE 0 END)"
			if field.weight != 1 {
				part = "(" + part + " * " + strconv.Itoa(field.weight) + ")"
			}
			fieldParts = append(fieldParts, part)
			args = append(args, token, escaped+"%", "%"+escaped+"%")
		}
		tokenParts = append(tokenParts, "("+strings.Join(fieldParts, " + ")+")")
	}
	return "(" + strings.Join(tokenParts, " + ") + ")", args
}

func userSearchKeywordClause(alias string) string {
	return "(" + alias + ".username LIKE ? ESCAPE '\\' OR " + alias + ".display_name LIKE ? ESCAPE '\\')"
}

func userSearchOrder(query string) (string, []any) {
	if strings.TrimSpace(query) == "" {
		return "ORDER BY u.username COLLATE NOCASE, u.id", nil
	}
	scoreSQL, args := userSearchScoreSQL(query)
	return "ORDER BY " + scoreSQL + " DESC, u.username COLLATE NOCASE, u.id", args
}
