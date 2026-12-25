// Package pathsafe 提供路径穿越与符号链接越界防护 helper。
package pathsafe

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// HiddenDirName 是数据根下的保留内部目录名。
const HiddenDirName = ".haven"

var (
	invalidNameChars = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]`)
	windowsReserved  = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[1-9]|lpt[1-9])(\..*)?$`)
)

// IsReservedName 判断是否是根目录下不可创建/访问的保留名称。
func IsReservedName(name string) bool {
	return strings.EqualFold(name, HiddenDirName)
}

// IsValidName 校验跨平台安全的新建文件名。
func IsValidName(name string) bool {
	if name == "" || name == "." || name == ".." || len(name) > 255 {
		return false
	}
	if invalidNameChars.MatchString(name) {
		return false
	}
	if windowsReserved.MatchString(name) {
		return false
	}
	if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return false
	}
	return true
}

// NormalizeRel 把 API 的 POSIX 风格路径规范化为以 / 开头、无 ..、无 NUL 的路径。
// 空路径返回 "/"，并按段校验文件名。保留目录 .haven 默认拒绝访问。
func NormalizeRel(input string) (string, error) {
	if len(input) > 1024 {
		return "", errors.New("路径过长")
	}
	if strings.ContainsRune(input, '\x00') {
		return "", errors.New("路径不合法")
	}
	if strings.ContainsAny(input, "\\") {
		return "", errors.New("路径不能包含反斜杠")
	}
	segments := make([]string, 0)
	for _, seg := range strings.Split(input, "/") {
		if seg == "" {
			continue
		}
		if seg == "." || seg == ".." {
			return "", errors.New("路径不合法")
		}
		if !IsValidName(seg) {
			return "", errors.New("路径包含非法名称")
		}
		if IsReservedName(seg) {
			return "", errors.New("不能访问保留目录")
		}
		segments = append(segments, seg)
	}
	return "/" + strings.Join(segments, "/"), nil
}

// IsWithinRoot 判断 target 是否位于 base 内（包含相等）；跨盘符视为越界。
func IsWithinRoot(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

// SafeJoin 将相对路径安全地拼接到 root 下，拒绝绝对路径、.. 与保留目录穿越。
func SafeJoin(root, rel string) (string, error) {
	if filepath.IsAbs(rel) || strings.ContainsRune(rel, '\x00') {
		return "", errors.New("路径不合法")
	}
	clean := filepath.Clean(rel)
	if clean == "." {
		return filepath.Clean(root), nil
	}
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errors.New("路径穿越")
	}
	for _, seg := range strings.Split(filepath.ToSlash(clean), "/") {
		if IsReservedName(seg) {
			return "", errors.New("不能访问保留目录")
		}
	}
	target := filepath.Join(root, clean)
	rootClean := filepath.Clean(root)
	if !IsWithinRoot(rootClean, target) {
		return "", errors.New("路径越界")
	}
	return target, nil
}

// ResolveWithinRoot 解析真实路径（跟随符号链接），要求目标仍在 root 内且不落入 .haven。
// 目标不存在时仅在 allowMissing 为 true 时校验最近的已存在父目录。
func ResolveWithinRoot(root, target string, allowMissing bool) (string, error) {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	rootReal, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		rootReal = rootAbs
	}
	targetAbs, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	probe := targetAbs
	if _, err := os.Lstat(probe); err != nil {
		if !allowMissing {
			return "", err
		}
		parent := filepath.Dir(probe)
		parentReal, err := filepath.EvalSymlinks(parent)
		if err != nil {
			return "", err
		}
		if !IsWithinRoot(rootReal, parentReal) {
			return "", errors.New("路径越界")
		}
		if IsReservedPath(rootReal, filepath.Join(parentReal, filepath.Base(probe))) {
			return "", errors.New("不能访问保留目录")
		}
		return filepath.Join(parentReal, filepath.Base(probe)), nil
	}
	realPath, err := filepath.EvalSymlinks(probe)
	if err != nil {
		return "", err
	}
	if !IsWithinRoot(rootReal, realPath) {
		return "", errors.New("路径越界")
	}
	if IsReservedPath(rootReal, realPath) {
		return "", errors.New("不能访问保留目录")
	}
	return realPath, nil
}

// IsReservedPath 判断真实路径是否落在 root 下的 .haven 内。
func IsReservedPath(rootReal, realPath string) bool {
	rel, err := filepath.Rel(rootReal, realPath)
	if err != nil {
		return true
	}
	first := strings.Split(filepath.ToSlash(rel), "/")[0]
	return strings.EqualFold(first, HiddenDirName)
}
