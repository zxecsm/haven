package db

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"math/big"

	"github.com/zxecsm/haven/backend/internal/utils/console"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/password"
)

const seedAlphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// RandomPassword 生成指定长度的随机密码（拼写友好字母表）。
func RandomPassword(length int) (string, error) {
	out := make([]byte, length)
	max := big.NewInt(int64(len(seedAlphabet)))
	for i := range out {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		out[i] = seedAlphabet[n.Int64()]
	}
	return string(out), nil
}

// EnsureInitialUser 空库时创建初始超级管理员 admin。
// 密码来自 adminPassword，未配置则随机生成并只写入 out（凭据卡片）；日志中不落密码。
// plain 控制凭据卡片是否输出纯文本（无 ANSI 颜色）。
func EnsureInitialUser(ctx context.Context, d *DB, adminPassword string, out io.Writer, plain bool) (created bool, err error) {
	if out == nil {
		out = io.Discard
	}
	total, err := d.Users.Count(ctx)
	if err != nil {
		return false, fmt.Errorf("count users: %w", err)
	}
	if total > 0 {
		return false, nil
	}
	generated := adminPassword == ""
	plainPw := adminPassword
	if generated {
		plainPw, err = RandomPassword(14)
		if err != nil {
			return false, fmt.Errorf("generate admin password: %w", err)
		}
	}
	hash, err := password.Hash(plainPw)
	if err != nil {
		return false, err
	}
	if _, err := d.Users.Create(ctx, CreateUserInput{
		ID:           id.New(),
		Username:     "admin",
		DisplayName:  "管理员",
		PasswordHash: hash,
		Role:         "admin",
		IsSuperadmin: true,
	}); err != nil {
		return false, fmt.Errorf("create initial admin: %w", err)
	}
	if generated {
		_, _ = io.WriteString(out, console.CredentialCard("admin", plainPw, plain))
	}
	return true, nil
}
