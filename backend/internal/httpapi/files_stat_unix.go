//go:build !windows

package httpapi

import (
	"os"
	"syscall"
)

func fileInfoIsSymlink(info os.FileInfo) bool {
	return info != nil && info.Mode()&os.ModeSymlink != 0
}

func fileDirEntryIsSymlink(entry os.DirEntry) bool {
	return entry != nil && entry.Type()&os.ModeSymlink != 0
}

func fileStatNlink(_ string, info os.FileInfo) uint32 {
	if info == nil {
		return 1
	}
	if raw, ok := info.Sys().(*syscall.Stat_t); ok && raw != nil {
		if raw.Nlink == 0 {
			return 1
		}
		return uint32(raw.Nlink)
	}
	return 1
}

func fileStatBirthtime(info os.FileInfo) int64 {
	return 0
}

func fileStatCtime(info os.FileInfo) int64 {
	if info == nil {
		return 0
	}
	return info.ModTime().UnixMilli()
}
