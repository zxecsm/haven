//go:build windows

package httpapi

import (
	"os"
	"syscall"
)

func fileInfoIsSymlink(info os.FileInfo) bool {
	if info == nil {
		return false
	}
	mode := info.Mode()
	if mode&os.ModeSymlink != 0 {
		return true
	}
	if mode&os.ModeIrregular != 0 {
		if raw, ok := info.Sys().(*syscall.Win32FileAttributeData); ok && raw != nil {
			return raw.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0
		}
		return true
	}
	return false
}

func fileDirEntryIsSymlink(entry os.DirEntry) bool {
	if entry == nil {
		return false
	}
	t := entry.Type()
	if t&os.ModeSymlink != 0 {
		return true
	}
	return t&os.ModeIrregular != 0
}

func fileStatNlink(_ string, info os.FileInfo) uint32 {
	// Windows 下打开每个文件查询硬链接数开销很高（还会触发杀毒扫描），
	// 列表/详情统一按 1 处理；Unix 直接读取 stat 中的 nlink。
	_ = info
	return 1
}

func fileStatBirthtime(info os.FileInfo) int64 {
	if info == nil {
		return 0
	}
	if raw, ok := info.Sys().(*syscall.Win32FileAttributeData); ok && raw != nil {
		return raw.CreationTime.Nanoseconds() / 1_000_000
	}
	return 0
}

func fileStatCtime(info os.FileInfo) int64 {
	if info == nil {
		return 0
	}
	if raw, ok := info.Sys().(*syscall.Win32FileAttributeData); ok && raw != nil {
		return raw.LastWriteTime.Nanoseconds() / 1_000_000
	}
	return info.ModTime().UnixMilli()
}
