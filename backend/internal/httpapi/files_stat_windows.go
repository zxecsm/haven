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

func fileStatNlink(path string, info os.FileInfo) uint32 {
	if info == nil || !info.Mode().IsRegular() {
		return 1
	}
	f, err := os.Open(path)
	if err != nil {
		return 1
	}
	defer f.Close()
	var data syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &data); err != nil {
		return 1
	}
	if data.NumberOfLinks == 0 {
		return 1
	}
	return data.NumberOfLinks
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
