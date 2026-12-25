// Package username 定义用户名规则。
package username

import "regexp"

// Pattern 用户名只允许字母、数字和下划线，长度 2-32。
var Pattern = regexp.MustCompile(`^[A-Za-z0-9_]{2,32}$`)

// Rule 是校验失败时返回给用户的提示。
const Rule = "用户名只能包含字母、数字和下划线，长度 2-32"

// Valid 判断用户名是否合法。
func Valid(name string) bool { return Pattern.MatchString(name) }
