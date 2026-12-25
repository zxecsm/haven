// Package console 提供与控制台一致的启动摘要与初始凭据卡片。
package console

import (
	"fmt"
	"os"
	"strings"
)

// Version 是展示版本号。
const Version = "1.0.0"

// Banner 是启动字符画。
const Banner = ` _   _   _     ______   _
| | | | / \   /  ___ \ | |
| |_| |/ _ \ /    _|  \| |
|  _    ___ V /| |__ |\  |
|_| |__/   \_/ |_____| \_|`

// IsPlain 判断输出是否应退化为纯文本（非 TTY、NO_COLOR 或 TERM=dumb）。
func IsPlain(f *os.File) bool {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return true
	}
	if f == nil {
		return true
	}
	info, err := f.Stat()
	if err != nil {
		return true
	}
	return info.Mode()&os.ModeCharDevice == 0
}

// StartupSummary 生成启动摘要：字符画 + 项目名/角色 + 明细行。
func StartupSummary(role string, details []string, plain bool) string {
	reset, dim, bold, accent := "", "", "", ""
	if !plain {
		reset, dim, bold, accent = "\x1b[0m", "\x1b[2m", "\x1b[1m", "\x1b[38;2;34;211;238m"
	}
	banner := Banner
	if !plain {
		banner = bold + accent + Banner + reset
	}
	title := fmt.Sprintf("%sHaven v%s%s %s· %s%s", bold, Version, reset, dim, role, reset)
	body := make([]string, 0, len(details))
	for _, line := range details {
		body = append(body, fmt.Sprintf("%s  %s%s", dim, line, reset))
	}
	return fmt.Sprintf("\n%s\n\n  %s\n%s\n\n", banner, title, strings.Join(body, "\n"))
}

// CredentialCard 生成首次建库随机密码凭据卡片（只写控制台，不写日志文件）。
func CredentialCard(username, password string, plain bool) string {
	reset, dim, bold, accent := "", "", "", ""
	if !plain {
		reset, dim, bold, accent = "\x1b[0m", "\x1b[2m", "\x1b[1m", "\x1b[38;2;253;224;71m"
	}
	rule := "  " + strings.Repeat("─", 48)
	return strings.Join([]string{
		"",
		dim + rule + reset,
		dim + "  初始管理员" + reset,
		dim + "    username  " + reset + bold + username + reset,
		dim + "    password  " + reset + accent + password + reset,
		dim + "    note      随机生成，仅显示这一次，请妥善保存" + reset,
		dim + rule + reset,
		"",
	}, "\n")
}
